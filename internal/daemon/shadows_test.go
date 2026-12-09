package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The shadows' limits. The window is the shadowing entry's since its roster
// since: full at shadows_per_window shadowed tickets, by the records and by
// the shadows this daemon started whose records are not written yet, a
// ticket counted once whatever its tries and its start, a ticket of its own
// still taken, a start of another entry's or before the window not counted,
// and a move (a later since) starting a new count; the share is read from the
// account's newest reading on this machine (TestTheShareIsReadFromTheAccountsNewestReading),
// none past shadow_usage_max in any window, the run whose reading refuses
// named, a window whose reset has passed unused, and an account with no
// reading yet taking its first. Both through startShadows are
// TestTheShadowsLimitsHoldThroughTheirWiring and
// TestAnotherProjectsReadingRefusesAShadow.
func TestTheShadowsLimitsHold(t *testing.T) {
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	since := now.AddDate(0, 0, -7)
	key := config.Key{Role: "builder", Kind: "code", Harness: "claudecode", Model: "claude-opus-5-5", Effort: "high"}
	other := key
	other.Effort = "low"
	ch := &charter.Charter{Project: "p", ShadowsPerWindow: 2, ShadowUsageMax: 50}
	n := 0
	shadow := func(id string, at time.Time) *ticket.RunRecord {
		n++
		return &ticket.RunRecord{RunID: fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e%02d", n), Ticket: id, Attempt: ticket.AttemptShadow, StartedAt: at,
			RunEntry: ticket.RunEntry{Role: key.Role, Kind: key.Kind, Harness: key.Harness, Model: key.Model, Effort: key.Effort}, BuilderPart: ticket.BuilderPart{Builder: "web", ShadowOf: "x"}}
	}
	used := func(share float64, resets time.Time) []run.Reading {
		return []run.Reading{{UsageWindow: ticket.UsageWindow{Name: "seven_day", Used: share, ResetsAt: resets.Unix()}, RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f01", At: now}}
	}
	later, earlier := now.Add(time.Hour), now.Add(-time.Hour)
	full := "has shadowed 2 tickets since " + charter.DayOf(since).String() + ", its window's start, and shadows_per_window is 2"
	for _, row := range []struct {
		name     string
		since    time.Time
		runs     []*ticket.RunRecord
		started  map[string]shadowStart
		readings []run.Reading
		want     string
	}{
		{name: "no run yet", since: since},
		{name: "the window full", since: since, runs: []*ticket.RunRecord{shadow("ex-0000001", now), shadow("ex-0000002", now), shadow("ex-0000002", now)}, want: full},
		{name: "a ticket counted once, its tries", since: since, runs: []*ticket.RunRecord{shadow("ex-0000001", now), shadow("ex-0000001", now)}},
		{name: "a ticket of the window's own", since: since, runs: []*ticket.RunRecord{shadow("ex-0000001", now), shadow("ex-1234567", now)}},
		{name: "a move starting a new count", since: now.AddDate(0, 0, -1), runs: []*ticket.RunRecord{shadow("ex-0000001", since), shadow("ex-0000002", since)}},
		{name: "the last slot taken by a start whose record is not written", since: since, runs: []*ticket.RunRecord{shadow("ex-0000001", now)}, started: map[string]shadowStart{"ex-0000002": {key: key, at: now}}, want: full},
		{name: "two starts in one tick", since: since, started: map[string]shadowStart{"ex-0000001": {key: key, at: now}, "ex-0000002": {key: key, at: now}}, want: full},
		{name: "a start counted once beside its record", since: since, runs: []*ticket.RunRecord{shadow("ex-0000001", now)}, started: map[string]shadowStart{"ex-0000001": {key: key, at: now}}},
		{name: "starts of another entry's", since: since, started: map[string]shadowStart{"ex-0000001": {key: other, at: now}, "ex-0000002": {key: other, at: now}}},
		{name: "starts before the window", since: since, started: map[string]shadowStart{"ex-0000001": {key: key, at: earlier.AddDate(0, 0, -8)}, "ex-0000002": {key: key, at: earlier.AddDate(0, 0, -8)}}},
		{name: "past its share", since: since, readings: used(0.6, later), want: "account anthropic.plan's seven_day window is 60% used by its newest reading on this machine, run 0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f01's"},
		{name: "at its share", since: since, readings: used(0.5, later)},
		{name: "a window past its reset", since: since, readings: used(0.9, earlier)},
	} {
		all := map[string][]*ticket.RunRecord{}
		for _, r := range row.runs {
			all[r.Ticket] = append(all[r.Ticket], r)
		}
		e := charter.Entry{Key: key, Tier: 3, Since: charter.DayOf(row.since), Reason: "r", Active: true}
		got := shadowWindowRefusal(ch, e, "ex-1234567", all, row.started)
		if got == "" {
			got = shadowUsageRefusal(ch, planKey, row.readings, now)
		}
		if (row.want == "") != (got == "") || !strings.Contains(got, row.want) {
			t.Errorf("%s: %q, want %q", row.name, got, row.want)
		}
	}
}

// A shadow is owed only while its real run started within the shadow entry's
// window, from its roster since, so a move of the entry starts none marked
// for the tier before; and each ticket's refusal is said once, however many
// wait and however many ticks pass, until what is said of it changes, as a
// dead shadow's line is apart from its real run's.
func TestNoShadowIsOwedPastItsEntrysMove(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	s.cap = 2
	moved := clk.Now()
	real := config.Key{Role: "builder", Kind: "code", Harness: "claudecode", Model: "claude-fable-5-1", Effort: "high"}
	key := real
	key.Model = "claude-opus-5-5"
	ch := &charter.Charter{Project: "p",
		Builders: config.Builders{
			"b": {Remote: "git@example.invalid:o/api.git", Harness: "claudecode", Kind: "code", Model: real.Model, Effort: real.Effort, Account: "plan"},
			"c": {Remote: "git@example.invalid:o/api.git", Harness: "claudecode", Kind: "code", Model: key.Model, Effort: key.Effort, Account: "plan"}},
		Roster: &charter.Roster{Entries: []charter.Entry{
			{Key: real, Tier: 5, Since: charter.DayOf(moved.AddDate(0, 0, -30)), Reason: "r", Active: true},
			{Key: key, Tier: 3, Since: charter.DayOf(moved), Reason: "moved", Active: true}}}}
	var owed []shadowOwed
	for _, id := range []string{"ex-0000001", "ex-0000002"} {
		owed = append(owed, shadowOwed{t: &ticket.Ticket{ID: id, Type: ticket.TypeTask, To: "b", Shadow: "c", Level: 2},
			shadowed: &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7b0" + id[len(id)-1:], Ticket: id, StartedAt: moved.AddDate(0, 0, -2)}})
	}
	for range 3 {
		s.startShadows(ch, owed)
	}
	if n := strings.Count(logged.String(), "not owed: its real run started before the shadow's entry's window"); n != 2 || s.children.Count() != 0 {
		t.Errorf("said %d times, want once a ticket; %d started\n%s", n, s.children.Count(), logged.String())
	}
	owed[0].shadowed.RunID = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7b09"
	s.startShadows(ch, owed)
	if n := strings.Count(logged.String(), "not owed"); n != 3 {
		t.Errorf("a refusal that changed is said again: %d lines", n)
	}
	// A dead shadow's line and its real run's are kept apart, by key, each
	// said once.
	for range 2 {
		s.sayDead("ex-0000001", "a dead run's line")
		s.sayDeadAs(keyOf("ex-0000001", true), "ex-0000001", "a dead shadow's line")
	}
	if strings.Count(logged.String(), "a dead run's line") != 1 || strings.Count(logged.String(), "a dead shadow's line") != 1 {
		t.Errorf("a dead shadow's line and its real run's replace each other\n%s", logged.String())
	}
}

// A marked ticket's shadows are settled before its window judges it, and its
// window is judged, and said, only where its tries still owe a try; a ticket
// judged not owed is kept so only once none of its shadows stands
// in_progress. Two tickets of b's, marked for c, whose real runs started
// before a move of c's entry: one whose shadow another machine left
// in_progress, within its bound and then past it, is judged again while it
// stands so, then has it failed and is not owed by its window; one whose
// shadow ended before the move is not owed by its tries, no "not owed" line
// said of it. Once both are kept as not owed, a tick reads no run file.
func TestAMarkedTicketsShadowsAreJudgedBeforeItsWindow(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c"}
	s, clk, logged := daemonOver(t, p, svc)
	ctx, now := t.Context(), clk.Now()
	real := config.Key{Role: "builder", Kind: "code", Harness: "claudecode", Model: "claude-fable-5-1", Effort: "high"}
	key := real
	key.Model = "claude-opus-5-5"
	s.lastCharter = &charter.Charter{Project: "p",
		Builders: config.Builders{
			"b": {Remote: "git@example.invalid:o/api.git", Harness: "claudecode", Kind: "code", Model: real.Model, Effort: real.Effort, Account: "plan"},
			"c": {Remote: "git@example.invalid:o/api.git", Harness: "claudecode", Kind: "code", Model: key.Model, Effort: key.Effort, Account: "plan"}},
		Roster: &charter.Roster{Entries: []charter.Entry{
			{Key: real, Tier: 5, Since: charter.DayOf(now.AddDate(0, 0, -30)), Reason: "r", Active: true},
			{Key: key, Tier: 3, Since: charter.DayOf(now.AddDate(0, 0, -1)), Reason: "moved", Active: true}}}}
	write := func(rec *ticket.RunRecord) {
		t.Helper()
		if err := svc.As(config.ActorSaasy, rec.RunID).WriteRun(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	marked := func(n int, shadowStatus string, shadowStarted time.Time) (*ticket.Ticket, string) {
		t.Helper()
		tk, err := svc.Create(ctx, ticket.Ticket{To: "b", Title: fmt.Sprint("marked ", n), Shadow: "c"})
		if err != nil {
			t.Fatal(err)
		}
		realID, shadowID := fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7d%d0", n), fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7d%d1", n)
		write(&ticket.RunRecord{RunID: realID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, Status: ticket.StatusInReview, StartedAt: now.AddDate(0, 0, -3), Machine: "host-b",
			BuilderPart: ticket.BuilderPart{Builder: "b", BaseCommit: strings.Repeat("a", 40)}})
		write(&ticket.RunRecord{RunID: shadowID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptShadow, Status: shadowStatus, StartedAt: shadowStarted, Machine: "host-b",
			BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: realID, BaseCommit: strings.Repeat("a", 40)}})
		return tk, shadowID
	}
	dead, deadShadow := marked(1, ticket.StatusInProgress, now.Add(-10*time.Minute))
	ended, _ := marked(2, ticket.StatusDone, now.AddDate(0, 0, -3).Add(time.Hour))
	notOwed := func(id string) (n int) {
		for _, line := range strings.Split(logged.String(), "\n") {
			if strings.Contains(line, "shadow is not owed: its real run started before the shadow's entry's window") && strings.Contains(line, id) {
				n++
			}
		}
		return n
	}

	// The dead shadow within its bound: left as it is, its ticket judged
	// again at the next tick; the ended one's ticket not owed by its tries.
	if owed := s.shadowsOwed(); len(owed) != 0 {
		t.Fatalf("owed %+v", owed)
	}
	_, deadKept := s.notOwed[dead.ID]
	_, endedKept := s.notOwed[ended.ID]
	if rec, err := svc.Store.ReadRun(deadShadow); err != nil || rec.Status != ticket.StatusInProgress || deadKept || !endedKept || notOwed(dead.ID)+notOwed(ended.ID) != 0 {
		t.Fatalf("within its bound: the dead shadow %+v (%v), kept as not owed %v and %v, the not-owed lines %d and %d\n%s", rec, err, deadKept, endedKept, notOwed(dead.ID), notOwed(ended.ID), logged.String())
	}

	// Past its bound: failed, and its ticket not owed by its window, said once.
	clk.Advance(boundOf(&ticket.RunRecord{}) + deadPast)
	s.shadowsOwed()
	_, deadKept = s.notOwed[dead.ID]
	if rec, err := svc.Store.ReadRun(deadShadow); err != nil || rec.Status != ticket.StatusFailed || !deadKept || notOwed(dead.ID) != 1 || notOwed(ended.ID) != 0 {
		t.Errorf("past its bound: the dead shadow %+v (%v), kept as not owed %v, the not-owed lines %d and %d\n%s", rec, err, deadKept, notOwed(dead.ID), notOwed(ended.ID), logged.String())
	}
	if s.shadowsOwed(); s.shadowRuns != nil || notOwed(dead.ID) != 1 {
		t.Errorf("both kept as not owed: the run files read %v, the not-owed line said %d times", s.shadowRuns != nil, notOwed(dead.ID))
	}
}

// The usage share is each of the account's windows by its newest reading among
// this machine's runs on it, in any of the machine's projects, from the run
// directories' own copies, another account's and a run with no reading passed
// over, and an account with no run has none. Two nested runs on one account,
// the later-started ending first: its lower reading lets no shadow start past
// the share, the newer reading at the same reset, given a second off, refusing
// it and naming its run; and its higher reading of a window whose readings
// name no reset refuses none the newer, lower one allows.
func TestTheShareIsReadFromTheAccountsNewestReading(t *testing.T) {
	ch := &charter.Charter{Project: "p"}
	ten := time.Date(2026, 10, 30, 10, 0, 0, 0, time.UTC)
	reset, at := ten.Add(5*time.Hour).Unix(), ten.Add(4*time.Hour+5*time.Minute)
	ids := []string{"0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a01", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a02", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a03", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a04"}
	keep := func(p config.Paths, id, project, account string, from, to time.Duration, used float64, resets int64) {
		end := ten.Add(to)
		rec := &ticket.RunRecord{RunID: id, SchemaVersion: ticket.SchemaVersion, Project: project, Ticket: "ex-0000009", RunEntry: claude, Attempt: ticket.AttemptFirst,
			Status: ticket.StatusDone, StartedAt: ten.Add(from), EndedAt: &end, Machine: "host-a", Account: &ticket.RunAccount{Name: account, Kind: "claude"},
			BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}}}
		if used >= 0 {
			rec.UsageAfter = &ticket.RunUsage{Windows: []ticket.UsageWindow{{Name: "five_hour", Used: used, ResetsAt: resets}}}
		}
		keepRecord(t, p, rec)
	}

	// The outer run from 10:00 to 14:00 at 85%; the inner, another
	// project's, from 10:30 to 11:00 at 30%.
	p := config.Paths{Root: t.TempDir()}
	keep(p, ids[0], "p", "plan", 0, 4*time.Hour, 0.85, reset)
	keep(p, ids[1], "other", "plan", 30*time.Minute, time.Hour, 0.30, reset+1)
	keep(p, ids[2], "p", "team", 2*time.Hour, 3*time.Hour, 0.10, reset+3600)
	keep(p, ids[3], "other", "plan", 3*time.Hour, 3*time.Hour+time.Minute, -1, 0)
	if why := shadowUsageRefusal(ch, planKey, (&run.Usage{Paths: p}).Account(planKey, at), at); !strings.Contains(why, "account anthropic.plan's five_hour window is 85% used by its newest reading on this machine, run "+ids[0]+"'s") {
		t.Errorf("the later-started run's lower reading: %q", why)
	}
	if got := (&run.Usage{Paths: p}).Account(config.AccountKey{Server: config.ServerAnthropic, Name: "none"}, at); len(got) != 0 {
		t.Errorf("an account with no run: %+v", got)
	}

	// The outer run, another project's, at 20% at 14:00; the inner at 85% at
	// 11:00; neither names its window's reset.
	p = config.Paths{Root: t.TempDir()}
	keep(p, ids[0], "other", "plan", 0, 4*time.Hour, 0.20, 0)
	keep(p, ids[1], "p", "plan", 30*time.Minute, time.Hour, 0.85, 0)
	if got := (&run.Usage{Paths: p}).Account(planKey, at); len(got) != 1 || got[0].RunID != ids[0] || shadowUsageRefusal(ch, planKey, got, at) != "" {
		t.Errorf("the later-started run's higher reading: %+v refuses %q", got, shadowUsageRefusal(ch, planKey, got, at))
	}
}

// planKey is the account the tests' records of Claude runs name, plan, on
// their harness's server.
var planKey = config.AccountKey{Server: config.ServerAnthropic, Name: "plan"}

// An account is held, counted, mended, and read by its server and its name:
// a window rejected on anthropic.personal holds no Builder on
// openai.personal; a refusal of openai.personal holds it apart from
// anthropic.personal's refused login; a sign-in recorded for personal lifts the refused
// login of anthropic.personal and not the refused account of
// openai.personal; and a run's usage reading on one is never the other's.
func TestAnAccountOfOneNameOnTwoServersSharesNoHoldOrReading(t *testing.T) {
	log, _ := holdLog()
	now := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	on := func(server, kind string) func(r *ticket.RunRecord) {
		return func(r *ticket.RunRecord) {
			r.Account, r.Server = &ticket.RunAccount{Name: "personal", Kind: kind}, server
		}
	}
	anthropic, openai := config.AccountKey{Server: config.ServerAnthropic, Name: "personal"}, config.AccountKey{Server: config.ServerOpenAI, Name: "personal"}
	var h holds
	window := vendorRecord(run.StageSession, limited, rejected(now.Add(time.Hour)), on(anthropic.Server, config.AccountSubscription))
	h.weigh(window, vendorWordOf(window), now, log, mends{})
	if !h.held(anthropic.Server, anthropic.Name, now, log, mends{}) || h.held(openai.Server, openai.Name, now, log, mends{}) {
		t.Errorf("a window rejected on %s: %+v", anthropic, h.accounts)
	}
	h.weigh(vendorRecord(run.StageSession, on(openai.Server, config.AccountAPIKey)), vendorWord{refused: "key_refused"}, now, log, mends{})
	h.weigh(vendorRecord(run.StageSession, on(anthropic.Server, config.AccountSubscription)), vendorWord{refused: refusedLogin, folder: "/f"}, now, log, mends{})
	if o, a := h.accounts[openai], h.accounts[anthropic]; o == nil || o.Kind != HoldRefused || !o.Until.IsZero() || a == nil || a.Kind != HoldRefusedLogin {
		t.Errorf("the refusals held: %+v, %+v", o, a)
	}
	signedIn := mends{signedIn: func(string) (time.Time, error) { return now.Add(time.Minute), nil }}
	h.lapse(now, log, signedIn)
	if a, o := h.accounts[anthropic], h.accounts[openai]; a != nil || o == nil || o.Kind != HoldRefused {
		t.Errorf("a sign-in of personal, the holds left: %v, %v", a, o)
	}

	p := config.Paths{Root: t.TempDir()}
	const onClaude, onCodex = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a11", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a12"
	keepUsage(t, p, onClaude, "personal", now.Add(-2*time.Hour), now.Add(-time.Hour), ticket.UsageWindow{Name: "five_hour", Used: 0.1, Minutes: 300})
	end := now.Add(-time.Hour)
	keepRecord(t, p, &ticket.RunRecord{RunID: onCodex, SchemaVersion: ticket.SchemaVersion, Project: "p", Ticket: "ex-0000009", RunEntry: ticket.BuilderEntry("", config.VendorCodex, "", ""), Attempt: ticket.AttemptFirst,
		Status: ticket.StatusDone, StartedAt: now.Add(-2 * time.Hour), EndedAt: &end, Machine: "host-a", Account: &ticket.RunAccount{Name: "personal", Kind: config.AccountChatGPT}, Server: config.ServerOpenAI,
		UsageAfter: &ticket.RunUsage{Windows: []ticket.UsageWindow{{Name: "five_hour", Used: 0.95, Minutes: 300}}}, BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}}})
	u := &run.Usage{Paths: p}
	for key, want := range map[config.AccountKey]string{anthropic: onClaude, openai: onCodex} {
		if got := u.Account(key, now); len(got) != 1 || got[0].RunID != want {
			t.Errorf("%s's readings: %+v", key, got)
		}
	}
}

// keepUsage keeps this machine's copy (under p) of run id on account, started
// at from and done at to, or still going where to is zero, its usage after its
// session the windows w.
func keepUsage(t *testing.T, p config.Paths, id, account string, from, to time.Time, w ...ticket.UsageWindow) {
	t.Helper()
	rec := &ticket.RunRecord{RunID: id, SchemaVersion: ticket.SchemaVersion, Project: "p", Ticket: "ex-0000009", RunEntry: claude, Attempt: ticket.AttemptFirst,
		Status: ticket.StatusDone, StartedAt: from, Machine: "host-a", Account: &ticket.RunAccount{Name: account, Kind: "claude"},
		UsageAfter: &ticket.RunUsage{Windows: w}, BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}}}
	if to.IsZero() {
		rec.Status = ticket.StatusInProgress
	} else {
		rec.EndedAt = &to
	}
	keepRecord(t, p, rec)
}

