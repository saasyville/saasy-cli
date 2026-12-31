package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// What the daemon makes of a lock that cannot be looked at, which is neither a
// run that goes nor one that has ended.

// notKnown puts a folder in the lock's place at path, which no mode opens for
// root either, until mend is called.
func notKnown(t *testing.T, path string) (mend func()) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.RemoveAll(path))
	must(t, os.Mkdir(path, 0o755))
	return func() { t.Helper(); must(t, os.Remove(path)) }
}

const askedUnseen = "a lock could not be looked at"

// The first of a Builder's two ready tickets has a lock that is not known: the
// second starts in its place, and the first once its lock can be looked at.
func TestATicketWhoseLockIsNotKnownLeavesTheTurnToItsBuildersNext(t *testing.T) {
	w := newWaitWorld(t)
	starts := w.refusing("busy")
	first, second := w.file("e", "first", true), w.file("e", "second", false)
	path := w.s.o.Paths.TicketLock("p", first.ID)
	mend := notKnown(t, path)
	w.tick()
	if a, b := starts(first.ID), starts(second.ID); a != 0 || b != 1 || countLines(w.logged.String(), askedUnseen, path) != 1 {
		t.Errorf("the first's lock not known: it was started %d times, the second %d\n%s", a, b, w.logged.String())
	}
	mend()
	w.tick()
	if n := starts(first.ID); n != 1 {
		t.Errorf("the first, its lock mended: started %d times, want once\n%s", n, w.logged.String())
	}
}

// What was said on a ticket stands while its lock is not known, in each form of
// a start: once the lock can be looked at, the same reason is not said again.
func TestAReasonSaidOnATicketOutlivesALockNotKnown(t *testing.T) {
	for name, form := range startForms() {
		w := newWaitWorld(t)
		tk := form.ready(w)
		w.hold(HoldRefused, time.Time{})
		w.tick()
		if said := w.told(tk.ID); len(said) != 1 {
			t.Fatalf("%s of a Builder held: said %q", name, said)
		}
		mend := notKnown(t, form.lock(w.s.o.Paths, "p", tk.ID))
		w.tick()
		w.tick()
		mend()
		w.tick()
		w.tick()
		if said := w.told(tk.ID); len(said) != 1 {
			t.Errorf("%s, its lock not known for two ticks: said %d times, want once: %q", name, len(said), said)
		}
	}
}

// A shadow whose ticket's lock is not known waits and stays owed, and takes no
// place in its batch: with room for one ticket, another's is owed and starts.
func TestAShadowWhoseLockIsNotKnownStaysOwedAndTakesNoPlaceInItsBatch(t *testing.T) {
	w := newWaitWorld(t)
	w.ch.ShadowBatches[0].Count = 1
	starts := w.refusing("busy")
	first := startForms()["a shadow"].ready(w)
	next, real := w.markedFor("another's", "host-a", "77777777-8888-4999-8aaa-bbbbbbbbbc02")
	w.step(next.ID, real, ticket.StatusClaimed, ticket.StatusInReview)
	mend := notKnown(t, w.s.o.Paths.TicketShadowLock("p", first.ID))
	w.tick()
	if a, b := starts(first.ID), starts(next.ID); a != 0 || b != 1 {
		t.Errorf("the first's lock not known: its shadow was started %d times, the other's %d\n%s", a, b, w.logged.String())
	}
	// The other's was refused before its record, so the batch has its place back.
	if owed := w.s.shadowsOwed(); len(owed) != 2 {
		t.Errorf("%d shadows owed, want both\n%s", len(owed), w.logged.String())
	}
	mend()
	w.s.refusedBefore(keyOf(next.ID, true), w.read(next.ID).Version)
	w.tick()
	if n := starts(first.ID); n != 1 {
		t.Errorf("the first, its lock mended: its shadow was started %d times, want once\n%s", n, w.logged.String())
	}
}

