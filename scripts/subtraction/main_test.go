package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pedropaccola/gomcp/scripts/devkit"
)

// stubClaude puts a claude first on the PATH. It keeps its stdin and its
// arguments in the given folder, prints output, and prints "broken" on stderr.
func stubClaude(t *testing.T, output string, exitCode int) string {
	t.Helper()
	dir := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\ncat > %[1]s/stdin\nprintf '%%s\\n' \"$@\" > %[1]s/arguments\ncat %[1]s/output\necho broken >&2\nexit %[2]d\n", dir, exitCode)
	if err := errors.Join(
		os.WriteFile(filepath.Join(dir, "output"), []byte(output), 0o644),
		os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755),
	); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func TestHeadlessSendsThePromptAndReadsTheCandidates(t *testing.T) {
	dir := stubClaude(t, `{"session_id":"s1","structured_output":{"candidates":[{"file":"a.go","line":3,"removed_lines":9}]}}`, 0)

	result := headless(t.Context(), t.TempDir(), "code", prompt("code", []string{"a.go"}, "RULES"))

	if result.err != nil || result.session != "s1" || len(result.candidates) != 1 || result.candidates[0].RemovedLines != 9 {
		t.Errorf("got %+v", result)
	}
	stdin, _ := os.ReadFile(filepath.Join(dir, "stdin"))
	if !strings.Contains(string(stdin), "\n- a.go\n") || !strings.HasSuffix(string(stdin), "RULES") {
		t.Errorf("the prompt is %q", stdin)
	}
}

func TestAFailedRunIsInTheReport(t *testing.T) {
	for name, stub := range map[string]struct {
		output   string
		exitCode int
		want     string
	}{
		"an error result":     {`{"result":"no credit","is_error":true}`, 1, "no credit"},
		"no JSON":             {"crash", 1, "exit status 1"},
		"no candidates field": {`{"result":"text"}`, 0, "no structured output"},
	} {
		t.Run(name, func(t *testing.T) {
			stubClaude(t, stub.output, stub.exitCode)

			result := headless(t.Context(), t.TempDir(), "tests", "prompt")

			if result.err == nil {
				t.Fatal("got no error")
			}
			text := report([]outcome{result})
			for _, want := range []string{"- tests: FAILED: ", "broken", stub.want} {
				if !strings.Contains(text, want) {
					t.Errorf("the report %q does not have %q", text, want)
				}
			}
		})
	}
}

func TestReportPutsInjectedTextsFirstThenTheMostRemovedLines(t *testing.T) {
	text := report([]outcome{{group: "code", candidates: []candidate{
		{File: "small.go", Kind: "code", RemovedLines: 3},
		{File: "text.md", Kind: "injected text", RemovedLines: 1},
		{File: "large.go", Kind: "code", RemovedLines: 9},
	}}})
	injected, large, small := strings.Index(text, "text.md"), strings.Index(text, "large.go"), strings.Index(text, "small.go")
	if injected < 0 || injected > large || large > small {
		t.Errorf("got the report %q", text)
	}
}

func TestTheReferenceHasTheSectionsOfARun(t *testing.T) {
	root, err := devkit.Root()
	if err != nil {
		t.Fatal(err)
	}
	reference, err := os.ReadFile(filepath.Join(root, devkit.Skill, "references/subtraction-pass.md"))
	if err != nil {
		t.Fatal(err)
	}
	rules, err := sections(string(reference), runSections)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rules, "## Steps\n") {
		t.Error("a run gets the steps of the full pass")
	}
}

func TestTheAreasAreTheFilesOfV2(t *testing.T) {
	root, err := devkit.Root()
	if err != nil {
		t.Fatal(err)
	}
	groups, err := runGroups(root, true)
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, paths := range groups {
		for _, path := range paths {
			count[path]++
		}
	}
	for _, name := range []string{"code", "tests"} {
		paths, err := devkit.Files(root, devkit.Groups()[name].Pathspecs...)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			if count[path] != 1 {
				t.Errorf("%s is in %d areas; put its package in one area of areas", path, count[path])
			}
			delete(count, path)
		}
	}
	for path := range count {
		t.Errorf("%s is in an area, but it is not a Go file of v2; correct areas", path)
	}
}

func TestAHeadlessRunCanOnlyRead(t *testing.T) {
	dir := stubClaude(t, "{}", 0)

	headless(t.Context(), t.TempDir(), "code", "prompt")

	arguments, _ := os.ReadFile(filepath.Join(dir, "arguments"))
	for _, want := range []string{
		"--permission-mode\ndontAsk\n",
		"--setting-sources\n\n--strict-mcp-config\n",
		"--disallowedTools\nAgent\nBash(git *--output*)\nEdit\nNotebookEdit\nWebFetch\nWebSearch\nWrite\n" +
			"--allowedTools\nRead\nGrep\nGlob\nBash(git log:*)\nBash(git show:*)\nBash(git diff:*)\n",
	} {
		if !strings.Contains(string(arguments), want) {
			t.Errorf("the arguments %q do not have %q", arguments, want)
		}
	}
}

func TestAWrongOutputFailsBeforeTheRuns(t *testing.T) {
	dir := stubClaude(t, "{}", 0)

	if err := run(t.Context(), filepath.Join(dir, "gone", "report.md"), true); err == nil {
		t.Error("got no error")
	}
	if _, err := os.Stat(filepath.Join(dir, "stdin")); err == nil {
		t.Error("a headless run started")
	}
}

func TestAStoppedPassKeepsTheOlderReport(t *testing.T) {
	output := filepath.Join(stubClaude(t, "{}", 0), "report.md")
	if err := os.WriteFile(output, []byte("older report"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := run(ctx, output, true); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if got, err := os.ReadFile(output); err != nil || string(got) != "older report" {
		t.Errorf("the report is %q, %v, want the older report", got, err)
	}
}
