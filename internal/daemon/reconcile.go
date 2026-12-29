package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The reconcile: a daemon started after one that was killed finds the runs
// its predecessor left going on this machine by the lock each run holds,
// which the kernel drops when the run's process ends, and takes up as its own
// each run whose process it confirms and that a daemon started. A run of a
// person's, and a lock held by a process it cannot confirm, are left alone,
// their Builders' repositories busy until the locks free, unless the run is
// known to be a shadow's.

// startSlack is how far after its run lock's time a process may have
// started and still be the run's: both are wall-clock times, and the lock's
// is in whole seconds.
const startSlack = 5 * time.Second

// lockGoneGrace is how long an adopted run's process may live on once its lock
// file is gone before that is said: a run removes the file itself as it ends,
// a moment before its process does. Tests shorten it.
var lockGoneGrace = 10 * time.Second

// What holds a run lock that the daemon has not adopted.
const (
	// lockBeforeClaim: a run whose record is not in its directory yet, so
	// before its claim; adopted once the record is there and says unattended.
	lockBeforeClaim = "a run before its claim"
	// lockHandRun: a run whose record says a person started it.
	lockHandRun = "a run started by hand"
	// lockUnwritten: a lock whose line is empty at its first look, as for the
	// moment between a run's taking of it and its writing of it.
	lockUnwritten = "a run whose lock does not name it yet"
	// lockUnknown: a holder not confirmed as a run of the daemon's or a
	// person's.
	lockUnknown = "unknown"
	// lockUnread: a lock that could not be looked at. Its Builder's repository
	// waits for it as for one held, but it is no run that goes.
	lockUnread = "a lock that could not be looked at"
)

// listRunLocks is the daemon's listing of the runs' own locks; a test stands in
// for it.
var listRunLocks = run.RunLocks

// heldLock is a run lock held by a run the daemon has not adopted, or one that
// could not be looked at (the kinds above), as the last look found it: its
// Builder's repository is busy until it frees, but for a shadow's. why says
// what was not confirmed, for an unknown, or what stopped the look; shadow is
// set where this machine's record says the run is a shadow's, which holds back
// no real run of its repository.
type heldLock struct {
	lock             run.RunLock
	kind, runID, why string
	pid              int
	shadow           bool
}

// reconcile is the pass at start, after the lease is taken and before the
// first tick, which the pick counts what it finds by. Rule 1, the live runs:
// every run's own lock under the project's locks folder is looked at
// (lookAtLock). Rule 2, the dead runs of this machine, follows it
// (dead.go): each ticket a dead run left mid-state is failed and judged,
// once what is left of its session is stopped, and then what is left of the
// sessions of the other runs not going; when the records cannot be pulled,
// the dead runs are the first tick's that can pull them. Rule 3 is the
// tick's (failOverdue). Last, the project's pulls folder is made where it is
// missing and swept (sweepPulls).
func (s *server) reconcile(ctx context.Context) {
	locks, err := listRunLocks(s.o.Paths, s.o.Project)
	if err != nil {
		s.log.Error("the run locks could not be listed; no run a daemon before this one left going is taken up, and a run started for a ticket whose run is still going is refused by the ticket's lock", "error", err.Error())
	}
	s.lookAtLocks(locks)
	s.failDeadRuns(ctx)
	s.stopLeftSessions(ctx)
	s.sweepPulls()
}

// recheckLocks looks again, at each tick, at every run's own lock under the
// project's locks folder, one taken after the daemon's start among them, a
// run by hand's say, which may start at any time, and at those a run the
// daemon has not adopted held at the last look: one that has freed lets its
// Builder's repository go, and a run before its claim whose record is now
// there is adopted. The error is of a folder that could not be listed, in which
// case a run may go that this look did not find. Called on the tick's
// goroutine, as reconcile is: the two alone write locks.
func (s *server) recheckLocks() error {
	locks, err := listRunLocks(s.o.Paths, s.o.Project)
	for _, h := range s.locks {
		if !slices.Contains(locks, h.lock) {
			locks = append(locks, h.lock)
		}
	}
	s.lookAtLocks(locks)
	return err
}

// lookAtLocks judges each of locks (lookAtLock), and says once, until it
// changes, which files of ended runs could not be removed.
func (s *server) lookAtLocks(locks []run.RunLock) {
	var left []error
	for _, lock := range locks {
		if err := s.lookAtLock(lock); err != nil {
			left = append(left, err)
		}
	}
	if len(left) == 0 {
		s.leftLocksSaid = ""
		return
	}
	s.sayOnce(&s.leftLocksSaid, "the lock file of a run that has ended could not be removed; it holds nothing back, and each tick tries again", errors.Join(left...).Error())
}

