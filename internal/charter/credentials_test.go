package charter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The Architect's floor opens nothing under the config root but the
// session's folders, and the default credentials folder is none of them,
// holds none, and lies in none, so the floor's whole-root closure holds it
// in both layers. The folder's own rules, a folder named outside the root,
// and a Builder's boundary are the credentials and policy packages' tests of
// this name.
func TestTheCredentialsFolderIsClosedToEverySession(t *testing.T) {
	p := config.Paths{Root: filepath.Join(t.TempDir(), ".saasy")}
	for _, dir := range []string{p.Workspace("town"), p.Studio("town"), p.Architect("town"), p.Charter("town"), p.Records("town"), p.Pulls("town"), p.ConfigDir(), p.Credentials()} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	session, err := SessionFolders(p, "town", nil)
	folders, missing := session.Add, session.Missing
	if err != nil || len(missing) != 0 || len(folders) != 6 {
		t.Fatalf("the session's folders: %v, %v, %v", folders, missing, err)
	}
	for _, dir := range append(folders, p.Workspace("town")) {
		if how := config.RootRelation(dir, p.Credentials()); how != "" {
			t.Errorf("the session's folder %s %s the default credentials folder", dir, how)
		}
	}
}

// charter status warns of a codex Builder's account this machine's config
// lacks, naming the api_key kind and its secret, and of a claudecode
// Builder's account it lacks among its anthropic accounts, one of the name
// on openai alone among them, never of one it serves, a codex Builder's
// api_key account among them, from a terminal or the Architect's session;
// and a charter that writes the machine's credentials_dir or accounts is
// refused.
func TestABuilderNamesItsAccount(t *testing.T) {
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Accounts = config.Accounts{
		config.ServerOpenAI:    {"plan": {Kind: config.AccountAPIKey, Secret: "PLAN_OPENAI_KEY"}, "keyed": {Kind: config.AccountAPIKey, Secret: "OPENAI_API_KEY"}},
		config.ServerAnthropic: {"claude": {Kind: config.AccountAPIKey, Secret: "ANTHROPIC_API_KEY"}},
	}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	// A claudecode Builder names its account too: one this machine serves
	// is not said; one it lacks, or puts on openai, is.
	builders := config.Builders{
		"api":  {Harness: config.VendorCodex, Account: "plan"},
		"web":  {Harness: config.VendorCodex, Account: "team"},
		"keys": {Harness: config.VendorCodex, Account: "keyed"},
		"hall": {Harness: config.VendorClaudeCode, Account: "claude"},
	}
	for _, session := range []string{"", config.SessionArchitect} {
		t.Setenv(config.EnvSession, session)
		said := strings.Join(accountsSaid(p, builders), "\n")
		for _, want := range []string{
			"Builder web names account team, which this machine's config has no [accounts.openai.team] for: write it (kind api_key with its secret, an OpenAI API key",
		} {
			if !strings.Contains(said, want) {
				t.Errorf("charter status does not say %q:\n%s", want, said)
			}
		}
		if strings.Contains(said, "hall") || strings.Contains(said, "keys") || strings.Contains(said, "Builder api") || strings.Contains(said, "saasy login codex") || strings.Contains(said, "chatgpt") {
			t.Errorf("an account this machine serves is said, or a plan login asked for:\n%s", said)
		}
	}
	t.Setenv(config.EnvSession, "")
	other := config.Builders{"desk": {Harness: config.VendorClaudeCode, Account: "plan"}, "gone": {Harness: config.VendorClaudeCode, Account: "spare"}}
	said := strings.Join(accountsSaid(p, other), "\n")
	for _, want := range []string{"Builder desk names account plan, which this machine's config has no [accounts.anthropic.plan] for", `Builder gone names account spare, which this machine's config has no [accounts.anthropic.spare] for: write it (kind api_key with its secret, or kind subscription, which names none, then ` + "`saasy login claude spare`)"} {
		if !strings.Contains(said, want) {
			t.Errorf("charter status does not say %q:\n%s", want, said)
		}
	}
	for _, key := range []string{`credentials_dir = "/srv/creds"`, "[accounts.plan]\nkind = \"chatgpt\"", "[accounts.openai.plan]\nkind = \"chatgpt\"", "[prices.\"gpt-6-astra\"]\ninput = 10"} {
		if _, err := Parse([]byte(testutil.CharterHead("tw") + key + "\n")); err == nil || !strings.Contains(err.Error(), "a fact about one machine") {
			t.Errorf("%s in a charter: %v", key, err)
		}
	}
	if encoded, err := (&Contents{SchemaVersion: SchemaVersion, TicketPrefix: "tw"}).Encode(); err != nil || !strings.Contains(string(encoded), "account = \"plan\"             # required: each machine's\n#                                # [accounts.<server>.<name>] says which login") {
		t.Errorf("charter.toml's header does not name account: %v", err)
	}
}

