package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// noGh is the gh CLI named as a word: GH_TOKEN, the variable, is not it.
var noGh = regexp.MustCompile(`\bgh\b`)

// The client: a run's record names no gh, and no gh is started to
// be asked its version, wherever one is on the PATH.
func TestTheRunRecordNamesNoGh(t *testing.T) {
	gh, record := testutil.FakeCLI(t, "gh", "gh version 2.92.0 (2026-01-01)\n", 0)
	t.Setenv("PATH", filepath.Dir(gh)+string(os.PathListSeparator)+os.Getenv("PATH"))
	versions := ToolVersions("1.2.3")(context.Background())
	if _, ok := versions["gh"]; ok {
		t.Errorf("the run's versions name gh: %v", versions)
	}
	if versions["saasy"] != "1.2.3" || versions["git"] == "" {
		t.Errorf("the run's versions lost saasy's or git's: %v", versions)
	}
	if _, err := os.Stat(filepath.Join(record, "args")); !os.IsNotExist(err) {
		t.Errorf("gh was started to be asked its version (%v)", err)
	}
}

// A real run's host is GitHub's API through saasy's own client,
// with the token the run was handed.
func TestARunsHostIsSaasysOwnClient(t *testing.T) {
	t.Parallel()
	hosts := config.Default().CodeHosts()
	host, repo, err := CodeHost("1.2.3")("git@github.com:saasyville/example.git", hosts, Secrets{Login: testLogin, GitHub: testGitHub})
	if err != nil {
		t.Fatal(err)
	}
	g, ok := host.(*codehost.GitHub)
	if !ok || g.Client == nil || g.Token != testGitHub {
		t.Fatalf("the host is %#v", host)
	}
	if repo != (codehost.Repo{Host: "github.com", Owner: "saasyville", Name: "example"}) {
		t.Errorf("the repository is %+v", repo)
	}
	if _, _, err := CodeHost("1.2.3")("git@gitlab.com:o/n.git", hosts, Secrets{Login: testLogin, GitHub: testGitHub}); err == nil || !strings.Contains(err.Error(), "which the hosts table of this machine's config does not name (it names github.com)") {
		t.Errorf("a remote on another host: %v", err)
	}
}

// mintingHost is a code host whose credential carries minted, its mint, and
// whose git header carries the credential's token.
type mintingHost struct {
	codehost.Host
	minted time.Time
}

func (h mintingHost) Credential(context.Context, codehost.Repo) (codehost.Credential, error) {
	return codehost.Credential{Token: "ghs_aTokenOfTheMoment", Minted: h.minted}, nil
}

func (mintingHost) GitRemote(_ codehost.Repo, cred codehost.Credential) (string, runner.Secret, error) {
	return "https://github.com/org/api.git", runner.Secret("Authorization: Bearer " + cred.Token.Reveal()), nil
}

// The run's git calls reach the Builder's repository with the credential of
// the moment and the time the host minted it, which a fetch the host refuses
// in a new token's first seconds is tried again by; a stage's own credential
// is handed on with its mint the same way, and a token with no mint, a user's
// own, hands none.
func TestARunsGitCallsCarryTheirCredentialsMint(t *testing.T) {
	t.Parallel()
	repo := codehost.Repo{Host: "github.com", Owner: "org", Name: "api"}
	for _, minted := range []time.Time{time.Date(2026, 11, 9, 10, 16, 0, 0, time.UTC), {}} {
		var held []codehost.Credential
		host := mintingHost{minted: minted}
		want := vcs.Reach{URL: "https://github.com/org/api.git", Header: "Authorization: Bearer ghs_aTokenOfTheMoment", Minted: minted}
		if got, err := reach(host, repo, func(c codehost.Credential) { held = append(held, c) })(t.Context()); err != nil || got != want || len(held) != 1 || held[0].Token != "ghs_aTokenOfTheMoment" {
			t.Errorf("minted %s: the call reaches %+v, %v, holding %d; want %+v", minted, got, err, len(held), want)
		}
		if got, err := at(host, repo, codehost.Credential{Token: "ghs_aTokenOfTheMoment", Minted: minted})(t.Context()); err != nil || got != want {
			t.Errorf("minted %s: the stage's call reaches %+v, %v; want %+v", minted, got, err, want)
		}
	}
}

