package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

func noError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// laneGate asks for a CI lane as the gate does, after before, and runs commands
// under it. It passes then, and gives report where it got none.
type laneGate struct {
	before, commands func()
	report           gate.Report
}

func (g laneGate) Run(ctx context.Context, spec gate.Spec) (gate.Report, error) {
	if g.before != nil {
		g.before()
	}
	free, err := spec.Lane(ctx, gate.Job{Commands: 2, Limit: 42 * time.Minute})
	if err != nil {
		return g.report, err
	}
	defer free()
	if g.commands != nil {
		g.commands()
	}
	return gate.Report{Passed: true}, nil
}

// lines are what a run said or warned of, one call each.
type lines struct {
	mu   sync.Mutex
	said []string
}

func (l *lines) add(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.said = append(l.said, fmt.Sprintf(format, args...))
}

// with are the lines that hold text.
func (l *lines) with(text string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(l.said), func(line string) bool { return !strings.Contains(line, text) })
}

func until(t *testing.T, what string, so func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !so(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited in vain: %s", what)
		}
	}
}

// machine is a config root whose config names a number of CI lanes.
func machine(t *testing.T, lanes int) config.Paths {
	t.Helper()
	p := config.Paths{Root: t.TempDir()}
	nameLanes(t, p, lanes)
	return p
}

func nameLanes(t *testing.T, p config.Paths, lanes int) {
	t.Helper()
	cfg := config.Default()
	cfg.Daemon.MaxCILanesPerMachine = lanes
	noError(t, config.Save(p, cfg))
}

// laneHeld is the machine's one CI lane, held by a job of another project's.
func laneHeld(t *testing.T, p config.Paths) *lanes.CILane {
	t.Helper()
	lane, _, err := lanes.NewCITurn(p, lanes.CIRealRun, lanes.PlaceHolder{Project: "other", Ticket: "ex-0000001", PID: os.Getpid(), Since: time.Now()}).Take(1)
	if err != nil || lane == nil {
		t.Fatalf("the lane to hold: %v, %v", lane, err)
	}
	return lane
}

// laneFree reports whether a job would get the machine's one CI lane now.
func laneFree(t *testing.T, p config.Paths) bool {
	t.Helper()
	turn := lanes.NewCITurn(p, lanes.CIShadow, lanes.PlaceHolder{Project: "other", Ticket: "ex-0000002", PID: os.Getpid(), Since: time.Now()})
	lane, _, err := turn.Take(1)
	noError(t, err)
	if lane == nil {
		noError(t, turn.Leave())
		return false
	}
	lane.Close()
	return true
}

// untilFree waits for the lane to be free: a program that another test starts
// holds a copy of it for an instant after it was given back.
func untilFree(t *testing.T, p config.Paths) {
	t.Helper()
	until(t, "the lane is given back", func() bool { return laneFree(t, p) })
}

// laneRun is a run at its gate on a machine, with a clock on the wall that a
// test moves.
type laneRun struct {
	d            *Driver
	a            *attempt
	svc          *ticket.Service
	own          config.Paths
	said, warned lines
	passed       atomic.Int64
	reads        atomic.Int32
}

func newLaneRun(t *testing.T, p config.Paths, project string, limits config.Limits) *laneRun {
	t.Helper()
	svc, a, own := blockedAt(t)
	r := &laneRun{a: a, svc: svc, own: own}
	limits = limits.WithDefaults()
	ctx, cancel, err := bound(t.Context(), time.Now(), &ticket.Ticket{ID: a.rec.Ticket, To: "api"}, limits)
	noError(t, err)
	t.Cleanup(cancel)
	a.ctx, a.stop = context.WithCancelCause(ctx)
	a.rec.Limits, a.limit, a.warn = &limits, limits.RunTimeout, r.warned.add
	a.now = func() time.Time {
		r.reads.Add(1)
		return a.rec.StartedAt.Add(time.Duration(r.passed.Load()))
	}
	r.d = &Driver{Paths: p, Project: project, Config: config.Default(), Say: r.said.add}
	return r
}

func (r *laneRun) pass(d time.Duration) { r.passed.Add(int64(d)) }

