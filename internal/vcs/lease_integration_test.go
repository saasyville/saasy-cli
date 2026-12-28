//go:build integration

package vcs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

func TestTheFetchRemovesALoginBeforeCuttingAnUnreadableRefAnswer(t *testing.T) {
	fakeGit(t, func([]string) fake {
		return fake{out: "https://made-up:" + strings.Repeat("x", 300) + "@host-b/path"}
	})
	_, err := remoteRefAs(t.Context(), local, "https://host-a/repo", "refs/heads/main")
	if err == nil {
		t.Fatal("the malformed ref was accepted")
	}
	got := failedFetch(err)
	for _, said := range []string{got.FetchErr.Error(), got.Warning} {
		if strings.Contains(said, "made-up") || strings.Contains(said, "xxxx") || !strings.Contains(said, "https://host-b/path") {
			t.Errorf("the shortened diagnostic is %q", said)
		}
	}
}

// leaseClone is a held clone of remote for the ref operations.
func leaseClone(t *testing.T, remote string) Repo {
	t.Helper()
	r, _ := heldClone(t, remote)
	return r
}

func wantTaken(t *testing.T, err error, expect string) {
	t.Helper()
	var taken *RefTakenError
	if !errors.As(err, &taken) || taken.Expected != expect {
		t.Fatalf("want a RefTakenError expecting %q, got: %v", expect, err)
	}
}

