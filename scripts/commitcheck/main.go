// Command commitcheck checks a commit message from stdin before the commit. It
// exits with 1 and prints one line for each problem.
package main

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	width = 72
	types = "chore|docs|feat|fix|perf|refactor|test"
)

var (
	subject   = regexp.MustCompile(`^(` + types + `)(\([^()\s]+\))?!?: \S`)
	testCount = regexp.MustCompile(`(?i)\b\d+ tests?\b`)

	attribution = regexp.MustCompile(`(?i)^\s*co-authored-by:|generated with \[?claude`)
)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "-" {
		fmt.Fprintln(os.Stderr, "usage: go run ./scripts/commitcheck - (the message is on stdin)")
		os.Exit(2)
	}
	message, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	found := problems(string(message))
	for _, problem := range found {
		fmt.Println(problem)
	}
	if len(found) > 0 {
		os.Exit(1)
	}
}

// problems gives one line for each rule that the commit message breaks: the
// subject has the conventional form, no line is longer than 72 characters, no
// line is an attribution, and no line gives a test count.
func problems(message string) []string {
	var found []string
	lines := strings.Split(strings.TrimRight(message, " \n"), "\n")
	if !subject.MatchString(lines[0]) {
		found = append(found, fmt.Sprintf("the subject is not \"<type>: <what changes>\"; use one of the types %s", strings.ReplaceAll(types, "|", ", ")))
	}
	for i, line := range lines {
		if count := utf8.RuneCountInString(line); count > width {
			found = append(found, fmt.Sprintf("line %d has %d characters; the limit is %d", i+1, count, width))
		}
		if attribution.MatchString(line) {
			found = append(found, fmt.Sprintf("line %d is an attribution; remove it", i+1))
		}
		if testCount.MatchString(line) {
			found = append(found, fmt.Sprintf("line %d gives a test count; remove it", i+1))
		}
	}
	return found
}
