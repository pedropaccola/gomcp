package loader

import (
	"context"
	"fmt"
	"go/types"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/tools/go/packages"
)

// Recheck gives the snapshot of the workspace after changes. The map changes has
// the new content of each changed or new Go file by absolute path, and nil for
// a deleted file. The caller must not change the content later.
//
// Recheck lists the packages again, but it parses only the changed files and
// the files that are new on disk. It does not read a file that s has from the
// disk again, so a file that is deleted on disk stays until the next Load. It
// can also miss new content on disk of a dependency. It type-checks only the
// packages that findAffected gives. Each other package keeps its types and its
// files. The diagnostics are the same as after a check of all the packages.
//
// s does not change, also when Recheck fails, and other goroutines can read its
// Packages during the call. The snapshots of one Load share the types of the
// dependencies, so a second Recheck of them waits.
func (s *Snapshot) Recheck(ctx context.Context, changes map[string][]byte) (*Snapshot, error) {
	s.recheckMu.Lock()
	defer s.recheckMu.Unlock()
	next := &Snapshot{
		rootDir:               s.rootDir,
		fileSet:               s.fileSet,
		overlay:               map[string][]byte{},
		workspaceByImportPath: map[string]*workspacePackage{},
		dependencies:          map[string]*dependency{},
		exportDataTypes:       map[string]*types.Package{},
		recheckMu:             s.recheckMu,
	}
	maps.Copy(next.overlay, s.overlay)
	for absPath, file := range s.files {
		next.overlay[absPath] = file.Source // go list must not see newer content on disk
	}
	maps.Copy(next.overlay, changes)
	unchanged := maps.Clone(s.files)
	maps.DeleteFunc(unchanged, func(absPath string, _ *File) bool {
		_, isChanged := changes[absPath]
		return isChanged
	})

	goFiles, moduleDirs := next.findFiles(ctx)
	var parsing sync.WaitGroup
	parsing.Go(func() { next.files = next.parseFiles(ctx, goFiles, unchanged) }) // while go list runs
	runs, err := next.listPackages(ctx, moduleDirs)
	parsing.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("load failed: %w", err)
	}
	next.goListRuns = runs
	if err := next.checkPackages(ctx, s); err != nil {
		return nil, err
	}
	next.Packages = packagesByImportPath(next.files, next.workspaceByFolder)
	reportFailedRuns(next.Packages, runs)
	return next, nil
}

// dropOldCheckResults replaces each file by a copy without types and with only
// the syntax errors, because the snapshot before keeps the old value. It keeps
// only the files of a workspace package that is not in affected.
func (s *Snapshot) dropOldCheckResults(affected map[string]bool) {
	for absPath, file := range s.files {
		dirPath := filepath.Dir(absPath)
		keepsTypes := s.workspaceByFolder[dirPath] != nil && !affected[dirPath]
		if keepsTypes {
			continue
		}
		unchecked := *file
		unchecked.TypesInfo = nil
		unchecked.Diagnostics = slices.DeleteFunc(slices.Clone(file.Diagnostics), func(d Diagnostic) bool { return d.Kind != DiagParse })
		s.files[absPath] = &unchecked
	}
}

// findAffected gives the packages that s must type-check or read again. The key
// is the folder for a package of the workspace, and the import path for a
// dependency. These are:
//   - each package that is not the same in previous: it has another file or
//     fingerprint, or it is another version of a dependency;
//   - each package that imports an affected one, directly or not, also in a
//     _test.go file;
//   - each package that an affected one imports, directly or not, when its Test
//     files add a method to a type of its normal files. Its types have this
//     method from the first check, but a check of all the packages adds it only
//     after the normal files.
func (s *Snapshot) findAffected(previous *Snapshot) map[string]bool {
	imports, importers := s.readImportsAndSetFingerprints()
	affected, isVisited := map[string]bool{}, map[string]bool{}
	var markAffected, markImportsWithTestMethods func(key string)
	markAffected = func(key string) {
		if affected[key] {
			return
		}
		affected[key] = true
		for _, importer := range importers[key] {
			markAffected(importer)
		}
		markImportsWithTestMethods(key)
	}
	markImportsWithTestMethods = func(key string) {
		for _, imported := range imports[key] {
			if isVisited[imported] {
				continue
			}
			isVisited[imported] = true
			if p := s.workspaceByFolder[imported]; p != nil && s.mayHaveTestMethodOnNormalType(p) {
				markAffected(imported)
			}
			markImportsWithTestMethods(imported)
		}
	}
	for _, key := range s.findChanged(previous) {
		markAffected(key)
	}
	return affected
}

