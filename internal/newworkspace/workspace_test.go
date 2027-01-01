package newworkspace

import (
	"context"
	"encoding/json"
	"errors"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pedropaccola/gomcp/internal/loader"
	"github.com/pedropaccola/gomcp/internal/newmodel"
)

func TestBelongsToLoadedModule(t *testing.T) {
	w := NewWorkspace("/root")
	w.internalPkgs["internal/foo"] = &Package{Package: &loader.Package{ModulePath: "internal"}}
	w.externalPkgs["golang.org/x/mod/modfile"] = &Package{Package: &loader.Package{ModulePath: "golang.org/x/mod"}}

	tests := []struct {
		importPath string
		want       bool
	}{
		{"internal", true},                  // exact module path match
		{"internal/foo", true},              // package within the module
		{"internal/missing", true},          // still within the module boundary
		{"internalfoo", false},              // no "/" boundary: must not match
		{"golang.org/x/mod", true},          // exact match on an external module
		{"golang.org/x/mod/modfile2", true}, // still under the boundary
		{"golang.org/x/modfoo", false},      // no boundary: must not match
		{"fmt", false},                      // unrelated, unloaded
	}
	for _, tt := range tests {
		if got := w.belongsToLoadedModule(tt.importPath); got != tt.want {
			t.Errorf("belongsToLoadedModule(%q) = %v, want %v", tt.importPath, got, tt.want)
		}
	}
}

// TestEmptyResultsSerializeAsArrays pins that every workspace result
// crossing to the wire is an empty array, never null.
func TestEmptyResultsSerializeAsArrays(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module niltest\n\ngo 1.23\n")
	if err := os.MkdirAll(filepath.Join(dir, "p"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "p", "p.go"), "package p\n\ntype T struct{}\n\ntype Iface interface{ M() }\n")

	w := NewWorkspace(dir)
	if _, err := w.Rebuild(context.Background()); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}

	check := func(name string, v any) {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(b) == "null" {
			t.Errorf("%s marshalled as null, want []", name)
		}
	}

	noMatch, _ := w.FindSymbolsMatching("zzzNoSuchThing")
	check("FindSymbolsMatching", noMatch)
	noRefs, err := w.FindReferences("niltest/p/p.go:T")
	if err != nil {
		t.Fatal(err)
	}
	check("FindReferences", noRefs)
	_, noMethods, err := w.FindMethods("niltest/p/p.go:T")
	if err != nil {
		t.Fatal(err)
	}
	check("FindMethods", noMethods)
	_, noImpls, err := w.FindImplementors("niltest/p/p.go:Iface")
	if err != nil {
		t.Fatal(err)
	}
	check("FindImplementors", noImpls)
	check("Diagnostics", w.Diagnostics())
	check("ResolveModules", w.ResolveModules())
	check("ResolvePackages", NewWorkspace(dir).ResolvePackages())
	check("ResolveFiles", w.ResolveFiles(context.Background(), nil))
}

// TestFindAcrossModules looks in the module app for the uses and the
// implementors of an interface of the module other/thing. In the case
// "replace", app imports it by a path that the go.mod file of other/thing does
// not have.
func TestFindAcrossModules(t *testing.T) {
	const appMod = "module app\n\ngo 1.24\n"
	for _, test := range []struct{ name, imported, goMod, goWork string }{
		{
			name:     "replace",
			imported: "local/thing",
			goMod:    appMod + "\nrequire local/thing v0.0.0\n\nreplace local/thing => ROOT/thing\n", // an absolute path
		},
		{
			name:     "go.work",
			imported: "other/thing",
			goMod:    appMod,
			goWork:   "go 1.24\n\nuse .\n\nuse ./thing\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "thing"), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dir, "go.mod"), strings.ReplaceAll(test.goMod, "ROOT", dir))
			if test.goWork != "" {
				writeFile(t, filepath.Join(dir, "go.work"), test.goWork)
			}
			writeFile(t, filepath.Join(dir, "app.go"),
				"package app\n\nimport \""+test.imported+"\"\n\n"+
					"type Impl struct{}\n\nfunc (Impl) Do(thing.Arg) {}\n\nvar _ thing.Doer = Impl{}\n")
			writeFile(t, filepath.Join(dir, "thing", "go.mod"), "module other/thing\n\ngo 1.24\n")
			writeFile(t, filepath.Join(dir, "thing", "thing.go"),
				"package thing\n\ntype Arg struct{}\n\ntype Doer interface{ Do(Arg) }\n")

			w := NewWorkspace(dir)
			if _, err := w.Rebuild(context.Background()); err != nil {
				t.Fatalf("Rebuild: %v", err)
			}
			const doer = "other/thing/thing.go:Doer"
			references, err := w.FindReferences(doer)
			if err != nil {
				t.Fatal(err)
			}
			if len(references) != 1 || references[0].Target != "app/app.go:_" {
				t.Errorf("FindReferences = %+v, want app/app.go:_", references)
			}
			_, implementors, err := w.FindImplementors(doer)
			if err != nil {
				t.Fatal(err)
			}
			if len(implementors) != 1 || implementors[0].Target != "app/app.go:Impl" {
				t.Errorf("FindImplementors = %+v, want app/app.go:Impl", implementors)
			}

			// The import path of the replace directive is not a target. It
			// must not give the same files a second time.
			if files := w.ResolveFiles(context.Background(), []string{"local/thing"}); len(files) != 1 || files[0].Error == "" {
				t.Errorf("ResolveFiles(local/thing) = %+v, want an error entry", files)
			}
		})
	}
}

