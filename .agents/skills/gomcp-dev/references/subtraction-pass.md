# The subtraction pass

A subtraction pass removes or merges code, tests and text, and keeps the
behavior. It gives one name and one function to each concept. It reads
the pass scope (see the glossary), not a diff.

## Steps

1. Ask the user for an OK: the script starts one paid claude run for each
   run group. Build it with `go build -o bin/ ./scripts/subtraction`. Then run
   `bin/subtraction -output <report>` in the background: it can take one hour.
   A stop of `go run` does not stop the claude runs. When the user asks for a
   pass on all of v2, add `-all-areas`.
2. Give the candidates of the report to the user, who selects them. If the
   user tells you to select, select each candidate whose test you checked
   in the code. Give each other candidate to a review agent that has no
   part in the pass. Select it only if that agent says to apply it.
3. Give one dev agent whole run groups of the report, at most about 15
   selected candidates, and no other work. Split a run group only when it
   has more than about 15. Tell the dev agent to read this reference and to
   do step 4. Then do the reviews of its commits (see `reviews.md`).
   Start the next dev agent after the fixes.
4. The dev agent reads the file of a candidate and the code around it before it
   applies the candidate. It drops a candidate that "Not candidates" or "Rules"
   refuses. It applies only the selected candidates. It makes one commit for
   each run group, or for each part of a split run group. A comment change can
   need a second commit, by "Commits" of `code-review.md`. Its report gives each
   candidate that it dropped or applied in part, with the reason.
5. The main session tells the user these candidates. A dev agent adds a refused
   or dropped candidate to "Not candidates", with its reason, when a later run
   can propose it again. It does not add a reason that the list already gives.
6. After the last change, a dev agent runs `go run ./scripts/size -update`. It
   commits the new baseline, `tests/fitness/size-baseline.json`.

## Steps of a run

1. Read each file of the pass scope from start to end. Also read the files
   that use it and the tests that tell what it does. Read another file only
   where the concept check finds a hit in it.
2. In the pass scope, find the candidates of the list below. Do the
   concept check of `.agents/skills/gomcp-dev/references/code-review.md` on
   each concept of the pass scope.
3. For each candidate, give the file, the line, the change and the number
   of lines that it removes. Also give the test that shows that the
   behavior stays. Give its kind: "injected text" for an injected text
   (see "Injected texts first"), else code, test or text.

The pass is for v2 only. Do not read the v1 packages, which `Legacy` of
`scripts/devkit/size.go` lists, and leave them out of each search. A copy of
a concept in v1 is no candidate: the migration deletes v1. The branch for v1
in `cmd/gomcp/main.go` is no candidate too.

## Injected texts first

A line removed from an injected text saves its cost at each start of each
session that gets it. The row "injected text" of
`.agents/skills/gomcp-dev/references/glossary.md` names these texts. The
server instructions, the tool descriptions and the schemas cost the most: each
user of gomcp pays for them. Look for these candidates first:

- A fact that a tool description gives, and that the schema, the tool name or
  the server instructions also give.
- A fact that an agent can learn from the result or the error of a tool.
- A rule that only one agent needs, in a text that all agents get. Move it to
  the text of that agent.
- A fact that an agent can read on demand, in a reference or a doc comment.
  Keep a pointer in the injected text.
- An example, a history or a reason that does not change what the agent does.

## Candidates

- Two or more functions, types, tests or texts that do the same steps with
  other values or other names. Give the steps one function or one text, with
  the values as parameters, and make each place use it.
- A branch for a case that no caller reaches, or that no user or agent meets
  in normal work. First make sure that the case does not come from an
  interface, a cancelled context or a module with errors.
- A check or a warning that another check already does.
- A function with one caller and one line, when its name tells nothing that
  the call does not tell. Put its line in the caller.
- A parameter that no caller gives, or a result that no caller reads.
- An exported name that no other package uses. Make it private, or remove it.
- An interface with one implementation.
- A type that only copies the fields of another type.
- Two names, two functions or two places that read or write one concept.
  Keep one name and one function.
- One concern in two or more places. Give it one subject home, and add its
  row to `subjects` in `tests/fitness/subjects_test.go`.
- A function of our own that the standard library or `golang.org/x/tools`
  already has.
- A swap of one idiom for another that makes the code simpler, also when it
  saves only one line. The swap removes a nested level or a flag, or it
  replaces a loop with a function of the standard library.
- A rule that two texts give. Keep it in one text.
- A test that only checks the order of calls, or that another test covers.
- A comment that tells what the next line does, when the name already tells
  it.
- A complex signature: a flag that switches what the function does, or a long
  list of parameters. Split the function. For a parameter that only one
  caller gives, move its value to that caller.
- Two functions of a pair that are not symmetric, for example a read and its
  write, or a parse and its format. Give them names that differ
  only in the verb, the same parameters and the same shape.

## Not candidates

- A merge or a move that does not make the code shorter. Exceptions: a merge
  of one concept, and a move into its subject home. Count the lines that the
  new function adds.
- A merge that gives a function a complex signature (see "Candidates").
- A merge of two simple loops over the same list into one loop that does two
  things. Two loops with one task each are simpler to read.
- A swap of one idiom for another that does not make the code simpler (see
  "Candidates").
- A rewrite of a test that makes it less exact. The test can then miss a
  break.
- A rewrite of a test that tells less when it fails. For example, without
  `t.Run`, a `t.Fatal` in one row stops the rows after it.
- A shared test fixture in place of a few lines of a test, when the fixture
  does more than the test needs. The test then does not show what it needs.
- A check of an error that later code also catches, when the message of the
  check tells more about the cause or what to do.
- An early return that prevents a read which can fail, also when the result
  is the same without it.
- A check at run time, or a bullet of "Candidates", that a fitness test
  covers only in part.
- A function whose name or doc comment gives a concept or a reason that the
  call site does not give.
- A comment that gives a precondition, or the reason for an exception.
- A comment that tells why the code discards a result. Without it, the
  discard looks like a mistake.
- An inline that makes the call site harder to read.
- An inline that moves a fact out of the package that owns it.
- An inline of one function of a pair (see "Candidates").
- A name that the next planned task uses. For v2, first read the `PLAN-*.md`
  files and `mutation-pipeline.md` in the root of the main checkout. An example
  is `ClearDirty`, which the flush needs.
- A text that "repeats" another text, when one of its facts is not in the
  other text. Compare fact by fact. Remove only the facts that the other
  text gives.
- The removal of a fact from an injected text, when a commit added the fact
  after a real failure. This applies only when no other text gives the fact.
  Before you propose the removal, read the commit that added it.
- A list in a rule that names what the rule forbids. Without the list, the
  reader does not know what the rule covers.
- A test, a table row or a literal of a test, when only it catches a break of
  the code. The agent that applies or reviews the candidate breaks the code
  for that input or literal.
  - A break that two tests catch does not show that one test covers all of
    the other.
  - A test that takes a value from the code does not catch a change of that
    value.
  - A break that adds a condition to the code is no reason to keep a test.
    Change or remove a condition or a value that the code has.

## Rules

- Do not change the behavior of a tool, a script or a message. Exception: a
  move into a subject home can change the error text, when each caller
  changes to match in the same commit.
- Do not add code, a test or text. Exceptions: add a test when no test shows
  that the behavior stays. A merge of one concept can add lines. A move into
  a subject home can add the subject home and its row.
