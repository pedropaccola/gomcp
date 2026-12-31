package devkit

import (
	"cmp"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// Baseline is the path of the size baseline, from the root of the repository.
	Baseline = "tests/fitness/size-baseline.json"
	// Skill is the folder of the dev skill, from the root of the repository.
	Skill = ".agents/skills/gomcp-dev"
	// contextLimit is the growth, in characters, that an injected text can have
	// before the size test fails.
	contextLimit = 2000
)

// Legacy has the packages of v1. The migration to v2 deletes them.
var Legacy = []string{
	"internal/disk",
	"internal/model",
	"internal/store",
	"internal/storefixture",
	"internal/testutil",
	"internal/tools",
	"internal/workspace",
}

// Group is a size group: a part of the repository whose lines have a limit.
// Limit is the growth, in lines, that the group can have before the size test
// fails.
type Group struct {
	Pathspecs []string
	Limit     int
}

// Sizes has the lines of each size group and the characters of each injected
// text. Since is the commit that the sizes come from.
type Sizes struct {
	Since   string         `json:"since"`
	Lines   map[string]int `json:"lines"`
	Context map[string]int `json:"context"`
}

// Growth is a size group or an injected text that grew past its limit.
type Growth struct {
	Name   string
	Unit   string
	Before int
	Now    int
}

// Groups gives each size group by its name. A new package under internal/ is
// in the group code with no change here.
func Groups() map[string]Group {
	code := []string{"cmd/*.go", "internal/*.go", ":(exclude)*_test.go"}
	tests := []string{"cmd/*_test.go", "internal/*_test.go"}
	for _, dir := range Legacy {
		code = append(code, ":(exclude)"+dir)
		tests = append(tests, ":(exclude)"+dir)
	}
	return map[string]Group{
		"code":   {Pathspecs: code, Limit: 800},
		"tests":  {Pathspecs: tests, Limit: 800},
		"legacy": {Pathspecs: Legacy, Limit: 0},
		"dev":    {Pathspecs: []string{"scripts", "tests/*.go"}, Limit: 400},
		"docs":   {Pathspecs: []string{"AGENTS.md", "README.md", Skill + "/*.md"}, Limit: 200},
	}
}

// ContextFiles gives the files of each injected text by its name. The entry
// server is the text of the v2 server, which the server makes from its files.
func ContextFiles(root string) (map[string][]string, error) {
	server, err := Files(root, serverMain, "internal/newtools/*.go", "internal/newmodel/*.go")
	if err != nil {
		return nil, err
	}
	reference := func(name string) string { return Skill + "/references/" + name }
	return map[string][]string{
		"session": {"AGENTS.md", Skill + "/SKILL.md"},
		"dev agent": {"AGENTS.md", reference("dev-agent-rules.md"), reference("language.md"), reference("glossary.md"),
			reference("tests.md"), reference("code-review.md")},
		"review agent": {"AGENTS.md", reference("code-review.md"), reference("tests.md"), reference("glossary.md")},
		"server":       server,
	}, nil
}

// NewSizes measures the files of root as they are now.
func NewSizes(root string) (Sizes, error) {
	sizes := Sizes{Lines: map[string]int{}, Context: map[string]int{}}
	var err error
	if sizes.Since, err = Git(root, "rev-parse", "HEAD"); err != nil {
		return sizes, err
	}
	for name, group := range Groups() {
		paths, err := Files(root, group.Pathspecs...)
		if err != nil {
			return sizes, err
		}
		text, err := readAll(root, paths)
		if err != nil {
			return sizes, err
		}
		sizes.Lines[name] = strings.Count(text, "\n")
	}
	contexts, err := ContextFiles(root)
	if err != nil {
		return sizes, err
	}
	for name, paths := range contexts {
		text, err := readAll(root, paths)
		if name == "server" {
			text, err = serverText(root)
		}
		if err != nil {
			return sizes, err
		}
		sizes.Context[name] = utf8.RuneCountInString(text)
	}
	return sizes, nil
}

// ReadBaseline reads the size baseline of root.
func ReadBaseline(root string) (Sizes, error) {
	var sizes Sizes
	content, err := os.ReadFile(filepath.Join(root, Baseline))
	if err != nil {
		return sizes, err
	}
	err = json.Unmarshal(content, &sizes)
	return sizes, err
}

// WriteBaseline writes sizes as the size baseline of root.
func WriteBaseline(root string, sizes Sizes) error {
	content, err := json.MarshalIndent(sizes, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, Baseline), append(content, '\n'), 0o644)
}

// GrowthSince gives each size group and each injected text of now that grew
// past its limit since base, sorted by name.
func GrowthSince(base, now Sizes) []Growth {
	var found []Growth
	for name, group := range Groups() {
		if now.Lines[name]-base.Lines[name] > group.Limit {
			found = append(found, Growth{Name: name, Unit: "lines", Before: base.Lines[name], Now: now.Lines[name]})
		}
	}
	for name, count := range now.Context {
		if count-base.Context[name] > contextLimit {
			found = append(found, Growth{Name: name, Unit: "characters", Before: base.Context[name], Now: count})
		}
	}
	slices.SortFunc(found, func(a, b Growth) int { return cmp.Compare(a.Name, b.Name) })
	return found
}

// PassScope gives the files that a subtraction pass reads for each growth: the
// files of an injected text, or the files of a size group that changed since
// base. With no growth, it gives the files of the two largest injected texts.
// v1 is never in the pass scope.
func PassScope(root string, base, now Sizes) (map[string][]string, error) {
	contexts, err := ContextFiles(root)
	if err != nil {
		return nil, err
	}
	scope := map[string][]string{}
	for _, growth := range GrowthSince(base, now) {
		if growth.Name == "legacy" {
			continue
		}
		if growth.Unit == "characters" {
			scope[growth.Name] = contexts[growth.Name]
			continue
		}
		scope[growth.Name], err = ChangedFiles(root, base.Since, Groups()[growth.Name].Pathspecs...)
		if err != nil {
			return nil, err
		}
	}
	if len(scope) == 0 {
		names := slices.SortedFunc(maps.Keys(now.Context), func(a, b string) int {
			return cmp.Compare(now.Context[b], now.Context[a])
		})
		for _, name := range names[:min(2, len(names))] {
			scope[name] = contexts[name]
		}
	}
	return scope, nil
}

// readAll gives the joined text of paths, from root.
func readAll(root string, paths []string) (string, error) {
	var text strings.Builder
	for _, path := range paths {
		content, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			return "", err
		}
		text.Write(content)
	}
	return text.String(), nil
}
