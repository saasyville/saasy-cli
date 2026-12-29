package run

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"

	"github.com/saasyville/saasy-cli/internal/config"
)

// A look at a lock that a run may hold, from another process, and its answer.

type LookState string

const (
	// LookFree is a lock that nobody holds, its file there or not.
	LookFree LookState = "free"
	LookHeld LookState = "held"
	// LookNotKnown is a lock that cannot be looked at: the run that would hold
	// it may go, and may not. Whoever needs that run ended waits or refuses, and
	// nobody takes it for ended, nor counts it among the runs that go.
	LookNotKnown LookState = "not known"
)

// LockLook is a look at a run's lock: its ticket's, its own, or an older
// saasy's.
type LockLook struct {
	State LookState
	// NoFile is set where the lock is free because no file is there. A caller
	// that asked the path again could find what was put there since.
	NoFile bool
	// Line is what the holder of a held lock wrote (LockLine). For the moment
	// between a run's taking of the lock and its writing of it, it is empty or
	// the line of another run.
	Line string
	// Err is why the lock is not known, or why the line of a held one could not
	// be read.
	Err error
}

// LookAtLock looks at the lock at path and waits for nothing. It holds a free
// lock for an instant, so a run tries a lock it finds held again (lockTried).
func LookAtLock(path string) LockLook {
	f, err := openLock(path)
	if errors.Is(err, os.ErrNotExist) {
		return LockLook{State: LookFree, NoFile: true}
	}
	if err != nil {
		return LockLook{State: LookNotKnown, Err: err}
	}
	defer f.Close()
	return tryLock(f)
}

// tryLock looks at the lock of the open file f, and holds it from then on where
// it was free: a flock belongs to the open file, so closing f lets go of it,
// and of nothing that another holds.
func tryLock(f *os.File) LockLook {
	switch err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); {
	case err == nil:
		return LockLook{State: LookFree}
	case !errors.Is(err, syscall.EWOULDBLOCK):
		return LockLook{State: LookNotKnown, Err: fmt.Errorf("probing the lock %s: %w", f.Name(), err)}
	}
	return heldLook(f)
}

// heldLook is the look at a lock that another process holds, f its file.
func heldLook(f *os.File) LockLook {
	raw := make([]byte, lockLineMax)
	n, err := f.ReadAt(raw, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return LockLook{State: LookHeld, Err: fmt.Errorf("reading the lock %s: %w", f.Name(), err)}
	}
	return LockLook{State: LookHeld, Line: string(raw[:n])}
}

// holder is who holds a held lock, by its line, as a refusal names them, or why
// the line could not be read.
func (l LockLook) holder() string {
	if l.Err != nil {
		return "its line could not be read: " + l.Err.Error()
	}
	return saidBy(l.Line)
}

// openLock opens the lock file at path to look at it, and makes none: no link
// followed, and no wait on something that is not a file.
func openLock(path string) (*os.File, error) {
	return openPlain(path, os.O_RDONLY, "the run lock")
}

// openPlain opens the file at path, which its errors call what.
func openPlain(path string, flag int, what string) (*os.File, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening %s %s: %w", what, path, err)
	}
	info, err := f.Stat()
	if err == nil && info.Mode().IsRegular() {
		return f, nil
	}
	f.Close()
	if err != nil {
		return nil, fmt.Errorf("looking at %s %s: %w", what, path, err)
	}
	return nil, fmt.Errorf("%s %s is not a plain file", what, path)
}

// RunGoes looks whether the Builder's run runID goes on this machine: its own
// lock is held, or an older saasy's lock of its Builder is, by this run or
// under a line that does not say by which.
func RunGoes(p config.Paths, project, builder, runID string) LockLook {
	if own := LookAtLock(p.RunLock(project, builder, runID)); own.State != LookFree {
		return own
	}
	older := LookAtLock(p.BuilderLock(project, builder))
	if older.State != LookHeld {
		return older
	}
	if h, err := ParseLockLine(older.Line); err == nil && h.RunID != runID {
		return LockLook{State: LookFree}
	}
	return older
}
