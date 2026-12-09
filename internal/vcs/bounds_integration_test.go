//go:build integration

package vcs

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// A lease's commit has no parent, a tree holding lease.json alone at mode
// 100644, and the message "saasy: the daemon lease"; its file is read back at
// 65,536 bytes and refused at 65,537, and a lease tree holding a second file
// is refused.
func TestALeaseCommitIsOneFileWithNoParentReadUpTo64KiB(t *testing.T) {
	remote, _, _ := seededRemote(t)
	r := leaseClone(t, remote)
	ctx := t.Context()
	full := bytes.Repeat([]byte("x"), 65536)
	lease, err := r.WriteLeaseCommit(ctx, full)
	if err != nil {
		t.Fatal(err)
	}
	if got := testutil.GitOut(t, r.Dir, "log", "-1", "--format=%P|%B", lease); got != "|saasy: the daemon lease" {
		t.Errorf("the lease's commit's parents and message: %q", got)
	}
	if got := testutil.GitOut(t, r.Dir, "ls-tree", lease); !strings.HasPrefix(got, "100644 blob ") || !strings.HasSuffix(got, "\t"+LeaseFile) || strings.Contains(got, "\n") {
		t.Errorf("the lease's tree: %q", got)
	}
	if raw, err := r.ReadLeaseCommit(ctx, lease); err != nil || !bytes.Equal(raw, full) {
		t.Errorf("a lease of 65,536 bytes read back: %d bytes, %v", len(raw), err)
	}
	crafted := func(lines string, content []byte) string {
		t.Helper()
		blob, err := r.gitIn(ctx, content, "hash-object", "-w", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		tree, err := r.gitIn(ctx, []byte(strings.ReplaceAll(lines, "<blob>", strings.TrimSpace(blob))), "mktree")
		if err != nil {
			t.Fatal(err)
		}
		commit, err := r.git(ctx, "commit-tree", strings.TrimSpace(tree), "-m", "saasy: the daemon lease")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(commit)
	}
	one := "100644 blob <blob>\t" + LeaseFile + "\n"
	if _, err := r.ReadLeaseCommit(ctx, crafted(one, append(full, 'x'))); err == nil || !strings.Contains(err.Error(), "65537 bytes, over the 65536 allowed") {
		t.Errorf("a lease of 65,537 bytes: %v", err)
	}
	var notLease *NotLeaseCommitError
	if _, err := r.ReadLeaseCommit(ctx, crafted(one+"100644 blob <blob>\tsecond\n", []byte("x\n"))); !errors.As(err, &notLease) {
		t.Errorf("a lease tree with a second file: %v", err)
	}
}

// fastImport makes n commits with git's fast-import in the repository r, on
// the branch ref, each changing nothing, the first a child of from, and
// returns the last.
func fastImport(t *testing.T, r Repo, ref, from string, n int) string {
	t.Helper()
	var stream strings.Builder
	for i := range n {
		message := fmt.Sprintf("commit %d", i)
		fmt.Fprintf(&stream, "commit %s\ncommitter t <t@example.invalid> %d +0000\ndata %d\n%s\n", ref, 1700000000+i, len(message), message)
		if i == 0 {
			fmt.Fprintf(&stream, "from %s\n", from)
		}
		stream.WriteString("\n")
	}
	if _, err := r.gitIn(t.Context(), []byte(stream.String()), "fast-import", "--quiet"); err != nil {
		t.Fatal(err)
	}
	return rev(t, r.Dir, ref)
}

// The take's two reads of a session's branch: NewCommits lists a tip 1,000
// commits past the branch and refuses one 1,001 past, and MergeBases gives a
// criss-cross's 8 bases and refuses one of 9. The take's own refusal of each
// is ticket's TestATakeRefusesATip1001CommitsPastOr9MergeBases.
func TestNewCommitsListsAtMost1000AndMergeBasesAtMost8(t *testing.T) {
	remote, _, commit := seededRemote(t)
	r := leaseClone(t, remote)
	ctx := t.Context()
	tip := fastImport(t, r, "refs/heads/far", commit, 1001)
	if commits, err := r.NewCommits(ctx, rev(t, r.Dir, tip+"~1")); err != nil || len(commits) != 1000 {
		t.Errorf("a tip 1,000 commits past the branch: %d commits, %v", len(commits), err)
	}
	if _, err := r.NewCommits(ctx, tip); err == nil || !strings.Contains(err.Error(), "more than 1000 commits") {
		t.Errorf("a tip 1,001 commits past the branch: %v", err)
	}

	for _, n := range []int{8, 9} {
		_, seed, _ := seededRemote(t)
		testutil.CrissCross(t, seed, n, 0, "a.json", "ours\n", "theirs\n")
		bases, err := Repo{Dir: testutil.NoHousekeeping(t, seed)}.MergeBases(ctx, rev(t, seed, "ours"))
		var many *ManyMergeBasesError
		switch {
		case n == 8 && (err != nil || len(bases) != 8):
			t.Errorf("8 merge bases: %v, %v", bases, err)
		case n == 9 && (!errors.As(err, &many) || many.Bases != 9):
			t.Errorf("9 merge bases: %v", err)
		}
	}
}

// The held repository's guard refuses a grafts file or a shallow file that
// holds anything, or that is a folder, and takes either empty and plain; it
// takes an empty plain alternates file; it refuses a file under remotes/ or
// branches/, and a FIFO in the git folder.
func TestTheGuardTakesAnEmptyGraftsShallowOrAlternatesAndRefusesTheRest(t *testing.T) {
	remote, _, _ := seededRemote(t)
	r := leaseClone(t, remote)
	gitDir := filepath.Join(r.Dir, ".git")
	file := func(content string) func(path string) error {
		return func(path string) error { return os.WriteFile(path, []byte(content), 0o644) }
	}
	folder := func(path string) error { return os.Mkdir(path, 0o755) }
	fifo := func(path string) error { return syscall.Mkfifo(path, 0o644) }
	for _, c := range []struct {
		name  string
		path  string
		plant func(string) error
		taken bool
	}{
		{"grafts holding a line", "info/grafts", file(strings.Repeat("a", 40) + "\n"), false},
		{"grafts empty", "info/grafts", file(""), true},
		{"grafts a folder", "info/grafts", folder, false},
		{"shallow holding a line", "shallow", file(strings.Repeat("a", 40) + "\n"), false},
		{"shallow empty", "shallow", file(""), true},
		{"shallow a folder", "shallow", folder, false},
		{"alternates empty", "objects/info/alternates", file(""), true},
		{"a file under remotes/", "remotes/origin", file("URL: " + remote + "\n"), false},
		{"a file under branches/", "branches/origin", file(remote + "\n"), false},
		{"a FIFO", "planted-fifo", fifo, false},
	} {
		path := filepath.Join(gitDir, filepath.FromSlash(c.path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := c.plant(path); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if err := r.Guard(t.Context()); (err == nil) != c.taken {
			t.Errorf("%s: %v, want taken %v", c.name, err, c.taken)
		}
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := r.Guard(t.Context()); err != nil {
			t.Fatalf("the guard once %s is gone: %v", c.name, err)
		}
	}
}
