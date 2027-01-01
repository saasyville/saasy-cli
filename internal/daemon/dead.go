package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The dead runs, the reconcile's rules 2 and 3 (reconcile.go): a run whose
// process is gone leaves its ticket where a going run leaves it, and may
// leave its session running. On this machine a dead run is known by its
// ticket, mid-state with no run going for it here, neither a child nor a run
// lock; what is left of its session is stopped once its process group is
// found to be the session, and the ticket is failed and judged as a child's
// end is. On any machine, a run past its bound by more than the daemon's own
// worst case is dead, and the lease holder fails it from the records.

const (
	// reasonGone is the failure of a dead run found on this machine.
	reasonGone = "the run's process is gone"
	// deadPast is how long past its bound a run is dead on any machine: more
	// than the backstop's kill, backstopGrace and childStopBound past the
	// bound, by which a run the daemon started has ended. A shadow run by
	// hand, with no backstop, may go on past it making its copy for its grade
	// (internal/run/shadow.go), within the copy's own bound, once its record
	// reads done: where the records took that end, no judgement of a dead run
	// takes it up; where this machine's copy alone kept it, the records read
	// it in_progress still, and another machine's daemon fails it once its
	// bound and this one have passed, its copy perhaps still being made.
	deadPast = 30 * time.Minute
	// groupPoll is how often a session's group is looked at during its grace.
	groupPoll = 100 * time.Millisecond
	// groupEmpty is what the check says of a group with no live member.
	groupEmpty = "the group has no live member"
)

// sessionGrace is the session's stop grace, between the stop signal to a
// dead run's session group and the kill.
var sessionGrace = 20 * time.Second

// stopLeftSessions is the end of rule 2: each run directory that still
// holds a session.pgid, of a run of this project, by this machine's copy of
// its record, that is not going here, has what is left of its session
// stopped (stopSession), since it is a session with no run. A run of another
// project is that project's daemon's to look at. A stop asked leaves them to
// the next start.
func (s *server) stopLeftSessions(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	entries, err := os.ReadDir(s.o.Paths.Runs())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Error("the run directories could not be listed; no session a dead run left is stopped", "error", err.Error())
	}
	for _, e := range entries {
		if !e.IsDir() || ctx.Err() != nil {
			continue
		}
		if _, err := os.Lstat(filepath.Join(s.o.Paths.Run(e.Name()), runner.GroupFile)); err != nil {
			continue
		}
		rec, err := run.Kept(s.o.Paths, e.Name())
		if err != nil {
			s.log.Warn("a run directory holds a session's process group, and this machine's record of its run could not be read; it is left", "run", e.Name(), "error", err.Error())
			continue
		}
		if rec.Project == s.o.Project && s.going(rec.Builder, rec.RunID).State == locks.Free {
			s.stopSession(rec.RunID)
		}
	}
}

// failDeadRuns is rule 2 at start, after rule 1: the records are pulled, and
// the dead runs failed (failDeadPulled). A failed pull or fetch
// leaves rule 2 owed (deadOwed), and the first tick whose pull reaches origin
// runs it before its pick (dispatch), since the next rule to find a dead run
// would be the time rule, hours on.
func (s *server) failDeadRuns(ctx context.Context) {
	pulled, err := s.svc.PullWithWarning(ctx)
	if err == nil {
		err = pulled.RequireFetch()
	}
	if err != nil {
		s.deadOwed = true
		s.log.Error("the records could not be brought up to date; no dead run is failed now, and the dead runs are failed at the first tick whose pull succeeds", "error", err.Error())
		return
	}
	s.failDeadPulled(ctx)
}

