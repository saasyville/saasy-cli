package lanes

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// What `saasy lanes` says of the CI lanes, from a terminal and from the daemon's
// status note.

var update = flag.Bool("update", false, "rewrite the golden files")

// isGolden holds got to the golden file of that name.
func isGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		noError(t, errors.Join(os.MkdirAll("testdata", 0o755), os.WriteFile(path, []byte(got), 0o644)))
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (make it with: go test ./internal/lanes/ -update)", err)
	}
	if got != string(want) {
		t.Errorf("it differs from %s:\n%s", path, got)
	}
}

// ciSaid is the part of the report under the CI lanes' heading, and ciJSON the
// same with --json.
func ciSaid(r report) string {
	_, ci, _ := strings.Cut(said(r), "\nCI lanes per machine\n\n")
	return ci
}

func ciJSON(t *testing.T, r report) string {
	t.Helper()
	var v map[string]json.RawMessage
	noError(t, json.Unmarshal([]byte(inJSON(t, r)), &v))
	return string(v["ci_lanes_per_machine"])
}

// asked is when the waits of these tests began.
var asked = time.Date(2026, 10, 11, 9, 30, 0, 0, time.UTC)

// turnOf is the asking of a job of project, whose wait began at asked.
func turnOf(p config.Paths, kind CIJobKind, project, ticket string, pid int) *CITurn {
	return NewCITurn(p, kind, PlaceHolder{Project: project, Ticket: ticket, PID: pid, Since: asked})
}

var sinceOnFile = regexp.MustCompile(`since (\S+)`)

// From a terminal both forms have every lane held and every job that waits, of
// every project, in the order of their turns, with since when and, in words, for
// how long, as of the look; the night's check where it has every lane; and whoever
// a line does not name as unknown, in its place. TAKEN stands for when a lane was
// taken, by the lane's own file.
func TestTheReportShowsWhoHasEachCILaneAndWhatWaitsForOne(t *testing.T) {
	nameless := func(t *testing.T, paths ...string) {
		t.Helper()
		for _, path := range paths {
			noError(t, os.WriteFile(path, []byte("anything"), 0o600))
		}
	}
	var got strings.Builder
	for _, c := range []struct {
		name   string
		lanes  int
		stands func(p config.Paths) (done func())
	}{
		{"no CI lane ever taken", 1, func(config.Paths) func() { return func() {} }},
		{"one held while jobs of two projects wait", 1, func(p config.Paths) func() {
			lane, _ := take(t, turnOf(p, CIRealRun, "shop", "ex-1111111", 4242), 1)
			shadow, real := turnOf(p, CIShadow, "shop", "ex-2222222", 4343), turnOf(p, CIRealRun, "other", "ex-3333333", 4444)
			take(t, shadow, 1)
			take(t, real, 1)
			return func() { noError(t, errors.Join(shadow.Leave(), real.Leave(), lane.Close())) }
		}},
		{"two of three held", 3, func(p config.Paths) func() {
			first, _ := take(t, turnOf(p, CIRealRun, "shop", "ex-1111111", 4242), 3)
			second, _ := take(t, turnOf(p, CIShadow, "other", "ex-2222222", 4343), 3)
			return func() { noError(t, errors.Join(first.Close(), second.Close())) }
		}},
		{"the check with every one while a job waits", 1, func(p config.Paths) func() {
			every, _, err := TakeEveryCILane(p, PlaceHolder{Project: "other", PID: 4545, Since: asked})
			noError(t, err)
			waits := turnOf(p, CIRealRun, "shop", "ex-1111111", 4242)
			take(t, waits, 1)
			return func() { noError(t, errors.Join(waits.Leave(), every.Close())) }
		}},
		{"lines that name nobody", 1, func(p config.Paths) func() {
			lane, _ := take(t, turnOf(p, CIRealRun, "shop", "ex-1111111", 4242), 1)
			first, second := turnOf(p, CIRealRun, "shop", "ex-2222222", 4343), turnOf(p, CIShadow, "shop", "ex-3333333", 4444)
			take(t, first, 1)
			take(t, second, 1)
			nameless(t, p.CILane(1), first.entry.Name(), second.entry.Name())
			return func() { noError(t, errors.Join(first.Leave(), second.Leave(), lane.Close())) }
		}},
		{"a check whose line names nobody", 1, func(p config.Paths) func() {
			every, _ := takeEvery(t, p)
			nameless(t, p.CIEveryLane())
			return func() { noError(t, every.Close()) }
		}},
	} {
		p := config.Paths{Root: t.TempDir()}
		done := c.stands(p)
		before, looked := filesUnder(t, p.Root), time.Now()
		var r report
		r.seeCILanes(p, c.lanes, PlacesWait)
		if r.CI.at.Before(looked) || r.CI.at.After(time.Now()) {
			t.Errorf("%s: a wait counts to %s, and the look was made at %s", c.name, r.CI.at, looked)
		}
		r.CI.at = asked.Add(5 * time.Minute)
		failsFor(t, c.name, r)
		if changed := changedFiles(before, filesUnder(t, p.Root)); len(changed) != 0 {
			t.Errorf("%s: the look changed %v", c.name, changed)
		}
		says := ciSaid(r) + ciJSON(t, r)
		for n := range c.lanes {
			if taken := sinceOnFile.FindStringSubmatch(before[p.CILane(n+1)]); taken != nil {
				says = strings.ReplaceAll(says, taken[1], "TAKEN")
			}
		}
		fmt.Fprintf(&got, "== %s\n%s\n", c.name, says)
		done()
	}
	isGolden(t, "ci_lanes_from_a_terminal.golden", got.String())
}

