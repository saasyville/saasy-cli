//go:build integration

package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The daemon's backstop, over a bare remote: the daemon holds a child to the
// bound of its ticket's limits over its Builder's, read at the pick; a child
// that ignores the stop signal sent five minutes past it is killed with its
// session after the stop bound, and the daemon records the failure the child
// could not, as saasy, at stage run, the record whole, and pushed where the
// Chief's machine sees it.
func TestTheBackstopKillsARunPastItsBoundAndRecordsItsFailure(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	ctx := context.Background()
	tb := d.file("b", "past its bound", false, ticket.PriorityNormal)
	tb, err := d.mayor.Update(ctx, tb.ID, "limits", func(x *ticket.Ticket) error {
		x.Limits = &config.Limits{Timeout: config.Duration(time.Minute), CheckTimeout: config.Duration(time.Minute), RunTimeout: config.Duration(10 * time.Minute)}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	d.mode(tb.ID, "hang")
	sessionSeenGone := killSessionAtEnd(t, filepath.Join(d.record, "session-"+tb.ID))
	d.start()
	d.await("the run to start", func() bool { return d.server.children.Count() == 1 })
	c := d.server.children.all()[0]
	if c.Bound != 10*time.Minute {
		t.Errorf("the child is held to %s, want the ticket's run_timeout", c.Bound)
	}
	var session int
	d.await("its run ID and its session", func() bool {
		raw, err := os.ReadFile(filepath.Join(d.record, "session-"+tb.ID))
		session, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		return err == nil && session > 0 && c.RunID() == fakeRunID
	})

	// What the run wrote in this machine's records before it hung, as the
	// child would have: its claim, its move to in_progress, and its own copy
	// of its record in its run directory.
	limits := tb.LimitsOver(config.Limits{})
	rec := &ticket.RunRecord{
		RunID: fakeRunID, Ticket: tb.ID, RunEntry: ticket.BuilderEntry("", config.VendorClaudeCode, "claude-fable-5-1", "high"), Attempt: ticket.AttemptFirst,
		BuilderPart: ticket.BuilderPart{Builder: "b", Branch: "agent/b/" + tb.ID + "-past-its-bound", Gate: []ticket.GateResult{}}, StartedAt: d.clock.Now(), Limits: &limits,
	}
	own := d.server.svc.As(config.ActorSaasy, fakeRunID)
	for _, step := range [][2]string{{ticket.StatusReady, ticket.StatusClaimed}, {ticket.StatusClaimed, ticket.StatusInProgress}} {
		if _, err := own.Transition(ctx, tb.ID, []string{step[0]}, step[1], "", rec); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := ticket.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.p.Run(fakeRunID), "record.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	// Within its bound and the grace: left alone.
	d.clock.Advance(10*time.Minute + backstopGrace - time.Second)
	d.tick()
	if strings.Contains(d.logged.String(), "past its bound") {
		t.Fatalf("a run within its bound and the grace was stopped:\n%s", d.logged.String())
	}
	// Past them: the stop signal to its group, which it ignores.
	d.clock.Advance(time.Second)
	d.tick()
	if !strings.Contains(d.logged.String(), "run still going past its bound") || !d.server.children.Running(tb.ID) {
		t.Fatalf("the stop signal past the bound:\n%s", d.logged.String())
	}
	d.clock.Advance(childStopBound - time.Second)
	d.tick()
	if !d.server.children.Running(tb.ID) {
		t.Fatal("the run was killed before the stop bound")
	}
	// The stop bound: killed with its session, and its failure recorded. The
	// tick that kills it goes on to its pick, which may find the ticket the
	// kill's retry has returned to ready already and start it again in that
	// same tick, as it does under the race detector. The fake reads its mode at
	// each start, and a second run in mode hang would never end: it refuses
	// instead, before its claim, which writes nothing, so the set empties
	// whichever way the tick goes.
	d.mode(tb.ID, "refuse")
	d.clock.Advance(time.Second)
	d.tick()
	d.await("the run to end", func() bool { return d.server.children.Count() == 0 })
	d.await("the session to be gone", func() bool { return errors.Is(syscall.Kill(session, 0), syscall.ESRCH) })
	sessionSeenGone()
	d.await("the failure to be recorded", func() bool {
		return strings.Contains(d.logged.String(), "run killed past its bound; its ticket is failed")
	})
	// Failed, then judged: killed before a commit was verified, it is tried
	// again.
	d.await("the failure to be judged", func() bool { return strings.Contains(d.logged.String(), "returned to ready") })
	got, err := d.server.svc.Store.ReadTicket(tb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(got.Comments); n < 2 || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Fatalf("the ticket: %+v", got)
	}
	if cm := got.Comments[len(got.Comments)-2]; cm.Author != config.ActorSaasy || cm.Run != fakeRunID || !strings.HasPrefix(cm.Text, "Run "+fakeRunID+" failed at run on host-a: ") {
		t.Errorf("the comment: %+v", cm)
	}
	if cm := got.Comments[len(got.Comments)-1]; cm.Author != config.ActorSaasy || cm.Run != fakeRunID || !strings.HasPrefix(cm.Text, "retry 1 of 2 after run "+fakeRunID+" failed at run: ") {
		t.Errorf("the retry's comment: %+v", cm)
	}
	ran, err := d.server.svc.Store.ReadRun(fakeRunID)
	if err != nil || ran.Status != ticket.StatusFailed || ran.Failure == nil || ran.Failure.Stage != run.StageRun || ran.EndedAt == nil || !ran.EndedAt.Equal(d.clock.Now()) ||
		!strings.Contains(ran.Failure.Reason, "time limit of 10m0s") || !strings.Contains(ran.Failure.Reason, "killed") {
		t.Fatalf("the run's record: %+v, %v", ran, err)
	}
	if ran.Branch != rec.Branch || ran.Model != rec.Model || !ran.StartedAt.Equal(rec.StartedAt) || ran.Limits == nil || *ran.Limits != limits || ran.Machine != "host-a" {
		t.Errorf("the record is not whole: %+v", ran)
	}
	want := config.ActorSaasy + "|ticket " + tb.ID + ": retry after run " + fakeRunID + "\n" + config.ActorSaasy + "|run " + fakeRunID + ": ticket " + tb.ID + " failed"
	if last := testutil.GitOut(t, d.p.Records("p"), "log", "-2", "--format=%an|%s"); last != want {
		t.Errorf("the records' last commits: %q", last)
	}
	// Pushed: the Chief's machine sees it.
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if e, err := d.mayor.Get(tb.ID); err != nil || e.Ticket.Status != ticket.StatusReady || e.Ticket.Retries != 1 {
		t.Errorf("the other machine sees the ticket as %+v, %v", e, err)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}
