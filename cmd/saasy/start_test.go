package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// asMainVar, set, has the test binary run main as saasy runs it, on the
// arguments it was started with, its tree holding the stand-ins as well.
const asMainVar = "SAASY_TEST_AS_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(asMainVar) != "" {
		commands = func(out *cli.Output) *cobra.Command {
			root := newRoot(out)
			root.AddCommand(standIns(out)...)
			return root
		}
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// standIns are the commands main runs in a test: one that says it is waiting
// and ends with its context, one that fails, and one that ends with a status
// of its own.
func standIns(out *cli.Output) []*cobra.Command {
	return []*cobra.Command{
		{Use: "wait-stand-in", RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintln(out.Stdout, "waiting")
			<-cmd.Context().Done()
			return cmd.Context().Err()
		}},
		{Use: "fail-stand-in", RunE: func(*cobra.Command, []string) error {
			return errors.New("the stand-in's own error")
		}},
		{Use: "exit-stand-in", RunE: func(*cobra.Command, []string) error {
			return &cli.Exit{Code: 3, Text: "the stand-in's own words"}
		}},
	}
}

// asMain is the test binary started as saasy, main and all, on args, with a
// config root and a home folder of its own, from a terminal.
func asMain(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, args...)
	cmd.Env = append(os.Environ(), asMainVar+"=1", config.EnvHome+"="+t.TempDir(), "HOME="+t.TempDir(), config.EnvSession+"=")
	return cmd
}

// ended is how a command main ran ended: its status, and what it printed.
type ended struct {
	status         int
	stdout, stderr string
}

// runAsMain runs the test binary as saasy on args to its end.
func runAsMain(t *testing.T, args ...string) ended {
	t.Helper()
	cmd := asMain(t, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return ended{cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()}
}

// An interrupt, a terminate, and a hang-up each end the running command
// through its context, as an interrupt does: the command sees its context
// end, its error is said, and saasy exits 1, where a signal saasy did not
// take would end the process with no word said.
func TestAnInterruptATerminateAndAHangUpEachEndACommandAsAnInterruptDoes(t *testing.T) {
	signalled := func(sig syscall.Signal) ended {
		t.Helper()
		cmd := asMain(t, "wait-stand-in")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		stop := time.AfterFunc(time.Minute, func() { _ = cmd.Process.Kill() })
		defer stop.Stop()
		if line, err := bufio.NewReader(out).ReadString('\n'); line != "waiting\n" {
			t.Fatalf("the stand-in said %q, %v", line, err)
		}
		if err := cmd.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
		if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return ended{status: -int(ws.Signal()), stderr: stderr.String()}
		}
		return ended{status: cmd.ProcessState.ExitCode(), stderr: stderr.String()}
	}
	interrupt := signalled(syscall.SIGINT)
	if interrupt != (ended{status: 1, stderr: "error: context canceled\n"}) {
		t.Fatalf("an interrupt: %+v; want the command's context ended, said, and status 1", interrupt)
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		if got := signalled(sig); got != interrupt {
			t.Errorf("%v: %+v; want it ended as an interrupt ends it, %+v", sig, got, interrupt)
		}
	}
}

// An error that is no status of a command's own is said once on standard
// error as "error: <text>", with --json as one line of JSON, nothing on
// standard output, and saasy exits 1; a flag cobra refuses is said the same
// way, with no usage text.
func TestAnErrorIsSaidOnceAsErrorAndExitsOneWithJSONOrNot(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"a command's error", []string{"fail-stand-in"}, "error: the stand-in's own error\n"},
		{"a flag refused", []string{"version", "--no-such-flag"}, "error: unknown flag: --no-such-flag\n"},
	} {
		if got := runAsMain(t, c.args...); got != (ended{status: 1, stderr: c.want}) {
			t.Errorf("%s: %+v; want status 1 and standard error %q alone", c.name, got, c.want)
		}
	}
	for _, c := range []struct {
		name, message string
		args          []string
	}{
		{"a command's error under --json", "the stand-in's own error", []string{"fail-stand-in", "--json"}},
		{"a flag refused under --json", "unknown flag: --no-such-flag", []string{"--json", "version", "--no-such-flag"}},
	} {
		if got := runAsMain(t, c.args...); !saysAlone(got, 1, map[string]string{"message": c.message}) {
			t.Errorf("%s: %+v; want status 1 and one line of JSON alone, its message %q", c.name, got, c.message)
		}
	}
}

func saysAlone(got ended, status int, want map[string]string) bool {
	var said map[string]map[string]string
	err := json.Unmarshal([]byte(got.stderr), &said)
	return err == nil && len(said) == 1 && maps.Equal(said["error"], want) && got.status == status && got.stdout == "" && strings.Count(got.stderr, "\n") == 1
}

