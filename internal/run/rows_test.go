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
// the record's fields and what it says: the retry table's judgement of the
// record alone, apart from what most often follows it and what the code does
// instead, and no lost lease among those; and a gate judged again's minutes,
// counted in the run's it continues.
func TestTheExportsHelpNamesItsColumns(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(newExportRowsCmd(&cli.Output{}).Long), " ")
	for _, want := range []string{"then records_commit, fixes, earlier_head, and no_result,", "no_result is yes where the daemon's retry table says the run's end is not the work's",
		"a run the vendor ended on a refused login or account", "a gate judged again is no row, its verdict on the row of the run it continues and its minutes counted in that run's",
		"then gate_return", "retry table judges", "a gate judged again of it", "again from its branch", "unattended", "the daemon started", "neither an interrupt nor the time limit",
		"checks the work can mend", "on nothing else", "pushed its branch to origin", "judgement of the record alone", "whatever followed it", "most often",
		"hands the ticket back", "no retry counted", "the next run to carry on from the branch", "a shadow's end hands back no ticket", "a ticket moved since the run failed",
		"or taken up by another run", "is left where it is", "once the ticket's round has had all the runs its limit allows", "the next claim writes the ticket blocked",
		"in place of a next run"} {
		if !strings.Contains(help, want) {
			t.Errorf("the export's help lacks %q:\n%s", want, help)
		}
	}
	// A lost lease is no end of a run there: the daemon waits for each run's
	// end and the retry it writes before it lets the lease go.
	if strings.Contains(help, "lost lease") {
		t.Errorf("the export's help still names a lost lease:\n%s", help)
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
