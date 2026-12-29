package run

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Every refusal of a run of a shadow has words of its own, built in one
// place, each carrying the facts its code names; a gate-again's said as one.
func TestEachShadowRefusalSaysItsFacts(t *testing.T) {
	t.Parallel()
	e := ShadowRefusedError{Ticket: "ex-0000001", Builder: "kit", Mark: "web", Run: "run-1", Why: "its run run-1 ended blocked"}
	for code, facts := range map[ShadowRefusal][]string{
		ShadowRefusedNotMarked:     {"no shadow mark", "kit"},
		ShadowRefusedMark:          {`"web"`, "kit"},
		ShadowRefusedUnclaimed:     {"its run run-1 ended blocked"},
		ShadowRefusedNoRecord:      {"its run run-1 ended blocked"},
		ShadowRefusedGoing:         {"is going", "its run run-1 ended blocked"},
		ShadowRefusedDone:          {"run-1", "ended done"},
		ShadowRefusedWaits:         {"run-1", "waits to be continued", "its run run-1 ended blocked", "continue-shadow ex-0000001"},
		ShadowRefusedSettled:       {"its run run-1 ended blocked", "no run of a shadow starts"},
		ShadowRefusedGateAgainOwed: {"run-1", "its run run-1 ended blocked", "--gate-again --shadow kit"},
		ShadowRefusedNoGateAgain:   {"owed no gate-again", "its run run-1 ended blocked"},
		ShadowRefusedElsewhere:     {"its run run-1 ended blocked"},
		ShadowRefusedOther:         {"its run run-1 ended blocked"},
	} {
		e.Code, e.GateAgain = code, false
		for _, want := range append(facts, "no shadow of ticket ex-0000001 was started") {
			if words := e.Error(); !strings.Contains(words, want) {
				t.Errorf("%s: %q lacks %q", code, words, want)
			}
		}
		e.GateAgain = true
		if words := e.Error(); !strings.Contains(words, "was taken up again") {
			t.Errorf("%s, a gate-again: %q", code, words)
		}
	}
}

func TestEachShadowRefusalHasACodeItsMessageAndItsHint(t *testing.T) {
	t.Parallel()
	const why, way = "it is owed on host-b", "it may be continued again, as a ready here"
	given := map[cli.ErrorCode]ShadowRefusal{}
	for refusal, want := range map[ShadowRefusal]struct {
		code                cli.ErrorCode
		message, join, hint string
		ways                bool
	}{
		ShadowRefusedNotMarked:     {code: "shadow-not-marked", message: "has no shadow mark"},
		ShadowRefusedMark:          {code: "shadow-marked-for-another-builder", message: `"web"`},
		ShadowRefusedUnclaimed:     {code: "shadow-without-real-run", message: why},
		ShadowRefusedNoRecord:      {code: "shadow-real-run-record-missing", message: why},
		ShadowRefusedGoing:         {code: "shadow-already-running", message: "is going"},
		ShadowRefusedDone:          {code: "shadow-already-done", message: "ended done"},
		ShadowRefusedWaits:         {code: "shadow-waits-to-be-continued", message: "run-1 waits to be continued", join: "; ", hint: "`saasy ticket continue-shadow ex-0000001`"},
		ShadowRefusedSettled:       {code: "shadow-pull-request-settled", message: "no run of a shadow starts"},
		ShadowRefusedGateAgainOwed: {code: "shadow-owed-gate-again", message: "run-1 is owed a gate-again", join: ": ", hint: "--gate-again --shadow kit"},
		ShadowRefusedNoGateAgain:   {code: "shadow-owed-no-gate-again", message: "owed no gate-again", join: ": ", hint: "as a ready here", ways: true},
		ShadowRefusedElsewhere:     {code: "shadow-gate-again-on-another-machine", message: "host-b", join: ": ", hint: "as a ready here", ways: true},
		ShadowRefusedOther:         {message: why},
	} {
		e := &ShadowRefusedError{Ticket: "ex-0000001", Code: refusal, Builder: "kit", Mark: "web", Run: "run-1", Why: why}
		if want.ways {
			e.Why, e.Way = why+": "+way, way
		}
		for again, opening := range map[bool]string{false: "no shadow of ticket ex-0000001 was started: ", true: "no shadow of ticket ex-0000001 was taken up again: "} {
			e.GateAgain = again
			v := cli.ValuesOf(fmt.Errorf("around: %w", e))
			if v.Code != want.code || !strings.HasPrefix(v.Message, "around: "+opening) || !strings.Contains(v.Message, want.message) || (v.Hint == "") != (want.hint == "") || !strings.Contains(v.Hint, want.hint) {
				t.Errorf("%s: %+v, want %+v", refusal, v, want)
			}
			if whole := v.Message + want.join + v.Hint; whole != "around: "+e.Error() {
				t.Errorf("%s: the message and the hint are %q, and the sentence %q", refusal, whole, e.Error())
			}
		}
		if before, twice := given[want.code]; twice {
			t.Errorf("%s and %s share the code %s", before, refusal, want.code)
		}
		given[want.code] = refusal
	}
}

