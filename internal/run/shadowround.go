package run

import (
	"fmt"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A shadow runs as a Builder does, only not counted: it moves nothing of its
// ticket, so what a real run counts on the ticket, its retries and the runs
// of its round, a shadow counts on its own records; and where a real run's
// end waits for a person's word, a shadow's waits for its continuation,
// written on its own waiting record (ticket.ShadowContinuation), which does
// for it what a person's ready or gate-again does for a real run. Its records
// are read here alike by the run command, the daemon, the keep, and the
// continuation's command and take, so that none of them counts a shadow its
// own way: ShadowOf, over the records of the Builder its ticket's mark names
// (ticket.MarkedShadows), its real pull request's settling read by the one
// rule (ticket.RealPullSettled).

// ShadowNext is what a shadow's next run is (Shadowing.Next).
type ShadowNext string

const (
	// ShadowNew is a new run from its first real run's base: no branch of the
	// shadow is at origin by its newest record.
	ShadowNew ShadowNext = "new"
	// ShadowBranch is a run that continues the shadow's own branch at the
	// commit its newest record names (shadowBranchAt).
	ShadowBranch ShadowNext = "branch"
	// ShadowGateAgain is a verified commit of the shadow judged again, with no
	// session (Driver.ShadowGateAgain).
	ShadowGateAgain ShadowNext = "gate-again"
)

// Shadowing is what a ticket's shadow records say of its shadow now.
type Shadowing struct {
	// Last is the shadow's newest record, nil where it has none.
	Last *ticket.RunRecord
	// Going is set where Last stands in_progress, Done where it ended done.
	Going, Done bool
	// Next is the run owed now: ShadowNew, ShadowBranch, or ShadowGateAgain,
	// "" where none is, the shadow going, done, waiting, or settled.
	Next ShadowNext
	// Waits is set where Last ended and the shadow waits to be continued.
	Waits bool
	// Settled is set where no run of the shadow is going or done and its
	// ticket's real pull request has settled (ShadowOf): no run of it starts,
	// its first among them, and it has ended.
	Settled bool
	// SentBack is set where Last is a run that continued the shadow's branch
	// and that the server or an interrupt ended with nothing committed
	// (ShadowSentBack): not judged, no retry spent, its run counted, and the
	// branch continued again.
	SentBack bool
	// Continued is how Last was continued, "" where it was not; Elsewhere is
	// set where it was continued as a gate-again owed on another machine,
	// whose clone holds the commit, which this machine cannot run and which
	// may be continued again (ShadowWaiting).
	Continued ticket.ContinueAs
	Elsewhere bool
	// GateAgainAway is set where a gate-again is what refuses a run here, its
	// commit in another machine's clone: one owed there (Elsewhere), and one a
	// real run's table would owe, for which the shadow waits instead.
	GateAgainAway bool
	// Input is the record a run that continues the branch builds its input
	// from: Last, or, past runs sent back and writes in place of runs that
	// started nothing for a refusal of their own (both of which say nothing of
	// the work), the run they continued (shadowInput).
	Input *ticket.RunRecord
	// Retries are the retries spent in the shadow's round, and Runs its runs
	// that started a session, or would have: its round is its records since
	// the newest continued as a ready, as a person's ready starts a real run's
	// retries and its round's runs again.
	Retries, Runs int
	// Why says why the shadow is owed its next run or waits, in a few words,
	// and Way is what to do about it, where Why ends in it after a colon, or "".
	Why, Way string
}

// ShadowOf is what ticket t's shadow is now, runs being the ticket's records,
// real and shadow, and machine this machine's name: ShadowNow over the
// records of the Builder its mark names (ticket.MarkedShadows), and, where
// its real pull request has settled (ticket.RealPullSettled) and no run of it
// is going or done, settled, owed nothing: no run of it starts then, its first
// among them, and a run of it going then runs to its end.
func ShadowOf(t *ticket.Ticket, runs []*ticket.RunRecord, machine string) Shadowing {
	s := ShadowNow(ticket.MarkedShadows(t, runs), machine)
	if !s.Going && !s.Done && ticket.RealPullSettled(t, runs) {
		s.Next, s.Waits, s.Elsewhere, s.GateAgainAway, s.Settled = "", false, false, false, true
		s.Why, s.Way = "its real pull request has merged or is closed, which ends its shadow before its first run", ""
		if s.Last != nil {
			s.Why = fmt.Sprintf("its real pull request has merged or is closed, which ends its shadow: its run %s ended %s", s.Last.RunID, printable(s.Last.Status))
		}
	}
	return s
}

// ShadowNow is what shadows, the records of one Builder's shadow of a ticket,
// say of it, machine being this machine's name: none owes a new run; the
// newest going or done owes none; one continued owes what its continuation
// says, a ready continuing the shadow's branch where it is at origin and else
// starting again from the base, its retries and runs spent or not, and a
// gate-again of a run of another machine's owing none here, which may be
// continued again (Elsewhere); one written in place of a run that started
// nothing (held) waits; one sent back (ShadowSentBack) continues the branch
// again, not judged and spending no retry; one blocked, the work's own end,
// waits; one whose push origin refused under its lease (lease_refused) waits,
// a person's act at origin, no gate-again offered; and one failed is judged by
// a real run's table (Judge), again and a gate-again each spending one of the
// retries a real run has (ticket.MaxRetries), again from the branch spending
// none, a gate-again of another machine's run waiting, since its verified
// commit is in that machine's clone, and any other verdict waiting.
func ShadowNow(shadows []*ticket.RunRecord, machine string) Shadowing {
	recs := slices.Clone(shadows)
	slices.SortFunc(recs, func(a, b *ticket.RunRecord) int {
		if c := a.StartedAt.Compare(b.StartedAt); c != 0 {
			return c
		}
		return strings.Compare(a.RunID, b.RunID)
	})
	if len(recs) == 0 {
		return Shadowing{Next: ShadowNew, Why: "no shadow of the ticket has run"}
	}
	last := recs[len(recs)-1]
	s := Shadowing{Last: last, Input: shadowInput(recs, last)}
	round := recs
	for i := len(recs) - 1; i >= 0; i-- {
		if c := recs[i].Continuation; c != nil && c.As == ticket.ContinueReady {
			round = recs[i+1:]
			break
		}
	}
	for _, r := range round {
		if r != last && r.Continuation == nil && retried(r) {
			s.Retries++
		}
		if hadSession(r) {
			s.Runs++
		}
	}
	switch {
	case last.Status == ticket.StatusInProgress:
		s.Going, s.Why = true, "its run "+last.RunID+" is going"
		return s
	case last.Status == ticket.StatusDone:
		s.Done, s.Why = true, "its run "+last.RunID+" ended done"
		return s
	case last.Continuation != nil:
		s.Continued = last.Continuation.As
		if s.Continued == ticket.ContinueGateAgain {
			if up, _, _, _ := shadowTakenUp(last, byIDIn(recs)); up != nil && up.Machine != "" && machine != "" && up.Machine != machine {
				s.Elsewhere, s.GateAgainAway = true, true
				s.Way = fmt.Sprintf("it may be continued again, as a %s here", ticket.ContinueReady)
				s.Why = fmt.Sprintf("run %s was continued as a gate-again, which is owed on machine %s, whose clone holds its verified commit, and not on this one: %s", last.RunID, printable(up.Machine), s.Way)
				return s
			}
			s.Next, s.Why = ShadowGateAgain, "run "+last.RunID+" was continued as a gate-again"
		} else {
			s.Next, s.Why = shadowNext(last), "run "+last.RunID+" was continued as a ready"
		}
		return s
	case last.Held != nil:
		s.Waits, s.Why = true, fmt.Sprintf("its run %s started nothing: %s", last.RunID, printable(last.Held.Said))
		return s
	case ShadowSentBack(last):
		s.SentBack, s.Next = true, ShadowBranch
		s.Why = fmt.Sprintf("its run %s, which continued its branch, was ended by the server or an interrupt with nothing committed, and is sent back: the branch is continued again, no retry spent", last.RunID)
		return s
	case last.Status != ticket.StatusFailed || last.Failure == nil:
		s.Waits, s.Why = true, fmt.Sprintf("its run %s ended %s, which waits to be continued", last.RunID, printable(last.Status))
		return s
	case last.LeaseRefused:
		s.Waits, s.Why = true, fmt.Sprintf("origin refused its run %s's push under its lease: the branch was deleted or moved on the code host since, a person's act, so no gate-again takes its commit up", last.RunID)
		return s
	}
	j := Judge(last)
	switch {
	case j.Verdict == VerdictFromBranch:
		s.Next, s.Why = ShadowBranch, j.Why
	case j.Verdict != VerdictAgain && j.Verdict != VerdictGateAgain:
		s.Waits, s.Why = true, j.Why
	case s.Retries >= ticket.MaxRetries:
		s.Waits, s.Why = true, fmt.Sprintf("%s, and its %d retries are spent", j.Why, ticket.MaxRetries)
	case j.Verdict == VerdictGateAgain && last.Machine != "" && last.Machine != machine:
		s.GateAgainAway = true
		s.Waits, s.Why = true, j.Why+", and its verified commit is in the clone of machine "+printable(last.Machine)
	case j.Verdict == VerdictGateAgain:
		s.Next, s.Why = ShadowGateAgain, j.Why
	default:
		s.Next, s.Why = shadowNext(last), j.Why
	}
	return s
}

// ShadowSentBack reports whether rec is the record of a shadow's run that
// continued its branch and that the server or an interrupt ended with nothing
// committed, by the fact its run wrote (sent_back) where its collect found
// nothing committed (shadowUnfinished), as a real round is sent back on that
// answer alone (failBack), and never by empty commit fields: a collect that
// failed for any other cause sends nothing back. A real round so ended
// returns its ticket, its round kept and its runs still counted, and is not
// judged; a shadow's is the same on its own records.
func ShadowSentBack(rec *ticket.RunRecord) bool {
	return rec.IsShadow() && rec.SentBack
}

// byIDIn finds a run among recs by its ID.
func byIDIn(recs []*ticket.RunRecord) func(string) (*ticket.RunRecord, error) {
	return func(id string) (*ticket.RunRecord, error) {
		for _, r := range recs {
			if r.RunID == id {
				return r, nil
			}
		}
		return nil, fmt.Errorf("no record of the shadow's is run %s", printable(id))
	}
}

// shadowInput is the record among recs, one Builder's shadow records, that a
// run continuing the shadow's branch after last builds its input from, as a
// round after one sent back takes its input from the run that one continued:
// last, or, past each run sent back (ShadowSentBack) and each write in place
// of a run refused before it started (ticket.StartedNothing), which say
// nothing of the work, the run it continued (shadow_continues), at most
// chainMax back; last where the walk meets a record it cannot find.
func shadowInput(recs []*ticket.RunRecord, last *ticket.RunRecord) *ticket.RunRecord {
	byID := byIDIn(recs)
	at := last
	for range chainMax {
		if !ShadowSentBack(at) && !ticket.StartedNothing(at) {
			return at
		}
		next, err := byID(at.ShadowContinues)
		if err != nil {
			return last
		}
		at = next
	}
	return last
}

// retried reports whether a real run's table sends the failed shadow record
// r again or to a gate-again, a retry spent on it (ShadowNow): never a run
// sent back, which is not judged.
func retried(r *ticket.RunRecord) bool {
	if r.Status != ticket.StatusFailed || r.Failure == nil || ShadowSentBack(r) {
		return false
	}
	v := Judge(r).Verdict
	return v == VerdictAgain || v == VerdictGateAgain
}

// shadowNext is the session run a shadow owes after rec, the newest of its
// records: one that continues its branch where rec says it is at origin
// (shadowBranchAt), as a real run continues its ticket's branch wherever one
// is at origin, and a new one from the base otherwise.
func shadowNext(rec *ticket.RunRecord) ShadowNext {
	if shadowBranchAt(rec) != "" {
		return ShadowBranch
	}
	return ShadowNew
}

// shadowBranchAt is the commit rec, a shadow's newest record, says its branch
// is at at origin, as the latest record says a real run's is: its verified
// commit where it says the branch was pushed, the commit it continued
// otherwise, and "" where it names neither, no branch of it at origin.
func shadowBranchAt(rec *ticket.RunRecord) string {
	switch {
	case rec.Branch == "":
		return ""
	case rec.Pushed && rec.VerifiedCommit != "":
		return rec.VerifiedCommit
	}
	return rec.ContinuedCommit
}

// ShadowAnswers are the answers written on a shadow's records, each as a
// comment of its author's at its time, oldest first: what its runs are handed
// beside the ticket's comments its real run saw, and in place of the ticket's
// comments where a real run's continuation reads them.
func ShadowAnswers(shadows []*ticket.RunRecord) []ticket.Comment {
	var answers []ticket.Comment
	for _, r := range shadows {
		if c := r.Continuation; c != nil && strings.TrimSpace(c.Answer) != "" {
			answers = append(answers, ticket.Comment{Author: c.By, At: c.At, Text: c.Answer})
		}
	}
	slices.SortStableFunc(answers, func(a, b ticket.Comment) int { return a.At.Compare(b.At) })
	return answers
}

// shadowEmptyRound reports whether rec is the record of a shadow's run that
// continued its branch, whose session ran, and that failed at collect with no
// commit verified: one a gate-again takes up where the commit it continued is
// a run's that ended at a cap, as a real round that committed nothing is
// (emptyRound), once its record says nothing of more (recordedNew).
func shadowEmptyRound(rec *ticket.RunRecord) bool {
	return rec.IsShadow() && rec.Status == ticket.StatusFailed && rec.Failure != nil && rec.Failure.Stage == StageCollect && rec.VerifiedCommit == "" &&
		hadSession(rec) && rec.ShadowContinues != "" && rec.ContinuedCommit != ""
}

// atRunsLimit reports whether rec is a shadow's write at its round's runs
// (ticket.HeldAtRunsLimit), where a walk back stops, as a real one stops at
// the write at the limit (limited).
func atRunsLimit(rec *ticket.RunRecord) bool {
	return rec.Held != nil && rec.Held.Why == ticket.HeldAtRunsLimit
}

// shadowCappedUnder is the run whose commit rec, a shadow's run that
// committed nothing on the commit it continued (shadowEmptyRound), continued,
// found through byID as a real round's capped run is (cappedUnder): past each
// shadow run between them on the same commit, a run sent back, a write in
// place of a run refused before it started (ticket.StartedNothing), and an
// earlier run that committed nothing whose record says nothing of more
// (recordedNew), the last kind returned latest first for the caller to hold
// to nothingNew; the walk stops at the write at its round's runs
// (atRunsLimit), as a real one stops at the limit's. The run reached must have
// ended blocked at a cap a gate-again takes up (CapEnded), its verified commit
// the one rec continued, or why not is returned.
func shadowCappedUnder(rec *ticket.RunRecord, byID func(string) (*ticket.RunRecord, error)) (*ticket.RunRecord, []*ticket.RunRecord, string) {
	at := rec
	var empty []*ticket.RunRecord
	for range chainMax {
		next, err := byID(at.ShadowContinues)
		same := err == nil && next.ContinuedCommit == rec.ContinuedCommit
		switch {
		case err != nil:
			return nil, nil, fmt.Sprintf("the record of run %s, which run %s continues, cannot be read (%v)", runNamed(at.ShadowContinues), at.RunID, err)
		case next.Ticket != rec.Ticket || next.Builder != rec.Builder || next.Branch != rec.Branch || !next.IsShadow():
			return nil, nil, fmt.Sprintf("run %s, which run %s continues, is not a shadow of this ticket and builder on %s", next.RunID, at.RunID, printable(rec.Branch))
		case atRunsLimit(next):
			return nil, nil, fmt.Sprintf("run %s, which run %s continues, is the write in place of a run at the limit on its round's runs (runs_per_round), and the walk to the run whose commit it holds stops there", next.RunID, at.RunID)
		case same && (ShadowSentBack(next) || ticket.StartedNothing(next)):
			at = next
			continue
		case same && shadowEmptyRound(next):
			if why := recordedNew(next); why != "" {
				return nil, nil, fmt.Sprintf("run %s, an earlier run that committed nothing on that commit, is not passed over: %s", next.RunID, why)
			}
			empty = append(empty, next)
			at = next
			continue
		case !CapEnded(next):
			return nil, nil, fmt.Sprintf("run %s, whose commit it continued, stands at %s and did not end blocked %s, with its commit verified and pushed", next.RunID, printable(next.Status), CapEnds())
		case next.VerifiedCommit != rec.ContinuedCommit:
			return nil, nil, fmt.Sprintf("it continued the commit %s, and run %s, which ended blocked at a cap, verified %s", shortCommit(rec.ContinuedCommit), next.RunID, shortCommit(next.VerifiedCommit))
		}
		return next, empty, ""
	}
	return nil, nil, fmt.Sprintf("the runs it continues go back more than %d runs", chainMax)
}

// shadowTakenUp is the run a gate-again of a shadow takes up from rec, its
// newest record, as a real run's gate-again takes up a last run, each record
// found through byID: past each write in place of a run refused before it
// started (ticket.StartedNothing), the run it would have taken up; one failed
// at the gate, the push, or the run, or after its commit was verified at
// collect; one cut off with its commit verified and no end written, as this
// machine's copy of a shadow found dead keeps it; one that ended blocked at a
// cap, its commit verified and pushed (CapEnded); and a run that committed
// nothing on such a run's commit (shadowEmptyRound), its record saying
// nothing of more (recordedNew), in whose place that run is taken up,
// returned as round with the earlier such runs passed over. It refuses, with
// why, a failure at the secret scan, a push origin refused under its lease, a
// declared end, the write at its round's runs, and any other, each before a
// continuation offers it (ShadowWaiting).
func shadowTakenUp(rec *ticket.RunRecord, byID func(string) (*ticket.RunRecord, error)) (up, round *ticket.RunRecord, earlier []*ticket.RunRecord, why string) {
	up, round, earlier, no := shadowTakeUp(rec, byID)
	return up, round, earlier, no.why
}

// A notUp's why ends in its way after a colon, where way is not "".
type notUp struct{ why, way string }

func shadowTakeUp(rec *ticket.RunRecord, byID func(string) (*ticket.RunRecord, error)) (up, round *ticket.RunRecord, earlier []*ticket.RunRecord, no notUp) {
	for range chainMax {
		if !ticket.StartedNothing(rec) {
			break
		}
		next, err := byID(rec.ShadowContinues)
		if err != nil {
			no.why = fmt.Sprintf("its run %s, a write in place of a run that started nothing, continues run %s, whose record cannot be read (%v)", rec.RunID, runNamed(rec.ShadowContinues), err)
			return nil, nil, nil, no
		}
		rec = next
	}
	stage := ""
	if rec.Failure != nil {
		stage = rec.Failure.Stage
	}
	switch {
	case rec.Held != nil:
		no.way = fmt.Sprintf("continue it as a %s", ticket.ContinueReady)
		no.why = fmt.Sprintf("its run %s started nothing (%s), and a gate-again takes up no such write: %s", rec.RunID, printable(rec.Held.Said), no.way)
	case rec.LeaseRefused:
		no.way = fmt.Sprintf("continue it as a %s once the branch at origin is settled", ticket.ContinueReady)
		no.why = fmt.Sprintf("origin refused its run %s's push under its lease, the branch deleted or moved on the code host since, and a gate-again takes up no such commit: %s", rec.RunID, no.way)
	case rec.Status == ticket.StatusBlocked && CapEnded(rec):
		return rec, nil, nil, no
	case rec.Status == ticket.StatusBlocked:
		no.why = fmt.Sprintf("its run %s ended blocked, and a gate-again takes up a blocked run only where it ended %s, with its commit verified and pushed", rec.RunID, CapEnds())
	case rec.Status == ticket.StatusInProgress && rec.Failure == nil && rec.VerifiedCommit != "":
		return rec, nil, nil, no
	case rec.Status != ticket.StatusFailed || rec.Failure == nil:
		no.why = fmt.Sprintf("its run %s stands %s, neither failed nor blocked at a cap", rec.RunID, printable(rec.Status))
	case stage == StageScan:
		no.why = scanRefused(rec)
	case shadowEmptyRound(rec) && recordedNew(rec) != "":
		no.why = fmt.Sprintf("its run %s committed nothing on the commit it continued, and is not taken up in that commit's place: %s", rec.RunID, recordedNew(rec))
	case shadowEmptyRound(rec):
		capped, empty, why := shadowCappedUnder(rec, byID)
		if capped != nil {
			return capped, rec, empty, no
		}
		no.why = fmt.Sprintf("its run %s committed nothing on the commit it continued, and a gate-again takes up such a run only on the commit of a run that ended blocked %s: %s", rec.RunID, CapEnds(), why)
	case rec.VerifiedCommit == "":
		no.why = notTakenUp(rec, stage)
	case contains(againStages, stage) || againAtCollect(stage, rec.VerifiedCommit) || stage == StageRun:
		return rec, nil, nil, no
	default:
		no.why = notTakenUp(rec, stage)
	}
	return nil, nil, nil, no
}

// ShadowGateAgainRefused says why a gate-again takes up no run from rec, a
// shadow's newest record, its runs read from shadows, "" where it takes one
// up (shadowTakenUp).
func ShadowGateAgainRefused(rec *ticket.RunRecord, shadows []*ticket.RunRecord) string {
	_, _, _, why := shadowTakenUp(rec, byIDIn(shadows))
	return why
}

// ShadowWaiting is the retry table's word on ticket t's shadow among runs,
// its records real and shadow, for a continuation as as, machine being this
// machine's name (ShadowOf): it waits to be continued so where its newest
// record waits, or was continued as a gate-again owed on another machine
// (Elsewhere), which may be continued again (ticket.ShadowWait.Again), and,
// for a gate-again, a gate-again takes a run up from it on this machine
// (shadowTakenUp), whose clone holds the commit; else why not. The
// continuation's command and the take ask it, through the hook
// ticket.SetShadowWaiting.
func ShadowWaiting(t *ticket.Ticket, runs []*ticket.RunRecord, machine string, as ticket.ContinueAs) ticket.ShadowWait {
	s := ShadowOf(t, runs, machine)
	w := ticket.ShadowWait{Last: s.Last, Again: s.Elsewhere, Code: shadowCause(s)}
	switch {
	case s.Last == nil:
		w.Why = "no shadow of it has run"
	case s.Going:
		w.Why = fmt.Sprintf("its shadow run %s is going", s.Last.RunID)
	case s.Done:
		w.Why = fmt.Sprintf("its shadow run %s ended done, and a shadow that passed its gate is graded, not continued", s.Last.RunID)
	case s.Settled:
		w.Why = s.Why
	case s.Continued != "" && !s.Elsewhere:
		w.Code = ticket.CodeShadowContinued
		w.Why = fmt.Sprintf("its shadow run %s was continued already, as a %s, and its next run has not started", s.Last.RunID, s.Continued)
	case !s.Waits && !s.Elsewhere:
		w.Code = ticket.CodeShadowNotWaiting
		w.Why = fmt.Sprintf("its shadow run %s does not wait: a real run's table owes it its next run (%s)", s.Last.RunID, s.Why)
	case as == ticket.ContinueGateAgain:
		up, _, _, no := shadowTakeUp(s.Last, byIDIn(ticket.MarkedShadows(t, runs)))
		switch {
		case up == nil:
			w.Code, w.Why, w.Way = CodeShadowTakesNoGateAgain, no.why, no.way
		case up.Machine != "" && machine != "" && up.Machine != machine:
			w.Code = CodeShadowElsewhere
			w.Way = fmt.Sprintf("continue it there, or as a %s, which continues its branch with a new session", ticket.ContinueReady)
			w.Why = fmt.Sprintf("the commit a gate-again would take up, run %s's, is in the clone of machine %s, not this one: %s", up.RunID, printable(up.Machine), w.Way)
		default:
			w.Waits, w.Code = true, ""
		}
	default:
		w.Waits, w.Code = true, ""
	}
	return w
}
