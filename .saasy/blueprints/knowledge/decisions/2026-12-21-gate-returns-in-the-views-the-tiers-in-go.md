---
status: intact
layer: framework
keeps-guarantee: yes
---

# A build's gate returns are carried by the index's views as lists of failed checks, and the tally judges the further tiers in Go

*Status: intact.*

**Decision:**

1. **The mark is the retry table's alone:** `run.GateReturn` is planted in `ticket` beside `run.NoResult`, and the views and the export read it; neither SQL nor the tally copies a rule of the table. See `SetNoResult` and `SetGateReturn` in `internal/ticket/index.go` for who plants them.
2. **The view decides one thing of a build's gate before its first pass:** `pull_requests`' `returned_first` says whether every try before the gate first passed was a gate return, and lists their failed checks. It is computed beside `first_try`, over the same order of tries: a gate judged again, a run that is no result, and a write in place of a claim are no try, and a try's verdict and mark are those of its newest gate judged again that holds a gate verdict, where it has one. The other gate return columns are counts and lists, judging nothing. `ticket.indexSchema`'s doc says what each column holds.
3. **The tally judges which checks are excused:** whether a failed check is a further test tier is `furtherTier` in `internal/tally/builders.go`, by `gate.TierCheck`'s whole name; the count by check, the builds left out for a failed check that names no mender, and the spans are counted there too.

**Why:**

- `first_try` already orders a pull request's tries and gives a gate judged again's verdict to the run it continues; a second copy of that order in Go could part from it.
- Which checks are excused is the scoring's rule, not the records': kept out of the SQL, a change to it moves no index version.

**Rejected:**

- Each run's mark, verdict, and failed checks carried in order for the tally to walk: the order of tries then lives in the view and in Go.
- A clean gate computed in SQL by the tier's name: the scoring's rule in the index's schema, and a version raised for a change of it.
- The mark as a value of `no_result`: a returned run is a result, and its first try stands.
