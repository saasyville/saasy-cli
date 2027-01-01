package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/servelock"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// looks are a status's looks at w's machine with no git: the charter that opens
// gives, the lease held by this process, and three merged tickets that wait.
func (w *nightWorld) looks() afterHoursLooks {
	return afterHoursLooks{
		charter: func(context.Context, string) (*charter.Charter, error) { return w.opens() },
		lease: func(context.Context, string, time.Time) (LeaseStatus, error) {
			return LeaseStatus{Held: true, Holder: &LeaseBlob{Machine: "host-a", PID: os.Getpid()}}, nil
		},
		merged: func(context.Context, *charter.Charter, *run.FailToPassNights, bool) (run.FailToPassWaiting, []run.FailToPassUnread, error) {
			lost := 1
			return run.FailToPassWaiting{Waiting: 3, LostANight: &lost, NotKnown: 2, NotKnownWhy: "no network", Elsewhere: 4}, nil, nil
		},
	}
}

// aToken is a token that is known by its form.
var aToken = "sk-ant-api03-" + strings.Repeat("Qz", 20)

// kept is what a project's status keeps of the night that passed last, the zero
// value for nothing to say of it.
func kept(p AfterHoursProject) AfterHoursPassed {
	if p.PassedNight == nil {
		return AfterHoursPassed{}
	}
	return *p.PassedNight
}

// listsOf holds each key of a JSON object to a list, and gives what they list.
func listsOf(t *testing.T, object any, keys ...string) (items []any) {
	t.Helper()
	for _, key := range keys {
		list, ok := object.(map[string]any)[key].([]any)
		if !ok {
			t.Errorf("the status holds no list under %q: %v", key, object)
		}
		items = append(items, list...)
	}
	return items
}

// says is the status of w's machine now with the projects named, as a value and
// as a person reads it. Its JSON has each list, an empty one too, and none of it
// brings a token or a control character to a terminal.
func (w *nightWorld) says(looks afterHoursLooks, projects ...string) (AfterHoursStatus, string) {
	w.t.Helper()
	st, text, _ := w.saysJSON(looks, projects...)
	return st, text
}

func (w *nightWorld) saysJSON(looks afterHoursLooks, projects ...string) (AfterHoursStatus, string, map[string]any) {
	w.t.Helper()
	return w.statusAt(w.clk.Now(), config.AfterHours{}, looks, projects...)
}

func (w *nightWorld) statusAt(now time.Time, hours config.AfterHours, looks afterHoursLooks, projects ...string) (AfterHoursStatus, string, map[string]any) {
	w.t.Helper()
	cfg := &config.Config{AfterHours: hours, Projects: map[string]config.Project{}}
	for _, name := range projects {
		cfg.Projects[name] = config.Project{}
	}
	st := afterHoursStatus(w.t.Context(), w.p, cfg, looks, "host-a", now)
	raw, err := json.Marshal(st)
	must(w.t, err)
	var all map[string]any
	must(w.t, json.Unmarshal(raw, &all))
	listsOf(w.t, all, "pieces", "unread")
	for _, proj := range listsOf(w.t, all, "projects") {
		listsOf(w.t, proj, "jobs", "unread")
		if night, ok := proj.(map[string]any)["last_night"]; ok {
			listsOf(w.t, night, "lost")
			for _, test := range listsOf(w.t, night, "machine_tests") {
				listsOf(w.t, test, "extra_env")
			}
			for _, verdict := range listsOf(w.t, night, "verdicts") {
				listsOf(w.t, verdict, "commands")
			}
		}
	}
	var text bytes.Buffer
	printAfterHoursStatus(&text, cli.Palette{}, st)
	if said := text.String() + string(raw); strings.ContainsRune(said, 0x1b) || strings.Contains(said, "sk-ant") {
		w.t.Errorf("the status says a control character or a token: %q", said)
	}
	return st, text.String(), all
}

func onlyObject(t *testing.T, object any, key string) map[string]any {
	t.Helper()
	list := listsOf(t, object, key)
	if len(list) != 1 {
		t.Fatalf("want one object under %q, got %v", key, list)
	}
	return list[0].(map[string]any)
}

// serving has a daemon of the project hold its serve lock until the test ends.
func (w *nightWorld) serving(project string) {
	w.t.Helper()
	release, err := servelock.Acquire(w.p, project)
	must(w.t, err)
	w.t.Cleanup(release)
}

// gave files a done ticket with a verdict that ended at at.
func (w *nightWorld) gave(title string, end run.FailToPassEnd, at time.Time) (id string) {
	w.t.Helper()
	id = w.merged(title).ID
	v := verdictOn(id, 0, end)
	v.BeganAt, v.EndedAt = at.Add(-time.Minute), at
	w.keep(w.p.FailToPassVerdict("p", id), v)
	return id
}

func partsOf(unread []AfterHoursUnread) (parts []AfterHoursPart) {
	for _, u := range unread {
		parts = append(parts, u.What)
	}
	return parts
}

func saysNoPiece(text string) bool {
	return countLines(text, "no piece", "after-hours work", "goes on") > 0
}

