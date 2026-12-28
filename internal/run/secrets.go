package run

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The variables a run takes its secrets from: what each host of the
// machine's hosts table needs in its mode, a
// GitHub token, a GitHub App's private key, by value or from the file a
// variable names, and a GitLab token. A Claude Builder's login on an api_key
// account is the account's secret, read by the name the account gives
// (AccountsFromEnv), and handed to its session in EnvAPIKey, where Claude
// Code reads it. A Codex Builder's is its openai api_key account's secret,
// read the same way, and handed to the run's broker alone (BrokerKey). A
// subscription account names no secret: its session runs on Claude Code's
// own login in the account's folder and is handed no login variable.
const (
	EnvAPIKey           = "ANTHROPIC_API_KEY"
	EnvGitHubToken      = "GH_TOKEN"
	EnvGitHubAppKey     = "SAASY_GITHUB_APP_KEY"
	EnvGitHubAppKeyFile = "SAASY_GITHUB_APP_KEY_FILE"
	EnvGitLabToken      = "GITLAB_TOKEN"
)

// EnvSetupToken is the variable Claude Code reads a Claude plan's long-lived
// setup token from: a login saasy no longer stores or hands on. It and its
// _FILE variable are taken out of saasy's own environment unread at every
// command's start (ScrubSetupToken), and it stays among EnvNames, never
// inherited by the daemon's children or the Architect's session, so that one
// left in a person's shell reaches no program saasy starts: the Architect's
// session, handed the person's environment, would log in with it in place of
// the person's own login.
const EnvSetupToken = "CLAUDE_CODE_OAUTH_TOKEN"

// ScrubSetupToken takes EnvSetupToken and its _FILE variable out of saasy's
// own environment, unread: what the root's start does first for every
// command that runs, one that publishes among them.
func ScrubSetupToken() error { return scrubNames([]string{EnvSetupToken}) }

// The variables of the publishing App's private key, by value or from the
// file the second names: no run's secret, since the publishing App alone may
// push to a public repository. A command that publishes reads them
// (PublisherFromEnv); every other command takes them out unread at its start.
const (
	EnvGitHubPublisherKey     = "SAASY_GITHUB_PUBLISHER_KEY"
	EnvGitHubPublisherKeyFile = "SAASY_GITHUB_PUBLISHER_KEY_FILE"
)

// The variables of saasy's reviewer App's private key, by value or from the
// file the second names: the daemon's alone, which `saasy serve` reads
// (ReviewerFromEnv) and hands to no run, no child, and no session; every
// other command takes them out unread at its start (ScrubReviewer).
const (
	EnvGitHubReviewerKey     = "SAASY_GITHUB_REVIEWER_KEY"
	EnvGitHubReviewerKeyFile = "SAASY_GITHUB_REVIEWER_KEY_FILE"
)

// EnvNames are the variables SecretsFromEnv takes out of saasy's own
// environment whatever they hold, and the daemon's children never inherit:
// the hosts' secrets, the one an api_key account's key is handed in, the
// setup token's, read by nothing, the publishing App's key, which no run
// reads, and the reviewer App's, which serve reads before them.
var EnvNames = []string{EnvSetupToken, EnvAPIKey, EnvGitHubToken, EnvGitHubAppKey, EnvGitHubAppKeyFile, EnvGitLabToken, EnvGitHubPublisherKey, EnvGitHubPublisherKeyFile, EnvGitHubReviewerKey, EnvGitHubReviewerKeyFile}

// ToolTokenNames are the variables the code-host CLIs the Architect's session
// is denied by name read a token or a password from, each by the exact name
// its tool documents, beyond EnvGitHubToken and EnvGitLabToken, which are
// saasy's own: gh's GITHUB_TOKEN, GH_ENTERPRISE_TOKEN, and
// GITHUB_ENTERPRISE_TOKEN; hub's GITHUB_TOKEN and GITHUB_PASSWORD; glab's
// GITLAB_ACCESS_TOKEN and OAUTH_TOKEN; lab's LAB_CORE_TOKEN and CI_JOB_TOKEN.
// saasy reads none of them, so they are a list of their own and never among
// EnvNames: `saasy architect` alone leaves them out of what it hands the
// harness and tmux, by these exact names and no other, since in the session a
// spelling of one of those tools that its rules do not match would otherwise
// act with the person's token. No read of saasy's secrets uses this list,
// nor the environment the daemon hands its children.
var ToolTokenNames = []string{"GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GITHUB_PASSWORD", "GITLAB_ACCESS_TOKEN", "OAUTH_TOKEN", "LAB_CORE_TOKEN", "CI_JOB_TOKEN"}

// LoginVar is the variable a Claude session reads the secret of an
// anthropic account of kind in: EnvAPIKey for api_key, and none for any
// other, a subscription account naming no secret.
func LoginVar(kind string) string {
	if kind == config.AccountAPIKey {
		return EnvAPIKey
	}
	return ""
}

// SecretsHelp is the table of a run's secrets, for the help of `run` and of
// `serve`.
const SecretsHelp = `  <the account's secret>     a Claude builder's login on an API key: the
                             secret its account names in the machine's
                             config, [accounts.anthropic.<name>] with kind =
                             "api_key" and secret = "<NAME>", read from the
                             variable <NAME>, the file <NAME>_FILE names, or
                             the credentials folder's secrets/<NAME>; its
                             session gets it as ANTHROPIC_API_KEY. An
                             account of kind = "subscription" names no
                             secret: Claude Code keeps its own login in the
                             account's folder, logins/claude/<name> under
                             saasy's root, which saasy login claude <name>
                             makes and signs in and saasy never reads, and
                             its session runs on that folder. A codex
                             builder's login is an OpenAI API key, the
                             secret of [accounts.openai.<name>] with kind =
                             "api_key", found the same way, which the run's
                             broker adds to its requests: no session holds
                             it, in a variable or a file; or with kind =
                             "subscription", Sign in with ChatGPT, no secret:
                             the run's broker reads the account's latest
                             access token from the credentials folder's
                             chatgpt/, which saasy login chatgpt <name>
                             signs in and saasy serve renews
  CLAUDE_CODE_OAUTH_TOKEN    never read: a Claude plan's setup token is no
                             login saasy takes, so the variable is taken
                             out of saasy's environment at the start and
                             reaches no session
  GH_TOKEN                   a GitHub token that may push to the builder's
                             repository and open pull requests on it:
                             Contents write, since the branch is pushed with
                             it, and Pull requests write (a classic token:
                             the repo scope); a github host in token mode
  SAASY_GITHUB_APP_KEY       the GitHub App's private key, PEM, or
  SAASY_GITHUB_APP_KEY_FILE  the absolute path of a plain file that holds it,
                             read once at start, whole, at most 16 KiB; the
                             file itself may not be a link and must have one
                             name and be its owner's alone (chmod 600); and
                             not both: a github host in app mode
  GITLAB_TOKEN               a GitLab project access token, or a second
                             account's token: a gitlab host`

// HostsHelp says how the hosts table is read, for the same helps.
const HostsHelp = `Which hosts there are, and the identity a run takes on each, is the
machine's config: a [hosts."<name>"] table per host, with kind (github or
gitlab), identity (app or token), and for a github host in app mode
app_client_id, the App's client ID. A config with no hosts table is read as
github.com in token mode, as saasy ran before the table, so nothing changes
until you write one. A builder whose remote is on a host the table does not
name is refused before the claim. In app mode on github.com a run is the App:
it is refused before the claim when GitHub does not take the App's key or the
App is not installed on the builder's repository, and before each stage that
calls GitHub it mints a token for that repository alone, with contents write,
pull requests write, and metadata read, renewed within five minutes of its
hour's end. The GitLab adapter is not built yet: a gitlab host is refused
before the claim, once the secret its mode needs is found set.

A github host may also name publisher_app_client_id, the client ID of a
publishing App of its own, in either mode, registered with Contents write and
Metadata read, and Workflows write where the code holds workflow files. A run
never uses it: its key, SAASY_GITHUB_PUBLISHER_KEY or the file
SAASY_GITHUB_PUBLISHER_KEY_FILE names, is taken out of the environment unread
at the start of every command that runs but one that publishes, and is never
handed to a run. A help, a flag, or an argument count saasy refuses ends saasy
before any command runs, with nothing started.

A github host may also name reviewer_app_client_id, the client ID of saasy's
reviewer, an App of its own, in either mode, registered with Pull requests
write and Metadata read and never Contents write. A run never uses it, and
its key is never handed to a run: SAASY_GITHUB_REVIEWER_KEY or the file
SAASY_GITHUB_REVIEWER_KEY_FILE names, variables saasy serve alone reads and
every other command's start takes out of the environment unread, or the
credentials folder's secrets/SAASY_GITHUB_REVIEWER_KEY, which saasy serve
reads where neither is set and saasy credentials list names.`

