package lanes

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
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

// Holder is a ticket that counts as holding a lane of its repository, by
// values that compare, so that a reader tells when a holder or its reason
// changed.
type Holder struct {
	Ticket, Builder string
	// Status is "" for a run going here whose ticket the records have under no
	// Builder of the repository any more.
	Status string
	Why    HolderWhy
	// Lock is what the ticket's lock says, where Why goes by it: who holds it, or
	// why it could not be looked at.
	Lock string
	// Parking is what comes before a person's parking of the ticket, where the
	// records say that it holds the lane.
	Parking ticket.ParkingWait
}

func (h Holder) String() string {
	of := "ticket " + h.Ticket + " of builder " + h.Builder
	switch h.Why {
	case HeldByRecords:
		return of + ", which is " + h.Status
	case HeldByNewRun:
		return of + ", whose run goes on this machine"
	case HeldByLeftRun:
		return fmt.Sprintf("%s, which is %s while %s", of, h.Status, h.beyondRecords())
	case HeldByLock:
		return fmt.Sprintf("%s, which is %s, and %s", of, h.Status, h.beyondRecords())
	}
	return of
}

// beyondRecords is why h counts where its ticket's own record does not say it,
// "" where it does.
func (h Holder) beyondRecords() string {
	switch h.Why {
	case HeldByRecords:
	case HeldByNewRun:
		return "its run goes on this machine and has not claimed it yet"
	case HeldByLeftRun:
		return "its run still goes on this machine (" + h.Lock + ")"
	case HeldByLock:
		return "whether its run still goes on this machine could not be told (" + h.Lock + ")"
	}
	return ""
}

// freed is what frees the lane that h holds, naming no way that its ticket's
// status refuses.
func (h Holder) freed() string {
	ends := "wait for the run of ticket " + h.Ticket + " to end"
	merge, closing := "merge the pull request of ticket "+h.Ticket, "(`saasy ticket close "+h.Ticket+"`)"
	switch h.Why {
	case HeldByNewRun:
		// It may be refused, which frees the lane, and there is no pull request yet.
		return "wait until the run of ticket " + h.Ticket + " has claimed it or ended"
	case HeldByLeftRun:
		return ends
	case HeldByLock:
		return "mend what keeps saasy from reading the lock of ticket " + h.Ticket
	case HeldByRecords:
	}
	switch h.Parking {
	case ticket.ParkNow:
		return fmt.Sprintf("%s; or, with none open, any open one closed first, park the ticket (`saasy ticket update %s --status backlog`) or close it %s", merge, h.Ticket, closing)
	case ticket.ParkAfterRun:
		return ends + ", then " + merge + "; or close the ticket " + closing + ", whose run keeps the lane until it ends"
	case ticket.ParkAfterApproval:
		return fmt.Sprintf("%s; or approve its round (`saasy ticket approve %s`), which starts the round, and merge what it leads to; or, with none open, any open one closed first, close the ticket %s", merge, h.Ticket, closing)
	case ticket.ParkAfterPull, ticket.ParkedOrClosed:
	}
	return merge + "; or, with none open, any open one closed first, close the ticket " + closing
}

// Repo is the repo Builder lanes of one repository as they were read at once.
type Repo struct {
	Repository string
	Builders   []string
	Number     int
	// Holders are in the order of their tickets' IDs.
	Holders []Holder
}

// FullError is a run refused before its claim because each repo Builder
// lane of its ticket's repository is held by another ticket. It frees with
// that ticket's merge, close, or parking, so the command exits run.BusyExit and
// the daemon holds nothing for it.
type FullError struct{ Err *cli.CodedError }

func (e *FullError) Error() string { return e.Err.Error() }
func (e *FullError) Unwrap() error { return e.Err }

// Going is a run that a daemon has going, which no record shows before its
// claim.
type Going struct{ Ticket, Builder string }

// Of reads the lanes of builder's repository and who holds one: by the
// records, as they were last brought here, whichever of the repository's
// Builders a ticket is for and on any machine; by a ticket closed or parked
// while its run goes on this machine, until that run lets go of the ticket's
// lock, wait between two looks at one found held (locks.FewTries); and by each
// of going, though it has not claimed yet.
func Of(p config.Paths, svc *ticket.Service, ch *charter.Charter, builder string, wait func(), going ...Going) (*Repo, error) {
	l, err := read(p, svc, ch, builder, wait, going)
	if err != nil {
		return nil, lanesUnread(err)
	}
	return l, nil
}

// OfRecords is Of by the records alone, for one to whom the tickets' locks are
// closed. It misses a ticket closed or parked while its run still goes, so no
// run may start by it.
func OfRecords(svc *ticket.Service, ch *charter.Charter, builder string) (*Repo, error) {
	l, _, err := byRecords(svc, ch, builder)
	if err != nil {
		return nil, lanesUnread(err)
	}
	l.inOrder()
	return l, nil
}

func lanesUnread(err error) error { return cli.WithHint(CodeRepoLanesUnread, err, "; ", mendRead) }

