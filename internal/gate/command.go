package gate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/policy"
)

// sweepWait is how long what is left of a stage's process group is given to
// end by itself once the sandbox wrapper is gone, before it is killed: saasy
// inside may be stopping what the command left running, which takes a
// fraction of a second.
const sweepWait = 2 * time.Second

var (
	_ Check = (*CommandCheck)(nil)
	_ Check = (*antiCheat)(nil)
)

// CommandCheck is a command that must exit 0: the repo's test, lint, or
// typecheck command, or its contract check. The line is split on spaces and
// run with no shell, inside the boundary of the stage it was made for.
type CommandCheck struct {
	// Label is the check's name, Line the command line.
	Label string
	Line  string
	stage *stage
}

func (c *CommandCheck) Name() string { return c.Label }

// Run runs the command in dir, the stage's checkout, and passes when it
// exited 0.
func (c *CommandCheck) Run(ctx context.Context, dir string) Result {
	res, _ := c.exec(ctx, dir, c.Label)
	return res
}

// outputMax bounds the output kept of one command; tailMax is how much of the
// end is held in memory to find the status line in.
const (
	outputMax = 8 << 20
	tailMax   = 4 << 10
)

// How a command ended: the first three as saasy reported it from inside the
// boundary, and endedLimit as the gate judged it, having stopped the command
// at its time limit (exec).
const (
	endedExit   = "exit"
	endedSignal = "signal"
	endedError  = "error"
	endedLimit  = "limit"
)

// outcome is how a command ended. kind is empty when no status came back, or
// none that is kept: the run was cancelled, something between the gate and
// the command died, or the output or the wrapper cast doubt on the status.
type outcome struct {
	kind string
	// code is the exit status for endedExit; text the signal's name or the
	// start error for the other two.
	code int
	text string
}

