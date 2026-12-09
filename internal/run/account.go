package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The Builder's account: every Builder names one, which this machine's
// config maps to a login among the accounts of the server its harness
// reaches (config.Builder.AccountKey); the run's record names it and the
// server (accountOf).

// AccountRefusal is why this machine's config cannot serve the named
// account of a Builder of harness, the command or the table that mends it
// said, or "" where it can: the account must be among the config's accounts
// of the harness's server, an account of its name on another server being
// another account, and a Codex Builder's of kind api_key or subscription,
// Sign in with ChatGPT, which runs only where the one reader of its sign-in
// admits it (PlanRefusal), asked beside this. The daemon's pick says it, and
// a run refuses before its claim with it (claudeLogin, codexRun).
func AccountRefusal(cfg *config.Config, name string, b config.Builder) string {
	key := b.AccountKey()
	acct, ok := cfg.Account(key)
	switch {
	case b.Account == "":
		return fmt.Sprintf("builder %s names no account; the charter's table names one, account = \"<name>\", which this machine's config maps to a login on server %q", name, key.Server)
	case !ok && key.Server == config.ServerAnthropic:
		return fmt.Sprintf("builder %s runs on Claude Code with the account %s, which this machine's config does not have on server %s: write [accounts.%s] with kind = %q and no secret, Claude Code's own login in the account's folder, %s under saasy's root, which `saasy login claude %s` makes and signs in; or with kind = %q (an Anthropic API key) and secret = \"<NAME>\", the variable, the file <NAME>%s names, or the credentials folder's secrets/<NAME> it is found by", name, b.Account, key.Server, key, config.AccountSubscription, filepath.Join("logins", config.ClaudeTool, b.Account), b.Account, config.AccountAPIKey, fileSuffix)
	case !ok:
		return fmt.Sprintf("builder %s runs on Codex with the account %s, which this machine's config does not have on server %s: write [accounts.%s] with %s; or with kind = %q and no secret, Sign in with ChatGPT, which `saasy login chatgpt %s` signs in", name, b.Account, key.Server, key, codexKey(), config.AccountSubscription, b.Account)
	case key.Server == config.ServerOpenAI && acct.Kind != config.AccountAPIKey && acct.Kind != config.AccountSubscription:
		return fmt.Sprintf("builder %s runs on Codex with the account %s, of kind %s in [accounts.%s], which an openai account is not: one is of kind %s, an OpenAI API key the run's broker adds, or %s, Sign in with ChatGPT, which `saasy login chatgpt %s` signs in. Make the account one with %s", name, b.Account, acct.Kind, key, config.AccountAPIKey, config.AccountSubscription, b.Account, codexKey())
	}
	return ""
}

// PlanRefusal is why a Codex Builder named name on the openai account key of
// kind subscription, Sign in with ChatGPT, does not run with no one at the
// terminal, the one reader's word on its sign-in in folder
// (credentials.Folder.MayRunInBackground), with its way out, or "" where it
// may: its sign-in recorded and readable, its tokens kept and readable with
// the folder's key where they are sealed, plan usage granted, and its consent
// given. The daemon's pick says it, and a run refuses before its claim with
// it (codexRun).
func PlanRefusal(ctx context.Context, folder credentials.Folder, name string, key config.AccountKey) string {
	st := folder.MayRunInBackground(ctx, key.Name)
	if st.Refused == "" {
		return ""
	}
	return fmt.Sprintf("builder %s runs on Codex with the account %s, of kind %s, Sign in with ChatGPT, and no run starts on it in the background: %s", name, key, config.AccountSubscription, st.Refused)
}

// codexKey says how an openai account of kind api_key is written, for a
// refusal of a Codex Builder's account.
func codexKey() string {
	return fmt.Sprintf("kind = %q (an OpenAI API key, which the run's broker adds to its requests and no session holds) and secret = \"<NAME>\", the variable, the file <NAME>%s names, or the credentials folder's secrets/<NAME> it is found by", config.AccountAPIKey, fileSuffix)
}

