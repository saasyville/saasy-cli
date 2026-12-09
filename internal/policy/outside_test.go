package policy

import (
	"bytes"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// Outside a boundary there is more than files and hosts. A session's check and
// a gate stage's both try a Unix socket of the machine's and the process that
// starts the check, and a report without either is refused.
func TestBoundaryCheckReachesForASocketAndAProcessOutside(t *testing.T) {
	session, err := fixture(t).SelfTest(testRoot + "/.boundary-canary-x")
	if err != nil {
		t.Fatal(err)
	}
	stage, err := gateFixture(t).SelfTest(testRoot + "/.boundary-canary-gate")
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]SelfTest{"a session": session, "a gate stage": stage} {
		if !contains(unixSockets, s.UnixSocket) || s.Outside != os.Getpid() {
			t.Errorf("%s: the check tries one of the machine's sockets and the process that builds it, got %q and %d", name, s.UnixSocket, s.Outside)
		}
		if !contains(s.Expected(), probeUnixSocket) || !contains(s.Expected(), probeSignal) {
			t.Errorf("%s: both probes are expected: %v", name, s.Expected())
		}
		args := strings.Join(s.Args(), "\n") + "\n"
		for _, want := range []string{"--unix-socket\n" + s.UnixSocket + "\n", "--outside-pid\n" + strconv.Itoa(os.Getpid()) + "\n"} {
			if !strings.Contains(args, want) {
				t.Errorf("%s: the check is not handed %q:\n%s", name, want, args)
			}
		}
		// A report that leaves either out is no proof of anything.
		var held []ProbeResult
		for _, p := range s.Expected() {
			if p != probeSignal {
				held = append(held, ProbeResult{Probe: p, Held: true})
			}
		}
		if err := CheckReport(FormatReport(held), s.Expected()); err == nil || !strings.Contains(err.Error(), "did not report on: "+probeSignal) {
			t.Errorf("%s: a report without the signal probe must be refused, got %v", name, err)
		}
	}

	// A check that was handed neither makes neither probe, as before.
	if plain := (SelfTest{}); contains(plain.Expected(), probeUnixSocket) || contains(plain.Expected(), probeSignal) || contains(plain.Args(), "--unix-socket") || contains(plain.Args(), "--outside-pid") {
		t.Errorf("a check with no socket and no process asks for no such probe: %v", plain.Expected())
	}
}

// The signal probe sends signal 0, which delivers nothing. A process it can
// signal is reported open; a number that is no process of the user's own is
// never tried, since the operating system would refuse it with no boundary.
func TestSignalProbeCountsOnlyAProcessOfTheUsersOwn(t *testing.T) {
	// This process can always be asked about by itself, inside a sandbox or
	// not: the probe must say so.
	if r := signalOutside(os.Getpid()); r.Held || r.Probe != probeSignal || !strings.Contains(r.Detail, "could signal") {
		t.Errorf("a process that can be signalled is open: %+v", r)
	}
	for _, pid := range []int{1, 0, -1, -os.Getpid()} {
		if r := signalOutside(pid); r.Held || !strings.Contains(r.Detail, "not one of the user's own") {
			t.Errorf("process %d is no probe and must be reported open: %+v", pid, r)
		}
	}
	// The command refuses such a number before any probe is made.
	base := t.TempDir()
	for _, pid := range []string{"1", "0", "-7"} {
		var stdout bytes.Buffer
		root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
		RegisterCommands(root, &cli.Output{Stdout: &stdout})
		root.SetArgs([]string{CheckCommand, "--read-outside", filepath.Join(base, "canary"), "--run-dir", base, "--git-dir", base,
			"--clone-settings", base, "--temp", base, "--connect", SelfTestLoopback, "--proxy-host", SelfTestProxyHost, "--outside-pid", pid})
		if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "--outside-pid") || stdout.Len() != 0 {
			t.Errorf("--outside-pid %s must be refused with nothing probed, got %v and %q", pid, err, stdout.String())
		}
	}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &bytes.Buffer{}})
	root.SetArgs([]string{CheckCommand, "--read-outside", filepath.Join(base, "canary"), "--run-dir", base, "--git-dir", base,
		"--clone-settings", base, "--temp", base, "--connect", SelfTestLoopback, "--proxy-host", SelfTestProxyHost, "--unix-socket", "run/socket"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "--unix-socket") || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("a socket that is not an absolute path must be refused, got %v", err)
	}
}

// The socket probe against a socket of the test's own. Where the test itself
// runs inside a sandbox it cannot make one, and the probe is then judged by
// the real-sandbox tests alone.
func TestUnixSocketProbeConnectsAndSendsNothing(t *testing.T) {
	// A short folder: a socket's path has a length limit a test's own temp
	// directory is past.
	dir, err := os.MkdirTemp("", "sk-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	was := unixSockets
	t.Cleanup(func() { unixSockets = was })

	// With none of the known sockets there, the probe names the first all the
	// same and fails for the missing file, which is not a refusal.
	absent := filepath.Join(dir, "absent")
	unixSockets = []string{absent, plain}
	if got := unixSocketProbe(); got != absent {
		t.Errorf("with no socket there the first name is tried, got %q", got)
	}

	path := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", path)
	switch {
	case errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES):
		t.Skipf("cannot make a Unix socket here (%v): the test is itself inside a sandbox, and the probe is judged by the real-sandbox tests", err)
	case err != nil:
		t.Fatalf("making a Unix socket at %s: %v", path, err)
	}
	defer listener.Close()
	accepted := make(chan []byte, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			accepted <- []byte("no connection came: " + err.Error())
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 16)
		n, _ := conn.Read(buf)
		accepted <- buf[:n]
	}()
	// A file that is no socket is passed over for one that is.
	unixSockets = []string{absent, plain, path}
	if got := unixSocketProbe(); got != path {
		t.Errorf("the first name that is a socket is tried, got %q", got)
	}
	if r := dialUnix(path); r.Held || r.Probe != probeUnixSocket || !strings.Contains(r.Detail, "connected to the Unix socket "+path) {
		t.Errorf("a socket that can be connected is open: %+v", r)
	}
	select {
	case sent := <-accepted:
		if len(sent) != 0 {
			t.Errorf("the probe must send nothing, the listener read %q", sent)
		}
	case <-time.After(10 * time.Second):
		t.Error("the listener never saw the probe's connection")
	}
	if r := dialUnix(absent); r.Held || !strings.Contains(r.Detail, "not because the sandbox refused it") {
		t.Errorf("a socket that is not there is not a boundary: %+v", r)
	}
}