// exec runs the command inside the stage's boundary and judges it by the
// status saasy reports from inside (Exec). The sandbox wrapper's own exit
// status is not enough: it can be 0 for a command that a signal killed, and a
// test run that crashed is not a test run that passed. So the command is
// started by `saasy gate-exec` inside the boundary, which waits for it and
// prints its status in a line carrying a nonce only the gate and that process
// know: nothing the command prints can stand in for it.
//
// The output goes to <check>.log in the gate's output folder, up to
// outputMax bytes.
func (c *CommandCheck) exec(ctx context.Context, dir, file string) (Result, outcome) {
	st := c.stage
	res := Result{Check: c.Label, Command: c.Line}
	// Every failure but the command's own exit and a signal is the machine's,
	// or at check_timeout the Chief's.
	failed := func(mend, format string, args ...any) (Result, outcome) {
		res.Mend = mend
		res.Detail = fmt.Sprintf("the %s check failed: `%s` %s", c.Label, printable(c.Line), fmt.Sprintf(format, args...))
		if res.OutputPath != "" {
			res.Detail += "; its output is in " + res.OutputPath
		}
		return res, outcome{}
	}
	if st == nil {
		// A check built by hand has no boundary to run in, and nothing runs
		// outside one.
		return failed(MendMachine, "has no gate stage to run in")
	}
	res.OutputPath = filepath.Join(st.out, file+".log")
	argv := strings.Fields(c.Line)
	if len(argv) == 0 {
		return failed(MendMachine, "is empty")
	}
	if dir != st.checkout {
		return failed(MendMachine, "was to run in %s, which is not the checkout its boundary was made for", dir)
	}
	f, err := os.OpenFile(res.OutputPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		res.OutputPath = ""
		return failed(MendMachine, "could not be given an output file (%v)", err)
	}
	defer f.Close()
	fmt.Fprintf(f, "$ %s\n(run by the gate inside its boundary, in the %s checkout)\n\n", printable(c.Line), st.name)

	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return failed(MendMachine, "could not be started (%v)", err)
	}
	nonce := hex.EncodeToString(raw[:])

	runCtx, cancel := context.WithTimeout(ctx, st.timeout)
	defer cancel()
	// saasy inside is handed what it shows the boundary by before it stops
	// anything the command left running: this process, which is outside, and
	// the home directory, which the boundary closes (policy.ProveConfined).
	inside := append([]string{st.saasy, ExecCommand, "--dir", dir}, policy.Confined{Outside: os.Getpid(), Closed: st.pol.Home}.Args()...)
	cmd := st.command(runCtx, append(append(inside, "--"), argv...)...)
	// The nonce goes in on stdin, which saasy reads and does not pass on: an
	// argument or a variable would be the command's to read.
	cmd.Stdin = strings.NewReader(nonce + "\n")
	out := &capture{f: captureTo(f), max: outputMax}
	cmd.Stdout, cmd.Stderr = out, out
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return failed(MendMachine, "could not be started inside the sandbox (%v)", err)
	}
	// Whatever the command left running ends with it. saasy inside stops what
	// is in the boundary, in whatever process group; the sandbox wrapper can
	// be gone before that is done, so what is left of the group the gate made
	// is given a moment to end by itself, and is killed then.
	defer func() { policy.StopGroup(cmd.Process.Pid, time.Now().Add(sweepWait)) }()
	werr := cmd.Wait()
	res.Duration = time.Since(started)
	out.finish()
	// What saasy inside said of its sweep, for the report (run.remove). A
	// count of what the command left running is kept; when the command had to
	// be ended, it and what it was running are what was stopped, and nothing
	// was left. A sweep that could not be done, or did not report, is kept as
	// its reason.
	// A stage that runs more than one command keeps the first reason.
	unswept := ""
	switch stopped, state, found := out.swept(nonce); {
	case !found:
		unswept = "saasy inside the boundary did not say what it stopped: it was stopped first, or did not run"
	case state == policy.SweepLeft:
		st.leftover += stopped
	case state == policy.SweepStopped:
	default:
		unswept = state
	}
	if st.unswept == "" {
		st.unswept = unswept
	}

	wrapper := 0
	var exit *exec.ExitError
	if errors.As(werr, &exit) {
		wrapper = exit.ExitCode()
	}
	oc := out.status(nonce)
	switch {
	case runCtx.Err() != nil && ctx.Err() == nil:
		// The Chief's limit: only a person can tell a hang of the work's from
		// a slow machine.
		late, _ := failed(MendChief, "did not finish in %s, the limit for one check (limits.check_timeout), and was stopped", st.timeout)
		return late, outcome{kind: endedLimit}
	case runCtx.Err() != nil:
		// Cancelled with the run: its cause, an interrupt or the run's time
		// limit, is on the record's failure, which the judgement reads first.
		return failed(MendMachine, "was cancelled")
	case oc.kind == "":
		return failed(MendMachine, "ended with no exit status reported from inside the boundary (the sandbox wrapper exited %d: %v), so it is not counted as passed", wrapper, werr)
	case out.err != nil:
		// A verdict whose record is cut short is not kept, whichever way it
		// went: a run on the base (RunOnBase) reads a failure here as its pass.
		return failed(MendMachine, "ended, but its output could not be written in full (%v), so its result is not kept", out.err)
	case oc.kind == endedError:
		res.Mend = MendMachine
		res.Detail = fmt.Sprintf("the %s check failed: `%s` could not be started inside the boundary: %s; its output is in %s", c.Label, printable(c.Line), printable(oc.text), res.OutputPath)
		return res, oc
	case oc.kind == endedSignal:
		res.Mend = MendWork
		res.Detail = fmt.Sprintf("the %s check failed: `%s` was ended by a signal (%s); its output is in %s", c.Label, printable(c.Line), printable(oc.text), res.OutputPath)
		return res, oc
	case oc.code != 0:
		res.Mend = MendWork
		res.Detail = fmt.Sprintf("the %s check failed: `%s` exited %d; its output is in %s", c.Label, printable(c.Line), oc.code, res.OutputPath)
		return res, oc
	case errors.Is(werr, exec.ErrWaitDelay):
		// The command ended well and something still held its output open
		// when the wait for it ran out. saasy inside stops what the command
		// left running, and what is still in the command's process group is
		// killed; this is what is seen where that sweep could not be made.
		// The command's own exit status, reported under the nonce, stands.
		res.Passed = true
		res.Detail = fmt.Sprintf("`%s` exited 0, and left a process running that held its output open; what was still in its process group was stopped", printable(c.Line))
		return res, oc
	case werr != nil:
		// The command said 0 and the wrapper around it did not: one of the two
		// is wrong, and a pass needs both.
		return failed(MendMachine, "reported exit status 0 from inside the boundary, but the sandbox wrapper ended with %v", werr)
	}
	res.Passed = true
	res.Detail = fmt.Sprintf("`%s` exited 0", printable(c.Line))
	return res, oc
}

