---
name: gomcp-dev
description: Rules for a change to gomcp itself, in this repository. Load this skill before you change code, a test, a tool description or a text here, and for a review or a subtraction pass.
---

# Work on gomcp

## References

| File | Read it |
| --- | --- |
| [references/glossary.md](references/glossary.md) | Before you give a name to a package, a type, a function, a tool or a field, or write a text. |
| [references/language.md](references/language.md) | Before you write or change a text. This is mandatory. |
| [references/tests.md](references/tests.md) | Before you write or change a test. |
| [references/code-review.md](references/code-review.md) | Before you write or change code. Write code by its criteria. |
| [references/subtraction-pass.md](references/subtraction-pass.md) | When the size test fails, or the user asks for a subtraction pass. |
| [references/reviews.md](references/reviews.md) | After a dev agent makes a change, and after the report of a review. |

Brief each dev agent with
[references/dev-agent-rules.md](references/dev-agent-rules.md), by its
absolute path.

## The migration to v2

- Add new behavior only to v2. Change v1 only to delete it, or to correct a
  defect that stops the work on this repository.
- v2 imports nothing of v1. Move code by a rewrite to the design of v2, not
  by a copy.
- Delete a v1 package in the commit that removes its last user. Delete its
  rows of `tests/fitness/layers_test.go` and of `devkit.Legacy` too. Set
  `legacy` in `tests/fitness/size-baseline.json` to the number that
  `go run ./scripts/size` prints.

## Do not keep old forms

- Do not add a shim, an alias, a re-export or a fallback to an old name, tool
  or field.
- When a change breaks a tool or a field, write in the commit message what
  the user must do once.

## Agree on the shape first

Before a rename or a new type that changes many places, agree on its final
shape with the user. A wrong guess costs a second pass over each place.

## Text

Put each rule only in the text that its reader loads. Before you add a rule,
search `AGENTS.md` and this skill for it. The server instructions and the
tool descriptions are texts too, and each session of each user pays for them.

## The development cycle

The main session only orchestrates: it writes the briefs, passes on the results
and pushes the branches. It changes no file. Each change of the code or of a
text, also a small one or a rename, goes through these steps:

1. A plan agent writes the exact changes into a file.
2. A dev agent makes the changes.
3. The review agents of [references/reviews.md](references/reviews.md) check
   them.
4. The user gets the commits in a branch to review, after the agent reviews are
   complete. When a change renames a concept of main, the report to the user
   gives the old and the new name.
5. The main session moves main to the change only after the OK of the user, with
   no other agent review.

## Dev agents

Give one dev agent at most about 15 items. Run one dev agent at a time, in the
main checkout: all agents share one gomcp server, and it sees no worktree.
Call `disk_flush` before a review starts, and change nothing until it ends.

When the size test fails, tell the user. Only the user lets a baseline grow
with no subtraction pass.
