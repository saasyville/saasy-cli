package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The two locks a run holds to its end, its ticket's and its own, and what
// other processes on the machine ask of them.
//
// Each is held on the open file, not by the file being there: the operating
// system drops it when the process ends, however it ends, so a run that was
// killed leaves nothing to clear by hand.

const (
	// CodeTicketRunGoing is of a ticket that a real run is already working on
	// this machine. A shadow run's is CodeShadowRunning.
	CodeTicketRunGoing cli.ErrorCode = "ticket-run-going"
	// CodeOlderSaasyRunGoing is of a Builder that a run started by an older
	// version of saasy is still working for on this machine.
	CodeOlderSaasyRunGoing cli.ErrorCode = "older-saasy-run-going"
	// CodeOlderSaasyLockUnreadable is of a Builder for which nothing tells
	// whether such a run is going: the lock it would hold cannot be looked at.
	CodeOlderSaasyLockUnreadable cli.ErrorCode = "older-saasy-lock-unreadable"
	// CodeRunLockHeld is of a run whose own lock another process holds.
	CodeRunLockHeld cli.ErrorCode = "run-lock-held"
	// CodeRunLockTakenAway is of a run for which the file of one of its two
	// locks was removed each time the run took the lock.
	CodeRunLockTakenAway cli.ErrorCode = "run-lock-taken-away"
	// CodeRunLockUnreadable is of a run that took one of its two locks and
	// could not look whether the lock's file is still there.
	CodeRunLockUnreadable cli.ErrorCode = "run-lock-unreadable"
	// CodeRunLockUnusable is of a run that could not make, open, take, or write
	// one of its two locks.
	CodeRunLockUnusable cli.ErrorCode = "run-lock-unusable"
	// CodeRunLocksUnlistable is of a project whose run locks cannot be listed,
	// so that nothing tells whether a run of it is going on this machine.
	CodeRunLocksUnlistable cli.ErrorCode = "run-locks-unlistable"
)

const (
	// runLockName is what errors call the file of a lock that a run holds.
	runLockName = "the run lock"
	// mendTheRead is what to do where a lock or a pause could not be looked at,
	// mendTheFile where a lock could not be made, taken, or written, and
	// mendTheWrite where its file can be read and not written.
	mendTheRead  = "mend what keeps saasy from reading it, then start the run again"
	mendTheFile  = "mend what keeps saasy from making or writing it, then start the run again"
	mendTheWrite = "mend the owner or the mode of its file, which saasy can read and not write, or the disk where that is mounted read-only, then start the run again"
)

// outOfReach are the codes of a run refused, with BusyExit, for a lock or a
// place that it could not use, whoever holds it: what a look by a reader alone
// may find free, and what no other run's end mends.
var outOfReach = []cli.ErrorCode{CodeRunLockUnusable, CodeRunLockUnreadable, CodeOlderSaasyLockUnreadable, lanes.CodeRunPlaceUnusable, lanes.CodeRunPlaceUnreadable, lanes.CodeMachineLanesNotCounted, lanes.CodeRunPlaceFlagRefused}

// NotNowError is a run refused before its claim for what says nothing of its
// ticket and ends without a change of it: another run going on this machine, a
// pause, or a lock or a place that it could not take, write, or look at. The
// daemon holds no ticket for it and picks it again: the command exits
// BusyExit.
type NotNowError struct{ Err *cli.CodedError }

func (e *NotNowError) Error() string { return e.Err.Error() }
func (e *NotNowError) Unwrap() error { return e.Err }

// freesItself reports whether err refuses a run for what ends with no change
// of its ticket: no repo Builder lane free (lanes.FullError), its repository's
// checkout moved by another (RepositoryBusyError), another
// run, a pause, or a lock out of reach (NotNowError), a sign-in or a removal of
// its account (shareAccount), or a record that could not be looked for
// (ticket.RecordUnseenError).
func freesItself(err error) bool {
	var full *lanes.FullError
	var busy *RepositoryBusyError
	var notNow *NotNowError
	var unseen *ticket.RecordUnseenError
	return errors.As(err, &full) || errors.As(err, &busy) || errors.As(err, &notNow) || errors.As(err, &unseen) || errors.Is(err, credentials.ErrAccountLocked)
}

func OutOfReach(code cli.ErrorCode) bool { return slices.Contains(outOfReach, code) }

// ownLock is one of a run's two locks, as the run takes it.
type ownLock struct {
	path, what string
	// removed is set where the lock's file goes with the run.
	removed bool
	// held is the refusal of a run that finds another holding the lock.
	held func(who string) error
}

