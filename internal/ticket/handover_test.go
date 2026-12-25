package ticket

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// Every write by which a run takes up a ticket, or settles or holds it in the
// claim's place, is made for the Builder the ticket is addressed to as the
// records hold it then: one a person addressed to another since the run read
// it is refused with nothing written, naming both; while a run already going
// goes on through its statuses whoever the ticket is addressed to since.
func TestATicketIsTakenUpForTheBuilderItIsAddressedToAlone(t *testing.T) {
	t.Parallel()
	const run, before = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6901", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6900"
	for name, c := range map[string]struct {
		tk   Ticket
		take func(ctx context.Context, own *Service, tk *Ticket, rec *RunRecord) (*Ticket, error)
	}{
		"a settle in the claim's place": {Ticket{Status: StatusReady, Rounds: 2, RoundRuns: 1, ReturnedBy: before}, func(ctx context.Context, own *Service, tk *Ticket, rec *RunRecord) (*Ticket, error) {
			rec.Continues, rec.PRURL = before, "https://github.com/o/api/pull/7"
			return own.SettleAtClaim(ctx, tk.ID, "settled", rec)
		}},
		"a new run's claim": {Ticket{Status: StatusReady}, func(ctx context.Context, own *Service, tk *Ticket, rec *RunRecord) (*Ticket, error) {
			return own.ClaimRun(ctx, tk.ID, 2, 3, rec)
		}},
		"a round's claim": {Ticket{Status: StatusChangesRequested, Rounds: 2}, func(ctx context.Context, own *Service, tk *Ticket, rec *RunRecord) (*Ticket, error) {
			rec.Continues = before
			return own.ClaimRound(ctx, tk.ID, []string{StatusChangesRequested}, config.DefaultLimits, 2, 2, "", "round "+RoundsPlace, rec)
		}},
		"the approval's hold": {Ticket{Status: StatusChangesRequested, Rounds: 3}, func(ctx context.Context, own *Service, tk *Ticket, rec *RunRecord) (*Ticket, error) {
			return own.HoldForApproval(ctx, tk.ID, []string{StatusChangesRequested}, 2, "waits", rec)
		}},
		"the limit's write": {Ticket{Status: StatusReady, Rounds: 1, RoundRuns: 3}, func(ctx context.Context, own *Service, tk *Ticket, rec *RunRecord) (*Ticket, error) {
			return own.BlockAtLimit(ctx, tk.ID, []string{StatusReady}, 3, "runs", rec)
		}},
		"a gate judged again": {Ticket{Status: StatusFailed}, func(ctx context.Context, own *Service, tk *Ticket, rec *RunRecord) (*Ticket, error) {
			return own.Transition(ctx, tk.ID, []string{StatusFailed}, StatusVerifying, "", rec)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc := newTestService(t, "p")
			own := svc.As(config.ActorSaasy, run)
			rec := func(tk *Ticket) *RunRecord {
				return &RunRecord{RunID: run, Ticket: tk.ID, RunEntry: claude, Attempt: AttemptFirst, BuilderPart: BuilderPart{Builder: "b"}}
			}
			// The ticket as the run before this one left it, its comment the
			// ticket's latest run's.
			left := func(tk Ticket) *Ticket {
				made := mustCreate(t, svc, tk)
				made, err := svc.As(config.ActorSaasy, before).Comment(t.Context(), made.ID, "Run left it.")
				if err != nil {
					t.Fatal(err)
				}
				return made
			}
			moved := c.tk
			moved.To = "c"
			tk := left(moved)
			if _, err := c.take(t.Context(), own, tk, rec(tk)); err == nil || !strings.Contains(err.Error(), "ticket "+tk.ID+" is addressed to builder c now, and run "+run+" is builder b's") {
				t.Errorf("for a Builder it is not addressed to: %v", err)
			}
			if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Version != tk.Version || got.Status != tk.Status || len(svc.Store.RunsOf(tk.ID)) != 0 {
				t.Errorf("the refused write moved the ticket: %+v, %v", got, err)
			}
			tk = left(c.tk)
			if _, err := c.take(t.Context(), own, tk, rec(tk)); err != nil {
				t.Errorf("for the Builder it is addressed to: %v", err)
			}
		})
	}

	svc := newTestService(t, "p")
	own, tk := svc.As(config.ActorSaasy, run), mustCreate(t, svc, Ticket{})
	rec := &RunRecord{RunID: run, Ticket: tk.ID, RunEntry: claude, Attempt: AttemptFirst, BuilderPart: BuilderPart{Builder: "b"}}
	if _, err := own.ClaimRun(t.Context(), tk.ID, 2, 3, rec); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(t.Context(), tk.ID, "to c", func(x *Ticket) error { return svc.readdress(x, "c") }); err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{StatusInProgress, StatusVerifying, StatusInReview} {
		from := map[string]string{StatusInProgress: StatusClaimed, StatusVerifying: StatusInProgress, StatusInReview: StatusVerifying}[to]
		if got, err := own.Transition(t.Context(), tk.ID, []string{from}, to, "", rec); err != nil || got.To != "c" || got.Status != to || rec.Builder != "b" {
			t.Fatalf("the run already going, to %s: %+v, %v", to, got, err)
		}
	}
}

