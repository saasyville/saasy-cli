package run

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/scan"
	"github.com/saasyville/saasy-cli/internal/skill"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The stages a run can fail at, as its record names them.
const (
	StageLaunch  = "launch"
	StageSession = "session"
	StageCollect = "collect"
	StageGate    = "gate"
	StageScan    = "secret-scan"
	StagePush    = "push"
	StagePR      = "pull-request"
	// StageRun is the stage of a run whose own process did not record its
	// end, which the daemon records in its place (FailDead).
	StageRun = "run"
	// StageReview is the stage of a run whose pull request was closed without
	// merging, which the daemon's poll records, named once in package ticket.
	StageReview = ticket.StageReview
)

// baseBranch is the branch every ticket starts from and every pull request
// targets in v1.
const baseBranch = "main"

// riskLevelsFile is the risk levels a Builder rates its files by, as a
// template and as the run directory's copy of it. A session reads neither:
// the text is in its launch prompt.
const riskLevelsFile = templates.RiskLevelsFile

// builtinSkillsDir is the folder of the run directory the built-in skills
// are written into for the session.
const builtinSkillsDir = "skills"

// writeSkills writes the built-in skills into a run directory: a test puts a
// failing write in its place.
var writeSkills = templates.WriteSkills

// recordTimeout bounds one write of the run's to the records repo. An
// interrupt does not cut the write short, so this is what keeps it from
// hanging the exit. It is longer than the wait for the records lock and one
// sync of the repo together, so a write that had to wait still has its time.
// A variable, so a test can shorten it.
var recordTimeout = 5 * time.Minute

// pullRequestFile is the run directory's copy of the pull request's title and
// body, written before the request is sent.
const pullRequestFile = "pull-request.md"

// maxDenials bounds the refused calls a run record lists.
const maxDenials = 500

// Gater is the gate as the run command uses it; *gate.Gate is it.
type Gater interface {
	Run(ctx context.Context, spec gate.Spec) (gate.Report, error)
}

// Driver takes one ticket from ready to an open pull request: the
// wiring of the git adapter, the session launcher, the bridge's broker, the
// gate, and the code host, with the ticket moved through its states and the
// run's record written at each. GateAgain takes a verified commit the rest
// of the way with the same wiring, through the secret scan, the push, the
// gate, and the pull request, with no session: the commit of the ticket's
// last run on this machine, when that run failed at the gate, the push, or
// the pull request, or at collect after verifying it, or was killed while
// verifying, whether its ticket is still at verifying or has been failed
// since. In an unattended run its move of the ticket to verifying, from
// failed or from verifying, is the claim, pushed as Run's claim is.
//
// Two kinds of ending are kept apart. Until the ticket is claimed,
// anything that stops the run is a refusal: nothing is recorded, the ticket
// stays ready, and the run can simply be started again. That covers the
// ticket and its spec (preflight), a paused Builder, limits whose run_timeout
// is not above timeout and check_timeout together (bound), a second run of
// the same Builder, another Builder's real run on its repository (realRunOn),
// the repository's checkout held by another run past the wait
// (acquireCheckoutLock), a base branch that cannot be fetched, gate settings
// the gate could not use, a prefetch that fails, and a claim that cannot be
// written, an unattended claim whose push did not land among them: none is
// the ticket's own failure, and none has cost anything. From the claim on, a
// run ends in_review or failed, with the stage and the reason in its record
// and a comment on the ticket; blocked when its session ended on the work's
// own account with its commits pushed; or, for a round whose
// session the machine cut short (the vendor, an interrupt) with nothing
// committed, back at the status its claim took the ticket from. A run at a
// round that waits for the Chief's approval, or at the limit on the runs of
// its round, writes blocked in place of its claim and starts nothing, and so
// does a round at ready after the machine's own return whose pull request a
// person settled during the session the machine ended, writing in_review
// (settleAtClaim): those writes are the three a run records before any claim.
type Driver struct {
	Paths   config.Paths
	Config  *config.Config
	Project string
	// Charter is the project's charter at the one commit the command opened:
	// the Builders, the ticket prefix, and, through Service, the
	// names a session may address are all that commit's, from preflight to
	// the pull request.
	Charter *charter.Charter
	// Service is the project's ticket service as the command opened it. The
	// run writes through copies of it: its own as saasy, the broker's as the
	// Builder.
	Service *ticket.Service
	Secrets Secrets
	// Credentials is the machine's credentials folder, its key open where
	// the daemon handed it on the run's pipe or a sealed secret had its
	// passphrase asked: what a sealed store the run reads is opened
	// with.
	Credentials credentials.Folder

	// Launcher starts the session; Gate judges the branch. A Codex Builder's
	// run replaces Launcher with Codex, the pinned Codex's launcher, which
	// hands the account's key, or on a subscription account its sign-in
	// (brokerTokens), to the run's broker (codexRun).
	Launcher     runner.Runner
	Gate         Gater
	Codex        runner.Runner
	brokerTokens runner.AccountTokens
	// Host finds the code host of a Builder's remote in the machine's hosts
	// table and the repository there, and makes it with the secret the
	// host's mode needs (CodeHost).
	Host func(remote string, hosts map[string]config.Host, secrets Secrets) (codehost.Host, codehost.Repo, error)
	// Versions names the tools the run uses and their versions, for the
	// record.
	Versions func(ctx context.Context) map[string]string
	// Pin is the machine's pin, the tools the Launcher and the Gate
	// were set to start, and VerifyPin checks each pinned file against it
	// before a run claims anything. A Driver with no Pin checks nothing: the
	// command refuses to make one for a real run.
	Pin       *config.Pin
	VerifyPin func(config.Pin) error
	// Home is the user's home directory, a preset's {home}; os.UserHomeDir
	// when empty.
	Home string
	// Say reports progress and Warn what the Chief should know that stops
	// nothing. Either may be nil.
	Say  func(format string, args ...any)
	Warn func(format string, args ...any)
	// Quiet leaves out the lines about what the session and the gate are
	// doing; the stages are still said.
	Quiet bool
	// Unattended marks a run the daemon started:
	// its claim is a claim once its push has landed, and a push that does
	// not land undoes the claim and refuses the run; a gate-again's claim is
	// its move of the failed ticket to verifying; and its record
	// says unattended from the claim on, which a daemon started after one
	// that was killed adopts it by, in its recovery after a restart.
	// Announce, when set, is called with the run's ID the moment the ticket
	// is claimed: the line the daemon reads the run's ID from on the run's
	// standard output, before the result the command prints there.
	Unattended bool
	Announce   func(runID string)
	// PickedFor is the Builder the daemon picked the ticket for (PickedForFlag),
	// whose account, holds, secret, and time bound it weighed and whose end it
	// judges: Run and GateAgain refuse a ticket that is another's as they read
	// it, before anything is written (pickedFor). "" for a run started by
	// hand, which is the ticket's Builder's, whoever that is.
	PickedFor string
	// Started is when the command started, which the run's bound is counted
	// from; the moment Run or GateAgain is called when zero.
	Started time.Time

	// now and newID are replaced by tests, and so is continueAt, the second
	// of a round's two calls (vcs.BuilderRepo.ContinueAt when nil), so that a
	// test can play an error that comes with the clone made.
	now        func() time.Time
	newID      func() (string, error)
	continueAt func(ctx context.Context, repo vcs.BuilderRepo, round vcs.Branch) (vcs.Branch, error)
	// appleTools resolves the user's temp folder for a Builder with Apple's
	// build tools on; policy.ResolveAppleTools when nil.
	appleTools func() (policy.AppleTools, error)
	// atPoint is called at each place a run of a shadow names (shadowPoint),
	// with its attempt, so that a test stops there by the place and not by a
	// line it says; nil, as the command leaves it, does nothing.
	atPoint func(shadowPoint, *attempt)
}

// appleBuildTools is what a run of builder opens for Apple's build tools,
// resolved before its claim, with TemporaryItems made in the user's temp
// folder where nothing stands there (policy.AppleTools.MakeTemporaryItems),
// either of which refuses the run where it cannot be, and said as a warning;
// nothing, and nothing made, for a Builder whose charter leaves them off. A
// run, a gate-again, and a shadow each call it.
func (d *Driver) appleBuildTools(builder config.Builder, warn func(string, ...any)) (policy.AppleTools, error) {
	if !builder.AppleBuildTools {
		return policy.AppleTools{}, nil
	}
	resolve := d.appleTools
	if resolve == nil {
		resolve = policy.ResolveAppleTools
	}
	apple, err := resolve()
	if err != nil {
		return policy.AppleTools{}, err
	}
	if err := apple.MakeTemporaryItems(); err != nil {
		return policy.AppleTools{}, err
	}
	warn("%s", apple.Warning())
	return apple, nil
}

// Result is how a run ended.
type Result struct {
	RunID   string `json:"run_id,omitempty"`
	Ticket  string `json:"ticket"`
	Builder string `json:"builder,omitempty"`
	// Continues is the run whose verified commit this run judged again, for a
	// run started with --gate-again (GateAgain), the session and its cost
	// being that run's; and for a round, Attempt round, the run whose branch it
	// continued at ContinuedCommit, with a session of its own.
	Continues string `json:"continues,omitempty"`
	// Attempt is what the run was to its ticket, as its record says it
	// (ticket.RunRecord.Attempt), which tells a round from a new run; GateAgain
	// is true for a run that judged another's commit again.
	Attempt   string `json:"attempt,omitempty"`
	GateAgain bool   `json:"gate_again,omitempty"`
	// Round is the ticket's round the run's claim named, or the write in its
	// place, as its record says it, and ContinuedCommit the commit a round
	// continued the branch at.
	Round           int    `json:"round,omitempty"`
	ContinuedCommit string `json:"continued_commit,omitempty"`
	// Waits is true for the write a run made in place of its claim at a
	// round that waits for the Chief's approval, which started no session;
	// AtLimit for the one at the limit on the runs of the ticket's round;
	// Settled for the one on a pull request settled on the host, which
	// started none either; Held, for a shadow's write in place of a run that
	// started nothing, why, as its record says it.
	Waits   bool               `json:"waits_for_approval,omitempty"`
	AtLimit bool               `json:"at_limit,omitempty"`
	Settled bool               `json:"settled,omitempty"`
	Held    *ticket.ShadowHeld `json:"held,omitempty"`
	// Status is the ticket's status when the run ended: in_review, blocked,
	// or failed, or for a round whose session the machine cut short with
	// nothing committed the status its claim took the ticket from. It is
	// empty for a run that was refused before it claimed anything.
	Status  string             `json:"status,omitempty"`
	Failure *ticket.RunFailure `json:"failure,omitempty"`
	PRURL   string             `json:"pr_url,omitempty"`
	Branch  string             `json:"branch,omitempty"`
	// RunDir holds the run's files on this machine; Clone is the Builder's
	// clone, kept after a failed run until that Builder's next run starts,
	// and CloneNote what saasy says beside a clone it keeps (vcs.KeptNotice),
	// set as the result is said.
	RunDir    string   `json:"run_dir,omitempty"`
	Clone     string   `json:"clone,omitempty"`
	CloneNote string   `json:"clone_note,omitempty"`
	CostUSD   float64  `json:"cost_usd"`
	Turns     int      `json:"turns"`
	Denials   int      `json:"denials"`
	Warnings  []string `json:"warnings"`
	// CostEquivalent says CostUSD is an API-rate equivalent on the account's
	// plan and never money (ticket.RunRecord.CostEquivalent).
	CostEquivalent bool `json:"cost_equivalent,omitempty"`
}

// PreflightError is the refusal of a ticket that did not pass preflight.
type PreflightError struct {
	Ticket   string
	Problems []Problem
}

func (e *PreflightError) Error() string {
	lines := make([]string, 0, len(e.Problems))
	for _, p := range e.Problems {
		lines = append(lines, "  "+printable(p.String()))
	}
	return fmt.Sprintf("ticket %s does not pass preflight, so nothing was claimed (%d problem(s)):\n%s", e.Ticket, len(e.Problems), strings.Join(lines, "\n"))
}

// charter is the charter the Driver was given. A run is not started without
// one: what a Builder is and may do would be nobody's word.
func (d *Driver) charter() (*charter.Charter, error) {
	if d.Charter == nil {
		return nil, errors.New("the run was given no charter; the command opens the project's charter before it makes a Driver")
	}
	if d.Charter.Project != d.Project {
		return nil, fmt.Errorf("the run is of project %s and was given the charter of project %s", d.Project, d.Charter.Project)
	}
	return d.Charter, nil
}

// pickedFor refuses a run the daemon started for one Builder (PickedFor)
// where ticket t, as the run reads it, is addressed to another: a person
// readdressed it between the daemon's pick and that read, and a run of the
// other Builder would go past what the daemon weighs of a Builder before it
// starts one. Asked before anything is written, so that the ticket stands as
// it was for the daemon's next tick, which reads whose it is now.
func (d *Driver) pickedFor(t *ticket.Ticket) error {
	if d.PickedFor == "" || t.To == d.PickedFor {
		return nil
	}
	return fmt.Errorf("ticket %s is addressed to builder %s, and the daemon started this run for builder %s, whom it was addressed to until just now: nothing is written, and the daemon judges the ticket afresh, for builder %s, at its next tick", t.ID, printable(t.To), printable(d.PickedFor), printable(t.To))
}

func (d *Driver) say(format string, args ...any) {
	if d.Say != nil {
		d.Say(format, args...)
	}
}

