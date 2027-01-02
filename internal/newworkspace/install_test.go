package newworkspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/pedropaccola/gomcp/internal/loader"
	"golang.org/x/tools/go/packages"
)

func TestDedupeVariants(t *testing.T) {
	std := &packages.Package{PkgPath: "example.com/foo", Name: "foo"}
	internalTest := &packages.Package{PkgPath: "example.com/foo", Name: "foo", ForTest: "example.com/foo"}
	externalTest := &packages.Package{PkgPath: "example.com/foo_test", Name: "foo_test", ForTest: "example.com/foo"}
	testBinary := &packages.Package{PkgPath: "example.com/foo.test", Name: "main"}

	// InternalTest must win the PkgPath collision with Standard whichever
	// order go/packages happens to report them in.
	orders := map[string][]*packages.Package{
		"standard first":      {std, testBinary, externalTest, internalTest},
		"internal test first": {internalTest, externalTest, testBinary, std},
	}
	for name, srcPkgs := range orders {
		t.Run(name, func(t *testing.T) {
			got := dedupeVariants(srcPkgs)
			if len(got) != 2 {
				t.Fatalf("dedupeVariants = %d entries, want 2 (test binary dropped): %+v", len(got), got)
			}
			if got["example.com/foo"] != internalTest {
				t.Errorf("example.com/foo = %+v, want the InternalTest variant", got["example.com/foo"])
			}
			// ExternalTest carries its own "_test" PkgPath, so it never
			// collides and is never dropped.
			if got["example.com/foo_test"] != externalTest {
				t.Errorf("example.com/foo_test = %+v, want the ExternalTest variant", got["example.com/foo_test"])
			}
			if _, ok := got["example.com/foo.test"]; ok {
				t.Error("test binary was kept, want dropped")
			}
		})
	}
}

func TestInstallMergesIgnoredFiles(t *testing.T) {
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "go.mod"), "module installtest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(pkgDir, "normal.go"), "package pkg\n\nconst Normal = 1\n")
	writeFile(t, filepath.Join(pkgDir, "windows_only.go"), "//go:build windows\n\npackage pkg\n\nconst WindowsOnly = 2\n")
	writeFile(t, filepath.Join(pkgDir, "gen.go"), "//go:build ignore\n\npackage main\n\nfunc main() {}\n")

	w := NewWorkspace(dir)
	if err := w.InstallInternal(context.Background(), "./..."); err != nil {
		t.Fatalf("InstallInternal: %v", err)
	}

	ip, ok := w.internalPkgs["installtest/pkg"]
	if !ok {
		t.Fatalf("no InternalPackage for installtest/pkg")
	}

	prod := ip.Loaded.Prod
	if prod == nil {
		t.Fatalf("no Prod variant for %s", pkgDir)
	}
	if len(prod.Files) != 1 {
		t.Errorf("Prod Files = %d, want 1 (normal.go only)", len(prod.Files))
	}
	normal, err := ip.FileAt("normal.go")
	if err != nil || !normal.IsTypeChecked() {
		t.Errorf("normal.go missing or IsTypeChecked=false, want present and true")
	}

	if len(ip.ParsedAdhoc) != 2 {
		t.Errorf("ParsedAdhoc = %d, want 2 (windows_only.go + gen.go)", len(ip.ParsedAdhoc))
	}

	winOnly, err := ip.FileAt("windows_only.go")
	if err != nil {
		t.Fatal("windows_only.go not in ParsedAdhoc")
	}
	if winOnly.IsTypeChecked() {
		t.Error("windows_only.go IsTypeChecked=true, want false")
	}
	if winOnly.Syntax.Ast == nil {
		t.Error("windows_only.go has no AST")
	}
	if winOnly.Syntax.Ast.Name.Name != "pkg" {
		t.Errorf("windows_only.go package name = %q, want pkg", winOnly.Syntax.Ast.Name.Name)
	}

	gen, err := ip.FileAt("gen.go")
	if err != nil {
		t.Fatal("gen.go not in ParsedAdhoc")
	}
	if gen.IsTypeChecked() {
		t.Error("gen.go IsTypeChecked=true, want false")
	}
	if gen.Syntax.Ast.Name.Name != "main" {
		t.Errorf("gen.go package name = %q, want main", gen.Syntax.Ast.Name.Name)
	}
}

// TestInstallOrphanAdhocPackage covers a directory with no buildable Go
// source at all — go/packages never reports it, so its ImportPath can
// only come from the loader's last-resort upward walk to the enclosing
// go.mod, not from a sibling Prod variant.
func TestInstallOrphanAdhocPackage(t *testing.T) {
	dir := t.TempDir()
	scratchDir := filepath.Join(dir, "scratch")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "go.mod"), "module orphantest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(scratchDir, "scratch.go"), "//go:build ignore\n\npackage scratch\n\nfunc Scratch() {}\n")

	w := NewWorkspace(dir)
	if err := w.InstallInternal(context.Background(), "./..."); err != nil {
		t.Fatalf("InstallInternal: %v", err)
	}

	ip, ok := w.internalPkgs["orphantest/scratch"]
	if !ok {
		t.Fatalf("no InternalPackage for orphantest/scratch")
	}
	if ip.Loaded.Prod != nil {
		t.Errorf("Prod = %+v, want nil (no buildable Go source)", ip.Loaded.Prod)
	}

	if ip.ImportPath != "orphantest/scratch" {
		t.Errorf("ImportPath = %q, want orphantest/scratch", ip.ImportPath)
	}

	scratch, ok := ip.ParsedAdhoc["scratch.go"]
	if !ok {
		t.Fatalf("no scratch.go in ParsedAdhoc")
	}
	if scratch.Reason != loader.ReasonModule {
		t.Errorf("scratch.go Reason = %q, want %q", scratch.Reason, loader.ReasonModule)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
