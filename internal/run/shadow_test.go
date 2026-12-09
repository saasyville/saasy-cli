package run

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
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
