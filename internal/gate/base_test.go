package gate

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The run on the base reads the settings at the base commit and runs the test
// command in one checkout of it, with the branch's new and changed test files
// laid over it. One that fails there meets the check. The sandbox runtime is
// kept apart from the stage's files as in a gate's stage.
func TestTheRunOnTheBaseLaysTheBranchsTestsOverTheBase(t *testing.T) {
	f := newFixture(t, repoBase(), func(tip map[string]string) {
		good(tip)
		tip[FrontMatterFile] = testingMD("test: sh branch-tests.sh\ntest_files: [\"*_spec.sh\"]\n")
	})
	verdict, rep := f.onBase(t)
	if verdict != BaseMet || order(rep) != "boundary-anti-cheat anti-cheat" {
		t.Fatalf("the verdict is %q, want %q, from the one command:%s", verdict, BaseMet, describe(rep))
	}
	if res := result(t, rep, CheckAntiCheat); !res.Passed || res.Command != "sh run-tests.sh" || !strings.Contains(res.Detail, "fails on the base commit") || !strings.Contains(output(t, res), "FAIL strong_test.sh") {
		t.Errorf("the anti-cheat check: %+v\n%s", res, output(t, res))
	}
	gate := filepath.Join(f.spec.RunDir, "gate")
	want := baseID + " " + filepath.Join(gate, "anti-cheat", "checkout") + " strong_test.sh"
	if got := strings.Join(f.repo.snapshots, "\n"); got != want || f.calls("exec-calls") != 1 {
		t.Errorf("checkouts made:\n%s\nwant:\n%s\nand one command run, not %d", got, want, f.calls("exec-calls"))
	}
	if rep.Dir != gate {
		t.Errorf("the run's folder is %q, want %q", rep.Dir, gate)
	}
	runtimeKeptApart(t, f)
	marks(t, rep)
}

