//go:build integration

package run

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The two continuations inside a round, which raise no round, stop at blocked
// once their round holds three runs, the ticket at round 1 throughout. A gate
// failure the work can mend, judged again from the branch as the daemon judges
// it, run after run; and a round the vendor cut short with nothing committed,
// sent back each time. The write in place of the fourth claim starts no
// session, fetches no branch, makes no clone, names no run it would have
// continued, and names the ticket's round, its comment saying the runs, the
// limit, the branch's commit, and the way on. A person's ready starts the
// count again, and the round after it continues the branch, its input saying
// why the run before it started none.
func TestTheRunsInARoundBoundTheLoopsInsideARound(t *testing.T) {
	t.Parallel()
	stopped := func(t *testing.T, s *scratch, tk *ticket.Ticket, sessions, rounds int) Result {
		t.Helper()
		res, err := s.driver.Run(t.Context(), tk.ID)
		got, rec := s.read(tk.ID), s.record(res.RunID)
		at := s.at("refs/heads/" + rec.Branch)
		if err == nil || !strings.Contains(err.Error(), "started no session: the runs of its round are at the limit of 3 (runs_per_round)") || res.Status != ticket.StatusBlocked || !res.AtLimit ||
			got.Status != ticket.StatusBlocked || got.RoundRuns != 3 || got.Rounds != rounds || s.session.launched != sessions {
			t.Fatalf("past the runs of the round: %+v, %v; the ticket %+v; %d sessions", res, err, got, s.session.launched)
		}
		if !commented(got, "runs of the round exhausted (`3` of `3`, runs_per_round); the branch is at `"+shortCommit(at)+"`, and no session is started. `saasy ticket update "+tk.ID+" --status ready` continues the branch") {
			t.Errorf("the limit's comment: %+v", got.Comments)
		}
		if rec.Status != ticket.StatusBlocked || rec.Continues != "" || rec.ContinuedCommit != at || rec.SessionEnd != "" || rec.VerifiedCommit != "" || rec.Failure != nil || rec.Round != rounds || !rec.FromBranch() {
			t.Errorf("the limit's record: %+v", rec)
		}
		if fetched := testutil.GitOut(t, s.p.Checkout("proj", "api"), "for-each-ref", "refs/saasy/continued/"); fetched != "" || isDir(s.p.RunClone("proj", "api", res.RunID)) {
			t.Errorf("past the runs of the round, a branch was fetched (%q) or a clone made", fetched)
		}
		return res
	}

	t.Run("a gate failure the work can mend, judged again from the branch", func(t *testing.T) {
		t.Parallel()
		s := roundScratch(t, nil, "")
		tk := s.ticket(goodBody)
		s.session.work = func(spec runner.RunSpec) { doubled(t, spec) }
		for n := 1; n <= 3; n++ {
			res, err := s.driver.Run(t.Context(), tk.ID)
			rec := s.record(res.RunID)
			if err == nil || rec.Failure == nil || rec.Failure.Stage != StageGate || GateMend(rec) != ticket.MendWork || !rec.Pushed {
				t.Fatalf("run %d should fail at its gate on the work's own check: %+v, %v; its record %+v", n, res, err, rec)
			}
			// The daemon's judgement, again from the branch, which this
			// package cannot import: back to where the claim took it from.
			to := rec.ClaimedFrom
			if to == "" {
				to = ticket.StatusReady
			}
			if _, err := s.svc.As(config.ActorSaasy, res.RunID).AgainFromBranch(t.Context(), tk.ID, rec.Failure.Stage, rec.Failure.Reason, to); err != nil {
				t.Fatal(err)
			}
			file := fmt.Sprintf("more%d.txt", n)
			s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, file, file+"\n") }
		}
		blocked := stopped(t, s, tk, 3, 1)

		if _, err := s.svc.Comment(t.Context(), tk.ID, "Take the double out, and go on."); err != nil {
			t.Fatal(err)
		}
		s.ready(tk.ID)
		res, _ := s.driver.Run(t.Context(), tk.ID)
		prompt := s.session.spec.Prompt
		if res.Continues != blocked.RunID || s.session.launched != 4 || s.read(tk.ID).RoundRuns != 1 ||
			!strings.Contains(prompt, "started no session, because the runs of the ticket's round had reached their limit (`runs_per_round`)") || !strings.Contains(prompt, "Take the double out, and go on.") {
			t.Errorf("the round after a person's ready: %+v; %d sessions\n%s", res, s.session.launched, prompt)
		}
	})

	t.Run("a round sent back after a vendor's cut with nothing committed", func(t *testing.T) {
		t.Parallel()
		s := roundScratch(t, nil, "")
		tk, first := inReviewThenReady(t, s)
		s.session.work, s.session.result = nil, vendorCut
		for n := 1; n <= 3; n++ {
			res, err := s.driver.Run(t.Context(), tk.ID)
			if got := s.read(tk.ID); err == nil || res.Status != ticket.StatusReady || got.ReturnedBy != res.RunID || got.RoundRuns != n || got.Rounds != 1 {
				t.Fatalf("run %d of the round should be sent back: %+v, %v; the ticket %+v", n, res, err, got)
			}
		}
		// The record names the pull request the ticket has, and so does one made
		// where the host could not be asked for it.
		limited := stopped(t, s, tk, 4, 1)
		s.ready(tk.ID)
		s.set(tk.ID, func(x *ticket.Ticket) { x.RoundRuns = 3 })
		s.host.listErr = errors.New("GitHub answered 502")
		for _, res := range []Result{limited, stopped(t, s, tk, 4, 1)} {
			if rec := s.record(res.RunID); rec.PRURL == "" || rec.PRURL != first.PRURL {
				t.Errorf("the limit's record names %q, and the ticket's pull request is %q", rec.PRURL, first.PRURL)
			}
		}
	})
}

