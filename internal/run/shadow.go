package run

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/pin"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

const (
	CodeShadowMarkedForAnother cli.ErrorCode = "shadow-marked-for-another-builder"
	// CodeShadowNoRealRun is of a ticket that no real run has claimed yet.
	CodeShadowNoRealRun cli.ErrorCode = "shadow-without-real-run"
	// CodeShadowRealRunMissing is of a shadow that ran, and whose ticket's
	// records do not hold the real run it follows.
	CodeShadowRealRunMissing cli.ErrorCode = "shadow-real-run-record-missing"
	CodeShadowRunning        cli.ErrorCode = "shadow-already-running"
	// CodeShadowDone is of a shadow that passed its gate.
	CodeShadowDone  cli.ErrorCode = "shadow-already-done"
	CodeShadowWaits cli.ErrorCode = "shadow-waits-to-be-continued"
	// CodeShadowGateAgainOwed is of a session asked for in its place.
	CodeShadowGateAgainOwed cli.ErrorCode = "shadow-owed-gate-again"
	// CodeShadowNoGateAgain is of a gate-again asked for where a run with a
	// session is owed.
	CodeShadowNoGateAgain cli.ErrorCode = "shadow-owed-no-gate-again"
	// CodeShadowElsewhere is of a gate-again that is owed, or would have to
	// run, on the machine whose clone holds the commit.
	CodeShadowElsewhere cli.ErrorCode = "shadow-gate-again-on-another-machine"
	// CodeShadowTakesNoGateAgain is of a shadow that waits, and none of whose
	// runs a gate-again can take up.
	CodeShadowTakesNoGateAgain cli.ErrorCode = "shadow-takes-no-gate-again"
)

