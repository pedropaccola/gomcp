package loader

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestLoadErrors gives the errors of a module. A case for code that is correct
// has one wrong declaration in each file that Load must check.
func TestLoadErrors(t *testing.T) {
	t.Setenv("CGO_ENABLED", "1")
	const goMod = "-- m/go.mod --\nmodule m\n\ngo 1.24\n"
	for _, test := range []struct {
		name, archive string
		want          []string
	}{
		{
			name: "a package with only _test.go files",
			archive: goMod + `
-- m/a/a_test.go --
package a

var inTest int = "s"
-- m/a/x_test.go --
package a_test

var inXTest int = "s"
`,
			want: []string{
				`type a/a_test.go:3:18: cannot use "s" (untyped string constant) as int value in variable declaration`,
				`type a/x_test.go:3:19: cannot use "s" (untyped string constant) as int value in variable declaration`,
			},
		},
		{
			name: "a command in a folder with the suffix of a test binary",
			archive: goMod + `
-- m/tool.test/main.go --
package main

func main() {}

var inCommand int = "s"
`,
			want: []string{`type tool.test/main.go:5:21: cannot use "s" (untyped string constant) as int value in variable declaration`},
		},
		{
			name: "an XTest package uses a name of a Test file",
			archive: goMod + `
-- m/a/a.go --
package a
-- m/a/export_test.go --
package a

const InTest = 1
-- m/a/x_test.go --
package a_test

import "m/a"

var _ string = a.InTest
`,
			want: []string{`type a/x_test.go:5:16: cannot use a.InTest (untyped int constant 1) as string value in variable declaration`},
		},
		{
			name: "only the tests of a package can use the names of its Test files",
			archive: goMod + `
-- m/b/b.go --
package b

type T struct{}
-- m/b/export_test.go --
package b

const InTest = 1

func (T) Method() {}
-- m/a/a_test.go --
package a

import "m/b"

var _ = b.InTest
-- m/c/c_test.go --
package c

import "m/b"

var _, _ = b.InTest, b.T.Method
`,
			want: []string{
				`type a/a_test.go:5:11: undefined: b.InTest`,
				`type c/c_test.go:5:14: undefined: b.InTest`,
				`type c/c_test.go:5:26: undefined: Method (a _test.go file of m/b declares it, and only the tests of that package can use it)`,
			},
		},
		{
			name: "the tests of two packages import the other package",
			archive: goMod + `
-- m/a/a.go --
package a

const A = 1
-- m/a/a_test.go --
package a

import "m/b"

var _ string = b.B
-- m/b/b.go --
package b

const B = 1
-- m/b/b_test.go --
package b

import "m/a"

var _ string = a.A
`,
			want: []string{
				`type a/a_test.go:5:16: cannot use b.B (untyped int constant 1) as string value in variable declaration`,
				`type b/b_test.go:5:16: cannot use a.A (untyped int constant 1) as string value in variable declaration`,
			},
		},
		{
			name: "a Test file adds a method to an instantiated generic type",
			archive: goMod + `
-- m/a/a.go --
package a

type Box[T any] struct{ v T }

func (b Box[T]) Get() T { return b.v }

var ints = Box[int]{}

var _ = ints.Get()
-- m/a/a_test.go --
package a

func (b *Box[T]) Extra() T { return b.v }

var _ string = ints.Extra()
`,
			want: []string{`type a/a_test.go:5:16: cannot use ints.Extra() (value of type int) as string value in variable declaration`},
		},
		{
			name: "a Test file adds a method to a generic type through an alias",
			archive: goMod + `
-- m/a/a.go --
package a

type Box[T any] struct{ v T }

type Alias = Box

var X = Box[int]{}
-- m/a/a_test.go --
package a

func (b Alias) M() {}

var _ = X.M
-- m/b/b.go --
package b

type Box[T any] struct{ v T }

var X = Box[int]{}
-- m/b/b_test.go --
package b

type Alias = Box

func (b Alias) M() {}

var _ = X.M
`,
			want: []string{
				`type a/a.go:5:14: cannot use generic type Box[T any] without instantiation`,
				`type b/b_test.go:3:14: cannot use generic type Box[T any] without instantiation`,
			},
		},
		{
			name: "a Test file declares a name that a normal file imports",
			archive: goMod + `
-- m/a/a.go --
package a

import "strings"

var _ = strings.ToUpper
-- m/a/a_test.go --
package a

func strings() {}
-- m/b/b.go --
package b

import "C"
-- m/b/b_test.go --
package b

func C() {}
`,
			want: []string{`type a/a_test.go:3:6: strings already declared through an import in a.go`},
		},
		{
			name: "a generic type of a Test file does not change the check of a normal file",
			archive: goMod + `
-- m/a/a.go --
package a

var _ = max(1, 2)
-- m/a/a_test.go --
package a

type box[T any] struct{}

func (box[T]) get() {}

func max(string) {}

var _ int = "s"
`,
			want: []string{`type a/a_test.go:9:13: cannot use "s" (untyped string constant) as int value in variable declaration`},
		},
		{
			name: "functions with no body",
			archive: goMod + `
-- m/a/a.go --
package a

import _ "unsafe"

func F() int

func Generic[T any]()

func init()

func _() int

//go:linkname linked runtime.linked
func linked()
-- m/a/x_test.go --
package a_test

func inTest()
-- m/assembly/a.go --
package assembly

func F() int
-- m/assembly/a.s --
-- m/cgo/a.go --
package cgo

import "C"

func F() int
-- m/wasm/a.go --
package wasm

//go:wasmimport module name
func F() int32
-- m/syntax/a.go --
package syntax

func F() int

func {
`,
			want: []string{
				"parse syntax/a.go:5:6: expected 'IDENT', found '{'",
				"parse syntax/a.go:5:8: expected '(', found 'EOF'",
				"parse syntax/a.go:5:8: expected ')', found 'EOF'",
				"parse syntax/a.go:5:8: expected ';', found 'EOF'",
				"type a/a.go:5:6: missing function body",
				"type a/a.go:7:6: generic function is missing function body",
				"type a/a.go:9:6: func init must have a body",
				"type a/x_test.go:3:6: missing function body",
			},
		},
		{
			name: "an import cycle",
			archive: goMod + `
-- m/a/a.go --
package a

import "m/b"

var A = b.B
-- m/b/b.go --
package b

import "m/a"

var B = a.A
`,
			want: []string{
				`list m/a: import cycle not allowed: import stack: [m/a m/b m/a]`,
				`type b/b.go:3:8: could not import m/a (import cycle)`,
			},
		},
		{
			name: "a package that uses cgo",
			archive: goMod + `
-- m/c/c.go --
package c

// int one(void) { return 1; }
import "C"

func One() int { return int(C.one()) }

var _ string = One()
-- m/a/a.go --
package a

import "m/c"

var _ string = c.One()
`,
			want: []string{
				`type a/a.go:5:16: cannot use c.One() (value of type int) as string value in variable declaration`,
				`type c/c.go:8:16: cannot use One() (value of type int) as string value in variable declaration`,
			},
		},
		{
			name: "one error for each problem that two steps report",
			archive: goMod + `
-- m/cycle/a.go --
package cycle

var A = B
var B = A
-- m/cycle/a_test.go --
package cycle
-- m/syntax/a.go --
package syntax

import "fmt
`,
			want: []string{
				"parse syntax/a.go:3:8: string literal not terminated",
				"type cycle/a.go:3:5: \tA refers to B",
				"type cycle/a.go:3:5: initialization cycle for A",
				"type cycle/a.go:4:5: \tB refers to A",
				"type syntax/a.go:3:8: invalid import path (invalid syntax)",
			},
		},
		{
			name: "a go:embed pattern that matches no file",
			archive: goMod + `
-- m/a/a.go --
package a

import _ "embed"

//go:embed nofile
var _ string
`,
			want: []string{`list m/a: pattern nofile: no matching files found`},
		},
		{
			name: "one error of go list for a package, its Test files and its XTest package",
			archive: goMod + `
-- m/a/internal/i/i.go --
package i
-- m/b/b.go --
package b

import _ "m/a/internal/i"
-- m/b/b_test.go --
package b

import _ "m/a/internal/i"
-- m/b/x_test.go --
package b_test

import _ "m/a/internal/i"
`,
			want: []string{`list m/b: use of internal package m/a/internal/i not allowed`},
		},
		{
			name: "a //line directive does not move an error",
			archive: goMod + `
-- m/a/a.go --
package a

//line a.y:100
var _ int = "s"
-- m/b/b.go --
package b

//line b.y:100
var _ = )
`,
			want: []string{
				"parse b/b.go:4:11: expected ';', found 'EOF'",
				"parse b/b.go:4:9: expected operand, found ')'",
				`type a/a.go:4:13: cannot use "s" (untyped string constant) as int value in variable declaration`,
			},
		},
		{
			name: "a package gets no error of a package that imports it",
			archive: goMod + `
-- m/a/a.go --
package a

func F() {}
-- m/b/b_test.go --
package b

import . "m/a"

func F() {}
`,
			want: []string{
				"type b/b_test.go:3:8: \"m/a\" imported and not used",
				"type b/b_test.go:5:6: F already declared through dot-import of package a (\"m/a\")",
			},
		},
		{
			name: "a Test file with a method on a generic type hides its names from other packages",
			archive: goMod + `
-- m/a/a.go --
package a

type Box[T any] struct{}
-- m/a/a_test.go --
package a

type Helper struct{}

func (Box[T]) Method() {}
-- m/b/b.go --
package b

import . "m/a"

type Helper Box[int]
`,
		},
		{
			name: "a type from one of two packages with the same name",
			archive: goMod + `
-- m/a/a.go --
package a

import "m/b"

var _ string = b.V
-- m/b/b.go --
package b

import (
	"m/x/same"
	other "m/y/same"
)

var V same.T
var _ other.T
-- m/x/same/a.go --
package same

type T struct{}
-- m/y/same/a.go --
package same

type T struct{}
`,
			want: []string{`type a/a.go:5:16: cannot use b.V (variable of struct type "m/x/same".T) as string value in variable declaration`},
		},
		{
			name: "a package that go list does not find",
			archive: goMod + `
-- m/a/a.go --
package a

import "example.com/none"

var _ = none.X
`,
			want: []string{"type a/a.go:3:8: could not import example.com/none (no required module provides package example.com/none; to add it:\n\tgo get example.com/none)"},
		},
		{
			name: "a dependency imports a package of the workspace",
			archive: `
-- m/go.mod --
module m

go 1.24

require dep v0.0.0

replace dep => ../dep

replace m => ../m
-- m/core/core.go --
package core

type T struct{}
-- m/a/a.go --
package a

import (
	"dep"
	"m/core"
)

var _ core.T = dep.Make()
var _ string = dep.Make()
-- dep/go.mod --
module dep

go 1.24

require m v0.0.0
-- dep/dep.go --
package dep

import "m/core"

func Make() core.T { return core.T{} }
`,
			want: []string{`type a/a.go:9:16: cannot use dep.Make() (value of struct type core.T) as string value in variable declaration`},
		},
		{
			name: "a dependency that does not compile",
			archive: `
-- m/go.mod --
module m

go 1.24

require dep v0.0.0

replace dep => ../dep
-- m/a/a.go --
package a

import "dep"

var _ = dep.X
-- dep/go.mod --
module dep

go 1.24
-- dep/dep.go --
package dep

var X int = "s"
`,
			want: []string{"type a/a.go:3:8: could not import dep (the dependency does not compile: # dep\n../dep/dep.go:3:13: cannot use \"s\" (untyped string constant) as int value in variable declaration. Tell the user.)"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			pkgs, root := loadArchive(t, test.archive)
			if got := errorLines(pkgs, root); !slices.Equal(got, test.want) {
				t.Errorf("errors:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(test.want, "\n"))
			}
		})
	}
}

// TestLoadLeavesOutTestsThatItCannotCheck loads a Test file that adds a method
// to a generic type and also imports a package that depends on the tested one.
// The type checker can check neither order.
func TestLoadLeavesOutTestsThatItCannotCheck(t *testing.T) {
	pkgs, root := loadArchive(t, `
-- m/go.mod --
module m

go 1.24
-- m/a/a.go --
package a

type Box[T any] struct{ v T }

var _ = Box[int]{}
-- m/a/a_test.go --
package a

import "m/b"

func (b Box[T]) Extra() T { return b.v }

var _ = b.B
-- m/a/x_test.go --
package a_test
-- m/b/b.go --
package b

import "m/a"

var B = a.Box[int]{}
`)
	want := []string{
		"list m/a: import cycle not allowed in test: import stack: [m/a m/b m/a]",
		"list m/a: the loader does not type-check the _test.go files of this package. " +
			"They declare a method on Box, which is a generic type or an alias, and import a package that depends on this package. " +
			"Remove the import, or move the method to a file that is not a _test.go file.",
	}
	if got := errorLines(pkgs, root); !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
	wantFiles := []string{
		"checked a/a.go: m/a in m",
		"checked b/b.go: m/b in m",
		"unchecked a/a_test.go: m/a in m",
		"unchecked a/x_test.go: m/a in m",
	}
	if got := fileLines(t, pkgs, root); !slices.Equal(got, wantFiles) {
		t.Errorf("files = %q, want %q", got, wantFiles)
	}
}

// errorLines gives one sorted line for each diagnostic of pkgs, with the kind,
// the position below root, or else the package, and the message.
func errorLines(pkgs map[string]*Package, root string) []string {
	var lines []string
	for _, pkg := range pkgs {
		for _, diag := range pkg.Diagnostics {
			lines = append(lines, fmt.Sprintf("%s %s: %s", diag.Kind, pkg.ImportPath, diag.Msg))
		}
		for _, file := range pkg.Files {
			for _, diag := range file.Diagnostics {
				place := strings.TrimPrefix(file.FileSet.PositionFor(diag.Pos, false).String(), root+string(filepath.Separator))
				lines = append(lines, fmt.Sprintf("%s %s: %s", diag.Kind, place, diag.Msg))
			}
		}
	}
	slices.Sort(lines)
	return lines
}

// loadArchive loads the module in the folder "m" of a txtar archive, and gives
// its folder too. The module path is "m".
func loadArchive(tb testing.TB, archive string) (map[string]*Package, string) {
	tb.Helper()
	root := filepath.Join(writeArchive(tb, archive), "m")
	return loadFolder(tb, root).Packages, root
}
