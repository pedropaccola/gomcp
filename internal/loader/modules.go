package loader

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
	"golang.org/x/tools/go/packages"
)

// goListRun is one run of go list, and its result.
type goListRun struct {
	dir      string // the folder where go list runs
	goWork   string // the value of GOWORK: a go.work file or "off"
	patterns []string

	packages []*packages.Package
	err      error
}

// listPackages lists the packages of the connected modules. One wrong go.mod
// file stops go list for all the modules of a go.work file. Then listPackages
// also lists each of these modules without the go.work file. The result has the
// failed runs too. listPackages fails when each run fails, or when it cannot
// read or parse the go.work file.
func (s *Snapshot) listPackages(ctx context.Context, moduleDirs []string) ([]*goListRun, error) {
	// A mode that needs compiled files makes the go command compile the
	// packages. Without NeedEmbedFiles, go list does not report a go:embed
	// pattern that matches no file.
	const mode = packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedDeps | packages.NeedModule | packages.NeedForTest | packages.NeedEmbedFiles
	runs, err := connectedModuleRuns(s.rootDir, moduleDirs)
	if err != nil {
		return nil, err
	}
	s.runGoList(ctx, mode, runs)
	first := runs[0]
	usesGoWork := first.goWork != "off"
	if usesGoWork && first.err != nil {
		var runsWithoutGoWork []*goListRun
		for _, pattern := range first.patterns {
			runsWithoutGoWork = append(runsWithoutGoWork, newModuleRun(filepath.Dir(pattern)))
		}
		s.runGoList(ctx, mode, runsWithoutGoWork)
		runs = append(runs, runsWithoutGoWork...)
	}
	allFailed := !slices.ContainsFunc(runs, func(run *goListRun) bool { return run.err == nil })
	if allFailed {
		return nil, first.err
	}
	return runs, nil
}

// runGoList starts all of runs at the same time, and waits for them. An overlay
// of go list cannot delete a file, so go list gets a file that no build selects
// in its place.
func (s *Snapshot) runGoList(ctx context.Context, mode packages.LoadMode, runs []*goListRun) {
	overlay := maps.Clone(s.overlay)
	for absPath, content := range overlay {
		isDeleted := content == nil
		if isDeleted {
			overlay[absPath] = []byte("//go:build ignore\n\npackage deleted\n")
		}
	}
	withTests := mode&packages.NeedForTest != 0
	var running sync.WaitGroup
	for _, run := range runs {
		running.Go(func() {
			run.packages, run.err = packages.Load(&packages.Config{
				Mode:    mode,
				Context: ctx,
				Dir:     run.dir,
				Env:     append(os.Environ(), "GOWORK="+run.goWork),
				Tests:   withTests,
				Overlay: overlay,
			}, run.patterns...)
			if hasOnlyFailurePackage(run.packages) {
				run.err = run.packages[0].Errors[0]
			}
		})
	}
	running.Wait()
}

// connectedModuleRuns gives the runs of go list for the connected modules.
// These are the module of rootDir and the modules of the active go.work file. A
// local replace directive also connects two modules, in either direction. The
// go.mod file of the module of rootDir can be above rootDir.
// connectedModuleRuns leaves out each other module that is not in moduleDirs,
// which are the folders below rootDir with a go.mod file.
//
// One run lists the modules of the go.work file, and it is the first. Each
// other module has its own run. When no module is connected, the result is one
// run in rootDir.
func connectedModuleRuns(rootDir string, moduleDirs []string) ([]*goListRun, error) {
	rootModuleDir := "" // none
	if goMod := findUp(rootDir, "go.mod"); goMod != "" {
		rootModuleDir = filepath.Dir(goMod)
		moduleDirs = append(slices.Clone(moduleDirs), rootModuleDir)
	}
	startDirs := []string{rootModuleDir}
	goWorkPath, goWorkFile, err := readGoWork(rootDir)
	if err != nil {
		return nil, err
	}
	var usedDirs []string
	if goWorkFile != nil {
		goWorkDir := filepath.Dir(goWorkPath)
		for _, use := range goWorkFile.Use {
			usedDirs = append(usedDirs, joinPath(goWorkDir, use.Path))
		}
		startDirs = slices.Concat(startDirs, usedDirs, localReplacementDirs(goWorkDir, goWorkFile.Replace))
	}
	connected := connectedModules(moduleDirs, startDirs)

	// The module of rootDir can start above rootDir. Only its packages below
	// rootDir are in the workspace.
	listDir := func(moduleDir string) string {
		if moduleDir == rootModuleDir {
			return rootDir
		}
		return moduleDir
	}
	var goWorkPatterns []string
	for _, dir := range usedDirs {
		if connected[dir] {
			goWorkPatterns = append(goWorkPatterns, filepath.Join(listDir(dir), "..."))
		}
	}
	var runs []*goListRun
	if len(goWorkPatterns) > 0 {
		runs = append(runs, &goListRun{dir: rootDir, goWork: goWorkPath, patterns: goWorkPatterns})
	}
	for _, dir := range slices.Sorted(maps.Keys(connected)) {
		isInGoWork := slices.Contains(usedDirs, dir)
		if !isInGoWork {
			runs = append(runs, newModuleRun(listDir(dir)))
		}
	}
	hasConnectedModule := len(connected) > 0
	if !hasConnectedModule {
		runs = append(runs, &goListRun{dir: rootDir, goWork: cmp.Or(goWorkPath, "off"), patterns: []string{filepath.Join(rootDir, "...")}})
	}
	return runs, nil
}

