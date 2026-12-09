//go:build integration

package studio

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// mktree is the tree `git mktree` writes in the repository at dir of lines,
// each an entry as `git ls-tree` prints it.
func mktree(t *testing.T, dir, lines string) string {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "-c", "gc.auto=0", "-c", "maintenance.auto=false", "mktree")
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	cmd.Stdin = strings.NewReader(lines)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git mktree in %s: %v", dir, err)
	}
	return strings.TrimSpace(string(out))
}

// blob is the object ID of text, written in the repository at dir.
func blob(t *testing.T, dir, text string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "blob")
	write(t, file, text)
	return testutil.GitOut(t, dir, "hash-object", "-w", "--no-filters", file)
}

// tracksCommit is a commit, in the repository at dir, whose top holds a
// tracks folder alone: a folder one, holding a track.md, a plan.toml of plan,
// and as many files beside them as make n entries.
func tracksCommit(t *testing.T, dir string, n int, plan string) string {
	t.Helper()
	x := blob(t, dir, "x\n")
	var b strings.Builder
	fmt.Fprintf(&b, "040000 tree %s\tone\n100644 blob %s\tplan.toml\n", mktree(t, dir, "100644 blob "+x+"\ttrack.md\n"), blob(t, dir, plan))
	for i := range n - 2 {
		fmt.Fprintf(&b, "100644 blob %s\tf%05d\n", x, i)
	}
	top := mktree(t, dir, "040000 tree "+mktree(t, dir, b.String())+"\ttracks\n")
	return testutil.GitOut(t, dir, "commit-tree", top, "-m", "the tracks")
}

// The last synced commit's tracks' folder is read up to 65,536 entries and its
// plan up to 1,048,576 bytes, whole; a folder of 65,537 entries or a plan of
// 1,048,577 bytes stops the sync before any index, naming the folder or the
// file and a commit by hand to mend it.
func TestTheLastSyncedTracksAreReadWithinTheirBounds(t *testing.T) {
	testutil.RequireGit(t)
	plan := "# " + strings.Repeat("p", 1048576-len("# \n[roadmap]\ntracks = [\"one\"]\n")) + "\n[roadmap]\ntracks = [\"one\"]\n"
	if len(plan) != 1048576 {
		t.Fatalf("the plan is %d bytes", len(plan))
	}
	own := t.TempDir()
	testutil.Git(t, own, "init", "-q", "-b", "main")
	repo := vcs.Repo{Dir: testutil.NoHousekeeping(t, own)}
	at := func(commit string) (studioindex.TracksAt, error) {
		t.Helper()
		testutil.Git(t, own, "update-ref", "refs/heads/main", commit)
		last, err := studioindex.LastSynced(t.Context(), repo)
		if err != nil {
			t.Fatal(err)
		}
		return trackIDs(t.Context(), repo, last)
	}
	if got, err := at(tracksCommit(t, own, 65536, plan)); err != nil || !slices.Equal(got.IDs, []string{"one"}) || string(got.Plan) != plan {
		t.Errorf("65,536 entries and a plan of 1,048,576 bytes: %v, %v, a plan of %d bytes", err, got.IDs, len(got.Plan))
	}
	if _, err := at(tracksCommit(t, own, 65537, plan)); !errors.As(err, new(*vcs.TreeBoundError)) {
		t.Errorf("65,537 entries: %v", err)
	}
	if _, err := at(tracksCommit(t, own, 3, plan+"\n")); !errors.As(err, new(*vcs.TooLargeError)) {
		t.Errorf("a plan of 1,048,577 bytes: %v", err)
	}

	dir, _, remote := indexSyncStudio(t)
	writeEntry(t, dir, syncIndexEntries[0])
	head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
	// Origin out of reach, so the fetch leaves its ref as it is set here.
	if err := os.Rename(remote, remote+".gone"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, says string
		commit     string
	}{
		{"65,537 entries", "the folder tracks holds more there than the 65536 entries the sync reads of a folder", tracksCommit(t, dir, 65537, "")},
		{"a plan of 1,048,577 bytes", "the file tracks/plan.toml is larger there than the 1048576 bytes the sync reads of it", tracksCommit(t, dir, 3, plan+"\n")},
	} {
		testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", tc.commit)
		out, warned, err := trySync(t, false)
		if err == nil || !strings.Contains(err.Error(), tc.says) || !strings.Contains(err.Error(), "must be made by hand and pushed to origin") || !strings.Contains(err.Error(), "stopped before writing any index") {
			t.Errorf("%s: %v\n%s%s", tc.name, err, out, warned)
		}
		if _, err := os.Lstat(filepath.Join(dir, "blueprints/decisions/index.md")); !os.IsNotExist(err) {
			t.Errorf("%s: an index was written: %v", tc.name, err)
		}
		if now := testutil.GitOut(t, dir, "rev-parse", "HEAD"); now != head {
			t.Errorf("%s: the sync committed %s", tc.name, now)
		}
	}
}