// take takes the lock for run runID and writes its line. The release lets go of
// it, and a refusal leaves it free. A daemon's look holds a free lock for an
// instant, so one found held is tried again, locks.Tries times in all.
func (l ownLock) take(runID string) (release func(), err error) {
	for tries := 1; ; tries++ {
		f, who, err := locks.Take(l.path, l.what, locks.FewTries(lockWait))
		switch {
		case errors.Is(err, syscall.EWOULDBLOCK):
			return nil, l.held(who)
		case err != nil:
			mend := mendTheFile
			if errors.Is(err, locks.ErrReadOnly) {
				mend = mendTheWrite
			}
			return nil, &NotNowError{cli.WithHint(CodeRunLockUnusable, fmt.Errorf("%w. Nothing was claimed", err), "; ", mend)}
		}
		// Removed while it is held, so that nobody removes the file of another
		// holder. One that cannot be removed is a daemon's to clear.
		release := func() {
			if l.removed {
				_ = os.Remove(l.path)
			}
			_ = f.Close()
		}
		if err := writeLine(f, l.what, LockLine(runID, os.Getpid(), time.Now()), runUnwritten); err != nil {
			release()
			return nil, &NotNowError{cli.WithHint(CodeRunLockUnusable, err, "; ", mendTheFile)}
		}
		// The file may have gone between its opening and its locking: a daemon
		// takes a run's own for a killed run's and removes it. The lock held is
		// then of a file that no other process finds.
		switch at, err := stillAt(f, l.path); {
		case err != nil:
			release()
			return nil, &NotNowError{cli.WithHint(CodeRunLockUnreadable, fmt.Errorf("whether the file of %s is still there could not be looked at: %w. Nothing was claimed", l.what, err), "; ", mendTheRead)}
		case at:
			return release, nil
		case tries == locks.Tries:
			_ = f.Close()
			return nil, cli.WithHint(CodeRunLockTakenAway, fmt.Errorf("the file of %s was taken away each of the %d times the run took it, so the run is refused. Nothing was claimed", l.what, tries), "; ", "start the run again")
		}
		_ = f.Close()
	}
}

// acquireTicketLock takes the lock of the ticket's runs, or with shadow that
// of its shadow's, the first of a run's two: no other run of this version goes
// for the ticket while it is held, and what is read of the earlier ones stays
// so. A run that an older saasy started holds no ticket's lock, and is asked
// about by its Builder (olderRunGone).
func acquireTicketLock(p config.Paths, project, id, runID string, shadow bool) (release func(), err error) {
	path, of, code := p.TicketLock(project, id), "ticket "+id, CodeTicketRunGoing
	if shadow {
		path, of, code = p.TicketShadowLock(project, id), "the shadow of ticket "+id, CodeShadowRunning
	}
	return ownLock{path: path, what: "the lock of " + of, held: func(who string) error {
		return &NotNowError{cli.WithHint(code, fmt.Errorf("a run of %s is going on this machine already (%s), and one goes at a time. Nothing was claimed", of, who),
			"; ", "start it again once that run has ended")}
	}}.take(runID)
}

// lockedTicket finds the ticket that ref names for run runID, takes the lock of
// its runs, or with shadow of its shadow's (acquireTicketLock), has the run
// hold its place on the machine (holdPlace), and reads the ticket again under
// the lock, so that nothing the run goes by was written by a run that has ended
// since. The release leaves the place, which is the process's to its end. res
// names the ticket once it is found.
func (d *Driver) lockedTicket(ref, runID string, shadow bool, res *Result) (entry *ticket.Entry, release func(), err error) {
	if entry, err = d.Service.Get(ref); err != nil {
		return nil, nil, err
	}
	res.Ticket = entry.Ticket.ID
	if release, err = acquireTicketLock(d.Paths, d.Project, entry.Ticket.ID, runID, shadow); err != nil {
		return nil, nil, err
	}
	// Before the run's own lock is there for a daemon to find, whose count goes
	// by the process that the place's line names.
	if err = d.holdPlace(entry.Ticket.ID); err != nil {
		release()
		return nil, nil, err
	}
	if entry, err = d.Service.Get(entry.Ticket.ID); err != nil {
		release()
		return nil, nil, err
	}
	return entry, release, nil
}

// goes is the sweep's first question of a clone of the Builder's
// (vcs.BuilderRepo.Goes), answered by the locks alone. A run that is not known
// to go or to have ended is an error.
func (d *Driver) goes(builder string) func(run string) (bool, error) {
	return func(run string) (bool, error) {
		look := RunGoes(d.Paths, d.Project, builder, run)
		switch look.State {
		case locks.Free:
			return false, nil
		case locks.Held:
			return true, nil
		case locks.NotKnown:
		}
		return false, look.Err
	}
}