// lockHeldReal reports whether a run of the Builder's that the daemon has not
// adopted, and that is not known to be a shadow's, holds its lock: the
// Builder's repository is busy for the pick.
func (s *server) lockHeldReal(builder string) bool {
	for _, h := range s.locks {
		if h.lock.Builder == builder && !h.shadow {
			return true
		}
	}
	return false
}

// ofChild reports whether a held lock is that of a child of this daemon's,
// which is counted by the child: by the run, or before the child has said its
// run, by the process its line names. A line that names neither says nothing of
// whose the lock is, since a Builder may have several children in setup.
func (s *server) ofChild(lock run.RunLock, line string) bool {
	holder, err := lock.Holder(line)
	return slices.ContainsFunc(s.children.all(), func(c *child) bool {
		if err != nil {
			return lock.RunID != "" && c.RunID() == lock.RunID
		}
		return c.RunID() == holder.RunID || c.PID == holder.PID
	})
}

// lookAtLock judges one run's lock (rule 1 above). A lock that is
// held names its run, the run's process, and when it was taken; the process
// is confirmed before the run is counted (confirm); this machine's copy of
// the run's record, in the run's directory, names the ticket, the bound,
// and whether a daemon started the run. A confirmed run of the daemon's is
// adopted; anything else that holds the lock is kept in locks, said once
// until it changes, and left alone, a line still empty at its second look an
// unknown. A lock that is not known is kept too, as lockUnread. The file of a
// run that ended without removing it
// is removed here; the lock that an older saasy's run held is its Builder's and
// stays, since another such run may be opening it. The error is of a file that
// could not be removed.
func (s *server) lookAtLock(lock run.RunLock) error {
	builder := lock.Builder
	look := run.LookAtLock(lock.Path)
	line := look.Line
	if look.State != run.LookNotKnown {
		delete(s.unreadLocks, lock.Path)
	}
	// A child's own lock holds nothing back beside the child, however little of
	// it could be looked at.
	if look.State != run.LookFree && s.ofChild(lock, line) {
		delete(s.locks, lock.Path)
		return nil
	}
	switch look.State {
	case run.LookNotKnown:
		s.keepLock(heldLock{lock: lock, kind: lockUnread, why: look.Err.Error()})
		return nil
	case run.LookFree:
		if was, ok := s.locks[lock.Path]; ok {
			delete(s.locks, lock.Path)
			s.log.Info("the run lock is free; it holds nothing back any more", "builder", builder, "run", cmp.Or(was.runID, lock.RunID), "was", was.kind)
		}
		if lock.RunID == "" {
			return nil
		}
		return run.ClearRunLock(lock.Path)
	case run.LookHeld:
	}
	if look.Err != nil {
		s.keepLock(heldLock{lock: lock, kind: lockUnknown, why: look.Err.Error()})
		return nil
	}
	if _, seen := s.locks[lock.Path]; line == "" && !seen {
		s.keepLock(heldLock{lock: lock, kind: lockUnwritten})
		return nil
	}
	holder, err := lock.Holder(line)
	if err != nil {
		s.keepLock(heldLock{lock: lock, kind: lockUnknown, why: err.Error()})
		return nil
	}
	h := heldLock{lock: lock, runID: holder.RunID, pid: holder.PID}
	rec, err := run.Kept(s.o.Paths, holder.RunID)
	h.shadow = err == nil && rec.Builder == builder && rec.IsShadow()
	started, why := s.confirm(holder)
	if why != "" {
		h.kind, h.why = lockUnknown, why
		if s.handRunInItsGroup(builder, holder) {
			h.kind, h.why = lockHandRun, ""
		}
		s.keepLock(h)
		return nil
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		h.kind = lockBeforeClaim
	case err != nil:
		h.kind, h.why = lockUnknown, "this machine's record of its run could not be read: "+err.Error()
	case rec.Builder != builder:
		h.kind, h.why = lockUnknown, fmt.Sprintf("this machine's record of its run is of builder %s", rec.Builder)
	case !rec.Unattended:
		h.kind = lockHandRun
	case s.children.Running(rec.Ticket) && !h.shadow, s.children.RunningShadow(rec.Ticket) && h.shadow:
		h.kind, h.why = lockUnknown, fmt.Sprintf("a run of its ticket %s is going here already", rec.Ticket)
	default:
		delete(s.locks, lock.Path)
		s.adopt(lock, holder, started, rec)
		return nil
	}
	s.keepLock(h)
	return nil
}

