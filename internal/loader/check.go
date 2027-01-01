package loader

import (
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/scanner"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/gcexportdata"
	"golang.org/x/tools/go/packages"
)

type importerFunc func(path string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }

// testCheck tells when the check takes the Test files of a package, or that it
// leaves out the Test files and the XTest files.
type testCheck int

const (
	checkTestsAfterNormalFiles testCheck = iota
	checkTestsWithNormalFiles            // a Test file can add a method to a generic type of the normal files
	leaveOutTestsAndXTests               // as above, but a Test file also imports a package that depends on this package
)

// workspaceCheck is the type check of the packages of one load. Each import
// path has one *types.Package, and each importer gets that one.
type workspaceCheck struct {
	cfg                   Config
	files                 map[string]*File             // by absolute path
	workspaceByImportPath map[string]*workspacePackage // the packages of the load, by import path
	exports               map[string]*packages.Package // the direct dependencies with their export files, by import path
	// the packages that the reader of the export data made, and the workspace
	// packages that it must use, by import path
	exportDataTypes map[string]*types.Package
	sizes           types.Sizes
}

// checkNormalFiles type-checks the normal files of p, and first each package
// that they import. It does this one time, and gives an error when p imports
// itself through other packages.
//
// The type checker panics when a later file adds a method to a generic type
// that the code already instantiates. So when a Test file does this, the check
// takes the Test files together with the normal files. That is not possible
// when a Test file also imports a package that depends on p. Then the check
// leaves out all the _test.go files of p, and one error tells this. p.testCheck
// keeps the decision.
func (c *workspaceCheck) checkNormalFiles(p *workspacePackage) (*types.Package, error) {
	switch {
	case p.isCheckingNormalFiles():
		return nil, errors.New("import cycle")
	case p.hasTypes():
		return p.listed.Types, nil
	}
	c.startCheck(p)

	normal, tests := c.normalAndTestOrXTestFiles(p)
	typeName := maybeGenericTypeWithTestMethod(normal, tests)
	canCheckTestsAfterNormalFiles := typeName == ""
	canCheckTestsWithNormalFiles := !hasTestImportCycle(p)
	switch {
	case canCheckTestsAfterNormalFiles:
		p.testCheck = checkTestsAfterNormalFiles
		p.checkFiles(normal)
	case canCheckTestsWithNormalFiles:
		p.testCheck = checkTestsWithNormalFiles
		p.checkFiles(slices.Concat(normal, tests))
	default:
		p.testCheck = leaveOutTestsAndXTests
		p.listed.GoFiles = slices.DeleteFunc(p.listed.GoFiles, isTestOrXTestFile) // they become adhoc files
		p.listed.Errors = append(p.listed.Errors, packages.Error{
			Msg: fmt.Sprintf("the loader does not type-check the _test.go files of this package. "+
				"They declare a method on %s, which is a generic type or an alias, and import a package that depends on this package. "+
				"Remove the import, or move the method to a file that is not a _test.go file.", typeName),
			Kind: packages.ListError,
		})
		p.checkFiles(normal)
	}
	return p.listed.Types, nil
}

// checkTestAndXTestFiles adds the Test files of p to its package, if
// checkNormalFiles did not, and then type-checks its XTest package. It does
// neither when the check leaves them out. It gives the packages that the check
// took: p, and its XTest package if the check did not leave it out.
func (c *workspaceCheck) checkTestAndXTestFiles(p *workspacePackage) []*workspacePackage {
	if p.testCheck == leaveOutTestsAndXTests {
		return []*workspacePackage{p}
	}
	_, tests := c.normalAndTestOrXTestFiles(p)
	if p.testCheck == checkTestsAfterNormalFiles && len(tests) > 0 {
		p.checkFiles(tests)
		c.reportImportNameConflicts(p.listed)
	}
	if p.xTest != nil {
		c.startCheck(p.xTest)
		_, xTests := c.normalAndTestOrXTestFiles(p.xTest)
		p.xTest.checkFiles(xTests)
	}
	return p.withXTest()
}

// importPackage gives the types of the package that pkg imports as path. The
// type checker puts an error of importPackage at the import.
func (c *workspaceCheck) importPackage(pkg *packages.Package, path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	// This does not use pkg.Imports: go/packages removes an import from it
	// that closes an import cycle.
	if p := c.workspaceByImportPath[path]; p != nil {
		return c.checkNormalFiles(p)
	}
	dep := pkg.Imports[path]
	if dep == nil {
		return nil, errors.New("go list gives no package for this import")
	}
	if len(dep.Errors) > 0 {
		return nil, errors.New(dep.Errors[0].Msg)
	}
	return c.readDependency(dep)
}

