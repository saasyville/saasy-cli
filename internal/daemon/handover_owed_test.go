package daemon

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The tests of a gate-again on a ticket addressed to another Builder of its
// repository: it judges a commit for the Builder whose run made it, so the
// daemon owes it, starts it, and promises it for that Builder alone.

const owedRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f01"

// address addresses ticket id to builder, as `saasy ticket update --to` does.
func (w *waitWorld) address(id, builder string) {
	w.t.Helper()
	if _, err := w.svc.Update(context.Background(), id, "", func(x *ticket.Ticket) error { x.To = builder; return nil }); err != nil {
		w.t.Fatal(err)
	}
}

// read is ticket id as the records hold it.
func (w *waitWorld) read(id string) *ticket.Ticket {
	w.t.Helper()
	tk, err := w.svc.Store.ReadTicket(id)
	if err != nil {
		w.t.Fatal(err)
	}
	return tk
}

// failedOf is a ticket of b's whose run owedRun failed as f says, and that
// run's record as this machine keeps it.
func (w *waitWorld) failedOf(title string, f failedAs) (*ticket.Ticket, *ticket.RunRecord) {
	w.t.Helper()
	tk := w.file("b", title, false)
	failAt(w.t, w.s.o.Paths, w.svc, tk, owedRun, f.stage, true, f.change)
	rec, err := run.Kept(w.s.o.Paths, owedRun)
	if err != nil {
		w.t.Fatal(err)
	}
	return tk, rec
}

// failedAs is a failure judged gate again: its stage, what else its record
// says, and what the second way on, a run of the new Builder's, starts from.
type failedAs struct {
	name, stage string
	change      func(*ticket.RunRecord)
	next        string
}

// Where the ways on of a run's ticket differ: the branch at origin or not.
const (
	nextAnew   = "starts anew"
	nextBranch = "goes on with the ticket's branch"
	inClone    = "staying in builder b's clone alone"
)

var gateAgainFailures = []failedAs{
	{"a failed push", run.StagePush, func(*ticket.RunRecord) {}, nextAnew},
	{"a round's failed push", run.StagePush, func(r *ticket.RunRecord) { r.ContinuedCommit = strings.Repeat("d", 40) }, nextBranch},
	{"a machine's gate failure, its branch at origin", run.StageGate, func(r *ticket.RunRecord) {
		r.Pushed, r.Gate = true, []ticket.GateResult{{Check: "boundary-test", Mend: ticket.MendMachine}}
	}, nextBranch},
}

// saysBothWays holds text to the facts of a commit of b's that is not judged
// again on a ticket that is c's: whose each is, the way that keeps the commit,
// the one that starts c's run, what that one starts from by the record, and
// no gate-again owed.
func saysBothWays(t *testing.T, text, id string, f failedAs, pushed bool) {
	t.Helper()
	for _, fact := range []string{
		"commit cccccccccc", "is not judged again", "the run was builder b's", "the ticket is builder c's now",
		"`saasy ticket update " + id + " --to b` and then `saasy run " + id + " --gate-again` on host-a",
		"`saasy ticket update " + id + " --status ready` has a run of builder c's", f.next,
	} {
		if !strings.Contains(strings.ToLower(text), strings.ToLower(fact)) {
			t.Errorf("the comment does not say %q: %s", fact, text)
		}
	}
	if other := map[string]string{nextAnew: nextBranch, nextBranch: nextAnew}[f.next]; strings.Contains(text, other) {
		t.Errorf("the comment says %q: %s", other, text)
	}
	if strings.Contains(text, inClone) == pushed {
		t.Errorf("pushed %v, and the comment says where the commit stays: %s", pushed, text)
	}
	if strings.Contains(text, "is owed") {
		t.Errorf("the comment promises a gate-again: %s", text)
	}
	if to, ready := strings.Index(text, "--to b"), strings.Index(text, "--status ready"); to > ready {
		t.Errorf("the way that keeps the commit is not first: %s", text)
	}
}

// A ticket addressed to another Builder while its run went, which the machine
// then failed, is owed no gate-again and spends no retry, whatever retries it
// had spent: it stays failed, says once, as the run, that the commit is not
// judged again and both ways on, and no later tick starts anything for it.
func TestNoGateAgainIsOwedOnATicketAddressedElsewhereWhileItsRunWent(t *testing.T) {
	t.Parallel()
	for _, f := range gateAgainFailures {
		for _, spent := range []int{0, ticket.MaxRetries} {
			t.Run(f.name+", retries spent "+string(rune('0'+spent)), func(t *testing.T) {
				t.Parallel()
				w := newWaitWorld(t)
				tk, rec := w.failedOf("addressed while its run went", f)
				if _, err := w.svc.Update(context.Background(), tk.ID, "", func(x *ticket.Ticket) error { x.To, x.Retries = "c", spent; return nil }); err != nil {
					t.Fatal(err)
				}
				before := len(w.said(tk.ID))
				w.s.retry(tk.ID, rec.Builder, owedRun, rec)
				got, said := w.read(tk.ID), w.said(tk.ID)
				if got.Status != ticket.StatusFailed || got.Retries != spent || len(w.s.owedTickets()) != 0 {
					t.Fatalf("at %s with %d retries, owed %v\n%s", got.Status, got.Retries, w.s.owedTickets(), w.logged.String())
				}
				if len(said) != before+1 || got.LatestRun() != owedRun {
					t.Fatalf("said %q; the latest run %s", said[before:], got.LatestRun())
				}
				saysBothWays(t, said[before], tk.ID, f, rec.Pushed)
				w.tick()
				if n := w.s.children.Count(); n != 0 || len(w.said(tk.ID)) != before+1 {
					t.Errorf("the next tick: %d children, said %q", n, w.said(tk.ID))
				}
			})
		}
	}
}