// keepLock keeps what holds a run lock, and says it when it is not what the
// last look found.
func (s *server) keepLock(h heldLock) {
	if was, ok := s.locks[h.lock.Path]; ok && was == h {
		return
	}
	if s.locks == nil {
		s.locks = map[string]heldLock{}
	}
	s.locks[h.lock.Path] = h
	attrs := []any{"builder", h.lock.Builder, "run", cmp.Or(h.runID, h.lock.RunID), "pid", h.pid, "shadow", h.shadow}
	switch h.kind {
	case lockUnread:
		s.sayUnread(h.lock.Path, "a run lock could not be looked at, so its holder is not confirmed as its run's; its builder's repository is busy until it can be", h.why, "builder", h.lock.Builder, "run", h.lock.RunID)
	case lockBeforeClaim:
		s.log.Info("a run before its claim holds its run lock; its builder's repository is busy, and the lock is looked at again each tick", attrs...)
	case lockHandRun:
		s.log.Info("a run started by hand holds its run lock; it is left alone, neither stopped nor judged, and its builder's repository is busy until it ends, unless it is a shadow's", attrs...)
	case lockUnwritten:
		s.log.Info("a run lock is held whose line is still empty; its builder's repository is busy, and the lock is looked at again", attrs...)
	default:
		s.log.Warn("a run lock is held by a process not confirmed as its run's; it is left alone, and its builder's repository is busy until the lock frees, unless it is a shadow's", append(attrs, "why", h.why)...)
	}
}

// confirm says why the process a run lock's line names is not confirmed as
// the run's, or returns when it started: it is alive, of this user, the
// leader of its own process group as the launch made it, and started no
// later than the lock was taken, with startSlack. Every fact is the kernel's
// process table's (procFacts).
func (s *server) confirm(h run.LockHolder) (started time.Time, why string) {
	return s.confirmLed(h, true)
}

// handRunInItsGroup reports whether the holder of a lock that confirm did not
// confirm is a run started by hand in its parent's process group: it fails
// no check but the leader's, which a run started by hand need not pass (one
// a script started is in the script's group), and this machine's record of
// its run says no daemon started it. Either way it is left alone and holds back
// what a held lock does: this names it in the log, and nothing else.
func (s *server) handRunInItsGroup(builder string, h run.LockHolder) bool {
	if _, why := s.confirmLed(h, false); why != "" {
		return false
	}
	rec, err := run.Kept(s.o.Paths, h.RunID)
	return err == nil && rec.Builder == builder && !rec.Unattended
}

// confirmLed is confirm, with the check that the process leads its own group
// made only with leader.
func (s *server) confirmLed(h run.LockHolder, leader bool) (started time.Time, why string) {
	f, err := s.procTable().facts(h.PID)
	switch {
	case errors.Is(err, errNoProcess):
		return time.Time{}, fmt.Sprintf("process %d is gone", h.PID)
	case err != nil:
		return time.Time{}, err.Error()
	case f.Zombie:
		return time.Time{}, fmt.Sprintf("process %d has ended", h.PID)
	case f.RUID != os.Getuid() || f.EUID != os.Getuid():
		return time.Time{}, fmt.Sprintf("process %d is not this user's", h.PID)
	case leader && f.PGID != h.PID:
		return time.Time{}, fmt.Sprintf("process %d does not lead its own process group (its group is %d)", h.PID, f.PGID)
	case f.Started.After(h.Since.Add(startSlack)):
		return time.Time{}, fmt.Sprintf("process %d started at %s, after the lock was taken at %s", h.PID, f.Started.Format(time.RFC3339), h.Since.Format(time.RFC3339))
	}
	return f.Started, ""
}

// procTable is the kernel's process table, or a test's stand-in for it.
func (s *server) procTable() processTable {
	if s.procs != nil {
		return s.procs
	}
	return kernelProcs{}
}

