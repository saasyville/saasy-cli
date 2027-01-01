package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// hours writes a config whose after hours are from start to end.
func (w *nightWorld) hours(start, end string) {
	w.t.Helper()
	must(w.t, os.MkdirAll(filepath.Dir(w.p.Config()), 0o700))
	must(w.t, os.WriteFile(w.p.Config(), []byte("schema_version = 1\n[after_hours]\nstart = \""+start+"\"\nend = \""+end+"\"\n"), 0o600))
}

// duringTheRead has change happen while the charter is read for the work.
func (w *nightWorld) duringTheRead(change func(w *nightWorld)) {
	open := w.opens
	w.opens = func() (*charter.Charter, error) { change(w); return open() }
}

// listsNone is a charter that lists no job for after hours.
func listsNone() (*charter.Charter, error) { return &charter.Charter{Project: "p"}, nil }

// The read of the charter asks its origin and can take a while. What this
// machine holds is asked again after it, so that nothing that came up
// meanwhile finds a piece started.
func TestWhatComesUpWhileTheCharterIsReadHoldsTheStartBack(t *testing.T) {
	inside := map[string]nightHold{
		"other hours in the config": {func(w *nightWorld) { w.hours("12:00", "14:00") }, holdHours, 1},
	}
	holds := nightHolds()
	for _, name := range []string{
		"the day", "the last half hour", "the machine's pause", "a pause that does not read", "the project's pause", "a stale program", "a lease run out",
		"a run of the daemon's", "a run whose lock cannot be judged", "run locks that cannot be listed",
		"nights that do not read", "a failure not told", "the lock held", "a lock that cannot be looked at",
		"a gate that goes, of another project", "a gate that waits while a CI lane is free", "another check with every CI lane", "CI lanes that cannot be looked at",
		"the lock held while a gate goes", "another check with every CI lane and the lock", "another check beside a lock that cannot be looked at",
	} {
		hold, known := holds[name]
		if !known {
			t.Fatalf("no hold is named %q", name)
		}
		inside[name] = nightHold{hold.hinder, hold.want, 1}
	}
	for name, hold := range inside {
		t.Run(name, func(t *testing.T) {
			hinder := hold.hinder
			hold.hinder = func(w *nightWorld) { w.duringTheRead(hinder) }
			newNightWorld(t).holdsBack(hold)
		})
	}
	t.Run("the request taken back", func(t *testing.T) {
		w := newNightWorld(t)
		w.clk.Advance(9 * time.Hour)
		must(t, w.s.lease.Renew(t.Context()))
		w.asks("a-person")
		w.holdsBack(nightHold{func(w *nightWorld) {
			w.duringTheRead(func(w *nightWorld) { must(t, run.ClearAfterHoursRequest(w.p, "p")) })
		}, holdHours, 1})
	})
}

// A project whose charter lists no job has it read once a night for that, and
// is warned of nothing about after hours, whatever is wrong with what the work
// would read. The next night asks again, and a read of the charter that the
// daemon makes for something else is heard too.
func TestAProjectThatListsNoJobIsLeftAloneForTheNight(t *testing.T) {
	w := newNightWorld(t)
	lists := w.opens
	w.opens = listsNone
	w.hours("02:00", "06:00")
	w.tick()
	if w.s.after.held != holdUnlisted || w.reads != 1 {
		t.Fatalf("at the night's first tick the work is held back by %q with %d reads", w.s.after.held, w.reads)
	}
	w.hours("12:00", "no time")
	must(t, os.MkdirAll(filepath.Dir(w.p.FailToPassNights("p")), 0o700))
	must(t, os.WriteFile(w.p.FailToPassNights("p"), []byte("{"), 0o600))
	w.goesTo(time.Date(2026, 10, 8, 5, 0, 0, 0, time.UTC))
	if w.s.after.held != holdUnlisted {
		t.Errorf("later that night the work is held back by %q", w.s.after.held)
	}
	w.goesTo(time.Date(2026, 10, 9, 1, 50, 0, 0, time.UTC))
	if warned := countLines(w.logged.String(), "level=WARN", "after hours") + countLines(w.logged.String(), "level=WARN", "after-hours"); w.reads != 1 || warned != 0 {
		t.Errorf("up to the next night the charter was read %d times, and %d warnings are of after hours\n%s", w.reads, warned, w.logged.String())
	}
	w.hours("02:00", "06:00")
	must(t, os.Remove(w.p.FailToPassNights("p")))
	w.goesTo(time.Date(2026, 10, 9, 3, 0, 0, 0, time.UTC))
	if w.reads != 2 {
		t.Errorf("in the next night's first hour the charter was read %d times in all, want 2", w.reads)
	}

	w.opens = lists
	_, err := w.s.openCharter(t.Context())
	must(t, err)
	w.clk.Advance(Tick)
	w.starts()
}

