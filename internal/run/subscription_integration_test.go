//go:build integration

package run

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A shadow whose session declared it could not go on keeps its launch's
// error in what its end says, after the declaration, as a real run's end
// does, whatever the error: here the launcher's own after a session that
// ran, with no finding of the account's folder.
func TestAShadowsDeclaredEndKeepsItsLaunchsError(t *testing.T) {
	t.Parallel()
	const launched = "claude code session: the launcher's own proof failed after the session"
	for name, shadow := range map[string]bool{"a shadow": true, "a real run": false} {
		s := newScratch(t, nil)
		tk := s.ticket(goodBody)
		start := s.driver.Run
		if shadow {
			tk, _ = s.shadowed()
			start = func(ctx context.Context, ref string) (Result, error) { return s.driver.Shadow(ctx, ref, "web") }
		}
		s.session.work = func(spec runner.RunSpec) {
			builderCommit(t, spec, "thing.txt", "the thing\n")
			if a := bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonCannotComplete, "detail": "too big"}); a.Error != "" {
				t.Fatalf("the declaration was refused: %s", a.Error)
			}
		}
		s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) { return goodResult(spec), errors.New(launched) }
		res, err := start(t.Context(), tk.ID)
		said := ""
		if err != nil {
			said = err.Error()
		}
		if rec := s.record(res.RunID); rec.Status != ticket.StatusBlocked || !strings.Contains(said, launched) || !strings.Contains(said, "too big") {
			t.Errorf("%s: status %s, said %q", name, rec.Status, said)
		}
	}
}

// A launch that found its subscription account's folder holding what Claude
// Code does not write there keeps the account's error on the run's record
// whatever else ended the run, and the run's end says what was found: a
// declaration and a cap, each with a commit, that block the ticket, a
// shadow's declaration, and a launch its proofs ended. The daemon's half is
// daemon's test of this name.
func TestAnAccountsFolderErrorHoldsTheAccountWhateverEndedTheRun(t *testing.T) {
	t.Parallel()
	const found = `the account's folder /home/mayor/.saasy/logins/claude/plan holds "stray" at its top`
	folder := func(r runner.RunResult) (runner.RunResult, error) {
		r.Failed, r.APIError = true, runner.LoginFolderError
		return r, errors.New("claude code session: " + found)
	}
	declare := func(t *testing.T) func(runner.RunSpec) {
		return func(spec runner.RunSpec) {
			builderCommit(t, spec, "thing.txt", "the thing\n")
			if a := bridgeCall(t, spec, bridge.ToolTicketUpdate, map[string]string{"status": "failed", "reason": bridge.ReasonCannotComplete, "detail": "too big"}); a.Error != "" {
				t.Fatalf("the declaration was refused: %s", a.Error)
			}
		}
	}
	for name, c := range map[string]struct {
		shadow bool
		work   func(t *testing.T) func(runner.RunSpec)
		result func(spec runner.RunSpec) (runner.RunResult, error)
		status string
	}{
		"a declaration": {false, declare, func(spec runner.RunSpec) (runner.RunResult, error) { return folder(goodResult(spec)) }, ticket.StatusBlocked},
		"a cap": {false, func(t *testing.T) func(runner.RunSpec) {
			return func(spec runner.RunSpec) { builderCommit(t, spec, "thing.txt", "the thing\n") }
		}, func(spec runner.RunSpec) (runner.RunResult, error) {
			r := goodResult(spec)
			r.Outcome = "error_max_turns"
			return folder(r)
		}, ticket.StatusBlocked},
		"a shadow's declaration":    {true, declare, func(spec runner.RunSpec) (runner.RunResult, error) { return folder(goodResult(spec)) }, ticket.StatusBlocked},
		"a launch its proofs ended": {false, nil, func(runner.RunSpec) (runner.RunResult, error) { return folder(runner.RunResult{}) }, ticket.StatusFailed},
	} {
		s := newScratch(t, nil)
		var tk *ticket.Ticket
		start := s.driver.Run
		if c.shadow {
			tk, _ = s.shadowed()
			start = func(ctx context.Context, ref string) (Result, error) { return s.driver.Shadow(ctx, ref, "web") }
		} else {
			tk = s.ticket(goodBody)
		}
		s.session.work, s.session.result = nil, c.result
		if c.work != nil {
			s.session.work = c.work(t)
		}
		res, err := start(t.Context(), tk.ID)
		rec := s.record(res.RunID)
		said := ""
		if err != nil {
			said = err.Error()
		}
		if rec.Failure != nil {
			said += "\n" + rec.Failure.Reason
		}
		if rec.Status != c.status || rec.APIError != runner.LoginFolderError || !strings.Contains(said, `"stray"`) {
			t.Errorf("%s: status %s, api_error %q, said %q", name, rec.Status, rec.APIError, said)
		}
	}
}
