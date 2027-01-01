package loader

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/packages"
)

const (
	ReasonModule  AdhocReason = "module"  // derived by walking up to the nearest go.mod
	ReasonReplace AdhocReason = "replace" // derived from a go.mod/go.work replace directive
	ReasonSibling AdhocReason = "sibling" // shares a directory with an already-compiled package
)

// AdhocReason explains how a file outside go/packages' own compiled set
// had its import path derived.
type AdhocReason string

// Config is Load's input: the module root to load within, the shared
// token.FileSet to parse into, the overlay content to prefer over disk,
// and the context governing the underlying go/packages.Load call.
// Supplied fresh on every call — nothing here is retained between
// calls, so a caller's own Fset/Overlay reassignment is always reflected
// on its very next call.
type Config struct {
	Context context.Context
	RootDir string
	Fset    *token.FileSet
	Overlay map[string][]byte
}

// FileMeta is one adhoc file's resolved identity.
type FileMeta struct {
	DirPath    string
	ImportPath string
	ModulePath string
	Reason     AdhocReason
}

// Result is Load's output. LoadedPkgs and Src always cover every
// go/packages-compiled file, keyed by absPath. AdhocFiles/AdhocSrc cover
// every ignored, hidden, or orphaned .go file Load additionally
// discovered — files go/packages never reports at all — with AdhocMeta
// carrying each one's resolved import path and how it was derived, and
// AdhocParseErrors one entry per adhoc path that failed to parse cleanly
// (parser.ParseFile still returns a best-effort partial AST for those,
// so a parse error is never a reason a path is missing from AdhocFiles).
// An external load never populates any of the Adhoc* fields: a
// dependency's own ignored/hidden files are never discovered or
// resolved.
type Result struct {
	LoadedPkgs       []*packages.Package
	Src              map[string][]byte
	AdhocFiles       map[string]*ast.File
	AdhocMeta        map[string]FileMeta
	AdhocSrc         map[string][]byte
	AdhocParseErrors map[string]error
}

// adhocResolver holds the transient state needed to discover every file
// go/packages didn't already compile, and to resolve each one's own
// import path.
type adhocResolver struct {
	cfg                     Config
	alreadyResolvedFiles    map[string]bool            // absPath -> already compiled by go/packages
	dirToCompiledDir        map[string]packageIdentity // compiled dir -> its package's identity
	dirToModulePath         map[string]string          // dir containing a go.mod -> its module path
	dirToReplacedModulePath map[string]string          // absolute replace-target dir -> the module path it replaces
	candidateFiles          map[string]bool            // every .go file found that go/packages didn't already compile
}

// discover walks every directory patterns names, collecting every .go
// file not already compiled and mapping every go.mod/go.work file found
// along the way. cfg.Overlay is visited first, so a file open only in
// overlay (not yet flushed to disk) is still found; the disk walk then
// skips any path overlay already covered instead of visiting it twice.
func (ar *adhocResolver) discover(patterns []string) error {
	for absPath := range ar.cfg.Overlay {
		if isSubpath(ar.cfg.RootDir, absPath) {
			ar.visitFile(absPath)
		}
	}
	for _, pattern := range patterns {
		dir := strings.TrimSuffix(pattern, "/...")
		dir = strings.TrimPrefix(dir, "./")
		if dir == "." {
			dir = ""
		}
		dir = filepath.Join(ar.cfg.RootDir, dir)

		if strings.HasSuffix(pattern, "/...") {
			if err := ar.walkRecursivePattern(dir); err != nil {
				return err
			}
		} else {
			if err := ar.walkDiscretePattern(dir); err != nil {
				return err
			}
		}
	}
	return nil
}

// mapGoMod parses absPath's own go.mod, recording its module path and
// any local replace directives. A missing or unparsable go.mod isn't
// fatal to the load, it just leaves that directory unable to serve as
// a module-path anchor for resolve's upward walk.
func (ar *adhocResolver) mapGoMod(absPath string) {
	content, err := os.ReadFile(absPath)
	if err != nil {
		return
	}
	f, err := modfile.Parse(absPath, content, nil)
	if err != nil || f.Module == nil {
		return
	}
	modDir := filepath.Dir(absPath)
	ar.dirToModulePath[modDir] = f.Module.Mod.Path
	for _, rep := range f.Replace {
		if rep.New.Version != "" {
			continue // replaced by another module, not a local directory
		}
		target := filepath.Clean(filepath.Join(modDir, rep.New.Path))
		ar.dirToReplacedModulePath[target] = rep.Old.Path
	}
}