// connectedModules gives each folder of moduleDirs that startDirs has, or that
// local replace directives connect with one of them, in either direction.
func connectedModules(moduleDirs, startDirs []string) map[string]bool {
	connections := map[string][]string{} // by module folder, in both directions
	for _, dir := range moduleDirs {
		goModPath := filepath.Join(dir, "go.mod")
		content, _ := os.ReadFile(goModPath)
		file, err := modfile.Parse(goModPath, content, nil)
		if err != nil {
			continue // go list reports the error
		}
		for _, replacementDir := range localReplacementDirs(dir, file.Replace) {
			connections[dir] = append(connections[dir], replacementDir)
			connections[replacementDir] = append(connections[replacementDir], dir)
		}
	}
	connected := map[string]bool{}
	var connect func(dir string)
	connect = func(dir string) {
		isWorkspaceModule := slices.Contains(moduleDirs, dir)
		if connected[dir] || !isWorkspaceModule {
			return
		}
		connected[dir] = true
		for _, other := range connections[dir] {
			connect(other)
		}
	}
	for _, dir := range startDirs {
		connect(dir)
	}
	return connected
}

// findGoWork gives the path of the go.work file that is active in dir, or "".
// It does not see a value of GOWORK from "go env -w".
func findGoWork(dir string) string {
	switch goWork := os.Getenv("GOWORK"); goWork {
	case "":
		return findUp(dir, "go.work")
	case "off":
		return ""
	default:
		return goWork
	}
}

// findUp gives the path of the nearest file with this name at or above dir, or
// "".
func findUp(dir, name string) string {
	for ; ; dir = filepath.Dir(dir) {
		absPath := filepath.Join(dir, name)
		if info, err := os.Stat(absPath); err == nil && !info.IsDir() {
			return absPath
		}
		isFileSystemRoot := dir == filepath.Dir(dir)
		if isFileSystemRoot {
			return ""
		}
	}
}

// hasHigherVersion reports whether the module of a has a higher version than
// the module of b.
func hasHigherVersion(a, b *packages.Package) bool {
	version := func(pkg *packages.Package) string {
		if pkg.Module == nil {
			return "" // the standard library
		}
		return pkg.Module.Version
	}
	return semver.Compare(version(a), version(b)) > 0
}

// hasOnlyFailurePackage reports whether pkgs is one package that stands for a
// failure of go list. go/packages gives some failures as one package,
// "command-line-arguments".
func hasOnlyFailurePackage(pkgs []*packages.Package) bool {
	return len(pkgs) == 1 && pkgs[0].PkgPath == "command-line-arguments" && len(pkgs[0].Errors) > 0
}

// joinPath gives the absolute path of filePath, which a file in dir names.
func joinPath(dir, filePath string) string {
	if filepath.IsAbs(filePath) {
		return filepath.Clean(filePath)
	}
	return filepath.Join(dir, filePath)
}

// localReplacementDirs gives the folder of each local replace directive of
// replaces. The file of the directives is in dir.
func localReplacementDirs(dir string, replaces []*modfile.Replace) []string {
	var folders []string
	for _, replace := range replaces {
		isFolder := replace.New.Version == "" // only a folder has no version
		if isFolder {
			folders = append(folders, joinPath(dir, replace.New.Path))
		}
	}
	return folders
}

// newModuleRun gives the run that lists the packages of one module in dir and
// below it, without a go.work file.
func newModuleRun(dir string) *goListRun {
	return &goListRun{dir: dir, goWork: "off", patterns: []string{"./..."}}
}

// readGoWork gives the path and the syntax of the go.work file that is active
// in dir, or "" and nil when there is none.
func readGoWork(dir string) (string, *modfile.WorkFile, error) {
	goWorkPath := findGoWork(dir)
	if goWorkPath == "" {
		return "", nil, nil
	}
	content, err := os.ReadFile(goWorkPath)
	if err != nil {
		return "", nil, fmt.Errorf("cannot read the go.work file: %w. Tell the user.", err)
	}
	file, err := modfile.ParseWork(goWorkPath, content, nil)
	if err != nil {
		return "", nil, fmt.Errorf("cannot parse the go.work file: %w. Tell the user.", err)
	}
	return goWorkPath, file, nil
}
