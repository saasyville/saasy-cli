//go:build integration

package ticket

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The replay against the virtual base of several merge bases, and the
// conflicts a session's pull keeps.

// retitle is svc's write of the run's ticket's title, with no pull before it.
func (w *holdWorld) retitle(t *testing.T, svc *Service, title string) {
	t.Helper()
	if _, err := svc.Update(t.Context(), w.ran.ID, "title", func(x *Ticket) error { x.Title = title; return nil }); err != nil {
		t.Fatal(err)
	}
}

// says is the session's comment on the run's ticket, with no pull before it.
func (w *holdWorld) says(t *testing.T, text string) {
	t.Helper()
	if _, err := w.session.Comment(t.Context(), w.ran.ID, text); err != nil {
		t.Fatal(err)
	}
}

// crissCross makes the criss-cross of a session's write and the run's move
// with no comment: the session writes (S1), the run moves its ticket on (H1),
// from claimed to in_progress or from in_progress to verifying, the session's
// pull merges the two (P1), and the take merges S1 as M1 before P1 reaches
// it, as a take whose push the session's pull did not wait for. Main is then
// at M1 and the clone at P1, and their merge bases are S1 and H1. It returns
// the records' head before the write (B), the merge base of S1 and H1 the
// first time; a second time, theirs are the first's two.
func (w *holdWorld) crissCross(t *testing.T, write func()) (b string) {
	t.Helper()
	clone := w.session.Store.Dir
	b = head(t, w.daemon.Store.Dir)
	write()
	s1 := head(t, clone)
	at, err := w.daemon.Store.ReadTicket(w.ran.ID)
	if err != nil {
		t.Fatal(err)
	}
	w.runMoves(t, at.Status, map[string]string{StatusClaimed: StatusInProgress, StatusInProgress: StatusVerifying}[at.Status], "")
	refresh(t, w.session)
	pulled := head(t, clone)
	testutil.Git(t, clone, "reset", "-q", "--hard", s1)
	w.takes(t)
	testutil.Git(t, clone, "reset", "-q", "--hard", pulled)
	return b
}

// takeBases is how many merge bases the clone's branch has with the
// records' as a take finds them.
func (w *holdWorld) takeBases(t *testing.T) int {
	t.Helper()
	if err := w.daemon.Repo.FetchBranchFrom(t.Context(), w.session.Store.Dir, "main", vcs.ArchitectRef); err != nil {
		t.Fatal(err)
	}
	bases, err := w.daemon.Repo.MergeBases(t.Context(), head(t, w.session.Store.Dir))
	if err != nil {
		t.Fatal(err)
	}
	return len(bases)
}

// mergeFails has the take's merge fail the test if it is run.
func (w *holdWorld) mergeFails(t *testing.T) {
	w.daemon.takeMerge = func(context.Context) (vcs.PullResult, error) {
		t.Error("the merge ran")
		return vcs.PullResult{}, errors.New("no merge here")
	}
}

// A value set back, against the virtual base: with two merge bases, a write
// that sets a field back to the value one base holds is a change. The
// session's title (S1) and the run's move (H1), from the title as filed (B);
// the session then sets the title back: the take of that tip against M1 takes
// it; M1 landing after that write, the session's pull keeps it, with no
// conflict. The mirror: the records set the title back by hand after M1, and
// the session sets another: refused before the merge with the field kind's way
// out, the records' head as it was.
func TestAWriteBackToTheValueOneBaseHoldsIsAChange(t *testing.T) {
	t.Parallel()
	t.Run("at the take", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		filed := w.ran.Title
		w.crissCross(t, func() { w.retitle(t, w.session, "the session's") })
		w.retitle(t, w.session, filed)
		if n := w.takeBases(t); n != 2 {
			t.Fatalf("the take's merge bases: %d; want two", n)
		}
		w.takes(t)
		if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.Title != filed || got.Status != StatusInProgress {
			t.Errorf("the ticket after the take: %+v, %v", got, err)
		}
	})
	t.Run("at the session's pull", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		filed := w.ran.Title
		w.crissCross(t, func() { w.retitle(t, w.session, "the session's") })
		w.retitle(t, w.session, filed)
		refresh(t, w.session)
		clone := w.session.Store.Dir
		if bases := strings.Fields(testutil.GitOut(t, clone, "merge-base", "--all", "HEAD^1", "HEAD^2")); len(bases) != 2 {
			t.Fatalf("the pull's merge bases: %v; want two", bases)
		}
		if got, err := w.session.Store.ReadTicket(w.ran.ID); err != nil || got.Title != filed || got.Status != StatusInProgress || w.session.Store.InConflict(w.ran.ID) {
			t.Errorf("the clone after the pull: %+v, %v, in conflict %v, warned %v", got, err, w.session.Store.InConflict(w.ran.ID), w.warned)
		}
	})
	t.Run("the mirror at the take", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		w.crissCross(t, func() { w.retitle(t, w.session, "the session's") })
		w.retitle(t, w.daemon, w.ran.Title)
		w.retitle(t, w.session, "the session's again")
		w.mergeFails(t)
		w.refusesWith(t, "changes tickets/"+w.ran.ID+".json, whose title the records changed too, to another value", "the session's next `saasy ticket` command", head(t, w.daemon.Store.Dir))
	})
}

