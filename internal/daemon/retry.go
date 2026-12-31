package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The retries (internal/run/judge.go's table): a failed run a daemon started
// is judged by its record, by its stage, the cause of a stop, the Builder's
// declaration, and the vendor's structured fields, and never by its text. The
// record is this machine's copy for a child's end, an adopted run's among
// them, or the failure the daemon wrote for it; for a dead run it is the
// record the daemon completed when it failed the run (dead.go), from this
// machine's copy, or from the records' copy for another machine's run that
// rule 3 failed. A failure that is the machine's is tried again, twice at
// most, counted on the ticket; the work's own gate failure goes back from its
// branch inside its round, counted on the runs of its round and not its
// retries, and bounded by the limit on the runs in a round, the rounds' cap
// not holding a run inside its round; a failure only the Chief can mend, and
// any other of the work's own, waits for the Chief. A run started by hand is
// never judged: it is no child of the daemon's, and when it is found dead its
// record does not say unattended, so it is failed and not tried again.

// The verdicts of the judgement, the table's (run.Judge): again, a new run of
// the ticket, back where returnTo says; again from the branch; gate again; and
// wait, the ticket failed for the Chief.
const (
	verdictAgain      = run.VerdictAgain
	verdictFromBranch = run.VerdictFromBranch
	verdictGateAgain  = run.VerdictGateAgain
	verdictWait       = run.VerdictWait
)

// judgement is the table's verdict on a failed run (run.Judgement): vendor
// read by the hold (vendorWordOf), ended by retry, chiefs by wayOn.
type judgement struct {
	verdict string
	why     string
	vendor  bool
	ended   bool
	chiefs  []string
}

// accountErrors are the names for a cause no new run mends: the login or the
// account, which the Chief sees to (run.AccountErrors). All but saasy's own
// for a subscription account's folder (runner.LoginFolderError) are the
// vendor's, and the run names such a session's end the vendor's.
var accountErrors = run.AccountErrors

// judge is the retries' table over a failed run's record (run.Judge), the
// one function a real run's end and a shadow's tries are judged by.
func judge(rec *ticket.RunRecord) judgement {
	j := run.Judge(rec)
	return judgement{verdict: j.Verdict, why: j.Why, vendor: j.Vendor, ended: j.Ended, chiefs: j.Chiefs}
}

// retryTimeout bounds the daemon's write of a retry, as a run's own records
// write is bounded (run.recordTimeout).
const retryTimeout = 5 * time.Minute

// endRecord is the record of a child's run as this machine keeps it, in the
// run's directory (run.Kept), after the child has ended: the copy no session
// can write, and not the records folder, which the take from the Architect's
// clone fills. nil, and said, when it cannot be read or is the record of
// another ticket's run or Builder's: the end is then not judged.
func (s *server) endRecord(c *child, runID string) *ticket.RunRecord {
	rec, err := run.Kept(s.o.Paths, runID)
	if err == nil && (rec.Ticket != c.Ticket || rec.Builder != c.Builder) {
		err = fmt.Errorf("it is the record of a run of ticket %s by %s", rec.Ticket, rec.Builder)
	}
	if err != nil {
		s.log.Warn("this machine's record of the run could not be read; its end is not judged, and its ticket is as the run left it", "ticket", c.Ticket, "builder", c.Builder, "run", runID, "error", err.Error())
		return nil
	}
	return rec
}

// retry judges a run that has ended, by its record rec, when it failed, and
// acts on the judgement: for again or gate again it raises the ticket's
// retries as the run, below the bound (ticket.Service.Retry), the ticket
// going back for again where returnTo says; for gate again the same write names
// the run as owed a gate-again on the ticket, which the daemon starts at the
// first tick with room (startOwed), and only while the ticket is addressed to
// the Builder whose
// run it judges, any other's being owed none and told both ways on
// (notJudgedAgain); for again from the branch it moves the ticket back the
// same way with no retry counted (fromBranch). A ticket that a person or another
// run took up since the run failed is refused there, said, and left as it
// is; so is any other write refused before anything was written
// (ticket.RefusedError), said as a refusal and not as a write that failed,
// and one the records lock kept out (ticket.LockTimeoutError), said as a
// write not made (retryError). A run of another machine's, which only rule 3
// judges, that is judged gate again waits instead (owedElsewhere). A run that
// returned its own ticket for its next round (returned) is said and judged
// nothing of: its vendor's trouble was weighed for the hold before (judgeEnd).
// Called on the child's own goroutine, after its end has been recorded, and
// bounded by retryTimeout, which a stopping daemon's wait counts
// (childStopBound); or, for a dead run the daemon failed (dead.go), by the
// rule that failed it, at the start or at a tick.
func (s *server) retry(id, builder, runID string, rec *ticket.RunRecord) {
	attrs := []any{"ticket", id, "builder", builder, "run", runID}
	if rec.Status == ticket.StatusBlocked {
		// The work's own end with its branch at origin, which the run wrote
		// itself, or the write in a claim's place at the rounds' cap or at the
		// limit on the round's runs: nothing to judge, and a person's word
		// next. Those writes verified nothing: a round's branch is at the
		// commit it continued, and a new run's write names no branch at all.
		attrs = append(attrs, "round", rec.Round)
		if rec.Branch == "" && rec.VerifiedCommit == "" && rec.ContinuedCommit == "" {
			s.log.Info("run ended blocked with no branch of its own; the ticket waits in its round for a person's --status ready, a parking, or a close", attrs...)
			return
		}
		at := []any{"commit", rec.VerifiedCommit}
		if rec.VerifiedCommit == "" {
			at = []any{"continued_commit", rec.ContinuedCommit}
		}
		// A cap end a gate-again takes up has a third way on, which the daemon
		// never takes itself.
		if run.CapEnded(rec) {
			s.log.Info("run ended blocked, its branch at origin, "+run.CapEnds()+"; the ticket waits in its round for a person's --status ready, which continues the branch inside it, a parking, a gate-again, which judges its commit as it stands, or a close", append(attrs, at...)...)
			return
		}
		s.log.Info("run ended blocked, its branch at origin; the ticket waits in its round for a person's --status ready, which continues the branch inside it, a parking, or a close", append(attrs, at...)...)
		return
	}
	if rec.Status != ticket.StatusFailed || rec.Failure == nil {
		return
	}
	if at, ok := s.returned(id, rec); ok {
		s.log.Info("run returned the ticket for its next round: the machine cut its session short with nothing committed, so nothing is judged", append(attrs, "session_end", rec.SessionEnd, "status", at)...)
		return
	}
	j := judge(rec)
	attrs = append(attrs, "stage", rec.Failure.Stage, "judged", j.verdict, "why", j.why)
	switch {
	case j.verdict == verdictWait:
		s.log.Info("run failed; the ticket waits for the Chief", attrs...)
		if (j.ended || len(j.chiefs) > 0) && gateAgainTakes(rec) {
			s.wayOn(id, runID, rec, j, attrs)
		}
		return
	case j.verdict == verdictFromBranch:
		s.fromBranch(id, runID, rec, attrs)
		return
	case j.verdict == verdictGateAgain && rec.Machine != "" && rec.Machine != s.svc.Machine:
		s.owedElsewhere(id, runID, rec, attrs)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), retryTimeout)
	defer cancel()
	own := s.svc.As(config.ActorSaasy, runID)
	var t *ticket.Ticket
	var retried bool
	var err error
	to := returnTo(rec)
	if j.verdict == verdictGateAgain {
		t, retried, err = own.RetryGate(ctx, id, rec.Failure.Stage, rec.Failure.Reason, rec.Builder, func(t *ticket.Ticket) string {
			return s.o.Secrets.Redact(fmt.Sprintf("no retry after run %s failed at %s: %s. %s", runID, rec.Failure.Stage, rec.Failure.Reason, s.notJudgedAgain(t, rec)))
		})
	} else {
		t, retried, err = own.Retry(ctx, id, rec.Failure.Stage, rec.Failure.Reason, to)
	}
	switch {
	case err != nil:
		s.retryError(err, attrs)
	case !retried && j.verdict == verdictGateAgain && t.To != rec.Builder:
		s.log.Info("run failed; its verified commit is not judged again, the ticket being another Builder's now, so no retry is spent, and the ticket waits for the Chief", append(attrs, "now", t.To)...)
	case !retried:
		s.log.Warn(ticket.NoRetryComment, attrs...)
	case j.verdict == verdictGateAgain:
		s.log.Info("run failed; its verified commit is to be judged again at the first tick with room", append(attrs, "retries", t.Retries)...)
	default:
		s.log.Info("run failed; the ticket is returned to "+to+" for another run", append(attrs, "retries", t.Retries)...)
	}
}

