package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The machine's places as the daemon counts, takes, and hands them over, and
// the limit it reads for them.

// takePlaceOf holds a place of the machine's, as a run whose process is pid
// does, until it is closed or the test ends.
func takePlaceOf(t *testing.T, p config.Paths, pid int) *lanes.Place {
	t.Helper()
	place, err := lanes.TakePlace(p, lanes.PlacesWait, lanes.PlaceHolder{Project: "q", Ticket: "ex-7777777", PID: pid, Since: time.Now()}, nil)
	must(t, err)
	t.Cleanup(place.Close)
	return place
}

func placesHeld(t *testing.T, p config.Paths) []lanes.PlaceHolder {
	t.Helper()
	held, err := lanes.HeldPlaces(p, lanes.PlacesWait)
	must(t, err)
	return held
}

// counted is how many runs the daemon counts on the machine.
func (s *server) counted(t *testing.T) int {
	t.Helper()
	held := placesHeld(t, s.o.Paths)
	return len(held) + s.unplaced(held)
}

// programOf makes the daemon's program the shell script text.
func (w *waitWorld) programOf(text string) {
	w.t.Helper()
	dir, err := filepath.EvalSymlinks(w.t.TempDir())
	must(w.t, err)
	program := filepath.Join(dir, "saasy")
	must(w.t, os.WriteFile(program, []byte("#!/bin/sh\n"+text+"\n"), 0o755))
	w.s.program, err = rememberProgram(program)
	must(w.t, err)
}

func (w *waitWorld) awaitEnds() {
	w.t.Helper()
	await(w.t, w.logged, "every run started to end", func() bool { return w.s.children.Count() == 0 })
}

// setCap writes how many runs may go at once into the machine's config.
func setCap(t *testing.T, p config.Paths, n int) {
	t.Helper()
	cfg, err := config.Read(p)
	must(t, err)
	cfg.Daemon.MaxBuilderLanesPerMachine = n
	must(t, config.Save(p, cfg))
}

// setCILanes writes how many CI lanes the machine has into its config.
func setCILanes(t *testing.T, p config.Paths, n int) {
	t.Helper()
	cfg, err := config.Read(p)
	must(t, err)
	cfg.Daemon.MaxCILanesPerMachine = n
	must(t, config.Save(p, cfg))
}

// Where every place is held, by whatever project's runs, no form of a start
// starts anything, has a next one wait, or says a thing of it, on the ticket or in
// the log; its gate-again stays owed; and it starts once a place is free.
func TestNothingIsStartedOrSaidWhileNoPlaceIsFree(t *testing.T) {
	for name, form := range startForms() {
		w := newWaitWorld(t)
		starts := w.refusing("busy")
		w.s.cap = 2
		tk := form.ready(w)
		owed := len(w.s.owedTickets())
		takePlaceOf(t, w.s.o.Paths, 100)
		last := takePlaceOf(t, w.s.o.Paths, 101)
		w.tick()
		w.tick()
		if n := starts(tk.ID); n != 0 || len(w.s.waiting()) != 0 || len(w.told(tk.ID)) != 0 || len(w.s.owedTickets()) != owed || strings.Contains(w.logged.String(), tk.ID) {
			t.Errorf("%s with no place free: started %d times, waiting %v, said %q, owed %v\n%s", name, n, w.s.waiting(), w.told(tk.ID), w.s.owedTickets(), w.logged.String())
		}
		last.Close()
		w.tick()
		if n := starts(tk.ID); n != 1 {
			t.Errorf("%s once a place is free: started %d times, want once\n%s", name, n, w.logged.String())
		}
	}
}

