//go:build integration

package run

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// limit gives the ticket limits of its own, as `saasy ticket update --limit`
// does.
func (s *scratch) limit(id string, l config.Limits) {
	s.t.Helper()
	if _, err := s.svc.Update(s.t.Context(), id, "limits", func(x *ticket.Ticket) error {
		x.Limits = &l
		return nil
	}); err != nil {
		s.t.Fatal(err)
	}
}

// boundSession is the scratch's stand-in session, which also keeps the
// context it was launched with: the run's, carrying the run's bound.
type boundSession struct {
	*fakeSession
	ctx context.Context
}

func (b *boundSession) Launch(ctx context.Context, spec runner.RunSpec) (runner.RunResult, error) {
	b.ctx = ctx
	return b.fakeSession.Launch(ctx, spec)
}

// sleep is a session still going: it ends when the run's context does.
func (b *boundSession) sleep(t *testing.T) {
	select {
	case <-b.ctx.Done():
	case <-time.After(time.Minute):
		t.Error("the run's bound did not end the session")
	}
}

// A table whose bound is not above the session's time limit and a
// gate command's together, the defaults laid in, is refused before the
// claim, naming the three numbers, and nothing is recorded.
func TestABoundUnderTheSessionAndAGateCommandIsRefusedBeforeTheClaim(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.limit(tk.ID, config.Limits{RunTimeout: config.Duration(time.Hour)})
	res, err := s.driver.Run(s.ctx, tk.ID)
	if err == nil || !strings.Contains(err.Error(), "ticket "+tk.ID+" was not claimed: limits.run_timeout is 1h0m0s") || !strings.Contains(err.Error(), "timeout 1h0m0s plus check_timeout 15m0s") {
		t.Fatalf("want a refusal naming the three numbers, got %v", err)
	}
	if res.Status != "" || res.RunID != "" {
		t.Errorf("a refused run has no status and no run: %+v", res)
	}
	if got := s.read(tk.ID); got.Status != ticket.StatusReady || len(got.Comments) != 0 {
		t.Errorf("the ticket of a refused run stays ready and untouched: %s, %+v", got.Status, got.Comments)
	}
	if len(s.runs()) != 0 || len(s.transitions()) != 0 || s.session.launched != 0 || len(s.clones()) != 0 {
		t.Errorf("a refused run records, launches, and leaves nothing: runs %v, commits %q, launched %d, clones %v", s.runs(), s.transitions(), s.session.launched, s.clones())
	}

	// --gate-again is a run of its own, held to the same rule.
	s, tk, first := failedAtTheGate(t)
	s.limit(tk.ID, config.Limits{MaxDiffLines: 10, RunTimeout: config.Duration(time.Hour)})
	commits := len(s.transitions())
	res, err = s.driver.GateAgain(s.ctx, tk.ID)
	if err == nil || !strings.Contains(err.Error(), "ticket "+tk.ID+" was not taken up again: limits.run_timeout is 1h0m0s") || res.Status != "" {
		t.Fatalf("want gate-again refused naming the bound, got %+v, %v", res, err)
	}
	if got := s.read(tk.ID); got.Status != ticket.StatusFailed || len(s.transitions()) != commits || len(s.runs()) != 1 || s.runs()[0] != first.RunID {
		t.Errorf("a refused gate-again records nothing: %s, commits %q, runs %v", got.Status, s.transitions(), s.runs())
	}
}

