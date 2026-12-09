//go:build integration

package run

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A Claude run's record names, from its claim, its Builder's account by its
// name and kind and the account's server, in the records and in this machine's
// copy, and its session was handed the account's secret in its kind's
// variable; a Codex Builder's run's record names its account so too, and
// neither names the vendor's account ID; a gate-again's record copies the
// account and the server of the run it continues, its Builder moved to another
// account since. The record's schema and the index are ticket's test of this
// name.
func TestEveryRowNamesItsAccountAndServer(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	rec, err := s.svc.Store.ReadRun(res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(filepath.Join(s.p.Run(res.RunID), localRecordFile))
	if err != nil {
		t.Fatal(err)
	}
	var copied ticket.RunRecord
	if err := json.Unmarshal(kept, &copied); err != nil {
		t.Fatal(err)
	}
	want := ticket.RunAccount{Name: testutil.ClaudeAccountName, Kind: config.AccountAPIKey}
	for where, r := range map[string]*ticket.RunRecord{"the records": rec, "this machine's copy": &copied} {
		if r.Account == nil || *r.Account != want || r.Server != config.ServerAnthropic {
			t.Errorf("%s: the account %+v on %q", where, r.Account, r.Server)
		}
	}
	if spec := s.session.spec; spec.Account != testutil.ClaudeAccountName || spec.LoginVar != EnvAPIKey || spec.LoginToken.Reveal() != testLogin {
		t.Errorf("the session was handed %s's login in %s", spec.Account, spec.LoginVar)
	}

	// A Codex Builder's run, its record from the same claim: its account by
	// name and kind on openai, and not its key, which the launch was handed
	// for its broker alone, and no login of a session's.
	s = newScratch(t, nil)
	codexBuilder(t, s)
	res, err = s.driver.Run(t.Context(), s.ticket(goodBody).ID)
	if err != nil {
		t.Fatalf("a Codex Builder's Run: %v", err)
	}
	raw, err := os.ReadFile(s.svc.Store.RunPath(res.RunID))
	if err != nil {
		t.Fatal(err)
	}
	if rec := s.record(res.RunID); rec.Harness != config.VendorCodex || rec.Account == nil || *rec.Account != (ticket.RunAccount{Name: "plan", Kind: config.AccountAPIKey}) || rec.Server != config.ServerOpenAI || strings.Contains(string(raw), testCodexKey) {
		t.Errorf("a Codex Builder's record: %s on %q\n%s", rec.Harness, rec.Server, raw)
	}
	if spec := s.session.spec; spec.BrokerKey.Reveal() != testCodexKey || spec.LoginVar != "" || spec.LoginToken != "" || spec.LoginDir != "" {
		t.Errorf("a Codex Builder's launch was not handed its account's key for its broker alone: %s, %q", spec.Account, spec.LoginVar)
	}

	// A gate-again's record copies the account and the server of the run it
	// continues, though the Builder has moved to another account since:
	// account team, of another kind, whose secret is the same token by another
	// name, so that the gate-again's check of the token the session held
	// passes. The gate-again is a command of its own, with a Driver that has
	// read no login yet.
	s, tk, first := failedAtTheGate(t)
	s.setLimit(tk.ID, 10)
	moved := strings.Replace(testutil.CharterBuilder("api", s.remote, "plain"), `account = "claude"`, `account = "team"`, 1)
	s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + moved}, "the builder moves to account team")
	s.driver.Config.SetAccount(config.AccountKey{Server: config.ServerAnthropic, Name: "team"}, config.Account{Kind: config.AccountAPIKey, Secret: "TEAM_CLAUDE_KEY"})
	s.driver.Secrets.Accounts["TEAM_CLAUDE_KEY"] = testLogin
	s.driver.Secrets.Login, s.driver.Secrets.LoginVar = "", ""
	if got := s.driver.Charter.Builders["api"].Account; got != "team" {
		t.Fatalf("the Builder's account is %q after the move", got)
	}
	again, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("GateAgain: %v", err)
	}
	if rec, was := s.record(again.RunID), s.record(first.RunID); rec.Account == nil || *rec.Account != want || rec.Server != config.ServerAnthropic || *was.Account != want || was.Server != rec.Server || rec.Continues != first.RunID {
		t.Errorf("the gate-again's account %+v on %q, the first run's %+v on %q", rec.Account, rec.Server, was.Account, was.Server)
	}
}

// codexBuilder makes the scratch's one Builder a Codex Builder on account
// plan, of kind api_key, whose key the run found as TEAM_OPENAI_KEY, and whose
// session is the scratch's stand-in.
func codexBuilder(t *testing.T, s *scratch) {
	t.Helper()
	codex := strings.NewReplacer(`harness = "claudecode"`, `harness = "codex"`, `account = "claude"`, `account = "plan"`, `model = "claude-fable-5-1"`, `model = "gpt-6-astra"`).Replace(testutil.CharterBuilder("api", s.remote, "plain"))
	s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + codex}, "a codex builder")
	s.driver.Config.SetAccount(config.AccountKey{Server: config.ServerOpenAI, Name: "plan"}, config.Account{Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"})
	if s.driver.Secrets.Accounts == nil {
		s.driver.Secrets.Accounts = map[string]runner.Secret{}
	}
	s.driver.Secrets.Accounts["TEAM_OPENAI_KEY"] = testCodexKey
	s.driver.Codex = s.session
}

// testCodexKey is the key codexBuilder's account holds.
const testCodexKey = "sk-proj-a-codex-builders-key-0123456789"

// The vendor's hold, the run's record's part of the test of this name. A Codex
// Builder's run whose session ended as runner/codex's part shows the launcher
// ending a turn OpenAI could not be reached for (turn_failed, the server's
// end, api_error unreachable) is recorded failed at its session, session_end
// server, its outcome and api_error as the launcher said them, on its account
// and server: the record daemon's part holds OpenAI for and judges again;
// broker's part shows the broker's record it is judged beside.
func TestOpenAINotReachedGoesAgain(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	codexBuilder(t, s)
	s.session.result = func(spec runner.RunSpec) (runner.RunResult, error) {
		return runner.RunResult{SessionID: "thread-1", Outcome: "turn_failed", APIError: broker.KindUnreachable, Failed: true, End: runner.EndVendor, Duration: time.Second, ExitStatus: 1},
			fmt.Errorf("codex session %s: its turn failed on OpenAI's side (%s); the broker's record is %s", spec.RunID, broker.KindUnreachable, filepath.Join(spec.RunDir, broker.RecordFile))
	}
	res, err := s.driver.Run(t.Context(), s.ticket(goodBody).ID)
	if err == nil || res.Failure == nil || res.Failure.Stage != StageSession {
		t.Fatalf("the run should fail at its session: %+v, %v", res, err)
	}
	rec := s.record(res.RunID)
	if rec.Status != ticket.StatusFailed || rec.Failure == nil || rec.Failure.Stage != StageSession || rec.SessionEnd != ticket.SessionServer || rec.Outcome != "turn_failed" ||
		rec.APIError != broker.KindUnreachable || rec.Server != config.ServerOpenAI || rec.Account == nil || rec.Account.Name != "plan" {
		t.Errorf("the record: %s at %+v, session_end %q, %q (%q), on %+v on %q", rec.Status, rec.Failure, rec.SessionEnd, rec.Outcome, rec.APIError, rec.Account, rec.Server)
	}
}
