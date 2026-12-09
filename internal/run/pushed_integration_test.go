//go:build integration

package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// After a session that did not succeed, what it committed is collected and
// pushed before the end is written. The work's own end (its budget) with two
// commits leaves the branch at origin at the verified commit and the ticket
// blocked, its record blocked and pushed, the comment naming the cause, the
// commit, the way on, and what was left uncommitted; the same end with no
// commits fails at session, as before; a vendor's error with commits fails at
// session with the branch pushed.
func TestABlockedEndLeavesItsCommitsAtOrigin(t *testing.T) {
	t.Parallel()
	twoCommits := func(t *testing.T) func(runner.RunSpec) {
		return func(spec runner.RunSpec) {
			builderCommit(t, spec, "one.txt", "one\n")
			builderCommit(t, spec, "two.txt", "two\n")
			if err := os.WriteFile(filepath.Join(spec.Clone, "scratch.txt"), []byte("left\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	ending := func(outcome string) func(runner.RunSpec) (runner.RunResult, error) {
		return func(spec runner.RunSpec) (runner.RunResult, error) {
			r := goodResult(spec)
			r.Failed, r.Outcome = true, outcome
			return r, nil
		}
	}
	for _, c := range []struct {
		name, outcome, status string
		commits               bool
	}{
		{"the budget, with two commits", "error_max_budget_usd", ticket.StatusBlocked, true},
		{"the budget, with none", "error_max_budget_usd", ticket.StatusFailed, false},
		{"a vendor's error, with two commits", "error_during_execution", ticket.StatusFailed, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			tk := s.ticket(goodBody)
			s.session.work, s.session.result = nil, ending(c.outcome)
			if c.commits {
				s.session.work = twoCommits(t)
			}
			res, err := s.driver.Run(t.Context(), tk.ID)
			if err == nil || res.Status != c.status || len(s.host.opened) != 0 {
				t.Fatalf("result = %+v, %v", res, err)
			}
			rec, rerr := s.svc.Store.ReadRun(res.RunID)
			if rerr != nil || rec.Status != c.status || rec.Pushed != c.commits || s.onRemote(res.Branch) != c.commits {
				t.Fatalf("the record: %+v, %v; on origin %v", rec, rerr, s.onRemote(res.Branch))
			}
			got := s.read(tk.ID)
			last := got.Comments[len(got.Comments)-1].Text
			if got.Status != c.status {
				t.Errorf("the ticket is %s, want %s", got.Status, c.status)
			}
			if c.status == ticket.StatusFailed {
				if rec.Failure == nil || rec.Failure.Stage != StageSession || !strings.Contains(last, "failed at session") {
					t.Errorf("the failure: %+v; %q", rec.Failure, last)
				}
				return
			}
			tip := testutil.GitOut(t, s.remote, "rev-parse", "refs/heads/"+res.Branch)
			if rec.VerifiedCommit != tip || rec.Failure != nil || !slices.Equal(rec.Uncommitted, []string{"scratch.txt"}) {
				t.Errorf("the blocked record: %+v; origin at %s", rec, tip)
			}
			for _, want := range []string{
				"ended blocked on ", "the session reached a cap of its own (error_max_budget_usd)",
				"The branch " + res.Branch + " is at origin at " + shortCommit(tip) + ". `saasy ticket update " + tk.ID + " --status ready` continues the branch; a comment before it is the Builder's input.",
				"\nLeft uncommitted, and not on the branch: scratch.txt",
			} {
				if !strings.Contains(last, want) {
					t.Errorf("the comment lacks %q:\n%s", want, last)
				}
			}
			if subjects := s.transitions(); len(subjects) != 4 || !strings.HasSuffix(subjects[2], " verifying") || !strings.HasSuffix(subjects[3], " blocked") {
				t.Errorf("saasy's commits: %q", subjects)
			}
			if local, err := kept(s.p, res.RunID); err != nil || local.Status != ticket.StatusBlocked || !local.Pushed {
				t.Errorf("this machine's copy of the record: %+v, %v", local, err)
			}
		})
	}
}

// watchedGate is the gate as a run calls it, which notes whether origin held
// the branch at the commit it judges.
type watchedGate struct {
	s     *scratch
	inner Gater
	held  *bool
}

func (g watchedGate) Run(ctx context.Context, spec gate.Spec) (gate.Report, error) {
	*g.held = g.s.onRemote(spec.Collected.Branch.Name) && testutil.GitOut(g.s.t, g.s.remote, "rev-parse", "refs/heads/"+spec.Collected.Branch.Name) == spec.Collected.Tip
	return g.inner.Run(ctx, spec)
}

// A successful session's branch is searched and pushed before the gate judges
// it, and the pull request is opened after the gate; a gate-again of a run
// whose push went through before its gate failed pushes nothing, and opens the
// pull request.
func TestTheBranchIsPushedBeforeTheGateJudges(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	held := false
	s.driver.Gate = watchedGate{s: s, inner: &gate.Gate{}, held: &held}
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil || res.Status != ticket.StatusInReview || !held || len(s.host.opened) != 1 {
		t.Fatalf("a run: %+v, %v; origin held the branch when the gate judged it: %v", res, err, held)
	}
	if rec, err := s.svc.Store.ReadRun(res.RunID); err != nil || !rec.Pushed {
		t.Errorf("the record does not say pushed: %+v, %v", rec, err)
	}

	s, tk, first := failedAtTheGate(t)
	s.setLimit(tk.ID, 10)
	var said []string
	s.driver.Say = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
	again, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil || again.Status != ticket.StatusInReview || len(s.host.opened) != 1 {
		t.Fatalf("a gate-again: %+v, %v", again, err)
	}
	if line := "origin holds " + first.Branch + " at "; !slices.ContainsFunc(said, func(s string) bool {
		return strings.Contains(s, line) && strings.HasSuffix(s, " already; nothing is pushed")
	}) {
		t.Errorf("the gate-again did not say it pushed nothing: %q", said)
	}
	if rec, err := s.svc.Store.ReadRun(again.RunID); err != nil || !rec.Pushed {
		t.Errorf("the gate-again's record: %+v, %v", rec, err)
	}
}

// A failed run whose verified commit never reached origin keeps its clone
// through the Builder's next run (the line it says:
// TestTheSweepSparesWhatSpareNames); the clone of one whose commit was pushed
// goes, as before (TestAGateFailureLeavesTheTicketFailedAndTheCloneKept).
func TestTheNextRunSparesAnUnpushedClone(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "dev.env", "LOGIN="+testLogin+"\n") }
	first, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil || first.Failure == nil || first.Failure.Stage != StageScan || s.onRemote(first.Branch) {
		t.Fatalf("the first run should fail at its search, unpushed: %+v, %v", first, err)
	}
	if _, err := s.svc.SetStatus(t.Context(), tk.ID, ticket.StatusReady); err != nil {
		t.Fatal(err)
	}
	s.session.work = goodWork(t)
	if second, err := s.driver.Run(t.Context(), tk.ID); err != nil || second.Status != ticket.StatusInReview {
		t.Fatalf("the second run: %+v, %v", second, err)
	}
	if !isDir(first.Clone) || !slices.Equal(s.clones(), []string{first.RunID}) {
		t.Errorf("the unpushed run's clone: %v", s.clones())
	}
}

