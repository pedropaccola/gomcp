package newworkspace

import (
	"path/filepath"
)

type DependencyGraph struct {
	importedBy      map[string]map[string]bool // target dir -> consumer dirs
	consumerImports map[string]map[string]bool // consumer dir -> its current target dirs
	importPathToDir map[string]string          // import path -> providing dir (always a ProdPackage)
}

// RegisterPackageDir records dirPath as the provider of importPath.
// Callers must only invoke this for a directory's ProdPackage —
// XTestPackage and AdhocPackage are never importable by anything else,
// so registering either as a target would store an identity nothing
// could ever actually resolve an import statement to.
func (dg *DependencyGraph) RegisterPackageDir(dirPath, importPath string) {
	dg.importPathToDir[importPath] = filepath.Clean(dirPath)
}

func (dg *DependencyGraph) AfferentDirs(dirPath string) []string {
	consumers := dg.importedBy[filepath.Clean(dirPath)]
	res := make([]string, 0, len(consumers))
	for consumerDir := range consumers {
		res = append(res, consumerDir)
	}
	return res
}

func (dg *DependencyGraph) RegisterImports(consumerDir string, importPaths []string) {
	newTargets := make(map[string]bool, len(importPaths))
	for _, p := range importPaths {
		targetDir, ok := dg.importPathToDir[p]
		if !ok {
			continue // untracked import (stdlib/external dep): not an edge we track
		}
		newTargets[targetDir] = true
	}

	old := dg.consumerImports[consumerDir]
	for targetDir := range old {
		if !newTargets[targetDir] {
			delete(dg.importedBy[targetDir], consumerDir)
			if len(dg.importedBy[targetDir]) == 0 {
				delete(dg.importedBy, targetDir)
			}
		}
	}
	for targetDir := range newTargets {
		if dg.importedBy[targetDir] == nil {
			dg.importedBy[targetDir] = make(map[string]bool)
		}
		dg.importedBy[targetDir][consumerDir] = true
	}
	dg.consumerImports[consumerDir] = newTargets
}

func NewDependencyGraph() *DependencyGraph {
	return &DependencyGraph{
		importedBy:      make(map[string]map[string]bool),
		consumerImports: make(map[string]map[string]bool),
		importPathToDir: make(map[string]string),
	}
}
