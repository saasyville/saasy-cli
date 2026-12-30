---
status: revised
layer: framework
keeps-guarantee: yes
---

# How a shadow run is kept apart from its real run, judged, fingerprinted, and held to the account's usage

*Status: revised. Point 5's rule is gone: a repository's tickets take its repo Builder lanes, and a shadow takes none and waits for none.*

**Decision:**

1. A shadow's filings, each bridge call that would file, comment, or acknowledge, are kept by its broker in a file of the run's bridge folder (`bridge.FilingsFile`), read after the session as the declared outcome's file is, and carried into the shadow's run record; nothing reaches the board.
2. The daemon keeps its children, holds, and owed runs by kind as well as by ticket, so a shadow and its real run never overwrite each other, the cap counts both, and a shadow's refusal never holds the real ticket.
3. Shadows are left out of every read of a ticket's runs, the poll, `saasy review`, the dead-run judgement, the attempt's count, and the sweep, and are read by a lookup of their own.
4. A shadow's clone is made under the repository's checkout lock, at the real run's recorded base, held to be in `main`'s history.
5. A shadow skips the rule of one real run per repository (`realRunOn`), which passes over the run's own ticket, not its Builder's other tickets.
6. A shadow's tries are judged by a real run's own retry table, `judge` and `judgeSession`: a try that table sends again or to a gate-again is tried again as a whole shadow, up to a real run's count, counted from the shadow's own records; a try it leaves waiting is the shadow's result.
7. The window counts the shadows this daemon has started whose records are not written yet, each start in a tick among them.
8. A run's inputs fingerprint is one SHA-256 over each studio file its ticket's Inputs rows resolve to, by path and bytes, in path order (`run.Studio.InputsDigest`).
9. The account's usage is scanned by `run.Usage`, which keeps an ended run's readings between looks, its copy read once, and lets them go once its run folder is gone; any other copy is read at every look. An ended run with no reading keeps an empty entry, which spares its re-read and is bounded by the run folders the machine keeps; a runs folder that cannot be listed reads as no reading.

**Why:**

- The record is what syncs between machines and what the reader and the tally read; a run folder is one machine's.
- A stop, a restart, or a dead process says nothing of the candidate, as an outage does not, and every install restarts the daemon while a shadow runs for hours; one table for both kinds keeps a shadow's tries a real run's.
- Without the kept readings the scan repeated each minute while the share refused.

**Rejected:**

- The filings kept in a file of the run's folder in place of the record.
- The machine's own stops alone added to the vendor's failures.