// The report of a run on the base holds, as values, the verdict, the test
// files laid over the base, and for each test command, in the settings' order,
// how it ended there and who can mend one that did not end by itself or was
// never run: its own, whatever another command did. A skip, and changes or
// settings that could not be read, give no file and no command.
func TestTheRunOnTheBaseReportsWhatItLaidOverAndHowEachCommandEnded(t *testing.T) {
	// The test command and the one tier are each the script given.
	scripts := func(test, tier string) map[string]string {
		base := tieredBase()
		base["run-tests.sh"], base["run-tiers.sh"] = test, tier
		return base
	}
	// ended is the two commands, and how each ended and who can mend it.
	ended := func(test BaseEnd, testMend string, tier BaseEnd, tierMend string) []BaseCommand {
		return []BaseCommand{{"sh run-tests.sh", test, testMend}, {"sh run-tiers.sh", tier, tierMend}}
	}
	short := func(t *testing.T, f *fixture) { f.spec.Limits.CheckTimeout = 2 * time.Second }
	// beforeTier does what it is given once the test command has started, so
	// that the tier's stage alone meets it.
	beforeTier := func(do func(t *testing.T, f *fixture)) func(t *testing.T, f *fixture) {
		return func(t *testing.T, f *fixture) {
			f.spec.Progress = func(p Progress) {
				if p.Started && p.Check == CheckAntiCheat {
					do(t, f)
				}
			}
		}
	}
	unproven := beforeTier(func(t *testing.T, f *fixture) { f.set(t, "boundary-open", "connect-direct") })
	// cut has the test command's output captured and its file cut short.
	cut := func(t *testing.T, f *fixture) {
		was := captureTo
		captureTo = func(file *os.File) io.Writer {
			if filepath.Base(file.Name()) == CheckAntiCheat+".log" {
				return failingWriter{}
			}
			return file
		}
		t.Cleanup(func() { captureTo = was })
	}
	unread := errors.New("git cat-file: object not found")
	noSettings := repoBase()
	delete(noSettings, FrontMatterFile)
	strong := []string{"strong_test.sh"}

	for name, c := range map[string]struct {
		base     map[string]string
		change   func(tip map[string]string)
		setup    func(t *testing.T, f *fixture)
		verdict  BaseVerdict
		laidOver []string
		commands []BaseCommand
	}{
		"the one command failed": {repoBase(), good, nil, BaseMet, strong, []BaseCommand{{Line: "sh run-tests.sh", End: BaseFailed}}},
		"all passed":             {scripts("exit 0\n", "exit 0\n"), good, nil, BaseNotMet, strong, ended(BasePassed, "", BasePassed, "")},
		"one failed beside one that passed": {scripts("exit 0\n", "exit 1\n"), good, nil,
			BaseMet, strong, ended(BasePassed, "", BaseFailed, "")},
		"one failed beside one that timed out": {scripts("sleep 30\n", "exit 1\n"), good, short,
			BaseMet, strong, ended(BaseTimedOut, MendChief, BaseFailed, "")},
		"one failed beside one ended by a signal": {scripts("kill -9 $$\n", "exit 1\n"), good, nil,
			BaseMet, strong, ended(BaseUnjudged, MendWork, BaseFailed, "")},
		"one failed beside one whose boundary was not proven": {scripts("exit 1\n", "exit 1\n"), good, unproven,
			BaseMet, strong, ended(BaseFailed, "", BaseNotRun, MendMachine)},
		"one failed beside one whose stage was not set up": {scripts("exit 1\n", "exit 1\n"), good, beforeTier(func(t *testing.T, f *fixture) {
			if err := os.Mkdir(filepath.Join(f.spec.RunDir, "gate", CheckAntiCheat+"-tier-1"), 0o700); err != nil {
				t.Error(err)
			}
		}), BaseMet, strong, ended(BaseFailed, "", BaseNotRun, MendMachine)},
		"one passed beside one that could not be judged": {scripts("exit 0\n", "kill -9 $$\n"), good, nil,
			BaseNotJudged, strong, ended(BasePassed, "", BaseUnjudged, MendWork)},
		"one passed beside one never run": {scripts("exit 0\n", "exit 1\n"), good, unproven,
			BaseNotJudged, strong, ended(BasePassed, "", BaseNotRun, MendMachine)},
		// An end whose record is cut short is not kept as a failure, and a time
		// limit is told before it.
		"one that failed with its output cut short": {scripts("exit 1\n", "exit 0\n"), good, cut,
			BaseNotJudged, strong, ended(BaseUnjudged, MendMachine, BasePassed, "")},
		"one that timed out with its output cut short": {scripts("echo slow\nsleep 30\n", "exit 0\n"), good, func(t *testing.T, f *fixture) {
			cut(t, f)
			short(t, f)
		}, BaseNotJudged, strong, ended(BaseTimedOut, MendChief, BasePassed, "")},
		"a changed test and a deleted one": {repoBase(), func(tip map[string]string) {
			good(tip)
			delete(tip, "regression/bug_test.sh")
		}, nil, BaseMet, strong, []BaseCommand{{Line: "sh run-tests.sh", End: BaseFailed}}},
		"a test changed in a comment alone beside a change": {repoBase(), func(tip map[string]string) {
			tip["greeting.txt"] = "hello world\n"
			tip["regression/bug_test.sh"] = "# The greeting is said.\n" + tip["regression/bug_test.sh"]
		}, nil, BaseNotMet, []string{"regression/bug_test.sh"}, []BaseCommand{{Line: "sh run-tests.sh", End: BasePassed}}},
		"a skip":                            {tieredBase(), func(tip map[string]string) { tip["more_test.sh"] = "true\n" }, nil, BaseSkipped, nil, nil},
		"a base commit with no settings":    {noSettings, good, nil, BaseSkipped, nil, nil},
		"the branch's changes not read":     {tieredBase(), good, func(t *testing.T, f *fixture) { f.repo.changesErr = unread }, BaseNotJudged, nil, nil},
		"the base's settings not read":      {gateBase(), good, func(t *testing.T, f *fixture) { f.repo.fileErrAt = map[string]error{File: unread} }, BaseNotJudged, nil, nil},
		"the base's settings not usable":    {with(map[string]string{File: "test = \"sh run-tests.sh\"\n"}), good, nil, BaseNotJudged, nil, nil},
		"the base's settings gate_only set": {with(map[string]string{File: "test = \"sh run-tests.sh\"\ntest_files = [\"*_test.sh\"]\ngate_only = [\"docker compose run tests\"]\n"}), good, nil, BaseNotJudged, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, c.base, c.change)
			if c.setup != nil {
				c.setup(t, f)
			}
			got, err := f.gate.RunOnBase(t.Context(), f.spec)
			if err != nil {
				t.Fatal(err)
			}
			if got.Verdict != c.verdict || !slices.Equal(got.LaidOver, c.laidOver) || !slices.Equal(got.Commands, c.commands) {
				t.Errorf("the verdict %q, laid over %q, the commands %+v;\nwant %q, %q, %+v:%s", got.Verdict, got.LaidOver, got.Commands, c.verdict, c.laidOver, c.commands, describe(asReport(got)))
			}
			if c.commands == nil && len(got.Results) != 1 {
				t.Errorf("want one result where no command is to be run, got %d:%s", len(got.Results), describe(asReport(got)))
			}
			marks(t, asReport(got))
		})
	}
}

