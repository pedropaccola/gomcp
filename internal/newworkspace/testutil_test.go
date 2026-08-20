package newworkspace

import (
	"go/parser"
	"go/token"
	"testing"
)

// parseGoFile parses src as a standalone file and wires it into a
// FileNode keyed by absPath, failing tb on a parse error.
func parseGoFile(tb testing.TB, absPath, src string) *Syntax {
	tb.Helper()
	fset := token.NewFileSet()
	astFile, err := parser.ParseFile(fset, absPath, src, parser.ParseComments)
	if err != nil {
		tb.Fatalf("parseGoFile(%s): %v", absPath, err)
	}
	return NewSyntax(absPath, astFile, fset, []byte(src), nil)
}
