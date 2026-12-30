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

// The shadows' tests' entries: fable, the real runs' Builder's, and opus, the
// shadow Builders', two of which may share it.
var (
	fable = config.Key{Role: "builder", Kind: "code", Harness: "claudecode", Model: "claude-fable-5-1", Effort: "high"}
	opus  = config.Key{Role: "builder", Kind: "code", Harness: "claudecode", Model: "claude-opus-5-5", Effort: "high"}
)

// builderOn is a Builder's table on api's repository whose entry is k.
func builderOn(k config.Key) config.Builder {
	return config.Builder{Remote: "git@example.invalid:o/api.git", Harness: k.Harness, Kind: k.Kind, Model: k.Model, Effort: k.Effort, Account: "plan"}
}

// shadowCharter is a charter of commit: b on fable's entry and each of
// shadows on opus's, both entries since since, with batches.
func shadowCharter(commit string, since time.Time, batches []charter.ShadowBatch, shadows ...string) *charter.Charter {
	ch := &charter.Charter{Project: "p", Commit: commit, ShadowUsageMax: 50, ShadowBatches: batches, Builders: config.Builders{"b": builderOn(fable)},
		Roster: &charter.Roster{Entries: []charter.Entry{
			{Key: fable, Tier: 5, Since: charter.DayOf(since), Reason: "r", Active: true},
			{Key: opus, Tier: 3, Since: charter.DayOf(since), Reason: "r", Active: true}}}}
	for _, name := range shadows {
		ch.Builders[name] = builderOn(opus)
	}
	return ch
}

