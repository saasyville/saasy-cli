//go:build integration

package charter

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// What is around a charter's clone and has no say in it: the folder saasy
// was started in, a link in the clone's git folder that leads out of it, a
// branch moved while a sync runs, and the length of what a refusal shows.

// noSSH gives the test a home whose git config makes every ssh connection
// fail at once, so a URL in ssh's form is "not reachable" with no network.
func noSSH(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[core]\n\tsshCommand = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "none"))
}

// A folder named like the charter's URL, under the folder saasy was started
// in, is not origin. An earlier build asked the disk whether the remote was a
// folder, at every use and from wherever it was started: from such a folder
// a run opened on a commit origin did not hold. Plain git does the same only
// in `git clone` (the vcs package's test holds that control).
func TestAFolderNamedLikeTheURLIsNotOrigin(t *testing.T) {
	seed, real := seeded(t, base+api)
	origin := seed.git("rev-parse", "HEAD")
	noSSH(t)
	const url = "git@example.invalid:town/charter.git"

	// The Chief's machine: config.toml names the URL, and the clone's own
	// config holds it, as a clone of that URL would. Its content is origin's.
	m := newMachine(t, url)
	if err := vcs.Clone(t.Context(), real, m.c.Dir); err != nil {
		t.Fatal(err)
	}
	m.git("config", "--local", "remote.origin.url", url)

	// The plant: under a folder the Architect can write, a repository at the
	// relative path the URL spells, holding a commit origin does not.
	start := t.TempDir()
	plant := filepath.Join(start, "git@example.invalid:town", "charter.git")
	if err := os.MkdirAll(filepath.Dir(plant), 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, start, "init", "-q", "--bare", "-b", "main", plant)
	// The push starts receive-pack in the plant, which reads its own config
	// alone, as BareRemote's does.
	testutil.NoHousekeeping(t, plant)
	seed.write(File, base+api+web)
	forged := seed.commit("forged")
	seed.git("push", "-q", plant, "HEAD:main")

	for name, dir := range map[string]string{"a folder with no plant": t.TempDir(), "the planted folder": start} {
		t.Chdir(dir)
		if ch, err := m.c.OpenForRun(t.Context()); err == nil {
			t.Errorf("started in %s: a run opened at %s with %s; the config's origin is %s, which cannot be reached (origin %s, planted %s)", name, ch.Commit, names(ch), url, origin, forged)
		}
		if st := m.c.Status(t.Context()); st.Standing != StandingNotFetched || st.Commit != origin || st.Clean {
			t.Errorf("started in %s: status = %+v", name, st)
		}
		m.write(Readme, "notes\n")
		if _, err := m.c.Sync(t.Context(), SyncOptions{}); err == nil {
			t.Errorf("started in %s: a sync went through", name)
		}
		if err := os.Remove(filepath.Join(m.c.Dir, Readme)); err != nil {
			t.Fatal(err)
		}
		if got := m.git("rev-parse", "HEAD"); got != origin {
			t.Fatalf("started in %s: the clone moved to %s", name, got)
		}
	}
	if got := testutil.GitOut(t, plant, "rev-parse", "main"); got != forged {
		t.Errorf("the planted folder was written: its main is at %s", got)
	}

	// `saasy charter init --remote <url>`, started in the planted folder,
	// does not clone the folder.
	p := before(t, "")
	t.Chdir(start)
	if res, err := Init(t.Context(), p, InitOptions{Remote: url}); err == nil {
		t.Errorf("init from the planted folder went through: %+v", res)
	}
	if _, err := os.Lstat(filepath.Join(p.Charter("town"), ".git")); err == nil {
		t.Error("init from the planted folder left a clone")
	}
}

