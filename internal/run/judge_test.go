package run

import (
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The retry table marks a gate return each unattended run it judges again
// from its branch, with its failed checks' names in their order and none that
// passed: an unattended run failed at its gate, not interrupted, every failed
// check the work's to mend, its branch at origin, a gate judged again and a
// shadow so failed among them. A run started by hand so failed, which the
// table judges again from its branch all the same, is none; so are one whose
// branch did not reach origin, one beside a failed check of the Chief's or
// the machine's, one whose failed check names no mender, one interrupted at
// its gate, one the run's time limit stopped there, one failed there with no
// check failed, the gate's own error, which the table judges gate again, one
// failed at collect, one whose Builder declared it failed, and one that
// passed. A returned run is a result: the table calls none of them no result.
func TestTheRetryTableMarksEachUnattendedRunItJudgesAgainFromItsBranchAGateReturn(t *testing.T) {
	t.Parallel()
	failed := func(change func(r *ticket.RunRecord), checks ...ticket.GateResult) *ticket.RunRecord {
		r := &ticket.RunRecord{RunID: boundRun, Ticket: "ex-3f9a1c2", Attempt: ticket.AttemptFirst, Status: ticket.StatusFailed, Unattended: true, SessionEnd: ticket.SessionSuccess,
			Failure: &ticket.RunFailure{Stage: StageGate, Reason: "the gate failed"},
			BuilderPart: ticket.BuilderPart{Builder: "api", VerifiedCommit: strings.Repeat("a", 40), Pushed: true,
				Gate: append([]ticket.GateResult{{Check: "diff-size", Passed: true}}, checks...)}}
		if change != nil {
			change(r)
		}
		return r
	}
	work := func(check string) ticket.GateResult { return ticket.GateResult{Check: check, Mend: ticket.MendWork} }
	for _, c := range []struct {
		row  string
		rec  *ticket.RunRecord
		want []string
	}{
		{"its own checks, its branch at origin", failed(nil, work("test-tier-1"), ticket.GateResult{Check: "lint", Passed: true}, work("leak-scan")), []string{"test-tier-1", "leak-scan"}},
		{"a gate judged again on its own checks", failed(func(r *ticket.RunRecord) { r.SessionEnd, r.Continues = "", "0b5c1c9e-6a53-4c5e-9a55-000000000001" }, work("test")), []string{"test"}},
		{"a shadow on its own checks", failed(func(r *ticket.RunRecord) {
			r.Attempt, r.ShadowOf = ticket.AttemptShadow, "0b5c1c9e-6a53-4c5e-9a55-000000000001"
		}, work("lint")), []string{"lint"}},
		{"started by hand", failed(func(r *ticket.RunRecord) { r.Unattended = false }, work("test")), nil},
		{"its branch not at origin", failed(func(r *ticket.RunRecord) { r.Pushed = false }, work("test")), nil},
		{"beside a check of the Chief's", failed(nil, work("test"), ticket.GateResult{Check: "protected-tests", Mend: ticket.MendChief}), nil},
		{"beside a check of the machine's", failed(nil, work("test"), ticket.GateResult{Check: "boundary-test", Mend: ticket.MendMachine}), nil},
		{"a failed check that names no mender", failed(nil, ticket.GateResult{Check: "test"}), nil},
		{"interrupted at its gate", failed(func(r *ticket.RunRecord) { r.Failure.Cause = ticket.CauseInterrupt }, work("test")), nil},
		{"stopped at its gate by the run's time limit", failed(func(r *ticket.RunRecord) { r.Failure.Cause = ticket.CauseTimeLimit }, work("test")), nil},
		{"failed at its gate with no check failed, the gate's own error", failed(nil), nil},
		{"failed at collect", failed(func(r *ticket.RunRecord) { r.Failure.Stage = StageCollect }, work("test")), nil},
		{"declared failed by its Builder", failed(func(r *ticket.RunRecord) { r.SessionEnd, r.Declared = ticket.SessionDeclared, "cannot-complete" }, work("test")), nil},
		{"passed", failed(func(r *ticket.RunRecord) { r.Status, r.Failure = ticket.StatusInReview, nil }), nil},
	} {
		if got := GateReturn(c.rec); !slices.Equal(got, c.want) {
			t.Errorf("%s: marked %q; want %q", c.row, got, c.want)
		}
		if got := NoResult(c.rec); got != "" {
			t.Errorf("%s: no result %q, want a result", c.row, got)
		}
	}
	byHand := failed(func(r *ticket.RunRecord) { r.Unattended = false }, work("test"))
	if j := Judge(byHand); j.Verdict != VerdictFromBranch {
		t.Errorf("a run started by hand on its own checks is judged %q by the table, which asks nothing of who started it", j.Verdict)
	}
	if j := Judge(failed(nil)); j.Verdict != VerdictGateAgain {
		t.Errorf("a gate failure with no check failed is judged %q by the table, not gate again", j.Verdict)
	}
}

// A session its own time limit ended is the work's own end: the retry table
// waits on it whatever stage the failure after it names, saying so; the
// tally's retry mark reads it as a result, a real run's and a shadow's alike,
// where an interrupt at the same stage is none; and a blocked run's comment
// says it in its own words.
func TestTheSessionsOwnTimeLimitIsTheWorksOwnEnd(t *testing.T) {
	t.Parallel()
	failed := func(end, stage, cause, attempt string) *ticket.RunRecord {
		return &ticket.RunRecord{RunID: boundRun, Ticket: "ex-3f9a1c2", Attempt: attempt, Status: ticket.StatusFailed, SessionEnd: end,
			Failure: &ticket.RunFailure{Stage: stage, Reason: "x", Cause: cause}, BuilderPart: ticket.BuilderPart{Builder: "api", VerifiedCommit: strings.Repeat("a", 40)}}
	}
	for _, stage := range []string{StageSession, StageRun, StageCollect, StageScan, StageGate, StagePush, StagePR} {
		for _, attempt := range []string{ticket.AttemptFirst, ticket.AttemptShadow} {
			rec := failed(ticket.SessionOwnTimeLimit, stage, "", attempt)
			if j := Judge(rec); j.Verdict != VerdictWait || !j.Ended || !strings.HasPrefix(j.Why, "the session's own time limit stopped it") {
				t.Errorf("%s at %s: judged %+v", attempt, stage, j)
			}
			if got := NoResult(rec); got != "" {
				t.Errorf("%s at %s: no result %q, want a result", attempt, stage, got)
			}
		}
	}
	if got := NoResult(failed(ticket.SessionInterrupt, StageSession, ticket.CauseInterrupt, ticket.AttemptFirst)); got != ticket.NoResultAgain {
		t.Errorf("an interrupt at the session: no result %q, want %q", got, ticket.NoResultAgain)
	}
	blocked := &ticket.RunRecord{RunID: boundRun, Ticket: "ex-3f9a1c2", Status: ticket.StatusBlocked, SessionEnd: ticket.SessionOwnTimeLimit,
		BuilderPart: ticket.BuilderPart{Builder: "api", Branch: "agent/api/ex-3f9a1c2", VerifiedCommit: strings.Repeat("a", 40), Pushed: true}}
	if said := blockedComment(blocked, "host-a", ""); !strings.HasPrefix(said, "Run "+boundRun+" ended blocked on host-a: the session's own time limit passed. The branch ") {
		t.Errorf("the blocked comment: %q", said)
	}
}