// minToken is the shortest value taken for a token, in bytes, as len counts
// it. Every vendor's token is several times longer; a shorter value is a
// mistake in the environment, and a search for it in a branch would match by
// chance.
const minToken = 20

// maxKeyFile bounds the file the App's key is read from: a PEM key of 4096
// bits is under four kibibytes.
const maxKeyFile = 16 << 10

// keyNames names one App's private key in what saasy says of it: the variable
// that holds it, the variable that names its file, and the key in words. The
// Builders' App's and the publishing App's are read and judged alike, each
// said by its own names.
type keyNames struct{ value, file, what string }

var (
	buildersKey  = keyNames{EnvGitHubAppKey, EnvGitHubAppKeyFile, "the GitHub App's private key"}
	publisherKey = keyNames{EnvGitHubPublisherKey, EnvGitHubPublisherKeyFile, "the publishing App's private key"}
	reviewerKey  = keyNames{EnvGitHubReviewerKey, EnvGitHubReviewerKeyFile, "the reviewer App's private key"}
)

// Secrets are what a run holds that must not leave this machine in a
// Builder's branch or a pull request's text. A secret not set is empty.
type Secrets struct {
	// Login is the secret a Claude run's session logs in with, its Builder's
	// api_key account's, and LoginVar the variable the session gets it in,
	// EnvAPIKey (LoginVar's function): from the daemon's pipe, or from
	// Accounts once the run knows its Builder (claudeLogin). Empty for a Codex
	// run, whose login is the broker's, for a run on a subscription account,
	// whose login saasy never holds, and for serve, which holds every
	// account's in Accounts.
	Login    runner.Secret
	LoginVar string
	// BrokerKey is a Codex run's login, its Builder's openai api_key account's
	// key, which the run hands its broker alone and no session holds in any
	// variable: from the daemon's pipe, in a field of its own, or from
	// Accounts once the run knows its Builder (codexRun). Empty for every
	// other run, and for serve.
	BrokerKey runner.Secret
	// Accounts are the secrets of the machine's accounts, on either server, by
	// the name each account gives its secret (config.Config.AccountSecrets),
	// each found where every secret by name is (AccountsFromEnv, FromFolder).
	Accounts map[string]runner.Secret
	GitHub   runner.Secret
	// GitHubAppKey is the GitHub App's private key, PEM, whichever of its
	// two variables it came from.
	GitHubAppKey runner.Secret
	GitLab       runner.Secret
	// GitHubPublisherKey is the publishing App's private key, PEM, which a
	// command that publishes alone reads (PublisherFromEnv). SecretsFromEnv
	// never reads it, a run's pipe has no place for it, and SecretSources
	// does not name it, so a run and the daemon never hold it.
	GitHubPublisherKey runner.Secret
	// GitHubReviewerKey is saasy's reviewer App's private key, PEM, whose
	// variables serve alone reads (ReviewerFromEnv), and whose copy in the
	// credentials folder serve reads and `credentials list` names: ForAccount
	// and the pipe name no place for it, so no run holds it.
	GitHubReviewerKey runner.Secret
	// closed names the secrets the credentials folder holds sealed while it
	// was closed (FromClosed), which Check's refusal of a missing one says.
	// No unexported field holds a secret's value: fmt prints one as it is
	// (repo gotchas).
	closed []string
	// accountNames are the names AccountsFromEnv was given, which FromFolder
	// looks for too.
	accountNames []string
	// loginFiles is the path EnvAPIKey's _FILE variable held before
	// SecretsFromEnv took it out, by the secret's name, which AccountsFromEnv
	// reads as any other name's.
	loginFiles map[string]string
}

// SecretsFromEnv reads the run's secrets from saasy's own environment, and
// the App's key from the file EnvGitHubAppKeyFile names when it is set, and
// removes every variable of EnvNames and its _FILE variable from the
// environment before anything else, what EnvAPIKey held, and the path its
// _FILE variable held, kept by its name: AccountsFromEnv then reads and
// removes the accounts' secrets the config names, that one judged as any
// other name, and keeps those alone. EnvSetupToken and its _FILE variable are
// removed unread. Every process saasy starts afterwards (git and the ssh it
// starts, a prefetch command, the tools asked for their version) inherits an
// environment that does not hold them. The session is handed its login by
// name; a host's secret goes to no process at all, only into the requests
// saasy's own client sends (codehost.Client). Whether the ones the hosts
// table needs are there is the run's to judge (Check).
func SecretsFromEnv() (Secrets, error) {
	s := Secrets{
		GitHub:       runner.Secret(os.Getenv(EnvGitHubToken)),
		GitHubAppKey: runner.Secret(strings.TrimSpace(os.Getenv(EnvGitHubAppKey))),
		GitLab:       runner.Secret(os.Getenv(EnvGitLabToken)),
		Accounts:     map[string]runner.Secret{},
		loginFiles:   map[string]string{},
	}
	if v := strings.TrimSpace(os.Getenv(EnvAPIKey)); v != "" {
		s.Accounts[EnvAPIKey] = runner.Secret(v)
	}
	if f := os.Getenv(EnvAPIKey + fileSuffix); f != "" {
		s.loginFiles[EnvAPIKey] = f
	}
	keyFile := os.Getenv(EnvGitHubAppKeyFile)
	if err := scrubEnv(); err != nil {
		return Secrets{}, err
	}
	if keyFile == "" {
		return s, nil
	}
	if s.GitHubAppKey != "" {
		return Secrets{}, fmt.Errorf("%s and %s are both set: the App's key is read from one of them. Unset the one you do not mean", EnvGitHubAppKey, EnvGitHubAppKeyFile)
	}
	key, err := readKeyFile(buildersKey, keyFile)
	if err != nil {
		return Secrets{}, err
	}
	s.GitHubAppKey = key
	return s, nil
}

// PublisherFromEnv is the one read of a command that publishes, made before
// the command starts anything. It reads two secrets and no third: the
// publishing App's key, which pushes to the public repository; and the secret
// that builders, the hosts table's entry of the host of the Builder's
// repository, needs in its mode to fetch the private one: the Builders' App's
// key in app mode, GH_TOKEN in token mode, GITLAB_TOKEN on a gitlab host. An
// App's key is read from its variable or from the file its _FILE variable
// names, as a run reads the Builders' App's, never from both. Both secrets
// are read before either is taken out of the environment; then every
// variable of EnvNames is taken out of saasy's own environment at once, read
// or not, a refused one too, so that nothing the command starts holds one.
// The Claude login is never read, and the accounts' secrets are taken out by
// the root's start, the command reading none of them. Each key stays with its
// own App: the Builders' App is never installed on a public repository and
// the publishing App never on a Builder's, so each App's token works on its
// own side alone. Its two sources say where each was found, FromNowhere for
// one the credentials folder is then looked in for (FromFolder), and
// CheckPublisher then judges both.
func PublisherFromEnv(builders config.Host) (Secrets, []Source, error) {
	pubValue := strings.TrimSpace(os.Getenv(EnvGitHubPublisherKey))
	pubFile := os.Getenv(EnvGitHubPublisherKeyFile)
	var name, value, file string
	switch {
	case builders.Kind == config.HostGitHub && builders.Identity == config.IdentityApp:
		name, value, file = EnvGitHubAppKey, strings.TrimSpace(os.Getenv(EnvGitHubAppKey)), os.Getenv(EnvGitHubAppKeyFile)
	case builders.Kind == config.HostGitHub && builders.Identity == config.IdentityToken:
		name, value = EnvGitHubToken, os.Getenv(EnvGitHubToken)
	case builders.Kind == config.HostGitLab:
		name, value = EnvGitLabToken, os.Getenv(EnvGitLabToken)
	}
	if err := scrubEnv(); err != nil {
		return Secrets{}, nil, err
	}
	if name == "" {
		return Secrets{}, nil, fmt.Errorf("the Builder's repository is on a %q host in %q mode, which saasy does not serve; the machine's config is checked when it is read, so this is a mistake in how the command was started", builders.Kind, builders.Identity)
	}
	var s Secrets
	pub, pubFrom, err := keyFrom(publisherKey, pubValue, pubFile)
	if err != nil {
		return Secrets{}, nil, err
	}
	s.GitHubPublisherKey = pub
	from := FromNowhere
	switch name {
	case EnvGitHubAppKey:
		if s.GitHubAppKey, from, err = keyFrom(buildersKey, value, file); err != nil {
			return Secrets{}, nil, err
		}
	case EnvGitHubToken:
		s.GitHub = runner.Secret(value)
	case EnvGitLabToken:
		s.GitLab = runner.Secret(value)
	}
	if from == FromNowhere && value != "" {
		from = FromEnvironment
	}
	return s, []Source{{Name: EnvGitHubPublisherKey, From: pubFrom}, {Name: name, From: from}}, nil
}