// What an update of a task's Builder says its next run goes on with: the
// branch its latest run's record names, one that run pushed or one it
// continued and left at origin, where origin still holds it, and its pull
// request, under the Builder it is addressed to now with that Builder's own;
// whichever Builder of the repository opened the branch. The pull request is
// named only where it is one the poll would take, and the record does not say
// that it merged or was closed; and of the model, the effort, and the limits,
// those alone that the ticket sets itself. Nothing is said where the next run
// goes on with no branch.
func TestAnAddressedTaskSaysTheBranchItsNextRunGoesOnWith(t *testing.T) {
	t.Parallel()
	const run, pull = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6902", "https://github.com/o/api/pull/7"
	const pulls, sets = "pull request", "the ticket sets itself"
	api, ops := config.Builder{Remote: "git@github.com:o/api.git"}, config.Builder{Remote: "git@github.com:o/ops.git"}
	on := config.Builders{"b": api, "c": api, "ops": ops}
	for _, c := range []struct {
		name     string
		change   func(tk *Ticket, rec *RunRecord)
		builders config.Builders
		want     []string // nil where nothing is said
		not      []string
	}{
		{"a branch pushed, with a pull request", func(_ *Ticket, r *RunRecord) { r.PRURL = pull }, on, []string{"its pull request " + pull}, []string{sets}},
		{"a branch pushed, with none", func(*Ticket, *RunRecord) {}, on, []string{"that Builder's model, account, limits, and rounds_before_approval"}, []string{pulls, sets}},
		{"a branch continued and left", func(_ *Ticket, r *RunRecord) {
			r.Pushed, r.ContinuedCommit = false, strings.Repeat("a", 40)
		}, on, []string{}, []string{pulls}},
		{"back to the Builder that opened it", func(tk *Ticket, r *RunRecord) { tk.To, r.Builder, r.PRURL = "b", "c", pull }, on, []string{"its pull request " + pull}, nil},
		{"a pull request closed without merging", func(_ *Ticket, r *RunRecord) {
			r.PRURL, r.Status, r.Failure = pull, StatusFailed, &RunFailure{Stage: StageReview, Reason: "closed"}
		}, on, []string{}, []string{pulls, pull}},
		{"a pull request merged", func(_ *Ticket, r *RunRecord) { r.PRURL, r.MergedCommit = pull, strings.Repeat("c", 40) }, on, []string{}, []string{pulls, pull}},
		{"a run failed elsewhere than at the review", func(_ *Ticket, r *RunRecord) {
			r.PRURL, r.Status, r.Failure = pull, StatusFailed, &RunFailure{Stage: "gate", Reason: "a check failed"}
		}, on, []string{"its pull request " + pull}, nil},
		{"another repository's pull request", func(_ *Ticket, r *RunRecord) { r.PRURL = "https://github.com/o/ops/pull/7" }, on, []string{}, []string{pulls, "o/ops"}},
		{"another host's pull request", func(_ *Ticket, r *RunRecord) { r.PRURL = "https://example.invalid/o/api/pull/7" }, on, []string{}, []string{pulls, "example.invalid"}},
		{"what is no pull request's URL", func(_ *Ticket, r *RunRecord) { r.PRURL = "https://github.com/o/api/issues/7" }, on, []string{}, []string{pulls, "issues"}},
		{"the ticket's own model", func(tk *Ticket, _ *RunRecord) { tk.Model = "claude-opus-5-5" }, on, []string{"under the model " + sets}, []string{"effort"}},
		{"the ticket's own effort", func(tk *Ticket, _ *RunRecord) { tk.Effort = "xhigh" }, on, []string{"under the effort " + sets}, []string{"the model"}},
		{"the ticket's own limits", func(tk *Ticket, _ *RunRecord) { tk.Limits = &config.Limits{MaxTurns: 400} }, on, []string{"under the limits " + sets}, []string{"the model", "effort"}},
		{"the ticket's own model and limits", func(tk *Ticket, _ *RunRecord) {
			tk.Model, tk.Limits = "claude-opus-5-5", &config.Limits{MaxTurns: 400}
		}, on, []string{"under the model and limits " + sets}, []string{"effort"}},
		{"a branch that never reached origin", func(_ *Ticket, r *RunRecord) { r.Pushed = false }, on, nil, nil},
		{"no branch", func(_ *Ticket, r *RunRecord) { r.Branch = "" }, on, nil, nil},
		{"another ticket's branch", func(_ *Ticket, r *RunRecord) { r.Branch = "agent/b/ex-0000000" }, on, nil, nil},
		{"a done ticket", func(tk *Ticket, _ *RunRecord) { tk.Status = StatusDone }, on, nil, nil},
		{"no run", func(tk *Ticket, _ *RunRecord) { tk.Comments = nil }, on, nil, nil},
		{"a Builder of another repository", func(*Ticket, *RunRecord) {}, config.Builders{"b": ops, "c": api}, nil, nil},
		{"the run of a Builder of another repository", func(_ *Ticket, r *RunRecord) { r.Builder = "ops" }, on, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			svc := newTestService(t, "p")
			tk := mustCreate(t, svc, Ticket{To: "c", Status: StatusChangesRequested})
			tk, err := svc.As(config.ActorSaasy, run).Comment(t.Context(), tk.ID, "Run opened its pull request.")
			if err != nil {
				t.Fatal(err)
			}
			branch := "agent/b/" + tk.ID + "-title"
			rec := &RunRecord{RunID: run, Ticket: tk.ID, RunEntry: claude, Attempt: AttemptFirst, Status: StatusInReview,
				BuilderPart: BuilderPart{Builder: "b", Branch: branch, BaseCommit: strings.Repeat("b", 40), VerifiedCommit: strings.Repeat("a", 40), Pushed: true}}
			c.change(tk, rec)
			if err := svc.WriteRun(t.Context(), rec); err != nil {
				t.Fatal(err)
			}
			got := svc.goesOn(tk, c.builders)
			if c.want == nil {
				if got != "" {
					t.Errorf("said %q", got)
				}
				return
			}
			for _, want := range append([]string{"ticket " + tk.ID, "its branch " + branch, "where origin still holds it", "under builder " + tk.To}, c.want...) {
				if !strings.Contains(got, want) {
					t.Errorf("said %q; want it to hold %q", got, want)
				}
			}
			for _, not := range c.not {
				if strings.Contains(got, not) {
					t.Errorf("said %q; want no %q", got, not)
				}
			}
		})
	}
}

