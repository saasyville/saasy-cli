//go:build integration

package run

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// noHost plays a code host that cannot be reached, for a run that asks it
// before its record.
func noHost(string, map[string]config.Host, Secrets) (codehost.Host, codehost.Repo, error) {
	return nil, codehost.Repo{}, errors.New("no code host answers")
}

// A marked ticket whose shadow never ran starts none once its real pull
// request has settled: after the merge, after a close without merging, and
// after its mark moved to a Builder with no history; its session run and its
// gate-again are refused by the settle's code, nothing started and nothing
// written.
func TestNoFirstRunOfAShadowStartsOnceItsRealPullRequestSettles(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name   string
		merged bool
		moved  bool
	}{{"merged", true, false}, {"closed without merging", false, false}, {"merged, its mark then moved", true, true}} {
		s := newScratch(t, nil)
		tk, real := s.shadowed()
		name := "web"
		s.settlePull(tk, real, row.merged)
		if row.moved {
			kit := strings.Replace(testutil.CharterBuilder("kit", s.remote, "plain"), `model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, 1)
			web := strings.Replace(testutil.CharterBuilder("web", s.remote, "plain"), `model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, 1)
			s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain") + web + kit}, "kit on api's repository")
			s.svc.Builders, s.svc.Place = s.driver.Charter.Builders.Names(), s.driver.Charter.Place
			s.set(tk.ID, func(x *ticket.Ticket) { x.Shadow = "kit" })
			name = "kit"
		}
		_, err := s.driver.Shadow(t.Context(), tk.ID, name)
		refusedAs(t, row.name+", a session run", err, ShadowRefusedSettled)
		_, err = s.driver.ShadowGateAgain(t.Context(), tk.ID, name)
		refusedAs(t, row.name+", a gate-again", err, ShadowRefusedSettled)
		if s.session.launched != 1 || len(s.svc.Store.ShadowsOf(tk.ID)) != 0 {
			t.Errorf("%s: a first run of the shadow started after the settle", row.name)
		}
	}
}

// An owed run of a shadow refused before its record, for a cause that does
// not free by itself, writes its record held in its place, saying why, and
// the shadow waits: a first session run whose code host cannot be reached,
// and a gate-again whose host cannot be reached or whose pinned tools changed.
// The command continues it, and its next run, the cause mended, ends done.
func TestAnOwedRunRefusedBeforeItsRecordWaits(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name   string
		as     ticket.ContinueAs
		why    ticket.HeldWhy
		break_ func(s *scratch)
	}{
		{"a first session run, its host", ticket.ContinueReady, ticket.HeldRefused, func(s *scratch) { s.driver.Host = noHost }},
		{"a gate-again, its host", ticket.ContinueGateAgain, ticket.HeldGateAgainRefused, func(s *scratch) { s.driver.Host = noHost }},
		{"a gate-again, its pin", ticket.ContinueGateAgain, ticket.HeldGateAgainRefused, func(s *scratch) {
			s.driver.Pin, s.driver.VerifyPin = &config.Pin{}, func(config.Pin) error { return errors.New("the pinned files changed") }
		}},
	} {
		s := newScratch(t, nil)
		tk, _ := s.shadowed()
		start := s.driver.Shadow
		if row.as == ticket.ContinueGateAgain {
			s.session.result = atTurns
			s.driver.Shadow(t.Context(), tk.ID, "web")
			if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueGateAgain, ""); err != nil {
				t.Fatal(err)
			}
			start = s.driver.ShadowGateAgain
		}
		host, pin, verify := s.driver.Host, s.driver.Pin, s.driver.VerifyPin
		row.break_(s)
		held, err := start(t.Context(), tk.ID, "web")
		rec := s.record(held.RunID)
		if err == nil || rec.Held == nil || rec.Held.Why != row.why || held.Held == nil || !s.shadowNow(tk.ID).Waits {
			t.Fatalf("%s: the refused run: %+v, %v", row.name, rec, err)
		}
		s.driver.Host, s.driver.Pin, s.driver.VerifyPin = host, pin, verify
		if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, row.as, ""); err != nil {
			t.Fatalf("%s: continued: %v", row.name, err)
		}
		s.session.result, s.session.work = nil, goodWork(t)
		next, err := start(t.Context(), tk.ID, "web")
		if got := s.record(next.RunID); err != nil || got.Status != ticket.StatusDone || got.ShadowContinues != rec.RunID {
			t.Errorf("%s: the run after it: %+v, %v", row.name, got, err)
		}
	}
}

