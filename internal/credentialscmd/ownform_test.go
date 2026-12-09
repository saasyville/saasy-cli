package credentialscmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// apart runs one command line and returns what it printed on standard output
// and on standard error, each apart.
func apart(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var o, e bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	out := &cli.Output{Stdout: &o, Stderr: &e}
	root.PersistentFlags().BoolVar(&out.JSON, "json", false, "")
	RegisterCommands(root, out)
	root.SetArgs(args)
	root.SetContext(t.Context())
	err = root.Execute()
	return o.String(), e.String(), err
}

// `credentials encrypt` and `decrypt` print no result, under --json as
// without it: nothing on standard output, what each did said on standard
// error.
func TestEncryptAndDecryptPrintNoResultUnderJSON(t *testing.T) {
	sealing(t)
	for _, c := range []struct{ command, said string }{
		{"encrypt", "every secret in it is sealed to it"},
		{"decrypt", "every secret in it is, and it holds no key"},
	} {
		stdout, stderr, err := apart(t, "credentials", c.command, "--json")
		if err != nil || stdout != "" || !strings.Contains(stderr, c.said) {
			t.Errorf("credentials %s --json: %v; standard output %q, standard error %q", c.command, err, stdout, stderr)
		}
	}
}

// `credentials list` holds its warnings in its text on standard output, a
// Claude login of the layout before among them, and says none of them on
// standard error.
func TestCredentialsListHoldsItsWarningsInItsText(t *testing.T) {
	p, _ := machine(t, config.Accounts{})
	if err := os.MkdirAll(p.Logins(), 0o700); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(p.Logins(), "team.saasy-lock")
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := apart(t, "credentials", "list")
	if err != nil || !strings.Contains(stdout, "\nwarning: "+lock+" is a Claude account's sign-in time, sign-out time, or lock") || strings.Contains(stderr, "warning:") {
		t.Errorf("credentials list: %v; standard output %q, standard error %q", err, stdout, stderr)
	}
}
