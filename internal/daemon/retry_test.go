package daemon

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// Each row of the retries' table, from fixture records, through the judgement
// alone: a stop's cause (failure.cause) tells the run's time limit, which
// waits, from an interrupt, which is tried again; the Builder's declaration
// (declared) is asked before every other session row; an interrupt at the
// secret scan waits, since a gate-again refuses a last run failed there; the
// run's time limit at collect, the gate, or the scan waits, and says it was
// the time limit, not the work; and a failure at collect with a verified
// commit and no cause is judged gate again.
func TestTheJudgementOfEachRowOfTheTable(t *testing.T) {
	verified := strings.Repeat("b", 40)
	failed := func(stage string, change func(r *ticket.RunRecord)) *ticket.RunRecord {
		r := &ticket.RunRecord{RunID: backstopRun, Ticket: "ex-3f9a1c2", BuilderPart: ticket.BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: ticket.AttemptFirst,
			Status: ticket.StatusFailed, Failure: &ticket.RunFailure{Stage: stage, Reason: "x"}}
		if change != nil {
			change(r)
		}
		return r
	}
	session := func(outcome, reason string, status int, apiError string) *ticket.RunRecord {
		return failed(run.StageSession, func(r *ticket.RunRecord) {
			r.Outcome, r.TerminalReason, r.APIErrorStatus, r.APIError = outcome, reason, status, apiError
		})
	}
	// stopAt is a failure the run's stop caused, at stage.
	stopAt := func(stage, cause string, commit bool) *ticket.RunRecord {
		return failed(stage, func(r *ticket.RunRecord) {
			r.Failure.Cause, r.Stopped = cause, stage == run.StageSession
			if commit {
				r.VerifiedCommit = verified
			}
		})
	}
	// declaredThen is the Builder's declared outcome, then the session's end.
	declaredThen := func(outcome, reason string, status int) *ticket.RunRecord {
		r := session(outcome, reason, status, "")
		declared(r)
		return r
	}
	for _, c := range []struct {
		row  string
		rec  *ticket.RunRecord
		want string
	}{
		{"launch: the proofs, the broker, the files", failed(run.StageLaunch, nil), verdictAgain},

		{"session with no result message", session("", "", 0, ""), verdictAgain},
		{"session the CLI crashed out of", session("error_during_execution", "", 0, ""), verdictAgain},
		{"session ended on 429", session("success", "api_error", 429, "rate_limit"), verdictAgain},
		{"session ended on 529", session("success", "api_error", 529, "overloaded"), verdictAgain},
		{"session ended on a 5xx", session("success", "api_error", 503, "server_error"), verdictAgain},
		{"session ended on an API error with no status", session("success", "api_error", 0, ""), verdictAgain},

		{"session with no login", session("success", "api_error", 0, "authentication_failed"), verdictWait},
		{"session refused for billing", session("success", "api_error", 0, "billing_error"), verdictWait},
		{"session of an account on hold", session("success", "api_error", 0, "account_on_hold"), verdictWait},
		{"session of an organisation not allowed", session("success", "api_error", 403, "oauth_org_not_allowed"), verdictWait},

		{"session at its turn cap", session("error_max_turns", "max_turns", 0, ""), verdictWait},
		{"session at its budget", session("error_max_budget_usd", "", 0, ""), verdictWait},
		{"session out of structured output retries", session("error_max_structured_output_retries", "", 0, ""), verdictWait},
		{"session that ended by itself: the declared outcome", declaredThen("success", "completed", 0), verdictWait},
		{"the declared outcome, then a session with no result", declaredThen("", "", 0), verdictWait},
		{"the declared outcome, then the vendor's 529", declaredThen("success", "api_error", 529), verdictWait},
		{"session that ended by itself on its result, with no declaration", session("success", "completed", 0, ""), verdictWait},
		{"session ended on a request the vendor refused as such", session("success", "api_error", 400, "invalid_request"), verdictWait},

		{"session stopped by the run's time limit", stopAt(run.StageSession, ticket.CauseTimeLimit, false), verdictWait},
		{"session interrupted by a stop", stopAt(run.StageSession, ticket.CauseInterrupt, false), verdictAgain},
		{"session interrupted after the vendor's 529", func() *ticket.RunRecord {
			r := stopAt(run.StageSession, ticket.CauseInterrupt, false)
			overloaded(r)
			return r
		}(), verdictAgain},
		{"session stopped at its own time limit, with no cause", failed(run.StageSession, func(r *ticket.RunRecord) { r.Stopped = true }), verdictWait},

		{"run with no verified commit", failed(run.StageRun, nil), verdictAgain},
		{"run with a verified commit", failed(run.StageRun, func(r *ticket.RunRecord) { r.VerifiedCommit = verified }), verdictGateAgain},

		{"collect", failed(run.StageCollect, nil), verdictWait},
		{"collect with a verified commit and no cause", failed(run.StageCollect, func(r *ticket.RunRecord) { r.VerifiedCommit = verified }), verdictGateAgain},
		{"secret-scan", failed(run.StageScan, func(r *ticket.RunRecord) { r.VerifiedCommit = verified }), verdictWait},
		// A gate list that names no failed check is the gate's own error,
		// judged gate again.
		{"gate", failed(run.StageGate, func(r *ticket.RunRecord) { r.VerifiedCommit = verified }), verdictGateAgain},
		{"collect interrupted", stopAt(run.StageCollect, ticket.CauseInterrupt, false), verdictAgain},
		{"collect interrupted, with a verified commit", stopAt(run.StageCollect, ticket.CauseInterrupt, true), verdictGateAgain},
		{"secret-scan interrupted", stopAt(run.StageScan, ticket.CauseInterrupt, true), verdictWait},
		{"secret-scan interrupted, with no verified commit", stopAt(run.StageScan, ticket.CauseInterrupt, false), verdictWait},
		{"gate interrupted", stopAt(run.StageGate, ticket.CauseInterrupt, true), verdictGateAgain},
		{"gate interrupted, with no verified commit", stopAt(run.StageGate, ticket.CauseInterrupt, false), verdictAgain},
		{"collect at the run's time limit", stopAt(run.StageCollect, ticket.CauseTimeLimit, false), verdictWait},
		{"collect at the run's time limit, with a verified commit", stopAt(run.StageCollect, ticket.CauseTimeLimit, true), verdictWait},
		{"gate at the run's time limit", stopAt(run.StageGate, ticket.CauseTimeLimit, true), verdictWait},
		{"secret-scan at the run's time limit", stopAt(run.StageScan, ticket.CauseTimeLimit, true), verdictWait},

		{"push", failed(run.StagePush, func(r *ticket.RunRecord) { r.VerifiedCommit = verified }), verdictGateAgain},
		{"pull-request", failed(run.StagePR, func(r *ticket.RunRecord) { r.VerifiedCommit = verified }), verdictGateAgain},

		{"a stage the table does not name", failed("somewhere", nil), verdictWait},
	} {
		got := judge(c.rec)
		if got.verdict != c.want || got.why == "" {
			t.Errorf("%s: judged %q (%s), want %q", c.row, got.verdict, got.why, c.want)
		}
		// A wait the run's time limit caused says so, and never that the
		// failure was the work's.
		if c.rec.Failure.Cause == ticket.CauseTimeLimit && got.verdict == verdictWait && (!strings.Contains(got.why, "time limit") || strings.Contains(got.why, "work's")) {
			t.Errorf("%s: judged %q for %q", c.row, got.verdict, got.why)
		}
		// The row "again, after the vendor hold" is a session's again with no
		// stop's cause; an interrupt is again with no hold.
		if vendor := c.want == verdictAgain && c.rec.Failure.Stage == run.StageSession && c.rec.Failure.Cause == ""; got.vendor != vendor {
			t.Errorf("%s: judged the vendor's trouble %v, want %v", c.row, got.vendor, vendor)
		}
	}
	// The row of a collect with a verified commit: its move to verifying not
	// written, with no stop, is said for what it is, and not as the work's.
	got := judge(failed(run.StageCollect, func(r *ticket.RunRecord) { r.VerifiedCommit = verified }))
	if !strings.Contains(got.why, "collect after its commit was verified") || strings.Contains(got.why, "work's") {
		t.Errorf("a failure at collect with a verified commit and no cause: judged %q for %q", got.verdict, got.why)
	}
	// The row the poll's close adds waits, and says why, not that the
	// failure is the work's.
	got = judge(failed(run.StageReview, func(r *ticket.RunRecord) { r.VerifiedCommit = verified }))
	if got.verdict != verdictWait || !strings.Contains(got.why, "closed without merging") {
		t.Errorf("a pull request closed without merging: judged %q for %q", got.verdict, got.why)
	}
}