// tryEnds waits for the end of the try that is due or goes on. No try reads the
// run's clock but as it begins, so the fourth reading from here is after one.
func (r *laneRun) tryEnds(t *testing.T) {
	t.Helper()
	from := r.reads.Load()
	until(t, "a try to bring the wait's start to origin ends", func() bool { return r.reads.Load() >= from+4 })
}

type laneAnswer struct {
	free func()
	err  error
}

func (r *laneRun) ask() <-chan laneAnswer {
	answer := make(chan laneAnswer, 1)
	go func() {
		free, err := r.d.ciLane(r.a, lanes.CIRealRun)(r.a.ctx, gate.Job{Commands: 2, Limit: 42 * time.Minute})
		answer <- laneAnswer{free, err}
	}()
	return answer
}

func (r *laneRun) waits(t *testing.T) {
	t.Helper()
	until(t, "the run waits for a CI lane", func() bool { return len(r.said.with("waits for a CI lane")) > 0 && len(r.recorded(t)) > 0 })
}

// recorded are the run's waits as the records hold them.
func (r *laneRun) recorded(t *testing.T) []ticket.CIWait {
	t.Helper()
	rec, err := r.svc.Store.ReadRun(boundRun)
	noError(t, err)
	return rec.CIWaits
}

// Gates of different projects, a run by hand among them, hold no more lanes at
// once than the machine has: one after the other at one, two beside each other
// at two while the third waits.
func TestGatesOfTheMachinesProjectsShareItsCILanes(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, 2} {
		p := machine(t, n)
		var runs []*laneRun
		going, end := make(chan int, n+1), make(chan bool)
		var ended sync.WaitGroup
		for i := range n + 1 {
			r := newLaneRun(t, p, []string{"proj", "other", "third"}[i], config.Limits{})
			r.a.rec.Unattended = i > 0
			runs = append(runs, r)
			ended.Go(func() {
				gated := laneGate{commands: func() { going <- i; <-end }}
				if _, err := gated.Run(r.a.ctx, gate.Spec{Lane: r.d.ciLane(r.a, lanes.CIRealRun)}); err != nil {
					t.Error(err)
				}
			})
		}
		waiting := func() (n int) {
			for _, r := range runs {
				n += min(len(r.said.with("waits for a CI lane")), 1)
			}
			return n
		}
		until(t, "all but one have a lane", func() bool { return len(going) == n && waiting() == 1 })
		time.Sleep(5 * ciPoll)
		if len(going) != n {
			t.Errorf("%d lanes: %d gates' commands at once", n, len(going))
		}
		end <- true
		until(t, "the one that waited has the lane given back", func() bool { return len(going) == n+1 })
		close(end)
		ended.Wait()
	}
}

