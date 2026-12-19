package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// continuedWorld is a daemon over records with no git, its charter holding an
// open batch of c's that holds a real run of b's at level 3: the ticket
// filed, its real run's record, and a write of a shadow record of it by c.
type continuedWorld struct {
	t      *testing.T
	s      *server
	svc    *ticket.Service
	tk     *ticket.Ticket
	realID string
	now    time.Time
	n      int
	clk    *clock
	logged *lockedLog
}

func newContinuedWorld(t *testing.T) *continuedWorld {
	t.Helper()
	ticket.SetShadowWaiting(run.ShadowWaiting)
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c"}
	s, clk, logged := daemonOver(t, p, svc)
	now := clk.Now()
	s.lastCharter = shadowCharter("one", now.AddDate(0, 0, -30), []charter.ShadowBatch{{Builder: "c", Levels: []int{3}, Count: 1, From: charter.DayOf(now.AddDate(0, 0, -5))}}, "c")
	s.charterCommit = "one"
	w := &continuedWorld{t: t, s: s, svc: svc, now: now, realID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8000", clk: clk, logged: logged}
	w.tk = claimedFor(t, svc, "continued", "c", 3, now.AddDate(0, 0, -2), w.realID)
	return w
}

// shadow writes the next shadow record of the world's ticket by c, its end
// as change makes it.
func (w *continuedWorld) shadow(change func(r *ticket.RunRecord)) *ticket.RunRecord {
	w.t.Helper()
	w.n++
	id := "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d81" + string(rune('0'+w.n/10)) + string(rune('0'+w.n%10))
	rec := &ticket.RunRecord{RunID: id, Ticket: w.tk.ID, RunEntry: claude, Attempt: ticket.AttemptShadow, Level: 3, StartedAt: w.now.Add(-time.Duration(20-w.n) * time.Hour), Machine: w.svc.Machine,
		SessionEnd: ticket.SessionServer, Outcome: "error_during_execution", Status: ticket.StatusFailed, Failure: &ticket.RunFailure{Stage: run.StageSession, Reason: "the vendor"},
		BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: w.realID, Branch: "shadow/c/" + w.tk.ID, BaseCommit: strings.Repeat("a", 40)}}
	if change != nil {
		change(rec)
	}
	if err := w.svc.As(config.ActorSaasy, id).WriteRun(w.t.Context(), rec); err != nil {
		w.t.Fatal(err)
	}
	return rec
}

// askedWithCommits ends a shadow record blocked on a declaration with its
// commit pushed, which waits.
func askedWithCommits(r *ticket.RunRecord) {
	r.SessionEnd, r.Outcome, r.Declared, r.Status, r.Failure = ticket.SessionDeclared, "", "spec-question", ticket.StatusBlocked, nil
	r.VerifiedCommit, r.Pushed = strings.Repeat("b", 40), true
}

// A waiting shadow is judged not owed and kept so, a tick reading no run file
// for it while no continuation is written; its continuation, which moves no
// version of its ticket, is seen at the next tick from the index alone, and
// the shadow is owed its next run, a session's, as an owed shadow's start
// gives it.
func TestAWaitingShadowJudgedNotOwedIsOwedOnceContinued(t *testing.T) {
	w := newContinuedWorld(t)
	w.shadow(askedWithCommits)
	if owed := w.s.shadowsOwed(); len(owed) != 0 {
		t.Fatalf("a waiting shadow was owed: %+v", owed)
	}
	if kept, ok := w.s.notOwed[w.tk.ID]; !ok || kept != (notOwedAt{version: w.tk.Version, commit: "one"}) {
		t.Fatalf("the waiting shadow is not kept as not owed: %+v", w.s.notOwed)
	}
	if w.s.shadowsOwed(); w.s.shadowRuns != nil {
		t.Error("a tick read the run files for a ticket kept as not owed, no continuation written")
	}
	version := w.svc.Store.LatestRun(w.tk.ID)
	if _, err := w.svc.ContinueShadow(t.Context(), w.tk.ID, ticket.ContinueReady, "the answer"); err != nil {
		t.Fatal(err)
	}
	if read, err := w.svc.Store.ReadTicket(w.tk.ID); err != nil || read.Version != w.tk.Version || w.svc.Store.LatestRun(w.tk.ID).RunID != version.RunID {
		t.Fatalf("the continuation moved the ticket: %+v, %v", read, err)
	}
	owed := w.s.shadowsOwed()
	if len(owed) != 1 || owed[0].t.ID != w.tk.ID || owed[0].gateAgain || owed[0].shadowed.RunID != w.realID {
		t.Fatalf("the continued shadow: %+v", owed)
	}
	c := &child{Ticket: w.tk.ID, Builder: "c", Shadow: true, GateAgain: owed[0].gateAgain}
	if got := childForm(c); !slices.Equal(got, []string{"run", w.tk.ID, "--shadow", "c"}) {
		t.Errorf("the continued shadow is started as %q", got)
	}
}

