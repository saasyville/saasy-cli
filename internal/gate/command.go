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

// How a command ended, as saasy reported it from inside the boundary.
const (
	endedExit   = "exit"
	endedSignal = "signal"
	endedError  = "error"
)

// outcome is how a command ended. kind is empty when no status came back:
// the command was stopped, or something between the gate and the command
// died.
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
		return failed(MendChief, "did not finish in %s, the limit for one check (limits.check_timeout), and was stopped", st.timeout)
	case runCtx.Err() != nil:
		// Cancelled with the run: its cause, an interrupt or the run's time
		// limit, is on the record's failure, which the judgement reads first.
		return failed(MendMachine, "was cancelled")
	case oc.kind == "":
		return failed(MendMachine, "ended with no exit status reported from inside the boundary (the sandbox wrapper exited %d: %v), so it is not counted as passed", wrapper, werr)
	case out.err != nil:
		// A verdict whose record is cut short is not kept, whichever way it
		// went: the anti-cheat run reads a failure here as its pass.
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
// them needs the change, and the check fails naming them. If it fails, at
// least one of them does; a weak test beside a real one is not told apart,
// and is the reviewer's to see in the pull request's test-file list. With
// tiers, the gate's anti-cheat passes when any one of its commands fails on
// the base (run.verdicts): a test behind a build tag that one command does
// not build is silent under it and judged by the tier that builds it.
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
	// base is how the command ended on the base commit, once Run has run.
	base outcome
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
	a.base = oc
	names := strings.Join(clean(a.files), ", ")
	switch {
	case oc.kind == endedExit && oc.code == 0:
		res.Passed, res.Mend = false, MendWork
		res.Detail = fmt.Sprintf("the anti-cheat check failed: `%s` passes on the base commit with the branch's test files laid over it, so the new or changed tests pass without the change they are meant to test: %s. A test of a change fails without it; its output is in %s", printable(a.test.Line), names, res.OutputPath)
	case oc.kind == endedExit:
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

// antiCheat is the third part of a run. It needs a test command that passed
// at the branch's commit, test files the branch adds or changes, and a
// change beside them for the tests to be about. The files are laid over the
// base once per test command that passed at the branch's commit, the test
// command and each tier, each in a stage of its own; a tier that did not
// pass there is the run's failure already, and is not laid over.
func (r *run) antiCheat(ctx context.Context) {
	skip := func(why string) {
		r.add(Result{Check: CheckAntiCheat, Skipped: true, Detail: "not run: " + why}, "")
	}
	if r.testing.Test == "" {
		skip("the repo names no test command")
		return
	}
	testPassed, ranTest := r.ran[CheckTest]
	if !ranTest {
		// The test stage could not be set up; that failure is recorded.
		return
	}
	var tests []string
	onlyTests := true
	for _, ch := range r.changes {
		switch {
		case r.testing.testFiles.match(ch.Path):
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
		skip("the branch adds or changes no test file")
		return
	case onlyTests:
		skip("the branch changes test files and nothing else but notes in saasy's own folder, so there is no change for them to be tests of")
		r.note("Every file the branch changes matches the repo's test_files patterns or is a Markdown file under %s/, so the anti-cheat check did not apply: nothing shows that the new or changed tests can fail. Read them with that in mind, and check that nothing which is not a test sits among them.", saasyFolder)
		return
	case !testPassed:
		skip("the test command did not pass at the branch's commit, and tests that fail with the change say nothing by failing without it")
		return
	}
	cmds := []Command{{CheckAntiCheat, r.testing.Test}}
	for i, line := range r.testing.TestTiers {
		if r.ran[TierCheck(i+1)] {
			cmds = append(cmds, Command{fmt.Sprintf("%s-tier-%d", CheckAntiCheat, i+1), line})
		}
	}
	var runs []*antiCheat
	var results []Result
	var unrun []string
	for _, cmd := range cmds {
		st, ok := r.stage(ctx, cmd.Check, r.spec.Collected.Branch.Base, tests)
		if !ok {
			unrun = append(unrun, "`"+printable(cmd.Line)+"` was not run on the base, its stage not set up or its boundary not proven")
			continue
		}
		a := &antiCheat{test: CommandCheck{Label: cmd.Check, Line: cmd.Line, stage: st}, files: tests}
		var check Check = a
		r.tell(Progress{Check: cmd.Check, Started: true, Line: cmd.Line})
		results = append(results, check.Run(ctx, st.checkout))
		runs = append(runs, a)
		r.remove(st)
	}
	for _, res := range r.verdicts(runs, results, unrun, len(cmds) > 1) {
		r.add(res, "")
	}
}

// verdicts tells each anti-cheat run's result, results[i] of runs[i] as Run
// judged it alone, from all of them. The check passes when any one command
// fails on the base: where one does, every run's check is passed, none left
// failed in the record, each saying which command carried it. Where none does,
// each keeps its own failure and its mark, but for a pass on the base under
// the ticket's tests_for_existing_code, which is a passed check and a note,
// never a failure: the daemon sends a failed check back. A run that could not
// be judged stays failed either way where nothing carried the check. With
// tiers, each detail ends with every command's result on the base, unrun the
// ones whose stage was not proven, so a reader sees which tier carried it;
// with none it is as one run always said.
func (r *run) verdicts(runs []*antiCheat, results []Result, unrun []string, tiers bool) []Result {
	if len(runs) == 0 {
		return nil
	}
	var carriers, said []string
	for i, a := range runs {
		line := "`" + printable(a.test.Line) + "`"
		switch {
		case results[i].Passed:
			carriers = append(carriers, line)
			said = append(said, fmt.Sprintf("%s failed on the base (exit %d)", line, a.base.code))
		case a.base.kind == endedExit:
			said = append(said, line+" passed on the base")
		default:
			said = append(said, line+" could not be judged on the base")
		}
	}
	summary := ""
	if tiers {
		summary = ". Each test command on the base: " + strings.Join(append(said, unrun...), "; ")
	}
	names := strings.Join(clean(runs[0].files), ", ")
	noted := false
	for i, a := range runs {
		res := &results[i]
		line := "`" + printable(a.test.Line) + "`"
		switch {
		case res.Passed:
		case len(carriers) > 0:
			own := line + " passed there"
			if a.base.kind != endedExit {
				own = strings.TrimPrefix(res.Detail, unjudgedPrefix)
			}
			res.Passed, res.Mend = true, ""
			res.Detail = fmt.Sprintf("the anti-cheat check passed by %s, which fails on the base commit with the branch's test files laid over it, as tests of the change should; this command's own run on the base: %s", strings.Join(carriers, " and "), own)
		case r.spec.TestsForExistingCode && a.base.kind == endedExit:
			res.Passed, res.Mend = true, ""
			res.Detail = fmt.Sprintf("%s passes on the base commit with the branch's test files laid over it, so the new or changed tests were not shown to fail without the change: %s. The ticket says its tests are for code that exists (tests_for_existing_code), so this is a note and not a failure; its output is in %s", line, names, res.OutputPath)
			if !noted {
				r.note("The anti-cheat check found the new or changed tests passing on the base commit; the ticket says its tests are for code that exists, so this is a note (tests_for_existing_code): they were not shown to fail without this change.")
				r.rep.ExistingCode, noted = true, true
			}
		}
		res.Detail += summary
	}
	return results
}

// saasyFolder is saasy's own folder in a code repo.
const saasyFolder = ".saasy"
