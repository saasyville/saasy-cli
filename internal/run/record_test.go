package run

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// claude is the entry of a Builder's run on Claude Code that the tests'
// records carry.
var claude = ticket.BuilderEntry("", config.VendorClaudeCode, "", "")

// The session's terminal reason, the status of the request that ended it, the
// error on its last assistant line, the count of the CLI's retries, and the
// last usage window go into the run's record beside its outcome, with the
// run's secrets taken out, and the record passes its schema.
func TestTheRecordTakesTheSessionsVendorFields(t *testing.T) {
	t.Parallel()
	rec := &ticket.RunRecord{
		RunID: boundRun, Project: "proj", Ticket: "ex-3f9a1c2", BuilderPart: ticket.BuilderPart{Builder: "api", Gate: []ticket.GateResult{}}, RunEntry: claude, Attempt: ticket.AttemptFirst,
		StartedAt: time.Date(2026, 10, 9, 9, 0, 0, 0, time.UTC), Machine: "host-a",
		SchemaVersion: ticket.SchemaVersion, Status: ticket.StatusInProgress,
	}
	session := runner.RunResult{
		ExitStatus: 1, SessionID: boundRun, Outcome: "success", Failed: true, Duration: time.Minute,
		TerminalReason: "api_error", APIErrorStatus: 529, APIError: "overloaded " + testLogin, APIRetries: 10,
		UsageAfter: &runner.Usage{Status: "allowed_warning", Window: "seven_day", Windows: []runner.UsageWindow{{Name: "seven_day", Used: 0.91, ResetsAt: 1700100000}}},
		CLIVersion: "2.1.292",
	}
	recordSession(rec, session)
	(&attempt{rec: rec, secrets: []held{{"the login token", runner.Secret(testLogin)}}}).scrub()
	if rec.Outcome != "success" || rec.TerminalReason != "api_error" || rec.APIErrorStatus != 529 || rec.APIRetries != 10 || rec.ExitStatus == nil || *rec.ExitStatus != 1 {
		t.Errorf("the record: %+v", rec)
	}
	if strings.Contains(rec.APIError, testLogin) || !strings.HasPrefix(rec.APIError, "overloaded ") {
		t.Errorf("the error on the record: %q", rec.APIError)
	}
	if u, w := rec.UsageAfter, rec.UsageAfter.Named(); w == nil || u.Status != "allowed_warning" || *w != (ticket.UsageWindow{Name: "seven_day", Used: 0.91, ResetsAt: 1700100000}) {
		t.Errorf("the usage window on the record: %+v", u)
	}
	if rec.Versions["claude"] != "2.1.292" {
		t.Errorf("the versions: %v", rec.Versions)
	}
	raw, err := ticket.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ticket.ValidateRunJSON(raw)
	if err != nil {
		t.Fatalf("the record does not pass its schema: %v\n%s", err, raw)
	}
	if got.APIErrorStatus != 529 || got.UsageAfter.Named() == nil || got.UsageAfter.Named().ResetsAt != 1700100000 || got.APIRetries != 10 {
		t.Errorf("the record read back: %+v", got)
	}
	for _, field := range []string{`"terminal_reason": "api_error"`, `"api_error_status": 529`, `"api_retries": 10`, `"resets_at": 1700100000`} {
		if !strings.Contains(string(raw), field) {
			t.Errorf("the record lacks %s:\n%s", field, raw)
		}
	}
}

