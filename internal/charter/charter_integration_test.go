//go:build integration

package charter

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// machine is one config root with the project "town", standing in for one
// of a project's machines.
type machine struct {
	t *testing.T
	p config.Paths
	c Clone
}

// newMachine makes a config root whose project names remote as its
// charter's. The charter is not cloned yet.
func newMachine(t *testing.T, remote string) *machine {
	t.Helper()
	testutil.RequireGit(t)
	p := config.Paths{Root: t.TempDir()}
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{CharterRemote: remote}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Project("town"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &machine{t: t, p: p, c: At(p, "town", cfg.Projects["town"])}
}

// join clones the charter onto the machine.
func (m *machine) join() *machine {
	m.t.Helper()
	if err := vcs.Clone(m.t.Context(), m.c.Remote, m.c.Dir); err != nil {
		m.t.Fatal(err)
	}
	return m
}

func (m *machine) git(args ...string) string {
	m.t.Helper()
	return testutil.GitOut(m.t, m.c.Dir, args...)
}

func (m *machine) write(name, content string) {
	m.t.Helper()
	path := filepath.Join(m.c.Dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

// commit commits everything in the clone's folder by hand, as a person
// would, and returns the commit.
func (m *machine) commit(message string) string {
	m.t.Helper()
	m.git("add", "-A")
	m.git("commit", "-q", "-m", message)
	return m.git("rev-parse", "HEAD")
}

func (m *machine) open() *Charter {
	m.t.Helper()
	ch, err := m.c.Open(m.t.Context())
	if err != nil {
		m.t.Fatalf("Open: %v", err)
	}
	return ch
}

// base is a charter's top: its threat level and the Architect's table,
// inline so that a key written after it stays at the top.
const base = top + "architect = { model = \"claude-opus-5-5\", effort = \"xhigh\" }\n"

// top is base with no [architect], for a test that writes its own.
const top = "schema_version = 1\nticket_prefix = \"tw\"\nthreat_level = 5\n"

// rosterOf is the roster a fixture's charter of text is given
// (testutil.Completed): every entry its tables name, turned on.
func rosterOf(text string) string {
	_, roster := testutil.Completed(text)
	return roster
}

var (
	api = testutil.CharterBuilder("api", "git@example.invalid:town/api.git", "go")
	web = testutil.CharterBuilder("web", "git@example.invalid:town/web.git", "go")
)

// seeded is a remote that holds a charter with the given text, and the
// machine that pushed it.
func seeded(t *testing.T, text string) (*machine, string) {
	t.Helper()
	remote := testutil.BareRemote(t)
	m := newMachine(t, remote).join()
	// Completed as a fixture's charter is, with the roster that turns on
	// every entry its tables name (testutil.Completed).
	text, roster := testutil.Completed(text)
	m.write(File, text)
	if roster != "" {
		m.write(RosterFile, roster)
	}
	m.commit("charter")
	m.git("push", "-q", "origin", "HEAD:main")
	m.git("fetch", "-q", "origin")
	// The workspace as project add leaves it: written from the commit. A
	// text that does not check gets none, and the test that seeded it is
	// about that.
	if ch, err := m.c.Open(t.Context()); err == nil {
		if _, err := ch.WriteWorkspace(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return m, remote
}

// sorted joins paths in name order: git lists changed files before new ones.
func sorted(paths []string) string {
	list := append([]string{}, paths...)
	sort.Strings(list)
	return strings.Join(list, ",")
}

func wantErr(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want an error containing %q, got none", parts)
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("want an error containing %q, got: %v", part, err)
		}
	}
}

// A file changed on disk and not committed changes nothing any command
// reads.
func TestTheCharterIsReadFromItsCommit(t *testing.T) {
	m, _ := seeded(t, base+api)
	committed := m.git("rev-parse", "HEAD")

	// An edit, a new file, and then no file at all: none of it is read.
	m.write(File, base+api+web)
	m.write(Readme, "notes\n")
	ch := m.open()
	if ch.Commit != committed || ch.TicketPrefix != "tw" || strings.Join(ch.Builders.Names(), ",") != "api" {
		t.Errorf("the charter as read = commit %s, prefix %s, builders %v; want the commit's", ch.Commit, ch.TicketPrefix, ch.Builders.Names())
	}
	if got := sorted(ch.Uncommitted); got != Readme+","+File {
		t.Errorf("uncommitted = %v, want both changed paths named", ch.Uncommitted)
	}
	if w := ch.Warning(); !strings.Contains(w, File) || !strings.Contains(w, "saasy charter sync") {
		t.Errorf("warning = %q, want the path and what commits it", w)
	}
	raw, found, err := ch.ReadFile(t.Context(), File, maxFile)
	if err != nil || !found || string(raw) != base+api {
		t.Errorf("a file read through the charter = %q, %v, %v; want the committed text", raw, found, err)
	}
	if _, found, err := ch.ReadFile(t.Context(), Readme, maxFile); found || err != nil {
		t.Errorf("a file that is only on disk was read: found %v, %v", found, err)
	}

	if err := os.Remove(filepath.Join(m.c.Dir, File)); err != nil {
		t.Fatal(err)
	}
	if ch := m.open(); strings.Join(ch.Builders.Names(), ",") != "api" {
		t.Errorf("with charter.toml gone from disk, builders = %v", ch.Builders.Names())
	}
	// Even text on disk that is no charter at all stops no reader.
	m.write(File, "this is not TOML = = =\n")
	if ch := m.open(); ch.Commit != committed {
		t.Errorf("a broken file on disk changed what is read: %s", ch.Commit)
	}

	// A clean clone has nothing to warn of.
	m.git("checkout", "-q", "--", ".")
	m.git("clean", "-fdq")
	if ch := m.open(); len(ch.Uncommitted) != 0 || ch.Warning() != "" {
		t.Errorf("a clean clone: uncommitted %v, warning %q", ch.Uncommitted, ch.Warning())
	}
}

// `run` refuses while a change is there that nobody committed.
func TestRunRefusesACharterWithUncommittedChanges(t *testing.T) {
	m, _ := seeded(t, base+api)
	m.write(File, base+api+web)
	_, err := m.c.OpenForRun(t.Context())
	wantErr(t, err, "uncommitted changes", File, "no run is started", "saasy charter sync")

	m.write(Readme, "an untracked file is a change too\n")
	m.git("checkout", "-q", "--", File)
	_, err = m.c.OpenForRun(t.Context())
	wantErr(t, err, "uncommitted changes", Readme)

	if err := os.Remove(filepath.Join(m.c.Dir, Readme)); err != nil {
		t.Fatal(err)
	}
	ch, err := m.c.OpenForRun(t.Context())
	if err != nil || strings.Join(ch.Builders.Names(), ",") != "api" {
		t.Fatalf("a clean charter, level with origin, is opened for a run: %+v, %v", ch, err)
	}
}

// An override its reader cannot use refuses the charter, in the commit and
// on disk, with the file named; one that can be used is read, and the
// charter's commit then holds the templates every reader takes. A Builder
// whose policy names a preset nobody has is refused.
func TestAnOverrideThatCannotBeUsedIsRefused(t *testing.T) {
	const hooksWithoutGuard = `{"hooks":{"PostToolUse":[{"matcher":"Write","hooks":[{"type":"command","command":"saasy hook size-budget"}]}]}}` + "\n"
	bad := map[string]struct {
		path, content, want string
	}{
		"Builder's instructions that do not parse":   {"templates/instructions/builder.md.tmpl", "You are {{.Builder.Name\n", "templates/instructions/builder.md.tmpl cannot be used"},
		"Builder's instructions, an unknown field":   {"templates/instructions/builder.md.tmpl", "You are {{.Builder.Nmae}}.\n", "templates/instructions/builder.md.tmpl cannot be used"},
		"Builder's instructions that render nothing": {"templates/instructions/builder.md.tmpl", "{{if false}}x{{end}}\n", "renders to nothing"},
		"Builder's instructions at their old name":   {"templates/protocol.md.tmpl", "You are {{.Builder.Name}}.\n", "templates/instructions/builder.md.tmpl"},
		"hooks without the guard":                    {"templates/hooks.json.tmpl", hooksWithoutGuard, "hook guard"},
		"hooks that are not JSON":                    {"templates/hooks.json.tmpl", "{not json\n", "templates/hooks.json.tmpl cannot be used"},
		"a preset under the wrong name":              {"templates/presets/go.toml", "name = \"python\"\n", "names itself"},
		"a preset with an unknown key":               {"templates/presets/go.toml", "name = \"go\"\nalow = []\n", "alow"},
		"budgets with no tier":                       {"templates/budgets.toml", "x = 1\n", "templates/budgets.toml cannot be used"},
		"a spec with no level-two heading":           {"templates/spec.md.tmpl", "# Spec\n\nText.\n", "no level-two heading"},
		"risk levels that are empty":                 {"templates/risk-levels.md", "\n\n", "it is empty"},
		"a ticket template with a shell block":       {"templates/ticket.md.tmpl", "## Inputs\n\n!`cat /etc/passwd`\n", "shell block"},
		"a ticket template with a control character": {"templates/ticket.md.tmpl", "## Inputs\n\x0b\n", "control character"},
		"a template that is not UTF-8":               {"templates/risk-levels.md", "# Levels \xff\n", "not UTF-8"},
		// What the launch does with a file is more than parsing it, and the
		// check holds each to the launch's own code and data. A ticket
		// template whose shell block shows only when rendered with the run's
		// data (no ticket ID); a preset the launch would refuse for its rule,
		// its variable, its relative path, or its path in the clone; hooks
		// the launch would refuse or that carry a guard that never blocks.
		"a ticket template with a shell block in a branch the run takes": {"templates/ticket.md.tmpl", "## Inputs\n{{if not .Ticket.ID}}{{\"!\"}}{{\"`\"}}cat /etc/passwd{{\"`\"}}{{end}}\n", "shell block"},
		"a preset with a rule the launch refuses":                        {"templates/presets/go.toml", "name = \"go\"\nallow = [\"Bash(*)\"]\n", "templates/presets/go.toml cannot be used"},
		"a preset with a reserved variable":                              {"templates/presets/go.toml", "name = \"go\"\n[env]\nCLAUDE_CODE_PLUGIN_DIRS = \"/x\"\n", "CLAUDE_CODE_PLUGIN_DIRS"},
		"a preset with a relative path":                                  {"templates/presets/go.toml", "name = \"go\"\nread_paths = [\"cache\"]\n", "absolute"},
		"a preset with a path in the clone":                              {"templates/presets/go.toml", "name = \"go\"\nwrite_paths = [\"{clone}/out\"]\n", "inside"},
		"a preset with an unknown placeholder":                           {"templates/presets/go.toml", "name = \"go\"\nread_paths = [\"{nope}/x\"]\n", "placeholder"},
		"hooks with a SessionStart hook":                                 {"templates/hooks.json.tmpl", `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guard"}]}],"SessionStart":[{"hooks":[{"type":"command","command":"saasy hook guard"}]}]}}` + "\n", "SessionStart"},
		"hooks whose guard has a flag":                                   {"templates/hooks.json.tmpl", `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guard --bogus"}]}]}}` + "\n", "no hook of saasy's"},
		"hooks whose guard is misspelled":                                {"templates/hooks.json.tmpl", `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guardian"}]}]}}` + "\n", "no hook of saasy's"},
		"hooks whose matcher has a space":                                {"templates/hooks.json.tmpl", `{"hooks":{"PreToolUse":[{"matcher":"Bash |Edit","hooks":[{"type":"command","command":"saasy hook guard"}]}]}}` + "\n", "not tool names"},
		"hooks whose guard times out at once":                            {"templates/hooks.json.tmpl", `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guard","timeout":1}]}]}}` + "\n", "blocks nothing"},
		"budgets with a pattern that is none":                            {"templates/budgets.toml", "[[tier]]\nname = \"a\"\nlines = 9\npaths = [\"blueprints/[\"]\n", "is not a pattern"},
		// The boundary's own rules on a preset's paths, and the diff limit a
		// run renders with.
		"a preset with a write path outside the run":                   {"templates/presets/go.toml", "name = \"go\"\nwrite_paths = [\"{cache}/out\"]\n", "inside the run directory"},
		"a preset with a read path that is the home":                   {"templates/presets/go.toml", "name = \"go\"\nread_paths = [\"{home}\"]\n", "holds"},
		"a ticket template with a shell block at the run's diff limit": {"templates/ticket.md.tmpl", "## Inputs\n{{if ge .Builder.MaxDiffLines 1000}}{{\"!\"}}{{\"`\"}}x{{\"`\"}}{{end}}\n", "shell block"},
		"hooks with an event saasy does not know":                      {"templates/hooks.json.tmpl", `{"hooks":{"PreToolUSE":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guard"}]}]}}` + "\n", "not a hook event"},
	}
	for name, c := range bad {
		t.Run(name+", in the commit", func(t *testing.T) {
			m, _ := seeded(t, base+api)
			m.write(c.path, c.content)
			m.commit("planted")
			_, err := m.c.Open(t.Context())
			var ce *CheckError
			if !errors.As(err, &ce) {
				t.Fatalf("want the charter refused as one that does not check, got: %v", err)
			}
			wantErr(t, err, c.want)
		})
		t.Run(name+", on disk", func(t *testing.T) {
			m, _ := seeded(t, base+api)
			before := m.git("rev-parse", "HEAD")
			m.write(c.path, c.content)
			_, err := m.c.Sync(t.Context(), SyncOptions{})
			var ce *CheckError
			if !errors.As(err, &ce) {
				t.Fatalf("want the files refused as a charter that does not check, got: %v", err)
			}
			wantErr(t, err, c.want, "Nothing was committed")
			if got := m.git("rev-parse", "HEAD"); got != before {
				t.Errorf("a commit was made of files that do not check: %s", got)
			}
		})
	}
	t.Run("a builder with no policy", func(t *testing.T) {
		m, _ := seeded(t, base+strings.Replace(api, "policy = \"go\"\n", "", 1))
		_, err := m.c.Open(t.Context())
		wantErr(t, err, `builder "api" has no policy`)
	})
	t.Run("a preset nobody has", func(t *testing.T) {
		m, _ := seeded(t, base+strings.Replace(api, "policy = \"go\"", "policy = \"rust\"", 1))
		_, err := m.c.Open(t.Context())
		wantErr(t, err, `builder "api"`, "no preset presets/rust.toml")
		// With the preset in the charter, the Builder is registered.
		m.write("templates/presets/rust.toml", "name = \"rust\"\nallow = [\"Bash(cargo:*)\"]\n")
		m.commit("rust")
		ch := m.open()
		if raw, src, err := templates.Read(ch.Templates, "presets/rust.toml"); err != nil || src != templates.SourceCharter || !strings.Contains(string(raw), "cargo") {
			t.Errorf("the charter's preset: %s, %v", src, err)
		}
	})
	t.Run("overrides that can be used are read, and from the commit", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		m.write("templates/risk-levels.md", "# The town's levels\n")
		m.write("templates/instructions/builder.md.tmpl", "You are {{.Builder.Name}} of {{.Project}}. Town ways.\n")
		m.commit("overrides")
		ch := m.open()
		if got := ch.Templates.Overrides(); strings.Join(got, " ") != "instructions/builder.md.tmpl risk-levels.md" {
			t.Errorf("Overrides = %v", got)
		}
		if out, err := templates.BuilderInstructions(ch.Templates, templates.Data{Project: "town", Builder: templates.Builder{Name: "api"}}); err != nil || out != "You are api of town. Town ways.\n" {
			t.Errorf("the Builder's instructions from the charter: %q, %v", out, err)
		}
		// Edited on disk since: the commit's text is what is read, and the
		// folder is said to differ.
		m.write("templates/risk-levels.md", "edited\n")
		ch = m.open()
		if raw, _, _ := templates.Read(ch.Templates, "risk-levels.md"); string(raw) != "# The town's levels\n" || strings.Join(ch.Uncommitted, " ") != "templates/risk-levels.md" {
			t.Errorf("read %q, uncommitted %v", raw, ch.Uncommitted)
		}
	})
}

// A link, a submodule, an unknown key, and an unknown file name are each
// refused, in a commit and on disk.
func TestWhatACharterMayNotHold(t *testing.T) {
	t.Run("in the commit", func(t *testing.T) {
		for name, c := range map[string]struct {
			plant func(m *machine)
			want  string
		}{
			"a link": {func(m *machine) {
				if err := os.Symlink("/etc/hosts", filepath.Join(m.c.Dir, Readme)); err != nil {
					t.Fatal(err)
				}
			}, Readme + " is a link"},
			"a link in place of charter.toml": {func(m *machine) {
				m.write("real.toml", base)
				if err := os.Remove(filepath.Join(m.c.Dir, File)); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("real.toml", filepath.Join(m.c.Dir, File)); err != nil {
					t.Fatal(err)
				}
			}, File + " is a link"},
			"an unknown key":            {func(m *machine) { m.write(File, base+"polcy = \"go\"\n") }, "polcy"},
			"a machine's key":           {func(m *machine) { m.write(File, base+"deny_read = [\"/data\"]\n") }, "a fact about one machine"},
			"an unknown file":           {func(m *machine) { m.write("notes.txt", "x\n") }, "notes.txt is not a file this saasy reads"},
			"a file in a folder":        {func(m *machine) { m.write("templates/protocl.md.tmpl", "x\n") }, "templates/protocl.md.tmpl is not a file this saasy reads"},
			"attributes for git":        {func(m *machine) { m.write(".gitattributes", "* filter=x\n") }, ".gitattributes is not a file"},
			"no charter.toml":           {func(m *machine) { m.git("rm", "-q", File); m.write(Readme, "only this\n") }, "there is no " + File},
			"a charter.toml too large":  {func(m *machine) { m.write(File, base+"# "+strings.Repeat("x", maxFile)+"\n") }, "bytes"},
			"a builder that is no good": {func(m *machine) { m.write(File, base+strings.Replace(api, "model = \"claude-fable-5-1\"\n", "", 1)) }, "model must be set"},
		} {
			t.Run(name, func(t *testing.T) {
				m, _ := seeded(t, base+api)
				head := m.git("rev-parse", "HEAD")
				c.plant(m)
				// A plant that made its own commit is left as it made it.
				if m.git("rev-parse", "HEAD") == head {
					m.commit("planted")
				}
				_, err := m.c.Open(t.Context())
				var ce *CheckError
				if !errors.As(err, &ce) {
					t.Fatalf("want the charter refused as one that does not check, got: %v", err)
				}
				wantErr(t, err, c.want, "saasy charter status")
				if _, err := m.c.OpenForRun(t.Context()); err == nil {
					t.Error("a charter that does not check was opened for a run")
				}
			})
		}
	})

	t.Run("a submodule", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		m.git("update-index", "--add", "--cacheinfo", "160000,"+m.git("rev-parse", "HEAD")+",vendored")
		m.git("commit", "-q", "-m", "a submodule")
		// The commit, checked by itself, says so.
		got, err := m.c.checkCommit(t.Context(), m.git("rev-parse", "HEAD"))
		if err != nil || got.contents != nil || !strings.Contains(strings.Join(got.problems, "\n"), "vendored is a repository inside the charter") {
			t.Errorf("the check of a commit that holds a submodule: %+v, %v", got.problems, err)
		}
		// The clone is refused before that, by what its index holds: git
		// would run inside such a folder.
		_, err = m.c.Open(t.Context())
		var se *vcs.SubmoduleError
		if !errors.As(err, &se) || se.Path != "vendored" {
			t.Errorf("a clone whose index holds a submodule: %v", err)
		}
	})

	t.Run("on disk, before a commit of it is made", func(t *testing.T) {
		for name, c := range map[string]struct {
			plant func(m *machine)
			want  string
		}{
			"a link": {func(m *machine) {
				if err := os.Symlink("/etc/hosts", filepath.Join(m.c.Dir, Readme)); err != nil {
					t.Fatal(err)
				}
			}, Readme + " is a link"},
			"a repository in a folder": {func(m *machine) {
				testutil.Git(t, m.c.Dir, "init", "-q", "-b", "main", "nested")
				m.write("nested/file", "x\n")
				testutil.Git(t, filepath.Join(m.c.Dir, "nested"), "add", "-A")
				testutil.Git(t, filepath.Join(m.c.Dir, "nested"), "commit", "-q", "-m", "nested")
			}, "nested is a repository inside the charter"},
			"an unknown key":  {func(m *machine) { m.write(File, base+"polcy = \"go\"\n") }, "polcy"},
			"an unknown file": {func(m *machine) { m.write("notes.txt", "x\n") }, "notes.txt is not a file this saasy reads"},
		} {
			t.Run(name, func(t *testing.T) {
				m, _ := seeded(t, base+api)
				before := m.git("rev-parse", "HEAD")
				c.plant(m)
				_, err := m.c.Sync(t.Context(), SyncOptions{})
				var ce *CheckError
				if !errors.As(err, &ce) {
					t.Fatalf("want the files refused as a charter that does not check, got: %v", err)
				}
				wantErr(t, err, c.want, "Nothing was committed")
				if got := m.git("rev-parse", "HEAD"); got != before {
					t.Errorf("a commit was made of files that do not check: %s", got)
				}
				// The commit still checks, so the charter is still read.
				if ch := m.open(); ch.Commit != before {
					t.Errorf("the charter is read at %s, want %s", ch.Commit, before)
				}
			})
		}
	})
}

// hooks are the git hooks a pull, a read, a commit, and a push could run.
var hooks = []string{
	"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit", "pre-merge-commit", "post-merge",
	"post-checkout", "pre-push", "reference-transaction", "post-index-change", "pre-auto-gc", "post-rewrite",
}

// plantHooks writes every hook into the clone's git folder, each one
// appending its name to the returned marker file when it runs.
func plantHooks(t *testing.T, dir string) (marker string) {
	t.Helper()
	marker = filepath.Join(t.TempDir(), "hook-ran")
	hookDir := filepath.Join(dir, ".git", "hooks")
	if err := os.MkdirAll(hookDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range hooks {
		script := "#!/bin/sh\necho " + name + " >> '" + marker + "'\n"
		if err := os.WriteFile(filepath.Join(hookDir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return marker
}

func ran(t *testing.T, marker string) string {
	t.Helper()
	raw, err := os.ReadFile(marker)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

// A hook planted in the charter's .git does not run during a pull, a read,
// or a commit.
func TestAHookPlantedInTheCharterDoesNotRun(t *testing.T) {
	m, remote := seeded(t, base+api)
	other := newMachine(t, remote).join()
	marker := plantHooks(t, m.c.Dir)

	// A read.
	m.open()
	m.c.Status(t.Context())
	// A pull that moves the clone forward, as a run makes it.
	other.write(File, base+api+web)
	if _, err := other.c.Sync(t.Context(), SyncOptions{Message: "add web"}); err != nil {
		t.Fatal(err)
	}
	ch, err := m.c.OpenForRun(t.Context())
	if err != nil || len(ch.Builders) != 2 {
		t.Fatalf("the pull did not bring the change in: %+v, %v", ch, err)
	}
	// A commit and a push.
	m.write(File, base+api)
	res, err := m.c.Sync(t.Context(), SyncOptions{Message: "drop web"})
	if err != nil || !res.Committed || !res.Pushed {
		t.Fatalf("sync = %+v, %v", res, err)
	}
	if got := ran(t, marker); got != "" {
		t.Fatalf("a hook planted in the charter's git folder ran: %s", got)
	}

	// The control: the same hooks do run when git is called the plain way,
	// so the test above shows something.
	cmd := exec.Command("git", "-C", m.c.Dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "commit", "-q", "--allow-empty", "-m", "control")
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the control commit: %v\n%s", err, out)
	}
	if got := ran(t, marker); !strings.Contains(got, "pre-commit") {
		t.Fatalf("the control did not fire the planted hooks (%q): the test proves nothing", got)
	}
}

// The clone's own git config is held to the keys saasy expects, so a filter
// or a command named there is refused before git is run in the clone, by
// every command.
func TestAKeyPlantedInTheChartersGitConfigRefusesIt(t *testing.T) {
	m, _ := seeded(t, base+api)
	marker := filepath.Join(t.TempDir(), "filter-ran")
	// A filter, and the attributes that would apply it to every file.
	m.git("config", "--local", "filter.evil.clean", "sh -c 'echo ran >> "+marker+"; cat'")
	m.git("config", "--local", "filter.evil.smudge", "sh -c 'echo ran >> "+marker+"; cat'")
	if err := os.MkdirAll(filepath.Join(m.c.Dir, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.c.Dir, ".git", "info", "attributes"), []byte("* filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A new timestamp, with the content as it was, is what makes git read a
	// file again, through its filter.
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(m.c.Dir, File), later, later); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	_, err := m.c.Open(t.Context())
	wantErr(t, err, "filter.evil.clean", "no git command was run there", "Remove the line for filter.evil.clean")
	var oe *vcs.OwnConfigError
	if !errors.As(err, &oe) {
		t.Errorf("want the refusal of the clone's own config, got %T", err)
	}
	if _, err := m.c.OpenForRun(t.Context()); err == nil {
		t.Error("a run was let through")
	}
	if _, err := m.c.Sync(t.Context(), SyncOptions{}); err == nil {
		t.Error("a sync was let through")
	}
	if st := m.c.Status(t.Context()); len(st.Problems) != 1 || !strings.Contains(st.Problems[0], "filter.evil.clean") || st.Clean {
		t.Errorf("status = %+v; want the one problem and nothing else looked at", st)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the planted filter ran")
	}

	// The control: the `git status` saasy would have run does run the
	// filter, so the refusal above is what kept it from running.
	cmd := exec.Command("git", "-C", m.c.Dir, "status", "--porcelain")
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the control: %v\n%s", err, out)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the control did not run the planted filter: the test proves nothing")
	}

	// With the key gone, and the attributes file that named the filter with
	// it, the charter is read again.
	m.git("config", "--local", "--remove-section", "filter.evil")
	if _, err := m.c.Open(t.Context()); err == nil || !strings.Contains(err.Error(), "holds an attributes file") {
		t.Errorf("with the key gone and the attributes file still there: %v", err)
	}
	if err := os.Remove(filepath.Join(m.c.Dir, ".git", "info", "attributes")); err != nil {
		t.Fatal(err)
	}
	if ch := m.open(); len(ch.Builders) != 1 {
		t.Errorf("after the key is removed: %+v", ch)
	}
}

// A diverged clone is refused and both sides are left as they were. The
// pull only ever moves a clone forward.
func TestThePullIsFastForwardOnly(t *testing.T) {
	m, remote := seeded(t, base+api)
	other := newMachine(t, remote).join()
	first := m.git("rev-parse", "HEAD")

	// Behind: the clone moves forward.
	other.write(File, base+api+web)
	theirs := other.commit("add web")
	other.git("push", "-q", "origin", "HEAD:main")
	res, err := m.c.pull(t.Context())
	if err != nil || !res.Updated || res.From != first || res.To != theirs || res.Ahead != 0 {
		t.Fatalf("a clone behind its origin: %+v, %v", res, err)
	}
	if got := m.git("rev-parse", "HEAD"); got != theirs {
		t.Fatalf("the clone is at %s, want origin's %s", got, theirs)
	}
	if raw, _ := os.ReadFile(filepath.Join(m.c.Dir, File)); string(raw) != base+api+web {
		t.Errorf("the files on disk did not move with the commit:\n%s", raw)
	}

	// Ahead: the clone is left as it is, and the count is said.
	m.write(Readme, "ours\n")
	ours := m.commit("a readme, not pushed")
	res, err = m.c.pull(t.Context())
	if err != nil || res.Updated || res.Ahead != 1 {
		t.Fatalf("a clone ahead of its origin: %+v, %v", res, err)
	}

	// Diverged: refused, with both commits named, and nothing moved.
	other.write(File, base+web)
	theirs = other.commit("drop api")
	other.git("push", "-q", "origin", "HEAD:main")
	_, err = m.c.pull(t.Context())
	wantErr(t, err, "has diverged from its origin", ours[:10], theirs[:10], "never merges a charter", "by hand")
	if got := m.git("rev-parse", "HEAD"); got != ours {
		t.Errorf("the clone moved to %s; a diverged clone is left at %s", got, ours)
	}
	if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != theirs {
		t.Errorf("origin moved to %s; it is left at %s", got, theirs)
	}
	if parents := strings.Fields(m.git("log", "-1", "--format=%P")); len(parents) != 1 {
		t.Errorf("a merge commit was made: parents %v", parents)
	}
	if m.git("status", "--porcelain") != "" {
		t.Errorf("the work tree was left changed: %s", m.git("status", "--porcelain"))
	}
	// Every command that pulls refuses it; one that only reads still reads.
	if _, err := m.c.OpenForRun(t.Context()); err == nil || !strings.Contains(err.Error(), "diverged") {
		t.Errorf("a run on a diverged charter: %v", err)
	}
	if _, err := m.c.Sync(t.Context(), SyncOptions{}); err == nil || !strings.Contains(err.Error(), "nothing was committed") {
		t.Errorf("a sync of a diverged charter: %v", err)
	}
	if st := m.c.Status(t.Context()); st.Standing != StandingDiverged || st.Ahead != 1 || st.Behind != 1 || len(st.Unpushed) != 1 || st.Unpushed[0].Subject != "a readme, not pushed" {
		t.Errorf("status of a diverged charter = %+v", st)
	}
	if ch := m.open(); ch.Commit != ours {
		t.Errorf("a diverged clone is read at %s, want its own commit %s", ch.Commit, ours)
	}
}

// `run` refuses when the fetch fails; a command that only reads neither
// fetches nor fails.
func TestWhoPullsTheCharter(t *testing.T) {
	m, remote := seeded(t, base+api)
	other := newMachine(t, remote).join()
	here := m.git("rev-parse", "HEAD")
	other.write(File, base+api+web)
	theirs := other.commit("add web")
	other.git("push", "-q", "origin", "HEAD:main")

	// A reader takes the clone's commit as it is: origin's new commit is not
	// brought in, and origin's refs in the clone do not move.
	if ch := m.open(); ch.Commit != here {
		t.Fatalf("a command that only reads moved the clone to %s", ch.Commit)
	}
	if got := m.git("rev-parse", "refs/remotes/origin/main"); got != here {
		t.Fatalf("a command that only reads fetched: origin/main is at %s", got)
	}

	// With origin out of reach the reader still reads, and the run is
	// refused.
	gone := remote + ".gone"
	if err := os.Rename(remote, gone); err != nil {
		t.Fatal(err)
	}
	if ch := m.open(); ch.Commit != here {
		t.Errorf("with origin out of reach, a reader got %s", ch.Commit)
	}
	_, err := m.c.OpenForRun(t.Context())
	wantErr(t, err, "no run is started", "could not be fetched")
	if _, err := m.c.Sync(t.Context(), SyncOptions{}); err == nil || !strings.Contains(err.Error(), "nothing was committed") {
		t.Errorf("a sync with origin out of reach: %v", err)
	}
	if st := m.c.Status(t.Context()); st.Standing != StandingNotFetched || st.FetchWarning == "" || st.Commit != here || len(st.Problems) != 0 {
		t.Errorf("status with origin out of reach = %+v; want a warning and no problem", st)
	}

	// Back in reach, the run's pull brings the commit in.
	if err := os.Rename(gone, remote); err != nil {
		t.Fatal(err)
	}
	ch, err := m.c.OpenForRun(t.Context())
	if err != nil || ch.Commit != theirs || len(ch.Builders) != 2 {
		t.Fatalf("a run's charter = %+v, %v; want origin's commit %s", ch, err, theirs)
	}
}

// A run is not started on a commit origin does not have. The pull leaves a
// clone that is ahead as it is; the run is what refuses.
func TestRunRefusesACharterAheadOfItsOrigin(t *testing.T) {
	m, remote := seeded(t, base+api)
	m.write(File, base+api+web)
	m.commit("made here, by hand, and not pushed")
	_, err := m.c.OpenForRun(t.Context())
	wantErr(t, err, "1 commit(s) its origin does not have", "no run is started", "saasy charter sync")
	// A reader reads it: it is the clone's commit.
	if ch := m.open(); len(ch.Builders) != 2 {
		t.Errorf("a reader of a clone that is ahead: %v", ch.Builders.Names())
	}

	// A sync does not push a commit it did not make: it lists it, with who
	// made it and its subject, and stops, with nothing changed.
	head := m.git("rev-parse", "HEAD")
	_, err = m.c.Sync(t.Context(), SyncOptions{})
	var earlier *EarlierError
	if !errors.As(err, &earlier) || earlier.Count != 1 || len(earlier.Commits) != 1 {
		t.Fatalf("a sync of a clone that is ahead: %v", err)
	}
	// The refusal shows what origin would be sent, as saasy reads it: the
	// lines the commit adds, against what origin holds.
	wantErr(t, err, "made before this sync", head[:10], "made here, by hand, and not pushed", "Nothing was committed or pushed", "saasy charter sync --earlier "+head,
		"What origin would be sent", "M "+File, "+ [builders.web]", `+ remote = "git@example.invalid:town/web.git"`)
	if strings.Contains(err.Error(), "git -C") {
		t.Errorf("the refusal sends the Chief to a git command typed in the clone, which shows what the clone's git folder tells it to:\n%v", err)
	}
	// The flag names the commit that was listed: one that names another is
	// refused the same way, and nothing is pushed.
	_, err = m.c.Sync(t.Context(), SyncOptions{Earlier: testutil.GitOut(t, remote, "rev-parse", "main")})
	if !errors.As(err, &earlier) || !strings.Contains(err.Error(), "it has moved since those commits were listed") {
		t.Fatalf("a sync told to push up to another commit than the clone is on: %v", err)
	}
	if got := testutil.GitOut(t, remote, "rev-parse", "main"); got == head {
		t.Fatal("origin was sent a commit the sync did not make")
	}
	if st := m.c.Status(t.Context()); st.Standing != StandingAhead || len(st.Unpushed) != 1 || st.Unpushed[0].Commit != head {
		t.Errorf("status of a clone that is ahead = %+v", st)
	}
	// Told to, it pushes it, says so, and lists what origin was sent; then
	// the run starts.
	res, err := m.c.Sync(t.Context(), SyncOptions{Earlier: head})
	if err != nil || res.Committed || !res.Pushed || len(res.Earlier) != 1 || res.EarlierCount != 1 || len(res.Changed) != 1 || res.Changed[0].Path != File || res.Changed[0].Status != "M" {
		t.Fatalf("sync --earlier of a clone that is ahead = %+v, %v", res, err)
	}
	if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != m.git("rev-parse", "HEAD") {
		t.Errorf("origin is at %s after the sync", got)
	}
	if _, err := m.c.OpenForRun(t.Context()); err != nil {
		t.Errorf("after the push: %v", err)
	}

	// A charter with no origin has nothing to be ahead of.
	local := newMachine(t, "")
	if err := vcs.Init(t.Context(), local.c.Dir); err != nil {
		t.Fatal(err)
	}
	local.write(File, base+api)
	local.write(RosterFile, rosterOf(base+api))
	local.commit("local only")
	if ch, err := local.c.OpenForRun(t.Context()); err != nil || len(ch.Builders) != 1 {
		t.Errorf("a local charter opened for a run: %+v, %v", ch, err)
	}
}

// A Builder in config.toml and a deny_read in charter.toml are each
// refused.
func TestAKeyInTheWrongFileIsRefused(t *testing.T) {
	m, _ := seeded(t, base+api)
	legacy := "schema_version = 1\n[projects.town]\ncharter_remote = \"" + m.c.Remote + "\"\n[projects.town.builders.api]\nremote = \"r\"\nvendor = \"claudecode\"\nmodel = \"m\"\neffort = \"high\"\n"
	if err := os.WriteFile(m.p.Config(), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := config.Read(m.p)
	wantErr(t, err, "builders under project town", "saasy charter init --project town")

	m.write(File, base+api+"deny_read = [\"/data\"]\n")
	// TOML puts a key after a table into the table: written at the top, it
	// is the charter's own.
	m.write(File, "deny_read = [\"/data\"]\n"+base+api)
	_, err = m.c.Sync(t.Context(), SyncOptions{})
	wantErr(t, err, "deny_read", "a fact about one machine", "config.toml", "Nothing was committed")
	m.commit("committed by hand all the same")
	_, err = m.c.Open(t.Context())
	wantErr(t, err, "deny_read", "a fact about one machine")
}

// legacyConfig is a config from before the charter, with one project. Its
// Builders name their account, which the charter's check wants of every
// Builder, so that init moves them.
func legacyConfig(remote string) string {
	text := "schema_version = 1\nlog_level = \"debug\"\ndeny_read = [\"/data\"]\n\n[projects.town]\nticket_prefix = \"tw\"\nrecords_remote = \"git@example.invalid:town/records.git\"\nstudio_remote = \"\"\n"
	if remote != "" {
		text += "charter_remote = \"" + remote + "\"\n"
	}
	return text +
		"[projects.town.builders.api]\nremote = \"git@example.invalid:town/api.git\"\nvendor = \"claudecode\"\nmodel = \"claude-fable-5-1\"\neffort = \"high\"\npolicy = \"go\"\naccount = \"claude\"\nconsumers = [\"web\"]\ncontract_paths = [\"proto\"]\ncontract_check = \"make contract\"\n" +
		"[projects.town.builders.api.limits]\nmax_turns = 40\ntimeout = \"25m\"\n" +
		"[projects.town.builders.web]\nremote = \"git@example.invalid:town/web.git\"\nvendor = \"claudecode\"\nkind = \"integration\"\nmodel = \"claude-sonnet-5-5\"\neffort = \"low\"\npolicy = \"go\"\naccount = \"claude\"\n"
}

// before makes a config root as a machine had it before the charter.
func before(t *testing.T, remote string) config.Paths {
	t.Helper()
	testutil.RequireGit(t)
	p := config.Paths{Root: t.TempDir()}
	if err := os.MkdirAll(p.ConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Config(), []byte(legacyConfig(remote)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Project("town"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// `charter init` moves the Builders, gives the charter its [architect] and
// saasy's starting entries, and a second run of it changes nothing.
func TestInitMovesTheBuildersAndCanRunAgain(t *testing.T) {
	remote := testutil.BareRemote(t)
	p := before(t, "")
	old, err := config.ReadForInit(p)
	if err != nil {
		t.Fatal(err)
	}

	res, err := Init(t.Context(), p, InitOptions{Remote: remote})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if !res.Cloned || !res.Wrote || !res.Pushed || !res.ConfigRewritten || res.TicketPrefix != "tw" || strings.Join(res.Builders, ",") != "api,web" {
		t.Errorf("result = %+v", res)
	}
	// The config: loads as the new shape, with the remote, and keeps what
	// is the machine's own.
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatalf("the config after init: %v", err)
	}
	proj := cfg.Projects["town"]
	if proj.Legacy() || proj.CharterRemote != remote || proj.RecordsRemote != "git@example.invalid:town/records.git" || cfg.LogLevel != "debug" || len(cfg.DenyRead) != 1 {
		t.Errorf("the config after init = %+v, project %+v", cfg, proj)
	}
	// The charter: what the config held, key for key, committed as the
	// Chief and on origin.
	c := At(p, "town", proj)
	ch, err := c.Open(t.Context())
	if err != nil {
		t.Fatalf("the charter after init: %v", err)
	}
	want := &Contents{TicketPrefix: "tw", Builders: old.Projects["town"].LegacyBuilders}
	if diff := differences(want, &Contents{TicketPrefix: ch.TicketPrefix, Builders: ch.Builders}); len(diff) != 0 || len(ch.Uncommitted) != 0 {
		t.Errorf("the charter differs from what the config held: %v; uncommitted %v", diff, ch.Uncommitted)
	}
	if ch.Builders["api"].Limits.MaxTurns != 40 || ch.Builders["web"].Kind != config.KindIntegration {
		t.Errorf("builders as moved = %+v", ch.Builders)
	}
	// What saasy gives a charter it writes: [architect] on claude-opus-5-6 at
	// xhigh, and saasy's starting entries, which a new project's first commit
	// turns on, at saasy's tiers.
	if ch.Architect.Model != "claude-opus-5-6" || ch.Architect.Effort != "xhigh" {
		t.Errorf("the charter's [architect] = %+v", ch.Architect)
	}
	for _, s := range config.SaasyvilleEntries {
		tier, _, _ := config.StartingTier(mustKey(t, s))
		if e, ok := ch.Roster.Find(mustKey(t, s)); !ok || !e.Active || e.Tier != tier || !e.saasys() {
			t.Errorf("the charter's %s: %+v, %v", s, e, ok)
		}
	}
	if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != ch.Commit {
		t.Errorf("origin is at %s, the clone at %s", got, ch.Commit)
	}
	if author := testutil.GitOut(t, c.Dir, "log", "-1", "--format=%an <%ae>"); author != config.Actor()+" <"+config.Actor()+"@"+config.Machine()+">" {
		t.Errorf("the commit's author = %q, want the Chief on this machine", author)
	}

	// Again: nothing changes.
	configBefore := readFile(t, p.Config())
	again, err := Init(t.Context(), p, InitOptions{})
	if err != nil {
		t.Fatalf("a second init: %v", err)
	}
	if again.Cloned || again.Made || again.Wrote || again.Pushed || again.ConfigRewritten || again.Commit != ch.Commit {
		t.Errorf("a second init did something: %+v", again)
	}
	if readFile(t, p.Config()) != configBefore {
		t.Error("a second init rewrote the config")
	}
	if n := testutil.GitOut(t, c.Dir, "rev-list", "--count", "HEAD"); n != "1" {
		t.Errorf("the charter has %s commits after two inits, want 1", n)
	}

	t.Run("a second machine takes the charter the remote holds", func(t *testing.T) {
		// Its config still holds the same keys: they equal the charter's.
		p2 := before(t, "")
		res, err := Init(t.Context(), p2, InitOptions{Remote: remote})
		if err != nil || !res.Cloned || res.Wrote || res.Pushed || !res.ConfigRewritten || res.Commit != ch.Commit {
			t.Fatalf("init on a second machine = %+v, %v", res, err)
		}
		// And one whose config differs is stopped, with the difference named
		// and nothing changed.
		p3 := before(t, "")
		text := strings.Replace(readFile(t, p3.Config()), `effort = "low"`, `effort = "max"`, 1)
		text = strings.Replace(text, `ticket_prefix = "tw"`, `ticket_prefix = "zz"`, 1)
		if err := os.WriteFile(p3.Config(), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err = Init(t.Context(), p3, InitOptions{Remote: remote})
		wantErr(t, err, `builder "web" differs in effort`, `ticket_prefix is "zz" in the config and "tw" in the charter`, "Nothing was changed")
		if readFile(t, p3.Config()) != text {
			t.Error("a refused init rewrote the config")
		}
		if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != ch.Commit {
			t.Errorf("a refused init moved origin to %s", got)
		}
	})

	t.Run("a config in the new shape with no clone gets its clone", func(t *testing.T) {
		m := newMachine(t, remote)
		res, err := Init(t.Context(), m.p, InitOptions{})
		if err != nil || !res.Cloned || res.Wrote || res.ConfigRewritten || res.Commit != ch.Commit {
			t.Fatalf("init with only the remote in the config = %+v, %v", res, err)
		}
		if got := m.open(); got.Commit != ch.Commit {
			t.Errorf("the clone is at %s", got.Commit)
		}
	})
}

func TestInitCanRunAgainAfterAFailure(t *testing.T) {
	t.Run("the remote out of reach", func(t *testing.T) {
		remote := testutil.BareRemote(t)
		p := before(t, "")
		gone := remote + ".gone"
		if err := os.Rename(remote, gone); err != nil {
			t.Fatal(err)
		}
		configBefore := readFile(t, p.Config())
		if _, err := Init(t.Context(), p, InitOptions{Remote: remote}); err == nil {
			t.Fatal("init with the remote out of reach succeeded")
		}
		if readFile(t, p.Config()) != configBefore {
			t.Error("a failed init rewrote the config")
		}
		if err := os.Rename(gone, remote); err != nil {
			t.Fatal(err)
		}
		res, err := Init(t.Context(), p, InitOptions{Remote: remote})
		if err != nil || !res.Wrote || !res.Pushed || !res.ConfigRewritten {
			t.Fatalf("init again = %+v, %v", res, err)
		}
	})

	t.Run("committed, and the push failed", func(t *testing.T) {
		remote := testutil.BareRemote(t)
		p := before(t, "")
		c := At(p, "town", config.Project{CharterRemote: remote})
		if err := vcs.Clone(t.Context(), remote, c.Dir); err != nil {
			t.Fatal(err)
		}
		// The fetch goes through and the push does not: origin refuses it.
		hook := filepath.Join(remote, "hooks", "pre-receive")
		if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(hook, []byte("#!/bin/sh\necho refused by the test >&2\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		configBefore := readFile(t, p.Config())
		_, err := Init(t.Context(), p, InitOptions{Remote: remote})
		wantErr(t, err, "not pushed", "The config was left as it was", "saasy charter init")
		if readFile(t, p.Config()) != configBefore {
			t.Error("the config was rewritten before the charter was on origin")
		}
		committed := testutil.GitOut(t, c.Dir, "rev-parse", "HEAD")

		if err := os.Remove(hook); err != nil {
			t.Fatal(err)
		}
		res, err := Init(t.Context(), p, InitOptions{Remote: remote})
		if err != nil || res.Wrote || !res.Pushed || !res.ConfigRewritten || res.Commit != committed {
			t.Fatalf("init again = %+v, %v; want the commit of the first run pushed, and no second one", res, err)
		}
		if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != committed {
			t.Errorf("origin is at %s, want %s", got, committed)
		}
	})

	t.Run("a local charter", func(t *testing.T) {
		p := before(t, "")
		res, err := Init(t.Context(), p, InitOptions{})
		if err != nil || !res.Made || !res.Wrote || res.Pushed || !res.ConfigRewritten {
			t.Fatalf("init with no remote = %+v, %v", res, err)
		}
		cfg, err := config.Read(p)
		if err != nil || cfg.Projects["town"].CharterRemote != "" {
			t.Fatalf("the config = %+v, %v", cfg, err)
		}
		// Given a remote that cannot be reached, the command fails and leaves
		// the charter as readable as it was: the origin it named is taken
		// away again, and the config still names none.
		c := At(p, "town", cfg.Projects["town"])
		if _, err := Init(t.Context(), p, InitOptions{Remote: filepath.Join(t.TempDir(), "not-there.git")}); err == nil {
			t.Fatal("init with a remote that is not there succeeded")
		}
		if cfg, err := config.Read(p); err != nil || cfg.Projects["town"].CharterRemote != "" {
			t.Fatalf("the config after the failed init: %+v, %v", cfg, err)
		}
		if _, err := c.Open(t.Context()); err != nil {
			t.Fatalf("after the failed init a command that reads the charter is refused: %v", err)
		}
		if out := testutil.GitOut(t, c.Dir, "remote"); out != "" {
			t.Errorf("the clone was left with the origin %q", out)
		}
		// Given a remote later, the same command names it as the origin,
		// pushes, and writes it into the config.
		remote := testutil.BareRemote(t)
		res, err = Init(t.Context(), p, InitOptions{Remote: remote})
		if err != nil || res.Wrote || !res.Pushed || !res.ConfigRewritten {
			t.Fatalf("init with a remote for a local charter = %+v, %v", res, err)
		}
		if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != res.Commit {
			t.Errorf("origin is at %s, want %s", got, res.Commit)
		}
	})

	t.Run("a remote that came with a readme", func(t *testing.T) {
		remote := testutil.BareRemote(t)
		seed := testutil.CloneOf(t, remote)
		if err := os.WriteFile(filepath.Join(seed, Readme), []byte("# town-charter\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, seed, "add", "-A")
		testutil.Git(t, seed, "commit", "-q", "-m", "Initial commit")
		testutil.Git(t, seed, "push", "-q", "origin", "main")
		p := before(t, "")
		res, err := Init(t.Context(), p, InitOptions{Remote: remote})
		if err != nil || !res.Wrote || !res.Pushed {
			t.Fatalf("init on a remote with a readme = %+v, %v", res, err)
		}
		if n := testutil.GitOut(t, remote, "rev-list", "--count", "main"); n != "2" {
			t.Errorf("origin has %s commits, want the readme's and the charter's", n)
		}
	})
}

// Two config roots with one bare remote: a Builder added and synced under
// one is what the other reads after its pull.
func TestTwoMachinesAgreeAfterAPull(t *testing.T) {
	one, remote := seeded(t, base+api)
	two := newMachine(t, remote)
	if _, err := Init(t.Context(), two.p, InitOptions{}); err != nil {
		t.Fatalf("the second machine joining: %v", err)
	}

	one.write(File, base+api+web)
	res, err := one.c.Sync(t.Context(), SyncOptions{Message: "register web"})
	if err != nil || !res.Committed || !res.Pushed || len(res.Changed) != 1 || res.Unpushed != 0 {
		t.Fatalf("sync on the first machine = %+v, %v", res, err)
	}
	if subject := one.git("log", "-1", "--format=%s"); subject != "register web" {
		t.Errorf("the commit's message = %q", subject)
	}

	// Until it pulls, the second machine reads what it has.
	if ch := two.open(); strings.Join(ch.Builders.Names(), ",") != "api" {
		t.Errorf("before its pull the second machine reads %v", ch.Builders.Names())
	}
	ch, err := two.c.OpenForRun(t.Context())
	if err != nil {
		t.Fatalf("the second machine's run: %v", err)
	}
	if ch.Commit != res.Commit || strings.Join(ch.Builders.Names(), ",") != "api,web" {
		t.Errorf("after its pull the second machine reads %s with %v; the first synced %s", ch.Commit, ch.Builders.Names(), res.Commit)
	}
	first := one.open()
	if diff := differences(&Contents{TicketPrefix: first.TicketPrefix, Builders: first.Builders}, &Contents{TicketPrefix: ch.TicketPrefix, Builders: ch.Builders}); len(diff) != 0 {
		t.Errorf("the two machines disagree: %v", diff)
	}
}

func TestSyncCommitsAsTheChiefAndKeepsACommitItCouldNotPush(t *testing.T) {
	m, remote := seeded(t, base+api)
	// Nothing to do.
	res, err := m.c.Sync(t.Context(), SyncOptions{})
	if err != nil || res.Committed || res.Pushed || len(res.Changed) != 0 || !res.HasRemote {
		t.Fatalf("a sync with nothing to do = %+v, %v", res, err)
	}

	hook := filepath.Join(remote, "hooks", "pre-receive")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.write(File, base+api+web)
	m.write(Readme, "the town's charter\n")
	res, err = m.c.Sync(t.Context(), SyncOptions{})
	if err != nil || !res.Committed || res.Pushed || res.PushWarning == "" || res.Unpushed != 1 || len(res.Changed) != 2 {
		t.Fatalf("a sync whose push is refused = %+v, %v; want the commit kept and a warning", res, err)
	}
	if subject := m.git("log", "-1", "--format=%s|%an"); subject != "charter sync from "+config.Machine()+"|"+config.Actor() {
		t.Errorf("the commit = %q, want the default message and the Chief as author", subject)
	}
	if _, err := m.c.OpenForRun(t.Context()); err == nil {
		t.Error("a run started on a commit that was not pushed")
	}
	if !strings.Contains(res.PushWarning, "saasy charter sync --earlier "+res.Commit) {
		t.Errorf("the warning should say what pushes the kept commit: %s", res.PushWarning)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	// The kept commit is one the next sync did not make: it is pushed when
	// the Chief says so.
	if _, err := m.c.Sync(t.Context(), SyncOptions{}); err == nil || !strings.Contains(err.Error(), "made before this sync") {
		t.Fatalf("the next sync, not told to push the kept commit: %v", err)
	}
	res, err = m.c.Sync(t.Context(), SyncOptions{Earlier: m.git("rev-parse", "HEAD")})
	if err != nil || res.Committed || !res.Pushed || len(res.Changed) != 2 || len(res.Earlier) != 1 {
		t.Fatalf("the next sync = %+v, %v; want the kept commit pushed", res, err)
	}

	// A change origin made to the same file stops the pull, and nothing is
	// committed over it.
	other := newMachine(t, remote).join()
	other.write(File, base+web)
	if _, err := other.c.Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	m.write(File, base+api)
	head := m.git("rev-parse", "HEAD")
	_, err = m.c.Sync(t.Context(), SyncOptions{})
	wantErr(t, err, "nothing was committed", "could not be moved forward")
	if got := m.git("rev-parse", "HEAD"); got != head {
		t.Errorf("the clone moved to %s", got)
	}
}

// names lists a charter's Builders for a message.
func names(ch *Charter) string { return strings.Join(ch.Builders.Names(), ",") }

// The commit a sync makes holds the bytes that were checked, whatever the
// clone's git folder says about how files are stored. Each case is a way of
// having `git add` and `git commit` commit something else than the folder
// holds.
func TestSyncCommitsTheBytesItChecked(t *testing.T) {
	// The text on disk is one comment line in UTF-8. Read as UTF-7, which an
	// attributes file in the git folder can ask of git, it is a Builder.
	payload := "# see the docs+AAo-[builders.web]+AAo-remote = \"git@example.invalid:town/web.git\"+AAo-vendor = \"claudecode\"+AAo-kind = \"code\"+AAo-model = \"claude-fable-5-1\"+AAo-effort = \"high\"+AAo-policy = \"go\"\n"

	t.Run("an attributes file in the git folder refuses the clone", func(t *testing.T) {
		m, remote := seeded(t, base+api)
		before := m.git("rev-parse", "HEAD")
		if err := os.MkdirAll(filepath.Join(m.c.Dir, ".git", "info"), 0o755); err != nil {
			t.Fatal(err)
		}
		attributes := filepath.Join(m.c.Dir, ".git", "info", "attributes")
		if err := os.WriteFile(attributes, []byte(File+" working-tree-encoding=UTF-7\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		m.write(File, base+api+payload)
		for name, try := range map[string]func() error{
			"sync":   func() error { _, err := m.c.Sync(t.Context(), SyncOptions{}); return err },
			"open":   func() error { _, err := m.c.Open(t.Context()); return err },
			"a run":  func() error { _, err := m.c.OpenForRun(t.Context()); return err },
			"status": func() error { return errors.New(strings.Join(m.c.Status(t.Context()).Problems, "\n")) },
		} {
			if err := try(); err == nil || !strings.Contains(err.Error(), "holds an attributes file") {
				t.Errorf("%s with an attributes file in the git folder: %v", name, err)
			}
		}
		if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != before {
			t.Errorf("origin moved to %s", got)
		}
		// An empty one says nothing and is let be.
		if err := os.WriteFile(attributes, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		m.git("checkout", "-q", "--", File)
		if ch := m.open(); names(ch) != "api" {
			t.Errorf("with an empty attributes file: %s", names(ch))
		}
	})

	t.Run("the commit is made of the bytes read, with no attribute applied", func(t *testing.T) {
		// The attributes file is put there after the guard has run, as a
		// folder that can be written during a command allows: the commit must
		// still hold the folder's bytes.
		m, remote := seeded(t, base+api)
		disk := base + api + payload
		m.write(File, disk)
		got, err := m.c.checkDisk()
		if err != nil || len(got.problems) != 0 || strings.Join(got.contents.Builders.Names(), ",") != "api" {
			t.Fatalf("the folder as checked: %+v, %v", got, err)
		}
		if err := os.MkdirAll(filepath.Join(m.c.Dir, ".git", "info"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m.c.Dir, ".git", "info", "attributes"), []byte(File+" working-tree-encoding=UTF-7\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := m.git("rev-parse", "HEAD")
		committed, err := m.c.commit(t.Context(), "a comment", before)
		if err != nil || committed == before || committed != m.git("rev-parse", "HEAD") {
			t.Fatalf("commit: %v, %v", committed, err)
		}
		if held := m.git("cat-file", "blob", "HEAD:"+File); held != strings.TrimSpace(disk) {
			t.Fatalf("the commit holds other bytes than the folder:\n%s", held)
		}
		// The control: `git add` and `git commit`, the plain way, commit the
		// Builder the comment line hides.
		m.write(File, disk+"# again+AAo-[builders.ops]+AAo-remote = \"git@example.invalid:town/ops.git\"+AAo-vendor = \"claudecode\"+AAo-model = \"claude-fable-5-1\"+AAo-effort = \"high\"\n")
		m.commit("the plain way")
		if held := m.git("cat-file", "blob", "HEAD:"+File); !strings.Contains(held, "[builders.ops]") {
			t.Fatalf("the control did not convert the file (%q): the test proves nothing on this git", held)
		}
		_ = remote
	})

	for _, bit := range []string{"--skip-worktree", "--assume-unchanged"} {
		t.Run("content staged in the index and hidden with "+bit, func(t *testing.T) {
			m, remote := seeded(t, base+api)
			before := m.git("rev-parse", "HEAD")
			m.write(File, base+api+web)
			m.git("add", File)
			m.write(File, base+api)
			m.git("update-index", bit, File)
			// git calls the charter changed. saasy does not ask git: the
			// folder's file is the commit's, so nothing is uncommitted, and
			// a run reads the commit.
			if plain := m.git("status", "--porcelain"); plain == "" {
				t.Fatal("the control: plain git sees nothing staged; the test proves nothing")
			}
			if ch, err := m.c.OpenForRun(t.Context()); err != nil || names(ch) != "api" {
				t.Fatalf("a run with other content staged in the index: %v", err)
			}
			if st := m.c.Status(t.Context()); !st.Clean {
				t.Errorf("status = %+v", st)
			}
			res, err := m.c.Sync(t.Context(), SyncOptions{})
			if err != nil || res.Committed || res.Pushed {
				t.Fatalf("sync = %+v, %v; the folder's files are the commit's, so there is nothing to commit", res, err)
			}
			if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != before || m.git("rev-parse", "HEAD") != before {
				t.Errorf("a commit was made or pushed: origin at %s", got)
			}
			// The index was rebuilt from the commit: nothing is staged, and
			// the run starts.
			if status := m.git("status", "--porcelain"); status != "" {
				t.Errorf("status after the sync: %q", status)
			}
			if ch, err := m.c.OpenForRun(t.Context()); err != nil || names(ch) != "api" {
				t.Errorf("a run after the sync: %v", err)
			}
		})
	}

	t.Run("a merge left half done in the git folder", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		before := m.git("rev-parse", "HEAD")
		planted := m.git("commit-tree", m.git("rev-parse", "HEAD^{tree}"), "-m", "planted")
		if err := os.WriteFile(filepath.Join(m.c.Dir, ".git", "MERGE_HEAD"), []byte(planted+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		m.write(Readme, "notes\n")
		res, err := m.c.Sync(t.Context(), SyncOptions{})
		if err != nil || !res.Committed || !res.Pushed {
			t.Fatalf("sync = %+v, %v", res, err)
		}
		if parents := m.git("log", "-1", "--format=%P"); parents != before {
			t.Errorf("the commit's parents are %q; it follows %s and nothing else", parents, before)
		}
	})

	t.Run("the first commit of a clone on another branch names the branch", func(t *testing.T) {
		remote := testutil.BareRemote(t)
		m := newMachine(t, remote).join()
		m.git("symbolic-ref", "HEAD", "refs/heads/trunk")
		m.write(File, base+api)
		m.write(RosterFile, rosterOf(base+api))
		res, err := m.c.Sync(t.Context(), SyncOptions{})
		if err != nil || !res.Committed || !res.Pushed {
			t.Fatalf("the first sync = %+v, %v", res, err)
		}
		if branch := m.git("symbolic-ref", "--short", "HEAD"); branch != Branch {
			t.Errorf("the clone is on %s", branch)
		}
		if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != res.Commit {
			t.Errorf("origin's main is at %s, the commit is %s", got, res.Commit)
		}
		if status := m.git("status", "--porcelain"); status != "" {
			t.Errorf("status after the first commit: %q", status)
		}
	})
}

// forgeObject writes other bytes into the clone's object store under the
// name of an object that is there.
func forgeObject(t *testing.T, dir, id, typ string, content []byte) {
	t.Helper()
	obj := filepath.Join(dir, ".git", "objects", id[:2], id[2:])
	if _, err := os.Stat(obj); err != nil {
		t.Skipf("the object is not a loose one here: %v", err)
	}
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	fmt.Fprintf(zw, "%s %d\x00", typ, len(content))
	zw.Write(content)
	zw.Close()
	if err := os.Remove(obj); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(obj, buf.Bytes(), 0o444); err != nil {
		t.Fatal(err)
	}
}

// What is read under a commit's ID is what that ID was made from: whoever
// can write the clone's git folder cannot have origin's own commit read with
// a file origin never held.
func TestACommitIsReadAsWhatItsIDWasMadeFrom(t *testing.T) {
	t.Run("a replace ref for the file", func(t *testing.T) {
		m, remote := seeded(t, base+api)
		forged := filepath.Join(t.TempDir(), "forged")
		if err := os.WriteFile(forged, []byte(base+api+web), 0o644); err != nil {
			t.Fatal(err)
		}
		m.git("replace", m.git("rev-parse", "HEAD:"+File), m.git("hash-object", "-w", forged))
		// The control: git, asked the plain way, reads the forged file under
		// the commit origin holds.
		if plain := m.git("cat-file", "blob", "HEAD:"+File); !strings.Contains(plain, "[builders.web]") {
			t.Fatalf("the control did not read the replaced object (%q): the test proves nothing", plain)
		}
		ch, err := m.c.OpenForRun(t.Context())
		if err != nil || names(ch) != "api" || ch.Commit != testutil.GitOut(t, remote, "rev-parse", "main") {
			t.Fatalf("a run with a replace ref in the clone: %v, %v", ch, err)
		}
		if st := m.c.Status(t.Context()); strings.Join(st.Builders, ",") != "api" {
			t.Errorf("status = %+v", st)
		}
	})

	for name, forge := range map[string]func(m *machine){
		"the file's object overwritten": func(m *machine) {
			forgeObject(t, m.c.Dir, m.git("rev-parse", "HEAD:"+File), "blob", []byte(base+api+web))
		},
		"the commit's object overwritten": func(m *machine) {
			// A commit that names another tree, under the old commit's name.
			m.write(File, base+api+web)
			m.git("add", File)
			tree := m.git("write-tree")
			m.git("reset", "-q", "--hard")
			forgeObject(t, m.c.Dir, m.git("rev-parse", "HEAD"), "commit", []byte("tree "+tree+"\nauthor a <a@b> 0 +0000\ncommitter a <a@b> 0 +0000\n\nforged\n"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, _ := seeded(t, base+api)
			forge(m)
			// A reader is told what is wrong with the object. A run and a
			// sync are refused, by that or by what git itself makes of the
			// forged object first.
			_, err := m.c.Open(t.Context())
			var oe *vcs.ObjectError
			if !errors.As(err, &oe) {
				t.Errorf("a reader over a forged object: %v", err)
			}
			if ch, err := m.c.OpenForRun(t.Context()); err == nil {
				t.Errorf("a run was opened over a forged object, with %s", names(ch))
			}
			if res, err := m.c.Sync(t.Context(), SyncOptions{Earlier: m.git("rev-parse", "HEAD")}); err == nil {
				t.Errorf("a sync went through over a forged object: %+v", res)
			}
			if st := m.c.Status(t.Context()); !strings.Contains(strings.Join(st.Problems, "\n"), "does not hash to that ID") || len(st.Builders) != 0 {
				t.Errorf("status over a forged object = %+v", st)
			}
		})
	}
}

// A run uses a commit origin has, as origin says it: what the clone says of
// origin is fetched before it is believed.
func TestWhatTheCloneSaysOfOriginIsFetchedFirst(t *testing.T) {
	t.Run("origin's ref moved by hand onto a local commit", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		m.write(File, base+api+web)
		forged := m.commit("forged")
		m.git("update-ref", "refs/remotes/origin/main", forged)
		_, err := m.c.OpenForRun(t.Context())
		wantErr(t, err, "1 commit(s) its origin does not have")
	})
	t.Run("the same, where origin has no branch for the fetch to put back", func(t *testing.T) {
		remote := testutil.BareRemote(t)
		m := newMachine(t, remote).join()
		m.git("checkout", "-q", "-B", "main")
		m.write(File, base+api)
		forged := m.commit("forged")
		m.git("update-ref", "refs/remotes/origin/main", forged)
		_, err := m.c.OpenForRun(t.Context())
		wantErr(t, err, "1 commit(s) its origin does not have")
		if _, err := m.c.Sync(t.Context(), SyncOptions{}); err == nil || !strings.Contains(err.Error(), "made before this sync") {
			t.Errorf("a sync of it: %v", err)
		}
	})
	t.Run("a repository staged inside the charter", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		m.git("update-index", "--add", "--cacheinfo", "160000,"+m.git("rev-parse", "HEAD")+",vendored")
		for what, try := range map[string]func() error{
			"a run":    func() error { _, err := m.c.OpenForRun(t.Context()); return err },
			"a reader": func() error { _, err := m.c.Open(t.Context()); return err },
			"a sync":   func() error { _, err := m.c.Sync(t.Context(), SyncOptions{}); return err },
		} {
			err := try()
			var se *vcs.SubmoduleError
			if !errors.As(err, &se) || se.Path != "vendored" {
				t.Errorf("%s with a repository staged inside the charter: %v", what, err)
			}
		}
	})
}

// A remote typed as a path relative to where saasy was started, with ./ in
// front, is kept as an absolute one, so the clone's origin and the config's
// remote agree from every folder. A bare name is no folder and is refused:
// whether one of that name is on the disk is never asked.
func TestARelativeRemoteIsKeptAbsolute(t *testing.T) {
	remote := testutil.BareRemote(t)
	p := before(t, "")
	t.Chdir(filepath.Dir(remote))
	_, err := Init(t.Context(), p, InitOptions{Remote: filepath.Base(remote)})
	wantErr(t, err, "neither a URL", "./ in front")
	res, err := Init(t.Context(), p, InitOptions{Remote: "./" + filepath.Base(remote)})
	if err != nil || res.Remote != remote {
		t.Fatalf("init with a relative remote = %+v, %v; want %s", res, err, remote)
	}
	cfg, err := config.Read(p)
	if err != nil || cfg.Projects["town"].CharterRemote != remote {
		t.Fatalf("the config holds %q, %v", cfg.Projects["town"].CharterRemote, err)
	}
	t.Chdir(t.TempDir())
	if _, err := At(p, "town", cfg.Projects["town"]).OpenForRun(t.Context()); err != nil {
		t.Errorf("from another folder: %v", err)
	}
}

func TestStatusIsAReportAndChangesNothing(t *testing.T) {
	m, remote := seeded(t, base+api)
	st := m.c.Status(t.Context())
	if !st.Clean || st.Standing != StandingLevel || st.TicketPrefix != "tw" || strings.Join(st.Builders, ",") != "api" || st.Commit != m.git("rev-parse", "HEAD") || len(st.Unpushed) != 0 {
		t.Fatalf("status of a clean charter = %+v", st)
	}

	other := newMachine(t, remote).join()
	other.write(File, base+api+web)
	if _, err := other.c.Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	head := m.git("rev-parse", "HEAD")
	m.write(File, base+"polcy = 1\n")
	m.write("notes.txt", "x\n")
	st = m.c.Status(t.Context())
	if st.Clean || st.Standing != StandingBehind || st.Behind != 1 || sorted(st.Uncommitted) != File+",notes.txt" {
		t.Errorf("status = %+v", st)
	}
	problems := strings.Join(st.Problems, "\n")
	for _, want := range []string{"on disk: notes.txt is not a file", "on disk: " + File + " has keys saasy does not know: polcy"} {
		if !strings.Contains(problems, want) {
			t.Errorf("problems lack %q:\n%s", want, problems)
		}
	}
	// It fetched, and moved nothing else.
	if got := m.git("rev-parse", "HEAD"); got != head {
		t.Errorf("status moved the clone to %s", got)
	}
	if got := m.git("rev-parse", "refs/remotes/origin/main"); got == head {
		t.Error("status did not fetch origin")
	}
	if raw := readFile(t, filepath.Join(m.c.Dir, File)); raw != base+"polcy = 1\n" {
		t.Errorf("status changed a file on disk:\n%s", raw)
	}

	// No clone, and a clone with no commit, are findings too.
	none := newMachine(t, remote)
	if st := none.c.Status(t.Context()); len(st.Problems) != 1 || !strings.Contains(st.Problems[0], "saasy charter init") {
		t.Errorf("status with no clone = %+v", st)
	}
	empty := newMachine(t, "")
	if err := vcs.Init(t.Context(), empty.c.Dir); err != nil {
		t.Fatal(err)
	}
	if st := empty.c.Status(t.Context()); st.Standing != StandingNoOrigin || len(st.Problems) != 1 || !strings.Contains(st.Problems[0], "has no commit") {
		t.Errorf("status of a clone with no commit = %+v", st)
	}
	if _, err := empty.c.Open(t.Context()); err == nil || !strings.Contains(err.Error(), "has no commit") {
		t.Errorf("a clone with no commit was opened: %v", err)
	}
}

func TestTheCloneMustBeOnMain(t *testing.T) {
	m, _ := seeded(t, base+api)
	m.git("checkout", "-q", "-b", "draft")
	m.write(File, base+api+web)
	m.commit("on a branch of its own")
	_, err := m.c.Open(t.Context())
	wantErr(t, err, "is on branch draft", "checkout main")
	m.git("checkout", "-q", "--detach", "main")
	_, err = m.c.Open(t.Context())
	wantErr(t, err, "a commit and no branch")
	m.git("checkout", "-q", "main")
	if ch := m.open(); len(ch.Builders) != 1 {
		t.Errorf("back on main: %v", ch.Builders.Names())
	}
}

// `project add` makes the charter's first commit, or takes the one the
// remote holds.
func TestProjectAddMakesOrTakesTheCharter(t *testing.T) {
	testutil.RequireGit(t)
	config.SetCharterSetup(Setup)
	t.Cleanup(func() { config.SetCharterSetup(nil) })
	remote := testutil.BareRemote(t)
	add := func(opts config.AddProjectOptions) (config.Paths, *config.AddProjectResult, error) {
		root := filepath.Join(t.TempDir(), "saasy")
		if _, err := config.Init(root); err != nil {
			t.Fatal(err)
		}
		res, err := config.AddProject(t.Context(), root, opts, vcs.CLI{})
		return config.Paths{Root: root}, res, err
	}

	p, res, err := add(config.AddProjectOptions{Name: "town", TicketPrefix: "tw", CharterRemote: remote})
	if err != nil || res.TicketPrefix != "tw" || !res.CharterCloned {
		t.Fatalf("project add on an empty charter remote = %+v, %v", res, err)
	}
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := At(p, "town", cfg.Projects["town"]).OpenForRun(t.Context())
	if err != nil || ch.TicketPrefix != "tw" || len(ch.Builders) != 0 {
		t.Fatalf("the new project's charter = %+v, %v", ch, err)
	}
	if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != ch.Commit {
		t.Errorf("origin is at %s, the clone at %s", got, ch.Commit)
	}

	// A second machine: the charter is taken, the prefix with it.
	p2, res, err := add(config.AddProjectOptions{Name: "town", CharterRemote: remote})
	if err != nil || res.TicketPrefix != "tw" {
		t.Fatalf("project add on a remote that holds a charter = %+v, %v", res, err)
	}
	if n := testutil.GitOut(t, p2.Charter("town"), "rev-list", "--count", "HEAD"); n != "1" {
		t.Errorf("the second machine's clone has %s commits, want the one origin held", n)
	}
	// A prefix that differs from the charter's is refused, and the
	// registration undone.
	p3, _, err := add(config.AddProjectOptions{Name: "town", TicketPrefix: "zz", CharterRemote: remote})
	wantErr(t, err, `already holds ticket_prefix "tw"`, `asks for "zz"`)
	if _, statErr := os.Stat(p3.Project("town")); statErr == nil {
		t.Error("the project directory was left after a refused add")
	}

	// With no remote: a local charter with the default prefix.
	p4, res, err := add(config.AddProjectOptions{Name: "solo"})
	if err != nil || res.TicketPrefix != config.DefaultTicketPrefix || res.CharterCloned {
		t.Fatalf("project add with no charter remote = %+v, %v", res, err)
	}
	if ch, err := At(p4, "solo", config.Project{}).Open(t.Context()); err != nil || ch.TicketPrefix != config.DefaultTicketPrefix {
		t.Errorf("the local charter = %+v, %v", ch, err)
	}
}

// The same Builder name may be registered in two projects.
func TestBuilderForLooksInEveryCharter(t *testing.T) {
	testutil.RequireGit(t)
	p := config.Paths{Root: t.TempDir()}
	cfg := config.Default()
	cfg.Projects["town"], cfg.Projects["shop"] = config.Project{}, config.Project{}
	testutil.Charter(t, p.Charter("town"), base+api+testutil.CharterBuilder("hall", "git@example.invalid:town/hall.git", "go"))
	// The shop's preset is its own, in its charter: a Builder whose policy
	// names a preset neither the charter nor the binary has is refused.
	testutil.CharterWith(t, p.Charter("shop"), testutil.CharterHead("sh")+testutil.CharterBuilder("api", "git@example.invalid:shop/storefront.git", "node"),
		map[string]string{"templates/presets/node.toml": "name = \"node\"\nallow = [\"Bash(npm:*)\"]\n"})
	ctx := context.Background()

	ch, b, err := BuilderFor(ctx, p, cfg, "", "hall")
	if err != nil || ch.Project != "town" || b.Remote != "git@example.invalid:town/hall.git" {
		t.Errorf("a name registered once resolves without a project: %+v, %+v, %v", ch, b, err)
	}
	ch, b, err = BuilderFor(ctx, p, cfg, "shop", "api")
	if err != nil || ch.Project != "shop" || ch.TicketPrefix != "sh" || b.Policy != "node" {
		t.Errorf("a project picks between same-named builders: %+v, %+v, %v", ch, b, err)
	}
	for name, c := range map[string]struct{ project, builder, want string }{
		"ambiguous name":              {"", "api", "several projects (shop, town); pass --project"},
		"unknown builder":             {"", "web", "not registered in any project"},
		"builder of another project":  {"shop", "hall", "registered there: api"},
		"unknown project":             {"nope", "api", `project "nope" is not registered`},
		"a project with no charter":   {"", "hall", "has no charter"},
		"the project with no charter": {"bare", "x", "saasy charter init --project bare"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := cfg
			if strings.Contains(name, "no charter") {
				cfg = config.Default()
				cfg.Projects["town"], cfg.Projects["bare"] = config.Project{}, config.Project{}
			}
			_, _, err := BuilderFor(ctx, p, cfg, c.project, c.builder)
			wantErr(t, err, c.want)
		})
	}
}