// charter status names each Builder's account and its kind in this
// machine's config, and warns of a subscription account that needs a
// sign-in, once for the Builders that share it, on the clock it is given:
// with no sign-in recorded, with one that does not read, said with why, and
// from 25 days after the last, naming the command, and not before; from the
// Architect's session, whose floor closes the logins folder, it says it does
// not look.
func TestCharterStatusSaysASubscriptionAccountsSignIn(t *testing.T) {
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}, "key": {Kind: config.AccountAPIKey, Secret: "ANTHROPIC_API_KEY"}}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	folder, err := credentials.MakeLoginFolder(p, "plan")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, ".credentials.json"), nil, 0); err != nil {
		t.Fatal(err)
	}
	builders := config.Builders{"hall": {Harness: config.VendorClaudeCode, Account: "plan"}, "desk": {Harness: config.VendorClaudeCode, Account: "plan"}, "api": {Harness: config.VendorClaudeCode, Account: "key"}, "gone": {Harness: config.VendorClaudeCode, Account: "spare"}}
	signed := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	defer func(was func() time.Time) { signInNow = was }(signInNow)
	at := func(when time.Time) string {
		signInNow = func() time.Time { return when }
		return strings.Join(accountsSaid(p, builders), "\n")
	}
	if said := at(signed); strings.Count(said, "needs a sign-in") != 1 || !strings.Contains(said, "Builder desk's account anthropic.plan needs a sign-in: no sign-in recorded") || !strings.Contains(said, "`saasy login claude plan`") {
		t.Errorf("with no sign-in recorded:\n%s", said)
	}
	if err := credentials.RecordSignIn(p, "plan", signed); err != nil {
		t.Fatal(err)
	}
	if said := at(signed.Add(credentials.SignInDue - time.Minute)); strings.Contains(said, "needs a sign-in") {
		t.Errorf("before 25 days:\n%s", said)
	}
	if said := at(signed.Add(credentials.SignInDue)); !strings.Contains(said, "account anthropic.plan needs a sign-in: it was last signed in 2026-11-01T08:00:00Z") || !strings.Contains(said, "`saasy login claude plan`") {
		t.Errorf("at 25 days:\n%s", said)
	}
	for form := range testutil.UnreadTimeFiles(t, p.SignedIn("plan")) {
		if said := at(signed); !strings.Contains(said, "Builder desk's account anthropic.plan needs a sign-in: its recorded sign-in could not be read (the sign-in time "+p.SignedIn("plan")) {
			t.Errorf("a time file %s:\n%s", form, said)
		}
	}
	kinds := accountsOf(p, builders)
	a := config.ServerAnthropic
	want := []BuilderAccount{{"api", a, "key", config.AccountAPIKey}, {"desk", a, "plan", config.AccountSubscription}, {"gone", a, "spare", ""}, {"hall", a, "plan", config.AccountSubscription}}
	if len(kinds) != len(want) {
		t.Fatalf("the Builders' accounts: %+v", kinds)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Errorf("the Builders' accounts: %+v, want %+v", kinds, want)
		}
	}
	var out strings.Builder
	printStatus(&out, cli.Palette{}, Status{TicketPrefix: "tw", Builders: builders.Names(), BuilderAccounts: kinds})
	for _, line := range []string{"account  hall: account anthropic.plan, subscription\n", "account  api: account anthropic.key, api_key\n", "account  gone: account anthropic.spare, not in this machine's config\n"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("charter status does not say %q:\n%s", line, out.String())
		}
	}
	t.Setenv(config.EnvSession, config.SessionArchitect)
	if said := at(signed.Add(credentials.SignInDue)); !strings.Contains(said, "Builder desk's account anthropic.plan: whether its login needs a sign-in is not looked at from the Architect's session, to which the logins folder is closed") || strings.Contains(said, "needs a sign-in:") {
		t.Errorf("from the Architect's session:\n%s", said)
	}
}

