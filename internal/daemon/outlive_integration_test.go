//go:build integration

package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// What the test binary is told in its environment when it is started as a
// process of TestARunOutlivesTheDaemonThatStartedIt's (TestMain).
const (
	roleVar    = "SAASY_TEST_ROLE"
	recordVar  = "SAASY_TEST_RECORD"
	rootVar    = "SAASY_TEST_ROOT"
	remoteVar  = "SAASY_TEST_REMOTE"
	programVar = "SAASY_TEST_PROGRAM"
)

// TestMain lets the test binary be a daemon in a process of its own, which a
// test kills, or the run such a daemon started: the branch is here, before
// the testing package reads its flags or writes anything.
func TestMain(m *testing.M) {
	switch os.Getenv(roleVar) {
	case "serve":
		os.Exit(serveAlone())
	case "standin":
		os.Exit(outliving())
	case "driver":
		os.Exit(asDriver())
	case "piece":
		os.Exit(asPiece())
	}
	os.Exit(m.Run())
}

// serveAlone is a daemon in a process of its own, as `saasy serve` is, over
// the machine root, the records remote, and the fake program a test made
// (newDispatcher): its clock stands at the dispatcher's start, its log is
// record/daemon.log, and record/daemon-ready is there once its first tick
// is done. It serves until it is killed.
func serveAlone() int {
	record := os.Getenv(recordVar)
	logFile, err := os.Create(filepath.Join(record, "daemon.log"))
	if err != nil {
		return 2
	}
	prog, err := rememberProgram(os.Getenv(programVar))
	if err != nil {
		fmt.Fprintln(logFile, err)
		return 2
	}
	start := newClock().Now()
	err = Serve(context.Background(), Options{
		Paths: config.Paths{Root: os.Getenv(rootVar)}, Project: "p", Proj: config.Project{RecordsRemote: os.Getenv(remoteVar)}, Version: "t", Machine: "host-a",
		VerifyPin: func() error { return nil }, Program: prog,
		Secrets: run.Secrets{Accounts: map[string]runner.Secret{testutil.ClaudeSecret: claudeLogin}, GitHub: "github-token-of-twenty-chars"},
		Cap:     2, Log: slog.New(slog.NewTextHandler(logFile, nil)), Now: func() time.Time { return start },
		Ready: func() {
			if err := os.WriteFile(filepath.Join(record, "daemon-ready"), nil, 0o644); err != nil {
				fmt.Fprintln(logFile, err)
			}
		},
	})
	fmt.Fprintln(logFile, "serve ended:", err)
	return 1
}

// placeHanded is the place that the daemon handed this process, taken as the
// run command takes it, nil where the arguments name none.
func placeHanded(p config.Paths) (*lanes.Place, error) {
	i := slices.Index(os.Args, "--"+lanes.PlaceFlag)
	if i < 0 || i+1 == len(os.Args) {
		return nil, nil
	}
	fd, err := strconv.Atoi(os.Args[i+1])
	if err != nil {
		return nil, err
	}
	return lanes.HandedPlace(p, fd)
}