// Run takes the ticket named by ref through one run. The error is non-nil
// for a run that was refused and for one that failed; Result.Status tells
// the two apart.
func (d *Driver) Run(ctx context.Context, ref string) (Result, error) {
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

	// Refusals: nothing is written to the records until the claim.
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
	if entry.Conflict {
		return res, &ticket.ErrConflict{ID: t.ID}
	}
	if err := d.pickedFor(t); err != nil {
		return res, err
	}
	// The ticket's override held to the roster, as at filing, and its level
	// to its entry's tier.
	studio, err := ClaimStudio(ctx, d.Paths, studioRemote(d.Config, d.Project), ch)
	if err != nil {
		return res, err
	}
	rows, problems := studio.CheckTicket(t)
	if len(problems) > 0 {
		return res, &PreflightError{Ticket: t.ID, Problems: problems}
	}
	tiered, err := tieredAt(ch, t)
	if err != nil {
		return res, fmt.Errorf("ticket %s was not claimed: %w", t.ID, err)
	}
	if err := claimable(svc, t); err != nil {
		return res, err
	}
	builder := ch.Builders[t.To]
	res.Builder = t.To
	pause, err := ReadPause(d.Paths, d.Project, t.To)
	if err != nil {
		return res, err
	}
	if pause != nil {
		return res, fmt.Errorf("builder %s is paused (%s), so ticket %s was not claimed; `saasy unpause %s` lifts it", t.To, pause, t.ID, t.To)
	}
	model, effort, err := runner.Resolve(builder.Harness, builder.Model, builder.Effort, t.Model, t.Effort)
	if err != nil {
		return res, fmt.Errorf("ticket %s, builder %s: %w", t.ID, t.To, err)
	}
	runEntry := ticket.BuilderEntry(builder.Kind, builder.Harness, model, effort)
	limits := t.LimitsOver(builder.Limits)
	if err := pastCaps(t, builder, limits); err != nil {
		return res, fmt.Errorf("ticket %s was not claimed: %w", t.ID, err)
	}
	ctx, cancel, err := bound(ctx, started, t, limits)
	if err != nil {
		return res, fmt.Errorf("ticket %s was not claimed: %w", t.ID, err)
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
		d.say("this run takes from the project's charter, and not from saasy: %s", strings.Join(files.fromCharter, ", "))
	}
	// The rules the session is given, read this once: the count against the
	// cap, the record, and the launch all go by this reading, so that a sync of
	// the studio while the run is set up parts none of them. A run whose
	// project's rules are not known is refused here, before anything of it.
	rules, err := ch.BuilderRules(ctx)
	if err != nil {
		return res, fmt.Errorf("ticket %s was not claimed: %w", t.ID, err)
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
	// A Codex Builder's launcher is Codex's and its key or sign-in its
	// account's (codexRun); a Claude Builder's login its account's
	// (claudeLogin), a subscription account's lock shared first
	// (shareAccount).
	unshare := func() {}
	if builder.Harness == config.VendorCodex {
		if err := d.codexRun(ctx, t.To, builder); err != nil {
			return res, err
		}
	} else {
		if unshare, err = d.shareAccount(t.To, builder); err != nil {
			return res, err
		}
		defer unshare()
		if err := d.claudeLogin(t.To, builder); err != nil {
			return res, err
		}
	}
	account, server := accountOf(d.Config, builder)
	// What the launch needs of the machine: the platform, the vendor CLI, the
	// sandbox runtime. Their absence is known now, not after the claim.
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
	// The studio's commit the run's blueprints are read at, and the digest of
	// its ticket's Inputs files, copied at the claim; one the studio cannot give
	// is said, and refuses nothing.
	studioAt, why := StudioCommit(ctx, d.Paths, d.Config, d.Project)
	if why != "" {
		d.say("%s", why)
	}
	inputsOf := func(t *ticket.Ticket) string {
		digest, why := studio.InputsDigest(t)
		if why != "" {
			d.say("%s", why)
		}
		return digest
	}
	inputs := inputsOf(t)
	// The studio's exact list for the gate's leak scan, from the same folder:
	// one that cannot be read refuses the run here.
	list, err := studio.ScanList(t.ID)
	if err != nil {
		return res, err
	}
	if _, err := vcs.BranchName(t.To, t.ID, t.Title); err != nil {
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
	// What the run holds and must not let out: in the branch, in the pull
	// request's text, or in the records. Every secret it was started with,
	// whether its Builder's host needs it or not.
	secrets := append(d.Secrets.held(), held{"the run's bridge token", token})
	release, err := acquireLock(d.Paths, d.Project, t.To, runID)
	if err != nil {
		return res, err
	}
	defer release()

	// Setup, in the order of what it costs and what it changes: the checks
	// that only read come first, the prefetch after them, and the clone last.
	// Making the clone removes the clones of the Builder's earlier runs and
	// the ticket's verified commit, which a refused run should leave alone.
	repo := vcs.BuilderRepo{
		Builder: t.To, Remote: builder.Remote, BaseBranch: baseBranch,
		Checkout: d.Paths.Checkout(d.Project, repoName),
		Clone:    d.Paths.RunClone(d.Project, t.To, runID),
		Origin:   reach(host, hostRepo, func(c codehost.Credential) { secrets = holding(secrets, c) }),
		Waiting:  func(line string) { d.say("run %s: %s", runID, redact(line, secrets)) },
	}
	repo.Spare = unpushed(d.Paths, func(run, branch string) (vcs.Tips, error) {
		return asked(ctx, func(ctx context.Context) (vcs.Tips, error) { return repo.TipsOf(ctx, run, branch) })
	})
	runDir, cache := d.Paths.Run(runID), d.Paths.Cache(d.Project)
	refuse := func(err error) (Result, error) {
		if ctx.Err() != nil {
			err = fmt.Errorf("%s before it claimed anything: %w", stopped(ctx), err)
		}
		return res, fmt.Errorf("ticket %s was not claimed: %w", t.ID, err)
	}
	// One real run on the repository at a time (realRunOn): another
	// Builder's on it refuses this one before its setup, and again before its
	// claim, below.
	if err := realRunOn(svc, ch, t); err != nil {
		return refuse(err)
	}
	// The code host first: its API is asked who the run is there, whether the
	// credential sees the repository, and whether the rule holds, before a
	// session has cost anything and before the first git call that carries
	// the credential (the checkout's clone or the base's fetch), so that a
	// credential the host refuses is refused in the host's words, not git's.
	cred, rule, login, err := d.askHost(ctx, runID, host, hostRepo, t.To, builder.UnattendedInWeakerMode, warn)
	if err != nil {
		return refuse(err)
	}
	apple, err := d.appleBuildTools(builder, warn)
	if err != nil {
		return refuse(err)
	}
	secrets = holding(secrets, cred)
	// Everything the run holds, as it comes to hold it: the round's input and
	// a refusal of the review it answers are redacted of it.
	redactor := func(s string) string { return redact(s, secrets) }
	// The checkout's lock, from the base's fetch until the clone is made: the
	// checkout is the repository's, shared by its Builders, and its work tree
	// and refs move under each of these steps.
	unlock, err := acquireCheckoutLock(ctx, d.Paths, d.Project, repoName, runID, func(who string) {
		d.say("run %s: waiting for the daemon's checkout of %s, which another run on this machine is moving (%s)", runID, repoName, who)
	})
	if err != nil {
		return refuse(err)
	}
	defer unlock()
	d.say("run %s: fetching %s", runID, baseBranch)
	base, err := repo.Base(ctx)
	if err != nil {
		return refuse(err)
	}
	// The ticket's branch at origin at the commit its latest record says is
	// there is continued; any other branch of the ticket is a person's work,
	// and a ticket with none is a new run.
	on, err := repo.OriginBranches(ctx, t.ID)
	if err != nil {
		return refuse(err)
	}
	var round *branchRound
	if len(on) > 0 || t.Status == ticket.StatusChangesRequested {
		if round, err = d.branchRound(ctx, t, on, builder, limits, host, login, redactor); err != nil {
			return refuse(err)
		}
		if round.untold != "" {
			warn("%s", round.untold)
		}
	}
	own := svc.As(config.ActorSaasy, runID)
	own.Unattended = d.Unattended
	// The one-real-run rule judged again inside the claim, under the records
	// lock, after an unattended claim's pull and on every retry.
	own.Alone = func(t *ticket.Ticket) error { return realRunOn(own, ch, t) }
	// The record of a write in place of the claim, before what it keeps of the
	// round it would have been.
	inPlace := func() ticket.RunRecord {
		rec := ticket.RunRecord{
			RunID: runID, Ticket: t.ID, RunEntry: runEntry, Attempt: ticket.AttemptRound, Unattended: d.Unattended,
			CharterCommit: ch.Commit, StartedAt: now(), Limits: &limits, Account: account, Server: server, BuilderPart: ticket.BuilderPart{Builder: t.To},
		}
		tiered.onto(&rec)
		return rec
	}
	// The write in place of the claim on a pull request a person settled during
	// the session the machine ended, made with no branch fetched and no clone
	// made, before the hold's: such a round has nothing left to answer.
	if round != nil && round.settled != nil {
		a := &attempt{ctx: ctx, own: own, rec: settledRecord(inPlace(), round), res: &res, now: now, secrets: secrets, dir: runDir, warn: warn}
		if err := d.settleAtClaim(a, t, round); err != nil {
			// Its refusal may name a comment's run and a record's, whole.
			return refuse(errors.New(redactor(printable(err.Error()))))
		}
		return res, settledEnded(&res, t.ID, round, redactor)
	}
	// The write in place of the claim at a round that waits for the Chief's
	// approval, a new run's or a round's, made with no branch fetched and no
	// clone made, where the ticket's round is past its Builder's threshold and
	// not approved (Ticket.Unapproved), whatever moved the ticket to where it
	// is claimed; once, here or in answer to a claim the lock refuses there.
	threshold := builder.Threshold()
	holdTried := false
	hold := func() error {
		holdTried = true
		rec := holdRecord(inPlace(), round)
		rec.Attempt = attemptOf(svc, t.ID, round != nil)
		return d.holdForApproval(&attempt{ctx: ctx, own: own, rec: rec, res: &res, now: now, secrets: secrets, dir: runDir, warn: warn}, t, round, threshold)
	}
	if t.Unapproved(threshold) {
		var approved *ticket.ApprovedError
		switch err := hold(); {
		case err == nil:
			return res, heldEnded(&res, t.ID, round)
		case !errors.As(err, &approved):
			return refuse(err)
		}
		// The round was approved since the run read it: the claim is made, on
		// the ticket as it reads now.
		d.say("run %s: %v", runID, approved)
		again, err := d.readAgain(t)
		if err != nil {
			return refuse(err)
		}
		t = again
	}
	// The write in place of the claim at the runs of the ticket's round, a new
	// run's or a round's, after the hold's and in the same way: once, here or
	// in answer to a claim the lock refuses there.
	limitTried := false
	atLimit := func() error {
		limitTried = true
		rec := limitRecord(inPlace(), round)
		rec.Attempt = attemptOf(svc, t.ID, round != nil)
		return d.blockAtLimit(&attempt{ctx: ctx, own: own, rec: rec, res: &res, now: now, secrets: secrets, dir: runDir, warn: warn}, t, round, limits.RunsPerRound)
	}
	if t.RoundRuns >= limits.RunsPerRound {
		var below *ticket.BelowLimitError
		switch err := atLimit(); {
		case err == nil:
			return res, limitEnded(&res, t.ID, round, limits.RunsPerRound)
		case !errors.As(err, &below):
			return refuse(err)
		}
		d.say("run %s: %v", runID, below)
		again, err := d.readAgain(t)
		if err != nil {
			return refuse(err)
		}
		t = again
	}
	// A round's first call fetches the branch, held to the commit, and its
	// base is the one its record names, the base the gate judges it from. A
	// branch another Builder of the repository opened is this run's to fetch,
	// collect, and push by its one name alone.
	checked := base
	var fetched vcs.Branch
	if round != nil {
		repo.TakesOver = takenOver(round.branch, t)
		d.say("%s", continuing(runID, round, t, redactor))
		if fetched, err = repo.FetchRound(ctx, t.ID, round.branch, round.continued.BaseCommit, round.commit); err != nil {
			return refuse(err)
		}
		checked = fetched.Base
	}
	settings, err := checkTesting(ctx, repo, checked)
	if err != nil {
		return refuse(err)
	}
	// The repo's protected tests and its outside's, as the gate will read
	// them: the files the session is refused during the run are the ones the
	// gate would refuse afterwards.
	protected, err := protectedFiles(ctx, repo, checked, settings.Testing, builder.OutsideTestPaths, t.TestAllowance)
	if err != nil {
		return refuse(err)
	}
	protected = closable(protected, protectedBy(settings.File, builder), warn)
	// The built-in skills, from the binary into the run directory, never from
	// a folder a person keeps and could edit, the ticket skill carrying the
	// project's ticket template. The session is handed that folder and the
	// studio's. Written before the claim, so that the skills' list is checked
	// from the skills the launch passes; a refusal takes them away, a write
	// that failed partway among them too.
	builtin := filepath.Join(runDir, builtinSkillsDir)
	unwritten := refuse
	refuse = func(err error) (Result, error) {
		if rerr := os.RemoveAll(builtin); rerr != nil {
			warn("the built-in skills written for the refused run were not removed (%v): remove %s by hand", rerr, builtin)
		}
		_ = os.Remove(runDir) // only if nothing else is in it
		return unwritten(err)
	}
	if err := writeSkills(builtin, files.ticket); err != nil {
		return refuse(fmt.Errorf("writing the run's built-in skills: %w", err))
	}
	// The session's instructions but for the repository's own files: the
	// Builder's instructions, the skills' list, the rules, and the run's bounds,
	// held to their cap before the claim: past it the run is refused, never cut.
	// The skills' list as the launcher writes it is carried to the launch, which
	// passes it.
	instructed, err := d.instructed(runner.RunSpec{
		RunID: runID, Instructions: files.instructions, Rules: given(rules), Clone: repo.Clone, RunDir: runDir, Cache: cache,
		Preset: files.preset, Protected: protected, OutsideTests: builder.OutsideTestPaths, ContractPaths: builder.ContractPaths, BridgeToken: token, LoginDir: d.loginDir(builder),
		SkillDirs: d.Paths.SkillDirs(builtin, d.Project, config.RoleBuilder), Apple: apple,
	}, files, false)
	if err != nil {
		return refuse(err)
	}
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return refuse(fmt.Errorf("making the project's dependency cache: %w", err))
	}
	d.say("run %s: prefetching dependencies", runID)
	if err := runner.Prefetch(ctx, files.preset, policy.Vars{Home: home, Run: runDir, Clone: repo.Clone, Cache: cache}, repo.Checkout); err != nil {
		return refuse(err)
	}
	// The repository's own instruction files, read at the commit the prefetch
	// ran at, origin's base branch as Base fetched it, for a round as for a new
	// run, and not at a round's recorded base, where its branch began: a
	// session is handed them as merged on the base branch now. Read by that
	// commit's ID through the checkout, so that origin moving since changes
	// nothing; none of them refuses the run.
	repoFiles := runner.ReadRepoFiles(ctx, vcs.Repo{Dir: repo.Checkout}, base)
	versions := d.versions(ctx, pinned)
	if err := ctx.Err(); err != nil {
		return refuse(err)
	}
	// A round's input, built from the ticket as the run read it before its
	// claim, before the clone, so that a refusal of its own leaves none.
	var input *Round
	if round != nil {
		if input, err = d.roundInput(ctx, repo, round, t, fetched, redactor); err != nil {
			return refuse(err)
		}
	}
	// A new run's carried input of its ticket's last run, where that ended
	// declared with nothing committed: what a person answered reaches no
	// branch, so it reaches the prompt. A new run counts no round for it.
	var carried *Carried
	if round == nil {
		if carried = d.carried(ctx, t, time.Time{}, t.Version, redactor, warn); carried != nil {
			d.say("run %s: the ticket's last run, %s, ended declared with nothing committed; this new run's prompt carries its end and what people have written since", runID, carried.Last)
		}
	}

	drop := func(err error) (Result, error) {
		if rerr := repo.RemoveClone(); rerr != nil {
			warn("the clone made for the refused run was not removed (%v): remove it by hand, since the sweep of the builder's next run keeps a clone whose run this machine keeps no record of", rerr)
		}
		return refuse(err)
	}
	// The clone, at the commit that was checked and prefetched: no second
	// fetch, so what origin did meanwhile changes nothing about this run. A
	// round's second call can fail with the clone made, which is removed.
	d.say("run %s: making the clone", runID)
	var br vcs.Branch
	if round == nil {
		if br, err = repo.BranchAt(ctx, t.ID, t.Title, base); err != nil {
			return refuse(err)
		}
	} else if br, err = d.continued(ctx, repo, fetched); err != nil {
		return drop(err)
	}
	// The clone is made: the checkout is let go of before the claim, which
	// moves nothing of it.
	unlock()
	// The claim is written whatever becomes of the context, so an interrupt
	// that came while the clone was made is looked for here, the last moment
	// a refusal is still possible; and another Builder's real run on the
	// repository that claimed while this one was set up refuses it.
	if err := ctx.Err(); err != nil {
		return drop(err)
	}
	// A run by hand looks at the records as origin has them now: its claim
	// pulls nothing, where an unattended one's pulls under the lock.
	if !d.Unattended {
		if err := svc.Refresh(ctx); err != nil {
			return drop(err)
		}
	}
	if err := realRunOn(svc, ch, t); err != nil {
		return drop(err)
	}

	// The claim. From here the run ends in_review, blocked, or failed, or, for
	// a round whose session the machine cut short with nothing committed, at
	// the status its claim took the ticket from. An unattended claim that does
	// not land is a refusal still: the service has undone it
	// (ticket.ClaimLostError).
	rec := &ticket.RunRecord{
		RunID: runID, Ticket: t.ID, RunEntry: runEntry, Attempt: attemptOf(svc, t.ID, round != nil),
		Unattended: d.Unattended, CharterCommit: ch.Commit, StartedAt: now(), Limits: &limits,
		Sources: &files.sources, Versions: versions, Account: account, Server: server,
		TicketVersion: t.Version, StudioCommit: studioAt, RulesCommit: rules.Commit, InputsDigest: inputs,
		BuilderPart: ticket.BuilderPart{Builder: t.To, Rule: rule.record(), Branch: br.Name, BaseCommit: br.Base, AppleBuildTools: apple.Openings(), Gate: []ticket.GateResult{}},
	}
	tiered.onto(rec)
	listOnto(rec, list)
	a := &attempt{ctx: ctx, own: own, rec: rec, res: &res, now: now, secrets: secrets, dir: runDir, warn: warn, limit: limits.RunTimeout, stop: stop}
	// A round's claim names the commit it continued in its first write, and a
	// session the machine cut short with nothing committed returns the ticket
	// to where it was, its record keeping the pull request the round kept
	// (branchRound.kept). The claim holds the ticket's rounds, its latest run,
	// and the run that sent it back to what the round and its input were built
	// from, and every claim its round to the approval it needs and the runs of
	// its round to their limit; every claim's record names the ticket's round,
	// which the claim writes under the lock.
	claimRound := func() error {
		rec.Continues, rec.ContinuedCommit = round.continued.RunID, round.commit
		if rec.TicketVersion != t.Version { // the ticket as it was read again, where it moved
			rec.TicketVersion, rec.InputsDigest = t.Version, inputsOf(t)
		}
		a.back, a.pull = t.Status, round.kept()
		capped, earlier, _ := cappedUnder(d.Paths, rec)
		a.onCap = capped != nil && d.passedOver(ctx, repo, earlier, secrets) == ""
		return a.write(func(ctx context.Context, comment string) error {
			_, err := own.ClaimRound(ctx, t.ID, []string{t.Status}, limits, threshold, t.Rounds, t.ReturnedBy, comment, rec)
			return err
		}, roundComment(round))
	}
	var moved *ticket.RoundMovedError
	if round == nil {
		err = a.write(func(ctx context.Context, _ string) error {
			_, err := own.ClaimRun(ctx, t.ID, threshold, limits.RunsPerRound, rec)
			return err
		}, "")
	} else if err = claimRound(); errors.As(err, &moved) {
		// The ticket changed between the read and the claim: it is read once
		// more, and the round and its input built anew on the same clone, the
		// round said as it counts now; a second refusal of any kind is the
		// run's refusal. The context is looked at again before the second
		// claim, as before the first: the claim is written whatever becomes of
		// it.
		d.say("run %s: %s", runID, movedSaid(moved, redactor))
		if err = d.roundAgain(ctx, &t, &round, on, builder, limits, host, login, redactor); err == nil {
			if round.untold != "" {
				warn("%s", round.untold)
			}
			if input, err = d.roundInput(ctx, repo, round, t, fetched, redactor); err == nil {
				d.say("%s", continuing(runID, round, t, redactor))
				if err = ctx.Err(); err == nil {
					err = claimRound()
				}
			}
		}
		if errors.As(err, &moved) {
			err = fmt.Errorf("%s, a second time, so this run starts nothing on it: start it again", movedSaid(moved, redactor))
		}
	}
	var unapproved *ticket.UnapprovedError
	var spent *ticket.AtLimitError
	switch {
	case errors.As(err, &unapproved) && !holdTried:
		// The ticket changed after the run read it: the hold's write answers.
		if rerr := repo.RemoveClone(); rerr != nil {
			warn("the clone made for the claim the approval held was not removed (%v): remove it by hand", rerr)
		}
		if err := hold(); err != nil {
			return refuse(err)
		}
		return res, heldEnded(&res, t.ID, round)
	case errors.As(err, &spent) && !limitTried:
		// And the limit's write, where the runs of the round reached it since.
		if rerr := repo.RemoveClone(); rerr != nil {
			warn("the clone made for the claim the round's runs refused was not removed (%v): remove it by hand", rerr)
		}
		if err := atLimit(); err != nil {
			return refuse(err)
		}
		return res, limitEnded(&res, t.ID, round, limits.RunsPerRound)
	case err != nil:
		return drop(err)
	}
	res.RunID, res.Status, res.Branch, res.RunDir, res.Clone, res.Attempt, res.Round = runID, ticket.StatusClaimed, br.Name, runDir, repo.Clone, rec.Attempt, rec.Round
	if round != nil {
		res.Continues, res.ContinuedCommit = rec.Continues, rec.ContinuedCommit
	}
	if d.Announce != nil {
		d.Announce(runID)
	}
	if round != nil {
		d.say("run %s: ticket %s claimed for round %d, on %s at %s", runID, t.ID, rec.Round, br.Name, shortCommit(br.From))
	} else {
		d.say("run %s: ticket %s claimed, on %s", runID, t.ID, br.Name)
	}

	// The session, with its broker beside it.
	folders, err := bridge.Prepare(runDir)
	if err != nil {
		return a.fail(StageLaunch, err.Error())
	}
	// Which key the session holds, as a hash: a later run that judges this
	// run's commit again must search the branch for this key, and can tell by
	// the hash that it was handed the same one; on a subscription account, of
	// which saasy holds no login, its name and folder's (sessionMark).
	if err := os.WriteFile(filepath.Join(runDir, loginMarkFile), []byte(d.sessionMark(builder)+"\n"), 0o600); err != nil {
		return a.fail(StageLaunch, fmt.Sprintf("writing the run's mark of its login: %v", err))
	}
	// The session gets the risk levels in its prompt; the copy in the run
	// directory is the record of what this run was given.
	if err := os.WriteFile(filepath.Join(runDir, riskLevelsFile), files.levels, 0o600); err != nil {
		return a.fail(StageLaunch, fmt.Sprintf("writing the run's copy of the risk levels: %v", err))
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
		AuthorName: AuthorName(t.To), AuthorEmail: AuthorEmail(t.To),
		BridgeToken: token, LoginToken: d.Secrets.Login, LoginVar: d.Secrets.LoginVar, LoginDir: d.loginDir(builder), Account: builder.Account,
		BrokerKey: d.Secrets.BrokerKey, BrokerTokens: d.brokerTokens,
		Limits:    runner.LimitsFrom(limits),
		Protected: protected, OutsideTests: builder.OutsideTestPaths, ContractPaths: instructed.ContractPaths, Apple: apple,
	}
	broker := bridge.New(bridge.Run{Project: d.Project, Builder: t.To, Ticket: t.ID, RunID: runID, Token: token, Living: livingRow(rows)}, folders, svc)
	broker.Caps = bridge.CapsFrom(limits)
	// What a Builder files is committed and pushed with the records: a call
	// that carries a secret of the run's is refused before anything is
	// written.
	broker.Withheld = func(args []byte) string { return withheld(args, secrets) }
	// The broker's writes are finished whatever happens to the run: a commit
	// cut short by an interrupt would leave the records repo locked.
	stopBroker, err := broker.Start(context.WithoutCancel(ctx))
	if err != nil {
		return a.fail(StageLaunch, fmt.Sprintf("the bridge's broker could not start: %v", err))
	}
	if err := a.move([]string{ticket.StatusClaimed}, ticket.StatusInProgress, ""); err != nil {
		stopBroker()
		return a.fail(StageLaunch, fmt.Sprintf("the ticket could not be moved to in_progress: %v", err))
	}
	res.Status = ticket.StatusInProgress
	d.say("run %s: starting the session (%s, effort %s); its files are in %s", runID, model, effort, runDir)
	stopFollow := d.follow(runDir, runID, repo.Clone, secrets)
	session, launchErr := d.Launcher.Launch(ctx, spec)
	unshare()
	stopFollow()
	stopBroker()

	recordSession(rec, session)
	res.CostUSD, res.CostEquivalent, res.Turns, res.Denials = session.CostUSD, rec.CostEquivalent(), session.Turns, len(session.Denials)
	if session.ModelSubstituted {
		warn("the session ran on %s, not on %s as asked: the vendor replaced the model", session.Model, model)
	}
	if session.Leftover > 0 {
		warn("the session left %d process(es) running when it was over, a server or a helper one of its commands had started; they were stopped", session.Leftover)
	}
	if session.Unswept != "" {
		warn("what the session may have left running was not stopped: %s. Such a process is still inside the session's boundary", printable(session.Unswept))
	}

	// What the Builder declared through the bridge, if anything. It is read
	// whatever the launch says: a session that declared why it could not go
	// on and was then stopped still declared it.
	outcome, outcomeErr := bridge.ReadOutcome(runDir)
	// The level the Builder reported of its pull request, on the record,
	// above its ticket's where it is; none reported, or one that cannot be
	// read, refuses nothing.
	if level, err := bridge.ReadLevel(runDir); err != nil || level != nil && (level.Level < ticket.MinLevel || level.Level > ticket.MaxLevel) {
		warn("the level the Builder reported of its pull request could not be read as one of 1 to 5, and the record holds none (%v)", err)
	} else if level != nil {
		rec.PRLevel, rec.AboveLevel = level.Level, t.Level > 0 && level.Level > t.Level
	}
	// The statements report, on the record as the Builder made it; one that
	// cannot be read refuses nothing either.
	if report, err := bridge.ReadStatements(runDir); err != nil {
		warn("the statements the Builder reported could not be read, and the record holds none (%v)", err)
	} else if report != nil {
		rec.Statements = report.Items
	}
	// The reason on the record as well as in the failure's text: the
	// daemon's judgement asks it first (Judge); a question with it, and the
	// diff's two numbers where the Builder gave them.
	declared := outcomeOnto(rec, outcome)
	if launchErr != nil && session.Duration == 0 {
		// No session ran: the launch's own proofs refused it.
		reason := launchErr.Error()
		if declared != "" {
			reason += ". Before that, " + declared
		}
		return a.fail(StageLaunch, reason)
	}
	ran := model
	if session.Model != "" {
		ran = session.Model
	}
	j := judged{
		ticket: t, builder: builder, repo: repo,
		host: host, hostRepo: hostRepo, preset: files.preset, limits: limits,
		runDir: runDir, cache: cache, home: home,
		session: runID, model: ran, effort: effort,
		turns: session.Turns, costUSD: session.CostUSD, equivalent: rec.CostEquivalent(), denials: len(session.Denials),
		warn: warn, rule: rule, change: changeIDs(t, rows), scanList: list, apple: apple, app: ch.Reviewer,
	}
	if round != nil {
		j.round, j.review = rec.Round, round.review
	}
	// Any end of a session but a success is the session's failure; what it
	// committed is pushed first all the same. The record says
	// what ended it, which the daemon's judgement asks first (Judge).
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
		return d.unfinished(a, j, br, ended, told, ownEnd(ctx, session, declared))
	}
	rec.SessionEnd = ticket.SessionSuccess
	if session.Stopped {
		// The result in hand is the outcome: the work is committed,
		// and Collect and the gate judge it either way, under the run's bound
		// still.
		warn("the session had printed its result when the run stopped it (its time limit, the run's, or an interrupt); the run goes on with what it committed")
	}
	// The wall clock at the session's boundary: past the bound, the
	// run's context is ended with the time limit's cause, as its deadline would
	// have ended it, and the success goes on as that twin does, its commits
	// salvaged below and the run failed at the gate.
	walled := a.pastBound()

	// The collect, the move to verifying, the search, and the push are made
	// under the salvage's context, and their git in a process group of its
	// own, as an unsuccessful session's are (unfinished), its bound a
	// success's: the run's own while nothing stops the run, and five minutes
	// from a stop that came before them or comes during them (salvage), which
	// so does not leave the commits verified and nowhere else. The run's stop
	// is then the gate's failure, its branch at origin (ungated).
	salvage, cancel := a.salvage()
	defer cancel()
	salvaged := repo
	salvaged.OwnGroup = true
	d.say("%s", sessionEndedSaid(runID, session.Turns, session.CostUSD, rec.CostEquivalent(), br.Name))
	collected, err := salvaged.Collect(salvage, br)
	if err != nil {
		rec.RefusedCommit = collected.Refused
		reason := a.said(err)
		if walled {
			reason = a.boundPassed() + ". " + reason
		}
		// A success with nothing committed waits as a first run's does
		// (failBack, by session_end), whatever stop came during its collect:
		// the collect finished, and found nothing to judge.
		if errors.Is(err, vcs.ErrNoCommits) {
			return a.failBack(StageCollect, reason)
		}
		return a.fail(StageCollect, reason)
	}
	j.collected = collected
	if err := a.verifying(salvage, collected); err != nil {
		return a.fail(StageCollect, fmt.Sprintf("the ticket could not be moved to verifying: %v", err))
	}
	filed, summary, err := a.summary(j)
	if err != nil {
		return a.fail(StagePR, err.Error())
	}
	if stage, reason := d.push(salvage, a, &j, gitPush{salvaged}, Title(filed)+"\n"+summary); stage != "" {
		return a.fail(stage, reason)
	}
	if past := walled || a.pastBound(); past || ctx.Err() != nil {
		return d.ungated(a, j, past)
	}
	return d.judge(a, j, filed, summary)
}

