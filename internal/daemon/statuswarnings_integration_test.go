//go:build integration

package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// `serve status` holds its warnings in its text on standard output, a Claude
// login of the layout before among them, and under --json as fields of its
// JSON; it says none of them on standard error either way. Not parallel: it
// sets the config root.
func TestServeStatusHoldsItsWarningsInItsTextAndItsJSON(t *testing.T) {
	remote := recordsRemote(t)
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects["p"] = config.Project{RecordsRemote: remote}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Project("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.Clone(t.Context(), remote, p.Records("p")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Logins(), 0o700); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(p.Logins(), "team.saasy-lock")
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	status := func(asJSON bool) (string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
		RegisterCommands(root, &cli.Output{Stdout: &stdout, Stderr: &stderr, JSON: asJSON}, "test")
		root.SetArgs([]string{"serve", "status", "--project", "p"})
		root.SetContext(t.Context())
		if err := root.Execute(); err != nil {
			t.Fatalf("serve status, --json %v: %v", asJSON, err)
		}
		return stdout.String(), stderr.String()
	}
	const said = " is a Claude account's sign-in time, sign-out time, or lock"
	text, warned := status(false)
	if !strings.Contains(text, "warning: "+lock+said) || strings.Contains(warned, "warning:") {
		t.Errorf("serve status: standard output %q, standard error %q", text, warned)
	}
	asJSON, warned := status(true)
	var full struct {
		SignIns []string `json:"sign_ins"`
	}
	if err := json.Unmarshal([]byte(asJSON), &full); err != nil || !slices.ContainsFunc(full.SignIns, func(s string) bool { return strings.HasPrefix(s, lock+said) }) || strings.Contains(warned, "warning:") {
		t.Errorf("serve status --json: %v; sign_ins %q, standard error %q", err, full.SignIns, warned)
	}
}
