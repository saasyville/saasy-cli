# Testing cmd/saasy

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

- This package's row of `TestNoProgramSaasyStartsHoldsAnAccountsSecret` puts a stand-in `git` that writes down its environment first on the `PATH`, and `/dev/null` as the terminal `roster add` asks on.
