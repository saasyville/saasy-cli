package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// loginMarkFile is the file in a run's directory that holds the mark of the
// login its session held (sessionMark): its account's key's hash
// (loginMark), or its subscription account's (accountMark). The file keeps
// the name it had when a run's login could be a token, so that a run made
// then is still judged by it.
const loginMarkFile = "login-token.sha256"

// loginMark is a hash of the key a session was handed, for telling whether
// two runs were handed the same one. It is kept in the run directory, which
// the session can read: the session holds the key itself, and the hash of a
// long random key gives nobody else the key. Its prefix is the one marks
// were always made with, so that a mark is read the same whenever made.
func loginMark(token runner.Secret) string {
	sum := sha256.Sum256([]byte("saasy login token\x00" + token.Reveal()))
	return hex.EncodeToString(sum[:])
}

// accountMark is the mark of a subscription account's login, which saasy
// never holds and so cannot hash: a hash of the account's name and its
// folder's path, so that a run judged again on another account, or on the
// account's folder elsewhere, is not taken as one on the same login. A run
// made while the folders sat directly in logins/, judged again once they sit
// in logins/claude/, is so taken as one on another login, which it is: a
// folder of that layout is not moved, and its account is signed in afresh at
// the new place.
func accountMark(account, folder string) string {
	sum := sha256.Sum256([]byte("saasy subscription account\x00" + account + "\x00" + folder))
	return hex.EncodeToString(sum[:])
}

// sessionMark is the mark of the login a run of b's session holds: its
// account's folder's (accountMark) on a subscription account, else its
// key's (loginMark).
func (d *Driver) sessionMark(b config.Builder) string {
	if dir := d.loginDir(b); dir != "" {
		return accountMark(b.Account, dir)
	}
	return loginMark(d.Secrets.Login)
}

// againStages are the stages a failed run may have stopped at for its commit
// to be judged again: the gate itself, the push, and the pull request. A run
// that failed at collect after verifying its commit (its move to verifying
// not written, or its bound passed just after) is taken up too, whatever
// stopped it (againAtCollect): nothing has judged that commit, as for a run
// cut off while verifying. A run that failed at collect before
// verifying a commit, or earlier, has nothing to judge. One that stopped at
// the search for its secrets is not taken up again, whether the search found
// one or did not finish: with a token that was replaced since, the search
// would pass and the branch would be pushed with the old key in it.
var againStages = []string{StageGate, StagePush, StagePR}

// againAtCollect reports whether a run that failed at stage, with verified as
// its verified commit, failed at collect after verifying it: one GateAgain
// takes up beside those that failed at againStages.
func againAtCollect(stage, verified string) bool {
	return stage == StageCollect && verified != ""
}

// notTakenUp says why a gate-again refuses a last run, prev, failed at stage,
// a stage it takes up no run of: one with no commit of it verified has
// nothing to judge again; one with a commit verified, such as a session's
// failure whose commits were pushed, is said as that, and not as having none.
func notTakenUp(prev *ticket.RunRecord, stage string) string {
	if prev.VerifiedCommit == "" {
		return fmt.Sprintf("its last run, %s, failed at %s, with no commit of it verified, so there is nothing to judge again", prev.RunID, printable(stage))
	}
	return fmt.Sprintf("its last run, %s, failed at %s after verifying its commit %s, and a gate-again takes up no run failed at %s", prev.RunID, printable(stage), shortCommit(prev.VerifiedCommit), printable(stage))
}

// scanRefused says why a gate-again refuses a last run, prev, failed at the
// secret scan: the scan found a secret, or did not finish, by an error or by
// the salvage's bound, whose start differs by how the session ended
// (salvage) and is not said, and a gate-again takes up neither.
func scanRefused(prev *ticket.RunRecord) string {
	return fmt.Sprintf("its last run, %s, failed at the secret scan, which found a secret in its branch or did not finish, and a gate-again takes up neither: that branch is never pushed", prev.RunID)
}

// takenCaps are the vendor's outcomes of a session that reached a cap
// (session_end cap) whose commit a gate-again takes up as it stands: its
// budget and its turns. The structured output's retries are not among them:
// that session ended on its output's form, not on a limit of the work's.
var takenCaps = []string{"error_max_budget_usd", "error_max_turns"}

// atCap reports whether a session that ended as end, a session_end, with the
// vendor's outcome, ended at a cap whose commit a gate-again takes up as it
// stands: its budget or its turns (takenCaps), its own time limit
// (session_time_limit), or the run's bound (time_limit), as CapEnds says
// them. A stop is not: stopped names a session stopped for breaking the run's
// rules, and in a record written before session_time_limit one stopped at its
// own time limit alike.
func atCap(end, outcome string) bool {
	return end == ticket.SessionTimeLimit || end == ticket.SessionOwnTimeLimit || end == ticket.SessionCap && slices.Contains(takenCaps, outcome)
}

// CapEnds says the ends atCap takes up, after "ended": the one phrase a
// refusal, the command's help and flag, and the daemon's words give them, so
// that a change to the ends changes it alone. The ticket package's hand move
// out of blocked, which imports nothing of run, keeps a copy of its own, held
// to this by TestTheHandMoveOutOfBlockedSaysTheEndsAGateAgainTakesUp.
func CapEnds() string {
	return "at its session's budget, its turns, or its own time limit, or at the run's bound"
}

// CapEnded reports whether rec is the record of a run a gate-again takes up
// where it ended blocked: its session at a cap atCap names, with its commit
// verified and pushed, and no failure after it.
func CapEnded(rec *ticket.RunRecord) bool {
	return rec.Status == ticket.StatusBlocked && rec.Failure == nil && rec.VerifiedCommit != "" && rec.Pushed && atCap(rec.SessionEnd, rec.Outcome)
}

// blockedRefused says why a gate-again of ticket id refuses a last run, prev,
// that stands blocked and did not end at a cap it takes up (CapEnded), with
// the way on: the writes in a claim's place, at the Chief's approval and at
// the limit on the round's runs, which started no session; a declared end; a
// session that reached its structured output's retries or was stopped; and
// any other, its commit not verified and pushed among them.
func blockedRefused(prev *ticket.RunRecord, id string) string {
	ready := fmt.Sprintf("`saasy ticket update %s --status backlog` parks it, `saasy ticket close %s` ends it, and `saasy ticket update %s --status ready` continues the branch with a new session", id, id, id)
	took := "a gate-again takes up a blocked run only where it ended " + CapEnds() + ", with its commit verified and pushed"
	switch {
	case waited(prev):
		return fmt.Sprintf("its last run, %s, wrote the ticket blocked in place of its claim, its round waiting for the Chief's approval, and started no session: `saasy ticket approve %s` lets the round go on, or `saasy ticket close %s` ends it", prev.RunID, id, id)
	case limited(prev):
		return fmt.Sprintf("its last run, %s, wrote the ticket blocked in place of its claim, the runs of its round at their limit (runs_per_round), and started no session: `saasy ticket update %s --status ready` starts the count again and continues the branch, `saasy ticket update %s --status backlog` parks it, or `saasy ticket close %s` ends it", prev.RunID, id, id, id)
	case prev.SessionEnd == ticket.SessionDeclared:
		return fmt.Sprintf("its last run, %s, ended blocked on the outcome its Builder declared (%s), which waits for a person's word, and %s: %s", prev.RunID, printable(prev.Declared), took, ready)
	case prev.SessionEnd == ticket.SessionCap && !atCap(prev.SessionEnd, prev.Outcome):
		return fmt.Sprintf("its last run, %s, ended blocked when its session reached a cap (%s) on its output's form, not on a limit of the work's, and %s: %s", prev.RunID, printable(prev.Outcome), took, ready)
	case prev.SessionEnd == ticket.SessionStopped:
		return fmt.Sprintf("its last run, %s, ended blocked when its session was stopped for breaking the run's rules, or, in a record written before a session's own time limit was recorded apart as session_time_limit, at its own time limit too, and %s: %s", prev.RunID, took, ready)
	case !CapEnded(prev):
		end := printable(sessionEnded(prev))
		if end == "" {
			end = "not recorded"
		}
		return fmt.Sprintf("its last run, %s, stands blocked, its session's end %s and its commit %s, and %s: %s", prev.RunID, end, verifiedSaid(prev), took, ready)
	}
	return ""
}