// countingGate is the gate as a run calls it, counting the times it is run.
type countingGate struct {
	inner Gater
	runs  *int
}

func (g countingGate) Run(ctx context.Context, spec gate.Spec) (gate.Report, error) {
	*g.runs++
	return g.inner.Run(ctx, spec)
}

// What a session committed reaches origin whatever stops the run around the
// session's end, and the gate judges none of it. A success the run's interrupt
// stopped before collect is collected, searched, and pushed under the
// salvage's bound and fails at the gate with the interrupt's cause; an
// interrupt during the session fails at session with the branch pushed; a
// success the wall clock finds past the bound after the session takes the
// success path too and fails at the gate with the time limit's cause, as its
// deadline twin does, and does not end blocked. Each record names what ended
// the session, and each comment names the branch at origin.
func TestWhatASessionCommittedReachesOriginWhateverStopsTheRun(t *testing.T) {
	t.Parallel()
	stopped := func(s *scratch, res runner.RunResult, err error) func(runner.RunSpec) (runner.RunResult, error) {
		return func(spec runner.RunSpec) (runner.RunResult, error) {
			s.cancel()
			if err == nil {
				res = goodResult(spec)
				res.Stopped, res.ExitStatus = true, -1
			}
			return res, err
		}
	}
	for _, c := range []struct {
		name, status, stage, cause, end string
		result                          func(s *scratch) func(runner.RunSpec) (runner.RunResult, error)
	}{
		{"a success interrupted before collect", ticket.StatusFailed, StageGate, ticket.CauseInterrupt, ticket.SessionSuccess, func(s *scratch) func(runner.RunSpec) (runner.RunResult, error) {
			return stopped(s, runner.RunResult{}, nil)
		}},
		{"an interrupt during the session", ticket.StatusFailed, StageSession, ticket.CauseInterrupt, ticket.SessionInterrupt, func(s *scratch) func(runner.RunSpec) (runner.RunResult, error) {
			return stopped(s, runner.RunResult{Duration: time.Second, Stopped: true, ExitStatus: -1, End: runner.EndCancelled}, errors.New("claude code session was cancelled"))
		}},
		{"the wall-clock bound passing after the session", ticket.StatusFailed, StageGate, ticket.CauseTimeLimit, ticket.SessionSuccess, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			tk := s.ticket(goodBody)
			gated := 0
			s.driver.Gate = countingGate{inner: &gate.Gate{}, runs: &gated}
			s.session.work = func(spec runner.RunSpec) {
				builderCommit(t, spec, "one.txt", "one\n")
				builderCommit(t, spec, "two.txt", "two\n")
			}
			if c.result != nil {
				s.session.result = c.result(s)
			} else {
				// The record's start is the first reading; the session's
				// boundary the second, which the machine woke past the bound
				// for.
				s.limit(tk.ID, config.Limits{Timeout: config.Duration(time.Minute), CheckTimeout: config.Duration(time.Minute), RunTimeout: config.Duration(10 * time.Minute)})
				var mu sync.Mutex
				read, start := 0, time.Now().UTC()
				s.driver.now = func() time.Time {
					mu.Lock()
					defer mu.Unlock()
					if read++; read > 1 {
						return start.Add(11 * time.Minute)
					}
					return start
				}
			}
			res, err := s.driver.Run(s.ctx, tk.ID)
			rec, rerr := s.svc.Store.ReadRun(res.RunID)
			if err == nil || rerr != nil || rec.Status != c.status || rec.SessionEnd != c.end || !rec.Pushed || !s.onRemote(rec.Branch) ||
				testutil.GitOut(t, s.remote, "rev-parse", "refs/heads/"+rec.Branch) != rec.VerifiedCommit || len(s.host.opened) != 0 {
				t.Fatalf("the run: %+v, %v; its record %+v, %v; on origin %v", res, err, rec, rerr, s.onRemote(rec.Branch))
			}
			if c.stage != "" && (rec.Failure == nil || rec.Failure.Stage != c.stage || rec.Failure.Cause != c.cause) {
				t.Errorf("the failure: %+v", rec.Failure)
			}
			if gated != 0 {
				t.Errorf("the gate was run %d times", gated)
			}
			got := s.read(tk.ID)
			if last := got.Comments[len(got.Comments)-1].Text; got.Status != c.status || !strings.Contains(last, "The branch "+rec.Branch+" is at origin at "+shortCommit(rec.VerifiedCommit)+".") {
				t.Errorf("the ticket is %s; its comment: %q", got.Status, last)
			}
		})
	}
}

