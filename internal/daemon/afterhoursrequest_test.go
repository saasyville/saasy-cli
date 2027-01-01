package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// asks leaves a request of the night that is on, or comes next, as
// `saasy after-hours start` leaves one.
func (w *nightWorld) asks(by string) run.AfterHoursRequest {
	w.t.Helper()
	night := (&config.Config{}).Hours().OnOrNext(w.clk.Now())
	r := run.AfterHoursRequest{By: by, At: w.clk.Now(), Night: night.Start, Until: night.End}
	must(w.t, run.SetAfterHoursRequest(w.p, "p", r))
	return r
}

// asked is the request in the project's file, or nil.
func (w *nightWorld) asked() *run.AfterHoursRequest {
	w.t.Helper()
	r, err := run.ReadAfterHoursRequest(w.p, "p")
	must(w.t, err)
	return r
}

// goesTo ticks every ten minutes until the clock is at to, and fails where a
// tick starts a piece of the work.
func (w *nightWorld) goesTo(to time.Time) {
	w.t.Helper()
	for w.clk.Now().Before(to) {
		w.clk.Advance(10 * time.Minute)
		if w.tick(); w.s.children.piece() != nil {
			w.t.Fatalf("at %s a piece of the work started\n%s", w.clk.Now(), w.logged.String())
		}
	}
}

// endedFor counts the lines that say a request is over for why, or for
// anything where why is empty.
func (w *nightWorld) endedFor(why requestEnd) int {
	return countLines(w.logged.String(), "level=INFO", `request for after-hours work is over" why="`+string(why))
}

// startedFor is the night the last piece was started for.
func (w *nightWorld) startedFor() string {
	args := strings.Split(w.noted("args"), "\n")
	i := slices.Index(args, "--night")
	if i < 0 || i+1 == len(args) {
		w.t.Fatalf("the piece was started with %q", args)
	}
	return args[i+1]
}

// A request made by day has the work done at once, piece after piece, for the
// night to come, until nothing is left. The hours of that night then start
// nothing, and those of the next do.
func TestARequestByDayTakesTheNightsWorkAndItsHoursStartNothingTwice(t *testing.T) {
	w := newNightWorld(t)
	const tonight = "2026-10-09T02:00:00Z"
	w.clk.Advance(17 * time.Hour)
	w.tick()
	if w.s.after.held != holdHours {
		t.Fatalf("at 20:00, not asked, the work is held back by %q", w.s.after.held)
	}
	r := w.asks("a-person")
	for _, did := range []run.FailToPassDid{run.DidMachineTest, run.DidCheck, run.DidAll} {
		w.answers(run.FailToPassWorked{Did: did})
		w.ends(w.starts())
		if got := w.startedFor(); got != tonight {
			t.Errorf("a piece asked for by day is of the night %s, want %s", got, tonight)
		}
		if got := w.asked(); got == nil || !got.Is(r) {
			t.Fatalf("before the answer %q was read, the request is %+v", did, got)
		}
		w.tick()
		w.clk.Advance(Tick)
	}
	if w.asked() != nil || w.endedFor(requestDone) != 1 {
		t.Errorf("with nothing left the request is %+v, said over %d times\n%s", w.asked(), w.endedFor(requestDone), w.logged.String())
	}
	w.goesTo(time.Date(2026, 10, 9, 1, 50, 0, 0, time.UTC))
	if w.s.after.held != holdHours {
		t.Errorf("by night, before the hours, the work is held back by %q", w.s.after.held)
	}
	w.goesTo(time.Date(2026, 10, 9, 2, 0, 0, 0, time.UTC))
	if w.s.after.held != holdNothingLeft {
		t.Errorf("as the hours of the night begin, the work is held back by %q", w.s.after.held)
	}
	w.goesTo(time.Date(2026, 10, 10, 1, 50, 0, 0, time.UTC))
	w.clk.Advance(10 * time.Minute)
	if w.ends(w.starts()); w.startedFor() != "2026-10-10T02:00:00Z" {
		t.Errorf("the next night's first piece is of %s", w.startedFor())
	}
}

