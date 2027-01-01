package daemon

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The machine's CI lanes as the after-hours work meets them, and what is said of
// the looks that hold a start back where they fail.

// gate asks for the machine's one CI lane, as the gate of another project's run.
func (w *nightWorld) gate() (*lanes.CITurn, *lanes.CILane) {
	w.t.Helper()
	turn := lanes.NewCITurn(w.p, lanes.CIRealRun, lanes.PlaceHolder{Project: "other", Ticket: "ex-0000001", PID: os.Getpid(), Since: w.clk.Now()})
	lane, _, err := turn.Take(1)
	must(w.t, err)
	return turn, lane
}

func (w *nightWorld) gateGoes() *lanes.CILane {
	w.t.Helper()
	_, lane := w.gate()
	if lane == nil {
		w.t.Fatal("the gate got no CI lane")
	}
	w.t.Cleanup(func() { lane.Close() })
	return lane
}

func (w *nightWorld) gateWaits() *lanes.CITurn {
	w.t.Helper()
	turn, lane := w.gate()
	if lane != nil {
		w.t.Fatal("the gate got a CI lane")
	}
	w.t.Cleanup(func() { _ = turn.Leave() })
	return turn
}

// checkGoes takes every CI lane, as another project's check does.
func (w *nightWorld) checkGoes() {
	w.t.Helper()
	every, found, err := lanes.TakeEveryCILane(w.p, lanes.PlaceHolder{Project: "other", PID: os.Getpid(), Since: w.clk.Now()})
	if every == nil {
		w.t.Fatalf("the check got no CI lanes: %+v, %v", found, err)
	}
	w.t.Cleanup(func() { every.Close() })
}

// laneFiles is every file and folder of the CI lanes, with what each holds.
func (w *nightWorld) laneFiles() map[string]string {
	w.t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(w.p.CILanes(), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			files[path] = "a folder"
			return err
		}
		raw, err := os.ReadFile(path)
		files[path] = string(raw)
		return err
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		w.t.Fatal(err)
	}
	return files
}

// The daemon's look at the CI lanes leaves them as they were: it makes none where
// none was ever taken, and removes no entry of a run that ended.
func TestTheDaemonsLookAtTheCILanesChangesNoneOfTheirFiles(t *testing.T) {
	w := newNightWorld(t)
	w.ends(w.starts())
	if _, err := os.Lstat(w.p.RunPlaces()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a look where no lane was ever taken made their folder: %v", err)
	}

	w = newNightWorld(t)
	w.gateGoes()
	w.gateWaits()
	must(t, os.WriteFile(w.p.CIQueueEntry(int(lanes.CIRealRun), 9), nil, 0o600))
	before := w.laneFiles()
	w.s.startAfterHours(t.Context())
	if after := w.laneFiles(); w.s.after.held != holdGate || !maps.Equal(before, after) {
		t.Errorf("held back by %q, the look left %v of %v", w.s.after.held, after, before)
	}
}

// The status says in words that a gate holds the work back, or another check that
// has every lane, with the machine's lock or without it, and that whether the lanes
// are free is not known, with why.
func TestTheStatusSaysWhatTheCILanesHoldBack(t *testing.T) {
	check := []string{"another check of merged tests", "every CI lane"}
	for name, says := range map[string][]string{
		"a gate that goes, of another project":                 {"a gate", "runs its commands", "waits for a CI lane"},
		"another check with every CI lane":                     check,
		"another check with every CI lane and the lock":        check,
		"another check beside a lock that cannot be looked at": check,
		"CI lanes that cannot be looked at":                    {"whether the CI lanes are free", "not known", "not a plain file"},
	} {
		w := newNightWorld(t)
		w.serving("p")
		nightHolds()[name].hinder(w)
		w.tick()
		_, text := w.says(w.looks(), "p")
		testutil.SaysEach(t, name, logLine(text, "held back:"), says...)
	}
}

// A piece that got no CI lanes is no failure: the wait after pieces that could do
// nothing is over, and begins anew.
func TestAPieceThatGotNoCILanesIsNoFailure(t *testing.T) {
	w := newNightWorld(t)
	hindered := &run.FailToPassWorked{Did: run.DidNothing, Why: run.HinderedLanes, Reason: "disk full"}
	w.ended(hindered, "")
	if got := w.ended(hindered, ""); got != 2*afterNothing {
		t.Fatalf("after a second hindrance the next waits %s", got)
	}
	if got := w.ended(&run.FailToPassWorked{Did: run.DidYield}, ""); got != 0 || w.s.after.nothingLeft || w.s.after.failures != 0 {
		t.Errorf("after a piece that got no lanes the next waits %s, and the night has %d failures, nothing left %v", got, w.s.after.failures, w.s.after.nothingLeft)
	}
	if got := w.ended(hindered, ""); got != afterNothing {
		t.Errorf("after the next hindrance the next waits %s", got)
	}
}