// charter status names a Claude Builder's account and a Codex Builder's of
// one name each on its own server, and warns of each apart: the sign-in of
// anthropic.personal, and nothing of openai.personal, an api_key account. It
// warns of
// each Claude login of the layout before logins/claude/ left in logins/, a
// folder holding Claude Code's own files, logins/claude/ itself among them,
// with how to clear it and its login on claude.ai, and a file of the times or
// the lock with how to remove it, and moves none of them.
func TestCharterStatusKeepsAccountsOfOneNameApart(t *testing.T) {
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"personal": {Kind: config.AccountSubscription}}, config.ServerOpenAI: {"personal": {Kind: config.AccountAPIKey, Secret: "OPENAI_API_KEY"}}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	builders := config.Builders{"hall": {Harness: config.VendorClaudeCode, Account: "personal"}, "api": {Harness: config.VendorCodex, Account: "personal"}}
	if kinds := accountsOf(p, builders); len(kinds) != 2 || kinds[0] != (BuilderAccount{"api", config.ServerOpenAI, "personal", config.AccountAPIKey}) || kinds[1] != (BuilderAccount{"hall", config.ServerAnthropic, "personal", config.AccountSubscription}) {
		t.Errorf("the Builders' accounts: %+v", kinds)
	}
	said := strings.Join(accountsSaid(p, builders), "\n")
	if !strings.Contains(said, "Builder hall's account anthropic.personal needs a sign-in") || strings.Contains(said, "Builder api") || strings.Count(said, "\n") != 0 {
		t.Errorf("the two accounts' warnings:\n%s", said)
	}

	old := []string{filepath.Join(p.Logins(), "claude"), filepath.Join(p.Logins(), "personal"), filepath.Join(p.Logins(), "claude.signed-in")}
	for _, dir := range old[:2] {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{filepath.Join(old[0], ".credentials.json"), filepath.Join(old[1], ".claude.json"), old[2]} {
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	said = strings.Join(accountsSaid(p, builders), "\n")
	for _, want := range []string{
		old[0] + " is a Claude account's folder of the layout before this saasy's", "(`rm -r " + old[0] + "`)",
		old[1] + " is a Claude account's folder", "(`rm -r " + old[1] + "`), and remove its login on claude.ai (Settings > Account, \"Where you're logged in\"), since a login left in it stays live at Anthropic until it is signed out",
		old[2] + " is a Claude account's sign-in time, sign-out time, or lock of the layout before this saasy's", "remove it (`rm " + old[2] + "`)",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("charter status does not say %q:\n%s", want, said)
		}
	}
	for _, path := range old {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s was moved: %v", path, err)
		}
	}
}

// excludesAll is a Time Machine that excludes every folder.
type excludesAll struct{}

func (excludesAll) Excluded(context.Context, string) (bool, error) { return true, nil }
func (excludesAll) Exclude(string) error                           { return nil }

