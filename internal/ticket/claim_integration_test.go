//go:build integration

package ticket

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// heldService is gitService with the guard run first, as a command runs it:
// the form the daemon's runs write through.
func heldService(t *testing.T, remote, machine string, warnings *[]string) *Service {
	t.Helper()
	svc := gitService(t, remote, machine, warnings)
	if err := svc.Repo.Guard(t.Context()); err != nil {
		t.Fatal(err)
	}
	return svc
}

const (
	thisRun  = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e11"
	otherRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12"
)

func claimRecord(svc *Service, run string, t *Ticket) *RunRecord {
	return &RunRecord{RunID: run, Ticket: t.ID, BuilderPart: BuilderPart{Builder: t.To}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now()}
}

// The unattended claim: two machines' daemons start a run of the same
// ticket; the claim whose push loses is undone and its run refused, so the
// ticket is never run twice. Settled by the push, as the lease is: a push
// that fails without saying so is settled by asking origin where its branch
// is.
func TestAClaimWhosePushLosesIsUndoneAndTheTicketIsNotRun(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnHere, warnOther []string
	mayor := heldService(t, remote, "host-b", &warnOther)
	refresh(t, mayor)
	tk := mustCreate(t, mayor, Ticket{Title: "run me"})
	here := heldService(t, remote, "host-a", &warnHere)
	refresh(t, here)
	other := heldService(t, remote, "host-b", &warnOther)
	refresh(t, other)
	hereOwn, otherOwn := here.As(config.ActorSaasy, thisRun), other.As(config.ActorSaasy, otherRun)
	hereOwn.Unattended, otherOwn.Unattended = true, true
	ctx := context.Background()
	records := here.Store.Dir
	before := testutil.GitOut(t, records, "rev-parse", "HEAD")

	// The race: this machine has pulled and read the ticket ready; the other
	// machine's claim lands between this machine's read and its push.
	hereOwn.claimPush = func(ctx context.Context, commit, expect string) error {
		hereOwn.claimPush = nil
		if _, err := otherOwn.Transition(ctx, tk.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(other, otherRun, tk)); err != nil {
			t.Errorf("the other machine's claim: %v", err)
		}
		return here.Repo.PushCommitExpecting(ctx, commit, expect)
	}
	// The loss is read again: the ticket is the other machine's now, and this
	// machine's claim is refused by what the ticket has become, with its own
	// commit undone.
	rec := claimRecord(here, thisRun, tk)
	_, err := hereOwn.Transition(ctx, tk.ID, []string{StatusReady}, StatusClaimed, "", rec)
	if err == nil || !strings.Contains(err.Error(), "something else changed it") {
		t.Fatalf("this machine's claim: %v", err)
	}
	if !strings.Contains(strings.Join(warnHere, "\n"), "another commit landed at origin first; reading ticket "+tk.ID+" again") {
		t.Errorf("the second read is said: %v", warnHere)
	}
	if rec.Status != "" {
		t.Errorf("the record in hand keeps its status, got %q", rec.Status)
	}
	// Undone and pulled: this machine's records are the other machine's claim, its
	// own run's record is nowhere, the tree is clean, and the index agrees.
	otherHead := testutil.GitOut(t, other.Store.Dir, "rev-parse", "HEAD")
	if head := testutil.GitOut(t, records, "rev-parse", "HEAD"); head != otherHead || head == before {
		t.Errorf("this machine's records are at %s; want the other machine's claim %s", head, otherHead)
	}
	if got, err := here.Store.ReadTicket(tk.ID); err != nil || got.Status != StatusClaimed || got.Version != tk.Version+1 {
		t.Errorf("the ticket on this machine: %+v, %v", got, err)
	}
	if _, err := os.Lstat(here.Store.RunPath(thisRun)); !os.IsNotExist(err) {
		t.Errorf("this machine's run record is still there: %v", err)
	}
	if _, err := other.Store.ReadRun(otherRun); err != nil {
		t.Errorf("the other machine's run record is missing on the other machine: %v", err)
	}
	if _, err := here.Store.ReadRun(otherRun); err != nil {
		t.Errorf("the other machine's run record did not reach this machine: %v", err)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("this machine's tree after the undone claim:\n%s", status)
	}
	if e, err := here.Index.Get("", tk.ID); err != nil || e.Ticket.Status != StatusClaimed {
		t.Errorf("this machine's index: %+v, %v", e, err)
	}
	if log := testutil.GitOut(t, records, "log", "--format=%s", "origin/main"); strings.Contains(log, thisRun) {
		t.Errorf("this machine's claim reached origin:\n%s", log)
	}
	// The run the other machine's claim won ends as any run does.
	rec2 := claimRecord(other, otherRun, tk)
	rec2.Status = StatusClaimed
	if _, err := otherOwn.Transition(ctx, tk.ID, []string{StatusClaimed}, StatusInProgress, "", rec2); err != nil {
		t.Errorf("the other machine's run goes on: %v", err)
	}

	// The slow path: this machine's pull before its claim brings the other's
	// claim in, and the claim is refused before any commit.
	refresh(t, mayor)
	tk2 := mustCreate(t, mayor, Ticket{Title: "and me"})
	refresh(t, here)
	if _, err := otherOwn.Transition(ctx, tk2.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(other, otherRun, tk2)); err != nil {
		t.Fatal(err)
	}
	head := testutil.GitOut(t, records, "rev-parse", "HEAD")
	_, err = hereOwn.Transition(ctx, tk2.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(here, thisRun, tk2))
	if err == nil || !strings.Contains(err.Error(), "something else changed it") {
		t.Errorf("a claim of a ticket another machine claimed before the pull: %v", err)
	}
	if after := testutil.GitOut(t, records, "rev-parse", "HEAD"); after == head {
		t.Error("the pull before the claim did not bring the other machine's claim in")
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("this machine's tree after the refused claim:\n%s", status)
	}
}

