package ticket

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// approvalRun is the nth run of an approval test, as a run's ID.
func approvalRun(n int) string { return fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6%03d", n) }

// inReviewAt is a task of svc in review at round rounds with approved, the
// poll's mark at mark, whose latest run is the nth run of the test, and the
// service that writes as that run, as the poll writes.
func inReviewAt(t *testing.T, svc *Service, n, rounds, approved int, mark string) (*Ticket, *Service) {
	t.Helper()
	tk := mustCreate(t, svc, Ticket{Title: "in review", Status: StatusInReview, Rounds: rounds, Approved: approved, RoundRuns: 2, LastReview: mark})
	own := svc.As(config.ActorSaasy, approvalRun(n))
	if _, err := own.Comment(t.Context(), tk.ID, "Run opened its pull request."); err != nil {
		t.Fatal(err)
	}
	return tk, own
}

// The poll's move on a request for changes that starts a round past the
// threshold, unapproved, writes blocked in place of changes_requested in the
// write that raises the round, the mark at the review the round would answer,
// the round's runs started again, the wait's comment naming the round, and no
// run's record. A round the threshold lets start on its own moves to
// changes_requested as before. The threshold at 1, 2, and 3 each waits at its
// own round, and an earlier round approved is not this one's approval.
func TestARequestForChangesPastTheThresholdWaitsForTheChief(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	n := 0
	for _, c := range []struct {
		name                       string
		threshold, rounds, approve int
		waits                      bool
	}{
		{"round 2 with the default", 2, 1, 0, false},
		{"round 3 with the default", 2, 2, 0, true},
		{"round 2 at threshold 1", 1, 1, 0, true},
		{"round 3 at threshold 3", 3, 2, 0, false},
		{"round 4 at threshold 3", 3, 3, 0, true},
		{"round 4 with round 3 approved", 2, 3, 3, true},
	} {
		n++
		tk, own := inReviewAt(t, svc, n, c.rounds, c.approve, "2000")
		before := len(svc.Store.RunsOf(tk.ID))
		got, err := own.MarkReviews(t.Context(), tk.ID, StatusInReview, "2000", "2001", StatusChangesRequested, c.threshold, "review `2001` starts round `"+RoundsPlace+"`", WaitComment(tk.ID, "2001"))
		want, said := StatusChangesRequested, fmt.Sprintf("review `2001` starts round `%d`", c.rounds+1)
		if c.waits {
			want, said = StatusBlocked, fmt.Sprintf("round `%d` waits for the Chief's approval to answer review `2001`: `saasy ticket approve %s`, or `saasy ticket close %s`", c.rounds+1, tk.ID, tk.ID)
		}
		if err != nil || got.Status != want || got.Rounds != c.rounds+1 || got.RoundRuns != 0 || got.LastReview != "2001" || got.Approved != c.approve || got.Comments[len(got.Comments)-1].Text != said {
			t.Errorf("%s: %+v, %v; want %s saying %q", c.name, got, err, want, said)
		}
		if got != nil && got.WaitsForApproval(c.threshold) != c.waits {
			t.Errorf("%s: waits for approval %v, want %v", c.name, !c.waits, c.waits)
		}
		if after := len(svc.Store.RunsOf(tk.ID)); after != before {
			t.Errorf("%s: the poll's move wrote %d run records", c.name, after-before)
		}
	}
}

// The Chief's approval: `saasy ticket approve` sets a waiting task's approved
// to its round and moves it from blocked to changes_requested, raising
// nothing, with a comment naming the round and the review it will answer,
// after which its round's claim is taken. It is refused, writing nothing, for
// a note, a task that is not blocked, one blocked at a round its Builder's
// threshold lets start on its own, one whose round is approved already, and
// from the Architect's session; and the threshold is the Builder's own.
func TestTheChiefsApprovalReturnsAWaitingRoundToChangesRequested(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	svc.Thresholds = map[string]int{"c": 3}
	waiting := mustCreate(t, svc, Ticket{Title: "waits", Status: StatusBlocked, Rounds: 3, RoundRuns: 1, LastReview: "2001", Approved: 2})
	got, err := svc.Approve(t.Context(), waiting.ID)
	said := "round `3` approved by the Chief: the ticket is at changes_requested for it, and the round answers review `2001`"
	if err != nil || got.Status != StatusChangesRequested || got.Approved != 3 || got.Rounds != 3 || got.RoundRuns != 1 || got.LastReview != "2001" || got.Version != waiting.Version+1 || got.Comments[len(got.Comments)-1].Text != said || got.Comments[len(got.Comments)-1].Author != svc.Actor {
		t.Fatalf("the approval: %+v, %v", got, err)
	}
	if onDisk, err := svc.Store.ReadTicket(waiting.ID); err != nil || onDisk.Approved != 3 || onDisk.Status != StatusChangesRequested {
		t.Errorf("the approval on disk: %+v, %v", onDisk, err)
	}
	own := svc.As(config.ActorSaasy, approvalRun(1))
	rec := &RunRecord{RunID: own.Run, Ticket: waiting.ID, RunEntry: claude, Attempt: AttemptRound, StartedAt: svc.now(), BuilderPart: BuilderPart{Builder: "b"}}
	if claimed, err := own.ClaimRound(t.Context(), waiting.ID, []string{StatusChangesRequested}, config.DefaultLimits, 2, 3, "", "round "+RoundsPlace, rec); err != nil || claimed.Status != StatusClaimed || rec.Round != 3 {
		t.Errorf("the approved round's claim: %+v, %v", claimed, err)
	}
	unmarked := mustCreate(t, svc, Ticket{Title: "no review", Status: StatusBlocked, Rounds: 3})
	if got, err := svc.Approve(t.Context(), unmarked.ID); err != nil || got.Comments[len(got.Comments)-1].Text != "round `3` approved by the Chief: the ticket is at changes_requested for it" {
		t.Errorf("an approval with no review marked: %+v, %v", got, err)
	}

	architect := *svc
	architect.Architect = true
	for _, c := range []struct {
		name string
		svc  *Service
		tk   Ticket
		want string
	}{
		{"a note", svc, Ticket{Title: "a note", Type: TypeNote}, "is a note; only a task's round is approved"},
		{"a task not blocked", svc, Ticket{Title: "asked", Status: StatusChangesRequested, Rounds: 3}, "is changes_requested, and an approval is given to a task blocked at a round that waits for it"},
		{"a round that starts on its own", svc, Ticket{Title: "on its own", Status: StatusBlocked, Rounds: 2}, "blocked at round 2, which starts on its own (rounds_before_approval is 2 for builder b)"},
		{"a round within its Builder's own threshold", svc, Ticket{Title: "on its own at 3", To: "c", Status: StatusBlocked, Rounds: 3}, "blocked at round 3, which starts on its own (rounds_before_approval is 3 for builder c)"},
		{"a round approved already", svc, Ticket{Title: "approved", Status: StatusBlocked, Rounds: 3, Approved: 3}, "blocked at round 3, which the Chief approved already"},
		{"from the Architect's session", &architect, Ticket{Title: "the clone's", Status: StatusBlocked, Rounds: 3}, "the take refuses approved from the Architect's clone"},
	} {
		tk := mustCreate(t, svc, c.tk)
		was, _ := os.ReadFile(svc.Store.TicketPath(tk.ID))
		_, err := c.svc.Approve(t.Context(), tk.ID)
		var refused *RefusedError
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want a refusal holding %q", c.name, err, c.want)
		}
		if now, _ := os.ReadFile(svc.Store.TicketPath(tk.ID)); !bytes.Equal(now, was) {
			t.Errorf("%s: the refused approval wrote the ticket", c.name)
		}
	}
}

