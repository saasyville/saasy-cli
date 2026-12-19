//go:build integration

package run

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// unmoved fails where ticket id is not as was: its version, status, retries,
// round's runs, and comments, which no end or continuation of its shadow
// moves.
func (s *scratch) unmoved(id string, was *ticket.Ticket, when string) {
	s.t.Helper()
	now := s.read(id)
	if now.Version != was.Version || now.Status != was.Status || now.Retries != was.Retries || now.RoundRuns != was.RoundRuns || len(now.Comments) != len(was.Comments) {
		s.t.Errorf("%s: the ticket moved: %+v, was %+v", when, now, was)
	}
}

// A shadow whose gate failed on a check of the work's own, its branch pushed
// before its gate, goes again from its own branch: its next run continues
// shadow/<builder>/<ticket> at the commit it pushed, handed the gate's report
// as a round is, names the shadow run it continues and its first real run,
// and pushes on from that commit, the ticket unmoved throughout.
func TestAShadowGoesAgainFromItsOwnBranchAfterAGateFailureItCanMend(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, real := s.shadowed()
	s.driver.Charter.PrivateWords = []string{"zorblax"}
	was := s.read(tk.ID)
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on Zorblax\n") }
	res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	failed := s.record(res.RunID)
	if failed.Status != ticket.StatusFailed || failed.Failure == nil || failed.Failure.Stage != StageGate || !failed.Pushed || Judge(failed).Verdict != VerdictFromBranch {
		t.Fatalf("the first shadow: %+v", failed)
	}
	s.unmoved(tk.ID, was, "after the gate failure")
	var head string
	s.session.work = func(spec runner.RunSpec) {
		head = testutil.GitOut(t, spec.Clone, "rev-parse", "HEAD")
		builderCommit(t, spec, "shadow.txt", "built on the base\n")
	}
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err != nil || res.Status != ticket.StatusDone {
		t.Fatalf("the shadow from its branch: %+v, %v", res, err)
	}
	rec := s.record(res.RunID)
	if head != failed.VerifiedCommit || rec.ShadowContinues != failed.RunID || rec.ContinuedCommit != failed.VerifiedCommit || rec.ShadowOf != real.RunID ||
		rec.Branch != failed.Branch || rec.BaseCommit != real.BaseCommit || !rec.Pushed || rec.Continues != "" || rec.Attempt != ticket.AttemptShadow {
		t.Errorf("the continued shadow's record: %+v, its clone at %s", rec, head)
	}
	if tip := s.at("refs/heads/" + rec.Branch); tip != rec.VerifiedCommit || testutil.GitOut(t, s.remote, "rev-parse", tip+"^") != failed.VerifiedCommit {
		t.Errorf("origin's %s is at %s, the continued run verified %s on %s", rec.Branch, tip, rec.VerifiedCommit, failed.VerifiedCommit)
	}
	prompt := s.session.spec.Prompt
	if !strings.Contains(prompt, fmt.Sprintf(roundRule, rec.RunID)) || !strings.Contains(prompt, "The branch failed its own gate") || !strings.Contains(prompt, "leak-scan") {
		t.Errorf("the continued shadow's prompt holds no gate's report:\n%s", prompt)
	}
	s.unmoved(tk.ID, was, "after the continued shadow")
	if len(s.svc.Store.RunsOf(tk.ID)) != 1 {
		t.Errorf("a real run's reads hold a shadow's record: %d records", len(s.svc.Store.RunsOf(tk.ID)))
	}
}

