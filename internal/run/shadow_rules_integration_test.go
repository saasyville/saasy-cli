//go:build integration

package run

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// vendorEnded is a session's result the server ended, failed during its
// execution: the table sends it again.
func vendorEnded(spec runner.RunSpec) (runner.RunResult, error) {
	r := goodResult(spec)
	r.Failed, r.Outcome = true, "error_during_execution"
	return r, nil
}

// atTurns is a session's result at its turns, a cap a gate-again takes up.
func atTurns(spec runner.RunSpec) (runner.RunResult, error) {
	r := goodResult(spec)
	r.Failed, r.Outcome = true, "error_max_turns"
	return r, nil
}

// allRuns are ticket id's records, real and shadow.
func (s *scratch) allRuns(id string) []*ticket.RunRecord {
	return append(s.svc.Store.RunsOf(id), s.svc.Store.ShadowsOf(id)...)
}

// shadowNow is ticket id's shadow as its records say it now (ShadowOf).
func (s *scratch) shadowNow(id string) Shadowing {
	return ShadowOf(s.read(id), s.allRuns(id), s.svc.Machine)
}

// onOrigin is the commit origin holds branch at, "" where it holds none.
func (s *scratch) onOrigin(branch string) string {
	return testutil.GitOut(s.t, s.remote, "for-each-ref", "--format=%(objectname)", "refs/heads/"+branch)
}

// settlePull plays the daemon's poll on the real pull request of tk, its run
// real: a merge, the ticket done, or a close without merging, its run failed
// at the review.
func (s *scratch) settlePull(tk *ticket.Ticket, real *ticket.RunRecord, merged bool) {
	s.t.Helper()
	polled, to := *s.record(real.RunID), ticket.StatusDone
	if merged {
		polled.MergedCommit = strings.Repeat("f", 40)
	} else {
		polled.Failure, to = &ticket.RunFailure{Stage: StageReview, Reason: "the pull request was closed without merging"}, ticket.StatusFailed
	}
	if _, err := s.svc.As(config.ActorSaasy, real.RunID).TransitionLatest(s.t.Context(), tk.ID, ticket.StatusInReview, to, "the pull request settled", &polled); err != nil {
		s.t.Fatal(err)
	}
}

// refusedAs fails where err is not a shadow's refusal of code.
func refusedAs(t *testing.T, what string, err error, code ShadowRefusal) {
	t.Helper()
	var refused *ShadowRefusedError
	if !errors.As(err, &refused) || refused.Code != code {
		t.Errorf("%s: %v, want refused as %s", what, err, code)
	}
}

