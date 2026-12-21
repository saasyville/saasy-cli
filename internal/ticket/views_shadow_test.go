package ticket

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The shadows' view of a shadow continued as a real run is: a try the
// vendor's end sent again, no result; a try blocked at its turns, the
// shadow's last end, and the gate judged again that continued it, no try of
// its own, whose pass is that try's verdict and end, so that the try is the
// ticket's result, finished, its gate passed; the ticket's tries two, and the
// cost and minutes every run's, the gate judged again's among them. A shadow
// that waits, blocked on its declaration, is not finished while its real pull
// request is open, nor is the write at its round's runs a try; once its
// ticket is done it is finished, its last end its result. An answer kept on
// its record moves none of its skew.
func TestAContinuedShadowsViewTakesItsLastRunsEnd(t *testing.T) {
	svc := newTestService(t, "p")
	noResultOf(t, "000000000s01")
	waiting := mustCreate(t, svc, Ticket{Title: "a waiting shadow"})
	tk := mustCreate(t, svc, Ticket{Title: "a continued shadow"})
	shadow := func(id, on string, from, to int, gate string, cost float64, change func(r *RunRecord)) *RunRecord {
		return tallyRun(id, on, from, to, gate, cost, func(r *RunRecord) {
			r.Attempt, r.ShadowOf, r.Builder, r.InputsDigestEnd = AttemptShadow, "0b5c1c9e-6a53-4c5e-9a55-000000000r01", "web", digestA
			change(r)
		})
	}
	verified := strings.Repeat("b", 40)
	records := []*RunRecord{
		tallyRun("000000000r01", tk.ID, 0, 20, "passed", 1, func(r *RunRecord) { r.PRURL = "https://github.com/o/api/pull/40" }),
		tallyRun("000000000r02", waiting.ID, 0, 20, "passed", 1, func(r *RunRecord) { r.PRURL = "https://github.com/o/api/pull/41" }),
		shadow("000000000s01", tk.ID, 21, 25, "", 1, func(r *RunRecord) {
			r.Status, r.SessionEnd, r.Failure = StatusFailed, SessionServer, &RunFailure{Stage: "session", Reason: "the server ended it"}
		}),
		shadow("000000000s02", tk.ID, 26, 46, "", 2, func(r *RunRecord) {
			r.Status, r.SessionEnd, r.Outcome, r.VerifiedCommit, r.Pushed = StatusBlocked, SessionCap, "error_max_turns", verified, true
			r.Continuation = &ShadowContinuation{As: ContinueGateAgain, At: r.StartedAt.Add(time.Hour), By: "architect"}
		}),
		shadow("000000000s03", tk.ID, 50, 60, "passed", 0, func(r *RunRecord) {
			r.Status, r.SessionEnd, r.SessionID, r.Continues, r.VerifiedCommit, r.Pushed = StatusDone, "", "", "0b5c1c9e-6a53-4c5e-9a55-000000000s02", verified, true
		}),
		shadow("000000000s11", waiting.ID, 21, 41, "", 2, func(r *RunRecord) {
			r.Status, r.SessionEnd, r.Declared, r.VerifiedCommit, r.Pushed = StatusBlocked, SessionDeclared, "spec-question", verified, true
			r.ShadowOf = "0b5c1c9e-6a53-4c5e-9a55-000000000r02"
			r.Continuation = &ShadowContinuation{As: ContinueReady, At: r.StartedAt.Add(time.Hour), By: "architect", Answer: "the answer"}
		}),
		shadow("000000000s12", waiting.ID, 45, 45, "", 0, func(r *RunRecord) {
			r.Status, r.SessionEnd, r.ShadowOf, r.ShadowContinues = StatusBlocked, "", "0b5c1c9e-6a53-4c5e-9a55-000000000r02", "0b5c1c9e-6a53-4c5e-9a55-000000000s11"
		}),
	}
	for _, r := range records {
		if err := svc.Index.UpsertRun(r); err != nil {
			t.Fatal(err)
		}
	}
	rows := func() []string {
		t.Helper()
		got, err := svc.Index.db.Query(`SELECT run_id, coalesce(gate_passed, -1), finished, result, tries, tries_cost_usd, tries_minutes, skew FROM shadows ORDER BY run_id`)
		if err != nil {
			t.Fatal(err)
		}
		defer got.Close()
		var said []string
		for got.Next() {
			var run, skew string
			var gate, finished, result, tries int
			var cost, minutes float64
			if err := got.Scan(&run, &gate, &finished, &result, &tries, &cost, &minutes, &skew); err != nil {
				t.Fatal(err)
			}
			said = append(said, fmt.Sprintf("%s: gate %d, finished %d, result %d, of %d tries $%g, %g min, %s", run[len(run)-3:], gate, finished, result, tries, cost, minutes, skew))
		}
		return said
	}
	want := []string{
		"s01: gate -1, finished 0, result 0, of 2 tries $3, 34 min, no",
		"s02: gate 1, finished 1, result 1, of 2 tries $3, 34 min, no",
		"s03: gate 1, finished 1, result 0, of 2 tries $3, 34 min, no",
		"s11: gate -1, finished 0, result 1, of 1 tries $2, 20 min, no",
		"s12: gate -1, finished 0, result 0, of 1 tries $2, 20 min, no",
	}
	if got := rows(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the shadows' rows:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if _, err := svc.SetStatus(t.Context(), waiting.ID, StatusDone); err != nil {
		t.Fatal(err)
	}
	want[3] = "s11: gate -1, finished 1, result 1, of 1 tries $2, 20 min, no"
	want[4] = "s12: gate -1, finished 1, result 0, of 1 tries $2, 20 min, no"
	if got := rows(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the shadows' rows once its real pull request merged:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The shadows' view gives a shadow's result from its last effective end: a
// try capped and then judged again by a gate that passed reads the gate
// judged again's end, status done, its verdict, its behaviour lines, and its
// end's time, finished and the result; a try whose gate judged again is going
// reads going, not finished, the gate judged again no try; and a try that was
// a result followed by a try whose end is no result leaves the shadow with no
// result, never the earlier one. Each row carries its shadow's gate returns,
// every run's: the try failed at its gate on test, a return the mark planted
// gives, on both its shadow's rows, and none on the others'.
func TestAShadowsViewTakesItsLastEffectiveEnd(t *testing.T) {
	svc := newTestService(t, "p")
	noResultOf(t, "000000000t22")
	gateReturnOf(t, "000000000t21")
	verified := strings.Repeat("b", 40)
	var records []*RunRecord
	for i, title := range []string{"judged again", "judged again, going", "no result last"} {
		tk := mustCreate(t, svc, Ticket{Title: title})
		if _, err := svc.SetStatus(t.Context(), tk.ID, StatusDone); err != nil {
			t.Fatal(err)
		}
		realID := fmt.Sprintf("000000000q%02d", i)
		shadow := func(id string, from, to int, gate string, change func(r *RunRecord)) *RunRecord {
			return tallyRun(id, tk.ID, from, to, gate, 1, func(r *RunRecord) {
				r.Attempt, r.ShadowOf, r.Builder, r.InputsDigestEnd = AttemptShadow, "0b5c1c9e-6a53-4c5e-9a55-"+realID, "web", digestA
				change(r)
			})
		}
		capped := func(r *RunRecord) {
			r.Status, r.SessionEnd, r.Outcome, r.VerifiedCommit, r.Pushed = StatusBlocked, SessionCap, "error_max_turns", verified, true
			r.Continuation = &ShadowContinuation{As: ContinueGateAgain, At: r.StartedAt.Add(time.Hour), By: "architect"}
		}
		judged := func(status string, on int) func(r *RunRecord) {
			return func(r *RunRecord) {
				r.Status, r.SessionEnd, r.Continues, r.VerifiedCommit, r.Pushed = status, "", fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-000000000t%d1", on), verified, true
				r.BehaviourLines = lines(7)
				if status == StatusInProgress {
					r.EndedAt, r.Gate, r.BehaviourLines = nil, []GateResult{}, nil
				}
			}
		}
		records = append(records, tallyRun(realID, tk.ID, 0, 20, "passed", 1, func(r *RunRecord) { r.PRURL = fmt.Sprintf("https://github.com/o/api/pull/5%d", i) }))
		switch i {
		case 0:
			records = append(records, shadow("000000000t01", 21, 25, "", capped), shadow("000000000t02", 30, 60, "passed", judged(StatusDone, 0)))
		case 1:
			records = append(records, shadow("000000000t11", 21, 25, "", capped), shadow("000000000t12", 30, 0, "", judged(StatusInProgress, 1)))
		case 2:
			records = append(records,
				shadow("000000000t21", 21, 25, "failed", func(r *RunRecord) {
					r.Status, r.VerifiedCommit, r.Pushed, r.Failure = StatusFailed, verified, true, &RunFailure{Stage: "gate", Reason: "its own checks"}
				}),
				shadow("000000000t22", 30, 34, "", func(r *RunRecord) {
					r.Status, r.SessionEnd, r.Failure = StatusFailed, SessionServer, &RunFailure{Stage: "session", Reason: "the server ended it"}
				}))
		}
	}
	for _, r := range records {
		if err := svc.Index.UpsertRun(r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.Index.db.Query(`SELECT run_id, status, coalesce(gate_passed, -1), finished, result, tries, coalesce(behaviour_lines, -1), coalesce(ended_at, ''),
		tries_gate_returns, tries_returned_checks, tries_mends_named FROM shadows ORDER BY run_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	var said []string
	for got.Next() {
		var run, status, ended, returned string
		var gate, finished, result, tries, lines, returns, named int
		if err := got.Scan(&run, &status, &gate, &finished, &result, &tries, &lines, &ended, &returns, &returned, &named); err != nil {
			t.Fatal(err)
		}
		said = append(said, fmt.Sprintf("%s: %s, gate %d, finished %d, result %d, of %d tries, %d lines, ended %q, %d returns %s, named %d",
			run[len(run)-3:], status, gate, finished, result, tries, lines, ended, returns, returned, named))
	}
	want := []string{
		`t01: done, gate 1, finished 1, result 1, of 1 tries, 7 lines, ended "2026-10-30T10:00:00.000Z", 0 returns [], named 1`,
		`t02: done, gate 1, finished 1, result 0, of 1 tries, 7 lines, ended "2026-10-30T10:00:00.000Z", 0 returns [], named 1`,
		`t11: in_progress, gate -1, finished 0, result 1, of 1 tries, -1 lines, ended "", 0 returns [], named 1`,
		`t12: in_progress, gate -1, finished 0, result 0, of 1 tries, -1 lines, ended "", 0 returns [], named 1`,
		`t21: failed, gate 0, finished 1, result 0, of 2 tries, -1 lines, ended "2026-10-30T09:25:00.000Z", 1 returns [["test"]], named 1`,
		`t22: failed, gate -1, finished 1, result 0, of 2 tries, -1 lines, ended "2026-10-30T09:34:00.000Z", 1 returns [["test"]], named 1`,
	}
	if strings.Join(said, "\n") != strings.Join(want, "\n") {
		t.Errorf("the shadows' rows:\n%s\nwant\n%s", strings.Join(said, "\n"), strings.Join(want, "\n"))
	}
}

// A try's row in the shadows' view reads every value from the end it
// chooses: a try failed at its gate whose gate judged again is going reads
// that gate's, going, no verdict, never the failed gate's verdict kept from
// before; and a capped try, a later run that committed nothing on its commit,
// and the gate judged again that took the capped commit up, the capped try is
// the result with that gate's pass, the run passed over no try.
func TestAShadowsRowReadsEveryValueFromItsChosenEnd(t *testing.T) {
	svc := newTestService(t, "p")
	svc.Builders = []string{"b", "web"}
	noResultOf(t)
	verified := strings.Repeat("b", 40)
	var records []*RunRecord
	for i, title := range []string{"a gate judged again going after a failed gate", "a capped commit taken up after a run that committed nothing"} {
		tk := mustCreate(t, svc, Ticket{Title: title, Shadow: "web"})
		if _, err := svc.SetStatus(t.Context(), tk.ID, StatusDone); err != nil {
			t.Fatal(err)
		}
		realID := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-000000000w%d0", i)
		shadow := func(n, from, to int, gate string, change func(r *RunRecord)) *RunRecord {
			return tallyRun(fmt.Sprintf("000000000w%d%d", i, n), tk.ID, from, to, gate, 1, func(r *RunRecord) {
				r.Attempt, r.ShadowOf, r.Builder, r.InputsDigestEnd = AttemptShadow, realID, "web", digestA
				change(r)
			})
		}
		records = append(records, tallyRun(fmt.Sprintf("000000000w%d0", i), tk.ID, 0, 20, "passed", 1, nil))
		switch i {
		case 0:
			records = append(records,
				shadow(1, 21, 25, "failed", func(r *RunRecord) {
					r.Status, r.VerifiedCommit, r.Failure = StatusFailed, verified, &RunFailure{Stage: "gate", Reason: "a check timed out"}
				}),
				shadow(2, 30, 0, "", func(r *RunRecord) {
					r.Status, r.SessionEnd, r.Continues, r.VerifiedCommit, r.EndedAt, r.Gate = StatusInProgress, "", "0b5c1c9e-6a53-4c5e-9a55-000000000w01", verified, nil, []GateResult{}
				}))
		case 1:
			records = append(records,
				shadow(1, 21, 25, "", func(r *RunRecord) {
					r.Status, r.SessionEnd, r.Outcome, r.VerifiedCommit, r.Pushed = StatusBlocked, SessionCap, "error_max_turns", verified, true
				}),
				shadow(2, 26, 28, "", func(r *RunRecord) {
					r.Status, r.Failure, r.ShadowContinues, r.ContinuedCommit = StatusFailed, &RunFailure{Stage: "collect", Reason: "nothing new"}, "0b5c1c9e-6a53-4c5e-9a55-000000000w11", verified
				}),
				shadow(3, 30, 40, "passed", func(r *RunRecord) {
					r.Status, r.SessionEnd, r.Continues, r.ShadowContinues, r.VerifiedCommit, r.Pushed = StatusDone, "", "0b5c1c9e-6a53-4c5e-9a55-000000000w11", "0b5c1c9e-6a53-4c5e-9a55-000000000w12", verified, true
				}))
		}
	}
	for _, r := range records {
		if err := svc.Index.UpsertRun(r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.Index.db.Query(`SELECT run_id, status, coalesce(gate_passed, -1), finished, result, is_try, tries FROM shadows ORDER BY run_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	var said []string
	for got.Next() {
		var run, status string
		var gate, finished, result, try, tries int
		if err := got.Scan(&run, &status, &gate, &finished, &result, &try, &tries); err != nil {
			t.Fatal(err)
		}
		said = append(said, fmt.Sprintf("%s: %s, gate %d, finished %d, result %d, try %d of %d", run[len(run)-3:], status, gate, finished, result, try, tries))
	}
	want := []string{
		"w01: in_progress, gate -1, finished 0, result 1, try 1 of 1",
		"w02: in_progress, gate -1, finished 0, result 0, try 0 of 1",
		"w11: done, gate 1, finished 1, result 1, try 1 of 1",
		"w12: failed, gate -1, finished 1, result 0, try 0 of 1",
		"w13: done, gate 1, finished 1, result 0, try 0 of 1",
	}
	if strings.Join(said, "\n") != strings.Join(want, "\n") {
		t.Errorf("the shadows' rows:\n%s\nwant\n%s", strings.Join(said, "\n"), strings.Join(want, "\n"))
	}
}

// A ticket's shadow is read in its own project, by the Builder it is graded
// by: two Builders' tries after its mark moved, the one it names now the
// result and the other's kept with none; a ticket of the same ID and Builder
// in another project, whose real pull request merged, settles nothing here
// (RealPullSettled), hands no record here (MarkedShadows), and has its own
// result; and with the mark cleared by the Chief's veto, the Builder whose
// shadow ran last is graded (GradedShadows).
func TestAShadowIsReadInItsProjectByItsGradedBuilder(t *testing.T) {
	svc := newTestService(t, "p")
	svc.Builders = []string{"b", "web", "kit"}
	noResultOf(t)
	tk := mustCreate(t, svc, Ticket{Title: "a moved mark", Shadow: "kit"})
	realID := "0b5c1c9e-6a53-4c5e-9a55-000000000x00"
	shadow := func(id, builder, project string, from int) *RunRecord {
		return tallyRun(id, tk.ID, from, from+5, "", 1, func(r *RunRecord) {
			r.Attempt, r.ShadowOf, r.Builder, r.Project, r.InputsDigestEnd = AttemptShadow, realID, builder, project, digestA
			r.Status, r.SessionEnd, r.Declared = StatusBlocked, SessionDeclared, "cannot-complete"
		})
	}
	elsewhere := tallyRun("000000000x10", tk.ID, 0, 20, "passed", 1, func(r *RunRecord) { r.Project, r.MergedCommit = "q", strings.Repeat("f", 40) })
	records := []*RunRecord{
		tallyRun("000000000x00", tk.ID, 0, 20, "passed", 1, nil), elsewhere,
		shadow("000000000x01", "web", "p", 21), shadow("000000000x02", "kit", "p", 30), shadow("000000000x11", "kit", "q", 21),
	}
	for _, r := range records {
		if err := svc.Index.UpsertRun(r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.Index.db.Query(`SELECT run_id, project, result, marked, finished FROM shadows ORDER BY run_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	var said []string
	for got.Next() {
		var run, project string
		var result, marked, finished int
		if err := got.Scan(&run, &project, &result, &marked, &finished); err != nil {
			t.Fatal(err)
		}
		said = append(said, fmt.Sprintf("%s in %s: result %d, marked %d, finished %d", run[len(run)-3:], project, result, marked, finished))
	}
	want := []string{"x01 in p: result 0, marked 0, finished 0", "x02 in p: result 1, marked 1, finished 0", "x11 in q: result 1, marked 1, finished 1"}
	if strings.Join(said, "\n") != strings.Join(want, "\n") {
		t.Errorf("the shadows' rows:\n%s\nwant\n%s", strings.Join(said, "\n"), strings.Join(want, "\n"))
	}
	read, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if RealPullSettled(read, records) || len(MarkedShadows(read, records)) != 1 {
		t.Errorf("another project's records reached this one's: settled %v, marked %d", RealPullSettled(read, records), len(MarkedShadows(read, records)))
	}
	read.Shadow = ""
	if graded := GradedShadows(read, records); len(graded) != 1 || graded[0].Builder != "kit" || graded[0].Project != "p" {
		t.Errorf("the vetoed ticket's graded shadow: %+v", graded)
	}
}

// The shadows' view and RealPullSettled agree on whether a ticket's real pull
// request has settled: the ticket done; a real run's record naming its merge,
// a later real run after it; one failed at the review by the poll's close, a
// later real run after it; and none of those, where a failed shadow is not
// finished.
func TestTheViewAndTheRuleAgreeOnASettledPullRequest(t *testing.T) {
	svc := newTestService(t, "p")
	noResultOf(t)
	for i, row := range []struct {
		name    string
		done    bool
		settle  func(r *RunRecord)
		settled bool
	}{
		{"the ticket done", true, nil, true},
		{"a merge, a later real run after it", false, func(r *RunRecord) { r.MergedCommit = strings.Repeat("f", 40) }, true},
		{"a close, a later real run after it", false, func(r *RunRecord) {
			r.Status, r.Failure = StatusFailed, &RunFailure{Stage: StageReview, Reason: "closed without merging"}
		}, true},
		{"none", false, nil, false},
	} {
		tk := mustCreate(t, svc, Ticket{Title: row.name})
		if row.done {
			if _, err := svc.SetStatus(t.Context(), tk.ID, StatusDone); err != nil {
				t.Fatal(err)
			}
		}
		first := tallyRun(fmt.Sprintf("000000000u%d1", i), tk.ID, 0, 20, "passed", 1, func(r *RunRecord) {
			if row.settle != nil {
				row.settle(r)
			}
		})
		later := tallyRun(fmt.Sprintf("000000000u%d2", i), tk.ID, 30, 40, "passed", 1, func(r *RunRecord) { r.Attempt = AttemptAgain })
		shadow := tallyRun(fmt.Sprintf("000000000u%d3", i), tk.ID, 21, 25, "", 1, func(r *RunRecord) {
			r.Attempt, r.ShadowOf, r.Builder = AttemptShadow, first.RunID, "web"
			r.Status, r.SessionEnd, r.Declared = StatusBlocked, SessionDeclared, "cannot-complete"
		})
		for _, r := range []*RunRecord{first, later, shadow} {
			if err := svc.Index.UpsertRun(r); err != nil {
				t.Fatal(err)
			}
		}
		read, err := svc.Store.ReadTicket(tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		var finished bool
		if err := svc.Index.db.QueryRow(`SELECT finished FROM shadows WHERE run_id = ?`, shadow.RunID).Scan(&finished); err != nil {
			t.Fatal(err)
		}
		if rule := RealPullSettled(read, []*RunRecord{first, later, shadow}); rule != row.settled || finished != row.settled {
			t.Errorf("%s: the rule says %v, the view's finished %v; want %v", row.name, rule, finished, row.settled)
		}
	}
}