// mapGoWork parses absPath's own go.work, recording its own local
// replace directives and mapping every used module's own go.mod in turn.
func (ar *adhocResolver) mapGoWork(absPath string) {
	content, err := os.ReadFile(absPath)
	if err != nil {
		return
	}
	f, err := modfile.ParseWork(absPath, content, nil)
	if err != nil {
		return
	}
	workDir := filepath.Dir(absPath)
	for _, rep := range f.Replace {
		if rep.New.Version != "" {
			continue
		}
		target := filepath.Clean(filepath.Join(workDir, rep.New.Path))
		ar.dirToReplacedModulePath[target] = rep.Old.Path
	}
	for _, use := range f.Use {
		useDir := filepath.Clean(filepath.Join(workDir, use.Path))
		ar.mapGoMod(filepath.Join(useDir, "go.mod"))
	}
}

// moduleImportPath walks up from dir to the nearest go.mod recorded in
// dirToModulePath, joining dir's own relative position onto that
// module's path.
func (ar *adhocResolver) moduleImportPath(dir string) (packageIdentity, bool) {
	for curr := dir; ; {
		if modPath, ok := ar.dirToModulePath[curr]; ok {
			rel, err := filepath.Rel(curr, dir)
			if err != nil || rel == "." {
				return packageIdentity{importPath: modPath, modulePath: modPath}, true
			}
			return packageIdentity{
				importPath: path.Join(modPath, filepath.ToSlash(rel)),
				modulePath: modPath,
			}, true
		}
		parent := filepath.Dir(curr)
		if parent == curr {
			return packageIdentity{}, false
		}
		curr = parent
	}
}

// replaceImportPath reports the import path a replace directive assigns
// to dir, if dir is or is nested under some replace target directory.
// The directive names a module, so dir's own relative position joins
// onto it exactly as it does for the enclosing-go.mod walk.
func (ar *adhocResolver) replaceImportPath(dir string) (packageIdentity, bool) {
	for targetDir, modulePath := range ar.dirToReplacedModulePath {
		if dir == targetDir {
			return packageIdentity{importPath: modulePath, modulePath: modulePath}, true
		}
		if rel, err := filepath.Rel(targetDir, dir); err == nil && !strings.HasPrefix(rel, "..") {
			return packageIdentity{
				importPath: path.Join(modulePath, filepath.ToSlash(rel)),
				modulePath: modulePath,
			}, true
		}
	}
	return packageIdentity{}, false
}

// resolve parses every discovered file independently. A parse failure
// still keeps go/parser's own best-effort partial AST, not dropped,
// alongside its own entry in the returned error map.
func (ar *adhocResolver) resolve() (map[string]*ast.File, map[string][]byte, map[string]FileMeta, map[string]error, error) {
	paths := make([]string, 0, len(ar.candidateFiles))
	for absPath := range ar.candidateFiles {
		paths = append(paths, absPath)
	}
	src, err := readFileSource(paths, ar.cfg.Overlay)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	files := make(map[string]*ast.File, len(paths))
	parseErrs := make(map[string]error)
	meta := make(map[string]FileMeta, len(paths))
	for absPath, content := range src {
		astFile, err := parseFile(ar.cfg.Fset, absPath, content)
		files[absPath] = astFile
		if err != nil {
			parseErrs[absPath] = err
		}
		meta[absPath] = ar.resolveImportPath(absPath)
	}
	return files, src, meta, parseErrs, nil
}

