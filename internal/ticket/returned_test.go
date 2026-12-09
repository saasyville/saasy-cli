package ticket

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// firstRun is a ticket of svc whose first run, the nth of the test, was
// claimed by a new run's claim and failed at stage by its own write, no retry
// counted and the ticket at round 1, and the service that writes as that run.
func firstRun(t *testing.T, svc *Service, n int, stage string) (*Ticket, *Service, *RunRecord) {
	t.Helper()
	tk := mustCreate(t, svc, Ticket{Title: "a first run's ticket"})
	run := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a%02d", n)
	own := svc.As(config.ActorSaasy, run)
	rec := &RunRecord{RunID: run, Ticket: tk.ID, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now()}
	if _, err := own.ClaimRun(t.Context(), tk.ID, 2, 3, rec); err != nil {
		t.Fatal(err)
	}
	rec.Failure = &RunFailure{Stage: stage, Reason: "it did not go through"}
	if _, err := own.Transition(t.Context(), tk.ID, []string{StatusClaimed}, StatusFailed, "Run failed.", rec); err != nil {
		t.Fatal(err)
	}
	return tk, own, rec
}

// Who sent a ticket back: each of the machine's returns, the retry, again from
// the branch, and a round sent back, names its run as the one that sent the
// ticket back, in the write of its move, whatever it counted; a write that
// moves nothing keeps it; every other move clears it, a person's, a hand
// edit's, a claim, and the poll's. A ticket at ready is a person's exactly
// when it names none: a first run's gate failure judged again from the branch,
// no retry counted at round 1, is the machine's, and a person's word that
// keeps the counts raised is a person's.
func TestTheRunThatSentATicketBackIsMarkedAndEveryOtherMoveClearsIt(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	marked := func(name string, tk *Ticket, err error, run string) {
		t.Helper()
		onDisk, rerr := svc.Store.ReadTicket(tk.ID)
		if err != nil || rerr != nil || tk.ReturnedBy != run || onDisk.ReturnedBy != run {
			t.Errorf("%s: names %q, on disk %+v; want %q (%v, %v)", name, tk.ReturnedBy, onDisk, run, err, rerr)
		}
	}

	retriedTk, own, _ := failedRound(t, svc, 11, "session")
	retried, _, err := own.Retry(t.Context(), retriedTk.ID, "session", "the vendor ended it", StatusReady)
	marked("the retry", retried, err, own.Run)
	again, own, _ := firstRun(t, svc, 12, "gate")
	back, err := own.AgainFromBranch(t.Context(), again.ID, "gate", "a check of the work's failed", StatusReady)
	marked("again from the branch after a first run", back, err, own.Run)
	if back.Retries != 0 || back.Rounds != 1 || back.ReadiedByHand() {
		t.Errorf("the machine's return in round 1 with no retry counted is taken for a person's: %+v", back)
	}
	sentTk, own, rec := claimedRound(t, svc, 13, "session")
	sent, err := own.TransitionBack(t.Context(), sentTk.ID, []string{StatusClaimed}, StatusChangesRequested, "The ticket is changes_requested again.", rec)
	marked("a round sent back", sent, err, rec.RunID)

	commented, err := svc.Comment(t.Context(), again.ID, "Go on.")
	marked("a person's comment", commented, err, back.ReturnedBy)
	kept, err := svc.As(config.ActorSaasy, rec.RunID).MarkReviews(t.Context(), sent.ID, StatusChangesRequested, "", "2001", "", 2, "", "")
	marked("the poll's mark, moving nothing", kept, err, rec.RunID)

	readied, err := svc.SetStatus(t.Context(), retried.ID, StatusReady)
	marked("a person's ready on the machine's", readied, err, "")
	edited, err := svc.Update(t.Context(), again.ID, "a hand edit", func(x *Ticket) error { x.Status = StatusBacklog; return nil })
	marked("a hand edit's move", edited, err, "")
	rec.Failure = nil
	done, err := svc.As(config.ActorSaasy, rec.RunID).TransitionLatest(t.Context(), sent.ID, StatusChangesRequested, StatusDone, "merged", rec)
	marked("the poll's move", done, err, "")
	claimed, own, _ := firstRun(t, svc, 14, "gate")
	if _, err := own.AgainFromBranch(t.Context(), claimed.ID, "gate", "x", StatusReady); err != nil {
		t.Fatal(err)
	}
	claimRec := &RunRecord{RunID: roundRun, Ticket: claimed.ID, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptRound, StartedAt: svc.now()}
	got, err := svc.As(config.ActorSaasy, roundRun).ClaimRun(t.Context(), claimed.ID, 2, 3, claimRec)
	marked("a claim", got, err, "")

	// A person's word on the machine's return that keeps its counts raised, as
	// a hand edit leaves them, is a person's.
	raised, own, _ := failedRound(t, svc, 15, "session")
	if _, _, err := own.Retry(t.Context(), raised.ID, "session", "x", StatusReady); err != nil {
		t.Fatal(err)
	}
	persons, err := svc.Update(t.Context(), raised.ID, "a person's word", func(x *Ticket) error { x.ReturnedBy, x.Rounds = "", 2; return nil })
	if err != nil || persons.Retries != 1 || persons.Rounds != 2 || !persons.ReadiedByHand() {
		t.Errorf("a person's ready with the counts raised is taken for the machine's: %+v, %v", persons, err)
	}
}