// keyFrom is the App's key k names from the values its two variables held,
// value and the path of its file, never both, and where it was found:
// FromEnvironment, k's file variable, or FromNowhere where neither was set.
func keyFrom(k keyNames, value, path string) (runner.Secret, string, error) {
	switch {
	case value != "" && path != "":
		return "", "", fmt.Errorf("%s and %s are both set: %s is read from one of them. Unset the one you do not mean", k.value, k.file, k.what)
	case value != "":
		return runner.Secret(value), FromEnvironment, nil
	case path != "":
		key, err := readKeyFile(k, path)
		if err != nil {
			return "", "", err
		}
		return key, k.file, nil
	}
	return "", FromNowhere, nil
}

// ScrubPublisher takes the publishing App's key's two variables out of
// saasy's own environment, unread: what the root's start does first for
// every command that runs but one that publishes, which reads them
// (PublisherFromEnv). A help, a flag, or an argument count saasy refuses ends
// saasy before any command runs, so before this, with nothing started.
func ScrubPublisher() error {
	for _, v := range []string{EnvGitHubPublisherKey, EnvGitHubPublisherKeyFile} {
		if err := os.Unsetenv(v); err != nil {
			return fmt.Errorf("removing %s from saasy's own environment: %w", v, err)
		}
	}
	return nil
}

// ReviewerFromEnv is serve's read of saasy's reviewer App's key, made before
// SecretsFromEnv takes every variable of EnvNames out: from its variable, or
// from the file its _FILE variable names, never both, as a run reads the
// Builders' App's (keyFrom); both variables are taken out of saasy's own
// environment first, whatever comes of the read. Its source says where it
// was found, FromNowhere for one the credentials folder is then looked in for
// (FromFolder). Its variables are read by `saasy serve` alone, every other
// command's start taking the pair out unread (ScrubReviewer); `credentials
// list` reads the credentials folder's copy, to name where it is.
func ReviewerFromEnv() (runner.Secret, Source, error) {
	value, file := strings.TrimSpace(os.Getenv(EnvGitHubReviewerKey)), os.Getenv(EnvGitHubReviewerKeyFile)
	if err := ScrubReviewer(); err != nil {
		return "", Source{}, err
	}
	key, from, err := keyFrom(reviewerKey, value, file)
	if err != nil {
		return "", Source{}, err
	}
	return key, Source{Name: EnvGitHubReviewerKey, From: from}, nil
}

// ScrubReviewer takes the reviewer App's key's two variables out of saasy's
// own environment, unread: what the root's start does for every command that
// runs but serve, which reads them (ReviewerFromEnv).
func ScrubReviewer() error { return scrubNames([]string{EnvGitHubReviewerKey}) }

// fileSuffix makes the name of the variable that names a secret's file.
const fileSuffix = "_FILE"

// AccountsFromEnv reads the secret of each name, the machine's accounts'
// (config.Config.AccountSecrets), from saasy's own environment, the
// first two of its three places: the variable of its name, or
// the file its _FILE variable names, read once as the App's key's is, never
// both; and removes both variables, before anything is started. It adds a
// source for each, FromNowhere for one the environment does not hold, which
// FromFolder then looks for in the credentials folder, the environment
// winning. Called after SecretsFromEnv, which took EnvAPIKey and its _FILE
// variable out already: a secret of that name is what the environment held
// there, in Accounts and loginFiles, and forgotten where no account names it.
func (s *Secrets) AccountsFromEnv(names []string, sources *[]Source) error {
	values := map[string]string{}
	files := map[string]string{}
	for _, name := range names {
		values[name], files[name] = os.Getenv(name), os.Getenv(name+fileSuffix)
		if v, ok := s.Accounts[name]; ok {
			values[name] = v.Reveal()
		}
		if f, ok := s.loginFiles[name]; ok {
			files[name] = f
		}
	}
	s.loginFiles = nil
	if err := scrubNames(names); err != nil {
		return err
	}
	s.accountNames = slices.Clone(names)
	s.Accounts = map[string]runner.Secret{}
	for _, name := range names {
		from := FromNowhere
		switch {
		case values[name] != "" && files[name] != "":
			return fmt.Errorf("%s and %s are both set: an account's secret is read from one of them. Unset the one you do not mean", name, name+fileSuffix)
		case values[name] != "":
			s.Accounts[name], from = runner.Secret(strings.TrimSpace(values[name])), FromEnvironment
		case files[name] != "":
			value, err := readSecretFile(name+fileSuffix, files[name], "the secret "+name)
			if err != nil {
				return err
			}
			s.Accounts[name], from = value, name+fileSuffix
		}
		*sources = append(*sources, Source{Name: name, From: from})
	}
	return nil
}

// scrubEnv removes every variable of EnvNames from saasy's own environment,
// whatever it holds, so that no process saasy starts inherits one.
func scrubEnv() error { return scrubNames(EnvNames) }

// scrubNames removes each variable of names and its _FILE variable from
// saasy's own environment: the accounts' secrets, as scrubEnv's.
func scrubNames(names []string) error {
	for _, name := range names {
		for _, v := range []string{name, name + fileSuffix} {
			if err := os.Unsetenv(v); err != nil {
				return fmt.Errorf("removing %s from saasy's own environment: %w", v, err)
			}
		}
	}
	return nil
}

// ScrubAccounts removes the variables of the accounts' secrets names, and
// their _FILE variables, from saasy's own environment: a run the daemon
// started, whose secrets came on its pipe, as one started by hand removes
// them as it reads them (AccountsFromEnv).
func ScrubAccounts(names []string) error { return scrubNames(names) }

// Where a secret came from, as saasy says it at start and
// `saasy credentials list` prints it: never a value.
const (
	FromEnvironment = "the environment"
	FromFolder      = "the credentials folder"
	FromNowhere     = "not set"
	// FromClosed is a secret the folder holds sealed, not read while the
	// folder is closed.
	FromClosed = "the credentials folder, sealed and closed"
	// FromServeAlone is the reviewer App's key as a command other than serve
	// lists it where the credentials folder does not hold it: its variables
	// are read by serve alone, and taken out unread at every other start.
	FromServeAlone = "not in the credentials folder; its variable and _FILE are read by saasy serve alone"
)

// Source is where the secret Name came from.
type Source struct {
	Name string `json:"name"`
	From string `json:"from"`
}

// SecretSources says where each of the hosts' secrets is found in the
// environment, by its name or, for the App's key, its _FILE variable, and
// FromNowhere for the rest, which FromFolder then looks for. It is asked
// before SecretsFromEnv takes them out; AccountsFromEnv adds the accounts'.
func SecretSources() []Source {
	var sources []Source
	for _, name := range []string{EnvGitHubToken, EnvGitHubAppKey, EnvGitLabToken} {
		from := FromNowhere
		switch {
		case os.Getenv(name) != "":
			from = FromEnvironment
		case name == EnvGitHubAppKey && os.Getenv(EnvGitHubAppKeyFile) != "":
			from = EnvGitHubAppKeyFile
		}
		sources = append(sources, Source{Name: name, From: from})
	}
	return sources
}

// Opener is how a start opens the credentials folder's key where it is
// sealed: Open asks for the passphrase, nil where there is
// no terminal to ask at or the daemon started the run, which then has its
// secrets from the daemon; AtStart opens it at the start whatever the start
// takes, as serve does, where run and review open it only for a sealed
// secret they take. Key is the key already open, which the daemon handed a
// run on its pipe: a sealed secret is read with it, and no
// passphrase is asked.
type Opener struct {
	Open    func(credentials.Folder) (*credentials.Key, error)
	AtStart bool
	Key     *credentials.Key
}

