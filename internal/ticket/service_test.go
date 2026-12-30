package ticket

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

func TestCreateAndUpdateRoundTripThroughFileAndIndex(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	created := mustCreate(t, svc, Ticket{Title: "first", Acceptance: []string{"it works"}})
	if created.Version != 1 || created.Status != StatusReady || created.Type != TypeTask || created.Priority != PriorityNormal {
		t.Errorf("defaults not applied: %+v", created)
	}
	onDisk, err := svc.Store.ReadTicket(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if onDisk.Title != "first" || onDisk.Author != "tester" || onDisk.Machine != "m1" {
		t.Errorf("file differs: %+v", onDisk)
	}
	updated, err := svc.Update(t.Context(), created.ID[:6], "rename", func(x *Ticket) error {
		x.Title = "second"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Version != 2 || !updated.UpdatedAt.After(created.UpdatedAt) {
		t.Errorf("update must bump version and time: %+v", updated)
	}
	fromIndex, err := svc.Index.Get("p", created.ID)
	if err != nil || fromIndex.Ticket.Title != "second" || fromIndex.Ticket.Version != 2 {
		t.Errorf("index not updated: %+v, %v", fromIndex, err)
	}
	if _, err := svc.Comment(t.Context(), created.ID, "note to self"); err != nil {
		t.Fatal(err)
	}
	final, _ := svc.Store.ReadTicket(created.ID)
	if len(final.Comments) != 1 || final.Comments[0].Author != "tester" || final.Version != 3 {
		t.Errorf("comment not recorded: %+v", final)
	}
}

// A commit subject is one printable line of bounded length, and a run's
// commit names the run and the author in trailers.
func TestCommitSubjectAndTrailers(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("word ", 40)
	if got := subject("ticket sv-1: create (" + long + ")"); len([]rune(got)) != 123 || !strings.HasSuffix(got, "...") {
		t.Errorf("subject is cut to 120 runes and marked: %d runes, %q", len([]rune(got)), got)
	}
	if got := subject("a\x00b\x1bc\nd  e"); got != "a b c d e" {
		t.Errorf("non-printing runes become spaces and lines are joined: %q", got)
	}
	svc := newTestService(t, "p")
	svc.Run, svc.Actor = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10", BuilderAuthor("b")
	// The message a run's commit would carry, built the way commit builds it.
	msg := subject("ticket sv-1: create (t)") + "\n\n" + RunTrailer + ": " + svc.Run + "\n" + AuthorTrailer + ": " + svc.Actor
	if !strings.HasSuffix(msg, "Saasy-Run: "+svc.Run+"\nSaasy-Author: builder:b") {
		t.Errorf("trailers name the run and the author: %q", msg)
	}
}

// A ticket is addressed to a registered Builder, or a note to the
// Architect or the Chief; the Inspector reads nothing yet; and provenance is
// the service's own.
func TestCreateChecksTheAddresseeAndSetsProvenance(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	for name, tk := range map[string]Ticket{
		"a task for an unregistered builder": {Title: "t", To: "nobody"},
		"a task for the architect":           {Title: "t", To: "architect"},
		"a note to the inspector":            {Title: "n", Type: TypeNote, To: "inspector"},
		"a note to an unregistered builder":  {Title: "n", Type: TypeNote, To: "nobody"},
		"a dispute to the chief":             {Title: "d", Type: TypeDispute, To: "chief"},
	} {
		if _, err := svc.Create(t.Context(), tk); err == nil {
			t.Errorf("%s must be refused", name)
		} else if !strings.Contains(err.Error(), "b, c") {
			t.Errorf("%s: the refusal names the registered builders, got %v", name, err)
		}
	}
	for name, tk := range map[string]Ticket{
		"a task for a registered builder": {Title: "t", To: "c"},
		"a note to the architect":         {Title: "n", Type: TypeNote, To: "architect"},
		"a note to the chief":             {Title: "n", Type: TypeNote, To: "chief"},
		"a dispute to the architect":      {Title: "d", Type: TypeDispute, To: "architect"},
	} {
		if _, err := svc.Create(t.Context(), tk); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A caller cannot set the run; the service does, and the CLI's service
	// has none.
	human := mustCreate(t, svc, Ticket{Title: "by hand", Run: "forged", Comments: []Comment{{Author: "x", At: svc.now(), Text: "c", Run: "forged"}}})
	if human.Run != "" || human.Comments[0].Run != "" {
		t.Errorf("a human command must not set run: %+v", human)
	}
	run := newTestService(t, "p")
	run.Actor, run.Run = BuilderAuthor("b"), "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10"
	byRun := mustCreate(t, run, Ticket{Title: "by a run"})
	if byRun.Run != run.Run || byRun.Author != "builder:b" {
		t.Errorf("a run's ticket carries its run and author: %+v", byRun)
	}
	commented, err := run.Comment(t.Context(), byRun.ID, "done")
	if err != nil || commented.Comments[0].Run != run.Run || commented.Comments[0].Author != "builder:b" {
		t.Errorf("a run's comment carries its run and author: %+v, %v", commented, err)
	}
	// A dependency is a task of the same project.
	other := newTestService(t, "q")
	other.Index = svc.Index
	foreign := mustCreate(t, other, Ticket{Title: "elsewhere"})
	if _, err := svc.Create(t.Context(), Ticket{Title: "t", To: "b", DependsOn: []string{foreign.ID}}); err == nil || !strings.Contains(err.Error(), "no such ticket in project p") {
		t.Errorf("a dependency outside the project must be refused without saying what it is, got %v", err)
	}
	with := newTestService(t, "p")
	with.Builders = nil
	if _, err := with.Create(t.Context(), Ticket{Title: "t", To: "b"}); err == nil || !strings.Contains(err.Error(), "none registered") {
		t.Errorf("with no builders registered no task can be filed, got %v", err)
	}
}

func TestClaimRequiresReadyAndDoneDependencies(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	dep := mustCreate(t, svc, Ticket{Title: "dep"})
	task := mustCreate(t, svc, Ticket{Title: "task", DependsOn: []string{dep.ID}})
	if _, err := svc.Claim(t.Context(), task.ID); err == nil || !strings.Contains(err.Error(), "not done") {
		t.Fatalf("claim with an open dependency must refuse, got %v", err)
	}
	if _, err := svc.SetStatus(t.Context(), dep.ID, StatusDone); err != nil {
		t.Fatal(err)
	}
	claimed, err := svc.Claim(t.Context(), task.ID)
	if err != nil || claimed.Status != StatusClaimed {
		t.Fatalf("claim: %v, %+v", err, claimed)
	}
	if _, err := svc.Claim(t.Context(), task.ID); err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Errorf("second claim must refuse, got %v", err)
	}
	note := mustCreate(t, svc, Ticket{Title: "n", Type: TypeNote})
	if _, err := svc.Claim(t.Context(), note.ID); err == nil || !strings.Contains(err.Error(), "only tasks") {
		t.Errorf("claiming a note must refuse, got %v", err)
	}
	if _, err := svc.SetStatus(t.Context(), note.ID, StatusReady); err == nil {
		t.Error("a task status on a note must refuse")
	}
	acked, err := svc.Ack(t.Context(), note.ID)
	if err != nil || acked.Status != StatusAcked {
		t.Errorf("ack: %v, %+v", err, acked)
	}
}

// roundRun is the run that claims a round in the service's tests.
const roundRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e41"

// roundRecord is the record of roundRun on ticket id.
func roundRecord(svc *Service, id string) *RunRecord {
	return &RunRecord{RunID: roundRun, Ticket: id, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptRound, StartedAt: svc.now()}
}

// A round's claim moves its task from changes_requested or ready to claimed
// with the caller's comment, the ticket's round said in the comment's place,
// in one write with the run's record, which names that round; it raises
// nothing, a ticket claimed before records version 6 at no round counted said
// and recorded as round 1. A new run's claim is from ready alone, with no
// comment, and sets the ticket's round to 1 where none is counted, its first
// run opening round 1, and keeps a later one, a fresh branch after a person
// deleted the old one; its record names the round. A round is claimed as a
// claim is but for the status: a dependency not done, a note, a ticket in
// conflict, and a status from does not name are refused, and so is a from of
// any other status, each leaving the ticket as it was.
func TestAClaimNamesTheTicketsRoundAndARoundsRaisesNone(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	own := svc.As(config.ActorSaasy, roundRun)
	const said = "round " + RoundsPlace + " on review 101 by mayor"
	for _, c := range []struct {
		name         string
		status       string
		rounds, want int
	}{
		{"from changes_requested", StatusChangesRequested, 2, 2},
		{"from ready", StatusReady, 1, 1},
		{"from ready, claimed before version 6", StatusReady, 0, 1},
	} {
		tk := mustCreate(t, svc, Ticket{Title: c.name, Status: c.status, Rounds: c.rounds})
		got, err := own.ClaimRound(t.Context(), tk.ID, []string{c.status}, config.DefaultLimits, 2, c.rounds, "", said, roundRecord(svc, tk.ID))
		if err != nil || got.Status != StatusClaimed || got.Rounds != c.rounds || got.Version != tk.Version+1 || len(got.Comments) != 1 {
			t.Fatalf("%s: %+v, %v", c.name, got, err)
		}
		if cm := got.Comments[0]; cm.Text != fmt.Sprintf("round %d on review 101 by mayor", c.want) || cm.Author != config.ActorSaasy || cm.Run != roundRun {
			t.Errorf("%s: the comment %+v", c.name, cm)
		}
		onDisk, err := svc.Store.ReadTicket(tk.ID)
		if rec, rerr := svc.Store.ReadRun(roundRun); err != nil || rerr != nil || onDisk.Rounds != c.rounds || onDisk.Status != StatusClaimed || rec.Status != StatusClaimed || rec.Ticket != tk.ID || rec.ClaimedFrom != c.status || rec.Round != c.want {
			t.Errorf("%s: on disk %+v, %v; the record %+v, %v", c.name, onDisk, err, rec, rerr)
		}
	}

	// A new run's claim: from ready alone, round 1 where none is counted and a
	// later round kept.
	for _, c := range []struct{ rounds, want int }{{0, 1}, {1, 1}, {3, 3}} {
		tk := mustCreate(t, svc, Ticket{Title: "a new run's", Rounds: c.rounds})
		rec := roundRecord(svc, tk.ID)
		rec.Attempt, rec.Round = AttemptFirst, 7
		got, err := own.ClaimRun(t.Context(), tk.ID, 3, 3, rec)
		if onDisk, rerr := svc.Store.ReadRun(roundRun); err != nil || rerr != nil || got.Rounds != c.want || len(got.Comments) != 0 || onDisk.Round != c.want {
			t.Errorf("a new run's claim of a ticket at %d rounds: %+v, %v; the record %+v, %v", c.rounds, got, err, onDisk, rerr)
		}
	}
	asked := mustCreate(t, svc, Ticket{Title: "changes requested", Status: StatusChangesRequested})
	if _, err := own.Transition(t.Context(), asked.ID, []string{StatusChangesRequested}, StatusClaimed, "", roundRecord(svc, asked.ID)); err == nil || !strings.Contains(err.Error(), "not ready; only ready tasks can be claimed") {
		t.Errorf("a new run's claim from changes_requested: %v", err)
	}

	dep := mustCreate(t, svc, Ticket{Title: "a dependency"})
	waiting := mustCreate(t, svc, Ticket{Title: "waiting", Status: StatusChangesRequested, DependsOn: []string{dep.ID}})
	note := mustCreate(t, svc, Ticket{Title: "a note", Type: TypeNote})
	conflicted := mustCreate(t, svc, Ticket{Title: "in conflict", Status: StatusChangesRequested})
	remote := *conflicted
	remote.Title = "remote edit"
	raw, _ := Encode(&remote)
	if err := svc.Store.KeepConflict(conflicted.ID, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Index.Rebuild("p", "h", svc.Store); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		tk   *Ticket
		from []string
		want string
	}{
		{"a dependency not done", waiting, []string{StatusChangesRequested}, "which is ready, not done"},
		{"a note", note, []string{StatusReady}, "only a task is run"},
		{"a ticket in conflict", conflicted, []string{StatusChangesRequested}, "resolve"},
		{"a status from does not name", asked, []string{StatusReady}, "something else changed it"},
		{"from in_review", asked, []string{StatusInReview}, "moves it to claimed from changes_requested or ready, not from in_review"},
		{"from nothing", asked, nil, "not from "},
	} {
		was, _ := os.ReadFile(svc.Store.TicketPath(c.tk.ID))
		if _, err := own.ClaimRound(t.Context(), c.tk.ID, c.from, config.DefaultLimits, 2, c.tk.Rounds, "", said, roundRecord(svc, c.tk.ID)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", c.name, err, c.want)
		}
		if now, _ := os.ReadFile(svc.Store.TicketPath(c.tk.ID)); !bytes.Equal(now, was) {
			t.Errorf("%s: the ticket was written", c.name)
		}
	}
}

// The write a run makes in place of its claim at a round that waits for the
// Chief's approval moves its task from changes_requested to blocked with the
// caller's record and the wait's comment, its round said, its counts as they
// were, its record naming the ticket's round; from any other status it is
// refused.
func TestTheHoldsWriteBlocksInPlaceOfTheClaim(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	own := svc.As(config.ActorSaasy, roundRun)
	tk := mustCreate(t, svc, Ticket{Title: "waits", Status: StatusChangesRequested, Rounds: 4, Approved: 3, RoundRuns: 2, LastReview: "2001"})
	rec := roundRecord(svc, tk.ID)
	rec.Continues, rec.Round, rec.Branch, rec.BaseCommit, rec.VerifiedCommit = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e40", 3, "agent/b/"+tk.ID, strings.Repeat("b", 40), strings.Repeat("a", 40)
	got, err := own.HoldForApproval(t.Context(), tk.ID, []string{StatusChangesRequested}, 2, WaitComment(tk.ID, tk.LastReview), rec)
	said := "round `4` waits for the Chief's approval to answer review `2001`: `saasy ticket approve " + tk.ID + "`, or `saasy ticket close " + tk.ID + "`"
	if err != nil || got.Status != StatusBlocked || got.Rounds != 4 || got.Approved != 3 || got.RoundRuns != 2 || got.Version != tk.Version+1 || len(got.Comments) != 1 || got.Comments[0].Text != said || got.Comments[0].Run != roundRun {
		t.Fatalf("from changes_requested: %+v, %v", got, err)
	}
	if !got.WaitsForApproval(2) || got.WaitsForApproval(4) {
		t.Errorf("the ticket the hold wrote waits by threshold 2 and not by 4: %+v", got)
	}
	if onDisk, err := svc.Store.ReadRun(roundRun); err != nil || onDisk.Status != StatusBlocked || onDisk.Continues != rec.Continues || onDisk.Round != 4 || onDisk.VerifiedCommit != rec.VerifiedCommit || onDisk.Branch != rec.Branch {
		t.Errorf("from changes_requested: the record %+v, %v", onDisk, err)
	}
	if got := WaitComment(tk.ID, ""); got != "round `"+RoundsPlace+"` waits for the Chief's approval: `saasy ticket approve "+tk.ID+"`, or `saasy ticket close "+tk.ID+"`" {
		t.Errorf("the wait's comment with no review: %q", got)
	}
	tk = mustCreate(t, svc, Ticket{Title: "in review", Status: StatusInReview, Rounds: 4})
	for _, from := range [][]string{{StatusInReview}, {StatusFailed}, {StatusReady, StatusInProgress}} {
		if _, err := own.HoldForApproval(t.Context(), tk.ID, from, 2, "waits", roundRecord(svc, tk.ID)); err == nil || !strings.Contains(err.Error(), "moves it to blocked from changes_requested or ready") {
			t.Errorf("from %v: %v", from, err)
		}
	}
	if got, _ := svc.Store.ReadTicket(tk.ID); got.Status != StatusInReview || got.Version != tk.Version {
		t.Errorf("a refused write moved the ticket: %+v", got)
	}
	// A round's claim and the hold's write are each a claim, pushed expecting
	// origin for an unattended run; a session's own end at blocked is not.
	for _, from := range roundFrom {
		if !claims([]string{from}, StatusClaimed) || !claims([]string{from}, StatusBlocked) {
			t.Errorf("a move from %s is not known for a claim", from)
		}
	}
	if claims([]string{StatusInProgress, StatusVerifying}, StatusBlocked) {
		t.Error("a session's own end at blocked is taken for a claim")
	}
}

// A round from its branch: the failure of a round whose session committed
// nothing returns its ticket to the status the round took it from,
// changes_requested or ready, its record failed with the failure it names and
// its round left as it is, in one write; it returns a ticket to no other
// status, and takes no record without a failure.
func TestARoundThatCommittedNothingReturnsItsTicket(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	own := svc.As(config.ActorSaasy, roundRun)
	ran := []string{StatusClaimed, StatusInProgress, StatusVerifying}
	for _, back := range roundFrom {
		tk := mustCreate(t, svc, Ticket{Title: "a round", Status: StatusInProgress, Rounds: 2})
		rec := roundRecord(svc, tk.ID)
		rec.Failure = &RunFailure{Stage: "session", Reason: "it committed nothing"}
		got, err := own.TransitionBack(t.Context(), tk.ID, ran, back, "Run failed at session: it committed nothing", rec)
		if err != nil || got.Status != back || got.Rounds != 2 || len(got.Comments) != 1 || got.Comments[0].Run != roundRun {
			t.Fatalf("back to %s: %+v, %v", back, got, err)
		}
		if onDisk, err := svc.Store.ReadRun(roundRun); err != nil || onDisk.Status != StatusFailed || onDisk.Failure == nil || onDisk.Failure.Stage != "session" {
			t.Errorf("back to %s: the record %+v, %v", back, onDisk, err)
		}
	}
	tk := mustCreate(t, svc, Ticket{Title: "another", Status: StatusInProgress})
	failed := roundRecord(svc, tk.ID)
	failed.Failure = &RunFailure{Stage: "session", Reason: "x"}
	for name, c := range map[string]struct {
		back string
		rec  *RunRecord
		want string
	}{
		"to in_review":      {StatusInReview, failed, "returns its ticket to changes_requested or ready"},
		"to failed":         {StatusFailed, failed, "returns its ticket to changes_requested or ready"},
		"with no failure":   {StatusReady, roundRecord(svc, tk.ID), "with the record of its failure"},
		"from a status set": {StatusReady, failed, "something else changed it"},
	} {
		from := ran
		if name == "from a status set" {
			from = []string{StatusVerifying}
		}
		if _, err := own.TransitionBack(t.Context(), tk.ID, from, c.back, "x", c.rec); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", name, err, c.want)
		}
	}
	if got, _ := svc.Store.ReadTicket(tk.ID); got.Status != StatusInProgress || got.Version != tk.Version {
		t.Errorf("a refused write moved the ticket: %+v", got)
	}
}

// The claim's hold: every claim that would start a session, a new run's from
// ready and a round's from ready, from changes_requested with no run that sent
// the ticket back, and from changes_requested a run's return put there, is
// judged against the threshold it is handed, on the ticket file under the
// records lock. At its threshold's own round each is taken with nothing
// approved; one round past it, unapproved or with an earlier round approved
// alone, each is refused with an UnapprovedError carrying the round, the
// approval, and the threshold, nothing written, and the hold's write in its
// place blocks the ticket; the round approved, the same claim is taken. The
// threshold at 1, 2, and 3 each holds at its own round. The hold's write at a
// round that needs no approval it lacks is refused with an ApprovedError,
// nothing written. A threshold that is not a whole number above zero is
// refused before the lock is taken.
func TestEveryClaimPastTheThresholdIsHeldUntilApproved(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	const sentBack = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e45"
	n := 0
	run := func() *Service {
		n++
		return svc.As(config.ActorSaasy, fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d%04d", n))
	}
	rec := func(own *Service, id, attempt string) *RunRecord {
		r := roundRecord(svc, id)
		r.RunID, r.Attempt = own.Run, attempt
		return r
	}
	round := func(own *Service, tk *Ticket, threshold int) (*Ticket, error) {
		return own.ClaimRound(t.Context(), tk.ID, []string{tk.Status}, config.Limits{RunsPerRound: 3}, threshold, tk.Rounds, tk.ReturnedBy, "round "+RoundsPlace, rec(own, tk.ID, AttemptRound))
	}
	for _, c := range []struct {
		name             string
		status, returned string
		claim            func(own *Service, tk *Ticket, threshold int) (*Ticket, error)
	}{
		{"a new run's from ready", StatusReady, "", func(own *Service, tk *Ticket, threshold int) (*Ticket, error) {
			return own.ClaimRun(t.Context(), tk.ID, threshold, 3, rec(own, tk.ID, AttemptFirst))
		}},
		{"a round's from ready", StatusReady, sentBack, round},
		{"a round's from changes_requested", StatusChangesRequested, "", round},
		{"a round's from changes_requested a run's return put there", StatusChangesRequested, sentBack, round},
	} {
		for _, threshold := range []int{1, 2, 3} {
			name := fmt.Sprintf("%s, threshold %d", c.name, threshold)
			filed := func(rounds, approved int) *Ticket {
				return mustCreate(t, svc, Ticket{Title: name, Status: c.status, ReturnedBy: c.returned, Rounds: rounds, Approved: approved})
			}
			if got, err := c.claim(run(), filed(threshold, 0), threshold); err != nil || got.Status != StatusClaimed {
				t.Errorf("%s: the claim at the threshold's round: %+v, %v", name, got, err)
			}
			if got, err := c.claim(run(), filed(threshold+1, threshold+1), threshold); err != nil || got.Status != StatusClaimed || got.Approved != threshold+1 {
				t.Errorf("%s: the claim at a round approved: %+v, %v", name, got, err)
			}
			for _, approved := range []int{0, threshold} {
				tk := filed(threshold+1, approved)
				was, _ := os.ReadFile(svc.Store.TicketPath(tk.ID))
				own := run()
				_, err := c.claim(own, tk, threshold)
				var held *UnapprovedError
				if !errors.As(err, &held) || *held != (UnapprovedError{ID: tk.ID, Round: threshold + 1, Approved: approved, Threshold: threshold}) || !strings.Contains(err.Error(), fmt.Sprintf("round %d is past the %d that start on their own", threshold+1, threshold)) {
					t.Errorf("%s: the claim past it with %d approved: %v; want an UnapprovedError", name, approved, err)
				}
				if now, _ := os.ReadFile(svc.Store.TicketPath(tk.ID)); !bytes.Equal(now, was) {
					t.Errorf("%s: the refused claim wrote the ticket", name)
				}
				if _, err := os.Lstat(svc.Store.RunPath(own.Run)); !os.IsNotExist(err) {
					t.Errorf("%s: the refused claim wrote the run's record: %v", name, err)
				}
				got, err := own.HoldForApproval(t.Context(), tk.ID, []string{c.status}, threshold, WaitComment(tk.ID, ""), rec(own, tk.ID, AttemptRound))
				if err != nil || got.Status != StatusBlocked || got.Rounds != threshold+1 || !got.WaitsForApproval(threshold) || !strings.HasPrefix(got.Comments[len(got.Comments)-1].Text, fmt.Sprintf("round `%d` waits for the Chief's approval", threshold+1)) {
					t.Errorf("%s: the hold's write: %+v, %v", name, got, err)
				}
			}
		}
	}

	// The hold's write where no approval is lacking: at the threshold's round,
	// and at a round approved since the run read it.
	for _, tk := range []*Ticket{
		mustCreate(t, svc, Ticket{Title: "at the threshold", Status: StatusChangesRequested, Rounds: 2}),
		mustCreate(t, svc, Ticket{Title: "approved", Status: StatusChangesRequested, Rounds: 3, Approved: 3}),
	} {
		was, _ := os.ReadFile(svc.Store.TicketPath(tk.ID))
		own := run()
		_, err := own.HoldForApproval(t.Context(), tk.ID, []string{StatusChangesRequested}, 2, "waits", rec(own, tk.ID, AttemptRound))
		var approved *ApprovedError
		if !errors.As(err, &approved) || *approved != (ApprovedError{ID: tk.ID, Round: tk.Rounds, Approved: tk.Approved, Threshold: 2}) {
			t.Errorf("the hold's write at round %d with %d approved: %v; want an ApprovedError", tk.Rounds, tk.Approved, err)
		}
		if now, _ := os.ReadFile(svc.Store.TicketPath(tk.ID)); !bytes.Equal(now, was) {
			t.Errorf("the refused hold wrote the ticket at round %d", tk.Rounds)
		}
	}

	// A threshold or a limit of zero, or below, is refused before the lock:
	// here the lock is held and the context ended, and the refusal is the
	// number's all the same.
	left := mustCreate(t, svc, Ticket{Title: "left"})
	other := run()
	release, err := svc.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for _, limit := range []int{0, -1} {
		threshold := fmt.Sprintf("a threshold of %d rounds: the rounds that start on their own are a whole number above zero", limit)
		if _, err := other.ClaimRound(gone, left.ID, []string{StatusReady}, config.Limits{RunsPerRound: 3}, limit, 0, "", "", rec(other, left.ID, AttemptRound)); err == nil || !strings.Contains(err.Error(), threshold) {
			t.Errorf("a round's claim with a threshold of %d: %v", limit, err)
		}
		if _, err := other.ClaimRun(gone, left.ID, limit, 3, rec(other, left.ID, AttemptFirst)); err == nil || !strings.Contains(err.Error(), threshold) {
			t.Errorf("a new run's claim with a threshold of %d: %v", limit, err)
		}
		if _, err := other.HoldForApproval(gone, left.ID, []string{StatusReady}, limit, "", rec(other, left.ID, AttemptRound)); err == nil || !strings.Contains(err.Error(), threshold) {
			t.Errorf("the hold's write with a threshold of %d: %v", limit, err)
		}
		if _, err := other.MarkReviews(gone, left.ID, StatusInReview, "", "1", StatusChangesRequested, limit, "", ""); err == nil || !strings.Contains(err.Error(), threshold) {
			t.Errorf("the poll's move with a threshold of %d: %v", limit, err)
		}
		runs := fmt.Sprintf("a limit of %d on a round's runs: the limit is a whole number above zero", limit)
		if _, err := other.ClaimRound(gone, left.ID, []string{StatusReady}, config.Limits{RunsPerRound: limit}, 2, 0, "", "", rec(other, left.ID, AttemptRound)); err == nil || !strings.Contains(err.Error(), runs) {
			t.Errorf("a round's claim with a limit of %d on its runs: %v", limit, err)
		}
		if _, err := other.ClaimRun(gone, left.ID, 2, limit, rec(other, left.ID, AttemptFirst)); err == nil || !strings.Contains(err.Error(), runs) {
			t.Errorf("a new run's claim with a limit of %d on its runs: %v", limit, err)
		}
		if _, err := other.BlockAtLimit(gone, left.ID, []string{StatusReady}, limit, "", rec(other, left.ID, AttemptRound)); err == nil || !strings.Contains(err.Error(), runs) {
			t.Errorf("the limit's write with a limit of %d: %v", limit, err)
		}
	}
}

// The output's order, a cut last: a RoundMovedError keeps the run IDs it was
// given whole, a comment's and a record's text, for its caller to say through
// its own filter, its redaction, and then any cut, which a cut made here
// would come before.
func TestAMovedRoundKeepsItsRunIDsWhole(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("r", 120)
	got := (&RoundMovedError{ID: "ex-3f9a1c2", Rounds: 0, Read: 2, Latest: long, Continues: long + "x"}).Error()
	if want := "ticket ex-3f9a1c2 is not claimed for this round: its rounds are 0 and its latest run is run " + long + ", and the round was built from 2 rounds and run " + long + "x, so the ticket is read again"; got != want {
		t.Errorf("the error: %q", got)
	}
	got = (&RoundMovedError{ID: "ex-3f9a1c2", Rounds: 2, Read: 2, Latest: long, Continues: long, ReadReturned: long}).Error()
	if want := ", and the round was built from 2 rounds and run " + long + "; the run that sent it back is none, and the round was built where it was run " + long + ", so the ticket is read again"; !strings.HasSuffix(got, want) {
		t.Errorf("the error of a person's move: %q", got)
	}
}

// What a round's input counted: a round's claim holds the task's rounds to the
// count its input was built from, and its latest run by its comments to the
// run its record continues; either moved, as a person's ready or another round
// leaves it, is a RoundMovedError carrying what was read and what was held,
// and nothing is written. Both held, the claim is taken.
func TestTheClaimHoldsWhatTheInputCounted(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	own := svc.As(config.ActorSaasy, roundRun)
	const continued, other = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e43", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e44"
	for _, c := range []struct {
		name            string
		read            int
		latest, against string
		// has is the run that sent the ticket back as the lock reads it, and
		// back the one the round read.
		has, back string
		want      *RoundMovedError
	}{
		{"both held", 2, continued, continued, "", "", nil},
		{"the rounds edited since", 2, continued, continued, "", "", &RoundMovedError{Rounds: 0, Read: 2, Latest: continued, Continues: continued}},
		{"another run latest since", 2, other, continued, "", "", &RoundMovedError{Rounds: 2, Read: 2, Latest: other, Continues: continued}},
		{"the machine's return held", 2, continued, continued, continued, continued, nil},
		{"a person's word since, the counts as read", 2, continued, continued, "", continued, &RoundMovedError{Rounds: 2, Read: 2, Latest: continued, Continues: continued, ReadReturned: continued}},
		// A first run's gate failure judged again from the branch counts
		// nothing: the claim holds the machine's return to the run that sent
		// the ticket back, both counts at 0.
		{"the machine's return held at both counts 0", 0, continued, continued, continued, continued, nil},
		{"a person's word since at both counts 0", 0, continued, continued, "", continued, &RoundMovedError{Rounds: 0, Read: 0, Latest: continued, Continues: continued, ReadReturned: continued}},
	} {
		tk := mustCreate(t, svc, Ticket{Title: c.name, Status: StatusReady, Rounds: c.read, ReturnedBy: c.has})
		if _, err := svc.As(config.ActorSaasy, c.latest).Comment(t.Context(), tk.ID, "Run failed at gate."); err != nil {
			t.Fatal(err)
		}
		if c.want != nil && c.want.Rounds != c.read {
			if _, err := svc.Update(t.Context(), tk.ID, "a hand edit", func(x *Ticket) error { x.Rounds = c.want.Rounds; return nil }); err != nil {
				t.Fatal(err)
			}
		}
		was, _ := os.ReadFile(svc.Store.TicketPath(tk.ID))
		rec := roundRecord(svc, tk.ID)
		rec.Continues = c.against
		got, err := own.ClaimRound(t.Context(), tk.ID, []string{StatusReady}, config.DefaultLimits, 2, c.read, c.back, "round "+RoundsPlace, rec)
		var moved *RoundMovedError
		if c.want == nil {
			if err != nil || got.Status != StatusClaimed || got.Rounds != c.read {
				t.Errorf("%s: %+v, %v", c.name, got, err)
			}
			continue
		}
		c.want.ID = tk.ID
		if !errors.As(err, &moved) || *moved != *c.want || !strings.Contains(err.Error(), "so the ticket is read again") {
			t.Errorf("%s: %v; want %+v", c.name, err, c.want)
		}
		if now, _ := os.ReadFile(svc.Store.TicketPath(tk.ID)); !bytes.Equal(now, was) {
			t.Errorf("%s: the ticket was written", c.name)
		}
		if _, err := os.Lstat(svc.Store.RunPath(roundRun)); err == nil {
			if r, _ := svc.Store.ReadRun(roundRun); r != nil && r.Ticket == tk.ID {
				t.Errorf("%s: the run's record was written", c.name)
			}
		}
	}
}

// A lost move is said by what it was. The writes at a round that waits for
// the Chief's approval, at the limit on the round's runs, and on a settled
// pull request are no claim, and their loss does not say one; a round's
// claim and a gate-again's are claims.
func TestALostMoveIsSaidAsTheMoveItWas(t *testing.T) {
	t.Parallel()
	const id = "ex-3f9a1c2"
	for _, c := range []struct {
		to   string
		mv   move
		want string
	}{
		{StatusBlocked, move{held: true}, "the move of ticket ex-3f9a1c2 to blocked waiting for the Chief's approval was not pushed and has been undone: the push did not land"},
		{StatusBlocked, move{atLimit: true, runs: 3}, "the move of ticket ex-3f9a1c2 to blocked at the limit on its round's runs (runs_per_round) was not pushed and has been undone: the push did not land"},
		{StatusInReview, move{settled: true}, "the move of ticket ex-3f9a1c2 to in_review on its settled pull request was not pushed and has been undone: the push did not land"},
		{StatusClaimed, move{round: true}, "the claim of ticket ex-3f9a1c2 was not pushed and has been undone: the push did not land"},
		{StatusClaimed, move{runs: 3}, "the claim of ticket ex-3f9a1c2 was not pushed and has been undone: the push did not land"},
		{StatusVerifying, move{}, "the claim of ticket ex-3f9a1c2 was not pushed and has been undone: the push did not land"},
	} {
		lost := &ClaimLostError{ID: id, Move: moveOf(id, c.to, c.mv.place()), Why: "the push did not land"}
		if got := lost.Error(); got != c.want {
			t.Errorf("a lost move to %s (%+v): %q; want %q", c.to, c.mv, got, c.want)
		}
	}
}

// What a lost move's reason says of a push that may have landed all the same
// is the move's own way on. A claim's names `--status ready`, which returns
// the ticket; the hold's write at a round that waits for the Chief's approval
// names none, since a ready does not go on past the wait, and says the ticket
// may be shown blocked waiting, which is what the write meant, as the write's
// on a settled pull request says of in_review, and the write at the limit on
// the round's runs says the same of blocked there. None says again that the
// move is undone, which the refusal's own words say once.
func TestALostMovesWayOnIsTheMovesOwn(t *testing.T) {
	t.Parallel()
	const id = "ex-3f9a1c2"
	for _, c := range []struct {
		to   string
		mv   move
		want string
	}{
		{StatusBlocked, move{held: true}, "if it landed at origin all the same, the next pull may show the ticket blocked waiting for the Chief's approval, which is what the write meant"},
		{StatusBlocked, move{atLimit: true, runs: 3}, "if it landed at origin all the same, the next pull may show the ticket blocked at the limit on its round's runs (runs_per_round), which is what the write meant"},
		{StatusInReview, move{settled: true}, "if it landed at origin all the same, the next pull may show the ticket in_review on its settled pull request, for the poll, which is what the write meant"},
		{StatusClaimed, move{round: true}, "if it landed at origin all the same, the next pull shows the ticket claimed by this run, which never ran, and `saasy ticket update ex-3f9a1c2 --status ready` returns it"},
		{StatusVerifying, move{}, "if it landed at origin all the same, the next pull shows the ticket verifying by this run, which never ran, and `saasy ticket update ex-3f9a1c2 --status ready` returns it"},
	} {
		said := landedAnyway(id, c.to, c.mv.place())
		lost := (&ClaimLostError{ID: id, Move: moveOf(id, c.to, c.mv.place()), Why: "the push did not report (no answer); " + said}).Error()
		if said != c.want || strings.Count(lost, "undone") != 1 {
			t.Errorf("a lost move to %s (%+v): %q; want %q, and the move undone said once", c.to, c.mv, lost, c.want)
		}
	}
}

// A round's form of Claimable takes a task at changes_requested or at ready
// whose dependencies are done, so that a run refuses a round before its
// clone; another status, a dependency not done, and a note are refused, and
// a new run's Claimable is ready alone.
func TestARoundIsClaimableFromChangesRequestedOrReady(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	for _, status := range []string{StatusChangesRequested, StatusReady} {
		if err := svc.RoundClaimable(mustCreate(t, svc, Ticket{Title: "from " + status, Status: status})); err != nil {
			t.Errorf("a round from %s: %v", status, err)
		}
	}
	dep := mustCreate(t, svc, Ticket{Title: "a dependency"})
	for _, c := range []struct {
		name string
		tk   Ticket
		want string
	}{
		{"in review", Ticket{Title: "in review", Status: StatusInReview}, "is in_review, not changes_requested or ready"},
		{"blocked", Ticket{Title: "blocked", Status: StatusBlocked}, "is blocked, not changes_requested or ready"},
		{"failed", Ticket{Title: "failed", Status: StatusFailed}, "is failed, not changes_requested or ready"},
		{"a dependency not done", Ticket{Title: "waiting", Status: StatusChangesRequested, DependsOn: []string{dep.ID}}, "depends on " + dep.ID + ", which is ready, not done"},
		{"a note", Ticket{Title: "a note", Type: TypeNote}, "only tasks are claimed"},
	} {
		if err := svc.RoundClaimable(mustCreate(t, svc, c.tk)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", c.name, err, c.want)
		}
	}
	if err := svc.Claimable(mustCreate(t, svc, Ticket{Title: "changes requested", Status: StatusChangesRequested})); err == nil {
		t.Error("a new run's Claimable takes a ticket at changes_requested")
	}
}

// claimedRound is a ticket of svc whose round, the nth of the test, was
// claimed from ready, its record failed at stage for the write that ends it,
// and the service that writes as that run.
func claimedRound(t *testing.T, svc *Service, n int, stage string) (*Ticket, *Service, *RunRecord) {
	t.Helper()
	tk := mustCreate(t, svc, Ticket{Title: "a round's ticket"})
	run := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f%02d", n)
	own := svc.As(config.ActorSaasy, run)
	rec := &RunRecord{RunID: run, Ticket: tk.ID, BuilderPart: BuilderPart{Builder: "b"}, RunEntry: claude, Attempt: AttemptRound, StartedAt: svc.now()}
	if _, err := own.ClaimRound(t.Context(), tk.ID, []string{StatusReady}, config.DefaultLimits, 2, 0, "", "round "+RoundsPlace, rec); err != nil {
		t.Fatal(err)
	}
	rec.Failure = &RunFailure{Stage: stage, Reason: "it did not go through"}
	return tk, own, rec
}

// failedRound is claimedRound's ticket failed by the run's own write.
func failedRound(t *testing.T, svc *Service, n int, stage string) (*Ticket, *Service, *RunRecord) {
	t.Helper()
	tk, own, rec := claimedRound(t, svc, n, stage)
	if _, err := own.Transition(t.Context(), tk.ID, []string{StatusClaimed}, StatusFailed, "Run failed.", rec); err != nil {
		t.Fatal(err)
	}
	return tk, own, rec
}

// Who made a task's last move to ready, as a round at ready reads it
// (Ticket.ReadiedByHand). A person's, by `--status ready` or a schedule,
// which write no comment of their own but "scheduled", set retries and the
// round's runs to 0, and leave the round. The machine's, each a comment as
// saasy carrying its run: the daemon's retry, again from the branch, and a
// round's failure that returns its ticket to ready. A person's comment that
// moves nothing after the machine's leaves the move the machine's; a
// person's ready after it is theirs; and a ticket not at ready was moved
// there by no one.
func TestTheLastMoveToReadyIsTheMachinesOrAPersons(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	machine := func(name string, tk *Ticket, err error) {
		t.Helper()
		if err != nil || tk.Status != StatusReady || tk.ReadiedByHand() {
			t.Errorf("%s: the machine's move is taken for a person's: %+v, %v", name, tk, err)
		}
		if err == nil && tk.LatestRun() == "" {
			t.Errorf("%s: the machine's move left no comment of saasy's with its run: %+v", name, tk.Comments)
		}
	}
	person := func(name string, tk *Ticket, err error) {
		t.Helper()
		if err != nil || !tk.ReadiedByHand() {
			t.Errorf("%s: a person's move is taken for the machine's: %+v, %v", name, tk, err)
		}
	}

	tk, own, _ := failedRound(t, svc, 1, "session")
	retried, _, err := own.Retry(t.Context(), tk.ID, "session", "the vendor ended it", StatusReady)
	machine("the daemon's retry", retried, err)
	commented, err := svc.Comment(t.Context(), tk.ID, "Go on, and keep the old name.")
	machine("a person's comment after the machine's move", commented, err)
	readied, err := svc.SetStatus(t.Context(), tk.ID, StatusReady)
	person("a person's ready after the machine's move", readied, err)

	tk, own, _ = failedRound(t, svc, 2, "gate")
	again, err := own.AgainFromBranch(t.Context(), tk.ID, "gate", "a check of the work's failed", StatusReady)
	machine("again from the branch", again, err)

	tk, own, rec := claimedRound(t, svc, 3, "session")
	back, err := own.TransitionBack(t.Context(), tk.ID, []string{StatusClaimed}, StatusReady, "The ticket is ready again.", rec)
	machine("a round sent back", back, err)

	tk, _, _ = failedRound(t, svc, 4, "gate")
	before, _ := svc.Store.ReadTicket(tk.ID)
	readied, err = svc.SetStatus(t.Context(), tk.ID, StatusReady)
	person("a person's ready from failed", readied, err)
	if err == nil && len(readied.Comments) != len(before.Comments) {
		t.Errorf("a person's ready wrote a comment: %+v", readied.Comments)
	}
	scheduled, err := svc.Schedule(t.Context(), mustCreate(t, svc, Ticket{Title: "parked", Status: StatusBacklog, Level: 3}).ID)
	person("a schedule", scheduled, err)
	if failed := mustCreate(t, svc, Ticket{Title: "failed", Status: StatusFailed}); failed.ReadiedByHand() {
		t.Errorf("a failed ticket with no counts is taken for one a person readied: %+v", failed)
	}
}

// The write a round makes in place of its claim on a settled pull request
// moves its task from ready to in_review with the caller's record and
// comment, its round, above round 1, and its mark as they were, pushed as a
// claim is, the record naming that round; it is refused, writing nothing,
// after a person's ready since the round's read, with another run the
// ticket's latest, and from any other status.
func TestTheSettledPullRequestsWriteStandsInPlaceOfTheClaim(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	const said = "run found the pull request merged before its claim"
	tk, own, failed := failedRound(t, svc, 5, "gate")
	if _, err := own.AgainFromBranch(t.Context(), tk.ID, "gate", "a check of the work's failed", StatusReady); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(t.Context(), tk.ID, "the poll's mark", func(x *Ticket) error { x.LastReview, x.Rounds = "2001", 2; return nil }); err != nil {
		t.Fatal(err)
	}
	settle := svc.As(config.ActorSaasy, roundRun)
	record := func(id string) *RunRecord {
		rec := roundRecord(svc, id)
		rec.Continues, rec.PRURL = failed.RunID, "https://github.com/org/api/pull/7"
		return rec
	}
	got, err := settle.SettleAtClaim(t.Context(), tk.ID, said, record(tk.ID))
	if err != nil || got.Status != StatusInReview || got.Rounds != 2 || got.LastReview != "2001" || got.Comments[len(got.Comments)-1].Text != said || got.LatestRun() != roundRun {
		t.Fatalf("the write: %+v, %v", got, err)
	}
	if onDisk, err := svc.Store.ReadRun(roundRun); err != nil || onDisk.Status != StatusInReview || onDisk.PRURL != "https://github.com/org/api/pull/7" || onDisk.Round != 2 {
		t.Errorf("the record: %+v, %v", onDisk, err)
	}
	if !claims([]string{StatusReady}, StatusInReview) || claims([]string{StatusVerifying}, StatusInReview) {
		t.Error("the write on a settled pull request is not pushed as a claim, or a run's move to in_review after its gate is")
	}

	readied, _, _ := failedRound(t, svc, 6, "gate")
	if _, err := svc.SetStatus(t.Context(), readied.ID, StatusReady); err != nil {
		t.Fatal(err)
	}
	moved, other, _ := failedRound(t, svc, 7, "gate")
	if _, err := other.AgainFromBranch(t.Context(), moved.ID, "gate", "a check of the work's failed", StatusReady); err != nil {
		t.Fatal(err)
	}
	inReview := mustCreate(t, svc, Ticket{Title: "in review", Status: StatusInReview, Rounds: 1})
	for _, c := range []struct {
		name string
		id   string
		want string
	}{
		{"after a person's ready", readied.ID, "a person set it ready since the round read it"},
		{"with another run the latest", moved.ID, "its latest run is " + other.Run + ", not run " + failed.RunID},
		{"from in_review", inReview.ID, "something else changed it"},
	} {
		was, _ := os.ReadFile(svc.Store.TicketPath(c.id))
		if _, err := settle.SettleAtClaim(t.Context(), c.id, said, record(c.id)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", c.name, err, c.want)
		}
		if now, _ := os.ReadFile(svc.Store.TicketPath(c.id)); !bytes.Equal(now, was) {
			t.Errorf("%s: the ticket was written", c.name)
		}
	}

	// Whose move put the ticket at ready is told by the run that sent it back,
	// and not by the counts: a person's word on the machine's return that
	// keeps them raised is a person's, and a first run's gate failure judged
	// again from the branch, both counts at 0, is the machine's.
	raised, own, _ := failedRound(t, svc, 8, "gate")
	if _, err := own.AgainFromBranch(t.Context(), raised.ID, "gate", "x", StatusReady); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(t.Context(), raised.ID, "a person's word", func(x *Ticket) error { x.ReturnedBy = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	persons := record(raised.ID)
	persons.Continues = own.Run
	if _, err := settle.SettleAtClaim(t.Context(), raised.ID, said, persons); err == nil || !strings.Contains(err.Error(), "a person set it ready since the round read it") {
		t.Errorf("after a person's word that keeps the counts raised: %v", err)
	}
	first, own, _ := firstRun(t, svc, 9, "gate")
	if _, err := own.AgainFromBranch(t.Context(), first.ID, "gate", "x", StatusReady); err != nil {
		t.Fatal(err)
	}
	machines := record(first.ID)
	machines.RunID, machines.Continues = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a32", own.Run
	if got, err := svc.As(config.ActorSaasy, machines.RunID).SettleAtClaim(t.Context(), first.ID, said, machines); err != nil || got.Status != StatusInReview {
		t.Errorf("after a first run's gate failure judged again from the branch: %+v, %v", got, err)
	}
}

// A run's record that cannot be looked for is not a first write for the pause to
// judge, and not a later one that goes on: the write is refused before it
// touches the record.
func TestARecordThatCannotBeLookedForIsNotWritten(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	svc.Unpaused = func() error { t.Error("the pause was asked"); return nil }
	if err := errors.Join(os.RemoveAll(svc.Store.Runs()), os.WriteFile(svc.Store.Runs(), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	run := &RunRecord{RunID: "run-1", Ticket: "ex-1234567"}
	if err := svc.WriteRun(t.Context(), run); err == nil || run.SchemaVersion != 0 {
		t.Errorf("the write: %v, the record taken up as version %d", err, run.SchemaVersion)
	}
}

func TestExportImportReproducesFilesByteForByte(t *testing.T) {
	t.Parallel()
	src := newTestService(t, "p")
	a := mustCreate(t, src, Ticket{Title: "a", Body: "body\nwith lines", Acceptance: []string{"x", "y"}})
	mustCreate(t, src, Ticket{Title: "b", DependsOn: []string{a.ID}, Urgent: true, Priority: PriorityHigh})
	if _, err := src.Comment(t.Context(), a.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	run := &RunRecord{RunID: "run-1", Ticket: a.ID, BuilderPart: BuilderPart{Builder: "b", Gate: []GateResult{{Check: "test", Passed: true}}}, RunEntry: claude, Attempt: AttemptFirst, StartedAt: src.now()}
	if err := src.WriteRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := src.Export(&buf); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(buf.String(), "\n"); lines != 3 {
		t.Fatalf("export should have 3 lines, got %d:\n%s", lines, buf.String())
	}

	dst := newTestService(t, "p")
	n, err := dst.Import(t.Context(), bytes.NewReader(buf.Bytes()))
	if err != nil || n != 3 {
		t.Fatalf("import: %d, %v", n, err)
	}
	for _, dir := range []string{"tickets", "runs"} {
		srcFiles, _ := os.ReadDir(filepath.Join(src.Store.Dir, dir))
		for _, f := range srcFiles {
			want, _ := os.ReadFile(filepath.Join(src.Store.Dir, dir, f.Name()))
			got, err := os.ReadFile(filepath.Join(dst.Store.Dir, dir, f.Name()))
			if err != nil {
				t.Fatalf("%s/%s missing after import: %v", dir, f.Name(), err)
			}
			if !bytes.Equal(want, got) {
				t.Errorf("%s/%s differs after import:\n%s\n---\n%s", dir, f.Name(), want, got)
			}
		}
	}
	if e, err := dst.Index.Get(dst.Project, a.ID); err != nil || e.Ticket.Title != "a" {
		t.Errorf("imported ticket not indexed: %v", err)
	}
	other := newTestService(t, "q")
	if _, err := other.Import(t.Context(), bytes.NewReader(buf.Bytes())); err == nil || !strings.Contains(err.Error(), "belongs to project") {
		t.Errorf("import into another project must refuse, got %v", err)
	}
}

// `ticket export` encodes its own lines, and escapes them as every --json
// output is: a body holding a direction mark, a zero-width space, a C1
// control, the combining grapheme joiner, and a variation selector reaches
// the output with none of them raw, one record a line, and each record
// imports to the files it was.
func TestTicketExportWritesOutWhatShowsAsNothing(t *testing.T) {
	t.Parallel()
	src := newTestService(t, "p")
	mustCreate(t, src, Ticket{Title: "a", Body: "a\xe2\x80\xae b\xe2\x80\x8b c\xc2\x85 d\xcd\x8f e\xef\xb8\x8f"})
	var buf bytes.Buffer
	if err := src.Export(&buf); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); strings.ContainsFunc(strings.ReplaceAll(out, "\n", ""), cli.Unseen) || strings.Count(out, "\n") != 1 || !strings.Contains(out, `a\`+`u202e b`) {
		t.Fatalf("export holds a character raw, or not one line a record:\n%q", out)
	}
	dst := newTestService(t, "p")
	if n, err := dst.Import(t.Context(), bytes.NewReader(buf.Bytes())); err != nil || n != 1 {
		t.Fatalf("import: %d, %v", n, err)
	}
	files, _ := os.ReadDir(filepath.Join(src.Store.Dir, "tickets"))
	for _, f := range files {
		want, _ := os.ReadFile(filepath.Join(src.Store.Dir, "tickets", f.Name()))
		if got, err := os.ReadFile(filepath.Join(dst.Store.Dir, "tickets", f.Name())); err != nil || !bytes.Equal(want, got) {
			t.Errorf("tickets/%s after import: %v\n%s\n---\n%s", f.Name(), err, want, got)
		}
	}
}

func TestUpdateRefusesConflictedTicket(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "x"})
	remote := *tk
	remote.Title = "remote edit"
	raw, _ := Encode(&remote)
	if err := svc.Store.KeepConflict(tk.ID, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Index.Rebuild("p", "h", svc.Store); err != nil {
		t.Fatal(err)
	}
	_, err := svc.Update(t.Context(), tk.ID, "x", func(x *Ticket) error { return nil })
	var ec *ErrConflict
	if !errors.As(err, &ec) || !strings.Contains(err.Error(), "resolve") {
		t.Fatalf("update on a conflicted ticket must refuse and name resolve, got %v", err)
	}
	resolved, err := svc.Resolve(t.Context(), tk.ID, "remote")
	if err != nil || resolved.Title != "remote edit" {
		t.Fatalf("resolve remote: %v, %+v", err, resolved)
	}
	if svc.Store.InConflict(tk.ID) {
		t.Error("conflict marker must be cleared")
	}
	if e, _ := svc.Index.Get("p", tk.ID); e == nil || e.Conflict {
		t.Error("index must clear the conflict flag")
	}
	if _, err := svc.Resolve(t.Context(), tk.ID, "local"); err == nil || !strings.Contains(err.Error(), "not in conflict") {
		t.Errorf("resolving a clean ticket must refuse, got %v", err)
	}
}

func TestDependenciesMustBeTasks(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	note := mustCreate(t, svc, Ticket{Title: "n", Type: TypeNote})
	_, err := svc.Create(t.Context(), Ticket{Title: "t", To: "b", DependsOn: []string{note.ID}})
	if err == nil || !strings.Contains(err.Error(), "only tasks can be depended on") {
		t.Fatalf("a dependency on a note must refuse, got %v", err)
	}
	_, err = svc.Create(t.Context(), Ticket{Title: "t", To: "b", DependsOn: []string{"ex-0000000"}})
	if err == nil || !strings.Contains(err.Error(), "no such ticket") {
		t.Fatalf("an unknown dependency must refuse, got %v", err)
	}
}

// A write refused before anything is written is a RefusedError, one of each
// kind, and the ticket's file is as it was; a database error of the index is
// the records' own, and is not one.
func TestUpdateTellsARefusalFromTheRecordsOwnError(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "x"})
	other := mustCreate(t, svc, Ticket{Title: "y"})
	conflicted := mustCreate(t, svc, Ticket{Title: "z"})
	remote := *conflicted
	remote.Title = "remote edit"
	raw, err := Encode(&remote)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Store.KeepConflict(conflicted.ID, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Index.Rebuild("p", "h", svc.Store); err != nil {
		t.Fatal(err)
	}
	unreadable := mustCreate(t, svc, Ticket{Title: "its file is not a ticket"})
	if err := os.WriteFile(svc.Store.TicketPath(unreadable.ID), []byte(`{"id": "`+unreadable.ID+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	pass := func(*Ticket) error { return nil }
	for _, c := range []struct {
		what, ref string
		fn        func(*Ticket) error
		as        any
	}{
		{"a reference that names no ticket", "sv-zzzzzzz", pass, new(*ErrNoTicket)},
		{"a reference that names two", "sv-", pass, new(*ErrAmbiguous)},
		{"a ticket in conflict", conflicted.ID, pass, new(*ErrConflict)},
		{"a change the ticket's rules refuse", tk.ID, func(*Ticket) error { return errors.New("not so") }, nil},
		{"a ticket file that fails validation on read", unreadable.ID, pass, new(*InvalidError)},
		{"a change that fails validation on write", other.ID, func(x *Ticket) error { x.Priority = 9; return nil }, new(*InvalidError)},
	} {
		before := map[string][]byte{}
		for _, id := range []string{tk.ID, other.ID, conflicted.ID, unreadable.ID} {
			if before[id], err = os.ReadFile(svc.Store.TicketPath(id)); err != nil {
				t.Fatal(err)
			}
		}
		_, uerr := svc.Update(t.Context(), c.ref, "x", c.fn)
		var refused *RefusedError
		if !errors.As(uerr, &refused) || (c.as != nil && !errors.As(uerr, c.as)) {
			t.Errorf("%s: want a RefusedError, got %T: %v", c.what, uerr, uerr)
		}
		for id, was := range before {
			if now, rerr := os.ReadFile(svc.Store.TicketPath(id)); rerr != nil || !bytes.Equal(now, was) {
				t.Errorf("%s: ticket %s's file was written: %v", c.what, id, rerr)
			}
		}
	}

	// The index's database fails: the records' own error, which stops a
	// command over several tickets.
	if _, err := svc.Index.db.Exec("DROP TABLE tickets"); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Update(t.Context(), tk.ID, "x", pass)
	if refused := new(*RefusedError); err == nil || errors.As(err, refused) {
		t.Errorf("a database error of the index: want the records' own error, got %T: %v", err, err)
	}
}

// A write the index refuses is put back. An update's file is restored and its
// index row, which a failed upsert never changed, is as it was, and the error
// says so; a create's file is removed, so the ticket is not filed.
func TestAWriteTheIndexRefusesIsPutBack(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "x"})
	was, err := os.ReadFile(svc.Store.TicketPath(tk.ID))
	if err != nil {
		t.Fatal(err)
	}
	for _, trigger := range []string{
		"CREATE TRIGGER no_update BEFORE UPDATE ON tickets BEGIN SELECT RAISE(ABORT, 'the index refuses'); END",
		"CREATE TRIGGER no_insert BEFORE INSERT ON tickets BEGIN SELECT RAISE(ABORT, 'the index refuses'); END",
	} {
		if _, err := svc.Index.db.Exec(trigger); err != nil {
			t.Fatal(err)
		}
	}

	_, err = svc.Update(t.Context(), tk.ID, "rename", func(x *Ticket) error { x.Title = "renamed"; return nil })
	var undone *UndoneError
	if !errors.As(err, &undone) || !strings.Contains(err.Error(), "the index refuses") || !strings.Contains(err.Error(), "ticket "+tk.ID+"'s file was restored, its index row was never changed, and nothing was committed") || strings.Contains(err.Error(), "could not be put back") {
		t.Errorf("an update the index refused: %v", err)
	}
	if now, err := os.ReadFile(svc.Store.TicketPath(tk.ID)); err != nil || !bytes.Equal(now, was) {
		t.Errorf("the update's file was not restored: %v", err)
	}
	if e, err := svc.Index.Get("p", tk.ID); err != nil || e.Ticket.Title != "x" || e.Ticket.Version != tk.Version {
		t.Errorf("the index row after the refused update: %+v, %v", e, err)
	}

	_, err = svc.Create(t.Context(), Ticket{Title: "never filed", To: "b"})
	if !errors.As(err, &undone) || !strings.Contains(err.Error(), "was not filed: its file is removed, its index row was never written, and nothing was committed") {
		t.Errorf("a create the index refused: %v", err)
	}
	files, err := os.ReadDir(svc.Store.Tickets())
	if err != nil || len(files) != 1 || files[0].Name() != tk.ID+".json" {
		t.Errorf("the tickets' folder after the refused create: %v, %v", files, err)
	}
}

// A create draws its ID again while a ticket file of the project, or an index
// row of any project, holds the one drawn, so a collision writes over
// nothing; and the delete a create's put-back makes is of the project's own
// row.
func TestACreateDrawsItsIDAgainWhileOneExists(t *testing.T) {
	svc := newTestService(t, "p")
	other := newTestService(t, "q")
	other.Index = svc.Index
	inQ := mustCreate(t, other, Ticket{Title: "project q's"})
	planted := svc.Store.TicketPath("ex-aaaaaaa")
	was := []byte("a file this create did not write\n")
	if err := os.WriteFile(planted, was, 0o644); err != nil {
		t.Fatal(err)
	}
	drawn, draws := []string{"ex-aaaaaaa", inQ.ID, "ex-ccccccc"}, 0
	newTicketID = func(string) (string, error) {
		id := drawn[min(draws, len(drawn)-1)]
		draws++
		return id, nil
	}
	t.Cleanup(func() { newTicketID = NewID })

	created := mustCreate(t, svc, Ticket{Title: "drawn again"})
	if created.ID != "ex-ccccccc" || draws != 3 {
		t.Errorf("the create took %s after %d draws, want ex-ccccccc after 3", created.ID, draws)
	}
	if now, err := os.ReadFile(planted); err != nil || !bytes.Equal(now, was) {
		t.Errorf("the planted file was written: %q, %v", now, err)
	}
	if e, err := svc.Index.Get("", inQ.ID); err != nil || e.Ticket.Project != "q" || e.Ticket.Title != "project q's" {
		t.Errorf("project q's index row: %+v, %v", e, err)
	}

	// The put-back's delete leaves another project's row under the same ID.
	if err := svc.Index.Delete("p", inQ.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Index.Get("", inQ.ID); err != nil {
		t.Errorf("a delete for project p removed project q's row: %v", err)
	}
	if err := svc.Index.Delete("q", inQ.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Index.Get("", inQ.ID); err == nil {
		t.Error("a delete for project q left its row")
	}

	// A generator that draws nothing but taken IDs is refused, and nothing is
	// written.
	drawn, draws = []string{created.ID}, 0
	if _, err := svc.Create(t.Context(), Ticket{Title: "never filed", To: "b"}); err == nil || !strings.Contains(err.Error(), "no free ticket ID") || draws != idDraws {
		t.Errorf("a create with no free ID: %v after %d draws", err, draws)
	}
	if got, err := svc.Store.ReadTicket(created.ID); err != nil || got.Title != "drawn again" || got.Version != 1 {
		t.Errorf("the ticket under the taken ID: %+v, %v", got, err)
	}
}

// As neither carries nor reads the take's memory, which the daemon's tick
// writes (TakeJudging) while a child's end copies the service on its own
// goroutine (run.FailDead). Every other field is carried; a field added to
// Service fails here until the test is told which it is. Under go test -race
// the two goroutines at the end meet nowhere, so a copy that read the take's
// memory is reported; the daemon's own test of a killed run's end beside a
// take is TestAKilledRunEndsWhileATakeRuns.
func TestAsNeitherCarriesNorReadsTheTakesMemory(t *testing.T) {
	t.Parallel()
	// takeMerge and takeHead are the take's too: only TakeJudging and the
	// helpers it calls call them, and only a test sets them.
	notCarried := map[string]bool{"refusedTip": true, "refusedHead": true, "refusedMerge": true, "refusedErr": true, "takeMerge": true, "takeHead": true, "unjudgedTip": true, "unjudgedHead": true}
	svc := &Service{
		Project: "p", Prefix: "sv", Store: Store{Dir: "/records"}, Index: &Index{}, Repo: &vcs.Repo{Dir: "/records", Held: true},
		Actor: "mayor", Machine: "host-a", Run: "r", Builders: []string{"b"}, KeptForShadowing: map[string]bool{"b": true}, Harnesses: map[string]string{"b": "claudecode"}, Thresholds: map[string]int{"b": 2},
		Place:    func(string, string, string) (charter.Placement, error) { return charter.Placement{}, nil },
		TagWords: func(tags []string) ([]string, error) { return tags, nil }, Say: func(string) {},
		Publishes: func(string) bool { return false }, Studio: vcs.Repo{Dir: "/studio", Held: true},
		Warn: func(string) {}, Wake: func() {}, Now: time.Now, Architect: true, Unattended: true, Lane: func(*Ticket) error { return nil }, Unpaused: func() error { return nil },
		Repository: func(context.Context, string) (string, error) { return "", nil },
		claimPush:  func(context.Context, string, string) error { return nil },
		fetched:    func(context.Context, string) (*Ticket, error) { return nil, nil },
		takeMerge:  func(context.Context) (vcs.PullResult, error) { return vcs.PullResult{}, nil },
		takeHead:   func(context.Context) (string, bool) { return "", false },
		refusedTip: "tip", refusedHead: "head", refusedMerge: "merge", refusedErr: errors.New("refused"),
		unjudgedTip: "tip", unjudgedHead: "head",
	}
	typ := reflect.TypeOf(*svc)
	for i := range typ.NumField() {
		if reflect.ValueOf(svc).Elem().Field(i).IsZero() {
			t.Errorf("Service.%s is not set here: set it, and say whether As carries it", typ.Field(i).Name)
		}
	}
	own := svc.As("saasy", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10")
	for i := range typ.NumField() {
		name := typ.Field(i).Name
		if carried := !reflect.ValueOf(own).Elem().Field(i).IsZero(); carried == notCarried[name] {
			t.Errorf("Service.%s: carried by As %v, want %v", name, carried, !notCarried[name])
		}
	}
	if own.Actor != "saasy" || own.Run != "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10" || own.Repo == svc.Repo || own.Repo.Name != "saasy" || own.Repo.Email != "saasy@host-a" || svc.Repo.Name != "" {
		t.Errorf("the copy writes as %s for %s, as %s <%s>; the service it was made from as %q", own.Actor, own.Run, own.Repo.Name, own.Repo.Email, svc.Repo.Name)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 200 {
			svc.refusedTip, svc.refusedHead, svc.refusedErr = "", "", nil
			svc.unjudgedTip, svc.unjudgedHead = "", ""
		}
	}()
	for range 200 {
		svc.As("saasy", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10")
	}
	<-done
}

// ticketFiles lists the names in the records' tickets/ folder.
func ticketFiles(t *testing.T, svc *Service) []string {
	t.Helper()
	entries, err := os.ReadDir(svc.Store.Tickets())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// A create draws its ID again while the one drawn is taken: 99 taken draws
// and then a free one file the ticket on draw 100, and 100 taken draws are
// refused after exactly 100, though a free one would follow, nothing written.
// The generator is a package variable: the test is serial.
func TestACreateDrawsItsIDAtMost100Times(t *testing.T) {
	svc := newTestService(t, "p")
	taken := mustCreate(t, svc, Ticket{Title: "taken"})
	was := newTicketID
	t.Cleanup(func() { newTicketID = was })
	for _, c := range []struct {
		takenDraws int
		free       string
		filed      bool
	}{{99, "ex-0000099", true}, {100, "ex-0000100", false}} {
		draws := 0
		newTicketID = func(string) (string, error) {
			draws++
			if draws <= c.takenDraws {
				return taken.ID, nil
			}
			return c.free, nil
		}
		before, rows := ticketFiles(t, svc), indexRows(t, svc)
		got, err := svc.Create(t.Context(), Ticket{To: "b", Title: "drawn"})
		switch {
		case c.filed && (err != nil || got.ID != c.free || draws != 100):
			t.Errorf("%d taken draws: %+v, %v after %d draws", c.takenDraws, got, err, draws)
		case !c.filed && (err == nil || !strings.Contains(err.Error(), "no free ticket ID in 100 draws") || draws != 100):
			t.Errorf("%d taken draws: %v after %d draws", c.takenDraws, err, draws)
		case !c.filed && !slices.Equal(ticketFiles(t, svc), before):
			t.Errorf("a refused create wrote %v", ticketFiles(t, svc))
		case !c.filed && indexRows(t, svc) != rows:
			t.Errorf("a refused create wrote the index's rows:\n%s", indexRows(t, svc))
		}
	}
}

// A task carries at most 10 tags, "at most 10" said of 11, each once, an
// alias written as its word and counted as it; a create takes levels 1 and
// 5, and stores level 0 as none.
func TestATasksTagsAreAtMost10EachOnceAndItsLevel0IsNone(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	ten := []string{"go", "python", "rust", "ruby", "java", "cli", "api", "web", "docs", "test"}
	if got, err := svc.Create(t.Context(), Ticket{To: "b", Title: "ten", Level: 2, Tags: ten}); err != nil || len(got.Tags) != 10 {
		t.Errorf("10 tags: %+v, %v", got, err)
	}
	alias, err := svc.Create(t.Context(), Ticket{To: "b", Title: "an alias", Level: 2, Tags: []string{"golang"}})
	if err != nil {
		t.Fatal(err)
	}
	if stored, err := svc.Store.ReadTicket(alias.ID); err != nil || !slices.Equal(stored.Tags, []string{"go"}) {
		t.Errorf("golang alone is stored as %+v, %v", stored, err)
	}
	before, rows := ticketFiles(t, svc), indexRows(t, svc)
	for name, c := range map[string]struct {
		tags []string
		says string
	}{
		"11 tags":              {append(slices.Clone(ten), "sql"), "at most 10"},
		"a tag twice":          {[]string{"cli", "cli"}, "tags names cli twice"},
		"golang and go as one": {[]string{"go", "golang"}, `tags names go twice, as "golang"`},
	} {
		if _, err := svc.Create(t.Context(), Ticket{To: "b", Title: "tags", Level: 2, Tags: c.tags}); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want it refused, saying %q", name, err, c.says)
		}
	}
	if !slices.Equal(ticketFiles(t, svc), before) || indexRows(t, svc) != rows {
		t.Errorf("a refused create wrote %v, or the index's rows", ticketFiles(t, svc))
	}
	for _, level := range []int{1, 5} {
		if got, err := svc.Create(t.Context(), Ticket{To: "b", Title: "levelled", Level: level}); err != nil || got.Level != level {
			t.Errorf("level %d: %+v, %v", level, got, err)
		}
	}
	none, err := svc.Create(t.Context(), Ticket{To: "b", Title: "no level"})
	if err != nil {
		t.Fatal(err)
	}
	if raw := mustRead(t, svc.Store.TicketPath(none.ID)); bytes.Contains(raw, []byte(`"level"`)) || none.Level != 0 {
		t.Errorf("level 0 is stored: %s", raw)
	}
}

// A task blocked at round 3 past its Builder's threshold of 2, with nothing
// approved, waits: a person's move to backlog, in_progress, in_review,
// changes_requested, or done is refused, naming approve and close; at round 3
// with round 2 approved it still waits; and schedule refuses it as no task in
// the backlog. Nothing is written.
func TestAWaitingTaskIsRefusedEveryMoveAndTheSchedule(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	for _, approved := range []int{0, 2} {
		waiting := mustCreate(t, svc, Ticket{Title: "waits", Status: StatusBlocked, Rounds: 3, Approved: approved})
		if !waiting.WaitsForApproval(svc.threshold(waiting.To)) {
			t.Fatalf("the fixture at round 3, %d approved, does not wait", approved)
		}
		was, rows := mustRead(t, svc.Store.TicketPath(waiting.ID)), indexRows(t, svc)
		for _, status := range []string{StatusBacklog, StatusInProgress, StatusInReview, StatusChangesRequested, StatusDone} {
			_, err := svc.SetStatus(t.Context(), waiting.ID, status)
			if err == nil || !strings.Contains(err.Error(), "saasy ticket approve "+waiting.ID) || !strings.Contains(err.Error(), "saasy ticket close "+waiting.ID) {
				t.Errorf("%d approved, a move to %s: %v", approved, status, err)
			}
		}
		if _, err := svc.Schedule(t.Context(), waiting.ID); err == nil || !strings.Contains(err.Error(), "not a task in the backlog") {
			t.Errorf("%d approved, its schedule: %v", approved, err)
		}
		if now := mustRead(t, svc.Store.TicketPath(waiting.ID)); !bytes.Equal(now, was) {
			t.Errorf("%d approved: a refused move wrote the ticket", approved)
		}
		if indexRows(t, svc) != rows {
			t.Errorf("%d approved: a refused move wrote the index's rows", approved)
		}
	}
}

// A ticket is written as canonical JSON: its title's <, &, and > as they are,
// an indent of two spaces, its ID first and its version next, a closing line
// feed, at mode 0644, renamed over a link at its place, whose target is left
// as it was. A conflict's copy is kept with the bytes it was given.
func TestATicketIsWrittenCanonicalAndAConflictsCopyAsGiven(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "<a & b>"})
	path := svc.Store.TicketPath(tk.ID)
	raw := string(mustRead(t, path))
	if !strings.HasPrefix(raw, "{\n  \"id\": \""+tk.ID+"\",\n  \"schema_version\": ") || !strings.HasSuffix(raw, "\n}\n") || !strings.Contains(raw, "\n  \"title\": \"<a & b>\",\n") {
		t.Errorf("the ticket's file:\n%s", raw)
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o644 {
		t.Errorf("the ticket's file's mode: %v, %v", info, err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Comment(t.Context(), tk.ID, "over the link"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || !strings.Contains(string(mustRead(t, path)), "over the link") {
		t.Errorf("the ticket's place after a write over a link: %v, %v", info, err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != raw {
		t.Errorf("the link's target after the write: %q, %v", got, err)
	}
	if info, err := os.Lstat(target); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the link's target's mode: %v, %v", info, err)
	}
	given := []byte("{\"id\":\"" + tk.ID + "\",    \"title\": \"<a & b>\"}")
	if err := svc.Store.KeepConflict(tk.ID, given); err != nil {
		t.Fatal(err)
	}
	if got := mustRead(t, svc.Store.ConflictPath(tk.ID)); !bytes.Equal(got, given) {
		t.Errorf("the conflict's copy: %q, want %q", got, given)
	}
}

// search lists the tickets it finds by their last change, newest first:
// three updated A, then B, then C, as C, B, A, whatever order they were
// filed in.
func TestSearchListsTheNewestChangeFirst(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	a := mustCreate(t, svc, Ticket{Title: "needle one"})
	c := mustCreate(t, svc, Ticket{Title: "needle two"})
	b := mustCreate(t, svc, Ticket{Title: "needle three"})
	mustCreate(t, svc, Ticket{Title: "hay"})
	for _, tk := range []*Ticket{a, b, c} {
		if _, err := svc.Comment(t.Context(), tk.ID, "touched"); err != nil {
			t.Fatal(err)
		}
	}
	found, err := svc.Index.Search("p", "needle")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range found {
		got = append(got, e.Ticket.ID)
	}
	if want := []string{c.ID, b.ID, a.ID}; !slices.Equal(got, want) {
		t.Errorf("search: %v, want %v", got, want)
	}
}
