// Package config owns the config root, the derived disk layout, the config
// file model, and the init and project commands that create the layout. It
// also holds the model of a Builder (builder.go), which a project's charter
// registers and the charter package reads.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// SchemaVersion is the config file format this binary understands. A file
// with a different value is refused rather than half-read.
const SchemaVersion = 1

// DefaultTicketPrefix is used for a project that does not set its own.
const DefaultTicketPrefix = "sv"

var projectNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// Config is the whole of ~/.saasy/config/config.toml (place.go): facts about
// this one machine. It is never synced. What a project's Builders are and
// what they may do is in the project's charter, and a key of the charter
// written here is refused.
type Config struct {
	SchemaVersion int    `toml:"schema_version"`
	LogLevel      string `toml:"log_level"`
	// DenyRead are folders on this machine that no builder session may read,
	// beyond the roots every run closes (the home directory, the other
	// places user files live, the config root). It is where a machine's own
	// audit goes: a data folder outside the usual places.
	DenyRead []string `toml:"deny_read,omitempty"`
	// ArchitectTmux says whether `saasy architect`, started outside tmux,
	// starts the Architect's session inside tmux, in a tmux session named
	// after the project: false when left out.
	ArchitectTmux bool               `toml:"architect_tmux,omitempty"`
	Projects      map[string]Project `toml:"projects"`
	// Pin names the tools every Builder run on this machine is started with.
	// It is written by `saasy pin set` and by nothing else; a machine without
	// one runs no Builder.
	Pin *Pin `toml:"pin,omitempty"`
	// Daemon is what this machine's daemon is held to: how many runs it
	// carries at once is a fact about the machine.
	Daemon Daemon `toml:"daemon,omitempty"`
	// AfterHours is when the daemon may do the work a project lists for after
	// hours: the machine's, because they are hours of its own clock and of
	// whoever works at it. The jobs are the charter's (Hours reads the times).
	AfterHours AfterHours `toml:"after_hours,omitempty"`
	// Hosts are the code hosts a Builder's remote may be on, by the host's
	// name as the remote gives it, each with its kind and the identity a run
	// takes there: the identity is one user's, and its secret is named here,
	// so it is the machine's and not the charter's. A file with no [hosts]
	// table leaves it nil, and is read as github.com in token mode
	// (CodeHosts): a machine set up before the table runs as it did, and a
	// rewrite of its file writes no table.
	Hosts map[string]Host `toml:"hosts,omitempty"`
	// CredentialsDir is the machine's credentials folder: a clean absolute
	// path, or the folder credentials under the config root when left out
	// (Credentials).
	CredentialsDir string `toml:"credentials_dir,omitempty"`
	// Accounts are the named accounts a Builder's charter entry names, by
	// server and then by name, each with its kind and, for a fixed secret, the
	// secret's name: the charter is shared, and which login an account is on is
	// each machine's own.
	Accounts Accounts `toml:"accounts,omitempty"`
	// Prices are this machine's API rates by model, each of which replaces
	// saasy's own entry for its model whole: what a Codex run's broker prices
	// its dollars at.
	Prices map[string]Price `toml:"prices,omitempty"`

	// root is the config root the file was read from, which a grant is held
	// against (CheckGrant). Set by load; a Config built in code has none, and
	// Validate then refuses a project with grants.
	root string
	// oldAccounts says the file wrote its accounts in the shape before the
	// server was the table's first key, which load read as the new one and
	// Move writes again in it.
	oldAccounts bool
}

// Pin is the vendor CLI, the sandbox runtime, and the interpreter the
// runtime runs under, each as one file on this machine with the version it
// was when the pin was set and a hash of what it held. A run starts these
// files and no others, after checking each against its hash, so what a
// Builder runs on changes only when the Chief moves the pin: after the
// real-CLI tests have passed on the new versions.
type Pin struct {
	// Claude is saasy's own copy of the vendor CLI, under the config root's
	// tools folder: the vendor's updater deletes old versions from its own.
	Claude PinnedTool `toml:"claude"`
	// Runtime is the sandbox runtime's program file. Its hash is over the
	// whole package folder the file belongs to.
	Runtime PinnedTool `toml:"sandbox_runtime"`
	// Node is the interpreter the runtime is started under.
	Node PinnedTool `toml:"node"`
	// Codex is saasy's own copy of Codex, under the tools folder as Claude's
	// is, and nil on a machine `saasy pin set` found no Codex on: one with no
	// Codex Builder needs none.
	Codex *PinnedTool `toml:"codex,omitempty"`
}

// Credentials is the machine's credentials folder: the config's
// credentials_dir, or the folder under the root.
func (c *Config) Credentials(p Paths) string {
	if c.CredentialsDir != "" {
		return c.CredentialsDir
	}
	return p.Credentials()
}

// The servers and the kinds of a named account.
const (
	ServerOpenAI    = "openai"
	ServerAnthropic = "anthropic"
	AccountAPIKey   = "api_key"
	// AccountSubscription is the person's own plan: on anthropic, Claude
	// Code's own login, kept by Claude Code in the account's folder
	// (Paths.Login), which saasy never reads or writes; on openai, Sign in
	// with ChatGPT, kept by saasy in the credentials folder's chatgpt/.
	AccountSubscription = "subscription"
	// AccountChatGPT is the kind a Codex plan login had, kept in the
	// credentials folder: saasy no longer makes, stores, or reads one, so a
	// config naming the kind is refused with words of its own, and past run
	// records keep the kind as written.
	AccountChatGPT = "chatgpt"
)

// The kind a Claude plan's setup token had: saasy no longer stores or hands
// on such a token, so a config naming the kind is refused with words of its
// own. Past run records keep the kind as written.
const removedKind = "claude"

// ownSecrets are the variables no account's secret may be named for, each
// with what it holds: the setup token's, which every command's start takes
// out of saasy's environment unread, and saasy's own secrets', which a
// command reads as themselves, so that an account named for one would hand
// its session the code host's secret, or the publishing or the reviewer
// App's key, as its key.
// run.EnvNames holds them all, beside the API key's variable, which an
// api_key account may name.
var ownSecrets = map[string]string{
	"CLAUDE_CODE_OAUTH_TOKEN":         "a Claude plan's setup token, which saasy takes out of its environment unread and never hands on",
	"GH_TOKEN":                        "the GitHub token a run pushes with",
	"SAASY_GITHUB_APP_KEY":            "the GitHub App's private key",
	"SAASY_GITHUB_APP_KEY_FILE":       "the file of the GitHub App's private key",
	"GITLAB_TOKEN":                    "the GitLab token",
	"SAASY_GITHUB_PUBLISHER_KEY":      "the publishing App's private key, which no run holds",
	"SAASY_GITHUB_PUBLISHER_KEY_FILE": "the file of the publishing App's private key, which no run holds",
	"SAASY_GITHUB_REVIEWER_KEY":       "saasy's reviewer App's private key, which the daemon alone holds",
	"SAASY_GITHUB_REVIEWER_KEY_FILE":  "the file of saasy's reviewer App's private key, which the daemon alone holds",
}

