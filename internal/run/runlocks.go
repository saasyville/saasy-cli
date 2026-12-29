package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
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
	// CodeRunLockTakenAway is of a run whose own lock file was removed each
	// time the run took it.
	CodeRunLockTakenAway cli.ErrorCode = "run-lock-taken-away"
	// CodeRunLockUnreadable is of a run that took its own lock and could not
	// look whether the lock's file is still there.
	CodeRunLockUnreadable cli.ErrorCode = "run-lock-unreadable"
	// CodeRunLocksUnlistable is of a project whose run locks cannot be listed,
	// so that nothing tells whether a run of it is going on this machine.
	CodeRunLocksUnlistable cli.ErrorCode = "run-locks-unlistable"
)

// mendTheRead is what to do where a lock or a pause could not be looked at.
const mendTheRead = "mend what keeps saasy from reading it, then start the run again"

// NotNowError is a run refused before its claim for what says nothing of its
// ticket and ends without a change of it: another run going on this machine,
// or a pause. The daemon holds no ticket for it and picks it again: the
// command exits BusyExit.
type NotNowError struct{ Err *cli.CodedError }

func (e *NotNowError) Error() string { return e.Err.Error() }
func (e *NotNowError) Unwrap() error { return e.Err }

// freesItself reports whether err refuses a run for what ends with no change
// of its ticket: another run on its repository (RepositoryBusyError), another
// run or a pause (NotNowError), or a sign-in or a removal of its account
// (shareAccount).
func freesItself(err error) bool {
	var busy *RepositoryBusyError
	var notNow *NotNowError
	return errors.As(err, &busy) || errors.As(err, &notNow) || errors.Is(err, credentials.ErrAccountLocked)
}

