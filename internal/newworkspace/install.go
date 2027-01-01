package newworkspace

import (
	"context"
	"fmt"
	"go/types"
	"strings"

	"github.com/pedropaccola/gomcp/internal/loader"
	"golang.org/x/tools/go/packages"
)

// folderGroup is what a load gives for one folder.
type folderGroup struct {
	importPath string
	modulePath string
	prod       *PackageVariant
	xtest      *PackageVariant
	adhoc      map[string]*Syntax // keyed by basename
}

// InstallExternal loads importPaths as read-only dependencies, replacing
// every ExternalPackage the load covers. Errors when the load produced
// no installable package at all, since go/packages reports an
// unresolvable import path as an ordinary package rather than as a
// failure.
func (w *Workspace) InstallExternal(ctx context.Context, importPaths ...string) error {
	res, err := loader.LoadExternal(loader.Config{
		Context: ctx,
		RootDir: w.rootDir,
		Fset:    w.fset,
		Overlay: w.vfs.DirtyFilesOverlay(w.internalPkgs),
	}, importPaths...)
	if err != nil {
		return err
	}
	builtPkgs := w.buildExternalPackages(res.LoadedPkgs, res.Files)
	if len(builtPkgs) == 0 {
		return fmt.Errorf("fail to build a valid external package: %q", strings.Join(importPaths, ", "))
	}
	w.installExternalPackages(builtPkgs)
	return nil
}

// InstallInternal loads the packages of the workspace, and replaces each
// InternalPackage that the load gives. It drops a folder that is in no
// module. The caller must hold mu.Lock().
func (w *Workspace) InstallInternal(ctx context.Context) error {
	res, err := loader.Load(loader.Config{
		Context: ctx,
		RootDir: w.rootDir,
		Fset:    w.fset,
		Overlay: w.vfs.DirtyFilesOverlay(w.internalPkgs),
	})
	if err != nil {
		return err
	}
	groups := w.buildCompiledGroups(res.LoadedPkgs, res.Files)
	w.addAdhocFiles(groups, res.AdhocFolders, res.Files)
	for dirPath, group := range groups {
		ip, err := NewInternalPackage(group.importPath, group.modulePath, dirPath, group.prod, group.xtest, group.adhoc)
		if err != nil {
			continue
		}
		w.internalPkgs[group.importPath] = ip
	}
	return nil
}

// addAdhocFiles adds the adhoc files of each folder to the group of that
// folder. It makes the group when the folder has no type-checked package. The
// only diagnostics of an adhoc file are its syntax errors.
func (w *Workspace) addAdhocFiles(groups map[string]*folderGroup, folders []loader.AdhocFolder, files map[string]*loader.File) {
	for _, folder := range folders {
		group := groups[folder.DirPath]
		if group == nil {
			group = &folderGroup{importPath: folder.ImportPath, modulePath: folder.ModulePath}
			groups[folder.DirPath] = group
		}
		group.adhoc = make(map[string]*Syntax, len(folder.FilePaths))
		for _, absPath := range folder.FilePaths {
			file := files[absPath]
			diags := NewDiagnosticsFromSyntaxErrors(file.SyntaxErrors)
			fileSyntax := NewSyntax(absPath, file.Syntax, w.fset, file.Source, nil, diags)
			group.adhoc[fileSyntax.Name] = fileSyntax
		}
	}
}

// buildCompiledGroups converts each package into its PackageVariant. It
// groups them by folder, so that the Prod and the XTest of a folder are
// together.
func (w *Workspace) buildCompiledGroups(srcPkgs []*packages.Package, parsed map[string]*loader.File) map[string]*folderGroup {
	groups := make(map[string]*folderGroup)
	for _, srcPkg := range srcPkgs {
		group := groups[srcPkg.Dir]
		if group == nil {
			group = &folderGroup{}
			groups[srcPkg.Dir] = group
		}
		if srcPkg.Module != nil {
			group.modulePath = srcPkg.Module.Path
		}
		pkgDiags, fileDiags := NewDiagnosticsFromPackageErrors(srcPkg.Errors)
		variant := &PackageVariant{
			Files:       w.buildFiles(srcPkg, parsed, srcPkg.TypesInfo, fileDiags),
			Types:       srcPkg.Types,
			TypesInfo:   srcPkg.TypesInfo,
			Diagnostics: pkgDiags,
		}
		if loader.IsXTest(srcPkg) {
			group.importPath, group.xtest = srcPkg.ForTest, variant
		} else {
			group.importPath, group.prod = srcPkg.PkgPath, variant
		}
	}
	return groups
}

// buildExternalPackages converts each loaded package into its
// ExternalPackage, keyed by import path. It drops a package that has no
// files. go/packages reports an import path that it cannot resolve as
// such a package, with an error.
func (w *Workspace) buildExternalPackages(srcPkgs []*packages.Package, parsed map[string]*loader.File) map[string]*ExternalPackage {
	external := make(map[string]*ExternalPackage)
	for _, srcPkg := range srcPkgs {
		if len(srcPkg.GoFiles) == 0 {
			continue // nothing to read: never installable
		}
		modulePath := ""
		if srcPkg.Module != nil {
			modulePath = srcPkg.Module.Path
		}
		external[srcPkg.PkgPath] = &ExternalPackage{
			PkgName:    srcPkg.Name,
			ImportPath: srcPkg.PkgPath,
			modulePath: modulePath,
			Files:      w.buildFiles(srcPkg, parsed, nil, nil),
		}
	}
	return external
}

// buildFiles gives the files of srcPkg, keyed by basename. parsed has their
// syntax and their source, and fileDiags has their diagnostics, both by
// absolute path. typesInfo is nil for an external package, which has syntax
// only. fileDiags may be nil.
func (w *Workspace) buildFiles(srcPkg *packages.Package, parsed map[string]*loader.File, typesInfo *types.Info, fileDiags map[string][]FileDiagnostic) map[string]*Syntax {
	files := make(map[string]*Syntax, len(srcPkg.GoFiles))
	for _, absPath := range srcPkg.GoFiles {
		file := parsed[absPath]
		fileSyntax := NewSyntax(absPath, file.Syntax, w.fset, file.Source, typesInfo, fileDiags[absPath])
		files[fileSyntax.Name] = fileSyntax
	}
	return files
}

// installExternalPackages stores every built ExternalPackage under its
// own import path, replacing whatever existed there.
func (w *Workspace) installExternalPackages(external map[string]*ExternalPackage) {
	for importPath, ep := range external {
		w.externalPkgs[importPath] = ep
	}
}
