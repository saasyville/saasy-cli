package run

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// These tests run alone: each looks at the lock just after it was let go, when
// a program that another test starts may hold a copy of the open file for a
// moment, or replaces how the lock is waited for or written.

func TestAFailedReadOfTheHolderPreservesTheLockState(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	release := heldLock(t, p, anotherCall().line())
	for _, want := range []FailToPassLockState{LockHeldUnnamed, LockFree} {
		f, err := os.OpenFile(p.FailToPassLock(), os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		got := probeWorkLock(f)
		f.Close()
		if got.State != want || got.Holder != nil || !errors.Is(got.Err, syscall.EBADF) {
			t.Errorf("failed read gave %+v, want %q and a read error", got, want)
		}
		release()
	}
}

// heldLock holds the machine's lock at p as another process would, its file
// holding text, until close.
func heldLock(t *testing.T, p config.Paths, text string) (close func()) {
	t.Helper()
	f, err := os.OpenFile(p.FailToPassLock(), os.O_CREATE|os.O_RDWR, 0o600)
	if err == nil {
		err = errors.Join(writeLock(f, text), syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return func() { f.Close() }
}

// anotherCall is what a check of another project says of itself, by this
// test's own process, which is there.
func anotherCall() FailToPassHolder {
	at := time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)
	return FailToPassHolder{Project: "other", Work: WorkCheck, Ticket: "ex-0000009", Process: os.Getpid(), Since: at, Until: at.Add(time.Hour)}
}

// A call holds the machine's lock from its look until it returns, and the file
// says whose it is, what it does, on which ticket, and until when at the
// latest: first the look, and then the piece of work. Once let go, the lock
// still names its last holder.
func TestACallHoldsTheMachinesLockAndSaysWhatItDoes(t *testing.T) {
	m := working(t)
	m.merge(1, 10, nil)
	m.merge(2, 20, nil)
	m.merge(3, 30, nil)
	m.f.bound = func(int, time.Duration) time.Duration { return time.Hour }
	since := m.at(2, 3)
	var said []FailToPassLock
	look := func() { said = append(said, ReadFailToPassLock(m.f.Paths)) }
	m.f.lookOnBase = func(_ context.Context, _ gate.Repo, c vcs.Collected) (gate.BaseLook, error) {
		if c.Branch.Ticket == nightTicket(2) {
			look()
		}
		return m.look, nil
	}
	m.onTip = func(context.Context, gate.Spec) (gate.MachineReport, error) {
		look()
		return machineReported(gate.MachinePassed, gate.BasePassed, ""), nil
	}
	m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
		look()
		return baseReported(string(gate.BaseFailed), ""), nil
	}
	holder := func(work FailToPassWork, ticket string, until time.Duration) *FailToPassHolder {
		return &FailToPassHolder{Project: "proj", Work: work, Ticket: ticket, Process: os.Getpid(), Since: since, Until: since.Add(until)}
	}
	looks := holder(WorkLook, "", 15*time.Minute)
	for _, c := range []struct {
		did  FailToPassDid
		last *FailToPassHolder
	}{
		// A machine test may make two tests, each inside its ticket's bound.
		{DidMachineTest, holder(WorkMachineTest, nightTicket(3), 15*time.Minute+2*time.Hour)},
		{DidCheck, holder(WorkCheck, nightTicket(1), 15*time.Minute+time.Hour)},
	} {
		said = nil
		if got := m.work(t.Context(), 1); got.Did != c.did {
			t.Fatalf("the call did %+v, want %q", got, c.did)
		}
		want := []FailToPassLock{{State: LockHeld, Holder: looks}, {State: LockHeld, Holder: c.last}}
		if !reflect.DeepEqual(said, want) {
			t.Errorf("through %s the lock answers %+v, want %+v", c.did, said, want)
		}
		if got := ReadFailToPassLock(m.f.Paths); got.State != LockFree || !reflect.DeepEqual(got.Holder, c.last) {
			t.Errorf("after %s the lock answers %+v", c.did, got)
		}
	}
	raw, err := os.ReadFile(m.f.Paths.FailToPassLock())
	var keys map[string]any
	if err != nil || json.Unmarshal(raw, &keys) != nil || len(keys) != 6 {
		t.Errorf("the lock's file holds %q, %v", raw, err)
	}
}

func TestASecondMachineTryChangesOnlyTheLocksTicketAndKeepsTheFirstFailure(t *testing.T) {
	m := working(t)
	m.merge(1, 10, nil)
	m.merge(2, 20, nil)
	m.f.lookOnBase = func(_ context.Context, _ gate.Repo, c vcs.Collected) (gate.BaseLook, error) {
		if c.Branch.Ticket == nightTicket(2) {
			return gate.BaseLook{Commands: 2}, nil
		}
		return m.look, nil
	}
	m.f.bound = func(commands int, _ time.Duration) time.Duration { return time.Duration(commands) * time.Hour }
	start := m.at(1, 23)
	m.onTip = func(_ context.Context, spec gate.Spec) (gate.MachineReport, error) {
		lock := ReadFailToPassLock(m.f.Paths)
		h := lock.Holder
		if lock.State != LockHeld || h == nil || h.Ticket != spec.Collected.Branch.Ticket ||
			h.Work != WorkMachineTest || h.Since != start || h.Until != start.Add(3*time.Hour+15*time.Minute) {
			t.Errorf("on %s the lock names %+v", spec.Collected.Branch.Ticket, h)
		}
		if len(m.specs) == 1 {
			m.at(2, 1)
			return machineReported(gate.MachineFailed, gate.BaseFailed, ""), nil
		}
		panic(processGone{})
	}
	m.untilKilled(1)
	m.did(m.work(t.Context(), 1), DidSettle, "", "")
	g := m.told()
	m.did(m.work(t.Context(), 1), DidAll, "", "")
	if len(g) != 1 || len(g[0].Pending) != 2 || g[0].Pending[0].Ticket != nightTicket(2) ||
		!slices.Equal(g[0].Pending[0].Commands, []FailToPassCommand{{Line: "make test", End: gate.BaseFailed}}) ||
		g[0].Pending[1].Ticket != nightTicket(1) || !g[0].Pending[1].Cut {
		t.Fatalf("after the second try was killed got %+v", g)
	}
	body := g[0].MachineNote(nil).Body
	for _, fact := range []string{nightTicket(2), "make test", "failed", nightTicket(1), "process ended"} {
		if !strings.Contains(body, fact) {
			t.Errorf("note lacks %q in %s", fact, body)
		}
	}
}

// A call that finds the lock held, by whatever project, tries it three times
// in all, writes nothing but the files of the CI lanes, which it has given back
// once it returns, and names the holder. One held for the instant of a look is
// taken at the next try.
func TestACallThatFindsTheLockHeldWritesNothingAndNamesTheHolder(t *testing.T) {
	waits, wait := 0, lockWait
	t.Cleanup(func() { lockWait = wait })
	lockWait = func() { waits++ }
	other := anotherCall()
	for name, c := range map[string]struct {
		text string
		want *FailToPassHolder
	}{
		"named": {other.line(), &other}, "not named yet": {"", nil},
	} {
		m := working(t)
		m.merge(1, 10, nil)
		m.merge(2, 20, headAt("e"))
		release := heldLock(t, m.f.Paths, c.text)
		unlaned := func() []string {
			folder := m.f.Paths.CILanes()
			return slices.DeleteFunc(m.tree(), func(path string) bool {
				return path == m.f.Paths.RunPlaces() || path == folder || strings.HasPrefix(path, folder+string(filepath.Separator))
			})
		}
		before := unlaned()
		waits = 0
		if got := m.work(t.Context(), 1); got.Did != DidWait || !reflect.DeepEqual(got.Holder, c.want) || waits != 2 {
			t.Errorf("%s: the call did %+v after %d waits, want it to name %+v after 2", name, got, waits, c.want)
		}
		raw, err := os.ReadFile(m.f.Paths.FailToPassLock())
		if after := unlaned(); !slices.Equal(before, after) || err != nil || string(raw) != c.text {
			t.Errorf("%s: the call wrote something: %d paths, then %d, and the lock's file holds %q, %v", name, len(before), len(after), raw, err)
		}
		if !laneFree(t, m.f.Paths) {
			t.Errorf("%s: the call kept the CI lanes", name)
		}
		waits, lockWait = 0, func() { waits++; release() }
		if got := m.work(t.Context(), 1); got.Did != DidMachineTest || waits != 1 {
			t.Errorf("%s: with the lock let go the call did %+v after %d waits", name, got, waits)
		}
		lockWait = func() { waits++ }
	}
}

// While another holds the lock nothing is marked as told. Once it is free the
// mark is made, and the lock's file still names the last call.
func TestAMarkOfWhatWasToldWaitsForTheLockAndLeavesItsText(t *testing.T) {
	waits, wait := 0, lockWait
	t.Cleanup(func() { lockWait = wait })
	lockWait = func() { waits++ }
	m := working(t)
	v := aVerdict()
	if err := v.write(m.f.Paths, "proj"); err != nil {
		t.Fatal(err)
	}
	text := anotherCall().line()
	release := heldLock(t, m.f.Paths, text)
	before := m.tree()
	got, err := MarkFailToPassTold(m.f.Paths, "proj", FailToPassTold{Verdict: v})
	if got != ToldLockHeld || err != nil || waits != 2 || !slices.Equal(before, m.tree()) {
		t.Errorf("with the lock held the mark came to %q, %v, after %d waits", got, err, waits)
	}
	if kept, err := ReadFailToPassVerdict(m.f.Paths, "proj", v.Ticket); err != nil || !kept.CommentedAt.IsZero() {
		t.Errorf("with the lock held the verdict holds %+v, %v", kept, err)
	}
	release()
	if got, err = MarkFailToPassTold(m.f.Paths, "proj", FailToPassTold{Verdict: v}); got != ToldMarked || err != nil {
		t.Errorf("with the lock free the mark came to %q, %v", got, err)
	}
	if raw, err := os.ReadFile(m.f.Paths.FailToPassLock()); err != nil || string(raw) != text {
		t.Errorf("after the mark the lock's file holds %q, %v", raw, err)
	}
	if got := ReadFailToPassLock(m.f.Paths); got.State != LockFree {
		t.Errorf("after the mark the lock answers %+v", got)
	}
}

// A lock that is a link is not taken, nor what it leads to written; and a file
// that cannot be written lets the call do nothing, whenever it is written.
func TestALockThatCannotBeTakenOrWrittenHindersTheCall(t *testing.T) {
	hindered := func(m *merged) {
		t.Helper()
		if got := m.work(t.Context(), 1); got.Did != DidNothing || got.Why != HinderedLock || got.Reason == "" || len(m.specs) != 0 {
			t.Errorf("the call did %+v, and ran %d", got, len(m.specs))
		}
	}
	m := working(t)
	m.merge(1, 10, nil)
	target := m.f.Paths.FailToPassLock() + ".elsewhere"
	m.plant(target, "a person's own")
	if err := os.Symlink(target, m.f.Paths.FailToPassLock()); err != nil {
		t.Fatal(err)
	}
	hindered(m)
	if raw, err := os.ReadFile(target); err != nil || string(raw) != "a person's own" {
		t.Errorf("through the link the call wrote %q, %v", raw, err)
	}

	write := writeLock
	t.Cleanup(func() { writeLock = write })
	for writes := range 2 {
		m := working(t)
		m.merge(1, 10, nil)
		left := writes
		writeLock = func(f *os.File, line string) error {
			if left == 0 {
				return syscall.ENOSPC
			}
			left--
			return write(f, line)
		}
		hindered(m)
		if n, err := ReadFailToPassNights(m.f.Paths, "proj"); err != nil || n != nil && n.Working != nil {
			t.Errorf("with the lock's file not written the nights hold %+v, %v", n, err)
		}
	}
}

// A stop that comes once the lock says that a machine test is about to begin,
// and before the test is marked, is a plain stop: no mark is left, which the
// next call would take for a test cut short.
func TestAStopBetweenTheLocksLineAndAMachineTestsFirstMarkLeavesNoMark(t *testing.T) {
	m := working(t)
	m.merge(1, 10, nil)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	write := writeLock
	t.Cleanup(func() { writeLock = write })
	writeLock = func(f *os.File, line string) error {
		err := write(f, line)
		if strings.Contains(line, string(WorkMachineTest)) {
			stop()
		}
		return err
	}
	m.did(m.work(ctx, 1), DidStop, "", "")
	if n := m.nights(); ctx.Err() == nil || n.Working != nil || len(n.Groups) != 0 || len(m.specs) != 0 {
		t.Errorf("stopped %v, the nights hold %+v, and %d commands ran", ctx.Err(), n, len(m.specs))
	}
	m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
}

// The lock's file is written in place: a new file at its path would be a
// second lock.
func TestTheLocksFileIsTheSameOneThroughEveryCall(t *testing.T) {
	m := working(t)
	m.merge(1, 10, nil)
	m.plant(m.f.Paths.FailToPassLock(), strings.Repeat("x", 2000))
	before, err := os.Stat(m.f.Paths.FailToPassLock())
	if err != nil {
		t.Fatal(err)
	}
	m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
	after, err := os.Stat(m.f.Paths.FailToPassLock())
	if err != nil || !os.SameFile(before, after) {
		t.Errorf("the lock's file was replaced: %v", err)
	}
	if got := ReadFailToPassLock(m.f.Paths); got.State != LockFree || got.Holder == nil {
		t.Errorf("over a longer text the lock answers %+v", got)
	}
}

// A look at the lock answers by a value whatever is at its path, and takes
// nothing: neither from a call, nor from another look at the same time.
func TestALookAtTheLockAnswersWhateverIsThere(t *testing.T) {
	other := anotherCall()
	gone := other
	ended := exec.Command(os.Args[0], "-test.run=^$")
	if err := ended.Run(); err != nil {
		t.Fatal(err)
	}
	gone.Process = ended.Process.Pid
	changed := func(change func(h *FailToPassHolder)) string {
		h := other
		change(&h)
		return h.line()
	}
	free := func(text string) func(p config.Paths) {
		return func(p config.Paths) { heldLock(t, p, text)() }
	}
	held := func(text string) func(p config.Paths) {
		return func(p config.Paths) { heldLock(t, p, text) }
	}
	for name, c := range map[string]struct {
		setup func(p config.Paths)
		want  FailToPassLockState
		says  *FailToPassHolder
	}{
		"no file":                       {func(config.Paths) {}, LockFree, nil},
		"free, with its last holder":    {free(other.line()), LockFree, &other},
		"free, its last holder gone":    {free(gone.line()), LockFree, &gone},
		"free, with no text":            {free(""), LockFree, nil},
		"free, with a text of its own":  {free("a person's own"), LockFree, nil},
		"held":                          {held(other.line()), LockHeld, &other},
		"held, and a key not known":     {held(strings.Replace(other.line(), "{", `{"more":1,`, 1)), LockHeld, &other},
		"held, with no text yet":        {held(""), LockHeldUnnamed, nil},
		"held, with the last one's yet": {held(gone.line()), LockHeldUnnamed, nil},
		"held, its text cut short":      {held(other.line()[:40]), LockHeldUnnamed, nil},
		"held, by no project":           {held(changed(func(h *FailToPassHolder) { h.Project = "" })), LockHeldUnnamed, nil},
		"held, by work not known":       {held(changed(func(h *FailToPassHolder) { h.Work = "sleep" })), LockHeldUnnamed, nil},
		"held, by a check of no ticket": {held(changed(func(h *FailToPassHolder) { h.Ticket = "" })), LockHeldUnnamed, nil},
		"held, by a look of a ticket":   {held(changed(func(h *FailToPassHolder) { h.Work = WorkLook })), LockHeldUnnamed, nil},
		"held, by every process":        {held(changed(func(h *FailToPassHolder) { h.Process = -1 })), LockHeldUnnamed, nil},
		"held, ended before it began":   {held(changed(func(h *FailToPassHolder) { h.Until = h.Since.Add(-time.Second) })), LockHeldUnnamed, nil},
		"a link": {func(p config.Paths) {
			if err := os.Symlink(p.Root, p.FailToPassLock()); err != nil {
				t.Fatal(err)
			}
		}, LockNotKnown, nil},
		"a folder": {func(p config.Paths) {
			if err := os.Mkdir(p.FailToPassLock(), 0o700); err != nil {
				t.Fatal(err)
			}
		}, LockNotKnown, nil},
		"a pipe that nobody writes to": {func(p config.Paths) {
			if err := syscall.Mkfifo(p.FailToPassLock(), 0o600); err != nil {
				t.Fatal(err)
			}
		}, LockNotKnown, nil},
	} {
		p := config.Paths{Root: t.TempDir()}
		c.setup(p)
		got := ReadFailToPassLock(p)
		if got.State != c.want || !reflect.DeepEqual(got.Holder, c.says) || (got.Err != nil) != (c.want == LockNotKnown) || got.Err != nil && !strings.Contains(got.Err.Error(), p.FailToPassLock()) {
			t.Errorf("%s: the look answers %+v, want %q by %+v", name, got, c.want, c.says)
		}
	}

	// Another look at a free lock holds it shared.
	p := config.Paths{Root: t.TempDir()}
	free(other.line())(p)
	f, err := os.Open(p.FailToPassLock())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if got := ReadFailToPassLock(p); got.State != LockFree {
		t.Errorf("beside another look the lock answers %+v", got)
	}
}