// A run says, as its gate starts to wait, how many jobs stand before it and
// whose hold the lane, another project's by the project's name alone, and says
// it again when the number changes; then how long it waited, and the time limit
// of its gate's commands. The records and this machine's copy have the wait
// from its start, the ticket as it was, and nothing of the other project.
func TestAWaitForACILaneIsSaidAndWrittenAsItStartsAndEnds(t *testing.T) {
	t.Parallel()
	p := machine(t, 1)
	held := laneHeld(t, p)
	first := lanes.NewCITurn(p, lanes.CIRealRun, lanes.PlaceHolder{Project: "proj", Ticket: "ex-0000003", PID: os.Getpid(), Since: time.Now()})
	if lane, _, err := first.Take(1); lane != nil || err != nil {
		t.Fatal(lane, err)
	}
	r := newLaneRun(t, p, "proj", config.Limits{})
	from := r.a.now()
	answer := r.ask()
	r.waits(t)
	if said := r.said.with("waits for a CI lane"); len(said) != 1 || !strings.Contains(said[0], "wait before it: 1.") || !strings.Contains(said[0], "held: project other") || strings.Contains(said[0], "ex-0000001") {
		t.Errorf("said as the wait starts: %q", said)
	}
	kept, err := Kept(r.own, boundRun)
	if waits := r.recorded(t); len(waits) != 1 || !waits[0].From.Equal(from) || waits[0].To != nil || err != nil || !slices.Equal(kept.CIWaits, waits) {
		t.Errorf("the records' wait %+v, this machine's %+v, %v; want one from %s with no end", waits, kept.CIWaits, err, from)
	}
	tk, err := r.svc.Store.ReadTicket(r.a.rec.Ticket)
	if err != nil || tk.Status != ticket.StatusVerifying {
		t.Errorf("the ticket of a run that waits: %+v, %v", tk, err)
	}
	noError(t, first.Leave())
	until(t, "the run says that none stands before it", func() bool { return len(r.said.with("wait before it: 0.")) == 1 })
	r.pass(90 * time.Minute)
	held.Close()
	got := <-answer
	noError(t, got.err)
	if len(r.said.with("after a wait of 1h30m0s")) != 1 || len(r.said.with("2 in all, may take 42m0s together")) != 1 || len(r.said.with("waits for a CI lane")) != 2 {
		t.Errorf("said once it has its lane: %q", r.said.said)
	}
	waits := r.recorded(t)
	if kept, err = Kept(r.own, boundRun); err != nil || len(waits) != 1 || waits[0].To == nil || !waits[0].To.Equal(from.Add(90*time.Minute)) || len(kept.CIWaits) != 1 || kept.CIWaits[0].To == nil {
		t.Errorf("the wait that ended: %+v; this machine's %+v, %v", waits, kept.CIWaits, err)
	}
	raw, err := os.ReadFile(r.svc.Store.RunPath(boundRun))
	if err != nil || strings.Contains(string(raw), "other") || strings.Contains(string(raw), "ex-0000001") {
		t.Errorf("the records name the other project's job, %v:\n%s", err, raw)
	}
	if laneFree(t, p) {
		t.Error("the run's lane is free while its gate goes")
	}
	got.free()
	untilFree(t, p)
	if len(r.warned.with("")) != 0 {
		t.Errorf("warned %q", r.warned.said)
	}
}

func TestAGateThatGetsACILaneAtOnceWritesNoWait(t *testing.T) {
	t.Parallel()
	r := newLaneRun(t, machine(t, 1), "proj", config.Limits{})
	got := <-r.ask()
	noError(t, got.err)
	got.free()
	if waits := r.recorded(t); waits != nil || r.a.rec.CIWaits != nil || len(r.said.with("waits")) != 0 || len(r.said.with("42m0s")) != 1 {
		t.Errorf("waits %+v, said %q", waits, r.said.said)
	}
}

// recordsHeld holds the records as another saasy process does, so that a write of
// them waits until free is called.
func recordsHeld(t *testing.T, svc *ticket.Service) (free func()) {
	t.Helper()
	f, err := os.OpenFile(svc.Store.Dir+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	noError(t, err)
	noError(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX))
	return func() { f.Close() }
}

// leftNow is what is left of a run's bound by its own clock, and whether the
// clock stands still.
func (c *clock) leftNow() (left time.Duration, still bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.still {
		return c.left, true
	}
	return time.Until(c.end), false
}