// A ticket addressed elsewhere and back before its run is judged is its
// Builder's, and is owed its gate-again as any other, a retry spent.
func TestATicketAddressedElsewhereAndBackIsOwedItsGateAgain(t *testing.T) {
	t.Parallel()
	for _, f := range gateAgainFailures {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			w := newWaitWorld(t)
			tk, rec := w.failedOf("there and back", f)
			w.address(tk.ID, "c")
			w.address(tk.ID, "b")
			w.s.retry(tk.ID, rec.Builder, owedRun, rec)
			got := w.read(tk.ID)
			if last := got.Comments[len(got.Comments)-1].Text; got.Retries != 1 || !slices.Equal(w.s.owedTickets(), []string{tk.ID}) || !strings.Contains(last, "a gate-again is owed") {
				t.Errorf("%d retries, owed %v, said %q\n%s", got.Retries, w.s.owedTickets(), last, w.logged.String())
			}
		})
	}
}

// A gate-again owed already is dropped in the first tick that finds its ticket
// addressed to another Builder, with no child started, even with no room for
// one; the ticket says so in that tick, as the machine with no run, with both
// ways on. One whose ticket is back with its Builder by the tick stays owed.
func TestAGateAgainOwedIsDroppedOnceItsTicketIsAddressedElsewhere(t *testing.T) {
	t.Parallel()
	for _, f := range gateAgainFailures {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			w := newWaitWorld(t)
			w.s.cap = 0
			tk, rec := w.failedOf("addressed while it waits", f)
			w.s.retry(tk.ID, rec.Builder, owedRun, rec)
			w.address(tk.ID, "c")
			w.address(tk.ID, "b")
			w.tick()
			if !slices.Equal(w.s.owedTickets(), []string{tk.ID}) {
				t.Fatalf("there and back, owed %v\n%s", w.s.owedTickets(), w.logged.String())
			}
			before := len(w.said(tk.ID))
			w.address(tk.ID, "c")
			w.tick()
			got, said := w.read(tk.ID), w.said(tk.ID)
			if len(w.s.owedTickets()) != 0 || w.s.children.Count() != 0 || got.Status != ticket.StatusFailed || len(said) != before+1 {
				t.Fatalf("owed %v, %d children, at %s, said %q\n%s", w.s.owedTickets(), w.s.children.Count(), got.Status, said[before:], w.logged.String())
			}
			if c := got.Comments[len(got.Comments)-1]; c.Run != "" || !strings.HasPrefix(c.Text, "host-a drops the gate-again this ticket was owed") {
				t.Errorf("the comment: %+v", c)
			}
			saysBothWays(t, said[before], tk.ID, f, rec.Pushed)
		})
	}
}

// A gate-again whose child refused its ticket, which changed between the
// daemon's start and the child's read, is not forgotten: it stays owed, and
// the next tick drops it with a word where the ticket is another Builder's
// now. One refused with its ticket as it was started is owed nothing more.
func TestAGateAgainRefusedOverAChangedTicketIsJudgedAtTheNextTick(t *testing.T) {
	t.Parallel()
	w := newWaitWorld(t)
	program := filepath.Join(t.TempDir(), "saasy")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho \"error: refused\" >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var err error
	if w.s.program, err = rememberProgram(program); err != nil {
		t.Fatal(err)
	}
	f := gateAgainFailures[0]
	tk, rec := w.failedOf("changed since its start", f)
	w.s.owe(tk.ID)
	started := w.read(tk.ID)
	refused := func(n int) {
		t.Helper()
		w.s.launch(started, w.s.o.Secrets, time.Hour, true)
		await(t, w.logged, "the refused child's end", func() bool {
			return w.s.children.Count() == 0 && strings.Count(w.logged.String(), "gate-again refused before it took the ticket up") == n
		})
	}
	refused(1)
	if owed := w.s.owedTickets(); len(owed) != 0 {
		t.Fatalf("a ticket not changed is owed %v", owed)
	}
	if said := w.said(tk.ID); !strings.HasPrefix(said[len(said)-1], "the gate-again owed was refused before it took the ticket up: it ended with exit status 1, and said last: error: refused; ") || !strings.Contains(said[len(said)-1], "`saasy run "+tk.ID+" --gate-again` on host-a") {
		t.Errorf("a ticket not changed says %q", said[len(said)-1])
	}
	w.s.owe(tk.ID)
	started = w.read(tk.ID)
	w.address(tk.ID, "c")
	refused(2)
	if owed := w.s.owedTickets(); !slices.Equal(owed, []string{tk.ID}) {
		t.Fatalf("a ticket changed since the start is owed %v\n%s", owed, w.logged.String())
	}
	before := len(w.said(tk.ID))
	w.tick()
	said := w.said(tk.ID)
	if len(w.s.owedTickets()) != 0 || w.s.children.Count() != 0 || len(said) != before+1 {
		t.Fatalf("the next tick: owed %v, said %q\n%s", w.s.owedTickets(), said[before:], w.logged.String())
	}
	saysBothWays(t, said[before], tk.ID, f, rec.Pushed)
}

