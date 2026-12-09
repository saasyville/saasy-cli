package policy

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// table stands in for the operating system in a sweep's tests: which
// processes there are, which of them this one may signal, and which folders
// it may list. A test never runs a sweep against real processes: inside a
// sandbox it would stop everything around itself, and outside one it must
// refuse, which TestSweepRefusesOutsideABoundary shows on the real
// thing.
type table struct {
	// inside are the processes in the same sandbox, by ID.
	inside map[int]bool
	// outside are the other processes of the machine.
	outside []int
	// ended are processes, anywhere on the machine, that have ended and not
	// been cleared away: a signal to one is answered as delivered, whoever
	// sends it.
	ended []int
	// spawn, when set, is called at each kill of a process and returns the
	// ID of a process the dying one had started, or zero.
	spawn func(killed int) int
	// open are folders that can be listed; any other is refused.
	open    []string
	killed  []int
	passes  int
	settled int
}

func (tb *table) sweeper(self, parent int) sweeper {
	return sweeper{
		self: self, parent: parent,
		each: func(f func(pid int)) {
			tb.passes++
			var pids []int
			for pid := range tb.inside {
				pids = append(pids, pid)
			}
			pids = append(append(pids, tb.outside...), tb.ended...)
			slices.Sort(pids)
			for _, pid := range pids {
				f(pid)
			}
		},
		kill: func(pid int, sig syscall.Signal) error {
			switch {
			case slices.Contains(tb.ended, pid):
				return nil
			case slices.Contains(tb.outside, pid):
				return syscall.EPERM
			case !tb.inside[pid]:
				return syscall.ESRCH
			case sig == 0:
				return nil
			}
			tb.killed = append(tb.killed, pid)
			// Stopped, and not yet cleared away.
			delete(tb.inside, pid)
			tb.ended = append(tb.ended, pid)
			if tb.spawn != nil {
				if child := tb.spawn(pid); child != 0 {
					tb.inside[child] = true
				}
			}
			return nil
		},
		alive: func(pid int) bool { return tb.inside[pid] || slices.Contains(tb.outside, pid) },
		list: func(dir string) error {
			if slices.Contains(tb.open, dir) {
				return nil
			}
			return &os.PathError{Op: "open", Path: dir, Err: syscall.EPERM}
		},
		pause:  func() {},
		settle: func() { tb.settled++ },
	}
}

// proven is a sweep as a process inside a boundary makes it: confinement
// shown at the start, and the sweep later. between is what happens on the
// machine in the meantime.
func (tb *table) proven(self, parent int, c Confined, ended bool, between func()) (int, error) {
	s := tb.sweeper(self, parent)
	p := &Proof{c: c, s: s, err: s.confined(c, false)}
	if between != nil {
		between()
	}
	return p.Sweep(ended)
}