// resolveImportPath derives absPath's own directory's import path, in
// priority order:
//  1. sharing a directory with an already-compiled package,
//  2. the vendor/ convention,
//  3. a replace directive targeting its directory,
//  4. the nearest enclosing go.mod's module path,
//  5. finally, dir's own base name, if no enclosing go.mod was ever
//     found — shouldn't happen for any file under RootDir.
func (ar *adhocResolver) resolveImportPath(absPath string) FileMeta {
	dir := filepath.Dir(absPath)
	meta := FileMeta{DirPath: dir}

	if identity, ok := ar.dirToCompiledDir[dir]; ok {
		meta.ImportPath = identity.importPath
		meta.ModulePath = identity.modulePath
		meta.Reason = ReasonSibling
		return meta
	}
	if identity, ok := ar.replaceImportPath(dir); ok {
		meta.ImportPath = identity.importPath
		meta.ModulePath = identity.modulePath
		meta.Reason = ReasonReplace
		return meta
	}
	meta.Reason = ReasonModule
	if identity, ok := ar.moduleImportPath(dir); ok {
		meta.ImportPath = identity.importPath
		meta.ModulePath = identity.modulePath
		return meta
	}
	meta.ImportPath = filepath.Base(dir)
	return meta
}

// visitFile folds one discovered path into the adhocResolver's state: a
// go.mod/go.work is parsed immediately for topology, a .go file not
// already compiled is queued for adhoc resolution, everything else is
// ignored.
func (ar *adhocResolver) visitFile(absPath string) {
	if isVendored(absPath) {
		return
	}
	switch filepath.Base(absPath) {
	case "go.mod":
		ar.mapGoMod(absPath)
		return
	case "go.work":
		ar.mapGoWork(absPath)
		return
	}
	if strings.HasSuffix(absPath, ".go") && !ar.alreadyResolvedFiles[absPath] {
		ar.candidateFiles[absPath] = true
	}
}

// walkDiscretePattern visits dir's own entries only, one level, no
// descent into subdirectories. A path already covered by cfg.Overlay is
// skipped — discover's own overlay pass already visited it.
func (ar *adhocResolver) walkDiscretePattern(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		absPath := filepath.Join(dir, e.Name())
		if _, ok := ar.cfg.Overlay[absPath]; ok {
			continue
		}
		ar.visitFile(absPath)
	}
	return nil
}

// walkRecursivePattern walks dir and every subdirectory, visiting each
// .go, go.mod, and go.work file found. A path already covered by
// cfg.Overlay is skipped — discover's own overlay pass already visited it.
func (ar *adhocResolver) walkRecursivePattern(dir string) error {
	return filepath.WalkDir(dir, func(absPath string, d os.DirEntry, err error) error {
		if err != nil {
			return filepath.SkipDir
		}
		select {
		case <-ar.cfg.Context.Done():
			return ar.cfg.Context.Err()
		default:
		}
		if d.IsDir() {
			if d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if _, ok := ar.cfg.Overlay[absPath]; ok {
			return nil
		}
		ar.visitFile(absPath)
		return nil
	})
}

// packageIdentity is the pair of paths that locate a package: its own
// import path, and the module containing it.
type packageIdentity struct {
	importPath string
	modulePath string
}

// Load runs go/packages.Load against patterns, appending into cfg.Fset,
// and resolves every matched package's own compiled file content,
// preferring cfg.Overlay's content over disk for any path already
// present there.
// Load additionally discovers every ignored, hidden, or orphaned .go
// file under patterns' own directories, including entire directories
// with no buildable Go source never reported by go/packages, parses
// each file standalone, and resolves its import path via, in priority
// order:
// - sharing a directory with an already-compiled package
// - the vendor/ convention
// - a go.mod/go.work replace directive targeting its directory
// - the nearest enclosing go.mod's module path.
func Load(cfg Config, patterns ...string) (Result, error) {
	srcPkgs, err := packages.Load(&packages.Config{
		Mode:    packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedModule | packages.NeedForTest | packages.NeedImports,
		Context: cfg.Context,
		Dir:     cfg.RootDir,
		Fset:    cfg.Fset,
		Tests:   true,
		Overlay: cfg.Overlay,
	}, patterns...)
	if err != nil {
		return Result{}, fmt.Errorf("load failed: %w", err)
	}

	var compiled []string
	for _, srcPkg := range srcPkgs {
		compiled = append(compiled, srcPkg.CompiledGoFiles...)
	}
	src, err := readFileSource(compiled, cfg.Overlay)
	if err != nil {
		return Result{}, err
	}
	result := Result{LoadedPkgs: srcPkgs, Src: src}

	res := NewAdhocResolver(cfg, srcPkgs)
	if err := res.discover(patterns); err != nil {
		return Result{}, err
	}
	adhocFiles, adhocSrc, adhocMeta, adhocParseErrs, err := res.resolve()
	if err != nil {
		return Result{}, err
	}
	result.AdhocFiles = adhocFiles
	result.AdhocSrc = adhocSrc
	result.AdhocMeta = adhocMeta
	result.AdhocParseErrors = adhocParseErrs
	return result, nil
}

// LoadExternal loads the packages at importPaths as syntax: it makes no
// type information and leaves out their tests. go/packages only lists
// the packages. LoadExternal parses their GoFiles itself, so a package
// that uses cgo has its original files, not the files that cgo makes.
// A file with a syntax error keeps its partial syntax tree, and the
// result does not report the error.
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

	var paths []string
	for _, srcPkg := range srcPkgs {
		paths = append(paths, srcPkg.GoFiles...)
	}
	src, err := readFileSource(paths, cfg.Overlay)
	if err != nil {
		return Result{}, err
	}
	for _, srcPkg := range srcPkgs {
		for _, absPath := range srcPkg.GoFiles {
			astFile, _ := parseFile(cfg.Fset, absPath, src[absPath])
			srcPkg.Syntax = append(srcPkg.Syntax, astFile)
		}
	}
	return Result{LoadedPkgs: srcPkgs, Src: src}, nil
}