// notJudgedAgain says of ticket t, addressed to another Builder than the one
// whose run rec is, that the commit the run verified is not judged again,
// why, and both ways on (run.OthersGate): a gate-again judges a commit for
// the login its session held, the run's Builder's, and is refused for any
// other, so none is owed and none is promised.
func (s *server) notJudgedAgain(t *ticket.Ticket, rec *ticket.RunRecord) string {
	return fmt.Sprintf("Commit %s, which run %s verified, is not judged again: the run was builder %s's, and the ticket is builder %s's now. %s",
		shortID(rec.VerifiedCommit), rec.RunID, printableBuilder(rec.Builder), printableBuilder(t.To), run.OthersGate(t, rec, s.svc.Machine))
}

// returnTo is the status a run judged again, or again from the branch,
// returns its ticket to: the one a round's claim took it from (claimed_from),
// which a round's record and a gate-again's of a round name, changes_requested
// for a round that answered a review, so that the review is answered again,
// with the gate's report before it after a gate failure; ready for any
// other record.
func returnTo(rec *ticket.RunRecord) string {
	if rec.ClaimedFrom != "" {
		return rec.ClaimedFrom
	}
	return ticket.StatusReady
}

// returned reports whether rec is the record of a run that returned its own
// ticket for its next round, told by the one rule of its shape
// (run.SentBackRecord), beside a ticket that stands where such a run
// leaves it, changes_requested or ready, as this machine's records read now;
// and that status. A record of that shape whose ticket stands failed, a
// person's status, is judged as any other, as is one whose ticket cannot be
// read.
func (s *server) returned(id string, rec *ticket.RunRecord) (string, bool) {
	if !run.SentBackRecord(rec) {
		return "", false
	}
	t, err := s.svc.Store.ReadTicket(id)
	if err != nil || (t.Status != ticket.StatusChangesRequested && t.Status != ticket.StatusReady) {
		return "", false
	}
	return t.Status, true
}

