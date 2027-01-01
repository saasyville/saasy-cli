package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// noteRead gives the note on the shelf, or raw in its place, to a reader.
type noteRead struct {
	raw []byte
	err error
}

func (n noteRead) KeptStatus(context.Context, string) ([]byte, error) { return n.raw, n.err }
func (n noteRead) FetchedRef(context.Context, string) (string, error) { return "", nil }
func (n noteRead) ReadLeaseCommit(context.Context, string) ([]byte, error) {
	return nil, errors.New("the lease is read once, by the command")
}

func (n *noteShelf) read() noteRead { return noteRead{raw: []byte(n.landed[len(n.landed)-1])} }

// sessionSees is serve status from the Architect's session, for a person and as
// JSON.
func (w *waitWorld) sessionSees(st LeaseStatus, note entries.Store) (text, raw string) {
	w.t.Helper()
	full := serveStatusByNote(w.t.Context(), st, note, w.s.o.Paths, "p", "host-a", w.clk.Now())
	var out bytes.Buffer
	printDaemonSays(&out, cli.Palette{}, full)
	b, err := json.Marshal(full)
	must(w.t, err)
	return out.String(), string(b)
}

// held is the world's lease as serve status reads it.
func (w *waitWorld) held() LeaseStatus {
	b := w.s.lease.Blob()
	return LeaseStatus{Held: true, Holder: &b, Expired: b.Expired(w.clk.Now())}
}

// From the Architect's session serve status gives, from the note that the daemon
// wrote, each hold, each Builder passed over, and each problem in words made
// from its kind, the runs, and whether starts wait; it says once when the note
// was written and that a terminal says more; and it reads nothing of the holds'
// file.
func TestServeStatusTellsTheSessionTheHoldsAndTheRestFromTheNote(t *testing.T) {
	w, shelf := noteWorld(t)
	at := w.clk.Now()
	tk, nobody := w.file("b", "b's turn", false), w.file("g", "to nobody", false)
	w.hold(HoldWindow, at.Add(time.Hour))
	w.s.holds.put(&Hold{Server: config.ServerOpenAI, Kind: HoldTrouble, Reason: "a server's words", Until: at.Add(time.Hour)}, nil, w.s.log)
	w.s.holds.put(&Hold{Server: config.ServerOpenAI, Account: "plus", Kind: HoldPlanLimit, Message: "a server's words", Since: at, Until: at.Add(time.Hour), TriesEnd: at.Add(planTriesEnd)}, nil, w.s.log)
	w.s.charterSaid = "a file's text"
	w.s.children.add(&child{Ticket: "ex-1000001", Builder: "e", PID: 101, Started: at, Bound: madeUpBound})
	w.tick()
	takeLockAt(t, w.s.o.Paths.FailToPassLock(), "")
	// The CI lanes are in --json alone: no line below is of them.
	seesCI(t, func() (lanes.CILook, error) {
		return lanes.CILook{Held: []lanes.PlaceHolder{{Project: "p", Ticket: "ex-1000001", PID: 101, Since: at}}}, nil
	})
	w.s.sayWork(t.Context(), false)

	text, raw := w.sessionSees(w.held(), shelf.read())
	stamp := at.Format(time.RFC3339)
	lines := strings.Split(strings.TrimSpace(text), "\n")
	want := [][]string{
		{"note the holds", "that this machine's daemon wrote at " + stamp, "`saasy serve status` in your own terminal says more"},
		{"held server openai: passing_trouble, until ", "the server was down, overloaded, or cut its answers short"},
		{"held server anthropic, account plan: usage_window, until ", "the server rejected a usage window of its account"},
		{"held server openai, account plus: plan_limit, since " + stamp, "; a test request the model answers", "its account's ChatGPT plan has reached its usage limit"},
		{"passed over " + entries.SayNoBuilder + ": unregistered", "waiting " + nobody.ID + " (for a run at its turn: ", "saasy ticket update " + nobody.ID},
		{"passed over builder b, account anthropic.plan: usage_window", "waiting " + tk.ID, at.Add(time.Hour).Format(time.RFC3339) + " at the earliest"},
		{"problem charter_holds_dispatch, since " + stamp + ": the charter holds every dispatch until it is mended"},
		{"waiting no run starts while after-hours work goes on this machine, since " + stamp},
		{"running a run of ticket ex-1000001 by builder e, since " + stamp + ", which has not claimed yet"},
	}
	if len(lines) != len(want) {
		t.Fatalf("%d lines, want %d:\n%s", len(lines), len(want), text)
	}
	for _, parts := range want {
		if !slices.ContainsFunc(lines, func(line string) bool {
			return strings.HasPrefix(line, parts[0]) && !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(line, p) })
		}) {
			t.Errorf("no line begins with and holds %q:\n%s", parts, text)
		}
	}
	for _, never := range []string{"a server's words", "a file's text", "OpenAI said"} {
		if strings.Contains(text+raw, never) {
			t.Errorf("serve status from the session says %q", never)
		}
	}
	testutil.SaysEach(t, "--json", raw, `"holds":null`, `"passed_over":null`, `"problems":null`, `"holds_unread":"`, `"status_note":{"written_at":"`+stamp, `"now":true`, `"kind":"usage_window"`,
		`"ci_lanes_per_machine":{`, `"jobs":[{"ticket":"ex-1000001","has_ci_lane":true,"since":"`+stamp+`"}]`)
}

