package newworkspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestInstallFolderWithOnlyAdhocFiles installs a folder with no file of the
// build. go/packages does not report such a folder.
func TestInstallFolderWithOnlyAdhocFiles(t *testing.T) {
	dir := t.TempDir()
	scratchDir := filepath.Join(dir, "scratch")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "go.mod"), "module orphantest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(scratchDir, "scratch.go"), "//go:build ignore\n\npackage scratch\n\nfunc Scratch() {}\n")

	w := NewWorkspace(dir)
	if err := w.InstallInternal(context.Background()); err != nil {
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
	if ip.ModulePath() != "orphantest" {
		t.Errorf("ModulePath = %q, want orphantest", ip.ModulePath())
	}

	if ip.ParsedAdhoc["scratch.go"] == nil {
		t.Errorf("no scratch.go in ParsedAdhoc")
	}
}

func TestInstallMergesAdhocFiles(t *testing.T) {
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
	if err := w.InstallInternal(context.Background()); err != nil {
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

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