// TestFindImplementors exercises the real loader: satisfaction is a
// go/types computation over method sets, not something a hand-built
// fixture can stand in for.
func TestFindImplementors(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "p"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "go.mod"), "module impltest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(dir, "p", "p.go"),
		"package p\n\n"+
			"type Reader interface{ Read() int }\n\n"+
			"type ByValue struct{}\n\n"+
			"func (v ByValue) Read() int { return 1 }\n\n"+
			"type ByPointer struct{}\n\n"+
			"func (p *ByPointer) Read() int { return 2 }\n\n"+
			"type Box[T any] struct{ v T }\n\n"+
			"func (b *Box[T]) Read() int { return 3 }\n\n"+
			"type Alias = ByValue\n\n"+
			"type AliasOfReader = Reader\n\n"+
			"type ReadCloser interface {\n\tRead() int\n\tClose() error\n}\n\n"+
			"type LiteralAlias = interface{ Read() int }\n\n"+
			"type NotReader struct{}\n\n"+
			"type Any interface{}\n")
	writeFile(t, filepath.Join(dir, "p", "ignored.go"),
		"//go:build ignore\n\npackage p\n\n"+
			"type UncheckedReader struct{}\n\n"+
			"func (a UncheckedReader) Read() int { return 4 }\n")

	w := NewWorkspace(dir)
	if _, err := w.Rebuild(context.Background()); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}

	const readerTarget = "impltest/p/p.go:Reader"

	foundFor := func(t *testing.T, target string) (string, map[string]bool) {
		t.Helper()
		resolved, got, err := w.FindImplementors(target)
		if err != nil {
			t.Fatalf("FindImplementors(%s): %v", target, err)
		}
		found := make(map[string]bool, len(got))
		for _, e := range got {
			found[e.Target] = true
		}
		return resolved, found
	}

	t.Run("value, pointer, generic, alias and interface implementors", func(t *testing.T) {
		resolved, found := foundFor(t, readerTarget)
		if resolved != readerTarget {
			t.Errorf("resolved = %q, want %q", resolved, readerTarget)
		}
		for _, want := range []string{
			"impltest/p/p.go:ByValue",       // value receiver
			"impltest/p/p.go:ByPointer",     // pointer receiver only
			"impltest/p/p.go:Box",           // generic, via its pointer form
			"impltest/p/p.go:Alias",         // another name for ByValue
			"impltest/p/p.go:ReadCloser",    // a superset interface
			"impltest/p/p.go:AliasOfReader", // another name for the target
		} {
			if !found[want] {
				t.Errorf("missing %q from %v", want, found)
			}
		}
		if found[readerTarget] {
			t.Error("the target reported as its own implementor")
		}
		if found["impltest/p/p.go:NotReader"] {
			t.Error("NotReader reported")
		}
		if found["impltest/p/p.go:Any"] {
			t.Error("the empty interface reported")
		}
		// Never type-checked, so it has no object to test.
		if found["impltest/p/ignored.go:UncheckedReader"] {
			t.Error("unchecked UncheckedReader reported")
		}
	})

	t.Run("querying an alias of the target excludes both names", func(t *testing.T) {
		resolved, found := foundFor(t, "impltest/p/p.go:AliasOfReader")
		if resolved != readerTarget {
			t.Errorf("resolved = %q, want %q", resolved, readerTarget)
		}
		if found["impltest/p/p.go:AliasOfReader"] {
			t.Error("the queried alias reported as its own implementor")
		}
		if found[readerTarget] {
			t.Error("the resolved interface reported as an implementor")
		}
		if !found["impltest/p/p.go:ByValue"] {
			t.Error("ByValue missing when querying through the alias")
		}
	})

	t.Run("an alias of an interface literal resolves", func(t *testing.T) {
		// No named declaration behind it, so nothing to echo.
		resolved, found := foundFor(t, "impltest/p/p.go:LiteralAlias")
		if resolved != "" {
			t.Errorf("resolved = %q, want empty", resolved)
		}
		if !found["impltest/p/p.go:ByValue"] || !found["impltest/p/p.go:ByPointer"] {
			t.Errorf("implementors missing from %v", found)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		for _, tt := range []struct {
			name   string
			target string
			want   error
		}{
			{"empty interface", "impltest/p/p.go:Any", ErrInvalidSymbol},
			{"non-interface type", "impltest/p/p.go:ByValue", ErrInvalidSymbol},
			{"non-type symbol", "impltest/p/p.go:ByValue.Read", ErrInvalidSymbol},
			{"unchecked target", "impltest/p/ignored.go:UncheckedReader", ErrNotTypeChecked},
			{"non-symbol target", "impltest/p", ErrSymbolNotFound},
			{"external target", "io/io.go:Reader", ErrPkgNotFound},
		} {
			t.Run(tt.name, func(t *testing.T) {
				if _, _, err := w.FindImplementors(tt.target); !errors.Is(err, tt.want) {
					t.Errorf("err = %v, want %v", err, tt.want)
				}
			})
		}
	})
}