// The merges are counted as a piece starts, and where nothing was left before:
// with records that cannot be counted, only those looks say so.
func TestTheMergesAreCountedOnlyAsAPieceStartsOrWhereNothingWasLeft(t *testing.T) {
	for name, row := range map[string]struct {
		hinder func(w *nightWorld)
		want   afterHoursHold
		reads  int
	}{
		"a start":                      {func(*nightWorld) {}, holdMerges, 1},
		"nothing left":                 {func(w *nightWorld) { w.s.nightNow(); w.s.after.nothingLeft = true }, holdMerges, 0},
		"the day":                      {func(w *nightWorld) { w.clk.Advance(9 * time.Hour) }, holdHours, 0},
		"a charter that lists nothing": {func(w *nightWorld) { w.opens = listsNone }, holdUnlisted, 1},
		"a pause as the charter is read": {func(w *nightWorld) {
			w.duringTheRead(func(w *nightWorld) {
				must(w.t, run.SetAfterHoursPause(w.p, run.Pause{By: "mayor", At: w.clk.Now()}))
			})
		}, holdPause, 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newNightWorld(t)
			must(t, w.svc.Index.Close())
			w.holdsBack(nightHold(row))
		})
	}
}

// machinesOwnZone has the daemon and its commands read the zone from the
// machine's own file, one of the test's at path, and go by the test's clock.
func (w *nightWorld) machinesOwnZone() (path string) {
	w.t.Helper()
	wasNow, wasZone, wasFile, wasLocal := localNow, machineZone, config.ZoneFile, time.Local
	w.t.Cleanup(func() { localNow, machineZone, config.ZoneFile, time.Local = wasNow, wasZone, wasFile, wasLocal })
	path = filepath.Join(w.t.TempDir(), "localtime")
	localNow, machineZone, config.ZoneFile = w.clk.Now, config.MachineZone, path
	w.s.o.localNow = nil
	w.t.Setenv("TZ", "")
	must(w.t, os.Unsetenv("TZ"))
	return path
}