// With a commit made here and not pushed, the change since the last synced
// commit is read from both commits' whole trees: folders nested 16 deep pass
// and 17 stop the sync before any index; 65,536 files pass and 65,537 stop
// it; and a tree of 1,048,576 bytes passes and one of 1,048,577 stops it.
func TestTheChangeSinceTheLastSyncedCommitIsReadWithinItsBounds(t *testing.T) {
	dir, _, remote := indexSyncStudio(t)
	writeEntry(t, dir, syncIndexEntries[0])
	repo := vcs.Repo{Dir: dir, Name: "test", Email: "test@example.invalid", Held: true, Origin: remote}
	base := testutil.GitOut(t, dir, "rev-parse", "HEAD")
	if files := testutil.GitOut(t, dir, "ls-tree", "-r", "--name-only", base); files != "blueprints/index.md" {
		t.Fatalf("origin's commit holds %q", files)
	}
	listing, x := testutil.GitOut(t, dir, "ls-tree", base)+"\n", blob(t, dir, "x\n")
	// madeHere moves HEAD to a commit on base whose top holds base's beside
	// the folder added, the tree given.
	madeHere := func(added string) {
		top := mktree(t, dir, listing+"040000 tree "+added+"\tadded\n")
		testutil.Git(t, dir, "update-ref", "refs/heads/main", testutil.GitOut(t, dir, "commit-tree", top, "-p", base, "-m", "made here"))
	}
	// nested is a folder k folders deep, itself the first, holding a file.
	nested := func(k int) string {
		tree := mktree(t, dir, "100644 blob "+x+"\tf\n")
		for range k - 1 {
			tree = mktree(t, dir, "040000 tree "+tree+"\td\n")
		}
		return tree
	}
	// files is a folder of n files, 1,024 to a folder inside it.
	files := func(n int) string {
		var top strings.Builder
		for s := 0; s*1024 < n; s++ {
			var b strings.Builder
			for i := s * 1024; i < min(n, (s+1)*1024); i++ {
				fmt.Fprintf(&b, "100644 blob %s\tf%05d\n", x, i)
			}
			fmt.Fprintf(&top, "040000 tree %s\ts%02d\n", mktree(t, dir, b.String()), s)
		}
		return mktree(t, dir, top.String())
	}
	// wide is a folder of 16,384 files of names of 36 characters, a tree of
	// 64 bytes an entry, 1,048,576 bytes; with longer, its first name is of 37.
	wide := func(longer bool) string {
		var b strings.Builder
		for i := range 16384 {
			name := fmt.Sprintf("%036d", i)
			if i == 0 && longer {
				name += "0"
			}
			fmt.Fprintf(&b, "100644 blob %s\t%s\n", x, name)
		}
		return mktree(t, dir, b.String())
	}
	for _, tc := range []struct {
		name         string
		pass, stop   string
		says         string
		passingPaths int
	}{
		// 65,535 files beside origin's one: 65,536.
		{"nested 16 deep, then 17", nested(16), nested(17), "folders nested more than 16 deep", 2},
		{"65,536 files, then 65,537", files(65535), files(65536), "more than 65536 files", 65536},
		{"a tree of 1,048,576 bytes, then 1,048,577", wide(false), wide(true), "is 1048577 bytes, over the 1048576 allowed", 16385},
	} {
		madeHere(tc.pass)
		last, err := studioindex.LastSynced(t.Context(), repo)
		if err != nil || last.At != base {
			t.Fatalf("the last synced commit %s, %v; want %s", last.At, err, base)
		}
		if change, err := studioindex.ChangeSince(t.Context(), repo, last); err != nil || len(change.Paths) != tc.passingPaths {
			t.Errorf("%s: %v, %d paths", tc.name, err, len(change.Paths))
		}
		madeHere(tc.stop)
		head := testutil.GitOut(t, dir, "rev-parse", "HEAD")
		out, warned, err := trySync(t, false)
		if err == nil || !strings.Contains(err.Error(), "could not list what the studio's own commits change of origin's last commit") || !strings.Contains(err.Error(), tc.says) ||
			!strings.Contains(err.Error(), "stopped before writing any index") {
			t.Errorf("%s: %v\n%s%s", tc.name, err, out, warned)
		}
		if _, err := os.Lstat(filepath.Join(dir, "blueprints/decisions/index.md")); !os.IsNotExist(err) {
			t.Errorf("%s: an index was written: %v", tc.name, err)
		}
		if now := testutil.GitOut(t, dir, "rev-parse", "HEAD"); now != head {
			t.Errorf("%s: the sync committed %s", tc.name, now)
		}
	}
}