// FromFolder fills each secret sources has found nowhere from the file of
// its name in the credentials folder's secrets/, the third place a secret is
// looked for, after its variable and its _FILE variable, and marks it so. A
// sealed one is read with the folder's key, which open opens at the first,
// once, and kept in folder; with no open, or none, it is not found, marked
// FromClosed, and a refusal of it names the sealed folder. Only the secrets
// sources name are looked for: the publishing App's key where a command that
// publishes asks for it (PublisherFromEnv), and the reviewer App's where
// serve or `credentials list` does, never for a run.
func (s *Secrets) FromFolder(folder *credentials.Folder, sources []Source, open func(credentials.Folder) (*credentials.Key, error)) error {
	fields := map[string]*runner.Secret{EnvGitHubToken: &s.GitHub, EnvGitHubAppKey: &s.GitHubAppKey, EnvGitLabToken: &s.GitLab, EnvGitHubPublisherKey: &s.GitHubPublisherKey, EnvGitHubReviewerKey: &s.GitHubReviewerKey}
	for _, name := range s.accountNames {
		if _, ok := fields[name]; !ok {
			fields[name] = new(runner.Secret)
		}
	}
	defer func() {
		for _, name := range s.accountNames {
			if v := *fields[name]; v != "" {
				s.Accounts[name] = v
			}
		}
	}()
	for i, src := range sources {
		field, ok := fields[src.Name]
		if src.From != FromNowhere || !ok || *field != "" {
			continue
		}
		value, found, err := folder.Secret(src.Name)
		if errors.Is(err, credentials.ErrClosed) && open != nil && folder.Key == nil {
			key, oerr := open(*folder)
			if oerr != nil {
				return fmt.Errorf("%s is sealed in the credentials folder, whose key was not opened: %w", src.Name, oerr)
			}
			folder.Key = key
			value, found, err = folder.Secret(src.Name)
		}
		if errors.Is(err, credentials.ErrClosed) {
			sources[i].From, s.closed = FromClosed, append(s.closed, src.Name)
			continue
		}
		if err != nil {
			return fmt.Errorf("%s, from the credentials folder: %w", src.Name, err)
		}
		if found && value != "" {
			*field, sources[i].From = runner.Secret(value), FromFolder
		}
	}
	return nil
}

// FromMachine is what each start that reads the secrets does after the
// environment, serve's, run's, and review's: the start's refusals for the
// credentials folder (charter.CheckCredentials), then under the folder's
// lock, shared, so that no turn runs beside the read, the folder's key
// opened at the start where the opener says so and the folder is sealed,
// and the folder's secrets (FromFolder). It returns the folder, with its key
// once opened, the lock let go.
func (s *Secrets) FromMachine(ctx context.Context, p config.Paths, cfg *config.Config, sources []Source, o Opener) (credentials.Folder, error) {
	folder := credentials.For(p, cfg)
	if err := charter.CheckCredentials(ctx, p, cfg); err != nil {
		return folder, err
	}
	held, release, err := folder.Share(ctx)
	if err != nil {
		return folder, err
	}
	defer release()
	held.Key = o.Key
	if o.AtStart && o.Open != nil && held.Key == nil {
		if sealing, err := held.Sealing(); err != nil {
			return folder, err
		} else if sealing == credentials.Sealed {
			if held.Key, err = o.Open(held); err != nil {
				return folder, err
			}
		}
	}
	err = s.FromFolder(&held, sources, o.Open)
	folder.Key = held.Key
	return folder, err
}

// Sealed reports whether the credentials folder holds the secret name sealed
// and was closed when it was read (FromClosed).
func (s Secrets) Sealed(name string) bool { return slices.Contains(s.closed, name) }

const (
	folderClosed = "the credentials folder holds it sealed, and is closed"
	folderOpens  = "started on a terminal, saasy asks for the folder's passphrase and opens it"
)

// ClosedNote is what a refusal of the missing secret name adds when the
// credentials folder holds it sealed and was closed: a run's, the start's,
// and the daemon's pick's alike.
func (s Secrets) ClosedNote(name string) string {
	if s.Sealed(name) {
		return " (" + folderClosed + ": " + folderOpens + ")"
	}
	return ""
}

// SaySources logs one line per secret, its name and where it came from.
func SaySources(sources []Source) {
	for _, src := range sources {
		slog.Info("secret "+src.Name, "from", src.From)
	}
}

// readKeyFile reads the App's key k names from the file path names, once,
// whole, up to maxKeyFile: a plain file, itself no link, of one name, and its
// owner's alone. saasy never writes it; where the user keeps it is theirs. A
// refusal repeats path only when it is a plain absolute path, or one with a
// line break at its end: a value that is not may be the key itself, set in
// the wrong variable.
func readKeyFile(k keyNames, path string) (runner.Secret, error) {
	if !plainPath(path) {
		return "", notAPath(k, path)
	}
	why := fmt.Sprintf("%s names %q, which saasy reads once at start as %s: a plain file of at most %d KiB, its owner's alone; the file itself may not be a link and must have one name", k.file, path, k.what, maxKeyFile>>10)
	raw, err := safefs.ReadPrivate(path, maxKeyFile)
	if err != nil {
		// The path is said once, quoted, in why: an open's or a read's error
		// says it again, unquoted, and is said without it.
		var pe *fs.PathError
		if errors.As(err, &pe) {
			return "", fmt.Errorf("%s: %s", why, strings.Replace(err.Error(), pe.Error(), pe.Err.Error(), 1))
		}
		return "", fmt.Errorf("%s: %w", why, err)
	}
	key := strings.TrimSpace(string(raw))
	if key == "" {
		return "", fmt.Errorf("%s, and it is empty", why)
	}
	return runner.Secret(key), nil
}

// readSecretFile reads the secret what from the file path names, path the
// value of the variable variable, as readKeyFile reads the App's key: once,
// whole, up to maxKeyFile, a plain file, itself no link, of one name, and its
// owner's alone. A value that is not a plain absolute path is refused by its
// length alone, since it may be the secret set in the wrong variable.
func readSecretFile(variable, path, what string) (runner.Secret, error) {
	if !plainPath(path) {
		return "", fmt.Errorf("%s does not look like a path: its value, %d characters, is not an absolute path free of control characters, and is not repeated here in case it is a secret. It names the file that holds %s: give its absolute path", variable, len(path), what)
	}
	why := fmt.Sprintf("%s names %q, which saasy reads once at start as %s: a plain file of at most %d KiB, its owner's alone; the file itself may not be a link and must have one name", variable, path, what, maxKeyFile>>10)
	raw, err := safefs.ReadPrivate(path, maxKeyFile)
	if err != nil {
		return "", fmt.Errorf("%s: %w", why, err)
	}
	value := strings.TrimSpace(string(raw))
	clear(raw)
	if value == "" {
		return "", fmt.Errorf("%s, and it is empty", why)
	}
	return runner.Secret(value), nil
}

// plainPath reports whether v is a value a refusal may repeat: an absolute
// path with no control character in it, a line break included, and no PEM
// boundary.
func plainPath(v string) bool {
	return filepath.IsAbs(v) && !strings.ContainsFunc(v, unicode.IsControl) && !strings.Contains(v, "-----BEGIN")
}

// notAPath refuses a value of k's file variable that is not a plain absolute
// path, by its length and never by itself, and says so when it looks like
// the key. A plain absolute path with a line break at its end, as a value
// read from a file or printed by echo has, is the path and is said with it.
func notAPath(k keyNames, v string) error {
	if path := strings.TrimRight(v, "\r\n"); path != v && plainPath(path) {
		return fmt.Errorf("%s is %q, an absolute path with a line break at its end, as a value read from a file or printed by echo has: set it to the path alone", k.file, v)
	}
	said := fmt.Sprintf("%s does not look like a path: its value, %d characters, is not an absolute path free of control characters, and is not repeated here in case it is a secret", k.file, len(v))
	var holds string
	switch {
	case strings.ContainsAny(v, "\r\n"):
		holds = "a line break"
	case strings.Contains(v, "-----BEGIN"):
		holds = "-----BEGIN"
	default:
		return fmt.Errorf("%s. It names the file that holds %s: give its absolute path, which names the same file from wherever saasy is started", said, k.what)
	}
	return fmt.Errorf("%s. It holds %s, as a PEM key does, so it looks like the key itself: set %s to the key instead, and leave %s unset", said, holds, k.value, k.file)
}

// tokenSet is one token of Secrets as Check judges it.
type tokenSet struct {
	name  string
	value runner.Secret
}

// Check refuses a run that lacks a secret the hosts table needs, or holds
// something that cannot be the secret it is named for. hosts is the table
// as config.Config.CodeHosts gives it. Each host wants what its kind and mode
// need, and a missing one is named with the host and the mode; a Claude
// Builder's login is its account's, wanted before its run's claim
// (claudeLogin) and at the daemon's pick, not here. Every secret set is
// judged by its form whether a host or an account wants it or not: it is
// searched for in every branch, where a value that cannot be one would be
// found by chance. The daemon asks it at start, before it has taken
// anything; a run before its claim.
func (s Secrets) Check(hosts map[string]config.Host) error {
	tokens := []tokenSet{{s.loginVar(), s.Login}, {brokerKeyName, s.BrokerKey}, {EnvGitHubToken, s.GitHub}, {EnvGitLabToken, s.GitLab}}
	for _, name := range slices.Sorted(maps.Keys(s.Accounts)) {
		tokens = append(tokens, tokenSet{name, s.Accounts[name]})
	}
	for _, t := range tokens {
		if value := t.value.Reveal(); value != "" && (len(value) < minToken || strings.ContainsAny(value, " \t\r\n\x00")) {
			return fmt.Errorf("%s is %d bytes long, or holds white space: that is not a token", t.name, len(value))
		}
	}
	if s.GitHubAppKey != "" {
		if err := checkKey(buildersKey, s.GitHubAppKey); err != nil {
			return err
		}
	}
	if s.GitHubPublisherKey != "" {
		if err := checkKey(publisherKey, s.GitHubPublisherKey); err != nil {
			return err
		}
	}
	if s.GitHubReviewerKey != "" {
		if err := checkKey(reviewerKey, s.GitHubReviewerKey); err != nil {
			return err
		}
	}
	for _, name := range config.HostNames(hosts) {
		if err := s.CheckHost(name, hosts[name]); err != nil {
			return err
		}
	}
	return nil
}