// A claim push that fails without saying "lost" is settled by asking origin:
// landed with its answer lost, the claim stands; not landed, it is undone and
// the run refused; landed elsewhere, undone the same.
func TestAFailedClaimPushIsSettledByWhereOriginsBranchIs(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnHere, warnOther []string
	mayor := heldService(t, remote, "host-b", &warnOther)
	refresh(t, mayor)
	here := heldService(t, remote, "host-a", &warnHere)
	own := here.As(config.ActorSaasy, thisRun)
	own.Unattended = true
	ctx := context.Background()
	records := here.Store.Dir

	// Landed, the answer lost: the push went through and reported a cut
	// connection; origin is at the claim, so the claim stands and the
	// clone's note of origin moves to it.
	tk := mustCreate(t, mayor, Ticket{Title: "one"})
	refresh(t, here)
	own.claimPush = func(ctx context.Context, commit, expect string) error {
		own.claimPush = nil
		if err := here.Repo.PushCommitExpecting(ctx, commit, expect); err != nil {
			return err
		}
		return errors.New("the connection dropped")
	}
	moved, err := own.Transition(ctx, tk.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(here, thisRun, tk))
	if err != nil || moved.Status != StatusClaimed {
		t.Fatalf("a claim that landed with its answer lost: %+v, %v", moved, err)
	}
	head := testutil.GitOut(t, records, "rev-parse", "HEAD")
	if at := testutil.GitOut(t, records, "rev-parse", "refs/remotes/origin/main"); at != head {
		t.Errorf("the clone notes origin at %s, want the claim %s", at, head)
	}
	if !strings.Contains(strings.Join(warnHere, "\n"), "landed at origin, though the push reported") {
		t.Errorf("the lost answer is said: %v", warnHere)
	}

	// Not landed: the push reported nothing and origin is where the pull
	// left it. Undone, and refused saying so.
	refresh(t, mayor)
	tk2 := mustCreate(t, mayor, Ticket{Title: "two"})
	refresh(t, here)
	before := testutil.GitOut(t, records, "rev-parse", "HEAD")
	own.claimPush = func(context.Context, string, string) error { return errors.New("no answer") }
	_, err = own.Transition(ctx, tk2.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(here, thisRun, tk2))
	var lost *ClaimLostError
	if !errors.As(err, &lost) || !strings.Contains(lost.Why, "did not land") {
		t.Fatalf("a claim whose push did not land: %v", err)
	}
	if after := testutil.GitOut(t, records, "rev-parse", "HEAD"); after != before {
		t.Errorf("the records are at %s after the undo, want %s", after, before)
	}
	if got, _ := here.Store.ReadTicket(tk2.ID); got == nil || got.Status != StatusReady {
		t.Errorf("the ticket after the undone claim: %+v", got)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the tree after the undo:\n%s", status)
	}
	// And the next claim, with the push working, goes through.
	own.claimPush = nil
	if _, err := own.Transition(ctx, tk2.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(here, thisRun, tk2)); err != nil {
		t.Fatalf("the claim once the push works: %v", err)
	}
	if got := testutil.GitOut(t, records, "ls-remote", "--heads", remote); !strings.HasPrefix(got, testutil.GitOut(t, records, "rev-parse", "HEAD")) {
		t.Errorf("the claim is not at origin: %q", got)
	}

	// Landed, the answer lost, and origin moved on since (the Chief filed
	// a ticket before origin was asked): the claim is in origin's history,
	// so it stands, and the records are pulled up to origin.
	refresh(t, mayor)
	tk4 := mustCreate(t, mayor, Ticket{Title: "four"})
	refresh(t, here)
	own.claimPush = func(ctx context.Context, commit, expect string) error {
		own.claimPush = nil
		if err := here.Repo.PushCommitExpecting(ctx, commit, expect); err != nil {
			return err
		}
		refresh(t, mayor)
		mustCreate(t, mayor, Ticket{Title: "filed meanwhile"})
		return errors.New("the connection dropped")
	}
	moved, err = own.Transition(ctx, tk4.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(here, thisRun, tk4))
	if err != nil || moved.Status != StatusClaimed {
		t.Fatalf("a claim that landed and was followed by another commit: %+v, %v", moved, err)
	}
	if head, at := testutil.GitOut(t, records, "rev-parse", "HEAD"), testutil.GitOut(t, records, "rev-parse", "refs/remotes/origin/main"); head != at {
		t.Errorf("after the settle the records are at %s and origin at %s", head, at)
	}
	if got, _ := here.Store.ReadTicket(tk4.ID); got == nil || got.Status != StatusClaimed {
		t.Errorf("the ticket after the settle: %+v", got)
	}
	if !strings.Contains(strings.Join(warnHere, "\n"), "origin has moved on since") {
		t.Errorf("the settle is said: %v", warnHere)
	}

	// Lost to a commit that is not a claim of this ticket (the Chief filed
	// another ticket between the pull and the push): read again and tried
	// again, and the claim lands on the second try.
	refresh(t, mayor)
	tk5 := mustCreate(t, mayor, Ticket{Title: "five"})
	refresh(t, here)
	pushes := 0
	own.claimPush = func(ctx context.Context, commit, expect string) error {
		pushes++
		if pushes == 1 {
			refresh(t, mayor)
			mustCreate(t, mayor, Ticket{Title: "filed between the pull and the push"})
		}
		return here.Repo.PushCommitExpecting(ctx, commit, expect)
	}
	warnHere = nil
	moved, err = own.Transition(ctx, tk5.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(here, thisRun, tk5))
	if err != nil || moved.Status != StatusClaimed || pushes != 2 {
		t.Fatalf("a claim lost to an unrelated commit: %+v, %v, %d pushes", moved, err, pushes)
	}
	if !strings.Contains(strings.Join(warnHere, "\n"), "reading ticket "+tk5.ID+" again (attempt 1)") {
		t.Errorf("the second try is said: %v", warnHere)
	}
	if got := testutil.GitOut(t, records, "ls-remote", "--heads", remote); !strings.HasPrefix(got, testutil.GitOut(t, records, "rev-parse", "HEAD")) {
		t.Errorf("the claim is not at origin: %q", got)
	}
	// Lost every time: refused after the bounded tries, undone, clean.
	refresh(t, mayor)
	tk6 := mustCreate(t, mayor, Ticket{Title: "six"})
	refresh(t, here)
	pushes = 0
	own.claimPush = func(ctx context.Context, commit, expect string) error {
		pushes++
		refresh(t, mayor)
		mustCreate(t, mayor, Ticket{Title: "always in the way"})
		return here.Repo.PushCommitExpecting(ctx, commit, expect)
	}
	_, err = own.Transition(ctx, tk6.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(here, thisRun, tk6))
	if !errors.As(err, &lost) || !lost.Rejected || pushes != claimAttempts {
		t.Fatalf("a claim that keeps losing: %v, %d pushes", err, pushes)
	}
	if got, _ := here.Store.ReadTicket(tk6.ID); got == nil || got.Status != StatusReady {
		t.Errorf("the ticket after the refused claim: %+v", got)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the tree after the refused claim:\n%s", status)
	}
	// Lost to the other machine's claim of the very ticket: the second
	// read finds it claimed and refuses by what it has become.
	refresh(t, mayor)
	tk7 := mustCreate(t, mayor, Ticket{Title: "seven"})
	refresh(t, here)
	otherOwn := mayor.As(config.ActorSaasy, otherRun)
	otherOwn.Unattended = true
	own.claimPush = func(ctx context.Context, commit, expect string) error {
		own.claimPush = nil
		if _, err := otherOwn.Transition(ctx, tk7.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(mayor, otherRun, tk7)); err != nil {
			t.Errorf("the other machine's claim: %v", err)
		}
		return here.Repo.PushCommitExpecting(ctx, commit, expect)
	}
	_, err = own.Transition(ctx, tk7.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(here, thisRun, tk7))
	if err == nil || !strings.Contains(err.Error(), "something else changed it") {
		t.Errorf("a claim lost to the other machine's claim of the ticket: %v", err)
	}

	// The context used up by the time the push fails (a hanging network
	// that ate the whole budget): origin cannot be asked either way, the
	// undo runs under its own bound all the same, and the refusal says what
	// to do if the claim landed.
	refresh(t, mayor)
	tk8 := mustCreate(t, mayor, Ticket{Title: "eight"})
	refresh(t, here)
	before = testutil.GitOut(t, records, "rev-parse", "HEAD")
	gone, cancel := context.WithCancel(ctx)
	own.claimPush = func(context.Context, string, string) error {
		cancel()
		return errors.New("the connection hung until the budget was spent")
	}
	_, err = own.Transition(gone, tk8.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(here, thisRun, tk8))
	if !errors.As(err, &lost) || lost.Rejected || !strings.Contains(lost.Why, "could not be asked") || !strings.Contains(lost.Why, "--status ready") {
		t.Fatalf("a claim whose push failed with the context used up: %v", err)
	}
	if after := testutil.GitOut(t, records, "rev-parse", "HEAD"); after != before {
		t.Errorf("the records are at %s after the undo on a used-up context, want %s", after, before)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the tree after the undo on a used-up context:\n%s", status)
	}
	own.claimPush = nil

	// A plain run's claim is as before: a push that fails is a warning
	// and the commit is kept.
	plain := here.As(config.ActorSaasy, otherRun)
	refresh(t, mayor)
	tk3 := mustCreate(t, mayor, Ticket{Title: "three"})
	refresh(t, here)
	if err := os.Rename(remote, remote+".away"); err != nil {
		t.Fatal(err)
	}
	warnHere = nil
	if _, err := plain.Transition(ctx, tk3.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(here, otherRun, tk3)); err != nil {
		t.Errorf("a plain claim with the remote away: %v", err)
	}
	if !strings.Contains(strings.Join(warnHere, "\n"), "push failed, commit kept") {
		t.Errorf("a plain claim's failed push is a warning: %v", warnHere)
	}
	if err := os.Rename(remote+".away", remote); err != nil {
		t.Fatal(err)
	}
}

