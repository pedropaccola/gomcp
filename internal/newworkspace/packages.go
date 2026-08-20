package newworkspace

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"

	"github.com/pedropaccola/gomcp/internal/loader"
)

const (
	AccessRead FileAccess = iota // External/Generated
	AccessWrite
)

const (
	KindUnknown SymbolKind = iota
	KindFunc
	KindMethod
	KindType
	KindVar
	KindConst
)

// FileAccess determines which operations the Client is able to perform
// in a given file.
type FileAccess int

func (fa FileAccess) String() string {
	names := map[FileAccess]string{
		AccessRead:  "read",
		AccessWrite: "read,write",
	}
	return names[fa]
}

// SymbolKind classifies a top-level declaration
type SymbolKind int

func (sk SymbolKind) String() string {
	names := map[SymbolKind]string{
		KindUnknown: "unknown",
		KindFunc:    "func",
		KindMethod:  "method",
		KindType:    "type",
		KindVar:     "var",
		KindConst:   "const",
	}
	return names[sk]
}

// Package is what the workspace needs to interact with any addressed
// unit.
type Package interface {
	AllFiles() []File
	FileAt(fileName string) (File, bool)
	Target() Target
	ModulePath() string
}

// ExternalPackage represent an external dependency of the workspace.
// Read-only, can't be mutated.
type ExternalPackage struct {
	PkgName    string // foo
	ImportPath string // github.com/foo
	modulePath string // github.com/foo, or the module containing it

	Files map[string]*Syntax // keyed by basename
}

func (ep *ExternalPackage) AllFiles() []File {
	files := make([]File, 0, len(ep.Files))
	for _, fileSyntax := range ep.Files {
		files = append(files, File{
			Syntax:        fileSyntax,
			Access:        AccessRead,
			IsTypeChecked: true,
			Target: Target{
				ImportPath: ep.ImportPath,
				FileName:   fileSyntax.Name,
			},
		})
	}
	return files
}

func (ep *ExternalPackage) FileAt(fileName string) (File, bool) {
	fileSyntax, ok := ep.Files[fileName]
	if !ok {
		return File{}, false
	}
	return File{
		Syntax:        fileSyntax,
		Access:        AccessRead,
		IsTypeChecked: true,
		Target:        Target{ImportPath: ep.ImportPath, FileName: fileSyntax.Name},
	}, true
}

func (ep *ExternalPackage) ModulePath() string { return ep.modulePath }

func (ep *ExternalPackage) Target() Target {
	return Target{ImportPath: ep.ImportPath}
}

// InternalPackage is one directory's full internal representation: its
// own address, its loaded content (nil for an adhoc-only directory),
// and every file go/packages never loaded parsed independently.
type InternalPackage struct {
	ImportPath string
	modulePath string
	DirPath    string

	Loaded      *LoadedPackages
	ParsedAdhoc map[string]*Syntax // keyed by basename
}

func (ip *InternalPackage) AllFiles() []File {
	var files []File
	for _, variant := range ip.Loaded.collectVariants() {
		for _, fileSyntax := range variant.Files {
			access := AccessWrite
			if fileSyntax.isGenerated() {
				access = AccessRead
			}
			files = append(files, File{
				Syntax:        fileSyntax,
				Access:        access,
				IsTypeChecked: true,
				Target:        Target{ImportPath: ip.ImportPath, FileName: fileSyntax.Name},
			})
		}
	}
	for _, fileSyntax := range ip.ParsedAdhoc {
		access := AccessWrite
		if fileSyntax.isGenerated() {
			access = AccessRead
		}
		files = append(files, File{
			Syntax:        fileSyntax,
			Access:        access,
			IsTypeChecked: false,
			Target:        Target{ImportPath: ip.ImportPath, FileName: fileSyntax.Name},
		})
	}
	return files
}

func (ip *InternalPackage) FileAt(fileName string) (File, bool) {
	for _, variant := range ip.Loaded.collectVariants() {
		fileSyntax, ok := variant.Files[fileName]
		if !ok {
			continue
		}
		access := AccessWrite
		if fileSyntax.isGenerated() {
			access = AccessRead
		}
		return File{
			Syntax:        fileSyntax,
			Access:        access,
			IsTypeChecked: true,
			Target:        Target{ImportPath: ip.ImportPath, FileName: fileSyntax.Name},
		}, true
	}
	if fileSyntax, ok := ip.ParsedAdhoc[fileName]; ok {
		access := AccessWrite
		if fileSyntax.isGenerated() {
			access = AccessRead
		}
		return File{
			Syntax:        fileSyntax,
			Access:        access,
			IsTypeChecked: false,
			Target:        Target{ImportPath: ip.ImportPath, FileName: fileSyntax.Name},
		}, true
	}
	return File{}, false
}

func (ip *InternalPackage) ModulePath() string { return ip.modulePath }

func (ip *InternalPackage) Target() Target { return Target{ImportPath: ip.ImportPath} }