// A charter whose Builder's limits, the defaults laid in, pass one of its caps
// is refused as the run opens it, naming the key. Under caps the limits are
// within, a ticket whose limits, over the Builder's, pass a cap is refused
// before the claim, naming the key, the ticket's value, and the cap, and
// nothing is recorded; one at the cap claims and runs. A gate-again takes the
// same check.
func TestATicketPastACapIsRefusedBeforeTheClaim(t *testing.T) {
	t.Parallel()
	builder := func(s *scratch) string {
		return testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain")
	}
	s := newScratch(t, nil)
	testutil.CharterCommit(t, s.p.Charter("proj"), map[string]string{"charter.toml": builder(s) + "[builders.api.caps]\nmax_diff_lines = 1000\n"}, "a cap under the default")
	_, err := charter.At(s.p, "proj", s.driver.Config.Projects["proj"]).OpenForRun(t.Context())
	if err == nil || !strings.Contains(err.Error(), `builder "api": limits.max_diff_lines is 2000 (saasy's default, the table leaving the key out), past its cap of 1000`) {
		t.Fatalf("a charter whose default passes its cap: %v", err)
	}

	s.charterCommit(map[string]string{"charter.toml": builder(s) + "[builders.api.caps]\nmax_diff_lines = 3000\n"}, "a cap above the default")
	tk := s.ticket(goodBody)
	s.limit(tk.ID, config.Limits{MaxDiffLines: 6000})
	res, err := s.driver.Run(s.ctx, tk.ID)
	if err == nil || !strings.Contains(err.Error(), "ticket "+tk.ID+" was not claimed: limits.max_diff_lines is 6000, past its cap of 3000 in the charter's [builders.api.caps]") || !strings.Contains(err.Error(), "`saasy ticket update "+tk.ID+" --limit max_diff_lines=3000`") {
		t.Fatalf("want a refusal naming the key, the value, and the cap, got %v", err)
	}
	if res.Status != "" || res.RunID != "" {
		t.Errorf("a refused run has no status and no run: %+v", res)
	}
	if got := s.read(tk.ID); got.Status != ticket.StatusReady || len(got.Comments) != 0 {
		t.Errorf("the ticket of a refused run stays ready and untouched: %s, %+v", got.Status, got.Comments)
	}
	if len(s.runs()) != 0 || len(s.transitions()) != 0 || s.session.launched != 0 || len(s.clones()) != 0 {
		t.Errorf("a refused run records, launches, and leaves nothing: runs %v, commits %q, launched %d, clones %v", s.runs(), s.transitions(), s.session.launched, s.clones())
	}
	s.limit(tk.ID, config.Limits{MaxDiffLines: 3000})
	if res, err := s.driver.Run(s.ctx, tk.ID); err != nil || res.RunID == "" || res.Status != ticket.StatusInReview {
		t.Errorf("a ticket at its cap: %+v, %v", res, err)
	}

	// --gate-again is a run of its own, held to the same caps.
	s, tk, first := failedAtTheGate(t)
	s.charterCommit(map[string]string{"charter.toml": builder(s) + "[builders.api.caps]\nmax_diff_lines = 3000\n"}, "a cap above the default")
	s.limit(tk.ID, config.Limits{MaxDiffLines: 6000})
	commits := len(s.transitions())
	res, err = s.driver.GateAgain(s.ctx, tk.ID)
	if err == nil || !strings.Contains(err.Error(), "ticket "+tk.ID+" was not taken up again: limits.max_diff_lines is 6000, past its cap of 3000") || res.Status != "" {
		t.Fatalf("want gate-again refused naming the cap, got %+v, %v", res, err)
	}
	if got := s.read(tk.ID); got.Status != ticket.StatusFailed || len(s.transitions()) != commits || len(s.runs()) != 1 || s.runs()[0] != first.RunID {
		t.Errorf("a refused gate-again records nothing: %s, commits %q, runs %v", got.Status, s.transitions(), s.runs())
	}
	s.limit(tk.ID, config.Limits{MaxDiffLines: 3000})
	if res, err := s.driver.GateAgain(s.ctx, tk.ID); err != nil || res.Status != ticket.StatusInReview {
		t.Errorf("a gate-again at its cap: %+v, %v", res, err)
	}
}

// A round at changes_requested whose ticket's limits pass a cap is refused
// before its claim, as a first run is, its rounds at their cap: no blocked
// write in place of the claim, nothing recorded, and the ticket left where it
// stood.
func TestARoundPastACapIsRefusedBeforeItsClaim(t *testing.T) {
	t.Parallel()
	s := roundScratch(t, nil, "")
	tk, _, _ := gateFailed(t, s, threeLines(t))
	s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", githubRemote, "plain") + "[builders.api.caps]\nmax_diff_lines = 3000\n"}, "a cap above the default")
	s.set(tk.ID, func(x *ticket.Ticket) {
		x.Status, x.LastReview, x.Rounds, x.Limits = ticket.StatusChangesRequested, "2001", 3, &config.Limits{MaxDiffLines: 6000}
	})
	before, runs, commits := s.read(tk.ID), len(s.runs()), len(s.transitions())
	res, err := s.driver.Run(s.ctx, tk.ID)
	if err == nil || !strings.Contains(err.Error(), "ticket "+tk.ID+" was not claimed: limits.max_diff_lines is 6000, past its cap of 3000") || res.Status != "" || res.RunID != "" {
		t.Fatalf("want the round refused naming the cap, got %+v, %v", res, err)
	}
	if got := s.read(tk.ID); got.Status != ticket.StatusChangesRequested || got.Version != before.Version || len(s.runs()) != runs || len(s.transitions()) != commits || s.session.launched != 1 {
		t.Errorf("a refused round recorded something: the ticket %+v, %d runs (was %d), %d commits (was %d)", got, len(s.runs()), runs, len(s.transitions()), commits)
	}
}

