package lanes

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// What `saasy lanes` says from the daemon's status note, over records with no
// git.

var written = time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)

// noteRun is a real run of ticket id for builder that holds a machine Builder
// lane, "" for what is not known.
func noteRun(id, builder string) entries.Run {
	r := entries.Run{Kind: entries.RunReal, Since: &written, Goes: entries.Yes, Claimed: entries.Yes, StartedBy: entries.ByDaemon, HoldsMachineLane: entries.Yes}
	if id != "" {
		r.Ticket = &id
	}
	if builder != "" {
		r.Builder = &builder
	}
	return r
}

func noteWith(state entries.State, work *entries.Work) *entries.Note {
	return &entries.Note{SchemaVersion: entries.NoteSchemaVersion, WrittenAt: written, Machine: "host-a", PID: 7, State: state, Work: work}
}

// inSession is the report from the Architect's session, with what it read of
// the note.
func (w *world) inSession(read entries.Reading) report {
	w.t.Helper()
	w.t.Setenv(config.EnvSession, config.SessionArchitect)
	r := w.seen()
	r.seeNote(read, w.svc, written.Add(5*time.Minute))
	if len(r.errs) != 0 {
		w.t.Errorf("it fails from the session: %v", r.errs)
	}
	return r
}

func counts(held, others, unknown int) entries.MachineLanes {
	return entries.MachineLanes{Number: 2, LanesHeld: entries.LanesHeld{Held: &held, OtherProjects: &others, UnknownRuns: &unknown}}
}