// What was said of a lock not known is let go once no start waits for the lock
// any more, so that it is said again when one does; and a changed reason is
// said again at once.
func TestWhatWasSaidOfALockNotKnownGoesOnceNothingWaitsForIt(t *testing.T) {
	w := newWaitWorld(t)
	tk := w.file("e", "ready", false)
	path := w.s.o.Paths.TicketLock("p", tk.ID)
	notKnown(t, path)
	status := func(to string) {
		t.Helper()
		_, err := w.svc.SetStatus(t.Context(), tk.ID, to)
		must(t, err)
	}
	said := func(when string, want int) {
		t.Helper()
		w.tick()
		w.tick()
		if n := countLines(w.logged.String(), askedUnseen, path); n != want {
			t.Errorf("%s: said %d times in all, want %d\n%s", when, n, want, w.logged.String())
		}
	}
	said("a start waits for it", 1)
	status(ticket.StatusBacklog)
	said("nothing waits for it", 1)
	if len(w.s.unreadLocks) != 0 {
		t.Errorf("nothing waits for the lock, and what was said of it is kept: %v", w.s.unreadLocks)
	}
	status(ticket.StatusReady)
	said("a start waits for it again", 2)
	must(t, os.Remove(path))
	must(t, os.Symlink("nowhere", path))
	said("it is not known for another reason", 3)
}

// An older saasy's lock is asked for by the look at the runs' locks and by each
// start of its Builder: not known, it is said once, whichever looks first, and
// is kept while the look at the runs' locks finds it so.
func TestAnOlderSaasysLockNotKnownIsSaidOnceByItsTwoReaders(t *testing.T) {
	for _, form := range startForms() {
		for _, startFirst := range []bool{true, false} {
			w := newWaitWorld(t)
			starts := w.refusing("busy")
			tk := form.ready(w)
			path := w.s.o.Paths.BuilderLock("p", form.builder)
			must(t, os.MkdirAll(filepath.Dir(path), 0o755))
			must(t, os.WriteFile(path, nil, 0o600))
			locks, err := run.RunLocks(w.s.o.Paths, "p")
			must(t, err)
			notKnown(t, path)
			if startFirst {
				w.tick()
			}
			for range 3 {
				w.s.lookAtLocks(locks)
				w.tick()
			}
			if n := countLines(w.logged.String(), "level=WARN", "could not be looked at"); n != 1 || starts(tk.ID) != 0 {
				t.Errorf("%s's older lock not known, a start first %v: said %d times, want once; started %d times\n%s", form.builder, startFirst, n, starts(tk.ID), w.logged.String())
			}
		}
	}
}

// A gate-again whose run cannot be looked up for a moment is owed still, said once
// in the log and never on the ticket; what was said of the ticket and of its lock
// is kept meanwhile, and is not said again after.
func TestWhatWasSaidIsKeptWhereAnOwedGateAgainsRunCannotBeLookedUp(t *testing.T) {
	w := newWaitWorld(t)
	tk := startForms()["a gate-again"].ready(w)
	w.hold(HoldRefused, time.Time{})
	w.tick()
	notKnown(t, w.s.o.Paths.TicketLock("p", tk.ID))
	w.tick()
	record := filepath.Join(w.svc.Store.Dir, "runs", tk.GateAgainOwed+".json")
	must(t, os.Rename(record, record+".away"))
	must(t, os.Mkdir(record, 0o755))
	w.tick()
	w.tick()
	if got := w.read(tk.ID); len(w.s.unreadLocks) != 1 || countLines(w.logged.String(), "level=WARN", tk.ID, "could not be read; it is owed still") != 1 || got.GateAgainOwed != tk.GateAgainOwed || len(w.told(tk.ID)) != 1 {
		t.Errorf("kept: %v, the ticket %+v\n%s", w.s.unreadLocks, got, w.logged.String())
	}
	must(t, os.Remove(record))
	must(t, os.Rename(record+".away", record))
	w.tick()
	if len(w.told(tk.ID)) != 1 || countLines(w.logged.String(), askedUnseen) != 1 || len(w.s.owedNow()) != 1 {
		t.Errorf("once it can be read: said %q, owed %v\n%s", w.told(tk.ID), w.s.owedTickets(), w.logged.String())
	}
}