// ungated ends a run whose session succeeded and whose context ended, by the
// run's time limit or a stop, between its push and its gate, past saying the
// wall clock found the bound passed (pastBound): failed at the
// gate with its commit at origin, which the pull request open for the branch
// is told no gate judged (unjudged), the stop said in the run's words, and
// its record naming the pull request the round kept (attempt.pull).
func (d *Driver) ungated(a *attempt, j judged, past bool) (Result, error) {
	reason := fmt.Sprintf("Its commit %s was pushed and the gate did not judge it: `saasy run %s --gate-again` judges it and opens its pull request, with no new session", shortCommit(j.collected.Tip), j.ticket.ID)
	if past {
		reason = a.boundPassed() + ". " + reason
	}
	stop := a.taken()
	note := d.unjudged(a, j, "", stop)
	return a.ending(StageGate, reason, endAs{origin: true, note: note, cause: stop.cause, pull: a.pull})
}

// continuing is the line a round says before its first call, and again once
// its ticket was read a second time after its claim moved: the branch, the
// commit, the run it continues, and the ticket t's round, which its claim
// names. The branch and the run's ID are a record's text, said through the
// one-line filter and then the run's redaction.
func continuing(runID string, r *branchRound, t *ticket.Ticket, redact func(string) string) string {
	return fmt.Sprintf("run %s: continuing %s at %s, after run %s: round %d", runID, redact(printable(r.branch)), shortCommit(r.commit), redact(printable(r.continued.RunID)), t.Round())
}

// movedMax bounds what a run says of its round's claim refused as moved, in
// runes.
const movedMax = 600

// movedSaid is what a run says of its round's claim refused as moved
// (ticket.RoundMovedError), whose run IDs, a comment's and a record's text,
// the error keeps whole: made printable, then redacted, then cut, so that no
// cut leaves a part of a secret the redaction would not find.
func movedSaid(moved *ticket.RoundMovedError, redact func(string) string) string {
	return clipRunes(redact(printable(moved.Error())), movedMax, "...")
}

// sessionEnd names what ended a session that ran and did not succeed, for
// the record's session_end: a declaration, then a cap of the work's
// own, then the launcher's own verdict (runner.RunResult.End): a proof of its
// that failed is untrusted, a stop for breaking the run's rules is stopped,
// the session's own time limit is session_time_limit, and the run's context
// is named by its cause, the time limit or an interrupt; an outcome that could
// not be read is untrusted; and the rest is the vendor's, a result the vendor
// marked failed among it. The run's context is asked only where the launcher
// says it ended the session, so a session that ended by itself, or at its own
// time limit, is not named by a stop that came after.
func sessionEnd(ctx context.Context, session runner.RunResult, declared string, outcomeErr error) string {
	switch {
	case declared != "":
		return ticket.SessionDeclared
	case slices.Contains(ownOutcomes, session.Outcome):
		return ticket.SessionCap
	case session.End == runner.EndUntrusted:
		return ticket.SessionUntrusted
	case session.End == runner.EndStopped:
		return ticket.SessionStopped
	case session.End == runner.EndSessionLimit:
		return ticket.SessionOwnTimeLimit
	case session.End == runner.EndCancelled && stopCause(ctx) == ticket.CauseTimeLimit:
		return ticket.SessionTimeLimit
	case session.End == runner.EndCancelled:
		return ticket.SessionInterrupt
	case outcomeErr != nil:
		return ticket.SessionUntrusted
	}
	return ticket.SessionServer
}

// endedAs is what a run says of a session whose result the vendor marked
// failed: its outcome, its exit status, and its last message, made printable,
// then with the run's secrets taken out, then cut, as fail orders them, since
// a character the filter takes out could join the halves of a secret the
// search had passed, and a cut before the search could leave its prefix. A
// session that left no last message, or one of white space alone, as one a
// budget ends mid-turn can, is said to have left none.
func endedAs(session runner.RunResult, secrets []held) string {
	ended := fmt.Sprintf("the session ended as %q with exit status %d", session.Outcome, session.ExitStatus)
	if session.Stopped {
		ended += ", stopped by the run (its time limit, the run's, or an interrupt)"
	}
	last := clipRunes(redact(printableLines(session.Summary), secrets), lastMessageMax, "...")
	if strings.TrimSpace(last) == "" {
		return ended + "; it left no last message"
	}
	return ended + "; its last message: " + last
}

// launchEnded is what a run says of a session that ran and whose launch
// returned an error, said: ended, for its failure, the error and then the
// Builder's declaration made before it, if any; and told, for a blocked
// end's comment (block), the declaration first, since its words start with
// the cause's and block takes those off, then the error after it, so the
// cause is said once.
func launchEnded(said, declared string) (ended, told string) {
	if declared == "" {
		return said, said
	}
	return said + ". Before that, " + declared, declared + ". After that, " + said
}

// launchSaid is what a run adds to the launch error of a session that ran,
// which quotes of what the session wrote only, on a subscription account, the
// names it left in the account's folder, which the run takes its secrets out
// of with the rest of what it says: the session's own end (endedAs), its last
// message among it, when it reached a result; and the end of its standard
// error (stderrTail) when the vendor's CLI ended with none. Each is made
// printable, has the run's secrets taken out, and only then is cut.
func launchSaid(session runner.RunResult, secrets []held) string {
	switch {
	case session.Outcome != "":
		return "; " + endedAs(session, secrets)
	case session.End == runner.EndVendor && session.StderrPath != "":
		if tail := stderrTail(session.StderrPath, secrets); tail != "" {
			return "; its standard error ends: " + tail
		}
	}
	return ""
}

// stderrTail is the end of a session's standard error as a run quotes it,
// without the line saasy inside the boundary leaves: its last lastMessageMax
// runes, read with a margin before them as long as the longest form of a
// secret the run holds, made printable with the secrets taken out before and
// after (redactFlat), and only then cut, so a tail that begins inside a
// secret quotes none of it. A read
// that began inside the file may have begun inside a secret, whose part in
// the read is shorter than the margin, in bytes and so in runes, and no step
// before the cut puts a rune ahead of it: the margin's first runes are left
// out whatever the text's length. A file shorter than the read is
// quoted whole.
func stderrTail(path string, secrets []held) string {
	margin := 0
	for _, nd := range needlesFor(secrets) {
		margin = max(margin, nd.span())
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	read := int64(lastMessageMax*utf8.UTFMax + margin)
	inside := false
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return ""
	} else if info.Size() > read {
		if _, err := f.Seek(-read, io.SeekEnd); err != nil {
			return ""
		}
		inside = true
	}
	raw, err := io.ReadAll(io.LimitReader(f, read))
	if err != nil {
		return ""
	}
	said := []rune(strings.TrimSpace(redactFlat(policy.WithoutSweepLines(string(raw)), printable, secrets)))
	if inside {
		said = said[min(margin, len(said)):]
	}
	switch {
	case len(said) == 0:
		return ""
	case len(said) > lastMessageMax:
		return "..." + string(said[len(said)-lastMessageMax:])
	case inside:
		return "..." + string(said)
	}
	return string(said)
}

// AccountErrors are the names of a cause no new run mends, the login or the
// account, which the Chief sees to; the daemon's judgement waits on each and
// holds dispatch. All but the last are the vendor's: the launcher reports one
// as an error of its own, and it is the vendor's end all the same. The last
// is saasy's own, the launcher's name for a subscription account's folder
// found holding what it must not, before the launch or after the session
// (runner.LoginFolderError), the account's as the others.
var AccountErrors = []string{"authentication_failed", "billing_error", "account_on_hold", "oauth_org_not_allowed", runner.LoginFolderError}

// ownOutcomes are the session's ends at a cap of the work's own.
var ownOutcomes = []string{"error_max_turns", "error_max_budget_usd", "error_max_structured_output_retries"}

// ownEnd says why a session that ran and did not succeed ended on the work's
// own account, or "" for a machine's end, the vendor's errors,
// an interrupt, and a session the launcher could not trust: the work's own
// ends of sessionEnd, a declared outcome, a cap of the work's, the run's time
// limit, the session's own time limit, or a stop for breaking the run's rules,
// as the launcher says them.
func ownEnd(ctx context.Context, session runner.RunResult, declared string) string {
	return ownWords(sessionEnd(ctx, session, declared, nil), session.Outcome)
}

// outcomeOnto writes what the Builder declared through the bridge, outcome,
// onto rec: its reason, a spec-question's question, and the diff's two
// numbers; and says it in the run's words for the session's end, the reason,
// the statement a question is on, then the detail. It is "" for no outcome.
// The record's texts are scrubbed at its write, as the session's others are.
func outcomeOnto(rec *ticket.RunRecord, outcome *bridge.Outcome) string {
	if outcome == nil {
		return ""
	}
	rec.Declared = outcome.Reason
	rec.DiffEstimate, rec.DiffLimitNeeded = max(outcome.DiffEstimate, 0), max(outcome.DiffLimitNeeded, 0)
	declared := "the Builder declared its ticket failed: " + outcome.Reason
	detail := strings.TrimSpace(outcome.Detail)
	if statement := strings.TrimSpace(outcome.Statement); outcome.Reason == bridge.ReasonSpecQuestion && statement != "" && detail != "" {
		rec.Question = &ticket.RunQuestion{Statement: statement, Text: detail}
		declared += " on " + statement
	}
	if detail != "" {
		declared += ": " + detail
	}
	return declared
}

// questionLine is the last line of saasy's comment on a ticket whose run
// stopped on a spec-question, "" after any other end: the statement it is
// on, the question being the end's words above it, and the two ways a person
// answers, then the move to ready that starts the next run with the answer.
func questionLine(rec *ticket.RunRecord) string {
	if rec.Question == nil {
		return ""
	}
	return fmt.Sprintf("\nThe Builder's question on %s waits for a person's answer: a comment on this ticket, or the ticket's spec change changed with the Chief's yes; then `saasy ticket update %s --status ready` starts the next run, which is given the answer.", rec.Question.Statement, rec.Ticket)
}

// ownWords are the words for end, a session_end, when it is the work's own,
// outcome the vendor's, left out where it is ""; "" for any other end.
func ownWords(end, outcome string) string {
	switch end {
	case ticket.SessionDeclared:
		return "the Builder declared its ticket failed"
	case ticket.SessionCap:
		if outcome == "" {
			return "the session reached a cap of its own"
		}
		return "the session reached a cap of its own (" + outcome + ")"
	case ticket.SessionTimeLimit:
		return "the run's time limit passed"
	case ticket.SessionOwnTimeLimit:
		return "the session's own time limit passed"
	case ticket.SessionStopped:
		return "the session was stopped at its own time limit, or for breaking the run's rules"
	}
	return ""
}

// salvageTimeout is how long the collect, the move to verifying, the search,
// and the push of what a session committed (unfinished, and Run's after a
// success) go on together, counted as salvage says: an interrupt or the run's
// time limit is when the work most needs keeping. A variable, so a test can
// shorten it.
var salvageTimeout = 5 * time.Minute

// errSalvageBound is the cause the salvage's context ends with at its bound.
var errSalvageBound = errors.New("the salvage's bound passed")

// salvage is the context the salvage of a session's commits is made under:
// the run's, detached from its end, with a bound of salvageTimeout. After a
// successful session
// (session_end success) the bound counts from the moment the run's context
// ends, or from the call where it had ended already, so a success nothing
// stopped is held to the run's own bound alone. After any
// other end it counts from the call, whatever ended the session and whether
// the run's context is alive: a vendor's error, a declaration, a cap, or the
// session's own time limit leaves it alive, and a salvage that stalls then
// holds the Builder five minutes, not the run's whole bound.
func (a *attempt) salvage() (context.Context, context.CancelFunc) {
	bound := salvageTimeout
	if a.rec.SessionEnd != ticket.SessionSuccess {
		return context.WithTimeoutCause(context.WithoutCancel(a.ctx), bound, errSalvageBound)
	}
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(a.ctx))
	go func() {
		select {
		case <-a.ctx.Done():
		case <-ctx.Done():
			return
		}
		timer := time.NewTimer(bound)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel(errSalvageBound)
		case <-ctx.Done():
		}
	}()
	return ctx, func() { cancel(nil) }
}

// askTimeout bounds each question the sweep asks of an earlier run's clone
// (vcs.BuilderRepo.TipsOf): a clone whose upload-pack does not answer, as one
// a session left a named pipe at its HEAD in, is spared and said within it,
// and the run goes on. A variable, so a test can shorten it.
var askTimeout = 30 * time.Second

// asked is ask, the sweep's question of a clone, under a bound of its own
// made from ctx, the run's, so that a stop still ends it; an answer not had
// within the bound is an error that names it.
func asked(ctx context.Context, ask func(context.Context) (vcs.Tips, error)) (vcs.Tips, error) {
	bounded, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	tips, err := ask(bounded)
	if err != nil && ctx.Err() == nil && bounded.Err() != nil {
		err = fmt.Errorf("it did not answer within %s: %w", askTimeout, err)
	}
	return tips, err
}

// unfinished ends a run whose session ran and did not succeed, ended as
// said: what the session committed beyond the base is collected,
// verified as any branch is, searched, and pushed before the end is written,
// so the work is at origin, the git of it in a process group of its own; then
// the ticket is blocked when own says the work's own account ended the
// session, its comment saying told after the cause, and
// failed at session otherwise. With nothing collected, or a push that did
// not go through, it fails as before; a refusal's tip is recorded
// (refused_commit), and a branch with no commits keeps its list of what was
// left, as a failure at collect keeps it, the cause named as ownWords names
// it; a round with no commits of its own whose session the machine cut short
// returns its ticket to where its claim took it from (failBack). A move to
// verifying that is not written fails at collect with the commit verified, as
// the success path's does, for a gate-again to take up. Once
// pushed, the end is pushedEnd's.
func (d *Driver) unfinished(a *attempt, j judged, br vcs.Branch, ended, told, own string) (Result, error) {
	ctx, cancel := a.salvage()
	defer cancel()
	salvaged := j.repo
	salvaged.OwnGroup = true
	d.say("run %s: the session did not succeed; collecting what it committed on %s", a.rec.RunID, br.Name)
	collected, err := salvaged.Collect(ctx, br)
	if err != nil {
		a.rec.RefusedCommit = collected.Refused
		if errors.Is(err, vcs.ErrNoCommits) {
			why := ended
			if own != "" && !strings.Contains(ended, own) {
				why = own + ": " + ended
			}
			return a.failBack(StageSession, why+". It committed nothing: "+a.said(err))
		}
		return a.fail(StageSession, ended+". Its branch was not collected: "+a.said(err))
	}
	j.collected = collected
	if err := a.verifying(ctx, collected); err != nil {
		return a.fail(StageCollect, "the ticket could not be moved to verifying: "+err.Error()+". The session had ended: "+ended)
	}
	if stage, reason := d.push(ctx, a, &j, gitPush{salvaged}, ""); stage != "" {
		return a.fail(stage, reason+". The session had ended: "+ended)
	}
	return d.pushedEnd(a, j, ended, told, own)
}

// pushedEnd ends a run whose session ran and did not succeed, its commits
// pushed (unfinished): blocked where own says the work's own account ended
// the session, its comment saying told after the cause, and failed at session
// otherwise, ended its reason, the record naming the pull request the round
// kept (attempt.pull). No gate judges the commit, so the pull request open
// for the branch is told so (unjudged), in one line of the run's own built
// from the record's fields (unjudgedWhy), never ended or told, which carry
// the session's last message and a launch error's text: a round's commits are
// on it. The stop's cause
// is taken before the host is asked, so that the ask's latency changes
// nothing of the failure's.
func (d *Driver) pushedEnd(a *attempt, j judged, ended, told, own string) (Result, error) {
	stop := a.taken()
	note := d.unjudged(a, j, unjudgedWhy(a.rec), stop)
	if own == "" {
		return a.ending(StageSession, ended, endAs{origin: true, note: note, cause: stop.cause, pull: a.pull})
	}
	return a.block(own, told, note)
}

// unjudgedWhy is why no gate judged a commit the run pushed after its session
// ended, in one line of the run's own built from rec's fields alone: the
// session's end
// (session_end) with the declaration's kind or the vendor's outcome, as
// ownWords and sessionEnded say them, "" for a session that succeeded. What
// is said on a pull request is rendered on the host under the App's name, so
// it names no path of this machine and holds no text a session wrote; the
// session's last message, the CLI's standard error, and a launch error's text
// stay on the ticket and the record; and the vendor's outcome, which the
// record keeps as the vendor gave it, is said only where it reads as a name
// (outcomeName), and else left out. A question's statement is said where it
// is a statement's ID or a candidate's, a form the bridge held it to, and
// never its text, nor an old spec's heading, which the session wrote.
func unjudgedWhy(rec *ticket.RunRecord) string {
	named := *rec
	if !outcomeName.MatchString(named.Outcome) {
		named.Outcome = ""
	}
	switch {
	case named.SessionEnd == "" || named.SessionEnd == ticket.SessionSuccess:
		return ""
	case named.SessionEnd == ticket.SessionDeclared:
		why := ownWords(named.SessionEnd, named.Outcome) + " (" + named.Declared
		if q := named.Question; q != nil && studioindex.StatementRef(q.Statement) {
			why += " on " + q.Statement
		}
		return why + ")"
	case ownWords(named.SessionEnd, named.Outcome) != "":
		return ownWords(named.SessionEnd, named.Outcome)
	}
	return "the session ended: " + sessionEnded(&named)
}

// outcomeName is the form of a vendor's outcome said on a pull request: a
// name, as the vendor's own are (error_max_turns, error_during_execution).
var outcomeName = regexp.MustCompile(`^[a-z_]{1,40}$`)

// verifying records the branch Collect verified, its commit and what the
// session left uncommitted, and moves the ticket to verifying, in a write
// bounded by ctx, the salvage's, which the collect was made under.
func (a *attempt) verifying(ctx context.Context, c vcs.Collected) error {
	a.rec.VerifiedCommit, a.rec.Uncommitted = c.Tip, listed(c.Uncommitted, a.secrets)
	if err := a.writeIn(ctx, func(ctx context.Context, comment string) error {
		_, err := a.own.Transition(ctx, a.rec.Ticket, []string{ticket.StatusInProgress}, ticket.StatusVerifying, comment, a.rec)
		return err
	}, ""); err != nil {
		return err
	}
	a.res.Status = ticket.StatusVerifying
	return nil
}

