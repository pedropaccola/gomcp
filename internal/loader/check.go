package loader

import (
	"cmp"
	"errors"
	"fmt"
	"go/ast"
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
		return p.types, nil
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
		p.listErrors = append(p.listErrors, packages.Error{
			Msg: fmt.Sprintf("the loader does not type-check the _test.go files of this package. "+
				"They declare a method on %s, which is a generic type or an alias, and import a package that depends on this package. "+
				"Remove the import, or move the method to a file that is not a _test.go file.", typeName),
		})
		p.checkFiles(normal)
	}
	return p.types, nil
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
		c.reportImportNameConflicts(p)
	}
	if p.xTest != nil {
		c.startCheck(p.xTest)
		_, xTests := c.normalAndTestOrXTestFiles(p.xTest)
		p.xTest.checkFiles(xTests)
	}
	return p.withXTest()
}

// fileName gives the absolute path of the file of pos, or "".
func (c *workspaceCheck) fileName(pos token.Pos) string {
	if file := c.cfg.Fset.File(pos); file != nil {
		return file.Name()
	}
	return ""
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
	return isTestOrXTestFile(c.fileName(pos))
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

// parseMissingFiles parses each listed file of p that is not in c.files, and
// adds it there.
func (c *workspaceCheck) parseMissingFiles(p *workspacePackage) error {
	for _, absPath := range p.listed.GoFiles {
		if c.files[absPath] != nil {
			continue
		}
		file, err := parseFile(c.cfg, absPath)
		if err != nil {
			return err
		}
		c.files[absPath] = file
	}
	return nil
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

// reportHiddenTestNames reports each use in p of a name that a Test file
// declares and that p cannot see. The go command compiles a package without its
// Test files for other packages. Here each importer gets the package with its
// Test files, so the type checker can accept such a use.
func (c *workspaceCheck) reportHiddenTestNames(p *workspacePackage) {
	for ident, obj := range p.info.Uses {
		isTestOrXTestName := obj.Pkg() != nil && c.isInTestOrXTestFile(obj.Pos())
		if !isTestOrXTestName {
			continue
		}
		isFromSameFolder := obj.Pkg() == p.types || obj.Pkg().Path() == p.listed.ForTest
		isVisible := isFromSameFolder && c.isInTestOrXTestFile(ident.Pos())
		if !isVisible {
			c.reportTypeError(p, ident.Pos(), fmt.Sprintf("undefined: %s (a _test.go file of %s declares it, and only the tests of that package can use it)", ident.Name, obj.Pkg().Path()))
		}
	}
}

// reportImportNameConflicts reports each name that a Test file of p declares
// and that a normal file has from an import. The type checker compares these
// names only between the files that it checks together.
func (c *workspaceCheck) reportImportNameConflicts(p *workspacePackage) {
	scope := p.types.Scope()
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
				c.reportTypeError(p, declared.Pos(), fmt.Sprintf("%s already declared through an import in %s", name, filepath.Base(c.fileName(fileScope.Pos()))))
			}
		}
	}
}

// reportMissingBodies reports each function of p with no body. The
// compiler reports them, but the type checker reports only init and the generic
// functions. A go:linkname directive allows a function with no body, and so does
// the name "_". The bodies can be outside the Go files of a package that has
// files of another language, uses cgo, or has a go:wasmimport directive. Such a
// package gets no error. A package with a syntax error also gets none, like in
// the compiler.
func (c *workspaceCheck) reportMissingBodies(p *workspacePackage) {
	hasOtherLanguage := len(p.listed.OtherFiles) > 0
	if hasOtherLanguage {
		return
	}
	var files []*File
	for _, absPath := range p.listed.GoFiles {
		if file := c.files[absPath]; p.hasFileInCheck(file) {
			files = append(files, file)
		}
	}
	hasLinkname := map[string]bool{} // by function name
	for _, file := range files {
		if file.hasSyntaxError() || canHaveBodiesOutsideGo(file.Syntax) {
			return
		}
		for _, name := range directiveArgs(file.Syntax, "//go:linkname") {
			hasLinkname[name] = true
		}
	}
	for _, file := range files {
		for _, decl := range file.Syntax.Decls {
			funcDecl, ok := decl.(*ast.FuncDecl)
			if !ok || funcDecl.Body != nil {
				continue
			}
			name := funcDecl.Name.Name
			isReportedByChecker := name == "init" || isGeneric(funcDecl.Type.TypeParams)
			canLackBody := name == "_" || hasLinkname[name]
			if !isReportedByChecker && !canLackBody {
				c.reportTypeError(p, funcDecl.Name.Pos(), "missing function body")
			}
		}
	}
}

// reportTypeError adds a type error of p to the file of pos. It drops an error
// outside the files of p. The type checker gives one when p declares a name
// that it has from a dot import: after the error in p, it tells the other
// declaration.
func (c *workspaceCheck) reportTypeError(p *workspacePackage, pos token.Pos, msg string) {
	if file := c.files[c.fileName(pos)]; file != nil && p.hasFileInCheck(file) {
		file.report(DiagType, pos, msg)
	}
}