// A daemon started again while a request stands goes on with it, and removes it
// once nothing is left, as the one before it would have.
func TestARequestOutlivesTheDaemonThatServedIt(t *testing.T) {
	w := newNightWorld(t)
	w.clk.Advance(9 * time.Hour)
	r := w.asks("a-person")
	w.answers(run.FailToPassWorked{Did: run.DidCheck})
	w.starts()
	w.drop()
	w.restarts()
	if got := w.asked(); got == nil || !got.Is(r) {
		t.Fatalf("after the restart the request is %+v", got)
	}
	w.answers(run.FailToPassWorked{Did: run.DidAll})
	w.ends(w.starts())
	if got := w.startedFor(); got != "2026-10-09T02:00:00Z" {
		t.Errorf("after the restart a piece is of the night %s", got)
	}
	w.tick()
	if w.asked() != nil || w.endedFor(requestDone) != 1 {
		t.Errorf("with nothing left the request is %+v\n%s", w.asked(), w.logged.String())
	}
}

// A request changes the hours alone: whatever else holds the work back in them
// holds it back under a request too, and by day or in the hours' last half hour
// nothing does.
func TestARequestCountsAnyTimeAsInsideTheHoursAndLiftsNothingElse(t *testing.T) {
	for name, hold := range nightHolds() {
		t.Run(name, func(t *testing.T) {
			w := newNightWorld(t)
			// The hours are elsewhere on the clock, so that only the request
			// brings the time inside them.
			hours, err := config.AfterHours{Start: "15:00", End: "02:00"}.Hours()
			must(t, err)
			w.s.o.AfterHours = hours
			night := hours.OnOrNext(w.clk.Now())
			must(t, run.SetAfterHoursRequest(w.p, "p", run.AfterHoursRequest{By: "a-person", At: w.clk.Now(), Night: night.Start, Until: night.End}))
			if hold.want == holdHours || hold.want == holdLate {
				wait := hold.hinder
				hold = nightHold{func(w *nightWorld) { wait(w); must(t, w.s.lease.Renew(t.Context())) }, "", 1}
			}
			w.holdsBack(hold)
		})
	}
}

