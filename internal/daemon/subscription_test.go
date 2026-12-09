package daemon

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The pick skips a Claude Builder on a subscription account whose folder, or
// whose login file in it, is not there, naming the folder, said once; one
// whose folder holds its login file, looked at and never read, is picked and
// handed no login. A run on such an account that the server refused holds the
// account, its reason naming the folder: a refused login, held as a refused
// login until a sign-in after the refusal (TestARefusedLoginIsHeldUntilTheNextSignIn),
// saying to sign it in again inside the sandbox runtime, a login of an
// organization that may not use Claude Code, held so too, to sign it in as a
// member of one that may, and, until the daemon starts again, an account
// refused for another cause to mend it with the vendor, and a folder found
// holding what it must not to take that out, neither of the last two saying
// to sign in. The run's half is run's test of this name.
func TestASubscriptionAccountsRunHoldsNoLogin(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	s.o.Secrets = run.Secrets{Accounts: map[string]runner.Secret{"TEAM_KEY": "another-accounts-secret-0123"}, GitHub: "github-token-of-twenty-chars"}
	b := config.Builder{Harness: config.VendorClaudeCode, Account: "plan"}
	folder := p.Login("plan")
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
		if n := strings.Count(said, "level=WARN"); says != "" && (n != 1 || !strings.Contains(said, says) || !strings.Contains(said, folder)) || says == "" && n != 0 {
			t.Errorf("said %d times, want once %q:\n%s", n, says, said)
		}
		return got
	}
	pick("which is not a folder there")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	pick("holds no .credentials.json")
	login := filepath.Join(folder, ".credentials.json")
	if err := os.WriteFile(login, nil, 0); err != nil {
		t.Fatal(err)
	}
	if given := pick(""); given.Login != "" || given.LoginVar != "" || given.Accounts != nil || given.GitHub != s.o.Secrets.GitHub {
		t.Errorf("the child is handed %q in %q, accounts %v", given.Login.Reveal(), given.LoginVar, given.Accounts)
	}

	for _, c := range []struct{ apiError, kind, says, not string }{
		{"authentication_failed", HoldRefusedLogin, "sign the folder in again with Claude Code's own sign-in inside the sandbox runtime", "take out"},
		{"oauth_org_not_allowed", HoldRefusedLogin, "sign the folder in again as a member of an organization that may, with Claude Code's own sign-in inside the sandbox runtime", "mend the account with the vendor"},
		{"billing_error", HoldRefused, "mend the account with the vendor", "sign the folder in"},
		{runner.LoginFolderError, HoldRefused, "take out what is not Claude Code's", "sign the folder in"},
	} {
		s, _, _ := daemonOver(t, p, svc)
		s.weigh(vendorRecord(run.StageSession, onAccount("plan"), func(r *ticket.RunRecord) {
			r.Outcome, r.SessionEnd, r.APIError = "success", ticket.SessionServer, c.apiError
		}))
		held, _ := s.holds.inForce()
		if len(held) != 1 || held[0].Account != "plan" || held[0].Kind != c.kind || !held[0].Until.IsZero() || !strings.Contains(held[0].Reason, folder) || !strings.Contains(held[0].Reason, c.says) || strings.Contains(held[0].Reason, c.not) {
			t.Errorf("%s: held %+v", c.apiError, held)
		}
	}
}

// The pick passes over a Builder whose subscription account's lock a sign-in
// or a removal holds, said once however many ticks pass, so that no run is
// started to be refused; a run on the account, sharing the lock, does not
// stop it, and the pick takes the Builder again once the sign-in has ended.
// The run's own refusal before its claim is run's TestARefusedRunClaimsNothing.
func TestThePickPassesOverAnAccountASignInHolds(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Login("plan"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Login("plan"), ".credentials.json"), nil, 0); err != nil {
		t.Fatal(err)
	}
	b := config.Builder{Harness: config.VendorClaudeCode, Account: "plan"}
	signIn, err := credentials.LockAccount(p, "plan")
	if err != nil {
		t.Fatal(err)
	}
	before := len(logged.String())
	for range 3 {
		if _, ok := s.startable("api", b); ok {
			t.Error("picked while a sign-in of its account holds the lock")
		}
	}
	if n := strings.Count(logged.String()[before:], "a sign-in or a removal of its account plan is going on this machine (`saasy login claude plan`), which holds the account's lock"); n != 1 {
		t.Errorf("said %d times over three ticks:\n%s", n, logged.String()[before:])
	}
	signIn()
	run, err := credentials.ShareAccount(p, "plan")
	if err != nil {
		t.Fatal(err)
	}
	defer run()
	if _, ok := s.startable("api", b); !ok {
		t.Errorf("not picked once the sign-in ended, a run on the account going:\n%s", logged.String()[before:])
	}
}