// TestFindMethods exercises the real loader: method sets and alias
// resolution are go/types facts, and object identity only holds within
// one load.
func TestFindMethods(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "core"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "go.mod"), "module methtest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(dir, "core", "core.go"),
		"package core\n\n"+
			"type Base struct{}\n\n"+
			"func (b *Base) PointerMethod() string { return \"p\" }\n\n"+
			"func (b Base) ValueMethod() string { return \"v\" }\n\n"+
			"type Alias = Base\n\n"+
			"func (a *Alias) ViaAlias() string { return \"a\" }\n\n"+
			"type Other struct{}\n\n"+
			"func (o *Other) OtherMethod() {}\n\n"+
			"type Wrapper struct{ Base }\n\n"+
			"type Iface interface{ M() }\n\n"+
			"type MyIface Iface\n\n"+
			"type Num = int\n\n"+
			"type Box[T any] struct{ v T }\n\n"+
			"func (b *Box[T]) Get() T { return b.v }\n\n"+
			"type IntBox = Box[int]\n")
	writeFile(t, filepath.Join(dir, "core", "more.go"),
		"package core\n\nfunc (b *Base) OtherFileMethod() string { return \"o\" }\n")
	writeFile(t, filepath.Join(dir, "core", "ignored.go"),
		"//go:build ignore\n\npackage core\n\n"+
			"type UncheckedType struct{}\n\n"+
			"func (a *UncheckedType) UncheckedOwn() {}\n\n"+
			"func (b *Base) UncheckedMethod() {}\n")

	w := NewWorkspace(dir)
	if _, err := w.Rebuild(context.Background()); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}

	const baseTarget = "methtest/core/core.go:Base"

	targetsOf := func(t *testing.T, entries []newmodel.SymbolEntryShort) map[string]bool {
		t.Helper()
		found := make(map[string]bool, len(entries))
		for _, e := range entries {
			found[e.Target] = true
		}
		return found
	}

	t.Run("declared methods across every file of the package", func(t *testing.T) {
		resolved, got, err := w.FindMethods(baseTarget)
		if err != nil {
			t.Fatalf("FindMethods: %v", err)
		}
		if resolved != baseTarget {
			t.Errorf("resolved = %q, want %q", resolved, baseTarget)
		}
		found := targetsOf(t, got)
		for _, want := range []string{
			"methtest/core/core.go:Base.PointerMethod",
			"methtest/core/core.go:Base.ValueMethod",
			"methtest/core/more.go:Base.OtherFileMethod",
		} {
			if !found[want] {
				t.Errorf("missing %q from %+v", want, got)
			}
		}
		if found["methtest/core/core.go:Other.OtherMethod"] {
			t.Error("another type's method reported")
		}
		// Its file is not type-checked, so it is invisible.
		if found["methtest/core/ignored.go:Base.UncheckedMethod"] {
			t.Error("method of an unchecked file reported")
		}
		if len(got) != 4 {
			t.Errorf("got %d methods, want exactly 4: %+v", len(got), got)
		}
	})

	t.Run("a method written against an alias receiver belongs to the defined type", func(t *testing.T) {
		_, got, err := w.FindMethods(baseTarget)
		if err != nil {
			t.Fatalf("FindMethods: %v", err)
		}
		// Its Target.SymbolRecv is the literal "Alias": a receiver-name scan
		// would miss it, object identity does not.
		if !targetsOf(t, got)["methtest/core/core.go:Alias.ViaAlias"] {
			t.Errorf("ViaAlias missing from %+v", got)
		}
	})

	t.Run("querying the alias answers as the defined type", func(t *testing.T) {
		resolved, got, err := w.FindMethods("methtest/core/core.go:Alias")
		if err != nil {
			t.Fatalf("FindMethods: %v", err)
		}
		if resolved != baseTarget {
			t.Errorf("resolved = %q, want %q", resolved, baseTarget)
		}
		_, viaBase, err := w.FindMethods(baseTarget)
		if err != nil {
			t.Fatalf("FindMethods(base): %v", err)
		}
		if len(got) != len(viaBase) {
			t.Fatalf("alias returned %d methods, defined type returned %d", len(got), len(viaBase))
		}
		viaAlias := targetsOf(t, got)
		for target := range targetsOf(t, viaBase) {
			if !viaAlias[target] {
				t.Errorf("alias result missing %q", target)
			}
		}
	})

	t.Run("promoted methods excluded, found on the embedded type", func(t *testing.T) {
		_, got, err := w.FindMethods("methtest/core/core.go:Wrapper")
		if err != nil {
			t.Fatalf("FindMethods: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("Wrapper declares no methods, got %+v", got)
		}
	})

	t.Run("generic receiver resolves", func(t *testing.T) {
		// IntBox is an alias of Box[int].
		for _, name := range []string{"Box", "IntBox"} {
			_, got, err := w.FindMethods("methtest/core/core.go:" + name)
			if err != nil {
				t.Fatalf("FindMethods: %v", err)
			}
			if len(got) != 1 || !targetsOf(t, got)["methtest/core/core.go:Box.Get"] {
				t.Errorf("FindMethods(%s) = %+v, want exactly Box.Get", name, got)
			}
		}
	})

	t.Run("an alias of a basic type has nothing to declare methods on", func(t *testing.T) {
		_, got, err := w.FindMethods("methtest/core/core.go:Num")
		if err != nil {
			t.Fatalf("FindMethods: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("got %+v, want no entries", got)
		}
	})

	t.Run("interfaces refused", func(t *testing.T) {
		// MyIface is the case syntax alone could not detect: a defined type
		// whose underlying type is an interface, written as a bare ident.
		for _, target := range []string{
			"methtest/core/core.go:Iface",
			"methtest/core/core.go:MyIface",
		} {
			if _, _, err := w.FindMethods(target); !errors.Is(err, ErrInvalidSymbol) {
				t.Errorf("FindMethods(%s) err = %v, want ErrInvalidSymbolKind", target, err)
			}
		}
	})

	t.Run("an unchecked target is refused", func(t *testing.T) {
		_, _, err := w.FindMethods("methtest/core/ignored.go:UncheckedType")
		if !errors.Is(err, ErrNotTypeChecked) {
			t.Errorf("err = %v, want ErrNotTypeChecked", err)
		}
	})

	t.Run("a non-type target is refused", func(t *testing.T) {
		_, _, err := w.FindMethods("methtest/core/core.go:Base.PointerMethod")
		if !errors.Is(err, ErrInvalidSymbol) {
			t.Errorf("err = %v, want ErrInvalidSymbolKind", err)
		}
	})

	t.Run("a non-symbol target is refused", func(t *testing.T) {
		if _, _, err := w.FindMethods("methtest/core"); !errors.Is(err, ErrSymbolNotFound) {
			t.Errorf("err = %v, want ErrSymbolNotFound", err)
		}
	})

	t.Run("an external target is refused", func(t *testing.T) {
		if _, _, err := w.FindMethods("fmt/print.go:Println"); !errors.Is(err, ErrPkgNotFound) {
			t.Errorf("err = %v, want ErrPkgNotFound", err)
		}
	})
}

// TestFindReferences exercises the real loader: object identity across
// packages only holds within one load, so a hand-built fixture cannot
// stand in for it.
func TestFindReferences(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"core", "consumer"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(dir, "go.mod"), "module reftest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(dir, "core", "core.go"),
		"package core\n\n"+
			"func Target() int { return 1 }\n\n"+
			"func SameFileUser() int { return Target() }\n\n"+
			"func Unrelated() int { return 0 }\n\n"+
			"func Recursive() int { return Recursive() }\n\n"+
			"const (\n\tUsesTarget = 1\n\tPlain      = 2\n)\n")
	writeFile(t, filepath.Join(dir, "core", "sibling.go"),
		"package core\n\nfunc OtherFileUser() int { return Target() }\n")
	writeFile(t, filepath.Join(dir, "core", "ignored.go"),
		"//go:build ignore\n\npackage core\n\nfunc UncheckedUser() int { return Target() }\n")
	writeFile(t, filepath.Join(dir, "consumer", "consumer.go"),
		"package consumer\n\nimport \"reftest/core\"\n\nfunc CrossPkgUser() int { return core.Target() }\n")

	w := NewWorkspace(dir)
	if _, err := w.Rebuild(context.Background()); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}

	t.Run("finds references across files and packages", func(t *testing.T) {
		got, err := w.FindReferences("reftest/core/core.go:Target")
		if err != nil {
			t.Fatalf("FindReferences: %v", err)
		}
		found := make(map[string]bool, len(got))
		for _, e := range got {
			found[e.Target] = true
		}
		for _, want := range []string{
			"reftest/core/core.go:SameFileUser",
			"reftest/core/sibling.go:OtherFileUser",
			"reftest/consumer/consumer.go:CrossPkgUser",
		} {
			if !found[want] {
				t.Errorf("missing %q from %+v", want, got)
			}
		}
		if found["reftest/core/core.go:Unrelated"] {
			t.Error("Unrelated reported as a reference")
		}
		// Never type-checked, so its reference is invisible.
		if found["reftest/core/ignored.go:UncheckedUser"] {
			t.Error("unchecked UncheckedUser reported as a reference, want skipped")
		}
		if len(got) != 3 {
			t.Errorf("got %d references, want exactly 3: %+v", len(got), got)
		}
	})

	t.Run("a recursive declaration is not its own reference", func(t *testing.T) {
		got, err := w.FindReferences("reftest/core/core.go:Recursive")
		if err != nil {
			t.Fatalf("FindReferences: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("got %+v, want no entries", got)
		}
	})

	t.Run("a grouped const member is not attributed to its siblings", func(t *testing.T) {
		got, err := w.FindReferences("reftest/core/core.go:UsesTarget")
		if err != nil {
			t.Fatalf("FindReferences: %v", err)
		}
		for _, e := range got {
			if e.Target == "reftest/core/core.go:Plain" {
				t.Errorf("sibling const Plain reported as a reference: %+v", got)
			}
		}
	})

	t.Run("an unchecked target is refused", func(t *testing.T) {
		_, err := w.FindReferences("reftest/core/ignored.go:UncheckedUser")
		if !errors.Is(err, ErrNotTypeChecked) {
			t.Errorf("err = %v, want ErrNotTypeChecked", err)
		}
	})

	t.Run("a non-symbol target is refused", func(t *testing.T) {
		if _, err := w.FindReferences("reftest/core"); !errors.Is(err, ErrSymbolNotFound) {
			t.Errorf("err = %v, want ErrSymbolNotFound", err)
		}
	})

	t.Run("an external target is refused", func(t *testing.T) {
		if _, err := w.FindReferences("fmt/print.go:Println"); !errors.Is(err, ErrPkgNotFound) {
			t.Errorf("err = %v, want ErrPkgNotFound", err)
		}
	})
}

