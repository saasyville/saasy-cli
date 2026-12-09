//go:build integration

package ticket

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// gitInput runs git's command, one that reads its standard input, in the
// repository at dir with input on it, under the housekeeping keys and no
// system or global config, and returns its output trimmed.
func gitInput(t *testing.T, dir, command, input string) string {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "-c", "gc.auto=0", "-c", "maintenance.auto=false", command)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s in %s: %v", command, dir, err)
	}
	return strings.TrimSpace(string(out))
}

// bulk is a commit, made with git's plumbing in the repository at dir, of
// its branch's tree with a folder bulk/ of n files beside it, each the one
// blob, its message message: a tree mktree builds whole, the same in every
// repository whose branch holds the same tree.
func bulk(t *testing.T, dir string, n int, message string) string {
	t.Helper()
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	blob := testutil.GitOut(t, dir, "hash-object", "-w", empty)
	var entries strings.Builder
	for i := range n {
		fmt.Fprintf(&entries, "100644 blob %s\tf%05d\n", blob, i)
	}
	folder := gitInput(t, dir, "mktree", entries.String())
	top := testutil.GitOut(t, dir, "ls-tree", "HEAD") + "\n040000 tree " + folder + "\tbulk\n"
	return testutil.GitOut(t, dir, "commit-tree", gitInput(t, dir, "mktree", top), "-p", "HEAD", "-m", message)
}

// The take judges at most 20,000 changed entries: a branch that adds 20,000
// files, which the records' branch added the same, is taken, and one of
// 20,001 is refused for its count.
func TestATakeJudgesAtMost20000ChangedEntries(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		n     int
		taken bool
	}{{20000, true}, {20001, false}} {
		t.Run(fmt.Sprint(c.n), func(t *testing.T) {
			t.Parallel()
			testutil.RequireGit(t)
			var warnDaemon, warnSession []string
			daemon := heldService(t, testutil.BareRemote(t), "host-a", &warnDaemon)
			refresh(t, daemon)
			mustCreate(t, daemon, Ticket{Title: "seed"})
			session := architectService(t, daemon, &warnSession)
			records, clone := daemon.Store.Dir, session.Store.Dir
			testutil.Git(t, records, "reset", "-q", "--hard", bulk(t, records, c.n, "the records' bulk"))
			testutil.Git(t, clone, "update-ref", "refs/heads/main", bulk(t, clone, c.n, "the session's bulk"))
			res, err := daemon.TakeFrom(t.Context(), clone)
			var refused *TakeRefusedError
			switch {
			case c.taken && (err != nil || !res.Merged):
				t.Errorf("a take of %d changed entries: %+v, %v", c.n, res, err)
			case !c.taken && (!errors.As(err, &refused) || !strings.Contains(err.Error(), "changes more than 20000 entries")):
				t.Errorf("a take of %d changed entries: %v", c.n, err)
			}
		})
	}
}

// The take refuses a session's branch past its history's bounds, each as a
// TakeRefusedError with the records' commit where it was: a tip 1,001
// commits past the records, and a tip with 9 merge bases with the records'
// branch. The criss-cross adds files outside the records' folders, which a
// judged path refuses in other words, so a refusal in the bases' words is
// made before any path is judged. The reads that count them, and list 1,000
// commits and 8 bases, are vcs's
// TestNewCommitsListsAtMost1000AndMergeBasesAtMost8.
func TestATakeRefusesATip1001CommitsPastOr9MergeBases(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		shape func(t *testing.T, records, clone string)
		want  string
	}{
		{"1001 commits", func(t *testing.T, _, clone string) {
			// The first commit's parent is the clone's branch, each later one's
			// the commit before it; none changes a file.
			var stream strings.Builder
			fmt.Fprintf(&stream, "commit refs/heads/main\ncommitter t <t@example.invalid> 1700000000 +0000\ndata 1\nc\nfrom %s\n\n", head(t, clone))
			for i := 1; i < 1001; i++ {
				fmt.Fprintf(&stream, "commit refs/heads/main\ncommitter t <t@example.invalid> %d +0000\ndata 1\nc\n\n", 1700000000+i)
			}
			gitInput(t, clone, "fast-import", stream.String())
		}, "more than 1000 commits lead to"},
		{"9 merge bases", func(t *testing.T, records, clone string) {
			testutil.CrissCross(t, clone, 9, 0, "a.json", "ours\n", "theirs\n")
			testutil.Git(t, records, "fetch", "-q", clone, "ours")
			testutil.Git(t, records, "reset", "-q", "--hard", "FETCH_HEAD")
			testutil.Git(t, clone, "checkout", "-q", "-B", "main", "theirs")
		}, "has 9 merge bases with the branch, more than the 8 a take judges"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			testutil.RequireGit(t)
			var warnDaemon, warnSession []string
			daemon := heldService(t, testutil.BareRemote(t), "host-a", &warnDaemon)
			refresh(t, daemon)
			mustCreate(t, daemon, Ticket{Title: "seed"})
			session := architectService(t, daemon, &warnSession)
			records, clone := daemon.Store.Dir, session.Store.Dir
			c.shape(t, records, clone)
			before := head(t, records)
			_, err := daemon.TakeFrom(t.Context(), clone)
			var refused *TakeRefusedError
			if !errors.As(err, &refused) || !strings.Contains(refused.Why, c.want) {
				t.Errorf("a take of a tip of %s: %v", c.name, err)
			}
			if got := head(t, records); got != before {
				t.Errorf("the refused take moved the records to %s from %s", got, before)
			}
		})
	}
}

