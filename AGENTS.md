# saasy-cli

saasy's code: the `saasy` command, the daemon, the MCP bridge, and the templates that Builders run with. One Go module builds one binary. This file holds what you need to work here.

## Commands

- `make build` writes `bin/saasy`. `make install` installs it in `~/go/bin`, or in `$GOBIN`.
- `make fmt` mends the formatting that `make lint` checks.
- From a terminal, run a built saasy on a scratch root, never on your real one: `bin/saasy --root <scratch folder> init`. A Builder's session cannot run it.

## Testing

The gate runs the commands of `.saasy/gate.toml`, read from the base commit, and both test tiers whole. Before you hand off, run these:

1. `make lint`, whole. It runs `go vet` for Linux and the host, checks `gofmt`, and runs `go tool exhaustive` with the integration tag. Switches over this module's types must name every value, even with a default case. Where naming them would be harder to read, leave values out on purpose: write `//exhaustive:ignore` on the line above the switch, with the reason after it.
2. `go vet -tags integration ./cmd/... ./internal/...`, whole. The vet runs in `make lint` leave out the integration tier's test files, and your change can break one in a package you did not touch.
3. `make test`, the fast tier, whole. It takes about three minutes.
4. `make test-integration PKGS="./internal/<a>/ ./internal/<b>/"`, the integration tier, over the packages your change touches. Leave the whole tier to the gate, because it takes ten minutes or more. Give `PKGS` after `make`, because a value set before it is ignored.

A change that touches no Go package needs the first two alone.

Your change touches a package when it changes one of the package's files, or a file that the package's tests read, such as one under `testdata/`, a template under `internal/templates/tree/`, `.saasy/gate.toml`, or `.saasy/risk-areas.toml`. When you reword a log line, a message, or a comment that saasy writes on a ticket, search `cmd/` and `internal/` for the old words. A package whose tests hold them is touched too.

- **One test,** of either tier: `make test-run RUN=<regexp> PKG=./internal/<pkg>/`.
- **The race detector,** for a change to the daemon's goroutines or to what they share: `go test -race ./internal/daemon/ ./internal/ticket/`. With `-tags integration`, add `-timeout 45m`, because Go's own limit of ten minutes is too short.

### In a Builder's session

- Run the integration tier in the background, because one package can take longer than a command may.
- A passing tier does not show what it skipped. Some tests skip in a session because they need what it closes, such as a terminal or a port. Those named `TestReal...`, `TestARealCodex...` in `internal/runner/codex`, and `TestASessionAnswersFromTheScaffoldAndProtocolAlone` in `internal/templates` need a real vendor's program or the real sandbox. When your change touches what a skipped test checks, name the test in your summary, so that the Chief can run it from a terminal. Its comment, or its fixture's, says what it needs.
- A session cannot check out another commit.
- When your prompt carries a failed gate check, the check's output is cut to its end. Run each failing test it names again with `make test-run`. Where the cut hides a package's result, run the integration tier over the packages you touched and those that import them, a few at a time. Say in your summary what you could not tell.
- Every `go` command prints `error acquiring upload taken: ...`, and `make build` may print `writing stat cache: ... operation not permitted`. Both are harmless. The sandbox closes Go's own folders.
- Write a character that no one sees as `string(rune(0x2028))` in a test. The session's file tools turn a typed `\u` escape into the character itself, and a later edit cannot match the line.

### Writing tests

- Give a test that runs git the `integration` build tag. One that makes a charter with `testutil.Charter` runs git too. The fast tier must pass with no git, no network, and no vendor's program.
- Use the shared fixtures in `internal/testutil`. Play a host with `testutil.NewPipeHost` and never on a port, because neither a session nor the gate can bind one. Make a repository that a test pushes into with `testutil.BareRemote`, which keeps git's housekeeping from starting there.
- A test that sets a package variable puts it back in its cleanup and does not run in parallel. Before you add a test to `internal/run` or `internal/ticket`, read "Go's tests" in `.saasy/blueprints/knowledge/gotchas.md`, which says what else keeps a test from running in parallel.
- `go test ./internal/<pkg>/ -update` rewrites a package's golden files. Read the diff before you commit it.
- Make up what test data names: machines such as `host-a`, ticket IDs with the reserved prefix `ex-`, and a vendor's usage numbers.

## Layout

- `cmd/saasy/` sets the process up and registers each feature's commands. Put no other logic there.
- `internal/<feature>/` holds one feature: its types, its files on disk, its logic, and its commands in `cmd.go`. Commands that need a package which imports the feature go in a package of their own, as `templatescmd` and `credentialscmd` do.
- Features import `internal/cli` and `internal/config`. `internal/cli` and `internal/testutil` import no feature. Before you add an import between packages, read "Import rules the code keeps by hand" in `.saasy/blueprints/knowledge/architecture.md`.
- `internal/templates/tree/` holds the templates, which are embedded in the binary.

## Conventions

Hold every change to these, even where older code does not follow them yet.

- Write a trap that no one spot can show in `.saasy/blueprints/knowledge/gotchas.md`. Give no folder an `AGENTS.md` of its own.
- saasy can stop at any point. Write a file whole or not at all. Test what the next start finds if saasy stops halfway through the write.
- Every command honours `--json` through `cli.Output.Emit`. The exception is a command whose output has a format of its own, such as a hook's answer or an export. A new result under `--json` is a value of a named type and an object, never a map of loose values and never a bare list.
- A command's error goes out through `cli.Fail`, which with `--json` writes its code, its message, and its hint (`cli.ErrorValues`). Give a new error a code: a constant beside the feature that gives it, and a row in `internal/cli/errorcodes.go`. Change or retire a released code only where a ticket says so.
- Take every path under the config root from `config.Paths`. Never join `~/.saasy` by hand.
- A gate failure names its check and its command.
- Log with `slog`. Use `fmt.Print` for a command's output alone.
- Take color from `cli.Palette`, never from an escape code. Red is for errors and failures, yellow for warnings and waiting states, green for healthy states, bold for identifiers, dim for labels, and cyan for a cross-reference, such as another ticket's ID. Pad a column before you color it. Never color JSON or a hook's output.
- In the pull request's summary, name the test for each acceptance item, because a test's name does not say which item it checks.
