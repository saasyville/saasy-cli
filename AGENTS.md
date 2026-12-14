# saasy-cli

saasy's code: the `saasy` CLI, the daemon, the MCP bridge, and the templates builders run with. One Go module, one binary. Design truth lives in the studio, under its `blueprints/`; this file holds only what you need to work in this repo.

## Commands

- `make build` → `bin/saasy`, its version from `git describe`; `make install` → `~/go/bin/saasy` (or `$GOBIN`)
- Testing, linting, and typechecking: the section on testing below.
- The test and lint targets color their output on a terminal only, and not when `NO_COLOR` is set or `TERM` is `dumb`; piped or captured, it is plain text. `COLOR=always` (`make test COLOR=always`) forces color whatever the terminal, `NO_COLOR`, and `TERM`.
- Run against a scratch root, never your real one: `SAASY_HOME=/tmp/saasy-scratch bin/saasy init`

## Testing

What the gate runs is `.saasy/gate.toml`, read from the base commit; this section is how to run it all by hand, and the traps behind its lines are in `.saasy/blueprints/knowledge/gotchas.md`. Before it hands off, a ticket runs every command its change reaches. Say here how the repository is tested, never when it was: a run's date, its times, and what it found belong in git's history and the pull request's summary.

| What | Command | Notes |
|---|---|---|
| Fast tier | `make test` | Every `_test.go` with no build tag: the gate's `test`. It passes offline, with no `git` or vendor CLI on the path. About three minutes; `internal/runner/claudecode` and `internal/gate` are the slow packages. |
| Integration tier | `make test-integration` | Adds the files tagged `integration`: every test that runs git, and those that need a charter fixture (`testutil.Charter` runs git). Needs git 2.45.1 or newer on the PATH, and runs under a 45-minute timeout, since the real-CLI tests start sessions. As long as its slowest package, `run`, then `ticket`, since go runs the packages side by side. `PKGS="./internal/<a>/ ./internal/<b>/"` narrows it. The gate's `test_tiers`. |
| Integration tier, uncached | `go test -tags integration -timeout 45m -count=1 ./cmd/... ./internal/...` | A second `make test-integration` with nothing changed replays go's test cache. |
| One test | `make test-run RUN=<regexp> PKG=./internal/<pkg>/` | Verbose, integration tag on, cache off. |
| Lint | `make lint` | `make vet-linux` first, `GOOS=linux go vet` over the module, which builds the Linux half of the files kept by platform (the broker's peer check, the terminals, the policy's sweep) that `go vet` on a Mac leaves out, in about as long as `go vet`; then `go vet` and a gofmt check. `make fmt` fixes formatting. |
| Typecheck | `go vet ./cmd/... ./internal/...` | The gate's `typecheck`; `make lint` runs it. |
| Typecheck, integration files | `go vet -tags integration ./cmd/... ./internal/...` | Builds the files tagged `integration`, which the gate's typecheck and `make lint` leave out. |
| Race | `go test -race ./internal/daemon/ ./internal/ticket/` | For any change to the daemon's goroutines or to what they share (`ticket.Service`, `Children`); about two minutes a package. With `-tags integration` it adds the daemon's integration tests and takes `-timeout 45m`: over `./internal/run/` it takes about ten minutes, go's default limit. |

- **Fast.** The code host's tests and the daemon's poll's play the host with an `httptest` server reached through an in-memory pipe, never a port (`testutil.PipeHost`), so they pass inside a session's boundary and the gate's. The retries' waits are their packages' seams (`vcs`'s `clock` and `pause`, `codehost.App.pause`), so no row sleeps. Run the tier whole before a commit that changes the words of a log line or of a comment saasy writes on a ticket: a row in another package may hold them.
- **Integration.** Run it before calling a step done; the fast tier does not see its failures. `internal/testutil`'s fixtures pin git's identity and hooks, so the machine's config never leaks in, and turn git's housekeeping off: a test that builds a `vcs.Repo` over a folder of its own passes it through `testutil.NoHousekeeping`, and a repository a test pushes into takes the keys in its own config (`testutil.BareRemote`), since a push's receive-pack reads the config where it runs. `TestNoTestStartsGitsHousekeeping` holds the tests' own git and the `vcs.Repo`s they build to it, never a push's target or the git production code starts. The gate runs the tier after `test` on every branch, and again in the anti-cheat on the base, each run under its own `check_timeout` (fifteen minutes by default), about six minutes from a cold cache; the real-CLI tests and the other gated tests skip there as in a session.
- **Real CLI.** The tests named `TestReal...`, and the others their packages' `AGENTS.md` name, start a real vendor CLI and spend tokens or credit. They skip unless their variables are set, and a Builder's session cannot run them: the Chief runs them from a terminal after `make install`, by the commands their package's `AGENTS.md` gives.
- **Names.** Every test is named for what it checks (Conventions). One name may stand in several packages, each its own part of one acceptance item, each comment naming where the others are.
- **Fixtures.** Golden files sit under a `testdata/` folder, which `test_files` counts as tests; `go test ./internal/<pkg>/ -update` rewrites a package's: read the diff before committing it. A fixture that needs a ticket ID takes the reserved `ex-` prefix. A test that reaches a run's start gives it a home folder of its own (`credentialscmd`'s `machine`, `run`'s `home`), since the start refuses one it cannot list, as a session's own is. A test binary that reads the records' views or their export plants the retry table first, and a test plays the machine's return of a ticket by `returned_by` and `round_runs`, never by the counts alone. A test names its machines with made-up names such as `host-a` and `host-b`, never a real machine's, and a vendor's usage numbers in test data are made up.