// failDeadPulled is rule 2's dead runs over records just pulled: each task
// of this project mid-state whose latest run (latestRun) is this machine's,
// with no child going for its ticket and its run not going here, is a dead
// run: what is left of its session is stopped, and it is failed from this
// machine's copy of its record and judged (failGone). Records that cannot be
// read leave rule 2 owed. A stop asked lets the run in hand finish, its
// writes and all, and leaves the rest to the next start.
func (s *server) failDeadPulled(ctx context.Context) {
	tickets, err := s.midState()
	if err != nil {
		s.deadOwed = true
		s.log.Error("the records could not be read; no dead run is failed now", "error", err.Error())
		return
	}
	s.deadOwed = false
	for _, t := range tickets {
		if ctx.Err() != nil {
			s.log.Info("stop asked; the dead runs not yet looked at are left to the next start")
			return
		}
		rec := s.latestRun(t)
		if rec == nil || rec.Machine != s.svc.Machine || s.children.Running(t.ID) || s.going(rec.Builder, rec.RunID).State != locks.Free {
			continue
		}
		// Its record's Builder, not the ticket's: the ticket may have been
		// addressed to another Builder of the repository while the run went, and
		// the run is still the one it was.
		s.failGone(t.ID, rec.Builder, rec.RunID)
	}
}

// failGone fails a dead run of this machine's (rule 2): what is left of its
// session is stopped, then its ticket moved to failed with the run's record
// completed from this machine's copy, and judged (failDead). A copy that
// cannot be read, or is another ticket's run's, is said, and the ticket left
// for the Chief.
func (s *server) failGone(id, builder, runID string) {
	s.stopSession(runID)
	rec, err := run.Kept(s.o.Paths, runID)
	if err == nil && (rec.Ticket != id || rec.Builder != builder) {
		err = fmt.Errorf("it is the record of a run of ticket %s by %s", rec.Ticket, rec.Builder)
	}
	if err != nil {
		s.sayDead(id, "a dead run's ticket is left for the Chief: this machine's record of the run could not be read, or is another run's", "builder", builder, "run", runID, "error", err.Error())
		return
	}
	s.failDead(rec, reasonGone)
}

// endGone settles the end of a child by the records, and reports whether it
// did; an end it leaves is judged by the child's record (ended). A ticket the
// records have where a going run leaves it, its latest run the child's, is a
// dead run (rule 2) whatever the child printed, since a run whose records
// write failed after it kept its own copy (attempt.fail) prints its result
// all the same: what is left of its session is stopped, and it is failed
// from its copy, which keeps the failure the run left there (failDead); a
// copy the run left blocked is the run's own end, and the ticket is moved to
// blocked from it, nothing judged. A copy that stands where a going run
// leaves its ticket, of a ticket that has moved on or been taken up by
// another run since, is said as that, and nothing is written or judged. A
// daemon that is stopping leaves a dead run to the next start's reconcile,
// since its wait after a kill is short.
func (s *server) endGone(c *child, runID string, rec *ticket.RunRecord) bool {
	attrs := []any{"ticket", c.Ticket, "builder", c.Builder, "run", runID, "status", rec.Status, "exit", c.exitCode()}
	unended := slices.Contains(goingStatuses, rec.Status)
	t, err := s.svc.Store.ReadTicket(c.Ticket)
	switch {
	case err != nil:
		if unended {
			s.log.Warn("run ended without recording its end, and its ticket could not be read; nothing is written", append(attrs, "error", err.Error())...)
		}
		return unended
	case !slices.Contains(goingStatuses, t.Status):
		if unended {
			s.log.Warn("run ended without recording its end, and its ticket has moved on since; nothing is written", append(attrs, "ticket_status", t.Status)...)
		}
		return unended
	}
	if latest := s.latestRun(t); latest == nil || latest.RunID != runID {
		if unended {
			s.log.Warn("run ended without recording its end, and its ticket was taken up by another run since; nothing is written", append(attrs, "ticket_status", t.Status)...)
		}
		return unended
	}
	if s.stopping.Load() {
		s.log.Warn("run ended without recording its end while the daemon stops; its ticket is left where the run left it, for the next start to fail as a dead run", append(attrs, "ticket_status", t.Status)...)
		return true
	}
	if rec.Status == ticket.StatusBlocked {
		s.log.Warn("run ended blocked and could not record it; its ticket is moved to blocked from this machine's copy", append(attrs, "ticket_status", t.Status)...)
	} else {
		s.log.Warn("run ended without recording its end; it is a dead run", append(attrs, "ticket_status", t.Status)...)
	}
	s.stopSession(runID)
	s.failDead(rec, reasonGone)
	return true
}

