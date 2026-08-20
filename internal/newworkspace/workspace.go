package newworkspace

import (
	"context"
	"errors"
	"go/token"
	"strings"
	"sync"

	"github.com/pedropaccola/gomcp/internal/newmodel"
)

var (
	ErrPkgNotFound    = errors.New("package not found")
	ErrFileNotFound   = errors.New("file not found")
	ErrSymbolNotFound = errors.New("symbol not found")
)

type Workspace struct {
	mu sync.RWMutex

	rootDir string

	vfs      *OverlayFS
	fset     *token.FileSet
	depGraph *DependencyGraph

	// both maps keyed by ImportPath
	internalPkgs map[string]Package
	externalPkgs map[string]Package
}

// Bootstrap performs the workspace's initial install, loading every
// internal package under rootDir.
func (w *Workspace) Bootstrap(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.InstallInternal(ctx, "./...")
}

// ResolveModules resolves every distinct module path among internalPkgs.
func (w *Workspace) ResolveModules() []newmodel.PackageEntryShort {
	w.mu.RLock()
	defer w.mu.RUnlock()

	seen := make(map[string]bool)
	var entries []newmodel.PackageEntryShort
	for _, pkg := range w.internalPkgs {
		mp := pkg.ModulePath()
		if mp == "" || seen[mp] {
			continue
		}
		seen[mp] = true
		entries = append(entries, newmodel.PackageEntryShort{Target: mp})
	}
	return entries
}

// ResolvePackages resolves a slice of targets into Package. It is the only
// resolver that, if no targets were passed, resolves all workspace's internal
// packages.
func (w *Workspace) ResolvePackages(ctx context.Context, targets []string) []newmodel.PackageEntry {
	w.mu.Lock()
	defer w.mu.Unlock()

	if len(targets) == 0 { // Resolve all internal pkgs
		pkgEntries := make([]newmodel.PackageEntry, 0, len(w.internalPkgs))
		for _, pkg := range w.internalPkgs {
			pkgEntries = append(pkgEntries, newmodel.PackageEntry{
				Target: pkg.Target().RenderPackage(),
			})
		}
		return pkgEntries
	}

	validTargets, invalidTargets := ParseTargets(targets)
	pkgEntries := make([]newmodel.PackageEntry, 0, len(validTargets)+len(invalidTargets))
	for target, err := range invalidTargets {
		pkgEntries = append(pkgEntries, newmodel.PackageEntry{
			Target: target,
			Error:  err.Error(),
		})
	}
	for _, target := range validTargets {
		pkgEntry := newmodel.PackageEntry{
			Target: target.RenderPackage(),
		}
		_, err := w.resolvePackage(ctx, target)
		if err != nil {
			pkgEntry.Error = err.Error()
		}
		pkgEntries = append(pkgEntries, pkgEntry)
	}
	return pkgEntries
}

