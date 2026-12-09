//go:build integration

package charter

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// `charter status` holds its warnings in its text on standard output, origin
// out of reach among them, and says none of them on standard error. Not
// parallel: it sets the config root.
func TestCharterStatusHoldsItsWarningsInItsText(t *testing.T) {
	m, remote := seeded(t, base+api)
	if err := os.Rename(remote, remote+".gone"); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvHome, m.p.Root)
	t.Setenv(config.EnvSession, "")
	var stdout, stderr bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &stdout, Stderr: &stderr})
	root.SetArgs([]string{"charter", "status", "--project", "town"})
	root.SetContext(t.Context())
	if err := root.Execute(); err != nil {
		t.Fatalf("charter status: %v", err)
	}
	if !strings.Contains(stdout.String(), "  warning: origin could not be asked where it stands") || strings.Contains(stderr.String(), "warning:") {
		t.Errorf("charter status: standard output %q, standard error %q", stdout.String(), stderr.String())
	}
}