// serverKinds are the kinds each server takes, in the order a refusal names
// them; any other pair is refused.
var serverKinds = map[string][]string{
	ServerOpenAI:    {AccountAPIKey, AccountSubscription},
	ServerAnthropic: {AccountAPIKey, AccountSubscription},
}

// ServerOf is the server a harness's runs reach, which its Builder's
// account must be on: anthropic for claudecode, openai for codex.
func ServerOf(harness string) string {
	if harness == VendorCodex {
		return ServerOpenAI
	}
	return ServerAnthropic
}

// AccountKey is the key of the Builder's account in a machine's config: its
// name on its harness's server (ServerOf), the one server's accounts it is
// looked up among.
func (b Builder) AccountKey() AccountKey {
	return AccountKey{Server: ServerOf(b.Harness), Name: b.Account}
}

// Accounts is the [accounts] table, [accounts.<server>.<name>]: each server's
// accounts by name, a name unique on its server alone, so that one person's
// plans on two servers may share one.
type Accounts map[string]map[string]Account

// AccountKey names one account of the table: its server and its name.
type AccountKey struct {
	Server string
	Name   string
}

// String is the key as the table writes it, <server>.<name>: what a list or
// a warning names an account by.
func (k AccountKey) String() string { return k.Server + "." + k.Name }

// Account is one entry of the [accounts] table, its server the table's key
// above its name.
type Account struct {
	// Kind is, on openai, api_key, an OpenAI API key, or subscription, Sign
	// in with ChatGPT (`saasy login chatgpt`), kept in the credentials
	// folder's chatgpt/ and renewed by the daemon, its runs taking its
	// consent; on anthropic, subscription, Claude Code's own login in the account's
	// folder (Paths.Login), or api_key, an Anthropic API key. Every kind but
	// subscription is a fixed secret found by the name Secret gives. The kinds
	// chatgpt, a Codex plan login, and claude, a Claude plan's setup token, are
	// removed, and refused by name.
	Kind   string `toml:"kind"`
	Secret string `toml:"secret,omitempty"`
}

var (
	// accountNameRe is a named account's: it becomes a subscription account's
	// folder of the Claude logins folder (Paths.Login).
	accountNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	// SecretNameRe is a fixed secret's name: a variable's, and a file's in the
	// credentials folder.
	SecretNameRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
)

// ValidAccountName reports whether name can name an account.
func ValidAccountName(name string) bool { return accountNameRe.MatchString(name) }

// check holds the account k to what its keys may say.
func (a Account) check(k AccountKey) error {
	where, name := "accounts."+k.String(), k.Name
	claudeFolder := filepath.Join("logins", ClaudeTool, name)
	if err := a.removed(k); err != nil {
		return err
	}
	switch {
	case !ValidAccountName(name):
		return fmt.Errorf("accounts.%s: account name %q must be 1 to 32 lower-case letters, digits, or dashes, starting with a letter (it becomes a subscription account's folder of %s under saasy's root)", k.Server, name, filepath.Join("logins", ClaudeTool))
	case !slices.Contains(serverKinds[k.Server], a.Kind):
		return fmt.Errorf("%s: server %q with kind %q is not a pair saasy knows; the pairs are server %q with kind %s (an OpenAI API key) or %s (Sign in with ChatGPT, kept in the credentials folder by `saasy login chatgpt %s`), and server %q with kind %s (an Anthropic API key) or %s (Claude Code's own login, in the account's folder, made by `saasy login claude %s`), each but %s a fixed secret named by secret", where, k.Server, a.Kind, ServerOpenAI, AccountAPIKey, AccountSubscription, name, ServerAnthropic, AccountAPIKey, AccountSubscription, name, AccountSubscription)
	case a.Kind == AccountSubscription && a.Secret != "" && k.Server == ServerOpenAI:
		return fmt.Errorf("%s: an account of kind %s on %s is Sign in with ChatGPT, which `saasy login chatgpt %s` keeps in the credentials folder's chatgpt/, and names no secret: leave it out", where, AccountSubscription, ServerOpenAI, name)
	case a.Kind == AccountSubscription && a.Secret != "":
		return fmt.Errorf("%s: an account of kind %s keeps its login in its folder, %s under saasy's root, where Claude Code's own sign-in writes it, and names no secret: leave it out", where, AccountSubscription, claudeFolder)
	case a.Kind == AccountSubscription:
	case !SecretNameRe.MatchString(a.Secret):
		return fmt.Errorf("%s: an account on %s of kind %s names its secret, the variable or the file of the credentials folder's secrets/ it is found by: capital letters, digits, and underscores, such as %s", where, k.Server, a.Kind, apiKeyName(k.Server))
	case ownSecrets[a.Secret] != "":
		return fmt.Errorf("%s: secret %s is the variable of %s, and an account's secret is never one of saasy's own: name the variable of the account's API key, such as %s", where, a.Secret, ownSecrets[a.Secret], apiKeyName(k.Server))
	}
	return nil
}

// removed refuses the account k where its kind is one saasy has removed,
// naming the kind and what replaces it: a Claude plan's setup token, on any
// server, and a Codex plan login on openai. The load asks it before it
// refuses a key it does not know (readAccounts), so that a plan login's
// table, which may still hold its account_id, is refused by its kind.
func (a Account) removed(k AccountKey) error {
	where, name := "accounts."+k.String(), k.Name
	switch {
	case a.Kind == removedKind:
		return fmt.Errorf("%s: kind %q, a Claude plan's setup token, is removed: saasy no longer stores or hands on a Claude plan's token. Make the account [accounts.%s.%s] with kind = %q and no secret, Claude Code's own login in its folder, %s under saasy's root, which `saasy login claude %s` makes and signs in; or with kind = %q and secret naming an Anthropic API key, the variable, the file <NAME>_FILE names, or the credentials folder's secrets/<NAME> it is found by", where, removedKind, ServerAnthropic, name, AccountSubscription, filepath.Join("logins", ClaudeTool, name), name, AccountAPIKey)
	case a.Kind == AccountChatGPT && k.Server == ServerOpenAI:
		return fmt.Errorf("%s: kind %q, a Codex plan login, is removed: saasy no longer makes, stores, or reads a plan login, and one left in the credentials folder is never read. Make the account [accounts.%s.%s] with kind = %q and secret naming an OpenAI API key, such as %s, the variable, the file <NAME>_FILE names, or the credentials folder's secrets/<NAME> it is found by, and no account_id", where, AccountChatGPT, ServerOpenAI, name, AccountAPIKey, apiKeyName(ServerOpenAI))
	}
	return nil
}

