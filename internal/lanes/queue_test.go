package lanes

import (
	"slices"
	"strings"
	"testing"
	"time"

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

// queued are the IDs of the project's queue, and out what is left out of it.
func (w *world) queued() (ids []string, out []LeftOut) {
	w.t.Helper()
	entries, err := w.svc.Index.List(ticket.Filter{Project: "proj", Type: ticket.TypeTask})
	if err != nil {
		w.t.Fatal(err)
	}
	_, out = Waiting(w.svc, entries)
	for _, t := range Queue(w.svc, entries) {
		ids = append(ids, t.ID)
	}
	return ids, out
}

func TestAReadyTicketInConflictIsInNoQueue(t *testing.T) {
	w := newWorld(t)
	tk, beside := w.file("api"), w.file("web")
	if err := w.svc.Index.SetConflict("proj", tk.ID, true); err != nil {
		t.Fatal(err)
	}
	ids, out := w.queued()
	if !slices.Equal(ids, []string{beside.ID}) {
		t.Errorf("the queue beside a ticket in conflict: %v, want %s alone", ids, beside.ID)
	}
	if len(out) != 1 || out[0].Ticket.ID != tk.ID || out[0].Why != LeftOutInConflict {
		t.Errorf("left out: %+v", out)
	}
	if err := w.svc.Index.SetConflict("proj", tk.ID, false); err != nil {
		t.Fatal(err)
	}
	if ids, out := w.queued(); !slices.Contains(ids, tk.ID) || len(out) != 0 {
		t.Errorf("once the conflict is settled: the queue %v, left out %+v", ids, out)
	}
}

func TestATicketIsQueuedOnceItsDependencyIsDone(t *testing.T) {
	w := newWorld(t)
	first := w.file("web")
	second, err := w.svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "after it", DependsOn: []string{first.ID}})
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{ticket.StatusReady, ticket.StatusFailed, ticket.StatusDone} {
		if status != ticket.StatusReady {
			if _, err := w.svc.SetStatus(t.Context(), first.ID, status); err != nil {
				t.Fatal(err)
			}
		}
		ids, out := w.queued()
		if done := status == ticket.StatusDone; slices.Contains(ids, second.ID) != done || (len(out) == 0) != done {
			t.Errorf("its dependency %s: the queue %v, left out %+v", status, ids, out)
			continue
		}
		if len(out) == 1 && (out[0].Ticket.ID != second.ID || out[0].Why != LeftOutForADependency || len(out[0].Dependencies) != 1 || out[0].Dependencies[0].Ticket != first.ID || out[0].Dependencies[0].Status != status) {
			t.Errorf("its dependency %s: left out %+v", status, out)
		}
	}
}

// A dependency that cannot be read is not taken for done, and what is left out
// for it says why it could not be.
func TestATicketWhoseDependencyCannotBeReadIsLeftOutWithWhy(t *testing.T) {
	w := newWorld(t)
	first := w.file("web")
	second, err := w.svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "after it", DependsOn: []string{first.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.svc.Index.Delete("proj", first.ID); err != nil {
		t.Fatal(err)
	}
	ids, out := w.queued()
	if len(ids) != 0 || len(out) != 1 || out[0].Ticket.ID != second.ID || len(out[0].Dependencies) != 1 || out[0].Dependencies[0].Ticket != first.ID || out[0].Dependencies[0].Err == nil {
		t.Errorf("the queue %v, left out %+v", ids, out)
	}
}

func TestTicketsOfOneTimeAreQueuedByTheirIDs(t *testing.T) {
	w := newWorld(t)
	at := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	w.svc.Now = func() time.Time { return at }
	var filed []string
	for range 4 {
		filed = append(filed, w.file("api").ID)
	}
	entries, err := w.svc.Index.List(ticket.Filter{Project: "proj", Type: ticket.TypeTask})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(filed)
	byID := func(a, b *ticket.Entry) int { return strings.Compare(a.Ticket.ID, b.Ticket.ID) }
	backward := func(a, b *ticket.Entry) int { return byID(b, a) }
	for name, order := range map[string]func(a, b *ticket.Entry) int{"in the order of their IDs": byID, "in the order against it": backward} {
		slices.SortFunc(entries, order)
		var got []string
		for _, t := range Queue(w.svc, entries) {
			got = append(got, t.ID)
		}
		if !slices.Equal(got, filed) {
			t.Errorf("handed over %s: the queue %v, want %v", name, got, filed)
		}
	}
}
