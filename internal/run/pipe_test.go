package run

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// pipeRole, set in its environment, has the test binary stand in for the
// saasy program in TestAnUnattendedRunGoesOnPastABrokenPipe.
const pipeRole = "SAASY_TEST_RUN_PIPE"

// envRole, set in its environment, has the test binary stand in for any
// program saasy starts: it writes the names of its environment's variables,
// one a line and never a value, and ends (startedHolds).
const envRole = "SAASY_TEST_RUN_ENV"

// TestMain lets the test binary be `saasy` with run's commands, started with
// the arguments after its name, when pipeRole is set, a program that
// names its environment when envRole is, and a run handed a place on the
// machine when placeRole is: the branch is here, before the
// testing package writes anything. Either way the index's views and the
// export read the retry table, its word on a run's result and its mark of a
// gate return, as main plants them.
//
// The tests themselves run with SAASY_SESSION unset, once for all of them, so
// that a root a test makes is a terminal's whatever shell started the tests:
// a test that runs beside others cannot unset it for itself, and a service
// opened in its root reads it (ticket.NewService).
//
// And a run's tries of its ticket's lock wait a second apart, not lockWait's
// instant: a run taking the lock just after another let it go finds it held
// for as long as a program another test is starting holds a copy of the open
// file, from its fork to its exec, which a machine busy with the tests side by
// side may draw out.
func TestMain(m *testing.M) {
	ticket.SetNoResult(NoResult)
	ticket.SetGateReturn(GateReturn)
	ticket.SetShadowWaiting(ShadowWaiting)
	if os.Getenv(pipeRole) != "" {
		os.Exit(asSaasy(os.Args[1:]))
	}
	if os.Getenv(envRole) != "" {
		for _, kv := range os.Environ() {
			name, _, _ := strings.Cut(kv, "=")
			os.Stdout.WriteString(name + "\n")
		}
		os.Exit(0)
	}
	if os.Getenv(placeRole) != "" {
		os.Exit(asPlacedRun())
	}
	if err := os.Unsetenv(config.EnvSession); err != nil {
		os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	lockWait = func() { time.Sleep(time.Second) }
	os.Exit(m.Run())
}

// asSaasy runs args as main runs them: the command's error is said on
// standard error, and the status is 1.
func asSaasy(args []string) int {
	out := &cli.Output{Stdout: os.Stdout, Stderr: os.Stderr}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().BoolVar(&out.JSON, "json", false, "")
	root.PersistentFlags().StringVar(&config.RootOverride, "root", "", "")
	RegisterCommands(root, out, "t")
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		out.Errorf("%v", err)
		return 1
	}
	return 0
}

// A run the daemon started outlives the daemon. Its standard output and
// standard error are the daemon's pipes, and a daemon killed leaves them with
// no reader: `run --unattended`, and `run --gate-again --unattended`, write
// there and go on to their end (here a refusal, said on standard error, status
// 1), where Go would end them with SIGPIPE at that write. The run by hand, as
// it was, is the control: the pipe is broken, and the write ends it so.
func TestAnUnattendedRunGoesOnPastABrokenPipe(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		args  []string
		keeps bool
	}{
		{"unattended", []string{"run", "sv-1", "--unattended"}, true},
		{"gate-again, unattended", []string{"run", "sv-1", "--gate-again", "--unattended"}, true},
		{"by hand, the control", []string{"run", "sv-1"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			// The reader gone before anything is written, as a daemon killed.
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(self, c.args...)
			cmd.Env = []string{pipeRole + "=1", "HOME=" + t.TempDir(), config.EnvHome + "=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
			cmd.Stdout, cmd.Stderr = w, w
			err = cmd.Run()
			w.Close()
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("the run: %v, want it to end on its own error", err)
			}
			ws := exit.Sys().(syscall.WaitStatus)
			piped := ws.Signaled() && ws.Signal() == syscall.SIGPIPE
			switch {
			case c.keeps && (piped || ws.ExitStatus() != 1):
				t.Errorf("the unattended run ended with %v, want status 1 past the broken pipe", exit)
			case !c.keeps && !piped:
				t.Errorf("the hand run ended with %v, want SIGPIPE: the pipe is not broken, and the test proves nothing", exit)
			}
		})
	}
}
