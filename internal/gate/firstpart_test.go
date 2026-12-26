package gate

import (
	"errors"
	"strings"
	"testing"
)

// guardedBase is gateBase with tests of the outside under e2e/ and a contract
// file, so that every check of the first part has something to judge.
func guardedBase() map[string]string {
	base := gateBase()
	for p, content := range outsideBase() {
		if p != FrontMatterFile {
			base[p] = content
		}
	}
	for _, p := range []string{"proto/user.proto", "contract.sh"} {
		base[p] = contractBase()[p]
	}
	return base
}

// The first part's checks are judged in one order, each under its own name: a
// branch that touches gate.toml validly, on a Builder with tests of the
// outside, and changes a contract file without an allowance gets each of them
// and nothing after.
func TestTheFirstPartJudgesItsChecksInItsOrder(t *testing.T) {
	f := newFixture(t, guardedBase(), func(tip map[string]string) {
		good(tip)
		tip[File] = baseGate + "# the same commands, said again\n"
		tip["proto/user.proto"] = "message User { string name = 1; string email = 2; }\n"
	})
	f.spec.OutsideTests = []string{"e2e/"}
	f.spec.Contract = ContractFrom(apiBuilder)
	rep := f.run(t)
	want := "gate-file gate-file-branch diff-size path-collisions protected-tests outside-tests contract leak-scan"
	if got := order(rep); got != want {
		t.Errorf("the first part judged %q, want %q:%s", got, want, describe(rep))
	}
	if res := result(t, rep, CheckContract); res.Passed || f.calls("srt-calls") != 0 {
		t.Errorf("the contract file changed without an allowance ends the run:%s", describe(rep))
	}
}

// A branch whose changes cannot be read has one result, diff-size failed as
// the machine's: the base's settings are not read, and nothing is started.
func TestChangesThatCannotBeReadAreTheRunsOnlyResult(t *testing.T) {
	f := newFixture(t, repoBase(), good)
	f.repo.changesErr = errors.New("git diff: object not found")
	rep := f.run(t)
	if got := order(rep); got != CheckDiffSize {
		t.Fatalf("the run judged %q, want diff-size alone:%s", got, describe(rep))
	}
	if res := rep.Results[0]; res.Passed || res.Mend != MendMachine || rep.Passed {
		t.Errorf("want diff-size failed as the machine's:%s", describe(rep))
	}
	if f.calls("srt-calls") != 0 || f.calls("exec-calls") != 0 || len(f.repo.snapshots) != 0 {
		t.Errorf("nothing is started: %d sandbox starts, checkouts %v", f.calls("srt-calls"), f.repo.snapshots)
	}
}

// Where the base's settings cannot be used, or their read failed, gate-file
// is the run's only result.
func TestABaseSettingsFileThatFailsIsTheRunsOnlyResult(t *testing.T) {
	for name, c := range map[string]struct {
		base  map[string]string
		setup func(f *fixture)
		mend  string
	}{
		"settings that cannot be used": {with(map[string]string{File: "test = \"sh run-tests.sh\"\n"}), nil, MendChief},
		"settings whose read failed": {gateBase(), func(f *fixture) {
			f.repo.fileErrAt = map[string]error{File: errors.New("git cat-file: object not found")}
		}, MendMachine},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, c.base, good)
			if c.setup != nil {
				c.setup(f)
			}
			rep := f.run(t)
			if got := order(rep); got != CheckGateFile {
				t.Fatalf("the run judged %q, want gate-file alone:%s", got, describe(rep))
			}
			if res := rep.Results[0]; res.Passed || res.Mend != c.mend || f.calls("srt-calls") != 0 {
				t.Errorf("want gate-file failed as %q and nothing started:%s", c.mend, describe(rep))
			}
		})
	}
}

// A branch that fails every check of the diff at once is told each failure:
// every one of them is judged, and the leak scan after them, before the run
// ends with nothing started.
func TestEveryCheckOfTheDiffIsJudgedWhenSeveralFail(t *testing.T) {
	f := newFixture(t, guardedBase(), func(tip map[string]string) {
		good(tip)
		tip["Greeting.txt"] = "hello\n"
		tip["regression/bug_test.sh"] = "true\n"
		tip["e2e/cli_test.sh"] = "false\n"
		tip["proto/user.proto"] = "message User {}\n"
	})
	f.spec.OutsideTests = []string{"e2e/"}
	f.spec.Contract = ContractFrom(apiBuilder)
	f.spec.Limits.MaxDiffLines = 1
	rep := f.run(t)
	for _, check := range []string{CheckDiffSize, CheckPaths, CheckProtected, CheckOutside, CheckContract} {
		if res := result(t, rep, check); res.Passed {
			t.Errorf("%s passed:%s", check, describe(rep))
		}
	}
	if !has(rep, CheckLeakScan) {
		t.Errorf("the leak scan is judged after the failures:%s", describe(rep))
	}
	if rep.Passed || f.calls("srt-calls") != 0 || len(f.repo.snapshots) != 0 {
		t.Errorf("nothing is started: %d sandbox starts, checkouts %v", f.calls("srt-calls"), f.repo.snapshots)
	}
}