// The hosts table: a remote's host is found in the machine's table
// as the remote gives it, in lower case, and served in the kinds and modes
// built, github.com in token mode and in app mode, as the App with its client
// ID and its key; a host the table does not name is refused naming the table,
// and a kind not built yet, or an App whose key does not parse, is refused
// saying so.
func TestAHostIsFoundInTheTableOrRefused(t *testing.T) {
	t.Parallel()
	secrets := Secrets{Login: testLogin, GitHub: testGitHub, GitHubAppKey: runner.Secret(appKey()), GitLab: testGitLab}
	table := map[string]config.Host{
		"github.com":      {Kind: config.HostGitHub, Identity: config.IdentityToken},
		"gitlab.com":      {Kind: config.HostGitLab, Identity: config.IdentityToken},
		"ghe.example.com": {Kind: config.HostGitHub, Identity: config.IdentityToken},
	}
	app := map[string]config.Host{"github.com": {Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: "Iv23liTestClient"}}
	host, repo, err := CodeHost("1.2.3")("git@GitHub.com:org/api.git", table, secrets)
	if g, ok := host.(*codehost.GitHub); err != nil || !ok || g.Token != testGitHub || g.App != nil || repo.Host != "github.com" {
		t.Errorf("github.com in token mode, named in another case by the remote: %#v, %+v, %v", host, repo, err)
	}
	host, _, err = CodeHost("1.2.3")("git@github.com:org/api.git", app, secrets)
	if g, ok := host.(*codehost.GitHub); err != nil || !ok || g.Token != "" || g.App == nil || g.App.ClientID != "Iv23liTestClient" || g.Client == nil {
		t.Errorf("github.com in app mode: %#v, %v", host, err)
	}
	notRSA := secrets
	notRSA.GitHubAppKey = runner.Secret(testKey())
	for name, c := range map[string]struct {
		remote  string
		hosts   map[string]config.Host
		secrets Secrets
		want    string
	}{
		"a host the table does not name":  {"https://codeberg.org/org/api", table, secrets, `the remote https://codeberg.org/org/api is on codeberg.org, which the hosts table of this machine's config does not name (it names ghe.example.com, github.com, gitlab.com): add a [hosts."codeberg.org"] table`},
		"an ssh alias":                    {"git@github-work:org/r.git", table, secrets, `the remote git@github-work:org/r.git is on github-work, which the hosts table of this machine's config does not name (it names ghe.example.com, github.com, gitlab.com): add a [hosts."github-work"] table with its kind and identity to the config. A config with no hosts table names github.com alone, in token mode. The name must be the real host's as the remote URL carries it, not an ssh alias from ~/.ssh/config`},
		"a gitlab host":                   {"git@gitlab.com:org/api.git", table, secrets, "a gitlab host in the hosts table: the GitLab adapter is not built yet"},
		"an App whose key is no RSA key":  {"git@github.com:org/api.git", app, notRSA, "is on github.com, a github host in app mode in the hosts table, and the private key of the GitHub App with client ID Iv23liTestClient: its PEM block does not parse as an RSA private key"},
		"a github host not github.com":    {"git@ghe.example.com:org/api.git", table, secrets, "a GitHub Enterprise Server is not built yet"},
		"an App on a host not github.com": {"git@ghe.example.com:org/api.git", map[string]config.Host{"ghe.example.com": app["github.com"]}, secrets, "a GitHub Enterprise Server is not built yet"},
		"a remote with no host":           {"/srv/git/api.git", table, secrets, "names no code host"},
	} {
		if host, _, err := CodeHost("1.2.3")(c.remote, c.hosts, c.secrets); err == nil || host != nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
	}
}

