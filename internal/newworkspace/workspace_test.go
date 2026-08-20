package newworkspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/pedropaccola/gomcp/internal/newmodel"
)

func TestWorkspaceResolvePackage(t *testing.T) {
	ctx := context.Background()
	w := NewWorkspace("/root")
	w.internalPkgs["internal/foo"] = &InternalPackage{ImportPath: "internal/foo", DirPath: "/root/internal/foo", Loaded: &LoadedPackages{Prod: &PackageVariant{}}}
	w.externalPkgs["fmt"] = &ExternalPackage{ImportPath: "fmt"}

	t.Run("enumerate all, internal only", func(t *testing.T) {
		got := w.ResolvePackages(ctx, nil)
		if len(got) != 1 {
			t.Fatalf("ResolvePackages(nil) = %d entries, want 1", len(got))
		}
		if got[0].Target != "internal/foo" || got[0].Error != "" {
			t.Errorf("ResolvePackages(nil)[0] = %+v", got[0])
		}
	})

	t.Run("explicit valid targets", func(t *testing.T) {
		got := w.ResolvePackages(ctx, []string{"internal/foo", "fmt"})
		byTarget := make(map[string]newmodel.PackageEntry, len(got))
		for _, e := range got {
			byTarget[e.Target] = e
		}
		if e := byTarget["internal/foo"]; e.Error != "" {
			t.Errorf("internal/foo: %+v", e)
		}
		if e := byTarget["fmt"]; e.Error != "" {
			t.Errorf("fmt: %+v", e)
		}
	})

	t.Run("unresolvable target", func(t *testing.T) {
		got := w.ResolvePackages(ctx, []string{"internal/missing"})
		if len(got) != 1 || got[0].Error == "" {
			t.Errorf("ResolvePackages(missing) = %+v, want an error entry", got)
		}
	})

	t.Run("malformed target", func(t *testing.T) {
		got := w.ResolvePackages(ctx, []string{""})
		if len(got) != 1 || got[0].Error == "" {
			t.Errorf("ResolvePackages(empty) = %+v, want an error entry", got)
		}
	})
}

func TestWorkspaceResolveFile(t *testing.T) {
	ctx := context.Background()
	w := NewWorkspace("/root")
	fn := parseGoFile(t, "/root/internal/foo/bar.go", "//go:build linux\n\n// Package foo does X.\npackage foo\n")
	w.internalPkgs["internal/foo"] = &InternalPackage{
		ImportPath: "internal/foo",
		DirPath:    "/root/internal/foo",
		Loaded:     &LoadedPackages{Prod: &PackageVariant{Files: map[string]*Syntax{fn.Name: fn}}},
	}

	t.Run("resolves file details", func(t *testing.T) {
		got := w.ResolveFiles(ctx, []string{"internal/foo/bar.go"})
		if len(got) != 1 {
			t.Fatalf("ResolveFiles = %d entries, want 1", len(got))
		}
		e := got[0]
		if e.Error != "" {
			t.Fatalf("ResolveFiles: unexpected error %q", e.Error)
		}
		if e.FileAccess != "read,write" {
			t.Errorf("FileAccess = %q, want read,write", e.FileAccess)
		}
		if e.TypeChecked == nil || !*e.TypeChecked {
			t.Errorf("TypeChecked = %v, want true", e.TypeChecked)
		}
		if want := []string{"go:build linux"}; !slices.Equal(e.Directives, want) {
			t.Errorf("Directives = %v, want %v", e.Directives, want)
		}
	})

	t.Run("file not found", func(t *testing.T) {
		got := w.ResolveFiles(ctx, []string{"internal/foo/missing.go"})
		if len(got) != 1 || got[0].Error == "" {
			t.Errorf("ResolveFiles(missing) = %+v, want an error entry", got)
		}
	})

	t.Run("package not found", func(t *testing.T) {
		got := w.ResolveFiles(ctx, []string{"internal/nope/bar.go"})
		if len(got) != 1 || got[0].Error == "" {
			t.Errorf("ResolveFiles(unknown pkg) = %+v, want an error entry", got)
		}
	})
}

func TestResolvePackageLookup(t *testing.T) {
	ctx := context.Background()
	w := NewWorkspace("/root")
	internalPkg := &InternalPackage{ImportPath: "internal/foo", DirPath: "/root/internal/foo", Loaded: &LoadedPackages{Prod: &PackageVariant{}}}
	externalPkg := &ExternalPackage{ImportPath: "fmt"}
	w.internalPkgs["internal/foo"] = internalPkg
	w.externalPkgs["fmt"] = externalPkg

	tgt, err := ParseTarget("internal/foo")
	if err != nil {
		t.Fatalf("ParseTarget: %v", err)
	}
	if pkg, err := w.resolvePackage(ctx, tgt); err != nil || pkg != Package(internalPkg) {
		t.Errorf("resolvePackage(internal/foo) = %v, %v", pkg, err)
	}

	tgt, err = ParseTarget("fmt")
	if err != nil {
		t.Fatalf("ParseTarget: %v", err)
	}
	if pkg, err := w.resolvePackage(ctx, tgt); err != nil || pkg != Package(externalPkg) {
		t.Errorf("resolvePackage(fmt) = %v, %v (want internalPkgs-miss falling back to externalPkgs)", pkg, err)
	}

	tgt, err = ParseTarget("internal/missing")
	if err != nil {
		t.Fatalf("ParseTarget: %v", err)
	}
	if _, err := w.resolvePackage(ctx, tgt); !errors.Is(err, ErrPkgNotFound) {
		t.Errorf("resolvePackage(missing) err = %v, want ErrPkgNotFound", err)
	}
}

