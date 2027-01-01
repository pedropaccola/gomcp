package loader

import (
	"context"
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/tools/txtar"
)

// recheckModules is twoVersions, with a dependency dep that imports the package
// core of the workspace.
const recheckModules = twoVersions + `
-- w/go.mod --
module m
go 1.24
require dep v0.0.0
require x v1.0.0
replace dep => ../dep
replace x => ../x1
replace m => ./
-- w/a.go --
package m
-- w/b/go.mod --
module b
go 1.24
require m v0.0.0
require dep v0.0.0
require x v1.1.0
require y v0.0.0
replace m => ../
replace dep => ../../dep
replace x => ../../x2
replace y => ../../y
-- dep/go.mod --
module dep
go 1.24
require m v0.0.0
-- dep/dep.go --
package dep
import "m/core"
func Make() core.T { return core.T{} }
`

// recheckContents gives the contents that each file can have. Each file can
// also be missing. The first ones have no error.
var recheckContents = map[string][]string{
	"core/core.go": {
		"package core\ntype T struct{}\nfunc (T) M() {}\ntype I interface{ M() }\ntype Box[V any] struct{ V V }\nvar Ints = Box[int]{}\n",
		"package core\ntype T struct{}\ntype I interface{ M() }\ntype Box[V any] struct{ V V }\nvar Ints = Box[string]{}\n",
		"package core\ntype T struct{ A int }\nfunc (T) M( {}\n",
		"package core\nimport \"m/top\"\ntype T = top.T\ntype I interface{ M() }\n",
		"//go:build ignore\n\npackage core\n",
	},
	"core/core_test.go": {
		"package core\nconst InTest = 1\nfunc (T) Extra() {}\n",
		"package core\nfunc (b Box[V]) Get() V { return b.V }\n",
		"package core\nimport \"m/mid\"\nfunc (T) Extra() {}\nvar _ string = mid.V\n",
		"package core\nimport \"m/mid\"\nfunc (b *Box[V]) Get() V { return b.V }\nvar _ = mid.V\n",
	},
	"core/x_test.go": {
		"package core_test\nimport \"m/core\"\nimport \"m/mid\"\nvar _ core.I = mid.V\n",
		"package core_test\nimport \"m/core\"\nvar _ string = core.InTest\nvar _ = core.Ints.Get()\nvar _ = core.T.Extra\n",
	},
	"mid/mid.go": {
		"package mid\nimport \"m/core\"\nvar V = core.T{}\n",
		"package mid\nimport \"m/core\"\nvar V interface{ Extra() } = core.T{}\nvar _ = core.InTest\n",
		"package mid\nimport \"x\"\nvar V = x.T{Low: 1}\n",
		"package mid\nimport \"none\"\nvar V = none.V\n",
	},
	"top/top.go": {
		"package top\nimport \"m/mid\"\ntype T struct{}\nfunc F() { mid.V.M() }\n",
		"package top\nimport \"m/mid\"\ntype T struct{}\nvar V string = mid.V\n",
		"package top\ntype T struct{}\n",
	},
	"top/top_test.go": {
		"package top\nimport \"m/core\"\nvar _ core.I = core.T{}\n",
		"package top\nimport \"m/core\"\nvar _ string = core.InTest\nvar _ interface{ Extra() } = core.T{}\nvar _ int = core.Ints.Get()\n",
		"package top\nimport \"testing\"\nfunc TestWrong(t int) { testing.Short() }\n",
	},
	"a/a.go": {
		"package a\nimport \"m/top\"\nvar V top.T\n",
		"package a\nimport \"dep\"\nvar V = dep.Make()\n",
	},
	"last/last.go": {
		"package last\nimport \"m/a\"\nvar _ = a.V\n",
		"package last\nimport \"m/a\"\nimport \"m/core\"\nvar _ core.T = a.V\nvar _ string = core.Ints\n",
	},
	"b/b.go": {
		"package b\nimport \"m/core\"\nvar _ core.I = core.T{}\n",
		"package b\nimport \"x\"\nvar _ = x.T{High: 1}\n",
		"package b\nimport \"y\"\nvar _ = y.X.High\n",
	},
}

