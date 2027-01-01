package newworkspace

import (
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"

	"github.com/pedropaccola/gomcp/internal/loader"
)

var (
	ErrFileNotFound   = errors.New("file not found")
	ErrSymbolNotFound = errors.New("symbol not found")
)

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
			Syntax: fileSyntax,
			Access: AccessRead,
			Target: Target{
				ImportPath: ep.ImportPath,
				FileName:   fileSyntax.Name,
			},
		})
	}
	return files
}

func (ep *ExternalPackage) AllSymbols() []Symbol {
	var symbols []Symbol
	for _, file := range ep.AllFiles() {
		symbols = append(symbols, file.AllSymbols()...)
	}
	return symbols
}

func (ep *ExternalPackage) FileAt(fileName string) (File, error) {
	fileSyntax, ok := ep.Files[fileName]
	if !ok {
		return File{}, ErrFileNotFound
	}
	return File{
		Syntax: fileSyntax,
		Access: AccessRead,
		Target: Target{ImportPath: ep.ImportPath, FileName: fileSyntax.Name},
	}, nil
}

func (ep *ExternalPackage) ModulePath() string { return ep.modulePath }

func (ep *ExternalPackage) Target() Target {
	return Target{ImportPath: ep.ImportPath}
}

// File pairs a file's parsed Syntax with metadata resolved by its
// parent package.
type File struct {
	Syntax *Syntax
	Access FileAccess
	Target Target
}

func (f *File) AllSymbols() []Symbol {
	var symbols []Symbol
	for _, decl := range f.Syntax.Ast.Decls {
		symbols = append(symbols, NewSymbols(*f, decl)...)
	}
	return symbols
}

// Diagnostics returns f's own diagnostics, each targeted at the symbol
// whose declaration contains it, or at f when it falls outside them
// all. Scoping by specOrDecl means a grouped const member is matched on
// its own spec's span, never on a sibling's.
func (f *File) Diagnostics() []Diagnostic {
	var diags []Diagnostic
	for _, diag := range f.Syntax.Diagnostics {
		target := f.Target
		if sym, err := f.symbolAtLine(diag.Line); err == nil {
			target = sym.Target
		}
		diags = append(diags, Diagnostic{Target: target, Kind: diag.Kind, Msg: diag.Msg})
	}
	return diags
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

func (f *File) IsTypeChecked() bool { return f.Syntax.TypesInfo != nil }

func (f *File) Source() []byte { return f.Syntax.Source }

// SymbolAt returns the symbol declared as recv.name within f, or
// ErrSymbolNotFound.
func (f *File) SymbolAt(recv, name string) (Symbol, error) {
	for _, sym := range f.AllSymbols() {
		if sym.Target.SymbolRecv == recv && sym.Target.SymbolName == name {
			return sym, nil
		}
	}
	return Symbol{}, ErrSymbolNotFound
}

// symbolAtLine returns the symbol whose declaration spans line, or
// ErrSymbolNotFound when the line falls outside every declaration — an
// import block, the package clause, or a floating comment.
func (f *File) symbolAtLine(line int) (Symbol, error) {
	for _, sym := range f.AllSymbols() {
		node := sym.specOrDecl()
		start := f.Syntax.FileSet.Position(node.Pos()).Line
		end := f.Syntax.FileSet.Position(node.End()).Line
		if line >= start && line <= end {
			return sym, nil
		}
	}
	return Symbol{}, ErrSymbolNotFound
}

// FileAccess determines which operations the Client is able to perform
// in a given file.
type FileAccess int

const (
	AccessRead FileAccess = iota // External/Generated
	AccessWrite
)

func (fa FileAccess) String() string {
	names := map[FileAccess]string{
		AccessRead:  "read",
		AccessWrite: "read,write",
	}
	return names[fa]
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

// AllDiagnostics returns every diagnostic recorded for ip: its own
// position-less package problems, then each file's.
func (ip *InternalPackage) AllDiagnostics() []Diagnostic {
	var diags []Diagnostic
	for _, variant := range ip.Loaded.collectVariants() {
		for _, diag := range variant.Diagnostics {
			diags = append(diags, Diagnostic{Target: ip.Target(), Kind: diag.Kind, Msg: diag.Msg})
		}
	}
	for _, file := range ip.AllFiles() {
		diags = append(diags, file.Diagnostics()...)
	}
	return diags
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
				Syntax: fileSyntax,
				Access: access,
				Target: Target{ImportPath: ip.ImportPath, FileName: fileSyntax.Name},
			})
		}
	}
	for _, fileSyntax := range ip.ParsedAdhoc {
		access := AccessWrite
		if fileSyntax.isGenerated() {
			access = AccessRead
		}
		files = append(files, File{
			Syntax: fileSyntax,
			Access: access,
			Target: Target{ImportPath: ip.ImportPath, FileName: fileSyntax.Name},
		})
	}
	return files
}

