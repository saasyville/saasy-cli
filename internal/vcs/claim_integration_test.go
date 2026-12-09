//go:build integration

package vcs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// commitFile writes a file in the held clone and commits it through the
// repository, returning the new commit.
func commitFile(t *testing.T, r Repo, name, content string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.Dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Commit(t.Context(), "add "+name, name); err != nil {
		t.Fatal(err)
	}
	head, err := r.Head(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return head
}

// For an unattended claim, a commit of the records is pushed expecting
// origin's branch where the last pull left it; when another clone's commit
// landed first, the push is a loss, the commit is undone with its files, and
// the branch is where it was.
func TestAClaimCommitLandsOnlyWhereThePullLeftOrigin(t *testing.T) {
	remote, _, base := seededRemote(t)
	a, b := leaseClone(t, remote), leaseClone(t, remote)
	ctx := t.Context()

	if at, err := a.OriginHead(ctx); err != nil || at != base {
		t.Fatalf("origin's branch as cloned: %q, %v; want %s", at, err, base)
	}
	// a's commit, expecting origin at the base: lands, and the clone's
	// note of origin moves with it.
	one := commitFile(t, a, "a.txt", "a\n")
	if err := a.PushCommitExpecting(ctx, one, base); err != nil {
		t.Fatal(err)
	}
	if at, _ := a.OriginHead(ctx); at != one {
		t.Errorf("after the push the clone notes origin at %s, want %s", short(at), short(one))
	}
	if got := testutil.GitOut(t, a.Dir, "ls-remote", "--heads", remote); !strings.HasPrefix(got, one) {
		t.Errorf("origin's main: %q, want %s", got, one)
	}

	// b's commit, expecting the base too: a's landed first, so it is a
	// loss, said as such, and nothing moved at origin.
	two := commitFile(t, b, "b.txt", "b\n")
	wantTaken(t, b.PushCommitExpecting(ctx, two, base), base)
	if got := testutil.GitOut(t, b.Dir, "ls-remote", "--heads", remote); !strings.HasPrefix(got, one) {
		t.Errorf("origin's main after the loss: %q, want %s", got, one)
	}

	// The loss undone: the branch back at the base, the file gone, the
	// tree clean. The undoing refuses a parent that is not the commit's,
	// and a branch that is not at the commit.
	if err := b.UndoCommit(ctx, two, one); err == nil || !strings.Contains(err.Error(), "not the one parent") {
		t.Errorf("undoing to a commit that is not the parent: %v", err)
	}
	if err := b.UndoCommit(ctx, one, base); err == nil || !strings.Contains(err.Error(), "nothing is undone") {
		t.Errorf("undoing a commit the branch is not at: %v", err)
	}
	// A change to another file, left there for somebody to look at, stays.
	if err := os.WriteFile(filepath.Join(b.Dir, "notes.md"), []byte("edited and not committed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.UndoCommit(ctx, two, base); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(filepath.Join(b.Dir, "notes.md")); string(raw) != "edited and not committed\n" {
		t.Errorf("the undo touched a file the commit did not: %q", raw)
	}
	if err := os.WriteFile(filepath.Join(b.Dir, "notes.md"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if head, _ := b.Head(ctx); head != base {
		t.Errorf("after the undo the branch is at %s, want %s", short(head), short(base))
	}
	if _, err := os.Lstat(filepath.Join(b.Dir, "b.txt")); !os.IsNotExist(err) {
		t.Errorf("the undone commit's file is still there: %v", err)
	}
	if status := testutil.GitOut(t, b.Dir, "status", "--porcelain"); status != "" {
		t.Errorf("the tree after the undo:\n%s", status)
	}
	// Pulled and tried again from where origin is now: lands.
	if _, err := b.Pull(ctx, nil); err != nil {
		t.Fatal(err)
	}
	three := commitFile(t, b, "b.txt", "b\n")
	if err := b.PushCommitExpecting(ctx, three, one); err != nil {
		t.Fatal(err)
	}
	// A note of origin is held to a commit ID.
	if err := a.NoteOriginAt(ctx, "main"); err == nil {
		t.Error("a note of origin at a name was taken")
	}
	// An expectation of "absent" against a branch that is there is a loss.
	four := commitFile(t, a, "c.txt", "c\n")
	wantTaken(t, a.PushCommitExpecting(ctx, four, ""), "")
}