// ServerNames are the servers an account may be on, in order.
func ServerNames() []string { return slices.Sorted(maps.Keys(serverKinds)) }

// apiKeyName is the name a refusal gives as an example of an API key's
// variable on server.
func apiKeyName(server string) string {
	if server == ServerOpenAI {
		return "OPENAI_API_KEY"
	}
	return "ANTHROPIC_API_KEY"
}

// Price is one model's API rates in dollars per million tokens: input past
// the cache, cached input, cache writes, and output, reasoning within it; and
// the Long rates, which price the whole of a request whose input is past the
// long-context tier.
type Price struct {
	Input          float64 `toml:"input"`
	Cached         float64 `toml:"cached"`
	CacheWrite     float64 `toml:"cache_write"`
	Output         float64 `toml:"output"`
	LongInput      float64 `toml:"long_input"`
	LongCached     float64 `toml:"long_cached"`
	LongCacheWrite float64 `toml:"long_cache_write"`
	LongOutput     float64 `toml:"long_output"`
}

// PriceKeys are the keys of a [prices."<model>"] entry, every one of which
// it names, since it replaces saasy's entry whole.
var PriceKeys = []string{"input", "cached", "cache_write", "output", "long_input", "long_cached", "long_cache_write", "long_output"}

// check holds one model's price to rates a price can be.
func (p Price) check(model string) error {
	if !ValidModel(model) {
		return fmt.Errorf("prices.%q: %q is not a model alias or ID", model, model)
	}
	for i, rate := range []float64{p.Input, p.Cached, p.CacheWrite, p.Output, p.LongInput, p.LongCached, p.LongCacheWrite, p.LongOutput} {
		if rate < 0 || math.IsInf(rate, 0) || math.IsNaN(rate) {
			return fmt.Errorf("prices.%q: %s is %v; a rate is dollars per million tokens, zero or more", model, PriceKeys[i], rate)
		}
	}
	return nil
}

// DefaultMaxBuilderLanesPerMachine is how many Builder lanes a machine has
// where its config does not say.
const DefaultMaxBuilderLanesPerMachine = 2

// DefaultMaxCILanesPerMachine is how many CI lanes a machine has where its
// config does not say: one gate's test command may use every core.
const DefaultMaxCILanesPerMachine = 1

// CodeDaemonMaxRunsRetired is of a config that holds the daemon's old cap,
// which counted each project's runs apart.
const CodeDaemonMaxRunsRetired cli.ErrorCode = "daemon-max-runs-retired"

// Daemon is the [daemon] table of the config.
type Daemon struct {
	// MaxBuilderLanesPerMachine is how many runs, of all the machine's projects
	// together, may go before a daemon starts no other; 0 is the default. A
	// repository's own lanes are the charter's (Builder.MaxBuilderLanesPerRepo).
	MaxBuilderLanesPerMachine int `toml:"max_builder_lanes_per_machine,omitzero"`
	// MaxCILanesPerMachine is how many gates, of all the machine's projects
	// together, may run their commands at once; 0 is the default.
	MaxCILanesPerMachine int `toml:"max_ci_lanes_per_machine,omitzero"`
}

// Cap is MaxBuilderLanesPerMachine, or the default where none is set.
func (d Daemon) Cap() int {
	if d.MaxBuilderLanesPerMachine == 0 {
		return DefaultMaxBuilderLanesPerMachine
	}
	return d.MaxBuilderLanesPerMachine
}

// CILanes is MaxCILanesPerMachine, or the default where none is set.
func (d Daemon) CILanes() int {
	if d.MaxCILanesPerMachine == 0 {
		return DefaultMaxCILanesPerMachine
	}
	return d.MaxCILanesPerMachine
}

// The kinds of code host, and the identities a run takes on one.
const (
	HostGitHub = "github"
	HostGitLab = "gitlab"
	// IdentityApp is an App of the user's own, which the host will not let
	// merge its own work without a person's approval where its rule asks for
	// one; IdentityToken is a user's token, the weaker mode.
	IdentityApp   = "app"
	IdentityToken = "token"
)

// GitHubCom is the one host of a config with no [hosts] table.
const GitHubCom = "github.com"

// Host is one entry of the [hosts] table.
type Host struct {
	Kind     string `toml:"kind"`
	Identity string `toml:"identity"`
	// AppClientID is the GitHub App's client ID, for a github host in app
	// mode and no other. The App's key is a secret, taken from the
	// environment by name, and never written here.
	AppClientID string `toml:"app_client_id,omitempty"`
	// PublisherAppClientID is the client ID of the publishing App, a GitHub
	// App of its own that a command that publishes pushes to a public
	// repository as, for a github host whatever its identity: the Builders'
	// App is never installed on a public repository, so no run's token
	// reaches one. Its key, like the Builders' App's, is never written here.
	PublisherAppClientID string `toml:"publisher_app_client_id,omitempty"`
	// ReviewerAppClientID is the client ID of saasy's reviewer, a GitHub App
	// of its own, registered with Pull requests write and Metadata read and
	// never Contents write, that the daemon alone acts as, for a github host
	// whatever its identity. Its key, like the others', is never written here.
	ReviewerAppClientID string `toml:"reviewer_app_client_id,omitempty"`
}

var (
	// hostNameRe is a host's name as a Builder's remote gives it, in lower
	// case. codehost.ParseRemote takes its rule from here, so a name the
	// table accepts is one a remote can name.
	hostNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	// clientIDRe is a GitHub App's client ID: Iv and about twenty letters,
	// digits, and marks in all (Iv1.<hex> for an older App, Iv23li... for a
	// newer one). clientSecretRe is the App's client secret, forty hex
	// digits, which is no client ID and is never written into the config:
	// the daemon logs the client ID.
	clientIDRe     = regexp.MustCompile(`^Iv[A-Za-z0-9._-]{14,30}$`)
	clientSecretRe = regexp.MustCompile(`^[0-9A-Fa-f]{40}$`)
)

// ValidHostName reports whether name is a host's name in the form a
// Builder's remote gives it, in lower case.
func ValidHostName(name string) bool { return hostNameRe.MatchString(name) }

// CodeHosts is the hosts table a run and the daemon go by: the file's
// [hosts] table, or github.com in token mode when it has none.
func (c *Config) CodeHosts() map[string]Host {
	if len(c.Hosts) > 0 {
		return c.Hosts
	}
	return map[string]Host{GitHubCom: {Kind: HostGitHub, Identity: IdentityToken}}
}

// AccountKeys are the keys of the accounts table, by server and then by
// name.
func (c *Config) AccountKeys() []AccountKey {
	var keys []AccountKey
	for _, server := range slices.Sorted(maps.Keys(c.Accounts)) {
		for _, name := range slices.Sorted(maps.Keys(c.Accounts[server])) {
			keys = append(keys, AccountKey{Server: server, Name: name})
		}
	}
	return keys
}

