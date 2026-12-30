package run

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The failure of a run whose own process could not record it is
// written for it: the ticket to failed and the run's record completed from
// this machine's copy, stage run, the reason, ended_at, as saasy with the
// run's ID, in one transition, whatever became of the caller's context. A
// ticket that moved on, and a run that opened its pull request, are not
// written over.
func TestADeadRunsFailureIsRecordedForIt(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	svc, rec := claimedRun(t, p, config.Limits{RunTimeout: config.Duration(10 * time.Minute)}.WithDefaults())
	copy, err := Kept(p, boundRun)
	if err != nil {
		t.Fatal(err)
	}
	stopping, stop := context.WithCancel(context.Background())
	stop()
	at := time.Date(2026, 10, 9, 11, 30, 0, 0, time.UTC)
	reason := "the run was still going past its time limit of 10m0s, and was killed"
	moved, failed, err := FailDead(stopping, svc, copy, reason, at)
	if err != nil {
		t.Fatalf("FailDead: %v", err)
	}
	if moved.Status != ticket.StatusFailed || len(moved.Comments) != 1 {
		t.Fatalf("the ticket: %+v", moved)
	}
	if failed.Status != ticket.StatusFailed || failed.Failure == nil || failed.Failure.Stage != StageRun || failed.RunID != boundRun {
		t.Errorf("the record returned is not the one written: %+v", failed)
	}
	if c := moved.Comments[0]; c.Author != config.ActorSaasy || c.Run != boundRun || c.Text != "Run "+boundRun+" failed at run on host-a: "+reason {
		t.Errorf("the comment on the ticket: %+v", c)
	}
	got, err := svc.Store.ReadRun(boundRun)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != ticket.StatusFailed || got.Failure == nil || *got.Failure != (ticket.RunFailure{Stage: StageRun, Reason: reason}) || got.EndedAt == nil || !got.EndedAt.Equal(at) {
		t.Errorf("the record's end: %+v, %+v, %v", got.Status, got.Failure, got.EndedAt)
	}
	// The rest of the record is the run's own, as its copy had it.
	if got.Branch != rec.Branch || got.BaseCommit != rec.BaseCommit || got.Model != rec.Model || got.Effort != rec.Effort ||
		!got.StartedAt.Equal(rec.StartedAt) || got.Machine != "host-a" || got.Limits == nil || *got.Limits != *rec.Limits || got.Versions["saasy"] != "test" {
		t.Errorf("the record is not whole: %+v", got)
	}
	if copy.Status != ticket.StatusInProgress || copy.Failure != nil {
		t.Errorf("the record handed in was changed: %+v", copy)
	}

	if _, _, err := FailDead(context.Background(), svc, copy, "again", at); err == nil || !strings.Contains(err.Error(), "something else changed it") {
		t.Errorf("a ticket that is failed already must not be written over: %v", err)
	}
	opened := *copy
	opened.PRURL = "https://github.com/org/api/pull/7"
	if _, _, err := FailDead(context.Background(), svc, &opened, reason, at); err == nil || !strings.Contains(err.Error(), "--status in_review") {
		t.Errorf("a run that opened its pull request must not be failed: %v", err)
	}
}

// The record written for a round names the pull request of the run it continued,
// since the poll goes by the latest record alone; not one that record says has
// settled; and where the record cannot be read, the ticket says so.
func TestADeadRoundsRecordNamesItsTicketsPullRequest(t *testing.T) {
	t.Parallel()
	const before, url = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f19", "https://github.com/org/api/pull/7"
	for _, row := range []struct{ was, pull string }{{ticket.StatusInReview, url}, {ticket.StatusFailed, ""}, {"", ""}} {
		p := config.Paths{Root: t.TempDir()}
		svc, rec := claimedRun(t, p, config.Limits{RunTimeout: config.Duration(10 * time.Minute)}.WithDefaults())
		if row.was != "" {
			was := *rec
			was.RunID, was.Status, was.PRURL = before, row.was, url
			if row.was == ticket.StatusFailed {
				was.Failure = &ticket.RunFailure{Stage: ticket.StageReview, Reason: "it was closed"}
			}
			if err := svc.WriteRun(t.Context(), &was); err != nil {
				t.Fatal(err)
			}
		}
		round := *rec
		round.Continues = before
		moved, _, err := FailDead(t.Context(), svc, &round, "its process is gone", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		got, err := svc.Store.ReadRun(boundRun)
		if said := strings.Contains(moved.Comments[len(moved.Comments)-1].Text, "The record of run "+before); err != nil || got.PRURL != row.pull || said != (row.was == "") {
			t.Errorf("continuing a run at %q: %+v, %v; the ticket says %+v", row.was, got, err, moved.Comments)
		}
	}
}

// A run that failed and kept its failure in this machine's
// copy, its records write refused, leaves its ticket where a going run
// leaves it. Its failure is written for it with the stage, the reason, and
// the cause the copy holds, not the dead run's reason.
func TestADeadRunsOwnFailureIsKept(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	svc, _ := claimedRun(t, p, config.Limits{RunTimeout: config.Duration(10 * time.Minute)}.WithDefaults())
	copy, err := Kept(p, boundRun)
	if err != nil {
		t.Fatal(err)
	}
	own := ticket.RunFailure{Stage: StagePush, Reason: "the push was refused", Cause: ticket.CauseInterrupt}
	copy.Status, copy.Failure = ticket.StatusFailed, &own
	at := time.Date(2026, 10, 9, 11, 30, 0, 0, time.UTC)
	moved, failed, err := FailDead(context.Background(), svc, copy, "the run's process is gone", at)
	if err != nil {
		t.Fatalf("FailDead: %v", err)
	}
	if c := moved.Comments[len(moved.Comments)-1]; moved.Status != ticket.StatusFailed || c.Run != boundRun || c.Text != "Run "+boundRun+" failed at push on host-a: the push was refused" {
		t.Errorf("the ticket: %s, %+v", moved.Status, moved.Comments)
	}
	got, err := svc.Store.ReadRun(boundRun)
	if err != nil || got.Failure == nil || *got.Failure != own || *failed.Failure != own || got.EndedAt == nil || !got.EndedAt.Equal(at) {
		t.Errorf("the record written: %+v, %v; returned: %+v", got, err, failed.Failure)
	}
}