// A dead run is failed, and what is left of it stopped, only where its lock is
// free: each of the daemon's rules leaves one alone whose lock is not known, and
// finds it dead once the lock can be looked at.
func TestNoRunWhoseLockIsNotKnownIsTakenForDead(t *testing.T) {
	failed := func(s *server, id string) bool {
		tk, err := s.svc.Store.ReadTicket(id)
		must(t, err)
		return tk.Status != ticket.StatusInProgress
	}
	for rule, dead := range map[string]func(s *server, id, runID string) bool{
		"stopLeftSessions": func(s *server, _, runID string) bool {
			s.stopLeftSessions(t.Context())
			_, err := os.Lstat(filepath.Join(s.o.Paths.Run(runID), runner.GroupFile))
			if errors.Is(err, os.ErrNotExist) {
				return true
			}
			must(t, err)
			return false
		},
		"failDeadPulled": func(s *server, id, _ string) bool { s.failDeadPulled(t.Context()); return failed(s, id) },
		"failOverdue":    func(s *server, id, _ string) bool { s.failOverdue(); return failed(s, id) },
		"settleShadow": func(s *server, id, _ string) bool {
			rec := &ticket.RunRecord{RunID: adoptedShadowRun, Ticket: id, RunEntry: claude, Attempt: ticket.AttemptShadow, Status: ticket.StatusInProgress, StartedAt: s.now(), Machine: "host-a",
				BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: deadRun(31), Gate: []ticket.GateResult{}}}
			must(t, s.svc.As(config.ActorSaasy, rec.RunID).WriteRun(t.Context(), rec))
			keepRecord(t, s.o.Paths, rec)
			return s.settleShadow(rec).Status == ticket.StatusFailed
		},
	} {
		p, svc := recordsWithoutGit(t)
		svc.Builders = []string{"b", "c"}
		s, clk, logged := daemonOver(t, p, svc)
		runID := deadRun(31)
		tk, _ := leftDead(t, p, svc, "b", runID, "host-a", clk.Now().Add(-(10*time.Minute + deadPast + time.Second)))
		plantGroup(t, p, runID, 1) // a number that nothing is sent to
		own, shadows := p.RunLock("p", "b", runID), p.RunLock("p", "c", adoptedShadowRun)
		mend, mendShadows := notKnown(t, own), notKnown(t, shadows)
		if dead(s, tk.ID, runID) || dead(s, tk.ID, runID) {
			t.Errorf("%s takes a run whose lock is not known for dead\n%s", rule, logged.String())
		}
		if rule == "failOverdue" && countLines(logged.String(), "ticket="+tk.ID, "could not be looked at", own) != 1 {
			t.Errorf("why the overdue run is left alone is not said once\n%s", logged.String())
		}
		mend()
		mendShadows()
		if !dead(s, tk.ID, runID) {
			t.Errorf("%s does not find the run dead once its lock is free\n%s", rule, logged.String())
		}
	}
}

// oneProc is a process table of one process, until it goes, which cannot be
// read while unread is set.
type oneProc struct {
	fakeProcs
	gone, unread atomic.Bool
}

func (p *oneProc) facts(pid int) (procFacts, error) {
	if p.unread.Load() {
		return procFacts{}, errors.New("the table could not be read")
	}
	if p.gone.Load() {
		return procFacts{}, errNoProcess
	}
	return p.fakeProcs.facts(pid)
}

const adoptedShadowRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e91"

