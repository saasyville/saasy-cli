package servelock

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// One daemon of a project per machine: a second refuses naming the first, and
// the lock is free again once the first has let go.
func TestASecondServeOnThisMachineRefuses(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	release, err := Acquire(p, "p")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p.ServeLock("p"))
	if err != nil {
		t.Fatal(err)
	}
	pid, since, ok := Parse(raw)
	if !ok || pid != os.Getpid() || since.IsZero() || time.Since(since) > time.Minute {
		t.Errorf("the lock holds %q, read as pid %d since %s (%v)", raw, pid, since, ok)
	}
	_, err = Acquire(p, "p")
	if err == nil || !strings.Contains(err.Error(), "already running on this machine") || !strings.Contains(err.Error(), "process "+strconv.Itoa(os.Getpid())) {
		t.Errorf("a second serve: %v", err)
	}
	// Another project's lock is another lock.
	release2, err := Acquire(p, "q")
	if err != nil {
		t.Errorf("another project's serve lock: %v", err)
	} else {
		release2()
	}
	release()
	release3, err := Acquire(p, "p")
	if err != nil {
		t.Errorf("the lock after the first let go: %v", err)
	} else {
		release3()
	}
}

// A look says that a daemon serves while the project's lock is held, and at no
// other time, whatever the file that a daemon left there names. It leaves the
// lock free to take, and makes no file.
func TestALookSaysADaemonServesOnlyWhileTheLockIsHeld(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	if Serving(p, "p") {
		t.Error("a daemon serves with no lock file")
	}
	if _, err := os.Lstat(p.Project("p")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the look made the project's folder: %v", err)
	}
	for range 2 {
		release, err := Acquire(p, "p")
		if err != nil {
			t.Fatal(err)
		}
		if !Serving(p, "p") || Serving(p, "q") {
			t.Errorf("with the lock of p held, a daemon of p serves: %v, and one of q: %v", Serving(p, "p"), Serving(p, "q"))
		}
		release()
		if Serving(p, "p") {
			t.Error("a daemon serves by the file that the last one left")
		}
	}
}

// A lock that cannot be looked at is an error that names it, and never no
// daemon; to a reader that asks for no reason it is none.
func TestALookThatFailsSaysWhyAndNotThatNoDaemonServes(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	if serving, err := Look(p, "p"); serving || err != nil {
		t.Errorf("with no lock file: %v, %v", serving, err)
	}
	release, err := Acquire(p, "p")
	if err != nil {
		t.Fatal(err)
	}
	if serving, err := Look(p, "p"); !serving || err != nil {
		t.Errorf("with the lock held: %v, %v", serving, err)
	}
	release()
	if serving, err := Look(p, "p"); serving || err != nil {
		t.Errorf("with the lock free: %v, %v", serving, err)
	}
	if err := errors.Join(os.Remove(p.ServeLock("p")), os.Symlink(filepath.Join(p.Root, "elsewhere"), p.ServeLock("p"))); err != nil {
		t.Fatal(err)
	}
	if serving, err := Look(p, "p"); serving || err == nil || !strings.Contains(err.Error(), p.ServeLock("p")) || Serving(p, "p") {
		t.Errorf("with a link in its place: %v, %v", serving, err)
	}
}

