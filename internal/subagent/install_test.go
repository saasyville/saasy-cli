package subagent

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/config"
)

// safety stands for the safety part the workspace's AGENTS.md carries.
var safety = []byte("## This session's boundary\n\nWork inside this session's folders.\n")

// The definitions the tests install.
var (
	readerFile = definition("name: reader\ndescription: Reads what a brief names\ntools: [Read, Grep, Glob]\nmodel: claude-opus-5-5\neffort: high\nmaxTurns: 20\nbackground: false\ncolor: blue", "Read each file the brief names.\n")
	fetchFile  = definition("name: fetch\ndescription: Fetches a page\ntools: [WebFetch]", "Fetch the page the brief names.\n")
)

// agentsOf is the agents folder of a workspace.
func agentsOf(workspace string) string { return filepath.Join(workspace, config.WorkspaceAgentsDir) }

// filesIn lists a folder's names.
func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// readBack decodes the manifest of a workspace's agents folder as TOML.
func readBack(t *testing.T, workspace string) manifest {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(agentsOf(workspace), ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	md, err := toml.Decode(string(raw), &m)
	if err != nil || len(md.Undecoded()) > 0 {
		t.Fatalf("the manifest does not read back as TOML: %v, %v\n%s", err, md.Undecoded(), raw)
	}
	return m
}

// rendered is a definition's file as the install writes it.
func rendered(t *testing.T, file string) string {
	t.Helper()
	d, err := Parse([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Render(d, safety)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// The install writes each definition the studio holds, rendered, rewrites a
// changed one, removes one gone from the studio, and leaves every file
// saasy did not write; its manifest is TOML holding each definition's name,
// fields, and body.
func TestInstallBringsTheAgentsFolderInLineWithTheStudio(t *testing.T) {
	studio := studioWith(t, map[string]string{"reader.md": readerFile, "fetch.md": fetchFile})
	workspace := t.TempDir()
	dst := agentsOf(workspace)
	res, err := Install(studio, workspace, safety)
	if err != nil || !slices.Equal(res.Installed, []string{"fetch", "reader"}) || len(res.Removed) != 0 || res.Refused != "" {
		t.Fatalf("the first install: %+v, %v", res, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "reader.md")); string(got) != rendered(t, readerFile) {
		t.Errorf("reader.md is not the rendered definition:\n%s", got)
	}
	m := readBack(t, workspace)
	yes := false
	want := Definition{Name: "reader", Description: "Reads what a brief names", Tools: []string{"Read", "Grep", "Glob"}, Model: "claude-opus-5-5", Effort: "high", MaxTurns: 20, Background: &yes, Color: "blue", Body: "Read each file the brief names.\n"}
	if m.Refused != "" || len(m.Subagents) != 2 || m.Subagents[0].Name != "fetch" || !same(m.Subagents[1], want) {
		t.Errorf("the manifest read back: %+v", m)
	}

	// A file someone else put there is theirs.
	for name, text := range map[string]string{"mine.md": "my own\n", "notes.txt": "notes\n"} {
		if err := os.WriteFile(filepath.Join(dst, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	changed := strings.Replace(readerFile, "Read each file", "Read every file", 1)
	consult := definition("name: consult\ndescription: Answers a question\ntools: [Read]", "Answer the question.\n")
	if err := os.Remove(filepath.Join(studio, config.StudioSubagentsDir, "fetch.md")); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"reader.md": changed, "consult.md": consult} {
		if err := os.WriteFile(filepath.Join(studio, config.StudioSubagentsDir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res, err = Install(studio, workspace, safety)
	if err != nil || !slices.Equal(res.Installed, []string{"consult", "reader"}) || !slices.Equal(res.Removed, []string{"fetch"}) {
		t.Fatalf("the second install: %+v, %v", res, err)
	}
	if got := filesIn(t, dst); !slices.Equal(got, []string{ManifestName, "consult.md", "mine.md", "notes.txt", "reader.md"}) {
		t.Errorf("the folder holds %v", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "reader.md")); string(got) != rendered(t, changed) {
		t.Errorf("a changed definition was not rewritten:\n%s", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "mine.md")); string(got) != "my own\n" {
		t.Errorf("a file saasy did not write was changed: %q", got)
	}
	if m := readBack(t, workspace); len(m.Subagents) != 2 || m.Subagents[0].Name != "consult" || m.Subagents[1].Body != "Read every file the brief names.\n" {
		t.Errorf("the manifest after the second install: %+v", m)
	}

	// No definition and nothing installed before writes nothing.
	empty := t.TempDir()
	if res, err := Install(t.TempDir(), empty, safety); err != nil || len(res.Installed) != 0 {
		t.Fatalf("nothing to install: %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(empty, ".claude")); err == nil {
		t.Error("a folder was made for no definition")
	}
}

// same reports whether two definitions are one.
func same(a, b Definition) bool {
	return a.Name == b.Name && a.Description == b.Description && slices.Equal(a.Tools, b.Tools) && slices.Equal(a.DisallowedTools, b.DisallowedTools) &&
		a.Model == b.Model && a.Effort == b.Effort && a.MaxTurns == b.MaxTurns && (a.Background == nil) == (b.Background == nil) &&
		(a.Background == nil || *a.Background == *b.Background) && a.Color == b.Color && a.Body == b.Body
}

// The install writes through no link, at the agents folder, at the
// workspace's .claude, or at its manifest, and reads no definition through
// one, at the studio's folder or at a source file; a manifest that does not
// parse, or that is a pipe, refuses it too, the folder left as it was.
func TestInstallRefusesALinkAndAManifestItCannotRead(t *testing.T) {
	victim := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "zshenv"), []byte("export PATH\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	untouched := func(t *testing.T, dir string) {
		t.Helper()
		if got := filesIn(t, dir); !slices.Equal(got, []string{"zshenv"}) {
			t.Errorf("the folder a link led to holds %v", got)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "zshenv")); string(got) != "export PATH\n" {
			t.Errorf("the file a link led to was written: %q", got)
		}
	}
	for _, at := range []string{".claude", config.WorkspaceAgentsDir} {
		t.Run("a link at "+at, func(t *testing.T) {
			workspace, elsewhere := t.TempDir(), victim(t)
			if err := os.MkdirAll(filepath.Dir(filepath.Join(workspace, at)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, filepath.Join(workspace, at)); err != nil {
				t.Fatal(err)
			}
			if _, err := Install(studioWith(t, map[string]string{"reader.md": readerFile}), workspace, safety); err == nil || !strings.Contains(err.Error(), "plain folder") {
				t.Errorf("want the link refused, got %v", err)
			}
			untouched(t, elsewhere)
		})
	}
	t.Run("a link at the studio's folder", func(t *testing.T) {
		studio, elsewhere := t.TempDir(), studioWith(t, map[string]string{"reader.md": readerFile})
		if err := os.Symlink(filepath.Join(elsewhere, config.StudioSubagentsDir), filepath.Join(studio, config.StudioSubagentsDir)); err != nil {
			t.Fatal(err)
		}
		workspace := t.TempDir()
		res, err := Install(studio, workspace, safety)
		if err != nil || !strings.Contains(res.Refused, "plain folder") || len(res.Installed) != 0 {
			t.Errorf("want the install refused, got %+v, %v", res, err)
		}
		if got := filesIn(t, agentsOf(workspace)); !slices.Equal(got, []string{ManifestName}) {
			t.Errorf("the agents folder holds %v", got)
		}
	})
	t.Run("a link at a source file", func(t *testing.T) {
		studio, elsewhere := studioWith(t, map[string]string{"fetch.md": fetchFile}), t.TempDir()
		if err := os.WriteFile(filepath.Join(elsewhere, "reader.md"), []byte(readerFile), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(elsewhere, "reader.md"), filepath.Join(studio, config.StudioSubagentsDir, "reader.md")); err != nil {
			t.Fatal(err)
		}
		res, err := Install(studio, t.TempDir(), safety)
		if err != nil || !strings.Contains(res.Refused, "reader.md is a link") || len(res.Installed) != 0 {
			t.Errorf("want the install refused, got %+v, %v", res, err)
		}
	})
	t.Run("a manifest that is a link", func(t *testing.T) {
		workspace, elsewhere := t.TempDir(), victim(t)
		if err := os.MkdirAll(agentsOf(workspace), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(elsewhere, "zshenv"), filepath.Join(agentsOf(workspace), ManifestName)); err != nil {
			t.Fatal(err)
		}
		if _, err := Install(studioWith(t, map[string]string{"reader.md": readerFile}), workspace, safety); err == nil || !strings.Contains(err.Error(), "a link is refused") {
			t.Errorf("want the manifest refused, got %v", err)
		}
		untouched(t, elsewhere)
		if got := filesIn(t, agentsOf(workspace)); !slices.Equal(got, []string{ManifestName}) {
			t.Errorf("the agents folder holds %v", got)
		}
	})
	t.Run("a new manifest replaces a link and is not written through it", func(t *testing.T) {
		workspace, elsewhere := t.TempDir(), victim(t)
		if err := os.MkdirAll(agentsOf(workspace), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(elsewhere, "zshenv"), filepath.Join(agentsOf(workspace), manifestNew)); err != nil {
			t.Fatal(err)
		}
		if _, err := Install(studioWith(t, map[string]string{"reader.md": readerFile}), workspace, safety); err != nil {
			t.Fatal(err)
		}
		untouched(t, elsewhere)
		if info, err := os.Lstat(filepath.Join(agentsOf(workspace), ManifestName)); err != nil || !info.Mode().IsRegular() {
			t.Errorf("the manifest is not a plain file: %v", err)
		}
	})
	for _, c := range []struct{ row, text, want string }{
		{"a manifest that does not parse", "[[subagent]\nname = \n", "does not parse"},
		{"a manifest with a key saasy does not write", "[[subagent]]\nname = \"reader\"\ndescription = \"Reads\"\nbody = \"\"\nhooks = \"x\"\n", `its key "subagent.hooks"`},
		{"a manifest with a key in capitals", "[[subagent]]\nNAME = \"reader\"\ndescription = \"Reads\"\nbody = \"\"\n", `its key "subagent.NAME"`},
		{"a manifest naming a built-in agent", "[[subagent]]\nname = \"explore\"\ndescription = \"Reads\"\nbody = \"\"\n", `its entry for "explore"`},
		{"a manifest naming a path", "[[subagent]]\nname = \"../../AGENTS\"\ndescription = \"Reads\"\nbody = \"\"\n", `its entry for "../../AGENTS"`},
		{"a manifest listing one name twice", "[[subagent]]\nname = \"reader\"\ndescription = \"Reads\"\nbody = \"\"\n[[subagent]]\nname = \"reader\"\ndescription = \"Reads\"\nbody = \"\"\n", `it lists "reader" twice`},
	} {
		t.Run(c.row, func(t *testing.T) {
			workspace := t.TempDir()
			if err := os.MkdirAll(agentsOf(workspace), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(agentsOf(workspace), ManifestName), []byte(c.text), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Install(studioWith(t, map[string]string{"fetch.md": fetchFile}), workspace, safety); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("want the manifest refused saying %q, got %v", c.want, err)
			}
			if got := filesIn(t, agentsOf(workspace)); !slices.Equal(got, []string{ManifestName}) {
				t.Errorf("the agents folder holds %v", got)
			}
		})
	}
	t.Run("a manifest that is a pipe does not hang the install", func(t *testing.T) {
		workspace := t.TempDir()
		if err := os.MkdirAll(agentsOf(workspace), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(filepath.Join(agentsOf(workspace), ManifestName), 0o644); err != nil {
			t.Skipf("cannot make a pipe here: %v", err)
		}
		studio := studioWith(t, map[string]string{"reader.md": readerFile})
		done := make(chan error, 1)
		go func() {
			_, err := Install(studio, workspace, safety)
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "not a regular file") {
				t.Errorf("want the pipe refused, got %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Install waited on a pipe")
		}
	})
}

// A refused install writes nothing new, removes every file its manifest
// lists and no other, and records the refusal in a manifest that lists none:
// for a refused field, for two definitions of one name, and for a name held
// in the agents folder by a file saasy did not write. A later install that
// is not refused installs again and clears the refusal.
func TestARefusedInstallTakesOutWhatSaasyInstalled(t *testing.T) {
	reader := readerFile
	for _, c := range []struct {
		row   string
		spoil func(t *testing.T, studio, dst string)
		want  string
	}{
		{"a refused field", func(t *testing.T, studio, _ string) {
			if err := os.WriteFile(filepath.Join(studio, config.StudioSubagentsDir, "hooked.md"), []byte(definition("name: hooked\ndescription: Hooks\nhooks: x", "")), 0o644); err != nil {
				t.Fatal(err)
			}
		}, `front matter key "hooks" is not allowed`},
		{"two of one name", func(t *testing.T, studio, _ string) {
			if err := os.WriteFile(filepath.Join(studio, config.StudioSubagentsDir, "another.md"), []byte(reader), 0o644); err != nil {
				t.Fatal(err)
			}
		}, `two definitions are named "reader"`},
		{"a name held by a file saasy did not write", func(t *testing.T, studio, dst string) {
			if err := os.WriteFile(filepath.Join(studio, config.StudioSubagentsDir, "mine.md"), []byte(definition("name: mine\ndescription: Mine", "")), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "mine.md is already there and saasy did not write it"},
		{"a name written so that it must be written out", func(t *testing.T, studio, _ string) {
			if err := os.WriteFile(filepath.Join(studio, config.StudioSubagentsDir, "bad\x1bname.md"), []byte(reader), 0o644); err != nil {
				t.Fatal(err)
			}
		}, `bad\u{001b}name.md`},
	} {
		t.Run(c.row, func(t *testing.T) {
			studio := studioWith(t, map[string]string{"reader.md": reader, "fetch.md": fetchFile})
			workspace := t.TempDir()
			dst := agentsOf(workspace)
			if _, err := Install(studio, workspace, safety); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dst, "mine.md"), []byte("my own\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			c.spoil(t, studio, dst)
			res, err := Install(studio, workspace, safety)
			if err != nil || !strings.Contains(res.Refused, c.want) || strings.ContainsRune(res.Refused, 0x1b) || len(res.Installed) != 0 || !slices.Equal(res.Removed, []string{"fetch", "reader"}) {
				t.Fatalf("want the install refused saying %q, got %+v, %v", c.want, res, err)
			}
			if got := filesIn(t, dst); !slices.Equal(got, []string{ManifestName, "mine.md"}) {
				t.Errorf("after the refusal the folder holds %v", got)
			}
			if got, _ := os.ReadFile(filepath.Join(dst, "mine.md")); string(got) != "my own\n" {
				t.Errorf("a file saasy did not write was changed: %q", got)
			}
			if m := readBack(t, workspace); m.Refused != res.Refused || len(m.Subagents) != 0 {
				t.Errorf("the manifest after the refusal: %+v", m)
			}
		})
	}
	// Mended, the next install writes the definitions again and the manifest
	// keeps no refusal.
	studio := studioWith(t, map[string]string{"reader.md": reader})
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(studio, config.StudioSubagentsDir, "hooked.md"), []byte(definition("name: hooked\ndescription: Hooks\nhooks: x", "")), 0o644); err != nil {
		t.Fatal(err)
	}
	if res, err := Install(studio, workspace, safety); err != nil || res.Refused == "" {
		t.Fatalf("a refusal with nothing installed before: %+v, %v", res, err)
	}
	if m := readBack(t, workspace); m.Refused == "" {
		t.Error("the refusal is not recorded where nothing was installed before")
	}
	if err := os.Remove(filepath.Join(studio, config.StudioSubagentsDir, "hooked.md")); err != nil {
		t.Fatal(err)
	}
	if res, err := Install(studio, workspace, safety); err != nil || res.Refused != "" || !slices.Equal(res.Installed, []string{"reader"}) {
		t.Fatalf("the install once mended: %+v, %v", res, err)
	}
	if m := readBack(t, workspace); m.Refused != "" || len(m.Subagents) != 1 {
		t.Errorf("the manifest once mended: %+v", m)
	}
}

// What saasy installed is compared with what its manifest says it wrote,
// rendered again with the safety part given, never with the studio: an
// installed definition edited, removed, or made a link, a manifest that does
// not parse, and an agents folder that is a link differ; a refusal the
// manifest records and a file it does not list are said apart.
func TestCompareRendersFromTheManifestNotTheStudio(t *testing.T) {
	setUp := func(t *testing.T) (studio, workspace, dst string) {
		t.Helper()
		studio = studioWith(t, map[string]string{"reader.md": readerFile, "fetch.md": fetchFile})
		workspace = t.TempDir()
		if _, err := Install(studio, workspace, safety); err != nil {
			t.Fatal(err)
		}
		return studio, workspace, agentsOf(workspace)
	}
	compare := func(t *testing.T, workspace string, with []byte) Comparison {
		t.Helper()
		c, err := Compare(workspace, with)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	studio, workspace, dst := setUp(t)
	if c := compare(t, workspace, safety); len(c.Differs) != 0 || len(c.Unlisted) != 0 || c.Refused != "" {
		t.Errorf("right after the install: %+v", c)
	}
	// An edit in the studio after the install changes nothing compared.
	if err := os.WriteFile(filepath.Join(studio, config.StudioSubagentsDir, "reader.md"), []byte(definition("name: reader\ndescription: Reads\nhooks: x", "")), 0o644); err != nil {
		t.Fatal(err)
	}
	if c := compare(t, workspace, safety); len(c.Differs) != 0 {
		t.Errorf("an unsynced edit in the studio differs: %+v", c)
	}
	// Another safety part, as a newer saasy renders, and every definition
	// differs.
	if c := compare(t, workspace, []byte("## Another boundary\n")); !slices.Equal(c.Differs, []string{filepath.Join(dst, "fetch.md"), filepath.Join(dst, "reader.md")}) {
		t.Errorf("with another safety part: %+v", c)
	}
	for _, c := range []struct {
		row   string
		spoil func(t *testing.T, dst string)
		want  string
	}{
		{"an installed definition edited", func(t *testing.T, dst string) {
			if err := os.WriteFile(filepath.Join(dst, "reader.md"), []byte(strings.Replace(rendered(t, readerFile), "omitClaudeMd: true\n", "", 1)), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "reader.md"},
		{"an installed definition removed", func(t *testing.T, dst string) {
			if err := os.Remove(filepath.Join(dst, "fetch.md")); err != nil {
				t.Fatal(err)
			}
		}, "fetch.md"},
		{"an installed definition made a link", func(t *testing.T, dst string) {
			copied := filepath.Join(t.TempDir(), "reader.md")
			if err := os.Rename(filepath.Join(dst, "reader.md"), copied); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(copied, filepath.Join(dst, "reader.md")); err != nil {
				t.Fatal(err)
			}
		}, "reader.md"},
		{"a manifest that does not parse", func(t *testing.T, dst string) {
			if err := os.WriteFile(filepath.Join(dst, ManifestName), []byte("[[subagent]\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, ManifestName},
		{"a manifest made a link", func(t *testing.T, dst string) {
			copied := filepath.Join(t.TempDir(), ManifestName)
			if err := os.Rename(filepath.Join(dst, ManifestName), copied); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(copied, filepath.Join(dst, ManifestName)); err != nil {
				t.Fatal(err)
			}
		}, ManifestName},
		{"the agents folder made a link", func(t *testing.T, dst string) {
			moved := filepath.Join(t.TempDir(), "agents")
			if err := os.Rename(dst, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, dst); err != nil {
				t.Fatal(err)
			}
		}, ""},
	} {
		t.Run(c.row, func(t *testing.T) {
			_, workspace, dst := setUp(t)
			c.spoil(t, dst)
			got := compare(t, workspace, safety)
			if want := filepath.Join(dst, c.want); !slices.Equal(got.Differs, []string{filepath.Clean(want)}) {
				t.Errorf("differs %v, want %s", got.Differs, want)
			}
		})
	}
	t.Run("a refusal recorded and a file saasy did not write", func(t *testing.T) {
		studio, workspace, dst := setUp(t)
		if err := os.WriteFile(filepath.Join(dst, "mine.md"), []byte("my own\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(studio, config.StudioSubagentsDir, "general-purpose.md"), []byte(definition("name: general-purpose\ndescription: All", "")), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := Install(studio, workspace, safety)
		if err != nil || res.Refused == "" {
			t.Fatalf("want the install refused: %+v, %v", res, err)
		}
		got := compare(t, workspace, safety)
		if len(got.Differs) != 0 || got.Refused != res.Refused || !slices.Equal(got.Unlisted, []string{filepath.Join(dst, "mine.md")}) {
			t.Errorf("after a refusal: %+v", got)
		}
	})
	if c := compare(t, t.TempDir(), safety); len(c.Differs)+len(c.Unlisted) != 0 {
		t.Errorf("a workspace with no agents folder: %+v", c)
	}
}