// Where --json stands on both sides of the refused word, the parse has read
// the first alone, and the last decides. --json as another flag's value is
// none to a command that starts.
func TestARefusedWordIsSaidAsJSONWhereJSONStandsAmongTheArguments(t *testing.T) {
	for _, c := range []struct {
		args    []string
		message string
		json    bool
	}{
		{[]string{"--json", "version", "--no-such-flag"}, "unknown flag: --no-such-flag", true},
		{[]string{"version", "--no-such-flag", "--json"}, "unknown flag: --no-such-flag", true},
		{[]string{"version", "--no-such-flag", "--root", "--json"}, "unknown flag: --no-such-flag", true},
		{[]string{"version", "--root", "--json", "--no-such-flag"}, "unknown flag: --no-such-flag", true},
		{[]string{"version", "--no-such-flag", "--", "--json"}, "unknown flag: --no-such-flag", false},
		{[]string{"version", "--no-such-flag", "--json=false"}, "unknown flag: --no-such-flag", false},
		{[]string{"version", "--json=false", "--no-such-flag", "--json"}, "unknown flag: --no-such-flag", true},
		{[]string{"version", "--json", "--no-such-flag", "--json=false"}, "unknown flag: --no-such-flag", false},
		{[]string{"--json", "no-such-command"}, `unknown command "no-such-command" for "saasy"`, true},
		{[]string{"no-such-command", "--json"}, `unknown command "no-such-command" for "saasy"`, true},
		{[]string{"no-such-command", "--root", "--json"}, `unknown command "no-such-command" for "saasy"`, true},
		{[]string{"no-such-command", "--", "--json"}, `unknown command "no-such-command" for "saasy"`, false},
		{[]string{"no-such-command", "--json=false"}, `unknown command "no-such-command" for "saasy"`, false},
		{[]string{"fail-stand-in", "--root", "--json"}, "the stand-in's own error", false},
		{[]string{"architect", "--json", "--no-such-flag"}, "unknown flag: --no-such-flag", false},
		{[]string{"gate-exec", "--json", "--no-such-flag"}, "unknown flag: --no-such-flag", false},
		{[]string{"start-in", "--json", "--no-such-flag"}, "unknown flag: --no-such-flag", false},
		{[]string{"hook", "loaded", "--json", "--no-such-flag"}, "unknown flag: --no-such-flag", false},
	} {
		got := runAsMain(t, c.args...)
		if c.json && !saysAlone(got, 1, map[string]string{"message": c.message}) || !c.json && got != (ended{status: 1, stderr: "error: " + c.message + "\n"}) {
			t.Errorf("%q: %+v; want status 1 and %q alone, as JSON %v", c.args, got, c.message, c.json)
		}
	}
	got := runAsMain(t, "bridge", "--json", "--no-such-flag")
	if got.status != 2 || got.stdout != "" || strings.Contains(got.stderr, "{") || !strings.Contains(got.stderr, "unknown flag: --no-such-flag") {
		t.Errorf("bridge's refused flag: %+v; want its own end, status 2 and text", got)
	}
}

// The bridge's other ends stay text whatever the command's annotation says,
// each a status of its own, but for an answer that cannot be written, which
// ends as this one does.
func TestABridgesListThatCannotBePrintedIsSaidAsTextUnderJSON(t *testing.T) {
	unwritable, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer unwritable.Close()
	cmd := asMain(t, "bridge", "--list", "--json")
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = unwritable, &stderr
	_ = cmd.Run()
	if got := stderr.String(); cmd.ProcessState.ExitCode() != 1 || !strings.HasPrefix(got, "error: ") || !strings.Contains(got, "bad file descriptor") {
		t.Errorf("status %d, %q; want status 1 and text", cmd.ProcessState.ExitCode(), got)
	}
}

func TestAFlagRefusedUnderScanAndPublishExitsTwoInBothForms(t *testing.T) {
	for command, code := range map[string]string{"scan": "scan-not-made", "publish": "publication-not-made"} {
		if got := runAsMain(t, command, "--no-such-flag"); got != (ended{status: 2, stderr: "error: unknown flag: --no-such-flag\n"}) {
			t.Errorf("%s: %+v", command, got)
		}
		if got := runAsMain(t, command, "--no-such-flag", "--json"); !saysAlone(got, 2, map[string]string{"code": code, "message": "unknown flag: --no-such-flag"}) {
			t.Errorf("%s --json: %+v", command, got)
		}
	}
}

// A status of a command's own that holds no values says its text on standard
// error as the command wrote it, with no prefix, --json or not, and saasy
// exits with its code; standard output on a terminal, the null device
// standing in for one, colours none of it.
func TestAStatusOfACommandsOwnSaysItsTextAsItIsAndExitsWithItsCode(t *testing.T) {
	for _, args := range [][]string{{"exit-stand-in"}, {"exit-stand-in", "--json"}} {
		if got := runAsMain(t, args...); got != (ended{status: 3, stderr: "the stand-in's own words\n"}) {
			t.Errorf("%q: %+v; want status 3 and the text alone", args, got)
		}
	}
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if !cli.DetectColor(null) {
		t.Fatalf("the null device is no character device here; the row proves nothing")
	}
	cmd := asMain(t, "exit-stand-in")
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = null, &stderr
	_ = cmd.Run()
	if cmd.ProcessState.ExitCode() != 3 || stderr.String() != "the stand-in's own words\n" {
		t.Errorf("standard output a terminal: status %d, %q", cmd.ProcessState.ExitCode(), stderr.String())
	}
}