// acquireRunLock takes the run's own lock, the second of its two, by which a
// daemon finds the run, a sign-in knows that its Builder's account is in use,
// and the Builder's other runs leave its clone alone. Its release removes the
// file, as a refusal of the run that held it does; the file of a run that was
// killed goes with a daemon (ClearRunLock).
func acquireRunLock(p config.Paths, project, builder, runID string) (release func(), err error) {
	if err := olderRunGone(p, project, builder); err != nil {
		return nil, err
	}
	what := "the lock of run " + runID
	return ownLock{path: p.RunLock(project, builder, runID), what: what, removed: true, held: func(who string) error {
		return cli.WithHint(CodeRunLockHeld, fmt.Errorf("%s is held by another process on this machine (%s), so the run is refused. Nothing was claimed", what, who), "; ", "start the run again")
	}}.take(runID)
}

// olderRunGone refuses a run while one that an older saasy started for the
// same Builder goes on this machine. That run holds its Builder's lock alone,
// and clears the clones of every other run of its Builder, so a lock that is not
// known refuses the run too.
func olderRunGone(p config.Paths, project, builder string) error {
	again := locks.FewTries(lockWait)
	for {
		look := LookAtLock(p.BuilderLock(project, builder))
		switch look.State {
		case locks.Free:
			return nil
		case locks.NotKnown:
			return &NotNowError{cli.WithHint(CodeOlderSaasyLockUnreadable, fmt.Errorf("whether a run that an older saasy started is going for builder %s could not be told: %w. Nothing was claimed", builder, look.Err),
				"; ", mendTheRead)}
		case locks.Held:
		}
		if !again(look.Line) {
			return &NotNowError{cli.WithHint(CodeOlderSaasyRunGoing, fmt.Errorf("a run of builder %s that an older saasy started is going on this machine (%s), and it would remove this run's clone. Nothing was claimed", builder, look.Holder()),
				"; ", "start it again once that run has ended")}
		}
	}
}

// LookAtLock is locks.LookAt of a run's lock: its ticket's, its own, or an
// older saasy's. While the lock is not known the run that would hold it may go,
// and may not: whoever needs that run ended waits or refuses, and nobody takes
// it for ended, nor counts it among the runs that go.
func LookAtLock(path string) locks.Look { return locks.LookAt(path, runLockName) }

// RunGoes looks whether the Builder's run runID goes on this machine: its own
// lock is held, or an older saasy's lock of its Builder is, by this run or
// under a line that does not say by which.
func RunGoes(p config.Paths, project, builder, runID string) locks.Look {
	if own := LookAtLock(p.RunLock(project, builder, runID)); own.State != locks.Free {
		return own
	}
	older := LookAtLock(p.BuilderLock(project, builder))
	if older.State != locks.Held {
		return older
	}
	if h, err := ParseLockLine(older.Line); err == nil && h.RunID != runID {
		return locks.Look{State: locks.Free}
	}
	return older
}

// stillAt reports whether the file at path is the open file f.
func stillAt(f *os.File, path string) (bool, error) {
	open, err := f.Stat()
	if err != nil {
		return false, err
	}
	at, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil && os.SameFile(open, at), err
}

// RunLock is the lock file of one run in the project's locks folder. RunID is
// "" for the lock of a run that an older saasy started, which is named for its
// Builder alone and says in its line which run holds it.
type RunLock struct{ Builder, RunID, Path string }

// Holder is the run that line, read from the lock while it is held, says holds
// it (ParseLockLine). A line that names another run than the file is named for
// is refused: which of the two holds the lock is then not known.
func (l RunLock) Holder(line string) (LockHolder, error) {
	h, err := ParseLockLine(line)
	if err == nil && l.RunID != "" && h.RunID != l.RunID {
		return LockHolder{}, fmt.Errorf("its line names run %s, and its file is named for run %s", h.RunID, l.RunID)
	}
	return h, err
}

// RunLocks lists the run locks of the project, held or not, by their names: a
// ticket's lock is none of them, and nor is anything but a plain file, since a
// run opens nothing else. A folder that is not there holds none.
func RunLocks(p config.Paths, project string) ([]RunLock, error) {
	entries, err := os.ReadDir(p.Locks(project))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var locks []RunLock
	for _, e := range entries {
		builder, runID, ok := config.LockOfRun(e.Name())
		if !ok || !e.Type().IsRegular() {
			continue
		}
		lock := RunLock{Builder: builder, Path: filepath.Join(p.Locks(project), e.Name())}
		if runIDRe.MatchString(runID) {
			lock.RunID = runID
		}
		locks = append(locks, lock)
	}
	return locks, nil
}

// ClearRunLock removes the lock file of a run that was killed. It removes
// none that is held, and none that took the place of the file it looked at.
func ClearRunLock(path string) error {
	f, err := locks.Open(path, os.O_RDONLY, runLockName)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	switch look := locks.Try(f); look.State {
	case locks.Held:
		return nil
	case locks.NotKnown:
		return look.Err
	case locks.Free:
	}
	if at, err := stillAt(f, path); err != nil || !at {
		return err
	}
	return os.Remove(path)
}