// `saasy ticket approve`'s help says it is refused wherever the session's
// marker is set to any value but the empty one; the refusal itself is
// TestApproveIsRefusedUnderAnySessionsMarker's, in the integration tier.
func TestTheApprovesHelpSaysAnySessionsMarkerRefusesIt(t *testing.T) {
	t.Parallel()
	project := ""
	help := strings.Join(strings.Fields(newApproveCmd(&cli.Output{}, &project).Long), " ")
	if !strings.Contains(help, "refused wherever "+config.EnvSession+" is set to any value but the empty one, before the records are opened") {
		t.Errorf("the help does not say the marker refuses it:\n%s", help)
	}
}

// A person's ready from the wait: any move of a person's on a task that waits
// for the Chief's approval, a ready above all, is refused before any write,
// naming the approval and a close; a task blocked at a round that starts on
// its own, or whose round is approved, is moved to ready as before, and the
// threshold is its Builder's.
func TestAPersonsReadyOnAWaitingTicketIsRefused(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	svc.Thresholds = map[string]int{"c": 3}
	waiting := mustCreate(t, svc, Ticket{Title: "waits", Status: StatusBlocked, Rounds: 3})
	was, _ := os.ReadFile(svc.Store.TicketPath(waiting.ID))
	for _, status := range []string{StatusReady, StatusFailed} {
		_, err := svc.SetStatus(t.Context(), waiting.ID, status)
		if err == nil || !strings.Contains(err.Error(), "waits for the Chief's approval") || !strings.Contains(err.Error(), "`saasy ticket approve "+waiting.ID+"`") || !strings.Contains(err.Error(), "`saasy ticket close "+waiting.ID+"`") {
			t.Errorf("a person's %s on a waiting ticket: %v", status, err)
		}
	}
	if now, _ := os.ReadFile(svc.Store.TicketPath(waiting.ID)); !bytes.Equal(now, was) {
		t.Error("the refused move wrote the ticket")
	}
	for _, tk := range []Ticket{
		{Title: "on its own", Status: StatusBlocked, Rounds: 2},
		{Title: "approved", Status: StatusBlocked, Rounds: 3, Approved: 3},
		{Title: "on its own at 3", To: "c", Status: StatusBlocked, Rounds: 3},
	} {
		filed := mustCreate(t, svc, tk)
		if got, err := svc.SetStatus(t.Context(), filed.ID, StatusReady); err != nil || got.Status != StatusReady {
			t.Errorf("%s: a person's ready: %+v, %v", tk.Title, got, err)
		}
	}
}

