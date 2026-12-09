//go:build integration

package vcs

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// collectLines is every line visit is handed, as "path:number:text".
func collectLines(t *testing.T, read func(visit func(AddedLine) error) error) []string {
	t.Helper()
	var got []string
	if err := read(func(l AddedLine) error {
		got = append(got, l.Path+":"+strconv.Itoa(l.Number)+":"+l.Text)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return got
}

// The lines a branch adds, each with its number at the branch's commit: an
// edited line whole, no deleted one, none of a file the base commit's
// attributes call binary or that holds a NUL, and a line that looks like a
// patch's header read as a line, in a file whose name git quotes.
func TestAddedLinesAreTheBranchsNewAndEditedLinesWithTheirNumbers(t *testing.T) {
	f := newFixture(t)
	f.seedFiles(t, map[string]string{
		".gitattributes": "*.dat -diff\n", "table.dat": "a\n", "logo.bin": "\x00\x01",
		"src/a.txt": "one\ntwo\nthree\n", "gone.txt": "bye\n", "same.txt": "kept\n",
	})
	br := f.branch(t)
	clone := f.repo.Clone
	quoted := "dir/new \"q\" é.txt"
	write(t, filepath.Join(clone, "src/a.txt"), "one\nTWO\nthree\nfour\n")
	write(t, filepath.Join(clone, quoted), "x\n+++ b/fake\n@@ -1 +1 @@\n-y\n")
	write(t, filepath.Join(clone, "end.txt"), "no newline")
	write(t, filepath.Join(clone, "table.dat"), "a\nb\n")
	write(t, filepath.Join(clone, "logo.bin"), "\x00\x02\nmore\n")
	// The branch's own attributes would hide its text files; the base's apply.
	write(t, filepath.Join(clone, ".gitattributes"), "*.dat -diff\n*.txt -diff\n")
	if err := os.Remove(filepath.Join(clone, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	c := f.collect(t, br)

	got := collectLines(t, func(visit func(AddedLine) error) error { return f.repo.AddedLines(t.Context(), c, visit) })
	want := []string{
		".gitattributes:2:*.txt -diff",
		quoted + ":1:x", quoted + ":2:+++ b/fake", quoted + ":3:@@ -1 +1 @@", quoted + ":4:-y",
		"end.txt:1:no newline",
		"src/a.txt:2:TWO", "src/a.txt:4:four",
	}
	if !slices.Equal(got, want) {
		t.Errorf("added lines:\n%q\nwant\n%q", got, want)
	}
	wrong := c
	wrong.Tip = c.Branch.Base
	if err := f.repo.AddedLines(t.Context(), wrong, func(AddedLine) error { return nil }); err == nil {
		t.Error("a commit other than the verified one must be refused")
	}

	// A repository's every line at a commit, from the tree with nothing in it,
	// by the attributes of the commit named; and the commit a name is at, and
	// where two histories meet.
	repo := Repo{Dir: testutil.NoHousekeeping(t, clone)}
	head, err := repo.CommitOf(t.Context(), "HEAD")
	if err != nil || head != c.Tip {
		t.Fatalf("HEAD is %s, %v; want %s", head, err, c.Tip)
	}
	every := collectLines(t, func(visit func(AddedLine) error) error {
		return repo.AddedLines(t.Context(), "", head, c.Branch.Base, visit)
	})
	if !slices.Contains(every, "same.txt:1:kept") || !slices.Contains(every, "src/a.txt:1:one") || slices.ContainsFunc(every, func(l string) bool { return strings.HasPrefix(l, "table.dat:") }) {
		t.Errorf("every line of the tree by the base's attributes: %q", every)
	}
	if every := collectLines(t, func(visit func(AddedLine) error) error { return repo.AddedLines(t.Context(), "", head, head, visit) }); slices.Contains(every, "same.txt:1:kept") {
		t.Errorf("by the branch's attributes its text files are binary: %q", every)
	}
	if fork, err := repo.ForkPoint(t.Context(), head, c.Branch.Base); err != nil || fork != c.Branch.Base {
		t.Errorf("the fork point is %s, %v; want the base", fork, err)
	}
	for _, name := range []string{"no-such-branch", "-p", ""} {
		if _, err := repo.CommitOf(t.Context(), name); err == nil {
			t.Errorf("%q names no commit", name)
		}
	}
}

// A file the branch moves adds every line it holds, since the patch is read
// with no rename detection; a file with CRLF line ends adds each line with
// its carriage return, as the commit holds it; a link adds its target, which
// is text of the tree; and a submodule adds the one line git writes for it,
// its commit's ID.
func TestAddedLinesOfAMovedFileACRLFFileALinkAndASubmodule(t *testing.T) {
	f := newFixture(t)
	f.seedFiles(t, map[string]string{"old.txt": "one\ntwo\n", "keep.txt": "kept\n"})
	br := f.branch(t)
	clone := f.repo.Clone
	if err := os.Rename(filepath.Join(clone, "old.txt"), filepath.Join(clone, "moved.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(clone, "crlf.txt"), "one\r\ntwo\r\n")
	if err := os.Symlink("keep.txt", filepath.Join(clone, "link")); err != nil {
		t.Fatal(err)
	}
	c := f.collect(t, br)

	got := collectLines(t, func(visit func(AddedLine) error) error { return f.repo.AddedLines(t.Context(), c, visit) })
	want := []string{"crlf.txt:1:one\r", "crlf.txt:2:two\r", "link:1:keep.txt", "moved.txt:1:one", "moved.txt:2:two"}
	if !slices.Equal(got, want) {
		t.Errorf("added lines:\n%q\nwant\n%q", got, want)
	}

	// A submodule, which a Builder's branch cannot carry past its collect, is
	// read where saasy scan reads a repository's lines.
	repo := Repo{Dir: testutil.NoHousekeeping(t, clone)}
	testutil.Git(t, clone, "update-index", "--add", "--cacheinfo", "160000,"+c.Tip+",module")
	testutil.Git(t, clone, "commit", "-q", "-m", "a submodule")
	head, err := repo.CommitOf(t.Context(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	got = collectLines(t, func(visit func(AddedLine) error) error { return repo.AddedLines(t.Context(), c.Tip, head, head, visit) })
	if want := []string{"module:1:Subproject commit " + c.Tip}; !slices.Equal(got, want) {
		t.Errorf("a submodule's added lines:\n%q\nwant\n%q", got, want)
	}
}
