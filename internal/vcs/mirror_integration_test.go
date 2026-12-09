//go:build integration

package vcs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The copy of a public repository is made by saasy where it is not there,
// with the given remote as its origin, and held to it at every later call; a
// copy whose folder, or a folder on its way to it, is a link is refused, and
// so is a copy whose origin is another repository.
func TestTheCopyIsMadeBySaasyAndNeverThroughALink(t *testing.T) {
	testutil.RequireGit(t)
	const remote = "https://github.com/org/api-public"
	project := t.TempDir()
	m := Mirror{Dir: filepath.Join(project, "mirror"), Remote: remote}
	if err := m.Ensure(t.Context(), project); err != nil {
		t.Fatal(err)
	}
	if got := testutil.GitOut(t, m.Dir, "config", "--get", "remote.origin.url"); got != remote {
		t.Errorf("the copy's origin is %q", got)
	}
	if err := m.Ensure(t.Context(), project); err != nil {
		t.Errorf("the copy made already: %v", err)
	}
	if err := (Mirror{Dir: m.Dir, Remote: "https://github.com/org/elsewhere"}).Ensure(t.Context(), project); err == nil || !strings.Contains(err.Error(), "the charter's [mirror] names https://github.com/org/elsewhere") {
		t.Errorf("a copy of another origin: %v", err)
	}

	elsewhere := t.TempDir()
	for name, place := range map[string]struct{ link, dir string }{
		"the copy's folder":         {filepath.Join(project, "linked"), filepath.Join(project, "linked")},
		"a folder on its way to it": {filepath.Join(project, "on-the-way"), filepath.Join(project, "on-the-way", "mirror")},
	} {
		if err := os.Symlink(elsewhere, place.link); err != nil {
			t.Fatal(err)
		}
		if err := (Mirror{Dir: place.dir, Remote: remote}).Ensure(t.Context(), project); err == nil || !strings.Contains(err.Error(), "is a link or no folder") {
			t.Errorf("%s a link: %v", name, err)
		}
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("something was made through a link: %v", entries)
	}
}

// The commit Write makes is dated at +0000, its author's date and its
// committer's, with the process's time zone set five and a half hours east,
// where a commit git makes in the copy otherwise carries that zone's offset.
func TestTheCopysCommitIsDatedInUTCWhateverTheMachinesZone(t *testing.T) {
	testutil.RequireGit(t)
	t.Setenv("TZ", "<+0530>-05:30")
	project := t.TempDir()
	m := Mirror{Dir: filepath.Join(project, "mirror"), Remote: "https://github.com/org/api-public"}
	if err := m.Ensure(t.Context(), project); err != nil {
		t.Fatal(err)
	}
	commit, tree, err := m.Write(t.Context(), []TreeFile{{Path: "README.md", Mode: "100644", Bytes: []byte("the code\n")}}, "", "Published the code", "pub-app[bot]", "4242+pub-app[bot]@users.noreply.github.com")
	if err != nil {
		t.Fatal(err)
	}
	offsets := func(commit string) string {
		t.Helper()
		var zones []string
		for _, date := range strings.Split(testutil.GitOut(t, m.Dir, "log", "-1", "--date=raw", "--format=%ad|%cd", commit), "|") {
			fields := strings.Fields(date)
			zones = append(zones, fields[len(fields)-1])
		}
		return strings.Join(zones, " ")
	}
	if got := offsets(commit); got != "+0000 +0000" {
		t.Errorf("the copy's commit is dated at %s, want +0000 for its author and its committer", got)
	}
	control := testutil.GitOut(t, m.Dir, "commit-tree", tree, "-m", "a commit by hand")
	if got := offsets(control); got != "+0530 +0530" {
		t.Fatalf("the control, a commit git makes in the zone: %s; the test proves nothing", got)
	}
}