// A run whose collect refused its branch, here for a commit with no trailer,
// records the tip it refused, never as verified, and its clone survives the
// clone the Builder's next run makes.
func TestARefusedBranchsCloneSurvivesTheNextRun(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.session.work = func(spec runner.RunSpec) {
		if err := os.WriteFile(filepath.Join(spec.Clone, "x.txt"), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, spec.Clone, "add", "-A")
		testutil.Git(t, spec.Clone, "commit", "-q", "-m", "a commit with no trailer")
	}
	first, err := s.driver.Run(t.Context(), tk.ID)
	rec, rerr := kept(s.p, first.RunID)
	if err == nil || first.Failure == nil || first.Failure.Stage != StageCollect || rerr != nil || rec.VerifiedCommit != "" ||
		rec.RefusedCommit != testutil.GitOut(t, first.Clone, "rev-parse", "HEAD") {
		t.Fatalf("the first run should fail at collect with its tip recorded: %+v, %v; %+v, %v", first, err, rec, rerr)
	}
	if _, err := s.svc.SetStatus(t.Context(), tk.ID, ticket.StatusReady); err != nil {
		t.Fatal(err)
	}
	s.session.work = goodWork(t)
	if second, err := s.driver.Run(t.Context(), tk.ID); err != nil || second.Status != ticket.StatusInReview {
		t.Fatalf("the second run: %+v, %v", second, err)
	}
	if !isDir(first.Clone) || !slices.Equal(s.clones(), []string{first.RunID}) {
		t.Errorf("the refused run's clone: %v", s.clones())
	}
}

// A gate-again that pushes the commit of a clone the sweep spared, here one
// whose push had failed, removes the clone once its own push went through,
// though its gate then fails.
func TestAGateAgainThatPushesReleasesTheSparedClone(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	work := threeLines(t)
	s.session.work = func(spec runner.RunSpec) { work(spec); s.host.ended = true }
	s.host.credErr = errors.New("minting a token: GitHub answered 503")
	first, err := s.driver.Run(s.ctx, tk.ID)
	if err == nil || first.Failure == nil || first.Failure.Stage != StagePush || !isDir(first.Clone) {
		t.Fatalf("the first run should fail at its push, its clone kept: %+v, %v", first, err)
	}
	s.host.credErr = nil
	s.setLimit(tk.ID, 2)
	again, err := s.driver.GateAgain(s.ctx, tk.ID)
	if err == nil || again.Failure == nil || again.Failure.Stage != StageGate || !s.onRemote(first.Branch) || isDir(first.Clone) || again.Clone != "" {
		t.Errorf("the gate-again: %+v, %v; on origin %v, the first run's clone there %v", again, err, s.onRemote(first.Branch), isDir(first.Clone))
	}
}

