package ticket

import (
	"context"
	"fmt"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// What a task keeps from its claim on: the repo Builder lane it holds and the
// gate-again it is owed, what ends each, and what the lane keeps it from.

// The two fields by their names in the record.
const (
	fieldLane = "holds_lane"
	fieldOwed = "gate_again_owed"
)

const (
	// CodeKeptOnRepository is of a task whose Builder was to change to one of
	// another repository while its lane or its open pull request keeps it.
	CodeKeptOnRepository cli.ErrorCode = "ticket-kept-on-its-repository"
	CodePullUnreadable   cli.ErrorCode = "ticket-pull-request-unreadable"
	// CodeHoldersDependencyNotDone is of a task that holds a repo Builder lane and
	// was to be given a dependency that is not done.
	CodeHoldersDependencyNotDone cli.ErrorCode = "dependency-of-lane-holder-not-done"
)

// ends reports whether a task at status keeps no such field.
func ends(field, status string) bool {
	switch field {
	case fieldLane:
		return status == StatusDone || status == StatusBacklog
	case fieldOwed:
		return status != StatusFailed
	}
	return false
}

// KeepsNoLane reports whether the task is closed or parked, where it lets go of
// its lane.
func (t *Ticket) KeepsNoLane() bool { return ends(fieldLane, t.Status) }

// endHolds clears what the ticket's status ends, and both of one that is no
// task any more. Every write of a ticket's file calls it (Normalize), so a move
// needs no clear of its own.
func (t *Ticket) endHolds() {
	if t.Type != TypeTask || t.KeepsNoLane() {
		t.HoldsLane = false
	}
	if t.Type != TypeTask || ends(fieldOwed, t.Status) {
		t.GateAgainOwed = ""
	}
}

func (t *Ticket) checkHolds() error {
	switch {
	case (t.HoldsLane || t.GateAgainOwed != "") && t.Type != TypeTask:
		return fmt.Errorf("ticket %s: %s and %s are said of a run's ticket, and only a task is run; a %s has neither", t.ID, fieldLane, fieldOwed, t.Type)
	case t.HoldsLane && t.KeepsNoLane():
		return fmt.Errorf("ticket %s: it is %s and holds a repo Builder lane (%s), which a task lets go of there", t.ID, t.Status, fieldLane)
	case t.GateAgainOwed != "" && ends(fieldOwed, t.Status):
		return fmt.Errorf("ticket %s: it is %s and is owed a gate-again (%s), which a failed task alone is", t.ID, t.Status, fieldOwed)
	}
	return nil
}

// LaneHolders are the tasks of builders, those of one repository, that hold a
// repo Builder lane by the records; and others the rest of them. A run of a
// closed or parked one that still goes on this machine keeps its lane until it
// ends, which the ticket's lock says and no record does.
func (s *Service) LaneHolders(builders []string) (holders, others []*Ticket, err error) {
	for _, name := range builders {
		entries, err := s.Index.List(Filter{Project: s.Project, To: name, Type: TypeTask, IncludeClosed: true})
		if err != nil {
			return nil, nil, fmt.Errorf("reading the tickets of builder %s: %w", name, err)
		}
		for _, e := range entries {
			if e.Ticket.HoldsLane {
				holders = append(holders, e.Ticket)
			} else {
				others = append(others, e.Ticket)
			}
		}
	}
	return holders, others, nil
}

// waitsForNone refuses to give t a dependency that is not done while t keeps a
// lane: the lane would then wait for that ticket too, and for good where that
// one waits for the lane. was is t as the records have it, where the refusal
// leaves it and its way on starts.
func (s *Service) waitsForNone(t, was *Ticket, dependsOn []string) error {
	if !t.HoldsLane || t.KeepsNoLane() {
		return nil
	}
	for _, id := range dependsOn {
		e, err := s.Index.Get(s.Project, id)
		if err != nil {
			return err
		}
		if e.Ticket.Status == StatusDone {
			continue
		}
		why := fmt.Errorf("ticket %s holds a repo Builder lane, and ticket %s, which it was to depend on, is %s and not done: the next ticket of its repository would wait for both", t.ID, id, e.Ticket.Status)
		parking, pull := was.Parking(s.threshold(was.To)), ""
		if parking == ParkAfterPull || parking == ParkAfterApproval {
			if pull, err = s.openPull(was); err != nil {
				return fmt.Errorf("%w; %w", why, err)
			}
		}
		return cli.WithHint(CodeHoldersDependencyNotDone, why, "; ", was.beforeDependency(parking, pull))
	}
	return nil
}

// beforeDependency is the way on of a task that waitsForNone refuses, by what
// comes before its parking and by its open pull request, "" for none.
func (t *Ticket) beforeDependency(parking ParkingWait, pull string) string {
	const (
		again  = ", then add the dependency again, which says what comes next"
		settle = "settle the ticket's pull request first: merged, it ends the ticket, which then needs no dependency; closed, it leaves the ticket failed once the daemon has recorded that" + again
	)
	closing := fmt.Sprintf("close it (`saasy ticket close %s`)", t.ID)
	switch parking {
	case ParkNow:
		return fmt.Sprintf("park the ticket first (`saasy ticket update %s --status backlog`), add the dependency, then schedule it (`saasy ticket schedule %s`); or ", t.ID, t.ID) + closing
	case ParkAfterRun:
		return "wait for the ticket's run to end" + again + "; or " + closing
	case ParkAfterPull:
		if pull == "" {
			return t.failedByHand() + again + "; or " + closing
		}
		return settle + "; or " + closing
	case ParkAfterApproval:
		approved := "; or " + t.approvedFirst("the dependency")
		if pull == "" {
			return closing + " and file the work anew with the dependency" + approved
		}
		return settle + approved + "; or " + closing
	case ParkedOrClosed:
	}
	return "add the dependency again"
}

func (t *Ticket) failedByHand() string {
	return fmt.Sprintf("it has no pull request open, so move it to failed (`saasy ticket update %s --status failed`)", t.ID)
}

// approvedFirst names the approval that the task waits for with what it does: a
// round may start before the person's next command, and what they asked for is
// then refused until the round's pull request is settled.
func (t *Ticket) approvedFirst(asked string) string {
	return fmt.Sprintf("approve its round (`saasy ticket approve %s`), which starts the round, and %s then waits until the round's pull request is settled", t.ID, asked)
}

// RepositoryOf gives the repository of a Builder by its key (vcs.RepoKey), ""
// for one that the charter does not register.
type RepositoryOf func(ctx context.Context, builder string) (string, error)

// keepsRepository says why task t, whose Builder is still from, is not
// addressed to a Builder of another repository, "" where it may be: its lane
// and its pull request are its repository's, and both stay behind. A move
// inside the repository is none of its business, and neither is one from a
// Builder that the charter no longer registers, whose repository nothing
// names: a renamed Builder's tickets go to its new name. pull is the task's
// open pull request where it is kept, "" where only its lane keeps it.
func (s *Service) keepsRepository(ctx context.Context, t *Ticket, from, to string, repository RepositoryOf) (why, pull string, err error) {
	if t.Type != TypeTask || from == to || repository == nil {
		return "", "", nil
	}
	if pull, err = s.openPull(t); err != nil {
		return "", "", err
	}
	if !t.HoldsLane && pull == "" {
		return "", "", nil
	}
	was, err := repository(ctx, from)
	if err != nil || was == "" {
		return "", "", err
	}
	now, err := repository(ctx, to)
	if err != nil || now == was {
		return "", "", err
	}
	if pull != "" {
		return fmt.Sprintf("its pull request %s is open on %s, the repository of builder %s, and builder %s is not on it", vcs.Printable(pull, 200), vcs.Printable(was, 200), vcs.Printable(from, 80), vcs.Printable(to, 80)), pull, nil
	}
	return fmt.Sprintf("it holds a repo Builder lane of %s, the repository of builder %s, and builder %s is not on it", vcs.Printable(was, 200), vcs.Printable(from, 80), vcs.Printable(to, 80)), "", nil
}

// leavesRepository refuses a person's change of t's Builder, made already, to
// one of another repository, where the task is kept (keepsRepository). was is t
// as the records have it, where the refusal leaves it and its way on starts.
func (s *Service) leavesRepository(ctx context.Context, t, was *Ticket) error {
	why, pull, err := s.keepsRepository(ctx, t, was.To, t.To, s.Repository)
	if err != nil || why == "" {
		return err
	}
	return cli.WithHint(CodeKeptOnRepository, fmt.Errorf("ticket %s is not readdressed to builder %s: %s", t.ID, t.To, why), "; ", was.letsGo(was.Parking(s.threshold(was.To)), pull, byCommand))
}

// afterStep is what follows a step of letsGo: again where something may keep
// the task still, and last where nothing does.
type afterStep struct{ again, last string }

var (
	byCommand = afterStep{", then readdress it again, which says what comes next", ", then readdress it"}
	// byTake is of a clone's branch, where the task is readdressed already.
	byTake = afterStep{", and the daemon then judges the branch again by itself and says what comes next", ", and the daemon then judges the branch again by itself"}
)

// letsGo is the way on of a task that keepsRepository keeps, by what comes
// before its parking and by its open pull request, "" for none. A close of the
// pull request counts once the daemon has recorded it, and the daemon asks
// about none of a parked or closed ticket, about one of a ready, a failed, or a
// blocked ticket that waits for no approval only while the ticket holds a lane,
// and never moves a ticket that a person made ready: so the close comes before
// the parking, and a ticket not asked about is put back in review for it.
func (t *Ticket) letsGo(parking ParkingWait, pull string, then afterStep) string {
	next := then.last
	if t.HoldsLane {
		next = then.again
	}
	closing := fmt.Sprintf("close it (`saasy ticket close %s`)", t.ID)
	park := fmt.Sprintf("park it (`saasy ticket update %s --status backlog`) or ", t.ID) + closing
	recorded := "close its pull request and let the daemon record that, which leaves the ticket failed" + next
	asked := t.HoldsLane && !t.ReadiedByHand()
	switch parking {
	case ParkNow:
		switch {
		case pull == "":
			return park + then.last
		case asked:
			return "close its pull request, let the daemon record that, then " + park + then.last
		case t.Status == StatusBlocked:
			return t.filedAnew()
		}
		return fmt.Sprintf("close its pull request, then put the ticket in review (`saasy ticket update %s --status in_review`), so that the daemon records the close and leaves the ticket failed", t.ID) + next
	case ParkAfterRun:
		return "wait for its run to end" + then.again
	case ParkAfterPull:
		if pull == "" {
			return t.failedByHand() + then.again
		}
		return recorded
	case ParkAfterApproval:
		approved := "; or " + t.approvedFirst("the change of builder")
		if pull == "" {
			return closing + " and file the work anew for that builder" + approved
		}
		return recorded + approved
	case ParkedOrClosed:
	}
	return t.filedAnew()
}

// filedAnew is the way on of a task whose open pull request keeps it, and whose
// close nothing would record.
func (t *Ticket) filedAnew() string {
	anew := "file the work anew for that builder, since nothing records a close of this ticket's pull request while it is " + t.Status
	if t.Status == StatusDone {
		return anew
	}
	return anew + fmt.Sprintf(", and close this ticket (`saasy ticket close %s`)", t.ID)
}

// openPull is the URL of the pull request that task t's latest run names and
// no record says has merged or was closed, "" for none.
func (s *Service) openPull(t *Ticket) (string, error) {
	run := t.LatestRun()
	if run == "" {
		return "", nil
	}
	rec, err := s.Store.ReadRun(run)
	if err != nil {
		return "", cli.WithHint(CodePullUnreadable, fmt.Errorf("whether ticket %s has a pull request open is not known, since its latest run's record could not be read: %w", t.ID, err), "; ", "mend what keeps saasy from reading that record, then try again")
	}
	if rec.Ticket != t.ID || rec.PullSettled() {
		return "", nil
	}
	return rec.PRURL, nil
}
