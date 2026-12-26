package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// A gate runs a ticket's tests with its change and never without it, so a test
// that proves nothing passes it. After the merge, the fail-to-pass check runs
// the tests on the code from before the change (gate.Gate.RunOnBase), where
// at least one should fail. Look tells whether a ticket needs the check.
// Check runs it and keeps its verdict (FailToPassVerdict). Nothing in saasy
// starts either yet.

// BaseRunner is the gate as the check uses it; *gate.Gate is it.
type BaseRunner interface {
	RunOnBase(ctx context.Context, spec gate.Spec) (gate.BaseReport, error)
}

// FailToPass checks a project's merged tickets on this machine. It holds no
// secret, asks no host, and writes nothing to the records.
type FailToPass struct {
	Paths   config.Paths
	Config  *config.Config
	Charter *charter.Charter
	// Records are the project's records, and Machine is this machine's name in
	// them.
	Records ticket.Store
	Machine string
	Gate    BaseRunner
	// Warn says what stops nothing; nil says it to no one.
	Warn func(format string, args ...any)

	// Replaced by tests, each its own default when nil.
	now        func() time.Time
	newID      func() (string, error)
	appleTools func() (policy.AppleTools, error)
	lookOnBase func(ctx context.Context, repo gate.Repo, c vcs.Collected) (gate.BaseLook, error)
	bound      func(commands int, checkTimeout time.Duration) time.Duration
}

// FailToPassAnswer is what a look answers of a ticket.
type FailToPassAnswer string

const (
	// FailToPassNotMerged is a ticket no real run's record of which names its
	// merge.
	FailToPassNotMerged FailToPassAnswer = "not merged"
	// FailToPassJudged is one judged already: its verdict's file stands, or its
	// run's own gate ran the tests on the base (gate.OnBase).
	FailToPassJudged FailToPassAnswer = "judged already"
	// FailToPassSkip is one with nothing to judge, for FailToPassLook.Skip.
	FailToPassSkip FailToPassAnswer = "skipped"
	// FailToPassCannotJudge is one that nothing can judge here any more, for
	// FailToPassLook.Cannot.
	FailToPassCannotJudge FailToPassAnswer = "cannot be judged"
	// FailToPassDue is one to check.
	FailToPassDue FailToPassAnswer = "due"
	// FailToPassNotKnown is one a read of which failed, with FailToPassLook.Err:
	// a later look may tell.
	FailToPassNotKnown FailToPassAnswer = "not known now"
)

// FailToPassCannot is why a merged ticket cannot be judged.
type FailToPassCannot string

const (
	// CannotNoRun is no real run of the ticket on this machine whose gate
	// passed.
	CannotNoRun FailToPassCannot = "no run here whose gate passed"
	// CannotCopyGone is this machine's own copy of the run's record gone.
	CannotCopyGone FailToPassCannot = "the run's own copy of its record gone"
	// CannotNotHeld is a commit the daemon's checkout does not hold any more as
	// its branch's verified one.
	CannotNotHeld FailToPassCannot = "the commit no longer held as verified"
	// CannotNoBuilder is a run whose Builder the charter no longer has.
	CannotNoBuilder FailToPassCannot = "the run's builder not in the charter"
	// CannotSettings is gate settings at the base that cannot be used.
	CannotSettings FailToPassCannot = "the base's gate settings not usable"
)

// FailToPassLook is what a look answers of a ticket, with what stands beside
// the answer.
type FailToPassLook struct {
	Answer FailToPassAnswer
	Skip   gate.BaseSkip
	Cannot FailToPassCannot
	// Commands is how many test commands the check of a due ticket runs, and
	// Bound the time that check ends inside where each of its steps keeps its
	// own limit (FailToPass.Check).
	Commands int
	Bound    time.Duration
	// Err is the read that failed.
	Err error

	// run is the record the ticket is judged by, once the look found one, and
	// builder and spec what the check runs it with.
	run     *ticket.RunRecord
	builder config.Builder
	spec    gate.Spec
}