// byRecords gives beside the lanes the repository's other tasks, which hold none
// by the records.
func byRecords(svc *ticket.Service, ch *charter.Charter, builder string) (l *Repo, others []*ticket.Ticket, err error) {
	l = &Repo{Repository: ch.Builders.Repository(builder), Builders: ch.Builders.OnRepository(builder), Number: ch.Builders[builder].RepoLanes()}
	holders, others, err := svc.LaneHolders(l.Builders)
	if err != nil {
		return nil, nil, fmt.Errorf("which tickets hold a repo Builder lane of %s could not be read: %w", l.Repository, err)
	}
	for _, t := range holders {
		l.Holders = append(l.Holders, Holder{Ticket: t.ID, Builder: t.To, Status: t.Status, Why: HeldByRecords, Parking: t.Parking(ch.Builders[t.To].Threshold())})
	}
	return l, others, nil
}

func read(p config.Paths, svc *ticket.Service, ch *charter.Charter, builder string, wait func(), going []Going) (*Repo, error) {
	l, others, err := byRecords(svc, ch, builder)
	if err != nil {
		return nil, err
	}
	here := map[string]string{}
	for _, r := range going {
		if slices.Contains(l.Builders, r.Builder) {
			here[r.Ticket] = r.Builder
		}
	}
	for _, h := range l.Holders {
		delete(here, h.Ticket)
	}
	for _, t := range others {
		h := Holder{Ticket: t.ID, Builder: t.To, Status: t.Status}
		_, goes := here[t.ID]
		delete(here, t.ID)
		switch {
		case goes && !t.KeepsNoLane():
			h.Why = HeldByNewRun
		case goes:
			h.Why, h.Lock = HeldByLeftRun, "a run this daemon started"
		case t.KeepsNoLane():
			switch look := lookAgain(p.TicketLock(svc.Project, t.ID), t.ID, wait); look.State {
			case locks.Free:
			case locks.Held:
				h.Why, h.Lock = HeldByLeftRun, look.Holder()
			case locks.NotKnown:
				h.Why, h.Lock = HeldByLock, look.Err.Error()
			}
		}
		if h.Why != "" {
			l.Holders = append(l.Holders, h)
		}
	}
	for id, name := range here {
		l.Holders = append(l.Holders, Holder{Ticket: id, Builder: name, Why: HeldByNewRun})
	}
	l.inOrder()
	return l, nil
}

func (l *Repo) inOrder() {
	slices.SortFunc(l.Holders, func(a, b Holder) int { return cmp.Compare(a.Ticket, b.Ticket) })
}

// Started counts a run of t started since the lanes were read.
func (l *Repo) Started(t *ticket.Ticket) {
	if !slices.ContainsFunc(l.Holders, func(h Holder) bool { return h.Ticket == t.ID }) {
		l.Holders = append(l.Holders, Holder{Ticket: t.ID, Builder: t.To, Status: t.Status, Why: HeldByNewRun})
		l.inOrder()
	}
}

// For refuses, with a FullError, a run of ticket t, one of the
// repository's that holds no lane, while others hold as many as there are. One
// that counts as a holder already, for its run that has not claimed yet, passes.
func (l *Repo) For(t *ticket.Ticket) error {
	var held, freed []string
	for _, h := range l.Holders {
		if h.Ticket != t.ID {
			held, freed = append(held, h.String()), append(freed, h.freed())
		}
	}
	if len(held) < l.Number {
		return nil
	}
	return &FullError{cli.WithHint(CodeRepoLanesFull, fmt.Errorf("no repo Builder lane is free on %s, which has %d: %s. A ticket holds its lane from its claim until it is merged, closed, or parked. Nothing was claimed", l.Repository, l.Number, strings.Join(held, "; ")),
		"; ", "to free one, "+strings.Join(freed, "; or ")+". Then start ticket "+t.ID+" again")}
}

// For refuses a run of ticket t that holds no repo Builder lane while none
// is free on its repository (Of, Repo.For). A ticket that holds one
// passes, however many are held. A run asks it before its setup, before its
// claim, and in the claim itself (ticket.Service.Lane), each time read afresh;
// a shadow asks for none.
func For(p config.Paths, svc *ticket.Service, ch *charter.Charter, t *ticket.Ticket, wait func()) error {
	if t.HoldsLane {
		return nil
	}
	l, err := read(p, svc, ch, t.To, wait, nil)
	if err != nil {
		return cli.WithHint(CodeRepoLanesUnread, fmt.Errorf("%w. Nothing was claimed", err), "; ", mendRead+thenRun)
	}
	return l.For(t)
}

// lookAgain is a look at the lock of ticket id's runs, tried again as a run tries
// a lock it finds held, since another process's look holds a free lock for an
// instant.
func lookAgain(path, id string, wait func()) locks.Look {
	again := locks.FewTries(wait)
	for {
		look := locks.LookAt(path, "the lock of ticket "+id)
		if look.State != locks.Held || !again(look.Line) {
			return look
		}
	}
}