// The hours are of the zone the machine has at each look, and not of the one
// it had as the daemon started. While the zone cannot be read the last one
// holds, which is said once. A TZ given to the daemon decides nothing beside
// the machine's own file, and decides where there is none.
func TestTheAfterHoursGoByTheZoneTheMachineHasNow(t *testing.T) {
	w := newNightWorld(t)
	zoneFile, zoneBytes := w.machinesOwnZone(), testutil.ZoneBytes
	moves := func(text []byte) { must(t, os.WriteFile(zoneFile, text, 0o600)) }
	offset := func() string { return w.s.localTime().Format("-07:00") }

	if got := w.s.localTime().Location(); got != time.Local {
		t.Errorf("with no zone read yet the hours are of %s", got)
	}
	moves(zoneBytes("WEST", -5*time.Hour))
	if w.tick(); w.s.after.held != holdHours {
		t.Errorf("at 22:00 of the machine's zone the work is held back by %q", w.s.after.held)
	}
	moves(zoneBytes("EAST", time.Hour))
	w.ends(w.starts())
	if got := w.startedFor(); got != "2026-10-08T02:00:00+01:00" {
		t.Errorf("in the zone the machine was carried to the night is %s", got)
	}

	before := countLines(w.logged.String(), "level=WARN", zoneFile)
	moves([]byte("no zone"))
	for range 3 {
		if got := offset(); got != "+01:00" {
			t.Errorf("with a zone that cannot be read the time is of %s", got)
		}
	}
	if said := countLines(w.logged.String(), "level=WARN", zoneFile) - before; said != 1 {
		t.Errorf("a zone that cannot be read was said %d times\n%s", said, w.logged.String())
	}
	moves(zoneBytes("FAR", 2*time.Hour))
	if got := offset(); got != "+02:00" {
		t.Errorf("once the zone reads again the time is of %s", got)
	}
	t.Setenv("TZ", "UTC")
	if got := offset(); got != "+02:00" {
		t.Errorf("with a TZ given beside the machine's own zone the time is of %s", got)
	}
	must(t, os.Remove(zoneFile))
	if got := w.s.localTime().Location(); got != time.Local {
		t.Errorf("with a TZ given and no zone of the machine's own the time is of %s", got)
	}
}

// A night has one end for the daemon and for the commands, though the shell that
// one of the two was started from, and that one alone, has a TZ.
func TestACommandAndTheDaemonGiveANightOneEndThoughOneAloneHasATZ(t *testing.T) {
	for _, given := range []string{"the command", "the daemon"} {
		w := newNightWorld(t)
		p := config.Paths{Root: testutil.TempHome(t)}
		must(t, config.Save(p, &config.Config{SchemaVersion: config.SchemaVersion}))
		file := w.machinesOwnZone()
		// The command's clock is the real one. It is midday by the machine's own
		// zone, so that no night begins or ends between the two looks.
		localNow = time.Now
		offset := time.Duration(12-time.Now().UTC().Hour()) * time.Hour
		must(t, os.WriteFile(file, testutil.ZoneBytes("HERE", offset), 0o600))
		in := func(who string) {
			zone := offset
			if must(t, os.Unsetenv("TZ")); who == given {
				zone -= 5 * time.Hour
				t.Setenv("TZ", "Else/Where")
			}
			time.Local = time.FixedZone("LOCAL", int(zone/time.Second))
		}
		in("the command")
		_, warned, err := afterHoursCommand(t, "pause", "--tonight")
		must(t, err)
		pause, err := run.ReadAfterHoursPause(p, time.Now())
		must(t, err)
		raw, _, err := afterHoursCommand(t, "status", "--json")
		var st AfterHoursStatus
		must(t, errors.Join(err, json.Unmarshal([]byte(raw), &st)))
		in("the daemon")
		end := w.s.o.AfterHours.OnOrNext(w.s.localTime()).End
		if pause == nil || !pause.Until.Equal(end) || !st.Hours.Night.End.Equal(end) || warned != "" {
			t.Errorf("with a TZ given to %s alone the daemon ends the night at %s, the pause %+v, and the status %s; warned %q", given, end, pause, st.Hours.Night.End, warned)
		}
	}
}

