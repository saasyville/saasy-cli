package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// ShadowGateAgain takes a verified commit of ticket ref's shadow, by Builder
// name, through the search for secrets, the push, and the gate once more,
// with no session, as a real run's gate-again does (GateAgain): where a real
// run's table owes the shadow a gate-again, or its continuation was written
// as one (ShadowOf), and never once its real pull request has settled. It
// takes up a run as a real run's gate-again takes up a last run, read from
// this machine's own copies of its records (shadowTakenUp): past a gate-again
// refused before it started, a run failed at the gate, the push, or the run,
// or after its commit was verified, one cut off whose copy stands in_progress
// with its commit verified, one that ended blocked at a cap, and a run that
// committed nothing on such a run's commit, in whose place that run is taken
// up, its commit verified again from origin (verifiedAgain) once each run
// between them held nothing more (nothingNew). It reads no ticket status and
// no run comment: the shadow moves nothing of its ticket. It makes no claim
// and no move to verifying, and it asks for no repo Builder lane, since a shadow
// runs beside the real run by design; it takes the lock of the ticket's
// shadow, its records read under it, and its own, and the ticket's limits as
// they stand (ShadowLimits). Origin is asked for the shadow's branch by name
// before the push and again before the gate: a branch at the verified commit is
// not pushed again, one at the commit its run continued is pushed on from
// there, leased on it, and one absent is pushed new, leased on its absence; a
// branch deleted or moved since its record says it was there
// is a person's act, and nothing is pushed. A gate-again owed that cannot
// start or take its run up, past the shadow's own refusals (its ticket's
// preflight, its Builder paused), for any cause but one that frees by itself
// (passing), writes its record blocked in its place, saying why (shadowHeld),
// so that the shadow waits to be continued again, never held at a refusal no
// one can move. Its record is a shadow's, attempt shadow and shadow_of the
// first real run, naming the shadow run it continues (shadow_continues) and,
// as any gate judged again, the run whose session made the commit
// (continues), whose entry, account, and inputs it copies: no try of its own,
// its verdict that run's. Past its bound before the search and the push, by
// the wall clock or by its context, it fails at the push, nothing pushed.
// Once origin holds the commit the clone spared for it is removed, whatever
// its gate then says. It ends done once the gate passes, leaving the copy for
// the shadow's grade as a shadow done does, and failed at its stage otherwise,
// judged by a real run's table as any shadow's end is; nothing is started
// again.
func (d *Driver) ShadowGateAgain(ctx context.Context, ref, name string) (Result, error) {
	started := d.started()
	res := Result{Warnings: []string{}, Builder: name, GateAgain: true}
	warn := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		res.Warnings = append(res.Warnings, msg)
		if d.Warn != nil {
			d.Warn("%s", msg)
		}
	}
	now, newID := d.now, d.newID
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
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
	if err := svc.Refresh(ctx); err != nil {
		return res, err
	}
	runID, err := newID()
	if err != nil {
		return res, err
	}
	// The lock of the ticket's shadow first, and its records read under it: a
	// run of it still going holds it.
	entry, release, err := d.lockedTicket(ref, runID, true, &res)
	if err != nil {
		return res, err
	}
	defer release()
	t := entry.Ticket
	refuseAs := func(code ShadowRefusal, run, why string) (Result, error) {
		return res, &ShadowRefusedError{Ticket: t.ID, Code: code, GateAgain: true, Builder: name, Mark: t.Shadow, Run: run, Why: why}
	}
	switch {
	case entry.Conflict:
		return res, &ticket.ErrConflict{ID: t.ID}
	case t.Shadow == "":
		return refuseAs(ShadowRefusedNotMarked, "", "")
	case t.Shadow != name:
		return refuseAs(ShadowRefusedMark, "", "")
	}
	reals := svc.Store.RunsOf(t.ID)
	runs := append(slices.Clone(reals), svc.Store.ShadowsOf(t.ID)...)
	shadows := ticket.MarkedShadows(t, runs)
	state := ShadowOf(t, runs, svc.Machine)
	run := ""
	if state.Last != nil {
		run = state.Last.RunID
	}
	switch {
	case state.Settled:
		return refuseAs(ShadowRefusedSettled, run, state.Why)
	case state.Next != ShadowGateAgain:
		return res, &ShadowRefusedError{Ticket: t.ID, Code: ShadowRefusedNoGateAgain, GateAgain: true, Builder: name, Run: run, Why: state.Why, Way: state.Way, Cause: shadowCause(state)}
	}
	shadowed, no, why := shadowedBy(reals, state.Last)
	if shadowed == nil {
		return refuseAs(no, run, why)
	}
	builder := ch.Builders[name]
	limits := ShadowLimits(ch, t, shadowed, shadows)
	secrets := d.Secrets.held()
	// From here on, a gate-again owed that cannot start or take its run up
	// says why on a record of its own, and the shadow waits to be continued
	// again, for any cause but one that frees by itself (passing); from, where
	// a ready would then continue the branch, "" where it would start again
	// from the base.
	branchAt := ""
	if shadowNext(state.Last) == ShadowBranch {
		branchAt = shadowBranchAt(state.Last)
	}
	hold := func(from, format string, args ...any) (Result, error) {
		return d.shadowHeld(shadowHold{
			runID: runID, name: name, entry: state.Last.RunEntry, tier: state.Last.Tier, shadowed: shadowed, last: state.Last, from: from, limits: limits,
			held:    ticket.ShadowHeld{Why: ticket.HeldGateAgainRefused, Said: ticket.HeldSaid(ticket.HeldGateAgainRefused, 0, 0, fmt.Sprintf(format, args...))},
			charter: ch.Commit, account: state.Last.Account, server: state.Last.Server, now: now, secrets: secrets, warn: warn, res: &res,
		})
	}
	holdErr := func(err error) (Result, error) {
		if passing(ctx, err) {
			return res, fmt.Errorf("no shadow of ticket %s was taken up again: %w", t.ID, err)
		}
		return hold(branchAt, "%s", refusalSaid(err, secrets))
	}
	// The shadow's own refusals, which write nothing, as its session run's:
	// the ticket's preflight, the studio's list for its gate's leak scan, and
	// its Builder paused.
	studio, err := ClaimStudio(ctx, d.Paths, studioRemote(d.Config, d.Project), ch)
	if err != nil {
		return res, err
	}
	rows, problems := studio.CheckTicket(t)
	if len(problems) > 0 {
		return res, &PreflightError{Ticket: t.ID, Problems: problems}
	}
	unlockRun, err := acquireRunLock(d.Paths, d.Project, name, runID)
	if err != nil {
		return res, fmt.Errorf("no shadow of ticket %s was taken up again: %w", t.ID, err)
	}
	defer unlockRun()
	list, err := studio.ScanList(t.ID)
	if err != nil {
		return res, err
	}
	if err := d.unpaused(name); err != nil {
		return res, fmt.Errorf("no shadow of ticket %s was taken up again: %w", t.ID, err)
	}
	ctx, copying, stop, cancel, err := shadowBound(ctx, started, t, limits)
	if err != nil {
		return holdErr(err)
	}
	defer cancel()
	// The run to take up, from this machine's own copies of its records: what
	// the records say of a run is somebody's word.
	keptOf := func(id string) (*ticket.RunRecord, error) {
		rec, err := kept(d.Paths, id)
		switch {
		case err != nil:
			return nil, err
		case !rec.IsShadow() || rec.Ticket != t.ID || rec.Builder != name:
			return nil, fmt.Errorf("this machine's record of run %s is not a shadow of this ticket by %s", rec.RunID, name)
		}
		return rec, nil
	}
	last, err := keptOf(state.Last.RunID)
	if err != nil {
		return hold(branchAt, "this machine keeps no record of its run %s (%v), and a commit is taken up again on the machine whose run verified it", state.Last.RunID, refusalSaid(err, secrets))
	}
	prev, round, earlier, why := shadowTakenUp(last, keptOf)
	switch {
	case prev == nil:
		return hold(branchAt, "%s", why)
	case prev.VerifiedCommit == "" || prev.Branch == "" || prev.BaseCommit == "":
		return hold(branchAt, "its run %s verified no commit, so there is nothing to judge again", prev.RunID)
	}
	// The run whose session made the commit.
	first := prev
	if !hadSession(prev) {
		if first, err = keptOf(prev.Continues); err != nil {
			return hold(branchAt, "this machine's record of run %s, whose session made the commit: %v", printable(prev.Continues), err)
		}
		if !hadSession(first) {
			return hold(branchAt, "run %s, which run %s names as the one it continues, had no session of its own", first.RunID, prev.RunID)
		}
	}
	res.Continues, res.Attempt = first.RunID, ticket.AttemptShadow
	repoName, err := vcs.RepoName(builder.Remote)
	if err != nil {
		return holdErr(err)
	}
	files, err := d.loadFiles(ch.Templates, ch.TicketPrefix, name, builder, repoName, limits)
	if err != nil {
		return holdErr(err)
	}
	host, hostRepo, err := d.Host(builder.Remote, hosts, d.Secrets)
	if err != nil {
		return holdErr(fmt.Errorf("builder %s: %w", name, err))
	}
	home := d.Home
	if home == "" {
		if home, err = os.UserHomeDir(); err != nil {
			return holdErr(fmt.Errorf("locating the home directory: %w", err))
		}
	}
	pinned, err := d.pinned(first.Harness)
	if err != nil {
		return holdErr(err)
	}
	// The branch is searched for what the session held before it is pushed,
	// as a real run's gate-again searches it: the same login, by its mark.
	if builder.Harness != config.VendorCodex {
		if err := d.claudeLogin(name, builder); err != nil {
			return holdErr(err)
		}
	}
	mark, err := safefs.Read(filepath.Join(d.Paths.Run(first.RunID), loginMarkFile), 256)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return hold(branchAt, "run %s left no mark of the login its session held (its files are gone, or it ran before saasy kept one for a shadow), so its branch cannot be searched for what the session held before a push: continue it as a %s, which continues its branch with a new session", first.RunID, ticket.ContinueReady)
	case err != nil:
		return hold(branchAt, "reading run %s's mark of its login: %v", first.RunID, err)
	case strings.TrimSpace(string(mark)) != d.sessionMark(builder):
		return hold(branchAt, "builder %s's account %s is not on the login the session of run %s ran on, and the branch is searched for what the session held before it is pushed: continue it again once that login is back, or as a %s", name, builder.Account, first.RunID, ticket.ContinueReady)
	}
	repo := vcs.BuilderRepo{
		Builder: name, Remote: builder.Remote, BaseBranch: baseBranch, Prefix: vcs.ShadowPrefix,
		Checkout: d.Paths.Checkout(d.Project, repoName),
		Clone:    d.Paths.RunClone(d.Project, name, first.RunID),
		Origin:   reach(host, hostRepo, func(c codehost.Credential) { secrets = holding(secrets, c) }),
		Waiting:  func(line string) { d.say("run %s: %s", runID, redact(line, secrets)) },
	}
	var collected vcs.Collected
	if round != nil {
		why, err := d.roundsHeldMore(ctx, repo, repoName, runID, round, earlier, secrets)
		switch {
		case err != nil && passing(ctx, err):
			return res, fmt.Errorf("no shadow of ticket %s was taken up again: %w", t.ID, err)
		case err != nil:
			return holdErr(err)
		case why != "":
			return hold(branchAt, "its run %s, which committed nothing on the commit %s run %s left at a cap, is not taken up: %s", round.RunID, shortCommit(prev.VerifiedCommit), prev.RunID, why)
		}
	} else if collected, err = repo.Recollect(ctx, vcs.Branch{Name: prev.Branch, Ticket: t.ID, Base: prev.BaseCommit}, prev.VerifiedCommit); err != nil {
		return hold(branchAt, "the commit run %s verified, %s, is not one the daemon's checkout holds as verified for %s: %s", prev.RunID, shortCommit(prev.VerifiedCommit), prev.Branch, refusalSaid(err, secrets))
	}
	cred, rule, _, err := d.askHost(ctx, runID, host, hostRepo, name, builder.UnattendedInWeakerMode, warn)
	if err != nil {
		return holdErr(err)
	}
	apple, err := d.appleBuildTools(builder, warn)
	if err != nil {
		return holdErr(err)
	}
	secrets = holding(secrets, cred)
	// Origin asked for the shadow's branch by name, as a real gate-again asks
	// for its ticket's (deletedSince, originHolds, takenUpAt).
	at, err := repo.BranchAtOrigin(ctx, prev.Branch)
	switch {
	case err != nil && ctx.Err() == nil:
		return hold(branchAt, "origin could not be asked where %s is: %s", prev.Branch, refusalSaid(err, secrets))
	case err != nil:
	case at == "" && (prev.Pushed || prev.ContinuedCommit != ""):
		return hold("", "its run %s %s, and origin holds no %s now: it was deleted on the code host since, a person's act, so nothing is pushed back; a %s starts the shadow again from its real run's base", prev.RunID, shadowWasAt(prev), prev.Branch, ticket.ContinueReady)
	case at != "" && at != prev.VerifiedCommit && (prev.Pushed || at != prev.ContinuedCommit):
		return hold("", "origin holds %s at %s, which is not the verified commit %s nor a commit its run left it at: it was moved on the code host since, a person's act; look at it there, and delete it if it is not wanted, after which a %s starts the shadow again from its real run's base", prev.Branch, shortCommit(at), shortCommit(prev.VerifiedCommit), ticket.ContinueReady)
	}
	atOrigin, from := at == prev.VerifiedCommit, ""
	if !atOrigin && at != "" {
		from = prev.ContinuedCommit
	}
	if round != nil {
		if collected, err = d.verifiedAgain(ctx, repo, repoName, runID, t.ID, prev); err != nil {
			if passing(ctx, err) {
				return res, fmt.Errorf("no shadow of ticket %s was taken up again: %w", t.ID, err)
			}
			return hold(branchAt, "the commit run %s verified, %s, is not verified again from origin: %s", prev.RunID, shortCommit(prev.VerifiedCommit), redact(printable(refusalSaid(err, secrets)), secrets))
		}
	}
	collected.Branch.From = from
	versions := d.versions(ctx, pinned)
	if err := ctx.Err(); err != nil {
		return holdErr(fmt.Errorf("%s before it changed anything: %w", stopped(ctx), err))
	}

	runDir, cache := d.Paths.Run(runID), d.Paths.Cache(d.Project)
	rec := &ticket.RunRecord{
		RunID: runID, Ticket: t.ID, RunEntry: first.RunEntry, ModelRan: first.ModelRan, Swapped: first.Swapped, Attempt: ticket.AttemptShadow,
		Level: shadowed.Level, Tier: first.Tier, Tags: shadowed.Tags, Status: ticket.StatusInProgress,
		Unattended: d.Unattended, CharterCommit: ch.Commit, StartedAt: now(), Limits: &limits,
		Sources: &files.sources, Versions: versions, Account: first.Account, Server: first.Server,
		TicketVersion: first.TicketVersion, StudioCommit: first.StudioCommit, RulesCommit: first.RulesCommit, InputsDigest: first.InputsDigest,
		BuilderPart: ticket.BuilderPart{
			Builder: name, ShadowOf: shadowed.RunID, ShadowContinues: state.Last.RunID, Continues: first.RunID, Rule: rule.record(),
			Branch: prev.Branch, BaseCommit: prev.BaseCommit, VerifiedCommit: prev.VerifiedCommit, Pushed: atOrigin, ContinuedCommit: prev.ContinuedCommit,
			Uncommitted: prev.Uncommitted, PRLevel: first.PRLevel, AboveLevel: first.AboveLevel, Statements: first.Statements,
			StudioCommitEnd: first.StudioCommitEnd, InputsDigestEnd: first.InputsDigestEnd, AppleBuildTools: apple.Openings(), Gate: []ticket.GateResult{},
		},
	}
	listOnto(rec, list)
	a := &attempt{ctx: ctx, own: d.shadowService(name, runID), rec: rec, res: &res, now: now, secrets: secrets, dir: runDir, warn: warn, limit: limits.RunTimeout, stop: stop, atPoint: d.atPoint}
	if err := a.shadowWrite(); freesItself(err) {
		return res, fmt.Errorf("no shadow of ticket %s was taken up again: %w", t.ID, err)
	} else if err != nil {
		return res, &ShadowRefusedError{Ticket: t.ID, Code: ShadowRefusedOther, GateAgain: true, Why: fmt.Sprintf("its record could not be written: %v", err)}
	}
	res.RunID, res.Status, res.Branch, res.RunDir = runID, ticket.StatusInProgress, prev.Branch, runDir
	if d.Announce != nil {
		d.Announce(runID)
	}
	d.say("run %s: shadow of ticket %s taken up again at %s, the commit run %s verified", runID, t.ID, shortCommit(prev.VerifiedCommit), first.RunID)
	a.at(pointRecorded)

	// Past its bound before the search and the push it fails at the push, as
	// a real gate-again does, nothing pushed, by the wall clock or by its own
	// clock, which may have ended its context during the records' write,
	// told from an interrupt by the stop's cause on its failure; the push is
	// the run's own, on its context.
	switch {
	case a.pastBound():
		return a.shadowFail(StagePush, a.boundPassed())
	case ctx.Err() != nil:
		return a.shadowFail(StagePush, "nothing was pushed")
	}
	if stage, reason := d.shadowPushed(ctx, a, repo, collected, host, hostRepo, atOrigin); stage != "" {
		return a.shadowFail(stage, reason)
	}
	// Origin asked again before the gate judges the commit: a branch a person
	// moved or deleted since is not judged for a commit off it.
	switch at, err := repo.BranchAtOrigin(ctx, prev.Branch); {
	case err != nil:
		return a.shadowFail(StagePush, fmt.Sprintf("origin could not be asked where %s is before its gate: %s", prev.Branch, refusalSaid(err, secrets)))
	case at != collected.Tip:
		return a.shadowFail(StagePush, fmt.Sprintf("origin holds %s at %s before its gate, not at the verified commit %s: it was moved or deleted on the code host since, a person's act", prev.Branch, atSaid(at), shortCommit(collected.Tip)))
	}
	// Origin holds the commit: the clone spared for it goes, whatever the gate
	// then says, as a real gate-again's does.
	if err := repo.RemoveClone(); err != nil && isDir(repo.Clone) {
		warn("the clone of run %s was not removed (%v): the Builder's next run removes it", first.RunID, err)
	}
	if a.pastBound() || ctx.Err() != nil {
		return a.shadowFail(StageGate, a.boundPassed())
	}
	d.say("run %s: the gate is judging the shadow's %s again", runID, shortCommit(collected.Tip))
	report, err := d.Gate.Run(ctx, gate.Spec{
		RunID: runID, Root: d.Paths.Root, RunDir: runDir,
		Repo: repo, Collected: collected,
		Cache: cache, DenyRead: d.Config.DenyRead, Preset: files.preset, Credentials: d.Config.Credentials(d.Paths), Apple: apple,
		AuthorName: AuthorName(name), AuthorEmail: AuthorEmail(name),
		Limits: gate.LimitsFrom(limits), Allowance: t.TestAllowance,
		Contract: gate.ContractFrom(builder), ContractAllowance: t.ContractAllowance, OutsideTests: builder.OutsideTestPaths,
		TicketPrefix: ch.TicketPrefix, PrivateWords: ch.PrivateWords, OldIDForms: ch.OldIDForms, ScanList: list,
		Progress: d.gateSays(), Lane: d.ciLane(a, lanes.CIShadow),
	})
	rec.Gate, rec.GateNotes, rec.DiffLines, rec.BehaviourLines = report.Records(), report.Notes, report.DiffLines, report.BehaviourLines
	var none *noLaneError
	switch {
	case errors.As(err, &none):
		return a.shadowUnlaned(none, report.Failed())
	case err != nil:
		return a.shadowFail(StageGate, err.Error())
	case !report.Passed:
		return a.shadowFail(StageGate, describeGate(report))
	case a.pastBound():
		return a.shadowFail(StageGate, a.boundPassed())
	}
	// The pull request the shadow would have opened, as a real gate-again's
	// is composed: its session run named, that session's unfinished end, and
	// its refused calls counted as its record lists them.
	ran := first.Model
	if first.ModelRan != "" {
		ran = first.ModelRan
	}
	denials, more := len(first.Denials), false
	if denials > maxDenials {
		denials, more = maxDenials, true
	}
	summary, unread := shadowSummaryOf(d.Paths, first, shadows)
	title, body := Title(t), Body(Summary{
		Ticket: t.ID, RunID: runID, Session: first.RunID, Builder: name, BuilderSummary: summary, Shadow: true, SummaryUnread: unread,
		Gate:     report,
		Contract: gate.ContractChange{Producer: name, Consumers: builder.Consumers, Files: report.ContractFiles, Ticket: t.ID, RunID: runID},
		Denials:  denials, DenialsOrMore: more, Model: ran, Effort: first.Effort, Turns: first.Turns, CostUSD: first.CostUSD, CostEquivalent: first.CostEquivalent(),
		RunDir: runDir, Home: home, Hidden: hiddenPlaces(repo.Clone, runDir, home), Weaker: rule.weaker, Apple: apple.On(),
		Uncommitted: rec.Uncommitted, Ended: sessionEnded(first), Level: rec.PRLevel, TicketLevel: rec.Level, Statements: rec.Statements, Change: changeIDs(t, rows),
	})
	_, err = a.shadowEnded(ticket.StatusDone, nil, "")
	d.shadowCopy(copying, a, repo, collected, title, body)
	return res, err
}

// shadowWasAt says where prev's record says the shadow's branch was at
// origin, for a gate-again's refusal of a branch deleted since: pushed at its
// verified commit, or continued at the commit it continued.
func shadowWasAt(prev *ticket.RunRecord) string {
	if prev.Pushed {
		return fmt.Sprintf("pushed commit %s to %s", shortCommit(prev.VerifiedCommit), printable(prev.Branch))
	}
	return fmt.Sprintf("continued %s at commit %s, where origin held it", printable(prev.Branch), shortCommit(prev.ContinuedCommit))
}

// atSaid is a commit origin answered a branch at, "no commit" for a branch
// it holds not.
func atSaid(commit string) string {
	if commit == "" {
		return "no commit, the branch gone"
	}
	return shortCommit(commit)
}