// outliving stands in for `saasy run --unattended` once its daemon has
// started it: a Go program on the daemon's pipes, which takes the
// broken-pipe signal as the run does (cli.KeepOnBrokenPipe), writes itself in
// the place it was handed, takes its own run
// lock with the line a run writes, says its run ID, writes its process ID
// to record/claimed, and then says a line on standard output and one on
// standard error every 50 milliseconds, as a run says its stages, until
// record/end is there or a signal ends it. A pass whose two writes both fail
// with EPIPE writes its number to record/broken. Each pass collects the
// garbage first, as a run of an hour has many times over, so that a lock
// held by a file the stand-in no longer reaches is let go at once, every
// time, and not at whatever moment the load of the machine brings a
// collection.
func outliving() int {
	cli.KeepOnBrokenPipe()
	record, root := os.Getenv(recordVar), ""
	for i, a := range os.Args {
		if a == "--root" && i+1 < len(os.Args) {
			root = os.Args[i+1]
		}
	}
	// Said on standard error, which the daemon logs as the refusal's reason.
	refused := func(err error) int {
		fmt.Fprintln(os.Stderr, "the stand-in:", err)
		return 2
	}
	place, err := placeHanded(config.Paths{Root: root})
	if err == nil && place == nil {
		err = errors.New("the daemon handed it no place")
	}
	if err == nil {
		err = place.Names(config.Paths{Root: root}, lanes.PlacesWait, lanes.PlaceHolder{Project: "p", Ticket: os.Args[2], PID: os.Getpid(), Since: time.Now()})
	}
	if err != nil {
		return refused(err)
	}
	defer place.Close()
	path := config.Paths{Root: root}.RunLock("p", "b", leftRun)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return refused(err)
	}
	lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return refused(err)
	}
	// Held until the stand-in ends, as a run holds its lock until its
	// release: a file the program no longer reaches is closed by the
	// collector, and the kernel lets go of its lock with it
	// (.saasy/blueprints/knowledge/gotchas.md).
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return refused(err)
	}
	if _, err := lock.WriteAt([]byte(run.LockLine(leftRun, os.Getpid(), time.Now())), 0); err != nil {
		return refused(err)
	}
	if _, err := fmt.Printf("run %s\n", leftRun); err != nil {
		return refused(err)
	}
	if err := os.WriteFile(filepath.Join(record, "claimed"), []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		return refused(err)
	}
	for n := 1; ; n++ {
		runtime.GC()
		if _, err := os.Lstat(filepath.Join(record, "end")); err == nil {
			return 0
		} else if !errors.Is(err, os.ErrNotExist) {
			return refused(err)
		}
		_, outErr := fmt.Fprintf(os.Stdout, "still going %d\n", n)
		_, errErr := fmt.Fprintf(os.Stderr, "run %s: still going %d\n", leftRun, n)
		for _, err := range []error{outErr, errErr} {
			if err != nil && !errors.Is(err, syscall.EPIPE) {
				return refused(err)
			}
		}
		if outErr != nil && errErr != nil {
			if err := os.WriteFile(filepath.Join(record, "broken"), []byte(strconv.Itoa(n)), 0o644); err != nil {
				return refused(err)
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A daemon killed leaves its runs going: a run the daemon started outlives the
// daemon. A daemon in a process of its own picks the ticket and starts its
// run, a Go program that writes to the daemon's pipes as `saasy run
// --unattended` does (outliving), and is killed with SIGKILL: its children
// are not stopped, and its pipes are left with no reader. The run's writes
// after that fail with EPIPE, and it goes on; the daemon started next adopts
// it by its lock and this machine's copy of its record, the run still
// writing, counts it once, by the place that the first daemon handed it, and
// stops it with its own stop, which gives the place back.
func TestARunOutlivesTheDaemonThatStartedIt(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	tb := d.file("b", "outlives its daemon", false, ticket.PriorityNormal)
	d.mode(tb.ID, "outlive")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.record, "standin"), []byte(self), 0o644); err != nil {
		t.Fatal(err)
	}
	// This machine's copy of the run's record, as the run keeps it from its
	// claim on.
	plantRecord(t, d.p, tb, leftRun, d.clock.Now(), nil)
	there := func(name string) bool {
		_, err := os.Lstat(filepath.Join(d.record, name))
		return err == nil
	}
	in := func(name string) string {
		raw, _ := os.ReadFile(filepath.Join(d.record, name))
		return string(raw)
	}

	first := exec.Command(self)
	first.Env = append(os.Environ(), roleVar+"=serve", rootVar+"="+d.p.Root, remoteVar+"="+d.remote, programVar+"="+d.program, recordVar+"="+d.record)
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = first.Wait(); close(exited) }()
	t.Cleanup(func() {
		_ = first.Process.Kill()
		<-exited
		if t.Failed() {
			t.Logf("the first daemon's log:\n%s", in("daemon.log"))
		}
	})
	d.await("the first daemon's first tick and its run's claim", func() bool {
		return there("daemon-ready") && in("claimed") != "" && said(in("daemon.log"), "ticket claimed", "run="+leftRun) == 1
	})
	pid, err := strconv.Atoi(in("claimed"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })

	if err := first.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-exited
	d.await("the run's writes after its daemon's death to fail with EPIPE", func() bool { return in("broken") != "" })
	if f, err := (kernelProcs{}).facts(pid); err != nil || f.Zombie || f.PGID != pid {
		t.Fatalf("the run after its daemon's death: %+v, %v", f, err)
	}

	d.start()
	cs := d.server.children.all()
	if len(cs) != 1 || cs[0].adopted == nil || cs[0].PID != pid || cs[0].Ticket != tb.ID || cs[0].RunID() != leftRun {
		t.Fatalf("the children of the daemon started next: %+v\n%s", cs, d.logged.String())
	}
	if said(d.logged.String(), "run adopted", "run="+leftRun, "pid="+strconv.Itoa(pid)) != 1 {
		t.Errorf("the adoption was not said once:\n%s", d.logged.String())
	}
	if held := placesHeld(t, d.p); len(held) != 1 || held[0].PID != pid || held[0].Ticket != tb.ID || d.server.counted(t) != 1 {
		t.Errorf("the adopted run is counted %d times; the places held: %+v", d.server.counted(t), held)
	}
	// Adopted, it is still going, and still writing to the pipes nobody reads.
	if err := os.Remove(filepath.Join(d.record, "broken")); err != nil {
		t.Fatal(err)
	}
	d.await("the adopted run to write again", func() bool { return in("broken") != "" })

	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
	// Its end is its lock freeing, which its exit does.
	if f, err := (kernelProcs{}).facts(pid); said(d.logged.String(), "adopted run ended", "run="+leftRun) != 1 || (err == nil && !f.Zombie) {
		t.Errorf("the adopted run after the stop: %+v, %v\n%s", f, err, d.logged.String())
	}
	if held := placesHeld(t, d.p); len(held) != 0 {
		t.Errorf("the places held once the adopted run has ended: %+v", held)
	}
}