// A run's record names its harness's CLI under the CLI's own name, beside the
// pin's sandbox runtime and interpreter and the tools the Driver asks: a
// Claude Code run's claude at the version its session reported over the
// pin's, or the pin's for a gate judged again, which has no session, and no
// codex though one is pinned; a Codex run's codex at the pin's alone, whatever
// its session said, and no claude; and a Codex run's gate judged again on a
// pin with no Codex names neither. The runs' whole records are
// TestEachRunRecordsItsHarnessCLIUnderItsOwnName's.
func TestTheRecordNamesEachHarnessCLIUnderItsOwnName(t *testing.T) {
	t.Parallel()
	held := config.Pin{
		Claude:  config.PinnedTool{Version: "2.1.289"},
		Runtime: config.PinnedTool{Version: "0.0.78"},
		Node:    config.PinnedTool{Version: "v25.9.0"},
		Codex:   &config.PinnedTool{Version: "0.164.0"},
	}
	noCodex := held
	noCodex.Codex = nil
	// named is the versions with cli's at version beside the runtime's, the
	// interpreter's, and saasy's; none where cli is "".
	named := func(cli, version string) map[string]string {
		versions := map[string]string{"srt": "0.0.78", "node": "v25.9.0", "saasy": "test"}
		if cli != "" {
			versions[cli] = version
		}
		return versions
	}
	for name, c := range map[string]struct {
		harness string
		pin     config.Pin
		said    string
		want    map[string]string
	}{
		"a Claude Code run":                     {config.VendorClaudeCode, held, "2.1.292", named("claude", "2.1.292")},
		"a Claude Code run's gate judged again": {config.VendorClaudeCode, held, "", named("claude", "2.1.289")},
		"a Codex run":                           {config.VendorCodex, held, "9.9.9", named("codex", "0.164.0")},
		"a Codex run's gate judged again":       {config.VendorCodex, held, "", named("codex", "0.164.0")},
		"a Codex gate-again with no Codex":      {config.VendorCodex, noCodex, "", named("", "")},
	} {
		d := &Driver{
			Pin: &c.pin, VerifyPin: func(config.Pin) error { return nil },
			Versions: func(context.Context) map[string]string { return map[string]string{"saasy": "test"} },
		}
		pinned, err := d.pinned(c.harness)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		rec := &ticket.RunRecord{RunEntry: ticket.BuilderEntry("", c.harness, "", ""), Versions: d.versions(t.Context(), pinned)}
		if c.said != "" {
			recordSession(rec, runner.RunResult{CLIVersion: c.said, Duration: time.Minute})
		}
		if !maps.Equal(rec.Versions, c.want) {
			t.Errorf("%s: the versions %v, want %v", name, rec.Versions, c.want)
		}
	}
}

// A session that ran and did not succeed ended on the work's own account for a
// declaration, a cap of its own, the run's time limit, its own time limit, or
// a stop for breaking the run's rules; the vendor's errors and an interrupt
// are a machine's end.
func TestTheWorksOwnEndIsToldFromAMachines(t *testing.T) {
	t.Parallel()
	limited, cancel := context.WithCancelCause(t.Context())
	cancel(&TimeLimitError{Limit: config.Duration(time.Hour)})
	interrupted, stop := context.WithCancel(t.Context())
	stop()
	for _, c := range []struct {
		name     string
		ctx      context.Context
		session  runner.RunResult
		declared string
		own      bool
	}{
		{"a declared outcome", interrupted, runner.RunResult{Outcome: "success"}, "the Builder declared its ticket failed: cannot-complete", true},
		{"the budget", t.Context(), runner.RunResult{Outcome: "error_max_budget_usd", Failed: true}, "", true},
		{"the turns", t.Context(), runner.RunResult{Outcome: "error_max_turns", Failed: true}, "", true},
		{"the structured output's retries", t.Context(), runner.RunResult{Outcome: "error_max_structured_output_retries", Failed: true}, "", true},
		{"the run's time limit", limited, runner.RunResult{Stopped: true, End: runner.EndCancelled}, "", true},
		{"the session's own time limit", t.Context(), runner.RunResult{Stopped: true, End: runner.EndSessionLimit}, "", true},
		{"a stop for breaking the run's rules", t.Context(), runner.RunResult{Stopped: true, End: runner.EndStopped}, "", true},
		{"an interrupt", interrupted, runner.RunResult{Stopped: true, End: runner.EndCancelled}, "", false},
		{"no result message", t.Context(), runner.RunResult{}, "", false},
		{"the vendor's CLI failing", t.Context(), runner.RunResult{Outcome: "error_during_execution", Failed: true}, "", false},
	} {
		if got := ownEnd(c.ctx, c.session, c.declared); (got != "") != c.own {
			t.Errorf("%s: %q, want the work's own end %v", c.name, got, c.own)
		}
	}
}

