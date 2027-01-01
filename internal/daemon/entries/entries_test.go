package entries

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/vcs"
)

var noon = time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)

// shelf is the project's records in memory: the note and the lease they hold.
type shelf struct {
	note, lease      []byte
	noteErr, readErr error
}

func (s shelf) KeptStatus(_ context.Context, ref string) ([]byte, error) {
	if ref != NoteRef {
		return nil, fmt.Errorf("asked for %s", ref)
	}
	return s.note, s.noteErr
}

func (s shelf) FetchedRef(context.Context, string) (string, error) {
	if s.lease == nil && s.readErr == nil {
		return "", nil
	}
	return "a commit", nil
}

func (s shelf) ReadLeaseCommit(context.Context, string) ([]byte, error) { return s.lease, s.readErr }

func noteOf(state State, at time.Time) []byte {
	raw, err := Note{SchemaVersion: NoteSchemaVersion, WrittenAt: at, Machine: "host-a", PID: 7, State: state, Work: &Work{}}.Encode()
	if err != nil {
		panic(err)
	}
	return raw
}

func leaseOf(machine string, pid int, until time.Time) []byte {
	raw, err := json.Marshal(Lease{SchemaVersion: LeaseSchemaVersion, Machine: machine, PID: pid, Epoch: 1, TakenAt: noon, ExpiresAt: until})
	if err != nil {
		panic(err)
	}
	return raw
}

// A note counts as now only while the process that wrote it holds the lease
// unexpired, the daemon was at work, and the note is no older than its bound.
// Any other gives the one reason that says most, and is read all the same.
func TestANoteCountsAsNowOnlyWhileItsWriterHoldsTheLeaseAndItIsFresh(t *testing.T) {
	ours := leaseOf("host-a", 7, noon.Add(time.Hour))
	for name, c := range map[string]struct {
		state   State
		age     time.Duration
		lease   []byte
		readErr error
		want    NotNow
	}{
		"at work":                         {AtWork, 0, ours, nil, ""},
		"as old as it may be":             {AtWork, 13 * time.Minute, ours, nil, ""},
		"a daemon killed 14 minutes ago":  {AtWork, 14 * time.Minute, ours, nil, NotNowOld},
		"a first tick not over":           {Starting, 0, ours, nil, NotNowStarting},
		"stopping":                        {Stopping, 0, ours, nil, NotNowStopping},
		"stopped, its lease released":     {Stopped, 0, nil, nil, NotNowStopped},
		"a state not known":               {"resting", 0, ours, nil, NotNowState},
		"another process took the lease":  {AtWork, 0, leaseOf("host-a", 8, noon.Add(time.Hour)), nil, NotNow(LeaseOtherProcess)},
		"another machine took the lease":  {AtWork, 0, leaseOf("host-b", 7, noon.Add(time.Hour)), nil, NotNow(LeaseOtherMachine)},
		"the lease ran out":               {AtWork, 0, leaseOf("host-a", 7, noon), nil, NotNow(LeaseRunOut)},
		"no lease":                        {AtWork, 0, nil, nil, NotNow(LeaseNone)},
		"no lease where one should stand": {AtWork, 0, []byte("{}"), nil, NotNow(LeaseUnreadable)},
		"a commit that is no lease's":     {AtWork, 0, nil, &vcs.NotLeaseCommitError{}, NotNow(LeaseUnreadable)},
		"a lease that cannot be read":     {AtWork, 0, nil, errors.New("an object is missing"), NotNowNoLease},
		"a daemon killed at its start":    {Starting, 0, nil, nil, NotNow(LeaseNone)},
		"as far ahead as it may be":       {AtWork, -time.Minute, ours, nil, ""},
		"two minutes ahead of the clock":  {AtWork, -2 * time.Minute, ours, nil, NotNowAhead},
	} {
		got := ReadHere(t.Context(), shelf{note: noteOf(c.state, noon.Add(-c.age)), lease: c.lease, readErr: c.readErr}, noon)
		if got.Err != nil || got.Note == nil || got.NotNow != c.want {
			t.Errorf("%s: %+v, want it read and not now for %q", name, got, c.want)
		}
	}
}