// A round's writes, pushed as a claim and undone whole on a loss: a
// round's claim, the write in its place at a round that waits for the Chief's
// approval, and the write in a claim's place at the limit on the round's runs
// are each one commit of the ticket and the run's record, pushed as an
// unattended claim is, with the expectation of origin; one whose push does
// not land is undone whole: the records where they were, the ticket at its
// status with its rounds, its round's runs, and its comments as they were, no
// record of the run, a clean tree; and its loss is said as the move it was.
func TestARoundsClaimAndTheHoldsWriteArePushedAndUndoneOnALoss(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnHere, warnOther []string
	mayor := heldService(t, remote, "host-b", &warnOther)
	refresh(t, mayor)
	here := heldService(t, remote, "host-a", &warnHere)
	ctx := context.Background()
	records := here.Store.Dir
	const runs = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e2"
	const held, limited = "to blocked waiting for the Chief's approval", "to blocked at the limit on its round's runs (runs_per_round)"
	for i, c := range []struct {
		name   string
		status string
		rounds int
		write  func(own *Service, id string, rec *RunRecord) (*Ticket, error)
		to     string
		want   int
		// runs are the round's runs the ticket holds, and said where the move
		// of a write in a claim's place is said to be when its push is lost.
		runs int
		said string
	}{
		{"a round's claim from changes_requested", StatusChangesRequested, 2, func(own *Service, id string, rec *RunRecord) (*Ticket, error) {
			return own.ClaimRound(ctx, id, []string{StatusChangesRequested}, config.DefaultLimits, 2, 2, "", "round "+RoundsPlace+" on review 101 by mayor", rec)
		}, StatusClaimed, 2, 0, ""},
		{"a round's claim from ready", StatusReady, 1, func(own *Service, id string, rec *RunRecord) (*Ticket, error) {
			return own.ClaimRound(ctx, id, []string{StatusReady}, config.DefaultLimits, 2, 1, "", "round "+RoundsPlace+" on the gate's report", rec)
		}, StatusClaimed, 1, 0, ""},
		{"the hold's write", StatusChangesRequested, 4, func(own *Service, id string, rec *RunRecord) (*Ticket, error) {
			return own.HoldForApproval(ctx, id, []string{StatusChangesRequested}, 2, "round 4 waits for the Chief's approval", rec)
		}, StatusBlocked, 4, 0, held},
		{"the limit's write from changes_requested", StatusChangesRequested, 1, func(own *Service, id string, rec *RunRecord) (*Ticket, error) {
			return own.BlockAtLimit(ctx, id, []string{StatusChangesRequested}, 3, "runs of the round exhausted ("+RunsPlace+" of 3)", rec)
		}, StatusBlocked, 1, 3, limited},
		{"the limit's write from ready", StatusReady, 0, func(own *Service, id string, rec *RunRecord) (*Ticket, error) {
			return own.BlockAtLimit(ctx, id, []string{StatusReady}, 3, "runs of the round exhausted ("+RunsPlace+" of 3)", rec)
		}, StatusBlocked, 0, 3, limited},
	} {
		t.Run(c.name, func(t *testing.T) {
			refresh(t, mayor)
			tk := mustCreate(t, mayor, Ticket{Title: c.name, Status: c.status, Rounds: c.rounds, RoundRuns: c.runs})
			refresh(t, here)
			run := fmt.Sprintf("%s%x", runs, 2*i)
			own := here.As(config.ActorSaasy, run)
			own.Unattended = true
			before := testutil.GitOut(t, records, "rev-parse", "HEAD")
			got, err := c.write(own, tk.ID, claimRecord(here, run, tk))
			if err != nil || got.Status != c.to || got.Rounds != c.want || len(got.Comments) != 1 {
				t.Fatalf("the write: %+v, %v", got, err)
			}
			if c.runs > 0 && (got.RoundRuns != c.runs || got.Comments[0].Text != "runs of the round exhausted (3 of 3)") {
				t.Errorf("the limit's write: %+v", got)
			}
			if n := testutil.GitOut(t, records, "rev-list", "--count", before+"..HEAD"); n != "1" {
				t.Errorf("%s commits, want one", n)
			}
			if files := testutil.GitOut(t, records, "show", "--name-only", "--format=", "HEAD"); files != "runs/"+run+".json\ntickets/"+tk.ID+".json" {
				t.Errorf("the commit holds %q", files)
			}
			if at := testutil.GitOut(t, records, "ls-remote", "--heads", remote); !strings.HasPrefix(at, testutil.GitOut(t, records, "rev-parse", "HEAD")) {
				t.Errorf("the write is not at origin: %q", at)
			}

			// The same write, its push lost: undone whole.
			refresh(t, mayor)
			lost := mustCreate(t, mayor, Ticket{Title: c.name + ", lost", Status: c.status, Rounds: c.rounds, RoundRuns: c.runs})
			refresh(t, here)
			run = fmt.Sprintf("%s%x", runs, 2*i+1)
			own = here.As(config.ActorSaasy, run)
			own.Unattended = true
			own.claimPush = func(context.Context, string, string) error { return errors.New("no answer") }
			before = testutil.GitOut(t, records, "rev-parse", "HEAD")
			var claimLost *ClaimLostError
			_, err = c.write(own, lost.ID, claimRecord(here, run, lost))
			if !errors.As(err, &claimLost) || !strings.Contains(claimLost.Why, "did not land") {
				t.Fatalf("a write whose push did not land: %v", err)
			}
			// The loss says the move it lost: the hold's write and the limit's
			// are no claim, and each says its own place.
			if said := "the claim of ticket " + lost.ID + " was not pushed"; (c.to == StatusBlocked) == strings.Contains(err.Error(), said) ||
				(c.to == StatusBlocked && !strings.Contains(err.Error(), "the move of ticket "+lost.ID+" "+c.said+" was not pushed")) {
				t.Errorf("the loss is said as: %v", err)
			}
			if after := testutil.GitOut(t, records, "rev-parse", "HEAD"); after != before {
				t.Errorf("the records are at %s after the undo, want %s", after, before)
			}
			if got, err := here.Store.ReadTicket(lost.ID); err != nil || got.Status != c.status || got.Rounds != c.rounds || got.RoundRuns != c.runs || len(got.Comments) != 0 || got.Version != lost.Version {
				t.Errorf("the ticket after the undo: %+v, %v", got, err)
			}
			if _, err := os.Lstat(here.Store.RunPath(run)); !os.IsNotExist(err) {
				t.Errorf("the run's record is still there: %v", err)
			}
			if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
				t.Errorf("the tree after the undo:\n%s", status)
			}
		})
	}
}