// TestFindReferencesOfAPackageWithTests looks for the uses of a package that
// has Test files, in the other packages and in each kind of _test.go file.
func TestFindReferencesOfAPackageWithTests(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"core", "consumer"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(dir, "go.mod"), "module reftest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(dir, "core", "core.go"),
		"package core\n\n"+
			"func Target() int { return 1 }\n\n"+
			"type Box[T any] struct{ Value T }\n\n"+
			"func (b Box[T]) Get() T { return b.Value }\n")
	writeFile(t, filepath.Join(dir, "core", "core_test.go"),
		"package core\n\nfunc inTest() int { return Target() }\n")
	writeFile(t, filepath.Join(dir, "core", "x_test.go"),
		"package core_test\n\nimport \"reftest/core\"\n\nfunc inXTest() int { return core.Target() }\n")
	writeFile(t, filepath.Join(dir, "consumer", "consumer.go"),
		"package consumer\n\nimport \"reftest/core\"\n\n"+
			"func CallsTarget() int { return core.Target() }\n\n"+
			"func CallsGet() int { return core.Box[int]{}.Get() }\n\n"+
			"func ReadsValue() int { return core.Box[int]{}.Value }\n")

	w := NewWorkspace(dir)
	if _, err := w.Rebuild(context.Background()); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}

	for target, want := range map[string][]string{
		"reftest/core/core.go:Target": {
			"reftest/consumer/consumer.go:CallsTarget",
			"reftest/core/core_test.go:inTest",
			"reftest/core/x_test.go:inXTest",
		},
		"reftest/core/core.go:Box.Get": {"reftest/consumer/consumer.go:CallsGet"},
	} {
		entries, err := w.FindReferences(target)
		if err != nil {
			t.Fatalf("FindReferences(%s): %v", target, err)
		}
		var got []string
		for _, entry := range entries {
			got = append(got, entry.Target)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("FindReferences(%s) = %v, want %v", target, got, want)
		}
	}

	// A field has no target of its own.
	box, err := w.resolveSymbol(Target{ImportPath: "reftest/core", FileName: "core.go", SymbolName: "Box"}, false)
	if err != nil {
		t.Fatal(err)
	}
	field := box.TypesObject().Type().Underlying().(*types.Struct).Field(0)
	consumer, err := w.internalPkgs["reftest/consumer"].FileAt("consumer.go")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"ReadsValue": true, "CallsGet": false} {
		sym, err := consumer.SymbolAt("", name)
		if err != nil {
			t.Fatal(err)
		}
		if got := sym.IsReferenceOf(field); got != want {
			t.Errorf("%s.IsReferenceOf(Box.Value) = %v, want %v", name, got, want)
		}
	}
}

