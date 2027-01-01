package newworkspace

import (
	"path/filepath"
)

// OverlayFS tracks which absolute paths currently differ from disk, and
// the target each one is addressed by. Plumbing for loading (feeding
// go/packages an in-memory override) and flushing (knowing what to write
// back).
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

// DirtyFilesOverlay gives the content in memory of each dirty file, by
// absolute path. The loader reads it and not the disk. It skips a dirty path
// that has no file in internalPkgs.
func (vfs *OverlayFS) DirtyFilesOverlay(internalPkgs map[string]*Package) map[string][]byte {
	overlay := make(map[string][]byte, len(vfs.dirty))
	for absPath, target := range vfs.dirty {
		pkg, ok := internalPkgs[target.ImportPath]
		if !ok {
			continue
		}
		file, err := pkg.FileAt(target.FileName)
		if err != nil || file.AbsPath != absPath {
			continue
		}
		overlay[absPath] = file.Source
	}
	return overlay
}

// DirtyPaths returns every absPath currently marked dirty.
func (vfs *OverlayFS) DirtyPaths() []string {
	absPaths := make([]string, 0, len(vfs.dirty))
	for p := range vfs.dirty {
		absPaths = append(absPaths, p)
	}
	return absPaths
}

// IsDirty reports whether absPath currently has in-memory content that
// differs from disk.
func (vfs *OverlayFS) IsDirty(absPath string) bool {
	_, ok := vfs.dirty[filepath.Clean(absPath)]
	return ok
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