// A change of a waiting task's Builder: to a Builder whose threshold reaches
// the task's round, which would lift the wait, it is refused before any
// write, naming the approval and a close; a task blocked at a round that
// starts on its own, or whose round is approved, is readdressed as before,
// and the threshold is the Builder's the task names.
func TestAWaitingTasksBuilderIsHeldAgainstAChange(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	svc.Thresholds = map[string]int{"c": 3}
	readdress := func(id, to string) (*Ticket, error) {
		return svc.Update(t.Context(), id, "to "+to, func(x *Ticket) error { return svc.readdress(x, to) })
	}
	waiting := mustCreate(t, svc, Ticket{Title: "waits", Status: StatusBlocked, Rounds: 3})
	was, _ := os.ReadFile(svc.Store.TicketPath(waiting.ID))
	_, err := readdress(waiting.ID, "c")
	var refused *RefusedError
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "blocked at round 3, which waits for the Chief's approval, and it keeps its Builder b") || !strings.Contains(err.Error(), "`saasy ticket approve "+waiting.ID+"`") || !strings.Contains(err.Error(), "`saasy ticket close "+waiting.ID+"`") {
		t.Errorf("a waiting task readdressed: %v", err)
	}
	if now, _ := os.ReadFile(svc.Store.TicketPath(waiting.ID)); !bytes.Equal(now, was) {
		t.Error("the refused readdress wrote the ticket")
	}
	for _, c := range []struct {
		tk Ticket
		to string
	}{
		{Ticket{Title: "on its own", Status: StatusBlocked, Rounds: 2}, "c"},
		{Ticket{Title: "approved", Status: StatusBlocked, Rounds: 3, Approved: 3}, "c"},
		{Ticket{Title: "on its own at 3", To: "c", Status: StatusBlocked, Rounds: 3}, "b"},
		{Ticket{Title: "asked", Status: StatusChangesRequested, Rounds: 3}, "c"},
	} {
		filed := mustCreate(t, svc, c.tk)
		if got, err := readdress(filed.ID, c.to); err != nil || got.To != c.to || got.Status != c.tk.Status {
			t.Errorf("%s: readdressed to %s: %+v, %v", c.tk.Title, c.to, got, err)
		}
	}
}

// A waiting task's Builder written with a control character, as plain git
// can write a record's to, reaches the readdress refusal with the character
// taken out: the refusal names the Builder and holds no control character.
func TestTheReaddressRefusalPrintsItsBuilderWithoutControlCharacters(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	escape := string(rune(0x1b))
	waiting := mustCreate(t, svc, Ticket{Title: "waits", Status: StatusBlocked, Rounds: 3})
	if _, err := svc.Update(t.Context(), waiting.ID, "by hand", func(x *Ticket) error { x.To = "b" + escape + "[2J"; return nil }); err != nil {
		t.Fatal(err)
	}
	_, err := svc.Update(t.Context(), waiting.ID, "to c", func(x *Ticket) error { return svc.readdress(x, "c") })
	if err == nil || !strings.Contains(err.Error(), "it keeps its Builder b[2J while it waits") || strings.ContainsFunc(err.Error(), unicode.IsControl) {
		t.Errorf("the readdress refusal of a Builder holding a control character: %q", err)
	}
}