// OthersGate says a person's two ways on for ticket t where the commit that
// the run of rec verified is not judged again, since the run was its
// Builder's and t is another's now: t addressed back to the run's Builder and
// a gate-again, on machine where the reader is at another ("" for the one
// they are at), which judges the commit as it stands; or a ready, whose next
// run is t's own Builder's and starts from what rec says origin holds: the
// branch with the commit where it was pushed, the branch without it where
// the run was a round that did not push, and nothing where no run did, the
// commit then staying in the first Builder's clone alone. The daemon's
// comments and GateAgain's refusal both say it, so that whichever a person
// reads names the way that keeps the commit.
func OthersGate(t *ticket.Ticket, rec *ticket.RunRecord, machine string) string {
	on, first, now := "", printable(rec.Builder), printable(t.To)
	if machine != "" {
		on = " on " + printable(machine)
	}
	stays := fmt.Sprintf("commit %s staying in builder %s's clone alone", shortCommit(rec.VerifiedCommit), first)
	next := "starts anew, since the branch is not at origin, " + stays
	switch {
	case rec.Pushed:
		next = fmt.Sprintf("goes on with the ticket's branch, commit %s on it, where origin still holds it", shortCommit(rec.VerifiedCommit))
	case rec.ContinuedCommit != "":
		next = "goes on with the ticket's branch as origin holds it, " + stays
	}
	return fmt.Sprintf("`saasy ticket update %s --to %s` and then `saasy run %s --gate-again`%s judge the commit as it stands; or `saasy ticket update %s --status ready` has a run of builder %s's, which %s", t.ID, first, t.ID, on, t.ID, now, next)
}

// runNamed is a run's ID as a refusal names it, a comment's text made
// printable, or "no run" for none.
func runNamed(id string) string {
	if id == "" {
		return "no run"
	}
	return printable(id)
}

// verifiedSaid says what a blocked record holds of its commit, for its
// refusal (blockedRefused).
func verifiedSaid(rec *ticket.RunRecord) string {
	switch {
	case rec.VerifiedCommit == "":
		return "none verified"
	case !rec.Pushed:
		return shortCommit(rec.VerifiedCommit) + ", not pushed"
	}
	return shortCommit(rec.VerifiedCommit) + ", pushed"
}

// emptyRound reports whether rec is the record of a round whose session ran
// and that failed at collect with no commit verified, at the commit it
// continued: one a gate-again takes up where that commit is a run's that
// ended at a cap (cappedUnder), in the run's place, and the round's clone
// holds nothing past it (nothingNew); and one it passes over, so held, where
// a later round on the same commit is the one taken up.
func emptyRound(rec *ticket.RunRecord) bool {
	return rec.Status == ticket.StatusFailed && rec.Failure != nil && rec.Failure.Stage == StageCollect && rec.VerifiedCommit == "" &&
		rec.FromBranch() && hadSession(rec) && rec.Continues != "" && rec.ContinuedCommit != ""
}

// chainMax bounds the runs cappedUnder reads back from a round: a bound of
// its own, since each person's ready starts a round's runs again and the
// chain can grow past them.
const chainMax = 32

