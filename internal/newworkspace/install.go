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
	loaded, err := loader.LoadExternal(w.loaderConfig(ctx), importPaths...)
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

// InstallInternal loads the packages of the workspace, and replaces each
// internal package that the load gives. The caller must hold mu.Lock().
func (w *Workspace) InstallInternal(ctx context.Context) error {
	loaded, err := loader.Load(w.loaderConfig(ctx))
	if err != nil {
		return err
	}
	for importPath, pkg := range loaded {
		w.internalPkgs[importPath] = &Package{Package: pkg}
	}
	return nil
}

func (w *Workspace) loaderConfig(ctx context.Context) loader.Config {
	return loader.Config{
		Context: ctx,
		RootDir: w.rootDir,
		Fset:    w.fset,
		Overlay: w.vfs.DirtyFilesOverlay(w.internalPkgs),
	}
}