// A sweep stops every process the sandbox lets this one signal, and no other;
// and it stops nothing unless it showed at its start, and shows again at the
// sweep, that it is inside a boundary that confines signals.
func TestSweepStopsWhatIsInsideTheBoundaryAndNothingElse(t *testing.T) {
	const self, parent, launcher = 500, 400, 100
	confined := Confined{Outside: launcher, Closed: "/Users/mayor"}
	inside := func() map[int]bool { return map[int]bool{self: true, parent: true, 501: true, 502: true, 777: true} }

	t.Run("everything inside but this process and its parent", func(t *testing.T) {
		tb := &table{inside: inside(), outside: []int{1, launcher, 200, 300}}
		n, err := tb.proven(self, parent, confined, true, nil)
		slices.Sort(tb.killed)
		if err != nil || n != 3 || !slices.Equal(tb.killed, []int{501, 502, 777}) {
			t.Errorf("stopped %d %v, %v; want the three other processes inside and no other", n, tb.killed, err)
		}
		if tb.passes != 2 {
			t.Errorf("a sweep ends with the first pass that stops nothing new, after %d", tb.passes)
		}
		if tb.settled != 1 {
			t.Errorf("after a program that ended by itself, what it was taking down is given a moment first: settled %d times", tb.settled)
		}
	})
	t.Run("a program that had to be ended is swept at once", func(t *testing.T) {
		tb := &table{inside: inside(), outside: []int{launcher}}
		if n, err := tb.proven(self, parent, confined, false, nil); err != nil || n != 3 || tb.settled != 0 {
			t.Errorf("stopped %d, %v, settled %d times; want three and no wait", n, err, tb.settled)
		}
	})
	t.Run("a process that has ended is not one to stop, wherever it is", func(t *testing.T) {
		// Two that ended elsewhere on the machine and were not cleared away:
		// a signal to them is answered as delivered, by any sender.
		tb := &table{inside: inside(), outside: []int{launcher}, ended: []int{900, 901}}
		n, err := tb.proven(self, parent, confined, true, nil)
		if err != nil || n != 3 || slices.Contains(tb.killed, 900) || slices.Contains(tb.killed, 901) || tb.passes != 2 {
			t.Errorf("stopped %d %v in %d passes, %v; want the three inside, and the ended ones neither tried nor counted", n, tb.killed, tb.passes, err)
		}
	})
	t.Run("what a stopped process had started is stopped in a later pass", func(t *testing.T) {
		next := 600
		tb := &table{inside: inside(), outside: []int{launcher}}
		tb.spawn = func(killed int) int {
			if (killed == 777 || killed > 600) && next < 603 {
				next++
				return next
			}
			return 0
		}
		n, err := tb.proven(self, parent, confined, true, nil)
		if err != nil || n != 6 || len(tb.inside) != 2 {
			t.Errorf("stopped %d, %v, left %v; want the three, and the three started one after another as each was stopped", n, err, tb.inside)
		}
	})
	t.Run("processes that keep appearing are given up on, and it says so", func(t *testing.T) {
		next := 1000
		tb := &table{inside: inside(), outside: []int{launcher}}
		tb.spawn = func(int) int { next++; return next }
		n, err := tb.proven(self, parent, confined, true, nil)
		if err == nil || !strings.Contains(err.Error(), "kept appearing") || n < sweepPasses || tb.passes != sweepPasses {
			t.Errorf("stopped %d in %d passes, %v; want it given up on after %d passes", n, tb.passes, err, sweepPasses)
		}
	})
	t.Run("a launcher that has gone by the time of the sweep does not undo what was shown at the start", func(t *testing.T) {
		tb := &table{inside: inside(), outside: []int{launcher, 200}}
		n, err := tb.proven(self, parent, confined, true, func() { tb.outside = []int{200} })
		if err != nil || n != 3 {
			t.Errorf("stopped %d, %v; want the sweep to go on: a sandbox is not shed when the launcher ends", n, err)
		}
	})

	// The refusals: each leaves every process alone.
	refused := func(t *testing.T, tb *table, n int, err error, want string) {
		t.Helper()
		if !errors.Is(err, ErrNotConfined) || !strings.Contains(err.Error(), want) || n != 0 {
			t.Errorf("want the sweep refused with %q, got %d, %v", want, n, err)
		}
		if len(tb.killed) != 0 || tb.passes != 0 || tb.settled != 0 {
			t.Errorf("a refused sweep must try nothing, it stopped %v in %d passes", tb.killed, tb.passes)
		}
	}
	for name, c := range map[string]struct {
		change func(tb *table, c *Confined)
		want   string
	}{
		"the process outside can be signalled": {func(tb *table, c *Confined) { tb.inside[launcher] = true; tb.outside = nil }, "can be signalled"},
		"the process outside is not there":     {func(tb *table, c *Confined) { tb.outside = nil }, "not because a sandbox refused it"},
		"the process outside has ended":        {func(tb *table, c *Confined) { tb.outside, tb.ended = nil, []int{launcher} }, "can be signalled"},
		"the closed folder can be listed":      {func(tb *table, c *Confined) { tb.open = []string{c.Closed} }, "can be listed"},
		"no process outside was named":         {func(tb *table, c *Confined) { c.Outside = 0 }, "not a process outside"},
		"process 1 as the one outside":         {func(tb *table, c *Confined) { c.Outside = 1 }, "not a process outside"},
		"this process as the one outside":      {func(tb *table, c *Confined) { c.Outside = self }, "not a process outside"},
		"its parent as the one outside":        {func(tb *table, c *Confined) { c.Outside = parent }, "not a process outside"},
		"no closed folder was named":           {func(tb *table, c *Confined) { c.Closed = "" }, "not a folder the boundary closes"},
		"a closed folder that is not absolute": {func(tb *table, c *Confined) { c.Closed = "home" }, "not a folder the boundary closes"},
	} {
		t.Run("refused at the start: "+name, func(t *testing.T) {
			tb := &table{inside: inside(), outside: []int{1, launcher, 200}}
			c2 := confined
			c.change(tb, &c2)
			n, err := tb.proven(self, parent, c2, true, nil)
			refused(t, tb, n, err, c.want)
		})
	}
	t.Run("refused at the start: a failure that is not a sandbox's refusal", func(t *testing.T) {
		tb := &table{inside: inside(), outside: []int{launcher}}
		s := tb.sweeper(self, parent)
		s.list = func(dir string) error { return &os.PathError{Op: "open", Path: dir, Err: syscall.ENOENT} }
		n, err := (&Proof{c: confined, s: s, err: s.confined(confined, false)}).Sweep(true)
		refused(t, tb, n, err, "not because a sandbox refused it")
	})
	// What was shown at the start is shown again at the sweep, and a refusal
	// at the start is never undone by what the machine looks like later.
	t.Run("refused at the sweep: the launcher's number now answers a signal", func(t *testing.T) {
		tb := &table{inside: inside(), outside: []int{launcher}}
		n, err := tb.proven(self, parent, confined, true, func() { tb.outside = nil; tb.inside[launcher] = true })
		refused(t, tb, n, err, "can be signalled")
	})
	t.Run("refused at the sweep: the closed folder can now be listed", func(t *testing.T) {
		tb := &table{inside: inside(), outside: []int{launcher}}
		n, err := tb.proven(self, parent, confined, true, func() { tb.open = []string{confined.Closed} })
		refused(t, tb, n, err, "can be listed")
	})
	t.Run("refused at the start stays refused", func(t *testing.T) {
		tb := &table{inside: inside(), outside: nil}
		n, err := tb.proven(self, parent, confined, true, func() { tb.outside = []int{launcher} })
		refused(t, tb, n, err, "not because a sandbox refused it")
	})
}

