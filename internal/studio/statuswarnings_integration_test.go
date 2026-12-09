//go:build integration

package studio

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// `studio status` holds its warnings in its text on standard output, origin
// out of reach among them, and says none of them on standard error. Not
// parallel: it sets the config root.
func TestStudioStatusHoldsItsWarningsInItsText(t *testing.T) {
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	write(t, filepath.Join(seed, "a.md"), "a\n")
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "first")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{StudioRemote: remote}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p.Studio("town")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Clone(t.Context(), remote, p.Studio("town")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(remote, remote+".gone"); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &stdout, Stderr: &stderr})
	root.SetArgs([]string{"studio", "status", "--project", "town"})
	root.SetContext(t.Context())
	if err := root.Execute(); err != nil {
		t.Fatalf("studio status: %v\n%s", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "  warning: origin could not be fetched, so what it holds is as of the last fetch") || strings.Contains(stderr.String(), "warning:") {
		t.Errorf("studio status: standard output %q, standard error %q", stdout.String(), stderr.String())
	}
}
