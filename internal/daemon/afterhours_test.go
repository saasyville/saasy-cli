package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// It is always midday for a daemon of these tests that is given no clock for
// its after hours, so that none starts the work because of when the tests run,
// or where.
func init() {
	localNow = func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }
	machineZone = func() (*time.Location, error) { return time.UTC, nil }
}

// nightWorld is a daemon with its lease at 03:00 of a night, after hours being
// from 02:00 to 06:00, whose project lists the fail-to-pass check. Its program
// stands in for a piece of the work (nightProgram). reads counts the reads of
// the charter, and opens is what one gives. ctx is the daemon's in holdsBack.
type nightWorld struct {
	*toldWorld
	ctx    context.Context
	store  *releaseWatch
	record string
	reads  int
	opens  func() (*charter.Charter, error)
}

// nightProgram notes under the record folder what it was started as, prints the
// file says on its standard error, goes on while there is a file going, and
// answers with the file answer. The stop signal ends it unless there is a file
// deaf. Where there is a file leaves, a command it started outlives it, and
// holds its pipes.
const nightProgram = `#!/bin/sh
rec='%s'
trap 'echo term >> "$rec/term"; [ -f "$rec/deaf" ] || exit 0' TERM
[ -f "$rec/leaves" ] && sleep 60 &
pwd -P > "$rec/dir"
cat > "$rec/stdin"
env > "$rec/env"
[ -f "$rec/says" ] && cat "$rec/says" >&2
printf '%%s\n' "$@" > "$rec/args.part"
mv "$rec/args.part" "$rec/args"
while [ -f "$rec/going" ]; do sleep 0.05; done
cat "$rec/answer"
`

func newNightWorld(t *testing.T) *nightWorld {
	t.Helper()
	w := &nightWorld{toldWorld: newToldWorld(t), store: &releaseWatch{fakeStore: newFakeStore()}, record: t.TempDir()}
	w.opens = func() (*charter.Charter, error) {
		return &charter.Charter{Project: "p", AfterHours: []charter.Job{charter.JobFailToPass}}, nil
	}
	w.serves(15 * time.Hour)
	t.Cleanup(func() {
		if p := w.s.children.piece(); p != nil {
			w.s.children.signalPiece(p, syscall.SIGKILL)
			await(t, w.logged, "the piece's end", p.hasEnded)
		}
	})
	return w
}

// serves gives a daemon just made its hours, its lease, and the stand-in, with
// its clock moved on by past.
func (w *nightWorld) serves(past time.Duration) {
	w.t.Helper()
	w.s.o.AfterHours, w.s.o.localNow = (&config.Config{}).Hours(), w.clk.Now
	w.s.charterOf = func(context.Context) (*charter.Charter, error) { w.reads++; return w.opens() }
	w.clk.Advance(past)
	w.s.lease = newLease(w.store, "host-a", w.clk)
	w.s.lease.Log = w.s.log
	must(w.t, w.s.lease.Take(w.t.Context(), false))
	folder, err := filepath.EvalSymlinks(w.t.TempDir())
	must(w.t, err)
	program := filepath.Join(folder, "saasy")
	must(w.t, os.WriteFile(program, fmt.Appendf(nil, nightProgram, w.record), 0o755))
	w.s.program, err = rememberProgram(program)
	must(w.t, err)
}

