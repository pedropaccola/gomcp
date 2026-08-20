package newtools

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pedropaccola/gomcp/internal/newworkspace"
)

const depNote = "This tool also works with external dependencies."

// Register wires every implemented tool into the server.
func Register(server *mcp.Server, workspace *newworkspace.Workspace) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_modules",
		Annotations: reads("List Modules"),
		Description: "List every module making up the workspace by module path. External modules are never included.",
	}, ListModules(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_packages",
		Annotations: reads("List Packages"),
		Description: "List every package in the workspace by import path.",
	}, ListPackages(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_files",
		Annotations: reads("List Files"),
		Description: "List a package's files by import path. " + depNote,
	}, ListFiles(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_symbols",
		Annotations: reads("List Symbols"),
		Description: "List a file's top-level symbols: key, kind, and signature. " + depNote,
	}, ListSymbols(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "describe_files",
		Annotations: reads("Describe Files"),
		Description: "Describe one or more files by target (resolved independently). Doc comment and directives. " + depNote,
	}, DescribeFiles(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "describe_symbols",
		Annotations: reads("Describe Symbols"),
		Description: "Describe one or more symbols by target (resolved independently). Full source, signature, and doc. " + depNote,
	}, DescribeSymbols(workspace))
}

// reads annotates a read-only tool: the workspace is a closed world, and
// reading it never modifies it.
func reads(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    true,
		IdempotentHint:  true,
		DestructiveHint: new(false),
		OpenWorldHint:   new(false),
	}
}
