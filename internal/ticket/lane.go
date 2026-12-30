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
	// CodeHolderWaitsForNone is of a task that holds a repo Builder lane and was
	// to be given a dependency that is not done.
	CodeHolderWaitsForNone cli.ErrorCode = "ticket-holding-a-lane-waits-for-none"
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
// one waits for the lane.
func (s *Service) waitsForNone(t *Ticket, dependsOn []string) error {
	if !t.HoldsLane || t.KeepsNoLane() {
		return nil
	}
	for _, id := range dependsOn {
		e, err := s.Index.Get(s.Project, id)
		if err != nil {
			return err
		}
		if e.Ticket.Status != StatusDone {
			return cli.WithHint(CodeHolderWaitsForNone, fmt.Errorf("ticket %s holds a repo Builder lane, and ticket %s, which it was to depend on, is %s and not done: the next ticket of its repository would wait for both", t.ID, id, e.Ticket.Status), "; ",
				fmt.Sprintf("park the ticket first (`saasy ticket update %s --status backlog`), add the dependency, then schedule it (`saasy ticket schedule %s`); or close it (`saasy ticket close %s`)", t.ID, t.ID, t.ID))
		}
	}
	return nil
}

// RepositoryOf gives the repository of a Builder by its key (vcs.RepoKey), ""
// for one that the charter does not register.
type RepositoryOf func(ctx context.Context, builder string) (string, error)

// keepsRepository says why task t, whose Builder is still from, is not
// addressed to a Builder of another repository, "" where it may be: its lane
// and its pull request are its repository's, and both stay behind. A move
// inside the repository is none of its business, and neither is one from a
// Builder that the charter no longer registers, whose repository nothing
// names: a renamed Builder's tickets go to its new name.
func (s *Service) keepsRepository(ctx context.Context, t *Ticket, from, to string, repository RepositoryOf) (string, error) {
	if t.Type != TypeTask || from == to || repository == nil {
		return "", nil
	}
	pull, err := s.openPull(t)
	if err != nil {
		return "", err
	}
	if !t.HoldsLane && pull == "" {
		return "", nil
	}
	was, err := repository(ctx, from)
	if err != nil || was == "" {
		return "", err
	}
	now, err := repository(ctx, to)
	if err != nil || now == was {
		return "", err
	}
	if pull != "" {
		return fmt.Sprintf("its pull request %s is open on %s, the repository of builder %s, and builder %s is not on it", vcs.Printable(pull, 200), vcs.Printable(was, 200), vcs.Printable(from, 80), vcs.Printable(to, 80)), nil
	}
	return fmt.Sprintf("it holds a repo Builder lane of %s, the repository of builder %s, and builder %s is not on it", vcs.Printable(was, 200), vcs.Printable(from, 80), vcs.Printable(to, 80)), nil
}

// leavesRepository refuses a person's change of t's Builder from from, made
// already, to one of another repository, where the task is kept
// (keepsRepository).
func (s *Service) leavesRepository(ctx context.Context, t *Ticket, from string) error {
	why, err := s.keepsRepository(ctx, t, from, t.To, s.Repository)
	if err != nil || why == "" {
		return err
	}
	return cli.WithHint(CodeKeptOnRepository, fmt.Errorf("ticket %s is not readdressed to builder %s: %s", t.ID, t.To, why), "; ", letsGo(t.ID)+", then readdress it")
}

// letsGo is the way on of a task that keepsRepository keeps. The daemon asks
// about no parked ticket's pull request, so a close made after the parking
// would stay unseen.
func letsGo(id string) string {
	return fmt.Sprintf("park it first (`saasy ticket update %s --status backlog`) or close it (`saasy ticket close %s`); where one is open, close its pull request before you park it, and let the daemon record that", id, id)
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