// listed are paths as a record keeps them: each one printable line with the
// run's secrets taken out, and then cut, at most ticket.MaxUncommitted, the
// last saying how many more when cut. The secrets go first: a cut before the
// search could leave a secret's prefix.
func listed(paths []string, secrets []held) []string {
	var out []string
	for i, p := range paths {
		if i == ticket.MaxUncommitted-1 && len(paths) > ticket.MaxUncommitted {
			return append(out, fmt.Sprintf("(and %d more)", len(paths)-i))
		}
		shown := clipRunes(redact(strings.Join(strings.Fields(printable(p)), " "), secrets), 200, "...")
		if shown == "" {
			shown = "(a name with nothing printable in it)"
		}
		out = append(out, shown)
	}
	return out
}

// leftUncommitted is the line a run's comment on its ticket ends with when
// the session left paths uncommitted, "" when it left none.
func (a *attempt) leftUncommitted() string { return uncommittedLine(a.rec.Uncommitted) }

// uncommittedLine is leftUncommitted of a record's paths.
func uncommittedLine(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	return "\nLeft uncommitted, and not on the branch: " + strings.Join(paths, ", ")
}

// attemptOf is what a run is to its ticket, copied at the claim: a round
// where it continues the ticket's branch;
// again, a fresh try after a failed run, where the records hold a run of the
// ticket before it, the daemon's retry and a person's return of a failed
// ticket to ready among them; first otherwise.
func attemptOf(svc *ticket.Service, id string, round bool) string {
	switch {
	case round:
		return ticket.AttemptRound
	case len(svc.Store.RunsOf(id)) > 0:
		return ticket.AttemptAgain
	}
	return ticket.AttemptFirst
}

// recordSession copies into the run's record what its session reported:
// how it ended, by the vendor's own fields, which the daemon judges a failed
// run by (Judge); what it cost, and by whose reckoning; its tokens and the
// account's usage before and after; the model that answered, and whether it
// was a swap; Claude Code's version, as its session reported it in its first
// message, over the pin's; what it was refused. A Codex run's version is the
// pin's alone, taken at its claim (pinned): saasy reads none from its session.
func recordSession(rec *ticket.RunRecord, session runner.RunResult) {
	if session.Duration > 0 {
		// A session ran to an end, whatever the end was. Its last message is
		// cut once the secrets are out of it (scrub).
		exit := session.ExitStatus
		rec.ExitStatus, rec.LastMessage = &exit, session.Summary
	}
	rec.SessionID, rec.Outcome, rec.Stopped = session.SessionID, session.Outcome, session.Stopped
	rec.TerminalReason, rec.APIErrorStatus, rec.APIError, rec.APIRetries = session.TerminalReason, session.APIErrorStatus, session.APIError, session.APIRetries
	rec.LoginFolder = session.LoginFolder
	rec.UsageBefore, rec.UsageAfter = usageOf(session.UsageBefore), usageOf(session.UsageAfter)
	if t := session.Tokens; t != nil {
		rec.Tokens = &ticket.RunTokens{Input: t.Input, Cached: t.Cached, CacheWrites: t.CacheWrites, Output: t.Output, Reasoning: t.Reasoning}
	}
	rec.CostUSD, rec.CostFrom, rec.Turns, rec.TranscriptPath = session.CostUSD, session.CostFrom, session.Turns, session.TranscriptPath
	rec.ModelRan, rec.Swapped = session.Model, session.ModelSubstituted
	if session.CLIVersion != "" && rec.Harness != config.VendorCodex {
		if rec.Versions == nil {
			rec.Versions = map[string]string{}
		}
		rec.Versions["claude"] = session.CLIVersion
	}
	in := session.DenialsIn
	if in == "" {
		in = "the session's stream"
	}
	for i, denial := range session.Denials {
		if i == maxDenials {
			rec.Denials = append(rec.Denials, ticket.RunDenial{Tool: fmt.Sprintf("(and %d more, in %s)", len(session.Denials)-maxDenials, in)})
			break
		}
		rec.Denials = append(rec.Denials, ticket.RunDenial{Tool: denial.Tool, Input: denial.Input, Reason: denial.Reason})
	}
	rec.DenialNotes = append([]string(nil), session.DenialNotes...)
}

// usageOf is a session's report of the account's usage as the record holds
// it.
func usageOf(u *runner.Usage) *ticket.RunUsage {
	if u == nil {
		return nil
	}
	out := &ticket.RunUsage{Status: u.Status, Window: u.Window, Windows: []ticket.UsageWindow{}}
	for _, w := range u.Windows {
		out.Windows = append(out.Windows, ticket.UsageWindow{Name: w.Name, Used: w.Used, Minutes: w.Minutes, ResetsAt: w.ResetsAt})
	}
	return out
}

// judged is a verified commit and what taking it from the gate to its pull
// request needs. Two kinds of run get there: one whose session has just
// ended, and one that judges again the commit an earlier run verified.
type judged struct {
	ticket    *ticket.Ticket
	builder   config.Builder
	repo      vcs.BuilderRepo
	collected vcs.Collected
	host      codehost.Host
	hostRepo  codehost.Repo
	preset    policy.Preset
	limits    config.Limits
	// runDir is this run's directory, where the gate works and the pull
	// request's text is kept.
	runDir, cache, home string
	// session is the run whose session made the commit: this run, or the one
	// it continues. The Builder's summary on the ticket carries that run's
	// ID, and the pull request says what that session ran on and used.
	session       string
	model, effort string
	turns         int
	costUSD       float64
	// equivalent says costUSD is an API-rate equivalent on the account's
	// plan and never money (ticket.RunRecord.CostEquivalent).
	equivalent bool
	// denials is how many calls the session was refused, and denialsOrMore
	// says the count is a floor: a record lists a bounded number of them.
	denials       int
	denialsOrMore bool
	warn          func(format string, args ...any)
	// rule is the code host's rule as the run read it before its claim.
	rule ruled
	// atOrigin says origin's branch is at the commit already, as a gate-again
	// found it after a push that went through: it is not pushed again.
	atOrigin bool
	// ended is how the session that made the commit ended, for a gate-again
	// of a run whose session did not succeed (sessionEnded); "" otherwise.
	ended string
	// change are the New and Changed IDs of the ticket's spec change under a
	// living spec's row (changeIDs), which the pull request names where the
	// statements report lacks them.
	change []string
	// round is the ticket's round as a round's claim named it, and review
	// the review it answered, which is requested again of its author. A
	// gate-again and a new run have neither.
	round  int
	review *codehost.Review
	// reask is set for a gate-again of a round its claim took from
	// changes_requested (its session run's claimed_from), which reads the
	// review the ticket's mark names on the kept pull request and requests it
	// again of its author (markedAgain); login is the run's own login on the
	// host, which that review is held to as the round's claim held it.
	reask bool
	login string
	// app is the charter's [reviewer]: a review of the reviewer App's starts a
	// round as the charter and its request vouch for it, and is asked again
	// of no one (askAgain).
	app charter.Reviewer
	// open is the pull request the host answers open for the branch into its
	// base, asked after the push and before the gate (openPull), which the run
	// keeps in place of opening one; nil where none is. After a gate that
	// passed it is the host's answer asked again (pullAgain), or the one the
	// host answers merged or closed at the verified commit (settledFor).
	open *codehost.PullState
	// existing says the gate found the new or changed tests passing on the
	// base and the ticket's tests_for_existing_code made it a note
	// (gate.Report.ExistingCode): the comment at in_review says so, and so
	// does the body of a pull request the run opens, or a comment on one it
	// keeps or settles (sayExisting).
	existing bool
	// scanList is the studio's exact list the run read at its claim, or a
	// gate-again at its own start (Studio.ScanList), which its gate's leak
	// scan is handed.
	scanList scan.List
	// apple is what the run's gate stages open for Apple's build tools, as
	// its session did where it started one, resolved before its claim, and
	// what its comment at in_review and its pull request's body say; the zero
	// value where the Builder's charter leaves them off.
	apple policy.AppleTools
}

// sessionEnded is how the session of rec ended, as a gate-again's pull
// request says it: its session_end, with the Builder's declared reason or
// the vendor's outcome where the record has one; "" for a session that
// succeeded, and for a record from before session_end.
func sessionEnded(rec *ticket.RunRecord) string {
	if rec.SessionEnd == "" || rec.SessionEnd == ticket.SessionSuccess {
		return ""
	}
	switch {
	case rec.Declared != "":
		return rec.SessionEnd + " (" + rec.Declared + ")"
	case rec.Outcome != "":
		return rec.SessionEnd + " (" + rec.Outcome + ")"
	}
	return rec.SessionEnd
}

// summary is the ticket as filed now, whose title the pull request takes, and
// the Builder's summary on it: both are known before the push, and are
// searched with the branch, so that a secret in either pushes nothing.
func (a *attempt) summary(j judged) (*ticket.Ticket, string, error) {
	filed, err := a.own.Store.ReadTicket(j.ticket.ID)
	if err != nil {
		return nil, "", fmt.Errorf("the ticket could not be read back for the pull request's summary: %v", err)
	}
	return filed, BuilderSummary(filed, j.ticket.To, j.session), nil
}

// finish takes a commit a gate-again judges through the search for the run's
// secrets, the push, the gate, and the pull request, in that order: the
// branch is at origin before the gate judges it, and the pull
// request is opened only after a gate that passed (judge). Once the branch
// is at origin, the clone the commit was made in, which the sweep spared
// while it was not (unpushed), is removed: a gate-again releases it whatever
// the gate then says. The ticket is at verifying when it is called.
func (d *Driver) finish(a *attempt, j judged) (Result, error) {
	filed, summary, err := a.summary(j)
	if err != nil {
		return a.fail(StagePR, err.Error())
	}
	if a.pastBound() {
		return a.fail(StagePush, a.boundPassed())
	}
	if stage, reason := d.push(a.ctx, a, &j, gitPush{j.repo}, Title(filed)+"\n"+summary); stage != "" {
		return a.fail(stage, reason)
	}
	if err := j.repo.RemoveClone(); err != nil {
		j.warn("the clone of run %s was not removed (%v), though its commit is at origin now: remove it by hand", j.session, err)
	} else {
		a.res.Clone = ""
	}
	return d.judge(a, j, filed, summary)
}

// judge takes a verified commit at origin through the gate and the pull
// request, whose title and summary are filed's and summary, and moves the
// ticket to in_review. Before the gate the host is asked for the pull request
// open for the branch (openPull), which a gate failure is said on, and the
// gate's own error too (unjudgedOn); after a gate that passed it is asked for
// again by its number (pullAgain), the answer from before the gate being the
// gate failure's alone, and kept or settled as the host now answers it
// (keepPull). Where none was open, the branch's pull requests in any state
// are asked for (settledFor), and one the host answers merged or closed at
// the verified commit is settled as a kept one is; where none such is listed
// and the run had a pull request at its claim (attempt.pull), that one is
// asked for by its number: merged, closed, or into another base at the
// commit the round continued it is settled so too, and else kept or failed
// as a kept one is; only where the run had none is one opened, and the host's
// refusal of a second for the head is answered by the same ask once more.
// The pull request's head, as the
// host answers it, is held to the verified commit, and one the host answers
// open into the base has the commit copied for the reads before the ticket
// moves (forReads). Every end names
// the pull request the run had on the record (pr_url, attempt.pull): the one
// the first ask found open where it found one, else the one the run had at
// its claim, the gate's two ends among them,
// and from OpenPR on the one opened or read back; the gate failure's comment
// goes to the one found open alone.
func (d *Driver) judge(a *attempt, j judged, filed *ticket.Ticket, summary string) (Result, error) {
	ctx, rec, res := a.ctx, a.rec, a.res
	t, repo, collected := j.ticket, j.repo, j.collected
	runID, br := rec.RunID, collected.Branch

	open, err := d.openPull(ctx, a, j)
	notJudged := ". The branch " + br.Name + " is on origin and the gate has not judged it: once the host answers, `saasy run " + t.ID + " --gate-again` judges the same commit again, with no new session"
	switch {
	case errors.Is(err, errPullNotHeld):
		return a.fail(StagePR, err.Error()+". The branch "+br.Name+" is on origin and no pull request was opened or kept: look at the pull request on the code host, and settle the ticket by hand")
	case err != nil && ctx.Err() != nil:
		// The run's stop came during the ask: the pull request open for the
		// branch is told no gate judged the commit, as the success path's stop
		// tells it (ungated), under the ask's own bound.
		stop := a.taken()
		note := d.unjudged(a, j, "", stop)
		return a.ending(StagePR, err.Error()+notJudged, endAs{origin: true, note: note, cause: stop.cause, pull: a.pull})
	case err != nil:
		return a.fail(StagePR, err.Error()+notJudged)
	}
	j.open = open
	if open != nil {
		a.pull = open.URL
	}

	// The gate, on the commit Collect verified. Its leak scan looks for the
	// project's ticket IDs, the charter's private words, the studio's list the
	// run read, and the old numbered forms where the charter sets them.
	var prefix string
	var words []string
	var old bool
	if d.Charter != nil {
		prefix, words, old = d.Charter.TicketPrefix, d.Charter.PrivateWords, d.Charter.OldIDForms
	}
	d.say("run %s: the gate is judging %s", runID, shortCommit(collected.Tip))
	report, err := d.Gate.Run(ctx, gate.Spec{
		RunID: runID, Root: d.Paths.Root, RunDir: j.runDir,
		Repo: repo, Collected: collected,
		Cache: j.cache, DenyRead: d.Config.DenyRead, Preset: j.preset, Credentials: d.Config.Credentials(d.Paths), Apple: j.apple,
		AuthorName: AuthorName(t.To), AuthorEmail: AuthorEmail(t.To),
		Limits: gate.LimitsFrom(j.limits), Allowance: t.TestAllowance,
		TestsForExistingCode: t.TestsForExistingCode,
		Contract:             gate.ContractFrom(j.builder),
		ContractAllowance:    t.ContractAllowance,
		OutsideTests:         j.builder.OutsideTestPaths,
		TicketPrefix:         prefix,
		PrivateWords:         words,
		OldIDForms:           old,
		ScanList:             j.scanList,
		Progress:             d.gateSays(),
	})
	rec.Gate, rec.GateNotes, rec.DiffLines, rec.BehaviourLines = report.Records(), report.Notes, report.DiffLines, report.BehaviourLines
	j.existing = report.ExistingCode
	if err != nil {
		// The gate's own error names this machine's paths: the pull request is
		// told the run's own words alone.
		stop := a.taken()
		note := d.unjudgedOn(a, j, "its gate could not begin", stop)
		return a.ending(StageGate, err.Error(), endAs{origin: true, note: note, cause: stop.cause, pull: a.pull})
	}
	if !report.Passed {
		return d.gateFailed(a, j, describeGate(report), false)
	}
	if a.pastBound() {
		return d.gateFailed(a, j, a.boundPassed(), true)
	}

	change := gate.ContractChange{Producer: t.To, Consumers: j.builder.Consumers, Files: report.ContractFiles, Ticket: t.ID, RunID: runID}
	notKept := ". The branch " + br.Name + " is on origin and no pull request was opened or kept: look at the pull request on the code host, and settle the ticket by hand"
	if j.open != nil {
		again, err := d.pullAgain(a, j, j.open.Number, j.open.URL)
		switch {
		case errors.Is(err, errPullNotHeld):
			return a.fail(StagePR, err.Error()+notKept)
		case err != nil:
			return a.fail(StagePR, err.Error()+". The branch "+br.Name+" is on origin and the gate passed it: once the host answers, `saasy run "+t.ID+" --gate-again` judges the same commit again, with no new session")
		}
		j.open = again
		return d.keepPull(a, j, change)
	}
	notOpened := ". The branch " + br.Name + " is on origin and the gate passed it, and no pull request was opened: once the host answers, `saasy run " + t.ID + " --gate-again` judges the same commit again, with no new session"
	switch settled, err := d.settledFor(a, j); {
	case err != nil:
		return a.fail(StagePR, err.Error()+notOpened)
	case settled != nil:
		j.open = settled
		return d.settledPull(a, j, change)
	}
	// The pull request the run had at its claim, none open now and none of
	// the list at the verified commit: a person merged, closed, or retargeted
	// it during the session, its head left at the commit the round continued.
	if a.pull != "" {
		_, number, _ := codehost.ParsePullURL(a.pull)
		claimed, err := d.pullAgain(a, j, number, a.pull)
		switch {
		case errors.Is(err, errPullNotHeld):
			return a.fail(StagePR, err.Error()+notKept)
		case err != nil:
			return a.fail(StagePR, err.Error()+notOpened)
		}
		j.open = claimed
		if claimed.Head != collected.Tip && claimed.Head == rec.ContinuedCommit && pullSettled(*claimed, printable) != "" {
			return d.settledPull(a, j, change)
		}
		return d.keepPull(a, j, change)
	}
	pr := codehost.PullRequest{
		Repo: j.hostRepo, Head: br.Name, Base: baseBranch, Title: Title(filed),
		Body: Body(Summary{
			Ticket: t.ID, RunID: runID, Session: j.session, Builder: t.To,
			BuilderSummary: summary,
			Gate:           report, Contract: change, Denials: j.denials, DenialsOrMore: j.denialsOrMore,
			Model: j.model, Effort: j.effort, Turns: j.turns, CostUSD: j.costUSD, CostEquivalent: j.equivalent,
			RunDir: j.runDir, Home: j.home, Hidden: hiddenPlaces(repo.Clone, j.runDir, j.home), Weaker: j.rule.weaker, Apple: j.apple.On(),
			Uncommitted: rec.Uncommitted, Ended: j.ended, Level: rec.PRLevel, TicketLevel: rec.Level,
			Statements: rec.Statements, Change: j.change,
		}),
	}
	if hits := scanText(pr.Title+"\n"+pr.Body, a.secrets); len(hits) > 0 {
		return a.fail(StageScan, "the pull request is not opened: "+describeHits(hits)+". Make a new secret")
	}
	// The pull request's text, kept in the run directory before anything is
	// sent: if the code host's answer is lost, the Chief has what was to be
	// opened.
	prFile := filepath.Join(j.runDir, pullRequestFile)
	if err := os.WriteFile(prFile, []byte(pr.Title+"\n\n"+pr.Body), 0o600); err != nil {
		return a.fail(StagePR, fmt.Sprintf("writing the pull request's text to the run directory: %v", err))
	}

	// A credential of this stage's own for the pull request: the push's may
	// have run out over a long gate.
	cred, err := j.host.Credential(ctx, j.hostRepo)
	if err != nil {
		return a.fail(StagePR, err.Error()+". The branch "+br.Name+" is on origin and no pull request was opened: once that is mended, `saasy run "+t.ID+" --gate-again` judges the same commit again and opens it, with no new session")
	}
	a.secrets = holding(a.secrets, cred)
	d.say("run %s: the gate passed; opening the pull request of %s", runID, br.Name)
	opened, err := j.host.OpenPR(ctx, cred, pr)
	var exists *codehost.PullExistsError
	if errors.As(err, &exists) {
		// Another writer opened one for the head after the ask: the same ask
		// once more, and the pull request found kept as one found before.
		found, ferr := d.openPull(ctx, a, j)
		switch {
		case ferr != nil:
			err = fmt.Errorf("%w; asked again, %v", err, ferr)
		case found != nil:
			// Named on the record by any end after it, its head elsewhere among
			// them (keepPull).
			j.open, a.pull = found, found.URL
			return d.keepPull(a, j, change)
		}
	}
	if err != nil {
		// The push went through, and what the code host did with the request
		// is not always known: an answer can be lost after the pull request
		// was made.
		return a.fail(StagePR, err.Error()+". The branch "+br.Name+" is on origin, and a pull request may have been opened all the same: look on the code host first. If one is open, set the ticket with `saasy ticket update "+t.ID+" --status in_review`; a ticket set to in_review by hand is not polled until its run's record names the pull request (pr_url), so set it done or failed by hand once the pull request is settled, or mend the record. If none is, `saasy run "+t.ID+" --gate-again` judges the same commit again and opens it, with no new session; its text is in "+prFile+" (the title is its first line)")
	}
	// The pull request the run has from here, which the failure below names.
	a.pull = opened.URL
	if why := headHeld(opened, codehost.PullOpen, collected.Tip); why != "" {
		// The host has just said the branch is elsewhere: the ticket's comment
		// claims nothing of origin, and the pull request is told, best effort,
		// so that a reader there knows its head is not what the gate judged. A
		// refusal is a warning and changes nothing of the failure.
		note := ""
		if err := j.host.Comment(ctx, j.hostRepo, opened.Number, redact(headMoved(runID, collected.Tip, opened.Head), a.secrets)); err != nil {
			note = redact(printable(fmt.Sprintf("The pull request %s was not told that its head is not the commit the gate judged: %v", opened.URL, err)), a.secrets)
			j.warn("%s", note)
		}
		return a.failSaying(StagePR, why+". The branch "+br.Name+movedOnTheHost, false, note)
	}
	// Kept on this machine before the copy, which may take long: a run that
	// stops during it is not failed as dead with its pull request open, nor
	// its commit opened twice.
	rec.PRURL = opened.URL
	a.keep("")
	copied := d.forReads(a, j, opened.Base, []byte(pr.Title+"\n\n"+pr.Body))
	ended := a.now()
	rec.PRURL, rec.EndedAt = opened.URL, &ended
	comment := "Run " + runID + " opened " + opened.URL + a.atReview(j) + copied
	// The pull request is a new one, so the poll's mark starts again with it.
	if err := a.opened(comment); err != nil {
		// This machine's copy of the record says the pull request is open, so
		// that the commit is not taken up again and opened twice.
		a.keep("")
		res.PRURL = opened.URL
		return *res, fmt.Errorf("the pull request is open at %s, and the ticket could not be moved to in_review: %w; set it with `saasy ticket update %s --status in_review`", opened.URL, err, t.ID)
	}
	res.Status, res.PRURL = ticket.StatusInReview, opened.URL
	return afterPull(a, j, change, opened.URL)
}

