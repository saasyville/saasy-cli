package run

import (
	"context"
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
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The run command's shadow form. --gate-again with --shadow is the shadow's
// gate-again, --shadow alone its session run, --gate-again alone a real run's
// gate judged again, and neither a session run; a run refused for another run
// on its repository, or for a sign-in of its account, exits 75 with its
// words, wrapped or not, and any other refusal is its own error. --shadow
// starting Driver.Shadow is shadowed's first look, in this package's
// integration rows (TestAShadowRunsBesideItsRealRun), and the shadow's
// gate-again run whole is TestAShadowsGateAgainJudgesItsCommitWithNoSession.
func TestTheRunCommandsShadowForm(t *testing.T) {
	t.Parallel()
	d := &Driver{}
	for _, row := range []struct {
		again  bool
		shadow string
		form   runForm
	}{{true, "web", formShadowGateAgain}, {false, "web", formShadow}, {true, "", formGateAgain}, {false, "", formSession}} {
		if got := formOf(row.again, row.shadow); got != row.form {
			t.Errorf("--gate-again %v, --shadow %q: %s, want %s", row.again, row.shadow, got, row.form)
		}
		if start, err := d.form(row.again, row.shadow); start == nil || err != nil {
			t.Errorf("--gate-again %v, --shadow %q: no run started (%v)", row.again, row.shadow, err)
		}
	}
	busy := &RepositoryBusyError{errors.New("ticket ex-0000001 of builder b is in_progress, a real run on its own repository")}
	signIn := fmt.Errorf("builder b's account plan is being signed in or removed on this machine: %w", credentials.ErrAccountLocked)
	for _, err := range []error{busy, fmt.Errorf("ticket ex-0000002 was not taken up again: %w", busy), signIn} {
		var exit *cli.Exit
		if !errors.As(refusal(err), &exit) || exit.Code != BusyExit || BusyExit != 75 || exit.Text != "error: "+err.Error() {
			t.Errorf("a refusal for a busy repository: %#v", refusal(err))
		}
	}
	other := errors.New("preflight failed")
	if got := refusal(other); got != other {
		t.Errorf("another refusal: %v", got)
	}
}

// Each try of a shadow is judged by a
// real run's table (Judge), the one function the daemon reads too
// (ShadowNow): a stop or a restart, a run's process gone, a launch's own
// failure, the gate's own error, and the vendor's failure are owed their next
// run; the work's own API error, a Codex turn failed with no failure
// upstream, the account's refusal, and a cap of the work's wait to be
// continued, its result while they are not, and a try done or still going is
// owed none.
func TestAShadowsTriesAreJudgedByARealRunsTable(t *testing.T) {
	t.Parallel()
	verified := strings.Repeat("a", 40)
	failed := func(stage, cause string, change func(*ticket.RunRecord)) *ticket.RunRecord {
		r := &ticket.RunRecord{Status: ticket.StatusFailed, Attempt: ticket.AttemptShadow, Failure: &ticket.RunFailure{Stage: stage, Reason: "r", Cause: cause}}
		if change != nil {
			change(r)
		}
		return r
	}
	for _, row := range []struct {
		name  string
		rec   *ticket.RunRecord
		again bool
		next  ShadowNext
	}{
		{"a stop or a restart, its session interrupted", failed(StageSession, ticket.CauseInterrupt, func(r *ticket.RunRecord) { r.SessionEnd = ticket.SessionInterrupt }), true, ShadowNew},
		{"interrupted at its gate", failed(StageGate, ticket.CauseInterrupt, func(r *ticket.RunRecord) { r.SessionEnd, r.VerifiedCommit = ticket.SessionSuccess, verified }), true, ShadowGateAgain},
		{"its process gone", failed(StageRun, "", nil), true, ShadowNew},
		{"its process gone after its commit was verified", failed(StageRun, "", func(r *ticket.RunRecord) { r.VerifiedCommit = verified }), true, ShadowGateAgain},
		{"its launch's own failure", failed(StageLaunch, "", nil), true, ShadowNew},
		{"the gate's own error", failed(StageGate, "", func(r *ticket.RunRecord) {
			r.SessionEnd, r.VerifiedCommit, r.Gate = ticket.SessionSuccess, verified, []ticket.GateResult{{Check: "test", Passed: true}}
		}), true, ShadowGateAgain},
		{"the vendor's failure", failed(StageSession, "", func(r *ticket.RunRecord) { r.SessionEnd, r.Outcome = ticket.SessionServer, "error_during_execution" }), true, ShadowNew},
		{"the work's own API error", failed(StageSession, "", func(r *ticket.RunRecord) {
			r.SessionEnd, r.Outcome, r.TerminalReason, r.APIErrorStatus = ticket.SessionServer, "success", "api_error", 400
		}), false, ""},
		{"a Codex turn failed with no failure upstream", failed(StageSession, "", func(r *ticket.RunRecord) { r.SessionEnd, r.Outcome = ticket.SessionServer, "turn_failed" }), false, ""},
		{"the account's refusal", failed(StageSession, "", func(r *ticket.RunRecord) {
			r.SessionEnd, r.Outcome, r.APIError = ticket.SessionServer, "success", "billing_error"
		}), false, ""},
		{"a cap of the work's", failed(StageSession, "", func(r *ticket.RunRecord) { r.SessionEnd, r.Outcome = ticket.SessionCap, "error_max_turns" }), false, ""},
		{"done", &ticket.RunRecord{Status: ticket.StatusDone}, false, ""},
		{"still going", &ticket.RunRecord{Status: ticket.StatusInProgress}, false, ""},
	} {
		// One try, counted once among its round's runs, as the old count held
		// each shadow to one try; its next run's form the table's.
		s := ShadowNow([]*ticket.RunRecord{row.rec}, "")
		waits := row.rec.Status == ticket.StatusFailed && !row.again
		if (s.Next != "") != row.again || s.Next != row.next || s.Waits != waits || s.Retries != 0 || s.Runs != 1 {
			t.Errorf("%s: %+v; want owed %v, its next run %q, one run", row.name, s, row.again, row.next)
		}
	}
}

// A shadow is counted on its own records, as a real run is on its ticket:
// each retry the table owes is spent there, two at most, the third end it
// sends again waiting; again from the branch spends none and continues the
// branch at its pushed commit; each run that started a session counts one of
// its round's runs; a continuation as a ready starts both counts again and
// continues the branch where the waiting record left it at origin, and from
// the base where it left none; one as a gate-again owes a gate-again whatever
// the retries spent; and a gate-again owed on another machine's record
// waits, its commit in that machine's clone.
func TestAShadowIsCountedOnItsOwnRecords(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	verified := strings.Repeat("b", 40)
	n := 0
	run := func(change func(*ticket.RunRecord)) *ticket.RunRecord {
		n++
		r := &ticket.RunRecord{RunID: fmt.Sprintf("run-%02d", n), Attempt: ticket.AttemptShadow, ShadowOf: "real", StartedAt: start.Add(time.Duration(n) * time.Hour),
			SessionEnd: ticket.SessionServer, Status: ticket.StatusFailed, Machine: "host-a", Failure: &ticket.RunFailure{Stage: StageSession, Reason: "r"}, Outcome: "error_during_execution"}
		r.Branch = "shadow/web/ex-0000001"
		if change != nil {
			change(r)
		}
		return r
	}
	vendor := func() *ticket.RunRecord { return run(nil) }
	gateOwn := func() *ticket.RunRecord {
		return run(func(r *ticket.RunRecord) {
			r.SessionEnd, r.Outcome, r.VerifiedCommit, r.Pushed = ticket.SessionSuccess, "success", verified, true
			r.Failure = &ticket.RunFailure{Stage: StageGate, Reason: "r"}
			r.Gate = []ticket.GateResult{{Check: "test", Passed: false, Mend: ticket.MendWork}}
		})
	}
	declared := func() *ticket.RunRecord {
		return run(func(r *ticket.RunRecord) {
			r.SessionEnd, r.Declared, r.Outcome = ticket.SessionDeclared, "cannot-complete", ""
		})
	}
	continued := func(r *ticket.RunRecord, as ticket.ContinueAs) *ticket.RunRecord {
		r.Continuation = &ticket.ShadowContinuation{As: as, At: r.StartedAt.Add(time.Minute), By: "architect", Answer: "the answer"}
		return r
	}

	one, two, three := vendor(), vendor(), vendor()
	for i, row := range []struct {
		recs    []*ticket.RunRecord
		next    ShadowNext
		retries int
		runs    int
	}{
		{[]*ticket.RunRecord{one}, ShadowNew, 0, 1},
		{[]*ticket.RunRecord{one, two}, ShadowNew, 1, 2},
		{[]*ticket.RunRecord{one, two, three}, "", 2, 3},
	} {
		s := ShadowNow(row.recs, "host-a")
		if s.Next != row.next || s.Retries != row.retries || s.Runs != row.runs || s.Waits != (row.next == "") {
			t.Errorf("row %d: %+v", i, s)
		}
	}
	// Continued as a ready after its retries were spent: counted again from
	// none, and a new run, no branch of it at origin.
	s := ShadowNow([]*ticket.RunRecord{one, two, continued(vendor(), ticket.ContinueReady)}, "host-a")
	if s.Next != ShadowNew || s.Retries != 0 || s.Runs != 0 || s.Continued != ticket.ContinueReady {
		t.Errorf("continued as a ready: %+v", s)
	}
	// The work's own gate failure, pushed: again from the branch, no retry.
	before := vendor()
	gated := gateOwn()
	s = ShadowNow([]*ticket.RunRecord{before, gated}, "host-a")
	if s.Next != ShadowBranch || s.Retries != 1 || shadowBranchAt(gated) != verified {
		t.Errorf("a gate failure of the work's own: %+v", s)
	}
	// A declaration with its branch pushed waits; continued as a ready, the
	// next run continues the branch at its pushed commit.
	waiting := run(func(r *ticket.RunRecord) {
		r.SessionEnd, r.Declared, r.Outcome, r.Status, r.Failure = ticket.SessionDeclared, "spec-question", "", ticket.StatusBlocked, nil
		r.VerifiedCommit, r.Pushed = verified, true
	})
	if s = ShadowNow([]*ticket.RunRecord{waiting}, "host-a"); !s.Waits || s.Next != "" {
		t.Errorf("a declaration with commits: %+v", s)
	}
	if s = ShadowNow([]*ticket.RunRecord{continued(waiting, ticket.ContinueReady)}, "host-a"); s.Next != ShadowBranch {
		t.Errorf("a declaration with commits continued: %+v", s)
	}
	// A declaration with nothing committed waits, and a ready starts anew.
	if s = ShadowNow([]*ticket.RunRecord{continued(declared(), ticket.ContinueReady)}, "host-a"); s.Next != ShadowNew {
		t.Errorf("a declaration with nothing committed continued: %+v", s)
	}
	// A cap at its turns, pushed: a gate-again continuation owes a gate-again
	// whatever its retries.
	first, second := vendor(), vendor()
	capped := run(func(r *ticket.RunRecord) {
		r.SessionEnd, r.Outcome, r.Status, r.Failure, r.VerifiedCommit, r.Pushed = ticket.SessionCap, "error_max_turns", ticket.StatusBlocked, nil, verified, true
	})
	if why := ShadowGateAgainRefused(capped, nil); why != "" {
		t.Errorf("a cap's gate-again refused: %s", why)
	}
	if s = ShadowNow([]*ticket.RunRecord{first, second, continued(capped, ticket.ContinueGateAgain)}, "host-a"); s.Next != ShadowGateAgain || s.Retries != 2 {
		t.Errorf("a gate-again continuation after the retries: %+v", s)
	}
	// A run continued from an answered question that died after its commit
	// was verified: a gate-again here, taking up the dead run itself, and a
	// wait where its record is another machine's.
	asked := continued(run(func(r *ticket.RunRecord) {
		r.SessionEnd, r.Declared, r.Outcome, r.Status, r.Failure = ticket.SessionDeclared, "spec-question", "", ticket.StatusBlocked, nil
		r.VerifiedCommit, r.Pushed = strings.Repeat("c", 40), true
	}), ticket.ContinueReady)
	dead := func() *ticket.RunRecord {
		return run(func(r *ticket.RunRecord) {
			r.SessionEnd, r.Outcome, r.VerifiedCommit, r.Failure = ticket.SessionSuccess, "success", verified, &ticket.RunFailure{Stage: StageRun, Reason: "gone"}
			r.ShadowContinues, r.ContinuedCommit = asked.RunID, asked.VerifiedCommit
		})
	}
	died := dead()
	if s = ShadowNow([]*ticket.RunRecord{asked, died}, "host-a"); s.Next != ShadowGateAgain || s.Runs != 1 || s.Retries != 0 {
		t.Errorf("a dead continued shadow: %+v", s)
	}
	if up, round, _, why := shadowTakenUp(died, byIDIn([]*ticket.RunRecord{asked, died})); up != died || round != nil {
		t.Errorf("the dead continued shadow's gate-again takes up %+v: %s", up, why)
	}
	if s = ShadowNow([]*ticket.RunRecord{asked, dead()}, "host-b"); s.Next != "" || !s.Waits {
		t.Errorf("another machine's dead shadow: %+v", s)
	}
	if ShadowGateAgainRefused(declared(), nil) == "" || ShadowGateAgainRefused(waiting, nil) == "" {
		t.Error("a gate-again took up a declared end")
	}
	// A run sent back, by the fact its run wrote: not judged, no retry, its
	// branch continued again, its input the run it continued; a write that
	// started nothing waits, and a gate-again of it takes up the run it would
	// have taken up.
	sent := run(func(r *ticket.RunRecord) {
		r.ShadowContinues, r.ContinuedCommit, r.SentBack = asked.RunID, asked.VerifiedCommit, true
	})
	if s = ShadowNow([]*ticket.RunRecord{asked, sent}, "host-a"); !s.SentBack || s.Next != ShadowBranch || s.Retries != 0 || s.Input != asked || retried(sent) {
		t.Errorf("a run sent back: %+v", s)
	}
	// The same shape with no such fact, its collect failed on another cause:
	// judged, a retry spent, not sent back.
	cut := run(func(r *ticket.RunRecord) { r.ShadowContinues, r.ContinuedCommit = asked.RunID, asked.VerifiedCommit })
	if s = ShadowNow([]*ticket.RunRecord{asked, cut}, "host-a"); s.SentBack || ShadowSentBack(cut) || !retried(cut) || s.Input != cut {
		t.Errorf("a run whose collect failed on another cause: %+v", s)
	}
	cappedAt := run(func(r *ticket.RunRecord) {
		r.SessionEnd, r.Outcome, r.Status, r.Failure, r.VerifiedCommit, r.Pushed = ticket.SessionCap, "error_max_turns", ticket.StatusBlocked, nil, verified, true
	})
	held := run(func(r *ticket.RunRecord) {
		r.SessionEnd, r.Outcome, r.Status, r.Failure, r.ShadowContinues = "", "", ticket.StatusBlocked, nil, cappedAt.RunID
		r.Held = &ticket.ShadowHeld{Why: ticket.HeldGateAgainRefused, Said: "its login's mark is gone"}
	})
	if s = ShadowNow([]*ticket.RunRecord{cappedAt, held}, "host-a"); !s.Waits || s.Input != cappedAt || hadSession(held) {
		t.Errorf("a gate-again held: %+v", s)
	}
	if why := ShadowGateAgainRefused(held, []*ticket.RunRecord{cappedAt, held}); why != "" {
		t.Errorf("a gate-again of a held gate-again: %s", why)
	}
}

// An answer on a shadow's records is shown to its session as a round's
// comment is given: made printable with its line breaks kept, redacted of the
// run's secrets, and cut to the characters a round gives one comment; and
// the shadow's answers are its records' alone, oldest first, none of a record
// with none.
func TestAShadowsAnswerIsShownRedactedAndCut(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	long := "the line\nand the next with " + testLogin + string(rune(7)) + strings.Repeat("é", commentMax)
	recs := []*ticket.RunRecord{
		{RunID: "two", Continuation: &ticket.ShadowContinuation{As: ticket.ContinueReady, At: at.Add(time.Hour), By: "architect", Answer: long}},
		{RunID: "one", Continuation: &ticket.ShadowContinuation{As: ticket.ContinueReady, At: at, By: "architect", Answer: "the first answer"}},
		{RunID: "none", Continuation: &ticket.ShadowContinuation{As: ticket.ContinueGateAgain, At: at, By: "architect"}},
	}
	answers := ShadowAnswers(recs)
	if len(answers) != 2 || answers[0].Text != "the first answer" || answers[1].Author != "architect" {
		t.Fatalf("the answers: %+v", answers)
	}
	shown := shownAnswers(answers, func(s string) string { return redact(s, []held{{"the run's login", runner.Secret(testLogin)}}) })
	got := shown[1].Text
	if strings.Contains(got, testLogin) || strings.Contains(got, string(rune(7))) || !strings.Contains(got, "the line\nand the next") || len([]rune(got)) > commentMax {
		t.Errorf("the answer shown: %.120q (%d characters)", got, len([]rune(got)))
	}
}

// The summary of the pull request a shadow would have opened is its
// Builder's last comment on its ticket whole, as its bridge kept it in its
// run's folder, never as its record's filings keep it, cut: one of 10,000
// characters whole, one past the body's bound clipped there as a real run's
// is; a last comment that cannot be read, its file unread, its place among
// the filings out of their range or holding another filing than the one it
// was kept for, another tool's or a comment on another ticket, or refused at
// the filings' count, is said, and no earlier comment taken; none is said as
// before.
func TestAShadowsSummaryIsItsLastCommentWhole(t *testing.T) {
	t.Parallel()
	comment := func(on, text string) ticket.RunFiling {
		raw, err := json.Marshal(map[string]string{"id": on, "text": text})
		if err != nil {
			t.Fatal(err)
		}
		if runes := []rune(string(raw)); len(runes) > ticket.MaxFilingArgs {
			raw = []byte(string(runes[:ticket.MaxFilingArgs]) + "...")
		}
		return ticket.RunFiling{Tool: bridge.ToolTicketComment, Args: string(raw)}
	}
	// summary is the summary file of text, kept at place for the filing of.
	summary := func(place int, text string, of ticket.RunFiling) string {
		raw, err := json.Marshal(bridge.Summary{Filing: place, Digest: bridge.FilingDigest(of), Text: text})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	const earlier, unread, own = "the earlier one", "The Builder's last comment on the ticket during this run cannot be read: ", "ex-3f9a1c2"
	ten, past := strings.Repeat("a word ", 10000/7)+"and its end", strings.Repeat("ab", maxBuilderSummary)
	acked, last := ticket.RunFiling{Tool: bridge.ToolNoteAck, Args: `{"id":"ex-0000002"}`}, comment(own, "the last one")
	notKept := []string{unread + "the shadow's record does not keep the comment where its text was kept."}
	for _, row := range []struct {
		// last is the text of the last comment, at the filings' second place
		// where it is not "", and kept the summary file, none where it is "".
		name, last, kept string
		want, never      []string
	}{
		{"10,000 characters", ten, summary(1, ten, comment(own, ten)), []string{ten}, []string{earlier, unread}},
		{"past the body's bound", past, summary(1, past, comment(own, past)), []string{past[:maxBuilderSummary] + "\n[the summary is longer; the rest is in the shadow's run folder]"}, []string{past[:maxBuilderSummary+1]}},
		{"its file unread", "the last one", `{"filing":1,"text":"the last`, []string{unread + "the shadow run's summary file cannot be read: "}, []string{earlier}},
		{"its place past the filings", "the last one", summary(3, "the last one", last), notKept, []string{earlier, "the last one"}},
		{"its place negative", "the last one", summary(-1, "the last one", last), notKept, []string{earlier, "the last one"}},
		{"its place holding another tool", "the last one", summary(2, "the last one", acked), notKept, []string{earlier, "the last one"}},
		{"its place another ticket's comment, its own not kept", "", summary(1, "the last one", last), notKept, []string{earlier, "the last one"}},
		{"refused at the filings' count after an earlier one", "", `{"filing":3,"refused":true}`, []string{unread + "it was refused, as the shadow run had kept 50 filings, comments, and acknowledgements, as many as its record holds."}, []string{earlier}},
		{"none", "", "", []string{"The Builder posted no summary on the ticket during this run."}, []string{earlier, unread}},
	} {
		dir := t.TempDir()
		filings := []ticket.RunFiling{comment(own, earlier), comment("ex-0000001", "another ticket's"), acked}
		if row.last != "" {
			filings[1] = comment(own, row.last)
		}
		if row.kept != "" {
			if err := os.MkdirAll(bridge.FoldersIn(dir).Dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bridge.FoldersIn(dir).Dir, bridge.SummaryFile), []byte(row.kept), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		text, why := shadowSummary(dir, filings)
		body := Body(Summary{Ticket: "ex-3f9a1c2", Builder: "web", BuilderSummary: text, Shadow: true, SummaryUnread: why, RunDir: dir})
		for _, want := range row.want {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the body lacks %.80q:\n%.400s", row.name, want, body)
			}
		}
		for _, never := range row.never {
			if strings.Contains(body, never) {
				t.Errorf("%s: the body holds %.80q", row.name, never)
			}
		}
	}
}

// A shadow's copy runs on a context its time limit never ends, the deadline
// or the wall clock's stop at it, and a stop does, whether the time limit has
// passed or not: each row's stop comes once the time limit's end is certain,
// and the copy's context, read once its own end is, ends with the stop's
// cause.
func TestAShadowsCopyEndsAtAStopAndNeverAtItsTimeLimit(t *testing.T) {
	t.Parallel()
	tk := &ticket.Ticket{ID: "ex-3f9a1c2", To: "web"}
	limits := config.Limits{}.WithDefaults()
	for _, row := range []struct {
		name           string
		deadline, wall bool
	}{
		{"the deadline passed, then a stop", true, false},
		{"the wall clock's stop at the bound, then a stop", false, true},
		{"a stop alone", false, false},
	} {
		given, interrupt := context.WithCancelCause(t.Context())
		started := time.Now()
		if row.deadline {
			started = started.Add(-limits.RunTimeout.Std() - time.Minute)
		}
		ctx, copying, stop, cancel, err := shadowBound(given, started, tk, limits)
		if err != nil {
			t.Fatal(err)
		}
		if row.wall {
			stop(&TimeLimitError{Limit: limits.RunTimeout})
		}
		var limit *TimeLimitError
		if row.deadline || row.wall {
			<-ctx.Done()
			if !errors.As(context.Cause(ctx), &limit) || copying.Err() != nil {
				t.Errorf("%s: the shadow's context ended by %v, its copy's %v", row.name, context.Cause(ctx), context.Cause(copying))
			}
		}
		stopped := errors.New("a stop")
		interrupt(stopped)
		select {
		case <-copying.Done():
			if context.Cause(copying) != stopped {
				t.Errorf("%s: the copy's context ended by %v", row.name, context.Cause(copying))
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s: the copy's context lives on after a stop", row.name)
		}
		cancel()
	}
}