// The write in place of a round's claim on a settled pull request, unattended,
// is one commit of the ticket and the run's record, pushed expecting origin as
// a claim is. Where another machine's commit lands first, a person's ready on
// the other machine, the write is undone and read again on the winner's
// ticket, which refuses it: the records are the other machine's, no record of
// the run, a clean tree.
func TestTheSettlesWriteIsPushedAsAClaimAndUndoneOnALostRace(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnHere, warnOther []string
	mayor := heldService(t, remote, "host-b", &warnOther)
	refresh(t, mayor)
	here := heldService(t, remote, "host-a", &warnHere)
	ctx := context.Background()
	records := here.Store.Dir
	settle := func(own *Service, tk *Ticket, run string) (*Ticket, error) {
		rec := claimRecord(here, run, tk)
		rec.Continues, rec.PRURL = tk.LatestRun(), "https://github.com/org/api/pull/7"
		return own.SettleAtClaim(ctx, tk.ID, "found the pull request merged before its claim", rec)
	}
	// The machine's return to ready, its rounds left raised, naming the run
	// that sent it back.
	const back = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e3f"
	tk := mustCreate(t, mayor, Ticket{Title: "settled", Rounds: 1, ReturnedBy: back})
	refresh(t, here)
	const run = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e40"
	own := here.As(config.ActorSaasy, run)
	own.Unattended = true
	before := testutil.GitOut(t, records, "rev-parse", "HEAD")
	got, err := settle(own, tk, run)
	if err != nil || got.Status != StatusInReview || got.Rounds != 1 {
		t.Fatalf("the settle: %+v, %v", got, err)
	}
	if n := testutil.GitOut(t, records, "rev-list", "--count", before+"..HEAD"); n != "1" {
		t.Errorf("%s commits, want one", n)
	}
	if at := testutil.GitOut(t, records, "ls-remote", "--heads", remote); !strings.HasPrefix(at, testutil.GitOut(t, records, "rev-parse", "HEAD")) {
		t.Errorf("the settle is not at origin: %q", at)
	}

	// The race: a person's ready lands from the other machine between this
	// machine's pull and its push, the run that sent the ticket back cleared
	// as a person's ready clears it, its round kept.
	refresh(t, mayor)
	lost := mustCreate(t, mayor, Ticket{Title: "settled, lost", Rounds: 1, ReturnedBy: back})
	refresh(t, here)
	other := heldService(t, remote, "host-b", &warnOther)
	refresh(t, other)
	const lostRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e41"
	own = here.As(config.ActorSaasy, lostRun)
	own.Unattended = true
	own.claimPush = func(ctx context.Context, commit, expect string) error {
		own.claimPush = nil
		if _, err := other.Update(ctx, lost.ID, "a person's ready", func(x *Ticket) error { x.ReturnedBy = ""; return nil }); err != nil {
			t.Errorf("the other machine's ready: %v", err)
		}
		return here.Repo.PushCommitExpecting(ctx, commit, expect)
	}
	if _, err := settle(own, lost, lostRun); err == nil || !strings.Contains(err.Error(), "a person set it ready since the round read it") {
		t.Fatalf("the settle that lost its race: %v", err)
	}
	if head := testutil.GitOut(t, records, "rev-parse", "HEAD"); head != testutil.GitOut(t, other.Store.Dir, "rev-parse", "HEAD") {
		t.Errorf("this machine's records are at %s, not at the other machine's ready", head)
	}
	if got, err := here.Store.ReadTicket(lost.ID); err != nil || got.Status != StatusReady || got.Rounds != 1 || got.ReturnedBy != "" {
		t.Errorf("the ticket after the undo: %+v, %v", got, err)
	}
	if _, err := os.Lstat(here.Store.RunPath(lostRun)); !os.IsNotExist(err) {
		t.Errorf("the run's record is still there: %v", err)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the tree after the undo:\n%s", status)
	}
}

