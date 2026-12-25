//go:build integration

package charter

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// printed runs one saasy command line of this package's against the machine's
// root, as from a terminal, and returns its standard output.
func (m *machine) printed(asJSON bool, args ...string) string {
	m.t.Helper()
	m.t.Setenv(config.EnvHome, m.p.Root)
	m.t.Setenv(config.EnvSession, "")
	var stdout, stderr bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{JSON: asJSON, Stdout: &stdout, Stderr: &stderr})
	root.SetArgs(append(args, "--project", "town"))
	root.SetContext(m.t.Context())
	if err := root.Execute(); err != nil {
		m.t.Fatalf("saasy %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return stdout.String()
}

// `charter init`, `sync`, and `status`, run as commands, and an apply say the
// same of a commit: the default rules its [rules] off turns off, those its own
// architect/AGENTS.md holds, the old IDs in off, and that the finished file is
// longer than Codex reads. The workspace's AGENTS.md is the charter's file,
// every byte of it, then the default rules that are left, then the safety
// rules. None of it is a problem to status, and an apply that turns another
// rule off and shortens the file says and writes the new state. A Builders'
// own rule that off names is told with the others, since it turns that rule off
// for every run, and one the charter's file holds is told nowhere.
func TestTheCommandsLeaveOutTheDefaultRulesACharterTurnsOffOrHolds(t *testing.T) {
	rule := "- **Our decisions** (`saasy-decisions`). We write them our own way.\n"
	own := "# Town\n\n" + rule + "\n" + strings.Repeat("A line of the project's own words.\n", 1000)
	m, remote := seeded(t, base+api+"\n[rules]\noff = [\"saasy-lessons\", \"saasy-tracks\", \"saasy-steps\", \"saasy-gotchas\"]\n")
	m.write(ArchitectInstructions, own)
	m.commit("the project's own instructions")
	m.git("push", "-q", "origin", "HEAD:main")

	want := DefaultRules{Off: []string{"saasy-steps", "saasy-lessons"}, Held: []string{"saasy-decisions"}, Old: []OldRule{{ID: "saasy-tracks"}, {ID: "saasy-gotchas", Now: "saasy-current-text"}}}
	safety := []string{"saasy-within-the-boundary", "saasy-no-credentials", "saasy-no-record-writes", "saasy-draft-the-charter", "saasy-chiefs-fields", "saasy-chiefs-acts"}
	// file holds m's written AGENTS.md to own and the rules left after it.
	file := func(name string, m *machine, own string, without ...string) {
		t.Helper()
		agents := m.workspaceFile("AGENTS.md")
		after, ok := strings.CutPrefix(agents, own)
		if !ok {
			t.Fatalf("%s: the charter's own file is not first and whole:\n%.400s", name, agents)
		}
		var got []string
		for _, item := range markdown.Parse([]byte(after)).TaggedItems() {
			got = append(got, item.Code)
		}
		left := slices.DeleteFunc(defaultRulesFor(t, templates.RoleArchitect), func(id string) bool { return slices.Contains(without, id) })
		if !slices.Equal(got, slices.Concat(left, safety)) {
			t.Errorf("%s: the rules after the instructions are %q, want %q and the safety rules", name, got, left)
		}
	}
	// says holds a command's text to a line for each thing it says, each known
	// by what it says first.
	says := func(name, text string) {
		t.Helper()
		for _, line := range [][]string{
			{"turns off 2", "[rules] off", "does not write them", "saasy-steps", "saasy-lessons"},
			{"holds 1", ArchitectInstructions, "by ID", "a second time", "saasy-decisions"},
			{"names saasy-tracks", "[rules] off", "turns nothing off", "no rule any more"},
			{"names saasy-gotchas", "[rules] off", "turns nothing off", "saasy-current-text"},
			{"past 32768", "Codex reads no more", ArchitectInstructions, "turn off a default rule", "saasy-decisions"},
		} {
			var said []string
			for _, l := range strings.Split(text, "\n") {
				if strings.Contains(l, line[0]) {
					said = append(said, l)
				}
			}
			if len(said) != 1 {
				t.Errorf("%s says %q on %d lines, want 1:\n%s", name, line[0], len(said), text)
				continue
			}
			testutil.SaysEach(t, name, said[0], line[1:]...)
		}
	}
	// carries holds a command's --json to want: status gives it in its own
	// fields, and the commands that write the workspace in the workspace's.
	carries := func(name, raw string, inWorkspace bool) {
		t.Helper()
		type fields struct {
			DefaultRules DefaultRules `json:"default_rules"`
			SizeWarning  string       `json:"size_warning"`
		}
		var got fields
		var err error
		if inWorkspace {
			var res struct {
				Workspace fields `json:"workspace"`
			}
			err = json.Unmarshal([]byte(raw), &res)
			got = res.Workspace
		} else {
			err = json.Unmarshal([]byte(raw), &got)
		}
		if err != nil || !reflect.DeepEqual(got.DefaultRules, want) || !strings.Contains(got.SizeWarning, "past 32768") {
			t.Errorf("%s --json: %+v, %v; want %+v and the size's warning\n%s", name, got, err, want, raw)
		}
	}

	says("sync", m.printed(false, "charter", "sync"))
	file("sync", m, own, "saasy-steps", "saasy-lessons", "saasy-decisions")
	carries("sync", m.printed(true, "charter", "sync"), true)
	says("status", m.printed(false, "charter", "status"))
	carries("status", m.printed(true, "charter", "status"), false)
	if st := m.c.Status(t.Context()); !st.Clean || len(st.Problems) > 0 {
		t.Errorf("status holds what is left out for a problem: clean %v, %q", st.Clean, st.Problems)
	}

	for _, asJSON := range []bool{false, true} {
		other := newMachine(t, remote)
		out := other.printed(asJSON, "charter", "init")
		if asJSON {
			carries("init", out, true)
		} else {
			says("init", out)
		}
		file("init", other, own, "saasy-steps", "saasy-lessons", "saasy-decisions")
	}

	// An apply of a charter that turns another rule off and is short again.
	short := "# Town\n\n" + rule + "- **Ours** (`saasy-the-codes-way`). A Builders' rule, held here.\n"
	m.draft(ArchitectInstructions, short)
	m.draft(File, strings.Replace(readFile(t, m.c.Dir+"/"+File), `"saasy-lessons", "saasy-tracks", "saasy-steps", "saasy-gotchas"`, `"saasy-the-codes-way", "saasy-one-home"`, 1))
	res, err, shown := m.apply("yes\n", true)
	if err != nil || res.Workspace == nil {
		t.Fatalf("apply: %+v, %v\n%s", res, err, shown)
	}
	if got := res.Workspace.DefaultRules; !reflect.DeepEqual(got, DefaultRules{Off: []string{"saasy-one-home", "saasy-the-codes-way"}, Held: []string{"saasy-decisions"}, Old: []OldRule{}}) || res.Workspace.SizeWarning != "" {
		t.Errorf("apply says %+v, %q", got, res.Workspace.SizeWarning)
	}
	file("apply", m, short, "saasy-one-home", "saasy-decisions")
}
