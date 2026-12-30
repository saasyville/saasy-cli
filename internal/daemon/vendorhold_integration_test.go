//go:build integration

package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// vendorRuns are the runs the stand-in says it is, in turn, in mode
// "script" (fakeProgram).
var vendorRuns = []string{
	"33333333-4444-4555-8666-777777777701",
	"33333333-4444-4555-8666-777777777702",
	"33333333-4444-4555-8666-777777777703",
	"33333333-4444-4555-8666-777777777704",
}

// script makes the stand-in's next run of the ticket the run runID, and
// forgets the start of the one before.
func (d *dispatcher) script(id, runID string) {
	d.t.Helper()
	d.mode(id, "script")
	d.writeWhole("run-"+id, runID)
	if err := os.Remove(filepath.Join(d.record, "args-"+id)); err != nil && !os.IsNotExist(err) {
		d.t.Fatal(err)
	}
}

// ends writes what the run runID of tk leaves in the records as it ends, as
// the run would have written it in this machine's records: its claim, its
// move to in_progress unless it failed at its launch, then its end with the
// vendor's fields change sets, failed at stage, or with stage "" in review;
// and this machine's copy of its record in its run directory. It then gives
// the stand-in its result and ends it.
func (d *dispatcher) ends(tk *ticket.Ticket, runID, stage string, change func(r *ticket.RunRecord)) {
	d.t.Helper()
	ctx := context.Background()
	own := d.server.svc.As(config.ActorSaasy, runID)
	rec := &ticket.RunRecord{RunID: runID, Ticket: tk.ID, BuilderPart: ticket.BuilderPart{Builder: tk.To, Gate: []ticket.GateResult{}}, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: d.clock.Now()}
	steps := []string{ticket.StatusReady, ticket.StatusClaimed}
	switch stage {
	case run.StageLaunch:
	case "":
		steps = append(steps, ticket.StatusInProgress, ticket.StatusVerifying)
	default:
		steps = append(steps, ticket.StatusInProgress)
	}
	for i := 1; i < len(steps); i++ {
		if _, err := own.Transition(ctx, tk.ID, []string{steps[i-1]}, steps[i], "", rec); err != nil {
			d.t.Fatal(err)
		}
	}
	if change != nil {
		change(rec)
	}
	end, comment := ticket.StatusInReview, ""
	if stage != "" {
		end, comment = ticket.StatusFailed, "Run "+runID+" failed at "+stage+"."
		rec.Failure = &ticket.RunFailure{Stage: stage, Reason: "it ended as the vendor left it"}
	} else {
		rec.PRURL = "https://example.invalid/pr/9"
	}
	if _, err := own.Transition(ctx, tk.ID, []string{steps[len(steps)-1]}, end, comment, rec); err != nil {
		d.t.Fatal(err)
	}
	keepRecord(d.t, d.p, rec)
	result := fmt.Sprintf("{\n  \"run_id\": %q,\n  \"ticket\": %q,\n  \"status\": %q\n}\n", runID, tk.ID, end)
	if err := os.WriteFile(filepath.Join(d.record, "result-"+tk.ID), []byte(result), 0o644); err != nil {
		d.t.Fatal(err)
	}
	d.end(tk.ID)
}

