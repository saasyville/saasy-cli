package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// Shadow runs ticket ref's shadow as Builder name, the Builder its shadow
// mark names: another Builder's quiet copy
// of the ticket's real run, to score it for the next tier. It runs as its own
// Builder, under that Builder's run lock, in its clone folder, on its account,
// and takes nothing of the ticket: no claim, no status move, no comment, no
// pull request, and no look at the one-real-run rule, since it runs beside the
// real run by design. The real run it shadows (ticket.ShadowedRun) gives it its
// base, its limits, its level, and its tags; the ticket is gated by that run's
// tier, so its own entry need only take work, and no below_tier is written.
// Its clone is made under the repository's checkout lock at that base, held to
// be in main's history (vcs.BuilderRepo.ShadowAt); its bridge keeps what it
// would file in its record (bridge.Broker.Shadow); its gate is a real run's,
// and a pass pushes shadow/<builder>/<ticket>, once. Its record, attempt
// shadow and shadow_of the real run, stands in_progress while it runs and ends
// done once the gate passed and the branch was pushed, blocked where the
// session declared it could not go on, and failed otherwise; a shadow done
// leaves, as its last act, a copy of its verified commit for its grade
// (shadowCopy), and one failed or blocked none. One attempt and
// no round: a try a real run's table would send again is tried again by the
// daemon, counted from the shadow's own records (ShadowTries).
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
	entry, err := svc.Get(ref)
	if err != nil {
		return res, err
	}
	t := entry.Ticket
	res.Ticket = t.ID
	refuse := func(format string, args ...any) (Result, error) {
		return res, fmt.Errorf("no shadow of ticket %s was started: %s", t.ID, fmt.Sprintf(format, args...))
	}
	switch {
	case entry.Conflict:
		return res, &ticket.ErrConflict{ID: t.ID}
	case t.Shadow != name:
		return refuse("it is marked to be shadowed by %q, not by %s", t.Shadow, name)
	}
	// The ticket's preflight, its real run's tier and its shadow's mark among
	// it (ShadowRule).
	studio, err := ClaimStudio(ctx, d.Paths, studioRemote(d.Config, d.Project), ch)
	if err != nil {
		return res, err
	}
	rows, problems := studio.CheckTicket(t)
	if len(problems) > 0 {
		return res, &PreflightError{Ticket: t.ID, Problems: problems}
	}
	shadowed := ticket.ShadowedRun(svc.Store.RunsOf(t.ID))
	if shadowed == nil {
		return refuse("no real run of it has claimed it yet, and a shadow starts from the base the real run's claim records")
	}
	if n, ended := ShadowTries(svc.Store.ShadowsOf(t.ID)); ended != "" || n > ticket.MaxRetries {
		return refuse("it has had its shadow: %d tries, %s; a shadow has one attempt, tried again only where a real run's would be, %d times at most", n, orTried(ended), ticket.MaxRetries)
	}
	builder := ch.Builders[name]
	pause, err := ReadPause(d.Paths, d.Project, name)
	switch {
	case err != nil:
		return res, err
	case pause != nil:
		return refuse("builder %s is paused (%s); `saasy unpause %s` lifts it", name, pause, name)
	}
	place, err := ch.Place(name, "", "")
	if err != nil {
		return refuse("%v", err)
	}
	model, effort, err := runner.Resolve(builder.Harness, builder.Model, builder.Effort, "", "")
	if err != nil {
		return refuse("builder %s: %v", name, err)
	}
	// The real run's limits, read from its record: the comparison is fair only
	// on the same budget.
	limits := config.Limits{}
	if shadowed.Limits != nil {
		limits = *shadowed.Limits
	}
	limits = limits.WithDefaults()
	ctx, copying, stop, cancel, err := shadowBound(ctx, started, t, limits)
	if err != nil {
		return refuse("%v", err)
	}
	defer cancel()
	repoName, err := vcs.RepoName(builder.Remote)
	if err != nil {
		return res, err
	}
	files, err := d.loadFiles(ch.Templates, ch.TicketPrefix, name, builder, repoName, limits)
	if err != nil {
		return res, err
	}
	host, hostRepo, err := d.Host(builder.Remote, hosts, d.Secrets)
	if err != nil {
		return res, fmt.Errorf("builder %s: %w", name, err)
	}
	home := d.Home
	if home == "" {
		if home, err = os.UserHomeDir(); err != nil {
			return res, fmt.Errorf("locating the home directory: %w", err)
		}
	}
	// A subscription account's lock is shared as by any run (shareAccount).
	unshare := func() {}
	if builder.Harness == config.VendorCodex {
		if err := d.codexRun(ctx, name, builder); err != nil {
			return res, err
		}
	} else {
		if unshare, err = d.shareAccount(name, builder); err != nil {
			return res, err
		}
		defer unshare()
		if err := d.claudeLogin(name, builder); err != nil {
			return res, err
		}
	}
	account, server := accountOf(d.Config, builder)
	if launcher, ok := d.Launcher.(interface{ Ready() error }); ok {
		if err := launcher.Ready(); err != nil {
			return res, err
		}
	}
	pinned, err := d.pinned(builder.Harness)
	if err != nil {
		return res, err
	}
	blueprints, err := blueprintsOf(d.Paths, d.Project)
	if err != nil {
		return res, err
	}
	// What the shadow starts from, beside its real run's: the version of the
	// ticket's text it is handed, the studio's
	// commit, and the digest of its ticket's Inputs files, the last two taken
	// again at its end (shadowEnd); one that cannot be told is said, and
	// refuses nothing.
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
	// The studio's exact list for its gate's leak scan, as a real run reads it
	// at its claim: one that cannot be read refuses the shadow here.
	list, err := studio.ScanList(t.ID)
	if err != nil {
		return res, err
	}
	runID, err := newID()
	if err != nil {
		return res, err
	}
	token, err := newToken()
	if err != nil {
		return res, err
	}
	secrets := append(d.Secrets.held(), held{"the run's bridge token", token})
	// The shadow's own Builder's lock: one run of a Builder at a time, a
	// shadow's among them, since each sweeps its Builder's clones.
	release, err := acquireLock(d.Paths, d.Project, name, runID)
	if err != nil {
		return res, err
	}
	defer release()
	repo := vcs.BuilderRepo{
		Builder: name, Remote: builder.Remote, BaseBranch: baseBranch, Prefix: vcs.ShadowPrefix,
		Checkout: d.Paths.Checkout(d.Project, repoName),
		Clone:    d.Paths.RunClone(d.Project, name, runID),
		Origin:   reach(host, hostRepo, func(c codehost.Credential) { secrets = holding(secrets, c) }),
		Waiting:  func(line string) { d.say("run %s: %s", runID, redact(line, secrets)) },
	}
	repo.Spare = unpushed(d.Paths, func(run, branch string) (vcs.Tips, error) {
		return asked(ctx, func(ctx context.Context) (vcs.Tips, error) { return repo.TipsOf(ctx, run, branch) })
	})
	runDir, cache := d.Paths.Run(runID), d.Paths.Cache(d.Project)
	builtin := filepath.Join(runDir, builtinSkillsDir)
	refused := func(err error) (Result, error) {
		if ctx.Err() != nil {
			err = fmt.Errorf("%s before it started: %w", stopped(ctx), err)
		}
		_ = os.RemoveAll(builtin)
		_ = os.Remove(runDir)
		return res, fmt.Errorf("no shadow of ticket %s was started: %w", t.ID, err)
	}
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
	unlock, err := acquireCheckoutLock(ctx, d.Paths, d.Project, repoName, runID, func(who string) {
		d.say("run %s: waiting for the daemon's checkout of %s, which another run on this machine is moving (%s)", runID, repoName, who)
	})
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
	instructed := runner.RunSpec{
		Protocol: files.protocol, Clone: repo.Clone, RunDir: runDir, Cache: cache,
		Preset: files.preset, Protected: protected, OutsideTests: builder.OutsideTestPaths, BridgeToken: token, LoginDir: d.loginDir(builder),
		SkillDirs: d.Paths.SkillDirs(builtin, d.Project, config.RoleBuilder), Apple: apple,
	}
	for _, path := range []*string{&instructed.Clone, &instructed.RunDir, &instructed.Cache} {
		if *path, err = policy.Canonical(*path); err != nil {
			return refused(err)
		}
	}
	if launcher, ok := d.Launcher.(runner.Instructor); ok {
		if instructed.SkillList, instructed.RunWrites, err = launcher.Instructed(instructed); err != nil {
			return refused(err)
		}
	}
	if err := runner.CheckInstructions(instructed, instructed.SkillList); err != nil {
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
	d.say("run %s: making the shadow's clone at %s, the base of real run %s", runID, shortCommit(base), shadowed.RunID)
	br, err := repo.ShadowAt(ctx, t.ID, base)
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
		TicketVersion: version, StudioCommit: studioAt, InputsDigest: inputs,
		BuilderPart: ticket.BuilderPart{Builder: name, ShadowOf: shadowed.RunID, Rule: rule.record(), Branch: br.Name, BaseCommit: br.Base, AppleBuildTools: apple.Openings(), Gate: []ticket.GateResult{}},
	}
	listOnto(rec, list)
	a := &attempt{ctx: ctx, own: svc.As(config.ActorSaasy, runID), rec: rec, res: &res, now: now, secrets: secrets, dir: runDir, warn: warn, limit: limits.RunTimeout, stop: stop}
	a.shadowEnds = func(rec *ticket.RunRecord) {
		rec.StudioCommitEnd, rec.InputsDigestEnd = inputsAt(context.WithoutCancel(ctx), "at the shadow's end: ")
	}
	if err := a.shadowWrite(); err != nil {
		if rerr := repo.RemoveClone(); rerr != nil {
			warn("the clone made for the shadow was not removed (%v): remove it by hand", rerr)
		}
		return refused(fmt.Errorf("its record could not be written: %w", err))
	}
	res.RunID, res.Status, res.Branch, res.RunDir, res.Clone = runID, ticket.StatusInProgress, br.Name, runDir, repo.Clone
	if d.Announce != nil {
		d.Announce(runID)
	}
	d.say("run %s: shadow of ticket %s, beside real run %s, on %s", runID, t.ID, shadowed.RunID, br.Name)

	folders, err := bridge.Prepare(runDir)
	if err != nil {
		return a.shadowEnd(StageLaunch, err.Error())
	}
	if err := os.WriteFile(filepath.Join(runDir, riskLevelsFile), files.levels, 0o600); err != nil {
		return a.shadowEnd(StageLaunch, fmt.Sprintf("writing the run's copy of the risk levels: %v", err))
	}
	// The carried input its real run had, where that was a new run after a
	// declared end with nothing committed: its comments those from before the
	// real run started, as the shadow's ticket is shown; the version it is
	// handed, or the ticket's where that could not be told.
	handed := version
	if handed == 0 {
		handed = t.Version
	}
	carried := d.carried(ctx, t, shadowed.StartedAt, handed, func(s string) string { return redact(s, secrets) }, warn)
	places := Places{RiskLevels: string(files.levels), RunID: runID, Carried: carried}
	var readOnly []string
	if blueprints != "" {
		places.Blueprints, readOnly = blueprints, []string{blueprints}
	}
	spec := runner.RunSpec{
		RunID: runID, Ticket: t.ID,
		Root: d.Paths.Root, RunDir: runDir, Clone: repo.Clone, Cache: cache,
		DenyRead: d.Config.DenyRead, Credentials: d.Config.Credentials(d.Paths),
		Prompt: Prompt(t, rows, places), Protocol: files.protocol, RepoFiles: repoFiles,
		Preset: files.preset, ReadOnly: readOnly, Hooks: files.hooks, Budgets: files.budgets,
		SkillDirs: instructed.SkillDirs, SkillList: instructed.SkillList,
		Model: model, Effort: effort,
		AuthorName: AuthorName(name), AuthorEmail: AuthorEmail(name),
		BridgeToken: token, LoginToken: d.Secrets.Login, LoginVar: d.Secrets.LoginVar, LoginDir: d.loginDir(builder), Account: builder.Account,
		BrokerKey: d.Secrets.BrokerKey, BrokerTokens: d.brokerTokens, Limits: runner.LimitsFrom(limits), Protected: protected,
		OutsideTests: builder.OutsideTestPaths, Apple: apple,
	}
	broker := bridge.New(bridge.Run{Project: d.Project, Builder: name, Ticket: t.ID, RunID: runID, Token: token, Living: livingRow(rows)}, folders, svc)
	broker.Caps, broker.Shadow, broker.SeenBefore = bridge.CapsFrom(limits), true, shadowed.StartedAt
	broker.Withheld = func(args []byte) string { return withheld(args, secrets) }
	stopBroker, err := broker.Start(context.WithoutCancel(ctx))
	if err != nil {
		return a.shadowEnd(StageLaunch, fmt.Sprintf("the bridge's broker could not start: %v", err))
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
	// record, as a real run's.
	declared := outcomeOnto(rec, outcome)
	switch {
	case launchErr != nil && session.Duration == 0:
		return a.shadowEnd(StageLaunch, launchErr.Error())
	case declared != "" && outcomeErr == nil:
		// The session declared it could not go on: blocked, its record's own
		// word, nothing collected. A launch's error is said after it, as a real
		// run says it, with what the run adds of the session (launchSaid): the
		// account's folder found holding what Claude Code does not write there
		// among it, whose finding on the record holds the account whatever the
		// shadow's status.
		rec.SessionEnd = ticket.SessionDeclared
		if launchErr != nil {
			_, told := launchEnded(launchErr.Error()+launchSaid(session, secrets), declared)
			return a.shadowEnd("", told)
		}
		return a.shadowEnd("", declared)
	case launchErr != nil || outcomeErr != nil || session.Failed:
		rec.SessionEnd = sessionEnd(ctx, session, declared, outcomeErr)
		why := endedAs(session, secrets)
		if launchErr != nil {
			why, _ = launchEnded(launchErr.Error()+launchSaid(session, secrets), declared)
		} else if outcomeErr != nil {
			why = fmt.Sprintf("the outcome the Builder declared could not be read: %v", outcomeErr)
		}
		return a.shadowEnd(StageSession, why)
	}
	rec.SessionEnd = ticket.SessionSuccess
	walled := a.pastBound()
	salvage, cancelSalvage := a.salvage()
	defer cancelSalvage()
	salvaged := repo
	salvaged.OwnGroup = true
	collected, err := salvaged.Collect(salvage, br)
	if err != nil {
		rec.RefusedCommit = collected.Refused
		return a.shadowEnd(StageCollect, a.said(err))
	}
	rec.VerifiedCommit, rec.Uncommitted = collected.Tip, listed(collected.Uncommitted, secrets)
	if walled || ctx.Err() != nil {
		return a.shadowEnd(StageGate, a.boundPassed())
	}
	d.say("run %s: the gate is judging the shadow's %s", runID, shortCommit(collected.Tip))
	report, err := d.Gate.Run(ctx, gate.Spec{
		RunID: runID, Root: d.Paths.Root, RunDir: runDir,
		Repo: repo, Collected: collected,
		Cache: cache, DenyRead: d.Config.DenyRead, Preset: files.preset, Credentials: d.Config.Credentials(d.Paths), Apple: apple,
		AuthorName: AuthorName(name), AuthorEmail: AuthorEmail(name),
		Limits: gate.LimitsFrom(limits), Allowance: t.TestAllowance,
		TestsForExistingCode: t.TestsForExistingCode, Contract: gate.ContractFrom(builder),
		ContractAllowance: t.ContractAllowance, OutsideTests: builder.OutsideTestPaths,
		TicketPrefix: ch.TicketPrefix, PrivateWords: ch.PrivateWords, OldIDForms: ch.OldIDForms, ScanList: list,
		Progress: d.gateSays(),
	})
	rec.Gate, rec.GateNotes, rec.DiffLines, rec.BehaviourLines = report.Records(), report.Notes, report.DiffLines, report.BehaviourLines
	switch {
	case err != nil:
		return a.shadowEnd(StageGate, err.Error())
	case !report.Passed:
		return a.shadowEnd(StageGate, describeGate(report))
	case a.pastBound():
		return a.shadowEnd(StageGate, a.boundPassed())
	}
	// A pass is pushed once, by the App, as shadow/<builder>/<ticket>; never a
	// pull request.
	hits, err := scanBranch(salvage, gitPush{salvaged}, collected, a.secrets)
	switch {
	case err != nil:
		return a.shadowEnd(StageScan, unsearched(salvage, err, collected.Tip))
	case len(hits) > 0:
		return a.shadowEnd(StageScan, "the branch is not pushed: "+describeHits(hits)+". Treat the secret as leaked to the session's files: make a new one")
	}
	pushCred, err := host.Credential(salvage, hostRepo)
	if err != nil {
		return a.shadowEnd(StagePush, err.Error())
	}
	a.secrets = holding(a.secrets, pushCred)
	d.say("run %s: the gate passed; pushing %s", runID, br.Name)
	if err := (gitPush{salvaged}).pushVia(salvage, at(host, hostRepo, pushCred), collected); err != nil {
		return a.shadowEnd(StagePush, err.Error())
	}
	rec.Pushed = true
	// The pull request the shadow would have opened, composed as a real run's
	// is (judge), before its clone is gone: the body hides the clone by the
	// path its files really have too.
	ran := model
	if session.Model != "" {
		ran = session.Model
	}
	summary, unread := shadowSummary(runDir, rec.Filings)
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
	// it or this machine's copy alone kept it: a shadow's branch is pushed
	// once, so a shadow that died during a copy made before would be failed
	// and refused at its push on every try, where now it loses its copy
	// alone.
	_, err = a.shadowEnd("", "")
	d.shadowCopy(copying, a, repo, collected, title, body)
	return res, err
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

// shadowEnd ends a shadow run: failed at stage, with reason,
// where stage is set; else blocked where its session declared it could not go
// on, and done, its gate passed and its branch pushed. Its record is written
// alone, the ticket never touched, and this machine's copy kept with it.
func (a *attempt) shadowEnd(stage, reason string) (Result, error) {
	at := a.now()
	a.rec.EndedAt = &at
	if a.shadowEnds != nil {
		a.shadowEnds(a.rec)
	}
	reason = clipRunes(strings.TrimSpace(redact(printableLines(reason), a.secrets)), 4000, "...")
	switch {
	case stage != "":
		if a.ctx.Err() != nil {
			reason = stopped(a.ctx) + ". " + reason
		}
		a.rec.Status, a.rec.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: stage, Reason: reason, Cause: a.taken().cause}
	case a.rec.SessionEnd == ticket.SessionDeclared:
		a.rec.Status = ticket.StatusBlocked
	default:
		a.rec.Status = ticket.StatusDone
	}
	a.res.Status, a.res.Failure = a.rec.Status, a.rec.Failure
	err := a.shadowWrite()
	switch {
	case err != nil:
		return *a.res, fmt.Errorf("shadow run %s of ticket %s ended %s, and its record could not be written (%v); this machine's copy keeps it", a.rec.RunID, a.rec.Ticket, a.rec.Status, err)
	case stage != "":
		return *a.res, fmt.Errorf("shadow run %s of ticket %s failed at %s: %s", a.rec.RunID, a.rec.Ticket, stage, reason)
	case a.rec.Status == ticket.StatusBlocked:
		return *a.res, fmt.Errorf("shadow run %s of ticket %s ended blocked: %s", a.rec.RunID, a.rec.Ticket, reason)
	}
	return *a.res, nil
}