// names are the entries of dir, by name, on one line.
func names(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, " ")
}

// A panic in the middle of a run on the base reaches its caller and leaves no
// stage and no temp directory behind.
func TestAPanicInTheRunOnTheBaseLeavesNoStageBehind(t *testing.T) {
	f := newFixture(t, repoBase(), good)
	f.spec.Progress = func(p Progress) {
		if p.Started {
			panic("the watcher's own fault")
		}
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic must reach the caller")
			}
		}()
		f.gate.RunOnBase(t.Context(), f.spec)
	}()
	if got := names(t, filepath.Join(f.spec.RunDir, "gate")); got != "anti-cheat.sandbox.json output" {
		t.Errorf("the run's folder holds %q", got)
	}
	if left := names(t, f.tmp); left != "" {
		t.Errorf("temp directories left behind: %s", left)
	}
}

// What the run on the base could not remove as it closed is noted in its
// report: here the stage of a command that was never run, which nothing takes
// away before the end.
func TestAFolderTheRunOnTheBaseCouldNotRemoveAsItClosedIsNoted(t *testing.T) {
	f := newFixture(t, repoBase(), good)
	f.set(t, "boundary-open", "connect-direct")
	gate := filepath.Join(f.spec.RunDir, "gate")
	f.spec.Progress = func(p Progress) {
		if p.Check == CheckBoundary+"-"+CheckAntiCheat {
			if err := os.Chmod(gate, 0o500); err != nil {
				t.Error(err)
			}
		}
	}
	t.Cleanup(func() { os.Chmod(gate, 0o700) })
	verdict, rep := f.onBase(t)
	if notes := strings.Join(rep.Notes, "\n"); verdict != BaseNotJudged || !strings.Contains(notes, "could not be removed and is still on disk: "+filepath.Join(gate, CheckAntiCheat)) {
		t.Errorf("want a note that the stage's folder is still on disk, the verdict %q: %v", verdict, rep.Notes)
	}
}

// The run on the base takes its caller's word that the tests pass at the
// branch's commit: it runs nothing there, and judges the base all the same.
func TestTheRunOnTheBaseRunsNothingAtTheBranchsCommit(t *testing.T) {
	f := newFixture(t, repoBase(), func(tip map[string]string) {
		tip["greeting.txt"] = "goodbye\n"
		tip["new_test.sh"] = "grep -q hello greeting.txt\n"
	})
	verdict, rep := f.onBase(t)
	if verdict != BaseNotMet || len(f.repo.snapshots) != 1 || !strings.HasPrefix(f.repo.snapshots[0], baseID+" ") {
		t.Errorf("want the verdict %q from one checkout of the base, got %q from %v:%s", BaseNotMet, verdict, f.repo.snapshots, describe(rep))
	}
}

// A watcher of the run on the base is told as its command starts and as each
// check ends.
func TestTheRunOnTheBaseTellsAWatcherEachStep(t *testing.T) {
	f := newFixture(t, repoBase(), good)
	var steps []string
	f.spec.Progress = func(p Progress) {
		if p.Started {
			steps = append(steps, "start "+p.Check+": "+p.Line)
			return
		}
		state := " FAILED"
		if p.Result.Passed {
			state = " passed"
		}
		steps = append(steps, p.Check+state)
	}
	_, rep := f.onBase(t)
	want := "boundary-anti-cheat passed\nstart anti-cheat: sh run-tests.sh\nanti-cheat passed"
	if got := strings.Join(steps, "\n"); got != want {
		t.Errorf("the watcher was told:\n%s\nwant:\n%s\nthe report:%s", got, want, describe(rep))
	}
}

