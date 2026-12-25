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

// A call that reaches a remote that is a folder on this machine, written as
// an absolute path, reads no global config, as no call reads the system's: a
// folder needs no credential helper and no SSH command, so the global config
// has nothing to give it. A remote that is a URL keeps the global config,
// where those live.

// brokenHome gives the test a home whose global git config git cannot parse,
// so that a call that reads it fails, as every such call does in a Builder's
// session, whose boundary refuses the real one. The control: a call to
// remote that reads the global config fails on it.
func brokenHome(t *testing.T, remote string) {
	t.Helper()
	home := t.TempDir()
	write(t, filepath.Join(home, ".gitconfig"), "[core\n")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "none"))
	_, err := (call{profile: network, dir: t.TempDir()}).run(t.Context(), "ls-remote", "--", remote)
	// A git shim can write its own line before git reports the bad config.
	var ge *gitError
	if !errors.As(err, &ge) || !strings.Contains(ge.Stderr, "bad config") {
		t.Fatalf("the control: a call to %s that reads the global config gave %v; the test proves nothing", remote, err)
	}
}

// sshHome gives the test a home whose global git config names an SSH command
// that writes what it was given to a marker file and fails, and returns the
// marker: a call that reads the global config and reaches a remote over SSH
// leaves it.
func sshHome(t *testing.T) (marker string) {
	t.Helper()
	home := t.TempDir()
	marker = filepath.Join(t.TempDir(), "ssh-ran")
	ssh := filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> '"+marker+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, ".gitconfig"), "[core]\n\tsshCommand = "+ssh+"\n")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "none"))
	return marker
}

// The clones, the question to origin, a held repository's fetch and push and
// the lease's push and read, and the same of a repository that is not held,
// whose origin is what its own config names.
func TestAFolderRemoteIsReachedWithNoGlobalConfig(t *testing.T) {
	remote, _, origin := seededRemote(t)
	brokenHome(t, remote)
	ctx := t.Context()

	dir := filepath.Join(t.TempDir(), "clone")
	if err := Clone(ctx, remote, dir); err != nil {
		t.Fatalf("Clone: %v", err)
	}
	if err := CloneNoLocal(ctx, remote, filepath.Join(t.TempDir(), "no-local")); err != nil {
		t.Errorf("CloneNoLocal: %v", err)
	}
	if got, err := RemoteHead(ctx, remote, "main"); err != nil || got != origin {
		t.Errorf("RemoteHead = %q, %v; want %s", got, err, origin)
	}

	held := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
	if err := held.Fetch(ctx); err != nil {
		t.Errorf("a held repository's fetch: %v", err)
	}
	tip := commitFile(t, held, "held.md", "held\n")
	if err := held.Push(ctx); err != nil {
		t.Errorf("a held repository's push: %v", err)
	}
	if got := rev(t, remote, "refs/heads/main"); got != tip {
		t.Errorf("origin's main is at %s, want the held repository's push %s", got, tip)
	}
	const ref = "refs/saasy/lease"
	lease, err := held.WriteLeaseCommit(ctx, []byte("{}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := held.MoveRefAtOrigin(ctx, ref, lease, ""); err != nil {
		t.Errorf("the lease's push: %v", err)
	}
	if got, err := held.RefAtOrigin(ctx, ref); err != nil || got != lease {
		t.Errorf("the lease's read = %q, %v; want %s", got, err, lease)
	}

	loose := Repo{Dir: testutil.NoHousekeeping(t, testutil.CloneOf(t, remote)), Name: "mayor", Email: "mayor@machine"}
	if err := loose.Fetch(ctx); err != nil {
		t.Errorf("a repository's fetch: %v", err)
	}
	next := commitFile(t, loose, "loose.md", "loose\n")
	if err := loose.Push(ctx); err != nil {
		t.Errorf("a repository's push: %v", err)
	}
	if got := rev(t, remote, "refs/heads/main"); got != next {
		t.Errorf("origin's main is at %s, want the repository's push %s", got, next)
	}
	if got, err := loose.RefAtOrigin(ctx, ref); err != nil || got != lease {
		t.Errorf("a repository's read of the lease = %q, %v; want %s", got, err, lease)
	}
}

// A Builder's repository whose remote is a folder: the daemon's checkout is
// cloned and fetched, the collected branch pushed, and origin asked for the
// ticket's branches, with no global config.
func TestABuilderRepositoryOfAFolderIsReachedWithNoGlobalConfig(t *testing.T) {
	f := newFixture(t)
	brokenHome(t, f.remote)
	ctx := t.Context()

	br := f.branch(t)
	f.builderCommit(t, "work.txt", "work", trailer(fixtureTicket))
	collected, err := f.repo.Collect(ctx, br)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if err := f.repo.Push(ctx, collected); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if got := rev(t, f.remote, "refs/heads/"+br.Name); got != collected.Tip {
		t.Errorf("origin has %s at %s, want %s", br.Name, got, collected.Tip)
	}
	if on, err := f.repo.OnOrigin(ctx, fixtureTicket); err != nil || strings.Join(on, " ") != br.Name {
		t.Errorf("OnOrigin = %v, %v; want %s", on, err, br.Name)
	}
	if err := f.repo.EnsureCheckout(ctx); err != nil {
		t.Errorf("the fetch into the checkout that is there: %v", err)
	}
}

// A remote that is a URL is still reached with the global config: its SSH
// command is the one the global config names, and every call that reaches the
// remote fails on it, a Builder's checkout from an SSH remote included.
func TestAURLRemoteStillReadsTheGlobalConfig(t *testing.T) {
	testutil.RequireGit(t)
	marker := sshHome(t)
	const url = "git@example.invalid:town/api.git"
	dir, other := testutil.GitRepoWithCommit(t), testutil.GitRepoWithCommit(t)
	testutil.Git(t, dir, "remote", "add", "origin", url)
	testutil.Git(t, other, "remote", "add", "origin", url)
	held := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: url}
	// A repository of its own: the keys in its own config would have the held
	// one's guard refuse it.
	loose := Repo{Dir: testutil.NoHousekeeping(t, other), Name: "mayor", Email: "mayor@machine"}
	root := t.TempDir()
	builder := BuilderRepo{Builder: "api", Remote: url, Checkout: filepath.Join(root, "checkouts", "api"), Clone: runClone(root, "api", 1)}

	for _, c := range []struct {
		what string
		call func() error
	}{
		{"Clone", func() error { return Clone(t.Context(), url, filepath.Join(t.TempDir(), "clone")) }},
		{"RemoteHead", func() error { _, err := RemoteHead(t.Context(), url, "main"); return err }},
		{"a held repository's fetch", func() error { return held.Fetch(t.Context()) }},
		{"a held repository's lease read", func() error { _, err := held.RefAtOrigin(t.Context(), "refs/saasy/lease"); return err }},
		{"a repository's fetch", func() error { return loose.Fetch(t.Context()) }},
		{"a repository's push", func() error { return loose.Push(t.Context()) }},
		{"a Builder repository's checkout", func() error { return builder.EnsureCheckout(t.Context()) }},
	} {
		if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		err := c.call()
		ran, _ := os.ReadFile(marker)
		if err == nil || !strings.Contains(string(ran), "example.invalid") {
			t.Errorf("%s of %s: %v; the global config's SSH command ran with %q, and was to run and fail the call", c.what, url, err, ran)
		}
	}
}
