package run

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// How a run's two locks are taken, looked at, and removed, and each refusal
// they and the pauses give.

const lockRunA, lockRunB = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e31", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e32"

// holdBuilderLock holds the Builder's lock, as run runID of an older saasy
// does, until the test ends or the release is called.
func holdBuilderLock(t *testing.T, p config.Paths, builder, runID string) (release func()) {
	t.Helper()
	f, _, err := takeLock(p.BuilderLock("proj", builder), "the lock", runID, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return func() { _ = f.Close() }
}

// refusedUnder checks that err is a refusal under code that says what to do,
// and one for what frees by itself where frees is set.
func refusedUnder(t *testing.T, what string, err error, code cli.ErrorCode, frees bool) {
	t.Helper()
	var coded *cli.CodedError
	if !errors.As(err, &coded) || coded.Code != code || coded.Hint == "" || freesItself(err) != frees {
		t.Errorf("%s: %v, want a refusal under %s with a hint, for what frees by itself: %v", what, err, code, frees)
	}
}

func isFile(t *testing.T, path string) bool {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil && info.Mode().IsRegular()
}

// A run's own lock file is there while the run goes and gone once it has
// ended; its ticket's stays, free. Two runs of one Builder hold a lock each.
func TestARunsOwnLockFileGoesWithItAndItsTicketsStays(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	ticketGone, err := acquireTicketLock(p, "proj", "ex-1234567", lockRunA, false)
	if err != nil {
		t.Fatal(err)
	}
	first, err := acquireRunLock(p, "proj", "b", lockRunA)
	if err != nil {
		t.Fatal(err)
	}
	second, err := acquireRunLock(p, "proj", "b", lockRunB)
	if err != nil {
		t.Fatalf("a second run of the Builder: %v", err)
	}
	defer second()
	if !isFile(t, p.RunLock("proj", "b", lockRunA)) || !isFile(t, p.RunLock("proj", "b", lockRunB)) {
		t.Error("a run that goes has no lock file of its own")
	}
	first()
	ticketGone()
	if isFile(t, p.RunLock("proj", "b", lockRunA)) || !isFile(t, p.RunLock("proj", "b", lockRunB)) || !isFile(t, p.TicketLock("proj", "ex-1234567")) {
		t.Error("after the first run's end: its own lock file stands, or the other run's or its ticket's is gone")
	}
}

// The lock file that a killed run left is removed once it is free, and never
// while it is held.
func TestAKilledRunsLockFileIsRemovedOnceItIsFree(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	path := p.RunLock("proj", "b", lockRunA)
	if err := ClearRunLock(path); err != nil {
		t.Errorf("no file: %v", err)
	}
	f, _, err := takeLock(path, "the lock", lockRunA, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if err := ClearRunLock(path); err != nil || !isFile(t, path) {
		t.Errorf("a held lock's file: %v, there %v", err, isFile(t, path))
	}
	f.Close()
	if err := ClearRunLock(path); err != nil || isFile(t, path) {
		t.Errorf("a free lock's file: %v, there %v", err, isFile(t, path))
	}
}

// A run whose lock file is removed as it takes the lock, by a daemon that took
// the new file for a killed run's, takes it again and holds one that others
// find; one that never keeps its file is refused.
func TestARunNeverHoldsALockFileThatWasTakenAway(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	path, write := p.RunLock("proj", "b", lockRunA), writeLock
	t.Cleanup(func() { writeLock = write })
	taken := 0
	writeLock = func(f *os.File, line string) error {
		if taken++; taken == 1 {
			_ = os.Remove(path)
		}
		return write(f, line)
	}
	release, err := acquireRunLock(p, "proj", "b", lockRunA)
	if err != nil || taken != 2 {
		t.Fatalf("a file taken away once: %v, taken %d times", err, taken)
	}
	if held, line, err := ProbeLock(path); !held || err != nil || !strings.Contains(line, lockRunA) {
		t.Errorf("the lock the run holds: held %v, %q, %v", held, line, err)
	}
	release()
	taken = 0
	writeLock = func(f *os.File, line string) error { taken++; _ = os.Remove(path); return write(f, line) }
	_, err = acquireRunLock(p, "proj", "b", lockRunA)
	refusedUnder(t, "a file taken away each time", err, CodeRunLockTakenAway, false)
	if taken != lockTries {
		t.Errorf("a file taken away each time was taken %d times, want %d", taken, lockTries)
	}
}

// A run is refused under a code of its own where another process holds its
// lock, where it cannot look whether its lock's file is still there, and where
// it cannot look at an older saasy's lock of its Builder, which alone a daemon
// waits out, since only there may another run be going.
func TestARunWhoseOwnLockIsNotSureIsRefusedUnderItsOwnCode(t *testing.T) {
	p, write := config.Paths{Root: t.TempDir()}, writeLock
	t.Cleanup(func() { writeLock = write })
	path := p.RunLock("proj", "b", lockRunA)
	f, _, err := takeLock(path, "the lock", lockRunB, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	_, err = acquireRunLock(p, "proj", "b", lockRunA)
	refusedUnder(t, "its lock held by another process", err, CodeRunLockHeld, false)
	if f.Close(); !isFile(t, path) {
		t.Error("the refused run removed the file of the lock another process holds")
	}

	locks := p.Locks("proj")
	writeLock = func(f *os.File, line string) error {
		return errors.Join(write(f, line), os.Rename(locks, locks+".away"), os.WriteFile(locks, nil, 0o600))
	}
	_, err = acquireRunLock(p, "proj", "b", lockRunA)
	refusedUnder(t, "its lock's file out of sight", err, CodeRunLockUnreadable, false)
	writeLock = write

	p = config.Paths{Root: t.TempDir()}
	if err := os.MkdirAll(p.BuilderLock("proj", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = acquireRunLock(p, "proj", "b", lockRunA)
	refusedUnder(t, "an older saasy's lock that cannot be looked at", err, CodeOlderSaasyLockUnreadable, true)
	if isFile(t, p.RunLock("proj", "b", lockRunA)) {
		t.Error("the run refused for an older saasy's lock left a lock file")
	}
}

// The line of a run's own lock is believed only where it names the run that
// its file is named for; an older saasy's lock, whose file names no run, is
// its line's.
func TestALocksLineIsHeldToItsFilesName(t *testing.T) {
	t.Parallel()
	line := LockLine(lockRunA, 4242, time.Now())
	for _, row := range []struct {
		named, line string
		believed    bool
	}{{lockRunA, line, true}, {"", line, true}, {lockRunB, line, false}, {lockRunA, "", false}} {
		if h, err := (RunLock{Builder: "b", RunID: row.named}).Holder(row.line); (err == nil) != row.believed || row.believed && h.RunID != lockRunA {
			t.Errorf("the line %q in the lock of run %q: %+v, %v", row.line, row.named, h, err)
		}
	}
}

// One run of a ticket at a time on a machine; another ticket's run, and the
// ticket's own shadow, are not held.
func TestASecondRunOfATicketIsRefusedWhileTheFirstGoes(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	release, err := acquireTicketLock(p, "proj", "ex-1234567", "run-one", false)
	if err != nil {
		t.Fatalf("the first run: %v", err)
	}
	if _, err := acquireTicketLock(p, "proj", "ex-1234567", "run-two", false); err == nil || !strings.Contains(err.Error(), "a run of ticket ex-1234567 is going on this machine already (run run-one, process") {
		t.Errorf("a second run of the same ticket: %v", err)
	}
	for name, row := range map[string]struct {
		id     string
		shadow bool
	}{"a run of another ticket": {"ex-7654321", false}, "a run of the ticket's shadow": {"ex-1234567", true}} {
		if other, err := acquireTicketLock(p, "proj", row.id, "run-three", row.shadow); err != nil {
			t.Errorf("%s: %v", name, err)
		} else {
			other()
		}
	}
	release()
	again, err := acquireTicketLock(p, "proj", "ex-1234567", "run-four", false)
	if err != nil {
		t.Fatalf("a run after the first ended: %v", err)
	}
	again()
}

// While a run that an older saasy started goes, which holds its Builder's lock
// alone, a run of that Builder is refused, exit 75, and one of another Builder
// is not; the older lock's file is never removed.
func TestARunIsRefusedWhileAnOlderSaasysRunOfItsBuilderGoes(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	older := holdBuilderLock(t, p, "b", lockRunA)
	_, err := acquireRunLock(p, "proj", "b", lockRunB)
	refusedUnder(t, "a run of the same Builder", err, CodeOlderSaasyRunGoing, true)
	if err != nil && !strings.Contains(err.Error(), "run "+lockRunA+", process ") {
		t.Errorf("the refusal does not name the older run: %v", err)
	}
	if isFile(t, p.RunLock("proj", "b", lockRunB)) {
		t.Error("the refused run left a lock file")
	}
	other, err := acquireRunLock(p, "proj", "c", lockRunB)
	if err != nil {
		t.Fatalf("a run of another Builder: %v", err)
	}
	other()
	older()
	after, err := acquireRunLock(p, "proj", "b", lockRunB)
	if err != nil {
		t.Fatalf("a run after the older one ended: %v", err)
	}
	after()
	if !isFile(t, p.BuilderLock("proj", "b")) {
		t.Error("the older lock's file was removed, which another older run may be opening")
	}
}

// A run goes while its own lock is held, or an older saasy's lock of its
// Builder under its line or one that names no run; another run's lock says
// nothing of it, and a lock that cannot be looked at is an error, never a run
// that has ended.
func TestWhetherARunGoesIsToldByItsOwnLock(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	goes := func(what string, want bool) {
		t.Helper()
		if got, err := RunGoes(p, "proj", "b", lockRunA); got != want || err != nil {
			t.Errorf("%s: goes %v, %v; want %v", what, got, err, want)
		}
	}
	goes("no lock", false)
	other, err := acquireRunLock(p, "proj", "b", lockRunB)
	if err != nil {
		t.Fatal(err)
	}
	goes("another run of its Builder", false)
	own, err := acquireRunLock(p, "proj", "b", lockRunA)
	if err != nil {
		t.Fatal(err)
	}
	goes("its own lock held", true)
	own()
	other()
	older := holdBuilderLock(t, p, "b", lockRunB)
	goes("an older saasy's run of its Builder", false)
	older()
	older = holdBuilderLock(t, p, "b", lockRunA)
	goes("its own, that an older saasy started", true)
	older()
	older = holdBuilderLock(t, p, "b", "nothing-that-names-a-run")
	goes("an older saasy's lock that names no run", true)
	older()
	if err := os.Mkdir(p.RunLock("proj", "b", lockRunA), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := RunGoes(p, "proj", "b", lockRunA); err == nil {
		t.Errorf("a lock that cannot be looked at: goes %v and no error", got)
	}
}

// The run locks are listed with their Builders and their runs, an older
// saasy's with its Builder alone; tickets' and checkouts' locks, a folder, and
// a link are none.
func TestTheRunLocksOfAProjectAreListedByBuilderAndRun(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	if locks, err := RunLocks(p, "proj"); err != nil || len(locks) != 0 {
		t.Errorf("no folder: %+v, %v", locks, err)
	}
	files := []string{p.RunLock("proj", "b", lockRunA), p.RunLock("proj", "b", lockRunB), p.BuilderLock("proj", "b"),
		p.TicketLock("proj", "ex-1234567"), p.TicketShadowLock("proj", "ex-1234567"), p.CheckoutLock("proj", "api"), filepath.Join(p.Locks("proj"), "notes.txt")}
	for _, path := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(p.RunLock("proj", "c", lockRunA), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(files[0], p.RunLock("proj", "d", lockRunA)); err != nil {
		t.Fatal(err)
	}
	locks, err := RunLocks(p, "proj")
	want := []RunLock{{"b", lockRunA, files[0]}, {"b", lockRunB, files[1]}, {"b", "", files[2]}}
	if err != nil || !slices.Equal(locks, want) {
		t.Errorf("listed %+v, %v; want %+v", locks, err, want)
	}
}

// A pause that cannot be looked for refuses the runs that the pause would, a
// Builder's any run and the project's one that a daemon started, so that no
// ticket is held for it, but under a code of its own: nothing is paused.
func TestAPauseThatCannotBeLookedForRefusesARunUnderItsOwnCode(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	d := &Driver{Paths: p, Project: "proj", Service: &ticket.Service{}}
	file := filepath.Join(p.Root, "a file")
	d.Service.Store.Dir = filepath.Join(file, "records")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.unpaused("api"); err != nil {
		t.Errorf("a run by hand, the project's pause out of reach: %v", err)
	}
	d.Unattended = true
	refusedUnder(t, "a daemon's run, the project's pause out of reach", d.unpaused("api"), CodePauseUnreadable, true)
	d.Unattended = false
	if err := os.MkdirAll(p.Project("proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Paused("proj"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	refusedUnder(t, "a run by hand, its Builder's pause out of reach", d.unpaused("api"), CodePauseUnreadable, true)
}

// A run refused for its ticket's other run says by its code which goes, a real
// run or the ticket's shadow.
func TestARunRefusedForItsTicketsOtherRunSaysWhichGoes(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	for shadow, code := range map[bool]cli.ErrorCode{false: CodeTicketRunGoing, true: CodeShadowRunning} {
		release, err := acquireTicketLock(p, "proj", "ex-1234567", lockRunA, shadow)
		if err != nil {
			t.Fatal(err)
		}
		_, err = acquireTicketLock(p, "proj", "ex-1234567", lockRunB, shadow)
		refusedUnder(t, "a second run of the ticket", err, code, true)
		release()
	}
}
