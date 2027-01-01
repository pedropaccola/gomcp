package loader

import (
	"context"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"testing"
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
	for _, astFile := range result.LoadedPkgs[0].Syntax {
		absPath := cfg.Fset.File(astFile.FileStart).Name()
		name := filepath.Base(absPath)
		got = append(got, name)
		if src := string(result.Src[absPath]); src != contents[name] {
			t.Errorf("Src of %s = %q, want %q", name, src, contents[name])
		}
	}
	slices.Sort(got)
	if want := []string{"broken.go", "cgo.go", "plain.go"}; !slices.Equal(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

func TestLoadIgnoredFilePrefersOverlay(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module overlaytest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(dir, "pkg", "normal.go"), "package pkg\n\nconst Normal = 1\n")
	absPath := filepath.Join(dir, "pkg", "windows_only.go")
	writeFile(t, absPath, "//go:build windows\n\npackage pkg\n\nconst WindowsOnly = 2\n")
	dirty := []byte("//go:build windows\n\npackage pkg\n\nconst WindowsOnly = 999\n")

	cfg := Config{Context: context.Background(), RootDir: dir, Fset: token.NewFileSet(), Overlay: map[string][]byte{absPath: dirty}}
	result, err := Load(cfg, "./...")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := string(result.AdhocSrc[absPath]); got != string(dirty) {
		t.Errorf("AdhocSrc[windows_only.go] = %q, want overlay content %q", got, dirty)
	}
}

// TestLoadNonRecursivePattern confirms a pattern without "/..." scopes
// discovery to that one directory, not its subdirectories.
func TestLoadNonRecursivePattern(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module norecursetest\n\ngo 1.23\n")
	nested := filepath.Join(dir, "pkg", "sub", "orphan.go")
	writeFile(t, nested, "//go:build ignore\n\npackage sub\n\nfunc Orphan() {}\n")

	cfg := Config{Context: context.Background(), RootDir: dir, Fset: token.NewFileSet()}
	result, err := Load(cfg, "./pkg")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, ok := result.AdhocMeta[nested]; ok {
		t.Error("pkg/sub/orphan.go resolved by a non-recursive \"./pkg\" pattern, want out of scope")
	}
}

// TestLoadOrphanAdhocDirectory covers the case go/packages can never
// report on its own: a directory with zero buildable Go source, so it
// never becomes a *packages.Package at all. Its only file must still be
// discovered and resolved, falling all the way to the last-resort
// upward walk to the enclosing go.mod.
func TestLoadOrphanAdhocDirectory(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module orphantest\n\ngo 1.23\n")
	absPath := filepath.Join(dir, "scratch", "scratch.go")
	writeFile(t, absPath, "//go:build ignore\n\npackage scratch\n\nfunc Scratch() {}\n")

	cfg := Config{Context: context.Background(), RootDir: dir, Fset: token.NewFileSet()}
	result, err := Load(cfg, "./...")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	meta, ok := result.AdhocMeta[absPath]
	if !ok {
		t.Fatal("scratch.go never resolved: directory has no buildable Go source, so go/packages never reports it")
	}
	if meta.ImportPath != "orphantest/scratch" || meta.Reason != ReasonModule {
		t.Errorf("meta = %+v, want ImportPath=orphantest/scratch Reason=module", meta)
	}
	if meta.ModulePath != "orphantest" {
		t.Errorf("meta.ModulePath = %q, want orphantest", meta.ModulePath)
	}
}

// TestLoadOverlayActivatesFileNoDoubleCount confirms the reverse: a file
// excluded on disk whose overlay content removes the exclusion must be
// treated as a real compiled file, not double-counted as adhoc too.
func TestLoadOverlayActivatesFileNoDoubleCount(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module overlaytoggletest2\n\ngo 1.23\n")
	writeFile(t, filepath.Join(dir, "pkg", "normal.go"), "package pkg\n\nconst Normal = 1\n")
	wasIgnoredPath := filepath.Join(dir, "pkg", "was_ignored.go")
	writeFile(t, wasIgnoredPath, "//go:build ignore\n\npackage pkg\n\nconst WasIgnored = 2\n")
	overlay := map[string][]byte{wasIgnoredPath: []byte("package pkg\n\nconst WasIgnored = 999\n")}

	cfg := Config{Context: context.Background(), RootDir: dir, Fset: token.NewFileSet(), Overlay: overlay}
	result, err := Load(cfg, "./...")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, ok := result.Src[wasIgnoredPath]; !ok {
		t.Error("was_ignored.go missing from Src: overlay removed its //go:build ignore, should now compile normally")
	}
	if _, ok := result.AdhocMeta[wasIgnoredPath]; ok {
		t.Error("was_ignored.go also resolved as adhoc: double-counted alongside its real compiled entry")
	}
}

// TestLoadOverlayExcludesFileAdhoc confirms adhoc discovery follows
// go/packages' own overlay-aware build-constraint evaluation, not disk
// content: a normal on-disk file whose overlay content adds
// "//go:build ignore" must drop out of the compiled set and resolve as
// adhoc instead, using the overlay's own content.
func TestLoadOverlayExcludesFileAdhoc(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module overlaytoggletest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(dir, "pkg", "normal.go"), "package pkg\n\nconst Normal = 1\n")
	maybePath := filepath.Join(dir, "pkg", "maybe.go")
	writeFile(t, maybePath, "package pkg\n\nconst Maybe = 2\n")
	overlay := map[string][]byte{maybePath: []byte("//go:build ignore\n\npackage pkg\n\nconst Maybe = 999\n")}

	cfg := Config{Context: context.Background(), RootDir: dir, Fset: token.NewFileSet(), Overlay: overlay}
	result, err := Load(cfg, "./...")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, ok := result.Src[maybePath]; ok {
		t.Error("maybe.go still in Src: overlay's //go:build ignore should have excluded it from the compiled set")
	}
	meta, ok := result.AdhocMeta[maybePath]
	if !ok {
		t.Fatal("maybe.go never resolved as adhoc")
	}
	if meta.ImportPath != "overlaytoggletest/pkg" || meta.Reason != ReasonSibling {
		t.Errorf("meta = %+v, want ImportPath=overlaytoggletest/pkg Reason=sibling", meta)
	}
	if got := string(result.AdhocSrc[maybePath]); got != string(overlay[maybePath]) {
		t.Errorf("AdhocSrc = %q, want overlay content %q", got, overlay[maybePath])
	}
}