// A ticket's rounds are its round, as a person counts it. Its first run's
// claim opens round 1; a gate failure sent back from the branch, the runs that
// continue it, a vendor's cut-off sent back, and a retry raise nothing; each
// request for changes the poll moves it on starts the next round in that
// write; a person's ready lowers nothing. Every claim's record names the round
// it ran in. The rounds here start on their own, the threshold 3.
func TestATicketsRoundIsRaisedByARequestForChangesAlone(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	limits := config.Limits{RunsPerRound: 9}
	at := func(name string, got *Ticket, err error, want int) {
		t.Helper()
		if onDisk, rerr := svc.Store.ReadTicket(got.ID); err != nil || rerr != nil || got.Rounds != want || onDisk.Rounds != want {
			t.Fatalf("%s: %+v, %v; want round %d", name, got, err, want)
		}
	}
	tk, own, first := firstRun(t, svc, 31, "gate")
	if rec, err := svc.Store.ReadRun(first.RunID); err != nil || rec.Round != 1 {
		t.Errorf("the first run's record: %+v, %v", rec, err)
	}
	back, err := own.AgainFromBranch(t.Context(), tk.ID, "gate", "a check of the work's failed", StatusReady)
	at("again from the branch", back, err, 1)
	// claim claims the ticket for its nth round's run, from where it stands.
	claim := func(n int) (*Service, *RunRecord) {
		t.Helper()
		read, _ := svc.Store.ReadTicket(tk.ID)
		run := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7b%02d", n)
		rec := &RunRecord{RunID: run, Ticket: tk.ID, BuilderPart: BuilderPart{Builder: "b", Continues: read.LatestRun()}, RunEntry: claude, Attempt: AttemptRound, StartedAt: svc.now()}
		got, err := svc.As(config.ActorSaasy, run).ClaimRound(t.Context(), tk.ID, []string{read.Status}, limits, 3, read.Rounds, read.ReturnedBy, "round "+RoundsPlace, rec)
		at(fmt.Sprintf("run %d's claim", n), got, err, read.Rounds)
		if said := got.Comments[len(got.Comments)-1].Text; said != fmt.Sprintf("round %d", read.Rounds) || rec.Round != read.Rounds {
			t.Errorf("run %d's claim says %q, its record round %d", n, said, rec.Round)
		}
		return svc.As(config.ActorSaasy, run), rec
	}
	cut, rec := claim(1)
	rec.Failure = &RunFailure{Stage: "session", Reason: "the vendor ended it"}
	sent, err := cut.TransitionBack(t.Context(), tk.ID, []string{StatusClaimed}, StatusReady, "The ticket is ready again.", rec)
	at("a vendor's cut-off sent back", sent, err, 1)
	retried, rec := claim(2)
	rec.Failure = &RunFailure{Stage: "launch", Reason: "the launch failed"}
	if _, err := retried.Transition(t.Context(), tk.ID, []string{StatusClaimed}, StatusFailed, "Run failed.", rec); err != nil {
		t.Fatal(err)
	}
	again, _, err := retried.Retry(t.Context(), tk.ID, "launch", "the launch failed", StatusReady)
	at("a retry", again, err, 1)
	mark := ""
	for n, want := range []int{2, 3} {
		opened, rec := claim(3 + n)
		if _, err := opened.Transition(t.Context(), tk.ID, []string{StatusClaimed}, StatusInReview, "Run opened its pull request.", rec); err != nil {
			t.Fatal(err)
		}
		asked, err := opened.MarkReviews(t.Context(), tk.ID, StatusInReview, mark, fmt.Sprint(n), StatusChangesRequested, 3, "review "+fmt.Sprint(n)+": round "+RoundsPlace, "waits")
		at(fmt.Sprintf("request for changes %d", n+1), asked, err, want)
		if said := asked.Comments[len(asked.Comments)-1].Text; said != fmt.Sprintf("review %d: round %d", n, want) {
			t.Errorf("the poll's move says %q", said)
		}
		mark = fmt.Sprint(n)
	}
	readied, err := svc.SetStatus(t.Context(), tk.ID, StatusReady)
	at("a person's ready", readied, err, 3)

	// What a person reads of it: --status says what a move to ready clears,
	// that it leaves the round, and that a waiting ticket is left by an
	// approval or a close; --limit that the rounds that start on their own
	// are the charter's and no limit of a ticket's.
	project := ""
	update := newUpdateCmd(&cli.Output{}, &project).Flags()
	if usage := update.Lookup("status").Usage; !strings.Contains(usage, "ready also clears the daemon's retries, the run that sent the ticket back, and the round's runs, and leaves the ticket's round (rounds)") || !strings.Contains(usage, "rounds_before_approval waits for the Chief, and is refused any move: `saasy ticket approve` or `saasy ticket close` is its way on") {
		t.Errorf("the --status help: %q", usage)
	}
	if usage := update.Lookup("limit").Usage; strings.Contains(usage, "run_timeout, rounds") || !strings.Contains(usage, "it is rounds_before_approval in the Builder's table of the charter, and a later round waits for `saasy ticket approve`") {
		t.Errorf("the --limit help: %q", usage)
	}
}

