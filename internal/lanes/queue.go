package lanes

import (
	"sort"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The queue: which tickets wait to run, and in what order, and which of those at
// a status that runs are left out of it, and why.

// LeftOutWhy is why a ticket at ready or at changes_requested is in no queue.
type LeftOutWhy string

const (
	LeftOutInConflict     LeftOutWhy = "in conflict"
	LeftOutForADependency LeftOutWhy = "a dependency"
)

type LeftOut struct {
	Ticket *ticket.Ticket
	Why    LeftOutWhy
	// Dependencies are those that are not done or could not be read, where Why is
	// for them, in the ticket's own order.
	Dependencies []Dependency
}

type Dependency struct {
	Ticket string
	// Status is "" where it could not be read, and Err is then why.
	Status string
	Err    error
}

func Queue(svc *ticket.Service, entries []*ticket.Entry) []*ticket.Ticket {
	queue, _ := Waiting(svc, entries)
	return queue
}

// Waiting are those of entries, the project's tasks as its index lists them, that
// are at ready or at changes_requested. queue are the ones whose dependencies are
// done and that are not in conflict: those that hold a repo Builder lane first,
// then the urgent, then by priority, then the oldest. out are the others, in the
// order of entries.
func Waiting(svc *ticket.Service, entries []*ticket.Entry) (queue []*ticket.Ticket, out []LeftOut) {
	for _, e := range entries {
		t := e.Ticket
		if t.Status != ticket.StatusReady && t.Status != ticket.StatusChangesRequested {
			continue
		}
		if e.Conflict {
			out = append(out, LeftOut{Ticket: t, Why: LeftOutInConflict})
			continue
		}
		if waits := waitsFor(svc, t); len(waits) > 0 {
			out = append(out, LeftOut{Ticket: t, Why: LeftOutForADependency, Dependencies: waits})
			continue
		}
		queue = append(queue, t)
	}
	sort.SliceStable(queue, func(i, j int) bool {
		a, b := queue[i], queue[j]
		if a.HoldsLane != b.HoldsLane {
			return a.HoldsLane
		}
		if a.Urgent != b.Urgent {
			return a.Urgent
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	return queue, out
}

func waitsFor(svc *ticket.Service, t *ticket.Ticket) (waits []Dependency) {
	for _, id := range t.DependsOn {
		d, err := svc.Index.Get(svc.Project, id)
		switch {
		case err != nil:
			waits = append(waits, Dependency{Ticket: id, Err: err})
		case d.Ticket.Status != ticket.StatusDone:
			waits = append(waits, Dependency{Ticket: id, Status: d.Ticket.Status})
		}
	}
	return waits
}
