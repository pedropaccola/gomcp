package fitness

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/pedropaccola/gomcp/scripts/devkit"
)

var subjects = []subject{
	{
		name:     "MCP",
		home:     []string{"cmd/gomcp", "internal/newtools"},
		imports:  []string{"github.com/modelcontextprotocol/go-sdk/mcp"},
		followUp: "give the tools package a plain type, and let it make the MCP type",
	},
	{
		name:     "package load",
		home:     []string{"internal/loader"},
		uses:     []string{"packages.Load"},
		followUp: "load packages only with loader.Load",
	},
	{
		// cmd/gomcp reads the flags, the environment and the current folder.
		name:     "disk",
		home:     []string{"cmd/gomcp", "internal/loader"},
		imports:  []string{"io/ioutil", "os", "syscall"},
		uses:     []string{"filepath.Glob", "filepath.Walk", "filepath.WalkDir"},
		followUp: "read and write the disk only in the subject home, and take the content as a parameter",
	},
	{
		name:     "stdout",
		uses:     []string{"os.Stdout", "fmt.Print", "fmt.Printf", "fmt.Println"},
		followUp: "stdout carries the MCP messages, and another write breaks the session; use log, which writes to stderr",
	},
	{
		name:     "network and processes",
		imports:  []string{"net", "net/http", "os/exec"},
		followUp: "the server opens no connection and starts no process of its own (see Security in AGENTS.md); ask the user",
	},
}

// subject is one concern of the server. Only the packages of home do it. An
// import marker is an import path. A use marker is a name of a package, as
// "packages.Load".
type subject struct {
	name     string
	home     []string
	imports  []string
	uses     []string
	followUp string
}

// subjectProblems gives one line for each marker of a subject in a file outside
// its subject home.
func subjectProblems(file goFile) []string {
	packageNames := map[string]string{}
	for _, spec := range file.ast.Imports {
		if spec.Name != nil {
			packageNames[spec.Name.Name] = path.Base(importPath(spec))
		}
	}
	var found []string
	for _, subject := range subjects {
		if slices.Contains(subject.home, file.dir()) {
			continue
		}
		report := func(pos token.Pos, marker string) {
			found = append(found, fmt.Sprintf("%s: %s: %s outside its subject home; %s", file.position(pos), subject.name, marker, subject.followUp))
		}
		ast.Inspect(file.ast, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.ImportSpec:
				if imported := importPath(node); slices.Contains(subject.imports, imported) {
					report(node.Pos(), imported)
				}
			case *ast.SelectorExpr:
				if base, ok := node.X.(*ast.Ident); ok {
					name := cmp.Or(packageNames[base.Name], base.Name) + "." + node.Sel.Name
					if slices.Contains(subject.uses, name) {
						report(node.Pos(), name)
					}
				}
			}
			return true
		})
	}
	return found
}

// toolNameProblems gives one line for each text or comment group of a file
// below the tools package that names an MCP tool.
func toolNameProblems(file goFile, names *regexp.Regexp) []string {
	if file.dir() == "cmd/gomcp" || file.dir() == "internal/newtools" {
		return nil
	}
	var found []string
	check := func(pos token.Pos, text string) {
		if name := names.FindString(text); name != "" {
			found = append(found, fmt.Sprintf("%s: names the tool %s; describe the condition, and let the tools package name the tool", file.position(pos), name))
		}
	}
	ast.Inspect(file.ast, func(node ast.Node) bool {
		if literal, ok := node.(*ast.BasicLit); ok {
			check(literal.Pos(), literal.Value)
		}
		return true
	})
	for _, group := range file.ast.Comments {
		check(group.Pos(), group.Text())
	}
	return found
}

// isServerCode is true for the code of the v2 server, without its tests.
func isServerCode(file goFile) bool {
	server := strings.HasPrefix(file.path, "cmd/") || strings.HasPrefix(file.path, "internal/")
	return server && !file.isTest() && !slices.Contains(devkit.Legacy, file.dir())
}

func TestOnlyTheSubjectHomeDoesTheSubject(t *testing.T) {
	tools, err := devkit.Tools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	toolNames := regexp.MustCompile(`\b(` + strings.Join(names, "|") + `)\b`)
	for _, file := range goFiles(t) {
		if !isServerCode(file) {
			continue
		}
		for _, problem := range slices.Concat(subjectProblems(file), toolNameProblems(file, toolNames)) {
			t.Error(problem)
		}
	}
}

func TestSubjectProblemsFindsABreach(t *testing.T) {
	toolNames := regexp.MustCompile(`\bdisk_reload\b`)
	for _, test := range []struct {
		path, source string
		want         int
	}{
		{"internal/newworkspace/x.go", "import _ \"github.com/modelcontextprotocol/go-sdk/mcp\"", 1},
		{"internal/newworkspace/x.go", "import _ `os/exec`", 1},
		{"internal/newworkspace/x.go", "import disk \"os\"", 1},
		{"internal/loader/x.go", "import _ \"os\"", 0},
		{"internal/newtools/x.go", "var _, _ = packages.Load(nil)", 1},
		{"internal/newworkspace/x.go", "import p \"golang.org/x/tools/go/packages\"\n\nvar _, _ = p.Load(nil)", 1},
		{"cmd/gomcp/x.go", "func f() { fmt.Println() }", 1},
		{"internal/newworkspace/x.go", "var _ = \"call disk_reload first\"", 1},
		{"internal/newworkspace/x.go", "// f serves disk_reload.\nfunc f() {}", 1},
		{"internal/newworkspace/x.go", "func f() {\n\t// disk_reload\n}", 1},
		{"internal/newtools/x.go", "var _ = \"call disk_reload first\"", 0},
	} {
		file := parseSource(t, test.path, "package x\n\n"+test.source+"\n")
		if found := slices.Concat(subjectProblems(file), toolNameProblems(file, toolNames)); len(found) != test.want {
			t.Errorf("%s with %s: got %q, want %d problems", test.path, test.source, found, test.want)
		}
	}
}
