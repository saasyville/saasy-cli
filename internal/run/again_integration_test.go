//go:build integration

package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// threeLines is a session whose one file is three lines, with its summary on
// the ticket: over a diff limit of two, inside one of ten.
func threeLines(t *testing.T) func(runner.RunSpec) {
	return func(spec runner.RunSpec) {
		builderCommit(t, spec, "thing.txt", "one\ntwo\nthree\n")
		if a := bridgeCall(t, spec, bridge.ToolTicketComment, map[string]string{"id": spec.Ticket, "text": summaryMsg}); a.Error != "" {
			t.Fatalf("the summary comment was refused: %s", a.Error)
		}
	}
}

// setLimit sets the ticket's own diff limit, as the Chief does with --limit.
func (s *scratch) setLimit(id string, lines int) {
	s.t.Helper()
	if _, err := s.svc.Update(s.t.Context(), id, "limits", func(x *ticket.Ticket) error {
		x.Limits = &config.Limits{MaxDiffLines: lines}
		return nil
	}); err != nil {
		s.t.Fatal(err)
	}
}

// rewriteKept changes this machine's own copy of a run's record, as a run that
// ended some other way would have left it.
func rewriteKept(t *testing.T, s *scratch, runID string, change func(*ticket.RunRecord)) {
	t.Helper()
	rec, err := kept(s.p, runID)
	if err != nil {
		t.Fatal(err)
	}
	change(rec)
	raw, err := ticket.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.p.Run(runID), localRecordFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// failedAtTheGate runs a ticket whose diff is over its limit and returns the
// failed run.
func failedAtTheGate(t *testing.T) (*scratch, *ticket.Ticket, Result) {
	t.Helper()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.setLimit(tk.ID, 2)
	s.session.work = threeLines(t)
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil || res.Failure == nil || res.Failure.Stage != StageGate {
		t.Fatalf("the first run should fail at the gate: %+v, %v", res, err)
	}
	return s, tk, res
}

// When the gate fails a run on its diff's size, the Chief raises the limit and
// has the same verified commit judged again, with no new session.
func TestGateAgainJudgesTheVerifiedCommitWithNoNewSession(t *testing.T) {
	t.Parallel()
	s, tk, first := failedAtTheGate(t)
	was, err := s.svc.Store.ReadRun(first.RunID)
	if err != nil {
		t.Fatal(err)
	}
	s.setLimit(tk.ID, 10)

	res, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("GateAgain: %v", err)
	}
	if res.Status != ticket.StatusInReview || res.PRURL != scratchPR || res.RunID == "" || res.RunID == first.RunID || res.Continues != first.RunID {
		t.Errorf("result = %+v", res)
	}
	if s.session.launched != 1 {
		t.Errorf("%d sessions were started; a commit judged again needs none", s.session.launched)
	}
	rec, err := s.svc.Store.ReadRun(res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != ticket.StatusInReview || rec.Continues != first.RunID || rec.VerifiedCommit != was.VerifiedCommit || rec.BaseCommit != was.BaseCommit || rec.Branch != was.Branch || rec.PRURL != scratchPR {
		t.Errorf("the new run's record: %+v", rec)
	}
	// The limits are the ticket's as it is now; the session and its cost are
	// the first run's and stay in its record.
	if rec.Limits == nil || rec.Limits.MaxDiffLines != 10 || rec.DiffLines != 3 || rec.CostUSD != 0 || rec.Turns != 0 || len(rec.Denials) != 0 || rec.SessionID != "" {
		t.Errorf("the new run's record: limits %+v, diff %d, cost %v, turns %d", rec.Limits, rec.DiffLines, rec.CostUSD, rec.Turns)
	}
	if still, err := s.svc.Store.ReadRun(first.RunID); err != nil || still.Status != ticket.StatusFailed || still.Failure.Stage != StageGate {
		t.Errorf("the first run's record was changed: %+v, %v", still, err)
	}
	// The verified commit, and nothing else, is on origin.
	if got := testutil.GitOut(t, s.remote, "rev-parse", "refs/heads/"+res.Branch); got != was.VerifiedCommit {
		t.Errorf("origin holds %s at %s, want the verified commit %s", res.Branch, got, was.VerifiedCommit)
	}
	if len(s.host.opened) != 1 {
		t.Fatalf("%d pull requests were opened", len(s.host.opened))
	}
	body := s.host.opened[0].Body
	for _, want := range []string{
		"Added thing.txt.", // the summary the first run's session posted
		"denials: 2", "7 turns, $0.42",
		"Run: " + res.RunID,
		"Session: run " + first.RunID + " made the commit",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the pull request's body lacks %q:\n%s", want, body)
		}
	}
	got := s.read(tk.ID)
	if got.Status != ticket.StatusInReview {
		t.Errorf("the ticket is %s", got.Status)
	}
	said := false
	for _, c := range got.Comments {
		said = said || (c.Author == config.ActorSaasy && c.Run == res.RunID && strings.Contains(c.Text, "judges it again with no new session"))
	}
	if !said {
		t.Errorf("the ticket does not say it was taken up again: %+v", got.Comments)
	}
	// One commit per transition: four of the first run, and verifying and
	// in_review of this one.
	if subjects := s.transitions(); len(subjects) != 6 || !strings.HasSuffix(subjects[4], " verifying") || !strings.HasSuffix(subjects[5], " in_review") {
		t.Errorf("saasy's commits: %q", subjects)
	}
	// The gate worked in a run directory of the new run's own, and the first
	// run's clone went once the pull request was open.
	if _, err := os.Stat(filepath.Join(s.p.Run(res.RunID), pullRequestFile)); err != nil {
		t.Errorf("the new run kept no copy of the pull request's text: %v", err)
	}
	if isDir(first.Clone) || res.Clone != "" {
		t.Errorf("the clone of the run that was taken up again is still there: %q", first.Clone)
	}
}

// A run whose push went through and whose pull request did not is taken up the
// same way: origin holds the branch at the verified commit already.
func TestGateAgainOpensThePullRequestOfAPushThatWentThrough(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.host.openErr = errors.New("GitHub answered 502: Bad Gateway")
	first, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil || first.Failure == nil || first.Failure.Stage != StagePR || !s.onRemote(first.Branch) {
		t.Fatalf("the first run should fail at the pull request with the branch pushed: %+v, %v", first, err)
	}
	if !strings.Contains(err.Error(), "--gate-again") {
		t.Errorf("the failure does not say how the run is taken up again: %v", err)
	}
	s.host.openErr = nil

	res, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil || res.Status != ticket.StatusInReview || len(s.host.opened) != 1 || s.session.launched != 1 {
		t.Fatalf("GateAgain: %+v, %v (%d pull requests, %d sessions)", res, err, len(s.host.opened), s.session.launched)
	}
	if !strings.Contains(s.host.opened[0].Body, "Added thing.txt.") {
		t.Errorf("the pull request lacks the summary of the session that made the commit:\n%s", s.host.opened[0].Body)
	}
}

// A gate-again asks the host for the pull request open for the branch as every
// run does, after its push and before its gate: of a round whose push failed
// it keeps the first run's, the mark left, and opens none. The round's record
// names that pull request, the one the host answered open before its claim
// (every plain failure end of a round names it), and the gate-again's push is
// leased on the commit the round continued, where origin holds the branch.
func TestAGateAgainOfARoundWhosePushFailedKeepsTheOpenPullRequest(t *testing.T) {
	t.Parallel()
	s := roundScratch(t, nil, "")
	tk, was := inReviewThenReady(t, s)
	s.set(tk.ID, func(x *ticket.Ticket) { x.LastReview = "2001" })
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "round.txt", "round\n"); s.host.ended = true }
	s.host.credErr = errors.New("minting a token: GitHub answered 503")
	round, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil || round.Failure == nil || round.Failure.Stage != StagePush || s.record(round.RunID).PRURL != was.PRURL {
		t.Fatalf("the round should fail at its push: %+v, %v", round, err)
	}
	s.host.credErr, s.host.ended = nil, false
	res, err := s.driver.GateAgain(t.Context(), tk.ID)
	got := s.read(tk.ID)
	if err != nil || res.Status != ticket.StatusInReview || res.PRURL != was.PRURL || len(s.host.opened) != 1 || got.LastReview != "2001" ||
		!commented(got, "run `"+res.RunID+"` keeps the pull request `"+was.PRURL+"`") {
		t.Errorf("the gate-again: %+v, %v; %d opened; the ticket %+v", res, err, len(s.host.opened), got)
	}
}

// A gate-again of a round whose push did not land, origin moved by a person
// after the gate-again's check and before its push, is refused at its push by
// the lease, origin keeping the person's commit, and names no gate-again.
func TestAGateAgainsPushIsLeasedPastItsCheck(t *testing.T) {
	t.Parallel()
	s := roundScratch(t, nil, "")
	tk, _, was := gateFailed(t, s, threeLines(t))
	s.ready(tk.ID)
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "round.txt", "round\n"); s.host.ended = true }
	s.host.credErr = errors.New("minting a token: GitHub answered 503")
	if round, err := s.driver.Run(t.Context(), tk.ID); err == nil || round.Failure == nil || round.Failure.Stage != StagePush {
		t.Fatalf("the round should fail at its push: %+v, %v", round, err)
	}
	s.host.credErr, s.host.ended = nil, false
	// Between the check of origin and the push: a person's commit on top.
	var moved string
	s.driver.Versions = func(context.Context) map[string]string {
		moved = s.onTop(was.Branch)
		return nil
	}
	again, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err == nil || again.Failure == nil || again.Failure.Stage != StagePush || !strings.Contains(again.Failure.Reason, "origin no longer holds "+was.Branch) ||
		strings.Contains(err.Error(), "--gate-again") || moved == "" || s.at("refs/heads/"+was.Branch) != moved || len(s.host.opened) != 0 {
		t.Errorf("the gate-again: %+v, %v; origin at %s, moved to %s", again, err, s.at("refs/heads/"+was.Branch), moved)
	}
}

// A gate-again refuses a last run whose record says pushed when origin holds
// no branch of the ticket, the branch deleted on the host since, saying so
// with the commit, the branch, and the pull request as the place to look, and
// pushes nothing back, records nothing, and opens nothing; a record that does
// not say pushed is taken up as before.
func TestAGateAgainAfterADeletedBranchPushesNothingBack(t *testing.T) {
	t.Parallel()
	for _, pushed := range []bool{true, false} {
		t.Run(fmt.Sprintf("pushed %v", pushed), func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			tk := s.ticket(goodBody)
			s.host.openErr = errors.New("GitHub answered 502: Bad Gateway")
			first, err := s.driver.Run(t.Context(), tk.ID)
			if err == nil || first.Failure == nil || first.Failure.Stage != StagePR || !s.onRemote(first.Branch) {
				t.Fatalf("the first run should fail at the pull request with the branch pushed: %+v, %v", first, err)
			}
			s.host.openErr = nil
			verified := s.record(first.RunID).VerifiedCommit
			testutil.Git(t, s.seed, "push", "-q", "origin", "--delete", first.Branch)
			if !pushed {
				rewriteKept(t, s, first.RunID, func(r *ticket.RunRecord) { r.Pushed = false })
			}
			before, runs, commits := s.read(tk.ID), len(s.runs()), len(s.transitions())
			res, err := s.driver.GateAgain(t.Context(), tk.ID)
			if !pushed {
				if err != nil || res.Status != ticket.StatusInReview || !s.onRemote(first.Branch) || len(s.host.opened) != 1 {
					t.Errorf("a record that does not say pushed: %+v, %v; %d opened", res, err, len(s.host.opened))
				}
				return
			}
			want := "its last run, " + first.RunID + ", pushed commit " + shortCommit(verified) + " to " + first.Branch + ", and origin holds no branch of the ticket now: the branch was deleted on the code host since, a person's act"
			if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "Look at the branch's pull request on the code host; `saasy ticket update "+tk.ID+" --status ready` runs the ticket anew on a new branch") {
				t.Fatalf("want a refusal holding %q, got %v", want, err)
			}
			after := s.read(tk.ID)
			if res.RunID != "" || s.onRemote(first.Branch) || len(s.host.opened) != 0 || after.Version != before.Version || len(s.runs()) != runs || len(s.transitions()) != commits {
				t.Errorf("the refusal changed something: %+v; on origin %v, %d opened, the ticket at version %d (was %d)", res, s.onRemote(first.Branch), len(s.host.opened), after.Version, before.Version)
			}
		})
	}
}