// TestRecheckChecksEachFileOnce has a file that go/packages gives two times when
// the file is in the overlay.
func TestRecheckChecksEachFileOnce(t *testing.T) {
	root := writeArchive(t, "-- go.mod --\nmodule m\n-- a.go --\npackage m\n// #cgo WRONG: x\nimport \"C\"\nvar X int\n")
	for _, line := range resultLines(t, recheck(t, loadFolder(t, root), nil)) {
		if strings.Contains(line, "redeclared") {
			t.Errorf("unexpected diagnostic %q", line)
		}
	}
}

// TestRecheckDuringReads reads a snapshot while rechecks of it run at the same
// time. They read more of the packages that net/http imports. Only the race
// detector can see most of the faults.
func TestRecheckDuringReads(t *testing.T) {
	s, _ := loadRecheckModules(t)
	lastPath := filepath.Join(s.rootDir, "last", "last.go")
	s = recheck(t, s, map[string][]byte{lastPath: []byte("package last\nimport _ \"net/http\"\n")})
	want := resultLines(t, s)

	done := make(chan struct{})
	var reading sync.WaitGroup
	reading.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			if got := resultLines(t, s); !slices.Equal(got, want) {
				t.Errorf("result = %q, want %q", got, want)
			}
		}
	})
	var rechecks sync.WaitGroup
	for _, content := range recheckContents["core/core.go"] {
		rechecks.Go(func() {
			if _, err := s.Recheck(context.Background(), map[string][]byte{
				filepath.Join(s.rootDir, "core", "core.go"): []byte(content),
				lastPath: []byte("package last\nimport _ \"net/http\"\nimport _ \"net/url\"\nimport _ \"crypto/tls\"\n"),
			}); err != nil {
				t.Error(err)
			}
		})
	}
	rechecks.Wait()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Recheck(ctx, nil); err == nil {
		t.Error("Recheck with a cancelled context succeeded, want an error")
	}
	close(done)
	reading.Wait()
}