### In a Builder's session

- A long run, `make test-integration` above all, goes in the background, its output read when it ends. Piped through `grep`, it exits with grep's status: read its output for `FAIL`.
- Time a run by stamps in its own command (`date +%H:%M:%S && go test ... && date +%H:%M:%S`): a stamp taken after a wait bounds it from above only.
- A `RUN` regexp holding `\|` is refused as a pipe, and one holding `$` as a variable: run each name on its own, leave the anchor off, or quote the alternation (`"A|B"`), which `go test` takes.
- The integration tier passes with no variable set, but where git is macOS's `xcrun` shim four rows that read git's combined output fail on the shim's words: `internal/vcs/AGENTS.md` and `internal/ticket/AGENTS.md` name them, to be run from a terminal.
- `go mod tidy` fails: it verifies a test dependency of `filippo.io/age` against the checksum database, which a session cannot reach (Boundaries). The build under the session's `GOFLAGS=-mod=mod` may move a module between `go.mod`'s blocks by itself.
- A session cannot run `saasy scan`: search its added lines (`git diff origin/main -U0`) for the patterns its ticket gives. The check is the gate's leak scan, which also reads the charter's private words.
- ripgrep reads `-E` as an encoding, not as grep's extended syntax: give a pattern with `-e` (`rg -n -w -e '<pattern>' --glob '!*_test.go' internal/run/`), and count a base's lines with `git grep -c -w -E '<pattern>' origin/main -- <paths>`.
- A session cannot check out another commit or clone the repository: count a base's tests from its tree, `git grep -c -E '^func (Test|Benchmark|Fuzz|Example)' <base> HEAD -- '*_test.go'`. That count holds each `TestMain` and the test sources `internal/runner/claudecode`'s real-session probes keep in strings, which `go test -list` leaves out.
- Show that a new row fails without its change by running it against a mutation: the change taken out, or the check it holds turned off.
- Spell a character no one sees in a test's string as `string(rune(0x2028))`: the session's file tools write a typed backslash-u escape as the raw character, and their edits then cannot match its line.
- Every `go` command prints `error acquiring upload taken: statting token file ... operation not permitted` once, in Go's own spelling, and `make build` may add `go: writing stat cache: ... operation not permitted`: the sandbox refuses Go's telemetry and module cache, and neither changes the exit status.

### Packages with an `AGENTS.md` of their own

Each holds its package's own testing detail: a real-CLI test's command and what it spends, the rows that run on one platform alone, and what skips in a session with the terminal command that runs it. `cmd/saasy`, `internal/architect`, `internal/charter`, `internal/codehost`, `internal/config`, `internal/credentials`, `internal/daemon`, `internal/gate`, `internal/passphrase`, `internal/pin`, `internal/policy`, `internal/run`, `internal/runner/claudecode`, `internal/runner/codex`, `internal/runner/codex/broker`, `internal/scancmd`, `internal/ticket`, `internal/vcs`.

## Layout

