# Testing internal/config

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

- An integer key of `config.Builder` takes `omitzero` in its toml tag, not `omitempty`, or the charter's encoder writes it `= 0`, which the parse refuses. `TestTheThresholdIsACharterKeyAndTheRoundsLimitIsRefused`, in `internal/charter`, holds it.
