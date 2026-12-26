package gate

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// lintOnly is repoBase with a lint command alone, running script.
func lintOnly(script string) map[string]string {
	return with(map[string]string{FrontMatterFile: testingMD("lint: sh lint.sh\n"), "lint.sh": script})
}

// A sandbox wrapper that cannot be started once the stage's boundary was
// proven fails the command's check as the machine's.
func TestACommandWhoseSandboxCannotStartIsTheMachines(t *testing.T) {
	f := newFixture(t, lintOnly("exit 0\n"), func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
	f.spec.Progress = func(p Progress) {
		if !p.Started && p.Check == CheckBoundary+"-"+CheckLint && p.Result.Passed {
			if err := os.Chmod(f.gate.Sandbox, 0o644); err != nil {
				t.Error(err)
			}
		}
	}
	rep := f.run(t)
	if !result(t, rep, CheckBoundary+"-"+CheckLint).Passed {
		t.Fatalf("the boundary is proven first:%s", describe(rep))
	}
	if res := result(t, rep, CheckLint); res.Passed || res.Mend != MendMachine || !strings.Contains(res.Detail, "could not be started inside the sandbox") {
		t.Errorf("want the lint check failed as the machine's:%s", describe(rep))
	}
}

// Every result's output file is <run folder>/gate/output/<check>.log. A
// command's starts with its command line; every other check's with its
// verdict.
func TestEachOutputFileIsNamedForItsCheckAndStartsWithWhatItIs(t *testing.T) {
	f := newFixture(t, repoBase(), func(tip map[string]string) {
		good(tip)
		// A hit, so that a check that is no command fails, and the commands
		// still run.
		tip["new.go"] = "// see qa-3f9a1c2\n"
	})
	rep := f.run(t)
	if result(t, rep, CheckLeakScan).Passed || !has(rep, CheckTest) {
		t.Fatalf("want the leak scan failed and the commands run:%s", describe(rep))
	}
	for _, res := range rep.Results {
		if res.Skipped {
			continue
		}
		if want := filepath.Join(f.spec.RunDir, "gate", "output", res.Check+".log"); res.OutputPath != want {
			t.Errorf("%s: its output file is %s, want %s", res.Check, res.OutputPath, want)
		}
		start := res.Check + ": passed\n"
		if !res.Passed {
			start = res.Check + ": FAILED\n"
		}
		if res.Command != "" {
			start = "$ " + res.Command + "\n"
		}
		if out := output(t, res); !strings.HasPrefix(out, start) {
			t.Errorf("%s: its output file starts %q, want %q", res.Check, out[:min(len(out), 80)], start)
		}
	}
}

// A command whose output could not be written in full has no verdict of its
// own kept: an exit of 1 or a signal is the machine's then, and only a
// command stopped at check_timeout stays the Chief's.
func TestACommandWhoseOutputWasCutIsJudgedByWhatTheCutLeaves(t *testing.T) {
	for name, c := range map[string]struct {
		script  string
		timeout time.Duration
		mend    string
		detail  string
	}{
		"an exit of 1":       {"echo started\nexit 1\n", 0, MendMachine, "could not be written in full"},
		"a signal":           {"echo started\nkill -9 $$\n", 0, MendMachine, "could not be written in full"},
		"past check_timeout": {"echo started\nsleep 30\n", time.Second, MendChief, "did not finish in 1s"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, lintOnly(c.script), func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
			if c.timeout != 0 {
				f.spec.Limits.CheckTimeout = c.timeout
			}
			was := captureTo
			captureTo = func(file *os.File) io.Writer {
				if filepath.Base(file.Name()) == CheckLint+".log" {
					return failingWriter{}
				}
				return file
			}
			t.Cleanup(func() { captureTo = was })
			rep := f.run(t)
			if res := result(t, rep, CheckLint); res.Passed || res.Mend != c.mend || !strings.Contains(res.Detail, c.detail) {
				t.Errorf("want the lint check failed as %q, saying %q:%s", c.mend, c.detail, describe(rep))
			}
		})
	}
}

// A stage is taken away as its command ends: when the lint command starts,
// the test stage's folder and the folder it was moved into are gone.
func TestAStageIsGoneBeforeTheNextCommandStarts(t *testing.T) {
	f := newFixture(t, repoBase(), good)
	gate := filepath.Join(f.spec.RunDir, "gate")
	var left []string
	started := false
	f.spec.Progress = func(p Progress) {
		if p.Started && p.Check == CheckLint {
			started = true
			for _, dir := range []string{"test", ".removed-test"} {
				if _, err := os.Lstat(filepath.Join(gate, dir)); err == nil {
					left = append(left, dir)
				}
			}
		}
	}
	rep := f.run(t)
	if !started || !rep.Passed {
		t.Fatalf("want the lint command started and the gate passed:%s", describe(rep))
	}
	if len(left) != 0 {
		t.Errorf("when the lint command started, the gate's folder still held %v", left)
	}
}