// With two merge bases that have one merge base of their own, the check
// before the merge judges each ticket against the entry git's virtual base
// holds. Both bases changed the run's ticket, so that entry is their own
// base's; main's version is set back to it by hand, so git takes the tip's
// whole, and a tip that drops saasy's comment is refused before the merge,
// judged whole against main's. And a tip whose version of a ticket main
// moved is the bases' merge, the session having only pulled it, is no
// change: git keeps main's, here one this binary cannot read, and the take
// is taken with nothing judged there.
func TestTheCheckFollowsGitsVirtualBase(t *testing.T) {
	t.Parallel()
	t.Run("main at the bases' own base, the tip dropping saasy's comment", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		records, clone := w.daemon.Store.Dir, w.session.Store.Dir
		path := "tickets/" + w.ran.ID + ".json"
		b := w.crissCross(t, func() { w.retitle(t, w.session, "the session's") })
		commitInClone(t, records, map[string]string{path: testutil.Git(t, records, "show", b+":"+path)}, "back by hand")
		commitInClone(t, clone, map[string]string{path: edited(t, clone, w.ran.ID, func(x *Ticket) { x.Comments = x.Comments[:1] })}, "by hand")
		if n := w.takeBases(t); n != 2 {
			t.Fatalf("the take's merge bases: %d; want two", n)
		}
		w.mergeFails(t)
		w.refusesWith(t, "changes "+path+", which does not hold comment 2 of the 2", "saasy charter sync", "")
	})
	t.Run("the tip holding the bases' merge of a ticket main moved", func(t *testing.T) {
		t.Parallel()
		w := newHoldWorld(t)
		records := w.daemon.Store.Dir
		w.crissCross(t, func() { mustCreate(t, w.session, Ticket{Title: "before the race"}) })
		later := strings.Replace(edited(t, records, w.ran.ID, func(x *Ticket) { x.Version++ }), `"title":`, `"assignee": "a later binary's", "title":`, 1)
		commitInClone(t, records, map[string]string{"tickets/" + w.ran.ID + ".json": later}, "a later binary's write")
		mine := mustCreate(t, w.session, Ticket{Title: "on top"})
		w.takes(t)
		if raw, err := os.ReadFile(w.daemon.Store.TicketPath(w.ran.ID)); err != nil || string(raw) != later {
			t.Errorf("the run's ticket after the take is not main's: %v\n%s", err, raw)
		}
		if _, err := w.daemon.Store.ReadTicket(mine.ID); err != nil {
			t.Errorf("the session's ticket did not reach the records: %v", err)
		}
	})
}

// A take over two merge bases that both changed the ticket, the session's
// comment (S1) and the run's move (H1), with no pull of the session's
// between: the run moves on to verifying and the session comments again on
// P1. Taken with main's status and both comments: read against S1 alone, the
// check or the merge would take the session's status for a change of its
// own.
func TestATakeOverTwoBasesThatBothChangedTheTicket(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	w.crissCross(t, func() { w.says(t, "the Architect's word") })
	w.runMoves(t, StatusInProgress, StatusVerifying, "")
	w.says(t, "again")
	if n := w.takeBases(t); n != 2 {
		t.Fatalf("the take's merge bases: %d; want two", n)
	}
	w.takes(t)
	got, err := w.daemon.Store.ReadTicket(w.ran.ID)
	if err != nil || got.Status != StatusVerifying || len(got.Comments) != 4 || got.Comments[2].Text != "the Architect's word" || got.Comments[3].Text != "again" {
		t.Errorf("the ticket after the take: %+v, %v", got, err)
	}
}