func TestARecordsWayOnIsTheEndOfItsWord(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	tk := &ticket.Ticket{ID: "ex-0000001", To: "api", Shadow: "web"}
	blocked := func(change func(*ticket.RunRecord)) []*ticket.RunRecord {
		r := &ticket.RunRecord{RunID: "run-1", Ticket: tk.ID, Attempt: ticket.AttemptShadow, Status: ticket.StatusBlocked, StartedAt: start, SessionEnd: ticket.SessionOwnTimeLimit, Machine: "host-b",
			BuilderPart: ticket.BuilderPart{Builder: "web", ShadowOf: "real", VerifiedCommit: strings.Repeat("a", 40), Pushed: true}}
		change(r)
		return []*ticket.RunRecord{r}
	}
	for _, row := range []struct {
		name string
		runs []*ticket.RunRecord
		way  []string
	}{
		{"a commit in another machine's clone", blocked(func(*ticket.RunRecord) {}), []string{"continue it there", "as a ready", "new session"}},
		{"a run that started nothing", blocked(func(r *ticket.RunRecord) {
			r.SessionEnd, r.Held = "", &ticket.ShadowHeld{Why: ticket.HeldAtRunsLimit, Said: "at its limit"}
		}), []string{"continue it", "as a ready"}},
		{"a push refused under its lease", blocked(func(r *ticket.RunRecord) {
			r.Status, r.LeaseRefused, r.Failure = ticket.StatusFailed, true, &ticket.RunFailure{Stage: StagePush, Reason: "refused"}
		}), []string{"continue it", "as a ready", "the branch at origin is settled"}},
		{"a declared end, with no way on said", blocked(func(r *ticket.RunRecord) { r.SessionEnd = ticket.SessionDeclared }), nil},
	} {
		w := ShadowWaiting(tk, row.runs, "host-a", ticket.ContinueGateAgain)
		if w.Waits || (w.Way == "") != (row.way == nil) || w.Why == "" || w.Way != "" && !strings.HasSuffix(w.Why, ": "+w.Way) {
			t.Errorf("%s: %+v, want a way that says %q", row.name, w, row.way)
		}
		for _, fact := range row.way {
			if !strings.Contains(w.Way, fact) {
				t.Errorf("%s: the way %q lacks %q", row.name, w.Way, fact)
			}
		}
	}
	again := blocked(func(r *ticket.RunRecord) { r.Continuation = &ticket.ShadowContinuation{As: ticket.ContinueGateAgain} })
	if s := ShadowNow(again, "host-a"); !s.Elsewhere || !strings.Contains(s.Way, "continued again") || !strings.Contains(s.Way, "as a ready") || !strings.HasSuffix(s.Why, ": "+s.Way) {
		t.Errorf("a gate-again owed on another machine: %+v", s)
	}
}

// A refusal of an owed run of a shadow before its record frees by itself,
// and writes nothing in its place, for another run on its repository or of its
// shadow, a pause, a sign-in of its account, or an interrupt; any other, a
// time limit that passed among them, is held.
func TestARefusalThatFreesByItselfIsNotHeld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	busy := &RepositoryBusyError{errors.New("another run is on its repository")}
	interrupted, stop := context.WithCancel(ctx)
	stop()
	limited, cut := context.WithCancelCause(ctx)
	cut(&TimeLimitError{Limit: config.Duration(time.Hour)})
	for _, row := range []struct {
		name    string
		ctx     context.Context
		err     error
		passing bool
	}{
		{"a busy repository", ctx, fmt.Errorf("wrapped: %w", busy), true},
		{"another run of the shadow, or a pause", ctx, fmt.Errorf("wrapped: %w", &NotNowError{cli.WithHint(CodeBuilderPaused, errors.New("builder b is paused"), "; ", "lift it")}), true},
		{"a sign-in of its account", ctx, credentials.ErrAccountLocked, true},
		{"an interrupt", interrupted, errors.New("the fetch was cut short"), true},
		{"its own time limit", limited, errors.New("the fetch was cut short"), false},
		{"its host", ctx, errors.New("minting a token: GitHub answered 503"), false},
	} {
		if got := passing(row.ctx, row.err); got != row.passing {
			t.Errorf("%s: passing %v, want %v", row.name, got, row.passing)
		}
	}
}