// The run's time limit stands still while its gate waits, by its own clock and
// by the wall's, and goes on from the wait's end, though the records are not
// written yet: a wait longer than the whole limit ends nothing, and the run's
// own work past what was left does.
func TestARunsTimeLimitStandsStillWhileItWaitsForACILane(t *testing.T) {
	t.Parallel()
	const limit, gone = 3 * time.Hour, time.Hour
	p := machine(t, 1)
	held := laneHeld(t, p)
	r := newLaneRun(t, p, "proj", config.Limits{RunTimeout: config.Duration(limit)})
	clock := clockOf(r.a.ctx)
	clock.end = clock.end.Add(-gone)
	answer := r.ask()
	r.waits(t)
	left, still := clock.leftNow()
	if !still || left > limit-gone || clock.timer.Stop() {
		t.Fatalf("while it waits, %s of its bound is left, its clock still %v", left, still)
	}
	r.pass(2 * limit)
	written := recordsHeld(t, r.svc)
	held.Close()
	until(t, "the clock goes on before the wait's end is written", func() bool { _, still := clock.leftNow(); return !still })
	written()
	got := <-answer
	if got.err != nil || r.a.pastBound() || r.a.ctx.Err() != nil {
		t.Fatalf("a run that waited longer than its limit: %v, its context %v", got.err, context.Cause(r.a.ctx))
	}
	defer got.free()
	if after, still := clock.leftNow(); still || after > left || after < left-time.Hour {
		t.Errorf("after the wait %s of its bound is left, its clock still %v; want the %s there was", after, still, left)
	}
	// Its own work, all but an instant of what is left.
	clock.pause()
	clock.left = time.Millisecond
	clock.resume()
	until(t, "the run's own work past its limit is stopped", func() bool { return r.a.ctx.Err() != nil })
	if stopped(r.a.ctx) != "the run's time limit of 3h0m0s passed" {
		t.Errorf("stopped by %v", context.Cause(r.a.ctx))
	}

	wall := newLaneRun(t, p, "proj", config.Limits{})
	bound := wall.a.rec.LimitsHeld().RunTimeout.Std()
	to := wall.a.now().Add(11 * time.Hour)
	wall.a.rec.CIWaits = []ticket.CIWait{{From: wall.a.now(), To: &to}}
	wall.pass(11*time.Hour + bound - time.Minute)
	if wall.a.pastBound() {
		t.Error("past its bound by the wall clock, though its wait is none of its time")
	}
	wall.pass(time.Minute)
	if !wall.a.pastBound() || stopCause(wall.a.ctx) != ticket.CauseTimeLimit || !strings.Contains(wall.a.boundPassed(), "its waits for a CI lane left out") {
		t.Errorf("a run whose own work was longer than its limit by the wall clock: %v; %q", context.Cause(wall.a.ctx), wall.a.boundPassed())
	}
}

// configBroken puts a config that does not read in place of the machine's, whole
// at once, as a run may be reading it.
func configBroken(t *testing.T, p config.Paths) {
	t.Helper()
	beside := p.Config() + ".new"
	noError(t, errors.Join(os.WriteFile(beside, []byte("[daemon"), 0o600), os.Rename(beside, p.Config())))
}

// A run that waits reads the number of lanes again at each look, and goes by the
// last it read while the config does not read, which it says once.
func TestAWaitingRunGoesByTheNumberOfCILanesTheConfigNamesNow(t *testing.T) {
	t.Parallel()
	p := machine(t, 1)
	held := laneHeld(t, p)
	defer held.Close()
	r := newLaneRun(t, p, "proj", config.Limits{})
	answer := r.ask()
	r.waits(t)
	nameLanes(t, p, 2)
	until(t, "the run has a lane by the number raised", func() bool { return len(answer) == 1 })
	first := <-answer
	noError(t, first.err)
	// Lowered again, the number stops neither.
	nameLanes(t, p, 1)
	if r.a.ctx.Err() != nil || laneFree(t, p) {
		t.Error("a lower number ended a job that went")
	}

	nameLanes(t, p, 2)
	r = newLaneRun(t, p, "proj", config.Limits{})
	answer = r.ask()
	r.waits(t)
	configBroken(t, p)
	stays := func() int { return len(r.said.with("does not read, so the number of CI lanes stays 2: ")) }
	until(t, "the run says that the config does not read", func() bool { return stays() == 1 })
	time.Sleep(5 * ciPoll)
	if len(answer) != 0 || stays() != 1 {
		t.Fatalf("while the config does not read: %d answers; said %q", len(answer), r.said.said)
	}
	first.free()
	until(t, "the run has a lane by the number last read", func() bool { return len(answer) == 1 })
	got := <-answer
	noError(t, got.err)
	got.free()

	// One that gets its lane at once, by the number it was started with, says that
	// the config does not read too.
	r = newLaneRun(t, p, "proj", config.Limits{})
	r.d.Config.Daemon.MaxCILanesPerMachine = 2
	got = <-r.ask()
	if got.err != nil || len(r.said.with("does not read, so the number of CI lanes stays 2: ")) != 1 {
		t.Fatalf("%v; said %q", got.err, r.said.said)
	}
	got.free()
}