// The nested criss-cross, a criss-cross over another, made by two late pushes
// in a row with the session's pull between: crissCross twice, the session's
// titles "one" and then "two" beside the run's moves to in_progress and then
// verifying, the second pull merging the second pair over the first's two
// bases. The take's two merge bases then have two of their own, folded first.
// The run moves on to in_review and the session titles the ticket "three":
// taken, each side's change in the records. Read with no base below the top
// pair, or with only the first version there, a field the two sides changed
// apart from each other is a false conflict.
func TestANestedCrissCrossIsTaken(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	w.crissCross(t, func() { w.retitle(t, w.session, "one") })
	w.crissCross(t, func() { w.retitle(t, w.session, "two") })
	w.runMoves(t, StatusVerifying, StatusInReview, "")
	w.retitle(t, w.session, "three")
	if err := w.daemon.Repo.FetchBranchFrom(t.Context(), w.session.Store.Dir, "main", vcs.ArchitectRef); err != nil {
		t.Fatal(err)
	}
	fold, err := w.daemon.Repo.MergeFold(t.Context(), head(t, w.session.Store.Dir))
	if err != nil || len(fold.Commits) != 2 || fold.Under[1] == nil || len(fold.Under[1].Commits) != 2 {
		t.Fatalf("the take's fold: %+v, %v; want two merge bases with two of their own", fold, err)
	}
	w.takes(t)
	if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.Title != "three" || got.Status != StatusInReview {
		t.Errorf("the ticket after the take: %+v, %v", got, err)
	}
}

// A kept conflict the records move past: a conflict the session's pull kept
// with no comment of the session's, so that tickets/ holds the records'
// version as it is and git takes their later one cleanly: the run's move is
// followed, conflicts/ replayed onto it, and the pull warns again; the Chief
// then sets the title to the session's, and the next pull says the conflict
// stands with no field apart, and names no empty list.
func TestAConflictWithNoSessionCommentFollowsTheFolder(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	w.retitle(t, w.session, "the session's")
	refresh(t, w.mayor)
	w.retitle(t, w.mayor, "the Chief's")
	refresh(t, w.daemon)
	refresh(t, w.session)
	if !w.session.Store.InConflict(w.ran.ID) {
		t.Fatal("the session's pull kept no conflict; the row proves less than it says")
	}
	w.warned = nil
	w.moves(t, "")
	refresh(t, w.session)
	raw, _ := os.ReadFile(w.session.Store.ConflictPath(w.ran.ID))
	kept, err := ValidateTicketJSON(raw)
	if err != nil || kept.Status != StatusInProgress || kept.Title != "the session's" {
		t.Errorf("conflicts/ after the run's move: %+v, %v", kept, err)
	}
	if warned := strings.Join(w.warned, "\n"); !strings.Contains(warned, "conflict kept for tickets/"+w.ran.ID+".json still stands") || !strings.Contains(warned, "apart from it in title;") {
		t.Errorf("the pull after the run's move warned: %s", warned)
	}
	w.warned = nil
	refresh(t, w.mayor)
	w.retitle(t, w.mayor, "the session's")
	refresh(t, w.daemon)
	refresh(t, w.session)
	if warned := strings.Join(w.warned, "\n"); !strings.Contains(warned, "still stands") || !strings.Contains(warned, "with no field apart from it, and the conflict stands until resolve settles it") || strings.Contains(warned, "apart from it in") {
		t.Errorf("the pull after the Chief's title warned: %s", warned)
	}
	if !w.session.Store.InConflict(w.ran.ID) {
		t.Error("the pull settled the conflict")
	}
}

// An unreadable version: a ticket held in conflict whose records' version the
// session's next pull cannot read keeps conflicts/ as it was, and the pull's
// warning says so, and not that conflicts/ holds the session's own version.
func TestAHeldConflictTheRecordsMadeUnreadableIsLeftAsItWas(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	records := w.daemon.Store.Dir
	w.retitle(t, w.session, "the session's")
	w.says(t, "the Architect's word")
	refresh(t, w.mayor)
	w.retitle(t, w.mayor, "the Chief's")
	refresh(t, w.daemon)
	refresh(t, w.session)
	before, err := os.ReadFile(w.session.Store.ConflictPath(w.ran.ID))
	if err != nil {
		t.Fatalf("the session's pull kept no conflict: %v", err)
	}
	w.warned = nil
	later := strings.Replace(edited(t, records, w.ran.ID, func(x *Ticket) { x.Version++ }), `"title":`, `"assignee": "a later binary's", "title":`, 1)
	commitInClone(t, records, map[string]string{"tickets/" + w.ran.ID + ".json": later}, "a later binary's write")
	refresh(t, w.session)
	if after, err := os.ReadFile(w.session.Store.ConflictPath(w.ran.ID)); err != nil || string(after) != string(before) {
		t.Errorf("conflicts/ after the pull: %v\n%s\nwas\n%s", err, after, before)
	}
	if warned := strings.Join(w.warned, "\n"); !strings.Contains(warned, "the records' version is no ticket this binary can read") || !strings.Contains(warned, "so the two versions are not merged: tickets/ holds the records' version and conflicts/ is left as it was;") {
		t.Errorf("the pull warned: %s", warned)
	}
}