// The sweep of the Builder's next run asks a clone whose kept record names
// neither a verified nor a refused commit and does not say pushed, as a run
// killed before its verifying write leaves it, through the clone's
// upload-pack: a clone with two commits survives, one at its base is removed,
// and one whose config hides its branch from the answer is spared. A clone
// whose record says pushed is removed unasked, its commits at origin.
func TestTheNextRunsSweepAsksTheClone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name                          string
		commits, hidden, pushed, kept bool
	}{
		{"two commits, its record in progress", true, false, false, true},
		{"at its base, its record in progress", false, false, false, false},
		{"at its base, its branch hidden by its config", false, true, false, true},
		{"two commits, its record pushed", true, false, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			tk := s.ticket(goodBody)
			s.session.work = nil
			if c.commits {
				s.session.work = func(spec runner.RunSpec) {
					builderCommit(t, spec, "one.txt", "one\n")
					builderCommit(t, spec, "two.txt", "two\n")
				}
			}
			s.driver.Gate = failingGate{errors.New("gate: it could not begin")}
			first, err := s.driver.Run(t.Context(), tk.ID)
			if err == nil || !isDir(first.Clone) {
				t.Fatalf("the first run should fail with its clone kept: %+v, %v", first, err)
			}
			rewriteKept(t, s, first.RunID, func(r *ticket.RunRecord) {
				r.Status, r.Failure, r.EndedAt, r.RefusedCommit = ticket.StatusInProgress, nil, nil, ""
				if !c.pushed {
					r.VerifiedCommit, r.Pushed = "", false
				}
			})
			if c.hidden {
				testutil.Git(t, first.Clone, "config", "transfer.hideRefs", "refs/heads/"+first.Branch)
			}
			if s.onRemote(first.Branch) {
				testutil.Git(t, s.seed, "push", "-q", "origin", "--delete", first.Branch)
			}
			if _, err := s.svc.SetStatus(t.Context(), tk.ID, ticket.StatusReady); err != nil {
				t.Fatal(err)
			}
			s.session.work, s.driver.Gate = goodWork(t), &gate.Gate{}
			if second, err := s.driver.Run(t.Context(), tk.ID); err != nil || second.Status != ticket.StatusInReview {
				t.Fatalf("the second run: %+v, %v", second, err)
			}
			if isDir(first.Clone) != c.kept {
				t.Errorf("the first run's clone is there %v, want %v", isDir(first.Clone), c.kept)
			}
		})
	}
}

// A session's own end with commits whose move to verifying cannot be written
// is recorded at collect with its commit verified and its session_end the
// session's, as the success path records such a failure, and a gate-again
// takes it up once the ticket stands failed. Here the records' run folder is
// closed as the session ends, so the failure is this machine's copy alone, and
// a person sets the ticket failed.
func TestAnOwnEndsLostVerifyingWriteIsRecordedAtCollect(t *testing.T) {
	t.Parallel()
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
		r := goodResult(spec)
		r.Failed, r.Outcome = true, "error_max_budget_usd"
		return r, nil
	}
	first, err := s.driver.Run(t.Context(), tk.ID)
	mend()
	rec, rerr := kept(s.p, first.RunID)
	if err == nil || rerr != nil || rec.Status != ticket.StatusFailed || rec.Failure == nil || rec.Failure.Stage != StageCollect || rec.VerifiedCommit == "" ||
		rec.SessionEnd != ticket.SessionCap || rec.Pushed || !strings.Contains(rec.Failure.Reason, "the ticket could not be moved to verifying: ") {
		t.Fatalf("the run: %+v, %v; this machine's copy %+v, %v", first, err, rec, rerr)
	}
	if _, err := s.svc.SetStatus(t.Context(), tk.ID, ticket.StatusFailed); err != nil {
		t.Fatal(err)
	}
	s.session.result = nil
	again, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil || again.Status != ticket.StatusInReview || again.Continues != first.RunID || s.session.launched != 1 {
		t.Fatalf("the gate-again: %+v, %v", again, err)
	}
}

// A session the vendor ended with commits, whose move to verifying is refused,
// ends failed at collect with its commit verified, its session_end the
// vendor's and no cause, which the daemon judges gate again
// (TestAVendorsEndAtCollectIsJudgedGateAgainAndHeld); and the pull request the
// gate-again opens says how that session ended.
func TestAVendorsLostVerifyingWriteIsTakenUpAndSaidOnThePullRequest(t *testing.T) {
	t.Parallel()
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
		r := goodResult(spec)
		r.Failed, r.Outcome = true, "error_during_execution"
		return r, nil
	}
	first, err := s.driver.Run(t.Context(), tk.ID)
	mend()
	rec, rerr := kept(s.p, first.RunID)
	if err == nil || rerr != nil || rec.Status != ticket.StatusFailed || rec.Failure == nil || rec.Failure.Stage != StageCollect || rec.Failure.Cause != "" ||
		rec.VerifiedCommit == "" || rec.SessionEnd != ticket.SessionServer {
		t.Fatalf("the run: %+v, %v; this machine's copy %+v, %v", first, err, rec, rerr)
	}
	if _, err := s.svc.SetStatus(t.Context(), tk.ID, ticket.StatusFailed); err != nil {
		t.Fatal(err)
	}
	s.session.result = nil
	again, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil || again.Status != ticket.StatusInReview || len(s.host.opened) != 1 ||
		!strings.Contains(s.host.opened[0].Body, "\n- the session that made the commit ended `server (error_during_execution)`, not in success: the commit may be unfinished work\n") {
		t.Fatalf("the gate-again: %+v, %v; its pull requests %+v", again, err, s.host.opened)
	}
}

