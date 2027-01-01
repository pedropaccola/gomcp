package loader

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// twoVersions has two modules that require different versions of x. The
// dependency d uses the low one, and y uses the high one. Only the module b
// requires y.
const twoVersions = `
-- w/go.mod --
module m
require x v1.0.0
require d v0.0.0
replace x => ../x1
replace d => ../d
-- w/a.go --
package m
import _ "d"
import "x"
var _ = x.T{Low: 1}
-- w/b/go.mod --
module b
require x v1.1.0
require y v0.0.0
replace x => ../../x2
replace y => ../../y
replace m => ../
-- w/b/b.go --
package b
import "x"
var _ = x.T{High: 1}
-- d/go.mod --
module d
require x v1.0.0
-- d/d.go --
package d
import "x"
var X x.T
-- x1/go.mod --
module x
-- x1/x.go --
package x
type T struct{ Low int }
-- x2/go.mod --
module x
-- x2/x.go --
package x
type T struct{ High int }
-- y/go.mod --
module y
require x v1.1.0
-- y/y.go --
package y
import "x"
var X x.T
`

func TestFindGoWork(t *testing.T) {
	dir := writeArchive(t, "-- go.work --\n-- a/a.go --\n")
	for value, want := range map[string]string{
		"":              filepath.Join(dir, "go.work"),
		"off":           "",
		"/other/a.work": "/other/a.work",
	} {
		t.Setenv("GOWORK", value)
		if got := findGoWork(filepath.Join(dir, "a")); got != want {
			t.Errorf("with GOWORK=%q, findGoWork = %q, want %q", value, got, want)
		}
	}
}

// TestLoadExternalLooksInEachModule has a go.work file that the go command
// refuses, because one go.mod file is wrong.
func TestLoadExternalLooksInEachModule(t *testing.T) {
	dir := writeArchive(t, twoVersions+"-- w/go.work --\ngo 1.24\nuse .\nuse ./b\nuse ./wrong\n-- w/wrong/go.mod --\nunknown\n")
	pkgs, err := loadFolder(t, filepath.Join(dir, "w")).LoadExternal(context.Background(), "x", "y")
	if err != nil {
		t.Fatalf("LoadExternal: %v", err)
	}
	for importPath, folder := range map[string]string{"x": "x2", "y": "y"} {
		if pkg := pkgs[importPath]; pkg == nil || pkg.DirPath != filepath.Join(dir, folder) {
			t.Errorf("package %s = %+v, want the one in %s", importPath, pkg, folder)
		}
	}
}