// No note is told apart from one that cannot be read, and a note of a newer
// saasy with a kind and a key that this one does not know is read whole.
func TestANoteIsReadWithWhatItDoesNotKnowAndNoneIsNoFailure(t *testing.T) {
	read := func(s shelf) Reading { return ReadHere(t.Context(), s, noon) }
	if got := read(shelf{}); got.Note != nil || got.Err != nil {
		t.Errorf("no note: %+v", got)
	}
	for name, s := range map[string]shelf{
		"a store's failure": {noteErr: errors.New("no such object")},
		"no JSON":           {note: []byte("a note")},
		"another shape":     {note: []byte(strings.Replace(string(noteOf(AtWork, noon)), `"schema_version":1`, `"schema_version":2`, 1))},
		"no writer":         {note: []byte(`{"schema_version":1,"written_at":"2026-10-07T12:00:00Z","state":"at_work"}`)},
	} {
		if got := read(s); got.Note != nil || got.Err == nil {
			t.Errorf("%s: %+v, want why it could not be read", name, got)
		}
	}
	newer := `{"schema_version":1,"written_at":"2026-10-07T12:00:00Z","machine":"host-a","pid":7,"state":"at_work","mood":"calm",
		"work":{"runs":null,"runs_not_known":"moon_phase","holds":[{"server":"anthropic","kind":"solar_wind","strength":9}],"tides":[1]}}`
	got := read(shelf{note: []byte(newer), lease: leaseOf("host-a", 7, noon.Add(time.Hour))})
	if got.Err != nil || got.NotNow != "" || got.Note.Work.RunsNotKnown != "moon_phase" || len(got.Note.Work.Holds) != 1 || got.Note.Work.Holds[0].Kind != "solar_wind" {
		t.Errorf("a newer saasy's note: %+v", got)
	}
}

// Why the lease could not be read is kept, and said with the note.
func TestALeaseThatDoesNotReadIsSaidWithTheNote(t *testing.T) {
	for name, s := range map[string]shelf{
		"a store's failure":      {readErr: errors.New("an object is missing")},
		"one that does not read": {lease: []byte("{}")},
	} {
		s.note = noteOf(AtWork, noon)
		src := ReadHere(t.Context(), s, noon).Source()
		if src.LeaseUnread == "" || !strings.Contains(src.Said("the runs", "saasy lanes"), sayNoLease+src.LeaseUnread) {
			t.Errorf("%s: why is lost: %+v", name, src)
		}
	}
	if src := ReadHere(t.Context(), shelf{note: noteOf(AtWork, noon)}, noon).Source(); src.LeaseUnread != "" {
		t.Errorf("no lease is said as one that could not be read: %+v", src)
	}
	if said := ReadHere(t.Context(), shelf{note: noteOf("resting", noon), lease: leaseOf("host-a", 7, noon.Add(time.Hour))}, noon).Source().Said("the runs", "saasy lanes"); !strings.Contains(said, string(NotNowState)+", resting") {
		t.Errorf("a state that is not known is not named: %s", said)
	}
}