// A shadow that asks a spec-question with commits ends blocked, its branch
// pushed, as a real run's does
// (TestASpecQuestionWithCommitsIsContinuedFromItsBranch), and waits: a run of
// it is refused until it is continued. Its continuation as a ready, with an
// answer, is written on its waiting record alone, the ticket's version,
// status, and comments unmoved, no answer on the ticket, and no real run's
// read of the ticket's runs holding it; its next run continues its branch,
// handed its own end and the answer as a round's input, and shown the answer
// beside its ticket's comments from before its real run, none of the comments
// written since. A second continuation of the same wait is refused.
func TestAShadowsQuestionIsAnsweredApartAndItContinuesItsBranch(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, real := s.shadowedOf(goodBody, beforeReal)
	if _, err := s.svc.Comment(t.Context(), tk.ID, afterReal); err != nil {
		t.Fatal(err)
	}
	was := s.read(tk.ID)
	const answer = "Use the second form of the call; the first is gone."
	s.session.work = func(spec runner.RunSpec) {
		builderCommit(t, spec, "half.txt", "half of it\n")
		bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonSpecQuestion, "statement": "the Interfaces section", "detail": "which form of the call?"})
	}
	res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	asked := s.record(res.RunID)
	if asked.Status != ticket.StatusBlocked || asked.Failure != nil || !asked.Pushed || asked.Question == nil || s.at("refs/heads/"+asked.Branch) != asked.VerifiedCommit {
		t.Fatalf("the shadow's question: %+v", asked)
	}
	if _, err := s.driver.Shadow(t.Context(), tk.ID, "web"); err == nil || !strings.Contains(err.Error(), "waits to be continued") || !strings.Contains(err.Error(), "saasy ticket continue-shadow "+tk.ID) {
		t.Errorf("a shadow run of a waiting shadow: %v", err)
	}
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueGateAgain, ""); err == nil || !strings.Contains(err.Error(), "a gate-again takes up a blocked run only where it ended") {
		t.Errorf("a gate-again of a declared end: %v", err)
	}
	cont, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, answer)
	if err != nil || cont.RunID != asked.RunID || s.record(asked.RunID).Continuation == nil || s.record(asked.RunID).Continuation.Answer != answer {
		t.Fatalf("the continuation: %+v, %v", cont, err)
	}
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, "again"); err == nil || !strings.Contains(err.Error(), "was continued already") {
		t.Errorf("a second continuation: %v", err)
	}
	s.unmoved(tk.ID, was, "after the continuation")
	raw, err := os.ReadFile(s.svc.Store.TicketPath(tk.ID))
	if err != nil || strings.Contains(string(raw), answer) {
		t.Errorf("the ticket's file holds the answer: %v", err)
	}
	for _, r := range s.svc.Store.RunsOf(tk.ID) {
		if r.IsShadow() || r.Continuation != nil {
			t.Errorf("a real run's read of the ticket's runs holds %s", r.RunID)
		}
	}
	var head string
	var shown ticket.Ticket
	s.session.work = func(spec runner.RunSpec) {
		head = testutil.GitOut(t, spec.Clone, "rev-parse", "HEAD")
		got := bridgeCall(t, spec, bridge.ToolTicketGet, map[string]string{"id": spec.Ticket})
		if err := json.Unmarshal(got.Result, &shown); err != nil {
			t.Errorf("the shadow's read of its ticket: %v", err)
		}
		builderCommit(t, spec, "rest.txt", "the rest of it\n")
	}
	res, err = s.driver.Shadow(t.Context(), tk.ID, "web")
	if err != nil || res.Status != ticket.StatusDone {
		t.Fatalf("the answered shadow: %+v, %v", res, err)
	}
	rec := s.record(res.RunID)
	if head != asked.VerifiedCommit || rec.ShadowContinues != asked.RunID || rec.ContinuedCommit != asked.VerifiedCommit || rec.ShadowOf != real.RunID {
		t.Errorf("the answered shadow's record: %+v, its clone at %s", rec, head)
	}
	var texts []string
	for _, c := range shown.Comments {
		texts = append(texts, c.Text)
	}
	if !slices.Contains(texts, beforeReal) || !slices.Contains(texts, answer) || slices.Contains(texts, afterReal) {
		t.Errorf("the answered shadow was shown %q", texts)
	}
	prompt := s.session.spec.Prompt
	start, end := strings.Index(prompt, fmt.Sprintf(roundRule, rec.RunID)), strings.Index(prompt, fmt.Sprintf(roundEndRule, rec.RunID))
	if start < 0 || end < start || !strings.Contains(prompt[start:end], answer) || !strings.Contains(prompt[start:end], "which form of the call?") || strings.Contains(prompt, afterReal) {
		t.Errorf("the answered shadow's round input:\n%s", prompt)
	}
	s.unmoved(tk.ID, was, "after the answered shadow")
}

// A shadow's copy for its grade is made at its done, after its
// continuations, and takes as its summary the last its runs posted: where its
// done run posted none, the summary an earlier run of it posted before its
// gate failed; where its done run posted one, that one.
func TestAContinuedShadowsCopyTakesItsLastSummaryAcrossItsRuns(t *testing.T) {
	t.Parallel()
	for _, latest := range []bool{false, true} {
		s := newScratch(t, nil)
		s.withPulls("")
		tk, _ := s.shadowed()
		s.driver.Charter.PrivateWords = []string{"zorblax"}
		s.session.work = func(spec runner.RunSpec) {
			builderCommit(t, spec, "shadow.txt", "built on Zorblax\n")
			bridgeCall(t, spec, bridge.ToolTicketComment, map[string]string{"id": spec.Ticket, "text": "the first run's summary"})
		}
		first, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
		if rec := s.record(first.RunID); rec.Status != ticket.StatusFailed || !rec.Pushed {
			t.Fatalf("the first run: %+v", rec)
		}
		s.session.work = func(spec runner.RunSpec) {
			builderCommit(t, spec, "shadow.txt", "built on the base\n")
			if latest {
				bridgeCall(t, spec, bridge.ToolTicketComment, map[string]string{"id": spec.Ticket, "text": "the done run's summary"})
			}
		}
		res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
		if err != nil || res.Status != ticket.StatusDone {
			t.Fatalf("the continued run: %+v, %v", res, err)
		}
		text, err := os.ReadFile(s.p.ShadowPullsOf("proj", tk.ID) + "/" + s.record(res.RunID).VerifiedCommit + "/pull-request.md")
		want, other := "the first run's summary", "the done run's summary"
		if latest {
			want, other = other, want
		}
		if err != nil || !strings.Contains(string(text), want) || strings.Contains(string(text), other) {
			t.Errorf("the copy's summary, the done run posting one %v: %v\n%s", latest, err, text)
		}
	}
}

