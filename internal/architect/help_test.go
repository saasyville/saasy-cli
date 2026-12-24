package architect

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// `saasy architect --help` gives each cause of the project's rules not being
// known here among what stops a start, and what mends it: the studio's sync
// the first two, and a hand the third, for a project with no rules too.
func TestArchitectsHelpGivesEachCauseOfRulesNotKnown(t *testing.T) {
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	cmd, _, err := root.Find([]string{"architect"})
	if err != nil {
		t.Fatal(err)
	}
	testutil.SaysEach(t, "the help", strings.Join(strings.Fields(cmd.Long), " "),
		"keeps no commit it last synced the studio at", "the rules there do not read", "`saasy studio sync` mends both",
		"saasy refuses the studio's git folder", "a project with no rules", "mended by hand")
}

// `saasy architect --help` names the reviewer App's key among what every
// command's start takes out unnamed, and the warning of the opt-in that lets
// the daemon post the session's requests unseen.
func TestArchitectsHelpNamesTheReviewersKeyAndTheOptIn(t *testing.T) {
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	cmd, _, err := root.Find([]string{"architect"})
	if err != nil {
		t.Fatal(err)
	}
	help := strings.Join(strings.Fields(cmd.Long), " ")
	for _, want := range []string{
		"The setup token's variable, CLAUDE_CODE_OAUTH_TOKEN, the publishing App's key, and saasy's reviewer App's key, SAASY_GITHUB_REVIEWER_KEY and its _FILE variable, are taken out at this command's start, as at that of every command that does not read them, and are not named",
		"Where the charter's [reviewer] sets unseen_requests = true, it warns at every start",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("the help lacks %q:\n%s", want, cmd.Long)
		}
	}
}