// The status through a night and the one after it: before it, while its first
// piece is set up, while that goes on, between its end and the daemon's next
// tick, once the night has done its work, and the next morning of a night in
// which the machine slept.
func TestTheStatusFollowsANightToTheMorningAfterOneInWhichNothingBegan(t *testing.T) {
	w := newNightWorld(t)
	w.serving("p")
	w.clk.Advance(17 * time.Hour)
	w.tick()
	st, text := w.says(w.looks(), "p")
	p := st.Projects[0]
	if st.Hours.On || st.Hours.Night.Date != "2026-10-09" || len(st.Pieces) != 0 || st.Lock.State != run.LockFree || p.HeldBack == nil || p.HeldBack.Why != holdHours ||
		kept(p) != (AfterHoursPassed{Date: "2026-10-08", Kept: nightNoFile}) || p.LastNight != nil || p.Serving == nil || !*p.Serving || len(st.Unread)+len(p.Unread) != 0 {
		t.Errorf("before the night the status is %+v", st)
	}
	testutil.SaysEach(t, "before the night the status", text, "project p", "fail-to-pass")
	if !saysNoPiece(text) || countLines(text, "after hours", "not on", "2026-10-08 20:00 +00:00") != 1 ||
		countLines(text, "02:00 to 06:00, UTC", "2026-10-09 02:00 +00:00", "2026-10-09 06:00 +00:00") != 1 ||
		countLines(text, "no night's work", "kept", "on this machine", "those of 2026-10-08", "daemon's log") != 1 {
		t.Errorf("before the night the status says\n%s", text)
	}
	if countLines(text, "another machine's run", "made", "not checked here: 4") != 1 ||
		countLines(text, "wait to be checked: 3", "1 of them", "lost night", "2 more", "not known now", "no network") != 1 {
		t.Errorf("the merged tickets not known now are not said beside those that wait:\n%s", text)
	}

	w.clk.Advance(6*time.Hour + 30*time.Minute)
	began := w.clk.Now()
	w.put("going", "")
	w.answers(run.FailToPassWorked{Did: run.DidCheck})
	piece := w.starts()
	st, text = w.says(w.looks(), "p")
	setUp := AfterHoursGoing{Project: "p", Night: "2026-10-09", Stage: StageSettingUp, Process: piece.pid, Since: began}
	if !st.Hours.On || !slices.Equal(st.Pieces, []AfterHoursGoing{setUp}) || st.Projects[0].HeldBack.Why != holdGoing {
		t.Errorf("while a piece is set up the status is %+v", st)
	}
	if countLines(text, "on now", "until 2026-10-09 06:00 +00:00") != 1 ||
		countLines(text, "being set up", fmt.Sprintf("process %d", piece.pid), "night of 2026-10-09", "since 2026-10-09 02:30 +00:00") != 1 {
		t.Errorf("while a piece is set up the status says\n%s", text)
	}

	lost, met := w.merged("lost").ID, w.gave("met", run.FailToPassMet, began.Add(time.Hour))
	release := holdCheckLock(t, w.p, holderLine(t, run.FailToPassHolder{Project: "p", Work: run.WorkCheck, Ticket: met, Process: piece.pid, Since: began, Until: began.Add(time.Hour)}))
	st, text = w.says(w.looks(), "p")
	goes := AfterHoursGoing{Project: "p", Night: "2026-10-09", Stage: StageAtWork, Work: run.WorkCheck, Ticket: met, Process: piece.pid, Since: began, Until: began.Add(time.Hour)}
	if !slices.Equal(st.Pieces, []AfterHoursGoing{goes}) {
		t.Errorf("while a piece goes on the status names %+v, want %+v", st.Pieces, goes)
	}
	if countLines(text, "project p", "night of 2026-10-09", "the check", "merged ticket", met, "until 2026-10-09 03:30 +00:00", "at the latest") != 1 {
		t.Errorf("the check going on is not identified:\n%s", text)
	}
	if strings.Contains(text, "set up") {
		t.Errorf("a piece that holds the lock is said to be set up:\n%s", text)
	}

	release()
	w.ends(piece)
	st, text, raw := w.saysJSON(w.looks(), "p")
	if p = st.Projects[0]; len(st.Pieces) != 0 || p.HeldBack == nil || *p.HeldBack != (AfterHoursHeld{Why: holdEnded}) {
		t.Errorf("before the daemon has seen the piece's end the status is %+v, held back by %+v", st, p.HeldBack)
	}
	held := onlyObject(t, raw, "projects")["held_back"].(map[string]any)
	if len(listsOf(t, raw, "pieces")) != 0 || held["why"] != string(holdEnded) || len(held) != 1 {
		t.Errorf("between the piece's end and the tick the JSON holds %v", raw)
	}
	testutil.SaysEach(t, "before the daemon has seen the piece's end the status", logLine(text, "held back"), "has ended", "next tick")
	if !saysNoPiece(text) || countLines(text, "a piece", "of the work", "goes on") > 0 {
		t.Errorf("a piece that has ended is said to go on:\n%s", text)
	}
	finding := w.gave("finding", run.FailToPassFinding, began.Add(2*time.Hour))
	before := w.gave("before", run.FailToPassMet, began.Add(-time.Second))
	passed := run.FailToPassGroupNight{FailToPassShare: run.FailToPassShare{Repository: "web", Preset: "go"}, Test: run.MachineTestPassed}
	w.keep(w.p.FailToPassNights("p"), &run.FailToPassNights{
		Version: 1, Night: "2026-10-09", BeganAt: began, Groups: []run.FailToPassGroupNight{failedGroup("api", "2026-10-09", lost), passed},
		Tickets: map[string][]string{lost: {"2026-10-09"}},
	})
	w.clk.Advance(4*time.Hour + 30*time.Minute)
	w.tick()
	st, text = w.says(w.looks(), "p")
	p = st.Projects[0]
	if p.LastNight == nil || p.PassedNight != nil || len(st.Pieces) != 0 {
		t.Fatalf("after the night the status is %+v", st)
	}
	var given []string
	for _, v := range p.LastNight.Verdicts {
		given = append(given, v.Ticket+" "+string(v.Verdict))
	}
	if want := []string{met + " " + string(run.FailToPassMet), finding + " " + string(run.FailToPassFinding)}; !slices.Equal(given, want) || !slices.Equal(p.LastNight.Lost, []string{lost}) || !p.LastNight.BeganAt.Equal(began) {
		t.Errorf("after the night the last is %+v, want the verdicts %q and %s lost", p.LastNight, want, lost)
	}
	if tests := p.LastNight.MachineTests; len(tests) != 2 || tests[0].End != run.MachineTestNone || tests[1].End != run.MachineTestPassed {
		t.Errorf("after the night its machine tests are %+v", tests)
	}
	testutil.SaysEach(t, "after the night the status", text, "that of 2026-10-09", "begun 2026-10-09 02:30 +00:00", met+", 2026-10-09 03:30 +00:00: met", finding+", 2026-10-09 04:30 +00:00: finding", "machine test: api", "machine test: web", lost+": lost the night")
	if strings.Contains(text, before) {
		t.Errorf("a verdict of an earlier night is among the last one's:\n%s", text)
	}

	w.clk.Advance(24 * time.Hour)
	w.tick()
	st, text = w.says(w.looks(), "p")
	if p = st.Projects[0]; kept(p) != (AfterHoursPassed{Date: "2026-10-10", Kept: nightNothing}) || p.LastNight == nil || p.LastNight.Night != "2026-10-09" {
		t.Errorf("after a night in which nothing began the status is %+v", p)
	}
	testutil.SaysEach(t, "the hours that passed last", logLine(text, "those of 2026-10-10"), "slept", "no daemon", "a pause", "gone all night", "not have listed", "the job", "failed before", "night was kept", "the daemon's log", "another project's work", "gates of any project", "waited for a CI lane")
	testutil.SaysEach(t, "the night that began last", logLine(text, "began last"), "that of 2026-10-09")
}