// From the Architect's session the note gives the closed or parked tickets whose
// run still goes, beside the holders that the records count, the project's runs
// that hold a machine Builder lane, and other projects' as a number; one line
// says that this comes from the note and when that was written.
func TestTheNoteTellsTheSessionWhichRunsHoldALane(t *testing.T) {
	w := newBusyWorld(t)
	shadow, unclaimed, older := noteRun(w.closed.ID, "api"), noteRun(w.urgent.ID, "web"), noteRun(w.review.ID, "web")
	shadow.Kind, unclaimed.Claimed, unclaimed.StartedBy, older.HoldsMachineLane = entries.RunShadow, entries.No, entries.ByPerson, entries.No
	work := &entries.Work{Runs: []entries.Run{noteRun(w.closed.ID, "web"), shadow, unclaimed, older}, Machine: counts(6, 2, 1), CI: ciCounts(entries.CheckOfNobody, ciCount{held: 1}, ciCount{waiting: 1}, ciCount{})}
	work.CI.Jobs = []entries.CIJob{{Ticket: &w.review.ID, HasLane: true, Since: written}}
	r := w.inSession(entries.Reading{Note: noteWith(entries.AtWork, work)})
	text := said(r)
	if strings.Count(text, "2026-10-07T12:00:00Z; `saasy lanes` in your own terminal says more") != 1 || strings.Contains(text, "is not looked at") || lineWith(text, "are from the status note", "gates", "CI lane", "the night's check") == "" {
		t.Errorf("where the rest comes from is not said once:\n%s", text)
	}
	repos, machine, _ := strings.Cut(text, "Builder lanes per machine\n")
	machine, ci, _ := strings.Cut(machine, "CI lanes per machine\n")
	testutil.SaysEach(t, "the CI lanes' part", ci, "1 CI lane, 1 held, 1 waiting\n", "held      ticket "+w.review.ID+", since 2026-10-07T12:00:00Z\n", "1 gate of other projects\n")
	if strings.Count(repos, w.closed.ID) != 1 {
		t.Errorf("the closed ticket is not shown once:\n%s", repos)
	}
	testutil.SaysEach(t, "the closed ticket's line", lineWith(repos, w.closed.ID), "held", "builder web", "done", "its run still goes on this machine")
	testutil.SaysEach(t, "the repositories' counts, which leave that ticket out", repos, "2 held by the records  ")
	testutil.SaysEach(t, "the machine's part", machine, "2 machine Builder lanes, 6 held\n", "a shadow run of ticket "+w.closed.ID+" by builder api, since 2026-10-07T12:00:00Z\n", "by 2 runs of other projects", "by 1 unknown run\n")
	testutil.SaysEach(t, "a run a person started", lineWith(machine, w.urgent.ID), "started by a person", "has not claimed yet")
	if strings.Contains(machine, w.review.ID) || strings.Contains(text, "was held") {
		t.Errorf("a run that holds no machine Builder lane is shown as holding one:\n%s", machine)
	}

	var v struct {
		Note  entries.Source `json:"status_note"`
		Repos []struct {
			Held   []json.RawMessage
			ByNote struct {
				Tickets []struct{ Ticket, Status, Goes string } `json:"closed_or_parked_with_a_run"`
			} `json:"by_status_note"`
		} `json:"builder_lanes_per_repo"`
		Machine struct {
			Held        []json.RawMessage
			NotLookedAt string `json:"not_looked_at"`
			ByNote      struct {
				Held   int
				Others int           `json:"held_by_other_projects"`
				Runs   []entries.Run `json:"runs"`
			} `json:"by_status_note"`
		} `json:"builder_lanes_per_machine"`
	}
	raw := inJSON(t, r)
	w.must(json.Unmarshal([]byte(raw), &v))
	left := v.Repos[0].ByNote.Tickets
	if !v.Note.Now || !v.Note.WrittenAt.Equal(written) || len(left) != 1 || left[0].Ticket != w.closed.ID || left[0].Status != ticket.StatusDone || left[0].Goes != "yes" || len(v.Repos[0].Held) != 2 || len(v.Repos[1].ByNote.Tickets) != 0 {
		t.Errorf("--json, the repositories: %s", raw)
	}
	if m := v.Machine; m.Held != nil || m.NotLookedAt == "" || m.ByNote.Held != 6 || m.ByNote.Others != 2 || len(m.ByNote.Runs) != 3 {
		t.Errorf("--json, the machine: %s", raw)
	}
	of := regexp.MustCompile(`Builder lanes per (repo|machine)|(repo|machine) Builder lane|saasy lanes|builder_lanes_per_(repo|machine)|(repo|machine)_builder_lane|CI lane|(every_)?ci_lane`)
	for name, text := range map[string]string{"text": text, "--json": raw} {
		if rest := of.ReplaceAllString(strings.ReplaceAll(text, w.p.Root, ""), ""); strings.Contains(strings.ToLower(rest), "lane") {
			t.Errorf("%s says lanes and not which:\n%s", name, rest)
		}
	}
}

