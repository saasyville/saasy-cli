package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The reconcile: a daemon started after one that was killed finds the runs
// its predecessor left going on this machine by the Builders' run locks,
// which the kernel drops when a run's process ends, and takes up as its own
// each run whose process it confirms and that a daemon started. A run of a
// person's, and a lock held by a process it cannot confirm, are left alone,
// their Builders busy until the locks free.

// startSlack is how far after its run lock's time a process may have
// started and still be the run's: both are wall-clock times, and the lock's
// is in whole seconds.
const startSlack = 5 * time.Second

// What holds a Builder's run lock that the daemon has not adopted.
const (
	// lockBeforeClaim: a run whose record is not in its directory yet, so
	// before its claim; adopted once the record is there and says unattended.
	lockBeforeClaim = "a run before its claim"
	// lockHandRun: a run whose record says a person started it.
	lockHandRun = "a run started by hand"
	// lockUnknown: a holder not confirmed as a run of the daemon's or a
	// person's.
	lockUnknown = "unknown"
)

// heldLock is a Builder's run lock held by a run the daemon has not adopted
// (lockBeforeClaim, lockHandRun, lockUnknown), as the last look found it:
// the Builder is busy until it frees. why says what was not confirmed, for
// an unknown; shadow is set where this machine's record says the run is a
// shadow's, which holds back no real run of its repository; unread is a lock
// that is taken for held because it could not be probed.
type heldLock struct {
	kind, runID, why string
	pid              int
	shadow, unread   bool
}

// reconcile is the pass at start, after the lease is taken and before the
// first tick, which the pick counts what it finds by. Rule 1, the live runs:
// every Builder's run lock under the project's locks folder is looked at
// (lookAtLock). Rule 2, the dead runs of this machine, follows it
// (dead.go): each ticket a dead run left mid-state is failed and judged,
// once what is left of its session is stopped, and then what is left of the
// sessions of the other runs not going; when the records cannot be pulled,
// the dead runs are the first tick's that can pull them. Rule 3 is the
// tick's (failOverdue). Last, the project's pulls folder is made where it is
// missing and swept (sweepPulls).
func (s *server) reconcile(ctx context.Context) {
	entries, err := os.ReadDir(s.o.Paths.Locks(s.o.Project))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Error("the run locks could not be listed; no run a daemon before this one left going is taken up, and a run started for a builder whose run is still going is refused by its lock", "error", err.Error())
	}
	for _, e := range entries {
		builder, ok := strings.CutSuffix(e.Name(), ".lock")
		if !ok || builder == "" || !e.Type().IsRegular() {
			continue
		}
		s.lookAtLock(builder)
	}
	s.failDeadRuns(ctx)
	s.stopLeftSessions(ctx)
	s.sweepPulls()
}

// recheckLocks looks again, at each tick, at every Builder's run lock under
// the project's locks folder, one taken after the daemon's start among them,
// a run by hand's say, which may start at any time, and at those a run the
// daemon has not adopted held at the last look: one that has freed lets its
// Builder go, and a run before its claim whose record is now there is
// adopted. A Builder whose run this daemon started is not looked at: its lock
// is its child's. Called on the tick's goroutine, as reconcile is: the two
// alone write locks.
func (s *server) recheckLocks() {
	entries, _ := os.ReadDir(s.o.Paths.Locks(s.o.Project))
	seen := map[string]bool{}
	for _, e := range entries {
		if builder, ok := strings.CutSuffix(e.Name(), ".lock"); ok && builder != "" && e.Type().IsRegular() {
			seen[builder] = true
		}
	}
	for builder := range s.locks {
		seen[builder] = true
	}
	for builder := range seen {
		if !s.children.Busy(builder) {
			s.lookAtLock(builder)
		}
	}
}

// lockHeld reports whether a run the daemon has not adopted holds the
// Builder's run lock: the Builder is busy for the pick. lockHeldReal is
// lockHeld of a run that is no shadow's.
func (s *server) lockHeld(builder string) bool {
	_, ok := s.locks[builder]
	return ok
}

func (s *server) lockHeldReal(builder string) bool {
	h, ok := s.locks[builder]
	return ok && !h.shadow
}