func TestTheFirstMachineTestIsShownWithNoWorkEndedYet(t *testing.T) {
	w := newNightWorld(t)
	h := checkHolder(os.Getpid(), w.clk.Now())
	h.Project, h.Work = "p", run.WorkMachineTest
	holdCheckLock(t, w.p, holderLine(t, h))
	w.keep(w.p.FailToPassNights("p"), &run.FailToPassNights{
		Version: 1, Night: "2026-10-08", BeganAt: h.Since,
		Working: &run.FailToPassMark{Work: h.Work, Ticket: h.Ticket, BeganAt: h.Since,
			Commit: strings.Repeat("a", 40), Share: &run.FailToPassShare{Repository: "api", Preset: "go"}},
	})
	st, text, raw := w.saysJSON(w.looks(), "p")
	if len(st.Pieces) != 1 || st.Pieces[0].Work != run.WorkMachineTest || st.Projects[0].LastNight == nil || !st.Projects[0].LastNight.Unfinished {
		t.Fatalf("during the machine test the status is %+v", st)
	}
	if night := onlyObject(t, raw, "projects")["last_night"].(map[string]any); night["unfinished"] != true {
		t.Errorf("the unfinished night is %v", night)
	}
	if countLines(text, "going", "machine test", h.Ticket) != 1 || countLines(text, "nothing", "ended yet") != 1 || strings.Contains(text, "tested no machine") {
		t.Errorf("during the first machine test the status says\n%s", text)
	}
}

func TestTheStatusGivesAVerdictWithNoCommandAnEmptyList(t *testing.T) {
	w := newNightWorld(t)
	w.keepNights("2026-10-08")
	v := verdictOn(w.merged("skipped").ID, 1, run.FailToPassSkipped)
	v.Commands, v.LaidOver, v.Folder, v.Skip = nil, nil, "", gate.SkipNoTestCommand
	v.BeganAt, v.EndedAt = w.clk.Now(), w.clk.Now().Add(time.Minute)
	w.keep(w.p.FailToPassVerdict("p", v.Ticket), v)
	w.clk.Advance(time.Minute)
	_, _, raw := w.saysJSON(w.looks(), "p")
	night := onlyObject(t, raw, "projects")["last_night"]
	got := onlyObject(t, night, "verdicts")
	if got["ticket"] != v.Ticket || got["verdict"] != string(v.Verdict) || got["skipped_for"] != string(v.Skip) || len(listsOf(t, got, "commands")) != 0 {
		t.Errorf("the verdict with no command is %v", got)
	}
}

// A night whose pieces all failed before it was kept is said as one in which
// they were started, with the last reason, whatever else is kept, by the date
// that the daemon wrote. After a later night in which nothing began, that reason
// is still the earlier one's.
func TestANightInWhichEachPieceFailedIsNotSaidAsOneInWhichNothingBegan(t *testing.T) {
	for earlier, later := range map[string]afterHoursNight{"": nightNoFile, "2026-10-06": nightNothing} {
		w := newNightWorld(t)
		w.serving("p")
		if earlier != "" {
			w.keepNights(earlier)
		}
		w.answers(run.FailToPassWorked{Did: run.DidNothing, Why: run.HinderedFiles, Reason: "disk full"})
		ended := w.clk.Now()
		w.ends(w.starts())
		w.clk.Advance(Tick)
		w.tick()
		_, text := w.says(w.looks(), "p")
		testutil.SaysEach(t, "in the wait after the piece the status", text, "of the night of 2026-10-08", "may start from "+ended.Add(afterNothing).Format(config.ClockLayout))

		w.clk.Advance(12 * time.Hour)
		w.tick()
		st, text := w.says(w.looks(), "p")
		p, nothing := st.Projects[0], AfterHoursNothing{Night: "2026-10-08", Why: run.HinderedFiles, Reason: "disk full", At: ended}
		if p.CouldDoNothing == nil || *p.CouldDoNothing != nothing || kept(p) != (AfterHoursPassed{Date: "2026-10-08", Kept: nightTried}) {
			t.Errorf("in the afternoon after it, with %q kept, the status is %+v", earlier, p)
		}
		if countLines(text, "pieces", "started", "those of 2026-10-08", "none could", "do its work", "last at "+ended.Format(config.ClockLayout), "check keeps", "cannot be read", "or written", "disk full") != 1 {
			t.Errorf("the night and its last failure are not said together:\n%s", text)
		}
		if strings.Contains(text, "known to have begun") || strings.Count(text, "disk full") != 1 {
			t.Errorf("in the afternoon after it, with %q kept, the status is\n%s", earlier, text)
		}

		w.clk.Advance(16 * time.Hour)
		w.tick()
		st, text = w.says(w.looks(), "p")
		if p = st.Projects[0]; p.CouldDoNothing == nil || *p.CouldDoNothing != nothing || kept(p) != (AfterHoursPassed{Date: "2026-10-09", Kept: later}) {
			t.Errorf("after a later night, with %q kept, the status is %+v", earlier, p)
		}
		testutil.SaysEach(t, "the earlier failure", logLine(text, "of the night of 2026-10-08"), "disk full")
		testutil.SaysEach(t, "the later night", logLine(text, "passed last"), "those of 2026-10-09")
		if countLines(text, "pieces", "started") > 0 {
			t.Errorf("the earlier night's piece is said to be of the later one:\n%s", text)
		}
	}
}

func TestTheStatusKeepsTheWaitUnderAPauseOnlyUntilItEnds(t *testing.T) {
	w := newNightWorld(t)
	w.serving("p")
	w.answers(run.FailToPassWorked{Did: run.DidNothing, Why: run.HinderedFiles, Reason: "disk full"})
	w.ends(w.starts())
	end := w.clk.Now().Add(afterNothing)
	w.tick()
	_, err := w.svc.Pause(t.Context(), "away")
	must(t, err)
	w.clk.Advance(Tick)
	w.tick()
	check := func(want time.Time) {
		t.Helper()
		st, text, raw := w.saysJSON(w.looks(), "p")
		h := st.Projects[0].HeldBack
		if h == nil || h.Why != holdProject || !h.NotBefore.Equal(want) {
			t.Errorf("under a pause at %v the hold is %+v, want a wait until %v", st.At, h, want)
		}
		held := onlyObject(t, raw, "projects")["held_back"].(map[string]any)
		at, present := held["not_before"]
		if present != !want.IsZero() || present && at != end.Format(time.RFC3339) || strings.Contains(text, end.Format(config.ClockLayout)) != present {
			t.Errorf("at %v the JSON holds %v and the status says\n%s", st.At, held, text)
		}
		if present && countLines(text, "project", "paused", "wait", "piece", "could do nothing", end.Format(config.ClockLayout)) != 1 {
			t.Errorf("the pause hides which wait ends at %v:\n%s", end, text)
		}
	}
	check(end)
	w.clk.Advance(afterNothing)
	check(time.Time{}) // The daemon has not written again yet.
	w.tick()
	check(time.Time{})
	if h := w.wroteOfTheWork().HeldBack; h == nil || h.Why != holdProject || !h.NotBefore.IsZero() {
		t.Errorf("after the wait the daemon wrote %+v", h)
	}
}