// claudeLogin readies a Claude Builder's login before its run's claim: its
// account served by this machine's config (AccountRefusal); and an api_key
// account's secret as the run's Login, in EnvAPIKey, from Accounts for a run
// started by hand, or as the daemon handed it on the pipe, which must be in
// that variable. A secret not found refuses the run, naming the account and
// the secret. A run on an anthropic account of kind subscription (loginDir)
// holds no login: its account's folder must hold Claude Code's own
// (LoginRefusal), and the daemon must have handed it none.
func (d *Driver) claudeLogin(name string, b config.Builder) error {
	if why := AccountRefusal(d.Config, name, b); why != "" {
		return fmt.Errorf("%s", why)
	}
	acct, _ := d.Config.Account(b.AccountKey())
	if d.loginDir(b) != "" {
		if d.Secrets.LoginVar != "" || d.Secrets.Login != "" {
			return fmt.Errorf("builder %s's account %s is of kind %s, whose login is Claude Code's own, in its folder, and the daemon handed this run a secret as %s: this machine's config changed since saasy serve read its secrets; start it again", name, b.Account, acct.Kind, d.Secrets.loginVar())
		}
		if why := LoginRefusal(d.Paths, b.Account); why != "" {
			return fmt.Errorf("builder %s: %s", name, why)
		}
		return nil
	}
	want := LoginVar(acct.Kind)
	if d.Secrets.LoginVar != "" {
		if d.Secrets.LoginVar != want {
			return fmt.Errorf("builder %s's account %s is of kind %s, whose secret a session gets as %s, and the daemon handed this run one as %s: this machine's config changed since saasy serve read its secrets; start it again", name, b.Account, acct.Kind, want, d.Secrets.LoginVar)
		}
		return nil
	}
	value := d.Secrets.Accounts[acct.Secret]
	if value == "" {
		return fmt.Errorf("account %s, builder %s's, names the secret %s, which is not set%s: it is read from the variable %s, the file %s%s names, or the credentials folder's secrets/%s. %s", b.Account, name, acct.Secret, d.Secrets.ClosedNote(acct.Secret), acct.Secret, acct.Secret, fileSuffix, acct.Secret, setIt(acct.Secret))
	}
	d.Secrets.Login, d.Secrets.LoginVar = value, want
	return nil
}

// LoginRefusal is why the folder of the subscription account named account
// cannot serve a run, said with the folder, or "": the folder must be there,
// a folder and no link, holding Claude Code's login file, which is no link
// either. The file's presence alone is looked at, by its entry in the
// folder: saasy never opens, reads, or writes it. The daemon's pick says it,
// and a run refuses before its claim with it.
func LoginRefusal(p config.Paths, account string) string {
	dir := p.Login(account)
	made := fmt.Sprintf("`saasy login claude %s` makes it and signs it in with Claude Code's own sign-in, CLAUDE_CONFIG_DIR set to %s, inside the sandbox runtime, which refuses the keychain so that Claude Code keeps the login in the folder's %s", account, dir, policy.LoginFiles[0])
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return fmt.Sprintf("account %s is of kind %s, whose login is Claude Code's own in the account's folder %s, which is not a folder there (a link is not taken): %s", account, config.AccountSubscription, dir, made)
	}
	if info, err := os.Lstat(filepath.Join(dir, policy.LoginFiles[0])); err != nil || !info.Mode().IsRegular() {
		return fmt.Sprintf("account %s is of kind %s, and its folder %s holds no %s, Claude Code's login, as a plain file: sign the folder in again; %s", account, config.AccountSubscription, dir, policy.LoginFiles[0], made)
	}
	return ""
}

// shareAccount takes the lock of b's account shared where it is a
// subscription account's folder the run's session would run on
// (credentials.ShareAccount): before the run's claim and before its folder
// is looked at, held until the session has ended and its history has left
// the folder, which the launch has done when it returns. A sign-in or a
// removal of the account holding it refuses the run before its claim, an
// error the command exits BusyExit for, as the daemon's pick passes over
// the account meanwhile. Any other account has no lock.
func (d *Driver) shareAccount(name string, b config.Builder) (release func(), err error) {
	if d.loginDir(b) == "" {
		return func() {}, nil
	}
	release, err = credentials.ShareAccount(d.Paths, b.Account)
	if errors.Is(err, credentials.ErrAccountLocked) {
		return nil, fmt.Errorf("builder %s's account %s is being signed in or removed on this machine (`saasy login claude %s`), which holds the account's lock %s, so nothing was claimed: the run starts again once that has ended: %w", name, b.Account, b.Account, d.Paths.LoginLock(b.Account), err)
	}
	return release, err
}

// loginDir is the folder of b's account where a Claude Builder's account,
// among the anthropic accounts, is of kind subscription, which its run's
// session runs on (runner.RunSpec's LoginDir), or "".
func (d *Driver) loginDir(b config.Builder) string {
	key := b.AccountKey()
	if acct, ok := d.Config.Account(key); ok && key.Server == config.ServerAnthropic && acct.Kind == config.AccountSubscription {
		return d.Paths.Login(b.Account)
	}
	return ""
}

// RecordAccount is the account a run's record names, by its server and its
// name, the server its harness's where the record names none, as one written
// before it did; its name is "" where the record names no account.
func RecordAccount(rec *ticket.RunRecord) config.AccountKey {
	key := config.AccountKey{Server: rec.Server}
	if key.Server == "" {
		key.Server = config.ServerOf(rec.Harness)
	}
	if rec.Account != nil {
		key.Name = rec.Account.Name
	}
	return key
}

// accountOf is the account and the server a run of b names on its record,
// from this machine's config at the claim, the account looked up on its
// harness's server: nil and "" for an account the config does not have
// there, which a run refuses before its claim.
func accountOf(cfg *config.Config, b config.Builder) (*ticket.RunAccount, string) {
	key := b.AccountKey()
	acct, ok := cfg.Account(key)
	if !ok {
		return nil, ""
	}
	return &ticket.RunAccount{Name: b.Account, Kind: acct.Kind}, key.Server
}
