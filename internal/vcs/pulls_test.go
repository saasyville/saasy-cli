package vcs

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A copy leaves out git's own folder and every agent folder, .gemini among
// them, each named once though the agent folders' list names .gemini too, in
// any letter case and with the code points HFS+ passes over, and nothing
// that only holds such a name in a longer one.
func TestACopyLeavesOutGitsFolderAndEachAgentFolderOnce(t *testing.T) {
	was := AgentFolders
	t.Cleanup(func() { AgentFolders = was })
	AgentFolders = append(slices.Clone(was), ".gemini")
	out := copyLeftOut()
	var want []string
	for _, name := range append([]string{".git", ".gemini"}, was...) {
		if !slices.Contains(want, foldName(name)) {
			want = append(want, foldName(name))
		}
	}
	if got := slices.Sorted(slices.Values(out)); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		t.Errorf("the names left out: %q; want git's folder, each agent folder, and .gemini, folded, once each: %q", out, want)
	}
	hfs := ".g" + string(rune(0x200c)) + "it/x"
	for _, path := range []string{".git/config", "a/.GIT/HEAD", hfs, ".claude/settings.json", "x/.Codex/y", "a/b/.agents/c", ".GEMINI/settings.json"} {
		if !leftOutOfCopy(path, out) {
			t.Errorf("%q is copied", path)
		}
	}
	for _, path := range []string{"CLAUDE.md", "AGENTS.md", ".gitmodules", ".gitattributes", "a/.github/x", "my.claude/x", ".claude.md"} {
		if leftOutOfCopy(path, out) {
			t.Errorf("%q is left out", path)
		}
	}
}

// A commit any folder of which, its top included, holds a HEAD beside an
// objects and a refs, or beside a commondir, in any letter case, is refused
// as git would take that folder for a repository, the folder named; a HEAD
// alone, or an objects and a refs with no HEAD, is not.
func TestAFolderGitWouldTakeForARepositoryIsRefused(t *testing.T) {
	for _, c := range []struct {
		paths  []string
		folder string
	}{
		{[]string{"README.md", "docs/HEAD", "docs/objects/aa/bbbb", "docs/refs/heads/main"}, "docs"},
		{[]string{"HEAD", "objects/aa/bbbb", "refs/heads/main", "src/x.go"}, ""},
		{[]string{"x/Head", "x/OBJECTS/y", "x/Refs/z"}, "x"},
		{[]string{"a/w/HEAD", "a/w/commondir"}, "a/w"},
	} {
		var entries []Entry
		for _, path := range c.paths {
			entries = append(entries, Entry{Path: path})
		}
		var like *RepositoryLikeError
		if err := repositoryLike("c0ffee", entries); !errors.As(err, &like) || like.Folder != c.folder || like.Commit != "c0ffee" {
			t.Errorf("%q: %v; want the folder %q refused", c.paths, err, c.folder)
		}
	}
	for _, paths := range [][]string{{"docs/HEAD", "docs/notes.md"}, {"docs/objects/x", "docs/refs/y"}, {"a/HEAD", "a/b/objects/x", "a/b/refs/y"}} {
		var entries []Entry
		for _, path := range paths {
			entries = append(entries, Entry{Path: path})
		}
		if err := repositoryLike("c0ffee", entries); err != nil {
			t.Errorf("%q: %v", paths, err)
		}
	}
}