// A run says whose jobs hold the lanes: another project's by its name alone, and
// of a lane whose file could not be read, that it could not and why. Of the check
// of merged tests, which has every lane, it says so, and of which project.
func TestARunSaysWhoseJobsHoldTheCILanes(t *testing.T) {
	t.Parallel()
	w := &ciWait{d: &Driver{Project: "proj"}}
	got := w.holders(lanes.CIStanding{Held: []lanes.PlaceHolder{{Err: errors.New("the disk is gone")}, {}, {Project: "proj", Ticket: "ex-0000001"}, {Project: "other", Ticket: "ex-0000002"}}})
	if want := "one whose file could not be read (the disk is gone), one whose file does not say whose it is, ticket ex-0000001 of this project, project other"; got != want {
		t.Errorf("said %q, want %q", got, want)
	}
	for whose, every := range map[string]lanes.PlaceHolder{
		"this project":                     {Project: "proj"},
		"project other":                    {Project: "other"},
		"a project that its file does not": {},
		"(the disk is gone)":               {Err: errors.New("the disk is gone")},
	} {
		if got := w.holders(lanes.CIStanding{Every: &every}); !strings.HasPrefix(got, "every one, by the check of merged tests of ") || !strings.Contains(got, whose) {
			t.Errorf("said %q of a check of %s", got, whose)
		}
	}
}

// Lanes that cannot be looked at keep a gate waiting as a held one does, said
// once, and a wait that the records do not take stops nothing. Of the tries to
// write its start, each step's failure is said once, whatever its text, until a
// try has got past that step.
func TestAGateWaitsWhereTheCILanesCannotBeLookedAt(t *testing.T) {
	t.Parallel()
	p := machine(t, 1)
	noError(t, errors.Join(os.MkdirAll(filepath.Dir(p.CILanes()), 0o755), os.WriteFile(p.CILanes(), nil, 0o600)))
	r := newLaneRun(t, p, "proj", config.Limits{})
	record, lock := r.svc.Store.RunPath(boundRun), r.svc.Store.Dir+".lock"
	unread := func(text string) func() error {
		return func() error { return os.WriteFile(record, []byte(text), 0o600) }
	}
	locked := func() error { return errors.Join(os.Remove(lock), os.Mkdir(lock, 0o755)) }
	noError(t, unread("{")())
	answer := r.ask()
	r.tryEnds(t)
	for i, c := range []struct {
		breaks func() error
		said   int
	}{{unread("{"), 1}, {unread("[]"), 1}, {locked, 2}, {func() error { return os.Remove(lock) }, 2}, {locked, 3}} {
		noError(t, c.breaks())
		r.pass(ciSendAgain)
		r.tryEnds(t)
		if said := r.warned.with("the start of the run's wait for a CI lane is not known to be in the records at origin"); len(said) != c.said {
			t.Fatalf("after try %d: warned %q, want %d", i+2, r.warned.said, c.said)
		}
	}
	if len(answer) != 0 || len(r.said.with("could not be looked at")) != 1 {
		t.Fatalf("%d answers; said %q", len(answer), r.said.said)
	}
	noError(t, os.Remove(p.CILanes()))
	got := <-answer
	noError(t, got.err)
	got.free()
	if len(r.warned.with("the end of the run's wait for a CI lane was not written to the records")) != 1 || len(r.a.rec.CIWaits) != 1 || r.a.rec.CIWaits[0].To == nil {
		t.Errorf("warned %q; the record's waits %+v", r.warned.said, r.a.rec.CIWaits)
	}
}

