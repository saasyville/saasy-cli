---
status: revised
layer: framework
keeps-guarantee: yes
---

# How a run from a ticket's branch is carried in the code

*Status: revised. No Builder has a turn: the pick takes the tickets that hold a repo Builder lane first, so the first reason against a wait at `changes_requested` below no longer holds, and `blocked` is still the status that waits for a person's word.*

**Decision:**

1. A round's prefetch runs where a new run's does, in the daemon's checkout at origin's base branch as the fetch left it, and `BuilderRepo.FetchRound` leaves the work tree there, never at the round's commit.
2. A round's record carries the commit it continued, `continued_commit`, written before its claim by the run that knows it, and the branch is continued at the commit the latest record says is at origin: its `verified_commit` where it says `pushed`, else its `continued_commit`; a record that names neither is refused as a person's work. A gate-again's record carries its session run's.
3. A round's record names `claimed_from`, the status its claim took the ticket from, so that the retry of a round returns a review round to `changes_requested`; a gate-again's record carries its session run's.
4. A round that committed nothing, whose session the machine cut short, a vendor's or an interrupt's end, returns its ticket to the status its claim took it from (`attempt.failBack`); every other end with nothing committed fails and waits.
5. `run.MarkedReview` refuses a marked review whose verdict is not a request for changes, its way on saying that the refused review is never read again.
6. The sent-back record's shape is one rule in one place, `run.SentBackRecord`, which the daemon's retry calls; `Driver.GateAgain` tells a sent-back record by its shape and takes up any other failed round as a failed run.
7. A gate-again refuses, where origin holds no branch of the ticket, a last record that says `pushed` or a round's that names `continued_commit`, either proving that the branch was at origin (`originHolds`).
8. A run's best-effort ask of the code host is bounded at a minute of its own, counted in the daemon's stop bound (`childStopBound`).
9. `LatestPull.Elsewhere` parses the record's pull request URL itself; the pull request's head commit is not used as an anchor.
10. Who last sent a ticket back to `ready` or `changes_requested` is a field of saasy's own, naming the run whose return did, cleared by a person's move; `Ticket.ReadiedByHand` reads it, a ticket at `ready` with none having been readied by a person.
11. A request for changes that would start a round past those that start on their own leaves the ticket waiting `blocked`, not at `changes_requested`.
12. Records written in the rounds' new meaning carry the next records version, tickets, runs, and the pause file together, and nothing older is converted or rewritten.

**Why:**

- The prefetch is the one step that reads a repository's own files outside the boundary, with the network and a person's home folder, so the list it reads is always one a person merged; a round's commits add nothing to what is fetched.
- Without `continued_commit`, a round that ended with nothing verified left a latest record with no `verified_commit`, and every later round was refused before its claim for good.
- With the mark moved past the request for changes, a round would have answered a later review, or been refused on its author, and the request was never read again.
- A gate-again of a round whose push failed, or of a run killed before its push, had pushed a deleted branch back.
- A count never reset cannot tell a person's `ready` from the machine's return, which both counts at 0 had told; a field naming the returning run does.
- A wait at `changes_requested` would hold its Builder's turn, since the daemon's pick serves that status first (`daemon.turns`); `blocked` is the status that waits for a person's word.
- The old counts mixed gate restarts and vendor cut-offs with requests for changes, and the oldest records lack `claimed_from`, so no conversion is exact.

**Rejected:**

- Following `continues` back to the first record that names a verified commit: a chain of reads, each a refusal where a record cannot be read.
- A second field for the review a round acted on, one more field the daemon's side alone writes.
- A daemon hold on a sent-back ticket, one more state for a case the table names; the Builder's last message posted as the answer, words on a pull request with no commit behind them.
- The mark read from the ticket's last commit's trailer: a git read on every claim, inside the records lock. A fixed comment on a person's `ready`: a comment as state, missed by a hand edit.
- The old counts converted when read.