// On a subscription account, a refused login and a login of an organization
// that may not use Claude Code hold the account as a refused login, said as
// an error naming `saasy login claude` and the refusal's time, the run's
// end: not lifted by a session's answer, nor by a sign-in recorded before the
// refusal or in its second, and lifted at the next pick, with no restart,
// once one after it is recorded. The folder's finding, an account refused
// for its billing, and the folder's finding beside the vendor's refused login,
// read first, hold until a restart whatever sign-in is recorded. With no
// config to read, the record's kind gives the folder's advice, naming no
// secret.
func TestARefusedLoginIsHeldUntilTheNextSignIn(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.ClaudeLogins(), 0o700); err != nil {
		t.Fatal(err)
	}
	refused := func(apiError string, folder bool, ended time.Time) *ticket.RunRecord {
		return vendorRecord(run.StageSession, onAccount("plan"), func(r *ticket.RunRecord) {
			r.Outcome, r.SessionEnd, r.APIError, r.LoginFolder, r.EndedAt = "success", ticket.SessionServer, apiError, folder, &ended
		})
	}
	signIn := func(at time.Time) {
		t.Helper()
		if err := credentials.RecordSignIn(p, "plan", at); err != nil {
			t.Fatal(err)
		}
	}
	for _, apiError := range []string{"authentication_failed", "oauth_org_not_allowed"} {
		os.Remove(p.SignedIn("plan"))
		s, clk, logged := daemonOver(t, p, svc)
		ended := clk.Now().Add(-time.Minute).Truncate(time.Second)
		s.weigh(refused(apiError, false, ended))
		held, _ := s.holds.inForce()
		if len(held) != 1 || held[0].Kind != HoldRefusedLogin || !held[0].RefusedAt.Equal(ended) || !strings.Contains(held[0].Reason, "`saasy login claude plan`") || !strings.Contains(held[0].Reason, "until a sign-in after "+ended.Format(time.RFC3339)) || !strings.Contains(logged.String(), "level=ERROR") {
			t.Fatalf("%s: held %+v\n%s", apiError, held, logged.String())
		}
		s.weigh(vendorRecord("", onAccount("plan"), func(r *ticket.RunRecord) { r.Outcome = "success" }))
		for _, at := range []time.Time{ended.Add(-time.Hour), ended} {
			signIn(at)
			if !s.heldFor(config.ServerAnthropic, "plan") {
				t.Errorf("%s: lifted by an answer, or by a sign-in at %s, before or in the refusal's second", apiError, at)
			}
		}
		for form := range testutil.UnreadTimeFiles(t, p.SignedIn("plan")) {
			if !s.heldFor(config.ServerAnthropic, "plan") {
				t.Errorf("%s: lifted by a time file %s", apiError, form)
			}
		}
		signIn(ended.Add(time.Second))
		if s.heldFor(config.ServerAnthropic, "plan") || !strings.Contains(logged.String(), "a sign-in after the refusal is recorded") {
			t.Errorf("%s: still held after a later sign-in:\n%s", apiError, logged.String())
		}
	}

	for name, rec := range map[string]*ticket.RunRecord{
		"the folder's finding":                        refused(runner.LoginFolderError, true, time.Time{}),
		"an account refused for its billing":          refused("billing_error", false, time.Time{}),
		"the folder's finding beside a refused login": refused("authentication_failed", true, time.Time{}),
	} {
		s, clk, _ := daemonOver(t, p, svc)
		s.weigh(rec)
		signIn(clk.Now().Add(time.Hour))
		if held, _ := s.holds.inForce(); !s.heldFor(config.ServerAnthropic, "plan") || len(held) != 1 || held[0].Kind != HoldRefused || !untilRestart(&held[0]) {
			t.Errorf("%s: held %+v", name, held)
		}
	}

	// Two refused logins whose runs end out of order: the later refusal's
	// stands; and a usage window rejected after it does not shorten it.
	if err := os.Remove(p.SignedIn("plan")); err != nil {
		t.Fatal(err)
	}
	s, clk, _ := daemonOver(t, p, svc)
	later := clk.Now().Add(-time.Minute).Truncate(time.Second)
	s.weigh(refused("authentication_failed", false, later))
	s.weigh(refused("oauth_org_not_allowed", false, later.Add(-time.Hour)))
	s.weigh(vendorRecord(run.StageSession, limited, rejected(clk.Now().Add(3*time.Hour)), onAccount("plan")))
	if held, _ := s.holds.inForce(); len(held) != 1 || held[0].Kind != HoldRefusedLogin || !held[0].RefusedAt.Equal(later) || !strings.Contains(held[0].Reason, "(authentication_failed)") {
		t.Errorf("two refused logins out of order, then a window: held %+v", held)
	}

	unread, unreadSvc := recordsWithoutGit(t)
	s, _, _ = daemonOver(t, unread, unreadSvc)
	rec := refused("authentication_failed", false, time.Time{})
	rec.Account.Kind = config.AccountSubscription
	s.weigh(rec)
	if held, _ := s.holds.inForce(); len(held) != 1 || held[0].Kind != HoldRefusedLogin || !strings.Contains(held[0].Reason, unread.Login("plan")) || strings.Contains(held[0].Reason, "secret") {
		t.Errorf("with no config to read: held %+v", held)
	}
}

