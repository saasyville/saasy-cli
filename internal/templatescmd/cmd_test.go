package templatescmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// carried is the text saasy carries for a template.
func carried(t *testing.T, name string) []byte {
	t.Helper()
	raw, _, err := templates.Read(templates.Set{}, name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// runCommand executes one saasy command line against this package's
// commands and returns what reached standard output. In a root
// testutil.TempHome made, the command is a terminal's: SAASY_SESSION is unset
// there, and a test that wants the Architect's session's form sets it after.
func runCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var stdout bytes.Buffer
	out := &cli.Output{Stdout: &stdout, Stderr: &bytes.Buffer{}}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().BoolVar(&out.JSON, "json", false, "")
	RegisterCommands(root, out)
	root.SetArgs(args)
	root.SetContext(t.Context())
	err := root.Execute()
	return stdout.String(), err
}

// `saasy templates show` prints the text saasy carries, byte for byte and
// nothing else. A copy under the retired templates folder has no say.
func TestShowPrintsTheEmbeddedText(t *testing.T) {
	root := testutil.TempHome(t)
	p := config.Paths{Root: root}
	if err := os.MkdirAll(filepath.Join(p.Templates(), "instructions"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Templates(), "instructions", "builder.md.tmpl"), []byte("LOCAL ways\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"instructions/builder.md.tmpl", "skills/shared/saasy-ticket/SKILL.md", "presets/go.toml"} {
		want := carried(t, name)
		got, err := runCommand(t, "templates", "show", name)
		if err != nil {
			t.Fatalf("show %s: %v", name, err)
		}
		if got != string(want) {
			t.Errorf("show %s should print the embedded text and nothing else:\n%q\nwant\n%q", name, got, want)
		}
	}
	// Every template is listed as embedded.
	got, err := runCommand(t, "templates", "list")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "\ncharter ") || !strings.Contains(got, "embedded  instructions/builder.md.tmpl") || strings.Contains(got, "protocol") {
		t.Errorf("list printed %q", got)
	}
}

// A name is judged against the embedded tree, and with no project nothing
// on disk is read: a name with .. or a leading slash reaches nothing.
func TestShowRefusesWhatIsNotATemplate(t *testing.T) {
	root := testutil.TempHome(t)
	secret := filepath.Join(root, "config.toml")
	// --project needs a registered project.
	if err := config.Write(secret, config.Default()); err != nil {
		t.Fatal(err)
	}
	if _, err := runCommand(t, "templates", "show", "instructions/builder.md.tmpl", "--project", "nowhere"); err == nil || !strings.Contains(err.Error(), "not registered") {
		t.Errorf("show --project of an unregistered project: %v", err)
	}
	if err := os.WriteFile(secret, []byte("token = \"hunter2\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"nope.md",
		"tree/instructions/builder.md.tmpl",
		// The Builder's instructions' old name.
		"protocol.md.tmpl",
		"../config.toml",
		"skills/../../config.toml",
		secret,
		"/etc/hosts",
	} {
		got, err := runCommand(t, "templates", "show", name)
		if err == nil {
			t.Errorf("show %s: want a refusal, printed %q", name, got)
			continue
		}
		if !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "saasy templates list") {
			t.Errorf("show %s: the error should name it and point to the list, got %v", name, err)
		}
		if got != "" || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("show %s: nothing may be read or printed, got %q, %v", name, got, err)
		}
	}
}

func TestShowJSONCarriesNameSourceAndText(t *testing.T) {
	testutil.TempHome(t)
	const name = "risk-levels.md"
	got, err := runCommand(t, "--json", "templates", "show", name)
	if err != nil {
		t.Fatalf("show %s --json: %v", name, err)
	}
	var shown templates.Shown
	if err := json.Unmarshal([]byte(got), &shown); err != nil {
		t.Fatalf("show %s --json is not one object: %v\n%s", name, err, got)
	}
	if shown.Name != name || shown.Source != "embedded" || shown.Text != string(carried(t, name)) {
		t.Errorf("show %s --json = %+v", name, shown)
	}
}
