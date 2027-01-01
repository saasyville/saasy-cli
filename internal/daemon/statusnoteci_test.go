package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/locks"
)

// What the status note says of the machine's CI lanes.

// seesCI has the note's look at the CI lanes answer with look.
func seesCI(t *testing.T, look func() (lanes.CILook, error)) {
	t.Helper()
	was := lookForNoteCI
	t.Cleanup(func() { lookForNoteCI = was })
	lookForNoteCI = func(config.Paths) (lanes.CILook, error) { return look() }
}

// The note has each gate of the project that has a CI lane or waits for one, by its
// ticket, since when, and with its place among all that wait; every other project's
// and those of no name as numbers; and whose check has every lane. No other
// project is named.
func TestTheNoteHasTheProjectsOwnGatesOfTheCILanesAndOthersAsNumbers(t *testing.T) {
	w, shelf := noteWorld(t)
	w.s.ciLanes = 1
	since := w.clk.Now().Add(-time.Minute)
	at := since.UTC().Format(time.RFC3339)
	by := func(project, id string) lanes.PlaceHolder {
		return lanes.PlaceHolder{Project: project, Ticket: id, PID: 4242, Since: since}
	}
	unread := lanes.PlaceHolder{Err: errors.New("its line could not be read")}
	var look lanes.CILook
	seesCI(t, func() (lanes.CILook, error) { return look, nil })
	part := func(held, others, unknown, waiting, othersWait, unknownWait int, check, jobs string) string {
		return fmt.Sprintf(`{"number":1,"held":%d,"held_by_other_projects":%d,"held_by_unknown_runs":%d,"waiting":%d,"waiting_of_other_projects":%d,"waiting_of_unknown_runs":%d,"whose_check_has_every_ci_lane":"%s","jobs":[%s]}`,
			held, others, unknown, waiting, othersWait, unknownWait, check, jobs)
	}
	for name, c := range map[string]struct {
		look lanes.CILook
		want string
	}{
		"nobody": {lanes.CILook{}, part(0, 0, 0, 0, 0, 0, "none", "")},
		"gates of every kind": {lanes.CILook{
			Held: []lanes.PlaceHolder{by("another-project", "ex-1000009"), by("p", "ex-1000001"), {}, unread},
			Waiting: slices.Concat([]lanes.CIWaiting{
				{PlaceHolder: by("another-project", "ex-1000008"), Kind: lanes.CIRealRun}, {PlaceHolder: by("p", "ex-1000002"), Kind: lanes.CIRealRun},
				{PlaceHolder: by("p", "ex-1000003"), Kind: 35}, {PlaceHolder: unread, Kind: lanes.CIShadow}, {PlaceHolder: by("p", "no ticket's"), Kind: lanes.CIShadow},
			}, slices.Repeat([]lanes.CIWaiting{{PlaceHolder: by("another-project", "ex-1000008"), Kind: lanes.CIShadow}}, 2), slices.Repeat([]lanes.CIWaiting{{Kind: lanes.CIShadow}}, 3)),
		}, part(4, 1, 2, 10, 3, 4, "none", `{"ticket":"ex-1000001","has_ci_lane":true,"since":"`+at+`"},`+
			`{"ticket":"ex-1000002","has_ci_lane":false,"since":"`+at+`","place":2,"kind":"real"},`+
			`{"ticket":"ex-1000003","has_ci_lane":false,"since":"`+at+`","place":3,"kind":"unknown"},`+
			`{"ticket":null,"has_ci_lane":false,"since":"`+at+`","place":5,"kind":"shadow"}`)},
		"this project's check":                 {lanes.CILook{Every: &lanes.PlaceHolder{Project: "p", PID: 7}}, part(0, 0, 0, 0, 0, 0, "this_project", "")},
		"another project's check":              {lanes.CILook{Every: &lanes.PlaceHolder{Project: "another-project", PID: 7}}, part(0, 0, 0, 0, 0, 0, "another_project", "")},
		"a check whose line names nobody":      {lanes.CILook{Every: &lanes.PlaceHolder{}}, part(0, 0, 0, 0, 0, 0, "unknown_project", "")},
		"a check whose line could not be read": {lanes.CILook{Every: &unread}, part(0, 0, 0, 0, 0, 0, "unknown_project", "")},
	} {
		look = c.look
		w.s.sayWork(t.Context(), true)
		raw, err := json.Marshal(shelf.newest(t).Work.CI)
		must(t, err)
		if string(raw) != c.want {
			t.Errorf("%s: the note has\n%s\nwant\n%s", name, raw, c.want)
		}
	}
	for _, note := range shelf.landed {
		if strings.Contains(note, "another-project") || strings.Contains(note, "ex-1000009") || strings.Contains(note, "ex-1000008") {
			t.Errorf("the note names another project's gate:\n%s", note)
		}
	}
}

