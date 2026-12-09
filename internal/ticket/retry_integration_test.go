//go:build integration

package ticket

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// `run --gate-again --unattended`: the gate-again's first move, a failed
// ticket to verifying with the new run's record, is pushed as an unattended
// claim is, expecting origin where the pull left it; its later moves are
// plain. A move whose push loses to a person's return of the ticket is undone,
// read again, and refused by what the ticket has become.
func TestAnUnattendedGateAgainsMoveIsPushedAsAClaimIs(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnHere, warnOther []string
	mayor := heldService(t, remote, "host-b", &warnOther)
	refresh(t, mayor)
	tk := mustCreate(t, mayor, Ticket{Title: "push me again"})
	here := heldService(t, remote, "host-a", &warnHere)
	refresh(t, here)
	failRun(t, here, tk.ID, thisRun, StatusReady, "push")
	ctx := context.Background()
	records := here.Store.Dir
	const againRun, lostRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e31", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e32"
	takeUp := func(runID string) *RunRecord {
		return &RunRecord{RunID: runID, Ticket: tk.ID, BuilderPart: BuilderPart{Builder: "b", Continues: thisRun}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: here.now()}
	}

	own := here.As(config.ActorSaasy, againRun)
	own.Unattended = true
	pushes := 0
	own.claimPush = func(ctx context.Context, commit, expect string) error {
		pushes++
		return here.Repo.PushCommitExpecting(ctx, commit, expect)
	}
	rec := takeUp(againRun)
	moved, err := own.Transition(ctx, tk.ID, []string{StatusFailed, StatusVerifying}, StatusVerifying, "taken up again", rec)
	if err != nil || moved.Status != StatusVerifying || pushes != 1 {
		t.Fatalf("the gate-again's move: %+v, %v, %d claim pushes", moved, err, pushes)
	}
	if got := testutil.GitOut(t, records, "ls-remote", "--heads", remote); !strings.HasPrefix(got, testutil.GitOut(t, records, "rev-parse", "HEAD")) {
		t.Errorf("the move is not at origin: %q", got)
	}
	rec.Failure = &RunFailure{Stage: "push", Reason: "origin did not answer"}
	if _, err := own.Transition(ctx, tk.ID, []string{StatusVerifying}, StatusFailed, "failed again", rec); err != nil || pushes != 1 {
		t.Fatalf("the gate-again's failure is a plain move: %v, %d claim pushes", err, pushes)
	}

	// The race: the Chief returns the ticket between this machine's pull and
	// its push. This machine's move loses, is undone, and is refused on the
	// read after it, which finds the ticket ready.
	lost := here.As(config.ActorSaasy, lostRun)
	lost.Unattended = true
	before := testutil.GitOut(t, records, "rev-parse", "HEAD")
	lost.claimPush = func(ctx context.Context, commit, expect string) error {
		lost.claimPush = nil
		refresh(t, mayor)
		if _, err := mayor.SetStatus(ctx, tk.ID, StatusReady); err != nil {
			t.Errorf("the Chief's return: %v", err)
		}
		return here.Repo.PushCommitExpecting(ctx, commit, expect)
	}
	_, err = lost.Transition(ctx, tk.ID, []string{StatusFailed, StatusVerifying}, StatusVerifying, "taken up again", takeUp(lostRun))
	if err == nil || !strings.Contains(err.Error(), "something else changed it") {
		t.Fatalf("a gate-again whose move lost to a person's return: %v", err)
	}
	if got, err := here.Store.ReadTicket(tk.ID); err != nil || got.Status != StatusReady {
		t.Errorf("the ticket on this machine: %+v, %v", got, err)
	}
	if _, err := os.Lstat(here.Store.RunPath(lostRun)); !os.IsNotExist(err) {
		t.Errorf("the lost run's record is still there: %v", err)
	}
	if head := testutil.GitOut(t, records, "rev-parse", "HEAD"); head == before {
		t.Error("the records were not brought up to the Chief's return")
	}
	if status := testutil.GitOut(t, records, "status", "--porcelain"); status != "" {
		t.Errorf("the tree after the lost move:\n%s", status)
	}
	if log := testutil.GitOut(t, records, "log", "--format=%s", "origin/main"); strings.Contains(log, lostRun) {
		t.Errorf("the lost move reached origin:\n%s", log)
	}
}