// The records alone are written here: each code is what the command makes of
// them. A command left out of a row would start a run, write a continuation,
// or be refused for another cause than the row's.
func TestEveryCommandOfAShadowGivesOneCauseOneCode(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, real := s.shadowed()
	const session, again, ready, asGateAgain = "a session's run", "a gate-again", "continued as a ready", "continued as a gate-again"
	asked := map[string]func(id, name string) error{
		session: func(id, name string) error { _, err := s.driver.Shadow(t.Context(), id, name); return err },
		again:   func(id, name string) error { _, err := s.driver.ShadowGateAgain(t.Context(), id, name); return err },
		ready: func(id, _ string) error {
			_, err := s.svc.ContinueShadow(t.Context(), id, ticket.ContinueReady, "")
			return err
		},
		asGateAgain: func(id, _ string) error {
			_, err := s.svc.ContinueShadow(t.Context(), id, ticket.ContinueGateAgain, "")
			return err
		},
	}
	codes := func(what, id, name string, want map[string]cli.ErrorCode) {
		t.Helper()
		for command, code := range want {
			if err := asked[command](id, name); err == nil || cli.ValuesOf(err).Code != code {
				t.Errorf("%s, %s: %v, want the code %s", what, command, err, code)
			}
		}
	}
	all := func(code cli.ErrorCode) map[string]cli.ErrorCode {
		return map[string]cli.ErrorCode{session: code, again: code, ready: code, asGateAgain: code}
	}

	unclaimed := s.ticket(goodBody)
	codes("no mark", unclaimed.ID, "web", all("shadow-not-marked"))
	s.set(unclaimed.ID, func(x *ticket.Ticket) { x.Shadow = "web" })
	codes("no real run yet", unclaimed.ID, "web", map[string]cli.ErrorCode{session: "shadow-without-real-run", again: "shadow-never-ran", ready: "shadow-never-ran", asGateAgain: "shadow-never-ran"})
	codes("another Builder's mark", tk.ID, "api", map[string]cli.ErrorCode{session: "shadow-marked-for-another-builder", again: "shadow-marked-for-another-builder"})
	codes("a real run and no shadow's", tk.ID, "web", map[string]cli.ErrorCode{again: "shadow-never-ran", ready: "shadow-never-ran", asGateAgain: "shadow-never-ran"})

	const away = "shadow-gate-again-on-another-machine"
	notPushed := func(r *ticket.RunRecord) {
		r.Status, r.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: StagePush, Reason: "the host answered 503"}
	}
	for _, row := range []struct {
		name  string
		write func(*ticket.RunRecord)
		want  map[string]cli.ErrorCode
	}{
		{"going", func(r *ticket.RunRecord) { r.Status, r.EndedAt = ticket.StatusInProgress, nil }, all("shadow-already-running")},
		{"done", func(r *ticket.RunRecord) { r.Status = ticket.StatusDone }, all("shadow-already-done")},
		{"waits, and no run of it can be taken up", func(r *ticket.RunRecord) { r.SessionEnd = ticket.SessionDeclared },
			map[string]cli.ErrorCode{session: "shadow-waits-to-be-continued", again: "shadow-waits-to-be-continued", asGateAgain: "shadow-takes-no-gate-again"}},
		{"waits, its commit elsewhere", func(r *ticket.RunRecord) { r.Machine = "host-b" },
			map[string]cli.ErrorCode{session: "shadow-waits-to-be-continued", again: "shadow-waits-to-be-continued", asGateAgain: away}},
		{"continued as a gate-again, its commit elsewhere", func(r *ticket.RunRecord) {
			r.Machine, r.Continuation = "host-b", &ticket.ShadowContinuation{As: ticket.ContinueGateAgain, At: time.Now().UTC(), By: "chief"}
		}, map[string]cli.ErrorCode{session: away, again: away, asGateAgain: away}},
		{"a push failed elsewhere", func(r *ticket.RunRecord) { notPushed(r); r.Machine = "host-b" },
			map[string]cli.ErrorCode{session: away, again: away, asGateAgain: away}},
		{"a push failed here", notPushed, map[string]cli.ErrorCode{session: "shadow-owed-gate-again", ready: "shadow-not-waiting", asGateAgain: "shadow-not-waiting"}},
		{"a push failed here, and no record of its real run", func(r *ticket.RunRecord) { notPushed(r); r.ShadowOf = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d9e99" },
			map[string]cli.ErrorCode{session: "shadow-real-run-record-missing", again: "shadow-real-run-record-missing"}},
		{"owed a session's run", func(r *ticket.RunRecord) {
			r.Status, r.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: StageLaunch, Reason: "no proof"}
		}, map[string]cli.ErrorCode{again: "shadow-owed-no-gate-again", ready: "shadow-not-waiting", asGateAgain: "shadow-not-waiting"}},
		{"continued as a ready", func(r *ticket.RunRecord) {
			r.Continuation = &ticket.ShadowContinuation{As: ticket.ContinueReady, At: time.Now().UTC(), By: "chief"}
		}, map[string]cli.ErrorCode{again: "shadow-owed-no-gate-again", ready: "shadow-already-continued", asGateAgain: "shadow-already-continued"}},
	} {
		start := time.Now().UTC().Add(-time.Hour)
		end := start.Add(time.Minute)
		rec := &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d9e01", Ticket: tk.ID, RunEntry: real.RunEntry, Attempt: ticket.AttemptShadow, Level: real.Level, Tier: real.Tier,
			StartedAt: start, EndedAt: &end, Limits: real.Limits, Machine: s.svc.Machine, Status: ticket.StatusBlocked, SessionEnd: ticket.SessionOwnTimeLimit,
			BuilderPart: ticket.BuilderPart{Builder: "web", ShadowOf: real.RunID, Branch: "shadow/web/" + tk.ID, BaseCommit: real.BaseCommit, VerifiedCommit: strings.Repeat("c", 40), Pushed: true}}
		row.write(rec)
		if rec.Failure != nil {
			rec.SessionEnd, rec.Pushed = ticket.SessionSuccess, false
		}
		if err := s.svc.As(config.ActorSaasy, rec.RunID).WriteRun(t.Context(), rec); err != nil {
			t.Fatalf("%s: %v", row.name, err)
		}
		codes(row.name, tk.ID, "web", row.want)
	}
	if runs := s.svc.Store.ShadowsOf(tk.ID); len(runs) != 1 {
		t.Errorf("a refused command wrote a run: %d records", len(runs))
	}
	s.settlePull(tk, real, true)
	codes("the real pull request settled", tk.ID, "web", all("shadow-pull-request-settled"))
}

// Once a ticket's real pull request has merged, or closed without merging,
// no run of its shadow starts again: a shadow going at the merge runs to its
// end, judged by the table as any end is (again, again from its branch, or a
// gate-again), and then is settled, owed nothing, its session run and its
// gate-again each refused for it, and its continuation refused, nothing
// started.
func TestNoRunOfAShadowStartsOnceItsRealPullRequestSettles(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name    string
		verdict string
		merged  bool
		work    func(t *testing.T, s *scratch) func(runner.RunSpec)
		result  func(runner.RunSpec) (runner.RunResult, error)
	}{
		{"again, merged", VerdictAgain, true, nil, vendorEnded},
		{"again, closed without merging", VerdictAgain, false, nil, vendorEnded},
		{"again from its branch, merged", VerdictFromBranch, true, func(t *testing.T, s *scratch) func(runner.RunSpec) {
			return func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on Zorblax\n") }
		}, nil},
		{"a gate-again, merged", VerdictGateAgain, true, func(t *testing.T, s *scratch) func(runner.RunSpec) {
			return func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "the work\n"); s.host.ended = true }
		}, nil},
	} {
		s := newScratch(t, nil)
		tk, real := s.shadowed()
		s.driver.Charter.PrivateWords = []string{"zorblax"}
		s.host.credErr = errors.New("minting a token: GitHub answered 503")
		s.session.work = func(spec runner.RunSpec) {
			if row.work != nil {
				row.work(t, s)(spec)
			}
			s.settlePull(tk, real, row.merged)
		}
		s.session.result = row.result
		res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
		s.host.credErr, s.host.ended = nil, false
		if rec := s.record(res.RunID); rec.Status == ticket.StatusInProgress || Judge(rec).Verdict != row.verdict {
			t.Fatalf("%s: the shadow going at the settle did not run to its end so judged: %+v", row.name, rec)
		}
		if now := s.shadowNow(tk.ID); !now.Settled || now.Next != "" || now.Waits {
			t.Errorf("%s: %+v", row.name, now)
		}
		sessions := s.session.launched
		_, err := s.driver.Shadow(t.Context(), tk.ID, "web")
		refusedAs(t, row.name+", a session run", err, ShadowRefusedSettled)
		_, err = s.driver.ShadowGateAgain(t.Context(), tk.ID, "web")
		refusedAs(t, row.name+", a gate-again", err, ShadowRefusedSettled)
		var refused *ticket.ContinueRefusedError
		if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, ""); !errors.As(err, &refused) || refused.Code != ticket.RefusedSettled {
			t.Errorf("%s, a continuation: %v", row.name, err)
		}
		if s.session.launched != sessions || len(s.svc.Store.ShadowsOf(tk.ID)) != 1 {
			t.Errorf("%s: a run started after the settle", row.name)
		}
	}
}

