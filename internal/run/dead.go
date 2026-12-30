package run

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// Kept reads this machine's own copy of a run's record, as the run left it
// in its directory at its last transition (attempt.keep): a plain file, read
// through no link, that is a valid record of the run its directory is named
// for.
func Kept(p config.Paths, runID string) (*ticket.RunRecord, error) { return kept(p, runID) }

// FailDead records the failure of a run whose own process could not record
// it: one the daemon killed past its bound, or one whose process is
// gone. The ticket is moved to failed with the run's record, rec, completed:
// the failure at StageRun with reason, and ended_at at. It is written as
// saasy with the run's ID, by the one transition write, with the comment a
// run's own failure leaves on its ticket, naming the branch at origin when
// the copy says pushed (but for a head the host answered elsewhere, of which
// the run's own says nothing of origin) and what the session left
// uncommitted, and is bounded at recordTimeout whatever becomes of ctx. The
// record names the pull request of the run it continued (continuedPull).
//
// rec is the run's record as the run last wrote it: this machine's copy
// (Kept), or the records' for a run of another machine; it is not changed.
// A copy the run itself left as failed, its failure kept there when its
// records write did not go through (attempt.fail), keeps that failure, its
// stage, reason, and cause, in place of the one reason names. The record
// completed is returned beside the ticket: it is what the daemon judges,
// since this machine's copy keeps the run as it was left. A copy the run left
// as blocked, whose records write failed, is the run's own end: the ticket
// is moved to blocked with the comment the run's
// own write would have left (blockedComment), and the record returned is
// blocked, which the daemon judges nothing of. The ticket must stand where a
// run that has not ended leaves it: a ticket the run or anyone else has
// moved on is not written over, and the transition refuses it. A run that
// opened its pull request is not failed.
func FailDead(ctx context.Context, svc *ticket.Service, rec *ticket.RunRecord, reason string, at time.Time) (*ticket.Ticket, *ticket.RunRecord, error) {
	if rec.PRURL != "" {
		return nil, nil, fmt.Errorf("run %s opened its pull request, %s, and is not failed: set its ticket with `saasy ticket update %s --status in_review`", rec.RunID, printable(rec.PRURL), rec.Ticket)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	failed := *rec
	ended := at.UTC()
	machine := rec.Machine
	if machine == "" {
		machine = svc.Machine
	}
	own := svc.As(config.ActorSaasy, rec.RunID)
	// The poll goes by the ticket's latest record alone, which this one becomes.
	pull, unknown := continuedPull(svc, rec)
	failed.PRURL = pull
	from := []string{ticket.StatusClaimed, ticket.StatusInProgress, ticket.StatusVerifying}
	if rec.Status == ticket.StatusBlocked && rec.Failure == nil {
		if failed.EndedAt == nil {
			failed.EndedAt = &ended
		}
		t, err := own.Transition(ctx, rec.Ticket, from, ticket.StatusBlocked, blockedComment(rec, machine, "")+unknown, &failed)
		if err != nil {
			return nil, nil, err
		}
		return t, &failed, nil
	}
	failure := ticket.RunFailure{Stage: StageRun, Reason: reason}
	if rec.Status == ticket.StatusFailed && rec.Failure != nil {
		failure = *rec.Failure
	}
	failed.Failure, failed.EndedAt = &failure, &ended
	comment := fmt.Sprintf("Run %s failed at %s on %s: %s", rec.RunID, failure.Stage, machine, failure.Reason)
	// The run's own comment names nothing of origin for a head the host
	// answered elsewhere (judge), and lists what was left uncommitted.
	if failure.Stage != StagePR || !strings.Contains(failure.Reason, movedOnTheHost) {
		comment += originLine(rec)
	}
	comment += uncommittedLine(rec.Uncommitted) + unknown
	t, err := own.Transition(ctx, rec.Ticket, from, ticket.StatusFailed, comment, &failed)
	if err != nil {
		return nil, nil, err
	}
	return t, &failed, nil
}

// continuedPull is the pull request that the record of the run which rec
// continued names, "" for none and for one it says has settled; and where that
// record cannot be read, the line that says so on the ticket.
func continuedPull(svc *ticket.Service, rec *ticket.RunRecord) (pull, unknown string) {
	if rec.Continues == "" {
		return "", ""
	}
	was, err := svc.Store.ReadRun(rec.Continues)
	if err != nil {
		return "", fmt.Sprintf("\nThe record of run %s, which it continued, could not be read, so its record names no pull request, and a merge of one is not seen: %s", printable(rec.Continues), printable(err.Error()))
	}
	if was.Ticket != rec.Ticket || was.PullSettled() {
		return "", ""
	}
	return was.PRURL, ""
}
