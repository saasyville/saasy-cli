//go:build integration

package daemon

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// sharing are three Builders' remotes: b and c on one repository, spelled two
// ways, and e on another.
var sharing = map[string]string{"b": "git@example.invalid:o/api.git", "c": "https://example.invalid/O/api", "e": "git@example.invalid:o/e.git"}

// The pick starts one real run per repository at a time, another repository's
// ticket taking the turn. With a child of b's going, c's ticket, on b's
// repository, is skipped and e's started; with a ticket of b's claimed on
// another machine by the records, c's waits, and starts once that one has
// moved on; and with b's run lock held by a run the daemon has not adopted,
// c's is skipped and e's started. The run's own refusal is run's test of this
// name.
func TestOneRealRunPerRepository(t *testing.T) {
	d := newDispatcherOn(t, []string{"b", "c", "e"}, sharing, 3)
	ctx := context.Background()
	tb := d.file("b", "b's", false, ticket.PriorityHigh)
	tc := d.file("c", "c's", false, ticket.PriorityNormal)
	te := d.file("e", "e's", false, ticket.PriorityLow)
	for _, tk := range []*ticket.Ticket{tb, tc, te} {
		d.mode(tk.ID, "claim")
	}
	d.start()
	d.await("b's and e's starts", func() bool { return d.started(tb.ID) && d.started(te.ID) })
	if d.started(tc.ID) {
		t.Fatal("c's ticket was started beside a child of b's on their repository")
	}
	d.finish(tb.ID)
	d.finish(te.ID)

	// By the records: a ticket of b's claimed on the other machine.
	tb2 := d.file("b", "b's on the other machine", false, ticket.PriorityNormal)
	const otherRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e61"
	otherOwn := d.mayor.As(config.ActorSaasy, otherRun)
	rec := &ticket.RunRecord{RunID: otherRun, Ticket: tb2.ID, BuilderPart: ticket.BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: time.Now()}
	if _, err := otherOwn.Transition(ctx, tb2.ID, []string{ticket.StatusReady}, ticket.StatusClaimed, "", rec); err != nil {
		t.Fatal(err)
	}
	d.tick()
	if d.started(tc.ID) {
		t.Fatal("c's ticket was started while a ticket of b's on their repository is claimed on another machine")
	}
	rec.Status, rec.Failure = ticket.StatusClaimed, &ticket.RunFailure{Stage: "gate", Reason: "x"}
	if _, err := otherOwn.Transition(ctx, tb2.ID, []string{ticket.StatusClaimed}, ticket.StatusFailed, "x", rec); err != nil {
		t.Fatal(err)
	}
	d.tick()
	d.await("c's ticket once b's run on the other machine ended", func() bool { return d.started(tc.ID) })
	d.finish(tc.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}

	// By a lock: b's run lock held by a run this daemon did not start.
	d = newDispatcherOn(t, []string{"b", "c", "e"}, sharing, 3)
	const heldRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e62"
	writeLockLine(t, holdLock(t, d.p, "b", heldRun), run.LockLine(heldRun, os.Getpid(), time.Now()))
	tc = d.file("c", "c's", false, ticket.PriorityHigh)
	te = d.file("e", "e's", false, ticket.PriorityNormal)
	d.mode(tc.ID, "claim")
	d.mode(te.ID, "claim")
	d.start()
	d.await("e's start", func() bool { return d.started(te.ID) })
	d.tick()
	if d.started(tc.ID) {
		t.Fatal("c's ticket was started while b's run lock is held on their repository")
	}
	d.finish(te.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}
