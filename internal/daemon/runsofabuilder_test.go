package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The daemon's side of several runs of one Builder: what its starts wait for,
// what it keeps of a refused one, and what it makes of the locks it finds.

// startForm is one of the three ways the daemon starts a run of a ticket: ready
// makes a ticket that is owed it, of the Builder named, and lock is the lock
// that a run of that form holds for its ticket.
type startForm struct {
	builder string
	ready   func(w *waitWorld) *ticket.Ticket
	lock    func(p config.Paths, project, id string) string
}

func startForms() map[string]startForm {
	return map[string]startForm{
		"a turn": {"e", func(w *waitWorld) *ticket.Ticket { return w.file("e", "ready", false) }, config.Paths.TicketLock},
		"a gate-again": {"e", func(w *waitWorld) *ticket.Ticket {
			tk := w.file("e", "failed", false)
			tk, err := w.svc.Update(w.t.Context(), tk.ID, "failed", func(x *ticket.Ticket) error { x.Status = ticket.StatusFailed; return nil })
			must(w.t, err)
			w.s.owe(tk.ID)
			return tk
		}, config.Paths.TicketLock},
		"a shadow": {"c", func(w *waitWorld) *ticket.Ticket {
			tk, real := w.markedFor("shadowed", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbc01")
			w.step(tk.ID, real, ticket.StatusClaimed, ticket.StatusInReview)
			return tk
		}, config.Paths.TicketShadowLock},
	}
}

// refusing makes the daemon's program one that is refused before its claim for
// what ends without a change of the ticket, and says why; starts is how often
// it was started for a ticket, once the end of every start is handled.
func (w *waitWorld) refusing(why string) (starts func(id string) int) {
	w.t.Helper()
	record := filepath.Join(w.t.TempDir(), "starts")
	dir, err := filepath.EvalSymlinks(w.t.TempDir())
	must(w.t, err)
	program := filepath.Join(dir, "saasy")
	must(w.t, os.WriteFile(program, fmt.Appendf(nil, "#!/bin/sh\necho \"$2\" >> '%s'\necho 'error: %s' >&2\nexit %d\n", record, why, run.BusyExit), 0o755))
	w.s.program, err = rememberProgram(program)
	must(w.t, err)
	return func(id string) int {
		w.t.Helper()
		// Not by the log: a line of an end is written before the end is handled.
		await(w.t, w.logged, "the ends of the runs started to be handled", func() bool {
			for _, st := range w.s.shadowStarts {
				if st.child != nil && !st.child.hasEnded() {
					return false
				}
			}
			return !slices.ContainsFunc(w.s.children.all(), func(c *child) bool { return c.PID != 0 })
		})
		raw, err := os.ReadFile(record)
		if !errors.Is(err, os.ErrNotExist) {
			must(w.t, err)
		}
		return strings.Count(string(raw), id+"\n")
	}
}

// A ticket with a run going here that has not claimed yet, which no record
// shows, is passed over with nothing said in the log or on the ticket, in each
// form of a start, and is started once that run has let its lock go.
func TestATicketWhoseRunGoesHereIsPassedOverUnsaid(t *testing.T) {
	for name, form := range startForms() {
		w := newWaitWorld(t)
		starts := w.refusing("busy")
		tk := form.ready(w)
		lock := takeLockAt(t, form.lock(w.s.o.Paths, "p", tk.ID), "")
		w.tick()
		w.tick()
		if n := starts(tk.ID); n != 0 || strings.Contains(w.logged.String(), tk.ID) || len(w.said(tk.ID)) != 0 {
			t.Errorf("%s of a ticket whose run goes here: started %d times, said %q\n%s", name, n, w.said(tk.ID), w.logged.String())
		}
		must(t, lock.Close())
		w.tick()
		if n := starts(tk.ID); n != 1 {
			t.Errorf("%s once that run has ended: started %d times, want once\n%s", name, n, w.logged.String())
		}
	}
}

// A lock that cannot be looked at, the ticket's or an older saasy's, may be a
// run's that goes: each form of a start waits, the log says why once, nothing is
// held and no gate-again lost, and the start comes once the lock can be looked
// at.
func TestAStartWaitsWhileALockCannotBeLookedAt(t *testing.T) {
	for name, form := range startForms() {
		for _, older := range []bool{false, true} {
			w := newWaitWorld(t)
			starts := w.refusing("busy")
			tk := form.ready(w)
			path := form.lock(w.s.o.Paths, "p", tk.ID)
			if older {
				path = w.s.o.Paths.BuilderLock("p", form.builder)
			}
			owed := len(w.s.owedTickets())
			// A folder at the lock's path, which no mode opens for root either.
			must(t, os.MkdirAll(path, 0o755))
			w.tick()
			w.tick()
			if n := starts(tk.ID); n != 0 || countLines(w.logged.String(), "a lock could not be looked at", path) != 1 || len(w.s.Held()) != 0 || len(w.s.owedTickets()) != owed {
				t.Errorf("%s, an older saasy's lock %v: started %d times, held %v, owed %v\n%s", name, older, n, w.s.Held(), w.s.owedTickets(), w.logged.String())
			}
			must(t, os.Remove(path))
			w.tick()
			if n := starts(tk.ID); n != 1 {
				t.Errorf("%s once the lock is mended, an older saasy's %v: started %d times, want once\n%s", name, older, n, w.logged.String())
			}
		}
	}
}

// A child that holds its lock and has not said its run is told by its process,
// and counts once, by its place. A lock whose line is still empty is nobody's,
// though the Builder has such a child: its repository is busy, and it is a
// warning only where the next look finds it empty still.
func TestALockIsAChildsByItsRunOrItsProcessAlone(t *testing.T) {
	const childs, others = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e74", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e75"
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	me := os.Getuid()
	s.procs = fakeProcs{100: {PID: 100, PPID: 1, PGID: 100, RUID: me, EUID: me}}
	s.children.add(&child{Ticket: "ex-1111111", Builder: "b", PID: 100, Shadow: true})
	takeRunLock(t, p, "b", run.LockLine(childs, 100, time.Now()))
	takePlaceOf(t, p, 100)
	must(t, s.recheckLocks())
	if n := s.counted(t); n != 1 || len(s.locks) != 0 {
		t.Errorf("a child in setup: %d runs counted, %d locks kept\n%s", n, len(s.locks), logged.String())
	}
	takeLockAt(t, p.RunLock("p", "b", others), "")
	must(t, s.recheckLocks())
	if n := s.counted(t); !s.lockHeldReal("b") || n != 1 || strings.Contains(logged.String(), "level=WARN") {
		t.Errorf("an empty line at its first look: busy %v, %d runs counted\n%s", s.lockHeldReal("b"), n, logged.String())
	}
	must(t, s.recheckLocks())
	must(t, s.recheckLocks())
	if !s.lockHeldReal("b") || countLines(logged.String(), "level=WARN", "not confirmed as its run's", others) != 1 {
		t.Errorf("a line that stays empty: busy %v\n%s", s.lockHeldReal("b"), logged.String())
	}
}

// A shadow that goes for a Builder holds back none of the Builder's other
// starts: its turn, a gate-again it is owed, and another ticket's shadow.
func TestNoStartWaitsForAnotherShadowOfItsBuilder(t *testing.T) {
	for name, form := range startForms() {
		w := newWaitWorld(t)
		starts := w.refusing("busy")
		tk := form.ready(w)
		w.s.children.add(&child{Ticket: "ex-1111111", Builder: form.builder, Shadow: true})
		w.tick()
		if n := starts(tk.ID); n != 1 {
			t.Errorf("%s beside a shadow of its Builder's: started %d times, want once\n%s", name, n, w.logged.String())
		}
	}
}

// A run that an older saasy started holds back every other run of its Builder,
// in each form of a start and with nothing said, and no run of another's.
func TestARunOfAnOlderSaasyHoldsBackItsBuildersRunsAlone(t *testing.T) {
	for name, form := range startForms() {
		w := newWaitWorld(t)
		starts := w.refusing("busy")
		tk, other := form.ready(w), w.file("f", "another Builder's", false)
		lock := takeLockAt(t, w.s.o.Paths.BuilderLock("p", form.builder), "")
		w.tick()
		if n := starts(tk.ID); n != 0 || starts(other.ID) != 1 || len(w.said(tk.ID)) != 0 {
			t.Errorf("%s beside an older saasy's run of its Builder: started %d times, another Builder's %d, said %q\n%s", name, n, starts(other.ID), w.said(tk.ID), w.logged.String())
		}
		must(t, lock.Close())
		w.tick()
		if n := starts(tk.ID); n != 1 {
			t.Errorf("%s once the older run has ended: started %d times, want once\n%s", name, n, w.logged.String())
		}
	}
}

// A run refused for a pause set after its start holds no ticket, its line
// giving the reason that the run gave: nothing is started while the pause
// stands, and the first tick after its lift starts it again. A gate-again
// refused so stays owed throughout.
func TestARunRefusedForAPauseIsStartedAtTheFirstTickAfterItsLift(t *testing.T) {
	const why = "builder paused by mayor on host-a"
	for name, form := range startForms() {
		w := newWaitWorld(t)
		starts := w.refusing(why)
		tk := form.ready(w)
		owed := len(w.s.owedTickets())
		w.tick()
		if n := starts(tk.ID); n != 1 || countLines(w.logged.String(), "for what ends without a change of the ticket", tk.ID, why) != 1 {
			t.Fatalf("%s refused for a pause: started %d times\n%s", name, n, w.logged.String())
		}
		if w.s.isHeld(tk.ID, tk.Version) || w.s.isHeld(keyOf(tk.ID, true), tk.Version) || len(w.s.owedTickets()) != owed {
			t.Errorf("%s refused for a pause: its ticket held %v, its shadow %v, the gate-agains owed %v, want %d", name, w.s.isHeld(tk.ID, tk.Version), w.s.isHeld(keyOf(tk.ID, true), tk.Version), w.s.owedTickets(), owed)
		}
		must(t, run.SetPause(w.s.o.Paths, "p", run.Pause{Builder: form.builder, By: "mayor", At: w.clk.Now()}))
		w.tick()
		if n := starts(tk.ID); n != 1 || len(w.s.owedTickets()) != owed {
			t.Errorf("%s under the pause: started %d times in all, want once; owed %v", name, n, w.s.owedTickets())
		}
		_, err := run.ClearPause(w.s.o.Paths, "p", form.builder)
		must(t, err)
		w.tick()
		if n := starts(tk.ID); n != 2 {
			t.Errorf("%s at the first tick after the lift: started %d times in all, want twice\n%s", name, n, w.logged.String())
		}
	}
}

// A shadow that goes here and is no child of this daemon's, as one that a
// daemon before it started and whose record is not there yet, takes its place
// in its batch: with room for one ticket, another's shadow is not owed.
func TestAShadowFoundGoingTakesItsPlaceInItsBatch(t *testing.T) {
	w := newWaitWorld(t)
	w.ch.ShadowBatches[0].Count = 1
	starts := w.refusing("busy")
	going := startForms()["a shadow"].ready(w)
	takeLockAt(t, w.s.o.Paths.TicketShadowLock("p", going.ID), "")
	next, real := w.markedFor("past the batch's count", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbc02")
	w.step(next.ID, real, ticket.StatusClaimed, ticket.StatusInReview)
	w.tick()
	w.tick()
	if n := starts(next.ID); n != 0 || countLines(w.logged.String(), "a ticket's shadow is not owed", next.ID, "the batch full") != 1 {
		t.Errorf("a second ticket's shadow, the batch's one place taken: started %d times\n%s", n, w.logged.String())
	}
}

// The daemon removes the lock file of a run that was killed, at its start and
// at a tick, and no other: none that is held, not the one an older saasy's run
// held, and no ticket's. One it cannot remove is said once, and holds nothing.
func TestTheDaemonRemovesTheLockFileOfAKilledRunAlone(t *testing.T) {
	const going = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e70"
	for name, look := range map[string]func(s *server){
		"the start": func(s *server) { s.reconcile(t.Context()) },
		"a tick":    func(s *server) { must(t, s.recheckLocks()) },
	} {
		p, svc := recordsWithoutGit(t)
		s, _, logged := daemonOver(t, p, svc)
		s.procs = fakeProcs{}
		takeRunLock(t, p, "b", run.LockLine(going, 100, time.Now()))
		killed := p.RunLock("p", "b", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e71")
		kept := map[string]string{
			"a run that goes's": p.RunLock("p", "b", going), "an older saasy's": p.BuilderLock("p", "b"),
			"a ticket's": p.TicketLock("p", "ex-3f9a1c2"), "a shadow's ticket's": p.TicketShadowLock("p", "ex-3f9a1c2"),
		}
		must(t, os.MkdirAll(filepath.Dir(kept["a ticket's"]), 0o755))
		for _, path := range []string{killed, kept["an older saasy's"], kept["a ticket's"], kept["a shadow's ticket's"]} {
			must(t, os.WriteFile(path, []byte("the line of a run that ended"), 0o600))
		}
		if os.Geteuid() != 0 {
			must(t, os.Chmod(p.Locks("p"), 0o500))
			t.Cleanup(func() { _ = os.Chmod(p.Locks("p"), 0o755) })
			look(s)
			s.recheckLocks()
			if _, err := os.Lstat(killed); err != nil || countLines(logged.String(), "the lock file of a run that has ended could not be removed", killed) != 1 || len(s.locks) != 1 {
				t.Errorf("%s, a file that cannot be removed (%v), %d locks holding a repository back:\n%s", name, err, len(s.locks), logged.String())
			}
			must(t, os.Chmod(p.Locks("p"), 0o755))
		}
		look(s)
		if _, err := os.Lstat(killed); !os.IsNotExist(err) {
			t.Errorf("%s left a killed run's lock file: %v", name, err)
		}
		for whose, path := range kept {
			if _, err := os.Lstat(path); err != nil {
				t.Errorf("%s removed %s lock file: %v", name, whose, err)
			}
		}
	}
}

// After-hours work waits for each of two runs of one Builder: the end of one
// leaves the other holding it back.
func TestAfterHoursWorkWaitsForEachRunOfABuilder(t *testing.T) {
	w := newNightWorld(t)
	first := takeRunLock(t, w.p, "b", run.LockLine("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e72", 100, time.Now()))
	second := takeRunLock(t, w.p, "b", run.LockLine("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e73", 101, time.Now()))
	end := func(f *os.File) func(*nightWorld) { return func(w *nightWorld) { must(w.t, f.Close()) } }
	w.holdsBack(nightHold{hinder: func(*nightWorld) {}, want: holdRun})
	w.holdsBack(nightHold{hinder: end(first), want: holdRun})
	w.holdsBack(nightHold{hinder: end(second), reads: 1})
}

// After-hours work goes by the listing that its look at the locks was of: one
// that failed holds it back, though the folder can be listed a moment later,
// when it shows a run that the look did not see.
func TestAfterHoursWorkWaitsWhereItsLookAtTheLocksListedNothing(t *testing.T) {
	was := listRunLocks
	t.Cleanup(func() { listRunLocks = was })
	w := newNightWorld(t)
	w.holdsBack(nightHold{hinder: func(w *nightWorld) {
		listRunLocks = func(p config.Paths, project string) ([]run.RunLock, error) {
			listRunLocks = was
			takeRunLock(t, w.p, "b", run.LockLine("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e76", 100, time.Now()))
			return nil, errors.New("too many open files")
		}
	}, want: holdRunUnread})
}
