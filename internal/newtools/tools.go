package newtools

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pedropaccola/gomcp/internal/newworkspace"
)

const (
	depNote   = "Works with external dependencies."
	noDepNote = "Does not work with external dependencies."
	scopeNote = "A target may name a package, a file, or a symbol: a broader target expands to every result it contains, a narrower one resolves to the result containing it."
)

// Register wires every implemented tool into the server.
func Register(server *mcp.Server, workspace *newworkspace.Workspace) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_modules",
		Annotations: reads("List Modules"),
		Description: "List every module making up the workspace by its target. " + noDepNote,
	}, ListModules(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_packages",
		Annotations: reads("List Packages"),
		Description: "List every package in the workspace by its target. " + noDepNote,
	}, ListPackages(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_files",
		Annotations: reads("List Files"),
		Description: "List a package's files. " + scopeNote + " " + depNote,
	}, ListFiles(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_symbols",
		Annotations: reads("List Symbols"),
		Description: "List a file's top-level symbols: key, kind, and signature. " + scopeNote + " " + depNote,
	}, ListSymbols(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "describe_files",
		Annotations: reads("Describe Files"),
		Description: "Describe one or more files by target (resolved independently). Doc comment and directives. " + scopeNote + " " + depNote,
	}, DescribeFiles(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "describe_symbols",
		Annotations: reads("Describe Symbols"),
		Description: "Describe one or more symbols by target (resolved independently). Full source, signature, and doc. " + scopeNote + " " + depNote,
	}, DescribeSymbols(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "find_symbol_regexp",
		Annotations: reads("Find Symbol Regexp"),
		Description: "Find every workspace symbol whose full source (doc comment, signature, and body) matches a Go regular expression. " + noDepNote,
	}, FindSymbolRegexp(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "find_symbol_references",
		Annotations: reads("Find Symbol References"),
		Description: "Find every declaration referencing the symbol at a target. Requires a symbol target in a type-checked file. " + noDepNote,
	}, FindSymbolReferences(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "find_symbol_methods",
		Annotations: reads("Find Symbol Methods"),
		Description: "Find every method declared on the symbol at a target. Requires a symbol target of kind type in a type-checked file. " + noDepNote,
	}, FindSymbolMethods(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "find_symbol_implementors",
		Annotations: reads("Find Symbol Implementors"),
		Description: "Find every declaration that satisfies the interface at a target. Requires a symbol target of kind type, whose underlying type is a non-empty interface, in a type-checked file. " + noDepNote,
	}, FindSymbolImplementors(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "diagnostics_workspace",
		Annotations: reads("Diagnostics Workspace"),
		Description: "Report every problem currently recorded across the workspace in full. Each is reported at the narrowest target it can be attributed to: the symbol whose declaration contains it, its file, or its package for problems carrying no position. " + noDepNote,
	}, DiagnosticsWorkspace(workspace))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "disk_reload",
		Annotations: mutates("Disk Reload", true),
		Description: "Rebuild the workspace from disk. Every unflushed edit and pending deletion is discarded and their targets are reported back (call disk_flush first to keep them). " + noDepNote,
	}, DiskReload(workspace))
}

// reads annotates a read-only tool.
func reads(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    true,
		IdempotentHint:  true,
		DestructiveHint: new(false),
		OpenWorldHint:   new(false),
	}
}

// mutates annotates a tool that changes workspace or disk state.
func mutates(title string, destructive bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		IdempotentHint:  true,
		DestructiveHint: new(destructive),
		OpenWorldHint:   new(false),
	}
}
