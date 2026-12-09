//go:build integration

package vcs

import (
	"io"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// Everything a push would send beyond the base is visited: each commit's own
// text, and each file a commit adds or changes, including one that a later
// commit deletes again and one that comes in through a merge.
func TestEachWrittenVisitsEveryCommitAndEveryChangedFile(t *testing.T) {
	f := newFixture(t)
	br := f.branch(t)
	clone := f.repo.Clone

	first := f.builderCommit(t, "kept.txt", "add kept", trailer(fixtureTicket))
	write(t, filepath.Join(clone, "gone.txt"), "written and then removed\n")
	testutil.Git(t, clone, "add", "gone.txt")
	testutil.Git(t, clone, "commit", "-q", "-m", "add gone", "-m", trailer(fixtureTicket))
	second := rev(t, clone, "HEAD")
	testutil.Git(t, clone, "rm", "-q", "gone.txt")
	testutil.Git(t, clone, "commit", "-q", "-m", "remove gone", "-m", trailer(fixtureTicket))
	// A side branch, merged in: its file enters through the merge's parent.
	testutil.Git(t, clone, "checkout", "-q", "-b", "side", first)
	write(t, filepath.Join(clone, "side.txt"), "from the side branch\n")
	testutil.Git(t, clone, "add", "side.txt")
	testutil.Git(t, clone, "commit", "-q", "-m", "side work", "-m", trailer(fixtureTicket))
	side := rev(t, clone, "HEAD")
	testutil.Git(t, clone, "checkout", "-q", br.Name)
	testutil.Git(t, clone, "merge", "-q", "--no-ff", "-m", "merge side", "-m", trailer(fixtureTicket), "side")
	testutil.Git(t, clone, "branch", "-q", "-D", "side")

	c, err := f.repo.Collect(t.Context(), br)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	type seen struct{ commit, path, content string }
	var all []seen
	err = f.repo.EachWritten(t.Context(), c, func(w Written, content io.Reader) error {
		raw, err := io.ReadAll(content)
		all = append(all, seen{w.Commit, w.Path, string(raw)})
		return err
	})
	if err != nil {
		t.Fatalf("EachWritten: %v", err)
	}

	files := map[string]seen{}
	commits := map[string]string{}
	for _, s := range all {
		if s.path == "" {
			commits[s.commit] = s.content
		} else {
			files[s.path] = s
		}
	}
	if len(commits) != len(c.Commits) {
		t.Errorf("visited the text of %d commits, the branch has %d", len(commits), len(c.Commits))
	}
	if text := commits[second]; !strings.Contains(text, "add gone") || !strings.Contains(text, "author ") {
		t.Errorf("a commit's text is its headers and its message, got %q", text)
	}
	var paths []string
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	if got := strings.Join(paths, " "); got != "gone.txt kept.txt side.txt" {
		t.Errorf("visited files %q, want the kept file, the one deleted again, and the merged one", got)
	}
	if s := files["gone.txt"]; s.commit != second || s.content != "written and then removed\n" {
		t.Errorf("a file a later commit deletes is still visited where it was written: %+v", s)
	}
	if s := files["side.txt"]; s.commit != side || s.content != "from the side branch\n" {
		t.Errorf("a merged branch's file is visited at the commit that wrote it: %+v", s)
	}
	if _, base := files["README.md"]; base {
		t.Error("a file of the base commit is not something the branch wrote")
	}

	// Only a branch Collect verified is read.
	wrong := c
	wrong.Tip = br.Base
	if err := f.repo.EachWritten(t.Context(), wrong, func(Written, io.Reader) error { return nil }); err == nil {
		t.Error("a commit other than the verified one must be refused")
	}
}