// failedWithItsCloneAsked is a ticket of s whose first run failed at the gate
// with two commits on its branch, its clone kept and its branch gone from
// origin, its kept record naming no commit, as a run killed before its
// verifying write leaves it, so the next run's sweep asks the clone; and the
// ticket returned to ready.
func failedWithItsCloneAsked(t *testing.T, s *scratch) (*ticket.Ticket, Result) {
	t.Helper()
	tk := s.ticket(goodBody)
	s.session.work = func(spec runner.RunSpec) {
		builderCommit(t, spec, "one.txt", "one\n")
		builderCommit(t, spec, "two.txt", "two\n")
	}
	s.driver.Gate = failingGate{errors.New("gate: it could not begin")}
	first, err := s.driver.Run(t.Context(), tk.ID)
	if err == nil || !isDir(first.Clone) {
		t.Fatalf("the first run should fail with its clone kept: %+v, %v", first, err)
	}
	rewriteKept(t, s, first.RunID, func(r *ticket.RunRecord) {
		r.Status, r.Failure, r.EndedAt, r.RefusedCommit, r.VerifiedCommit, r.Pushed = ticket.StatusInProgress, nil, nil, "", "", false
	})
	testutil.Git(t, s.seed, "push", "-q", "origin", "--delete", first.Branch)
	if _, err := s.svc.SetStatus(t.Context(), tk.ID, ticket.StatusReady); err != nil {
		t.Fatal(err)
	}
	s.session.work, s.driver.Gate = goodWork(t), &gate.Gate{}
	return tk, first
}

// A clone whose config hides its branch, which holds two commits, and whose
// HEAD is detached at its base is spared by the next run's sweep: the branch
// is not advertised.
func TestAHiddenBranchWithAHeadAtTheBaseIsSpared(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, first := failedWithItsCloneAsked(t, s)
	testutil.Git(t, first.Clone, "config", "transfer.hideRefs", "refs/heads/"+first.Branch)
	testutil.Git(t, first.Clone, "checkout", "-q", "--detach", "HEAD~2")
	if second, err := s.driver.Run(t.Context(), tk.ID); err != nil || second.Status != ticket.StatusInReview || !isDir(first.Clone) {
		t.Errorf("the second run: %+v, %v; the first run's clone there %v", second, err, isDir(first.Clone))
	}
}

// A clone whose upload-pack does not answer, its HEAD a named pipe, which git
// opens and waits on, is spared by the next run's sweep within the question's
// bound, here shortened, and the run goes on to its claim and its pull
// request.
func TestAClonesQuestionUnansweredWithinItsBoundSparesIt(t *testing.T) {
	was := askTimeout
	askTimeout = 2 * time.Second
	t.Cleanup(func() { askTimeout = was })
	s := newScratch(t, nil)
	tk, first := failedWithItsCloneAsked(t, s)
	head := filepath.Join(first.Clone, ".git", "HEAD")
	if err := os.Remove(head); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(head, 0o600); err != nil {
		t.Fatal(err)
	}
	type ended struct {
		res Result
		err error
	}
	done := make(chan ended, 1)
	started := time.Now()
	go func() {
		res, err := s.driver.Run(t.Context(), tk.ID)
		done <- ended{res, err}
	}()
	select {
	case e := <-done:
		if e.err != nil || e.res.Status != ticket.StatusInReview || !isDir(first.Clone) {
			t.Errorf("the second run: %+v, %v; the first run's clone there %v", e.res, e.err, isDir(first.Clone))
		}
		t.Logf("the second run took %s, the question's bound %s", time.Since(started), askTimeout)
	case <-time.After(2 * time.Minute):
		t.Fatal("the second run did not end: the sweep's question waits on the clone")
	}
}

