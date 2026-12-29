package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// wroteOfTheWork is what the daemon last wrote of its after-hours work, nil for nothing.
func (w *nightWorld) wroteOfTheWork() *AfterHoursWritten {
	w.t.Helper()
	h, err := ReadHolds(w.p, "p")
	must(w.t, err)
	return h.AfterHours
}

// The daemon writes of its after-hours work what no other can look at: the
// piece that goes on, from the tick that started it, with its night, its
// process, and since when; what holds the next start back, and since when; and
// the last reason for which a piece could do nothing this night. It is written
// where it changed, and a clean stop writes none.
func TestTheDaemonWritesItsPieceAndWhatHoldsTheNextBackAsTheyChange(t *testing.T) {
	w := newNightWorld(t)
	holds := func(what string, want AfterHoursWritten) {
		t.Helper()
		if got := w.wroteOfTheWork(); got == nil || !reflect.DeepEqual(*got, want) {
			t.Fatalf("%s the daemon wrote %+v, want %+v\n%s", what, got, want, w.logged.String())
		}
	}
	back := func(why afterHoursHold, since time.Time) *AfterHoursHeld {
		return &AfterHoursHeld{Why: why, Since: since}
	}

	w.put("going", "")
	w.answers(run.FailToPassWorked{Did: run.DidNothing, Why: run.HinderedRecords, Reason: "disk full"})
	began := w.clk.Now()
	p := w.starts()
	piece := &AfterHoursPiece{Night: "2026-10-08", Process: p.pid, Since: began}
	holds("in the tick that started a piece", AfterHoursWritten{Piece: piece, HeldBack: back(holdGoing, began)})
	written, err := os.Stat(w.p.Holds("p"))
	must(t, err)
	w.clk.Advance(Tick)
	w.tick()
	if again, err := os.Stat(w.p.Holds("p")); err != nil || !os.SameFile(written, again) {
		t.Errorf("with nothing changed the file was written again: %v", err)
	}

	w.ends(p)
	ended := w.clk.Now()
	w.clk.Advance(Tick / 2)
	found := w.clk.Now()
	w.tick()
	nothing := &AfterHoursNothing{Night: "2026-10-08", Why: run.HinderedRecords, Reason: "disk full", At: ended}
	next := func(held *AfterHoursHeld) *AfterHoursHeld { held.NotBefore = ended.Add(afterNothing); return held }
	holds("once it had ended", AfterHoursWritten{HeldBack: next(back(holdTick, found)), CouldDoNothing: nothing})
	w.clk.Advance(Tick)
	waits := w.clk.Now()
	for range 2 {
		w.tick()
		holds("in the wait after it", AfterHoursWritten{HeldBack: next(back(holdNothingDone, waits)), CouldDoNothing: nothing})
		w.clk.Advance(Tick)
	}

	// The reason stays through a piece that did something, up to the next night.
	w.clk.Advance(10 * time.Minute)
	w.put("going", "")
	w.answers(run.FailToPassWorked{Did: run.DidCheck})
	p = w.starts()
	if got := w.wroteOfTheWork(); got == nil || got.Piece == nil || got.Piece.Process != p.pid || !reflect.DeepEqual(got.CouldDoNothing, nothing) {
		t.Errorf("beside the next piece the daemon wrote %+v", got)
	}
	w.drop()
	w.clk.Advance(24 * time.Hour)
	p = w.starts()
	if got := w.wroteOfTheWork(); got == nil || got.CouldDoNothing != nil || got.Piece == nil && !p.hasEnded() {
		t.Errorf("the next night the daemon wrote %+v", got)
	}
	w.s.sayNoHolds()
	if got := w.wroteOfTheWork(); got != nil {
		t.Errorf("at a clean stop the daemon wrote %+v", got)
	}
}

