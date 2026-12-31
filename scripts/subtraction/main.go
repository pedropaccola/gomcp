// Command subtraction runs the subtraction pass headless, and writes its
// candidates to one report. It starts one claude run for each run group: the
// growth past the size limits, or each area of v2 with -all-areas.
package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pedropaccola/gomcp/scripts/devkit"
)

// runTimeout is the longest time of one headless run.
const runTimeout = time.Hour

// settings turns off the hooks of a headless run.
const settings = `{"disableAllHooks":true}`

// schema is the JSON schema of the answer of a headless run.
const schema = `{"type":"object","additionalProperties":false,"required":["candidates"],"properties":{"candidates":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["file","line","kind","change","removed_lines","test"],"properties":{"file":{"type":"string"},"line":{"type":"integer"},"kind":{"enum":["injected text","code","test","text"]},"change":{"type":"string"},"removed_lines":{"type":"integer"},"test":{"type":"string"}}}}}}`

// areas gives the pathspecs of each area of a pass on all areas. Together they
// hold the code and the tests of v2. v1 is in no area: no pass touches it.
var areas = map[string][]string{
	"loader":    {"internal/loader"},
	"workspace": {"internal/newworkspace"},
	"tools":     {"internal/newtools", "internal/newmodel", "cmd"},
}

// runSections has the sections of the reference that a headless run gets.
var runSections = []string{"Steps of a run", "Injected texts first", "Candidates", "Not candidates", "Rules"}

// candidate is one change that a headless run proposes.
type candidate struct {
	File         string `json:"file"`
	Line         int    `json:"line"`
	Kind         string `json:"kind"`
	Change       string `json:"change"`
	RemovedLines int    `json:"removed_lines"`
	Test         string `json:"test"`
}

// outcome is the result of the headless run of one run group.
type outcome struct {
	group      string
	session    string
	candidates []candidate
	err        error
}

func main() {
	output := flag.String("output", "", "the file of the report (required)")
	allAreas := flag.Bool("all-areas", false, "read each area of v2, not only the growth")
	flag.Parse()
	if *output == "" || flag.NArg() > 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *output, *allAreas); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run starts one headless run for each run group, all at the same time, and