// The move to verifying is held to the salvage's bound, here shortened, which
// counts from the run's stop, here at the session's end: the records lock held
// past it ends the run at collect with its commit verified, the write cut
// short at the bound and not at the lock's own wait, after which the run would
// have gone on, and said so in the bound's own words. With nothing stopping
// the run, the write waits on the lock past that bound, under the run's own,
// and the run reaches its pull request.
func TestTheVerifyingWriteIsHeldToTheSalvagesBound(t *testing.T) {
	was := salvageTimeout
	salvageTimeout = 3 * time.Second
	t.Cleanup(func() { salvageTimeout = was })
	for _, stop := range []bool{true, false} {
		t.Run(map[bool]string{true: "a stop at the session's end", false: "nothing stopping the run"}[stop], func(t *testing.T) {
			s := newScratch(t, nil)
			tk := s.ticket(goodBody)
			work := goodWork(t)
			s.session.work = func(spec runner.RunSpec) {
				work(spec)
				lock, err := os.OpenFile(s.p.RecordsLock("proj"), os.O_CREATE|os.O_RDWR, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
					t.Fatal(err)
				}
				time.AfterFunc(salvageTimeout+3*time.Second, func() { lock.Close() })
				if stop {
					s.cancel()
				}
			}
			res, err := s.driver.Run(s.ctx, tk.ID)
			if !stop {
				if err != nil || res.Status != ticket.StatusInReview || len(s.host.opened) != 1 {
					t.Errorf("the run: %+v, %v", res, err)
				}
				return
			}
			rec, rerr := s.svc.Store.ReadRun(res.RunID)
			if err == nil || rerr != nil || rec.Failure == nil || rec.Failure.Stage != StageCollect || rec.VerifiedCommit == "" ||
				!strings.Contains(rec.Failure.Reason, "the ticket could not be moved to verifying: waiting for the records of project proj: the salvage's bound passed") || len(s.host.opened) != 0 {
				t.Errorf("the run: %+v, %v; its record %+v, %v", res, err, rec, rerr)
			}
		})
	}
}

// A success the wall clock finds past the run's bound after its push, though
// not at the session's boundary, fails at the gate with the time limit's
// cause, its branch at origin, and the gate judges nothing.
func TestTheWallClockPastTheBoundAfterThePushFailsAtTheGate(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	gated := 0
	s.driver.Gate = countingGate{inner: &gate.Gate{}, runs: &gated}
	s.limit(tk.ID, config.Limits{Timeout: config.Duration(time.Minute), CheckTimeout: config.Duration(time.Minute), RunTimeout: config.Duration(10 * time.Minute)})
	// The record's start is the first reading, the session's boundary the
	// second, and the boundary after the push the third, which the machine
	// woke past the bound for.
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
	res, err := s.driver.Run(s.ctx, tk.ID)
	rec, rerr := s.svc.Store.ReadRun(res.RunID)
	if err == nil || rerr != nil || rec.Failure == nil || rec.Failure.Stage != StageGate || rec.Failure.Cause != ticket.CauseTimeLimit || !rec.Pushed ||
		testutil.GitOut(t, s.remote, "rev-parse", "refs/heads/"+rec.Branch) != rec.VerifiedCommit || gated != 0 || len(s.host.opened) != 0 {
		t.Errorf("the run: %+v, %v; its record %+v, %v; gated %d", res, err, rec, rerr, gated)
	}
}

// A launch that ends with no result, its stand-in session having written to
// its standard error and printed none, fails at session with the end of that
// standard error quoted through launchSaid in the failure's reason, the
// record, and the ticket's comment: without saasy's sweep line, and with no
// part of a held secret that the tail's six-hundred-rune cut falls inside. The
// control: a cut before the search leaves the secret's end.
func TestALaunchWithNoResultQuotesItsStandardErrorsTail(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	const said = "error: the vendor answered 529, overloaded, and the CLI gave up"
	after := strings.Repeat("z", lastMessageMax-10-1-len(said)) + "\n" + said + "\n"
	var path string
	s.session.work = nil
	s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
		path = filepath.Join(spec.RunDir, "stderr.log")
		written := strings.Repeat("w", 3000) + testLogin + after + policy.SweepLine(0, true, nil) + "\n"
		if err := os.WriteFile(path, []byte(written), 0o600); err != nil {
			t.Fatal(err)
		}
		return runner.RunResult{SessionID: spec.RunID, Duration: time.Second, ExitStatus: 1, End: runner.EndVendor, StderrPath: path, StreamPath: filepath.Join(spec.RunDir, "stream.jsonl")},
			fmt.Errorf("claude code exited with status 1 and no result message; its standard error is in %s", path)
	}
	res, err := s.driver.Run(t.Context(), tk.ID)
	rec, rerr := s.svc.Store.ReadRun(res.RunID)
	if err == nil || rerr != nil || res.Failure == nil || res.Failure.Stage != StageSession || rec.Failure == nil || rec.SessionEnd != ticket.SessionServer {
		t.Fatalf("the run: %+v, %v; its record %+v, %v", res, err, rec, rerr)
	}
	local, lerr := kept(s.p, res.RunID)
	if lerr != nil || local.Failure == nil {
		t.Fatalf("this machine's copy of the record: %+v, %v", local, lerr)
	}
	// Of the secret's place, the last ten runes of what took it, its name.
	removed := []rune("[" + s.driver.Secrets.held()[0].name + " removed]")
	tail := "; its standard error ends: ..." + string(removed[len(removed)-10:]) + strings.TrimSuffix(strings.ReplaceAll(after, "\n", " "), " ")
	got := s.read(tk.ID)
	for what, text := range map[string]string{"the failure's reason": res.Failure.Reason, "the record": rec.Failure.Reason, "this machine's copy": local.Failure.Reason,
		"the ticket's comment": got.Comments[len(got.Comments)-1].Text, "the error": err.Error()} {
		if !strings.Contains(text, "no result message; its standard error is in "+path+tail+". ") || strings.Contains(text, testLogin[:5]) ||
			strings.Contains(text, testLogin[len(testLogin)-8:]) || strings.Contains(text, "saasy-sweep") {
			t.Errorf("%s: %q", what, text)
		}
	}
	if runes := []rune(strings.TrimSpace(strings.ReplaceAll(testLogin+after, "\n", " "))); !strings.Contains(string(runes[len(runes)-lastMessageMax:]), testLogin[len(testLogin)-8:]) {
		t.Error("the control: a cut before the search leaves nothing of the secret")
	}
}

