package run

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The repo Builder lanes: how many tickets of one repository may be unmerged at
// once, who holds one, and whether one is free for a ticket that holds none.

const (
	CodeRepoLanesFull   cli.ErrorCode = "repo-builder-lanes-full"
	CodeRepoLanesUnread cli.ErrorCode = "repo-builder-lanes-unreadable"
)

// Why a ticket counts as holding a repo Builder lane.
const (
	HeldByRecords HolderWhy = "the records"
	// HeldByNewRun is of a run going here that has not claimed yet, which no
	// record shows.
	HeldByNewRun HolderWhy = "a run not claimed yet"
	// HeldByLeftRun is of a ticket closed or parked while its run goes here.
	HeldByLeftRun HolderWhy = "a run still going"
	// HeldByLock is of a closed or parked ticket whose lock cannot be looked at,
	// so that whether its run still goes here is not known.
	HeldByLock HolderWhy = "a lock not known"
)

type HolderWhy string

// LaneHolder is a ticket that counts as holding a lane of its repository, by
// values that compare, so that a reader tells when a holder or its reason
// changed.
type LaneHolder struct {
	Ticket, Builder string
	// Status is "" for a run going here whose ticket the records have under no
	// Builder of the repository any more.
	Status string
	Why    HolderWhy
	// Lock is what the ticket's lock says, where Why goes by it: who holds it, or
	// why it could not be looked at.
	Lock string
}

func (h LaneHolder) String() string {
	of := "ticket " + h.Ticket + " of builder " + h.Builder
	switch h.Why {
	case HeldByRecords:
		return of + ", which is " + h.Status
	case HeldByNewRun:
		return of + ", whose run goes on this machine"
	case HeldByLeftRun:
		return fmt.Sprintf("%s, which is %s while its run still goes on this machine (%s)", of, h.Status, h.Lock)
	case HeldByLock:
		return fmt.Sprintf("%s, which is %s, and whether its run still goes on this machine could not be told (%s)", of, h.Status, h.Lock)
	}
	return of
}

// freed is what frees the lane that h holds.
func (h LaneHolder) freed() string {
	switch h.Why {
	case HeldByLeftRun:
		return "wait for the run of ticket " + h.Ticket + " to end"
	case HeldByLock:
		return "mend what keeps saasy from reading the lock of ticket " + h.Ticket
	case HeldByRecords, HeldByNewRun:
	}
	return fmt.Sprintf("merge the pull request of ticket %s; or, with none open, any open one closed first, park the ticket (`saasy ticket update %s --status backlog`) or close it (`saasy ticket close %s`)", h.Ticket, h.Ticket, h.Ticket)
}

// Lanes are the repo Builder lanes of one repository as they were read at once.
type Lanes struct {
	Repository string
	Builders   []string
	Number     int
	// Holders are in the order of their tickets' IDs.
	Holders []LaneHolder
}

// LanesFullError is a run refused before its claim because each repo Builder
// lane of its ticket's repository is held by another ticket. It frees with
// that ticket's merge, close, or parking, so the command exits BusyExit and the
// daemon holds nothing for it.
type LanesFullError struct{ Err *cli.CodedError }

func (e *LanesFullError) Error() string { return e.Err.Error() }
func (e *LanesFullError) Unwrap() error { return e.Err }

// Going is a run that a daemon has going, which no record shows before its
// claim.
type Going struct{ Ticket, Builder string }