func TestTheMorningDropsTheWaitButKeepsTheLastFailureBeforeAndAfterTheFirstTick(t *testing.T) {
	w := newNightWorld(t)
	w.serving("p")
	w.clk.Advance(175 * time.Minute)
	w.asks("mayor")
	w.answers(run.FailToPassWorked{Did: run.DidNothing, Why: run.HinderedFiles, Reason: "disk full"})
	w.ends(w.starts())
	w.tick()
	end := w.clk.Now().Add(afterNothing)
	before := w.wroteOfTheWork()
	if before.CouldDoNothing == nil || !before.HeldBack.NotBefore.Equal(end) {
		t.Fatalf("before the end of the night the daemon wrote %+v", before)
	}
	w.clk.Advance(5 * time.Minute)
	for _, ticked := range []bool{false, true} {
		if ticked {
			w.tick()
			got := w.wroteOfTheWork()
			if got.HeldBack == nil || got.HeldBack.Why != holdHours || !got.HeldBack.NotBefore.IsZero() || !reflect.DeepEqual(got.CouldDoNothing, before.CouldDoNothing) {
				t.Errorf("the first tick after the hours wrote %+v beside %+v", got.HeldBack, got.CouldDoNothing)
			}
		}
		st, text, raw := w.saysJSON(w.looks(), "p")
		h := onlyObject(t, raw, "projects")["held_back"].(map[string]any)
		if h["not_before"] != nil || h["no_more_tonight"] != nil || !reflect.DeepEqual(st.Projects[0].CouldDoNothing, before.CouldDoNothing) ||
			strings.Contains(text, end.Format(config.ClockLayout)) || !strings.Contains(text, "disk full") {
			t.Errorf("after the hours (ticked %v) got %v\n%s", ticked, h, text)
		}
	}
}

// A piece that could not be started is the reason that the next waits, in the
// same tick, and a reason holds no secret that the daemon has.
func TestAPieceThatCouldNotBeStartedIsWrittenAsTheReasonTheNextWaits(t *testing.T) {
	w := newNightWorld(t)
	w.s.o.Secrets = run.Secrets{GitHub: "a-token-of-the-daemons-own"}
	folder := filepath.Join(t.TempDir(), "a-token-of-the-daemons-own")
	must(t, os.WriteFile(folder, []byte("no program"), 0o600))
	w.s.program.Path = folder
	w.s.startAfterHours(t.Context())
	w.s.sayView()
	got := w.wroteOfTheWork()
	if got == nil || got.Piece != nil || got.HeldBack == nil || got.HeldBack.Why != holdNothingDone || got.CouldDoNothing == nil {
		t.Fatalf("the daemon wrote %+v\n%s", got, w.logged.String())
	}
	if n := got.CouldDoNothing; n.Why != "" || n.Night != "2026-10-08" || !strings.Contains(n.Reason, "starting ") || strings.Contains(n.Reason, "a-token-of-the-daemons-own") || !n.At.Equal(w.clk.Now()) {
		t.Errorf("the reason is written as %+v", n)
	}
}

