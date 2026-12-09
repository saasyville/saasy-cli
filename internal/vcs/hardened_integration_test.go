//go:build integration

package vcs

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// heldCommit commits a change through a held clone of a seeded remote, whose
// own config names another identity than saasy's, and returns every git
// command line the commit started, each seen before it started, and the
// clone. Not parallel: it sets observe.
func heldCommit(t *testing.T) ([][]string, Repo) {
	t.Helper()
	remote, _, _ := seededRemote(t)
	r, _ := heldClone(t, remote)
	testutil.Git(t, r.Dir, "config", "--local", "user.name", "Another Person")
	testutil.Git(t, r.Dir, "config", "--local", "user.email", "another@example.invalid")
	var seen [][]string
	observe = func(cmd *exec.Cmd) { seen = append(seen, slices.Clone(cmd.Args)) }
	t.Cleanup(func() { observe = nil })
	if err := changeNotes(t, r); err != nil {
		t.Fatal(err)
	}
	observe = nil
	if !slices.ContainsFunc(seen, func(args []string) bool { _, c := pairsBefore(args); return c == "commit" }) {
		t.Fatalf("the held repository's commit started no commit: %q", seen)
	}
	return seen, r
}

// Every git process a held repository's commit starts carries the hardened
// flags before -C and its subcommand, each command line seen before it
// starts. A collect's, a branch's, a fetch's, a push's, and a clone's are
// TestEveryGitACollectABranchAFetchAPushAndACloneStartIsHardened.
func TestEveryGitAHeldRepositorysCommitStartsIsHardened(t *testing.T) {
	seen, _ := heldCommit(t)
	for _, args := range seen {
		if !isHardened(args) {
			t.Errorf("%q does not carry %q before -C and its subcommand", args, hardenedWords)
		}
	}
}

// A commit saasy makes in a held repository whose own config names another
// user.name and user.email carries the identity saasy passed, as its author
// and its committer.
func TestAHeldRepositorysCommitIsByTheIdentitySaasyPassed(t *testing.T) {
	_, r := heldCommit(t)
	if got := testutil.GitOut(t, r.Dir, "config", "--local", "user.name"); got != "Another Person" {
		t.Fatalf("the clone's own config names %q; the test proves nothing", got)
	}
	if got, want := testutil.GitOut(t, r.Dir, "log", "-1", "--format=%an <%ae>, %cn <%ce>"), "mayor <mayor@machine>, mayor <mayor@machine>"; got != want {
		t.Errorf("the commit is by %s, want %s", got, want)
	}
}

// outerAndInner is a repository at top, and inside it a folder whose .git
// holds a HEAD and nothing git takes for a repository, so that git started
// there with no ceiling walks up to top.
func outerAndInner(t *testing.T) (top, inner string) {
	t.Helper()
	testutil.RequireGit(t)
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, top, "init", "-q", top)
	inner = filepath.Join(top, "inner")
	if err := os.MkdirAll(filepath.Join(inner, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inner, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return top, inner
}

// A clone made with no local links runs in a new empty folder with git's
// search for a repository stopped at its parent, as its command line and its
// environment show before it starts; with the temporary folder inside a
// repository whose config sends the source somewhere else, the clone is of
// the source. The control: plain git under that folder that reads the
// repository it is in goes where the outer repository's config sends it.
// git's clone of a folder was not seen to go where that config sends it even
// with no ceiling, so the row holds the ceiling by what it is started with.
func TestACloneWithNoLocalLinksTakesNoRepositoryAbove(t *testing.T) {
	remote, seed, origin := seededRemote(t)
	forged := forgedIn(t, seed, testutil.BareRemote(t))
	other := testutil.BareRemote(t)
	testutil.Git(t, seed, "push", "-q", other, forged+":refs/heads/main")
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, tmp, "init", "-q", tmp)
	testutil.Git(t, tmp, "config", "--local", "url."+other+".insteadOf", remote)
	sub := filepath.Join(tmp, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := testutil.GitOut(t, sub, "ls-remote", "--refs", remote, "refs/heads/main"); !strings.HasPrefix(got, forged) {
		t.Fatalf("the control: plain git under that folder answers %q; the test proves nothing", got)
	}
	t.Setenv("TMPDIR", tmp)
	var from []string
	observe = func(cmd *exec.Cmd) {
		at := slices.Index(cmd.Args, "-C")
		entries, err := os.ReadDir(cmd.Args[at+1])
		var ceilings []string
		for _, kv := range cmd.Env {
			if strings.HasPrefix(kv, "GIT_CEILING_DIRECTORIES=") {
				ceilings = append(ceilings, kv)
			}
		}
		if filepath.Dir(cmd.Args[at+1]) != tmp || err != nil || len(entries) != 0 || !slices.Equal(ceilings, []string{"GIT_CEILING_DIRECTORIES=" + tmp}) {
			t.Errorf("the clone runs in %s (%d entries, %v), its environment's ceiling %q", cmd.Args[at+1], len(entries), err, ceilings)
		}
		from = append(from, cmd.Args[at+1])
	}
	t.Cleanup(func() { observe = nil })
	dst := filepath.Join(t.TempDir(), "clone")
	if err := CloneNoLocal(t.Context(), remote, dst); err != nil {
		t.Fatal(err)
	}
	observe = nil
	if len(from) != 1 {
		t.Errorf("the clone started %d git", len(from))
	}
	if got := testutil.GitOut(t, dst, "rev-parse", "HEAD"); got != origin {
		t.Errorf("the clone is at %s; origin is at %s, and the repository above sends to %s", got, origin, forged)
	}
}

// The guard's read of a repository's own config stops at the repository's
// parent: a folder whose .git is no repository is refused, and the outer
// repository above it, whose config would pass, takes no part. The control:
// the same read with no ceiling takes the outer repository's config.
func TestTheGuardsReadOfARepositorysConfigTakesNoRepositoryAbove(t *testing.T) {
	_, inner := outerAndInner(t)
	if _, err := (call{profile: local, dir: inner}).run(t.Context(), "config", "--local", "--no-includes", "--null", "--list"); err != nil {
		t.Fatalf("the control: with no ceiling git reads no repository above: %v; the test proves nothing", err)
	}
	if err := (Repo{Dir: inner, Held: true}).CheckOwnConfig(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "reading the git config of "+inner) {
		t.Errorf("the guard on a folder whose .git is no repository, in a repository: %v", err)
	}
}

// The mirror's read of its copy's origin stops at the copy's parent: a copy
// whose .git is no repository has no origin, and the outer repository above
// it, whose origin is the charter's, takes no part. The control: the same
// read with no ceiling answers the outer repository's origin.
func TestTheMirrorsReadOfItsOriginTakesNoRepositoryAbove(t *testing.T) {
	const remote = "https://github.com/org/api-public"
	top, inner := outerAndInner(t)
	testutil.Git(t, top, "config", "--local", "remote.origin.url", remote)
	if out, err := (call{profile: local, dir: inner}).run(t.Context(), "config", "--local", "--get", "remote.origin.url"); err != nil || strings.TrimSpace(out) != remote {
		t.Fatalf("the control: with no ceiling git answers %q, %v; the test proves nothing", out, err)
	}
	if err := (Mirror{Dir: inner, Remote: remote}).guard(t.Context()); err == nil || !strings.Contains(err.Error(), `has the origin ""`) {
		t.Errorf("the mirror's guard on a copy whose .git is no repository, in a repository: %v", err)
	}
}
