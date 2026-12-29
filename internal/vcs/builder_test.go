//go:build integration

package vcs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

const (
	fixtureTicket = "ex-3f9a1c2"
	otherTicket   = "ex-0000001"
)

// fixture is a bare remote with one commit on main, a seed clone to move
// the remote with, and a BuilderRepo whose checkout and clone do not exist
// yet. The repo is shared by every copy of the fixture, so a run that moves
// its clone path is seen by all of them.
type fixture struct {
	repo   *BuilderRepo
	remote string
	seed   string
}

// runClone is the clone path of a builder's n-th run under root: a folder
// named for a run's ID inside the builder's own.
func runClone(root, builder string, n int) string {
	return filepath.Join(root, "builders", builder, fmt.Sprintf("00000000-0000-4000-8000-%012d", n))
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	seed := testutil.CloneOf(t, remote)
	write(t, filepath.Join(seed, "README.md"), "fixture\n")
	testutil.Git(t, seed, "add", "README.md")
	testutil.Git(t, seed, "commit", "-q", "-m", "first")
	testutil.Git(t, seed, "push", "-q", "origin", "main")
	root := t.TempDir()
	return fixture{
		remote: remote,
		seed:   seed,
		repo: &BuilderRepo{
			Builder:  "api",
			Remote:   remote,
			Checkout: filepath.Join(root, "checkouts", "api"),
			Clone:    runClone(root, "api", 1),
		},
	}
}

// nextRun moves the fixture to the builder's next run: a clone path no run
// has used. It returns the path of the run before.
func (f fixture) nextRun(t *testing.T) (previous string) {
	t.Helper()
	previous = f.repo.Clone
	var n int
	if _, err := fmt.Sscanf(filepath.Base(previous), "00000000-0000-4000-8000-%012d", &n); err != nil {
		t.Fatalf("fixture: %s is not a run's clone path: %v", previous, err)
	}
	f.repo.Clone = runClone(filepath.Dir(filepath.Dir(filepath.Dir(previous))), f.repo.Builder, n+1)
	return previous
}

// advanceRemote adds a commit to origin's main and returns it.
func (f fixture) advanceRemote(t *testing.T, file string) string {
	t.Helper()
	write(t, filepath.Join(f.seed, file), file+"\n")
	testutil.Git(t, f.seed, "add", file)
	testutil.Git(t, f.seed, "commit", "-q", "-m", "add "+file)
	testutil.Git(t, f.seed, "push", "-q", "origin", "main")
	return rev(t, f.seed, "HEAD")
}

// branch starts the fixture ticket and returns its branch. A second call is
// the builder's next run, with a clone path of its own.
func (f fixture) branch(t *testing.T) Branch {
	t.Helper()
	if exists(f.repo.Clone) {
		f.nextRun(t)
	}
	br, err := f.repo.Branch(t.Context(), fixtureTicket, "Add a thing")
	if err != nil {
		t.Fatalf("Branch: %v", err)
	}
	return br
}

// builderCommit plays the builder: one file committed in the clone with the
// given message paragraphs.
func (f fixture) builderCommit(t *testing.T, file string, paragraphs ...string) string {
	t.Helper()
	write(t, filepath.Join(f.repo.Clone, file), file+"\n")
	testutil.Git(t, f.repo.Clone, "add", file)
	args := []string{"commit", "-q"}
	for _, p := range paragraphs {
		args = append(args, "-m", p)
	}
	testutil.Git(t, f.repo.Clone, args...)
	return rev(t, f.repo.Clone, "HEAD")
}

// leftovers lists what the builder's folder holds besides the current run's
// clone: an earlier run's clone, a staging folder. None may outlive a
// provision.
func (f fixture) leftovers(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(f.repo.Clone))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if e.Name() != filepath.Base(f.repo.Clone) {
			names = append(names, e.Name())
		}
	}
	return names
}