// Shadow runs ticket ref's shadow as Builder name, the Builder its shadow
// mark names: another Builder's quiet copy of the ticket's real run, to score
// it for the next tier. It runs as its own Builder, in that Builder's clone
// folder, on its account, and takes nothing of the ticket: no claim, no status
// move, no comment, no pull request, and no repo Builder lane,
// since it runs beside the real run by design. The ticket's first real run
// (ticket.ShadowedRun), which every run of its shadow names, gives it its base,
// its level, its tags, and its rules, whatever later real runs the ticket has,
// and its first run its limits, every later run taking the ticket's as they
// stand (ShadowLimits); the ticket is gated by that run's tier, so its own
// entry need only take work, and no below_tier is written. It runs as a real
// run does, counted on the records of the Builder its mark names (ShadowOf),
// read under the lock of the ticket's shadow, which it holds, as its own lock,
// until its copy is made:
// its first run, and one after an end that left no branch of it at origin,
// makes its clone under the repository's checkout lock at that base, held to
// be in main's history (vcs.BuilderRepo.ShadowAt); one after an end that left
// its branch at origin continues shadow/<builder>/<ticket> at the commit its
// newest record names, origin asked for it first, as a round continues a real
// run's branch, handed its own last end, past runs sent back, and the answers
// written on its records in place of the ticket's comments; past its round's
// runs it starts no session, and neither does an owed run refused before its
// record, past the shadow's own refusals (its ticket's preflight, its Builder
// paused or without its place or its model, an older pinned Codex), for any
// cause but one that frees by itself (passing), each with its record written
// blocked in its place, saying why (shadowHeld), so that it waits to be
// continued; and once its real pull request has settled no run of it starts,
// its first among them. Its bridge
// keeps what it would file in its record (bridge.Broker.Shadow); its branch is
// pushed wherever a real run's would be, before its gate, every push
// expecting the branch's last pushed commit; its gate is a real run's. Every
// copy of its record, this machine's and the records', is scrubbed of the
// run's secrets first (shadowKeep, shadowWrite). Its record, attempt shadow
// and shadow_of the first real run, stands in_progress while it runs and ends
// done once the gate passed with the branch pushed, blocked where the work's
// own account ended its session, its declaration's words kept on it, and
// failed at its stage otherwise, a run that continued its branch and that
// the server or an interrupt ended with nothing committed sent back
// (ShadowSentBack); a shadow done leaves, as its last act, a copy of its
// verified commit for its grade (shadowCopy), and one failed or blocked none.
// Its end is judged by a real run's table (ShadowNow), and one that waits is
// continued by `saasy ticket continue-shadow`.
func (d *Driver) Shadow(ctx context.Context, ref, name string) (Result, error) {
	started := d.started()
	res := Result{Warnings: []string{}, Builder: name}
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
	// run of it still going holds it, whichever Builder that is, and the
	// ticket's mark may have moved since that one started.
	entry, release, err := d.lockedTicket(ref, runID, true, &res)
	if err != nil {
		return res, err
	}
	defer release()
	t := entry.Ticket
	refuseAs := func(code ShadowRefusal, run, why string) (Result, error) {
		return res, &ShadowRefusedError{Ticket: t.ID, Code: code, Builder: name, Mark: t.Shadow, Run: run, Why: why}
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
	shadowed, no, why := shadowedBy(reals, state.Last)
	if shadowed == nil {
		return refuseAs(no, "", why)
	}
	if code, run, why := notOwedNow(state); code != "" {
		return res, &ShadowRefusedError{Ticket: t.ID, Code: code, Builder: name, Run: run, Why: why, Way: state.Way, Cause: shadowCause(state)}
	}
	builder := ch.Builders[name]
	limits := ShadowLimits(ch, t, shadowed, shadows)
	// Where its next run continues its branch, the commit its newest record
	// says the branch is at at origin; "" for a new run from the base.
	from := ""
	if state.Next == ShadowBranch {
		from = shadowBranchAt(state.Last)
	}
	// The shadow's own refusals, which start nothing and write nothing: the
	// ticket's preflight, its real run's tier and its shadow's mark among it
	// (ShadowRule), the studio's list for its gate's leak scan read as a real
	// run reads it at its claim, its Builder paused, without its place or its
	// model, and a Codex Builder's pinned Codex older than the tested one.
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
		return res, fmt.Errorf("no shadow of ticket %s was started: %w", t.ID, err)
	}
	defer unlockRun()
	list, err := studio.ScanList(t.ID)
	if err != nil {
		return res, err
	}
	if err := d.unpaused(name); err != nil {
		return res, fmt.Errorf("no shadow of ticket %s was started: %w", t.ID, err)
	}
	place, err := ch.Place(name, "", "")
	if err != nil {
		return refuseAs(ShadowRefusedOther, "", err.Error())
	}
	model, effort, err := runner.Resolve(builder.Harness, builder.Model, builder.Effort, "", "")
	if err != nil {
		return refuseAs(ShadowRefusedOther, "", fmt.Sprintf("builder %s: %v", name, err))
	}
	if builder.Harness == config.VendorCodex && d.Pin != nil {
		if err := pin.CodexFloor(*d.Pin); err != nil {
			return res, err
		}
	}
	// From here on the run is owed, and a refusal of it before its record
	// writes its record held in its place, saying why, and the shadow waits
	// to be continued (shadowHeld): never held at a refusal no one can move.
	// A refusal for another run on the repository or a sign-in of the
	// account, which frees by itself (refusal), and a stop, which is no
	// refusal of the run, write nothing (passing). at is the commit a ready
	// would then continue, "" where it would start anew from the base.
	account, server := accountOf(d.Config, builder)
	secrets := d.Secrets.held()
	holdOwed := func(at string, err error) (Result, error) {
		if passing(ctx, err) {
			return res, err
		}
		return d.shadowHeld(shadowHold{
			runID: runID, name: name, entry: ticket.BuilderEntry(builder.Kind, builder.Harness, model, effort), tier: place.Entry.Tier,
			shadowed: shadowed, last: state.Last, from: at, limits: limits, charter: ch.Commit,
			held:    ticket.ShadowHeld{Why: ticket.HeldRefused, Said: ticket.HeldSaid(ticket.HeldRefused, 0, 0, refusalSaid(err, secrets))},
			account: account, server: server, now: now, secrets: secrets, warn: warn, res: &res,
		})
	}
	ctx, copying, stop, cancel, err := shadowBound(ctx, started, t, limits)
	if err != nil {
		return holdOwed(from, err)
	}
	defer cancel()
	repoName, err := vcs.RepoName(builder.Remote)
	if err != nil {
		return holdOwed(from, err)
	}
	files, err := d.loadFiles(ch.Templates, ch.TicketPrefix, name, builder, repoName, limits)
	if err != nil {
		return holdOwed(from, err)
	}
	// The rules its first real run was given, in every run of it: the two are
	// compared, so a sync of the studio or a change of the charter's [rules]
	// since reaches neither. A real run whose record names no commit of the
	// rules leaves nothing to go back to, and the shadow is given what a run
	// starting now is.
	var rules charter.BuilderRules
	fixed := shadowed.RulesCommit != ""
	if !fixed {
		rules, err = ch.BuilderRules(ctx)
	} else if rules, err = ch.BuilderRulesAt(ctx, shadowed.CharterCommit, shadowed.RulesCommit); err != nil {
		err = fmt.Errorf("the rules its real run %s was given, which a shadow is given too, are not to be had here: %w", shadowed.RunID, err)
	}
	if err != nil {
		return holdOwed(from, err)
	}
	host, hostRepo, err := d.Host(builder.Remote, hosts, d.Secrets)
	if err != nil {
		return holdOwed(from, fmt.Errorf("builder %s: %w", name, err))
	}
	home := d.Home
	if home == "" {
		if home, err = os.UserHomeDir(); err != nil {
			return holdOwed(from, fmt.Errorf("locating the home directory: %w", err))
		}
	}
	// A subscription account's lock is shared as by any run (shareAccount).
	unshare := func() {}
	if builder.Harness == config.VendorCodex {
		if err := d.codexRun(ctx, name, builder); err != nil {
			return holdOwed(from, err)
		}
	} else {
		if unshare, err = d.shareAccount(name, builder); err != nil {
			return holdOwed(from, err)
		}
		defer unshare()
		if err := d.claudeLogin(name, builder); err != nil {
			return holdOwed(from, err)
		}
	}
	if launcher, ok := d.Launcher.(interface{ Ready() error }); ok {
		if err := launcher.Ready(); err != nil {
			return holdOwed(from, err)
		}
	}
	pinned, err := d.pinned(builder.Harness)
	if err != nil {
		return holdOwed(from, err)
	}
	blueprints, err := blueprintsOf(d.Paths, d.Project)
	if err != nil {
		return holdOwed(from, err)
	}
	// What the shadow starts from, beside its real run's: the version of the
	// ticket's text it is handed, the studio's commit, and the digest of its
	// ticket's Inputs files, the last two taken again at its end
	// (attempt.shadowEnds); one that cannot be told is said, and refuses
	// nothing.
	version, why := svc.HandedVersion(ctx, shadowed, t)
	if why != "" {
		d.say("no ticket version is written on the shadow's record: %s", why)
	}
	inputsAt := func(ctx context.Context, when string) (commit, digest string) {
		commit, why := StudioCommit(ctx, d.Paths, d.Config, d.Project)
		if why != "" {
			d.say("%s%s", when, why)
		}
		if digest, why = studio.InputsDigest(t); why != "" {
			d.say("%s%s", when, why)
		}
		return commit, digest
	}
	studioAt, inputs := inputsAt(ctx, "")
	token, err := newToken()
	if err != nil {
		return holdOwed(from, err)
	}
	secrets = append(secrets, held{"the run's bridge token", token})
	// Past its round's runs, as a real run's claim is held at runs_per_round:
	// no session, its record written blocked in its place, saying why, and the
	// shadow waits to be continued.
	if state.Runs >= limits.RunsPerRound {
		res.AtLimit = true
		return d.shadowHeld(shadowHold{
			runID: runID, name: name, entry: ticket.BuilderEntry(builder.Kind, builder.Harness, model, effort), tier: place.Entry.Tier,
			shadowed: shadowed, last: state.Last, from: from, limits: limits, charter: ch.Commit,
			held: ticket.ShadowHeld{Why: ticket.HeldAtRunsLimit, Limit: limits.RunsPerRound, Runs: state.Runs,
				Said: ticket.HeldSaid(ticket.HeldAtRunsLimit, limits.RunsPerRound, state.Runs, "")},
			account: account, server: server, now: now, secrets: secrets, warn: warn, res: &res,
		})
	}
	repo := vcs.BuilderRepo{
		Builder: name, Remote: builder.Remote, BaseBranch: baseBranch, Prefix: vcs.ShadowPrefix,
		Checkout: d.Paths.Checkout(d.Project, repoName),
		Clone:    d.Paths.RunClone(d.Project, name, runID),
		Origin:   reach(host, hostRepo, func(c codehost.Credential) { secrets = holding(secrets, c) }),
		Waiting:  func(line string) { d.say("run %s: %s", runID, redact(line, secrets)) },
	}
	repo.Goes = d.goes(name)
	repo.Spare = unpushed(d.Paths, func(run, branch string) (vcs.Tips, error) {
		return asked(ctx, func(ctx context.Context) (vcs.Tips, error) { return repo.TipsOf(ctx, run, branch) })
	})
	runDir, cache := d.Paths.Run(runID), d.Paths.Cache(d.Project)
	builtin := filepath.Join(runDir, builtinSkillsDir)
	// A refusal from here on: its built-in skills gone, then its record held
	// in its place (holdOwed), the run's folder kept for its copy of it, or,
	// for a refusal that frees by itself (passing), nothing written and the
	// folder gone; at is the commit a ready would continue.
	refusedAt := func(at string, err error) (Result, error) {
		_ = os.RemoveAll(builtin)
		if !passing(ctx, err) {
			return holdOwed(at, err)
		}
		if ctx.Err() != nil {
			err = fmt.Errorf("%s before it started: %w", stopped(ctx), err)
		}
		_ = os.Remove(runDir)
		return res, fmt.Errorf("no shadow of ticket %s was started: %w", t.ID, err)
	}
	refused := func(err error) (Result, error) { return refusedAt(from, err) }
	cred, rule, _, err := d.askHost(ctx, runID, host, hostRepo, name, builder.UnattendedInWeakerMode, warn)
	if err != nil {
		return refused(err)
	}
	apple, err := d.appleBuildTools(builder, warn)
	if err != nil {
		return refused(err)
	}
	secrets = holding(secrets, cred)
	// The checkout's lock from the base's fetch until the clone is made, as a
	// real run's; the base the real run's claim recorded, held
	// to be in main's history, though main has moved on since.
	unlock, err := d.lockCheckout(ctx, repoName, runID)
	if err != nil {
		return refused(err)
	}
	defer unlock()
	base := shadowed.BaseCommit
	if _, err := repo.Base(ctx); err != nil {
		return refused(err)
	}
	if err := repo.HoldShadowBase(ctx, t.ID, base); err != nil {
		return refused(err)
	}
	// Its own branch fetched and held to the commit its newest record names,
	// as a round's is: origin asked for it by name first, as a gate-again of
	// the shadow asks it, since a branch origin holds nowhere, or anywhere
	// else, is a person's act, after which a ready starts the shadow again
	// from its real run's base; the fetch's own refusal leaves the next run
	// to continue the branch where it was.
	var fetched vcs.Branch
	if from != "" {
		at, err := repo.BranchAtOrigin(ctx, state.Last.Branch)
		switch {
		case err != nil:
			return refused(err)
		case at == "":
			return refusedAt("", fmt.Errorf("origin holds no %s now, where its run %s left it at %s: it was deleted on the code host since, a person's act, and a %s starts the shadow again from its real run's base", state.Last.Branch, state.Last.RunID, shortCommit(from), ticket.ContinueReady))
		case at != from:
			return refusedAt("", fmt.Errorf("origin holds %s at %s, not at %s where its run %s left it: it was moved on the code host since, a person's act; look at it there, and delete it if it is not wanted, after which a %s starts the shadow again from its real run's base", state.Last.Branch, shortCommit(at), shortCommit(from), state.Last.RunID, ticket.ContinueReady))
		}
		if fetched, err = repo.FetchRound(ctx, t.ID, state.Last.Branch, base, from); err != nil {
			return refused(err)
		}
	}
	settings, err := checkTesting(ctx, repo, base)
	if err != nil {
		return refused(err)
	}
	protected, err := protectedFiles(ctx, repo, base, settings.Testing, builder.OutsideTestPaths, t.TestAllowance)
	if err != nil {
		return refused(err)
	}
	protected = closable(protected, protectedBy(settings.File, builder), warn)
	if err := writeSkills(builtin, files.ticket); err != nil {
		return refused(fmt.Errorf("writing the run's built-in skills: %w", err))
	}
	instructed, err := d.instructed(runner.RunSpec{
		RunID: runID, Instructions: files.instructions, Rules: given(rules), Clone: repo.Clone, RunDir: runDir, Cache: cache,
		Preset: files.preset, Protected: protected, OutsideTests: builder.OutsideTestPaths, ContractPaths: builder.ContractPaths, BridgeToken: token, LoginDir: d.loginDir(builder),
		SkillDirs: d.Paths.SkillDirs(builtin, d.Project, config.RoleBuilder), Apple: apple,
	}, files, fixed)
	if err != nil {
		return refused(err)
	}
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return refused(fmt.Errorf("making the project's dependency cache: %w", err))
	}
	if err := runner.Prefetch(ctx, files.preset, policy.Vars{Home: home, Run: runDir, Clone: repo.Clone, Cache: cache}, repo.Checkout); err != nil {
		return refused(err)
	}
	// The repository's own instruction files as its real run read them: at
	// that run's base, the commit of origin's base branch it fetched, which
	// origin may have moved past since.
	repoFiles := runner.ReadRepoFiles(ctx, vcs.Repo{Dir: repo.Checkout}, base)
	versions := d.versions(ctx, pinned)
	if err := ctx.Err(); err != nil {
		return refused(err)
	}
	// Its input as a continued run, built before the clone as a round's is: its
	// own last end, past runs sent back (Shadowing.Input), and the answers
	// written on its records in place of the ticket's comments, which reach no
	// real run; in its own round, its whole life, since a shadow has no review
	// rounds.
	redactor := func(s string) string { return redact(s, secrets) }
	answered := *t
	answered.Comments, answered.Rounds = ShadowAnswers(shadows), 1
	var input *Round
	if from != "" {
		if input, err = d.shadowRound(ctx, repo, state.Input, &answered, base, from, redactor); err != nil {
			return refused(err)
		}
	}
	var br vcs.Branch
	if from != "" {
		d.say("run %s: continuing the shadow's %s at %s, where its run %s left it", runID, state.Last.Branch, shortCommit(from), state.Last.RunID)
		br, err = d.continued(ctx, repo, fetched)
	} else {
		d.say("run %s: making the shadow's clone at %s, the base of real run %s", runID, shortCommit(base), shadowed.RunID)
		br, err = repo.ShadowAt(ctx, t.ID, base)
	}
	if err != nil {
		return refused(err)
	}
	unlock()

	// The record, in_progress from its first write; the ticket is not touched.
	rec := &ticket.RunRecord{
		RunID: runID, Ticket: t.ID, RunEntry: ticket.BuilderEntry(builder.Kind, builder.Harness, model, effort), Attempt: ticket.AttemptShadow,
		Level: shadowed.Level, Tier: place.Entry.Tier, Tags: shadowed.Tags, Status: ticket.StatusInProgress,
		Unattended: d.Unattended, CharterCommit: ch.Commit, StartedAt: now(), Limits: &limits,
		Sources: &files.sources, Versions: versions, Account: account, Server: server,
		TicketVersion: version, StudioCommit: studioAt, RulesCommit: rules.Commit, InputsDigest: inputs,
		BuilderPart: ticket.BuilderPart{Builder: name, ShadowOf: shadowed.RunID, Rule: rule.record(), Branch: br.Name, BaseCommit: br.Base, ContinuedCommit: from,
			AppleBuildTools: apple.Openings(), Gate: []ticket.GateResult{}},
	}
	if state.Last != nil {
		rec.ShadowContinues = state.Last.RunID
	}
	listOnto(rec, list)
	a := &attempt{ctx: ctx, own: d.shadowService(name, runID), rec: rec, res: &res, now: now, secrets: secrets, dir: runDir, warn: warn, limit: limits.RunTimeout, stop: stop, atPoint: d.atPoint}
	a.shadowEnds = func(rec *ticket.RunRecord) {
		rec.StudioCommitEnd, rec.InputsDigestEnd = inputsAt(context.WithoutCancel(ctx), "at the shadow's end: ")
	}
	if err := a.shadowWrite(); err != nil {
		if rerr := repo.RemoveClone(); rerr != nil {
			warn("the clone made for the shadow was not removed (%v): remove it by hand", rerr)
		}
		if !freesItself(err) {
			err = fmt.Errorf("its record could not be written: %w", err)
		}
		return refused(err)
	}
	res.RunID, res.Status, res.Branch, res.RunDir, res.Clone = runID, ticket.StatusInProgress, br.Name, runDir, repo.Clone
	if d.Announce != nil {
		d.Announce(runID)
	}
	d.say("run %s: shadow of ticket %s, beside real run %s, on %s", runID, t.ID, shadowed.RunID, br.Name)

	folders, err := bridge.Prepare(runDir)
	if err != nil {
		return a.shadowFail(StageLaunch, err.Error())
	}
	// The mark of the login the session holds, as a real run's: a gate-again
	// of the shadow searches its branch for it before a push (ShadowGateAgain).
	if err := os.WriteFile(filepath.Join(runDir, loginMarkFile), []byte(d.sessionMark(builder)+"\n"), 0o600); err != nil {
		return a.shadowFail(StageLaunch, fmt.Sprintf("writing the run's mark of its login: %v", err))
	}
	if err := os.WriteFile(filepath.Join(runDir, riskLevelsFile), files.levels, 0o600); err != nil {
		return a.shadowFail(StageLaunch, fmt.Sprintf("writing the run's copy of the risk levels: %v", err))
	}
	// A first run's carried input is the one its real run had, where that was
	// a new run after a declared end with nothing committed: its comments
	// those from before the real run started, as the shadow's ticket is shown;
	// a later new run's is its own last end where no branch carries it
	// (Driver.shadowCarried), and the answers since in place of the ticket's
	// comments; the version it is handed, or the ticket's where that could
	// not be told.
	handed := version
	if handed == 0 {
		handed = t.Version
	}
	var carried *Carried
	switch {
	case input != nil:
	case state.Last == nil:
		carried = d.carried(ctx, t, shadowed.StartedAt, handed, redactor, warn)
	default:
		carried = d.shadowCarried(ctx, state.Input, &answered, handed, redactor, warn)
	}
	places := Places{RiskLevels: string(files.levels), RunID: runID, Round: input, Carried: carried}
	var readOnly []string
	if blueprints != "" {
		places.Blueprints, readOnly = blueprints, []string{blueprints}
	}
	spec := runner.RunSpec{
		RunID: runID, Ticket: t.ID,
		Root: d.Paths.Root, RunDir: runDir, Clone: repo.Clone, Cache: cache,
		DenyRead: d.Config.DenyRead, Credentials: d.Config.Credentials(d.Paths),
		Prompt: Prompt(t, rows, places), Instructions: instructed.Instructions, Rules: instructed.Rules, Shortens: instructed.Shortens, RepoFiles: repoFiles,
		Preset: files.preset, ReadOnly: readOnly, Hooks: files.hooks, Budgets: files.budgets,
		SkillDirs: instructed.SkillDirs, SkillList: instructed.SkillList,
		Model: model, Effort: effort,
		AuthorName: AuthorName(name), AuthorEmail: AuthorEmail(name),
		BridgeToken: token, LoginToken: d.Secrets.Login, LoginVar: d.Secrets.LoginVar, LoginDir: d.loginDir(builder), Account: builder.Account,
		BrokerKey: d.Secrets.BrokerKey, BrokerTokens: d.brokerTokens, Limits: runner.LimitsFrom(limits), Protected: protected,
		OutsideTests: builder.OutsideTestPaths, ContractPaths: instructed.ContractPaths, Apple: apple,
	}
	broker := bridge.New(bridge.Run{Project: d.Project, Builder: name, Ticket: t.ID, RunID: runID, Token: token, Living: livingRow(rows)}, folders, svc)
	broker.Caps, broker.Shadow, broker.SeenBefore = bridge.CapsFrom(limits), true, shadowed.StartedAt
	broker.Answers = shownAnswers(answered.Comments, redactor)
	broker.Withheld = func(args []byte) string { return withheld(args, secrets) }
	stopBroker, err := broker.Start(context.WithoutCancel(ctx))
	if err != nil {
		return a.shadowFail(StageLaunch, fmt.Sprintf("the bridge's broker could not start: %v", err))
	}
	d.say("run %s: starting the shadow's session (%s, effort %s); its files are in %s", runID, model, effort, runDir)
	stopFollow := d.follow(runDir, runID, repo.Clone, secrets)
	session, launchErr := d.Launcher.Launch(ctx, spec)
	unshare()
	stopFollow()
	stopBroker()
	recordSession(rec, session)
	res.CostUSD, res.CostEquivalent, res.Turns, res.Denials = session.CostUSD, rec.CostEquivalent(), session.Turns, len(session.Denials)
	if rec.Filings, err = bridge.ReadFilings(runDir); err != nil {
		warn("the shadow's kept filings could not be read, and its record holds none: %v", err)
	}
	outcome, outcomeErr := bridge.ReadOutcome(runDir)
	if level, err := bridge.ReadLevel(runDir); err == nil && level != nil && level.Level >= ticket.MinLevel && level.Level <= ticket.MaxLevel {
		rec.PRLevel, rec.AboveLevel = level.Level, t.Level > 0 && level.Level > t.Level
	}
	if report, err := bridge.ReadStatements(runDir); err != nil {
		warn("the statements the shadow's Builder reported could not be read, and its record holds none (%v)", err)
	} else if report != nil {
		rec.Statements = report.Items
	}
	// The reason, a spec-question's question, and the diff's numbers on the
	// record, as a real run's, and the declaration's other words, which a
	// real run's ticket would hold.
	declared := outcomeOnto(rec, outcome)
	declaredWordsOnto(rec, outcome)
	if launchErr != nil && session.Duration == 0 {
		reason := launchErr.Error()
		if declared != "" {
			reason += ". Before that, " + declared
		}
		return a.shadowFail(StageLaunch, reason)
	}
	salvaged := repo
	salvaged.OwnGroup = true
	pushed := func(ctx context.Context, c vcs.Collected) (string, string) {
		return d.shadowPush(ctx, a, salvaged, c, host, hostRepo)
	}
	// Any end of a session but a success is the session's failure, what it
	// committed pushed first all the same, as a real run's is; the record says
	// what ended it, which the table asks first (Judge). A launch's error is
	// said with what the run adds of the session (launchSaid): the account's
	// folder found holding what Claude Code does not write there among it,
	// whose finding on the record holds the account whatever the shadow's
	// status.
	ended, told := "", ""
	switch {
	case launchErr != nil:
		ended, told = launchEnded(launchErr.Error()+launchSaid(session, secrets), declared)
	case outcomeErr != nil:
		ended = fmt.Sprintf("the outcome the Builder declared could not be read: %v", outcomeErr)
	case declared != "":
		ended = declared
	case session.Failed:
		ended = endedAs(session, secrets)
	}
	if ended != "" {
		if told == "" {
			told = ended
		}
		rec.SessionEnd = sessionEnd(ctx, session, declared, outcomeErr)
		return d.shadowUnfinished(a, salvaged, br, ended, told, ownEnd(ctx, session, declared), pushed)
	}
	rec.SessionEnd = ticket.SessionSuccess
	walled := a.pastBound()
	salvage, cancelSalvage := a.salvage()
	defer cancelSalvage()
	collected, err := salvaged.Collect(salvage, br)
	if err != nil {
		rec.RefusedCommit = collected.Refused
		reason := a.said(err)
		if walled {
			reason = a.boundPassed() + ". " + reason
		}
		// A success with nothing committed waits, whatever stop came during
		// its collect, as a real run's does: the collect finished and found
		// nothing to judge.
		if errors.Is(err, vcs.ErrNoCommits) {
			return a.shadowEnded(ticket.StatusFailed, &ticket.RunFailure{Stage: StageCollect, Reason: reason}, "")
		}
		return a.shadowFail(StageCollect, reason)
	}
	rec.VerifiedCommit, rec.Uncommitted = collected.Tip, listed(collected.Uncommitted, secrets)
	a.shadowKeep(pointCollected)
	// The branch at origin before the gate judges it, as a real run's.
	if stage, reason := pushed(salvage, collected); stage != "" {
		return a.shadowFail(stage, reason)
	}
	if walled || a.pastBound() || ctx.Err() != nil {
		return a.shadowFail(StageGate, a.boundPassed())
	}
	d.say("run %s: the gate is judging the shadow's %s", runID, shortCommit(collected.Tip))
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
	// The pull request the shadow would have opened, composed as a real run's
	// is (judge), before its clone is gone: the body hides the clone by the
	// path its files really have too. Never opened.
	ran := model
	if session.Model != "" {
		ran = session.Model
	}
	summary, unread := shadowSummaryOf(d.Paths, rec, shadows)
	title, body := Title(t), Body(Summary{
		Ticket: t.ID, RunID: runID, Builder: name, BuilderSummary: summary, Shadow: true, SummaryUnread: unread,
		Gate:     report,
		Contract: gate.ContractChange{Producer: name, Consumers: builder.Consumers, Files: report.ContractFiles, Ticket: t.ID, RunID: runID},
		Denials:  len(session.Denials), Model: ran, Effort: effort, Turns: session.Turns, CostUSD: session.CostUSD, CostEquivalent: rec.CostEquivalent(),
		RunDir: runDir, Home: home, Hidden: hiddenPlaces(repo.Clone, runDir, home), Weaker: rule.weaker, Apple: apple.On(),
		Uncommitted: rec.Uncommitted, Level: rec.PRLevel, TicketLevel: rec.Level, Statements: rec.Statements, Change: changeIDs(t, rows),
	})
	if err := repo.RemoveClone(); err == nil {
		res.Clone = ""
	}
	// Its record reads done before the copy, whether the records' write took
	// it or this machine's copy alone kept it: a shadow that died during a
	// copy made before would be judged again over a pass, where now it loses
	// its copy alone.
	_, err = a.shadowEnded(ticket.StatusDone, nil, "")
	d.shadowCopy(copying, a, repo, collected, title, body)
	return res, err
}

