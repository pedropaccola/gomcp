package newtools

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pedropaccola/gomcp/internal/newmodel"
	"github.com/pedropaccola/gomcp/internal/newworkspace"
)

var (
	ErrEmptyInput = errors.New("empty input is unresolvable")
)

// ListModulesInput takes no target: it enumerates every module making
// up this workspace.
type ListModulesInput struct{}

// ListModulesOutput is every internal module path, deliberately
// excluding external modules — those are only known by whatever's been
// lazily resolved so far, not a stable fact about the workspace.
type ListModulesOutput struct {
	Modules []newmodel.PackageEntryShort `json:"modules"`
}

// ListPackagesInput takes no target: it enumerates every installed
// internal package.
type ListPackagesInput struct{}

// ListPackagesOutput is every installed package.
type ListPackagesOutput struct {
	Packages []newmodel.PackageEntryShort `json:"packages"`
}

// ListFilesInput addresses one package to list the files of.
type ListFilesInput newmodel.TargetEntry

// ListFilesOutput is every file in the addressed package.
type ListFilesOutput struct {
	Files []newmodel.FileEntryShort `json:"files"`
}

// ListSymbolsInput addresses one file to list the symbols of.
type ListSymbolsInput newmodel.TargetEntry

// ListSymbolsOutput is every top-level symbol in the addressed file.
type ListSymbolsOutput struct {
	Symbols []newmodel.SymbolEntryShort `json:"symbols"`
}

// DescribeFilesInput is one or more file targets to describe, all
// resolved independently.
type DescribeFilesInput newmodel.TargetEntries

// DescribeFilesOutput is every resolved file, sorted by target.
type DescribeFilesOutput struct {
	Files []newmodel.FileEntry `json:"files"`
}

// DescribeSymbolsInput is one or more symbol targets to describe, all
// resolved independently.
type DescribeSymbolsInput newmodel.TargetEntries

// DescribeSymbolsOutput is every resolved symbol, sorted by target.
type DescribeSymbolsOutput struct {
	Symbols []newmodel.SymbolEntry `json:"symbols"`
}

// FindSymbolImplementorsInput addresses one interface type to find
// every implementor of.
type FindSymbolImplementorsInput newmodel.TargetEntry

// FindSymbolImplementorsOutput is every declaration naming a type that
// satisfies the addressed interface. ResolvedAliasTarget names the
// interface those results were matched against, present only when the
// addressed target was an alias of it.
type FindSymbolImplementorsOutput struct {
	ResolvedAliasTarget string                      `json:"resolved_alias_target,omitzero"`
	Symbols             []newmodel.SymbolEntryShort `json:"symbols"`
}

// FindSymbolMethodsInput addresses one type to find every method
// declared on it, across every file in its package.
type FindSymbolMethodsInput newmodel.TargetEntry

// FindSymbolMethodsOutput is every method declared on the addressed
// type, across every file in its package. ResolvedAliasTarget names the
// defined type those methods belong to, present only when the addressed
// target was an alias of it (the one case where the results carry a
// type name the caller asked for).
type FindSymbolMethodsOutput struct {
	ResolvedAliasTarget string                      `json:"resolved_alias_target,omitzero"`
	Symbols             []newmodel.SymbolEntryShort `json:"symbols"`
}

// FindSymbolReferencesInput addresses one symbol to find every
// reference to, resolved with full type information.
type FindSymbolReferencesInput newmodel.TargetEntry

// FindSymbolReferencesOutput is every declaration that references the
// addressed symbol.
type FindSymbolReferencesOutput struct {
	Symbols []newmodel.SymbolEntryShort `json:"symbols"`
}

// FindSymbolRegexpInput is a Go regular expression matched against each
// declaration's entire source — doc comment, signature, and body.
type FindSymbolRegexpInput struct {
	Regexp string `json:"regexp"`
}

// FindSymbolRegexpOutput is every declaration whose source matches the
// regular expression.
type FindSymbolRegexpOutput struct {
	Symbols []newmodel.SymbolEntryShort `json:"symbols"`
}

// DiagnosticsWorkspaceInput takes no target: it reports the full
// workspace diagnostic inventory.
type DiagnosticsWorkspaceInput struct{}

// DiagnosticsWorkspaceOutput is every current diagnostic, sorted by
// target.
type DiagnosticsWorkspaceOutput struct {
	Diagnostics []newmodel.DiagnosticEntry `json:"diagnostics"`
}