// lookAtLock judges the Builder's run lock (rule 1 above). A lock that is
// held names its run, the run's process, and when it was taken; the process
// is confirmed before the run is counted (confirm); this machine's copy of
// the run's record, in the run's directory, names the ticket, the bound,
// and whether a daemon started the run. A confirmed run of the daemon's is
// adopted; anything else that holds the lock is kept in locks, said once
// until it changes, and left alone. A lock that cannot be probed is taken
// for held, as a pause flag that cannot be read is a pause.
func (s *server) lookAtLock(builder string) {
	held, line, err := run.ProbeLock(s.o.Paths.BuilderLock(s.o.Project, builder))
	switch {
	case err != nil:
		s.keepLock(builder, heldLock{kind: lockUnknown, why: err.Error(), unread: !held})
		return
	case !held:
		if was, ok := s.locks[builder]; ok {
			delete(s.locks, builder)
			s.log.Info("the builder's run lock is free; the builder is free again", "builder", builder, "run", was.runID, "was", was.kind)
		}
		return
	}
	holder, err := run.ParseLockLine(line)
	if err != nil {
		s.keepLock(builder, heldLock{kind: lockUnknown, why: err.Error()})
		return
	}
	h := heldLock{runID: holder.RunID, pid: holder.PID}
	rec, err := run.Kept(s.o.Paths, holder.RunID)
	h.shadow = err == nil && rec.Builder == builder && rec.IsShadow()
	started, why := s.confirm(holder)
	if why != "" {
		h.kind, h.why = lockUnknown, why
		if s.handRunInItsGroup(builder, holder) {
			h.kind, h.why = lockHandRun, ""
		}
		s.keepLock(builder, h)
		return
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
		delete(s.locks, builder)
		s.adopt(builder, holder, started, rec)
		return
	}
	s.keepLock(builder, h)
}

// keepLock keeps what holds the Builder's run lock, and says it when it is
// not what the last look found.
func (s *server) keepLock(builder string, h heldLock) {
	if was, ok := s.locks[builder]; ok && was == h {
		return
	}
	if s.locks == nil {
		s.locks = map[string]heldLock{}
	}
	s.locks[builder] = h
	attrs := []any{"builder", builder, "run", h.runID, "pid", h.pid}
	switch h.kind {
	case lockBeforeClaim:
		s.log.Info("a run before its claim holds the builder's run lock; the builder is busy, and the lock is looked at again each tick", attrs...)
	case lockHandRun:
		s.log.Info("a run started by hand holds the builder's run lock; it is left alone, neither stopped nor judged, and the builder is busy until it ends", attrs...)
	default:
		s.log.Warn("the builder's run lock is held by a process not confirmed as its run's; it is left alone, and the builder is busy until the lock frees", append(attrs, "why", h.why)...)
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
// its run says no daemon started it. Either way it is counted and
// left alone: this names it in the log, and nothing else.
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
// reconcile): counted under the cap and its Builder, held to its bound by the
// backstop from its record's started_at and limits, stopped with the others
// by its group, and judged at its end as any child is (ended), its exit
// status unknown. Its end is its run lock freeing; a lock that cannot be
// probed, or that is held under a line not the run's, leaves it to the
// process, and so does a lock file that is not there while the process
// lives, said once: a probe that finds no file is not an end. Its
// process group is signalled only while its process is the one confirmed,
// by its number and its start, alive and leading its group.
func (s *server) adopt(builder string, h run.LockHolder, started time.Time, rec *ticket.RunRecord) {
	bound := boundOf(rec)
	lock, procs := s.o.Paths.BuilderLock(s.o.Project, builder), s.procTable()
	same := func() bool {
		f, err := procs.facts(h.PID)
		return err == nil && !f.Zombie && f.PGID == h.PID && f.Started.Equal(started)
	}
	// On the child's own goroutine alone, as freed is.
	missing := false
	freed := func() bool {
		held, line, err := run.ProbeLock(lock)
		if err == nil && !held {
			if _, err := os.Lstat(lock); !errors.Is(err, os.ErrNotExist) || !same() {
				return true
			}
			if !missing {
				missing = true
				s.log.Warn("the adopted run's lock file is not there, and its process lives; the run goes on, and its end is its process's", "ticket", rec.Ticket, "builder", builder, "run", rec.RunID, "pid", h.PID)
			}
			return false
		}
		if err == nil {
			if now, err := run.ParseLockLine(line); err == nil && now.RunID == h.RunID {
				return false
			}
		}
		return !same()
	}
	c := &child{
		Ticket: rec.Ticket, Builder: builder, PID: h.PID, Started: rec.StartedAt, Bound: bound, Shadow: rec.IsShadow(),
		GateAgain: gateAgainRecord(rec), adopted: &adoption{same: same, session: s.adoptedSession(rec.Ticket, rec.RunID)},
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