// The run on the base leaves an output file per check, a command's starting
// with its command line, and each stage's sandbox settings; its checkouts and
// temp directories are removed, and what a sweep could not do is noted, never
// as processes it stopped. A run directory is used once, and with Keep the
// stages stay and their temp directories go all the same.
func TestTheRunOnTheBaseRemovesItsStagesAndKeepsItsRecord(t *testing.T) {
	f := newFixture(t, repoBase(), good)
	_, rep := f.onBase(t)
	if got := names(t, rep.Dir); got != "anti-cheat.sandbox.json output" {
		t.Errorf("the run's folder holds %q", got)
	}
	if got := names(t, filepath.Join(rep.Dir, OutputFolder)); got != "anti-cheat.log boundary-anti-cheat.log" {
		t.Errorf("the output folder holds %q", got)
	}
	for check, start := range map[string]string{CheckAntiCheat: "$ sh run-tests.sh\n", CheckBoundary + "-" + CheckAntiCheat: "boundary-anti-cheat: passed\n"} {
		if out := output(t, result(t, rep, check)); !strings.HasPrefix(out, start) {
			t.Errorf("%s: its output file starts %q, want %q", check, out[:min(len(out), 80)], start)
		}
	}
	if left := names(t, f.tmp); left != "" {
		t.Errorf("temp directories left behind: %s", left)
	}
	notes := strings.Join(rep.Notes, "\n")
	if !strings.Contains(notes, "the gate's anti-cheat stage may have left running was not stopped") {
		t.Errorf("the report must say that the stage's sweep was not made: %v", rep.Notes)
	}
	if strings.Contains(notes, "process(es) running after its command had ended") {
		t.Errorf("a sweep that refused stopped nothing, and the report must not say it did: %v", rep.Notes)
	}
	if again, err := f.gate.RunOnBase(t.Context(), f.spec); err == nil || again.Verdict != "" || !strings.Contains(err.Error(), "a new attempt is a new run") {
		t.Errorf("a second run in one run directory must be refused with no verdict, got %q, %v", again.Verdict, err)
	}

	f = newFixture(t, repoBase(), good)
	f.gate.Keep = true
	_, rep = f.onBase(t)
	if _, err := os.Stat(filepath.Join(rep.Dir, "anti-cheat", "checkout", "strong_test.sh")); err != nil {
		t.Errorf("with Keep the stage stays: %v", err)
	}
	if left := names(t, f.tmp); left != "" {
		t.Errorf("with Keep the temp directories go all the same: %s", left)
	}
}

// No command runs on the base in a checkout whose boundary was not proven,
// and the check is handed the stage's own paths.
func TestNoCommandRunsOnTheBaseWithoutAProvenBoundary(t *testing.T) {
	f := newFixture(t, repoBase(), good)
	f.set(t, "boundary-open", "connect-direct")
	verdict, rep := f.onBase(t)
	if res := result(t, rep, CheckBoundary+"-"+CheckAntiCheat); verdict != BaseNotJudged || res.Passed || !strings.Contains(res.Detail, "connect-direct") || has(rep, CheckAntiCheat) || f.calls("exec-calls") != 0 {
		t.Errorf("want the boundary check failed by name, no command run, and the verdict %q, not %q:%s", BaseNotJudged, verdict, describe(rep))
	}

	f = newFixture(t, repoBase(), good)
	f.onBase(t)
	raw, err := os.ReadFile(filepath.Join(f.record, "boundary-args"))
	if err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(f.spec.RunDir, "gate", "anti-cheat")
	for _, want := range []string{"--closed-write\n" + stage + "\n", "--git-dir\n" + filepath.Join(stage, "checkout", ".git") + "\n"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the boundary check was not handed %q:\n%s", want, raw)
		}
	}
}

