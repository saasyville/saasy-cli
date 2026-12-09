package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// claudeLogin is the API key of the account testutil's Builders name, as the
// tests' daemons hold it.
const claudeLogin = "login-token-of-twenty-chars"

// claudeMachine gives the daemon s a machine's config that holds the
// account testutil's Builders name, of kind api_key, and its secret, as
// serve's start read it; it returns a Claude Builder on that account.
func claudeMachine(t *testing.T, s *server) config.Builder {
	t.Helper()
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {testutil.ClaudeAccountName: {Kind: config.AccountAPIKey, Secret: testutil.ClaudeSecret}}}
	if err := config.Save(s.o.Paths, cfg); err != nil {
		t.Fatal(err)
	}
	if s.o.Secrets.Accounts == nil {
		s.o.Secrets.Accounts = map[string]runner.Secret{}
	}
	s.o.Secrets.Accounts[testutil.ClaudeSecret] = claudeLogin
	return config.Builder{Harness: config.VendorClaudeCode, Account: testutil.ClaudeAccountName}
}

// The pick skips a Claude Builder whose account this machine's config lacks
// among its anthropic accounts, one of its name on openai alone among them,
// or whose secret serve did not find, said once a Builder with
// what to write; one served is picked, and its child is handed its account's
// secret alone on its pipe, in ANTHROPIC_API_KEY, and holds none of
// run.EnvNames in its environment, an ANTHROPIC_API_KEY and a setup token in
// the daemon's own included. The run's half is run's test of this name.
func TestAClaudeBuilderNamesItsAccount(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	b := config.Builder{Harness: config.VendorClaudeCode, Account: "keyed"}
	write := func(text string) {
		t.Helper()
		if err := os.MkdirAll(p.ConfigDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p.Config(), []byte("schema_version = 1\n"+text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Made of two parts, so that this file holds no token as written.
	const apiKey = "sk-ant-" + "api03-the-daemons-key-0123456789"
	pick := func(says string) run.Secrets {
		t.Helper()
		before := len(logged.String())
		var got run.Secrets
		for range 2 {
			secrets, ok := s.startable("api", b)
			if ok != (says == "") {
				t.Errorf("picked %v, want %v", ok, says == "")
			}
			got = secrets
		}
		said := logged.String()[before:]
		if n := strings.Count(said, "level=WARN"); says != "" && (n != 1 || !strings.Contains(said, says)) || says == "" && n != 0 {
			t.Errorf("said %d times, want once %q:\n%s", n, says, said)
		}
		return got
	}
	write("[accounts.openai.keyed]\nkind = \"api_key\"\nsecret = \"TEAM_KEY\"\n")
	pick("this machine's config does not have on server anthropic: write [accounts.anthropic.keyed]")
	write("[accounts.anthropic.keyed]\nkind = \"api_key\"\nsecret = \"TEAM_KEY\"\n")
	pick("names the secret TEAM_KEY, which this daemon did not find at its start")
	s.o.Secrets = run.Secrets{Accounts: map[string]runner.Secret{"TEAM_KEY": apiKey, "OTHER": "another-accounts-secret-0123"}, GitHub: "github-token-of-twenty-chars"}
	given := pick("")
	if given.Login != apiKey || given.LoginVar != run.EnvAPIKey || given.Accounts != nil || given.GitHub != s.o.Secrets.GitHub {
		t.Errorf("the child is handed %s in %s, accounts %v", given.Login, given.LoginVar, given.Accounts)
	}

	// The child: the key on its pipe in its variable, and in no environment.
	record := recordingChild(t, s)
	t.Setenv(run.EnvAPIKey, "the-daemons-own-api-key-0123456789")
	t.Setenv(run.EnvSetupToken, "the-daemons-own-login-0123456789")
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "a keyed run"})
	if err != nil {
		t.Fatal(err)
	}
	s.launch(tk, given, time.Hour, false)
	await(t, logged, "the child's end", func() bool { return s.children.Count() == 0 })
	env, _ := os.ReadFile(filepath.Join(record, "env"))
	for _, line := range strings.Split(string(env), "\n") {
		if name, _, _ := strings.Cut(line, "="); name == run.EnvAPIKey || name == run.EnvSetupToken {
			t.Errorf("the child's environment holds %s", name)
		}
	}
	if strings.Contains(string(env), apiKey) || strings.Contains(string(env), "the-daemons-own") {
		t.Error("a secret is in the child's environment")
	}
	piped, _ := os.ReadFile(filepath.Join(record, "pipe"))
	got, _ := readPiped(t, piped)
	if got.Login != apiKey || got.LoginVar != run.EnvAPIKey || strings.Contains(string(piped), "another-accounts-secret") {
		t.Errorf("the pipe holds %q in %s, or another account's secret", got.Login.Reveal(), got.LoginVar)
	}
}