// The judgement asks what ended the session, on a record whose session ran,
// before any stage row. The work's own end and a session the launcher
// could not trust wait whatever stage the salvage after them failed at; the
// vendor's errors and an interrupt fall to the stage rows, as does a success
// the run's stop failed at the gate after its push. A wait so decided with a
// commit a gate-again takes up says the way on, on the ticket, and counts no
// retry.
func TestTheJudgementAsksWhatEndedTheSessionFirst(t *testing.T) {
	verified := strings.Repeat("b", 40)
	ended := func(end, stage, cause string, change func(r *ticket.RunRecord)) *ticket.RunRecord {
		r := &ticket.RunRecord{RunID: backstopRun, Ticket: "ex-3f9a1c2", BuilderPart: ticket.BuilderPart{Builder: "b", VerifiedCommit: verified}, RunEntry: claude, Attempt: ticket.AttemptFirst, Status: ticket.StatusFailed,
			SessionEnd: end, Failure: &ticket.RunFailure{Stage: stage, Reason: "x", Cause: cause}}
		if change != nil {
			change(r)
		}
		return r
	}
	for _, c := range []struct {
		row  string
		rec  *ticket.RunRecord
		want string
	}{
		{"a budget end whose salvage push failed", ended(ticket.SessionCap, run.StagePush, "", func(r *ticket.RunRecord) { r.Outcome = "error_max_budget_usd" }), verdictWait},
		{"a declared end killed mid-salvage", ended(ticket.SessionDeclared, run.StageRun, "", func(r *ticket.RunRecord) { r.Declared = "cannot-complete" }), verdictWait},
		{"the run's time limit, its salvage's credential refused", ended(ticket.SessionTimeLimit, run.StagePush, ticket.CauseTimeLimit, nil), verdictWait},
		{"the session's own time limit, its salvage's credential refused", ended(ticket.SessionOwnTimeLimit, run.StagePush, "", nil), verdictWait},
		{"a stop for breaking the run's rules, its pull request's text holding a secret", ended(ticket.SessionStopped, run.StageScan, "", nil), verdictWait},
		{"untrusted, its branch pushed", ended(ticket.SessionUntrusted, run.StageSession, "", func(r *ticket.RunRecord) { r.Pushed, r.Outcome = true, "success" }), verdictWait},
		{"a vendor end's push failure", ended(ticket.SessionServer, run.StagePush, "", nil), verdictGateAgain},
		{"a vendor end, its branch pushed", ended(ticket.SessionServer, run.StageSession, "", func(r *ticket.RunRecord) { r.Pushed = true }), verdictAgain},
		{"an interrupt's push failure", ended(ticket.SessionInterrupt, run.StagePush, ticket.CauseInterrupt, nil), verdictGateAgain},
		{"a success interrupted before its gate, pushed", ended(ticket.SessionSuccess, run.StageGate, ticket.CauseInterrupt, func(r *ticket.RunRecord) { r.Pushed = true }), verdictGateAgain},
		{"a success past the run's time limit before its gate, pushed", ended(ticket.SessionSuccess, run.StageGate, ticket.CauseTimeLimit, func(r *ticket.RunRecord) { r.Pushed = true }), verdictWait},
		// A success with nothing committed: the run writes it with no cause, a
		// stop during its collect cutting nothing short, and it waits; written
		// with the stop's cause, as the run wrote it before, it was tried again.
		{"a success with nothing committed, a stop come during its collect", ended(ticket.SessionSuccess, run.StageCollect, "", func(r *ticket.RunRecord) { r.VerifiedCommit = "" }), verdictWait},
		{"the same with the stop's cause", ended(ticket.SessionSuccess, run.StageCollect, ticket.CauseInterrupt, func(r *ticket.RunRecord) { r.VerifiedCommit = "" }), verdictAgain},
		// The run takes the stop's cause before it asks the host, so a vendor's
		// failure at session whose comment on the pull request crossed the
		// deadline has none, and is tried again after the hold; written with the
		// time limit's cause, as the run sampled it after the ask, it waited.
		{"a vendor's failure whose ask crossed the deadline", ended(ticket.SessionServer, run.StageSession, "", func(r *ticket.RunRecord) { r.Pushed, r.Outcome = true, "error_during_execution" }), verdictAgain},
		{"the same with the time limit's cause", ended(ticket.SessionServer, run.StageSession, ticket.CauseTimeLimit, func(r *ticket.RunRecord) { r.Pushed, r.Outcome = true, "error_during_execution" }), verdictWait},
	} {
		got := judge(c.rec)
		if got.verdict != c.want || got.why == "" || got.ended != slices.Contains([]string{ticket.SessionCap, ticket.SessionDeclared, ticket.SessionTimeLimit, ticket.SessionOwnTimeLimit, ticket.SessionStopped, ticket.SessionUntrusted}, c.rec.SessionEnd) {
			t.Errorf("%s: judged %q (%s), ended %v; want %q", c.row, got.verdict, got.why, got.ended, c.want)
		}
	}
	// The two rows of a vendor's failure whose ask crossed the deadline, with
	// the vendor's trouble beside the verdict: with no cause it is the
	// vendor's, which the hold reads; with the time limit's it is not.
	for cause, vendor := range map[string]bool{"": true, ticket.CauseTimeLimit: false} {
		rec := ended(ticket.SessionServer, run.StageSession, cause, func(r *ticket.RunRecord) { r.Pushed, r.Outcome = true, "error_during_execution" })
		if got := judge(rec); got.vendor != vendor {
			t.Errorf("a vendor's failure whose ask crossed the deadline, cause %q: judged the vendor's trouble %v, want %v", cause, got.vendor, vendor)
		}
	}

	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "on its budget, its push refused"})
	if err != nil {
		t.Fatal(err)
	}
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e53"
	failAt(t, p, svc, tk, runID, run.StagePush, true, func(r *ticket.RunRecord) { r.SessionEnd, r.Outcome = ticket.SessionCap, "error_max_budget_usd" })
	rec, err := run.Kept(p, runID)
	if err != nil {
		t.Fatal(err)
	}
	s.retry(tk.ID, tk.To, runID, rec)
	got, err := svc.Store.ReadTicket(tk.ID)
	if err != nil || got.Status != ticket.StatusFailed || got.Retries != 0 || len(s.owedTickets()) != 0 {
		t.Fatalf("the ticket after the wait: %+v, %v\n%s", got, err, logged.String())
	}
	if last := got.Comments[len(got.Comments)-1]; last.Author != config.ActorSaasy || last.Run != runID ||
		last.Text != "no retry after run "+runID+" failed at push: the session reached a cap of the work's (error_max_budget_usd), whatever its failure at push after it. Its commit cccccccccc is verified and waits for a person's word: `saasy run "+tk.ID+" --gate-again` pushes the verified commit and judges it, opening its pull request with no new session; `saasy ticket update "+tk.ID+" --status ready` starts a new branch and leaves the commits in the spared clone" {
		t.Errorf("the wait's comment: %+v", last)
	}
}

// A refusal under the salvage waits: collect's refusal of a commit
// (refused_commit) waits whatever the failure's cause says, since a refusal
// made under the salvage carries the stop's cause and the stop did not cause
// it; the interrupt's rows of collect apply to a failure with none.
func TestARefusalUnderTheSalvageWaits(t *testing.T) {
	refused := strings.Repeat("d", 40)
	for _, cause := range []string{ticket.CauseInterrupt, ticket.CauseTimeLimit, ""} {
		rec := &ticket.RunRecord{RunID: backstopRun, Status: ticket.StatusFailed, RefusedCommit: refused, Failure: &ticket.RunFailure{Stage: run.StageCollect, Reason: "x", Cause: cause}}
		if got := judge(rec); got.verdict != verdictWait || !strings.Contains(got.why, "collect refused the branch's commit dddddddddd") {
			t.Errorf("a refusal with the cause %q: judged %q for %q", cause, got.verdict, got.why)
		}
	}
	interrupted := &ticket.RunRecord{RunID: backstopRun, Status: ticket.StatusFailed, Failure: &ticket.RunFailure{Stage: run.StageCollect, Reason: "x", Cause: ticket.CauseInterrupt}}
	if got := judge(interrupted); got.verdict != verdictAgain {
		t.Errorf("an interrupt at collect with no refusal: judged %q for %q", got.verdict, got.why)
	}
}

// checkFailed is a gate list naming a check that did not pass and that the
// work can mend, the work's own gate failure (run.GateMend).
func checkFailed(r *ticket.RunRecord) {
	r.Gate = []ticket.GateResult{{Check: "test", Mend: ticket.MendWork}, {Check: "lint", Passed: true}}
}

// The two gate rows of the retries' table: a failed check in the record's
// gate list is the work's own failure, judged again from the branch with a
// verified commit and pushed, whatever its reason says, and waiting where the
// record does not say pushed; a list that names none, empty or every check
// passed, is the gate's own error, judged gate again. The run's time limit at
// the gate still waits, an interrupt there is judged as before, and what
// ended the session is asked first.
func TestTheGatesTwoRowsAreToldByAFailedCheck(t *testing.T) {
	gate := func(change ...func(r *ticket.RunRecord)) *ticket.RunRecord {
		r := &ticket.RunRecord{RunID: backstopRun, Status: ticket.StatusFailed, VerifiedCommit: strings.Repeat("b", 40), Gate: []ticket.GateResult{},
			Failure: &ticket.RunFailure{Stage: run.StageGate, Reason: "the gate failed test"}}
		for _, change := range change {
			change(r)
		}
		return r
	}
	pushed := func(r *ticket.RunRecord) { r.Pushed = true }
	passed := func(r *ticket.RunRecord) { r.Gate = []ticket.GateResult{{Check: "diff-size", Passed: true}} }
	causedBy := func(cause string) func(r *ticket.RunRecord) {
		return func(r *ticket.RunRecord) { r.Failure.Cause = cause }
	}
	for _, c := range []struct {
		row  string
		rec  *ticket.RunRecord
		want string
	}{
		{"a failed check, pushed", gate(checkFailed, pushed), verdictFromBranch},
		{"a failed check, pushed, its reason saying the gate could not begin", gate(checkFailed, pushed, func(r *ticket.RunRecord) { r.Failure.Reason = "the gate could not begin: no checkout" }), verdictFromBranch},
		{"a failed check after a session that succeeded", gate(checkFailed, pushed, func(r *ticket.RunRecord) { r.SessionEnd = ticket.SessionSuccess }), verdictFromBranch},
		{"a failed check, not pushed", gate(checkFailed), verdictWait},
		{"a failed check at the run's time limit", gate(checkFailed, pushed, causedBy(ticket.CauseTimeLimit)), verdictWait},
		{"a failed check, interrupted", gate(checkFailed, pushed, causedBy(ticket.CauseInterrupt)), verdictGateAgain},
		{"no CI lane in time", gate(pushed, causedBy(ticket.CauseCIWait)), verdictGateAgain},
		{"no CI lane in time, a check of the change alone failed", gate(checkFailed, pushed, causedBy(ticket.CauseCIWait)), verdictGateAgain},
		{"a failed check after the work's own end", gate(checkFailed, pushed, func(r *ticket.RunRecord) { r.SessionEnd, r.Outcome = ticket.SessionCap, "error_max_turns" }), verdictWait},
		{"the gate's own error, its list empty", gate(pushed), verdictGateAgain},
		{"the gate's own error, every check that ran passed", gate(pushed, passed), verdictGateAgain},
		{"the gate's own error, not pushed", gate(), verdictGateAgain},
		{"a gate that passed and then met the run's time limit", gate(pushed, passed, causedBy(ticket.CauseTimeLimit)), verdictWait},
	} {
		if got := judge(c.rec); got.verdict != c.want || got.why == "" || got.vendor {
			t.Errorf("%s: judged %q (%s)", c.row, got.verdict, got.why)
		}
	}
}