// The sweep's waits, as a process inside a boundary makes them
// (ProveConfined): half a second before the first pass where the program
// ended by itself, none where it had to be ended, and 20 ms between passes;
// processes that keep appearing are given up on after 50 passes, and the
// sweep says so.
func TestTheSweepWaitsHalfASecondFirstAndPausesBetweenItsFiftyPasses(t *testing.T) {
	var waits []time.Duration
	was := sweepSleep
	t.Cleanup(func() { sweepSleep = was })
	sweepSleep = func(d time.Duration) { waits = append(waits, d) }
	// No process outside named: the proof refuses at once, trying nothing on
	// the machine, and the sweeper it made keeps its own waits.
	made := ProveConfined(Confined{}).s
	const self, parent, launcher = 500, 400, 100
	confined := Confined{Outside: launcher, Closed: "/Users/mayor"}
	for _, ended := range []bool{true, false} {
		waits = nil
		next := 1000
		tb := &table{inside: map[int]bool{self: true, parent: true, 501: true}, outside: []int{launcher}}
		tb.spawn = func(int) int { next++; return next }
		s := tb.sweeper(self, parent)
		s.pause, s.settle = made.pause, made.settle
		n, err := (&Proof{c: confined, s: s, err: s.confined(confined, false)}).Sweep(ended)
		if err == nil || !strings.Contains(err.Error(), "through 50 passes") || tb.passes != 50 || n != 50 {
			t.Errorf("ended %v: stopped %d in %d passes, %v; want 50 passes, then given up on and said", ended, n, tb.passes, err)
		}
		pauses := waits
		if ended {
			if len(waits) == 0 || waits[0] != 500*time.Millisecond {
				t.Errorf("after a program that ended by itself, the waits begin %v; want 500ms", waits[:min(len(waits), 1)])
				continue
			}
			pauses = waits[1:]
		}
		if len(pauses) < 49 || len(pauses) > 50 {
			t.Errorf("ended %v: %d pauses in 50 passes", ended, len(pauses))
		}
		for _, d := range pauses {
			if d != 20*time.Millisecond {
				t.Errorf("ended %v: a pause of %v between passes; want 20ms", ended, d)
				break
			}
		}
	}
}

