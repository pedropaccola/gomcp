package loader

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/packages"
)

const (
	DiagList  DiagKind = "list" // a problem of a package, from go list or from the loader
	DiagParse DiagKind = "parse"
	DiagType  DiagKind = "type"
)

// Config is the input of Load and LoadExternal. RootDir is the workspace
// root, and go/packages runs there. The load parses into Fset, and Overlay
// wins over the disk. The loader keeps nothing of it between two calls.
type Config struct {
	Context context.Context
	RootDir string
	Fset    *token.FileSet
	Overlay map[string][]byte
}

// DiagKind tells which step of a load finds a problem.
type DiagKind string

// Diagnostic is one problem of a package or of a file.
type Diagnostic struct {
	Kind DiagKind
	Msg  string
	Pos  token.Pos
}

// File is one parsed Go file. A file with a syntax error has its partial
// syntax tree.
type File struct {
	AbsPath     string
	Source      []byte
	FileSet     *token.FileSet
	Syntax      *ast.File
	TypesInfo   *types.Info // nil for a file that is not type-checked
	Diagnostics []Diagnostic
}

// hasSyntaxError reports whether the parser found an error in f.
func (f *File) hasSyntaxError() bool {
	return slices.ContainsFunc(f.Diagnostics, func(d Diagnostic) bool { return d.Kind == DiagParse })
}

// report adds a diagnostic to f, unless f has one with the same position and
// message. The check of the normal files and the check of the Test files report
// the same initialization cycle.
func (f *File) report(kind DiagKind, pos token.Pos, msg string) {
	isReported := slices.ContainsFunc(f.Diagnostics, func(d Diagnostic) bool { return d.Pos == pos && d.Msg == msg })
	if !isReported {
		f.Diagnostics = append(f.Diagnostics, Diagnostic{Kind: kind, Msg: msg, Pos: pos})
	}
}

// Package is one folder with Go files: a package of the workspace with all its
// files, or a dependency with the files of its build. Nothing changes a
// Package or its files after the load.
type Package struct {
	ImportPath  string
	ModulePath  string           // empty for the standard library
	DirPath     string           // absolute
	Files       map[string]*File // by base name
	Diagnostics []Diagnostic     // the problems of kind DiagList, with no position
}

// addListErrors adds a diagnostic to pkg for each message of errs that neither
// pkg nor one of its files has. go list reports a syntax error of a file too,
// and it reports an error of a package again for the package with its tests.
func (pkg *Package) addListErrors(errs []packages.Error) {
	reported := map[string]bool{}
	for _, file := range pkg.Files {
		for _, diag := range file.Diagnostics {
			reported[diag.Msg] = true
		}
	}
	for _, err := range errs {
		if !reported[err.Msg] {
			reported[err.Msg] = true
			pkg.Diagnostics = append(pkg.Diagnostics, Diagnostic{Kind: DiagList, Msg: err.Msg})
		}
	}
}

// Load reads and parses each Go file of the workspace one time, and
// type-checks the files that the go command selects for a build or a test.
// It ignores the files that parseWorkspace skips. The content of cfg.Overlay
// wins over the disk. A package that uses cgo has its original files. Load does
// not fail for a package with errors: its diagnostics have them.
//
// Load gives the packages by import path. It leaves out a folder that is in no
// module. When folders have the same import path, it gives only one of them,
// and no diagnostic tells this. All the packages share one *types.Package for
// each import path.
func Load(cfg Config) (map[string]*Package, error) {
	var files map[string]*File
	var parsing sync.WaitGroup
	parsing.Go(func() { files = parseWorkspace(cfg) }) // while go list runs
	listed, err := packages.Load(&packages.Config{
		// A mode that needs compiled files makes the go command compile the
		// packages. Without NeedEmbedFiles, go list does not report a
		// go:embed pattern that matches no file.
		Mode:    packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedDeps | packages.NeedModule | packages.NeedForTest | packages.NeedEmbedFiles,
		Context: cfg.Context,
		Dir:     cfg.RootDir,
		Tests:   true,
		Overlay: cfg.Overlay,
	}, "./...")
	parsing.Wait()
	if err != nil {
		return nil, fmt.Errorf("load failed: %w", err)
	}
	workspacePkgs, err := checkPackages(cfg, listed, files)
	if err != nil {
		return nil, err
	}
	return packagesByImportPath(files, workspacePkgs), nil
}

// LoadExternal loads the packages at importPaths as syntax: it makes no
// type information and leaves out their tests. It gives them by import path,
// without the packages that have no Go files in the build. go/packages only
// lists the packages. LoadExternal parses their GoFiles itself, so a package
// that uses cgo has its original files, not the files that cgo makes.
func LoadExternal(cfg Config, importPaths ...string) (map[string]*Package, error) {
	listed, err := packages.Load(&packages.Config{
		Mode:    packages.NeedName | packages.NeedFiles | packages.NeedModule,
		Context: cfg.Context,
		Dir:     cfg.RootDir,
		Overlay: cfg.Overlay,
	}, importPaths...)
	if err != nil {
		return nil, fmt.Errorf("load failed: %w", err)
	}

	external := map[string]*Package{}
	for _, srcPkg := range listed {
		if len(srcPkg.GoFiles) == 0 {
			continue // for example, go list gives such a package for a path that it does not find
		}
		pkg := &Package{ImportPath: srcPkg.PkgPath, ModulePath: modulePathOf(srcPkg), DirPath: srcPkg.Dir, Files: map[string]*File{}}
		for _, absPath := range srcPkg.GoFiles {
			if pkg.Files[filepath.Base(absPath)], err = parseFile(cfg, absPath); err != nil {
				return nil, err
			}
		}
		external[pkg.ImportPath] = pkg
	}
	return external, nil
}