// Account is the account k, and whether the table has it: a name is looked
// up among its own server's accounts alone.
func (c *Config) Account(k AccountKey) (Account, bool) {
	a, ok := c.Accounts[k.Server][k.Name]
	return a, ok
}

// SetAccount puts a into the table as the account k.
func (c *Config) SetAccount(k AccountKey, a Account) {
	if c.Accounts == nil {
		c.Accounts = Accounts{}
	}
	if c.Accounts[k.Server] == nil {
		c.Accounts[k.Server] = map[string]Account{}
	}
	c.Accounts[k.Server][k.Name] = a
}

// AccountSecrets are the names of every account's secret, whatever its
// server, each once, in order, an api_key account's alone naming one: what a
// start that runs a Builder reads by name (the environment, a _FILE variable,
// the credentials folder's secrets/), and what every command that starts
// another program takes out of its own environment first, with each one's
// _FILE variable.
func (c *Config) AccountSecrets() []string {
	var names []string
	for _, k := range c.AccountKeys() {
		if a, _ := c.Account(k); a.Secret != "" && !slices.Contains(names, a.Secret) {
			names = append(names, a.Secret)
		}
	}
	sort.Strings(names)
	return names
}

// HostNames are the names of a hosts table, in order.
func HostNames(hosts map[string]Host) []string {
	names := make([]string, 0, len(hosts))
	for name := range hosts {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// check holds one entry of the table to what it may say.
func (h Host) check(name string) error {
	where := fmt.Sprintf("hosts.%q", name)
	switch {
	case !ValidHostName(name):
		return fmt.Errorf("%s: %q is not a host's name as a remote gives it: lower-case letters, digits, dots, and dashes, such as github.com or gitlab.example.org", where, name)
	case h.Kind != HostGitHub && h.Kind != HostGitLab:
		return fmt.Errorf("%s: kind %q is not one saasy knows; it is %s or %s", where, h.Kind, HostGitHub, HostGitLab)
	case h.Identity != IdentityApp && h.Identity != IdentityToken:
		return fmt.Errorf("%s: identity %q is not one saasy knows; it is %s (an App of your own) or %s (a user's own token, the weaker mode)", where, h.Identity, IdentityApp, IdentityToken)
	case h.Kind == HostGitLab && h.Identity == IdentityApp:
		return fmt.Errorf("%s: a %s host has no App identity; its identity is %s, a project access token or a second account's", where, HostGitLab, IdentityToken)
	case h.Identity == IdentityApp && h.AppClientID == "":
		return fmt.Errorf("%s: app mode needs app_client_id, the App's client ID from its settings page; the App's key comes from the environment, never from this file", where)
	case clientSecretRe.MatchString(h.AppClientID):
		// Not repeated: it may be the secret.
		return fmt.Errorf("%s: app_client_id holds forty hexadecimal digits, the form of an App's client secret, not of its client ID, and is not repeated here. saasy needs no client secret: put the client ID there, which begins with Iv, and if the value was the secret, delete it on the App's settings page", where)
	case h.Identity != IdentityApp && h.AppClientID != "":
		return fmt.Errorf("%s: app_client_id is read for a %s host in app mode alone; remove it, or set identity = %q", where, HostGitHub, IdentityApp)
	case h.AppClientID != "" && !clientIDRe.MatchString(h.AppClientID):
		return fmt.Errorf("%s: app_client_id %q is not a client ID: a GitHub App's begins with Iv and runs to about twenty letters, digits, and dots, as the App's settings page gives it (an OAuth App's begins with Ov, and is not one)", where, h.AppClientID)
	case clientSecretRe.MatchString(h.PublisherAppClientID):
		// Not repeated: it may be the secret.
		return fmt.Errorf("%s: publisher_app_client_id holds forty hexadecimal digits, the form of an App's client secret, not of its client ID, and is not repeated here. saasy needs no client secret: put the publishing App's client ID there, which begins with Iv, and if the value was the secret, delete it on the App's settings page", where)
	case h.Kind != HostGitHub && h.PublisherAppClientID != "":
		return fmt.Errorf("%s: publisher_app_client_id is read for a %s host alone, the publishing App being a GitHub App; remove it", where, HostGitHub)
	case h.PublisherAppClientID != "" && !clientIDRe.MatchString(h.PublisherAppClientID):
		return fmt.Errorf("%s: publisher_app_client_id %q is not a client ID: a GitHub App's begins with Iv and runs to about twenty letters, digits, and dots, as the App's settings page gives it (an OAuth App's begins with Ov, and is not one)", where, h.PublisherAppClientID)
	case h.PublisherAppClientID != "" && h.PublisherAppClientID == h.AppClientID:
		return fmt.Errorf("%s: publisher_app_client_id is app_client_id, the Builders' App's: the publishing App is an App of its own, installed on the public repository and never on a Builder's, so that no run's token reaches a public repository. Register a second App, with Contents write and Metadata read, and Workflows write where the code holds workflow files, and put its client ID here", where)
	case clientSecretRe.MatchString(h.ReviewerAppClientID):
		// Not repeated: it may be the secret.
		return fmt.Errorf("%s: reviewer_app_client_id holds forty hexadecimal digits, the form of an App's client secret, not of its client ID, and is not repeated here. saasy needs no client secret: put the reviewer App's client ID there, which begins with Iv, and if the value was the secret, delete it on the App's settings page", where)
	case h.Kind != HostGitHub && h.ReviewerAppClientID != "":
		return fmt.Errorf("%s: reviewer_app_client_id is read for a %s host alone, saasy's reviewer being a GitHub App; remove it", where, HostGitHub)
	case h.ReviewerAppClientID != "" && !clientIDRe.MatchString(h.ReviewerAppClientID):
		return fmt.Errorf("%s: reviewer_app_client_id %q is not a client ID: a GitHub App's begins with Iv and runs to about twenty letters, digits, and dots, as the App's settings page gives it (an OAuth App's begins with Ov, and is not one)", where, h.ReviewerAppClientID)
	case h.ReviewerAppClientID != "" && (h.ReviewerAppClientID == h.AppClientID || h.ReviewerAppClientID == h.PublisherAppClientID):
		other := "app_client_id, the Builders' App's"
		if h.ReviewerAppClientID == h.PublisherAppClientID {
			other = "publisher_app_client_id, the publishing App's"
		}
		return fmt.Errorf("%s: reviewer_app_client_id is %s: saasy's reviewer is an App of its own, registered with Pull requests write and Metadata read and never Contents write, so that it may request changes and never write code or count toward a merge. Register an App so, and put its client ID here", where, other)
	}
	return nil
}

// PinnedTool is one pinned file.
type PinnedTool struct {
	Version string `toml:"version"`
	Path    string `toml:"path"`
	SHA256  string `toml:"sha256"`
}

var (
	pinVersionRe = regexp.MustCompile(`^v?[0-9]+(\.[0-9]+){1,3}([-+][0-9A-Za-z.+-]{1,40})?$`)
	pinHashRe    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// check holds a pin to the shape `saasy pin set` writes. A pin edited by
// hand into something else is refused at load, not found out at a launch.
func (p *Pin) check() error {
	tools := map[string]PinnedTool{"claude": p.Claude, "sandbox_runtime": p.Runtime, "node": p.Node}
	if p.Codex != nil {
		tools["codex"] = *p.Codex
	}
	for name, tool := range tools {
		switch {
		case !pinVersionRe.MatchString(tool.Version):
			return fmt.Errorf("pin.%s.version %q is not a version number; the pin is written by `saasy pin set`", name, tool.Version)
		case !filepath.IsAbs(tool.Path) || filepath.Clean(tool.Path) != tool.Path:
			return fmt.Errorf("pin.%s.path %q is not a clean absolute path; the pin is written by `saasy pin set`", name, tool.Path)
		case !pinHashRe.MatchString(tool.SHA256):
			return fmt.Errorf("pin.%s.sha256 is not a SHA-256 in lower-case hex; the pin is written by `saasy pin set`", name)
		}
	}
	return nil
}

// Project is one project this machine works on: where its three repos come
// from. The repos live at fixed locations under the project directory; a
// remote is optional and empty means a local-only repo.
type Project struct {
	// RecordsRemote is the git URL of the project's records repo.
	RecordsRemote string `toml:"records_remote"`
	// StudioRemote is the git URL of the project's studio repo.
	StudioRemote string `toml:"studio_remote"`
	// CharterRemote is the git URL of the project's charter.
	CharterRemote string `toml:"charter_remote"`
	// ArchitectGrants are folders on this machine opened to the project's
	// Architect session, beyond its workspace: the Chief's clones of the
	// project's code repos, a Go module cache. They are the machine's own, so
	// they live here and not in the charter, and are rendered into the
	// workspace's settings from it. A grant that is the config root, lies
	// inside it, or holds it is refused: what the session may reach under the
	// root is the settings' to say, above their floor.
	ArchitectGrants []string `toml:"architect_grants,omitempty"`
	// ArchitectReads are folders on this machine the project's Architect
	// session reads and never writes: the Chief's clone of a library of
	// rules, a module cache. Each is held to a grant's rules, and a folder is
	// opened one way: one that is a grant too, or lies inside or holds one, is
	// refused.
	ArchitectReads []string `toml:"architect_reads,omitempty"`

	// LegacyTicketPrefix and LegacyBuilders are what a project registered
	// before the charter existed still holds in this file. Load refuses a
	// config that has either; LoadForInit reads them, for `saasy charter
	// init`, which writes them into the charter and takes them out of here.
	// Nothing else reads them.
	LegacyTicketPrefix string   `toml:"ticket_prefix,omitempty"`
	LegacyBuilders     Builders `toml:"builders,omitempty"`
}

// Legacy reports whether the project still holds keys that belong to its
// charter.
func (p Project) Legacy() bool { return p.LegacyTicketPrefix != "" || len(p.LegacyBuilders) > 0 }

// Grant is a folder of this machine a project's config opens to its
// Architect's session beside saasy's own: an entry of architect_grants, which
// the session reads and writes, or, ReadOnly, one of architect_reads, which
// it reads alone.
type Grant struct {
	Folder   string
	ReadOnly bool
}

// Grants are the project's grants, then its reads, in the order the session
// is handed them.
func (p Project) Grants() []Grant {
	grants := make([]Grant, 0, len(p.ArchitectGrants)+len(p.ArchitectReads))
	for _, dir := range p.ArchitectGrants {
		grants = append(grants, Grant{Folder: dir})
	}
	for _, dir := range p.ArchitectReads {
		grants = append(grants, Grant{Folder: dir, ReadOnly: true})
	}
	return grants
}

// Default is the config init writes: valid, with no projects.
func Default() *Config {
	return &Config{
		SchemaVersion: SchemaVersion,
		LogLevel:      "info",
		Projects:      map[string]Project{},
	}
}

// load reads and validates the config file at path, its grants held against
// the config root, for Read, which finds where the file is. Unknown keys are
// an error, so a typo in the file is reported instead of silently ignored.
// So is a key that belongs to a project's charter: nothing in this file
// overrides the charter. With legacy, for `saasy charter init`, the one
// command that reads a config from before the charter (ReadForInit), a
// project's ticket_prefix and builders are read into its Legacy fields
// instead of being refused, a Builder's harness from vendor, its key then.
func load(path, root string, legacy bool) (*Config, error) {
	// The accounts table is read apart, in either of its shapes
	// (readAccounts).
	var file struct {
		Config
		Accounts toml.Primitive `toml:"accounts"`
	}
	cfg := &file.Config
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, noConfigError{path}
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	md, err := toml.Decode(string(raw), &file)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	// The names directly under [hosts] are hosts' names, dots and all, and
	// Validate holds them to that form, which is in lower case too; those
	// under [prices] are models' IDs, held to theirs.
	if err := checkKeyCase(md, "hosts", "prices"); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := readAccounts(raw, md, file.Accounts, cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := legacyHarness(raw, md, cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var keys []string
	for _, k := range md.Undecoded() {
		if !isLegacyVendor(k) {
			keys = append(keys, k.String())
		}
	}
	if len(keys) > 0 {
		sort.Strings(keys)
		for _, k := range keys {
			if k == "builders" || strings.HasPrefix(k, "builders.") {
				return nil, fmt.Errorf("%s registers builders in a top-level [builders] table; a project's Builders are registered in its charter, as [builders.<name>] in the charter's charter.toml", path)
			}
			if strings.HasSuffix(k, ".setting_sources") {
				return nil, fmt.Errorf("%s sets %s, which saasy no longer reads: a builder run loads its generated settings file and no other, so nothing a repo or a user file holds can add a rule or a hook to it. Remove the line; skills reach a builder from the skills folders", path, k)
			}
			if strings.HasPrefix(k, "hosts.") {
				return nil, fmt.Errorf("%s has keys saasy does not know: %s. A host's table holds kind, identity, app_client_id, publisher_app_client_id, and reviewer_app_client_id and nothing else, and a host's name is written in quotes, as in [hosts.\"github.com\"], since it holds dots", path, strings.Join(keys, ", "))
			}
			if k == "daemon.max_runs" {
				return nil, cli.WithHint(CodeDaemonMaxRunsRetired, fmt.Errorf("%s sets %s, which saasy no longer reads: it counted each project's runs apart", path, k),
					". ", "Put max_builder_lanes_per_machine in its place, which counts the runs of all of this machine's projects together")
			}
			if k == "after_hours.job" {
				return nil, fmt.Errorf("%s sets %s; the jobs for after hours are the project's, each in an [[after_hours]] table of its charter's charter.toml, and this file's [after_hours] holds start and end alone", path, k)
			}
			if strings.HasPrefix(k, "accounts.") && strings.HasSuffix(k, ".server") {
				return nil, fmt.Errorf("%s has keys saasy does not know: %s. An account's server is the table's first key, [accounts.<server>.<name>], and its entry names no server: remove the line", path, strings.Join(keys, ", "))
			}
		}
		return nil, fmt.Errorf("%s has keys saasy does not know: %s (a typo, or a newer config format than this binary)", path, strings.Join(keys, ", "))
	}
	if cfg.Projects == nil {
		cfg.Projects = map[string]Project{}
	}
	if cfg.root, err = filepath.Abs(root); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	// A cap written as zero is not a cap left out: a daemon that starts no
	// run is not what anyone wrote `max_builder_lanes_per_machine = 0` for.
	if md.IsDefined("daemon", "max_builder_lanes_per_machine") && cfg.Daemon.MaxBuilderLanesPerMachine < 1 {
		return nil, fmt.Errorf("%s: daemon.max_builder_lanes_per_machine is %d; the cap is a number of Builder lanes of this machine above zero. Remove the line to get the default, %d", path, cfg.Daemon.MaxBuilderLanesPerMachine, DefaultMaxBuilderLanesPerMachine)
	}
	if md.IsDefined("daemon", "max_ci_lanes_per_machine") && cfg.Daemon.MaxCILanesPerMachine < 1 {
		return nil, fmt.Errorf("%s: daemon.max_ci_lanes_per_machine is %d; the cap is a number of CI lanes of this machine above zero. Remove the line to get the default, %d", path, cfg.Daemon.MaxCILanesPerMachine, DefaultMaxCILanesPerMachine)
	}
	// Nor is an empty time one left out.
	for key, text := range map[string]string{"start": cfg.AfterHours.Start, "end": cfg.AfterHours.End} {
		if text == "" && md.IsDefined("after_hours", key) {
			return nil, fmt.Errorf("%s: %w", path, notAClock(key, text))
		}
	}
	// Nor is a hosts table with no host a table left out: it would read as
	// github.com in token mode, which is not what an empty table says.
	if md.IsDefined("hosts") && len(cfg.Hosts) == 0 {
		return nil, fmt.Errorf("%s: [hosts] names no host. Name each as [hosts.\"<name>\"] with its kind and identity, or remove the table to get %s in %s mode", path, GitHubCom, IdentityToken)
	}
	// A price replaces saasy's entry for its model whole, so a rate left out
	// would be read as free.
	for _, model := range slices.Sorted(maps.Keys(cfg.Prices)) {
		for _, key := range PriceKeys {
			if !md.IsDefined("prices", model, key) {
				return nil, fmt.Errorf("%s: prices.%q names no %s; an entry replaces saasy's price of the model whole, so it names all of %s", path, model, key, strings.Join(PriceKeys, ", "))
			}
		}
	}
	var moved []string
	for pname, p := range cfg.Projects {
		if p.Legacy() || md.IsDefined("projects", pname, "ticket_prefix") || md.IsDefined("projects", pname, "builders") {
			moved = append(moved, pname)
		}
		for name, b := range p.LegacyBuilders {
			// A limit written as zero is not a limit left out: only the file
			// can tell the two apart, so it is checked here.
			if key, zero := b.Limits.WrittenAsZero(func(key string) bool {
				return md.IsDefined("projects", pname, "builders", name, "limits", key)
			}); zero {
				return nil, fmt.Errorf("%s: project %q, builder %q: %s", path, pname, name, ZeroLimit(key))
			}
			// So is a cap, as the charter's own read holds it, so that
			// `charter init` never commits a charter that read refuses.
			if key, zero := b.Caps.WrittenAsZero(func(key string) bool {
				return md.IsDefined("projects", pname, "builders", name, "caps", key)
			}); zero {
				return nil, fmt.Errorf("%s: project %q, builder %q: %s", path, pname, name, ZeroCap(key))
			}
			if b.Kind == "" {
				b.Kind = KindCode
				p.LegacyBuilders[name] = b
			}
		}
	}
	if len(moved) > 0 && !legacy {
		sort.Strings(moved)
		return nil, fmt.Errorf("%s holds ticket_prefix or builders under project %s. Both are the project's own and now live in its charter, not in a machine's config. Run `saasy charter init --project %s`: it writes them into the charter, commits and pushes it, and rewrites this file without them", path, strings.Join(moved, ", "), moved[0])
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// oldAccount is an entry of the accounts table in the shape before the
// server was its first key: [accounts.<name>] with its server.
type oldAccount struct {
	Server string `toml:"server"`
	Kind   string `toml:"kind"`
	Secret string `toml:"secret"`
}

// readAccounts reads the accounts table of the file raw, prim as md decoded
// it, into cfg in either shape: the server first, [accounts.<server>.<name>],
// or the shape before it, [accounts.<name>] with its server, read as the
// first, each account keeping its name, kind, and secret, and said in cfg
// (oldAccounts) so that Move writes the file again in the new shape. An entry
// is of the old shape where it holds a value of its own, and of the new where
// every name under it is a table. A file that holds both shapes is refused,
// naming an entry of each, and so is an old entry on a server saasy does not
// know, and then an account of a kind saasy has removed (Account.removed),
// before any key is refused. A key either shape does not have, a plan
// login's account_id among them, stays undecoded, which load refuses after.
func readAccounts(raw []byte, md toml.MetaData, prim toml.Primitive, cfg *Config) error {
	if err := readAccountsIn(raw, md, prim, cfg); err != nil {
		return err
	}
	for _, k := range cfg.AccountKeys() {
		a, _ := cfg.Account(k)
		if err := a.removed(k); err != nil {
			return err
		}
	}
	return nil
}

// readAccountsIn is readAccounts' read of the table in either shape.
func readAccountsIn(raw []byte, md toml.MetaData, prim toml.Primitive, cfg *Config) error {
	if !md.IsDefined("accounts") {
		return nil
	}
	var probe struct {
		Accounts map[string]map[string]any `toml:"accounts"`
	}
	if _, err := toml.Decode(string(raw), &probe); err != nil {
		return fmt.Errorf("the accounts table is written as [accounts.<server>.<name>], each with its kind: %w", err)
	}
	var old, now []string
	for _, top := range slices.Sorted(maps.Keys(probe.Accounts)) {
		for _, under := range slices.Sorted(maps.Keys(probe.Accounts[top])) {
			if _, table := probe.Accounts[top][under].(map[string]any); table {
				now = append(now, "[accounts."+top+"."+under+"]")
			} else if !slices.Contains(old, "[accounts."+top+"]") {
				old = append(old, "[accounts."+top+"]")
			}
		}
	}
	if len(old) > 0 && len(now) > 0 {
		return fmt.Errorf("the accounts table is written in two shapes: %s in the one before this saasy's, its server a key of the entry, and %s in this one, [accounts.<server>.<name>]. Write each account once, as [accounts.<server>.<name>] with its kind and its secret and no server, and remove the other", old[0], now[0])
	}
	if len(old) == 0 {
		return md.PrimitiveDecode(prim, &cfg.Accounts)
	}
	var entries map[string]oldAccount
	if err := md.PrimitiveDecode(prim, &entries); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		e := entries[name]
		if serverKinds[e.Server] == nil {
			return fmt.Errorf("[accounts.%s], written in the shape before this saasy's, names server %q, which is not one saasy knows; the servers are %s. Write it as [accounts.<server>.%s] with its kind and no server", name, e.Server, strings.Join(ServerNames(), " and "), name)
		}
		cfg.SetAccount(AccountKey{Server: e.Server, Name: name}, Account{Kind: e.Kind, Secret: e.Secret})
	}
	cfg.oldAccounts = true
	return nil
}

// noConfigError is a config file that is not there, which is
// fs.ErrNotExist.
type noConfigError struct{ path string }

func (e noConfigError) Error() string {
	return fmt.Sprintf("no config at %s: run `saasy init` to create the layout", e.path)
}

func (noConfigError) Is(target error) bool { return target == fs.ErrNotExist }

// isLegacyVendor reports whether k is projects.<p>.builders.<b>.vendor: a
// Builder's harness in a config from before the charter, by the key's name
// then, which legacyHarness reads.
func isLegacyVendor(k toml.Key) bool {
	return len(k) == 5 && k[0] == "projects" && k[2] == "builders" && k[4] == "vendor"
}

// legacyHarness sets the harness of each Builder a config from before the
// charter registers from its vendor key, so that `saasy charter init` writes
// it into the charter as harness. A Builder that writes both is refused.
func legacyHarness(raw []byte, md toml.MetaData, cfg *Config) error {
	var old struct {
		Projects map[string]struct {
			Builders map[string]struct {
				Vendor string `toml:"vendor"`
			} `toml:"builders"`
		} `toml:"projects"`
	}
	if _, err := toml.Decode(string(raw), &old); err != nil {
		return err
	}
	for pname, p := range old.Projects {
		for bname, b := range p.Builders {
			if !md.IsDefined("projects", pname, "builders", bname, "vendor") {
				continue
			}
			if md.IsDefined("projects", pname, "builders", bname, "harness") {
				return fmt.Errorf("project %q, builder %q writes both vendor and harness, which are one key under two names: harness is its name now; remove vendor", pname, bname)
			}
			builder := cfg.Projects[pname].LegacyBuilders[bname]
			builder.Harness = b.Vendor
			cfg.Projects[pname].LegacyBuilders[bname] = builder
		}
	}
	return nil
}

// keyRe is what one name of a key may be made of.
var keyRe = regexp.MustCompile(`^[a-z0-9_-]+$`)

// CheckKeyCase refuses a file that writes a key with anything but lower-case
// ASCII letters, digits, an underscore, or a dash. The decoder matches a key
// to a field under Unicode's case folding, and everything that asks whether
// the file holds a key asks by the name as saasy spells it: a key written
// as Ticket_Prefix, or with a letter that only folds to the right one,
// would be read and not seen. Every key saasy has is made of those
// characters, and so are the names of projects and Builders, which are keys
// too.
func CheckKeyCase(md toml.MetaData) error { return checkKeyCase(md) }

// checkKeyCase is CheckKeyCase with the names directly under the top-level
// tables named tables left to the caller: they name something else than a
// key, and the decoder does not fold the case of a map's key as it does a
// field's.
func checkKeyCase(md toml.MetaData, tables ...string) error {
	for _, k := range md.Keys() {
		for i, name := range k {
			if i == 1 && slices.Contains(tables, k[0]) {
				continue
			}
			if !keyRe.MatchString(name) {
				return fmt.Errorf("the key %s is written with a capital letter, or with a character a key does not have; every key saasy reads, and every name of a project or a builder, is made of lower-case letters, digits, underscores, and dashes", k.String())
			}
		}
	}
	return nil
}

// Validate checks the invariants the rest of the code relies on. Every
// message says which entry is wrong and what would be accepted.
func (c *Config) Validate() error {
	if c.SchemaVersion != SchemaVersion {
		return fmt.Errorf("schema_version is %d; this binary reads version %d", c.SchemaVersion, SchemaVersion)
	}
	if _, err := ParseLogLevel(c.LogLevel); err != nil {
		return err
	}
	if c.Pin != nil {
		if err := c.Pin.check(); err != nil {
			return err
		}
	}
	if c.Daemon.MaxBuilderLanesPerMachine < 0 {
		return fmt.Errorf("daemon.max_builder_lanes_per_machine is %d; the cap is a number of Builder lanes of this machine above zero", c.Daemon.MaxBuilderLanesPerMachine)
	}
	if c.Daemon.MaxCILanesPerMachine < 0 {
		return fmt.Errorf("daemon.max_ci_lanes_per_machine is %d; the cap is a number of CI lanes of this machine above zero", c.Daemon.MaxCILanesPerMachine)
	}
	if _, err := c.AfterHours.Hours(); err != nil {
		return err
	}
	for _, dir := range c.DenyRead {
		if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == string(filepath.Separator) {
			return fmt.Errorf("deny_read entry %q must be the absolute path of a folder, written plainly (no trailing slash, no dot-dot) and not the whole disk; a builder session is refused every read under it", dir)
		}
	}
	for _, name := range HostNames(c.Hosts) {
		if err := c.Hosts[name].check(name); err != nil {
			return err
		}
	}
	if dir := c.CredentialsDir; dir != "" && (!filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == string(filepath.Separator)) {
		return fmt.Errorf("credentials_dir %q must be the absolute path of a folder, written plainly (no trailing slash, no dot-dot) and not the whole disk; leave it out for %s", dir, filepath.Join(c.root, "credentials"))
	}
	for _, server := range slices.Sorted(maps.Keys(c.Accounts)) {
		if serverKinds[server] == nil {
			return fmt.Errorf("accounts.%s: server %q is not one saasy knows; the servers are %s, the table's first key: [accounts.<server>.<name>]", server, server, strings.Join(ServerNames(), " and "))
		}
	}
	for _, k := range c.AccountKeys() {
		a, _ := c.Account(k)
		if err := a.check(k); err != nil {
			return err
		}
	}
	for _, model := range slices.Sorted(maps.Keys(c.Prices)) {
		if err := c.Prices[model].check(model); err != nil {
			return err
		}
	}
	for name, p := range c.Projects {
		if err := validateProjectName(name); err != nil {
			return err
		}
		// A remote is a URL or an absolute path: it means the same place from
		// whatever folder saasy is started in (vcs.CheckRemote).
		for key, remote := range map[string]string{"records_remote": p.RecordsRemote, "studio_remote": p.StudioRemote, "charter_remote": p.CharterRemote} {
			if err := vcs.CheckRemote(remote); err != nil {
				return fmt.Errorf("project %q, %s: %w", name, key, err)
			}
		}
		for _, grant := range p.ArchitectGrants {
			if err := CheckGrant(grant, c.root); err != nil {
				return fmt.Errorf("project %q, architect_grants: %w", name, err)
			}
		}
		// A read is held to a grant's rules, with a grant's words: it is a
		// grant that opens no writes.
		for _, read := range p.ArchitectReads {
			if err := CheckGrant(read, c.root); err != nil {
				return fmt.Errorf("project %q, architect_reads: %w", name, err)
			}
		}
		if err := openedOneWay(p.ArchitectGrants, p.ArchitectReads); err != nil {
			return fmt.Errorf("project %q: %w", name, err)
		}
		// What `saasy charter init` is about to move is held to the rules it
		// had when it was written, so the charter it makes is a valid one.
		if !p.Legacy() {
			continue
		}
		if err := CheckTicketPrefix(p.LegacyTicketPrefix); err != nil {
			return fmt.Errorf("project %q: %w", name, err)
		}
		if err := p.LegacyBuilders.Validate(); err != nil {
			return fmt.Errorf("project %q: %w", name, err)
		}
	}
	return nil
}

// CheckGrant holds one Architect grant, or one read, a grant that opens no
// writes, to what a grant may be: the absolute path of a folder, written
// plainly, that is not the config root, does not lie inside it, and does not
// hold it. The root is where the charter, the
// records, the studio's git folder, and this file live; the workspace's
// settings say what of it the session may reach, above their floor, and a
// grant must not be able to open it from the side. root is the config root as
// the file was read from; with none known, every grant is refused, since none
// can be judged.
func CheckGrant(grant, root string) error {
	if !filepath.IsAbs(grant) || filepath.Clean(grant) != grant || grant == string(filepath.Separator) {
		return fmt.Errorf("grant %q must be the absolute path of a folder, written plainly (no trailing slash, no dot-dot) and not the whole disk; the Architect's session is opened to it", grant)
	}
	if root == "" {
		return fmt.Errorf("grant %q cannot be judged: the config root it is held against is not known", grant)
	}
	root = filepath.Clean(root)
	const why = ", which no grant may open to the Architect's session: what it may reach there is the workspace settings' to say, above their floor"
	switch relation(grant, root) {
	case "is":
		return fmt.Errorf("grant %q is the config root"+why, grant)
	case "inside":
		return fmt.Errorf("grant %q lies inside the config root %s"+why, grant, root)
	case "holds":
		return fmt.Errorf("grant %q holds the config root %s"+why, grant, root)
	}
	return nil
}

// openedOneWay refuses a read that is a grant too, lies inside one, or holds
// one, judged as a grant is against the root (relation): by the paths as
// written and by where they lead. A grant opens a folder to writes and a read
// never does, so a folder is opened one way.
func openedOneWay(grants, reads []string) error {
	for _, read := range reads {
		for _, grant := range grants {
			how := map[string]string{"is": "is the same folder as", "inside": "lies inside", "holds": "holds"}[relation(read, grant)]
			if how != "" {
				return fmt.Errorf("architect_reads entry %q %s the architect_grants entry %q: a grant opens a folder to the Architect's session's writes and a read never does, and a folder is opened one way. Take it out of one of the two", read, how, grant)
			}
		}
	}
	return nil
}

// RootRelation says how a folder stands to the config root, as a grant is
// judged (relation): `saasy architect` holds saasy's own folders of the
// session to it by where they lead.
func RootRelation(dir, root string) string { return relation(dir, filepath.Clean(root)) }

// relation says how a grant stands to the root, or a read to a grant: "is",
// "inside", "holds", or "" for none of them. It is judged twice: by the two paths as written, and
// by the folders they lead to on disk where both exist, since on a disk
// that does not mind the case of a name, or through a link, two different
// spellings are one folder. Either judgement is enough to refuse.
func relation(grant, root string) string {
	if r := relationByPath(grant, root); r != "" {
		return r
	}
	// As the two lead on disk: every link resolved, then the same question;
	// then, for a disk that does not mind the case of a name, the grant and
	// each folder above it against the root, and the root and each folder
	// above it against the grant.
	realGrant, err := filepath.EvalSymlinks(grant)
	if err != nil {
		return ""
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return ""
	}
	if r := relationByPath(realGrant, realRoot); r != "" {
		return r
	}
	rootInfo, err := os.Stat(realRoot)
	if err != nil {
		return ""
	}
	if up := ancestorsTo(realGrant, rootInfo); up >= 0 {
		if up == 0 {
			return "is"
		}
		return "inside"
	}
	if grantInfo, err := os.Stat(realGrant); err == nil && ancestorsTo(realRoot, grantInfo) > 0 {
		return "holds"
	}
	return ""
}

// relationByPath is relation for two paths as written.
func relationByPath(grant, root string) string {
	sep := string(filepath.Separator)
	switch {
	case grant == root:
		return "is"
	case strings.HasPrefix(grant, root+sep):
		return "inside"
	case strings.HasPrefix(root, grant+sep):
		return "holds"
	}
	return ""
}

// ancestorsTo walks from path up to the disk's root and returns how many
// steps up the folder that is target lies, or -1 when none is.
func ancestorsTo(path string, target os.FileInfo) int {
	for steps := 0; ; steps++ {
		if info, err := os.Stat(path); err == nil && os.SameFile(info, target) {
			return steps
		}
		parent := filepath.Dir(path)
		if parent == path {
			return -1
		}
		path = parent
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func validateProjectName(name string) error {
	if !projectNameRe.MatchString(name) {
		return fmt.Errorf("project name %q must be 1 to 32 lowercase letters, digits, or dashes, starting with a letter (it becomes a directory name)", name)
	}
	return nil
}

// ParseLogLevel maps the config string to a slog level. Empty means info.
func ParseLogLevel(s string) (slog.Level, error) {
	if s == "" {
		return slog.LevelInfo, nil
	}
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(s)); err != nil {
		return 0, fmt.Errorf("log_level %q must be one of debug, info, warn, error", s)
	}
	return lvl, nil
}