// A gate-again of a round whose push failed, its branch deleted at origin
// since, is refused, the round's record naming the commit it continued, and
// origin holds no branch after it; and a gate-again whose claim found origin
// at the verified commit says pushed from its claim's write, so that, killed
// before its push and its branch deleted since, the next gate-again is refused
// too. A first run's whose push never landed is taken up as before
// (TestAGateAgainAfterADeletedBranchPushesNothingBack, pushed false).
func TestAGateAgainIsRefusedWhereTheBranchWasAtOriginAndIsGone(t *testing.T) {
	t.Parallel()
	refused := func(t *testing.T, s *scratch, tk *ticket.Ticket, branch, want string) {
		t.Helper()
		before, runs := s.read(tk.ID), len(s.runs())
		res, err := s.driver.GateAgain(t.Context(), tk.ID)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "origin holds no branch of the ticket now") || res.RunID != "" ||
			s.onRemote(branch) || s.read(tk.ID).Version != before.Version || len(s.runs()) != runs {
			t.Errorf("want a refusal holding %q: %+v, %v; the branch on origin %v", want, res, err, s.onRemote(branch))
		}
	}
	t.Run("a round whose push failed", func(t *testing.T) {
		t.Parallel()
		s := roundScratch(t, nil, "")
		tk, _, was := gateFailed(t, s, threeLines(t))
		s.ready(tk.ID)
		s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "round.txt", "round\n"); s.host.ended = true }
		s.host.credErr = errors.New("minting a token: GitHub answered 503")
		round, err := s.driver.Run(t.Context(), tk.ID)
		if err == nil || round.Failure == nil || round.Failure.Stage != StagePush || s.record(round.RunID).Pushed {
			t.Fatalf("the round should fail at its push: %+v, %v", round, err)
		}
		s.host.credErr, s.host.ended = nil, false
		testutil.Git(t, s.seed, "push", "-q", "origin", "--delete", was.Branch)
		refused(t, s, tk, was.Branch, "its last run, "+round.RunID+", continued "+was.Branch+" at commit "+shortCommit(was.VerifiedCommit)+", where origin held it at the round's claim")
	})
	t.Run("a gate-again killed before its push", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		s.host.openErr = errors.New("GitHub answered 502: Bad Gateway")
		first, err := s.driver.Run(t.Context(), tk.ID)
		if err == nil || first.Failure == nil || first.Failure.Stage != StagePR || !s.onRemote(first.Branch) {
			t.Fatalf("the first run should fail at the pull request with the branch pushed: %+v, %v", first, err)
		}
		// The gate-again's copy of its record as its claim wrote it, which one
		// killed before its push leaves.
		var claimed *ticket.RunRecord
		s.driver.Announce = func(id string) {
			if claimed, err = kept(s.p, id); err != nil {
				t.Error(err)
			}
		}
		again, err := s.driver.GateAgain(t.Context(), tk.ID)
		s.driver.Announce = nil
		if err == nil || again.Failure == nil || again.Failure.Stage != StagePR || claimed == nil || !claimed.Pushed || claimed.Status != ticket.StatusVerifying {
			t.Fatalf("the gate-again: %+v, %v; its claim's copy %+v", again, err, claimed)
		}
		rewriteKept(t, s, again.RunID, func(r *ticket.RunRecord) { *r = *claimed })
		testutil.Git(t, s.seed, "push", "-q", "origin", "--delete", first.Branch)
		refused(t, s, tk, first.Branch, "its last run, "+again.RunID+", pushed commit ")
	})
}

// A review round failed at its gate on the open pull request names it on its
// record, and a gate-again takes it up as a failed run, keeping that pull
// request, its record carrying the round's claimed_from, and asks the review
// the mark names again of its author; a sent-back record, which names its pull
// request too, is still refused.
func TestAGateAgainTakesUpARoundFailedOnItsPullRequest(t *testing.T) {
	t.Parallel()
	s := roundScratch(t, nil, "")
	tk, was := inReviewThenReady(t, s)
	s.host.reviews = &codehost.ReviewList{Reviews: []codehost.Review{{ID: "2001", Author: "reviewer", Standing: true, Verdict: codehost.VerdictChangesRequested, Body: "More lines."}}}
	s.set(tk.ID, func(x *ticket.Ticket) {
		x.Status, x.LastReview, x.Limits = ticket.StatusChangesRequested, "2001", &config.Limits{MaxDiffLines: 2}
	})
	s.session.work = threeLines(t)
	round, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil || round.Failure == nil || round.Failure.Stage != StageGate || s.record(round.RunID).PRURL != was.PRURL {
		t.Fatalf("the round should fail at its gate on the pull request: %+v, %v", round, err)
	}
	s.setLimit(tk.ID, 10)
	res, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil || res.Status != ticket.StatusInReview || res.PRURL != was.PRURL || len(s.host.opened) != 1 || !slices.Equal(s.host.requested, []string{"7: reviewer"}) ||
		!commented(s.read(tk.ID), "Review 2001 by reviewer is requested again.") {
		t.Fatalf("the gate-again: %+v, %v; %d opened, requested %v", res, err, len(s.host.opened), s.host.requested)
	}
	if rec := s.record(res.RunID); rec.ClaimedFrom != ticket.StatusChangesRequested || rec.Round != 1 || rec.Continues != round.RunID || rec.PRURL != was.PRURL {
		t.Errorf("the gate-again's record: %+v", rec)
	}

	s = roundScratch(t, nil, "")
	tk, was = inReviewThenReady(t, s)
	s.session.work, s.session.result = nil, vendorCut
	if sent, err := s.driver.Run(t.Context(), tk.ID); err == nil || sent.Status != ticket.StatusReady || s.record(sent.RunID).PRURL != was.PRURL {
		t.Fatalf("the round should be sent back: %+v, %v", sent, err)
	}
	s.set(tk.ID, func(x *ticket.Ticket) { x.Status = ticket.StatusFailed })
	if _, err := s.driver.GateAgain(t.Context(), tk.ID); err == nil || !strings.Contains(err.Error(), "committed nothing and returned the ticket to the status its claim took it from") {
		t.Errorf("a sent-back record: %v", err)
	}
}

// `run --gate-again --unattended`, the daemon's retry of a run that failed at
// its pull request: the run's ID is said once the failed ticket is moved to
// verifying, and not before; a refused one says none. Its move is pushed as a
// claim is (ticket's TestAnUnattendedGateAgainsMoveIsPushedAsAClaimIs); these
// records have no remote, so it is a commit.
func TestAnUnattendedGateAgainSaysItsRunIDOnceItTookTheTicketUp(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.host.openErr = errors.New("GitHub answered 502: Bad Gateway")
	if first, err := s.driver.Run(t.Context(), tk.ID); err == nil || first.Failure == nil || first.Failure.Stage != StagePR {
		t.Fatalf("the first run should fail at the pull request: %+v, %v", first, err)
	}
	s.host.openErr = nil
	var announced []string
	s.driver.Unattended = true
	s.driver.Announce = func(runID string) {
		if got := s.read(tk.ID); got.Status != ticket.StatusVerifying {
			t.Errorf("announced with the ticket %s, want verifying", got.Status)
		}
		announced = append(announced, runID)
	}
	res, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil || res.Status != ticket.StatusInReview || len(s.host.opened) != 1 || s.session.launched != 1 {
		t.Fatalf("GateAgain: %+v, %v", res, err)
	}
	if len(announced) != 1 || announced[0] != res.RunID {
		t.Errorf("announced %v; the run was %s", announced, res.RunID)
	}
	announced = nil
	if _, err := s.driver.GateAgain(t.Context(), tk.ID); err == nil || len(announced) != 0 {
		t.Errorf("a refused unattended gate-again: %v, announced %v", err, announced)
	}
}

// A commit that fails the gate again leaves the ticket failed again, with a
// record of its own, and can be taken up once more: the run it continues is
// always the one whose session made the commit. The session's clone goes once
// the gate-again finds its commit at origin, though the commit has no pull
// request yet.
func TestGateAgainFailsAndIsTakenUpAgainLikeAnyRun(t *testing.T) {
	t.Parallel()
	s, tk, first := failedAtTheGate(t)

	second, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err == nil || !strings.Contains(err.Error(), "failed at gate") || !strings.Contains(err.Error(), gate.CheckDiffSize) {
		t.Fatalf("with the limit as it was, the gate fails again: %v", err)
	}
	if second.Status != ticket.StatusFailed || second.Continues != first.RunID || s.read(tk.ID).Status != ticket.StatusFailed {
		t.Errorf("result = %+v", second)
	}
	if rec, err := s.svc.Store.ReadRun(second.RunID); err != nil || rec.Status != ticket.StatusFailed || rec.Continues != first.RunID || rec.Failure.Stage != StageGate {
		t.Errorf("the second run's record: %+v, %v", rec, err)
	}
	if isDir(first.Clone) || second.Clone != "" {
		t.Error("the session's clone is kept though its commit is at origin")
	}

	s.setLimit(tk.ID, 10)
	third, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil || third.Status != ticket.StatusInReview || third.Continues != first.RunID || s.session.launched != 1 {
		t.Fatalf("the third run: %+v, %v", third, err)
	}
	if !strings.Contains(s.host.opened[0].Body, "Session: run "+first.RunID) || !strings.Contains(s.host.opened[0].Body, "Added thing.txt.") {
		t.Errorf("the pull request names another session than the one that made the commit:\n%s", s.host.opened[0].Body)
	}
}

// Whatever stops a commit from being taken up again is a refusal: nothing is
// recorded, the ticket stays as it was, and nothing is pushed.
func TestGateAgainIsRefusedWhenThereIsNothingItMayJudge(t *testing.T) {
	t.Parallel()
	type setup func(t *testing.T, s *scratch, tk *ticket.Ticket, first Result)
	failed := func(change setup) func(t *testing.T) (*scratch, *ticket.Ticket) {
		return func(t *testing.T) (*scratch, *ticket.Ticket) {
			s, tk, first := failedAtTheGate(t)
			s.setLimit(tk.ID, 10)
			change(t, s, tk, first)
			return s, tk
		}
	}
	checkout := func(s *scratch) string { return s.p.Checkout("proj", "remote") }
	for _, c := range []struct {
		name  string
		start func(t *testing.T) (*scratch, *ticket.Ticket)
		want  string
	}{
		{"a ticket that was never run", func(t *testing.T) (*scratch, *ticket.Ticket) {
			s := newScratch(t, nil)
			return s, s.ticket(goodBody)
		}, "it is ready"},
		{"a run that failed before it had a commit", func(t *testing.T) (*scratch, *ticket.Ticket) {
			s := newScratch(t, nil)
			tk := s.ticket(goodBody)
			s.session.work = nil
			if _, err := s.driver.Run(t.Context(), tk.ID); err == nil {
				t.Fatal("the run should fail at collect")
			}
			return s, tk
		}, "with no commit of it verified"},
		{"a run that found a secret in its branch", func(t *testing.T) (*scratch, *ticket.Ticket) {
			s := newScratch(t, nil)
			tk := s.ticket(goodBody)
			s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "dev.env", "LOGIN="+testLogin+"\n") }
			if res, err := s.driver.Run(t.Context(), tk.ID); err == nil || res.Failure.Stage != StageScan {
				t.Fatalf("the run should fail at the secret scan: %+v, %v", res, err)
			}
			return s, tk
		}, "found a secret in its branch"},
		{"another key than the session held", failed(func(t *testing.T, s *scratch, _ *ticket.Ticket, _ Result) {
			s.driver.Secrets.Login = tokenPrefix + "api03-another-api-key-9876543210"
		}), "builder api's account claude is not on the login the session of run"},
		{"a first run that left no mark of its key", failed(func(t *testing.T, s *scratch, _ *ticket.Ticket, first Result) {
			if err := os.Remove(filepath.Join(first.RunDir, loginMarkFile)); err != nil {
				t.Fatal(err)
			}
		}), "left no mark of the login its session held, a key or a subscription account"},
		{"a verified commit the checkout no longer holds", failed(func(t *testing.T, s *scratch, _ *ticket.Ticket, first Result) {
			testutil.Git(t, checkout(s), "update-ref", "-d", "refs/saasy/verified/"+first.Branch)
		}), "is not one the daemon's checkout holds as verified"},
		{"a verified ref moved to another commit", failed(func(t *testing.T, s *scratch, _ *ticket.Ticket, first Result) {
			base := testutil.GitOut(t, checkout(s), "rev-parse", "refs/remotes/origin/main")
			testutil.Git(t, checkout(s), "update-ref", "refs/saasy/verified/"+first.Branch, base)
		}), "is not one the daemon's checkout holds as verified"},
		{"a branch of the ticket on origin at another commit", failed(func(t *testing.T, s *scratch, _ *ticket.Ticket, first Result) {
			// Forced: the first run pushed the branch before its gate failed.
			testutil.Git(t, s.seed, "push", "-q", "origin", "+HEAD:refs/heads/"+first.Branch)
		}), "origin holds"},
		{"a paused builder", failed(func(t *testing.T, s *scratch, _ *ticket.Ticket, _ Result) {
			if err := SetPause(s.p, "proj", Pause{Builder: "api", Reason: "working in the repo by hand", By: "mayor"}); err != nil {
				t.Fatal(err)
			}
		}), "is paused"},
		{"a run this machine keeps no record of", failed(func(t *testing.T, s *scratch, _ *ticket.Ticket, first Result) {
			if err := os.Remove(filepath.Join(first.RunDir, localRecordFile)); err != nil {
				t.Fatal(err)
			}
		}), "this machine keeps no record of a run of it"},
		// Another machine's run of the ticket, told with no clock: its record
		// stands earlier than this machine's by its own time, and still
		// counts.
		{"a run of the ticket another machine has not ended", failed(func(t *testing.T, s *scratch, tk *ticket.Ticket, first Result) {
			was, err := s.svc.Store.ReadRun(first.RunID)
			if err != nil {
				t.Fatal(err)
			}
			other := *was
			other.RunID, other.Machine, other.StartedAt = "11111111-2222-4333-8444-555555555555", "another-machine.local", was.StartedAt.Add(-time.Hour)
			other.Status, other.Failure, other.EndedAt = ticket.StatusVerifying, nil, nil
			if err := s.svc.WriteRun(t.Context(), &other); err != nil {
				t.Fatal(err)
			}
		}), "made on another-machine.local, 11111111-2222-4333-8444-555555555555, that has not ended"},
		{"a ticket another machine's run wrote on last", failed(func(t *testing.T, s *scratch, tk *ticket.Ticket, first Result) {
			was, err := s.svc.Store.ReadRun(first.RunID)
			if err != nil {
				t.Fatal(err)
			}
			other := *was
			other.RunID, other.Machine, other.StartedAt = "11111111-2222-4333-8444-555555555555", "another-machine.local", was.StartedAt.Add(-time.Hour)
			if err := s.svc.WriteRun(t.Context(), &other); err != nil {
				t.Fatal(err)
			}
			if _, err := s.svc.As(config.ActorSaasy, other.RunID).Comment(t.Context(), tk.ID, "Run "+other.RunID+" failed at gate on another-machine.local: the diff is over its limit"); err != nil {
				t.Fatal(err)
			}
		}), "the last run to write on it, 11111111-2222-4333-8444-555555555555, was made on another-machine.local"},
		{"a mark of the token that is a link", failed(func(t *testing.T, s *scratch, _ *ticket.Ticket, first Result) {
			mark := filepath.Join(first.RunDir, loginMarkFile)
			if err := os.Rename(mark, mark+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(mark+".real", mark); err != nil {
				t.Fatal(err)
			}
		}), "mark of its login: "},
		{"another run of the ticket going", failed(func(t *testing.T, s *scratch, tk *ticket.Ticket, _ Result) {
			release, err := acquireTicketLock(s.p, "proj", tk.ID, "some-other-run", false)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
		}), "run some-other-run"},
		{"a branch of the ticket on origin under another name", failed(func(t *testing.T, s *scratch, tk *ticket.Ticket, first Result) {
			testutil.Git(t, s.p.Checkout("proj", "remote"), "push", "-q", "origin", "refs/saasy/verified/"+first.Branch+":refs/heads/agent/api/"+tk.ID+"-an-earlier-title")
		}), "origin holds"},
		{"an interrupt before anything changed", failed(func(t *testing.T, s *scratch, _ *ticket.Ticket, _ Result) {
			s.cancel()
		}), ""},
		{"a run that opened its pull request and could not move the ticket", failed(func(t *testing.T, s *scratch, _ *ticket.Ticket, first Result) {
			rewriteKept(t, s, first.RunID, func(r *ticket.RunRecord) {
				r.Status, r.Failure, r.PRURL = ticket.StatusVerifying, nil, scratchPR
			})
		}), "opened a pull request"},
		// A record with no session_end and a run it continues had no session
		// of its own (hadSession), and here names itself, which had none
		// either.
		{"a run that names a run with no session as the one it continues", failed(func(t *testing.T, s *scratch, _ *ticket.Ticket, first Result) {
			rewriteKept(t, s, first.RunID, func(r *ticket.RunRecord) { r.Continues, r.SessionEnd = first.RunID, "" })
		}), "with a session of its own"},
		{"a code host that refuses the token", failed(func(t *testing.T, s *scratch, _ *ticket.Ticket, _ Result) {
			s.host.accessErr = errors.New("GitHub answered 401: Bad credentials")
		}), "Bad credentials"},
		{"a pin that does not hold", failed(func(t *testing.T, s *scratch, _ *ticket.Ticket, _ Result) {
			s.driver.Pin = &config.Pin{}
			s.driver.VerifyPin = func(config.Pin) error {
				return errors.New("the pinned sandbox runtime is not the file that was pinned")
			}
		}), "is not the file that was pinned"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, tk := c.start(t)
			before, runs, commits, sessions := s.read(tk.ID), len(s.runs()), len(s.transitions()), s.session.launched

			res, err := s.driver.GateAgain(s.ctx, tk.ID)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want a refusal holding %q, got %v", c.want, err)
			}
			if res.Status != "" || res.RunID != "" {
				t.Errorf("a refusal is no run: %+v", res)
			}
			after := s.read(tk.ID)
			if after.Status != before.Status || len(after.Comments) != len(before.Comments) || len(s.runs()) != runs || len(s.transitions()) != commits {
				t.Errorf("the refusal wrote to the records: ticket %s with %d comments, %d runs, %d commits", after.Status, len(after.Comments), len(s.runs()), len(s.transitions()))
			}
			if len(s.host.opened) != 0 || s.session.launched != sessions {
				t.Error("a refusal opens no pull request and starts no session")
			}
		})
	}
}