// Each failed check of the run on the base says who can mend it, and the
// verdict tells a command seen to pass there from one that could not be
// judged. A passed and a skipped check name no one.
func TestEachFailedCheckOfTheRunOnTheBaseSaysWhoCanMendIt(t *testing.T) {
	// The test command passes with the change, and does what the case says on
	// the base.
	onBase := func(script string) map[string]string {
		return with(map[string]string{"run-tests.sh": "if grep -q world greeting.txt; then exit 0; fi\n" + script})
	}
	weak := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["weak_test.sh"] = "grep -q hello greeting.txt\n"
	}
	unread := errors.New("git cat-file: object not found")
	const unjudged = "could not be judged, so it failed: on the base commit, `sh run-tests.sh` "
	for name, c := range map[string]struct {
		base    map[string]string
		change  func(tip map[string]string)
		setup   func(t *testing.T, f *fixture)
		check   string
		detail  string
		mend    string
		verdict BaseVerdict
	}{
		"tests that pass on the base": {repoBase(), weak, nil, CheckAntiCheat, "passes on the base commit", MendWork, BaseNotMet},
		"tests ended by a signal":     {onBase("kill -9 $$\n"), good, nil, CheckAntiCheat, unjudged + "was ended by a signal", MendWork, BaseNotJudged},
		"tests stopped at check_timeout": {onBase("sleep 30\n"), good, func(t *testing.T, f *fixture) {
			f.spec.Limits.CheckTimeout = 2 * time.Second
		}, CheckAntiCheat, unjudged + "did not finish in 2s", MendChief, BaseNotJudged},
		"an output cut short": {repoBase(), good, func(t *testing.T, f *fixture) {
			was := captureTo
			captureTo = func(*os.File) io.Writer { return failingWriter{} }
			t.Cleanup(func() { captureTo = was })
		}, CheckAntiCheat, unjudged + "ended, but its output could not be written in full", MendMachine, BaseNotJudged},
		"a boundary not proven": {repoBase(), good, func(t *testing.T, f *fixture) {
			f.set(t, "boundary-open", "connect-direct")
		}, CheckBoundary + "-" + CheckAntiCheat, "the boundary did not hold", MendMachine, BaseNotJudged},
		"the branch's changes not read": {repoBase(), good, func(t *testing.T, f *fixture) { f.repo.changesErr = unread },
			CheckAntiCheat, "the branch's changes could not be read", MendMachine, BaseNotJudged},
		"the base's settings not read": {gateBase(), good, func(t *testing.T, f *fixture) { f.repo.fileErrAt = map[string]error{File: unread} },
			CheckGateFile, "so the branch's tests were not run there", MendMachine, BaseNotJudged},
		"the base's settings not usable": {with(map[string]string{File: "test = \"sh run-tests.sh\"\n"}), good, nil,
			CheckGateFile, "so the branch's tests were not run there", MendChief, BaseNotJudged},
		"the base's settings listing gate_only tests": {with(map[string]string{File: "test = \"sh run-tests.sh\"\ntest_files = [\"*_test.sh\"]\ngate_only = [\"docker compose run tests\"]\n"}), good, nil,
			CheckGateFile, "so the branch's tests were not run there", MendChief, BaseNotJudged},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, c.base, c.change)
			if c.setup != nil {
				c.setup(t, f)
			}
			verdict, rep := f.onBase(t)
			if res := result(t, rep, c.check); verdict != c.verdict || res.Passed || res.Skipped || res.Mend != c.mend || !strings.Contains(res.Detail, c.detail) {
				t.Errorf("the %s check: passed %v, mend %q, the verdict %q; want it failed saying %q, mend %q, the verdict %q:%s", c.check, res.Passed, res.Mend, verdict, c.detail, c.mend, c.verdict, describe(rep))
			}
			marks(t, rep)
		})
	}

	// A skipped check names no one.
	f := newFixture(t, repoBase(), func(tip map[string]string) { tip["greeting.txt"] = "hello there\n" })
	_, rep := f.onBase(t)
	if res := result(t, rep, CheckAntiCheat); !res.Skipped || res.Mend != "" {
		t.Errorf("a skipped anti-cheat: %+v", res)
	}
	marks(t, rep)

	// A command cancelled with its caller could not be judged.
	f = newFixture(t, onBase("sleep 30\n"), good)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.spec.Progress = func(p Progress) {
		if p.Started {
			time.AfterFunc(200*time.Millisecond, cancel)
		}
	}
	got, err := f.gate.RunOnBase(ctx, f.spec)
	if res := result(t, asReport(got), CheckAntiCheat); err != nil || got.Verdict != BaseNotJudged || res.Mend != MendMachine || !strings.Contains(res.Detail, unjudged+"was cancelled") {
		t.Errorf("a cancelled run on the base: the verdict %q, %v:%s", got.Verdict, err, describe(asReport(got)))
	}
	if want := []BaseCommand{{"sh run-tests.sh", BaseUnjudged, MendMachine}}; !slices.Equal(got.Commands, want) {
		t.Errorf("a cancelled command is no timed-out one: %+v, want %+v", got.Commands, want)
	}
}