// A lock that cannot be looked at is said once to hold the work back, beside the
// line that no run waits for it, and again once it could be looked at in
// between. Of a project that lists no job, by the charter as this machine holds
// it, nothing is said of its work. That charter is read once a tick while the
// lock cannot be looked at, and at no other, and no look asks its origin.
func TestALockThatCannotBeLookedAtIsSaidOnceToHoldTheWorkBackWhereItIsListed(t *testing.T) {
	broken := func() (*charter.Charter, error) { return nil, errors.New("no charter here") }
	for name, row := range map[string]struct {
		held func() (*charter.Charter, error)
		said int
	}{"listed": {nil, 1}, "a charter that does not read here": {broken, 1}, "not listed": {listsNone, 0}} {
		w := newNightWorld(t)
		if row.held == nil {
			row.held = w.opens
		}
		here := 0
		w.s.charterAsHeld = func(context.Context) (*charter.Charter, error) { here++; return row.held() }
		path := w.p.FailToPassLock()
		must(t, os.Mkdir(path, 0o700))
		said := func() int { return countLines(w.logged.String(), "level=WARN", "no after-hours work starts", path) }
		for range 3 {
			w.tick()
			w.clk.Advance(Tick)
		}
		if said() != row.said || countLines(w.logged.String(), "level=WARN", "no run waits for it", path) != 1 || w.s.after.held != holdLockUnread || w.reads != 0 || here != 3 {
			t.Errorf("%s: said %d times, want %d, held back by %q after %d reads at origin and %d here\n%s", name, said(), row.said, w.s.after.held, w.reads, here, w.logged.String())
		}
		if got := w.wroteOfTheWork(); row.said == 1 && (got == nil || got.HeldBack == nil || !strings.Contains(got.HeldBack.Fault, path)) {
			t.Errorf("%s: the daemon wrote %+v", name, got)
		}
		if name != "listed" {
			continue
		}
		must(t, os.Remove(path))
		w.answers(run.FailToPassWorked{Did: run.DidCheck})
		w.ends(w.starts())
		w.tick()
		if here != 3 {
			t.Errorf("with a lock that can be looked at the charter here was read %d times more", here-3)
		}
		must(t, os.Mkdir(path, 0o700))
		w.clk.Advance(Tick)
		if w.tick(); said() != 2 {
			t.Errorf("once it could be looked at in between it is said %d times in all\n%s", said(), w.logged.String())
		}
	}
}

// A piece that goes on as the hours end is let finish: it gets no signal, and
// its answer is taken as any other's.
func TestAPieceGoesOnPastTheEndOfTheHoursAndItsAnswerIsTaken(t *testing.T) {
	w := newNightWorld(t)
	w.clk.Advance(2*time.Hour + 20*time.Minute)
	w.put("going", "")
	w.answers(run.FailToPassWorked{Did: run.DidNothing, Why: run.HinderedRecords, Reason: "disk full"})
	p := w.starts()
	release := holdCheckLock(t, w.p, holderLine(t, run.FailToPassHolder{Project: "p", Work: run.WorkCheck, Ticket: "ex-1111111", Process: p.pid, Since: w.clk.Now(), Until: w.clk.Now().Add(3 * time.Hour)}))
	for end := time.Date(2026, 10, 8, 7, 0, 0, 0, time.UTC); w.clk.Now().Before(end); w.clk.Advance(5 * time.Minute) {
		w.tick()
	}
	if p.hasEnded() || !p.stopped.IsZero() || w.noted("term") != "" {
		t.Fatalf("an hour past the end of the hours the piece was stopped at %s, and noted %q\n%s", p.stopped, w.noted("term"), w.logged.String())
	}
	release()
	w.ends(p)
	w.clk.Advance(Tick)
	w.tick()
	if got := w.wroteOfTheWork(); w.noted("term") != "" || got == nil || got.CouldDoNothing == nil || got.CouldDoNothing.Reason != "disk full" || got.HeldBack == nil || got.HeldBack.Why != holdHours {
		t.Errorf("after the piece's answer the daemon wrote %+v\n%s", got, w.logged.String())
	}
}

// No piece starts in the last 30 minutes of the hours, unless a person asked
// for the work.
func TestOnlyARequestLetsAPieceStartInTheLastHalfHourOfTheHours(t *testing.T) {
	for _, past := range []time.Duration{150 * time.Minute, 179 * time.Minute} {
		w := newNightWorld(t)
		w.clk.Advance(past)
		w.tick()
		if w.s.children.piece() != nil || w.s.after.held != holdLate {
			t.Errorf("at %s, not asked for, the work is held back by %q", w.clk.Now(), w.s.after.held)
		}
		w.asks("a-person")
		w.ends(w.starts())
		if got := w.startedFor(); got != "2026-10-08T02:00:00Z" {
			t.Errorf("at %s the piece asked for is of the night %s", w.clk.Now(), got)
		}
	}
}