// A note that does not count as now is shown as the last written, with why. A
// note of the state alone says that it gives no more, and that the rest is not
// known.
func TestServeStatusSaysOfANoteThatIsNotNowWhatItLastSaid(t *testing.T) {
	w, shelf := noteWorld(t)
	w.s.writeNote(t.Context(), entries.Starting, nil)
	starting := shelf.read()
	w.hold(HoldRefused, time.Time{})
	w.s.children.add(&child{Ticket: "ex-1000001", Builder: "b", PID: 101, Started: w.clk.Now(), Bound: madeUpBound})
	w.tick()
	w.s.sayWork(t.Context(), false)
	atWork := shelf.read()
	w.s.writeNote(t.Context(), entries.Stopping, w.s.note.work)
	stopping := shelf.read()
	w.s.writeNote(t.Context(), entries.Stopped, nil)
	stopped := shelf.read()
	ours := w.held()
	other := LeaseStatus{Held: true, Holder: &LeaseBlob{Machine: "host-a", PID: 1}}

	for name, c := range map[string]struct {
		note  noteRead
		lease LeaseStatus
		later time.Duration
		why   string
		last  bool // whether it shows what was last at work
	}{
		"a first tick that has not looked yet":   {starting, ours, 0, string(entries.NotNowStarting), false},
		"a daemon killed 14 minutes ago":         {atWork, ours, 14 * time.Minute, string(entries.NotNowOld), true},
		"another process that took the lease":    {atWork, other, 0, string(leaseOtherProcess), true},
		"a lease not known":                      {atWork, LeaseStatus{Unknown: true}, 0, string(entries.NotNowNoLease), true},
		"a stop with a run that goes on":         {stopping, ours, 0, string(entries.NotNowStopping), true},
		"a daemon that stopped and let it go":    {stopped, LeaseStatus{}, 0, string(entries.NotNowStopped), false},
		"a daemon killed, its lease released":    {atWork, LeaseStatus{}, 0, string(leaseNone), true},
		"a lease that ran out without a tick on": {atWork, LeaseStatus{Held: true, Holder: ours.Holder, Expired: true}, 0, string(leaseRunOut), true},
	} {
		w.clk.Advance(c.later)
		text, raw := w.sessionSees(c.lease, c.note)
		w.clk.Advance(-c.later)
		testutil.SaysEach(t, name, text, "the last status note of this machine's daemon", "what goes on since is not known: "+c.why)
		if !strings.Contains(raw, `"now":false,"not_now":"`+c.why) {
			t.Errorf("%s, --json: %s", name, raw)
		}
		past := strings.Contains(text, "\nwas held server anthropic, account plan: refused") && strings.Contains(text, "\nwas running a run of ticket ex-1000001")
		if past != c.last || strings.Contains(text, "\nheld ") || strings.Contains(text, "\nrunning ") || strings.Contains(raw, `"work":null`) == c.last {
			t.Errorf("%s: what was last known is not shown as past:\n%s\n%s", name, text, raw)
		}
		notKnown := strings.Contains(text, "\nunknown "+everyPart+": not known: the note gives the daemon's state alone\n") && strings.Contains(raw, `"holds_unread":"`+sayHoldsNotSaid+`"`)
		if notKnown == c.last || !strings.Contains(raw, `"holds":null`) {
			t.Errorf("%s: whether the rest is not known:\n%s\n%s", name, text, raw)
		}
		// The line on the note says of no part that it comes from a note without it.
		first, _, _ := strings.Cut(text, "\n")
		if strings.Contains(first, everyPart) != c.last || strings.Contains(first, "the holds") != c.last || strings.Contains(first, "the daemon's state and its time") == c.last {
			t.Errorf("%s: what comes from the note: %s", name, first)
		}
	}
}

