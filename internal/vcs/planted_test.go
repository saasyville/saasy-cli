//go:build integration

package vcs

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// planted is what a builder could leave in its clone to get code run by the
// next git command there. Each vector writes its own marker file. Every
// vector planted here is shown live by a control test below; a plant that
// no control fires proves nothing by staying silent, so there are none.
type planted struct {
	markers string
	bin     string
}

func newPlanted(t *testing.T) planted {
	t.Helper()
	return planted{markers: t.TempDir(), bin: t.TempDir()}
}

// plantedHooks are the hooks the controls fire: post-index-change on a
// status that refreshes the index, the rest on a push into the clone.
var plantedHooks = []string{"post-index-change", "pre-receive", "update", "post-receive", "post-update", "reference-transaction"}

// script writes an executable that drops the vector's marker. With echo it
// then copies stdin to stdout, as a clean filter must; without, it exits 1
// at once, for a transport helper that git would otherwise wait on.
func (p planted) script(t *testing.T, dir, name, vector string, echo bool) string {
	t.Helper()
	body := "#!/bin/sh\n: > '" + filepath.Join(p.markers, vector) + "'\n"
	if echo {
		body += "cat 2>/dev/null\nexit 0\n"
	} else {
		body += "exit 1\n"
	}
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// fired lists the vectors that ran, sorted.
func (p planted) fired(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(p.markers)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

// clear forgets what fired, so the next call is judged on its own.
func (p planted) clear(t *testing.T) {
	t.Helper()
	for _, name := range p.fired(t) {
		if err := os.Remove(filepath.Join(p.markers, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func has(fired []string, vector string) bool {
	for _, name := range fired {
		if name == vector {
			return true
		}
	}
	return false
}

// staleStamps is how far back the next age() call dates a file.
var staleStamps = 0

// age gives a file a timestamp git has not seen, which is all it takes for
// git to read the file again, through its clean filter. Same content and
// size: a size change would be called modified without a read.
func age(t *testing.T, path string) {
	t.Helper()
	staleStamps++
	past := time.Now().Add(-time.Duration(staleStamps) * 24 * time.Hour)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
}

// plantGitFolder writes hooks and a hostile config into the clone's git
// folder with plain file writes, the way a session would, after all fixture
// git commands have run: every hook the controls fire, a file monitor, an
// alternate-refs command, and a clean filter named evil.
func plantGitFolder(t *testing.T, clone string) planted {
	t.Helper()
	p := newPlanted(t)
	gitDir := filepath.Join(clone, ".git")
	for _, h := range plantedHooks {
		p.script(t, filepath.Join(gitDir, "hooks"), h, "hook-"+h, true)
	}
	appendFile(t, filepath.Join(gitDir, "config"), "\n[core]\n"+
		"\tfsmonitor = "+p.script(t, p.bin, "fsmonitor", "fsmonitor", true)+"\n"+
		"\talternateRefsCommand = "+p.script(t, p.bin, "altrefs", "altrefs", true)+"\n"+
		"[filter \"evil\"]\n"+
		"\tclean = "+p.script(t, p.bin, "clean", "filter-clean", true)+"\n")
	return p
}

// plant is plantGitFolder plus a nested repository with plants of its own,
// for a clone whose committed work holds one as a gitlink.
func plant(t *testing.T, clone string) planted {
	t.Helper()
	p := plantGitFolder(t, clone)

	// A nested repository committed as a gitlink, with its own fsmonitor
	// and filter: a status that entered it would run git inside it.
	nested := filepath.Join(clone, "nested")
	appendFile(t, filepath.Join(nested, ".git", "config"), "\n[core]\n"+
		"\tfsmonitor = "+p.script(t, p.bin, "nested-fsmonitor", "nested-fsmonitor", true)+"\n"+
		"[filter \"evil\"]\n"+
		"\tclean = "+p.script(t, p.bin, "nested-clean", "nested-filter-clean", true)+"\n")
	age(t, filepath.Join(nested, "inner.txt"))
	return p
}

// plantedFixture is a finished, clean ticket branch in a clone that is then
// planted. The committed work is what makes the plant reachable: an
// attributes file that routes every file through the "evil" filter, and a
// nested repository added as a gitlink.
func plantedFixture(t *testing.T) (f fixture, br Branch, tip string, p planted) {
	t.Helper()
	f = newFixture(t)
	br = f.branch(t)
	write(t, filepath.Join(f.repo.Clone, ".gitattributes"), "* filter=evil\n")
	testutil.Git(t, f.repo.Clone, "add", ".gitattributes")
	nested := filepath.Join(f.repo.Clone, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, nested, "init", "-q", "-b", "main")
	write(t, filepath.Join(nested, ".gitattributes"), "* filter=evil\n")
	write(t, filepath.Join(nested, "inner.txt"), "inner\n")
	testutil.Git(t, nested, "add", ".gitattributes", "inner.txt")
	testutil.Git(t, nested, "commit", "-q", "-m", "inner")
	testutil.Git(t, f.repo.Clone, "-c", "advice.addEmbeddedRepo=false", "add", "nested")
	tip = f.builderCommit(t, "work.txt", "do the work", trailer(fixtureTicket))
	// A push into the clone (TestPushingIntoACloneRunsItsHooks) starts
	// receive-pack there, which reads the clone's own config alone.
	testutil.NoHousekeeping(t, f.repo.Clone)

	p = plant(t, f.repo.Clone)
	if fired := p.fired(t); len(fired) != 0 {
		t.Fatalf("fixture: markers before the test ran anything: %v", fired)
	}
	return f, br, tip, p
}

// runInside runs git the unhardened way, with the clone as its repository,
// starting from no markers, and with housekeeping off as every test's git.
func runInside(t *testing.T, p planted, clone string, env []string, args []string) ([]byte, error) {
	t.Helper()
	p.clear(t)
	cmd := exec.Command("git", append([]string{"-C", clone, "-c", "gc.auto=0", "-c", "maintenance.auto=false"}, args...)...)
	cmd.Env = append(append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull), env...)
	return cmd.CombinedOutput()
}

// gitInside runs git inside the clone and reports which planted vectors
// fired for that one call. The command itself should succeed.
func gitInside(t *testing.T, p planted, clone string, env []string, args ...string) []string {
	t.Helper()
	if out, err := runInside(t, p, clone, env, args); err != nil {
		t.Errorf("git %s inside the planted clone failed, which this control does not expect: %v\n%s", strings.Join(args, " "), err, out)
	}
	return p.fired(t)
}

// gitInsideFailing is gitInside for a command that must fail. It logs why,
// so the git error printed under it is not read as the test failing.
func gitInsideFailing(t *testing.T, p planted, clone, why string, env []string, args ...string) []string {
	t.Helper()
	out, err := runInside(t, p, clone, env, args)
	if err == nil {
		t.Errorf("git %s inside the planted clone succeeded; it was expected to fail (%s)", strings.Join(args, " "), why)
	}
	t.Logf("expected to fail (%s): git %s inside the planted clone: %v\n%s", why, strings.Join(args, " "), err, out)
	return p.fired(t)
}

// A malicious .git/config or hook in the builder's clone does not execute
// during Collect. The clone's nested repository refuses the collect before any
// git runs, nothing fired; with the nested repository's folder gone, the
// clone's own plants are collected past as before.
func TestCollectRunsNothingPlantedInTheClone(t *testing.T) {
	f, br, tip, p := plantedFixture(t)

	if _, err := f.repo.Collect(t.Context(), br); !errors.Is(err, ErrGitFolder) || !strings.Contains(err.Error(), "it holds `nested/.git`") {
		t.Fatalf("Collect of a clone holding a nested repository: %v", err)
	}
	if fired := p.fired(t); len(fired) != 0 {
		t.Fatalf("Collect ran code planted in the builder's clone: %v", fired)
	}
	// Past gitFolderHeld, the collect's status (cloneChanges) over the clone
	// with its nested repository in place, every file to be read again, runs
	// nothing of either.
	fetch := f.repo.checkout(local)
	fetch.config = append(fetch.config, housekeepingOff...)
	if _, err := fetch.run(t.Context(), "fetch", "--quiet", "--no-write-fetch-head", f.repo.Clone, "+refs/heads/"+br.Name+":"+incomingRef+br.Name); err != nil {
		t.Fatal(err)
	}
	age(t, filepath.Join(f.repo.Clone, "work.txt"))
	age(t, filepath.Join(f.repo.Clone, "nested", "inner.txt"))
	if _, err := f.repo.cloneChanges(t.Context(), tip); err != nil {
		t.Fatalf("the collect's status over the clone: %v", err)
	}
	if fired := p.fired(t); len(fired) != 0 {
		t.Fatalf("the collect's status ran code planted in the clone or its nested repository: %v", fired)
	}
	if err := os.RemoveAll(filepath.Join(f.repo.Clone, "nested")); err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if got.Tip != tip {
		t.Errorf("Collect tip = %s, want the builder's commit %s", got.Tip, tip)
	}
	if fired := p.fired(t); len(fired) != 0 {
		t.Fatalf("Collect ran code planted in the builder's clone: %v", fired)
	}

	// The next run removes the planted clone and makes its own; nothing
	// planted runs or survives.
	old := f.nextRun(t)
	if _, err := f.repo.Branch(t.Context(), otherTicket, "next ticket"); err != nil {
		t.Fatalf("Branch after a planted clone: %v", err)
	}
	if fired := p.fired(t); len(fired) != 0 {
		t.Fatalf("Branch ran code planted in the builder's clone: %v", fired)
	}
	if exists(old) {
		t.Error("the planted clone must be removed when the next run starts")
	}
	if exists(filepath.Join(f.repo.Clone, ".git", "hooks", "pre-receive")) || exists(filepath.Join(f.repo.Clone, "nested")) {
		t.Error("nothing planted may survive into the next ticket's clone")
	}
}

// The control for the test above: the same plant fires when git runs inside
// the clone, so an absent marker there means something. It also shows why
// the two pinned flags are not the defence: with hooks and fsmonitor off, a
// status inside the clone still runs the clone's filters.
func TestPlantedCloneIsLiveWhenGitRunsInside(t *testing.T) {
	f, _, _, p := plantedFixture(t)
	work := filepath.Join(f.repo.Clone, "work.txt")
	inner := filepath.Join(f.repo.Clone, "nested", "inner.txt")

	// Each call starts from files git must read again, as every file is
	// after Collect's read-tree into a fresh index, and from no markers.
	age(t, work)
	age(t, inner)
	pinned := gitInside(t, p, f.repo.Clone, nil, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "status", "--porcelain")
	t.Logf("fired inside the clone with hooks and fsmonitor pinned off: %v", pinned)
	if want := []string{"filter-clean", "nested-filter-clean"}; strings.Join(pinned, " ") != strings.Join(want, " ") {
		t.Errorf("with hooks and fsmonitor pinned off, want exactly the filters %v to run, fired: %v", want, pinned)
	}

	age(t, work)
	age(t, inner)
	plain := gitInside(t, p, f.repo.Clone, nil, "status", "--porcelain")
	t.Logf("fired inside the clone with nothing pinned: %v", plain)
	for _, vector := range []string{"fsmonitor", "nested-fsmonitor", "hook-post-index-change", "filter-clean", "nested-filter-clean"} {
		if !has(plain, vector) {
			t.Errorf("the planted %s did not fire for a plain git status in the clone; the plant is not live, so the Collect test proves less than it claims (fired: %v)", vector, plain)
		}
	}
}

// The control for BuilderRepo's rule that no daemon git runs the clone's code:
// the one way to create a branch in an existing clone from outside is a push,
// and a push runs the clone's hooks with the daemon's environment, whatever
// flags the daemon's side was given. This is why Branch rebuilds the clone
// instead.
func TestPushingIntoACloneRunsItsHooks(t *testing.T) {
	f, br, _, p := plantedFixture(t)

	_, err := f.repo.checkout(local).run(t.Context(), "push", "--quiet", f.repo.Clone, br.Base+":refs/heads/agent/api/"+otherTicket+"-next")
	fired := p.fired(t)
	t.Logf("daemon-style push into the planted clone: err=%v, fired=%v", err, fired)
	for _, vector := range []string{"hook-pre-receive", "hook-update", "hook-post-receive", "hook-post-update", "hook-reference-transaction", "altrefs"} {
		if !has(fired, vector) {
			t.Errorf("a hardened push into the planted clone did not run its %s; if git now keeps receive-pack from running it, the clone rebuilt rather than pushed into needs another look (fired: %v)", vector, fired)
		}
	}
}

// promisorFixture is a clone that claims to be a partial clone of a
// promisor remote whose URL is a command (the ext:: transport), with one
// object of the ticket branch deleted so that git has a reason to ask the
// promisor for it. This is CVE-2024-32465: before git 2.45.1, upload-pack
// serving such a repository ran the command.
func promisorFixture(t *testing.T) (f fixture, br Branch, missing string, p planted) {
	t.Helper()
	f = newFixture(t)
	br = f.branch(t)
	f.builderCommit(t, "work.txt", "do the work", trailer(fixtureTicket))
	missing = testutil.GitOut(t, f.repo.Clone, "rev-parse", "--verify", "HEAD:work.txt")

	p = newPlanted(t)
	gitDir := filepath.Join(f.repo.Clone, ".git")
	appendFile(t, filepath.Join(gitDir, "config"), "\n[core]\n\trepositoryformatversion = 1\n"+
		"[extensions]\n\tpartialClone = evil\n"+
		"[remote \"evil\"]\n"+
		"\turl = ext::"+p.script(t, p.bin, "promisor", "promisor-ext", false)+"\n"+
		"\tpromisor = true\n"+
		"\tpartialclonefilter = blob:none\n"+
		"[protocol \"ext\"]\n\tallow = always\n")
	if err := os.Remove(filepath.Join(gitDir, "objects", missing[:2], missing[2:])); err != nil {
		t.Fatalf("fixture: removing the loose object of work.txt: %v", err)
	}
	return f, br, missing, p
}

// Collect fetches from the clone, and must not let the clone's upload-pack
// fetch the missing object from the planted promisor. The fetch fails, as
// it should for a branch with an object missing; nothing runs.
func TestCollectDoesNotFetchFromAPlantedPromisor(t *testing.T) {
	f, br, _, p := promisorFixture(t)

	_, err := f.repo.Collect(t.Context(), br)

	if fired := p.fired(t); len(fired) != 0 {
		t.Fatalf("Collect let the clone run its promisor command: %v (err: %v)", fired, err)
	}
	if err == nil {
		t.Fatal("Collect accepted a branch with a missing object")
	}
	if hasRef(f.repo.Checkout, verifiedRef+br.Name) {
		t.Error("a branch that could not be fetched whole must not be marked verified")
	}
}

// The control for the test above, in three steps: the promisor command runs
// when git inside the clone needs the object; GIT_NO_LAZY_FETCH, which
// gitEnv sets on every daemon call, stops it; and an upload-pack serving
// the clone to a plain fetch does not run it either, which is the git
// 2.45.1 behaviour minGit insists on.
func TestPlantedPromisorIsLiveWhenGitRunsInside(t *testing.T) {
	f, br, missing, p := promisorFixture(t)

	inside := gitInsideFailing(t, p, f.repo.Clone, "git asks the planted promisor for the object, and the plant answers nothing",
		nil, "cat-file", "-p", missing)
	t.Logf("the first, fired when git inside the clone needed the missing object: %v", inside)
	if !has(inside, "promisor-ext") {
		t.Fatalf("the planted promisor did not run when git inside the clone needed the object; the plant is not live, so the Collect test proves nothing (fired: %v)", inside)
	}

	guarded := gitInsideFailing(t, p, f.repo.Clone, "lazy fetching is off, so the object is simply missing",
		[]string{"GIT_NO_LAZY_FETCH=1"}, "cat-file", "-p", missing)
	t.Logf("the second, fired with GIT_NO_LAZY_FETCH=1: %v", guarded)
	if len(guarded) != 0 {
		t.Errorf("GIT_NO_LAZY_FETCH=1 should stop the lazy fetch, fired: %v", guarded)
	}

	p.clear(t)
	scratch := filepath.Join(t.TempDir(), "scratch")
	testutil.Git(t, t.TempDir(), "init", "-q", "-b", "main", scratch)
	fetch := exec.Command("git", "-C", scratch, "-c", "gc.auto=0", "-c", "maintenance.auto=false", "fetch", "--quiet", f.repo.Clone, "refs/heads/"+br.Name)
	fetch.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, err := fetch.CombinedOutput()
	if err == nil {
		t.Error("a plain fetch of a branch with a missing object succeeded; it was expected to fail")
	}
	t.Logf("expected to fail (the clone's upload-pack refuses the lazy fetch, so it cannot send the object): plain fetch from the planted clone, without GIT_NO_LAZY_FETCH: %v\n%s", err, out)
	served := p.fired(t)
	t.Logf("the third, fired when the clone's upload-pack served a plain fetch: %v", served)
	if len(served) != 0 {
		t.Errorf("upload-pack ran the planted promisor for a plain fetch: %v; this git does not have the 2.45.1 fix that minGit assumes", served)
	}
}