// Where a ticket's latest run, or the branch its record and the host name, is
// of a Builder that the charter registers on the repository no longer, the
// poll's reason says first to register it there again, naming it, and only
// then to settle the ticket by hand or to mend the record, which is true. A
// head that is another ticket's branch, or not the one the record names, is
// told no such thing.
func TestAPullRequestOfABuilderNoLongerRegisteredSaysToRegisterItFirst(t *testing.T) {
	t.Parallel()
	const own, gones = "agent/b/ex-3f9a1c2", "agent/gone/ex-3f9a1c2"
	held := func(builder, branch string) LatestPull {
		return LatestPull{Ticket: &Ticket{ID: "ex-3f9a1c2", To: "b"}, Record: &RunRecord{RunID: "run-a", BuilderPart: BuilderPart{Builder: builder, Branch: branch}}, Project: "p", On: []string{"b", "web"}}
	}
	for name, c := range map[string]struct {
		why       string
		registers bool
	}{
		"its latest run":                    {held("gone", own).OtherBuilder(), true},
		"its branch":                        {held("b", gones).OtherBranch(gones), true},
		"another ticket's branch":           {held("b", "agent/gone/ex-0000001").OtherBranch("agent/gone/ex-0000001"), false},
		"a branch the record does not name": {held("b", own).OtherBranch(gones), false},
		"a shadow's branch":                 {held("b", "shadow/gone/ex-3f9a1c2").OtherBranch("shadow/gone/ex-3f9a1c2"), false},
	} {
		first, other := strings.Index(c.why, RegisterAgain("gone")), strings.Index(c.why, "it is left alone until")
		if (first >= 0) != c.registers || other < 0 || first > other {
			t.Errorf("%s: %q; want it to say to register the Builder again before any other way: %v", name, c.why, c.registers)
		}
	}
	if said := RegisterAgain("gone"); !strings.Contains(said, "builder gone") || !strings.Contains(said, "register it on the repository again") {
		t.Errorf("the mend does not name the Builder and what to do: %q", said)
	}
}

// The index's row of a pull request that one Builder opened and another of
// its repository built the next round of is one row, under the ticket, the
// entry, and the level of its first run, with both runs, both runs' cost, and
// its fix round, merged by the later run's record.
func TestAPullRequestTwoBuildersBuiltIsOneRowOfItsFirstRuns(t *testing.T) {
	noResultOf(t)
	runs := []*RunRecord{
		tallyRun("0000000er001", "ex-1111111", 0, 5, "passed", 1, func(r *RunRecord) { r.Round, r.PRURL = 1, prURL(21) }),
		tallyRun("0000000er002", "ex-1111111", 10, 15, "passed", 2, func(r *RunRecord) {
			r.Builder, r.RunEntry, r.Attempt, r.Level = "web", BuilderEntry("code", "codex", "gpt-6-astra", "high"), AttemptRound, 2
			r.Round, r.PRURL, r.Status, r.VerifiedCommit, r.MergedCommit = 2, prURL(21), StatusDone, headA, headB
		}),
	}
	got := pullRows(t, runs, `pr, ticket, harness, model, level, runs, cost_usd, fix_rounds, state`)
	if want := []string{"21 ex-1111111 claudecode claude-opus-5-5 3 2 3 1 merged"}; !slices.Equal(got, want) {
		t.Errorf("the pull requests' rows: %q, want %q", got, want)
	}
}