func TestTheStatusSaysWhenTheWaitLeavesNoStartThisNight(t *testing.T) {
	for _, row := range []struct {
		name     string
		start    time.Duration
		asked    bool
		paused   bool
		failures int
		noMore   bool
	}{
		{"every piece failed", 23 * time.Hour, false, false, 5, true},
		{"the last half hour begins", 140 * time.Minute, false, false, 1, true},
		{"a request allows the last half hour", 140 * time.Minute, true, false, 1, false},
		{"a project pause during the same request", 140 * time.Minute, true, true, 1, false},
		{"a request ends", 170 * time.Minute, true, false, 1, true},
		{"the wait outlasts a request", 175 * time.Minute, true, false, 1, true},
	} {
		t.Run(row.name, func(t *testing.T) {
			w := newNightWorld(t)
			w.serving("p")
			w.clk.Advance(row.start)
			if row.asked {
				w.asks("mayor")
			}
			w.answers(run.FailToPassWorked{Did: run.DidNothing, Why: run.HinderedFiles, Reason: "disk full"})
			var end time.Time
			for i := range row.failures {
				if i > 0 {
					w.clk.Advance(end.Sub(w.clk.Now()))
				}
				w.ends(w.starts())
				end = w.clk.Now().Add(10 * time.Minute << i)
				w.tick()
			}
			if row.paused {
				_, err := w.svc.Pause(t.Context(), "away")
				must(t, err)
				w.clk.Advance(Tick)
				w.tick()
			}
			if held := w.wroteOfTheWork().HeldBack; held == nil || !held.NotBefore.Equal(end) || row.paused && held.Why != holdProject {
				t.Fatalf("after %d failures the daemon wrote %+v, want the wait until %v", row.failures, held, end)
			}
			_, text, raw := w.saysJSON(w.looks(), "p")
			h := onlyObject(t, raw, "projects")["held_back"].(map[string]any)
			if h["not_before"] != end.Format(time.RFC3339) || (h["no_more_tonight"] == true) != row.noMore {
				t.Errorf("the wait until %v is written as %v", end, h)
			}
			when := end.Format(config.ClockLayout)
			if countLines(text, "wait", "piece", "could do nothing", when) != 1 ||
				(countLines(text, "no more", "this night", when) == 1) != row.noMore || strings.Contains(text, "may start from "+when) != (!row.noMore && !row.paused) {
				t.Errorf("the wait until %v is said as\n%s", end, text)
			}
		})
	}
}

func TestTheStatusDropsAWaitWhenSomebodyAsksAgainBeforeTheNextTick(t *testing.T) {
	w := newNightWorld(t)
	w.serving("p")
	w.answers(run.FailToPassWorked{Did: run.DidNothing, Why: run.HinderedFiles, Reason: "disk full"})
	w.ends(w.starts())
	w.tick()
	end := w.clk.Now().Add(afterNothing)
	w.clk.Advance(time.Minute)
	asked := w.asks("mayor")
	st, text, raw := w.saysJSON(w.looks(), "p")
	p := st.Projects[0]
	if p.Request == nil || !p.Request.Is(asked) || p.CouldDoNothing == nil || !w.wroteOfTheWork().HeldBack.NotBefore.Equal(end) {
		t.Fatalf("the new request and the last tick's wait: %+v", p)
	}
	held := onlyObject(t, raw, "projects")["held_back"].(map[string]any)
	if held["not_before"] != nil || held["no_more_tonight"] != nil || strings.Contains(text, end.Format(config.ClockLayout)) {
		t.Errorf("the old wait survives the request in %v\n%s", held, text)
	}
}

func TestTheStatusChecksTheWaitAgainstTheHoursAndClockAtTheLook(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Berlin")
	must(t, err)
	for _, row := range []struct {
		name    string
		now     time.Time
		hours   config.AfterHours
		request bool
		may     bool
	}{
		{"hours extended under a request", time.Date(2026, 10, 8, 5, 56, 0, 0, time.UTC), config.AfterHours{Start: "02:00", End: "07:00"}, true, true},
		// The first 02:55 is too late, but the second 02:00 allows a start.
		{"the clock goes back", time.Date(2026, 10, 25, 0, 46, 0, 0, time.UTC).In(zone), config.AfterHours{Start: "01:00", End: "03:20"}, false, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			w := newNightWorld(t)
			w.serving("p")
			if row.request {
				w.clk.Advance(row.now.Sub(w.clk.Now()) - 2*time.Minute)
				w.asks("mayor")
			}
			at := row.now.Add(-time.Minute)
			end := at.Add(afterNothing)
			w.keep(w.p.Holds("p"), HoldsWritten{At: at, PID: os.Getpid(), AfterHours: &AfterHoursWritten{
				HeldBack:       &AfterHoursHeld{Why: holdNothingDone, Since: at, NotBefore: end},
				CouldDoNothing: &AfterHoursNothing{Night: at.Format(time.DateOnly), At: at, Reason: "disk full"},
			}})
			_, text, raw := w.statusAt(row.now, row.hours, w.looks(), "p")
			h := onlyObject(t, raw, "projects")["held_back"].(map[string]any)
			when := end.Format(config.ClockLayout)
			if h["not_before"] != end.Format(time.RFC3339) || h["no_more_tonight"] != nil ||
				countLines(text, "wait", when) != 1 || strings.Contains(text, "no more") || strings.Contains(text, "may start from "+when) != row.may {
				t.Errorf("a start is still possible after %v, got %v\n%s", end, h, text)
			}
		})
	}
}

func TestTheStatusIgnoresNoMoreTonightInTheHoldsFile(t *testing.T) {
	w := newNightWorld(t)
	w.serving("p")
	at := w.clk.Now()
	for _, end := range []time.Time{{}, at, at.Add(afterNothing)} {
		w.keep(w.p.Holds("p"), HoldsWritten{At: at, PID: os.Getpid(), AfterHours: &AfterHoursWritten{
			HeldBack:       &AfterHoursHeld{Why: holdNothingDone, Since: at, NotBefore: end, NoMoreTonight: true},
			CouldDoNothing: &AfterHoursNothing{Night: at.Format(time.DateOnly), At: at, Reason: "disk full"},
		}})
		_, text, raw := w.saysJSON(w.looks(), "p")
		h := onlyObject(t, raw, "projects")["held_back"].(map[string]any)
		if _, found := h["no_more_tonight"]; found || strings.Contains(text, "no more") {
			t.Errorf("with a wait until %v the status took the file's answer: %v\n%s", end, h, text)
		}
	}
}

