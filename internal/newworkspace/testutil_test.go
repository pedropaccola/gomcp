package newworkspace

import (
	"go/parser"
	"go/token"
	"go/types"
	"testing"
)

// parseCheckedGoFile is parseGoFile with an empty, non-nil TypesInfo:
// enough for IsTypeChecked to report true, never enough to resolve an
// object. A test needing real objects must load a real module instead.
func parseCheckedGoFile(tb testing.TB, absPath, src string) *Syntax {
	tb.Helper()
	fileSyntax := parseGoFile(tb, absPath, src)
	fileSyntax.TypesInfo = &types.Info{}
	return fileSyntax
}

// parseGoFile parses src as a standalone file and wires it into a
// Syntax keyed by absPath, failing tb on a parse error. The result
// carries no type information — the shape of an adhoc or external
// file.
func parseGoFile(tb testing.TB, absPath, src string) *Syntax {
	tb.Helper()
	fset := token.NewFileSet()
	astFile, err := parser.ParseFile(fset, absPath, src, parser.ParseComments)
	if err != nil {
		tb.Fatalf("parseGoFile(%s): %v", absPath, err)
	}
	return NewSyntax(absPath, astFile, fset, []byte(src), nil, nil)
}
