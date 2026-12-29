package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// The run lock's line, as a run writes it and a daemon reads it after a
// restart, and the probe that finds a lock held without taking it from its
// holder. A probe is another open of the file, which conflicts with the run's
// own as another process's would, since a flock belongs to the open file and
// not to the process.
//
// It runs alone: a program another test starts in the meantime holds a copy
// of every open file of the process from its fork to its exec, the lock's
// among them, and the probe just after the release would find it held.
func TestARunLocksLineIsReadByTheProbe(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	path := p.TicketLock("proj", "ex-1234567")
	if look := LookAtLock(path); look.State != LookFree || !look.NoFile {
		t.Fatalf("a lock that is not there: %+v", look)
	}
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12"
	take := func() (func(), error) { return acquireTicketLock(p, "proj", "ex-1234567", runID, false) }
	before := time.Now().Truncate(time.Second)
	release, err := take()
	if err != nil {
		t.Fatal(err)
	}
	look := LookAtLock(path)
	if look.State != LookHeld || look.Err != nil {
		t.Fatalf("a lock a run holds: %+v", look)
	}
	h, err := ParseLockLine(look.Line)
	if err != nil || h.RunID != runID || h.PID != os.Getpid() || h.Since.Before(before) || h.Since.After(time.Now()) {
		t.Errorf("the line %q read as %+v, %v", look.Line, h, err)
	}
	// The probe took nothing: the run still holds it.
	_, err = take()
	refusedUnder(t, "a second run after the probe", err, CodeTicketRunGoing, true, runID, "on this machine")
	release()
	if look := LookAtLock(path); look.State != LookFree || look.NoFile {
		t.Errorf("a lock its run let go of, its file left: %+v", look)
	}
	// Nor does a probe of a free lock keep it.
	again, err := take()
	if err != nil {
		t.Fatalf("a run after the probe of a free lock: %v", err)
	}
	again()

	// A link is never followed.
	link := p.RunLock("proj", "c", runID)
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if look := LookAtLock(link); look.State != LookNotKnown || look.Err == nil {
		t.Errorf("a link at a run lock was looked through: %+v", look)
	}
	folder := p.RunLock("proj", "d", runID)
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if look := LookAtLock(folder); look.State != LookNotKnown || look.Err == nil {
		t.Errorf("a folder at a run lock was looked at as a lock: %+v", look)
	}
}

// A run that finds one of its locks held, as for the instant of a daemon's
// probe after a restart, tries it again after a wait, twice, and takes it once
// it is free; one held through the tries refuses the run, naming the holder. A
// line that cannot be written refuses the run and lets go of the
// lock: a stale line would make the run look like another's. The refused run's
// own file goes with it, and a ticket's stays.
func TestARunTriesItsLockAgainAndWritesItsLineOrIsRefused(t *testing.T) {
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12"
	p := config.Paths{Root: t.TempDir()}
	for _, lock := range []struct {
		path, what string
		take       func() (func(), error)
		held       func(what string, err error)
	}{
		{p.TicketLock("proj", "ex-1234567"), "the lock of ticket ex-1234567",
			func() (func(), error) { return acquireTicketLock(p, "proj", "ex-1234567", runID, false) },
			func(what string, err error) {
				refusedUnder(t, what, err, CodeTicketRunGoing, true, "ticket ex-1234567", "on this machine")
			}},
		{p.TicketShadowLock("proj", "ex-1234567"), "the lock of the shadow of ticket ex-1234567",
			func() (func(), error) { return acquireTicketLock(p, "proj", "ex-1234567", runID, true) },
			func(what string, err error) {
				refusedUnder(t, what, err, CodeShadowRunning, true, "shadow of ticket ex-1234567", "on this machine")
			}},
		{p.RunLock("proj", "b", runID), "the lock of run " + runID,
			func() (func(), error) { return acquireRunLock(p, "proj", "b", runID) },
			func(what string, err error) {
				refusedUnder(t, what, err, CodeRunLockHeld, false, "run "+runID, "another process")
			}},
	} {
		triesItsLock(t, lock.path, lock.what, lock.held, lock.take)
		if own := lock.path == p.RunLock("proj", "b", runID); isFile(t, lock.path) == own {
			t.Errorf("%s, after a line that could not be written: its file there %v", lock.what, own)
		}
	}
}