// startCheck gives p its empty types, and the checker that fills them. The
// checker reports each error at its file, and checks no call into C.
func (c *workspaceCheck) startCheck(p *workspacePackage) {
	p.types = types.NewPackage(p.listed.PkgPath, p.listed.Name)
	p.info = &types.Info{
		Defs: map[*ast.Ident]types.Object{},
		Uses: map[*ast.Ident]types.Object{},
	}
	config := &types.Config{
		FakeImportC: true,
		Sizes:       c.sizes,
		Importer: importerFunc(func(path string) (*types.Package, error) {
			return c.importPackage(p.listed, path)
		}),
		Error: func(err error) {
			if typeErr, ok := errors.AsType[types.Error](err); ok {
				c.reportTypeError(p, typeErr.Pos, typeErr.Msg)
			}
		},
	}
	if p.listed.Module != nil && p.listed.Module.GoVersion != "" {
		config.GoVersion = "go" + p.listed.Module.GoVersion
	}
	p.checker = types.NewChecker(config, c.cfg.Fset, p.types, p.info)
}

// workspacePackage is a package with its Test files, or an XTest package. The
// check takes the normal files of all the packages first, and then the _test.go
// files. So a _test.go file can import a package that imports the tested
// package. testCheck gives the exceptions.
type workspacePackage struct {
	listed     *packages.Package // the metadata of go list
	xTest      *workspacePackage // the XTest package, or nil
	listErrors []packages.Error  // the package problems from go list and the loader, also for the XTest package

	// startCheck sets these.
	checker *types.Checker
	types   *types.Package
	info    *types.Info

	testCheck testCheck // the decision of checkNormalFiles
}

// checkFiles type-checks files, and adds their declarations to p.types.
func (p *workspacePackage) checkFiles(files []*File) {
	var syntax []*ast.File
	for _, file := range files {
		file.TypesInfo = p.info
		syntax = append(syntax, file.Syntax)
	}
	_ = p.checker.Files(syntax) // startCheck collects the errors
}

// hasFileInCheck reports whether the check of p type-checks file. Each check
// has its own types.Info.
func (p *workspacePackage) hasFileInCheck(file *File) bool {
	return file.TypesInfo == p.info
}

// hasTypes reports whether p has types. They can be incomplete: see
// isCheckingNormalFiles.
func (p *workspacePackage) hasTypes() bool {
	return p.types != nil
}

// isCheckingNormalFiles reports whether the check of the normal files of p
// started and is not complete.
func (p *workspacePackage) isCheckingNormalFiles() bool {
	return p.hasTypes() && !p.types.Complete()
}

// withXTest gives p and, when p has one, its XTest package.
func (p *workspacePackage) withXTest() []*workspacePackage {
	if p.xTest == nil {
		return []*workspacePackage{p}
	}
	return []*workspacePackage{p, p.xTest}
}

// canHaveBodiesOutsideGo reports whether the functions of file can have their
// bodies outside the Go files: file uses cgo or has a go:wasmimport directive.
func canHaveBodiesOutsideGo(file *ast.File) bool {
	return slices.ContainsFunc(file.Imports, isCgoImport) || len(directiveArgs(file, "//go:wasmimport")) > 0
}

// checkPackages type-checks the packages of listed, which has only the
// metadata of go list, and gives them by import path. It adds the types and the
// errors to files. It also adds to files each listed file that is not there,
// for example a file that is new on disk since the walk.
func checkPackages(cfg Config, listed []*packages.Package, files map[string]*File) (map[string]*workspacePackage, error) {
	c := &workspaceCheck{
		cfg:                   cfg,
		files:                 files,
		workspaceByImportPath: groupByImportPath(listed),
		exportDataTypes:       map[string]*types.Package{},
	}
	for _, p := range c.workspaceByImportPath {
		for _, pkg := range p.withXTest() {
			if err := c.parseMissingFiles(pkg); err != nil {
				return nil, err
			}
		}
	}
	if err := c.listExportFiles(); err != nil {
		return nil, err
	}

	// The order of the check decides which package of an import cycle has the
	// error, so it must not change between two loads.
	importPaths := slices.Sorted(maps.Keys(c.workspaceByImportPath))
	for _, importPath := range importPaths {
		// The only error is an import cycle, and no check is in progress here.
		_, _ = c.checkNormalFiles(c.workspaceByImportPath[importPath])
	}
	for _, importPath := range importPaths {
		p := c.workspaceByImportPath[importPath]
		checkedPackages := c.checkTestAndXTestFiles(p)
		for _, pkg := range checkedPackages {
			c.reportHiddenTestNames(pkg)
			c.reportMissingBodies(pkg)
		}
	}
	return c.workspaceByImportPath, nil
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
		p.listErrors = append(p.listErrors, pkg.Errors...)
		hasNoPackageYet := p.listed == nil
		switch {
		case isXTest(pkg):
			p.xTest = &workspacePackage{listed: pkg}
		case hasNoPackageYet || hasTestFiles(pkg):
			p.listed = pkg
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
	return slices.ContainsFunc(p.listErrors, func(err packages.Error) bool {
		return strings.HasPrefix(err.Msg, "import cycle not allowed in test")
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

// isXTest reports whether pkg is the XTest package of a folder.
func isXTest(pkg *packages.Package) bool {
	return pkg.ForTest != "" && pkg.ForTest != pkg.PkgPath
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
