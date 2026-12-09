# Testing internal/codehost

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

- `TestAnAppRunReachesItsRepositoryWithNoLoginOfTheUsers` skips in a session, which can bind no port. Run it from a terminal: `make test-run RUN=TestAnAppRunReachesItsRepositoryWithNoLoginOfTheUsers PKG=./internal/codehost/`.
- The tests print `http: TLS handshake error from pipe: remote error: tls: bad certificate` once, anywhere in the run: it is the test host's log of `TestTheClientVerifiesTheHostsCertificate`, whose client refuses its certificate on purpose.