// The daemon removes a request once it is over, also at a tick that can start
// nothing, and says why.
func TestARequestThatIsOverIsRemovedAtAnyTickAndTheLogSaysWhy(t *testing.T) {
	pauses := func(w *nightWorld) {
		must(w.t, run.SetAfterHoursPause(w.p, run.Pause{By: "mayor", At: w.clk.Now()}))
	}
	unlisted := func() (*charter.Charter, error) { return &charter.Charter{Project: "p"}, nil }
	past := func(w *nightWorld) { w.clk.Advance(w.asked().Until.Sub(w.clk.Now())) }
	answered := func(worked run.FailToPassWorked) func(w *nightWorld) {
		return func(w *nightWorld) { w.answers(worked); w.ends(w.starts()) }
	}
	// startsNone makes ticks that start nothing, for a cause of another kind
	// than the request's end.
	startsNone := map[string]func(w *nightWorld){
		"a tick that could":  func(*nightWorld) {},
		"the project paused": func(w *nightWorld) { _, err := w.svc.Pause(w.t.Context(), "away"); must(w.t, err) },
		"the lease run out":  func(w *nightWorld) { w.store.down = errors.New("no network"); w.clk.Advance(LeaseFor + time.Minute) },
		"a run going":        func(w *nightWorld) { w.t.Cleanup(goingChild(w.t, w.s, "ex-0000001", "c")) },
		"a piece going":      func(w *nightWorld) { w.put("going", ""); w.starts() },
	}
	for name, row := range map[string]struct {
		over func(w *nightWorld)
		why  requestEnd
		// answer says that a piece's answer is what ends the request.
		answer bool
	}{
		"nothing left": {answered(run.FailToPassWorked{Did: run.DidAll}), requestDone, true},
		"nothing left but what is not known": {answered(run.FailToPassWorked{
			Did: run.DidNothing, Why: run.HinderedNotKnown, Reason: "no network"}), requestNotKnown, true},
		"the night's end": {past, requestPast, false},
		"a pause":         {pauses, requestPaused, false},
		"a charter read for the work that lists no job": {func(w *nightWorld) { w.opens = unlisted }, requestUnlisted, true},
		"a charter read for something else that lists no job": {func(w *nightWorld) {
			w.opens = unlisted
			_, err := w.s.openCharter(w.t.Context())
			must(w.t, err)
		}, requestUnlisted, false},
	} {
		for beside, hinder := range startsNone {
			if row.answer && beside != "a tick that could" {
				continue
			}
			t.Run(name+", "+beside, func(t *testing.T) {
				w := newNightWorld(t)
				w.clk.Advance(9 * time.Hour)
				w.asks("a-person")
				w.s.followRequest()
				hinder(w)
				if w.asked() == nil {
					t.Fatal("the request is gone before it is over")
				}
				row.over(w)
				w.tick()
				if w.asked() != nil || w.endedFor(row.why) != 1 || w.endedFor("") != 1 {
					t.Errorf("the request is %+v, said over for %q %d times\n%s", w.asked(), row.why, w.endedFor(row.why), w.logged.String())
				}
			})
		}
	}
}

// A pause with an end holds the work, and ends a request, up to that end; from
// then on its flag, which nobody removed, holds back nothing.
func TestAPauseWithAnEndHoldsTheWorkBackUntilThenAlone(t *testing.T) {
	w := newNightWorld(t)
	until := w.clk.Now().Add(time.Hour)
	must(t, run.SetAfterHoursPause(w.p, run.Pause{By: "mayor", At: w.clk.Now(), Until: until}))
	w.asks("a-person")
	w.goesTo(until.Add(-10 * time.Minute))
	if w.s.after.held != holdPause || w.asked() != nil || w.endedFor(requestPaused) != 1 {
		t.Errorf("under the pause the work is held back by %q, and the request is %+v\n%s", w.s.after.held, w.asked(), w.logged.String())
	}
	w.clk.Advance(10 * time.Minute)
	w.asks("a-person")
	w.starts()
	if _, err := os.Lstat(w.p.AfterHoursPause()); err != nil || w.asked() == nil {
		t.Errorf("after the pause's end its flag is there (%v), and the request is %+v", err, w.asked())
	}
}

// An answer that leaves something to do, or says of the work's own trouble
// alone, leaves the request where it is.
func TestARequestStandsThroughEveryAnswerThatLeavesWorkToDo(t *testing.T) {
	for _, worked := range []run.FailToPassWorked{
		{Did: run.DidMachineTest}, {Did: run.DidCheck}, {Did: run.DidSettle}, {Did: run.DidWait}, {Did: run.DidYield}, {Did: run.DidStop}, {Did: run.DidCutShort}, {Did: run.DidPaused},
		{Did: run.DidNothing, Why: run.HinderedLanes}, {Did: run.DidNothing, Why: run.HinderedFiles}, {Did: run.DidNothing, Why: run.HinderedLate}, {Did: run.DidNothing, Why: run.HinderedRecords},
	} {
		w := newNightWorld(t)
		w.clk.Advance(9 * time.Hour)
		w.asks("a-person")
		w.answers(worked)
		w.ends(w.starts())
		w.tick()
		if w.asked() == nil {
			t.Errorf("after %q, %q the request is gone\n%s", worked.Did, worked.Why, w.logged.String())
		}
	}
}

