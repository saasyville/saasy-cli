package run

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// `saasy records import-rows` is refused from a session before it reads the
// file or the records. The import itself is the ticket package's test of this
// name.
func TestTheRowsImportIsAPersonsAndFillsEachRecordOnce(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	t.Setenv(config.EnvSession, config.SessionArchitect)
	rows := filepath.Join(t.TempDir(), "runs.csv")
	if err := os.WriteFile(rows, []byte("run\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: io.Discard, Stderr: io.Discard}, "test")
	root.SetArgs([]string{"records", "import-rows", rows})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "saasy records import-rows is not run from a session ("+config.EnvSession+" is set)") {
		t.Errorf("from a session: %v", err)
	}
}

// The import's help names the hand-kept rows by their path in the studio.
func TestTheRowsImportsHelpNamesTheRowsByTheirPathInTheStudio(t *testing.T) {
	t.Parallel()
	const want = "Read the hand-kept results/builders/runs.csv and write each row's hand-kept\nfields into the run record"
	if help := newImportRowsCmd(&cli.Output{}).Long; !strings.HasPrefix(help, want) {
		t.Errorf("the import's help does not start %q:\n%s", want, help)
	}
}

// The export's help names its columns after the hand-kept ones, no_result
// among them and what it says, gate_return after cost_equivalent and before
// the record's fields and what it says, and a gate judged again's minutes,
// counted in the run's it continues.
func TestTheExportsHelpNamesItsColumns(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(newExportRowsCmd(&cli.Output{}).Long), " ")
	for _, want := range []string{"then records_commit, fixes, earlier_head, and no_result,", "no_result is yes where the daemon's retry table says the run's end is not the work's",
		"a run the vendor ended on a refused login or account", "a gate judged again is no row, its verdict on the row of the run it continues and its minutes counted in that run's",
		"then gate_return", "retry table judges", "a gate judged again of it", "again from its branch", "unattended", "no interrupt or time limit", "only on checks the work can mend",
		"its branch at origin"} {
		if !strings.Contains(help, want) {
			t.Errorf("the export's help lacks %q:\n%s", want, help)
		}
	}
	cost, returned, fields := strings.Index(help, "then cost_equivalent"), strings.Index(help, "then gate_return"), strings.Index(help, "then every field of the record")
	if cost < 0 || returned < 0 || fields < 0 || cost > returned || returned > fields {
		t.Errorf("the export's help names cost_equivalent at %d, gate_return at %d, and the record's fields at %d, not in that order:\n%s", cost, returned, fields, help)
	}
}

// The export's help says which runs' costs are an equivalent on a person's
// plan, the plan kinds since removed among them, and that a record naming no
// account is counted as money.
func TestTheExportsHelpSaysWhichCostsAreEquivalents(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(newExportRowsCmd(&cli.Output{}).Long), " ")
	for _, want := range []string{"on an account of kind subscription or of the plan kinds since removed, claude and chatgpt", "one whose record names no account, its kind unknown, among them, its cost counted as money"} {
		if !strings.Contains(help, want) {
			t.Errorf("the export's help lacks %q:\n%s", want, help)
		}
	}
}
