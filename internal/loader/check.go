package loader

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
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

// dependency is a package that is not in the workspace, in the version that
// serves all the modules.
type dependency struct {
	listed          *packages.Package
	run             *goListRun        // the first run of go list that gives this version
	fingerprint     string            // the folder, and what each import stands for
	needsExportFile bool              // the check reads its export file
	export          *packages.Package // the package with its export file
}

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

// workspacePackage is a package with its Test files, or an XTest package. The
// check takes the normal files of all the packages first, and then the _test.go
// files. So a _test.go file can import a package that imports the tested
// package. testCheck gives the exceptions.
type workspacePackage struct {
	listed      *packages.Package // the metadata of go list
	xTest       *workspacePackage // the XTest package, or nil
	listErrors  []packages.Error  // the package problems from go list and the loader, also for the XTest package
	fingerprint string            // the metadata of go list that can change the result of the check

	types *types.Package
	// The importers get a second package with the same objects, but without the
	// package-level names that a Test file declares. A method that a Test file
	// adds to a type is still there: see reportHiddenTestNames. This is nil until
	// the check of the normal files is complete.
	typesForImporters *types.Package

	// Only the check uses these.
	checker   *types.Checker
	info      *types.Info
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

// goVersion gives the language version of the module of p, or "".
func (p *workspacePackage) goVersion() string {
	if p.listed.Module == nil || p.listed.Module.GoVersion == "" {
		return ""
	}
	return "go" + p.listed.Module.GoVersion
}

// hasFileInCheck reports whether the check of p type-checks file. Each check
// has its own types.Info.
func (p *workspacePackage) hasFileInCheck(file *File) bool {
	return file.TypesInfo == p.info
}

// hasTypes reports whether p has types, from its check or from the snapshot
// before. They can be incomplete: see isCheckingNormalFiles.
func (p *workspacePackage) hasTypes() bool {
	return p.types != nil
}

// isCheckingNormalFiles reports whether the check of the normal files of p
// started and is not complete.
func (p *workspacePackage) isCheckingNormalFiles() bool {
	return p.hasTypes() && p.typesForImporters == nil
}

// withXTest gives p and, when p has one, its XTest package.
func (p *workspacePackage) withXTest() []*workspacePackage {
	if p.xTest == nil {
		return []*workspacePackage{p}
	}
	return []*workspacePackage{p, p.xTest}
}

// checkNormalFiles type-checks the normal files of p, and first each package
// that they import. It does this one time, and gives the types for the
// importers. It gives an error when p imports itself through other packages.
//
// The type checker panics when a later file adds a method to a generic type
// that the code already instantiates. So when a Test file does this, the check
// takes the Test files together with the normal files. That is not possible
// when a Test file also imports a package that depends on p. Then the check
// leaves out all the _test.go files of p, and one error tells this. p.testCheck
// keeps the decision.
func (s *Snapshot) checkNormalFiles(p *workspacePackage) (*types.Package, error) {
	switch {
	case p.isCheckingNormalFiles():
		return nil, errors.New("import cycle")
	case p.hasTypes():
		return p.typesForImporters, nil
	}
	s.startCheck(p)

	normal, tests := s.normalAndTestOrXTestFiles(p)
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

	p.typesForImporters = s.copyWithoutTests(p.types)
	return p.typesForImporters, nil
}

// checkPackages type-checks the packages of s.goListRuns, which have only the
// metadata of go list. It adds the types and the errors to s.files. It also
// adds to s.files each listed file that is not there, for example a file that
// is new on disk since the walk. It takes the result of previous for each
// package that the change from previous to s does not affect.
func (s *Snapshot) checkPackages(ctx context.Context, previous *Snapshot) error {
	s.workspaceByFolder = groupByFolder(s.goListRuns)
	// The order of the check decides which package of an import cycle has the
	// error, so it must not change between two loads.
	dirPaths := slices.Sorted(maps.Keys(s.workspaceByFolder))
	for _, dirPath := range dirPaths {
		p := s.workspaceByFolder[dirPath]
		if s.workspaceByImportPath[p.listed.PkgPath] == nil {
			s.workspaceByImportPath[p.listed.PkgPath] = p
		}
		for _, pkg := range p.withXTest() {
			if err := s.parseMissingFiles(pkg); err != nil {
				return err
			}
		}
	}
	s.fillDependencies()
	affected := s.findAffected(previous)
	s.keepUnaffected(previous, affected)
	s.dropOldCheckResults(affected)
	if err := s.listExportFiles(ctx); err != nil {
		return err
	}

	dirsToCheck := slices.DeleteFunc(dirPaths, func(dirPath string) bool { return s.workspaceByFolder[dirPath].hasTypes() })
	for _, dirPath := range dirsToCheck {
		// The only error is an import cycle, and no check is in progress here.
		_, _ = s.checkNormalFiles(s.workspaceByFolder[dirPath])
	}
	for _, dirPath := range dirsToCheck {
		p := s.workspaceByFolder[dirPath]
		checkedPackages := s.checkTestAndXTestFiles(p)
		for _, pkg := range checkedPackages {
			s.reportHiddenTestNames(pkg)
			s.reportMissingBodies(pkg)
			pkg.checker, pkg.info = nil, nil
		}
	}
	return nil
}

// checkTestAndXTestFiles adds the Test files of p to its package, if
// checkNormalFiles did not, and then type-checks its XTest package. It does
// neither when the check leaves them out. It gives the packages that the check
// took: p, and its XTest package if the check did not leave it out.
func (s *Snapshot) checkTestAndXTestFiles(p *workspacePackage) []*workspacePackage {
	if p.testCheck == leaveOutTestsAndXTests {
		return []*workspacePackage{p}
	}
	_, tests := s.normalAndTestOrXTestFiles(p)
	if p.testCheck == checkTestsAfterNormalFiles && len(tests) > 0 {
		p.checkFiles(tests)
		s.reportImportNameConflicts(p)
	}
	if p.xTest != nil {
		s.startCheck(p.xTest)
		_, xTests := s.normalAndTestOrXTestFiles(p.xTest)
		p.xTest.checkFiles(xTests)
	}
	return p.withXTest()
}

// copyWithoutTests gives a second package with the objects of pkg, but without
// those that a Test file declares at the top level.
func (s *Snapshot) copyWithoutTests(pkg *types.Package) *types.Package {
	copied := types.NewPackage(pkg.Path(), pkg.Name())
	copied.SetImports(slices.Clone(pkg.Imports()))
	for _, name := range pkg.Scope().Names() {
		if obj := pkg.Scope().Lookup(name); !s.isInTestOrXTestFile(obj.Pos()) {
			copied.Scope().Insert(obj)
		}
	}
	copied.MarkComplete()
	return copied
}

// fileName gives the absolute path of the file of pos, or "".
func (s *Snapshot) fileName(pos token.Pos) string {
	if file := s.fileSet.File(pos); file != nil {
		return file.Name()
	}
	return ""
}

// fillDependencies adds to s.dependencies the packages outside the workspace
// that the packages of the workspace import, directly or not, and marks those
// whose export file the check reads. When the modules have different versions
// of a dependency, the highest one serves all. The check reads this version and
// the direct dependencies from their own export files. The export data of
// another package can have a part of another version.
func (s *Snapshot) fillDependencies() {
	for _, run := range s.goListRuns {
		packages.Visit(run.packages, func(pkg *packages.Package) bool {
			isInWorkspace := s.workspacePackageOf(pkg) != nil
			if isInWorkspace || len(pkg.Errors) > 0 {
				return true
			}
			dep := s.dependencies[pkg.PkgPath]
			if dep == nil {
				s.dependencies[pkg.PkgPath] = &dependency{listed: pkg, run: run}
				return true
			}
			if !isSameVersion(dep.listed, pkg) {
				dep.needsExportFile = true
				if hasHigherVersion(pkg, dep.listed) {
					dep.listed, dep.run = pkg, run
				}
			}
			return true
		}, nil)
	}
	for _, p := range s.workspaceByFolder {
		for _, pkg := range p.withXTest() {
			for _, imported := range pkg.listed.Imports {
				isInWorkspace := s.workspacePackageOf(imported) != nil
				if dep := s.dependencies[imported.PkgPath]; dep != nil && !isInWorkspace {
					dep.needsExportFile = true
				}
			}
		}
	}
}

// importPackage gives the types of the package that pkg imports as path. The
// XTest package gets p.types of the package that it tests, with the objects of
// the Test files. Each other importer gets typesForImporters. The type checker
// puts an error of importPackage at the import.
func (s *Snapshot) importPackage(pkg *packages.Package, path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	imported := s.resolveImport(pkg, path)
	if imported == nil {
		return nil, errors.New("go list gives no package for this import")
	}
	if p := s.workspacePackageOf(imported); p != nil {
		typesForImporters, err := s.checkNormalFiles(p)
		isTestedPackage := p == s.workspaceByFolder[pkg.Dir] // pkg is its XTest package
		if err == nil && isTestedPackage {
			return p.types, nil
		}
		return typesForImporters, err
	}
	if len(imported.Errors) > 0 {
		return nil, errors.New(imported.Errors[0].Msg)
	}
	return s.readDependency(s.dependencies[imported.PkgPath], map[*packages.Package]bool{})
}

// isInTestOrXTestFile reports whether pos is in a _test.go file.
func (s *Snapshot) isInTestOrXTestFile(pos token.Pos) bool {
	return isTestOrXTestFile(s.fileName(pos))
}

// listExportFiles asks go list for the export files that the check reads and
// that s does not have. This makes the go command compile these packages. Only
// a module that requires a version can give its export file.
func (s *Snapshot) listExportFiles(ctx context.Context) error {
	exportRuns := map[*goListRun]*goListRun{} // by the run that gives the dependency
	// The error of an import cycle depends on the order of the patterns.
	for _, importPath := range slices.Sorted(maps.Keys(s.dependencies)) {
		dep := s.dependencies[importPath]
		shouldList := dep.needsExportFile && dep.export == nil
		if !shouldList {
			continue
		}
		if exportRuns[dep.run] == nil {
			exportRuns[dep.run] = &goListRun{dir: dep.run.dir, goWork: dep.run.goWork}
		}
		exportRuns[dep.run].patterns = append(exportRuns[dep.run].patterns, importPath)
	}
	s.runGoList(ctx, packages.NeedName|packages.NeedExportFile, slices.Collect(maps.Values(exportRuns)))
	for _, run := range exportRuns {
		if run.err != nil {
			return fmt.Errorf("load of the dependencies failed: %w", run.err)
		}
		for _, export := range run.packages {
			if dep := s.dependencies[export.PkgPath]; dep != nil {
				dep.export = export
			}
		}
	}
	return nil
}

// normalAndTestOrXTestFiles gives each listed file of p one time, in two
// groups. The second group has the Test files of a package, or the files of an
// XTest package.
func (s *Snapshot) normalAndTestOrXTestFiles(p *workspacePackage) (normal, testsOrXTests []*File) {
	for i, absPath := range p.listed.GoFiles {
		// go/packages can add the file of an error a second time.
		isRepeated := slices.Contains(p.listed.GoFiles[:i], absPath)
		if isRepeated {
			continue
		}
		if isTestOrXTestFile(absPath) {
			testsOrXTests = append(testsOrXTests, s.files[absPath])
		} else {
			normal = append(normal, s.files[absPath])
		}
	}
	return normal, testsOrXTests
}

// parseMissingFiles parses each listed file of p that is not in s.files, and
// adds it there.
func (s *Snapshot) parseMissingFiles(p *workspacePackage) error {
	for _, absPath := range p.listed.GoFiles {
		if s.files[absPath] != nil {
			continue
		}
		file, err := s.parseFile(absPath)
		if err != nil {
			return err
		}
		s.files[absPath] = file
	}
	return nil
}

// prepareExportDataTypes gives the reader of the export data our version of
// each package of the workspace that listed imports, directly or not. Else the
// reader makes a second version. It also reads each dependency with
// needsExportFile that listed imports, because else the export data of listed
// can give another version of it.
func (s *Snapshot) prepareExportDataTypes(listed *packages.Package, seen map[*packages.Package]bool) error {
	if seen[listed] {
		return nil
	}
	seen[listed] = true
	// The order decides which error comes first, so it must not change between
	// two loads.
	for _, importPath := range slices.Sorted(maps.Keys(listed.Imports)) {
		imported := listed.Imports[importPath]
		p := s.workspacePackageOf(imported)
		if p == nil {
			if err := s.prepareExportDataTypes(imported, seen); err != nil {
				return err
			}
			if dep := s.dependencies[imported.PkgPath]; dep != nil && dep.needsExportFile {
				_, _ = s.readDependency(dep, seen) // its importer reports the error
			}
			continue
		}
		typesForImporters, err := s.checkNormalFiles(p)
		if err != nil {
			return err
		}
		// The reader adds each object that its package does not have, for example
		// of a published version. So it gets a copy.
		if s.exportDataTypes[imported.PkgPath] == nil {
			s.exportDataTypes[imported.PkgPath] = s.copyWithoutTests(typesForImporters)
		}
	}
	return nil
}

// readDependency gives the types of dep from its export data. seen has the
// packages whose imports prepareExportDataTypes already follows.
func (s *Snapshot) readDependency(dep *dependency, seen map[*packages.Package]bool) (*types.Package, error) {
	importPath := dep.listed.PkgPath
	// A read makes an incomplete package for each dependency of dep.
	if alreadyRead := s.exportDataTypes[importPath]; alreadyRead != nil && alreadyRead.Complete() {
		return alreadyRead, nil
	}
	if err := s.prepareExportDataTypes(dep.listed, seen); err != nil {
		return nil, err
	}
	if !hasExportFile(dep.export) {
		pathOrError := importPath
		if dep.export != nil && len(dep.export.Errors) > 0 {
			pathOrError = dep.export.Errors[0].Msg
		}
		return nil, fmt.Errorf("the dependency does not compile: %s. Tell the user.", pathOrError)
	}
	file, err := os.Open(dep.export.ExportFile)
	if err != nil {
		return nil, fmt.Errorf("cannot open the export data of %s: %w. Tell the user.", importPath, err)
	}
	defer file.Close()
	reader, err := gcexportdata.NewReader(file)
	if err != nil {
		return nil, fmt.Errorf("cannot read the export data of %s: %w. Tell the user.", importPath, err)
	}
	pkg, err := gcexportdata.Read(reader, s.fileSet, s.exportDataTypes, importPath)
	if err != nil {
		return nil, fmt.Errorf("cannot read the export data of %s: %w. Tell the user.", importPath, err)
	}
	return pkg, nil
}

// reportHiddenTestNames reports each use in p of a name that a Test file
// declares and that p cannot see. The go command compiles a package without its
// Test files for other packages. Here each importer gets the same types, and a
// Test file can add a method to them. So the type checker can accept such a
// use.
func (s *Snapshot) reportHiddenTestNames(p *workspacePackage) {
	for ident, obj := range p.info.Uses {
		isTestOrXTestName := obj.Pkg() != nil && s.isInTestOrXTestFile(obj.Pos())
		if !isTestOrXTestName {
			continue
		}
		isFromSameFolder := obj.Pkg() == p.types || obj.Pkg().Path() == p.listed.ForTest
		isVisible := isFromSameFolder && s.isInTestOrXTestFile(ident.Pos())
		if !isVisible {
			s.reportTypeError(p, ident.Pos(), fmt.Sprintf("undefined: %s (a _test.go file of %s declares it, and only the tests of that package can use it)", ident.Name, obj.Pkg().Path()))
		}
	}
}

// reportImportNameConflicts reports each name that a Test file of p declares
// and that a normal file has from an import. The type checker compares these
// names only between the files that it checks together.
func (s *Snapshot) reportImportNameConflicts(p *workspacePackage) {
	scope := p.types.Scope()
	for fileScope := range scope.Children() {
		if s.isInTestOrXTestFile(fileScope.Pos()) {
			continue
		}
		for _, name := range fileScope.Names() {
			if name == "C" {
				continue // import "C" declares no name for the compiler
			}
			declared := scope.Lookup(name)
			isDeclaredInTest := declared != nil && s.isInTestOrXTestFile(declared.Pos())
			if isDeclaredInTest {
				s.reportTypeError(p, declared.Pos(), fmt.Sprintf("%s already declared through an import in %s", name, filepath.Base(s.fileName(fileScope.Pos()))))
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
func (s *Snapshot) reportMissingBodies(p *workspacePackage) {
	hasOtherLanguage := len(p.listed.OtherFiles) > 0
	if hasOtherLanguage {
		return
	}
	var files []*File
	for _, absPath := range p.listed.GoFiles {
		if file := s.files[absPath]; p.hasFileInCheck(file) {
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
				s.reportTypeError(p, funcDecl.Name.Pos(), "missing function body")
			}
		}
	}
}

// reportTypeError adds a type error of p to the file of pos. It drops an error
// outside the files of p. The type checker gives one when p declares a name
// that it has from a dot import: after the error in p, it tells the other
// declaration.
func (s *Snapshot) reportTypeError(p *workspacePackage, pos token.Pos, msg string) {
	if file := s.files[s.fileName(pos)]; file != nil && p.hasFileInCheck(file) {
		file.report(DiagType, pos, msg)
	}
}

// resolveImport gives the metadata of the package that pkg imports as path, or
// nil. go/packages removes an import from pkg.Imports that closes an import
// cycle, so only the import path can tell its package.
func (s *Snapshot) resolveImport(pkg *packages.Package, path string) *packages.Package {
	if imported := pkg.Imports[path]; imported != nil {
		return imported
	}
	if p := s.workspaceByImportPath[path]; p != nil {
		return p.listed
	}
	return nil
}

// startCheck gives p its empty types, and the checker that fills them. The
// checker reports each error at its file, and checks no call into C.
func (s *Snapshot) startCheck(p *workspacePackage) {
	p.types = types.NewPackage(p.listed.PkgPath, p.listed.Name)
	p.info = &types.Info{
		Defs: map[*ast.Ident]types.Object{},
		Uses: map[*ast.Ident]types.Object{},
	}
	config := &types.Config{
		GoVersion:   p.goVersion(),
		FakeImportC: true,
		Sizes:       types.SizesFor("gc", build.Default.GOARCH),
		Importer: importerFunc(func(path string) (*types.Package, error) {
			return s.importPackage(p.listed, path)
		}),
		Error: func(err error) {
			if typeErr, ok := errors.AsType[types.Error](err); ok {
				s.reportTypeError(p, typeErr.Pos, typeErr.Msg)
			}
		},
	}
	p.checker = types.NewChecker(config, s.fileSet, p.types, p.info)
}

// workspacePackageOf gives the package of the workspace that listed stands for,
// or nil. It looks for the folder of listed first, because a replace directive
// can give the folder another import path. Then it looks for the import path: a
// module can require a published version of a module of the workspace. The
// version in the workspace serves that module too.
func (s *Snapshot) workspacePackageOf(listed *packages.Package) *workspacePackage {
	if p := s.workspaceByFolder[listed.Dir]; p != nil {
		return p
	}
	if !hasFolder(listed) {
		return nil
	}
	return s.workspaceByImportPath[listed.PkgPath]
}

// canHaveBodiesOutsideGo reports whether the functions of file can have their
// bodies outside the Go files: file uses cgo or has a go:wasmimport directive.
func canHaveBodiesOutsideGo(file *ast.File) bool {
	return slices.ContainsFunc(file.Imports, isCgoImport) || len(directiveArgs(file, "//go:wasmimport")) > 0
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

// groupByFolder joins the packages that go list gives for one folder, and gives
// them by folder. It drops the test binary, and the package with no folder that
// go list gives for a pattern with no match. When a package has Test files, go
// list gives it two times, and the one with the Test files also has each normal
// file.
func groupByFolder(runs []*goListRun) map[string]*workspacePackage {
	grouped := map[string]*workspacePackage{}
	for _, run := range runs {
		for _, pkg := range run.packages {
			if isTestBinary(pkg) || !hasFolder(pkg) {
				continue
			}
			p := grouped[pkg.Dir]
			if p == nil {
				p = &workspacePackage{}
				grouped[pkg.Dir] = p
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
	}
	return grouped
}

// hasExportFile reports whether export has an export file. A package that does
// not compile has none. export is nil when go list did not give the package.
func hasExportFile(export *packages.Package) bool {
	return export != nil && export.ExportFile != ""
}

// hasFolder reports whether go list found the folder of pkg.
func hasFolder(pkg *packages.Package) bool {
	return pkg.Dir != ""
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

// isSameVersion reports whether a and b, which have the same import path, are
// the same version of a dependency. Each version has its own folder.
func isSameVersion(a, b *packages.Package) bool {
	return a.Dir == b.Dir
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