// NewAdhocResolver seeds an adhocResolver from srcPkgs' own already-compiled
// files and directories, so discover/resolve never re-examine what
// go/packages already settled. The synthetic go-test binary variant
// (Name="main", PkgPath="foo.test") is skipped when seeding
// dirToCompiledDir.
func NewAdhocResolver(cfg Config, srcPkgs []*packages.Package) *adhocResolver {
	r := &adhocResolver{
		cfg:                     cfg,
		alreadyResolvedFiles:    make(map[string]bool),
		dirToCompiledDir:        make(map[string]packageIdentity),
		dirToModulePath:         make(map[string]string),
		dirToReplacedModulePath: make(map[string]string),
		candidateFiles:          make(map[string]bool),
	}
	for _, srcPkg := range srcPkgs {
		for _, absPath := range srcPkg.CompiledGoFiles {
			r.alreadyResolvedFiles[absPath] = true
		}
		if srcPkg.ForTest == "" && srcPkg.Name == "main" && strings.HasSuffix(srcPkg.PkgPath, ".test") {
			continue // synthetic go-test binary, not a real import path
		}
		importPath := srcPkg.PkgPath
		if srcPkg.ForTest != "" {
			importPath = srcPkg.ForTest
		}
		modulePath := ""
		if srcPkg.Module != nil {
			modulePath = srcPkg.Module.Path
		}
		r.dirToCompiledDir[srcPkg.Dir] = packageIdentity{importPath: importPath, modulePath: modulePath}
	}
	return r
}

// isSubpath reports whether target is base or a descendant of it.
func isSubpath(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return !strings.HasPrefix(rel, "..")
}

// isVendored reports whether absPath lies under a vendor directory, at
// any depth, matching what "./..." itself excludes.
func isVendored(absPath string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(absPath), "/") {
		if seg == "vendor" {
			return true
		}
	}
	return false
}

// parseFile parses src with its comments. A file with a syntax error
// gives its partial syntax tree and an error with each syntax error.
func parseFile(fset *token.FileSet, absPath string, src []byte) (*ast.File, error) {
	return parser.ParseFile(fset, absPath, src, parser.AllErrors|parser.ParseComments|parser.SkipObjectResolution)
}

// readFileSource resolves each path's content, preferring overlay's content
// over disk for any path already present there.
func readFileSource(paths []string, overlay map[string][]byte) (map[string][]byte, error) {
	src := make(map[string][]byte)
	for _, path := range paths {
		if _, ok := src[path]; ok {
			continue
		}
		if content, ok := overlay[path]; ok {
			src[path] = content
			continue
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("reading %q: %w", path, err)
		}
		src[path] = content
	}
	return src, nil
}