// hiddenPlaces are the places on this machine a pull request must not name
// besides the run directory and the home directory, which Summary names
// itself: the Builder's clone, and each of the three by the path its files
// really have, since the gate names its files that way.
func hiddenPlaces(clone, runDir, home string) []Hidden {
	hidden := []Hidden{{clone, "<clone>"}}
	for dir, as := range map[string]string{clone: "<clone>", runDir: "<run>", home: "~"} {
		if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
			hidden = append(hidden, Hidden{real, as})
		}
	}
	return hidden
}

// afterPull is what a run does once its ticket is in_review with the pull
// request at url, opened or kept, which neither undoes: the notes to the
// consumers of the Builder's contract, and the clone removed.
func afterPull(a *attempt, j judged, change gate.ContractChange, url string) (Result, error) {
	change.PR = url
	notes, cancel := a.records()
	if _, err := change.Notify(notes, a.own); err != nil {
		j.warn("a note to a consumer of %s's contract was not filed: %v", j.ticket.To, err)
	}
	cancel()
	if err := j.repo.RemoveClone(); err != nil {
		j.warn("the run's clone was not removed (%v); the builder's next run removes it", err)
	} else {
		a.res.Clone = ""
	}
	return *a.res, nil
}

// atReview is what a run's comment at in_review says after its first line:
// the weaker mode, where the rule was not held; Apple's build tools' folders,
// where the charter opened them; that the new or changed tests were not shown
// to fail, where the ticket's tests_for_existing_code made the anti-cheat's
// finding a note; and what the session left uncommitted.
func (a *attempt) atReview(j judged) string {
	said := ""
	if j.rule.weaker != "" {
		said = "\nIn the weaker mode: " + j.rule.weaker + ": " + j.rule.lines + "."
	}
	if j.apple.On() {
		said += "\n" + policy.AppleToolsSaid(func(name string) string { return name }) + "."
	}
	if j.existing {
		said += "\n" + existingLine
	}
	return said + a.leftUncommitted()
}

// existingLine is what the ticket's comment and the pull request's body say
// where the ticket's tests_for_existing_code made the anti-cheat's finding the
// tests passing on the base a note.
const existingLine = "The ticket says its tests are for code that exists (tests_for_existing_code): the gate's anti-cheat found the new or changed tests passing on the base commit, so those tests were not shown to fail without this change."

// sayExisting says the switch's line on pr, the pull request the run keeps or
// settles (keepPull, settledPull), where the ticket's tests_for_existing_code
// made the anti-cheat's finding a note (judged.existing): the
// pull request names the switch, and one the run did not open has no body of
// this run's to name it in. A pull request the run opens says it in its body
// alone. Best effort, as gateSaid is said: a refusal is a warning and the
// note it returns, the last line of the ticket's comment, never a failure;
// "" where there is nothing to say or it was said.
func (a *attempt) sayExisting(j judged, pr *codehost.PullState) string {
	if !j.existing {
		return ""
	}
	said := redact(printable(existingSaid(a.rec.RunID, j.collected.Tip, pr.Head)), a.secrets)
	if err := j.host.Comment(a.ctx, j.hostRepo, pr.Number, said); err != nil {
		return "\n" + a.untold(j, fmt.Sprintf("The pull request %s was not told that the ticket's tests were not shown to fail without this change (tests_for_existing_code): %v", pr.URL, err))
	}
	return ""
}

// sayAbove says saasy's line on pr, the pull request the run keeps
// (keepPull), where the level the Builder reported is above its ticket's
// (aboveLine), as sayExisting says the switch's line: a pull
// request the run opens says it first in its body, and one it keeps has no
// body of this run's to say it in, though its readers read it at the higher
// level from this round on. Best effort, as sayExisting is: a refusal is a
// warning and the note it returns, never a failure; "" where there is
// nothing to say or it was said.
func (a *attempt) sayAbove(j judged, pr *codehost.PullState) string {
	if !above(a.rec.PRLevel, a.rec.Level) {
		return ""
	}
	said := redact(printable(fmt.Sprintf("saasy run %s's gate passed commit %s. %s", a.rec.RunID, j.collected.Tip, aboveLine(a.rec.PRLevel, a.rec.Level))), a.secrets)
	if err := j.host.Comment(a.ctx, j.hostRepo, pr.Number, said); err != nil {
		return "\n" + a.untold(j, fmt.Sprintf("The pull request %s was not told that it is read at level %d, above its ticket's level %d: %v", pr.URL, a.rec.PRLevel, a.rec.Level, err))
	}
	return ""
}

// existingSaid is what a run says on the pull request it keeps or settles
// where the switch made its anti-cheat's finding a note: the run, the commit
// its gate passed, and existingLine. A pull request settled with its head at
// another commit, the one the round continued (settledPull), holds no change
// of the gated commit's, which the line then says:
// that commit is in no merge.
func existingSaid(runID, commit, head string) string {
	said := fmt.Sprintf("saasy run %s's gate passed commit %s. %s", runID, commit, existingLine)
	if head != commit {
		said += fmt.Sprintf(" The pull request's head is commit %s, the commit the round continued: commit %s is on the branch and in no merge.", head, commit)
	}
	return said
}

// errPullNotHeld marks a pull request the host answers for the branch that
// fails the hold (openPull, pullAgain), which the run fails at pull-request
// for a person to settle. The judgement's pull-request row takes that failure
// up as a gate-again (Judge), which claims the ticket, asks the host again,
// and fails at pull-request the same way as a run of its own while the hold
// fails, until its retries are spent and the ticket waits.
var errPullNotHeld = errors.New("it is not kept")

// openPull asks the host for the pull request open for the run's branch into
// its base (codehost.Host.OpenPullFor), the host's answer the one source for
// a first run, a round, and a gate-again alike, and holds it as the poll
// holds one, the record the run's own with its branch
// (ticket.LatestPull.OtherHead): nil where none is open, an error wrapping
// errPullNotHeld where the one open fails the hold, and an error where the
// host could not be asked.
func (d *Driver) openPull(ctx context.Context, a *attempt, j judged) (*codehost.PullState, error) {
	branch := j.collected.Branch.Name
	pr, err := j.host.OpenPullFor(ctx, j.hostRepo, branch, baseBranch)
	if err != nil {
		return nil, fmt.Errorf("the code host was not asked whole for the pull request open for %s: %v", branch, err)
	}
	if pr.Number == 0 {
		return nil, nil
	}
	if why := d.heldPull(j.ticket, a.rec, a.redact).OtherHead(pr); why != "" {
		return nil, fmt.Errorf("the pull request %s is open for %s, and %w: %s", printable(pr.URL), branch, errPullNotHeld, printable(why))
	}
	return &pr, nil
}

// heldNames is the redaction the run hands ticket.LatestPull for the names a
// head's refusal says: each made printable by the run's whole filter first
// (printable, a default-ignorable rune and a variation selector made a space,
// which the take's filter there leaves), then redacted, before LatestPull cuts
// it, so that a secret broken by such a rune is found and taken out whole.
func heldNames(redact func(string) string) func(string) string {
	return func(s string) string { return redact(printable(s)) }
}

// pullAgain asks the host again, at the pull request stage, for a pull
// request the run had, number at url, by its number (PullRequest, under the
// credential of the moment), and holds it as openPull holds one: the one
// found open for the branch before the gate (j.open), a person's push, a
// merge, a close, or a retarget during the gate being the host's to say, and
// the answer from before the gate the gate failure's alone; or, where none is
// open and the list in any state holds none at the verified commit, the one
// the run had at its claim (attempt.pull). Its URL is url. An error wrapping
// errPullNotHeld where the answer fails the hold, and an error where the host
// could not be asked, a URL that names no number among them.
func (d *Driver) pullAgain(a *attempt, j judged, number int, url string) (*codehost.PullState, error) {
	said := printable(url)
	if number <= 0 {
		return nil, fmt.Errorf("the pull request %s names no number the code host can be asked for it by", said)
	}
	pr, err := j.host.PullRequest(a.ctx, j.hostRepo, number)
	if err != nil {
		return nil, fmt.Errorf("the code host was not asked whole for the pull request %s again after the gate: %v", said, err)
	}
	if why := d.heldPull(j.ticket, a.rec, a.redact).OtherHead(pr); why != "" {
		return nil, fmt.Errorf("the pull request %s, asked for again after the gate, answers another head, and %w: %s", said, errPullNotHeld, printable(why))
	}
	pr.URL = url
	return &pr, nil
}

// settledFor is the pull request of the run's branch into its base that the
// host answers merged or closed at the verified commit, asked in any state
// (PullsFor, under the credential of the moment) where none was open after a
// gate that passed: a gate-again after a head moved and then
// merged or closed, or a pull request settled during the gate, would else
// have a second opened. Each is held as openPull holds one, the record the
// run's own; a merged one is taken before a closed one. One of another head
// commit, a closed one of the branch's earlier life among them, matches
// nothing, and an open one is left to OpenPR's refusal of a second. nil where
// the list holds none such, and an error where the host could not be asked.
func (d *Driver) settledFor(a *attempt, j judged) (*codehost.PullState, error) {
	branch := j.collected.Branch.Name
	all, err := j.host.PullsFor(a.ctx, j.hostRepo, branch, baseBranch)
	if err != nil {
		return nil, fmt.Errorf("the code host was not asked whole for the pull requests of %s in any state after the gate: %v", branch, err)
	}
	held := d.heldPull(j.ticket, a.rec, a.redact)
	var found *codehost.PullState
	for _, pr := range all {
		if pr.Head != j.collected.Tip || (pr.State != codehost.PullMerged && pr.State != codehost.PullClosed) || held.OtherHead(pr) != "" {
			continue
		}
		if found == nil || (pr.State == codehost.PullMerged && found.State != codehost.PullMerged) {
			found = &pr
		}
	}
	return found, nil
}

// gateFailed ends a run whose gate failed it, reason the failure's, the
// report's or the bound's: where a pull request is open for the branch
// (j.open), which shows the pushed commits, the run says on it, best effort
// as headMoved is said, that the gate judged the commit and failed it and that
// it is not to be merged as it stands: a refusal is a warning in the log and
// the ticket's comment,
// never a failure. The record names the pull request the run had (pr_url,
// attempt.pull), that one, or where none was found open the one it had at its
// claim, so that the poll and the next round keep it. The ask is made under
// the records' bound, since the run's own context may have ended with its
// time limit, the stop's cause taken before it; bound says it did, after a
// gate that passed.
func (d *Driver) gateFailed(a *attempt, j judged, reason string, bound bool) (Result, error) {
	note, stop := "", a.taken()
	if pr := j.open; pr != nil {
		ctx, cancel := a.records()
		defer cancel()
		said := redact(printable(gateSaid(a.rec.RunID, j.collected.Tip, a.rec.Gate, bound, !j.atOrigin)), a.secrets)
		if err := j.host.Comment(ctx, j.hostRepo, pr.Number, said); err != nil {
			note = a.untold(j, fmt.Sprintf("The pull request %s was not told that the gate failed the commit: %v", pr.URL, err))
		}
	}
	return a.ending(StageGate, reason, endAs{origin: true, note: note, cause: stop.cause, pull: a.pull})
}

// gateSaid is what a run says on the open pull request whose head its gate
// failed: the run, the commit, pushed where the run pushed it and else found
// at origin, as a gate-again finds a push that went through, the checks that
// failed by name, or the bound that passed at the gate, that it is not to be
// merged as it stands, and the ways on: the ticket's next round, a gate-again
// of the same commit (the machine's failures, and the Chief's once mended),
// or a person's word, as the retry table's gate rows have it (judgeGate).
func gateSaid(runID, commit string, results []ticket.GateResult, bound, pushed bool) string {
	var failed []string
	for _, g := range results {
		if !g.Passed {
			failed = append(failed, g.Check)
		}
	}
	checks := "it named no check that failed"
	switch {
	case bound:
		checks = "the run's time limit passed at the gate"
	case len(failed) > 0:
		checks = "the checks that failed: " + strings.Join(failed, ", ")
	}
	did := fmt.Sprintf("saasy run %s pushed commit %s, and its gate judged it and failed it", runID, commit)
	if !pushed {
		did = fmt.Sprintf("saasy run %s judged commit %s, which origin held already, and its gate failed it", runID, commit)
	}
	return fmt.Sprintf("%s (%s). It is not to be merged as it stands: the ticket's next round continues this branch, a gate-again judges this commit again, or the ticket waits for a person.", did, checks)
}

// unjudgedTimeout bounds what a run says on the open pull request of a push
// no gate verdict follows, the ask and the comment together (unjudged,
// unjudgedOn): a minute of its own, made from the run's context with its end
// detached so that a stop does not cut it, and counted in the daemon's stop
// bound.
const unjudgedTimeout = time.Minute

// unjudged says on the pull request open for the run's branch, asked of the
// host at this end (openPull) under unjudgedTimeout, the first time for the
// ends before judge and the second after a stop cut judge's first ask short,
// that the run pushed its commit and no gate judged it, and why: a round's
// commits are on that pull request, and nothing says they are not to be
// merged. why is a line of the run's own built from the record's fields
// (unjudgedWhy), and stop the run's stop as the end took it before the ask.
// Best effort: a failed ask or a refusal is a warning and the note it
// returns, a line of the ticket's comment, never a failure; nothing is said
// where none is open.
func (d *Driver) unjudged(a *attempt, j judged, why string, stop stopTaken) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), unjudgedTimeout)
	defer cancel()
	pr, err := d.openPull(ctx, a, j)
	if err != nil {
		return a.untold(j, fmt.Sprintf("The pull request open for %s, if one is, was not told that commit %s was pushed and no gate judged it: %v", j.collected.Branch.Name, shortCommit(j.collected.Tip), err))
	}
	return a.sayUnjudged(ctx, j, pr, why, stop)
}

// unjudgedOn is unjudged on the pull request the run found open before its
// gate, j.open, which asks the host nothing before its comment.
func (d *Driver) unjudgedOn(a *attempt, j judged, why string, stop stopTaken) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), unjudgedTimeout)
	defer cancel()
	return a.sayUnjudged(ctx, j, j.open, why, stop)
}

// sayUnjudged says on pr, nil for none open, under ctx, that the run pushed
// its commit and no gate judged it (unjudgedSaid): why is the run's words for
// the cause, after the stop's, as stop took them, where the run's context had
// ended and the session's end is not the run's time limit, which why says
// already, as fail and block say them; made printable, redacted, then cut.
func (a *attempt) sayUnjudged(ctx context.Context, j judged, pr *codehost.PullState, why string, stop stopTaken) string {
	if pr == nil {
		return ""
	}
	if stop.said != "" && a.rec.SessionEnd != ticket.SessionTimeLimit {
		why = strings.TrimSuffix(stop.said+". "+why, ". ")
	}
	why = clipRunes(strings.TrimSpace(redact(printable(why), a.secrets)), lastMessageMax, "...")
	said := redact(printable(unjudgedSaid(a.rec.RunID, j.collected.Tip, why, !j.atOrigin)), a.secrets)
	if err := j.host.Comment(ctx, j.hostRepo, pr.Number, said); err != nil {
		return a.untold(j, fmt.Sprintf("The pull request %s was not told that commit %s was pushed and no gate judged it: %v", pr.URL, shortCommit(j.collected.Tip), err))
	}
	return ""
}

// unjudgedSaid is what a run says on the open pull request of a commit no gate
// judged: the run, the commit, pushed where the run pushed it and else found
// at origin, why, that it is not to be merged as it stands, and the way on.
func unjudgedSaid(runID, commit, why string, pushed bool) string {
	did := "pushed commit " + commit
	if !pushed {
		did = "found commit " + commit + " at origin"
	}
	return fmt.Sprintf("saasy run %s %s, and no gate judged it: %s. It is not to be merged as it stands: a later run of the ticket judges it, or the ticket waits for a person.", runID, did, strings.TrimSuffix(why, "."))
}

// untold is note, of a pull request the run could not tell what it meant to,
// made printable and redacted, said as a warning, and returned for the last
// line of the ticket's comment.
func (a *attempt) untold(j judged, note string) string {
	note = redact(printable(note), a.secrets)
	j.warn("%s", note)
	return note
}

// keepPull ends a run whose branch has a pull request on the host, j.open
// as the host last answered it, after a gate that passed: its head held to
// the verified commit as an opened one's is (headHeld), whatever its state, a
// head elsewhere said on it and failing the run at pull-request; one merged,
// closed, or into another base settled by the poll (settledPull); then no
// second pull request, the record's pr_url its URL, the ticket moved to
// in_review by Transition, so that the poll's mark is left as it is, with the
// comment "round <n> pushed <commit>", or for a run that is no round "run
// <id> keeps the pull request <url>"; where the ticket's
// tests_for_existing_code made the anti-cheat's finding a note, the switch's
// line said on the pull request (sayExisting); where the level the Builder
// reported is above its ticket's, saasy's line on that said on it too
// (sayAbove); and after a round that answered a review, the review requested
// again of its author with the credential of the moment, best effort
// (askAgain), as after a gate-again of a round claimed from
// changes_requested, which reads the review first (markedAgain): a refusal of
// any kind is a warning in the log and in that comment, never a failure. The
// copy of the verified commit for the reads is made before the move
// (forReads).
func (d *Driver) keepPull(a *attempt, j judged, change gate.ContractChange) (Result, error) {
	rec, res, pr := a.rec, a.res, j.open
	url := printable(pr.URL)
	if why := headHeld(codehost.Opened{URL: url, Number: pr.Number, Head: pr.Head}, pr.State, j.collected.Tip); why != "" {
		note := ""
		if err := j.host.Comment(a.ctx, j.hostRepo, pr.Number, redact(headMoved(rec.RunID, j.collected.Tip, pr.Head), a.secrets)); err != nil {
			note = a.untold(j, fmt.Sprintf("The pull request %s was not told that its head is not the commit the gate judged: %v", url, err))
		}
		return a.failSaying(StagePR, why+". The branch "+j.collected.Branch.Name+movedOnTheHost, false, note)
	}
	if pullSettled(*pr, printable) != "" {
		return d.settledPull(a, j, change)
	}
	// Kept on this machine once the head is held, as an opened one is, before
	// the host is asked anything more and before the copy: a run stopped
	// during them is not failed as dead with its pull request open.
	rec.PRURL = url
	a.keep("")
	comment := fmt.Sprintf("run `%s` keeps the pull request `%s`", rec.RunID, url)
	if j.round > 0 {
		comment = fmt.Sprintf("round `%d` pushed `%s`: run %s keeps the pull request %s, which is open", j.round, shortCommit(j.collected.Tip), rec.RunID, url)
	}
	d.say("run %s: the gate passed; the pull request %s is open, and is kept", rec.RunID, url)
	// Said before the review is asked again, so that its reviewer finds them.
	untold := a.sayExisting(j, pr) + a.sayAbove(j, pr)
	switch {
	case j.review != nil:
		comment += a.askAgain(j, pr.Number, *j.review)
	case j.reask:
		comment += a.markedAgain(j, pr.Number)
	}
	// The copy's lines before the notes of what the pull request was not
	// told, which end the comment.
	comment += a.atReview(j) + d.forReads(a, j, pr.BaseBranch, nil) + untold
	ended := a.now()
	rec.PRURL, rec.EndedAt = url, &ended
	if err := a.move([]string{ticket.StatusVerifying}, ticket.StatusInReview, comment); err != nil {
		a.keep("")
		res.PRURL = url
		return *res, fmt.Errorf("the pull request %s is open with this run's commit, and the ticket could not be moved to in_review: %w; set it with `saasy ticket update %s --status in_review`", url, err, rec.Ticket)
	}
	res.Status, res.PRURL = ticket.StatusInReview, url
	return afterPull(a, j, change, url)
}