// ResolveFiles resolves targets into FileEntry, expanding a
// package-scoped target to every file it contains.
func (w *Workspace) ResolveFiles(ctx context.Context, targets []string) []newmodel.FileEntry {
	if len(targets) == 0 {
		return []newmodel.FileEntry{}
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	validTargets, invalidTargets := ParseTargets(targets)
	fileEntries := make([]newmodel.FileEntry, 0, len(validTargets)+len(invalidTargets))
	for target, err := range invalidTargets {
		fileEntries = append(fileEntries, newmodel.FileEntry{
			Target: target,
			Error:  err.Error(),
		})
	}
	for _, target := range validTargets {
		switch target.Scope() {
		case ScopePackage:
			pkg, err := w.resolvePackage(ctx, target)
			if err != nil {
				fileEntries = append(fileEntries, newmodel.FileEntry{
					Target: target.RenderPackage(),
					Error:  err.Error(),
				})
				continue
			}
			for _, file := range pkg.AllFiles() {
				fileEntries = append(fileEntries, fileEntryFrom(file))
			}
		default: // ScopeFile or deeper
			file, err := w.resolveFile(ctx, target)
			if err != nil {
				fileEntries = append(fileEntries, newmodel.FileEntry{
					Target: target.RenderFile(),
					Error:  err.Error(),
				})
				continue
			}
			fileEntries = append(fileEntries, fileEntryFrom(file))
		}
	}
	return fileEntries
}

// ResolveSymbols resolves targets into SymbolEntry, expanding a
// package- or file-scoped target to every symbol it contains.
func (w *Workspace) ResolveSymbols(ctx context.Context, targets []string) []newmodel.SymbolEntry {
	if len(targets) == 0 {
		return []newmodel.SymbolEntry{}
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	validTargets, invalidTargets := ParseTargets(targets)
	symbolEntries := make([]newmodel.SymbolEntry, 0, len(validTargets)+len(invalidTargets))
	for target, err := range invalidTargets {
		symbolEntries = append(symbolEntries, newmodel.SymbolEntry{
			Target: target,
			Error:  err.Error(),
		})
	}
	for _, target := range validTargets {
		switch target.Scope() {
		case ScopePackage:
			pkg, err := w.resolvePackage(ctx, target)
			if err != nil {
				symbolEntries = append(symbolEntries, newmodel.SymbolEntry{
					Target: target.RenderPackage(),
					Error:  err.Error(),
				})
				continue
			}
			for _, file := range pkg.AllFiles() {
				for _, sym := range file.AllSymbols() {
					symbolEntries = append(symbolEntries, symbolEntryFrom(sym))
				}
			}
		case ScopeFile:
			file, err := w.resolveFile(ctx, target)
			if err != nil {
				symbolEntries = append(symbolEntries, newmodel.SymbolEntry{
					Target: target.RenderFile(),
					Error:  err.Error(),
				})
				continue
			}
			for _, sym := range file.AllSymbols() {
				symbolEntries = append(symbolEntries, symbolEntryFrom(sym))
			}
		default: // ScopeSymbol
			sym, err := w.resolveSymbol(ctx, target)
			if err != nil {
				symbolEntries = append(symbolEntries, newmodel.SymbolEntry{
					Target: target.RenderSymbol(),
					Error:  err.Error(),
				})
				continue
			}
			symbolEntries = append(symbolEntries, symbolEntryFrom(sym))
		}
	}
	return symbolEntries
}

// resolvePackage looks up target's package on both maps indexed by
// Workspace, lazily installing it as an external dependency on a
// miss that doesn't look internal.
func (w *Workspace) resolvePackage(ctx context.Context, t Target) (Package, error) {
	if pkg, ok := w.internalPkgs[t.ImportPath]; ok {
		return pkg, nil
	}
	if pkg, ok := w.externalPkgs[t.ImportPath]; ok {
		return pkg, nil
	}
	if w.belongsToLoadedModule(t.ImportPath) {
		return nil, ErrPkgNotFound
	}
	if err := w.InstallExternal(ctx, t.ImportPath); err != nil {
		return nil, ErrPkgNotFound
	}
	if pkg, ok := w.externalPkgs[t.ImportPath]; ok {
		return pkg, nil
	}
	return nil, ErrPkgNotFound
}

// resolveFile looks up target's file within its resolved package.
func (w *Workspace) resolveFile(ctx context.Context, t Target) (File, error) {
	pkg, err := w.resolvePackage(ctx, t)
	if err != nil {
		return File{}, err
	}
	file, ok := pkg.FileAt(t.FileName)
	if !ok {
		return File{}, ErrFileNotFound
	}
	return file, nil
}

// resolveSymbol looks up target's symbol within its resolved file.
func (w *Workspace) resolveSymbol(ctx context.Context, t Target) (Symbol, error) {
	file, err := w.resolveFile(ctx, t)
	if err != nil {
		return Symbol{}, err
	}
	sym, ok := file.SymbolAt(t.SymbolRecv, t.SymbolName)
	if !ok {
		return Symbol{}, ErrSymbolNotFound
	}
	return sym, nil
}

// belongsToLoadedModule reports whether importPath falls under a
// module already loaded into internalPkgs or externalPkgs. A
// heuristic signal that a resolve miss is more likely stale data or
// a typo than a genuine unloaded dependency.
func (w *Workspace) belongsToLoadedModule(importPath string) bool {
	matches := func(pkgs map[string]Package) bool {
		for _, pkg := range pkgs {
			modulePath := pkg.ModulePath()
			if modulePath == "" {
				continue
			}
			if importPath == modulePath || strings.HasPrefix(importPath, modulePath+"/") {
				return true
			}
		}
		return false
	}
	return matches(w.internalPkgs) || matches(w.externalPkgs)
}

func fileEntryFrom(file File) newmodel.FileEntry {
	return newmodel.FileEntry{
		Target:      file.Target.RenderFile(),
		FileAccess:  file.Access.String(),
		TypeChecked: new(file.IsTypeChecked),
		Docs:        file.Doc(),
		Directives:  file.Directives(),
	}
}

func symbolEntryFrom(sym Symbol) newmodel.SymbolEntry {
	return newmodel.SymbolEntry{
		Target:          sym.Target.RenderSymbol(),
		FileAccess:      sym.Access.String(),
		TypeChecked:     new(sym.IsTypeChecked),
		SymbolKind:      sym.Kind.String(),
		SymbolSignature: sym.Signature(),
		Source:          sym.Source(),
		Directives:      sym.Directives(),
	}
}

func NewWorkspace(rootDir string) *Workspace {
	return &Workspace{
		rootDir:      rootDir,
		vfs:          NewOverlayFS(),
		fset:         token.NewFileSet(),
		depGraph:     NewDependencyGraph(),
		internalPkgs: make(map[string]Package),
		externalPkgs: make(map[string]Package),
	}
}