// A shadow whose retries are spent, its last run then blocked at its turns
// with its commit pushed, waits; continued as a gate-again, it is owed a
// gate-again whatever its retries, started as the run command's gate-again
// of the shadow.
func TestAGateAgainContinuationAfterTheSecondRetryStarts(t *testing.T) {
	w := newContinuedWorld(t)
	w.shadow(nil)
	w.shadow(nil)
	w.shadow(func(r *ticket.RunRecord) {
		r.SessionEnd, r.Outcome, r.Status, r.Failure = ticket.SessionCap, "error_max_turns", ticket.StatusBlocked, nil
		r.VerifiedCommit, r.Pushed = strings.Repeat("b", 40), true
	})
	if owed := w.s.shadowsOwed(); len(owed) != 0 {
		t.Fatalf("a capped shadow was owed: %+v", owed)
	}
	if _, err := w.svc.ContinueShadow(t.Context(), w.tk.ID, ticket.ContinueGateAgain, ""); err != nil {
		t.Fatal(err)
	}
	owed := w.s.shadowsOwed()
	if len(owed) != 1 || !owed[0].gateAgain {
		t.Fatalf("the gate-again continuation: %+v", owed)
	}
	c := &child{Ticket: w.tk.ID, Builder: "c", Shadow: true, GateAgain: owed[0].gateAgain}
	if got := childForm(c); !slices.Equal(got, []string{"run", w.tk.ID, "--gate-again", "--shadow", "c"}) || c.key() != keyOf(w.tk.ID, true) {
		t.Errorf("the shadow's gate-again is started as %q", got)
	}
}