// CheckHost is Check's refusal for host name of the hosts table, whose entry
// is h: the secret its kind and mode need, named with the host and the mode
// when s does not hold it. `saasy review` asks it of the one host it reads,
// which wants no login of the vendor's.
func (s Secrets) CheckHost(name string, h config.Host) error {
	// By the config: a config with no hosts table names github.com in token
	// mode.
	mode := fmt.Sprintf("host %s is a %s host in %s mode by this machine's config", name, h.Kind, h.Identity)
	switch {
	case h.Kind == config.HostGitHub && h.Identity == config.IdentityToken:
		if s.GitHub == "" {
			return fmt.Errorf("%s is not set%s: %s, which needs a GitHub token that may push to the builder's repository and open pull requests on it: Contents write, since the branch is pushed with it, and Pull requests write (a classic token: the repo scope). %s", EnvGitHubToken, s.ClosedNote(EnvGitHubToken), mode, setIt(EnvGitHubToken))
		}
	case h.Kind == config.HostGitHub && h.Identity == config.IdentityApp:
		if s.GitHubAppKey == "" {
			return fmt.Errorf("%s is not set%s: %s, which needs the GitHub App's private key, PEM. Set %s to it under your secrets manager, or %s to the absolute path of the file that holds it; saasy never uses a login stored on the machine", EnvGitHubAppKey, s.ClosedNote(EnvGitHubAppKey), mode, EnvGitHubAppKey, EnvGitHubAppKeyFile)
		}
	case h.Kind == config.HostGitLab:
		if s.GitLab == "" {
			return fmt.Errorf("%s is not set%s: %s, which needs a GitLab project access token, or a second account's token, with the scopes api and write_repository. %s", EnvGitLabToken, s.ClosedNote(EnvGitLabToken), mode, setIt(EnvGitLabToken))
		}
	default:
		return fmt.Errorf("host %s is a %q host in %q mode, which saasy does not serve; the machine's config is checked when it is read, so this is a mistake in how the run was started", name, h.Kind, h.Identity)
	}
	return nil
}

// CheckPublisher is the refusal of a command that publishes, after its one
// read (PublisherFromEnv) and the credentials folder. name is the host of the
// public repository, whose entry in the hosts table, h, names the publishing
// App's client ID, and s holds that App's key; builders is the host of the
// Builder's repository, whose entry is bh, and s holds the secret bh's mode
// needs to fetch it. A missing one is named by its own variables, and each
// held is judged by its form as Check judges a run's (checkKey for a key).
func (s Secrets) CheckPublisher(name string, h config.Host, builders string, bh config.Host) error {
	switch {
	case h.Kind != config.HostGitHub:
		return fmt.Errorf("host %s is a %s host by this machine's config, and a publishing App is a GitHub App: a %s host has none", name, h.Kind, h.Kind)
	case h.PublisherAppClientID == "":
		return cli.WithHint("", fmt.Errorf("host %s names no publishing App in this machine's config", name), ": ",
			fmt.Sprintf("set publisher_app_client_id on its [hosts.%q] table to the client ID of a GitHub App of its own, registered with Contents write and Metadata read, and Workflows write where the code holds workflow files, and installed on the repositories it publishes to and on no Builder's", name))
	case s.GitHubPublisherKey == "":
		lacks := func(note string) string {
			return fmt.Sprintf("%s is not set%s: the publishing App %s of host %s needs its private key, PEM", EnvGitHubPublisherKey, note, h.PublisherAppClientID, name)
		}
		ways := fmt.Sprintf("%s to it under your secrets manager, %s to the absolute path of the file that holds it, or keep it in the credentials folder as secrets/%s", EnvGitHubPublisherKey, EnvGitHubPublisherKeyFile, EnvGitHubPublisherKey)
		refused := cli.WithHint("", errors.New(lacks(s.ClosedNote(EnvGitHubPublisherKey))), ". ", "Set "+ways)
		if s.Sealed(EnvGitHubPublisherKey) {
			// The way to open the folder stands inside the sentence.
			refused.Message, refused.Hint = lacks(" ("+folderClosed+")"), folderOpens+". Or set "+ways
		}
		return refused
	}
	return s.Check(map[string]config.Host{builders: bh})
}

// Lacks is the variable that host entry h's kind and mode need and s does not
// hold, or "" when s holds it. The daemon asks it of a host its config gained
// after it started: the secrets are read once at start, and the
// environment scrubbed.
func (s Secrets) Lacks(h config.Host) string {
	switch {
	case h.Kind == config.HostGitHub && h.Identity == config.IdentityToken && s.GitHub == "":
		return EnvGitHubToken
	case h.Kind == config.HostGitHub && h.Identity == config.IdentityApp && s.GitHubAppKey == "":
		return EnvGitHubAppKey
	case h.Kind == config.HostGitLab && s.GitLab == "":
		return EnvGitLabToken
	}
	return ""
}

// setIt says how a token is given to saasy.
func setIt(name string) string {
	return fmt.Sprintf("Start saasy under your secrets manager, or set it in this terminal with `read -s %s && export %s`; saasy never uses a login stored on the machine", name, name)
}

// checkKey refuses an App key that is not one unencrypted PEM private key and
// nothing else: what the App's settings page gives. k names the key in the
// refusal; nothing of the value is said.
func checkKey(k keyNames, key runner.Secret) error {
	value := key.Reveal()
	// No PEM key holds a backslash: one written with \n for its line breaks
	// was copied out of a .env file or a JSON string.
	if strings.Contains(value, `\n`) {
		return fmt.Errorf(`%s, or the file %s names, has its line breaks written as \n: a PEM key is read with real line breaks, not \n written out. Give the key as the App's settings page gives it`, k.value, k.file)
	}
	block, rest := pem.Decode([]byte(value))
	if block == nil || (block.Type != "RSA PRIVATE KEY" && block.Type != "PRIVATE KEY") || len(block.Bytes) == 0 || strings.TrimSpace(string(rest)) != "" {
		return fmt.Errorf("%s, or the file %s names, does not hold a PEM private key and nothing else: a GitHub App's key is one block that begins -----BEGIN RSA PRIVATE KEY----- or -----BEGIN PRIVATE KEY-----, as the App's settings page gives it", k.value, k.file)
	}
	// Proc-Type and DEK-Info are the headers of a key encrypted the legacy
	// way, which pem.Decode reads without a word and saasy cannot use.
	if len(block.Headers) > 0 {
		return fmt.Errorf("%s, or the file %s names, holds a PEM key with headers, as one encrypted with a passphrase does (Proc-Type, DEK-Info): the key must be unencrypted, as GitHub issues it; saasy takes no passphrase", k.value, k.file)
	}
	// What signs the App's JSON Web Tokens: a key that does not parse would
	// fail the run at its first call to GitHub.
	if _, err := codehost.ParseAppKey(key); err != nil {
		return fmt.Errorf("%s, or the file %s names, holds a PEM block that does not parse as an RSA private key: a GitHub App's key is RSA, in PKCS#1 as the App's settings page gives it or in PKCS#8", k.value, k.file)
	}
	return nil
}

// held lists the secrets s holds under the names a report gives them. One
// not set is searched for as nothing.
func (s Secrets) held() []held {
	out := []held{
		{"the account's API key (" + s.loginVar() + ")", s.Login},
		{"the account's OpenAI API key, the broker's", s.BrokerKey},
		{"the GitHub token (" + EnvGitHubToken + ")", s.GitHub},
		{"the GitHub App's key (" + EnvGitHubAppKey + ")", s.GitHubAppKey},
		{"the GitLab token (" + EnvGitLabToken + ")", s.GitLab},
		{"the publishing App's key (" + EnvGitHubPublisherKey + ")", s.GitHubPublisherKey},
		{"the reviewer App's key (" + EnvGitHubReviewerKey + ")", s.GitHubReviewerKey},
	}
	for _, name := range slices.Sorted(maps.Keys(s.Accounts)) {
		out = append(out, held{"the account secret " + name, s.Accounts[name]})
	}
	return out
}