// What a stage's command left running is said once, in one note naming the
// count, however often the stage is taken away.
func TestAStagesLeftProcessesAreNotedOnce(t *testing.T) {
	dir := t.TempDir()
	st := &stage{name: CheckTest, dir: filepath.Join(dir, CheckTest), leftover: 2}
	if err := os.Mkdir(st.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r := &run{gate: &Gate{}, rep: &Report{}}
	r.remove(st)
	r.remove(st)
	if len(r.rep.Notes) != 1 || !strings.Contains(r.rep.Notes[0], "The gate's test stage left 2 process(es) running after its command had ended") {
		t.Errorf("want one note of the 2 processes, got %q", r.rep.Notes)
	}
}

// A stage folder that cannot be removed is noted as still on disk, and the
// gate passes all the same.
func TestAStageFolderThatCannotBeRemovedIsNoted(t *testing.T) {
	f := newFixture(t, lintOnly("exit 0\n"), func(tip map[string]string) { tip["greeting.txt"] = "hello world\n" })
	gate := filepath.Join(f.spec.RunDir, "gate")
	f.spec.Progress = func(p Progress) {
		if p.Started && p.Check == CheckLint {
			if err := os.Chmod(gate, 0o500); err != nil {
				t.Error(err)
			}
		}
	}
	t.Cleanup(func() { os.Chmod(gate, 0o700) })
	rep := f.run(t)
	if !rep.Passed {
		t.Fatalf("want the gate passed:%s", describe(rep))
	}
	if notes := strings.Join(rep.Notes, "\n"); !strings.Contains(notes, "A folder of the gate's lint stage could not be removed and is still on disk: "+filepath.Join(gate, CheckLint)) {
		t.Errorf("want a note that the lint stage's folder is still on disk: %v", rep.Notes)
	}
}

// A skipped anti-cheat has no output file.
func TestASkippedAntiCheatLeavesNoOutputFile(t *testing.T) {
	f := newFixture(t, repoBase(), func(tip map[string]string) { tip["greeting.txt"] = "hello there\n" })
	_, rep := f.onBase(t)
	res := result(t, rep, CheckAntiCheat)
	if !res.Skipped || res.OutputPath != "" {
		t.Fatalf("want the anti-cheat skipped with no output file: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(f.spec.RunDir, "gate", "output", CheckAntiCheat+".log")); err == nil {
		t.Error("a skipped anti-cheat left an output file")
	}
}

// The report's test files are the base's test_files' matches, whatever the
// branch rewrites the patterns to.
func TestTheReportsTestFilesFollowTheBasesPatterns(t *testing.T) {
	f := newFixture(t, with(map[string]string{"a_test.sh": "true\n", "b_spec.sh": "true\n"}), func(tip map[string]string) {
		tip[FrontMatterFile] = testingMD("test: sh run-tests.sh\nlint: sh lint.sh\ntest_files: [\"*_spec.sh\"]\nprotected: [\"regression/\"]\n")
		tip["a_test.sh"] = "true\ntrue\n"
		tip["b_spec.sh"] = "true\ntrue\n"
	})
	rep := f.run(t)
	if !result(t, rep, CheckGateFileBranch).Passed {
		t.Fatalf("the branch's patterns are valid:%s", describe(rep))
	}
	var listed []string
	for _, ch := range rep.TestFiles {
		listed = append(listed, ch.Path)
	}
	if strings.Join(listed, " ") != "a_test.sh" {
		t.Errorf("the report lists the test files %v, want a_test.sh alone", listed)
	}
}

// A branch that changes a file named .gitattributes, at the top or in a
// folder, is noted naming it; a name that only ends so is not.
func TestABranchThatChangesGitAttributesIsNoted(t *testing.T) {
	for p, noted := range map[string]bool{".gitattributes": true, "sub/.gitattributes": true, "notes.gitattributes": false} {
		f := newFixture(t, repoBase(), func(tip map[string]string) { tip[p] = "*.bin binary\n" })
		rep := f.run(t)
		notes := strings.Join(rep.Notes, "\n")
		if got := strings.Contains(notes, "This branch changes "+p+". Git attributes decide"); got != noted {
			t.Errorf("%s: noted %v, want %v: %v", p, got, noted, rep.Notes)
		}
		if !noted && strings.Contains(notes, "Git attributes") {
			t.Errorf("%s: a note of git attributes: %v", p, rep.Notes)
		}
	}
}