// A usage reading counts only within its window's length since it was taken,
// a week where the window names none. A reading past the share that names no
// reset lets a shadow start once that length has passed since its run's end,
// and still refuses one within it.
func TestAUsageReadingCountsWithinItsWindowsLength(t *testing.T) {
	ch := &charter.Charter{Project: "p"}
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	for _, row := range []struct {
		name, window string
		minutes      int
		ago          time.Duration
		refused      bool
	}{
		{name: "five hours, taken six hours ago", window: "five_hour", minutes: 300, ago: 6 * time.Hour},
		{name: "five hours, taken four hours ago", window: "five_hour", minutes: 300, ago: 4 * time.Hour, refused: true},
		{name: "no length, taken eight days ago", window: "seven_day_overage_included", ago: 8 * 24 * time.Hour},
		{name: "no length, taken six days ago", window: "seven_day_overage_included", ago: 6 * 24 * time.Hour, refused: true},
	} {
		p := config.Paths{Root: t.TempDir()}
		keepUsage(t, p, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a05", "plan", now.Add(-row.ago-time.Hour), now.Add(-row.ago), ticket.UsageWindow{Name: row.window, Used: 0.9, Minutes: row.minutes})
		if why := shadowUsageRefusal(ch, planKey, (&run.Usage{Paths: p}).Account(planKey, now), now); (why != "") != row.refused {
			t.Errorf("%s: refused %q", row.name, why)
		}
	}
}

// The machine's scan of the usage readings reads an ended run's copy once,
// since no write follows its run's end, and keeps its readings only while
// they count; a run still going is read at every scan; and a run folder gone
// is let go of, so that a copy kept there again is read afresh.
func TestTheUsageScanReadsAnEndedRunsRecordOnce(t *testing.T) {
	p := config.Paths{Root: t.TempDir()}
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	const ended, going = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a06", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a07"
	five := func(used float64) ticket.UsageWindow {
		return ticket.UsageWindow{Name: "five_hour", Used: used, Minutes: 300}
	}
	week := func(used float64) ticket.UsageWindow { return ticket.UsageWindow{Name: "seven_day", Used: used} }
	keepUsage(t, p, ended, "plan", now.Add(-2*time.Hour), now.Add(-time.Hour), five(0.9))
	keepUsage(t, p, going, "plan", now.Add(-time.Hour), time.Time{}, week(0.2))
	u := &run.Usage{Paths: p}
	shares := func(at time.Time) string {
		var got []string
		for _, r := range u.Account(planKey, at) {
			got = append(got, fmt.Sprintf("%s %.1f", r.Name, r.Used))
		}
		return strings.Join(got, ", ")
	}
	if got := shares(now); got != "five_hour 0.9, seven_day 0.2" {
		t.Fatalf("the first scan: %s", got)
	}
	keepUsage(t, p, ended, "plan", now.Add(-2*time.Hour), now.Add(-time.Hour), five(0.1))
	keepUsage(t, p, going, "plan", now.Add(-time.Hour), time.Time{}, week(0.3))
	if got := shares(now); got != "five_hour 0.9, seven_day 0.3" {
		t.Errorf("the second scan, the ended run's copy read again or the going run's not: %s", got)
	}
	if got := shares(now.Add(5 * time.Hour)); got != "seven_day 0.3" {
		t.Errorf("the ended run's kept reading past its window's length: %s", got)
	}
	if err := os.RemoveAll(p.Run(ended)); err != nil {
		t.Fatal(err)
	}
	shares(now)
	keepUsage(t, p, ended, "plan", now.Add(-2*time.Hour), now.Add(-time.Hour), five(0.1))
	if got := shares(now); got != "five_hour 0.1, seven_day 0.3" {
		t.Errorf("a run folder gone, then kept again: %s", got)
	}
}

// The shadows' books let go of what they no longer need. A start leaves
// shadowStarts once its record is in the records, by the run its child said,
// once its entry's window has moved past it, and once the roster lists its
// entry no more, and one whose record is not written yet stays; a ticket's
// line of shadowSaid leaves once the ticket is no longer owed, its mark
// cleared, and an owed one's stays; and a shadow's line of deadSaid stays
// while its record stands in_progress and leaves once another machine has
// settled it.
func TestTheShadowsBooksLetGo(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c"}
	s, clk, _ := daemonOver(t, p, svc)
	ctx, now := t.Context(), clk.Now()
	key := config.Key{Role: "builder", Kind: "code", Harness: "claudecode", Model: "claude-opus-5-5", Effort: "high"}
	ch := &charter.Charter{Project: "p", Roster: &charter.Roster{Entries: []charter.Entry{{Key: key, Tier: 3, Since: charter.DayOf(now.AddDate(0, 0, -1)), Reason: "r", Active: true}}}}
	var ids []string
	for _, title := range []string{"recorded", "not yet", "past its window", "owed", "vetoed", "dead elsewhere"} {
		tk, err := svc.Create(ctx, ticket.Ticket{To: "b", Title: title, Shadow: "c"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, tk.ID)
	}
	write := func(id, runID, attempt, status, machine string) {
		t.Helper()
		rec := &ticket.RunRecord{RunID: runID, Ticket: id, RunEntry: claude, Attempt: attempt, Status: status, StartedAt: now, Machine: machine,
			BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7c00", BaseCommit: strings.Repeat("a", 40)}}
		if attempt != ticket.AttemptShadow {
			rec.Builder, rec.ShadowOf = "b", ""
		}
		if status == ticket.StatusFailed {
			rec.Failure = &ticket.RunFailure{Stage: run.StageRun, Reason: "its process is gone"}
		}
		if err := svc.As(config.ActorSaasy, runID).WriteRun(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	const recorded, dead = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7c01", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7c06"
	write(ids[0], recorded, ticket.AttemptShadow, ticket.StatusDone, "host-a")
	write(ids[3], "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7c04", ticket.AttemptFirst, ticket.StatusInReview, "host-a")
	write(ids[5], dead, ticket.AttemptShadow, ticket.StatusInProgress, "host-b")

	unlisted := key
	unlisted.Effort = "low"
	s.shadowStarts = map[string]shadowStart{
		ids[0]:       {key: key, at: now, child: &child{runID: recorded}},
		ids[1]:       {key: key, at: now, child: &child{runID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7c02"}},
		ids[2]:       {key: key, at: now.AddDate(0, 0, -2)},
		"ex-0000099": {key: unlisted, at: now},
	}
	s.sayShadow(ids[3], "a ticket's shadow is not started now", "a reason")
	s.sayShadow(ids[4], "a ticket's shadow is not started now", "a reason")
	if _, err := svc.Update(ctx, ids[4], "the Chief's veto", func(x *ticket.Ticket) error { x.Shadow = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	s.startShadows(ch, s.shadowsOwed())
	if _, kept := s.shadowStarts[ids[1]]; len(s.shadowStarts) != 1 || !kept {
		t.Errorf("the starts kept: %v, want %s's alone", s.shadowStarts, ids[1])
	}
	if _, kept := s.shadowSaid[ids[3]]; len(s.shadowSaid) != 1 || !kept {
		t.Errorf("what was said kept: %v, want the owed %s's alone", s.shadowSaid, ids[3])
	}

	s.sayDeadAs(keyOf(ids[5], true), ids[5], "a dead shadow's line")
	s.failOverdue()
	if _, kept := s.deadSaid[keyOf(ids[5], true)]; !kept {
		t.Error("a shadow's dead line went while its record stands in_progress")
	}
	write(ids[5], dead, ticket.AttemptShadow, ticket.StatusFailed, "host-b")
	s.failOverdue()
	if _, kept := s.deadSaid[keyOf(ids[5], true)]; kept {
		t.Error("a shadow's dead line stays after another machine settled its record")
	}
}

// A child refused before any run ID for another run on its repository, exiting
// run.BusyExit, holds no ticket, and a gate-again refused so stays owed, each
// picked again once the repository frees. The pick's half is this package's
// TestARunLockTakenAfterTheStartIsSeen.
func TestARunRefusedForItsRepositoryIsNotHeld(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	program := filepath.Join(t.TempDir(), "saasy")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho \"error: another run is on its repository\" >&2\nexit "+strconv.Itoa(run.BusyExit)+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var err error
	if s.program, err = rememberProgram(program); err != nil {
		t.Fatal(err)
	}
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "busy"})
	if err != nil {
		t.Fatal(err)
	}
	for _, gateAgain := range []bool{false, true} {
		s.launch(tk, s.o.Secrets, time.Hour, gateAgain)
		await(t, logged, "the refused child's end", func() bool {
			return s.children.Count() == 0 && strings.Count(logged.String(), "another run being on its repository") == map[bool]int{false: 1, true: 2}[gateAgain]
		})
	}
	if s.isHeld(tk.ID, tk.Version) || len(s.owedTickets()) != 1 {
		t.Errorf("held %v, owed %v\n%s", s.isHeld(tk.ID, tk.Version), s.owedTickets(), logged.String())
	}
}