func TestFindSymbolsMatching(t *testing.T) {
	w := NewWorkspace("/root")
	checkedFile := parseCheckedGoFile(t, "/root/internal/foo/a.go", "package foo\n\n// Alpha does alpha things.\nfunc Alpha() { alphaCall() }\n\nfunc Beta() {}\n")
	uncheckedFile := parseGoFile(t, "/root/internal/foo/ignored.go", "//go:build ignore\n\npackage foo\n\nfunc Gamma() { alphaCall() }\n")
	w.internalPkgs["internal/foo"] = newTestPackage("internal/foo", checkedFile, uncheckedFile)
	// Declares its own Alpha: any hit from here means externals were searched.
	extFile := parseGoFile(t, "/root/ext/ext.go", "package ext\n\nfunc Alpha() {}\n")
	w.externalPkgs["example.com/ext"] = newTestPackage("example.com/ext", extFile)

	targetsOf := func(t *testing.T, pattern string) map[string]newmodel.SymbolEntryShort {
		t.Helper()
		got, err := w.FindSymbolsMatching(pattern)
		if err != nil {
			t.Fatalf("FindSymbolsMatching(%q): %v", pattern, err)
		}
		byTarget := make(map[string]newmodel.SymbolEntryShort, len(got))
		for _, e := range got {
			byTarget[e.Target] = e
		}
		if len(byTarget) != len(got) {
			t.Errorf("FindSymbolsMatching(%q) returned duplicate targets: %+v", pattern, got)
		}
		return byTarget
	}

	t.Run("matches bodies in checked and unchecked files", func(t *testing.T) {
		got := targetsOf(t, "alphaCall")
		if len(got) != 2 {
			t.Fatalf("got %d matches, want 2: %+v", len(got), got)
		}
		checked, ok := got["internal/foo/a.go:Alpha"]
		if !ok {
			t.Fatal("checked match missing")
		}
		if !checked.TypeChecked {
			t.Errorf("checked TypeChecked = %v, want true", checked.TypeChecked)
		}
		unchecked, ok := got["internal/foo/ignored.go:Gamma"]
		if !ok {
			t.Fatal("unchecked match missing")
		}
		if unchecked.TypeChecked {
			t.Errorf("unchecked TypeChecked = %v, want false", unchecked.TypeChecked)
		}
	})

	t.Run("matches doc comments, not just signature and body", func(t *testing.T) {
		got := targetsOf(t, "does alpha things")
		if len(got) != 1 {
			t.Fatalf("got %d matches, want 1: %+v", len(got), got)
		}
		if _, ok := got["internal/foo/a.go:Alpha"]; !ok {
			t.Errorf("doc-comment match = %+v, want internal/foo/a.go:Alpha", got)
		}
	})

	t.Run("never searches external packages", func(t *testing.T) {
		got := targetsOf(t, "func Alpha")
		if len(got) != 1 {
			t.Fatalf("got %d matches, want 1 (external Alpha must not match): %+v", len(got), got)
		}
		if _, ok := got["internal/foo/a.go:Alpha"]; !ok {
			t.Errorf("match = %+v, want the internal Alpha only", got)
		}
	})

	t.Run("empty pattern yields no results, like the other resolvers", func(t *testing.T) {
		got, err := w.FindSymbolsMatching("")
		if err != nil {
			t.Fatalf("FindSymbolsMatching(empty) err = %v, want nil", err)
		}
		if len(got) != 0 {
			t.Errorf("FindSymbolsMatching(empty) = %d entries, want 0", len(got))
		}
	})

	t.Run("no match yields no results", func(t *testing.T) {
		if got := targetsOf(t, "nothingMatchesThis"); len(got) != 0 {
			t.Errorf("got %d matches, want 0: %+v", len(got), got)
		}
	})

	t.Run("malformed pattern", func(t *testing.T) {
		if _, err := w.FindSymbolsMatching("(["); !errors.Is(err, ErrMalformedPattern) {
			t.Errorf("FindSymbolsMatching(malformed) err = %v, want ErrMalformedPattern", err)
		}
	})
}

func TestResolvePackageLookup(t *testing.T) {
	w := NewWorkspace("/root")
	internalPkg := newTestPackage("internal/foo")
	externalPkg := newTestPackage("fmt")
	w.internalPkgs["internal/foo"] = internalPkg
	w.externalPkgs["fmt"] = externalPkg

	tgt, err := ParseTarget("internal/foo")
	if err != nil {
		t.Fatalf("ParseTarget: %v", err)
	}
	if pkg, err := w.resolvePackage(tgt, true); err != nil || pkg != internalPkg {
		t.Errorf("resolvePackage(internal/foo) = %v, %v", pkg, err)
	}

	tgt, err = ParseTarget("fmt")
	if err != nil {
		t.Fatalf("ParseTarget: %v", err)
	}
	if pkg, err := w.resolvePackage(tgt, true); err != nil || pkg != externalPkg {
		t.Errorf("resolvePackage(fmt) = %v, %v (want internalPkgs-miss falling back to externalPkgs)", pkg, err)
	}
	if _, err := w.resolvePackage(tgt, false); !errors.Is(err, ErrPkgNotFound) {
		t.Errorf("resolvePackage(fmt, includeExternal=false) err = %v, want ErrPkgNotFound", err)
	}

	tgt, err = ParseTarget("internal/missing")
	if err != nil {
		t.Fatalf("ParseTarget: %v", err)
	}
	if _, err := w.resolvePackage(tgt, true); !errors.Is(err, ErrPkgNotFound) {
		t.Errorf("resolvePackage(missing) err = %v, want ErrPkgNotFound", err)
	}
}