// A start that finds the last place taken since the look at them, all its other
// waits behind it, leaves everything as it was: the reason kept of its ticket,
// the gate-again owed, and no wait after a refusal.
func TestAStartThatLosesTheLastPlaceLeavesEverythingAsItWas(t *testing.T) {
	w := newWaitWorld(t)
	starts := w.refusing("busy")
	tk := startForms()["a gate-again"].ready(w)
	w.hold(HoldRefused, time.Time{})
	w.tick()
	if len(w.told(tk.ID)) != 1 || w.s.standing[tk.ID] == nil {
		t.Fatalf("the reason before the start: said %q, kept %v", w.told(tk.ID), w.s.standing[tk.ID])
	}
	w.s.cap = 1
	place := takePlaceOf(t, w.s.o.Paths, 100)
	if got := w.s.launch(tk, run.Secrets{}, time.Hour, true); got != noPlace {
		t.Errorf("a start with no place free: %s", got)
	}
	if n := starts(tk.ID); n != 0 || w.s.standing[tk.ID] == nil || len(w.s.owedTickets()) != 1 || len(w.s.waiting()) != 0 {
		t.Errorf("after it: started %d times, kept %v, owed %v, waiting %v", n, w.s.standing[tk.ID], w.s.owedTickets(), w.s.waiting())
	}
	place.Close()
	if got := w.s.launch(tk, run.Secrets{}, time.Hour, true); got != runStarted || w.s.standing[tk.ID] != nil {
		t.Errorf("a start with a place free: %s, the reason kept %v", got, w.s.standing[tk.ID])
	}
	if n := starts(tk.ID); n != 1 {
		t.Errorf("a start with a place free: started %d times", n)
	}
}

// Two daemons of two projects that ask for the machine's last place at the same
// moment start one run between them, time after time.
func TestTwoProjectsDaemonsStartOneRunInTheLastPlace(t *testing.T) {
	w := newWaitWorld(t)
	other, _, logged := daemonOver(t, w.s.o.Paths, w.svc)
	other.o.Project = "q"
	must(t, os.MkdirAll(w.s.o.Paths.Project("q"), 0o755))
	w.programOf("exec sleep 60")
	other.program = w.s.program
	w.s.cap, other.cap = 1, 1
	tk := w.file("e", "the last place", false)
	for round := range 10 {
		begin, outcomes := make(chan struct{}), make(chan startOutcome, 2)
		for _, s := range []*server{w.s, other} {
			go func() {
				<-begin
				outcomes <- s.launch(tk, run.Secrets{}, time.Hour, false)
			}()
		}
		close(begin)
		got := []startOutcome{<-outcomes, <-outcomes}
		slices.Sort(got)
		if !slices.Equal(got, []startOutcome{noPlace, runStarted}) || len(placesHeld(t, w.s.o.Paths)) != 1 {
			t.Fatalf("round %d: %q; %+v held\n%s%s", round, got, placesHeld(t, w.s.o.Paths), w.logged.String(), logged.String())
		}
		for _, s := range []*server{w.s, other} {
			s.children.signal(syscall.SIGKILL)
			await(t, w.logged, "the round's run to end", func() bool { return s.children.Count() == 0 })
			s.endWaits()
		}
	}
}

// Each form of a start holds a place for its ticket while its run goes, the
// daemon keeping no copy of it, and gives it back however the run ends: refused
// in its setup, killed, or never started, each told by what the log says of it.
func TestEachFormOfAStartTakesAPlaceAndGivesItBack(t *testing.T) {
	for name, form := range startForms() {
		for end, row := range map[string]struct{ program, says string }{
			"refused in its setup": {fmt.Sprintf("exit %d", run.BusyExit), "for what ends without a change of the ticket"},
			"killed":               {"exec sleep 60", "signal killed"},
			"never started":        {"", "the run could not be started"},
		} {
			w := newWaitWorld(t)
			w.programOf(row.program)
			if row.program == "" {
				must(t, os.Remove(w.s.program.Path))
			}
			tk := form.ready(w)
			w.tick()
			if end == "killed" {
				held := placesHeld(t, w.s.o.Paths)
				if len(held) != 1 || held[0].Project != "p" || held[0].Ticket != tk.ID {
					t.Errorf("%s while its run goes, held: %+v\n%s", name, held, w.logged.String())
				}
				w.s.children.signal(syscall.SIGKILL)
			}
			w.awaitEnds()
			if held := placesHeld(t, w.s.o.Paths); len(held) != 0 || countLines(w.logged.String(), "ticket="+tk.ID, row.says) != 1 {
				t.Errorf("%s, %s, held: %+v\n%s", name, end, held, w.logged.String())
			}
		}
	}
}