// The gate rows of the retries' table, by their checks' mends: a gate
// failure with a verified commit and no cause is judged by who can mend its
// failed checks (run.GateMend), never by their names: any the Chief's, or one
// that names no mend, waits whatever the others are, naming the Chief's; else
// any the machine's is gated again; else every one the work's goes again from
// the branch where the record says pushed; none failed is the gate's own
// error, gated again. A cause is asked before any mark.
func TestAGateFailureIsJudgedByWhoCanMendItsChecks(t *testing.T) {
	gate := func(checks ...ticket.GateResult) *ticket.RunRecord {
		return &ticket.RunRecord{RunID: backstopRun, Status: ticket.StatusFailed, VerifiedCommit: strings.Repeat("b", 40), Pushed: true,
			Gate:    append([]ticket.GateResult{{Check: "gate-file", Passed: true}}, checks...),
			Failure: &ticket.RunFailure{Stage: run.StageGate, Reason: "the gate failed"}}
	}
	failed := func(check, mend string) ticket.GateResult { return ticket.GateResult{Check: check, Mend: mend} }
	lint := failed("lint", ticket.MendWork)
	for _, c := range []struct {
		row    string
		rec    *ticket.RunRecord
		want   string
		chiefs []string
	}{
		{"a diff over its limit", gate(failed("diff-size", ticket.MendChief)), verdictWait, []string{"diff-size"}},
		{"a protected test with no allowance", gate(failed("protected-tests", ticket.MendChief)), verdictWait, []string{"protected-tests"}},
		{"a contract with no check", gate(failed("contract", ticket.MendChief)), verdictWait, []string{"contract"}},
		{"a timeout", gate(failed("test", ticket.MendChief)), verdictWait, []string{"test"}},
		{"a boundary not proven", gate(failed("boundary-test", ticket.MendMachine)), verdictGateAgain, nil},
		{"a read that failed", gate(failed("diff-size", ticket.MendMachine)), verdictGateAgain, nil},
		{"a lint failure", gate(lint), verdictFromBranch, nil},
		{"a lint failure, not pushed", func() *ticket.RunRecord { r := gate(lint); r.Pushed = false; return r }(), verdictWait, nil},
		{"a lint failure beside a diff over its limit", gate(lint, failed("diff-size", ticket.MendChief)), verdictWait, []string{"diff-size"}},
		{"a lint failure beside a boundary not proven", gate(lint, failed("boundary-test", ticket.MendMachine)), verdictGateAgain, nil},
		{"a timeout beside a boundary not proven", gate(failed("boundary-test", ticket.MendMachine), failed("lint", ticket.MendChief)), verdictWait, []string{"lint"}},
		{"a failed check with no mend", gate(failed("test", "")), verdictWait, []string{"test"}},
		{"a failed check with no mend beside a lint failure", gate(lint, failed("test", "")), verdictWait, []string{"test"}},
		{"the gate's own error", gate(), verdictGateAgain, nil},
		{"a diff over its limit, interrupted", func() *ticket.RunRecord {
			r := gate(failed("diff-size", ticket.MendChief))
			r.Failure.Cause = ticket.CauseInterrupt
			return r
		}(), verdictGateAgain, nil},
		{"a boundary not proven, at the run's time limit", func() *ticket.RunRecord {
			r := gate(failed("boundary-test", ticket.MendMachine))
			r.Failure.Cause = ticket.CauseTimeLimit
			return r
		}(), verdictWait, nil},
	} {
		got := judge(c.rec)
		if got.verdict != c.want || got.why == "" || got.vendor || got.ended || strings.Join(got.chiefs, ",") != strings.Join(c.chiefs, ",") {
			t.Errorf("%s: judged %q (%s), the Chief's %v; want %q, %v", c.row, got.verdict, got.why, got.chiefs, c.want, c.chiefs)
		}
	}
}

// A wait for failed checks only the Chief can mend says once on the ticket
// which they are and both ways on, the gate-again once the limit, the
// allowance, or the charter is mended (no mended base, which a gate-again
// does not read), and the ready that sends the work back for a round;
// nothing moves, no retry is counted, and no gate-again is owed. A failure
// the machine's is gated again on retries, and at two the ticket waits.
func TestTheChiefsChecksWaitAndTheMachinesAreGatedAgain(t *testing.T) {
	for i, c := range []struct{ check, row string }{
		{"diff-size", "a diff over its limit"},
		{"protected-tests", "a protected test with no allowance"},
		{"contract", "a contract with no check"},
		{"test", "a timeout"},
	} {
		t.Run(c.row, func(t *testing.T) {
			p, svc := recordsWithoutGit(t)
			s, _, logged := daemonOver(t, p, svc)
			tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: c.row})
			if err != nil {
				t.Fatal(err)
			}
			runID := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7ec%d", i)
			failAt(t, p, svc, tk, runID, run.StageGate, true, func(r *ticket.RunRecord) {
				r.Pushed, r.Gate = true, []ticket.GateResult{{Check: "lint", Mend: ticket.MendWork}, {Check: c.check, Mend: ticket.MendChief}}
			})
			rec, err := run.Kept(p, runID)
			if err != nil {
				t.Fatal(err)
			}
			s.retry(tk.ID, tk.To, runID, rec)
			got, err := svc.Store.ReadTicket(tk.ID)
			if err != nil || got.Status != ticket.StatusFailed || got.Retries != 0 || len(s.owedTickets()) != 0 {
				t.Fatalf("the ticket after the wait: %+v, %v\n%s", got, err, logged.String())
			}
			said := 0
			for _, cm := range got.Comments {
				if strings.HasPrefix(cm.Text, "no retry after run") {
					said++
				}
			}
			want := "no retry after run " + runID + " failed at gate: the gate failed the branch's commit cccccccccc on a check only the Chief can mend (the failed checks that are the Chief's to mend: `" + c.check + "`). " +
				"Its commit cccccccccc is verified and waits for a person's word: once the limit, the allowance, or the charter is mended, `saasy run " + tk.ID + " --gate-again` judges the commit at origin, with no new session, and opens its pull request where it passes; " +
				"or `saasy ticket update " + tk.ID + " --status ready` sends the work back for a round on the branch with the gate's report"
			if last := got.Comments[len(got.Comments)-1]; said != 1 || last.Author != config.ActorSaasy || last.Run != runID || last.Text != want {
				t.Errorf("the wait's comment, said %d times: %q\nwant %q", said, last.Text, want)
			}
		})
	}

	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "a boundary not proven"})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"retry 1 of 2 after run %s failed at gate: it did not go through (a gate-again is owed)", "retry 2 of 2 after run %s failed at gate: it did not go through (a gate-again is owed)", ticket.NoRetryComment} {
		runID := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7ed%d", i)
		failAt(t, p, svc, tk, runID, run.StageGate, true, func(r *ticket.RunRecord) {
			r.Pushed, r.Gate = true, []ticket.GateResult{{Check: "lint", Mend: ticket.MendWork}, {Check: "boundary-test", Mend: ticket.MendMachine}}
		})
		rec, err := run.Kept(p, runID)
		if err != nil {
			t.Fatal(err)
		}
		s.retry(tk.ID, tk.To, runID, rec)
		got, err := svc.Store.ReadTicket(tk.ID)
		// The third is owed none: the debt of the second went with its gate-again's
		// claim.
		if err != nil || got.Status != ticket.StatusFailed || got.Retries != min(i+1, 2) || slices.Contains(s.owedTickets(), tk.ID) != (i < 2) {
			t.Fatalf("after the machine's failure %d: %+v, %v, owed %v\n%s", i+1, got, err, s.owedTickets(), logged.String())
		}
		if last := got.Comments[len(got.Comments)-1].Text; last != strings.ReplaceAll(want, "%s", runID) {
			t.Errorf("after the machine's failure %d, the comment: %q", i+1, last)
		}
	}
}

// The Chief's wait names a failed check whose record does not say who can
// mend it as such, never as the Chief's, and leads its way on with the
// limit, the allowance, or the charter only where a check is marked the
// Chief's.
func TestTheChiefsWaitNamesAnUnmarkedCheckApart(t *testing.T) {
	for i, c := range []struct {
		row   string
		gate  []ticket.GateResult
		named string
		lead  bool
	}{
		{"a check with no mend", []ticket.GateResult{{Check: "test"}},
			"on a check whose record does not say who can mend it (the failed checks whose record does not say who can mend them: `test`)", false},
		{"a check with no mend beside the Chief's", []ticket.GateResult{{Check: "test"}, {Check: "diff-size", Mend: ticket.MendChief}},
			"on a check only the Chief can mend (the failed checks that are the Chief's to mend: `diff-size`; the failed checks whose record does not say who can mend them: `test`)", true},
	} {
		p, svc := recordsWithoutGit(t)
		s, _, logged := daemonOver(t, p, svc)
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: c.row})
		if err != nil {
			t.Fatal(err)
		}
		runID := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7ea%d", i)
		failAt(t, p, svc, tk, runID, run.StageGate, true, func(r *ticket.RunRecord) { r.Pushed, r.Gate = true, c.gate })
		rec, err := run.Kept(p, runID)
		if err != nil {
			t.Fatal(err)
		}
		s.retry(tk.ID, tk.To, runID, rec)
		got, err := svc.Store.ReadTicket(tk.ID)
		if err != nil || got.Status != ticket.StatusFailed {
			t.Fatalf("%s: %+v, %v\n%s", c.row, got, err, logged.String())
		}
		last := got.Comments[len(got.Comments)-1].Text
		ways := "`saasy run " + tk.ID + " --gate-again` judges the commit at origin"
		if c.lead {
			ways = "once the limit, the allowance, or the charter is mended, " + ways
		}
		if !strings.Contains(last, "the gate failed the branch's commit cccccccccc "+c.named+". Its commit cccccccccc is verified and waits for a person's word: "+ways) ||
			strings.Contains(last, "the base is mended") || (!c.lead && strings.Contains(last, "Chief")) {
			t.Errorf("%s: the wait's comment %q", c.row, last)
		}
	}
}