// A hold is made longer and never shorter: a refused login's, which a
// sign-in lifts, over a usage window's and not under it; of two refused
// logins the later refusal's, whichever is weighed first; and one that only a
// restart lifts over a refused login's and not under it.
func TestARefusedLoginsHoldIsOnlyMadeLonger(t *testing.T) {
	at := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	window := &Hold{Kind: HoldWindow, Until: at.Add(48 * time.Hour)}
	early, late := &Hold{Kind: HoldRefusedLogin, RefusedAt: at}, &Hold{Kind: HoldRefusedLogin, RefusedAt: at.Add(time.Hour)}
	restart := &Hold{Kind: HoldRefused}
	for _, c := range []struct {
		name      string
		hold, was *Hold
		want      bool
	}{
		{"a refused login over a usage window", early, window, true},
		{"a usage window over a refused login", window, early, false},
		{"a later refusal over an earlier", late, early, true},
		{"an earlier refusal over a later", early, late, false},
		{"a refused login over a hold until a restart", late, restart, false},
		{"a hold until a restart over a refused login", restart, late, true},
	} {
		if got := longer(c.hold, c.was); got != c.want {
			t.Errorf("%s: longer is %v", c.name, got)
		}
	}
}

// serve status says how each hold is released: a refused login's by a
// sign-in after its refusal, the time in UTC as the hold's reason says it,
// naming the command; a refused account's and a
// folder's finding by a restart; one with an end by its time; and one with
// no end of a kind this saasy does not make, a dead login's that a daemon
// before it wrote, by a restart too, never by a new login.
func TestServeStatusSaysEachHoldsRelease(t *testing.T) {
	refusedAt := time.Date(2026, 11, 14, 9, 30, 0, 0, time.UTC)
	until := refusedAt.Add(time.Hour)
	var out bytes.Buffer
	printHolds(&out, cli.Palette{}, ServeStatus{HoldsInForce: true, Holds: []Hold{
		{Server: config.ServerAnthropic, Account: "plan", Kind: HoldRefusedLogin, RefusedAt: refusedAt},
		{Server: config.ServerAnthropic, Account: "team", Kind: HoldRefused},
		{Server: config.ServerOpenAI, Account: "codex", Kind: "dead_login"},
		{Server: config.ServerAnthropic, Account: "spare", Kind: HoldWindow, Until: until},
	}})
	for _, want := range []string{
		"account plan: refused_login, until a sign-in after 2026-11-14T09:30:00Z (`saasy login claude plan`)",
		"account team: refused, until saasy serve is started again",
		"account codex: dead_login, until saasy serve is started again",
		"account spare: usage_window, until 2026-11-14T10:30:00Z",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("serve status does not say %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "new login") {
		t.Errorf("serve status names a new login:\n%s", out.String())
	}
}

// serve status warns of each subscription account that needs a sign-in, on
// the clock it is given, by its server and its name, an openai account of its
// name said of nowhere: from 25 days after the recorded sign-in, with none
// recorded, and with one that does not read, said with why, naming the
// command; before 25 days, nothing; of each Claude login of the layout
// before logins/claude/, a folder and a file, with how to clear it, moving
// neither; and from the Architect's session, that it does not look.
func TestServeStatusWarnsOfASignInDue(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}, "key": {Kind: config.AccountAPIKey, Secret: "ANTHROPIC_API_KEY"}}, config.ServerOpenAI: {"plan": {Kind: config.AccountAPIKey, Secret: "OPENAI_API_KEY"}}}
	folder, err := credentials.MakeLoginFolder(p, "plan")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, ".credentials.json"), nil, 0); err != nil {
		t.Fatal(err)
	}
	signed := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	if said := signInsSaid(p, cfg, signed); len(said) != 1 || !strings.Contains(said[0], "account anthropic.plan needs a sign-in: no sign-in recorded") || !strings.Contains(said[0], "`saasy login claude plan`") {
		t.Errorf("with no sign-in recorded: %q", said)
	}
	if err := credentials.RecordSignIn(p, "plan", signed); err != nil {
		t.Fatal(err)
	}
	if said := signInsSaid(p, cfg, signed.Add(credentials.SignInDue-time.Second)); len(said) != 0 {
		t.Errorf("before 25 days: %q", said)
	}
	if said := signInsSaid(p, cfg, signed.Add(credentials.SignInDue)); len(said) != 1 || !strings.Contains(said[0], "account anthropic.plan needs a sign-in: it was last signed in 2026-11-01T12:00:00Z") || !strings.Contains(said[0], "`saasy login claude plan`") {
		t.Errorf("at 25 days: %q", said)
	}
	for form := range testutil.UnreadTimeFiles(t, p.SignedIn("plan")) {
		if said := signInsSaid(p, cfg, signed); len(said) != 1 || !strings.Contains(said[0], "account anthropic.plan needs a sign-in: its recorded sign-in could not be read (the sign-in time "+p.SignedIn("plan")) {
			t.Errorf("a time file %s: %q", form, said)
		}
	}
	old, file := filepath.Join(p.Logins(), "plan"), filepath.Join(p.Logins(), "plan.signed-out")
	if err := os.Mkdir(old, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(old, ".credentials.json"), file} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if said := strings.Join(signInsSaid(p, cfg, signed.Add(time.Hour)), "\n"); !strings.Contains(said, old+" is a Claude account's folder of the layout before this saasy's") || !strings.Contains(said, "(`rm -r "+old+"`), and remove its login on claude.ai") || !strings.Contains(said, "remove it (`rm "+file+"`)") {
		t.Errorf("a login of the layout before: %q", said)
	}
	if _, err := os.Lstat(filepath.Join(old, ".credentials.json")); err != nil {
		t.Errorf("the folder of the layout before was moved: %v", err)
	}
	t.Setenv(config.EnvSession, config.SessionArchitect)
	if said := signInsSaid(p, cfg, signed); len(said) != 1 || !strings.Contains(said[0], "is not looked at from the Architect's session") {
		t.Errorf("from the Architect's session: %q", said)
	}
}