// acquireTicketLock takes the lock of the ticket's runs, or with shadow that
// of its shadow's, the first of a run's two: no other run of this version goes
// for the ticket while it is held, and what is read of the earlier ones stays
// so. A run that an older saasy started holds no ticket's lock, and is asked
// about by its Builder (olderRunGone). A daemon's probe holds a free lock for
// an instant, so one found held is tried again, lockTries times in all.
func acquireTicketLock(p config.Paths, project, id, runID string, shadow bool) (release func(), err error) {
	path, of, code := p.TicketLock(project, id), "ticket "+id, CodeTicketRunGoing
	if shadow {
		path, of, code = p.TicketShadowLock(project, id), "the shadow of ticket "+id, CodeShadowRunning
	}
	f, who, err := takeLock(path, "the lock of "+of, runID, lockTried())
	switch {
	case errors.Is(err, syscall.EWOULDBLOCK):
		return nil, &NotNowError{cli.WithHint(code, fmt.Errorf("a run of %s is going on this machine already (%s), and one goes at a time. Nothing was claimed", of, who),
			"; ", "start it again once that run has ended")}
	case err != nil:
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

// lockedTicket finds the ticket that ref names for run runID, takes the lock of
// its runs, or with shadow of its shadow's (acquireTicketLock), and reads the
// ticket again under it, so that nothing the run goes by was written by a run
// that has ended since. res names the ticket once it is found.
func (d *Driver) lockedTicket(ref, runID string, shadow bool, res *Result) (entry *ticket.Entry, release func(), err error) {
	if entry, err = d.Service.Get(ref); err != nil {
		return nil, nil, err
	}
	res.Ticket = entry.Ticket.ID
	if release, err = acquireTicketLock(d.Paths, d.Project, entry.Ticket.ID, runID, shadow); err != nil {
		return nil, nil, err
	}
	if entry, err = d.Service.Get(entry.Ticket.ID); err != nil {
		release()
		return nil, nil, err
	}
	return entry, release, nil
}

// goes is the sweep's first question of a clone of the Builder's
// (vcs.BuilderRepo.Goes), answered by the locks alone.
func (d *Driver) goes(builder string) func(run string) (bool, error) {
	return func(run string) (bool, error) { return RunGoes(d.Paths, d.Project, builder, run) }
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
	const again = "start the run again"
	path, what := p.RunLock(project, builder, runID), "the lock of run "+runID
	for tries := 1; ; tries++ {
		f, who, err := takeLockFile(path, what, lockTried())
		switch {
		case errors.Is(err, syscall.EWOULDBLOCK):
			return nil, cli.WithHint(CodeRunLockHeld, fmt.Errorf("%s is held by another process on this machine (%s), so the run is refused. Nothing was claimed", what, who), "; ", again)
		case err != nil:
			return nil, err
		}
		// Removed while it is held, so that nobody removes the file of another
		// holder. One that cannot be removed is a daemon's to clear.
		release := func() { _ = os.Remove(path); _ = f.Close() }
		if err := writeLine(f, what, LockLine(runID, os.Getpid(), time.Now()), runUnwritten); err != nil {
			release()
			return nil, err
		}
		// A daemon that found the file between its making and its locking took
		// it for a killed run's and removed it: the lock held is then of a file
		// no other process finds.
		switch at, err := stillAt(f, path); {
		case err != nil:
			release()
			return nil, cli.WithHint(CodeRunLockUnreadable, fmt.Errorf("whether the file of %s is still there could not be looked at: %w. Nothing was claimed", what, err), "; ", mendTheRead)
		case at:
			return release, nil
		case tries == lockTries:
			_ = f.Close()
			return nil, cli.WithHint(CodeRunLockTakenAway, fmt.Errorf("the file of %s was taken away each of the %d times the run took it, so the run is refused. Nothing was claimed", what, tries), "; ", again)
		}
		_ = f.Close()
	}
}

// lockTried is takeLock's again for a run's locks: lockTries tries in all,
// lockWait between them.
func lockTried() func(who string) bool {
	tries := 0
	return func(string) bool {
		if tries++; tries == lockTries {
			return false
		}
		lockWait()
		return true
	}
}

// olderRunGone refuses a run while one that an older saasy started for the
// same Builder goes on this machine. That run holds its Builder's lock alone,
// and clears the clones of every other run of its Builder, so a lock that cannot
// be looked at is taken for held.
func olderRunGone(p config.Paths, project, builder string) error {
	again := lockTried()
	for {
		held, line, err := ProbeLock(p.BuilderLock(project, builder))
		switch {
		case !held && err != nil:
			return &NotNowError{cli.WithHint(CodeOlderSaasyLockUnreadable, fmt.Errorf("whether a run that an older saasy started is going for builder %s could not be told: %w. Nothing was claimed", builder, err),
				"; ", mendTheRead)}
		case !held:
			return nil
		case !again(line):
			return &NotNowError{cli.WithHint(CodeOlderSaasyRunGoing, fmt.Errorf("a run of builder %s that an older saasy started is going on this machine (%s), and it would remove this run's clone. Nothing was claimed", builder, saidBy(line)),
				"; ", "start it again once that run has ended")}
		}
	}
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

// RunGoes reports whether the Builder's run runID goes on this machine: its
// own lock is held, or an older saasy's lock of its Builder is, by this run or
// under a line that does not say by which. With an error it is not known, and
// the run is to be taken for one that goes.
func RunGoes(p config.Paths, project, builder, runID string) (bool, error) {
	if held, _, err := ProbeLock(p.RunLock(project, builder, runID)); held || err != nil {
		return held, unlessHeld(held, err)
	}
	held, line, err := ProbeLock(p.BuilderLock(project, builder))
	if !held {
		return false, err
	}
	h, err := ParseLockLine(line)
	return err != nil || h.RunID == runID, nil
}

// unlessHeld is a probe's error where it leaves open whether the lock is held,
// and nil where only the holder's line could not be read.
func unlessHeld(held bool, err error) error {
	if held {
		return nil
	}
	return err
}

// ClearRunLock removes the lock file of a run that was killed. It removes
// none that is held, and none that took the place of the file it looked at.
func ClearRunLock(path string) error {
	f, err := openLock(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	switch err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); {
	case errors.Is(err, syscall.EWOULDBLOCK):
		return nil
	case err != nil:
		return fmt.Errorf("taking the run lock %s to remove it: %w", path, err)
	}
	if at, err := stillAt(f, path); err != nil || !at {
		return err
	}
	return os.Remove(path)
}