// A conflict the session's pull kept, whose ticket a writer of the records
// then deletes, which the next pull takes: --keep remote is refused, naming
// --keep local, since a deleted ticket is not put back from a conflict file;
// --keep local takes conflicts/ away, commits that alone, and leaves the
// clone clean; and the take nets the file away.
func TestAConflictWhoseTicketIsGoneIsResolvedLocal(t *testing.T) {
	t.Parallel()
	w := newHoldWorld(t)
	ctx := t.Context()
	records, clone := w.daemon.Store.Dir, w.session.Store.Dir
	w.retitle(t, w.session, "the session's")
	refresh(t, w.mayor)
	w.retitle(t, w.mayor, "the Chief's")
	refresh(t, w.daemon)
	refresh(t, w.session)
	testutil.Git(t, records, "rm", "-q", "tickets/"+w.ran.ID+".json")
	testutil.Git(t, records, "commit", "-q", "-m", "gone by hand")
	refresh(t, w.session)
	if _, err := os.Lstat(w.session.Store.TicketPath(w.ran.ID)); !errors.Is(err, os.ErrNotExist) || !w.session.Store.InConflict(w.ran.ID) {
		t.Fatalf("the clone after the deletion: tickets/ %v, in conflict %v", err, w.session.Store.InConflict(w.ran.ID))
	}
	if _, err := w.session.Resolve(ctx, w.ran.ID, "remote"); err == nil || !strings.Contains(err.Error(), "--keep remote is refused, since tickets/"+w.ran.ID+".json is gone, and a deleted ticket is not put back from a conflict file") || !strings.Contains(err.Error(), "`saasy ticket resolve "+w.ran.ID+" --keep local`") {
		t.Errorf("--keep remote of a ticket that is gone: %v", err)
	}
	if !w.session.Store.InConflict(w.ran.ID) {
		t.Fatal("the refused keep took the conflict away")
	}
	if _, err := w.session.Resolve(ctx, w.ran.ID, "local"); err != nil {
		t.Fatalf("--keep local of a ticket that is gone: %v", err)
	}
	if status := testutil.GitOut(t, clone, "status", "--porcelain", "--untracked-files=all"); status != "" || w.session.Store.InConflict(w.ran.ID) {
		t.Errorf("the clone after --keep local: in conflict %v, status:\n%s", w.session.Store.InConflict(w.ran.ID), status)
	}
	w.takes(t)
	if _, err := os.Lstat(w.daemon.Store.TicketPath(w.ran.ID)); !errors.Is(err, os.ErrNotExist) || w.daemon.Store.InConflict(w.ran.ID) {
		t.Errorf("the records after the take: tickets/ %v, in conflict %v", err, w.daemon.Store.InConflict(w.ran.ID))
	}
}

// A gone ticket's conflict: in the Architect's clone, a conflict the records
// hold whose ticket is gone, deleted on the daemon's machine while the
// Chief's changed it, is the records' whichever keep is asked: both say it is
// settled on a machine, and --keep remote does not name --keep local, which
// would be refused for the same reason.
func TestAConflictTheRecordsHoldIsTheirsWhateverTheKeep(t *testing.T) {
	t.Parallel()
	_, daemon, id := goneHere(t)
	var warned []string
	session := architectService(t, daemon, &warned)
	refresh(t, session)
	for _, keep := range []string{"remote", "local"} {
		_, err := session.Resolve(t.Context(), id, keep)
		if err == nil || !strings.Contains(err.Error(), "is in conflict in the records themselves, edited on two machines: the conflict is settled on a machine") || strings.Contains(err.Error(), "--keep") {
			t.Errorf("--keep %s of the records' conflict: %v", keep, err)
		}
	}
	if !session.Store.InConflict(id) {
		t.Error("a refused keep took the conflict away")
	}
}
