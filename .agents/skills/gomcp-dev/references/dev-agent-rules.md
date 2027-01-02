# The rules for each dev agent

## What to read first

- Before you change code, read `code-review.md`. Write code by its criteria.
- Before you change a comment or make a commit, read "Commits" of
  `code-review.md`.
- Before you change a test, read `tests.md`.
- Before you write a text or a name, read `language.md` and `glossary.md`.
  Write each text in STE.

## Files

- Work in the main checkout. Read and change the `.go` files with the tools of
  the gomcp server, by "Work through the gomcp server" of `AGENTS.md`.
- When a tool of the server cannot do a change, or gives a wrong or poor
  result, put the call and the result in your report. Do not hide it behind a
  file tool.
- When a change needs a file that is not in the scope of your brief, stop.
  Tell the agent that gave the brief.

## Changes

- Do not change code with a script or with `sed --in-place`. The server
  formats the code.
- After each change, read the doc comment of each declaration that you changed,
  and correct it. Remove a declaration that your change leaves with no user.
- After you change a name or move a declaration, search for the old name in
  the code, the comments and the texts.
- Run the tests before each commit, and before you say that a change is done:
  `disk_flush`, then `make test`. The fitness tests check the whole tree, and
  each failure gives the follow-up. Do not run these checks by hand.
- The size test can fail with no cause in your change. A dev agent with a
  brief does not act on its follow-up unless the brief asks for it.
- Give each new test a break test (see the glossary). Make its copy of the
  tree in a temporary folder, and change the copy with a shell command. The
  server does not see the copy.
- Stop only a process that you started, by its pid. Do not use `pkill`,
  `killall` or a name pattern.
- Never use `git stash`.

## Commits

- Commit only when the user or your brief asks for it. A dev agent never
  pushes.
- Write the subject as `<type>: <what changes>`, in lower case and in the
  imperative.
- Write a body when the subject does not give the reason. Tell why, in short
  paragraphs. Do not list each edit.
- Check the message before `git commit`, with the message on stdin:
  `go run ./scripts/commitcheck -`. It refuses an attribution line, such as
  `Co-Authored-By`. This rule wins over the default of Claude Code.

## Report

Give in the report:

- the sha of each commit;
- the result of the tests, with the message of each failure and the reason
  of each skip;
- the break tests;
- each item of the brief that you did not apply, or applied in part, and
  why.