// A link planted at the serve lock's path is refused, never followed: what it
// points at is neither written nor made.
func TestALinkAtTheServeLocksPathIsRefused(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	if err := os.MkdirAll(p.Project("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	kept, missing := filepath.Join(elsewhere, "kept"), filepath.Join(elsewhere, "missing")
	if err := os.WriteFile(kept, []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{kept, missing} {
		if err := os.Remove(p.ServeLock("p")); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p.ServeLock("p")); err != nil {
			t.Fatal(err)
		}
		release, err := Acquire(p, "p")
		if err == nil {
			release()
			t.Errorf("the serve lock was taken through a link to %s", target)
		} else if !strings.Contains(err.Error(), "opening the serve lock") {
			t.Errorf("a link to %s: %v", target, err)
		}
	}
	if raw, err := os.ReadFile(kept); err != nil || string(raw) != "kept\n" {
		t.Errorf("the link's target holds %q, %v", raw, err)
	}
	if _, err := os.Lstat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the link's target was made: %v", err)
	}
}

func TestParseServeLock(t *testing.T) {
	for raw, want := range map[string]int{
		"pid 12\nsince 2026-10-07T12:00:00Z\n": 12,
		"pid 12\n":                             12,
		"pid 0\n":                              0,
		"pid x\n":                              0,
		"":                                     0,
		"process 12\n":                         0,
		"pid 12\nsince yesterday\n":            0,
	} {
		pid, _, ok := Parse([]byte(raw))
		if ok != (want > 0) || pid != want {
			t.Errorf("%q: pid %d, ok %v; want %d", raw, pid, ok, want)
		}
	}
}

// helperEnv marks the test binary started again as a stand-in daemon: it
// takes the serve lock of the project named by the arguments, says "held",
// and says "woke" when the wake signal reaches it.
const helperEnv = "SAASY_SERVELOCK_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) == "1" {
		holdAndWait(os.Args[1], os.Args[2])
		return
	}
	os.Exit(m.Run())
}

func holdAndWait(root, project string) {
	woke := make(chan os.Signal, 1)
	signal.Notify(woke, WakeSignal)
	release, err := Acquire(config.Paths{Root: root}, project)
	if err != nil {
		fmt.Println("refused:", err)
		os.Exit(2)
	}
	defer release()
	fmt.Println("held")
	select {
	case <-woke:
		fmt.Println("woke")
	case <-time.After(time.Minute):
		fmt.Println("timed out")
		os.Exit(3)
	}
}

// A write wakes the daemon that holds the serve lock, and signals nothing
// when the lock is free, whatever process ID the file still names.
func TestAWakeReachesOnlyADaemonThatHoldsTheLock(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	if Wake(p, "p") {
		t.Error("woke with no lock file")
	}
	// A stale file naming a process that is alive and is not a daemon: this
	// test's own child, which the signal would end.
	sleeper := exec.Command("sleep", "30")
	if err := sleeper.Start(); err != nil {
		t.Skip("no sleep:", err)
	}
	defer func() { _ = sleeper.Process.Kill(); _, _ = sleeper.Process.Wait() }()
	if err := os.MkdirAll(p.Project("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.ServeLock("p"), []byte("pid "+strconv.Itoa(sleeper.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Wake(p, "p") {
		t.Error("woke on a lock nobody holds")
	}
	if err := sleeper.Process.Signal(syscall.Signal(0)); err != nil {
		t.Errorf("the stale file's process is gone: %v", err)
	}
	// A process never wakes itself.
	release, err := Acquire(p, "p")
	if err != nil {
		t.Fatal(err)
	}
	if Wake(p, "p") {
		t.Error("a process woke itself")
	}
	release()
	// A stand-in daemon holds the lock: the wake reaches it.
	daemon := exec.Command(os.Args[0], p.Root, "p")
	daemon.Env = append(os.Environ(), helperEnv+"=1")
	out, err := daemon.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	daemon.Stderr = os.Stderr
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = daemon.Process.Kill(); _, _ = daemon.Process.Wait() }()
	lines := bufio.NewScanner(out)
	if !lines.Scan() || lines.Text() != "held" {
		t.Fatalf("the stand-in daemon said %q", lines.Text())
	}
	if !Wake(p, "p") {
		t.Fatal("the wake was not sent to the lock's holder")
	}
	if !lines.Scan() || lines.Text() != "woke" {
		t.Errorf("the stand-in daemon said %q, not woke", lines.Text())
	}
	if err := daemon.Wait(); err != nil {
		t.Errorf("the stand-in daemon ended with: %v", err)
	}
}