// Look answers whether merged ticket t needs the check. It goes by the real run
// of the ticket on this machine that started last among those whose gate
// passed, as this machine's own copy of its record has it: the records are
// written by every machine of the project, and a commit to run is taken from
// none of them. Where that copy is gone, the records can still say that the
// run's own gate judged the tests, since nothing is run by that answer. It
// reads the records, the charter, and the daemon's checkout, runs no command
// of the repository's, and writes nothing. A context that ends stops it
// between two reads.
func (f *FailToPass) Look(ctx context.Context, t *ticket.Ticket) FailToPassLook {
	unknown := func(err error) FailToPassLook { return FailToPassLook{Answer: FailToPassNotKnown, Err: err} }
	// First, so that a ticket with a verdict costs one read, and nothing in
	// the records hides its answer.
	switch v, err := ReadFailToPassVerdict(f.Paths, f.Charter.Project, t.ID); {
	case err != nil:
		return unknown(err)
	case v != nil:
		return FailToPassLook{Answer: FailToPassJudged}
	}
	runs, err := f.realRuns(ctx, t.ID)
	if err != nil {
		return unknown(err)
	}
	if !slices.ContainsFunc(runs, func(r *ticket.RunRecord) bool { return r.MergedCommit != "" }) {
		return FailToPassLook{Answer: FailToPassNotMerged}
	}
	rec, gone, err := f.judgedBy(ctx, t.ID, runs)
	cannot := func(why FailToPassCannot) FailToPassLook {
		return FailToPassLook{Answer: FailToPassCannotJudge, Cannot: why, run: rec}
	}
	switch {
	case err != nil:
		return unknown(err)
	case rec == nil:
		return cannot(CannotNoRun)
	case slices.ContainsFunc(rec.Gate, func(g ticket.GateResult) bool { return gate.OnBase(g.Check) }):
		return FailToPassLook{Answer: FailToPassJudged, run: rec}
	case gone:
		return cannot(CannotCopyGone)
	}
	builder, known := f.Charter.Builders[rec.Builder]
	if !known {
		return cannot(CannotNoBuilder)
	}
	spec, err := f.spec(t, rec, builder)
	if err != nil {
		return unknown(err)
	}
	// A checkout that is gone took with it every commit it held as verified,
	// and a run makes it again without them; and a record that names no commit
	// names none it could hold.
	_, err = os.Lstat(f.Paths.Checkout(f.Charter.Project, checkoutOf(builder)))
	if errors.Is(err, os.ErrNotExist) || rec.Branch == "" || rec.BaseCommit == "" || rec.VerifiedCommit == "" {
		return cannot(CannotNotHeld)
	}
	look := f.lookOnBase
	if look == nil {
		look = gate.LookOnBase
	}
	on, err := look(ctx, spec.Repo, spec.Collected)
	var notHeld *vcs.NotVerifiedError
	var refused *gate.TestingRefusal
	switch {
	case errors.As(err, &notHeld):
		return cannot(CannotNotHeld)
	case errors.As(err, &refused):
		return cannot(CannotSettings)
	case err != nil:
		return unknown(err)
	case on.Skip != "":
		return FailToPassLook{Answer: FailToPassSkip, Skip: on.Skip, run: rec}
	}
	return FailToPassLook{Answer: FailToPassDue, Commands: on.Commands, Bound: f.boundOf(on.Commands, spec.Limits.CheckTimeout), run: rec, builder: builder, spec: spec}
}

// realRuns are the records' real runs of ticket id. A run file that cannot be
// read or is not valid may be one of them, the merge's or the newest, so it is
// an error whose ticket it is not known to be.
func (f *FailToPass) realRuns(ctx context.Context, id string) ([]*ticket.RunRecord, error) {
	entries, err := os.ReadDir(f.Records.Runs())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("the records' runs cannot be listed: %w", err)
	}
	var runs []*ticket.RunRecord
	for _, e := range entries {
		name, isRun := strings.CutSuffix(e.Name(), ".json")
		if !isRun || e.IsDir() {
			continue
		}
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		r, err := f.Records.ReadRun(name)
		if err != nil {
			return nil, fmt.Errorf("a run's record cannot be read: %w", err)
		}
		if r.Ticket == id && !r.IsShadow() {
			runs = append(runs, r)
		}
	}
	return runs, nil
}

