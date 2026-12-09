# Testing internal/gate

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

- With `internal/runner/claudecode`, this is the fast tier's slowest package.
- `TestMain` makes the test binary double as `saasy gate-exec`, so the gate tests run the real helper.
- Two tests read this repository's own files from disk: `TestTheTestTiersAreAListOfCommands` and `TestThisRepositorysGateFileNamesEveryKey` its `.saasy/gate.toml`, and `TestThisRepositorysRiskAreasNameItsOwnFiles` its `.saasy/risk-areas.toml`, every pattern there held to name a file the repository holds.
- `TestTheRecordsSchemasTakeTheCheck` reads `internal/ticket/schema/` from disk too, and holds every records schema to compile under the JSON Schema check, each held to its own text with nothing found: a records schema that the check cannot compile, a `$ref` it refuses among them, fails it. The check's own fixtures are the JSON files of `testdata/schemas/`.
- The tests named `TestRealGate...` run stages inside the real sandbox runtime and spend nothing; they skip in a session. From a terminal, after `make install`, with `srt` on the `PATH`: `SAASY_GATE_TEST=1 make test-run RUN=TestRealGate PKG=./internal/gate/`. `TestRealGateStageOpensAppleBuildToolsFoldersAndNothingBeside` skips off macOS. On macOS it makes `TemporaryItems` in the user's own temp folder (`getconf DARWIN_USER_TEMP_DIR`) where nothing stands there, as a run does, and leaves it there; its stages make folders in the temp folder and in `TemporaryItems`, each named for `saasy-gate-`, which it tries to remove after, saying nothing where a removal fails.