// writes the report to output. A failed run is in the report and in the error.
// A stopped pass keeps the text that output has.
func run(ctx context.Context, output string, allAreas bool) error {
	root, err := devkit.Root()
	if err != nil {
		return err
	}
	groups, err := runGroups(root, allAreas)
	if err != nil {
		return err
	}
	reference, err := os.ReadFile(filepath.Join(root, devkit.Skill, "references/subtraction-pass.md"))
	if err != nil {
		return err
	}
	rules, err := sections(string(reference), runSections)
	if err != nil {
		return err
	}
	// The runs cost money, so a wrong output must fail before them. The open
	// does not empty the file, because it can have an older report.
	file, err := os.OpenFile(output, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	names := slices.Sorted(maps.Keys(groups))
	outcomes := make([]outcome, len(names))
	var wait sync.WaitGroup
	for i, name := range names {
		wait.Go(func() { outcomes[i] = headless(ctx, root, name, prompt(name, groups[name], rules)) })
	}
	wait.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.WriteFile(output, []byte(report(outcomes)), 0o644); err != nil {
		return err
	}
	var failed []error
	for _, outcome := range outcomes {
		failed = append(failed, outcome.err)
	}
	return errors.Join(failed...)
}

// runGroups gives the files of each run group: each area with allAreas, else
// the pass scope of the sizes.
func runGroups(root string, allAreas bool) (map[string][]string, error) {
	if !allAreas {
		base, err := devkit.ReadBaseline(root)
		if err != nil {
			return nil, err
		}
		now, err := devkit.NewSizes(root)
		if err != nil {
			return nil, err
		}
		return devkit.PassScope(root, base, now)
	}
	groups := map[string][]string{}
	for name, pathspecs := range areas {
		paths, err := devkit.Files(root, pathspecs...)
		if err != nil {
			return nil, err
		}
		groups[name] = paths
	}
	return groups, nil
}

// sections gives the "## " sections of the Markdown text with titles, in the
// order of titles.
func sections(text string, titles []string) (string, error) {
	var found strings.Builder
	for _, title := range titles {
		_, after, ok := strings.Cut(text, "\n## "+title+"\n")
		if !ok {
			return "", fmt.Errorf("subtraction-pass.md has no section %q", title)
		}
		body, _, _ := strings.Cut(after, "\n## ")
		fmt.Fprintf(&found, "## %s\n%s\n", title, body)
	}
	return found.String(), nil
}

// prompt gives the prompt of the headless run of group.
func prompt(group string, paths []string, rules string) string {
	return fmt.Sprintf("You are one run of the subtraction pass. Your run reads %s. The pass scope of your run is these files. Each path starts at the current folder:\n- %s\n\nChange no file. Answer with the candidates of your pass scope.\n\n%s",
		group, strings.Join(paths, "\n- "), rules)
}

// headless runs the claude CLI on prompt in root. The run reads files and the
// git history, and writes nothing. The run is in its own process group, so a
// timeout or a stop also ends its child processes.
func headless(ctx context.Context, root, group, prompt string) outcome {
	result := outcome{group: group}
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", "--print", "--model", "opus",
		"--output-format", "json", "--json-schema", schema, "--settings", settings,
		"--permission-mode", "dontAsk", "--permission-prompts", "none",
		"--setting-sources", "", "--strict-mcp-config", "--disable-slash-commands",
		"--disallowedTools", "Agent", "Bash(git *--output*)", "Edit", "NotebookEdit", "WebFetch", "WebSearch", "Write",
		"--allowedTools", "Read", "Grep", "Glob", "Bash(git log:*)", "Bash(git show:*)", "Bash(git diff:*)")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(variable string) bool {
		return strings.HasPrefix(variable, "CLAUDECODE=") || strings.HasPrefix(variable, "CLAUDE_CODE_ENTRYPOINT=")
	}), "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, runErr := cmd.Output()
	var answer struct {
		Result     string `json:"result"`
		IsError    bool   `json:"is_error"`
		SessionID  string `json:"session_id"`
		Structured *struct {
			Candidates []candidate `json:"candidates"`
		} `json:"structured_output"`
	}
	parseErr := json.Unmarshal(out, &answer)
	result.session = answer.SessionID
	if runErr != nil || parseErr != nil || answer.IsError || answer.Structured == nil {
		cause := cmp.Or(errors.Join(runErr, parseErr, ctx.Err()), errors.New("the answer has no structured output"))
		result.err = fmt.Errorf("the headless run of %s gave no candidates: %w %s %s", group, cause, answer.Result, strings.TrimSpace(stderr.String()))
		return result
	}
	result.candidates = answer.Structured.Candidates
	return result
}

// report gives the text of the report of outcomes: the runs, then the
// candidates. The candidates of the injected texts are first, then the ones
// that remove the most lines.
func report(outcomes []outcome) string {
	type grouped struct {
		candidate
		group string
	}
	var text strings.Builder
	var found []grouped
	text.WriteString("# Subtraction pass\n\n## Runs\n\n")
	for _, outcome := range outcomes {
		if outcome.err != nil {
			fmt.Fprintf(&text, "- %s: FAILED: %v\n", outcome.group, outcome.err)
			continue
		}
		fmt.Fprintf(&text, "- %s: %d candidates, headless session %s\n", outcome.group, len(outcome.candidates), outcome.session)
		for _, candidate := range outcome.candidates {
			found = append(found, grouped{candidate, outcome.group})
		}
	}
	slices.SortStableFunc(found, func(a, b grouped) int {
		if aFirst := a.Kind == "injected text"; aFirst != (b.Kind == "injected text") {
			if aFirst {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.RemovedLines, a.RemovedLines)
	})
	text.WriteString("\n## Candidates\n\n")
	for i, c := range found {
		fmt.Fprintf(&text, "%d. `%s:%d` (%s, %s, %d lines removed): %s Test: %s\n", i+1, c.File, c.Line, c.group, c.Kind, c.RemovedLines, c.Change, c.Test)
	}
	if len(found) == 0 {
		text.WriteString("none\n")
	}
	return text.String()
}