// A shadow's run owed to continue its branch, the branch moved or deleted at
// origin by a person since, is refused before its record and waits, its
// record held saying so, its next run to start anew from its real run's
// base; continued, once the person's branch is gone, it does.
func TestARunOverABranchAPersonMovedWaitsToStartAnew(t *testing.T) {
	t.Parallel()
	for _, moved := range []bool{true, false} {
		s := newScratch(t, nil)
		tk, _ := s.shadowed()
		s.driver.Charter.PrivateWords = []string{"zorblax"}
		s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on Zorblax\n") }
		gated, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
		branch := s.record(gated.RunID).Branch
		if moved {
			s.onTop(branch)
		} else {
			testutil.Git(t, s.remote, "update-ref", "-d", "refs/heads/"+branch)
		}
		held, err := s.driver.Shadow(t.Context(), tk.ID, "web")
		rec := s.record(held.RunID)
		if err == nil || rec.Held == nil || rec.Held.Why != ticket.HeldRefused || rec.ContinuedCommit != "" || !s.shadowNow(tk.ID).Waits {
			t.Fatalf("moved %v: the refused run: %+v, %v", moved, rec, err)
		}
		if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, ""); err != nil {
			t.Fatal(err)
		}
		if moved {
			testutil.Git(t, s.remote, "update-ref", "-d", "refs/heads/"+branch)
		}
		s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on the base\n") }
		next, err := s.driver.Shadow(t.Context(), tk.ID, "web")
		if got := s.record(next.RunID); err != nil || got.Status != ticket.StatusDone || got.ContinuedCommit != "" {
			t.Errorf("moved %v: the run after it: %+v, %v", moved, got, err)
		}
	}
}

// A shadow's run that continued its branch, whose session the server ended
// and whose collect then failed on a read of its clone, not on finding
// nothing committed, is not sent back: failed at its session, judged by the
// table, a retry spent on it.
func TestAContinuedRunWhoseCollectFailsIsJudgedNotSentBack(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	s.driver.Charter.PrivateWords = []string{"zorblax"}
	s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "shadow.txt", "built on Zorblax\n") }
	s.driver.Shadow(t.Context(), tk.ID, "web")
	s.session.work = func(spec runner.RunSpec) {
		if err := os.RemoveAll(filepath.Join(spec.Clone, ".git")); err != nil {
			t.Fatal(err)
		}
	}
	s.session.result = vendorEnded
	cut, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	rec := s.record(cut.RunID)
	now := s.shadowNow(tk.ID)
	if rec.Failure == nil || rec.Failure.Stage != StageSession || rec.ContinuedCommit == "" || rec.SentBack || ShadowSentBack(rec) || now.SentBack || !retried(rec) {
		t.Errorf("a continued run whose collect failed on a read: %+v, judged %+v", rec, now)
	}
}