// A look that fails at each of three ticks is said once, and holds the work back at
// each, or what the status says in its place does. Of the CI lanes, which every
// project shares, a project that lists no job says nothing, and one that lists one
// says the failure again once a look between the two has worked.
func TestALookThatFailedIsSaidOnceWhileItFails(t *testing.T) {
	lanesUnseen := func(w *nightWorld) {
		must(w.t, errors.Join(os.RemoveAll(w.p.CILanesLock()), os.MkdirAll(w.p.CILanesLock(), 0o700)))
	}
	for name, row := range map[string]struct {
		breaks func(w *nightWorld)
		msg    string
		want   afterHoursHold
		said   int
	}{
		"the charter": {func(w *nightWorld) {
			w.opens = func() (*charter.Charter, error) { return nil, errors.New("no network") }
		}, "the charter could not be opened; no after-hours work starts", holdCharter, 1},
		"the run locks":          {nightHolds()["run locks that cannot be listed"].hinder, "run locks could not be listed; no after-hours work starts", holdRunUnread, 1},
		"the file of the nights": {nightHolds()["nights that do not read"].hinder, "file of the nights could not be read; no after-hours work starts", holdNights, 1},
		"the merges":             {func(w *nightWorld) { must(w.t, w.svc.Index.Close()) }, "the merges in the records could not be counted", holdMerges, 1},
		"the pause": {func(w *nightWorld) {
			w.put("file", "")
			w.s.o.Paths.Root = filepath.Join(w.record, "file")
		}, "whether after hours is paused could not be looked at", holdPauseUnread, 1},
		"the config": {func(w *nightWorld) {
			w.clk.Advance(9 * time.Hour)
			w.hours("12:00", "no time")
		}, "the machine's config could not be read; the after hours are those read last", holdHours, 1},
		"the CI lanes": {lanesUnseen, "the machine's CI lanes could not be looked at; no after-hours work starts", holdLanesUnread, 1},
		"the CI lanes, with no job listed": {func(w *nightWorld) {
			lanesUnseen(w)
			w.s.charterAsHeld = func(context.Context) (*charter.Charter, error) { return listsNone() }
		}, "CI lanes", holdLanesUnread, 0},
		"the CI lanes, beside the lock held": {func(w *nightWorld) {
			holdCheckLock(w.t, w.p, "")
			lanesUnseen(w)
		}, "the machine's CI lanes could not be looked at; no after-hours work starts", holdLocked, 1},
		"the lock, beside another check": {nightHolds()["another check beside a lock that cannot be looked at"].hinder,
			"lock of the fail-to-pass check could not be looked at; no after-hours work starts", holdOtherCheck, 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newNightWorld(t)
			row.breaks(w)
			for range 3 {
				w.s.startAfterHours(t.Context())
				if w.s.after.held != row.want {
					t.Errorf("held back by %q, want %q", w.s.after.held, row.want)
				}
				w.clk.Advance(Tick)
			}
			if n := countLines(w.logged.String(), "level=WARN", row.msg); n != row.said {
				t.Errorf("said %d times, want %d\n%s", n, row.said, w.logged.String())
			}
			if name != "the CI lanes" {
				return
			}
			// A gate goes, so that the look that works starts no piece.
			must(t, os.Remove(w.p.CILanesLock()))
			w.gateGoes()
			for _, want := range []afterHoursHold{holdGate, row.want} {
				w.s.startAfterHours(t.Context())
				if w.s.after.held != want {
					t.Errorf("held back by %q, want %q", w.s.after.held, want)
				}
				row.breaks(w)
			}
			if n := countLines(w.logged.String(), "level=WARN", row.msg); n != row.said+1 {
				t.Errorf("after a look that worked it was said %d times in all, want %d\n%s", n, row.said+1, w.logged.String())
			}
		})
	}
}

// A piece that never takes the machine's lock is stopped ten minutes after its own
// start, and not before.
func TestAPieceThatNeverTakesTheLockIsStoppedTenMinutesAfterItsStart(t *testing.T) {
	w := newNightWorld(t)
	w.put("going", "")
	p := w.starts()
	w.clk.Advance(10*time.Minute - time.Second)
	if w.tick(); !p.stopped.IsZero() {
		t.Fatalf("stopped before its ten minutes were over\n%s", w.logged.String())
	}
	w.clk.Advance(time.Second)
	w.tick()
	await(t, w.logged, "the piece's end", p.hasEnded)
	if p.stopped.IsZero() || p.killed || w.noted("term") == "" {
		t.Errorf("at ten minutes it was stopped at %s, killed %v, and noted %q", p.stopped, p.killed, w.noted("term"))
	}
}