// A ref at origin moves only when it holds what the push expected. Two
// clones of one bare remote: a create that expects "absent" lands once; a
// move with a stale expectation is rejected and the ref stays; a delete the
// same. Each blob is read back by its ID from the other clone after a fetch
// of the ref.
func TestARefAtOriginMovesOnlyFromItsExpectedValue(t *testing.T) {
	remote, _, _ := seededRemote(t)
	a, b := leaseClone(t, remote), leaseClone(t, remote)
	ctx := t.Context()
	const ref = "refs/saasy/lease"

	if id, err := a.RefAtOrigin(ctx, ref); err != nil || id != "" {
		t.Fatalf("an absent ref: %q, %v", id, err)
	}
	one, err := a.WriteLeaseCommit(ctx, []byte("one\n"))
	if err != nil {
		t.Fatal(err)
	}
	two, err := b.WriteLeaseCommit(ctx, []byte("two\n"))
	if err != nil {
		t.Fatal(err)
	}

	// Both expect the ref absent; a's push lands, b's is rejected.
	if err := a.MoveRefAtOrigin(ctx, ref, one, ""); err != nil {
		t.Fatal(err)
	}
	wantTaken(t, b.MoveRefAtOrigin(ctx, ref, two, ""), "")
	if id, err := b.RefAtOrigin(ctx, ref); err != nil || id != one {
		t.Errorf("origin holds %q, %v; want a's blob", id, err)
	}

	// b reads a's blob after fetching the ref, held to its ID.
	if err := b.FetchRef(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if raw, err := b.ReadLeaseCommit(ctx, one); err != nil || string(raw) != "one\n" {
		t.Errorf("b read %q, %v", raw, err)
	}

	// b expects a's blob and moves the ref: lands. a, expecting its own,
	// now loses, and so does a delete under that expectation.
	if err := b.MoveRefAtOrigin(ctx, ref, two, one); err != nil {
		t.Fatal(err)
	}
	three, _ := a.WriteLeaseCommit(ctx, []byte("three\n"))
	wantTaken(t, a.MoveRefAtOrigin(ctx, ref, three, one), one)
	wantTaken(t, a.MoveRefAtOrigin(ctx, ref, "", one), one)
	if id, _ := a.RefAtOrigin(ctx, ref); id != two {
		t.Errorf("origin holds %q; want b's blob", id)
	}

	// The delete that expects the right value lands, and the ref is gone
	// for both.
	if err := b.MoveRefAtOrigin(ctx, ref, "", two); err != nil {
		t.Fatal(err)
	}
	for _, r := range []Repo{a, b} {
		if id, err := r.RefAtOrigin(ctx, ref); err != nil || id != "" {
			t.Errorf("after the delete origin holds %q, %v", id, err)
		}
	}
	// Nothing of this touched main.
	if got := testutil.GitOut(t, a.Dir, "ls-remote", "--heads", remote); strings.Count(got, "\n")+1 != 1 || !strings.Contains(got, "refs/heads/main") {
		t.Errorf("origin's branches: %q", got)
	}
}

// A records repository with no remote has its lease in its own refs, moved
// with the same expectations.
func TestARefOfALocalOnlyRepositoryMovesTheSameWay(t *testing.T) {
	testutil.RequireGit(t)
	dir := testutil.GitRepoWithCommit(t)
	r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true}
	if err := r.Guard(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	const ref = "refs/saasy/lease"
	one, _ := r.WriteLeaseCommit(ctx, []byte("one\n"))
	two, _ := r.WriteLeaseCommit(ctx, []byte("two\n"))
	if id, err := r.RefAtOrigin(ctx, ref); err != nil || id != "" {
		t.Fatalf("an absent ref: %q, %v", id, err)
	}
	if err := r.MoveRefAtOrigin(ctx, ref, one, ""); err != nil {
		t.Fatal(err)
	}
	wantTaken(t, r.MoveRefAtOrigin(ctx, ref, two, ""), "")
	wantTaken(t, r.MoveRefAtOrigin(ctx, ref, two, two), two)
	if id, _ := r.RefAtOrigin(ctx, ref); id != one {
		t.Errorf("the ref holds %q, want %s", id, one)
	}
	if err := r.FetchRef(ctx, ref); err != nil {
		t.Errorf("a fetch with no remote: %v", err)
	}
	if err := r.MoveRefAtOrigin(ctx, ref, two, one); err != nil {
		t.Fatal(err)
	}
	wantTaken(t, r.MoveRefAtOrigin(ctx, ref, "", one), one)
	if err := r.MoveRefAtOrigin(ctx, ref, "", two); err != nil {
		t.Fatal(err)
	}
	if id, _ := r.RefAtOrigin(ctx, ref); id != "" {
		t.Errorf("after the delete the ref holds %q", id)
	}
	// Deleting a ref that is not there, with an expectation, is a loss too.
	wantTaken(t, r.MoveRefAtOrigin(ctx, ref, "", two), two)
}

// A push that held against the refs origin advertised can still lose at
// origin's own update, when the ref moved in between; origin's refusal is
// worded differently from the client's, and is a loss all the same. The ref
// is moved in between by a pre-receive hook at the remote, which runs after
// the advertisement and before the update. The control is the same push with
// the hook gone: it lands.
func TestAPushThatLosesAtOriginsUpdateIsALoss(t *testing.T) {
	remote, _, _ := seededRemote(t)
	a := leaseClone(t, remote)
	ctx := t.Context()
	const ref = "refs/saasy/lease"
	one, _ := a.WriteLeaseCommit(ctx, []byte("one\n"))
	two, _ := a.WriteLeaseCommit(ctx, []byte("two\n"))
	// The hook moves the ref to a commit the remote holds; the commit must
	// be there before the push, so it is pushed to a ref of its own first.
	if err := a.MoveRefAtOrigin(ctx, "refs/saasy/other", two, ""); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(remote, "hooks", "pre-receive")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	// The quarantine keeps a hook from writing refs; off, so that the ref
	// moves under the push.
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nunset GIT_QUARANTINE_PATH\ngit update-ref "+ref+" "+two+"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Expected absent, made under the push: "reference already exists".
	err := a.MoveRefAtOrigin(ctx, ref, one, "")
	var taken *RefTakenError
	if !errors.As(err, &taken) {
		t.Errorf("a push the hook made the ref under: %v", err)
	}
	if id, _ := a.RefAtOrigin(ctx, ref); id != two {
		t.Errorf("origin holds %q after the loss; the hook put %s", id, two)
	}
	// Expected at one value, moved to another under the push: "incorrect
	// old value provided". The ref is put at one first, with the hook
	// away; then the hook moves it to two under a push that expects one.
	if err := os.Rename(hook, hook+".off"); err != nil {
		t.Fatal(err)
	}
	if err := a.MoveRefAtOrigin(ctx, ref, one, two); err != nil {
		t.Fatalf("putting the ref at one: %v", err)
	}
	if err := os.Rename(hook+".off", hook); err != nil {
		t.Fatal(err)
	}
	three, _ := a.WriteLeaseCommit(ctx, []byte("three\n"))
	err = a.MoveRefAtOrigin(ctx, ref, three, one)
	if !errors.As(err, &taken) {
		t.Errorf("a push the hook moved the ref under: %v", err)
	}
	if id, _ := a.RefAtOrigin(ctx, ref); id != two {
		t.Errorf("origin holds %q after the loss; the hook put %s", id, two)
	}
	// The control: with the hook gone, the same push expecting what origin
	// now holds lands.
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	if err := a.MoveRefAtOrigin(ctx, ref, three, two); err != nil {
		t.Fatalf("the control: %v; the test proves nothing", err)
	}
}

// In a repository with no remote, a lock file left in the way of the ref is
// the error it is, not a loss.
func TestALockFileInTheWayIsNotALoss(t *testing.T) {
	testutil.RequireGit(t)
	dir := testutil.GitRepoWithCommit(t)
	r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true}
	ctx := t.Context()
	const ref = "refs/saasy/lease"
	one, _ := r.WriteLeaseCommit(ctx, []byte("one\n"))
	lock := filepath.Join(dir, ".git", ref+".lock")
	if err := os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	err := r.MoveRefAtOrigin(ctx, ref, one, "")
	var taken *RefTakenError
	if err == nil || errors.As(err, &taken) {
		t.Errorf("a lock file in the way: %v", err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := r.MoveRefAtOrigin(ctx, ref, one, ""); err != nil {
		t.Errorf("with the lock file gone: %v", err)
	}
}

// Nothing here moves a branch, a remote's ref, or anything outside
// refs/saasy/, and nothing is deleted without an expectation.
func TestOnlySaasysOwnRefsAreMoved(t *testing.T) {
	remote, _, _ := seededRemote(t)
	r := leaseClone(t, remote)
	ctx := t.Context()
	lease, _ := r.WriteLeaseCommit(ctx, []byte("x\n"))
	for _, ref := range []string{"refs/heads/main", "refs/remotes/origin/main", "refs/tags/v1", "refs/saasy", "refs/saasy/", "refs/saasy/../heads/main", "refs/saasy/Lease", "HEAD", "main", ""} {
		if err := r.MoveRefAtOrigin(ctx, ref, lease, ""); err == nil || !strings.Contains(err.Error(), "not a ref saasy keeps") {
			t.Errorf("%q: %v", ref, err)
		}
		if _, err := r.RefAtOrigin(ctx, ref); err == nil {
			t.Errorf("%q was read", ref)
		}
	}
	if err := r.MoveRefAtOrigin(ctx, "refs/saasy/lease", "", ""); err == nil || !strings.Contains(err.Error(), "no expected value") {
		t.Errorf("a delete with no expectation: %v", err)
	}
	if err := r.MoveRefAtOrigin(ctx, "refs/saasy/lease", "not-an-id", ""); err == nil {
		t.Error("a move to something that is no object ID went through")
	}
	// A lease commit is read back held to its IDs, with no parent and the
	// one file.
	raw, err := r.ReadLeaseCommit(ctx, lease)
	if err != nil || string(raw) != "x\n" {
		t.Errorf("read back %q, %v", raw, err)
	}
	if got := testutil.GitOut(t, r.Dir, "rev-list", "--count", lease); got != "1" {
		t.Errorf("the lease commit has %s commits behind it, want itself alone", got)
	}
	// An object that is not there is the repository's trouble, not a lease
	// of somebody's.
	var notLease *NotLeaseCommitError
	if _, err := r.ReadLeaseCommit(ctx, strings.Repeat("0", 40)); err == nil || errors.As(err, &notLease) {
		t.Errorf("a commit that is not there: %v", err)
	}
	// Each of these is somebody's ref at something that is no lease commit,
	// named as such: a blob, a tag, a commit with parents, a second file,
	// another name, a link, a folder, a submodule.
	notALease := func(t *testing.T, what, id, part string) {
		t.Helper()
		_, err := r.ReadLeaseCommit(ctx, id)
		if !errors.As(err, &notLease) || !strings.Contains(err.Error(), part) {
			t.Errorf("%s: want a NotLeaseCommitError saying %q, got: %v", what, part, err)
		}
	}
	plain, _ := r.gitIn(ctx, []byte("x\n"), "hash-object", "-w", "--stdin")
	notALease(t, "a blob", strings.TrimSpace(plain), "is a blob, not a commit")
	testutil.Git(t, r.Dir, "tag", "-a", "-m", "tagged", "lease-tag", lease)
	tag := testutil.GitOut(t, r.Dir, "rev-parse", "refs/tags/lease-tag")
	notALease(t, "a tag", tag, "is a tag, not a commit")
	head, _ := r.Head(ctx)
	withParent, err := r.CommitFiles(ctx, head, map[string][]byte{LeaseFile: []byte("x\n")}, "lease.json alone, with a parent")
	if err != nil {
		t.Fatal(err)
	}
	notALease(t, "a commit with a parent", withParent, "has parents")
	root := func(t *testing.T, treeLines string) string {
		t.Helper()
		tree, err := r.gitIn(ctx, []byte(treeLines), "mktree", "-z")
		if err != nil {
			t.Fatal(err)
		}
		commit, err := r.git(ctx, "commit-tree", strings.TrimSpace(tree), "-m", "crafted")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(commit)
	}
	blob := strings.TrimSpace(plain)
	leaseTree, _ := r.git(ctx, "rev-parse", lease+"^{tree}")
	for what, lines := range map[string]string{
		"two files":     "100644 blob " + blob + "\t" + LeaseFile + "\x00100644 blob " + blob + "\tother\x00",
		"another name":  "100644 blob " + blob + "\tother\x00",
		"a link":        "120000 blob " + blob + "\t" + LeaseFile + "\x00",
		"a folder":      "040000 tree " + strings.TrimSpace(leaseTree) + "\t" + LeaseFile + "\x00",
		"a submodule":   "160000 commit " + lease + "\t" + LeaseFile + "\x00",
		"an empty tree": "",
	} {
		notALease(t, what, root(t, lines), "does not hold "+LeaseFile+" alone")
	}
}