// A ticket's life through the wait with the default threshold: the opening
// pull request, round 1; a request for changes that starts round 2, which is
// claimed and pushed; a second that starts round 3, which waits blocked with
// the mark at its review and no record written; a merge seen on another ticket
// while it waits, which moves that one to done; the Chief's approval; round
// 3's claim and its run; and a request for changes after it, which starts
// round 4 and waits again.
func TestATicketsLifeThroughTheWaitAndTheApproval(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "a life"})
	n := 0
	// ran claims the ticket for a run and moves it to in_review, on the pull
	// request it opens or on the one it keeps.
	ran := func(name string, opened bool, claim func(own *Service, rec *RunRecord) (*Ticket, error)) *Service {
		t.Helper()
		n++
		own := svc.As(config.ActorSaasy, approvalRun(100+n))
		rec := &RunRecord{RunID: own.Run, Ticket: tk.ID, RunEntry: claude, Attempt: AttemptRound, StartedAt: svc.now(), BuilderPart: BuilderPart{Builder: "b"}}
		if _, err := claim(own, rec); err != nil {
			t.Fatalf("%s: the claim: %v", name, err)
		}
		rec.PRURL = "https://github.com/org/api/pull/7"
		move := own.Transition
		if opened {
			move = func(ctx context.Context, id string, from []string, _, comment string, rec *RunRecord) (*Ticket, error) {
				return own.TransitionOpened(ctx, id, from, comment, rec)
			}
		}
		if _, err := move(t.Context(), tk.ID, []string{StatusClaimed}, StatusInReview, "Run pushed to its pull request.", rec); err != nil {
			t.Fatalf("%s: in review: %v", name, err)
		}
		return own
	}
	asked := func(own *Service, mark, review string, want string, round int) *Ticket {
		t.Helper()
		got, err := own.MarkReviews(t.Context(), tk.ID, StatusInReview, mark, review, StatusChangesRequested, 2, "review starts round "+RoundsPlace, WaitComment(tk.ID, review))
		if err != nil || got.Status != want || got.Rounds != round || got.LastReview != review {
			t.Fatalf("the request for changes %s: %+v, %v; want %s at round %d", review, got, err, want, round)
		}
		return got
	}
	round := func(rounds int) func(own *Service, rec *RunRecord) (*Ticket, error) {
		return func(own *Service, rec *RunRecord) (*Ticket, error) {
			read, err := svc.Store.ReadTicket(tk.ID)
			if err != nil {
				return nil, err
			}
			rec.Continues = read.LatestRun()
			return own.ClaimRound(t.Context(), tk.ID, []string{StatusChangesRequested}, config.DefaultLimits, 2, rounds, "", "round "+RoundsPlace, rec)
		}
	}

	first := ran("round 1", true, func(own *Service, rec *RunRecord) (*Ticket, error) {
		rec.Attempt = AttemptFirst
		return own.ClaimRun(t.Context(), tk.ID, 2, 3, rec)
	})
	asked(first, "", "r1", StatusChangesRequested, 2)
	second := ran("round 2", false, round(2))
	records := len(svc.Store.RunsOf(tk.ID))
	waiting := asked(second, "r1", "r2", StatusBlocked, 3)
	if !waiting.WaitsForApproval(2) || len(svc.Store.RunsOf(tk.ID)) != records || !strings.HasPrefix(waiting.Comments[len(waiting.Comments)-1].Text, "round `3` waits for the Chief's approval to answer review `r2`") {
		t.Errorf("the wait at round 3: %+v, %d records, was %d", waiting, len(svc.Store.RunsOf(tk.ID)), records)
	}

	// A merge seen on another waiting ticket moves it to done from blocked.
	other, merged := inReviewAt(t, svc, 98, 2, 0, "")
	if _, err := merged.MarkReviews(t.Context(), other.ID, StatusInReview, "", "q1", StatusChangesRequested, 2, "", WaitComment(other.ID, "q1")); err != nil {
		t.Fatal(err)
	}
	mergedRec := &RunRecord{RunID: merged.Run, Ticket: other.ID, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(), BuilderPart: BuilderPart{Builder: "b"}, Status: StatusInReview}
	if done, err := merged.TransitionLatest(t.Context(), other.ID, StatusBlocked, StatusDone, "merged", mergedRec); err != nil || done.Status != StatusDone {
		t.Errorf("a merge seen while it waits: %+v, %v", done, err)
	}

	if approved, err := svc.Approve(t.Context(), tk.ID); err != nil || approved.Status != StatusChangesRequested || approved.Approved != 3 || approved.Rounds != 3 {
		t.Fatalf("the approval: %+v, %v", approved, err)
	}
	third := ran("round 3", false, round(3))
	if rec := svc.Store.LatestRun(tk.ID); rec == nil || rec.Round != 3 || rec.RunID != third.Run {
		t.Errorf("round 3's run: %+v", rec)
	}
	again := asked(third, "r2", "r3", StatusBlocked, 4)
	if again.Approved != 3 || !again.WaitsForApproval(2) {
		t.Errorf("round 4 waits again: %+v", again)
	}
}
