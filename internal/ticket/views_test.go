package ticket

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// tallyRun is a Builder's run record for the views' fixtures: of ticket tk,
// started at minute from and ended at minute to of 2026-10-30 (no end where to
// is 0), its gate passed or failed (no gate where gate is ""), at cost.
func tallyRun(id, tk string, from, to int, gate string, cost float64, change func(r *RunRecord)) *RunRecord {
	day := time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC)
	r := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-" + id, SchemaVersion: SchemaVersion, Project: "p", Ticket: tk,
		RunEntry: BuilderEntry("code", "claudecode", "claude-opus-5-5", "xhigh"), Attempt: AttemptFirst, Status: StatusInReview,
		StartedAt: day.Add(time.Duration(from) * time.Minute), CostUSD: cost, Machine: "host-a", Level: 3, Tier: 5,
		TicketVersion: 2, InputsDigest: digestA, SessionEnd: SessionSuccess,
		BuilderPart: BuilderPart{Builder: "api", Gate: []GateResult{}}}
	if to > 0 {
		end := day.Add(time.Duration(to) * time.Minute)
		r.EndedAt = &end
	}
	switch gate {
	case "passed":
		r.Gate = []GateResult{{Check: "diff-size", Passed: true}, {Check: "test", Passed: true}}
	case "failed":
		r.Gate = []GateResult{{Check: "diff-size", Passed: true}, {Check: "test", Passed: false, Mend: MendWork}}
	}
	if change != nil {
		change(r)
	}
	return r
}

// lines is n as a record's behaviour lines.
func lines(n int) *int { return &n }

// noResultOf plants a retry table that sends again the runs whose IDs end in
// one of ids, no result, and no other, and marks no run a gate return
// (gateReturnOf plants one that does), for the tests of the views and the
// export, which cannot import run: the views read whatever the planted table
// says. Run's own table read through them, a refused login among it, is
// tally's TestAResultIsJudgedByTheRetryTable.
func noResultOf(t *testing.T, ids ...string) {
	t.Helper()
	SetNoResult(func(r *RunRecord) string {
		if slices.ContainsFunc(ids, func(id string) bool { return strings.HasSuffix(r.RunID, id) }) {
			return NoResultAgain
		}
		return ""
	})
	SetGateReturn(func(*RunRecord) []string { return nil })
	t.Cleanup(func() { SetNoResult(nil); SetGateReturn(nil) })
}

// gateReturnOf plants a mark of the retry table's gate returns that marks the
// runs whose IDs end in one of ids, each with its failed checks' names, and
// no other. Run's own mark read through the views is tally's
// TestGateReturnsPerBuildPrintByCheck.
func gateReturnOf(t *testing.T, ids ...string) {
	t.Helper()
	SetGateReturn(func(r *RunRecord) []string {
		if !slices.ContainsFunc(ids, func(id string) bool { return strings.HasSuffix(r.RunID, id) }) {
			return nil
		}
		var failed []string
		for _, g := range r.Gate {
			if !g.Passed {
				failed = append(failed, g.Check)
			}
		}
		return failed
	})
	t.Cleanup(func() { SetGateReturn(nil) })
}

// fixtureNoResult are the views' fixture runs the retry table sends again:
// a first run the server ended, one the machine cut short at a restart, a
// shadow's try the server ended before its next try, and one with no next
// try yet.
var fixtureNoResult = []string{"000000000e01", "000000000g01", "000000000d04", "000000000d06"}