// A continuation is owed only until the real pull request is settled: one
// written and then met by the merge, the ticket done, is owed nothing; and the
// command refuses a continuation once the merge has come, one where the
// Chief's veto cleared the mark, and one whose shadow does not wait.
func TestAContinuationEndsAtTheMergeAndTheVeto(t *testing.T) {
	w := newContinuedWorld(t)
	w.shadow(askedWithCommits)
	if _, err := w.svc.ContinueShadow(t.Context(), w.tk.ID, ticket.ContinueReady, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.SetStatus(t.Context(), w.tk.ID, ticket.StatusDone); err != nil {
		t.Fatal(err)
	}
	if owed := w.s.shadowsOwed(); len(owed) != 0 {
		t.Errorf("a continuation past the merge is owed: %+v", owed)
	}

	merged := newContinuedWorld(t)
	merged.shadow(askedWithCommits)
	if _, err := merged.svc.SetStatus(t.Context(), merged.tk.ID, ticket.StatusDone); err != nil {
		t.Fatal(err)
	}
	if _, err := merged.svc.ContinueShadow(t.Context(), merged.tk.ID, ticket.ContinueReady, ""); err == nil || !strings.Contains(err.Error(), "real pull request has merged or is closed") {
		t.Errorf("a continuation after the merge: %v", err)
	}

	vetoed := newContinuedWorld(t)
	vetoed.shadow(askedWithCommits)
	if _, err := vetoed.svc.Update(t.Context(), vetoed.tk.ID, "veto", func(x *ticket.Ticket) error { x.Shadow = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := vetoed.svc.ContinueShadow(t.Context(), vetoed.tk.ID, ticket.ContinueReady, ""); err == nil || !strings.Contains(err.Error(), "the Chief's veto") {
		t.Errorf("a continuation after the veto: %v", err)
	}

	owing := newContinuedWorld(t)
	owing.shadow(nil)
	if _, err := owing.svc.ContinueShadow(t.Context(), owing.tk.ID, ticket.ContinueReady, ""); err == nil || !strings.Contains(err.Error(), "does not wait") {
		t.Errorf("a continuation of a shadow the table owes its next run: %v", err)
	}
	if _, err := owing.svc.ContinueShadow(t.Context(), owing.tk.ID, "later", ""); err == nil {
		t.Error("a continuation of no known way was written")
	}
}

// No run of a shadow of any kind is owed once its real pull request has
// settled, by the one rule: a shadow the table owes again, and one owed again
// from its branch, are owed nothing once the pull request merged, or once it
// closed without merging though a later real run of the ticket followed the
// close; the command refuses a continuation then, by its code; and the
// ticket's folders, kept while the shadow had not ended, are kept no longer
// than the keep's days from the settle.
func TestNoRunOfAShadowIsOwedOnceItsRealPullRequestSettles(t *testing.T) {
	for _, row := range []struct {
		name   string
		end    func(r *ticket.RunRecord)
		merged bool
	}{
		{"again, merged", nil, true},
		{"again, closed", nil, false},
		{"again from its branch, closed", func(r *ticket.RunRecord) {
			r.SessionEnd, r.Outcome, r.VerifiedCommit, r.Pushed = ticket.SessionSuccess, "success", strings.Repeat("b", 40), true
			r.Failure = &ticket.RunFailure{Stage: run.StageGate, Reason: "its own checks"}
			r.Gate = []ticket.GateResult{{Check: "test", Passed: false, Mend: ticket.MendWork}}
		}, false},
	} {
		w := newContinuedWorld(t)
		w.shadow(row.end)
		if owed := w.s.shadowsOwed(); len(owed) != 1 {
			t.Fatalf("%s: before the settle: %+v", row.name, owed)
		}
		real, err := w.svc.Store.ReadRun(w.realID)
		if err != nil {
			t.Fatal(err)
		}
		if row.merged {
			if _, err := w.svc.SetStatus(t.Context(), w.tk.ID, ticket.StatusDone); err != nil {
				t.Fatal(err)
			}
		} else {
			real.Status, real.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: run.StageReview, Reason: "closed without merging"}
			later := *real
			later.RunID, later.StartedAt, later.Status, later.Failure, later.Attempt = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8099", w.now.Add(-time.Hour), ticket.StatusInReview, nil, ticket.AttemptAgain
			for _, r := range []*ticket.RunRecord{real, &later} {
				if err := w.svc.As(config.ActorSaasy, r.RunID).WriteRun(t.Context(), r); err != nil {
					t.Fatal(err)
				}
			}
		}
		if owed := w.s.shadowsOwed(); len(owed) != 0 {
			t.Errorf("%s: owed after the settle: %+v", row.name, owed)
		}
		var refused *ticket.ContinueRefusedError
		if _, err := w.svc.ContinueShadow(t.Context(), w.tk.ID, ticket.ContinueReady, ""); !errors.As(err, &refused) || refused.Code != ticket.RefusedSettled {
			t.Errorf("%s: a continuation after the settle: %v", row.name, err)
		}
		tk, err := w.svc.Store.ReadTicket(w.tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		runs := append(w.svc.Store.RunsOf(tk.ID), w.svc.Store.ShadowsOf(tk.ID)...)
		if why := keptForShadow(tk, runs, tk.UpdatedAt.Add(15*day), false); why != "" {
			t.Errorf("%s: kept past the keep's days from the settle: %q", row.name, why)
		}
	}
}

// A ready continues a shadow whose end asked a question only with an answer,
// refused by its code where none is given; an end that asked none is
// continued with no answer.
func TestAReadyTakesAnAnswerWhereTheShadowAsked(t *testing.T) {
	asked := newContinuedWorld(t)
	asked.shadow(func(r *ticket.RunRecord) {
		askedWithCommits(r)
		r.Question = &ticket.RunQuestion{Statement: "EX-1", Text: "which form?"}
	})
	var refused *ticket.ContinueRefusedError
	if _, err := asked.svc.ContinueShadow(t.Context(), asked.tk.ID, ticket.ContinueReady, " "); !errors.As(err, &refused) || refused.Code != ticket.RefusedAnswerMissing {
		t.Errorf("a question continued with no answer: %v", err)
	}
	// An answer of a character that draws nothing reaches the launch as a
	// space: it is no answer.
	if _, err := asked.svc.ContinueShadow(t.Context(), asked.tk.ID, ticket.ContinueReady, string(rune(0x200b))); !errors.As(err, &refused) || refused.Code != ticket.RefusedAnswerMissing {
		t.Errorf("a question continued with an answer no one sees: %v", err)
	}
	if _, err := asked.svc.ContinueShadow(t.Context(), asked.tk.ID, ticket.ContinueReady, "the second form"); err != nil {
		t.Errorf("a question continued with its answer: %v", err)
	}
	none := newContinuedWorld(t)
	none.shadow(func(r *ticket.RunRecord) { askedWithCommits(r); r.Declared = "cannot-complete" })
	if _, err := none.svc.ContinueShadow(t.Context(), none.tk.ID, ticket.ContinueReady, ""); err != nil {
		t.Errorf("an end that asked nothing, continued with no answer: %v", err)
	}
}

// A ticket's folders are kept while its shadow waits to be continued, its real
// pull request not settled, whatever the keep's 14 and 3 days; once it is
// settled, its wait ended then, and they are kept 3 days from the settle,
// where a shadow that had ended done 10 days before keeps them no more.
func TestAWaitingShadowKeepsItsTicketsFoldersUntilItsRealPullRequestSettles(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	limits := config.Limits{RunTimeout: config.Duration(time.Hour)}.WithDefaults()
	real := &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8300", Ticket: "ex-1234567", Attempt: ticket.AttemptFirst, Status: ticket.StatusInReview, StartedAt: now.Add(-20 * day),
		BuilderPart: ticket.BuilderPart{Builder: "b", BaseCommit: strings.Repeat("a", 40)}}
	ended := now.Add(-10 * day)
	shadowRun := func(status string) *ticket.RunRecord {
		r := &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8301", Ticket: "ex-1234567", Attempt: ticket.AttemptShadow, Status: status, StartedAt: now.Add(-11 * day), EndedAt: &ended, Limits: &limits,
			BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: real.RunID}}
		if status == ticket.StatusBlocked {
			r.SessionEnd, r.Declared = ticket.SessionDeclared, "spec-question"
		}
		return r
	}
	waiting := []*ticket.RunRecord{real, shadowRun(ticket.StatusBlocked)}
	open := &ticket.Ticket{ID: "ex-1234567", Shadow: "c", Status: ticket.StatusInReview, UpdatedAt: now.Add(-10 * day)}
	if why := keptForShadow(open, waiting, now, false); !strings.Contains(why, "waits to be continued") {
		t.Errorf("a waiting shadow before its real pull request settles: %q", why)
	}
	merged := *open
	merged.Status, merged.UpdatedAt = ticket.StatusDone, now.Add(-day)
	if why := keptForShadow(&merged, waiting, now, false); why == "" {
		t.Error("a shadow waiting at the merge is not kept for its grade")
	}
	if why := keptForShadow(&merged, waiting, now.Add(3*day), false); why != "" {
		t.Errorf("past 3 days from the merge: %q", why)
	}
	if why := keptForShadow(&merged, []*ticket.RunRecord{real, shadowRun(ticket.StatusDone)}, now, false); why != "" {
		t.Errorf("a shadow done 10 days before the merge: %q", why)
	}
}