// shadowedBy is the real run a shadow shadows, among reals, its ticket's real
// runs' records: the one last, its newest record, names, for a shadow
// continued, whatever later real runs the ticket has, and the ticket's first
// real run (ticket.ShadowedRun) for its first run; nil, and why, where none
// is found.
func shadowedBy(reals []*ticket.RunRecord, last *ticket.RunRecord) (*ticket.RunRecord, ShadowRefusal, string) {
	if last == nil {
		if first := ticket.ShadowedRun(reals); first != nil {
			return first, "", ""
		}
		return nil, ShadowRefusedUnclaimed, "no real run of it has claimed it yet, and a shadow starts from the base the real run's claim records"
	}
	for _, r := range reals {
		if r.RunID == last.ShadowOf {
			return r, "", ""
		}
	}
	return nil, ShadowRefusedNoRecord, fmt.Sprintf("its shadow run %s shadows real run %s, whose record the ticket's records do not hold", last.RunID, printable(last.ShadowOf))
}

// ShadowRefusal is why no run of a ticket's shadow started
// (ShadowRefusedError.Code).
type ShadowRefusal string

// The refusals of a run of a ticket's shadow by its records and its mark: no
// Builder marked, another one marked, no real run claimed, the record of the
// real run it follows missing, one going, one done, one that waits to be
// continued, its real pull request settled, a gate-again owed where a session
// run was asked for, none owed where a gate-again was asked for, a gate-again
// owed on another machine, and any other refusal.
const (
	ShadowRefusedNotMarked     ShadowRefusal = "not-marked"
	ShadowRefusedMark          ShadowRefusal = "mark"
	ShadowRefusedUnclaimed     ShadowRefusal = "unclaimed"
	ShadowRefusedNoRecord      ShadowRefusal = "no-record"
	ShadowRefusedGoing         ShadowRefusal = "going"
	ShadowRefusedDone          ShadowRefusal = "done"
	ShadowRefusedWaits         ShadowRefusal = "waits"
	ShadowRefusedSettled       ShadowRefusal = "settled"
	ShadowRefusedGateAgainOwed ShadowRefusal = "gate-again-owed"
	ShadowRefusedNoGateAgain   ShadowRefusal = "no-gate-again"
	ShadowRefusedElsewhere     ShadowRefusal = "elsewhere"
	ShadowRefusedOther         ShadowRefusal = "other"
)