// TestWorkspaceDiagnostics exercises the real loader: the loader makes the
// diagnostics and their positions.
func TestWorkspaceDiagnostics(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"broken", "badimport", "badconstraint", "clean"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(dir, "go.mod"), "module diagtest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(dir, "broken", "broken.go"),
		"package broken\n\n"+
			"func InBody() {\n//line other.y:1\n\tvar x int = \"nope\"\n\t_ = x\n}\n\n"+
			"var AtPackageScope int = \"nope\"\n\n"+
			"const (\n\tGood = 1\n\tBad  int = \"nope\"\n)\n\n"+
			"func Untouched() {}\n")
	writeFile(t, filepath.Join(dir, "badimport", "badimport.go"),
		"package badimport\n\nimport \"diagtest/nosuchpkg\"\n\nvar _ = nosuchpkg.X\n")
	// go list reports a malformed build line, and the loader gives each
	// problem of go list to its package, with no position.
	writeFile(t, filepath.Join(dir, "badconstraint", "badconstraint.go"),
		"//go:build ???\n\npackage badconstraint\n")
	writeFile(t, filepath.Join(dir, "clean", "clean.go"), "package clean\n\nfunc Fine() {}\n")
	writeFile(t, filepath.Join(dir, "clean", "ignored.go"),
		"//go:build ignore\n\npackage clean\n\nfunc Broken( {}\n")

	w := NewWorkspace(dir)
	if _, err := w.Rebuild(context.Background()); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}

	got := w.Diagnostics()
	byTarget := make(map[string][]newmodel.DiagnosticEntry, len(got))
	for _, e := range got {
		byTarget[e.Target] = append(byTarget[e.Target], e)
	}

	t.Run("attributed to the declaration containing them", func(t *testing.T) {
		for _, want := range []struct{ target, kind string }{
			{"diagtest/broken/broken.go:InBody", "type"},
			{"diagtest/broken/broken.go:AtPackageScope", "type"},
			{"diagtest/broken/broken.go:Bad", "type"},
		} {
			entries := byTarget[want.target]
			if len(entries) == 0 {
				t.Errorf("no diagnostic at %q; have %v", want.target, slices.Sorted(maps.Keys(byTarget)))
				continue
			}
			if entries[0].DiagKind != want.kind {
				t.Errorf("%s kind = %q, want %q", want.target, entries[0].DiagKind, want.kind)
			}
		}
	})

	t.Run("a grouped const member is not attributed to its sibling", func(t *testing.T) {
		if len(byTarget["diagtest/broken/broken.go:Good"]) != 0 {
			t.Errorf("sibling const Good carries a diagnostic: %+v", byTarget["diagtest/broken/broken.go:Good"])
		}
	})

	t.Run("a healthy declaration carries none", func(t *testing.T) {
		if len(byTarget["diagtest/broken/broken.go:Untouched"]) != 0 {
			t.Errorf("Untouched carries a diagnostic: %+v", byTarget["diagtest/broken/broken.go:Untouched"])
		}
	})

	t.Run("a problem outside every declaration falls back to its file", func(t *testing.T) {
		// The bad import sits above the first declaration.
		if len(byTarget["diagtest/badimport/badimport.go"]) == 0 {
			t.Errorf("no file-level diagnostic for badimport; have %v", slices.Sorted(maps.Keys(byTarget)))
		}
	})

	t.Run("a position-less problem falls back to its package", func(t *testing.T) {
		entries := byTarget["diagtest/badconstraint"]
		if len(entries) == 0 {
			t.Fatalf("no package-level diagnostic for badconstraint; have %v", slices.Sorted(maps.Keys(byTarget)))
		}
		if entries[0].DiagKind != "list" {
			t.Errorf("kind = %q, want list", entries[0].DiagKind)
		}
	})

	t.Run("a parse error of an unchecked file is reported", func(t *testing.T) {
		var found bool
		for target, entries := range byTarget {
			if !strings.HasPrefix(target, "diagtest/clean/ignored.go") {
				continue
			}
			found = true
			if entries[0].DiagKind != "parse" {
				t.Errorf("%s kind = %q, want parse", target, entries[0].DiagKind)
			}
		}
		if !found {
			t.Errorf("parse error of an unchecked file not reported; have %v", slices.Sorted(maps.Keys(byTarget)))
		}
	})

	t.Run("a clean package contributes nothing", func(t *testing.T) {
		for _, target := range []string{"diagtest/clean", "diagtest/clean/clean.go", "diagtest/clean/clean.go:Fine"} {
			if len(byTarget[target]) != 0 {
				t.Errorf("%s carries a diagnostic: %+v", target, byTarget[target])
			}
		}
	})

	t.Run("repeated calls agree once sorted", func(t *testing.T) {
		sortEntries := func(entries []newmodel.DiagnosticEntry) []string {
			keys := make([]string, 0, len(entries))
			for _, e := range entries {
				keys = append(keys, e.Target+"\x00"+e.Message)
			}
			slices.Sort(keys)
			return keys
		}
		if !slices.Equal(sortEntries(w.Diagnostics()), sortEntries(w.Diagnostics())) {
			t.Error("two calls disagree")
		}
	})
}