// A holder whose line could not be read is unknown, with why, and a job of a kind
// that is not known says so, each in its place; and no character of a line acts on
// a terminal.
func TestAJobOfTheCILanesThatIsNotKnownSaysWhy(t *testing.T) {
	gone := errors.New("the disk is gone")
	var r report
	r.CI.found(CILook{
		Held: []PlaceHolder{{Err: gone}},
		Waiting: []CIWaiting{
			{PlaceHolder{Err: gone}, CIRealRun},
			{PlaceHolder{Project: "\x1b[2Jcleared", Ticket: "ex-1111111", PID: 4242, Since: asked}, 35},
		},
		Every: &PlaceHolder{Err: gone},
	}, asked.Add(-time.Hour))
	text, raw := ciSaid(r), ciJSON(t, r)
	for what, facts := range map[string][]string{
		"the check":               {"held", "every one", "project that is not known", gone.Error()},
		"the lane":                {"held", "unknown run", gone.Error()},
		"the job with no line":    {"waits 1", "unknown run", gone.Error()},
		"the one of another kind": {"waits 2", "cleared", "ex-1111111", "4242", "2026-10-11T09:30:00Z", "for 0s", "a kind that is not known"},
	} {
		if lineWith(text, facts...) == "" {
			t.Errorf("%s has no line of its own with %q:\n%s", what, facts, text)
		}
	}
	for _, c := range text {
		if c != '\n' && cli.Unseen(c) {
			t.Errorf("the text holds %U:\n%q", c, text)
		}
	}
	if strings.Count(raw, `"unread":{`) != 3 || !strings.Contains(raw, `"kind":"unknown"`) {
		t.Errorf("--json: %s", raw)
	}
}

// CI lanes that cannot be looked at are said in their place, their lists null and
// not empty, and hide nothing else; and where the machine Builder lanes cannot be,
// the CI lanes are shown still. The hint is to look again where another process
// held the lock of the count all the while, and else to mend.
func TestCILanesThatCannotBeLookedAtAreSaidInTheirPlaceBesideTheRest(t *testing.T) {
	asNoRoot(t)
	w := newBusyWorld(t)
	place, err := TakePlace(w.p, PlacesWait, holderOf("ex-1111111", 4242), nil)
	w.must(err)
	defer place.Close()
	lane, _ := take(t, ciTurn(w.p, CIRealRun, "ex-2222222"), 1)
	defer lane.Close()
	const mend, again = "; mend what keeps saasy from reading it", "; run `saasy lanes` again"
	for name, c := range map[string]struct {
		shut         []string
		held         bool
		codes        []cli.ErrorCode
		says, hushes string
	}{
		"the lock of their count opens for nothing": {shut: []string{w.p.CILanesLock()}, codes: []cli.ErrorCode{CodeCILanesUnreadable}, says: mend, hushes: again},
		"a lane opens for nothing":                  {shut: []string{w.p.CILane(1)}, codes: []cli.ErrorCode{CodeCILanesUnreadable}, says: mend, hushes: again},
		"the lock of their count held on and on":    {held: true, codes: []cli.ErrorCode{CodeCILanesNotCounted}, says: again, hushes: mend},
		"the machine Builder lanes alone":           {shut: []string{w.p.RunPlacesLock()}, codes: []cli.ErrorCode{CodeRunPlaceUnreadable}},
		"both":                                      {shut: []string{w.p.RunPlacesLock(), w.p.CILanesLock()}, codes: []cli.ErrorCode{CodeRunPlaceUnreadable, CodeCILanesUnreadable}, says: mend, hushes: again},
	} {
		modes(t, 0, c.shut...)
		count := func() {}
		if c.held {
			f, _, err := locks.Take(w.p.CILanesLock(), "the lock", func(string) bool { return false })
			w.must(err)
			count = func() { w.must(locks.LetGo(f)) }
		}
		r := w.seen()
		count()
		modes(t, 0o600, c.shut...)
		failsFor(t, name, r, c.codes...)
		text, ci, raw := said(r), ciSaid(r), ciJSON(t, r)
		testutil.SaysEach(t, name, text, w.review.ID, "2 machine Builder lanes")
		if c.codes[0] != CodeRunPlaceUnreadable {
			testutil.SaysEach(t, name+", the machine Builder lanes", text, "2 machine Builder lanes, 1 held", "ticket ex-1111111")
		}
		if c.says == "" {
			testutil.SaysEach(t, name+", the CI lanes", ci, "1 CI lane, 1 held, 0 waiting\n", "ticket ex-2222222")
			continue
		}
		testutil.SaysEach(t, name+", the CI lanes", ci, "  1 CI lane\n    held      not known: ", c.says)
		if strings.Contains(ci, c.hushes) || strings.Count(ci, "\n") != 2 || !strings.HasPrefix(raw, `{"number":1,"held":null,"waiting":null,"unread":{"code":"`+string(c.codes[len(c.codes)-1])+`"`) {
			t.Errorf("%s, the CI lanes:\n%s%s", name, ci, raw)
		}
	}
}