// failedAtCollect runs a ticket that fails at the gate, and plants in this
// machine's copy of its record a failure at collect in its place, with cause,
// and with the verified commit or without it: what a run leaves when its move
// to verifying was not written, or its bound passed just after collect.
func failedAtCollect(t *testing.T, cause string, verified bool) (*scratch, *ticket.Ticket, Result, *ticket.RunRecord) {
	t.Helper()
	s, tk, first := failedAtTheGate(t)
	s.setLimit(tk.ID, 10)
	// A run that failed at collect pushed nothing.
	testutil.Git(t, s.seed, "push", "-q", "origin", "--delete", first.Branch)
	rewriteKept(t, s, first.RunID, func(r *ticket.RunRecord) {
		r.Failure = &ticket.RunFailure{Stage: StageCollect, Reason: "the ticket could not be moved to verifying", Cause: cause}
		r.Gate, r.GateNotes, r.DiffLines, r.Pushed = []ticket.GateResult{}, nil, 0, false
		if !verified {
			r.VerifiedCommit = ""
		}
	})
	planted, err := kept(s.p, first.RunID)
	if err != nil || planted.Failure.Stage != StageCollect || planted.Failure.Cause != cause || (planted.VerifiedCommit != "") != verified {
		t.Fatalf("the planted record: %+v, %v", planted, err)
	}
	return s, tk, first, planted
}

// A last run that failed at collect after verifying its commit is taken up
// whatever the failure's cause, as a run cut off while verifying is: no new
// session, the commit held to the checkout's verified ref, and the gate, the
// scan, the push, and the pull request run whole.
func TestGateAgainTakesUpACollectFailureWithAVerifiedCommit(t *testing.T) {
	t.Parallel()
	for name, cause := range map[string]string{
		"interrupted":                ticket.CauseInterrupt,
		"at the run's time limit":    ticket.CauseTimeLimit,
		"its move to verifying lost": "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, tk, first, planted := failedAtCollect(t, cause, true)
			commits := len(s.transitions())

			res, err := s.driver.GateAgain(t.Context(), tk.ID)
			if err != nil || res.Status != ticket.StatusInReview || res.Continues != first.RunID {
				t.Fatalf("GateAgain: %+v, %v", res, err)
			}
			if s.session.launched != 1 {
				t.Errorf("%d sessions were started; a commit judged again needs none", s.session.launched)
			}
			// The gate judged the commit: three lines of diff under the limit
			// of ten.
			rec, err := s.svc.Store.ReadRun(res.RunID)
			if err != nil || rec.VerifiedCommit != planted.VerifiedCommit || rec.Continues != first.RunID || rec.DiffLines != 3 || len(rec.Gate) == 0 {
				t.Fatalf("the new run's record: %+v, %v", rec, err)
			}
			if subjects := s.transitions(); len(subjects) != commits+2 || !strings.HasSuffix(subjects[commits], " verifying") || !strings.HasSuffix(subjects[commits+1], " in_review") {
				t.Errorf("saasy's commits: %q", subjects)
			}
			if got := testutil.GitOut(t, s.remote, "rev-parse", "refs/heads/"+first.Branch); got != planted.VerifiedCommit || len(s.host.opened) != 1 {
				t.Errorf("origin holds %s at %s, want %s; %d pull requests", first.Branch, got, planted.VerifiedCommit, len(s.host.opened))
			}
		})
	}
}

// A last run that failed at collect before any commit was verified is still
// refused, saying no commit of it was verified, and nothing is recorded.
func TestGateAgainRefusesACollectFailureWithNoVerifiedCommit(t *testing.T) {
	t.Parallel()
	s, tk, first, _ := failedAtCollect(t, ticket.CauseInterrupt, false)
	before, runs, commits, sessions := s.read(tk.ID), len(s.runs()), len(s.transitions()), s.session.launched

	res, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err == nil || !strings.Contains(err.Error(), "its last run, "+first.RunID+", failed at collect, with no commit of it verified, so there is nothing to judge again") {
		t.Fatalf("want the refusal of a run with nothing to judge, got %v", err)
	}
	after := s.read(tk.ID)
	if res.RunID != "" || after.Status != before.Status || len(after.Comments) != len(before.Comments) || len(s.runs()) != runs || len(s.transitions()) != commits {
		t.Errorf("the refusal wrote to the records: %+v, ticket %s", res, after.Status)
	}
	if len(s.host.opened) != 0 || s.session.launched != sessions || s.onRemote(first.Branch) {
		t.Error("a refusal pushes nothing, opens no pull request, and starts no session")
	}
}

// ending is a session's end that commits the work first, as result says.
func ending(outcome string) func(runner.RunSpec) (runner.RunResult, error) {
	return func(spec runner.RunSpec) (runner.RunResult, error) {
		r := goodResult(spec)
		r.Failed, r.Outcome = true, outcome
		return r, nil
	}
}

// pastItsBound is a session the run's bound ended: the run's context ended
// with the time limit's cause, as its deadline ends it, and the session
// cancelled by it.
func pastItsBound(stop context.CancelCauseFunc) func(runner.RunSpec) (runner.RunResult, error) {
	return func(spec runner.RunSpec) (runner.RunResult, error) {
		stop(&TimeLimitError{Limit: config.Duration(3 * time.Hour)})
		return runner.RunResult{SessionID: spec.RunID, Duration: time.Second, Stopped: true, ExitStatus: -1, End: runner.EndCancelled},
			errors.New("claude code session " + spec.RunID + " was cancelled; its output so far is in " + spec.RunDir)
	}
}

// endedBlocked runs a new ticket of s, under ctx, whose session commits its
// work and then ends as result says, and returns the ticket and the run, which
// ended blocked with its commit verified and pushed.
func endedBlocked(t *testing.T, s *scratch, ctx context.Context, result func(runner.RunSpec) (runner.RunResult, error)) (*ticket.Ticket, Result) {
	t.Helper()
	tk := s.ticket(goodBody)
	s.session.result = result
	first, err := s.driver.Run(ctx, tk.ID)
	s.session.result = nil
	rec, rerr := kept(s.p, first.RunID)
	if err == nil || first.Status != ticket.StatusBlocked || rerr != nil || rec.Status != ticket.StatusBlocked || !rec.Pushed || s.at("refs/heads/"+first.Branch) != rec.VerifiedCommit {
		t.Fatalf("the run should end blocked, pushed: %+v, %v; this machine's copy %+v, %v", first, err, rec, rerr)
	}
	return tk, first
}

// A run that ended blocked at its session's budget, turns, or own time limit,
// or at the run's bound, its commit verified and pushed, is taken up by a
// person's gate-again, under Claude Code and, at the budget and the session's
// own time limit, under Codex: its blocked
// comment names the gate-again, no session is started and nothing pushed
// again, the gate runs whole, and the ticket moves from blocked to verifying,
// then to in_review, or to failed where the gate fails the commit; the record
// continues the capped run, and the pull request says how its session ended.
func TestAGateAgainTakesUpARunThatEndedBlockedAtACap(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, codex, ended string
		result             func(stop context.CancelCauseFunc) func(runner.RunSpec) (runner.RunResult, error)
		fails              bool
	}{
		{"the budget", "", "cap (error_max_budget_usd)", func(context.CancelCauseFunc) func(runner.RunSpec) (runner.RunResult, error) {
			return ending("error_max_budget_usd")
		}, false},
		{"the turns", "", "cap (error_max_turns)", func(context.CancelCauseFunc) func(runner.RunSpec) (runner.RunResult, error) {
			return ending("error_max_turns")
		}, false},
		{"the run's bound", "", ticket.SessionTimeLimit, pastItsBound, false},
		{"the session's own time limit", "", ticket.SessionOwnTimeLimit, func(context.CancelCauseFunc) func(runner.RunSpec) (runner.RunResult, error) {
			return atItsOwnTimeLimit
		}, false},
		{"the budget under Codex", config.VendorCodex, "cap (error_max_budget_usd)", func(context.CancelCauseFunc) func(runner.RunSpec) (runner.RunResult, error) {
			return ending("error_max_budget_usd")
		}, false},
		{"the session's own time limit under Codex", config.VendorCodex, ticket.SessionOwnTimeLimit, func(context.CancelCauseFunc) func(runner.RunSpec) (runner.RunResult, error) {
			return atItsOwnTimeLimit
		}, false},
		{"the budget, its commit failed by the gate", "", "cap (error_max_budget_usd)", func(context.CancelCauseFunc) func(runner.RunSpec) (runner.RunResult, error) {
			return ending("error_max_budget_usd")
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			if c.codex != "" {
				codexBuilder(t, s)
			}
			if c.fails {
				s.session.work = threeLines(t)
			}
			ctx, stop := context.WithCancelCause(t.Context())
			defer stop(nil)
			tk, first := endedBlocked(t, s, ctx, c.result(stop))
			was := s.record(first.RunID)
			if sessionEnded(was) != c.ended {
				t.Fatalf("the capped run's end: %s", sessionEnded(was))
			}
			if !commented(s.read(tk.ID), "`saasy run "+tk.ID+" --gate-again` judges the commit "+shortCommit(was.VerifiedCommit)+" as it stands") {
				t.Errorf("the blocked comment names no gate-again: %+v", s.read(tk.ID).Comments)
			}
			if c.fails {
				s.setLimit(tk.ID, 2)
			}
			commits := len(s.transitions())
			var said []string
			s.driver.Say = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }

			res, err := s.driver.GateAgain(t.Context(), tk.ID)
			want, end := ticket.StatusInReview, " in_review"
			if c.fails {
				want, end = ticket.StatusFailed, " failed"
			}
			if (err == nil) == c.fails || res.Status != want || res.Continues != first.RunID || s.session.launched != 1 || s.read(tk.ID).Status != want {
				t.Fatalf("the gate-again: %+v, %v; %d sessions", res, err, s.session.launched)
			}
			rec := s.record(res.RunID)
			if rec.Continues != first.RunID || rec.VerifiedCommit != was.VerifiedCommit || rec.Branch != was.Branch || rec.BaseCommit != was.BaseCommit || !rec.Pushed || len(rec.Gate) == 0 || rec.Harness != was.Harness {
				t.Errorf("the gate-again's record: %+v", rec)
			}
			if subjects := s.transitions(); len(subjects) != commits+2 || !strings.HasSuffix(subjects[commits], " verifying") || !strings.HasSuffix(subjects[commits+1], end) {
				t.Errorf("saasy's commits: %q", subjects)
			}
			if s.at("refs/heads/"+first.Branch) != was.VerifiedCommit || !slices.ContainsFunc(said, func(line string) bool { return strings.HasSuffix(line, " already; nothing is pushed") }) {
				t.Errorf("origin at %s, the verified commit %s; said %q", s.at("refs/heads/"+first.Branch), was.VerifiedCommit, said)
			}
			if !commented(s.read(tk.ID), "Run "+res.RunID+" takes up the commit "+shortCommit(was.VerifiedCommit)+" that run "+first.RunID+" verified and pushed before it ended blocked: ") {
				t.Errorf("the ticket does not say the commit was taken up: %+v", s.read(tk.ID).Comments)
			}
			if c.fails {
				if res.Failure == nil || res.Failure.Stage != StageGate || len(s.host.opened) != 0 {
					t.Errorf("the gate's failure: %+v; %d opened", res.Failure, len(s.host.opened))
				}
				return
			}
			if len(s.host.opened) != 1 || !strings.Contains(s.host.opened[0].Body, "- the session that made the commit ended `"+c.ended+"`, not in success") {
				t.Errorf("the pull requests: %+v", s.host.opened)
			}
		})
	}
}