// The vendor hold, over a bare remote, with a stand-in whose end is
// scripted per run. A run fails at its session on a 429 with its usage
// window rejected for an hour: the hold starts, said once with its reason
// and its end, and the window said as nearly used up, while the run's end is
// recorded and judged, its ticket returned to ready. While held, nothing is
// picked, and the pull, the take from the Architect's clone, the lease's
// renewal, the project's pause and its lift, and the end of the run going
// when the hold started all go on. At the reset and a minute the hold runs
// out, said once, and that tick picks. Then a run refused its login holds
// its account for a refused account's first wait, said once with its kind
// and cause; the daemon started again picks at its first tick. The window
// and the refusal are the account's, a record naming none holding every
// account of its server; the hold per server and account's own rows are
// TestTheHoldIsPerServerAndAccount's.
func TestTheVendorHoldHoldsThePickAndNothingElse(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c"}, 2)
	ctx := context.Background()
	tb := d.file("b", "ends on a usage window the vendor rejected", false, ticket.PriorityNormal)
	tc := d.file("c", "going when the hold starts", false, ticket.PriorityNormal)
	d.script(tb.ID, vendorRuns[0])
	d.script(tc.ID, vendorRuns[1])
	d.start()
	saidIDs := func() bool {
		cs := d.server.children.all()
		return len(cs) == 2 && cs[0].RunID() != "" && cs[1].RunID() != ""
	}
	d.await("both runs to say their run ID", saidIDs)

	resets := d.clock.Now().Add(time.Hour)
	until := resets.Add(time.Minute)
	d.ends(tb, vendorRuns[0], run.StageSession, func(r *ticket.RunRecord) {
		r.Outcome, r.TerminalReason, r.APIErrorStatus, r.APIError = "success", "api_error", 429, "rate_limit"
		r.UsageAfter = usage("rejected", "five_hour", 1, resets)
	})
	d.await("b's end to be handled", func() bool { return d.server.children.Count() == 1 })
	log := d.logged.String()
	if n := strings.Count(log, "the hold on an account starts"); n != 1 || !strings.Contains(log, "until="+until.Format(time.RFC3339)) || !strings.Contains(log, "kind=usage_window") {
		t.Fatalf("the hold was said %d times, or not with its end %s:\n%s", n, until.Format(time.RFC3339), log)
	}
	if !strings.Contains(log, "a usage window of the account is 90% used or more") || !strings.Contains(log, "window=five_hour") {
		t.Errorf("the window was not said:\n%s", log)
	}
	if got, err := d.server.svc.Store.ReadTicket(tb.ID); err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Fatalf("b's ticket after its run's end: %+v, %v\n%s", got, err, log)
	}

	// Held: b's ticket, ready with b free, is not picked, nor a ticket the
	// Chief files, nor one the session files; and around the pick everything
	// goes on.
	d.script(tb.ID, vendorRuns[2])
	tb2 := d.file("b", "filed while held", false, ticket.PriorityNormal)
	d.mode(tb2.ID, "claim")
	session := d.architect()
	if err := session.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	mine, err := session.Create(ctx, ticket.Ticket{To: "b", Title: "from the session, while held"})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.Pause(ctx, "the vendor is rate-limiting"); err != nil {
		t.Fatal(err)
	}
	d.clock.Advance(RenewEvery)
	d.tick()
	if d.started(tb.ID) || d.started(tb2.ID) || d.started(mine.ID) {
		t.Fatalf("a ticket was started while held\n%s", d.logged.String())
	}
	if _, err := d.server.svc.Store.ReadTicket(tb2.ID); err != nil {
		t.Errorf("the Chief's ticket was not pulled while held: %v", err)
	}
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.Store.ReadTicket(mine.ID); err != nil {
		t.Errorf("the session's ticket was not taken while held: %v", err)
	}
	// A lane each, or the lane of b's first would keep them from starting, and
	// not the hold.
	holdsLane(t, d.mayor, tb2.ID)
	holdsLane(t, d.mayor, mine.ID)
	if st, err := ReadLeaseStatus(ctx, d.mayor.Repo, d.clock.Now()); err != nil || !st.Held || st.Holder.Machine != "host-a" || !st.Holder.ExpiresAt.Equal(d.clock.Now().Add(LeaseFor)) {
		t.Errorf("the lease while held: %+v, %v", st, err)
	}
	if !strings.Contains(d.logged.String(), "the project is paused") {
		t.Errorf("the pause was not looked at while held:\n%s", d.logged.String())
	}

	// The run going when the hold started ends, failed at its launch, which
	// says nothing of the vendor: recorded and judged while held, its ticket
	// is returned to ready, and not picked, nor once the pause is lifted.
	d.ends(tc, vendorRuns[1], run.StageLaunch, nil)
	d.await("c's end to be handled", func() bool { return d.server.children.Count() == 0 })
	if got, err := d.server.svc.Store.ReadTicket(tc.ID); err != nil || got.Status != ticket.StatusReady || got.Retries != 1 {
		t.Fatalf("c's ticket after its run's end: %+v, %v\n%s", got, err, d.logged.String())
	}
	d.script(tc.ID, vendorRuns[3])
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.Unpause(ctx); err != nil {
		t.Fatal(err)
	}
	d.tick()
	if d.started(tb.ID) || d.started(tc.ID) || d.started(tb2.ID) {
		t.Fatalf("a ticket was started while held, the pause lifted\n%s", d.logged.String())
	}
	if !strings.Contains(d.logged.String(), "the project's pause is lifted") || strings.Count(d.logged.String(), "the hold on an account starts") != 1 {
		t.Errorf("the pause's lift, or a second hold:\n%s", d.logged.String())
	}

	// The hold runs out at the reset and a minute, and not a second before;
	// said once, and that tick picks b's first ticket and c's.
	for d.clock.Now().Add(RenewEvery).Before(until) {
		d.clock.Advance(RenewEvery)
		d.tick()
	}
	d.clock.Advance(until.Sub(d.clock.Now()) - time.Second)
	d.tick()
	if d.started(tb.ID) || d.started(tc.ID) {
		t.Fatalf("a ticket was started a second before the hold's end\n%s", d.logged.String())
	}
	d.clock.Advance(time.Second)
	d.tick()
	d.await("b's and c's tickets to start once the hold ran out", func() bool { return d.started(tb.ID) && d.started(tc.ID) })
	if n := strings.Count(d.logged.String(), "the hold on an account has run out"); n != 1 {
		t.Errorf("the hold's end was said %d times:\n%s", n, d.logged.String())
	}
	d.await("both runs to say their run ID", saidIDs)

	// b's run is refused its login: its Claude account held until the
	// restart, said once as an error with its kind and cause, and its ticket
	// waits. c's run ends at its launch meanwhile, which says nothing of the
	// server, and nothing of the account is picked.
	d.ends(tb, vendorRuns[2], run.StageSession, func(r *ticket.RunRecord) {
		r.Outcome, r.TerminalReason, r.APIError = "success", "api_error", "authentication_failed"
	})
	d.await("b's second end to be handled", func() bool { return d.server.children.Count() == 1 })
	d.ends(tc, vendorRuns[3], run.StageLaunch, nil)
	d.await("c's second end to be handled", func() bool { return d.server.children.Count() == 0 })
	for i := 0; i < 4; i++ {
		d.clock.Advance(time.Minute)
		d.tick()
	}
	if d.started(tb2.ID) || d.started(mine.ID) {
		t.Fatalf("a ticket was started under the refused account's hold\n%s", d.logged.String())
	}
	log = d.logged.String()
	if n := strings.Count(log, "the hold on an account starts"); n != 2 || !strings.Contains(log, "kind=refused") || !strings.Contains(log, "(authentication_failed)") || !strings.Contains(log, "until saasy serve is started again") {
		t.Errorf("the refused account's hold was not said once with its kind and cause:\n%s", log)
	}
	if got, err := d.server.svc.Store.ReadTicket(tb.ID); err != nil || got.Status != ticket.StatusFailed || got.Retries != 1 {
		t.Errorf("b's ticket after a refused login: %+v, %v", got, err)
	}

	// The hold was the daemon's memory only: its file written empty at the
	// clean stop, and started again, it picks at once.
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
	if written, err := ReadHolds(d.server.o.Paths, d.server.o.Project); err != nil || len(written.Holds) != 0 || written.At.IsZero() {
		t.Errorf("the holds' file after a clean stop: %+v, %v", written, err)
	}
	d.start()
	d.await("b's next ticket to start after the restart", func() bool { return d.started(tb2.ID) })
	d.finish(tb2.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}
