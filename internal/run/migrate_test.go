package run

import (
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// saasy records migrate is refused from a session before it reads anything,
// and while a run of the project holds its Builder's run lock on this machine,
// naming the Builder; free, the locks refuse nothing. The pass itself is the
// ticket package's test of this name.
func TestRecordsMigrateRewritesEveryFileOnce(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	t.Setenv(config.EnvSession, config.SessionArchitect)
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: io.Discard, Stderr: io.Discard}, "test")
	root.SetArgs([]string{"records", "migrate"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "is not run from a session ("+config.EnvSession+" is set)") {
		t.Errorf("from a session: %v", err)
	}

	p := config.Paths{Root: t.TempDir()}
	if err := runsGoing(p, "proj"); err != nil {
		t.Errorf("no lock: %v", err)
	}
	release, err := acquireLock(p, "proj", "api", boundRun)
	if err != nil {
		t.Fatal(err)
	}
	if err := runsGoing(p, "proj"); err == nil || !strings.Contains(err.Error(), "builder api: run "+boundRun) {
		t.Errorf("a run going: %v", err)
	}
	release()
	if err := runsGoing(p, "proj"); err != nil {
		t.Errorf("a lock let go: %v", err)
	}

	// Its help names the version it writes, from SchemaVersion, and says a
	// file of version 2 to the one before it is left as it is.
	migrate, _, err := root.Find([]string{"records", "migrate"})
	if err != nil {
		t.Fatal(err)
	}
	v := strconv.Itoa(ticket.SchemaVersion)
	if !strings.Contains(migrate.Short, "as version "+v+", in one commit") || !strings.Contains(migrate.Long, "at schema version 1 as version "+v+",") || !strings.Contains(migrate.Long, "A file at version 2 to "+strconv.Itoa(ticket.SchemaVersion-1)+" is left as it is, and read as version "+v) || !strings.Contains(migrate.Long, "a saasy that\nreads version "+v) {
		t.Errorf("records migrate's help:\n%s\n%s", migrate.Short, migrate.Long)
	}
}