// A lost move whose push did not report and whose origin could not be
// asked, the context used up, says its own way on: a claim's names
// `--status ready`, which returns the ticket; the hold's write names none, a
// ready going on past no wait, and says the next pull may show the ticket
// blocked waiting for the Chief's approval, which is what the write meant.
// Each says once that the move was undone, and is.
func TestALostMoveOriginCouldNotBeAskedOfSaysItsOwnWayOn(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnHere, warnOther []string
	mayor := heldService(t, remote, "host-b", &warnOther)
	refresh(t, mayor)
	here := heldService(t, remote, "host-a", &warnHere)
	const runs = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e3"
	for i, c := range []struct {
		name  string
		write func(ctx context.Context, own *Service, id string, rec *RunRecord) (*Ticket, error)
		ready bool
		from  string
	}{
		{"a claim", func(ctx context.Context, own *Service, id string, rec *RunRecord) (*Ticket, error) {
			return own.Transition(ctx, id, []string{StatusReady}, StatusClaimed, "", rec)
		}, true, StatusReady},
		{"the hold's write", func(ctx context.Context, own *Service, id string, rec *RunRecord) (*Ticket, error) {
			return own.HoldForApproval(ctx, id, []string{StatusChangesRequested}, 2, "round 4 waits for the Chief's approval", rec)
		}, false, StatusChangesRequested},
	} {
		t.Run(c.name, func(t *testing.T) {
			refresh(t, mayor)
			tk := mustCreate(t, mayor, Ticket{Title: c.name, Status: c.from, Rounds: 4})
			refresh(t, here)
			run := fmt.Sprintf("%s%d", runs, i)
			own := here.As(config.ActorSaasy, run)
			own.Unattended = true
			before := testutil.GitOut(t, here.Store.Dir, "rev-parse", "HEAD")
			gone, cancel := context.WithCancel(context.Background())
			defer cancel()
			own.claimPush = func(context.Context, string, string) error {
				cancel()
				return errors.New("the connection hung until the budget was spent")
			}
			_, err := c.write(gone, own, tk.ID, claimRecord(here, run, tk))
			var lost *ClaimLostError
			if !errors.As(err, &lost) || lost.Rejected || !strings.Contains(lost.Why, "origin could not be asked") {
				t.Fatalf("a move whose push failed with the context used up: %v", err)
			}
			if ready := strings.Contains(err.Error(), "--status ready"); ready != c.ready || strings.Count(err.Error(), "undone") != 1 {
				t.Errorf("the reason names --status ready %v, want %v, or says undone more than once: %v", ready, c.ready, err)
			}
			if !c.ready && !strings.Contains(err.Error(), "; if it landed at origin all the same, the next pull may show the ticket blocked waiting for the Chief's approval, which is what the write meant") {
				t.Errorf("the hold's reason: %v", err)
			}
			if after := testutil.GitOut(t, here.Store.Dir, "rev-parse", "HEAD"); after != before {
				t.Errorf("the records are at %s after the undo, want %s", after, before)
			}
			if got, err := here.Store.ReadTicket(tk.ID); err != nil || got.Status != c.from || got.Rounds != 4 {
				t.Errorf("the ticket after the undo: %+v, %v", got, err)
			}
		})
	}
}

