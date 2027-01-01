package newworkspace

import (
	"context"
	"fmt"
	"go/ast"
	"go/types"
	"strings"

	"github.com/pedropaccola/gomcp/internal/loader"
	"golang.org/x/tools/go/packages"
)

type adhocGroup struct {
	importPath string
	modulePath string
	dirPath    string
	files      map[string]*Syntax
}

type compiledGroup struct {
	importPath string
	modulePath string
	prod       *PackageVariant
	xtest      *PackageVariant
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
	builtPkgs := w.buildExternalPackages(res.LoadedPkgs, res.Src)
	if len(builtPkgs) == 0 {
		return fmt.Errorf("fail to build a valid external package: %q", strings.Join(importPaths, ", "))
	}
	w.installExternalPackages(builtPkgs)
	return nil
}

// InstallInternal loads patterns from the workspace's own modules,
// replacing every InternalPackage the load covers. The caller must
// already hold mu.Lock() — InstallInternal performs no locking of its
// own.
func (w *Workspace) InstallInternal(ctx context.Context, patterns ...string) error {
	res, err := loader.Load(loader.Config{
		Context: ctx,
		RootDir: w.rootDir,
		Fset:    w.fset,
		Overlay: w.vfs.DirtyFilesOverlay(w.internalPkgs),
	}, patterns...)
	if err != nil {
		return err
	}
	compiled := w.buildCompiledGroups(res.LoadedPkgs, res.Src)
	adhoc := w.buildAdhocGroups(res.AdhocFiles, res.AdhocMeta, res.AdhocSrc, res.AdhocParseErrors)
	w.installInternalPackages(compiled, adhoc)
	return nil
}

// buildAdhocGroups folds every parsed adhoc file into its directory's
// own group, one per directory regardless of how many adhoc files it
// holds. parseErrs carries each file's own parse diagnostics, if any —
// the only diagnostic kind an adhoc file can ever have, since it's
// never type-checked and never discovered via go/packages in the first
// place.
func (w *Workspace) buildAdhocGroups(files map[string]*ast.File, meta map[string]loader.FileMeta, src map[string][]byte, parseErrs map[string]error) map[string]*adhocGroup {
	byDir := make(map[string]*adhocGroup)
	for absPath, astFile := range files {
		if astFile == nil || astFile.Name == nil {
			continue // parse failed too badly to even name the package
		}
		fileMeta := meta[absPath]
		group, ok := byDir[fileMeta.DirPath]
		if !ok {
			group = &adhocGroup{
				importPath: fileMeta.ImportPath,
				modulePath: fileMeta.ModulePath,
				dirPath:    fileMeta.DirPath,
				files:      make(map[string]*Syntax),
			}
			byDir[fileMeta.DirPath] = group
		}
		var diags []FileDiagnostic
		if parseErr, ok := parseErrs[absPath]; ok {
			diags = NewDiagnosticsFromParseErrors(parseErr)
		}
		fn := NewSyntax(absPath, astFile, w.fset, src[absPath], nil, diags)
		fn.Reason = fileMeta.Reason
		group.files[fn.Name] = fn
	}
	return byDir
}

// buildCompiledGroups converts each package into its PackageVariant. It
// groups them by folder, so that installInternalPackages has the Prod and
// the XTest of a folder together.
func (w *Workspace) buildCompiledGroups(srcPkgs []*packages.Package, src map[string][]byte) map[string]*compiledGroup {
	byDir := make(map[string][]*packages.Package)
	for _, srcPkg := range srcPkgs {
		byDir[srcPkg.Dir] = append(byDir[srcPkg.Dir], srcPkg)
	}

	groups := make(map[string]*compiledGroup)
	for dirPath, srcPkgs := range byDir {
		group := &compiledGroup{}
		for _, srcPkg := range srcPkgs {
			modulePath := ""
			if srcPkg.Module != nil {
				modulePath = srcPkg.Module.Path
			}
			pkgDiags, fileDiags := NewDiagnosticsFromPackageErrors(srcPkg.Errors)
			variant := &PackageVariant{
				Files:       w.buildFiles(srcPkg, src, srcPkg.TypesInfo, fileDiags),
				Types:       srcPkg.Types,
				TypesInfo:   srcPkg.TypesInfo,
				Diagnostics: pkgDiags,
			}
			if loader.IsXTest(srcPkg) {
				group.xtest = variant
				group.importPath, group.modulePath = srcPkg.ForTest, modulePath
				continue
			}
			group.prod = variant
			group.importPath, group.modulePath = srcPkg.PkgPath, modulePath
		}
		groups[dirPath] = group
	}
	return groups
}

// buildExternalPackages converts each loaded package into its
// ExternalPackage, keyed by import path. It drops a package that has no
// syntax. go/packages reports an import path that it cannot resolve as
// such a package, with an error.
func (w *Workspace) buildExternalPackages(srcPkgs []*packages.Package, src map[string][]byte) map[string]*ExternalPackage {
	external := make(map[string]*ExternalPackage)
	for _, srcPkg := range srcPkgs {
		if len(srcPkg.Syntax) == 0 {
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
			Files:      w.buildFiles(srcPkg, src, nil, nil),
		}
	}
	return external
}

// buildFiles builds a Files map keyed by basename from srcPkg's parsed
// syntax, pairing each file with its own source bytes, type
// information, and diagnostics. typesInfo is nil for an external
// package, which has syntax only. fileDiags may be nil.
func (w *Workspace) buildFiles(srcPkg *packages.Package, src map[string][]byte, typesInfo *types.Info, fileDiags map[string][]FileDiagnostic) map[string]*Syntax {
	files := make(map[string]*Syntax, len(srcPkg.Syntax))
	for _, astFile := range srcPkg.Syntax {
		absPath := w.fset.File(astFile.FileStart).Name()
		fileSyntax := NewSyntax(absPath, astFile, w.fset, src[absPath], typesInfo, fileDiags[absPath])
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

// installInternalPackages builds a fresh, validated InternalPackage for
// every directory named by compiled and/or adhoc, replacing whatever
// existed at that import path — never a partial in-place update.
func (w *Workspace) installInternalPackages(compiled map[string]*compiledGroup, adhoc map[string]*adhocGroup) {
	dirs := make(map[string]bool, len(compiled)+len(adhoc))
	for dirPath := range compiled {
		dirs[dirPath] = true
	}
	for dirPath := range adhoc {
		dirs[dirPath] = true
	}

	for dirPath := range dirs {
		importPath, modulePath := "", ""
		var prod, xtest *PackageVariant
		if c := compiled[dirPath]; c != nil {
			importPath, modulePath, prod, xtest = c.importPath, c.modulePath, c.prod, c.xtest
		}
		var adhocFiles map[string]*Syntax
		if a := adhoc[dirPath]; a != nil {
			adhocFiles = a.files
			if importPath == "" {
				importPath = a.importPath
			}
			if modulePath == "" {
				modulePath = a.modulePath
			}
		}

		ip, err := NewInternalPackage(importPath, modulePath, dirPath, prod, xtest, adhocFiles)
		if err != nil {
			continue
		}
		w.internalPkgs[importPath] = ip
	}
}