// failOverdue is rule 3, at each tick after the pull while the daemon holds
// the lease: a task mid-state whose latest run is more than deadPast past its
// bound, by the records alone (RunRecord.LatestEnd), is dead on any
// machine, and is failed with no process looked for (failDead): a run of
// this machine's from this machine's copy of its record, as the judgement
// reads one, and another machine's from the records' copy. One within that
// time is left, to its machine's daemon when it is another's. A ticket with
// a child here is held by the backstop, and a run that holds its run lock
// here is going.
func (s *server) failOverdue() {
	tickets, err := s.midState()
	if err != nil {
		return
	}
	now, mid := s.now(), map[string]bool{}
	for _, t := range tickets {
		mid[t.ID] = true
		if s.children.Running(t.ID) {
			continue
		}
		rec := s.latestRun(t)
		switch {
		case rec == nil:
			s.sayDead(t.ID, "a ticket mid-state has no run record that stands where it does; it is left alone", "status", t.Status)
			continue
		case rec.StartedAt.IsZero():
			s.sayDead(t.ID, "a ticket mid-state has a run record with no started_at; it is left alone", "run", rec.RunID)
			continue
		}
		bound := boundOf(rec)
		if now.Before(rec.LatestEnd().Add(deadPast)) {
			continue
		}
		reason := fmt.Sprintf("the run had not ended %s after its time limit of %s (limits.run_timeout) from its start at %s%s, and a run ends itself at its bound, so its process is gone; no process was looked for", deadPast, bound, rec.StartedAt.Format(time.RFC3339), waitsSaid(rec))
		if rec.Machine == s.svc.Machine {
			switch look := s.going(rec.Builder, rec.RunID); look.State {
			case locks.Free:
			case locks.Held:
				s.sayDead(t.ID, "a run past its bound still holds its run lock here; it is left alone", "run", rec.RunID, "bound", bound.String())
				continue
			case locks.NotKnown:
				s.sayDead(t.ID, "the run lock of a run past its bound could not be looked at; the run is left alone until it can be", "run", rec.RunID, "bound", bound.String(), "error", look.Err.Error())
				continue
			}
			kept, err := run.Kept(s.o.Paths, rec.RunID)
			if err == nil && (kept.Ticket != t.ID || kept.Builder != rec.Builder) {
				err = fmt.Errorf("it is the record of a run of ticket %s by %s", kept.Ticket, kept.Builder)
			}
			if err != nil {
				s.sayDead(t.ID, "a run of this machine's past its bound is not failed: this machine's record of the run could not be read, or is another run's, and the ticket is left for the Chief", "run", rec.RunID, "error", err.Error())
				continue
			}
			// A wait whose write the records did not take is in the copy alone.
			if now.Before(kept.LatestEnd().Add(deadPast)) {
				continue
			}
			rec = kept
		}
		s.failDead(rec, reason)
	}
	s.deadMu.Lock()
	var shadows []string
	for id := range s.deadSaid {
		switch {
		case isShadowKey(id):
			shadows = append(shadows, id)
		case !mid[id]:
			delete(s.deadSaid, id)
		}
	}
	s.deadMu.Unlock()
	// A shadow's key is let go once no record of its ticket's shadows stands
	// in_progress, whoever settled it: this daemon (settleShadow), another
	// machine's, or a person, its mark cleared first or not.
	for _, key := range shadows {
		going := slices.ContainsFunc(s.svc.Store.ShadowsOf(strings.TrimSuffix(key, shadowKey)), func(r *ticket.RunRecord) bool {
			return r.Status == ticket.StatusInProgress
		})
		if !going {
			s.deadMu.Lock()
			delete(s.deadSaid, key)
			s.deadMu.Unlock()
		}
	}
}