// The real thing, where it must refuse: a test is never inside a boundary
// that keeps it from signalling a child of its own, so the proof fails at
// the start and the sweep stops nothing, in a sandbox or out of one.
func TestSweepRefusesOutsideABoundary(t *testing.T) {
	child := exec.Command("/bin/sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _, _ = child.Process.Wait() })
	proof := ProveConfined(Confined{Outside: child.Process.Pid, Closed: t.TempDir()})
	for _, ended := range []bool{true, false} {
		if n, err := proof.Sweep(ended); !errors.Is(err, ErrNotConfined) || n != 0 {
			t.Fatalf("want the sweep refused, got %d, %v", n, err)
		}
	}
	if syscall.Kill(child.Process.Pid, 0) != nil {
		t.Error("a refused sweep stopped a process")
	}
}

// The line a sweep leaves, and what a launcher reads from the end of a
// session's standard error.
func TestSweepLineIsReadFromTheEnd(t *testing.T) {
	for _, c := range []struct {
		text    string
		stopped int
		state   string
		found   bool
	}{
		{SweepLine(3, true, nil), 3, SweepLeft, true},
		{SweepLine(5, false, nil), 5, SweepStopped, true},
		{"a warning of the session's\n" + SweepLine(0, true, nil), 0, SweepLeft, true},
		{SweepLine(2, true, errors.New("processes kept\nappearing")), 2, "processes kept appearing", true},
		// The last line is the sweep's own: one a session wrote before it does
		// not count.
		{SweepLine(9, true, nil) + "more output\n" + SweepLine(1, true, nil), 1, SweepLeft, true},
		{"no line at all\n", 0, "", false},
		{"", 0, "", false},
		{"x" + sweepPrefix + "4\tleft\n", 0, "", false},
		{sweepPrefix + "many\tleft\n", 0, "", false},
		{sweepPrefix + "-1\tleft\n", 0, "", false},
		{sweepPrefix + "4\n", 0, "", false},
		{sweepPrefix + "4\t\n", 0, "", false},
	} {
		stopped, state, found := ReadSweepLine(c.text)
		if stopped != c.stopped || state != c.state || found != c.found {
			t.Errorf("ReadSweepLine(%q) = %d, %q, %v; want %d, %q, %v", c.text, stopped, state, found, c.stopped, c.state, c.found)
		}
	}
	if _, state, found := ReadSweepLine(SweepLine(0, true, ErrNotConfined)); !found || !strings.Contains(state, "nothing was stopped") {
		t.Errorf("a refusal is read back as the reason: %q, %v", state, found)
	}
	// The line starts on a line of its own, so that it is found after a
	// program that was ended in the middle of one.
	if n, state, found := ReadSweepLine("the program was writing th" + SweepLine(3, false, nil)); !found || n != 3 || state != SweepStopped {
		t.Errorf("a sweep line after an unfinished line: %d, %q, %v", n, state, found)
	}
	// What a program wrote last, without the sweep's lines.
	if got := WithoutSweepLines("first\nsec" + SweepLine(1, true, nil) + "third\n" + SweepLine(0, false, nil)); got != "first\nsec\nthird\n\n" {
		t.Errorf("WithoutSweepLines = %q", got)
	}
}

// What the sweep's own question rests on, tried on the real system: a
// process that has ended and not been cleared away still answers a signal as
// if it were there, and is told from a living one by having no process group
// to ask for. Signal 0 only, to a child of the test's own.
func TestAnEndedProcessAnswersASignalAndHasNoGroup(t *testing.T) {
	cmd := exec.Command("/usr/bin/true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	// Ended a moment after it was started, and not waited for yet.
	deadline := time.Now().Add(5 * time.Second)
	var gerr error
	for time.Now().Before(deadline) {
		if _, gerr = syscall.Getpgid(pid); errors.Is(gerr, syscall.ESRCH) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	kerr := syscall.Kill(pid, 0)
	_ = cmd.Wait()
	if !errors.Is(gerr, syscall.ESRCH) {
		t.Fatalf("asking for the group of a process that has ended: %v, want no such process", gerr)
	}
	if kerr != nil {
		t.Errorf("a signal to a process that has ended and not been cleared away: %v, want it answered as delivered", kerr)
	}
	// And once it has been cleared away, neither answers.
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Logf("after it was cleared away a signal says %v (its number may already be another's)", err)
	}
}

// What is left of a process group is killed at the deadline, and a group
// that is already empty returns at once.
func TestStopGroupWaitsForAGroupToEmptyThenKillsIt(t *testing.T) {
	start := func(seconds string) *exec.Cmd {
		cmd := exec.Command("/bin/sleep", seconds)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
		return cmd
	}
	// Still running at the deadline: killed.
	stuck := start("60")
	began := time.Now()
	StopGroup(stuck.Process.Pid, began.Add(200*time.Millisecond))
	if took := time.Since(began); took < 150*time.Millisecond || took > 5*time.Second {
		t.Errorf("a group that does not empty is waited for until the deadline, took %s", took)
	}
	if state, _ := stuck.Process.Wait(); state == nil || state.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Errorf("what was left of the group was not killed: %v", state)
	}
	// Ends by itself, and is waited for and cleared away: no wait to the
	// deadline, and no kill.
	quick := start("0.1")
	go func() { _, _ = quick.Process.Wait() }()
	began = time.Now()
	StopGroup(quick.Process.Pid, began.Add(30*time.Second))
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("a group that emptied by itself was waited for %s", took)
	}
	// Not a group of a launcher's making: nothing is signalled.
	StopGroup(0, time.Now())
	StopGroup(1, time.Now())
}