// NewInternalPackage builds an InternalPackage from prod/xtest/adhoc,
// erroring only if none of them are present.
func NewInternalPackage(importPath, modulePath, dirPath string, prod, xtest *PackageVariant, adhoc map[string]*Syntax) (*InternalPackage, error) {
	if prod == nil && xtest == nil && len(adhoc) == 0 {
		return nil, fmt.Errorf("internal package needs at least one of prod, xtest, or adhoc")
	}
	return &InternalPackage{
		ImportPath:  importPath,
		modulePath:  modulePath,
		DirPath:     dirPath,
		Loaded:      &LoadedPackages{Prod: prod, XTest: xtest},
		ParsedAdhoc: adhoc,
	}, nil
}

// PackageVariant is one type-checked package produced by packages.Load:
// Standard+InternalTest (as Prod) or ExternalTest (as XTest). Carries
// no identity of its own.
type PackageVariant struct {
	Files       map[string]*Syntax // keyed by basename
	Types       *types.Package
	TypesInfo   *types.Info
	Diagnostics []PackageDiagnostic
}

// LoadedPackages pairs a directory's Prod and XTest variants. Set
// together, never independently, since XTest's own TypesInfo holds live
// references directly into Prod's *types.Package.
type LoadedPackages struct {
	Prod  *PackageVariant
	XTest *PackageVariant
}

func (lp *LoadedPackages) collectVariants() []*PackageVariant {
	var variants []*PackageVariant
	if lp.Prod != nil {
		variants = append(variants, lp.Prod)
	}
	if lp.XTest != nil {
		variants = append(variants, lp.XTest)
	}
	return variants
}

// File pairs a file's parsed Syntax with metadata resolved by its
// parent package.
type File struct {
	Syntax        *Syntax
	Access        FileAccess
	IsTypeChecked bool
	Target        Target
}

func (f *File) AllSymbols() []Symbol {
	var symbols []Symbol
	for _, decl := range f.Syntax.Ast.Decls {
		symbols = append(symbols, NewSymbols(*f, decl)...)
	}
	return symbols
}

func (f *File) Directives() []string {
	var directives []string
	for _, commentGroup := range f.Syntax.Ast.Comments {
		if commentGroup.Pos() >= f.Syntax.Ast.Package {
			break // Only file-level directives, before the package clause
		}
		for _, comment := range commentGroup.List {
			if _, ok := ast.ParseDirective(comment.Slash, comment.Text); ok {
				directive, _ := strings.CutPrefix(comment.Text, "//")
				directives = append(directives, directive)
			}
		}
	}
	return directives
}

func (f *File) Doc() string {
	if f.Syntax.Ast.Doc == nil {
		return ""
	}
	return f.Syntax.Ast.Doc.Text()
}

func (f *File) IsGenerated() bool { return f.Syntax.isGenerated() }

func (f *File) SymbolAt(recv, name string) (Symbol, bool) {
	for _, sym := range f.AllSymbols() {
		if sym.Target.SymbolRecv == recv && sym.Target.SymbolName == name {
			return sym, true
		}
	}
	return Symbol{}, false
}

// Syntax is one source file's parsed content. Either a real syntax
// file behind a compiled PackageVariant/ExternalPackage's own
// type-checking session, or a standalone-parsed adhoc file, in which
// case Reason explains how its import path was derived.
type Syntax struct {
	Name    string // bar.go
	AbsPath string // /abs/path/to/foo/bar.go

	FileSet     *token.FileSet
	Ast         *ast.File
	BuildTags   []string // Extracted build directives (e.g. "//go:build ignore")
	Source      []byte
	Diagnostics []FileDiagnostic   // This file's own parse and type errors
	Reason      loader.AdhocReason // "" for a compiled file; set only for adhoc
}

func (fn *Syntax) isGenerated() bool { return ast.IsGenerated(fn.Ast) }

// NewSyntax builds a Syntax for absPath from astFile and src.
func NewSyntax(absPath string, astFile *ast.File, fset *token.FileSet, src []byte, diags []FileDiagnostic) *Syntax {
	return &Syntax{
		Name:        filepath.Base(absPath),
		AbsPath:     absPath,
		FileSet:     fset,
		Ast:         astFile,
		Source:      src,
		Diagnostics: diags,
	}
}

// Symbol is one top-level declaration within a File.
type Symbol struct {
	FileSet    *token.FileSet
	FileSource []byte
	Decl       ast.Decl
	Spec       ast.Spec
	Kind       SymbolKind

	Access        FileAccess
	IsTypeChecked bool
	Target        Target
}

// Signature slices decl/spec's own declaration header straight out of
// FileSource: the func/method header up to its body's opening brace, or
// the bare declaration line for a type/var/const member (doc comment
// excluded either way).
func (s *Symbol) Signature() string {
	var start, end token.Pos
	switch d := s.Decl.(type) {
	case *ast.FuncDecl:
		start, end = d.Pos(), d.End()
		if d.Body != nil {
			end = d.Body.Lbrace
		}
	default:
		if s.Spec == nil {
			return ""
		}
		start, end = s.Spec.Pos(), s.Spec.End()
	}
	startOff, endOff := s.FileSet.Position(start).Offset, s.FileSet.Position(end).Offset
	if startOff < 0 || endOff > len(s.FileSource) || startOff > endOff {
		return ""
	}
	return strings.TrimRight(string(s.FileSource[startOff:endOff]), " \t\n")
}