// The take reads a record of at most 4 MiB: a ticket of 4,194,305 bytes, a
// good one padded with spaces, is refused for its size, and one of 4,194,304
// bytes is not.
func TestATakeReadsARecordOfAtMost4MiB(t *testing.T) {
	t.Parallel()
	for _, n := range []int{4194304, 4194305} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			t.Parallel()
			testutil.RequireGit(t)
			var warnDaemon, warnSession []string
			daemon := heldService(t, testutil.BareRemote(t), "host-a", &warnDaemon)
			refresh(t, daemon)
			mustCreate(t, daemon, Ticket{Title: "seed"})
			session := architectService(t, daemon, &warnSession)
			refresh(t, session)
			big := mustCreate(t, session, Ticket{Title: "big"})
			raw := mustRead(t, session.Store.TicketPath(big.ID))
			commitInClone(t, session.Store.Dir, map[string]string{"tickets/" + big.ID + ".json": string(raw) + strings.Repeat(" ", n-len(raw))}, "padded")
			_, err := daemon.TakeFrom(t.Context(), session.Store.Dir)
			bySize := err != nil && strings.Contains(err.Error(), "bytes, over the 4194304 allowed")
			var refused *TakeRefusedError
			switch {
			case n == 4194305 && (!errors.As(err, &refused) || !strings.Contains(err.Error(), "4194305 bytes, over the 4194304 allowed")):
				t.Errorf("a record of %d bytes: %v", n, err)
			case n == 4194304 && bySize:
				t.Errorf("a record of %d bytes was refused for its size: %v", n, err)
			}
		})
	}
}

// A take whose merge's result is refused, and which cannot move the records
// back from it, remembers the merge as refused, says the command that removes
// it, and pushes nothing. The merge is one whose result the check refuses,
// and the test's stand-in for the take's merge leaves git's own lock file in
// the records' git folder once the merge is made, which the move back cannot
// pass.
func TestARefusedMergeThatCannotBeMovedBackIsRemembered(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	records := w.daemon.Store.Dir
	before := head(t, records)
	mustCreate(t, w.session, Ticket{Title: "clean"})
	merge := mergeWithSaasysComment(t, w)
	lock := filepath.Join(records, ".git", "index.lock")
	t.Cleanup(func() { os.Remove(lock) })
	w.daemon.takeMerge = func(ctx context.Context) (vcs.PullResult, error) {
		res, err := merge(ctx)
		if err == nil {
			err = os.WriteFile(lock, nil, 0o644)
		}
		return res, err
	}
	_, err := w.daemon.TakeFrom(t.Context(), w.session.Store.Dir)
	after := head(t, records)
	if after == before {
		t.Fatalf("the take made no merge: %v", err)
	}
	if w.daemon.refusedMerge != after {
		t.Errorf("the take remembers %q as refused, want the merge %s", w.daemon.refusedMerge, after)
	}
	if err == nil || !strings.Contains(err.Error(), "was refused (") || !strings.Contains(err.Error(), "could not be undone") || !strings.Contains(err.Error(), "`git -C "+records+" reset --keep "+before[:10]+"`") {
		t.Errorf("the take: %v", err)
	}
	if got := testutil.GitOut(t, w.remote, "rev-parse", "main"); got != before {
		t.Errorf("origin is at %s, want %s: the refused merge was pushed", got, before)
	}
}
