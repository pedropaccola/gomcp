package newworkspace

import (
	"path/filepath"
)

// OverlayFS tracks which absolute paths currently differ from disk.
// Plumbing for loading (feeding go/packages an in-memory override)
// and flushing (knowing what to write back).
type OverlayFS struct {
	dirty      map[string]bool
	tombstoned map[string]bool
}

// DeleteFile tombstones absPath, marking it removed rather than dirty.
func (vfs *OverlayFS) DeleteFile(absPath string) {
	cPath := filepath.Clean(absPath)
	delete(vfs.dirty, cPath)
	vfs.tombstoned[cPath] = true
}

// MarkDirty records absPath as having in-memory content that differs from
// disk.
func (vfs *OverlayFS) MarkDirty(absPath string) {
	cPath := filepath.Clean(absPath)
	vfs.dirty[cPath] = true
	delete(vfs.tombstoned, cPath)
}

// IsDirty reports whether absPath currently has in-memory content that
// differs from disk.
func (vfs *OverlayFS) IsDirty(absPath string) bool {
	return vfs.dirty[filepath.Clean(absPath)]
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

// DirtyFilesOverlay maps every dirty absolute path to its current
// in-memory content, for go/packages to load in place of disk. A dirty
// path with no matching file is silently skipped.
func (vfs *OverlayFS) DirtyFilesOverlay(internalPkgs map[string]*InternalPackage) map[string][]byte {
	overlay := make(map[string][]byte, len(vfs.dirty))
	for absPath := range vfs.dirty {
		fileName := filepath.Base(absPath)
		for _, ip := range internalPkgs {
			file, err := ip.FileAt(fileName)
			if err != nil || file.Syntax.AbsPath != absPath {
				continue
			}
			overlay[absPath] = file.Syntax.Source
			break
		}
	}
	return overlay
}

func NewOverlayFS() *OverlayFS {
	return &OverlayFS{
		dirty:      make(map[string]bool),
		tombstoned: make(map[string]bool),
	}
}
