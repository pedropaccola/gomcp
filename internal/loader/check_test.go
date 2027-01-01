package loader

import (
	"context"
	"fmt"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/txtar"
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
-- m/b/export_test.go --
package b

const InTest = 1
-- m/a/a_test.go --
package a

import "m/b"

var _ = b.InTest
-- m/c/c_test.go --
package c

import "m/b"

var _ = b.InTest
`,
			want: []string{
				`type a/a_test.go:5:11: undefined: b.InTest`,
				`type c/c_test.go:5:11: undefined: InTest (a _test.go file of m/b declares it, and only the tests of that package can use it)`,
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
			want: []string{`list a/a.go:5:12: pattern nofile: no matching files found`},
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
			result, root := loadArchive(t, test.archive)
			if got := errorLines(result.LoadedPkgs, root); !slices.Equal(got, test.want) {
				t.Errorf("errors:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(test.want, "\n"))
			}
		})
	}
}

// TestLoadLeavesOutTestsThatItCannotCheck loads a Test file that adds a method
// to a generic type and also imports a package that depends on the tested one.
// The type checker can check neither order.
func TestLoadLeavesOutTestsThatItCannotCheck(t *testing.T) {
	result, root := loadArchive(t, `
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
	if got := errorLines(result.LoadedPkgs, root); !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
	for _, name := range []string{"a_test.go", "x_test.go"} {
		if result.AdhocFiles[filepath.Join(root, "a", name)] == nil {
			t.Errorf("%s is not an adhoc file", name)
		}
	}
}

// errorLines gives one sorted line for each error of pkgs, with the kind, the
// position below root, or else the package, and the message.
func errorLines(pkgs []*packages.Package, root string) []string {
	kinds := map[packages.ErrorKind]string{packages.ListError: "list", packages.ParseError: "parse", packages.TypeError: "type"}
	var lines []string
	for _, pkg := range pkgs {
		for _, err := range pkg.Errors {
			place := strings.TrimPrefix(err.Pos, root+string(filepath.Separator))
			if place == "" {
				place = pkg.PkgPath
			}
			lines = append(lines, fmt.Sprintf("%s %s: %s", kinds[err.Kind], place, err.Msg))
		}
	}
	slices.Sort(lines)
	return lines
}

// loadArchive loads the module in the folder "m" of a txtar archive, and gives
// its folder too. The module path is "m".
func loadArchive(tb testing.TB, archive string) (Result, string) {
	tb.Helper()
	dir := tb.TempDir()
	for _, file := range txtar.Parse([]byte(archive)).Files {
		writeFile(tb, filepath.Join(dir, file.Name), string(file.Data))
	}
	root := filepath.Join(dir, "m")
	result, err := Load(Config{Context: context.Background(), RootDir: root, Fset: token.NewFileSet()}, "./...")
	if err != nil {
		tb.Fatalf("Load: %v", err)
	}
	return result, root
}