// adoptedShadow is a world whose daemon has adopted c's shadow run of tk, its
// lock at path looked at every poll, and its process going until procs says it
// is gone.
func adoptedShadow(t *testing.T, poll time.Duration) (w *waitWorld, tk *ticket.Ticket, path string, procs *oneProc) {
	t.Helper()
	was := adoptedPoll
	adoptedPoll = poll
	t.Cleanup(func() { adoptedPoll = was })
	w = newWaitWorld(t)
	me := os.Getuid()
	procs = &oneProc{fakeProcs: fakeProcs{100: {PID: 100, PPID: 1, PGID: 100, RUID: me, EUID: me}}}
	w.s.procs = procs
	tk = w.file("b", "shadowed", false)
	keepRecord(t, w.s.o.Paths, &ticket.RunRecord{RunID: adoptedShadowRun, SchemaVersion: ticket.SchemaVersion, Project: "p", Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptShadow, Status: ticket.StatusInProgress,
		Unattended: true, StartedAt: w.clk.Now(), Machine: "host-a", BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e92", Gate: []ticket.GateResult{}}})
	path = w.s.o.Paths.RunLock("p", "c", adoptedShadowRun)
	takeLockAt(t, path, run.LockLine(adoptedShadowRun, 100, time.Now()))
	locks, err := run.RunLocks(w.s.o.Paths, "p")
	must(t, err)
	w.s.lookAtLocks(locks)
	if !w.s.children.RunningShadow(tk.ID) {
		t.Fatalf("the run was not adopted\n%s", w.logged.String())
	}
	return w, tk, path, procs
}

// A look that finds no lock file, right before something that cannot be looked
// at is put in its place, is not the end of an adopted run whose process lives.
// The two are swapped often enough that many looks fall between them.
func TestALockThatTurnsNotKnownDuringALookIsNoEndOfAnAdoptedRun(t *testing.T) {
	w, tk, path, procs := adoptedShadow(t, time.Microsecond)
	for i := 0; i < 5000 && w.s.children.RunningShadow(tk.ID); i++ {
		notKnown(t, path)()
	}
	if !w.s.children.RunningShadow(tk.ID) || strings.Contains(w.logged.String(), "shadow ended") {
		t.Errorf("the run was taken for ended while its process lives\n%s", w.logged.String())
	}
	procs.gone.Store(true)
	w.awaitEnds()
}

// An adopted run whose own lock is not known goes on while its process lives,
// counted once and its lock kept as no other run's; and it ends with its process.
func TestAnAdoptedRunGoesOnWhileItsLockIsNotKnown(t *testing.T) {
	const runID = adoptedShadowRun
	w, tk, path, procs := adoptedShadow(t, 5*time.Millisecond)
	locks, err := run.RunLocks(w.s.o.Paths, "p")
	must(t, err)
	// A new lock file in place of the held one's, which cannot be looked at.
	notKnown(t, path)
	time.Sleep(20 * adoptedPoll)
	w.s.lookAtLocks(locks)
	if !w.s.children.RunningShadow(tk.ID) || strings.Contains(w.logged.String(), "shadow ended") || w.s.counted(t) != 1 || len(w.s.locks) != 0 {
		t.Errorf("its lock not known: going %v, counted %d times, locks kept %v\n%s", w.s.children.RunningShadow(tk.ID), w.s.counted(t), w.s.locks, w.logged.String())
	}
	procs.gone.Store(true)
	w.awaitEnds()
	if countLines(w.logged.String(), "shadow ended", runID) != 1 {
		t.Errorf("the end of its process is not its end\n%s", w.logged.String())
	}
}

// An adopted run whose lock says nothing of it, not known or its file gone, goes
// on while its process cannot be looked up either, counted once and the reason
// said once; and it ends once the process is seen to be gone.
func TestAnAdoptedRunGoesOnWhileItsProcessCannotBeLookedUp(t *testing.T) {
	for _, noFile := range []bool{false, true} {
		w, tk, path, procs := adoptedShadow(t, 5*time.Millisecond)
		procs.unread.Store(true)
		mend := notKnown(t, path)
		if noFile {
			mend()
		}
		time.Sleep(20 * adoptedPoll)
		if n := countLines(w.logged.String(), "level=WARN", "could not be looked up", "the table could not be read", adoptedShadowRun); !w.s.children.RunningShadow(tk.ID) || w.s.counted(t) != 1 || n != 1 {
			t.Errorf("no lock file %v: going %v, counted %d times, said %d times\n%s", noFile, w.s.children.RunningShadow(tk.ID), w.s.counted(t), n, w.logged.String())
		}
		procs.unread.Store(false)
		time.Sleep(20 * adoptedPoll)
		if !w.s.children.RunningShadow(tk.ID) {
			t.Errorf("no lock file %v: the run was taken for ended once its process could be looked up\n%s", noFile, w.logged.String())
		}
		procs.gone.Store(true)
		w.awaitEnds()
	}
}
