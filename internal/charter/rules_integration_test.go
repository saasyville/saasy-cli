//go:build integration

package charter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// gitStandIn puts a stand-in git first on the PATH, which runs script, sh
// with the call's arguments in "$*", and then the real git.
func gitStandIn(t *testing.T, script string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	stand := "#!/bin/sh\n" + script + "\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(stand), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// state is what a command that refuses leaves as it was: every file of the
// clone's folder and of the workspace's draft, the commit the clone is on,
// and the commit of origin, the bare repository at origin.
func (m *machine) state(origin string) string {
	m.t.Helper()
	var b strings.Builder
	for _, dir := range []string{m.c.Dir, filepath.Join(m.p.Workspace("town"), DraftDir)} {
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir() && d.Name() == ".git":
				return filepath.SkipDir
			case d.IsDir():
				return nil
			}
			raw, err := os.ReadFile(path)
			fmt.Fprintf(&b, "%s=%q;", path, raw)
			return err
		})
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			m.t.Fatal(err)
		}
	}
	return b.String() + m.git("rev-parse", "HEAD") + ";" + testutil.GitOut(m.t, origin, "rev-parse", "main")
}

// The open for a run holds the charter's lock: while another descriptor
// holds it, the open waits out the lock's wait, here shortened, and refuses,
// and once it is freed the open goes through. A clone that moves while the
// open reads it is refused. The move is a stand-in git (gitStandIn) that puts
// the clone's branch on another commit, of the same files, between the
// pull's look at the clone and the read.
func TestTheOpenForARunHoldsTheLockAndRefusesAMovedClone(t *testing.T) {
	m, _ := seeded(t, base+api)
	was := lockWait
	lockWait = 200 * time.Millisecond
	t.Cleanup(func() { lockWait = was })
	held, err := os.OpenFile(m.p.CharterLock("town"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = m.c.OpenForRun(t.Context())
	waited := time.Since(start)
	wantErr(t, err, "the charter of project town is held by another saasy process, and was not freed within 200ms")
	if waited < 200*time.Millisecond {
		t.Errorf("the open refused after %s, before the lock's wait of 200ms", waited)
	}
	held.Close()
	if _, err := m.c.OpenForRun(t.Context()); err != nil {
		t.Fatalf("with the lock freed: %v", err)
	}

	origin := m.git("rev-parse", "HEAD")
	m.git("commit", "-q", "--allow-empty", "-m", "the same files")
	moved := m.git("rev-parse", "HEAD")
	m.git("reset", "-q", "--hard", origin)
	marks := t.TempDir()
	gitStandIn(t, "case \" $* \" in\n"+
		"*\" fetch \"*) : > '"+marks+"/fetched' ;;\n"+
		"*\" rev-parse --verify --quiet HEAD \"*)\n"+
		"  if [ -e '"+marks+"/fetched' ] && [ ! -e '"+marks+"/looked' ]; then : > '"+marks+"/looked'\n"+
		"  elif [ -e '"+marks+"/looked' ] && [ ! -e '"+marks+"/moved' ]; then echo "+moved+" > '"+filepath.Join(m.c.Dir, ".git", "refs", "heads", "main")+"'; : > '"+marks+"/moved'; fi ;;\n"+
		"esac")
	ch, err := m.c.OpenForRun(t.Context())
	if err == nil {
		t.Fatalf("a run opened at %s; origin is at %s", ch.Commit, origin)
	}
	wantErr(t, err, "no run is started: the charter of project town was read at "+moved[:10]+", and its origin is at "+origin[:10]+"; the clone moved while the command ran")
}

// Of 21 commits origin lacks, status lists 20 and says one more; and the
// status command exits 0 on a charter that does not check.
func TestStatusListsTwentyCommitsAndExitsZero(t *testing.T) {
	m, _ := seeded(t, base+api)
	for i := range 21 {
		m.git("commit", "-q", "--allow-empty", "-m", fmt.Sprintf("by hand %d", i))
	}
	st := m.c.Status(t.Context())
	if st.Standing != StandingAhead || st.Ahead != 21 || len(st.Unpushed) != 20 || st.Unpushed[0].Subject != "by hand 20" || st.Unpushed[19].Subject != "by hand 1" {
		t.Fatalf("status of 21 commits origin lacks: ahead %d, %d listed, %+v", st.Ahead, len(st.Unpushed), st.Unpushed)
	}
	var shown strings.Builder
	printStatus(&shown, cli.Palette{}, st)
	if n := strings.Count(shown.String(), "not on origin:"); n != 20 || !strings.Contains(shown.String(), "\n    and 1 more\n") {
		t.Errorf("status lists %d commits and says:\n%s", n, shown.String())
	}

	m.write(File, base+api+"polcy = \"go\"\n")
	m.commit("does not check")
	if _, err := m.c.Open(t.Context()); err == nil {
		t.Fatal("the setup: the charter checks")
	}
	if _, err := m.command("charter", "status"); err != nil {
		t.Errorf("status of a charter that does not check exits with %v", err)
	}
}

// status --instructions reads the charter at its commit, and refuses one that
// does not check.
func TestStatusInstructionsRefusesACharterThatDoesNotCheck(t *testing.T) {
	m, _ := seeded(t, base+api)
	if _, err := m.command("charter", "status", "--instructions"); err != nil {
		t.Fatalf("the control, a charter that checks: %v", err)
	}
	m.write(File, base+api+"polcy = \"go\"\n")
	m.commit("does not check")
	_, err := m.command("charter", "status", "--instructions")
	var ce *CheckError
	if !errors.As(err, &ce) {
		t.Errorf("status --instructions of a charter that does not check: %v", err)
	}
}

// A sync's refusal of 21 earlier commits lists 20 and counts the rest, and
// so does the sync told to push them.
func TestASyncListsTwentyEarlierCommits(t *testing.T) {
	m, remote := seeded(t, base+api)
	for i := range 21 {
		m.git("commit", "-q", "--allow-empty", "-m", fmt.Sprintf("by hand %d", i))
	}
	head := m.git("rev-parse", "HEAD")
	_, err := m.c.Sync(t.Context(), SyncOptions{})
	var earlier *EarlierError
	if !errors.As(err, &earlier) || earlier.Count != 21 || len(earlier.Commits) != 20 {
		t.Fatalf("a sync over 21 earlier commits: %v", err)
	}
	wantErr(t, err, "holds 21 commit(s)", "by hand 20", "\n  and 1 more\n")
	if strings.Contains(err.Error(), "by hand 0\n") {
		t.Errorf("the refusal lists the 21st commit:\n%v", err)
	}
	res, err := m.c.Sync(t.Context(), SyncOptions{Earlier: head})
	if err != nil || len(res.Earlier) != 20 || res.EarlierCount != 21 || !res.Pushed || testutil.GitOut(t, remote, "rev-parse", "main") != head {
		t.Fatalf("sync --earlier of 21 commits: %d listed of %d, %+v, %v", len(res.Earlier), res.EarlierCount, res, err)
	}
}

// apply shows, for a changed file, the lines that go and the lines that
// come, and none of the lines that stay; of a draft holding one file the
// commit holds byte for byte and one it does not, it applies and shows the
// second alone. A file of the commit the draft does not hold stays, in the
// new commit and in the folder.
func TestApplyShowsTheChangeAloneAndRemovesNothing(t *testing.T) {
	m, remote := seeded(t, base+api+web)
	m.write(Readme, "the town's charter\n")
	m.commit("a readme")
	m.git("push", "-q", "origin", "HEAD:main")
	roster := readFile(t, filepath.Join(m.c.Dir, RosterFile))
	m.draft(RosterFile, roster)
	m.draft(File, base+api+"# web is gone\n")
	res, err, shown := m.apply("yes\n", true)
	if err != nil || !res.Pushed || strings.Join(res.Applied, ",") != File || testutil.GitOut(t, remote, "rev-parse", "main") != res.Commit {
		t.Fatalf("apply: %+v, %v\n%s", res, err, shown)
	}
	for _, want := range []string{"  M " + File + "\n", "    - [builders.web]\n", `    - remote = "git@example.invalid:town/web.git"` + "\n", "    + # web is gone\n"} {
		if !strings.Contains(shown, want) {
			t.Errorf("what apply shows lacks %q:\n%s", want, shown)
		}
	}
	for _, stays := range []string{"[builders.api]", "ticket_prefix", RosterFile, Readme} {
		if strings.Contains(shown, stays) {
			t.Errorf("what apply shows holds %q, which does not change:\n%s", stays, shown)
		}
	}
	if got := m.git("show", res.Commit+":"+Readme); got != "the town's charter" {
		t.Errorf("the new commit's %s: %q", Readme, got)
	}
	if got := readFile(t, filepath.Join(m.c.Dir, Readme)); got != "the town's charter\n" {
		t.Errorf("the folder's %s: %q", Readme, got)
	}
}

// The commands that change the charter over its commit, each asked for a
// change it would make: charter apply of a drafted charter.toml, roster add
// of a key the roster lacks, and roster update of an entry whose tier is not
// saasy's.
var changers = map[string]func(m *machine) error{
	"charter apply": func(m *machine) error {
		_, err, _ := m.apply("yes\n", true)
		return err
	},
	"roster add": func(m *machine) error {
		_, err, _ := m.change(func(c Clone, o RosterOptions) (RosterResult, error) {
			return c.RosterAdd(m.t.Context(), []string{"builder;code;claudecode;claude-opus-5-5;xhigh"}, o)
		}, "yes\n", true)
		return err
	},
	"roster update": func(m *machine) error {
		_, err, _ := m.change(func(c Clone, o RosterOptions) (RosterResult, error) {
			return c.RosterUpdate(m.t.Context(), []string{builderKey}, o)
		}, "yes\n", true)
		return err
	},
}

// fetchRefused puts a stand-in git first on the PATH (gitStandIn) that fails
// every fetch and runs the real git for every other call, so origin answers
// which commit its branch is on (ls-remote) and the fetch after it fails.
func fetchRefused(t *testing.T) {
	t.Helper()
	gitStandIn(t, "case \" $* \" in\n*\" fetch \"*) echo 'fatal: the stand-in refuses this fetch' >&2; exit 128 ;;\nesac")
}

// charter apply, roster add, and roster update each refuse a charter with
// changes not committed, a clone ahead of origin, an origin out of reach, a
// fetch that fails after origin has answered, and a clone that has diverged
// from origin, saying nothing was changed, with origin, the clone, its
// folder, and the draft as they were. The control: each goes through on the
// clone as seeded. Origin is put out of reach by moving its folder, the fetch
// fails through fetchRefused, and a clone diverges by a commit of its own
// while another machine pushes one.
func TestTheCommandsThatChangeTheCharterRefuseWhatTheyCannotChangeOver(t *testing.T) {
	plants := map[string]struct {
		plant func(t *testing.T, m *machine, remote string) (origin string)
		want  []string
	}{
		"changes not committed": {func(t *testing.T, m *machine, remote string) string {
			m.write(Readme, "not committed\n")
			return remote
		}, []string{"has uncommitted changes (" + Readme + ")", "Nothing was changed"}},
		"a commit origin lacks": {func(t *testing.T, m *machine, remote string) string {
			m.write(Readme, "not pushed\n")
			m.commit("not pushed")
			return remote
		}, []string{"holds 1 commit(s) its origin does not have", "Nothing was changed"}},
		"origin out of reach": {func(t *testing.T, m *machine, remote string) string {
			gone := remote + ".gone"
			if err := os.Rename(remote, gone); err != nil {
				t.Fatal(err)
			}
			return gone
		}, []string{"nothing was changed: the charter of project town could not be fetched from its origin"}},
		"a fetch that fails after origin answers": {func(t *testing.T, m *machine, remote string) string {
			fetchRefused(t)
			return remote
		}, []string{"nothing was changed: the charter of project town could not be fetched from its origin", "the stand-in refuses this fetch"}},
		"a clone diverged from origin": {func(t *testing.T, m *machine, remote string) string {
			other := newMachine(t, remote).join()
			other.write(Readme, "theirs\n")
			other.commit("theirs")
			other.git("push", "-q", "origin", "HEAD:main")
			m.write(Readme, "ours\n")
			m.commit("ours")
			return remote
		}, []string{"nothing was changed: the charter of project town has diverged from its origin"}},
	}
	for command, run := range changers {
		t.Run(command+", the control", func(t *testing.T) {
			m, remote := seeded(t, base+api)
			m.draft(File, base+api+"# drafted\n")
			before := m.git("rev-parse", "HEAD")
			if err := run(m); err != nil {
				t.Fatal(err)
			}
			if got := testutil.GitOut(t, remote, "rev-parse", "main"); got == before || got != m.git("rev-parse", "HEAD") {
				t.Errorf("origin is at %s, the clone at %s, from %s", got, m.git("rev-parse", "HEAD"), before)
			}
		})
		for name, c := range plants {
			t.Run(command+", "+name, func(t *testing.T) {
				m, remote := seeded(t, base+api)
				m.draft(File, base+api+"# drafted\n")
				origin := c.plant(t, m, remote)
				was := m.state(origin)
				err := run(m)
				wantErr(t, err, c.want...)
				if now := m.state(origin); now != was {
					t.Errorf("the refusal changed something:\nwas %s\nnow %s", was, now)
				}
			})
		}
	}
}

// charter init refuses an origin out of reach, a fetch that fails after
// origin has answered (fetchRefused), and a clone that has diverged from
// origin, with origin, the clone, and the machine's config as they were.
func TestInitRefusesOriginOutOfReachAFailedFetchAndADivergedClone(t *testing.T) {
	for name, c := range map[string]struct {
		plant func(t *testing.T, m *machine, remote string) (origin string)
		want  []string
	}{
		"origin out of reach": {func(t *testing.T, m *machine, remote string) string {
			gone := remote + ".gone"
			if err := os.Rename(remote, gone); err != nil {
				t.Fatal(err)
			}
			return gone
		}, []string{"the charter of project town could not be fetched from its origin"}},
		"a fetch that fails after origin answers": {func(t *testing.T, m *machine, remote string) string {
			fetchRefused(t)
			return remote
		}, []string{"the charter of project town could not be fetched from its origin", "the stand-in refuses this fetch"}},
		"a clone diverged from origin": {func(t *testing.T, m *machine, remote string) string {
			other := newMachine(t, remote).join()
			other.write(File, base+api+web)
			other.commit("theirs")
			other.git("push", "-q", "origin", "HEAD:main")
			m.write(Readme, "ours\n")
			m.commit("ours")
			return remote
		}, []string{"the charter of project town has diverged from its origin"}},
	} {
		t.Run(name, func(t *testing.T) {
			m, remote := seeded(t, base+api)
			origin := c.plant(t, m, remote)
			was, cfg := m.state(origin), readFile(t, m.p.Config())
			_, err := Init(t.Context(), m.p, InitOptions{})
			wantErr(t, err, c.want...)
			if m.state(origin) != was || readFile(t, m.p.Config()) != cfg {
				t.Error("the refused init changed something")
			}
		})
	}
}

// A commit made by charter sync, charter apply, and roster add is authored as
// the person at this machine, SAASY_ACTOR at the host's name, with the
// command's own message where none is given.
func TestWhoCommitsTheCharter(t *testing.T) {
	t.Setenv("SAASY_ACTOR", "the-chief")
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	m, _ := seeded(t, base+api)
	made := func(what string) {
		t.Helper()
		if got, want := m.git("log", "-1", "--format=%an <%ae>|%s"), "the-chief <the-chief@"+host+">|"+what+" from "+host; got != want {
			t.Errorf("the commit of %s: %q, want %q", what, got, want)
		}
	}
	m.write(File, base+api+"# synced\n")
	if _, err := m.c.Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	made("charter sync")
	m.draft(File, base+api+"# applied\n")
	if _, err, shown := m.apply("yes\n", true); err != nil {
		t.Fatalf("%v\n%s", err, shown)
	}
	made("charter apply")
	if err := changers["roster add"](m); err != nil {
		t.Fatal(err)
	}
	made("saasy roster add")
}

// The refusal of a charter that does not check names the commit read and
// says to run `saasy charter sync`.
func TestTheOpensRefusalNamesTheCommitAndTheSync(t *testing.T) {
	m, _ := seeded(t, base+api)
	m.write(File, base+api+"polcy = \"go\"\n")
	bad := m.commit("does not check")
	_, err := m.c.Open(t.Context())
	var ce *CheckError
	if !errors.As(err, &ce) || ce.What != "its commit "+bad[:10] {
		t.Fatalf("the refusal: %v", err)
	}
	wantErr(t, err, "does not check (its commit "+bad[:10]+")", "run `saasy charter sync`")
}

// A named pipe in the charter's folder, at a path saasy reads, is refused and
// never read: a sync refuses it with nothing committed, a run is refused, and
// status says it.
func TestANamedPipeInTheChartersFolderIsRefused(t *testing.T) {
	m, _ := seeded(t, base+api)
	head := m.git("rev-parse", "HEAD")
	path := filepath.Join(m.c.Dir, File)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := m.c.Sync(t.Context(), SyncOptions{})
		done <- err
	}()
	select {
	case err := <-done:
		var ce *CheckError
		if !errors.As(err, &ce) {
			t.Fatalf("a sync over a named pipe: %v", err)
		}
		wantErr(t, err, File+" is not a regular file", "Nothing was committed")
	case <-time.After(time.Minute):
		t.Fatal("the sync is still reading the named pipe after a minute")
	}
	_, err := m.c.OpenForRun(t.Context())
	wantErr(t, err, "has uncommitted changes ("+File+")", "no run is started")
	if st := m.c.Status(t.Context()); !strings.Contains(strings.Join(st.Problems, "\n"), "on disk: "+File+" is not a regular file") {
		t.Errorf("status: %q", st.Problems)
	}
	if got := m.git("rev-parse", "HEAD"); got != head {
		t.Errorf("the clone moved to %s", got)
	}
}

// Every open, a run's too, is refused on a machine whose config is there and
// does not load: the floor would leave its other projects out.
func TestAMachineConfigThatDoesNotLoadRefusesEveryOpen(t *testing.T) {
	m, _ := seeded(t, base+api)
	if err := os.WriteFile(m.p.Config(), []byte("this is not TOML = = =\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for what, open := range map[string]func() (*Charter, error){
		"an open":         func() (*Charter, error) { return m.c.Open(t.Context()) },
		"an open for run": func() (*Charter, error) { return m.c.OpenForRun(t.Context()) },
	} {
		_, err := open()
		var ce *CheckError
		if !errors.As(err, &ce) || !strings.Contains(err.Error(), "the Architect's files cannot be rendered on this machine: the machine's projects, for the floor: ") {
			t.Errorf("%s on a machine whose config does not load: %v", what, err)
		}
	}
}

// The lookup of a Builder in every charter refuses a name no project has,
// one two projects have, and any lookup where one project's charter does not
// open, whichever side of the one that holds the name it sorts on; given the
// project, only that charter is opened.
func TestBuilderForInEveryCharterRefusesWhereOneDoesNotOpen(t *testing.T) {
	testutil.RequireGit(t)
	p := config.Paths{Root: t.TempDir()}
	hall := testutil.CharterBuilder("hall", "git@example.invalid:town/hall.git", "go")
	testutil.Charter(t, p.Charter("town"), base+api+hall)
	testutil.Charter(t, p.Charter("shop"), testutil.CharterHead("sh")+testutil.CharterBuilder("api", "git@example.invalid:shop/api.git", "go"))
	for _, broken := range []string{"aaa", "zzz"} {
		testutil.Charter(t, p.Charter(broken), base+"polcy = \"go\"\n")
	}
	cfg := func(projects ...string) *config.Config {
		cfg := config.Default()
		for _, name := range projects {
			cfg.Projects[name] = config.Project{}
		}
		return cfg
	}
	if _, b, err := BuilderFor(t.Context(), p, cfg("town", "shop"), "", "hall"); err != nil || b.Remote != "git@example.invalid:town/hall.git" {
		t.Fatalf("the control, a name one project has: %+v, %v", b, err)
	}
	for name, c := range map[string]struct {
		projects        []string
		project, wanted string
		want            string
	}{
		"a name no project has":               {[]string{"town", "shop"}, "", "web", `builder "web" is not registered in any project`},
		"a name two projects have":            {[]string{"town", "shop"}, "", "api", `builder "api" is registered in several projects (shop, town); pass --project`},
		"a charter that does not open, after": {[]string{"town", "zzz"}, "", "hall", `looking for builder "hall" in every project: the charter of project zzz does not check`},
		"a charter that does not open, first": {[]string{"aaa", "town"}, "", "hall", `looking for builder "hall" in every project: the charter of project aaa does not check`},
		"a name no project has, one broken":   {[]string{"town", "zzz"}, "", "web", `looking for builder "web" in every project: the charter of project zzz does not check`},
	} {
		_, _, err := BuilderFor(t.Context(), p, cfg(c.projects...), c.project, c.wanted)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q, got %v", name, c.want, err)
		}
	}
	if ch, _, err := BuilderFor(t.Context(), p, cfg("town", "zzz"), "town", "hall"); err != nil || ch.Project != "town" {
		t.Errorf("given the project, beside one that does not open: %v", err)
	}
}

// fill writes files into the clone's folder, under extra/, until the folder
// holds n files.
func (m *machine) fill(n int) {
	m.t.Helper()
	for i := 2; i < n; i++ {
		m.write(fmt.Sprintf("extra/%04d.txt", i), "x\n")
	}
}

// A charter folder of 1,001 files is refused at the open, at sync, and at
// apply, and one of 1,000 is looked at whole.
func TestACharterFolderOfMoreThanAThousandFilesIsRefused(t *testing.T) {
	m, _ := seeded(t, base+api)
	if n := len(strings.Fields(m.git("ls-files"))); n != 2 {
		t.Fatalf("the setup: the commit holds %d files, want 2", n)
	}
	m.draft(File, base+api+"# drafted\n")
	m.fill(1000)
	ch := m.open()
	if len(ch.Uncommitted) != 998 {
		t.Errorf("a folder of 1,000 files: %d uncommitted", len(ch.Uncommitted))
	}
	var ce *CheckError
	if _, err := m.c.Sync(t.Context(), SyncOptions{}); !errors.As(err, &ce) {
		t.Errorf("a sync of 1,000 files: %v", err)
	}
	_, err, _ := m.apply("yes\n", true)
	wantErr(t, err, "has uncommitted changes")

	m.write("extra/1000.txt", "x\n")
	_, err = m.c.Open(t.Context())
	wantErr(t, err, "holds more than 1000 files")
	_, err = m.c.Sync(t.Context(), SyncOptions{})
	wantErr(t, err, "holds more than 1000 files")
	_, err, _ = m.apply("yes\n", true)
	wantErr(t, err, "holds more than 1000 files")
}

// sized is a charter.toml of n bytes that checks: base+api, and a comment
// that fills it out.
func sized(n int) string {
	text := base + api
	return text + "# " + strings.Repeat("x", n-len(text)-3) + "\n"
}

// A file saasy reads of 1 MiB is read, and one byte more is refused: on disk,
// by a sync, and in a commit, by the open.
func TestAFileOfMoreThanOneMebibyteIsRefused(t *testing.T) {
	m, _ := seeded(t, base+api)
	m.write(File, sized(1048576))
	res, err := m.c.Sync(t.Context(), SyncOptions{})
	if err != nil || !res.Committed {
		t.Fatalf("a sync of a charter.toml of 1 MiB: %+v, %v", res, err)
	}
	if ch := m.open(); len(ch.Builders) != 1 {
		t.Errorf("the commit of 1 MiB: %v", ch.Builders.Names())
	}
	head := m.git("rev-parse", "HEAD")
	m.write(File, sized(1048577))
	_, err = m.c.Sync(t.Context(), SyncOptions{})
	var ce *CheckError
	if !errors.As(err, &ce) || m.git("rev-parse", "HEAD") != head {
		t.Fatalf("a sync of one byte more: %v", err)
	}
	wantErr(t, err, File+": ", "1048576")
	m.commit("one byte more")
	_, err = m.c.Open(t.Context())
	wantErr(t, err, "is 1048577 bytes, over the 1048576 allowed")
}

// A draft's file of 1 MiB is applied, and one byte more is refused by apply,
// which reads it, with nothing changed: origin, the clone, its folder, and
// the draft as they were.
func TestADraftsFileOfMoreThanOneMebibyteIsRefused(t *testing.T) {
	m, remote := seeded(t, base+api)
	m.draft(File, sized(1048577))
	was := m.state(remote)
	_, err, _ := m.apply("yes\n", true)
	wantErr(t, err, "the draft at ", File+": it is 1048577 bytes, over the 1048576 allowed", "Nothing was changed")
	if now := m.state(remote); now != was {
		t.Errorf("the refusal changed something:\nwas %.300s\nnow %.300s", was, now)
	}
	m.draft(File, sized(1048576))
	res, err, _ := m.apply("yes\n", true)
	if err != nil || !res.Pushed || strings.Join(res.Applied, ",") != File {
		t.Fatalf("a draft's file of 1 MiB: %+v, %v", res, err)
	}
	if got := readFile(t, filepath.Join(m.c.Dir, File)); len(got) != 1048576 {
		t.Errorf("the folder's %s is %d bytes, want 1048576", File, len(got))
	}
}

// The charter's fetch and its push are each bounded at two minutes, and the
// lock's wait is two minutes, which an open waits out
// (TestTheOpenForARunHoldsTheLockAndRefusesAMovedClone). A remote that does
// not answer, a stand-in git that waits on the call (gitStandIn), is given up
// on at the bound, here shortened: a sync whose fetch does not finish commits
// nothing, and one whose push does not finish keeps its commit and says why.
func TestTheChartersFetchPushAndLockAreBoundedAtTwoMinutes(t *testing.T) {
	if lockWait != 2*time.Minute {
		t.Errorf("the lock's wait is %s, want 2m0s", lockWait)
	}
	if m := newMachine(t, ""); m.c.repo.Timeout != 2*time.Minute {
		t.Errorf("a charter's fetch and push are bounded at %s, want 2m0s", m.c.repo.Timeout)
	}
	// Shortened before the clone is made: At takes the bound into it.
	was := syncTimeout
	syncTimeout = time.Second
	t.Cleanup(func() { syncTimeout = was })
	m, remote := seeded(t, base+api)
	waitOn := filepath.Join(t.TempDir(), "wait-on")
	gitStandIn(t, "case \" $* \" in\n*\" $(cat '"+waitOn+"') \"*) exec sleep 600 ;;\nesac")
	head := m.git("rev-parse", "HEAD")
	m.write(File, base+api+web)

	// The test's own deadline, well past the bound, ends a call the bound
	// does not.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := os.WriteFile(waitOn, []byte("fetch"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := m.c.Sync(ctx, SyncOptions{})
	wantErr(t, err, "nothing was committed", "git fetch did not finish in 1s")
	if got := m.git("rev-parse", "HEAD"); got != head {
		t.Errorf("a sync whose fetch did not finish committed %s", got)
	}

	if err := os.WriteFile(waitOn, []byte("push"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := m.c.Sync(ctx, SyncOptions{})
	if err != nil || !res.Committed || res.Pushed || !strings.Contains(res.PushWarning, "git push did not finish in 1s") {
		t.Errorf("a sync whose push did not finish: %+v, %v", res, err)
	}
	if got := testutil.GitOut(t, remote, "rev-parse", "main"); got != head {
		t.Errorf("origin moved to %s", got)
	}
}

// One charter commit whose preset is judged against this machine's home and
// root checks on one config root and is refused on another: the preset reads
// the second machine's config root, a folder like any other on the first.
func TestTheCheckIsThisMachines(t *testing.T) {
	one, remote := seeded(t, base+api)
	two := newMachine(t, remote)
	one.write("templates/presets/own.toml", "name = \"own\"\nread_paths = [\""+two.p.Root+"\"]\n")
	one.write(File, base+testutil.CharterBuilder("api", "git@example.invalid:town/api.git", "own"))
	res, err := one.c.Sync(t.Context(), SyncOptions{})
	if err != nil || !res.Pushed {
		t.Fatalf("the first machine's sync: %+v, %v", res, err)
	}
	two.join()
	if ch := one.open(); ch.Commit != res.Commit {
		t.Errorf("the first machine reads %s, want %s", ch.Commit, res.Commit)
	}
	_, err = two.c.Open(t.Context())
	var ce *CheckError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "the config root") || !strings.Contains(err.Error(), "(its commit "+res.Commit[:10]+")") {
		t.Errorf("the second machine opens the same commit: %v", err)
	}
}
