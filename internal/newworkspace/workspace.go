package newworkspace

import (
	"context"
	"errors"
	"fmt"
	"go/token"
	"go/types"
	"regexp"
	"strings"
	"sync"

	"github.com/pedropaccola/gomcp/internal/loader"
	"github.com/pedropaccola/gomcp/internal/newmodel"
)

var (
	ErrInvalidSymbol    = errors.New("symbol is invalid for this resolution")
	ErrMalformedPattern = errors.New("malformed pattern")
	ErrNotTypeChecked   = errors.New("symbol is not type-checked")
	ErrPkgNotFound      = errors.New("package not found")
)

type Workspace struct {
	mu sync.RWMutex

	rootDir string

	vfs  *OverlayFS
	fset *token.FileSet

	// both maps keyed by ImportPath.
	internalPkgs map[string]*Package
	externalPkgs map[string]*Package
}

// Diagnostics returns every problem currently recorded across the
// workspace, each at the narrowest target it can be attributed to: a
// symbol where the position falls inside a declaration, its file
// otherwise, and the package itself for problems carrying no position.
func (w *Workspace) Diagnostics() []newmodel.DiagnosticEntry {
	w.mu.RLock()
	defer w.mu.RUnlock()

	entries := []newmodel.DiagnosticEntry{}
	for _, pkg := range w.internalPkgs {
		for _, diag := range pkg.Diagnostics {
			entries = append(entries, diagnosticEntryFrom(pkg.Target(), diag))
		}
		for _, file := range pkg.AllFiles() {
			for _, diag := range file.Diagnostics {
				entries = append(entries, diagnosticEntryFrom(file.targetAt(diag.Pos), diag))
			}
		}
	}
	return entries
}

// FindImplementors returns every internal declaration naming a type
// that satisfies the interface at target, alongside that interface's
// own target. Declarations, not types: a type reachable under an alias
// is reported under both names.
//
// Both the value and pointer forms are tested, so a type satisfying the
// interface only through pointer-receiver methods is still reported —
// under its own declaration.
func (w *Workspace) FindImplementors(target string) (string, []newmodel.SymbolEntryShort, error) {
	t, err := ParseTarget(target)
	if err != nil {
		return "", nil, err
	}
	if t.Scope() != ScopeSymbol {
		return "", nil, ErrSymbolNotFound
	}

	w.mu.RLock()
	defer w.mu.RUnlock()

	sym, err := w.resolveSymbol(t, false)
	if err != nil {
		return "", nil, err
	}
	if sym.Kind != KindType {
		return "", nil, fmt.Errorf("%w: symbol kind %q, want %q", ErrInvalidSymbol, sym.Kind, KindType)
	}
	obj := sym.TypesObject()
	if obj == nil {
		return "", nil, ErrNotTypeChecked
	}
	unaliased := types.Unalias(obj.Type())
	iface, ok := unaliased.Underlying().(*types.Interface)
	if !ok {
		return "", nil, fmt.Errorf("%w: %s is not an interface", ErrInvalidSymbol, target)
	}
	if iface.Empty() {
		return "", nil, fmt.Errorf("%w: %s is an empty interface, satisfied by every type", ErrInvalidSymbol, target)
	}
	// Stays nil for an alias of an interface literal (type Any =
	// interface{ M() }): valid, but with no declaration of its own to
	// exclude from the results or to echo back.
	var ifaceObj types.Object
	if named, ok := unaliased.(*types.Named); ok {
		ifaceObj = named.Obj()
	}

	entries := []newmodel.SymbolEntryShort{}
	for _, pkg := range w.internalPkgs {
		for _, s := range pkg.AllSymbols() {
			if s.Kind != KindType || s.Target == sym.Target {
				continue
			}
			candidate := s.TypesObject()
			if candidate == nil {
				continue // not type-checked: no object to test
			}
			if candidate == ifaceObj {
				continue // the interface's own declaration
			}
			// Never unaliased: an alias satisfies the interface in its own
			// right and is reported under its own name.
			candidateType := candidate.Type()
			if types.Implements(candidateType, iface) || types.Implements(types.NewPointer(candidateType), iface) {
				entries = append(entries, symbolEntryShortFrom(s))
			}
		}
	}

	resolved := ""
	if ifaceObj != nil {
		if typeSym, err := w.internalPkgs[t.ImportPath].SymbolAtTypesObject(ifaceObj); err == nil {
			resolved = typeSym.Target.RenderSymbol()
		}
	}
	return resolved, entries, nil
}