// The run's bound is when its clock ends its context, counted from the
// command's start. A session still going when it passes is stopped as an
// interrupt stops it, and the run fails at session with the bound's reason
// and a whole record, written in full though the context had ended. A
// session that had printed its result is not failed: what it committed is
// collected, searched, and pushed under the salvage's bound, and the run
// fails at the gate with the time limit's cause, the comment naming the
// branch at origin and the gate-again, not at collect with nothing pushed. A
// run that ends inside its bound reaches its pull request.
//
// It runs alone, its rows one after another: a whole run must end inside the
// bound of seconds, which a machine busy with the other tests may not give.
func TestARunEndsAtItsBound(t *testing.T) {
	const seconds = 8 * time.Second
	limits := config.Limits{Timeout: config.Duration(time.Second), CheckTimeout: config.Duration(time.Second), RunTimeout: config.Duration(seconds)}
	start := func(t *testing.T) (*scratch, *ticket.Ticket, *boundSession) {
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		s.limit(tk.ID, limits)
		session := &boundSession{fakeSession: s.session}
		s.driver.Launcher, s.driver.Started = session, time.Now()
		return s, tk, session
	}
	// record reads the run's record and checks what every run past its
	// bound leaves: failed at stage with the bound's reason, the record
	// whole, the ticket failed with saasy's comment, the records clean.
	record := func(t *testing.T, s *scratch, res Result, err error, stage string) *ticket.RunRecord {
		t.Helper()
		want := "failed at " + stage + ": the run's time limit of 8s passed. "
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "interrupted") {
			t.Fatalf("want a failure holding %q, got %v", want, err)
		}
		rec, rerr := s.svc.Store.ReadRun(res.RunID)
		if rerr != nil || rec.Status != ticket.StatusFailed || rec.Failure == nil || rec.Failure.Stage != stage ||
			!strings.HasPrefix(rec.Failure.Reason, "the run's time limit of 8s passed. ") || rec.EndedAt == nil {
			t.Fatalf("the run's record: %+v, %v", rec, rerr)
		}
		if rec.Branch == "" || rec.BaseCommit == "" || rec.CharterCommit == "" || rec.Limits == nil || rec.Limits.RunTimeout != config.Duration(seconds) || !rec.Stopped {
			t.Errorf("the record is not whole: %+v", rec)
		}
		got := s.read(res.Ticket)
		if last := got.Comments[len(got.Comments)-1]; got.Status != ticket.StatusFailed || last.Author != config.ActorSaasy ||
			!strings.Contains(last.Text, "failed at "+stage+" on ") || !strings.Contains(last.Text, "the run's time limit of 8s passed. ") {
			t.Errorf("the ticket: %s, %+v", got.Status, got.Comments)
		}
		if status := testutil.GitOut(t, s.p.Records("proj"), "status", "--porcelain"); status != "" {
			t.Errorf("the records hold what was not committed:\n%s", status)
		}
		return rec
	}

	t.Run("a session still going when the bound passes fails at session", func(t *testing.T) {
		s, tk, session := start(t)
		var deadline time.Time
		s.session.work = nil
		s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
			deadline = clockOf(session.ctx).end
			session.sleep(t)
			return runner.RunResult{Duration: time.Second, Stopped: true, ExitStatus: -1}, errors.New("claude code session " + spec.RunID + " was cancelled; its output so far is in " + spec.RunDir)
		}
		res, err := s.driver.Run(s.ctx, tk.ID)
		if !deadline.Equal(s.driver.Started.Add(seconds)) {
			t.Errorf("the session's context ends at %s, want the run's bound after the command's start, %s", deadline, s.driver.Started.Add(seconds))
		}
		record(t, s, res, err, StageSession)
		if subjects := s.transitions(); len(subjects) != 3 || !strings.HasSuffix(subjects[2], " failed") {
			t.Errorf("saasy's commits: %q", subjects)
		}
	})

	t.Run("a session that had printed its result has its branch pushed and fails at the gate", func(t *testing.T) {
		s, tk, session := start(t)
		work := goodWork(t)
		s.session.work = nil
		s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
			work(spec)
			session.sleep(t)
			r := goodResult(spec)
			r.Stopped, r.ExitStatus = true, -1
			return r, nil
		}
		res, err := s.driver.Run(s.ctx, tk.ID)
		rec := record(t, s, res, err, StageGate)
		if rec.Outcome != "success" || rec.Turns != 7 || rec.CostUSD != 0.42 || rec.SessionEnd != ticket.SessionSuccess || rec.Failure.Cause != ticket.CauseTimeLimit {
			t.Errorf("the session's result is in the record: %+v", rec)
		}
		got := s.read(tk.ID)
		if last := got.Comments[len(got.Comments)-1].Text; !rec.Pushed || !s.onRemote(rec.Branch) || len(s.host.opened) != 0 ||
			!strings.Contains(last, "`saasy run "+tk.ID+" --gate-again` judges it") || !strings.Contains(last, "\nThe branch "+rec.Branch+" is at origin at "+shortCommit(rec.VerifiedCommit)+".") {
			t.Errorf("the branch at origin %v, pushed %v, opened %d; the comment: %q", s.onRemote(rec.Branch), rec.Pushed, len(s.host.opened), last)
		}
		if !strings.Contains(strings.Join(res.Warnings, "\n"), "had printed its result when the run stopped it") {
			t.Errorf("the Chief is told the session was stopped with its result in hand: %v", res.Warnings)
		}
	})

	t.Run("a run that ends inside its bound reaches its pull request", func(t *testing.T) {
		s, tk, _ := start(t)
		res, err := s.driver.Run(s.ctx, tk.ID)
		if err != nil || res.Status != ticket.StatusInReview {
			t.Fatalf("Run: %+v, %v", res, err)
		}
		if rec, err := s.svc.Store.ReadRun(res.RunID); err != nil || rec.Limits == nil || rec.Limits.RunTimeout != config.Duration(seconds) || rec.Stopped {
			t.Errorf("the record: %+v, %v", rec, err)
		}
	})
}

