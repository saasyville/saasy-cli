package credentialscmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// The start every command here opens with takes every configured account's
// secret and its _FILE variable out of saasy's own environment, `credentials
// list` and `login` alike; and the list says where an api_key Codex account's
// secret is found, read as every account's is: here the folder's, the
// variable naming none. The other commands' halves are their packages' tests
// of this name.
func TestNoProgramSaasyStartsHoldsAnAccountsSecret(t *testing.T) {
	_, folder := machine(t, config.Accounts{
		config.ServerAnthropic: {"team": {Kind: config.AccountAPIKey, Secret: "TEAM_CLAUDE_KEY"}},
		config.ServerOpenAI:    {"okey": {Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"}},
	})
	if err := folder.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(folder.Dir, "secrets", "TEAM_OPENAI_KEY")
	if err := os.MkdirAll(filepath.Dir(secret), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("sk-proj-"+"from-the-folder-0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"credentials", "list"}, {"login", "claude", "team"}} {
		t.Setenv("TEAM_CLAUDE_KEY", "a-claude-api-key-0123")
		t.Setenv("TEAM_OPENAI_KEY_FILE", "")
		said, err := saasy(t, args...)
		if args[0] == "credentials" && (err != nil || !strings.Contains(said, "TEAM_OPENAI_KEY              the credentials folder")) {
			t.Errorf("the list of an api_key account's secret it cannot read: %v\n%s", err, said)
		}
		for _, name := range []string{"TEAM_CLAUDE_KEY", "TEAM_CLAUDE_KEY_FILE", "TEAM_OPENAI_KEY", "TEAM_OPENAI_KEY_FILE"} {
			if _, set := os.LookupEnv(name); set {
				t.Errorf("%v: saasy's own environment still holds %s", args, name)
			}
		}
	}
}