// Of the hours that passed only what is known of them is said: neither a piece
// that failed before them nor work begun before them says that they saw work.
func TestOnlyWhatIsKeptOfTheHoursThatPassedIsSaidOfThem(t *testing.T) {
	t.Parallel()
	hours := (&config.Config{}).Hours().LastPassed(time.Date(2026, 10, 9, 7, 0, 0, 0, time.UTC))
	early, during := hours.Start.Add(-6*time.Hour), hours.Start.Add(time.Hour)
	nights := func(night, before string, began time.Time) *run.FailToPassNights {
		return &run.FailToPassNights{Night: night, NightBefore: before, BeganAt: began}
	}
	failed := func(night string, at time.Time) *AfterHoursNothing { return &AfterHoursNothing{Night: night, At: at} }
	for name, row := range map[string]struct {
		nights  *run.FailToPassNights
		nothing *AfterHoursNothing
		want    AfterHoursPassed
	}{
		"work in them": {nights("2026-10-09", "", during), failed("2026-10-09", during), AfterHoursPassed{}},
		"work of the night before the last begun": {nights("2026-10-10", "2026-10-09", during), nil, AfterHoursPassed{}},
		"work begun before them":                  {nights("2026-10-09", "", early), failed("2026-10-09", during), AfterHoursPassed{Date: "2026-10-09", Kept: nightEarly, BeganAt: early}},
		"a piece that failed in them":             {nil, failed("2026-10-09", during), AfterHoursPassed{Date: "2026-10-09", Kept: nightTried}},
		"a piece that failed before them":         {nights("2026-10-08", "", early), failed("2026-10-09", early), AfterHoursPassed{Date: "2026-10-09", Kept: nightNothing}},
		"a piece of an earlier night":             {nil, failed("2026-10-08", early), AfterHoursPassed{Date: "2026-10-09", Kept: nightNoFile}},
	} {
		if got := kept(AfterHoursProject{PassedNight: passedNight(hours, row.nights, row.nothing)}); got != row.want {
			t.Errorf("%s: %+v, want %+v", name, got, row.want)
		}
	}
}

// A clock set back over the start of the hours takes the time out of them again,
// though their night has begun.
func TestTheHoursAreOffWhileAClockSetBackIsBeforeTheirStart(t *testing.T) {
	t.Parallel()
	zone, err := time.LoadLocation("Europe/Berlin")
	must(t, err)
	cfg := &config.Config{AfterHours: config.AfterHours{Start: "02:30", End: "06:00"}}
	st := afterHoursStatus(t.Context(), config.Paths{Root: t.TempDir()}, cfg, afterHoursLooks{}, "host-a", time.Date(2026, 10, 25, 1, 15, 0, 0, time.UTC).In(zone))
	if st.Hours.On || st.Hours.Night.Date != "2026-10-25" || !st.Hours.Night.Start.Before(st.At) {
		t.Errorf("at 02:15 for the second time the hours are %+v", st.Hours)
	}
	var text bytes.Buffer
	printAfterHoursStatus(&text, cli.Palette{}, st)
	testutil.SaysEach(t, "the status", text.String(), "off", "set back", "2026-10-25 02:30 +02:00", "2026-10-25 06:00 +01:00")
	if strings.Contains(text.String(), "next on") || strings.Contains(text.String(), "on now") {
		t.Errorf("hours that have begun and are off are said to be on, or to come next:\n%s", text.String())
	}
}

// A night that a person had begin early counts from the moment it began, though
// its hours are still to come, and the hours that passed last are missed only
// where they saw no work of their own. Once its own hours have passed, whether
// they saw more of its work is said not to be kept.
func TestANightBegunEarlyCountsFromItsBeginningAndHidesNoMissedOne(t *testing.T) {
	missed := AfterHoursPassed{Date: "2026-10-08", Kept: nightNothing}
	for before, passed := range map[string]AfterHoursPassed{"2026-10-08": {}, "2026-10-07": missed, "": missed} {
		w := newNightWorld(t)
		w.clk.Advance(17 * time.Hour)
		began := w.clk.Now()
		w.keep(w.p.FailToPassNights("p"), &run.FailToPassNights{Version: 1, Night: "2026-10-09", NightBefore: before, BeganAt: began})
		id := w.gave("met", run.FailToPassMet, began.Add(time.Minute))
		w.asks("a-person")
		w.clk.Advance(time.Hour)
		st, text := w.says(w.looks(), "p")
		p := st.Projects[0]
		if p.LastNight == nil || len(p.LastNight.Verdicts) != 1 || p.LastNight.Verdicts[0].Ticket != id || kept(p) != passed || p.Request == nil {
			t.Errorf("with the night before %q the status is %+v, want %+v of the hours that passed", before, p, passed)
		}
		testutil.SaysEach(t, "a night begun early", text, "asked for", "a-person", "2026-10-08 20:00 +00:00", "until 2026-10-09 06:00 +00:00", "that of 2026-10-09")

		w.clk.Advance(10 * time.Hour)
		st, text = w.says(w.looks(), "p")
		if got := kept(st.Projects[0]); got != (AfterHoursPassed{Date: "2026-10-09", Kept: nightEarly, BeganAt: began}) {
			t.Errorf("the morning after a night begun early the status keeps %+v of it", got)
		}
		testutil.SaysEach(t, "the morning after a night begun early the status", text, "that of 2026-10-09", "before its hours", "2026-10-08 20:00 +00:00", "is not kept")
	}
}

// A project whose charter lists nothing has nothing done, so nothing is said of a
// next piece, whatever its daemon wrote, and no look is made at its merged
// tickets. Its pause and that of the machine are said, each with who, when, and
// why, an end where there is one, and the command that lifts it.
func TestTheStatusSaysAProjectThatListsNothingAndEachPause(t *testing.T) {
	w := newNightWorld(t)
	w.keepNights("2026-10-08")
	w.opens = listsNone
	esc := string(rune(0x1b))
	must(t, run.SetAfterHoursPause(w.p, run.Pause{By: "mayor", At: w.clk.Now(), Until: w.clk.Now().Add(3 * time.Hour), Reason: "guests " + aToken}))
	_, err := w.svc.Pause(t.Context(), "the vendor is down "+aToken)
	must(t, err)
	looks := w.looks()
	looks.merged = func(context.Context, *charter.Charter, *run.FailToPassNights, bool) (run.FailToPassWaiting, []run.FailToPassUnread, error) {
		t.Error("the merged tickets of a project that lists nothing are looked at")
		return run.FailToPassWaiting{}, nil, nil
	}
	holdCheckLock(t, w.p, holderLine(t, run.FailToPassHolder{Project: "other" + esc, Work: run.WorkLook, Process: os.Getpid(), Since: w.clk.Now(), Until: w.clk.Now().Add(time.Hour)}))
	st, text := w.says(looks, "p")
	p := st.Projects[0]
	if !p.JobsKnown || len(p.Jobs) != 0 || p.LastNight != nil || p.PassedNight != nil || p.Merged != nil || p.MergedMissing != "" || p.Paused == nil || st.Pause == nil || p.Serving == nil || *p.Serving {
		t.Errorf("the status is %+v", st)
	}
	testutil.SaysEach(t, "the project", logLine(text, "charter"), "lists no job")
	testutil.SaysEach(t, "the project's daemon", logLine(text, "serves"), "no daemon", "this machine")
	testutil.SaysEach(t, "the other project's piece", logLine(text, "going:", "project other"), "the look", "merged tickets", "are due")
	if countLines(text, "by mayor", "since 2026-10-08 03:00 +00:00", "until 2026-10-08 06:00 +00:00", "guests") != 1 ||
		countLines(text, "the project", "paused by", "the vendor is down", "saasy unpause --project p") != 1 {
		t.Errorf("the two pauses are not identified:\n%s", text)
	}
	w.serving("p")
	w.keep(w.p.Holds("p"), HoldsWritten{At: w.clk.Now(), PID: os.Getpid(), AfterHours: &AfterHoursWritten{
		HeldBack: &AfterHoursHeld{Why: holdUnlisted, Since: w.clk.Now()}, CouldDoNothing: &AfterHoursNothing{Night: "2026-10-08", Reason: "disk full", At: w.clk.Now()},
	}})
	_, served, raw := w.saysJSON(looks, "p")
	proj := onlyObject(t, raw, "projects")
	if proj["serving"] != true || proj["daemon_says"] != true || proj["jobs_known"] != true || len(listsOf(t, proj, "jobs")) != 0 {
		t.Errorf("the project beside its daemon is %v", proj)
	}
	for _, key := range []string{"held_back", "could_do_nothing", "last_night", "passed_night", "merged_tickets", "merged_tickets_missing"} {
		if _, present := proj[key]; present {
			t.Errorf("the project with no job has %q in %v", key, proj)
		}
	}
	testutil.SaysEach(t, "beside its daemon the status", logLine(served, "serves"), "a daemon", "this machine")
	for _, text := range []string{text, served} {
		if strings.Contains(text, "next piece") || strings.Contains(text, "held back") || strings.Contains(text, "disk full") {
			t.Errorf("of a project that lists nothing a next piece is said:\n%s", text)
		}
	}

	if st, text := w.says(looks); len(st.Projects) != 0 {
		t.Errorf("with no project registered the status has %+v", st.Projects)
	} else {
		testutil.SaysEach(t, "with no project registered the status", logLine(text, "registered"), "no project")
	}
}

