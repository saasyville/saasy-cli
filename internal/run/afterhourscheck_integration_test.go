//go:build integration

package run

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// aPin is a pin the config takes. What it names is not there.
var aPin = config.Pin{
	Claude:  config.PinnedTool{Path: "/opt/claude", Version: "1.0.0", SHA256: strings.Repeat("a", 64)},
	Runtime: config.PinnedTool{Path: "/opt/srt", Version: "1.0.0", SHA256: strings.Repeat("b", 64)},
	Node:    config.PinnedTool{Path: "/opt/node", Version: "1.0.0", SHA256: strings.Repeat("c", 64)},
}

// nightly is mergedRun's world, its charter listing the check for after hours,
// its machine pinned with files that verify, and the config root this process's.
func nightly(t *testing.T) (*scratch, string) {
	t.Helper()
	s, _, tk, _ := mergedRun(t)
	t.Setenv("SAASY_HOME", s.p.Root)
	testutil.CharterCommit(t, s.p.Charter("proj"), map[string]string{
		"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain") + "\n[[after_hours]]\njob = \"fail-to-pass\"\n",
	}, "the check after hours")
	cfg, err := config.Read(s.p)
	if err != nil {
		t.Fatal(err)
	}
	pinned := aPin
	cfg.Pin = &pinned
	if err := config.Save(s.p, cfg); err != nil {
		t.Fatal(err)
	}
	pinVerifies(t, func() error { return nil })
	return s, tk.ID
}

// pinVerifies has the pin's check come to what verify returns, until the test
// ends.
func pinVerifies(t *testing.T, verify func() error) {
	t.Helper()
	was := verifyPin
	t.Cleanup(func() { verifyPin = was })
	verifyPin = func(_ config.Paths, pinned config.Pin) error {
		if pinned.Runtime != aPin.Runtime {
			t.Errorf("another pin than the config's is checked: %+v", pinned)
		}
		return verify()
	}
}

// piece runs the hidden command by the arguments the daemon gives, runner in
// the gate's place, and returns what it printed, and said on standard error.
func piece(ctx context.Context, runner BaseRunner, args ...string) (stdout, stderr string, err error) {
	var printed, said bytes.Buffer
	out := &cli.Output{Stdout: &printed, Stderr: &said}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	group := &cobra.Command{Use: "after-hours"}
	group.AddCommand(NewFailToPassCmd(out, func(config.Pin) BaseRunner { return runner }))
	root.AddCommand(group)
	root.SetArgs(args)
	err = root.ExecuteContext(ctx)
	return printed.String(), said.String(), err
}

// answered is the one JSON object a piece printed, with nothing after it.
func answered(t *testing.T, stdout string, err error) FailToPassWorked {
	t.Helper()
	var worked FailToPassWorked
	if bad := json.Unmarshal([]byte(stdout), &worked); err != nil || bad != nil {
		t.Fatalf("the command ended with %v, and what it printed is no answer alone: %v\n%s", err, bad, stdout)
	}
	return worked
}

// The hidden command, by the arguments the daemon starts it with, does one
// piece of the night it is given and prints that alone: the group's machine
// test, and then the ticket's check. The night is the one of the time given,
// by the date there, and not of the clock here.
func TestTheHiddenCommandDoesOnePieceOfTheNightItIsGiven(t *testing.T) {
	s, ticketID := nightly(t)
	night := time.Date(2026, 3, 8, 23, 0, 0, 0, time.FixedZone("", -5*60*60))
	args := FailToPassArgs("proj", night)
	ran := &checkedOut{files: map[string]string{}}
	stdout, _, err := piece(t.Context(), ran, args...)
	if got := answered(t, stdout, err); got.Did != DidMachineTest || got.Machine == nil || got.Machine.End != MachineTestPassed {
		t.Fatalf("the first call did %+v", got)
	}
	if n, err := ReadFailToPassNights(s.p, "proj"); err != nil || n == nil || n.Night != "2026-03-08" {
		t.Errorf("the night kept is %+v, %v; want the date of the time given", n, err)
	}
	stdout, _, err = piece(t.Context(), ran, args...)
	if got := answered(t, stdout, err); got.Did != DidCheck || got.Ticket != ticketID || got.Check == nil || got.Check.End != FailToPassMet {
		t.Fatalf("the second call did %+v", got)
	}
	stdout, _, err = piece(t.Context(), ran, args...)
	if got := answered(t, stdout, err); got.Did != DidAll {
		t.Errorf("the third call did %+v", got)
	}
}

