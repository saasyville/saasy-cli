package daemon

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// codexKey is the key codexMachine's account plan holds.
const codexKey = "sk-proj-a-codex-builders-key-0123456789"

// codexMachine writes this machine's config with the openai accounts plan and
// team, of kind api_key, whose secret TEAM_OPENAI_KEY the daemon found at its
// start, and returns a Codex Builder on plan.
func codexMachine(t *testing.T, s *server) config.Builder {
	t.Helper()
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerOpenAI: {
		"plan": {Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"}, "team": {Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"},
	}}
	if err := config.Save(s.o.Paths, cfg); err != nil {
		t.Fatal(err)
	}
	if s.o.Secrets.Accounts == nil {
		s.o.Secrets.Accounts = map[string]runner.Secret{}
	}
	s.o.Secrets.Accounts["TEAM_OPENAI_KEY"] = codexKey
	return config.Builder{Harness: config.VendorCodex, Account: "plan"}
}

// The pick skips a Codex Builder whose account this machine's config lacks
// on openai, or names of kind chatgpt, which the config's read refuses,
// naming the api_key kind, or of kind subscription, Sign in with ChatGPT,
// with no sign-in recorded, or whose secret serve did not find at its start,
// saying so once a Builder with what to write; a Builder on an api_key account whose key serve holds is picked,
// whether the credentials folder is open or sealed and closed, and handed its
// key alone, for its broker, and no Claude session's login. Run's refusals
// before the claim are run's test of this name.
func TestRunTakesACodexBuilder(t *testing.T) {
	root := t.TempDir()
	p := config.Paths{Root: root}
	writeConfig := func(text string) {
		t.Helper()
		if err := os.MkdirAll(p.ConfigDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p.Config(), []byte("schema_version = 1\n"+text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var logged bytes.Buffer
	folder := credentials.Folder{Dir: filepath.Join(root, "credentials")}
	s := &server{o: Options{Paths: p, Credentials: folder}, log: slog.New(slog.NewTextHandler(&logged, nil))}
	b := config.Builder{Harness: config.VendorCodex, Account: "plan"}
	pick := func(says ...string) handedLogin {
		t.Helper()
		logged.Reset()
		var handed handedLogin
		for range 2 {
			got, ok := s.startable("api", b)
			if ok != (len(says) == 0) {
				t.Errorf("picked %v, want %v", ok, len(says) == 0)
			}
			handed = handedLogin{got.BrokerKey, got.Login, got.LoginVar}
		}
		n := strings.Count(logged.String(), "level=WARN")
		if len(says) == 0 && n != 0 || len(says) != 0 && n != 1 {
			t.Errorf("said %d times, want once %q:\n%s", n, says, logged.String())
		}
		for _, want := range says {
			if !strings.Contains(logged.String(), want) {
				t.Errorf("the pick does not say %q:\n%s", want, logged.String())
			}
		}
		return handed
	}
	writeConfig("[accounts.anthropic.plan]\nkind = \"subscription\"\n")
	pick("does not have on server openai: write [accounts.openai.plan]", `kind = \"api_key\"`)
	writeConfig("[accounts.openai.plan]\nkind = \"chatgpt\"\naccount_id = \"acct-1\"\n")
	pick("the machine's config could not be read", `kind \"chatgpt\", a Codex plan login, is removed`, `kind = \"api_key\"`)
	writeConfig("[accounts.openai.plan]\nkind = \"subscription\"\n")
	pick("the account openai.plan, of kind subscription, Sign in with ChatGPT, and no run starts on it in the background: it has no sign-in recorded: `saasy login chatgpt plan` signs it in")
	if strings.Contains(logged.String(), "login claude") {
		t.Errorf("the pick names a Claude folder's sign-in for a Codex Builder:\n%s", logged.String())
	}
	writeConfig("[accounts.openai.plan]\nkind = \"api_key\"\nsecret = \"TEAM_OPENAI_KEY\"\n")
	pick("names the secret TEAM_OPENAI_KEY, which this daemon did not find at its start")
	s.o.Secrets.Accounts = map[string]runner.Secret{"TEAM_OPENAI_KEY": codexKey, "ANTHROPIC_API_KEY": "sk-ant-api03-another-key-0123"}
	if handed := pick(); handed != (handedLogin{codexKey, "", ""}) {
		t.Errorf("a Codex run is handed %+v", handed)
	}

	// A folder sealed, and no key opened at serve's start: the key was read
	// at the start, and the run needs nothing of the folder.
	tm, work := credentials.TimeMachine, credentials.WorkFactor
	credentials.TimeMachine, credentials.WorkFactor = excludesAll{}, 10
	t.Cleanup(func() { credentials.TimeMachine, credentials.WorkFactor = tm, work })
	sealed := credentials.Folder{Dir: filepath.Join(root, "sealed")}
	if err := sealed.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sealed.Dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sealed.Dir, "secrets", "TEAM_OPENAI_KEY"), []byte(codexKey), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sealed.Encrypt([]byte("a passphrase long enough"), nil); err != nil {
		t.Fatal(err)
	}
	s.o.Credentials = sealed
	if handed := pick(); handed.key != codexKey {
		t.Errorf("a Codex run with the folder sealed and closed is handed %+v", handed)
	}

	// The key the sealed, closed folder alone holds, not found at serve's
	// start: the pick's refusal says the folder holds it, as the run's does;
	// a key found nowhere says nothing of the folder.
	t.Setenv("TEAM_OPENAI_KEY", "")
	t.Setenv("TEAM_OPENAI_KEY_FILE", "")
	var closed run.Secrets
	var sources []run.Source
	if err := closed.AccountsFromEnv([]string{"TEAM_OPENAI_KEY"}, &sources); err != nil {
		t.Fatal(err)
	}
	if err := closed.FromFolder(&sealed, sources, nil); err != nil {
		t.Fatal(err)
	}
	s.o.Secrets = closed
	pick("names the secret TEAM_OPENAI_KEY, which this daemon did not find at its start (the credentials folder holds it sealed, and is closed: started on a terminal, saasy asks for the folder's passphrase and opens it)")
	s.o.Secrets = run.Secrets{}
	pick("names the secret TEAM_OPENAI_KEY, which this daemon did not find at its start: set the variable TEAM_OPENAI_KEY")
}

// handedLogin is what a pick hands a run of its login: the key for its
// broker, and a Claude session's login and its variable.
type handedLogin struct {
	key      runner.Secret
	login    runner.Secret
	loginVar string
}

// serve status gives each openai subscription account one line of its Sign
// in with ChatGPT, from its record in a sealed folder with no key, never a
// value: one signed in, with its renewals and its tokens' readability not
// judged with the folder closed to it, one never signed in, and nothing of
// an api_key account; from the Architect's session one line saying none is
// looked at.
func TestServeStatusSaysEachSignInWithChatGPT(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerOpenAI: {"plan": {Kind: config.AccountSubscription}, "spare": {Kind: config.AccountSubscription}, "keyed": {Kind: config.AccountAPIKey, Secret: "OPENAI_API_KEY"}}}
	tm, work := credentials.TimeMachine, credentials.WorkFactor
	credentials.TimeMachine, credentials.WorkFactor = excludesAll{}, 10
	t.Cleanup(func() { credentials.TimeMachine, credentials.WorkFactor = tm, work })
	folder := credentials.For(p, cfg)
	if err := folder.Make(func(string) {}); err != nil {
		t.Fatal(err)
	}
	if err := folder.Encrypt([]byte("a passphrase long enough"), nil); err != nil {
		t.Fatal(err)
	}
	yes, at := true, time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	rec := credentials.ChatGPTSignIn{ClientID: "oaiapp_1", Subject: "sub-1", Email: "person@example.com", PlanUsage: true, BackgroundUse: &yes, ConsentAt: at, SignedIn: at}
	if err := folder.KeepChatGPT(t.Context(), "plan", rec, credentials.ChatGPTTokens{Access: "access-" + codexKey, Refresh: "refresh-" + codexKey, ID: "id-" + codexKey}); err != nil {
		t.Fatal(err)
	}
	said := chatgptSaid(t.Context(), p, cfg)
	if len(said) != 2 || said[0] != "account openai.plan: signed in 2026-11-18T09:00:00Z as person@example.com (sub-1), plan usage granted, background use consented 2026-11-18T09:00:00Z, not renewed since its sign-in, its next renewal due 2026-11-25T09:00:00Z; its tokens are sealed, and the credentials folder is closed to this command, so whether they open is not judged here: saasy serve started at a terminal opens it, and started with none passes the account's Builders over" || said[1] != "account openai.spare: not signed in, no sign-in recorded; `saasy login chatgpt spare` signs it in" {
		t.Errorf("serve status's sign-ins: %q", said)
	}
	t.Setenv(config.EnvSession, config.SessionArchitect)
	if said := chatgptSaid(t.Context(), p, cfg); len(said) != 1 || !strings.Contains(said[0], "is not looked at from the Architect's session") {
		t.Errorf("from the Architect's session: %q", said)
	}
}