// DiskReloadInput takes no target: it rebuilds the whole workspace.
type DiskReloadInput struct{}

// DiskReloadOutput is every target whose in-memory state was discarded:
// unflushed edits and pending deletions, never untouched files.
type DiskReloadOutput struct {
	Discarded []string `json:"discarded"`
}

func ListModules(workspace *newworkspace.Workspace) mcp.ToolHandlerFor[ListModulesInput, ListModulesOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, _ ListModulesInput) (*mcp.CallToolResult, ListModulesOutput, error) {
		out := workspace.ResolveModules()
		slices.SortFunc(out, func(a, b newmodel.PackageEntryShort) int {
			return cmp.Compare(a.Target, b.Target)
		})
		return nil, ListModulesOutput{Modules: out}, nil
	}
}

func ListPackages(workspace *newworkspace.Workspace) mcp.ToolHandlerFor[ListPackagesInput, ListPackagesOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, _ ListPackagesInput) (*mcp.CallToolResult, ListPackagesOutput, error) {
		var out []newmodel.PackageEntryShort
		pkgs := workspace.ResolvePackages(ctx, []string{})
		for _, pkg := range pkgs {
			out = append(out, pkg.PackageEntryShort)
		}
		slices.SortFunc(out, func(a, b newmodel.PackageEntryShort) int {
			return cmp.Compare(a.Target, b.Target)
		})
		return nil, ListPackagesOutput{Packages: out}, nil
	}
}

func ListFiles(workspace *newworkspace.Workspace) mcp.ToolHandlerFor[ListFilesInput, ListFilesOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListFilesInput) (*mcp.CallToolResult, ListFilesOutput, error) {
		var out []newmodel.FileEntryShort
		files := workspace.ResolveFiles(ctx, []string{in.Target})
		if len(files) == 0 {
			return nil, ListFilesOutput{}, ErrEmptyInput
		}
		for _, file := range files {
			out = append(out, file.FileEntryShort)
		}
		slices.SortFunc(out, func(a, b newmodel.FileEntryShort) int {
			return cmp.Compare(a.Target, b.Target)
		})
		return nil, ListFilesOutput{Files: out}, nil
	}
}

func ListSymbols(workspace *newworkspace.Workspace) mcp.ToolHandlerFor[ListSymbolsInput, ListSymbolsOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ListSymbolsInput) (*mcp.CallToolResult, ListSymbolsOutput, error) {
		var out []newmodel.SymbolEntryShort
		symbols := workspace.ResolveSymbols(ctx, []string{in.Target})
		if len(symbols) == 0 {
			return nil, ListSymbolsOutput{}, ErrEmptyInput
		}
		for _, symbol := range symbols {
			out = append(out, symbol.SymbolEntryShort)
		}
		slices.SortFunc(out, func(a, b newmodel.SymbolEntryShort) int {
			return cmp.Compare(a.Target, b.Target)
		})
		return nil, ListSymbolsOutput{Symbols: out}, nil
	}
}

func DescribeFiles(workspace *newworkspace.Workspace) mcp.ToolHandlerFor[DescribeFilesInput, DescribeFilesOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in DescribeFilesInput) (*mcp.CallToolResult, DescribeFilesOutput, error) {
		out := workspace.ResolveFiles(ctx, in.Targets)
		if len(out) == 0 {
			return nil, DescribeFilesOutput{}, ErrEmptyInput
		}
		slices.SortFunc(out, func(a, b newmodel.FileEntry) int {
			return cmp.Compare(a.Target, b.Target)
		})
		return nil, DescribeFilesOutput{Files: out}, nil
	}
}

func DescribeSymbols(workspace *newworkspace.Workspace) mcp.ToolHandlerFor[DescribeSymbolsInput, DescribeSymbolsOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in DescribeSymbolsInput) (*mcp.CallToolResult, DescribeSymbolsOutput, error) {
		out := workspace.ResolveSymbols(ctx, in.Targets)
		if len(out) == 0 {
			return nil, DescribeSymbolsOutput{}, ErrEmptyInput
		}
		slices.SortFunc(out, func(a, b newmodel.SymbolEntry) int {
			return cmp.Compare(a.Target, b.Target)
		})
		return nil, DescribeSymbolsOutput{Symbols: out}, nil
	}
}