// againReasonMax bounds the failure's reason in the comment of a run judged
// again from the branch, in runes.
const againReasonMax = 600

// fromBranch is the judgement again from the branch acted on
// (run.VerdictFromBranch): the ticket moved from failed to where returnTo
// says, with no retry counted, its comment naming the run, the stage, and the
// reason, made printable by the run's one-line filter, redacted before and
// after (run.Secrets.RedactPrintable), and cut
// (ticket.Service.AgainFromBranch), one commit, pushed, under the guard a
// retry keeps; the pick then continues the branch inside its round with the
// gate's report as its input, under the limit on the runs in a round, the run
// that reaches it writing blocked in place of its claim. Bounded as a retry
// is.
func (s *server) fromBranch(id, runID string, rec *ticket.RunRecord, attrs []any) {
	ctx, cancel := context.WithTimeout(context.Background(), retryTimeout)
	defer cancel()
	to := returnTo(rec)
	reason := vcs.Printable(s.o.Secrets.RedactPrintable(rec.Failure.Reason), againReasonMax)
	if _, err := s.svc.As(config.ActorSaasy, runID).AgainFromBranch(ctx, id, rec.Failure.Stage, reason, to); err != nil {
		s.retryError(err, attrs)
		return
	}
	s.log.Info("run failed at its gate on a check of its own; the ticket is returned to continue its branch with the gate's report, no retry counted", append(attrs, "status", to)...)
}

// retryError says the retry whose write returned err, by what err is: a
// write refused or never made is a Warn, and only a write that failed, or
// may have been made, is an Error. The judged run's guard (judgedLatest) is
// said by the refusal's own reason, as unsaid says it, never as a move where
// it was none.
func (s *server) retryError(err error, attrs []any) {
	var refused *ticket.RetryRefusedError
	var refusal *ticket.RefusedError
	var held *ticket.LockTimeoutError
	var undone *ticket.UndoneError
	var unknown *ticket.UnknownCommitError
	switch {
	case errors.As(err, &refused):
		s.log.Warn("run failed, and it is not tried again, the ticket refusing it: "+run.Printable(refused.Why), attrs...)
	case errors.As(err, &refusal):
		// Refused before anything was written (ticket.Service.Update): a ticket
		// in conflict, a reference that names no one ticket, a file that fails
		// validation. The records are as they were, and no write failed.
		s.log.Warn("the retry was refused, and nothing was written; the ticket waits for the Chief", append(attrs, "refused", err.Error())...)
	case errors.As(err, &held):
		// The records lock could not be had within its wait: another saasy
		// process held it throughout, and the write was never made.
		s.log.Warn("the retry was not written: another saasy process held the records throughout its wait, and nothing was written; the ticket waits for the Chief", append(attrs, "error", err.Error())...)
	case errors.As(err, &undone):
		s.log.Error("the retry was not written: its write failed and was put back; the ticket waits for the Chief", append(attrs, "error", err.Error())...)
	case errors.As(err, &unknown):
		// HEAD could not be read: the commit may be there or not, and the
		// ticket is left as the retry wrote it either way, a gate-again owed
		// with it.
		s.log.Error("the retry may have been written: its commit failed, and whether it was made could not be found out, so the ticket is left as the retry wrote it, committed or not", append(attrs, "error", err.Error())...)
	default:
		s.log.Error("the retry's write failed; the ticket waits for the Chief", append(attrs, "error", err.Error())...)
	}
}

