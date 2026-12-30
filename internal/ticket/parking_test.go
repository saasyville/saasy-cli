package ticket

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// pastApproval is a round that waits for an approval where the ticket is
// blocked.
const pastApproval = config.DefaultRoundsBeforeApproval + 1

func TestATaskIsParkedByHandExactlyWhereParkingSaysNow(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	want := map[string]ParkingWait{
		StatusBacklog: ParkedOrClosed, StatusReady: ParkNow, StatusClaimed: ParkAfterRun, StatusInProgress: ParkAfterRun, StatusVerifying: ParkAfterRun,
		StatusInReview: ParkAfterPull, StatusChangesRequested: ParkAfterPull, StatusBlocked: ParkNow, StatusDone: ParkedOrClosed, StatusFailed: ParkNow,
	}
	for _, status := range StatusesFor(TypeTask) {
		for _, rounds := range []int{1, pastApproval} {
			first, ok := want[status]
			if !ok {
				t.Errorf("no row for %s", status)
			}
			if status == StatusBlocked && rounds == pastApproval {
				first = ParkAfterApproval
			}
			tk := mustCreate(t, svc, Ticket{Status: status, Rounds: rounds})
			got := tk.Parking(svc.threshold(tk.To))
			if got != first {
				t.Errorf("%s at round %d: before its parking comes %s, want %s", status, rounds, got, first)
			}
			if _, err := svc.SetStatus(t.Context(), tk.ID, StatusBacklog); (err == nil) != (got == ParkNow) {
				t.Errorf("%s at round %d, before whose parking comes %s, parked: %v", status, rounds, got, err)
			}
		}
	}
}

var (
	movesTo   = regexp.MustCompile("`saasy ticket update \\S+ --status (\\w+)`")
	approving = regexp.MustCompile("`saasy ticket approve \\S+`")
)

// The way on of a task that its lane or its pull request keeps from a change
// says first what comes first at the task's status, and names no command that
// the task would be refused as it stands.
func TestAKeptTasksWayOnNamesNoCommandThatItsStatusRefuses(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	svc.Repository = func(_ context.Context, builder string) (string, error) { return "github.com/org/" + builder, nil }
	open := mustCreate(t, svc, Ticket{Title: "not done"})
	const pull = "https://github.com/org/b/pull/7"
	const (
		dependency = "a dependency"
		builder    = "another repository's Builder"
	)
	seen := 0
	for _, c := range []struct {
		status string
		rounds int
		lane   bool
		pull   string
		asks   string
		first  string
	}{
		{StatusReady, 1, true, "", dependency, "park the ticket first"},
		{StatusClaimed, 1, true, "", dependency, "wait for the ticket's run to end"},
		{StatusInProgress, 1, true, "", dependency, "wait for the ticket's run to end"},
		{StatusVerifying, 1, true, pull, dependency, "wait for the ticket's run to end"},
		{StatusInReview, 1, true, pull, dependency, "settle the ticket's pull request first"},
		{StatusChangesRequested, 1, true, pull, dependency, "settle the ticket's pull request first"},
		{StatusInReview, 1, true, "", dependency, "it has no pull request open, so move it to failed"},
		{StatusChangesRequested, 1, true, "", dependency, "it has no pull request open, so move it to failed"},
		{StatusBlocked, 1, true, pull, dependency, "park the ticket first"},
		{StatusBlocked, pastApproval, true, pull, dependency, "settle the ticket's pull request first"},
		{StatusBlocked, pastApproval, true, "", dependency, "close it"},
		{StatusFailed, 1, true, pull, dependency, "park the ticket first"},

		{StatusReady, 1, true, "", builder, "park it"},
		{StatusReady, 1, true, pull, builder, "close its pull request, then put the ticket in review"},
		{StatusReady, 1, false, pull, builder, "close its pull request, then put the ticket in review"},
		{StatusClaimed, 1, true, "", builder, "wait for its run to end"},
		{StatusInProgress, 1, true, pull, builder, "wait for its run to end"},
		{StatusVerifying, 1, true, pull, builder, "wait for its run to end"},
		{StatusInReview, 1, true, pull, builder, "close its pull request and let the daemon record that"},
		{StatusInReview, 1, false, pull, builder, "close its pull request and let the daemon record that"},
		{StatusInReview, 1, true, "", builder, "it has no pull request open, so move it to failed"},
		{StatusChangesRequested, 1, true, pull, builder, "close its pull request and let the daemon record that"},
		{StatusBlocked, 1, true, "", builder, "park it"},
		{StatusBlocked, 1, true, pull, builder, "close its pull request, let the daemon record that, then park it"},
		{StatusBlocked, 1, false, pull, builder, "file the work anew"},
		{StatusBlocked, pastApproval, true, pull, builder, "close its pull request and let the daemon record that"},
		{StatusBlocked, pastApproval, false, pull, builder, "close its pull request and let the daemon record that"},
		{StatusBlocked, pastApproval, true, "", builder, "close it"},
		{StatusFailed, 1, true, "", builder, "park it"},
		{StatusFailed, 1, true, pull, builder, "close its pull request, let the daemon record that, then park it"},
		{StatusFailed, 1, false, pull, builder, "close its pull request, then put the ticket in review"},
		{StatusBacklog, 1, false, pull, builder, "file the work anew"},
		{StatusDone, 1, false, pull, builder, "file the work anew"},
	} {
		tk := mustCreate(t, svc, Ticket{Status: c.status, Rounds: c.rounds, HoldsLane: c.lane})
		rec := laneRecord(svc, laneRun, tk)
		rec.Status, rec.PRURL = StatusInReview, c.pull
		must(t, svc.WriteRun(t.Context(), rec))
		was, err := svc.As(config.ActorSaasy, laneRun).Comment(t.Context(), tk.ID, "the run's word")
		must(t, err)
		if c.asks == dependency {
			err = svc.waitsForNone(was, was, []string{open.ID})
		} else {
			to := *was
			to.To = "c"
			err = svc.leavesRepository(t.Context(), &to, was)
		}
		name := c.status + ", given " + c.asks
		if err == nil {
			t.Errorf("%s, its lane %v, its pull request %q: not refused", name, c.lane, c.pull)
			continue
		}
		hint := cli.ValuesOf(err).Hint
		if !strings.HasPrefix(hint, c.first) {
			t.Errorf("%s, its lane %v, its pull request %q: the way on is %q, want %q first", name, c.lane, c.pull, hint, c.first)
		}
		if parks := strings.Contains(hint, "park"); parks && was.Parking(svc.threshold("b")) != ParkNow {
			t.Errorf("%s names a parking that is refused: %q", name, hint)
		}
		for _, m := range movesTo.FindAllStringSubmatch(hint, -1) {
			seen++
			x := *was
			if err := svc.moveByHand(&x, m[1]); err != nil {
				t.Errorf("%s names a move to %s, which is refused: %v", name, m[1], err)
			}
		}
		if approving.MatchString(hint) != was.WaitsForApproval(svc.threshold("b")) {
			t.Errorf("%s, waiting for an approval %v: %q", name, was.WaitsForApproval(svc.threshold("b")), hint)
		}
		// An approval sends the ticket back at once, so its hint says that a
		// round starts.
		if at := approving.FindStringIndex(hint); at != nil && !strings.HasPrefix(hint[at[1]:], "), which starts the round") {
			t.Errorf("%s names an approval and not the round it starts: %q", name, hint)
		}
	}
	if seen == 0 {
		t.Error("no way on named a move, so nothing was shown")
	}
}

