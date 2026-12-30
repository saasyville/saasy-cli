package ticket

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

const (
	laneRun  = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f01"
	laneRun2 = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f02"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func laneRecord(svc *Service, run string, t *Ticket) *RunRecord {
	return &RunRecord{RunID: run, Ticket: t.ID, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(), BuilderPart: BuilderPart{Builder: t.To}}
}

// holdsOnFile is ticket id as its file holds it, and holds the file to the status,
// the lane, and the gate-again owed.
func holdsOnFile(t *testing.T, svc *Service, id, status string, lane bool, owed string) *Ticket {
	t.Helper()
	got, err := svc.Store.ReadTicket(id)
	must(t, err)
	if got.Status != status || got.HoldsLane != lane || got.GateAgainOwed != owed {
		t.Errorf("the ticket is %s, holds a lane %v, is owed %q; want %s, %v, %q", got.Status, got.HoldsLane, got.GateAgainOwed, status, lane, owed)
	}
	return got
}

// A version 7 ticket is read as holding a lane by its status, and at ready by
// whether a run sent it back, and as owed no gate-again; a note is read with
// neither, and version 7's schema refuses both fields.
func TestAVersion7TicketIsReadAsHoldingTheLaneItsStatusSays(t *testing.T) {
	t.Parallel()
	v7 := func(x Ticket) []byte {
		x.HoldsLane, x.GateAgainOwed = false, ""
		return []byte(versionRe.ReplaceAllString(string(encoded(t, x)), `"schema_version": 7`))
	}
	holds := map[string]bool{
		StatusBacklog: false, StatusReady: false, StatusClaimed: true, StatusInProgress: true, StatusVerifying: true, StatusInReview: true,
		StatusChangesRequested: true, StatusBlocked: true, StatusDone: false, StatusFailed: true,
	}
	for _, status := range StatusesFor(TypeTask) {
		want, ok := holds[status]
		if !ok {
			t.Errorf("no row for %s", status)
		}
		x := validTicket()
		x.Status = status
		if got, err := ValidateTicketJSON(v7(x)); err != nil || got.HoldsLane != want || got.GateAgainOwed != "" || got.SchemaVersion != SchemaVersion {
			t.Errorf("at %s: %+v, %v; want a lane held %v", status, got, err, want)
		}
	}
	back := validTicket()
	back.ReturnedBy = laneRun
	if got, err := ValidateTicketJSON(v7(back)); err != nil || !got.HoldsLane {
		t.Errorf("ready, sent back by a run: %+v, %v", got, err)
	}
	note := validTicket()
	note.Type, note.Status = TypeNote, StatusOpen
	if got, err := ValidateTicketJSON(v7(note)); err != nil || got.HoldsLane {
		t.Errorf("a note: %+v, %v", got, err)
	}
	for _, field := range []string{`"holds_lane": true`, `"gate_again_owed": "` + laneRun + `"`} {
		x := validTicket()
		x.Status = StatusFailed
		raw := strings.Replace(string(v7(x)), `"id":`, field+`, "id":`, 1)
		if _, err := ValidateTicketJSON([]byte(raw)); err == nil || !strings.Contains(err.Error(), "schema") {
			t.Errorf("a version 7 ticket holding %s: %v", field, err)
		}
		if _, err := ValidateTicketJSON([]byte(versionRe.ReplaceAllString(raw, `"schema_version": 8`))); err != nil {
			t.Errorf("the control, a version 8 ticket holding %s: %v", field, err)
		}
	}
}

// A record that says what its status has ended is refused, and so is either
// field on a note.
func TestALaneOrADebtThatTheStatusEndsIsRefused(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*Ticket){
		"a done task's lane":      func(x *Ticket) { x.Status, x.HoldsLane = StatusDone, true },
		"a parked task's lane":    func(x *Ticket) { x.Status, x.HoldsLane = StatusBacklog, true },
		"a ready task's debt":     func(x *Ticket) { x.GateAgainOwed = laneRun },
		"a note's lane":           func(x *Ticket) { x.Type, x.Status, x.HoldsLane = TypeNote, StatusOpen, true },
		"a verifying task's debt": func(x *Ticket) { x.Status, x.GateAgainOwed = StatusVerifying, laneRun },
	} {
		x := validTicket()
		x.Normalize()
		set(&x)
		raw, err := Encode(&x)
		must(t, err)
		if _, err := ValidateTicketJSON(raw); x.Validate() == nil || err == nil || strings.Contains(err.Error(), "schema") {
			t.Errorf("%s was taken, or its shape refused: %v", name, err)
		}
	}
}

