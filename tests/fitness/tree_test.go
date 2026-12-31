// Package fitness holds the fitness tests: each test checks the whole tree, not
// one package. The section "Fitness tests" of the reference tests.md of the dev
// skill gives their rules.
package fitness

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/pedropaccola/gomcp/scripts/devkit"
)

const module = "github.com/pedropaccola/gomcp/"

// goFile is one parsed Go file. Its path starts at the root of the repository.
type goFile struct {
	path string
	fset *token.FileSet
	ast  *ast.File
}

// position gives the path and the line of pos, for a failure message.
func (f goFile) position(pos token.Pos) string {
	return fmt.Sprintf("%s:%d", f.path, f.fset.Position(pos).Line)
}

func (f goFile) dir() string { return path.Dir(f.path) }

func (f goFile) isTest() bool { return strings.HasSuffix(f.path, "_test.go") }

// root gives the root folder of the repository.
func root(t *testing.T) string {
	t.Helper()
	dir, err := devkit.Root()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// parseSource parses one Go file from its text.
func parseSource(t *testing.T, path, source string) goFile {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, source, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	return goFile{path: path, fset: fset, ast: file}
}

// goFiles parses the Go files of the module. It skips the benchmark, which is
// a module of its own, and the files of each testdata folder.
func goFiles(t *testing.T) []goFile {
	t.Helper()
	dir := root(t)
	paths, err := devkit.Files(dir, "*.go", ":(exclude,glob)**/testdata/**", ":(exclude)benchmark")
	if err != nil {
		t.Fatal(err)
	}
	var files []goFile
	for _, path := range paths {
		source, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, parseSource(t, path, string(source)))
	}
	return files
}

// importPath gives the import path of spec.
func importPath(spec *ast.ImportSpec) string {
	imported, _ := strconv.Unquote(spec.Path.Value)
	return imported
}
