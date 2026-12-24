//go:build integration

package charter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/subagent"
)

// subagentFile is a definition in the studio's subagents folder.
func subagentFile(name, body string) string {
	return "---\nname: " + name + "\ndescription: Does what " + name + " is for\ntools: [Read, Grep]\nmodel: claude-opus-5-5\neffort: high\n---\n" + body
}

// studioSubagent writes a definition into the machine's studio.
func (m *machine) studioSubagent(file, text string) {
	m.t.Helper()
	dir := m.p.StudioSubagents("town")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

// The safety rules after an installed definition's body are the ones the
// workspace's AGENTS.md carries on the same machine, with its paths, whether
// the instructions there are the built-in ones or the charter's own. The
// default rules that stand before them there are not appended, nor is the
// notice of an update that follows them: the definition is its fields with
// saasy's omitClaudeMd, its body as read, and the safety rules alone.
func TestASubagentCarriesTheSafetyPartTheInstructionsCarry(t *testing.T) {
	m, _ := seeded(t, base+api)
	body := "Read each file the brief names.\nReport what it holds.\n"
	m.studioSubagent("reader.md", subagentFile("reader", body))
	installed := filepath.Join(m.p.WorkspaceAgents("town"), "reader.md")
	for _, own := range []bool{false, true} {
		if own {
			m.write(ArchitectInstructions, "# Town\n\nThe project's own instructions.\n")
			m.commit("the project's own instructions")
		}
		res, err := m.open().WriteWorkspace(t.Context())
		if err != nil || res.Subagents == nil || !slices.Equal(res.Subagents.Installed, []string{"reader"}) || res.SubagentsWarning != "" {
			t.Fatalf("own %v: %+v, %v", own, res, err)
		}
		agents := m.workspaceFile("AGENTS.md")
		before, safety, found := cutAt(agents, safetyHeading)
		if !found || !slices.Contains(headings(before), defaultHeading) {
			t.Fatalf("own %v: AGENTS.md holds no safety rules after its default rules:\n%s", own, agents)
		}
		safety, _, noticed := cutAt(safety, noticeHeading)
		if noticed != own {
			t.Fatalf("own %v: the notice in AGENTS.md: %v", own, noticed)
		}
		if noticed {
			// The blank line between the two is neither's.
			safety = strings.TrimSuffix(safety, "\n")
		}
		if !strings.Contains(safety, m.p.Charter("town")) || !strings.Contains(safety, m.p.ArchitectRecords("town")) {
			t.Errorf("own %v: the safety rules name none of this machine's paths:\n%s", own, safety)
		}
		want := "---\nname: \"reader\"\ndescription: \"Does what reader is for\"\ntools: [\"Read\", \"Grep\"]\nmodel: \"claude-opus-5-5\"\neffort: \"high\"\nomitClaudeMd: true\n---\n" + body + "\n" + safety
		if got := readFile(t, installed); got != want {
			t.Errorf("own %v: the installed definition:\n%s\nwant:\n%s", own, got, want)
		}
	}
}

// `charter status` names an installed definition edited, removed, or made a
// link, and a manifest that does not parse, as workspace files that differ,
// and a sync writes them again; an edit in the studio's subagents folder that
// no sync has installed differs from nothing. A refusal the last install
// recorded is named, in text and in --json, and so is a file in the agents
// folder saasy did not write, a note; neither is a difference.
func TestStatusNamesAnInstalledSubagentThatDiffers(t *testing.T) {
	m, _ := seeded(t, base+api)
	m.studioSubagent("reader.md", subagentFile("reader", "Read.\n"))
	m.studioSubagent("fetch.md", subagentFile("fetch", "Fetch.\n"))
	if res, err := m.c.Sync(t.Context(), SyncOptions{}); err != nil || res.Workspace == nil || res.Workspace.Subagents == nil || !slices.Equal(res.Workspace.Subagents.Installed, []string{"fetch", "reader"}) {
		t.Fatalf("the sync that installs them: %+v, %v", res.Workspace, err)
	}
	dst := m.p.WorkspaceAgents("town")
	reader, fetch, manifest := filepath.Join(dst, "reader.md"), filepath.Join(dst, "fetch.md"), filepath.Join(dst, subagent.ManifestName)
	clean := func(when string) {
		t.Helper()
		if st := m.c.Status(t.Context()); len(st.Workspace) != 0 || !st.Clean || st.SubagentsRefused != "" || len(st.SubagentsUnlisted) != 0 {
			t.Fatalf("%s: workspace %v, problems %v, refused %q, unlisted %v, clean %v", when, st.Workspace, st.Problems, st.SubagentsRefused, st.SubagentsUnlisted, st.Clean)
		}
	}
	clean("after the install")
	m.studioSubagent("reader.md", subagentFile("reader", "Read it all, and more.\n"))
	clean("after an edit in the studio no sync installed")

	written, err := os.ReadFile(reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		row   string
		spoil func()
		path  string
	}{
		{"an installed definition edited", func() {
			if err := os.WriteFile(reader, []byte(strings.Replace(string(written), "omitClaudeMd: true\n", "", 1)), 0o644); err != nil {
				t.Fatal(err)
			}
		}, reader},
		{"an installed definition removed", func() {
			if err := os.Remove(fetch); err != nil {
				t.Fatal(err)
			}
		}, fetch},
		{"an installed definition made a link", func() {
			copied := filepath.Join(t.TempDir(), "reader.md")
			if err := os.Rename(reader, copied); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(copied, reader); err != nil {
				t.Fatal(err)
			}
		}, reader},
		{"a manifest that does not parse", func() {
			if err := os.WriteFile(manifest, []byte("[[subagent]\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, manifest},
	} {
		c.spoil()
		st := m.c.Status(t.Context())
		if !slices.Equal(st.Workspace, []string{c.path}) || st.Clean {
			t.Errorf("%s: workspace %v, clean %v", c.row, st.Workspace, st.Clean)
		}
		var shown strings.Builder
		printStatus(&shown, cli.Palette{}, st)
		// The path as status prints it, cut where it is long, as a temp
		// folder as long as a macOS terminal's makes it.
		if !strings.Contains(shown.String(), "workspace: 1 workspace file(s) are not what the commit gives; `saasy charter sync` writes them again\n    "+printable(c.path)+"\n") {
			t.Errorf("%s: status says:\n%s", c.row, shown.String())
		}
		// A manifest that does not parse refuses the install, so the sync
		// cannot mend it: it is mended by hand, as its refusal says.
		if c.path == manifest {
			res, err := m.c.Sync(t.Context(), SyncOptions{})
			if err != nil || res.Workspace == nil || !strings.Contains(res.Workspace.SubagentsWarning, "does not parse") {
				t.Errorf("%s: the sync: %+v, %v", c.row, res.Workspace, err)
			}
			for _, path := range []string{manifest, reader, fetch} {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
		}
		if _, err := m.c.Sync(t.Context(), SyncOptions{}); err != nil {
			t.Fatal(err)
		}
		clean("after the sync that mends " + c.row)
		if written, err = os.ReadFile(reader); err != nil {
			t.Fatal(err)
		}
	}

	// A refused install: the sync goes through with a warning, and status
	// names the refusal it recorded and stays clean.
	m.studioSubagent("hooked.md", "---\nname: hooked\ndescription: Hooks\nhooks: x\n---\n")
	m.write(File, base+api+"\n# a change\n")
	res, err := m.c.Sync(t.Context(), SyncOptions{})
	if err != nil || !res.Pushed || res.Workspace == nil || !strings.Contains(res.Workspace.SubagentsWarning, `front matter key "hooks" is not allowed`) || !slices.Equal(res.Workspace.Subagents.Removed, []string{"fetch", "reader"}) {
		t.Fatalf("a refused definition: %v, %+v", err, res.Workspace)
	}
	for _, path := range []string{reader, fetch} {
		if _, err := os.Lstat(path); err == nil {
			t.Errorf("%s stays after a refused install", path)
		}
	}
	// And a file saasy did not write, a note.
	mine := filepath.Join(dst, "mine.md")
	if err := os.WriteFile(mine, []byte("my own\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := m.c.Status(t.Context())
	if !strings.Contains(st.SubagentsRefused, "hooks") || !slices.Equal(st.SubagentsUnlisted, []string{mine}) || len(st.Workspace) != 0 || !st.Clean {
		t.Fatalf("after a refused install: refused %q, unlisted %v, workspace %v, clean %v", st.SubagentsRefused, st.SubagentsUnlisted, st.Workspace, st.Clean)
	}
	var shown strings.Builder
	printStatus(&shown, cli.Palette{}, st)
	for _, want := range []string{
		"warning: the last install of the studio's subagents was refused, and saasy installed none: ",
		"note: " + printable(mine) + " is there: saasy did not write it, nor checks it, and the harness loads it as a subagent's definition\n",
		"  clean\n",
	} {
		if !strings.Contains(shown.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, shown.String())
		}
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Refused  string   `json:"subagents_refused"`
		Unlisted []string `json:"subagents_unlisted"`
		Clean    bool     `json:"clean"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Refused != st.SubagentsRefused || !slices.Equal(got.Unlisted, []string{mine}) || !got.Clean {
		t.Errorf("--json after a refused install: %s, %v", raw, err)
	}
}

// A refused install is a warning of the command, never its failure, every
// name and path in it written out, as the skills' warning is; project add's
// renderer says it beside the skills'.
func TestTheSubagentsWarningWritesEachNameOutAndFailsNothing(t *testing.T) {
	m, remote := seeded(t, base+api)
	m.studioSubagent("bad\x1bname.md", subagentFile("reader", ""))
	res, err := m.c.Sync(t.Context(), SyncOptions{})
	if err != nil || res.Workspace == nil || len(res.Workspace.Written) != 3 {
		t.Fatalf("a sync with a refused definition: %+v, %v", res.Workspace, err)
	}
	warning := res.Workspace.SubagentsWarning
	if strings.ContainsRune(warning, 0x1b) || !strings.Contains(warning, `bad\u{001b}name.md`) || !strings.Contains(warning, "the studio's subagents were refused") {
		t.Errorf("the warning: %q", warning)
	}
	var shown strings.Builder
	printWorkspace(&shown, cli.Palette{}, res.Workspace)
	if !strings.Contains(shown.String(), "warning: "+warning+"\n") {
		t.Errorf("the sync says:\n%s", shown.String())
	}
	_, said, err := RenderWorkspace(t.Context(), m.p.Root, "town", config.Project{CharterRemote: remote})
	if err != nil || said != warning {
		t.Errorf("project add's renderer says %q, %v; want %q", said, err, warning)
	}
}
