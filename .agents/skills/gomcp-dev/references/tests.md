# Tests

Write a test that fails only when a behavior changes. A refactor that keeps
the behavior must not change a test. Do not test the same behavior two
times.

## Files

- `<name>_test.go` tests the file `<name>.go` of the same package. Its
  subject is the logic of that file.
- `<name>_integration_test.go` loads the sandbox. Name it after its subject.
- `testutil_test.go` holds the shared helpers of a package. Give a helper a
  `testing.TB` parameter.

## Unit tests of logic

Test a function of pure logic directly: the parse of a target, a signature,
the position of a diagnostic. Give it inputs, and check its result or its
error. Build the syntax from a source text in the test. In
`internal/newworkspace`, `parseGoFile` does this.

A file from `parseCheckedGoFile` has an empty `types.Info`. When a test needs
real objects, load a real module from `t.TempDir()`.

## Tests of a pipeline

A load, a mutation or a flush calls many functions in order. Do not check the
list of its calls. Check its results:

- the entries and the diagnostics that the tool gives;
- the files on disk after a flush, and their modes;
- the state after a failure: the workspace and the disk do not change;
- the error message.

Check the order of two steps only when a rule needs that order.

## The sandbox

`testdata/sandbox` is a module that has defects on purpose. It has a package
with type errors, grouped declarations, `iota`, generics, external test files
and files that the build excludes. When a feature needs a new shape, add the
shape to the sandbox.

A test never writes to the sandbox. A test that flushes copies it to
`t.TempDir()` first.

## Mocks

- Use the real `go/packages`, the real parser and a temporary folder. Do not
  mock a function of the same package.
- A test never reaches the network or the claude CLI. For the CLI, put a stub
  script first on the PATH.

## Fitness tests

Put a fitness test (see the glossary) in `tests/fitness/`, one file for each
check. Its failure message says what is wrong and the follow-up. A check of
the syntax uses `goFiles`, and does not parse the files again.

Add a check only after a real problem shows the need, and one at a time.
First look for a check of `go vet` that does the same. Give each check a test
with a breach, to show that it finds one.