// The daemon's other comments that name a gate-again, the wait for a person's
// word on a verified commit and another machine's run, name the address back
// before it where the ticket is another Builder's, and promise none; and say
// nothing of an address where it is the run's Builder's still.
func TestACommentThatNamesAGateAgainNamesTheAddressBackFirst(t *testing.T) {
	t.Parallel()
	chiefs := func(r *ticket.RunRecord) {
		r.Pushed, r.Gate = true, []ticket.GateResult{{Check: "diff-size", Mend: ticket.MendChief}}
	}
	capped := func(r *ticket.RunRecord) { r.SessionEnd, r.Outcome = ticket.SessionCap, "error_max_budget_usd" }
	for _, c := range []struct {
		name, stage string
		change      func(*ticket.RunRecord)
		// machine is the run's, its gate-again's by hand.
		machine, says, next string
	}{
		{"a check only the Chief can mend", run.StageGate, chiefs, "host-a", "once the limit, the allowance, or the charter is mended, ", nextBranch},
		{"a session at its cap, its push refused", run.StagePush, capped, "host-a", "is verified and waits for a person's word", nextAnew},
		{"another machine's run", run.StagePush, func(r *ticket.RunRecord) { r.Machine = "host-b" }, "host-b", "ended blocked", nextAnew},
	} {
		for _, to := range []string{"b", "c"} {
			t.Run(c.name+", the ticket "+to+"'s", func(t *testing.T) {
				t.Parallel()
				w := newWaitWorld(t)
				tk, rec := w.failedOf("judged to wait", failedAs{stage: c.stage, change: c.change})
				if c.machine != "host-a" {
					rec.Machine = c.machine
				}
				if to != "b" {
					w.address(tk.ID, to)
				}
				before := len(w.said(tk.ID))
				w.s.retry(tk.ID, rec.Builder, owedRun, rec)
				said := w.said(tk.ID)
				if len(said) != before+1 || len(w.s.owedTickets()) != 0 || w.read(tk.ID).Retries != 0 {
					t.Fatalf("said %q, owed %v\n%s", said[before:], w.s.owedTickets(), w.logged.String())
				}
				text := said[before]
				if !strings.Contains(text, c.says) {
					t.Errorf("the comment does not say %q: %s", c.says, text)
				}
				back, again := strings.Index(text, "`saasy ticket update "+tk.ID+" --to b`"), strings.Index(text, "`saasy run "+tk.ID+" --gate-again`")
				switch {
				case again < 0:
					t.Errorf("no gate-again is named: %s", text)
				case to == "b" && back >= 0:
					t.Errorf("the address back is named for a ticket that is b's: %s", text)
				case to != "b" && (back < 0 || back > again || strings.Contains(text, "is owed") || !strings.Contains(text, c.next) || !strings.Contains(text, "--gate-again` on "+c.machine)):
					t.Errorf("the ways on of a ticket that is c's: %s", text)
				}
			})
		}
	}
}

// The word a gate-again's drop is said by reaches no ticket that a person
// moved on since: one that is no longer failed is owed nothing, and says
// nothing of a gate-again.
func TestATicketMovedOnIsOwedNoGateAgainAndToldNothing(t *testing.T) {
	t.Parallel()
	w := newWaitWorld(t)
	w.s.cap = 0
	tk, rec := w.failedOf("moved on", gateAgainFailures[0])
	w.s.retry(tk.ID, rec.Builder, owedRun, rec)
	w.address(tk.ID, "c")
	if _, err := w.svc.SetStatus(context.Background(), tk.ID, ticket.StatusReady); err != nil {
		t.Fatal(err)
	}
	before := len(w.said(tk.ID))
	w.s.cap = 5
	w.s.startOwed(context.Background(), w.ch, w.s.owedNow())
	w.s.sayWaits(context.Background())
	if len(w.s.owedTickets()) != 0 || len(w.said(tk.ID)) != before {
		t.Errorf("owed %v, said %q", w.s.owedTickets(), w.said(tk.ID)[before:])
	}
}