// restarts has another daemon take over at the same time, which knows nothing
// but what is in the files.
func (w *nightWorld) restarts() {
	w.t.Helper()
	past := w.clk.Now().Sub(newClock().Now())
	w.again()
	w.serves(past)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// put writes a file of the stand-in's record folder.
func (w *nightWorld) put(name, text string) {
	w.t.Helper()
	must(w.t, os.WriteFile(filepath.Join(w.record, name), []byte(text), 0o644))
}

func (w *nightWorld) noted(name string) string {
	raw, _ := os.ReadFile(filepath.Join(w.record, name))
	return strings.TrimSpace(string(raw))
}

// answers makes the next pieces answer v, or print it where it is a text.
func (w *nightWorld) answers(v any) {
	w.t.Helper()
	text, isText := v.(string)
	if !isText {
		raw, err := json.Marshal(v)
		must(w.t, err)
		text = string(raw)
	}
	w.put("answer", text)
}

func (w *nightWorld) tick() {
	w.t.Helper()
	must(w.t, w.s.tick(w.t.Context()))
}

// starts makes a tick that starts a piece, and waits until the piece has noted
// all of itself.
func (w *nightWorld) starts() *piece {
	w.t.Helper()
	_ = os.Remove(filepath.Join(w.record, "args"))
	w.tick()
	p := w.s.children.piece()
	if p == nil {
		w.t.Fatalf("no piece started: %q\n%s", w.s.after.held, w.logged.String())
	}
	await(w.t, w.logged, "the piece's start", func() bool { return p.hasEnded() || w.noted("args") != "" })
	return p
}

// ends lets the piece going end, and waits for it.
func (w *nightWorld) ends(p *piece) {
	w.t.Helper()
	_ = os.Remove(filepath.Join(w.record, "going"))
	await(w.t, w.logged, "the piece's end", p.hasEnded)
}

// nightHold is one thing that may be in the way of a start: hinder puts it
// there, and want and reads are what then holds the work back and how often the
// charter was read.
type nightHold struct {
	hinder func(w *nightWorld)
	want   afterHoursHold
	reads  int
}

func nightHolds() map[string]nightHold {
	plant := func(path func(config.Paths) string, text string) func(w *nightWorld) {
		return func(w *nightWorld) {
			must(w.t, os.MkdirAll(filepath.Dir(path(w.p)), 0o700))
			must(w.t, os.WriteFile(path(w.p), []byte(text), 0o600))
		}
	}
	ofP := func(path func(config.Paths, string) string) func(config.Paths) string {
		return func(p config.Paths) string { return path(p, "p") }
	}
	return map[string]nightHold{
		"nothing":            {func(*nightWorld) {}, "", 1},
		"a piece goes on":    {func(w *nightWorld) { w.put("going", ""); w.starts() }, holdGoing, 1},
		"the day":            {func(w *nightWorld) { w.clk.Advance(9 * time.Hour) }, holdHours, 0},
		"the last half hour": {func(w *nightWorld) { w.clk.Advance(150 * time.Minute) }, holdLate, 0},
		"a stop": {func(w *nightWorld) {
			c, stop := context.WithCancel(w.ctx)
			stop()
			w.ctx = c
		}, holdStopping, 0},
		"a stop as the charter is read": {func(w *nightWorld) {
			c, stop := context.WithCancel(w.ctx)
			w.ctx = c
			open := w.opens
			w.opens = func() (*charter.Charter, error) { stop(); return open() }
		}, holdStopping, 1},
		"the machine's pause": {func(w *nightWorld) {
			must(w.t, run.SetAfterHoursPause(w.p, run.Pause{By: "mayor", At: w.clk.Now()}))
		}, holdPause, 0},
		"a pause that does not read": {plant(config.Paths.AfterHoursPause, "{"), holdPause, 0},
		"the project's pause": {func(w *nightWorld) {
			_, err := w.svc.Pause(w.t.Context(), "the vendor is down")
			must(w.t, err)
		}, holdProject, 0},
		"a stale program": {func(w *nightWorld) { w.s.staleSaid = true }, holdStale, 0},
		"a lease run out": {func(w *nightWorld) { w.clk.Advance(LeaseFor + time.Minute) }, holdLease, 0},
		"nothing left":    {func(w *nightWorld) { w.tick(); w.s.after.nothingLeft = true; w.drop() }, holdNothingLeft, 1},
		"a run of the daemon's": {func(w *nightWorld) {
			w.t.Cleanup(goingChild(w.t, w.s, "ex-0000001", "c"))
		}, holdRun, 0},
		"a run whose lock cannot be judged": {func(w *nightWorld) {
			lock := filepath.Join(w.p.Locks("p"), "b.lock")
			plant(func(config.Paths) string { return lock }, "")(w)
			f, err := os.Open(lock)
			must(w.t, err)
			w.t.Cleanup(func() { f.Close() })
			must(w.t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX))
		}, holdRun, 0},
		"run locks that cannot be listed": {plant(ofP(config.Paths.Locks), ""), holdRunUnread, 0},
		"a run lock that cannot be looked at": {func(w *nightWorld) {
			must(w.t, w.s.lookAtLock(lockUnseen(w)))
		}, holdRunUnread, 0},
		"a run beside a lock that cannot be looked at": {func(w *nightWorld) {
			must(w.t, w.s.lookAtLock(lockUnseen(w)))
			w.t.Cleanup(goingChild(w.t, w.s, "ex-0000001", "c"))
		}, holdRun, 0},
		"a project's pause that cannot be looked for": {func(w *nightWorld) {
			w.s.svc.Store.Dir = filepath.Join(w.record, "file")
			w.put("file", "")
		}, holdProjectUnread, 0},
		"nights that do not read": {plant(ofP(config.Paths.FailToPassNights), "{"), holdNights, 0},
		"a failure not told": {func(w *nightWorld) {
			w.keepNights("2026-10-08", failedGroup("api", "2026-10-08", w.merged("one").ID))
		}, holdUntold, 0},
		"a failure told": {func(w *nightWorld) {
			told := failedGroup("api", "2026-10-08", w.merged("one").ID)
			told.Told, told.Pending = true, nil
			w.keepNights("2026-10-08", told)
		}, "", 1},
		"the lock held": {func(w *nightWorld) { holdCheckLock(w.t, w.p, "") }, holdLocked, 0},
		"a lock that cannot be looked at": {func(w *nightWorld) {
			must(w.t, os.Mkdir(w.p.FailToPassLock(), 0o700))
		}, holdLockUnread, 0},
		"a gate that goes, of another project": {func(w *nightWorld) { w.gateGoes() }, holdGate, 0},
		"a gate that waits while a CI lane is free": {func(w *nightWorld) {
			lane := w.gateGoes()
			w.gateWaits()
			must(w.t, lane.Close())
		}, holdGate, 0},
		"the lock held while a gate goes":  {func(w *nightWorld) { holdCheckLock(w.t, w.p, ""); w.gateGoes() }, holdLocked, 0},
		"another check with every CI lane": {func(w *nightWorld) { w.checkGoes() }, holdOtherCheck, 0},
		"another check with every CI lane and the lock": {func(w *nightWorld) {
			w.checkGoes()
			holdCheckLock(w.t, w.p, "")
		}, holdOtherCheck, 0},
		"another check beside a lock that cannot be looked at": {func(w *nightWorld) {
			w.checkGoes()
			must(w.t, os.Mkdir(w.p.FailToPassLock(), 0o700))
		}, holdOtherCheck, 0},
		"CI lanes that cannot be looked at": {func(w *nightWorld) { must(w.t, os.MkdirAll(w.p.CILanesLock(), 0o700)) }, holdLanesUnread, 0},
		"a charter that does not open": {func(w *nightWorld) {
			w.opens = func() (*charter.Charter, error) { return nil, errors.New("no network") }
		}, holdCharter, 1},
		"a charter that lists nothing": {func(w *nightWorld) {
			w.opens = func() (*charter.Charter, error) { return &charter.Charter{Project: "p"}, nil }
		}, holdUnlisted, 1},
	}
}

