//go:build integration

package charter

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// statusInstructions runs `saasy charter status --instructions`, with --json
// where asked, against the machine's root, as from a terminal, and returns
// what it printed.
func (m *machine) statusInstructions(jsonOut bool) string {
	m.t.Helper()
	m.t.Setenv(config.EnvHome, m.p.Root)
	m.t.Setenv(config.EnvSession, "")
	var stdout, stderr bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{JSON: jsonOut, Stdout: &stdout, Stderr: &stderr})
	root.SetArgs([]string{"charter", "status", "--instructions", "--project", "town"})
	root.SetContext(m.t.Context())
	if err := root.Execute(); err != nil {
		m.t.Fatalf("charter status --instructions: %v\n%s", err, stderr.String())
	}
	return stdout.String()
}

// `charter status` says which instructions the commit gives the session and
// how they stand against this saasy's: the built-in ones; the charter's own
// with no key, an update waiting; the key at the built-in's version; and
// above it, ahead of this saasy, which nothing refuses and no notice follows.
// `saasy charter status --instructions` prints saasy's current text whole
// for a charter with no file of its own or one at version 0, nothing but the
// standing where no update waits, and, where the built-in has moved on from
// a version of 1 or more, the change from that version's kept text, every
// line marked: from version 1, whose text held rules, the real change, with a
// line above it that says why they are gone. --json carries the same.
func TestStatusSaysTheInstructionsVersionsAndPrintsTheChange(t *testing.T) {
	m, _ := seeded(t, base+api)
	builtin, err := templates.InstructionsVersion()
	if err != nil {
		t.Fatal(err)
	}
	standing := func() InstructionsStanding {
		t.Helper()
		st := m.c.Status(t.Context())
		if st.ArchitectInstructions == nil {
			t.Fatalf("status says nothing of the instructions: %q", st.Problems)
		}
		for _, p := range st.Problems {
			if strings.Contains(p, "instructions") {
				t.Errorf("status's problem: %s", p)
			}
		}
		return *st.ArchitectInstructions
	}
	whole := func(project string) string {
		t.Helper()
		text, err := BuiltinInstructions(project)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}

	// The built-in, whole as the project is given it.
	if got := standing(); got != (InstructionsStanding{Builtin: builtin}) {
		t.Errorf("the built-in's standing: %+v", got)
	}
	if out := m.statusInstructions(false); !strings.HasPrefix(out, fmt.Sprintf("project town\n  with saasy's built-in instructions, version %d\n", builtin)) || !strings.HasSuffix(out, "\n\n"+whole("town")) ||
		len(markdown.Parse([]byte(out)).TaggedItems()) != 0 || slices.Contains(headings(out), defaultHeading) || slices.Contains(headings(out), safetyHeading) {
		t.Errorf("--instructions of the built-in, which holds no rule:\n%s", out)
	}

	// The charter's own, with no key: version 0, an update waits.
	m.write(ArchitectInstructions, "# Town\n\nThe project's own instructions.\n")
	m.commit("own instructions")
	if got := standing(); got != (InstructionsStanding{Builtin: builtin, Own: true, Waiting: true}) {
		t.Errorf("an own file with no key: %+v", got)
	}
	if out := m.statusInstructions(false); !strings.Contains(out, "at version 0, and saasy's built-in are at version") || !strings.HasSuffix(out, "\n\n"+whole("town")) {
		t.Errorf("--instructions from version 0:\n%s", out)
	}
	var got InstructionsChange
	if err := json.Unmarshal([]byte(m.statusInstructions(true)), &got); err != nil || got.Project != "town" || !got.Own || !got.Waiting || got.Version != 0 || got.Builtin != builtin || got.Whole != whole("town") || got.Change != nil {
		t.Errorf("--instructions --json from version 0: %+v, %v", got, err)
	}

	// gone is how an output says that a change takes rules out.
	const gone = "saasy writes its rules itself now"
	text := readFile(t, filepath.Join(m.c.Dir, File))
	keyed := func(v int) {
		t.Helper()
		with := strings.Replace(text, `effort = "xhigh" }`, fmt.Sprintf(`effort = "xhigh", instructions_version = %d }`, v), 1)
		if with == text {
			t.Fatalf("no [architect] to give the key in:\n%s", text)
		}
		m.write(File, with)
		m.commit(fmt.Sprintf("instructions at version %d", v))
	}

	// The key at version 1: the real change from its kept text to the current
	// one, printed whole, with the line above it on the rules that go.
	keyed(1)
	was, err := templates.KeptInstructions(1)
	if err != nil {
		t.Fatal(err)
	}
	change := marked(was, []byte(whole(keptProject)))
	above, ok := strings.CutSuffix(m.statusInstructions(false), "\n\n"+strings.Join(change, "\n")+"\n")
	if !ok || !strings.Contains(above[strings.LastIndex(above, "\n")+1:], gone) {
		t.Errorf("--instructions from version 1: the change is printed whole: %v; above it:\n%s", ok, above)
	}
	got = InstructionsChange{}
	if err := json.Unmarshal([]byte(m.statusInstructions(true)), &got); err != nil || got.Whole != "" || !slices.Equal(got.Change, change) || len(got.RulesGone) != 23 {
		t.Errorf("--instructions --json from version 1: %+v, %v", got, err)
	}

	// The key raised to the built-in's version: nothing waits, nothing is
	// printed but the standing.
	keyed(builtin)
	if got := standing(); got != (InstructionsStanding{Builtin: builtin, Own: true, Version: builtin}) {
		t.Errorf("an own file brought up: %+v", got)
	}
	if out := m.statusInstructions(false); out != fmt.Sprintf("project town\n  with the charter's own instructions, at version %d, as saasy's built-in\n", builtin) {
		t.Errorf("--instructions with nothing waiting:\n%s", out)
	}

	// Ahead of this saasy: said, refused nothing, and no notice.
	keyed(builtin + 1)
	if got := standing(); got != (InstructionsStanding{Builtin: builtin, Own: true, Version: builtin + 1, Ahead: true}) {
		t.Errorf("an own file ahead: %+v", got)
	}
	if _, err := m.open().WriteWorkspace(t.Context()); err != nil {
		t.Fatal(err)
	}
	if agents := m.workspaceFile("AGENTS.md"); !slices.Equal(headings(agents), []string{"Town", defaultHeading, safetyHeading}) {
		t.Errorf("the workspace of a charter ahead:\n%s", agents)
	}

	// A newer built-in: the change from the kept text of the charter's
	// version, every line of both marked.
	withBuiltin(t, builtin+2)
	if got := standing(); got != (InstructionsStanding{Builtin: builtin + 2, Own: true, Version: builtin + 1, Waiting: true}) {
		t.Errorf("an own file behind a newer built-in: %+v", got)
	}
	out := m.statusInstructions(false)
	header := fmt.Sprintf("the change from saasy's built-in instructions at version %d to version %d, rendered for a project named example", builtin+1, builtin+2)
	if !strings.Contains(out, header) || !strings.Contains(out, "\n  # example\n") || !strings.Contains(out, fmt.Sprintf("\n- A line of version %d.\n", builtin+1)) || strings.Contains(out, "\n+ ") || strings.Contains(out, "# town") || strings.Contains(out, gone) {
		t.Errorf("--instructions from a kept version:\n%s", out)
	}
	got = InstructionsChange{}
	if err := json.Unmarshal([]byte(m.statusInstructions(true)), &got); err != nil || got.Whole != "" || len(got.Change) < 10 || got.Change[0] != "  # example" {
		t.Errorf("--instructions --json from a kept version: %+v, %v", got, err)
	}
}