// The hold is judged again on every attempt, on the ticket the winner of a
// lost push left. A person's return to ready lands between the hold's write's
// pull and its push: the write's next attempt reads it and is refused, the
// ticket no longer at the status the run read, nothing of it written and the
// person's ready kept, its round with it.
func TestAPersonsReadyBeforeTheHoldsWriteRefusesIt(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnHere, warnOther []string
	mayor := heldService(t, remote, "host-b", &warnOther)
	refresh(t, mayor)
	tk := mustCreate(t, mayor, Ticket{Title: "waits", Status: StatusChangesRequested, Rounds: 4})
	here := heldService(t, remote, "host-a", &warnHere)
	refresh(t, here)
	own := here.As(config.ActorSaasy, thisRun)
	own.Unattended = true
	ctx := context.Background()
	records := here.Store.Dir
	pushes := 0
	own.claimPush = func(ctx context.Context, commit, expect string) error {
		pushes++
		if pushes == 1 {
			refresh(t, mayor)
			if _, err := mayor.SetStatus(ctx, tk.ID, StatusReady); err != nil {
				t.Errorf("the person's reset: %v", err)
			}
		}
		return here.Repo.PushCommitExpecting(ctx, commit, expect)
	}
	_, err := own.HoldForApproval(ctx, tk.ID, []string{StatusChangesRequested}, 2, WaitComment(tk.ID, ""), claimRecord(here, thisRun, tk))
	if err == nil || !strings.Contains(err.Error(), "is ready, and the run expected it at changes_requested") || pushes != 1 {
		t.Fatalf("the hold's write after the person's ready: %v, %d pushes", err, pushes)
	}
	if !strings.Contains(strings.Join(warnHere, "\n"), "reading ticket "+tk.ID+" again (attempt 1)") {
		t.Errorf("the second read is said: %v", warnHere)
	}
	reset := testutil.GitOut(t, mayor.Store.Dir, "rev-parse", "HEAD")
	if head := testutil.GitOut(t, records, "rev-parse", "HEAD"); head != reset {
		t.Errorf("this machine's records are at %s; want the reset %s", head, reset)
	}
	if got, err := here.Store.ReadTicket(tk.ID); err != nil || got.Status != StatusReady || got.Rounds != 4 || len(got.Comments) != 0 || got.Version != tk.Version+1 {
		t.Errorf("the ticket after the refused write: %+v, %v", got, err)
	}
	if _, err := os.Lstat(here.Store.RunPath(thisRun)); !os.IsNotExist(err) {
		t.Errorf("the run's record is there: %v", err)
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the tree after the refused write:\n%s", status)
	}
	if log := testutil.GitOut(t, records, "log", "--format=%B", "origin/main"); strings.Contains(log, thisRun) {
		t.Errorf("the hold's write reached origin:\n%s", log)
	}
}