// lockUnseen is the lock of a run of b's that is a folder, which no look reads.
func lockUnseen(w *nightWorld) run.RunLock {
	w.t.Helper()
	const runID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e64"
	lock := run.RunLock{Builder: "b", RunID: runID, Path: w.p.RunLock("p", "b", runID)}
	must(w.t, os.MkdirAll(lock.Path, 0o700))
	return lock
}

// holdsBack hinders the start of a piece as hold does, and holds what comes of
// it to the rest of hold.
func (w *nightWorld) holdsBack(hold nightHold) {
	w.t.Helper()
	w.ctx = w.t.Context()
	hold.hinder(w)
	before := w.s.children.piece()
	w.s.startAfterHours(w.ctx)
	if w.s.after.held != hold.want || (w.s.children.piece() != before) != (hold.want == "") || w.reads != hold.reads {
		w.t.Errorf("held back by %q with %d reads of the charter, want %q with %d; started %v\n%s", w.s.after.held, w.reads, hold.want, hold.reads, w.s.children.piece() != before, w.logged.String())
	}
}

func TestEachThingInTheWayHoldsAfterHoursWorkBackAndTheCharterIsReadLast(t *testing.T) {
	for name, hold := range nightHolds() {
		t.Run(name, func(t *testing.T) { newNightWorld(t).holdsBack(hold) })
	}
}

// drop ends the piece that goes, as though the daemon had none.
func (w *nightWorld) drop() {
	w.t.Helper()
	p := w.s.children.piece()
	w.ends(p)
	w.s.children.dropPiece(p)
}