// tallyRecords are the views' fixture runs: pull request 7 of ex-1111111,
// a first run whose gate failed before the pull request was opened and a run
// again that opened it, merged at a head past the verified commit; pull request
// 8 of ex-2222222, closed by the poll, its gate passed at its first try; pull
// request 9 of ex-3333333, a swapped run, open; pull request 10 of
// ex-4444444, a first run the vendor ended and a run again whose gate passed,
// merged with no head written; pull request 11 of ex-5555555, a first run
// whose gate failed and a gate judged again that passed and opened it; pull
// request 12 of ex-6666666, a first run the machine cut short at a restart
// and a run again whose gate passed, open. And shadows: of a01, its inputs as
// its real run's though the studio's commit moved by other files; of b01, on
// a revised ticket, an Inputs file edited during it; of c01, still going,
// holding no input; of f01, tried twice, its first try the vendor's failure;
// and of e02, its one try the vendor's failure, its next not started.
func tallyRecords() []*RunRecord {
	pr := func(n int) string { return fmt.Sprintf("https://github.com/o/api/pull/%d", n) }
	shadow := func(id, tk, of string, from, to int, gate string, cost float64, change func(r *RunRecord)) *RunRecord {
		return tallyRun(id, tk, from, to, gate, cost, func(r *RunRecord) {
			r.Attempt, r.ShadowOf, r.Builder, r.Status, r.InputsDigestEnd = AttemptShadow, "0b5c1c9e-6a53-4c5e-9a55-"+of, "web", StatusDone, digestA
			change(r)
		})
	}
	return []*RunRecord{
		tallyRun("000000000a01", "ex-1111111", 0, 30, "failed", 1, func(r *RunRecord) {
			r.Status, r.Failure, r.StudioCommit = StatusFailed, &RunFailure{Stage: "gate", Reason: "the test failed"}, headA
			r.BehaviourLines = lines(30)
		}),
		tallyRun("000000000a02", "ex-1111111", 40, 70, "passed", 2, func(r *RunRecord) {
			r.Attempt, r.Status, r.PRURL, r.VerifiedCommit, r.MergedCommit, r.MergedHead = AttemptAgain, StatusDone, pr(7), headA, headB, headB
			r.PRLevel, r.BehaviourLines = 4, lines(50)
		}),
		tallyRun("000000000b01", "ex-2222222", 0, 20, "passed", 0.5, func(r *RunRecord) {
			r.Status, r.PRURL, r.Failure, r.Level = StatusFailed, pr(8), &RunFailure{Stage: "review", Reason: "the pull request was closed without merging"}, 2
		}),
		tallyRun("000000000c01", "ex-3333333", 0, 10, "passed", 0.25, func(r *RunRecord) { r.PRURL, r.Swapped = pr(9), true }),
		tallyRun("000000000e01", "ex-4444444", 0, 5, "", 0.5, func(r *RunRecord) {
			r.Status, r.SessionEnd, r.Failure = StatusFailed, SessionServer, &RunFailure{Stage: "session", Reason: "the server ended it"}
		}),
		tallyRun("000000000e02", "ex-4444444", 10, 30, "passed", 1, func(r *RunRecord) {
			r.Attempt, r.Status, r.PRURL, r.VerifiedCommit, r.MergedCommit, r.BehaviourLines = AttemptAgain, StatusDone, pr(10), headA, headB, lines(8)
		}),
		tallyRun("000000000f01", "ex-5555555", 0, 20, "failed", 1, func(r *RunRecord) {
			r.Status, r.VerifiedCommit, r.Failure = StatusFailed, headA, &RunFailure{Stage: "gate", Reason: "the diff is past the limit"}
		}),
		tallyRun("000000000f02", "ex-5555555", 30, 35, "passed", 0, func(r *RunRecord) {
			r.SessionEnd, r.Continues, r.VerifiedCommit, r.PRURL, r.BehaviourLines = "", "0b5c1c9e-6a53-4c5e-9a55-000000000f01", headA, pr(11), lines(6)
		}),
		tallyRun("000000000g01", "ex-6666666", 0, 5, "", 0.5, func(r *RunRecord) {
			r.Status, r.SessionEnd, r.Failure = StatusFailed, SessionInterrupt, &RunFailure{Stage: "session", Reason: "the daemon stopped", Cause: CauseInterrupt}
		}),
		tallyRun("000000000g02", "ex-6666666", 10, 30, "passed", 1, func(r *RunRecord) { r.Attempt, r.PRURL = AttemptAgain, pr(12) }),
		shadow("000000000d01", "ex-1111111", "000000000a01", 5, 25, "passed", 3, func(r *RunRecord) {
			r.StudioCommit, r.StudioCommitEnd, r.BehaviourLines = headB, headB, lines(12)
		}),
		shadow("000000000d02", "ex-2222222", "000000000b01", 6, 26, "failed", 4, func(r *RunRecord) {
			r.Status, r.Failure, r.TicketVersion, r.InputsDigestEnd = StatusFailed, &RunFailure{Stage: "gate", Reason: "r"}, 3, digestB
		}),
		shadow("000000000d03", "ex-3333333", "000000000c01", 7, 0, "", 0, func(r *RunRecord) {
			r.Status, r.TicketVersion, r.InputsDigest, r.InputsDigestEnd, r.SessionEnd = StatusInProgress, 0, "", "", ""
		}),
		shadow("000000000d04", "ex-5555555", "000000000f01", 8, 12, "", 1, func(r *RunRecord) {
			r.Status, r.SessionEnd, r.Failure = StatusFailed, SessionServer, &RunFailure{Stage: "session", Reason: "the server ended it"}
		}),
		shadow("000000000d05", "ex-5555555", "000000000f01", 13, 33, "passed", 2, func(r *RunRecord) { r.BehaviourLines = lines(7) }),
		shadow("000000000d06", "ex-4444444", "000000000e02", 31, 35, "", 0.5, func(r *RunRecord) {
			r.Status, r.SessionEnd, r.Failure = StatusFailed, SessionServer, &RunFailure{Stage: "session", Reason: "the server ended it"}
		}),
	}
}

