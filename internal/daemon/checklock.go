package daemon

import (
	"errors"
	"fmt"
	"io"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
)

// The machine's lock of the fail-to-pass check, as the daemon goes by it. A
// piece of the check's work fills the machine for minutes, so while one goes,
// of whatever project, no daemon on the machine starts anything beside it. The
// daemon looks at the lock at each tick (run.ReadFailToPassLock) and never
// waits for it.

// unnamedLong is how long the lock may be held by nobody named before the
// daemon warns of it. A call names itself an instant after it takes the lock,
// and lets go of it where it cannot, and a daemon that marks what it told holds
// it for an instant and names nobody, so what holds it longer is neither.
const unnamedLong = 10 * time.Minute

// checkLock is what the daemon remembers from one look at the lock to the
// next. The tick's goroutine alone reads and writes it.
type checkLock struct {
	// waiting is the wait as last said, nil where runs wait for nothing. Its
	// holder has a project, a work, and a ticket alone, and none of them where
	// the lock names nobody.
	waiting *run.FailToPassHolder
	// found is set once a look of the tick's pick found the lock held.
	found bool
	// unnamed is when a look first found the lock held by nobody named, zero
	// where the last look did not, and warned whether that was warned of.
	unnamed time.Time
	warned  bool
	// unread is why the lock could not be looked at, as last said.
	unread string
	// stopped is the call that got the daemon's stop signal while it held the
	// lock, nil where none did. unconfirmed is why a stuck call's process was
	// not signalled, and refused why the system took no signal for it, each as
	// last said.
	stopped     *stoppedCall
	unconfirmed string
	refused     string
}

// stoppedCall is a call of the check's that got the stop signal: what the lock
// said of it, when its process started, when the signal had gone out, and
// whether the kill has gone out since.
type stoppedCall struct {
	run.FailToPassHolder
	started, at time.Time
	killed      bool
}

// wall is the time by the wall clock alone. The lock's times are another
// process's, and a machine that sleeps stops the clock that Go otherwise
// measures by.
func (s *server) wall() time.Time { return s.now().Round(0) }

// waitsForCheck reports whether runs wait for a piece of the check's work: the
// machine's lock is held, whoever by, or this daemon's own piece goes, which
// takes the lock only once it is set up. A lock that cannot be looked at holds
// nothing back by itself, since nothing would ever end that wait. Each is said
// once, until it changes; the daemon's own piece is said as it starts and ends.
func (s *server) waitsForCheck() bool {
	p := s.children.piece()
	own := p != nil && !p.hasEnded()
	l, path := &s.check, s.o.Paths.FailToPassLock()
	look := run.ReadFailToPassLock(s.o.Paths)
	if look.State == run.LockNotKnown {
		s.sayOnce(&l.unread, "the machine's lock of the fail-to-pass check could not be looked at; no run waits for it until it can", look.Err.Error())
	} else {
		l.unread = ""
	}
	if look.State != run.LockHeldUnnamed {
		l.unnamed, l.warned = time.Time{}, false
	}
	var by run.FailToPassHolder
	switch look.State {
	case run.LockHeld:
		by = run.FailToPassHolder{Project: look.Holder.Project, Work: look.Holder.Work, Ticket: look.Holder.Ticket}
	case run.LockHeldUnnamed:
	case run.LockFree, run.LockNotKnown:
		fallthrough
	default:
		if l.waiting != nil && !own {
			l.waiting = nil
			s.log.Info("no run waits for the fail-to-pass check any more", "lock", path)
		}
		return own
	}
	if l.waiting == nil || *l.waiting != by {
		l.waiting = &by
		if by.Project == "" {
			s.log.Info("runs wait for the fail-to-pass check: its lock on this machine is held, and does not say by whom yet", "lock", path)
		} else {
			s.log.Info("runs wait for the fail-to-pass check going on this machine", "project", cli.WrittenOut(by.Project), "work", string(by.Work), "ticket", by.Ticket, "until_at_the_latest", look.Holder.Until.Format(time.RFC3339))
		}
	}
	if by.Project == "" {
		now := s.wall()
		if l.unnamed.IsZero() {
			l.unnamed = now
		}
		if !l.warned && !now.Before(l.unnamed.Add(unnamedLong)) {
			l.warned = true
			s.log.Warn("runs have waited long for a lock that names nobody; end the process that holds it if it is no check", "lock", path, "since", l.unnamed.Format(time.RFC3339), "find_it_with", findHolder(path))
		}
	}
	return true
}