func TestWorkspaceResolveSymbols(t *testing.T) {
	ctx := context.Background()
	w := NewWorkspace("/root")
	fileA := parseGoFile(t, "/root/internal/foo/a.go", "package foo\n\nfunc A() {}\n\nfunc B() {}\n")
	fileC := parseGoFile(t, "/root/internal/foo/c.go", "package foo\n\nfunc C() {}\n")
	w.internalPkgs["internal/foo"] = &InternalPackage{
		ImportPath: "internal/foo",
		Loaded:     &LoadedPackages{Prod: &PackageVariant{Files: map[string]*Syntax{fileA.Name: fileA, fileC.Name: fileC}}},
	}

	t.Run("package scope expands every symbol in every file", func(t *testing.T) {
		got := w.ResolveSymbols(ctx, []string{"internal/foo"})
		if len(got) != 3 {
			t.Fatalf("ResolveSymbols(package) = %d entries, want 3", len(got))
		}
	})

	t.Run("file scope expands symbols in one file only", func(t *testing.T) {
		got := w.ResolveSymbols(ctx, []string{"internal/foo/a.go"})
		if len(got) != 2 {
			t.Fatalf("ResolveSymbols(file) = %d entries, want 2", len(got))
		}
	})

	t.Run("symbol scope resolves exactly one", func(t *testing.T) {
		got := w.ResolveSymbols(ctx, []string{"internal/foo/c.go:C"})
		if len(got) != 1 || got[0].Error != "" || got[0].Target != "internal/foo/c.go:C" {
			t.Fatalf("ResolveSymbols(symbol) = %+v, want exactly C", got)
		}
	})

	t.Run("mixed scopes merge together", func(t *testing.T) {
		// Workspace's own resolvers never sort — that's a newtools handler
		// concern (see ListSymbols/DescribeSymbols) — so this only checks
		// membership, not order.
		got := w.ResolveSymbols(ctx, []string{"internal/foo/c.go:C", "internal/foo/a.go"})
		if len(got) != 3 {
			t.Fatalf("ResolveSymbols(mixed) = %d entries, want 3", len(got))
		}
		want := map[string]bool{"internal/foo/c.go:C": true, "internal/foo/a.go:A": true, "internal/foo/a.go:B": true}
		for _, e := range got {
			if !want[e.Target] {
				t.Errorf("unexpected target %q in mixed-scope result", e.Target)
			}
			delete(want, e.Target)
		}
		if len(want) != 0 {
			t.Errorf("missing targets from mixed-scope result: %v", want)
		}
	})

	t.Run("symbol not found", func(t *testing.T) {
		got := w.ResolveSymbols(ctx, []string{"internal/foo/a.go:Missing"})
		if len(got) != 1 || got[0].Error == "" {
			t.Errorf("ResolveSymbols(missing) = %+v, want an error entry", got)
		}
	})
}

func TestBelongsToLoadedModule(t *testing.T) {
	w := NewWorkspace("/root")
	w.internalPkgs["internal/foo"] = &InternalPackage{ImportPath: "internal/foo", modulePath: "internal"}
	w.externalPkgs["golang.org/x/mod/modfile"] = &ExternalPackage{ImportPath: "golang.org/x/mod/modfile", modulePath: "golang.org/x/mod"}

	tests := []struct {
		importPath string
		want       bool
	}{
		{"internal", true},                  // exact module path match
		{"internal/foo", true},              // package within the module
		{"internal/missing", true},          // still within the module boundary
		{"internalfoo", false},              // no "/" boundary: must not match
		{"golang.org/x/mod", true},          // exact match on an external module
		{"golang.org/x/mod/modfile2", true}, // still under the boundary
		{"golang.org/x/modfoo", false},      // no boundary: must not match
		{"fmt", false},                      // unrelated, unloaded
	}
	for _, tt := range tests {
		if got := w.belongsToLoadedModule(tt.importPath); got != tt.want {
			t.Errorf("belongsToLoadedModule(%q) = %v, want %v", tt.importPath, got, tt.want)
		}
	}
}

// TestWorkspaceBootstrapAndLazyExternalLoad exercises the real loader,
// unlike this file's other tests: Bootstrap installs a real temp
// module, then resolving "fmt" (never installed and unrelated to any
// loaded module) must fall through to a genuine lazy external load.
func TestWorkspaceBootstrapAndLazyExternalLoad(t *testing.T) {
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "go.mod"), "module bootstraptest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(pkgDir, "pkg.go"), "package pkg\n\nfunc Hello() string { return \"hi\" }\n")

	w := NewWorkspace(dir)
	if err := w.Bootstrap(context.Background()); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if _, ok := w.internalPkgs["bootstraptest/pkg"]; !ok {
		t.Fatalf("Bootstrap did not install bootstraptest/pkg")
	}

	w.mu.Lock()
	pkg, err := w.resolvePackage(context.Background(), Target{ImportPath: "fmt"})
	w.mu.Unlock()
	if err != nil {
		t.Fatalf("resolvePackage(fmt): %v", err)
	}
	if pkg.Target().RenderPackage() != "fmt" {
		t.Errorf("resolvePackage(fmt) = %+v, want fmt", pkg)
	}
	if _, ok := w.externalPkgs["fmt"]; !ok {
		t.Error("fmt was not cached into externalPkgs after lazy load")
	}
}