// Where the records say that the run has ended, neither the start of its wait nor
// its end is written there. The run says so once, tries no more, and goes on.
func TestNoWaitIsWrittenOverARunThatHasEnded(t *testing.T) {
	t.Parallel()
	p := machine(t, 1)
	defer laneHeld(t, p).Close()
	r := newLaneRun(t, p, "proj", config.Limits{})
	going, err := r.svc.Store.ReadRun(boundRun)
	noError(t, err)
	ended, at := *going, going.StartedAt.Add(time.Minute)
	ended.EndedAt, ended.Status, ended.Failure = &at, ticket.StatusFailed, &ticket.RunFailure{Stage: "run", Reason: "its machine was not heard of"}
	noError(t, r.svc.Store.WriteRun(&ended))
	answer := r.ask()
	until(t, "the run says that it has ended", func() bool { return len(r.warned.with("say that this run has ended")) == 1 })
	// A further try would wait for the records, and the run look at no lane until it
	// had them. The look that finds no config is one after the next try was due, and
	// the lane the next look's.
	written := recordsHeld(t, r.svc)
	defer written()
	r.pass(ciSendAgain)
	configBroken(t, p)
	until(t, "a look after the next try was due", func() bool { return len(r.said.with("does not read")) == 1 })
	nameLanes(t, p, 2)
	until(t, "the run has a lane, with no further try made", func() bool { return len(r.said.with("a CI lane came free")) == 1 })
	written()
	got := <-answer
	noError(t, got.err)
	got.free()
	if waits := r.recorded(t); len(waits) != 0 || len(r.warned.with("say that this run has ended")) != 1 || len(r.warned.with("")) != 1 {
		t.Errorf("the records have the waits %+v after the wait's end; warned %q", waits, r.warned.said)
	}
}

// A run stopped as it gets its lane gives it back before it ends. It runs alone,
// with the collector off, which would close the file of a lane that was lost.
func TestARunStoppedAsItGetsItsCILaneGivesItBack(t *testing.T) {
	collects := debug.SetGCPercent(-1)
	defer debug.SetGCPercent(collects)
	p := machine(t, 1)
	held := laneHeld(t, p)
	r := newLaneRun(t, p, "proj", config.Limits{})
	answer := r.ask()
	r.waits(t)
	written := recordsHeld(t, r.svc)
	held.Close()
	until(t, "the run has a lane", func() bool { return len(r.said.with("a CI lane came free")) == 1 })
	if laneFree(t, p) {
		t.Error("the lane is free before the run was stopped, so nothing is shown")
	}
	r.a.stop(nil)
	written()
	got := <-answer
	if none := new(noLaneError); got.free != nil || !errors.As(got.err, &none) || !none.Stopped {
		t.Errorf("the run that was stopped has a lane %v, %v", got.free != nil, got.err)
	}
	if !laneFree(t, p) {
		t.Error("the run that was stopped kept its lane")
	}
}

// laneWorld is a round at its gate, its pull request open at host and the
// machine's lane held.
type laneWorld struct {
	d    *Driver
	svc  *ticket.Service
	a    *attempt
	j    judged
	host *pullHost
	said *lines
	held *lanes.CILane
}

func newLaneWorld(t *testing.T, wait time.Duration, g laneGate) laneWorld {
	t.Helper()
	host, said := &pullHost{}, &lines{}
	svc, a, j := keptWorld(t, host)
	host.pull = roundPull(a.rec.Branch)
	a.rec.Limits.CIWaitTimeout = config.Duration(wait)
	a.warn = said.add
	p := machine(t, 1)
	held := laneHeld(t, p)
	t.Cleanup(func() { held.Close() })
	return laneWorld{&Driver{Paths: p, Project: "proj", Config: config.Default(), Gate: g, Say: said.add}, svc, a, j, host, said, held}
}

// queueLeft is what is in the queue, which no run has made yet where its folder is
// not there.
func queueLeft(t *testing.T, p config.Paths) (left []string) {
	t.Helper()
	entries, err := os.ReadDir(p.CIQueue())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, e := range entries {
		left = append(left, e.Name())
	}
	return left
}