// forReads makes, before the run moves its ticket to in_review with its pull
// request open, the copy of its verified commit for the reads and grows the
// ticket's history with it (vcs.BuilderRepo.ForReads), in the project's pulls
// folder: base is the branch the host answers the pull request is into, which
// must be the run's base branch, since a pull request into another is
// nothing anyone reads; text is the pull request's title and body as this run
// opened it, nil for one it keeps, whose copy takes the ticket's earlier
// copy's (vcs.PullText), since a round writes none. A run whose context has
// ended, by its time limit or a stop, makes none, and says which (stopped). A
// copy or a history not made is never the run's failure, and the Chief
// fetches the branch as before: it returns the lines the ticket's comment
// adds for them, after its others and before keepPull's notes of what the
// pull request was not told, each said as a warning too, "" where everything
// was made.
//
// The pulls folder is project add's and the daemon's start's to make, and a
// run writes into it where it is there: a project added before the folder
// was, on a machine whose daemon has not started since, has no copy made.
func (d *Driver) forReads(a *attempt, j judged, base string, text []byte) string {
	if _, err := os.Lstat(d.Paths.Pulls(d.Project)); errors.Is(err, os.ErrNotExist) {
		return ""
	}
	commit := shortCommit(j.collected.Tip)
	said := ""
	untold := func(format string, args ...any) { said += "\n" + a.untold(j, fmt.Sprintf(format, args...)) }
	if base != baseBranch {
		untold("No copy of commit %s was made for the reads: the host answers the pull request's base as %s, not %s.", commit, baseNamed(base, a.secrets), baseBranch)
		return said
	}
	if a.ctx.Err() != nil {
		untold("No copy of commit %s and no history were made for the reads: %s.", commit, stopped(a.ctx))
		return said
	}
	dir := d.Paths.PullsOf(d.Project, j.ticket.ID)
	if text == nil {
		text = vcs.PullText(dir)
	}
	made := j.repo.ForReads(a.ctx, j.collected, dir, text)
	if made.Refused != nil {
		untold("No copy of commit %s and no history were made for the reads: %v.", commit, made.Refused)
		return said
	}
	if made.History != nil {
		untold("The ticket's history for the reads was not made or grown with commit %s: %v.", commit, readsSaid(a.ctx, made.History))
	}
	switch {
	case made.Copy != nil:
		untold("No copy of commit %s was made for the reads: %v.", commit, readsSaid(a.ctx, made.Copy))
	case !made.Kept && text == nil:
		untold("The copy of commit %s for the reads holds no %s: neither this run's text nor an earlier copy's was found.", commit, vcs.CopyText)
	}
	return said
}

// readsSaid is err, why a copy or a history for the reads was not made, as a
// run says it: one a stop of ctx ended (vcs.ErrStopped) by the stop, in
// stopped's words.
func readsSaid(ctx context.Context, err error) any {
	if errors.Is(err, vcs.ErrStopped) {
		return stopped(ctx)
	}
	return err
}

// baseNamed is the host's name of a pull request's base as a run says it:
// made printable, the run's secrets taken out whole, and only then cut, set
// as code; "none" where the host named none.
func baseNamed(base string, secrets []held) string {
	if base == "" {
		return "none"
	}
	return "`" + clipRunes(redact(printable(base), secrets), baseSaid, "...") + "`"
}

// askAgain requests review r again of its author on pull request number,
// with the credential of the moment, best effort, and returns
// the line the kept pull request's comment ends with: that it is requested
// again, or why not, said as a warning too. A review is asked again of a
// person alone: one by saasy's reviewer App, the bot the charter's [reviewer]
// names, is asked of no one, and the line says so.
func (a *attempt) askAgain(j judged, number int, r codehost.Review) string {
	if j.app.Is(r.Author, r.AuthorID) {
		return "\n" + printable(fmt.Sprintf("Review %s by %s is saasy's reviewer App's, and no review is asked again of it: a review is asked again of a person alone.", r.ID, r.Author))
	}
	if err := j.host.RequestReview(a.ctx, j.hostRepo, number, r.Author); err != nil {
		note := redact(printable(fmt.Sprintf("Review %s by %s was not requested again: %v", r.ID, r.Author, err)), a.secrets)
		j.warn("%s", note)
		return "\n" + note
	}
	return "\n" + printable(fmt.Sprintf("Review %s by %s is requested again.", r.ID, r.Author))
}

// markedAgain is askAgain for a gate-again of a round its claim took from
// changes_requested (judged.reask): the review the ticket's mark
// names, read on the kept pull request from the start (Reviews) and judged as
// the round's claim judged it (MarkedReviewOf, with the run's own login, the
// Builder's reviewers, and the charter's [reviewer]), then requested again of
// its author where that is a person (askAgain). A refusal of the read or of
// the review is a warning and the comment's line, never a failure.
func (a *attempt) markedAgain(j judged, number int) string {
	list, err := j.host.Reviews(a.ctx, j.hostRepo, number, "")
	var r codehost.Review
	if err == nil {
		r, err = MarkedReviewOf(j.ticket, list, j.login, j.builder.Reviewers, j.app, func(s string) string { return redact(s, a.secrets) })
	}
	if err != nil {
		why := err.Error()
		var refused *ReviewRefusal
		if errors.As(err, &refused) {
			why = refused.Why
		}
		note := redact(printable(fmt.Sprintf("The review the ticket's mark names, %s, was not requested again: %s", j.ticket.LastReview, why)), a.secrets)
		j.warn("%s", note)
		return "\n" + note
	}
	return a.askAgain(j, number, r)
}

// baseSaid bounds the host's name of a pull request's base in what a run
// says, in runes.
const baseSaid = 120

// pullSettled says what the host answered of a pull request the run keeps,
// its head at the verified commit, that is no longer open into the base:
// merged, closed, or open into another base, its name the host's text made
// printable and then said through name; "" for one open into the base
// (keepPull).
func pullSettled(pr codehost.PullState, name func(string) string) string {
	switch {
	case pr.State == codehost.PullMerged:
		return "merged"
	case pr.State != codehost.PullOpen:
		return "closed without merging"
	case pr.BaseBranch == "":
		return "open into no base the host named, not into " + baseBranch
	case pr.BaseBranch != baseBranch:
		return "open into " + name(printable(pr.BaseBranch)) + ", not into " + baseBranch
	}
	return ""
}

// settledPull ends a run whose pull request, j.open, the host answers after a
// gate that passed at the verified commit and merged, closed, or into
// another base (pullSettled): kept open before the gate, or found merged or
// closed where none was open (settledFor). No pull request is opened, no
// review asked again, and no copy made for the reads, which read nothing of
// it; the switch's line is said on it as on a kept one
// (sayExisting); the record's pr_url names it, and the ticket moves to
// in_review by Transition, the mark left, with a comment saying what the host
// answered, for the poll to settle: a merge to done, a close to failed at
// review, which waits. A failure at pull-request here would be taken up as a
// gate-again, which, finding none open, would open a second. The one the run
// had at its claim, asked by its number, may answer its head at the commit
// the round continued, which the comment says:
// the round's commit is on the branch and in no merge. The base's name is
// made printable, has the run's secrets taken out whole, and only then is
// cut, in every path.
func (d *Driver) settledPull(a *attempt, j judged, change gate.ContractChange) (Result, error) {
	rec, res := a.rec, a.res
	url := printable(j.open.URL)
	answered := pullSettled(*j.open, func(name string) string { return clipRunes(redact(name, a.secrets), baseSaid, "...") })
	said := fmt.Sprintf("run `%s` found the pull request `%s` %s once its gate passed commit `%s`: no pull request is opened and no review asked again, and the poll settles the ticket from it, a merge to done and a close to failed", rec.RunID, url, answered, shortCommit(j.collected.Tip))
	if j.open.Head != j.collected.Tip {
		said += fmt.Sprintf(". The host answers its head as `%s`, the commit the round continued: the round's commit `%s` is on the branch and in no merge", shortCommit(j.open.Head), shortCommit(j.collected.Tip))
	}
	j.warn("%s", redact(said, a.secrets))
	untold := a.sayExisting(j, j.open)
	ended := a.now()
	rec.PRURL, rec.EndedAt = url, &ended
	if err := a.move([]string{ticket.StatusVerifying}, ticket.StatusInReview, said+a.atReview(j)+untold); err != nil {
		a.keep("")
		res.PRURL = url
		return *res, fmt.Errorf("the pull request %s is %s, and the ticket could not be moved to in_review: %w; set it with `saasy ticket update %s --status in_review`; a ticket set to in_review by hand is not polled until its run's record names the pull request (pr_url), so set it done or failed by hand once the pull request is settled, or mend the record", url, answered, err, rec.Ticket)
	}
	res.Status, res.PRURL = ticket.StatusInReview, url
	change.Settled = answered
	return afterPull(a, j, change, url)
}

// headHeld says why the pull request the host opened or answered, in state as
// the host answered it, is not of the verified commit, naming both, or ""
// when its head, as the host answered it, is that commit: the gate judged the
// verified commit and nothing else.
func headHeld(opened codehost.Opened, state, verified string) string {
	if opened.Head == verified {
		return ""
	}
	head := opened.Head
	if head == "" {
		head = "no commit"
	}
	return fmt.Sprintf("the pull request %s is %s, and the host answers its head as %s, not the verified commit %s", opened.URL, state, head, verified)
}

// movedOnTheHost is the fixed words of the failure at pull-request of a run
// whose pull request the host answered at another head than the verified
// commit (headHeld), after the branch's name: the run's own comment on the
// ticket names nothing of origin for that failure, and FailDead, writing the
// failure from a copy, tells it by these words.
const movedOnTheHost = " moved on the code host after the push; the gate judged the verified commit and nothing else, so look at the pull request there, and close it or settle the ticket by hand"

// headMoved is what a run says on the pull request it opened whose head the
// host answered as head, another commit than verified, which its gate judged.
func headMoved(runID, verified, head string) string {
	if head == "" {
		head = "no commit"
	}
	return fmt.Sprintf("saasy run %s failed at pull-request: its gate judged commit %s, and the host answers this pull request's head as %s. The run judged nothing else; a person settles this pull request and its ticket.", runID, verified, head)
}

// attempt is a run from its claim on: what a failure needs to record itself.
type attempt struct {
	ctx context.Context
	own *ticket.Service
	rec *ticket.RunRecord
	res *Result
	now func() time.Time
	// secrets are what the run holds; nothing of them is written to the
	// records.
	secrets []held
	// dir is the run's directory, where this machine keeps its own copy of
	// the run's record (keep); warn says what the Chief should know.
	dir  string
	warn func(format string, args ...any)
	// limit is the run's bound, and stop ends ctx with its cause when the
	// wall clock is past it at a stage boundary (pastBound); a nil stop holds
	// the run to its deadline alone.
	limit config.Duration
	stop  context.CancelCauseFunc
	// back is, for a round, the status its claim took the ticket from, which a
	// session the machine cut short with nothing committed returns it to
	// (failBack), "" for any other run. pull is the pull request the run had:
	// a round's the host answered open before its claim (branchRound.kept), a
	// gate-again's the one its last record names, or where that names none its
	// session run's (againPull), from the host's first answer after the push
	// the one found open there, and from OpenPR the one opened or read back
	// (judge); the record of every end names it (pr_url), the gate's two among
	// them, so that the poll watches the ticket wherever its end or a daemon's
	// return puts it, and a run that finds none open after its gate asks it by
	// its number. The record names it at the run's end alone, never at the
	// claim, and this machine's copy of an end whose write failed names none,
	// as a failure the daemon writes from it names none (FailDead).
	back, pull string
	// onCap is, for a round, whether the commit it continued is that of a run
	// that ended blocked at a cap, as this machine's records read at its claim
	// (cappedUnder), each earlier round that committed nothing on it holding
	// nothing more (passedOver): a gate-again takes that commit up after the
	// round, which its end with nothing new names (waysOn).
	onCap bool
	// leased is true once origin refused the run's push under its lease
	// (push), which every end after it is told (endAs).
	leased bool
	// shadowEnds writes, for a shadow, the studio's commit and its Inputs'
	// digest at its end on its record, studio_commit_end and
	// inputs_digest_end; nil for any other run. atPoint is, for a shadow, the
	// Driver's hook at each of its places (shadowPoint).
	shadowEnds func(rec *ticket.RunRecord)
	atPoint    func(shadowPoint, *attempt)
}

// localRecordFile is this machine's own copy of a run's record, in the run's
// directory.
const localRecordFile = "record.json"

// keep writes the run's record, as it stands, into the run's directory. The
// records repo is pushed to by every machine of the project, so what it says
// of a run is somebody's word. This copy is this machine's own: the run
// directory is under the config root, which no session and no gate command
// can write, and it is never synced. A later run that takes this run's commit
// up again reads it from here and nowhere else (GateAgain), and so
// does the daemon, to judge the run's end, to adopt the run, and to fail it
// when its process is gone (Kept).
//
// status, when it is not empty, is what the copy says the run's status is:
// for a failure that could not be written to the records, which this machine
// knows of all the same.
func (a *attempt) keep(status string) {
	if a.dir == "" {
		return
	}
	rec := *a.rec
	if status != "" {
		rec.Status = status
	}
	write := func() error {
		rec.Normalize()
		raw, err := ticket.Encode(&rec)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(a.dir, 0o700); err != nil {
			return err
		}
		tmp, err := os.CreateTemp(a.dir, ".record-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		if _, err := tmp.Write(raw); err != nil {
			tmp.Close()
			return err
		}
		if err := tmp.Close(); err != nil {
			return err
		}
		return os.Rename(tmp.Name(), filepath.Join(a.dir, localRecordFile))
	}
	if err := write(); err != nil && a.warn != nil {
		a.warn("this machine's own copy of run %s's record was not written (%v): the run goes on, but its commit cannot be taken up again with --gate-again", a.rec.RunID, err)
	}
}

// nameMax bounds a name the vendor gave that the record keeps: an error's, a
// window's, a reason. lastMessageMax bounds the session's last message there,
// in runes, as the ticket's comment has bounded it; denialMax a refused
// call's input, in runes.
const (
	nameMax        = 100
	lastMessageMax = 600
	denialMax      = 2000
)

// scrub takes the run's secrets out of everything in the record that a
// session wrote or named: the records are committed and pushed, as a branch
// is. A Builder that pastes its environment into a refused command or
// a failure's reason does not get the token into the records repo that way.
//
// A name the vendor gave, kept whole by the launcher, is made one line of
// printable text, has the secrets taken out, and only then is cut to
// nameMax: a cut before the search could leave a secret's prefix,
// which no search finds. A refused call's input and its reason, kept whole
// too, are each cut to denialMax once its secrets are out.
func (a *attempt) scrub() {
	clean := func(s string) string { return redact(s, a.secrets) }
	name := func(s string) string {
		return clipRunes(clean(strings.Join(strings.Fields(printable(s)), " ")), nameMax, "...")
	}
	r := a.rec
	r.SessionID, r.Outcome, r.ModelRan, r.TranscriptPath = clean(r.SessionID), clean(r.Outcome), clean(r.ModelRan), clean(r.TranscriptPath)
	r.LastMessage = clipRunes(clean(printableLines(r.LastMessage)), lastMessageMax, "...")
	r.TerminalReason, r.APIError, r.Declared = name(r.TerminalReason), name(r.APIError), name(r.Declared)
	for _, u := range []*ticket.RunUsage{r.UsageBefore, r.UsageAfter} {
		if u != nil {
			u.Status, u.Window = name(u.Status), name(u.Window)
			for i := range u.Windows {
				u.Windows[i].Name = name(u.Windows[i].Name)
			}
		}
	}
	if r.Failure != nil {
		r.Failure.Reason = clean(r.Failure.Reason)
	}
	if r.Rule != nil {
		for i := range r.Rule.Lines {
			r.Rule.Lines[i] = clean(r.Rule.Lines[i])
		}
	}
	// A refused call's reason too, which the Codex launcher reads from the
	// guard's record, a file the session can write, and which quotes what the
	// session asked for.
	for i := range r.Denials {
		d := &r.Denials[i]
		d.Tool, d.Input, d.Reason = clean(d.Tool), clipRunes(clean(d.Input), denialMax, "..."), clipRunes(clean(d.Reason), denialMax, "...")
	}
	for i := range r.DenialNotes {
		r.DenialNotes[i] = clipRunes(clean(r.DenialNotes[i]), denialMax, "...")
	}
	for i := range r.GateNotes {
		r.GateNotes[i] = clean(r.GateNotes[i])
	}
	for i := range r.Uncommitted {
		r.Uncommitted[i] = clean(r.Uncommitted[i])
	}
	for i := range r.Filings {
		r.Filings[i].Args = clean(r.Filings[i].Args)
	}
	// What the Builder said through the bridge: a question's statement and
	// each reported ID and test as a name is, a question's text and a why as
	// the last message is, cut at their bound.
	said := func(s string) string { return clipRunes(clean(printableLines(s)), ticket.MaxQuestion, "") }
	if q := r.Question; q != nil {
		q.Statement, q.Text = name(q.Statement), said(q.Text)
	}
	// A shadow's: its declaration's other words, and why a write in place of
	// a run started nothing.
	r.DeclaredWords = strings.TrimSpace(said(r.DeclaredWords))
	if h := r.Held; h != nil {
		h.Said = strings.TrimSpace(said(h.Said))
	}
	for i := range r.Statements {
		s := &r.Statements[i]
		s.ID, s.Why = name(s.ID), said(s.Why)
		for j := range s.Tests {
			s.Tests[j] = name(s.Tests[j])
		}
	}
	for i := range r.Gate {
		r.Gate[i].Check, r.Gate[i].OutputPath = clean(r.Gate[i].Check), clean(r.Gate[i].OutputPath)
	}
	for name, version := range r.Versions {
		r.Versions[name] = clean(version)
	}
}

// records is the context a write to the records repo is made with. An
// interrupt does not cut such a write short: a commit killed halfway leaves
// the records repo locked, and a run that was interrupted still has to say
// what happened. The write is bounded instead.
func (a *attempt) records() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(a.ctx), recordTimeout)
}

// move writes one transition of the run's ticket with the run's record.
func (a *attempt) move(from []string, to, comment string) error {
	return a.write(func(ctx context.Context, comment string) error {
		_, err := a.own.Transition(ctx, a.rec.Ticket, from, to, comment, a.rec)
		return err
	}, comment)
}

// opened writes the run's move of its ticket from verifying to in_review
// with the pull request it has just opened, the poll's mark cleared with it
// (ticket.Service.TransitionOpened).
func (a *attempt) opened(comment string) error {
	return a.write(func(ctx context.Context, comment string) error {
		_, err := a.own.TransitionOpened(ctx, a.rec.Ticket, []string{ticket.StatusVerifying}, comment, a.rec)
		return err
	}, comment)
}

// write makes one transition of the run's, with the record scrubbed and the
// comment redacted, and keeps this machine's copy of the record once it is
// written; bounded as a records write is (records).
func (a *attempt) write(transition func(ctx context.Context, comment string) error, comment string) error {
	ctx, cancel := a.records()
	defer cancel()
	return a.writeIn(ctx, transition, comment)
}

// writeIn is write under ctx, a bound the caller holds, the salvage's for
// the move to verifying.
func (a *attempt) writeIn(ctx context.Context, transition func(ctx context.Context, comment string) error, comment string) error {
	a.scrub()
	err := transition(ctx, redact(comment, a.secrets))
	if err == nil {
		a.keep("")
	}
	return err
}

// push searches the collected branch for the run's secrets, and text with it
// (the pull request's title and the Builder's summary, or nothing), and sends
// the branch to origin: a hit, or a search that cannot
// finish, is a failure at the scan with nothing pushed; then a credential of
// the stage's own, asked before the push so that one that cannot be had
// leaves nothing pushed; then the push, after which the
// record says pushed, this machine's copy at once. A branch origin holds at
// the commit already (j.atOrigin) is not pushed again. A round's push is
// leased on the commit it continued (vcs.BuilderRepo.Push), and a lease
// origin refuses is said in leaseSaid's words. The search and the push are
// made through repo: j.repo, or the salvage's form of it, whose git is in a
// process group of its own (gitPush). It returns a failure's stage and
// reason, or "" for none.
func (d *Driver) push(ctx context.Context, a *attempt, j *judged, repo pushRepo, text string) (stage, reason string) {
	c, id := j.collected, j.ticket.ID
	hits, err := scanBranch(ctx, repo, c, a.secrets)
	if err != nil {
		return StageScan, unsearched(ctx, err, c.Tip)
	}
	if len(hits) > 0 {
		return StageScan, "the branch is not pushed: " + describeHits(hits) + ". The value is not shown here. Treat the secret as leaked to the session's files: make a new one"
	}
	if hits := scanText(text, a.secrets); len(hits) > 0 {
		return StageScan, "the branch is not pushed: " + describeHits(hits) + ", which comes from the ticket's title or a comment on it. Make a new secret"
	}
	if j.atOrigin {
		d.say("run %s: origin holds %s at %s already; nothing is pushed", a.rec.RunID, c.Branch.Name, shortCommit(c.Tip))
	} else {
		cred, err := j.host.Credential(ctx, j.hostRepo)
		if err != nil {
			return StagePush, err.Error() + ". Nothing was pushed: once that is mended, `saasy run " + id + " --gate-again` judges the same commit again and pushes it, with no new session"
		}
		a.secrets = holding(a.secrets, cred)
		d.say("run %s: pushing %s", a.rec.RunID, c.Branch.Name)
		var refused *vcs.LeaseRefusedError
		switch err := repo.pushVia(ctx, at(j.host, j.hostRepo, cred), c); {
		case errors.As(err, &refused):
			a.leased = true
			return StagePush, a.leaseSaid(refused)
		case err != nil:
			return StagePush, err.Error() + ". Once what stopped the push is mended, `saasy run " + id + " --gate-again` judges the same commit again and pushes it, with no new session"
		}
	}
	a.rec.Pushed = true
	a.keep("")
	return "", ""
}

