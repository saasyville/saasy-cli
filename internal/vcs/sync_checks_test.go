//go:build integration

package vcs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// A file this side of a merge deleted and the other changed is taken out of
// the work tree through the repository's folder held open, each folder on its
// path opened as a plain one: a link put on a folder of the path while the
// merge runs is refused, the file it leads to stays, and the merge is aborted
// with the path named, for the studio's callback of the two sides and the
// records' of the merge bases alike. With no link, the file goes.
func TestAMergeTakesOutAFileThisSideDeletedNeverThroughALink(t *testing.T) {
	testutil.RequireGit(t)
	for _, tc := range []struct {
		name  string
		based bool
		link  bool
	}{
		{"the two sides, a link on the way", false, true},
		{"the merge bases, a link on the way", true, true},
		{"the two sides, no link", false, false},
		{"the merge bases, no link", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote := testutil.BareRemote(t)
			seed := testutil.CloneOf(t, remote)
			write(t, filepath.Join(seed, "a.json"), "base\n")
			write(t, filepath.Join(seed, "sub", "old.json"), "base\n")
			testutil.Git(t, seed, "add", "-A")
			testutil.Git(t, seed, "commit", "-q", "-m", "base")
			testutil.Git(t, seed, "push", "-q", "origin", "main")
			dir := filepath.Join(t.TempDir(), "clone")
			if err := Clone(t.Context(), remote, dir); err != nil {
				t.Fatal(err)
			}
			r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
			// This side deletes sub/old.json; the other changes it. Both change
			// a.json, which git lists first.
			write(t, filepath.Join(dir, "a.json"), "ours\n")
			testutil.Git(t, dir, "rm", "-q", "sub/old.json")
			testutil.Git(t, dir, "add", "-A")
			testutil.Git(t, dir, "commit", "-q", "-m", "ours")
			head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
			write(t, filepath.Join(seed, "a.json"), "theirs\n")
			write(t, filepath.Join(seed, "sub", "old.json"), "theirs\n")
			testutil.Git(t, seed, "commit", "-q", "-am", "theirs")
			testutil.Git(t, seed, "push", "-q", "origin", "main")

			// A session's link, put on sub while the merge settles a.json,
			// leads to a folder of its own choosing that holds a file of the
			// same name.
			victim := t.TempDir()
			write(t, filepath.Join(victim, "old.json"), "keep this file\n")
			plant := func(p string) {
				if !tc.link || p != "a.json" {
					return
				}
				if err := os.Rename(filepath.Join(dir, "sub"), filepath.Join(t.TempDir(), "sub")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(victim, filepath.Join(dir, "sub")); err != nil {
					t.Fatal(err)
				}
			}
			var onConflict OnConflict = SidesFunc(func(p string, _, _ []byte) ([]byte, []string, error) {
				plant(p)
				return nil, nil, nil
			})
			if tc.based {
				onConflict = ConflictFunc(func(p string, _ *Bases, _, _ []byte) ([]byte, []string, error) {
					plant(p)
					return nil, nil, nil
				})
			}
			res, err := r.Pull(t.Context(), onConflict)

			if got, rerr := os.ReadFile(filepath.Join(victim, "old.json")); rerr != nil || string(got) != "keep this file\n" {
				t.Errorf("the file the link leads to: %q, %v", got, rerr)
			}
			if !tc.link {
				if err != nil || strings.Join(res.Conflicts, ",") != "a.json,sub/old.json" {
					t.Fatalf("Pull: %+v, %v", res, err)
				}
				if _, err := os.Lstat(filepath.Join(dir, "sub", "old.json")); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("sub/old.json, which this side deleted, is in the work tree after the merge: %v", err)
				}
				if status := testutil.GitOut(t, dir, "status", "--porcelain"); status != "" {
					t.Errorf("the tree after the merge:\n%s", status)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "a link was found on the way to "+strconv.Quote("sub/old.json")) {
				t.Fatalf("Pull over a link on the way: %+v, %v", res, err)
			}
			if strings.Contains(err.Error(), "could not be put back") {
				t.Errorf("the merge was not aborted: %v", err)
			}
			if now := testutil.GitOut(t, dir, "rev-parse", "HEAD"); now != head {
				t.Errorf("the branch moved from %s to %s", head, now)
			}
			if _, err := os.Lstat(filepath.Join(dir, ".git", "MERGE_HEAD")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a merge is still in progress: %v", err)
			}
		})
	}
}

