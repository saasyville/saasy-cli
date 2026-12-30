//go:build integration

package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A run the daemon started takes up its ticket for the Builder it was picked
// for alone, through the daemon and the real run.Driver (asDriver): picked for
// b, and addressed to c before the run reads it, it is refused before its
// claim, with no session started and nothing written of it in the records or
// at origin; and since the address moved the ticket's version, the next pick
// takes it for c, whose run it then is to its end.
func TestATicketAddressedElsewhereAfterThePickRunsForItsNewBuilderAtTheNext(t *testing.T) {
	d, remote, base, _, tk := shadowProof(t, true)
	ctx := context.Background()
	if _, err := d.mayor.Update(ctx, tk.ID, "no shadow", func(x *ticket.Ticket) error { x.Shadow = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	hold := filepath.Join(d.record, "hold")
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	d.start()
	d.await("the run picked for b", func() bool { return d.server.children.Running(tk.ID) })
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	moved, err := d.mayor.Update(ctx, tk.ID, "to c", func(x *ticket.Ticket) error { x.To = "c"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	d.tick() // the address, pulled before the run reads the ticket
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	d.await("the refusal", func() bool { return d.server.children.Count() == 0 })
	log := d.logged.String()
	if said(log, "run started", "builder=b") != 1 || said(log, "run refused before it claimed", "builder=b") != 1 || said(log, "run started", "builder=c") != 0 {
		t.Errorf("the run picked for b is not refused:\n%s", log)
	}
	got, err := d.server.svc.Store.ReadTicket(tk.ID)
	if err != nil || got.Version != moved.Version || got.Status != ticket.StatusReady || got.To != "c" || len(d.server.svc.Store.RunsOf(tk.ID)) != 0 {
		t.Errorf("the refused run left the ticket %+v (%v)", got, err)
	}
	if sessions, _ := filepath.Glob(filepath.Join(d.record, "session-*")); len(sessions) != 0 {
		t.Errorf("the refused run started %q", sessions)
	}

	d.tick()
	d.await("the run picked for c", func() bool { return said(d.logged.String(), "run ended", "builder=c") == 1 })
	got, err = d.server.svc.Store.ReadTicket(tk.ID)
	runs := d.server.svc.Store.RunsOf(tk.ID)
	if err != nil || got.Status != ticket.StatusInReview || len(runs) != 1 || runs[0].Builder != "c" || !strings.HasPrefix(runs[0].Branch, "agent/c/"+tk.ID) || runs[0].BaseCommit != base {
		t.Errorf("the next pick's run left the ticket %+v (%v), its runs %+v", got, err, runs)
	}
	if _, opened := hostCalls(d.record); len(opened) != 1 || opened[0] != runs[0].Branch {
		t.Errorf("the pull requests opened on %s: %q", remote, opened)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}

// The daemon picks no run it knows to be refused, so c's run claims its
// ticket on their one repository only after the pick, and the real run.Driver
// (asDriver) refuses b's.
func TestTheCodeOfARefusedRunReachesTheDaemon(t *testing.T) {
	d, _, _, _, tk := shadowProof(t, true)
	ctx := context.Background()
	if _, err := d.mayor.Update(ctx, tk.ID, "no shadow", func(x *ticket.Ticket) error { x.Shadow = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	hold := filepath.Join(d.record, "hold")
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	d.start()
	d.await("the run picked for b", func() bool { return d.server.children.Running(tk.ID) })
	c := d.server.children.all()[0]
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	other, err := d.mayor.Create(ctx, ticket.Ticket{To: "c", Title: "c's own", Level: 2, Body: inputs})
	if err != nil {
		t.Fatal(err)
	}
	const elsewhere = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e51"
	rec := &ticket.RunRecord{RunID: elsewhere, Ticket: other.ID, RunEntry: ticket.BuilderEntry("", config.VendorClaudeCode, "claude-fable-5-1", "high"), Attempt: ticket.AttemptFirst, StartedAt: time.Now(), BuilderPart: ticket.BuilderPart{Builder: "c"}}
	if _, err := d.mayor.As(config.ActorSaasy, elsewhere).Transition(ctx, other.ID, []string{ticket.StatusReady}, ticket.StatusClaimed, "", rec); err != nil {
		t.Fatal(err)
	}
	d.tick() // the claim, pulled before the run reads the records
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	d.await("the refusal", func() bool { return d.server.children.Count() == 0 })
	log := d.logged.String()
	if c.errCode != "repo-builder-lanes-full" || !strings.HasSuffix(c.lastErr, "Nothing was claimed") {
		t.Errorf("the refusal reached the daemon as %q, %q\n%s", c.errCode, c.lastErr, log)
	}
	if said(log, "run says", "start ticket "+tk.ID+" again") != 1 || said(log, "run refused before it claimed", `Nothing was claimed"`) != 1 {
		t.Errorf("the log does not give the hint and the reason:\n%s", log)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}
