# Testing internal/credentials

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

- `TestTheSignOutRunsWithNoTerminal` skips in a session and at the gate, where no pseudo-terminal can be opened, so a passing tier with that skip does not verify its three terminal rows. Run it from a macOS terminal: `make test-run RUN=TestTheSignOutRunsWithNoTerminal PKG=./internal/credentials/`.
- `TestACredentialsFolderSessionsCouldReachIsRefusedByTheRealTimeMachine` skips in a session (`.saasy/blueprints/knowledge/gotchas.md`). Run it from a macOS terminal: `make test-run RUN=TestACredentialsFolderSessionsCouldReachIsRefusedByTheRealTimeMachine PKG=./internal/credentials/`.