// What a daemon wrote counts only while it holds the project's lease on this
// machine, and the piece it wrote of only while that has a process. Where its
// word is not taken, why is said, and no piece is said not to go on.
func TestTheStatusTakesOnlyTheRunningDaemonsWordAndSaysWhyNot(t *testing.T) {
	ended := exec.Command("true")
	must(t, ended.Run())
	end := time.Date(2026, 10, 8, 2, 0, 0, 0, time.UTC)
	held := func(machine string, pid int, expired bool) LeaseStatus {
		return LeaseStatus{Held: true, Expired: expired, Holder: &LeaseBlob{Machine: machine, PID: pid, ExpiresAt: end}}
	}
	esc, taken := string(rune(0x1b)), AfterHoursNotHeard{}
	for name, row := range map[string]struct {
		lease       LeaseStatus
		wrote, pid  int
		serves      bool
		says, piece bool
		why         AfterHoursNotHeard
		facts       []string
	}{
		"the running daemon's":    {held("host-a", 77, false), 77, os.Getpid(), true, true, true, taken, []string{"check's file", "nights", "could not be read", "a broken disk"}},
		"a piece that ended":      {held("host-a", 77, false), 77, ended.Process.Pid, true, true, false, taken, []string{"has ended", "next tick"}},
		"another process's lease": {held("host-a", 78, false), 77, os.Getpid(), true, false, false, AfterHoursNotHeard{Why: leaseOtherProcess, Process: 78}, []string{"another process", "78"}},
		"another machine's lease": {held("host-b", 77, false), 77, os.Getpid(), true, false, false, AfterHoursNotHeard{Why: leaseOtherMachine, Machine: "host-b"}, []string{"another machine", "host-b"}},
		"a lease run out":         {held("host-a", 77, true), 77, os.Getpid(), true, false, false, AfterHoursNotHeard{Why: leaseRunOut, RanOut: end}, []string{"ran out", "2026-10-08 02:00 +00:00"}},
		"no lease":                {LeaseStatus{}, 77, os.Getpid(), true, false, false, AfterHoursNotHeard{Why: leaseNone}, []string{"nobody holds"}},
		"what is no lease":        {LeaseStatus{Held: true, Problem: "no JSON\n" + aToken}, 77, os.Getpid(), true, false, false, AfterHoursNotHeard{Why: leaseUnreadable, Problem: "no JSON [an Anthropic token removed]"}, []string{"is none", "no JSON"}},
		"nothing written":         {held("host-a", 77, false), 0, os.Getpid(), true, false, false, AfterHoursNotHeard{Why: wroteNothing}, []string{"has written nothing"}},
		"no daemon serving":       {held("host-a", 77, false), 77, os.Getpid(), false, false, false, taken, []string{"no daemon", "serves"}},
	} {
		w := newNightWorld(t)
		if row.serves {
			w.serving("p")
		}
		w.keep(w.p.Holds("p"), HoldsWritten{At: w.clk.Now(), PID: row.wrote, AfterHours: &AfterHoursWritten{
			Piece:          &AfterHoursPiece{Night: "2026-10-08", Process: row.pid, Since: w.clk.Now()},
			HeldBack:       &AfterHoursHeld{Why: holdNights + afterHoursHold(esc), Since: w.clk.Now(), Fault: "a broken disk" + esc},
			CouldDoNothing: &AfterHoursNothing{Night: "2026-10-08", Why: run.HinderedFiles + run.FailToPassHindrance(esc), Reason: "disk full" + esc, At: w.clk.Now()},
		}})
		looks := w.looks()
		looks.lease = func(context.Context, string, time.Time) (LeaseStatus, error) { return row.lease, nil }
		st, text := w.says(looks, "p")
		p := st.Projects[0]
		if p.Serving == nil || *p.Serving != row.serves || p.DaemonSays != row.says || (p.HeldBack != nil) != row.says || (p.CouldDoNothing != nil) != row.says || (len(st.Pieces) == 1) != row.piece {
			t.Errorf("%s: the status is %+v, %+v", name, st.Pieces, p)
		}
		why := taken
		if p.NotHeard != nil {
			why = *p.NotHeard
		}
		if why != row.why || st.PiecesKnown != (row.says || !row.serves) || saysNoPiece(text) != (st.PiecesKnown && !row.piece) {
			t.Errorf("%s: not taken for %+v, want %+v; every piece is known %v\n%s", name, why, row.why, st.PiecesKnown, text)
		}
		line := logLine(text, "what holds", "not known")
		if row.says || !row.serves {
			line = logLine(text, "held back:")
		}
		testutil.SaysEach(t, name, line, row.facts...)
		if row.says {
			testutil.SaysEach(t, name, logLine(text, "could do nothing:"), "check keeps", "cannot be read", "or written", "disk full")
		}
	}
}