// The records' fields for the rounds: returned_by, round_runs, and the limits'
// runs_per_round are added at version 5 in place: a version 5 ticket and run
// record holding them read back with them, one without them reads as holding
// no run that sent it back and no runs counted, and a version 4 file holding
// one is refused by version 4's schema.
func TestTheRunThatSentItBackTheRoundsRunsAndTheirLimitAreAddedInPlaceAtVersion5(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	const run = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a50"
	// Their files are read again as versions 5's and 4's, which held
	// acceptance.
	marked := mustCreate(t, svc, Ticket{Title: "marked", ReturnedBy: run, RoundRuns: 2, Limits: &config.Limits{RunsPerRound: 2}, Acceptance: []string{}})
	plain := mustCreate(t, svc, Ticket{Title: "plain", Acceptance: []string{}})
	rec := &RunRecord{RunID: run, Ticket: marked.ID, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(), Limits: &config.Limits{RunsPerRound: 2}, BuilderPart: BuilderPart{Builder: "b"}}
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	at := fmt.Sprintf(`"schema_version": %d`, SchemaVersion)
	v := func(path string, version int) []byte {
		return []byte(strings.Replace(string(mustRead(t, path)), at, fmt.Sprintf(`"schema_version": %d`, version), 1))
	}
	v4 := func(path string) []byte { return v(path, 4) }
	if got, err := ValidateTicketJSON(v(svc.Store.TicketPath(marked.ID), 5)); err != nil || got.ReturnedBy != run || got.RoundRuns != 2 || got.Limits.RunsPerRound != 2 {
		t.Errorf("a version 5 ticket holding them: %+v, %v", got, err)
	}
	if got, err := ValidateTicketJSON(v(svc.Store.TicketPath(plain.ID), 5)); err != nil || got.ReturnedBy != "" || got.RoundRuns != 0 || !got.ReadiedByHand() {
		t.Errorf("a version 5 ticket without them: %+v, %v", got, err)
	}
	if got, err := ValidateRunJSON(v(svc.Store.RunPath(run), 5)); err != nil || got.Limits.RunsPerRound != 2 {
		t.Errorf("a version 5 run record's runs_per_round: %+v, %v", got, err)
	}
	if _, err := ValidateTicketJSON(v4(svc.Store.TicketPath(marked.ID))); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Errorf("a version 4 ticket holding them: %v", err)
	}
	if _, err := ValidateRunJSON(v4(svc.Store.RunPath(run))); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Errorf("a version 4 run record holding runs_per_round: %v", err)
	}
}