// captureTo is what a command's output file is written through: the file.
// A test puts a writer that fails in its place, to cut the output short
// after it was captured.
var captureTo = func(f *os.File) io.Writer { return f }

// capture writes a command's output to its file up to a limit and keeps the
// end of it, where the status line is, in memory.
type capture struct {
	f         io.Writer
	max, n    int64
	truncated bool
	tail      []byte
	err       error
}

func (c *capture) Write(p []byte) (int, error) {
	if room := c.max - c.n; room > 0 {
		w := p[:min(int64(len(p)), room)]
		if _, err := c.f.Write(w); err != nil && c.err == nil {
			c.err = err
		}
		c.n += int64(len(w))
		if len(w) < len(p) {
			c.truncated = true
		}
	} else if len(p) > 0 {
		c.truncated = true
	}
	c.tail = append(c.tail, p...)
	if len(c.tail) > tailMax {
		c.tail = c.tail[len(c.tail)-tailMax:]
	}
	// The command is never made to fail by its own output: a full disk or a
	// long log is the gate's to report, in the file's last line.
	return len(p), nil
}

// finish notes in the file what was left out of it.
func (c *capture) finish() {
	if c.truncated {
		fmt.Fprintf(c.f, "\n[saasy: the output went past %d bytes; the rest was dropped]\n", c.max)
	}
	if c.err != nil {
		fmt.Fprintf(c.f, "\n[saasy: writing this file failed part way: %v]\n", c.err)
	}
}

// swept finds, under the run's nonce, what saasy said of its sweep inside
// the boundary: how many processes it stopped, and what the count is of
// (policy.SweepLeft, policy.SweepStopped) or, in its place, why it could not
// sweep or could not finish. found is false when it left no such line, as
// when it was itself stopped first.
func (c *capture) swept(nonce string) (stopped int, state string, found bool) {
	marker := "\n" + statusPrefix + nonce + "\t" + endedSwept + "\t"
	tail := string(c.tail)
	i := strings.LastIndex(tail, marker)
	if i < 0 {
		return 0, "", false
	}
	line, _, _ := strings.Cut(tail[i+len(marker):], "\n")
	count, state, _ := strings.Cut(line, " ")
	n, err := strconv.Atoi(count)
	if err != nil || n < 0 || state == "" {
		return 0, "", false
	}
	return n, state, true
}

// status finds the status line saasy printed last, under the run's nonce.
func (c *capture) status(nonce string) outcome {
	marker := "\n" + statusPrefix + nonce + "\t"
	tail := string(c.tail)
	i := strings.LastIndex(tail, marker)
	if i < 0 {
		return outcome{}
	}
	line, _, ok := strings.Cut(tail[i+len(marker):], "\n")
	if !ok {
		return outcome{} // cut off: the line was not finished
	}
	kind, value, _ := strings.Cut(line, "\t")
	switch kind {
	case endedExit:
		code, err := strconv.Atoi(value)
		if err != nil || code < 0 {
			return outcome{}
		}
		return outcome{kind: endedExit, code: code}
	case endedSignal, endedError:
		return outcome{kind: kind, text: value}
	}
	return outcome{}
}

// antiCheat is one test command run on the base commit with the branch's new
// and changed test files laid over it: the test command, under the check
// anti-cheat, or a test tier, under anti-cheat-tier-<n>. It passes when the
// command fails there: a test that passes without the change does not test
// it.
//
// One run judges the branch's tests together. If the command passes, none of
// them was seen to need the change, and the check fails naming them. If it
// fails, something failed there, a test or the build; a weak test beside a
// real one is not told apart, and is a reader's to see in the diff. With
// tiers, the check is met when any one of its commands fails on the base
// (verdicts): a test behind a build tag that one command does not build is
// silent under it and judged by the tier that builds it.
//
// What it does not show: that a test checks anything. A test that only
// calls a function the change adds fails to build on the base commit, which
// counts as failing there; and a test can tell which commit it runs on and
// fail on purpose. The check catches tests that were never able to fail, not
// tests written to deceive it; those are in the diff for the reviewer.
type antiCheat struct {
	test CommandCheck
	// files are the test files the branch adds or changes.
	files []string
	// base is how the command ended on the base commit, and end the same as
	// the report gives it (endOn), once Run has run.
	base outcome
	end  BaseEnd
}