// The daemon looks at the CI lanes once a tick. A look that fails is said once in
// the log until its reason changes, or until one has worked, and leaves the lanes'
// part null, with a kind of why, and every other part of the note whole.
func TestALookAtTheCILanesThatFailsIsSaidOnceAndLeavesTheRestOfTheNoteWhole(t *testing.T) {
	w, shelf := noteWorld(t)
	looks, one, other := 0, errors.New("one reason"), errors.New("another reason")
	fault := one
	seesCI(t, func() (lanes.CILook, error) { looks++; return lanes.CILook{}, fault })
	w.s.children.add(&child{Ticket: "ex-1000001", Builder: "b", PID: 101, Started: w.clk.Now(), Bound: madeUpBound})
	placeOf(t, w.s.o.Paths, "p", "ex-1000001", 101)
	w.hold(HoldRefused, time.Time{})
	for i, c := range []struct {
		fault error
		said  int
	}{{one, 1}, {one, 1}, {other, 2}, {nil, 2}, {other, 3}, {other, 3}} {
		fault = c.fault
		w.clk.Advance(Tick)
		must(t, w.s.tick(t.Context()))
		if said := countLines(w.logged.String(), "level=WARN", "the CI lanes could not be looked at for the status note"); looks != i+1 || said != c.said {
			t.Errorf("after tick %d: %d looks, and a failure said %d times, want %d\n%s", i+1, looks, said, c.said, w.logged.String())
		}
		work := shelf.newest(t).Work
		raw, err := json.Marshal(work.CI)
		must(t, err)
		const unread = `{"number":1,"held":null,"held_by_other_projects":null,"held_by_unknown_runs":null,"not_known":"ci_lanes_unread","waiting":null,"waiting_of_other_projects":null,"waiting_of_unknown_runs":null,"whose_check_has_every_ci_lane":null,"jobs":null,"jobs_not_known":"ci_lanes_unread"}`
		if (string(raw) == unread) != (c.fault != nil) {
			t.Errorf("after tick %d, a look that gave %v, the note has\n%s", i+1, c.fault, raw)
		}
		if len(work.Runs) != 1 || work.Runs[0].HoldsMachineLane != entries.Yes || work.Machine.Held == nil || *work.Machine.Held != 1 || work.Machine.NotKnown != "" || len(work.Holds) != 1 {
			t.Errorf("after tick %d the rest of the note is not whole: %+v", i+1, work)
		}
	}
}

// Why the line of a lane, an entry, and the check could not be read is in the log,
// all of one look in one line, once until it changes or a look reads every line. It
// is no look that failed, and a line that was read and names nobody is not said.
func TestWhyALineOfTheCILanesCouldNotBeReadIsSaidOnce(t *testing.T) {
	w, _ := noteWorld(t)
	var look lanes.CILook
	seesCI(t, func() (lanes.CILook, error) { return look, nil })
	of := func(lane, entry, check error) lanes.CILook {
		return lanes.CILook{Held: []lanes.PlaceHolder{{Err: lane}}, Waiting: []lanes.CIWaiting{{PlaceHolder: lanes.PlaceHolder{Err: entry}, Kind: lanes.CIShadow}}, Every: &lanes.PlaceHolder{Err: check}}
	}
	lane, entry, check := errors.New("the lane's cause"), errors.New("the entry's cause"), errors.New("the check's cause")
	for i, c := range []struct {
		look      lanes.CILook
		all, said int
	}{{of(nil, nil, nil), 0, 0}, {of(lane, entry, check), 1, 1}, {of(lane, entry, check), 1, 1}, {of(nil, nil, nil), 1, 1}, {of(lane, entry, check), 2, 2}, {of(nil, entry, nil), 2, 3}} {
		look = c.look
		w.clk.Advance(Tick)
		must(t, w.s.tick(t.Context()))
		all, said := countLines(w.logged.String(), "level=WARN", lane.Error(), entry.Error(), check.Error()), countLines(w.logged.String(), "level=WARN", "CI lane")
		if all != c.all || said != c.said || countLines(w.logged.String(), "could not be looked at") != 0 {
			t.Errorf("after tick %d the three causes are in %d lines, want %d, and %d are of the CI lanes, want %d\n%s", i+1, all, c.all, said, c.said, w.logged.String())
		}
	}
}