// A round's claim whose push loses to another commit is read again and tried
// again on the ticket the winner left: after a person's comment, its round
// said as the winner's; after a person's return to ready of the machine's
// return, which clears the run that sent it back the round's input was read
// on, refused as moved with nothing of the run's at origin. Either way the
// records checkout ends at origin's head: the claim's commit, or the winner's.
func TestARoundsClaimLostToAnotherCommitIsTriedOnTheWinnersRounds(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	const back = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e3f"
	for i, reset := range []bool{false, true} {
		remote := testutil.BareRemote(t)
		var warnHere, warnOther []string
		mayor := heldService(t, remote, "host-b", &warnOther)
		refresh(t, mayor)
		tk := mustCreate(t, mayor, Ticket{Title: "returned to ready", Rounds: 1, ReturnedBy: back})
		here := heldService(t, remote, "host-a", &warnHere)
		refresh(t, here)
		run := fmt.Sprintf("%s%d", thisRun[:len(thisRun)-1], i)
		own := here.As(config.ActorSaasy, run)
		own.Unattended = true
		ctx := context.Background()
		records := here.Store.Dir
		pushes := 0
		own.claimPush = func(ctx context.Context, commit, expect string) error {
			pushes++
			if pushes == 1 {
				refresh(t, mayor)
				var err error
				if reset {
					_, err = mayor.SetStatus(ctx, tk.ID, StatusReady)
				} else {
					_, err = mayor.Comment(ctx, tk.ID, "Mind the flag.")
				}
				if err != nil {
					t.Errorf("the person's write: %v", err)
				}
			}
			return here.Repo.PushCommitExpecting(ctx, commit, expect)
		}
		got, err := own.ClaimRound(ctx, tk.ID, []string{StatusChangesRequested, StatusReady}, config.DefaultLimits, 2, 1, back, "round "+RoundsPlace+" on the gate's report", claimRecord(here, run, tk))
		var moved *RoundMovedError
		switch {
		case reset && (!errors.As(err, &moved) || *moved != (RoundMovedError{ID: tk.ID, Rounds: 1, Read: 1, ReadReturned: back}) || pushes != 1):
			t.Fatalf("the claim after a person's ready: %+v, %v, %d pushes", got, err, pushes)
		case !reset && (err != nil || pushes != 2 || got.Status != StatusClaimed || got.Rounds != 1 || len(got.Comments) != 2 || got.Comments[1].Text != "round 1 on the gate's report"):
			t.Fatalf("the claim tried again: %+v, %v, %d pushes", got, err, pushes)
		}
		if !strings.Contains(strings.Join(warnHere, "\n"), "reading ticket "+tk.ID+" again (attempt 1)") {
			t.Errorf("the second read is said: %v", warnHere)
		}
		head := testutil.GitOut(t, records, "rev-parse", "HEAD")
		if at := testutil.GitOut(t, records, "ls-remote", "--heads", remote); !strings.HasPrefix(at, head) {
			t.Errorf("the records are at %s, and origin's head is not: %q", head, at)
		}
		want := "1"
		if reset {
			want = "0"
		}
		if n := testutil.GitOut(t, records, "rev-list", "--count", "--grep="+run, "origin/main"); n != want {
			t.Errorf("%s of the run's commits are at origin, want %s", n, want)
		}
		onOrigin := testutil.GitOut(t, records, "show", "origin/main:tickets/"+tk.ID+".json")
		if reset && (strings.Contains(onOrigin, `"returned_by"`) || !strings.Contains(onOrigin, `"status": "ready"`) || !strings.Contains(onOrigin, `"rounds": 1`)) ||
			!reset && (!strings.Contains(onOrigin, `"rounds": 1`) || !strings.Contains(onOrigin, "round 1 on the gate's report")) {
			t.Errorf("the ticket at origin:\n%s", onOrigin)
		}
	}
}

