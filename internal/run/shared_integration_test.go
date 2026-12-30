//go:build integration

package run

import (
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A run record's entry is written at the claim, from the Builder's table or
// the ticket's override; its attempt is first for a ticket's first run, again
// after a failed one whether the daemon's retry or a person's return readied
// the ticket, round on a run that continues the branch; what the session
// reported is copied, the five tokens, the usage before and after, whose
// reckoning the dollars are, the model that answered and a swap; and a gate
// judged again adds no row of its own: its entry and attempt are its session
// run's, and it spends nothing. The runners' halves are the claudecode and
// codex packages' tests of this name.
func TestBothRunnersWriteTheSharedRow(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
		res := goodResult(spec)
		res.Model, res.ModelSubstituted, res.CostFrom = "claude-fable-5-1-20261001", true, runner.CostHarness
		res.Tokens = &runner.Tokens{Input: 100, Cached: 60, CacheWrites: 10, Output: 20}
		res.UsageBefore = &runner.Usage{Status: "allowed", Window: "five_hour", Windows: []runner.UsageWindow{{Name: "five_hour", Used: 0.1, Minutes: 300}}}
		res.UsageAfter = &runner.Usage{Status: "allowed", Window: "five_hour", Windows: []runner.UsageWindow{{Name: "five_hour", Used: 0.2, Minutes: 300}}}
		return res, nil
	}
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	rec, err := s.svc.Store.ReadRun(res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if want := ticket.BuilderEntry(config.KindCode, config.VendorClaudeCode, "claude-fable-5-1", "high"); rec.RunEntry != want || rec.Attempt != ticket.AttemptFirst {
		t.Errorf("a first run from the Builder's table: %+v, attempt %q", rec.RunEntry, rec.Attempt)
	}
	if rec.ModelRan != "claude-fable-5-1-20261001" || !rec.Swapped || rec.CostFrom != runner.CostHarness || rec.CostUSD != 0.42 ||
		rec.Tokens == nil || *rec.Tokens != (ticket.RunTokens{Input: 100, Cached: 60, CacheWrites: 10, Output: 20}) ||
		rec.UsageBefore.Named().Used != 0.1 || rec.UsageAfter.Named().Used != 0.2 || rec.UsageAfter.Named().Minutes != 300 {
		t.Errorf("what the session reported, on the record: %+v", rec)
	}

	// A ticket's override makes its entry, which preflight holds to the roster
	// as well (TestTablesAndOverridesNameEntries): an
	// entry the roster does not hold claims nothing.
	s.session.result = nil
	s.landed(tk.ID)
	over := s.ticket(goodBody)
	if _, err := s.svc.Update(t.Context(), over.ID, "update", func(t *ticket.Ticket) error { t.Model, t.Effort = "claude-opus-5-5", "max"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.driver.Run(t.Context(), over.ID); err == nil || !strings.Contains(err.Error(), "does not pass preflight") || !strings.Contains(err.Error(), "its entry builder;code;claudecode;claude-opus-5-5;max is not in roster.toml") {
		t.Errorf("an override the roster does not hold: %v", err)
	}
	s.turnOn("builder;code;claudecode;claude-opus-5-5;max")
	if res, err = s.driver.Run(t.Context(), over.ID); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rec, _ := s.svc.Store.ReadRun(res.RunID); rec == nil || rec.RunEntry != ticket.BuilderEntry(config.KindCode, config.VendorClaudeCode, "claude-opus-5-5", "max") {
		t.Errorf("a run from a ticket's override: %+v", rec)
	}

	// The attempt: again once the records hold an earlier run, whoever readied
	// the ticket; round on a branch continued.
	for runID, readied := range map[string]func(own *ticket.Service, id string) error{
		"0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e31": func(own *ticket.Service, id string) error { // the daemon's retry
			_, _, err := own.Retry(t.Context(), id, StageSession, "x", ticket.StatusReady)
			return err
		},
		"0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e32": func(_ *ticket.Service, id string) error { // a person's return
			_, err := s.svc.SetStatus(t.Context(), id, ticket.StatusReady)
			return err
		},
	} {
		failed, name := s.ticket(goodBody), "the return after run "+runID
		if got := attemptOf(s.svc, failed.ID, false); got != ticket.AttemptFirst {
			t.Errorf("a ticket with no run: %q", got)
		}
		own := s.svc.As(config.ActorSaasy, runID)
		rec := &ticket.RunRecord{RunID: runID, Ticket: failed.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: time.Now(), BuilderPart: ticket.BuilderPart{Builder: "api"}}
		if _, err := own.Transition(t.Context(), failed.ID, []string{ticket.StatusReady}, ticket.StatusClaimed, "", rec); err != nil {
			t.Fatal(err)
		}
		rec.Failure = &ticket.RunFailure{Stage: StageSession, Reason: "x"}
		if _, err := own.Transition(t.Context(), failed.ID, []string{ticket.StatusClaimed}, ticket.StatusFailed, "x", rec); err != nil {
			t.Fatal(err)
		}
		if err := readied(own, failed.ID); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := attemptOf(s.svc, failed.ID, false); got != ticket.AttemptAgain {
			t.Errorf("a fresh try after %s: %q", name, got)
		}
		if got := attemptOf(s.svc, failed.ID, true); got != ticket.AttemptRound {
			t.Errorf("a run that continues the branch: %q", got)
		}
	}

	// A gate judged again: its session run's entry and attempt, its own
	// continues, and no spend.
	s, gated, first := failedAtTheGate(t)
	session, _ := s.svc.Store.ReadRun(first.RunID)
	s.setLimit(gated.ID, 10)
	again, err := s.driver.GateAgain(t.Context(), gated.ID)
	if err != nil {
		t.Fatalf("GateAgain: %v", err)
	}
	if rec, err := s.svc.Store.ReadRun(again.RunID); err != nil || rec.RunEntry != session.RunEntry || rec.Attempt != session.Attempt || rec.Continues != first.RunID ||
		rec.CostUSD != 0 || rec.Turns != 0 || rec.Tokens != nil || rec.CostFrom != "" || rec.UsageAfter != nil {
		t.Errorf("the gate-again's record: %+v, %v", rec, err)
	}
}