// A shadow's child is held to the limits its run takes, by the daemon's clock
// and backstop: a later run, the ticket's run_timeout raised since its first
// run, runs past its first real run's bound and the grace, and one after it
// was lowered is stopped at the new bound and the grace.
func TestAShadowsChildIsHeldToTheLimitsItsRunTakes(t *testing.T) {
	old := config.Limits{}.WithDefaults().RunTimeout.Std()
	for _, row := range []struct {
		name    string
		bound   time.Duration
		stopped bool
	}{
		{"raised", old + time.Hour, false},
		{"lowered", old / 2, true},
	} {
		w := newContinuedWorld(t)
		w.shadow(nil)
		if _, err := w.svc.Update(t.Context(), w.tk.ID, "the Chief's limit", func(x *ticket.Ticket) error {
			x.Limits = &config.Limits{RunTimeout: config.Duration(row.bound)}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		owed := w.s.shadowsOwed()
		if len(owed) != 1 {
			t.Fatalf("%s: owed %+v", row.name, owed)
		}
		c := w.s.shadowChild(w.s.lastCharter, owed[0])
		if c.Bound != row.bound {
			t.Errorf("%s: the child's bound %s, want the ticket's %s", row.name, c.Bound, row.bound)
		}
		record := t.TempDir()
		if err := w.s.children.launch(lingering(t, w.s.o.Paths.Run(backstopRun), record), c, nil, nil, nil, t.TempDir(), w.s.log, w.s.ended); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = syscall.Kill(-c.PID, syscall.SIGKILL) })
		await(t, w.logged, "the child's run ID", func() bool { return c.RunID() == backstopRun })
		w.clk.Advance(min(old, row.bound) + backstopGrace)
		w.s.backstop()
		termed := func() bool {
			raw, _ := os.ReadFile(filepath.Join(record, "term"))
			return len(raw) > 0
		}
		if row.stopped {
			await(t, w.logged, "the stop signal at the new bound", termed)
		} else {
			time.Sleep(300 * time.Millisecond)
			if termed() {
				t.Errorf("%s: stopped at the first real run's bound of %s, not the ticket's %s\n%s", row.name, old, row.bound, w.logged.String())
			}
		}
	}
}

