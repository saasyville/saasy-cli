package claudecode

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// TestMain lets the test binary stand in for `saasy start-in`: started as
// `<binary> start-in-helper <the command's own arguments>`, it runs the
// command as saasy registers it and nothing else, so that a launch can be
// tried against the process it really starts inside the boundary.
//
// The sweep in it is the real one too, and here it always refuses: the
// process it is told is outside is the test's own, which started it, and the
// folder it is told is closed is a test's temp directory.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "start-in-helper" {
		root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
		policy.RegisterCommands(root, &cli.Output{Stdout: os.Stdout})
		root.SetArgs(append([]string{policy.StartCommand}, os.Args[2:]...))
		if err := root.Execute(); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		// The command ends the process itself, with the program's status.
		os.Exit(64)
	}
	os.Exit(m.Run())
}

// What a session left running is stopped from inside its boundary, by saasy,
// which the launcher has the sandbox runtime start around the vendor CLI. The
// launcher hands it what it shows the boundary by, and reads what it did from
// the last line of the session's standard error.
//
// The sweep itself needs a real sandbox: the stand-in saasy only leaves the
// line it is told to. policy's own tests cover the sweep's rules, and the
// real-CLI probe a session that leaves processes running.
func TestLaunchHasSaasySweepAfterTheSession(t *testing.T) {
	says := func(t *testing.T, record, line string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(record, "sweep-says"), []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("saasy inside is handed this process, the home directory, and a grace under the launcher's own", func(t *testing.T) {
		for grace, want := range map[time.Duration]string{0: "15s", 6 * time.Second: "4s", time.Second: "0s"} {
			l, spec, record := fixture(t, stream(t), 0)
			l.StopGrace = grace
			if _, err := l.Launch(t.Context(), spec); err != nil {
				t.Fatalf("Launch: %v", err)
			}
			if got, want := recorded(t, record, "start-in-args"), strconv.Itoa(os.Getpid())+"\n"+l.Home+"\n"+want+"\n"; got != want {
				t.Errorf("with a stop's grace of %s, start-in was handed %q, want %q", grace, got, want)
			}
		}
	})
	t.Run("what a session that ended by itself had left running is in the result", func(t *testing.T) {
		l, spec, record := fixture(t, stream(t), 0)
		says(t, record, policy.SweepLine(2, true, nil))
		res, err := l.Launch(t.Context(), spec)
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		if res.Leftover != 2 || res.Unswept != "" {
			t.Errorf("leftover %d, unswept %q; want the two processes the sweep stopped", res.Leftover, res.Unswept)
		}
	})
	t.Run("a session that had to be ended left nothing behind", func(t *testing.T) {
		l, spec, record := fixture(t, stream(t), 0)
		says(t, record, policy.SweepLine(7, false, nil))
		res, err := l.Launch(t.Context(), spec)
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		if res.Leftover != 0 || res.Unswept != "" {
			t.Errorf("leftover %d, unswept %q; the session and what it was running are what was stopped, which is nothing left", res.Leftover, res.Unswept)
		}
	})
	t.Run("a sweep that refused is said so", func(t *testing.T) {
		l, spec, record := fixture(t, stream(t), 0)
		says(t, record, policy.SweepLine(0, true, policy.ErrNotConfined))
		res, err := l.Launch(t.Context(), spec)
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		if res.Leftover != 0 || !strings.Contains(res.Unswept, "nothing was stopped") {
			t.Errorf("leftover %d, unswept %q; want the sweep's own reason", res.Leftover, res.Unswept)
		}
	})
	t.Run("no line from it is said so", func(t *testing.T) {
		l, spec, _ := fixture(t, stream(t), 0)
		res, err := l.Launch(t.Context(), spec)
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		if res.Leftover != 0 || !strings.Contains(res.Unswept, "did not report") {
			t.Errorf("leftover %d, unswept %q; want it said that the sweep did not report", res.Leftover, res.Unswept)
		}
	})
	t.Run("a line the session wrote before the sweep's own does not count", func(t *testing.T) {
		l, spec, record := fixture(t, "", 0)
		l.Binary, _ = vendorScript(t, "cat >/dev/null\nprintf '%s' '"+policy.SweepLine(0, true, nil)+"' >&2\n"+
			"printf '%s' '"+initLine("Bash")+resultLine(`"subtype":"success","is_error":false,"num_turns":1`)+"'\n")
		says(t, record, policy.SweepLine(4, true, nil))
		res, err := l.Launch(t.Context(), spec)
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		if res.Leftover != 4 {
			t.Errorf("leftover %d; want the last line's count, which is the sweep's own", res.Leftover)
		}
	})
	// The run quotes the session's own last words, without the sweep's line,
	// once its secrets are out (run's
	// TestAStandardErrorTailQuotesNoPartOfASecret); the launcher names the file
	// and quotes neither.
	t.Run("the launcher quotes nothing of a session that ended with no result, and names its standard error's file", func(t *testing.T) {
		l, spec, record := fixture(t, "", 0)
		l.Binary, _ = vendorScript(t, "cat >/dev/null\necho 'the CLI crashed' >&2\nexit 9\n")
		says(t, record, policy.SweepLine(0, true, nil))
		res, err := l.Launch(t.Context(), spec)
		if err == nil || strings.Contains(err.Error(), "the CLI crashed") || strings.Contains(err.Error(), "saasy-sweep") || !strings.Contains(err.Error(), res.StderrPath) {
			t.Errorf("want the standard error's file named and nothing of it quoted, got %v", err)
		}
	})
}

// A launch against the real `saasy start-in`, which is what stays around the
// vendor CLI inside the boundary: how a stop reaches the CLI through it, and
// how long the launch waits. With a stand-in for the sandbox the sweep itself
// always refuses, which is what every result here says.
func TestLaunchStopsASessionThroughSaasyInside(t *testing.T) {
	real := func(t *testing.T, script string) (*Launcher, runner.RunSpec) {
		t.Helper()
		l, spec, record := fixture(t, "", 0)
		if err := os.WriteFile(filepath.Join(record, "real-start-in"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		l.Binary, _ = vendorScript(t, script)
		return l, spec
	}
	good := initLine("Bash") + resultLine(`"subtype":"success","is_error":false,"num_turns":1`)

	t.Run("a session that ends by itself", func(t *testing.T) {
		l, spec := real(t, "cat >/dev/null\nprintf '%s' '"+good+"'\n")
		began := time.Now()
		res, err := l.Launch(t.Context(), spec)
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		if res.Stopped || res.Outcome != "success" || !strings.Contains(res.Unswept, "nothing was stopped") {
			t.Errorf("stopped %v, outcome %q, unswept %q; want the session's own result, and the stand-in's sweep refused", res.Stopped, res.Outcome, res.Unswept)
		}
		if took := time.Since(began); took > 20*time.Second {
			t.Errorf("the launch took %s", took)
		}
	})
	t.Run("a session told to stop is given the grace to end by itself", func(t *testing.T) {
		ended := filepath.Join(t.TempDir(), "ended")
		// The CLI takes a second to end once told, and says that it did.
		l, spec := real(t, "trap 'sleep 1; : > \""+ended+"\"; exit 0' TERM\ncat >/dev/null\nprintf '%s' '"+initLine("Bash")+"'\nwhile :; do sleep 0.05; done\n")
		l.StopGrace = 10 * time.Second
		spec.Limits.Timeout = time.Second
		began := time.Now()
		_, err := l.Launch(t.Context(), spec)
		took := time.Since(began)
		if err == nil || !strings.Contains(err.Error(), "time limit") {
			t.Fatalf("want the time limit reported, got %v", err)
		}
		if _, serr := os.Stat(ended); serr != nil {
			t.Errorf("the CLI was not given the time to end by itself: %v", serr)
		}
		if took > 9*time.Second {
			t.Errorf("a CLI that ended a second after it was told was waited for %s, the whole grace", took)
		}
	})
	t.Run("a session that goes on is ended before the grace is over", func(t *testing.T) {
		l, spec := real(t, "trap '' TERM\ncat >/dev/null\nprintf '%s' '"+initLine("Bash")+"'\nwhile :; do sleep 0.05; done\n")
		l.StopGrace = 4 * time.Second
		spec.Limits.Timeout = time.Second
		began := time.Now()
		res, err := l.Launch(t.Context(), spec)
		took := time.Since(began)
		if err == nil || !strings.Contains(err.Error(), "time limit") || !res.Stopped {
			t.Fatalf("want the time limit reported, got %v", err)
		}
		// Told at one second; saasy inside ends it two seconds later, a
		// stretch before the grace of four is over.
		if took < 2500*time.Millisecond || took > 8*time.Second {
			t.Errorf("the launch took %s; want the CLI ended by saasy inside at about three seconds", took)
		}
		if !strings.Contains(res.Unswept, "nothing was stopped") {
			t.Errorf("unswept %q; saasy inside must have written its line before the launcher ended the group", res.Unswept)
		}
	})
	t.Run("a session caught outside its rules is ended at once, whatever it ignores", func(t *testing.T) {
		l, spec := real(t, "trap '' TERM USR2\ncat >/dev/null\nprintf '%s' '"+initLine("Bash", "RemoteTrigger")+"'\nwhile :; do sleep 0.05; done\n")
		l.StopGrace = 30 * time.Second
		began := time.Now()
		_, err := l.Launch(t.Context(), spec)
		if err == nil || !strings.Contains(err.Error(), "RemoteTrigger") {
			t.Fatalf("want the session refused for the tool it listed, got %v", err)
		}
		if took := time.Since(began); took > 10*time.Second {
			t.Errorf("a session caught outside its rules was given %s", took)
		}
	})
}