// charter status says of a Codex Builder on an openai account of kind
// subscription, Sign in with ChatGPT, whether its sign-in's one reader admits
// it to the background, as the lists say it: not signed in, consent refused,
// its tokens sealed and the folder closed to this command, each with its way
// out, and nothing where it is admitted; from the Architect's session that it
// is not looked at; and never looks at a Claude account's folder of the name
// for it: the sign-in warning is the Claude Builder's alone.
func TestCharterStatusSaysWhetherSignInWithChatGPTLetsABuilderRun(t *testing.T) {
	tm, work := credentials.TimeMachine, credentials.WorkFactor
	credentials.TimeMachine, credentials.WorkFactor = excludesAll{}, 10
	t.Cleanup(func() { credentials.TimeMachine, credentials.WorkFactor = tm, work })
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"personal": {Kind: config.AccountSubscription}}, config.ServerOpenAI: {"personal": {Kind: config.AccountSubscription}}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	builders := config.Builders{"hall": {Harness: config.VendorClaudeCode, Account: "personal"}, "api": {Harness: config.VendorCodex, Account: "personal"}}
	folder := credentials.For(p, cfg)
	yes, no, at := true, false, time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	keep := func(consent *bool) {
		t.Helper()
		rec := credentials.ChatGPTSignIn{ClientID: "oaiapp_1", Subject: "sub-1", PlanUsage: true, BackgroundUse: consent, ConsentAt: at, SignedIn: at}
		if err := folder.KeepChatGPT(t.Context(), "personal", rec, credentials.ChatGPTTokens{Access: "a", Refresh: "r", ID: "i"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		what, session string
		ready         func()
		says          string
	}{
		{"not signed in", "", func() {
			if err := folder.Make(func(string) {}); err != nil {
				t.Fatal(err)
			}
		}, "Builder api's account openai.personal, Sign in with ChatGPT: not signed in, no sign-in recorded; `saasy login chatgpt personal` signs it in"},
		{"from the Architect's session", config.SessionArchitect, nil, "Builder api's account openai.personal: whether its Sign in with ChatGPT lets it run is not looked at from the Architect's session"},
		{"consent refused", "", func() { keep(&no) }, "no Builder runs on it in the background: background use was refused at its sign-in: `saasy login chatgpt personal` signs it in again"},
		{"admitted", "", func() { keep(&yes) }, ""},
		{"sealed and closed", "", func() {
			if err := folder.Encrypt([]byte("a passphrase long enough"), nil); err != nil {
				t.Fatal(err)
			}
		}, "its tokens are sealed, and the credentials folder is closed to this command, so whether they open is not judged here"},
	} {
		t.Setenv(config.EnvSession, c.session)
		if c.ready != nil {
			c.ready()
		}
		said := strings.Join(accountsSaid(p, builders), "\n")
		if c.says == "" && strings.Contains(said, "Builder api") || c.says != "" && !strings.Contains(said, c.says) || strings.Contains(said, "Builder api's account anthropic") || strings.Count(said, "Builder hall") != 1 {
			t.Errorf("%s: the Builders' accounts:\n%s", c.what, said)
		}
	}
}

// The charter's check takes a claudecode Builder's account, and refuses a
// Builder of either harness that names none, saying each machine's config
// maps it; whether an account is on the harness's server is each machine's,
// said by status (TestABuilderNamesItsAccount) and refused at the pick and
// before the claim (the daemon's and run's tests of this name).
func TestAClaudeBuilderNamesItsAccount(t *testing.T) {
	if c, err := Parse([]byte(head + "\n" + apiBuilder)); err != nil || c.Builders["api"].Account != "claude" {
		t.Errorf("a claudecode Builder that names its account: %+v, %v", c, err)
	}
	for harness, extra := range map[string]string{"claudecode": "", "codex": ""} {
		text := strings.NewReplacer(`account = "claude"`+"\n", extra, `harness = "claudecode"`, `harness = "`+harness+`"`, `model = "claude-sonnet-5-5"`, `model = "m"`).Replace(apiBuilder)
		_, err := Parse([]byte(head + "\n" + text))
		if err == nil || !strings.Contains(err.Error(), `builder "api"`) || !strings.Contains(err.Error(), "a Builder names its account") || !strings.Contains(err.Error(), "each machine's config maps") {
			t.Errorf("a %s Builder with no account: %v", harness, err)
		}
	}
}