// standInGit puts a stand-in git first on the PATH, which runs the real one
// for every call but the reading of a file's content, the search's, where it
// runs onBlob, sh, first.
func standInGit(t *testing.T, onBlob string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	stand := "#!/bin/sh\ncase \" $* \" in\n*\" cat-file blob \"*) " + onBlob + " ;;\nesac\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(stand), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A branch whose search the salvage's bound, here shortened, cuts short fails
// at secret-scan with nothing pushed, its reason saying that the search did
// not finish within the salvage's bound and that the verified commit waits in
// the run's clone, which the Builder's next run spares (unsearched); the clone
// is there, at that commit. The bound counts from the run's stop, here at the
// session's end, whose cause the failure carries. The search is made slow by a
// stand-in git (standInGit), which waits on the reading of a file's content
// until the bound stops it.
func TestASearchTheSalvagesBoundCutsShortIsSaid(t *testing.T) {
	was := salvageTimeout
	salvageTimeout = 5 * time.Second
	t.Cleanup(func() { salvageTimeout = was })
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	work := goodWork(t)
	s.session.work = func(spec runner.RunSpec) {
		work(spec)
		s.cancel()
	}
	standInGit(t, "exec sleep 600")
	res, err := s.driver.Run(s.ctx, tk.ID)
	rec, rerr := s.svc.Store.ReadRun(res.RunID)
	if err == nil || rerr != nil || rec.Failure == nil || rec.Failure.Stage != StageScan || rec.VerifiedCommit == "" || rec.Pushed || s.onRemote(rec.Branch) || len(s.host.opened) != 0 ||
		rec.Failure.Cause != ticket.CauseInterrupt {
		t.Fatalf("the run: %+v, %v; its record %+v, %v", res, err, rec, rerr)
	}
	for _, want := range []string{
		"the search of the branch's commits for the secrets the run holds did not finish within the salvage's bound of 5s, so it is not pushed (",
		"Its verified commit " + shortCommit(rec.VerifiedCommit) + " waits in the run's clone, which the Builder's next run spares",
	} {
		if !strings.Contains(rec.Failure.Reason, want) {
			t.Errorf("the reason lacks %q: %q", want, rec.Failure.Reason)
		}
	}
	if !isDir(res.Clone) || testutil.GitOut(t, res.Clone, "rev-parse", "HEAD") != rec.VerifiedCommit {
		t.Errorf("the run's clone %s does not hold the verified commit %s", res.Clone, rec.VerifiedCommit)
	}
}

// heldSearch puts a stand-in git first on the PATH (standInGit) whose first
// reading of a file's content, the search's, makes the folder started and
// waits until release is called.
func heldSearch(t *testing.T) (started string, release func()) {
	dir := t.TempDir()
	started, released := filepath.Join(dir, "started"), filepath.Join(dir, "released")
	standInGit(t, "if mkdir '"+started+"' 2>/dev/null; then while [ ! -e '"+released+"' ]; do sleep 0.1; done; fi")
	return started, func() {
		if err := os.WriteFile(released, nil, 0o600); err != nil {
			t.Error(err)
		}
	}
}

// The salvage's five minutes, here shortened, count from the moment the run's
// context ends. A successful session's search held past that bound with
// nothing stopping the run goes on under the run's own bound: the run pushes
// and its gate judges it. A stop during that search, once the bound had passed
// from the salvage's start, leaves the salvage its bound from the stop, and
// the run fails at the gate with the interrupt's cause once the branch is at
// origin; the deadline passing during it does the same with the time limit's
// cause. The search is held by a stand-in git (heldSearch), let go once the
// row's stop has come.
func TestTheSalvageOfASuccessIsBoundFromTheRunsEnd(t *testing.T) {
	was := salvageTimeout
	salvageTimeout = 3 * time.Second
	t.Cleanup(func() { salvageTimeout = was })
	const runTimeout = 12 * time.Second
	for _, c := range []struct {
		name, cause, said string
	}{
		{"nothing stopping the run", "", ""},
		{"a stop during the search", ticket.CauseInterrupt, "the run was interrupted. "},
		{"the deadline during the search", ticket.CauseTimeLimit, "the run's time limit of 12s passed. "},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newScratch(t, nil)
			tk := s.ticket(goodBody)
			gated := 0
			s.driver.Gate = countingGate{inner: &gate.Gate{}, runs: &gated}
			var deadline time.Time
			if c.cause == ticket.CauseTimeLimit {
				s.limit(tk.ID, config.Limits{Timeout: config.Duration(time.Second), CheckTimeout: config.Duration(time.Second), RunTimeout: config.Duration(runTimeout)})
				s.driver.Started = time.Now()
				deadline = s.driver.Started.Add(runTimeout)
			}
			started, release := heldSearch(t)
			type ended struct {
				res Result
				err error
			}
			done := make(chan ended, 1)
			go func() {
				res, err := s.driver.Run(s.ctx, tk.ID)
				done <- ended{res, err}
			}()
			var held time.Time
			for give := time.After(2 * time.Minute); held.IsZero(); {
				select {
				case e := <-done:
					t.Fatalf("the run ended before its search: %+v, %v", e.res, e.err)
				case <-give:
					t.Fatal("the run's search did not begin")
				case <-time.After(50 * time.Millisecond):
					if _, err := os.Stat(started); err == nil {
						held = time.Now()
					}
				}
			}
			// Past the bound from the search's start, and so from the
			// salvage's, which began before it.
			time.Sleep(time.Until(held.Add(salvageTimeout + time.Second)))
			switch c.cause {
			case ticket.CauseInterrupt:
				s.cancel()
				time.Sleep(500 * time.Millisecond)
			case ticket.CauseTimeLimit:
				if time.Until(deadline) <= 0 {
					t.Fatalf("the search began %s before the run's deadline, too late for the bound to pass from it first", deadline.Sub(held))
				}
				time.Sleep(time.Until(deadline) + 500*time.Millisecond)
			}
			release()
			var e ended
			select {
			case e = <-done:
			case <-time.After(2 * time.Minute):
				t.Fatal("the run did not end once its search was let go")
			}
			rec, rerr := s.svc.Store.ReadRun(e.res.RunID)
			if rerr != nil || !rec.Pushed || testutil.GitOut(t, s.remote, "rev-parse", "refs/heads/"+rec.Branch) != rec.VerifiedCommit {
				t.Fatalf("the run: %+v, %v; its record %+v, %v", e.res, e.err, rec, rerr)
			}
			if c.cause == "" {
				if e.err != nil || e.res.Status != ticket.StatusInReview || rec.Failure != nil || gated != 1 || len(s.host.opened) != 1 {
					t.Errorf("the run: %+v, %v; its failure %+v; gated %d", e.res, e.err, rec.Failure, gated)
				}
				return
			}
			if e.err == nil || rec.Failure == nil || rec.Failure.Stage != StageGate || rec.Failure.Cause != c.cause || !strings.HasPrefix(rec.Failure.Reason, c.said) ||
				gated != 0 || len(s.host.opened) != 0 {
				t.Errorf("the run: %+v, %v; its failure %+v; gated %d", e.res, e.err, rec.Failure, gated)
			}
		})
	}
}

