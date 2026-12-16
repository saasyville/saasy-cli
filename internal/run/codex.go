package run

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/pin"
)

// codexRun readies a Codex Builder's run before its claim, each refusal
// naming what to do: the account in this machine's config, of kind api_key
// or subscription (AccountRefusal); the pinned Codex at its digest, and no
// older than the version saasy is tested on (pin.CodexFloor), the refusal of
// none pinned or an older one naming the daemon's restart, since the daemon
// holds the ticket until it starts again; and the
// run's login for its broker. On an api_key account that is the account's key
// as the run's BrokerKey, from Accounts for a run started by hand, or as the
// daemon handed it on the pipe, which no Anthropic key may stand in for; a
// key not found refuses the run, naming the account and its secret. On a
// subscription account, Sign in with ChatGPT, the run is handed no key: the
// one reader of its sign-in must admit it (PlanRefusal), its tokens read with
// the credentials folder's key where the run holds it, the daemon's run from
// its pipe and a run started by hand only where a sealed secret it read at
// its start had the passphrase asked, a sealed folder refused as closed
// otherwise; its broker then reads the account's latest access token from
// the folder (credentials.ChatGPTAccess). A run started by hand is said to
// get no renewal of it, which the daemon makes for its own runs alone. The launcher is then Codex's,
// which hands the key or the sign-in to the run's broker alone.
func (d *Driver) codexRun(ctx context.Context, name string, b config.Builder) error {
	if why := AccountRefusal(d.Config, name, b); why != "" {
		return errors.New(why)
	}
	if d.Codex == nil {
		return fmt.Errorf("builder %s runs on Codex, and this run was given no Codex launcher", name)
	}
	if d.Secrets.LoginVar != "" || d.Secrets.Login != "" {
		return fmt.Errorf("builder %s runs on Codex, and the daemon handed this run a Claude session's login as %s: this machine's config changed since saasy serve read its secrets; start it again", name, d.Secrets.loginVar())
	}
	if d.Pin != nil {
		if err := pin.VerifyCodex(d.Paths, *d.Pin); err != nil {
			return err
		}
		if err := pin.CodexFloor(*d.Pin); err != nil {
			return err
		}
	}
	acct, _ := d.Config.Account(b.AccountKey())
	switch {
	case acct.Kind == config.AccountSubscription && d.Secrets.BrokerKey != "":
		return fmt.Errorf("builder %s's account %s is of kind %s, Sign in with ChatGPT, and the daemon handed this run an API key for its broker: this machine's config changed since saasy serve read its secrets; start it again", name, b.AccountKey(), acct.Kind)
	case acct.Kind == config.AccountSubscription:
		if why := PlanRefusal(ctx, d.Credentials, name, b.AccountKey()); why != "" {
			return errors.New(why)
		}
		d.brokerTokens = credentials.ChatGPTAccess{Folder: d.Credentials, Account: b.Account}
		if !d.Unattended && d.Warn != nil {
			expires := "within the hour of its last renewal"
			if rec, _, err := d.Credentials.ChatGPTRecord(ctx, b.Account); err == nil && !rec.AccessExpires.IsZero() {
				expires = "at " + rec.AccessExpires.UTC().Format(time.RFC3339)
			}
			d.Warn("a run started by hand on account %s, Sign in with ChatGPT, gets no renewal of its sign-in: its access token expires %s, and past it OpenAI refuses the run's requests and the run ends; saasy serve renews it, for its own runs and while it serves", b.AccountKey(), expires)
		}
	case d.Secrets.BrokerKey == "":
		value := d.Secrets.Accounts[acct.Secret]
		if value == "" {
			return fmt.Errorf("account %s, builder %s's, names the secret %s, which is not set%s: it is read from the variable %s, the file %s%s names, or the credentials folder's secrets/%s. %s", b.Account, name, acct.Secret, d.Secrets.ClosedNote(acct.Secret), acct.Secret, acct.Secret, fileSuffix, acct.Secret, setIt(acct.Secret))
		}
		d.Secrets.BrokerKey = value
	}
	d.Launcher = d.Codex
	return nil
}