// A shadow's run that continues its branch, whose session the server or an
// interrupt ended with nothing committed, is sent back as a real round is: not
// judged, no retry spent, its run counted, and the next run continues the
// branch from the same commit, its input taken from the run the cut-short one
// continued: the question and its answer after a question answered, and the
// gate's report after a gate failure the work can mend. Its round's runs
// count it: the one run since a ready, or both runs with none.
func TestAContinuedShadowCutShortIsSentBackWithItsInput(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name  string
		first func(t *testing.T) func(runner.RunSpec)
		ready string
		holds []string
		runs  int
	}{
		{"a question answered", func(t *testing.T) func(runner.RunSpec) {
			return func(spec runner.RunSpec) {
				builderCommit(t, spec, "half.txt", "half of it\n")
				bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonSpecQuestion, "statement": "the Interfaces section", "detail": "which form of the call?"})
			}
		}, "Use the second form of the call.", []string{"which form of the call?", "Use the second form of the call."}, 1},
		{"a gate failure the work mends", func(t *testing.T) func(runner.RunSpec) {
			return func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on Zorblax\n") }
		}, "", []string{"The branch failed its own gate", "leak-scan"}, 2},
	} {
		s := newScratch(t, nil)
		tk, _ := s.shadowed()
		s.driver.Charter.PrivateWords = []string{"zorblax"}
		s.session.work = row.first(t)
		first, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
		ended := s.record(first.RunID)
		if row.ready != "" {
			if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, row.ready); err != nil {
				t.Fatal(err)
			}
		}
		s.session.work, s.session.result = nil, vendorEnded
		cut, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
		rec := s.record(cut.RunID)
		now := s.shadowNow(tk.ID)
		if !ShadowSentBack(rec) || rec.ContinuedCommit != ended.VerifiedCommit || !now.SentBack || now.Next != ShadowBranch || now.Retries != 0 || now.Runs != row.runs || now.Input.RunID != ended.RunID {
			t.Fatalf("%s: the cut-short run %+v, judged %+v", row.name, rec, now)
		}
		s.session.result = nil
		s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on the base\n") }
		next, err := s.driver.Shadow(t.Context(), tk.ID, "web")
		if err != nil || next.Status != ticket.StatusDone || s.record(next.RunID).ContinuedCommit != ended.VerifiedCommit || s.record(next.RunID).ShadowContinues != cut.RunID {
			t.Fatalf("%s: the run after it: %+v, %v", row.name, next, err)
		}
		prompt := s.session.spec.Prompt
		start, end := strings.Index(prompt, fmt.Sprintf(roundRule, next.RunID)), strings.Index(prompt, fmt.Sprintf(roundEndRule, next.RunID))
		for _, want := range row.holds {
			if start < 0 || end < start || !strings.Contains(prompt[start:end], want) {
				t.Errorf("%s: the next run's input lacks %q:\n%s", row.name, want, prompt)
			}
		}
	}
}

// A shadow whose session the server ended after it committed pushes what it
// committed, as a real run's unfinished end does, and the table sends it
// again: its next run continues its own branch at the pushed commit, as a
// real run's again continues the ticket's branch, a retry spent on it.
func TestAVendorsEndWithCommitsIsContinuedFromItsBranch(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	s.session.result = vendorEnded
	res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	ended := s.record(res.RunID)
	if ended.Status != ticket.StatusFailed || ended.Failure == nil || ended.Failure.Stage != StageSession || !ended.Pushed || s.onOrigin(ended.Branch) != ended.VerifiedCommit ||
		Judge(ended).Verdict != VerdictAgain || s.shadowNow(tk.ID).Next != ShadowBranch {
		t.Fatalf("the vendor's end with commits: %+v, judged %+v", ended, s.shadowNow(tk.ID))
	}
	s.session.result = nil
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "next.txt", "the next run's\n") }
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	rec := s.record(res.RunID)
	if err != nil || rec.Status != ticket.StatusDone || rec.ContinuedCommit != ended.VerifiedCommit || rec.ShadowContinues != ended.RunID {
		t.Errorf("the run that continues its branch: %+v, %v", rec, err)
	}
	if now := ShadowNow(s.svc.Store.ShadowsOf(tk.ID), s.svc.Machine); now.Retries != 1 || now.Runs != 2 {
		t.Errorf("its counts: %+v", now)
	}
}

