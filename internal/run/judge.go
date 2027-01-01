package run

import (
	"slices"

	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The retry table says which failures are tried again: a failed run is judged
// by its record, by its stage, the cause of a stop, the Builder's declaration,
// and the vendor's structured fields, and never by its text. The daemon judges
// a real run's end by it (its retry), and a shadow's end too, counted on the
// shadow's own records, here and in the daemon alike (ShadowNow), and the
// scores read a run's result by it (NoResult) and its gate returns
// (GateReturn).

// The verdicts of the judgement.
const (
	// VerdictAgain: a new run of the ticket, which goes back to ready, or to
	// where a round's claim took it from.
	VerdictAgain = "again"
	// VerdictFromBranch: the work's own gate failure, its branch at origin,
	// which the next run can mend there: the ticket back where VerdictAgain
	// sends it, with no retry counted, the next run continuing the branch
	// inside its round with the gate's report as its input, under the limit on
	// the runs in a round, which writes the ticket blocked in place of that
	// run's claim.
	VerdictFromBranch = "again from the branch"
	// VerdictGateAgain: `run --gate-again --unattended`, the verified commit
	// judged, pushed, and opened once more, with no session.
	VerdictGateAgain = "gate again"
	// VerdictWait: the ticket stays failed for the Chief.
	VerdictWait = "wait"
)

// Judgement is the verdict on a failed run, and why, in a few words for the
// log; Vendor marks the table's row "again, after the vendor hold": the
// vendor's passing trouble, which the hold reads, carried on the wait of a
// refused commit too, which the session rows would otherwise have judged.
// Ended marks a wait that what ended the session decided (sessionWaits),
// whatever the stage: its verified commit waits for a person's word. Account
// marks the account row: a session the vendor ended on a refused login or
// account, or one whose subscription account's folder saasy found holding
// what Claude Code does not write there (AccountErrors), which waits with the
// account held, its end not the work's. Chiefs are the failed checks of a
// gate failure only
// the Chief can mend (CheckMend), by name, on the wait they decide: the
// ticket is told which they are and both ways on.
type Judgement struct {
	Verdict string
	Why     string
	Vendor  bool
	Ended   bool
	Account bool
	Chiefs  []string
}

// sessionWaits are the ends of a session (the record's session_end) that
// wait whatever stage the failure after them names: the work's own account,
// which reaches no pull request
// without a person's word, and a session the launcher could not trust. The
// vendor's errors and an interrupt fall to the stage rows.
var sessionWaits = map[string]string{
	ticket.SessionDeclared:     "the Builder declared the ticket failed",
	ticket.SessionCap:          "the session reached a cap of the work's",
	ticket.SessionTimeLimit:    "the run's time limit stopped the session",
	ticket.SessionOwnTimeLimit: "the session's own time limit stopped it",
	ticket.SessionStopped:      "the session was stopped at its own time limit, or for breaking the run's rules",
	ticket.SessionUntrusted:    "the launcher could not trust the session after it ran",
}

// Judge is the retry table over a failed run's record: a pure function
// of the record, which says nothing of where the record came from. What
// ended the session, on a record whose session ran (session_end), is asked
// before any stage row: an end of sessionWaits waits whatever the stage, the
// salvage's push or credential, or a kill mid-salvage the daemon recorded at
// run. Collect's refusal of a commit (refused_commit) is asked next and waits
// whatever its stage and cause: unfinished
// records a refusal of an unsuccessful session's salvage at session, where
// the session rows would send a vendor's or an interrupt's end again, and a
// refusal under the salvage carries the stop's cause, which did not cause it.
// A stage the table does not name waits; at collect and the scan, so does the
// work's own failure, and at either and the gate one the run's time limit
// caused, each said for what it is; a failure at collect with a verified
// commit and no cause is not the work's, since collect had verified it. A gate
// that got no CI lane is gated again, whatever the change alone had failed. At
// the gate, a cause judged first, the failed checks of the record's gate list
// say who can mend them, by the one rule GateMend: any the Chief's, or one
// that names no mend,
// waits for the Chief whatever the others are, the ticket told which checks
// are the Chief's and both ways on; else any the machine failed is gated again
// on retries, as a failed launch is tried again; else every one the work's,
// the work's own failure, goes again from the branch where the record says
// pushed, and waits where it does not; and none is the gate's own error,
// judged gate again as a failed push is: a report that holds no failure is
// sent back to no round.
func Judge(rec *ticket.RunRecord) Judgement {
	stage, cause := "", ""
	if rec.Failure != nil {
		stage, cause = rec.Failure.Stage, rec.Failure.Cause
	}
	if why, ok := sessionWaits[rec.SessionEnd]; ok {
		switch rec.SessionEnd {
		case ticket.SessionDeclared:
			why += " (" + rec.Declared + ")"
		case ticket.SessionCap:
			why += " (" + rec.Outcome + ")"
		}
		return Judgement{Verdict: VerdictWait, Why: why + ", whatever its failure at " + stage + " after it", Ended: true}
	}
	if rec.RefusedCommit != "" {
		// The hold reads a vendor's end with a refusal as the vendor's trouble
		// all the same, and never as an answer.
		return Judgement{Verdict: VerdictWait, Why: "collect refused the branch's commit " + shortCommit(rec.RefusedCommit) + ", and the ticket waits whatever ended the session or stopped the run",
			Vendor: stage == StageSession && judgeSession(rec, cause).Vendor}
	}
	switch stage {
	case StageLaunch:
		return Judgement{Verdict: VerdictAgain, Why: "the launch's own proofs or files failed before any session"}
	case StageSession:
		return judgeSession(rec, cause)
	case StageRun:
		if rec.VerifiedCommit != "" {
			return Judgement{Verdict: VerdictGateAgain, Why: "the run was ended from outside after its commit was verified"}
		}
		return Judgement{Verdict: VerdictAgain, Why: "the run was ended from outside before a commit was verified"}
	case StageCollect, StageGate:
		switch gateOwn := stage == StageGate && cause == "" && rec.VerifiedCommit != ""; {
		case cause == ticket.CauseCIWait:
			return Judgement{Verdict: VerdictGateAgain, Why: "the gate got no CI lane in the time a run waits for one, and nothing has judged the commit"}
		case cause == ticket.CauseInterrupt && rec.VerifiedCommit != "":
			return Judgement{Verdict: VerdictGateAgain, Why: "the run was interrupted at " + stage + " after its commit was verified"}
		case cause == ticket.CauseInterrupt:
			return Judgement{Verdict: VerdictAgain, Why: "the run was interrupted at " + stage + " before a commit was verified"}
		case stage == StageCollect && cause == "" && rec.VerifiedCommit != "":
			// Its move to verifying was not written, with no stop and no time
			// limit: the commit is verified and nothing has judged it, the
			// interrupt row's state, which a gate-again takes up.
			return Judgement{Verdict: VerdictGateAgain, Why: "the run failed at collect after its commit was verified, and nothing has judged the commit"}
		case gateOwn:
			return judgeGate(rec)
		}
	case StageScan:
		// An interrupt here says the stop had come when the failure was
		// written, not that it caused it: a scan that found a secret just
		// before the stop carries it too, and a gate-again refuses a last run
		// failed at the scan (scanRefused).
		if cause == ticket.CauseInterrupt {
			return Judgement{Verdict: VerdictWait, Why: "the run was interrupted at " + stage + ", and the scan may have found a secret before the stop"}
		}
	case StagePush, StagePR:
		return Judgement{Verdict: VerdictGateAgain, Why: "the verified commit did not reach its pull request"}
	case StageReview:
		// Written by the poll, which judges nothing: the row says
		// what a later reader of the record would find.
		return Judgement{Verdict: VerdictWait, Why: "the pull request was closed without merging, and the Chief returns the ticket"}
	}
	if cause == ticket.CauseTimeLimit {
		return Judgement{Verdict: VerdictWait, Why: "the run's time limit passed at " + stage}
	}
	return Judgement{Verdict: VerdictWait, Why: "the failure at " + stage + " is the work's"}
}

// judgeGate is the table's gate rows for a run that failed at its gate with a
// verified commit and no cause, by who can mend its failed checks
// (GateMend).
func judgeGate(rec *ticket.RunRecord) Judgement {
	commit := shortCommit(rec.VerifiedCommit)
	switch GateMend(rec) {
	case ticket.MendChief:
		// No round can mend a limit, an allowance, or the charter, and the
		// Chief's way on with no session is the gate-again; a check whose
		// record names no mark waits with them.
		var chiefs []string
		marked := false
		for _, g := range rec.Gate {
			if !g.Passed && CheckMend(g) == ticket.MendChief {
				chiefs = append(chiefs, g.Check)
				marked = marked || g.Mend == ticket.MendChief
			}
		}
		why := "the gate failed the branch's commit " + commit + " on a check only the Chief can mend"
		if !marked {
			why = "the gate failed the branch's commit " + commit + " on a check whose record does not say who can mend it"
		}
		return Judgement{Verdict: VerdictWait, Why: why, Chiefs: chiefs}
	case ticket.MendMachine:
		// The commit is verified and unjudged by a gate that could judge it.
		return Judgement{Verdict: VerdictGateAgain, Why: "the gate could not judge the branch's commit " + commit + " on a check the machine failed, and nothing has judged the commit"}
	case ticket.MendWork:
		if rec.Pushed {
			// The branch was pushed before the gate judged it:
			// the next run continues it with the gate's report as its input.
			return Judgement{Verdict: VerdictFromBranch, Why: "the gate failed the branch's commit " + commit + " on checks of its own, and the branch is at origin"}
		}
		return Judgement{Verdict: VerdictWait, Why: "the gate failed the branch's commit " + commit + " on checks of its own, and the record does not say the branch reached origin"}
	}
	// No check failed: none ran, or every one that ran passed. The gate's own
	// error, the commit verified and unjudged.
	return Judgement{Verdict: VerdictGateAgain, Why: "the gate failed no check of the verified commit, its own error, and nothing has judged the commit"}
}

// judgeSession is the table's rows for a run that failed at its session,
// cause the failure's (failure.cause), once Judge has asked what ended the
// session (session_end): a record that names it reaches here only for the
// vendor's errors and an interrupt, and one written before it for any end.
// The Builder's declaration is asked first, then the causes that wait, since a session that ended on one can
// look like one the vendor did not answer: a missing login ends on a result
// of terminal reason api_error, and a session stopped by a time limit has no
// result. An interrupt is the run's stop and not the vendor's doing. A
// session stopped with no cause on its failure was stopped by the launcher
// alone: at the session's own time limit (limits.timeout), or for breaking
// the run's rules; either is the work's. A result of subtype success with the
// terminal reason api_error is one the vendor marks is_error, which the
// record does not keep. A Codex turn the server ended
// (session_end server), failed on OpenAI's side with a failure upstream in
// its broker's record (turn_failed, its api_error the failure's kind, OpenAI
// not reached among them by broker.Upstream) or interrupted, is the vendor's
// as a Claude session the vendor ended is;
// a turn_failed with none is the work's.
// Anything else is the session's own end.
func judgeSession(rec *ticket.RunRecord, cause string) Judgement {
	switch {
	case rec.Declared != "":
		return Judgement{Verdict: VerdictWait, Why: "the Builder declared the ticket failed (" + rec.Declared + ")"}
	case rec.LoginFolder || rec.APIError == runner.LoginFolderError:
		why := "saasy found the subscription account's folder holding what Claude Code does not write there (" + runner.LoginFolderError + ")"
		if rec.APIError != "" && rec.APIError != runner.LoginFolderError {
			why += ", and the vendor's own error was " + rec.APIError
		}
		return Judgement{Verdict: VerdictWait, Why: why, Account: true}
	case slices.Contains(AccountErrors, rec.APIError):
		return Judgement{Verdict: VerdictWait, Why: "the vendor refused the login or the account (" + rec.APIError + ")", Account: true}
	case slices.Contains(ownOutcomes, rec.Outcome):
		return Judgement{Verdict: VerdictWait, Why: "the session reached a cap of the work's (" + rec.Outcome + ")"}
	case cause == ticket.CauseTimeLimit:
		return Judgement{Verdict: VerdictWait, Why: "the run's time limit stopped the session"}
	case cause == ticket.CauseInterrupt:
		return Judgement{Verdict: VerdictAgain, Why: "the session was interrupted by a stop, not by the vendor"}
	case rec.Stopped:
		return Judgement{Verdict: VerdictWait, Why: "the session was stopped at its own time limit, or for breaking the run's rules"}
	case rec.Outcome == "":
		return Judgement{Verdict: VerdictAgain, Why: "the session ended with no result message", Vendor: true}
	case rec.Outcome == "error_during_execution":
		return Judgement{Verdict: VerdictAgain, Why: "the vendor's CLI failed during the session", Vendor: true}
	case rec.Outcome == "success" && rec.TerminalReason == "api_error" && transient(rec.APIErrorStatus):
		return Judgement{Verdict: VerdictAgain, Why: "the vendor did not answer the session's last request", Vendor: true}
	case rec.SessionEnd == ticket.SessionServer && rec.Outcome == "turn_failed" && rec.APIError != "":
		return Judgement{Verdict: VerdictAgain, Why: "the session's turn failed on the server's side (" + rec.APIError + ")", Vendor: true}
	case rec.SessionEnd == ticket.SessionServer && rec.Outcome == "interrupted":
		return Judgement{Verdict: VerdictAgain, Why: "the session's turn was interrupted, the server's end", Vendor: true}
	}
	return Judgement{Verdict: VerdictWait, Why: "the session ended by itself, and its failure is the work's"}
}

// NoResult is the retry table's word on a run whose end is not the work's,
// so that it is no result of its work and no first try, real runs and
// shadows alike, or "" for a run whose end is:
// ticket.NoResultAccount where the table's account row makes it wait, the
// vendor having refused the login or the account (Judgement.Account), the
// account held and the Builder having done nothing; and ticket.NoResultAgain
// where the table sends it again (VerdictAgain), the vendor's or the
// machine's (a launch's own proofs, a session the vendor ended or a stop
// interrupted, a run whose process was gone before its commit was verified),
// a real run's and a shadow's alike, since a shadow is judged as a real run
// is. A run judged gate again is a result: the gate judged again continues
// it, its verdict that run's; so is one the table judges again from its
// branch, the work's own gate failure, which GateReturn marks where the
// daemon started the run. The index's views and the
// export read it, planted in package ticket by main (ticket.SetNoResult).
func NoResult(r *ticket.RunRecord) string {
	if r.Status != ticket.StatusFailed || r.Failure == nil {
		return ""
	}
	j := Judge(r)
	switch {
	case j.Account:
		return ticket.NoResultAccount
	case j.Verdict == VerdictAgain:
		return ticket.NoResultAgain
	}
	return ""
}

// GateReturn is the names of the failed checks of an unattended run whose
// record Judge gives VerdictFromBranch, a gate return, and nil for any other
// run. Judge asks nothing of who started a run, so GateReturn asks it: a run
// started by hand is no gate return. Main plants it in package ticket beside
// NoResult (ticket.SetGateReturn).
func GateReturn(r *ticket.RunRecord) []string {
	if !r.Unattended || r.Status != ticket.StatusFailed || r.Failure == nil || Judge(r).Verdict != VerdictFromBranch {
		return nil
	}
	var failed []string
	for _, g := range r.Gate {
		if !g.Passed {
			failed = append(failed, g.Check)
		}
	}
	return failed
}

// transient reports whether an HTTP status the session ended on is the
// vendor's passing trouble: none, 429, 529, or any 5xx.
func transient(status int) bool {
	return status == 0 || status == 429 || (status >= 500 && status <= 599)
}