// A pull request the host answers is at another head than the verified commit
// fails the run at pull-request, the reason naming both, and the ticket is not
// moved to in_review. Its record names the pull request opened, as every end
// after OpenPR does.
func TestAPullRequestAtAnotherHeadFailsTheRun(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.host.head = strings.Repeat("e", 40)
	res, err := s.driver.Run(s.ctx, tk.ID)
	rec, rerr := s.svc.Store.ReadRun(res.RunID)
	if err == nil || rerr != nil || rec.Failure == nil || rec.Failure.Stage != StagePR || rec.PRURL != scratchPR || s.read(tk.ID).Status != ticket.StatusFailed ||
		!strings.Contains(rec.Failure.Reason, "the pull request "+scratchPR+" is open, and the host answers its head as "+s.host.head+", not the verified commit "+rec.VerifiedCommit) {
		t.Errorf("the run: %+v, %v; its record %+v, %v", res, err, rec, rerr)
	}
	// Said on the pull request, and nothing of origin claimed on the ticket.
	got := s.read(tk.ID)
	if last := got.Comments[len(got.Comments)-1].Text; len(s.host.commented) != 1 || !strings.Contains(s.host.commented[0], rec.VerifiedCommit+", and the host answers this pull request's head as "+s.host.head) || strings.Contains(last, "is at origin at") {
		t.Errorf("said on the pull request %q; the ticket's comment %q", s.host.commented, last)
	}
}