// pushRepo is what a run's push asks of the daemon's git adapter: the search
// of what it would send, and the push itself through origin, the credential
// of the push's stage given: the Builder's repository through gitPush, and a
// stand-in in a test.
type pushRepo interface {
	writtenRepo
	pushVia(ctx context.Context, origin vcs.Origin, c vcs.Collected) error
}

// gitPush is a vcs.BuilderRepo as a run's push asks it.
type gitPush struct{ vcs.BuilderRepo }

func (r gitPush) pushVia(ctx context.Context, origin vcs.Origin, c vcs.Collected) error {
	r.Origin = origin
	return r.Push(ctx, c)
}

// leaseSaid is the failure's reason of a round whose push origin refused
// under its lease: the branch, the commit the round continued, and
// that the branch was deleted or moved on the host since the claim, a
// person's act, in the error's words; the pull request the round had
// (attempt.pull) as the place to look; and that the ticket waits for a
// person, its verified commit kept in the clone. It names no gate-again,
// which is refused for it (deletedSince, originHolds).
func (a *attempt) leaseSaid(err *vcs.LeaseRefusedError) string {
	look := "the branch's pull request on the code host"
	if a.pull != "" {
		look = "the pull request " + a.pull
	}
	return fmt.Sprintf("%v. Look at %s: the ticket waits for a person, and its verified commit %s waits in the run's clone, which the Builder's next run spares", err, look, shortCommit(a.rec.VerifiedCommit))
}

// unsearched is the failure's reason for a branch whose search for the run's
// secrets did not finish, with err, under ctx: under the salvage, past its
// bound (salvage: after a success from the run's stop or its time limit, so
// that the failure carries the stop's words and cause too, ending; after any
// other end from the salvage's start), the search is said not to have
// finished within it, and the verified commit tip to wait in the run's clone,
// which the sweep spares; a gate-again takes up no run failed at the scan
// (scanRefused).
func unsearched(ctx context.Context, err error, tip string) string {
	if errors.Is(context.Cause(ctx), errSalvageBound) {
		return fmt.Sprintf("the search of the branch's commits for the secrets the run holds did not finish within the salvage's bound of %s, so it is not pushed (%v). Its verified commit %s waits in the run's clone, which the Builder's next run spares", salvageTimeout, err, shortCommit(tip))
	}
	return fmt.Sprintf("the branch's commits could not be searched for the secrets the run holds, so it is not pushed: %v", err)
}

// block ends a run whose session ended on the work's own account, own saying
// how and ended in the run's words, with its commits pushed:
// the ticket blocked and its record's status the same, naming the pull
// request the round kept (attempt.pull), with a comment naming the cause
// once, the branch's commit, and the way on, and note last, in one commit. A
// person leaves it by `--status ready`, or by a close, and, where the session
// reached its budget, its turns, or its own time limit, or the run its bound
// (atCap), by `--gate-again`; the daemon judges nothing.
func (a *attempt) block(own, ended, note string) (Result, error) {
	ended = clipRunes(strings.TrimSpace(redact(printableLines(ended), a.secrets)), 4000, "...")
	// A declaration's words start with own's: the cause is said once.
	if rest, ok := strings.CutPrefix(ended, own); ok {
		ended = strings.TrimSpace(strings.TrimPrefix(rest, ":"))
	}
	// The stop's words, but where own says them already: the run's time
	// limit is the session's end.
	if a.ctx.Err() != nil && a.rec.SessionEnd != ticket.SessionTimeLimit {
		if ended != "" {
			ended = stopped(a.ctx) + ". " + ended
		} else {
			ended = stopped(a.ctx)
		}
	}
	why := own
	if ended != "" {
		why += ": " + ended
	}
	at := a.now()
	a.rec.EndedAt = &at
	id, branch, commit := a.rec.Ticket, a.rec.Branch, shortCommit(a.rec.VerifiedCommit)
	comment := blockedComment(a.rec, a.own.Machine, ended)
	if note != "" {
		comment += "\n" + note
	}
	a.rec.PRURL = a.pull
	if err := a.move([]string{ticket.StatusVerifying}, ticket.StatusBlocked, comment); err != nil {
		a.rec.PRURL = ""
		a.keep(ticket.StatusBlocked)
		return *a.res, fmt.Errorf("run %s of ticket %s ended blocked (%s), its branch %s at origin at %s, and the end could not be recorded (%v): the ticket is still %s; `saasy ticket update %s --status ready` returns it", a.rec.RunID, id, own, branch, commit, err, a.res.Status, id)
	}
	a.res.Status = ticket.StatusBlocked
	again := ""
	if atCap(a.rec.SessionEnd, a.rec.Outcome) {
		again = fmt.Sprintf(", or `saasy run %s --gate-again` judges its commit as it stands, with no new session", id)
	}
	return *a.res, fmt.Errorf("run %s of ticket %s ended blocked: %s. Its branch %s is at origin at %s; `saasy ticket update %s --status ready` continues it%s", a.rec.RunID, id, why, branch, commit, id, again)
}

// blockedComment is the comment a blocked end leaves on its ticket, the run's
// rec ended on machine: the cause as ownWords says it, once, then detail, the
// run's own words for the end with the cause's taken off their front; the
// branch's commit at origin, the way on, the gate-again beside it after a cap
// it takes up (atCap), and what the session left
// uncommitted, and after a spec-question how a person answers it
// (questionLine). FailDead writes it from this machine's copy when the run's
// own write of it failed, with no words of the run's: the detail is then what
// the record holds, the Builder's declared reason with its question, and the
// session's last message.
func blockedComment(rec *ticket.RunRecord, machine, detail string) string {
	why := ownWords(rec.SessionEnd, rec.Outcome)
	if why == "" {
		why = "the session ended on the work's own account"
	}
	if detail == "" {
		var held []string
		switch q := rec.Question; {
		case q != nil:
			held = append(held, rec.Declared+" on "+q.Statement+": "+q.Text)
		case rec.Declared != "":
			held = append(held, rec.Declared)
		}
		if rec.LastMessage != "" {
			held = append(held, "its last message: "+rec.LastMessage)
		}
		detail = strings.Join(held, "; ")
	}
	if detail != "" {
		why += ": " + detail
	}
	// A cap of the work's own, its budget, its turns, its session's own time
	// limit, or the run's bound, leaves a commit no gate has judged, which a
	// person may send to the gate as it stands.
	again := ""
	if atCap(rec.SessionEnd, rec.Outcome) && rec.Pushed {
		again = fmt.Sprintf(" Or `saasy run %s --gate-again` judges the commit %s as it stands, with no new session.", rec.Ticket, shortCommit(rec.VerifiedCommit))
	}
	return fmt.Sprintf("Run %s ended blocked on %s: %s. The branch %s is at origin at %s. `saasy ticket update %s --status ready` continues the branch; a comment before it is the Builder's input.", rec.RunID, machine, why, rec.Branch, shortCommit(rec.VerifiedCommit), rec.Ticket) + again + uncommittedLine(rec.Uncommitted) + questionLine(rec)
}

// originLine is the line a comment on a run's ticket names the branch at
// origin in, when the record says pushed, and "" otherwise: what the session
// committed is not lost with the failure.
func originLine(rec *ticket.RunRecord) string {
	if !rec.Pushed {
		return ""
	}
	return fmt.Sprintf("\nThe branch %s is at origin at %s.", rec.Branch, shortCommit(rec.VerifiedCommit))
}

// redact takes the secrets the run holds now out of s: the redaction a
// ticket.LatestPull is handed, so that a head's names are cut after it.
func (a *attempt) redact(s string) string { return redact(s, a.secrets) }

// said is what the run says of Collect's error err: a refusal's words of the
// Builder's (vcs.Refusal), each with the run's secrets taken out and only
// then cut to its bound, and any other error as it is.
func (a *attempt) said(err error) string { return refusalSaid(err, a.secrets) }

// refusalSaid is attempt.said with the secrets held named.
func refusalSaid(err error, secrets []held) string {
	var refusal *vcs.Refusal
	if errors.As(err, &refusal) {
		return refusal.Said(func(s string, max int) string { return clipRunes(redact(s, secrets), max, "...") })
	}
	return err.Error()
}

// fail ends the run as failed: the stage and the reason in the run's record,
// a comment on the ticket, the ticket moved to failed, all in one commit. The
// clone is kept for the Chief to look at; the verified commit, when there is
// one, stays in the daemon's checkout, and a failure at collect that has one
// says that --gate-again takes it up. The run retries nothing itself: a
// daemon that started it, or adopted it, judges the failure from the record
// (Judge).
func (a *attempt) fail(stage, reason string) (Result, error) {
	return a.failSaying(stage, reason, true, "")
}

// failBack is fail for a session that committed nothing: a round whose
// session the machine cut short (sentBack) returns its ticket to the status
// its claim took it from (attempt.back), its round left as it is, its record
// failed with its continued_commit and no verified commit, and the pull
// request the round kept on it (attempt.pull), so that the poll watches the
// ticket and the next run goes on inside the same round from the same commit.
// Any other end fails as a first run's does and waits (Judge): the work's
// own, an untrusted one, and a success with nothing committed; a round's
// record names the pull request it kept all the same, as every end of a round
// does, and its comment names the way on. A success's failure carries no
// stop's cause, though a stop came during its collect: the collect finished
// and found nothing to judge, so the stop cut nothing short, and the
// judgement's interrupt row would try it again.
func (a *attempt) failBack(stage, reason string) (Result, error) {
	cause := a.taken().cause
	if a.back == "" || !sentBack(a.rec.SessionEnd) {
		if a.rec.SessionEnd == ticket.SessionSuccess {
			cause = ""
		}
		return a.ending(stage, reason, endAs{origin: true, note: a.waysOn(stage), cause: cause, pull: a.pull})
	}
	return a.ending(stage, reason, endAs{origin: true, back: a.back, cause: cause, pull: a.pull})
}

// sentBack reports whether a session that ended as end, a session_end, with
// nothing committed sends its round's ticket back to where its claim took it
// from: the machine's own ends, the vendor's and an interrupt's, alone.
func sentBack(end string) bool {
	return end == ticket.SessionServer || end == ticket.SessionInterrupt
}

// waysOn is the last line of the failure's comment of a round that committed
// nothing and waits for a person, failed at stage, "" for any other run: a
// person's ready continues the branch; and where the round found nothing new
// at collect on a capped run's commit (attempt.onCap), a gate-again judges
// that commit as it stands. It names no in_review, after a review round too:
// where the round kept no pull request its record names none, and the poll
// leaves alone a ticket whose latest record names none.
func (a *attempt) waysOn(stage string) string {
	if a.back == "" {
		return ""
	}
	ways := fmt.Sprintf("The ticket waits for a person: `saasy ticket update %s --status ready` continues the branch from %s.", a.rec.Ticket, shortCommit(a.rec.ContinuedCommit))
	if a.onCap && stage == StageCollect {
		ways += fmt.Sprintf(" Or `saasy run %s --gate-again` judges the commit %s as it stands, with no new session.", a.rec.Ticket, shortCommit(a.rec.ContinuedCommit))
	}
	return ways
}

// failSaying is fail, with what its comment on the ticket says beside the
// reason: origin, whether it names the branch at origin when the record says
// pushed, which a host that has just answered another head for the branch
// leaves off; and note, a last line that the failure on the record does not
// hold, a warning that changes nothing of it. The record names the pull
// request the run had (attempt.pull), as every end of a round names it, and
// the end is told a push origin refused under its lease (attempt.leased).
func (a *attempt) failSaying(stage, reason string, origin bool, note string) (Result, error) {
	return a.ending(stage, reason, endAs{origin: origin, note: note, cause: a.taken().cause, pull: a.pull, leased: a.leased})
}

// stopTaken is the run's stop as an end takes it before it asks the host
// anything best effort: its words and its cause as the record says it
// (failure.cause), both "" while the run's context has not ended (taken), so
// that a deadline crossed during the ask changes nothing of the failure's
// cause.
type stopTaken struct{ said, cause string }

// taken is the run's stop now.
func (a *attempt) taken() stopTaken {
	if a.ctx.Err() == nil {
		return stopTaken{}
	}
	return stopTaken{said: stopped(a.ctx), cause: stopCause(a.ctx)}
}

// endAs is what a failure's end writes beside its stage and reason (ending):
// origin, whether its comment names the branch at origin where the record
// says pushed, which a host that has just answered another head for the
// branch leaves off; note, a last line that the failure on the record does
// not hold; back, the status a round's ticket is returned to (failBack), ""
// for failed; cause, the stop's cause as the end took it (taken), "" where
// none had come or where a stop that came cut nothing short; pull, the
// pull request the record names (pr_url), "" for none; and leased, a push
// origin refused under its lease, whose commit no gate-again takes up
// (deletedSince, originHolds), so that no way on names one.
type endAs struct {
	origin            bool
	note, back, cause string
	pull              string
	leased            bool
}

// ending is failSaying, with the ticket moved to failed, or to e.back where it
// is not "" (failBack), as e says. The reason says a stop that came, though
// e.cause does not, as block says it.
func (a *attempt) ending(stage, reason string, e endAs) (Result, error) {
	// Redacted before it goes anywhere: the record, the ticket, the terminal.
	// In this order: made printable first, since that takes characters out
	// and could join the halves of a secret the search had passed; cut to
	// length last, since a cut could leave most of one.
	reason = clipRunes(strings.TrimSpace(redact(printableLines(reason), a.secrets)), 4000, "...")
	// A failure the run's stop caused says which stop in its record too
	// (e.cause), for the daemon's judgement, which reads no text (Judge).
	if a.ctx.Err() != nil {
		reason = stopped(a.ctx) + ". " + reason
	}
	if reason == "" {
		reason = "no reason was given"
	}
	// The commit is verified and nothing has judged it: --gate-again takes it
	// up, as it takes up the commit of a failed push, once the
	// ticket stands failed or verifying. The reason stored says that and
	// tells nobody what to do, whether or not the failure reaches the records:
	// a failure of a daemon's child that could not be written is written by
	// the daemon from this machine's copy, reason and all (FailDead), and the
	// daemon then owes the gate-again itself (Judge), so an instruction
	// stored here would be false in the records, and a gate-again by hand
	// racing the daemon's would spend its retry. The way on for a person is
	// in the error returned below.
	offer := againAtCollect(stage, a.rec.VerifiedCommit)
	stored := reason
	if offer {
		stored = fmt.Sprintf("%s. Its commit %s is verified and kept: `saasy run %s --gate-again` takes it up once the ticket stands failed or verifying, and judges it, pushes it, and opens its pull request with no new session", strings.TrimSuffix(reason, "."), shortCommit(a.rec.VerifiedCommit), a.rec.Ticket)
	}
	ended := a.now()
	a.rec.EndedAt = &ended
	a.rec.Failure = &ticket.RunFailure{Stage: stage, Reason: stored, Cause: e.cause}
	comment := fmt.Sprintf("Run %s failed at %s on %s: %s", a.rec.RunID, stage, a.own.Machine, stored)
	if e.origin {
		comment += originLine(a.rec)
	}
	comment += a.leftUncommitted()
	if e.note != "" {
		comment += "\n" + e.note
	}
	comment += questionLine(a.rec)
	from := []string{ticket.StatusClaimed, ticket.StatusInProgress, ticket.StatusVerifying}
	back := e.back
	a.rec.PRURL = e.pull
	var err error
	if back == "" {
		err = a.move(from, ticket.StatusFailed, comment)
	} else {
		comment += fmt.Sprintf("\nThe ticket is %s again, in the same round: the branch %s is at origin at %s, where this round found it, and the next run goes on from there.", back, a.rec.Branch, shortCommit(a.rec.ContinuedCommit))
		err = a.write(func(ctx context.Context, comment string) error {
			_, err := a.own.TransitionBack(ctx, a.rec.Ticket, from, back, comment, a.rec)
			return err
		}, comment)
	}
	a.res.Failure = a.rec.Failure
	if err != nil {
		// The records do not say so, but this machine knows the run failed, and
		// where: its own copy of the record does, with the reason stored above;
		// a failure the daemon writes from it moves the ticket to failed, which
		// names no pull request (FailDead).
		a.rec.PRURL = ""
		a.keep(ticket.StatusFailed)
		how := fmt.Sprintf("return it with `saasy ticket update %s --status ready`", a.rec.Ticket)
		switch {
		case a.rec.VerifiedCommit == "" || e.leased || (!contains(againStages, stage) && !againAtCollect(stage, a.rec.VerifiedCommit)):
		case a.res.Status == ticket.StatusVerifying:
			how += fmt.Sprintf(", or have its verified commit judged again with `saasy run %s --gate-again`", a.rec.Ticket)
		default:
			// Failed at collect with its move to verifying not written either: a
			// gate-again takes up a ticket that is failed or verifying.
			how += fmt.Sprintf(", or set it failed with `saasy ticket update %s --status failed` and have its verified commit judged again with `saasy run %s --gate-again`", a.rec.Ticket, a.rec.Ticket)
		}
		return *a.res, fmt.Errorf("run %s of ticket %s failed at %s: %s. The failure itself could not be recorded (%v): the ticket is still %s, so %s", a.rec.RunID, a.rec.Ticket, stage, reason, err, a.res.Status, how)
	}
	if back != "" {
		a.res.Status = back
		return *a.res, fmt.Errorf("run %s of ticket %s failed at %s: %s. The ticket is %s again for its next run, inside its round, which continues %s at %s", a.rec.RunID, a.rec.Ticket, stage, stored, back, a.rec.Branch, shortCommit(a.rec.ContinuedCommit))
	}
	a.res.Status = ticket.StatusFailed
	return *a.res, fmt.Errorf("run %s of ticket %s failed at %s: %s", a.rec.RunID, a.rec.Ticket, stage, stored)
}

// runFiles are the templates a run is shaped by.
type runFiles struct {
	preset policy.Preset
	hooks  []byte
	// instructions is the Builder's instructions, rendered for the Builder:
	// the rules a run is given are none of them, and are read apart.
	instructions string
	levels       []byte
	// ticket is the project's ticket template, rendered for the Builder,
	// which the run puts into the ticket skill; budgets the size
	// budgets its hook reads from the run directory.
	ticket  []byte
	budgets []byte
	sources ticket.RunSources
	// fromCharter names the files of them that are the project's own, read
	// from its charter, as `saasy templates list` names them.
	fromCharter []string
}

// given is a run's rules as its instructions take them.
func given(r charter.BuilderRules) runner.Rules {
	return runner.Rules{Default: r.Default, Project: r.Project, Safety: r.Safety}
}

// instructed is spec, all that a real run or a shadow knows of its
// instructions before its claim, with what its launcher adds to them
// (runner.Instructor): the launch writes them from the same, so they are held
// to their cap here, and a run past it is refused. files are the run's files,
// and fixed is whether its rules are a past run's, which no change made now
// shortens; the refusal offers what the project can shorten by both.
func (d *Driver) instructed(spec runner.RunSpec, files runFiles, fixed bool) (runner.RunSpec, error) {
	if launcher, ok := d.Launcher.(runner.Instructor); ok {
		var err error
		if spec, err = launcher.Instructed(spec); err != nil {
			return spec, err
		}
	}
	own, err := skill.Load(d.Paths.StudioSkillDirs(d.Project, config.RoleBuilder))
	if err != nil {
		return spec, err
	}
	spec.Shortens = runner.Shortens{Instructions: slices.Contains(files.fromCharter, templates.BuilderFile), Skills: len(own) > 0, Rules: !fixed}
	return spec, runner.CheckInstructions(spec, spec.SkillList)
}