// A gate-again that could not be started holds no place while its ticket is told
// so, which may wait for the records.
func TestAGateAgainNotStartedHoldsNoPlaceWhileItsTicketIsTold(t *testing.T) {
	w := newWaitWorld(t)
	w.programOf("")
	must(t, os.Remove(w.s.program.Path))
	tk := startForms()["a gate-again"].ready(w)
	records := takeLockAt(t, w.s.o.Paths.RecordsLock("p"), "")
	outcome := make(chan startOutcome, 1)
	go func() { outcome <- w.s.launch(tk, run.Secrets{}, time.Hour, true) }()
	await(t, w.logged, "the start that fails", func() bool {
		return countLines(w.logged.String(), "the run could not be started", tk.ID) == 1
	})
	held, told := placesHeld(t, w.s.o.Paths), len(w.told(tk.ID))
	must(t, records.Close())
	if got := <-outcome; got != runNotStarted || told != 0 || len(held) != 0 || len(w.told(tk.ID)) != 1 {
		t.Errorf("the start: %s; while its ticket was told, %d comments and %+v held; %d comments after\n%s", got, told, held, len(w.told(tk.ID)), w.logged.String())
	}
}

// A run that a daemon before this one, or a person, started counts once however
// this daemon comes by it, adopted by its record or found by its lock, by the
// place that names its process; an older saasy's, which has none, counts as one
// too; a lock that the tick found empty counts once its line is there; and a lock
// that is not known counts for nothing.
func TestARunFoundGoingCountsOnceWithAPlaceOrWithout(t *testing.T) {
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e81"
	me := os.Getuid()
	for name, row := range map[string]struct {
		// record is written for the run where the row has one.
		record func(r *ticket.RunRecord)
		// older is an older saasy's lock, of the Builder and not of the run.
		older, adopted bool
	}{
		"adopted":               {record: func(*ticket.RunRecord) {}, adopted: true},
		"before its claim":      {},
		"started by hand":       {record: func(r *ticket.RunRecord) { r.Unattended = false }},
		"an older saasy's":      {older: true},
		"an older one, adopted": {record: func(*ticket.RunRecord) {}, older: true, adopted: true},
	} {
		for _, placed := range []bool{true, false} {
			w := newWaitWorld(t)
			w.s.procs = fakeProcs{100: {PID: 100, PPID: 1, PGID: 100, RUID: me, EUID: me}}
			tk := w.file("b", "going", false)
			if row.record != nil {
				rec := &ticket.RunRecord{RunID: runID, SchemaVersion: ticket.SchemaVersion, Project: "p", Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, Status: ticket.StatusInProgress,
					Unattended: true, StartedAt: w.clk.Now(), Machine: "host-a", BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}}}
				row.record(rec)
				keepRecord(t, w.s.o.Paths, rec)
			}
			path := w.s.o.Paths.RunLock("p", "b", runID)
			if row.older {
				path = w.s.o.Paths.BuilderLock("p", "b")
			}
			lock := takeLockAt(t, path, run.LockLine(runID, 100, time.Now()))
			if placed {
				takePlaceOf(t, w.s.o.Paths, 100)
			}
			must(t, w.s.recheckLocks())
			if n, adopted := w.s.counted(t), w.s.children.Running(tk.ID); n != 1 || adopted != row.adopted {
				t.Errorf("a run %s, with a place %v: counted %d times, adopted %v\n%s", name, placed, n, adopted, w.logged.String())
			}
			must(t, lock.Close())
			w.awaitEnds()
		}
	}
	w := newWaitWorld(t)
	empty := takeLockAt(t, w.s.o.Paths.BuilderLock("p", "b"), "")
	must(t, w.s.recheckLocks())
	before := w.s.counted(t)
	_, err := empty.WriteAt([]byte(run.LockLine(runID, 100, time.Now())), 0)
	must(t, err)
	if n := w.s.counted(t); before != 0 || n != 1 {
		t.Errorf("a lock found empty: counted %d times, and %d once its line is there", before, n)
	}
	must(t, empty.Close())

	w = newWaitWorld(t)
	must(t, os.MkdirAll(filepath.Dir(w.s.o.Paths.BuilderLock("p", "b")), 0o755))
	must(t, os.Symlink("nowhere", w.s.o.Paths.RunLock("p", "b", runID)))
	must(t, os.WriteFile(w.s.o.Paths.BuilderLock("p", "b"), nil, 0o600))
	locks, err := run.RunLocks(w.s.o.Paths, "p")
	must(t, err)
	must(t, os.Remove(w.s.o.Paths.BuilderLock("p", "b")))
	must(t, os.Mkdir(w.s.o.Paths.BuilderLock("p", "b"), 0o755))
	w.s.lookAtLocks(locks)
	if len(w.s.locks) != 1 || w.s.counted(t) != 0 {
		t.Errorf("a lock not known: %d kept, counted %d times\n%s", len(w.s.locks), w.s.counted(t), w.logged.String())
	}
}