// judgedBy is the run ticket id is judged by: of runs, its real runs in the
// records, the one of this machine's that started last among those whose gate
// passed, nil where there is none. A run is this machine's where its own copy
// is here, whose word is then taken for all of it, or where the records name
// this machine. The copy of such a one can be gone, and rec is then the
// records' own: an earlier run is not judged in its place, since its commit is
// not the one that was merged.
func (f *FailToPass) judgedBy(ctx context.Context, id string, runs []*ticket.RunRecord) (rec *ticket.RunRecord, gone bool, err error) {
	for _, r := range runs {
		if !runIDRe.MatchString(r.RunID) {
			// No run of saasy's: a row kept by hand and brought in.
			continue
		}
		if ctx.Err() != nil {
			return nil, false, context.Cause(ctx)
		}
		own, err := kept(f.Paths, r.RunID)
		lost := errors.Is(err, os.ErrNotExist)
		switch {
		case lost && r.Machine != f.Machine:
			continue
		case lost:
			own = r
		case err != nil:
			return nil, false, fmt.Errorf("this machine's own copy of run %s's record cannot be read: %w", r.RunID, err)
		case own.Ticket != id || own.IsShadow():
			return nil, false, fmt.Errorf("this machine's own copy of run %s's record is not of a real run of ticket %s, as the records have it", r.RunID, id)
		}
		if len(own.Gate) == 0 || slices.ContainsFunc(own.Gate, func(g ticket.GateResult) bool { return !g.Passed }) {
			continue
		}
		if rec == nil || own.StartedAt.After(rec.StartedAt) || own.StartedAt.Equal(rec.StartedAt) && own.RunID > rec.RunID {
			rec, gone = own, lost
		}
	}
	return rec, gone, nil
}

// checkoutOf is the name of a Builder's repository's checkout, "" for a remote
// that names none, which spec refuses.
func checkoutOf(builder config.Builder) string {
	name, _ := vcs.RepoName(builder.Remote)
	return name
}

// spec is the gate's spec for run rec of ticket t, but for what each try has of
// its own: the limits by the run's record, or the ticket's over its Builder's
// where the record holds none, and everything else as a gate of the Builder
// has it now. The studio's list of names for the leak scan is left out: only a
// gate scans.
func (f *FailToPass) spec(t *ticket.Ticket, rec *ticket.RunRecord, builder config.Builder) (gate.Spec, error) {
	project := f.Charter.Project
	if _, err := vcs.RepoName(builder.Remote); err != nil {
		return gate.Spec{}, fmt.Errorf("builder %s: %w", rec.Builder, err)
	}
	// Nothing pushes: the check calls no push, and the repository as the gate
	// takes it (gate.Repo) has none. No Origin is given, since it would ask for
	// a credential, and that alone keeps nothing from a push: git then reaches
	// origin by its name, with the person's own settings.
	repo := vcs.BuilderRepo{
		Builder: rec.Builder, Remote: builder.Remote, BaseBranch: baseBranch,
		Checkout: f.Paths.Checkout(project, checkoutOf(builder)),
		Clone:    f.Paths.RunClone(project, rec.Builder, rec.RunID),
	}
	// A run may have gone on with a branch another Builder opened.
	if !vcs.TicketBranchOf(rec.Branch, rec.Builder, t.ID) {
		repo.TakesOver = rec.Branch
	}
	limits := t.LimitsOver(builder.Limits)
	if rec.Limits != nil {
		limits = *rec.Limits
	}
	return gate.Spec{
		Root: f.Paths.Root, Repo: repo,
		// Not Recollect's: every read by Collected holds it to the checkout's
		// verified commit, and the commit was held to Collect's other rules
		// when the run collected it.
		Collected: vcs.Collected{Branch: vcs.Branch{Name: rec.Branch, Ticket: t.ID, Base: rec.BaseCommit}, Tip: rec.VerifiedCommit},
		Cache:     f.Paths.Cache(project), DenyRead: f.Config.DenyRead, Credentials: f.Config.Credentials(f.Paths),
		AuthorName: AuthorName(rec.Builder), AuthorEmail: AuthorEmail(rec.Builder),
		Limits: gate.LimitsFrom(limits), Allowance: t.TestAllowance,
		Contract: gate.ContractFrom(builder), ContractAllowance: t.ContractAllowance, OutsideTests: builder.OutsideTestPaths,
		TicketPrefix: f.Charter.TicketPrefix, PrivateWords: f.Charter.PrivateWords, OldIDForms: f.Charter.OldIDForms,
	}, nil
}

// FailToPassEnd is how a check of a ticket ended.
type FailToPassEnd string

const (
	// The four verdicts, each kept in the ticket's file: a test command failed
	// on the base (met); every one passed there, so nothing shows that the
	// tests need the change (a finding); there was nothing to judge; and none
	// failed while one timed out or was ended by a signal, or nothing can judge
	// the ticket here any more (FailToPassCannot).
	FailToPassMet       FailToPassEnd = "met"
	FailToPassFinding   FailToPassEnd = "finding"
	FailToPassSkipped   FailToPassEnd = "skipped"
	FailToPassNotJudged FailToPassEnd = "not judged"
	// The ends with no verdict, which write none, so that a later check may
	// tell: the machine's fault, the check's bound reached, and a stop by its
	// caller.
	FailToPassMachine FailToPassEnd = "the machine's"
	FailToPassBound   FailToPassEnd = "the bound's"
	FailToPassCaller  FailToPassEnd = "the caller's"
	// FailToPassNone is a ticket with nothing to check: not merged, or judged
	// already.
	FailToPassNone FailToPassEnd = "nothing to check"
)