// ShadowRefusedError is a run of ticket Ticket's shadow refused before it
// started, a gate-again's (GateAgain) said as one: its Code, and the facts
// its words are built from (Error), each where its code names it: the
// Builder asked for and the one the mark names; the run its newest record
// is; and Why, the records' own words for the shadow now (Shadowing.Why), with
// the way on they end in (Shadowing.Way), or a refusal's of its own for
// ShadowRefusedUnclaimed, ShadowRefusedNoRecord, and ShadowRefusedOther.
// Cause is shadowCause's word on the same records, for ShadowRefusedWaits and
// ShadowRefusedNoGateAgain, whose words are said for more than one cause.
type ShadowRefusedError struct {
	Ticket        string
	Code          ShadowRefusal
	GateAgain     bool
	Builder, Mark string
	Run, Why, Way string
	Cause         cli.ErrorCode
}

func (e *ShadowRefusedError) Error() string { return e.opening() + e.said().Error() }

func (e *ShadowRefusedError) Values() cli.ErrorValues {
	v := e.said().Values()
	v.Message = e.opening() + v.Message
	return v
}

func (e *ShadowRefusedError) opening() string {
	if e.GateAgain {
		return fmt.Sprintf("no shadow of ticket %s was taken up again: ", e.Ticket)
	}
	return fmt.Sprintf("no shadow of ticket %s was started: ", e.Ticket)
}

// said is the refusal's words and its error code, built here alone, one case
// for each Code.
func (e *ShadowRefusedError) said() *cli.CodedError {
	says := func(code cli.ErrorCode, format string, args ...any) *cli.CodedError {
		return cli.HintAtEnd(code, fmt.Sprintf(format, args...), ": ", e.Way)
	}
	switch e.Code {
	case ShadowRefusedNotMarked:
		return says(ticket.CodeShadowNotMarked, "it has no shadow mark, and a shadow runs as the Builder its ticket's mark names, not as %s", e.Builder)
	case ShadowRefusedMark:
		return says(CodeShadowMarkedForAnother, "it is marked to be shadowed by %q, not by %s", printable(e.Mark), e.Builder)
	case ShadowRefusedUnclaimed:
		return says(CodeShadowNoRealRun, "%s", e.Why)
	case ShadowRefusedNoRecord:
		return says(CodeShadowRealRunMissing, "%s", e.Why)
	case ShadowRefusedGoing:
		return says(CodeShadowRunning, "its shadow is going: %s", e.Why)
	case ShadowRefusedDone:
		return says(CodeShadowDone, "it has had its shadow: its run %s ended done, and a shadow that passed its gate is graded, not continued", e.Run)
	case ShadowRefusedSettled:
		return says(ticket.CodeShadowPullSettled, "it has had its shadow: %s, and no run of a shadow starts after that", e.Why)
	case ShadowRefusedWaits:
		return cli.WithHint(cmp.Or(e.Cause, CodeShadowWaits), fmt.Errorf("it has had its shadow for now: its run %s waits to be continued (%s)", e.Run, e.Why), "; ",
			fmt.Sprintf("`saasy ticket continue-shadow %s` continues it, as a person's ready or gate-again continues a real run", e.Ticket))
	case ShadowRefusedGateAgainOwed:
		return cli.WithHint(CodeShadowGateAgainOwed, fmt.Errorf("its run %s is owed a gate-again (%s), which judges its verified commit again with no session", e.Run, e.Why), ": ",
			fmt.Sprintf("`saasy run %s --gate-again --shadow %s`", e.Ticket, e.Builder))
	case ShadowRefusedNoGateAgain:
		return says(cmp.Or(e.Cause, CodeShadowNoGateAgain), "its shadow is owed no gate-again: %s", e.Why)
	case ShadowRefusedElsewhere:
		return says(CodeShadowElsewhere, "%s", e.Why)
	case ShadowRefusedOther:
	}
	return says("", "%s", e.Why)
}