// findsTaken has a piece a minute find the lock taken, for minutes, and gives
// how often that was warned of so far.
func (w *nightWorld) findsTaken(minutes int) int {
	w.t.Helper()
	for range minutes {
		w.ended(&run.FailToPassWorked{Did: run.DidWait}, "")
		w.clk.Advance(Tick)
	}
	return countLines(w.logged.String(), "level=WARN", "lock="+w.p.FailToPassLock(), "lsof")
}

// The attempts that find the lock taken are counted within one night, and from
// anew after a tick in which something else held the work back. The tick left
// free after a piece holds back nothing of the kind.
func TestTheWarningOfATakenLockCountsOneNightWithNothingElseInTheWay(t *testing.T) {
	for name, row := range map[string]struct {
		between func(w *nightWorld)
		warned  int
	}{
		"nothing":        {func(*nightWorld) {}, 1},
		"the next night": {func(w *nightWorld) { w.clk.Advance(24 * time.Hour) }, 0},
		"the tick left free": {func(w *nightWorld) {
			w.s.after.endedAt = w.clk.Now()
			w.tick()
			w.s.after.endedAt = time.Time{}
		}, 1},
		"a tick with the project paused": {func(w *nightWorld) {
			_, err := w.svc.Pause(w.t.Context(), "away")
			must(w.t, err)
			w.tick()
			_, err = w.svc.Unpause(w.t.Context())
			must(w.t, err)
		}, 0},
		"a tick with a run going": {func(w *nightWorld) {
			end := goingChild(w.t, w.s, "ex-0000001", "c")
			w.tick()
			end()
		}, 0},
		"a tick whose pull did not reach origin": {func(w *nightWorld) {
			pull := pullAtTick
			defer func() { pullAtTick = pull }()
			pullAtTick = localPull
			w.tick()
		}, 0},
		"a piece that got no CI lanes": {func(w *nightWorld) { w.ended(&run.FailToPassWorked{Did: run.DidYield}, "") }, 0},
	} {
		t.Run(name, func(t *testing.T) {
			w := newNightWorld(t)
			if n := w.findsTaken(6); n != 0 {
				t.Fatalf("after six minutes it was warned of %d times", n)
			}
			row.between(w)
			if p := w.s.children.piece(); p != nil {
				t.Fatal("a piece started in between")
			}
			if n := w.findsTaken(6); n != row.warned {
				t.Errorf("after six minutes more it was warned of %d times, want %d\n%s", n, row.warned, w.logged.String())
			}
		})
	}
}

// Why a machine test or a check ended as it did is logged beside its end, as
// another program's words: on one line, with no control character, and cut.
func TestWhyAPiecesWorkEndedIsLoggedBesideItsEnd(t *testing.T) {
	w := newNightWorld(t)
	reason := "disk full\non " + string(rune(0x1b)) + "[31mhost-a " + strings.Repeat("x", 2*maxLineSaid)
	for end, worked := range map[string]run.FailToPassWorked{
		"machine_test=": {Did: run.DidMachineTest, Machine: &run.FailToPassMachineResult{End: run.MachineTestNone, Reason: reason}},
		"check=":        {Did: run.DidCheck, Ticket: "ex-1111111", Check: &run.FailToPassResult{End: run.FailToPassMachine, Reason: reason}},
	} {
		w.ended(&worked, "")
		lines := slices.DeleteFunc(strings.Split(w.logged.String(), "\n"), func(line string) bool { return !strings.Contains(line, " "+end) })
		if len(lines) != 1 || !strings.Contains(lines[0], "disk full") || !strings.Contains(lines[0], "host-a") || strings.ContainsRune(lines[0], 0x1b) || len(lines[0]) > maxLineSaid+500 {
			t.Errorf("%s the reason is logged as %q", end, lines)
		}
	}
	w.ended(&run.FailToPassWorked{Did: run.DidMachineTest, Machine: &run.FailToPassMachineResult{End: run.MachineTestPassed}}, "")
	if n := countLines(w.logged.String(), "machine_test_why="); n != 1 {
		t.Errorf("%d lines give a reason of a machine test, want the one that had one", n)
	}
}