// A shadow whose last record was written at records version 6 by the rules
// before, its end then a declaration recorded blocked with nothing pushed, or
// a gate failure never pushed, is continued with what its end was: its next
// run, a new one from its base, is handed the declaration's end and its words
// as a declared end is carried, or the gate's report, the answer given with
// its continuation beside either.
func TestAShadowRecordedBeforeVersion7IsContinuedWithItsEnd(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name  string
		end   func(r *ticket.RunRecord)
		holds []string
	}{
		{"a declaration recorded blocked", func(r *ticket.RunRecord) {
			r.Status, r.SessionEnd, r.Declared, r.LastMessage = ticket.StatusBlocked, ticket.SessionDeclared, bridge.ReasonCannotComplete, "the call's form is not said"
		}, []string{"the call's form is not said", bridge.ReasonCannotComplete}},
		{"a gate failure never pushed", func(r *ticket.RunRecord) {
			r.Status, r.SessionEnd, r.VerifiedCommit = ticket.StatusFailed, ticket.SessionSuccess, strings.Repeat("c", 40)
			r.Failure = &ticket.RunFailure{Stage: StageGate, Reason: "the gate failed test"}
			r.Gate = []ticket.GateResult{{Check: "test", Passed: false, Mend: ticket.MendWork}}
		}, []string{"failed its gate and its branch never reached origin", "verified it at commit", "and never pushed it", "`test` (the work's to mend)"}},
	} {
		s := newScratch(t, nil)
		tk, real := s.shadowed()
		old := &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8e01", Ticket: tk.ID, RunEntry: real.RunEntry, Attempt: ticket.AttemptShadow, Level: real.Level, Tier: real.Tier,
			StartedAt: time.Now().UTC().Add(-time.Hour), Limits: real.Limits, Machine: s.svc.Machine,
			BuilderPart: ticket.BuilderPart{Builder: "web", ShadowOf: real.RunID, Branch: "shadow/web/" + tk.ID, BaseCommit: real.BaseCommit, Gate: []ticket.GateResult{}}}
		row.end(old)
		end := old.StartedAt.Add(time.Minute)
		old.EndedAt = &end
		if err := s.svc.As(config.ActorSaasy, old.RunID).WriteRun(t.Context(), old); err != nil {
			t.Fatal(err)
		}
		path := s.svc.Store.RunPath(old.RunID)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		at := fmt.Sprintf(`"schema_version": %d`, ticket.SchemaVersion)
		if err := os.WriteFile(path, []byte(strings.Replace(string(raw), at, `"schema_version": 6`, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, s.p.Records("proj"), "commit", "-q", "-a", "-m", "a shadow recorded at version 6")
		if got := s.record(old.RunID); got.Written != 6 || !s.shadowNow(tk.ID).Waits {
			t.Fatalf("%s: the version 6 record as read: %+v, judged %+v", row.name, got, s.shadowNow(tk.ID))
		}
		const answer = "the second form of the call"
		if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, answer); err != nil {
			t.Fatal(err)
		}
		s.session.work = goodWork(t)
		res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
		if rec := s.record(res.RunID); err != nil || rec.ShadowContinues != old.RunID || rec.ContinuedCommit != "" {
			t.Fatalf("%s: the continued run: %+v, %v", row.name, rec, err)
		}
		prompt := s.session.spec.Prompt
		for _, want := range append(row.holds, answer) {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s: the continued run's prompt lacks %q:\n%s", row.name, want, prompt)
			}
		}
	}
}

// A shadow's gate-again past its bound before its push fails at the push,
// checked on the run's own context, nothing pushed, as a real gate-again does.
func TestAShadowsGateAgainPastItsBoundFailsAtItsPush(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	s.host.credErr = errors.New("minting a token: GitHub answered 503")
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "the work\n"); s.host.ended = true }
	failed, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	s.host.credErr, s.host.ended = nil, false
	if rec := s.record(failed.RunID); rec.Failure == nil || rec.Failure.Stage != StagePush || s.shadowNow(tk.ID).Next != ShadowGateAgain {
		t.Fatalf("the push that did not go through: %+v", rec)
	}
	branch := s.record(failed.RunID).Branch
	start, calls := time.Now().UTC(), 0
	s.driver.now = func() time.Time {
		calls++
		if calls == 1 {
			return start
		}
		return start.Add(48 * time.Hour)
	}
	res, err := s.driver.ShadowGateAgain(t.Context(), tk.ID, "web")
	rec := s.record(res.RunID)
	if err == nil || rec.Failure == nil || rec.Failure.Stage != StagePush || rec.Failure.Cause != ticket.CauseTimeLimit || !strings.Contains(rec.Failure.Reason, "passed by the wall clock") || rec.Pushed || s.onOrigin(branch) != "" {
		t.Errorf("a gate-again past its bound: %+v, %v; origin holds %q", rec, err, s.onOrigin(branch))
	}
}

// A capped shadow, continued as a ready, whose run commits nothing on the
// capped commit, waits; continued as a gate-again, it takes up the capped
// run's commit, verified again from origin, as a real gate-again takes it up
// after a round that committed nothing, nothing pushed again, and ends done.
func TestAShadowsCappedCommitIsJudgedAgainAfterARunThatCommittedNothing(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, real := s.shadowed()
	s.session.result = atTurns
	res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	capped := s.record(res.RunID)
	if !CapEnded(capped) {
		t.Fatalf("the capped shadow: %+v", capped)
	}
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, ""); err != nil {
		t.Fatal(err)
	}
	s.session.work, s.session.result = nil, nil
	res, _ = s.driver.Shadow(t.Context(), tk.ID, "web")
	empty := s.record(res.RunID)
	if !shadowEmptyRound(empty) || empty.ContinuedCommit != capped.VerifiedCommit || !s.shadowNow(tk.ID).Waits {
		t.Fatalf("the run that committed nothing: %+v", empty)
	}
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueGateAgain, ""); err != nil {
		t.Fatal(err)
	}
	sessions := s.session.launched
	res, err := s.driver.ShadowGateAgain(t.Context(), tk.ID, "web")
	rec := s.record(res.RunID)
	if err != nil || rec.Status != ticket.StatusDone || rec.Continues != capped.RunID || rec.ShadowContinues != empty.RunID || rec.VerifiedCommit != capped.VerifiedCommit ||
		rec.ShadowOf != real.RunID || s.session.launched != sessions || s.onOrigin(capped.Branch) != capped.VerifiedCommit {
		t.Errorf("the gate-again of the capped commit: %+v, %v", rec, err)
	}
}