func FindSymbolImplementors(workspace *newworkspace.Workspace) mcp.ToolHandlerFor[FindSymbolImplementorsInput, FindSymbolImplementorsOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in FindSymbolImplementorsInput) (*mcp.CallToolResult, FindSymbolImplementorsOutput, error) {
		if in.Target == "" {
			return nil, FindSymbolImplementorsOutput{}, ErrEmptyInput
		}
		resolved, out, err := workspace.FindImplementors(in.Target)
		if err != nil {
			return nil, FindSymbolImplementorsOutput{}, err
		}
		slices.SortFunc(out, func(a, b newmodel.SymbolEntryShort) int {
			return cmp.Compare(a.Target, b.Target)
		})
		res := FindSymbolImplementorsOutput{Symbols: out}
		if resolved != in.Target {
			res.ResolvedAliasTarget = resolved
		}
		return nil, res, nil
	}
}

func FindSymbolMethods(workspace *newworkspace.Workspace) mcp.ToolHandlerFor[FindSymbolMethodsInput, FindSymbolMethodsOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in FindSymbolMethodsInput) (*mcp.CallToolResult, FindSymbolMethodsOutput, error) {
		if in.Target == "" {
			return nil, FindSymbolMethodsOutput{}, ErrEmptyInput
		}
		resolved, out, err := workspace.FindMethods(in.Target)
		if err != nil {
			return nil, FindSymbolMethodsOutput{}, err
		}
		slices.SortFunc(out, func(a, b newmodel.SymbolEntryShort) int {
			return cmp.Compare(a.Target, b.Target)
		})
		res := FindSymbolMethodsOutput{Symbols: out}
		if resolved != in.Target {
			res.ResolvedAliasTarget = resolved
		}
		return nil, res, nil
	}
}

func FindSymbolReferences(workspace *newworkspace.Workspace) mcp.ToolHandlerFor[FindSymbolReferencesInput, FindSymbolReferencesOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in FindSymbolReferencesInput) (*mcp.CallToolResult, FindSymbolReferencesOutput, error) {
		if in.Target == "" {
			return nil, FindSymbolReferencesOutput{}, ErrEmptyInput
		}
		out, err := workspace.FindReferences(in.Target)
		if err != nil {
			return nil, FindSymbolReferencesOutput{}, err
		}
		slices.SortFunc(out, func(a, b newmodel.SymbolEntryShort) int {
			return cmp.Compare(a.Target, b.Target)
		})
		return nil, FindSymbolReferencesOutput{Symbols: out}, nil
	}
}

func FindSymbolRegexp(workspace *newworkspace.Workspace) mcp.ToolHandlerFor[FindSymbolRegexpInput, FindSymbolRegexpOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in FindSymbolRegexpInput) (*mcp.CallToolResult, FindSymbolRegexpOutput, error) {
		if in.Regexp == "" {
			return nil, FindSymbolRegexpOutput{}, ErrEmptyInput
		}
		out, err := workspace.FindSymbolsMatching(in.Regexp)
		if err != nil {
			return nil, FindSymbolRegexpOutput{}, err
		}
		slices.SortFunc(out, func(a, b newmodel.SymbolEntryShort) int {
			return cmp.Compare(a.Target, b.Target)
		})
		return nil, FindSymbolRegexpOutput{Symbols: out}, nil
	}
}

func DiagnosticsWorkspace(workspace *newworkspace.Workspace) mcp.ToolHandlerFor[DiagnosticsWorkspaceInput, DiagnosticsWorkspaceOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, _ DiagnosticsWorkspaceInput) (*mcp.CallToolResult, DiagnosticsWorkspaceOutput, error) {
		out := workspace.Diagnostics()
		slices.SortFunc(out, func(a, b newmodel.DiagnosticEntry) int {
			// Two cmps: many diagnostics share one target, message is the tiebreaker.
			if c := cmp.Compare(a.Target, b.Target); c != 0 {
				return c
			}
			return cmp.Compare(a.Message, b.Message)
		})
		return nil, DiagnosticsWorkspaceOutput{Diagnostics: out}, nil
	}
}

func DiskReload(workspace *newworkspace.Workspace) mcp.ToolHandlerFor[DiskReloadInput, DiskReloadOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, _ DiskReloadInput) (*mcp.CallToolResult, DiskReloadOutput, error) {
		out, err := workspace.Rebuild(ctx)
		if err != nil {
			return nil, DiskReloadOutput{}, err
		}
		slices.Sort(out)
		return nil, DiskReloadOutput{Discarded: out}, nil
	}
}