// A run's deadline is the monotonic clock's, which stands still while a Mac
// sleeps. A run whose wall clock jumps past its record's start plus
// run_timeout, as it does when the machine wakes, its deadline far off, fails
// itself at the next stage boundary with the time limit's cause: after the
// session, after the push, after the gate (the push comes before the gate,
// whose branch is then at origin; the collect, the search, and the push are
// one stage under the salvage's bound, so a bound that passes after the
// collect, or before the push, is found after the push, at the gate, and no
// longer at collect or at push with nothing pushed). The clock jumps once it
// has been read reads times: the record's start is its first reading, and each
// boundary reads it once. A success the wall clock finds past the bound after
// the session takes the success path: one that committed nothing fails at
// collect, its deadline twin's failure, and no longer at session, its reason
// saying the time limit and its record no cause, since the collect found
// nothing to judge and the limit cut nothing short; one that committed is
// pushed and fails at the gate
// (TestWhatASessionCommittedReachesOriginWhateverStopsTheRun).
func TestTheBoundHoldsByTheWallClockAtEachStageBoundary(t *testing.T) {
	t.Parallel()
	limits := config.Limits{Timeout: config.Duration(time.Minute), CheckTimeout: config.Duration(time.Minute), RunTimeout: config.Duration(10 * time.Minute)}
	for _, c := range []struct {
		name, stage string
		reads       int
	}{{"after the session", StageCollect, 1}, {"after the push", StageGate, 2}, {"after the gate", StageGate, 3}} {
		reads, stage := c.reads, c.stage
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t, nil)
			tk := s.ticket(goodBody)
			s.limit(tk.ID, limits)
			if stage == StageCollect {
				s.session.work = nil
			}
			var mu sync.Mutex
			read, start := 0, time.Now().UTC()
			s.driver.now = func() time.Time {
				mu.Lock()
				defer mu.Unlock()
				if read++; read > reads {
					return start.Add(11 * time.Minute)
				}
				return start
			}
			res, err := s.driver.Run(s.ctx, tk.ID)
			want := "failed at " + stage + ": the run's time limit of 10m0s passed. It passed by the wall clock, from the run's start at " + start.Format(time.RFC3339)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("want a failure holding %q, got %v", want, err)
			}
			cause := ticket.CauseTimeLimit
			if stage == StageCollect {
				cause = ""
			}
			rec, err := s.svc.Store.ReadRun(res.RunID)
			if err != nil || rec.Status != ticket.StatusFailed || rec.Failure == nil || rec.Failure.Stage != stage || rec.Failure.Cause != cause || rec.Stopped {
				t.Fatalf("the run's record: %+v, %v", rec, err)
			}
			if got := s.read(tk.ID); got.Status != ticket.StatusFailed || s.onRemote(rec.Branch) != (stage == StageGate) {
				t.Errorf("the ticket is %s, the branch on origin %v", got.Status, s.onRemote(rec.Branch))
			}
		})
	}
}