// stoppedBy is a session the launcher stopped as it says a stop for breaking
// the run's rules (session_end stopped): by its watch, or, as a launcher said
// it before the session's own time limit was recorded apart, at that limit.
func stoppedBy(said string) func(runner.RunSpec) (runner.RunResult, error) {
	return func(spec runner.RunSpec) (runner.RunResult, error) {
		return runner.RunResult{SessionID: spec.RunID, Duration: time.Second, Stopped: true, Failed: true, ExitStatus: -1, End: runner.EndStopped},
			errors.New("claude code session " + spec.RunID + said)
	}
}

// atItsOwnTimeLimit is a session its own time limit stopped, as the launcher
// says it (session_end session_time_limit).
func atItsOwnTimeLimit(spec runner.RunSpec) (runner.RunResult, error) {
	return runner.RunResult{SessionID: spec.RunID, Duration: time.Second, Stopped: true, Failed: true, ExitStatus: -1, End: runner.EndSessionLimit},
		errors.New("claude code session " + spec.RunID + " was stopped at its 30m0s time limit; its output so far is in " + spec.RunDir)
}

// A gate-again refuses what it does not take up of a blocked ticket, or of a
// run that reached a cap, saying why and the way on, and records, moves,
// pushes, and opens nothing: a run that ended blocked on its Builder's
// declared outcome, at its structured output's retries, or recorded stopped,
// by the launcher's watch, or at its session's own time limit as a record
// written before that end was recorded apart says it; the write in a round's
// claim's place at the limit on its runs, and at the Chief's approval; a
// capped run whose ticket a later run's comment names, and one whose record
// does not say pushed; a blocked ticket whose last run on this machine is no
// blocked run; a capped run whose login's mark is not the Builder's login
// now; and, as before, a run whose cap end failed at the secret scan.
func TestAGateAgainRefusesABlockedRunItDoesNotTakeUp(t *testing.T) {
	t.Parallel()
	ready := func(id string) string {
		return "`saasy ticket update " + id + " --status ready` continues the branch with a new session"
	}
	took := "a gate-again takes up a blocked run only where it ended " + CapEnds()
	aStop := "ended blocked when its session was stopped for breaking the run's rules, or, in a record written before a session's own time limit was recorded apart as session_time_limit, at its own time limit too"
	budget := ending("error_max_budget_usd")
	for _, c := range []struct {
		name  string
		start func(t *testing.T, s *scratch) *ticket.Ticket
		want  func(id string) []string
	}{
		{"a declared end", func(t *testing.T, s *scratch) *ticket.Ticket {
			work := goodWork(t)
			s.session.work = func(spec runner.RunSpec) {
				work(spec)
				bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonCannotComplete, "detail": "the spec is wrong"})
			}
			tk, _ := endedBlocked(t, s, t.Context(), nil)
			return tk
		}, func(id string) []string {
			return []string{"ended blocked on the outcome its Builder declared (cannot-complete)", took, ready(id)}
		}},
		{"the structured output's retries", func(t *testing.T, s *scratch) *ticket.Ticket {
			tk, _ := endedBlocked(t, s, t.Context(), ending("error_max_structured_output_retries"))
			return tk
		}, func(id string) []string {
			return []string{"ended blocked when its session reached a cap (error_max_structured_output_retries) on its output's form", took, ready(id)}
		}},
		{"the session's own time limit, recorded stopped as before it was apart", func(t *testing.T, s *scratch) *ticket.Ticket {
			tk, _ := endedBlocked(t, s, t.Context(), stoppedBy(" was stopped at its 30m0s time limit; its output so far is in the run directory"))
			return tk
		}, func(id string) []string {
			return []string{aStop, took, ready(id)}
		}},
		{"the launcher's watch", func(t *testing.T, s *scratch) *ticket.Ticket {
			tk, _ := endedBlocked(t, s, t.Context(), stoppedBy(": the launcher's watch stopped the session: it ran a tool outside the run's rules"))
			return tk
		}, func(id string) []string {
			return []string{aStop, took, ready(id)}
		}},
		{"a round blocked at the limit on its runs", func(t *testing.T, s *scratch) *ticket.Ticket {
			tk, _ := endedBlocked(t, s, t.Context(), budget)
			s.ready(tk.ID)
			s.set(tk.ID, func(x *ticket.Ticket) { x.RoundRuns = 3 })
			if res, err := s.driver.Run(t.Context(), tk.ID); err == nil || !res.AtLimit || s.read(tk.ID).Status != ticket.StatusBlocked {
				t.Fatalf("the round should be blocked at the limit on its runs: %+v, %v", res, err)
			}
			return tk
		}, func(id string) []string {
			return []string{"wrote the ticket blocked in place of its claim, the runs of its round at their limit (runs_per_round)", "`saasy ticket update " + id + " --status ready` starts the count again"}
		}},
		{"a round waiting for the Chief's approval", func(t *testing.T, s *scratch) *ticket.Ticket {
			tk, _ := endedBlocked(t, s, t.Context(), budget)
			s.ready(tk.ID)
			s.set(tk.ID, func(x *ticket.Ticket) { x.Rounds = 3 })
			if res, err := s.driver.Run(t.Context(), tk.ID); err == nil || !res.Waits || s.read(tk.ID).Status != ticket.StatusBlocked {
				t.Fatalf("the round should wait for the Chief's approval: %+v, %v", res, err)
			}
			return tk
		}, func(id string) []string {
			return []string{"it waits for the Chief's approval of its round 3", "`saasy ticket approve " + id + "` lets the round go on, or `saasy ticket close " + id + "` ends it"}
		}},
		{"a capped run a later run's comment follows", func(t *testing.T, s *scratch) *ticket.Ticket {
			tk, _ := endedBlocked(t, s, t.Context(), budget)
			if _, err := s.svc.As(config.ActorSaasy, "11111111-2222-4333-8444-555555555555").Comment(t.Context(), tk.ID, "Run 11111111-2222-4333-8444-555555555555 started no session."); err != nil {
				t.Fatal(err)
			}
			return tk
		}, func(id string) []string {
			return []string{"the ticket's latest run comment names 11111111-2222-4333-8444-555555555555, not that run", ready(id)}
		}},
		{"a capped run whose record does not say pushed", func(t *testing.T, s *scratch) *ticket.Ticket {
			tk, first := endedBlocked(t, s, t.Context(), budget)
			rewriteKept(t, s, first.RunID, func(r *ticket.RunRecord) { r.Pushed = false })
			return tk
		}, func(id string) []string {
			return []string{"stands blocked, its session's end cap (error_max_budget_usd) and its commit ", ", not pushed, and " + took, ready(id)}
		}},
		{"a blocked ticket whose last run on this machine failed", func(t *testing.T, s *scratch) *ticket.Ticket {
			tk, first := endedBlocked(t, s, t.Context(), budget)
			rewriteKept(t, s, first.RunID, func(r *ticket.RunRecord) {
				r.Status, r.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: StageGate, Reason: "the gate failed diff-size"}
			})
			return tk
		}, func(id string) []string {
			return []string{"it is blocked, and its last run on this machine, ", "stands at failed: a gate-again takes up a blocked ticket only where its last run ended blocked " + CapEnds(), "or `saasy ticket close " + id + "` ends it"}
		}},
		{"a capped run whose login was another", func(t *testing.T, s *scratch) *ticket.Ticket {
			tk, _ := endedBlocked(t, s, t.Context(), budget)
			s.driver.Secrets.Login = tokenPrefix + "api03-another-api-key-9876543210"
			return tk
		}, func(id string) []string {
			return []string{"builder api's account claude is not on the login the session of run", "`saasy ticket update " + id + " --status ready`, which continues its branch with a new session"}
		}},
		{"a cap end that failed at the secret scan", func(t *testing.T, s *scratch) *ticket.Ticket {
			tk := s.ticket(goodBody)
			s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "dev.env", "LOGIN="+testLogin+"\n") }
			s.session.result = budget
			if res, err := s.driver.Run(t.Context(), tk.ID); err == nil || res.Failure == nil || res.Failure.Stage != StageScan || s.record(res.RunID).SessionEnd != ticket.SessionCap {
				t.Fatalf("the run should fail at the secret scan after its cap: %+v, %v", res, err)
			}
			return tk
		}, func(string) []string { return []string{"failed at the secret scan"} }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := roundScratch(t, nil, "")
			tk := c.start(t, s)
			before, runs, commits, sessions, branches := s.read(tk.ID), len(s.runs()), len(s.transitions()), s.session.launched, testutil.GitOut(t, s.remote, "for-each-ref")

			res, err := s.driver.GateAgain(t.Context(), tk.ID)
			if err == nil || res.RunID != "" || res.Status != "" {
				t.Fatalf("want a refusal: %+v, %v", res, err)
			}
			for _, want := range c.want(tk.ID) {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal lacks %q: %v", want, err)
				}
			}
			after := s.read(tk.ID)
			if after.Status != before.Status || after.Version != before.Version || len(s.runs()) != runs || len(s.transitions()) != commits ||
				s.session.launched != sessions || len(s.host.opened) != 0 || testutil.GitOut(t, s.remote, "for-each-ref") != branches {
				t.Errorf("the refusal changed something: the ticket %s at version %d (was %s at %d), %d runs, %d commits, %d sessions, %d opened",
					after.Status, after.Version, before.Status, before.Version, len(s.runs()), len(s.transitions()), s.session.launched, len(s.host.opened))
			}
		})
	}
}