// A shadow's first run takes its first real run's recorded limits, and every
// later run the ticket's as they stand at its start: a gate failure on the
// diff's limit, a check only the Chief mends, waits; once the Chief raises the
// ticket's limit, a gate-again, and in another world a run continuing the
// branch, is judged by the raised one and passes.
func TestAShadowsLaterRunsTakeTheTicketsLimitsAsTheyStand(t *testing.T) {
	t.Parallel()
	for _, as := range []ticket.ContinueAs{ticket.ContinueGateAgain, ticket.ContinueReady} {
		s := newScratch(t, nil)
		tk, real := s.shadowed()
		s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "big.txt", strings.Repeat("line\n", 1000)) }
		res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
		first := s.record(res.RunID)
		if first.Failure == nil || first.Failure.Stage != StageGate || first.Limits.MaxDiffLines != real.Limits.MaxDiffLines || !s.shadowNow(tk.ID).Waits {
			t.Fatalf("%s: the first run on the real run's limits: %+v", as, first)
		}
		s.set(tk.ID, func(x *ticket.Ticket) {
			own := *x.Limits
			own.MaxDiffLines = 2000
			x.Limits = &own
		})
		if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, as, ""); err != nil {
			t.Fatal(err)
		}
		s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "more.txt", "one more\n") }
		start := s.driver.ShadowGateAgain
		if as == ticket.ContinueReady {
			start = s.driver.Shadow
		}
		next, err := start(t.Context(), tk.ID, "web")
		if rec := s.record(next.RunID); err != nil || rec.Status != ticket.StatusDone || rec.Limits.MaxDiffLines != 2000 {
			t.Errorf("%s: the later run on the ticket's raised limit: %+v, %v", as, rec, err)
		}
	}
}

// Every copy of a shadow's record is scrubbed of the run's secrets and its
// texts bounded before it is written: this machine's copy as it stands after
// the collect, after the push, and in a session's unfinished end, each found
// by its place (shadowPoint), holds no secret of the session's last message,
// of a refused call's input, or of its reason, and the last message is cut;
// and the record a shadow found dead at any of them is failed from
// (FailShadow) reaches the records the same.
func TestNoCopyOfAShadowsRecordHoldsItsSessionsTextUnscrubbed(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name   string
		at     shadowPoint
		failed bool
	}{
		{"after the collect", pointCollected, false},
		{"after the push", pointPushed, false},
		{"in the unfinished end", pointUnfinished, true},
	} {
		s := newScratch(t, nil)
		tk, _ := s.shadowed()
		s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
			r := goodResult(spec)
			r.Summary = "the key is " + testLogin + " " + strings.Repeat("and more ", 200)
			r.Denials = []runner.Denial{{Tool: "Bash", Input: "echo " + testLogin, Reason: "the guard refused `cat " + testLogin + "`"}}
			if row.failed {
				r.Failed, r.Outcome = true, "error_during_execution"
			}
			return r, nil
		}
		var caught []byte
		s.driver.atPoint = func(at shadowPoint, a *attempt) {
			if caught == nil && at == row.at {
				caught, _ = os.ReadFile(filepath.Join(a.dir, localRecordFile))
			}
		}
		res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
		var kept ticket.RunRecord
		if caught == nil || json.Unmarshal(caught, &kept) != nil || kept.Status != ticket.StatusInProgress || kept.VerifiedCommit == "" {
			t.Fatalf("%s: no copy kept in_progress with its commit verified: %s", row.name, caught)
		}
		if strings.Contains(string(caught), testLogin) || len([]rune(kept.LastMessage)) > lastMessageMax+3 {
			t.Errorf("%s: this machine's copy holds the secret or its last message whole: %s", row.name, caught)
		}
		if _, err := FailShadow(t.Context(), s.svc, &kept, "its process is gone", time.Now()); err != nil {
			t.Fatal(err)
		}
		if raw, err := os.ReadFile(s.svc.Store.RunPath(res.RunID)); err != nil || strings.Contains(string(raw), testLogin) {
			t.Errorf("%s: the records' copy of a shadow failed dead holds the secret: %v\n%s", row.name, err, raw)
		}
	}
}

// A shadow found dead after its push, this machine's copy of its record still
// in_progress with its commit verified and the records' failed at run from
// it, after its run had been continued from a question, is owed a gate-again
// by the table, which takes up the copy as it stands and ends done.
func TestADeadContinuedShadowIsTakenUpByItsGateAgain(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	s.session.work = func(spec runner.RunSpec) {
		builderCommit(t, spec, "half.txt", "half of it\n")
		bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonSpecQuestion, "statement": "the Interfaces section", "detail": "which form?"})
	}
	s.driver.Shadow(t.Context(), tk.ID, "web")
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, "the second form"); err != nil {
		t.Fatal(err)
	}
	var caught []byte
	s.driver.atPoint = func(at shadowPoint, a *attempt) {
		if caught == nil && at == pointPushed {
			caught, _ = os.ReadFile(filepath.Join(a.dir, localRecordFile))
		}
	}
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "rest.txt", "the rest\n") }
	res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	s.driver.atPoint = nil
	// Its death after its push: its end never written, its copy as it stood.
	if err := os.WriteFile(filepath.Join(s.p.Run(res.RunID), localRecordFile), caught, 0o600); err != nil {
		t.Fatal(err)
	}
	dead, err := kept(s.p, res.RunID)
	if err != nil || dead.Status != ticket.StatusInProgress || !dead.Pushed {
		t.Fatalf("the dead run's copy: %+v, %v", dead, err)
	}
	if _, err := FailShadow(t.Context(), s.svc, dead, "its process is gone", time.Now()); err != nil {
		t.Fatal(err)
	}
	if now := s.shadowNow(tk.ID); now.Next != ShadowGateAgain {
		t.Fatalf("the dead continued shadow: %+v", now)
	}
	again, err := s.driver.ShadowGateAgain(t.Context(), tk.ID, "web")
	if rec := s.record(again.RunID); err != nil || rec.Status != ticket.StatusDone || rec.Continues != res.RunID || rec.VerifiedCommit != dead.VerifiedCommit {
		t.Errorf("the dead shadow's gate-again: %+v, %v", rec, err)
	}
}