// The merged tickets of all projects are looked at within one minute together,
// and last. Those a look did not come to are said to be missing, and nothing
// else is.
func TestTheLookAtTheMergedTicketsHasOneLimitForAllProjectsAndCostsNothingElse(t *testing.T) {
	if mergedLookLimit != time.Minute {
		t.Errorf("the look may take %s", mergedLookLimit)
	}
	was := mergedLookLimit
	t.Cleanup(func() { mergedLookLimit = was })
	mergedLookLimit = 50 * time.Millisecond
	w := newNightWorld(t)
	w.keepNights("2026-10-08")
	looks := w.looks()
	looks.charter = func(_ context.Context, project string) (*charter.Charter, error) {
		return &charter.Charter{Project: project, AfterHours: []charter.Job{charter.JobFailToPass}}, nil
	}
	quick, looked := looks.merged, []string{}
	looks.merged = func(ctx context.Context, ch *charter.Charter, nights *run.FailToPassNights, read bool) (run.FailToPassWaiting, []run.FailToPassUnread, error) {
		looked = append(looked, ch.Project)
		if ch.Project == "p" {
			return quick(ctx, ch, nights, read)
		}
		<-ctx.Done()
		return run.FailToPassWaiting{}, nil, context.Cause(ctx)
	}
	st, text := w.says(looks, "p", "q", "r")
	if !slices.Equal(looked, []string{"p", "q"}) || st.Projects[0].Merged == nil || st.Projects[0].LastNight == nil {
		t.Errorf("the projects looked at are %q, and the first is %+v", looked, st.Projects[0])
	}
	for _, p := range st.Projects[1:] {
		if p.Merged != nil || p.MergedMissing != run.HinderedLate || kept(p).Kept != nightNoFile || len(p.Unread) != 0 {
			t.Errorf("past the limit a project is %+v", p)
		}
	}
	if n := countLines(text, "not counted", "look", "merged tickets", "reached", "time limit"); n != 2 {
		t.Errorf("the missing counts are said %d times:\n%s", n, text)
	}
}

// Each thing that cannot be looked at is named with its reason, on one line and
// with no token, and the rest is said all the same. What only that look could
// tell is not said to be so, or not to be.
func TestTheStatusNamesEachThingItCannotLookAtAndSaysTheRest(t *testing.T) {
	plant := func(path string) func(w *nightWorld, looks *afterHoursLooks) {
		return func(w *nightWorld, _ *afterHoursLooks) {
			path := filepath.Join(w.p.Root, strings.TrimPrefix(path, "/r"))
			must(w.t, os.MkdirAll(filepath.Dir(path), 0o700))
			must(w.t, os.WriteFile(path, []byte("{"), 0o600))
		}
	}
	r := config.Paths{Root: "/r"}
	broken := errors.New("a broken disk\nKEY=" + aToken)
	for part, hinder := range map[AfterHoursPart]func(w *nightWorld, looks *afterHoursLooks){
		PartLock: func(w *nightWorld, _ *afterHoursLooks) { must(w.t, os.Mkdir(w.p.FailToPassLock(), 0o700)) },
		PartCharter: func(w *nightWorld, _ *afterHoursLooks) {
			w.opens = func() (*charter.Charter, error) { return nil, broken }
		},
		PartServing: func(w *nightWorld, _ *afterHoursLooks) {
			must(w.t, os.Symlink(filepath.Join(w.p.Root, "elsewhere"), w.p.ServeLock("p")))
		},
		PartLease: func(_ *nightWorld, looks *afterHoursLooks) {
			looks.lease = func(context.Context, string, time.Time) (LeaseStatus, error) { return LeaseStatus{}, broken }
		},
		PartDaemon:   plant(r.Holds("p")),
		PartRequest:  plant(r.AfterHoursRequest("p")),
		PartNights:   plant(r.FailToPassNights("p")),
		PartVerdicts: plant(r.FailToPassVerdict("p", "ex-0000001")),
		PartRecords: func(_ *nightWorld, looks *afterHoursLooks) {
			looks.merged = func(context.Context, *charter.Charter, *run.FailToPassNights, bool) (run.FailToPassWaiting, []run.FailToPassUnread, error) {
				return run.FailToPassWaiting{}, nil, broken
			}
		},
	} {
		w := newNightWorld(t)
		w.keepNights("2026-10-08")
		w.clk.Advance(17 * time.Hour)
		w.tick()
		if part != PartServing {
			w.serving("p")
		}
		looks := w.looks()
		hinder(w, &looks)
		st, text := w.says(looks, "p")
		p := st.Projects[0]
		of := p.Unread
		if part == PartLock {
			of = st.Unread
		}
		if len(st.Unread)+len(p.Unread) != 1 || !slices.Equal(partsOf(of), []AfterHoursPart{part}) || of[0].Why == "" {
			t.Errorf("%s: the status names %+v and %+v", part, st.Unread, p.Unread)
			continue
		}
		testutil.SaysEach(t, "the status", text, "02:00 to 06:00", "project p")
		if countLines(text, string(part), "could not", "looked at", of[0].Why) != 1 {
			t.Errorf("the failure to read %s lacks its reason:\n%s", part, text)
		}
		for what, said := range map[string]struct{ is, want bool }{
			"the jobs":                {p.JobsKnown, part != PartCharter},
			"whether a daemon serves": {p.Serving != nil, part != PartServing},
			"what holds a piece back": {p.HeldBack != nil, part != PartDaemon && part != PartLease},
			"the last night":          {p.LastNight != nil, part != PartNights},
			"the counts":              {p.Merged != nil, part != PartCharter && part != PartRecords},
			"that no piece goes on":   {saysNoPiece(text), part != PartLock && part != PartDaemon && part != PartLease},
			"that it is not known":    {countLines(text, "whether a piece", "after-hours work", "goes on", "not known") > 0, !st.PiecesKnown},
			"that no verdict was":     {strings.Contains(text, "has given no verdict"), part != PartNights && part != PartVerdicts},
		} {
			if said.is != said.want {
				t.Errorf("%s: %s is said %v\n%s", part, what, said.is, text)
			}
		}
		if p.PassedNight != nil || part == PartRecords && p.MergedMissing != run.HinderedRecords {
			t.Errorf("%s: the status is %+v", part, p)
		}
	}
	// A folder that is not to be entered at all, as one that a session's sandbox
	// closes.
	w := newNightWorld(t)
	file := filepath.Join(t.TempDir(), "file")
	must(t, os.WriteFile(file, nil, 0o600))
	w.p = config.Paths{Root: file}
	st, _ := w.says(w.looks(), "p")
	if got, want := partsOf(st.Unread), []AfterHoursPart{PartPause, PartLock}; !slices.Equal(got, want) {
		t.Errorf("of the machine the status names %q, want %q", got, want)
	}
	if got, want := partsOf(st.Projects[0].Unread), []AfterHoursPart{PartServing, PartRequest, PartProjectPause, PartDaemon, PartNights}; !slices.Equal(got, want) {
		t.Errorf("of the project the status names %q, want %q", got, want)
	}
}