// A link in the clone's git folder, where git writes, refuses every command:
// nothing is written through it.
func TestALinkInTheChartersGitFolderRefusesIt(t *testing.T) {
	for name, plant := range map[string]struct {
		at   string
		make func(victim, link string) error
	}{
		"the index":                    {"index", os.Symlink},
		"the log of HEAD":              {filepath.Join("logs", "HEAD"), os.Symlink},
		"packed-refs":                  {"packed-refs", os.Symlink},
		"a hard link, the log of HEAD": {filepath.Join("logs", "HEAD"), os.Link},
	} {
		t.Run(name, func(t *testing.T) {
			m, remote := seeded(t, base+api)
			origin := m.git("rev-parse", "HEAD")
			victim := filepath.Join(t.TempDir(), "victim")
			if err := os.WriteFile(victim, []byte("precious\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(m.c.Dir, ".git", plant.at)
			_ = os.Remove(link)
			if err := plant.make(victim, link); err != nil {
				t.Skipf("no such link can be made here: %v", err)
			}
			m.write(File, base+api+web)
			for what, try := range map[string]func() error{
				"a run":    func() error { _, err := m.c.OpenForRun(t.Context()); return err },
				"a reader": func() error { _, err := m.c.Open(t.Context()); return err },
				"a sync":   func() error { _, err := m.c.Sync(t.Context(), SyncOptions{}); return err },
			} {
				err := try()
				var oe *vcs.OwnConfigError
				if !errors.As(err, &oe) || !strings.Contains(err.Error(), "link") || !strings.Contains(err.Error(), link) {
					t.Errorf("%s with %s a link: %v", what, name, err)
				}
			}
			if st := m.c.Status(t.Context()); st.Clean || len(st.Problems) != 1 || !strings.Contains(st.Problems[0], link) {
				t.Errorf("status = %+v", st)
			}
			if got, _ := os.ReadFile(victim); string(got) != "precious\n" {
				t.Errorf("the file outside the clone now holds %q", got)
			}
			if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != origin {
				t.Errorf("origin moved to %s", got)
			}
		})
	}
}

// A sync pushes the commit it read or made, by its ID. A branch that was
// moved between the commit and the push is refused, and what it was moved to
// is not sent.
func TestASyncPushesTheCommitItMadeAndNoOther(t *testing.T) {
	// The clone holds a commit nobody was shown, kept under another ref, and
	// its branch is level with origin.
	setup := func(t *testing.T) (m *machine, remote, origin, forged string, pull pulled) {
		t.Helper()
		m, remote = seeded(t, base+api)
		origin = m.git("rev-parse", "HEAD")
		m.write(File, base+api+web)
		forged = m.commit("forged")
		m.git("update-ref", "refs/saasy/kept", forged)
		m.git("reset", "-q", "--hard", origin)
		if err := m.c.guard(t.Context()); err != nil {
			t.Fatal(err)
		}
		pull, err := m.c.pull(t.Context())
		if err != nil || !pull.Level() {
			t.Fatalf("pull = %+v, %v", pull, err)
		}
		return m, remote, origin, forged, pull
	}
	move := func(t *testing.T, m *machine, to string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(m.c.Dir, ".git", "refs", "heads", "main"), []byte(to+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("a sync with nothing to commit pushes nothing", func(t *testing.T) {
		m, remote, origin, forged, pull := setup(t)
		commit, err := m.c.commit(t.Context(), "nothing to commit", pull.To)
		if err != nil || commit != origin {
			t.Fatalf("commit = %s, %v", commit, err)
		}
		move(t, m, forged)
		res := SyncResult{}
		if err := m.c.push(t.Context(), &res, pull.Origin, commit); err != nil || res.Pushed {
			t.Errorf("push = %+v, %v", res, err)
		}
		if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != origin {
			t.Errorf("origin moved to %s (the commit nobody was shown is %s)", got, forged)
		}
	})

	t.Run("a sync that committed refuses a branch that has left its commit", func(t *testing.T) {
		m, remote, origin, forged, pull := setup(t)
		m.write(Readme, "notes\n")
		commit, err := m.c.commit(t.Context(), "mine", pull.To)
		if err != nil || commit == origin {
			t.Fatalf("commit = %s, %v", commit, err)
		}
		move(t, m, forged)
		res := SyncResult{}
		err = m.c.push(t.Context(), &res, pull.Origin, commit)
		wantErr(t, err, "something else moved it", "Nothing was pushed")
		if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != origin {
			t.Errorf("origin moved to %s (the commit nobody was shown is %s)", got, forged)
		}
	})
}

// What a refusal shows of the commits a sync did not make is what the Chief
// allows the push on. Every path is listed, and charter.toml's change is
// shown whole: no number of lines, and no length of one, puts a part of it
// out of sight.
func TestWhatASyncShowsIsNeverCut(t *testing.T) {
	shown := func(t *testing.T, m *machine) string {
		t.Helper()
		_, err := m.c.Sync(t.Context(), SyncOptions{})
		var earlier *EarlierError
		if !errors.As(err, &earlier) {
			t.Fatalf("a sync over a commit it did not make: %v", err)
		}
		if !strings.Contains(err.Error(), earlier.Shown) {
			t.Error("the refusal does not print what it shows")
		}
		return earlier.Shown
	}
	has := func(t *testing.T, text string, parts ...string) {
		t.Helper()
		for _, part := range parts {
			if !strings.Contains(text, part) {
				t.Errorf("what is shown does not hold %q:\n%s", part, text)
			}
		}
	}

	t.Run("a long change of another file beside the Builder that is added", func(t *testing.T) {
		m, remote := seeded(t, base+api)
		var readme strings.Builder
		for i := 0; i < 400; i++ {
			fmt.Fprintf(&readme, "line %d\n", i)
		}
		m.write(Readme, readme.String())
		m.write(File, base+api+web)
		tip := m.commit("add a readme")
		text := shown(t, m)
		has(t, text, "2 file(s) differ", "A "+Readme, "M "+File, "+ [builders.web]")
		if strings.Contains(text, "line 399") {
			t.Error("the other file is shown line by line")
		}
		res, err := m.c.Sync(t.Context(), SyncOptions{Earlier: tip})
		if err != nil || !res.Pushed {
			t.Fatalf("sync --earlier: %+v, %v", res, err)
		}
		if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != tip {
			t.Errorf("origin is at %s, want %s", got, tip)
		}
	})

	t.Run("a table written far to the right", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		pad := strings.Repeat(" ", 200)
		var hidden strings.Builder
		for _, line := range strings.Split(strings.TrimSpace(web), "\n") {
			hidden.WriteString(pad + line + "\n")
		}
		text := base + api + hidden.String()
		if c, err := Parse([]byte(text)); err != nil || len(c.Builders) != 2 {
			t.Fatalf("setup: the indented charter does not parse as two Builders: %v", err)
		}
		m.write(File, text)
		m.commit("tidy whitespace")
		has(t, shown(t, m), "+ "+pad+"[builders.web]")
	})

	t.Run("a change of many lines", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		var notes strings.Builder
		for i := 0; i < 600; i++ {
			fmt.Fprintf(&notes, "# note %d\n", i)
		}
		m.write(File, base+api+notes.String()+web)
		m.commit("notes")
		text := shown(t, m)
		has(t, text, "+ # note 0\n", "+ # note 599\n", "+ [builders.web]")
		if got := strings.Count(text, "+ # note "); got != 600 {
			t.Errorf("%d of the 600 lines are shown", got)
		}
	})

	t.Run("a character that draws nothing, and a mode", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		// A zero-width space, written by its number so that this file holds
		// no character that cannot be seen.
		m.write(File, base+api+"# a"+string(rune(0x200b))+"b\n")
		if err := os.Chmod(filepath.Join(m.c.Dir, File), 0o755); err != nil {
			t.Fatal(err)
		}
		m.commit("a note")
		has(t, shown(t, m), `+ # a\u{200b}b`, "M "+File+"  (git mode 100755, was 100644)")
	})

	t.Run("another file alone", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		m.write(Readme, "notes\n")
		m.commit("add a readme")
		text := shown(t, m)
		has(t, text, "1 file(s) differ", "A "+Readme, File+" is the same in both")
		if strings.Contains(text, "notes") {
			t.Error("the other file is shown line by line")
		}
	})

	// Every template a project overrides is a file something reads, so each
	// is shown line by line, charter.toml first.
	t.Run("the project's own templates", func(t *testing.T) {
		m, _ := seeded(t, base+api)
		m.write("templates/presets/go.toml", "name = \"go\"\nallow = [\"Bash(go:*)\", \"Bash(make:*)\"]\nhosts = [\"proxy.golang.org\"]\n")
		m.write("templates/risk-levels.md", "# The town's levels\n\nEverything here is level 3.\n")
		m.write(Readme, "notes\n")
		m.write(File, base+api+web)
		m.commit("the town's own")
		text := shown(t, m)
		has(t, text, "4 file(s) differ", "A "+Readme, "A templates/presets/go.toml", "A templates/risk-levels.md", "M "+File,
			"+ [builders.web]", `+ hosts = ["proxy.golang.org"]`, "+ Everything here is level 3.",
			"templates/presets/go.toml, the lines that go (-) and the lines that come (+), each whole:",
			"Every file saasy reads from a charter is shown line by line, and no other is.")
		if strings.Contains(text, "+ notes") {
			t.Error("the README is shown line by line")
		}
		if strings.Index(text, "+ [builders.web]") > strings.Index(text, `+ hosts = `) {
			t.Error("charter.toml is shown first")
		}
	})
}