// Places that cannot be looked at stop every start of the daemon, said once
// until the reason changes, with nothing held, and the starts come once they
// can be.
func TestPlacesThatCannotBeLookedAtStopEveryStartAndAreSaidOnce(t *testing.T) {
	for name, form := range startForms() {
		w := newWaitWorld(t)
		starts := w.refusing("busy")
		tk, p := form.ready(w), w.s.o.Paths
		owed := len(w.s.owedTickets())
		must(t, os.WriteFile(p.RunPlaces(), nil, 0o600))
		w.tick()
		w.tick()
		said := func() int {
			return countLines(w.logged.String(), "level=WARN", "machine Builder lanes", "no run is started")
		}
		if n := starts(tk.ID); n != 0 || said() != 1 || len(w.s.waiting()) != 0 || len(w.s.owedTickets()) != owed {
			t.Errorf("%s, the folder a file: started %d times, said %d times, waiting %v, owed %v\n%s", name, n, said(), w.s.waiting(), w.s.owedTickets(), w.logged.String())
		}
		must(t, os.Remove(p.RunPlaces()))
		must(t, os.MkdirAll(p.RunPlace(1), 0o755))
		w.tick()
		w.tick()
		if n := starts(tk.ID); n != 0 || said() != 2 {
			t.Errorf("%s, a place a folder: started %d times, said %d times\n%s", name, n, said(), w.logged.String())
		}
		must(t, os.Remove(p.RunPlace(1)))
		w.tick()
		if n := starts(tk.ID); n != 1 {
			t.Errorf("%s once the places are mended: started %d times, want once\n%s", name, n, w.logged.String())
		}
	}
}

// Places that can be looked at while none can be taken, as in a folder that no
// new file can be made in, stop every start too, said once over the ticks that
// find it so, and the starts come once one can be taken.
func TestPlacesThatCannotBeTakenStopEveryStartAndAreSaidOnce(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root makes a file in a folder of any mode")
	}
	for name, form := range startForms() {
		w := newWaitWorld(t)
		starts := w.refusing("busy")
		tk, places := form.ready(w), w.s.o.Paths.RunPlaces()
		owed := len(w.s.owedTickets())
		placesHeld(t, w.s.o.Paths) // makes the folder, with no place in it
		must(t, os.Chmod(places, 0o500))
		t.Cleanup(func() { _ = os.Chmod(places, 0o755) })
		for range 4 {
			w.tick()
		}
		if n, said := starts(tk.ID), countLines(w.logged.String(), "level=WARN", "machine Builder lane", "no run is started"); n != 0 || said != 1 || len(w.s.waiting()) != 0 || len(w.s.owedTickets()) != owed {
			t.Errorf("%s: started %d times, said %d times, waiting %v, owed %v\n%s", name, n, said, w.s.waiting(), w.s.owedTickets(), w.logged.String())
		}
		must(t, os.Chmod(places, 0o755))
		w.tick()
		if n := starts(tk.ID); n != 1 {
			t.Errorf("%s once a place can be taken: started %d times, want once\n%s", name, n, w.logged.String())
		}
	}
}

// How many runs may go is the config's as it is now: a change is said once, one
// not made is not said, and a config that does not read leaves the number as it
// was read last, said once until the reason changes.
func TestTheNumberOfRunsIsTheConfigsAsItIsNow(t *testing.T) {
	w := newWaitWorld(t)
	p := w.s.o.Paths
	said := func(level, words string) int {
		return countLines(w.logged.String(), "level="+level, words, "max_builder_lanes_per_machine=")
	}
	read := func(what string, want, changes, unread int) {
		t.Helper()
		w.s.readCap()
		w.s.readCap()
		if w.s.cap != want || said("INFO", "changed") != changes || said("WARN", "could not be read") != unread {
			t.Errorf("%s: %d may go, want %d; said %d changes, want %d, and %d reads that failed, want %d\n%s", what, w.s.cap, want, said("INFO", "changed"), changes, said("WARN", "could not be read"), unread, w.logged.String())
		}
	}
	read("the default", config.DefaultMaxBuilderLanesPerMachine, 1, 0)
	setCap(t, p, 4)
	read("raised", 4, 2, 0)
	raw, err := os.ReadFile(p.Config())
	must(t, err)
	must(t, os.WriteFile(p.Config(), []byte("not a config"), 0o600))
	read("a config that is none", 4, 2, 1)
	must(t, os.WriteFile(p.Config(), []byte(strings.Replace(string(raw), "max_builder_lanes_per_machine = 4", "max_runs = 4", 1)), 0o600))
	read("a config with the old key", 4, 2, 2)
	must(t, os.WriteFile(p.Config(), raw, 0o600))
	setCap(t, p, 1)
	read("lowered", 1, 3, 2)
}

