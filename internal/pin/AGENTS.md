# Testing internal/pin

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

- Three seams are package variables, for the tests that need them: `finder`, the look-up of the tools both commands make (`cmd.go`); `verify`, `pin set`'s check of the pin before it writes it (`cmd.go`), which a test replaces with one that fails; and `versionTimeout`, the bound on a tool's answer to `--version` (ten seconds, `pin.go`), which a test shortens to see a hung `node` refused. A test that sets one puts it back in its cleanup and does not run in parallel.
- `TestRealArchitectsSettingsAreProvenToLoad` starts the real CLI for the Architect's proof alone, with no login and no model call, so it spends nothing and needs no token. It skips without `SAASY_RUNNER_TEST=1`. A Builder's session cannot reach the pinned CLI, so it has not been run from one; from a terminal, after `make install`: `SAASY_RUNNER_TEST=1 SAASY_RUNNER_PINNED=1 make test-run RUN=TestRealArchitectsSettingsAreProvenToLoad PKG=./internal/pin/`, on the pinned copy, or without `SAASY_RUNNER_PINNED` on the file `claude` on the PATH leads to.