// cappedWithNotes runs a new ticket of s whose session commits its work,
// leaves notes.txt uncommitted, and ends at its budget: blocked, its commit
// verified and pushed. It returns the ticket and this machine's copy of the
// run's record.
func cappedWithNotes(t *testing.T, s *scratch) (*ticket.Ticket, *ticket.RunRecord) {
	t.Helper()
	work := goodWork(t)
	s.session.work = func(spec runner.RunSpec) {
		work(spec)
		if err := os.WriteFile(filepath.Join(spec.Clone, "notes.txt"), []byte("left\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tk, first := endedBlocked(t, s, t.Context(), ending("error_max_budget_usd"))
	rec, err := kept(s.p, first.RunID)
	if err != nil || !slices.Equal(rec.Uncommitted, []string{"notes.txt"}) {
		t.Fatalf("the capped run's copy: %+v, %v", rec, err)
	}
	return tk, rec
}

// cappedAtItsOwnTimeLimit runs a new ticket of s whose session commits its
// work and is stopped at its own time limit: blocked, its commit verified and
// pushed. It returns the ticket and this machine's copy of the run's record.
func cappedAtItsOwnTimeLimit(t *testing.T, s *scratch) (*ticket.Ticket, *ticket.RunRecord) {
	t.Helper()
	tk, first := endedBlocked(t, s, t.Context(), atItsOwnTimeLimit)
	rec, err := kept(s.p, first.RunID)
	if err != nil || rec.SessionEnd != ticket.SessionOwnTimeLimit || !CapEnded(rec) {
		t.Fatalf("the run's copy: %+v, %v", rec, err)
	}
	return tk, rec
}

// cappedRound runs a new ticket of s that fails at its gate, then a round of
// it, readied by a person, whose session commits and ends at its budget:
// blocked, its commit verified and pushed past the commit it continued.
func cappedRound(t *testing.T, s *scratch) (*ticket.Ticket, *ticket.RunRecord) {
	t.Helper()
	tk, _, was := gateFailed(t, s, threeLines(t))
	s.ready(tk.ID)
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "round.txt", "round\n") }
	s.session.result = ending("error_max_budget_usd")
	res, err := s.driver.Run(t.Context(), tk.ID)
	s.session.result = nil
	rec, rerr := kept(s.p, res.RunID)
	if err == nil || rerr != nil || !CapEnded(rec) || !rec.FromBranch() || rec.ContinuedCommit != was.VerifiedCommit {
		t.Fatalf("the round should end blocked at its budget: %+v, %v; its copy %+v, %v", res, err, rec, rerr)
	}
	return tk, rec
}

// sentBackFirst is a round the vendor cut short, sent back to ready.
func sentBackFirst(t *testing.T, s *scratch, tk *ticket.Ticket, _ *ticket.RunRecord) {
	t.Helper()
	s.session.result = vendorCut
	if res, err := s.driver.Run(t.Context(), tk.ID); err == nil || res.Status != ticket.StatusReady {
		t.Fatalf("the round should be sent back: %+v, %v", res, err)
	}
	s.session.result = nil
}

// approvedFirst is a request for changes on capped's branch at a round past
// the threshold, whose write in place of its claim waits for the Chief's
// approval, which the Chief then gives, returning the ticket to
// changes_requested.
func approvedFirst(t *testing.T, s *scratch, tk *ticket.Ticket, capped *ticket.RunRecord) {
	t.Helper()
	askedFor(s, tk, capped, 3)
	if res, err := s.driver.Run(t.Context(), tk.ID); err == nil || !res.Waits {
		t.Fatalf("the round should wait for the Chief's approval: %+v, %v", res, err)
	}
	if _, err := s.svc.Approve(t.Context(), tk.ID); err != nil {
		t.Fatal(err)
	}
}

// limitedFirst is a round whose write in place of its claim finds the runs of
// its round at their limit, after which a person readies the ticket.
func limitedFirst(t *testing.T, s *scratch, tk *ticket.Ticket, _ *ticket.RunRecord) {
	t.Helper()
	s.set(tk.ID, func(x *ticket.Ticket) { x.RoundRuns = 3 })
	if res, err := s.driver.Run(t.Context(), tk.ID); err == nil || !res.AtLimit {
		t.Fatalf("the round should be blocked at the limit on its runs: %+v, %v", res, err)
	}
	s.ready(tk.ID)
}

// emptyRoundOn runs a round of ticket tk, readied by a person, whose session
// commits nothing and succeeds on capped's commit, after between where it is
// set: it fails at collect with nothing new. It returns this machine's copy
// of the round's record.
func emptyRoundOn(t *testing.T, s *scratch, tk *ticket.Ticket, capped *ticket.RunRecord, between func(*testing.T, *scratch, *ticket.Ticket, *ticket.RunRecord)) *ticket.RunRecord {
	t.Helper()
	s.ready(tk.ID)
	s.session.work = nil
	if between != nil {
		between(t, s, tk, capped)
	}
	res, err := s.driver.Run(t.Context(), tk.ID)
	rec, rerr := kept(s.p, res.RunID)
	if err == nil || !strings.Contains(err.Error(), "so this round has nothing new to gate or review") || rerr != nil || !emptyRound(rec) || rec.ContinuedCommit != capped.VerifiedCommit {
		t.Fatalf("the round should fail at collect with nothing new: %+v, %v; its copy %+v, %v", res, err, rec, rerr)
	}
	return rec
}

// gateAgainNamed reports whether the ticket's last comment, an empty round's
// failure on capped's commit, names the gate-again beside ready.
func gateAgainNamed(s *scratch, tk *ticket.Ticket, capped *ticket.RunRecord) bool {
	read := s.read(tk.ID)
	return strings.Contains(read.Comments[len(read.Comments)-1].Text, "continues the branch from "+shortCommit(capped.VerifiedCommit)+". Or `saasy run "+tk.ID+" --gate-again` judges the commit "+shortCommit(capped.VerifiedCommit)+" as it stands, with no new session.")
}

// nothingNewOn is emptyRoundOn, the round's comment naming the gate-again
// beside ready.
func nothingNewOn(t *testing.T, s *scratch, tk *ticket.Ticket, capped *ticket.RunRecord, between func(*testing.T, *scratch, *ticket.Ticket, *ticket.RunRecord)) *ticket.RunRecord {
	t.Helper()
	rec := emptyRoundOn(t, s, tk, capped, between)
	if !gateAgainNamed(s, tk, capped) {
		t.Errorf("the round's comment names no gate-again: %+v", s.read(tk.ID).Comments)
	}
	return rec
}

// A round that committed nothing on the commit of a run that ended blocked at
// its budget, or at its session's own time limit, is taken up by a gate-again
// in that run's place, with a round sent back between them too, an earlier
// round that committed nothing on it,
// or the hold's write at the Chief's approval, approved since, where the
// round's clone holds HEAD on its branch at the commit it continued or is
// gone, and where the capped run was a round itself: the commit, held as
// verified nowhere in the checkout since the round's clone, is verified again
// from origin, the gate runs whole, nothing is pushed again, and the ticket
// moves from failed to verifying and on to in_review; the record continues
// the capped run with its commit, branch, base, uncommitted paths, round, and
// the status it was claimed from. Each round's comment names the gate-again.
func TestAGateAgainTakesUpARoundThatCommittedNothingOnACappedRunsCommit(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name          string
		capped        func(t *testing.T, s *scratch) (*ticket.Ticket, *ticket.RunRecord)
		between       func(*testing.T, *scratch, *ticket.Ticket, *ticket.RunRecord)
		earlier, gone bool
	}{
		{"its clone at the commit it continued", cappedWithNotes, nil, false, false},
		{"a round sent back between them", cappedWithNotes, sentBackFirst, false, false},
		{"its clone gone", cappedWithNotes, nil, false, true},
		{"the capped run a round", cappedRound, nil, false, false},
		{"two rounds that committed nothing on it", cappedWithNotes, nil, true, false},
		{"a round after an approved hold", cappedWithNotes, approvedFirst, false, false},
		{"the capped run at its session's own time limit", cappedAtItsOwnTimeLimit, nil, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := roundScratch(t, nil, "")
			tk, capped := c.capped(t, s)
			if c.earlier {
				nothingNewOn(t, s, tk, capped, nil)
			}
			round := nothingNewOn(t, s, tk, capped, c.between)
			if c.gone {
				if err := os.RemoveAll(s.p.RunClone("proj", "api", round.RunID)); err != nil {
					t.Fatal(err)
				}
			}
			checkout := s.p.Checkout("proj", "api")
			if refs := testutil.GitOut(t, checkout, "for-each-ref", "refs/saasy/verified/"); refs != "" {
				t.Fatalf("the round left a verified ref: %s", refs)
			}
			commits, sessions := len(s.transitions()), s.session.launched
			var said []string
			s.driver.Say = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }

			res, err := s.driver.GateAgain(t.Context(), tk.ID)
			if err != nil || res.Status != ticket.StatusInReview || res.Continues != capped.RunID || s.session.launched != sessions || s.read(tk.ID).Status != ticket.StatusInReview {
				t.Fatalf("the gate-again: %+v, %v; %d sessions", res, err, s.session.launched)
			}
			rec := s.record(res.RunID)
			if rec.Continues != capped.RunID || rec.VerifiedCommit != capped.VerifiedCommit || rec.Branch != capped.Branch || rec.BaseCommit != capped.BaseCommit ||
				!slices.Equal(rec.Uncommitted, capped.Uncommitted) || rec.Round != capped.Round || rec.ContinuedCommit != capped.ContinuedCommit || rec.ClaimedFrom != capped.ClaimedFrom ||
				rec.Attempt != capped.Attempt || !rec.Pushed || len(rec.Gate) == 0 {
				t.Errorf("the gate-again's record: %+v; the capped run's %+v", rec, capped)
			}
			if subjects := s.transitions(); len(subjects) != commits+2 || !strings.HasSuffix(subjects[commits], " verifying") || !strings.HasSuffix(subjects[commits+1], " in_review") {
				t.Errorf("saasy's commits: %q", subjects)
			}
			if at := testutil.GitOut(t, checkout, "rev-parse", "refs/saasy/verified/"+capped.Branch); at != capped.VerifiedCommit {
				t.Errorf("the checkout holds %s verified at %s, want %s", capped.Branch, at, capped.VerifiedCommit)
			}
			if s.at("refs/heads/"+capped.Branch) != capped.VerifiedCommit || !slices.ContainsFunc(said, func(line string) bool { return strings.HasSuffix(line, " already; nothing is pushed") }) {
				t.Errorf("origin at %s, the capped commit %s; said %q", s.at("refs/heads/"+capped.Branch), capped.VerifiedCommit, said)
			}
			if !commented(s.read(tk.ID), "Run "+res.RunID+" takes up the commit "+shortCommit(capped.VerifiedCommit)+" that run "+capped.RunID+" verified and pushed before it ended blocked: ") ||
				!commented(s.read(tk.ID), "; run "+round.RunID+", a round on it, committed nothing new.") {
				t.Errorf("the ticket does not say the commit was taken up: %+v", s.read(tk.ID).Comments)
			}
		})
	}
}

