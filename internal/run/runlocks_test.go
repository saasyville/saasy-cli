package run

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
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
// that is for what frees by itself where frees is set, and that names each of
// names.
func refusedUnder(t *testing.T, what string, err error, code cli.ErrorCode, frees bool, names ...string) {
	t.Helper()
	var values cli.ErrorValues
	if err != nil {
		values = cli.ValuesOf(err)
	}
	if values.Code != code || values.Hint == "" || freesItself(err) != frees {
		t.Errorf("%s: %v, want a refusal under %s with a hint, for what frees by itself: %v", what, err, code, frees)
		return
	}
	for _, name := range names {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("%s: the refusal does not name %q: %v", what, name, err)
		}
	}
}

// takeLock takes the lock at path with the line of run runID, as a run does.
func takeLock(path, what, runID string, again func(string) bool) (*os.File, string, error) {
	return takeLockLine(path, what, func() string { return LockLine(runID, os.Getpid(), time.Now()) }, runUnwritten, again)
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
	takeAway := func() {
		if err := os.Remove(path); err != nil {
			t.Errorf("taking the lock's file away: %v", err)
		}
	}
	writeLock = func(f *os.File, line string) error {
		if taken++; taken == 1 {
			takeAway()
		}
		return write(f, line)
	}
	release, err := acquireRunLock(p, "proj", "b", lockRunA)
	if err != nil || taken != 2 {
		t.Fatalf("a file taken away once: %v, taken %d times", err, taken)
	}
	if look := LookAtLock(path); look.State != locks.Held || !strings.Contains(look.Line, lockRunA) {
		t.Errorf("the lock the run holds: %+v", look)
	}
	release()
	taken = 0
	writeLock = func(f *os.File, line string) error { taken++; takeAway(); return write(f, line) }
	_, err = acquireRunLock(p, "proj", "b", lockRunA)
	refusedUnder(t, "a file taken away each time", err, CodeRunLockTakenAway, false)
	if taken != locks.Tries {
		t.Errorf("a file taken away each time was taken %d times, want %d", taken, locks.Tries)
	}
}

// A run is refused under a code of its own where another process holds its
// lock, where it cannot look whether its lock's file is still there, and where
// it cannot look at an older saasy's lock of its Builder; a daemon waits out
// the last two, which say nothing of the ticket.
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
	refusedUnder(t, "its lock's file out of sight", err, CodeRunLockUnreadable, true)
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

// lockCause is something that keeps a run from the use of one of its own locks,
// brought about at the lock's path right before the run takes it, and mended;
// and the code the run is refused under.
type lockCause struct {
	breaks, mends func(path string) error
	code          cli.ErrorCode
}

// lockCauses are the four, two of which put a stand-in in writeLock's place:
// who takes one puts writeLock back.
func lockCauses() map[string]lockCause {
	write := writeLock
	return map[string]lockCause{
		// A link to nothing: the folder is not there, and cannot be made.
		"the folder that cannot be made": {
			func(path string) error {
				dir := filepath.Dir(path)
				err := os.Rename(dir, dir+".away")
				if errors.Is(err, os.ErrNotExist) {
					err = os.MkdirAll(filepath.Dir(dir), 0o755)
				}
				return errors.Join(err, os.Symlink(filepath.Join(filepath.Dir(dir), "nowhere"), dir))
			},
			func(path string) error {
				dir := filepath.Dir(path)
				err := os.Remove(dir)
				if away := os.Rename(dir+".away", dir); !errors.Is(away, os.ErrNotExist) {
					err = errors.Join(err, away)
				}
				return err
			}, CodeRunLockUnusable},
		"the file that cannot be opened": {
			func(path string) error {
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				return os.MkdirAll(path, 0o755)
			}, os.Remove, CodeRunLockUnusable},
		"the line that cannot be written": {
			func(string) error {
				writeLock = func(*os.File, string) error { return errors.New("no room") }
				return nil
			},
			func(string) error { return nil }, CodeRunLockUnusable},
		"the file that cannot be looked at again": {
			func(path string) error {
				dir := filepath.Dir(path)
				writeLock = func(f *os.File, line string) error {
					return errors.Join(write(f, line), os.Rename(dir, dir+".away"), os.WriteFile(dir, nil, 0o600))
				}
				return nil
			},
			func(path string) error {
				dir := filepath.Dir(path)
				return errors.Join(os.Remove(dir), os.Rename(dir+".away", dir))
			}, CodeRunLockUnreadable},
	}
}