func TestLoadReplaceDirective(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module replacetest\n\ngo 1.23\n\nreplace local/thing => ./thing\n")
	absPath := filepath.Join(dir, "thing", "orphan.go")
	writeFile(t, absPath, "//go:build ignore\n\npackage thing\n\nfunc Orphan() {}\n")

	cfg := Config{Context: context.Background(), RootDir: dir, Fset: token.NewFileSet()}
	result, err := Load(cfg, "./...")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	meta, ok := result.AdhocMeta[absPath]
	if !ok {
		t.Fatal("thing/orphan.go never resolved")
	}
	if meta.ImportPath != "local/thing" || meta.Reason != ReasonReplace {
		t.Errorf("meta = %+v, want ImportPath=local/thing Reason=replace", meta)
	}
	if meta.ModulePath != "local/thing" {
		t.Errorf("meta.ModulePath = %q, want local/thing", meta.ModulePath)
	}
}

// TestLoadResolvesIgnoredFiles covers every excluded-file shape Load
// must discover and parse: GOOS-only, GOARCH-only, an explicit
// custom-tag exclusion with a mismatched package name, a contradictory
// constraint, and dot-/underscore-prefixed files the go command
// excludes unconditionally. All resolve the same way: a standalone
// parse, sharing pkgDir's own sibling import path.
func TestLoadResolvesIgnoredFiles(t *testing.T) {
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "pkg")
	writeFile(t, filepath.Join(dir, "go.mod"), "module ignoretest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(pkgDir, "normal.go"), "package pkg\n\nconst Normal = 1\n")
	writeFile(t, filepath.Join(pkgDir, "windows_only.go"), "//go:build windows\n\npackage pkg\n\nconst WindowsOnly = 2\n")
	writeFile(t, filepath.Join(pkgDir, "arm64_only.go"), "//go:build arm64\n\npackage pkg\n\nconst Arm64Only = 3\n")
	writeFile(t, filepath.Join(pkgDir, "gen.go"), "//go:build ignore\n\npackage main\n\nfunc main() {}\n")
	writeFile(t, filepath.Join(pkgDir, "impossible.go"), "//go:build linux && !linux\n\npackage pkg\n\nconst Impossible = 6\n")
	writeFile(t, filepath.Join(pkgDir, ".hidden.go"), "package pkg\n\nconst Hidden = 7\n")
	writeFile(t, filepath.Join(pkgDir, "_underscore.go"), "package pkg\n\nconst Underscore = 8\n")

	cfg := Config{Context: context.Background(), RootDir: dir, Fset: token.NewFileSet()}
	result, err := Load(cfg, "./...")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	wantPkgName := map[string]string{
		"windows_only.go": "pkg",
		"arm64_only.go":   "pkg",
		"gen.go":          "main",
		"impossible.go":   "pkg",
		".hidden.go":      "pkg",
		"_underscore.go":  "pkg",
	}
	for name, wantName := range wantPkgName {
		t.Run(name, func(t *testing.T) {
			absPath := filepath.Join(pkgDir, name)
			f, ok := result.AdhocFiles[absPath]
			if !ok || f == nil {
				t.Fatal("never parsed")
			}
			if f.Name.Name != wantName {
				t.Errorf("package name = %q, want %q", f.Name.Name, wantName)
			}
			meta, ok := result.AdhocMeta[absPath]
			if !ok {
				t.Fatal("no FileMeta")
			}
			if meta.ImportPath != "ignoretest/pkg" || meta.Reason != ReasonSibling {
				t.Errorf("meta = %+v, want ImportPath=ignoretest/pkg Reason=sibling", meta)
			}
			if meta.ModulePath != "ignoretest" {
				t.Errorf("meta.ModulePath = %q, want ignoretest", meta.ModulePath)
			}
		})
	}
}

// TestLoadSkipsVendoredFiles pins that vendored code never enters the
// workspace as adhoc source. It is a dependency, reached on demand as
// an external package; "./..." excludes it and so does discovery.
func TestLoadSkipsVendoredFiles(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module vendortest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(dir, "pkg", "normal.go"), "package pkg\n\nconst Normal = 1\n")
	absPath := filepath.Join(dir, "vendor", "example.com", "foo", "bar.go")
	writeFile(t, absPath, "//go:build ignore\n\npackage foo\n\nfunc Bar() {}\n")

	cfg := Config{Context: context.Background(), RootDir: dir, Fset: token.NewFileSet()}
	result, err := Load(cfg, "./...")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, ok := result.AdhocMeta[absPath]; ok {
		t.Error("vendor/example.com/foo/bar.go was discovered, want excluded")
	}
	if _, ok := result.AdhocFiles[absPath]; ok {
		t.Error("vendor/example.com/foo/bar.go was parsed, want excluded")
	}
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
