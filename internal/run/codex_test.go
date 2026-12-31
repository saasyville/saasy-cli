package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// Before the claim a Codex Builder is refused, naming what to do, for an
// account the config does not have, one of kind chatgpt, naming the api_key
// kind and its secret, one of kind subscription, Sign in with ChatGPT, with no
// sign-in recorded, naming `saasy login chatgpt`, a key set nowhere, naming
// its secret, a Claude session's login handed on the pipe, and the pinned
// Codex not at its digest;
// a hand run's key is its account's secret, as the start found it by its
// name, and a run the daemon started keeps the key its pipe handed it, the
// run's BrokerKey either way; and the launcher is Codex's. The daemon's pick
// is the daemon's test of this name.
func TestRunTakesACodexBuilder(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	builder := config.Builder{Harness: config.VendorCodex, Account: "keyed"}
	launcher := &fakeLauncher{}
	const key, piped = "sk-proj-the-accounts-key-0123456789", "sk-proj-the-piped-key-0123456789"
	driver := func(edit func(*Driver)) *Driver {
		d := &Driver{
			Paths:   config.Paths{Root: filepath.Join(base, ".saasy")},
			Config:  &config.Config{Accounts: config.Accounts{config.ServerOpenAI: {"keyed": {Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"}}}},
			Secrets: Secrets{Accounts: map[string]runner.Secret{"TEAM_OPENAI_KEY": key}},
			Codex:   launcher,
		}
		if edit != nil {
			edit(d)
		}
		return d
	}
	for name, c := range map[string]struct {
		edit func(*Driver)
		says []string
		key  string
	}{
		"no account": {func(d *Driver) { d.Config.Accounts = nil }, []string{"does not have on server openai: write [accounts.openai.keyed]", `kind = "api_key"`, `secret = "<NAME>"`}, ""},
		"its name on anthropic alone": {func(d *Driver) {
			d.Config.Accounts = config.Accounts{config.ServerAnthropic: {"keyed": {Kind: config.AccountSubscription}}}
		}, []string{"does not have on server openai: write [accounts.openai.keyed]"}, ""},
		"a chatgpt account": {func(d *Driver) {
			d.Config.Accounts[config.ServerOpenAI]["keyed"] = config.Account{Kind: config.AccountChatGPT}
		}, []string{"of kind chatgpt in [accounts.openai.keyed], which an openai account is not", `kind = "api_key"`, `secret = "<NAME>"`}, ""},
		"a Sign in with ChatGPT account": {func(d *Driver) {
			d.Config.Accounts[config.ServerOpenAI]["keyed"] = config.Account{Kind: config.AccountSubscription}
		}, []string{"the account openai.keyed, of kind subscription, Sign in with ChatGPT, and no run starts on it in the background: it has no sign-in recorded: `saasy login chatgpt keyed` signs it in"}, ""},
		"its key set nowhere": {func(d *Driver) { d.Secrets.Accounts = nil }, []string{"names the secret TEAM_OPENAI_KEY, which is not set", "secrets/TEAM_OPENAI_KEY"}, ""},
		"a Claude session's login on the pipe": {func(d *Driver) {
			d.Secrets = Secrets{Login: "sk-ant-api03-a-claude-key", LoginVar: EnvAPIKey}
		}, []string{"a Claude session's login as ANTHROPIC_API_KEY"}, ""},
		"the pin's Codex gone": {func(d *Driver) {
			d.Pin = &config.Pin{Codex: &config.PinnedTool{Version: "0.164.0", Path: "/nowhere/codex"}}
		}, []string{"the pinned Codex"}, ""},
		"no pin's Codex":   {func(d *Driver) { d.Pin = &config.Pin{} }, []string{"the pin names no Codex"}, ""},
		"a hand run":       {nil, nil, key},
		"the daemon's run": {func(d *Driver) { d.Secrets, d.Unattended = Secrets{BrokerKey: piped}, true }, nil, piped},
	} {
		d := driver(c.edit)
		err := d.codexRun(t.Context(), "api", builder)
		if c.says == nil {
			if err != nil || d.Launcher != launcher || d.Secrets.BrokerKey.Reveal() != c.key {
				t.Errorf("%s: %v, launcher %v, the run's key the one wanted: %v", name, err, d.Launcher, d.Secrets.BrokerKey.Reveal() == c.key)
			}
			continue
		}
		for _, says := range c.says {
			if err == nil || !strings.Contains(err.Error(), says) || d.Launcher != nil || d.Secrets.BrokerKey != "" {
				t.Errorf("%s: %v, want it refused saying %q", name, err, says)
			}
		}
	}
}

// A Codex Builder's run on a pin that names no Codex is refused before its
// claim, naming the Codex to install and `saasy pin set`, and asks for no restart
// of the daemon, since its next run reads the pin anew, as it is for an older
// pinned Codex; it is given no launcher.
func TestACodexBuildersRunOnAPinWithNoCodexNamesTheInstallAndNoRestart(t *testing.T) {
	t.Parallel()
	d := &Driver{
		Paths: config.Paths{Root: filepath.Join(t.TempDir(), ".saasy")}, Pin: &config.Pin{}, Codex: &fakeLauncher{},
		Config:  &config.Config{Accounts: config.Accounts{config.ServerOpenAI: {"keyed": {Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"}}}},
		Secrets: Secrets{Accounts: map[string]runner.Secret{"TEAM_OPENAI_KEY": "sk-proj-the-accounts-key-0123456789"}},
	}
	err := d.codexRun(t.Context(), "api", config.Builder{Harness: config.VendorCodex, Account: "keyed"})
	for _, says := range []string{"the pin names no Codex", "install Codex " + pin.TestedCodex + " from Homebrew's cask, " + pin.CodexInstall, "run `saasy pin set`"} {
		if err == nil || !strings.Contains(err.Error(), says) || strings.Contains(err.Error(), "restart") || d.Launcher != nil {
			t.Errorf("a Codex Builder's run on a pin with no Codex: %v, want it refused saying %q", err, says)
		}
	}
}

// pinnedCodexAt is a pin whose Codex is at version, its package in p's tools
// folder where `saasy pin set` keeps one, at the pin's digest, as an earlier
// saasy may have pinned it: pin.VerifyCodex passes it.
func pinnedCodexAt(t *testing.T, p config.Paths, version string) *config.PinnedTool {
	t.Helper()
	codex := p.PinnedCodex(version)
	pkg := filepath.Dir(filepath.Dir(codex))
	for name, text := range map[string]string{"codex-package.json": "{}\n", "bin/codex": "#!/bin/sh\n", "bin/codex-code-mode-host": "#!/bin/sh\n"} {
		path := filepath.Join(pkg, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := pin.HashTree(pkg)
	if err != nil {
		t.Fatal(err)
	}
	return &config.PinnedTool{Version: version, Path: codex, SHA256: sum}
}

// A Codex Builder's run on a pin whose Codex is older than the tested one,
// every file of its package what it was, is refused before its claim, naming
// the pinned and tested versions, the Codex to install, and `saasy pin set`, with
// no restart of the daemon, and given no launcher; one on the tested Codex or a
// newer one goes on. A run, a shadow, and a Claude Builder's run on such a
// pin are TestAnOlderPinnedCodexStopsCodexRunsAlone's.
func TestAnOlderPinnedCodexRefusesACodexBuildersRun(t *testing.T) {
	t.Parallel()
	builder := config.Builder{Harness: config.VendorCodex, Account: "keyed"}
	for version, refused := range map[string]bool{"0.164.0": true, "0.177.3": true, "0.177.4-alpha.2": true, pin.TestedCodex: false, "0.177.5": false} {
		p := config.Paths{Root: filepath.Join(t.TempDir(), ".saasy")}
		d := &Driver{
			Paths: p, Pin: &config.Pin{Codex: pinnedCodexAt(t, p, version)}, Codex: &fakeLauncher{},
			Config:  &config.Config{Accounts: config.Accounts{config.ServerOpenAI: {"keyed": {Kind: config.AccountAPIKey, Secret: "TEAM_OPENAI_KEY"}}}},
			Secrets: Secrets{Accounts: map[string]runner.Secret{"TEAM_OPENAI_KEY": "sk-proj-the-accounts-key-0123456789"}},
		}
		err := d.codexRun(t.Context(), "api", builder)
		if !refused {
			if err != nil || d.Launcher == nil {
				t.Errorf("Codex %s: %v", version, err)
			}
			continue
		}
		for _, says := range []string{"the pinned Codex is version " + version, pin.TestedCodex + ", the version this saasy was tested with", "install Codex " + pin.TestedCodex + " and run `saasy pin set`", "a newer Codex with `saasy pin set --untested`"} {
			if err == nil || !strings.Contains(err.Error(), says) || strings.Contains(err.Error(), "restart") || d.Launcher != nil {
				t.Errorf("Codex %s: %v, want it refused saying %q", version, err, says)
			}
		}
	}
}

// A Codex Builder on an openai account of kind subscription, Sign in with
// ChatGPT, is no Claude account's folder: its run has no login folder and
// takes no account's lock, and is refused before its claim, by the Codex run
// and by a Claude login alike, with no sign-in recorded, the Codex run naming
// `saasy login chatgpt` and neither naming a Claude folder's sign-in.
func TestAnOpenAISubscriptionAccountIsNoClaudeFolder(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: filepath.Join(t.TempDir(), ".saasy")}
	cfg := &config.Config{Accounts: config.Accounts{config.ServerOpenAI: {"plan": {Kind: config.AccountSubscription}}}}
	b := config.Builder{Harness: config.VendorCodex, Account: "plan"}
	d := &Driver{Paths: p, Config: cfg, Codex: &fakeLauncher{}}
	if dir := d.loginDir(b); dir != "" {
		t.Errorf("a Codex Builder on Sign in with ChatGPT runs on a Claude account's folder: %s", dir)
	}
	release, err := d.shareAccount("api", b)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if _, err := os.Lstat(p.LoginLock("plan")); !os.IsNotExist(err) {
		t.Errorf("a Claude account's lock was taken: %v", err)
	}
	for what, c := range map[string]struct {
		err  error
		says string
	}{
		"the Codex run":  {d.codexRun(t.Context(), "api", b), "`saasy login chatgpt plan` signs it in"},
		"a Claude login": {d.claudeLogin("api", b), "account plan"},
	} {
		if c.err == nil || !strings.Contains(c.err.Error(), c.says) || strings.Contains(c.err.Error(), "login claude") || d.Launcher != nil {
			t.Errorf("%s: %v", what, c.err)
		}
	}
}

// A Codex Builder on an openai subscription account passes the gate before
// its claim only where the one reader of its sign-in admits it, each refusal
// said with its reason and its way out (consent refused, plan usage not
// granted, its tokens sealed and the folder closed); admitted, its run is
// handed no key, its broker reading the account's latest access token from
// the credentials folder, and a run started by hand is told it gets no
// renewal, a daemon's run not; a key handed on the pipe for such an account
// refuses the run, the config having changed under the daemon.
func TestAPlanRunPassesTheGateOnlyWithItsSignInsConsent(t *testing.T) {
	tm, work := credentials.TimeMachine, credentials.WorkFactor
	credentials.TimeMachine, credentials.WorkFactor = excludesAll{}, 10
	t.Cleanup(func() { credentials.TimeMachine, credentials.WorkFactor = tm, work })
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := config.Builder{Harness: config.VendorCodex, Account: "plan"}
	yes, no := true, false
	at := time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	signIn := credentials.ChatGPTSignIn{ClientID: "oaiapp_1", Subject: "sub-1", PlanUsage: true, BackgroundUse: &yes, ConsentAt: at, SignedIn: at, AccessExpires: at.Add(time.Hour)}
	tokens := credentials.ChatGPTTokens{Access: "access-of-the-plan-0123", Refresh: "refresh-of-the-plan-0123", ID: "id.of.plan"}
	for name, c := range map[string]struct {
		edit       func(*credentials.ChatGPTSignIn)
		seal       bool
		unattended bool
		piped      string
		says       string
	}{
		"consent refused":        {edit: func(r *credentials.ChatGPTSignIn) { r.BackgroundUse = &no }, says: "background use was refused at its sign-in: `saasy login chatgpt plan` signs it in again and asks for it; answer yes"},
		"plan usage not granted": {edit: func(r *credentials.ChatGPTSignIn) { r.PlanUsage = false }, says: "its sign-in did not grant plan usage"},
		"sealed and closed":      {seal: true, says: "its tokens are sealed and the credentials folder is closed: start saasy serve at a terminal"},
		"a key on the pipe":      {unattended: true, piped: "sk-proj-a-key-0123456789", says: "handed this run an API key for its broker"},
		"a hand run":             {},
		"the daemon's run":       {unattended: true},
	} {
		folder := credentials.Folder{Dir: filepath.Join(base, strings.ReplaceAll(name, " ", "-"))}
		if err := folder.Make(func(string) {}); err != nil {
			t.Fatal(err)
		}
		rec := signIn
		if c.edit != nil {
			c.edit(&rec)
		}
		if err := folder.KeepChatGPT(t.Context(), "plan", rec, tokens); err != nil {
			t.Fatal(err)
		}
		if c.seal {
			if err := folder.Encrypt([]byte("a passphrase long enough"), nil); err != nil {
				t.Fatal(err)
			}
		}
		var warned []string
		d := &Driver{
			Paths: config.Paths{Root: filepath.Join(base, ".saasy")}, Credentials: folder, Unattended: c.unattended,
			Config:  &config.Config{Accounts: config.Accounts{config.ServerOpenAI: {"plan": {Kind: config.AccountSubscription}}}},
			Secrets: Secrets{BrokerKey: runner.Secret(c.piped)}, Codex: &fakeLauncher{},
			Warn: func(format string, args ...any) { warned = append(warned, fmt.Sprintf(format, args...)) },
		}
		err := d.codexRun(t.Context(), "api", b)
		if c.says != "" {
			if err == nil || !strings.Contains(err.Error(), c.says) || d.Launcher != nil || d.brokerTokens != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		access, aerr := d.brokerTokens.AccessToken(t.Context())
		if err != nil || d.Launcher == nil || d.Secrets.BrokerKey != "" || aerr != nil || access != tokens.Access {
			t.Errorf("%s: %v; the broker's sign-in reads %v", name, err, aerr)
		}
		if renewal := len(warned) == 1 && strings.Contains(warned[0], "gets no renewal of its sign-in: its access token expires at 2026-11-18T10:00:00Z") && strings.Contains(warned[0], "saasy serve renews it"); renewal == c.unattended {
			t.Errorf("%s: warned %q", name, warned)
		}
	}
}