// TestLoadModules checks which modules a load type-checks, and how the packages
// of two modules see each other. The workspace root is the folder "w" of the
// archive.
func TestLoadModules(t *testing.T) {
	for _, test := range []struct {
		name, archive         string
		wantFiles, wantErrors []string
	}{
		{
			name: "replace directives in both directions, and a wrong go.mod file",
			archive: `
-- w/go.mod --
module m
replace b => ./b
replace wrong => ./wrong
-- w/a.go --
package m
import _ "b"
-- w/b/go.mod --
module b
-- w/b/b.go --
package b
-- w/c/go.mod --
module c
replace b => ../b
-- w/c/c.go --
package c
-- w/wrong/go.mod --
module wrong
unknown
-- w/wrong/wrong.go --
package wrong
-- w/alone/go.mod --
module alone
replace outside => ../../outside
-- w/alone/alone.go --
package alone
-- outside/go.mod --
module outside
replace m => ../w
-- outside/outside.go --
package outside
`,
			wantFiles: []string{
				"checked a.go: m in m",
				"checked b/b.go: b in b",
				"checked c/c.go: c in c",
				"unchecked alone/alone.go: alone in alone",
				"unchecked wrong/wrong.go: wrong in wrong",
			},
			wantErrors: []string{
				"list wrong: go list failed: err: exit status 1: stderr: go: errors parsing go.mod:\ngo.mod:2: unknown directive: unknown. Tell the user.",
				"type a.go:2:10: could not import b (module b provides package b and is replaced but not required; to add it:\n\tgo get b)",
			},
		},
		{
			name: "a root with only a go.work file",
			archive: `
-- w/go.work --
go 1.24
use ./a
use ./b
use ../outside
replace c => ./c
-- w/a/go.mod --
module a
-- w/a/a.go --
package a
import "b"
var _ string = b.B
-- w/b/go.mod --
module b
-- w/b/b.go --
package b
const B = 1
-- w/c/go.mod --
module c
-- w/c/c.go --
package c
-- w/alone/go.mod --
module alone
-- w/alone/alone.go --
package alone
-- outside/go.mod --
module outside
-- outside/outside.go --
package outside
`,
			wantFiles: []string{
				"checked a/a.go: a in a",
				"checked b/b.go: b in b",
				"checked c/c.go: c in c",
				"unchecked alone/alone.go: alone in alone",
			},
			wantErrors: []string{`type a/a.go:3:16: cannot use b.B (untyped int constant 1) as string value in variable declaration`},
		},
		{
			name: "a go.work file above the root, and a root below its module",
			archive: `
-- go.work --
go 1.24
use .
-- go.mod --
module m
-- outside.go --
package m
-- w/a/a.go --
package a
-- w/n/go.mod --
module n
replace m => ../..
-- w/n/n.go --
package n
`,
			wantFiles: []string{"checked a/a.go: m/w/a in m", "checked n/n.go: n in n"},
		},
		{
			name: "a go.work file with a missing folder and without the module of the root",
			archive: `
-- w/go.mod --
module m
-- w/a.go --
package m
-- w/go.work --
go 1.24
use ./b
use ./gone
-- w/b/go.mod --
module b
-- w/b/b.go --
package b
`,
			wantFiles:  []string{"checked a.go: m in m", "checked b/b.go: b in b"},
			wantErrors: []string{"list m: go list failed: -: go: cannot load module gone listed in go.work file: open gone/go.mod: no such file or directory. Tell the user."},
		},
		{
			name: "two import paths of one folder, also in a dependency and in XTest files",
			archive: `
-- w/go.mod --
module m
require local/thing v0.0.0
require dep v0.0.0
replace local/thing => ./thing
replace dep => ../dep
-- w/a/a.go --
package a
import "dep"
var Made = dep.Make()
-- w/a/x_test.go --
package a_test
import "local/thing"
import "m/a"
var _ thing.T = a.Made
-- w/thing/go.mod --
module other/thing
-- w/thing/thing.go --
package thing
type T struct{}
-- w/thing/x_test.go --
package thing_test
import "other/thing"
var _ string = thing.T{}
-- dep/go.mod --
module dep
require local/thing v0.0.0
-- dep/dep.go --
package dep
import "local/thing"
func Make() thing.T { return thing.T{} }
`,
			wantFiles: []string{
				"checked a/a.go: m/a in m",
				"checked a/x_test.go: m/a in m",
				"checked thing/thing.go: other/thing in other/thing",
				"checked thing/x_test.go: other/thing in other/thing",
			},
			wantErrors: []string{"type thing/x_test.go:3:16: cannot use thing.T{} (value of struct type thing.T) as string value in variable declaration"},
		},
		{
			name:       "the highest version of a dependency serves all the modules",
			archive:    twoVersions,
			wantFiles:  []string{"checked a.go: m in m", "checked b/b.go: b in b"},
			wantErrors: []string{"type a.go:4:13: unknown field Low in struct literal of type x.T"},
		},
		{
			name: "the highest version of a dependency that only other dependencies import",
			archive: twoVersions + `
-- w/a.go --
package m
import "d"
var _ = d.X.Low
-- w/b/b.go --
package b
import "y"
var _ = y.X.High
`,
			wantFiles:  []string{"checked a.go: m in m", "checked b/b.go: b in b"},
			wantErrors: []string{"type a.go:3:13: d.X.Low undefined (type x.T has no field or method Low)"},
		},
		{
			name: "a dependency uses a name that only the published version of a workspace package has",
			archive: `
-- w/go.mod --
module m
replace b => ./b
-- w/core/core.go --
package core
-- w/b/go.mod --
module b
require dep v0.0.0
require m v0.0.0
replace dep => ../../dep
replace m => ../../published
-- w/b/b.go --
package b
import "dep"
import "m/core"
var _ = dep.X
var _ core.Gone
-- dep/go.mod --
module dep
require m v0.0.0
-- dep/dep.go --
package dep
import "m/core"
var X core.Gone
-- published/go.mod --
module m
-- published/core/core.go --
package core
type Gone struct{}
`,
			wantFiles:  []string{"checked b/b.go: b in b", "checked core/core.go: m/core in m"},
			wantErrors: []string{"type b/b.go:5:12: undefined: core.Gone"},
		},
		{
			name: "the version in the workspace serves a module that requires another one",
			archive: `
-- w/go.mod --
module m
replace b => ./b
replace c => ./c
-- w/b/go.mod --
module b
-- w/b/b.go --
package b
const InWorkspace = 1
-- w/c/go.mod --
module c
require b v1.0.0
replace b => ../../published
-- w/c/c.go --
package c
import "b"
var _ string = b.InWorkspace
-- published/go.mod --
module b
-- published/b.go --
package b
`,
			wantFiles:  []string{"checked b/b.go: b in b", "checked c/c.go: c in c"},
			wantErrors: []string{"type c/c.go:3:16: cannot use b.InWorkspace (untyped int constant 1) as string value in variable declaration"},
		},
		{
			name: "an import cycle across modules",
			archive: `
-- w/go.mod --
module m
go 1.24
require b v0.0.0
replace b => ./b
-- w/a/a.go --
package a
import "b"
var A = b.B
-- w/b/go.mod --
module b
go 1.24
require m v0.0.0
replace m => ../
-- w/b/b.go --
package b
import "m/a"
var B = a.A
`,
			wantFiles: []string{"checked a/a.go: m/a in m", "checked b/b.go: b in b"},
			wantErrors: []string{
				"list b: import cycle not allowed: import stack: [b m/a b]",
				"list m/a: import cycle not allowed: import stack: [m/a b m/a]",
				"type b/b.go:2:8: could not import m/a (import cycle)",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := filepath.Join(writeArchive(t, test.archive), "w")
			pkgs := loadFolder(t, root).Packages
			if got := fileLines(t, pkgs, root); !slices.Equal(got, test.wantFiles) {
				t.Errorf("files:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(test.wantFiles, "\n"))
			}
			if got := errorLines(pkgs, root); !slices.Equal(got, test.wantErrors) {
				t.Errorf("errors:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(test.wantErrors, "\n"))
			}
		})
	}
}