// cappedUnder returns the run whose commit rec, a round's record, continued,
// read from this machine's own copies (kept): the run rec continues, or, past
// each run between them that continued the same commit, the run that one
// continues, each of rec's ticket, Builder, and branch. Passed over are a
// round sent back (SentBackRecord), the hold's write at the Chief's approval
// (waited), which names the run it would have continued, and an earlier round
// that committed nothing (emptyRound), returned with the others of its kind,
// latest first, for the caller to hold to what it holds rec to (nothingNew);
// the write at the limit on a round's runs (limited) names no run it
// continued, so the walk stops there and says so. The run reached must have
// ended blocked at a cap a gate-again takes up (CapEnded), its verified commit
// the one rec continued, or why not is returned.
func cappedUnder(p config.Paths, rec *ticket.RunRecord) (*ticket.RunRecord, []*ticket.RunRecord, string) {
	at := rec
	var empty []*ticket.RunRecord
	for range chainMax {
		next, err := kept(p, at.Continues)
		same := err == nil && next.ContinuedCommit == rec.ContinuedCommit
		switch {
		case err != nil:
			return nil, nil, fmt.Sprintf("this machine's record of run %s, which run %s continues, cannot be read (%v)", runNamed(at.Continues), at.RunID, err)
		case next.Ticket != rec.Ticket || next.Builder != rec.Builder || next.Branch != rec.Branch:
			return nil, nil, fmt.Sprintf("run %s, which run %s continues, is not a run of this ticket and builder on %s", next.RunID, at.RunID, printable(rec.Branch))
		case limited(next):
			return nil, nil, fmt.Sprintf("run %s, which run %s continues, is the write in place of a claim at the limit on its round's runs (runs_per_round), which names no run it would have continued, so the run whose commit the round holds is not found from it", next.RunID, at.RunID)
		case same && (SentBackRecord(next) || waited(next)):
			at = next
			continue
		case same && emptyRound(next):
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

// roundsHeldMore says why a gate-again does not take up the capped run under
// round, its last run, or "": round (nothingNew), or one of earlier, the
// rounds that committed nothing on that run's commit before it (passedOver),
// may hold more. Their clones are asked under the lock of the repository's
// checkout, since another run of the Builder removes them under it, and one
// asked while it is being removed would answer as a broken one.
func (d *Driver) roundsHeldMore(ctx context.Context, repo vcs.BuilderRepo, repoName, runID string, round *ticket.RunRecord, earlier []*ticket.RunRecord, secrets []held) (string, error) {
	unlock, err := d.lockCheckout(ctx, repoName, runID)
	if err != nil {
		return "", err
	}
	defer unlock()
	if why := d.nothingNew(ctx, repo, round, secrets); why != "" {
		return why, nil
	}
	return d.passedOver(ctx, repo, earlier, secrets), nil
}

// passedOver says why a gate-again does not pass over one of earlier, the
// rounds that committed nothing on a capped run's commit before the one it
// takes up (cappedUnder), each held to nothingNew, or "". A round's claim asks
// it with no lock, its own sweep having removed each clone that may go.
func (d *Driver) passedOver(ctx context.Context, repo vcs.BuilderRepo, earlier []*ticket.RunRecord, secrets []held) string {
	for _, rec := range earlier {
		if why := d.nothingNew(ctx, repo, rec, secrets); why != "" {
			return fmt.Sprintf("run %s, an earlier round that committed nothing on that commit, is not passed over: %s", rec.RunID, why)
		}
	}
	return ""
}

// nothingNew says why a gate-again refuses rec, a round that committed
// nothing on a capped run's commit (cappedUnder), or "": its failure records a
// cause, a stop that may have cut short what the branch holds; collect
// refused a commit of it; or its clone, which the Builder's next run removes,
// holds HEAD detached or on another branch, or the branch or HEAD at another
// commit than the one it continued, past it or behind it, or cannot be asked.
// A clone that is gone, a person's removal among it, holds nothing. Only HEAD
// and the branch are asked, as the sweep asks them (spare). What the clone
// answers, the ref HEAD is on and an error, is text its session could write:
// it is made printable and then redacted of secrets, the secrets held.
func (d *Driver) nothingNew(ctx context.Context, repo vcs.BuilderRepo, rec *ticket.RunRecord, secrets []held) string {
	clone := d.Paths.RunClone(d.Project, rec.Builder, rec.RunID)
	_, err := os.Lstat(clone)
	switch why := recordedNew(rec); {
	case why != "":
		return why
	case errors.Is(err, os.ErrNotExist):
		return ""
	}
	tips, err := asked(ctx, func(ctx context.Context) (vcs.Tips, error) { return repo.TipsOf(ctx, rec.RunID, rec.Branch) })
	at := func(commit string) string {
		if commit == "" {
			return "no commit it advertises"
		}
		return shortCommit(commit)
	}
	switch {
	case err != nil:
		return fmt.Sprintf("its clone %s could not be asked where its branch and HEAD stand (%s)", clone, redact(printable(err.Error()), secrets))
	case tips.HeadRef == "":
		return fmt.Sprintf("its clone %s has HEAD detached, at %s", clone, at(tips.Head))
	case tips.HeadRef != "refs/heads/"+rec.Branch:
		return fmt.Sprintf("its clone %s has HEAD on %s", clone, redact(printable(tips.HeadRef), secrets))
	case tips.Branch != rec.ContinuedCommit:
		return fmt.Sprintf("its clone %s holds its branch at %s, not at %s, the commit it continued", clone, at(tips.Branch), shortCommit(rec.ContinuedCommit))
	case tips.Head != rec.ContinuedCommit:
		return fmt.Sprintf("its clone %s holds HEAD at %s, not at %s, the commit it continued", clone, at(tips.Head), shortCommit(rec.ContinuedCommit))
	}
	return ""
}

// recordedNew says why rec, a round that committed nothing on a capped run's
// commit, may hold more than that commit by its record alone, or "":
// nothingNew's first questions, which a shadow's continuation asks before it
// offers a gate-again (shadowTakenUp), with no clone to ask.
func recordedNew(rec *ticket.RunRecord) string {
	switch {
	case rec.Failure != nil && rec.Failure.Cause != "":
		return fmt.Sprintf("its failure records a cause (%s), a stop that may have cut short what its branch holds", printable(rec.Failure.Cause))
	case rec.RefusedCommit != "":
		return fmt.Sprintf("collect refused its commit %s, so its branch held more than the commit it continued", shortCommit(rec.RefusedCommit))
	}
	return ""
}

// verifiedAgain verifies again from origin the commit of capped, the run a
// round that committed nothing continued, whose verified ref the round's
// clone cleared from the daemon's checkout: under the checkout's lock, the
// ticket's branch fetched and held to that commit by its ID, and the commit
// held to the collect's checks, the rules of a round from the commit capped
// continued among them where capped was a round
// (vcs.BuilderRepo.CollectFromOrigin). The lock is let go once it is.
func (d *Driver) verifiedAgain(ctx context.Context, repo vcs.BuilderRepo, repoName, runID, id string, capped *ticket.RunRecord) (vcs.Collected, error) {
	unlock, err := d.lockCheckout(ctx, repoName, runID)
	if err != nil {
		return vcs.Collected{}, err
	}
	defer unlock()
	d.say("run %s: fetching %s to verify the commit %s again", runID, capped.Branch, shortCommit(capped.VerifiedCommit))
	return repo.CollectFromOrigin(ctx, vcs.Branch{Name: capped.Branch, Ticket: id, Base: capped.BaseCommit, From: capped.ContinuedCommit}, capped.VerifiedCommit)
}

// movedAtOrigin is the way on where origin holds the ticket's branch at a
// commit a gate-again takes up no run at.
const movedAtOrigin = "Only a push of that very commit may be there already; look at the branch on the code host, and delete it there if it is not wanted"

// notVerifiedAgain is a gate-again's refusal of ticket id where the commit of
// capped, the run it takes up after a round that committed nothing, is not
// verified again from origin (verifiedAgain), err saying why, with the way on
// by its cause: the repository busy, its refusal kept as a
// RepositoryBusyError so that the command exits BusyExit, its own words
// naming the way on; origin's branch moved, or deleted since, said as the
// gate-again's check of origin says it (originHolds, deletedSince), pull
// being the pull request the ticket has; the commit refused by the collect's
// checks (vcs.ErrNotVerifiedAgain), anew, a person's ready; and any other,
// the lock not had, the host's credential, or a fetch that failed, the
// gate-again started again. The words are made printable and redacted, the
// secrets held.
func notVerifiedAgain(err error, capped *ticket.RunRecord, id, pull, anew string, secrets []held) error {
	said := fmt.Sprintf("ticket %s was not taken up again: the commit run %s verified, %s, is not verified again from origin", id, capped.RunID, shortCommit(capped.VerifiedCommit))
	var busy *RepositoryBusyError
	if errors.As(err, &busy) {
		return fmt.Errorf("%s: %w", said, err)
	}
	said += ": " + redact(printable(refusalSaid(err, secrets)), secrets)
	switch {
	case errors.Is(err, vcs.ErrMovedAtOrigin):
		return errors.New(said + ". " + movedAtOrigin)
	case errors.Is(err, vcs.ErrGoneFromOrigin):
		return errors.New(said + ": " + deletedWay(pull, id))
	case errors.Is(err, vcs.ErrNotVerifiedAgain):
		return errors.New(said + ". " + anew)
	}
	return fmt.Errorf("%s. Nothing was moved: start it again with `saasy run %s --gate-again`", said, id)
}

// GateAgain takes a failed ticket's verified commit through the search for
// secrets, the push, the gate, and the pull request once more, with no new
// session, in a run's order; a branch origin holds at
// the commit already, pushed before the gate or the pull request failed, is
// not pushed again. It is
// for a run that failed for a reason outside the commit: a diff over a limit
// the Chief has since raised, an allowance since given, a contract check the
// charter has since set, a check that timed out (the failed checks only the
// Chief can mend, on which the daemon's judgement leaves the ticket waiting
// for this or a person's ready; the gate's settings are read at the record's
// own base commit, which a gate-again keeps, its gate.toml or, on a base with
// none, its testing.md, so mending them on the base branch is for the next
// first run, not for this);
// a gate the machine failed, which the daemon runs this for on its retries; a
// push or a pull request that did not go through. It is also for a run
// killed after its commit was verified, which this machine's copy of its
// record leaves at verifying, whether its ticket is still there or the
// daemon has failed it since; and for one that failed at collect after
// verifying its commit, which is in the same state but for its ticket's
// status. And it is for a run that ended blocked when its session reached its
// budget, its turns, or its own time limit, or the run its bound (CapEnded),
// its commit verified, searched, and pushed and judged by no gate: a person's
// word that the commit goes to the gate as it stands, which the daemon never
// gives; and for a round that committed nothing on such a run's commit
// (emptyRound), in whose place that run is taken up, past the runs between
// them (cappedUnder).
//
// It is a run of its own: a new run ID, a new record that names the run it
// continues, a new run directory for the gate. Nothing of the earlier run's
// record is taken at its word. The commit must be the one the daemon's
// checkout holds as verified for the branch, built on the base the record
// names (vcs.Recollect), or, after a round that committed nothing, whose
// clone cleared it, the one origin holds the branch at by the capped run's
// record, verified again by the collect's checks (verifiedAgain); the limits
// and the allowance are read from the
// ticket as it is now; the gate runs whole, whatever the earlier run's gate
// said; the branch is searched for the run's secrets, with the account's key
// the session held where it held one; and origin may hold the ticket's
// branch only at this commit, as a push that went through before its pull
// request failed left it, and must hold it where the record shows the branch
// was at origin, pushed or continued (deletedSince).
//
// As in Run, whatever stops it before the ticket is moved is a refusal:
// nothing is recorded and the ticket stays where it was, failed, verifying,
// or blocked. For an unattended run the move is its claim, pushed as Run's
// claim is, and a push that does not land is a refusal too.
func (d *Driver) GateAgain(ctx context.Context, ref string) (Result, error) {
	started := d.started()
	res := Result{Warnings: []string{}}
	warn := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		res.Warnings = append(res.Warnings, msg)
		if d.Warn != nil {
			d.Warn("%s", msg)
		}
	}
	now := d.now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	newID := d.newID
	if newID == nil {
		newID = newRunID
	}

	hosts := d.Config.CodeHosts()
	if err := d.Secrets.Check(hosts); err != nil {
		return res, err
	}
	ch, err := d.charter()
	if err != nil {
		return res, err
	}
	svc := d.Service
	// Whether origin answered: records that are this machine's copy as it
	// stood can say nothing of another machine's newer claim (lostAtCollect).
	fetched, err := svc.Pull(ctx)
	if err != nil {
		return res, err
	}
	// The ticket's lock first, and everything about the ticket's runs read
	// under it: a run of the ticket that is still going holds it, unless an
	// older saasy started that run, which acquireRunLock asks about below. So
	// what is read from here on goes stale under no run of this version. A
	// ticket whose run was killed after its commit was verified stands at
	// verifying, and the two locks are what tell that from a ticket being
	// worked on this machine.
	runID, err := newID()
	if err != nil {
		return res, err
	}
	entry, release, err := d.lockedTicket(ref, runID, false, &res)
	if err != nil {
		return res, err
	}
	defer release()
	t := entry.Ticket
	if entry.Conflict {
		return res, &ticket.ErrConflict{ID: t.ID}
	}
	if err := d.pickedFor(t); err != nil {
		return res, err
	}
	// Held to the same lookup and rule as a run's preflight, its override
	// among them.
	studio, err := ClaimStudio(ctx, d.Paths, studioRemote(d.Config, d.Project), ch)
	if err != nil {
		return res, err
	}
	rows, problems := studio.CheckTicket(t)
	if len(problems) > 0 {
		return res, &PreflightError{Ticket: t.ID, Problems: problems}
	}
	// The studio's exact list for its gate's leak scan, read at its own start
	// as a run's claim reads it, never its session run's: one that cannot be
	// read refuses it here.
	list, err := studio.ScanList(t.ID)
	if err != nil {
		return res, err
	}
	refuse := func(format string, args ...any) (Result, error) {
		return res, fmt.Errorf("ticket %s was not taken up again: %s", t.ID, fmt.Sprintf(format, args...))
	}
	unlockRun, err := acquireRunLock(d.Paths, d.Project, t.To, runID)
	if err != nil {
		return res, fmt.Errorf("ticket %s was not taken up again: %w", t.ID, err)
	}
	defer unlockRun()
	if t.Status != ticket.StatusFailed && t.Status != ticket.StatusVerifying && t.Status != ticket.StatusBlocked {
		// A run that failed at collect after verifying its commit, whose move
		// to verifying and whose failure were both lost, left the ticket in
		// progress: it is taken up once a person has set it failed. That is
		// said only when it is so (lostAtCollect): a ticket in progress may be
		// another run's, here or on another machine, and setting it failed
		// would cut that run short.
		if prev := lostAtCollect(d.Paths, svc, t, fetched); prev != nil {
			return refuse("it is %s, though its last run on this machine, %s, failed at collect after verifying its commit %s, and its failure could not be written: set it failed with `saasy ticket update %s --status failed`, then `saasy run %s --gate-again` takes the commit up", t.Status, prev.RunID, shortCommit(prev.VerifiedCommit), t.ID, t.ID)
		}
		return refuse("it is %s, and --gate-again judges again the verified commit of a ticket whose last run failed, or was killed while it was verifying, and judges the commit of one whose last run ended blocked %s", t.Status, CapEnds())
	}
	// A round that waits for the Chief's approval is the Chief's word to give,
	// whatever run this machine keeps the record of.
	if t.Status == ticket.StatusBlocked && t.WaitsForApproval(ch.Builders[t.To].Threshold()) {
		return refuse("it waits for the Chief's approval of its round %d, and a gate-again takes up no such wait: `saasy ticket approve %s` lets the round go on, or `saasy ticket close %s` ends it", t.Round(), t.ID, t.ID)
	}
	// The run to take up, from this machine's own copy of its record. What the
	// records repo says of a run is taken for nothing here: every machine of
	// the project pushes to it, and a record there could name another base, a
	// stage a commit with a secret in it never failed at, or a run whose
	// session held another token.
	anew := fmt.Sprintf("Return the ticket with `saasy ticket update %s --status ready` and run it anew", t.ID)
	if t.Status == ticket.StatusBlocked {
		anew = fmt.Sprintf("Return the ticket with `saasy ticket update %s --status ready`, which continues its branch with a new session", t.ID)
	}
	prev := lastKept(d.Paths, t.ID)
	if prev == nil {
		return refuse("this machine keeps no record of a run of it. A commit is taken up again on the machine whose run verified it, by a saasy that keeps the run's record in its run directory. %s", anew)
	}
	// The records can still say no: the ticket is being worked, or was worked
	// last, on another machine.
	if why := workedElsewhere(svc, t); why != "" {
		return refuse("%s (the last run this machine made of it is %s)", why, prev.RunID)
	}
	stage := ""
	if prev.Failure != nil {
		stage = prev.Failure.Stage
	}
	// A round that committed nothing on a capped run's commit, whose place the
	// capped run takes from here on, and the earlier rounds that committed
	// nothing on it, passed over.
	var round *ticket.RunRecord
	var earlier []*ticket.RunRecord
	// A record that names a pull request is told by its shape: every end of a
	// round names the one its branch has, and any other failed round is taken
	// up as a failed run is.
	switch {
	case prev.PRURL != "" && SentBackRecord(prev):
		// A round the machine cut short with nothing committed, which sent its
		// ticket back (attempt.failBack): its record kept the pull request so
		// that the poll watches the ticket, and it opened none.
		return refuse("its last run, %s, committed nothing and returned the ticket to the status its claim took it from, so the ticket is not failed by it; its record keeps the pull request %s for the ticket's next round, which `saasy ticket update %s --status ready` continues the branch with", prev.RunID, printable(prev.PRURL), t.ID)
	case prev.PRURL != "" && prev.Status != ticket.StatusFailed && prev.Status != ticket.StatusBlocked:
		return refuse("its last run, %s, opened a pull request, %s, and could not move the ticket: set it with `saasy ticket update %s --status in_review`", prev.RunID, printable(prev.PRURL), t.ID)
	case prev.Status == ticket.StatusBlocked:
		// Ended at its session's budget, its turns, or its own time limit, or
		// at the run's bound, its commit verified, searched, and pushed, and no
		// gate has judged it: taken up as a run cut off while verifying is, on
		// a person's word alone. The ticket must still stand where that run
		// left it, its latest run comment that run's, so that no later word on
		// it is passed over.
		if why := blockedRefused(prev, t.ID); why != "" {
			return refuse("%s", why)
		}
		if latest := t.LatestRun(); latest != prev.RunID {
			return refuse("its last run on this machine, %s, ended blocked at a cap whose commit a gate-again takes up, and the ticket's latest run comment names %s, not that run: what came after it is not passed over. Read the ticket's comments; `saasy ticket update %s --status ready` continues the branch with a new session, `saasy ticket update %s --status backlog` parks it, or `saasy ticket close %s` ends it", prev.RunID, runNamed(latest), t.ID, t.ID, t.ID)
		}
	case t.Status == ticket.StatusBlocked:
		return refuse("it is blocked, and its last run on this machine, %s, stands at %s: a gate-again takes up a blocked ticket only where its last run ended blocked %s. `saasy ticket update %s --status ready` continues the branch with a new session, `saasy ticket update %s --status backlog` parks it, or `saasy ticket close %s` ends it", prev.RunID, printable(prev.Status), CapEnds(), t.ID, t.ID, t.ID)
	case prev.Status == ticket.StatusVerifying && prev.Failure == nil:
		// Killed, or cut off, after its commit was verified and before it
		// ended: the gate, the search for secrets, and the push are all made
		// again from the start.
	case prev.Status != ticket.StatusFailed || prev.Failure == nil:
		return refuse("its last run on this machine, %s, stands at %s, which is neither failed nor cut off while verifying. %s", prev.RunID, printable(prev.Status), anew)
	case stage == StageScan:
		return refuse("%s. %s", scanRefused(prev), anew)
	case againAtCollect(stage, prev.VerifiedCommit):
		// Failed at collect after its commit was verified, whatever stopped it:
		// the commit is held as verified in the daemon's checkout and nothing
		// has judged it, as for a run cut off while verifying. It is taken up
		// the same way.
	case emptyRound(prev):
		// A round that committed nothing on the commit of a run that ended
		// blocked at a cap: that run is taken up as it would have been before
		// the round, its commit verified again from origin (verifiedAgain), and
		// the round's clone, and each earlier such round's, asked that it held
		// nothing more (nothingNew).
		anew = fmt.Sprintf("Return the ticket with `saasy ticket update %s --status ready`, which continues its branch with a new session", t.ID)
		capped, empty, why := cappedUnder(d.Paths, prev)
		if capped == nil {
			return refuse("its last run, %s, a round, failed at collect with no commit of its own verified, and a gate-again takes up such a round only on the commit of a run that ended blocked %s: %s. %s", prev.RunID, CapEnds(), why, anew)
		}
		if latest := t.LatestRun(); latest != prev.RunID {
			return refuse("its last run on this machine, %s, a round that committed nothing on the commit run %s left at a cap, and the ticket's latest run comment names %s, not that round: what came after it is not passed over. Read the ticket's comments, then: %s", prev.RunID, capped.RunID, runNamed(latest), anew)
		}
		round, earlier, prev = prev, empty, capped
	case !contains(againStages, stage):
		return refuse("%s. %s", notTakenUp(prev, stage), anew)
	}
	switch {
	case prev.VerifiedCommit == "" || prev.Branch == "" || prev.BaseCommit == "":
		return refuse("its last run, %s, verified no commit, so there is nothing to judge again. %s", prev.RunID, anew)
	case prev.Builder != t.To:
		// Its commit is judged for the login its session held, from that
		// Builder's entry: a new session of the ticket's Builder goes on with
		// the branch instead, or the ticket goes back to the run's.
		again := ""
		if !slices.Contains(d.sharing(t.To), prev.Builder) {
			again = "; " + ticket.RegisterAgain(printable(prev.Builder)) + ", for the first way on"
		}
		return refuse("its last run, %s, was builder %s's, and the ticket is now %s's: a gate is judged again for the Builder whose run it was alone%s. %s", prev.RunID, printable(prev.Builder), t.To, again, OthersGate(t, prev, ""))
	}
	// The run whose session made the commit: the last run itself where it had
	// a session, a round's among them, or the one it took up again.
	first := prev
	if !hadSession(prev) {
		if first, err = kept(d.Paths, prev.Continues); err != nil {
			return refuse("this machine's record of run %s, whose session made the commit: %v", printable(prev.Continues), err)
		}
		if first.Ticket != t.ID || first.Builder != t.To || !hadSession(first) {
			return refuse("run %s, which run %s names as the one it continues, is not a run of this ticket and builder with a session of its own", first.RunID, prev.RunID)
		}
	}
	builder := ch.Builders[t.To]
	res.Builder, res.Continues, res.GateAgain, res.Attempt = t.To, first.RunID, true, first.Attempt
	if err := d.unpaused(t.To); err != nil {
		return res, fmt.Errorf("ticket %s was not taken up again: %w", t.ID, err)
	}
	limits := t.LimitsOver(builder.Limits)
	if err := pastCaps(t, builder, limits); err != nil {
		return refuse("%v", err)
	}
	ctx, cancel, err := bound(ctx, started, t, limits)
	if err != nil {
		return refuse("%v", err)
	}
	defer cancel()
	// The bound by the wall clock, at each stage boundary (pastBound).
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	repoName, err := vcs.RepoName(builder.Remote)
	if err != nil {
		return res, err
	}
	files, err := d.loadFiles(ch.Templates, ch.TicketPrefix, t.To, builder, repoName, limits)
	if err != nil {
		return res, err
	}
	if len(files.fromCharter) > 0 {
		// The gate's commands run under the project's preset, as a session's do.
		d.say("this run takes from the project's charter, and not from saasy: %s", strings.Join(files.fromCharter, ", "))
	}
	for _, dir := range d.Paths.Retired() {
		warn("%s", config.RetiredNotice(dir))
	}
	host, hostRepo, err := d.Host(builder.Remote, hosts, d.Secrets)
	if err != nil {
		return res, fmt.Errorf("builder %s: %w", t.To, err)
	}
	home := d.Home
	if home == "" {
		if home, err = os.UserHomeDir(); err != nil {
			return res, fmt.Errorf("locating the home directory: %w", err)
		}
	}
	// The pin's versions for the harness its record names: that of the run
	// whose session made the commit, whose entry it copies, whatever its
	// Builder runs on now.
	pinned, err := d.pinned(first.Harness)
	if err != nil {
		return res, err
	}
	// The branch is searched for the account's key before it is pushed, and
	// the key to search for is the one the session held, a Claude Builder's
	// its api_key account's (claudeLogin). The earlier run's search never ran
	// if its gate failed.
	if builder.Harness != config.VendorCodex {
		if err := d.claudeLogin(t.To, builder); err != nil {
			return res, err
		}
	}
	mark, err := safefs.Read(filepath.Join(d.Paths.Run(first.RunID), loginMarkFile), 256)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return refuse("run %s left no mark of the login its session held, a key or a subscription account (its files are gone, or it ran before saasy kept one), so its branch cannot be searched for what the session held before a push. %s", first.RunID, anew)
	case err != nil:
		return refuse("reading run %s's mark of its login: %v", first.RunID, err)
	case strings.TrimSpace(string(mark)) != d.sessionMark(builder) && d.loginDir(builder) != "":
		return refuse("builder %s's account %s, or its folder %s, is not the one the session of run %s ran on. The branch is searched before it is pushed for what the session held, so start this on the same account; if it has changed, %s", t.To, builder.Account, d.loginDir(builder), first.RunID, strings.ToLower(anew[:1])+anew[1:])
	case strings.TrimSpace(string(mark)) != d.sessionMark(builder):
		return refuse("builder %s's account %s is not on the login the session of run %s ran on, an API key or a subscription account's folder. The branch is searched for what the session held before it is pushed, so start this with the same login; if it has been replaced, %s", t.To, builder.Account, first.RunID, strings.ToLower(anew[:1])+anew[1:])
	}

	// The clone is the one the session worked in, where the Builder's next run
	// has not removed it: kept after a failed run, or a blocked one. It is not
	// read: the verified commit is in the daemon's checkout, or, after a round
	// that committed nothing, at origin, the clones of the rounds asked alone
	// (nothingNew). It is named so that it can be removed once the commit is
	// at origin (finish).
	// What this run holds: the secrets it was started with, and each of the
	// code host's credentials it is handed. The bridge token of the session's
	// run is not held any more and names nothing: its broker is gone.
	secrets := d.Secrets.held()
	repo := vcs.BuilderRepo{
		Builder: t.To, Remote: builder.Remote, BaseBranch: baseBranch,
		Checkout: d.Paths.Checkout(d.Project, repoName),
		Clone:    d.Paths.RunClone(d.Project, t.To, first.RunID),
		Origin:   reach(host, hostRepo, func(c codehost.Credential) { secrets = holding(secrets, c) }),
		Waiting:  func(line string) { d.say("run %s: %s", runID, redact(line, secrets)) },
	}
	// The run judged again is this Builder's own, and the branch it went on
	// with may be one another Builder of the repository opened: that one name
	// is taken over again, held to the charter as the run's round held it.
	if other := takenOver(prev.Branch, t); other != "" {
		opened, ticketed := vcs.TicketBranchBuilder(other, t.ID)
		if !ticketed || !slices.Contains(d.sharing(t.To), opened) {
			mend := anew
			if ticketed {
				mend = "The way on: " + ticket.RegisterAgain(printable(opened)) + "; else: " + anew
			}
			return refuse("its last run, %s, names the branch %s, which is neither builder %s's branch of the ticket nor that of another builder registered on its repository. %s", prev.RunID, printable(other), t.To, mend)
		}
		repo.TakesOver = other
	}
	var collected vcs.Collected
	if round != nil {
		why, err := d.roundsHeldMore(ctx, repo, repoName, runID, round, earlier, secrets)
		if err != nil {
			return res, fmt.Errorf("ticket %s was not taken up again: %w", t.ID, err)
		}
		if why != "" {
			return refuse("its last run, %s, a round that committed nothing on the commit %s run %s left at a cap, is not taken up: %s. %s", round.RunID, shortCommit(prev.VerifiedCommit), prev.RunID, why, anew)
		}
	} else {
		collected, err = repo.Recollect(ctx, vcs.Branch{Name: prev.Branch, Ticket: t.ID, Base: prev.BaseCommit}, prev.VerifiedCommit)
		if errors.Is(err, vcs.ErrAgentFolder) {
			return refuse("the commit run %s verified, %s, is not judged or pushed: %s. %s", prev.RunID, shortCommit(prev.VerifiedCommit), refusalSaid(err, secrets), anew)
		}
		if err != nil {
			return refuse("the commit run %s verified, %s, is not one the daemon's checkout holds as verified for %s: %v. %s", prev.RunID, shortCommit(prev.VerifiedCommit), prev.Branch, err, anew)
		}
	}
	// The code host before the first git call that carries its credential,
	// the search of origin for the ticket's branches, as a run asks it before
	// the base's fetch.
	cred, rule, login, err := d.askHost(ctx, runID, host, hostRepo, t.To, builder.UnattendedInWeakerMode, warn)
	if err != nil {
		return refuse("%v", err)
	}
	apple, err := d.appleBuildTools(builder, warn)
	if err != nil {
		return refuse("%v", err)
	}
	on, err := repo.OriginBranches(ctx, t.ID)
	if err != nil {
		return refuse("%v", err)
	}
	if why := deletedSince(on, prev, t.ID); why != "" {
		return refuse("%s", why)
	}
	if name, commit, ok := originHolds(on, prev); !ok {
		return refuse("origin holds %s at %s, which is not the verified commit %s on %s, nor a commit a round whose push did not land left it at. %s", name, shortCommit(commit), shortCommit(prev.VerifiedCommit), prev.Branch, movedAtOrigin)
	}
	atOrigin, from := takenUpAt(on, prev)
	versions := d.versions(ctx, pinned)
	if err := ctx.Err(); err != nil {
		return refuse("%s before it changed anything: %v", stopped(ctx), err)
	}
	// Its ticket holds a repo Builder lane from the run it judges again, but for
	// one that a person let go of it, which asks for one as a claim does
	// (lanes.For). It takes no lock of the repository's checkout but after a
	// round that committed nothing, to ask the rounds' clones and to verify
	// again the commit of the capped run the round continued: else it moves
	// nothing of the checkout, its commit read there
	// as verified (Recollect), its gate's checkout filled from it (Snapshot),
	// and its push sent from it. A run by hand looks at the records as origin
	// has them now.
	if !d.Unattended {
		if err := svc.Refresh(ctx); err != nil {
			return refuse("%v", err)
		}
	}
	if err := d.laneFor(svc, t); err != nil {
		return res, fmt.Errorf("ticket %s was not taken up again: %w", t.ID, err)
	}
	if round != nil {
		if collected, err = d.verifiedAgain(ctx, repo, repoName, runID, t.ID, prev); err != nil {
			return res, notVerifiedAgain(err, prev, t.ID, againPull(round, first), anew, secrets)
		}
	}
	collected.Branch.From = from

	// From here the run ends in_review or failed, like any other.
	runDir, cache := d.Paths.Run(runID), d.Paths.Cache(d.Project)
	own := svc.As(config.ActorSaasy, runID)
	// The daemon's form: the move below is pushed as a claim is, and a push
	// that does not land undoes it and refuses the run.
	own.Unattended = d.Unattended
	// The lane and the pauses judged again inside the move, as a claim's are.
	own.Lane = func(t *ticket.Ticket) error { return d.laneFor(own, t) }
	own.Unpaused = func() error { return d.unpaused(t.To) }
	// A gate judged again has no session and adds no row of its own: its
	// entry and attempt are its session run's, which it continues, and it
	// spends nothing; so are its level, tier,
	// below_tier, and tags, the level and the statements its Builder reported,
	// and what the session started from, its ticket's version, the studio's
	// commit, the commit of the project's rules, and the Inputs' digest. The
	// studio's list its gate is handed is
	// its own, read at its start.
	rec := &ticket.RunRecord{
		RunID: runID, Ticket: t.ID, RunEntry: first.RunEntry, ModelRan: first.ModelRan, Swapped: first.Swapped, Attempt: first.Attempt,
		Unattended: d.Unattended, CharterCommit: ch.Commit, StartedAt: now(), Limits: &limits,
		Sources: &files.sources, Versions: versions, Account: first.Account, Server: first.Server,
		TicketVersion: first.TicketVersion, StudioCommit: first.StudioCommit, RulesCommit: first.RulesCommit, InputsDigest: first.InputsDigest,
		BuilderPart: ticket.BuilderPart{
			Builder: t.To, Continues: first.RunID, Rule: rule.record(),
			Branch: prev.Branch, BaseCommit: prev.BaseCommit, VerifiedCommit: prev.VerifiedCommit,
			Uncommitted: prev.Uncommitted, PRLevel: first.PRLevel, AboveLevel: first.AboveLevel, Statements: first.Statements,
			AppleBuildTools: apple.Openings(), Gate: []ticket.GateResult{},
		},
	}
	tieredOf(first).onto(rec)
	listOnto(rec, list)
	secrets = holding(secrets, cred)
	a := &attempt{ctx: ctx, own: own, rec: rec, res: &res, now: now, secrets: secrets, dir: runDir, warn: warn, limit: limits.RunTimeout, stop: stop}
	if err := a.takeUpAfter(on, prev, first, round); err != nil {
		return res, fmt.Errorf("ticket %s was not taken up again: %w", t.ID, err)
	}
	res.RunID, res.Status, res.Branch, res.RunDir = runID, ticket.StatusVerifying, prev.Branch, runDir
	if isDir(repo.Clone) {
		res.Clone = repo.Clone
	}
	if d.Announce != nil {
		d.Announce(runID)
	}
	d.say("run %s: ticket %s taken up again at %s, the commit run %s verified", runID, t.ID, shortCommit(prev.VerifiedCommit), first.RunID)

	ran := first.Model
	if first.ModelRan != "" {
		ran = first.ModelRan
	}
	// A record lists at most maxDenials refused calls and then says there
	// were more; the pull request says as much and no more.
	denials, more := len(first.Denials), false
	if denials > maxDenials {
		denials, more = maxDenials, true
	}
	return d.finish(a, judged{
		ticket: t, builder: builder, repo: repo, collected: collected,
		host: host, hostRepo: hostRepo, preset: files.preset, limits: limits,
		runDir: runDir, cache: cache, home: home,
		session: first.RunID, model: ran, effort: first.Effort,
		turns: first.Turns, costUSD: first.CostUSD, equivalent: first.CostEquivalent(), denials: denials, denialsOrMore: more,
		warn: warn, rule: rule, atOrigin: atOrigin, ended: sessionEnded(first),
		reask: first.ClaimedFrom == ticket.StatusChangesRequested, login: login, app: ch.Reviewer, queue: ch.MergeQueue, change: changeIDs(t, rows), scanList: list, apple: apple,
	})
}

// takeUp is a gate-again's move of its ticket to verifying, its claim, from
// failed or verifying, or from blocked where prev ended blocked at a cap
// (CapEnded), which makes the run directory with this machine's copy
// of the record in it; the run's two locks are held, so a ticket that stands at
// verifying is not being worked by a run still going (GateAgain). Its record,
// a's, carries what it carries of first, the run whose session made the commit
// (carry), and says pushed from this first write where origin's branches, on,
// hold the branch at prev's verified commit already (takenUpAt), so that a
// gate-again killed before its push leaves the proof that the branch was at
// origin for the next (deletedSince). The pull
// request it has is prev's, or first's where that names none (againPull).
func (a *attempt) takeUp(on map[string]string, prev, first *ticket.RunRecord) error {
	return a.takeUpAfter(on, prev, first, nil)
}

// takeUpAfter is takeUp after round, a round that committed nothing on prev's
// commit, nil for none, the last run in prev's place: its pull request comes
// first, and the comment names it.
func (a *attempt) takeUpAfter(on map[string]string, prev, first, round *ticket.RunRecord) error {
	a.rec.Pushed, _ = takenUpAt(on, prev)
	carry(a.rec, first)
	a.pull = againPull(prev, first)
	comment := fmt.Sprintf("Run %s takes up the commit %s that run %s verified, and judges it again with no new session.", a.rec.RunID, shortCommit(prev.VerifiedCommit), first.RunID)
	from := []string{ticket.StatusFailed, ticket.StatusVerifying}
	capped := fmt.Sprintf("Run %s takes up the commit %s that run %s verified and pushed before it ended blocked: %s", a.rec.RunID, shortCommit(prev.VerifiedCommit), first.RunID, ownWords(prev.SessionEnd, printable(prev.Outcome)))
	switch {
	case round != nil:
		a.pull = againPull(round, first)
		comment = fmt.Sprintf("%s; run %s, a round on it, committed nothing new. It verified the commit again from origin, and judges it as it stands, with no new session.", capped, round.RunID)
	case CapEnded(prev):
		comment = capped + ". It judges the commit as it stands, with no new session."
		from = append(from, ticket.StatusBlocked)
	}
	return a.move(from, ticket.StatusVerifying, comment)
}

// carry copies onto rec, a gate-again's record, what it carries of first,
// the run whose session made the commit: its round, the ticket's round that
// session ran in, and the commit it continued, so that a failed push leaves a
// record that still names the commit at origin; and the status its claim took
// the ticket from (claimed_from), so that
// the daemon's retry of the round returns its ticket there and the review it
// answered is asked again after the keep.
func carry(rec, first *ticket.RunRecord) {
	rec.Round, rec.ContinuedCommit, rec.ClaimedFrom = first.Round, first.ContinuedCommit, first.ClaimedFrom
}

// takenUpAt is where a gate-again of prev, its last run, finds origin's
// branch among on, once originHolds has held it there: at the verified
// commit, a push that went through before the gate or the pull request
// failed, so that nothing is pushed again and its record says pushed from its
// claim's first write, the proof a gate-again killed before its push leaves
// (deletedSince); or at the commit a round
// continued, where its push did not land, from which the push is a
// fast-forward leased on that commit, from, as the round's own push was
// (vcs.BuilderRepo.Push); or not at all, with no lease.
func takenUpAt(on map[string]string, prev *ticket.RunRecord) (atOrigin bool, from string) {
	at, ok := on[prev.Branch]
	switch {
	case ok && at == prev.VerifiedCommit:
		return true, ""
	case ok:
		return false, prev.ContinuedCommit
	}
	return false, ""
}

// againPull is the pull request a gate-again has (attempt.pull), which every
// end of it names and which it asks for by its number where none is open
// after its gate: its last record's, prev's; or, where that names none (a
// gate-again's kept copy at its claim, by design, or an end whose records
// write failed), the one its session run's record names, first's: the
// machine's own chain, never a record from before a person's ready, which is
// followed by a run of its own.
func againPull(prev, first *ticket.RunRecord) string {
	if prev.PRURL != "" {
		return prev.PRURL
	}
	return first.PRURL
}

// deletedSince says why a gate-again of ticket id refuses prev, its last run,
// where origin holds no branch of the ticket, on, and prev's record shows the
// branch was at origin, or "": prev says pushed, the push landed, a
// gate-again's claim among them, which says it where it found origin at the
// commit; or prev names continued_commit, a round's or a gate-again's that
// carries its session run's, which found the branch at origin at that commit
// at its claim. A branch gone since was deleted on the code
// host, a person's act, a merge with the branch deleted or a close with it
// deleted by hand. A gate-again would push it back and open a second pull
// request, so nothing is pushed; the pull request page is the place to look,
// after which a person's ready runs the ticket anew on a new branch. A record
// that names neither, a first run's whose push never landed, is held as
// before (originHolds).
func deletedSince(on map[string]string, prev *ticket.RunRecord, id string) string {
	var was string
	switch {
	case len(on) > 0:
		return ""
	case prev.Pushed:
		was = fmt.Sprintf("pushed commit %s to %s", shortCommit(prev.VerifiedCommit), printable(prev.Branch))
	case prev.ContinuedCommit != "":
		was = fmt.Sprintf("continued %s at commit %s, where origin held it at the round's claim", printable(prev.Branch), shortCommit(prev.ContinuedCommit))
	default:
		return ""
	}
	return fmt.Sprintf("its last run, %s, %s, and origin holds no branch of the ticket now: %s", prev.RunID, was, deletedWay(prev.PRURL, id))
}

// deletedWay says what a branch of ticket id that origin no longer holds is,
// and the way on, pull being the pull request a record names, "" for none.
func deletedWay(pull, id string) string {
	page := "the branch's pull request on the code host"
	if pull != "" {
		page = "the pull request " + printable(pull)
	}
	return fmt.Sprintf("the branch was deleted on the code host since, a person's act (a merge with the branch deleted, or a close with it deleted by hand), so nothing is pushed back and no second pull request opened. Look at %s; `saasy ticket update %s --status ready` runs the ticket anew on a new branch", page, id)
}

// hadSession reports whether the run of rec had a session of its own: it
// names session_end, which every run whose session ran writes and a
// gate-again's record and the writes in a claim's place never do; or,
// written before session_end existed, it is a new run's (first or again, not
// FromBranch, whose records then named the run they continued), names no run
// it continues, and is no write in a new run's claim's place (limited).
func hadSession(rec *ticket.RunRecord) bool {
	return rec.SessionEnd != "" || !rec.FromBranch() && rec.Continues == "" && !limited(rec)
}

// originHolds holds what origin holds of the ticket's branches, on, to what a
// gate-again of prev, the last run, may find there: prev's branch alone, at
// its verified commit, a push that went through having left it there; or, for
// a round whose push did not land (pushed not set), at the commit the round
// continued, where the round found it. It returns the first branch held to
// neither, sorted by name, and false.
func originHolds(on map[string]string, prev *ticket.RunRecord) (string, string, bool) {
	names := make([]string, 0, len(on))
	for name := range on {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		commit := on[name]
		left := !prev.Pushed && prev.ContinuedCommit != "" && commit == prev.ContinuedCommit
		if name != prev.Branch || (commit != prev.VerifiedCommit && !left) {
			return name, commit, false
		}
	}
	return "", "", true
}

// workedElsewhere says why a ticket is not this machine's to take up, from
// what the records hold of runs another machine made, or "" when nothing
// says so. It uses no clock: two machines' clocks agree on nothing.
//
//   - A run of the ticket made on another machine that has not ended: the
//     ticket is being worked there, or a run died there, and this machine's
//     lock says nothing about either.
//   - The last run to have written on the ticket was another machine's: the
//     comments are in the order they were written, and a run writes one when
//     it fails and when it opens its pull request.
//
// Both can only refuse. A record another machine wrote is believed when it
// says the ticket is not this machine's, and for nothing else.
func workedElsewhere(svc *ticket.Service, t *ticket.Ticket) string {
	foreign := map[string]*ticket.RunRecord{}
	for _, r := range svc.Store.RunsOf(t.ID) {
		if r.Machine != svc.Machine {
			foreign[r.RunID] = r
		}
	}
	for _, r := range foreign {
		if !runEnded(r.Status) {
			return fmt.Sprintf("the records hold a run of it made on %s, %s, that has not ended (it stands at %s): the ticket is that machine's until that run is settled there", printable(r.Machine), printable(r.RunID), printable(r.Status))
		}
	}
	for i := len(t.Comments) - 1; i >= 0; i-- {
		c := t.Comments[i]
		if c.Author != config.ActorSaasy || c.Run == "" {
			continue
		}
		if r, ok := foreign[c.Run]; ok {
			return fmt.Sprintf("the last run to write on it, %s, was made on %s: take it up there", printable(r.RunID), printable(r.Machine))
		}
		break
	}
	return ""
}

// runEnded reports whether a run whose record stands at status has ended: at
// its pull request, at its failure, or at the merge the daemon's poll wrote.
func runEnded(status string) bool {
	return status == ticket.StatusInReview || status == ticket.StatusFailed || status == ticket.StatusBlocked || status == ticket.StatusDone
}

// lostAtCollect returns this machine's last run of t, a ticket that stands
// in_progress, when that run failed at collect after verifying its commit and
// neither its move to verifying nor its failure reached the records; nil
// otherwise. A person is told to set the ticket failed only when all of these
// hold: the records were refreshed by
// a pull origin answered (fetched), since a stale copy cannot show another
// machine's newer claim; no other machine's run is on the ticket
// (workedElsewhere), so a gate-again here would not be refused for it; no
// other run of the ticket started after that one and has not ended, as a run
// whose own copy of its record was never written would have, and whose
// ticket it would be; the records' copy of the run stands at in_progress with
// no failure, so the failure was indeed lost and the ticket stands where that
// run left it; and the run was the Builder's the ticket is now.
func lostAtCollect(p config.Paths, svc *ticket.Service, t *ticket.Ticket, fetched bool) *ticket.RunRecord {
	if t.Status != ticket.StatusInProgress || !fetched {
		return nil
	}
	prev := lastKept(p, t.ID)
	if prev == nil || prev.Status != ticket.StatusFailed || prev.Failure == nil || !againAtCollect(prev.Failure.Stage, prev.VerifiedCommit) || prev.Builder != t.To {
		return nil
	}
	if workedElsewhere(svc, t) != "" {
		return nil
	}
	// Another machine's run that has not ended was refused just above, so a
	// run found here is this machine's, and its start was read off the same
	// clock as prev's.
	for _, r := range svc.Store.RunsOf(t.ID) {
		if r.RunID != prev.RunID && r.StartedAt.After(prev.StartedAt) && !runEnded(r.Status) {
			return nil
		}
	}
	held, err := svc.Store.ReadRun(prev.RunID)
	if err != nil || held.Ticket != t.ID || held.Status != ticket.StatusInProgress || held.Failure != nil {
		return nil
	}
	return prev
}

// runIDRe is the form of a run's ID, which names its directory.
var runIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// keptMax bounds this machine's copy of a run's record.
const keptMax = 4 << 20

// kept reads this machine's own copy of a run's record from the run's
// directory (attempt.keep): a plain file, read through no link, that is a
// valid record of the run its directory is named for.
func kept(p config.Paths, runID string) (*ticket.RunRecord, error) {
	if !runIDRe.MatchString(runID) {
		return nil, fmt.Errorf("%q is not a run's ID", printable(runID))
	}
	raw, err := safefs.Read(filepath.Join(p.Run(runID), localRecordFile), keptMax)
	if err != nil {
		return nil, err
	}
	rec, err := ticket.ValidateRunJSON(raw)
	if err != nil {
		return nil, err
	}
	if rec.RunID != runID {
		return nil, fmt.Errorf("it names run %q, not the run its directory is named for", printable(rec.RunID))
	}
	return rec, nil
}

// unpushed is the sweep's question of an earlier run's clone
// (vcs.BuilderRepo.Spare): why the clone is kept, or "" to remove it,
// answered in two steps. First this machine's copy of the run's
// record (kept), which no session writes: a verified commit that never
// reached origin, a commit collect refused (refused_commit, whether or not
// origin holds it), or a record that is not there or cannot be read, keeps
// the clone; a record that says pushed removes it. A record that says neither
// (a run killed before its verifying write, or one whose collect failed
// before any refusal) has the clone itself asked through ask, the run and its
// record's branch (vcs.BuilderRepo.TipsOf), and its answer read (spare). A
// spared clone stays until a person removes it, or a gate-again pushes its
// commit and removes it (finish).
func unpushed(p config.Paths, ask func(run, branch string) (vcs.Tips, error)) func(run string) string {
	return func(run string) string {
		rec, err := kept(p, run)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return "this machine keeps no record of the run, so whether its work reached origin is not known"
		case err != nil:
			return "this machine's record of the run cannot be read (" + printable(err.Error()) + "), so whether its work reached origin is not known"
		case rec.VerifiedCommit != "" && !rec.Pushed:
			return "its verified commit " + shortCommit(rec.VerifiedCommit) + " never reached origin"
		case rec.RefusedCommit != "":
			// The commit collect refused, which origin may hold or not
			// (vcs.Collected.Refused): the clone is kept for a person either way.
			return "collect refused its commit " + shortCommit(rec.RefusedCommit) + ", and the clone may hold work origin does not"
		case rec.Pushed:
			return ""
		}
		tips, err := ask(run, rec.Branch)
		return spare(rec, tips, err)
	}
}