// A shadow's first run takes its first real run's recorded limits, a first
// run being one after none but writes in place of a run refused before it
// started; any later run takes the ticket's as they stand.
func TestAShadowsFirstRunIsOneAfterNothingButRefusals(t *testing.T) {
	t.Parallel()
	ch := &charter.Charter{Builders: config.Builders{"api": {}}}
	recorded := config.Limits{RunTimeout: config.Duration(3 * time.Hour)}
	raised := config.Limits{RunTimeout: config.Duration(9 * time.Hour)}
	tk := &ticket.Ticket{ID: "ex-0000001", To: "api", Limits: &raised}
	shadowed := &ticket.RunRecord{RunID: "real", Limits: &recorded}
	refused := &ticket.RunRecord{RunID: "held", Held: &ticket.ShadowHeld{Why: ticket.HeldRefused, Said: "its host"}}
	atLimit := &ticket.RunRecord{RunID: "limit", Held: &ticket.ShadowHeld{Why: ticket.HeldAtRunsLimit, Said: "at its limit"}}
	ran := &ticket.RunRecord{RunID: "ran", SessionEnd: ticket.SessionServer}
	for _, row := range []struct {
		name    string
		shadows []*ticket.RunRecord
		want    time.Duration
	}{
		{"none", nil, 3 * time.Hour},
		{"refusals alone", []*ticket.RunRecord{refused, refused}, 3 * time.Hour},
		{"a run", []*ticket.RunRecord{refused, ran}, 9 * time.Hour},
		{"a write at its runs", []*ticket.RunRecord{atLimit}, 9 * time.Hour},
	} {
		if got := ShadowLimits(ch, tk, shadowed, row.shadows).RunTimeout.Std(); got != row.want {
			t.Errorf("%s: %s, want %s", row.name, got, row.want)
		}
	}
}

// A shadow's gate-again walks back as a real one does: a chain through the
// write at its round's runs is refused; a run that committed nothing whose
// failure records a cause, or whose commit collect refused, is refused and
// not passed over; and each is said before a continuation as a gate-again is
// offered (ShadowWaiting), a run passed over through a refusal of its own,
// and the empty run itself, taken up.
func TestAShadowsTakeUpStopsWhereARealOneStops(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	verified := strings.Repeat("b", 40)
	n := 0
	at := func(change func(*ticket.RunRecord)) *ticket.RunRecord {
		n++
		r := &ticket.RunRecord{RunID: fmt.Sprintf("run-%02d", n), Ticket: "ex-0000001", Attempt: ticket.AttemptShadow, StartedAt: start.Add(time.Duration(n) * time.Hour),
			BuilderPart: ticket.BuilderPart{Builder: "web", ShadowOf: "real", Branch: "shadow/web/ex-0000001"}}
		change(r)
		return r
	}
	capped := at(func(r *ticket.RunRecord) {
		r.Status, r.SessionEnd, r.Outcome, r.VerifiedCommit, r.Pushed = ticket.StatusBlocked, ticket.SessionCap, "error_max_turns", verified, true
	})
	onCapped := func(after *ticket.RunRecord, change func(*ticket.RunRecord)) *ticket.RunRecord {
		return at(func(r *ticket.RunRecord) {
			r.ShadowContinues, r.ContinuedCommit = after.RunID, verified
			change(r)
		})
	}
	empty := func(after *ticket.RunRecord, change func(*ticket.RunRecord)) *ticket.RunRecord {
		return onCapped(after, func(r *ticket.RunRecord) {
			r.Status, r.SessionEnd, r.Failure = ticket.StatusFailed, ticket.SessionSuccess, &ticket.RunFailure{Stage: StageCollect, Reason: "nothing new"}
			if change != nil {
				change(r)
			}
		})
	}
	held := func(why ticket.HeldWhy) func(*ticket.RunRecord) {
		return func(r *ticket.RunRecord) {
			r.Status, r.Held = ticket.StatusBlocked, &ticket.ShadowHeld{Why: why, Said: "held"}
		}
	}
	limit := onCapped(capped, held(ticket.HeldAtRunsLimit))
	throughLimit := empty(limit, nil)
	refusal := onCapped(capped, held(ticket.HeldRefused))
	throughRefusal := empty(refusal, nil)
	caused := empty(capped, func(r *ticket.RunRecord) { r.Failure.Cause = ticket.CauseTimeLimit })
	refusedCommit := empty(capped, func(r *ticket.RunRecord) { r.RefusedCommit = strings.Repeat("c", 40) })
	earlierCaused := empty(caused, nil)
	tk := &ticket.Ticket{ID: "ex-0000001", Shadow: "web"}
	for _, row := range []struct {
		name  string
		chain []*ticket.RunRecord
		taken bool
		said  string
	}{
		{"through the write at its round's runs", []*ticket.RunRecord{capped, limit, throughLimit}, false, "limit on its round's runs"},
		{"through a refusal of its own", []*ticket.RunRecord{capped, refusal, throughRefusal}, true, ""},
		{"a cause recorded", []*ticket.RunRecord{capped, caused}, false, "records a cause (time_limit)"},
		{"a commit collect refused", []*ticket.RunRecord{capped, refusedCommit}, false, "collect refused its commit"},
		{"an earlier one with a cause recorded", []*ticket.RunRecord{capped, caused, earlierCaused}, false, "is not passed over: its failure records a cause"},
	} {
		last := row.chain[len(row.chain)-1]
		up, _, _, why := shadowTakenUp(last, byIDIn(row.chain))
		if (up == capped) != row.taken || !strings.Contains(why, row.said) {
			t.Errorf("%s: takes up %v, %q", row.name, up, why)
		}
		last.Continuation = nil
		w := ShadowWaiting(tk, row.chain, "", ticket.ContinueGateAgain)
		if w.Waits != row.taken || !strings.Contains(w.Why, row.said) {
			t.Errorf("%s: a continuation as a gate-again offered %v: %q", row.name, w.Waits, w.Why)
		}
	}
}