// A shadow is held to its round's runs, counted on its own records, its first
// run under its first real run's runs_per_round and a later one under the
// ticket's as it stands: past them its run starts no session, its record
// written blocked in its place, saying why, the limit and its count, and it
// waits; a continuation as a ready starts the count again.
func TestAShadowPastItsRoundsRunsWaitsToBeContinued(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, real := s.shadowed()
	limits := real.Limits.WithDefaults()
	limits.RunsPerRound = 1
	real.Limits = &limits
	if err := s.svc.As(config.ActorSaasy, real.RunID).WriteRun(t.Context(), real); err != nil {
		t.Fatal(err)
	}
	s.set(tk.ID, func(x *ticket.Ticket) {
		own := *x.Limits
		own.RunsPerRound = 1
		x.Limits = &own
	})
	was := s.read(tk.ID)
	s.session.work = nil
	s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
		r := goodResult(spec)
		r.Failed, r.Outcome = true, "error_during_execution"
		return r, nil
	}
	first, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	sessions := s.session.launched
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	rec := s.record(res.RunID)
	if err == nil || !strings.Contains(err.Error(), "runs_per_round") || !res.AtLimit || rec.Status != ticket.StatusBlocked || !limited(rec) ||
		rec.ShadowContinues != first.RunID || s.session.launched != sessions || rec.Held == nil || rec.Held.Why != ticket.HeldAtRunsLimit || rec.Held.Limit != 1 || rec.Held.Runs != 1 {
		t.Fatalf("a shadow past its round's runs: %+v, %v; its record %+v", res, err, rec)
	}
	if now := ShadowNow(s.svc.Store.ShadowsOf(tk.ID), s.svc.Machine); !now.Waits {
		t.Errorf("past its round's runs: %+v", now)
	}
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, ""); err != nil {
		t.Fatal(err)
	}
	if now := ShadowNow(s.svc.Store.ShadowsOf(tk.ID), s.svc.Machine); now.Next != ShadowNew || now.Runs != 0 || now.Retries != 0 {
		t.Errorf("continued: %+v", now)
	}
	s.session.result = nil
	s.session.work = goodWork(t)
	if res, err := s.driver.Shadow(t.Context(), tk.ID, "web"); err != nil || res.Status != ticket.StatusDone || s.session.launched != sessions+1 {
		t.Errorf("the shadow continued past its round's runs: %+v, %v", res, err)
	}
	s.unmoved(tk.ID, was, "through its round's runs")
}

// A shadow whose session reached its turns with commits ends blocked, its
// branch pushed, and waits: its gate-again is refused until it is owed one;
// continued as a gate-again, `saasy run --gate-again --shadow` judges its
// commit again with no session, its record a shadow's that names the run it
// continues (continues) and the shadow run it continues, with nothing pushed
// again, and it ends done, nothing started again and the ticket unmoved.
func TestAShadowsGateAgainJudgesItsCommitWithNoSession(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, real := s.shadowed()
	was := s.read(tk.ID)
	s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
		r := goodResult(spec)
		r.Failed, r.Outcome = true, "error_max_turns"
		return r, nil
	}
	res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	capped := s.record(res.RunID)
	if capped.Status != ticket.StatusBlocked || !CapEnded(capped) {
		t.Fatalf("the capped shadow: %+v", capped)
	}
	again, err := s.driver.form(true, "web")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := again(t.Context(), tk.ID); err == nil || !strings.Contains(err.Error(), "its shadow is owed no gate-again") {
		t.Errorf("a gate-again before its continuation: %v", err)
	}
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueGateAgain, "an answer"); err == nil || !strings.Contains(err.Error(), "no answer reaches it") {
		t.Errorf("a gate-again with an answer: %v", err)
	}
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueGateAgain, ""); err != nil {
		t.Fatal(err)
	}
	sessions, tip := s.session.launched, s.at("refs/heads/"+capped.Branch)
	res, err = again(t.Context(), tk.ID)
	if err != nil || res.Status != ticket.StatusDone || !res.GateAgain {
		t.Fatalf("the shadow's gate-again: %+v, %v", res, err)
	}
	rec := s.record(res.RunID)
	if !rec.IsShadow() || !rec.IsGateAgain() || rec.Continues != capped.RunID || rec.ShadowContinues != capped.RunID || rec.ShadowOf != real.RunID ||
		rec.VerifiedCommit != capped.VerifiedCommit || rec.SessionID != "" || s.session.launched != sessions || s.at("refs/heads/"+capped.Branch) != tip {
		t.Errorf("the shadow's gate-again record: %+v", rec)
	}
	if now := ShadowNow(s.svc.Store.ShadowsOf(tk.ID), s.svc.Machine); !now.Done || NoResult(rec) != "" {
		t.Errorf("after the gate-again: %+v", now)
	}
	s.unmoved(tk.ID, was, "through its gate-again")
}