// With the pulls folder a link, the removal of a ticket's folder removes
// nothing where the link leads, and says so.
func TestNothingIsRemovedThroughALinkAtThePullsFolder(t *testing.T) {
	elsewhere, pulls := t.TempDir(), filepath.Join(t.TempDir(), "pulls")
	if err := os.MkdirAll(filepath.Join(elsewhere, "ex-3f9a1c2", HistoryDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, pulls); err != nil {
		t.Fatal(err)
	}
	err := RemovePulls(filepath.Join(pulls, "ex-3f9a1c2"))
	if err == nil || !strings.Contains(err.Error(), "nothing is removed: "+pulls+" is not a folder of its own") {
		t.Errorf("RemovePulls through a link: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(elsewhere, "ex-3f9a1c2", HistoryDir)); err != nil {
		t.Errorf("the folder the link leads to lost the ticket's folder: %v", err)
	}
}

// The removal of a shadow's folder removes nothing through a link at the
// pulls folder or at its shadows folder, where the link leads, and says so;
// with both folders of their own it removes the shadow's folder whole, and
// one that is not there is no error. The merge's and the sweep's half is
// daemon's test of this name.
func TestNothingIsRemovedThroughALinkAtTheShadowsFolder(t *testing.T) {
	for _, at := range []string{"pulls", ShadowsDir} {
		elsewhere, pulls := t.TempDir(), filepath.Join(t.TempDir(), "pulls")
		link, held := pulls, filepath.Join(elsewhere, ShadowsDir, "ex-3f9a1c2", HistoryDir)
		if at == ShadowsDir {
			if err := os.Mkdir(pulls, 0o755); err != nil {
				t.Fatal(err)
			}
			link, held = filepath.Join(pulls, ShadowsDir), filepath.Join(elsewhere, "ex-3f9a1c2", HistoryDir)
		}
		if err := os.MkdirAll(held, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, link); err != nil {
			t.Fatal(err)
		}
		err := RemovePulls(filepath.Join(pulls, ShadowsDir, "ex-3f9a1c2"))
		if err == nil || !strings.Contains(err.Error(), "nothing is removed: "+link+" is not a folder of its own") {
			t.Errorf("RemovePulls through a link at %s: %v", at, err)
		}
		if _, err := os.Lstat(held); err != nil {
			t.Errorf("the folder the link at %s leads to lost the shadow's folder: %v", at, err)
		}
	}
	dir := filepath.Join(t.TempDir(), "pulls", ShadowsDir, "ex-3f9a1c2")
	if err := os.MkdirAll(filepath.Join(dir, HistoryDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RemovePulls(dir); err != nil {
		t.Errorf("RemovePulls of a shadow's folder: %v", err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the shadow's folder is there: %v", err)
	}
	if err := RemovePulls(dir); err != nil {
		t.Errorf("RemovePulls of a shadow's folder that is not there: %v", err)
	}
}

// A later round's copy takes the pull request's text of the ticket's newest
// copy that holds one, and none where no copy does.
func TestARoundsCopyTakesTheNewestCopysText(t *testing.T) {
	dir := t.TempDir()
	if PullText(dir) != nil {
		t.Error("a folder with no copy gave a text")
	}
	older, newer, none := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	for commit, text := range map[string]string{older: "older", newer: "newer"} {
		if err := os.MkdirAll(filepath.Join(dir, commit), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, commit, CopyText), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, none, CopyTree), 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(filepath.Join(dir, older, CopyText), now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := string(PullText(dir)); got != "newer" {
		t.Errorf("PullText = %q, want the newest copy's", got)
	}
}

// The sweep of a ticket's folder removes a half-made copy or history last
// changed before its time, and leaves a newer one, a copy, and the history;
// a ticket's folder is removed whole, and one that is not there is no error.
func TestHalfMadeCopiesAreSweptAndATicketsFolderRemovedWhole(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ex-3f9a1c2")
	stale, fresh, copied := filepath.Join(dir, stagedPrefix+"1"), filepath.Join(dir, stagedPrefix+"2"), filepath.Join(dir, strings.Repeat("a", 40))
	for _, folder := range []string{stale, fresh, copied, filepath.Join(dir, HistoryDir)} {
		if err := os.MkdirAll(filepath.Join(folder, CopyTree), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	for _, folder := range []string{stale, copied} {
		if err := os.Chtimes(folder, now.Add(-2*time.Hour), now.Add(-2*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := SweepHalfMade(dir, now.Add(-time.Hour))
	if err != nil || !slices.Equal(removed, []string{filepath.Base(stale)}) {
		t.Errorf("SweepHalfMade = %q, %v; want the stale staging folder alone", removed, err)
	}
	there := func(path string) bool {
		_, err := os.Lstat(path)
		return err == nil
	}
	for _, folder := range []string{fresh, copied, filepath.Join(dir, HistoryDir)} {
		if !there(folder) {
			t.Errorf("the sweep removed %s", folder)
		}
	}
	if err := RemovePulls(dir); err != nil || there(dir) {
		t.Errorf("RemovePulls: %v; the folder is there: %v", err, there(dir))
	}
	if err := RemovePulls(dir); err != nil {
		t.Errorf("RemovePulls of a folder that is not there: %v", err)
	}
}
