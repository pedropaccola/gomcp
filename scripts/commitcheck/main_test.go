package main

import (
	"strings"
	"testing"
)

func TestProblems(t *testing.T) {
	for _, test := range []struct {
		name, message string
		want          []string
	}{
		{"a good message", "feat(v2)!: flush the workspace\n\nThe reason.\n", nil},
		{"no type", "flush the workspace", []string{"the subject is not"}},
		{"an unknown type", "reat: flush", []string{"the subject is not"}},
		{"an empty message", "", []string{"the subject is not"}},
		{"a long line", "fix: x\n\n" + strings.Repeat("é", 73), []string{"line 3 has 73 characters"}},
		{"a line at the limit", "fix: x\n\n" + strings.Repeat("é", 72), nil},
		{"a co-author", "fix: x\n\nCo-Authored-By: Claude <noreply@anthropic.com>", []string{"line 3 is an attribution"}},
		{"a generator", "fix: x\n\nGenerated with [Claude Code](https://claude.com)", []string{"line 3 is an attribution"}},
		{"a test count", "test: x\n\nAll 245 tests pass.", []string{"line 3 gives a test count"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			found := problems(test.message)
			if len(found) != len(test.want) {
				t.Fatalf("got %q, want %q", found, test.want)
			}
			for i, want := range test.want {
				if !strings.HasPrefix(found[i], want) {
					t.Errorf("got %q, want the start %q", found[i], want)
				}
			}
		})
	}
}
