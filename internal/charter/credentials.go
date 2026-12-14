package charter

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/policy"
)

// startRun is the run ID a Builder's {run} and {clone} are expanded with at
// a start, when no run is there yet: its paths stand where a run's would.
const startRun = "start"

// CheckCredentials is the start's refusals for the machine's credentials
// folder, made by every start of serve, run, architect, login, and
// credentials, nothing started before it: what the folder holds held to its
// rules, then each place a session or a Builder's run is opened to, on every
// project of the machine, that is the folder, holds it, or lies in it (each
// project's architect_grants and architect_reads, the Architect's session
// folders, and each
// Builder's preset read and write paths, expanded as a run's would be, and
// its read-only folders), and the synced places and Time Machine
// (credentials.Folder.CheckStart). A charter that does not open adds no
// Builder's paths: whatever opens it refuses it first.
func CheckCredentials(ctx context.Context, p config.Paths, cfg *config.Config) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("the home folder, which the credentials folder is judged from: %w", err)
	}
	var places []credentials.Place
	realRoot, _ := filepath.EvalSymlinks(p.Root)
	for _, name := range cfg.ProjectNames() {
		proj := cfg.Projects[name]
		// Each grant and each read as the config names it, one the session is
		// not handed for its name among them, which may be mended later.
		for _, grant := range proj.ArchitectGrants {
			places = append(places, credentials.Place{What: fmt.Sprintf("project %s's architect_grants entry", name), Path: grant})
		}
		for _, read := range proj.ArchitectReads {
			places = append(places, credentials.Place{What: fmt.Sprintf("project %s's architect_reads entry", name), Path: read})
		}
		// Each of the session's folders is judged by where it leads, as
		// SessionFolders hands it to the session, but for a link at one of
		// saasy's own six that SessionFolders refuses, which is judged by its
		// own name, so that SessionFolders' words come first (credentials.Place).
		for what, dir := range map[string]string{
			"workspace": p.Workspace(name), "studio": p.Studio(name), "architect folder": p.Architect(name),
			"charter": p.Charter(name), "records": p.Records(name), "pulls folder": p.Pulls(name), "config folder": p.ConfigDir(),
		} {
			real, err := filepath.EvalSymlinks(dir)
			refused := what != "workspace" && (err != nil && !errors.Is(err, fs.ErrNotExist) || err == nil && ownPlace(p.Root, realRoot, dir, real) != "")
			places = append(places, credentials.Place{What: fmt.Sprintf("the Architect's session folder of project %s, its %s,", name, what), Path: dir, Own: refused})
		}
		ch, err := At(p, name, proj).Open(ctx)
		if err != nil {
			continue
		}
		for _, bname := range ch.Builders.Names() {
			preset, err := policy.LoadPreset(ch.Templates, ch.Builders[bname].Policy)
			if err == nil {
				preset, err = preset.Expand(policy.Vars{Home: home, Run: p.Run(startRun), Clone: p.RunClone(name, bname, startRun), Cache: p.Cache(name)})
			}
			if err != nil {
				continue
			}
			who := fmt.Sprintf("Builder %s of project %s's", bname, name)
			for _, path := range preset.ReadPaths {
				places = append(places, credentials.Place{What: who + " preset read path", Path: path})
			}
			for _, path := range preset.WritePaths {
				places = append(places, credentials.Place{What: who + " preset write path", Path: path})
			}
			places = append(places, credentials.Place{What: who + " read-only folder", Path: p.Blueprints(name)})
		}
	}
	return credentials.For(p, cfg).CheckStart(ctx, home, places)
}

// signInNow is the clock a subscription account's sign-in is judged by; a
// test sets it.
var signInNow = time.Now

// BuilderAccount is a Builder's account as this machine's config has it, on
// its harness's server, its kind empty where the config lacks the account
// there.
type BuilderAccount struct {
	Builder string `json:"builder"`
	Server  string `json:"server"`
	Account string `json:"account"`
	Kind    string `json:"kind,omitempty"`
}