// A github.com entry of a kind saasy does not serve, or of a mode it does not
// serve, is refused, the refusal saying so, and no host is made. The entries
// are built here, since the config's read refuses them before this.
func TestAHostOfAKindOrModeSaasyDoesNotServeIsRefused(t *testing.T) {
	t.Parallel()
	secrets := Secrets{Login: testLogin, GitHub: testGitHub, GitHubAppKey: runner.Secret(appKey())}
	for name, entry := range map[string]config.Host{
		"a bitbucket host": {Kind: "bitbucket", Identity: config.IdentityToken},
		"an oauth mode":    {Kind: config.HostGitHub, Identity: "oauth"},
	} {
		hosts := map[string]config.Host{"github.com": entry}
		host, _, err := CodeHost("1.2.3")("git@github.com:org/api.git", hosts, secrets)
		if err == nil || host != nil || !strings.Contains(err.Error(), "in the hosts table, which saasy does not serve") {
			t.Errorf("%s, through a run: %#v, %v; want it refused and no host made", name, host, err)
		}
		made, err := HostFor("1.2.3", secrets)("github.com", entry)
		if err == nil || made != nil || !strings.Contains(err.Error(), "in the hosts table, which saasy does not serve") {
			t.Errorf("%s, through the poll's maker: %#v, %v; want it refused and no host made", name, made, err)
		}
	}
}

// Every refusal of a host's entry is a configuration error, through each way
// a host is asked for: a run's, the poll's, and the daemon's check of an App
// at start.
func TestEveryRefusalOfAHostsEntryIsAConfigError(t *testing.T) {
	t.Parallel()
	secrets := Secrets{Login: testLogin, GitHub: testGitHub, GitHubAppKey: runner.Secret(appKey()), GitLab: testGitLab}
	for _, c := range []struct {
		name, host string
		entry      config.Host
	}{
		{"a gitlab host", "gitlab.com", config.Host{Kind: config.HostGitLab, Identity: config.IdentityToken}},
		{"a github host not github.com", "ghe.example.com", config.Host{Kind: config.HostGitHub, Identity: config.IdentityApp, AppClientID: "Iv23liTestClient"}},
		{"a kind saasy does not serve", "github.com", config.Host{Kind: "bitbucket", Identity: config.IdentityToken}},
		{"a mode saasy does not serve", "github.com", config.Host{Kind: config.HostGitHub, Identity: "oauth"}},
	} {
		hosts := map[string]config.Host{c.host: c.entry}
		_, _, err := CodeHost("1.2.3")("git@"+c.host+":org/api.git", hosts, secrets)
		if !errors.As(err, new(*codehost.ConfigError)) {
			t.Errorf("%s, through a run: %v, want a configuration error", c.name, err)
		}
		if _, err := HostFor("1.2.3", secrets)(c.host, c.entry); !errors.As(err, new(*codehost.ConfigError)) {
			t.Errorf("%s, through the poll's maker: %v, want a configuration error", c.name, err)
		}
		if _, err := AskApp("1.2.3", secrets)(t.Context(), c.host, c.entry); !errors.As(err, new(*codehost.ConfigError)) {
			t.Errorf("%s, through the check of an App at start: %v, want a configuration error", c.name, err)
		}
	}
}

// Run's help carries the table of secrets and how the hosts table
// is read, the default included. Of the key's file it says what is checked:
// the file itself no link, of one name, its owner's alone; the folders on the
// way to it are not held to that.
func TestRunsHelpCarriesTheSecretsAndTheHosts(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(newRunCmd(&cli.Output{}, "test").Long), " ")
	for _, want := range []string{
		EnvAPIKey, EnvGitHubToken, EnvGitHubAppKey, EnvGitHubAppKeyFile, EnvGitLabToken,
		"CLAUDE_CODE_OAUTH_TOKEN never read: a Claude plan's setup token is no login saasy takes",
		"GH_TOKEN a GitHub token that may push to the builder's repository and open pull requests on it: Contents write, since the branch is pushed with it, and Pull requests write (a classic token: the repo scope); a github host in token mode",
		"at most 16 KiB; the file itself may not be a link and must have one name and be its owner's alone (chmod 600); and not both: a github host in app mode",
		`[hosts."<name>"]`, "A config with no hosts table is read as github.com in token mode",
		"refused before the claim", "naming the host, the mode, and the variable",
		"no SSH key, credential helper, or git login of yours is used for it", "unless the Builder's entry in the charter says unattended_in_weaker_mode = true",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("run's help lacks %q:\n%s", want, help)
		}
	}
	if strings.Contains(help, "never through a link") {
		t.Errorf("run's help says more of links than is checked:\n%s", help)
	}
	if strings.Contains(help, `kind = "claude"`) || strings.Contains(help, "setup-token") || strings.Contains(help, "login token") {
		t.Errorf("run's help names the setup token as a login:\n%s", help)
	}
}

