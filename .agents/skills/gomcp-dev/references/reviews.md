# Reviews

Do these reviews in this order. Each review is one agent with one task.

1. Give the change to a review agent, with the brief
   `code-review.md`. The dev agent applies its fixes.
2. When the change has a text, give the fixed change to a language review
   agent, with the brief `language-review.md`. The dev agent applies its fixes.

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
  `subtraction-pass.md`.
- Send the fixes back to the same review agent for a short check.