// isAtOrBelow reports whether absPath is dirPath or is below it.
func isAtOrBelow(absPath, dirPath string) bool {
	relPath, err := filepath.Rel(dirPath, absPath)
	return err == nil && filepath.IsLocal(relPath)
}

// modulePathOf gives the path of the module of listed, or "".
func modulePathOf(listed *packages.Package) string {
	if listed.Module == nil {
		return ""
	}
	return listed.Module.Path
}

// packagesByImportPath gives one package for each folder of files and of
// workspacePkgs, by import path. When folders have the same import path, a
// folder of workspacePkgs wins, then the first folder by path.
func packagesByImportPath(files map[string]*File, workspacePkgs map[string]*workspacePackage) map[string]*Package {
	byImportPath, byFolder := map[string]*Package{}, map[string]*Package{}
	addPackage := func(importPath, modulePath, dirPath string) {
		pkg := &Package{ImportPath: importPath, ModulePath: modulePath, DirPath: dirPath, Files: map[string]*File{}}
		byFolder[dirPath] = pkg
		isInModule := modulePath != ""
		isFirst := byImportPath[importPath] == nil
		if isInModule && isFirst {
			byImportPath[importPath] = pkg
		}
	}
	for importPath, p := range workspacePkgs {
		addPackage(importPath, modulePathOf(p.listed), p.listed.Dir)
	}
	absPaths := slices.SortedFunc(maps.Keys(files), func(a, b string) int {
		return cmp.Compare(filepath.Dir(a), filepath.Dir(b))
	})
	for _, absPath := range absPaths {
		dirPath := filepath.Dir(absPath)
		if byFolder[dirPath] == nil {
			importPath, modulePath := resolveImportPath(dirPath)
			addPackage(importPath, modulePath, dirPath)
		}
		byFolder[dirPath].Files[filepath.Base(absPath)] = files[absPath]
	}
	for _, p := range workspacePkgs {
		byFolder[p.listed.Dir].addListErrors(p.listErrors)
	}
	return byImportPath
}

// parseFile reads and parses the file at absPath, with its comments. The
// error tells that it cannot read the file.
func parseFile(cfg Config, absPath string) (*File, error) {
	src, inOverlay := cfg.Overlay[absPath]
	if !inOverlay {
		var err error
		if src, err = os.ReadFile(absPath); err != nil {
			return nil, fmt.Errorf("cannot read a Go file: %w", err)
		}
	}
	astFile, err := parser.ParseFile(cfg.Fset, absPath, src, parser.AllErrors|parser.ParseComments|parser.SkipObjectResolution)
	file := &File{AbsPath: absPath, Source: src, FileSet: cfg.Fset, Syntax: astFile}
	syntaxErrors, _ := errors.AsType[scanner.ErrorList](err) // the parser gives no other error for a source in memory
	for _, syntaxErr := range syntaxErrors {
		// A //line directive changes the line of the error, not its offset.
		file.report(DiagParse, astFile.FileStart+token.Pos(syntaxErr.Pos.Offset), syntaxErr.Msg)
	}
	return file, nil
}

// parseWorkspace parses each Go file below cfg.RootDir, also a file that only
// the overlay has. It skips the vendor folders, and each file and folder whose
// name starts with "." or "_". It also skips a file that it cannot read.
func parseWorkspace(cfg Config) map[string]*File {
	files := map[string]*File{}
	parse := func(absPath string) {
		isParsed := files[absPath] != nil
		if isParsed || !strings.HasSuffix(absPath, ".go") {
			return
		}
		if file, err := parseFile(cfg, absPath); err == nil {
			files[absPath] = file
		}
	}
	isSkipped := func(name string) bool {
		return name == "vendor" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
	}

	for absPath := range cfg.Overlay {
		if !isAtOrBelow(absPath, cfg.RootDir) {
			continue
		}
		relPath, _ := filepath.Rel(cfg.RootDir, absPath) // isAtOrBelow excludes the error
		hasSkippedName := slices.ContainsFunc(strings.Split(filepath.ToSlash(relPath), "/"), isSkipped)
		if !hasSkippedName {
			parse(absPath)
		}
	}
	// os.DirFS follows a root that is a symbolic link. filepath.WalkDir does not.
	_ = fs.WalkDir(os.DirFS(cfg.RootDir), ".", func(relPath string, entry fs.DirEntry, err error) error {
		isRoot := relPath == "."
		switch {
		case cfg.Context.Err() != nil:
			return fs.SkipAll // the load fails
		case err != nil:
			return nil // a folder that it cannot read has no files
		case !isRoot && isSkipped(entry.Name()):
			if entry.IsDir() {
				return fs.SkipDir
			}
		case !entry.IsDir():
			parse(filepath.Join(cfg.RootDir, relPath))
		}
		return nil
	})
	return files
}

// resolveImportPath gives the import path of the folder dirPath, and the path
// of its module. The nearest go.mod file at or above the folder that has a
// module path gives both. They are empty when there is no such file.
func resolveImportPath(dirPath string) (importPath, modulePath string) {
	for moduleDir := dirPath; ; moduleDir = filepath.Dir(moduleDir) {
		content, _ := os.ReadFile(filepath.Join(moduleDir, "go.mod")) // no file gives no module path
		if modulePath := modfile.ModulePath(content); modulePath != "" {
			relPath := strings.TrimPrefix(dirPath, moduleDir)
			return path.Join(modulePath, filepath.ToSlash(relPath)), modulePath
		}
		isFileSystemRoot := moduleDir == filepath.Dir(moduleDir)
		if isFileSystemRoot {
			return "", ""
		}
	}
}