// The work is a tick's last step: it starts once what is untold is told, in the
// same tick, and at none whose pull did not reach origin.
func TestAfterHoursWorkStartsAfterWhatIsToldAndOnlyByOriginsRecords(t *testing.T) {
	w := newNightWorld(t)
	w.keepNights("2026-10-08", failedGroup("api", "2026-10-08", w.merged("one").ID))
	pull := pullAtTick
	t.Cleanup(func() { pullAtTick = pull })
	pullAtTick = localPull
	w.tick()
	if len(w.wrote) != 0 || w.s.children.piece() != nil {
		t.Fatalf("by records that are not origin's the tick wrote %q or started a piece", w.wrote)
	}
	pullAtTick = pull
	w.starts()
	if !slices.Equal(w.wrote, []string{"note one"}) {
		t.Errorf("the tick that started a piece wrote %q", w.wrote)
	}
}

// A piece is a child in a process group of its own, in the project's folder,
// with nothing on its input and none of saasy's secrets, told the project and
// when the night started. It is no run, and holds the runs back from its start,
// before it takes the machine's lock, to its end.
func TestAPieceOfAfterHoursWorkIsAChildOfItsOwnAndHoldsTheRunsBack(t *testing.T) {
	for _, name := range run.EnvNames {
		t.Setenv(name, "a secret of "+name)
	}
	w := newNightWorld(t)
	w.s.cap = 1
	w.put("going", "")
	p := w.starts()
	want := append(run.FailToPassArgs("p", time.Date(2026, 10, 8, 2, 0, 0, 0, time.UTC)), "--root", w.p.Root)
	if got := strings.Split(w.noted("args"), "\n"); !slices.Equal(got, want) {
		t.Errorf("the piece was started with %q, want %q", got, want)
	}
	folder, err := filepath.EvalSymlinks(w.p.Project("p"))
	must(t, err)
	if group, err := syscall.Getpgid(p.pid); w.noted("dir") != folder || w.noted("stdin") != "" || group != p.pid {
		t.Errorf("the piece %d worked in %q, read %q, in the group %d, %v", p.pid, w.noted("dir"), w.noted("stdin"), group, err)
	}
	if env := w.noted("env"); env == "" || strings.Contains(env, "a secret of ") {
		t.Errorf("the piece's environment:\n%s", env)
	}
	if n := w.s.children.Count(); n != 0 {
		t.Errorf("the piece counts as %d runs", n)
	}
	if runs, err := os.ReadDir(w.svc.Store.Runs()); len(runs) != 0 {
		t.Errorf("the piece has a run record: %v, %v", runs, err)
	}
	_, err = w.svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "waits"})
	must(t, err)
	w.tick()
	if w.s.charterSaid != "" {
		t.Errorf("beside the piece the tick went on to the pick: %s", w.s.charterSaid)
	}
	w.ends(p)
	w.tick()
	if w.s.charterSaid == "" {
		t.Errorf("once the piece ended the tick did not go on to the pick\n%s", w.logged.String())
	}
}

