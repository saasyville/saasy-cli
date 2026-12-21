---
status: intact
layer: framework
keeps-guarantee: yes
revises: [2026-12-19-the-readers-summary-counted-in-go, 2026-10-27-the-run-index-and-its-migrations]
---

# The Builders' summary is counted in Go over the index's views' rows and the studio's tables, and the tally loads nothing into the index's connection

*Status: intact.*

**Decision:**

1. **Beside the readers' summary:** the tally's Builders' summary is counted in Go (`internal/tally/builders.go`), over the rows of the index's `pull_requests` and `shadows` views, the real Builder runs' records and the tickets' `fixes` read from the index, and the studio's tables as `readTables` reads them. The views stay the scores over the run records, one row per pull request and per shadow run; the summary groups their rows by entry, level, and kind beside the studio's rows. The tally's own temporary tables and views go, and it loads nothing into the index's connection.
2. **A build's runs, its Builder, and its kind are the records' own rules:** each run is taken as the pull request it is of by `ticket.PullsOf` and called a fix by `ticket.IsFix`, the rules `saasy records export` reads them by, so the export and the tally never part on which build is a fix.

**Why:**

- The Builders' rules rest on the studio's rows, which the readers' summary already holds in Go; in SQL each would be a subquery over tables loaded twice.
- With no temporary object, nothing of the tally can be left in the index's file, whatever its run finds.

**Rejected:**

- The Builders' counts kept in the temporary views beside a Go pass for the findings: two homes for one row's counts.
- The pull requests' view extended with a build's Builder and kind: a change to the index's schema and version for one reader of it.
