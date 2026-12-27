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
	cfg := &config.Config{Projects: map[string]config.Project{}}
	for _, name := range projects {
		cfg.Projects[name] = config.Project{}
	}
	st := afterHoursStatus(w.t.Context(), w.p, cfg, looks, "host-a", w.clk.Now())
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
	return st, text.String()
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
	testutil.SaysEach(t, "before the night the status", text, "02:00 to 06:00, UTC", "2026-10-09 02:00 +00:00", "2026-10-09 06:00 +00:00", "no piece of after-hours work goes on",
		"project p", "fail-to-pass", string(holdHours), "2026-10-08 20:00 +00:00", "no night's work of it is kept on this machine", "those of 2026-10-08", "daemon's log", "another machine's run made, which are not checked here: 4")
	if countLines(text, "wait to be checked: 3, 1 of them", "2 more", "not known now", "no network") != 1 {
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
	testutil.SaysEach(t, "while a piece is set up the status", text, "on now", "until 2026-10-09 06:00 +00:00", "being set up", fmt.Sprintf("process %d", piece.pid), "night of 2026-10-09", "since 2026-10-09 02:30 +00:00")

	lost, met := w.merged("lost").ID, w.gave("met", run.FailToPassMet, began.Add(time.Hour))
	release := holdCheckLock(t, w.p, holderLine(t, run.FailToPassHolder{Project: "p", Work: run.WorkCheck, Ticket: met, Process: piece.pid, Since: began, Until: began.Add(time.Hour)}))
	st, text = w.says(w.looks(), "p")
	goes := AfterHoursGoing{Project: "p", Night: "2026-10-09", Stage: StageAtWork, Work: run.WorkCheck, Ticket: met, Process: piece.pid, Since: began, Until: began.Add(time.Hour)}
	if !slices.Equal(st.Pieces, []AfterHoursGoing{goes}) {
		t.Errorf("while a piece goes on the status names %+v, want %+v", st.Pieces, goes)
	}
	testutil.SaysEach(t, "while a piece goes on the status", text, "project p of the night of 2026-10-09", "the check of a merged ticket", met, "until 2026-10-09 03:30 +00:00 at the latest")
	if strings.Contains(text, "set up") {
		t.Errorf("a piece that holds the lock is said to be set up:\n%s", text)
	}

	release()
	w.ends(piece)
	st, text = w.says(w.looks(), "p")
	if p = st.Projects[0]; len(st.Pieces) != 0 || p.HeldBack == nil || *p.HeldBack != (AfterHoursHeld{Why: holdEnded}) {
		t.Errorf("before the daemon has seen the piece's end the status is %+v, held back by %+v", st, p.HeldBack)
	}
	testutil.SaysEach(t, "before the daemon has seen the piece's end the status", text, "no piece of after-hours work goes on", "has ended", "next tick")
	if strings.Contains(text, string(holdGoing)) {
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
	testutil.SaysEach(t, "after a night in which nothing began the status", text, "those of 2026-10-10", "slept", "no daemon", "a pause", "gone all night", "not have listed the job", "failed before its night was kept", "the daemon's log", "another project's work", "that of 2026-10-09")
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
		testutil.SaysEach(t, "in the afternoon after it the status", text, "pieces were started", "those of 2026-10-08", "none could do its work", "last at "+ended.Format(config.ClockLayout), string(run.HinderedFiles), "disk full")
		if strings.Contains(text, "known to have begun") || strings.Count(text, "disk full") != 1 {
			t.Errorf("in the afternoon after it, with %q kept, the status is\n%s", earlier, text)
		}

		w.clk.Advance(16 * time.Hour)
		w.tick()
		st, text = w.says(w.looks(), "p")
		if p = st.Projects[0]; p.CouldDoNothing == nil || *p.CouldDoNothing != nothing || kept(p) != (AfterHoursPassed{Date: "2026-10-09", Kept: later}) {
			t.Errorf("after a later night, with %q kept, the status is %+v", earlier, p)
		}
		testutil.SaysEach(t, "after a later night the status", text, "of the night of 2026-10-08", "disk full", "those of 2026-10-09")
		if strings.Contains(text, "pieces were started") {
			t.Errorf("the earlier night's piece is said to be of the later one:\n%s", text)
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
	testutil.SaysEach(t, "the status", text, "lists no job", "by mayor", "since 2026-10-08 03:00 +00:00, until 2026-10-08 06:00 +00:00: guests", "the project is paused by", "the vendor is down", "saasy unpause --project p", "no daemon of it serves", "project other", "the look at which merged tickets are due")
	w.serving("p")
	w.keep(w.p.Holds("p"), HoldsWritten{At: w.clk.Now(), PID: os.Getpid(), AfterHours: &AfterHoursWritten{
		HeldBack: &AfterHoursHeld{Why: holdUnlisted, Since: w.clk.Now()}, CouldDoNothing: &AfterHoursNothing{Night: "2026-10-08", Reason: "disk full", At: w.clk.Now()},
	}})
	_, served := w.says(looks, "p")
	testutil.SaysEach(t, "beside its daemon the status", served, "a daemon of it serves")
	for _, text := range []string{text, served} {
		if strings.Contains(text, "next piece") || strings.Contains(text, "held back") || strings.Contains(text, "disk full") {
			t.Errorf("of a project that lists nothing a next piece is said:\n%s", text)
		}
	}

	if st, text := w.says(looks); len(st.Projects) != 0 {
		t.Errorf("with no project registered the status has %+v", st.Projects)
	} else {
		testutil.SaysEach(t, "with no project registered the status", text, "no project is registered")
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
		"the running daemon's":    {held("host-a", 77, false), 77, os.Getpid(), true, true, true, taken, []string{string(holdNights), "a broken disk", string(run.HinderedFiles), "disk full"}},
		"a piece that ended":      {held("host-a", 77, false), 77, ended.Process.Pid, true, true, false, taken, []string{"has ended", "next tick", "disk full"}},
		"another process's lease": {held("host-a", 78, false), 77, os.Getpid(), true, false, false, AfterHoursNotHeard{Why: leaseOtherProcess, Process: 78}, []string{"another process", "78"}},
		"another machine's lease": {held("host-b", 77, false), 77, os.Getpid(), true, false, false, AfterHoursNotHeard{Why: leaseOtherMachine, Machine: "host-b"}, []string{"another machine", "host-b"}},
		"a lease run out":         {held("host-a", 77, true), 77, os.Getpid(), true, false, false, AfterHoursNotHeard{Why: leaseRunOut, RanOut: end}, []string{"ran out", "2026-10-08 02:00 +00:00"}},
		"no lease":                {LeaseStatus{}, 77, os.Getpid(), true, false, false, AfterHoursNotHeard{Why: leaseNone}, []string{"nobody holds"}},
		"what is no lease":        {LeaseStatus{Held: true, Problem: "no JSON\n" + aToken}, 77, os.Getpid(), true, false, false, AfterHoursNotHeard{Why: leaseUnreadable, Problem: "no JSON [an Anthropic token removed]"}, []string{"is none", "no JSON"}},
		"nothing written":         {held("host-a", 77, false), 0, os.Getpid(), true, false, false, AfterHoursNotHeard{Why: wroteNothing}, []string{"has written nothing"}},
		"no daemon serving":       {held("host-a", 77, false), 77, os.Getpid(), false, false, false, taken, []string{"no daemon of it serves"}},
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
		if p.DaemonSays != row.says || (p.HeldBack != nil) != row.says || (p.CouldDoNothing != nil) != row.says || (len(st.Pieces) == 1) != row.piece {
			t.Errorf("%s: the status is %+v, %+v", name, st.Pieces, p)
		}
		why := taken
		if p.NotHeard != nil {
			why = *p.NotHeard
		}
		if why != row.why || st.PiecesKnown != (row.says || !row.serves) || strings.Contains(text, "no piece of after-hours work goes on") != (st.PiecesKnown && !row.piece) {
			t.Errorf("%s: not taken for %+v, want %+v; every piece is known %v\n%s", name, why, row.why, st.PiecesKnown, text)
		}
		testutil.SaysEach(t, name, text, row.facts...)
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
	if n := strings.Count(text, "are not counted: "+string(run.HinderedLate)); n != 2 {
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
		testutil.SaysEach(t, "the status", text, string(part)+" could not be looked at: "+of[0].Why, "02:00 to 06:00", "project p")
		for what, said := range map[string]struct{ is, want bool }{
			"the jobs":                {p.JobsKnown, part != PartCharter},
			"whether a daemon serves": {p.Serving != nil, part != PartServing},
			"what holds a piece back": {p.HeldBack != nil, part != PartDaemon && part != PartLease},
			"the last night":          {p.LastNight != nil, part != PartNights},
			"the counts":              {p.Merged != nil, part != PartCharter && part != PartRecords},
			"that no piece goes on":   {strings.Contains(text, "no piece of after-hours work goes on"), part != PartLock && part != PartDaemon && part != PartLease},
			"that it is not known":    {strings.Contains(text, "whether a piece of after-hours work goes on is not known"), !st.PiecesKnown},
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
	testutil.SaysEach(t, "the status", text, "does not say by whom", "lsof "+w.p.FailToPassLock(), "goes on is not known")
	if st.PiecesKnown || strings.Contains(text, "no piece of after-hours work goes on") {
		t.Errorf("beside a held lock no piece is said to go on:\n%s", text)
	}
}

// Only a lock that is free or names another process tells that a piece is still
// being set up. Beside one that names nobody, or cannot be looked at, that is
// said not to be known, by both commands.
func TestAPieceIsSaidToBeSetUpOnlyWhereTheLockTellsIt(t *testing.T) {
	setUp := []string{"being set up"}
	unknown := []string{"whether it is still being set up is not known"}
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
			if testutil.SaysEach(t, "beside "+name+" "+what, said, append(row.facts, fmt.Sprintf("process %d", piece.pid), "2026-10-08")...); row.stage == StageSettingUp && strings.Contains(said, unknown[0]) {
				t.Errorf("beside %s %s does not say that the piece is set up:\n%s", name, what, said)
			}
		}
	}
}

// Its help tells a person what the status rests on, and what it does not know.
func TestTheHelpOfTheStatusSaysWhereWhatItSaysComesFrom(t *testing.T) {
	t.Parallel()
	help := strings.Join(strings.Fields(newAfterHoursStatusCmd(&cli.Output{}).Long), " ")
	testutil.SaysEach(t, "the help of after-hours status", help, "only reads", "from a session too", "what the project's daemon wrote", "holds the project's lease", "the files the check keeps", "what decided it", "pieces were started and failed", "had begin early", "is not known", "one minute", "gives the reason")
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
		if countLines(alone, string(PartZone), "a broken zone", "the zone of this shell", "the daemon may go by another") != 1 {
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