// A file both sides changed whose name holds a space, or a byte past ASCII,
// which git's text output quotes, is settled whole, as any other, by the
// studio's callback of the two sides and the records' of the merge bases
// alike: the pieces that text splits its name into, files of this side's,
// one with an uncommitted edit and one untracked, are left as they were. So
// are the files a name holding a glob's characters would match as a pattern.
func TestAMergeSettlesANameWithASpaceOrABytePastASCIIWhole(t *testing.T) {
	testutil.RequireGit(t)
	for _, tc := range []struct {
		name, file        string
		edited, untracked string
		based             bool
	}{
		{"a space, the two sides", "a b.md", "a", "b.md", false},
		{"a space, the merge bases", "a b.md", "a", "b.md", true},
		{"a byte past ASCII, the two sides", "a é.md", `"a`, `\303\251.md"`, false},
		{"a byte past ASCII, the merge bases", "a é.md", `"a`, `\303\251.md"`, true},
		{"a glob's characters", "a*.md", "ab.md", "ac.md", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote := testutil.BareRemote(t)
			seed := testutil.CloneOf(t, remote)
			write(t, filepath.Join(seed, tc.file), "base\n")
			write(t, filepath.Join(seed, tc.edited), "committed\n")
			testutil.Git(t, seed, "add", "-A")
			testutil.Git(t, seed, "commit", "-q", "-m", "base")
			testutil.Git(t, seed, "push", "-q", "origin", "main")
			dir := filepath.Join(t.TempDir(), "clone")
			if err := Clone(t.Context(), remote, dir); err != nil {
				t.Fatal(err)
			}
			r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
			write(t, filepath.Join(dir, tc.file), "ours\n")
			testutil.Git(t, dir, "commit", "-q", "-am", "ours")
			write(t, filepath.Join(seed, tc.file), "theirs\n")
			testutil.Git(t, seed, "commit", "-q", "-am", "theirs")
			testutil.Git(t, seed, "push", "-q", "origin", "main")
			write(t, filepath.Join(dir, tc.edited), "edited\n")
			write(t, filepath.Join(dir, tc.untracked), "untracked\n")

			var settled []string
			var onConflict OnConflict = SidesFunc(func(p string, ours, theirs []byte) ([]byte, []string, error) {
				settled = append(settled, p+": "+string(ours)+string(theirs))
				return nil, nil, nil
			})
			if tc.based {
				onConflict = ConflictFunc(func(p string, _ *Bases, ours, theirs []byte) ([]byte, []string, error) {
					settled = append(settled, p+": "+string(ours)+string(theirs))
					return nil, nil, nil
				})
			}
			res, err := r.Pull(t.Context(), onConflict)
			if err != nil || !slices.Equal(res.Conflicts, []string{tc.file}) || !slices.Equal(settled, []string{tc.file + ": ours\ntheirs\n"}) {
				t.Fatalf("Pull: %+v, %v; the callback was given %q", res, err, settled)
			}
			for file, want := range map[string]string{tc.file: "ours\n", tc.edited: "edited\n", tc.untracked: "untracked\n"} {
				if got, err := os.ReadFile(filepath.Join(dir, file)); err != nil || string(got) != want {
					t.Errorf("%s after the merge: %q, %v; want %q", file, got, err, want)
				}
			}
			if parents := strings.Fields(testutil.GitOut(t, dir, "rev-list", "--parents", "-n", "1", "HEAD")); len(parents) != 3 {
				t.Errorf("HEAD is no merge commit: %v", parents)
			}
			if committed := testutil.GitOut(t, dir, "show", "HEAD:"+tc.edited); committed != "committed" {
				t.Errorf("the merge committed the uncommitted edit: %q", committed)
			}
			if tracked := testutil.GitOut(t, dir, "ls-files", "--", ":(literal)"+tc.untracked); tracked != "" {
				t.Errorf("the merge took the untracked file in: %q", tracked)
			}
		})
	}
}