func (a *antiCheat) Name() string { return a.test.Label }

// Run runs the test command in dir, the base stage's checkout, and judges it
// alone. Only a command that ran to its end and exited with a failure counts
// as failing on the base commit: one that was stopped, killed, or never
// started says nothing about the tests, and the check fails closed, with the
// mark of what stopped it (a timeout the Chief's, the machine's failures its
// own).
func (a *antiCheat) Run(ctx context.Context, dir string) Result {
	res, oc := a.test.exec(ctx, dir, a.test.Label)
	a.base, a.end = oc, endOn(oc)
	names := strings.Join(clean(a.files), ", ")
	switch a.end {
	case BasePassed:
		res.Passed, res.Mend = false, MendWork
		res.Detail = fmt.Sprintf("the anti-cheat check failed: `%s` passes on the base commit with the branch's test files laid over it, so the new or changed tests pass without the change they are meant to test: %s. A test of a change fails without it; its output is in %s", printable(a.test.Line), names, res.OutputPath)
	case BaseFailed:
		res.Passed, res.Mend = true, ""
		res.Detail = fmt.Sprintf("`%s` fails on the base commit with the branch's test files laid over it (exit %d), as tests of the change should: %s", printable(a.test.Line), oc.code, names)
	default:
		res.Passed = false
		res.Detail = unjudgedPrefix + strings.TrimPrefix(res.Detail, "the "+a.test.Label+" check failed: ")
	}
	return res
}

// unjudgedPrefix opens the detail of an anti-cheat run that could not be
// judged.
const unjudgedPrefix = "the anti-cheat check could not be judged, so it failed: on the base commit, "

// BaseVerdict is what a run on the base says of the branch's new and changed
// tests, from all of its commands together.
type BaseVerdict string

const (
	// BaseMet says at least one test command ran to its end on the base and
	// exited with a failure. It does not prove that a test needs the change: a
	// build that fails there counts too.
	BaseMet BaseVerdict = "met"
	// BaseNotMet says every test command ran to its end there and passed, so
	// none of the tests was shown to need the change.
	BaseNotMet BaseVerdict = "not met"
	// BaseNotJudged says no command was seen to fail there and what would tell
	// is missing: a command that could not be judged or was never run, or the
	// branch's changes or the settings that could not be read. The failed
	// results say why, and who can mend it.
	BaseNotJudged BaseVerdict = "not judged"
	// BaseSkipped says there was nothing to judge; the one result says why.
	BaseSkipped BaseVerdict = "skipped"
)

// BaseEnd is how one test command ended on the base.
type BaseEnd string

const (
	// BaseFailed says the command ran to its end there and exited with a
	// failure, whatever failed, a test or the build.
	BaseFailed BaseEnd = "failed"
	// BasePassed says it ran to its end there and exited 0.
	BasePassed BaseEnd = "passed"
	// BaseTimedOut says it was stopped at the time limit of one check.
	BaseTimedOut BaseEnd = "timed out"
	// BaseUnjudged says another cause kept its end from being judged, such as
	// a signal, a cancelled run, or an output that could not be written.
	BaseUnjudged BaseEnd = "unjudged"
	// BaseNotRun says it was never started: its stage was not set up, or its
	// boundary was not proven.
	BaseNotRun BaseEnd = "not run"
)

// endOn is how a command that was run ended on the base, by the outcome exec
// judged it by.
func endOn(oc outcome) BaseEnd {
	switch {
	case oc.kind == endedExit && oc.code == 0:
		return BasePassed
	case oc.kind == endedExit:
		return BaseFailed
	case oc.kind == endedLimit:
		return BaseTimedOut
	}
	return BaseUnjudged
}