// passing reports whether err, a refusal of an owed run of a shadow before
// its record, frees by itself, so that the run writes nothing in its place:
// what the command exits BusyExit for (freesItself), and an interrupt of ctx,
// which is no refusal of the run. A time limit of its own that passed is a
// refusal like any.
func passing(ctx context.Context, err error) bool {
	return freesItself(err) || ctx.Err() != nil && stopCause(ctx) == ticket.CauseInterrupt
}

// shadowService is the service that a run of a shadow by Builder name writes
// its record through. A shadow makes no claim, so the pauses are asked again
// at its record's first write (ticket.Service.WriteRun).
func (d *Driver) shadowService(name, runID string) *ticket.Service {
	own := d.Service.As(config.ActorSaasy, runID)
	own.Unpaused = func() error { return d.unpaused(name) }
	return own
}

// ShadowLimits are the limits a run of ticket t's shadow takes, the defaults
// laid in, shadows being the records of the Builder its mark names
// (ticket.MarkedShadows): its first run's, its first real run's, shadowed's,
// as that record holds them, since the comparison is fair only on the same
// budget, a first run being one after none but writes in place of a run
// refused before it started (ticket.HeldRefused); every later run's, the
// ticket's as they stand at its start, as a real run of it takes them
// (Ticket.LimitsOver its own Builder's entry), so that a limit the Chief
// raised on the ticket reaches the shadow's next run, its gate judged again
// among them. Never the shadow's own Builder's limits or caps. The run, its
// gate-again, and the daemon's bound of the run's child read it alike.
func ShadowLimits(ch *charter.Charter, t *ticket.Ticket, shadowed *ticket.RunRecord, shadows []*ticket.RunRecord) config.Limits {
	later := slices.ContainsFunc(shadows, func(r *ticket.RunRecord) bool { return r.Held == nil || r.Held.Why != ticket.HeldRefused })
	if !later {
		limits := config.Limits{}
		if shadowed.Limits != nil {
			limits = *shadowed.Limits
		}
		return limits.WithDefaults()
	}
	return t.LimitsOver(ch.Builders[t.To].Limits)
}

// notOwedNow is why a session run of t's shadow, its records saying state,
// starts not now, its code and the facts of it, or a code "": one going, one
// done, one that waits to be continued, one whose real pull request has
// settled, one whose newest record a gate-again takes up with no session,
// which the command's other form runs, and one owed a gate-again on another
// machine.
func notOwedNow(state Shadowing) (ShadowRefusal, string, string) {
	run := ""
	if state.Last != nil {
		run = state.Last.RunID
	}
	switch {
	case state.Going:
		return ShadowRefusedGoing, run, state.Why
	case state.Done:
		return ShadowRefusedDone, run, state.Why
	case state.Settled:
		return ShadowRefusedSettled, run, state.Why
	case state.Waits:
		return ShadowRefusedWaits, run, state.Why
	case state.Next == ShadowGateAgain:
		return ShadowRefusedGateAgainOwed, run, state.Why
	case state.Next == "":
		return ShadowRefusedElsewhere, run, state.Why
	}
	return "", "", ""
}

// shadowCause is the code of what refuses a run of a shadow whose records say
// state, one code for one state whatever form of the command asked.
func shadowCause(state Shadowing) cli.ErrorCode {
	switch {
	case state.Settled:
		return ticket.CodeShadowPullSettled
	case state.Last == nil:
		return ticket.CodeShadowNeverRan
	case state.Going:
		return CodeShadowRunning
	case state.Done:
		return CodeShadowDone
	case state.GateAgainAway:
		return CodeShadowElsewhere
	case state.Waits:
		return CodeShadowWaits
	case state.Next == ShadowGateAgain:
		return CodeShadowGateAgainOwed
	}
	return CodeShadowNoGateAgain
}

// declaredUnpushed reports whether rec, the record a shadow's new run
// follows, is one its new run carries the end of, as a real run's
// carriedFrom: its session ended on a declared reason, and no branch at
// origin carries it, nothing of it pushed, with commits or without, whether
// its collect, its secret scan, or its push failed, or it stands blocked, as
// a shadow recorded before records version 7 ended on any declaration.
func declaredUnpushed(rec *ticket.RunRecord) bool {
	return rec.IsShadow() && rec.Declared != "" && rec.SessionEnd == ticket.SessionDeclared && !rec.Pushed
}

// gateUnpushed reports whether rec, the record a shadow's new run follows,
// failed at its gate with its branch never pushed, as a shadow recorded
// before records version 7 failed its gate: no branch carries its gate's
// report, so the new run's prompt does (gateCarried).
func gateUnpushed(rec *ticket.RunRecord) bool {
	return rec.IsShadow() && rec.Status == ticket.StatusFailed && rec.Failure != nil && rec.Failure.Stage == StageGate && !rec.Pushed && rec.VerifiedCommit != ""
}

// shadowCarried is the carried input of a shadow's new run after rec, the
// record its input follows (Shadowing.Input), answered its ticket with the
// answers written on its records in place of its comments, version the
// ticket's version the run is handed: rec's declared end where nothing of it
// was pushed (declaredUnpushed), as a real run carries its last run's end
// (LastEnd); its gate's report where it failed its gate never pushed
// (gateUnpushed); nil after any other end, whose answers reach the run beside
// its ticket's comments in every read of it.
func (d *Driver) shadowCarried(ctx context.Context, rec *ticket.RunRecord, answered *ticket.Ticket, version int, redact func(string) string, warn func(string, ...any)) *Carried {
	switch {
	case declaredUnpushed(rec):
		handed, why := d.Service.HandedVersion(ctx, rec, answered)
		in, err := (LastEnd{Ticket: answered, Last: rec, Version: version, Handed: handed, HandedWhy: why, Redact: redact}).Input()
		if err != nil {
			warn("%v", err)
		}
		return in
	case gateUnpushed(rec):
		return gateCarried(d.Paths, d.Service.Machine, rec, answered, redact)
	}
	return nil
}

// gateCarried is the carried input of a shadow's new run after rec, failed at
// its gate with its branch never pushed (gateUnpushed): its gate's report, as
// a round's input gives one (RoundSources.report), then what was written
// since rec started, its answers among it, answered being its ticket with
// them in place of its comments.
func gateCarried(p config.Paths, machine string, rec *ticket.RunRecord, answered *ticket.Ticket, redact func(string) string) *Carried {
	w := &roundWriter{redact: redact}
	w.line(fmt.Sprintf("This run is a new run of the ticket, on a new branch, and no round is counted for it: the ticket's last run, %s, failed its gate and its branch never reached origin, so no branch carries the gate's report. The report follows, and then what people have written on the ticket since that run started, which may answer it.", w.span(rec.RunID)))
	RoundSources{Continued: rec, Machine: machine, Redact: redact}.report(w, p)
	comments(w, answered, rec, time.Time{})
	return &Carried{Last: rec.RunID, text: w.b.String()}
}

// shadowRound is the input of a shadow's run that continues its own branch at
// from, input the record its input is built from (Shadowing.Input) and
// answered its ticket with the answers written on its records in place of its
// comments, in the shadow's own round, as a round's input is (RoundSources):
// the gate's report where input failed at its gate, and else how input ended,
// the answers since it started beside either.
func (d *Driver) shadowRound(ctx context.Context, repo vcs.BuilderRepo, input *ticket.RunRecord, answered *ticket.Ticket, base, from string, redact func(string) string) (*Round, error) {
	commits, err := repo.Subjects(ctx, base, from)
	if err != nil {
		return nil, err
	}
	src := RoundSources{Ticket: answered, Continued: input, Commits: commits, Round: answered.Round(), Machine: d.Service.Machine, Redact: redact}
	if input.Failure != nil && input.Failure.Stage == StageGate {
		return src.Gate(d.Paths)
	}
	return src.End()
}

// declaredWordsOnto keeps on a shadow's record, rec, the words its Builder
// declared its outcome with, outcome, beside a reason with no question, whose
// words are the question's text (outcomeOnto): a real run's words go to its
// ticket, and a shadow's stay on its record, scrubbed and cut at its write.
func declaredWordsOnto(rec *ticket.RunRecord, outcome *bridge.Outcome) {
	if outcome != nil && rec.Question == nil {
		rec.DeclaredWords = strings.TrimSpace(outcome.Detail)
	}
}