// loginVar is the variable Login is handed in, EnvAPIKey where none is
// named: the one a Claude session is handed a login in.
func (s Secrets) loginVar() string {
	if s.LoginVar == "" {
		return EnvAPIKey
	}
	return s.LoginVar
}

// held is one secret a run searches for, under the name a report gives it.
type held struct {
	name  string
	value runner.Secret
}

// view is a way a stream is looked at when it is searched.
type view int

const (
	// viewRaw is the stream as it is.
	viewRaw view = iota
	// viewPacked is the stream with its white space taken out: base64 is
	// written in lines, 76 characters by one tool and 64 by another, and a
	// token is longer than a line. A line break written as an escape inside
	// quoted text (backslash-n, in a JSON file or a quoted message) is taken
	// out the same way.
	viewPacked
	// viewFolded is viewPacked in lower case: hex is written in either case,
	// or both, and a dump is wrapped as well.
	viewFolded
	// viewJoined is the stream in lower case, as viewFolded, with its line
	// breaks taken out, written or escaped, and the spaces and tabs on either
	// side of each, and nothing else: a token wrapped over lines is whole in
	// it, and one followed by words on its own line is not taken for a longer
	// one. A run of spaces and tabs inside a line stands in it as one space,
	// which breaks a token: the search by form does not read a token broken
	// by a space inside a line, and text a caller makes one line, its line
	// breaks spaces, is searched before that (redactFlat). The search for
	// tokens by their form reads it in place of viewPacked.
	viewJoined
	views
)

// needle is one form of one secret to look for, in one view of the stream.
type needle struct {
	secret string // the secret's name
	form   string // "as written", "in base64", "in hex"
	view   view
	bytes  []byte
	// byForm is a search for an Anthropic token by its form (tokenForm) in
	// place of bytes: in the view as it is, or in what the view holds read as
	// base64 or hex (decode).
	byForm bool
	decode decoding
	// token marks a form of a secret the run holds that is itself an
	// Anthropic token: where one is found, its own name says the hit, and a
	// token found by its form beside it is not named again (unnamed).
	token bool
}

// unnamed reports whether the needle nd, found, goes unnamed in a report
// because found holds a secret the run holds that is an Anthropic token
// itself: the search by form finds that token too, and the run fails, or the
// text is taken out, by the secret's own name all the same.
func unnamed(nd needle, found map[int]bool, needles []needle) bool {
	if !nd.byForm {
		return false
	}
	for i, other := range needles {
		if found[i] && other.token {
			return true
		}
	}
	return false
}

// decoding is how a search by form reads its view.
type decoding int

const (
	asIs decoding = iota
	fromBase64
	fromHex
)

// in reports whether buf, a piece of the needle's view, holds the needle.
func (nd needle) in(buf []byte) bool {
	switch {
	case !nd.byForm:
		return bytes.Contains(buf, nd.bytes)
	case nd.decode == fromBase64:
		return tokenInBase64(buf)
	case nd.decode == fromHex:
		return tokenInHex(buf)
	}
	return tokenForm.Match(buf)
}

// span is how much of its view the needle is found in at once: what a
// search keeps of one piece for the next, and what a quote that may begin
// inside a secret leaves out (stderrTail).
func (nd needle) span() int {
	switch {
	case !nd.byForm:
		return len(nd.bytes)
	case nd.decode == fromBase64:
		return (tokenSpan+2)/3*4 + 4
	case nd.decode == fromHex:
		return 2*tokenSpan + 2
	}
	return tokenSpan
}

// tokenForm is an Anthropic token by its form, whoever holds it: sk-ant-, a
// kind of lower-case letters and a version of digits (oat01, ort01, api03,
// and the like), a dash, and at least 20 of the token's characters. With no
// value of a subscription account's login held, the scan finds one so. The
// kind and the version are bounded, so that the shortest match is within
// tokenSpan, which a search keeps of each piece for the next.
var tokenForm = regexp.MustCompile(`sk-ant-[a-z]{1,16}[0-9]{1,8}-[A-Za-z0-9_-]{20,}`)

// tokenSpan bounds the stretch of text a token by its form is looked for in
// at once: past the shortest match, and past a whole token of the vendor's,
// about a hundred characters, so that a quote that leaves tokenSpan out
// leaves out a token it begins inside.
const tokenSpan = 256

// tokenName is what a report names a token found by its form, and
// tokenPrefix is how every one begins.
const (
	tokenName   = "an Anthropic token"
	tokenPrefix = "sk-ant-"
)

// tokenNeedles are the searches for a token by its form, in each form a
// value is searched in: as written, over more than one line, in base64, and
// in hex.
func tokenNeedles() []needle {
	return []needle{
		{secret: tokenName, form: formWritten, view: viewRaw, byForm: true},
		{secret: tokenName, form: formBroken, view: viewJoined, byForm: true},
		{secret: tokenName, form: "in base64", view: viewPacked, byForm: true, decode: fromBase64},
		{secret: tokenName, form: "in hex", view: viewFolded, byForm: true, decode: fromHex},
	}
}

// The token's prefix in base64, in each alphabet at each position (inBase64),
// and in hex: a piece is read as base64 or hex only where it holds one.
var (
	tokenBase64 = inBase64([]byte(tokenPrefix))
	tokenHex    = []byte(hex.EncodeToString([]byte(tokenPrefix)))
)

// tokenInBase64 reports whether buf, of the packed view, holds a token by its
// form in base64: each run of an alphabet's characters read from each of the
// four places a group of four characters can start in it.
func tokenInBase64(buf []byte) bool {
	if !slices.ContainsFunc(tokenBase64, func(p []byte) bool { return bytes.Contains(buf, p) }) {
		return false
	}
	for _, enc := range []struct {
		enc   *base64.Encoding
		extra string
	}{{base64.RawStdEncoding, "+/"}, {base64.RawURLEncoding, "-_"}} {
		for _, run := range runsOf(buf, func(c byte) bool { return isAlnum(c) || strings.IndexByte(enc.extra, c) >= 0 }) {
			for at := 0; at < 4 && at < len(run); at++ {
				text := run[at:]
				text = text[:len(text)-len(text)%4]
				decoded := make([]byte, enc.enc.DecodedLen(len(text)))
				if n, err := enc.enc.Decode(decoded, text); err == nil && tokenForm.Match(decoded[:n]) {
					return true
				}
			}
		}
	}
	return false
}

// tokenInHex reports whether buf, of the folded view, holds a token by its
// form in hex: each run of hex digits read from each of the two places a
// byte can start in it.
func tokenInHex(buf []byte) bool {
	if !bytes.Contains(buf, tokenHex) {
		return false
	}
	for _, run := range runsOf(buf, func(c byte) bool { return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' }) {
		for at := 0; at < 2 && at < len(run); at++ {
			text := run[at:]
			text = text[:len(text)-len(text)%2]
			decoded := make([]byte, hex.DecodedLen(len(text)))
			if n, err := hex.Decode(decoded, text); err == nil && tokenForm.Match(decoded[:n]) {
				return true
			}
		}
	}
	return false
}

// runsOf are the longest runs of buf's bytes that keep holds for.
func runsOf(buf []byte, keep func(byte) bool) [][]byte {
	var runs [][]byte
	start := -1
	for i := 0; i <= len(buf); i++ {
		switch {
		case i < len(buf) && keep(buf[i]):
			if start < 0 {
				start = i
			}
		case start >= 0:
			runs = append(runs, buf[start:i])
			start = -1
		}
	}
	return runs
}

func isAlnum(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// The forms a report names. formBroken is a secret that stands as written
// with line breaks or spaces inside it; the others are a PEM key's, whose
// body is its key's bytes in base64, written in lines.
const (
	formWritten = "as written"
	formBroken  = "as written, over more than one line"
	formDER     = "its key's bytes"
	formBody    = "its PEM body"
	formDERHex  = "its key's bytes, in hex"
	formLine    = "a line of its PEM body"
)

// minEncoded is the shortest secret whose encoded forms are searched for.
const minEncoded = 12

// minPEMLine is the shortest line of a PEM body searched for on its own:
// the last line of a body can be a few characters, which a search would
// find by chance.
const minPEMLine = 32

// inBase64 is b in base64 at each of the three positions it can take inside
// a longer encoded text, in both alphabets.
func inBase64(b []byte) [][]byte {
	var out [][]byte
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		for lead := 0; lead < 3; lead++ {
			// With lead bytes before it, b starts partway into a group of four
			// characters. The characters that hold bits of the bytes before or
			// after it differ with those bytes, so they are cut: what is left is
			// in every encoding of a text that holds b at this position.
			padded := append(make([]byte, lead), b...)
			text := enc.EncodeToString(padded)
			text = text[[]int{0, 2, 3}[lead]:]
			if len(padded)%3 != 0 {
				text = text[:len(text)-1]
			}
			out = append(out, []byte(text))
		}
	}
	return out
}

// needlesFor lists every form each secret is searched in: as written; in
// base64 at each of the three positions it can take inside a longer encoded
// text, in both alphabets, whatever lines the text is broken into; and in
// hex, in any case and wrapped or not. A secret that is a key in PEM is
// searched for by its key's bytes too, in the same forms, which is its body
// whole however it is wrapped, and by each line of its body as written: a
// piece of a key is a leak of it. Anthropic's tokens are searched for by
// their form too, whoever holds them (tokenNeedles), in the same forms but
// one: over more than one line, a token is found where line breaks break it
// and not where a space inside a line does (viewJoined).
func needlesFor(secrets []held) []needle {
	var out []needle
	seen := map[string]bool{}
	token := false
	add := func(secret, form string, v view, b []byte) {
		key := string(rune(v)) + string(b)
		if len(b) == 0 || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, needle{secret: secret, form: form, view: v, bytes: b, token: token})
	}
	// encoded adds b in base64 at each position, and in hex.
	encoded := func(secret, base64Form, hexForm string, b []byte) {
		for _, text := range inBase64(b) {
			add(secret, base64Form, viewPacked, text)
		}
		add(secret, hexForm, viewFolded, []byte(hex.EncodeToString(b)))
	}
	for _, s := range secrets {
		raw := []byte(s.value.Reveal())
		if len(raw) == 0 {
			continue
		}
		token = tokenForm.Match(raw)
		add(s.name, formWritten, viewRaw, raw)
		if len(raw) < minEncoded {
			continue
		}
		// As written, and broken over lines: a long token pasted into a
		// file that wraps. The packed view has no white space, and neither
		// has the needle.
		add(s.name, formBroken, viewPacked, packed(raw))
		encoded(s.name, "in base64", "in hex", raw)
		ders, lines := pemParts(raw)
		for _, der := range ders {
			add(s.name, formDER, viewRaw, der)
			encoded(s.name, formBody, formDERHex, der)
		}
		for _, line := range lines {
			add(s.name, formLine, viewRaw, line)
		}
	}
	return append(out, tokenNeedles()...)
}