// isInTestOrXTestFile reports whether pos is in a _test.go file.
func (c *workspaceCheck) isInTestOrXTestFile(pos token.Pos) bool {
	file := c.cfg.Fset.File(pos)
	return file != nil && isTestOrXTestFile(file.Name())
}

// listExportFiles asks go list for the export files of the direct dependencies,
// which makes the go command compile them, and for the sizes of the types.
func (c *workspaceCheck) listExportFiles() error {
	importPaths := map[string]bool{"unsafe": true} // so that the list always gives the sizes
	for _, p := range c.workspaceByImportPath {
		for _, pkg := range p.withXTest() {
			for _, imported := range pkg.listed.Imports {
				isInWorkspace := c.workspaceByImportPath[imported.PkgPath] != nil
				if !isInWorkspace && len(imported.Errors) == 0 {
					importPaths[imported.PkgPath] = true
				}
			}
		}
	}
	listed, err := packages.Load(&packages.Config{
		Mode:    packages.NeedName | packages.NeedExportFile | packages.NeedTypesSizes,
		Context: c.cfg.Context,
		Dir:     c.cfg.RootDir,
		Overlay: c.cfg.Overlay,
	}, slices.Sorted(maps.Keys(importPaths))...)
	if err != nil {
		return fmt.Errorf("load of the dependencies failed: %w", err)
	}
	c.exports = make(map[string]*packages.Package, len(listed))
	for _, dep := range listed {
		c.exports[dep.PkgPath] = dep
		c.sizes = dep.TypesSizes
	}
	return nil
}

// normalAndTestOrXTestFiles gives each listed file of p one time, in two
// groups. The second group has the Test files of a package, or the files of an
// XTest package.
func (c *workspaceCheck) normalAndTestOrXTestFiles(p *workspacePackage) (normal, testsOrXTests []*File) {
	for i, absPath := range p.listed.GoFiles {
		// go/packages can add the file of an error a second time.
		isRepeated := slices.Contains(p.listed.GoFiles[:i], absPath)
		if isRepeated {
			continue
		}
		if isTestOrXTestFile(absPath) {
			testsOrXTests = append(testsOrXTests, c.files[absPath])
		} else {
			normal = append(normal, c.files[absPath])
		}
	}
	return normal, testsOrXTests
}

// prepareExportDataTypes gives the reader of the export data our version of
// each package of the load that dep imports, directly or not. Else the reader
// makes a second version.
func (c *workspaceCheck) prepareExportDataTypes(dep *packages.Package, seen map[*packages.Package]bool) error {
	if seen[dep] {
		return nil
	}
	seen[dep] = true
	for _, imported := range dep.Imports {
		p := c.workspaceByImportPath[imported.PkgPath]
		if p == nil {
			if err := c.prepareExportDataTypes(imported, seen); err != nil {
				return err
			}
			continue
		}
		pkgTypes, err := c.checkNormalFiles(p)
		if err != nil {
			return err
		}
		c.exportDataTypes[imported.PkgPath] = pkgTypes
	}
	return nil
}

// readDependency gives the types of dep from its export data.
func (c *workspaceCheck) readDependency(dep *packages.Package) (*types.Package, error) {
	// A read makes an incomplete package for each dependency of dep.
	if alreadyRead := c.exportDataTypes[dep.PkgPath]; alreadyRead != nil && alreadyRead.Complete() {
		return alreadyRead, nil
	}
	if err := c.prepareExportDataTypes(dep, map[*packages.Package]bool{}); err != nil {
		return nil, err
	}
	export := c.exports[dep.PkgPath]
	if !hasExportFile(export) {
		pathOrError := dep.PkgPath
		if export != nil && len(export.Errors) > 0 {
			pathOrError = export.Errors[0].Msg
		}
		return nil, fmt.Errorf("the dependency does not compile: %s. Tell the user.", pathOrError)
	}
	file, err := os.Open(export.ExportFile)
	if err != nil {
		return nil, fmt.Errorf("cannot open the export data of %s: %w", dep.PkgPath, err)
	}
	defer file.Close()
	reader, err := gcexportdata.NewReader(file)
	if err != nil {
		return nil, fmt.Errorf("cannot read the export data of %s: %w", dep.PkgPath, err)
	}
	pkg, err := gcexportdata.Read(reader, c.cfg.Fset, c.exportDataTypes, dep.PkgPath)
	if err != nil {
		return nil, fmt.Errorf("cannot read the export data of %s: %w", dep.PkgPath, err)
	}
	return pkg, nil
}

