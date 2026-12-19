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
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// shadowRecord writes a shadow record of tk by c from the Chief's clone, as a
// run on this daemon's machine (host-a) leaves it, its end as change makes
// it: by default failed at its session on the server's trouble.
func (d *dispatcher) shadowRecord(tk *ticket.Ticket, runID string, at time.Time, change func(r *ticket.RunRecord)) {
	d.t.Helper()
	rec := &ticket.RunRecord{RunID: runID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptShadow, Level: batchLevel, StartedAt: at, Machine: "host-a",
		SessionEnd: ticket.SessionServer, Outcome: "error_during_execution", Status: ticket.StatusFailed, Failure: &ticket.RunFailure{Stage: run.StageSession, Reason: "the vendor"},
		BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: realRun, Branch: "shadow/c/" + tk.ID, BaseCommit: strings.Repeat("a", 40), Gate: []ticket.GateResult{}}}
	if change != nil {
		change(rec)
	}
	if err := d.mayor.As(config.ActorSaasy, runID).WriteRun(context.Background(), rec); err != nil {
		d.t.Fatal(err)
	}
}

// A waiting shadow, judged not owed at a tick, starts once it is continued,
// through startShadows, as the run command's session form of the shadow; and
// a shadow whose retries are spent, its last run then blocked at its turns
// with its commit pushed, starts once continued as a gate-again, as the run
// command's gate-again of the shadow, its retries refusing it nothing. Neither
// continuation moves the ticket's version.
func TestAContinuedShadowStartsThroughStartShadows(t *testing.T) {
	ticket.SetShadowWaiting(run.ShadowWaiting)
	verified := strings.Repeat("b", 40)
	for _, row := range []struct {
		name  string
		as    ticket.ContinueAs
		ends  []func(r *ticket.RunRecord)
		flags []string
	}{
		{"a declaration with commits, continued as a ready", ticket.ContinueReady, []func(r *ticket.RunRecord){func(r *ticket.RunRecord) {
			r.SessionEnd, r.Outcome, r.Declared, r.Status, r.Failure = ticket.SessionDeclared, "", "cannot-complete", ticket.StatusBlocked, nil
			r.VerifiedCommit, r.Pushed = verified, true
		}}, []string{"--shadow", "c"}},
		{"a cap after the second retry, continued as a gate-again", ticket.ContinueGateAgain, []func(r *ticket.RunRecord){nil, nil, func(r *ticket.RunRecord) {
			r.SessionEnd, r.Outcome, r.Status, r.Failure = ticket.SessionCap, "error_max_turns", ticket.StatusBlocked, nil
			r.VerifiedCommit, r.Pushed = verified, true
		}}, []string{"--gate-again", "--shadow", "c"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			d, _ := shadowWorld(t, "", batchOf("c", 1), "b", "c")
			tk := d.markedClaimed("b", "c", realRun, inBatch)
			for i, end := range row.ends {
				d.shadowRecord(tk, shadowTries[i], inBatch.Add(time.Duration(i+1)*time.Minute), end)
			}
			key := tk.ID + "-shadow"
			d.start()
			for range 2 {
				d.clock.Advance(RenewEvery)
				d.tick()
			}
			if d.started(key) {
				t.Fatalf("a waiting shadow started\n%s", d.logged.String())
			}
			if err := d.mayor.Refresh(context.Background()); err != nil {
				t.Fatal(err)
			}
			was, err := d.mayor.Store.ReadTicket(tk.ID)
			if err != nil {
				t.Fatal(err)
			}
			// Continued as from the Architect's session on the daemon's own
			// machine, whose clone holds the commit a gate-again takes up.
			d.mayor.Machine = "host-a"
			if _, err := d.mayor.ContinueShadow(context.Background(), tk.ID, row.as, ""); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 3 && !d.started(key); i++ {
				d.clock.Advance(RenewEvery)
				d.tick()
			}
			d.await("the continued shadow's start", func() bool { return d.started(key) })
			args, err := os.ReadFile(filepath.Join(d.record, "args-"+key))
			if want := strings.Join(append([]string{"run", tk.ID}, row.flags...), "\n") + "\n--unattended\n"; err != nil || !strings.HasPrefix(string(args), want) {
				t.Errorf("the continued shadow started as %q, want %q first: %v", args, want, err)
			}
			if now, err := d.mayor.Store.ReadTicket(tk.ID); err != nil || now.Version != was.Version {
				t.Errorf("the continuation moved the ticket: %+v, %v", now, err)
			}
			if err := d.stop(); err != nil {
				t.Errorf("serve ended with: %v", err)
			}
		})
	}
}
