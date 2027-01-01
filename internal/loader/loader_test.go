package loader

import (
	"context"
	"fmt"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/txtar"
)

// TestLoadExternalGivesTheFilesOfTheBuild loads a package with each kind
// of file. The result has its original files: the cgo file, not what cgo
// makes of it, and the file with a syntax error. It has neither the test
// file nor the file that the build excludes.
func TestLoadExternalGivesTheFilesOfTheBuild(t *testing.T) {
	t.Setenv("CGO_ENABLED", "1")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module externaltest\n\ngo 1.23\n")
	contents := map[string]string{
		"plain.go":      "package pkg\n\nconst Plain = 1\n",
		"cgo.go":        "package pkg\n\nimport \"C\"\n\nconst Cgo = 2\n",
		"broken.go":     "package pkg\n\nconst Broken = 3\n\nfunc {\n",
		"plain_test.go": "package pkg\n\nconst InTest = 4\n",
		"excluded.go":   "//go:build ignore\n\npackage pkg\n\nconst Excluded = 5\n",
	}
	for name, content := range contents {
		writeFile(t, filepath.Join(dir, "pkg", name), content)
	}

	cfg := Config{Context: context.Background(), RootDir: dir, Fset: token.NewFileSet()}
	result, err := LoadExternal(cfg, "externaltest/pkg")
	if err != nil {
		t.Fatalf("LoadExternal: %v", err)
	}
	if len(result.LoadedPkgs) != 1 {
		t.Fatalf("LoadedPkgs = %v, want one package", result.LoadedPkgs)
	}
	var got []string
	for _, absPath := range result.LoadedPkgs[0].GoFiles {
		name := filepath.Base(absPath)
		got = append(got, name)
		file := result.Files[absPath]
		if file == nil || len(file.Syntax.Decls) == 0 {
			t.Fatalf("%s has no syntax", name)
		}
		if src := string(file.Source); src != contents[name] {
			t.Errorf("source of %s = %q, want %q", name, src, contents[name])
		}
	}
	slices.Sort(got)
	if want := []string{"broken.go", "cgo.go", "plain.go"}; !slices.Equal(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

// TestLoadFiles checks which files a load gives. The overlay is an archive
// too. When the load gives a file of the overlay, the source of that file is
// the content in the overlay.
func TestLoadFiles(t *testing.T) {
	const goMod = "-- go.mod --\nmodule m\n\ngo 1.24\n"
	for _, test := range []struct {
		name, archive, overlay string
		root                   string // below the folder of the archive
		want                   []string
	}{
		{
			name: "files that the build excludes",
			archive: goMod + `
-- a/normal.go --
package a
-- a/other_system.go --
//go:build !linux && linux

package a
-- a/generator.go --
//go:build ignore

package main
-- only/excluded.go --
//go:build ignore

package only
-- testdata/t.go --
package testdata
`,
			want: []string{
				"adhoc a/generator.go: m/a in m",
				"adhoc a/other_system.go: m/a in m",
				"adhoc only/excluded.go: m/only in m",
				"adhoc testdata/t.go: m/testdata in m",
				"checked a/normal.go: m/a in m",
			},
		},
		{
			name: "names that the go command ignores",
			archive: goMod + `
-- a/a.go --
package a
-- a/.hidden.go --
package a
-- a/_underscore.go --
package a
-- .hidden/a.go --
package hidden
-- _underscore/a.go --
package underscore
-- vendor/v/v.go --
package v
-- a/vendor/v/v.go --
package v
`,
			overlay: `
-- a/_new.go --
package a
-- .hidden/new.go --
package hidden
-- a/vendor/v/new.go --
package v
-- ../outside.go --
package outside
`,
			want: []string{"checked a/a.go: m/a in m"},
		},
		{
			name: "the overlay wins over the disk",
			archive: goMod + `
-- a/changed.go --
package a
-- a/excluded.go --
//go:build ignore

package a

const OnDisk = 1
-- a/turned_off.go --
package a
-- a/turned_on.go --
//go:build ignore

package a
`,
			overlay: `
-- a/changed.go --
package a

const InOverlay = 1
-- a/excluded.go --
//go:build ignore

package a

const InOverlay = 2
-- a/turned_off.go --
//go:build ignore

package a
-- a/turned_on.go --
package a
-- a/new.go --
package a
-- b/new.go --
package b
-- c/new_excluded.go --
//go:build ignore

package c
`,
			want: []string{
				"adhoc a/excluded.go: m/a in m",
				"adhoc a/turned_off.go: m/a in m",
				"adhoc c/new_excluded.go: m/c in m",
				"checked a/changed.go: m/a in m",
				"checked a/new.go: m/a in m",
				"checked a/turned_on.go: m/a in m",
				"checked b/new.go: m/b in m",
			},
		},
		{
			name: "a nested module, and a go.mod file with no module path",
			archive: goMod + `
-- a.go --
package m
-- nested/go.mod --
module example.com/nested

go 1.24
-- nested/n.go --
package nested
-- nested/b/b.go --
package b
-- empty/go.mod --
-- empty/c/c.go --
package c
`,
			want: []string{
				"adhoc empty/c/c.go: m/empty/c in m",
				"adhoc nested/b/b.go: example.com/nested/b in example.com/nested",
				"adhoc nested/n.go: example.com/nested in example.com/nested",
				"checked a.go: m in m",
			},
		},
		{
			name: "a root below the module root",
			archive: goMod + `
-- outside/outside.go --
package outside
-- sub/a/a.go --
package a
-- sub/b/excluded.go --
//go:build ignore

package b
`,
			root: "sub",
			want: []string{
				"adhoc b/excluded.go: m/sub/b in m",
				"checked a/a.go: m/sub/a in m",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := filepath.Join(writeArchive(t, test.archive), test.root)
			overlay := map[string][]byte{}
			for _, file := range txtar.Parse([]byte(test.overlay)).Files {
				overlay[filepath.Join(root, file.Name)] = file.Data
			}
			result := loadFolder(t, root, overlay)
			if got := fileLines(t, result, root); !slices.Equal(got, test.want) {
				t.Errorf("files:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(test.want, "\n"))
			}
			for absPath, content := range overlay {
				if file := result.Files[absPath]; file != nil && string(file.Source) != string(content) {
					t.Errorf("source of %s = %q, want the overlay content %q", absPath, file.Source, content)
				}
			}
		})
	}
}

func TestLoadFollowsRootThatIsSymbolicLink(t *testing.T) {
	dir := writeArchive(t, "-- m/go.mod --\nmodule m\n\ngo 1.24\n-- m/a/a.go --\npackage a\n-- m/b/b.go --\n//go:build ignore\n\npackage b\n")
	root := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "m"), root); err != nil {
		t.Fatal(err)
	}
	want := []string{"adhoc b/b.go: m/b in m", "checked a/a.go: m/a in m"}
	if got := fileLines(t, loadFolder(t, root, nil), root); !slices.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
}

func TestLoadSkipsFileThatItCannotRead(t *testing.T) {
	root := writeArchive(t, "-- go.mod --\nmodule m\n\ngo 1.24\n-- a/a.go --\npackage a\n")
	if err := os.Symlink(filepath.Join(root, "nothing"), filepath.Join(root, "a", "link.go")); err != nil {
		t.Fatal(err)
	}
	want := []string{"checked a/a.go: m/a in m"}
	if got := fileLines(t, loadFolder(t, root, nil), root); !slices.Equal(got, want) {
		t.Errorf("files = %q, want %q", got, want)
	}
}

func TestParseWorkspaceStopsWhenContextIsCancelled(t *testing.T) {
	root := writeArchive(t, "-- a.go --\npackage a\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if files := parseWorkspace(Config{Context: ctx, RootDir: root, Fset: token.NewFileSet()}); len(files) != 0 {
		t.Errorf("parseWorkspace gives %d files, want none", len(files))
	}
}

// fileLines gives one sorted line for each file of a load: its path below root,
// and the import path and the module path of its folder. The line of an adhoc
// file starts with "adhoc".
func fileLines(tb testing.TB, result Result, root string) []string {
	tb.Helper()
	var lines []string
	add := func(kind, absPath, importPath, modulePath string) {
		relPath, err := filepath.Rel(root, absPath)
		if err != nil {
			tb.Fatal(err)
		}
		if result.Files[absPath] == nil {
			tb.Errorf("Files does not have %s", relPath)
		}
		lines = append(lines, fmt.Sprintf("%s %s: %s in %s", kind, filepath.ToSlash(relPath), importPath, modulePath))
	}
	for _, pkg := range result.LoadedPkgs {
		for _, absPath := range pkg.GoFiles {
			add("checked", absPath, pkg.PkgPath, pkg.Module.Path)
		}
	}
	for _, folder := range result.AdhocFolders {
		for _, absPath := range folder.FilePaths {
			add("adhoc", absPath, folder.ImportPath, folder.ModulePath)
		}
	}
	slices.Sort(lines)
	return lines
}

// loadFolder loads the workspace with the root folder root.
func loadFolder(tb testing.TB, root string, overlay map[string][]byte) Result {
	tb.Helper()
	result, err := Load(Config{Context: context.Background(), RootDir: root, Fset: token.NewFileSet(), Overlay: overlay})
	if err != nil {
		tb.Fatalf("Load: %v", err)
	}
	return result
}

// writeArchive writes the files of a txtar archive to a new folder, and gives
// the folder.
func writeArchive(tb testing.TB, archive string) string {
	tb.Helper()
	dir := tb.TempDir()
	for _, file := range txtar.Parse([]byte(archive)).Files {
		writeFile(tb, filepath.Join(dir, file.Name), string(file.Data))
	}
	return dir
}

func writeFile(tb testing.TB, path, content string) {
	tb.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		tb.Fatal(err)
	}
}