// gateAgainTakes reports whether `saasy run --gate-again` takes up the
// verified commit of a run failed as rec says: at the gate, the push, or the
// pull request; at collect after verifying it; or at run, which the daemon
// records from a copy the run left at verifying.
func gateAgainTakes(rec *ticket.RunRecord) bool {
	return rec.VerifiedCommit != "" && rec.Failure != nil && slices.Contains([]string{run.StageGate, run.StagePush, run.StagePR, run.StageCollect, run.StageRun}, rec.Failure.Stage)
}

// wayOn says on the ticket of a run judged to wait by what ended its session
// (judgement.ended) that its verified commit waits for a person's word, and
// both ways on: `saasy run <ticket> --gate-again` on the run's machine, which
// pushes the commit and judges it, opening its pull request with no new
// session; or `saasy ticket update <ticket> --status ready`, which starts a
// new branch and leaves the commits in the clone the sweep spares. A commit
// the record says is at origin is judged there, and its clone is not spared,
// so the gate-again alone is named. A wait for failed checks only the Chief
// can mend (judgement.chiefs) names them, the ones marked the Chief's apart
// from the ones whose record does not say who can mend them, and its two ways
// on: the gate-again, which judges the commit with no new session, led by the
// limit, the allowance, or the charter mended where a check is marked the
// Chief's; or the ready, which sends the work back for a round on the branch
// with the gate's report. No mended base is named: the gate's settings are
// read at the record's own base commit, which a gate-again keeps. A ticket
// that is another Builder's by the write is told the ways on that hold for
// it, the address back before the gate-again (run.OthersGate). Written
// once, as saasy with the run, bounded as a retry is, only where the ticket
// still stands failed with the judged run its latest
// (ticket.Service.JudgedComment); no retry is counted.
func (s *server) wayOn(id, runID string, rec *ticket.RunRecord, j judgement, attrs []any) {
	ctx, cancel := context.WithTimeout(context.Background(), retryTimeout)
	defer cancel()
	on := ""
	if rec.Machine != "" && rec.Machine != s.svc.Machine {
		on = " on " + rec.Machine
	}
	var marked, unmarked []string
	for _, g := range rec.Gate {
		switch {
		case !slices.Contains(j.chiefs, g.Check) || g.Passed:
		case g.Mend == ticket.MendChief:
			marked = append(marked, "`"+run.Printable(g.Check)+"`")
		default:
			unmarked = append(unmarked, "`"+run.Printable(g.Check)+"`")
		}
	}
	ways := fmt.Sprintf("`saasy run %s --gate-again`%s pushes the verified commit and judges it, opening its pull request with no new session; `saasy ticket update %s --status ready` starts a new branch and leaves the commits in the spared clone", id, on, id)
	switch {
	case len(j.chiefs) > 0 && rec.Pushed:
		ways = fmt.Sprintf("`saasy run %s --gate-again`%s judges the commit at origin, with no new session, and opens its pull request where it passes; or `saasy ticket update %s --status ready` sends the work back for a round on the branch with the gate's report", id, on, id)
	case rec.Pushed:
		ways = fmt.Sprintf("`saasy run %s --gate-again`%s judges it, at origin already, and opens its pull request, with no new session", id, on)
	}
	mended := ""
	if len(marked) > 0 {
		mended = "once the limit, the allowance, or the charter is mended, "
	}
	ways = mended + ways
	why := j.why
	var named []string
	if len(marked) > 0 {
		named = append(named, "the failed checks that are the Chief's to mend: "+strings.Join(marked, ", "))
	}
	if len(unmarked) > 0 {
		named = append(named, "the failed checks whose record does not say who can mend them: "+strings.Join(unmarked, ", "))
	}
	if len(named) > 0 {
		why += " (" + strings.Join(named, "; ") + ")"
	}
	text := func(t *ticket.Ticket) string {
		if t.To != rec.Builder {
			ways = fmt.Sprintf("%sthe run was builder %s's, and the ticket is builder %s's now, so %s", mended, printableBuilder(rec.Builder), printableBuilder(t.To), run.OthersGate(t, rec, rec.Machine))
		}
		return s.o.Secrets.Redact(fmt.Sprintf("no retry after run %s failed at %s: %s. Its commit %s is verified and waits for a person's word: %s", runID, rec.Failure.Stage, why, shortID(rec.VerifiedCommit), ways))
	}
	if err := s.judgedComment(ctx, id, runID, text); err != nil {
		s.unsaid(err, "the ticket does not say that its verified commit waits for a person's word; it waits for the Chief all the same", attrs)
	}
}

