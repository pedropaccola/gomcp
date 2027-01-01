package loader

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/packages"
)

// AdhocFolder is a folder that has adhoc files. FilePaths has their absolute
// paths. ImportPath and ModulePath are empty when no go.mod file at or above
// the folder has a module path.
type AdhocFolder struct {
	DirPath    string
	ImportPath string
	ModulePath string
	FilePaths  []string
}

// Config is the input of Load and LoadExternal. RootDir is the workspace
// root, and go/packages runs there. The load parses into Fset, and Overlay
// wins over the disk. The loader keeps nothing of it between two calls.
type Config struct {
	Context context.Context
	RootDir string
	Fset    *token.FileSet
	Overlay map[string][]byte
}

// File is one parsed Go file. A file with a syntax error has its partial
// syntax tree.
type File struct {
	Syntax       *ast.File
	Source       []byte
	SyntaxErrors scanner.ErrorList
}

// Result is the output of Load and LoadExternal. Files has each parsed file,
// by absolute path.
// Load gives at most two packages for a folder: the package with its Test
// files, and the XTest package. All the packages of one Load share one
// *types.Package for each import path.
// Each file that Load parses and that is not in LoadedPkgs is an adhoc file.
// LoadExternal gives no adhoc files.
type Result struct {
	LoadedPkgs   []*packages.Package
	Files        map[string]*File
	AdhocFolders []AdhocFolder
}

// Load reads and parses each Go file of the workspace one time, and
// type-checks the files that the go command selects for a build or a test.
// It ignores the files that parseWorkspace skips. The content of cfg.Overlay
// wins over the disk. A package that uses cgo has its original files. Load does
// not fail for a package with errors: its Errors has them.
func Load(cfg Config) (Result, error) {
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
		return Result{}, fmt.Errorf("load failed: %w", err)
	}
	checked, err := checkPackages(cfg, listed, files)
	if err != nil {
		return Result{}, err
	}
	return Result{LoadedPkgs: checked, Files: files, AdhocFolders: adhocFolders(files, checked)}, nil
}

// LoadExternal loads the packages at importPaths as syntax: it makes no
// type information and leaves out their tests. go/packages only lists
// the packages. LoadExternal parses their GoFiles itself, so a package
// that uses cgo has its original files, not the files that cgo makes.
func LoadExternal(cfg Config, importPaths ...string) (Result, error) {
	srcPkgs, err := packages.Load(&packages.Config{
		Mode:    packages.NeedName | packages.NeedFiles | packages.NeedModule,
		Context: cfg.Context,
		Dir:     cfg.RootDir,
		Overlay: cfg.Overlay,
	}, importPaths...)
	if err != nil {
		return Result{}, fmt.Errorf("load failed: %w", err)
	}

	files := map[string]*File{}
	for _, srcPkg := range srcPkgs {
		if err := parseMissingFiles(cfg, srcPkg, files); err != nil {
			return Result{}, err
		}
	}
	return Result{LoadedPkgs: srcPkgs, Files: files}, nil
}

// adhocFolders gives the folders of the files that are not in checked.
func adhocFolders(files map[string]*File, checked []*packages.Package) []AdhocFolder {
	isChecked := map[string]bool{}
	for _, pkg := range checked {
		for _, absPath := range pkg.GoFiles {
			isChecked[absPath] = true
		}
	}
	pathsByDir := map[string][]string{}
	for absPath := range files {
		if !isChecked[absPath] {
			dirPath := filepath.Dir(absPath)
			pathsByDir[dirPath] = append(pathsByDir[dirPath], absPath)
		}
	}
	var folders []AdhocFolder
	for dirPath, filePaths := range pathsByDir {
		importPath, modulePath := resolveImportPath(dirPath)
		folders = append(folders, AdhocFolder{DirPath: dirPath, ImportPath: importPath, ModulePath: modulePath, FilePaths: filePaths})
	}
	return folders
}

// isAtOrBelow reports whether absPath is dirPath or is below it.
func isAtOrBelow(absPath, dirPath string) bool {
	relPath, err := filepath.Rel(dirPath, absPath)
	return err == nil && filepath.IsLocal(relPath)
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
	syntaxErrors, _ := errors.AsType[scanner.ErrorList](err) // the parser gives no other error for a source in memory
	return &File{Syntax: astFile, Source: src, SyntaxErrors: syntaxErrors}, nil
}

// parseMissingFiles parses each of the GoFiles of pkg that is not in files,
// and adds it to files.
func parseMissingFiles(cfg Config, pkg *packages.Package, files map[string]*File) error {
	for _, absPath := range pkg.GoFiles {
		if files[absPath] != nil {
			continue
		}
		file, err := parseFile(cfg, absPath)
		if err != nil {
			return err
		}
		files[absPath] = file
	}
	return nil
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