func (ip *InternalPackage) AllSymbols() []Symbol {
	var symbols []Symbol
	for _, file := range ip.AllFiles() {
		symbols = append(symbols, file.AllSymbols()...)
	}
	return symbols
}

// FileAt returns the file named fileName, searching Loaded's variants
// then ParsedAdhoc in turn, or ErrFileNotFound.
func (ip *InternalPackage) FileAt(fileName string) (File, error) {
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
			Syntax: fileSyntax,
			Access: access,
			Target: Target{ImportPath: ip.ImportPath, FileName: fileSyntax.Name},
		}, nil
	}
	if fileSyntax, ok := ip.ParsedAdhoc[fileName]; ok {
		access := AccessWrite
		if fileSyntax.isGenerated() {
			access = AccessRead
		}
		return File{
			Syntax: fileSyntax,
			Access: access,
			Target: Target{ImportPath: ip.ImportPath, FileName: fileSyntax.Name},
		}, nil
	}
	return File{}, ErrFileNotFound
}

func (ip *InternalPackage) ModulePath() string { return ip.modulePath }

// SymbolAtTypesObject returns the symbol declaring obj, matching on
// object identity rather than on any name, or ErrSymbolNotFound.
func (ip *InternalPackage) SymbolAtTypesObject(obj types.Object) (Symbol, error) {
	for _, sym := range ip.AllSymbols() {
		if sym.TypesObject() == obj {
			return sym, nil
		}
	}
	return Symbol{}, ErrSymbolNotFound
}

func (ip *InternalPackage) Target() Target { return Target{ImportPath: ip.ImportPath} }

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