func triesItsLock(t *testing.T, path, what string, held func(what string, err error), take func() (func(), error)) {
	t.Helper()
	waits, wait, write := 0, lockWait, writeLock
	defer func() { lockWait, writeLock = wait, write }()
	hold := func() *os.File {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
		return f
	}
	probe := hold()
	lockWait = func() { waits++; probe.Close() }
	release, err := take()
	if err != nil || waits != 1 {
		t.Fatalf("%s, held for an instant: %v, after %d waits", what, err, waits)
	}
	release()

	other := hold()
	defer other.Close()
	waits, lockWait = 0, func() { waits++ }
	_, err = take()
	if held(what+", held through the tries", err); waits != lockTries-1 {
		t.Errorf("%s, held through the tries: %v, after %d waits", what, err, waits)
	}
	other.Close()

	writeLock = func(*os.File, string) error { return syscall.ENOSPC }
	if _, err := take(); err == nil || !strings.Contains(err.Error(), "writing "+what) || !strings.Contains(err.Error(), "Nothing was claimed") {
		t.Errorf("%s, its line one that cannot be written: %v", what, err)
	}
	if look := LookAtLock(path); look.State != LookFree {
		t.Errorf("%s, after a line that could not be written: %+v", what, look)
	}
}

// Two setups on one repository at once never hold its checkout's lock
// together, the second waiting, told once whom it waits for, and going once
// the first lets go, which it may do twice; one held past the bound refuses
// the second, naming the run that holds it; another repository's lock is its
// own; and a stop ends the wait. That a run takes it from the base's fetch
// until its clone is made is TestARunHoldsItsRepositorysCheckoutUntilItsClone.
func TestTwoRunsOnOneRepositoryNeverMoveItsCheckoutAtOnce(t *testing.T) {
	const first, second = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e13"
	p := config.Paths{Root: t.TempDir()}
	wait, poll := checkoutWait, checkoutPoll
	t.Cleanup(func() { checkoutWait, checkoutPoll = wait, poll })
	checkoutWait, checkoutPoll = 20*time.Second, 20*time.Millisecond
	release, err := acquireCheckoutLock(t.Context(), p, "proj", "api", first, nil)
	if err != nil {
		t.Fatal(err)
	}
	var moving atomic.Bool
	moving.Store(true)
	var told []string
	took := make(chan error, 1)
	start := time.Now()
	go func() {
		again, err := acquireCheckoutLock(t.Context(), p, "proj", "api", second, func(who string) { told = append(told, who) })
		if err == nil {
			if moving.Load() {
				err = errors.New("the second setup took the lock while the first held it")
			}
			again()
		}
		took <- err
	}()
	time.Sleep(300 * time.Millisecond)
	moving.Store(false)
	release()
	release()
	if err := <-took; err != nil || time.Since(start) < 300*time.Millisecond || len(told) != 1 || !strings.Contains(told[0], "run "+first) {
		t.Errorf("the second setup: %v after %s, told %q", err, time.Since(start), told)
	}

	checkoutWait = 150 * time.Millisecond
	if release, err = acquireCheckoutLock(t.Context(), p, "proj", "api", first, nil); err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := acquireCheckoutLock(t.Context(), p, "proj", "api", second, nil); err == nil || !strings.Contains(err.Error(), "the daemon's checkout of repository api is being moved by another run on this machine (run "+first) || !strings.Contains(err.Error(), "past the 150ms this run waits") {
		t.Errorf("a lock held past the bound: %v", err)
	}
	other, err := acquireCheckoutLock(t.Context(), p, "proj", "web", second, nil)
	if err != nil {
		t.Errorf("another repository's checkout: %v", err)
	} else {
		other()
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if _, err := acquireCheckoutLock(stopped, p, "proj", "api", second, nil); err == nil || !strings.Contains(err.Error(), "the run stopped while it waited for it") {
		t.Errorf("a stop during the wait: %v", err)
	}
}

// saasy publish's hold of a checkout's lock writes a line that names it and
// no run, which a run refused past its wait names it by, saying how to go on;
// saasy publish refused past its wait for a run, or stopped in it, names
// itself as the one waiting and how it is run again, and never a run.
func TestACheckoutsLockNamesSaasyPublishAsItsHolderOrItsWaiter(t *testing.T) {
	const runID, publishID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e14"
	p := config.Paths{Root: t.TempDir()}
	wait, poll := checkoutWait, checkoutPoll
	t.Cleanup(func() { checkoutWait, checkoutPoll = wait, poll })
	checkoutWait, checkoutPoll = 150*time.Millisecond, 20*time.Millisecond
	release, err := CheckoutLock(t.Context(), p, "proj", "api", publishID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if look := LookAtLock(p.CheckoutLock("proj", "api")); look.Err != nil || !strings.HasPrefix(look.Line, "saasy publish "+publishID+", process ") {
		t.Errorf("the line saasy publish writes: %+v", look)
	}
	_, err = acquireCheckoutLock(t.Context(), p, "proj", "api", runID, nil)
	refusedUnder(t, "a run refused while saasy publish holds the lock", err, CodeRepositoryBusy, true, "repository api", "on this machine", "(saasy publish "+publishID, "150ms this run waits", "Start the run again")
	release()

	if release, err = acquireCheckoutLock(t.Context(), p, "proj", "api", runID, nil); err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = CheckoutLock(t.Context(), p, "proj", "api", publishID, nil)
	refusedUnder(t, "saasy publish refused while a run holds the lock", err, CodeRepositoryBusy, true, "repository api", "on this machine", "(run "+runID, "150ms saasy publish waits", "Run saasy publish again")
	if err != nil && strings.Contains(err.Error(), "this run") {
		t.Errorf("saasy publish refused is said as a run: %v", err)
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if _, err := CheckoutLock(stopped, p, "proj", "api", publishID, nil); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "saasy publish stopped") {
		t.Errorf("saasy publish stopped in its wait: %v", err)
	}
}

// A held lock whose line cannot be read is held all the same, and a refusal
// says why the line names nobody, as it says of an empty one that nothing was
// said yet.
func TestAHeldLockWhoseLineCannotBeReadSaysWhy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "held.lock")
	holds, _, err := takeLock(path, "the lock", lockRunA, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	defer holds.Close()
	unread, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unread.Close()
	look := tryLock(unread)
	if look.State != LookHeld || look.Err == nil || !strings.Contains(look.holder(), look.Err.Error()) {
		t.Errorf("a held lock's line that cannot be read: %+v, its holder %q", look, look.holder())
	}
	if who := (LockLook{State: LookHeld}).holder(); who == "" || strings.Contains(who, "read") {
		t.Errorf("a held lock's empty line: its holder %q", who)
	}
}

// A line that is not the one a run writes names no run; nor does one that
// names process 0 or 1, which a signal to a group would turn into every
// process.
func TestALockLineThatIsNotARunsIsRefused(t *testing.T) {
	t.Parallel()
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12"
	since := time.Date(2026, 10, 11, 9, 30, 0, 0, time.UTC)
	if h, err := ParseLockLine(LockLine(runID, 4242, since)); err != nil || h != (LockHolder{RunID: runID, PID: 4242, Since: since}) {
		t.Errorf("the line a run writes: %+v, %v", h, err)
	}
	for _, line := range []string{
		"",
		"run " + runID + ", process 4242\n",
		"run ex-1234567, process 4242, since 2026-10-11T09:30:00Z\n",
		"run " + runID + ", process 1, since 2026-10-11T09:30:00Z\n",
		"run " + runID + ", process 0, since 2026-10-11T09:30:00Z\n",
		"run " + runID + ", process -7, since 2026-10-11T09:30:00Z\n",
		"run " + runID + ", process 4242, since yesterday\n",
		"run " + runID + ", process 4242, since 2026-10-11T09:30:00Z\nrun " + runID + ", process 4243, since 2026-10-11T09:30:00Z\n",
	} {
		if h, err := ParseLockLine(line); err == nil {
			t.Errorf("%q read as %+v", line, h)
		}
	}
}