- `cmd/saasy/` holds the process's setup and the `version` command, and wires the rest: `main` and `newRoot` set up the signals, the global flags, the logging and its level from the config, the scrub of secrets from the environment at a command's start (the setup token's variable at every command, the publishing App's key's pair at every command but one that publishes, the reviewer App's key's pair at every command but `serve`, and, where the config root resolves and the config reads, the accounts' secrets at every command but one carrying `cli.OwnSecrets`, which takes them out itself), and the hooks that keep `config` free of `charter` and `ticket` free of `run`, then register each feature's commands. No other logic goes there.
- `internal/<feature>/` owns its types, persistence, logic, and, where it has commands, the `cmd.go` that registers them. Where those commands need a package that imports the feature, they are a package apart: `templatescmd` and `credentialscmd`, whose commands open a project's charter, and `charter` imports `templates` and `credentials`. Features import `internal/cli` and `internal/config`; `internal/cli` and `internal/testutil` import no feature.
- `internal/templates/tree/` holds the templates, embedded with `go:embed` and rendered when a command needs them; a project may override some in its charter. `saasy init` installs none: it creates the config root's folders and a starter config.

## Conventions

- Every command honours the global `--json` flag through `cli.Output.Emit`. The exceptions write a format of their own: the hooks' answers to the harness (`hook guard`, `hook size-budget`), the bridge's (`mcp-bridge`'s MCP on stdin and stdout, the answer of `bridge <call>` as JSON), `gate-exec`'s status line, `confine-check`'s report, `start-in`, whose output is its program's, the exports (`ticket export` as JSONL, `records export` as CSV or JSONL), the diff of `review --diff-only`, the run ID line of `run --unattended` before its result, and what a command shows and asks at a terminal before its result (`charter apply`, `roster add` and `update`, `login claude`, `login chatgpt`).
- Every path under the config root comes from `config.Paths`. Never join `~/.saasy` by hand.
- Errors say why and what is allowed instead. A gate failure names the check and the command.
- Tests sit beside the code. A new test is named for what it checks, with no spec, decision, ticket, or pull request in its name: `TestIndexRebuildSkipsInvalidFiles`. Since the name no longer says which acceptance item a test checks, the pull request's summary names the test for each. A test already named with an ID keeps that name until a rename ticket renames them all at once; a change that edits such a test leaves its name as it is. Table-driven when there are several cases. Shared fixtures in `internal/testutil`.
- Logging is `slog`; no `fmt.Print` outside command output. It prints on stderr through `cli.LogHandler`, in the same shape as `out.Warnf` and `out.Errorf`; `saasy serve` writes it as JSON to the daemon's log, and through the handler too on a terminal.
- Color comes from `cli.Palette` only, never a hand-written escape code: red for errors and failures, yellow for warnings and waiting states, green for healthy states, bold for identifiers, dim for labels, cyan for a cross-reference, such as another ticket's ID. Pad a column before coloring it. JSON output and hook output are never colored.
- Commits carry the trailer `Saasy-Ticket: <id>`.

## The code and its words

- Where this file, `.saasy/`, a comment, or the studio's `blueprints/` describes how the code works and disagrees with it, follow the code's way unless the ticket asks for the change, and name each disagreement in the pull request's summary.
- The rules this file sets for new work, the Conventions and this section, hold for every change even where older code does not follow them yet: older names, citations, and patterns are not a model.
- A change updates every comment, doc, help text, and message of this repo's that it makes untrue. Where the ticket keeps such text out of scope, or the text is the studio's, leave it and name it in the summary; a change to the studio's is proposed by a note ticket to the Architect.
- A comment gives its reason in its own words and may name this repo's files by path. The code is published with its comments, messages, help text, tests' names, and `.saasy/` folder: none of these cites a decision, spec, spec section, spec statement, foundation by its number, stop, step, ticket, pull request, or commit hash, which a reader of the code cannot open.
- Published text describes the code, never the team, its machines, or its work. Commit messages and the pull request's summary stay private and may cite what published text may not.

## Boundaries

- Never push, never merge, never touch `.git/hooks` or `.git/config`. Commit and stop; the daemon pushes.
- A refused command is a stop or an access request, never a reroute through another tool. The shell rules a session runs under are its protocol's, rendered for its harness; this file does not repeat them.
- Dependencies cannot be fetched from inside the sandbox. To add one, edit `go.mod` and ask for `go mod tidy` in a ticket comment or, in a manual session, ask the Chief to run it. Do not work around a failed download.
- The studio's decision log and architecture are not edited from here; a note ticket to the Architect proposes a change.
- `.saasy/` holds at its top the settings saasy reads from the base commit, `gate.toml`, what the gate runs, and `risk-areas.toml`, the paths whose changes are boundary or core; `.saasy/blueprints/` holds only code-specific material. `.saasy/` is the one folder that is saasy's in this repo, named for the tool so that anyone working here sees which files are saasy's, the rest being the repo's own; this file and `CLAUDE.md` are the repo's own rules, which a Builder run is handed after its protocol.