// What the setup finds wrong is an error that says it, with nothing printed and
// no night begun.
func TestAPieceThatCannotBeSetUpPrintsNoAnswer(t *testing.T) {
	s, _ := nightly(t)
	args := FailToPassArgs("proj", time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC))
	refused := func(name string, args []string, facts ...string) {
		t.Helper()
		stdout, _, err := piece(t.Context(), &checkedOut{}, args...)
		if err == nil || stdout != "" {
			t.Fatalf("%s: printed %q, %v; want an error alone", name, stdout, err)
		}
		testutil.SaysEach(t, name, err.Error(), facts...)
	}
	refused("a night that is no time", []string{"after-hours", "fail-to-pass", "--project", "proj", "--night", "tonight"}, "--night", "tonight")
	refused("no night", []string{"after-hours", "fail-to-pass", "--project", "proj"}, "night")
	refused("another project", FailToPassArgs("other", time.Now()), "other")

	pinVerifies(t, func() error { return errors.New("the interpreter changed") })
	refused("a pinned file that changed", args, "the interpreter changed")
	pinVerifies(t, func() error { return nil })

	testutil.CharterCommit(t, s.p.Charter("proj"), map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain")}, "no job")
	refused("a charter that lists no job", args, "proj", string(charter.JobFailToPass), "does not list")

	cfg, err := config.Read(s.p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Pin = nil
	if err := config.Save(s.p, cfg); err != nil {
		t.Fatal(err)
	}
	refused("a machine with no pin", args, "no pin", "saasy pin set")
	if n, err := ReadFailToPassNights(s.p, "proj"); err != nil || n != nil {
		t.Errorf("a piece that was not set up began a night: %+v, %v", n, err)
	}
}

// The setup ends at the stop signal, answered as a stop by the caller, and by
// itself once its time is up, which is an error.
func TestAPiecesSetupEndsAtAStopAndAtItsTimeLimit(t *testing.T) {
	nightly(t)
	wasLimit, wasSettle := failToPassSetup, failToPassSettle
	t.Cleanup(func() { failToPassSetup, failToPassSettle = wasLimit, wasSettle })
	failToPassSettle = 10 * time.Millisecond
	if wasLimit != 5*time.Minute {
		t.Errorf("the setup may take %s", wasLimit)
	}
	args := FailToPassArgs("proj", time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC))
	hang := make(chan struct{})
	reached := make(chan struct{}, 2)
	defer close(hang)
	pinVerifies(t, func() error { reached <- struct{}{}; <-hang; return nil })

	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go func() { <-reached; stop() }()
	stdout, _, err := piece(ctx, &checkedOut{}, args...)
	if got := answered(t, stdout, err); got.Did != DidStop {
		t.Errorf("a stop during the setup is answered as %+v", got)
	}

	failToPassSetup = time.Second
	stdout, _, err = piece(t.Context(), &checkedOut{}, args...)
	if err == nil || stdout != "" {
		t.Fatalf("a setup past its time printed %q, %v", stdout, err)
	}
	testutil.SaysEach(t, "a setup past its time", err.Error(), "not set up in 1s")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a setup past its time is another error: %v", err)
	}
}