// A shadow's declaration reaches its next run's prompt wherever no branch at
// origin carries it, with its commits: its push failed, or its commit
// refused at collect; continued as a ready with an answer, the next run,
// anew from the base, is handed the question and the answer.
func TestADeclarationReachesTheNextRunWhateverItsPushDid(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name    string
		trailer bool
	}{{"its push failed", true}, {"its commit refused", false}} {
		s := newScratch(t, nil)
		tk, _ := s.shadowed()
		if row.trailer {
			s.host.credErr = errors.New("minting a token: GitHub answered 503")
		}
		s.session.work = func(spec runner.RunSpec) {
			if row.trailer {
				builderCommit(t, spec, "half.txt", "half of it\n")
			} else {
				if err := os.WriteFile(filepath.Join(spec.Clone, "half.txt"), []byte("half of it\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				testutil.Git(t, spec.Clone, "add", "-A")
				testutil.Git(t, spec.Clone, "commit", "-q", "-m", "a commit with no trailer")
			}
			bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonSpecQuestion, "statement": "the Interfaces section", "detail": "which form of the call?"})
			s.host.ended = true
		}
		asked, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
		s.host.credErr, s.host.ended = nil, false
		if rec := s.record(asked.RunID); rec.Pushed || rec.Declared != bridge.ReasonSpecQuestion || rec.VerifiedCommit == "" && rec.RefusedCommit == "" {
			t.Fatalf("%s: the declaration: %+v", row.name, rec)
		}
		if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueReady, "Use the second form of the call."); err != nil {
			t.Fatal(err)
		}
		s.session.work = goodWork(t)
		if _, err := s.driver.Shadow(t.Context(), tk.ID, "web"); err != nil {
			t.Fatalf("%s: the next run: %v", row.name, err)
		}
		for _, want := range []string{"which form of the call?", "Use the second form of the call.", "never reached origin"} {
			if !strings.Contains(s.session.spec.Prompt, want) {
				t.Errorf("%s: the next run's prompt lacks %q", row.name, want)
			}
		}
	}
}

// A shadow's gate-again whose own clock comes to its end during its first
// records write, its wall clock still within its bound, fails at its push,
// nothing pushed, its failure's cause the time limit, never at the scan.
func TestAGateAgainPastItsDeadlineDuringItsRecordsWriteFailsAtItsPush(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	s.session.result = atTurns
	s.driver.Shadow(t.Context(), tk.ID, "web")
	if _, err := s.svc.ContinueShadow(t.Context(), tk.ID, ticket.ContinueGateAgain, ""); err != nil {
		t.Fatal(err)
	}
	s.driver.atPoint = func(at shadowPoint, a *attempt) {
		if at == pointRecorded {
			a.stop(&TimeLimitError{Limit: a.limit})
		}
	}
	res, err := s.driver.ShadowGateAgain(t.Context(), tk.ID, "web")
	rec := s.record(res.RunID)
	if err == nil || rec.Failure == nil || rec.Failure.Stage != StagePush || rec.Failure.Cause != ticket.CauseTimeLimit {
		t.Errorf("a gate-again past its deadline: %+v, %v", rec.Failure, err)
	}
}

// A shadow's gate-again removes the clone spared for its commit once origin
// holds it, whatever its gate then says: here its gate fails.
func TestAShadowsGateAgainRemovesItsSparedCloneWhateverItsGateSays(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk, _ := s.shadowed()
	s.driver.Charter.PrivateWords = []string{"zorblax"}
	s.host.credErr = errors.New("minting a token: GitHub answered 503")
	s.session.work = func(spec runner.RunSpec) {
		builderCommit(t, spec, "shadow.txt", "built on Zorblax\n")
		s.host.ended = true
	}
	first, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
	s.host.credErr, s.host.ended = nil, false
	if !isDir(first.Clone) {
		t.Fatalf("the clone of a commit that never reached origin is not spared: %+v", first)
	}
	res, _ := s.driver.ShadowGateAgain(t.Context(), tk.ID, "web")
	if rec := s.record(res.RunID); !rec.Pushed || rec.Failure == nil || rec.Failure.Stage != StageGate || isDir(first.Clone) {
		t.Errorf("the gate-again: %+v; the clone kept %v", rec, isDir(first.Clone))
	}
}
