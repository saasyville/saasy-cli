package daemon

import (
	"context"
	"slices"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The gate-again owed, as its ticket says it.

// owe writes on failed ticket id that a gate-again of its latest run is owed, as
// the retry that owes one does.
func (s *server) owe(id string) {
	if _, err := s.svc.As(config.ActorSaasy, "").Update(context.Background(), id, "a gate-again owed", func(t *ticket.Ticket) error {
		t.GateAgainOwed = t.LatestRun()
		return nil
	}); err != nil {
		panic(err)
	}
}

// owing files a task of builder's whose run, of this machine and the task's only
// one, failed with its commit verified, and which is owed that run's gate-again.
func (w *waitWorld) owing(builder, title string) *ticket.Ticket {
	w.t.Helper()
	runID, err := run.NewRunID()
	must(w.t, err)
	tk := failedAt(w.t, w.s.o.Paths, w.svc, builder, title, runID)
	w.s.owe(tk.ID)
	return w.read(tk.ID)
}

// owedTickets are the tickets owed a gate-again that none of goes, by ID, read
// without a word of the server's own memory, so that a test asks it while the
// daemon ticks.
func (s *server) owedTickets() []string {
	entries, err := s.svc.Index.List(ticket.Filter{Project: s.svc.Project, Type: ticket.TypeTask})
	if err != nil {
		panic(err)
	}
	ids := []string{}
	for _, e := range entries {
		if e.Ticket.GateAgainOwed != "" && e.Ticket.GateAgainOwed == e.Ticket.LatestRun() && !s.children.Running(e.Ticket.ID) {
			ids = append(ids, e.Ticket.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

// owedNow are the same as the pick is given them.
func (s *server) owedNow() []*ticket.Ticket {
	_, owed, err := s.candidates()
	if err != nil {
		panic(err)
	}
	return s.stillItsRuns(context.Background(), owed)
}
