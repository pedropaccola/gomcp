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

// DeleteFile tombstones absPath, marking it removed rather than dirty.
func (vfs *OverlayFS) DeleteFile(absPath string, target Target) {
	cPath := filepath.Clean(absPath)
	delete(vfs.dirty, cPath)
	vfs.tombstoned[cPath] = target
}

// MarkDirty records absPath as having in-memory content that differs from
// disk.
func (vfs *OverlayFS) MarkDirty(absPath string, target Target) {
	cPath := filepath.Clean(absPath)
	vfs.dirty[cPath] = target
	delete(vfs.tombstoned, cPath)
}

// IsDirty reports whether absPath currently has in-memory content that
// differs from disk.
func (vfs *OverlayFS) IsDirty(absPath string) bool {
	_, ok := vfs.dirty[filepath.Clean(absPath)]
	return ok
}

// DirtyPaths returns every absPath currently marked dirty.
func (vfs *OverlayFS) DirtyPaths() []string {
	absPaths := make([]string, 0, len(vfs.dirty))
	for p := range vfs.dirty {
		absPaths = append(absPaths, p)
	}
	return absPaths
}

// ClearDirty un-marks absPath after its content has been flushed to disk.
func (vfs *OverlayFS) ClearDirty(absPath string) {
	delete(vfs.dirty, filepath.Clean(absPath))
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

// DirtyFilesOverlay maps every dirty absolute path to its current
// in-memory content, for go/packages to load in place of disk. A dirty
// path with no matching file is silently skipped.
func (vfs *OverlayFS) DirtyFilesOverlay(internalPkgs map[string]*InternalPackage) map[string][]byte {
	overlay := make(map[string][]byte, len(vfs.dirty))
	for absPath, target := range vfs.dirty {
		ip, ok := internalPkgs[target.ImportPath]
		if !ok {
			continue
		}
		file, err := ip.FileAt(target.FileName)
		if err != nil || file.Syntax.AbsPath != absPath {
			continue
		}
		overlay[absPath] = file.Source()
	}
	return overlay
}

func NewOverlayFS() *OverlayFS {
	return &OverlayFS{
		dirty:      make(map[string]Target),
		tombstoned: make(map[string]Target),
	}
}
