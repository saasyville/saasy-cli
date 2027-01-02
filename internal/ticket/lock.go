package ticket

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// lockWait is how long a write waits for another saasy process to finish its
// own; one that waits longer is refused (LockTimeoutError), having written
// nothing. It bounds the wait alone: a holder's time under the lock has no
// bound of its own, and can be longer than lockWait.
//
// A write holds the lock across its commit and one push to origin, and a pull
// across one fetch from origin and its merge.
//
// An unattended claim holds it across up to claimAttempts tries, a try after
// the first only where another commit landed at origin first. Each try is a
// pull, the claim's commit, and its push. Where the push does not report, the
// try asks origin where its branch is (vcs.RemoteHead, under vcs's own
// remoteHeadTimeout of two minutes), and fetches where that fails or where
// origin's branch is neither the claim nor where the pull left it; it pulls
// where the claim landed and origin has moved on since; and where the claim
// did not land, it undoes its commit (vcs.Repo.UndoCommit, under vcs's
// cleanupTimeout of fifteen seconds) and pulls again.
//
// A machine's write at origin (writeAtOrigin), its comment (SayAtOrigin) or
// the merge it is about to ask for (WriteMerge), holds it as one try of a
// claim does: a pull, its commit, and its push, settled where the push does not
// report as a claim's is, and its commit undone where it did not land, where
// whether it landed is not known, or where its bound came before its push.
// Unlike a claim's, its time under the lock is bounded. The pull, a merge's
// look at the Architect's clone (untaken), the commit, and the push end within
// sayWrite of the lock's taking, the settling within
// saySettle, and the undo under cleanupTimeout: ninety seconds for those
// steps. The steps outside them can take it past ninety: the two reads of the
// records' commit around the write's commit, each under headWait of its own
// (Service.head), a failed commit's or pull's cleanup under
// cleanupTimeout, and the put-back of the ticket's file and index row, writes
// on this machine alone. By those bounds the whole stays inside lockWait, so
// that a run's write waiting for the lock is never refused for one.
//
// A try to bring a going run's record to origin (WriteRunToOrigin) holds it
// across a pull, a commit, and a push, within sayWrite of the lock's taking
// too. Only a failed pull's and a failed commit's cleanup, the end of a git that
// was stopped (vcs's waitDelay), and the index's rebuild can take it past that.
//
// The take of the Architect's records (TakeJudging) holds it across the
// search for and judgement of a merge an earlier take could not read the
// commit after (judgeUnjudged), its question to the clone for its branch's
// commit (vcs.FolderHead, under no bound of its own), the fetch of the clone,
// the judgement of what it brings, the reads of the charter for the Builders'
// thresholds, the merge and the judgement of its result, the move back of a
// merge it refuses or cannot judge (vcs.Repo.MoveBackTo, under
// cleanupTimeout), the index's rebuild, and its push to origin.
//
// Each fetch and push the records repo makes, the fetch of the clone among
// them, is under its bound (recordsSyncTimeout in cmd.go, leaseSyncTimeout
// for the daemon's), and the take's reads of the charter, all of them
// together, under thresholdWait (take.go).
var lockWait = 2 * time.Minute

// lockPoll is how often a waiting write looks again.
const lockPoll = 50 * time.Millisecond

// LockTimeoutError is a write that could not have the records within its
// wait: another saasy process held them throughout, and nothing was written.
type LockTimeoutError struct {
	Project string
	Wait    time.Duration
}

func (e *LockTimeoutError) Error() string {
	return fmt.Sprintf("the records of project %s are held by another saasy process, and were not freed within %s; nothing was written", e.Project, e.Wait)
}

// lock takes the project's records for one write, against every other saasy
// process on this machine and every other writer in this one. A run, its
// bridge's broker, and a `saasy ticket` command in another terminal all write
// the same records repo: two commits at once fail on git's own lock, and two
// changes to one ticket read, change, and write over each other. With the
// lock a write is whole: read the file, change it, index and commit it.
//
// The lock is held on an open file beside the records folder, so the
// operating system drops it when the process ends, however it ends. A wait
// ctx ends says ctx's cause (a run's salvage's bound, its time limit), which
// the error wraps, and not only that it was canceled.
func (s *Service) lock(ctx context.Context) (release func(), err error) {
	path := s.Store.Dir + ".lock" // config.Paths.RecordsLock, for the machine's records
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening the records lock %s: %w", path, err)
	}
	deadline := time.Now().Add(lockWait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, fmt.Errorf("locking the records of project %s: %w", s.Project, err)
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, &LockTimeoutError{Project: s.Project, Wait: lockWait}
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, fmt.Errorf("waiting for the records of project %s: %w", s.Project, context.Cause(ctx))
		case <-time.After(lockPoll):
		}
	}
}