// reportHiddenTestNames adds an error to pkg for each use of a name that a Test
// file declares and that pkg cannot see. The go command compiles a package
// without its Test files for other packages. Here each importer gets the
// package with its Test files, so the type checker can accept such a use.
func (c *workspaceCheck) reportHiddenTestNames(pkg *packages.Package) {
	for ident, obj := range pkg.TypesInfo.Uses {
		isTestOrXTestName := obj.Pkg() != nil && c.isInTestOrXTestFile(obj.Pos())
		if !isTestOrXTestName {
			continue
		}
		isFromSameFolder := obj.Pkg() == pkg.Types || obj.Pkg().Path() == pkg.ForTest
		isVisible := isFromSameFolder && c.isInTestOrXTestFile(ident.Pos())
		if !isVisible {
			pkg.Errors = append(pkg.Errors, packages.Error{
				Pos:  c.cfg.Fset.Position(ident.Pos()).String(),
				Msg:  fmt.Sprintf("undefined: %s (a _test.go file of %s declares it, and only the tests of that package can use it)", ident.Name, obj.Pkg().Path()),
				Kind: packages.TypeError,
			})
		}
	}
}

// reportImportNameConflicts adds an error to pkg for each name that a Test file
// declares and that a normal file has from an import. The type checker compares
// these names only between the files that it checks together.
func (c *workspaceCheck) reportImportNameConflicts(pkg *packages.Package) {
	scope := pkg.Types.Scope()
	for fileScope := range scope.Children() {
		if c.isInTestOrXTestFile(fileScope.Pos()) {
			continue
		}
		for _, name := range fileScope.Names() {
			if name == "C" {
				continue // import "C" declares no name for the compiler
			}
			declared := scope.Lookup(name)
			isDeclaredInTest := declared != nil && c.isInTestOrXTestFile(declared.Pos())
			if isDeclaredInTest {
				pkg.Errors = append(pkg.Errors, packages.Error{
					Pos:  c.cfg.Fset.Position(declared.Pos()).String(),
					Msg:  fmt.Sprintf("%s already declared through an import in %s", name, filepath.Base(c.cfg.Fset.File(fileScope.Pos()).Name())),
					Kind: packages.TypeError,
				})
			}
		}
	}
}

// reportMissingBodies adds an error to pkg for each function with no body. The
// compiler reports them, but the type checker reports only init and the generic
// functions. A go:linkname directive allows a function with no body, and so does
// the name "_". The bodies can be outside the Go files of a package that has
// files of another language, uses cgo, or has a go:wasmimport directive. Such a
// package gets no error. A package with a syntax error also gets none, like in
// the compiler.
func (c *workspaceCheck) reportMissingBodies(pkg *packages.Package) {
	hasOtherLanguage := len(pkg.OtherFiles) > 0
	hasSyntaxError := slices.ContainsFunc(pkg.Errors, func(err packages.Error) bool { return err.Kind == packages.ParseError })
	if hasOtherLanguage || hasSyntaxError {
		return
	}
	hasLinkname := map[string]bool{} // by function name
	for _, file := range pkg.Syntax {
		if canHaveBodiesOutsideGo(file) {
			return
		}
		for _, name := range directiveArgs(file, "//go:linkname") {
			hasLinkname[name] = true
		}
	}
	for _, file := range pkg.Syntax {
		for _, decl := range file.Decls {
			funcDecl, ok := decl.(*ast.FuncDecl)
			if !ok || funcDecl.Body != nil {
				continue
			}
			name := funcDecl.Name.Name
			isReportedByChecker := name == "init" || isGeneric(funcDecl.Type.TypeParams)
			canLackBody := name == "_" || hasLinkname[name]
			if !isReportedByChecker && !canLackBody {
				pkg.Errors = append(pkg.Errors, packages.Error{
					Pos:  c.cfg.Fset.Position(funcDecl.Name.Pos()).String(),
					Msg:  "missing function body",
					Kind: packages.TypeError,
				})
			}
		}
	}
}