// The content a callback returns is written through the repository's folder
// held open, each folder on its path opened as a plain one: a link put on a
// folder of the path while the merge runs is refused, the file it leads to
// stays, and the merge is aborted with the path named. With no link, the
// content is put in place as before, a plain file of mode 0644, and
// committed.
func TestAMergeWritesACallbacksContentNeverThroughALink(t *testing.T) {
	testutil.RequireGit(t)
	for _, link := range []bool{true, false} {
		t.Run(fmt.Sprintf("link %v", link), func(t *testing.T) {
			remote := testutil.BareRemote(t)
			seed := testutil.CloneOf(t, remote)
			write(t, filepath.Join(seed, "sub", "x.json"), "base\n")
			testutil.Git(t, seed, "add", "-A")
			testutil.Git(t, seed, "commit", "-q", "-m", "base")
			testutil.Git(t, seed, "push", "-q", "origin", "main")
			dir := filepath.Join(t.TempDir(), "clone")
			if err := Clone(t.Context(), remote, dir); err != nil {
				t.Fatal(err)
			}
			r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true, Origin: remote}
			write(t, filepath.Join(dir, "sub", "x.json"), "ours\n")
			testutil.Git(t, dir, "commit", "-q", "-am", "ours")
			head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
			write(t, filepath.Join(seed, "sub", "x.json"), "theirs\n")
			testutil.Git(t, seed, "commit", "-q", "-am", "theirs")
			testutil.Git(t, seed, "push", "-q", "origin", "main")

			victim := t.TempDir()
			write(t, filepath.Join(victim, "x.json"), "keep this file\n")
			res, err := r.Pull(t.Context(), ConflictFunc(func(p string, _ *Bases, _, _ []byte) ([]byte, []string, error) {
				if link {
					if err := os.Rename(filepath.Join(dir, "sub"), filepath.Join(t.TempDir(), "sub")); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(victim, filepath.Join(dir, "sub")); err != nil {
						t.Fatal(err)
					}
				}
				return []byte("merged\n"), nil, nil
			}))

			if got, rerr := os.ReadFile(filepath.Join(victim, "x.json")); rerr != nil || string(got) != "keep this file\n" {
				t.Errorf("the file the link leads to: %q, %v", got, rerr)
			}
			if link {
				if err == nil || !strings.Contains(err.Error(), "a link was found on the way to "+strconv.Quote("sub/x.json")) || strings.Contains(err.Error(), "could not be put back") {
					t.Fatalf("Pull over a link on the way: %+v, %v", res, err)
				}
				if now := testutil.GitOut(t, dir, "rev-parse", "HEAD"); now != head {
					t.Errorf("the branch moved from %s to %s", head, now)
				}
				if _, err := os.Lstat(filepath.Join(dir, ".git", "MERGE_HEAD")); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("a merge is still in progress: %v", err)
				}
				return
			}
			if err != nil || len(res.Conflicts) != 0 || !res.Updated {
				t.Fatalf("Pull: %+v, %v", res, err)
			}
			if info, err := os.Lstat(filepath.Join(dir, "sub", "x.json")); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o644 {
				t.Errorf("the merged file: %v, %v", info, err)
			}
			if committed := testutil.GitOut(t, dir, "show", "HEAD:sub/x.json"); committed != "merged" {
				t.Errorf("the merge committed %q", committed)
			}
			if status := testutil.GitOut(t, dir, "status", "--porcelain"); status != "" {
				t.Errorf("the tree after the merge:\n%s", status)
			}
		})
	}
}

