package lanes

import (
	"slices"
	"testing"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The queue's order, over records with no git: the candidates take a task at
// changes_requested as they take one at ready, its dependencies done; one that
// holds a repo Builder lane comes before an older, urgent one at ready,
// whichever Builder each is for, and one that holds none after them, by its own
// urgency, priority, and age.
func TestALanesHolderComesBeforeEveryTicketThatHoldsNone(t *testing.T) {
	w := newWorld(t)
	create := func(builder, title string, urgent bool, status string, deps ...string) *ticket.Ticket {
		t.Helper()
		tk, err := w.svc.Create(t.Context(), ticket.Ticket{To: builder, Title: title, Urgent: urgent, DependsOn: deps})
		if err == nil && status != ticket.StatusReady {
			tk, err = w.svc.SetStatus(t.Context(), tk.ID, status)
		}
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	older := create("api", "an older, urgent ready task", true, ticket.StatusReady)
	other := create("web", "another builder's urgent ready task", true, ticket.StatusReady)
	undone := create("web", "not done", false, ticket.StatusBacklog)
	create("api", "a round whose dependency is not done", true, ticket.StatusChangesRequested, undone.ID)
	round := create("api", "a round", false, ticket.StatusChangesRequested)
	order := func() []string {
		t.Helper()
		entries, err := w.svc.Index.List(ticket.Filter{Project: "proj", Type: ticket.TypeTask})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, t := range Queue(w.svc, entries) {
			out = append(out, t.ID)
		}
		return out
	}
	if got, want := order(), []string{older.ID, other.ID, round.ID}; !slices.Equal(got, want) {
		t.Errorf("the candidates, none holding a lane: %v, want %v", got, want)
	}
	if _, err := w.svc.Update(t.Context(), round.ID, "lane", func(x *ticket.Ticket) error { x.HoldsLane = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if got, want := order(), []string{round.ID, older.ID, other.ID}; !slices.Equal(got, want) {
		t.Errorf("the candidates, the round holding a lane: %v, want %v", got, want)
	}
}
