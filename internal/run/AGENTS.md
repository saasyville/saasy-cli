# Testing internal/run

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

- This is one of the integration tier's slowest packages, beside `ticket` and `daemon`, and the tier takes about as long as the slowest of them.
- Its tests run side by side but for the kinds the entry under Go's tests in `.saasy/blueprints/knowledge/gotchas.md` keeps serial.
- `TestAnUnattendedRunGoesOnPastABrokenPipe` starts the run test binary as `saasy run` on a pipe with no reader, through a `TestMain`.
- The race run over this package with `-tags integration` takes about ten minutes, so `-timeout 45m`. A row that starts two runs at once shares the stand-in host, which holds `fakeHost.mu` through each call, so a callback of it (`onRule`, `onOpen`, `onPull`) calls no method of the host's.
- `testdata/` holds the pull request body's golden file, the reserved ticket `ex-3f9a1c2`'s.