// A run record whose failed gate check's mend is mayor, the old value an older
// saasy wrote in the records and in this machine's copy, is read as chief by
// the daemon's judgement and its retry: the ticket waits for the Chief, its
// comment naming the check the Chief's to mend, and neither file is changed by
// the read. The ticket package's test of this name holds the other readers.
func TestAnOldValueIsReadAsTheNew(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "an old record"})
	if err != nil {
		t.Fatal(err)
	}
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7eb0"
	failAt(t, p, svc, tk, runID, run.StageGate, true, func(r *ticket.RunRecord) {
		r.Pushed, r.Gate = true, []ticket.GateResult{{Check: "lint", Mend: ticket.MendWork}, {Check: "diff-size", Mend: ticket.MendChief}}
	})
	olds := map[string][]byte{}
	for _, path := range []string{svc.Store.RunPath(runID), filepath.Join(p.Run(runID), "record.json")} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		old := bytes.Replace(raw, []byte(`"mend": "chief"`), []byte(`"mend": "mayor"`), 1)
		if bytes.Equal(old, raw) {
			t.Fatalf("%s names no mend chief:\n%s", path, raw)
		}
		if err := os.WriteFile(path, old, 0o600); err != nil {
			t.Fatal(err)
		}
		olds[path] = old
	}
	rec, err := run.Kept(p, runID)
	if err != nil {
		t.Fatal(err)
	}
	if j := judge(rec); j.verdict != verdictWait || !slices.Equal(j.chiefs, []string{"diff-size"}) || !strings.Contains(j.why, "only the Chief can mend") {
		t.Errorf("the judgement: %+v", j)
	}
	s.retry(tk.ID, tk.To, runID, rec)
	got, err := svc.Store.ReadTicket(tk.ID)
	if err != nil || got.Status != ticket.StatusFailed || got.Retries != 0 {
		t.Fatalf("the ticket after the wait: %+v, %v\n%s", got, err, logged.String())
	}
	if last := got.Comments[len(got.Comments)-1].Text; !strings.Contains(last, "on a check only the Chief can mend (the failed checks that are the Chief's to mend: `diff-size`). Its commit cccccccccc is verified and waits for a person's word: once the limit, the allowance, or the charter is mended") {
		t.Errorf("the wait's comment: %q", last)
	}
	for path, old := range olds {
		if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, old) {
			t.Errorf("the read changed %s:\n%s", path, now)
		}
	}
}

// The comments a wait and a gate-again owed elsewhere write as saasy carry
// the judged run, which the ticket's latest run is read from, so each is
// written only where the ticket still stands failed with the judged run its
// latest: after a newer run's claim it is not written, and the log says so;
// the usual path writes it.
func TestAJudgedRunsCommentIsNotWrittenAfterANewerRun(t *testing.T) {
	for i, c := range []struct {
		row    string
		stage  string
		change func(r *ticket.RunRecord)
	}{
		{"the way on of the Chief's wait", run.StageGate, func(r *ticket.RunRecord) {
			r.Pushed, r.Gate = true, []ticket.GateResult{{Check: "diff-size", Mend: ticket.MendChief}}
		}},
		{"a gate-again owed on another machine", run.StageRun, func(r *ticket.RunRecord) { r.Machine = "host-b" }},
	} {
		for _, newer := range []bool{false, true} {
			p, svc := recordsWithoutGit(t)
			s, _, logged := daemonOver(t, p, svc)
			tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: c.row})
			if err != nil {
				t.Fatal(err)
			}
			judged := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7eb%d", i)
			failAt(t, p, svc, tk, judged, c.stage, true, c.change)
			rec, err := run.Kept(p, judged)
			if err != nil {
				t.Fatal(err)
			}
			if newer {
				// A newer run claims the ticket, and fails, before the judged
				// run's comment is written.
				failAt(t, p, svc, tk, fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7ec%d", i), run.StageLaunch, false)
			}
			s.retry(tk.ID, tk.To, judged, rec)
			got, err := svc.Store.ReadTicket(tk.ID)
			if err != nil {
				t.Fatal(err)
			}
			said := slices.ContainsFunc(got.Comments, func(cm ticket.Comment) bool { return strings.HasPrefix(cm.Text, "no retry after run "+judged) })
			refused := strings.Contains(logged.String(), "the comment on the judged run is not written")
			if said == newer || refused != newer || got.Retries != 0 || (newer && got.LatestRun() == judged) {
				t.Errorf("%s, a newer run %v: said %v, refused in the log %v; the ticket %+v\n%s", c.row, newer, said, refused, got, logged.String())
			}
		}
	}
}

// A judged run's comment, or its retry, refused by its ticket is logged
// with the refusal's own reason, each of judgedLatest's five: the ticket
// moved, a newer run, or the records' copy of the run unreadable, of another
// ticket, or not failed; never as a move or a newer run where it was neither.
func TestAJudgedRunsUnwrittenCommentSaysWhyItWasRefused(t *testing.T) {
	const judged, newer = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7ed0", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7ed1"
	for _, path := range []struct {
		name, stage string
		verified    bool
		change      func(r *ticket.RunRecord)
		logged      string
	}{
		{"the Chief's wait", run.StageGate, true, func(r *ticket.RunRecord) {
			r.Pushed, r.Gate = true, []ticket.GateResult{{Check: "diff-size", Mend: ticket.MendChief}}
		}, "the comment on the judged run is not written, the ticket refusing it: "},
		{"a retry", run.StageLaunch, false, func(*ticket.RunRecord) {}, "run failed, and it is not tried again, the ticket refusing it: "},
	} {
		judgedRefusals(t, judged, newer, path.stage, path.verified, path.change, path.name, path.logged)
	}
}

// judgedRefusals is TestAJudgedRunsUnwrittenCommentSaysWhyItWasRefused
// for one path to the judged run's guard: a run judged failed at stage, its
// ticket changed under each refusal, and the log held to say logged and the
// refusal's reason.
func judgedRefusals(t *testing.T, judged, newer, stage string, verified bool, failed func(r *ticket.RunRecord), path, logged string) {
	t.Helper()
	for _, c := range []struct {
		row    string
		change func(t *testing.T, p config.Paths, svc *ticket.Service, tk *ticket.Ticket)
		why    string
	}{
		{"the ticket moved", func(t *testing.T, _ config.Paths, svc *ticket.Service, tk *ticket.Ticket) {
			if _, err := svc.Update(t.Context(), tk.ID, "moved", func(x *ticket.Ticket) error { x.Status = ticket.StatusReady; return nil }); err != nil {
				t.Fatal(err)
			}
		}, "it is ready, not failed: it was moved since run " + judged + " failed"},
		{"a newer run", func(t *testing.T, p config.Paths, svc *ticket.Service, tk *ticket.Ticket) {
			failAt(t, p, svc, tk, newer, run.StageLaunch, false)
		}, "its latest run is \"" + newer + "\", not run " + judged + " that was judged: a run took it up since"},
		{"the records' copy not failed", func(t *testing.T, _ config.Paths, svc *ticket.Service, _ *ticket.Ticket) {
			held, err := svc.Store.ReadRun(judged)
			if err != nil {
				t.Fatal(err)
			}
			held.Status, held.Failure = ticket.StatusVerifying, nil
			if err := svc.WriteRun(t.Context(), held); err != nil {
				t.Fatal(err)
			}
		}, "the records' copy of run " + judged + ", which was judged, stands at verifying, not failed"},
		{"the records' copy unreadable", func(t *testing.T, _ config.Paths, svc *ticket.Service, _ *ticket.Ticket) {
			if err := os.Remove(svc.Store.RunPath(judged)); err != nil {
				t.Fatal(err)
			}
		}, "the records' copy of run " + judged + ", which was judged, could not be read"},
		{"the records' copy another ticket's", func(t *testing.T, _ config.Paths, svc *ticket.Service, _ *ticket.Ticket) {
			held, err := svc.Store.ReadRun(judged)
			if err != nil {
				t.Fatal(err)
			}
			held.Ticket = "ex-0000001"
			if err := svc.WriteRun(t.Context(), held); err != nil {
				t.Fatal(err)
			}
		}, "the records' copy of run " + judged + ", which was judged, is a run of ticket ex-0000001"},
	} {
		p, svc := recordsWithoutGit(t)
		s, _, out := daemonOver(t, p, svc)
		s.cap = 2
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: c.row})
		if err != nil {
			t.Fatal(err)
		}
		failAt(t, p, svc, tk, judged, stage, verified, failed)
		rec, err := run.Kept(p, judged)
		if err != nil {
			t.Fatal(err)
		}
		c.change(t, p, svc, tk)
		s.retry(tk.ID, tk.To, judged, rec)
		log := out.String()
		if !strings.Contains(log, logged+strings.ReplaceAll(c.why, `"`, `\"`)) || strings.Contains(log, "moved or taken up") {
			t.Errorf("%s, %s: the log\n%s", path, c.row, log)
		}
	}
}