// judgedComment writes a comment after run runID was judged
// (ticket.Service.JudgedComment), which ends no wait of the ticket's shadow.
func (s *server) judgedComment(ctx context.Context, id, runID string, text func(*ticket.Ticket) string) error {
	t, err := s.svc.As(config.ActorSaasy, runID).JudgedComment(ctx, id, text)
	if err == nil {
		s.commented(id, t.Version-1)
	}
	return err
}

// unsaid logs a comment on a judged run that was not written (JudgedComment):
// refused, where the ticket is no longer as the judged run left it, a warning
// that says the refusal's own reason (judgedLatest's five: the ticket moved, a
// newer run took it up, or the records' copy of the run could not be read, is
// a run of another ticket, or is not failed), made printable, and nothing
// written, so that no older run is made the ticket's latest again; any other
// failure the error what says.
func (s *server) unsaid(err error, what string, attrs []any) {
	var refused *ticket.RetryRefusedError
	if errors.As(err, &refused) {
		s.log.Warn("the comment on the judged run is not written, the ticket refusing it: "+run.Printable(refused.Why), attrs...)
		return
	}
	s.log.Error(what, append(attrs, "error", err.Error())...)
}

// shortID is a commit's ID as saasy says one, its first ten characters.
func shortID(commit string) string {
	if len(commit) > 10 {
		return commit[:10]
	}
	return commit
}

// owedElsewhere is the judgement gate again on a run of another machine (rule
// 3, failOverdue): the verified commit is in that machine's clone, and a
// gate-again started here would be refused and spend the retry, so none is
// spent. The ticket stays failed, its comment saying the gate-again is owed on
// that machine, where the Chief runs it by hand or returns the ticket: both
// ways are named, since that machine's own record of the run may have ended
// blocked, its records write lost, and its gate-again then takes it up only
// where the run ended at a cap it takes up (run.CapEnds), with its commit
// verified and pushed, and refuses any other blocked end. For a ticket that is
// another Builder's by the write none is said to be owed: the address back is
// named before the gate-again (run.OthersGate). Written as saasy
// with the run, bounded as a retry is, only where the ticket still stands
// failed with the judged run its latest (ticket.Service.JudgedComment).
func (s *server) owedElsewhere(id, runID string, rec *ticket.RunRecord, attrs []any) {
	ctx, cancel := context.WithTimeout(context.Background(), retryTimeout)
	defer cancel()
	blocked := fmt.Sprintf("where %s's own record of the run ended blocked, its gate-again takes it up only where the run ended %s, with its commit verified and pushed, and refuses any other blocked end", rec.Machine, run.CapEnds())
	text := func(t *ticket.Ticket) string {
		ways := fmt.Sprintf("a gate-again is owed on %s, whose clone holds the verified commit: `saasy run %s --gate-again` there; %s, and `saasy ticket update %s --status ready` returns the ticket", rec.Machine, id, blocked, id)
		if t.To != rec.Builder {
			ways = fmt.Sprintf("the verified commit is in %s's clone, and is not judged again while the ticket is builder %s's, the run having been builder %s's: %s; %s", rec.Machine, printableBuilder(t.To), printableBuilder(rec.Builder), run.OthersGate(t, rec, rec.Machine), blocked)
		}
		return s.o.Secrets.Redact(fmt.Sprintf("no retry after run %s failed at %s: %s (%s)", runID, rec.Failure.Stage, rec.Failure.Reason, ways))
	}
	if err := s.judgedComment(ctx, id, runID, text); err != nil {
		s.unsaid(err, "the ticket does not say that a gate-again is owed on the run's machine; it waits for the Chief all the same", append(attrs, "machine", rec.Machine))
		return
	}
	s.log.Info("run of another machine failed; its verified commit is that machine's, so no retry is spent here, and the ticket waits for the Chief", append(attrs, "machine", rec.Machine)...)
}

