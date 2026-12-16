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
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The run command's shadow form. --gate-again with --shadow is refused before
// any run; a run refused for another run on its repository, or for a sign-in
// of its account, exits 75 with its words, wrapped or not, and any other
// refusal is its own error. --shadow starting Driver.Shadow is shadowed's
// first look, in this package's integration rows
// (TestAShadowRunsBesideItsRealRun).
func TestTheRunCommandsShadowForm(t *testing.T) {
	t.Parallel()
	d := &Driver{}
	if start, err := d.form(true, "web"); start != nil || err == nil || !strings.Contains(err.Error(), "--gate-again and --shadow are two runs of their own") {
		t.Errorf("--gate-again with --shadow: %v", err)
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
// (ShadowTries): a stop or a restart, a run's process gone, a launch's own
// failure, the gate's own error, and the vendor's failure are tried again;
// the work's own API error, a Codex turn failed with no failure upstream, the
// account's refusal, and a cap of the work's are its result, as a try done
// or still going is.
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
	}{
		{"a stop or a restart, its session interrupted", failed(StageSession, ticket.CauseInterrupt, func(r *ticket.RunRecord) { r.SessionEnd = ticket.SessionInterrupt }), true},
		{"interrupted at its gate", failed(StageGate, ticket.CauseInterrupt, func(r *ticket.RunRecord) { r.SessionEnd, r.VerifiedCommit = ticket.SessionSuccess, verified }), true},
		{"its process gone", failed(StageRun, "", nil), true},
		{"its process gone after its commit was verified", failed(StageRun, "", func(r *ticket.RunRecord) { r.VerifiedCommit = verified }), true},
		{"its launch's own failure", failed(StageLaunch, "", nil), true},
		{"the gate's own error", failed(StageGate, "", func(r *ticket.RunRecord) {
			r.SessionEnd, r.VerifiedCommit, r.Gate = ticket.SessionSuccess, verified, []ticket.GateResult{{Check: "test", Passed: true}}
		}), true},
		{"the vendor's failure", failed(StageSession, "", func(r *ticket.RunRecord) { r.SessionEnd, r.Outcome = ticket.SessionServer, "error_during_execution" }), true},
		{"the work's own API error", failed(StageSession, "", func(r *ticket.RunRecord) {
			r.SessionEnd, r.Outcome, r.TerminalReason, r.APIErrorStatus = ticket.SessionServer, "success", "api_error", 400
		}), false},
		{"a Codex turn failed with no failure upstream", failed(StageSession, "", func(r *ticket.RunRecord) { r.SessionEnd, r.Outcome = ticket.SessionServer, "turn_failed" }), false},
		{"the account's refusal", failed(StageSession, "", func(r *ticket.RunRecord) {
			r.SessionEnd, r.Outcome, r.APIError = ticket.SessionServer, "success", "billing_error"
		}), false},
		{"a cap of the work's", failed(StageSession, "", func(r *ticket.RunRecord) { r.SessionEnd, r.Outcome = ticket.SessionCap, "error_max_turns" }), false},
		{"done", &ticket.RunRecord{Status: ticket.StatusDone}, false},
		{"still going", &ticket.RunRecord{Status: ticket.StatusInProgress}, false},
	} {
		n, ended := ShadowTries([]*ticket.RunRecord{row.rec})
		if ShadowAgain(row.rec) != row.again || n != 1 || (ended == "") != row.again {
			t.Errorf("%s: again %v, tries %d, ended %q; want again %v", row.name, ShadowAgain(row.rec), n, ended, row.again)
		}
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
