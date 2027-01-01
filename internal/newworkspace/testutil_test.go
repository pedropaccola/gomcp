package newworkspace

import (
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"testing"

	"github.com/pedropaccola/gomcp/internal/loader"
)

// newTestPackage gives an internal package with files.
func newTestPackage(importPath string, files ...*loader.File) *Package {
	byName := map[string]*loader.File{}
	for _, file := range files {
		byName[filepath.Base(file.AbsPath)] = file
	}
	return &Package{Package: &loader.Package{ImportPath: importPath, Files: byName}}
}

// parseCheckedGoFile is parseGoFile with an empty, non-nil TypesInfo:
// enough for IsTypeChecked to report true, never enough to resolve an
// object. A test needing real objects must load a real module instead.
func parseCheckedGoFile(tb testing.TB, absPath, src string) *loader.File {
	tb.Helper()
	file := parseGoFile(tb, absPath, src)
	file.TypesInfo = &types.Info{}
	return file
}

// parseGoFile parses src as the file at absPath, and fails tb on a parse
// error. The file is not type-checked.
func parseGoFile(tb testing.TB, absPath, src string) *loader.File {
	tb.Helper()
	fset := token.NewFileSet()
	astFile, err := parser.ParseFile(fset, absPath, src, parser.ParseComments)
	if err != nil {
		tb.Fatalf("parseGoFile(%s): %v", absPath, err)
	}
	return &loader.File{AbsPath: absPath, Source: []byte(src), FileSet: fset, Syntax: astFile}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