// After each answer the daemon leaves one whole tick, by the ticks and by the
// time, and then starts the next piece, or waits, or leaves the night be.
func TestWhatFollowsEachAnswerOfAPieceOfAfterHoursWork(t *testing.T) {
	seen := map[run.FailToPassDid]bool{}
	for name, row := range map[string]struct {
		answer any
		want   afterHoursHold
	}{
		"a machine test":           {run.FailToPassWorked{Did: run.DidMachineTest, Machine: &run.FailToPassMachineResult{End: run.MachineTestPassed}}, ""},
		"a check":                  {run.FailToPassWorked{Did: run.DidCheck, Ticket: "ex-1111111", Check: &run.FailToPassResult{End: run.FailToPassMet}}, ""},
		"a settling":               {run.FailToPassWorked{Did: run.DidSettle}, ""},
		"all":                      {run.FailToPassWorked{Did: run.DidAll}, holdNothingLeft},
		"a wait":                   {run.FailToPassWorked{Did: run.DidWait}, ""},
		"no CI lanes":              {run.FailToPassWorked{Did: run.DidYield}, ""},
		"CI lanes not to be taken": {run.FailToPassWorked{Did: run.DidNothing, Why: run.HinderedLanes, Reason: "disk full"}, holdNothingDone},
		"a stop":                   {run.FailToPassWorked{Did: run.DidStop}, ""},
		"a piece stuck":            {run.FailToPassWorked{Did: run.DidCutShort}, ""},
		"a pause":                  {run.FailToPassWorked{Did: run.DidPaused}, ""},
		"a hindrance":              {run.FailToPassWorked{Did: run.DidNothing, Why: run.HinderedRecords, Reason: "disk full"}, holdNothingDone},
		"a check whose end was not kept": {run.FailToPassWorked{
			Did: run.DidNothing, Why: run.HinderedFiles, Ticket: "ex-1111111", Check: &run.FailToPassResult{End: run.FailToPassMet}}, holdNothingDone},
		"no answer":        {"", holdNothingDone},
		"two answers":      {`{"did":"a check"}{"did":"a check"}`, holdNothingDone},
		"an unknown one":   {`{"did":"something new"}`, holdNothingDone},
		"one far too long": {`{"did":"a check","reason":"` + strings.Repeat("x", maxResult) + `"}`, holdNothingDone},
	} {
		t.Run(name, func(t *testing.T) {
			if did, ok := row.answer.(run.FailToPassWorked); ok {
				seen[did.Did] = true
			}
			w := newNightWorld(t)
			w.answers(row.answer)
			w.ends(w.starts())
			w.clk.Advance(Tick / 2)
			// The tick that finds it ended, and one that a wake brings at once.
			for range 2 {
				w.tick()
				if w.s.after.held != holdTick || w.s.children.piece() != nil {
					t.Fatalf("before a whole tick had passed the next piece was held back by %q", w.s.after.held)
				}
			}
			w.clk.Advance(Tick / 2)
			w.tick()
			if w.s.after.held != row.want || (w.s.children.piece() != nil) != (row.want == "") {
				t.Errorf("after the tick left free: held back by %q, want %q\n%s", w.s.after.held, row.want, w.logged.String())
			}
		})
	}
	for _, did := range run.FailToPassDids {
		if !seen[did] {
			t.Errorf("no row answers %q", did)
		}
	}
}

// A night with nothing left takes the work up again where a merge is recorded
// after it, and the next night always.
func TestANightWithNothingLeftGoesOnAfterAMergeAndAnewTheNextNight(t *testing.T) {
	for name, goesOn := range map[string]func(w *nightWorld){
		"a merge": func(w *nightWorld) {
			rec := &ticket.RunRecord{RunID: backstopRun, Ticket: "ex-1111111", Project: "p", RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: w.clk.Now(), BuilderPart: ticket.BuilderPart{Builder: "b", MergedCommit: strings.Repeat("a", 40)}}
			must(t, w.svc.As(config.ActorSaasy, backstopRun).WriteRun(t.Context(), rec))
		},
		"the next night": func(w *nightWorld) { w.clk.Advance(24 * time.Hour) },
	} {
		w := newNightWorld(t)
		w.answers(run.FailToPassWorked{Did: run.DidAll})
		w.ends(w.starts())
		for range 3 {
			w.clk.Advance(Tick)
			w.tick()
		}
		if w.s.after.held != holdNothingLeft {
			t.Fatalf("with nothing left the work is held back by %q", w.s.after.held)
		}
		goesOn(w)
		w.starts()
		if t.Failed() {
			t.Errorf("after %s", name)
		}
	}
}

// ended gives the daemon the end of a piece, with its answer or why it gave
// none, and says how long the next then waits at the least.
func (w *nightWorld) ended(worked *run.FailToPassWorked, why string) time.Duration {
	w.t.Helper()
	w.s.nightNow()
	w.s.pieceEnded(&piece{started: w.clk.Now().Add(-time.Second), endedAt: w.clk.Now(), worked: worked, why: why})
	if w.s.after.next.IsZero() {
		return 0
	}
	return w.s.after.next.Sub(w.clk.Now())
}