// The paths a session left uncommitted are listed in its record at most fifty,
// the last saying how many more, each one printable line with the run's
// secrets taken out, and the record passes its schema.
func TestTheUncommittedPathsAreListedBoundedAndScrubbed(t *testing.T) {
	t.Parallel()
	paths := []string{"notes \x1b[2J.txt", "leak-" + testLogin + ".txt"}
	for i := 0; i < 60; i++ {
		paths = append(paths, fmt.Sprintf("scratch/%02d.txt", i))
	}
	secrets := []held{{"the login token", runner.Secret(testLogin)}}
	rec := &ticket.RunRecord{
		RunID: boundRun, SchemaVersion: ticket.SchemaVersion, Project: "proj", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: ticket.AttemptFirst,
		StartedAt: time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC), Machine: "host-a", Status: ticket.StatusVerifying,
		BuilderPart: ticket.BuilderPart{Builder: "api", Gate: []ticket.GateResult{}, VerifiedCommit: strings.Repeat("a", 40), Uncommitted: listed(paths, secrets)},
	}
	a := &attempt{rec: rec, secrets: secrets}
	a.scrub()
	got := rec.Uncommitted
	if len(got) != ticket.MaxUncommitted || got[0] != "notes [2J.txt" || strings.Contains(got[1], testLogin) || got[48] != "scratch/46.txt" || got[49] != "(and 13 more)" {
		t.Errorf("the record's uncommitted paths: %q", got)
	}
	// A path over two hundred runes with a secret across the cut leaves no
	// rune of it, since the secrets go before the cut; the control, a cut
	// before the search, leaves a prefix no search finds.
	long := strings.Repeat("d", 190) + "/" + testLogin + ".txt"
	if cut := listed([]string{long}, secrets)[0]; strings.Contains(cut, testLogin[:5]) || !strings.HasPrefix(cut, strings.Repeat("d", 190)+"/[") {
		t.Errorf("a long path with a secret across the cut: %q", cut)
	}
	if control := clipRunes(long, 200, "..."); redact(control, secrets) != control || !strings.Contains(control, testLogin[:5]) {
		t.Errorf("the control: a cut before the search leaves %q", control)
	}
	if line := a.leftUncommitted(); !strings.HasPrefix(line, "\nLeft uncommitted, and not on the branch: notes [2J.txt, ") || (&attempt{rec: &ticket.RunRecord{}}).leftUncommitted() != "" {
		t.Errorf("the comment's line: %q", line)
	}
	raw, err := ticket.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ticket.ValidateRunJSON(raw); err != nil {
		t.Errorf("the record does not pass its schema: %v", err)
	}
}