// Run's help tells who moved the ticket by the run
// that sent it back and not by the counts, a first run's gate failure judged
// again from the branch being the machine's return; and it names
// runs_per_round, its count, its wait, and the limit's write as a third write
// before any claim.
func TestRunsHelpTellsWhoMovedTheTicketAndTheRunsInARound(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(newRunCmd(&cli.Output{}, "test").Long), " ")
	for _, want := range []string{
		"each of which names its run on the ticket as the one that sent it back, where every person's move names none, whatever the counts",
		"again from the branch after a first run counts nothing, and is read as the machine's all the same",
		"under the runs_per_round limit (three unless the charter or the ticket sets it); a gate-again starts none and is not counted",
		"At the limit the ticket is written blocked in place of the claim and no session starts",
		"its comment naming the limit, the runs counted, and the branch's commit where there is one",
		"at a round that waits for the Chief's approval, at the limit on the runs of its round, and on a settled pull request, whose writes are the three a run records before any claim",
		"a later round waits for the Chief, one round at a time",
		"until `saasy ticket approve <id>` approves that round; a --status ready on a waiting ticket is refused",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("run's help lacks %q:\n%s", want, help)
		}
	}
	for _, gone := range []string{"is read as a person's", "the two writes a run records", "which leaves its count raised"} {
		if strings.Contains(help, gone) {
			t.Errorf("run's help still says %q:\n%s", gone, help)
		}
	}
}

// Run's help says that a run is refused before its claim where the project's
// rules in force are not known or its instructions are too long, and that a
// shadow is given its real run's rules.
func TestRunsHelpSaysWhichRulesARunIsGiven(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(newRunCmd(&cli.Output{}, "test").Long), " ")
	testutil.SaysEach(t, "run's help", help, "Until the ticket is claimed, whatever stops the run is a refusal", "past the size they may be", "in force on this machine are not known",
		"no commit it synced the studio at", "refuses the studio's git folder", "the rules its first real run was", "whatever has been synced since")
}

// Run's help says that a gate waits for the check of merged tests, a run by
// hand's too, and that the check waits for no gate but starts beside none.
func TestRunsHelpSaysThatAGateWaitsForTheCheckOfMergedTests(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(newRunCmd(&cli.Output{}, "test").Long), " ")
	testutil.SaysEach(t, "run's help", help, "takes every CI lane for each piece of its work, however many there are",
		"starts one only where no gate goes or waits, of any project", "A gate that comes while a piece goes waits for that piece and says so",
		"the gate of a run you start too, though the check holds back nothing else of that run")
}

// Run's help names the command that changes each of the machine's two numbers of
// lanes, where it names the number's key.
func TestRunsHelpNamesTheCommandThatChangesTheMachinesNumbersOfLanes(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(newRunCmd(&cli.Output{}, "test").Long), " ")
	testutil.SaysEach(t, "run's help", help,
		"max_ci_lanes_per_machine in the [daemon] table of its config names, 1 when left out: so the gates of two runs never run their commands at once on a machine unless you say so, with `saasy lanes set`",
		"while max_builder_lanes_per_machine of them are held (the [daemon] table of the machine's config, where `saasy lanes set` changes it)")
}

// Run's help names no gh, and says saasy sends the token itself.
func TestRunsHelpSaysSaasySendsTheTokenItself(t *testing.T) {
	t.Parallel()
	long := newRunCmd(&cli.Output{}, "test").Long
	help := strings.Join(strings.Fields(long), " ")
	if noGh.MatchString(help) {
		t.Errorf("run's help names gh:\n%s", long)
	}
	for _, want := range []string{"saasy sends that token to GitHub's API itself", "no host CLI is run"} {
		if !strings.Contains(help, want) {
			t.Errorf("run's help lacks %q:\n%s", want, long)
		}
	}
}