// packed is b with its white space taken out, as the packed view has it.
func packed(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		if !isSpace(c) {
			out = append(out, c)
		}
	}
	return out
}

// pemParts returns, for each PEM block in raw, its key's bytes, and the
// lines of its body as raw writes them, those of minPEMLine bytes or more.
// A text with no block gives neither.
func pemParts(raw []byte) (ders, lines [][]byte) {
	rest := raw
	for {
		block, next := pem.Decode(rest)
		if block == nil {
			return ders, lines
		}
		ders = append(ders, block.Bytes)
		text := rest[:len(rest)-len(next)]
		if i := bytes.Index(text, []byte("-----BEGIN")); i >= 0 {
			text = text[i:]
		}
		for _, line := range bytes.Split(text, []byte("\n")) {
			// A header line (Proc-Type: and the rest) holds a colon, and the
			// two boundary lines start with dashes; a body line has neither.
			line = bytes.TrimSpace(line)
			if len(line) >= minPEMLine && !bytes.HasPrefix(line, []byte("-----")) && !bytes.Contains(line, []byte(":")) {
				lines = append(lines, line)
			}
		}
		rest = next
	}
}

// scanChunk is how much of a stream is searched at a time.
const scanChunk = 256 << 10

// isSpace reports whether c is ASCII white space.
func isSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\t' || c == '\r' || c == '\v' || c == '\f'
}

// search reads r to its end and returns which needles it holds, by index. A
// file of any size is read in pieces, each searched together with the tail of
// the one before, so a match across two pieces is found. Each view of the
// stream is kept and searched on its own.
func search(r io.Reader, needles []needle) (map[int]bool, error) {
	var longest [views]int
	for _, n := range needles {
		longest[n.view] = max(longest[n.view], n.span())
	}
	found := map[int]bool{}
	var bufs [views][]byte
	piece := make([]byte, scanChunk)
	// The joined view holds spaces and tabs apart, pending, until a byte that
	// is neither comes on the same line, and then takes them in as one space;
	// a line break drops them, and so do the line's first ones after it. So
	// white space, however long, takes no room of what a piece keeps for the
	// next of a token's own characters before a line break.
	pending, indent := false, false
	// packed adds one byte to the packed view and its lower-case form to the
	// folded one and the joined one.
	packed := func(c byte) {
		bufs[viewPacked] = append(bufs[viewPacked], c)
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		bufs[viewFolded] = append(bufs[viewFolded], c)
		if pending {
			bufs[viewJoined] = append(bufs[viewJoined], ' ')
		}
		bufs[viewJoined] = append(bufs[viewJoined], c)
		pending, indent = false, false
	}
	space := func() { pending = pending || !indent }
	lineBreak := func() { pending, indent = false, true }
	// slashes counts the backslashes just read. A line break inside quoted
	// text is written as an escape, backslash-n, with more backslashes when
	// the text was quoted more than once: such a run is left out of the
	// packed views as a line break is. Backslashes before anything else are
	// kept. The count is carried from one piece to the next.
	slashes := 0
	for {
		n, err := r.Read(piece)
		bufs[viewRaw] = append(bufs[viewRaw], piece[:n]...)
		for _, c := range piece[:n] {
			if c == '\\' {
				slashes++
				continue
			}
			if slashes > 0 {
				escape := c == 'n' || c == 'r' || c == 't'
				for ; slashes > 0; slashes-- {
					if !escape {
						packed('\\')
					}
				}
				switch {
				case c == 't':
					space()
					continue
				case escape:
					lineBreak()
					continue
				}
			}
			switch {
			case c == '\n' || c == '\r':
				lineBreak()
				continue
			case isSpace(c):
				space()
				continue
			}
			packed(c)
		}
		if err == io.EOF {
			for ; slashes > 0; slashes-- {
				packed('\\')
			}
		}
		for i, nd := range needles {
			if !found[i] && nd.in(bufs[nd.view]) {
				found[i] = true
			}
		}
		for v := range bufs {
			if keep := max(longest[v]-1, 0); len(bufs[v]) > keep {
				bufs[v] = append(bufs[v][:0], bufs[v][len(bufs[v])-keep:]...)
			}
		}
		if err == io.EOF {
			return found, nil
		}
		if err != nil {
			return found, err
		}
	}
}

// reported lists the needles a search found, leaving out a form that says
// less than another that was found too: a secret found as written is not
// also reported as written over more than one line, a key found whole is not
// also reported by its body, a key's body found whole is not also reported
// by its lines, of its lines one is reported, and a token by its form is not
// reported beside a secret the run holds that is a token itself (unnamed).
func reported(found map[int]bool, needles []needle) []needle {
	written, whole, body := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, nd := range needles {
		if !found[i] {
			continue
		}
		switch nd.form {
		case formWritten:
			written[nd.secret], whole[nd.secret] = true, true
		case formBroken:
			whole[nd.secret] = true
		case formBody:
			body[nd.secret] = true
		}
	}
	line := map[string]bool{}
	var out []needle
	for i, nd := range needles {
		switch {
		case !found[i], unnamed(nd, found, needles):
		case nd.form == formBroken && written[nd.secret]:
		case (nd.form == formDER || nd.form == formBody || nd.form == formDERHex || nd.form == formLine) && whole[nd.secret]:
		case nd.form == formLine && (body[nd.secret] || line[nd.secret]):
		default:
			line[nd.secret] = line[nd.secret] || nd.form == formLine
			out = append(out, nd)
		}
	}
	return out
}

// secretsIn names the secrets a text holds in any form, or "" for none.
func secretsIn(text string, secrets []held) string { return namesIn(needlesFor(secrets), text) }

// namesIn is secretsIn with the needles made, of every text given: a secret
// any of them holds is named once.
func namesIn(needles []needle, texts ...string) string {
	found := map[int]bool{}
	for _, text := range texts {
		in, _ := search(strings.NewReader(text), needles)
		maps.Copy(found, in)
	}
	var names []string
	for i, nd := range needles {
		if found[i] && !unnamed(nd, found, needles) && !contains(names, nd.secret) {
			names = append(names, nd.secret)
		}
	}
	return strings.Join(names, " and ")
}

