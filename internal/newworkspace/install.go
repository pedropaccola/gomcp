package newworkspace

import (
	"context"

	"github.com/pedropaccola/gomcp/internal/loader"
)

// InstallExternal loads the external packages at importPaths, and replaces each
// one that the load gives. It leaves out a folder that is an internal package.
// A replace directive can give such a folder a second import path, but a target
// has only the import path of the module itself. The caller must hold
// mu.Lock().
func (w *Workspace) InstallExternal(ctx context.Context, importPaths ...string) error {
	loaded, err := w.snapshot.LoadExternal(ctx, importPaths...)
	if err != nil {
		return err
	}
	isInternalDir := map[string]bool{}
	for _, pkg := range w.internalPkgs {
		isInternalDir[pkg.DirPath] = true
	}
	for importPath, pkg := range loaded {
		if !isInternalDir[pkg.DirPath] {
			w.externalPkgs[importPath] = &Package{Package: pkg, IsExternal: true}
		}
	}
	return nil
}

// InstallInternal replaces the internal packages with those of snapshot. The
// caller must hold mu.Lock().
func (w *Workspace) InstallInternal(snapshot *loader.Snapshot) {
	w.snapshot = snapshot
	w.internalPkgs = make(map[string]*Package, len(snapshot.Packages))
	for importPath, pkg := range snapshot.Packages {
		w.internalPkgs[importPath] = &Package{Package: pkg}
	}
}