// The comment of a run judged again from the branch has its reason redacted
// with the daemon's secrets, so a reason holding one prints the redaction's
// mark and never the secret; and a token by its form broken over lines, held
// by no one the daemon knows of, is taken out before the reason is made one
// line, which would leave it broken by a space, where the search by form does
// not find it. The run's own texts made one line are run's
// TestATokenBrokenOverLinesIsTakenOutOfTextMadeOneLine.
func TestAgainFromTheBranchRedactsItsReason(t *testing.T) {
	const github = "ghp_aGitHubTokenValue0123456789abcdefghij"
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	s.o.Secrets = run.Secrets{GitHub: github}
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "its gate said a secret"})
	if err != nil {
		t.Fatal(err)
	}
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7ee0"
	failAt(t, p, svc, tk, runID, run.StageGate, true, checkFailed, func(r *ticket.RunRecord) {
		r.Pushed, r.Failure.Reason = true, "the gate failed test: it printed "+github
	})
	rec, err := run.Kept(p, runID)
	if err != nil {
		t.Fatal(err)
	}
	s.retry(tk.ID, tk.To, runID, rec)
	got, err := svc.Store.ReadTicket(tk.ID)
	if err != nil || got.Status != ticket.StatusReady {
		t.Fatalf("%+v, %v\n%s", got, err, logged.String())
	}
	if last := got.Comments[len(got.Comments)-1].Text; last != "again from the branch after run "+runID+" failed at gate: the gate failed test: it printed [the GitHub token ("+run.EnvGitHubToken+") removed]" {
		t.Errorf("the comment: %q", last)
	}

	// Made of parts, so that no line of this file holds a token.
	token := "sk-ant-" + "oat01-" + "Zq9_Xw-" + strings.Repeat("a1B2", 12)
	broken, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "its gate said a token over two lines"})
	if err != nil {
		t.Fatal(err)
	}
	const brokenRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7ee1"
	failAt(t, p, svc, broken, brokenRun, run.StageGate, true, checkFailed, func(r *ticket.RunRecord) {
		r.Pushed, r.Failure.Reason = true, "the gate failed test: it printed "+token[:20]+"\n"+token[20:]
	})
	if rec, err = run.Kept(p, brokenRun); err != nil {
		t.Fatal(err)
	}
	s.retry(broken.ID, broken.To, brokenRun, rec)
	if got, err = svc.Store.ReadTicket(broken.ID); err != nil || got.Status != ticket.StatusReady {
		t.Fatalf("%+v, %v\n%s", got, err, logged.String())
	}
	if last := got.Comments[len(got.Comments)-1].Text; !strings.HasPrefix(last, "again from the branch after run "+brokenRun+" failed at gate: ") || !strings.Contains(last, "removed") || strings.Contains(last, token[13:20]) || strings.Contains(last, token[20:32]) {
		t.Errorf("the comment of a reason holding a token over two lines: %q", last)
	}
}

// A record that names a refused commit waits whatever its stage, asked
// after what ended the session and before the stage rows, its reason naming
// the commit, so that a refusal of an unsuccessful session's salvage,
// recorded at session, is not sent again under a vendor's or an interrupt's
// end; the vendor's end keeps its mark of the vendor's trouble for the hold.
// The same records with none are judged as before, and so is a work's own
// end with one.
func TestARefusedCommitWaitsWhateverItsStage(t *testing.T) {
	refused := strings.Repeat("d", 40)
	at := func(stage, end, cause, outcome, refusal string) *ticket.RunRecord {
		return &ticket.RunRecord{RunID: backstopRun, Status: ticket.StatusFailed, SessionEnd: end, Outcome: outcome, RefusedCommit: refusal,
			Failure: &ticket.RunFailure{Stage: stage, Reason: "x", Cause: cause}}
	}
	for _, c := range []struct {
		row    string
		rec    *ticket.RunRecord
		want   string
		vendor bool
	}{
		{"an interrupt's end at session", at(run.StageSession, ticket.SessionInterrupt, ticket.CauseInterrupt, "", refused), verdictWait, false},
		{"a vendor's end at session", at(run.StageSession, ticket.SessionServer, "", "error_during_execution", refused), verdictWait, true},
		{"collect", at(run.StageCollect, ticket.SessionServer, ticket.CauseInterrupt, "error_during_execution", refused), verdictWait, false},
		{"an interrupt's end at session, none refused", at(run.StageSession, ticket.SessionInterrupt, ticket.CauseInterrupt, "", ""), verdictAgain, false},
		{"a vendor's end at session, none refused", at(run.StageSession, ticket.SessionServer, "", "error_during_execution", ""), verdictAgain, true},
	} {
		got := judge(c.rec)
		named := strings.Contains(got.why, "collect refused the branch's commit dddddddddd") && strings.Contains(got.why, "whatever ended the session or stopped the run")
		if got.verdict != c.want || got.vendor != c.vendor || named != (c.rec.RefusedCommit != "") {
			t.Errorf("%s: judged %q (%s), the vendor's %v", c.row, got.verdict, got.why, got.vendor)
		}
	}
	own := at(run.StageSession, ticket.SessionCap, "", "error_max_turns", refused)
	if got := judge(own); got.verdict != verdictWait || !got.ended {
		t.Errorf("the work's own end with a refusal: judged %q (%s)", got.verdict, got.why)
	}
}

// A record that names the status its round's claim took the ticket from, a
// gate-again's record among them, has its ticket returned there,
// changes_requested for a review round, by the gate's again from the branch
// with no retry counted and by a retry alike, the comment the same; a record
// that names none goes to ready as before. Again from the branch says the
// reason through the run's one-line filter, and cut.
func TestAReturnGoesWhereTheRoundsClaimTookTheTicket(t *testing.T) {
	review := func(r *ticket.RunRecord) {
		r.Round, r.ContinuedCommit, r.ClaimedFrom = 2, strings.Repeat("a", 40), ticket.StatusChangesRequested
	}
	pushed := func(r *ticket.RunRecord) { r.Pushed = true }
	cut := func(r *ticket.RunRecord) {
		r.SessionEnd, r.Outcome = ticket.SessionServer, "error_during_execution"
	}
	reason := "the gate failed test:\n\a" + strings.Repeat("r", 700)
	for i, c := range []struct {
		row, stage string
		change     []func(r *ticket.RunRecord)
		status     string
		retries    int
		comment    string
	}{
		{"a review round's gate failure", run.StageGate, []func(r *ticket.RunRecord){review, checkFailed, pushed}, ticket.StatusChangesRequested, 0, "again from the branch after run %s failed at gate: it did not go through"},
		{"a gate-again's record of a review round, failed at its gate on the work's own failure", run.StageGate, []func(r *ticket.RunRecord){review, checkFailed, pushed, func(r *ticket.RunRecord) { r.Continues = backstopRun }},
			ticket.StatusChangesRequested, 0, "again from the branch after run %s failed at gate: it did not go through"},
		{"a vendor-cut review round, its commits pushed", run.StageSession, []func(r *ticket.RunRecord){review, cut, pushed}, ticket.StatusChangesRequested, 1, "retry 1 of 2 after run %s failed at session: it did not go through (returned to changes_requested)"},
		{"a first run's gate failure", run.StageGate, []func(r *ticket.RunRecord){checkFailed, pushed}, ticket.StatusReady, 0, "again from the branch after run %s failed at gate: it did not go through"},
		{"a first run's vendor end", run.StageSession, []func(r *ticket.RunRecord){cut, pushed}, ticket.StatusReady, 1, "retry 1 of 2 after run %s failed at session: it did not go through (returned to ready)"},
		{"a first run's gate failure, its reason over lines", run.StageGate, []func(r *ticket.RunRecord){checkFailed, pushed, func(r *ticket.RunRecord) { r.Failure.Reason = reason }}, ticket.StatusReady, 0,
			"again from the branch after run %s failed at gate: the gate failed test:  " + strings.Repeat("r", againReasonMax-23) + "..."},
	} {
		t.Run(c.row, func(t *testing.T) {
			p, svc := recordsWithoutGit(t)
			s, _, logged := daemonOver(t, p, svc)
			tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: c.row})
			if err != nil {
				t.Fatal(err)
			}
			runID := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e9%d", i)
			failAt(t, p, svc, tk, runID, c.stage, true, c.change...)
			rec, err := run.Kept(p, runID)
			if err != nil {
				t.Fatal(err)
			}
			s.retry(tk.ID, tk.To, runID, rec)
			got, err := svc.Store.ReadTicket(tk.ID)
			if err != nil || got.Status != c.status || got.Retries != c.retries || len(s.owedTickets()) != 0 {
				t.Fatalf("%+v, %v\n%s", got, err, logged.String())
			}
			if last := got.Comments[len(got.Comments)-1]; last.Author != config.ActorSaasy || last.Run != runID || last.Text != fmt.Sprintf(c.comment, runID) {
				t.Errorf("the comment: %q", last.Text)
			}
		})
	}
}

// sentBackAt writes what a round of tk whose session the machine cut short
// with nothing committed leaves (run's failBack): its claim from ready, and
// its record failed at session with the ticket returned to back, its
// session_end end and its failure's cause cause, with what each of change
// sets; and this machine's copy of the record.
func sentBackAt(t *testing.T, p config.Paths, svc *ticket.Service, tk *ticket.Ticket, runID, back, end, cause string, change ...func(r *ticket.RunRecord)) *ticket.RunRecord {
	t.Helper()
	own := svc.As(config.ActorSaasy, runID)
	rec := &ticket.RunRecord{RunID: runID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptRound, StartedAt: time.Now(), BuilderPart: ticket.BuilderPart{
		Builder: tk.To, Gate: []ticket.GateResult{}, Continues: backstopRun, Round: 2, ContinuedCommit: strings.Repeat("c", 40), ClaimedFrom: back}}
	if _, err := own.Transition(t.Context(), tk.ID, []string{ticket.StatusReady}, ticket.StatusClaimed, "", rec); err != nil {
		t.Fatal(err)
	}
	rec.SessionEnd, rec.Failure = end, &ticket.RunFailure{Stage: run.StageSession, Reason: "the session ended", Cause: cause}
	for _, change := range change {
		change(rec)
	}
	if _, err := own.TransitionBack(t.Context(), tk.ID, []string{ticket.StatusClaimed}, back, "Run "+runID+" failed at session.", rec); err != nil {
		t.Fatal(err)
	}
	keepRecord(t, p, rec)
	return rec
}