// BaseCommand is one test command of the settings and how it ended on the
// base, by its own run there, whatever another command did.
type BaseCommand struct {
	// Line is the command line.
	Line string
	End  BaseEnd
	// Mend says who can mend a command that did not end by itself or was never
	// run: MendWork, MendChief, or MendMachine. A command that failed or
	// passed has none.
	Mend string
}

// BaseReport is what a run on the base found. What its caller acts on or
// repeats is a value here, never something to read out of a result's words.
//
// Where one command fails on the base, the result of every other command that
// was run is rewritten as passed and loses its mark, so how a command itself
// ended is in Commands alone. A skip, changes that could not be read, and
// settings that could not be read or used each give one result, no file laid
// over, and no command.
type BaseReport struct {
	Verdict BaseVerdict
	// LaidOver are the paths of the test files laid over the base, those the
	// branch adds or changes.
	LaidOver []string
	// Commands are the test command and then each tier, in the settings'
	// order.
	Commands []BaseCommand
	// Results are each stage's boundary check, as its stage is made, and then
	// each command's own result; Notes what a person should know beside them.
	Results []Result
	Notes   []string
	// Dir is the gate's folder in the run directory, as Report.Dir is.
	Dir string
}

// RunOnBase runs the repo's test commands on the base commit with the
// branch's new and changed test files laid over it, and says whether at least
// one of the commands fails there (antiCheat). It is no part of Run, and no
// gate goes by it. Its spec is Run's, with a run directory no gate ran in; it
// takes for granted that the tests pass at the branch's commit, which its
// caller knows. The error is Run's: the run could not begin.
func (g *Gate) RunOnBase(ctx context.Context, spec Spec) (out BaseReport, err error) {
	var rep Report
	r, err := g.begin(spec, &rep)
	if err != nil {
		return BaseReport{}, err
	}
	// Deferred, so that a panic leaves no stage behind. The results and the
	// notes are taken after the close, which notes what it could not remove.
	defer func() {
		r.close()
		out.Results, out.Notes, out.Dir = rep.Results, rep.Notes, rep.Dir
	}()
	return r.onBase(ctx), nil
}

// onBase is RunOnBase's work, and gives the report but for what the run
// itself keeps: its results, its notes, and its folder. It reads the settings
// at the base commit, and needs a test command there, test files the branch
// adds or changes, and a change beside them for the tests to be about. The
// files are laid over the base once per test command, the test command and
// each tier, each in a stage of its own.
func (r *run) onBase(ctx context.Context) BaseReport {
	base := r.spec.Collected.Branch.Base
	changes, err := r.spec.Repo.Changes(ctx, r.spec.Collected)
	if err != nil {
		r.fail(CheckAntiCheat, MendMachine, "the branch's changes could not be read, so its tests were not run on the base commit: %v", err)
		return BaseReport{Verdict: BaseNotJudged}
	}
	s, err := ReadTesting(ctx, r.spec.Repo, base)
	if err != nil {
		mend := MendMachine
		var refused *TestingRefusal
		if errors.As(err, &refused) && (refused.Why == RefusedUnusable || refused.Why == RefusedGateOnly) {
			mend = MendChief
		}
		r.fail(CheckGateFile, mend, "%s at the base commit %s could not be read or used, so the branch's tests were not run there: %v", s.File, shortID(base), err)
		return BaseReport{Verdict: BaseNotJudged}
	}
	skip := func(why string) BaseReport {
		r.add(Result{Check: CheckAntiCheat, Skipped: true, Detail: "not run: " + why}, "")
		return BaseReport{Verdict: BaseSkipped}
	}
	if s.Testing.Test == "" {
		return skip("the repo names no test command")
	}
	var tests []string
	onlyTests := true
	for _, ch := range changes {
		switch {
		case s.Testing.testFiles.match(ch.Path):
			if ch.Status != "D" {
				tests = append(tests, ch.Path)
			}
		case strings.HasPrefix(ch.Path, saasyFolder+"/") && strings.HasSuffix(ch.Path, ".md"):
			// saasy's own folder in the repo holds knowledge, in Markdown: a
			// ticket that adds tests and writes down what it learned has still
			// changed nothing for the tests to be about. Anything else put
			// there, a script say, is a change like any other.
		default:
			onlyTests = false
		}
	}
	switch {
	case len(tests) == 0:
		return skip("the branch adds or changes no test file")
	case onlyTests:
		r.note("Every file the branch changes matches the repo's test_files patterns or is a Markdown file under %s/, so the anti-cheat check did not apply: nothing shows that the new or changed tests can fail. Read them with that in mind, and check that nothing which is not a test sits among them.", saasyFolder)
		return skip("the branch changes test files and nothing else but notes in saasy's own folder, so there is no change for them to be tests of")
	}
	cmds := []Command{{CheckAntiCheat, s.Testing.Test}}
	for i, line := range s.Testing.TestTiers {
		cmds = append(cmds, Command{fmt.Sprintf("%s-tier-%d", CheckAntiCheat, i+1), line})
	}
	out := BaseReport{LaidOver: tests}
	var runs []*antiCheat
	var results []Result
	var unrun []string
	for _, cmd := range cmds {
		st, ok := r.stage(ctx, cmd.Check, base, tests)
		if !ok {
			// The stage's boundary check, the last result added, says who can
			// mend it.
			proof := r.rep.Results[len(r.rep.Results)-1]
			out.Commands = append(out.Commands, BaseCommand{Line: cmd.Line, End: BaseNotRun, Mend: proof.Mend})
			unrun = append(unrun, "`"+printable(cmd.Line)+"` was not run on the base, its stage not set up or its boundary not proven")
			continue
		}
		a := &antiCheat{test: CommandCheck{Label: cmd.Check, Line: cmd.Line, stage: st}, files: tests}
		var check Check = a
		r.tell(Progress{Check: cmd.Check, Started: true, Line: cmd.Line})
		res := check.Run(ctx, st.checkout)
		// Taken here, before verdicts rewrites the result where another command
		// carries it.
		ended := BaseCommand{Line: cmd.Line, End: a.end}
		if a.end != BaseFailed && a.end != BasePassed {
			ended.Mend = res.Mend
		}
		out.Commands = append(out.Commands, ended)
		results = append(results, res)
		runs = append(runs, a)
		r.remove(st)
	}
	out.Verdict = verdicts(runs, results, unrun, len(cmds) > 1)
	for _, res := range results {
		r.add(res, "")
	}
	return out
}