// TestSuperviseHelper is not a test. Started as a child by the tests below,
// it runs `saasy start-in` as saasy does, with the arguments its environment
// names, and exits with the status the command exits with.
func TestSuperviseHelper(t *testing.T) {
	args := os.Getenv("SAASY_TEST_START_IN")
	if args == "" {
		t.Skip("a helper, started by TestStartInRunsAProgramAndSweepsAfterIt")
	}
	os.Exit(runStartIn(strings.Split(args, "\x1f")))
}

// runStartIn is `saasy start-in` with the given arguments, in this process:
// the command as saasy registers it, with the exit status it asks for.
func runStartIn(args []string) int {
	code := 0
	osExit = func(c int) { code = c }
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: os.Stdout})
	root.SetErr(os.Stderr)
	root.SetArgs(append([]string{StartCommand}, args...))
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return code
}

// shared is a buffer a process writes while a test reads it.
type shared struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *shared) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *shared) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// `saasy start-in`, handed what shows a boundary: the program runs in the
// folder as a child, its exit status is the process's own, and the sweep's
// line is the last thing on standard error. Here there is no boundary: the
// process named as the one outside is the test's own, which is the helper's
// parent and which it could signal, so every sweep is refused and nothing
// but the program itself is ever stopped. The sweep inside a real boundary
// is judged by the real-sandbox tests.
func TestStartInRunsAProgramAndSweepsAfterIt(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	startWith := func(args []string) (*exec.Cmd, *shared, *shared) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestSuperviseHelper$")
		cmd.Dir = t.TempDir()
		cmd.Env = []string{"SAASY_TEST_START_IN=" + strings.Join(args, "\x1f"), "PATH=/bin:/usr/bin", "KEPT=as it was"}
		var stdout, stderr shared
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		cmd.Stdin = strings.NewReader("a line on stdin\n")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		return cmd, &stdout, &stderr
	}
	start := func(program string, grace time.Duration) (*exec.Cmd, *shared, *shared) {
		t.Helper()
		return startWith([]string{"--dir", dir, "--outside-pid", strconv.Itoa(os.Getpid()), "--closed", dir, "--stop-grace", grace.String(), "--", "/bin/sh", "-c", program})
	}
	status := func(cmd *exec.Cmd) int {
		var exit *exec.ExitError
		if err := cmd.Wait(); errors.As(err, &exit) {
			return exit.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return 0
	}
	refused := func(stderr string) bool {
		n, state, found := ReadSweepLine(stderr)
		return found && n == 0 && strings.Contains(state, "nothing was stopped") && strings.HasSuffix(stderr, "\n") &&
			strings.HasPrefix(stderr[strings.LastIndex(strings.TrimSuffix(stderr, "\n"), "\n")+1:], sweepPrefix)
	}

	t.Run("the program runs in the folder with the streams and the environment", func(t *testing.T) {
		cmd, stdout, stderr := start(`pwd -P; echo "PWD=$PWD KEPT=$KEPT"; cat; echo to stderr >&2; exit 3`, time.Second)
		if code := status(cmd); code != 3 {
			t.Errorf("the exit status is the program's own, got %d", code)
		}
		if want := dir + "\nPWD=" + dir + " KEPT=as it was\na line on stdin\n"; stdout.String() != want {
			t.Errorf("stdout = %q, want %q", stdout.String(), want)
		}
		if !strings.HasPrefix(stderr.String(), "to stderr\n") || !refused(stderr.String()) {
			t.Errorf("stderr holds the program's own, then the sweep's line, last, with why it stopped nothing:\n%s", stderr.String())
		}
	})
	t.Run("a program a signal ended", func(t *testing.T) {
		cmd, _, stderr := start(`kill -9 $$`, time.Second)
		if code := status(cmd); code != 128+9 {
			t.Errorf("want 128 and the signal's number, got %d", code)
		}
		if !refused(stderr.String()) {
			t.Errorf("the sweep's line is there whatever ended the program:\n%s", stderr.String())
		}
	})
	t.Run("told to stop, a program that ends by itself is waited for", func(t *testing.T) {
		cmd, stdout, stderr := start(`trap 'echo stopping; exit 7' TERM; echo ready; while :; do sleep 0.05; done`, 10*time.Second)
		waitFor(t, stdout, "ready")
		began := time.Now()
		_ = cmd.Process.Signal(syscall.SIGTERM)
		if code := status(cmd); code != 7 || time.Since(began) > 5*time.Second {
			t.Errorf("want the program's own exit status 7, well inside the grace; got %d after %s", code, time.Since(began))
		}
		if strings.Count(stdout.String(), "stopping") != 1 || !refused(stderr.String()) {
			t.Errorf("the signal is passed on, once, and the sweep's line follows:\n%s\n%s", stdout.String(), stderr.String())
		}
	})
	t.Run("told to stop twice, the program is told once", func(t *testing.T) {
		cmd, stdout, _ := start(`n=0; trap 'n=$((n+1)); echo "told $n"' TERM; echo ready; while [ ! -f done ]; do sleep 0.05; done; exit 5`, 10*time.Second)
		waitFor(t, stdout, "ready")
		_ = cmd.Process.Signal(syscall.SIGTERM)
		waitFor(t, stdout, "told 1")
		_ = cmd.Process.Signal(syscall.SIGTERM)
		_ = cmd.Process.Signal(syscall.SIGHUP)
		time.Sleep(300 * time.Millisecond)
		if err := os.WriteFile(filepath.Join(dir, "done"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(filepath.Join(dir, "done")) })
		if code := status(cmd); code != 5 || strings.Contains(stdout.String(), "told 2") {
			t.Errorf("want the first signal passed on and no other; status %d, output %q", code, stdout.String())
		}
	})
	t.Run("told to stop, a program that goes on is ended when the grace is over", func(t *testing.T) {
		cmd, stdout, stderr := start(`trap '' TERM; echo ready; while :; do sleep 0.05; done`, 300*time.Millisecond)
		waitFor(t, stdout, "ready")
		began := time.Now()
		_ = cmd.Process.Signal(syscall.SIGTERM)
		code := status(cmd)
		if took := time.Since(began); code != 128+9 || took < 250*time.Millisecond || took > 5*time.Second {
			t.Errorf("want the program killed at the end of the grace; got status %d after %s", code, took)
		}
		if !refused(stderr.String()) {
			t.Errorf("the sweep's line:\n%s", stderr.String())
		}
	})
	t.Run("told to sweep now, the program is ended at once", func(t *testing.T) {
		cmd, stdout, stderr := start(`trap '' TERM; echo ready; while :; do sleep 0.05; done`, time.Minute)
		waitFor(t, stdout, "ready")
		began := time.Now()
		_ = cmd.Process.Signal(syscall.SIGUSR2)
		if code := status(cmd); code != 128+9 || time.Since(began) > 5*time.Second {
			t.Errorf("want the program killed at once; got status %d after %s", code, time.Since(began))
		}
		if !refused(stderr.String()) {
			t.Errorf("the sweep's line:\n%s", stderr.String())
		}
	})
	// With nothing to show a boundary by, the process becomes the program, as
	// a plain wrapper does: nothing of saasy is left around it, and nothing
	// is swept.
	t.Run("handed nothing to show a boundary by, it becomes the program", func(t *testing.T) {
		cmd, stdout, stderr := startWith([]string{"--dir", dir, "--", "/bin/sh", "-c", `pwd -P; exit 4`})
		if code := status(cmd); code != 4 || stdout.String() != dir+"\n" {
			t.Errorf("status %d, stdout %q", code, stdout.String())
		}
		if _, _, found := ReadSweepLine(stderr.String()); found {
			t.Errorf("no sweep is made by a process that became the program:\n%s", stderr.String())
		}
	})
	t.Run("a folder or a program that is not named whole is refused", func(t *testing.T) {
		var stderr bytes.Buffer
		for _, c := range []struct {
			dir  string
			argv []string
		}{{"relative", []string{"/bin/sh"}}, {dir, nil}, {dir, []string{"sh"}}, {filepath.Join(dir, "absent"), []string{"/bin/sh"}}} {
			if code := Supervise(c.dir, c.argv, Confined{}, time.Second, &stderr); code != 2 {
				t.Errorf("Supervise(%q, %v) = %d, want 2", c.dir, c.argv, code)
			}
		}
		if _, _, found := ReadSweepLine(stderr.String()); found {
			t.Errorf("nothing was started, so nothing was swept:\n%s", stderr.String())
		}
	})
}

// waitFor waits until what a process printed holds a word.
func waitFor(t *testing.T, out *shared, word string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), word) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the program never printed %q: %q", word, out.String())
}