// No first run of a shadow is owed once its real pull request has settled: a
// marked ticket whose shadow never ran, after the merge, after a close
// without merging, and after its mark moved to a Builder with no history.
func TestNoFirstRunOfAShadowIsOwedOnceItsRealPullRequestSettles(t *testing.T) {
	merge := func(w *continuedWorld) {
		if _, err := w.svc.SetStatus(w.t.Context(), w.tk.ID, ticket.StatusDone); err != nil {
			w.t.Fatal(err)
		}
	}
	for _, row := range []struct {
		name   string
		settle func(w *continuedWorld)
	}{
		{"merged", merge},
		{"closed without merging", func(w *continuedWorld) {
			real, err := w.svc.Store.ReadRun(w.realID)
			if err != nil {
				w.t.Fatal(err)
			}
			real.Status, real.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: run.StageReview, Reason: "closed without merging"}
			if err := w.svc.As(config.ActorSaasy, real.RunID).WriteRun(w.t.Context(), real); err != nil {
				w.t.Fatal(err)
			}
		}},
		{"merged, its mark then moved", func(w *continuedWorld) {
			merge(w)
			w.svc.Builders = append(w.svc.Builders, "d")
			if _, err := w.svc.Update(w.t.Context(), w.tk.ID, "the mark moved", func(x *ticket.Ticket) error { x.Shadow = "d"; return nil }); err != nil {
				w.t.Fatal(err)
			}
		}},
	} {
		w := newContinuedWorld(t)
		if owed := w.s.shadowsOwed(); len(owed) != 1 {
			t.Fatalf("%s: before the settle: %+v", row.name, owed)
		}
		row.settle(w)
		if owed := w.s.shadowsOwed(); len(owed) != 0 {
			t.Errorf("%s: a first run owed after the settle: %+v", row.name, owed)
		}
	}
}

