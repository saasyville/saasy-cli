package run

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The CI lanes that a call of the fail-to-pass check takes, and the gates that it
// goes beside none of.

// A call has every CI lane before it asks for the machine's lock, through its look
// at the merged tickets and its commands, and has given them back once it returns,
// though a program that it started goes on. It runs alone: it replaces how the lock
// is waited for.
func TestACallHasEveryCILaneFromBeforeTheLockUntilItReturns(t *testing.T) {
	m := working(t)
	m.merge(1, 10, nil)
	var held []string
	sees := func(when string) {
		if !laneFree(t, m.f.Paths) {
			held = append(held, when)
		}
	}
	wait := lockWait
	t.Cleanup(func() { lockWait = wait })
	release := heldLock(t, m.f.Paths, "")
	lockWait = func() { sees("the lock"); release() }
	look := m.f.lookOnBase
	m.f.lookOnBase = func(ctx context.Context, repo gate.Repo, c vcs.Collected) (gate.BaseLook, error) {
		sees("the look")
		return look(ctx, repo, c)
	}
	passes := m.onTip
	m.onTip = func(ctx context.Context, spec gate.Spec) (gate.MachineReport, error) {
		sees("the commands")
		left := exec.Command("/bin/sleep", "60")
		noError(t, left.Start())
		t.Cleanup(func() { _ = left.Process.Kill(); _ = left.Wait() })
		return passes(ctx, spec)
	}
	m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
	if want := []string{"the lock", "the look", "the commands"}; !reflect.DeepEqual(held, want) {
		t.Errorf("the call had every CI lane at %q, want at %q", held, want)
	}
	if !laneFree(t, m.f.Paths) {
		t.Error("the call returned, and the CI lanes are held")
	}
}

// A call that finds a gate with a CI lane, or one that waits while a lane is free,
// or another call with them all, gets none. It tries them once, and touches neither
// the machine's lock, though that is held too, nor a file of the check's, nor the
// lanes and the queue. Once they are free the next call works. It runs alone: it
// replaces how the lock is waited for, and how the lanes are asked for.
func TestACallThatGetsNoCILanesTouchesNothing(t *testing.T) {
	wait, tries := lockWait, 0
	t.Cleanup(func() { lockWait, takeEveryCILane = wait, lanes.TakeEveryCILane })
	takeEveryCILane = func(p config.Paths, says lanes.PlaceHolder) (*lanes.EveryCILane, lanes.CILook, error) {
		tries++
		return lanes.TakeEveryCILane(p, says)
	}
	for name, stands := range map[string]func(t *testing.T, p config.Paths) (done func()){
		"a gate goes": func(t *testing.T, p config.Paths) func() {
			lane := laneHeld(t, p)
			return func() { lane.Close() }
		},
		"a gate waits while a lane is free": func(t *testing.T, p config.Paths) func() {
			lane := laneHeld(t, p)
			turn := lanes.NewCITurn(p, lanes.CIShadow, lanes.PlaceHolder{Project: "other", Ticket: "ex-0000002", PID: os.Getpid(), Since: time.Now()})
			if got, _, err := turn.Take(1); got != nil || err != nil {
				t.Fatal(got, err)
			}
			lane.Close()
			return func() { noError(t, turn.Leave()) }
		},
		"another call has them": func(t *testing.T, p config.Paths) func() {
			every, _, err := lanes.TakeEveryCILane(p, lanes.PlaceHolder{Project: "other", PID: os.Getpid(), Since: time.Now()})
			noError(t, err)
			return func() { noError(t, every.Close()) }
		},
	} {
		m := working(t)
		m.merge(1, 10, nil)
		done := stands(t, m.f.Paths)
		release, text := func() {}, ""
		for _, locked := range []bool{false, true} {
			if locked {
				text = anotherCall().line()
				release = heldLock(t, m.f.Paths, text)
			}
			lockWait = func() { t.Errorf("%s: the call asked for the lock", name) }
			before := m.tree()
			tries = 0
			if got := m.work(t.Context(), 1); !reflect.DeepEqual(got, FailToPassWorked{Did: DidYield}) || tries != 1 {
				t.Errorf("%s: the call did %+v after %d tries for the lanes, want %q after one", name, got, tries, DidYield)
			}
			if after := m.tree(); !reflect.DeepEqual(before, after) || len(m.specs) != 0 {
				t.Errorf("%s: it ran %d commands, and of %d paths left %d", name, len(m.specs), len(before), len(after))
			}
			if raw, err := os.ReadFile(m.f.Paths.FailToPassLock()); locked && (err != nil || string(raw) != text) {
				t.Errorf("%s: the lock's file holds %q, %v", name, raw, err)
			}
		}
		release()
		done()
		lockWait = wait
		m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
	}
}

// Gates that come while a piece of the check goes wait, though the machine has a
// lane for each, and say that the check has every one, and of which project: this
// one, or the other by its name, of which nothing reaches the records. They have
// their lanes once that piece has ended, and no piece starts before they are done.
func TestAGateThatComesWhileAPieceOfTheCheckGoesWaitsForThatPieceAlone(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	p := m.f.Paths
	nameLanes(t, p, 1)
	goes, end := make(chan bool), make(chan bool)
	passes := m.onTip
	m.onTip = func(ctx context.Context, spec gate.Spec) (gate.MachineReport, error) {
		goes <- true
		<-end
		return passes(ctx, spec)
	}
	piece := make(chan FailToPassWorked, 1)
	go func() { piece <- m.f.Work(t.Context(), aNight(1)) }()
	<-goes
	mine, other := newLaneRun(t, p, "proj", config.Limits{}), newLaneRun(t, p, "other", config.Limits{})
	other.a.own.Project = "other"
	first := mine.ask()
	mine.waits(t)
	nameLanes(t, p, 2)
	second := other.ask()
	other.waits(t)
	time.Sleep(5 * ciPoll)
	for of, r := range map[string]*laneRun{"this project": mine, "project proj": other} {
		if said := r.said.with("waits for a CI lane"); len(said) != 1 || !strings.Contains(said[0], "every one, by the check of merged tests of "+of) {
			t.Errorf("while the piece goes, the gate said %q; want that the check of %s has every lane", r.said.said, of)
		}
	}
	if len(first)+len(second) != 0 {
		t.Fatal("a gate has a lane while the piece goes")
	}
	raw, err := os.ReadFile(other.svc.Store.RunPath(boundRun))
	if err != nil || strings.Contains(string(raw), `"proj"`) || strings.Contains(string(raw), "merged tests") || !strings.Contains(string(raw), `"other"`) {
		t.Errorf("the records name the check's project, %v:\n%s", err, raw)
	}
	close(end)
	m.did(<-piece, DidMachineTest, "", string(MachineTestPassed))
	m.did(m.work(t.Context(), 1), DidYield, "", "")
	one, two := <-first, <-second
	noError(t, errors.Join(one.err, two.err))
	m.did(m.work(t.Context(), 1), DidYield, "", "")
	one.free()
	two.free()
	var next FailToPassWorked
	// A program that another test starts holds a copy of a lane for an instant.
	until(t, "the next piece goes", func() bool { next = m.work(t.Context(), 1); return next.Did != DidYield })
	m.did(next, DidCheck, nightTicket(1), string(FailToPassMet))
}