// owedHere reports whether failed ticket t is owed a gate-again that this
// daemon is to start: its record names the run to be judged, which is still its
// latest and is this machine's, whose clone holds the commit; and none of it
// goes. The record is the one memory of the debt, so that a daemon started again
// owes it still. A run that cannot be read leaves it owed, for a later tick: it
// is said once until why changes, and kept in unread.
func (s *server) owedHere(t *ticket.Ticket, unread map[string]string) bool {
	owed := t.GateAgainOwed
	if owed == "" || owed != t.LatestRun() || s.children.Running(t.ID) {
		return false
	}
	rec, err := s.svc.Store.ReadRun(owed)
	if err != nil {
		said := s.owedUnread[t.ID]
		s.sayOnce(&said, "the run that a ticket's gate-again judges could not be read; it is owed still, and looked at again at the next tick", err.Error(), "ticket", t.ID, "run", owed)
		unread[t.ID] = said
		return false
	}
	return rec.Machine == "" || rec.Machine == s.svc.Machine
}

// dropGate settles the gate-again that ticket t is owed as dropped, said going
// on from "the gate-again this ticket was owed" with why and what a person
// runs. A daemon that is stopping writes nothing: the next one owes it still.
func (s *server) dropGate(ctx context.Context, t *ticket.Ticket, said string) {
	if ctx.Err() != nil {
		return
	}
	s.judgedWithout(t.ID)
	s.settleGate(t.ID, t.Version, t.GateAgainOwed, fmt.Sprintf("%s drops the gate-again this ticket was owed%s", s.svc.Machine, said))
}

// unregisteredWords are why the gate-again of ticket t is dropped where the
// charter does not register its Builder, and what a person runs (dropGate).
func (s *server) unregisteredWords(t *ticket.Ticket) string {
	return fmt.Sprintf(": its Builder %s is not registered in the charter. Run it by hand, `saasy run %s --gate-again` on %s, once its Builder is registered. `saasy serve status` on %s and the daemon's log there say more.", printableBuilder(t.To), t.ID, s.svc.Machine, s.svc.Machine)
}

// refuseGate settles the gate-again of child c, whose start ended as what says
// before it took its ticket up: refused for good, so the ticket says why and what
// a person runs. why goes on the ticket as it is, so the caller takes the secrets
// out of it. Where the ticket changed since the start, it was refused as it was
// then, and the next tick judges what it is now.
func (s *server) refuseGate(c *child, what, why string) {
	s.settleGate(c.Ticket, c.Version, c.Judges, fmt.Sprintf("the gate-again owed %s: %s; run it by hand once that is mended, `saasy run %s --gate-again` on %s, or return the ticket for another run, `saasy ticket update %s --status ready`", what, why, c.Ticket, s.svc.Machine, c.Ticket))
}

// settleGate ends the gate-again of run owed that ticket id is owed, with none
// made, and says text as the machine with no run, in one write
// (ticket.Service.SettleGateAgain), where the ticket is still at version. A
// write that fails leaves it owed, for the next tick. Bounded as a retry is.
func (s *server) settleGate(id string, version int, owed, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), retryTimeout)
	defer cancel()
	_, err := s.svc.As(config.ActorSaasy, "").SettleGateAgain(ctx, id, owed, version, s.o.Secrets.Redact(text))
	var changed *ticket.RetryRefusedError
	switch {
	case err == nil:
		s.log.Info("the gate-again owed is not made, and the ticket says why; it waits for the Chief", "ticket", id, "run", owed)
	case errors.As(err, &changed):
		s.log.Info("the ticket changed since its gate-again was judged; the next tick judges whether it is still owed", "ticket", id, "run", owed, "why", run.Printable(changed.Why))
	default:
		s.log.Warn("the ticket does not say why its gate-again is not made, since that could not be written; it is owed still, for the next tick to judge", "ticket", id, "run", owed, "error", err.Error())
	}
}
