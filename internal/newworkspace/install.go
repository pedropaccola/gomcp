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

const (
	Standard PkgVariant = iota
	TestBinary
	InternalTest
	ExternalTest
)

// PkgVariant represents one of 4 possible package variants the
// go/build generates.
type PkgVariant int

// classifyPkgVariant classifies a loaded Package using the following
// fields (requires NeedForTest mode):
// - Standard: ForTest="" && PkgPath=foo"
// - TestBinary:  ForTest="" && Name="main" && PkgPath="foo.test"
// - InternalTest: ForTest=foo && PkgPath=foo
// - ExternalTest: ForTest=foo && PkgPath=foo_test
func classifyPkgVariant(srcPkg *packages.Package) PkgVariant {
	switch {
	case srcPkg.ForTest == srcPkg.PkgPath:
		return InternalTest
	case srcPkg.ForTest != "":
		return ExternalTest
	case srcPkg.Name == "main" && strings.HasSuffix(srcPkg.PkgPath, ".test"):
		return TestBinary
	default:
		return Standard
	}
}

type compiledGroup struct {
	importPath string
	modulePath string
	prod       *PackageVariant
	xtest      *PackageVariant
}

type adhocGroup struct {
	importPath string
	modulePath string
	dirPath    string
	files      map[string]*Syntax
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
	}, false, patterns...)
	if err != nil {
		return err
	}
	compiled := w.buildCompiledGroups(dedupeVariants(res.LoadedPkgs), res.Src)
	adhoc := w.buildAdhocGroups(res.AdhocFiles, res.AdhocMeta, res.AdhocSrc, res.AdhocParseErrors)
	w.installInternalPackages(compiled, adhoc)
	return nil
}

// buildFiles builds a Files map keyed by basename from srcPkg's parsed
// syntax, pairing each file with its own source bytes, type
// information, and diagnostics. typesInfo may be nil, for a package
// whose type information the workspace does not retain. fileDiags may
// be nil.
func (w *Workspace) buildFiles(srcPkg *packages.Package, src map[string][]byte, typesInfo *types.Info, fileDiags map[string][]FileDiagnostic) map[string]*Syntax {
	files := make(map[string]*Syntax, len(srcPkg.Syntax))
	for _, astFile := range srcPkg.Syntax {
		absPath := w.fset.File(astFile.FileStart).Name()
		fileSyntax := NewSyntax(absPath, astFile, w.fset, src[absPath], typesInfo, fileDiags[absPath])
		files[fileSyntax.Name] = fileSyntax
	}
	return files
}

// dedupeVariants keys srcPkgs by import path, dropping the test binary
// and resolving the one collision go/packages produces: Standard and
// InternalTest share a PkgPath, and InternalTest wins, since it also
// covers the package's test files. ExternalTest carries its own
// "<path>_test" PkgPath and never collides — buildCompiledGroups
// rejoins it with its Standard/InternalTest sibling by directory.
func dedupeVariants(srcPkgs []*packages.Package) map[string]*packages.Package {
	valid := make(map[string]*packages.Package, len(srcPkgs))
	for _, srcPkg := range srcPkgs {
		variant := classifyPkgVariant(srcPkg)
		if variant == TestBinary {
			continue
		}
		if _, ok := valid[srcPkg.PkgPath]; ok && variant != InternalTest {
			continue
		}
		valid[srcPkg.PkgPath] = srcPkg
	}
	return valid
}

// buildCompiledGroups converts every deduped *packages.Package into its
// PackageVariant, grouping by directory so a directory's Prod and XTest
// are always available together for installInternalPackages.
func (w *Workspace) buildCompiledGroups(validPkgs map[string]*packages.Package, src map[string][]byte) map[string]*compiledGroup {
	byDir := make(map[string][]*packages.Package)
	for _, srcPkg := range validPkgs {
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
			if classifyPkgVariant(srcPkg) == ExternalTest {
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

// InstallExternal loads patterns as read-only dependencies, replacing
// every ExternalPackage the load covers. Errors when the load produced
// no installable package at all, since go/packages reports an
// unresolvable import path as an ordinary package rather than as a
// failure.
func (w *Workspace) InstallExternal(ctx context.Context, patterns ...string) error {
	res, err := loader.Load(loader.Config{
		Context: ctx,
		RootDir: w.rootDir,
		Fset:    w.fset,
		Overlay: w.vfs.DirtyFilesOverlay(w.internalPkgs),
	}, true, patterns...)
	if err != nil {
		return err
	}
	builtPkgs := w.buildExternalPackages(res.LoadedPkgs, res.Src)
	if len(builtPkgs) == 0 {
		return fmt.Errorf("fail to build a valid external package: %q", strings.Join(patterns, ", "))
	}
	w.installExternalPackages(builtPkgs)
	return nil
}

// installExternalPackages stores every built ExternalPackage under its
// own import path, replacing whatever existed there.
func (w *Workspace) installExternalPackages(external map[string]*ExternalPackage) {
	for importPath, ep := range external {
		w.externalPkgs[importPath] = ep
	}
}

// buildExternalPackages converts every Standard variant into its
// ExternalPackage, keyed by import path. A dependency's own test
// variants are never installed, so they're dropped here, as is a
// pattern that resolved to no Go source at all, which go/packages
// reports as an ordinary package carrying only an error.
// Type information is deliberately not retained.
func (w *Workspace) buildExternalPackages(srcPkgs []*packages.Package, src map[string][]byte) map[string]*ExternalPackage {
	external := make(map[string]*ExternalPackage)
	for _, srcPkg := range srcPkgs {
		if classifyPkgVariant(srcPkg) != Standard {
			continue
		}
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