// A run whose gate gets no CI lane in the time it may wait fails at its gate
// for that cause, its commit at origin, to be judged gate again; its ticket and
// its open pull request say that it got no lane in that time, that the lanes
// could not be looked at where that is why, with no folder of the machine's, that
// no check failed, or which did by the change alone, and who has the gate judged
// again. The record keeps what the gate had counted, and no check that passed.
func TestARunThatGetsNoCILaneInTimeFailsAtItsGateToBeJudgedAgain(t *testing.T) {
	t.Parallel()
	const byItself = "The gate is judged again by itself, with no new session, for as long as the ticket has retries left"
	const lastLook = "the last look alone fails"
	for _, c := range []struct {
		name               string
		unattended, unseen bool
		results            []gate.Result
		says, on           string
		not                string
	}{
		{"by the daemon", true, false, []gate.Result{{Check: "size", Passed: true}}, "No check failed. Its commit aaaaaaaaaa was pushed: " + byItself, "No check failed. " + byItself + ". It is not to be merged", "--gate-again"},
		{"by hand", false, false, nil, "--gate-again` has the gate judge it again", "No check failed. It is not to be merged", "by itself"},
		{"a check of the change alone failed", true, false, []gate.Result{{Check: "leaks"}}, "By the change alone the gate had failed: leaks.", "had failed: leaks. " + byItself + ".", "No check failed"},
		{"the lanes cannot be looked at", true, true, nil, "at its last look the CI lanes could not be looked at", "at its last look the CI lanes could not be looked at", "--gate-again"},
		{lastLook, true, true, nil, "at its last look the CI lanes could not be looked at", "at its last look the CI lanes could not be looked at", "--gate-again"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			behaviour := 7
			report := gate.Report{Results: c.results, Notes: []string{"a note"}, DiffLines: 9, BehaviourLines: &behaviour}
			w := newLaneWorld(t, 60*time.Millisecond, laneGate{report: report, commands: func() { t.Error("the commands ran") }})
			w.a.rec.Unattended = c.unattended
			// A folder where a lane's file belongs.
			broken, now := w.d.Paths.CILane(2), w.a.now
			if c.name == lastLook {
				// The limit has passed at the first look after the wait's start.
				w.a.now = func() time.Time {
					if len(w.a.rec.CIWaits) == 0 {
						return now()
					}
					_ = os.Mkdir(broken, 0o755)
					return now().Add(time.Hour)
				}
			} else if c.unseen {
				noError(t, os.Mkdir(broken, 0o755))
			}
			res, err := w.d.judge(w.a, w.j, w.j.ticket, "")
			if err == nil || res.Status != ticket.StatusFailed || res.Failure == nil || res.Failure.Stage != StageGate || res.Failure.Cause != ticket.CauseCIWait || Judge(w.a.rec).Verdict != VerdictGateAgain {
				t.Fatalf("%+v, %v; judged %+v", res, err, Judge(w.a.rec))
			}
			if len(w.host.said) != 1 {
				t.Fatalf("the pull request is told %q", w.host.said)
			}
			last := lastComment(t, w.svc, w.a)
			if !strings.Contains(last, c.says) || !strings.Contains(last, "is at origin at aaaaaaaaaa") {
				t.Errorf("the ticket is told %q", last)
			}
			for what, told := range map[string]string{"ticket": last, "pull request": w.host.said[0]} {
				if !strings.Contains(told, "the run got no CI lane in 60ms") || strings.Contains(told, "could not be looked at") != c.unseen || strings.Contains(told, w.d.Paths.Root) || strings.Contains(told, c.not) {
					t.Errorf("the %s is told %q", what, told)
				}
			}
			if !strings.Contains(w.host.said[0], c.on) {
				t.Errorf("the pull request is told %q", w.host.said)
			}
			if c.unseen && len(w.said.with(broken)) != 1 {
				t.Errorf("the run said %q, want the look's own error once", w.said.said)
			}
			rec, err := w.svc.Store.ReadRun(boundRun)
			if err != nil || len(rec.CIWaits) != 1 || rec.CIWaits[0].To == nil {
				t.Errorf("the record: %+v, %v", rec, err)
			}
			if len(rec.Gate) != len(report.Failed()) || !slices.Equal(rec.GateNotes, report.Notes) || rec.DiffLines != 9 || rec.BehaviourLines == nil || *rec.BehaviourLines != 7 {
				t.Errorf("what the gate had counted: checks %+v, notes %q, %d lines, behaviour %v", rec.Gate, rec.GateNotes, rec.DiffLines, rec.BehaviourLines)
			}
			if left := queueLeft(t, w.d.Paths); len(left) != 0 {
				t.Errorf("left in the queue: %v", left)
			}
		})
	}
}

