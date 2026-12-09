//go:build integration

package run

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// `saasy run`'s half: with a
// config naming an anthropic account's secret and an openai api_key
// account's, each by a name outside EnvNames, neither variable nor its _FILE
// variable is left in saasy's own environment once the run starts anything
// (the credentials folder's check, Time Machine's tool, git, the session),
// each read by value or from its file, the openai one as the anthropic one.
// The daemon's, review's, and architect's halves are their tests of this
// name.
func TestNoProgramSaasyStartsHoldsAnAccountsSecret(t *testing.T) {
	p := home(t)
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Accounts = config.Accounts{
		config.ServerAnthropic: {"team": {Kind: config.AccountAPIKey, Secret: "TEAM_CLAUDE_KEY"}},
		config.ServerOpenAI:    {"okey": {Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"}},
	}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "team-key")
	if err := os.WriteFile(file, []byte(testAPIKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	names := []string{"TEAM_CLAUDE_KEY", "TEAM_CLAUDE_KEY_FILE", "TEAM_OPENAI_KEY", "TEAM_OPENAI_KEY_FILE"}
	for row, given := range map[string][2]string{"by value": {testAPIKey, ""}, "from its file": {"", file}} {
		t.Setenv("TEAM_CLAUDE_KEY", given[0])
		t.Setenv("TEAM_CLAUDE_KEY_FILE", given[1])
		t.Setenv("TEAM_OPENAI_KEY", given[0])
		t.Setenv("TEAM_OPENAI_KEY_FILE", given[1])
		if _, err := saasy(t, "run", "ex-0000000"); err == nil || !strings.Contains(err.Error(), "this machine has no pin") {
			t.Errorf("%s: the run stopped before its pin: %v", row, err)
		}
		for _, name := range names {
			if _, set := os.LookupEnv(name); set {
				t.Errorf("%s: saasy's own environment still holds %s", row, name)
			}
		}
	}

	// A run the daemon started, its secrets on the pipe --secrets-fd names:
	// every account's variable taken out all the same, none read.
	text, err := Secrets{Login: testLogin, LoginVar: EnvAPIKey, GitHub: testGitHub}.Pipe(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		t.Setenv(name, "x")
	}
	if _, err := saasy(t, "run", "ex-0000000", "--"+SecretsFlag, strconv.Itoa(pipeOf(t, text))); err == nil || !strings.Contains(err.Error(), "this machine has no pin") {
		t.Errorf("with --secrets-fd: the run stopped before its pin: %v", err)
	}
	for _, name := range names {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("with --secrets-fd: saasy's own environment still holds %s", name)
		}
	}
}
