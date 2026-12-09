package charter

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// What `charter init`, `sync`, and `apply` say of the workspace they wrote,
// each through printWorkspace: the skills' and the subagents' warnings whole,
// and the records clone, by its path where the command made it, or the
// warning whole that says why it could not.
func TestAWritingCommandSaysItsWarningsAndTheRecordsClone(t *testing.T) {
	const (
		skills    = "the Architect's skills were not installed into the workspace: the studio's skill wrong-name names itself other-name"
		subagents = "the studio's subagents were refused, and saasy took every one it had installed out of the workspace: reader.md has no description"
		records   = "/home/mayor/.saasy/projects/town/architect/records"
		recordsNo = "the Architect's records clone was not made: /home/mayor/.saasy/projects/town/architect/records is there and is not a folder; move it away"
	)
	written := []string{"/home/mayor/.saasy/projects/town/workspace/AGENTS.md", "/home/mayor/.saasy/projects/town/workspace/CLAUDE.md", "/home/mayor/.saasy/projects/town/workspace/.claude/settings.json"}
	for _, c := range []struct {
		row  string
		res  WorkspaceResult
		says []string
	}{
		{"the clone made", WorkspaceResult{Written: written, FromCharter: []string{}, SkillsWarning: skills, SubagentsWarning: subagents, Records: records},
			[]string{"  warning: " + skills + "\n", "  warning: " + subagents + "\n", "  made the Architect's records clone at " + records + "\n"}},
		{"the clone not made", WorkspaceResult{Written: written, FromCharter: []string{}, RecordsWarning: recordsNo},
			[]string{"  warning: " + recordsNo + "\n"}},
	} {
		var shown strings.Builder
		printWorkspace(&shown, cli.Palette{}, &c.res)
		for _, line := range c.says {
			if !strings.Contains(shown.String(), line) {
				t.Errorf("%s: the command does not say %q:\n%s", c.row, line, shown.String())
			}
		}
	}
}