// accountsOf are the Builders' accounts as this machine's config has them,
// for charter status to name each one's kind; none where the config cannot
// be read.
func accountsOf(p config.Paths, builders config.Builders) []BuilderAccount {
	cfg, err := machineConfig(p)
	if err != nil {
		return nil
	}
	var out []BuilderAccount
	for _, name := range builders.Names() {
		key := builders[name].AccountKey()
		acct, _ := cfg.Account(key)
		out = append(out, BuilderAccount{Builder: name, Server: key.Server, Account: key.Name, Kind: acct.Kind})
	}
	return out
}

// accountsSaid are charter status's warnings of the Builders' accounts on
// this machine, each looked up among the accounts of its Builder's harness's
// server and named by its server and its name: an account that the
// machine's config lacks there, naming the kinds it may be, an anthropic
// subscription account's that needs a sign-in (credentials.LookAtSignIn),
// each account said once, or an openai subscription account's, Sign in with
// ChatGPT, whose one reader does not admit its Builders to the background
// (credentials.Folder.MayRunInBackground), said as the lists say it, with
// its reason and its way out, tokens sealed in a folder closed to this
// command said so and not judged; then, from a terminal, each Claude login
// of the layout before the Claude logins folder left in the logins folder
// (credentials.OldLoginWarnings). The config's read refuses any other openai
// kind than api_key and subscription, the plan login's chatgpt by name. The
// charter is shared and the table each machine's, so nothing is refused for
// it here; the pick and the run refuse it.
func accountsSaid(p config.Paths, builders config.Builders) []string {
	cfg, err := machineConfig(p)
	if err != nil {
		return nil
	}
	var said []string
	signIns := map[config.AccountKey]bool{}
	for _, name := range builders.Names() {
		key := builders[name].AccountKey()
		account := key.Name
		acct, ok := cfg.Account(key)
		switch {
		case !ok && key.Server == config.ServerAnthropic:
			said = append(said, fmt.Sprintf("Builder %s names account %s, which this machine's config has no [accounts.%s] for: write it (kind %s with its secret, or kind %s, which names none, then `saasy login claude %s`)", name, account, key, config.AccountAPIKey, config.AccountSubscription, account))
		case !ok:
			said = append(said, fmt.Sprintf("Builder %s names account %s, which this machine's config has no [accounts.%s] for: write it (kind %s with its secret, an OpenAI API key, which the run's broker adds to its requests)", name, account, key, config.AccountAPIKey))
		case acct.Kind == config.AccountSubscription && key.Server != config.ServerAnthropic && config.ArchitectSession():
			said = append(said, fmt.Sprintf("Builder %s's account %s: whether its Sign in with ChatGPT lets it run is not looked at from the Architect's session, to which the credentials folder is closed; `saasy credentials list` in your own terminal says", name, key))
		case acct.Kind == config.AccountSubscription && key.Server != config.ServerAnthropic:
			if st := credentials.For(p, cfg).MayRunInBackground(context.Background(), account); st.Refused != "" {
				said = append(said, fmt.Sprintf("Builder %s's account %s, Sign in with ChatGPT: %s", name, key, st.Said(account)))
			}
		case acct.Kind == config.AccountSubscription && signIns[key]:
		case acct.Kind == config.AccountSubscription && config.ArchitectSession():
			signIns[key] = true
			said = append(said, fmt.Sprintf("Builder %s's account %s: whether its login needs a sign-in is not looked at from the Architect's session, to which the logins folder is closed; `saasy credentials list` in your own terminal says", name, key))
		case acct.Kind == config.AccountSubscription:
			signIns[key] = true
			if warning := credentials.LookAtSignIn(p, account, signInNow()).Warning; warning != "" {
				said = append(said, fmt.Sprintf("Builder %s's %s", name, warning))
			}
		}
	}
	if !config.ArchitectSession() {
		said = append(said, credentials.OldLoginWarnings(p)...)
	}
	return said
}
