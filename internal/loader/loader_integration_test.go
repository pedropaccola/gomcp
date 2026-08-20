package loader

import (
	"context"
	"go/token"
	"os"
	"path/filepath"
	"testing"
)

func moduleRoot(tb testing.TB) string {
	tb.Helper()
	dir, err := os.Getwd()
	if err != nil {
		tb.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			tb.Fatal("go.mod not found above test directory")
		}
		dir = parent
	}
}

// TestLoadSandbox runs Load against the real testdata/sandbox fixture —
// the same module every other package's own tests bootstrap against —
// confirming it survives everything the fixture deliberately covers: a
// package that never type-checks (broken/broken.go) alongside a file
// excluded from every build by its own tag (shapes/never_built.go).
func TestLoadSandbox(t *testing.T) {
	sandboxDir := filepath.Join(moduleRoot(t), "testdata", "sandbox")
	cfg := Config{Context: context.Background(), RootDir: sandboxDir, Fset: token.NewFileSet()}

	result, err := Load(cfg, false, "./...")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	brokenPath := filepath.Join(sandboxDir, "broken", "broken.go")
	if _, ok := result.Src[brokenPath]; !ok {
		t.Error("broken/broken.go missing from Src: a package that fails to type-check must still load")
	}

	neverBuiltPath := filepath.Join(sandboxDir, "shapes", "never_built.go")
	meta, ok := result.AdhocMeta[neverBuiltPath]
	if !ok {
		t.Fatal("shapes/never_built.go never resolved")
	}
	if meta.ImportPath != "example.com/sandbox/shapes" || meta.Reason != ReasonSibling {
		t.Errorf("meta = %+v, want ImportPath=example.com/sandbox/shapes Reason=sibling", meta)
	}
	if len(result.AdhocParseErrors) != 0 {
		t.Errorf("AdhocParseErrors = %v, want none", result.AdhocParseErrors)
	}
}