// startCheck gives p its empty types, and the checker that fills them. The
// checker adds each error to p.listed, and checks no call into C.
func (c *workspaceCheck) startCheck(p *workspacePackage) {
	pkg := p.listed
	pkg.Types = types.NewPackage(pkg.PkgPath, pkg.Name)
	pkg.TypesInfo = &types.Info{
		Defs: map[*ast.Ident]types.Object{},
		Uses: map[*ast.Ident]types.Object{},
	}
	config := &types.Config{
		FakeImportC: true,
		Sizes:       c.sizes,
		Importer: importerFunc(func(path string) (*types.Package, error) {
			return c.importPackage(pkg, path)
		}),
		Error: func(err error) {
			if typeErr, ok := errors.AsType[types.Error](err); ok {
				pkg.Errors = append(pkg.Errors, packages.Error{
					Pos:  typeErr.Fset.Position(typeErr.Pos).String(),
					Msg:  typeErr.Msg,
					Kind: packages.TypeError,
				})
			}
		},
	}
	if pkg.Module != nil && pkg.Module.GoVersion != "" {
		config.GoVersion = "go" + pkg.Module.GoVersion
	}
	p.checker = types.NewChecker(config, c.cfg.Fset, pkg.Types, pkg.TypesInfo)
}

// workspacePackage is a package with its Test files, or an XTest package. The
// check takes the normal files of all the packages first, and then the _test.go
// files. So a _test.go file can import a package that imports the tested
// package. testCheck gives the exceptions.
type workspacePackage struct {
	listed *packages.Package // the package from go list; the check adds the syntax, the types and the errors
	xTest  *workspacePackage // the XTest package, or nil

	checker   *types.Checker
	testCheck testCheck // the decision of checkNormalFiles
}

// checkFiles type-checks files, and adds their declarations to p.listed.Types.
// It also adds their syntax and their syntax errors to p.listed.
func (p *workspacePackage) checkFiles(files []*File) {
	var syntax []*ast.File
	for _, file := range files {
		syntax = append(syntax, file.Syntax)
		for _, syntaxErr := range file.SyntaxErrors {
			p.listed.Errors = append(p.listed.Errors, packages.Error{
				Pos:  syntaxErr.Pos.String(),
				Msg:  syntaxErr.Msg,
				Kind: packages.ParseError,
			})
		}
	}
	p.listed.Syntax = append(p.listed.Syntax, syntax...)
	_ = p.checker.Files(syntax) // startCheck collects the errors
}

// hasTypes reports whether p has types. They can be incomplete: see
// isCheckingNormalFiles.
func (p *workspacePackage) hasTypes() bool {
	return p.listed.Types != nil
}

// isCheckingNormalFiles reports whether the check of the normal files of p
// started and is not complete.
func (p *workspacePackage) isCheckingNormalFiles() bool {
	return p.hasTypes() && !p.listed.Types.Complete()
}

// withXTest gives p and, when p has one, its XTest package.
func (p *workspacePackage) withXTest() []*workspacePackage {
	if p.xTest == nil {
		return []*workspacePackage{p}
	}
	return []*workspacePackage{p, p.xTest}
}

// IsXTest reports whether pkg is the XTest package of a folder.
func IsXTest(pkg *packages.Package) bool {
	return pkg.ForTest != "" && pkg.ForTest != pkg.PkgPath
}

// canHaveBodiesOutsideGo reports whether the functions of file can have their
// bodies outside the Go files: file uses cgo or has a go:wasmimport directive.
func canHaveBodiesOutsideGo(file *ast.File) bool {
	return slices.ContainsFunc(file.Imports, isCgoImport) || len(directiveArgs(file, "//go:wasmimport")) > 0
}