// shadowWrite writes a shadow's record alone, scrubbed of the run's secrets,
// in a records write bounded as any run's (records), and keeps this machine's
// copy whatever became of the write.
func (a *attempt) shadowWrite() error {
	ctx, cancel := a.records()
	defer cancel()
	a.scrub()
	err := a.own.WriteRun(ctx, a.rec)
	a.keep("")
	return err
}

// FailShadow records the end of a shadow run whose own process could not
// (FailDead's twin): its record, rec, as this machine keeps it,
// written alone with the end the run left there where it ended, and failed at
// StageRun with reason where it had not, ended_at at; the ticket is never
// touched. It is bounded at recordTimeout whatever becomes of ctx, and the
// record written is returned.
func FailShadow(ctx context.Context, svc *ticket.Service, rec *ticket.RunRecord, reason string, at time.Time) (*ticket.RunRecord, error) {
	if !rec.IsShadow() {
		return nil, fmt.Errorf("run %s is no shadow's", rec.RunID)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	ended := *rec
	if ended.Status == ticket.StatusInProgress {
		at := at.UTC()
		ended.Status, ended.Failure, ended.EndedAt = ticket.StatusFailed, &ticket.RunFailure{Stage: StageRun, Reason: reason}, &at
	}
	return &ended, svc.As(config.ActorSaasy, rec.RunID).WriteRun(ctx, &ended)
}

// ShadowTries is what a ticket's shadow records, shadows, say of its tries:
// how many there were, and the status of one that is its result or is still
// going, "" while every one is to be tried again (ShadowAgain), up to the
// count a real run's is. The daemon and the run command read it alike.
func ShadowTries(shadows []*ticket.RunRecord) (n int, ended string) {
	for _, r := range shadows {
		n++
		if !ShadowAgain(r) {
			ended = r.Status
		}
	}
	return n, ended
}

// ShadowAgain reports whether a shadow's try is tried again, as a whole
// shadow: a failed record a real run's table (Judge) sends again or to a
// gate-again, the launch's own failure, a stop or a restart, the run's
// process gone, the vendor's failure as the table reads it, and the gate's
// own error among them, none of which says anything of the candidate. A try
// the table leaves waiting, the work's own failure, a declaration, a cap, a
// time limit, or a failure the server ended that the table reads as the
// work's, is the shadow's result.
func ShadowAgain(r *ticket.RunRecord) bool {
	if r.Status != ticket.StatusFailed || r.Failure == nil {
		return false
	}
	v := Judge(r).Verdict
	return v == VerdictAgain || v == VerdictGateAgain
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

func orTried(ended string) string {
	if ended == "" {
		return "each judged to go again by a real run's table"
	}
	return "one stands " + ended
}