// Doc returns s's own doc comment: the spec's, for a grouped
// const/var member with its own leading comment, falling back to the
// enclosing decl's.
func (s *Symbol) Doc() string {
	doc := s.commentGroup()
	if doc == nil {
		return ""
	}
	return doc.Text()
}

// Directives returns every compiler directive (e.g. "go:generate")
// found in s's own doc comment, same precedence as Doc.
func (s *Symbol) Directives() []string {
	doc := s.commentGroup()
	if doc == nil {
		return nil
	}
	var directives []string
	for _, comment := range doc.List {
		if _, ok := ast.ParseDirective(comment.Slash, comment.Text); ok {
			directive, _ := strings.CutPrefix(comment.Text, "//")
			directives = append(directives, directive)
		}
	}
	return directives
}

// Source returns decl/spec's complete text as written, doc comment
// and body included.
func (s *Symbol) Source() string {
	var start, end token.Pos
	switch d := s.Decl.(type) {
	case *ast.FuncDecl:
		start, end = d.Pos(), d.End()
	default:
		if s.Spec == nil {
			return ""
		}
		start, end = s.Spec.Pos(), s.Spec.End()
	}
	if doc := s.commentGroup(); doc != nil {
		start = doc.Pos()
	}
	startOff, endOff := s.FileSet.Position(start).Offset, s.FileSet.Position(end).Offset
	if startOff < 0 || endOff > len(s.FileSource) || startOff > endOff {
		return ""
	}
	return strings.TrimRight(string(s.FileSource[startOff:endOff]), " \t\n")
}

func (s *Symbol) commentGroup() *ast.CommentGroup {
	switch sp := s.Spec.(type) {
	case *ast.TypeSpec:
		if sp.Doc != nil {
			return sp.Doc
		}
	case *ast.ValueSpec:
		if sp.Doc != nil {
			return sp.Doc
		}
	}
	switch d := s.Decl.(type) {
	case *ast.FuncDecl:
		return d.Doc
	case *ast.GenDecl:
		return d.Doc
	}
	return nil
}

// NewSymbol builds a Symbol addressed within file, extracting Access,
// IsTypeChecked, FileSet, FileSource, and the package/file portion of
// Target from it.
func NewSymbol(file File, decl ast.Decl, spec ast.Spec, kind SymbolKind, recv, name string) Symbol {
	return Symbol{
		Access:        file.Access,
		IsTypeChecked: file.IsTypeChecked,
		FileSet:       file.Syntax.FileSet,
		FileSource:    file.Syntax.Source,
		Decl:          decl,
		Spec:          spec,
		Kind:          kind,
		Target: Target{
			ImportPath: file.Target.ImportPath,
			FileName:   file.Target.FileName,
			SymbolRecv: recv,
			SymbolName: name,
		},
	}
}

func NewSymbols(file File, decl ast.Decl) []Symbol {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		recv := ""
		kind := KindFunc
		if d.Recv != nil && len(d.Recv.List) > 0 {
			kind = KindMethod
			recv = recvTypeName(d.Recv.List[0].Type)
		}
		return []Symbol{NewSymbol(file, d, nil, kind, recv, d.Name.Name)}
	case *ast.GenDecl:
		kind, ok := newSymbolKind(d.Tok)
		if !ok {
			return nil // ImportSpec, ignored
		}
		var symbols []Symbol
		for _, spec := range d.Specs {
			for _, name := range specNames(spec) {
				symbols = append(symbols, NewSymbol(file, d, spec, kind, "", name))
			}
		}
		return symbols
	}
	return nil
}

// recvTypeName extracts a method's receiver type name, unwrapping a
// pointer receiver or a generic receiver's type parameters.
func recvTypeName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.StarExpr:
		return recvTypeName(e.X)
	case *ast.IndexExpr:
		return recvTypeName(e.X)
	case *ast.IndexListExpr:
		return recvTypeName(e.X)
	case *ast.Ident:
		return e.Name
	}
	return ""
}

// specNames returns every name a GenDecl spec declares. One for a
// TypeSpec, one or more for a ValueSpec grouping several names on one
// line (e.g. "var a, b int").
func specNames(spec ast.Spec) []string {
	switch s := spec.(type) {
	case *ast.TypeSpec:
		return []string{s.Name.Name}
	case *ast.ValueSpec:
		names := make([]string, 0, len(s.Names))
		for _, n := range s.Names {
			names = append(names, n.Name)
		}
		return names
	}
	return nil
}

// newSymbolKind translates a token.Token to a SymbolKind from a
// ast.GenDecl.
func newSymbolKind(tok token.Token) (SymbolKind, bool) {
	switch tok {
	case token.TYPE:
		return KindType, true
	case token.VAR:
		return KindVar, true
	case token.CONST:
		return KindConst, true
	default:
		return KindUnknown, false
	}
}