// loadFiles reads the Builder's preset, the hooks, the Builder's instructions,
// and the risk levels, each from the project's charter when it overrides it and
// from the binary otherwise, and says for the record which it was. set are
// the charter's templates, of the commit the run opened.
func (d *Driver) loadFiles(set templates.Set, ticketPrefix, name string, b config.Builder, repoName string, limits config.Limits) (runFiles, error) {
	var f runFiles
	from := func(file string) (string, error) {
		_, source, err := templates.Read(set, file)
		if source == templates.SourceCharter {
			f.fromCharter = append(f.fromCharter, file)
		}
		return string(source), err
	}
	var err error
	if f.preset, err = policy.LoadPreset(set, b.Policy); err != nil {
		return f, fmt.Errorf("builder %s: %w", name, err)
	}
	f.sources.Preset = f.preset.Name
	if f.sources.PresetFrom, err = from(templates.PresetDir + f.preset.Name + templates.PresetSuffix); err != nil {
		return f, err
	}
	if f.hooks, err = templates.Render(set, templates.HooksFile, templates.Data{}); err != nil {
		return f, renderError(err)
	}
	if f.sources.HooksFrom, err = from(templates.HooksFile); err != nil {
		return f, err
	}
	data := templates.Data{
		Project: d.Project, TicketPrefix: ticketPrefix, Repo: repoName,
		Builder: templates.Builder{Name: name, Kind: b.Kind, Remote: b.Remote, Harness: b.Harness, Policy: b.Policy, MaxDiffLines: limits.MaxDiffLines},
	}
	if f.instructions, err = templates.BuilderInstructions(set, data); err != nil {
		return f, renderError(err)
	}
	if f.sources.ProtocolFrom, err = from(templates.BuilderFile); err != nil {
		return f, err
	}
	if f.levels, _, err = templates.Read(set, riskLevelsFile); err != nil {
		return f, err
	}
	if f.sources.LevelsFrom, err = from(riskLevelsFile); err != nil {
		return f, err
	}
	if f.ticket, err = templates.Render(set, templates.TicketFile, data); err != nil {
		return f, renderError(err)
	}
	if f.sources.TicketFrom, err = from(templates.TicketFile); err != nil {
		return f, err
	}
	if f.budgets, _, err = templates.Read(set, templates.BudgetsFile); err != nil {
		return f, err
	}
	if f.sources.BudgetsFrom, err = from(templates.BudgetsFile); err != nil {
		return f, err
	}
	return f, nil
}

// renderError is a template's own error as loadFiles returns it, written out
// (cli.WrittenOut): the template engine quotes the template's text where it
// fails, a charter's among them, and the charter's check renders with the
// Builder's diff limit and never a ticket's own, so a template that fails
// only there reaches `saasy run` unchecked.
func renderError(err error) error {
	return errors.New(cli.WrittenOut(err.Error()))
}

// checkTesting refuses a run whose base commit holds gate settings the gate
// could not use, naming the file read: gate.File, or gate.FrontMatterFile on
// a base that has no gate.File. The gate reads its commands from the base
// commit, so no branch can mend that file: the session would spend its whole
// budget and then fail at the gate, every time, until the file is fixed on
// the base branch. A base commit with neither file is fine: the gate then
// runs no command and says so.
//
// It returns the settings as the gate will read them, empty for a base commit
// that has none.
func checkTesting(ctx context.Context, repo vcs.BuilderRepo, base string) (gate.Settings, error) {
	// The gate's own reading, which it holds a branch's copy to as well, so
	// that a copy the gate passed is never one refused here.
	s, err := gate.ReadTesting(ctx, repo, base)
	fix := fmt.Sprintf("The gate reads this file from the base commit, so a Builder's branch cannot fix it: fix it on %s itself, then run the ticket", baseBranch)
	var refused *gate.TestingRefusal
	switch {
	case err == nil:
		return s, nil
	case !errors.As(err, &refused), refused.Why == gate.RefusedNotAFile, refused.Why == gate.RefusedOverBound:
		return gate.Settings{}, fmt.Errorf("%s at the base commit %s cannot be read: %w. %s", s.File, shortCommit(base), err, fix)
	case refused.Why == gate.RefusedGateOnly:
		return s, fmt.Errorf("%s at the base commit %s lists gate_only tests, a tier the gate does not have: the gate would fail every run. Empty the list on %s itself, then run the ticket", s.File, shortCommit(base), baseBranch)
	default:
		return s, fmt.Errorf("%s at the base commit %s cannot be used by the gate: %w. %s", s.File, shortCommit(base), err, fix)
	}
}

// closable is the protected files a session's boundary closes one by one, a
// real run's and a shadow's alike: a name no rule can carry is left out, and
// said, since the launch would refuse the whole list for it, after the claim;
// and none past policy.MaxProtected, the protected tests and the outside's
// together, said, naming what listed them (protectedBy). The gate still fails
// a branch that changes any of them without an allowance.
func closable(protected []string, file string, warn func(format string, args ...any)) []string {
	closable := protected[:0:0]
	for _, file := range protected {
		if err := policy.ProtectedName(file); err != nil {
			warn("%s: this session is not held to it while it runs; the gate still fails a branch that changes it without an allowance", printable(err.Error()))
			continue
		}
		closable = append(closable, file)
	}
	if len(closable) > policy.MaxProtected {
		warn("%s protects %d files, and a session's boundary closes at most %d one by one: this session is not held to them while it runs. The gate still fails a branch that changes one without an allowance", file, len(closable), policy.MaxProtected)
		return nil
	}
	return closable
}

// protectedBy names what lists a session's closed files for closable's
// warning: the settings file, and the charter's outside_test_paths where the
// Builder names any.
func protectedBy(file string, b config.Builder) string {
	if len(b.OutsideTestPaths) == 0 {
		return file
	}
	return file + " with the charter's outside_test_paths"
}

// protectedFiles lists the files of the base commit that this ticket's
// session may not change: the ones the repo's `protected` patterns cover and
// the ones under the Builder's outside_test_paths, less the ones the ticket's
// allowance names (gate.Testing.ClosedFiles). A repo that protects nothing
// costs no listing.
func protectedFiles(ctx context.Context, repo vcs.BuilderRepo, base string, testing gate.Testing, outside, allowance []string) ([]string, error) {
	if len(testing.Protected) == 0 && len(outside) == 0 {
		return nil, nil
	}
	files, err := repo.FilesAt(ctx, base)
	if err != nil {
		return nil, fmt.Errorf("listing the files of the base commit %s, to find the protected tests: %w", shortCommit(base), err)
	}
	return testing.ClosedFiles(files, outside, allowance), nil
}

// describeGate names what a failed gate found, in one line.
func describeGate(report gate.Report) string {
	var parts []string
	for _, r := range report.Results {
		if !r.Passed && !r.Skipped {
			parts = append(parts, r.Check+": "+r.Detail)
		}
	}
	if len(parts) == 0 {
		return "the gate did not pass and named no failed check; its files are in " + report.Dir
	}
	return "the gate failed " + strings.Join(report.Failed(), ", ") + ". " + strings.Join(parts, " | ")
}

// AuthorName and AuthorEmail are the git identity of a Builder's commits: the
// same form the records use for what a Builder writes (ticket.BuilderAuthor),
// so one search finds a Builder's words in both, and an address that is no
// one's.
func AuthorName(builder string) string { return ticket.BuilderAuthor(builder) }

func AuthorEmail(builder string) string { return builder + "@builders.saasy.invalid" }

// newRunID returns a fresh run ID: a random UUID, lowercase, which the vendor
// takes as its session ID.
func newRunID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("making a run ID: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}

// newToken returns a fresh bridge token for one run.
func newToken() (runner.Secret, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("making the run's bridge token: %w", err)
	}
	return runner.Secret(hex.EncodeToString(b[:])), nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// blueprintsOf returns the studio's blueprints folder, the one folder of the
// studio a session may read, or "" for a studio that has none.
//
// It must be a folder at its own place. The studio is written by the
// Architect's session and pulled from its remote, and the launcher opens to
// the session whatever this path leads to: a link here would open its
// target, a folder under the home directory as readily as any other. Links
// inside the folder open nothing: the sandbox judges a file by where it
// really is.
func blueprintsOf(p config.Paths, project string) (string, error) {
	dir := p.Blueprints(project)
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("the studio's blueprints folder: %w", err)
	}
	refusal := fmt.Errorf("%s is not a folder at its own place in the studio (a link, or a file, is there): a session is given the studio's blueprints to read, and would be given whatever that leads to. Make it a real folder, then run the ticket", dir)
	if !info.IsDir() {
		return "", refusal
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("the studio's blueprints folder: %w", err)
	}
	studio, err := filepath.EvalSymlinks(p.Studio(project))
	if err != nil {
		return "", fmt.Errorf("the studio: %w", err)
	}
	if real != filepath.Join(studio, blueprintsDir) {
		return "", refusal
	}
	return dir, nil
}

// askHost asks the code host what a run asks before its claim: who the run
// is there (refused when the host will not have it at all), a credential for
// this stage, whether that credential sees the repository, and whether the
// host holds the rule that keeps the run's identity from merging into the
// base branch. The credential is returned so that the run holds it
// as a secret; the next stage asks for its own. So is the
// run's own login on the host, which a round's review is told from.
//
// A rule held is said once, in the progress. One not held or not confirmed is
// the weaker mode: a warning naming the host, the mode, and the lines, and a
// refusal for a daemon's run of a Builder whose charter entry does not allow
// it (allowed); a run typed by hand goes on.
func (d *Driver) askHost(ctx context.Context, runID string, host codehost.Host, repo codehost.Repo, builder string, allowed bool, warn func(string, ...any)) (codehost.Credential, ruled, string, error) {
	who, err := host.Identity(ctx, repo)
	if err != nil {
		return codehost.Credential{}, ruled{}, "", err
	}
	d.say("run %s: on %s as %s, in %s mode", runID, repo.Host, who.Login, who.Mode)
	cred, err := host.Credential(ctx, repo)
	if err != nil {
		return codehost.Credential{}, ruled{}, "", err
	}
	if err := host.CheckAccess(ctx, repo, cred); err != nil {
		return codehost.Credential{}, ruled{}, "", err
	}
	rule, err := host.CheckRule(ctx, repo, baseBranch)
	if err != nil {
		return codehost.Credential{}, ruled{}, "", err
	}
	lines := printable(strings.Join(rule.Lines(), "; "))
	if rule.State == codehost.RuleHeld {
		d.say("run %s: %s holds the rule that keeps %s from merging into %s: %s", runID, repo.Host, who.Login, baseBranch, lines)
		return cred, ruled{rule: rule}, who.Login, nil
	}
	r := ruled{rule: rule, lines: lines, weaker: fmt.Sprintf("%s did not enforce, against the run's identity in %s mode, a rule that keeps it from merging into %s (%s)", repo.Host, who.Mode, baseBranch, strings.ReplaceAll(rule.State, "_", " "))}
	said := fmt.Sprintf("the weaker mode: %s: %s", r.weaker, lines)
	if d.Unattended && !allowed {
		return codehost.Credential{}, ruled{}, "", fmt.Errorf("%s. The daemon starts a run of builder %s in the weaker mode only when its entry in the charter says so: unattended_in_weaker_mode = true under [builders.%s] in charter.toml, then `saasy charter sync`. A run started by hand goes on with this warning", said, builder, builder)
	}
	warn("%s", said)
	return cred, r, who.Login, nil
}

// ruled is the code host's rule as the run read it before its claim.
type ruled struct {
	rule codehost.Rule
	// weaker is the one line the pull request's body carries in the weaker
	// mode, naming the host, the mode, and the state; "" when the rule is
	// held. The ticket's comment at in_review carries it with lines, what
	// was read, as the run's warning does.
	weaker string
	lines  string
}

// record is the rule as the run's record keeps it.
func (r ruled) record() *ticket.RunRule {
	return &ticket.RunRule{State: r.rule.State, Lines: r.rule.Lines()}
}

// reach is the Builder's repository as the run's git calls reach it on its
// code host: at the URL the host gives, with the header of a
// credential asked for before each call, handed to hold so that the run
// holds it as a secret.
func reach(host codehost.Host, repo codehost.Repo, hold func(codehost.Credential)) vcs.Origin {
	return func(ctx context.Context) (vcs.Reach, error) {
		cred, err := host.Credential(ctx, repo)
		if err != nil {
			return vcs.Reach{}, err
		}
		hold(cred)
		return at(host, repo, cred)(ctx)
	}
}

// at is reach with the credential the stage was handed, and when the host
// minted it, which a fetch the host refuses in the credential's first
// seconds is tried again by.
func at(host codehost.Host, repo codehost.Repo, cred codehost.Credential) vcs.Origin {
	return func(context.Context) (vcs.Reach, error) {
		url, header, err := host.GitRemote(repo, cred)
		return vcs.Reach{URL: url, Header: header.Reveal(), Minted: cred.Minted}, err
	}
}

// holding is secrets with cred's token among them, for the run that was
// handed it: scrubbed from what the run records and searched for in what it
// pushes. A token held already, as a token mode's is, is not added twice.
func holding(secrets []held, cred codehost.Credential) []held {
	for _, s := range secrets {
		if s.value == cred.Token {
			return secrets
		}
	}
	return append(secrets, held{"the installation token minted for this run", cred.Token})
}

// CodeHost is the Driver's Host for real runs: the repository is read out of
// the Builder's remote, its host is looked up in the machine's hosts table,
// and the adapter for the host's kind and mode is made with the secret the
// mode needs, over saasy's own client, whose requests name saasy at version.
// A host the table does not name is refused. Of the kinds and
// modes the table takes, GitHub on github.com is built, in token mode and in
// app mode; the GitLab adapter is not built yet. A gitlab host is refused here,
// which a run reaches before its claim and after Check has found the mode's
// secret set, so the table can be written and checked before it lands.
func CodeHost(version string) func(remote string, hosts map[string]config.Host, secrets Secrets) (codehost.Host, codehost.Repo, error) {
	return func(remote string, hosts map[string]config.Host, secrets Secrets) (codehost.Host, codehost.Repo, error) {
		repo, err := codehost.ParseRemote(remote)
		if err != nil {
			return nil, codehost.Repo{}, err
		}
		h, err := HostIn(hosts, repo.Host, "the remote "+remote)
		if err != nil {
			return nil, repo, err
		}
		host, err := gitHub(repo.Host, h, secrets, version)
		if err != nil {
			return nil, repo, fmt.Errorf("the remote %s is on %s, %w", remote, repo.Host, err)
		}
		return host, repo, nil
	}
}

// HostIn is the entry of the hosts table for host, on which what stands (the
// remote of a run's Builder, the pull request `saasy review` reads): refused,
// saying how the table names a host, when the table does not name it.
func HostIn(hosts map[string]config.Host, host, what string) (config.Host, error) {
	h, ok := hosts[host]
	if !ok {
		return config.Host{}, fmt.Errorf("%s is on %s, which the hosts table of this machine's config does not name (it names %s): add a [hosts.%q] table with its kind and identity to the config. A config with no hosts table names %s alone, in %s mode. The name must be the real host's as the remote URL carries it, not an ssh alias from ~/.ssh/config: a remote written with an alias is written again with the host's own name", what, host, strings.Join(config.HostNames(hosts), ", "), host, config.GitHubCom, config.IdentityToken)
	}
	return h, nil
}

// AskApp is the daemon's check at start of a host of the table in app mode:
// GitHub is asked who the App is, with a JSON Web Token its key signs, and
// answers with its bot's login, or refuses the key.
func AskApp(version string, secrets Secrets) func(ctx context.Context, name string, h config.Host) (string, error) {
	return func(ctx context.Context, name string, h config.Host) (string, error) {
		host, err := gitHub(name, h, secrets, version)
		if err != nil {
			return "", err
		}
		return host.AppLogin(ctx)
	}
}

// HostFor is the daemon's poll's adapter for host name of the table, whose
// entry is h, made as a run makes its own, with the secret its mode needs;
// a codehost.ConfigError or a codehost.KeyRefusedError when it
// cannot be made.
func HostFor(version string, secrets Secrets) func(name string, h config.Host) (codehost.Host, error) {
	return func(name string, h config.Host) (codehost.Host, error) {
		host, err := gitHub(name, h, secrets, version)
		if err != nil {
			return nil, err
		}
		return host, nil
	}
}

// AskReviewer is the daemon's check at start of the reviewer App a github
// host of the table names (codehost.GitHubReviewer.AtStart), made with the
// reviewer's key the daemon holds.
func AskReviewer(version string, secrets Secrets) func(ctx context.Context, name string, h config.Host) (codehost.ReviewerSeen, error) {
	return func(ctx context.Context, name string, h config.Host) (codehost.ReviewerSeen, error) {
		r, err := gitHubReviewer(name, h, secrets, version)
		if err != nil {
			return codehost.ReviewerSeen{}, err
		}
		return r.AtStart(ctx)
	}
}

// ReviewerFor is the daemon's poll's reviewer App for host name of the
// table, whose entry is h, made with the reviewer's key the daemon holds; a
// codehost.ConfigError or a codehost.KeyRefusedError when it cannot be made.
func ReviewerFor(version string, secrets Secrets) func(name string, h config.Host) (codehost.Reviewer, error) {
	return func(name string, h config.Host) (codehost.Reviewer, error) {
		r, err := gitHubReviewer(name, h, secrets, version)
		if err != nil {
			return nil, err
		}
		return r, nil
	}
}

// gitHubReviewer is the reviewer App of host name, whose entry h names it,
// held to the hosts gitHub serves.
func gitHubReviewer(name string, h config.Host, secrets Secrets, version string) (*codehost.GitHubReviewer, error) {
	if err := served(name, h); err != nil {
		return nil, err
	}
	r, err := codehost.NewGitHubReviewer(h.ReviewerAppClientID, secrets.GitHubReviewerKey, version)
	if err != nil {
		return nil, fmt.Errorf("a %s host's reviewer App in the hosts table, and %w", h.Kind, err)
	}
	return r, nil
}

// served refuses host name of the table, whose entry is h, where saasy's
// GitHub adapter cannot serve it: a codehost.ConfigError, the table's entry
// being the reason.
func served(name string, h config.Host) error {
	switch {
	case h.Kind == config.HostGitLab:
		return &codehost.ConfigError{Reason: fmt.Sprintf("a %s host in the hosts table: the GitLab adapter is not built yet", h.Kind)}
	case h.Kind != config.HostGitHub || (h.Identity != config.IdentityToken && h.Identity != config.IdentityApp):
		return &codehost.ConfigError{Reason: fmt.Sprintf("a %q host in %q mode in the hosts table, which saasy does not serve", h.Kind, h.Identity)}
	case name != codehost.GitHubHost:
		return &codehost.ConfigError{Reason: fmt.Sprintf("a %s host in the hosts table: saasy's GitHub adapter talks to %s's API alone, and a GitHub Enterprise Server is not built yet", h.Kind, codehost.GitHubHost)}
	}
	return nil
}

// gitHub is the adapter for host name of the table, whose entry is h, with
// the secret its mode needs; an error for a host it cannot serve says why,
// and is a codehost.ConfigError when the table's entry is the reason.
func gitHub(name string, h config.Host, secrets Secrets, version string) (*codehost.GitHub, error) {
	if err := served(name, h); err != nil {
		return nil, err
	}
	var host *codehost.GitHub
	var err error
	if h.Identity == config.IdentityApp {
		host, err = codehost.NewGitHubApp(h.AppClientID, secrets.GitHubAppKey, version)
	} else {
		host, err = codehost.NewGitHub(secrets.GitHub, version)
	}
	if err != nil {
		return nil, fmt.Errorf("a %s host in %s mode in the hosts table, and %w", h.Kind, h.Identity, err)
	}
	return host, nil
}

// pinned checks the machine's pin and returns the versions it names for a
// run on harness, for the run's record: the vendor CLI, the sandbox runtime,
// and the interpreter the runtime runs under are the pinned files or the run
// is refused. The record names the harness's own CLI under its own name,
// claude for Claude Code and codex for Codex, and never the other's: a Codex
// run names no claude, and one on a pin with no Codex, a gate judged again
// that starts none, names no codex either. The runtime is srt and its
// interpreter node, whatever the harness. A Driver with no pin checks nothing
// and names none.
func (d *Driver) pinned(harness string) (map[string]string, error) {
	if d.Pin == nil {
		return nil, nil
	}
	if d.VerifyPin == nil {
		return nil, errors.New("the run was given a pin and no way to check it; a pin that is not checked holds nothing")
	}
	if err := d.VerifyPin(*d.Pin); err != nil {
		return nil, err
	}
	versions := map[string]string{"srt": d.Pin.Runtime.Version, "node": d.Pin.Node.Version}
	switch {
	case harness != config.VendorCodex:
		versions["claude"] = d.Pin.Claude.Version
	case d.Pin.Codex != nil:
		versions["codex"] = d.Pin.Codex.Version
	}
	return versions, nil
}

// versions are the tools a run uses, for its record: what the tools
// themselves answer, and over that what the pin names.
func (d *Driver) versions(ctx context.Context, pinned map[string]string) map[string]string {
	versions := map[string]string{}
	if d.Versions != nil {
		for name, version := range d.Versions(ctx) {
			versions[name] = version
		}
	}
	for name, version := range pinned {
		versions[name] = version
	}
	return versions
}

// ToolVersions names the tools a run uses that the pin does not: saasy, and
// git, which is asked. The vendor CLI, the sandbox runtime, and its
// interpreter are the pin's: none of them is started outside a run to
// be asked. The code host is reached by saasy's own client, which is saasy's
// version. A git that does not answer is recorded as unknown; the
// run finds out soon enough if it is missing.
func ToolVersions(saasy string) func(ctx context.Context) map[string]string {
	return func(ctx context.Context) map[string]string {
		versions := map[string]string{"saasy": saasy}
		if v, err := vcs.Version(ctx); err == nil {
			versions["git"] = strings.TrimPrefix(v, "git version ")
		} else {
			versions["git"] = "unknown"
		}
		return versions
	}
}
