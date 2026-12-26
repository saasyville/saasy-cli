package gate

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A machine test runs the test command and each tier of the base's settings
// on the branch's commit, each in a checkout and a boundary of its own, and
// nothing else a gate has: no check from the diff, no lint.
func TestTheMachineTestRunsTheTestCommandsAloneOnTheBranchsCommit(t *testing.T) {
	f := newFixture(t, tieredBase(), func(tip map[string]string) {
		good(tip)
		// The branch's own settings and a diff over the limit change nothing.
		tip[FrontMatterFile] = testingMD("test: sh other.sh\ntest_files: [\"*_test.sh\"]\n")
		tip["long.txt"] = strings.Repeat("a line\n", 300)
	})
	got, err := f.gate.MachineTest(t.Context(), f.spec)
	if err != nil {
		t.Fatal(err)
	}
	rep := Report{Results: got.Results, Notes: got.Notes, Dir: got.Dir}
	if want := []BaseCommand{{Line: "sh run-tests.sh", End: BasePassed}, {Line: "sh run-tiers.sh", End: BasePassed}}; got.Verdict != MachinePassed || !slices.Equal(got.Commands, want) {
		t.Errorf("the verdict is %q from %+v, want %q from %+v:%s", got.Verdict, got.Commands, MachinePassed, want, describe(rep))
	}
	if order(rep) != "boundary-test test boundary-test-tier-1 test-tier-1" {
		t.Errorf("the checks made are %q", order(rep))
	}
	gate := filepath.Join(f.spec.RunDir, "gate")
	want := tipID + " " + filepath.Join(gate, "test", "checkout") + "\n" + tipID + " " + filepath.Join(gate, "test-tier-1", "checkout")
	if made := strings.Join(f.repo.snapshots, "\n"); made != want || f.calls("exec-calls") != 2 {
		t.Errorf("checkouts made:\n%s\nwant:\n%s\nand two commands run, not %d", made, want, f.calls("exec-calls"))
	}
	if got.Dir != gate || names(t, gate) != "output test-tier-1.sandbox.json test.sandbox.json" || names(t, f.tmp) != "" {
		t.Errorf("the run's folder %s holds %q, and the temp folder %q", got.Dir, names(t, gate), names(t, f.tmp))
	}
	runtimeKeptApart(t, f)
	marks(t, rep)
}

// A machine test passes where every command passed alone, and tells a command
// that failed from one that could not be judged, with who can mend that one.
func TestTheMachineTestTellsAFailedCommandFromOneNotJudged(t *testing.T) {
	scripts := func(test, tier string) map[string]string {
		base := tieredBase()
		base["run-tests.sh"], base["run-tiers.sh"] = test, tier
		return base
	}
	ended := func(test BaseEnd, testMend string, tier BaseEnd, tierMend string) []BaseCommand {
		return []BaseCommand{{"sh run-tests.sh", test, testMend}, {"sh run-tiers.sh", tier, tierMend}}
	}
	for name, c := range map[string]struct {
		base     map[string]string
		setup    func(t *testing.T, f *fixture)
		verdict  MachineVerdict
		commands []BaseCommand
	}{
		"one failed":                       {scripts("exit 0\n", "exit 1\n"), nil, MachineFailed, ended(BasePassed, "", BaseFailed, "")},
		"one failed beside one not judged": {scripts("exit 1\n", "kill -9 $$\n"), nil, MachineFailed, ended(BaseFailed, "", BaseUnjudged, MendWork)},
		"one failed after one not judged":  {scripts("kill -9 $$\n", "exit 1\n"), nil, MachineFailed, ended(BaseUnjudged, MendWork, BaseFailed, "")},
		"one ended by a signal":            {scripts("kill -9 $$\n", "exit 0\n"), nil, MachineNotJudged, ended(BaseUnjudged, MendWork, BasePassed, "")},
		"one that timed out": {scripts("exit 0\n", "sleep 30\n"), func(t *testing.T, f *fixture) { f.spec.Limits.CheckTimeout = 2 * time.Second },
			MachineNotJudged, ended(BasePassed, "", BaseTimedOut, MendChief)},
		"no boundary proven": {scripts("exit 0\n", "exit 0\n"), func(t *testing.T, f *fixture) { f.set(t, "boundary-open", "connect-direct") },
			MachineNotJudged, ended(BaseNotRun, MendMachine, BaseNotRun, MendMachine)},
		"no status reported": {scripts("exit 0\n", "exit 0\n"), func(t *testing.T, f *fixture) { f.set(t, "srt-drops", "") },
			MachineNotJudged, ended(BaseUnjudged, MendMachine, BaseUnjudged, MendMachine)},
		"no test command":     {with(map[string]string{File: "lint = \"sh lint.sh\"\n"}), nil, MachineNotJudged, nil},
		"settings not usable": {with(map[string]string{File: "test = 3\n"}), nil, MachineNotJudged, nil},
		"settings not read":   {gateBase(), func(t *testing.T, f *fixture) { f.repo.fileErrAt = map[string]error{File: errors.New("unread")} }, MachineNotJudged, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, c.base, good)
			if c.setup != nil {
				c.setup(t, f)
			}
			got, err := f.gate.MachineTest(t.Context(), f.spec)
			if err != nil {
				t.Fatal(err)
			}
			rep := Report{Results: got.Results, Notes: got.Notes, Dir: got.Dir}
			if got.Verdict != c.verdict || !slices.Equal(got.Commands, c.commands) {
				t.Errorf("the verdict is %q from %+v, want %q from %+v:%s", got.Verdict, got.Commands, c.verdict, c.commands, describe(rep))
			}
			for _, cmd := range got.Commands {
				if !cmd.End.MendedBy(cmd.Mender()) {
					t.Errorf("%q is mended by %q, a pair that no run is said to give", cmd.End, cmd.Mender())
				}
			}
			marks(t, rep)
		})
	}
}

// Beside each end of a command stands only who a run can say mends it.
func TestEachEndOfACommandIsMendedByWhoARunSays(t *testing.T) {
	all := []Mender{MenderNone, MenderWork, MenderChief, MenderMachine}
	for end, want := range map[BaseEnd][]Mender{
		BaseFailed: {MenderNone}, BasePassed: {MenderNone}, BaseTimedOut: {MenderChief},
		BaseUnjudged: {MenderWork, MenderMachine}, BaseNotRun: {MenderMachine}, "slept": nil,
	} {
		for _, m := range append(all, "nobody") {
			if end.MendedBy(m) != slices.Contains(want, m) {
				t.Errorf("%q mended by %q: %v", end, m, end.MendedBy(m))
			}
		}
	}
}