// Where another process holds the lock of the CI lanes' count all the while, the
// tick waits one second for it and no longer.
func TestTheNotesLookWaitsASecondForTheCountOfTheCILanes(t *testing.T) {
	w, shelf := noteWorld(t)
	p := w.s.o.Paths
	must(t, os.MkdirAll(p.CILanes(), 0o755))
	count, _, err := locks.Take(p.CILanesLock(), "the lock", func(string) bool { return false })
	must(t, err)
	start := time.Now()
	w.s.sayWork(t.Context(), true)
	waited := time.Since(start)
	must(t, locks.LetGo(count))
	if waited < time.Second || countLines(w.logged.String(), "level=WARN", "CI lanes", "for all of 1s") != 1 || shelf.newest(t).Work.CI.NotKnown != entries.CIUnread {
		t.Errorf("it waited %s, want one second: the note has %+v\n%s", waited, shelf.newest(t).Work.CI, w.logged.String())
	}
	w.s.sayWork(t.Context(), true)
	if ci := shelf.newest(t).Work.CI; ci.Held == nil || ci.NotKnown != "" {
		t.Errorf("once the lock is let go: %+v", ci)
	}
}

// How many CI lanes there are is the config's at each tick, and the last that was
// read where it does not read.
func TestTheNoteHasTheNumberOfCILanesOfTheConfigAtThatTick(t *testing.T) {
	w, shelf := noteWorld(t)
	p := w.s.o.Paths
	set := func(n int) {
		cfg, err := config.Read(p)
		must(t, err)
		cfg.Daemon.MaxCILanesPerMachine = n
		must(t, config.Save(p, cfg))
	}
	for _, c := range []struct {
		what string
		to   func()
		want int
	}{
		{"none set", func() {}, config.DefaultMaxCILanesPerMachine},
		{"three", func() { set(3) }, 3},
		{"two", func() { set(2) }, 2},
		{"a config that is none", func() { must(t, os.WriteFile(p.Config(), []byte("not a config"), 0o600)) }, 2},
	} {
		c.to()
		must(t, w.s.tick(t.Context()))
		if got := shelf.newest(t).Work.CI.Number; got != c.want {
			t.Errorf("%s: the note has %d CI lanes, want %d", c.what, got, c.want)
		}
	}
	if countLines(w.logged.String(), "level=WARN", "config could not be read", "max_ci_lanes_per_machine=2") != 1 {
		t.Errorf("the log does not say what number stays:\n%s", w.logged.String())
	}
}

// A tick that finds the same gates writes no note, however long one has waited:
// over the files themselves, the note changes as a gate comes, goes, or moves up.
func TestAWaitForACILaneThatGrowsLongerWritesNoNote(t *testing.T) {
	w, shelf := noteWorld(t)
	p := w.s.o.Paths
	turn := func(id string) *lanes.CITurn {
		return lanes.NewCITurn(p, lanes.CIRealRun, lanes.PlaceHolder{Project: "p", Ticket: id, PID: 4242, Since: w.clk.Now()})
	}
	lane, _, err := turn("ex-1000001").Take(1)
	must(t, err)
	first, second := turn("ex-1000002"), turn("ex-1000003")
	waits := func(turn *lanes.CITurn) {
		got, _, err := turn.Take(1)
		if err != nil || got != nil {
			t.Fatalf("it got a lane %v, %v", got != nil, err)
		}
	}
	step := func(what string, want int, places ...int) {
		t.Helper()
		w.clk.Advance(Tick)
		must(t, w.s.tick(t.Context()))
		var got []int
		for _, j := range shelf.newest(t).Work.CI.Jobs {
			got = append(got, j.Place)
		}
		if len(shelf.landed) != want || fmt.Sprint(got) != fmt.Sprint(places) {
			t.Fatalf("%s: %d notes landed, want %d; the gates stand at %v, want %v", what, len(shelf.landed), want, got, places)
		}
	}
	waits(first)
	waits(second)
	step("the first tick", 1, 0, 1, 2)
	step("the same gates, a tick later", 1, 0, 1, 2)
	step("and another", 1, 0, 1, 2)
	must(t, first.Leave())
	step("one has left", 2, 0, 1)
	must(t, errors.Join(second.Leave(), lane.Close()))
	step("all are done", 3)
	step("none, a tick later", 3)
}
