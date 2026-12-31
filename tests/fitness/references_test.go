package fitness

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/pedropaccola/gomcp/scripts/devkit"
)

var (
	link     = regexp.MustCompile(`\]\(([^)#:]+)(?:#[^)]*)?\)`)
	codePath = regexp.MustCompile("`(?:go [^`]*\\./)?((?:\\.agents|cmd|internal|scripts|tests|testdata)/[\\w./-]*\\w/?|[A-Z]+\\.md)[ `]")
)

// deadReferences gives each link of the Markdown text that names no file beside
// path, and each path in a code span that names no file from dir.
func deadReferences(dir, path, text string) []string {
	var found []string
	check := func(base, name string) {
		if _, err := os.Stat(filepath.Join(base, name)); err != nil {
			found = append(found, fmt.Sprintf("%s names %s, which does not exist; correct or remove it", path, name))
		}
	}
	for _, match := range link.FindAllStringSubmatch(text, -1) {
		check(filepath.Join(dir, filepath.Dir(path)), match[1])
	}
	for _, match := range codePath.FindAllStringSubmatch(text, -1) {
		if match[1] != "SKILL.md" {
			check(dir, match[1])
		}
	}
	return found
}

func TestEachReferenceOfATextExists(t *testing.T) {
	dir := root(t)
	paths, err := devkit.Files(dir, devkit.Groups()["docs"].Pathspecs...)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		text, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		for _, problem := range deadReferences(dir, path, string(text)) {
			t.Error(problem)
		}
	}
}

func TestDeadReferencesFindsABreach(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	live := "[a](README.md) [b](README.md#tools) [c](https://example.com) `README.md` `internal/...`"
	if found := deadReferences(dir, "AGENTS.md", live); len(found) != 0 {
		t.Errorf("got %q, want no dead reference", found)
	}
	for _, dead := range []string{"[a](gone.md)", "[a](gone.md#rules)", "`ARCHITECTURE.md`", "`internal/gone.go`", "`go run ./scripts/gone -update`"} {
		if found := deadReferences(dir, "AGENTS.md", dead); len(found) != 1 {
			t.Errorf("%s: got %q, want 1 dead reference", dead, found)
		}
	}
}
