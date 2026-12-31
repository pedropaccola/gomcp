# The rules for text

Write each text in Simplified Technical English (STE, after ASD-STE100). This
applies to `AGENTS.md`, this skill, the doc comments and the comments. It also
applies to the error messages, the server instructions, the tool descriptions
and the commit messages.

The README keeps its own style. Change an old doc comment to this style only
when you change its declaration.

- Write short sentences: at most 20 words in an instruction, and at most 25
  words in a description.
- Write one instruction in one sentence.
- Use the active voice and the simple present tense. Write "The loader reads
  the file", not "The file is read".
- Keep the articles: "the target", "a package".
- Do not use an -ing form as a noun or as an adjective when another word is
  possible.
- Use the terms of [glossary.md](glossary.md). Do not use a synonym to vary
  the text.
- Do not use vague words: "and more", "some", "etc.", "properly".
- Make each statement true. Before you write what code does, read the code.
- An error message says what is wrong, and then what to do. When only the user
  can correct the cause, it ends with "Tell the user."
- Tell what the code does now, not its history. The commit messages have the
  history.
- In a commit subject, add `!` after the type for a change that breaks a tool
  or a field.