// A task takes a lane in its claim's own write, a new run's, a round's, and a
// gate-again's, and holds it wherever its runs and a person take it, until a
// close or a parking lets go of it in that move's write. A claim by hand takes
// none.
func TestATaskHoldsItsLaneFromItsClaimUntilItIsClosedOrParked(t *testing.T) {
	t.Parallel()
	for _, end := range []string{StatusDone, StatusBacklog} {
		svc := newTestService(t, "p")
		tk := mustCreate(t, svc, Ticket{Title: "held"})
		own := svc.As(config.ActorSaasy, laneRun)
		rec := laneRecord(svc, laneRun, tk)
		holdsOnFile(t, svc, tk.ID, StatusReady, false, "")
		_, err := own.ClaimRun(t.Context(), tk.ID, 2, 3, rec)
		must(t, err)
		if got := holdsOnFile(t, svc, tk.ID, StatusClaimed, true, ""); got.Version != tk.Version+1 {
			t.Errorf("the lane was not written with the claim: version %d", got.Version)
		}
		move := func(from, to string) {
			t.Helper()
			rec.Failure = nil
			if to == StatusFailed {
				rec.Failure = &RunFailure{Stage: "gate", Reason: "r"}
			}
			_, err := own.Transition(t.Context(), tk.ID, []string{from}, to, "at "+to, rec)
			must(t, err)
			holdsOnFile(t, svc, tk.ID, to, true, "")
		}
		move(StatusClaimed, StatusInProgress)
		move(StatusInProgress, StatusVerifying)
		move(StatusVerifying, StatusInReview)
		move(StatusInReview, StatusFailed)
		_, _, err = own.Retry(t.Context(), tk.ID, "gate", "r", StatusReady)
		must(t, err)
		holdsOnFile(t, svc, tk.ID, StatusReady, true, "")
		for _, to := range []string{StatusFailed, StatusReady, StatusInReview, StatusFailed, end} {
			_, err := svc.SetStatus(t.Context(), tk.ID, to)
			must(t, err)
			holdsOnFile(t, svc, tk.ID, to, to != end, "")
		}
	}

	svc := newTestService(t, "p")
	round := mustCreate(t, svc, Ticket{Title: "a round", Status: StatusChangesRequested, Rounds: 2})
	_, err := svc.As(config.ActorSaasy, laneRun).ClaimRound(t.Context(), round.ID, []string{StatusChangesRequested}, config.DefaultLimits, 2, 2, "", "", laneRecord(svc, laneRun, round))
	must(t, err)
	holdsOnFile(t, svc, round.ID, StatusClaimed, true, "")
	again := mustCreate(t, svc, Ticket{Title: "a gate-again", Status: StatusFailed})
	_, err = svc.As(config.ActorSaasy, laneRun2).Transition(t.Context(), again.ID, []string{StatusFailed}, StatusVerifying, "", laneRecord(svc, laneRun2, again))
	must(t, err)
	holdsOnFile(t, svc, again.ID, StatusVerifying, true, "")
	marked := mustCreate(t, svc, Ticket{Title: "claimed by a person, with no run"})
	_, err = svc.Claim(t.Context(), marked.ID)
	must(t, err)
	holdsOnFile(t, svc, marked.ID, StatusClaimed, false, "")
}