// TestRecheckGivesTheResultOfAFullCheck makes fixed edits, and then random
// edits with a fixed seed. After all of them, each snapshot must have the
// resultLines of a check of all the packages. Each use of a symbol must have
// the object of the declaration in the same snapshot.
func TestRecheckGivesTheResultOfAFullCheck(t *testing.T) {
	s, overlay := loadRecheckModules(t)
	random := rand.New(rand.NewSource(1))
	names := slices.Sorted(maps.Keys(recheckContents))
	type edit struct {
		name    string
		content int // the number in recheckContents, from 1; 0 deletes the file
	}
	edits := []edit{
		// A dependency loses a package of the workspace.
		{"a/a.go", 2}, {"core/core_test.go", 0}, {"core/x_test.go", 0}, {"core/core.go", 0}, {"core/core.go", 1},
		// A dependency gets another version.
		{"mid/mid.go", 3}, {"b/b.go", 2}, {"mid/mid.go", 1},
		// An edit does not affect a package with a diagnostic of the loader.
		{"core/core_test.go", 4}, {"last/last.go", 2},
	}
	for range 30 {
		name := names[random.Intn(len(names))]
		edits = append(edits, edit{name, random.Intn(len(recheckContents[name]) + 1)})
	}
	for step, edit := range edits {
		absPath := filepath.Join(s.rootDir, edit.name)
		overlay[absPath] = nil
		if edit.content > 0 {
			overlay[absPath] = []byte(recheckContents[edit.name][edit.content-1])
		}
		s = recheck(t, s, map[string][]byte{absPath: overlay[absPath]})

		s, overlay := s, maps.Clone(overlay)
		t.Run(fmt.Sprintf("%d %s %d", step, edit.name, edit.content), func(t *testing.T) {
			t.Parallel() // so it starts after the last edit
			full := recheck(t, &Snapshot{rootDir: s.rootDir, fileSet: token.NewFileSet(), recheckMu: &sync.Mutex{}}, overlay)
			got, want := resultLines(t, s), resultLines(t, full)
			if !slices.Equal(got, want) {
				t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			for _, file := range s.files {
				if file.TypesInfo == nil {
					continue
				}
				for ident, obj := range file.TypesInfo.Uses {
					switch origin := obj.(type) {
					case *types.PkgName:
						continue // Defs does not have it
					case *types.Func:
						obj = origin.Origin()
					case *types.Var:
						obj = origin.Origin()
					}
					declared := s.files[s.fileName(obj.Pos())]
					if declared != nil && (declared.TypesInfo == nil || !slices.Contains(slices.Collect(maps.Values(declared.TypesInfo.Defs)), obj)) {
						t.Errorf("%s in %s has the object of another snapshot", ident.Name, file.AbsPath)
					}
				}
			}
		})
	}
}

// TestRecheckKeepsContentThatChangesOnDisk changes one file on disk, and deletes
// another one. Then it makes an edit in another package.
func TestRecheckKeepsContentThatChangesOnDisk(t *testing.T) {
	root := writeArchive(t, `
-- go.mod --
module m
-- a/a.go --
package a
import "fmt"
var _ = fmt.Sprint
-- b/b.go --
package b
-- gone/gone.go --
package gone
`)
	first := loadFolder(t, root)
	writeFile(t, filepath.Join(root, "a", "a.go"), "package a\n")
	if err := os.Remove(filepath.Join(root, "gone", "gone.go")); err != nil {
		t.Fatal(err)
	}
	next := recheck(t, first, map[string][]byte{filepath.Join(root, "b", "b.go"): []byte("package b\nvar X int\n")})
	if got, want := resultLines(t, next), resultLines(t, first); !slices.Equal(got, want) {
		t.Errorf("result = %q, want %q", got, want)
	}
}

// TestRecheckKeepsOtherPackages checks which files a recheck keeps with their
// types. The changes are an archive, and an empty file is a deleted one.
func TestRecheckKeepsOtherPackages(t *testing.T) {
	root := writeArchive(t, `
-- go.mod --
module m
go 1.24
-- low/low.go --
package low
func F() int { return 1 }
-- low/low_test.go --
package low
-- mid/mid.go --
package mid
import "m/low"
var V = low.F()
-- top/top.go --
package top
import "m/mid"
var _ int = mid.V
-- tested/tested.go --
package tested
import "strings"
var Builder strings.Builder
-- tested/x_test.go --
package tested_test
import _ "m/low"
-- method/method.go --
package method
import "strings"
type T struct{ strings.Builder }
-- method/export_test.go --
package method
func (T) InTest() {}
-- usesmethod/a.go --
package usesmethod
import _ "m/method"
-- alone/alone.go --
package alone
-- alone/excluded.go --
//go:build ignore

package alone
`)
	first := loadFolder(t, root)
	for _, test := range []struct {
		name, changes string
		wantChecked   []string // the folders with a file that the recheck checks again
		wantErrors    []string
	}{
		{
			name:        "a type error in an indirect importer",
			changes:     "-- low/low.go --\npackage low\nfunc F() string { return \"\" }\n",
			wantChecked: []string{"low", "mid", "tested", "top"},
			wantErrors:  []string{"type top/top.go:3:13: cannot use mid.V (variable of type string) as int value in variable declaration"},
		},
		{
			name:        "an XTest file",
			changes:     "-- tested/x_test.go --\npackage tested_test\n",
			wantChecked: []string{"tested"},
		},
		{
			name:        "a type with a method in a Test file",
			changes:     "-- usesmethod/a.go --\npackage usesmethod\nimport \"m/method\"\nvar _ interface{ InTest() } = method.T{}\n",
			wantChecked: []string{"method", "usesmethod"},
			wantErrors:  []string{"type usesmethod/a.go:3:31: cannot use method.T{} (value of struct type method.T) as interface{InTest()} value in variable declaration: method.T does not implement interface{InTest()} (missing method InTest)"},
		},
		{
			name:        "a file that the build excludes",
			changes:     "-- alone/excluded.go --\n//go:build ignore\n\npackage other\n",
			wantChecked: nil,
		},
		{
			name:        "a type of a dependency, from a package that stays",
			changes:     "-- alone/alone.go --\npackage alone\nimport \"m/tested\"\nimport \"strings\"\nvar _ *strings.Builder = &tested.Builder\n",
			wantChecked: []string{"alone"},
		},
		{
			name:        "a deleted package",
			changes:     "-- mid/mid.go --\n",
			wantChecked: []string{"top"},
			wantErrors:  []string{"type top/top.go:2:8: could not import m/mid (build constraints exclude all Go files in " + root + "/mid)"},
		},
		{
			name:        "a package only in memory",
			changes:     "-- new/new.go --\npackage new\nvar _ int = \"s\"\n",
			wantChecked: []string{"new"},
			wantErrors:  []string{`type new/new.go:2:13: cannot use "s" (untyped string constant) as int value in variable declaration`},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			changes, undo := map[string][]byte{}, map[string][]byte{}
			for _, file := range txtar.Parse([]byte(test.changes)).Files {
				absPath := filepath.Join(root, file.Name)
				changes[absPath], undo[absPath] = file.Data, nil
				if len(file.Data) == 0 {
					changes[absPath] = nil
				}
				if old := first.files[absPath]; old != nil {
					undo[absPath] = old.Source
				}
			}
			next := recheck(t, first, changes)
			checked := map[string]bool{}
			for absPath, file := range next.files {
				if file != first.files[absPath] && file.TypesInfo != nil {
					relPath, _ := filepath.Rel(root, filepath.Dir(absPath))
					checked[relPath] = true
				}
			}
			if got := slices.Sorted(maps.Keys(checked)); !slices.Equal(got, test.wantChecked) {
				t.Errorf("checked again = %q, want %q", got, test.wantChecked)
			}
			if got := errorLines(next.Packages, root); !slices.Equal(got, test.wantErrors) {
				t.Errorf("errors = %q, want %q", got, test.wantErrors)
			}
			if got := errorLines(recheck(t, next, undo).Packages, root); len(got) > 0 {
				t.Errorf("errors after the undo = %q, want none", got)
			}
			if got := errorLines(first.Packages, root); len(got) > 0 {
				t.Errorf("errors of the first snapshot = %q, want none", got)
			}
		})
	}
}