// findChanged gives the packageKey of each package that is not the same in
// previous: it has another file or fingerprint.
func (s *Snapshot) findChanged(previous *Snapshot) []string {
	var changed []string
	for dirPath, p := range s.workspaceByFolder {
		old := previous.workspaceByFolder[dirPath]
		if old == nil || old.fingerprint != p.fingerprint || s.hasChangedFile(p, previous) {
			changed = append(changed, dirPath)
		}
	}
	for importPath, dep := range s.dependencies {
		if old := previous.dependencies[importPath]; old == nil || old.fingerprint != dep.fingerprint {
			changed = append(changed, importPath)
		}
	}
	return changed
}

// hasChangedFile reports whether a file of p, or of its XTest package, is not
// the same in previous.
func (s *Snapshot) hasChangedFile(p *workspacePackage, previous *Snapshot) bool {
	for _, pkg := range p.withXTest() {
		for _, absPath := range pkg.listed.GoFiles {
			if s.files[absPath] != previous.files[absPath] {
				return true
			}
		}
	}
	return false
}

// keepUnaffected copies the result of previous for each package that is not in
// affected.
func (s *Snapshot) keepUnaffected(previous *Snapshot, affected map[string]bool) {
	for dirPath, p := range s.workspaceByFolder {
		if affected[dirPath] {
			continue
		}
		old := previous.workspaceByFolder[dirPath]
		p.types, p.typesForImporters, p.listErrors = old.types, old.typesForImporters, old.listErrors
	}
	for importPath, dep := range s.dependencies {
		if affected[importPath] {
			continue
		}
		dep.export = previous.dependencies[importPath].export
		if oldTypes := previous.exportDataTypes[importPath]; oldTypes != nil {
			s.exportDataTypes[importPath] = oldTypes
		}
	}
}

// mayHaveTestMethodOnNormalType reports whether a Test file of p declares a
// method on a type of the normal files, or on an alias. See
// maybeGenericTypeWithTestMethod for the aliases.
func (s *Snapshot) mayHaveTestMethodOnNormalType(p *workspacePackage) bool {
	normal, tests := s.normalAndTestOrXTestFiles(p)
	typeNames := map[string]bool{}
	for _, spec := range typeSpecs(normal) {
		typeNames[spec.Name.Name] = true
	}
	for _, spec := range typeSpecs(tests) {
		if isAlias(spec) {
			typeNames[spec.Name.Name] = true
		}
	}
	return firstTypeWithMethod(typeNames, tests) != ""
}

// packageKey gives the folder of a package of the workspace, and the import
// path of a dependency.
func (s *Snapshot) packageKey(listed *packages.Package) string {
	if p := s.workspacePackageOf(listed); p != nil {
		return p.listed.Dir
	}
	return listed.PkgPath
}

// readImportsAndSetFingerprints gives the imports and the importers of each
// package, by packageKey. It also sets the fingerprint of each package.
func (s *Snapshot) readImportsAndSetFingerprints() (imports, importers map[string][]string) {
	imports, importers = map[string][]string{}, map[string][]string{}
	addImport := func(importer, imported string) {
		imports[importer] = append(imports[importer], imported)
		importers[imported] = append(importers[imported], importer)
	}
	for dirPath, p := range s.workspaceByFolder {
		var fingerprint strings.Builder
		fmt.Fprintln(&fingerprint, p.listErrors)
		for _, pkg := range p.withXTest() {
			fmt.Fprintln(&fingerprint, pkg.listed.PkgPath, pkg.goVersion(), pkg.listed.GoFiles, pkg.listed.OtherFiles)
			for _, absPath := range pkg.listed.GoFiles {
				for _, spec := range s.files[absPath].Syntax.Imports {
					importPath, _ := strconv.Unquote(spec.Path.Value)
					if imported := s.resolveImport(pkg.listed, importPath); imported != nil {
						key := s.packageKey(imported)
						addImport(dirPath, key)
						fmt.Fprintln(&fingerprint, importPath, key, imported.Errors)
					}
				}
			}
		}
		p.fingerprint = fingerprint.String()
	}
	for importPath, dep := range s.dependencies {
		var importedKeys []string
		for _, imported := range dep.listed.Imports {
			key := s.packageKey(imported)
			addImport(importPath, key)
			importedKeys = append(importedKeys, key)
		}
		slices.Sort(importedKeys)
		dep.fingerprint = fmt.Sprintln(dep.listed.Dir, importedKeys)
	}
	return imports, importers
}
