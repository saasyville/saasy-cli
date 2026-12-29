package run

import (
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// saasy records migrate is refused from a session before it reads anything,
// and while any run of the project holds its own lock on this machine, naming
// each and its Builder; free, the locks refuse nothing. The pass itself is the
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
	release, err := acquireRunLock(p, "proj", "api", boundRun)
	if err != nil {
		t.Fatal(err)
	}
	if err := runsGoing(p, "proj"); err == nil || !strings.Contains(err.Error(), "builder api: run "+boundRun) {
		t.Errorf("a run going: %v", err)
	}
	const otherRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e41"
	other, err := acquireRunLock(p, "proj", "api", otherRun)
	if err != nil {
		t.Fatal(err)
	}
	if err := runsGoing(p, "proj"); err == nil || !strings.Contains(err.Error(), "builder api: run "+boundRun) || !strings.Contains(err.Error(), "builder api: run "+otherRun) {
		t.Errorf("two runs of one Builder going: %v", err)
	}
	release()
	if err := runsGoing(p, "proj"); err == nil || strings.Contains(err.Error(), boundRun) || !strings.Contains(err.Error(), "builder api: run "+otherRun) {
		t.Errorf("one of two runs of a Builder ended: %v", err)
	}
	other()
	if err := runsGoing(p, "proj"); err != nil {
		t.Errorf("a lock let go: %v", err)
	}
	if path := p.RunLock("proj", "api", otherRun); os.Geteuid() != 0 { // root opens a file of any mode
		if err := os.WriteFile(path, nil, 0); err != nil {
			t.Fatal(err)
		}
		look := LookAtLock(path)
		if err := runsGoing(p, "proj"); err == nil || look.Err == nil || !strings.Contains(err.Error(), look.Err.Error()) {
			t.Errorf("a lock that cannot be looked at (%+v): %v", look, err)
		}
	}
	// A file in the place of the locks' folder: they cannot be listed.
	if err := errors.Join(os.MkdirAll(p.Project("other"), 0o755), os.WriteFile(p.Locks("other"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	refusedUnder(t, "locks that cannot be listed", runsGoing(p, "other"), CodeRunLocksUnlistable, false)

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
