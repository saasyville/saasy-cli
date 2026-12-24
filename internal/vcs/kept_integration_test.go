//go:build integration

package vcs

import (
	"errors"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// What origin lacks is counted at the commit asked about, wherever the branch
// has moved since, as the branch's own count is at the branch. A name that is
// no commit's ID is refused, and so is a held repository whose config runs a
// command.
func TestWhatOriginLacksIsCountedAtTheCommitAskedAbout(t *testing.T) {
	remote, _, first := seededRemote(t)
	r, _ := heldClone(t, remote)
	ctx := t.Context()
	commits := []string{first}
	for _, subject := range []string{"second", "third"} {
		testutil.Git(t, r.Dir, "commit", "-q", "--allow-empty", "-m", subject)
		commits = append(commits, testutil.GitOut(t, r.Dir, "rev-parse", "HEAD"))
	}
	for want, commit := range commits {
		if got, err := r.UnpushedAt(ctx, commit); err != nil || got != want {
			t.Errorf("at commit %d of the branch: %d, %v; want %d", want+1, got, err, want)
		}
	}
	if got, err := r.Unpushed(ctx); err != nil || got != 2 {
		t.Errorf("at the branch: %d, %v; want 2", got, err)
	}
	if _, err := r.UnpushedAt(ctx, "HEAD"); err == nil || !strings.Contains(err.Error(), "not a commit ID") {
		t.Errorf("at HEAD, a name that moves: %v", err)
	}
	testutil.Git(t, r.Dir, "config", "--local", "core.sshCommand", "planted")
	if _, err := r.UnpushedAt(ctx, first); !errors.As(err, new(*OwnConfigError)) {
		t.Errorf("after a key was planted: %v", err)
	}
}

// A commit a repository keeps for itself is the one it was given last, and
// stays there through a fetch, which prunes, and a push, neither of which
// takes it to origin or brings origin's own ref of the name. The commit is one
// the repository holds, and the ref is one of saasy's own: anything else is
// refused, and what was kept stays. A repository with no remote keeps one the
// same way.
func TestAKeptCommitMovesOnlyWhenOneIsKept(t *testing.T) {
	remote, seed, first := seededRemote(t)
	r, _ := heldClone(t, remote)
	ctx := t.Context()
	const ref = "refs/saasy/synced"
	kept := func(when, want string) {
		t.Helper()
		if got, err := r.KeptCommit(ctx, ref); err != nil || got != want {
			t.Errorf("%s: kept %q, %v; want %q", when, got, err, want)
		}
	}
	kept("before any is", "")
	if err := r.KeepCommit(ctx, ref, first); err != nil {
		t.Fatal(err)
	}
	kept("once it is", first)

	// Origin moves on, and holds a ref of the same name.
	testutil.Git(t, seed, "commit", "-q", "--allow-empty", "-m", "second")
	second := testutil.GitOut(t, seed, "rev-parse", "HEAD")
	testutil.Git(t, seed, "push", "-q", "origin", "main", "HEAD:"+ref)
	if err := r.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := r.OriginCommit(ctx); err != nil || got != second {
		t.Fatalf("the setup: the fetch left origin's branch at %q, %v", got, err)
	}
	kept("after a fetch", first)
	if _, err := r.Pull(ctx, nil); err != nil {
		t.Fatal(err)
	}
	kept("after a pull moved HEAD", first)
	if err := changeNotes(t, r); err != nil {
		t.Fatal(err)
	}
	if err := r.Push(ctx); err != nil {
		t.Fatal(err)
	}
	kept("after a push", first)
	if got := testutil.GitOut(t, remote, "rev-parse", ref); got != second {
		t.Errorf("the push moved origin's own %s to %s", ref, got)
	}

	head, err := r.Head(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, ref, commit, says string }{
		{"a commit it does not hold", ref, strings.Repeat("a", 40), ref},
		{"no commit's name", ref, "HEAD", ref},
		{"a tree", ref, testutil.GitOut(t, r.Dir, "rev-parse", "HEAD^{tree}"), ref},
		{"a branch", "refs/heads/main", head, "refs/heads/main"},
	} {
		if err := r.KeepCommit(ctx, tc.ref, tc.commit); err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: %v; want a refusal naming %s", tc.name, err, tc.says)
		}
	}
	if _, err := r.KeptCommit(ctx, "refs/remotes/origin/main"); err == nil {
		t.Error("a remote's ref is read as a kept one")
	}
	kept("after each refusal", first)
	if err := r.KeepCommit(ctx, ref, head); err != nil {
		t.Fatal(err)
	}
	kept("given another", head)

	alone := testutil.CloneOf(t, remote)
	testutil.Git(t, alone, "remote", "remove", "origin")
	r = Repo{Dir: alone, Name: "mayor", Email: "mayor@machine", Held: true}
	kept("with no remote, before any is", "")
	at := testutil.GitOut(t, alone, "rev-parse", "HEAD")
	if err := r.KeepCommit(ctx, ref, at); err != nil {
		t.Fatal(err)
	}
	kept("with no remote", at)
}