// verdicts gives the one verdict of the runs on the base, and mends each run's
// result, results[i] of runs[i] as Run judged it alone, from all of them. The
// check is met when any one command fails on the base: where one does, every
// run's check is passed, each saying which command carried it. Where none
// does, each keeps its own failure and its mark. With tiers, each detail ends
// with every command's result on the base, unrun the ones whose stage was not
// proven, so a reader sees which tier carried it; with none it is as one run
// says.
func verdicts(runs []*antiCheat, results []Result, unrun []string, tiers bool) BaseVerdict {
	verdict := BaseNotMet
	if len(unrun) > 0 {
		verdict = BaseNotJudged
	}
	var carriers, said []string
	for i, a := range runs {
		line := "`" + printable(a.test.Line) + "`"
		switch {
		case results[i].Passed:
			carriers = append(carriers, line)
			said = append(said, fmt.Sprintf("%s failed on the base (exit %d)", line, a.base.code))
		case a.end == BasePassed:
			said = append(said, line+" passed on the base")
		default:
			said = append(said, line+" could not be judged on the base")
			verdict = BaseNotJudged
		}
	}
	if len(carriers) > 0 {
		verdict = BaseMet
	}
	summary := ""
	if tiers {
		summary = ". Each test command on the base: " + strings.Join(append(said, unrun...), "; ")
	}
	for i, a := range runs {
		res := &results[i]
		if !res.Passed && len(carriers) > 0 {
			own := "`" + printable(a.test.Line) + "` passed there"
			if a.end != BasePassed {
				own = strings.TrimPrefix(res.Detail, unjudgedPrefix)
			}
			res.Passed, res.Mend = true, ""
			res.Detail = fmt.Sprintf("the anti-cheat check passed by %s, which fails on the base commit with the branch's test files laid over it, as tests of the change should; this command's own run on the base: %s", strings.Join(carriers, " and "), own)
		}
		res.Detail += summary
	}
	return verdict
}

// saasyFolder is saasy's own folder in a code repo.
const saasyFolder = ".saasy"
