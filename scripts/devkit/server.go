package devkit

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pedropaccola/gomcp/internal/newtools"
	"github.com/pedropaccola/gomcp/internal/newworkspace"
)

const serverMain = "cmd/gomcp/main.go"

// Tools gives the tools that the v2 server lists to its clients. It loads no
// workspace.
func Tools(ctx context.Context) ([]*mcp.Tool, error) {
	server := mcp.NewServer(&mcp.Implementation{Name: "devkit"}, nil)
	newtools.Register(server, newworkspace.NewWorkspace("."))
	serverSide, clientSide := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverSide, nil); err != nil {
		return nil, err
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "devkit"}, nil).Connect(ctx, clientSide, nil)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		return nil, err
	}
	return listed.Tools, nil
}

// serverText gives the text that a session with the v2 server gets at its
// start: the server instructions, and the name, the description and the
// schemas of each tool.
func serverText(root string) (string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, serverMain), nil, parser.SkipObjectResolution)
	if err != nil {
		return "", err
	}
	var instructions string
	ast.Inspect(file, func(node ast.Node) bool {
		if spec, ok := node.(*ast.ValueSpec); ok && spec.Names[0].Name == "Instructions" && len(spec.Values) == 1 {
			instructions = literalText(spec.Values[0])
		}
		return true
	})
	if instructions == "" {
		return "", fmt.Errorf("%s has no constant Instructions; correct serverText", serverMain)
	}
	tools, err := Tools(context.Background())
	if err != nil {
		return "", err
	}
	listed, err := json.Marshal(tools)
	return instructions + string(listed), err
}

// literalText gives the text of the string literals of expr, in order.
func literalText(expr ast.Expr) string {
	var text strings.Builder
	ast.Inspect(expr, func(node ast.Node) bool {
		if literal, ok := node.(*ast.BasicLit); ok && literal.Kind == token.STRING {
			value, _ := strconv.Unquote(literal.Value)
			text.WriteString(value)
		}
		return true
	})
	return text.String()
}
