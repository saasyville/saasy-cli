package gate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/lanes"
)

// A gate's commands as one CI job: when a lane is asked for and given back, and
// what stops commands that no limit of their own stops.

// A lane is asked for once the change alone was judged, for the commands there
// are and the limit they are held to, and given back once the last has ended. So
// it is where a check of the change alone failed that lets the commands run.
func TestALaneIsHeldFromBeforeTheFirstCommandToTheEndOfTheLast(t *testing.T) {
	narrows := func(tip map[string]string) {
		edited(t, tip, record, func(d map[string]any) { object(d, "properties", "status")["enum"] = []any{"open"} })
	}
	for name, c := range map[string]struct {
		change func(tip map[string]string)
		failed string
	}{
		"no check failed":            {good, ""},
		"the leak scan hit":          {func(tip map[string]string) { good(tip); tip["new.go"] = "// see qa-3f9a1c2\n" }, CheckLeakScan},
		"a schema check that failed": {narrows, CheckContract},
	} {
		f := newFixture(t, with(schemaFiles(t)), c.change)
		f.spec.Contract = Contract{Paths: []string{"schema"}, Check: config.ContractJSONSchema}
		f.spec.ContractAllowance = []string{record}
		var steps []string
		f.spec.Progress = func(p Progress) {
			switch {
			case p.Started:
				steps = append(steps, p.Check+" starts")
			case p.Check == CheckLeakScan || p.Check == CheckContract || p.Check == CheckTest || p.Check == CheckLint:
				steps = append(steps, p.Check+" ends")
			}
		}
		var asked Job
		f.spec.Lane = func(_ context.Context, job Job) (func(), error) {
			asked, steps = job, append(steps, "lane")
			return func() { steps = append(steps, "free") }, nil
		}
		rep := f.run(t)
		if got := strings.Join(steps, ", "); strings.Join(rep.Failed(), " ") != c.failed || rep.Passed != (c.failed == "") || got != "leak-scan ends, contract ends, lane, test starts, test ends, lint starts, lint ends, free" {
			t.Errorf("%s: the steps: %q%s", name, got, describe(rep))
		}
		if asked != (Job{Commands: 2, Limit: JobLimit(2, 30*time.Second)}) {
			t.Errorf("%s: asked for %+v", name, asked)
		}
	}
	if JobLimit(2, time.Minute) <= JobLimit(1, time.Minute) || JobLimit(1, time.Hour) < 2*time.Hour {
		t.Errorf("the limits are %s and %s", JobLimit(1, time.Minute), JobLimit(2, time.Minute))
	}
}

// A gate that fails on the change alone asks for no lane, and neither does one
// that has no command to run.
func TestAGateWithNoCommandToRunAsksForNoLane(t *testing.T) {
	bare := repoBase()
	delete(bare, FrontMatterFile)
	for name, c := range map[string]struct {
		base   map[string]string
		lines  int
		passes bool
	}{"a diff past its limit": {repoBase(), 1, false}, "no settings at the base": {bare, 200, true}} {
		f := newFixture(t, c.base, good)
		f.spec.Limits.MaxDiffLines = c.lines
		f.spec.Lane = func(context.Context, Job) (func(), error) {
			t.Errorf("%s: a lane was asked for", name)
			return func() {}, nil
		}
		if rep := f.run(t); rep.Passed != c.passes || has(rep, CheckTest) {
			t.Errorf("%s:%s", name, describe(rep))
		}
	}
}

// Where no lane is given no command runs: the gate's error is the lane's own, and
// its report is of a gate that did not pass.
func TestAGateThatIsGivenNoLaneRunsNoCommand(t *testing.T) {
	f := newFixture(t, repoBase(), good)
	none := errors.New("no lane")
	f.spec.Lane = func(context.Context, Job) (func(), error) { return nil, none }
	rep, err := f.gate.Run(t.Context(), f.spec)
	if !errors.Is(err, none) || rep.Passed || len(rep.Failed()) != 0 || !has(rep, CheckDiffSize) || f.calls("srt-calls") != 0 {
		t.Errorf("%v; %d calls of the sandbox%s", err, f.calls("srt-calls"), describe(rep))
	}
}

// A command that hangs, its own limit out of reach, is stopped at the limit of
// all the commands together, and those left are not started: each fails as the
// machine's to mend, and the lane is given back.
func TestAHangingCommandHoldsTheLaneNoLongerThanTheJobsLimit(t *testing.T) {
	base := repoBase()
	base["run-tests.sh"] = "sleep 60\n"
	f := newFixture(t, base, good)
	f.spec.Limits.CheckTimeout = time.Hour
	f.gate.jobLimit = func(int, time.Duration) time.Duration { return 3 * time.Second }
	var held time.Duration
	f.spec.Lane = func(context.Context, Job) (func(), error) {
		from := time.Now()
		return func() { held = time.Since(from) }, nil
	}
	rep := f.run(t)
	if held == 0 || held > 30*time.Second {
		t.Errorf("the lane was held for %s", held)
	}
	for check, want := range map[string]string{CheckTest: "was stopped", CheckLint: "was not started"} {
		if res := result(t, rep, check); res.Passed || res.Mend != MendMachine || !strings.Contains(res.Detail, want) || !strings.Contains(res.Detail, "had not ended in 3s") {
			t.Errorf("%s: %+v", check, res)
		}
	}
	if rep.Passed || has(rep, CheckBoundary+"-"+CheckLint) {
		t.Errorf("a stage was made for a command that was not started:%s", describe(rep))
	}
}

// A command that the gate starts does not have the lane's file open, so that
// nothing it leaves behind could hold the lane. The command says the inode of
// each file that it has open; one opened to be handed on shows that it would.
func TestACommandDoesNotHaveTheLanesFileOpen(t *testing.T) {
	p, handed := config.Paths{Root: t.TempDir()}, filepath.Join(t.TempDir(), "handed")
	fd, err := syscall.Open(handed, syscall.O_RDWR|syscall.O_CREAT, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	base := repoBase()
	base["run-tests.sh"] = "ls -Li /dev/fd/ | while read number name; do echo open: $number.; done\n"
	f := newFixture(t, base, good)
	f.spec.Lane = func(context.Context, Job) (func(), error) {
		lane, _, err := lanes.NewCITurn(p, lanes.CIRealRun, lanes.PlaceHolder{Project: "p", Ticket: "ex-1234567", PID: os.Getpid(), Since: time.Now()}).Take(1)
		if err != nil || lane == nil {
			t.Fatalf("no lane: %v", err)
		}
		return func() { _ = lane.Close() }, nil
	}
	rep := f.run(t)
	said := output(t, result(t, rep, CheckTest))
	open := func(path string) bool {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(said, fmt.Sprintf("open: %d.\n", info.Sys().(*syscall.Stat_t).Ino))
	}
	if !rep.Passed || !open(handed) {
		t.Fatalf("the command does not say a file it was handed, so nothing is shown: %s%s", said, describe(rep))
	}
	if open(p.CILane(1)) {
		t.Errorf("the command has the lane's file open: %s", said)
	}
}
