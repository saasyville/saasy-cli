//go:build integration

package vcs

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// A commit of named paths holds those paths and nothing else: what a call
// that was cut short left staged is not carried under another message and
// identity. It works for the first commit of a repository too.
func TestACommitOfPathsCarriesNothingElseThatIsStaged(t *testing.T) {
	testutil.RequireGit(t)
	dir := filepath.Join(t.TempDir(), "records")
	if err := Init(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	r := Repo{Dir: dir, Name: "saasy", Email: "saasy@m1", Held: true}

	// The first commit of the repository, by paths.
	write(t, filepath.Join(dir, "tickets", "a.json"), "{}\n")
	if made, err := r.Commit(t.Context(), "ticket a: create", "tickets/a.json"); err != nil || !made {
		t.Fatalf("the first commit: %v, %v", made, err)
	}

	// Something left staged by a write that was cut short.
	write(t, filepath.Join(dir, "tickets", "stray.json"), "{\"left\": \"staged\"}\n")
	testutil.Git(t, dir, "add", "tickets/stray.json")
	write(t, filepath.Join(dir, "tickets", "b.json"), "{}\n")
	write(t, filepath.Join(dir, "runs", "r.json"), "{}\n")
	if made, err := r.Commit(t.Context(), "run r: ticket b claimed", "runs/r.json", "tickets/b.json"); err != nil || !made {
		t.Fatalf("Commit: %v, %v", made, err)
	}
	paths := testutil.GitOut(t, dir, "show", "--name-only", "--format=", "HEAD")
	if !strings.Contains(paths, "runs/r.json") || !strings.Contains(paths, "tickets/b.json") || strings.Contains(paths, "stray") {
		t.Errorf("the commit holds its own paths and not what else was staged, got:\n%s", paths)
	}
	if status := testutil.GitOut(t, dir, "status", "--porcelain"); status != "A  tickets/stray.json" {
		t.Errorf("what was staged before stays staged, for whoever it belongs to: %q", status)
	}

	// Nothing to commit in the named paths is not a commit, whatever else
	// is staged.
	if made, err := r.Commit(t.Context(), "nothing", "tickets/b.json"); err != nil || made {
		t.Errorf("a commit of unchanged paths: %v, %v", made, err)
	}

	// A commit that fails after its files were staged unstages them. Git
	// stages without asking who is committing and refuses to commit for
	// nobody, so a repo with no name fails at exactly that point.
	write(t, filepath.Join(dir, "tickets", "c.json"), "{}\n")
	nobody := Repo{Dir: dir, Held: true}
	if made, err := nobody.Commit(t.Context(), "ticket c: create", "tickets/c.json"); err == nil || made {
		t.Fatalf("a commit with no identity: %v, %v", made, err)
	}
	if status := testutil.GitOut(t, dir, "status", "--porcelain"); !strings.Contains(status, "?? tickets/c.json") {
		t.Errorf("the file of a failed commit is in the work tree and not staged, got:\n%s", status)
	}

	// The unstaging does not depend on the caller's context, which is often
	// what ended the commit: here the file is staged and the context is over.
	testutil.Git(t, dir, "add", "tickets/c.json")
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	cause := errors.New("the commit was cut short")
	if err := r.cleanup(ended, cause, "reset", "--quiet", "--", "tickets/c.json"); err != cause {
		t.Errorf("a cleanup that worked returns the failure it followed, got %v", err)
	}
	if status := testutil.GitOut(t, dir, "status", "--porcelain"); !strings.Contains(status, "?? tickets/c.json") {
		t.Errorf("a cleanup under a context that ended must still unstage, got:\n%s", status)
	}
	// A cleanup that fails says so, on top of the failure it followed.
	err := r.cleanup(t.Context(), cause, "merge", "--abort")
	if err == nil || !errors.Is(err, cause) || !strings.Contains(err.Error(), "could not be put back") {
		t.Errorf("a cleanup that failed (there is no merge to abort): %v", err)
	}
}

// A fetch that the remote does not answer in time is given up on, and the
// message says that a time limit ended it.
func TestASyncWithATimeLimitSaysSoWhenItEnds(t *testing.T) {
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	dir := testutil.CloneOf(t, remote)
	r := Repo{Dir: dir, Name: "saasy", Email: "saasy@m1", Timeout: time.Nanosecond, Held: true, Origin: remote}
	err := r.Fetch(t.Context())
	if err == nil || !strings.Contains(err.Error(), "did not finish in 1ns") {
		t.Errorf("a fetch past its time limit: %v", err)
	}
	r.Timeout = 0
	if err := r.Fetch(t.Context()); err != nil {
		t.Errorf("a fetch with no time limit: %v", err)
	}
}