// FindMethods returns every method declared on the type at target,
// across every file of its package, alongside that type's own target.
// The second is always populated and only differs from target when the
// target named an alias, which is unaliased before its methods are
// collected.
// Declared, not the full method set: a promoted method belongs to the
// embedded type and is found by querying that type instead.
func (w *Workspace) FindMethods(target string) (string, []newmodel.SymbolEntryShort, error) {
	t, err := ParseTarget(target)
	if err != nil {
		return "", nil, err
	}
	if t.Scope() != ScopeSymbol {
		return "", nil, ErrSymbolNotFound
	}

	w.mu.RLock()
	defer w.mu.RUnlock()

	sym, err := w.resolveSymbol(t, false)
	if err != nil {
		return "", nil, err
	}
	if sym.Kind != KindType {
		return "", nil, fmt.Errorf("%w: symbol kind %q, want %q", ErrInvalidSymbol, sym.Kind, KindType)
	}
	obj := sym.TypesObject()
	if obj == nil {
		return "", nil, ErrNotTypeChecked
	}
	namedType, ok := types.Unalias(obj.Type()).(*types.Named)
	if !ok {
		// No defined type behind the target, so nothing can declare a
		// method on it. An answer, not a failure.
		return "", []newmodel.SymbolEntryShort{}, nil
	}
	// Checked on the underlying type. "type MyReader io.Reader" is an interface that reads as
	// a bare identifier.
	if _, isInterface := namedType.Underlying().(*types.Interface); isInterface {
		return "", nil, fmt.Errorf("%w: %s is an interface, want a defined type", ErrInvalidSymbol, target)
	}

	// Methods gives only the declared methods, not the promoted ones. An alias
	// of an instantiated generic type names copies of the methods, so this
	// reads the methods of the origin.
	declaredMethods := make(map[types.Object]bool, namedType.NumMethods())
	for method := range namedType.Origin().Methods() {
		declaredMethods[method] = true
	}

	pkg := w.internalPkgs[t.ImportPath]
	entries := []newmodel.SymbolEntryShort{}
	for _, s := range pkg.AllSymbols() {
		if s.Kind == KindMethod && declaredMethods[s.TypesObject()] {
			entries = append(entries, symbolEntryShortFrom(s))
		}
	}

	resolved := ""
	if typeSym, err := pkg.SymbolAtTypesObject(namedType.Obj()); err == nil {
		resolved = typeSym.Target.RenderSymbol()
	}
	return resolved, entries, nil
}

// FindReferences returns every internal declaration that references the
// symbol at target. One entry per referencing declaration, however
// many times it references it, and never the target's own declaration.
// A file that is not type-checked gives no reference.
func (w *Workspace) FindReferences(target string) ([]newmodel.SymbolEntryShort, error) {
	t, err := ParseTarget(target)
	if err != nil {
		return nil, err
	}
	if t.Scope() != ScopeSymbol {
		return nil, ErrSymbolNotFound
	}

	w.mu.RLock()
	defer w.mu.RUnlock()

	sym, err := w.resolveSymbol(t, false)
	if err != nil {
		return nil, err
	}
	obj := sym.TypesObject()
	if obj == nil {
		return nil, ErrNotTypeChecked
	}

	entries := []newmodel.SymbolEntryShort{}
	for _, pkg := range w.internalPkgs {
		for _, s := range pkg.AllSymbols() {
			if s.Target == sym.Target {
				continue // a recursive declaration is not its own reference
			}
			if s.IsReferenceOf(obj) {
				entries = append(entries, symbolEntryShortFrom(s))
			}
		}
	}
	return entries, nil
}