// A subscription account's folder found holding what Claude Code does not
// write there holds the account whatever else ended the run and whatever its
// record's status: a declaration or a cap that blocked the ticket, a shadow's
// end, a launch its proofs ended, and a run the time limit stopped. Where the
// config cannot be read for the folder's path, the hold says the account's
// folder by those words. The run's half is run's test of this name, the
// launcher's claudecode's tests of the account's folder.
func TestAnAccountsFolderErrorHoldsTheAccountWhateverEndedTheRun(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	cfg := config.Default()
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"plan": {Kind: config.AccountSubscription}}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	blocked := func(end, outcome string) func(r *ticket.RunRecord) {
		return func(r *ticket.RunRecord) { r.Status, r.SessionEnd, r.Outcome = ticket.StatusBlocked, end, outcome }
	}
	for name, rec := range map[string]*ticket.RunRecord{
		"a declaration":     vendorRecord("", blocked(ticket.SessionDeclared, "success")),
		"a cap":             vendorRecord("", blocked(ticket.SessionCap, "error_max_turns")),
		"a shadow's end":    vendorRecord("", blocked(ticket.SessionDeclared, "success"), func(r *ticket.RunRecord) { r.Attempt = ticket.AttemptShadow }),
		"a launch's proofs": vendorRecord(run.StageLaunch),
		"the run's time limit": vendorRecord(run.StageSession, func(r *ticket.RunRecord) {
			r.SessionEnd, r.Failure.Cause = ticket.SessionTimeLimit, ticket.CauseTimeLimit
		}),
	} {
		onAccount("plan")(rec)
		rec.APIError = runner.LoginFolderError
		s, _, _ := daemonOver(t, p, svc)
		s.weigh(rec)
		held, _ := s.holds.inForce()
		if len(held) != 1 || held[0].Account != "plan" || held[0].Kind != HoldRefused || !held[0].Until.IsZero() || !strings.Contains(held[0].Reason, p.Login("plan")) {
			t.Errorf("%s: held %+v", name, held)
		}
	}

	unread, unreadSvc := recordsWithoutGit(t)
	s, _, _ := daemonOver(t, unread, unreadSvc)
	rec := vendorRecord(run.StageSession, onAccount("plan"))
	rec.APIError = runner.LoginFolderError
	s.weigh(rec)
	if held, _ := s.holds.inForce(); len(held) != 1 || held[0].Account != "plan" || !strings.Contains(held[0].Reason, "saasy found the account's folder holding what Claude Code does not write there") {
		t.Errorf("with no config to read: held %+v", held)
	}
}
