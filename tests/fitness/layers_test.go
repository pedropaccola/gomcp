package fitness

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// layers gives the packages of the module that the code of each package can
// import. A _test.go file can also import the packages of its row of testLayers.
var layers = map[string][]string{
	"cmd/gomcp":             {"internal/newtools", "internal/newworkspace", "internal/store", "internal/tools"},
	"internal/loader":       {},
	"internal/newmodel":     {},
	"internal/newtools":     {"internal/newmodel", "internal/newworkspace"},
	"internal/newworkspace": {"internal/loader", "internal/newmodel"},

	"scripts/commitcheck": {},
	"scripts/devkit":      {"internal/newtools", "internal/newworkspace"},
	"scripts/size":        {"scripts/devkit"},
	"scripts/subtraction": {"scripts/devkit"},
	"tests/fitness":       {"scripts/devkit"},

	// v1.
	"internal/disk":         {"internal/workspace"},
	"internal/model":        {},
	"internal/store":        {"internal/disk", "internal/workspace"},
	"internal/storefixture": {"internal/store"},
	"internal/testutil":     {"internal/workspace"},
	"internal/tools":        {"internal/store", "internal/workspace"},
	"internal/workspace":    {},
}

var testLayers = map[string][]string{
	"internal/store": {"internal/testutil"},
	"internal/tools": {"internal/storefixture"},
}

// layerProblems gives one line for each import that layers does not allow, and
// for each package of files with no row.
func layerProblems(files []goFile) []string {
	var found []string
	for _, file := range files {
		allowed, ok := layers[file.dir()]
		if !ok {
			found = append(found, fmt.Sprintf("%s: layers has no row for %s; add the row with the imports that it needs", file.path, file.dir()))
			continue
		}
		if file.isTest() {
			allowed = slices.Concat(allowed, testLayers[file.dir()], []string{file.dir()})
		}
		for _, spec := range file.ast.Imports {
			imported, ours := strings.CutPrefix(importPath(spec), module)
			if ours && !slices.Contains(allowed, imported) {
				found = append(found, fmt.Sprintf("%s: %s must not import %s; move the code to the layer that can, or give the reason for a new import in the commit message", file.position(spec.Pos()), file.dir(), imported))
			}
		}
	}
	return found
}

func TestEachPackageImportsOnlyItsLayers(t *testing.T) {
	files := goFiles(t)
	for _, problem := range layerProblems(files) {
		t.Error(problem)
	}
	for dir := range layers {
		if !slices.ContainsFunc(files, func(file goFile) bool { return file.dir() == dir }) {
			t.Errorf("layers has a row for %s, which has no Go file; remove the row", dir)
		}
	}
}

func TestLayerProblemsFindsABreach(t *testing.T) {
	for _, test := range []struct {
		path, imported string
		want           int
	}{
		{"internal/newworkspace/x.go", "internal/newtools", 1},
		{"internal/newworkspace/x.go", "internal/workspace", 1},
		{"internal/newworkspace/x.go", "internal/loader", 0},
		{"internal/tools/x.go", "internal/storefixture", 1},
		{"internal/tools/x_test.go", "internal/storefixture", 0},
		{"internal/other/x.go", "internal/loader", 1},
	} {
		file := parseSource(t, test.path, fmt.Sprintf("package x\n\nimport _ %q\n", module+test.imported))
		if found := layerProblems([]goFile{file}); len(found) != test.want {
			t.Errorf("%s with import %s: got %q, want %d problems", test.path, test.imported, found, test.want)
		}
	}
}
