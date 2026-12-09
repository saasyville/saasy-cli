package gate

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/saasyville/saasy-cli/internal/policy"
)

// ExecCommand is the saasy subcommand that runs one gate command inside the
// boundary and reports how it ended.
const ExecCommand = "gate-exec"

// statusPrefix opens a line saasy prints from inside the boundary. The nonce
// follows it, then what the line says and the value: "exit" and the status,
// "signal" and its name, "error" and why the command could not be started;
// and before that last line, "swept" with how many processes saasy stopped
// inside the boundary and what the count is of (policy.SweepLeft,
// policy.SweepStopped), or in its place why nothing was stopped.
const statusPrefix = "saasy-gate\t"

// endedSwept is the kind of the line that reports the sweep.
const endedSwept = "swept"

var nonceRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Exec runs argv in dir, waits for it, stops what it left running inside the
// boundary, and prints what it did to stdout: a line for the sweep, then one
// status line, on a line of its own, last. It is what the gate starts inside
// the boundary in place of the command itself, so that the command's exit
// status reaches the gate as the command's parent saw it, whatever the
// sandbox wrapper exits with.
//
// The first line of stdin is the nonce those lines carry. The command is
// given no stdin, so it cannot read the nonce there, and it is not in an
// argument or a variable; a line the command prints itself is therefore not
// one the gate reads. The return value is the exit status for saasy: the
// command's own, or 1 when it has none.
//
// The sweep (policy.Proof) is for what the command started and did not stop, a
// server a test forgot: this process is inside the boundary and outlives the
// command, so it is the one that can stop everything else in there, whatever
// process group it went to. sweep is how it shows first that it is inside a
// boundary. Told to stop, which is how the gate ends a command that ran past
// its limit, it ends the command and sweeps at once.
func Exec(stdin io.Reader, stdout, stderr io.Writer, dir string, argv []string, sweep policy.Confined) int {
	line, err := bufio.NewReaderSize(stdin, 128).ReadString('\n')
	nonce := strings.TrimSpace(line)
	if err != nil || !nonceRe.MatchString(nonce) {
		fmt.Fprintf(stderr, "%s: no nonce on stdin; this command is started by the gate, not by hand\n", ExecCommand)
		return 2
	}
	report := func(kind, value string) {
		fmt.Fprintf(stdout, "\n%s%s\t%s\t%s\n", statusPrefix, nonce, kind, strings.Join(strings.Fields(value), " "))
	}
	if len(argv) == 0 || !filepath.IsAbs(dir) {
		report(endedError, "no command, or no absolute folder to run it in")
		return 1
	}
	// First of all, while the gate that has just started this process is
	// certainly there: whether this process is confined. The sweep at the end
	// stops nothing unless it was (policy.ProveConfined).
	proof := policy.ProveConfined(sweep)
	// Before the command is started: a signal that comes in between must not
	// end this process and leave the command with nobody to sweep after it.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer signal.Stop(signals)

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Start(); err != nil {
		report(endedError, err.Error())
		return 1
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ended := true
	select {
	case err = <-done:
	case <-signals:
		ended = false
		_ = cmd.Process.Kill()
		err = <-done
	}
	stopped, serr := proof.Sweep(ended)
	state := policy.SweepState(ended)
	if serr != nil {
		state = serr.Error()
	}
	report(endedSwept, fmt.Sprintf("%d %s", stopped, state))

	var exit *exec.ExitError
	switch {
	case err == nil:
		report(endedExit, "0")
		return 0
	case errors.As(err, &exit):
		if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			report(endedSignal, ws.Signal().String())
			return 1
		}
		report(endedExit, fmt.Sprint(exit.ExitCode()))
		return exit.ExitCode()
	}
	report(endedError, err.Error())
	return 1
}
