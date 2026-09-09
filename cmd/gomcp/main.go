package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pedropaccola/gomcp/internal/store"
	"github.com/pedropaccola/gomcp/internal/tools"

	"github.com/pedropaccola/gomcp/internal/newtools"
	"github.com/pedropaccola/gomcp/internal/newworkspace"
)

const (
	Name         = "gomcp"
	Version      = "0.0.1"
	Instructions = "Structured Go coding tools operating on an in-memory AST of the workspace. " +
		"Never read, navigate, or modify Go source files (.go) through raw file I/O or shell " +
		"commands: the filesystem may be stale relative to this server's state. All reads and " +
		"writes must flow through these tools, so every change is AST-validated and answered " +
		"with compiler diagnostics. Diagnostics on write tools are scoped to what changed — an " +
		"empty field means nothing wrong there, not that the whole workspace is healthy. " +
		"Enumerators, describers, and finders (list_*/describe_*/search_*) carry no " +
		"diagnostics of their own — call diagnostics_workspace for the full inventory, or " +
		"diagnostics_packages/diagnostics_files/diagnostics_symbols for a scoped one. " +
		"Wherever a tool takes file_name, it's a hard match, not a hint: it must name the " +
		"exact file the target actually lives in, or the call is refused — list_files, " +
		"list_symbols, and the search_* finders already return it on every result, so resolve " +
		"there first rather than guess. A file can be Ignored (build-excluded by its own " +
		"compiler directives) and/or Generated (carries a \"Code generated ... DO NOT EDIT\" " +
		"marker) — both purely informational, surfaced by list_files/describe_files/ " +
		"describe_packages, never enforced: nothing stops reading or editing either kind, the " +
		"server only reports the fact. Comments must attach " +
		"to a declaration or sit directly above a package clause: one floating between " +
		"declarations is not part of the tracked syntax tree and can silently vanish under a " +
		"later edit. disk_reload discards every unflushed edit — call disk_flush first if you want to " +
		"keep them. Prefer refactor_move_symbol over edit_symbols when renaming: refactor_move_symbol propagates " +
		"the rename to every resolved reference across the workspace automatically; " +
		"edit_symbols' replacement only changes the declaration itself, leaving every other " +
		"reference to the old name broken until a diagnostics_workspace call happens to catch it."

	V2 = false
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, os.Kill)
	defer cancel()

	log.SetOutput(os.Stderr)
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	flagCwd := flag.String("cwd", "", "Workspace root directory")
	flagVerbose := flag.Bool("verbose", false, "Log go/packages loader output to stderr")
	flagDiagLimit := flag.Int("diagnostics-limit", 20, "Limit diagnostics rendered per write tool and scoped diagnostics_* tool; diagnostics_workspace always reports the full inventory.")
	flag.Parse()

	var cwd string
	switch {
	case *flagCwd != "":
		cwd = *flagCwd
		log.Printf("[Init] Using workspace root from command flag: %s", cwd)
	case os.Getenv("CLAUDE_WORKSPACE") != "":
		cwd = os.Getenv("CLAUDE_WORKSPACE")
		log.Printf("[Init] Using workspace root CLAUDE_WORKSPACE: %s", cwd)
	default:
		osCwd, err := os.Getwd()
		if err != nil {
			log.Fatalf("Fatal: failed to determine process CWD: %v", err)
		}
		cwd = osCwd
		log.Printf("[Init] Using workspace root from CWD: %s", cwd)
	}

	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		log.Fatalf("[Fatal] Failed to resolve absolute path for %s: %v", cwd, err)
	}

	var logf func(string, ...any)
	if *flagVerbose {
		logf = log.Printf
	}

	var server *mcp.Server
	if V2 {
		workspace := newworkspace.NewWorkspace(absCwd)
		server = mcp.NewServer(
			&mcp.Implementation{
				Name:    Name,
				Title:   Name,
				Version: Version,
			},
			&mcp.ServerOptions{
				Instructions: Instructions,
				InitializedHandler: func(ctx context.Context, _ *mcp.InitializedRequest) {
					if _, err := workspace.Rebuild(ctx); err != nil {
						log.Fatalf("[Fatal] Failed to bootstrap: %v", err)
					}
				},
			},
		)

		newtools.Register(server, workspace)
	} else {
		st := store.NewStore(absCwd, logf)

		server = mcp.NewServer(
			&mcp.Implementation{
				Name:    Name,
				Title:   Name,
				Version: Version,
			},
			&mcp.ServerOptions{
				Instructions: Instructions,
				InitializedHandler: func(ctx context.Context, _ *mcp.InitializedRequest) {
					if err := st.Bootstrap(ctx); err != nil {
						log.Fatalf("[Fatal] Failed to bootstrap: %v", err)
					}
				},
			},
		)

		tools.Register(server, st, *flagDiagLimit)
	}

	if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil {
		log.Fatalf("[Fatal] Server execution stopped: %v", err)
	}
}