// checkPackages type-checks the packages of listed, which has only the
// metadata of go list. It adds their syntax, types and errors. It gives one
// package for the normal files and the Test files of a folder, and one for the
// XTest files. It also gives the source of each file.
func checkPackages(cfg Config, listed []*packages.Package) ([]*packages.Package, map[string][]byte, error) {
	c := &workspaceCheck{
		cfg:                   cfg,
		workspaceByImportPath: groupByImportPath(listed),
		exportDataTypes:       map[string]*types.Package{},
	}
	var paths []string
	for _, p := range c.workspaceByImportPath {
		for _, pkg := range p.withXTest() {
			paths = append(paths, pkg.listed.GoFiles...)
		}
	}
	src, err := readFileSource(paths, cfg.Overlay)
	if err != nil {
		return nil, nil, err
	}
	c.files = parseFiles(cfg.Fset, src)
	if err := c.listExportFiles(); err != nil {
		return nil, nil, err
	}

	// The order of the check decides which package of an import cycle has the
	// error, so it must not change between two loads.
	importPaths := slices.Sorted(maps.Keys(c.workspaceByImportPath))
	for _, importPath := range importPaths {
		// The only error is an import cycle, and no check is in progress here.
		_, _ = c.checkNormalFiles(c.workspaceByImportPath[importPath])
	}
	var checked []*packages.Package
	for _, importPath := range importPaths {
		p := c.workspaceByImportPath[importPath]
		checkedPackages := c.checkTestAndXTestFiles(p)
		for _, pkg := range checkedPackages {
			c.reportHiddenTestNames(pkg.listed)
			c.reportMissingBodies(pkg.listed)
			pkg.listed.Errors = uniqueErrors(cfg.RootDir, pkg.listed.Errors)
			checked = append(checked, pkg.listed)
		}
	}
	return checked, src, nil
}

// directiveArgs gives the first argument of each directive of file with this
// name.
func directiveArgs(file *ast.File, name string) []string {
	var args []string
	for _, group := range file.Comments {
		for _, comment := range group.List {
			fields := strings.Fields(comment.Text)
			hasNameAndArg := len(fields) >= 2 && fields[0] == name
			if hasNameAndArg {
				args = append(args, fields[1])
			}
		}
	}
	return args
}

// firstTypeWithMethod gives the first name of typeNames that is the receiver
// type of a method of files, or "".
func firstTypeWithMethod(typeNames map[string]bool, files []*File) string {
	for _, file := range files {
		for _, decl := range file.Syntax.Decls {
			funcDecl, ok := decl.(*ast.FuncDecl)
			if !ok || !isMethod(funcDecl) {
				continue
			}
			if typeName := receiverTypeName(funcDecl); typeNames[typeName] {
				return typeName
			}
		}
	}
	return ""
}

// groupByImportPath joins the packages that go list gives for one folder. It
// drops the test binary. When a package has Test files, go list gives it two
// times, and the one with the Test files also has each normal file.
func groupByImportPath(listed []*packages.Package) map[string]*workspacePackage {
	grouped := map[string]*workspacePackage{}
	for _, pkg := range listed {
		if isTestBinary(pkg) {
			continue
		}
		// An XTest package goes with the package that it tests.
		importPath := cmp.Or(pkg.ForTest, pkg.PkgPath)
		p := grouped[importPath]
		if p == nil {
			p = &workspacePackage{}
			grouped[importPath] = p
		}
		hasNoPackageYet := p.listed == nil
		switch {
		case IsXTest(pkg):
			p.xTest = &workspacePackage{listed: pkg}
		case hasNoPackageYet:
			p.listed = pkg
		default: // the same package, with or without its Test files
			listErrors := slices.Concat(p.listed.Errors, pkg.Errors)
			if hasTestFiles(pkg) {
				p.listed = pkg
			}
			p.listed.Errors = listErrors
		}
	}
	return grouped
}

// hasExportFile reports whether export has an export file. A package that does
// not compile has none. export is nil when go list did not give the package.
func hasExportFile(export *packages.Package) bool {
	return export != nil && export.ExportFile != ""
}

// hasTestFiles reports whether pkg has its Test files. go list gives the same
// package without them too. The result is false for an XTest package.
func hasTestFiles(pkg *packages.Package) bool {
	return pkg.ForTest == pkg.PkgPath
}

// hasTestImportCycle reports whether a Test file of p imports a package that
// depends on p. go list finds this. The Imports cannot tell it, because
// go/packages removes from them an import that closes a cycle.
func hasTestImportCycle(p *workspacePackage) bool {
	return slices.ContainsFunc(p.listed.Errors, func(err packages.Error) bool {
		return err.Kind == packages.ListError && strings.HasPrefix(err.Msg, "import cycle not allowed in test")
	})
}

// isAlias reports whether spec declares an alias: type A = B.
func isAlias(spec *ast.TypeSpec) bool {
	return spec.Assign.IsValid()
}

// isCgoImport reports whether spec is import "C".
func isCgoImport(spec *ast.ImportSpec) bool {
	return spec.Path.Value == `"C"`
}

// isGeneric reports whether a declaration with these type parameters is generic.
func isGeneric(typeParams *ast.FieldList) bool {
	return typeParams != nil
}