// The sweep's question of an earlier run's clone is answered from this
// machine's copy of its record: a verified commit not pushed keeps it, and so
// does a record that is not there; one pushed is removed, and one that
// verified nothing too, its clone answering that it stands at its base
// (TestTheSweepAsksTheCloneWhereTheRecordNamesNoCommit).
func TestTheSweepSparesUnpushedWork(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	base := strings.Repeat("b", 40)
	keep := func(id string, verified, pushed bool) string {
		rec := &ticket.RunRecord{RunID: id, SchemaVersion: ticket.SchemaVersion, Project: "proj", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: ticket.AttemptFirst,
			StartedAt: time.Now(), Machine: "host-a", Status: ticket.StatusFailed, Failure: &ticket.RunFailure{Stage: StageGate, Reason: "x"},
			BuilderPart: ticket.BuilderPart{Builder: "api", Gate: []ticket.GateResult{}, Pushed: pushed, Branch: "agent/api/ex-3f9a1c2", BaseCommit: base}}
		if verified {
			rec.VerifiedCommit = strings.Repeat("a", 40)
		}
		(&attempt{rec: rec, dir: p.Run(id)}).keep("")
		return id
	}
	// A record that names no commit has the clone asked: here it answers both
	// at the base.
	spare := unpushed(p, func(string, string) (vcs.Tips, error) { return vcs.Tips{Branch: base, Head: base}, nil })
	for _, c := range []struct{ name, run, want string }{
		{"a verified commit not pushed", keep("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e71", true, false), "its verified commit aaaaaaaaaa never reached origin"},
		{"a verified commit pushed", keep("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e72", true, true), ""},
		{"nothing verified", keep("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e73", false, false), ""},
		{"no record", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e74", "this machine keeps no record of the run"},
	} {
		if got := spare(c.run); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if err := os.WriteFile(filepath.Join(p.Run("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e72"), localRecordFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := spare("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e72"); !strings.Contains(got, "cannot be read") {
		t.Errorf("a record that cannot be read: %q", got)
	}
}

// The sweep spares a clone whose kept record has a commit collect refused,
// saying which, as it spares one whose verified commit was not pushed. The
// refused commit is named whatever origin holds, so the words claim no more
// than that the clone may hold work origin does not.
func TestTheSweepSparesARefusedCommit(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	const run = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e75"
	rec := &ticket.RunRecord{RunID: run, SchemaVersion: ticket.SchemaVersion, Project: "proj", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: ticket.AttemptFirst,
		StartedAt: time.Now(), Machine: "host-a", Status: ticket.StatusFailed, Failure: &ticket.RunFailure{Stage: StageCollect, Reason: "x"},
		BuilderPart: ticket.BuilderPart{Builder: "api", Gate: []ticket.GateResult{}, RefusedCommit: strings.Repeat("c", 40)}}
	(&attempt{rec: rec, dir: p.Run(run)}).keep("")
	if got := unpushed(p, askedNot(t))(run); got != "collect refused its commit cccccccccc, and the clone may hold work origin does not" {
		t.Errorf("a refused commit: %q", got)
	}
}

// What ended a session is named on the record from its result and the
// launcher's own verdict (runner.RunResult.End), the work's own ends as ownEnd
// tells them, and the rest: a proof the launcher made after the session ran is
// untrusted, with a result or none, as an outcome that could not be read is;
// no result message, or a login the vendor refused, is the vendor's; the run's
// context is asked only where the launcher says it ended the session, so a
// session its own limit stopped is session_time_limit, and one stopped for
// breaking the run's rules stopped, whatever stop came after.
func TestEachSessionEndIsNamedFromItsResultAndTheContext(t *testing.T) {
	t.Parallel()
	limited, cancel := context.WithCancelCause(t.Context())
	cancel(&TimeLimitError{Limit: config.Duration(time.Hour)})
	interrupted, stop := context.WithCancel(t.Context())
	stop()
	unread := errors.New("the outcome file is not JSON")
	result := runner.RunResult{Outcome: "success", Duration: time.Minute, End: runner.EndSuccess}
	for _, c := range []struct {
		name     string
		ctx      context.Context
		session  runner.RunResult
		declared string
		outcome  error
		want     string
	}{
		{"a declared outcome, then an interrupt", interrupted, result, "cannot-complete", nil, ticket.SessionDeclared},
		{"the budget", t.Context(), runner.RunResult{Outcome: "error_max_budget_usd", Failed: true, End: runner.EndSuccess}, "", nil, ticket.SessionCap},
		{"the run's time limit", limited, runner.RunResult{Stopped: true, Failed: true, End: runner.EndCancelled}, "", nil, ticket.SessionTimeLimit},
		{"an interrupt", interrupted, runner.RunResult{Stopped: true, Failed: true, End: runner.EndCancelled}, "", nil, ticket.SessionInterrupt},
		{"a stop for breaking the run's rules", t.Context(), runner.RunResult{Stopped: true, Failed: true, End: runner.EndStopped}, "", nil, ticket.SessionStopped},
		{"the session's own time limit", t.Context(), runner.RunResult{Stopped: true, Failed: true, End: runner.EndSessionLimit}, "", nil, ticket.SessionOwnTimeLimit},
		{"the launcher's proofs after a result", t.Context(), runner.RunResult{Outcome: "success", Failed: true, End: runner.EndUntrusted}, "", nil, ticket.SessionUntrusted},
		{"an outcome that could not be read", t.Context(), result, "", unread, ticket.SessionUntrusted},
		{"no result message", t.Context(), runner.RunResult{Failed: true, End: runner.EndVendor}, "", nil, ticket.SessionServer},
		{"a login the vendor refused", t.Context(), runner.RunResult{Outcome: "success", Failed: true, APIError: "authentication_failed", End: runner.EndVendor}, "", nil, ticket.SessionServer},
		{"the vendor's CLI failing", t.Context(), runner.RunResult{Outcome: "error_during_execution", Failed: true, End: runner.EndSuccess}, "", nil, ticket.SessionServer},
		// Each of these was once named wrongly by the inference.
		{"the launcher's proofs with no result", t.Context(), runner.RunResult{Failed: true, End: runner.EndUntrusted}, "", nil, ticket.SessionUntrusted},
		{"a stop for breaking the run's rules, the run's context ended after it", interrupted, runner.RunResult{Stopped: true, Failed: true, End: runner.EndStopped}, "", nil, ticket.SessionStopped},
		{"the session's own time limit, the run's context ended after it", interrupted, runner.RunResult{Stopped: true, Failed: true, End: runner.EndSessionLimit}, "", nil, ticket.SessionOwnTimeLimit},
		{"the session's own time limit, the run's bound passed after it", limited, runner.RunResult{Stopped: true, Failed: true, End: runner.EndSessionLimit}, "", nil, ticket.SessionOwnTimeLimit},
	} {
		if got := sessionEnd(c.ctx, c.session, c.declared, c.outcome); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The session's last message is on the record of a session that ran, made
// printable, with the run's secrets taken out, and only then cut to six
// hundred runes, so a secret across the cut leaves no prefix; a launch no
// session ran of has none.
func TestTheLastMessageIsRedactedThenCut(t *testing.T) {
	t.Parallel()
	secrets := []held{{"the login token", runner.Secret(testLogin)}}
	said := strings.Repeat("y", lastMessageMax-10) + "\x1b[2J" + testLogin + " and on"
	rec := &ticket.RunRecord{RunID: boundRun, SchemaVersion: ticket.SchemaVersion, Project: "proj", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: ticket.AttemptFirst, BuilderPart: ticket.BuilderPart{Builder: "api", Gate: []ticket.GateResult{}},
		StartedAt: time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC), Machine: "host-a", Status: ticket.StatusInProgress, SessionEnd: ticket.SessionCap}
	recordSession(rec, runner.RunResult{Duration: time.Minute, Outcome: "error_max_budget_usd", Summary: said})
	a := &attempt{rec: rec, secrets: secrets}
	a.scrub()
	a.scrub()
	if got := rec.LastMessage; strings.Contains(got, testLogin[:5]) || strings.ContainsRune(got, '\x1b') || len([]rune(got)) > lastMessageMax+3 || !strings.HasPrefix(got, strings.Repeat("y", lastMessageMax-10)+" [2J[") {
		t.Errorf("the last message on the record: %q", got)
	}
	if control := clipRunes(said, lastMessageMax, "..."); !strings.Contains(control, testLogin[:5]) {
		t.Errorf("the control: a cut before the search leaves %q", control)
	}
	raw, err := ticket.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ticket.ValidateRunJSON(raw); err != nil || got.SessionEnd != ticket.SessionCap || got.LastMessage != rec.LastMessage {
		t.Errorf("the record read back: %+v, %v", got, err)
	}
	none := &ticket.RunRecord{}
	if recordSession(none, runner.RunResult{Summary: "never ran"}); none.LastMessage != "" {
		t.Errorf("a launch no session ran of: %q", none.LastMessage)
	}
}

// The pull request's head: the head the host answers for the pull request it
// opened is held to the verified commit, and the reason for another, or for
// none, names both.
func TestTheHeadIsHeldToTheVerifiedCommit(t *testing.T) {
	t.Parallel()
	verified, moved := strings.Repeat("a", 40), strings.Repeat("b", 40)
	if why := headHeld(codehost.Opened{URL: "https://github.com/org/api/pull/7", Head: verified}, codehost.PullOpen, verified); why != "" {
		t.Errorf("the verified head: %q", why)
	}
	for head, names := range map[string]string{moved: moved, "": "no commit"} {
		why := headHeld(codehost.Opened{URL: "https://github.com/org/api/pull/7", Head: head}, codehost.PullOpen, verified)
		if !strings.Contains(why, "https://github.com/org/api/pull/7") || !strings.Contains(why, "its head as "+names+", not the verified commit "+verified) {
			t.Errorf("a head of %q: %q", head, why)
		}
	}
}

// A vendor's name the launcher kept whole (an error's, a window's, a reason)
// is made one short line in the record only after the run's secrets are taken
// out of it, so a secret that stands across the cut leaves no prefix of itself
// behind. The control: the cut a parser made before the search did leave one.
// The Builder's declared reason is a name of the same kind.
func TestAVendorsNameIsCutAfterTheSecretsAreTakenOut(t *testing.T) {
	t.Parallel()
	secrets := []held{{"the login token", runner.Secret(testLogin)}}
	planted := strings.Repeat("x", nameMax-10) + "\n" + testLogin + " and more"
	rec := &ticket.RunRecord{
		RunID: boundRun, Project: "proj", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: ticket.AttemptFirst,
		StartedAt: time.Date(2026, 10, 9, 9, 0, 0, 0, time.UTC), Machine: "host-a",
		SchemaVersion: ticket.SchemaVersion, Status: ticket.StatusInProgress, BuilderPart: ticket.BuilderPart{Builder: "api", Gate: []ticket.GateResult{}, Declared: planted},
	}
	recordSession(rec, runner.RunResult{
		Duration: time.Minute, Outcome: "success", TerminalReason: planted, APIError: planted,
		UsageAfter: &runner.Usage{Status: planted, Window: planted, Windows: []runner.UsageWindow{{Name: planted}}},
	})
	a := &attempt{rec: rec, secrets: secrets}
	a.scrub()
	a.scrub()
	prefix := testLogin[:8]
	for what, got := range map[string]string{"terminal_reason": rec.TerminalReason, "api_error": rec.APIError, "declared": rec.Declared, "usage_after.status": rec.UsageAfter.Status, "usage_after.window": rec.UsageAfter.Window, "usage_after's window's name": rec.UsageAfter.Windows[0].Name} {
		if strings.Contains(got, prefix) || strings.ContainsRune(got, '\n') || len([]rune(got)) > nameMax+3 || !strings.HasPrefix(got, strings.Repeat("x", nameMax-10)+" [") {
			t.Errorf("%s on the record: %q", what, got)
		}
	}
	if cut := clipRunes(strings.Join(strings.Fields(planted), " "), nameMax, "..."); redact(cut, secrets) != cut || !strings.Contains(cut, prefix) {
		t.Errorf("the control: a cut before the search leaves %q", cut)
	}
	raw, err := ticket.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ticket.ValidateRunJSON(raw); err != nil {
		t.Errorf("the record does not pass its schema: %v\n%s", err, raw)
	}
}
