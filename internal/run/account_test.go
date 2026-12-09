package run

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// claudeAccount is the account testutil.CharterBuilder's Builders name, as
// a machine's config holds it.
var claudeAccount = config.Account{Kind: config.AccountAPIKey, Secret: testutil.ClaudeSecret}

// testAPIKey is an Anthropic API key of the tests, no real one, made of two
// parts so that this file holds none as written.
const testAPIKey = tokenPrefix + "api03-not-a-real-api-key-0123456789"

// A Claude Builder's account is served by this machine's config, among its
// harness's server's accounts, or the run refused naming it, an account of
// its name on the other server serving none; one name on both servers
// serves each harness's Builder its own server's, as the run's record names
// it (accountOf); a run by hand takes the account's secret, read from the
// environment, its _FILE variable, or the credentials folder's secrets/, the
// environment winning, as its login in ANTHROPIC_API_KEY, and no other
// account's, the setup token's variable taken out unread with its _FILE
// variable; a run the daemon started takes the
// pipe's, which holds one login under that variable and never under the
// setup token's; the account's secret is one the scan searches a branch for.
// The daemon's pick and childEnv, the session's environment, and the
// config's and the charter's checks are the tests of this name in daemon,
// claudecode, config, and charter.
func TestAClaudeBuilderNamesItsAccount(t *testing.T) {
	claude := config.Builder{Harness: config.VendorClaudeCode, Account: "claude"}
	cfg := &config.Config{Accounts: config.Accounts{
		config.ServerAnthropic: {"claude": claudeAccount, "keyed": {Kind: config.AccountAPIKey, Secret: "TEAM_KEY"}, "personal": {Kind: config.AccountSubscription}},
		config.ServerOpenAI:    {"plan": {Kind: config.AccountChatGPT}, "personal": {Kind: config.AccountAPIKey, Secret: "OPENAI_KEY"}, "chat": {Kind: config.AccountSubscription}},
	}}
	for _, c := range []struct {
		what string
		b    config.Builder
		want string
	}{
		{"no account", config.Builder{Harness: config.VendorClaudeCode}, "names no account"},
		{"an account the config lacks", config.Builder{Harness: config.VendorClaudeCode, Account: "gone"}, `does not have on server anthropic: write [accounts.anthropic.gone] with kind = "subscription" and no secret, Claude Code's own login in the account's folder, logins/claude/gone under saasy's root, which ` + "`saasy login claude gone`" + ` makes and signs in; or with kind = "api_key" (an Anthropic API key) and secret = "<NAME>"`},
		{"an account on openai alone", config.Builder{Harness: config.VendorClaudeCode, Account: "plan"}, "which this machine's config does not have on server anthropic: write [accounts.anthropic.plan]"},
		{"a Codex Builder's on anthropic alone", config.Builder{Harness: config.VendorCodex, Account: "claude"}, `which this machine's config does not have on server openai: write [accounts.openai.claude] with kind = "api_key" (an OpenAI API key, which the run's broker adds to its requests and no session holds) and secret = "<NAME>"`},
		{"a Codex Builder's plan login", config.Builder{Harness: config.VendorCodex, Account: "plan"}, "of kind chatgpt in [accounts.openai.plan], which an openai account is not: one is of kind api_key, an OpenAI API key the run's broker adds, or subscription, Sign in with ChatGPT, which `saasy login chatgpt plan` signs in. Make the account one with kind = \"api_key\""},
		{"a Codex Builder's Sign in with ChatGPT, which its sign-in's reader judges", config.Builder{Harness: config.VendorCodex, Account: "chat"}, ""},
		{"a Claude Builder's account of that name on openai alone", config.Builder{Harness: config.VendorClaudeCode, Account: "chat"}, "which this machine's config does not have on server anthropic: write [accounts.anthropic.chat]"},
		{"served", claude, ""},
		{"a Claude Builder's personal", config.Builder{Harness: config.VendorClaudeCode, Account: "personal"}, ""},
		{"a Codex Builder's personal", config.Builder{Harness: config.VendorCodex, Account: "personal"}, ""},
	} {
		if got := AccountRefusal(cfg, "api", c.b); c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.what, got, c.want)
		}
	}
	for harness, want := range map[string]string{config.VendorClaudeCode: config.ServerAnthropic + " " + config.AccountSubscription, config.VendorCodex: config.ServerOpenAI + " " + config.AccountAPIKey} {
		if acct, server := accountOf(cfg, config.Builder{Harness: harness, Account: "personal"}); acct == nil || server+" "+acct.Kind != want || acct.Name != "personal" {
			t.Errorf("a %s Builder's personal on its record: %+v, %s; want %s", harness, acct, server, want)
		}
	}

	// A run by hand: the secret of each account the config names, read from
	// its places and taken out of the environment.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := credentials.Folder{Dir: filepath.Join(base, "credentials")}
	if err := os.MkdirAll(filepath.Join(folder.Dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"IN_FOLDER": "the-folder's-secret-0123456789", "BOTH": "the-folder-loses-0123456789"} {
		if err := os.WriteFile(filepath.Join(folder.Dir, "secrets", name), []byte(value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(base, "key")
	if err := os.WriteFile(file, []byte(testAPIKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvAPIKey, testLogin)
	t.Setenv("TEAM_KEY_FILE", file)
	t.Setenv("BOTH", "the-environment-wins-0123456789")
	t.Setenv(EnvSetupToken, "a-setup-token-no-account-names-0123")
	sources := SecretSources()
	s, err := SecretsFromEnv()
	if err == nil {
		err = s.AccountsFromEnv([]string{"BOTH", EnvAPIKey, "IN_FOLDER", "TEAM_KEY"}, &sources)
	}
	if err == nil {
		err = s.FromFolder(&folder, sources, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{EnvAPIKey: testLogin, "TEAM_KEY": testAPIKey, "IN_FOLDER": "the-folder's-secret-0123456789", "BOTH": "the-environment-wins-0123456789"} {
		if got := s.Accounts[name].Reveal(); got != want {
			t.Errorf("the secret %s is %q, want %q", name, got, want)
		}
	}
	if _, held := s.Accounts[EnvSetupToken]; held || len(s.Accounts) != 4 {
		t.Errorf("a secret no account names is held: %v", len(s.Accounts))
	}
	for _, name := range []string{EnvAPIKey, "TEAM_KEY_FILE", "BOTH", EnvSetupToken} {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("%s is left in saasy's own environment", name)
		}
	}
	// An API key in saasy's environment that no account names, the accounts'
	// secrets all of names of their own: read at the start, forgotten, and
	// taken out.
	t.Setenv(EnvAPIKey, "an-api-key-no-account-names-0123")
	t.Setenv("TEAM_KEY", testAPIKey)
	unnamed, err := SecretsFromEnv()
	if err != nil || unnamed.Accounts[EnvAPIKey].Reveal() != "an-api-key-no-account-names-0123" {
		t.Errorf("the API key in saasy's environment is not read at the start: %v", err)
	}
	if err == nil {
		err = unnamed.AccountsFromEnv([]string{"TEAM_KEY"}, &[]Source{})
	}
	if _, held := unnamed.Accounts[EnvAPIKey]; err != nil || held || len(unnamed.Accounts) != 1 || unnamed.Accounts["TEAM_KEY"].Reveal() != testAPIKey || unnamed.Login != "" {
		t.Errorf("an API key no account names: held %v of %d secrets, %v", held, len(unnamed.Accounts), err)
	}
	if found := secretsIn("leaked: an-api-key-no-account-names-0123", unnamed.held()); found != "" {
		t.Errorf("an API key no account names is searched for: %q", found)
	}
	for _, name := range []string{EnvAPIKey, "TEAM_KEY"} {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("%s is left in saasy's own environment", name)
		}
	}
	t.Setenv("TWICE", "a-value-0123456789012345")
	t.Setenv("TWICE_FILE", file)
	var twice Secrets
	if err := twice.AccountsFromEnv([]string{"TWICE"}, &[]Source{}); err == nil || !strings.Contains(err.Error(), "TWICE and TWICE_FILE are both set") {
		t.Errorf("a secret and its file both set: %v", err)
	}
	// The API key's name judged as any other: read from its _FILE alone by a
	// run by hand (secretsAtStart, accountsAtStart), which SecretsFromEnv's
	// scrub of EnvNames took out first, and refused with both set.
	t.Setenv(EnvAPIKey, "")
	t.Setenv(EnvAPIKey+fileSuffix, file)
	s2, _, sources, err := secretsAtStart(false, -1)
	if err == nil {
		err = accountsAtStart(false, &s2, &sources, []string{EnvAPIKey})
	}
	if err != nil || s2.Accounts[EnvAPIKey].Reveal() != testAPIKey || sources[len(sources)-1] != (Source{EnvAPIKey, EnvAPIKey + fileSuffix}) {
		t.Errorf("%s from its file alone: %v, %v", EnvAPIKey, err, sources)
	}
	t.Setenv(EnvAPIKey, "a-value-0123456789012345")
	t.Setenv(EnvAPIKey+fileSuffix, file)
	s2, _, sources, err = secretsAtStart(false, -1)
	if err == nil {
		err = accountsAtStart(false, &s2, &sources, []string{EnvAPIKey})
	}
	if err == nil || !strings.Contains(err.Error(), EnvAPIKey+" and "+EnvAPIKey+fileSuffix+" are both set") {
		t.Errorf("%s and its file both set: %v", EnvAPIKey, err)
	}
	// The setup token's variable and its _FILE variable are taken out unread,
	// even where a name asks for them.
	t.Setenv(EnvSetupToken, "a-setup-token-of-the-shell-0123")
	t.Setenv(EnvSetupToken+fileSuffix, file)
	s2, _, sources, err = secretsAtStart(false, -1)
	if err == nil {
		err = accountsAtStart(false, &s2, &sources, []string{EnvSetupToken})
	}
	if err != nil || s2.Accounts[EnvSetupToken] != "" || sources[len(sources)-1] != (Source{EnvSetupToken, FromNowhere}) {
		t.Errorf("the setup token's variable read: %v, %v", err, sources)
	}
	for _, name := range []string{EnvSetupToken, EnvSetupToken + fileSuffix} {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("%s is left in saasy's own environment", name)
		}
	}

	// The login, by the Builder's account: ANTHROPIC_API_KEY, the secret
	// alone; and refused, naming the account and the secret, where it is not
	// set.
	for _, c := range []struct {
		account, value string
	}{
		{"claude", testLogin},
		{"keyed", testAPIKey},
	} {
		d := &Driver{Config: cfg, Secrets: s}
		if err := d.claudeLogin("api", config.Builder{Harness: config.VendorClaudeCode, Account: c.account}); err != nil || d.Secrets.Login.Reveal() != c.value || d.Secrets.LoginVar != EnvAPIKey {
			t.Errorf("account %s: the login %q in %s, %v", c.account, d.Secrets.Login.Reveal(), d.Secrets.LoginVar, err)
		}
		// The scan holds it: a branch holding it is refused.
		if found := secretsIn("leaked: "+c.value, d.Secrets.held()); !strings.Contains(found, EnvAPIKey) {
			t.Errorf("account %s: the scan does not find the secret: %q", c.account, found)
		}
	}
	missing := &Driver{Config: cfg, Secrets: Secrets{Accounts: map[string]runner.Secret{}}}
	if err := missing.claudeLogin("api", claude); err == nil || !strings.Contains(err.Error(), "account claude, builder api's, names the secret "+testutil.ClaudeSecret+", which is not set") {
		t.Errorf("no secret: %v", err)
	}
	if err := (&Driver{Config: cfg}).claudeLogin("api", config.Builder{Harness: config.VendorClaudeCode, Account: "plan"}); err == nil || !strings.Contains(err.Error(), "does not have on server anthropic") {
		t.Errorf("an account on the other server alone: %v", err)
	}

	// The daemon's pipe: the account's secret alone, in ANTHROPIC_API_KEY,
	// which the run takes as it is and holds to its account's kind.
	daemons := Secrets{Accounts: s.Accounts, GitHub: testGitHub}
	for _, c := range []struct {
		account, other string
	}{
		{"claude", testAPIKey},
		{"keyed", testLogin},
	} {
		acct := cfg.Accounts[config.ServerAnthropic][c.account]
		raw, err := daemons.ForAccount(config.ServerAnthropic, acct.Secret, acct.Kind).Pipe(nil)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"`+EnvAPIKey+`":`) || strings.Contains(string(raw), c.other) || strings.Contains(string(raw), "IN_FOLDER") || strings.Contains(string(raw), EnvSetupToken) {
			t.Errorf("account %s: the pipe holds another account's secret, or not its own", c.account)
		}
		got, _, gotSources, err := SecretsFromPipe(pipeOf(t, raw))
		if err != nil || got.LoginVar != EnvAPIKey || got.Login != daemons.Accounts[acct.Secret] || gotSources[0] != (Source{EnvAPIKey, FromPipe}) {
			t.Errorf("account %s: read from the pipe as %s, %v", c.account, got.LoginVar, err)
		}
		d := &Driver{Config: cfg, Secrets: got}
		if err := d.claudeLogin("api", config.Builder{Harness: config.VendorClaudeCode, Account: c.account}); err != nil || d.Secrets.Login != got.Login {
			t.Errorf("account %s: the piped login: %v", c.account, err)
		}
		// A login handed in another variable than its kind's is refused.
		d.Secrets.LoginVar = EnvSetupToken
		if err := d.claudeLogin("api", config.Builder{Harness: config.VendorClaudeCode, Account: c.account}); err == nil || !strings.Contains(err.Error(), "whose secret a session gets as "+EnvAPIKey+", and the daemon handed this run one as "+EnvSetupToken) {
			t.Errorf("account %s: a login in the setup token's variable: %v", c.account, err)
		}
	}
	if raw, _ := daemons.ForAccount(config.ServerOpenAI, "TEAM_KEY", config.AccountAPIKey).Pipe(nil); strings.Contains(string(raw), testLogin) || strings.Contains(string(raw), EnvAPIKey) {
		t.Error("a Codex Builder's run is handed a Claude login")
	}
	if raw, _ := daemons.ForAccount(config.ServerAnthropic, "", config.AccountSubscription).Pipe(nil); strings.Contains(string(raw), testLogin) || strings.Contains(string(raw), testAPIKey) {
		t.Error("a subscription account's run is handed a login")
	}
	for _, body := range []string{`{"CLAUDE_CODE_OAUTH_TOKEN":"` + testLogin + `"}`, `{"CLAUDE_CODE_OAUTH_TOKEN":"` + testLogin + `","ANTHROPIC_API_KEY":"` + testAPIKey + `"}`} {
		if _, _, _, err := SecretsFromPipe(pipeOf(t, []byte(pipeMagic+" "+strconv.Itoa(len(body))+"\n"+body))); err == nil || !strings.Contains(err.Error(), "its body is not the pipe's one JSON object of secrets by name") {
			t.Errorf("a pipe with the setup token's field: %v", err)
		}
	}
}

// A Codex Builder's key on its openai api_key account: the daemon hands it
// alone, on the pipe's field of its own and never as ANTHROPIC_API_KEY nor as
// any variable's, which the run reads back as its BrokerKey, said as the
// Codex run's key; a pipe or a body holding a Claude session's key beside it
// is refused; a key with white space is no token; and the scan searches a
// branch for its exact value.
func TestACodexBuildersKeyIsHandedToItsBrokerAlone(t *testing.T) {
	t.Parallel()
	const key = "sk-proj-a-codex-builders-key-0123456789"
	held := Secrets{Accounts: map[string]runner.Secret{"TEAM_OPENAI_KEY": key, "TEAM_CLAUDE_KEY": testAPIKey}, GitHub: testGitHub}
	handed := held.ForAccount(config.ServerOpenAI, "TEAM_OPENAI_KEY", config.AccountAPIKey)
	if handed.BrokerKey.Reveal() != key || handed.Login != "" || handed.LoginVar != "" || handed.Accounts != nil {
		t.Errorf("the daemon hands a Codex run %+v", handed)
	}
	raw, err := handed.Pipe(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"codex_broker_key":"`+key+`"`) || strings.Contains(string(raw), EnvAPIKey) || strings.Contains(string(raw), "OPENAI_API_KEY") || strings.Contains(string(raw), testAPIKey) {
		t.Errorf("the pipe: %s", raw)
	}
	got, _, sources, err := SecretsFromPipe(pipeOf(t, raw))
	if err != nil || got.BrokerKey.Reveal() != key || got.Login != "" || got.LoginVar != "" || sources[0] != (Source{brokerKeyName, FromPipe}) {
		t.Errorf("read from the pipe: %v, %+v", err, sources)
	}
	both := Secrets{Login: testAPIKey, LoginVar: EnvAPIKey, BrokerKey: key}
	if raw, err := both.Pipe(nil); err == nil || raw != nil || !strings.Contains(err.Error(), "a run is of one harness") {
		t.Errorf("a pipe of both keys: %v", err)
	}
	body := `{"ANTHROPIC_API_KEY":"` + testAPIKey + `","codex_broker_key":"` + key + `"}`
	if _, _, _, err := SecretsFromPipe(pipeOf(t, []byte(pipeMagic+" "+strconv.Itoa(len(body))+"\n"+body))); err == nil || !strings.Contains(err.Error(), "both a Claude session's key and a Codex run's") {
		t.Errorf("a pipe's body of both keys: %v", err)
	}
	if err := (Secrets{BrokerKey: "sk-proj with a space 0123456789"}).Check(nil); err == nil || !strings.Contains(err.Error(), brokerKeyName) {
		t.Errorf("a key with white space: %v", err)
	}
	if found := secretsIn("leaked: "+key, got.held()); !strings.Contains(found, "OpenAI API key") {
		t.Errorf("the scan does not find the Codex run's key: %q", found)
	}
}

// The machine's config refuses an account whose secret is named for any
// variable of EnvNames but the API key's, whatever its server, so that no
// session is handed the code host's secret, the publishing App's key, or a
// setup token as its account's key; the API key's own name is taken. The
// refusal's words are config's TestAnAccountsSecretNamedForOneOfSaasysOwnIsRefused.
func TestAnAccountsSecretIsNeverOneOfTheRunsOwn(t *testing.T) {
	t.Parallel()
	for _, name := range EnvNames {
		for _, server := range []string{config.ServerAnthropic, config.ServerOpenAI} {
			cfg := config.Default()
			cfg.Accounts = config.Accounts{server: {"team": {Kind: config.AccountAPIKey, Secret: name}}}
			err := cfg.Validate()
			if refused := err != nil && strings.Contains(err.Error(), "secret "+name+" is the variable of "); refused != (name != EnvAPIKey) || !refused && err != nil {
				t.Errorf("an account on %s whose secret is %s: %v", server, name, err)
			}
		}
	}
}