// A records repo with no remote has one machine, and an unattended claim there
// is a commit.
func TestAnUnattendedClaimWithNoRemoteIsACommit(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	dir := testutil.GitRepoWithCommit(t)
	if err := os.MkdirAll(filepath.Join(dir, "tickets"), 0o755); err != nil {
		t.Fatal(err)
	}
	ix, err := OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	svc := &Service{
		Project: "p", Prefix: "sv", Store: Store{Dir: dir}, Index: ix,
		Repo:  &vcs.Repo{Dir: dir, Name: "tester", Email: "tester@host-a", Held: true},
		Actor: "tester", Machine: "host-a", Builders: []string{"b"},
		Now: func() time.Time { return time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC) },
	}
	if err := svc.Repo.Guard(t.Context()); err != nil {
		t.Fatal(err)
	}
	refresh(t, svc)
	tk := mustCreate(t, svc, Ticket{Title: "local"})
	own := svc.As(config.ActorSaasy, thisRun)
	own.Unattended = true
	if _, err := own.Transition(t.Context(), tk.ID, []string{StatusReady}, StatusClaimed, "", claimRecord(svc, thisRun, tk)); err != nil {
		t.Fatal(err)
	}
	if subject := testutil.GitOut(t, dir, "log", "-1", "--format=%s"); !strings.Contains(subject, "claimed") {
		t.Errorf("the claim's commit: %q", subject)
	}
}
