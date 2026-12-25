//go:build integration

package ticket

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// architectService is the Architect's session's service: over a clone of
// the daemon's records folder made with no hard links, with its own index,
// its origin that folder, never pushed, as NewService builds it from the
// session.
func architectService(t *testing.T, daemon *Service, warnings *[]string) *Service {
	t.Helper()
	clone := filepath.Join(t.TempDir(), "architect", "records")
	if err := os.MkdirAll(filepath.Dir(clone), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.CloneNoLocal(t.Context(), daemon.Store.Dir, clone); err != nil {
		t.Fatal(err)
	}
	ix, err := OpenIndex(filepath.Join(filepath.Dir(clone), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	base := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	tick := 0
	svc := &Service{
		Project: "p", Prefix: "sv",
		Store: Store{Dir: clone}, Index: ix,
		Repo:  &vcs.Repo{Dir: clone, Name: "architect", Email: "architect@host-a", Held: true, Origin: daemon.Store.Dir, NoPush: true},
		Actor: "architect", Machine: "host-a",
		Builders:  []string{"b"},
		Architect: true,
		Warn:      func(m string) { *warnings = append(*warnings, m) },
		Now:       func() time.Time { tick++; return base.Add(time.Duration(tick) * time.Second) },
	}
	if err := svc.Repo.Guard(t.Context()); err != nil {
		t.Fatal(err)
	}
	return svc
}

// gitFolderListing is every path under a repository's git folder with its
// size and modification time, for a check that nothing there changed.
func gitFolderListing(t *testing.T, dir string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(filepath.Join(dir, ".git"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("%s %s %d", path, info.ModTime(), info.Size()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// In the Architect's records the session sees the Chief's write as of the
// daemon's last pull; a ticket filed in the session's clone is not pushed by
// the session, is taken by the daemon into main and origin, and the daemon
// runs no git in the clone, whose git folder is as the session left it.
func TestASessionsTicketReachesMainAndOrigin(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnMayor, warnDaemon, warnSession []string
	mayor := heldService(t, remote, "host-b", &warnMayor)
	refresh(t, mayor)
	fromOther := mustCreate(t, mayor, Ticket{Title: "from the other machine"})
	daemon := heldService(t, remote, "host-a", &warnDaemon)
	refresh(t, daemon)
	session := architectService(t, daemon, &warnSession)
	ctx := context.Background()

	// The Chief's ticket, as the daemon pulled it, is in the clone from the
	// start; a later one is seen at the session's next command, after the
	// daemon's next pull.
	refresh(t, session)
	if _, err := session.Get(fromOther.ID); err != nil {
		t.Fatalf("the Chief's ticket is not seen from the session: %v", err)
	}
	refresh(t, mayor)
	later := mustCreate(t, mayor, Ticket{Title: "later from the other machine"})
	refresh(t, session)
	if _, err := session.Get(later.ID); err == nil {
		t.Error("a ticket the daemon has not pulled yet is seen from the session")
	}
	refresh(t, daemon)
	refresh(t, session)
	if _, err := session.Get(later.ID); err != nil {
		t.Errorf("the Chief's later ticket is not seen after the daemon's pull: %v", err)
	}

	// The session files a ticket: a commit in the clone, pushed nowhere.
	folderHead := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD")
	mine := mustCreate(t, session, Ticket{Title: "from the session"})
	if len(warnSession) != 0 {
		t.Errorf("the session's write warned: %v", warnSession)
	}
	if got := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD"); got != folderHead {
		t.Fatal("the session's commit reached the records folder by itself")
	}
	if n, err := session.Repo.Unpushed(ctx); err != nil || n != 1 {
		t.Errorf("the session's unpushed commits: %d, %v", n, err)
	}
	if _, err := daemon.Store.ReadTicket(mine.ID); err == nil {
		t.Fatal("the session's ticket is in the records folder before any take")
	}

	// The take: the commit is checked, merged, indexed, and pushed; the
	// clone's git folder is untouched.
	before := gitFolderListing(t, session.Store.Dir)
	res, err := daemon.TakeFrom(ctx, session.Store.Dir)
	if err != nil || res.Commits != 1 || !res.Merged || len(res.Conflicts) != 0 {
		t.Fatalf("TakeFrom: %+v, %v", res, err)
	}
	if after := gitFolderListing(t, session.Store.Dir); after != before {
		t.Errorf("the take changed the clone's git folder:\n%s\n---\n%s", before, after)
	}
	if got, err := daemon.Store.ReadTicket(mine.ID); err != nil || got.Title != "from the session" || got.Author != "architect" {
		t.Errorf("the session's ticket in the records: %+v, %v", got, err)
	}
	if e, err := daemon.Index.Get("", mine.ID); err != nil || e.Ticket.Status != StatusReady {
		t.Errorf("the daemon's index: %+v, %v", e, err)
	}
	refresh(t, mayor)
	if got, err := mayor.Store.ReadTicket(mine.ID); err != nil || got.Title != "from the session" {
		t.Errorf("the session's ticket did not reach the other machine: %+v, %v", got, err)
	}
	if log := testutil.GitOut(t, mayor.Store.Dir, "log", "--format=%an %s", "-1"); !strings.Contains(log, "architect ticket "+mine.ID+": create") {
		t.Errorf("the session's own commit was not kept: %q", log)
	}
	// Taken again: nothing new.
	if res, err := daemon.TakeFrom(ctx, session.Store.Dir); err != nil || res.Commits != 0 || res.Merged {
		t.Errorf("a second take: %+v, %v", res, err)
	}
	// The session's next command brings it level with the folder.
	refresh(t, session)
	if n, err := session.Repo.Unpushed(ctx); err != nil || n != 0 {
		t.Errorf("the session's unpushed commits after the take: %d, %v", n, err)
	}
	if len(warnDaemon) != 0 {
		t.Errorf("the daemon warned: %v", warnDaemon)
	}
}

// From a session's clone, a commit outside tickets/, runs/, and conflicts/ is
// refused, and so is an invalid record, a record under the wrong name, a
// record of another project, a deleted record, a file that is no plain
// file, and a history that is not the records'. The whole take is refused:
// main does not move, and the refusal names the commit and the path.
func TestACommitOutsideTheRecordsIsRefusedAndSoIsAnInvalidRecord(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	ticketJSON := func(svc *Service, id, project string) string {
		t.Helper()
		tk := Ticket{ID: id, SchemaVersion: SchemaVersion, Project: project, To: "b", Title: "t", Type: TypeTask, Status: StatusReady, Priority: PriorityNormal, Version: 1, Author: "a", Machine: "m", CreatedAt: svc.now(), UpdatedAt: svc.now()}
		tk.Normalize()
		raw, err := Encode(&tk)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	cases := []struct {
		name  string
		plant func(t *testing.T, session *Service) // by plain git in the clone
		want  string
	}{
		{"a file outside the records", func(t *testing.T, s *Service) {
			commitInClone(t, s.Store.Dir, map[string]string{"notes.md": "notes\n"}, "notes")
		}, "adds notes.md, which is not a record under tickets/, runs/, or conflicts/"},
		{"a folder inside tickets", func(t *testing.T, s *Service) {
			commitInClone(t, s.Store.Dir, map[string]string{"tickets/deep/ex-1111111.json": ticketJSON(s, "ex-1111111", "p")}, "deep")
		}, "adds tickets/deep/ex-1111111.json, which is not a record"},
		{"an invalid record", func(t *testing.T, s *Service) {
			commitInClone(t, s.Store.Dir, map[string]string{"tickets/ex-1111111.json": "{\"id\": \"ex-1111111\"}\n"}, "bad")
		}, "adds tickets/ex-1111111.json, which is not a valid ticket"},
		{"a record under the wrong name", func(t *testing.T, s *Service) {
			commitInClone(t, s.Store.Dir, map[string]string{"tickets/ex-2222222.json": ticketJSON(s, "ex-1111111", "p")}, "misnamed")
		}, "which is ticket ex-1111111, not the ticket its file is named for"},
		{"a record of another project", func(t *testing.T, s *Service) {
			commitInClone(t, s.Store.Dir, map[string]string{"tickets/ex-1111111.json": ticketJSON(s, "ex-1111111", "q")}, "elsewhere")
		}, "which belongs to project q, not p"},
		{"a file not named for an ID", func(t *testing.T, s *Service) {
			commitInClone(t, s.Store.Dir, map[string]string{"runs/latest.json": "{}\n"}, "runs")
		}, "adds runs/latest.json, which is not named for a run ID"},
		{"a deleted ticket", func(t *testing.T, s *Service) {
			// One of the records' own tickets (the seed), not one the
			// session filed and took back, which is no change at all.
			entries, err := os.ReadDir(filepath.Join(s.Store.Dir, "tickets"))
			if err != nil || len(entries) == 0 {
				t.Fatalf("no ticket in the clone: %v", err)
			}
			testutil.Git(t, s.Store.Dir, "rm", "-q", "tickets/"+entries[0].Name())
			testutil.Git(t, s.Store.Dir, "commit", "-q", "-m", "gone")
		}, "and a record is never deleted"},
		{"a link under tickets", func(t *testing.T, s *Service) {
			if err := os.Symlink("/etc/passwd", filepath.Join(s.Store.Dir, "tickets", "ex-1111111.json")); err != nil {
				t.Fatal(err)
			}
			testutil.Git(t, s.Store.Dir, "add", "-A")
			testutil.Git(t, s.Store.Dir, "commit", "-q", "-m", "link")
		}, "which is not a regular file (git mode 120000)"},
		{"a rewritten history", func(t *testing.T, s *Service) {
			testutil.Git(t, s.Store.Dir, "checkout", "-q", "--orphan", "rewritten")
			testutil.Git(t, s.Store.Dir, "commit", "-q", "--allow-empty", "-m", "another beginning")
			testutil.Git(t, s.Store.Dir, "branch", "-q", "-D", "main")
			testutil.Git(t, s.Store.Dir, "branch", "-q", "-m", "main")
		}, "shares no history with the records"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			remote := testutil.BareRemote(t)
			var warnMayor, warnDaemon, warnSession []string
			mayor := heldService(t, remote, "host-b", &warnMayor)
			refresh(t, mayor)
			mustCreate(t, mayor, Ticket{Title: "seed"})
			daemon := heldService(t, remote, "host-a", &warnDaemon)
			refresh(t, daemon)
			session := architectService(t, daemon, &warnSession)
			refresh(t, session)
			c.plant(t, session)
			head := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD")

			_, err := daemon.TakeFrom(context.Background(), session.Store.Dir)
			var refused *TakeRefusedError
			if !errors.As(err, &refused) {
				t.Fatalf("want a TakeRefusedError, got %v", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("the refusal:\n%v\nwant it to say %q", err, c.want)
			}
			if refused.Clone != session.Store.Dir || refused.Tip != testutil.GitOut(t, session.Store.Dir, "rev-parse", "HEAD") {
				t.Errorf("the refusal names %s at %s", refused.Clone, refused.Tip)
			}
			if !strings.Contains(err.Error(), "saasy charter sync") {
				t.Errorf("the refusal does not say what to do:\n%v", err)
			}
			if got := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD"); got != head {
				t.Errorf("main moved to %s on a refused take", got)
			}
			if status := testutil.GitOut(t, daemon.Store.Dir, "status", "--porcelain"); status != "" {
				t.Errorf("the records' tree after a refused take:\n%s", status)
			}
		})
	}
}

// A claim the push lost: a claim commit the daemon's child makes on the
// folder's branch and then undoes, since its push did not land, is not seen by
// the session's pull, which takes what the daemon knows the remote to hold, so
// it cannot come back through the take as a claim by a run that never ran. The
// control: a clone that fetches the folder's branch itself sees the claim.
func TestAnUndoneClaimIsNotSeenByTheSession(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnMayor, warnDaemon, warnSession []string
	mayor := heldService(t, remote, "host-b", &warnMayor)
	refresh(t, mayor)
	tk := mustCreate(t, mayor, Ticket{Title: "run me"})
	daemon := heldService(t, remote, "host-a", &warnDaemon)
	refresh(t, daemon)
	session := architectService(t, daemon, &warnSession)
	session.Repo.FetchRemoteTracking = true
	refresh(t, session)
	control := architectService(t, daemon, &warnSession)
	refresh(t, control)
	ctx := context.Background()

	before := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD")
	child := daemon.As(config.ActorSaasy, thisRun)
	child.Unattended = true
	child.claimPush = func(ctx context.Context, commit, expect string) error {
		// The session's and the control's commands run while the child's
		// push is under way: the folder's branch holds the claim commit.
		refresh(t, session)
		refresh(t, control)
		return errors.New("the push did not report")
	}
	_, err := child.Transition(ctx, tk.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(child, thisRun, tk))
	var lost *ClaimLostError
	if !errors.As(err, &lost) {
		t.Fatalf("want a ClaimLostError, got %v", err)
	}
	if got := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD"); got != before {
		t.Fatalf("the claim was not undone: the folder is at %s, was at %s", got, before)
	}
	if got := testutil.GitOut(t, session.Store.Dir, "rev-parse", "HEAD"); got != before {
		t.Errorf("the session saw the undone claim: its clone is at %s, the folder's origin at %s", got, before)
	}
	if got := testutil.GitOut(t, control.Store.Dir, "rev-parse", "HEAD"); got == before {
		t.Error("the control, which fetches the folder's branch, did not see the claim commit; the test proves less than it claims")
	}
	// The session files a ticket on top of what it saw, and the take brings
	// the ticket and not the claim.
	mine := mustCreate(t, session, Ticket{Title: "after the lost claim"})
	if res, err := daemon.TakeFrom(ctx, session.Store.Dir); err != nil || res.Commits != 1 {
		t.Fatalf("TakeFrom: %+v, %v", res, err)
	}
	if got, err := daemon.Store.ReadTicket(tk.ID); err != nil || got.Status != StatusReady {
		t.Errorf("after the take, ticket %s is %q; want ready", tk.ID, got.Status)
	}
	if _, err := daemon.Store.ReadRun(thisRun); err == nil {
		t.Error("the run record of the undone claim is in the daemon's records")
	}
	if _, err := daemon.Store.ReadTicket(mine.ID); err != nil {
		t.Errorf("the session's ticket did not reach the records: %v", err)
	}
}

// The session's own merge: a merge commit the session's pull made is judged on
// what the session wrote and not on what the other side brought, so a file
// main gained that is no record (a README by hand) does not refuse the
// session's own merge; a file the session itself adds in a merge does.
func TestASessionsMergeIsJudgedOnWhatTheSessionWrote(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnMayor, warnDaemon, warnSession []string
	mayor := heldService(t, remote, "host-b", &warnMayor)
	refresh(t, mayor)
	mustCreate(t, mayor, Ticket{Title: "seed"})
	daemon := heldService(t, remote, "host-a", &warnDaemon)
	refresh(t, daemon)
	session := architectService(t, daemon, &warnSession)
	refresh(t, session)
	ctx := context.Background()

	mine := mustCreate(t, session, Ticket{Title: "from the session"})
	// Main gains a file that is no record, by hand.
	if err := os.WriteFile(filepath.Join(mayor.Store.Dir, "README.md"), []byte("records\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, mayor.Store.Dir, "add", "-A")
	testutil.Git(t, mayor.Store.Dir, "commit", "-q", "-m", "readme")
	testutil.Git(t, mayor.Store.Dir, "push", "-q", "origin", "main")
	refresh(t, daemon)
	refresh(t, session) // the session's pull merges: a merge commit in the clone
	if n := testutil.GitOut(t, session.Store.Dir, "rev-list", "--count", "--merges", "HEAD"); n != "1" {
		t.Fatalf("the session's clone holds %s merge commits; the fixture wants one", n)
	}
	res, err := daemon.TakeFrom(ctx, session.Store.Dir)
	if err != nil || res.Commits != 2 || !res.Merged {
		t.Fatalf("the take of the session's merge: %+v, %v", res, err)
	}
	if _, err := daemon.Store.ReadTicket(mine.ID); err != nil {
		t.Errorf("the session's ticket did not reach the records: %v", err)
	}
	// A merge commit that itself adds a file outside the records is still
	// refused: the file is in neither parent.
	refresh(t, mayor)
	if err := os.WriteFile(filepath.Join(mayor.Store.Dir, "README.md"), []byte("records, edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, mayor.Store.Dir, "commit", "-q", "-am", "readme again")
	testutil.Git(t, mayor.Store.Dir, "push", "-q", "origin", "main")
	refresh(t, daemon)
	mustCreate(t, session, Ticket{Title: "another"})
	refresh(t, session)
	if err := os.WriteFile(filepath.Join(session.Store.Dir, "notes.md"), []byte("smuggled\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, session.Store.Dir, "add", "-A")
	testutil.Git(t, session.Store.Dir, "commit", "-q", "--amend", "--no-edit")
	_, err = daemon.TakeFrom(ctx, session.Store.Dir)
	var refused *TakeRefusedError
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "adds notes.md") {
		t.Errorf("a merge commit that adds a file of its own: %v", err)
	}
}

// A merge naming an old parent: what a take judges is the net change from the
// merge base with the records' branch, which is what the merge applies, so a
// merge commit that names an old commit of the records' history as a parent
// cannot hide a deleted ticket, nor bring back a file the history once held.
// The control: the deletion and the resurrection are invisible against that
// parent alone.
func TestAnOldParentHidesNothingFromTheTake(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnMayor, warnDaemon, warnSession []string
	mayor := heldService(t, remote, "host-b", &warnMayor)
	refresh(t, mayor)
	// An old commit of main holds a .gitattributes the Chief later removed.
	if err := os.WriteFile(filepath.Join(mayor.Store.Dir, ".gitattributes"), []byte("* merge=text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, mayor.Store.Dir, "add", "-A")
	testutil.Git(t, mayor.Store.Dir, "commit", "-q", "-m", "attributes")
	old := testutil.GitOut(t, mayor.Store.Dir, "rev-parse", "HEAD")
	testutil.Git(t, mayor.Store.Dir, "rm", "-q", ".gitattributes")
	testutil.Git(t, mayor.Store.Dir, "commit", "-q", "-m", "attributes gone")
	testutil.Git(t, mayor.Store.Dir, "push", "-q", "origin", "main")
	refresh(t, mayor)
	victim := mustCreate(t, mayor, Ticket{Title: "the victim"})
	daemon := heldService(t, remote, "host-a", &warnDaemon)
	refresh(t, daemon)
	session := architectService(t, daemon, &warnSession)
	refresh(t, session)
	ctx := context.Background()

	// A merge commit whose tree deletes the victim and brings the old
	// .gitattributes back, with HEAD and the old commit as its parents.
	clone := session.Store.Dir
	testutil.Git(t, clone, "rm", "-q", "tickets/"+victim.ID+".json")
	testutil.Git(t, clone, "checkout", "-q", old, "--", ".gitattributes")
	tree := testutil.GitOut(t, clone, "write-tree")
	head := testutil.GitOut(t, clone, "rev-parse", "HEAD")
	crafted := testutil.GitOut(t, clone, "commit-tree", tree, "-p", head, "-p", old, "-m", "crafted")
	testutil.Git(t, clone, "update-ref", "refs/heads/main", crafted)
	testutil.Git(t, clone, "reset", "-q", "--hard")
	// The control: against the old parent alone, neither change shows.
	if diff := testutil.GitOut(t, clone, "diff-tree", "--name-status", "-r", old, crafted); strings.Contains(diff, victim.ID) || strings.Contains(diff, ".gitattributes") {
		t.Fatalf("the control: the crafted commit's diff against its old parent shows the changes, so the test proves less than it claims:\n%s", diff)
	}

	before := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD")
	_, err := daemon.TakeFrom(ctx, clone)
	var refused *TakeRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("want a TakeRefusedError, got %v", err)
	}
	if !strings.Contains(err.Error(), "deletes tickets/"+victim.ID+".json") && !strings.Contains(err.Error(), "adds .gitattributes") {
		t.Errorf("the refusal names neither change:\n%v", err)
	}
	if got := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD"); got != before {
		t.Errorf("main moved to %s on the refused take", got)
	}
	if _, err := daemon.Store.ReadTicket(victim.ID); err != nil {
		t.Errorf("the victim is gone from the records: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(daemon.Store.Dir, ".gitattributes")); err == nil {
		t.Error("the old .gitattributes came back into the records")
	}
	// Judged once: the same branch is not read again, and the refusal is
	// the same.
	_, again := daemon.TakeFrom(ctx, clone)
	if again == nil || again.Error() != err.Error() {
		t.Errorf("the second take of the same branch: %v", again)
	}

	// A branch that moved off the crafted commit is judged afresh, and a
	// clean one is taken.
	testutil.Git(t, clone, "reset", "-q", "--hard", head)
	mine := mustCreate(t, session, Ticket{Title: "clean"})
	before = testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD")
	if res, err := daemon.TakeFrom(ctx, clone); err != nil || res.Commits != 1 || !res.Merged {
		t.Fatalf("a clean branch after a refused one: %+v, %v", res, err)
	}
	if _, err := daemon.Store.ReadTicket(mine.ID); err != nil {
		t.Errorf("the clean ticket did not reach the records: %v", err)
	}
	if got := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD"); got == before {
		t.Error("main did not move for the clean branch")
	}
}

// Beside the net check of its inputs, the merge's result is judged as its
// inputs were, against main as it was, and a result that holds anything but
// records is undone before it is pushed. No input that passes the net check
// has been found to make a result that fails it (the binary driver and the
// attributes pin leave the result one side's files), so the undo is exercised
// directly: the branch moves back from a take's merge to where it was, the
// files the take brought go, the rest stays, and a move from a commit the
// branch is not at is refused.
func TestAMergesResultIsJudgedAndUndone(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnMayor, warnDaemon, warnSession []string
	mayor := heldService(t, remote, "host-b", &warnMayor)
	refresh(t, mayor)
	seed := mustCreate(t, mayor, Ticket{Title: "seed"})
	daemon := heldService(t, remote, "host-a", &warnDaemon)
	refresh(t, daemon)
	session := architectService(t, daemon, &warnSession)
	refresh(t, session)
	ctx := context.Background()
	head := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD")

	mine := mustCreate(t, session, Ticket{Title: "mine"})
	res, err := daemon.TakeFrom(ctx, session.Store.Dir)
	if err != nil || res.Commits != 1 {
		t.Fatalf("TakeFrom: %+v, %v", res, err)
	}
	after := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD")
	if after == head {
		t.Fatal("main did not move")
	}
	if err := daemon.Repo.MoveBackTo(ctx, after, head); err != nil {
		t.Fatalf("MoveBackTo: %v", err)
	}
	if got := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("main is at %s after the move back, want %s", got, head)
	}
	if _, err := os.Lstat(filepath.Join(daemon.Store.Dir, "tickets", mine.ID+".json")); err == nil {
		t.Error("the taken ticket's file is still in the tree after the move back")
	}
	if _, err := os.Lstat(filepath.Join(daemon.Store.Dir, "tickets", seed.ID+".json")); err != nil {
		t.Error("the seed ticket's file is gone after the move back")
	}
	if status := testutil.GitOut(t, daemon.Store.Dir, "status", "--porcelain"); status != "" {
		t.Errorf("the tree after the move back:\n%s", status)
	}
	if err := daemon.Repo.MoveBackTo(ctx, after, head); err == nil {
		t.Error("a move back from a commit the branch is not at was made")
	}

	// A refused merge that could not be undone is fail-closed: while the
	// branch descends from it, nothing of the records is pushed and every
	// take says so; once it is gone, by hand, the take goes on.
	// The stand-in for such a merge: a local commit of the records that
	// origin does not have, remembered as refused.
	commitInClone(t, daemon.Store.Dir, map[string]string{"notes.md": "a merge that would not undo\n"}, "stuck")
	stuck := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD")
	daemon.refusedMerge = stuck
	refresh(t, mayor)
	origin := testutil.GitOut(t, mayor.Store.Dir, "rev-parse", "origin/main")
	_, err = daemon.TakeFrom(ctx, session.Store.Dir)
	if err == nil || !strings.Contains(err.Error(), "refused merge "+stuck[:10]) || !strings.Contains(err.Error(), "reset --keep") {
		t.Fatalf("a take over a refused merge: %v", err)
	}
	if got := testutil.GitOut(t, mayor.Store.Dir, "rev-parse", "origin/main"); got != origin {
		t.Error("something was pushed while the records held the refused merge")
	}
	if n, _ := daemon.Repo.Unpushed(ctx); n == 0 {
		t.Error("the records hold nothing unpushed; the fixture does not show the hold")
	}
	// Gone by hand, as the message says: the take goes on and forgets it.
	testutil.Git(t, daemon.Store.Dir, "reset", "-q", "--keep", stuck+"~1")
	mustCreate(t, session, Ticket{Title: "after the mend"})
	if res, err := daemon.TakeFrom(ctx, session.Store.Dir); err != nil || !res.Merged {
		t.Fatalf("the take once the refused merge is gone: %+v, %v", res, err)
	}
	if daemon.refusedMerge != "" {
		t.Error("the refused merge is still remembered after it is gone")
	}
	if n, _ := daemon.Repo.Unpushed(ctx); n != 0 {
		t.Errorf("%d commit(s) unpushed after the mend", n)
	}
}

// Records with a remote nothing was ever pushed to have no remote-tracking ref
// for the session's clone to fetch; the session's command then pulls nothing
// and warns of nothing.
func TestASessionOfRecordsNeverPushedPullsNothing(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnDaemon, warnSession []string
	daemon := heldService(t, remote, "host-a", &warnDaemon)
	// A commit in the folder, never pushed: the daemon's first ticket on a
	// machine with no network yet.
	if err := os.MkdirAll(filepath.Join(daemon.Store.Dir, "tickets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(daemon.Store.Dir, "tickets", ".keep"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, daemon.Store.Dir, "add", "-A")
	testutil.Git(t, daemon.Store.Dir, "commit", "-q", "-m", "first")
	session := architectService(t, daemon, &warnSession)
	session.Repo.FetchRemoteTracking = true
	refresh(t, session)
	if len(warnSession) != 0 {
		t.Errorf("the session warned: %v", warnSession)
	}
	mine := mustCreate(t, session, Ticket{Title: "first from the session"})
	if res, err := daemon.TakeFrom(context.Background(), session.Store.Dir); err != nil || res.Commits != 1 {
		t.Fatalf("TakeFrom: %+v, %v", res, err)
	}
	if _, err := daemon.Store.ReadTicket(mine.ID); err != nil {
		t.Errorf("the session's ticket did not reach the records: %v", err)
	}
	// The push carried it to origin; the session now fetches origin's ref.
	refresh(t, session)
	if len(warnSession) != 0 {
		t.Errorf("the session warned after the first push: %v", warnSession)
	}
}

// ticketAt reads the committed bytes from git's stdout alone. A diagnostic
// on stderr or trimming the final newline would change the blob we restore.
func (w *holdWorld) ticketAt(t *testing.T, commit, path string) string {
	t.Helper()
	raw, err := w.daemon.Repo.FileAt(t.Context(), commit, path, maxRecord)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 {
		t.Fatalf("no ticket at %s:%s", commit, path)
	}
	return string(raw)
}

// commitInClone commits files into the clone by plain git, as a session
// that runs git itself would, or as a saasy that has gone wrong.
func commitInClone(t *testing.T, clone string, files map[string]string, message string) {
	t.Helper()
	for path, content := range files {
		full := filepath.Join(clone, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	testutil.Git(t, clone, "add", "-A")
	testutil.Git(t, clone, "commit", "-q", "-m", message)
}

// chmodInClone sets the mode of the file at path in the clone, and commits it
// by plain git, as a session that runs git itself would.
func chmodInClone(t *testing.T, clone, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(filepath.Join(clone, filepath.FromSlash(path)), mode); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, clone, "add", "-A")
	testutil.Git(t, clone, "commit", "-q", "-m", "mode")
}

// From the clone and in a merge base, a record is taken at mode 100644
// alone, the one saasy writes, since git merges a mode apart from the content
// (TestGitMergesAModeApartFromTheContent) while the check compares the
// two together. A tip that changes only a ticket's mode, or that adds one at
// 100755, is refused before the merge, the records' head as it was. Where a
// merge base holds the ticket at 100755, the check keeps the per-base rule:
// S1 is the session's mode alone, merged into the records by hand as a take
// before this one did (M1), H1 the run's move, and the tip sets the ticket
// back to what their own base held, the entry gitsBase reads git's virtual
// base as, by mode and object together, where git's holds S1's mode and H1's
// content. Read so, git would keep main's and nothing is judged; per base, the
// replay finds the status both sides changed, refused before the merge. And a
// merge base holding a link at a ticket path, where the other holds the
// ticket and their merge base lacks it, holds a ticket with no values, so
// every field the two sides hold apart is a conflict.
func TestARecordIsTakenAtMode100644Alone(t *testing.T) {
	t.Parallel()
	t.Run("a ticket's mode alone changed", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		chmodInClone(t, w.session.Store.Dir, "tickets/"+w.ran.ID+".json", 0o755)
		w.mergeFails(t)
		w.refuses(t, "changes tickets/"+w.ran.ID+".json, which is not a regular file (git mode 100755), and a record is a file at mode 100644")
	})
	t.Run("a ticket added at 100755", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		const added = "ex-1111111"
		commitInClone(t, w.session.Store.Dir, map[string]string{"tickets/" + added + ".json": newTicketJSON(t, added, func(*Ticket) {})}, "filed")
		chmodInClone(t, w.session.Store.Dir, "tickets/"+added+".json", 0o755)
		w.refuses(t, "adds tickets/"+added+".json, which is not a regular file (git mode 100755)")
	})
	t.Run("a merge base holding the ticket at 100755", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		records, clone := w.daemon.Store.Dir, w.session.Store.Dir
		path := "tickets/" + w.ran.ID + ".json"
		b := head(t, records)
		chmodInClone(t, clone, path, 0o755)
		testutil.Git(t, records, "fetch", "-q", clone, "main:refs/heads/s1")
		w.moves(t, "")
		refresh(t, w.session)
		testutil.Git(t, records, "merge", "-q", "--no-edit", "s1")
		w.runMoves(t, StatusInProgress, StatusVerifying, "")
		commitInClone(t, clone, map[string]string{path: w.ticketAt(t, b, path)}, "back by hand")
		chmodInClone(t, clone, path, 0o644)
		if n := w.takeBases(t); n != 2 {
			t.Fatalf("the take's merge bases: %d; want two", n)
		}
		w.mergeFails(t)
		w.refusesWith(t, "changes "+path+", whose status the records changed too, to another value", "the session's next `saasy ticket` command", head(t, records))
	})
	t.Run("a merge base holding a link at a ticket path", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		records, clone := w.daemon.Store.Dir, w.session.Store.Dir
		const id = "ex-1111111"
		path := "tickets/" + id + ".json"
		b := head(t, records)
		testutil.Git(t, records, "checkout", "-q", "-b", "linked")
		if err := os.Symlink("elsewhere", filepath.Join(records, "tickets", id+".json")); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, records, "add", "-A")
		testutil.Git(t, records, "commit", "-q", "-m", "a link")
		testutil.Git(t, records, "checkout", "-q", "-b", "filed", b)
		commitInClone(t, records, map[string]string{path: newTicketJSON(t, id, func(*Ticket) {})}, "filed")
		// Each side merges the two, keeping neither's ticket, and writes its
		// own: the clone's a priority, the records' a title.
		for _, side := range []struct {
			branch string
			fn     func(*Ticket)
		}{{"theirs", func(x *Ticket) { x.Priority = PriorityHigh }}, {"main", func(x *Ticket) { x.Title = "the records'" }}} {
			testutil.Git(t, records, "checkout", "-q", "-B", side.branch, b)
			testutil.Git(t, records, "merge", "-q", "-s", "ours", "--no-edit", "linked", "filed")
			commitInClone(t, records, map[string]string{path: newTicketJSON(t, id, side.fn)}, side.branch)
		}
		testutil.Git(t, clone, "fetch", "-q", "origin", "theirs")
		testutil.Git(t, clone, "reset", "-q", "--hard", "FETCH_HEAD")
		if n := w.takeBases(t); n != 2 {
			t.Fatalf("the take's merge bases: %d; want two", n)
		}
		w.mergeFails(t)
		w.refusesWith(t, "changes "+path+", whose priority, title the records changed too, to another value", "the session's next `saasy ticket` command", head(t, records))
	})
}

// A failed fold: a take whose fold of the merge bases fails for anything but
// the history's shape fails with the records' own error and refuses nothing of
// the clone: here a merge base whose commit is past the bound a commit is read
// under, which git's walks of the graph read and the fold, reading each base
// by ID, does not. Nothing is remembered, so the next tick tries again; a
// refusal's way out, the clone moved away, would lose its writes and mend
// nothing.
func TestAFoldThatFailsIsNoRefusal(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	message := filepath.Join(t.TempDir(), "message")
	if err := os.WriteFile(message, []byte(strings.Repeat("a long word\n", 1<<17)), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, w.daemon.Store.Dir, "commit", "-q", "--allow-empty", "-F", message)
	refresh(t, w.session)
	mustCreate(t, w.session, Ticket{Title: "after a long message"})
	_, err := w.daemon.TakeFrom(t.Context(), w.session.Store.Dir)
	var refused *TakeRefusedError
	if err == nil || errors.As(err, &refused) || !strings.Contains(err.Error(), "over the 1048576 allowed") {
		t.Errorf("the take over a merge base past its bound: %v", err)
	}
	if w.daemon.refusedTip != "" {
		t.Error("the take remembered a refusal")
	}
}

// A conflict at the take: a field the session and the daemon's side both
// changed, each to its own value, refuses the take's merge, which is aborted
// with the records where they were, naming the ticket and the field and the
// session's next command as the way out, and the refusal is remembered; that
// command's pull makes the conflict in the clone, the records' version in
// tickets/ and the session's in conflicts/, warning of the field; the session
// resolves it there, keeping its own, and the resolution is taken, conflicts/
// and all netted away. (A take once kept the session's version under the
// records' conflicts/, for a resolve there.)
func TestAFieldBothChangedIsRefusedAndSettledInTheClone(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnMayor, warnDaemon, warnSession []string
	mayor := heldService(t, remote, "host-b", &warnMayor)
	refresh(t, mayor)
	shared := mustCreate(t, mayor, Ticket{Title: "shared"})
	daemon := heldService(t, remote, "host-a", &warnDaemon)
	refresh(t, daemon)
	session := architectService(t, daemon, &warnSession)
	refresh(t, session)
	ctx := context.Background()

	if _, err := session.Update(ctx, shared.ID, "session edit", func(x *Ticket) error { x.Title = "the session's"; return nil }); err != nil {
		t.Fatal(err)
	}
	refresh(t, mayor)
	if _, err := mayor.Update(ctx, shared.ID, "mayor edit", func(x *Ticket) error { x.Title = "the Chief's"; return nil }); err != nil {
		t.Fatal(err)
	}
	refresh(t, daemon)
	before := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD")
	_, err := daemon.TakeFrom(ctx, session.Store.Dir)
	var refused *TakeRefusedError
	if !errors.As(err, &refused) || refused.Ticket != shared.ID || strings.Join(refused.Fields, ",") != "title" || refused.Base != before {
		t.Fatalf("the take of a field both changed: %+v, %v", refused, err)
	}
	for _, want := range []string{"changes tickets/" + shared.ID + ".json, whose title the records changed too", "the session's next `saasy ticket` command pulls the records and makes the same conflict of ticket " + shared.ID} {
		if !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "charter sync") {
			t.Errorf("the refusal:\n%v\nwant it to say %q, and that alone", err, want)
		}
	}
	if got := testutil.GitOut(t, daemon.Store.Dir, "rev-parse", "HEAD"); got != before || testutil.GitOut(t, daemon.Store.Dir, "status", "--porcelain") != "" {
		t.Errorf("the records after the aborted merge: at %s, want %s, status %q", got, before, testutil.GitOut(t, daemon.Store.Dir, "status", "--porcelain"))
	}
	if _, again := daemon.TakeFrom(ctx, session.Store.Dir); again == nil || again.Error() != err.Error() {
		t.Errorf("the second take of the same branch: %v", again)
	}

	// The session's next command makes the conflict in its clone and warns
	// of the field; the session resolves it there, keeping its own version,
	// which conflicts/ holds.
	refresh(t, session)
	e, err := session.Get(shared.ID)
	if err != nil || !e.Conflict || e.Ticket.Title != "the Chief's" {
		t.Fatalf("the session's view of the conflict: %+v, %v", e, err)
	}
	if warned := strings.Join(warnSession, "\n"); !strings.Contains(warned, "the records and this session both changed title") {
		t.Errorf("the session's pull did not name the field: %v", warnSession)
	}
	if _, err := session.Update(ctx, shared.ID, "again", func(x *Ticket) error { return nil }); err == nil || !strings.Contains(err.Error(), "resolve") {
		t.Errorf("a command on the conflicted ticket in the session: %v", err)
	}
	resolved, err := session.Resolve(ctx, shared.ID, "remote")
	if err != nil || resolved.Title != "the session's" {
		t.Fatalf("Resolve: %+v, %v", resolved, err)
	}
	res, err := daemon.TakeFrom(ctx, session.Store.Dir)
	if err != nil || res.Commits != 3 || !res.Merged || len(res.Conflicts) != 0 {
		t.Fatalf("the take of the resolution, with the edit and the pull's merge before it: %+v, %v", res, err)
	}
	if got, err := daemon.Store.ReadTicket(shared.ID); err != nil || got.Title != "the session's" || daemon.Store.InConflict(shared.ID) {
		t.Errorf("after the resolution: %+v, %v, in conflict %v", got, err, daemon.Store.InConflict(shared.ID))
	}
	if e, err := daemon.Index.Get("", shared.ID); err != nil || e.Conflict {
		t.Errorf("the daemon's index after the resolution: %+v, %v", e, err)
	}
	refresh(t, mayor)
	if got, err := mayor.Store.ReadTicket(shared.ID); err != nil || got.Title != "the session's" || mayor.Store.InConflict(shared.ID) {
		t.Errorf("the other machine after the resolution: %+v, %v", got, err)
	}
}