// A record whose run returned its own ticket for its next round, told by
// run.SentBackRecord, is judged nothing of: its end is logged so, nothing is
// written, and a vendor's end holds the vendor as any vendor's end does while
// an interrupt's holds nothing. A record of that shape whose ticket a person
// set failed is judged as before, and one refused, or failed at review, is
// no such record and is judged by the table.
func TestARunThatReturnedItsTicketIsJudgedNothingOf(t *testing.T) {
	const said = "run returned the ticket for its next round"
	for i, c := range []struct {
		row, back, end, cause string
		change                func(r *ticket.RunRecord)
		failedBy              bool
		returned, held        bool
		judged                string
	}{
		{"a vendor's end, back at changes_requested", ticket.StatusChangesRequested, ticket.SessionServer, "", nil, false, true, true, ""},
		{"an interrupt's end, back at ready", ticket.StatusReady, ticket.SessionInterrupt, ticket.CauseInterrupt, nil, false, true, false, ""},
		{"a vendor's end, its ticket set failed by a person", ticket.StatusReady, ticket.SessionServer, "", nil, true, false, true, `judged=again`},
		{"refused", ticket.StatusChangesRequested, ticket.SessionServer, "", func(r *ticket.RunRecord) { r.RefusedCommit = strings.Repeat("d", 40) }, false, false, true, `judged=wait`},
		// The hold reads a vendor's end failed after its session as at session.
		{"failed at review", ticket.StatusChangesRequested, ticket.SessionServer, "", func(r *ticket.RunRecord) { r.Failure.Stage = run.StageReview }, false, false, true, `judged=wait`},
	} {
		t.Run(c.row, func(t *testing.T) {
			p, svc := recordsWithoutGit(t)
			s, _, logged := daemonOver(t, p, svc)
			tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: c.row})
			if err != nil {
				t.Fatal(err)
			}
			runID := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7ea%d", i)
			var change []func(r *ticket.RunRecord)
			if c.change != nil {
				change = append(change, c.change)
			}
			rec := sentBackAt(t, p, svc, tk, runID, c.back, c.end, c.cause, change...)
			if c.failedBy {
				if _, err := svc.SetStatus(t.Context(), tk.ID, ticket.StatusFailed); err != nil {
					t.Fatal(err)
				}
			}
			before, err := svc.Store.ReadTicket(tk.ID)
			if err != nil {
				t.Fatal(err)
			}
			s.judgeEnd(tk.ID, tk.To, runID, rec)
			after, err := svc.Store.ReadTicket(tk.ID)
			log := logged.String()
			switch {
			case err != nil || s.heldFor(config.ServerAnthropic, "") != c.held || strings.Contains(log, said) != c.returned || strings.Contains(log, "not tried again"):
				t.Errorf("returned %v, held %v:\n%s", strings.Contains(log, said), s.heldFor(config.ServerAnthropic, ""), log)
			case c.returned && (after.Version != before.Version || strings.Contains(log, "judged=")):
				t.Errorf("a returned ticket was judged or written: %+v\n%s", after, log)
			case !c.returned && !strings.Contains(log, c.judged):
				t.Errorf("not judged as %s:\n%s", c.judged, log)
			}
		})
	}
}

// The wait a session's own end decides names both ways on for a commit that
// never reached origin, the gate-again that pushes and judges it and the
// return to ready that starts a new branch and leaves the commits in the
// spared clone; for a commit the record says is at origin, the gate-again
// alone, which judges it there.
func TestTheWayOnNamesBothWays(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	for _, c := range []struct {
		stage   string
		pushed  bool
		want    string
		without string
	}{
		{run.StagePush, false, "`saasy run %[1]s --gate-again` pushes the verified commit and judges it, opening its pull request with no new session; `saasy ticket update %[1]s --status ready` starts a new branch and leaves the commits in the spared clone", ""},
		{run.StageRun, true, "`saasy run %[1]s --gate-again` judges it, at origin already, and opens its pull request, with no new session", "--status ready"},
	} {
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "on its budget at " + c.stage})
		if err != nil {
			t.Fatal(err)
		}
		runID := "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e5" + map[bool]string{false: "4", true: "5"}[c.pushed]
		failAt(t, p, svc, tk, runID, c.stage, true, func(r *ticket.RunRecord) {
			r.SessionEnd, r.Outcome, r.Pushed = ticket.SessionCap, "error_max_budget_usd", c.pushed
		})
		rec, err := run.Kept(p, runID)
		if err != nil {
			t.Fatal(err)
		}
		s.retry(tk.ID, tk.To, runID, rec)
		got, err := svc.Store.ReadTicket(tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		last := got.Comments[len(got.Comments)-1].Text
		if !strings.HasSuffix(last, "waits for a person's word: "+fmt.Sprintf(c.want, tk.ID)) || (c.without != "" && strings.Contains(last, c.without)) {
			t.Errorf("at %s, pushed %v: %q\n%s", c.stage, c.pushed, last, logged.String())
		}
	}
}

// The collect row of the retries' table, a vendor's end at collect: a
// session the vendor ended whose verifying write failed, recorded at collect
// with its commit verified and no cause, is judged gate again, and the hold
// reads it as a failure at session with the same outcome is read: the
// vendor's passing trouble counts, its account error holds, and it is never
// an answer, whatever its outcome.
func TestAVendorsEndAtCollectIsJudgedGateAgainAndHeld(t *testing.T) {
	atCollect := func(outcome, reason string, status int, apiError string) *ticket.RunRecord {
		return &ticket.RunRecord{RunID: backstopRun, Status: ticket.StatusFailed, SessionEnd: ticket.SessionServer, VerifiedCommit: strings.Repeat("b", 40),
			Outcome: outcome, TerminalReason: reason, APIErrorStatus: status, APIError: apiError, Failure: &ticket.RunFailure{Stage: run.StageCollect, Reason: "x"}}
	}
	for _, c := range []struct {
		rec  *ticket.RunRecord
		word string
	}{
		{atCollect("error_during_execution", "", 0, ""), "trouble"},
		{atCollect("success", "api_error", 529, "overloaded"), "trouble"},
		{atCollect("success", "api_error", 0, "billing_error"), "refused"},
		{atCollect("success", "api_error", 400, "invalid_request"), ""},
	} {
		if j := judge(c.rec); j.verdict != verdictGateAgain {
			t.Errorf("%s: judged %q for %q", c.rec.Outcome, j.verdict, j.why)
		}
		w := vendorWordOf(c.rec)
		if got := map[bool]string{true: "trouble"}[w.trouble != ""] + map[bool]string{true: "refused"}[w.refused != ""]; got != c.word || w.answered {
			t.Errorf("%s %d: read as %+v, want %q and no answer", c.rec.Outcome, c.rec.APIErrorStatus, w, c.word)
		}
	}
}

// A wait that what ended the session decided says nothing on the ticket for
// a failure a gate-again takes up no run of, at session or at the scan,
// though its commit was verified.
func TestTheWayOnIsNotSaidWhereAGateAgainTakesNothingUp(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	for i, stage := range []string{run.StageSession, run.StageScan} {
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "on its budget at " + stage})
		if err != nil {
			t.Fatal(err)
		}
		runID := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e6%d", i)
		failAt(t, p, svc, tk, runID, stage, true, func(r *ticket.RunRecord) { r.SessionEnd, r.Outcome = ticket.SessionCap, "error_max_budget_usd" })
		rec, err := run.Kept(p, runID)
		if err != nil {
			t.Fatal(err)
		}
		s.retry(tk.ID, tk.To, runID, rec)
		got, err := svc.Store.ReadTicket(tk.ID)
		if err != nil || got.Status != ticket.StatusFailed || strings.HasPrefix(got.Comments[len(got.Comments)-1].Text, "no retry") {
			t.Errorf("at %s: %+v, %v\n%s", stage, got, err, logged.String())
		}
	}
}

// The gate-again owed, by rule 3, on another machine's run names both ways
// on: the gate-again on that machine, and the return to ready, since that
// machine's own record of the run may have ended blocked, which its
// gate-again takes up only at a cap it takes up, and refuses otherwise.
func TestTheGateAgainOwedElsewhereNamesBothWays(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "past its bound on the other machine"})
	if err != nil {
		t.Fatal(err)
	}
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e70"
	failAt(t, p, svc, tk, runID, run.StageRun, true, func(r *ticket.RunRecord) { r.Machine = "host-b" })
	rec, err := run.Kept(p, runID)
	if err != nil {
		t.Fatal(err)
	}
	s.retry(tk.ID, tk.To, runID, rec)
	got, err := svc.Store.ReadTicket(tk.ID)
	if err != nil || got.Retries != 0 || !strings.HasSuffix(got.Comments[len(got.Comments)-1].Text,
		"`saasy run "+tk.ID+" --gate-again` there; where host-b's own record of the run ended blocked, its gate-again takes it up only where the run ended "+run.CapEnds()+", with its commit verified and pushed, and refuses any other blocked end, and `saasy ticket update "+tk.ID+" --status ready` returns the ticket)") {
		t.Errorf("the ticket: %+v, %v\n%s", got, err, logged.String())
	}
}