// A gate-again owed to a shadow that cannot take its run up writes its
// record blocked in its place, saying why, and the shadow waits to be
// continued again, never held at a refusal no one can move: its run's mark of
// its login gone, as a shadow recorded before saasy kept one; its run's
// folder gone; its branch moved at origin by a person; and its branch
// deleted there. A ready then continues it, from its branch where origin
// holds it where its record says, and anew from its base otherwise.
func TestAGateAgainOwedToAShadowRunsOrLeavesItWaiting(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name   string
		break_ func(s *scratch, capped *ticket.RunRecord)
		anew   bool
	}{
		{"its login's mark gone", func(s *scratch, capped *ticket.RunRecord) {
			if err := os.Remove(filepath.Join(s.p.Run(capped.RunID), loginMarkFile)); err != nil {
				s.t.Fatal(err)
			}
		}, false},
		{"its folder gone", func(s *scratch, capped *ticket.RunRecord) {
			if err := os.RemoveAll(s.p.Run(capped.RunID)); err != nil {
				s.t.Fatal(err)
			}
		}, false},
		{"its branch moved at origin", func(s *scratch, capped *ticket.RunRecord) { s.onTop(capped.Branch) }, true},
		{"its branch deleted at origin", func(s *scratch, capped *ticket.RunRecord) {
			testutil.Git(s.t, s.remote, "update-ref", "-d", "refs/heads/"+capped.Branch)
		}, true},
	} {
		s := newScratch(t, nil)
		tk, _ := s.shadowed()
		s.session.result = atTurns
		res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
		capped := s.record(res.RunID)
		if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueGateAgain, ""); err != nil {
			t.Fatal(err)
		}
		row.break_(s, capped)
		held, err := s.driver.ShadowGateAgain(t.Context(), tk.ID, "web")
		rec := s.record(held.RunID)
		if err == nil || rec.Held == nil || rec.Held.Why != ticket.HeldGateAgainRefused || rec.ShadowContinues != capped.RunID || !s.shadowNow(tk.ID).Waits {
			t.Fatalf("%s: the refused gate-again: %+v, %v", row.name, rec, err)
		}
		if (rec.ContinuedCommit == "") != row.anew {
			t.Errorf("%s: its next run would continue %q", row.name, rec.ContinuedCommit)
		}
		if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, ""); err != nil {
			t.Fatalf("%s: continued again: %v", row.name, err)
		}
		if row.anew && s.onOrigin(capped.Branch) != "" {
			// A person's branch is not pushed over: it is deleted first.
			testutil.Git(s.t, s.remote, "update-ref", "-d", "refs/heads/"+capped.Branch)
		}
		s.session.result = nil
		s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "next.txt", "the next run's\n") }
		next, err := s.driver.Shadow(t.Context(), tk.ID, "web")
		if got := s.record(next.RunID); err != nil || got.Status != ticket.StatusDone || (got.ContinuedCommit == "") != row.anew {
			t.Errorf("%s: the run after it: %+v, %v", row.name, got, err)
		}
	}
}

// A shadow's run whose push origin refuses under its lease, its branch moved
// at origin by a person during its session, is told apart: failed at the
// push, said as a lease lost, nothing pushed over the person's commit, the
// fact kept on its record (lease_refused), on which the shadow waits and no
// gate-again is owed or offered. A push refused for another cause, the branch
// unchanged at origin, is a push failure the table owes a gate-again, no
// lease refused.
func TestAShadowsLeaseRefusedIsToldApart(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	s.driver.Charter.PrivateWords = []string{"zorblax"}
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on Zorblax\n") }
	gated, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	branch := s.record(gated.RunID).Branch
	var moved string
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "fix.txt", "mended\n"); moved = s.onTop(branch) }
	res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	rec := s.record(res.RunID)
	if rec.Failure == nil || rec.Failure.Stage != StagePush || !strings.Contains(rec.Failure.Reason, "deleted or moved on the code host") || rec.Pushed || s.onOrigin(branch) != moved {
		t.Errorf("a push refused under its lease: %+v", rec)
	}
	now := s.shadowNow(tk.ID)
	wait := ShadowWaiting(s.read(tk.ID), s.allRuns(tk.ID), s.svc.Machine, ticket.ContinueGateAgain)
	if !rec.LeaseRefused || !now.Waits || now.Next != "" || wait.Waits {
		t.Errorf("a lease refused: the record's fact %v, judged %+v, a gate-again offered %v", rec.LeaseRefused, now, wait.Waits)
	}

	other := newScratch(t, nil)
	tk, _ = other.shadowed()
	other.host.credErr = errors.New("minting a token: GitHub answered 503")
	other.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "the work\n"); other.host.ended = true }
	res, _ = other.driver.Shadow(t.Context(), tk.ID, "web")
	if rec := other.record(res.RunID); rec.Failure == nil || rec.Failure.Stage != StagePush || rec.LeaseRefused || other.shadowNow(tk.ID).Next != ShadowGateAgain {
		t.Errorf("a push refused for another cause: %+v", rec)
	}
}

