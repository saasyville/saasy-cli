//go:build integration

package ticket

import (
	"os"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// A ticket command's write, which moves the records' commit, wakes the
// project's daemon on this machine once; a command that writes nothing wakes
// nothing, a refused write among them, and neither does a write from the
// Architect's session, which moves its own clone's commit.
func TestAWriteWakesTheDaemonOnceAndNothingElseDoes(t *testing.T) {
	p, _ := backlogHome(t)
	woke := 0
	was := wakeDaemon
	wakeDaemon = func(at config.Paths, project string) bool {
		if at.Root == p.Root && project == "p" {
			woke++
		}
		return true
	}
	t.Cleanup(func() { wakeDaemon = was })
	wakes := func(want int, args ...string) {
		t.Helper()
		before := woke
		_, _, err := command(t, true, args...)
		if got := woke - before; got != want {
			t.Errorf("%v (%v) woke the daemon %d times, want %d", args, err, got, want)
		}
	}
	tk := ticketOut(t, "ticket", "create", "--to", "api", "--title", "wakes", "--level", "2")
	if woke != 1 {
		t.Errorf("a create woke the daemon %d times, want once", woke)
	}
	wakes(1, "ticket", "update", tk.ID, "--comment", "a word")
	wakes(0, "ticket", "list")
	wakes(0, "ticket", "get", tk.ID)
	wakes(0, "ticket", "schedule", tk.ID)

	if err := os.MkdirAll(p.Architect("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	clone := p.ArchitectRecords("p")
	if err := vcs.CloneNoLocal(t.Context(), p.Records("p"), clone); err != nil {
		t.Fatal(err)
	}
	head := testutil.GitOut(t, clone, "rev-parse", "HEAD")
	t.Setenv(config.EnvSession, config.SessionArchitect)
	wakes(0, "ticket", "create", "--to", "api", "--title", "from the session", "--level", "2")
	if testutil.GitOut(t, clone, "rev-parse", "HEAD") == head {
		t.Error("the session's create did not move its clone's commit: the test proves nothing")
	}
}
