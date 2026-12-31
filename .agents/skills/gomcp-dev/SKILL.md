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

Brief each dev agent with
[references/dev-agent-rules.md](references/dev-agent-rules.md), by its
absolute path. Read it before you change a file: its rules apply to you too.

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

## Reviews

Give one dev agent at most about 15 items. Run one dev agent at a time, in the
main checkout: all agents share one gomcp server, and it sees no worktree.
Call `disk_flush` before a review starts, and change nothing until it ends.

When the size test fails, tell the user. Only the user lets a baseline grow
with no subtraction pass.

Before a change goes to main, review it in this order. Each review is one
agent with one task. A change goes to main only with the OK of the user.

1. Give the change to a review agent, with the brief
   `references/code-review.md`. Apply its fixes.
2. When the change has a text, give the change with these fixes to a
   language review agent, with the brief `references/language-review.md`.
   Apply its fixes.

Tell each agent to read its brief, by its absolute path.
Give it what the brief asks for.

After a report:

- Apply each must-fix finding.
- Apply each should-fix finding and each note, with one exception. Do not
  apply a finding that is wrong, makes the change harder to understand, or
  adds complexity for a small gain.
- For a finding with a glossary cause other than none, correct the glossary
  row first. Then make the text agree with the row.
- Give the user each finding that you did not apply, with its reason.
- Apply a removal that the review agent lists, if the tests show that the
  behavior stays. For a removed test, obey "Not candidates" of
  `references/subtraction-pass.md`.
- Send the fixes back to the same agent for a short check.
