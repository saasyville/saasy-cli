//go:build integration

package charter

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// ruled is a studio's two files of rules: the Architect's rules of ids, each
// with words after its ID.
func ruled(words string, ids ...string) map[string]string {
	var rules, roles strings.Builder
	for _, id := range ids {
		rules.WriteString("- **A title** (`" + id + "`). " + words + "\n")
		roles.WriteString("[[rule]]\nid = \"" + id + "\"\nroles = [\"architect\"]\n")
	}
	return map[string]string{config.StudioRulesFile: rules.String(), config.StudioRuleRolesFile: roles.String()}
}

// pushStudio commits files to the studio at remote, from a clone of its own,
// and returns the commit.
func pushStudio(t *testing.T, remote string, files map[string]string) string {
	t.Helper()
	seed := testutil.CloneOf(t, remote)
	for name, text := range files {
		path := filepath.Join(seed, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "-q", "-m", "the studio")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	return testutil.GitOut(t, seed, "rev-parse", "HEAD")
}

// withStudio clones the studio at remote onto the machine and names it in its
// config, keeping no commit of it.
func (m *machine) withStudio(remote string) vcs.Repo {
	m.t.Helper()
	cfg, err := config.Read(m.p)
	if err != nil {
		m.t.Fatal(err)
	}
	proj := cfg.Projects["town"]
	proj.StudioRemote = remote
	cfg.Projects["town"] = proj
	if err := config.Save(m.p, cfg); err != nil {
		m.t.Fatal(err)
	}
	if err := vcs.Clone(m.t.Context(), remote, m.p.Studio("town")); err != nil {
		m.t.Fatal(err)
	}
	m.c = At(m.p, "town", proj)
	return m.c.studio
}

// keep keeps commit as the one the machine last synced the studio at, as a
// sync does.
func (m *machine) keep(studio vcs.Repo, commit string) {
	m.t.Helper()
	if err := studio.KeepCommit(m.t.Context(), studioindex.SyncedRef, commit); err != nil {
		m.t.Fatal(err)
	}
}

// projectRulesIn are the IDs of the rules under the heading of the project's
// in the machine's written AGENTS.md, and its words there.
func (m *machine) projectRulesIn() (ids []string, words string) {
	m.t.Helper()
	_, after, _ := cutAt(m.workspaceFile("AGENTS.md"), projectHeading)
	part, _, _ := cutAt(after, safetyHeading)
	for _, item := range markdown.Parse([]byte(part)).TaggedItems() {
		ids = append(ids, item.Code)
	}
	return ids, part
}

// `charter sync`, `init`, and `apply` write the workspace with the rules of
// the commit this machine last synced the studio at, but those the charter's
// own file holds, which each says, and `status`, which compares with the same,
// says it too, in text and in --json. A rule changed in the studio's folder,
// committed there, fetched, or brought in by a pull changes nothing in any of
// them, until its commit is the one kept.
func TestTheCommandsGoByTheRulesOfTheCommitLastSynced(t *testing.T) {
	m, remote := seeded(t, base+api)
	m.write(ArchitectInstructions, "# Town\n\n- **Hours** (`town-hours`). Our own words.\n")
	m.commit("the project's own instructions")
	m.git("push", "-q", "origin", "HEAD:main")
	studioRemote := testutil.BareRemote(t)
	first := pushStudio(t, studioRemote, ruled("As first written.", "town-words", "town-hours"))
	studio := m.withStudio(studioRemote)
	m.keep(studio, first)

	says := func(name, text string) {
		t.Helper()
		var said []string
		for _, l := range strings.Split(text, "\n") {
			if strings.Contains(l, "the project's own rules") {
				said = append(said, l)
			}
		}
		if len(said) != 1 {
			t.Fatalf("%s says %q of the project's rules, want one line:\n%s", name, said, text)
		}
		testutil.SaysEach(t, name, said[0], "note:", ArchitectInstructions, "holds 1", "by ID", "a second time", "town-hours")
	}
	carries := func(name, raw string, keys ...string) {
		t.Helper()
		var got any
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		for _, key := range append(keys, "project_rules") {
			fields, _ := got.(map[string]any)
			got = fields[key]
		}
		if want := (map[string]any{"held": []any{"town-hours"}}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s --json: project_rules is %v, want %v", name, got, want)
		}
	}
	holds := func(name string, m *machine, words string) {
		t.Helper()
		ids, part := m.projectRulesIn()
		if !slices.Equal(ids, []string{"town-words"}) || !strings.Contains(part, words) {
			t.Errorf("%s: the project's rules written are %q, want town-words saying %q:\n%s", name, ids, words, part)
		}
	}

	says("sync", m.printed(false, "charter", "sync"))
	holds("sync", m, "As first written.")
	carries("sync", m.printed(true, "charter", "sync"), "workspace")
	says("status", m.printed(false, "charter", "status"))
	carries("status", m.printed(true, "charter", "status"))
	other := newMachine(t, remote)
	other.keep(other.withStudio(studioRemote), first)
	says("init", other.printed(false, "charter", "init"))
	holds("init", other, "As first written.")
	carries("init", other.printed(true, "charter", "init"), "workspace")

	// The rule reworded: in the folder, then in a commit of the clone's own,
	// then at origin and fetched, then merged by a pull, HEAD moved with it.
	written := m.workspaceFile("AGENTS.md")
	goesBy := func(when string) {
		t.Helper()
		if st := m.c.Status(t.Context()); !st.Clean || len(st.Problems) > 0 || len(st.Workspace) > 0 {
			t.Errorf("%s: status %+v", when, st)
		}
		m.printed(false, "charter", "sync")
		if now := m.workspaceFile("AGENTS.md"); now != written {
			t.Errorf("%s: a sync of the charter wrote\n%s", when, now)
		}
	}
	draft := filepath.Join(studio.Dir, config.StudioRulesFile)
	if err := os.WriteFile(draft, []byte(ruled("A draft.", "town-words", "town-hours")[config.StudioRulesFile]), 0o644); err != nil {
		t.Fatal(err)
	}
	goesBy("a draft")
	testutil.Git(t, studio.Dir, "commit", "-q", "-am", "by hand")
	goesBy("a commit by hand")
	testutil.Git(t, studio.Dir, "reset", "-q", "--hard", first)
	second := pushStudio(t, studioRemote, ruled("As reworded.", "town-words", "town-hours"))
	if err := studio.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	goesBy("a fetch")
	if _, err := studio.Pull(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if head := testutil.GitOut(t, studio.Dir, "rev-parse", "HEAD"); head != second {
		t.Fatalf("the setup: the pull left HEAD at %s, want %s", head, second)
	}
	goesBy("a pull")

	// Its commit kept, it is what is compared with, and then what is written.
	m.keep(studio, second)
	if st := m.c.Status(t.Context()); st.Clean || !slices.ContainsFunc(st.Workspace, func(p string) bool { return filepath.Base(p) == "AGENTS.md" }) {
		t.Errorf("status with another commit kept: clean %v, workspace %q", st.Clean, st.Workspace)
	}
	m.draft(Readme, "# Town\n")
	res, err, shown := m.apply("yes\n", true)
	if err != nil || res.Workspace == nil || !slices.Equal(res.Workspace.ProjectRules.Held, []string{"town-hours"}) {
		t.Fatalf("apply: %+v, %v\n%s", res.Workspace, err, shown)
	}
	holds("apply", m, "As reworded.")
	if st := m.c.Status(t.Context()); !st.Clean {
		t.Errorf("status after the apply: %+v", st)
	}
}

// Where this machine does not know the rules in force, a studio whose last
// commit holds some and no commit kept, or one kept that the clone lost or
// whose rules do not read, `charter status` says it as a problem and goes on
// to the charter's own files, and each command that writes the workspace is
// refused and leaves AGENTS.md as it was, each naming `saasy studio sync`. The
// open of the charter, a run's too, never asks. A studio whose last commit
// holds no rules has none, whatever its folder holds, and neither has an empty
// one.
func TestRulesThisMachineDoesNotKnowRefuseTheWorkspaceAndNoOpen(t *testing.T) {
	m, remote := seeded(t, base+api)
	studioRemote := testutil.BareRemote(t)
	pushStudio(t, studioRemote, map[string]string{"blueprints/index.md": "# Studio\n"})
	studio := m.withStudio(studioRemote)
	for name, text := range ruled("A draft.", "town-words") {
		path := filepath.Join(studio.Dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if st := m.c.Status(t.Context()); !st.Clean {
		t.Errorf("a last commit with no rules: %+v", st)
	}
	m.printed(false, "charter", "sync")
	if ids, _ := m.projectRulesIn(); ids != nil {
		t.Errorf("a last commit with no rules is written with %q", ids)
	}

	good := pushStudio(t, studioRemote, ruled("In force.", "town-words"))
	broken := pushStudio(t, studioRemote, map[string]string{config.StudioRulesFile: "- no ID\n"})
	testutil.Git(t, studio.Dir, "clean", "-fdq")
	testutil.Git(t, studio.Dir, "fetch", "-q", "origin")
	testutil.Git(t, studio.Dir, "reset", "-q", "--hard", good)
	ref := filepath.Join(studio.Dir, ".git", filepath.FromSlash(studioindex.SyncedRef))
	was := m.workspaceFile("AGENTS.md")
	m.write(Readme, "# Not committed\n")
	for _, tc := range []struct {
		row  string
		kept string
		says []string
	}{
		{"none kept", "", []string{"rules/", "keeps no commit"}},
		{"one the clone does not hold", strings.Repeat("a", 40), []string{strings.Repeat("a", 40)}},
		{"one whose rules do not read", broken, []string{broken, config.StudioRulesFile, "line 1", "no ID"}},
	} {
		t.Run(tc.row, func(t *testing.T) {
			if err := os.MkdirAll(filepath.Dir(ref), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(ref, []byte(tc.kept+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.kept == "" {
				if err := os.Remove(ref); err != nil {
					t.Fatal(err)
				}
			}
			says := append([]string{"`saasy studio sync`"}, tc.says...)
			st := m.c.Status(t.Context())
			if st.Clean || len(st.Problems) != 1 {
				t.Fatalf("status: clean %v, problems %q", st.Clean, st.Problems)
			}
			testutil.SaysEach(t, "status", st.Problems[0], says...)
			if !slices.Equal(st.Uncommitted, []string{Readme}) || st.TicketPrefix != "tw" {
				t.Errorf("status stopped at the rules: %+v", st)
			}
			ch, err := m.c.Open(t.Context())
			if err != nil {
				t.Fatalf("the open asked for the rules: %v", err)
			}
			for name, do := range map[string]func() error{
				"a write of the workspace":   func() error { _, err := ch.WriteWorkspace(t.Context()); return err },
				"a write of AGENTS.md alone": func() error { _, err := m.c.WriteInstructions(t.Context()); return err },
				"a comparison":               func() error { _, err := ch.WorkspaceDiffers(t.Context()); return err },
				"init":                       func() error { _, err := Init(t.Context(), m.p, InitOptions{Project: "town"}); return err },
			} {
				err := do()
				if err == nil {
					t.Fatalf("%s went through", name)
				}
				testutil.SaysEach(t, name, err.Error(), says...)
			}
			if _, err := ch.Settings(t.Context()); err != nil {
				t.Errorf("the settings, which hold no rule, asked for them: %v", err)
			}
			if now := m.workspaceFile("AGENTS.md"); now != was {
				t.Errorf("AGENTS.md is\n%s", now)
			}
		})
	}
	// With the charter committed, a run's open does not ask either, and a sync
	// of the charter commits, pushes, and only then is refused the workspace.
	_, err := m.c.Sync(t.Context(), SyncOptions{})
	wantErr(t, err, "and pushed", "the workspace could not be written", "`saasy studio sync`")
	if _, err := m.c.OpenForRun(t.Context()); err != nil {
		t.Errorf("a run's open asked for the rules: %v", err)
	}
	m.draft(Readme, "# Another\n")
	_, err, _ = m.apply("yes\n", true)
	wantErr(t, err, "`saasy studio sync`")

	// An empty studio holds none.
	empty := newMachine(t, remote)
	empty.withStudio(testutil.BareRemote(t))
	empty.printed(false, "charter", "init")
	if ids, _ := empty.projectRulesIn(); ids != nil || empty.workspaceFile("AGENTS.md") == "" {
		t.Errorf("an empty studio's workspace holds %q", ids)
	}
}

// ran runs one saasy command line of this package's against the machine's
// root, and returns what it wrote on standard error and its error.
func (m *machine) ran(args ...string) (stderr string, err error) {
	m.t.Helper()
	m.t.Setenv(config.EnvHome, m.p.Root)
	m.t.Setenv(config.EnvSession, "")
	var stdout, warned bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &stdout, Stderr: &warned})
	root.SetArgs(append(args, "--project", "town"))
	root.SetContext(m.t.Context())
	err = root.Execute()
	return warned.String(), err
}

// `charter sync`, `init`, and `apply`, on a machine that keeps no commit of a
// studio with rules, go as far as the workspace and are refused it. Each says
// what it has done by then, the commit, whether it made it, and whether origin
// has it, apply that the draft's files are in the commit and out of the draft,
// and init that the config is rewritten; then the commands left to run, in
// their order, which are what puts the rest right. A sync whose push failed
// says why, and names the command that pushes the commit.
func TestACharterCommandRefusedTheWorkspaceSaysWhatItHasDone(t *testing.T) {
	studioRemote := testutil.BareRemote(t)
	rules := pushStudio(t, studioRemote, ruled("In force.", "town-words"))
	const studioSync, charterSync = "`saasy studio sync`", "`saasy charter sync`"
	// says holds err to its facts, and to naming left in its order.
	says := func(t *testing.T, err error, left []string, facts ...string) {
		t.Helper()
		wantErr(t, err, append(facts, "the workspace could not be written", "keeps no commit")...)
		rest := err.Error()
		for _, command := range left {
			_, after, found := strings.Cut(rest, command)
			if !found {
				t.Fatalf("the error does not name %q, in the order %q: %v", command, left, err)
			}
			rest = after
		}
		if n := strings.Count(err.Error(), studioSync); n != 1 {
			t.Errorf("the error names %s %d times, want once: %v", studioSync, n, err)
		}
	}
	// mended does what the commands left do: the studio's sync keeps its
	// commit, and then the charter's, given with args, goes through.
	mended := func(t *testing.T, m *machine, studio vcs.Repo, args ...string) {
		t.Helper()
		m.keep(studio, rules)
		if warned, err := m.ran(append([]string{"charter", "sync"}, args...)...); err != nil {
			t.Fatalf("the command left does not go through: %v\n%s", err, warned)
		}
		if ids, _ := m.projectRulesIn(); !slices.Equal(ids, []string{"town-words"}) {
			t.Errorf("the workspace is written with %q", ids)
		}
		if st := m.c.Status(t.Context()); !st.Clean || st.Standing != StandingLevel {
			t.Errorf("status after it: %+v", st)
		}
	}

	t.Run("sync", func(t *testing.T) {
		m, remote := seeded(t, base+api)
		studio := m.withStudio(studioRemote)
		m.write(Readme, "# Town\n")
		_, err := m.ran("charter", "sync")
		head := m.git("rev-parse", "HEAD")
		says(t, err, []string{studioSync, charterSync}, "committed as "+short(head), "and pushed")
		if at := testutil.GitOut(t, remote, "rev-parse", "main"); at != head {
			t.Errorf("origin is at %s, want %s", at, head)
		}
		_, err = m.ran("charter", "sync")
		says(t, err, []string{studioSync, charterSync}, "is at "+short(head), "its origin has")
		mended(t, m, studio)
	})
	t.Run("sync, and a push that fails", func(t *testing.T) {
		m, remote := seeded(t, base+api)
		studio := m.withStudio(studioRemote)
		hook := filepath.Join(remote, "hooks", "pre-receive")
		if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		m.write(Readme, "# Town\n")
		warned, err := m.ran("charter", "sync")
		head := m.git("rev-parse", "HEAD")
		says(t, err, []string{studioSync, "`saasy charter sync --earlier " + head + "`"}, "committed as "+short(head), "origin is not known to have")
		if strings.Contains(err.Error(), "and pushed") {
			t.Errorf("the error says that the commit is pushed: %v", err)
		}
		// The push that failed is named with what git answered.
		testutil.SaysEach(t, "standard error", warned, "were not pushed", "git push", remote)
		if err := os.Remove(hook); err != nil {
			t.Fatal(err)
		}
		mended(t, m, studio, "--earlier", head)
	})
	t.Run("apply", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		studio := m.withStudio(studioRemote)
		m.draft(Readme, "# Town\n")
		m.draft(ArchitectInstructions, "# Town\n")
		res, err, _ := m.apply("yes\n", true)
		says(t, err, []string{studioSync, charterSync}, "committed as "+short(res.Commit), "and pushed", "the draft's files are in that commit", "out of the draft", Readme, ArchitectInstructions)
		if left, err := os.ReadFile(filepath.Join(m.p.Workspace("town"), DraftDir, Readme)); err == nil {
			t.Errorf("the draft still holds %s: %q", Readme, left)
		}
		mended(t, m, studio)
	})
	t.Run("init", func(t *testing.T) {
		_, remote := seeded(t, base+api)
		m := newMachine(t, remote)
		studio := m.withStudio(studioRemote)
		_, err := m.ran("charter", "init")
		says(t, err, []string{studioSync, charterSync}, "is at "+short(testutil.GitOut(t, remote, "rev-parse", "main")), "its origin has")
		if strings.Contains(err.Error(), "config is rewritten") {
			t.Errorf("the error says that the config is rewritten: %v", err)
		}
		mended(t, m, studio)
	})
	t.Run("init, from what the config held", func(t *testing.T) {
		remote := testutil.BareRemote(t)
		p := before(t, "")
		if err := vcs.Clone(t.Context(), studioRemote, p.Studio("town")); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, p.Studio("town"), "remote", "remove", "origin")
		res, err := Init(t.Context(), p, InitOptions{Remote: remote})
		says(t, err, []string{studioSync, charterSync}, "committed as "+short(res.Commit), "and pushed", "config is rewritten")
		cfg, err := config.Read(p)
		if err != nil || cfg.Projects["town"].CharterRemote != remote {
			t.Fatalf("the config after it: %+v, %v", cfg, err)
		}
		m := &machine{t: t, p: p, c: At(p, "town", cfg.Projects["town"])}
		mended(t, m, m.c.studio)
	})
}

// A studio whose git folder saasy refuses is a third cause, which no sync of
// it mends, for a project with no rules too: `charter status` says it as a
// problem, and a sync of the charter says what it has done, what is refused,
// and the charter's sync alone as the command left once that is mended.
func TestAStudiosGitFolderRefusedIsSaidWithNoSyncOfIt(t *testing.T) {
	m, _ := seeded(t, base+api)
	studioRemote := testutil.BareRemote(t)
	pushStudio(t, studioRemote, map[string]string{"blueprints/index.md": "# Studio\n"})
	studio := m.withStudio(studioRemote)
	testutil.Git(t, studio.Dir, "config", "core.fsmonitor", "planted")
	st := m.c.Status(t.Context())
	if st.Clean || len(st.Problems) != 1 {
		t.Fatalf("status: clean %v, problems %q", st.Clean, st.Problems)
	}
	m.write(Readme, "# Town\n")
	_, err := m.ran("charter", "sync")
	wantErr(t, err, "committed as "+short(m.git("rev-parse", "HEAD")), "and pushed", "Once that is mended", "`saasy charter sync`")
	for name, said := range map[string]string{"status": st.Problems[0], "sync": err.Error()} {
		testutil.SaysEach(t, name, said, "core.fsmonitor", "not known")
		if strings.Contains(said, "saasy studio sync") {
			t.Errorf("%s names a sync of the studio, which would be refused too: %s", name, said)
		}
	}
	testutil.Git(t, studio.Dir, "config", "--unset", "core.fsmonitor")
	if warned, err := m.ran("charter", "sync"); err != nil {
		t.Errorf("once it is mended: %v\n%s", err, warned)
	}
}

// `project add` keeps the commit it clones the studio at as the one last
// synced here, writes the workspace with that commit's rules, and says what
// the charter leaves out of the file and that the file is longer than Codex
// reads, as the charter's commands do. An empty studio, cloned or made there,
// keeps none and holds no rule. Rules that do not read register nothing.
func TestProjectAddWritesTheRulesOfTheCommitItCloned(t *testing.T) {
	config.SetCharterSetup(Setup)
	config.SetWorkspaceRenderer(RenderWorkspace)
	t.Cleanup(func() { config.SetCharterSetup(nil); config.SetWorkspaceRenderer(nil) })
	m, remote := seeded(t, base+api+"\n[rules]\noff = [\"saasy-steps\", \"saasy-tracks\"]\n")
	m.write(ArchitectInstructions, "# Town\n\n- **Hours** (`town-hours`). Our own words.\n\n"+strings.Repeat("A line of the project's own words.\n", 1000))
	m.commit("the project's own instructions")
	m.git("push", "-q", "origin", "HEAD:main")
	add := func(studio string) (*machine, *config.AddProjectResult, error) {
		t.Helper()
		root := filepath.Join(t.TempDir(), "saasy")
		if _, err := config.Init(root); err != nil {
			t.Fatal(err)
		}
		p := config.Paths{Root: root}
		res, err := config.AddProject(t.Context(), root, config.AddProjectOptions{Name: "town", CharterRemote: remote, StudioRemote: studio}, vcs.CLI{})
		return &machine{t: t, p: p, c: At(p, "town", config.Project{CharterRemote: remote, StudioRemote: studio})}, res, err
	}

	studioRemote := testutil.BareRemote(t)
	commit := pushStudio(t, studioRemote, ruled("At the clone.", "town-words", "town-hours"))
	got, res, err := add(studioRemote)
	if err != nil {
		t.Fatal(err)
	}
	if kept, err := got.c.studio.KeptCommit(t.Context(), studioindex.SyncedRef); err != nil || kept != commit {
		t.Errorf("the commit kept is %q, %v; want %s", kept, err, commit)
	}
	if ids, words := got.projectRulesIn(); !slices.Equal(ids, []string{"town-words"}) || !strings.Contains(words, "At the clone.") {
		t.Errorf("the rules written are %q:\n%s", ids, words)
	}
	if st := got.c.Status(t.Context()); !st.Clean {
		t.Errorf("status after the add: %+v", st)
	}
	if len(res.Notes) != 2 {
		t.Fatalf("the notes: %q", res.Notes)
	}
	testutil.SaysEach(t, "the first note", res.Notes[0], "[rules] off", "saasy-steps")
	testutil.SaysEach(t, "the second", res.Notes[1], "the project's own rules", ArchitectInstructions, "town-hours")
	testutil.SaysEach(t, "the warning", res.Warning, "saasy-tracks", "turns nothing off", "past 32768", config.StudioRulesFile)

	for name, studio := range map[string]string{"cloned empty": testutil.BareRemote(t), "made here": ""} {
		got, _, err := add(studio)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		kept, err := got.c.studio.KeptCommit(t.Context(), studioindex.SyncedRef)
		if ids, _ := got.projectRulesIn(); err != nil || kept != "" || ids != nil || got.workspaceFile("AGENTS.md") == "" {
			t.Errorf("a studio %s: kept %q, %v, and the rules written %q", name, kept, err, ids)
		}
	}

	pushStudio(t, studioRemote, map[string]string{config.StudioRulesFile: "- no ID\n"})
	got, _, err = add(studioRemote)
	wantErr(t, err, config.StudioRulesFile, "line 1", "no ID", "not registered here", "on a machine that has it", "add it here again")
	if strings.Contains(err.Error(), "saasy studio sync") {
		t.Errorf("the error names a sync of a project that is not registered here: %v", err)
	}
	if _, err := os.Lstat(got.p.Project("town")); !os.IsNotExist(err) {
		t.Errorf("a refused add left the project's folder: %v", err)
	}
}