// TestRecheckSeesChangedGoMod removes the dependencies from the go.mod file on
// disk. Then it gives the file a language version with generic types.
func TestRecheckSeesChangedGoMod(t *testing.T) {
	root := filepath.Join(writeArchive(t, twoVersions+"-- w/generic/a.go --\npackage generic\ntype T[V any] struct{}\n"), "w")
	s := loadFolder(t, root)
	for _, content := range []string{"module m\n", "module m\ngo 1.24\n"} {
		writeFile(t, filepath.Join(root, "go.mod"), content)
		s = recheck(t, s, nil)
		if got, want := resultLines(t, s), resultLines(t, loadFolder(t, root)); !slices.Equal(got, want) {
			t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// loadRecheckModules gives a snapshot of recheckModules with the first content
// of each file of recheckContents, and these contents by absolute path.
func loadRecheckModules(t *testing.T) (*Snapshot, map[string][]byte) {
	root := filepath.Join(writeArchive(t, recheckModules), "w")
	overlay := map[string][]byte{}
	for name, contents := range recheckContents {
		overlay[filepath.Join(root, name)] = []byte(contents[0])
	}
	return recheck(t, loadFolder(t, root), overlay), overlay
}

// resultLines gives a line for each file and each diagnostic of s, and for each
// object whose type implements the interface I of m/core.
func resultLines(tb testing.TB, s *Snapshot) []string {
	tb.Helper()
	lines := slices.Concat(fileLines(tb, s.Packages, s.rootDir), errorLines(s.Packages, s.rootDir))
	core := s.workspaceByFolder[filepath.Join(s.rootDir, "core")]
	if core == nil || core.types.Scope().Lookup("I") == nil {
		return lines
	}
	iface := core.types.Scope().Lookup("I").Type().Underlying().(*types.Interface)
	var implementors []string
	for _, file := range s.files {
		if file.TypesInfo == nil {
			continue
		}
		for _, obj := range file.TypesInfo.Defs {
			if obj != nil && types.Implements(obj.Type(), iface) {
				implementors = append(implementors, "implements I: "+obj.String())
			}
		}
	}
	slices.Sort(implementors)
	return append(lines, implementors...)
}
