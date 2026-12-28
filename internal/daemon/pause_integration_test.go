//go:build integration

package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The Chief pauses the project from the other machine, over a bare records
// remote; after its next pull this machine's daemon starts nothing, while the
// run it had going finishes, its lease is renewed, and the take from the
// Architect's clone goes on; the pause is said once with who, where, when, and why. The
// Chief's unpause is said once when the daemon sees it, and that tick
// dispatches. A pause.json that cannot be read holds the daemon as well, and
// is lifted the same way.
func TestTheDaemonHoldsWhileTheProjectIsPausedAndGoesOnOnceLifted(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c"}, 2)
	ctx := context.Background()
	tb := d.file("b", "going before the pause", false, ticket.PriorityNormal)
	d.mode(tb.ID, "claim")
	d.start()
	d.await("b's run to start", func() bool { return d.started(tb.ID) })

	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.Pause(ctx, "the vendor is down"); err != nil {
		t.Fatal(err)
	}
	tc := d.file("c", "filed while paused", false, ticket.PriorityNormal)
	d.mode(tc.ID, "claim")
	for i := 0; i < 3; i++ {
		d.tick()
	}
	if d.started(tc.ID) {
		t.Fatal("a ticket was started while the project was paused")
	}
	log := d.logged.String()
	if n := strings.Count(log, "the project is paused"); n != 1 {
		t.Errorf("the pause was said %d times:\n%s", n, log)
	}
	for _, want := range []string{"by=mayor", "machine=host-b", `reason="the vendor is down"`, "`saasy unpause --project p`"} {
		if !strings.Contains(log, want) {
			t.Errorf("want %q in the log:\n%s", want, log)
		}
	}

	// The run going finishes, untold; with room and b free, still nothing
	// is picked.
	d.finish(tb.ID)
	if _, err := os.Lstat(filepath.Join(d.record, "term-"+tb.ID)); err == nil {
		t.Error("the pause told the run going to stop")
	}
	d.tick()
	if d.started(tc.ID) {
		t.Fatal("a ticket was started while the project was paused, with room and its builder free")
	}

	// The lease is renewed, and the Architect's clone taken, while paused.
	d.clock.Advance(RenewEvery)
	session := d.architect()
	if err := session.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	mine, err := session.Create(ctx, ticket.Ticket{To: "b", Title: "from the session, while paused"})
	if err != nil {
		t.Fatal(err)
	}
	d.mode(mine.ID, "claim")
	d.tick()
	if st, err := ReadLeaseStatus(ctx, d.mayor.Repo, d.clock.Now()); err != nil || !st.Held || st.Holder.Machine != "host-a" || !st.Holder.ExpiresAt.Equal(d.clock.Now().Add(LeaseFor)) {
		t.Errorf("the lease while paused: %+v, %v", st, err)
	}
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.Store.ReadTicket(mine.ID); err != nil {
		t.Errorf("the session's ticket was not taken while paused: %v", err)
	}
	if d.started(mine.ID) || d.started(tc.ID) {
		t.Fatal("a ticket was started while the project was paused")
	}

	// The lift, from the other machine: said once, and the tick that sees it
	// dispatches.
	if _, err := d.mayor.Unpause(ctx); err != nil {
		t.Fatal(err)
	}
	d.tick()
	d.await("c's run to start once the pause was lifted", func() bool { return d.started(tc.ID) })
	d.await("the session's ticket to start once the pause was lifted", func() bool { return d.started(mine.ID) })
	d.tick()
	if n := strings.Count(d.logged.String(), "the project's pause is lifted; dispatching again"); n != 1 {
		t.Errorf("the lift was said %d times:\n%s", n, d.logged.String())
	}
	d.finish(tc.ID)
	d.finish(mine.ID)

	// A pause.json that is no JSON, pushed by hand: still a pause, said as
	// one that could not be read; the Chief's unpause lifts it.
	tb2 := d.file("b", "filed under an unreadable pause", false, ticket.PriorityNormal)
	d.mode(tb2.ID, "claim")
	if err := os.WriteFile(filepath.Join(d.mayor.Store.Dir, ticket.PauseFile), []byte("paused\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, d.mayor.Store.Dir, "add", ticket.PauseFile)
	testutil.Git(t, d.mayor.Store.Dir, "commit", "-q", "-m", "a pause that is no JSON")
	if err := d.mayor.Repo.Push(ctx); err != nil {
		t.Fatal(err)
	}
	d.tick()
	d.tick()
	if d.started(tb2.ID) {
		t.Fatal("a ticket was started under a pause that could not be read")
	}
	if !strings.Contains(d.logged.String(), "pause.json is there and could not be read") {
		t.Errorf("the unreadable pause was not said:\n%s", d.logged.String())
	}
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if was, err := d.mayor.Unpause(ctx); err != nil || was == nil || was.By != "unknown" {
		t.Fatalf("the unpause of an unreadable pause: %+v, %v", was, err)
	}
	d.tick()
	d.await("b's ticket to start once the unreadable pause was lifted", func() bool { return d.started(tb2.ID) })
	d.finish(tb2.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// While the project is paused, neither a gate-again owed nor a shadow owed is
// started, and the gate-again stays owed; once the pause is lifted, both are.
func TestThePauseHoldsAnOwedGateAgainAndAnOwedShadow(t *testing.T) {
	d := newDispatcherOn(t, []string{"b", "c", "e"}, map[string]string{"b": onApi["b"], "c": onApi["b"], "e": onApi["e"]}, 3)
	d.clock.Advance(inBatch.Add(time.Hour).Sub(d.clock.Now()))
	ctx := context.Background()
	marked := d.markedClaimed("b", "c", realRun, inBatch)
	shadow := marked.ID + "-shadow"
	d.mode(shadow, "claim")
	owed := d.file("e", "owed a gate-again", false, ticket.PriorityNormal)
	d.failedRun(owed, "33333333-4444-4555-8666-000000000025", "Run failed at pull-request.")
	d.mode(owed.ID, "claim")
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.Pause(ctx, "the vendor is down"); err != nil {
		t.Fatal(err)
	}
	set := d.opts.serverSet
	d.opts.serverSet = func(s *server) { set(s); s.owe(owed.ID) }
	d.start()
	for range 2 {
		d.clock.Advance(RenewEvery)
		d.tick()
	}
	if d.started(shadow) || d.started(owed.ID) || d.server.children.Count() != 0 {
		t.Fatalf("under the pause: the shadow started %v, the gate-again %v\n%s", d.started(shadow), d.started(owed.ID), d.logged.String())
	}
	if got := d.server.owedTickets(); len(got) != 1 || got[0] != owed.ID {
		t.Errorf("owed under the pause: %v", got)
	}
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.Unpause(ctx); err != nil {
		t.Fatal(err)
	}
	d.tick()
	d.await("the gate-again and the shadow once the pause was lifted", func() bool { return d.started(owed.ID) && d.started(shadow) })
	if args, _ := os.ReadFile(filepath.Join(d.record, "args-"+owed.ID)); !strings.Contains(string(args), "--gate-again\n") {
		t.Errorf("the gate-again's arguments: %q", args)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// While the project is paused, a rule 2 still owed, the start's pull not
// having reached origin, runs at the first tick whose pull does: the dead run
// is failed and judged, and nothing is picked. This machine's copy holds the
// pause before the start, so every tick of the daemon's is paused. Rule 3 and
// the poll under the pause are TestRuleThreeAndThePollGoOnWhileTheProjectIsPaused.
func TestRuleTwoRunsWhileTheProjectIsPaused(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	ctx := context.Background()
	tb := d.file("b", "dead while origin was away", false, ticket.PriorityNormal)
	d.plantDead(tb, leftRun, "host-a", d.clock.Now(), nil)
	if _, err := d.mayor.Pause(ctx, "the vendor is down"); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, d.p.Records("p"), "pull", "-q", "--ff-only")
	var back func()
	d.opts.leaseSet = func(*Lease) { back = d.awayAndBack() }
	d.start()
	d.tick()
	if log := d.logged.String(); said(log, "the project is paused") != 1 || strings.Contains(log, "a dead run's ticket is failed") {
		t.Fatalf("with the records' remote away:\n%s", log)
	}
	back()
	d.tick()
	log := d.logged.String()
	if looked, failed := strings.Index(log, "the dead runs the start could not look at are looked at now"), strings.Index(log, "a dead run's ticket is failed"); looked < 0 || failed < looked {
		t.Errorf("rule 2 under the pause:\n%s", log)
	}
	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil || got.Retries != 1 || len(got.Comments) < 2 || got.Comments[len(got.Comments)-2].Text != "Run "+leftRun+" failed at run on host-a: "+reasonGone {
		t.Fatalf("the ticket: %+v, %v", got, err)
	}
	d.tick()
	if d.started(tb.ID) {
		t.Error("the ticket rule 2 returned was picked under the pause")
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}
