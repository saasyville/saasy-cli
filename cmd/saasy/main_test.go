package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
)

func TestVersionPrintsVersionAndRoot(t *testing.T) {
	t.Setenv("SAASY_HOME", t.TempDir())
	var stdout, stderr bytes.Buffer
	out := &cli.Output{Stdout: &stdout, Stderr: &stderr}

	root := newRoot(out)
	root.SetArgs([]string{"version"})
	if err := root.Execute(); err != nil {
		t.Fatalf("version: %v", err)
	}
	got := stdout.String()
	if !strings.Contains(got, "Saasyville dev") {
		t.Errorf("human output missing version: %q", got)
	}
	if !strings.Contains(got, "config root: ") {
		t.Errorf("human output missing root: %q", got)
	}
}

// The version and the help name the product, Saasyville: the version's line
// first, then the config root as before; the version's and the root's help;
// and --json as it was, with no name in it. The command stays saasy.
func TestTheVersionAndTheHelpNameSaasyville(t *testing.T) {
	t.Setenv("SAASY_HOME", t.TempDir())
	home, err := config.Root()
	if err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	root := newRoot(&cli.Output{Stdout: &stdout, Stderr: &bytes.Buffer{}})
	root.SetArgs([]string{"version"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if want := "Saasyville dev (" + runtime.Version() + ")\nconfig root: " + home + "\n"; stdout.String() != want {
		t.Errorf("saasy version printed %q, want %q", stdout.String(), want)
	}
	version, _, _ := root.Find([]string{"version"})
	if root.Use != "saasy" || root.Short != "Saasyville: repo-owning agents, tickets, and a daemon that keeps them honest" || version.Short != "Print Saasyville's version and the config root" {
		t.Errorf("the help: %q %q, version %q", root.Use, root.Short, version.Short)
	}
	stdout.Reset()
	root = newRoot(&cli.Output{Stdout: &stdout, Stderr: &bytes.Buffer{}, JSON: true})
	root.SetArgs([]string{"version", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || !slices.Equal(slices.Sorted(maps.Keys(got)), []string{"go_version", "root", "version"}) || got["version"] != "dev" || got["root"] != home {
		t.Errorf("saasy version --json: %s, %v", stdout.String(), err)
	}
}

// Every command's start takes the accounts' secrets out unless the command
// reads them itself: the commands that read an account's secret carry
// cli.OwnSecrets each, and nothing else does, a parent of one among them,
// since the root reads the running command's own annotation. The scrub of
// serve status's git is TestNoProgramSaasyStartsHoldsAnAccountsSecret.
func TestEachCommandThatReadsASecretSaysSoItself(t *testing.T) {
	root := newRoot(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	own := map[string]bool{}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Annotations[cli.OwnSecrets] != "" {
			own[c.CommandPath()] = true
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	want := []string{"saasy architect", "saasy credentials decrypt", "saasy credentials encrypt", "saasy credentials list", "saasy review", "saasy run", "saasy serve"}
	if got := slices.Sorted(maps.Keys(own)); !slices.Equal(got, want) {
		t.Errorf("the commands that read their secrets themselves: %q, want %q", got, want)
	}
}

// The start of every command that runs takes the publishing App's key's two
// variables out of saasy's own environment unread, before anything else:
// with no config to read, with one, and in a command that reads its own
// secrets. A command that publishes, by its own annotation, alone finds
// them, reads them with its Builder's host's secret, and takes every secret's
// variable out itself, an account's having gone at its start. The tree's one
// such command is saasy publish, and no command carries both its annotation
// and the one of a command that reads the accounts' secrets itself, which
// would leave those in its environment.
func TestEveryCommandThatRunsHasThePublishingKeyTakenOutButOneThatPublishes(t *testing.T) {
	t.Setenv("SAASY_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv(config.EnvSession, "")
	execute := func(root *cobra.Command, args ...string) error {
		root.SetArgs(args)
		root.SetContext(t.Context())
		return root.Execute()
	}
	newOut := func() *cli.Output { return &cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}} }
	for _, c := range []struct {
		name    string
		args    []string
		session string
	}{
		{"no config to read", []string{"version"}, ""},
		{"the start that writes the config", []string{"init"}, ""},
		{"a config read", []string{"version"}, ""},
		// Refused at once from the Architect's session, after the start.
		{"a command that reads its own secrets", []string{"review", "ex-0000000"}, config.SessionArchitect},
	} {
		t.Setenv(run.EnvGitHubPublisherKey, "the-publishing-key-by-value")
		t.Setenv(run.EnvGitHubPublisherKeyFile, "not a path")
		t.Setenv(config.EnvSession, c.session)
		if err := execute(newRoot(newOut()), c.args...); err != nil && c.session == "" {
			t.Fatalf("%s: %v", c.name, err)
		}
		for _, name := range []string{run.EnvGitHubPublisherKey, run.EnvGitHubPublisherKeyFile} {
			if _, set := os.LookupEnv(name); set {
				t.Errorf("%s: saasy's own environment still holds %s", c.name, name)
			}
		}
	}
	t.Setenv(config.EnvSession, "")

	// A command that publishes, as one would be registered, on a machine
	// whose config names an account's secret.
	p := config.Paths{Root: os.Getenv(config.EnvHome)}
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Accounts = config.Accounts{config.ServerAnthropic: {"team": {Kind: config.AccountAPIKey, Secret: "TEAM_CLAUDE_KEY"}}}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	root := newRoot(newOut())
	var found, account bool
	var read run.Secrets
	root.AddCommand(&cobra.Command{
		Use:         "publish-stand-in",
		Annotations: map[string]string{cli.PublishingKey: "read at its start"},
		RunE: func(*cobra.Command, []string) error {
			_, found = os.LookupEnv(run.EnvGitHubPublisherKey)
			_, account = os.LookupEnv("TEAM_CLAUDE_KEY")
			var err error
			read, _, err = run.PublisherFromEnv(config.Host{Kind: config.HostGitHub, Identity: config.IdentityToken})
			return err
		},
	})
	t.Setenv(run.EnvGitHubPublisherKey, "the-publishing-key-by-value")
	t.Setenv(run.EnvGitHubPublisherKeyFile, "")
	t.Setenv(run.EnvGitHubToken, "the-builders-token-by-value")
	t.Setenv(run.EnvAPIKey, "the-login-by-value")
	t.Setenv(run.EnvSetupToken, "the-setup-token-by-value")
	t.Setenv("TEAM_CLAUDE_KEY", "the-accounts-secret-by-value")
	if err := execute(root, "publish-stand-in"); err != nil || !found || read.GitHubPublisherKey.Reveal() != "the-publishing-key-by-value" || read.GitHub.Reveal() != "the-builders-token-by-value" {
		t.Errorf("a command that publishes: found %v, %v", found, err)
	}
	if account || read.Login != "" || len(read.Accounts) != 0 {
		t.Errorf("a command that publishes held the login or an account's secret")
	}
	for _, name := range append(slices.Clone(run.EnvNames), "TEAM_CLAUDE_KEY") {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("a command that publishes leaves %s in saasy's own environment", name)
		}
	}

	// The walk names a command carrying both annotations, as a stand-in shows.
	if publishers, both := publishersOf(newRoot(newOut())); !slices.Equal(publishers, []string{"saasy publish"}) || len(both) != 0 {
		t.Errorf("commands that read the publishing App's key: %q, and with the accounts' secrets too: %q; want saasy publish alone", publishers, both)
	}
	root = newRoot(newOut())
	root.AddCommand(&cobra.Command{Use: "both-stand-in", Annotations: map[string]string{cli.PublishingKey: "x", cli.OwnSecrets: "x"}})
	if _, both := publishersOf(root); !slices.Equal(both, []string{"saasy both-stand-in"}) {
		t.Errorf("a command carrying both annotations: %q", both)
	}
}

// Every command's start takes the setup token's variable and its _FILE
// variable out of saasy's own environment unread, before the config is read
// and whether or not it reads, a command that publishes among them, so that no
// program saasy starts inherits a token left in a person's shell. The git a
// command starts is cmd/saasy's TestNoProgramSaasyStartsHoldsAnAccountsSecret.
func TestEveryCommandsStartTakesTheSetupTokenOut(t *testing.T) {
	t.Setenv("SAASY_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv(config.EnvSession, "")
	var held []string
	stand := func() *cobra.Command {
		root := newRoot(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		root.AddCommand(&cobra.Command{Use: "publish-stand-in", Annotations: map[string]string{cli.PublishingKey: "read at its start"}, RunE: func(*cobra.Command, []string) error {
			for _, name := range []string{run.EnvSetupToken, run.EnvSetupToken + "_FILE"} {
				if _, set := os.LookupEnv(name); set {
					held = append(held, name)
				}
			}
			return nil
		}})
		return root
	}
	for _, c := range []struct {
		name string
		args []string
	}{
		{"no config to read", []string{"version"}},
		{"the start that writes the config", []string{"init"}},
		{"a config read", []string{"version"}},
		{"a command that publishes", []string{"publish-stand-in"}},
	} {
		t.Setenv(run.EnvSetupToken, "the-setup-token-by-value")
		t.Setenv(run.EnvSetupToken+"_FILE", "/tokens/setup")
		held = nil
		root := stand()
		root.SetArgs(c.args)
		root.SetContext(t.Context())
		if err := root.Execute(); err != nil || len(held) != 0 {
			t.Errorf("%s: %v, the command held %v", c.name, err, held)
		}
		for _, name := range []string{run.EnvSetupToken, run.EnvSetupToken + "_FILE"} {
			if _, set := os.LookupEnv(name); set {
				t.Errorf("%s: saasy's own environment still holds %s", c.name, name)
			}
		}
	}
}

// publishersOf walks the command tree for the commands that read the
// publishing App's key (cli.PublishingKey), and those of them that read the
// accounts' secrets themselves too (cli.OwnSecrets), whose start would then
// leave an account's secret in a command that holds the publishing key.
func publishersOf(root *cobra.Command) (publishers, both []string) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Annotations[cli.PublishingKey] != "" {
			publishers = append(publishers, c.CommandPath())
			if c.Annotations[cli.OwnSecrets] != "" {
				both = append(both, c.CommandPath())
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	return publishers, both
}

// A help, a flag that does not parse, an argument count a command refuses,
// and a command that is not there end saasy before any command runs: neither
// the root's start, so the publishing App's key is still in saasy's own
// environment, nor the command, so nothing is started that could inherit
// it. A stand-in command shows the command not run; with its arguments right
// it runs, after the start has taken the key out.
func TestAHelpAFlagOrAnArgumentCountRefusedEndsBeforeAnyCommandRuns(t *testing.T) {
	t.Setenv("SAASY_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv(config.EnvSession, "")
	var ran bool
	stand := func() *cobra.Command {
		root := newRoot(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		cmd := &cobra.Command{
			Use:  "early-stand-in <one>",
			Args: cobra.ExactArgs(1),
			RunE: func(*cobra.Command, []string) error { ran = true; return nil },
		}
		cmd.Flags().Bool("known", false, "")
		root.AddCommand(cmd)
		return root
	}
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"a help", []string{"early-stand-in", "--help"}, ""},
		{"a flag that does not parse", []string{"early-stand-in", "x", "--no-such-flag"}, "unknown flag: --no-such-flag"},
		{"no argument", []string{"early-stand-in"}, "accepts 1 arg(s), received 0"},
		{"two arguments", []string{"early-stand-in", "x", "y"}, "accepts 1 arg(s), received 2"},
		{"a command that is not there", []string{"no-such-command"}, `unknown command "no-such-command"`},
		{"run's help", []string{"run", "--help"}, ""},
		{"review with no ticket", []string{"review"}, "accepts 1 arg(s), received 0"},
	} {
		t.Setenv(run.EnvGitHubPublisherKey, "the-publishing-key-by-value")
		ran = false
		root := stand()
		root.SetArgs(c.args)
		root.SetContext(t.Context())
		err := root.Execute()
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		if ran {
			t.Errorf("%s: the command ran", c.name)
		}
		if _, set := os.LookupEnv(run.EnvGitHubPublisherKey); !set {
			t.Errorf("%s: the root's start ran", c.name)
		}
	}
	t.Setenv(run.EnvGitHubPublisherKey, "the-publishing-key-by-value")
	root := stand()
	root.SetArgs([]string{"early-stand-in", "x", "--known"})
	root.SetContext(t.Context())
	if err := root.Execute(); err != nil || !ran {
		t.Errorf("the stand-in with its arguments right: ran %v, %v", ran, err)
	}
	if _, set := os.LookupEnv(run.EnvGitHubPublisherKey); set {
		t.Errorf("the stand-in ran with the publishing key in saasy's own environment")
	}
}

// A config that does not parse does not stop saasy version, and leaves the
// log level at info; a config that reads sets the log level it names.
func TestAConfigThatDoesNotParseStopsNoVersionAndOneThatReadsSetsTheLogLevel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SAASY_HOME", home)
	t.Setenv(config.EnvSession, "")
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
	p := config.Paths{Root: home}
	if err := os.MkdirAll(p.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	version := func(body string) error {
		t.Helper()
		if err := os.WriteFile(p.Config(), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		root := newRoot(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
		root.SetArgs([]string{"version"})
		root.SetContext(t.Context())
		return root.Execute()
	}
	ctx := t.Context()
	if err := version("schema_version = 1\nlog_level = [\"debug\"\n"); err != nil {
		t.Errorf("saasy version with a config that does not parse: %v", err)
	}
	if !slog.Default().Enabled(ctx, slog.LevelInfo) || slog.Default().Enabled(ctx, slog.LevelDebug) {
		t.Error("a config that does not parse moved the log level from info")
	}
	for level, c := range map[string]struct{ on, off slog.Level }{
		"debug": {slog.LevelDebug, slog.LevelDebug - 1},
		"error": {slog.LevelError, slog.LevelWarn},
	} {
		if err := version("schema_version = 1\nlog_level = \"" + level + "\"\n"); err != nil {
			t.Fatalf("saasy version with log_level %s: %v", level, err)
		}
		if !slog.Default().Enabled(ctx, c.on) || slog.Default().Enabled(ctx, c.off) {
			t.Errorf("log_level %s: the log does not print at %v and above alone", level, c.on)
		}
	}
}

func TestVersionJSON(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SAASY_HOME", home)
	var stdout bytes.Buffer
	out := &cli.Output{Stdout: &stdout, Stderr: &bytes.Buffer{}}

	root := newRoot(out)
	root.SetArgs([]string{"version", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("version --json: %v", err)
	}
	var info versionInfo
	if err := json.Unmarshal(stdout.Bytes(), &info); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, stdout.String())
	}
	if info.Version != "dev" {
		t.Errorf("version = %q, want dev", info.Version)
	}
	if info.Root != home {
		t.Errorf("root = %q, want %q", info.Root, home)
	}
}
