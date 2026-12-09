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
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The daemon never reads the publishing App's key, and no child of it holds
// it: serve's start takes both its variables out of the daemon's own
// environment unread, both set as a read of them would refuse; and a run the
// daemon starts gets neither variable in its environment, whatever the
// daemon's own still held, nor the key on its pipe, whatever the daemon's
// Secrets held. A run's own read is run's test of this name.
func TestARunAndTheDaemonNeverReadThePublishingKey(t *testing.T) {
	const key = "-----BEGIN RSA PRIVATE KEY-----\nbm90IHRoZSBwdWJsaXNoaW5nIEFwcCdzIGtleQ==\n-----END RSA PRIVATE KEY-----"
	root := t.TempDir()
	t.Setenv(config.EnvHome, root)
	t.Setenv("HOME", t.TempDir())
	for _, name := range run.EnvNames {
		t.Setenv(name, "")
	}
	if err := config.Save(config.Paths{Root: root}, config.Default()); err != nil {
		t.Fatal(err)
	}
	t.Setenv(run.EnvGitHubPublisherKey, key)
	t.Setenv(run.EnvGitHubPublisherKeyFile, "not a path")
	cmd := newServeCmd(&cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}, "test")
	cmd.SetArgs([]string{})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetContext(t.Context())
	// Refused by the hosts' check, after the secrets are read and taken out.
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), run.EnvGitHubToken+" is not set") {
		t.Errorf("serve's start: %v", err)
	}
	for _, name := range []string{run.EnvGitHubPublisherKey, run.EnvGitHubPublisherKeyFile} {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("the daemon's own environment still holds %s", name)
		}
	}

	// A child, its environment and its pipe.
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	record := recordingChild(t, s)
	s.o.Secrets = run.Secrets{GitHub: "github-token-of-twenty-chars", GitHubPublisherKey: key}
	t.Setenv(run.EnvGitHubPublisherKey, "the-daemons-own-"+run.EnvGitHubPublisherKey)
	t.Setenv(run.EnvGitHubPublisherKeyFile, filepath.Join(t.TempDir(), "publisher.pem"))
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "publishing key"})
	if err != nil {
		t.Fatal(err)
	}
	s.launch(tk, s.o.Secrets, time.Hour, false)
	await(t, logged, "the child's end", func() bool { return s.children.Count() == 0 })
	env, err := os.ReadFile(filepath.Join(record, "env"))
	if err != nil || !strings.Contains(string(env), "PATH=") {
		t.Fatalf("the child's environment was not recorded: %v", err)
	}
	for _, line := range strings.Split(string(env), "\n") {
		if name, _, _ := strings.Cut(line, "="); name == run.EnvGitHubPublisherKey || name == run.EnvGitHubPublisherKeyFile {
			t.Errorf("the child's environment holds %s", name)
		}
	}
	piped, _ := os.ReadFile(filepath.Join(record, "pipe"))
	if strings.Contains(string(piped), run.EnvGitHubPublisherKey) || strings.Contains(string(piped), "bm90IHRoZSBwdWJsaXNoaW5n") {
		t.Errorf("the child's pipe holds the publishing key")
	}
	if got, _ := readPiped(t, piped); got.GitHubPublisherKey != "" || got.GitHub != s.o.Secrets.GitHub {
		t.Errorf("the child reads from its pipe what the daemon did not hand it")
	}
}