// FailToPassChecked is what a check of a ticket came to.
type FailToPassChecked struct {
	End  FailToPassEnd
	Look FailToPassLook
	// Verdict is what the ticket's file holds now, nil for an end with none.
	Verdict *FailToPassVerdict
	// Report is the run on the base's own, and Folder the try's folder where it
	// was kept for a person to read.
	Report gate.BaseReport
	Folder string
	// Err is why there is no verdict, for the ends with none. A run on the base
	// that began and could not judge its commands gives the machine's end or
	// the bound's with no error here: the reason is then in Report.
	Err error
}

// noVerdict is the check ended with none: as the caller's where it stopped the
// check, whatever else happened, and otherwise as end, for err.
func (c FailToPassChecked) noVerdict(ctx context.Context, end FailToPassEnd, err error) FailToPassChecked {
	if ctx.Err() != nil {
		end, err = FailToPassCaller, context.Cause(ctx)
	}
	c.End, c.Err = end, err
	return c
}

// lookLimit is the limit a check's own look is held to, and beside the time
// given to what a check does beside its look and its run on the base, which
// has no limit of its own: the last try's folder and its own removed, its
// verdict written.
const (
	lookLimit = 5 * time.Minute
	beside    = 5 * time.Minute
)

// boundOf is a time that a check of that many test commands ends inside where
// each of its steps keeps its own limit, checkTimeout being the time limit of
// one check. It is no clock on the wall, since a machine that sleeps stretches
// it, and it ends neither the removal of a folder nor a write.
func (f *FailToPass) boundOf(commands int, checkTimeout time.Duration) time.Duration {
	if f.bound != nil {
		return f.bound(commands, checkTimeout)
	}
	return lookLimit + beside + gate.BaseBound(commands, checkTimeout)
}

// Check checks merged ticket t, beginning with a look: a ticket with nothing to
// judge, or that cannot be judged, has its verdict written with nothing run,
// and a due one is run on its base, held to the look's Bound. It starts no
// session, pushes nothing, and moves no ref.
//
// A try's commands run in a folder of the try's own, which goes once a verdict
// of met is written; any other end keeps it for a person to read, until the
// ticket's next try. The caller makes one check of a ticket at a time: a try
// removes the folders of those before it.
func (f *FailToPass) Check(ctx context.Context, t *ticket.Ticket) FailToPassChecked {
	started, began := time.Now(), f.clock()
	lookCtx, cancel := context.WithTimeout(ctx, lookLimit)
	look := f.Look(lookCtx, t)
	late := lookCtx.Err() != nil
	cancel()
	out := FailToPassChecked{Look: look}
	v := &FailToPassVerdict{Version: failToPassVersion, Ticket: t.ID, Skip: look.Skip, Cannot: look.Cannot, BeganAt: began}
	if rec := look.run; rec != nil {
		v.Run, v.Builder = rec.RunID, rec.Builder
		if ticket.IsCommit(rec.BaseCommit) && ticket.IsCommit(rec.VerifiedCommit) {
			v.Base, v.Verified = rec.BaseCommit, rec.VerifiedCommit
		}
	}
	switch {
	case ctx.Err() != nil:
		return out.noVerdict(ctx, FailToPassCaller, nil)
	case look.Answer == FailToPassNotKnown && late:
		return out.noVerdict(ctx, FailToPassBound, look.Err)
	case look.Answer == FailToPassNotKnown:
		return out.noVerdict(ctx, FailToPassMachine, look.Err)
	case look.Answer == FailToPassSkip:
		return f.keepVerdict(ctx, out, v, FailToPassSkipped)
	case look.Answer == FailToPassCannotJudge:
		return f.keepVerdict(ctx, out, v, FailToPassNotJudged)
	case look.Answer != FailToPassDue:
		out.End = FailToPassNone
		return out
	}
	spec, err := f.try(t.ID, look)
	if err != nil {
		return out.noVerdict(ctx, FailToPassMachine, err)
	}
	runCtx, stop := context.WithDeadline(ctx, started.Add(look.Bound))
	defer stop()
	out.Report, err = f.Gate.RunOnBase(runCtx, spec)
	out.Folder = spec.RunDir
	// The caller's stop is looked at first: the run on the base reads it as a
	// failure of the machine's.
	end := endOfFailToPass(ctx.Err() != nil, runCtx.Err() != nil, out.Report, err)
	switch end {
	case FailToPassCaller, FailToPassMachine, FailToPassBound:
		return out.noVerdict(ctx, end, err)
	}
	v.AppleBuildTools = spec.Apple.Openings()
	for _, name := range out.Report.LaidOver {
		// A path in git is any bytes, and JSON's text is not: what it cannot
		// hold is written as the mark for it, as a reader gets it back.
		v.LaidOver = append(v.LaidOver, strings.ToValidUTF8(name, string(utf8.RuneError)))
	}
	for _, c := range out.Report.Commands {
		v.Commands = append(v.Commands, FailToPassCommand{Line: c.Line, End: c.End, Mend: c.Mender()})
	}
	if end != FailToPassMet {
		v.Folder = spec.RunDir
	}
	out = f.keepVerdict(ctx, out, v, end)
	// Only once the verdict stands: where it could not be written, the folder
	// is all there is to read of the try.
	if out.End == FailToPassMet {
		if err := safefs.RemoveTree(f.Paths.FailToPassTries(f.Charter.Project, t.ID)); err != nil {
			f.warn("the folder of the check of ticket %s's tests was not removed whole, and is still at %s: %v", t.ID, spec.RunDir, err)
		} else {
			out.Folder = ""
		}
	}
	return out
}

