package run

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// boundRun is the run ID of the tests here.
const boundRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10"

// claimedRun is a records repo with no git, a ticket of builder api in it,
// and a run of it moved to in_progress as a run moves it, with this
// machine's copy of its record in its run directory, as the run keeps it.
func claimedRun(t *testing.T, p config.Paths, limits config.Limits) (*ticket.Service, *ticket.RunRecord) {
	t.Helper()
	ix, err := ticket.OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	svc := &ticket.Service{
		Project: "proj", Prefix: "sv", Store: ticket.Store{Dir: filepath.Join(t.TempDir(), "records")},
		Index: ix, Actor: "mayor", Machine: "host-a", Builders: []string{"api"},
	}
	if err := svc.Store.Ensure(); err != nil {
		t.Fatal(err)
	}
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "a long one"})
	if err != nil {
		t.Fatal(err)
	}
	rec := &ticket.RunRecord{
		RunID: boundRun, Ticket: tk.ID, RunEntry: ticket.BuilderEntry("", config.VendorClaudeCode, "claude-fable-5-1", "high"), Attempt: ticket.AttemptFirst,
		BuilderPart: ticket.BuilderPart{Builder: "api", Branch: "agent/api/" + tk.ID + "-a-long-one", BaseCommit: strings.Repeat("ab", 20), Gate: []ticket.GateResult{}},
		StartedAt:   time.Date(2026, 10, 9, 9, 0, 0, 0, time.UTC), Limits: &limits,
		Versions: map[string]string{"saasy": "test"},
	}
	a := &attempt{ctx: t.Context(), own: svc.As(config.ActorSaasy, boundRun), rec: rec, res: &Result{}, dir: p.Run(boundRun)}
	if err := a.move([]string{ticket.StatusReady}, ticket.StatusClaimed, ""); err != nil {
		t.Fatal(err)
	}
	if err := a.move([]string{ticket.StatusClaimed}, ticket.StatusInProgress, ""); err != nil {
		t.Fatal(err)
	}
	return svc, rec
}

// run_timeout after the command's start is when the run's clock ends its context, a table
// that breaks the rule is refused naming the three numbers, and the end the
// bound causes is told from an interrupt by the context's cause.
//
// It runs alone: the interrupt must come inside the 20ms before a bound
// passes, which a machine busy with the other tests may not give.
func TestTheBoundIsTheRunsDeadlineAndItsOwnCause(t *testing.T) {
	tk := &ticket.Ticket{ID: "ex-3f9a1c2", To: "api"}
	limits := config.Limits{RunTimeout: config.Duration(90 * time.Minute)}.WithDefaults()
	started := time.Now().Add(-time.Hour)
	if got := (&Driver{Started: started}).started(); !got.Equal(started) {
		t.Errorf("the bound is counted from the command's start, %s, not %s", started, got)
	}
	ctx, cancel, err := bound(context.Background(), started, tk, limits)
	if err != nil {
		t.Fatal(err)
	}
	if deadline := clockOf(ctx).end; !deadline.Equal(started.Add(90*time.Minute)) || ctx.Err() != nil {
		t.Errorf("the run's deadline is %s; want run_timeout after the start", deadline)
	}
	cancel()

	past, cancel, _ := bound(context.Background(), time.Now().Add(-2*time.Hour), tk, limits)
	defer cancel()
	<-past.Done()
	if got := stopped(past); got != "the run's time limit of 1h30m0s passed" {
		t.Errorf("a run past its bound says %q", got)
	}
	// An interrupt that came first is what ended the run, though the bound
	// passes after it.
	parent, interrupt := context.WithCancel(context.Background())
	soon, cancel, _ := bound(parent, time.Now().Add(-limits.RunTimeout.Std()+20*time.Millisecond), tk, limits)
	defer cancel()
	interrupt()
	time.Sleep(50 * time.Millisecond)
	if got := stopped(soon); got != "the run was interrupted" {
		t.Errorf("an interrupt before the bound says %q", got)
	}

	short := config.Limits{RunTimeout: config.Duration(time.Hour)}.WithDefaults()
	if _, _, err := bound(context.Background(), time.Now(), tk, short); err == nil ||
		!strings.Contains(err.Error(), "limits.run_timeout is 1h0m0s") || !strings.Contains(err.Error(), "timeout 1h0m0s plus check_timeout 15m0s") ||
		!strings.Contains(err.Error(), "saasy ticket update ex-3f9a1c2 --limit run_timeout=") {
		t.Errorf("a bound under the session and a gate command: %v", err)
	}
}

// A run that fails because its bound passed says so, at the stage
// it was in, and one that was interrupted says that; the write that records
// either is not cut short by the context that ended. The record says which
// stop it was in failure.cause, time_limit or interrupt, for the daemon's
// judgement, and a failure of the stage's own has no cause.
func TestAFailurePastTheBoundSaysSoAndAnInterruptSaysThat(t *testing.T) {
	t.Parallel()
	limits := config.Limits{Timeout: config.Duration(time.Minute), CheckTimeout: config.Duration(time.Minute), RunTimeout: config.Duration(10 * time.Minute)}.WithDefaults()
	for name, c := range map[string]struct {
		ctx              func(t *testing.T) context.Context
		want, not, cause string
	}{
		"the bound": {func(t *testing.T) context.Context {
			ctx, cancel, err := bound(context.Background(), time.Now().Add(-time.Hour), &ticket.Ticket{ID: "ex-3f9a1c2"}, limits)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(cancel)
			<-ctx.Done()
			return ctx
		}, "the run's time limit of 10m0s passed. claude code session", "interrupted", ticket.CauseTimeLimit},
		"an interrupt": {func(t *testing.T) context.Context {
			ctx, interrupt := context.WithCancel(context.Background())
			interrupt()
			return ctx
		}, "the run was interrupted. claude code session", "time limit", ticket.CauseInterrupt},
		"the stage's own": {func(t *testing.T) context.Context { return context.Background() },
			"claude code session", "the run", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := config.Paths{Root: t.TempDir()}
			svc, rec := claimedRun(t, p, limits)
			a := &attempt{ctx: c.ctx(t), own: svc.As(config.ActorSaasy, boundRun), rec: rec, res: &Result{}, now: time.Now, dir: p.Run(boundRun)}
			res, err := a.fail(StageSession, "claude code session "+boundRun+" was cancelled")
			if err == nil || !strings.Contains(err.Error(), "failed at session: "+c.want) || strings.Contains(err.Error(), c.not) {
				t.Fatalf("want a failure at session holding %q, got %v", c.want, err)
			}
			got, err := svc.Store.ReadRun(boundRun)
			if err != nil || res.Status != ticket.StatusFailed || got.Status != ticket.StatusFailed || got.Failure.Stage != StageSession ||
				!strings.HasPrefix(got.Failure.Reason, c.want) || got.EndedAt == nil {
				t.Errorf("the run's record: %+v, %v", got, err)
			}
			if got.Failure.Cause != c.cause || res.Failure.Cause != c.cause {
				t.Errorf("the failure's cause is %q on the record and %q in the result, want %q", got.Failure.Cause, res.Failure.Cause, c.cause)
			}
			if kept, err := Kept(p, boundRun); err != nil || kept.Failure == nil || kept.Failure.Cause != c.cause {
				t.Errorf("this machine's copy of the record: %+v, %v", kept, err)
			}
		})
	}
}