// A last synced commit holding an empty plan, or a link at its place, holds
// no plan; a sync placing ten tracks over either names no move.
func TestALastSyncedPlanEmptyOrALinkHoldsNone(t *testing.T) {
	ids := []string{"t0", "t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8", "t9"}
	for _, tc := range []struct {
		name  string
		plant func(t *testing.T, plan string)
	}{
		{"an empty plan", func(t *testing.T, plan string) { write(t, plan, "") }},
		{"a link", func(t *testing.T, plan string) {
			if err := os.MkdirAll(filepath.Dir(plan), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../blueprints/index.md", plan); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			own := t.TempDir()
			testutil.Git(t, own, "init", "-q", "-b", "main")
			repo := vcs.Repo{Dir: testutil.NoHousekeeping(t, own)}
			write(t, filepath.Join(own, "blueprints/index.md"), "# Studio\n")
			tc.plant(t, filepath.Join(own, "tracks/plan.toml"))
			testutil.Git(t, own, "add", "-A")
			testutil.Git(t, own, "commit", "-q", "-m", "the plan")
			last, err := studioindex.LastSynced(t.Context(), repo)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := trackIDs(t.Context(), repo, last); err != nil || got.Plan != nil {
				t.Errorf("what the commit holds: %+v, %v", got, err)
			}

			dir, seed, remote := indexSyncStudio(t)
			tc.plant(t, filepath.Join(seed, "tracks/plan.toml"))
			pushFromSeed(t, seed)
			// The pull brings the plan in; a link in its place is refused.
			_, _, _ = trySync(t, false)
			if got := testutil.GitOut(t, remote, "ls-tree", "main", "tracks/plan.toml"); got == "" {
				t.Fatal("origin holds no plan")
			}
			for _, id := range ids {
				write(t, filepath.Join(dir, "tracks", id, "track.md"), "---\ntitle: A track\nstatus: staged\nowner: person\ncreated: 2026-01-02\n---\n")
			}
			if err := os.Remove(filepath.Join(dir, "tracks/plan.toml")); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dir, "tracks/plan.toml"), "[[stage]]\ntitle = \"Doing\"\ngoal = \"A goal.\"\ngate = \"A gate.\"\ntracks = [\""+strings.Join(ids, `", "`)+"\"]\n")
			out, warned := runSync(t, true)
			var report syncReport
			if err := json.Unmarshal([]byte(out), &report); err != nil || !report.Committed || report.Moved == nil || len(report.Moved) != 0 {
				t.Errorf("a sync placing ten tracks: %+v, %v\n%s%s", report, err, out, warned)
			}
		})
	}
}
