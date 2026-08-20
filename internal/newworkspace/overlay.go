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

// DirtyFilesOverlay resolves every currently-dirty path to its
// Syntax's current source, searching internalPkgs for the file
// whose basename matches and whose own AbsPath confirms it's the
// one dirtied — two files can share a basename across different
// directories, but never within the same package.
// The type assertion to *InternalPackage is a deliberate guard:
// dirty-tracking must never walk an ExternalPackage. A dirty path
// with no matching file is silently skipped.
func (vfs *OverlayFS) DirtyFilesOverlay(internalPkgs map[string]Package) map[string][]byte {
	overlay := make(map[string][]byte, len(vfs.dirty))
	for absPath := range vfs.dirty {
		fileName := filepath.Base(absPath)
		for _, pkg := range internalPkgs {
			ip, ok := pkg.(*InternalPackage)
			if !ok {
				continue
			}
			file, ok := ip.FileAt(fileName)
			if !ok || file.Syntax.AbsPath != absPath {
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