// shownAnswers are answers as a shadow's bridge shows them beside its
// ticket's comments: each made printable with its line breaks kept, then
// redacted, then cut to the characters a round's input gives one comment.
func shownAnswers(answers []ticket.Comment, redact func(string) string) []ticket.Comment {
	shown := make([]ticket.Comment, 0, len(answers))
	for _, c := range answers {
		c.Text = clipRunes(redact(printableLines(c.Text)), commentMax, "")
		shown = append(shown, c)
	}
	return shown
}

// shadowPush searches what a shadow collected, c, for the run's secrets and
// sends its branch to origin through repo, with a credential of its own from
// host: a hit, or a search that cannot finish, fails it at the scan with
// nothing pushed, and a credential that cannot be had, or a push origin
// refuses, at the push. Every push expects the branch's last pushed commit
// (vcs.BuilderRepo.Push): the commit a continued run continued, or no branch
// at all for a new run's; a push refused under that lease, told by origin
// asked for the shadow's own branch, is said as a lease lost and kept on the
// record as a fact (lease_refused), on which the shadow waits and no
// gate-again takes its commit up (ShadowNow, shadowTakenUp); any other
// refusal keeps git's words, a push failure the table judges as one. The
// record says pushed, this machine's copy at once, scrubbed first. It returns
// a failure's stage and reason, or "" for none.
func (d *Driver) shadowPush(ctx context.Context, a *attempt, repo vcs.BuilderRepo, c vcs.Collected, host codehost.Host, hostRepo codehost.Repo) (stage, reason string) {
	return d.shadowPushed(ctx, a, repo, c, host, hostRepo, false)
}

// shadowPushed is shadowPush, a branch origin holds at the commit already
// (atOrigin) searched all the same and not pushed again, as a real run's
// gate-again's is (push).
func (d *Driver) shadowPushed(ctx context.Context, a *attempt, repo vcs.BuilderRepo, c vcs.Collected, host codehost.Host, hostRepo codehost.Repo, atOrigin bool) (stage, reason string) {
	hits, err := scanBranch(ctx, gitPush{repo}, c, a.secrets)
	switch {
	case err != nil:
		return StageScan, unsearched(ctx, err, c.Tip)
	case len(hits) > 0:
		return StageScan, "the branch is not pushed: " + describeHits(hits) + ". Treat the secret as leaked to the session's files: make a new one"
	case atOrigin:
		d.say("run %s: origin holds %s at %s already; nothing is pushed", a.rec.RunID, c.Branch.Name, shortCommit(c.Tip))
		a.rec.Pushed = true
		a.shadowKeep(pointPushed)
		return "", ""
	}
	cred, err := host.Credential(ctx, hostRepo)
	if err != nil {
		return StagePush, err.Error()
	}
	a.secrets = holding(a.secrets, cred)
	d.say("run %s: pushing %s", a.rec.RunID, c.Branch.Name)
	var lease *vcs.LeaseRefusedError
	switch err := (gitPush{repo}).pushVia(ctx, at(host, hostRepo, cred), c); {
	case errors.As(err, &lease), errors.Is(err, vcs.ErrBranchAtOrigin):
		a.rec.LeaseRefused = true
		return StagePush, fmt.Sprintf("%v. The branch was deleted or moved on the code host since, or pushed by another run, a person's act or a run's; its verified commit %s waits in the run's clone, and the shadow waits to be continued", err, shortCommit(c.Tip))
	case err != nil:
		return StagePush, err.Error()
	}
	a.rec.Pushed = true
	a.shadowKeep(pointPushed)
	return "", ""
}

// shadowPoint is a place in a run of a shadow, where this machine's copy of
// its record has just been kept, or its first record written: after its
// collect, after its push, after the collect of a session that did not
// succeed, and after a gate-again's first write.
type shadowPoint string

const (
	pointCollected  shadowPoint = "collected"
	pointPushed     shadowPoint = "pushed"
	pointUnfinished shadowPoint = "unfinished"
	pointRecorded   shadowPoint = "recorded"
)

// at is the run at point, which a test's hook stops at (Driver.atPoint).
func (a *attempt) at(point shadowPoint) {
	if a.atPoint != nil {
		a.atPoint(point, a)
	}
}

// shadowKeep keeps this machine's copy of a shadow's record as it stands at
// point, scrubbed of the run's secrets and its texts bounded first, as every
// write of a real run's record scrubs it (attempt.write): the copy a shadow
// found dead is failed from (FailShadow) holds nothing its session wrote
// whole.
func (a *attempt) shadowKeep(point shadowPoint) {
	a.scrub()
	a.keep("")
	a.at(point)
}

// shadowUnfinished ends a shadow whose session ran and did not succeed, ended
// as said, as a real run's is (unfinished): what it committed beyond where it
// started is collected and pushed (push) before its end is written, and it
// ends blocked where own says the work's own account ended the session, told
// its words, and failed at its session otherwise. With nothing committed, or a
// push that did not go through, it fails, at its session or at the push's
// stage; a run that continued its branch and that the server or an interrupt
// ended, whose collect found nothing committed (vcs.ErrNoCommits) and on that
// answer alone, is sent back so, the fact written on its record (sent_back,
// ShadowSentBack), as a real round is (failBack): a collect that failed for
// any other cause is a failure at its session, judged as any.
func (d *Driver) shadowUnfinished(a *attempt, repo vcs.BuilderRepo, br vcs.Branch, ended, told, own string, push func(context.Context, vcs.Collected) (string, string)) (Result, error) {
	ctx, cancel := a.salvage()
	defer cancel()
	d.say("run %s: the shadow's session did not succeed; collecting what it committed on %s", a.rec.RunID, br.Name)
	collected, err := repo.Collect(ctx, br)
	if err != nil {
		a.rec.RefusedCommit = collected.Refused
		if errors.Is(err, vcs.ErrNoCommits) {
			why := ended
			if own != "" && !strings.Contains(ended, own) {
				why = own + ": " + ended
			}
			nothing := ". It committed nothing: "
			if a.rec.ContinuedCommit != "" && a.rec.ShadowContinues != "" && a.rec.RefusedCommit == "" && sentBack(a.rec.SessionEnd) {
				a.rec.SentBack = true
				nothing = ". It committed nothing on the branch it continued, so it is sent back, not judged, and the shadow's next run continues the branch from the same commit: "
			}
			return a.shadowFail(StageSession, why+nothing+a.said(err))
		}
		return a.shadowFail(StageSession, ended+". Its branch was not collected: "+a.said(err))
	}
	a.rec.VerifiedCommit, a.rec.Uncommitted = collected.Tip, listed(collected.Uncommitted, a.secrets)
	a.shadowKeep(pointUnfinished)
	if stage, reason := push(ctx, collected); stage != "" {
		return a.shadowFail(stage, reason+". The session had ended: "+ended)
	}
	if own == "" {
		return a.shadowFail(StageSession, ended)
	}
	return a.shadowEnded(ticket.StatusBlocked, nil, own+": "+strings.TrimPrefix(strings.TrimPrefix(told, own), ": "))
}

// shadowHold is what a shadow's write in place of a run that starts nothing
// holds (Driver.shadowHeld): the run's ID and its Builder's name, entry, and
// tier; the first real run it shadows and the newest shadow record, which it
// continues; from, the commit its branch is at by that record where a run
// would continue it, "" where none would; the limits it would have run on;
// why it starts nothing, said on its record; and the run's own.
type shadowHold struct {
	runID, name    string
	entry          ticket.RunEntry
	tier           int
	shadowed, last *ticket.RunRecord
	from           string
	limits         config.Limits
	held           ticket.ShadowHeld
	charter        string
	account        *ticket.RunAccount
	server         string
	now            func() time.Time
	secrets        []held
	warn           func(string, ...any)
	res            *Result
}

// shadowHeld is a shadow's write in place of a run that starts nothing, as a
// real run's claim writes its ticket blocked at the runs of its round: past
// its round's runs (runs_per_round), counted on its own records; a gate-again
// it was owed that could not start or take its run up; or a session run it
// was owed, refused before its record, so that it waits to be continued again
// rather than held at a refusal no one can move. A record of its own, blocked
// with no session, saying why (held), naming the shadow run it continues where
// it continues one, and the branch and the commit its next run would continue
// where one would; the ticket untouched. The shadow waits to be continued. A
// pause that came since the run started refuses this write too, and the shadow
// is then owed its run as before.
func (d *Driver) shadowHeld(h shadowHold) (Result, error) {
	at := h.now()
	held := h.held
	rec := &ticket.RunRecord{
		RunID: h.runID, Ticket: h.shadowed.Ticket, RunEntry: h.entry, Attempt: ticket.AttemptShadow,
		Level: h.shadowed.Level, Tier: h.tier, Tags: h.shadowed.Tags, Status: ticket.StatusBlocked,
		Unattended: d.Unattended, CharterCommit: h.charter, StartedAt: at, EndedAt: &at, Limits: &h.limits, Account: h.account, Server: h.server,
		BuilderPart: ticket.BuilderPart{Builder: h.name, ShadowOf: h.shadowed.RunID, Held: &held, Gate: []ticket.GateResult{}},
	}
	if h.last != nil {
		rec.ShadowContinues = h.last.RunID
	}
	if h.from != "" && h.last != nil {
		rec.Branch, rec.BaseCommit, rec.ContinuedCommit = h.last.Branch, h.shadowed.BaseCommit, h.from
	}
	a := &attempt{ctx: context.Background(), own: d.shadowService(h.name, h.runID), rec: rec, res: h.res, now: h.now, secrets: h.secrets, dir: d.Paths.Run(h.runID), warn: h.warn}
	err := a.shadowWrite()
	if err != nil && rec.SchemaVersion == 0 {
		_ = os.Remove(a.dir) // only if nothing is in it
		return *h.res, fmt.Errorf("no shadow of ticket %s was started, and that it waits (%s) could not be recorded: %w", rec.Ticket, rec.Held.Said, err)
	}
	h.res.RunID, h.res.Status, h.res.RunDir, h.res.Held = h.runID, ticket.StatusBlocked, a.dir, rec.Held
	if err != nil {
		return *h.res, fmt.Errorf("shadow run %s of ticket %s, written in place of a run that starts nothing (%s), could not be recorded (%v); this machine's copy keeps it", h.runID, rec.Ticket, rec.Held.Said, err)
	}
	if d.Announce != nil {
		d.Announce(h.runID)
	}
	return *h.res, fmt.Errorf("shadow run %s of ticket %s started nothing: %s, so it waits to be continued: `saasy ticket continue-shadow %s` continues it", h.runID, rec.Ticket, rec.Held.Said, rec.Ticket)
}