// A ticket continued by a later real run, its pull request asked again in a
// round, keeps its shadow on its first real run: the shadow's first run, and
// its run that continues it, each name that run, take its base, and the first
// its recorded limits.
func TestAShadowNamesItsFirstRealRunWhateverLaterRealRunsTheTicketHas(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, first := s.shadowed()
	later := *first
	later.RunID, later.Attempt, later.StartedAt, later.BaseCommit, later.Level = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8f01", ticket.AttemptRound, first.StartedAt.Add(time.Hour), s.merged("later.txt", "later\n"), 4
	limits := first.Limits.WithDefaults()
	limits.MaxDiffLines = 5
	later.Limits = &limits
	if err := s.svc.As(config.ActorSaasy, later.RunID).WriteRun(t.Context(), &later); err != nil {
		t.Fatal(err)
	}
	s.driver.Charter.PrivateWords = []string{"zorblax"}
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on Zorblax\n") }
	res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	one := s.record(res.RunID)
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "fix.txt", "mended\n") }
	res, _ = s.driver.Shadow(t.Context(), tk.ID, "web")
	two := s.record(res.RunID)
	for _, rec := range []*ticket.RunRecord{one, two} {
		if rec.ShadowOf != first.RunID || rec.BaseCommit != first.BaseCommit || rec.Level != first.Level {
			t.Errorf("run %s shadows %s at base %s, level %d; want %s at %s, %d", rec.RunID, rec.ShadowOf, rec.BaseCommit, rec.Level, first.RunID, first.BaseCommit, first.Level)
		}
	}
	if one.Limits.MaxDiffLines != first.Limits.MaxDiffLines || two.ShadowContinues != one.RunID {
		t.Errorf("the first run's limits %+v, the second continuing %s", one.Limits, two.ShadowContinues)
	}
}

// A mark moved to another Builder after a shadow ran and waits starts the
// new Builder's own history: its first run is a first run, continuing none
// and handed none of the other Builder's answers, and the waiting shadow of
// the Builder marked before is continued no more.
func TestAMovedMarkStartsTheNewBuildersOwnShadow(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, real := s.shadowed()
	web := strings.Replace(testutil.CharterBuilder("web", s.remote, "plain"), `model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, 1)
	kit := strings.Replace(testutil.CharterBuilder("kit", s.remote, "plain"), `model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, 1)
	s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain") + web + kit}, "kit on api's repository")
	s.svc.Builders, s.svc.Place = s.driver.Charter.Builders.Names(), s.driver.Charter.Place
	const answer = "an answer for web alone"
	s.session.work = func(spec runner.RunSpec) {
		bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonCannotComplete, "detail": "too big"})
	}
	s.driver.Shadow(t.Context(), tk.ID, "web")
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, answer); err != nil {
		t.Fatal(err)
	}
	s.set(tk.ID, func(x *ticket.Ticket) { x.Shadow = "kit" })
	var refused *ticket.ContinueRefusedError
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, ""); !errors.As(err, &refused) || refused.Code != ticket.RefusedNoRun {
		t.Errorf("a continuation of the moved mark's shadow before it ran: %v", err)
	}
	if now := s.shadowNow(tk.ID); now.Last != nil || now.Next != ShadowNew {
		t.Errorf("the new Builder's shadow: %+v", now)
	}
	var shown ticket.Ticket
	s.session.work = func(spec runner.RunSpec) {
		got := bridgeCall(t, spec, bridge.ToolTicketGet, map[string]string{"id": spec.Ticket})
		if err := json.Unmarshal(got.Result, &shown); err != nil {
			t.Error(err)
		}
		builderCommit(t, spec, "kit.txt", "kit's work\n")
	}
	res, err := s.driver.Shadow(t.Context(), tk.ID, "kit")
	rec := s.record(res.RunID)
	if err != nil || rec.Builder != "kit" || rec.ShadowContinues != "" || rec.ShadowOf != real.RunID || strings.Contains(s.session.spec.Prompt, answer) {
		t.Errorf("kit's first run: %+v, %v", rec, err)
	}
	for _, c := range shown.Comments {
		if c.Text == answer {
			t.Error("kit was shown web's answer")
		}
	}
}

// A shadow's declaration keeps its words on its record whatever its reason,
// with commits or without, bounded, printable, and scrubbed; its continued
// run is handed them.
func TestEveryDeclarationsWordsStayOnItsRecord(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{bridge.ReasonCannotComplete, bridge.ReasonBlockedByPolicy, bridge.ReasonNeedsDependency, bridge.ReasonSpecQuestion} {
		for _, commits := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, commits %v", reason, commits), func(t *testing.T) {
				t.Parallel()
				declaredWords(t, reason, commits)
			})
		}
	}
}

// declaredWords is one row of TestEveryDeclarationsWordsStayOnItsRecord.
func declaredWords(t *testing.T, reason string, commits bool) {
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	bell := string(rune(7))
	s.session.work = func(spec runner.RunSpec) {
		if commits {
			builderCommit(t, spec, "half.txt", "half of it\n")
		}
		args := map[string]string{"status": "failed", "reason": reason, "detail": "the words of " + reason + bell + " and its end"}
		if reason == bridge.ReasonSpecQuestion {
			args["statement"] = "the Interfaces section"
		}
		bridgeCall(t, spec, bridge.ToolTicketUpdate, args)
	}
	res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	rec := s.record(res.RunID)
	kept := rec.DeclaredWords
	if rec.Question != nil {
		kept = rec.Question.Text
	}
	if !strings.Contains(kept, "the words of "+reason) || strings.Contains(kept, bell) || rec.Declared != reason {
		t.Errorf("its record keeps %q", kept)
	}
	answer := ""
	if reason == bridge.ReasonSpecQuestion {
		answer = "the second form"
	}
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, answer); err != nil {
		t.Fatal(err)
	}
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "rest.txt", "the rest\n") }
	if _, err := s.driver.Shadow(t.Context(), tk.ID, "web"); err != nil || !strings.Contains(s.session.spec.Prompt, "the words of "+reason) {
		t.Errorf("the continued run was not handed its words: %v", err)
	}
}

