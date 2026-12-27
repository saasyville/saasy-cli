package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The machine's lock of the fail-to-pass check (config.Paths.FailToPassLock).
// A check fills the machine for minutes, so one goes at a time, whatever
// project it is of, and who would start a run beside it asks the lock first.

// FailToPassHolder is what the lock's file says of the call that holds it, or
// held it last: one JSON object on one line.
type FailToPassHolder struct {
	Project string `json:"project"`
	// Work is what the call does, WorkLook until it knows its piece of work,
	// and Ticket the ticket under test, updated for each try.
	Work    FailToPassWork `json:"work"`
	Ticket  string         `json:"ticket,omitempty"`
	Process int            `json:"process"`
	Since   time.Time      `json:"since"`
	// Until is the latest expected end by the wall clock. After sleep the
	// machine can be past it while the call is still within its time limits.
	Until time.Time `json:"until"`
}

// line is the holder as the file has it.
func (h FailToPassHolder) line() string {
	raw, err := json.Marshal(h)
	if err != nil {
		// Strings, a number, and two times of a clock: none can fail.
		panic(err)
	}
	return string(raw) + "\n"
}

// holderSaid reads the file's text, nil where it does not name a holder whole.
// A key it does not know is passed over: the call may be another version's.
func holderSaid(text string) *FailToPassHolder {
	var h FailToPassHolder
	if json.Unmarshal([]byte(text), &h) != nil || h.Project == "" || h.Process <= 1 || h.Since.IsZero() || h.Until.Before(h.Since) {
		return nil
	}
	switch h.Work {
	case WorkLook:
		if h.Ticket != "" {
			return nil
		}
	case WorkMachineTest, WorkCheck:
		if !ticket.ValidID(h.Ticket) {
			return nil
		}
	default:
		return nil
	}
	return &h
}

// heldBy is the holder of a lock that is held, by its text. Between a call's
// taking of the lock and its writing of the file, and while a daemon marks what
// it told, which never names itself, the text is still the last call's. Where
// that call's process is gone it names nobody.
func heldBy(text string) *FailToPassHolder {
	h := holderSaid(text)
	if h != nil && errors.Is(syscall.Kill(h.Process, 0), syscall.ESRCH) {
		return nil
	}
	return h
}

// FailToPassLockState is what a look at the lock answers.
type FailToPassLockState string

const (
	// LockFree is a lock nobody holds. FailToPassLock.Holder is who held it
	// last, nil where nobody did or the text does not read.
	LockFree FailToPassLockState = "free"
	// LockHeld is one held by FailToPassLock.Holder.
	LockHeld FailToPassLockState = "held"
	// LockHeldUnnamed is one held by a call that has not said who it is yet, by a
	// daemon for the instant of a mark, or by whatever else took it, or whose text
	// does not read.
	LockHeldUnnamed FailToPassLockState = "held, not said by whom"
	// LockNotKnown is one that cannot be looked at, for FailToPassLock.Err.
	LockNotKnown FailToPassLockState = "not to be looked at"
)

// FailToPassLock is the lock as a look finds it.
// An error reading the text leaves the state known and the holder unnamed.
type FailToPassLock struct {
	State  FailToPassLockState
	Holder *FailToPassHolder
	Err    error
}

// ReadFailToPassLock looks at the machine's lock, and never waits: not for the
// lock, nor on something at its path that is no file. It holds a free lock for
// an instant, shared, so that two looks never take each other for a call.
func ReadFailToPassLock(p config.Paths) FailToPassLock {
	path := p.FailToPassLock()
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return FailToPassLock{State: LockFree}
	}
	if err != nil {
		return lockUnknown(path, err)
	}
	defer f.Close()
	return probeWorkLock(f)
}

func lockUnknown(path string, err error) FailToPassLock {
	return FailToPassLock{State: LockNotKnown, Err: fmt.Errorf("the fail-to-pass check's lock %s: %w", path, err)}
}

func probeWorkLock(f *os.File) FailToPassLock {
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return lockUnknown(f.Name(), errors.Join(errors.New("it is not a plain file"), err))
	}
	held := false
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		if held = errors.Is(err, syscall.EWOULDBLOCK); !held {
			return lockUnknown(f.Name(), err)
		}
	}
	raw := make([]byte, lockLineMax)
	n, err := f.ReadAt(raw, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		// Only the holder is unknown. A run must still wait for a held lock.
		state := LockFree
		if held {
			state = LockHeldUnnamed
		}
		return FailToPassLock{State: state, Err: err}
	}
	text := string(raw[:n])
	if !held {
		return FailToPassLock{State: LockFree, Holder: holderSaid(text)}
	}
	if h := heldBy(text); h != nil {
		return FailToPassLock{State: LockHeld, Holder: h}
	}
	return FailToPassLock{State: LockHeldUnnamed}
}

// besideWork is how long a call takes beside its piece of work: the look at
// all the merged tickets, and the rest, which has no limit of its own.
const besideWork = nightLimit + 5*time.Minute

// workLock is the machine's lock as a call of Work holds it.
type workLock struct {
	f    *os.File
	says FailToPassHolder
}

// takeWorkLock takes the machine's lock for a call that begins now. Where
// another holds it the error is syscall.EWOULDBLOCK, and holder is who, nil
// where it has not said. A look at a free lock holds it for an instant, so one
// found held is tried again after a short wait, lockTries times in all.
func (f *FailToPass) takeWorkLock() (l *workLock, holder *FailToPassHolder, err error) {
	since := f.clock().UTC()
	l = &workLock{says: FailToPassHolder{Project: f.Charter.Project, Work: WorkLook, Process: os.Getpid(), Since: since, Until: since.Add(besideWork)}}
	var who string
	l.f, who, err = takeLockLine(f.Paths.FailToPassLock(), workLockWhat, l.says.line,
		"The file would name another's work, so none is done", fewTries())
	if err != nil {
		return nil, heldBy(who), err
	}
	return l, nil, nil
}

// workLockWhat is the machine's lock in an error's words.
const workLockWhat = "the machine's lock of the fail-to-pass check"

// fewTries has a lock tried lockTries times in all, lockWait apart.
func fewTries() func(who string) bool {
	tries := 0
	return func(string) bool {
		if tries++; tries == lockTries {
			return false
		}
		lockWait()
		return true
	}
}

// works writes into the lock's file the piece of work its call is about to do,
// which ends inside bound: in place, since the lock is on the open file.
func (l *workLock) works(work FailToPassWork, id string, bound time.Duration) error {
	l.says.Work, l.says.Ticket, l.says.Until = work, id, l.says.Since.Add(besideWork+bound)
	return writeLock(l.f, l.says.line())
}

// stopTime gives when ctx ended by the clock, for a caller that asks once it
// has. done is called when nobody asks any more, and leaves nothing running.
func (f *FailToPass) stopTime(ctx context.Context) (at func() time.Time, done func()) {
	ended := make(chan time.Time, 1)
	stop := context.AfterFunc(ctx, func() { ended <- f.clock() })
	at = sync.OnceValue(func() time.Time { return <-ended })
	return at, func() {
		if !stop() {
			at()
		}
	}
}

// release lets go of the lock. The file stays as it is, and so names the last
// call's project.
func (l *workLock) release() { _ = l.f.Close() }