// everyPart is every part of what the daemon does, as serve status names those
// that are not known.
const everyPart = "the holds, the Builders passed over, the project's problems, the runs, and whether starts wait for after-hours work"

// A note that is too old says each way in which its daemon may have come to write
// none since.
func TestTheWordsOnANoteThatIsTooOldSayEachWayItGotSo(t *testing.T) {
	testutil.SaysEach(t, "an old note", string(entries.NotNowOld), "was killed", "could not renew its lease", "could not write its note")
}

// The line on a note names the parts that it has alone, and each part that it left
// out for its length is said to be not known.
func TestServeStatusNamesFromTheNoteOnlyThePartsThatItHas(t *testing.T) {
	w, _ := noteWorld(t)
	at := w.clk.Now().Format(time.RFC3339)
	for name, c := range map[string]struct {
		work, from string
		notKnown   []string
	}{
		"all five":                     {`"holds":[],"passed_over":[],"problems":[],"runs":[]`, everyPart, nil},
		"no list of those passed over": {`"holds":[],"passed_over":null,"passed_over_not_known":"too_long","problems":[],"runs":[]`, "the holds, the project's problems, the runs, and whether starts wait for after-hours work", []string{"the Builders passed over"}},
		"problems alone":               {`"holds":null,"passed_over":null,"problems":[],"runs":null`, "the project's problems, and whether starts wait for after-hours work", []string{"the holds", "the Builders passed over", "the runs"}},
	} {
		text, _ := w.sessionSees(w.held(), noteRead{raw: []byte(`{"schema_version":1,"written_at":"` + at + `","machine":"host-a","pid":4242,"state":"at_work","work":{` + c.work + `}}`)})
		first, rest, _ := strings.Cut(text, "\n")
		if !strings.HasPrefix(first, "note "+c.from+" ") {
			t.Errorf("%s: what comes from the note: %s", name, first)
		}
		if n := strings.Count(rest, "unknown "); n != len(c.notKnown) {
			t.Errorf("%s: %d parts are not known, want %q:\n%s", name, n, c.notKnown, rest)
		}
		for _, part := range c.notKnown {
			if !strings.Contains("\n"+rest, "\nunknown "+part+": not known") {
				t.Errorf("%s: that %s are not known is not said:\n%s", name, part, rest)
			}
		}
	}
}

// With no note, and with one that does not read, serve status tells the session
// which of the two it is, and that the holds and the rest are not known, since
// their file is closed to it. It does not open that file, which here reads.
func TestServeStatusOpensNoHoldsFileInTheSessionWhereThereIsNoNote(t *testing.T) {
	w, _ := noteWorld(t)
	must(t, os.MkdirAll(filepath.Dir(w.s.o.Paths.Holds("p")), 0o755))
	w.hold(HoldRefused, time.Time{})
	w.s.sayHolds()
	if st := serveStatus(w.held(), w.s.o.Paths, "p", "host-a", w.clk.Now()); len(st.Holds) != 1 || st.HoldsUnread != "" {
		t.Fatalf("the holds' file as a terminal reads it: %+v", st)
	}
	for name, c := range map[string]struct {
		note noteRead
		says string
		kind entries.WhyNone
	}{
		"none":              {noteRead{}, "has written no status note", entries.NoNote},
		"a store's failure": {noteRead{err: errors.New("an object is missing")}, "could not be read: an object is missing", entries.NoteUnread},
		"no JSON":           {noteRead{raw: []byte("a note")}, "could not be read", entries.NoteUnread},
	} {
		text, raw := w.sessionSees(w.held(), c.note)
		said, rest, _ := strings.Cut(text, "\n")
		if !strings.Contains(said, c.says) || strings.Contains(said, "the holds") || !strings.HasPrefix(rest, "unknown "+everyPart+": ") || !strings.Contains(rest, "closed to the Architect's session") || strings.Count(rest, "\n") != 1 {
			t.Errorf("%s:\n%s", name, text)
		}
		testutil.SaysEach(t, name+", --json", raw, `"holds":null`, `"passed_over":null`, `"problems":null`, `"holds_unread":"`+sayHoldsClosed+`"`, `"unread_kind":"`+string(c.kind)+`"`, `"work":null`)
	}
}