// A note that does not count as now is shown as the last that was written, with
// why, and what of it is not known as not known, its lists null and never empty.
func TestANoteThatIsNotNowOrDoesNotKnowSaysSo(t *testing.T) {
	w := newBusyWorld(t)
	unsure, nameless := noteRun(w.closed.ID, "web"), noteRun("", "")
	unsure.Kind, unsure.HoldsMachineLane, nameless.Goes, nameless.Since = entries.RunUnknown, entries.Unknown, entries.Unknown, nil
	newer := noteRun(w.closed.ID, "web")
	newer.Kind = "rehearsal"
	for name, c := range map[string]struct {
		read entries.Reading
		says []string
		json []string
	}{
		"an old one": {
			entries.Reading{Note: noteWith(entries.AtWork, &entries.Work{Runs: []entries.Run{noteRun(w.closed.ID, "web")}, Machine: counts(1, 0, 0)}), NotNow: entries.NotNowOld},
			[]string{"written at 2026-10-07T12:00:00Z, and what goes on since is not known: " + string(entries.NotNowOld), "was held  " + w.closed.ID, "went on this machine then", "1 held then"},
			[]string{`"now":false`, `"not_now":"` + string(entries.NotNowOld)},
		},
		"a stop": {
			entries.Reading{Note: noteWith(entries.Stopped, nil), NotNow: entries.NotNowStopped},
			[]string{"has stopped", "whether a run of a closed or parked ticket still goes is not known"},
			[]string{`"closed_or_parked_with_a_run":null,"not_known":"state_alone"`, `"runs":null,"runs_not_known":"state_alone"`, `"held_by_other_projects":null`},
		},
		"runs not sure": {
			entries.Reading{Note: noteWith(entries.AtWork, &entries.Work{Runs: []entries.Run{unsure, nameless}, RunsMayLack: entries.LocksUnread, Machine: entries.MachineLanes{LanesHeld: entries.LanesHeld{NotKnown: entries.MachineUnread}}})},
			[]string{"unsure    " + w.closed.ID, "whether its run still goes on this machine could not be told", "unsure    a run, real or a shadow's, of ticket " + w.closed.ID, "whether it holds a machine Builder lane is not known", "held      a run of a ticket that is not known by " + entries.SayNoBuilder, "since when is not known", "whether it still goes could not be told", "could not look at the machine Builder lanes", "whether another run of the project holds one is not known"},
			[]string{`"goes":"unknown"`, `"may_lack":"ticket_unread"`, `"not_known":"machine_builder_lanes_unread"`, `"runs_may_lack":"run_locks_unread"`},
		},
		"a run of a kind of a newer saasy": {
			entries.Reading{Note: noteWith(entries.AtWork, &entries.Work{Runs: []entries.Run{newer}, Machine: counts(1, 0, 0)})},
			[]string{"unsure    " + w.closed.ID, "whether its run still goes on this machine could not be told", "held      a run of kind rehearsal of ticket " + w.closed.ID},
			[]string{`"goes":"unknown"`, `"kind":"rehearsal"`},
		},
		"runs left out, for a reason of a newer saasy": {
			entries.Reading{Note: noteWith(entries.AtWork, &entries.Work{RunsNotKnown: "moon_phase", Machine: counts(1, 0, 0)})},
			[]string{"not known: moon_phase"},
			[]string{`"closed_or_parked_with_a_run":null,"not_known":"moon_phase"`},
		},
	} {
		r := w.inSession(c.read)
		testutil.SaysEach(t, name, said(r), c.says...)
		testutil.SaysEach(t, name+", --json", inJSON(t, r), c.json...)
	}
}

// The help says what the command reads in the Architect's session, how old a
// note may be, and that nothing goes by it.
func TestTheHelpOfSaasyLanesSaysWhatItReadsInTheSession(t *testing.T) {
	help := strings.Join(strings.Fields(lanesHelp), " ")
	testutil.SaysEach(t, "the help", help, "In the Architect's session", "by the status note that this machine's daemon keeps in the project's records here and never pushes", "at most 13 minutes ago", "Nothing starts or waits by the note",
		"each gate of the project", "at which place of all that wait", "how many gates of other projects", "this project's or another's", "has nothing of the CI lanes", "they are not known")
}

// With no note, and with one that cannot be read, the session is told what it is
// told without one, and that there is none or why it cannot be read.
func TestWithNoNoteTheSessionIsToldWhatItWasAndThatThereIsNone(t *testing.T) {
	w := newBusyWorld(t)
	t.Setenv(config.EnvSession, config.SessionArchitect)
	without := said(w.seen())
	for name, c := range map[string]struct {
		read entries.Reading
		says string
		kind entries.WhyNone
	}{
		"none":            {entries.Reading{}, "has written no status note", entries.NoNote},
		"one not to read": {entries.Reading{Err: errors.New("an object is missing")}, "could not be read: an object is missing", entries.NoteUnread},
	} {
		r := w.inSession(c.read)
		first, rest, _ := strings.Cut(said(r), "\n\n")
		if rest != without || !strings.Contains(first, c.says) || strings.Contains(first, "\n") {
			t.Errorf("%s:\n%s", name, said(r))
		}
		if raw := inJSON(t, r); strings.Contains(raw, "by_status_note") || !strings.Contains(raw, `"status_note":{"now":false,"unread":`) || !strings.Contains(raw, `"unread_kind":"`+string(c.kind)+`"`) {
			t.Errorf("%s, --json: %s", name, raw)
		}
	}
}