// A gate-again refuses a round that committed nothing on a capped run's
// commit where the round continued another commit than the capped run's,
// where origin's branch is found at another commit when it is fetched, or
// deleted, where the collect's checks refuse the commit, where the round's
// failure records a cause or a commit collect refused, where the capped run's
// mark of its login is gone, the round's own being no stand-in, where the
// ticket's latest run comment is not the round's, where the round's clone has
// HEAD detached or on another branch, one named for a secret said by the
// secret's name, its branch past or behind the commit it continued, or cannot
// be asked, where an earlier round that committed nothing on the commit has a
// clone that holds work, and where the write at the limit on a round's runs
// stands between the round and the capped run, the round's own comment then
// naming no gate-again: each refusal says why and names ready, or, where
// origin's branch moved or was deleted, what the gate-again's check of origin
// names, and nothing is recorded, moved, verified, or pushed.
func TestAGateAgainRefusesARoundThatCommittedNothingItDoesNotTakeUp(t *testing.T) {
	t.Parallel()
	clone := func(s *scratch, round *ticket.RunRecord) string { return s.p.RunClone("proj", "api", round.RunID) }
	// The ways on of the rows whose origin moves, by name; every other row's
	// is ready.
	ways := map[string]string{
		"origin's branch moved before its fetch":   movedAtOrigin,
		"origin's branch deleted before its fetch": "`saasy ticket update %t --status ready` runs the ticket anew on a new branch",
	}
	for _, c := range []struct {
		name  string
		spoil func(t *testing.T, s *scratch, tk *ticket.Ticket, capped, round *ticket.RunRecord)
		want  string
	}{
		{"a round on another commit than the capped run's", func(t *testing.T, s *scratch, _ *ticket.Ticket, capped, round *ticket.RunRecord) {
			rewriteKept(t, s, round.RunID, func(r *ticket.RunRecord) { r.ContinuedCommit = capped.BaseCommit })
		}, "and run %c, which ended blocked at a cap, verified "},
		{"origin's branch moved before its fetch", func(t *testing.T, s *scratch, _ *ticket.Ticket, capped, _ *ticket.RunRecord) {
			s.driver.Versions = func(context.Context) map[string]string {
				s.onTop(capped.Branch)
				return map[string]string{"saasy": "test"}
			}
		}, ", the commit to verify; a branch that moved since is a person's work"},
		{"origin's branch deleted before its fetch", func(t *testing.T, s *scratch, _ *ticket.Ticket, capped, _ *ticket.RunRecord) {
			s.driver.Versions = func(context.Context) map[string]string {
				testutil.Git(t, s.remote, "update-ref", "-d", "refs/heads/"+capped.Branch)
				return map[string]string{"saasy": "test"}
			}
		}, "is not verified again from origin: refusing to verify %n again: origin no longer holds it, deleted since: "},
		{"a commit the collect's checks refuse", func(t *testing.T, s *scratch, _ *ticket.Ticket, capped, round *ticket.RunRecord) {
			made := s.onTop(capped.Branch)
			rewriteKept(t, s, capped.RunID, func(r *ticket.RunRecord) { r.VerifiedCommit = made })
			rewriteKept(t, s, round.RunID, func(r *ticket.RunRecord) { r.ContinuedCommit = made })
			if err := os.RemoveAll(clone(s, round)); err != nil {
				t.Fatal(err)
			}
		}, "is not verified again from origin: a commit does not carry the ticket trailer: commit "},
		{"a cause recorded", func(t *testing.T, s *scratch, _ *ticket.Ticket, _, round *ticket.RunRecord) {
			rewriteKept(t, s, round.RunID, func(r *ticket.RunRecord) { r.Failure.Cause = ticket.CauseInterrupt })
		}, "its failure records a cause (interrupt)"},
		{"a commit collect refused", func(t *testing.T, s *scratch, _ *ticket.Ticket, capped, round *ticket.RunRecord) {
			rewriteKept(t, s, round.RunID, func(r *ticket.RunRecord) { r.RefusedCommit = capped.BaseCommit })
		}, "collect refused its commit "},
		{"the capped run's mark of its login gone", func(t *testing.T, s *scratch, _ *ticket.Ticket, capped, _ *ticket.RunRecord) {
			if err := os.Remove(filepath.Join(s.p.Run(capped.RunID), loginMarkFile)); err != nil {
				t.Fatal(err)
			}
		}, "run %c left no mark of the login its session held"},
		{"a later run's comment", func(t *testing.T, s *scratch, tk *ticket.Ticket, _, _ *ticket.RunRecord) {
			if _, err := s.svc.As(config.ActorSaasy, "11111111-2222-4333-8444-555555555555").Comment(t.Context(), tk.ID, "Run 11111111-2222-4333-8444-555555555555 started no session."); err != nil {
				t.Fatal(err)
			}
		}, "the ticket's latest run comment names 11111111-2222-4333-8444-555555555555, not that round"},
		{"HEAD detached", func(t *testing.T, s *scratch, _ *ticket.Ticket, _, round *ticket.RunRecord) {
			testutil.Git(t, clone(s, round), "checkout", "-q", "--detach")
		}, " has HEAD detached, at "},
		{"HEAD on another branch", func(t *testing.T, s *scratch, _ *ticket.Ticket, _, round *ticket.RunRecord) {
			testutil.Git(t, clone(s, round), "checkout", "-q", "-b", "side")
		}, " has HEAD on refs/heads/side"},
		{"HEAD on a branch named for a secret", func(t *testing.T, s *scratch, _ *ticket.Ticket, _, round *ticket.RunRecord) {
			testutil.Git(t, clone(s, round), "checkout", "-q", "-b", testGitHub)
		}, " has HEAD on refs/heads/[the GitHub token (" + EnvGitHubToken + ") removed]"},
		{"its branch past the commit", func(t *testing.T, s *scratch, tk *ticket.Ticket, _, round *ticket.RunRecord) {
			builderCommit(t, runner.RunSpec{Clone: clone(s, round), Ticket: tk.ID}, "more.txt", "more\n")
		}, ", not at %v, the commit it continued"},
		{"its branch behind the commit", func(t *testing.T, s *scratch, _ *ticket.Ticket, capped, round *ticket.RunRecord) {
			testutil.Git(t, clone(s, round), "reset", "-q", "--hard", capped.BaseCommit)
		}, " holds its branch at %b, not at %v, the commit it continued"},
		{"a clone that cannot be asked", func(t *testing.T, s *scratch, _ *ticket.Ticket, _, round *ticket.RunRecord) {
			if err := os.WriteFile(filepath.Join(clone(s, round), ".git", "shallow"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}, " could not be asked where its branch and HEAD stand ("},
		{"an earlier round whose clone holds work", func(t *testing.T, s *scratch, tk *ticket.Ticket, capped, round *ticket.RunRecord) {
			builderCommit(t, runner.RunSpec{Clone: clone(s, round), Ticket: tk.ID}, "more.txt", "more\n")
			emptyRoundOn(t, s, tk, capped, nil)
			if gateAgainNamed(s, tk, capped) {
				t.Errorf("the round after one whose clone holds work names the gate-again: %+v", s.read(tk.ID).Comments)
			}
		}, "run %r, an earlier round that committed nothing on that commit, is not passed over: its clone "},
		{"a limit's write between the round and the capped run", func(t *testing.T, s *scratch, tk *ticket.Ticket, capped, _ *ticket.RunRecord) {
			emptyRoundOn(t, s, tk, capped, limitedFirst)
			if gateAgainNamed(s, tk, capped) {
				t.Errorf("the round after a limit's write names the gate-again: %+v", s.read(tk.ID).Comments)
			}
		}, "is the write in place of a claim at the limit on its round's runs (runs_per_round), which names no run it would have continued"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := roundScratch(t, nil, "")
			tk, capped := cappedWithNotes(t, s)
			round := nothingNewOn(t, s, tk, capped, nil)
			c.spoil(t, s, tk, capped, round)
			before, runs, commits, sessions := s.read(tk.ID), len(s.runs()), len(s.transitions()), s.session.launched
			branches := testutil.GitOut(t, s.remote, "for-each-ref")

			res, err := s.driver.GateAgain(t.Context(), tk.ID)
			say := strings.NewReplacer("%c", capped.RunID, "%r", round.RunID, "%n", capped.Branch, "%t", tk.ID, "%v", shortCommit(capped.VerifiedCommit), "%b", shortCommit(capped.BaseCommit))
			want := say.Replace(c.want)
			way, moves := ways[c.name]
			if !moves {
				way = "`saasy ticket update " + tk.ID + " --status ready`, which continues its branch with a new session"
			}
			if err == nil || res.RunID != "" || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), say.Replace(way)) || strings.Contains(err.Error(), testGitHub) {
				t.Fatalf("want a refusal holding %q and %q: %+v, %v", want, say.Replace(way), res, err)
			}
			after := s.read(tk.ID)
			if after.Status != ticket.StatusFailed || after.Version != before.Version || len(s.runs()) != runs || len(s.transitions()) != commits || s.session.launched != sessions || len(s.host.opened) != 0 {
				t.Errorf("the refusal changed something: the ticket %s at version %d (was %d), %d runs, %d commits, %d sessions, %d opened",
					after.Status, after.Version, before.Version, len(s.runs()), len(s.transitions()), s.session.launched, len(s.host.opened))
			}
			if refs := testutil.GitOut(t, s.p.Checkout("proj", "api"), "for-each-ref", "refs/saasy/verified/"); refs != "" || !moves && testutil.GitOut(t, s.remote, "for-each-ref") != branches {
				t.Errorf("a refusal verified or pushed: the checkout's verified refs %q", refs)
			}
		})
	}
}

// A gate-again of a round that committed nothing verifies the capped run's
// commit again under the lock of the repository's checkout, and waits for it
// as a run does: another run holding it past the wait refuses the gate-again
// before the ticket moves, as the repository busy, which the command exits
// BusyExit for.
func TestAGateAgainOfARoundThatCommittedNothingTakesTheCheckoutLock(t *testing.T) {
	wait := checkoutWait
	t.Cleanup(func() { checkoutWait = wait })
	s := roundScratch(t, nil, "")
	tk, capped := cappedWithNotes(t, s)
	nothingNewOn(t, s, tk, capped, nil)
	before := s.read(tk.ID)
	checkoutWait = 300 * time.Millisecond
	release, err := acquireCheckoutLock(t.Context(), s.p, "proj", "api", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e52", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	res, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err == nil || res.RunID != "" || !strings.Contains(err.Error(), "the daemon's checkout of repository api is being moved by another run on this machine (run 0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e52") {
		t.Fatalf("want the lock's refusal: %+v, %v", res, err)
	}
	var busy *RepositoryBusyError
	var exit *cli.Exit
	if !errors.As(err, &busy) || !errors.As(refusal(err), &exit) || exit.Code != BusyExit {
		t.Errorf("the lock's refusal is not the repository busy: %T, the command's error %v", err, refusal(err))
	}
	if after := s.read(tk.ID); after.Status != ticket.StatusFailed || after.Version != before.Version {
		t.Errorf("the ticket moved: %s at version %d", after.Status, after.Version)
	}
}

// A gate-again that finds another run of its Builder removing the clone of the
// round that committed nothing waits until it is gone, and then takes the
// capped run up, where a clone half removed could not be asked and would have
// it refused.
func TestAGateAgainWaitsForARoundsCloneThatIsBeingRemoved(t *testing.T) {
	t.Parallel()
	s := roundScratch(t, nil, "")
	tk, capped := cappedWithNotes(t, s)
	round := nothingNewOn(t, s, tk, capped, nil)
	clone := s.p.RunClone("proj", "api", round.RunID)
	release, err := acquireCheckoutLock(t.Context(), s.p, "proj", "api", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e52", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := os.Remove(filepath.Join(clone, ".git", "HEAD")); err != nil {
		t.Fatal(err)
	}
	waited := false
	s.driver.Say = func(format string, _ ...any) {
		if waited || !strings.Contains(format, "waiting for the daemon's checkout") {
			return
		}
		waited = true
		if err := os.RemoveAll(clone); err != nil {
			t.Error(err)
		}
		release()
	}
	if res, err := s.driver.GateAgain(t.Context(), tk.ID); err != nil || res.Status != ticket.StatusInReview || !waited {
		t.Errorf("the gate-again, which waited %v: %+v, %v", waited, res, err)
	}
}

// unrecordedAtCollect runs a ticket whose move to verifying cannot be written,
// and then neither can its failure: the records' run folder is closed as the
// session ends, and opened again once the run is over. The ticket is left
// in_progress, the records hold the run there with no failure, and this
// machine's copy of its record says it failed at collect with its commit
// verified.
func unrecordedAtCollect(t *testing.T) (*scratch, *ticket.Ticket, Result, error) {
	t.Helper()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	mend := unwritable(t, s)
	work := goodWork(t)
	s.session.work = nil
	s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
		work(spec)
		if err := os.Chmod(s.p.RunRecords("proj"), 0o555); err != nil {
			t.Fatal(err)
		}
		return goodResult(spec), nil
	}
	first, err := s.driver.Run(t.Context(), tk.ID)
	mend()
	s.session.result = nil
	return s, tk, first, err
}

// A failure at collect with a verified commit offers --gate-again in its
// message, as a failed push does, and the gate-again it offers takes the
// commit up; one with no verified commit offers nothing. Each failure is the
// run's own, not a planted record: its move to verifying could not be written,
// and then neither could its failure, when the error and a gate-again of the
// ticket still in progress say to set it failed first. The reason the run
// stores says neither: a daemon fails its child's run from that reason and
// owes the gate-again itself, and what it writes to the records tells nobody
// to set the ticket failed. A bound that passed by the wall clock just after
// collect is no case here: the collect, the search, and the push are one stage
// under the salvage's bound, so that run fails at the gate with its commit
// pushed, offering the gate-again that takes it up.
func TestACollectFailureOffersGateAgainOnlyWithAVerifiedCommit(t *testing.T) {
	t.Parallel()
	offer := func(id string) string { return "`saasy run " + id + " --gate-again`" }
	t.Run("its bound passed just after collect, found after the push", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		s.limit(tk.ID, config.Limits{Timeout: config.Duration(time.Minute), CheckTimeout: config.Duration(time.Minute), RunTimeout: config.Duration(10 * time.Minute)})
		// The record's start, and the boundary after the session, read the
		// clock as it is; the boundary after the push finds it past the bound.
		var mu sync.Mutex
		read, start := 0, time.Now().UTC()
		s.driver.now = func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			if read++; read > 2 {
				return start.Add(11 * time.Minute)
			}
			return start
		}
		first, err := s.driver.Run(s.ctx, tk.ID)
		if err == nil || first.Failure == nil || first.Failure.Stage != StageGate || first.Failure.Cause != ticket.CauseTimeLimit || !strings.Contains(err.Error(), offer(tk.ID)) {
			t.Fatalf("want a failure at the gate at the time limit that offers %s, got %+v, %v", offer(tk.ID), first.Failure, err)
		}
		rec, err := kept(s.p, first.RunID)
		if err != nil || rec.VerifiedCommit == "" || !rec.Pushed || !s.onRemote(rec.Branch) || !strings.Contains(rec.Failure.Reason, "Its commit "+shortCommit(rec.VerifiedCommit)+" was pushed and the gate did not judge it: "+offer(tk.ID)) {
			t.Fatalf("this machine's copy of the record: %+v, %v", rec, err)
		}
		got := s.read(tk.ID)
		if last := got.Comments[len(got.Comments)-1]; got.Status != ticket.StatusFailed || !strings.Contains(last.Text, offer(tk.ID)) {
			t.Errorf("the ticket: %s, %+v", got.Status, last)
		}

		s.driver.now = nil
		res, err := s.driver.GateAgain(t.Context(), tk.ID)
		if err != nil || res.Status != ticket.StatusInReview || res.Continues != first.RunID || s.session.launched != 1 || len(s.host.opened) != 1 {
			t.Fatalf("GateAgain: %+v, %v", res, err)
		}
	})
	// stored is what the reason a failure at collect stores says of its
	// verified commit; it says nothing of setting the ticket failed.
	stored := func(id string) string {
		return "is verified and kept: " + offer(id) + " takes it up once the ticket stands failed or verifying"
	}
	t.Run("its move to verifying was not written", func(t *testing.T) {
		t.Parallel()
		s, tk, first, err := unrecordedAtCollect(t)
		// The ticket is still in_progress, which a gate-again does not take up
		// until a person sets it failed.
		if err == nil || first.Failure == nil || first.Failure.Stage != StageCollect || !strings.Contains(err.Error(), "could not be recorded") ||
			!strings.Contains(err.Error(), offer(tk.ID)) || !strings.Contains(err.Error(), "set it failed with `saasy ticket update "+tk.ID+" --status failed`") {
			t.Fatalf("want a failure at collect that could not be recorded, and the way on, got %v", err)
		}
		if got := s.read(tk.ID).Status; got != ticket.StatusInProgress {
			t.Fatalf("the records say the ticket is %s", got)
		}
		rec, err := kept(s.p, first.RunID)
		if err != nil || rec.Status != ticket.StatusFailed || rec.Failure == nil || rec.Failure.Stage != StageCollect || rec.Failure.Cause != "" || rec.VerifiedCommit == "" {
			t.Fatalf("this machine's copy of the record: %+v, %v", rec, err)
		}
		// The reason it stores says the commit is verified and kept, and when
		// a gate-again takes it up; it tells nobody to set the ticket failed,
		// which the error alone says.
		if !strings.Contains(rec.Failure.Reason, stored(tk.ID)) || strings.Contains(rec.Failure.Reason, "set it failed") || strings.Contains(rec.Failure.Reason, "--status failed") {
			t.Errorf("the reason this machine's copy stores: %s", rec.Failure.Reason)
		}
		// A gate-again of the ticket where it stands is refused with the words
		// the error has, and records nothing.
		setFailed := "set it failed with `saasy ticket update " + tk.ID + " --status failed`, then " + offer(tk.ID)
		commits := len(s.transitions())
		if _, err := s.driver.GateAgain(t.Context(), tk.ID); err == nil || !strings.Contains(err.Error(), "it is in_progress, though its last run on this machine, "+first.RunID+", failed at collect") || !strings.Contains(err.Error(), setFailed) {
			t.Fatalf("a gate-again of the ticket in progress: %v", err)
		}
		if got := s.read(tk.ID); got.Status != ticket.StatusInProgress || len(s.transitions()) != commits || s.session.launched != 1 || len(s.host.opened) != 0 {
			t.Fatalf("the refused gate-again wrote: ticket %s, %d commits", got.Status, len(s.transitions())-commits)
		}
		if _, err := s.svc.SetStatus(t.Context(), tk.ID, ticket.StatusFailed); err != nil {
			t.Fatal(err)
		}
		res, err := s.driver.GateAgain(t.Context(), tk.ID)
		if err != nil || res.Status != ticket.StatusInReview || res.Continues != first.RunID || s.session.launched != 1 || len(s.host.opened) != 1 {
			t.Fatalf("GateAgain: %+v, %v", res, err)
		}
	})
	t.Run("its move to verifying was not written, and the daemon failed it", func(t *testing.T) {
		t.Parallel()
		s, tk, first, err := unrecordedAtCollect(t)
		if err == nil || first.Failure == nil || first.Failure.Stage != StageCollect || s.read(tk.ID).Status != ticket.StatusInProgress {
			t.Fatalf("want a failure at collect that could not be recorded, got %v", err)
		}
		rec, err := kept(s.p, first.RunID)
		if err != nil {
			t.Fatal(err)
		}
		// The daemon fails its child's dead run from this machine's copy,
		// which keeps the run's own failure (FailDead), and owes the
		// gate-again itself: what reaches the records tells nobody to set the
		// ticket failed.
		got, failed, err := FailDead(t.Context(), s.svc, rec, "the run's process is gone", time.Now())
		if err != nil || got.Status != ticket.StatusFailed || failed.Failure.Stage != StageCollect {
			t.Fatalf("FailDead: %+v, %+v, %v", got, failed, err)
		}
		inRecords, err := s.svc.Store.ReadRun(first.RunID)
		if err != nil || inRecords.Failure == nil {
			t.Fatalf("the records' copy of the run: %+v, %v", inRecords, err)
		}
		for what, text := range map[string]string{
			"the ticket's comment":            got.Comments[len(got.Comments)-1].Text,
			"the records' copy of the run":    inRecords.Failure.Reason,
			"the record the daemon judges by": failed.Failure.Reason,
		} {
			if !strings.Contains(text, stored(tk.ID)) || strings.Contains(text, "set it failed") || strings.Contains(text, "--status failed") {
				t.Errorf("%s: %s", what, text)
			}
		}
		// And what it says is so: with the ticket failed, the gate-again takes
		// the commit up.
		res, err := s.driver.GateAgain(t.Context(), tk.ID)
		if err != nil || res.Status != ticket.StatusInReview || res.Continues != first.RunID || s.session.launched != 1 || len(s.host.opened) != 1 {
			t.Fatalf("GateAgain: %+v, %v", res, err)
		}
	})
	t.Run("no commit was verified", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		s.session.work = nil
		res, err := s.driver.Run(t.Context(), tk.ID)
		if err == nil || res.Failure == nil || res.Failure.Stage != StageCollect || strings.Contains(err.Error(), "--gate-again") {
			t.Fatalf("want a failure at collect that offers no gate-again, got %v", err)
		}
		got := s.read(tk.ID)
		if last := got.Comments[len(got.Comments)-1]; strings.Contains(last.Text, "--gate-again") {
			t.Errorf("the ticket's comment offers a gate-again: %+v", last)
		}
	})
}