// A request made again has the daemon look again though the night's work had
// ended, and lets go of the wait after pieces that could do nothing.
func TestANewRequestLooksAgainAndBeginsTheWaitsAnew(t *testing.T) {
	w := newNightWorld(t)
	w.answers(run.FailToPassWorked{Did: run.DidAll})
	w.ends(w.starts())
	w.goesTo(w.clk.Now().Add(20 * time.Minute))
	if w.s.after.held != holdNothingLeft {
		t.Fatalf("with nothing left the work is held back by %q", w.s.after.held)
	}
	w.asks("a-person")
	w.answers(run.FailToPassWorked{Did: run.DidNothing, Why: run.HinderedFiles, Reason: "disk full"})
	for _, wait := range []time.Duration{10 * time.Minute, 20 * time.Minute} {
		w.ends(w.starts())
		w.tick()
		if got := w.s.after.next.Sub(w.clk.Now()); got != wait {
			t.Fatalf("after a piece that could do nothing the next waits %s, want %s", got, wait)
		}
		w.clk.Advance(wait)
	}
	w.ends(w.starts())
	w.tick()
	w.clk.Advance(Tick)
	if w.tick(); w.s.after.held != holdNothingDone {
		t.Fatalf("the work is held back by %q", w.s.after.held)
	}
	w.asks("a-person")
	w.ends(w.starts())
	w.tick()
	if got := w.s.after.next.Sub(w.clk.Now()); got != 10*time.Minute {
		t.Errorf("after the new request the first wait is %s", got)
	}
}

// What a piece answers is of the request it began under: one made while it went
// on stands, and its look starts at the next tick that may.
func TestARequestMadeWhileAPieceGoesIsNotEndedOrHeldBackByItsAnswer(t *testing.T) {
	for name, worked := range map[string]run.FailToPassWorked{
		"nothing left":                       {Did: run.DidAll},
		"nothing left but what is not known": {Did: run.DidNothing, Why: run.HinderedNotKnown},
		"nothing could be done":              {Did: run.DidNothing, Why: run.HinderedFiles},
	} {
		for _, before := range []bool{false, true} {
			w := newNightWorld(t)
			if before {
				w.asks("a-person")
			}
			w.put("going", "")
			w.answers(worked)
			p := w.starts()
			w.clk.Advance(Tick)
			r := w.asks("another")
			w.ends(p)
			w.tick()
			if got := w.asked(); got == nil || !got.Is(r) {
				t.Fatalf("%s, asked before %v: the newer request is %+v\n%s", name, before, got, w.logged.String())
			}
			w.clk.Advance(Tick)
			w.answers(run.FailToPassWorked{Did: run.DidAll})
			w.ends(w.starts())
			if w.tick(); w.asked() != nil {
				t.Errorf("%s, asked before %v: the newer request outlived its own piece's answer", name, before)
			}
		}
	}
}

// A file that holds no request counts for nothing, is said once, and is
// removed; a request made after it is taken.
func TestARequestThatCannotBeReadIsNoneAndIsSaidOnceAndRemoved(t *testing.T) {
	for name, text := range map[string]string{
		"no JSON":         "now",
		"an empty file":   "",
		"nobody asked":    `{"at":"2026-10-08T12:00:00Z","night":"2026-10-09T02:00:00Z","until":"2026-10-09T06:00:00Z"}`,
		"a key not known": `{"by":"a-person","at":"2026-10-08T12:00:00Z","night":"2026-10-09T02:00:00Z","until":"2026-10-09T06:00:00Z","always":true}`,
	} {
		w := newNightWorld(t)
		w.clk.Advance(9 * time.Hour)
		path := w.p.AfterHoursRequest("p")
		must(t, os.MkdirAll(filepath.Dir(path), 0o700))
		must(t, os.WriteFile(path, []byte(text), 0o600))
		for range 3 {
			w.tick()
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) || w.s.after.held != holdHours || countLines(w.logged.String(), "level=WARN", path) != 1 {
			t.Errorf("%s: the file is there (%v), the work is held back by %q\n%s", name, err, w.s.after.held, w.logged.String())
		}
		w.asks("a-person")
		w.ends(w.starts())
	}
}