func trailer(ticket string) string { return TicketTrailer + ": " + ticket }

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func rev(t *testing.T, dir, name string) string {
	t.Helper()
	return testutil.GitOut(t, dir, "rev-parse", "--verify", name+"^{commit}")
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func hasRef(dir, ref string) bool {
	return exec.Command("git", "-C", dir, "rev-parse", "--verify", "--quiet", ref).Run() == nil
}

func TestEnsureCheckoutClonesFetchesAndDetaches(t *testing.T) {
	f := newFixture(t)
	if err := f.repo.EnsureCheckout(t.Context()); err != nil {
		t.Fatalf("EnsureCheckout: %v", err)
	}
	if out, err := exec.Command("git", "-C", f.repo.Checkout, "symbolic-ref", "-q", "HEAD").Output(); err == nil {
		t.Errorf("the daemon checkout must sit on a detached HEAD, got %q", out)
	}
	if !exists(filepath.Join(f.repo.Checkout, "README.md")) {
		t.Error("the daemon checkout should have a populated work tree")
	}

	want := f.advanceRemote(t, "second.txt")
	if err := f.repo.EnsureCheckout(t.Context()); err != nil {
		t.Fatalf("EnsureCheckout on an existing checkout: %v", err)
	}
	if got := rev(t, f.repo.Checkout, "refs/remotes/origin/main"); got != want {
		t.Errorf("origin/main = %s after a second EnsureCheckout, want the new remote commit %s", got, want)
	}

	other := *f.repo
	other.Remote = testutil.BareRemote(t)
	err := other.EnsureCheckout(t.Context())
	if err == nil || !strings.Contains(err.Error(), "tracks") {
		t.Errorf("a checkout of a different remote must be refused, got %v", err)
	}
}

func TestEnsureCheckoutExplainsAnEmptyRemote(t *testing.T) {
	testutil.RequireGit(t)
	root := t.TempDir()
	r := BuilderRepo{Builder: "api", Remote: testutil.BareRemote(t), Checkout: filepath.Join(root, "checkouts", "api"), Clone: runClone(root, "api", 1)}
	err := r.EnsureCheckout(t.Context())
	if err == nil || !strings.Contains(err.Error(), "first commit on main") {
		t.Fatalf("want the missing base branch explained, got %v", err)
	}
}

func TestFreshCloneAlwaysStartsOverOnMain(t *testing.T) {
	f := newFixture(t)
	if err := f.repo.FreshClone(t.Context()); err != nil {
		t.Fatalf("FreshClone: %v", err)
	}
	if got := testutil.GitOut(t, f.repo.Clone, "symbolic-ref", "HEAD"); got != "refs/heads/main" {
		t.Errorf("a clone with no ticket sits on main, got %s", got)
	}

	// The last session's leftovers, committed or not, and a remote that moved on.
	write(t, filepath.Join(f.repo.Clone, "wip.txt"), "left by the last session\n")
	f.builderCommit(t, "stray.txt", "left on the clone's local main")
	want := f.advanceRemote(t, "second.txt")

	// The same path again is refused: a clone is made once.
	if err := f.repo.FreshClone(t.Context()); err == nil || !strings.Contains(err.Error(), "already there") {
		t.Fatalf("a second clone at a path a run has used must be refused, got %v", err)
	}
	previous := f.nextRun(t)
	if err := f.repo.FreshClone(t.Context()); err != nil {
		t.Fatalf("FreshClone for the next run: %v", err)
	}
	if exists(previous) {
		t.Error("the clone of the run before must be removed when the next run starts")
	}
	if exists(filepath.Join(f.repo.Clone, "wip.txt")) || exists(filepath.Join(f.repo.Clone, "stray.txt")) {
		t.Error("FreshClone must not carry anything over from the previous clone")
	}
	if got := rev(t, f.repo.Clone, "HEAD"); got != want {
		t.Errorf("the fresh clone is at %s, want origin/main %s", got, want)
	}
	if got := testutil.GitOut(t, f.repo.Clone, "symbolic-ref", "HEAD"); got != "refs/heads/main" {
		t.Errorf("the fresh clone sits on main, got %s", got)
	}
}

// Branch uses origin/main even when the clone's local main points elsewhere.
func TestBranchUsesOriginMainNotLocalMain(t *testing.T) {
	f := newFixture(t)
	if err := f.repo.FreshClone(t.Context()); err != nil {
		t.Fatalf("FreshClone: %v", err)
	}
	// The builder's local main wanders off, and so does the daemon checkout's.
	stray := f.builderCommit(t, "stray.txt", "builder commit on its local main")
	testutil.Git(t, f.repo.Checkout, "fetch", "-q", f.repo.Clone, "+refs/heads/main:refs/heads/main")
	if got := rev(t, f.repo.Checkout, "refs/heads/main"); got != stray {
		t.Fatalf("fixture: checkout main = %s, want the stray commit %s", got, stray)
	}
	want := f.advanceRemote(t, "second.txt")

	br := f.branch(t)

	// The prefetch runs in the daemon checkout: its files are the base's.
	if !exists(filepath.Join(f.repo.Checkout, "second.txt")) || exists(filepath.Join(f.repo.Checkout, "stray.txt")) {
		t.Error("the daemon checkout's work tree should be at the base commit after Branch")
	}
	if br.Base != want {
		t.Errorf("Branch base = %s, want origin/main %s", br.Base, want)
	}
	if br.Name != "agent/api/"+fixtureTicket+"-add-a-thing" || br.Ticket != fixtureTicket {
		t.Errorf("Branch = %+v", br)
	}
	if got := testutil.GitOut(t, f.repo.Clone, "symbolic-ref", "HEAD"); got != "refs/heads/"+br.Name {
		t.Errorf("the clone is on %s, want the ticket branch", got)
	}
	if got := rev(t, f.repo.Clone, "HEAD"); got != want {
		t.Errorf("the ticket branch starts at %s, want origin/main %s", got, want)
	}
	if got := rev(t, f.repo.Clone, "refs/remotes/origin/main"); got != want {
		t.Errorf("the clone's origin/main = %s, want %s", got, want)
	}
	if err := exec.Command("git", "-C", f.repo.Clone, "cat-file", "-e", stray).Run(); err == nil {
		t.Error("the stray commit from the old local main must not be in the new clone")
	}
	if exists(filepath.Join(f.repo.Clone, "stray.txt")) || !exists(filepath.Join(f.repo.Clone, "second.txt")) {
		t.Error("the clone's work tree should be origin/main's")
	}
}

func TestBranchStartsOverOnTheSameTicket(t *testing.T) {
	f := newFixture(t)
	first := f.branch(t)
	f.builderCommit(t, "attempt-one.txt", "first attempt", trailer(fixtureTicket))
	collected, err := f.repo.Collect(t.Context(), first)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	newBase := f.advanceRemote(t, "second.txt")

	second := f.branch(t)

	if second.Name != first.Name || second.Base != newBase {
		t.Errorf("second Branch = %+v, want the same name on the new base %s", second, newBase)
	}
	if got := rev(t, f.repo.Clone, "HEAD"); got != newBase {
		t.Errorf("the new clone is at %s, want the new base %s", got, newBase)
	}
	if exists(filepath.Join(f.repo.Clone, "attempt-one.txt")) {
		t.Error("the first attempt's work must not carry into the new clone")
	}
	if err := f.repo.Push(t.Context(), collected); err == nil {
		t.Error("what was collected from the first attempt must not be pushable once the ticket starts over")
	}
	for _, ref := range []string{"refs/heads/" + second.Name, verifiedRef + second.Name, incomingRef + second.Name} {
		if hasRef(f.repo.Checkout, ref) {
			t.Errorf("the daemon checkout should not hold %s after Branch", ref)
		}
	}
	if left := f.leftovers(t); len(left) != 0 {
		t.Errorf("a clone swap left %v beside the clone", left)
	}
}

// A retitled ticket gets a new branch name. The pass given to the old name
// must go with it, and another ticket's pass must stay.
func TestBranchClearsATicketsRefsUnderEverySlug(t *testing.T) {
	f := newFixture(t)
	collect := func(ticket, title string) Collected {
		t.Helper()
		if exists(f.repo.Clone) {
			f.nextRun(t)
		}
		br, err := f.repo.Branch(t.Context(), ticket, title)
		if err != nil {
			t.Fatalf("Branch %s: %v", ticket, err)
		}
		f.builderCommit(t, "work-"+ticket+".txt", "work", trailer(ticket))
		c, err := f.repo.Collect(t.Context(), br)
		if err != nil {
			t.Fatalf("Collect %s: %v", ticket, err)
		}
		return c
	}
	other := collect(otherTicket, "Another ticket")
	old := collect(fixtureTicket, "First title")

	f.nextRun(t)
	renamed, err := f.repo.Branch(t.Context(), fixtureTicket, "A better title")
	if err != nil {
		t.Fatalf("Branch after the retitle: %v", err)
	}

	if renamed.Name == old.Branch.Name {
		t.Fatalf("fixture: the retitle should change the branch name, got %s twice", renamed.Name)
	}
	for _, ref := range []string{verifiedRef + old.Branch.Name, incomingRef + old.Branch.Name} {
		if hasRef(f.repo.Checkout, ref) {
			t.Errorf("%s survived the ticket starting over under a new name", ref)
		}
	}
	if err := f.repo.Push(t.Context(), old); err == nil {
		t.Error("the pass given under the old title must not be pushable")
	}
	if !hasRef(f.repo.Checkout, verifiedRef+other.Branch.Name) {
		t.Errorf("another ticket's verified ref %s must survive", other.Branch.Name)
	}
}

// A builder can leave directories it made read-only. The old clone must
// still go, and nothing may be left beside the new one.
func TestProvisionRemovesAnOldCloneWithReadOnlyDirectories(t *testing.T) {
	f := newFixture(t)
	f.branch(t)
	locked := filepath.Join(f.repo.Clone, "cache", "pkg")
	write(t, filepath.Join(locked, "mod", "file.go"), "package mod\n")
	for _, dir := range []string{filepath.Join(locked, "mod"), locked} {
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { // so a failing test still lets the temp dir be removed
		_ = filepath.WalkDir(filepath.Dir(f.repo.Clone), func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})

	old := f.nextRun(t)
	if _, err := f.repo.Branch(t.Context(), otherTicket, "next ticket"); err != nil {
		t.Fatalf("Branch after a run that left read-only directories: %v", err)
	}
	if exists(old) {
		t.Error("the clone of the run before must be removed, read-only directories and all")
	}
	if exists(filepath.Join(f.repo.Clone, "cache")) {
		t.Error("the new clone must not hold the old clone's files")
	}
	if left := f.leftovers(t); len(left) != 0 {
		t.Errorf("the old clone was not fully removed: %v", left)
	}
}

// A clone is made once, at a path no run has used. A second Branch at the
// same path is refused and the clone there is left as it was.
func TestBranchNeverMakesACloneAtAPathARunHasUsed(t *testing.T) {
	f := newFixture(t)
	first := f.branch(t)
	write(t, filepath.Join(f.repo.Clone, "wip.txt"), "the session's work\n")

	_, err := f.repo.Branch(t.Context(), otherTicket, "next ticket")

	if err == nil || !strings.Contains(err.Error(), "already there") {
		t.Fatalf("want a second clone at the same path refused, got %v", err)
	}
	if !exists(filepath.Join(f.repo.Clone, "wip.txt")) {
		t.Error("the clone that is there must be left with its files")
	}
	if got := testutil.GitOut(t, f.repo.Clone, "symbolic-ref", "HEAD"); got != "refs/heads/"+first.Name {
		t.Errorf("the clone should still be on %s, got %s", first.Name, got)
	}
}

// A clone that cannot be moved into place leaves nothing at the run's path
// and no staging folder beside it, which names the run, so that a sweep can ask
// about it.
func TestProvisionLeavesNothingWhenTheMoveFails(t *testing.T) {
	f := newFixture(t)
	t.Cleanup(func() { osRename = os.Rename })
	osRename = func(from, to string) error {
		if to == f.repo.Clone {
			if want := filepath.Join(filepath.Dir(to), stagedPrefix+filepath.Base(to)); from != want {
				t.Errorf("the clone is staged at %s, want %s", from, want)
			}
			return errors.New("injected rename failure")
		}
		return os.Rename(from, to)
	}

	_, err := f.repo.Branch(t.Context(), fixtureTicket, "Add a thing")

	if err == nil || !strings.Contains(err.Error(), "moving the new builder clone into place") {
		t.Fatalf("want the failed move reported, got %v", err)
	}
	if exists(f.repo.Clone) {
		t.Error("nothing may be at the run's path after a failed move")
	}
	entries, _ := os.ReadDir(filepath.Dir(f.repo.Clone))
	if len(entries) != 0 {
		t.Errorf("a failed move left %d entries in the builder's folder", len(entries))
	}
}

// The sweep removes earlier runs' clones and staging folders, and nothing
// else: a file that is not saasy's stops the run and stays.
func TestSweepRemovesOnlyWhatARunLeft(t *testing.T) {
	f := newFixture(t)
	f.branch(t)
	earlier := f.nextRun(t)
	folder := filepath.Dir(f.repo.Clone)
	staging := filepath.Join(folder, stagedPrefix+"killed")
	write(t, filepath.Join(staging, "half"), "left by a run killed while cloning\n")
	finder := filepath.Join(folder, finderFile)
	write(t, finder, "left by the Finder\n")
	precious := filepath.Join(folder, "notes.txt")
	write(t, precious, "not saasy's to delete\n")

	// Every name is judged before anything goes: the refusal deletes nothing,
	// whatever order the names come in.
	_, err := f.repo.Branch(t.Context(), fixtureTicket, "Add a thing")
	if err == nil || !strings.Contains(err.Error(), "neither a run's clone nor saasy's to delete") {
		t.Fatalf("want a refusal over a file that is not a run's, got %v", err)
	}
	for _, kept := range []string{precious, earlier, staging, finder} {
		if !exists(kept) {
			t.Errorf("a refused sweep must delete nothing, and %s is gone", kept)
		}
	}

	if err := os.Remove(precious); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.Branch(t.Context(), fixtureTicket, "Add a thing"); err != nil {
		t.Fatalf("Branch once the folder holds only what runs left: %v", err)
	}
	for _, gone := range []string{earlier, staging, finder} {
		if exists(gone) {
			t.Errorf("the sweep must remove %s", gone)
		}
	}

	if err := f.repo.RemoveClone(); err != nil {
		t.Fatalf("RemoveClone: %v", err)
	}
	if exists(f.repo.Clone) {
		t.Error("RemoveClone must delete the run's clone")
	}
	if err := f.repo.RemoveClone(); err != nil {
		t.Errorf("RemoveClone on a clone that is gone: %v", err)
	}
}

// The run command fetches the base, checks and prefetches at that commit,
// and then makes the clone at the same commit: BranchAt fetches nothing, so
// origin moving in between changes nothing about the run.
func TestBranchAtMakesTheCloneAtTheCommitThatWasChecked(t *testing.T) {
	f := newFixture(t)
	base, err := f.repo.Base(t.Context())
	if err != nil || base != rev(t, f.seed, "HEAD") {
		t.Fatalf("Base = %s, %v; want origin's main", base, err)
	}
	moved := f.advanceRemote(t, "later.txt")

	at, err := f.repo.BranchAt(t.Context(), fixtureTicket, "Add a thing", base)
	if err != nil || at.Base != base || at.Name != "agent/api/"+fixtureTicket+"-add-a-thing" {
		t.Fatalf("BranchAt = %+v, %v; want the clone at %s", at, err, base)
	}
	if got := rev(t, f.repo.Clone, "HEAD"); got != base || exists(filepath.Join(f.repo.Clone, "later.txt")) {
		t.Errorf("the clone is at %s, want the checked base %s and not origin's new commit %s", got, base, moved)
	}
	// A commit the checkout does not hold as origin's base is not taken.
	f.nextRun(t)
	if _, err := f.repo.BranchAt(t.Context(), fixtureTicket, "Add a thing", moved); err == nil || !strings.Contains(err.Error(), "fetch the base again") {
		t.Errorf("a base the checkout does not hold as origin's: %v", err)
	}
	if _, err := f.repo.BranchAt(t.Context(), fixtureTicket, "Add a thing", "main"); err == nil {
		t.Error("a base that is not a commit ID was taken")
	}
}

// pushedRun plays an earlier run of the fixture ticket whose branch is at
// origin: its branch made, one commit of the builder's with paragraphs as its
// message, and the branch pushed as it stands, past Collect, as a run of its
// own verified it. It returns the branch and the commit origin holds it at.
func (f fixture) pushedRun(t *testing.T, paragraphs ...string) (Branch, string) {
	t.Helper()
	br := f.branch(t)
	tip := f.builderCommit(t, "earlier.txt", paragraphs...)
	testutil.Git(t, f.repo.Clone, "push", "-q", f.remote, "HEAD:refs/heads/"+br.Name)
	return br, tip
}

// continued is the builder's next run continuing br at commit: a clone path
// of its own, the base fetched, the branch fetched and held by FetchRound,
// and the clone made by ContinueAt.
func (f fixture) continued(t *testing.T, br Branch, commit string) Branch {
	t.Helper()
	f.nextRun(t)
	if _, err := f.repo.Base(t.Context()); err != nil {
		t.Fatal(err)
	}
	fetched, err := f.repo.FetchRound(t.Context(), br.Ticket, br.Name, br.Base, commit)
	if err != nil {
		t.Fatalf("FetchRound: %v", err)
	}
	round, err := f.repo.ContinueAt(t.Context(), fetched)
	if err != nil {
		t.Fatalf("ContinueAt: %v", err)
	}
	return round
}

// ticketRefs lists the refs dir holds of the branch name, under refs/heads/
// and refs/saasy/, and as a clone's origin's.
func ticketRefs(t *testing.T, dir, name string) []string {
	t.Helper()
	var refs []string
	for _, ref := range strings.Fields(testutil.GitOut(t, dir, "for-each-ref", "--format=%(refname)", "refs/heads/", "refs/saasy/", "refs/remotes/")) {
		if strings.HasSuffix(ref, "/"+name) {
			refs = append(refs, ref)
		}
	}
	return refs
}

// ContinueAt makes the run's clone on the ticket's own branch at the commit
// origin holds it at, with no new branch, the base kept as the earlier run
// had it and From the commit; the checkout keeps no branch of the ticket. A
// branch origin holds one commit past that commit is refused naming both, as
// is a base that is not an ancestor of it, and each refusal makes no clone
// and leaves the checkout holding no ref of the branch, under refs/heads/,
// refs/saasy/, or refs/remotes/ (ticketRefs).
func TestARoundsCloneIsMadeAtTheCommitOnTheBranch(t *testing.T) {
	f := newFixture(t)
	br, earlier := f.pushedRun(t, "the earlier run's work", trailer(fixtureTicket))
	f.advanceRemote(t, "later-on-main.txt")

	round := f.continued(t, br, earlier)
	if round != (Branch{Name: br.Name, Ticket: fixtureTicket, Base: br.Base, From: earlier}) {
		t.Errorf("ContinueAt = %+v; want %s at %s on the base %s", round, br.Name, earlier, br.Base)
	}
	if got := testutil.GitOut(t, f.repo.Clone, "symbolic-ref", "HEAD"); got != "refs/heads/"+br.Name {
		t.Errorf("the clone is on %s, want the ticket's branch", got)
	}
	if got := rev(t, f.repo.Clone, "HEAD"); got != earlier || !exists(filepath.Join(f.repo.Clone, "earlier.txt")) {
		t.Errorf("the clone is at %s, want the commit continued %s", got, earlier)
	}
	if got := rev(t, f.repo.Clone, "refs/remotes/origin/main"); got != br.Base {
		t.Errorf("the clone's origin/main is %s, want the base the earlier run had, %s", got, br.Base)
	}
	if out := testutil.GitOut(t, f.repo.Clone, "branch", "--list"); strings.Count(out, "\n") != 0 || !strings.Contains(out, br.Name) {
		t.Errorf("the clone's branches: %q, want the ticket's alone", out)
	}
	if hasRef(f.repo.Checkout, "refs/heads/"+br.Name) {
		t.Error("the checkout still holds the ticket's branch")
	}

	// Origin one commit past the commit the run was to continue: a person's.
	testutil.Git(t, f.seed, "fetch", "-q", "origin", br.Name)
	testutil.Git(t, f.seed, "checkout", "-q", "-b", "moved", "FETCH_HEAD")
	write(t, filepath.Join(f.seed, "by-hand.txt"), "pushed by a person\n")
	testutil.Git(t, f.seed, "add", "by-hand.txt")
	testutil.Git(t, f.seed, "commit", "-q", "-m", "by hand")
	testutil.Git(t, f.seed, "push", "-q", "origin", "HEAD:refs/heads/"+br.Name)
	moved := rev(t, f.seed, "HEAD")
	f.nextRun(t)
	if _, err := f.repo.FetchRound(t.Context(), fixtureTicket, br.Name, br.Base, earlier); err == nil ||
		!strings.Contains(err.Error(), "origin holds it at "+moved[:10]+", not at "+earlier[:10]+", the commit the run was to continue") {
		t.Errorf("origin a commit past it: %v", err)
	}
	if exists(f.repo.Clone) || len(ticketRefs(t, f.repo.Checkout, br.Name)) != 0 {
		t.Errorf("a refused round left a clone, or %v in the checkout", ticketRefs(t, f.repo.Checkout, br.Name))
	}

	// A base that is not an ancestor of the commit: main as it is now.
	main := rev(t, f.seed, "refs/remotes/origin/main")
	if _, err := f.repo.FetchRound(t.Context(), fixtureTicket, br.Name, main, moved); err == nil ||
		!strings.Contains(err.Error(), "its base "+main[:10]+" is not an ancestor of "+moved[:10]) {
		t.Errorf("a base that is not an ancestor: %v", err)
	}
	if exists(f.repo.Clone) || len(ticketRefs(t, f.repo.Checkout, br.Name)) != 0 {
		t.Errorf("a refused round left a clone, or %v in the checkout", ticketRefs(t, f.repo.Checkout, br.Name))
	}
	// A branch origin does not hold is not continued.
	if _, err := f.repo.FetchRound(t.Context(), fixtureTicket, "agent/api/"+fixtureTicket+"-never-pushed", br.Base, earlier); err == nil || !strings.Contains(err.Error(), "fetching agent/api/"+fixtureTicket+"-never-pushed from") {
		t.Errorf("a branch not at origin: %v", err)
	}
}

// A round's first call holds the base the earlier run recorded to origin's
// base branch as the checkout holds it: a base on the ticket's branch, an
// ancestor of the commit and no commit of origin's main, is refused naming
// both, with no clone made and the checkout's work tree where Base left it. A
// base origin's main holds is taken, with no clone made until the second call;
// and neither call moves the checkout's work tree, which stays detached at the
// commit Base returned, origin's main, which has moved past the recorded base,
// holding none of the branch's files, so that the prefetch reads the list a
// person merged. The second call moves the local base branch to the recorded
// base, by reference alone.
func TestARoundsFirstCallHoldsItsBaseToOriginAndLeavesTheCheckoutWhereBaseLeftIt(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	own := f.builderCommit(t, "one.txt", "the earlier run's first commit", trailer(fixtureTicket))
	tip := f.builderCommit(t, "two.txt", "and its second", trailer(fixtureTicket))
	testutil.Git(t, f.repo.Clone, "push", "-q", f.remote, "HEAD:refs/heads/"+br.Name)
	f.advanceRemote(t, "merged-since.txt")
	f.nextRun(t)
	base, err := f.repo.Base(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Where Base leaves the checkout, and where both calls must leave it.
	asBaseLeftIt := func(what string) {
		t.Helper()
		if at := rev(t, f.repo.Checkout, "HEAD"); at != base || exists(filepath.Join(f.repo.Checkout, "one.txt")) || exists(filepath.Join(f.repo.Checkout, "two.txt")) || !exists(filepath.Join(f.repo.Checkout, "merged-since.txt")) {
			t.Errorf("%s: the checkout's work tree is at %s, want origin's main as Base fetched it, %s", what, at, base)
		}
		if out, err := exec.Command("git", "-C", f.repo.Checkout, "symbolic-ref", "-q", "HEAD").Output(); err == nil {
			t.Errorf("%s: the checkout is on %q, not detached", what, out)
		}
	}

	if _, err := f.repo.FetchRound(t.Context(), fixtureTicket, br.Name, own, tip); err == nil ||
		!strings.Contains(err.Error(), "its base "+own[:10]+" is not a commit of origin's main as the daemon checkout holds it (refs/remotes/origin/main)") {
		t.Errorf("a base on the branch and not on origin's main: %v", err)
	}
	if exists(f.repo.Clone) || len(ticketRefs(t, f.repo.Checkout, br.Name)) != 0 {
		t.Errorf("the refused round made a clone, or left %v", ticketRefs(t, f.repo.Checkout, br.Name))
	}
	asBaseLeftIt("after the refusal")

	round, err := f.repo.FetchRound(t.Context(), fixtureTicket, br.Name, br.Base, tip)
	if err != nil || round != (Branch{Name: br.Name, Ticket: fixtureTicket, Base: br.Base, From: tip}) {
		t.Fatalf("FetchRound = %+v, %v", round, err)
	}
	asBaseLeftIt("after the first call")
	if exists(f.repo.Clone) || hasRef(f.repo.Checkout, "refs/heads/"+br.Name) {
		t.Error("the first call made a clone, or put the ticket's branch under refs/heads")
	}
	if _, err := f.repo.ContinueAt(t.Context(), round); err != nil || rev(t, f.repo.Clone, "HEAD") != tip {
		t.Errorf("the second call: %v", err)
	}
	asBaseLeftIt("after the second call")
	if at := rev(t, f.repo.Checkout, "refs/heads/main"); at != br.Base || base == br.Base {
		t.Errorf("the checkout's main is at %s, want the recorded base %s, which origin's main %s has moved past", at, br.Base, base)
	}
}

// A refused call of either kind leaves the earlier run's clone, and the
// ticket's verified ref, as they were, and the fetched ref deleted: the
// first refused for a commit origin's branch is not at, the second for a
// commit its first call did not fetch, and for the right commit as a record
// names it, with no first call in the run to have fetched it.
func TestARefusedRoundLeavesTheEarlierCloneAndItsVerifiedRef(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	f.builderCommit(t, "work.txt", "the earlier run's work", trailer(fixtureTicket))
	collected, err := f.repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Push(t.Context(), collected); err != nil {
		t.Fatal(err)
	}
	earlier := f.nextRun(t)
	if _, err := f.repo.Base(t.Context()); err != nil {
		t.Fatal(err)
	}
	// What the earlier run left of its branch in the checkout: the verified
	// ref, and what its collect and its push wrote beside it.
	refsOf := func() string {
		return testutil.GitOut(t, f.repo.Checkout, "for-each-ref", "--format=%(objectname) %(refname)", "refs/")
	}
	was := refsOf()
	if !slices.Contains(ticketRefs(t, f.repo.Checkout, br.Name), verifiedRef+br.Name) || rev(t, f.repo.Checkout, verifiedRef+br.Name) != collected.Tip {
		t.Fatalf("fixture: the checkout holds %v of the ticket's branch, and no verified ref at %s", ticketRefs(t, f.repo.Checkout, br.Name), collected.Tip)
	}
	left := func(what string) {
		t.Helper()
		if !exists(filepath.Join(earlier, "work.txt")) {
			t.Errorf("%s: the earlier run's clone is gone", what)
		}
		if now := refsOf(); now != was {
			t.Errorf("%s: the checkout's refs are\n%s\nwant them as they were\n%s", what, now, was)
		}
		if exists(f.repo.Clone) {
			t.Errorf("%s: a clone was made", what)
		}
	}

	if _, err := f.repo.FetchRound(t.Context(), fixtureTicket, br.Name, br.Base, br.Base); err == nil || !strings.Contains(err.Error(), "origin holds it at "+collected.Tip[:10]) {
		t.Errorf("the first call, for a commit origin's branch is not at: %v", err)
	}
	left("the first call refused")

	round, err := f.repo.FetchRound(t.Context(), fixtureTicket, br.Name, br.Base, collected.Tip)
	if err != nil {
		t.Fatal(err)
	}
	stale := round
	stale.From = br.Base
	if _, err := f.repo.ContinueAt(t.Context(), stale); err == nil || !strings.Contains(err.Error(), "FetchRound did not fetch it at that commit in this run") {
		t.Errorf("the second call, for a commit the first did not fetch: %v", err)
	}
	left("the second call refused")
	// Matched whole: a deletion of the ref that is not there, which git
	// refused, would add a clause (dropContinued).
	if _, err := f.repo.ContinueAt(t.Context(), round); err == nil || err.Error() != "refusing to continue "+br.Name+" at "+collected.Tip[:10]+": FetchRound did not fetch it at that commit in this run, and a round continues only the commit FetchRound held origin's branch to, never one a record names" {
		t.Errorf("the second call, with no first call left to have fetched it: %v", err)
	}
	left("the second call refused with no first")
}

// A round leaves no ref of the ticket's branch in the checkout, under
// refs/heads/ or refs/saasy/: after a success, after a refusal, and after its
// context was cancelled once its fetch had run, the deletion being made
// whatever became of the context. A clone made after the cancelled round
// carries no origin/<the ticket's branch>.
func TestARoundLeavesNoRefOfTheTicketsBranch(t *testing.T) {
	f := newFixture(t)
	br, earlier := f.pushedRun(t, "the earlier run's work", trailer(fixtureTicket))
	f.continued(t, br, earlier)
	if got := ticketRefs(t, f.repo.Checkout, br.Name); len(got) != 0 {
		t.Errorf("after a success the checkout holds %v", got)
	}

	f.nextRun(t)
	if _, err := f.repo.FetchRound(t.Context(), fixtureTicket, br.Name, br.Base, br.Base); err == nil {
		t.Error("a round for a commit origin's branch is not at was taken")
	}
	if got := ticketRefs(t, f.repo.Checkout, br.Name); len(got) != 0 {
		t.Errorf("after a refusal the checkout holds %v", got)
	}

	// Cancelled as the git after the fetch starts.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fetched, after := false, ""
	observe = func(cmd *exec.Cmd) {
		if fetched && after == "" {
			after = strings.Join(cmd.Args[slices.Index(cmd.Args, f.repo.Checkout)+1:], " ")
			cancel()
		}
		fetched = fetched || slices.Contains(cmd.Args, "fetch")
	}
	t.Cleanup(func() { observe = nil })
	_, err := f.repo.FetchRound(ctx, fixtureTicket, br.Name, br.Base, earlier)
	observe = nil
	if err == nil || !fetched || !strings.Contains(after, continuedRef+filepath.Base(f.repo.Clone)+"/"+br.Name) {
		t.Fatalf("a round cancelled after its fetch: %v; the git after the fetch %q", err, after)
	}
	if got := ticketRefs(t, f.repo.Checkout, br.Name); len(got) != 0 {
		t.Errorf("after a cancelled round the checkout holds %v", got)
	}
	base, err := f.repo.Base(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.BranchAt(t.Context(), otherTicket, "next ticket", base); err != nil {
		t.Fatal(err)
	}
	if got := ticketRefs(t, f.repo.Clone, br.Name); len(got) != 0 {
		t.Errorf("a clone made after the cancelled round holds %v", got)
	}
}

// The ref a round's first call fetches is held to the run that fetched it. A
// round whose first call succeeds and whose second is never made, the run
// refused between them, leaves its ref; the next run, handed the same commit
// as a record names it with no first call of its own, is refused, though that
// ref holds the commit, and makes no clone. The run after it, with both calls
// of its own, continues the branch, and leaves no continued ref of the ticket
// under either run's ID.
func TestARoundsFetchedRefIsHeldToTheRunThatFetchedIt(t *testing.T) {
	f := newFixture(t)
	br, earlier := f.pushedRun(t, "the earlier run's work", trailer(fixtureTicket))
	f.nextRun(t)
	if _, err := f.repo.Base(t.Context()); err != nil {
		t.Fatal(err)
	}
	round, err := f.repo.FetchRound(t.Context(), fixtureTicket, br.Name, br.Base, earlier)
	if err != nil {
		t.Fatal(err)
	}
	left := continuedRef + filepath.Base(f.repo.Clone) + "/" + br.Name

	f.nextRun(t)
	if _, err := f.repo.Base(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.ContinueAt(t.Context(), round); err == nil || !strings.Contains(err.Error(), "FetchRound did not fetch it at that commit in this run") {
		t.Errorf("a From from a record, with another run's ref holding it: %v", err)
	}
	if exists(f.repo.Clone) {
		t.Error("the refused round made a clone")
	}
	if !hasRef(f.repo.Checkout, left) || rev(t, f.repo.Checkout, left) != earlier {
		t.Fatalf("fixture: the ref the run refused between its calls left is not at %s: %v", earlier, ticketRefs(t, f.repo.Checkout, br.Name))
	}

	got := f.continued(t, br, earlier)
	if got.From != earlier || rev(t, f.repo.Clone, "HEAD") != earlier {
		t.Errorf("the next run's round: %+v", got)
	}
	if refs := ticketRefs(t, f.repo.Checkout, br.Name); len(refs) != 0 {
		t.Errorf("after the next run's round the checkout holds %v", refs)
	}
}

// A new run's clone of the ticket, here under a new title, deletes the
// continued ref another run of the ticket left, refused between its two
// calls, under the old slug, and what another Builder of the repository left
// of the ticket in the checkout they share, the ref it fetched and the commit
// it verified; another ticket's continued ref stays, whichever Builder's.
func TestANewRunsCloneClearsAContinuedRefAnotherRunLeft(t *testing.T) {
	f := newFixture(t)
	br, earlier := f.pushedRun(t, "the earlier run's work", trailer(fixtureTicket))
	f.nextRun(t)
	if _, err := f.repo.Base(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.FetchRound(t.Context(), fixtureTicket, br.Name, br.Base, earlier); err != nil {
		t.Fatal(err)
	}
	another := continuedRef + filepath.Base(f.repo.Clone) + "/agent/api/" + otherTicket
	testutil.Git(t, f.repo.Checkout, "update-ref", another, earlier)
	if len(ticketRefs(t, f.repo.Checkout, br.Name)) != 1 {
		t.Fatalf("fixture: the checkout holds %v of the ticket's branch", ticketRefs(t, f.repo.Checkout, br.Name))
	}
	webs := "agent/web/" + fixtureTicket + "-a-title"
	websOther := verifiedRef + "agent/web/" + otherTicket
	for _, ref := range []string{continuedRef + "00000000-0000-4000-8000-000000000009/" + webs, incomingRef + webs, verifiedRef + webs, websOther} {
		testutil.Git(t, f.repo.Checkout, "update-ref", ref, earlier)
	}

	f.nextRun(t)
	base, err := f.repo.Base(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := f.repo.BranchAt(t.Context(), fixtureTicket, "A better title", base)
	if err != nil || renamed.Name == br.Name {
		t.Fatalf("BranchAt = %+v, %v", renamed, err)
	}
	if refs := ticketRefs(t, f.repo.Checkout, br.Name); len(refs) != 0 {
		t.Errorf("after the ticket's next clone the checkout holds %v", refs)
	}
	if refs := ticketRefs(t, f.repo.Checkout, webs); len(refs) != 0 {
		t.Errorf("after the ticket's next clone the checkout holds %v, another Builder's of the ticket", refs)
	}
	if !hasRef(f.repo.Checkout, another) {
		t.Errorf("another ticket's continued ref %s is gone", another)
	}
	if !hasRef(f.repo.Checkout, websOther) {
		t.Errorf("another Builder's verified ref of another ticket %s is gone", websOther)
	}
}

func TestPushSendsOnlyTheCollectedCommit(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
	collected, err := f.repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	mainBefore := rev(t, f.remote, "refs/heads/main")

	if err := f.repo.Push(t.Context(), collected); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if got := rev(t, f.remote, "refs/heads/"+br.Name); got != collected.Tip {
		t.Errorf("origin has %s at %s, want the collected tip %s", br.Name, got, collected.Tip)
	}
	if got := rev(t, f.remote, "refs/heads/main"); got != mainBefore {
		t.Errorf("origin's main moved from %s to %s", mainBefore, got)
	}

	// The run command asks before it claims: a branch that is on origin
	// cannot be pushed to again.
	// The run command asks before it claims, for the ticket under any
	// title: a retitled ticket has another branch name, and its old branch
	// is still on origin.
	// Under an earlier title, and under the name the builder had before it
	// was renamed; and beside them names the pattern matches that are not
	// this ticket's branches.
	for _, name := range []string{
		"agent/api/" + fixtureTicket + "-an-earlier-title",
		"agent/api-old/" + fixtureTicket,
		"agent/api/" + otherTicket + "0-not-this-ticket",
		"agent/api/sub/" + fixtureTicket + "-nested",
		"notes/agent/api/" + fixtureTicket + "-elsewhere",
	} {
		testutil.Git(t, f.seed, "push", "-q", "origin", "HEAD:refs/heads/"+name)
	}
	want := "agent/api-old/" + fixtureTicket + " agent/api/" + fixtureTicket + "-add-a-thing agent/api/" + fixtureTicket + "-an-earlier-title"
	if on, err := f.repo.OnOrigin(t.Context(), fixtureTicket); err != nil || strings.Join(on, " ") != want {
		t.Errorf("OnOrigin for a ticket with three pushed branches = %v, %v; want %s", on, err, want)
	}
	if on, err := f.repo.OnOrigin(t.Context(), otherTicket); err != nil || len(on) != 0 {
		t.Errorf("OnOrigin for a ticket origin has no branch of = %v, %v", on, err)
	}
	if _, err := f.repo.OnOrigin(t.Context(), "main"); err == nil {
		t.Error("OnOrigin answers for a ticket ID only")
	}

	t.Run("refuses main", func(t *testing.T) {
		err := f.repo.Push(t.Context(), Collected{Branch: Branch{Name: "main", Ticket: br.Ticket, Base: br.Base}, Tip: collected.Tip})
		if err == nil || !strings.Contains(err.Error(), "pull request") {
			t.Errorf("want main refused, got %v", err)
		}
		if got := rev(t, f.remote, "refs/heads/main"); got != mainBefore {
			t.Errorf("origin's main moved to %s", got)
		}
	})
	t.Run("refuses a commit other than the collected one", func(t *testing.T) {
		moved := collected
		moved.Tip = br.Base
		err := f.repo.Push(t.Context(), moved)
		if err == nil || !strings.Contains(err.Error(), "collect the branch again") {
			t.Errorf("want a mismatched tip refused, got %v", err)
		}
	})
	// A new run of a ticket that was pushed, not a round, cannot push again.
	// The rerun starts from main, so its branch does not contain what origin
	// has, and Push never forces.
	t.Run("a rerun of a pushed ticket cannot push again", func(t *testing.T) {
		again := f.branch(t)
		f.builderCommit(t, "other.txt", "second attempt", trailer(fixtureTicket))
		second, err := f.repo.Collect(t.Context(), again)
		if err != nil {
			t.Fatalf("Collect: %v", err)
		}
		err = f.repo.Push(t.Context(), second)
		if err == nil || !strings.Contains(err.Error(), "rejected") {
			t.Errorf("want origin's rejection reported, got %v", err)
		}
		if got := rev(t, f.remote, "refs/heads/"+br.Name); got != collected.Tip {
			t.Errorf("origin's branch moved to %s; a push must never force", got)
		}
	})
}