// shadowBound makes, from given, the context a shadow was handed, the two it
// runs on: ctx, given bounded at the shadow's time limit (bound), with stop,
// which ends it at the wall clock's (pastBound); and copying, the context its
// copy for its grade runs on once its record reads done (shadowCopy), given
// itself, so that every stop ends the copy, whenever it comes, before the
// time limit or after it, and the time limit, which may have passed by then,
// never does.
func shadowBound(given context.Context, started time.Time, t *ticket.Ticket, limits config.Limits) (ctx, copying context.Context, stop context.CancelCauseFunc, cancel context.CancelFunc, err error) {
	bounded, cancelBound, err := bound(given, started, t, limits)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	ctx, stop = context.WithCancelCause(bounded)
	return ctx, given, stop, func() {
		stop(nil)
		cancelBound()
	}, nil
}

// shadowCopy is a shadow's last act, once its record reads done: where the
// project's pulls folder is there, the copy of its verified commit for its
// grade and its history (vcs.BuilderRepo.ForReads), in its ticket's folder
// under the pulls folder's shadows folder, apart from the ticket's own, which
// the reads of the real pull request read. The copy's pull-request.md is
// title and body, the pull request the shadow would have opened, searched
// for the run's secrets as a real run's is before it opens one, and left out
// where the search finds one. The copy runs on ctx, which no time limit of
// the shadow's ends and every stop does (shadowBound), within the copy's own
// bound; a stop come before it makes none, and a stop before it or during it
// is said in stopped's words (readsSaid). No host is asked anything. What is
// not made is a warning of the shadow's, never its failure: its record, done
// already, and its ticket are not touched for it.
func (d *Driver) shadowCopy(ctx context.Context, a *attempt, repo vcs.BuilderRepo, c vcs.Collected, title, body string) {
	if _, err := os.Lstat(d.Paths.Pulls(d.Project)); errors.Is(err, os.ErrNotExist) {
		return
	}
	commit := shortCommit(c.Tip)
	say := func(format string, args ...any) {
		a.warn("%s", redact(printable(fmt.Sprintf(format, args...)), a.secrets))
	}
	text := []byte(title + "\n\n" + body)
	if hits := scanText(title+"\n"+body, a.secrets); len(hits) > 0 {
		text = nil
		say("The copy of the shadow's commit %s for its grade holds no %s: the pull request's text was not written: %s. Make a new secret.", commit, vcs.CopyText, describeHits(hits))
	}
	if ctx.Err() != nil {
		say("No copy of the shadow's commit %s and no history were made for its grade: %s.", commit, stopped(ctx))
		return
	}
	made := repo.ForReads(ctx, c, d.Paths.ShadowPullsOf(d.Project, c.Branch.Ticket), text)
	if made.Refused != nil {
		say("No copy of the shadow's commit %s and no history were made for its grade: %v.", commit, made.Refused)
		return
	}
	if made.History != nil {
		say("The shadow's history for its grade was not made or grown with commit %s: %v.", commit, readsSaid(ctx, made.History))
	}
	if made.Copy != nil {
		say("No copy of the shadow's commit %s was made for its grade: %v.", commit, readsSaid(ctx, made.Copy))
	}
}

// shadowSummary is the summary of the pull request a shadow would have
// opened: the last comment its Builder made on its own ticket during the
// shadow, whole, as its bridge kept it in runDir (bridge.ReadSummary), and
// never as its record's filings keep it, cut. It is "" where the Builder made
// none; unread says why that comment cannot be read, where it cannot, its
// file unread, its place among the shadow's filings holding not the comment
// it was kept for (bridge.Summary.Of), or the comment refused at the
// filings' count, and no earlier comment stands in for it.
func shadowSummary(runDir string, filings []ticket.RunFiling) (text, unread string) {
	return shadowSummaryIn(runDir, filings)
}

// shadowSummaryOf is shadowSummary across a shadow's runs, rec being the run
// whose copy for its grade is made (or, for a gate judged again, its session
// run's record) and earlier the shadow's records: the last summary the shadow
// posted, known from its records, newest first by start and then by run ID,
// rec among them, so that a run continued after its summary was posted is
// graded with it. A run posted one where its record keeps a comment on its own
// ticket (summaryFiling), or its filings reached their count, where one could
// have been refused; the first such run's folder on this machine is read for
// it, and where that folder is gone, or its summary file is gone though its
// record keeps the comment, its summary is said to be unavailable, never an
// earlier run's taken in its place. A comment on another ticket is no summary
// and hides none; a gate judged again, which has no session, posts none.
func shadowSummaryOf(p config.Paths, rec *ticket.RunRecord, earlier []*ticket.RunRecord) (text, unread string) {
	recs := []*ticket.RunRecord{rec}
	for _, r := range earlier {
		if r.RunID != rec.RunID {
			recs = append(recs, r)
		}
	}
	slices.SortFunc(recs, func(a, b *ticket.RunRecord) int {
		if c := b.StartedAt.Compare(a.StartedAt); c != 0 {
			return c
		}
		return strings.Compare(b.RunID, a.RunID)
	})
	for _, r := range recs {
		own := slices.ContainsFunc(r.Filings, func(f ticket.RunFiling) bool { return summaryFiling(f, r.Ticket) })
		if !own && len(r.Filings) < ticket.MaxFilings || !runIDRe.MatchString(r.RunID) {
			continue
		}
		dir := p.Run(r.RunID)
		switch s, err := bridge.ReadSummary(dir); {
		case err == nil && s == nil && !isDir(dir):
			return "", fmt.Sprintf("the shadow's last summary was posted by its run %s, whose folder this machine no longer keeps, and no earlier summary stands in for it", r.RunID)
		case err == nil && s == nil && own:
			return "", fmt.Sprintf("the shadow's last summary was posted by its run %s, whose summary file this machine no longer keeps, and no earlier summary stands in for it", r.RunID)
		case err == nil && s == nil:
			// Its filings at their count, and no comment of its own among
			// them nor refused: it posted no summary.
			continue
		}
		return shadowSummaryIn(dir, r.Filings)
	}
	return "", ""
}

// summaryFiling reports whether filing f, kept on a shadow's record of
// ticket id, is a comment on that ticket, its summary, by the ticket its
// arguments name, the ID or a prefix of it as the bridge takes one; a comment
// whose arguments cannot be read, cut at their bound, may be, and is taken
// to be.
func summaryFiling(f ticket.RunFiling, id string) bool {
	if f.Tool != bridge.ToolTicketComment {
		return false
	}
	var args struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(f.Args), &args); err != nil {
		return true
	}
	return args.ID != "" && strings.HasPrefix(id, strings.TrimSpace(args.ID))
}

// shadowSummaryIn is the summary kept in one run's folder, runDir, held to
// that run's filings.
func shadowSummaryIn(runDir string, filings []ticket.RunFiling) (text, unread string) {
	s, err := bridge.ReadSummary(runDir)
	switch {
	case err != nil:
		return "", err.Error()
	case s == nil:
		return "", ""
	case s.Refused:
		return "", fmt.Sprintf("it was refused, as the shadow run had kept %d filings, comments, and acknowledgements, as many as its record holds", ticket.MaxFilings)
	case !s.Of(filings):
		return "", "the shadow's record does not keep the comment where its text was kept"
	}
	return s.Text, ""
}

// shadowFail ends a shadow run failed at stage with reason, the run's stop's
// cause on its failure where one came, as a real run's failure records it.
func (a *attempt) shadowFail(stage, reason string) (Result, error) {
	return a.shadowEnded(ticket.StatusFailed, &ticket.RunFailure{Stage: stage, Reason: reason, Cause: a.taken().cause}, "")
}