// ciCount is how many gates have a CI lane, and how many wait for one.
type ciCount struct{ held, waiting int }

// ciCounts is a note's CI lanes with the gates of this project, of others, and of
// runs that are not known.
func ciCounts(check entries.CheckOf, own, others, unknown ciCount) *entries.CILanes {
	held, waiting := own.held+others.held+unknown.held, own.waiting+others.waiting+unknown.waiting
	return &entries.CILanes{Number: 9, CIJobs: entries.CIJobs{
		LanesHeld: entries.LanesHeld{Held: &held, OtherProjects: &others.held, UnknownRuns: &unknown.held},
		Waiting:   &waiting, WaitingOfOther: &others.waiting, WaitingUnknown: &unknown.waiting, Check: &check, Jobs: []entries.CIJob{},
	}}
}

// From the Architect's session the note gives each gate of the project that has a
// CI lane or waits for one, with its place among all that wait, other projects' and
// unknown runs' as numbers, and whose check has every lane. Where the note does not
// count as now each is marked as past and no wait is said to go on; and what the
// note does not have is not known, for its own reason, and never none. The line on
// what comes from the note names the CI lanes where it has a part on them alone.
func TestTheNoteTellsTheSessionWhoHasACILaneAndWhatWaitsForOne(t *testing.T) {
	w := newWorld(t)
	first, second := "ex-1111111", "ex-2222222"
	since := written.Add(-time.Minute)
	busy := ciCounts(entries.CheckOfNobody, ciCount{1, 2}, ciCount{2, 3}, ciCount{4, 5})
	busy.Jobs = []entries.CIJob{{Ticket: &first, HasLane: true, Since: written}, {Ticket: &second, Since: since, Place: 2, Kind: entries.RunReal}, {Since: since, Place: 3, Kind: entries.RunShadow}}
	long := *busy
	long.Jobs, long.JobsNotKnown = nil, entries.TooLong
	newer := ciCounts("moon", ciCount{0, 1}, ciCount{}, ciCount{})
	newer.Jobs = []entries.CIJob{{Ticket: &first, Since: since, Place: 1, Kind: "rehearsal"}}
	work := func(ci *entries.CILanes) *entries.Work {
		return &entries.Work{Runs: []entries.Run{}, Machine: counts(0, 0, 0), CI: ci}
	}
	check := func(of entries.CheckOf) *entries.Work { return work(ciCounts(of, ciCount{}, ciCount{0, 1}, ciCount{})) }
	unread := entries.CIJobs{LanesHeld: entries.LanesHeld{NotKnown: entries.CIUnread}, JobsNotKnown: entries.CIUnread}
	var got strings.Builder
	for _, c := range []struct {
		name   string
		work   *entries.Work
		notNow entries.NotNow
	}{
		{"jobs of every kind", work(busy), ""},
		{"jobs of every kind, in a note that is not now", work(busy), entries.NotNowOld},
		{"this project's check", check(entries.CheckOfThisProject), ""},
		{"another project's check", check(entries.CheckOfAnotherProject), ""},
		{"another project's check, in a note that is not now", check(entries.CheckOfAnotherProject), entries.NotNowOld},
		{"the check of an unknown project", check(entries.CheckOfUnknown), ""},
		{"no job at all", work(ciCounts(entries.CheckOfNobody, ciCount{}, ciCount{}, ciCount{})), ""},
		{"a note of an older saasy", work(nil), ""},
		{"lanes that could not be seen", work(&entries.CILanes{CIJobs: unread}), ""},
		{"a note that has the state alone", nil, entries.NotNowStopped},
		{"a list left out of too long a note", work(&long), ""},
		{"kinds of a newer saasy", work(newer), ""},
	} {
		r := w.inSession(entries.Reading{Note: noteWith(entries.AtWork, c.work), NotNow: c.notNow})
		fmt.Fprintf(&got, "== %s\n%s%s\n", c.name, ciSaid(r), ciJSON(t, r))
		of, _, _ := strings.Cut(said(r), "\n")
		part := c.work != nil && c.work.CI != nil
		if strings.Contains(of, "CI lane") != part || strings.Contains(of, "the night's check") != part || !strings.Contains(of, "closed or parked") || !strings.Contains(of, "machine Builder lane") {
			t.Errorf("%s: the line on the note, which has a part on the CI lanes %v: %s", c.name, part, of)
		}
	}
	isGolden(t, "ci_lanes_by_the_note.golden", got.String())
	if fmt.Sprint(*busy.Held, len(busy.Jobs)) != "7 3" {
		t.Errorf("the report changed the note it was given: %+v", busy)
	}
}