func TestTheWaitAfterPiecesThatCouldDoNothingDoublesAndStartsAnew(t *testing.T) {
	w := newNightWorld(t)
	hindered := func(reason string) *run.FailToPassWorked {
		return &run.FailToPassWorked{Did: run.DidNothing, Why: run.HinderedFiles, Reason: reason}
	}
	for i, row := range []struct {
		worked *run.FailToPassWorked
		why    string
		want   time.Duration
		said   int
	}{
		{hindered("disk full"), "", 10 * time.Minute, 1},
		{hindered("disk full"), "", 20 * time.Minute, 1},
		{nil, "exit status 2", 40 * time.Minute, 2},
		{&run.FailToPassWorked{Did: run.DidCheck}, "", 0, 2},
		{nil, "exit status 2", 10 * time.Minute, 3},
		{nil, "exit status 2", 20 * time.Minute, 3},
	} {
		if got := w.ended(row.worked, row.why); got != row.want {
			t.Errorf("after end %d the next waits %s, want %s", i, got, row.want)
		}
		if n := countLines(w.logged.String(), "level=WARN", "next_at_the_earliest="); n != row.said {
			t.Errorf("after end %d a reason was said %d times, want %d\n%s", i, n, row.said, w.logged.String())
		}
	}
	if countLines(w.logged.String(), "level=WARN", string(run.HinderedFiles), "disk full") != 1 || countLines(w.logged.String(), "level=WARN", "exit status 2") != 2 {
		t.Errorf("the reasons are not said\n%s", w.logged.String())
	}
	w.clk.Advance(24 * time.Hour)
	if got := w.ended(nil, "exit status 2"); got != 10*time.Minute {
		t.Errorf("in the next night the first wait is %s", got)
	}
}

func TestALockThatEachPieceFindsTakenIsWarnedOfOnceAfterTenMinutes(t *testing.T) {
	w := newNightWorld(t)
	warned := func() int {
		return countLines(w.logged.String(), "level=WARN", "lock="+w.p.FailToPassLock(), "lsof")
	}
	waited := func(minutes, want int) {
		t.Helper()
		for range minutes {
			w.ended(&run.FailToPassWorked{Did: run.DidWait}, "")
			w.clk.Advance(Tick)
		}
		if got := warned(); got != want {
			t.Errorf("after %d minutes more it was warned of %d times, want %d\n%s", minutes, got, want, w.logged.String())
		}
	}
	waited(10, 0)
	waited(20, 1)
	w.ended(&run.FailToPassWorked{Did: run.DidCheck}, "")
	waited(10, 1)
	waited(1, 2)
	// A look that finds the lock held before a start begins it anew.
	must(t, w.s.lease.Renew(t.Context()))
	release := holdCheckLock(t, w.p, "")
	w.s.startAfterHours(t.Context())
	if w.s.after.held != holdLocked {
		t.Errorf("with the lock held the work is held back by %q", w.s.after.held)
	}
	release()
	waited(10, 2)
	waited(1, 3)
}

// A piece that does not hold the machine's lock ten minutes after its start is
// stopped, and killed five minutes later. One that holds it is not, whoever
// else the lock's text would name.
func TestAPieceThatDoesNotTakeTheLockIsStoppedAndThenKilled(t *testing.T) {
	w := newNightWorld(t)
	w.put("going", "")
	w.put("deaf", "")
	p := w.starts()
	holder := checkHolder(p.pid, w.clk.Now())
	release := holdCheckLock(t, w.p, holderLine(t, holder))
	w.clk.Advance(20 * time.Minute)
	w.tick()
	release()
	w.clk.Advance(9 * time.Minute)
	w.tick()
	if !p.stopped.IsZero() {
		t.Fatalf("stopped nine minutes after it let go of the lock\n%s", w.logged.String())
	}
	// The text left in the lock names it still, and another call's holds it.
	holder.Process = os.Getpid()
	release = holdCheckLock(t, w.p, holderLine(t, holder))
	defer release()
	w.clk.Advance(time.Minute)
	w.tick()
	await(t, w.logged, "the stop signal", func() bool { return w.noted("term") != "" })
	w.clk.Advance(5*time.Minute - time.Second)
	w.tick()
	if p.killed || p.hasEnded() {
		t.Fatal("killed before its five minutes were over")
	}
	w.clk.Advance(time.Second)
	w.tick()
	await(t, w.logged, "the kill", p.hasEnded)
	if countLines(w.logged.String(), "level=WARN", "pid="+strconv.Itoa(p.pid), "lock=") != 1 || countLines(w.logged.String(), "level=ERROR", "pid="+strconv.Itoa(p.pid)) != 1 {
		t.Errorf("the stop and the kill are not said once each\n%s", w.logged.String())
	}
	if w.tick(); w.s.after.failures != 1 {
		t.Errorf("the killed piece's end counts as %d failures", w.s.after.failures)
	}
}