// TestWorkspaceRebuild exercises the real loader: rebuilding is defined
// by what go/packages reports on a second pass, which a hand-built
// fixture cannot stand in for.
func TestWorkspaceRebuild(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"keep", "gone"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(dir, "go.mod"), "module rebuildtest\n\ngo 1.23\n")
	keepPath := filepath.Join(dir, "keep", "keep.go")
	writeFile(t, keepPath, "package keep\n\nfunc Keep() string { return \"disk\" }\n")
	writeFile(t, filepath.Join(dir, "gone", "gone.go"), "package gone\n\nfunc Gone() {}\n")

	w := NewWorkspace(dir)
	discarded, err := w.Rebuild(context.Background())
	if err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if len(discarded) != 0 {
		t.Errorf("initial Rebuild discarded %v, want nothing", discarded)
	}

	t.Run("discards an unflushed edit and restores the on-disk text", func(t *testing.T) {
		file, err := w.internalPkgs["rebuildtest/keep"].FileAt("keep.go")
		if err != nil {
			t.Fatal(err)
		}
		edited, err := w.snapshot.Recheck(context.Background(), map[string][]byte{
			keepPath: []byte("package keep\n\nfunc Keep() string { return \"edited\" }\n"),
		})
		if err != nil {
			t.Fatalf("Recheck: %v", err)
		}
		w.InstallInternal(edited)
		w.vfs.MarkDirty(keepPath, file.Target)

		discarded, err := w.Rebuild(context.Background())
		if err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		if !slices.Contains(discarded, "rebuildtest/keep/keep.go") {
			t.Errorf("discarded = %v, want it to name keep.go", discarded)
		}
		sym, err := w.resolveSymbol(Target{ImportPath: "rebuildtest/keep", FileName: "keep.go", SymbolName: "Keep"}, false)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(sym.Source(), "edited") {
			t.Errorf("Keep still carries the discarded edit: %q", sym.Source())
		}
	})

	t.Run("reports both a dirty and a tombstoned target", func(t *testing.T) {
		keep, err := w.internalPkgs["rebuildtest/keep"].FileAt("keep.go")
		if err != nil {
			t.Fatal(err)
		}
		gone, err := w.internalPkgs["rebuildtest/gone"].FileAt("gone.go")
		if err != nil {
			t.Fatal(err)
		}
		w.vfs.MarkDirty(keep.AbsPath, keep.Target)
		w.vfs.DeleteFile(gone.AbsPath, gone.Target)

		discarded, err := w.Rebuild(context.Background())
		if err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		slices.Sort(discarded)
		want := []string{"rebuildtest/gone/gone.go", "rebuildtest/keep/keep.go"}
		if !slices.Equal(discarded, want) {
			t.Errorf("discarded = %v, want %v", discarded, want)
		}
	})

	t.Run("drops a package deleted from disk and picks up one added", func(t *testing.T) {
		if err := os.RemoveAll(filepath.Join(dir, "gone")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "fresh"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "fresh", "fresh.go"), "package fresh\n\nfunc Fresh() {}\n")

		if _, err := w.Rebuild(context.Background()); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		if _, ok := w.internalPkgs["rebuildtest/gone"]; ok {
			t.Error("rebuildtest/gone survived its removal from disk")
		}
		if _, ok := w.internalPkgs["rebuildtest/fresh"]; !ok {
			t.Error("rebuildtest/fresh was not picked up")
		}
	})

	t.Run("clears the dependency cache", func(t *testing.T) {
		if got := w.ResolveFiles(context.Background(), []string{"fmt"}); len(got) == 0 || got[0].Error != "" {
			t.Fatalf("ResolveFiles(fmt) = %+v", got)
		}
		if _, ok := w.externalPkgs["fmt"]; !ok {
			t.Fatal("fmt was not cached")
		}
		if _, err := w.Rebuild(context.Background()); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		if _, ok := w.externalPkgs["fmt"]; ok {
			t.Error("externalPkgs survived a rebuild, want cleared")
		}
	})
}

// TestWorkspaceRebuildAndLazyExternalLoad exercises the real loader,
// unlike this file's other tests: Rebuild installs a real temp module,
// then resolving "fmt" (never installed and unrelated to any loaded
// module) must fall through to a genuine lazy external load via
// installMissingExternals — resolvePackage itself never loads.
func TestWorkspaceRebuildAndLazyExternalLoad(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "go.mod"), "module bootstraptest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(pkgDir, "pkg.go"), "package pkg\n\nfunc Hello() string { return \"hi\" }\n")

	w := NewWorkspace(dir)
	if _, err := w.Rebuild(ctx); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if _, ok := w.internalPkgs["bootstraptest/pkg"]; !ok {
		t.Fatalf("Rebuild did not install bootstraptest/pkg")
	}

	t.Run("lazily loads an unseen dependency", func(t *testing.T) {
		got := w.ResolveFiles(ctx, []string{"fmt"})
		if len(got) == 0 || got[0].Error != "" || got[0].FileAccess != "read" {
			t.Fatalf("ResolveFiles(fmt) = %+v, want the files of fmt, with read access", got)
		}
		if _, ok := w.externalPkgs["fmt"]; !ok {
			t.Error("fmt was not cached into externalPkgs after lazy load")
		}
	})

	t.Run("an unresolvable path is never installed", func(t *testing.T) {
		// go list gives a package with an error and no files for this path.
		// When the loader keeps it, each later call finds an empty package.
		const bogus = "example.com/definitely/not/real"
		got := w.ResolveFiles(ctx, []string{bogus})
		if len(got) != 1 || got[0].Error == "" {
			t.Fatalf("ResolveFiles(%s) = %+v, want an error entry", bogus, got)
		}
		if _, ok := w.externalPkgs[bogus]; ok {
			t.Errorf("%s was installed into externalPkgs, want skipped", bogus)
		}
	})
}