// A changed number of CI lanes is said once, with the one before it and that it
// stops no gate that goes, and one not made is not said; a config that does not
// read changes none.
func TestAChangedNumberOfCILanesIsSaidOnce(t *testing.T) {
	w := newWaitWorld(t)
	p := w.s.o.Paths
	w.s.ciLanes = config.DefaultMaxCILanesPerMachine
	said := func(facts ...string) int {
		return countLines(w.logged.String(), append(facts, "level=INFO", "changed", "max_ci_lanes_per_machine=")...)
	}
	read := func(what string, want, changes int) {
		t.Helper()
		w.s.readCap()
		w.s.readCap()
		if w.s.ciLanes != want || said() != changes {
			t.Errorf("%s: %d CI lanes, want %d; said %d changes, want %d\n%s", what, w.s.ciLanes, want, said(), changes, w.logged.String())
		}
	}
	read("as it was", 1, 0)
	setCILanes(t, p, 3)
	read("raised", 3, 1)
	setCap(t, p, 4)
	read("the other number changed", 3, 1)
	raw, err := os.ReadFile(p.Config())
	must(t, err)
	must(t, os.WriteFile(p.Config(), []byte("not a config"), 0o600))
	read("a config that is none", 3, 1)
	must(t, os.WriteFile(p.Config(), raw, 0o600))
	setCILanes(t, p, 2)
	read("lowered", 2, 2)
	if said("max_ci_lanes_per_machine=3", "was=1", "stops no gate that goes") != 1 || said("max_ci_lanes_per_machine=2", "was=3", "stops no gate that goes") != 1 {
		t.Errorf("a change is not said with the number, the one before, and what it stops:\n%s", w.logged.String())
	}
}

// At one tick one shadow at most starts for an account, whichever of its Builders
// it is of, since a second would go by the same reading of its usage; the next
// tick starts the next, and another account's starts beside the first.
func TestOneShadowAnAccountStartsAtATick(t *testing.T) {
	w := newWaitWorld(t)
	w.programOf("exec sleep 60")
	cfg, err := config.Read(w.s.o.Paths)
	must(t, err)
	cfg.Accounts[config.ServerAnthropic]["other"] = config.Account{Kind: config.AccountAPIKey, Secret: "OTHER_KEY"}
	must(t, config.Save(w.s.o.Paths, cfg))
	w.s.o.Secrets.Accounts["OTHER_KEY"] = "another-accounts-secret-0123"
	elsewhere, batch := builderOn(opus), w.ch.ShadowBatches[0]
	elsewhere.Account = "other"
	w.ch.Builders["g"], w.ch.Builders["h"] = elsewhere, builderOn(opus)
	for _, name := range []string{"g", "h"} {
		batch.Builder = name
		w.ch.ShadowBatches = append(w.ch.ShadowBatches, batch)
	}
	w.svc.Builders = append(w.svc.Builders, "h")
	mark := func(title, builder, runID string) *ticket.Ticket {
		tk, real := w.markedFor(title, "host-a", runID)
		w.mark(tk.ID, builder)
		w.step(tk.ID, real, ticket.StatusClaimed, ticket.StatusInReview)
		return tk
	}
	first := mark("the first", "c", "77777777-8888-4999-8aaa-bbbbbbbbbd01")
	second := mark("another Builder's on its account", "h", "77777777-8888-4999-8aaa-bbbbbbbbbd02")
	third := mark("another account's", "g", "77777777-8888-4999-8aaa-bbbbbbbbbd03")
	going := func(tk *ticket.Ticket) bool { return w.s.children.RunningShadow(tk.ID) }
	w.tick()
	if !going(first) || going(second) || !going(third) || strings.Contains(w.logged.String(), "ticket="+second.ID) || len(w.said(second.ID)) != 0 {
		t.Errorf("at the first tick: the first goes %v, the second %v, said %q\n%s", going(first), going(second), w.said(second.ID), w.logged.String())
	}
	w.tick()
	if !going(second) {
		t.Errorf("at the second tick the second did not start\n%s", w.logged.String())
	}
	w.s.children.signal(syscall.SIGKILL)
	w.awaitEnds()
}