// A request that is over, or cannot be read, and whose file cannot be removed
// is said once, and is no new request at the next tick.
func TestARequestThatCannotBeRemovedIsSaidOnceAndStartsNothing(t *testing.T) {
	for _, reads := range []bool{true, false} {
		w := newNightWorld(t)
		w.asks("a-person")
		path := w.p.AfterHoursRequest("p")
		if reads {
			w.answers(run.FailToPassWorked{Did: run.DidAll})
			w.ends(w.starts())
		} else {
			w.clk.Advance(9 * time.Hour)
			must(t, os.WriteFile(path, []byte("{"), 0o600))
		}
		must(t, os.Chmod(filepath.Dir(path), 0o500))
		t.Cleanup(func() { _ = os.Chmod(filepath.Dir(path), 0o700) })
		w.goesTo(w.clk.Now().Add(time.Hour))
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("the file is gone: %v", err)
		}
		if countLines(w.logged.String(), "level=WARN", path) != 1 || reads && w.endedFor(requestDone) != 1 {
			t.Errorf("a file that reads %v is not said once\n%s", reads, w.logged.String())
		}
	}
}

// serve status says who asked for the after-hours work now, when, and until
// when the request stands, whoever holds the lease, and gives the same under a
// key of its own. It says nothing of one whose night has ended, and warns of
// one it cannot read, which it leaves there.
func TestServeStatusSaysARequestForAfterHoursWork(t *testing.T) {
	t.Parallel()
	p := config.Paths{Root: t.TempDir()}
	now := newClock().Now()
	says := func(now time.Time) (text string, request map[string]any) {
		t.Helper()
		st := serveStatus(LeaseStatus{}, p, "p", "host-a", now)
		var out bytes.Buffer
		printAfterHoursRequest(&out, cli.Palette{}, st.AfterHoursRequest)
		raw, err := json.Marshal(st)
		must(t, err)
		var all map[string]any
		must(t, json.Unmarshal(raw, &all))
		request, _ = all["after_hours_request"].(map[string]any)
		return out.String(), request
	}
	if text, request := says(now); text != "" || request != nil {
		t.Errorf("with no request: %q, %v", text, request)
	}
	r := run.AfterHoursRequest{By: "a-person" + string(rune(0x1b)), At: now, Night: now.Add(14 * time.Hour), Until: now.Add(18 * time.Hour)}
	must(t, run.SetAfterHoursRequest(p, "p", r))
	text, request := says(r.Until.Add(-time.Second))
	testutil.SaysEach(t, "the request's line", text, "by a-person", r.At.Format(time.RFC3339), r.Until.Format(time.RFC3339))
	if strings.Count(text, "\n") != 1 || strings.ContainsRune(text, 0x1b) {
		t.Errorf("the request is not one line of plain text: %q", text)
	}
	if by, _ := request["by"].(string); !strings.HasPrefix(by, "a-person") || request["at"] != r.At.Format(time.RFC3339) || request["until"] != r.Until.Format(time.RFC3339) || request["unread"] != nil {
		t.Errorf("the request as JSON: %v", request)
	}
	if text, request := says(r.Until); text != "" || request != nil {
		t.Errorf("once its night has ended: %q, %v", text, request)
	}
	path := p.AfterHoursRequest("p")
	must(t, os.WriteFile(path, []byte("{"), 0o600))
	text, request = says(now)
	testutil.SaysEach(t, "a request that cannot be read", text, "warning: ", "could not be read", path)
	if _, err := os.Lstat(path); err != nil || request["unread"] == nil || request["by"] != nil {
		t.Errorf("a request that cannot be read, as JSON: %v; its file: %v", request, err)
	}
}
