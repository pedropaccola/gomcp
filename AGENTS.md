# gomcp

gomcp is an MCP server that gives coding agents a Go workspace through
tools on declarations. It has no tool that reads raw files. It keeps the
workspace in memory: the source, the syntax trees and the types. It answers
each change with the diagnostics that the change caused. `README.md`
explains the idea.

Load the skill `gomcp-dev` before you change code, a test or a text here. It
has the rules for code, tests, texts, reviews and subtraction passes.

## State

The repository holds two implementations. `V2` in `cmd/gomcp/main.go`
selects one of them.

- v1 is complete, and the server runs it now. Its packages are
  `internal/tools`, `internal/store`, `internal/workspace`,
  `internal/disk` and `internal/model`. The test helpers
  `internal/testutil` and `internal/storefixture` belong to it.
- v2 replaces it. Its packages are `internal/newtools`,
  `internal/newworkspace`, `internal/newmodel` and `internal/loader`. It
  has the read tools and `disk_reload`. It has no other write tool yet.

The goal is to complete v2 and to delete v1. The plans for v2 are the
`PLAN-*.md` files and `mutation-pipeline.md` in the root of the main checkout.
Git does not track them, so a worktree does not have them. The doc comments
tell what the code does now. When a text and the code disagree, the code is
correct.

## Commands

- `make test` runs vet, all the tests and the fitness tests.
- `make fitness` runs only the fitness tests. It takes seconds.
- `make test-short` skips the load of this repository in the v1 tests.
- `make test-race` is for a change to a lock or to concurrent code.
- `make tidy` formats the code and tidies the modules.

The other targets are in the `Makefile`. The tests run `go list` and
type-check real modules, so they take seconds, not milliseconds.

`benchmark/` is a module of its own. The commands above do not reach it.

## Work through the gomcp server

The work on gomcp uses gomcp. This finds the defects of the server, so the
settings ask the user before a file tool reads or edits a `.go` file. This
applies to each agent too.

- Read and change the `.go` files with the gomcp tools, not with file tools.
  Exception: use file tools in `testdata/sandbox` and `benchmark/`. They are
  modules of their own, and the server does not load them.
- Call `disk_flush` before a `make` target and at the end of a turn. The
  `make` targets read the disk, and a reconnect discards each edit that is
  not flushed.
- Call `disk_reload` after a git operation or a change on disk. It also
  discards the edits that are not flushed.
- The server runs the binary of its start, not your working tree. Reconnect
  to see a change to its behavior or its schemas.
- Change types before their users, and helpers before their callers. Put all
  the changes of one declaration into one edit. The diagnostics then list
  the places that you must change.
- Tell the user at once when a tool gives too much, too little or something
  that its description does not say. This feedback improves the tools.

## Security

The server is a local tool on stdin and stdout, with no network listener. It
writes only below the workspace root (`-cwd`, else `CLAUDE_WORKSPACE`, else
the current folder). It reads the workspace and the source of its
dependencies. It loads them through the Go toolchain, with the same trust as
`go build`. Only the toolchain uses the network, to get modules.
