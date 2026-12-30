package run

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// A gate-again's refusal of a capped run's commit not verified again from
// origin names the way on by its cause: the repository busy, kept as its type
// so that the command exits BusyExit, its own words naming the way on;
// origin's branch moved, the words of the gate-again's check of origin; the
// branch deleted since, the words of a branch origin no longer holds; the
// commit refused by the collect's checks, a person's ready; and any other
// failure, the gate-again started again. No way is said beside another's,
// and a secret in the cause is said by its name.
func TestAGateAgainNotVerifiedAgainNamesTheWayOnByItsCause(t *testing.T) {
	t.Parallel()
	const id = "ex-0123abc"
	capped := &ticket.RunRecord{RunID: boundRun, VerifiedCommit: strings.Repeat("a", 40)}
	anew := "Return the ticket with `saasy ticket update " + id + " --status ready`, which continues its branch with a new session"
	secrets := Secrets{GitHub: testGitHub}.held()
	cases := []struct {
		name string
		err  error
		way  string
		busy bool
	}{
		{"the lock held past its wait", &RepositoryBusyError{errors.New("the daemon's checkout of repository api is being moved by another run on this machine. Start the run again once that one has made its clone")}, "Start the run again once that one has made its clone", true},
		{"origin's branch moved", fmt.Errorf("refusing to verify it again: %w", vcs.ErrMovedAtOrigin), movedAtOrigin, false},
		{"origin's branch deleted", fmt.Errorf("refusing to verify it again: %w", vcs.ErrGoneFromOrigin), "the branch was deleted on the code host since, a person's act", false},
		{"a check of the collect", fmt.Errorf("a commit does not carry the ticket trailer: %w", vcs.ErrNotVerifiedAgain), anew, false},
		{"the host's credential", errors.New("the code host gave no credential, answering " + testGitHub), "Nothing was moved: start it again with `saasy run " + id + " --gate-again`", false},
	}
	for _, c := range cases {
		err := notVerifiedAgain(c.err, capped, id, "", anew, secrets)
		var busy *RepositoryBusyError
		if !strings.Contains(err.Error(), "the commit run "+boundRun+" verified, aaaaaaaaaa, is not verified again from origin") || !strings.Contains(err.Error(), c.way) ||
			errors.As(err, &busy) != c.busy || strings.Contains(err.Error(), testGitHub) {
			t.Errorf("%s: %v", c.name, err)
		}
		for _, other := range cases {
			if other.way != c.way && strings.Contains(err.Error(), other.way) {
				t.Errorf("%s says the way on of %s too: %v", c.name, other.name, err)
			}
		}
		var exit *cli.Exit
		if errors.As(refusal(err), &exit) != c.busy || c.busy && exit.Code != BusyExit {
			t.Errorf("%s: the command's error %v", c.name, refusal(err))
		}
	}
}

// A gate-again takes up a run blocked at its session's own time limit, its
// commit verified and pushed, as one capped at its budget, CapEnds naming the
// end; and refuses one recorded stopped, saying that names a stop for breaking
// the run's rules, or, in a record written before, the session's own time
// limit too, with the way on.
func TestAGateAgainTakesUpASessionsOwnTimeLimitAndRefusesAStop(t *testing.T) {
	t.Parallel()
	const id = "ex-0123abc"
	blocked := func(end, outcome string) *ticket.RunRecord {
		return &ticket.RunRecord{RunID: boundRun, Ticket: id, Status: ticket.StatusBlocked, SessionEnd: end, Outcome: outcome,
			BuilderPart: ticket.BuilderPart{Builder: "api", VerifiedCommit: strings.Repeat("a", 40), Pushed: true}}
	}
	for _, rec := range []*ticket.RunRecord{blocked(ticket.SessionOwnTimeLimit, ""), blocked(ticket.SessionCap, "error_max_budget_usd")} {
		if !CapEnded(rec) || blockedRefused(rec, id) != "" {
			t.Errorf("%s: taken up %v, refused %q", sessionEnded(rec), CapEnded(rec), blockedRefused(rec, id))
		}
	}
	if !strings.Contains(CapEnds(), "its own time limit") {
		t.Errorf("the ends a gate-again takes up: %q", CapEnds())
	}
	stopped := blocked(ticket.SessionStopped, "")
	why := blockedRefused(stopped, id)
	if CapEnded(stopped) || !strings.Contains(why, "ended blocked when its session was stopped for breaking the run's rules, or, in a record written before a session's own time limit was recorded apart as session_time_limit, at its own time limit too, and a gate-again takes up a blocked run only where it ended "+CapEnds()) ||
		!strings.HasSuffix(why, "`saasy ticket update "+id+" --status ready` continues the branch with a new session") {
		t.Errorf("a stop: taken up %v, refused %q", CapEnded(stopped), why)
	}
}

// The ticket package's hand move out of blocked names the ends a gate-again
// takes up in the run package's words (CapEnds), its copy of them held to
// them here.
func TestTheHandMoveOutOfBlockedSaysTheEndsAGateAgainTakesUp(t *testing.T) {
	t.Parallel()
	tk := &ticket.Ticket{ID: "ex-0123abc", Type: ticket.TypeTask, Status: ticket.StatusBlocked}
	if err := tk.SetStatusByHand(ticket.StatusFailed); err == nil || !strings.Contains(err.Error(), "one whose run ended "+CapEnds()+", a fourth: `saasy run ex-0123abc --gate-again`") {
		t.Errorf("the hand move out of blocked: %v", err)
	}
}