// The three writes a run makes in its claim's place take no lane, and leave
// one that is held.
func TestTheWritesInAClaimsPlaceTakeNoLane(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		tk    Ticket
		to    string
		write func(own *Service, tk *Ticket, rec *RunRecord) error
	}{
		"the wait for an approval": {Ticket{Rounds: 3}, StatusBlocked, func(own *Service, tk *Ticket, rec *RunRecord) error {
			_, err := own.HoldForApproval(t.Context(), tk.ID, []string{StatusReady}, 2, "", rec)
			return err
		}},
		"the limit on the round's runs": {Ticket{Rounds: 1, RoundRuns: 3}, StatusBlocked, func(own *Service, tk *Ticket, rec *RunRecord) error {
			_, err := own.BlockAtLimit(t.Context(), tk.ID, []string{StatusReady}, 3, "", rec)
			return err
		}},
		"the settled pull request": {Ticket{Rounds: 1, ReturnedBy: laneRun}, StatusInReview, func(own *Service, tk *Ticket, rec *RunRecord) error {
			if _, err := own.As(config.ActorSaasy, laneRun).Comment(t.Context(), tk.ID, "the run's word"); err != nil {
				return err
			}
			rec.Continues = laneRun
			_, err := own.SettleAtClaim(t.Context(), tk.ID, "", rec)
			return err
		}},
	} {
		for _, held := range []bool{false, true} {
			svc := newTestService(t, "p")
			c.tk.Title, c.tk.HoldsLane = name, held
			tk := mustCreate(t, svc, c.tk)
			if err := c.write(svc.As(config.ActorSaasy, laneRun2), tk, laneRecord(svc, laneRun2, tk)); err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			holdsOnFile(t, svc, tk.ID, c.to, held, "")
		}
	}
}

// failedOn is a task that run laneRun left failed, holding its lane.
func failedOn(t *testing.T, svc *Service) *Ticket {
	t.Helper()
	tk := mustCreate(t, svc, Ticket{Title: "judged", Status: StatusFailed, HoldsLane: true})
	rec := laneRecord(svc, laneRun, tk)
	rec.Status, rec.Failure = StatusFailed, &RunFailure{Stage: "gate", Reason: "r"}
	must(t, svc.WriteRun(t.Context(), rec))
	got, err := svc.As(config.ActorSaasy, laneRun).Comment(t.Context(), tk.ID, "Run failed at gate.")
	must(t, err)
	return got
}

// A gate-again is owed by the write that counts its retry, comment and all,
// and by no retry that returns the ticket or counts nothing; and every move
// out of failed ends it, the gate-again's own claim among them.
func TestAGateAgainIsOwedFromItsRetryUntilTheTicketLeavesFailed(t *testing.T) {
	t.Parallel()
	here := func(*Ticket) string { return "another Builder's" }
	for _, to := range []string{StatusVerifying, StatusReady, StatusBacklog, StatusDone, StatusInReview} {
		svc := newTestService(t, "p")
		tk := failedOn(t, svc)
		if _, retried, err := svc.As(config.ActorSaasy, laneRun).RetryGate(t.Context(), tk.ID, "gate", "r", "b", here); err != nil || !retried {
			t.Fatal(retried, err)
		}
		owed := holdsOnFile(t, svc, tk.ID, StatusFailed, true, laneRun)
		if owed.Retries != 1 || owed.Version != tk.Version+1 || !strings.Contains(owed.Comments[len(owed.Comments)-1].Text, "a gate-again is owed") {
			t.Errorf("the debt was not written with the retry: %+v", owed)
		}
		var err error
		if to == StatusVerifying {
			_, err = svc.As(config.ActorSaasy, laneRun2).Transition(t.Context(), tk.ID, []string{StatusFailed}, to, "", laneRecord(svc, laneRun2, tk))
		} else {
			_, err = svc.SetStatus(t.Context(), tk.ID, to)
		}
		must(t, err)
		holdsOnFile(t, svc, tk.ID, to, to != StatusDone && to != StatusBacklog, "")
	}
	svc := newTestService(t, "p")
	tk := failedOn(t, svc)
	if _, retried, err := svc.As(config.ActorSaasy, laneRun).RetryGate(t.Context(), tk.ID, "gate", "r", "c", here); err != nil || retried {
		t.Fatal(retried, err)
	}
	holdsOnFile(t, svc, tk.ID, StatusFailed, true, "")
}