// The one-folder and one-file reads take a folder by its count of entries: a
// tree past the whole-tree reader's bytes, of names a folder holds, is read
// on their path, and TreeAt still refuses it; a tree of more entries than the
// bound is refused on their path as a TreeBoundError naming the folder and
// the bound. A file past its own bound stays refused by its bytes.
func TestAFolderOnAReadsPathIsBoundedByItsEntriesNotItsBytes(t *testing.T) {
	testutil.RequireGit(t)
	dir := testutil.GitRepoWithCommit(t)
	r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true}
	blob, err := r.gitIn(t.Context(), []byte("x\n"), "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	blob = strings.TrimSpace(blob)
	mktree := func(lines string) string {
		t.Helper()
		out, err := r.gitIn(t.Context(), []byte(lines), "mktree")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	files := func(n int, name string) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "100644 blob %s\t"+name+"\n", blob, i)
		}
		return mktree(b.String())
	}
	// Twenty thousand entries of 63-byte names, near two million bytes.
	wide := files(20000, "%060d.md")
	full := files(maxTreeEntries+1, "%06d")
	top := mktree(fmt.Sprintf("040000 tree %s\twide\n040000 tree %s\tfull\n", wide, full))
	commit, err := r.git(t.Context(), "commit-tree", top, "-m", "folders")
	if err != nil {
		t.Fatal(err)
	}
	commit = strings.TrimSpace(commit)

	if _, err := r.TreeAt(t.Context(), commit); err == nil || !strings.Contains(err.Error(), "over the 1048576 allowed") {
		t.Errorf("the whole tree, a folder past its bytes: %v", err)
	}
	if entries, err := r.FolderAt(t.Context(), commit, "wide"); err != nil || len(entries) != 20000 {
		t.Errorf("a folder past the whole-tree reader's bytes: %d entries, %v", len(entries), err)
	}
	name := fmt.Sprintf("wide/%060d.md", 7)
	if raw, err := r.FileAt(t.Context(), commit, name, 1<<10); err != nil || string(raw) != "x\n" {
		t.Errorf("a file in it: %q, %v", raw, err)
	}
	var big *TooLargeError
	if _, err := r.FileAt(t.Context(), commit, name, 1); !errors.As(err, &big) || big.Path != name || big.Max != 1 {
		t.Errorf("a file past its own bound: %v", err)
	}
	_, folderErr := r.FolderAt(t.Context(), commit, "full")
	_, fileErr := r.FileAt(t.Context(), commit, "full/000001", 1<<10)
	for _, err := range []error{folderErr, fileErr} {
		var bound *TreeBoundError
		if !errors.As(err, &bound) || bound.Folder != "full" || bound.Max != maxTreeEntries || bound.Commit != commit ||
			!strings.Contains(err.Error(), `the folder "full"`) || !strings.Contains(err.Error(), "more than 65536 entries") {
			t.Errorf("a folder past the entries' bound: %v", err)
		}
	}
}

// A path the index holds unmerged, whatever left it, is read whole by the
// look before a pull, and named written out by it and by the read of what is
// staged.
func TestAnUnmergedPathIsReadWholeAndNamedWrittenOut(t *testing.T) {
	testutil.RequireGit(t)
	dir := testutil.GitRepoWithCommit(t)
	r := Repo{Dir: dir, Held: true}
	// A variation selector, which Go's %q leaves as it is.
	selector := string(rune(0xfe0f))
	name := "a " + selector + ".md"
	blob := testutil.GitOut(t, dir, "rev-parse", "HEAD:README.md")
	if _, err := r.gitIn(t.Context(), []byte(fmt.Sprintf("100644 %[1]s 1\t%[2]s\n100644 %[1]s 2\t%[2]s\n100644 %[1]s 3\t%[2]s\n", blob, name)), "update-index", "--index-info"); err != nil {
		t.Fatal(err)
	}
	inErr := r.NothingInProgress(t.Context())
	var ip *InProgressError
	if !errors.As(inErr, &ip) || ip.What != "a conflict" || !slices.Equal(ip.Unmerged, []string{name}) {
		t.Fatalf("an unmerged path: %v", inErr)
	}
	_, stagedErr := r.Staged(t.Context(), "")
	for _, err := range []error{inErr, stagedErr} {
		if err == nil || strings.Contains(err.Error(), selector) || !strings.Contains(err.Error(), `"a `+"\\"+`u{fe0f}.md" unmerged`) {
			t.Errorf("%v", err)
		}
	}
}

