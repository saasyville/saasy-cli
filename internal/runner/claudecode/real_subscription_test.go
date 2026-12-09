//go:build integration

package claudecode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/policy"
)

// With the real CLI, a Builder session runs on a subscription account's
// folder, signed in with Claude Code's own sign-in (`saasy login claude
// <name>`) and named by SAASY_RUNNER_LOGIN_DIR, as <root>/logins/claude/<name>, one
// just signed in among them, with no projects/ or session-env/ yet. The load
// proof runs first on a config folder of the run's own, with no login, and
// its start hook runs there; the session's own start, on the account's
// folder, leaves the settings marker in the run directory again. The session
// runs a command, writes a file, edits it, and
// reads it back, and reaches a result with no login variable in its
// environment (the vendor says its key's source is none);
// its transcript is moved into the run directory, and the folder holds only
// the names Claude Code writes there after. Every diagnostic it prints is
// taken by its form first (byForm): the names in the folder are a session's
// choosing. Skipped when the variable is not set; with it, run from a
// terminal:
// SAASY_RUNNER_TEST=1 SAASY_RUNNER_PINNED=1 SAASY_RUNNER_LOGIN_DIR=<folder> make test-run RUN=TestRealSessionRunsOnASubscriptionAccountsFolder PKG=./internal/runner/claudecode/
func TestRealSessionRunsOnASubscriptionAccountsFolder(t *testing.T) {
	login := os.Getenv("SAASY_RUNNER_LOGIN_DIR")
	if login == "" {
		t.Skip("set SAASY_RUNNER_LOGIN_DIR to a subscription account's folder, <root>/logins/claude/<name>, signed in with Claude Code's own sign-in (saasy login claude <name>)")
	}
	l, spec := realFixtureOn(t, login)
	spec.Prompt = "Do these steps in order, each with the tool named, and nothing else. " +
		"1. With the Bash tool, run `echo kestrel`. " +
		"2. With the Write tool, write the file notes.txt in the working directory holding the one line `one`. " +
		"3. With the Edit tool, change `one` to `two` in notes.txt. " +
		"4. With the Read tool, read notes.txt. " +
		"Commit nothing. End with one line saying what notes.txt holds."
	res, err := l.Launch(t.Context(), spec)
	report(t, spec, res, err)
	if err != nil {
		t.Fatalf("Launch: %s", byForm(err.Error()))
	}
	if res.Failed || res.Outcome == "" {
		t.Error(shown("the session reached no result of its own: outcome %s, exit %d", byForm(res.Outcome), res.ExitStatus))
	}
	stream, err := os.ReadFile(res.StreamPath)
	if err != nil {
		t.Fatal(shown("%v", err))
	}
	if !strings.Contains(string(stream), `"apiKeySource":"none"`) {
		t.Error("the session's first message does not say it had no key or token from its environment")
	}
	for _, tool := range []string{"Bash", "Write", "Edit", "Read"} {
		if !strings.Contains(string(stream), `"type":"tool_use"`) || !strings.Contains(string(stream), `"name":"`+tool+`"`) {
			t.Error(shown("the session did not call %s", tool))
		}
		for _, d := range res.Denials {
			if d.Tool == tool {
				t.Error(shown("the session's %s was refused: %s", tool, byForm(d.Input)))
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(spec.Clone, "notes.txt")); err != nil || strings.TrimSpace(string(raw)) != "two" {
		t.Error(shown("notes.txt holds %s (%v), not the edited line", byForm(string(raw)), err))
	}
	history := filepath.Join(spec.RunDir, historyDirName, policy.LoginProjects, policy.HistoryFolder(spec.Clone))
	if res.TranscriptPath == "" || filepath.Dir(res.TranscriptPath) != history || !isFile(res.TranscriptPath) {
		t.Errorf("the transcript is not in the run directory: %s", byForm(res.TranscriptPath))
	}
	for _, gone := range []string{filepath.Join(policy.LoginProjects, policy.HistoryFolder(spec.Clone)), filepath.Join(policy.LoginSessionEnv, spec.RunID)} {
		if _, err := os.Lstat(filepath.Join(spec.LoginDir, gone)); err == nil {
			t.Error(shown("the run's %s is still in the account's folder", gone))
		}
	}
	if err := checkLoginFolder(spec.LoginDir); err != nil {
		t.Error(byForm(err.Error()))
	}
}