// A shadow continued from its question, after a comment on the ticket that
// mends its gap for both builds and a change of the project's preset, with
// the answer kept on its own record, is not skewed: none of them moves the
// ticket's text its runs are handed nor its Inputs' digest.
func TestAMendingCommentAnAnswerAndAPresetChangeMoveNoSkew(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	s.session.work = func(spec runner.RunSpec) {
		builderCommit(t, spec, "half.txt", "half of it\n")
		bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonSpecQuestion, "statement": "the Interfaces section", "detail": "which form?"})
	}
	asked, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	if _, err := s.svc.Comment(t.Context(), tk.ID, "The call takes its second form: the gap is mended for both builds."); err != nil {
		t.Fatal(err)
	}
	s.charterCommit(map[string]string{"templates/presets/plain.toml": plainPreset + "# the preset changed\n"}, "the preset changed")
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, "the second form"); err != nil {
		t.Fatal(err)
	}
	s.session.work = goodWork(t)
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err != nil || res.Status != ticket.StatusDone {
		t.Fatalf("the continued shadow: %+v, %v", res, err)
	}
	for _, run := range []string{asked.RunID, res.RunID} {
		if skew, by := s.skew(run); skew != "no" || by != "" {
			t.Errorf("run %s: the shadows view says %q by %q", run, skew, by)
		}
	}
}

// The copy for a shadow's grade takes the last summary the shadow posted,
// known from its records: where that run's folder is gone from this machine,
// it says the summary is unavailable, never taking an earlier run's.
func TestAShadowsCopyNeverTakesAnEarlierSummary(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	s.withPulls("")
	tk, _ := s.shadowed()
	s.driver.Charter.PrivateWords = []string{"zorblax"}
	for i, text := range []string{"the first summary", "the second summary"} {
		s.session.work = func(spec runner.RunSpec) {
			builderCommit(t, spec, "shadow.txt", fmt.Sprintf("built on Zorblax, %d\n", i))
			bridgeCall(t, spec, bridge.ToolTicketComment, map[string]string{"id": spec.Ticket, "text": text})
		}
		res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
		if i == 1 {
			if err := os.RemoveAll(s.p.Run(res.RunID)); err != nil {
				t.Fatal(err)
			}
		}
	}
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on the base\n") }
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err != nil || res.Status != ticket.StatusDone {
		t.Fatalf("the done run: %+v, %v", res, err)
	}
	text, err := os.ReadFile(filepath.Join(s.p.ShadowPullsOf("proj", tk.ID), s.record(res.RunID).VerifiedCommit, "pull-request.md"))
	if err != nil || strings.Contains(string(text), "the first summary") || !strings.Contains(string(text), "no longer keeps") {
		t.Errorf("the copy's summary: %v\n%s", err, text)
	}
}

// The copy for a shadow's grade knows its last summary by its record's
// filing of a comment on its own ticket: where that run's summary file alone
// is gone, its folder kept, it says the summary is unavailable and never
// takes an earlier one; a later run whose only comment is on another ticket
// posted no summary, and hides none: the earlier summary is taken (a guard).
func TestAShadowsCopyKnowsItsLastSummaryByItsFiling(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name  string
		other bool
		want  string
		not   string
	}{
		{"its summary file gone", false, "no longer keeps", "the first summary"},
		{"a comment on another ticket after it", true, "the first summary", "no longer keeps"},
	} {
		s := newScratch(t, nil)
		s.withPulls("")
		tk, _ := s.shadowed()
		note, err := s.svc.Create(t.Context(), ticket.Ticket{Type: ticket.TypeNote, To: "web", Title: "a note to web"})
		if err != nil {
			t.Fatal(err)
		}
		s.driver.Charter.PrivateWords = []string{"zorblax"}
		for i, text := range []string{"the first summary", "the second summary"} {
			on := tk.ID
			if i == 1 && row.other {
				on = note.ID
			}
			s.session.work = func(spec runner.RunSpec) {
				builderCommit(t, spec, "shadow.txt", fmt.Sprintf("built on Zorblax, %d\n", i))
				bridgeCall(t, spec, bridge.ToolTicketComment, map[string]string{"id": on, "text": text})
			}
			res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
			if i == 1 && !row.other {
				if err := os.Remove(filepath.Join(bridge.FoldersIn(s.p.Run(res.RunID)).Dir, bridge.SummaryFile)); err != nil {
					t.Fatal(err)
				}
			}
		}
		s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on the base\n") }
		res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
		if err != nil || res.Status != ticket.StatusDone {
			t.Fatalf("%s: the done run: %+v, %v", row.name, res, err)
		}
		text, err := os.ReadFile(filepath.Join(s.p.ShadowPullsOf("proj", tk.ID), s.record(res.RunID).VerifiedCommit, "pull-request.md"))
		if err != nil || !strings.Contains(string(text), row.want) || strings.Contains(string(text), row.not) {
			t.Errorf("%s: the copy's summary: %v\n%s", row.name, err, text)
		}
	}
}