// try makes a new try's folder for a due ticket, the folders of the tries
// before it removed, and gives the gate's spec for it.
func (f *FailToPass) try(id string, look FailToPassLook) (gate.Spec, error) {
	spec, project := look.spec, f.Charter.Project
	var err error
	if spec.Preset, err = policy.LoadPreset(f.Charter.Templates, look.builder.Policy); err != nil {
		return spec, fmt.Errorf("builder %s: %w", look.run.Builder, err)
	}
	if spec.Apple, err = (&Driver{appleTools: f.appleTools}).appleBuildTools(look.builder, f.warn); err != nil {
		return spec, err
	}
	newID := f.newID
	if newID == nil {
		newID = newRunID
	}
	if spec.RunID, err = newID(); err != nil {
		return spec, err
	}
	tries := f.Paths.FailToPassTries(project, id)
	if err := safefs.RemoveTree(tries); err != nil {
		f.warn("the folder of an earlier check of ticket %s's tests was not removed whole, and is still under %s: %v", id, tries, err)
	}
	spec.RunDir = f.Paths.FailToPassTry(project, id, spec.RunID)
	return spec, os.MkdirAll(spec.RunDir, 0o700)
}

// endOfFailToPass is how a run on the base ended the check: rep and err are the
// run's, stopped is whether the caller stopped it, and late whether the check's
// bound did. A run that began no command is the machine's: the look planned
// the commands from the same two commits.
func endOfFailToPass(stopped, late bool, rep gate.BaseReport, err error) FailToPassEnd {
	failed, passed, machine := 0, 0, err != nil || len(rep.Commands) == 0
	for _, c := range rep.Commands {
		switch {
		case c.End == gate.BaseFailed:
			failed++
		case c.End == gate.BasePassed:
			passed++
		case c.Mender() == gate.MenderMachine:
			machine = true
		}
	}
	switch {
	case stopped:
		return FailToPassCaller
	case failed > 0:
		return FailToPassMet
	case passed > 0 && passed == len(rep.Commands):
		return FailToPassFinding
	case late:
		return FailToPassBound
	case machine:
		return FailToPassMachine
	}
	return FailToPassNotJudged
}

// keepVerdict ends the check with verdict end, kept in the ticket's file. One
// that cannot be written is no verdict, and the machine's end, and none is
// written once the caller stopped the check. One that was written stands,
// whatever comes after it.
func (f *FailToPass) keepVerdict(ctx context.Context, out FailToPassChecked, v *FailToPassVerdict, end FailToPassEnd) FailToPassChecked {
	if ctx.Err() != nil {
		return out.noVerdict(ctx, FailToPassCaller, nil)
	}
	v.Verdict, v.EndedAt = end, f.clock()
	if v.EndedAt.Before(v.BeganAt) {
		// The machine's clock was set back while the check ran.
		v.EndedAt = v.BeganAt
	}
	if err := v.write(f.Paths, f.Charter.Project); err != nil {
		return out.noVerdict(ctx, FailToPassMachine, err)
	}
	out.End, out.Verdict = end, v
	return out
}

func (f *FailToPass) clock() time.Time {
	if f.now != nil {
		return f.now()
	}
	return time.Now().UTC()
}

func (f *FailToPass) warn(format string, args ...any) {
	if f.Warn != nil {
		f.Warn(format, args...)
	}
}
