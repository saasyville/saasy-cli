# Testing internal/policy

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

## Platforms

- `sweep_darwin_test.go` runs only on macOS. The Linux sweep has no test of its own yet; `make vet-linux` builds it on any machine.
- The rows of a home folder in other letters run only on a disk that does not mind the case of a name, as macOS's does by default.

## Golden files

`go test ./internal/policy/ -update` rewrites the files of `testdata/`; read the diff before committing it. They hold:

- The generated settings and sandbox rules. Every command rule is `Bash(<words> *)`, the built-in's own allow list's too, an exact rule such as `Bash(git remote -v)` left exact, and each git write after `-C *` or `-c *` has a twin with no closing `*`.
- `architect-settings.golden.json`, the Architect's built-in settings as rendered, the fixture's temporary home written as `/home/mayor`.
- `codex-rules.golden.rules`, a Codex run's `rules/saasy.rules` for the go preset, which no real Codex has parsed from a session.
- `sandbox-runtime-subscription.golden.json`, the boundary of a run on a subscription account, its account's folder opened by name, which `TestASubscriptionRunOpensItsAccountsFolderByName` renders beside the other kinds' `sandbox-runtime.golden.json`.