// isMethod reports whether decl has a receiver. The receiver list is empty in
// code with a syntax error: func () name().
func isMethod(decl *ast.FuncDecl) bool {
	return decl.Recv != nil && len(decl.Recv.List) > 0
}

// isTestBinary reports whether pkg is the main package that go list makes to
// run the tests of a package. Its import path is the path of that package with
// the suffix ".test". A command in a folder with this suffix has such a path
// too, but its Go files are in its folder. The file of a test binary is in the
// build cache.
func isTestBinary(pkg *packages.Package) bool {
	isOutsideFolder := func(absPath string) bool { return filepath.Dir(absPath) != pkg.Dir }
	return strings.HasSuffix(pkg.PkgPath, ".test") && slices.ContainsFunc(pkg.GoFiles, isOutsideFolder)
}

// isTestOrXTestFile reports whether the Go file at absPath is a _test.go file.
func isTestOrXTestFile(absPath string) bool {
	return strings.HasSuffix(absPath, "_test.go")
}

// maybeGenericTypeWithTestMethod gives the name of a generic type of normal, or
// of an alias of normal or tests, that has a method in tests, or "". Each alias
// counts: in code with an error, an alias can name a generic type without type
// arguments. The type checker then adds the method to that type, and only the
// types can tell what the alias names. A generic type that tests declares does
// not count, because normal cannot instantiate it.
func maybeGenericTypeWithTestMethod(normal, tests []*File) string {
	mayBeGeneric := map[string]bool{}
	for _, spec := range typeSpecs(normal) {
		if isGeneric(spec.TypeParams) || isAlias(spec) {
			mayBeGeneric[spec.Name.Name] = true
		}
	}
	for _, spec := range typeSpecs(tests) {
		if isAlias(spec) {
			mayBeGeneric[spec.Name.Name] = true
		}
	}
	return firstTypeWithMethod(mayBeGeneric, tests)
}

// parseFiles gives the parsed file of each source, by absolute path.
func parseFiles(fset *token.FileSet, src map[string][]byte) map[string]*File {
	files := map[string]*File{}
	for absPath, source := range src {
		syntax, err := parseFile(fset, absPath, source)
		syntaxErrors, _ := errors.AsType[scanner.ErrorList](err) // the parser gives no other error for a source in memory
		files[absPath] = &File{Syntax: syntax, SyntaxErrors: syntaxErrors}
	}
	return files
}

// receiverTypeName gives the name of the receiver type of method, or "" in code
// with an error.
func receiverTypeName(method *ast.FuncDecl) string {
	receiver := ast.Unparen(method.Recv.List[0].Type)
	if star, ok := receiver.(*ast.StarExpr); ok {
		receiver = ast.Unparen(star.X)
	}
	switch indexed := receiver.(type) {
	case *ast.IndexExpr:
		receiver = indexed.X
	case *ast.IndexListExpr:
		receiver = indexed.X
	}
	if name, ok := receiver.(*ast.Ident); ok {
		return name.Name
	}
	return ""
}

// typeSpecs gives each type declaration at the top level of files.
func typeSpecs(files []*File) []*ast.TypeSpec {
	var specs []*ast.TypeSpec
	for _, file := range files {
		for _, decl := range file.Syntax.Decls {
			genDecl, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range genDecl.Specs {
				if typeSpec, ok := spec.(*ast.TypeSpec); ok {
					specs = append(specs, typeSpec)
				}
			}
		}
	}
	return specs
}

// uniqueErrors gives each error one time. go list and the parser report the
// same syntax error. The check of the normal files and the check of the Test
// files report the same initialization cycle. The position of an error of go
// list can be relative to rootDir. The error of the parser stays, not the one
// of go list, because its kind tells that it is a problem of a file.
func uniqueErrors(rootDir string, errs []packages.Error) []packages.Error {
	slices.SortStableFunc(errs, func(a, b packages.Error) int {
		return cmp.Compare(b.Kind, a.Kind) // ParseError comes before ListError
	})
	type problem struct{ pos, msg string }
	seen := map[problem]bool{}
	return slices.DeleteFunc(errs, func(err packages.Error) bool {
		pos := err.Pos
		isRelative := pos != "" && !filepath.IsAbs(pos)
		if isRelative {
			pos = filepath.Join(rootDir, pos)
		}
		key := problem{pos, err.Msg}
		found := seen[key]
		seen[key] = true
		return found
	})
}
