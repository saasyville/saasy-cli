# Testing internal/runner/claudecode

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail. With `internal/gate`, this is the fast tier's slowest package.

## Real CLI

- The tests named `TestReal...` and the probe tests start a real Claude Code session and spend tokens. They run only with `SAASY_RUNNER_TEST=1` and the tools `.saasy/blueprints/knowledge/gotchas.md` lists; without it they skip. A Builder's session does not run them: the Chief runs them from a terminal after `make install`.
- Each runs one of two ways, shown here for `TestRealRemovalAndRenameThroughTheBoundary`, which makes a commit, a `git rm`, and a `git mv`, and has a plain `rm` refused by the rules and a Go test's write of `.git/commondir` refused by the boundary:
  - On a subscription account's folder, signed in by `saasy login claude <account>`: `SAASY_RUNNER_TEST=1 SAASY_RUNNER_PINNED=1 SAASY_RUNNER_LOGIN_DIR=<root>/logins/claude/<account> make test-run RUN=TestRealRemovalAndRenameThroughTheBoundary PKG=./internal/runner/claudecode/`.
  - On an Anthropic API key, read in a subshell so that the key is never exported into the person's shell, with `SAASY_RUNNER_LOGIN_DIR` unset, since the folder wins where both are set: `( read -s ANTHROPIC_API_KEY && export ANTHROPIC_API_KEY && SAASY_RUNNER_TEST=1 SAASY_RUNNER_PINNED=1 make test-run RUN=TestRealRemovalAndRenameThroughTheBoundary PKG=./internal/runner/claudecode/ )`.
  - With neither, each skips, naming both. Each logs its route, the folder's path or "on an API key in ANTHROPIC_API_KEY", never the key.
- `TestRealSessionRunsOnASubscriptionAccountsFolder` runs on the folder alone, and skips without `SAASY_RUNNER_LOGIN_DIR`. From a terminal, after `make install`, on a folder signed in by hand at `<root>/logins/claude/<account>` (the fixture refuses one of the layout before, `<root>/logins/<account>`): `SAASY_RUNNER_TEST=1 SAASY_RUNNER_PINNED=1 SAASY_RUNNER_LOGIN_DIR=<root>/logins/claude/<account> make test-run RUN=TestRealSessionRunsOnASubscriptionAccountsFolder PKG=./internal/runner/claudecode/`. Its run directory is made under that root and removed after, and the boundary check's canary is written under the root and removed at once. It writes the account's folder as any run on it does: `projects/` and `session-env/` made where missing, the session's history written there by Claude Code and moved into the run directory after, and the login renewed in place when it is due.
- `TestTheProbeJudgesItsFetchThroughTheProxyByTheAnswersStatus`, of the integration tier, runs `go test` on the probe program in a module of its own temp folder against a stand-in proxy over a socket pair, in under a second with a warm cache, and runs in a session. The real probe it plays, `TestRealProbeEveryWayOutIsRefused`, is a real-CLI test.
- The Architect's proof's `--setting-sources ""` on the `--init-only` start has not met the real CLI from a session.

## Stand-ins

- The fake vendor's prelude (`vendorPrelude`) appends each call's `CLAUDE_CONFIG_DIR` to `config-dirs` in its record folder, the call named `init`, `doctor`, `control`, or `session`, with whether the folder was `missing`, `empty`, `holding` anything, or `unlisted` as the call started.
