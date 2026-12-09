package run

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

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