// failDead moves a dead run's ticket to failed with its record rec completed
// (run.FailDead: stage run, reason, ended_at now, written as saasy with the
// run's ID; a copy the run left as failed keeps its own failure, and one it
// left blocked moves the ticket to blocked) and judges the failure as a
// child's end is (judgeEnd), unless a person started the run: a run started
// by hand is never tried again. What cannot be written, a run that opened
// its pull request among it, is said, and the ticket is left for the Chief.
func (s *server) failDead(rec *ticket.RunRecord, reason string) {
	attrs := []any{"builder", rec.Builder, "run", rec.RunID, "machine", rec.Machine}
	_, failed, err := writeDeadFailure(context.Background(), s.svc, rec, reason, s.now())
	if err != nil {
		s.sayDead(rec.Ticket, "a dead run's failure is not recorded, and its ticket is left for the Chief", append(attrs, "error", err.Error())...)
		return
	}
	attrs = append([]any{"ticket", rec.Ticket}, attrs...)
	if failed.Failure == nil {
		s.log.Warn("a run's own blocked end is recorded from this machine's copy; nothing is judged", append(attrs, "status", failed.Status)...)
	} else {
		s.log.Warn("a dead run's ticket is failed", append(attrs, "stage", failed.Failure.Stage, "reason", failed.Failure.Reason)...)
	}
	if !rec.Unattended {
		s.log.Info("the dead run was started by hand and is not tried again; the ticket waits for the Chief", attrs...)
		return
	}
	s.judgeEnd(rec.Ticket, rec.Builder, rec.RunID, failed)
}

// writeDeadFailure is failDead's write of a dead run's failure
// (run.FailDead); a test stands in for it with a write that fails.
var writeDeadFailure = run.FailDead

// sayDead says msg of a ticket's real run once, until what is said of it
// changes: rule 3 looks at every ticket mid-state at each tick.
func (s *server) sayDead(id, msg string, attrs ...any) { s.sayDeadAs(id, id, msg, attrs...) }

// sayDeadAs is sayDead by key (child.key), a shadow's apart from its real
// run's.
func (s *server) sayDeadAs(key, id, msg string, attrs ...any) {
	attrs = append([]any{"ticket", id}, attrs...)
	said := fmt.Sprint(append([]any{msg}, attrs...)...)
	s.deadMu.Lock()
	again := s.deadSaid[key] == said
	if s.deadSaid == nil {
		s.deadSaid = map[string]string{}
	}
	s.deadSaid[key] = said
	s.deadMu.Unlock()
	if !again {
		s.log.Warn(msg, attrs...)
	}
}

// midState lists the project's tasks where a going run leaves them
// (goingStatuses), as the index has them; a ticket in conflict is no run's.
func (s *server) midState() ([]*ticket.Ticket, error) {
	entries, err := s.svc.Index.List(ticket.Filter{Project: s.o.Project, Type: ticket.TypeTask})
	if err != nil {
		return nil, err
	}
	var mid []*ticket.Ticket
	for _, e := range entries {
		if !e.Conflict && slices.Contains(goingStatuses, e.Ticket.Status) {
			mid = append(mid, e.Ticket)
		}
	}
	return mid, nil
}