// LanesOf reads the lanes of builder's repository and who holds one: by the
// records, as they were last brought here, whichever of the repository's
// Builders a ticket is for and on any machine; by a ticket closed or parked
// while its run goes on this machine, until that run lets go of the ticket's
// lock; and by each of going, though it has not claimed yet.
func LanesOf(p config.Paths, svc *ticket.Service, ch *charter.Charter, builder string, going ...Going) (*Lanes, error) {
	l := &Lanes{Repository: ch.Builders.Repository(builder), Builders: ch.Builders.OnRepository(builder), Number: ch.Builders[builder].RepoLanes()}
	holders, others, err := svc.LaneHolders(l.Builders)
	if err != nil {
		return nil, cli.WithHint(CodeRepoLanesUnread, fmt.Errorf("which tickets hold a repo Builder lane of builder %s's repository could not be read: %w. Nothing was claimed", builder, err), "; ", mendTheRead)
	}
	here := map[string]string{}
	for _, r := range going {
		if slices.Contains(l.Builders, r.Builder) {
			here[r.Ticket] = r.Builder
		}
	}
	for _, t := range holders {
		l.Holders = append(l.Holders, LaneHolder{Ticket: t.ID, Builder: t.To, Status: t.Status, Why: HeldByRecords})
		delete(here, t.ID)
	}
	for _, t := range others {
		h := LaneHolder{Ticket: t.ID, Builder: t.To, Status: t.Status}
		_, goes := here[t.ID]
		delete(here, t.ID)
		switch {
		case goes && !t.KeepsNoLane():
			h.Why = HeldByNewRun
		case goes:
			h.Why, h.Lock = HeldByLeftRun, "a run this daemon started"
		case t.KeepsNoLane():
			switch look := lookAgain(p.TicketLock(svc.Project, t.ID)); look.State {
			case LookFree:
			case LookHeld:
				h.Why, h.Lock = HeldByLeftRun, look.holder()
			case LookNotKnown:
				h.Why, h.Lock = HeldByLock, look.Err.Error()
			}
		}
		if h.Why != "" {
			l.Holders = append(l.Holders, h)
		}
	}
	for id, name := range here {
		l.Holders = append(l.Holders, LaneHolder{Ticket: id, Builder: name, Why: HeldByNewRun})
	}
	l.inOrder()
	return l, nil
}

func (l *Lanes) inOrder() {
	slices.SortFunc(l.Holders, func(a, b LaneHolder) int { return cmp.Compare(a.Ticket, b.Ticket) })
}

// Started counts a run of t started since the lanes were read.
func (l *Lanes) Started(t *ticket.Ticket) {
	if !slices.ContainsFunc(l.Holders, func(h LaneHolder) bool { return h.Ticket == t.ID }) {
		l.Holders = append(l.Holders, LaneHolder{Ticket: t.ID, Builder: t.To, Status: t.Status, Why: HeldByNewRun})
		l.inOrder()
	}
}

// For refuses, with a LanesFullError, a run of ticket t, one of the
// repository's that holds no lane, while others hold as many as there are.
func (l *Lanes) For(t *ticket.Ticket) error {
	var held, freed []string
	for _, h := range l.Holders {
		if h.Ticket != t.ID {
			held, freed = append(held, h.String()), append(freed, h.freed())
		}
	}
	if len(held) < l.Number {
		return nil
	}
	return &LanesFullError{cli.WithHint(CodeRepoLanesFull, fmt.Errorf("no repo Builder lane is free on %s, which has %d: %s. A ticket holds its lane from its claim until it is merged, closed, or parked. Nothing was claimed", l.Repository, l.Number, strings.Join(held, "; ")),
		"; ", "to free one, "+strings.Join(freed, "; or ")+". Then start ticket "+t.ID+" again")}
}

// LaneFor refuses a run of ticket t that holds no repo Builder lane while none
// is free on its repository (LanesOf, Lanes.For). A ticket that holds one
// passes, however many are held. A run asks it before its setup, before its
// claim, and in the claim itself (ticket.Service.Lane), each time read afresh;
// a shadow asks for none.
func LaneFor(p config.Paths, svc *ticket.Service, ch *charter.Charter, t *ticket.Ticket) error {
	if t.HoldsLane {
		return nil
	}
	l, err := LanesOf(p, svc, ch, t.To)
	if err != nil {
		return err
	}
	return l.For(t)
}

// lookAgain is LookAtLock, tried again as a run tries a lock it finds held,
// since another process's look holds a free lock for an instant.
func lookAgain(path string) LockLook {
	again := lockTried()
	for {
		look := LookAtLock(path)
		if look.State != LookHeld || !again(look.Line) {
			return look
		}
	}
}

func (d *Driver) laneFor(svc *ticket.Service, t *ticket.Ticket) error {
	return LaneFor(d.Paths, svc, d.Charter, t)
}
