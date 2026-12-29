---
status: revised
layer: framework
keeps-guarantee: yes
---

# How a run's path is held together in the code

*Status: revised. Point 12's lock is the ticket's, taken first and held by every run of the ticket whichever Builder it is of, and the run takes a lock of its own after it; the lock of a Builder is gone, so that a Builder may have several runs at once.*

**Decision:**

1. `Collect` checks the `Saasy-Ticket:` trailer on every commit of the branch before anything is pushed (`ErrTrailer`).
2. `Collect` refuses a branch whose commits add up to no change, the tree at its tip the tree at its base, by a refusal of its own, `ErrNoChanges`, apart from `ErrNoCommits`.
3. The session's process group is a file in the run directory, `runs/<run-id>/session.pgid` (`runner.GroupFile`), written by the launcher when the session starts and removed when the launch returns, and never in the records.
4. A token `run` reads that is under twenty characters, or holds white space, is refused as not a token (`minToken`, `internal/run/secrets.go`).
5. Stopping the broker never cuts short the call it is answering: once the session is gone it finishes the call under way, takes up no other, and stops. Every git call saasy cancels is asked to stop with SIGTERM before it is killed (`vcs/git.go`).
6. A hang-up is taken as an interrupt (`cmd/saasy/main.go`).
7. A run's setup goes in the order of what it costs and changes: the fetch, the checks that only read, then the prefetch, and the clone last, just before the claim. The clone is made at the commit that was fetched and checked, with no second fetch (`BuilderRepo.BranchAt`).
8. A records transition that cannot be committed is put back: the ticket file and the run's record are restored, and the index is written only after the commit. A commit that was made though it reported a failure stands; where it cannot be told whether it was made, the files are left as written and the message says so. A commit of named paths holds those paths and nothing else that is staged, and what a failed commit staged is unstaged whatever became of the caller's context (`vcs.Repo.Commit`). A fetch or push of the records is given ninety seconds, and a run's own write to the records five minutes.
9. A Builder's commits are authored under the name the records give what a Builder writes, `ticket.BuilderAuthor`'s `builder:<name>`.
10. A run's progress lines are made in this order: whatever a terminal would obey, or would show as nothing, becomes a space and the text one line; the run's secrets are taken out of the whole of it; only then is it cut to its bound. A secret the tool's name and its input hold between them takes the whole line with it. A name over 256 bytes or an input over 64 KiB is not shown at all, at most 2,000 lines are said in a run, and the follower takes in at most 8 MiB of the stream at a look and skips a larger backlog (`internal/run/progress.go`).
11. A pull request names no place on the machine: the run directory is written `<run>` and the home folder `~` in the gate's details and notes.
12. A run is taken up again (`run --gate-again`) from this machine's own copy of its record, `record.json` in its run directory, written at each transition, under the config root and never synced. Its commit must be the one the daemon's checkout holds as verified for the branch, built on the base (`BuilderRepo.Recollect`). The Builder's lock is taken first, and everything about the ticket's runs is read under it.

**Why:**

- The `Saasy-Ticket:` trailer is what tracing needs: commit to ticket to run record.
- A process group's number means something on its own machine only, and a number left in a shared repository would in time name some other program; a daemon that restarts looks at its own machine's run directories.
- A git process killed in the middle of a records write leaves its lock file behind, after which every later write fails, the run's own record of how it ended among them.
- A closed terminal would otherwise kill saasy outright, and the session, in a process group of its own, would go on spending with nothing to stop or record it.
- Making the clone removes the clones of the Builder's earlier runs and the ticket's verified commit, so a refused run leaves both where they were; and with one fetch, what origin does meanwhile changes nothing about the run.
- One author form in git and in the records means one search finds a Builder's words in both.
- None of the progress lines grows with what a session prints, so the wait for the follower's last look is bounded.
- A commit is pushed on the strength of what the run taking it up believes about the run before it, so that belief rests on files nobody else writes: a record in the shared records could name an older base, a stage that a run which found a secret never failed at, or a run whose session held another token. A run still going holds the Builder's lock, so nothing read under it goes stale while the run decides.
- An empty diff gives the gate nothing to check, a reviewer nothing to read, and the anti-cheat run no test to run on the base; refusing at `Collect` names the cause where it happens, in place of an empty pull request that looks like work.

**Rejected:**

- The process group in the run record.
- Stopping the broker by cancelling the call under way.
- An empty net diff let through to the gate's diff-size check: a minimum is another rule than a maximum, and its message would be wrong.
- Reading the run to take up from the shared records.