// The index's views over the runs' JSON: a row for each pull request, built
// from its runs, and one for each shadow, never one for each run. A pull
// request's row: its entry, level, and tier its first run's, the run before it
// was opened among its runs, its first try failed, merged, its behaviour lines
// the merged run's and an earlier head's, its cost and minutes its runs'; a
// closed pull request's row closed and its first try passed, its behaviour
// lines and earlier head unknown; a swapped run's marked; a first run the
// retry table sends again as no result, the vendor's and the machine's, no
// first try, the run after it the first, its time and cost counted, a merge
// with no head written an earlier head unknown; a gate judged again after a
// failed gate no run in the count, its pass the first try's verdict, its time
// and cost counted. A shadow's row: its real run, its gate's verdict, whether
// it finished, whether the table sends it again, whether it is its ticket's
// result, its cost, time, and behaviour lines, its ticket's tries and their
// cost and time, and its skew: none as its real run though the studio's
// commit moved by other files, skewed by a revised ticket's version and an
// Inputs file edited during it, unknown for one holding no input; a shadow
// tried twice its try the table left the result, the try sent again no
// result, each counting both tries' cost and time; one still going its
// ticket's result; and a try sent again whose next try has not started no
// result, though it is its ticket's newest. The views read the table main
// plants (noResultOf here), its word in the shadows' no_result. Each view
// carries the gate returns the mark planted beside it gives (gateReturnOf
// here): the first run of pull request 7, failed at its gate on test, one
// return on test before its gate first passed, every failed check naming its
// mender; and the shadow of b01, its every run's. The tally reads them
// (tally's TestTheTallyCountsEachEntrysReadsAndResults).
func TestTheIndexViewsRowEachPullRequestAndShadow(t *testing.T) {
	svc := newTestService(t, "p")
	noResultOf(t, fixtureNoResult...)
	gateReturnOf(t, "000000000a01", "000000000d02")
	for _, r := range tallyRecords() {
		if err := svc.Index.UpsertRun(r); err != nil {
			t.Fatal(err)
		}
	}
	type pull struct {
		pr, runs, fixRounds, swapped, level int
		firstTry, behaviour, earlier        int64
		ticket, model, state                string
		cost, minutes                       float64
		returns, named                      int64
		returned, first                     string
	}
	rows, err := svc.Index.db.Query(`SELECT pr, ticket, model, level, runs, coalesce(fix_rounds, -1), coalesce(first_try, -1), state, coalesce(behaviour_lines, -1), coalesce(earlier_head, -1),
		cost_usd, minutes, swapped, gate_returns, returned_checks, mends_named, coalesce(returned_first, 'none') FROM pull_requests ORDER BY pr`)
	if err != nil {
		t.Fatal(err)
	}
	var got []pull
	for rows.Next() {
		var p pull
		if err := rows.Scan(&p.pr, &p.ticket, &p.model, &p.level, &p.runs, &p.fixRounds, &p.firstTry, &p.state, &p.behaviour, &p.earlier, &p.cost, &p.minutes, &p.swapped,
			&p.returns, &p.returned, &p.named, &p.first); err != nil {
			t.Fatal(err)
		}
		got = append(got, p)
	}
	rows.Close()
	want := []pull{
		{pr: 7, ticket: "ex-1111111", model: "claude-opus-5-5", level: 3, runs: 2, firstTry: 0, state: "merged", behaviour: 50, earlier: 1, cost: 3, minutes: 60, returns: 1, named: 1, returned: `[["test"]]`, first: `[["test"]]`},
		{pr: 8, ticket: "ex-2222222", model: "claude-opus-5-5", level: 2, runs: 1, firstTry: 1, state: "closed", behaviour: -1, earlier: -1, cost: 0.5, minutes: 20, named: 1, returned: `[]`, first: `[]`},
		{pr: 9, ticket: "ex-3333333", model: "claude-opus-5-5", level: 3, runs: 1, firstTry: 1, state: "open", behaviour: -1, earlier: -1, cost: 0.25, minutes: 10, swapped: 1, named: 1, returned: `[]`, first: `[]`},
		{pr: 10, ticket: "ex-4444444", model: "claude-opus-5-5", level: 3, runs: 2, firstTry: 1, state: "merged", behaviour: 8, earlier: -1, cost: 1.5, minutes: 25, named: 1, returned: `[]`, first: `[]`},
		{pr: 11, ticket: "ex-5555555", model: "claude-opus-5-5", level: 3, runs: 1, firstTry: 1, state: "open", behaviour: 6, earlier: -1, cost: 1, minutes: 25, named: 1, returned: `[]`, first: `[]`},
		{pr: 12, ticket: "ex-6666666", model: "claude-opus-5-5", level: 3, runs: 2, firstTry: 1, state: "open", behaviour: -1, earlier: -1, cost: 1.5, minutes: 25, named: 1, returned: `[]`, first: `[]`},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the pull requests' rows:\n%v\nwant\n%v", got, want)
	}

	shadows, err := svc.Index.db.Query(`SELECT run_id, real_run, coalesce(gate_passed, -1), finished, no_result, result, cost_usd, minutes, tries, tries_cost_usd, tries_minutes,
		coalesce(behaviour_lines, -1), skew, skewed_by, tries_gate_returns, tries_returned_checks, tries_mends_named FROM shadows ORDER BY run_id`)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for shadows.Next() {
		var run, real, none, skew, by, returned string
		var gate, finished, result, tries, behaviour, returns, named int
		var cost, minutes, triesCost, triesMinutes float64
		if err := shadows.Scan(&run, &real, &gate, &finished, &none, &result, &cost, &minutes, &tries, &triesCost, &triesMinutes, &behaviour, &skew, &by, &returns, &returned, &named); err != nil {
			t.Fatal(err)
		}
		said = append(said, fmt.Sprintf("%s of %s: gate %d, finished %d, no_result %q, result %d, $%g, %g min, of %d tries $%g, %g min, %d lines, %s %q, %d returns %s, named %d",
			run[len(run)-4:], real[len(real)-4:], gate, finished, none, result, cost, minutes, tries, triesCost, triesMinutes, behaviour, skew, by, returns, returned, named))
	}
	shadows.Close()
	wantShadows := []string{
		`0d01 of 0a01: gate 1, finished 1, no_result "", result 1, $3, 20 min, of 1 tries $3, 20 min, 12 lines, no "", 0 returns [], named 1`,
		`0d02 of 0b01: gate 0, finished 1, no_result "", result 1, $4, 20 min, of 1 tries $4, 20 min, -1 lines, skewed "ticket_version inputs_digest_end", 1 returns [["test"]], named 1`,
		`0d03 of 0c01: gate -1, finished 0, no_result "", result 1, $0, 0 min, of 1 tries $0, 0 min, -1 lines, unknown "", 0 returns [], named 1`,
		`0d04 of 0f01: gate -1, finished 0, no_result "again", result 0, $1, 4 min, of 2 tries $3, 24 min, -1 lines, no "", 0 returns [], named 1`,
		`0d05 of 0f01: gate 1, finished 1, no_result "", result 1, $2, 20 min, of 2 tries $3, 24 min, 7 lines, no "", 0 returns [], named 1`,
		`0d06 of 0e02: gate -1, finished 1, no_result "again", result 0, $0.5, 4 min, of 1 tries $0.5, 4 min, -1 lines, no "", 0 returns [], named 1`,
	}
	if strings.Join(said, "\n") != strings.Join(wantShadows, "\n") {
		t.Errorf("the shadows' rows:\n%s\nwant\n%s", strings.Join(said, "\n"), strings.Join(wantShadows, "\n"))
	}
	// With no table planted, each view refuses, and counts no run the daemon
	// tries again as a result; with the table and no mark of its gate returns,
	// each refuses too, and counts no returned run as none.
	SetNoResult(nil)
	for _, q := range []string{`SELECT sum(first_try) FROM pull_requests`, `SELECT sum(result) FROM shadows`} {
		var n sql.NullInt64
		if err := svc.Index.db.QueryRow(q).Scan(&n); err == nil || !strings.Contains(err.Error(), "no retry table planted") {
			t.Errorf("%s with no retry table planted: %v, %v", q, n, err)
		}
	}
	noResultOf(t, fixtureNoResult...)
	SetGateReturn(nil)
	for _, q := range []string{`SELECT sum(gate_returns) FROM pull_requests`, `SELECT sum(tries_gate_returns) FROM shadows`} {
		var n sql.NullInt64
		if err := svc.Index.db.QueryRow(q).Scan(&n); err == nil || !strings.Contains(err.Error(), "no mark of the retry table's gate returns planted") || !strings.Contains(err.Error(), "ticket.SetGateReturn") {
			t.Errorf("%s with no mark of the gate returns planted: %v, %v", q, n, err)
		}
	}
}

