package main

import (
	"bytes"
	"os"
	"slices"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
)

// The start of every command that runs takes the reviewer App's key's two
// variables out of saasy's own environment unread, but serve's, which reads
// them itself (cli.ReviewerKey, in the tree on saasy serve alone, not on serve
// status): with no config to read, with one, and in commands that read their
// own secrets, saasy run and saasy architect among them, each refused at once
// from a session after the start. A stand-in carrying the annotation finds
// them.
func TestEveryCommandButServeHasTheReviewersKeyTakenOut(t *testing.T) {
	t.Setenv("SAASY_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	newOut := func() *cli.Output { return &cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}} }
	pair := []string{run.EnvGitHubReviewerKey, run.EnvGitHubReviewerKeyFile}
	var found []string
	for _, c := range []struct {
		name    string
		args    []string
		session string
	}{
		{"no config to read", []string{"version"}, ""},
		{"the start that writes the config", []string{"init"}, ""},
		{"a config read", []string{"version"}, ""},
		{"saasy run", []string{"run", "ex-0000000"}, config.SessionArchitect},
		{"saasy architect", []string{"architect"}, config.SessionArchitect},
		{"saasy review", []string{"review", "ex-0000000"}, config.SessionArchitect},
		{"serve status", []string{"serve", "status"}, config.SessionArchitect},
		{"a command reading the key", []string{"reviewer-stand-in"}, ""},
	} {
		t.Setenv(run.EnvGitHubReviewerKey, "the-reviewers-key-by-value")
		t.Setenv(run.EnvGitHubReviewerKeyFile, "/keys/reviewer.pem")
		t.Setenv(config.EnvSession, c.session)
		root := newRoot(newOut())
		root.AddCommand(&cobra.Command{Use: "reviewer-stand-in", Annotations: map[string]string{cli.ReviewerKey: "read at its start"}, RunE: func(*cobra.Command, []string) error {
			found = nil
			for _, name := range pair {
				if _, set := os.LookupEnv(name); set {
					found = append(found, name)
				}
			}
			return nil
		}})
		root.SetArgs(c.args)
		root.SetContext(t.Context())
		if err := root.Execute(); err != nil && c.session == "" {
			t.Fatalf("%s: %v", c.name, err)
		}
		for _, name := range pair {
			if _, set := os.LookupEnv(name); set != (c.args[0] == "reviewer-stand-in") {
				t.Errorf("%s: saasy's own environment holds %s: %v", c.name, name, set)
			}
		}
	}
	if !slices.Equal(found, pair) {
		t.Errorf("the command that reads the key found %q", found)
	}
	var readers []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Annotations[cli.ReviewerKey] != "" {
			readers = append(readers, c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(newRoot(newOut()))
	if !slices.Equal(readers, []string{"saasy serve"}) {
		t.Errorf("the commands that read the reviewer's key: %q, want saasy serve alone", readers)
	}
}