// A lock held by whoever does not say it is said so, with how to find it.
func TestTheStatusSaysALockThatNamesNobody(t *testing.T) {
	w := newNightWorld(t)
	holdCheckLock(t, w.p, "")
	st, text := w.says(w.looks(), "p")
	if st.Lock.State != run.LockHeldUnnamed || len(st.Pieces) != 0 {
		t.Errorf("the status is %+v", st)
	}
	testutil.SaysEach(t, "the status", logLine(text, "lock", "held"), "does not say", "by whom", "lsof "+w.p.FailToPassLock())
	if st.PiecesKnown || saysNoPiece(text) || countLines(text, "goes on", "not known") != 1 {
		t.Errorf("beside a held lock no piece is said to go on:\n%s", text)
	}
}

// Only a lock that is free or names another process tells that a piece is still
// being set up. Beside one that names nobody, or cannot be looked at, that is
// said not to be known, by both commands.
func TestAPieceIsSaidToBeSetUpOnlyWhereTheLockTellsIt(t *testing.T) {
	setUp := []string{"being set up"}
	unknown := []string{"whether", "still being set up", "not known"}
	for name, row := range map[string]struct {
		lock  func(w *nightWorld)
		stage AfterHoursStage
		facts []string
	}{
		"a free lock":       {func(*nightWorld) {}, StageSettingUp, setUp},
		"another's lock":    {func(w *nightWorld) { holdCheckLock(w.t, w.p, holderLine(w.t, checkHolder(os.Getpid(), w.clk.Now()))) }, StageSettingUp, setUp},
		"an unnamed lock":   {func(w *nightWorld) { holdCheckLock(w.t, w.p, "") }, StageNotKnown, unknown},
		"no look at a lock": {func(w *nightWorld) { must(w.t, os.Mkdir(w.p.FailToPassLock(), 0o700)) }, StageNotKnown, unknown},
	} {
		w := newNightWorld(t)
		w.serving("p")
		w.put("going", "")
		piece := w.starts()
		row.lock(w)
		st, text := w.says(w.looks(), "p")
		i := slices.IndexFunc(st.Pieces, func(g AfterHoursGoing) bool { return g.Process == piece.pid })
		if i < 0 || st.Pieces[i].Stage != row.stage {
			t.Errorf("beside %s the status names %+v", name, st.Pieces)
		}
		lease, err := w.looks().lease(t.Context(), "p", w.clk.Now())
		must(t, err)
		served := serveStatus(lease, w.p, "p", "host-a", w.clk.Now())
		if served.AfterHoursPiece == nil || served.AfterHoursPiece.Stage != row.stage {
			t.Errorf("beside %s serve status names %+v", name, served.AfterHoursPiece)
		}
		var own bytes.Buffer
		printOwnPiece(&own, cli.Palette{}, served)
		for what, said := range map[string]string{"the status": text, "serve status": own.String()} {
			process := fmt.Sprintf("process %d", piece.pid)
			line := logLine(said, process, "2026-10-08")
			testutil.SaysEach(t, "beside "+name+" "+what, line, row.facts...)
			if row.stage == StageSettingUp && strings.Contains(line, "not known") {
				t.Errorf("beside %s %s casts doubt on the setup:\n%s", name, what, said)
			}
		}
	}
}

// Its help tells a person what the status rests on, and what it does not know.
func TestTheHelpOfTheStatusSaysWhereWhatItSaysComesFrom(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(newAfterHoursStatusCmd(&cli.Output{}).Long), " ")
	testutil.SaysEach(t, "the help of after-hours status", help, "only reads", "from a session too", "what the project's daemon wrote", "holds the project's lease", "the files the check keeps", "what decided it", "had begin early", "is not known", "one minute", "gives the reason")
	testutil.SaysEach(t, "a night of failures", logLine(strings.ReplaceAll(help, ". ", "\n"), "pieces"), "started", "failed")
	testutil.SaysEach(t, "the look between ticks", help, "wait", "new request", "current hours", "may start", "process", "ended")
}

// afterHoursCommand runs one `saasy after-hours` command, as the root has them.
func afterHoursCommand(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var said, warned bytes.Buffer
	out := &cli.Output{Stdout: &said, Stderr: &warned}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().BoolVar(&out.JSON, "json", false, "")
	run.RegisterCommands(root, out, "test")
	RegisterCommands(root, out, "test")
	root.SetArgs(append([]string{"after-hours"}, args...))
	err = root.ExecuteContext(t.Context())
	return said.String(), warned.String(), err
}

// The group alone shows what its status shows, from a terminal and from every
// session, and as JSON. A zone that cannot be read is named, and the process's
// own then holds. Only a config that does not read is an error.
func TestAfterHoursAloneShowsItsStatusFromAnySession(t *testing.T) {
	p := config.Paths{Root: testutil.TempHome(t)}
	must(t, config.Save(p, &config.Config{SchemaVersion: config.SchemaVersion, Projects: map[string]config.Project{"p": {}}}))
	was := machineZone
	t.Cleanup(func() { machineZone = was })
	machineZone = func() (*time.Location, error) {
		return time.FixedZone("OWN", 3*60*60), errors.New("a broken zone")
	}
	for _, session := range []string{"", config.SessionArchitect, "builder"} {
		t.Setenv(config.EnvSession, session)
		alone, _, err := afterHoursCommand(t)
		status, _, serr := afterHoursCommand(t, "status")
		if err != nil || serr != nil || alone != status {
			t.Errorf("in the session %q alone it says %q, %v, and its status %q, %v", session, alone, err, status, serr)
		}
		testutil.SaysEach(t, "the status", alone, "02:00 to 06:00, OWN (UTC+03:00)", "2026-12-02 02:00 +03:00", "project p")
		if countLines(alone, string(PartZone), "a broken zone", "the zone", "this shell", "the daemon", "may go by another") != 1 {
			t.Errorf("that the shell's zone stands in is not said:\n%s", alone)
		}
		raw, _, err := afterHoursCommand(t, "--json")
		var st AfterHoursStatus
		if must(t, errors.Join(err, json.Unmarshal([]byte(raw), &st))); len(st.Projects) != 1 || !slices.Equal(partsOf(st.Unread), []AfterHoursPart{PartZone}) || st.Hours.Offset != "+03:00" {
			t.Errorf("in the session %q the JSON is %s", session, raw)
		}
	}
	if _, _, err := afterHoursCommand(t, "stauts"); err == nil {
		t.Error("a command of the group that there is none of is taken for none")
	}
	must(t, os.WriteFile(p.Config(), []byte("{"), 0o600))
	if text, _, err := afterHoursCommand(t); err == nil || text != "" {
		t.Errorf("with a config that does not read it says %q, %v", text, err)
	}
}