// keepRecord writes rec as this machine's copy of its run's record, in the
// run's directory, as the run keeps it after each of its moves: what the
// daemon judges a child's end by (endRecord).
func keepRecord(t *testing.T, p config.Paths, rec *ticket.RunRecord) {
	t.Helper()
	if err := os.MkdirAll(p.Run(rec.RunID), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := ticket.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Run(rec.RunID), "record.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// failingChild makes the daemon's program a stand-in for `saasy run`: it
// records its arguments under record, says the run ID record/id-<ticket>
// names, and ends, as a run that recorded its own failure ends.
func failingChild(t *testing.T, s *server) (record string) {
	t.Helper()
	record = t.TempDir()
	script := `#!/bin/sh
printf '%s\n' "$@" > '` + record + `'/args-"$2"
echo "run $(cat '` + record + `'/id-"$2")"
echo "error: the run failed" >&2
exit 1
`
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "saasy")
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if s.program, err = rememberProgram(program); err != nil {
		t.Fatal(err)
	}
	return record
}

// failAt writes what a run of the ticket leaves in the records when it fails
// at stage: its first move (a claim of a ready ticket, a gate-again's move of
// a failed one), and its failure, with what each of change sets in its
// record; and this machine's copy of the record in the run's directory
// under p, as the run keeps it.
func failAt(t *testing.T, p config.Paths, svc *ticket.Service, tk *ticket.Ticket, runID, stage string, verified bool, change ...func(r *ticket.RunRecord)) {
	t.Helper()
	own := svc.As(config.ActorSaasy, runID)
	rec := &ticket.RunRecord{RunID: runID, Ticket: tk.ID, BuilderPart: ticket.BuilderPart{Builder: tk.To, Gate: []ticket.GateResult{}}, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: time.Now()}
	if verified {
		rec.VerifiedCommit = strings.Repeat("c", 40)
	}
	now, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	first := map[string]string{ticket.StatusReady: ticket.StatusClaimed, ticket.StatusFailed: ticket.StatusVerifying}[now.Status]
	if _, err := own.Transition(t.Context(), tk.ID, []string{now.Status}, first, "", rec); err != nil {
		t.Fatal(err)
	}
	rec.Failure = &ticket.RunFailure{Stage: stage, Reason: "it did not go through"}
	for _, change := range change {
		change(rec)
	}
	if _, err := own.Transition(t.Context(), tk.ID, []string{first}, ticket.StatusFailed, "Run "+runID+" failed at "+stage+".", rec); err != nil {
		t.Fatal(err)
	}
	keepRecord(t, p, rec)
}

// A retry counted, or a gate-again owed: the daemon judges the end of each
// child it started from this machine's copy of the run's record. A run
// failed at its launch is returned to ready, retry 1, its comment saying so;
// one failed at its pull request stays failed, retry 2, its comment saying a
// gate-again is owed, a debt kept on the ticket, which the daemon starts as
// `run --gate-again --unattended` when there is room and no run of the ticket
// goes here; that run failing at its push is no retry, said, and the ticket
// waits. The work's own failure waits with nothing written, and a run
// started by hand, which is no child, is never judged.
func TestTheDaemonRetriesAFailedRunOfItsChildTwiceAtMost(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	s.cap = 2
	record := failingChild(t, s)
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "flaky"})
	if err != nil {
		t.Fatal(err)
	}
	byHand, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "run by hand"})
	if err != nil {
		t.Fatal(err)
	}
	failAt(t, p, svc, byHand, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e40", run.StageLaunch, false)
	// The Builder names its account, which this machine serves.
	ch := &charter.Charter{Project: "p", Builders: config.Builders{"b": claudeMachine(t, s)}}
	// start runs the stand-in as the run of tk, failed at stage in the
	// records with what each of change sets, and waits for its end to be
	// handled.
	start := func(runID, stage string, verified, gateAgain bool, change ...func(r *ticket.RunRecord)) *ticket.Ticket {
		t.Helper()
		// As it is owed before the gate-again's claim, which failAt makes.
		owed := s.owedNow()
		failAt(t, p, svc, tk, runID, stage, verified, change...)
		if err := os.WriteFile(filepath.Join(record, "id-"+tk.ID), []byte(runID), 0o644); err != nil {
			t.Fatal(err)
		}
		now, err := svc.Store.ReadTicket(tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		if gateAgain {
			s.startOwed(t.Context(), ch, owed)
		} else {
			s.launch(now, s.o.Secrets, time.Hour, false)
		}
		await(t, logged, "the child's end to be handled", func() bool { return s.children.Count() == 0 && strings.Contains(logged.String(), "run="+runID) })
		got, err := svc.Store.ReadTicket(tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	runs := []string{"0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e41", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e42", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e43", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e44"}

	got := start(runs[0], run.StageLaunch, false, false)
	if got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Fatalf("after a failed launch: %s, %d retries\n%s", got.Status, got.Retries, logged.String())
	}
	if c := got.Comments[len(got.Comments)-1]; c.Author != config.ActorSaasy || c.Run != runs[0] || c.Text != "retry 1 of 2 after run "+runs[0]+" failed at launch: it did not go through (returned to ready)" {
		t.Errorf("the retry's comment: %+v", c)
	}

	got = start(runs[1], run.StagePR, true, false)
	if got.Status != ticket.StatusFailed || got.Retries != 2 || got.Comments[len(got.Comments)-1].Text != "retry 2 of 2 after run "+runs[1]+" failed at pull-request: it did not go through (a gate-again is owed)" {
		t.Fatalf("after a failed pull request: %+v\n%s", got, logged.String())
	}
	if owed := s.owedTickets(); len(owed) != 1 || owed[0] != tk.ID {
		t.Fatalf("owed: %v", owed)
	}
	// No room, or a run of the ticket going here: still owed, nothing started.
	s.cap = 0
	s.startOwed(t.Context(), ch, s.owedNow())
	s.cap, s.full = 2, false
	lock := takeLockAt(t, p.TicketLock("p", tk.ID), "")
	s.startOwed(t.Context(), ch, s.owedNow())
	if len(s.owedTickets()) != 1 || s.children.Count() != 0 {
		t.Fatalf("a gate-again was started without room or beside a run of its ticket: owed %v\n%s", s.owedTickets(), logged.String())
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}

	got = start(runs[2], run.StagePush, true, true)
	args, err := os.ReadFile(filepath.Join(record, "args-"+tk.ID))
	if want := "run\n" + tk.ID + "\n--gate-again\n--unattended\n--project\np\n--root\n" + p.Root + "\n--picked-for\nb\n--place-fd\n4\n--json\n--secrets-fd\n3\n"; err != nil || string(args) != want {
		t.Errorf("the gate-again's arguments:\n%s\nwant:\n%s", args, want)
	}
	if got.Status != ticket.StatusFailed || got.Retries != 2 || got.Comments[len(got.Comments)-1].Text != ticket.NoRetryComment || len(s.owedTickets()) != 0 {
		t.Fatalf("after the gate-again failed too: %+v, owed %v\n%s", got, s.owedTickets(), logged.String())
	}

	// A person returns it; a run failed by the work's own gate, a check of
	// its own failed, waits while its record does not say pushed, and nothing
	// is written.
	if _, err := svc.SetStatus(t.Context(), tk.ID, ticket.StatusReady); err != nil {
		t.Fatal(err)
	}
	got = start(runs[3], run.StageGate, true, false, checkFailed)
	if got.Status != ticket.StatusFailed || got.Retries != 0 || got.Comments[len(got.Comments)-1].Text != "Run "+runs[3]+" failed at gate." {
		t.Errorf("after a gate failure: %+v\n%s", got, logged.String())
	}
	if !strings.Contains(logged.String(), "the ticket waits for the Chief") {
		t.Errorf("the wait is not said:\n%s", logged.String())
	}
	if hand, err := svc.Store.ReadTicket(byHand.ID); err != nil || hand.Status != ticket.StatusFailed || hand.Retries != 0 || len(hand.Comments) != 1 {
		t.Errorf("a run started by hand was judged: %+v, %v", hand, err)
	}
}

// The Chief returns a ticket whose child run failed and runs it by hand, and
// that run fails too, before the child's end is judged. The ticket's latest
// run is the hand run's, not the one judged: the retry is refused and said,
// and nothing is written.
func TestTheDaemonDoesNotRetryARunAHandRunFollowed(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	record := failingChild(t, s)
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "taken up by hand"})
	if err != nil {
		t.Fatal(err)
	}
	const child, byHand = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e45", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e46"
	failAt(t, p, svc, tk, child, run.StageLaunch, false)
	if _, err := svc.SetStatus(t.Context(), tk.ID, ticket.StatusReady); err != nil {
		t.Fatal(err)
	}
	failAt(t, p, svc, tk, byHand, run.StageLaunch, false)
	before, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	endChild(t, s, logged, record, tk, child)
	got, err := svc.Store.ReadTicket(tk.ID)
	if err != nil || got.Status != ticket.StatusFailed || got.Retries != 0 || got.Version != before.Version {
		t.Fatalf("the ticket after the child's end: %+v, %v\n%s", got, err, logged.String())
	}
	if log := logged.String(); !strings.Contains(log, `run failed, and it is not tried again, the ticket refusing it: its latest run is \"`+byHand+`\", not run `+child+` that was judged`) {
		t.Errorf("the refusal was not said with the hand run:\n%s", log)
	}
}

// A retry the records refuse before anything is written, here for a ticket
// in conflict, is said as a refusal with nothing written, at Warn, and not
// as a write that failed; the ticket's file is as it was.
func TestARetryTheRecordsRefuseIsSaidAsARefusal(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "in conflict"})
	if err != nil {
		t.Fatal(err)
	}
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e51"
	failAt(t, p, svc, tk, runID, run.StageLaunch, false)
	rec, err := run.Kept(p, runID)
	if err != nil {
		t.Fatal(err)
	}
	// A remote copy kept beside the ticket, as a pull that conflicted leaves
	// one, and the index marking it.
	failed, err := os.ReadFile(svc.Store.TicketPath(tk.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Store.KeepConflict(tk.ID, failed); err != nil {
		t.Fatal(err)
	}
	if err := svc.Index.SetConflict(svc.Project, tk.ID, true); err != nil {
		t.Fatal(err)
	}

	s.retry(tk.ID, tk.To, runID, rec)
	log := logged.String()
	if !strings.Contains(log, `level=WARN msg="the retry was refused, and nothing was written; the ticket waits for the Chief"`) || !strings.Contains(log, "is in conflict") ||
		strings.Contains(log, "level=ERROR") || strings.Contains(log, "the retry's write failed") {
		t.Errorf("the refused retry was said as:\n%s", log)
	}
	if now, err := os.ReadFile(svc.Store.TicketPath(tk.ID)); err != nil || string(now) != string(failed) {
		t.Errorf("the refused retry wrote the ticket's file: %v", err)
	}
}

// A run that ended blocked, its branch at origin, is said and not judged: no
// retry is counted, nothing is written, the ticket stays blocked.
func TestABlockedRunIsNotRetried(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "on its budget"})
	if err != nil {
		t.Fatal(err)
	}
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e52"
	own := svc.As(config.ActorSaasy, runID)
	rec := &ticket.RunRecord{RunID: runID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: time.Now(),
		Outcome: "error_max_budget_usd", BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}, VerifiedCommit: strings.Repeat("c", 40), Pushed: true}}
	for _, move := range [][2]string{{ticket.StatusReady, ticket.StatusVerifying}, {ticket.StatusVerifying, ticket.StatusBlocked}} {
		if _, err := own.Transition(t.Context(), tk.ID, []string{move[0]}, move[1], "Run "+runID+" moved.", rec); err != nil {
			t.Fatal(err)
		}
	}
	keepRecord(t, p, rec)
	before, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.judgeEnd(tk.ID, tk.To, runID, rec)
	if log := logged.String(); !strings.Contains(log, "run ended blocked") || !strings.Contains(log, "run="+runID) || strings.Contains(log, "judged=") {
		t.Errorf("the blocked end was said as:\n%s", log)
	}
	if after, err := svc.Store.ReadTicket(tk.ID); err != nil || after.Version != before.Version || after.Status != ticket.StatusBlocked || after.Retries != 0 {
		t.Errorf("the ticket after a blocked end: %+v, %v", after, err)
	}
}