// startWaits is waitsForCheck right before the start of a child, whatever its
// kind: between the tick's first look and a start come the charter's fetch, a
// sign-in's renewal, and other starts, and a check may have begun meanwhile.
// Once a look of the pick found the lock held, nothing more starts in it, the
// lock free again or not. What did not start is then not judged either, so its
// ticket is as a tick that waited from its beginning leaves it.
func (s *server) startWaits() bool {
	l := &s.check
	l.found = l.found || s.waitsForCheck()
	return l.found
}

// stuckKillAfter is how long a stuck call has to end after the stop signal
// before it is killed.
const stuckKillAfter = 5 * time.Minute

// stuckRelook is the wait between the two looks at the lock that a signal
// needs. For the instant between a call's taking of the lock and its writing of
// its own line, and while a daemon marks what it told (run.MarkFailToPassTold),
// the lock is held and still names the last call, whose process may live on
// past its time and is not stuck. Tests replace it.
var stuckRelook = func() { time.Sleep(100 * time.Millisecond) }

// sendToGroup sends a signal to a process group, a stuck check's or a child's.
// Tests replace it, so that a process they made up is no process of the
// machine's.
var sendToGroup = func(pgid int, sig syscall.Signal) error { return syscall.Kill(-pgid, sig) }

// sameCall reports whether two looks at the lock name one call. Its work, its
// ticket, and its latest end change as the call goes on.
func sameCall(a, b run.FailToPassHolder) bool {
	return a.Project == b.Project && a.Process == b.Process && a.Since.Equal(b.Since)
}

// stopStuckCheck ends a call of the check's, of whatever project, that still
// holds the machine's lock past the latest end the lock gives and the grace a
// run has past its bound (backstopGrace): the stop signal to its process
// group, and at the first tick stuckKillAfter later the kill. Any daemon of the
// machine does it, its lease lost or not, since nothing else on the machine
// starts until the lock is free.
//
// Right before each signal the lock names the same call at a second look, and
// the kernel's table confirms the process as it does a run's (confirmLed), at
// the kill as the very process that got the stop signal. One not confirmed is
// left alone, and said once. A signal that the system refuses counts as not
// sent, so the next tick tries it again.
func (s *server) stopStuckCheck() {
	l := &s.check
	stuck := func() (h run.FailToPassHolder, past bool) {
		look := run.ReadFailToPassLock(s.o.Paths)
		if look.State == run.LockHeld {
			h = *look.Holder
		}
		// Forgotten once the lock is free or another call's: each call gets its
		// own five minutes.
		if l.stopped != nil && (look.State == run.LockFree || look.State == run.LockHeld && !sameCall(h, l.stopped.FailToPassHolder)) {
			l.stopped = nil
		}
		return h, look.State == run.LockHeld && !s.wall().Before(h.Until.Add(backstopGrace))
	}
	h, past := stuck()
	if !past {
		l.unconfirmed, l.refused = "", ""
		return
	}
	if l.stopped != nil && (l.stopped.killed || s.wall().Before(l.stopped.at.Add(stuckKillAfter))) {
		return
	}
	stuckRelook()
	again, past := stuck()
	if !past || !sameCall(again, h) {
		return
	}
	h = again
	attrs := []any{"project", cli.WrittenOut(h.Project), "work", string(h.Work), "ticket", h.Ticket, "pid", h.Process, "since", h.Since.Format(time.RFC3339), "until", h.Until.Format(time.RFC3339), "lock", s.o.Paths.FailToPassLock()}
	started, why := s.confirmLed(run.LockHolder{PID: h.Process, Since: h.Since}, true)
	if why == "" && l.stopped != nil && !started.Equal(l.stopped.started) {
		why = fmt.Sprintf("process %d started at %s, and is not the one that got the stop signal", h.Process, started.Format(time.RFC3339))
	}
	if why != "" {
		s.sayOnce(&l.unconfirmed, "a fail-to-pass check is past its time and still holds the machine's lock, and its process is not confirmed, so it is left alone; runs wait until the lock is free", why, append(attrs, "find_it_with", findHolder(s.o.Paths.FailToPassLock()))...)
		return
	}
	// The signal is the next thing after the table's answer. A log line can
	// wait, as on a terminal whose output is held, and the process may be
	// another by its end, so nothing is said before the signal went out.
	sig := syscall.SIGTERM
	if l.stopped != nil {
		sig = syscall.SIGKILL
	}
	err := sendToGroup(h.Process, sig)
	sent := s.wall()
	l.unconfirmed = ""
	switch {
	case errors.Is(err, syscall.ESRCH):
		// The group ended by itself since the table was read.
	case err != nil:
		s.sayOnce(&l.refused, "a fail-to-pass check is past its time, and the system refused the signal that ends it; the next tick tries again", fmt.Sprintf("%s to process group %d: %v", sig, h.Process, err), append(attrs, "signal", sig.String())...)
	case l.stopped == nil:
		l.stopped, l.refused = &stoppedCall{FailToPassHolder: h, started: started, at: sent}, ""
		s.log.Warn("a fail-to-pass check still going past its time; the stop signal was sent to its process group", append(attrs, "signal", sig.String(), "grace", backstopGrace.String(), "kill_after", stuckKillAfter.String())...)
	default:
		l.stopped.killed, l.refused = true, ""
		s.log.Error("a fail-to-pass check still going after the stop signal was killed", append(attrs, "signal", sig.String())...)
	}
}

