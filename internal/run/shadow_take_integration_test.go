//go:build integration

package run

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The take of an Architect's records clone judges a shadow's continuation by
// the retry table itself (ShadowWaiting, planted as main plants it), its
// records made by the driver: a ready written on a record the table owes its
// next run is refused, nothing taken; one on a declared end, which waits, is
// taken; and a gate-again on a declared end, which a gate-again takes up not,
// is refused.
func TestTheTakeJudgesAContinuationByTheRetryTable(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	clone := filepath.Join(t.TempDir(), "architect", "records")
	if err := os.MkdirAll(filepath.Dir(clone), 0o755); err != nil {
		t.Fatal(err)
	}
	// write commits run id's record in the clone, as the records hold it with
	// the continuation as, or with none to put it back.
	write := func(id string, as ticket.ContinueAs) {
		t.Helper()
		rec := s.record(id)
		if as != "" {
			rec.Continuation = &ticket.ShadowContinuation{As: as, At: time.Now().UTC(), By: "architect"}
		}
		raw, err := ticket.Encode(rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(clone, "runs", id+".json"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, clone, "add", "-A")
		testutil.Git(t, clone, "commit", "-q", "-m", "a continuation")
	}
	take := func(id string, as ticket.ContinueAs) error {
		t.Helper()
		testutil.Git(t, clone, "pull", "-q", "--no-rebase", "origin", "HEAD")
		write(id, as)
		_, err := s.svc.TakeFrom(t.Context(), clone)
		if err != nil {
			write(id, "")
		}
		return err
	}
	s.session.result = vendorEnded
	owed, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err := vcs.CloneNoLocal(t.Context(), s.svc.Store.Dir, clone); err != nil {
		t.Fatal(err)
	}
	var refused *ticket.TakeRefusedError
	if err := take(owed.RunID, ticket.ContinueReady); !errors.As(err, &refused) || refused.Continuation != ticket.RefusedNotWaits {
		t.Errorf("a ready on a record the table owes its next run: %v", err)
	}
	if s.record(owed.RunID).Continuation != nil {
		t.Error("the refused continuation was taken")
	}
	s.session.result = nil
	s.session.work = func(spec runner.RunSpec) {
		bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonCannotComplete, "detail": "too big"})
	}
	declared, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err := take(declared.RunID, ticket.ContinueGateAgain); !errors.As(err, &refused) || refused.Continuation != ticket.RefusedNotWaits {
		t.Errorf("a gate-again on a declared end: %v", err)
	}
	if err := take(declared.RunID, ticket.ContinueReady); err != nil || s.record(declared.RunID).Continuation == nil {
		t.Errorf("a ready on a declared end: %v", err)
	}
}

// A batch counts a ticket whose shadow the driver ran, continued, and ran
// again once, by its first real run, whatever later real run the ticket has:
// every shadow record names that run, and the count holds its claim's time.
func TestABatchCountsADriversContinuedShadowOnce(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, first := s.shadowed()
	s.session.work = func(spec runner.RunSpec) {
		bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonCannotComplete, "detail": "too big"})
	}
	s.driver.Shadow(t.Context(), tk.ID, "web")
	later := *first
	later.RunID, later.Attempt, later.StartedAt, later.Level = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8f21", ticket.AttemptAgain, first.StartedAt.Add(time.Hour), first.Level+1
	if err := s.svc.As(config.ActorSaasy, later.RunID).WriteRun(t.Context(), &later); err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, "a smaller one"); err != nil {
		t.Fatal(err)
	}
	s.session.work = goodWork(t)
	if _, err := s.driver.Shadow(t.Context(), tk.ID, "web"); err != nil {
		t.Fatal(err)
	}
	runs := s.allRuns(tk.ID)
	shadows := ticket.MarkedShadows(s.read(tk.ID), runs)
	for _, r := range shadows {
		if r.ShadowOf != first.RunID {
			t.Errorf("shadow run %s names %s, not the first real run", r.RunID, r.ShadowOf)
		}
	}
	b := charter.ShadowBatch{Builder: "web", Levels: []int{first.Level}, Count: 9, From: charter.DayOf(first.StartedAt)}
	if got := ticket.CountedUnder(b, map[string][]*ticket.RunRecord{tk.ID: runs}, nil); len(shadows) != 2 || len(got) != 1 || !got[tk.ID].Equal(first.StartedAt) {
		t.Errorf("the batch counts %v over %d shadow runs; want %s once at %s", got, len(shadows), tk.ID, first.StartedAt)
	}
}