// A blocked end a gate-again takes up, at the session's budget or its own
// time limit, its commit verified and pushed, is said naming the gate-again
// beside the ready and the close; a declared end, which no gate-again takes
// up, names none, and neither does a stop for breaking the run's rules.
func TestABlockedEndAtACapIsSaidNamingTheGateAgain(t *testing.T) {
	for _, c := range []struct {
		name, end, outcome string
		named              bool
	}{
		{"the budget", ticket.SessionCap, "error_max_budget_usd", true},
		{"the session's own time limit", ticket.SessionOwnTimeLimit, "", true},
		{"a stop for breaking the run's rules", ticket.SessionStopped, "", false},
		{"a declared end", ticket.SessionDeclared, "", false},
	} {
		p, svc := recordsWithoutGit(t)
		s, _, logged := daemonOver(t, p, svc)
		const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e55"
		s.retry("ex-0000001", "b", runID, &ticket.RunRecord{RunID: runID, Status: ticket.StatusBlocked, SessionEnd: c.end, Outcome: c.outcome,
			BuilderPart: ticket.BuilderPart{Branch: "saasy/b/ex-0000001-on-its-budget", VerifiedCommit: strings.Repeat("c", 40), Pushed: true, Gate: []ticket.GateResult{}}})
		if log := logged.String(); !strings.Contains(log, "its branch at origin") || strings.Contains(log, "a gate-again, which judges its commit as it stands, or a close") != c.named {
			t.Errorf("%s: the blocked end was said as:\n%s", c.name, log)
		}
	}
}

// The cap's write ends blocked with no commit verified, and its end is said
// with the commit its branch is at, continued_commit, in place of an empty
// one, and the round the cap held, the ticket waiting inside it.
func TestTheCapsBlockedEndNamesTheCommitItContinued(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e53"
	at := strings.Repeat("c", 40)
	s.judgeEnd("ex-0000001", "b", runID, &ticket.RunRecord{RunID: runID, Status: ticket.StatusBlocked, Continues: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e52", ContinuedCommit: at, Round: 4})
	if log := logged.String(); !strings.Contains(log, "run ended blocked") || !strings.Contains(log, "waits in its round") || !strings.Contains(log, "round=4 continued_commit="+at) || strings.Contains(log, "commit= ") {
		t.Errorf("the cap's blocked end was said as:\n%s", log)
	}
}

// The wait at the limit of a round's runs: a new run's write in place of its
// claim at the limit names no branch, and its blocked end is said with none,
// never as a branch at origin.
func TestANewRunsBlockedEndAtTheLimitNamesNoBranch(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e54"
	s.judgeEnd("ex-0000001", "b", runID, &ticket.RunRecord{RunID: runID, Status: ticket.StatusBlocked, BuilderPart: ticket.BuilderPart{Gate: []ticket.GateResult{}}})
	if log := logged.String(); !strings.Contains(log, "run ended blocked with no branch of its own") || strings.Contains(log, "its branch at origin") || strings.Contains(log, "commit=") {
		t.Errorf("a new run's blocked end at the limit was said as:\n%s", log)
	}
}

// A retry whose write could not have the records within the lock's wait
// was never made (the write itself:
// TestARetryTheRecordsLockKeepsOutIsALockTimeout), and is said at Warn
// as a write not made, the ticket waiting for the Chief, and not at Error as
// a write that failed. A write that failed is said as before.
func TestARetryTheRecordsLockKeptOutIsSaidAsAWriteNotMade(t *testing.T) {
	failed := errors.New("the index is gone")
	for _, c := range []struct {
		name string
		err  error
		says string
	}{
		{"the records lock not had within its wait", &ticket.LockTimeoutError{Project: "p", Wait: 2 * time.Minute},
			`level=WARN msg="the retry was not written: another saasy process held the records throughout its wait, and nothing was written; the ticket waits for the Chief"`},
		{"a write that failed and was put back", &ticket.UndoneError{Err: failed},
			`level=ERROR msg="the retry was not written: its write failed and was put back; the ticket waits for the Chief"`},
		{"a commit whose outcome is not known", &ticket.UnknownCommitError{Err: failed},
			`level=ERROR msg="the retry may have been written: its commit failed`},
		{"a write that failed otherwise", failed,
			`level=ERROR msg="the retry's write failed; the ticket waits for the Chief"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, svc := recordsWithoutGit(t)
			s, _, logged := daemonOver(t, p, svc)
			s.retryError(c.err, []any{"ticket", "ex-3f9a1c2", "run", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e52"})
			if log := logged.String(); !strings.Contains(log, c.says) || !strings.Contains(log, c.err.Error()) || strings.Count(log, "level=") != 1 {
				t.Errorf("said as:\n%s", log)
			}
		})
	}
}

// A child's end is judged by this machine's copy of its run's record, in
// the run's directory, which no session can write, and not by the records
// folder, which the take from the Architect's clone fills: a record there
// that says the run failed at its push, where the copy says the gate, waits
// for the Chief. A run whose copy is gone is not judged, and that is said.
func TestAChildsEndIsJudgedByThisMachinesCopyOfItsRecord(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	record := failingChild(t, s)
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "judged by its own copy"})
	if err != nil {
		t.Fatal(err)
	}
	const runID, gone = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e47", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e48"
	failAt(t, p, svc, tk, runID, run.StageGate, true, checkFailed)
	rec, err := svc.Store.ReadRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Failure.Stage = run.StagePush
	if err := svc.Store.WriteRun(rec); err != nil {
		t.Fatal(err)
	}
	endChild(t, s, logged, record, tk, runID)
	if got, err := svc.Store.ReadTicket(tk.ID); err != nil || got.Status != ticket.StatusFailed || got.Retries != 0 || len(s.owedTickets()) != 0 {
		t.Fatalf("a run judged by the records folder: %+v, %v\n%s", got, err, logged.String())
	}
	if !strings.Contains(logged.String(), "stage=gate") || !strings.Contains(logged.String(), "the ticket waits for the Chief") {
		t.Errorf("the judgement was not said from the run's own copy:\n%s", logged.String())
	}

	other, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "no copy of its own"})
	if err != nil {
		t.Fatal(err)
	}
	failAt(t, p, svc, other, gone, run.StageLaunch, false)
	if err := os.Remove(filepath.Join(p.Run(gone), "record.json")); err != nil {
		t.Fatal(err)
	}
	endChild(t, s, logged, record, other, gone)
	if got, err := svc.Store.ReadTicket(other.ID); err != nil || got.Status != ticket.StatusFailed || got.Retries != 0 {
		t.Fatalf("a run with no copy of its record was judged: %+v, %v\n%s", got, err, logged.String())
	}
	if !strings.Contains(logged.String(), "this machine's record of the run could not be read; its end is not judged") {
		t.Errorf("the missing copy was not said:\n%s", logged.String())
	}
}

// A gate-again the daemon owed and could not start, since its program could
// not be started, is said on the ticket, which stays failed and is owed
// nothing more, in the one write that says why and what a person runs.
func TestAGateAgainThatCouldNotBeStartedIsSaidOnTheTicket(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	s.cap = 2
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "owed a gate-again"})
	if err != nil {
		t.Fatal(err)
	}
	failAt(t, p, svc, tk, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e49", run.StagePR, true)
	s.program.Path = filepath.Join(t.TempDir(), "gone", "saasy")
	s.owe(tk.ID)
	before, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.startOwed(t.Context(), &charter.Charter{Project: "p", Builders: config.Builders{"b": claudeMachine(t, s)}}, s.owedNow())
	got, err := svc.Store.ReadTicket(tk.ID)
	if err != nil || got.Status != ticket.StatusFailed || len(s.owedTickets()) != 0 || s.children.Count() != 0 || got.Version != before.Version+1 {
		t.Fatalf("after the gate-again could not be started: %+v, %v, owed %v\n%s", got, err, s.owedTickets(), logged.String())
	}
	c := got.Comments[len(got.Comments)-1]
	if c.Author != config.ActorSaasy || !strings.HasPrefix(c.Text, "the gate-again owed could not be started: starting "+s.program.Path) || !strings.Contains(c.Text, "; run it by hand") || !strings.Contains(c.Text, "`saasy run "+tk.ID+" --gate-again` on host-a") {
		t.Errorf("the comment: %+v", c)
	}
}
