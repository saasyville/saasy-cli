# Testing internal/vcs

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

- Where git is macOS's `xcrun` shim, `TestAFolderRemoteIsReachedWithNoGlobalConfig` and `TestABuilderRepositoryOfAFolderIsReachedWithNoGlobalConfig` read git's combined output and fail on the shim's words in a session (`.saasy/blueprints/knowledge/gotchas.md`). Run them from a terminal, each on its own: `make test-run RUN=TestAFolderRemoteIsReachedWithNoGlobalConfig PKG=./internal/vcs/`.