// latestRun is the ticket's latest run by the records: of its runs' records
// that stand where the ticket stands and have not ended, the one started
// last; nil when none. A run's record is written with each move of its
// ticket, in the same commit, so the run that moved the ticket where it
// stands is among them; another is a run that died there before the ticket
// was returned by hand, which started earlier by any two clocks that agree
// to within the minutes between.
func (s *server) latestRun(t *ticket.Ticket) *ticket.RunRecord {
	var latest *ticket.RunRecord
	for _, r := range s.svc.Store.RunsOf(t.ID) {
		if r.Status != t.Status || r.EndedAt != nil || r.Project != s.o.Project {
			continue
		}
		if latest == nil || r.StartedAt.After(latest.StartedAt) || (r.StartedAt.Equal(latest.StartedAt) && r.RunID > latest.RunID) {
			latest = r
		}
	}
	return latest
}

// boundOf is the run's time limit, for what is said of it. Whether it has
// passed is RunRecord.LatestEnd's to say, which leaves the run's waits for a CI
// lane out.
func boundOf(rec *ticket.RunRecord) time.Duration { return rec.LimitsHeld().RunTimeout.Std() }

// waitsSaid follows a run's time limit in what is said of a run past it.
func waitsSaid(rec *ticket.RunRecord) string {
	if len(rec.CIWaits) == 0 {
		return ""
	}
	return ", its waits for a CI lane left out"
}

// going looks whether the Builder's run runID is going here, held where a
// child of the daemon's is that run, else as its lock is now (run.RunGoes). A
// run is dead only where the lock is free: a run that holds a lock here,
// confirmed or not, is none, and one whose lock is not known is not taken for
// one.
func (s *server) going(builder, runID string) locks.Look {
	for _, c := range s.children.all() {
		if c.RunID() == runID {
			return locks.Look{State: locks.Held}
		}
	}
	return run.RunGoes(s.o.Paths, s.o.Project, builder, runID)
}

// stopSession stops what is left of the run's session by the process group
// its run directory's session.pgid names, and removes the file: the group is
// stopped (stopGroup) when sessionWhy finds it the run's session, and is
// otherwise not signalled, the reason said.
func (s *server) stopSession(runID string) {
	file := filepath.Join(s.o.Paths.Run(runID), runner.GroupFile)
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	pgid, why := 0, ""
	var seen []procFacts
	switch {
	case err != nil:
		why = "the file could not be read: " + err.Error()
	default:
		if pgid, err = strconv.Atoi(strings.TrimSpace(string(raw))); err != nil {
			why = "the file holds no process group"
		} else {
			seen, why = s.sessionCheck(pgid, runID)
		}
	}
	attrs := []any{"run", runID, "pgid", pgid}
	switch why {
	case "":
		s.log.Warn("a session left by a run that is not going is stopped: the stop signal to its process group, and the kill after its grace", append(attrs, "grace", sessionGrace.String())...)
		s.stopGroup(pgid, seen)
	case groupEmpty:
		s.log.Info("the session's process group left by a run that is not going has no live member; nothing is signalled", attrs...)
	default:
		s.log.Warn("a process group left in a run's directory is not signalled, since it is not found to be the run's session", append(attrs, "why", why)...)
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Error("the session's process group file could not be removed", append(attrs, "error", err.Error())...)
	}
}

// sessionWhy says why process group pgid is not the session of run runID,
// or "" when it is (rule 2 of the reconcile): its live members, read from the
// kernel's process table by group, are every one this user's, and one of
// them carries --session-id and the run's ID in its command line: the
// leader, the sandbox runtime's process, while it lives; a member it left
// behind otherwise. A member whose command line cannot be read fails the
// check, unless it has left the group since it was listed. groupEmpty for a
// group with no live member.
func (s *server) sessionWhy(pgid int, runID string) string {
	_, why := s.sessionCheck(pgid, runID)
	return why
}