// The shadows' limits. A batch has room until it counts its count of
// tickets: each a shadow of it by the batch's Builder has started, as the
// records hold it whatever its end, a failed and a blocked one among them,
// or as this daemon started it before its record was written; a ticket
// counted once whatever its tries; the ticket judged, counted already, never
// refused for room; a shadow of another Builder's, one on the same roster
// entry among them, or of a real run outside the batch's levels or dates, not
// counted; and a shadow whose real run's record cannot be found placed by its
// own level and start. The share is read from the account's newest reading
// on this machine (TestTheShareIsReadFromTheAccountsNewestReading), none past
// shadow_usage_max in any window, the run whose reading refuses named, a
// window whose reset has passed unused, and an account with no reading yet
// taking its first. Both through startShadows are
// TestTheShadowsLimitsHoldThroughTheirWiring and
// TestAnotherProjectsReadingRefusesAShadow.
func TestTheShadowsLimitsHold(t *testing.T) {
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	from := now.AddDate(0, 0, -7)
	ch := shadowCharter("", from, []charter.ShadowBatch{
		{Builder: "c", Levels: []int{3}, Count: 2, From: charter.DayOf(from)},
		{Builder: "g", Levels: []int{3}, Count: 2, From: charter.DayOf(from)}}, "c", "g")
	n := 0
	id := func() string { n++; return fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d%04d", n) }
	// shadow is a shadow of ticket tk by builder, of status, beside its real
	// run at level, started claimed, or, where level is below 0, with no real
	// run's record found, its own record at -level.
	shadow := func(tk, builder, status string, level int, claimed time.Time) []*ticket.RunRecord {
		real := &ticket.RunRecord{RunID: id(), Ticket: tk, Attempt: ticket.AttemptFirst, Level: level, StartedAt: claimed, BuilderPart: ticket.BuilderPart{Builder: "b", BaseCommit: strings.Repeat("a", 40)}}
		sh := &ticket.RunRecord{RunID: id(), Ticket: tk, Attempt: ticket.AttemptShadow, Status: status, Level: level, StartedAt: now, BuilderPart: ticket.BuilderPart{Builder: builder, ShadowOf: real.RunID}}
		if level < 0 {
			sh.Level, sh.ShadowOf, sh.StartedAt = -level, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1dffff", claimed
			return []*ticket.RunRecord{sh}
		}
		return []*ticket.RunRecord{real, sh}
	}
	runs := func(lists ...[]*ticket.RunRecord) (all []*ticket.RunRecord) {
		for _, l := range lists {
			all = append(all, l...)
		}
		return all
	}
	done, failed, blocked := ticket.StatusDone, ticket.StatusFailed, ticket.StatusBlocked
	used := func(share float64, resets time.Time) []run.Reading {
		return []run.Reading{{UsageWindow: ticket.UsageWindow{Name: "seven_day", Used: share, ResetsAt: resets.Unix()}, RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f01", At: now}}
	}
	later, earlier := now.Add(time.Hour), now.Add(-time.Hour)
	full := `the batch full: the [[shadow_batch]] of builder "c" from ` + charter.DayOf(from).String() + " has shadowed tickets up to its count, 2 (2 counted)"
	for _, row := range []struct {
		name     string
		runs     []*ticket.RunRecord
		started  map[string]shadowStart
		readings []run.Reading
		want     string
	}{
		{name: "no run yet"},
		{name: "the batch full", runs: runs(shadow("ex-0000001", "c", failed, 3, now), shadow("ex-0000002", "c", done, 3, now), shadow("ex-0000002", "c", done, 3, now)), want: full},
		{name: "a failed and a blocked shadow counted", runs: runs(shadow("ex-0000001", "c", failed, 3, now), shadow("ex-0000002", "c", blocked, 3, now)), want: full},
		{name: "a ticket counted once, its tries", runs: runs(shadow("ex-0000001", "c", failed, 3, now), shadow("ex-0000001", "c", done, 3, now))},
		{name: "the ticket judged counted already", runs: runs(shadow("ex-0000001", "c", done, 3, now), shadow("ex-1234567", "c", failed, 3, now))},
		{name: "another Builder's on the same entry", runs: runs(shadow("ex-0000001", "g", done, 3, now), shadow("ex-0000002", "g", done, 3, now))},
		{name: "real runs outside the batch", runs: runs(shadow("ex-0000001", "c", done, 4, now), shadow("ex-0000002", "c", done, 3, from.Add(-time.Minute)))},
		{name: "real runs not found, by the shadows' own level and start", runs: runs(shadow("ex-0000001", "c", done, -3, now), shadow("ex-0000002", "c", done, -3, now)), want: full},
		{name: "real runs not found, the shadows' own level outside", runs: runs(shadow("ex-0000001", "c", done, -3, now), shadow("ex-0000002", "c", done, -2, now))},
		{name: "the last place taken by a start whose record is not written", runs: shadow("ex-0000001", "c", done, 3, now), started: map[string]shadowStart{"ex-0000002": {builder: "c", level: 3, claimed: now}}, want: full},
		{name: "two starts in one tick", started: map[string]shadowStart{"ex-0000001": {builder: "c", level: 3, claimed: now}, "ex-0000002": {builder: "c", level: 3, claimed: now}}, want: full},
		{name: "a start counted once beside its record", runs: shadow("ex-0000001", "c", done, 3, now), started: map[string]shadowStart{"ex-0000001": {builder: "c", level: 3, claimed: now}}},
		{name: "starts of another Builder's on the same entry", started: map[string]shadowStart{"ex-0000001": {builder: "g", level: 3, claimed: now}, "ex-0000002": {builder: "g", level: 3, claimed: now}}},
		{name: "starts of real runs outside the batch", started: map[string]shadowStart{"ex-0000001": {builder: "c", level: 2, claimed: now}, "ex-0000002": {builder: "c", level: 3, claimed: from.Add(-time.Minute)}}},
		{name: "past its share", readings: used(0.6, later), want: "account anthropic.plan's seven_day window is 60% used by its newest reading on this machine, run 0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f01's"},
		{name: "at its share", readings: used(0.5, later)},
		{name: "a window past its reset", readings: used(0.9, earlier)},
	} {
		all := map[string][]*ticket.RunRecord{}
		for _, r := range row.runs {
			all[r.Ticket] = append(all[r.Ticket], r)
		}
		tk := &ticket.Ticket{ID: "ex-1234567", Type: ticket.TypeTask, To: "b", Shadow: "c", Level: 3}
		got := owedNone(ch, tk, &ticket.RunRecord{RunID: id(), Ticket: tk.ID, Level: 3, StartedAt: now}, all, row.started)
		if got == "" {
			got = shadowUsageRefusal(ch, planKey, row.readings, now)
		}
		if (row.want == "") != (got == "") || !strings.Contains(got, row.want) {
			t.Errorf("%s: %q, want %q", row.name, got, row.want)
		}
	}
}

// claimedFor files a task of b's at level 3 marked to be shadowed by shadow,
// and writes its real run's record as its claim leaves it, another machine's:
// its base known, its level, copied at the claim, level, and its start
// started.
func claimedFor(t *testing.T, svc *ticket.Service, title, shadow string, level int, started time.Time, runID string) *ticket.Ticket {
	t.Helper()
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "b", Title: title, Shadow: shadow, Level: 3})
	if err != nil {
		t.Fatal(err)
	}
	rec := &ticket.RunRecord{RunID: runID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, Status: ticket.StatusInReview, Level: level, StartedAt: started, Machine: "host-b",
		BuilderPart: ticket.BuilderPart{Builder: "b", BaseCommit: strings.Repeat("a", 40)}}
	if err := svc.As(config.ActorSaasy, runID).WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	return tk
}

// shadowOf writes a shadow of tk by builder, of status, beside its real run
// realID, its level the real run's, level, as the shadow's record copies it.
func shadowOf(t *testing.T, svc *ticket.Service, tk *ticket.Ticket, builder, runID, realID, status string, level int, started time.Time) {
	t.Helper()
	rec := &ticket.RunRecord{RunID: runID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptShadow, Status: status, Level: level, StartedAt: started, Machine: "host-b",
		BuilderPart: ticket.BuilderPart{Builder: builder, ShadowOf: realID, BaseCommit: strings.Repeat("a", 40)}}
	if status == ticket.StatusFailed {
		rec.Failure = &ticket.RunFailure{Stage: run.StageRun, Reason: reasonGone}
	}
	if err := svc.As(config.ActorSaasy, runID).WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
}

// A marked ticket is owed its shadow only inside a batch of its mark's
// Builder: at its real run's level as the record copied it at the claim,
// never the ticket's level now, and started on or after the batch's from and
// before its ended, the Builder's entry since no later than the from, and
// with room. Each ticket owed none, for no batch, its real run's level
// outside the batch while the ticket's is inside, no level on the record, a
// start before the from or on the ended day, the entry moved past the from,
// or the batch full, is said once however many ticks pass, naming the ticket,
// the Builder, the real run's level and start, and which; and it is kept as
// not owed, judged again only once its version or the charter's commit moves.
func TestAShadowIsOwedOnlyInsideAnOpenBatch(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c", "f", "g", "h"}
	s, _, logged := daemonOver(t, p, svc)
	ctx := t.Context()
	from, ended := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
	inside := from.Add(36 * time.Hour)
	batches := []charter.ShadowBatch{
		{Builder: "c", Levels: []int{2, 3}, Count: 10, From: charter.DayOf(from), Ended: charter.DayOf(ended)},
		{Builder: "g", Levels: []int{3}, Count: 10, From: charter.DayOf(from)},
		{Builder: "h", Levels: []int{3}, Count: 1, From: charter.DayOf(from)},
	}
	moved := opus
	moved.Effort = "medium"
	ch := shadowCharter("one", from.AddDate(0, 0, -30), batches, "c", "f", "h")
	ch.Builders["g"] = builderOn(moved)
	ch.Roster.Entries = append(ch.Roster.Entries, charter.Entry{Key: moved, Tier: 3, Since: charter.DayOf(from.AddDate(0, 0, 2)), Reason: "moved", Active: true})
	s.lastCharter, s.charterCommit = ch, ch.Commit

	filler := claimedFor(t, svc, "fills h's batch", "h", 3, inside, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6a00")
	shadowOf(t, svc, filler, "h", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6a01", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6a00", ticket.StatusDone, 3, inside.Add(time.Hour))
	type row struct {
		name, shadow string
		level        int
		started      time.Time
		which        string
		tk           *ticket.Ticket
	}
	rows := []*row{
		{name: "inside", shadow: "c", level: 3, started: inside},
		{name: "no batch", shadow: "f", level: 3, started: inside, which: "no batch: the charter holds no [[shadow_batch]] of builder f"},
		{name: "the real run's level outside, the ticket's inside", shadow: "c", level: 4, started: inside, which: "outside every batch: its real run's level and start are held by none of builder c's (levels [2 3] from 2026-10-01 to before 2026-10-06)"},
		{name: "no level", shadow: "c", level: 0, started: inside, which: "no level: its real run's record holds none"},
		{name: "before the from", shadow: "c", level: 3, started: from.Add(-time.Second), which: "outside every batch"},
		{name: "on the ended day", shadow: "c", level: 3, started: ended, which: "outside every batch"},
		{name: "its entry moved past the from", shadow: "g", level: 3, started: inside, which: "its entry moved: builder g's roster entry " + moved.String() + ` is since 2026-10-03, after the [[shadow_batch]] of builder \"g\" from 2026-10-01`},
		{name: "the batch full", shadow: "h", level: 3, started: inside, which: `the batch full: the [[shadow_batch]] of builder \"h\" from 2026-10-01 has shadowed tickets up to its count, 1 (1 counted)`},
	}
	for i, r := range rows {
		r.tk = claimedFor(t, svc, r.name, r.shadow, r.level, r.started, fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6b%02d", i))
	}
	notOwed := func(r *row) int {
		return countLines(logged.String(), "a ticket's shadow is not owed", "ticket="+r.tk.ID, "builder="+r.shadow, fmt.Sprintf("run_level=%d", r.level), "started="+r.started.Format(time.RFC3339), r.which)
	}
	for range 3 {
		if owed := s.shadowsOwed(); len(owed) != 1 || owed[0].t.ID != rows[0].tk.ID {
			t.Errorf("owed: %+v", owed)
		}
	}
	for _, r := range rows[1:] {
		if n, kept := notOwed(r), s.notOwed[r.tk.ID]; n != 1 || kept != (notOwedAt{version: r.tk.Version, commit: "one"}) {
			t.Errorf("%s: said %d times, kept as %+v\n%s", r.name, n, kept, logged.String())
		}
	}
	if n := countLines(logged.String(), "a ticket's shadow is not owed"); n != len(rows)-1 {
		t.Errorf("%d not-owed lines, want one a ticket owed none\n%s", n, logged.String())
	}

	// Its real run's start moved into the batch, a ticket kept as not owed is
	// not judged again; once its version moves, it is.
	before := rows[4]
	if err := svc.As(config.ActorSaasy, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6b04").WriteRun(ctx, &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6b04", Ticket: before.tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, Status: ticket.StatusInReview, Level: 3, StartedAt: inside, Machine: "host-b",
		BuilderPart: ticket.BuilderPart{Builder: "b", BaseCommit: strings.Repeat("a", 40)}}); err != nil {
		t.Fatal(err)
	}
	if owed := s.shadowsOwed(); len(owed) != 1 {
		t.Errorf("a ticket kept as not owed was judged again: %+v", owed)
	}
	if _, err := svc.Update(ctx, before.tk.ID, "a comment", func(x *ticket.Ticket) error { x.Title = "moved"; return nil }); err != nil {
		t.Fatal(err)
	}
	if owed := s.shadowsOwed(); len(owed) != 2 {
		t.Errorf("its version moved, it is not judged again: %+v", owed)
	}
	// A charter of another commit that adds f's batch judges its ticket again.
	s.lastCharter = shadowCharter("two", from.AddDate(0, 0, -30), append(batches, charter.ShadowBatch{Builder: "f", Levels: []int{3}, Count: 1, From: charter.DayOf(from)}), "c", "f", "h")
	s.lastCharter.Builders["g"], s.lastCharter.Roster.Entries = ch.Builders["g"], ch.Roster.Entries
	if owed := s.shadowsOwed(); len(owed) != 2 {
		t.Errorf("a ticket kept as not owed was judged again before the charter's commit moved: %+v", owed)
	}
	s.charterCommit = "two"
	if owed := s.shadowsOwed(); len(owed) != 3 || notOwed(rows[1]) != 1 {
		t.Errorf("the charter's commit moved, the ticket with no batch is not judged again: %+v", owed)
	}
}

// A batch's from and ended are days in UTC from their first moments: a real
// run started at the from day's first moment is owed its shadow, the same
// moment in a zone west of UTC, where it is still the day before, among them,
// and one a moment before it is not; one a moment before the ended day's
// first moment is owed, and one at it is not.
func TestARealRunIsHeldFromItsBatchsFirstMomentInUTC(t *testing.T) {
	from, ended := charter.DayOf(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)), charter.DayOf(time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC))
	ch := shadowCharter("", from.Start(), []charter.ShadowBatch{{Builder: "c", Levels: []int{3}, Count: 1, From: from, Ended: ended}}, "c")
	west := time.FixedZone("west", -5*60*60)
	for _, row := range []struct {
		name    string
		started time.Time
		owed    bool
	}{
		{"at the from day's first moment", from.Start(), true},
		{"at that moment in a zone west of UTC, the day before there", from.Start().In(west), true},
		{"a moment before the from day", from.Start().Add(-time.Nanosecond), false},
		{"a moment before the ended day", ended.Start().Add(-time.Nanosecond), true},
		{"at the ended day's first moment", ended.Start(), false},
	} {
		tk := &ticket.Ticket{ID: "ex-1234567", Type: ticket.TypeTask, To: "b", Shadow: "c", Level: 3}
		why := owedNone(ch, tk, &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6e00", Ticket: tk.ID, Level: 3, StartedAt: row.started}, nil, nil)
		if (why == "") != row.owed || (!row.owed && !strings.Contains(why, "outside every batch")) {
			t.Errorf("%s, %s: %q", row.name, row.started.Format(time.RFC3339Nano), why)
		}
	}
}

// A ticket whose first shadow failed, its try to be tried again, is counted
// under its batch, which that count fills: its next try is owed, while
// another ticket's shadow is owed none, the batch full.
func TestAFailedShadowsNextTryIsOwedInItsFullBatch(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c"}
	s, clk, logged := daemonOver(t, p, svc)
	from := clk.Now().AddDate(0, 0, -5)
	s.lastCharter = shadowCharter("one", from, []charter.ShadowBatch{{Builder: "c", Levels: []int{3}, Count: 1, From: charter.DayOf(from)}}, "c")
	s.charterCommit = "one"
	tried := claimedFor(t, svc, "tried once", "c", 3, from.Add(time.Hour), "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6c00")
	shadowOf(t, svc, tried, "c", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6c01", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6c00", ticket.StatusFailed, 3, from.Add(2*time.Hour))
	other := claimedFor(t, svc, "another", "c", 3, from.Add(time.Hour), "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6c02")
	owed := s.shadowsOwed()
	if len(owed) != 1 || owed[0].t.ID != tried.ID || countLines(logged.String(), "a ticket's shadow is not owed", "ticket="+other.ID, "the batch full") != 1 {
		t.Errorf("owed %+v\n%s", owed, logged.String())
	}
}

// A ticket whose real run claimed on a day before the day a batch's ended
// names keeps its shadow once a charter that adds that ended is read; one
// claimed on that day is owed none.
func TestATicketClaimedBeforeItsBatchsEndKeepsItsShadow(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c"}
	s, clk, logged := daemonOver(t, p, svc)
	from := clk.Now().AddDate(0, 0, -5)
	open := []charter.ShadowBatch{{Builder: "c", Levels: []int{3}, Count: 5, From: charter.DayOf(from)}}
	s.lastCharter, s.charterCommit = shadowCharter("one", from, open, "c"), "one"
	claimed := charter.DayOf(from).Start().AddDate(0, 0, 2).Add(23 * time.Hour)
	early := claimedFor(t, svc, "claimed the day before", "c", 3, claimed, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6d00")
	late := claimedFor(t, svc, "claimed on the day", "c", 3, claimed.Add(2*time.Hour), "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d6d01")
	if owed := s.shadowsOwed(); len(owed) != 2 {
		t.Fatalf("owed under the open batch: %+v", owed)
	}
	closing := open[0]
	closing.Ended = charter.DayOf(claimed.Add(2 * time.Hour))
	s.lastCharter, s.charterCommit = shadowCharter("two", from, []charter.ShadowBatch{closing}, "c"), "two"
	owed := s.shadowsOwed()
	if len(owed) != 1 || owed[0].t.ID != early.ID || countLines(logged.String(), "a ticket's shadow is not owed", "ticket="+late.ID, "outside every batch") != 1 {
		t.Errorf("owed once the batch has its ended: %+v\n%s", owed, logged.String())
	}
}

// A shadow is owed only while its Builder's roster entry's since is not after
// its batch's from, so a move of the entry closes the batch and starts none
// marked for the tier before, its real runs inside the batch all the same;
// and each ticket's refusal is said once, however many wait and however many
// ticks pass, until what is said of it changes, as a dead shadow's line is
// apart from its real run's.
func TestNoShadowIsOwedPastItsEntrysMove(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	s.cap = 2
	moved := clk.Now()
	ch := shadowCharter("", moved.AddDate(0, 0, -30), []charter.ShadowBatch{{Builder: "c", Levels: []int{2}, Count: 10, From: charter.DayOf(moved.AddDate(0, 0, -5))}}, "c")
	ch.Roster.Entries[1].Since = charter.DayOf(moved)
	var owed []shadowOwed
	for _, id := range []string{"ex-0000001", "ex-0000002"} {
		owed = append(owed, shadowOwed{t: &ticket.Ticket{ID: id, Type: ticket.TypeTask, To: "b", Shadow: "c", Level: 2},
			shadowed: &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7b0" + id[len(id)-1:], Ticket: id, Level: 2, StartedAt: moved.AddDate(0, 0, -2)}})
	}
	for range 3 {
		s.startShadows(ch, owed)
	}
	if n := strings.Count(logged.String(), "its entry moved: builder c's roster entry "+opus.String()+" is since "+charter.DayOf(moved).String()); n != 2 || s.children.Count() != 0 {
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

// A shadow owed when its tick began is judged again just before it starts,
// every shadow this daemon has started counted: with its batch's one place
// taken by another ticket's shadow started here, its record not landed, it is
// not started, said once, the batch full, and kept as not owed.
func TestAShadowsRoomIsJudgedAgainAtItsStart(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	s.cap = 2
	now := clk.Now()
	ch := shadowCharter("one", now.AddDate(0, 0, -30), []charter.ShadowBatch{{Builder: "c", Levels: []int{2}, Count: 1, From: charter.DayOf(now.AddDate(0, 0, -5))}}, "c")
	s.shadowStarts = map[string]shadowStart{"ex-0000009": {builder: "c", level: 2, claimed: now.AddDate(0, 0, -1), child: &child{runID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7b19"}}}
	owed := []shadowOwed{{t: &ticket.Ticket{ID: "ex-0000001", Type: ticket.TypeTask, To: "b", Shadow: "c", Level: 2, Version: 4},
		shadowed: &ticket.RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7b11", Ticket: "ex-0000001", Level: 2, StartedAt: now.AddDate(0, 0, -2)}}}
	for range 2 {
		s.startShadows(ch, owed)
	}
	if n := countLines(logged.String(), "a ticket's shadow is not owed", "ticket=ex-0000001", "the batch full"); n != 1 || s.children.Count() != 0 || s.notOwed["ex-0000001"] != (notOwedAt{version: 4, commit: "one"}) {
		t.Errorf("said %d times, %d started, kept as %+v\n%s", n, s.children.Count(), s.notOwed["ex-0000001"], logged.String())
	}
}

// A marked ticket's shadows are settled before its batch judges it, and its
// batch is judged, and said, only where its tries still owe a try; a ticket
// judged not owed is kept so only once none of its shadows stands
// in_progress. Two tickets of b's, marked for c, whose real runs started
// before the from of c's batch: one whose shadow another machine left
// in_progress, within its bound and then past it, is judged again while it
// stands so, then has it failed and is not owed by its batch; one whose
// shadow ended is not owed by its tries, no "not owed" line said of it. Once
// both are kept as not owed, a tick reads no run file.
func TestAMarkedTicketsShadowsAreSettledBeforeItsBatchJudgesIt(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c"}
	s, clk, logged := daemonOver(t, p, svc)
	ctx, now := t.Context(), clk.Now()
	s.lastCharter = shadowCharter("", now.AddDate(0, 0, -30), []charter.ShadowBatch{{Builder: "c", Levels: []int{3}, Count: 10, From: charter.DayOf(now.AddDate(0, 0, -1))}}, "c")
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
		write(&ticket.RunRecord{RunID: realID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, Status: ticket.StatusInReview, Level: 3, StartedAt: now.AddDate(0, 0, -3), Machine: "host-b",
			BuilderPart: ticket.BuilderPart{Builder: "b", BaseCommit: strings.Repeat("a", 40)}})
		write(&ticket.RunRecord{RunID: shadowID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptShadow, Status: shadowStatus, Level: 3, StartedAt: shadowStarted, Machine: "host-b",
			BuilderPart: ticket.BuilderPart{Builder: "c", ShadowOf: realID, BaseCommit: strings.Repeat("a", 40)}})
		return tk, shadowID
	}
	dead, deadShadow := marked(1, ticket.StatusInProgress, now.Add(-10*time.Minute))
	ended, _ := marked(2, ticket.StatusDone, now.AddDate(0, 0, -3).Add(time.Hour))
	notOwed := func(id string) int {
		return countLines(logged.String(), "a ticket's shadow is not owed", "outside every batch", id)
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

	// Past its bound: failed, and its ticket not owed by its batch, said once.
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
// and once its child has ended with no run, refused before its record; one
// whose record is not written yet stays, its child going or ended with its
// run said; a ticket's line of shadowSaid leaves once the ticket is no longer
// owed, its mark cleared, and an owed one's stays; and a shadow's line of
// deadSaid stays while its record stands in_progress and leaves once another
// machine has settled it.
func TestTheShadowsBooksLetGo(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c"}
	s, clk, _ := daemonOver(t, p, svc)
	ctx, now := t.Context(), clk.Now()
	ch := shadowCharter("", now.AddDate(0, 0, -1), nil)
	var ids []string
	for _, title := range []string{"recorded", "not yet", "refused before its record", "owed", "vetoed", "dead elsewhere"} {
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

	ended := make(chan struct{})
	close(ended)
	s.shadowStarts = map[string]shadowStart{
		ids[0]:       {builder: "c", level: 3, claimed: now, child: &child{runID: recorded}},
		ids[1]:       {builder: "c", level: 3, claimed: now, child: &child{runID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7c02"}},
		ids[2]:       {builder: "c", level: 3, claimed: now, child: &child{ended: ended}},
		"ex-0000099": {builder: "c", level: 3, claimed: now, child: &child{runID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7c09", ended: ended}},
	}
	s.sayShadow(ids[3], "a ticket's shadow is not started now", "a reason")
	s.sayShadow(ids[4], "a ticket's shadow is not started now", "a reason")
	if _, err := svc.Update(ctx, ids[4], "the Chief's veto", func(x *ticket.Ticket) error { x.Shadow = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	s.startShadows(ch, s.shadowsOwed())
	_, going := s.shadowStarts[ids[1]]
	if _, said := s.shadowStarts["ex-0000099"]; len(s.shadowStarts) != 2 || !going || !said {
		t.Errorf("the starts kept: %v, want %s's and ex-0000099's alone", s.shadowStarts, ids[1])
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

// A child refused before any run ID for its repository's full lane, exiting
// run.BusyExit, holds no ticket, and a gate-again refused so stays owed, each
// picked again once what it was refused for has ended.
func TestARunRefusedForItsRepositoryIsNotHeld(t *testing.T) {
	p, svc := recordsWithoutGit(t)
	s, _, logged := daemonOver(t, p, svc)
	program := filepath.Join(t.TempDir(), "saasy")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho \"error: no repo Builder lane is free\" >&2\nexit "+strconv.Itoa(run.BusyExit)+"\n"), 0o755); err != nil {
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
	owed := failedAt(t, p, svc, "b", "owed a gate-again", "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e41")
	s.owe(owed.ID)
	for _, gateAgain := range []bool{false, true} {
		s.launch(map[bool]*ticket.Ticket{false: tk, true: s.owedNow()[0]}[gateAgain], s.o.Secrets, time.Hour, gateAgain)
		await(t, logged, "the refused child's end", func() bool {
			return s.children.Count() == 0 && strings.Count(logged.String(), "run refused before it claimed, for what ends without a change of the ticket") == map[bool]int{false: 1, true: 2}[gateAgain]
		})
	}
	if len(s.Held()) != 0 || len(s.owedTickets()) != 1 {
		t.Errorf("held %v, owed %v\n%s", s.isHeld(tk.ID, tk.Version), s.owedTickets(), logged.String())
	}
}