// In a clone's branch the task is readdressed already, so its way on there never
// says to do it again: the daemon judges the branch again by itself.
func TestAWayOnFromTheTakeAsksForNoSecondReaddressing(t *testing.T) {
	t.Parallel()
	const pull = "https://github.com/org/b/pull/7"
	for _, parking := range []ParkingWait{ParkNow, ParkAfterRun, ParkAfterPull, ParkAfterApproval} {
		for _, lane := range []bool{true, false} {
			for _, open := range []string{pull, ""} {
				if !lane && open == "" {
					continue // nothing keeps it
				}
				tk := validTicket()
				tk.Status, tk.HoldsLane = StatusFailed, lane
				way, asked := tk.letsGo(parking, open, byTake), tk.letsGo(parking, open, byCommand)
				if strings.Contains(way, "readdress") || strings.Contains(way, "the daemon then judges the branch again by itself") != strings.Contains(asked, "then readdress it") {
					t.Errorf("%s, its lane %v, its pull request %q: from the take %q, by a command %q", parking, lane, open, way, asked)
				}
			}
		}
	}
}

// A dependency refused where the ticket's pull request matters and cannot be
// told says both: why it is refused, and what to mend to be told the way on.
func TestARefusedDependencySaysWhereItsWayOnCannotBeTold(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	open := mustCreate(t, svc, Ticket{Title: "not done"})
	tk := mustCreate(t, svc, Ticket{Status: StatusInReview, HoldsLane: true})
	tk, err := svc.As(config.ActorSaasy, laneRun2).Comment(t.Context(), tk.ID, "the run's word")
	must(t, err)
	err = svc.waitsForNone(tk, tk, []string{open.ID})
	if err == nil {
		t.Fatal("a dependency that is not done was taken")
	}
	if v := cli.ValuesOf(err); v.Code != CodePullUnreadable || !strings.Contains(v.Message, "holds a repo Builder lane, and ticket "+open.ID) || !strings.Contains(v.Hint, "mend") {
		t.Errorf("the refusal's values: %+v", v)
	}
}

// Where one command moves a task and asks for what the task is kept from, the
// refusal writes neither, so its way on starts where the records have the task
// and not where the command would have left it.
func TestAKeptTasksWayOnStartsWhereTheRecordsHaveIt(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	svc.Repository = func(_ context.Context, builder string) (string, error) { return "github.com/org/" + builder, nil }
	open := mustCreate(t, svc, Ticket{Title: "not done"})
	was := mustCreate(t, svc, Ticket{Status: StatusInReview, HoldsLane: true})
	moved := *was
	must(t, svc.moveByHand(&moved, StatusFailed))
	moved.To = "c"
	for what, err := range map[string]error{"a dependency": svc.waitsForNone(&moved, was, []string{open.ID}), "another repository's Builder": svc.leavesRepository(t.Context(), &moved, was)} {
		if err == nil || strings.Contains(cli.ValuesOf(err).Hint, "park") {
			t.Errorf("in review, moved to failed and given %s in one command: %v", what, err)
		}
	}
}