// TestWorkspaceRebuildKeepsSnapshotOnError checks that a failed load does not
// change the workspace.
func TestWorkspaceRebuildKeepsSnapshotOnError(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "go.mod"), "module errtest\n\ngo 1.23\n")
	writeFile(t, filepath.Join(dir, "pkg", "pkg.go"), "package pkg\n\nfunc Fine() {}\n")

	w := NewWorkspace(dir)
	if _, err := w.Rebuild(context.Background()); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	before := w.snapshot

	// A cancelled context makes the load fail.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := w.Rebuild(ctx); err == nil {
		t.Fatal("Rebuild with a cancelled context succeeded, want an error")
	}
	if w.snapshot != before {
		t.Error("a failed Rebuild replaced the snapshot")
	}
	if _, ok := w.internalPkgs["errtest/pkg"]; !ok {
		t.Error("errtest/pkg lost after a failed Rebuild")
	}
}

func TestWorkspaceResolveFile(t *testing.T) {
	ctx := context.Background()
	w := NewWorkspace("/root")
	file := parseCheckedGoFile(t, "/root/internal/foo/bar.go", "//go:build linux\n\n// Package foo does X.\npackage foo\n")
	w.internalPkgs["internal/foo"] = newTestPackage("internal/foo", file)

	t.Run("resolves file details", func(t *testing.T) {
		got := w.ResolveFiles(ctx, []string{"internal/foo/bar.go"})
		if len(got) != 1 {
			t.Fatalf("ResolveFiles = %d entries, want 1", len(got))
		}
		e := got[0]
		if e.Error != "" {
			t.Fatalf("ResolveFiles: unexpected error %q", e.Error)
		}
		if e.FileAccess != "read,write" {
			t.Errorf("FileAccess = %q, want read,write", e.FileAccess)
		}
		if !e.TypeChecked {
			t.Errorf("TypeChecked = %v, want true", e.TypeChecked)
		}
		if want := []string{"go:build linux"}; !slices.Equal(e.Directives, want) {
			t.Errorf("Directives = %v, want %v", e.Directives, want)
		}
	})

	t.Run("file not found", func(t *testing.T) {
		got := w.ResolveFiles(ctx, []string{"internal/foo/missing.go"})
		if len(got) != 1 || got[0].Error == "" {
			t.Errorf("ResolveFiles(missing) = %+v, want an error entry", got)
		}
	})

	t.Run("package not found", func(t *testing.T) {
		got := w.ResolveFiles(ctx, []string{"internal/nope/bar.go"})
		if len(got) != 1 || got[0].Error == "" {
			t.Errorf("ResolveFiles(unknown pkg) = %+v, want an error entry", got)
		}
	})
}

func TestWorkspaceResolvePackages(t *testing.T) {
	w := NewWorkspace("/root")
	w.internalPkgs["internal/foo"] = newTestPackage("internal/foo")
	w.externalPkgs["fmt"] = newTestPackage("fmt")

	got := w.ResolvePackages()
	if len(got) != 1 || got[0].Target != "internal/foo" {
		t.Errorf("ResolvePackages() = %+v, want only internal/foo", got)
	}
}

func TestWorkspaceResolveSymbols(t *testing.T) {
	ctx := context.Background()
	w := NewWorkspace("/root")
	fileA := parseGoFile(t, "/root/internal/foo/a.go", "package foo\n\nfunc A() {}\n\nfunc B() {}\n")
	fileC := parseGoFile(t, "/root/internal/foo/c.go", "package foo\n\nfunc C() {}\n")
	w.internalPkgs["internal/foo"] = newTestPackage("internal/foo", fileA, fileC)

	t.Run("package scope expands every symbol in every file", func(t *testing.T) {
		got := w.ResolveSymbols(ctx, []string{"internal/foo"})
		if len(got) != 3 {
			t.Fatalf("ResolveSymbols(package) = %d entries, want 3", len(got))
		}
	})

	t.Run("file scope expands symbols in one file only", func(t *testing.T) {
		got := w.ResolveSymbols(ctx, []string{"internal/foo/a.go"})
		if len(got) != 2 {
			t.Fatalf("ResolveSymbols(file) = %d entries, want 2", len(got))
		}
	})

	t.Run("symbol scope resolves exactly one", func(t *testing.T) {
		got := w.ResolveSymbols(ctx, []string{"internal/foo/c.go:C"})
		if len(got) != 1 || got[0].Error != "" || got[0].Target != "internal/foo/c.go:C" {
			t.Fatalf("ResolveSymbols(symbol) = %+v, want exactly C", got)
		}
	})

	t.Run("mixed scopes merge together", func(t *testing.T) {
		// Workspace's own resolvers never sort — that's a newtools handler
		// concern (see ListSymbols/DescribeSymbols) — so this only checks
		// membership, not order.
		got := w.ResolveSymbols(ctx, []string{"internal/foo/c.go:C", "internal/foo/a.go"})
		if len(got) != 3 {
			t.Fatalf("ResolveSymbols(mixed) = %d entries, want 3", len(got))
		}
		want := map[string]bool{"internal/foo/c.go:C": true, "internal/foo/a.go:A": true, "internal/foo/a.go:B": true}
		for _, e := range got {
			if !want[e.Target] {
				t.Errorf("unexpected target %q in mixed-scope result", e.Target)
			}
			delete(want, e.Target)
		}
		if len(want) != 0 {
			t.Errorf("missing targets from mixed-scope result: %v", want)
		}
	})

	t.Run("symbol not found", func(t *testing.T) {
		got := w.ResolveSymbols(ctx, []string{"internal/foo/a.go:Missing"})
		if len(got) != 1 || got[0].Error == "" {
			t.Errorf("ResolveSymbols(missing) = %+v, want an error entry", got)
		}
	})
}
