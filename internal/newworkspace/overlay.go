package newworkspace

import (
	"path/filepath"
)

// OverlayFS has the absolute path and the target of each dirty file and of
// each deleted file. It tells a load which content in memory wins over the
// disk, and a flush what to write or delete.
type OverlayFS struct {
	dirty      map[string]Target
	tombstoned map[string]Target
}

// ClearDirty un-marks absPath after its content has been flushed to disk.
func (vfs *OverlayFS) ClearDirty(absPath string) {
	delete(vfs.dirty, filepath.Clean(absPath))
}

// DeleteFile tombstones absPath, marking it removed rather than dirty.
func (vfs *OverlayFS) DeleteFile(absPath string, target Target) {
	cPath := filepath.Clean(absPath)
	delete(vfs.dirty, cPath)
	vfs.tombstoned[cPath] = target
}

// DirtyPaths returns every absPath currently marked dirty.
func (vfs *OverlayFS) DirtyPaths() []string {
	absPaths := make([]string, 0, len(vfs.dirty))
	for p := range vfs.dirty {
		absPaths = append(absPaths, p)
	}
	return absPaths
}

// MarkDirty records absPath as having in-memory content that differs from
// disk.
func (vfs *OverlayFS) MarkDirty(absPath string, target Target) {
	cPath := filepath.Clean(absPath)
	vfs.dirty[cPath] = target
	delete(vfs.tombstoned, cPath)
}

// MarkedTargets returns the target of every marked path, dirty and
// tombstoned alike. Deduplicated, unrendered and unordered.
func (vfs *OverlayFS) MarkedTargets() []Target {
	seen := make(map[Target]bool, len(vfs.dirty)+len(vfs.tombstoned))
	targets := make([]Target, 0, len(vfs.dirty)+len(vfs.tombstoned))

	collect := func(m map[string]Target) {
		for _, target := range m {
			if seen[target] {
				continue
			}
			seen[target] = true
			targets = append(targets, target)
		}
	}
	collect(vfs.dirty)
	collect(vfs.tombstoned)

	return targets
}

func NewOverlayFS() *OverlayFS {
	return &OverlayFS{
		dirty:      make(map[string]Target),
		tombstoned: make(map[string]Target),
	}
}
