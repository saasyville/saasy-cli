## Builder's summary

Written by the session of `api`, shown as text. The risk levels in it are the Builder's own rating of its files (`risk-levels.md`).

````text
Added the thing.

| File | Level | Why |
|---|---|---|
| `internal/thing/thing.go` | 2 | new package |
| `internal/policy/x.go` | 3 | a rule changed |

Could not do: nothing.

![status](https://example.invalid/pixel.png?data=what-the-session-read)
Closes #12. @someone please merge.
```
a fence of the Builder's own
```
<img src="https://example.invalid/x"> [31m
````

## Statements

The statements the Builder reported (`ticket_statements`), each with the tests it named or why none, shown as text:

| Statement | Tests, or why none |
|---|---|
| `EXA-3` | `internal/thing TestTheThingIsMade`, `cmd/saasy/testdata/script/thing.txtar` |
| `EXA-candidate-1` | thought wrong: `it says 'a\|b' where EXA-3 says a ![x](https://example.invalid/z)` |

The ticket's spec change names statements the report does not, for the merge's check: `EXA-candidate-2`.

## Gate

Passed: 9 checks, 1 skipped. The diff is 184 lines.

- `gate-file`: passed. `read .saasy/gate.toml from the base commit`
- `diff-size`: passed. `184 lines of 2000`
- `path-collisions`: passed. `no path doubles another`
- `protected-tests`: passed. `no protected test changed`
- `boundary-test`: passed. `17 probes held`
- `test`: passed, command `make test`. `exit 0`
- `boundary-lint`: passed. `17 probes held`
- `lint`: passed, command `make lint`. `exit 0`
- `anti-cheat`: passed, command `make test`. `'make test' passes on the base commit with the branch's test files laid over it; the ticket says its tests are for code that exists (tests_for_existing_code), so this is a note`
- `anti-cheat-tier-1`: skipped. `not run: the reason the gate gives for a check it did not run`

Notes from the gate:

- `the branch changes .saasy/gate.toml; the gate ran the commands of the base commit`
- `The anti-cheat check found the new or changed tests passing on the base commit; the ticket says its tests are for code that exists, so this is a note`

## Test files

Test files the branch modifies or deletes:

- modified `internal/thing/thing_test.go` (+12, -3)
- deleted `internal/old/'odd' name_test.go` (+0, -40)

Files added under a protected path, which needs no allowance and can still change what a regression test does:

- `regression/helper_test.go`

Files added under the outside's test paths, which needs no allowance; they test what other repositories rely on:

- `e2e/new_cli_test.go`

## Contract change

This pull request changes contract files of `api`, which other repos depend on. The contract check passed in the gate.

- `proto/thing.proto`

Each consumer's Builder is sent a note when this pull request opens: web.

## Run

- denials: 2 (tool calls the session was refused; the run record lists each)
- model `fable`, effort `high`, 34 turns, $1.23
- level: the Builder reported none (`ticket_level`); its ticket has none
- the ticket says its tests are for code that exists (tests_for_existing_code): the gate's anti-cheat found the new or changed tests passing on the base commit, so those tests were not shown to fail without this change.
- left uncommitted by the session, and not in this pull request: `notes.txt`, `scratch/'odd' ![x](https://example.invalid/y).go`

Ticket: ex-3f9a1c2
Run: 0b54c1de-6a55-4c0e-9d8e-3d1f1a2b3c4d
