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

// saasy records migrate and records import-rows are refused under a
// session's marker other than the Architect's, a Builder's, in their words,
// before either reads or writes anything under saasy's root. The Architect's
// rows are TestRecordsMigrateRewritesEveryFileOnce and
// TestTheRowsImportIsAPersonsAndFillsEachRecordOnce.
func TestTheRecordsCommandsAreRefusedUnderAnySessionsMarker(t *testing.T) {
	root := t.TempDir()
	t.Setenv(config.EnvHome, root)
	t.Setenv(config.EnvSession, "builder")
	rows := filepath.Join(t.TempDir(), "runs.csv")
	if err := os.WriteFile(rows, []byte("run\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"records migrate":     {"records", "migrate"},
		"records import-rows": {"records", "import-rows", rows},
	} {
		cmd := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
		RegisterCommands(cmd, &cli.Output{Stdout: io.Discard, Stderr: io.Discard}, "test")
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil || !strings.HasPrefix(err.Error(), "saasy "+name+" is not run from a session ("+config.EnvSession+" is set):") || !strings.HasSuffix(err.Error(), "; run it in your own terminal") {
			t.Errorf("%s=builder %s: %v", config.EnvSession, name, err)
		}
		if left, err := os.ReadDir(root); err != nil || len(left) > 0 {
			t.Errorf("%s=builder %s wrote under saasy's root: %v, %v", config.EnvSession, name, left, err)
		}
	}
}