// withOrigin gives the scratch's records a remote that holds what they hold,
// and tells the service of it, as a records remote in config.toml does. It
// returns the remote.
func withOrigin(t *testing.T, s *scratch) string {
	t.Helper()
	remote := testutil.BareRemote(t)
	testutil.Git(t, s.p.Records("proj"), "remote", "add", "origin", remote)
	testutil.Git(t, s.p.Records("proj"), "push", "-q", "origin", "main")
	s.svc.Repo.Origin = remote
	return remote
}

// A gate-again of a ticket that stands in_progress tells a person to set it
// failed only when that is so: no other machine's run is on the ticket, the
// records hold this machine's last run at in_progress with no failure, so its
// failure was lost, and that run was the ticket's Builder's; and the records
// were pulled from an origin that answered, and they hold no run of the ticket
// started after that one that has not ended, as a run whose own copy of its
// record was never written leaves. Otherwise the refusal is the one any other
// status gets. Either way nothing is recorded.
func TestTheInProgressRefusalSaysSetItFailedOnlyWhenItIsSo(t *testing.T) {
	t.Parallel()
	const otherRun, newerRun = "11111111-2222-4333-8444-555555555555", "11111111-2222-4333-8444-666666666666"
	// inRecords rewrites the records' copy of the run, as a write of the
	// records would leave it.
	inRecords := func(t *testing.T, s *scratch, runID string, change func(r *ticket.RunRecord)) {
		t.Helper()
		was, err := s.svc.Store.ReadRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		change(was)
		if err := s.svc.WriteRun(t.Context(), was); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name  string
		plant func(t *testing.T, s *scratch, first Result)
		says  bool
	}{
		{"all three hold", func(*testing.T, *scratch, Result) {}, true},
		{"another machine's run is on the ticket", func(t *testing.T, s *scratch, first Result) {
			inRecords(t, s, first.RunID, func(r *ticket.RunRecord) {
				r.RunID, r.Machine, r.StartedAt = otherRun, "another-machine.local", r.StartedAt.Add(-time.Hour)
			})
		}, false},
		{"the records hold the run at verifying", func(t *testing.T, s *scratch, first Result) {
			inRecords(t, s, first.RunID, func(r *ticket.RunRecord) { r.Status = ticket.StatusVerifying })
		}, false},
		{"the records hold the run's failure", func(t *testing.T, s *scratch, first Result) {
			inRecords(t, s, first.RunID, func(r *ticket.RunRecord) {
				r.Status, r.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: StageCollect, Reason: "the ticket could not be moved to verifying"}
			})
		}, false},
		{"the run was another builder's", func(t *testing.T, s *scratch, first Result) {
			rewriteKept(t, s, first.RunID, func(r *ticket.RunRecord) { r.Builder = "web" })
		}, false},
		{"the records' origin answered", func(t *testing.T, s *scratch, _ Result) { withOrigin(t, s) }, true},
		{"the records' origin did not answer", func(t *testing.T, s *scratch, _ Result) {
			remote := withOrigin(t, s)
			if err := os.Rename(remote, remote+".gone"); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a newer run of the ticket on this machine has not ended", func(t *testing.T, s *scratch, first Result) {
			inRecords(t, s, first.RunID, func(r *ticket.RunRecord) { r.RunID, r.StartedAt = newerRun, r.StartedAt.Add(time.Minute) })
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, tk, first, err := unrecordedAtCollect(t)
			if err == nil || first.Failure == nil || first.Failure.Stage != StageCollect || s.read(tk.ID).Status != ticket.StatusInProgress {
				t.Fatalf("want a failure at collect that could not be recorded, got %v", err)
			}
			c.plant(t, s, first)
			before, runs, commits := s.read(tk.ID), len(s.runs()), len(s.transitions())

			_, err = s.driver.GateAgain(t.Context(), tk.ID)
			setFailed := "set it failed with `saasy ticket update " + tk.ID + " --status failed`, then `saasy run " + tk.ID + " --gate-again` takes the commit up"
			generic := "it is in_progress, and --gate-again judges again the verified commit of a ticket whose last run failed, or was killed while it was verifying"
			switch {
			case err == nil:
				t.Fatal("a gate-again of a ticket in progress was not refused")
			case c.says && (!strings.Contains(err.Error(), "its last run on this machine, "+first.RunID+", failed at collect") || !strings.Contains(err.Error(), setFailed)):
				t.Errorf("want the way on through setting it failed, got %v", err)
			case !c.says && (!strings.Contains(err.Error(), generic) || strings.Contains(err.Error(), "set it failed")):
				t.Errorf("want the refusal any other status gets, got %v", err)
			}
			after := s.read(tk.ID)
			if after.Status != ticket.StatusInProgress || len(after.Comments) != len(before.Comments) || len(s.runs()) != runs || len(s.transitions()) != commits || len(s.host.opened) != 0 || s.session.launched != 1 {
				t.Errorf("the refusal wrote: ticket %s with %d comments, %d runs, %d commits", after.Status, len(after.Comments), len(s.runs()), len(s.transitions()))
			}
		})
	}
}

// The records repo is pushed to by every machine of the project. What it says
// of a run is not what a commit is taken up again by: the stage a run failed
// at, the base its branch started from, and the run whose session held the
// token all come from this machine's own copy of the run's record.
func TestGateAgainTakesNothingFromTheRecordsRepo(t *testing.T) {
	t.Parallel()
	t.Run("a record rewritten to hide a secret found in the branch", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "dev.env", "LOGIN="+testLogin+"\n") }
		first, err := s.driver.Run(t.Context(), tk.ID)
		if err == nil || first.Failure.Stage != StageScan {
			t.Fatalf("the run should fail at the secret scan: %+v, %v", first, err)
		}
		forged, err := s.svc.Store.ReadRun(first.RunID)
		if err != nil {
			t.Fatal(err)
		}
		forged.Failure.Stage = StageGate
		if err := s.svc.WriteRun(t.Context(), forged); err != nil {
			t.Fatal(err)
		}
		if _, err := s.driver.GateAgain(t.Context(), tk.ID); err == nil || !strings.Contains(err.Error(), "found a secret in its branch") {
			t.Fatalf("want the run refused for the secret this machine knows it found, got %v", err)
		}
		if s.onRemote(first.Branch) || len(s.host.opened) != 0 {
			t.Error("a branch with a secret in it was pushed")
		}
	})
	t.Run("a record rewritten to name another base", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		// A second commit on main, so that the base the session starts from
		// has an older commit of main under it, which the branch is built on
		// too.
		writeStudio(t, s.seed, "later.txt", "a later commit of main\n")
		testutil.Git(t, s.seed, "add", "-A")
		testutil.Git(t, s.seed, "commit", "-q", "-m", "later")
		testutil.Git(t, s.seed, "push", "-q", "origin", "main")
		tk := s.ticket(goodBody)
		s.setLimit(tk.ID, 2)
		s.session.work = threeLines(t)
		first, err := s.driver.Run(t.Context(), tk.ID)
		if err == nil || first.Failure == nil || first.Failure.Stage != StageGate {
			t.Fatalf("the first run should fail at the gate: %+v, %v", first, err)
		}
		was, err := s.svc.Store.ReadRun(first.RunID)
		if err != nil {
			t.Fatal(err)
		}
		older := testutil.GitOut(t, s.p.Checkout("proj", "remote"), "rev-parse", was.BaseCommit+"~1")
		forged := *was
		forged.BaseCommit = older
		if err := s.svc.WriteRun(t.Context(), &forged); err != nil {
			t.Fatal(err)
		}
		s.setLimit(tk.ID, 10)
		res, err := s.driver.GateAgain(t.Context(), tk.ID)
		if err != nil {
			t.Fatalf("GateAgain: %v", err)
		}
		rec, err := s.svc.Store.ReadRun(res.RunID)
		if err != nil || rec.BaseCommit != was.BaseCommit || rec.DiffLines != 3 {
			t.Errorf("the commit was judged against %s (%d lines of diff), want the base the session started from, %s: %v", rec.BaseCommit, rec.DiffLines, was.BaseCommit, err)
		}
	})
	t.Run("a run ID that is a path", func(t *testing.T) {
		t.Parallel()
		s, _, first := failedAtTheGate(t)
		for _, id := range []string{"../" + first.RunID, first.RunID + "/../" + first.RunID, "", "runs"} {
			if rec, err := kept(s.p, id); err == nil {
				t.Errorf("kept(%q) read a record: %+v", id, rec)
			}
		}
		if rec, err := kept(s.p, first.RunID); err != nil || rec.Failure == nil || rec.Failure.Stage != StageGate {
			t.Errorf("this machine's copy of the failed run's record: %+v, %v", rec, err)
		}
	})
}

