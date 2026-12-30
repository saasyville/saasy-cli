package lanes

import (
	"sort"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The queue: which tickets wait to run, and in what order.

// Queue are those of entries, the project's tasks as its index lists them, that
// are at ready or at changes_requested, whose dependencies are done, and that are
// not in conflict: those that hold a repo Builder lane first, then the urgent,
// then by priority, then the oldest.
func Queue(svc *ticket.Service, entries []*ticket.Entry) (tasks []*ticket.Ticket) {
	for _, e := range entries {
		t := e.Ticket
		if e.Conflict {
			continue
		}
		switch t.Status {
		case ticket.StatusReady, ticket.StatusChangesRequested:
			if dependenciesDone(svc, t) {
				tasks = append(tasks, t)
			}
		}
	}
	sort.SliceStable(tasks, func(i, j int) bool {
		a, b := tasks[i], tasks[j]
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
	return tasks
}

// dependenciesDone reports whether every ticket t depends on is done, as
// the run's own claim will check again.
func dependenciesDone(svc *ticket.Service, t *ticket.Ticket) bool {
	for _, dep := range t.DependsOn {
		d, err := svc.Index.Get(svc.Project, dep)
		if err != nil || d.Ticket.Status != ticket.StatusDone {
			return false
		}
	}
	return true
}