// spare reads the clone's own answer for its ticket branch and its HEAD
// (unpushed's second step): kept when either stands at a commit other than
// the one the clone was made at, which may hold work origin does not (a HEAD
// left at an older commit of origin's is behind it, not beyond it); kept when
// the branch is not advertised, since the clone's config can hide it, or
// HEAD is unborn or not advertised, which the clone's config
// (uploadpack.hideRefs) can do to HEAD too; kept when the clone could not be
// asked or its answer read, its bound passing among it (asked); and removed
// only when both stand at that commit. A new run's clone is made at the
// record's base, a first run's gate-again's among them; a round's, told by its
// attempt (ticket.RunRecord.FromBranch) and never by its round, which every
// record names, at the commit it continued, which the record names as
// continued_commit while it keeps the base, no second record read, and one
// that names none is kept; and a shadow's run that continued its own branch
// at the commit it names as continued_commit, as a round's is.
func spare(rec *ticket.RunRecord, tips vcs.Tips, err error) string {
	const unknown = ", so whether it holds work origin does not is not known"
	made, at := rec.BaseCommit, "its base"
	if rec.FromBranch() || rec.IsShadow() && rec.ContinuedCommit != "" {
		if rec.ContinuedCommit == "" {
			return "its record continues a run and names no commit its round continued, which its clone was made at" + unknown
		}
		made, at = rec.ContinuedCommit, "the commit its round continued"
	}
	switch {
	case err != nil:
		return "the clone could not be asked where its branch is (" + printable(err.Error()) + ")" + unknown
	case tips.Branch != "" && tips.Branch != made:
		return "its branch is at " + shortCommit(tips.Branch) + ", not at " + at + ", and may hold work origin does not"
	case tips.Head != "" && tips.Head != made:
		return "its HEAD is at " + shortCommit(tips.Head) + ", not at " + at + ", and may hold work origin does not"
	case tips.Branch == "":
		return "its branch could not be read from the clone" + unknown
	case tips.Head == "":
		return "its HEAD is unborn or not advertised" + unknown
	}
	return ""
}

// lastKept returns the ticket's most recently started run among those this
// machine keeps its own record of, or nil. The order is by this machine's own
// clock, which wrote every one of them. A run directory with no record, or
// one that cannot be read, is passed over, and so is a shadow's, which is no
// run of the ticket's.
func lastKept(p config.Paths, ticketID string) *ticket.RunRecord {
	entries, err := os.ReadDir(p.Runs())
	if err != nil {
		return nil
	}
	var last *ticket.RunRecord
	for _, e := range entries {
		rec, err := kept(p, e.Name())
		if err != nil || rec.Ticket != ticketID || rec.IsShadow() {
			continue
		}
		if last == nil || rec.StartedAt.After(last.StartedAt) {
			last = rec
		}
	}
	return last
}
