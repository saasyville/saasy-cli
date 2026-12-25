package charter

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The help of `charter status` gives each cause of the project's rules not
// being known here, and what mends it: the studio's sync the first two, and a
// hand the third, for a project with no rules too; and what is not written
// until then.
func TestTheStatusHelpGivesEachCauseOfRulesNotKnown(t *testing.T) {
	help := strings.Join(strings.Fields(newStatusCmd(&cli.Output{}).Long), " ")
	testutil.SaysEach(t, "the help", help,
		"keeps no commit it synced the studio at, is a problem", "rules that do not read there", "`saasy studio sync` mends both",
		"A studio whose git folder saasy refuses is a problem too", "a project with no rules", "no sync goes through there either", "mend by hand",
		"sync, init, and apply write no workspace", "no Builder's run starts", "refused before it claims its ticket")
}

// The Architect's rules among the project's stand under a heading of their
// own, whose words say which file they come from and when a change there is in
// force, whole, as their file writes them and in its order, with braces no
// template runs. One whose ID the charter's own file holds in a rule's form,
// at any depth, is left out and told, and one its prose or its code names is
// written; a rule of another role is neither written nor told. With none left
// to write there is no heading.
func TestTheProjectsRulesAreWrittenWholeButThoseTheCharterHolds(t *testing.T) {
	architect, builder := []string{templates.RoleArchitect}, []string{templates.RoleBuilder}
	words := "- **Words** (`town-words`). Plain ones, never `{{.Project}}` or {{end}}.\n  - no jargon\n\n  A later paragraph.\n"
	hours, builds := "- **Hours** (`town-hours`). By day.\n", "- **Builds** (`town-builds`). Small ones.\n"
	rules := []studioindex.Rule{{ID: "town-words", Roles: architect, Text: words}, {ID: "town-builds", Roles: builder, Text: builds}, {ID: "town-hours", Roles: append(builder, architect...), Text: hours}}
	rule := func(id string) string { return "- **Ours** (`" + id + "`). In the charter.\n" }
	for _, tc := range []struct {
		row, own string
		rules    []studioindex.Rule
		written  string
		held     []string
	}{
		{"no rule of the project's", "", nil, "", nil},
		{"the built-in instructions", "", rules, words + hours, nil},
		{"an own file that holds none", "# Town\n", rules, words + hours, nil},
		{"one held", "# Town\n\n" + rule("town-words"), rules, hours, []string{"town-words"}},
		{"one held in a deeper list", "# Town\n\n- Ours:\n  " + rule("town-hours"), rules, words, []string{"town-hours"}},
		{"IDs in prose and in code", "# Town\n\nSee `town-words`.\n\n```\n" + rule("town-hours") + "```\n", rules, words + hours, nil},
		{"every one held, a Builder's too", "# Town\n\n" + rule("town-hours") + rule("town-builds") + rule("town-words"), rules, "", []string{"town-words", "town-hours"}},
		{"Builders' rules alone", "# Town\n", rules[1:2], "", nil},
	} {
		out, _ := rulesWorkspaceWith(t, tc.own, tc.rules)
		if got := out.projectRules.Held; got == nil || !slices.Equal(got, tc.held) {
			t.Errorf("%s: held %#v, want %q and no list missing", tc.row, got, tc.held)
		}
		_, after, there := cutAt(string(out.instructions), projectHeading)
		if there != (tc.written != "") {
			t.Errorf("%s: the project's rules have a heading: %v\n%s", tc.row, there, out.instructions)
		}
		if !there {
			for _, r := range rules {
				if bytes.Contains(out.instructions, []byte(r.Text)) {
					t.Errorf("%s: %s is written", tc.row, r.ID)
				}
			}
			continue
		}
		part, _, _ := cutAt(after, safetyHeading)
		// The rules begin at the part's first item, where the parser reads one.
		items := markdown.Parse([]byte(part)).WholeItems()
		if len(items) == 0 {
			t.Fatalf("%s: the part holds no rule:\n%s", tc.row, part)
		}
		lines := strings.SplitAfter(part, "\n")
		opening, written := strings.Join(lines[:items[0].Line-1], ""), strings.Join(lines[items[0].Line-1:], "")
		testutil.SaysEach(t, tc.row, opening, "this project's own rules", "from `studio/rules/project.md`", "in force once the Chief", "synced the studio")
		if written != tc.written+"\n" {
			t.Errorf("%s: written\n%s\nwant\n%s", tc.row, written, tc.written)
		}
	}
}