// A gate-again owed ends unmade in one write with the comment that says why,
// and only for the run it is owed of and the ticket as its caller judged it.
func TestAGateAgainEndsUnmadeInOneWriteWithItsComment(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := failedOn(t, svc)
	own := svc.As(config.ActorSaasy, laneRun)
	owed, _, err := own.RetryGate(t.Context(), tk.ID, "gate", "r", "b", nil)
	must(t, err)
	var refused *RetryRefusedError
	machine := svc.As(config.ActorSaasy, "")
	if _, err := machine.SettleGateAgain(t.Context(), tk.ID, laneRun, owed.Version-1, "not made"); !errors.As(err, &refused) {
		t.Errorf("of a ticket that changed: %v", err)
	}
	if _, err := machine.SettleGateAgain(t.Context(), tk.ID, laneRun2, owed.Version, "not made"); !errors.As(err, &refused) {
		t.Errorf("of another run: %v", err)
	}
	if got := holdsOnFile(t, svc, tk.ID, StatusFailed, true, laneRun); got.Version != owed.Version {
		t.Errorf("a refused settling wrote version %d over %d", got.Version, owed.Version)
	}
	_, err = machine.SettleGateAgain(t.Context(), tk.ID, laneRun, owed.Version, "not made: its Builder is not registered")
	must(t, err)
	got := holdsOnFile(t, svc, tk.ID, StatusFailed, true, "")
	if last := got.Comments[len(got.Comments)-1]; got.Version != owed.Version+1 || last.Text != "not made: its Builder is not registered" || last.Run != "" || last.Author != config.ActorSaasy {
		t.Errorf("the settled ticket: %+v", got)
	}
}

// A merge moves its ticket to done from every status with no run going, and
// from none while one goes, and lets go of its lane in that write.
func TestAMergeMovesATicketToDoneWhereverNoRunGoes(t *testing.T) {
	t.Parallel()
	for _, from := range StatusesFor(TypeTask) {
		svc := newTestService(t, "p")
		tk := mustCreate(t, svc, Ticket{Title: "at " + from, Status: from, HoldsLane: !ends(fieldLane, from)})
		_, err := svc.As(config.ActorSaasy, laneRun).Transition(t.Context(), tk.ID, []string{from}, StatusDone, "merged", laneRecord(svc, laneRun, tk))
		switch from {
		case StatusInReview, StatusChangesRequested, StatusBlocked, StatusFailed, StatusReady:
			if err != nil {
				t.Errorf("from %s: %v", from, err)
			}
			holdsOnFile(t, svc, tk.ID, StatusDone, false, "")
		default:
			if err == nil {
				t.Errorf("a merge moved a ticket at %s", from)
			}
		}
	}
}

// A task that holds a lane, or whose pull request is open, is not readdressed
// to another repository's Builder; one that holds neither is, and so is any
// inside its repository, and one whose Builder the charter has dropped; none is
// whose latest run's record does not read.
func TestALaneAndAnOpenPullRequestKeepATaskOnItsRepository(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	on := map[string]string{"b": "github.com/org/one", "beside": "github.com/org/one", "c": "github.com/org/two"}
	svc.Repository = func(_ context.Context, builder string) (string, error) { return on[builder], nil }
	const pull = "https://github.com/org/one/pull/7"
	for _, c := range []struct {
		name     string
		lane     bool
		pull     string
		settled  bool
		from, to string
		want     string
	}{
		{"a lane", true, "", false, "b", "c", "it holds a repo Builder lane"},
		{"an open pull request and no lane", false, pull, false, "b", "c", pull + " is open"},
		{"a merged pull request", false, pull, true, "b", "c", ""},
		{"neither", false, "", false, "b", "c", ""},
		{"a lane, inside the repository", true, pull, false, "b", "beside", ""},
		{"a lane, from a Builder that is registered no more", true, "", false, "gone", "c", ""},
		{"a lane, to a Builder that is not registered", true, "", false, "b", "gone", "it holds a repo Builder lane"},
	} {
		tk := mustCreate(t, svc, Ticket{Title: c.name, Status: StatusFailed, HoldsLane: c.lane})
		rec := laneRecord(svc, laneRun, tk)
		rec.Status, rec.PRURL = StatusInReview, c.pull
		if c.settled {
			rec.Status, rec.MergedCommit = StatusDone, strings.Repeat("a", 40)
		}
		must(t, svc.WriteRun(t.Context(), rec))
		tk, err := svc.As(config.ActorSaasy, laneRun).Comment(t.Context(), tk.ID, "the run's word")
		must(t, err)
		was := *tk
		was.To, tk.To = c.from, c.to
		err = svc.leavesRepository(t.Context(), tk, &was)
		if (err == nil) != (c.want == "") {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
			continue
		}
		if err != nil {
			way := []string{"`saasy ticket update " + tk.ID + " --status backlog`", "`saasy ticket close " + tk.ID + "`"}
			if c.pull != "" {
				way = []string{"close its pull request", "`saasy ticket update " + tk.ID + " --status in_review`"}
			}
			for _, want := range append(way, c.want, "then readdress it") {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s: %v lacks %q", c.name, err, want)
				}
			}
		}
	}
	tk := mustCreate(t, svc, Ticket{Title: "its latest run left no record", Status: StatusFailed})
	tk, err := svc.As(config.ActorSaasy, laneRun2).Comment(t.Context(), tk.ID, "the run's word")
	must(t, err)
	was := *tk
	tk.To = "c"
	if err := svc.leavesRepository(t.Context(), tk, &was); err == nil || cli.ValuesOf(err).Code != CodePullUnreadable {
		t.Errorf("a latest run whose record does not read: %v", err)
	}
}