// A pull request's gate returns are its runs the planted mark makes so, every
// round's and a gate judged again's among them, and its returned_first the
// runs before its gate first passed, taken as its first try is: a return on
// a tier before a pass, its checks; a run's gate judged again whose mark goes
// with its verdict to the run it continues, its two checks in one return; a
// run that is no result passed over, and a later run that failed with no
// gate, which is no return, leaving none; a first try that passed, with a
// later round's return counted all the same, an empty list; a failed check
// that names no mender, its pull request's mends_named 0 and no return
// before its pass; and a return whose pull request's gate never passed, none.
func TestAPullRequestsGateReturnsAreItsMarkedRunsAndThoseBeforeItsFirstPass(t *testing.T) {
	noResultOf(t, "0000000kr001")
	gateReturnOf(t, "0000000ir001", "0000000jr002", "0000000kr002", "0000000mr002", "0000000or001")
	failedOn := func(checks ...GateResult) func(r *RunRecord) {
		return func(r *RunRecord) {
			r.Status, r.Failure, r.VerifiedCommit, r.Pushed, r.Unattended = StatusFailed, &RunFailure{Stage: "gate", Reason: "r"}, headA, true, true
			r.Gate = append([]GateResult{{Check: "diff-size", Passed: true}}, checks...)
		}
	}
	work := func(check string) GateResult { return GateResult{Check: check, Mend: MendWork} }
	again := func(of string, change func(r *RunRecord)) func(r *RunRecord) {
		return func(r *RunRecord) {
			change(r)
			r.SessionEnd, r.Continues = "", "0b5c1c9e-6a53-4c5e-9a55-"+of
		}
	}
	runs := []*RunRecord{
		tallyRun("0000000ir001", "ex-1111111", 0, 5, "", 1, failedOn(work("test-tier-1"))),
		tallyRun("0000000ir002", "ex-1111111", 10, 15, "passed", 1, func(r *RunRecord) { r.Attempt, r.PRURL = AttemptRound, prURL(31) }),
		tallyRun("0000000jr001", "ex-2222222", 0, 5, "", 1, failedOn(GateResult{Check: "boundary-test", Mend: MendMachine})),
		tallyRun("0000000jr002", "ex-2222222", 10, 15, "", 1, again("0000000jr001", failedOn(work("leak-scan"), work("test")))),
		tallyRun("0000000jr003", "ex-2222222", 20, 25, "passed", 1, func(r *RunRecord) { r.Attempt, r.PRURL = AttemptRound, prURL(32) }),
		tallyRun("0000000kr001", "ex-3333333", 0, 5, "", 1, func(r *RunRecord) {
			r.Status, r.SessionEnd, r.Failure = StatusFailed, SessionServer, &RunFailure{Stage: "session", Reason: "the server ended it"}
		}),
		tallyRun("0000000kr002", "ex-3333333", 10, 15, "", 1, failedOn(work("test-tier-2"))),
		tallyRun("0000000kr003", "ex-3333333", 20, 25, "", 1, func(r *RunRecord) {
			r.Attempt, r.Status, r.SessionEnd, r.Declared, r.Failure = AttemptRound, StatusFailed, SessionDeclared, "cannot-complete", &RunFailure{Stage: "session", Reason: "declared"}
		}),
		tallyRun("0000000kr004", "ex-3333333", 30, 35, "passed", 1, func(r *RunRecord) { r.Attempt, r.PRURL = AttemptRound, prURL(33) }),
		tallyRun("0000000mr001", "ex-4444444", 0, 5, "passed", 1, func(r *RunRecord) { r.PRURL = prURL(34) }),
		tallyRun("0000000mr002", "ex-4444444", 10, 15, "", 1, func(r *RunRecord) {
			failedOn(work("lint"))(r)
			r.Attempt, r.Round, r.PRURL = AttemptRound, 2, prURL(34)
		}),
		tallyRun("0000000mr003", "ex-4444444", 20, 25, "passed", 1, func(r *RunRecord) { r.Attempt, r.Round, r.PRURL = AttemptRound, 3, prURL(34) }),
		tallyRun("0000000nr001", "ex-5555555", 0, 5, "", 1, failedOn(GateResult{Check: "test"})),
		tallyRun("0000000nr002", "ex-5555555", 10, 15, "passed", 1, func(r *RunRecord) { r.Attempt, r.PRURL = AttemptRound, prURL(35) }),
		tallyRun("0000000or001", "ex-6666666", 0, 5, "", 1, failedOn(work("test-tier-1"))),
		tallyRun("0000000or002", "ex-6666666", 10, 15, "", 1, func(r *RunRecord) { r.Attempt, r.PRURL = AttemptRound, prURL(36) }),
	}
	got := pullRows(t, runs, `pr, coalesce(first_try, 'none'), gate_returns, returned_checks, mends_named, coalesce(returned_first, 'none')`)
	want := []string{
		`31 0 1 [["test-tier-1"]] 1 [["test-tier-1"]]`,
		`32 0 1 [["leak-scan","test"]] 1 [["leak-scan","test"]]`,
		`33 0 1 [["test-tier-2"]] 1 none`,
		`34 1 1 [["lint"]] 1 []`,
		`35 0 0 [] 0 none`,
		`36 0 1 [["test-tier-1"]] 1 none`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("the pull requests' gate returns:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A write in place of a claim started no session: it is no try of its pull
// request, and neither fails nor passes its gate. Three returns on a further
// tier, the write at the runs of the round, and a pass leave the three returns
// before the first pass; the same with a return on lint among them leave the
// three, lint's listed; a vendor's failure, the hold for the Chief's approval,
// and a pass leave a first try that passed; a return, a write on the pull
// request a person settled, closed by the poll after or not, and a pass leave
// the return alone; and a vendor's failure, then a write on the pull request
// a person merged, which the poll merged after, leave no try at all.
func TestAWriteInPlaceOfAClaimIsNoTryOfItsPullRequest(t *testing.T) {
	noResultOf(t, "00000003w001", "00000006w001")
	gateReturnOf(t, "00000001w001", "00000001w002", "00000001w003", "00000002w001", "00000002w002", "00000002w003", "00000004w001", "00000005w001", "00000007w001")
	returned := func(check string) func(r *RunRecord) {
		return func(r *RunRecord) {
			r.Status, r.Failure, r.VerifiedCommit, r.Pushed, r.Unattended = StatusFailed, &RunFailure{Stage: "gate", Reason: "r"}, headA, true, true
			r.Gate = []GateResult{{Check: "diff-size", Passed: true}, {Check: check, Mend: MendWork}}
		}
	}
	atLimit := func(r *RunRecord) {
		r.Attempt, r.Status, r.SessionEnd, r.Branch, r.BaseCommit, r.ContinuedCommit = AttemptRound, StatusBlocked, "", "saasy/ex", headA, headA
	}
	held := func(r *RunRecord) { r.Status, r.SessionEnd = StatusBlocked, "" }
	settled := func(of string, pr int, closed bool) func(r *RunRecord) {
		return func(r *RunRecord) {
			r.Attempt, r.SessionEnd, r.Continues, r.Branch, r.BaseCommit, r.ContinuedCommit, r.PRURL = AttemptRound, "", "0b5c1c9e-6a53-4c5e-9a55-"+of, "saasy/ex", headA, headA, prURL(pr)
			if closed {
				r.Status, r.Failure = StatusFailed, &RunFailure{Stage: StageReview, Reason: "the pull request was closed without merging"}
			}
		}
	}
	passed := func(pr int) func(r *RunRecord) {
		return func(r *RunRecord) { r.Attempt, r.PRURL = AttemptRound, prURL(pr) }
	}
	var runs []*RunRecord
	for _, c := range []struct {
		n      int
		before []func(r *RunRecord)
	}{
		{1, []func(r *RunRecord){returned("test-tier-1"), returned("test-tier-1"), returned("test-tier-1"), atLimit}},
		{2, []func(r *RunRecord){returned("test-tier-1"), returned("lint"), returned("test-tier-1"), atLimit}},
		{3, []func(r *RunRecord){func(r *RunRecord) {
			r.Status, r.SessionEnd, r.Failure = StatusFailed, SessionServer, &RunFailure{Stage: "session", Reason: "the server ended it"}
		}, held}},
		{4, []func(r *RunRecord){returned("test-tier-2"), settled("00000004w001", 44, true)}},
		{5, []func(r *RunRecord){returned("test-tier-2"), settled("00000005w001", 45, false)}},
		{7, []func(r *RunRecord){returned("test-tier-2"), func(r *RunRecord) {
			settled("00000007w001", 47, true)(r)
			r.Continues = "" // the write at the runs of the round, closed since
		}}},
	} {
		tk := "ex-" + strings.Repeat(fmt.Sprint(c.n), 7)
		for i, change := range c.before {
			runs = append(runs, tallyRun(fmt.Sprintf("0000000%dw%03d", c.n, i+1), tk, 10*i, 10*i+5, "", 1, change))
		}
		runs = append(runs, tallyRun(fmt.Sprintf("0000000%dw%03d", c.n, len(c.before)+1), tk, 10*len(c.before), 10*len(c.before)+5, "passed", 1, passed(40+c.n)))
	}
	runs = append(runs,
		tallyRun("00000006w001", "ex-6666666", 0, 5, "", 1, func(r *RunRecord) {
			r.Status, r.SessionEnd, r.Failure = StatusFailed, SessionServer, &RunFailure{Stage: "session", Reason: "the server ended it"}
		}),
		tallyRun("00000006w002", "ex-6666666", 10, 15, "", 1, func(r *RunRecord) {
			settled("00000006w001", 46, false)(r)
			r.Status, r.MergedCommit, r.MergedHead = StatusDone, headB, headA
		}))
	got := pullRows(t, runs, `pr, coalesce(first_try, 'none'), gate_returns, coalesce(returned_first, 'none')`)
	want := []string{
		`41 0 3 [["test-tier-1"],["test-tier-1"],["test-tier-1"]]`,
		`42 0 3 [["test-tier-1"],["lint"],["test-tier-1"]]`,
		`43 1 0 []`,
		`44 0 1 [["test-tier-2"]]`,
		`45 0 1 [["test-tier-2"]]`,
		`46 none 0 none`,
		`47 0 1 [["test-tier-2"]]`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("the pull requests' tries around a write in place of a claim:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The views are made with the index's tables and dropped with them at a
// version change, an old index's view of another shape among them, and the
// index is rebuilt from the records into them.
func TestTheViewsAreMadeAndDroppedWithTheIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE runs (run_id TEXT PRIMARY KEY, json TEXT); CREATE VIEW pull_requests AS SELECT run_id AS old FROM runs; PRAGMA user_version = 4`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	ix, err := OpenIndex(path)
	if err != nil {
		t.Fatalf("an index of version 4 with a view: %v", err)
	}
	defer ix.Close()
	var views string
	if err := ix.db.QueryRow(`SELECT group_concat(name, ' ') FROM (SELECT name FROM sqlite_master WHERE type = 'view' ORDER BY name)`).Scan(&views); err != nil || views != "pull_requests shadows" {
		t.Errorf("the views made with the index: %q, %v", views, err)
	}
	svc := newTestService(t, "p")
	svc.Index.Close()
	svc.Index = ix
	noResultOf(t, fixtureNoResult...)
	for _, r := range tallyRecords() {
		if err := svc.Store.WriteRun(r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ix.Rebuild("p", "h", svc.Store); err != nil {
		t.Fatal(err)
	}
	var pulls, shadows int
	if err := ix.db.QueryRow(`SELECT (SELECT count(*) FROM pull_requests), (SELECT count(*) FROM shadows)`).Scan(&pulls, &shadows); err != nil || pulls != 6 || shadows != 6 {
		t.Errorf("the views over the rebuilt index: %d pull requests, %d shadows, %v", pulls, shadows, err)
	}
}

// The index keeps each run record's written version beside the record it reads
// at SchemaVersion, and a pull request's fix rounds are its highest round less
// its lowest where every run of it was written at RoundsVersion or later, none
// where any was written before. A first run's gate-again, which names round 1
// and the run it continues, is no run in the count, and a round's limit
// record, which names none, is a run of the pull request after it.
func TestFixRoundsCountOnlyPullRequestsWrittenAtVersion6(t *testing.T) {
	svc := newTestService(t, "p")
	noResultOf(t)
	const run = "0b5c1c9e-6a53-4c5e-9a55-"
	pr := func(n int) string { return fmt.Sprintf("https://github.com/o/api/pull/%d", n) }
	at := func(id, tk string, from, round int, pull string, change func(r *RunRecord)) *RunRecord {
		return tallyRun(id, tk, from, from+5, "passed", 1, func(r *RunRecord) {
			r.Round, r.PRURL = round, pull
			if change != nil {
				change(r)
			}
		})
	}
	asRound := func(continues string) func(r *RunRecord) {
		return func(r *RunRecord) { r.Attempt, r.Continues = AttemptRound, run+continues }
	}
	old := at("000000000i01", "ex-8888888", 0, 0, pr(22), nil)
	for _, r := range []*RunRecord{
		at("000000000h01", "ex-7777777", 0, 1, pr(21), nil),
		at("000000000h02", "ex-7777777", 10, 1, pr(21), func(r *RunRecord) { r.Continues, r.VerifiedCommit, r.SessionEnd = run+"000000000h01", headA, "" }),
		at("000000000h03", "ex-7777777", 20, 2, pr(21), asRound("000000000h01")),
		at("000000000h04", "ex-7777777", 30, 3, "", func(r *RunRecord) { r.Attempt, r.Status, r.SessionEnd = AttemptRound, StatusBlocked, "" }),
		at("000000000h05", "ex-7777777", 40, 3, pr(21), asRound("000000000h03")),
		old,
		at("000000000i02", "ex-8888888", 20, 2, pr(22), asRound("000000000i01")),
	} {
		if err := svc.Store.WriteRun(r); err != nil {
			t.Fatal(err)
		}
	}
	path := svc.Store.RunPath(old.RunID)
	raw := strings.Replace(string(mustRead(t, path)), fmt.Sprintf(`"schema_version": %d`, SchemaVersion), `"schema_version": 5`, 1)
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if invalid, err := svc.Index.Rebuild("p", "h", svc.Store); err != nil || len(invalid) != 0 {
		t.Fatalf("the rebuild: %v, %v", invalid, err)
	}
	var written, read int
	if err := svc.Index.db.QueryRow(`SELECT written, json_extract(json, '$.schema_version') FROM runs WHERE run_id = ?`, old.RunID).Scan(&written, &read); err != nil || written != 5 || read != SchemaVersion {
		t.Errorf("the version 5 record in the index: written at %d, read at %d, %v", written, read, err)
	}
	rows, err := svc.Index.db.Query(`SELECT pr, runs, coalesce(fix_rounds, -1) FROM pull_requests ORDER BY pr`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var pull, runs, fix int
		if err := rows.Scan(&pull, &runs, &fix); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%d: %d runs, %d fix rounds", pull, runs, fix))
	}
	if want := []string{"21: 4 runs, 2 fix rounds", "22: 2 runs, -1 fix rounds"}; !slices.Equal(got, want) {
		t.Errorf("the pull requests: %q, want %q", got, want)
	}
}

// pullRows indexes runs and returns the pull_requests view's rows, by pr, each
// the columns of cols, a SELECT list, printed with %v and joined by spaces.
func pullRows(t *testing.T, runs []*RunRecord, cols string) []string {
	t.Helper()
	svc := newTestService(t, "p")
	for _, r := range runs {
		if err := svc.Index.UpsertRun(r); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := svc.Index.db.Query(`SELECT ` + cols + ` FROM pull_requests ORDER BY pr`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		values := make([]any, len(names))
		for i := range values {
			values[i] = new(any)
		}
		if err := rows.Scan(values...); err != nil {
			t.Fatal(err)
		}
		var fields []string
		for _, v := range values {
			if s, ok := (*v.(*any)).([]byte); ok {
				fields = append(fields, string(s))
				continue
			}
			fields = append(fields, fmt.Sprint(*v.(*any)))
		}
		got = append(got, strings.Join(fields, " "))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

// prURL is pull request n of the views' fixtures.
func prURL(n int) string { return fmt.Sprintf("https://github.com/o/api/pull/%d", n) }

// A pull request's runs: of one ticket's five runs in order, the first naming
// none, the second #1, the third none, the fourth #2, the fifth none, #1 holds
// the first two and #2 the next two, its cost and minutes theirs alone, and
// the fifth is in neither. A ticket none of whose runs names a pull request
// gives no row. A pull request is rowed under its first run's model, though a
// later run is on another. It is closed where its last run, a gate-again,
// failed at the review, and open where its first run failed at the review and
// its later run did not.
func TestAPullRequestHoldsTheRunsBeforeItAndIsClosedByItsLastRun(t *testing.T) {
	noResultOf(t)
	review := &RunFailure{Stage: "review", Reason: "the pull request was closed without merging"}
	runs := []*RunRecord{
		tallyRun("00000001r001", "ex-1111111", 0, 5, "passed", 1, nil),
		tallyRun("00000001r002", "ex-1111111", 10, 15, "passed", 2, func(r *RunRecord) { r.PRURL = prURL(1) }),
		tallyRun("00000001r003", "ex-1111111", 20, 25, "passed", 4, nil),
		tallyRun("00000001r004", "ex-1111111", 30, 35, "passed", 8, func(r *RunRecord) { r.PRURL = prURL(2) }),
		tallyRun("00000001r005", "ex-1111111", 40, 45, "passed", 16, nil),
		tallyRun("00000002r001", "ex-2222222", 0, 5, "passed", 1, nil),
		tallyRun("00000002r002", "ex-2222222", 10, 15, "failed", 1, nil),
		tallyRun("00000003r001", "ex-3333333", 0, 5, "failed", 1, nil),
		tallyRun("00000003r002", "ex-3333333", 10, 15, "passed", 1, func(r *RunRecord) {
			r.PRURL, r.Model = prURL(3), "claude-sonnet-5-5"
		}),
		tallyRun("00000004r001", "ex-4444444", 0, 5, "passed", 1, func(r *RunRecord) { r.PRURL, r.VerifiedCommit = prURL(4), headA }),
		tallyRun("00000004r002", "ex-4444444", 10, 15, "passed", 1, func(r *RunRecord) {
			r.PRURL, r.VerifiedCommit, r.Continues, r.SessionEnd = prURL(4), headA, "0b5c1c9e-6a53-4c5e-9a55-00000004r001", ""
			r.Status, r.Failure = StatusFailed, review
		}),
		tallyRun("00000005r001", "ex-5555555", 0, 5, "passed", 1, func(r *RunRecord) { r.PRURL, r.Status, r.Failure = prURL(5), StatusFailed, review }),
		tallyRun("00000005r002", "ex-5555555", 10, 15, "passed", 1, func(r *RunRecord) { r.PRURL = prURL(5) }),
	}
	got := pullRows(t, runs, `pr, ticket, runs, cost_usd, minutes, model, state`)
	want := []string{
		"1 ex-1111111 2 3 10 claude-opus-5-5 open",
		"2 ex-1111111 2 12 10 claude-opus-5-5 open",
		"3 ex-3333333 2 2 10 claude-opus-5-5 open",
		"4 ex-4444444 1 2 10 claude-opus-5-5 closed",
		"5 ex-5555555 2 2 10 claude-opus-5-5 open",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the pull requests' rows:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A pull request every run of which the retry table sends again has no first
// try, and still has its row, merged.
func TestAPullRequestOfRunsAllSentAgainHasNoFirstTry(t *testing.T) {
	noResultOf(t, "00000006r001", "00000006r002")
	runs := []*RunRecord{
		tallyRun("00000006r001", "ex-6666666", 0, 5, "passed", 1, func(r *RunRecord) { r.PRURL = prURL(6) }),
		tallyRun("00000006r002", "ex-6666666", 10, 15, "passed", 1, func(r *RunRecord) {
			r.PRURL, r.VerifiedCommit, r.MergedCommit = prURL(6), headA, headB
		}),
		tallyRun("00000007r001", "ex-7777777", 0, 5, "passed", 1, func(r *RunRecord) { r.PRURL = prURL(7) }),
	}
	got := pullRows(t, runs, `pr, state, coalesce(first_try, 'none')`)
	if want := []string{"6 merged none", "7 open 1"}; !slices.Equal(got, want) {
		t.Errorf("the pull requests' rows: %q, want %q", got, want)
	}
}

// versionRe is the schema version a run record's file names.
var versionRe = regexp.MustCompile(`"schema_version": [0-9]+`)

// A pull request whose run files hold the literal schema version 6 counts its
// fix rounds, its highest round less its lowest; one with a run file at 5 has
// none. The version is written into each file here as the number it is, not
// read from the binary's.
func TestFixRoundsCountWhereEveryRunFileHoldsVersion6(t *testing.T) {
	svc := newTestService(t, "p")
	noResultOf(t)
	at := func(id, tk string, from, round int, pull string) *RunRecord {
		return tallyRun(id, tk, from, from+5, "passed", 1, func(r *RunRecord) { r.Round, r.PRURL = round, pull })
	}
	runs := []*RunRecord{
		at("00000008r001", "ex-8888888", 0, 1, prURL(8)),
		at("00000008r002", "ex-8888888", 10, 3, prURL(8)),
		at("00000009r001", "ex-9999999", 0, 1, prURL(9)),
		at("00000009r002", "ex-9999999", 10, 3, prURL(9)),
	}
	for i, r := range runs {
		if err := svc.Store.WriteRun(r); err != nil {
			t.Fatal(err)
		}
		version := `"schema_version": 6`
		if i == 3 {
			version = `"schema_version": 5`
		}
		path := svc.Store.RunPath(r.RunID)
		if err := os.WriteFile(path, versionRe.ReplaceAll(mustRead(t, path), []byte(version)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if invalid, err := svc.Index.Rebuild("p", "h", svc.Store); err != nil || len(invalid) != 0 {
		t.Fatalf("the rebuild: %v, %v", invalid, err)
	}
	var got []string
	rows, err := svc.Index.db.Query(`SELECT pr, coalesce(fix_rounds, 'none') FROM pull_requests ORDER BY pr`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var pr int
		var fix string
		if err := rows.Scan(&pr, &fix); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%d %s", pr, fix))
	}
	if want := []string{"8 2", "9 none"}; !slices.Equal(got, want) {
		t.Errorf("the pull requests' fix rounds: %q, want %q", got, want)
	}
}

// A pull request's behaviour lines: a merged one's are its merged run's, 10,
// though a later run holds 99; an unmerged one's its last run's, 7 after 5;
// and an unmerged one whose last run holds none has none, no count, though an
// earlier run held 5.
func TestBehaviourLinesAreTheMergedRunsElseTheLastRuns(t *testing.T) {
	noResultOf(t)
	with := func(id, tk string, from int, pull string, n *int, merged bool) *RunRecord {
		return tallyRun(id, tk, from, from+5, "passed", 1, func(r *RunRecord) {
			r.PRURL, r.BehaviourLines = pull, n
			if merged {
				r.VerifiedCommit, r.MergedCommit = headA, headB
			}
		})
	}
	runs := []*RunRecord{
		with("0000000ar001", "ex-aaaaaaa", 0, prURL(10), lines(10), true),
		with("0000000ar002", "ex-aaaaaaa", 10, prURL(10), lines(99), false),
		with("0000000br001", "ex-bbbbbbb", 0, prURL(11), lines(5), false),
		with("0000000br002", "ex-bbbbbbb", 10, prURL(11), lines(7), false),
		with("0000000cr001", "ex-ccccccc", 0, prURL(12), lines(5), false),
		with("0000000cr002", "ex-ccccccc", 10, prURL(12), nil, false),
	}
	got := pullRows(t, runs, `pr, state, coalesce(behaviour_lines, 'none'), behaviour_lines IS NULL`)
	if want := []string{"10 merged 10 0", "11 open 7 0", "12 open none 1"}; !slices.Equal(got, want) {
		t.Errorf("the pull requests' behaviour lines: %q, want %q", got, want)
	}
}

// A pull request's cost holds its gate-again's, $0.75 of it, and its minutes
// its ended runs' spans alone: a run with no end adds none.
func TestAGateAgainsCostIsItsPullRequestsAndARunWithNoEndAddsNoMinutes(t *testing.T) {
	noResultOf(t)
	runs := []*RunRecord{
		tallyRun("0000000dr001", "ex-ddddddd", 0, 10, "failed", 1, func(r *RunRecord) {
			r.PRURL, r.VerifiedCommit, r.Status, r.Failure = prURL(13), headA, StatusFailed, &RunFailure{Stage: "gate", Reason: "the test failed"}
		}),
		tallyRun("0000000dr002", "ex-ddddddd", 15, 20, "passed", 0.75, func(r *RunRecord) {
			r.PRURL, r.VerifiedCommit, r.Continues, r.SessionEnd = prURL(13), headA, "0b5c1c9e-6a53-4c5e-9a55-0000000dr001", ""
		}),
		tallyRun("0000000dr003", "ex-ddddddd", 30, 0, "", 0.5, func(r *RunRecord) { r.PRURL, r.Status = prURL(13), StatusInProgress }),
	}
	got := pullRows(t, runs, `pr, runs, cost_usd, minutes`)
	if want := []string{"13 2 2.25 15"}; !slices.Equal(got, want) {
		t.Errorf("the pull request's cost and minutes: %q, want %q", got, want)
	}
}