// A run that cannot make the folder of one of its two locks, open its file,
// write its line, or look whether the file is still there is refused for what
// says nothing of its ticket, so that a daemon holds nothing for it; the lock
// is free after it, and the run takes it once the cause is mended.
func TestARunThatCannotUseOneOfItsOwnLocksIsRefusedForWhatFreesItself(t *testing.T) {
	write := writeLock
	t.Cleanup(func() { writeLock = write })
	for lock, form := range map[string]struct {
		path func(p config.Paths) string
		take func(p config.Paths) (func(), error)
	}{
		"its ticket's lock": {func(p config.Paths) string { return p.TicketLock("proj", "ex-1234567") },
			func(p config.Paths) (func(), error) {
				return acquireTicketLock(p, "proj", "ex-1234567", lockRunA, false)
			}},
		"its shadow's lock": {func(p config.Paths) string { return p.TicketShadowLock("proj", "ex-1234567") },
			func(p config.Paths) (func(), error) {
				return acquireTicketLock(p, "proj", "ex-1234567", lockRunA, true)
			}},
		"its own lock": {func(p config.Paths) string { return p.RunLock("proj", "b", lockRunA) },
			func(p config.Paths) (func(), error) { return acquireRunLock(p, "proj", "b", lockRunA) }},
	} {
		for cause, row := range lockCauses() {
			p, name := config.Paths{Root: t.TempDir()}, lock+", "+cause
			if err := row.breaks(form.path(p)); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			release, err := form.take(p)
			writeLock = write
			if err == nil {
				release()
			}
			refusedUnder(t, name, err, row.code, true)
			if err := row.mends(form.path(p)); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if look := LookAtLock(form.path(p)); look.State != locks.Free {
				t.Errorf("%s: the refused run left the lock %+v", name, look)
			}
			if release, err = form.take(p); err != nil {
				t.Errorf("%s, mended: %v", name, err)
			} else {
				release()
			}
		}
	}
}

// A lock's file that saasy can read and not write is another thing to mend than
// one it can do neither with, and each is told apart in the refusal's hint.
func TestALocksFileThatCanBeReadAndNotWrittenHasAHintOfItsOwn(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a file whatever its mode")
	}
	for mode, want := range map[os.FileMode]string{0o400: mendTheWrite, 0: mendTheFile} {
		p := config.Paths{Root: t.TempDir()}
		path := p.TicketLock("proj", "ex-1234567")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, mode); err != nil {
			t.Fatal(err)
		}
		_, err := acquireTicketLock(p, "proj", "ex-1234567", lockRunA, false)
		refusedUnder(t, "a lock's file of mode "+mode.String(), err, CodeRunLockUnusable, true)
		if err != nil && cli.ValuesOf(err).Hint != want {
			t.Errorf("a lock's file of mode %s: the hint is %q, want %q", mode, cli.ValuesOf(err).Hint, want)
		}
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
	_, err = acquireTicketLock(p, "proj", "ex-1234567", "run-two", false)
	refusedUnder(t, "a second run of the same ticket", err, CodeTicketRunGoing, true, "ex-1234567", "run-one", strconv.Itoa(os.Getpid()), "on this machine")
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
// nothing of it, and where either lock cannot be looked at the run is neither
// one that goes nor one that has ended.
func TestWhetherARunGoesIsToldByItsOwnLock(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	goes := func(what string, want bool) {
		t.Helper()
		if look := RunGoes(p, "proj", "b", lockRunA); look.State != locks.Held && look.State != locks.Free || (look.State == locks.Held) != want || look.Err != nil {
			t.Errorf("%s: %+v; want it to go: %v", what, look, want)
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
	notKnown := func(what string) {
		t.Helper()
		if look := RunGoes(p, "proj", "b", lockRunA); look.State != locks.NotKnown || look.Err == nil {
			t.Errorf("%s: %+v", what, look)
		}
		// The sweep keeps the clone of a run that it is given an error for.
		if goes, err := (&Driver{Paths: p, Project: "proj"}).goes("b")(lockRunA); err == nil {
			t.Errorf("%s: the sweep is told that the run goes: %v", what, goes)
		}
	}
	if err := os.Mkdir(p.RunLock("proj", "b", lockRunA), 0o755); err != nil {
		t.Fatal(err)
	}
	notKnown("a lock that cannot be looked at")
	if err := os.Remove(p.RunLock("proj", "b", lockRunA)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(p.BuilderLock("proj", "b")), os.Mkdir(p.BuilderLock("proj", "b"), 0o755)); err != nil {
		t.Fatal(err)
	}
	notKnown("an older saasy's lock that cannot be looked at")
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
