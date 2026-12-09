package scancmd

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// The help names an allow-list that does not parse among the problems, which
// exit 1, apart from a read that failed, a scan that could not be made, which
// exits 2, so that a script that reads the status knows which one a broken
// list gives.
func TestTheHelpTellsAListThatDoesNotParseFromAReadThatFailed(t *testing.T) {
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	cmd, _, err := root.Find([]string{"scan"})
	if err != nil {
		t.Fatal(err)
	}
	help := strings.Join(strings.Fields(cmd.Long), " ")
	for _, says := range []string{
		"is a problem, and so is a list that does not parse.",
		"1 on any hit or problem, a list that does not parse among them, and 2 on a scan that could not be made: a usage error, a read that failed, the allow-list's among them,",
	} {
		if !strings.Contains(help, says) {
			t.Errorf("the help does not say %q:\n%s", says, cmd.Long)
		}
	}
	if strings.Contains(help, "cannot be read") {
		t.Errorf("the help names a list that cannot be read, which a reader takes for a read that failed:\n%s", cmd.Long)
	}
}