// A look that failed is a hold of its own, never what it looked for, and the
// daemon writes why it failed beside it: on one line, with no secret, and cut.
func TestALookThatFailedIsWrittenWithItsReason(t *testing.T) {
	holds := nightHolds()
	holds["a pause that cannot be looked for"] = nightHold{hinder: func(w *nightWorld) {
		w.put("file", "")
		w.s.o.Paths = config.Paths{Root: filepath.Join(w.record, "file")}
	}, want: holdPauseUnread}
	holds["a long error with a token"] = nightHold{hinder: func(w *nightWorld) {
		w.opens = func() (*charter.Charter, error) {
			return nil, errors.New("KEY=" + aToken + "\n" + strings.Repeat("x", 2*maxLineSaid))
		}
	}, want: holdCharter}
	for name, fault := range map[string]string{
		"a pause that cannot be looked for": "after-hours-paused.json", "a project's pause that cannot be looked for": "pause.json",
		"run locks that cannot be listed": "locks", "a run lock that cannot be looked at": "b.0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e64.lock", "a lock that cannot be looked at": "fail-to-pass.lock",
		"nights that do not read": "nights.json", "a long error with a token": "KEY=",
	} {
		w := newNightWorld(t)
		holds[name].hinder(w)
		var got *AfterHoursWritten
		if holds[name].want == holdNights {
			w.tick()
			got = w.wroteOfTheWork()
			fault = w.p.FailToPassNights("p")
		} else {
			w.s.startAfterHours(t.Context())
			got = w.s.afterHoursNow()
		}
		if got == nil || got.HeldBack == nil || got.HeldBack.Why != holds[name].want || !strings.Contains(got.HeldBack.Fault, fault) {
			t.Errorf("%s is written as %+v", name, got)
		} else if said := got.HeldBack.Fault; strings.Contains(said, "sk-ant") || strings.Contains(said, "\n") || len(said) > maxLineSaid+3 {
			t.Errorf("%s: the reason is written as %q", name, said)
		}
	}
}

// localPull indexes the records as a pull whose fetch failed would.
func localPull(svc *ticket.Service, ctx context.Context) (ticket.RecordsPull, error) {
	_, err := svc.Pull(ctx)
	return ticket.RecordsPull{FetchErr: errors.New("no network")}, err
}

// A tick that comes to no start, its records not brought up to date or not
// read, says so, with the error where there is one.
func TestRecordsThatAreNotUpToDateAreWrittenWithTheirReason(t *testing.T) {
	w := newNightWorld(t)
	const secret = "a-token-of-the-daemons-own"
	w.s.o.Secrets = run.Secrets{GitHub: secret}
	pull, list := pullAtTick, listAtPick
	t.Cleanup(func() { pullAtTick, listAtPick = pull, list })
	for _, row := range []struct {
		when, fault       string
		fetch, pull, read error
	}{
		{"the pull fails", "a merge conflict", nil, errors.New("a merge conflict"), nil},
		{"origin does not answer", "connection refused", errors.New("connection refused\n" + secret + " " + aToken + strings.Repeat(" x", maxLineSaid)), nil, nil},
		{"the records do not read", "a broken index", nil, nil, errors.New("a broken index")},
	} {
		pullAtTick = func(*ticket.Service, context.Context) (ticket.RecordsPull, error) {
			return ticket.RecordsPull{Fetched: row.fetch == nil && row.pull == nil, FetchErr: row.fetch}, row.pull
		}
		listAtPick = func(*ticket.Index, ticket.Filter) ([]*ticket.Entry, error) { return nil, row.read }
		w.tick()
		if got := w.wroteOfTheWork(); got == nil || got.HeldBack == nil || got.HeldBack.Why != holdUnpulled || !strings.Contains(got.HeldBack.Fault, row.fault) {
			t.Errorf("where %s the daemon wrote %+v", row.when, got)
		} else if fault := got.HeldBack.Fault; row.fetch != nil && (strings.Contains(fault, secret) || strings.Contains(fault, "sk-ant") || strings.Contains(fault, "\n") || len([]rune(fault)) != maxLineSaid+3 || !strings.HasSuffix(fault, "...")) {
			t.Errorf("the fetch error was written as %q", fault)
		}
	}
}

// A file with nothing of after hours, as one written before there was any,
// reads as saying nothing of it.
func TestAHoldsFileWithNothingOfAfterHoursSaysNothingOfIt(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	must(t, os.MkdirAll(filepath.Dir(p.Holds("p")), 0o700))
	must(t, os.WriteFile(p.Holds("p"), []byte(`{"written_at": "2026-12-01T00:00:00Z", "pid": 1, "holds": []}`), 0o600))
	if got, err := ReadHolds(p, "p"); err != nil || got.AfterHours != nil || got.PID != 1 {
		t.Errorf("read as %+v, %v", got, err)
	}
}