// FindSymbolsMatching returns every internal symbol whose full source
// (doc comment, signature, and body) matches pattern. It matches the
// text, so it also searches the files that are not type-checked. It does
// not search the external packages.
func (w *Workspace) FindSymbolsMatching(pattern string) ([]newmodel.SymbolEntryShort, error) {
	if pattern == "" {
		return []newmodel.SymbolEntryShort{}, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrMalformedPattern, err)
	}

	w.mu.RLock()
	defer w.mu.RUnlock()

	entries := []newmodel.SymbolEntryShort{}
	for _, pkg := range w.internalPkgs {
		for _, sym := range pkg.AllSymbols() {
			if re.MatchString(sym.Source()) {
				entries = append(entries, symbolEntryShortFrom(sym))
			}
		}
	}
	return entries, nil
}

// Rebuild loads every internal package under rootDir and installs it
// wholesale, discarding every unflushed edit and pending deletion, and
// reports the targets it discarded. An empty workspace has nothing to
// discard.
// The fresh state is built before anything is replaced, so a failed load
// leaves the current workspace untouched.
func (w *Workspace) Rebuild(ctx context.Context) ([]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	// Captured before the swap, which replaces the overlay holding them.
	marked := w.vfs.MarkedTargets()

	fresh := NewWorkspace(w.rootDir)
	if err := fresh.InstallInternal(ctx); err != nil {
		return nil, err
	}

	w.fset = fresh.fset
	w.vfs = fresh.vfs
	w.internalPkgs = fresh.internalPkgs
	w.externalPkgs = fresh.externalPkgs

	discarded := make([]string, 0, len(marked))
	for _, target := range marked {
		discarded = append(discarded, target.RenderFile())
	}
	return discarded, nil
}