// A new run's claim and a round's each count one, a gate-again's claim none; a
// claim at the limit is refused with an AtLimitError and nothing written, and
// the write in its place blocks the ticket, saying the runs it read, and is
// refused below the limit with a BelowLimitError; the poll's move to
// changes_requested on a request for changes and a person's ready start the
// count again, and a write of the poll's that moves nothing does not.
func TestTheRunsOfARoundAreCountedAtEachClaimAndHeldToTheirLimit(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk, own, _ := firstRun(t, svc, 21, "session")
	if got, _ := svc.Store.ReadTicket(tk.ID); got.RoundRuns != 1 {
		t.Fatalf("a new run's claim counted %d", got.RoundRuns)
	}
	if _, _, err := own.Retry(t.Context(), tk.ID, "session", "x", StatusReady); err != nil {
		t.Fatal(err)
	}
	second := &RunRecord{RunID: roundRun, Ticket: tk.ID, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptAgain, StartedAt: svc.now()}
	if got, err := svc.As(config.ActorSaasy, roundRun).ClaimRun(t.Context(), tk.ID, 2, 3, second); err != nil || got.RoundRuns != 2 {
		t.Fatalf("a retry's claim: %+v, %v", got, err)
	}
	second.Failure = &RunFailure{Stage: "gate", Reason: "x"}
	if _, err := svc.As(config.ActorSaasy, roundRun).Transition(t.Context(), tk.ID, []string{StatusClaimed}, StatusFailed, "Run failed.", second); err != nil {
		t.Fatal(err)
	}
	gateAgain := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a22", Ticket: tk.ID, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptAgain, StartedAt: svc.now()}
	if got, err := svc.As(config.ActorSaasy, gateAgain.RunID).Transition(t.Context(), tk.ID, []string{StatusFailed}, StatusVerifying, "", gateAgain); err != nil || got.RoundRuns != 2 {
		t.Fatalf("a gate-again's claim: %+v, %v", got, err)
	}
	if _, err := svc.Update(t.Context(), tk.ID, "the machine's return", func(x *Ticket) error { x.Status, x.ReturnedBy = StatusReady, gateAgain.RunID; return nil }); err != nil {
		t.Fatal(err)
	}

	const past = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a23"
	was, _ := os.ReadFile(svc.Store.TicketPath(tk.ID))
	pastRec := &RunRecord{RunID: past, Ticket: tk.ID, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptAgain, StartedAt: svc.now()}
	_, err := svc.As(config.ActorSaasy, past).ClaimRun(t.Context(), tk.ID, 2, 2, pastRec)
	var at *AtLimitError
	if !errors.As(err, &at) || *at != (AtLimitError{ID: tk.ID, Runs: 2, Limit: 2}) {
		t.Errorf("a claim at the limit: %v", err)
	}
	if now, _ := os.ReadFile(svc.Store.TicketPath(tk.ID)); !bytes.Equal(now, was) {
		t.Error("a claim at the limit wrote the ticket")
	}
	var below *BelowLimitError
	if _, err := svc.As(config.ActorSaasy, past).BlockAtLimit(t.Context(), tk.ID, []string{StatusReady}, 3, "x", pastRec); !errors.As(err, &below) || *below != (BelowLimitError{ID: tk.ID, Runs: 2, Limit: 3}) {
		t.Errorf("the limit's write below it: %v", err)
	}
	blocked, err := svc.As(config.ActorSaasy, past).BlockAtLimit(t.Context(), tk.ID, []string{StatusReady}, 2, "runs ("+RunsPlace+" of 2)", pastRec)
	if err != nil || blocked.Status != StatusBlocked || blocked.RoundRuns != 2 || blocked.Retries != 1 || blocked.ReturnedBy != "" || blocked.Comments[len(blocked.Comments)-1].Text != "runs (2 of 2)" {
		t.Fatalf("the limit's write: %+v, %v", blocked, err)
	}
	if onDisk, err := svc.Store.ReadRun(past); err != nil || onDisk.Status != StatusBlocked || onDisk.Round != 1 {
		t.Errorf("the limit's record: %+v, %v", onDisk, err)
	}
	if readied, err := svc.SetStatus(t.Context(), tk.ID, StatusReady); err != nil || readied.RoundRuns != 0 || readied.Retries != 0 || readied.Rounds != 1 {
		t.Errorf("a person's ready: %+v, %v", readied, err)
	}

	round, own, opened := claimedRound(t, svc, 24, "session")
	if got, _ := svc.Store.ReadTicket(round.ID); got.RoundRuns != 1 {
		t.Errorf("a round's claim counted %d", got.RoundRuns)
	}
	opened.Failure = nil
	if _, err := own.Transition(t.Context(), round.ID, []string{StatusClaimed}, StatusInReview, "Run opened its pull request.", opened); err != nil {
		t.Fatal(err)
	}
	if got, err := own.MarkReviews(t.Context(), round.ID, StatusInReview, "", "2000", "", 2, "", ""); err != nil || got.RoundRuns != 1 {
		t.Errorf("the poll's mark, moving nothing: %+v, %v", got, err)
	}
	if got, err := own.MarkReviews(t.Context(), round.ID, StatusInReview, "2000", "2001", StatusChangesRequested, 2, "review 2001 requests changes", "waits"); err != nil || got.RoundRuns != 0 || got.Rounds != 2 {
		t.Errorf("the poll's move on a request for changes: %+v, %v", got, err)
	}

	for _, bad := range []func(*Ticket){func(x *Ticket) { x.ReturnedBy = past }, func(x *Ticket) { x.RoundRuns = 1 }} {
		note := validTicket()
		note.Type, note.Status = TypeNote, StatusOpen
		bad(&note)
		if err := note.Validate(); err == nil || !strings.Contains(err.Error(), "returned_by and round_runs") {
			t.Errorf("a note's: %v", err)
		}
	}
}