// A ticket whose own runs_per_round passes the cap in [builders.<name>.caps]
// is refused before its claim, naming the key, its value, and the cap, with
// nothing recorded and no write in the claim's place, though its round's runs
// are past the default limit; one at the cap claims and runs.
func TestATicketsOwnRunsPerRoundPastItsCapIsRefusedBeforeItsClaim(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain") + "[builders.api.caps]\nruns_per_round = 4\n"}, "a cap on the runs in a round")
	tk := s.ticket(goodBody)
	s.set(tk.ID, func(x *ticket.Ticket) { x.RoundRuns, x.Limits = 3, &config.Limits{RunsPerRound: 6} })
	before := s.read(tk.ID)
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil || !strings.Contains(err.Error(), "ticket "+tk.ID+" was not claimed: limits.runs_per_round is 6, past its cap of 4 in the charter's [builders.api.caps]") ||
		!strings.Contains(err.Error(), "`saasy ticket update "+tk.ID+" --limit runs_per_round=4`") || res.Status != "" || res.RunID != "" {
		t.Fatalf("want a refusal naming the key, the value, and the cap, got %+v, %v", res, err)
	}
	if got := s.read(tk.ID); got.Status != ticket.StatusReady || got.Version != before.Version || len(s.runs()) != 0 || len(s.transitions()) != 0 || s.session.launched != 0 {
		t.Errorf("a refused run recorded something: the ticket %+v, runs %v, commits %q, launched %d", got, s.runs(), s.transitions(), s.session.launched)
	}
	s.limit(tk.ID, config.Limits{RunsPerRound: 4})
	if res, err := s.driver.Run(t.Context(), tk.ID); err != nil || res.Status != ticket.StatusInReview || s.read(tk.ID).RoundRuns != 4 {
		t.Errorf("a ticket at its cap: %+v, %v", res, err)
	}
}

// A new run past the limit is written blocked in place of its claim as a round
// is, with no session and no branch, its comment's way on a run again; a claim
// the records lock refuses at the limit, the ticket having changed after the
// run read it, is answered by the limit's write, the clone made for the claim
// removed; and the limit's write refused after a person's reset is answered by
// the claim.
func TestTheLimitsWriteAndTheClaimAnswerEachOther(t *testing.T) {
	t.Parallel()
	t.Run("a new run past the limit", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		s.set(tk.ID, func(x *ticket.Ticket) { x.RoundRuns = 3 })
		res, err := s.driver.Run(t.Context(), tk.ID)
		got, rec := s.read(tk.ID), s.record(res.RunID)
		if err == nil || res.Status != ticket.StatusBlocked || !res.AtLimit || got.Status != ticket.StatusBlocked || s.session.launched != 0 || rec.Branch != "" || rec.Attempt != ticket.AttemptFirst ||
			!commented(got, "runs of the round exhausted (`3` of `3`, runs_per_round), and no session is started. `saasy ticket update "+tk.ID+" --status ready` runs it again; or `saasy ticket close "+tk.ID+"`.") {
			t.Errorf("a new run past the limit: %+v, %v; the ticket %+v; its record %+v", res, err, got, rec)
		}
	})
	t.Run("the claim refused at the limit", func(t *testing.T) {
		t.Parallel()
		s := roundScratch(t, nil, "")
		tk, _, _ := gateFailed(t, s, threeLines(t))
		s.ready(tk.ID)
		s.driver.newID = func() (string, error) { return roundRunID, nil }
		s.driver.Versions = func(context.Context) map[string]string {
			s.set(tk.ID, func(x *ticket.Ticket) { x.RoundRuns = 3 })
			return nil
		}
		res, err := s.driver.Run(t.Context(), tk.ID)
		if rec := s.record(roundRunID); err == nil || !res.AtLimit || s.read(tk.ID).Status != ticket.StatusBlocked || rec.Status != ticket.StatusBlocked || rec.SessionEnd != "" ||
			s.session.launched != 1 || isDir(s.p.RunClone("proj", "api", roundRunID)) {
			t.Errorf("the claim refused at the limit: %+v, %v; its record %+v", res, err, rec)
		}
	})
	t.Run("the limit's write refused after a person's reset", func(t *testing.T) {
		t.Parallel()
		s := roundScratch(t, nil, "")
		tk, _, _ := gateFailed(t, s, threeLines(t))
		s.ready(tk.ID)
		s.set(tk.ID, func(x *ticket.Ticket) { x.RoundRuns = 3 })
		s.host.onRule = func() {
			s.host.onRule = nil
			s.ready(tk.ID)
		}
		s.session.work = goodWork(t)
		if res, err := s.driver.Run(t.Context(), tk.ID); err != nil || res.Status != ticket.StatusInReview || s.read(tk.ID).RoundRuns != 1 {
			t.Errorf("the limit's write refused after a reset: %+v, %v", res, err)
		}
	})
}