// The daemon's end stops a piece of the work, for a stop and for a lost lease,
// kills one that goes on, and waits for it before it lets go of the lease.
func TestADaemonThatEndsStopsItsPieceBeforeItLetsGoOfTheLease(t *testing.T) {
	for _, deaf := range []bool{false, true} {
		for _, cause := range []error{nil, ErrLeaseLost} {
			w := newNightWorld(t)
			was := pieceStopBound
			t.Cleanup(func() { pieceStopBound = was })
			w.put("going", "")
			if deaf {
				w.put("deaf", "")
				pieceStopBound = 300 * time.Millisecond
			}
			p := w.starts()
			released := false
			w.store.onRelease = func() {
				if released = true; !p.hasEnded() {
					t.Errorf("deaf %v: the lease was released while the piece went on", deaf)
				}
			}
			ctx, stop := context.WithCancel(t.Context())
			if cause == nil {
				stop()
			} else {
				w.s.lease.state = LeaseLost
			}
			w.s.wind(ctx, cause, nil, func() error { return nil })
			stop()
			if !p.hasEnded() || w.noted("term") == "" || released != (cause == nil) {
				t.Errorf("deaf %v, %v: the piece ended %v, was stopped %q, the lease released %v\n%s", deaf, cause, p.hasEnded(), w.noted("term"), released, w.logged.String())
			}
		}
	}
}

// What a piece says on its standard error is logged line by line, a line once a
// night whichever piece says it, cut where it is long, and no more than a bound.
func TestALineOfAfterHoursWorkIsLoggedOnceANight(t *testing.T) {
	w := newNightWorld(t)
	w.put("says", "the record a.json cannot be read\n\nthe record a.json cannot be read\nthe last, with no end")
	for range 2 {
		w.ends(w.starts())
		for range 2 {
			w.clk.Advance(time.Hour / 2)
			w.tick()
		}
		w.drop()
	}
	for _, line := range []string{"the record a.json cannot be read", "the last, with no end"} {
		if n := countLines(w.logged.String(), "level=WARN", "text=", line); n != 1 {
			t.Errorf("%q was logged %d times\n%s", line, n, w.logged.String())
		}
	}

	var l nightLines
	if got, ok := l.first("one", strings.Repeat("é", maxLineSaid+1)); !ok || len([]rune(got)) != maxLineSaid+3 {
		t.Errorf("a long line is logged as %d characters", len([]rune(got)))
	}
	logged := 1
	for i := range 2 * maxNightLines {
		if _, ok := l.first("one", strconv.Itoa(i)); ok {
			logged++
		}
	}
	if logged != maxNightLines+1 {
		t.Errorf("of a night's lines %d are logged", logged)
	}
	if _, ok := l.first("two", "1"); !ok {
		t.Error("a line said the night before is not logged in the next")
	}
}

// The hours are the config's as of the tick, and while it cannot be read those
// read last, or those the daemon started with where it never could be.
func TestTheAfterHoursAreReadAgainAtEachTickAndTheLastReadHold(t *testing.T) {
	w := newNightWorld(t)
	const noFile = "no file"
	during := func(what, hours string, want bool) {
		t.Helper()
		if hours != noFile {
			must(t, os.MkdirAll(filepath.Dir(w.p.Config()), 0o700))
			must(t, os.WriteFile(w.p.Config(), []byte("schema_version = 1\n"+hours), 0o600))
		}
		if got := w.s.nightNow().MayStart; got != want {
			t.Errorf("%s: at 03:00 work may start %v, want %v\n%s", what, got, want, w.logged.String())
		}
	}
	during("no config", noFile, true)
	during("other hours", "[after_hours]\nstart = \"12:00\"\nend = \"14:00\"\n", false)
	during("a config that does not read", "[after_hours]\nstart = 12\n", false)
	during("the hours around it", "[after_hours]\nstart = \"23:30\"\nend = \"04:00\"\n", true)
	during("a config that does not read again", "[after_hours\n", true)
	during("other hours again", "[after_hours]\nstart = \"12:00\"\nend = \"14:00\"\n", false)
	during("none given", "", true)
	testutil.SaysEach(t, "the log", w.logged.String(), "level=WARN", "config")

	// A daemon given no hours at all has no night.
	during("a config that does not read at last", "[after_hours\n", true)
	w.s.after.hours, w.s.o.AfterHours = config.Hours{}, config.Hours{}
	during("no hours known", noFile, false)
}