// A shadow continued as a gate-again of a commit in another machine's clone
// is said once by this machine's daemon, which cannot run it, and waits; it
// may be continued again here, as a ready, which this daemon then owes.
func TestAContinuationAnotherMachineHoldsIsSaidAndContinuedAgain(t *testing.T) {
	w := newContinuedWorld(t)
	rec := w.shadow(func(r *ticket.RunRecord) {
		r.SessionEnd, r.Outcome, r.Status, r.Failure = ticket.SessionCap, "error_max_turns", ticket.StatusBlocked, nil
		r.VerifiedCommit, r.Pushed, r.Machine = strings.Repeat("b", 40), true, "host-b"
		r.Continuation = &ticket.ShadowContinuation{As: ticket.ContinueGateAgain, At: w.now, By: "architect"}
	})
	for range 2 {
		if owed := w.s.shadowsOwed(); len(owed) != 0 {
			t.Fatalf("another machine's gate-again owed here: %+v", owed)
		}
	}
	if n := strings.Count(w.logged.String(), "not started on this machine"); n != 1 || !strings.Contains(w.logged.String(), "host-b") {
		t.Errorf("said %d times:\n%s", n, w.logged.String())
	}
	again, err := w.svc.ContinueShadow(t.Context(), w.tk.ID, ticket.ContinueReady, "")
	if err != nil || again.RunID != rec.RunID || again.Continuation.As != ticket.ContinueReady {
		t.Fatalf("continued again: %+v, %v", again, err)
	}
	if owed := w.s.shadowsOwed(); len(owed) != 1 || owed[0].gateAgain {
		t.Errorf("continued again as a ready: %+v", owed)
	}
}

// A ticket its batch already counted is owed its shadow's next run past a
// move of its Builder's entry, as past its batch's room, while a ticket not
// counted is owed none there (TestNoShadowIsOwedPastItsEntrysMove).
func TestACountedTicketsShadowGoesOnPastItsEntrysMove(t *testing.T) {
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	ch := shadowCharter("", now.AddDate(0, 0, -30), []charter.ShadowBatch{{Builder: "c", Levels: []int{3}, Count: 1, From: charter.DayOf(now.AddDate(0, 0, -5))}}, "c")
	ch.Roster.Entries[1].Since = charter.DayOf(now)
	real := &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8200", Ticket: "ex-1234567", Attempt: ticket.AttemptFirst, Level: 3, StartedAt: now.AddDate(0, 0, -2),
		BuilderPart: ticket.BuilderPart{Builder: "b", BaseCommit: strings.Repeat("a", 40)}}
	counted := map[string][]*ticket.RunRecord{"ex-1234567": {real, {RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8201", Ticket: "ex-1234567", Attempt: ticket.AttemptShadow, Status: ticket.StatusBlocked, Level: 3, StartedAt: now.AddDate(0, 0, -1),
		BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: real.RunID}}}}
	tk := &ticket.Ticket{ID: "ex-1234567", Type: ticket.TypeTask, To: "b", Shadow: "c", Level: 3}
	if why := owedNone(ch, tk, real, counted, nil); why != "" {
		t.Errorf("a counted ticket past its entry's move: %q", why)
	}
	if why := owedNone(ch, tk, real, nil, nil); !strings.Contains(why, "its entry moved") {
		t.Errorf("a ticket not counted past its entry's move: %q", why)
	}
}
