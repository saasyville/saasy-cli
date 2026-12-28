//go:build integration

package ticket

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// atOrigin is ticket id as origin holds it, read through the other machine's
// clone after a pull.
func atOrigin(t *testing.T, other *Service, id string) *Ticket {
	t.Helper()
	refresh(t, other)
	tk, err := other.Store.ReadTicket(id)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// indexVersion is the version the index's row of ticket id holds.
func indexVersion(t *testing.T, svc *Service, id string) int {
	t.Helper()
	e, err := svc.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return e.Ticket.Version
}

func TestACommentWithNoFetchGivesTheFetchErrorAndWritesNothing(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnings []string
	here := heldService(t, remote, "host-a", &warnings)
	here.Prefix = "ex"
	tk := mustCreate(t, here, Ticket{Title: "waits"})
	if err := os.Rename(remote, remote+".away"); err != nil {
		t.Fatal(err)
	}
	got, err := here.SayAtOrigin(t.Context(), tk.ID, tk.Version, "not sent")
	if got != nil || err == nil {
		t.Fatalf("comment with a failed fetch: %+v, %v", got, err)
	}
	testutil.SaysEach(t, "the missing comment", err.Error(), "records", "could not be fetched", "git fetch", remote, "nothing was commented", tk.ID)
	if saved, err := here.Store.ReadTicket(tk.ID); err != nil || saved.Version != tk.Version || len(saved.Comments) != len(tk.Comments) {
		t.Errorf("after the failed fetch: %+v, %v", saved, err)
	}
}

// A machine's comment is written at origin, or its commit is undone, and only
// on the ticket as it was judged: one that lands is at origin, as saasy, carrying no
// run; one on a ticket another machine moved since it was judged is refused
// and nothing written; one whose push loses to another machine's commit is
// undone, its index row with it, the tree clean, the next judgement reading
// the version the records hold; one whose push lands and loses its answer
// stands; one on a ticket in conflict is refused; one beside a kept, unpushed
// move of the same ticket on this machine lands, carrying the move with it;
// and a run's own move after a comment on its ticket is not failed by it.
func TestAMachinesCommentLandsOnTheTicketAsJudgedOrIsNotWritten(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnHere, warnOther []string
	mayor := heldService(t, remote, "host-b", &warnOther)
	refresh(t, mayor)
	here := heldService(t, remote, "host-a", &warnHere)
	own := here.As(config.ActorSaasy, "")
	ctx := context.Background()
	records := here.Store.Dir
	head := func() string { return testutil.GitOut(t, records, "rev-parse", "HEAD") }
	clean := func(what string) {
		t.Helper()
		if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
			t.Errorf("the tree after %s:\n%s", what, status)
		}
	}

	// Landed: at origin, as saasy, with no run, one version on.
	tk := mustCreate(t, mayor, Ticket{Title: "waits"})
	refresh(t, here)
	said, err := own.SayAtOrigin(ctx, tk.ID, tk.Version, "host-a passes this ticket over")
	if err != nil || said.Version != tk.Version+1 {
		t.Fatalf("a comment on the ticket as judged: %+v, %v", said, err)
	}
	got := atOrigin(t, mayor, tk.ID)
	if last := got.Comments[len(got.Comments)-1]; got.Version != tk.Version+1 || last.Author != config.ActorSaasy || last.Run != "" || last.Text != "host-a passes this ticket over" {
		t.Errorf("the ticket at origin: version %d, %+v", got.Version, last)
	}

	// Moved since it was judged: another machine's write landed between the
	// judgement and the write. Nothing is written.
	judged := got.Version
	if _, err := mayor.Comment(ctx, tk.ID, "the Chief's word"); err != nil {
		t.Fatal(err)
	}
	before := testutil.GitOut(t, remote, "rev-parse", "main")
	var refusal *RefusedError
	if _, err := own.SayAtOrigin(ctx, tk.ID, judged, "stale"); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "it moved since") {
		t.Fatalf("a comment on a ticket moved since it was judged: %v", err)
	}
	if after := testutil.GitOut(t, remote, "rev-parse", "main"); after != before || head() != before {
		t.Errorf("origin at %s and the records at %s after a refusal, want both at %s", after, head(), before)
	}
	clean("a refusal")

	// Lost: another machine's commit lands between the pull and the push.
	// Undone, its index row with it; the next judgement reads the version
	// the records hold.
	v := indexVersion(t, here, tk.ID)
	before = head()
	own.claimPush = func(ctx context.Context, commit, expect string) error {
		own.claimPush = nil
		mustCreate(t, mayor, Ticket{Title: "filed between the pull and the push"})
		return here.Repo.PushCommitExpecting(ctx, commit, expect)
	}
	var lost *CommentLostError
	if _, err := own.SayAtOrigin(ctx, tk.ID, v, "lost"); !errors.As(err, &lost) || !strings.Contains(lost.Why, "another commit landed at origin first") {
		t.Fatalf("a comment whose push lost: %v", err)
	}
	if head() != before || indexVersion(t, here, tk.ID) != v {
		t.Errorf("after the undo the records are at %s (want %s) and the index holds version %d (want %d)", head(), before, indexVersion(t, here, tk.ID), v)
	}
	if kept, _ := here.Store.ReadTicket(tk.ID); kept.Version != v || strings.Contains(kept.Comments[len(kept.Comments)-1].Text, "lost") {
		t.Errorf("the ticket's file after the undo: %+v", kept)
	}
	clean("an undone comment")
	if got := atOrigin(t, mayor, tk.ID); got.Version != v {
		t.Errorf("origin holds version %d after a lost comment, want %d", got.Version, v)
	}

	// Landed, its answer lost: the push went through and reported a cut
	// connection. It stands.
	refresh(t, here)
	v = indexVersion(t, here, tk.ID)
	own.claimPush = func(ctx context.Context, commit, expect string) error {
		own.claimPush = nil
		if err := here.Repo.PushCommitExpecting(ctx, commit, expect); err != nil {
			return err
		}
		return errors.New("the connection dropped")
	}
	if _, err := own.SayAtOrigin(ctx, tk.ID, v, "landed quietly"); err != nil {
		t.Fatalf("a comment that landed with its answer lost: %v", err)
	}
	if got := atOrigin(t, mayor, tk.ID); got.Version != v+1 || got.Comments[len(got.Comments)-1].Text != "landed quietly" {
		t.Errorf("origin after a comment that landed with its answer lost: version %d", got.Version)
	}

	// A kept, unpushed move of the same ticket here: the comment's push
	// carries it, and both are at origin.
	refresh(t, here)
	if err := os.Rename(remote, remote+".away"); err != nil {
		t.Fatal(err)
	}
	moved, err := here.Comment(ctx, tk.ID, "a write whose push failed, kept here")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(remote+".away", remote); err != nil {
		t.Fatal(err)
	}
	if _, err := own.SayAtOrigin(ctx, tk.ID, moved.Version, "beside a kept move"); err != nil {
		t.Fatalf("a comment beside a kept move: %v", err)
	}
	got = atOrigin(t, mayor, tk.ID)
	if n := len(got.Comments); got.Version != moved.Version+1 || got.Comments[n-2].Text != "a write whose push failed, kept here" || got.Comments[n-1].Text != "beside a kept move" {
		t.Errorf("origin after a comment beside a kept move: version %d, %+v", got.Version, got.Comments)
	}

	// In conflict: this machine's kept move and another machine's of the same
	// ticket meet at the pull. Nothing is written.
	if err := os.Rename(remote, remote+".away"); err != nil {
		t.Fatal(err)
	}
	mine, err := here.Comment(ctx, tk.ID, "this machine's")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(remote+".away", remote); err != nil {
		t.Fatal(err)
	}
	if _, err := mayor.Comment(ctx, tk.ID, "the other machine's"); err != nil {
		t.Fatal(err)
	}
	if _, err := own.SayAtOrigin(ctx, tk.ID, mine.Version, "in conflict"); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "is in conflict") {
		t.Fatalf("a comment on a ticket in conflict: %v", err)
	}
	if got := atOrigin(t, mayor, tk.ID); strings.Contains(got.Comments[len(got.Comments)-1].Text, "in conflict") {
		t.Error("a comment on a ticket in conflict reached origin")
	}

	// A run's own moves are judged by status, round, and latest run, never
	// by version: a comment on its ticket while it goes fails none of them.
	run := mustCreate(t, mayor, Ticket{Title: "going"})
	refresh(t, here)
	runner := here.As(config.ActorSaasy, thisRun)
	rec := claimRecord(here, thisRun, run)
	claimed, err := runner.Transition(ctx, run.ID, []string{StatusReady}, StatusClaimed, "", rec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := own.SayAtOrigin(ctx, run.ID, claimed.Version, "its shadow is not started"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Transition(ctx, run.ID, []string{StatusClaimed}, StatusInProgress, "", rec); err != nil {
		t.Errorf("a run's move after a comment on its ticket: %v", err)
	}
}

// A machine's comment whose push does not report while origin cannot be
// asked is its own outcome, counted as said by its caller, and undone here,
// its index row with it, so that it waits for no later push; one that cannot
// undo itself stays in the records for the next push, its own outcome too.
func TestAMachinesCommentOfUnknownLandingIsUndoneAndOneThatCannotUndoIsKept(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnHere, warnOther []string
	mayor := heldService(t, remote, "host-b", &warnOther)
	refresh(t, mayor)
	here := heldService(t, remote, "host-a", &warnHere)
	own := here.As(config.ActorSaasy, "")
	ctx := context.Background()
	records := here.Store.Dir
	head := func() string { return testutil.GitOut(t, records, "rev-parse", "HEAD") }
	tk := mustCreate(t, mayor, Ticket{Title: "waits"})
	refresh(t, here)

	away := func() {
		if err := os.Rename(remote, remote+".away"); err != nil {
			t.Fatal(err)
		}
	}
	back := func() {
		if err := os.Rename(remote+".away", remote); err != nil {
			t.Fatal(err)
		}
	}
	before := head()
	own.claimPush = func(context.Context, string, string) error {
		away()
		return errors.New("no answer")
	}
	var unknown *CommentUnknownError
	_, err := own.SayAtOrigin(ctx, tk.ID, tk.Version, "unknown")
	back()
	if !errors.As(err, &unknown) || !strings.Contains(unknown.Why, "origin could not be asked") {
		t.Fatalf("a comment whose landing could not be found out: %v", err)
	}
	if head() != before || indexVersion(t, here, tk.ID) != tk.Version {
		t.Errorf("after an unknown landing the records are at %s (want %s), the index at version %d (want %d)", head(), before, indexVersion(t, here, tk.ID), tk.Version)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the tree after an unknown landing:\n%s", status)
	}

	// The commit cannot be undone: the branch moved past it before the undo.
	own.claimPush = func(context.Context, string, string) error {
		away()
		if err := os.WriteFile(filepath.Join(records, "elsewhere"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, records, "add", "elsewhere")
		testutil.Git(t, records, "commit", "-q", "-m", "a commit past the comment's")
		return errors.New("no answer")
	}
	var kept *CommentKeptError
	_, err = own.SayAtOrigin(ctx, tk.ID, tk.Version, "kept")
	back()
	if !errors.As(err, &kept) || !strings.Contains(kept.Why, "the undo failed") {
		t.Fatalf("a comment that could not undo itself: %v", err)
	}
	if log := testutil.GitOut(t, records, "log", "--format=%s", "-2"); !strings.Contains(log, "ticket "+tk.ID+": comment") {
		t.Errorf("the comment that could not undo itself is not in the records:\n%s", log)
	}
}

// A machine's comment whose push hangs, origin having answered its pull,
// ends within its bound under the records lock and is undone, so that a run's
// move of the same ticket on this machine, waiting for the lock meanwhile, is
// not refused. By the bounds' defaults the pull, the commit, the push, the
// settling, and the undo end within ninety seconds of the lock's taking, and
// the whole, the reads of the records' commit and a failed commit's cleanup
// among it, inside a records writer's two-minute wait.
func TestAMachinesCommentWhosePushHangsLetsARunsMoveHaveTheRecords(t *testing.T) {
	testutil.RequireGit(t)
	if sayWrite != 60*time.Second || saySettle != 75*time.Second || lockWait != 2*time.Minute ||
		max(saySettle, sayWrite+headWait)+vcs.CleanupBound > 90*time.Second || sayWrite+2*headWait+vcs.CleanupBound >= lockWait {
		t.Fatalf("the comment's bounds %s and %s, the reads' %s, and vcs's cleanup %s against the records lock's wait %s", sayWrite, saySettle, headWait, vcs.CleanupBound, lockWait)
	}
	// Shortened: the write's bound long enough for its pull and its commit,
	// and the settling for its asks of origin, under a whole tier's load; the
	// run's wait for the lock above the settling and vcs's undo after it.
	write, settle, wait := sayWrite, saySettle, lockWait
	t.Cleanup(func() { sayWrite, saySettle, lockWait = write, settle, wait })
	sayWrite, saySettle, lockWait = 8*time.Second, 20*time.Second, 45*time.Second
	if saySettle+vcs.CleanupBound >= lockWait {
		t.Fatalf("the run's wait %s is not above the settling %s and vcs's undo %s", lockWait, saySettle, vcs.CleanupBound)
	}
	remote := testutil.BareRemote(t)
	var warnHere, warnOther []string
	mayor := heldService(t, remote, "host-b", &warnOther)
	refresh(t, mayor)
	here := heldService(t, remote, "host-a", &warnHere)
	own := here.As(config.ActorSaasy, "")
	ctx := context.Background()
	tk := mustCreate(t, mayor, Ticket{Title: "going"})
	refresh(t, here)
	runner := here.As(config.ActorSaasy, thisRun)
	rec := claimRecord(here, thisRun, tk)
	claimed, err := runner.Transition(ctx, tk.ID, []string{StatusReady}, StatusClaimed, "", rec)
	if err != nil {
		t.Fatal(err)
	}
	hanging := make(chan struct{})
	own.claimPush = func(ctx context.Context, _, _ string) error {
		close(hanging)
		<-ctx.Done()
		return ctx.Err()
	}
	wctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	said := make(chan error, 1)
	go func() {
		_, err := own.SayAtOrigin(wctx, tk.ID, claimed.Version, "its shadow is not started")
		said <- err
	}()
	select {
	case <-hanging:
	case err := <-said:
		t.Fatalf("the comment ended before its push: %v", err)
	}
	if _, err := runner.Transition(ctx, tk.ID, []string{StatusClaimed}, StatusInProgress, "", rec); err != nil {
		t.Errorf("a run's move while a comment's push hung: %v", err)
	}
	// Settled as lost or, where origin could not be asked in time, as not
	// known: undone either way.
	var lost *CommentLostError
	var unknown *CommentUnknownError
	if err := <-said; !errors.As(err, &lost) && !errors.As(err, &unknown) {
		t.Errorf("a comment whose push hung past its bound: %v", err)
	}
	hung := func(c Comment) bool { return c.Text == "its shadow is not started" }
	if kept, err := here.Store.ReadTicket(tk.ID); err != nil || slices.ContainsFunc(kept.Comments, hung) {
		t.Errorf("the records here after a hung comment: %v, %+v", err, kept)
	}
	if got := atOrigin(t, mayor, tk.ID); got.Status != StatusInProgress || slices.ContainsFunc(got.Comments, hung) {
		t.Errorf("origin after a hung comment and the run's move: %s, %+v", got.Status, got.Comments)
	}
}

// The write alone: a machine's comment on a ticket whose run goes on this
// machine, beside a kept, unpushed move of that run's, lands carrying the
// move with it, and the run's next move is not refused by it. The daemon's
// row of a shadow's comment reaches it through a tick
// (internal/daemon/waits_integration_test.go).
func TestAMachinesCommentBesideAKeptMoveOfARunHereCarriesTheMove(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnHere, warnOther []string
	mayor := heldService(t, remote, "host-b", &warnOther)
	refresh(t, mayor)
	here := heldService(t, remote, "host-a", &warnHere)
	own := here.As(config.ActorSaasy, "")
	ctx := context.Background()
	tk := mustCreate(t, mayor, Ticket{Title: "its real run goes here"})
	refresh(t, here)
	runner := here.As(config.ActorSaasy, thisRun)
	rec := claimRecord(here, thisRun, tk)
	if _, err := runner.Transition(ctx, tk.ID, []string{StatusReady}, StatusClaimed, "", rec); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(remote, remote+".away"); err != nil {
		t.Fatal(err)
	}
	moved, err := runner.Transition(ctx, tk.ID, []string{StatusClaimed}, StatusInProgress, "", rec)
	if rerr := os.Rename(remote+".away", remote); rerr != nil {
		t.Fatal(rerr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if got := atOrigin(t, mayor, tk.ID); got.Status != StatusClaimed {
		t.Fatalf("the run's move reached origin, which was away: %s", got.Status)
	}
	shadow := "host-a does not start this ticket's shadow"
	if _, err := own.SayAtOrigin(ctx, tk.ID, moved.Version, shadow); err != nil {
		t.Fatalf("a shadow's comment beside a kept move of a run here: %v", err)
	}
	if got := atOrigin(t, mayor, tk.ID); got.Status != StatusInProgress || got.Version != moved.Version+1 || got.Comments[len(got.Comments)-1].Text != shadow {
		t.Errorf("origin after the shadow's comment: %s at version %d, %+v", got.Status, got.Version, got.Comments)
	}
	if _, err := runner.Transition(ctx, tk.ID, []string{StatusInProgress}, StatusVerifying, "", rec); err != nil {
		t.Errorf("the run's next move after the shadow's comment: %v", err)
	}
}

// A comment undone whose index row cannot be put back leaves the index to be
// rebuilt at the next read, though the records' commit is where the index
// was last built: the next judgement reads the version the records hold.
func TestAnIndexRowNotPutBackAfterAnUndoIsRebuiltAtTheNextRead(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnHere, warnOther []string
	mayor := heldService(t, remote, "host-b", &warnOther)
	refresh(t, mayor)
	here := heldService(t, remote, "host-a", &warnHere)
	own := here.As(config.ActorSaasy, "")
	tk := mustCreate(t, mayor, Ticket{Title: "waits"})
	refresh(t, here)
	own.claimPush = func(context.Context, string, string) error {
		if err := os.Rename(remote, remote+".away"); err != nil {
			t.Fatal(err)
		}
		if _, err := here.Index.db.Exec(`CREATE TRIGGER refuse_put_back BEFORE UPDATE ON tickets BEGIN SELECT RAISE(ABORT, 'the test refuses the put-back'); END`); err != nil {
			t.Fatal(err)
		}
		return errors.New("no answer")
	}
	var unknown *CommentUnknownError
	_, err := own.SayAtOrigin(context.Background(), tk.ID, tk.Version, "unknown")
	if rerr := os.Rename(remote+".away", remote); rerr != nil {
		t.Fatal(rerr)
	}
	if !errors.As(err, &unknown) {
		t.Fatalf("a comment whose landing could not be found out: %v", err)
	}
	if !slices.ContainsFunc(warnHere, func(w string) bool { return strings.Contains(w, "index row was not put back") }) || indexVersion(t, here, tk.ID) != tk.Version+1 {
		t.Fatalf("the put-back did not fail as the test set it up: index at version %d; warned %q", indexVersion(t, here, tk.ID), warnHere)
	}
	if _, err := here.Index.db.Exec(`DROP TRIGGER refuse_put_back`); err != nil {
		t.Fatal(err)
	}
	refresh(t, here)
	if v := indexVersion(t, here, tk.ID); v != tk.Version {
		t.Errorf("the next read's index holds version %d, the records %d", v, tk.Version)
	}
}