// Package is the shared surface for whoever must treat an internal
// package and a dependency alike. Today only reading capabilities that
// does not require type identity.
type Package interface {
	AllFiles() []File
	AllSymbols() []Symbol
	FileAt(fileName string) (File, error)
	Target() Target
	ModulePath() string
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

// Symbol is one top-level declaration within a File. Ident is the
// identifier declaring it, resolved at construction: a grouped
// ValueSpec declares several, and only the constructor knows which one
// this Symbol addresses.
type Symbol struct {
	FileSet    *token.FileSet
	FileSource []byte
	Decl       ast.Decl
	Spec       ast.Spec
	Ident      *ast.Ident
	doc        *ast.CommentGroup
	TypesInfo  *types.Info // nil when this symbol's file was never type-checked

	Kind   SymbolKind
	Access FileAccess
	Target Target
}

// Directives returns every compiler directive (e.g. "go:generate")
// found in the symbol's own doc comment.
func (s *Symbol) Directives() []string {
	if s.doc == nil {
		return nil
	}
	var directives []string
	for _, comment := range s.doc.List {
		if _, ok := ast.ParseDirective(comment.Slash, comment.Text); ok {
			directive, _ := strings.CutPrefix(comment.Text, "//")
			directives = append(directives, directive)
		}
	}
	return directives
}

// Doc returns the symbol's own doc comment.
func (s *Symbol) Doc() string {
	if s.doc == nil {
		return ""
	}
	return s.doc.Text()
}

// IsReferenceOf reports whether s's own declaration mentions obj.
// Scoped to specOrDecl, so a reference from one member of a grouped
// const/var block is not attributed to members declared in sibling
// specs. Names sharing a single spec ("var a, b = 1, f()") share that
// node, and so report alike. Nothing narrower exists to scope to when
// one expression supplies several names.
// obj is a declared object. A use of a method or a field of an
// instantiated generic type is a reference to the declared one.
func (s *Symbol) IsReferenceOf(obj types.Object) bool {
	if s.TypesInfo == nil {
		return false
	}
	found := false
	ast.Inspect(s.specOrDecl(), func(n ast.Node) bool {
		if found {
			return false
		}
		ident, ok := n.(*ast.Ident)
		isReference := ok && originOf(s.TypesInfo.Uses[ident]) == obj
		if isReference {
			found = true
		}
		return !found
	})
	return found
}

// IsTypeChecked reports whether s resolves to a go/types object.
func (s *Symbol) IsTypeChecked() bool { return s.TypesInfo != nil }

// Signature slices Symbol's own declaration header straight out of
// FileSource: the func/method header up to its body's opening brace, or
// the bare declaration line for a type/var/const member — doc comment
// excluded either way. Never touches go/types, so it's identical for
// type-checked and adhoc symbols alike.
func (s *Symbol) Signature() string {
	node := s.specOrDecl()
	if node == nil {
		return ""
	}
	// A func's own declaration carries its keyword; a spec's belongs to
	// the GenDecl above it.
	keyword := ""
	if d, ok := s.Decl.(*ast.GenDecl); ok {
		keyword = d.Tok.String() + " "
	}
	start, end := node.Pos(), node.End()
	switch n := node.(type) {
	case *ast.FuncDecl:
		if n.Body != nil {
			end = n.Body.Lbrace
		}
	case *ast.TypeSpec:
		switch t := n.Type.(type) {
		case *ast.StructType:
			end = t.Fields.Opening
		case *ast.InterfaceType:
			end = t.Methods.Opening
		}
	case *ast.ValueSpec:
		// One spec can declare several names ("var a, b = 1, 2"), but a
		// Symbol is one of them, so the spec's own text would name
		// siblings this target does not address. Rendered from the
		// symbol's own identifier instead, plus the type the spec
		// shares.
		signature := keyword + s.Ident.Name
		if n.Type != nil {
			signature += " " + s.sourceBetween(n.Type.Pos(), n.Type.End())
		}
		return signature
	}
	return keyword + s.sourceBetween(start, end)
}

// Source returns s's complete text as written, doc comment and body
// included — the opposite of Signature, which strips both.
func (s *Symbol) Source() string {
	node := s.specOrDecl()
	if node == nil {
		return ""
	}
	start, end := node.Pos(), node.End()
	// An ungrouped declaration owns its keyword, which sits on the
	// GenDecl rather than the spec. Without this the keyword appears
	// only when a doc comment happens to precede it.
	if gd, ok := s.Decl.(*ast.GenDecl); ok && !gd.Lparen.IsValid() {
		start = gd.Pos()
	}
	if s.doc != nil {
		start = s.doc.Pos()
	}
	return s.sourceBetween(start, end)
}

// TypesObject returns the types.Object s declares, or nil when s is not
// type-checked.
func (s *Symbol) TypesObject() types.Object {
	if s.TypesInfo == nil || s.Ident == nil {
		return nil
	}
	return s.TypesInfo.Defs[s.Ident]
}

// sourceBetween returns FileSource between start and end, trimmed of
// trailing whitespace, or "" when the range falls outside it.
func (s *Symbol) sourceBetween(start, end token.Pos) string {
	startOff, endOff := s.FileSet.Position(start).Offset, s.FileSet.Position(end).Offset
	if startOff < 0 || endOff > len(s.FileSource) || startOff > endOff {
		return ""
	}
	return strings.TrimRight(string(s.FileSource[startOff:endOff]), " \t\n")
}

// specOrDecl returns the narrowest node Symbol occupies: its spec when
// it has one, its whole declaration otherwise. Spec is nil only for a
// FuncDecl, which owns its declaration outright.
func (s *Symbol) specOrDecl() ast.Node {
	if s.Spec != nil {
		return s.Spec
	}
	return s.Decl
}

// SymbolKind classifies a top-level declaration
type SymbolKind int

const (
	KindUnknown SymbolKind = iota
	KindFunc
	KindMethod
	KindType
	KindVar
	KindConst
)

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

// Syntax is the parsed content of one source file. The file belongs to
// a type-checked PackageVariant, to an ExternalPackage, which has syntax
// only, or to no build. In the last case it is an adhoc file, and Reason
// tells how the loader found its import path.
type Syntax struct {
	Name    string // bar.go
	AbsPath string // /abs/path/to/foo/bar.go

	FileSet     *token.FileSet
	Ast         *ast.File
	TypesInfo   *types.Info // nil when this file was never type-checked
	BuildTags   []string    // Extracted build directives (e.g. "//go:build ignore")
	Source      []byte
	Diagnostics []FileDiagnostic   // This file's own parse and type errors
	Reason      loader.AdhocReason // "" for a compiled file; set only for adhoc
}

func (fn *Syntax) isGenerated() bool { return ast.IsGenerated(fn.Ast) }

// NewInternalPackage builds an InternalPackage from prod/xtest/adhoc,
// erroring only if none of them are present.
func NewInternalPackage(importPath, modulePath, dirPath string, prod, xtest *PackageVariant, adhoc map[string]*Syntax) (*InternalPackage, error) {
	if prod == nil && xtest == nil && len(adhoc) == 0 {
		return nil, fmt.Errorf("internal package needs at least one of prod, xtest, or adhoc")
	}
	if modulePath == "" {
		return nil, fmt.Errorf("internal package %q has no module path", importPath)
	}
	return &InternalPackage{
		ImportPath:  importPath,
		modulePath:  modulePath,
		DirPath:     dirPath,
		Loaded:      &LoadedPackages{Prod: prod, XTest: xtest},
		ParsedAdhoc: adhoc,
	}, nil
}

// NewSymbol builds a Symbol declared by ident within file, extracting
// Access, FileSet, FileSource, TypesInfo, and the package/file portion
// of Target from it.
func NewSymbol(file File, decl ast.Decl, spec ast.Spec, kind SymbolKind, recv string, ident *ast.Ident) Symbol {
	return Symbol{
		Access:     file.Access,
		FileSet:    file.Syntax.FileSet,
		FileSource: file.Syntax.Source,
		TypesInfo:  file.Syntax.TypesInfo,
		Decl:       decl,
		Spec:       spec,
		Ident:      ident,
		Kind:       kind,
		doc:        declDoc(decl, spec),
		Target: Target{
			ImportPath: file.Target.ImportPath,
			FileName:   file.Target.FileName,
			SymbolRecv: recv,
			SymbolName: ident.Name,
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
		return []Symbol{NewSymbol(file, d, nil, kind, recv, d.Name)}
	case *ast.GenDecl:
		kind, ok := newSymbolKind(d.Tok)
		if !ok {
			return nil // ImportSpec, ignored
		}
		var symbols []Symbol
		for _, spec := range d.Specs {
			for _, ident := range specIdents(spec) {
				symbols = append(symbols, NewSymbol(file, d, spec, kind, "", ident))
			}
		}
		return symbols
	}
	return nil
}

// NewSyntax builds a Syntax for absPath from astFile and src.
func NewSyntax(absPath string, astFile *ast.File, fset *token.FileSet, src []byte, typesInfo *types.Info, diags []FileDiagnostic) *Syntax {
	return &Syntax{
		Name:        filepath.Base(absPath),
		AbsPath:     absPath,
		FileSet:     fset,
		Ast:         astFile,
		TypesInfo:   typesInfo,
		Source:      src,
		Diagnostics: diags,
	}
}

// declDoc resolves a declaration's doc comment: the spec's own, for a
// grouped const/var member carrying its own leading comment, falling
// back to the enclosing decl's — which is where the parser attaches an
// ungrouped declaration's comment, and where a whole group's shared
// comment lives.
func declDoc(decl ast.Decl, spec ast.Spec) *ast.CommentGroup {
	switch sp := spec.(type) {
	case *ast.TypeSpec:
		if sp.Doc != nil {
			return sp.Doc
		}
	case *ast.ValueSpec:
		if sp.Doc != nil {
			return sp.Doc
		}
	}
	switch d := decl.(type) {
	case *ast.FuncDecl:
		return d.Doc
	case *ast.GenDecl:
		return d.Doc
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

// originOf gives the declared method or field for one of an instantiated
// generic type, and gives each other object back.
func originOf(obj types.Object) types.Object {
	switch obj := obj.(type) {
	case *types.Func:
		return obj.Origin()
	case *types.Var:
		return obj.Origin()
	}
	return obj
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

// specIdents returns every identifier a GenDecl spec declares. One for
// a TypeSpec, one or more for a ValueSpec grouping several names on one
// line (e.g. "var a, b int").
func specIdents(spec ast.Spec) []*ast.Ident {
	switch s := spec.(type) {
	case *ast.TypeSpec:
		return []*ast.Ident{s.Name}
	case *ast.ValueSpec:
		return s.Names
	}
	return nil
}