// A pause that stands once the piece is set up, of after hours or of the
// project, has it begin nothing and say so. One of after hours that has ended
// by then holds nothing back.
func TestAPieceBeginsNothingUnderAPauseSetWhileItWasSetUp(t *testing.T) {
	s, _ := nightly(t)
	args := FailToPassArgs("proj", time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC))
	pauses := func(until time.Time) error {
		return SetAfterHoursPause(s.p, Pause{By: "a-person", At: time.Now().Add(-time.Hour), Until: until})
	}
	for _, row := range []struct {
		name  string
		pause func() error
		lift  func() error
	}{
		{"after hours", func() error { return pauses(time.Time{}) }, func() error { _, err := ClearAfterHoursPause(s.p); return err }},
		{"after hours, with an end", func() error { return pauses(time.Now().Add(time.Hour)) }, func() error { _, err := ClearAfterHoursPause(s.p); return err }},
		{"the project", func() error { _, err := s.svc.Pause(t.Context(), "away"); return err }, func() error { _, err := s.svc.Unpause(t.Context()); return err }},
	} {
		pinVerifies(t, row.pause)
		ran := &checkedOut{files: map[string]string{}}
		stdout, _, err := piece(t.Context(), ran, args...)
		if got := answered(t, stdout, err); got.Did != DidPaused {
			t.Errorf("under the pause of %s the piece did %+v", row.name, got)
		}
		if n, err := ReadFailToPassNights(s.p, "proj"); err != nil || n != nil || len(ran.files) != 0 {
			t.Errorf("under the pause of %s a night began: %+v, %v", row.name, n, err)
		}
		if err := row.lift(); err != nil {
			t.Fatal(err)
		}
	}
	pinVerifies(t, func() error { return pauses(time.Now().Add(-time.Minute)) })
	stdout, _, err := piece(t.Context(), &checkedOut{files: map[string]string{}}, args...)
	if got := answered(t, stdout, err); got.Did != DidMachineTest {
		t.Errorf("under a pause that is over the piece did %+v", got)
	}
}

func TestTheHiddenCommandIsRefusedFromEverySession(t *testing.T) {
	s, _ := nightly(t)
	for _, session := range []string{config.SessionArchitect, "builder"} {
		t.Setenv(config.EnvSession, session)
		stdout, _, err := piece(t.Context(), &checkedOut{}, FailToPassArgs("proj", time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC))...)
		if err == nil || stdout != "" {
			t.Fatalf("%s=%s: printed %q, %v; want an error alone", config.EnvSession, session, stdout, err)
		}
		testutil.SaysEach(t, "the refusal", err.Error(), "saasy after-hours fail-to-pass", config.EnvSession)
		if n, err := ReadFailToPassNights(s.p, "proj"); err != nil || n != nil {
			t.Errorf("%s=%s: a refused piece began a night: %+v, %v", config.EnvSession, session, n, err)
		}
	}
}

// waitsForStop is a gate whose machine test goes on until its context ends.
type waitsForStop struct {
	*checkedOut
	going func()
}

func (w waitsForStop) MachineTest(ctx context.Context, _ gate.Spec) (gate.MachineReport, error) {
	w.going()
	<-ctx.Done()
	return gate.MachineReport{Verdict: gate.MachineNotJudged, Commands: []gate.BaseCommand{{Line: "sh thing_test.sh", End: gate.BaseUnjudged, Mend: gate.MendMachine}}}, nil
}

// The stop signal reaches the call as its caller's stop, and what the call
// warns of is a line each on standard error, kept out of the answer.
func TestAStopOfThePieceReachesItsCallAndItsWarningsAreLines(t *testing.T) {
	s, _ := nightly(t)
	if err := os.WriteFile(s.svc.Store.RunPath("0b5c1c9e-6a53-4c5e-9a55-00000000dead"), []byte("{\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	stdout, stderr, err := piece(ctx, waitsForStop{going: stop}, FailToPassArgs("proj", time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC))...)
	if got := answered(t, stdout, err); got.Did != DidStop {
		t.Errorf("a stopped piece answers %+v", got)
	}
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if !slices.ContainsFunc(lines, func(line string) bool {
		return strings.HasPrefix(line, "warning: ") && strings.Contains(line, "00000000dead")
	}) {
		t.Errorf("the record that cannot be read is no line of its own:\n%s", stderr)
	}
	for _, line := range lines {
		if !strings.HasPrefix(line, "warning: ") {
			t.Errorf("standard error holds a line that is no warning: %q", line)
		}
	}
}
