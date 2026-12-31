package devkit

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// scratchRepository commits files in a new repository and gives its folder.
func scratchRepository(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, files)
	for _, args := range [][]string{
		{"init", "--quiet"},
		{"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--no-gpg-sign", "--message", "start"},
	} {
		if _, err := Git(dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// scratchModule gives a repository with one file of each size group and each
// injected text.
func scratchModule(t *testing.T) string {
	t.Helper()
	files := map[string]string{
		"AGENTS.md":                   "agents\n",
		serverMain:                    "package main\n\nconst Instructions = \"one \" +\n\t\"two\"\n",
		"internal/newtools/a.go":      "package a\n",
		"internal/newtools/a_test.go": "package a\n\n",
		"internal/store/old.go":       "package store\n",
		"internal/store/old_test.go":  "package store\n",
		"scripts/x.go":                "package x\n",
		Skill + "/SKILL.md":           "skill\n",
	}
	for _, name := range []string{"dev-agent-rules", "language", "glossary", "tests", "code-review"} {
		files[Skill+"/references/"+name+".md"] = name + "\n"
	}
	return scratchRepository(t, files)
}

func TestNewSizesMeasuresEachGroupAndText(t *testing.T) {
	sizes, err := NewSizes(scratchModule(t))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"code": 5, "tests": 2, "legacy": 2, "dev": 1, "docs": 7}; !maps.Equal(sizes.Lines, want) {
		t.Errorf("lines: got %v, want %v", sizes.Lines, want)
	}
	if got, want := sizes.Context["session"], len("agents\nskill\n"); got != want {
		t.Errorf("session: got %d characters, want %d", got, want)
	}
}

func TestServerTextHasTheInstructionsAndTheTools(t *testing.T) {
	text, err := serverText(scratchModule(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"one two", `"list_packages"`, "inputSchema"} {
		if !strings.Contains(text, want) {
			t.Errorf("the server text has no %s", want)
		}
	}
}

func TestGrowthAndItsPassScope(t *testing.T) {
	dir := scratchModule(t)
	base, err := NewSizes(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{
		"AGENTS.md":              strings.Repeat("x", 3000) + "\n",
		"internal/loader/new.go": strings.Repeat("\n", 801),
		"internal/store/old.go":  "package store\n\n",
		"scripts/x.go":           strings.Repeat("\n", 401),
	})
	now, err := NewSizes(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, growth := range GrowthSince(base, now) {
		names = append(names, growth.Name)
	}
	if want := []string{"code", "dev agent", "legacy", "review agent", "session"}; !slices.Equal(names, want) {
		t.Errorf("growth: got %v, want %v", names, want)
	}
	scope, err := PassScope(dir, base, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"internal/loader/new.go"}; !slices.Equal(scope["code"], want) {
		t.Errorf("scope of code: got %v, want %v", scope["code"], want)
	}
	if paths, ok := scope["legacy"]; ok {
		t.Errorf("v1 is in the pass scope: %v", paths)
	}
}

func TestPassScopeWithNoGrowthIsTheTwoLargestTexts(t *testing.T) {
	dir := scratchModule(t)
	sizes, err := NewSizes(dir)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := PassScope(dir, sizes, sizes)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"dev agent", "server"}; !slices.Equal(slices.Sorted(maps.Keys(scope)), want) {
		t.Errorf("got %v, want %v", scope, want)
	}
}
