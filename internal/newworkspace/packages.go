package newworkspace

import (
	"errors"
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"github.com/pedropaccola/gomcp/internal/loader"
)

var (
	ErrFileNotFound   = errors.New("file not found")
	ErrSymbolNotFound = errors.New("symbol not found")
)

// File is a file of a Package, with its access and its target.
type File struct {
	*loader.File
	Access FileAccess
	Target Target
}

func (f *File) AllSymbols() []Symbol {
	var symbols []Symbol
	for _, decl := range f.Syntax.Decls {
		symbols = append(symbols, NewSymbols(*f, decl)...)
	}
	return symbols
}

func (f *File) Directives() []string {
	var directives []string
	for _, commentGroup := range f.Syntax.Comments {
		if commentGroup.Pos() >= f.Syntax.Package {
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
	return f.Syntax.Doc.Text()
}

func (f *File) IsTypeChecked() bool { return f.TypesInfo != nil }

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

// targetAt gives the target of the symbol whose declaration has the line of
// pos, or the target of f when no declaration has it. A symbol of a grouped
// declaration has only the lines of its own spec.
func (f *File) targetAt(pos token.Pos) Target {
	// A //line directive must not change the line.
	line := func(pos token.Pos) int { return f.FileSet.PositionFor(pos, false).Line }
	for _, sym := range f.AllSymbols() {
		node := sym.specOrDecl()
		hasLineOfPos := line(node.Pos()) <= line(pos) && line(pos) <= line(node.End())
		if hasLineOfPos {
			return sym.Target
		}
	}
	return f.Target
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

// Package is an internal package or an external package.
type Package struct {
	*loader.Package
	IsExternal bool
}

func (p *Package) AllFiles() []File {
	files := make([]File, 0, len(p.Files))
	for fileName, file := range p.Files {
		files = append(files, p.newFile(fileName, file))
	}
	return files
}

func (p *Package) AllSymbols() []Symbol {
	var symbols []Symbol
	for _, file := range p.AllFiles() {
		symbols = append(symbols, file.AllSymbols()...)
	}
	return symbols
}

// FileAt returns the file named fileName, or ErrFileNotFound.
func (p *Package) FileAt(fileName string) (File, error) {
	file, ok := p.Files[fileName]
	if !ok {
		return File{}, ErrFileNotFound
	}
	return p.newFile(fileName, file), nil
}

// SymbolAtTypesObject returns the symbol declaring obj, matching on
// object identity rather than on any name, or ErrSymbolNotFound.
func (p *Package) SymbolAtTypesObject(obj types.Object) (Symbol, error) {
	for _, sym := range p.AllSymbols() {
		if sym.TypesObject() == obj {
			return sym, nil
		}
	}
	return Symbol{}, ErrSymbolNotFound
}

func (p *Package) Target() Target { return Target{ImportPath: p.ImportPath} }

// newFile gives the File for file. The tools cannot write an external or a
// generated file.
func (p *Package) newFile(fileName string, file *loader.File) File {
	access := AccessWrite
	if p.IsExternal || ast.IsGenerated(file.Syntax) {
		access = AccessRead
	}
	return File{File: file, Access: access, Target: Target{ImportPath: p.ImportPath, FileName: fileName}}
}

// Symbol is one top-level declaration within a File. Ident is the
// identifier declaring it, resolved at construction: a grouped
// ValueSpec declares several, and only the constructor knows which one
// this Symbol addresses.
type Symbol struct {
	File   File
	Decl   ast.Decl
	Spec   ast.Spec
	Ident  *ast.Ident
	doc    *ast.CommentGroup
	Kind   SymbolKind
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
	if !s.File.IsTypeChecked() {
		return false
	}
	found := false
	ast.Inspect(s.specOrDecl(), func(n ast.Node) bool {
		if found {
			return false
		}
		ident, ok := n.(*ast.Ident)
		isReference := ok && originOf(s.File.TypesInfo.Uses[ident]) == obj
		if isReference {
			found = true
		}
		return !found
	})
	return found
}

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

// TypesObject returns the types.Object s declares, or nil when the file of
// s is not type-checked.
func (s *Symbol) TypesObject() types.Object {
	if !s.File.IsTypeChecked() {
		return nil
	}
	return s.File.TypesInfo.Defs[s.Ident]
}

// sourceBetween returns the source of the file between start and end, trimmed
// of trailing whitespace, or "" when the range falls outside it.
func (s *Symbol) sourceBetween(start, end token.Pos) string {
	startOff, endOff := s.File.FileSet.Position(start).Offset, s.File.FileSet.Position(end).Offset
	isRangeOfFile := 0 <= startOff && startOff <= endOff && endOff <= len(s.File.Source)
	if !isRangeOfFile {
		return ""
	}
	return strings.TrimRight(string(s.File.Source[startOff:endOff]), " \t\n")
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

// NewSymbol builds the Symbol that ident declares in file.
func NewSymbol(file File, decl ast.Decl, spec ast.Spec, kind SymbolKind, recv string, ident *ast.Ident) Symbol {
	return Symbol{
		File:  file,
		Decl:  decl,
		Spec:  spec,
		Ident: ident,
		Kind:  kind,
		doc:   declDoc(decl, spec),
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