// An unattended move is a claim by the move itself, a ready ticket to
// claimed (or a failed one to verifying, above), and not by a record that
// has no status yet: a claim made with a record that already says one is
// pushed as a claim, and a later move made with a record that says none is a
// plain write.
func TestTheClaimIsKeyedOnTheMove(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnings []string
	svc := heldService(t, remote, "host-a", &warnings)
	refresh(t, svc)
	tk := mustCreate(t, svc, Ticket{Title: "claimed by its move"})
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e33"
	own := svc.As(config.ActorSaasy, runID)
	own.Unattended = true
	pushes := 0
	own.claimPush = func(ctx context.Context, commit, expect string) error {
		pushes++
		return svc.Repo.PushCommitExpecting(ctx, commit, expect)
	}
	ctx := context.Background()
	carried := claimRecord(svc, runID, tk)
	carried.Status = StatusInProgress
	if moved, err := own.Transition(ctx, tk.ID, []string{StatusReady}, StatusClaimed, "", carried); err != nil || moved.Status != StatusClaimed || pushes != 1 {
		t.Fatalf("a claim made with a record that says a status: %+v, %v, %d claim pushes", moved, err, pushes)
	}
	if moved, err := own.Transition(ctx, tk.ID, []string{StatusClaimed}, StatusInProgress, "", claimRecord(svc, runID, tk)); err != nil || moved.Status != StatusInProgress || pushes != 1 {
		t.Fatalf("a later move made with a record that says none: %+v, %v, %d claim pushes", moved, err, pushes)
	}
	if got := testutil.GitOut(t, svc.Store.Dir, "ls-remote", "--heads", remote); !strings.HasPrefix(got, testutil.GitOut(t, svc.Store.Dir, "rev-parse", "HEAD")) {
		t.Errorf("the plain move was not pushed: %q", got)
	}
}

// `saasy ticket update --status ready`, a person's return, sets the daemon's
// count of retries back to 0; another change leaves it.
func TestAPersonsReturnToReadyZeroesTheRetries(t *testing.T) {
	p := charterHome(t, strings.Replace(doctorCharter, "{check}", "", 1))
	update := func(args ...string) *Ticket {
		t.Helper()
		out, _, err := command(t, true, append([]string{"ticket", "update"}, args...)...)
		var e Entry
		if err != nil || json.Unmarshal([]byte(out), &e) != nil {
			t.Fatalf("update %v: %s, %v", args, out, err)
		}
		return e.Ticket
	}
	out, _, err := command(t, true, "ticket", "create", "--to", "api", "--title", "tried twice", "--level", "2")
	var created Entry
	if err != nil || json.Unmarshal([]byte(out), &created) != nil {
		t.Fatalf("create: %s, %v", out, err)
	}
	id := created.Ticket.ID
	// What the daemon's two retries left: the ticket failed at two.
	store := Store{Dir: p.Records("p")}
	tk, err := store.ReadTicket(id)
	if err != nil {
		t.Fatal(err)
	}
	tk.Status, tk.Retries = StatusFailed, MaxRetries
	if err := store.WriteTicket(tk); err != nil {
		t.Fatal(err)
	}
	if got := update(id, "--comment", "looking at it"); got.Retries != MaxRetries || got.Status != StatusFailed {
		t.Errorf("a comment changed the count: %+v", got)
	}
	if got := update(id, "--status", "ready"); got.Retries != 0 || got.Status != StatusReady {
		t.Errorf("a person's return: %+v", got)
	}
	if got, err := store.ReadTicket(id); err != nil || got.Retries != 0 {
		t.Errorf("the ticket on disk: %+v, %v", got, err)
	}
}