// adopt takes a confirmed run of the daemon's up as a child (rule 1 of the
// reconcile): counted among the machine's runs, by its place or without one
// (unplaced), held to its bound by the
// backstop from its record's started_at and limits, stopped with the others
// by its group, and judged at its end as any child is (ended), its exit
// status unknown. Its end is its run lock freeing; a lock that is not known,
// or that is held under a line not the run's, leaves it to the
// process, and so does a lock file that is not there while the process
// lives, said once where it lives on past lockGoneGrace: a probe that finds no
// file is not an end. Nor is a process that could not be looked up, said once
// until the reason changes. Its
// process group is signalled only while its process is the one confirmed,
// by its number and its start, alive and leading its group.
func (s *server) adopt(lock run.RunLock, h run.LockHolder, started time.Time, rec *ticket.RunRecord) {
	bound, builder, procs := boundOf(rec), lock.Builder, s.procTable()
	same := func() bool {
		f, err := procs.facts(h.PID)
		return err == nil && !f.Zombie && f.PGID == h.PID && f.Started.Equal(started)
	}
	gone := func() (bool, error) {
		f, err := procs.facts(h.PID)
		if errors.Is(err, errNoProcess) {
			return true, nil
		}
		return err == nil && (f.Zombie || !f.Started.Equal(started)), err
	}
	// On the child's own goroutine alone, as freed is.
	var missing time.Time
	said, unseen := false, ""
	ended := func() bool {
		is, err := gone()
		if err != nil {
			s.sayOnce(&unseen, "the process of an adopted run could not be looked up; the run goes on, and is looked for again", err.Error(), "ticket", rec.Ticket, "builder", builder, "run", rec.RunID, "pid", h.PID)
		} else {
			unseen = ""
		}
		return is
	}
	freed := func() bool {
		look := run.LookAtLock(lock.Path)
		switch look.State {
		case run.LookNotKnown:
		case run.LookFree:
			if !look.NoFile || ended() {
				return true
			}
			if missing.IsZero() {
				missing = time.Now()
			}
			if !said && time.Since(missing) >= lockGoneGrace {
				said = true
				s.log.Warn("the adopted run's lock file is not there, and its process lives; the run goes on, and its end is its process's", "ticket", rec.Ticket, "builder", builder, "run", rec.RunID, "pid", h.PID)
			}
			return false
		case run.LookHeld:
			if now, err := run.ParseLockLine(look.Line); err == nil && now.RunID == h.RunID {
				return false
			}
		}
		return ended()
	}
	c := &child{
		Ticket: rec.Ticket, Builder: builder, PID: h.PID, Started: rec.StartedAt, Bound: bound, Shadow: rec.IsShadow(),
		GateAgain: gateAgainRecord(rec), adopted: &adoption{same: same, gone: gone, session: s.adoptedSession(rec.Ticket, rec.RunID)},
		runID: rec.RunID,
	}
	// Said before the child is watched: a run that ends at once is said to
	// end after it was said to be adopted.
	s.log.Info("run adopted: a daemon before this one started it, and its process is confirmed; it is held to its bound, stopped with the others, and judged at its end", "ticket", rec.Ticket, "builder", builder, "run", rec.RunID, "pid", h.PID, "started", rec.StartedAt.Format(time.RFC3339), "bound", bound.String(), "gate_again", c.GateAgain)
	s.children.adopt(c, freed, s.ended)
}

// gateAgainRecord reports whether rec, the record of a live run the reconcile
// adopts, is a gate-again's, by a mark that is a gate-again's alone: a real
// run's stands at verifying, where a gate-again's claim puts it and it stays
// until its end, with a commit verified and no session, naming the run it
// continues; a shadow's, which claims nothing and stands in_progress, has the
// marks of a gate judged again (ticket.RunRecord.IsGateAgain), which no other
// shadow record has. A round's record and the cap's name the run they
// continue too, and a round's stands at verifying only once its session ran
// (session_end), so continues alone is no mark of it.
func gateAgainRecord(rec *ticket.RunRecord) bool {
	if rec.IsShadow() {
		return rec.IsGateAgain()
	}
	return rec.Status == ticket.StatusVerifying && rec.VerifiedCommit != "" && rec.SessionEnd == "" && rec.Continues != ""
}

// adoptedSession is how the kill of an adopted run judges the session group
// its run directory names (Children.kill): the group is killed only when it
// is found the run's session then (sessionWhy), as rule 2 finds a dead run's;
// one that is not is said, and left. Called under the set's lock.
func (s *server) adoptedSession(id, runID string) func(pgid int) bool {
	return func(pgid int) bool {
		switch why := s.sessionWhy(pgid, runID); why {
		case "":
			return true
		case groupEmpty:
			return false
		default:
			s.log.Warn("the adopted run's session group is not killed with it, since it is not found to be the run's session", "ticket", id, "run", runID, "pgid", pgid, "why", why)
			return false
		}
	}
}