// shadowEnded ends a shadow run at status: failed with failure, its reason
// made printable, redacted, and cut, and the run's stop said before it where
// one came; blocked, the work's own account having ended its session, said
// as said; or done, its gate passed with its branch pushed. Its record is
// written alone, the ticket never touched, and this machine's copy kept with
// it; a failed or blocked shadow waits for the daemon's judgement or its
// continuation.
func (a *attempt) shadowEnded(status string, failure *ticket.RunFailure, said string) (Result, error) {
	at := a.now()
	a.rec.EndedAt = &at
	if a.shadowEnds != nil {
		a.shadowEnds(a.rec)
	}
	if failure != nil {
		failure.Reason = clipRunes(strings.TrimSpace(redact(printableLines(failure.Reason), a.secrets)), 4000, "...")
		if a.ctx.Err() != nil {
			failure.Reason = stopped(a.ctx) + ". " + failure.Reason
		}
	}
	a.rec.Status, a.rec.Failure = status, failure
	a.res.Status, a.res.Failure = a.rec.Status, a.rec.Failure
	err := a.shadowWrite()
	switch {
	case err != nil:
		// The code and the hint alone: by its type, the error would refuse a run
		// that has run as one to start again (freesItself).
		told := cli.ValuesOf(err)
		unwritten := fmt.Errorf("shadow run %s of ticket %s ended %s, and its record could not be written (%s); this machine's copy keeps it", a.rec.RunID, a.rec.Ticket, a.rec.Status, told.Message)
		if told.Hint == "" {
			return *a.res, &cli.CodedError{Code: told.Code, Err: unwritten}
		}
		return *a.res, cli.WithHint(told.Code, unwritten, "; ", told.Hint)
	case failure != nil:
		return *a.res, fmt.Errorf("shadow run %s of ticket %s failed at %s: %s", a.rec.RunID, a.rec.Ticket, failure.Stage, failure.Reason)
	case status == ticket.StatusBlocked:
		said = clipRunes(strings.TrimSpace(redact(printableLines(said), a.secrets)), 4000, "...")
		return *a.res, fmt.Errorf("shadow run %s of ticket %s ended blocked: %s. It waits to be continued: `saasy ticket continue-shadow %s`", a.rec.RunID, a.rec.Ticket, said, a.rec.Ticket)
	}
	return *a.res, nil
}

// shadowWrite writes a shadow's record alone, scrubbed of the run's secrets,
// in a records write bounded as any run's (records), and keeps this machine's
// copy whatever became of the write, but for a first one that was refused before
// it took the record up, by a pause or the records' lock say: the record then
// has no version, and a copy with none cannot be read.
func (a *attempt) shadowWrite() error {
	ctx, cancel := a.records()
	defer cancel()
	a.scrub()
	err := a.own.WriteRun(ctx, a.rec)
	if err != nil && a.rec.SchemaVersion == 0 {
		return err
	}
	a.keep("")
	return err
}

// FailShadow records the end of a shadow run whose own process could not
// (FailDead's twin): its record, rec, as this machine keeps it, scrubbed of
// the run's secrets at every keep (shadowKeep), its texts bounded once more
// here as a keep bounds them, so that a copy an older saasy kept whole
// reaches the records no longer than a run's own write; written alone with
// the end the run left there where it ended, and failed at StageRun with
// reason where it had not, ended_at at; the ticket is never touched. It is
// bounded at recordTimeout whatever becomes of ctx, and the record written is
// returned.
func FailShadow(ctx context.Context, svc *ticket.Service, rec *ticket.RunRecord, reason string, at time.Time) (*ticket.RunRecord, error) {
	if !rec.IsShadow() {
		return nil, fmt.Errorf("run %s is no shadow's", rec.RunID)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	ended := *rec
	(&attempt{rec: &ended}).scrub()
	if ended.Status == ticket.StatusInProgress {
		at := at.UTC()
		ended.Status, ended.Failure, ended.EndedAt = ticket.StatusFailed, &ticket.RunFailure{Stage: StageRun, Reason: reason}, &at
	}
	return &ended, svc.As(config.ActorSaasy, rec.RunID).WriteRun(ctx, &ended)
}

// Reading is one usage window of an account as a run's record read it: the
// window, the run whose record holds it, and when it was read, a session's
// end for usage_after, which the record takes there (recordSession), and so
// the run's end, and its start for usage_before.
type Reading struct {
	ticket.UsageWindow
	RunID string
	At    time.Time
}

// readingLife is how long a reading of a window that names no length counts:
// a week, the longest window either vendor names.
const readingLife = 7 * 24 * time.Hour

// Counts reports whether r still counts at now: within its window's length
// (Minutes) since it was taken, a week where the window names none
// (readingLife), so that a reading with no reset, or of a
// window later answers name no more, counts no longer than its window can
// have lasted.
func (r Reading) Counts(now time.Time) bool {
	life := readingLife
	if r.Minutes > 0 {
		life = time.Duration(r.Minutes) * time.Minute
	}
	return now.Before(r.At.Add(life))
}

// resetJitter is how far apart, in seconds, two readings' resets of one window
// may be and still be its one reset: a reset given as seconds from an answer
// (Codex's Reset-After-Seconds) moves by a second from one answer to the next.
const resetJitter = 60

// Usage reads the usage readings of the machine's runs (Account), keeping
// between reads what an ended run's copy holds: a copy that names its run's
// end is the run's last write of
// it (attempt.keep), so it is read once and its readings kept while they count
// (Reading.Counts), and let go of once its run folder is gone; any other copy
// is read at every Account, since its run may write it again. The zero Usage
// of Paths is ready; one goroutine uses it at a time.
type Usage struct {
	Paths config.Paths
	ended map[string]keptUsage
}

// keptUsage is what a run's copy says of its account's usage: the account it
// ran on, by its server and its name, and each window it read before and
// after its session.
type keptUsage struct {
	account  config.AccountKey
	readings []Reading
}

// usageIn is rec's keptUsage, none where it names no account (RecordAccount).
func usageIn(rec *ticket.RunRecord) keptUsage {
	if rec.Account == nil {
		return keptUsage{}
	}
	end := rec.StartedAt
	if rec.EndedAt != nil {
		end = *rec.EndedAt
	}
	got := keptUsage{account: RecordAccount(rec)}
	for _, u := range []struct {
		usage *ticket.RunUsage
		at    time.Time
	}{{rec.UsageBefore, rec.StartedAt}, {rec.UsageAfter, end}} {
		if u.usage == nil {
			continue
		}
		for _, w := range u.usage.Windows {
			got.readings = append(got.readings, Reading{UsageWindow: w, RunID: rec.RunID, At: u.at})
		}
	}
	return got
}

// Account is the newest reading of each of account's usage windows among
// this machine's runs on it, in any project on the machine, by window name,
// each reading counted only
// while it counts at now (Reading.Counts): read from the machine's run
// directories, each its run's copy of its record that no session writes
// (kept), a directory with no record or one that cannot be read passed over;
// none where no run reported its usage. An account is the machine's config's,
// by its server and its name, whichever project's Builder runs on it, so that
// an account of the same name on the other server shares no reading with
// it. A reading is taken at a session's
// end, so the newest is not always the last-started run's, and a record holds
// no time of it but its run's: within one window, between its resets, a share
// only grows, so a window's newest reading is the one with the latest reset,
// a reset within resetJitter of it the same one, and at that reset the
// highest share. A window that no reading gives a reset is read by when its
// readings were taken, the latest, at one time the highest.
func (u *Usage) Account(account config.AccountKey, now time.Time) []Reading {
	entries, err := os.ReadDir(u.Paths.Runs())
	if err != nil {
		return nil
	}
	ended := make(map[string]keptUsage, len(u.ended))
	byName := map[string][]Reading{}
	for _, e := range entries {
		got, done := u.ended[e.Name()]
		if !done {
			rec, err := kept(u.Paths, e.Name())
			if err != nil {
				continue
			}
			got, done = usageIn(rec), rec.EndedAt != nil
		}
		got.readings = slices.DeleteFunc(got.readings, func(r Reading) bool { return !r.Counts(now) })
		if done {
			ended[e.Name()] = got
		}
		if got.account != account {
			continue
		}
		for _, r := range got.readings {
			byName[r.Name] = append(byName[r.Name], r)
		}
	}
	u.ended = ended
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]Reading, 0, len(names))
	for _, name := range names {
		out = append(out, newestReading(byName[name]))
	}
	return out
}

// newestReading is the newest of one window's readings, one at least
// (Usage.Account).
func newestReading(rs []Reading) Reading {
	reset := int64(0)
	for _, r := range rs {
		reset = max(reset, r.ResetsAt)
	}
	best := -1
	for i, r := range rs {
		switch {
		case reset > 0 && r.ResetsAt < reset-resetJitter:
			// An earlier window's reading, or one that names no reset.
			continue
		case best < 0:
		case reset > 0 && r.Used <= rs[best].Used:
			continue
		case reset == 0 && (r.At.Before(rs[best].At) || r.At.Equal(rs[best].At) && r.Used <= rs[best].Used):
			continue
		}
		best = i
	}
	return rs[best]
}
