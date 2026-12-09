---
status: intact
layer: framework
keeps-guarantee: yes
---

# How a Claude Code Builder's session is started: its flags, its guard hook, and its environment

*Status: intact.*

**Decision:**

1. The launcher starts the session with `--permission-mode dontAsk` and `--permission-prompts none`, a settings file of the run's own passed by `--settings` (its allow and deny rules naming absolute paths with `//`, and its hooks), `--mcp-config` with `--strict-mcp-config`, `--session-id` set to the run's ID, `--max-turns`, and `--max-budget-usd` (`buildArgs`, `internal/runner/claudecode/launcher.go`).
2. The session is never started with `--bare`.
3. A `PreToolUse` hook, `saasy hook guard`, which refuses git's mutations and `gh`, is the first backstop on a command's text; the deny rules are the second.
4. The rules that harden a Builder's session are enforced in `internal/policy` and `internal/runner/claudecode`, each held by a test.
5. What the session's environment holds beyond `PATH`, `HOME`, and the preset's variables is set in `internal/runner`, `internal/runner/claudecode`, and `internal/policy`, after the preset and the Builder's extras so that neither can change it (`buildEnv`), and held by a test.
6. The real developer tools come before macOS's stand-ins on the session's `PATH`: the launcher asks `xcrun` where they are, outside the sandbox, and puts that folder just ahead of `/usr/bin`, so anything earlier on the path still wins (`runner.DeveloperBin`, `runner.PathAheadOfShims`).
7. The real-CLI tests a pin's move waits on run only with `SAASY_RUNNER_TEST=1`.

**Why:**

- `dontAsk` is the vendor's documented way to deny anything not allowed beforehand.
- `--bare` requires an API key, which conflicts with a subscription account's login.
- A hook sees the whole command, takes precedence over allow rules, and runs inside subagents; deny rules match a command's text only, so `git -C . push` slips past them.
- macOS's stand-ins in `/usr/bin` keep their lookup in a temp folder the sandbox denies, so every git or make call printed errors and repeated the lookup.

**Rejected:**

- Deny rules alone as the backstop against git's mutations.