// A kind, a start, a starter, and a reason for what is not known that this saasy
// does not know are shown by their names, and the rest of the note with them. A
// hold of such a kind keeps its times and is shown past them, while one whose end
// saasy knows is not; and a run that may have ended is not said to go.
func TestServeStatusShowsAKindItDoesNotKnowByItsName(t *testing.T) {
	w, _ := noteWorld(t)
	at := w.clk.Now().Format(time.RFC3339)
	raw := []byte(`{"schema_version":1,"written_at":"` + at + `","machine":"host-a","pid":4242,"state":"at_work","mood":"calm","work":{
		"runs":[{"ticket":"ex-1000001","builder":"b","kind":"rehearsal","since":"` + at + `","goes":"yes","claimed":"yes","started_by":"the_moon"},{"kind":"unknown","goes":"unknown"}],
		"holds":[{"server":"anthropic","account":"plan","kind":"solar_wind","since":"2020-01-01T00:00:00Z","until":"2020-01-02T00:00:00Z"},{"server":"anthropic","kind":"passing_trouble","until":"2099-01-01T00:00:00Z"},{"server":"openai","kind":"passing_trouble","until":"2020-01-02T00:00:00Z"}],
		"passed_over":null,"passed_over_not_known":"high_tide",
		"problems":[{"kind":"eclipse","since":"` + at + `"}]}}`)
	text, _ := w.sessionSees(w.held(), noteRead{raw: raw})
	testutil.SaysEach(t, "a newer saasy's note", text, "account plan: solar_wind, since 2020-01-01T00:00:00Z, until 2020-01-02T00:00:00Z, when it ends is not known (a reason of kind solar_wind)", "server anthropic: passing_trouble", "the Builders passed over: not known: high_tide", "problem eclipse",
		"\nrunning a run of kind rehearsal of ticket ex-1000001", "started by one of kind the_moon", "\nmay be running a run, real or a shadow's, of a ticket that is not known by "+entries.SayNoBuilder, "whether it still goes could not be told")
	if strings.Contains(text, "server openai") {
		t.Errorf("a hold whose end has passed is shown:\n%s", text)
	}
	raw = []byte(`{"schema_version":1,"written_at":"` + at + `","machine":"host-a","pid":4242,"state":"at_work","work":{"runs":[],"holds":[],"problems":[],
		"passed_over":[{"builder":"b","kind":"no_account","start":"rehearsal","tickets":["ex-1000001"],"since":"` + at + `"}]}}`)
	text, _ = w.sessionSees(w.held(), noteRead{raw: raw})
	testutil.SaysEach(t, "a start that this saasy does not know", text, "passed over builder b: no_account", "waiting ex-1000001 (for a start of kind rehearsal: ")
}

// The help says what serve status reads in the Architect's session, how old a
// note may be, and that nothing goes by it.
func TestTheHelpOfServeStatusSaysWhatItReadsInTheSession(t *testing.T) {
	help := strings.Join(strings.Fields(newStatusCmd(&cli.Output{}).Long), " ")
	testutil.SaysEach(t, "the help", help, "In the Architect's session", "from the status note that the daemon keeps in this machine's records and never pushes", "13 minutes", "Nothing starts, waits, or is held by the note")
}
