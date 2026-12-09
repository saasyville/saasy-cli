# Testing internal/passphrase

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

- The pseudo-terminal row of `TestThePassphraseIsReadWithNoEcho` skips in a session, which opens no `/dev/ptmx` (`.saasy/blueprints/knowledge/gotchas.md`); its stand-in row runs. Run the real row from a terminal: `make test-run RUN=TestThePassphraseIsReadWithNoEcho PKG=./internal/passphrase/`.
- Its suspend row starts the test binary as its own child, which a session allows.
- The terminals are kept by platform: `make vet-linux` builds the Linux half on any machine.