// A run stopped before its gate's commands ends as one stopped between its push
// and its gate, its lane or its place in the queue given up: while it waits,
// while the records take the end of its wait and it has its lane already, during a
// try to write the wait's start with no lane free, or during a look that finds
// none, though its limit has passed too, its wait ended; and before its first look,
// which gives it a lane or not, no wait written.
func TestARunStoppedWhileItWaitsForACILaneEndsAsOneStoppedBeforeItsGate(t *testing.T) {
	t.Parallel()
	type act func(t *testing.T, w laneWorld, stop func())
	nothing, stops := act(func(*testing.T, laneWorld, func()) {}), act(func(_ *testing.T, _ laneWorld, stop func()) { stop() })
	// Each does the first before the gate's first look, and the other once the
	// records have the wait's start, nil where none is to be written.
	for name, c := range map[string]struct{ first, then act }{
		"while it waits": {nothing, stops},
		"as it gets its lane": {nothing, func(t *testing.T, w laneWorld, stop func()) {
			written := recordsHeld(t, w.svc)
			w.held.Close()
			until(t, "the run has a lane", func() bool { return len(w.said.with("a CI lane came free")) == 1 })
			stop()
			written()
		}},
		"during a look, its limit past": {func(_ *testing.T, w laneWorld, stop func()) {
			w.d.Say = func(format string, args ...any) {
				if w.said.add(format, args...); len(w.said.with("does not read")) > 0 {
					w.a.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
					stop()
				}
			}
		}, func(t *testing.T, w laneWorld, _ func()) { configBroken(t, w.d.Paths) }},
		"during a try, no lane free": {func(t *testing.T, w laneWorld, stop func()) {
			// The first reading of the clock with the wait in the record is the try's,
			// as it begins, and the try waits for the records until the stop has come.
			written, now, tries := recordsHeld(t, w.svc), w.a.now, false
			w.a.now = func() time.Time {
				if len(w.a.rec.CIWaits) == 1 && !tries {
					tries = true
					stop()
					time.AfterFunc(20*time.Millisecond, written)
				}
				return now()
			}
		}, nothing},
		"before its first look, no lane free": {stops, nil},
		"before its first look, a lane free":  {func(_ *testing.T, w laneWorld, stop func()) { w.held.Close(); stop() }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			w := newLaneWorld(t, time.Hour, laneGate{})
			w.d.Gate = laneGate{before: func() { c.first(t, w, stop) }, commands: func() { t.Error("the commands ran") }}
			w.a.ctx = ctx
			ended := make(chan error, 1)
			go func() {
				_, err := w.d.judge(w.a, w.j, w.j.ticket, "")
				ended <- err
			}()
			waits := 0
			if c.then != nil {
				waits = 1
				until(t, "the records have the wait's start", func() bool {
					rec, err := w.svc.Store.ReadRun(boundRun)
					return err == nil && len(rec.CIWaits) == 1
				})
				c.then(t, w, stop)
			}
			err := <-ended
			if err == nil || w.a.rec.Failure == nil {
				t.Fatalf("a run that was stopped ended with %v, its failure %+v", err, w.a.rec.Failure)
			}

			before := newLaneWorld(t, time.Hour, laneGate{})
			before.a.ctx = ctx
			_, want := before.d.ungated(before.a, before.j, false)
			same := strings.NewReplacer(before.a.rec.Ticket, w.a.rec.Ticket).Replace
			if want == nil || err.Error() != same(want.Error()) || w.a.rec.Failure.Cause != ticket.CauseInterrupt || !slices.Equal(w.host.said, before.host.said) {
				t.Errorf("stopped: %v, cause %q, said %q; stopped before its gate: %v, said %q", err, w.a.rec.Failure.Cause, w.host.said, want, before.host.said)
			}
			rec, err := w.svc.Store.ReadRun(boundRun)
			if err != nil || len(rec.CIWaits) != waits || waits > 0 && rec.CIWaits[0].To == nil || len(queueLeft(t, w.d.Paths)) != 0 {
				t.Errorf("the record %+v, %v; in the queue %v", rec, err, queueLeft(t, w.d.Paths))
			}
			w.held.Close()
			untilFree(t, w.d.Paths)
		})
	}
}