// The tick that finds a piece ended is the one left free after it, though it
// comes long after the end, as on a machine that slept.
func TestATickLongAfterAPiecesEndIsStillTheOneLeftFree(t *testing.T) {
	w := newNightWorld(t)
	w.answers(run.FailToPassWorked{Did: run.DidCheck})
	w.ends(w.starts())
	w.clk.Advance(time.Hour)
	if w.tick(); w.s.after.held != holdTick || w.s.children.piece() != nil {
		t.Errorf("an hour after the end the work is held back by %q", w.s.after.held)
	}
	w.starts()
}

// A second stop of the daemon, which exits at once and waits for nothing, gives
// the piece that goes the stop signal, and so its own way to end.
func TestASecondStopOfTheDaemonGivesAPieceTheStopSignal(t *testing.T) {
	w := newNightWorld(t)
	w.put("going", "")
	p := w.starts()
	stop := make(chan os.Signal, 2)
	stop <- os.Interrupt
	stop <- syscall.SIGTERM
	exited := 0
	handleSignals(nil, stop, nil, w.s.children.KillAll, func(int) { exited++ }, w.s.log)
	await(t, w.logged, "the piece's end", p.hasEnded)
	if exited != 1 || w.noted("term") == "" {
		t.Errorf("the daemon exited %d times, and the piece noted %q", exited, w.noted("term"))
	}
}

// A command that a piece started and that outlives it holds the piece's pipes
// open. They are let go of, and the piece has ended with what it answered.
func TestPipesHeldOpenAfterAPiecesEndAreLetGoOf(t *testing.T) {
	was := pieceDrain
	t.Cleanup(func() { pieceDrain = was })
	pieceDrain = 200 * time.Millisecond
	w := newNightWorld(t)
	w.put("leaves", "")
	w.put("going", "")
	w.answers(run.FailToPassWorked{Did: run.DidCheck})
	p := w.starts()
	t.Cleanup(func() { _ = syscall.Kill(-p.pid, syscall.SIGKILL) })
	w.ends(p)
	if p.worked == nil || p.worked.Did != run.DidCheck {
		t.Errorf("the piece's answer is read as %+v, %q", p.worked, p.why)
	}
	if err := syscall.Kill(-p.pid, 0); err != nil {
		t.Errorf("nothing outlived the piece: %v", err)
	}
}

// The pause of after hours holds the next piece back alone: the one that goes
// is given no stop signal and finishes, and what was found is told.
func TestUnderThePauseAPieceThatGoesFinishesAndWhatWasFoundIsTold(t *testing.T) {
	w := newNightWorld(t)
	w.put("going", "")
	w.answers(run.FailToPassWorked{Did: run.DidCheck})
	p := w.starts()
	must(t, run.SetAfterHoursPause(w.p, run.Pause{By: "mayor", At: w.clk.Now()}))
	for range 3 {
		w.clk.Advance(Tick)
		w.tick()
	}
	if p.hasEnded() || !p.stopped.IsZero() {
		t.Fatalf("the pause ended the piece that went\n%s", w.logged.String())
	}
	w.judged("finding", 3, run.FailToPassFinding)
	w.ends(p)
	if p.worked == nil || p.worked.Did != run.DidCheck || w.noted("term") != "" {
		t.Errorf("the piece answered %+v, and noted %q", p.worked, w.noted("term"))
	}
	for range 4 {
		w.tick()
		w.clk.Advance(Tick)
	}
	if want := []string{"comment finding", "note finding"}; !slices.Equal(w.wrote, want) || w.s.after.held != holdPause || w.s.children.piece() != nil {
		t.Errorf("under the pause %q was told, want %q, and the next piece is held back by %q", w.wrote, want, w.s.after.held)
	}
}