// ResolveFiles resolves targets into FileEntry, expanding a
// package-scoped target to every file it contains.
func (w *Workspace) ResolveFiles(ctx context.Context, targets []string) []newmodel.FileEntry {
	if len(targets) == 0 {
		return []newmodel.FileEntry{}
	}

	validTargets, invalidTargets := ParseTargets(targets)
	w.installMissingExternals(ctx, validTargets)

	w.mu.RLock()
	defer w.mu.RUnlock()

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
			pkg, err := w.resolvePackage(target, true)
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
			file, err := w.resolveFile(target, true)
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

// ResolveModules resolves every distinct module path among internalPkgs.
func (w *Workspace) ResolveModules() []newmodel.PackageEntryShort {
	w.mu.RLock()
	defer w.mu.RUnlock()

	seen := make(map[string]bool)
	entries := []newmodel.PackageEntryShort{}
	for _, pkg := range w.internalPkgs {
		mp := pkg.ModulePath
		if seen[mp] {
			continue
		}
		seen[mp] = true
		entries = append(entries, newmodel.PackageEntryShort{Target: mp})
	}
	return entries
}

// ResolvePackages returns each internal package of the workspace.
func (w *Workspace) ResolvePackages() []newmodel.PackageEntryShort {
	w.mu.RLock()
	defer w.mu.RUnlock()

	entries := make([]newmodel.PackageEntryShort, 0, len(w.internalPkgs))
	for _, pkg := range w.internalPkgs {
		entries = append(entries, newmodel.PackageEntryShort{Target: pkg.Target().RenderPackage()})
	}
	return entries
}

// ResolveSymbols resolves targets into SymbolEntry, expanding a
// package- or file-scoped target to every symbol it contains.
func (w *Workspace) ResolveSymbols(ctx context.Context, targets []string) []newmodel.SymbolEntry {
	validTargets, invalidTargets := ParseTargets(targets)
	w.installMissingExternals(ctx, validTargets)

	w.mu.RLock()
	defer w.mu.RUnlock()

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
			pkg, err := w.resolvePackage(target, true)
			if err != nil {
				symbolEntries = append(symbolEntries, newmodel.SymbolEntry{
					Target: target.RenderPackage(),
					Error:  err.Error(),
				})
				continue
			}
			for _, sym := range pkg.AllSymbols() {
				symbolEntries = append(symbolEntries, symbolEntryFrom(sym))
			}
		case ScopeFile:
			file, err := w.resolveFile(target, true)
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
			sym, err := w.resolveSymbol(target, true)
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

// belongsToLoadedModule reports whether importPath falls under a
// module already loaded into internalPkgs or externalPkgs. A
// heuristic signal that a resolve miss is more likely stale data or
// a typo than a genuine unloaded dependency.
func (w *Workspace) belongsToLoadedModule(importPath string) bool {
	// Respects the path boundary, so module "internal" does not claim
	// import path "internalfoo".
	under := func(modulePath string) bool {
		return modulePath != "" &&
			(importPath == modulePath || strings.HasPrefix(importPath, modulePath+"/"))
	}
	for _, pkg := range w.internalPkgs {
		if under(pkg.ModulePath) {
			return true
		}
	}
	for _, pkg := range w.externalPkgs {
		if under(pkg.ModulePath) {
			return true
		}
	}
	return false
}

// installMissingExternals loads, in one batch, every import path among
// targets that is not currently resolvable and does not belong to an
// already-loaded module. It acquires and releases the workspace lock
// itself: a read lock to find what is missing, then a write lock to
// install it.
//
// Load failures are deliberately not reported. An import path that
// fails to load stays unresolved.
func (w *Workspace) installMissingExternals(ctx context.Context, targets []Target) {
	w.mu.RLock()
	seen := make(map[string]bool, len(targets))
	var missing []string
	for _, t := range targets {
		if seen[t.ImportPath] {
			continue
		}
		seen[t.ImportPath] = true
		if _, err := w.resolvePackage(t, true); err == nil {
			continue
		}
		if w.belongsToLoadedModule(t.ImportPath) {
			continue
		}
		missing = append(missing, t.ImportPath)
	}
	w.mu.RUnlock()

	if len(missing) == 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.InstallExternal(ctx, missing...)
}

// resolveFile looks up t's file within its resolved package.
func (w *Workspace) resolveFile(t Target, includeExternal bool) (File, error) {
	pkg, err := w.resolvePackage(t, includeExternal)
	if err != nil {
		return File{}, err
	}
	return pkg.FileAt(t.FileName)
}

// resolvePackage looks up target, consulting externalPkgs only when
// includeExternal is set.
func (w *Workspace) resolvePackage(target Target, includeExternal bool) (*Package, error) {
	if pkg, ok := w.internalPkgs[target.ImportPath]; ok {
		return pkg, nil
	}
	if includeExternal {
		if pkg, ok := w.externalPkgs[target.ImportPath]; ok {
			return pkg, nil
		}
	}
	return nil, ErrPkgNotFound
}

// resolveSymbol looks up t's symbol within its resolved file.
func (w *Workspace) resolveSymbol(t Target, includeExternal bool) (Symbol, error) {
	file, err := w.resolveFile(t, includeExternal)
	if err != nil {
		return Symbol{}, err
	}
	return file.SymbolAt(t.SymbolRecv, t.SymbolName)
}

func NewWorkspace(rootDir string) *Workspace {
	return &Workspace{
		rootDir:      rootDir,
		vfs:          NewOverlayFS(),
		fset:         token.NewFileSet(),
		internalPkgs: make(map[string]*Package),
		externalPkgs: make(map[string]*Package),
	}
}

func diagnosticEntryFrom(target Target, diag loader.Diagnostic) newmodel.DiagnosticEntry {
	return newmodel.DiagnosticEntry{
		Target:   target.RenderSymbol(),
		DiagKind: string(diag.Kind),
		Message:  diag.Msg,
	}
}

func fileEntryFrom(file File) newmodel.FileEntry {
	return newmodel.FileEntry{
		Target:      file.Target.RenderFile(),
		FileAccess:  file.Access.String(),
		TypeChecked: file.IsTypeChecked(),
		Docs:        file.Doc(),
		Directives:  file.Directives(),
	}
}

func symbolEntryFrom(sym Symbol) newmodel.SymbolEntry {
	return newmodel.SymbolEntry{
		SymbolEntryShort: symbolEntryShortFrom(sym),
		Source:           sym.Source(),
		Directives:       sym.Directives(),
	}
}

func symbolEntryShortFrom(sym Symbol) newmodel.SymbolEntryShort {
	return newmodel.SymbolEntryShort{
		Target:          sym.Target.RenderSymbol(),
		FileAccess:      sym.File.Access.String(),
		TypeChecked:     sym.File.IsTypeChecked(),
		SymbolKind:      sym.Kind.String(),
		SymbolSignature: sym.Signature(),
	}
}