// One folder of a commit is listed from the trees on its path alone, each
// held to its ID: its files, links, and submodules, and its folders unopened.
// A commit the whole-tree reader refuses for a folder elsewhere, nested past
// its bound, is read all the same; a folder the commit lacks lists nothing;
// a path that is no plain one, or deeper than the bound, is refused.
func TestAFolderIsListedAtACommitFromTheTreesOnItsPathAlone(t *testing.T) {
	testutil.RequireGit(t)
	dir := testutil.GitRepoWithCommit(t)
	first := testutil.GitOut(t, dir, "rev-parse", "HEAD")
	write(t, filepath.Join(dir, "a", "b", "file.md"), "x\n")
	write(t, filepath.Join(dir, "a", "b", "sub", "inner.md"), "y\n")
	if err := os.Symlink("../../README.md", filepath.Join(dir, "a", "b", "link")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "deep", filepath.FromSlash(strings.Repeat("d/", maxTreeDepth+1)), "file"), "z\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+first+",a/b/module")
	testutil.Git(t, dir, "commit", "-q", "-m", "folders")
	head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
	r := Repo{Dir: dir, Held: true}

	// The control: the whole tree is past the reader's bound.
	if _, err := r.TreeAt(t.Context(), head); err == nil || !strings.Contains(err.Error(), "nested more than") {
		t.Fatalf("the whole tree, a folder nested past the bound: %v", err)
	}
	entries, err := r.FolderAt(t.Context(), head, "a/b")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Entry{}
	for _, e := range entries {
		got[e.Path] = e
	}
	if len(got) != 4 || !got["a/b/file.md"].Regular() || got["a/b/link"].Mode != "120000" || got["a/b/link"].Type != "blob" ||
		got["a/b/module"].Type != "commit" || got["a/b/module"].Object != first || got["a/b/sub"].Type != "tree" || got["a/b/sub"].Mode != "40000" {
		t.Errorf("a/b = %+v", entries)
	}
	if raw, err := r.Blob(t.Context(), got["a/b/file.md"], 1<<10); err != nil || string(raw) != "x\n" {
		t.Errorf("a file read by its entry: %q, %v", raw, err)
	}
	if _, err := r.Blob(t.Context(), got["a/b/sub"], 1<<10); err == nil {
		t.Error("a folder was read as a file")
	}
	if top, err := r.FolderAt(t.Context(), head, ""); err != nil || len(top) != 3 || top[0].Path != "README.md" || top[1].Path != "a" || top[1].Type != "tree" || top[2].Path != "deep" {
		t.Errorf("the top = %+v, %v", top, err)
	}
	for _, lacked := range []string{"no/such", "README.md", "README.md/x", "a/b/file.md", "a/b/link"} {
		if entries, err := r.FolderAt(t.Context(), head, lacked); err != nil || entries != nil {
			t.Errorf("%s, which the commit holds as no folder: %+v, %v", lacked, entries, err)
		}
	}
	for _, refused := range []string{"a//b", "a/b/", "/a", "../a", "a/./b", strings.Repeat("d/", maxTreeDepth) + "d"} {
		if _, err := r.FolderAt(t.Context(), head, refused); err == nil {
			t.Errorf("%q was listed", refused)
		}
	}

	// A tree on the path whose object holds another tree's bytes is refused
	// for its ID; a folder off that path is read all the same.
	object := func(id string) string { return filepath.Join(dir, ".git", "objects", id[:2], id[2:]) }
	forged, other := testutil.GitOut(t, dir, "rev-parse", head+":a/b"), testutil.GitOut(t, dir, "rev-parse", head+":a/b/sub")
	raw, err := os.ReadFile(object(other))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(object(forged)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(object(forged), raw, 0o444); err != nil {
		t.Fatal(err)
	}
	var oe *ObjectError
	if _, err := r.FolderAt(t.Context(), head, "a/b"); !errors.As(err, &oe) {
		t.Errorf("a forged tree on the path: %v", err)
	}
	if entries, err := r.FolderAt(t.Context(), head, "deep"); err != nil || len(entries) != 1 || entries[0].Path != "deep/d" {
		t.Errorf("a folder off the forged tree's path: %+v, %v", entries, err)
	}
}

// A checked commit's check sees what the index holds once every change is
// staged, and nothing outside the folder it asks for; its refusal undoes the
// staging and commits nothing, the files staying in the work tree; and what
// it saw is what is committed, whatever is written in the work tree after.
func TestACheckedCommitHoldsWhatItsCheckSawStagedOrNothing(t *testing.T) {
	testutil.RequireGit(t)
	dir := filepath.Join(t.TempDir(), "studio")
	if err := Init(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	r := Repo{Dir: dir, Name: "mayor", Email: "mayor@machine", Held: true}
	write(t, filepath.Join(dir, "notes", "a.md"), "a\n")
	write(t, filepath.Join(dir, "notes", "deep", "b.md"), "b\n")
	write(t, filepath.Join(dir, "notesmore", "c.md"), "c\n")
	write(t, filepath.Join(dir, "other.md"), "o\n")

	var seen []Entry
	made, err := r.CommitChecked(t.Context(), "first", func(ctx context.Context) error {
		var err error
		seen, err = r.Staged(ctx, "notes")
		return err
	})
	if err != nil || !made {
		t.Fatalf("the first checked commit: %v, %v", made, err)
	}
	if len(seen) != 2 || seen[0].Path != "notes/a.md" || seen[1].Path != "notes/deep/b.md" || seen[0].Mode != "100644" || !seen[0].Regular() ||
		seen[0].Object != testutil.GitOut(t, dir, "hash-object", "notes/a.md") || seen[1].Object != testutil.GitOut(t, dir, "hash-object", "notes/deep/b.md") {
		t.Errorf("staged in notes: %+v", seen)
	}
	if again, err := r.Staged(t.Context(), "notes/"); err != nil || len(again) != 2 {
		t.Errorf("the folder written with its slash: %+v, %v", again, err)
	}
	if all, err := r.Staged(t.Context(), ""); err != nil || len(all) != 4 {
		t.Errorf("the whole index: %+v, %v", all, err)
	}

	head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
	write(t, filepath.Join(dir, "notes", "a.md"), "changed\n")
	write(t, filepath.Join(dir, "notes", "new.md"), "new\n")
	refused := errors.New("refused by the check")
	made, err = r.CommitChecked(t.Context(), "second", func(context.Context) error { return refused })
	if made || !errors.Is(err, refused) {
		t.Fatalf("a refused check: %v, %v", made, err)
	}
	if now := testutil.GitOut(t, dir, "rev-parse", "HEAD"); now != head {
		t.Errorf("a refused check committed %s", now)
	}
	if staged := testutil.GitOut(t, dir, "diff", "--cached", "--name-only"); staged != "" {
		t.Errorf("a refused check left staged:\n%s", staged)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "notes", "a.md")); err != nil || string(got) != "changed\n" {
		t.Errorf("the work tree after a refused check: %q, %v", got, err)
	}

	made, err = r.CommitChecked(t.Context(), "third", func(ctx context.Context) error {
		write(t, filepath.Join(dir, "notes", "a.md"), "written after the staging\n")
		return nil
	})
	if err != nil || !made {
		t.Fatalf("the third checked commit: %v, %v", made, err)
	}
	if committed := testutil.GitOut(t, dir, "show", "HEAD:notes/a.md"); committed != "changed" {
		t.Errorf("the commit holds %q, not what was staged when the check ran", committed)
	}
}