// sessionCheck is sessionWhy, and returns the live members the check found
// with it, which the kill after the grace looks for (stopGroup).
func (s *server) sessionCheck(pgid int, runID string) (live []procFacts, why string) {
	if pgid <= 1 {
		return nil, fmt.Sprintf("%d is no process group a session has", pgid)
	}
	procs := s.procTable()
	live, err := s.liveMembers(pgid)
	if err != nil {
		return nil, err.Error()
	}
	if len(live) == 0 {
		return nil, groupEmpty
	}
	for _, m := range live {
		if m.RUID != os.Getuid() || m.EUID != os.Getuid() {
			return live, fmt.Sprintf("process %d of the group is not this user's", m.PID)
		}
	}
	names := false
	for _, m := range live {
		argv, err := procs.args(m.PID)
		if err != nil {
			if f, ferr := procs.facts(m.PID); errors.Is(ferr, errNoProcess) || (ferr == nil && (f.Zombie || f.PGID != pgid)) {
				continue
			}
			return live, fmt.Sprintf("the command line of process %d of the group cannot be read: %v", m.PID, err)
		}
		carries := namesRun(argv, runID)
		if m.PID == pgid && !carries {
			return live, fmt.Sprintf("the group's leader, process %d, does not carry --session-id %s in its command line", pgid, runID)
		}
		names = names || carries
	}
	if !names {
		return live, fmt.Sprintf("no member of the group carries --session-id %s in its command line", runID)
	}
	return live, ""
}

// liveMembers are the members of process group pgid that have not ended.
func (s *server) liveMembers(pgid int) ([]procFacts, error) {
	members, err := s.procTable().group(pgid)
	if err != nil {
		return nil, err
	}
	var live []procFacts
	for _, m := range members {
		if !m.Zombie {
			live = append(live, m)
		}
	}
	return live, nil
}

// namesRun reports whether a command line carries --session-id and the
// run's ID: as two arguments, as the sandbox runtime's process and the
// vendor CLI have them, or within one, as the shells between them have it in
// their -c argument.
func namesRun(argv []string, runID string) bool {
	const flag = "--session-id"
	for i, a := range argv {
		if (a == flag && i+1 < len(argv) && argv[i+1] == runID) || a == flag+"="+runID || strings.Contains(a, flag+" "+runID) {
			return true
		}
	}
	return false
}

// stopGroup sends the stop signal to a session's process group, gives it the
// session's stop grace, and kills what is left of it; seen are the live
// members its check found (sessionCheck). The group is looked at every
// groupPoll: one found with no live member is done, and its number is not
// signalled again, since another group may then take it. The kill goes to a
// group whose live members are this user's and that still holds one of seen,
// the same process alive in it: a group's number is not reused while a
// member lives (POSIX), so a group that holds none of them may have emptied
// between two looks and its number be another's, and it is not killed.
func (s *server) stopGroup(pgid int, seen []procFacts) {
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	deadline := time.Now().Add(sessionGrace)
	for {
		live, err := s.liveMembers(pgid)
		switch {
		case err != nil:
			s.log.Error("the session's process group could not be looked at after the stop signal; it is not killed", "pgid", pgid, "error", err.Error())
			return
		case len(live) == 0:
			return
		case time.Now().After(deadline):
			for _, m := range live {
				if m.RUID != os.Getuid() || m.EUID != os.Getuid() {
					s.log.Error("the session's process group holds another user's process after its grace; it is not killed", "pgid", pgid, "pid", m.PID)
					return
				}
			}
			if !s.stillIn(pgid, seen) {
				s.log.Error("the session's process group holds none of the processes its check found, after its grace; it is not killed, since its number may be another group's now", "pgid", pgid, "grace", sessionGrace.String())
				return
			}
			s.log.Warn("the session's process group is still there after its grace; it is killed", "pgid", pgid, "grace", sessionGrace.String())
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			return
		}
		time.Sleep(groupPoll)
	}
}

// stillIn reports whether one of seen is still alive in process group pgid:
// the same process, by its number and its start, not ended.
func (s *server) stillIn(pgid int, seen []procFacts) bool {
	for _, m := range seen {
		if f, err := s.procTable().facts(m.PID); err == nil && !f.Zombie && f.PGID == pgid && f.Started.Equal(m.Started) {
			return true
		}
	}
	return false
}