// From the Architect's clone a task's lane and its gate-again owed are held to
// the records', set, changed, or taken away, but for what a person's moves
// between two takes leave, one or several: a lane gone at a close, a parking, or
// a parking and a schedule, and a debt gone with any move out of failed, one
// back to failed after it too, which no status shows.
func TestTheTakeHoldsTheLaneAndTheGateAgainOwed(t *testing.T) {
	t.Parallel()
	failed := validTicket()
	failed.Status, failed.HoldsLane, failed.GateAgainOwed = StatusFailed, true, laneRun
	with := func(change func(*Ticket)) *Ticket {
		x := failed
		change(&x)
		return &x
	}
	bare := with(func(x *Ticket) { x.HoldsLane, x.GateAgainOwed = false, "" })
	at := func(status string, lane bool) *Ticket {
		return with(func(x *Ticket) { x.Status, x.HoldsLane, x.GateAgainOwed = status, lane, "" })
	}
	ready, bareReady, inReview := at(StatusReady, true), at(StatusReady, false), at(StatusInReview, true)
	for name, c := range map[string]struct {
		was, now *Ticket
		want     string
	}{
		"a lane set":                            {bare, with(func(x *Ticket) { x.GateAgainOwed = "" }), "which sets the ticket's holds_lane to true"},
		"a lane set on a new ticket":            {nil, with(func(x *Ticket) { x.GateAgainOwed = "" }), "which sets the ticket's holds_lane to true"},
		"a lane taken away":                     {&failed, with(func(x *Ticket) { x.HoldsLane = false }), "which takes the ticket's holds_lane true away"},
		"a lane gone with a move to in_review":  {&failed, with(func(x *Ticket) { x.Status, x.HoldsLane, x.GateAgainOwed = StatusInReview, false, "" }), "which takes the ticket's holds_lane true away"},
		"parked and scheduled":                  {&failed, with(func(x *Ticket) { x.Status, x.HoldsLane, x.GateAgainOwed = StatusReady, false, "" }), ""},
		"parked and scheduled from ready":       {ready, bareReady, ""},
		"parked and scheduled from in_review":   {inReview, bareReady, "which takes the ticket's holds_lane true away"},
		"a debt set":                            {bare, with(func(x *Ticket) { x.HoldsLane = false }), "which sets the ticket's gate_again_owed to " + laneRun},
		"moved out of failed and back":          {&failed, with(func(x *Ticket) { x.GateAgainOwed = "" }), ""},
		"a debt changed":                        {&failed, with(func(x *Ticket) { x.GateAgainOwed = laneRun2 }), "which changes the ticket's gate_again_owed from"},
		"both gone with a close":                {&failed, with(func(x *Ticket) { x.Status, x.HoldsLane, x.GateAgainOwed = StatusDone, false, "" }), ""},
		"both gone with a parking":              {&failed, with(func(x *Ticket) { x.Status, x.HoldsLane, x.GateAgainOwed = StatusBacklog, false, "" }), ""},
		"the debt gone with a person's ready":   {&failed, with(func(x *Ticket) { x.Status, x.GateAgainOwed = StatusReady, "" }), ""},
		"both kept with another field's change": {&failed, with(func(x *Ticket) { x.Title = "another title" }), ""},
	} {
		if why := sessionsWords(c.was, c.now); (c.want == "") != (why == "") || !strings.Contains(why, c.want) {
			t.Errorf("%s: %q, want %q", name, why, c.want)
		}
	}
}