// A run that was killed after its commit was verified leaves the ticket at
// verifying and no failure anywhere. Its commit is taken up like a failed
// run's: the gate, the search for secrets, and the push are made from the
// start. So is a run whose failure could not be written to the records, which
// this machine's own copy of the record still tells of.
func TestGateAgainTakesUpARunThatWasCutOffWhileVerifying(t *testing.T) {
	t.Parallel()
	for name, local := range map[string]func(r *ticket.RunRecord){
		"killed while verifying":               func(r *ticket.RunRecord) { r.Status, r.Failure, r.EndedAt = ticket.StatusVerifying, nil, nil },
		"a failure the records could not take": func(r *ticket.RunRecord) {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, tk, first := failedAtTheGate(t)
			rewriteKept(t, s, first.RunID, local)
			// The records as such a run leaves them: the ticket still
			// verifying.
			if _, err := s.svc.Update(t.Context(), tk.ID, "status", func(x *ticket.Ticket) error {
				x.Status = ticket.StatusVerifying
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			s.setLimit(tk.ID, 10)
			res, err := s.driver.GateAgain(t.Context(), tk.ID)
			if err != nil || res.Status != ticket.StatusInReview || res.Continues != first.RunID || s.session.launched != 1 {
				t.Fatalf("GateAgain: %+v, %v", res, err)
			}
			if !s.onRemote(first.Branch) || len(s.host.opened) != 1 {
				t.Error("the commit was not pushed and opened")
			}
		})
	}
	t.Run("a run cut off before any commit was verified is not", func(t *testing.T) {
		t.Parallel()
		s, tk, first := failedAtTheGate(t)
		rewriteKept(t, s, first.RunID, func(r *ticket.RunRecord) {
			r.Status, r.Failure, r.VerifiedCommit, r.Pushed = ticket.StatusInProgress, nil, "", false
		})
		if _, err := s.driver.GateAgain(t.Context(), tk.ID); err == nil || !strings.Contains(err.Error(), "neither failed nor cut off while verifying") {
			t.Fatalf("want a refusal, got %v", err)
		}
	})
}

// sabotagedGate is a gate that cannot begin, and that breaks something on its
// way: what a run meets when the records cannot be written as it fails.
type sabotagedGate struct{ before func() }

func (g sabotagedGate) Run(context.Context, gate.Spec) (gate.Report, error) {
	g.before()
	return gate.Report{Results: []gate.Result{}, Notes: []string{}}, errors.New("gate: the machine's temp directory is full")
}

// unwritable makes the records' run folder refuse a write, and gives back the
// way to mend it.
func unwritable(t *testing.T, s *scratch) (mend func()) {
	t.Helper()
	dir := s.p.RunRecords("proj")
	mend = func() { _ = os.Chmod(dir, 0o755) }
	t.Cleanup(mend)
	return func() {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// The two things a run knows that the records may never hear of, each as the
// run itself leaves it and not as a test writes it: a failure that could not
// be written to the records, and a pull request that was opened while the
// ticket could not be moved. This machine's own copy of the record tells of
// both, and gate again goes by it.
func TestThisMachinesRecordTellsWhatTheRecordsCouldNotTake(t *testing.T) {
	t.Parallel()
	t.Run("a failure the records could not take is taken up", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		mend := unwritable(t, s)
		s.driver.Gate = sabotagedGate{before: func() {
			if err := os.Chmod(s.p.RunRecords("proj"), 0o555); err != nil {
				t.Fatal(err)
			}
		}}
		first, err := s.driver.Run(t.Context(), tk.ID)
		if err == nil || !strings.Contains(err.Error(), "could not be recorded") || !strings.Contains(err.Error(), "--gate-again") {
			t.Fatalf("want a failure that could not be recorded, and the way on, got %v", err)
		}
		mend()
		if got := s.read(tk.ID).Status; got != ticket.StatusVerifying {
			t.Fatalf("the records still say the ticket is %s", got)
		}
		rec, err := kept(s.p, first.RunID)
		if err != nil || rec.Status != ticket.StatusFailed || rec.Failure == nil || rec.Failure.Stage != StageGate || rec.VerifiedCommit == "" {
			t.Fatalf("this machine's copy of the record: %+v, %v", rec, err)
		}
		s.driver.Gate = &gate.Gate{}
		res, err := s.driver.GateAgain(t.Context(), tk.ID)
		if err != nil || res.Status != ticket.StatusInReview || res.Continues != first.RunID || s.session.launched != 1 || len(s.host.opened) != 1 {
			t.Fatalf("GateAgain: %+v, %v", res, err)
		}
	})
	t.Run("a pull request that was opened is not opened again", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		mend := unwritable(t, s)
		s.host.onOpen = func() {
			if err := os.Chmod(s.p.RunRecords("proj"), 0o555); err != nil {
				t.Fatal(err)
			}
		}
		first, err := s.driver.Run(t.Context(), tk.ID)
		if err == nil || !strings.Contains(err.Error(), "the pull request is open at "+scratchPR) {
			t.Fatalf("want a run whose pull request is open and whose ticket could not be moved, got %v", err)
		}
		mend()
		s.host.onOpen = nil
		rec, err := kept(s.p, first.RunID)
		if err != nil || rec.PRURL != scratchPR {
			t.Fatalf("this machine's copy of the record does not say the pull request is open: %+v, %v", rec, err)
		}
		if _, err := s.driver.GateAgain(t.Context(), tk.ID); err == nil || !strings.Contains(err.Error(), "opened a pull request") {
			t.Fatalf("want the commit not taken up again, got %v", err)
		}
		if len(s.host.opened) != 1 {
			t.Errorf("%d pull requests were opened", len(s.host.opened))
		}
	})
}

// A commit taken up again is searched for the run's secrets before it is
// pushed, with the token its session held: the first run's search never ran,
// since it was killed while verifying (a run's search comes before its gate).
// And the run that is taken up is always the ticket's last: once a secret was
// found, nothing takes the commit up again.
func TestGateAgainSearchesTheBranchItTakesUp(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.session.work = func(spec runner.RunSpec) {
		builderCommit(t, spec, "dev.env", "one\ntwo\nLOGIN="+testLogin+"\n")
	}
	first, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil || first.Failure == nil || first.Failure.Stage != StageScan || s.onRemote(first.Branch) {
		t.Fatalf("the first run should fail at its search, before the push: %+v, %v", first, err)
	}
	// As a run killed while verifying, before its search, leaves it.
	rewriteKept(t, s, first.RunID, func(r *ticket.RunRecord) { r.Status, r.Failure, r.EndedAt = ticket.StatusVerifying, nil, nil })
	if _, err := s.svc.Update(t.Context(), tk.ID, "status", func(x *ticket.Ticket) error { x.Status = ticket.StatusVerifying; return nil }); err != nil {
		t.Fatal(err)
	}

	second, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err == nil || second.Failure == nil || second.Failure.Stage != StageScan || !strings.Contains(err.Error(), "holds the account's API key") {
		t.Fatalf("the commit taken up again should fail at the secret scan: %+v, %v", second, err)
	}
	if strings.Contains(err.Error(), testLogin) {
		t.Errorf("the failure repeats the secret: %v", err)
	}
	if s.onRemote(first.Branch) || len(s.host.opened) != 0 {
		t.Error("a branch with a secret in it was pushed")
	}
	if rec, err := kept(s.p, second.RunID); err != nil || rec.Failure == nil || rec.Failure.Stage != StageScan || rec.Continues != first.RunID {
		t.Errorf("this machine's copy of the second run's record: %+v, %v", rec, err)
	}
	// The last run is the one that counts, not the first.
	if _, err := s.driver.GateAgain(t.Context(), tk.ID); err == nil || !strings.Contains(err.Error(), "found a secret in its branch") {
		t.Fatalf("want the third attempt refused for the secret the second found, got %v", err)
	}
	if s.onRemote(first.Branch) {
		t.Error("a branch with a secret in it was pushed")
	}
}

// A run is refused before it claims anything when a pinned file is not what it
// was, and its record names the versions the pin names.
func TestARunIsHeldToThePin(t *testing.T) {
	t.Parallel()
	pinned := &config.Pin{
		Claude:  config.PinnedTool{Version: "2.1.289", Path: "/tools/claude/2.1.289/claude", SHA256: strings.Repeat("a", 64)},
		Runtime: config.PinnedTool{Version: "0.0.78", Path: "/lib/srt/dist/cli.js", SHA256: strings.Repeat("b", 64)},
		Node:    config.PinnedTool{Version: "v25.9.0", Path: "/opt/node/bin/node", SHA256: strings.Repeat("c", 64)},
	}
	t.Run("a pin that holds is recorded", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		var checked *config.Pin
		s.driver.Pin = pinned
		s.driver.VerifyPin = func(p config.Pin) error { checked = &p; return nil }
		res, err := s.driver.Run(t.Context(), tk.ID)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if checked == nil || *checked != *pinned {
			t.Errorf("the pin that was checked: %+v", checked)
		}
		rec, err := s.svc.Store.ReadRun(res.RunID)
		if err != nil {
			t.Fatal(err)
		}
		// The vendor CLI's version is the session's own word once it has run.
		if rec.Versions["srt"] != "0.0.78" || rec.Versions["node"] != "v25.9.0" || rec.Versions["claude"] != "9.9.9" || rec.Versions["saasy"] != "test" {
			t.Errorf("the record's versions: %v", rec.Versions)
		}
	})
	t.Run("a pin that does not hold refuses the run", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		s.driver.Pin = pinned
		s.driver.VerifyPin = func(config.Pin) error {
			return errors.New("the pinned vendor CLI is not the file that was pinned as version 2.1.289")
		}
		res, err := s.driver.Run(t.Context(), tk.ID)
		if err == nil || !strings.Contains(err.Error(), "not the file that was pinned") {
			t.Fatalf("want the run refused, got %v", err)
		}
		if res.Status != "" || s.read(tk.ID).Status != ticket.StatusReady || len(s.runs()) != 0 || s.session.launched != 0 || len(s.clones()) != 0 {
			t.Errorf("a refused run claims nothing: %+v", res)
		}
	})
	t.Run("a pin with no way to check it refuses the run", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		s.driver.Pin = pinned
		if _, err := s.driver.Run(t.Context(), tk.ID); err == nil || !strings.Contains(err.Error(), "no way to check it") {
			t.Fatalf("want the run refused, got %v", err)
		}
		if s.read(tk.ID).Status != ticket.StatusReady || s.session.launched != 0 {
			t.Error("a refused run claims nothing")
		}
	})
}

// The session is handed the files the gate would refuse a change of: what the
// base commit's protected patterns cover, in its gate.toml, less what the
// ticket's allowance names.
func TestARunHandsTheSessionTheProtectedTests(t *testing.T) {
	t.Parallel()
	settings := "test_files = [\"*_test.go\"]\nprotected = [\"regression/\", \"golden_test.go\"]\n"
	base := map[string]string{
		gate.File:                    settings,
		"regression/a_test.go":       "package regression\n",
		"regression/deep/b_test.go":  "package deep\n",
		"regression/allowed_test.go": "package regression\n",
		"pkg/golden_test.go":         "package pkg\n",
		"pkg/other_test.go":          "package pkg\n",
	}
	s := newScratch(t, base)
	tk := s.ticket(goodBody)
	if _, err := s.svc.Update(t.Context(), tk.ID, "allowance", func(x *ticket.Ticket) error {
		x.TestAllowance = []string{"regression/allowed_test.go"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.driver.Run(t.Context(), tk.ID); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := "pkg/golden_test.go regression/a_test.go regression/deep/b_test.go"
	if got := strings.Join(s.session.spec.Protected, " "); got != want {
		t.Errorf("the session was handed %q as protected, want %q", got, want)
	}

	t.Run("more than a session's boundary closes one by one hands over none, and says so", func(t *testing.T) {
		t.Parallel()
		base := map[string]string{gate.FrontMatterFile: "---\nprotected: [\"regression/\"]\n---\n"}
		for i := 0; i <= policy.MaxProtected; i++ {
			base[fmt.Sprintf("regression/t%03d_test.txt", i)] = "x\n"
		}
		s := newScratch(t, base)
		tk := s.ticket(goodBody)
		res, err := s.driver.Run(t.Context(), tk.ID)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(s.session.spec.Protected) != 0 {
			t.Errorf("the session was handed %d protected files", len(s.session.spec.Protected))
		}
		if said := strings.Join(res.Warnings, "\n"); !strings.Contains(said, fmt.Sprintf("%s protects %d files", gate.FrontMatterFile, policy.MaxProtected+1)) || !strings.Contains(said, "The gate still fails a branch") {
			t.Errorf("the run does not say the session is not held to them: %q", res.Warnings)
		}
	})
	t.Run("a repo that protects nothing hands over none", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		if _, err := s.driver.Run(t.Context(), tk.ID); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(s.session.spec.Protected) != 0 {
			t.Errorf("protected = %v", s.session.spec.Protected)
		}
	})
}

// A gate judged again copies its session run's pull request level, its mark
// that it was above the ticket's, and its statements report, though the run's
// record before it, a gate judged again of its own, holds others.
func TestAGateAgainCopiesItsSessionRunsLevelMarkAndStatements(t *testing.T) {
	t.Parallel()
	s, tk, first := failedAtTheGate(t)
	session := []ticket.RunStatement{{ID: "s001", Tests: []string{"internal/thing TestTheThing"}}}
	rewriteKept(t, s, first.RunID, func(r *ticket.RunRecord) { r.PRLevel, r.AboveLevel, r.Statements = 4, true, session })
	between, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err == nil || between.RunID == "" {
		t.Fatalf("the gate judged again under the same limit: %+v, %v", between, err)
	}
	rewriteKept(t, s, between.RunID, func(r *ticket.RunRecord) {
		r.PRLevel, r.AboveLevel, r.Statements = 2, false, []ticket.RunStatement{{ID: "s002", State: ticket.StatementNotBuilt, Why: "another report"}}
	})
	s.setLimit(tk.ID, 10)
	again, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("GateAgain: %v", err)
	}
	if rec := s.record(again.RunID); rec.Continues != first.RunID || rec.PRLevel != 4 || !rec.AboveLevel || fmt.Sprint(rec.Statements) != fmt.Sprint(session) {
		t.Errorf("the gate-again's record: continues %s, pr_level %d, above_level %v, statements %v", rec.Continues, rec.PRLevel, rec.AboveLevel, rec.Statements)
	}
}
