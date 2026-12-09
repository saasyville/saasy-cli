package architect

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// saasy architect is refused wherever the session's marker is set to the
// Architect's value or another that is not empty, naming a terminal, before
// it writes anything or hands over; with the marker empty it goes on to its
// next check, here the config that is not there. Its help says so, and
// claims no more than that.
func TestArchitectIsRefusedUnderAnySessionsMarker(t *testing.T) {
	home := testutil.TempHome(t)
	was := handOver
	handOver = func(string, string, []string, []string) error {
		t.Error("the start handed over")
		return nil
	}
	t.Cleanup(func() { handOver = was })
	start := func() error {
		return Start(t.Context(), &cli.Output{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}, Options{})
	}
	for _, value := range []string{config.SessionArchitect, "builder"} {
		t.Setenv(config.EnvSession, value)
		err := start()
		for _, want := range []string{config.EnvSession + " is set", "start it from a terminal", "Nothing was started"} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s=%s: %v; want it refused saying %q", config.EnvSession, value, err, want)
			}
		}
		if there, err := os.ReadDir(home); err != nil || len(there) != 0 {
			t.Errorf("%s=%s: the root holds %v (%v)", config.EnvSession, value, there, err)
		}
	}
	t.Setenv(config.EnvSession, "")
	if err := start(); err == nil || strings.Contains(err.Error(), config.EnvSession) {
		t.Errorf("an empty marker: %v; want the next check's refusal", err)
	}

	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	architect, _, err := root.Find([]string{"architect"})
	if err != nil {
		t.Fatal(err)
	}
	if help := strings.Join(strings.Fields(architect.Long), " "); !strings.Contains(help, "refused wherever "+config.EnvSession+" is set to any value but the empty one") || strings.Contains(help, "before anything else is looked at") {
		t.Errorf("the help does not say the marker refuses it:\n%s", architect.Long)
	}
}