// The sweep removes the clone of a shadow's run that continued its own
// branch and committed nothing, its branch and HEAD at the commit it
// continued, as a round's is; one past that commit is kept.
func TestTheSweepRemovesAContinuedShadowsCloneThatHoldsNothingNew(t *testing.T) {
	t.Parallel()
	base, from := strings.Repeat("a", 40), strings.Repeat("b", 40)
	rec := &ticket.RunRecord{RunID: "run-1", Attempt: ticket.AttemptShadow, Status: ticket.StatusFailed, Failure: &ticket.RunFailure{Stage: StageCollect, Reason: "nothing new"},
		BuilderPart: ticket.BuilderPart{Builder: "web", ShadowOf: "real", Branch: "shadow/web/ex-0000001", BaseCommit: base, ContinuedCommit: from}}
	if why := spare(rec, vcs.Tips{Branch: from, Head: from}, nil); why != "" {
		t.Errorf("a continued shadow's clone at the commit it continued is kept: %q", why)
	}
	if why := spare(rec, vcs.Tips{Branch: strings.Repeat("c", 40), Head: from}, nil); !strings.Contains(why, "may hold work origin does not") {
		t.Errorf("a continued shadow's clone past the commit it continued: %q", why)
	}
}

// Every refused call's reason on a run's record, a real run's and a shadow's
// alike, is scrubbed of the run's secrets and bounded, as its input is: the
// Codex launcher reads it from the guard's record, which the session can
// write, and the Claude launcher's from the session's own stream, both onto
// the record the same.
func TestEveryDenialsReasonIsScrubbedAndBounded(t *testing.T) {
	t.Parallel()
	secrets := []held{{"the login token", runner.Secret(testLogin)}}
	for _, attempt_ := range []string{ticket.AttemptFirst, ticket.AttemptShadow} {
		rec := &ticket.RunRecord{RunID: "run-1", Attempt: attempt_, Denials: []ticket.RunDenial{
			{Tool: "Bash", Input: "echo", Reason: "the guard refused `cat " + testLogin + "`: " + strings.Repeat("x", denialMax)},
		}}
		(&attempt{rec: rec, secrets: secrets}).scrub()
		if got := rec.Denials[0].Reason; strings.Contains(got, testLogin) || len([]rune(got)) > denialMax+3 || !strings.HasPrefix(got, "the guard refused `cat ") {
			t.Errorf("%s: the denial's reason: %.80q (%d runes)", attempt_, got, len([]rune(got)))
		}
	}
}
