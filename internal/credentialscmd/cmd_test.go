package credentialscmd

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// excluded is a Time Machine that excludes every folder.
type excluded struct{}

func (excluded) Excluded(context.Context, string) (bool, error) { return true, nil }
func (excluded) Exclude(string) error                           { return nil }

// machine is a scratch root with cfg's accounts and the folder under it, the
// run's secrets out of the environment, and a home folder the start can list
// (gotchas).
func machine(t *testing.T, accounts config.Accounts) (config.Paths, credentials.Folder) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Accounts = accounts
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	for _, name := range run.EnvNames {
		t.Setenv(name, "")
	}
	tm := credentials.TimeMachine
	credentials.TimeMachine = excluded{}
	t.Cleanup(func() { credentials.TimeMachine = tm })
	return p, credentials.Folder{Dir: p.Credentials()}
}

func saasy(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	out := &cli.Output{Stdout: &buf, Stderr: &buf}
	root.PersistentFlags().BoolVar(&out.JSON, "json", false, "")
	RegisterCommands(root, out)
	root.SetArgs(args)
	root.SetContext(t.Context())
	err := root.Execute()
	return buf.String(), err
}

// putSecrets writes each secret into the folder's secrets/, made first.
func putSecrets(t *testing.T, folder credentials.Folder, secrets map[string]string) {
	t.Helper()
	if err := folder.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(folder.Dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, value := range secrets {
		if err := os.WriteFile(filepath.Join(folder.Dir, "secrets", name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// `saasy credentials list`: each secret by name and source, an api_key
// account's among them, and no value.
func TestASecretComesFromTheEnvironmentThenTheFolder(t *testing.T) {
	_, folder := machine(t, config.Accounts{
		config.ServerOpenAI: {"key": {Kind: config.AccountAPIKey, Secret: "OPENAI_API_KEY"}},
		// The API key is listed as an anthropic account's secret by its name.
		config.ServerAnthropic: {"claude": {Kind: config.AccountAPIKey, Secret: run.EnvAPIKey}},
	})
	t.Setenv(run.EnvAPIKey, "login-token-in-the-environment-0123")
	values := []string{"login-token-in-the-environment-0123", "github-token-in-the-folder-0123", "sk-api-key-in-the-folder"}
	putSecrets(t, folder, map[string]string{"GH_TOKEN": values[1], "OPENAI_API_KEY": values[2]})
	said, err := saasy(t, "credentials", "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ANTHROPIC_API_KEY            the environment", "GH_TOKEN                     the credentials folder", "GITLAB_TOKEN                 not set", "OPENAI_API_KEY               the credentials folder"} {
		if !strings.Contains(said, want) {
			t.Errorf("the list lacks %q:\n%s", want, said)
		}
	}
	asJSON, err := saasy(t, "credentials", "list", "--json")
	var l listing
	if err != nil || json.Unmarshal([]byte(asJSON), &l) != nil || len(l.Secrets) == 0 || len(l.Accounts) != 2 {
		t.Errorf("--json: %v\n%s", err, asJSON)
	}
	for _, value := range values {
		if strings.Contains(said+asJSON, value) {
			t.Errorf("the list holds a value:\n%s%s", said, asJSON)
		}
	}
	// The login's name from its _FILE alone, as any other name's, and refused
	// with both set.
	file := filepath.Join(t.TempDir(), "login")
	if err := os.WriteFile(file, []byte(values[0]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(run.EnvAPIKey, "")
	t.Setenv(run.EnvAPIKey+"_FILE", file)
	if said, err := saasy(t, "credentials", "list"); err != nil || !strings.Contains(said, "ANTHROPIC_API_KEY            ANTHROPIC_API_KEY_FILE") {
		t.Errorf("the login from its file: %v\n%s", err, said)
	}
	t.Setenv(run.EnvAPIKey, values[0])
	t.Setenv(run.EnvAPIKey+"_FILE", file)
	if _, err := saasy(t, "credentials", "list"); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY and ANTHROPIC_API_KEY_FILE are both set") {
		t.Errorf("the login and its file both set: %v", err)
	}
}

// `saasy login` signs in Claude Code's own login and Sign in with ChatGPT
// alone: its help lists chatgpt and claude and no other command, names no
// Codex and no plan login, and `saasy login codex` runs nothing, its words
// the help's.
func TestLoginListsClaudeAndChatGPTAlone(t *testing.T) {
	machine(t, config.Accounts{config.ServerOpenAI: {"plan": {Kind: config.AccountAPIKey, Secret: "OPENAI_API_KEY"}}})
	// What the command and cobra's help print, both.
	all := func(args ...string) (string, error) {
		var buf bytes.Buffer
		root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
		root.SetOut(&buf)
		root.SetErr(&buf)
		RegisterCommands(root, &cli.Output{Stdout: &buf, Stderr: &buf})
		root.SetArgs(args)
		root.SetContext(t.Context())
		err := root.Execute()
		return buf.String(), err
	}
	help, err := all("login", "--help")
	_, commands, _ := strings.Cut(help, "Available Commands:\n")
	commands, _, _ = strings.Cut(commands, "\n\n")
	listed := strings.Split(strings.TrimSpace(commands), "\n")
	if err != nil || len(listed) != 2 || !strings.HasPrefix(strings.TrimSpace(listed[0]), "chatgpt ") || !strings.HasPrefix(strings.TrimSpace(listed[1]), "claude ") || strings.Contains(help, "codex") || strings.Contains(help, "plan login") {
		t.Errorf("saasy login --help: %v\n%s", err, help)
	}
	if said, err := all("login", "codex", "plan"); err == nil && said != help {
		t.Errorf("saasy login codex ran: %s", said)
	}
}

// `saasy credentials list` shows the secrets and the accounts alone: no
// plan logins, in its words or its JSON, whatever the credentials folder's
// logins/ holds, which is never read.
func TestCredentialsListShowsTheSecretsAndTheAccountsAlone(t *testing.T) {
	_, folder := machine(t, config.Accounts{
		config.ServerOpenAI:    {"key": {Kind: config.AccountAPIKey, Secret: "OPENAI_API_KEY"}},
		config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}},
	})
	putSecrets(t, folder, map[string]string{"OPENAI_API_KEY": "sk-api-key-in-the-folder"})
	store := filepath.Join(folder.Dir, "logins", "codex", "team", "auth.json")
	if err := os.MkdirAll(filepath.Dir(store), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store, []byte(`{"auth_mode": "chatgpt"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	said, err := saasy(t, "credentials", "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"secrets\n", "OPENAI_API_KEY               the credentials folder", "accounts\n", "key              openai api_key", "plan             anthropic subscription"} {
		if !strings.Contains(said, want) {
			t.Errorf("the list lacks %q:\n%s", want, said)
		}
	}
	for _, not := range []string{"plan logins", "team", "login codex", "no login:"} {
		if strings.Contains(said, not) {
			t.Errorf("the list says %q:\n%s", not, said)
		}
	}
	asJSON, err := saasy(t, "credentials", "list", "--json")
	var keys map[string]json.RawMessage
	if err != nil || json.Unmarshal([]byte(asJSON), &keys) != nil {
		t.Fatalf("--json: %v\n%s", err, asJSON)
	}
	if got := slices.Sorted(maps.Keys(keys)); !slices.Equal(got, []string{"accounts", "folder", "old_logins", "sealing", "secrets"}) {
		t.Errorf("--json holds %q:\n%s", got, asJSON)
	}
}