// findHolder is how a person finds the process that holds the lock at path, as
// a shell takes it.
func findHolder(path string) string { return "lsof " + charter.ShellWord(path) }

// CheckWait is what `saasy serve status` says of the machine's lock of the
// fail-to-pass check, where it is held or cannot be looked at.
type CheckWait struct {
	Lock string `json:"lock"`
	// Holder is the piece of work that runs wait for, nil where the lock names
	// nobody. Unread is why the lock could not be looked at, "" where it could.
	Holder *run.FailToPassHolder `json:"holder,omitempty"`
	Unread string                `json:"unread,omitempty"`
}

// checkWaitOf looks at the lock for serve status, on the machine whose daemon
// holds the lease st: another machine's lock is not seen from here. It is nil
// where nobody holds the lock.
func checkWaitOf(st LeaseStatus, p config.Paths, machine string) *CheckWait {
	if !st.Held || st.Expired || st.Holder == nil || st.Holder.Machine != machine {
		return nil
	}
	wait := &CheckWait{Lock: p.FailToPassLock()}
	switch look := run.ReadFailToPassLock(p); look.State {
	case run.LockHeld:
		wait.Holder = look.Holder
	case run.LockHeldUnnamed:
	case run.LockNotKnown:
		wait.Unread = look.Err.Error()
	case run.LockFree:
		fallthrough
	default:
		return nil
	}
	return wait
}

// workSaid is what a call that holds the lock does, for a person.
func workSaid(work run.FailToPassWork) string {
	switch work {
	case run.WorkLook:
		return "the look at which merged tickets are due"
	case run.WorkMachineTest:
		return "a machine test"
	case run.WorkCheck:
		return "the check of a merged ticket"
	}
	return string(work)
}

// printCheckWait is the lock for a person at now. The project's name is another
// process's word, and is printed as outside text.
func printCheckWait(w io.Writer, c cli.Palette, wait *CheckWait, now time.Time) {
	if wait == nil {
		return
	}
	lock := "its lock is " + cli.WrittenOut(wait.Lock)
	h := wait.Holder
	switch {
	case wait.Unread != "":
		fmt.Fprintf(w, "%s whether runs wait for a fail-to-pass check on this machine could not be looked at: %s\n", c.Yellow("warning:"), cli.WrittenOut(wait.Unread))
	case h == nil:
		fmt.Fprintf(w, "%s runs wait for a fail-to-pass check on this machine that does not say whose it is; %s, and `%s` finds the process that holds it\n", c.Yellow("waiting"), lock, cli.WrittenOut(findHolder(wait.Lock)))
	default:
		on := ""
		if h.Ticket != "" {
			on = ", ticket " + c.Cyan(h.Ticket)
		}
		past := ""
		if now.After(h.Until) {
			past = ", which is past"
		}
		fmt.Fprintf(w, "%s runs wait for the fail-to-pass check of project %s: %s%s, process %d, since %s, until %s at the latest%s; %s\n", c.Yellow("waiting"), c.Bold(cli.WrittenOut(h.Project)), workSaid(h.Work), on, h.Process, h.Since.UTC().Format(time.RFC3339), h.Until.UTC().Format(time.RFC3339), past, lock)
	}
}
