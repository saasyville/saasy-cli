package vcs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An operation git left half done is told by the entry it keeps in the git
// folder, and named with the commands that finish it and abort it; a git
// folder that holds none of them, whatever else it holds, is refused for
// nothing by that look, which runs no git.
func TestAnOperationLeftHalfDoneIsNamedWithHowToEndIt(t *testing.T) {
	for _, tc := range []struct {
		marker       string
		folder       bool
		what, finish string
		abort        string
	}{
		{"MERGE_HEAD", false, "a merge", "`git commit`", "`git merge --abort`"},
		{"rebase-merge", true, "a rebase", "`git rebase --continue`", "`git rebase --abort`"},
		{"rebase-apply", true, "a rebase", "`git rebase --continue`", "`git rebase --abort`"},
		{"rebase-apply/applying", false, "an am", "`git am --continue`", "`git am --abort`"},
		{"CHERRY_PICK_HEAD", false, "a cherry-pick", "`git cherry-pick --continue`", "`git cherry-pick --abort`"},
		{"REVERT_HEAD", false, "a revert", "`git revert --continue`", "`git revert --abort`"},
		{"sequencer", true, "a cherry-pick or revert sequence", "`git cherry-pick --continue` or `git revert --continue`", "`git cherry-pick --abort` or `git revert --abort`"},
		{"BISECT_LOG", false, "a bisect", "`git bisect reset`", "`git bisect reset`"},
	} {
		t.Run(tc.marker, func(t *testing.T) {
			dir := t.TempDir()
			at := filepath.Join(dir, ".git", filepath.FromSlash(tc.marker))
			if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
				t.Fatal(err)
			}
			var err error
			if tc.folder {
				err = os.Mkdir(at, 0o755)
			} else {
				err = os.WriteFile(at, []byte("0123456789012345678901234567890123456789\n"), 0o644)
			}
			if err != nil {
				t.Fatal(err)
			}
			err = Repo{Dir: dir, Held: true}.NothingInProgress(t.Context())
			var ip *InProgressError
			if !errors.As(err, &ip) || ip.What != tc.what || ip.Dir != dir {
				t.Fatalf("%s: %v", tc.marker, err)
			}
			for _, said := range []string{dir, tc.what + " in progress", tc.marker, tc.finish, tc.abort} {
				if !strings.Contains(err.Error(), said) {
					t.Errorf("%q does not say %q", err, said)
				}
			}
		})
	}
	dir := t.TempDir()
	for _, name := range []string{"HEAD", "ORIG_HEAD", "FETCH_HEAD", "index", "refs/heads/main"} {
		at := filepath.Join(dir, ".git", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := (Repo{Dir: dir, Held: true}).marked(); err != nil {
		t.Errorf("a git folder with nothing in progress: %v", err)
	}
}

// The merge's refusal of a link on the way to a file it removes or writes
// names the file whole and written out, with a mend that fits whichever
// command was merging.
func TestTheMergesRefusalOfALinkOnThePathWritesTheNameOut(t *testing.T) {
	dir, zw := t.TempDir(), string(rune(0x200b))
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "sub"+zw)); err != nil {
		t.Fatal(err)
	}
	r := Repo{Dir: dir, Held: true}
	p := "sub" + zw + "/x.json"
	for _, err := range []error{r.removeTheirs(p), r.putMerged(p, []byte("x\n"))} {
		if err == nil || strings.Contains(err.Error(), zw) || !strings.Contains(err.Error(), `on the way to "sub`+"\\"+`u200b/x.json"`) || !strings.Contains(err.Error(), "run again the command that was merging") {
			t.Errorf("%v", err)
		}
	}
}

// Paths the index holds unmerged with no entry of the git folder to say what
// left them are named each whole and written out, with how to end it.
func TestAConflictLeftWithNoMarkerNamesEachPathWrittenOut(t *testing.T) {
	op := unmerged
	op.Dir, op.Unmerged = "/studio", []string{"a b.md", "x" + string(rune(0x200b)) + ".md"}
	for _, said := range []string{`/studio holds a conflict in progress`, `its index holds "a b.md", "x` + "\\" + `u200b.md" unmerged`, "a stash pop", "`git add`", "`git reset --merge`"} {
		if !strings.Contains(op.Error(), said) {
			t.Errorf("%q does not say %q", op.Error(), said)
		}
	}
}
