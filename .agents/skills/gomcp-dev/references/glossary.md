# Glossary of gomcp

Use these words in code, tools, tests, texts and commit messages. Each word
has one meaning. The column "Not" gives the words that you must not use for
the same concept.

When a word in v2 or a text does not agree with this glossary, the glossary
is correct. Change the code or the text, or tell the user. v1 keeps its own
words until its deletion. Keep the glossary short.

Do not add a word when a word of the glossary has the same meaning. Add a new
concept in the commit that first uses it. When a word has a name in the code,
give it after "In code:".

## The workspace

| Word | Meaning | Not |
| --- | --- | --- |
| workspace | The Go packages below the workspace root, with their modules, in memory. In code: `Workspace`. | project, repository, store |
| connected module | A module that a load type-checks: the module of the workspace root, or a module below the root that the active go.work file or a local replace directive connects, directly or through other modules. Each other module is readable, with no types. In code: `connectedModules`. | nested module, linked module |
| target | The text that names a package, a file or a symbol to a tool. Its scope is the narrowest of the three that it names. In code: `Target`, `TargetScope`, `ParseTarget`. | address, path, id |
| internal package | A package of the workspace: all the Go files of one folder. In code: a `Package` of `internalPkgs`. In the loader, a `workspacePackage` is only a package that go list gives. | local package |
| external package | A dependency, which the server loads at its first use and never changes. In code: a `Package` of `externalPkgs`, with `IsExternal`. | dependency package |
| normal file | A Go file of a package that is not a `_test.go` file. | production file, source file |
| Test file | A `_test.go` file with the package clause of the folder's package (`package foo`): `TestGoFiles` in go list. In code: `Test`; `test` starts an unexported name. | in-package test, internal test |
| XTest file | A `_test.go` file with `package foo_test`: `XTestGoFiles` in go list. The XTest files of a folder make its XTest package. In code: `XTest`; `xTest` starts an unexported name. | external test, `xtest` |
| `_test.go` file | A Test file or an XTest file. In code: `TestOrXTest`. | test file |
| symbol | One name that a top-level declaration or a method declares. A grouped declaration holds many symbols. "Declaration" is the Go syntax. In code: `Symbol`, `SymbolKind`. | member, decl |
| diagnostic | A problem of a load, a parse or a type check. The tools give it at a target. In code: `loader.Diagnostic`, `DiagKind`. | error, issue |
| entry | One item of the output of a tool. In code: the `Entry` types of `newmodel`. | dto, row |

## Loads and changes

| Word | Meaning | Not |
| --- | --- | --- |
| load | One read of packages from the disk and the overlay. In code: `loader.Load`, `LoadExternal`. | fetch, scan |
| snapshot | The packages of the workspace after one load or recheck. It never changes. In code: `loader.Snapshot`. | package set, state |
| recheck | The step that makes a new snapshot from an old one and changed files. It type-checks only the packages that the change can affect. In code: `Recheck`. | reload, narrow load |
| install | The step that puts the packages of a snapshot or of a load into the workspace. In code: `InstallInternal`, `InstallExternal`. | register |
| rebuild | A load and an install of the full workspace. The tool is `disk_reload`. In code: `Rebuild`. | bootstrap, refresh |
| overlay | The content in memory that wins over the disk in a load or a recheck. It also tells which files are deleted. In code: the field `overlay` of `Snapshot`. `OverlayFS` has only the targets of the dirty and the deleted files. | vfs, buffer |
| dirty | Said of a file with content in memory that is not on disk. In code: `MarkDirty`, `DirtyPaths`. | modified, unsaved |
| mutation | A change of the workspace by a write tool: a create, an edit, a move or a delete. | - |
| flush | The write of each dirty file and each deletion to the disk. The tool is `disk_flush`. | save, sync |
| finder | A tool that looks for symbols by a condition. In code: the `Find` methods. | search, scanner |

## The development of gomcp

| Word | Meaning | Not |
| --- | --- | --- |
| v1, v2 | The two implementations in the repository. In code: the constant `V2`; the packages of v1, `devkit.Legacy`. | old, new (alone) |
| main session | The Claude Code session that the user talks to. | coordinator |
| dev agent | A Claude Code agent that changes this repository. A plan agent or a review agent is not a dev agent. | subagent (alone) |
| injected text | A text that a session gets at its start. For a user of gomcp: the server instructions and the listed tools. For the work on gomcp: `AGENTS.md`, this skill and the briefs. In code: `devkit.ContextFiles`. | context, start text |
| review level | The level of a finding: must-fix, should-fix or note. | severity |
| break | A temporary change of the code that shows which tests catch it. A break test makes a break in a copy of the tree, makes sure that the test fails, and deletes the copy. | mutation |
| fitness test | A test in `tests/fitness/` that checks the whole tree, not one package. | lint step |
| size group | A part of the repository whose lines have a limit. In code: `devkit.Groups`. | - |
| size test | The fitness test that fails when a size group or an injected text grew past its limit. In code: `size_test.go`. | - |
| pass scope | The files that a subtraction pass reads: the files of each growth past a limit, else the two largest injected texts. In code: `devkit.PassScope`. | - |
| area | One part of v2 that one run of a pass on all areas reads. A new v2 package goes into an area. In code: `areas`. | - |
| run group | The size group, the injected text or the area that one headless run reads. In code: `runGroups`. | group (alone) |
| candidate | One change that a run of the subtraction pass proposes. | - |
| subject home | The packages that alone do one concern, for example `internal/loader` for the package loads. In code: `subjects` in `subjects_test.go`. | owner |
| sandbox | The module `testdata/sandbox`, with defects on purpose, for the tests. | fixture repo |