// redact returns text with every secret the run holds taken out of it, for
// text that goes into the records: a failure's reason, a refused command, a
// path a session named. The records are committed and pushed like a branch
// is. Where a secret stands as written, or in base64 in one piece, it alone
// is replaced by its name, and so is an Anthropic token as written, found by
// its form. Where it is spread over lines, or written in hex in any case, or
// is a token by its form in another form, the whole text is: the hex form is
// searched for in the folded view only, and is never replaced in place.
func redact(text string, secrets []held) string {
	needles := needlesFor(secrets)
	if namesIn(needles, text) == "" {
		return text
	}
	out := text
	for _, nd := range needles {
		switch {
		case nd.byForm && nd.view == viewRaw:
			out = tokenForm.ReplaceAllLiteralString(out, "["+nd.secret+" removed]")
		case !nd.byForm && nd.view != viewFolded:
			out = strings.ReplaceAll(out, string(nd.bytes), "["+nd.secret+" removed]")
		}
	}
	if left := namesIn(needles, out); left != "" {
		return "[removed: this text held " + left + "]"
	}
	return out
}

// redactFlat is redact of flatten(text), where flatten makes text one line,
// its line breaks spaces (terminalLine, printable): text is redacted first as
// it is, so that a token by its form broken over lines, which the search
// reads only where line breaks break it, is taken out before flatten leaves
// it broken by a space; and again once flattened, so that a secret broken by
// what flatten makes a space is found as one broken by white space is.
func redactFlat(text string, flatten func(string) string, secrets []held) string {
	return redact(flatten(redact(text, secrets)), secrets)
}

// Redact returns text with every secret s holds taken out of it, in any form
// the scan knows (redact): for a line the daemon logs, which the daemon's own
// environment and its children's output can put a secret into.
func (s Secrets) Redact(text string) string { return redact(text, s.held()) }

// RedactPrintable is Redact of text made printable (Printable), a record's
// text the daemon says on one line, redacted before and after (redactFlat).
func (s Secrets) RedactPrintable(text string) string {
	return redactFlat(text, printable, s.held())
}

// RedactWith is Redact with tokens beside the secrets s holds: the tokens a
// code host minted for a command, and the headers that carry them, each taken
// out of what the command prints and records as its secrets are. A secret
// broken by a character that draws nothing is taken out as one broken by
// white space is (redactFlat): where the text redacted, every such character
// made a space (printable), still holds one, that text is returned redacted
// again. A text that holds no secret is returned as it came, every such
// character kept.
func (s Secrets) RedactWith(text string, tokens []runner.Secret) string {
	secrets := s.heldWith(tokens)
	out := redact(text, secrets)
	flat := printable(out)
	if again := redact(flat, secrets); again != flat {
		return again
	}
	return out
}

// HeldIn is a search of texts for the secrets s holds and the tokens beside
// them, as RedactWith takes them out, in any form the scan knows: it names
// those a text holds, "" for none. A text is searched as it is and with every
// character that draws nothing made a space (printable), so a secret broken
// by one is found as one broken by white space is. An Anthropic token by its
// form alone is no secret s holds, and is not looked for, since a text may
// hold one written as an example; RedactWith takes such a token out all the
// same. The needles are made once, for a caller that searches many texts.
func (s Secrets) HeldIn(tokens []runner.Secret) func(text string) string {
	needles := slices.DeleteFunc(needlesFor(s.heldWith(tokens)), func(nd needle) bool { return nd.byForm })
	return func(text string) string {
		if flat := printable(text); flat != text {
			return namesIn(needles, text, flat)
		}
		return namesIn(needles, text)
	}
}

// heldWith is held with tokens beside the secrets, each named as a token a
// code host minted.
func (s Secrets) heldWith(tokens []runner.Secret) []held {
	secrets := s.held()
	for _, t := range tokens {
		secrets = append(secrets, held{"a token a code host minted", t})
	}
	return secrets
}

// withheld names the secrets a bridge call's arguments hold, or "": the
// broker's Withheld. The arguments are JSON, and a secret in a string of it
// is looked for in the string as the Builder wrote it, with its escapes
// undone, as well as in the arguments as they came.
func withheld(args []byte, secrets []held) string {
	var texts []string
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			texts = append(texts, x)
		case []any:
			for _, item := range x {
				walk(item)
			}
		case map[string]any:
			for key, item := range x {
				texts = append(texts, key)
				walk(item)
			}
		}
	}
	var decoded any
	if json.Unmarshal(args, &decoded) == nil {
		walk(decoded)
	}
	return secretsIn(string(args)+"\n"+strings.Join(texts, "\n"), secrets)
}

// Hit is one place a secret was found. It names the place and never holds
// the value.
type Hit struct {
	Secret string `json:"secret"`
	Form   string `json:"form"`
	// Commit and Path are where: a file of a commit; the commit alone when
	// the place is its own text or a file's name; neither for the pull
	// request's text.
	Commit string `json:"commit,omitempty"`
	Path   string `json:"path,omitempty"`
	// In is what was searched: "the commit's message or author", "the file",
	// "the name of a file", "the pull request's text", or, for the daemon's
	// scan before it posts a request for changes (ScanRequest), "the
	// request's body".
	In string `json:"in"`
}

func (h Hit) String() string {
	switch {
	case h.Commit == "":
		return fmt.Sprintf("%s holds %s (%s)", h.In, h.Secret, h.Form)
	case h.Path == "":
		return fmt.Sprintf("commit %s holds %s (%s) in %s", shortCommit(h.Commit), h.Secret, h.Form, h.In)
	}
	return fmt.Sprintf("commit %s holds %s (%s) in %s `%s`", shortCommit(h.Commit), h.Secret, h.Form, h.In, inline(h.Path))
}

func shortCommit(id string) string {
	if len(id) > 10 {
		return id[:10]
	}
	return id
}

// writtenRepo is what the scan needs from the daemon's git adapter.
type writtenRepo interface {
	EachWritten(ctx context.Context, c vcs.Collected, visit func(w vcs.Written, content io.Reader) error) error
}

// scanBranch searches everything a push of the collected branch would send
// beyond its base for the secrets the run holds: every commit's own
// text, and every file a commit adds or changes, in full and by its name. It
// is a search for these values and their plain encodings, and for
// Anthropic's tokens by their form in the same encodings, not a general
// secret scanner: it catches an accident and a plain leak. A file a later
// commit deletes again is still searched, because the push sends it.
func scanBranch(ctx context.Context, repo writtenRepo, c vcs.Collected, secrets []held) ([]Hit, error) {
	needles := needlesFor(secrets)
	var hits []Hit
	err := repo.EachWritten(ctx, c, func(w vcs.Written, content io.Reader) error {
		found, err := search(content, needles)
		if err != nil {
			return err
		}
		in, path := "the file", w.Path
		if w.Path == "" {
			in = "the commit's message or author"
		}
		// A name that holds a secret is not repeated in the report: naming
		// the file would be printing the value.
		named, _ := search(strings.NewReader(w.Path), needles)
		if len(named) > 0 {
			in, path = "a file whose name holds a secret too", ""
		}
		for _, nd := range reported(found, needles) {
			hits = append(hits, Hit{Secret: nd.secret, Form: nd.form, Commit: w.Commit, Path: path, In: in})
		}
		for _, nd := range reported(named, needles) {
			hits = append(hits, Hit{Secret: nd.secret, Form: nd.form, Commit: w.Commit, In: "the name of a file"})
		}
		return nil
	})
	return hits, err
}

// scanText searches text saasy is about to send to the code host, which
// holds what a Builder wrote: a pull request's title and body.
func scanText(text string, secrets []held) []Hit {
	needles := needlesFor(secrets)
	found, _ := search(strings.NewReader(text), needles)
	var hits []Hit
	for _, nd := range reported(found, needles) {
		hits = append(hits, Hit{Secret: nd.secret, Form: nd.form, In: "the pull request's text"})
	}
	return hits
}

// ScanRequest searches body, which the daemon is about to post on the code
// host as saasy's reviewer App, the Architect's request for changes, as a
// pull request's text is searched before a run sends it (scanText): for every
// secret s holds, in each form the scan knows, and for an Anthropic token by
// its form, in the body as it is and, where they differ, with every character
// that draws nothing made a space (printable), so that a secret broken by one
// is found as one broken by white space is. It names each find by the secret
// and the form alone, never the text; "" for none.
func (s Secrets) ScanRequest(body string) string {
	secrets := s.held()
	hits := scanText(body, secrets)
	if flat := printable(body); len(hits) == 0 && flat != body {
		hits = scanText(flat, secrets)
	}
	for i := range hits {
		hits[i].In = "the request's body"
	}
	return describeHits(hits)
}

// describeHits is a scan's findings in one line, bounded.
func describeHits(hits []Hit) string {
	const shown = 10
	var parts []string
	for i, h := range hits {
		if i == shown {
			parts = append(parts, fmt.Sprintf("and %d more", len(hits)-shown))
			break
		}
		parts = append(parts, h.String())
	}
	return strings.Join(parts, "; ")
}