// The base's settings are read as a later claim reads them: a file one byte
// over the bound, or a folder at the file's path, is a read the machine
// failed; a file that names no command is read, and nothing is run by it.
func TestTheBaseSettingsFileIsReadWithinItsBound(t *testing.T) {
	for name, base := range map[string]map[string]string{
		"a file one byte over the bound": with(map[string]string{File: sizedGate(65537)}),
		"a folder at the file's path":    with(map[string]string{File + "/inside": "test = \"true\"\n"}),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, base, good)
			rep := f.run(t)
			if res := result(t, rep, CheckGateFile); res.Passed || res.Mend != MendMachine || rep.Passed {
				t.Errorf("want gate-file failed as the machine's:%s", describe(rep))
			}
			if f.calls("srt-calls") != 0 || f.calls("exec-calls") != 0 {
				t.Errorf("no command runs:%s", describe(rep))
			}
		})
	}

	t.Run("settings that name no command", func(t *testing.T) {
		base := gateBase()
		base[File] = "test_files = [\"*_test.sh\"]\nprotected = [\"regression/\"]\n"
		f := newFixture(t, base, good)
		rep := f.run(t)
		res := result(t, rep, CheckGateFile)
		if !res.Passed || !strings.HasSuffix(res.Detail, "; it names no command") || !rep.Passed {
			t.Errorf("want gate-file passed, its detail ending that it names no command:%s", describe(rep))
		}
		notes := strings.Join(rep.Notes, "\n")
		for _, fact := range []string{"repository's own settings name no command", File + " at the base commit"} {
			if !strings.Contains(notes, fact) {
				t.Errorf("the notes lack %q: %v", fact, rep.Notes)
			}
		}
		if f.calls("srt-calls") != 0 || len(f.repo.snapshots) != 0 {
			t.Errorf("no sandbox is started: %d starts, checkouts %v", f.calls("srt-calls"), f.repo.snapshots)
		}
	})
}

// A contract check is the charter's, so it runs where the repository's own
// settings name no command, and no note says then that nothing was run.
func TestTheChartersContractCheckRunsWhereTheRepositorysSettingsNameNoCommand(t *testing.T) {
	none := contractBase()
	delete(none, FrontMatterFile)
	empty := contractBase()
	delete(empty, FrontMatterFile)
	empty[File] = "test_files = [\"*_test.sh\"]\n"
	for name, base := range map[string]map[string]string{"no settings at the base": none, "settings that name no command": empty} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, base, good)
			f.spec.Contract = ContractFrom(apiBuilder)
			rep := f.run(t)
			if res := result(t, rep, CheckContract); !res.Passed || f.calls("exec-calls") != 1 || !rep.Passed {
				t.Errorf("want the contract check run, alone, and passed; %d commands ran:%s", f.calls("exec-calls"), describe(rep))
			}
			notes := strings.Join(rep.Notes, "\n")
			if !strings.Contains(notes, "repository's own settings name no command") {
				t.Errorf("the notes must say whose settings name no command: %v", rep.Notes)
			}
			for _, untrue := range []string{"ran none", "ran no command", "only the checks made from the diff"} {
				if strings.Contains(notes, untrue) {
					t.Errorf("a command ran, and a note says %q: %v", untrue, rep.Notes)
				}
			}
		})
	}
}

// The diff limit is a count, compared as one: with a limit of 200, a diff of
// 200 lines passes and one of 201 fails.
func TestADiffOneLineOverItsLimitFails(t *testing.T) {
	for lines, passes := range map[int]bool{200: true, 201: false} {
		f := newFixture(t, repoBase(), func(tip map[string]string) {
			// One line deleted, and the rest added.
			tip["greeting.txt"] = strings.Repeat("hello world\n", lines-1)
		})
		f.spec.Limits.MaxDiffLines = 200
		rep := f.run(t)
		if res := result(t, rep, CheckDiffSize); res.Passed != passes || rep.DiffLines != lines {
			t.Errorf("a diff of %d lines: passed %v, counted %d:%s", lines, res.Passed, rep.DiffLines, describe(rep))
		}
	}
}

// The diff-size output file lists the changes largest first.
func TestTheDiffSizeOutputListsTheLargestChangeFirst(t *testing.T) {
	f := newFixture(t, repoBase(), func(tip map[string]string) {
		tip["a.txt"] = "1\n"
		tip["b.txt"] = "1\n2\n3\n4\n5\n"
		tip["c.txt"] = "1\n2\n3\n"
	})
	rep := f.run(t)
	out := output(t, result(t, rep, CheckDiffSize))
	want := "A  +5 -0  b.txt\nA  +3 -0  c.txt\nA  +1 -0  a.txt\n"
	if !strings.Contains(out, want) {
		t.Errorf("the output file lists the changes:\n%s\nwant them in the order:\n%s", out, want)
	}
}
