package daemon

import (
	"context"
	"fmt"
	"slices"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The backstop: a run ends itself at its bound, and records that it did. A
// child that is still going well past it is stopped by the daemon as a stop
// stops it, killed if it will not end, and its failure recorded for it.

// backstopGrace is how long past its bound a child is let go on before the
// daemon sends it the stop signal.
//
// A run that ends itself at its bound can take sixteen minutes and twenty
// seconds past it to do so: its session's stop grace (twenty seconds), the
// bridge call under way when the session went, which the broker finishes (five
// minutes, the broker's callTimeout in internal/bridge), the salvage of what
// the session committed, its collect, its move to verifying, its search, and
// its push under one bound (five minutes, run.salvageTimeout: here, the run's
// context ended at its bound, from the salvage's start, after the stop's grace
// and the bridge's call; run's attempt.salvage says the rule), the ask that
// tells the open pull request no gate judged the push (a minute,
// run.unjudgedTimeout), and the records write of its failure or its block
// (five minutes, run.recordTimeout). One whose bound passes as its wait for a
// CI lane ends takes less: the records write that closes the wait (five
// minutes, the same timeout), and then that ask and that write. The signal at
// five minutes can land
// inside that, and is harmless there: the run is already on its interrupt
// path, and its salvage and its records write run on contexts of their own, so
// the run takes the signal for the interrupt it is handling; the session is in
// a group of its own and does not get it, nor does the salvage's git, in a
// group of its own too (vcs.BuilderRepo.OwnGroup); and any other git process
// of the run's that gets it removes its own lock files as it ends, so it
// leaves the records writable (git leaves its lock only when it is killed).
// The kill comes childStopBound after the signal, twenty-seven minutes past
// the bound, after the worst case of a run that is ending itself: a child
// killed then was not going to end, and its failure is recorded for it
// (failKilled).
const backstopGrace = 5 * time.Minute

// backstop holds each child to its bound, its run's waits for a CI lane left
// out (latestEnd), judged at each tick by the
// daemon's clock: a child still going backstopGrace past its bound gets the
// stop signal to its process group, and one still going childStopBound after
// that is killed with its session's group. Both are sent only to a child
// still in the set and not yet reaped, under the set's lock (signalGroup). A
// killed child's end records the failure it could not (ended, failKilled).
func (s *server) backstop() {
	now := s.now()
	for _, c := range s.children.all() {
		c.mu.Lock()
		runID, stopped, killed := c.runID, c.stopped, c.killed
		c.mu.Unlock()
		attrs := []any{"ticket", c.Ticket, "builder", c.Builder, "run", runID, "pid", c.PID, "bound", c.Bound.String()}
		switch {
		case killed:
		case stopped.IsZero():
			if now.Before(c.Started.Add(c.Bound+backstopGrace)) || now.Before(s.latestEnd(c, runID).Add(backstopGrace)) {
				continue
			}
			s.children.signalGroup(c, syscall.SIGTERM, func() {
				c.mu.Lock()
				c.stopped = now
				c.mu.Unlock()
				s.log.Warn("run still going past its bound; the stop signal is sent to its process group", append(attrs, "grace", backstopGrace.String(), "kill_after", childStopBound.String())...)
			})
		case !now.Before(stopped.Add(childStopBound)):
			// Marked before the kill is sent, so that the child's end, which
			// cannot come before it, knows it was killed.
			s.children.kill(c, func() {
				c.mu.Lock()
				c.killed = true
				c.mu.Unlock()
				s.log.Error("run still going after the stop bound is killed, with its session", attrs...)
			})
		}
	}
}

// latestEnd is when the bound of child c is over: the one the daemon holds it to,
// and beyond it the waits for a CI lane as this machine's copy of its record adds
// them up, one with no end by the copy's own ci_wait_timeout. The copy is the
// child's own word, so its run_timeout moves nothing here. A child with no copy
// that can be read has waited for no lane that anything here knows of.
func (s *server) latestEnd(c *child, runID string) time.Time {
	end := c.Started.Add(c.Bound)
	if runID == "" {
		return end
	}
	rec, err := run.Kept(s.o.Paths, runID)
	if err != nil {
		s.log.Warn("this machine's record of a run past its bound could not be read, so no wait of its for a CI lane is counted", "ticket", c.Ticket, "run", runID, "error", err.Error())
		return end
	}
	return end.Add(rec.Waited())
}

// goingStatuses are where a run that has not ended leaves its ticket, the
// statuses run.FailDead moves a ticket from.
var goingStatuses = []string{ticket.StatusClaimed, ticket.StatusInProgress, ticket.StatusVerifying}

// failKilled records the failure of a child the backstop killed after its
// claim: its ticket to failed with its record completed from this machine's
// copy in the run's directory (run.FailDead). A ticket the run had already
// moved on from where a going run leaves it (its own failure, its pull
// request), in the moment before the kill, is said as that; what cannot be
// written is logged, and the ticket is left mid-state for the Chief to
// return. The record of the failure written is returned, for the end's
// judgement; nil when none was written.
func (s *server) failKilled(c *child, runID string) *ticket.RunRecord {
	attrs := []any{"ticket", c.Ticket, "builder", c.Builder, "run", runID, "exit", c.exitCode()}
	rec, err := run.Kept(s.o.Paths, runID)
	if err == nil && (rec.Ticket != c.Ticket || rec.Builder != c.Builder) {
		err = fmt.Errorf("it is the record of a run of ticket %s by %s", rec.Ticket, rec.Builder)
	}
	if err != nil {
		s.log.Error("run killed past its bound; its failure is not recorded, since this machine's record of it could not be read, and its ticket is left for the Chief to return", append(attrs, "error", err.Error())...)
		return nil
	}
	reason := fmt.Sprintf("the run was still going %s past its time limit of %s (limits.run_timeout)%s, did not end within %s of the stop signal, and was killed with its session by the daemon", backstopGrace, c.Bound, waitsSaid(rec), childStopBound)
	_, failed, err := run.FailDead(context.Background(), s.svc, rec, reason, s.now())
	if err != nil {
		if t, rerr := s.svc.Store.ReadTicket(c.Ticket); rerr == nil && !slices.Contains(goingStatuses, t.Status) {
			s.log.Info("run killed past its bound had recorded its own end; nothing more is written", append(attrs, "status", t.Status)...)
			return nil
		}
		s.log.Error("run killed past its bound; its failure could not be recorded, and its ticket is left for the Chief to return", append(attrs, "error", err.Error())...)
		return nil
	}
	if failed.Failure == nil {
		// Its copy said it had ended blocked (run.FailDead).
		s.log.Warn("run killed past its bound had ended blocked by its copy; its ticket is blocked", append(attrs, "status", failed.Status)...)
		return failed
	}
	s.log.Warn("run killed past its bound; its ticket is failed", append(attrs, "status", ticket.StatusFailed, "stage", failed.Failure.Stage)...)
	return failed
}