// A note over the bound leaves out its longest lists one after another, each
// null with why, and keeps the rest with all they had, a list with nothing in it
// among them; one
// still over with none of them is an error. The note it was made from keeps them
// all.
func TestANoteOverItsBoundLeavesOutAListAndSaysSo(t *testing.T) {
	builder := "b"
	many := func(n int) (out []PassedOver) {
		for i := range n {
			out = append(out, PassedOver{Builder: &builder, Kind: "unregistered", Start: "turn", Tickets: []string{fmt.Sprintf("ex-%07x", i)}, Since: noon})
		}
		return out
	}
	jobs := func(n int) *CILanes {
		count, nobody := n, CheckOfNobody
		return &CILanes{Number: 1, CIJobs: CIJobs{
			LanesHeld: LanesHeld{Held: &count, OtherProjects: &count, UnknownRuns: &count}, Waiting: &count, WaitingOfOther: &count, WaitingUnknown: &count,
			Check: &nobody, Jobs: slices.Repeat([]CIJob{{Ticket: &builder, Since: noon, Place: 1, Kind: RunReal}}, n),
		}}
	}
	ciOf := func(w *Work) CIJobs {
		if w.CI == nil {
			return CIJobs{Jobs: []CIJob{}}
		}
		return w.CI.CIJobs
	}
	n := Note{SchemaVersion: NoteSchemaVersion, WrittenAt: noon, Machine: "host-a", PID: 7, State: AtWork}
	runs, holds, problems := []Run{{Kind: RunReal}}, []Hold{{Server: "anthropic", Kind: "refused"}}, []Problem{}
	manyRuns, manyHolds, manyProblems := slices.Repeat(runs, 1000), slices.Repeat(holds, 2000), slices.Repeat([]Problem{{Kind: "eclipse"}}, 2000)
	for name, c := range map[string]struct {
		work Work
		left int
	}{
		"the Builders passed over":      {Work{Runs: runs, CI: jobs(1), Holds: holds, PassedOver: many(1000), Problems: problems}, 1},
		"and the runs":                  {Work{Runs: manyRuns, RunsMayLack: LocksUnread, CI: jobs(1), Holds: holds, PassedOver: many(1000), Problems: problems}, 2},
		"and the gates of the CI lanes": {Work{Runs: manyRuns, CI: jobs(2000), Holds: holds, PassedOver: many(1000), Problems: problems}, 3},
		"and the holds":                 {Work{Runs: manyRuns, CI: jobs(2000), Holds: manyHolds, PassedOver: many(1000), Problems: problems}, 4},
		"the runs, none passed over":    {Work{Runs: manyRuns, CI: jobs(1), Holds: holds, PassedOver: []PassedOver{}, Problems: problems}, 2},
		"the gates alone, with no run":  {Work{Runs: []Run{}, CI: jobs(2000), Holds: holds, PassedOver: []PassedOver{}, Problems: problems}, 3},
		"and still over its bound":      {Work{Runs: manyRuns, CI: jobs(2000), Holds: manyHolds, PassedOver: many(1000), Problems: manyProblems}, 5},
		"no part of the CI lanes":       {Work{Runs: manyRuns, Holds: manyHolds, PassedOver: many(1000), Problems: problems}, 4},
	} {
		n.Work = &c.work
		was := c.work
		if was.CI != nil {
			ci := *was.CI
			was.CI = &ci
		}
		raw, err := n.Encode()
		if !reflect.DeepEqual(c.work, was) {
			t.Errorf("%s: the note it was made from lost a list", name)
		}
		if c.left == 5 {
			if err == nil {
				t.Errorf("%s: %d bytes and no error", name, len(raw))
			}
			continue
		}
		if err != nil || len(raw) > vcs.MaxOwnBlob {
			t.Fatalf("%s: %d bytes, %v", name, len(raw), err)
		}
		got, err := DecodeNote(raw)
		if err != nil {
			t.Fatal(err)
		}
		w := got.Work
		for i, l := range []struct {
			had      int
			none     bool
			notKnown WhyNot
			whole    bool
		}{
			{len(was.PassedOver), w.PassedOver == nil, w.PassedOverNotKnown, reflect.DeepEqual(w.PassedOver, was.PassedOver)},
			{len(was.Runs), w.Runs == nil, w.RunsNotKnown, reflect.DeepEqual(w.Runs, was.Runs)},
			{len(ciOf(&was).Jobs), ciOf(w).Jobs == nil, ciOf(w).JobsNotKnown, reflect.DeepEqual(ciOf(w).Jobs, ciOf(&was).Jobs)},
			{len(was.Holds), w.Holds == nil, w.HoldsNotKnown, reflect.DeepEqual(w.Holds, was.Holds)},
		} {
			if out := i < c.left && l.had > 0; l.none != out || (l.notKnown == TooLong) != out || l.whole == out {
				t.Errorf("%s: list %d: %+v", name, i+1, l)
			}
		}
		if !reflect.DeepEqual(w.Problems, was.Problems) || (c.left > 1 && w.RunsMayLack != "") {
			t.Errorf("%s: %+v", name, w)
		}
		if w.CI != nil {
			w.CI.Jobs, w.CI.JobsNotKnown = ciOf(&was).Jobs, ""
		}
		if !reflect.DeepEqual(w.CI, was.CI) {
			t.Errorf("%s: the CI lanes' part lost more than its list: %+v", name, w.CI)
		}
	}
	for _, ci := range []*CILanes{nil, jobs(2)} {
		n.Work = &Work{Runs: runs, CI: ci, Holds: holds, PassedOver: many(2), Problems: problems}
		raw, err := n.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeNote(raw); err != nil || !reflect.DeepEqual(*got, n) {
			t.Errorf("a note within the bound reads back as %+v, %v", got, err)
		}
	}
}

// A note of an older saasy, which has nothing of the CI lanes, is read as one that
// lacks them, and not as one where nobody has any.
func TestANoteThatHasNothingOfTheCILanesIsReadAsLackingThem(t *testing.T) {
	older := `{"schema_version":1,"written_at":"2026-10-07T12:00:00Z","machine":"host-a","pid":7,"state":"at_work","work":{"runs":[],"builder_lanes_per_machine":{"number":5,"held":0}}}`
	if n, err := DecodeNote([]byte(older)); err != nil || n.Work == nil || n.Work.CI != nil {
		t.Errorf("an older saasy's note: %+v, %v", n, err)
	}
}

// What is not formed as a kind is never written in a kind's place.
func TestAKindIsNeverAText(t *testing.T) {
	for in, want := range map[string]string{
		"usage_window": "usage_window", "": "unknown", "sk-made-up-1": "unknown", "/a/path": "unknown", "Two words": "unknown", strings.Repeat("a", 65): "unknown",
		"run-place-unusable": "run-place-unusable", "-a": "unknown", "a-": "unknown", "a--b": "unknown", "a_-b": "unknown",
	} {
		if got := KindOf[string](in); got != want {
			t.Errorf("%q as a kind: %q, want %q", in, got, want)
		}
	}
}
