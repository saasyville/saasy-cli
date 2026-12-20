package tally

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	saasyrun "github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// tallied is the tally of r's entries over an index holding runs, with the
// readers' tables given.
func tallied(t *testing.T, r *charter.Roster, tables *Tables, runs ...*ticket.RunRecord) []Entry {
	t.Helper()
	conn, err := indexOf(t, runs...).Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	entries, err := Tally(t.Context(), conn, "p", r, tables)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// tablesOf are the readers' tables of a studio holding reads and findings.
func tablesOf(t *testing.T, reads, findings string) *Tables {
	t.Helper()
	tables, err := readTables(studioOf(t, reads, findings))
	if err != nil {
		t.Fatal(err)
	}
	return tables
}

// printed is the tally of entries as a person reads it.
func printed(entries []Entry) string {
	var b strings.Builder
	printReport(&b, cli.Palette{}, &Report{Entries: entries})
	return b.String()
}

// startedAt is change, the run then started at s, an RFC 3339 time, and ended
// half an hour after it.
func startedAt(s string, change func(r *ticket.RunRecord)) func(r *ticket.RunRecord) {
	return func(r *ticket.RunRecord) {
		at, err := time.Parse(time.RFC3339, s)
		if err != nil {
			panic(err)
		}
		end := at.Add(30 * time.Minute)
		r.StartedAt, r.EndedAt = at, &end
		if change != nil {
			change(r)
		}
	}
}

// roundOf makes r its ticket's second round, on first's ticket.
func roundOf(first *ticket.RunRecord) func(r *ticket.RunRecord) {
	return func(r *ticket.RunRecord) { r.Ticket, r.Attempt, r.Round = first.Ticket, ticket.AttemptRound, 2 }
}

// A roster of an Architect's entry, a Builder's, and two Inspectors' is
// tallied and printed by role, then by key, each in alphabetical order; the
// Architect's entry, of a role whose results are not counted, prints that
// none are, and holds no pull requests, shadows, reads, or reader's summary,
// in the text or in JSON; and an Inspector's entry of no read prints that it
// has none at any level.
func TestTheEntriesPrintByRoleThenKeyAndAnArchitectsCountsNothing(t *testing.T) {
	architect := "architect;design;claudecode;claude-opus-5-5;xhigh"
	entries := tallied(t, rosterOf(t, map[string]int{astra: 4, opusXhigh: 4, opus: 4, architect: 5}), &Tables{})
	var keys []string
	for _, e := range entries {
		keys = append(keys, e.Key)
	}
	want := []string{architect, opus, opusXhigh, astra}
	if !slices.Equal(keys, want) {
		t.Errorf("entries %q; want %q", keys, want)
	}
	text := printed(entries)
	var at []int
	for i, key := range want {
		at = append(at, strings.Index(text, "\n"+key+"  tier "))
		if at[i] < 0 || i > 0 && at[i] <= at[i-1] {
			t.Fatalf("the entries printed at %v, not in the order %q:\n%s", at, want, text)
		}
	}
	block := text[at[0]:at[1]]
	if !strings.Contains(block, "no results of this role are counted yet") || strings.Contains(block, "pull requests") || strings.Contains(block, "shadows") || strings.Contains(block, "reads") {
		t.Errorf("the Architect's entry, printed:\n%s", block)
	}
	raw, err := json.Marshal(entries[0])
	if err != nil || strings.Contains(string(raw), "pull_requests") || strings.Contains(string(raw), "shadows") || strings.Contains(string(raw), "reads") || strings.Contains(string(raw), "reader") {
		t.Errorf("the Architect's entry in JSON: %s, %v", raw, err)
	}
	if block := text[at[2]:at[3]]; !strings.Contains(block, "\n  no read at any level\n") {
		t.Errorf("an Inspector's entry of no read:\n%s", block)
	}
}

// A Builder entry's window, from a since of 2026-10-01, holds a pull request
// whose first run started at the window's first second, and not one whose
// first run started a second before it, though its later run is in the
// window. A reader has no window: its reads and findings dated that day, the
// day before, and at a time that is the day before in UTC all count.
func TestAWindowOpensOnItsSinceDayInUTC(t *testing.T) {
	reads := "pr,reader,effort,date,held_h,held_mh,held_m,risk_level\n" +
		"1,astra,max,2026-10-01,1,0,0,3\n" +
		"2,astra,max,2026-09-30,0,10,0,3\n" +
		"3,astra,max,2026-09-30T23:30:00-01:00,0,0,100,3\n"
	findings := "pr,finding,grade,reader,effort,found,outcome,date\n" +
		"1,in the window,high,astra,max,yes,fixed,2026-10-01\n" +
		"1,before it,low,astra,max,yes,fixed,2026-09-30\n"
	early := run(22, 1, 22, "", startedAt("2026-09-30T23:59:59Z", func(r *ticket.RunRecord) { r.Round = 1 }))
	entries := tallied(t, roster(t), tablesOf(t, reads, findings),
		run(21, 1, 21, "merged", startedAt("2026-10-01T00:00:00Z", nil)),
		early, run(122, 2, 22, "merged", roundOf(early)))
	if r := entry(t, entries, astra).Reader; r == nil || len(r.Levels) != 1 || r.Levels[0].Every.Reads != 3 || found(r.Levels[0].Findings) != "fixed high 1, fixed low 1" {
		t.Errorf("Astra's summary: %+v", r)
	}
	if p := entry(t, entries, opus).Pulls; p == nil || p.Results != 1 || p.Merged != 1 || p.CostUSD != 1 || len(p.LeftOut) != 0 {
		t.Errorf("Opus's pull requests: %+v", p)
	}
}

// A Builder's entry at tier 4 judges a pull request by its first run's level,
// else by its pr_level: a merged one at level 4 counts; at level 5 it is left
// out, named above its entry's tier; at level 0 with a pr_level of 5 left out
// and named; at level 0 with a pr_level of 4 counted; and at level 4 with a
// later run's pr_level of 5 counted.
func TestAPullRequestIsJudgedByItsFirstRunsLevelElseItsPRLevel(t *testing.T) {
	levels := func(level, prLevel int) func(r *ticket.RunRecord) {
		return func(r *ticket.RunRecord) { r.Level, r.PRLevel = level, prLevel }
	}
	first := run(35, 14, 35, "", levels(4, 0))
	entries := tallied(t, roster(t), &Tables{},
		run(31, 10, 31, "merged", levels(4, 0)), run(32, 11, 32, "merged", levels(5, 0)),
		run(33, 12, 33, "merged", levels(0, 5)), run(34, 13, 34, "merged", levels(0, 4)),
		first, run(135, 15, 35, "merged", func(r *ticket.RunRecord) { roundOf(first)(r); r.Level, r.PRLevel = 4, 5 }))
	p := entry(t, entries, opus).Pulls
	if p == nil || p.Results != 3 || p.Merged != 3 {
		t.Errorf("Opus's pull requests: %+v", p)
	}
	if want := []string{"pull request 32 (ex-0000020): above its entry's tier", "pull request 33 (ex-0000021): above its entry's tier"}; p == nil || !slices.Equal(p.LeftOut, want) {
		t.Errorf("left out %q; want %q", p.LeftOut, want)
	}
}

// A shadow that is its ticket's result and still in progress is counted and
// named nowhere; an unfinished one that is skewed is named for its skew; and
// one at level 5, under an entry at tier 4, counts.
func TestAShadowUnfinishedIsNamedOnlyForItsSkewAndAnyLevelCounts(t *testing.T) {
	inProgress := func(r *ticket.RunRecord) { r.Status, r.EndedAt = ticket.StatusInProgress, nil }
	real41, real42, real43 := run(41, 10, 41, "merged", nil), run(42, 11, 42, "merged", nil), run(43, 12, 43, "merged", nil)
	entries := tallied(t, roster(t), &Tables{}, real41, real42, real43,
		shadowOf(141, real41, inProgress),
		shadowOf(142, real42, func(r *ticket.RunRecord) { inProgress(r); r.TicketVersion = 3 }),
		shadowOf(143, real43, func(r *ticket.RunRecord) { r.Level = 5 }))
	s := entry(t, entries, opus).Shadows
	if s == nil || s.Results != 1 || s.CostUSD != 1 || len(s.Unknown) != 0 {
		t.Errorf("Opus's shadows: %+v", s)
	}
	if s == nil || len(s.LeftOut) != 1 || !strings.Contains(s.LeftOut[0], "000000000142 (ex-000002a): skewed by ticket_version") {
		t.Errorf("Opus's shadows left out: %q", s.LeftOut)
	}
	if text := printed(entries); strings.Contains(text, "000000000141") {
		t.Errorf("the shadow in progress is named:\n%s", text)
	}
}

// A finished shadow result with no gate check counts, with no gate pass; one
// with no count of behaviour lines counts, and is the one said to hold none;
// and the shadows' JSON holds no held findings.
func TestAShadowWithNoGateOrNoLinesCountsAndHoldsNoFindings(t *testing.T) {
	real51, real52 := run(51, 10, 51, "merged", nil), run(52, 11, 52, "merged", nil)
	entries := tallied(t, roster(t), &Tables{}, real51, real52,
		shadowOf(151, real51, func(r *ticket.RunRecord) { r.Gate = []ticket.GateResult{} }),
		shadowOf(152, real52, func(r *ticket.RunRecord) { r.BehaviourLines = nil }))
	s := entry(t, entries, opus).Shadows
	if s == nil || s.Results != 2 || s.GatePasses != 1 || s.BehaviourLines != 10 || s.NoBehaviourLines != 1 || len(s.LeftOut) != 0 {
		t.Errorf("Opus's shadows: %+v", s)
	}
	raw, err := json.Marshal(s)
	if err != nil || strings.Contains(string(raw), "held") || !strings.Contains(string(raw), `"gate_passes":1`) {
		t.Errorf("the shadows' JSON: %s, %v", raw, err)
	}
	if text := printed(entries); !strings.Contains(text, "shadows        2: 1 gate passes; $2.00, 60.0 min, 10 behaviour lines (1 with no count)") {
		t.Errorf("the shadows, printed:\n%s", text)
	}
}

// A reader's summary has no count that starts at five held, no window, and
// no move: its reads holding 4 highs, medium-highs, and mediums between them,
// and holding 5, each print their reads at their level with no word of a
// start, a held count, a window, a result, or a move, in the text or in
// JSON, one before its since among them; the Builder's entry beside it prints
// its count and its moves as before.
func TestAReaderPrintsNoStartAtFiveHeldNoWindowAndNoMove(t *testing.T) {
	const head = "pr,reader,effort,date,held_h,held_mh,held_m,risk_level\n"
	held4 := head + "1,astra,max,2026-10-11,2,0,0,3\n2,astra,max,2026-10-12,0,1,0,3\n3,astra,max,2026-09-13,0,0,1,3\n"
	for reads, n := range map[string]int{held4: 3, held4 + "4,astra,max,2026-10-14,1,0,0,3\n": 4} {
		entries := tallied(t, roster(t), tablesOf(t, reads, "pr,finding,grade\n"), run(1, 10, 1, "merged", nil))
		if r := entry(t, entries, astra).Reader; r == nil || len(r.Levels) != 1 || r.Levels[0].Every.Reads != n {
			t.Errorf("Astra's %d reads: %+v", n, r)
		}
		text := printed(entries)
		block, _, _ := strings.Cut(text[strings.Index(text, "\n"+astra+"  "):], "\n\n")
		for _, word := range []string{"held", "start", "window", "result", "move", " met "} {
			if strings.Contains(block, word) {
				t.Errorf("Astra's %d reads print %q:\n%s", n, word, block)
			}
		}
		raw, err := json.Marshal(entry(t, entries, astra))
		for _, key := range []string{`"held"`, `"started"`, `"results"`, `"moves"`, `"reads_with_outcomes"`} {
			if err != nil || strings.Contains(string(raw), key) {
				t.Errorf("Astra's %d reads in JSON hold %s: %s, %v", n, key, raw, err)
			}
		}
		if !strings.Contains(words(text), "count 1 results: 1 of 10 for a move into tier 5; 1 of 5 for a move into tier 3 shadows") {
			t.Errorf("Opus's Builder's count and moves:\n%s", text)
		}
	}
}

// The moves an entry's tier offers, each with its need: tier 1 one, into 2
// at 5; tier 3 into 4 and into 2, each at 5; tier 4 into 5 at 10 and into 3
// at 5; a candidate at tier 1 into 2 alone. 5 results meet a move of 5 and 4
// do not; 10 meet the move into 5 and 9 do not.
func TestTheMovesATierOffersAndWhenEachIsMet(t *testing.T) {
	for _, tc := range []struct {
		tier, results int
		candidate     bool
		want          []Move
	}{
		{1, 4, false, []Move{{Into: 2, Need: 5, Met: false}}},
		{1, 5, false, []Move{{Into: 2, Need: 5, Met: true}}},
		{3, 4, false, []Move{{Into: 4, Need: 5, Met: false}, {Into: 2, Need: 5, Met: false}}},
		{3, 5, false, []Move{{Into: 4, Need: 5, Met: true}, {Into: 2, Need: 5, Met: true}}},
		{4, 9, false, []Move{{Into: 5, Need: 10, Met: false}, {Into: 3, Need: 5, Met: true}}},
		{4, 10, false, []Move{{Into: 5, Need: 10, Met: true}, {Into: 3, Need: 5, Met: true}}},
		{1, 5, true, []Move{{Into: 2, Need: 5, Met: true}}},
		{4, 9, true, []Move{{Into: 5, Need: 10, Met: false}}},
	} {
		if got := moves(tc.tier, tc.results, tc.candidate); !slices.Equal(got, tc.want) {
			t.Errorf("tier %d, %d results, candidate %v: %v; want %v", tc.tier, tc.results, tc.candidate, got, tc.want)
		}
	}
}

// A merged pull request every run of which the retry table sends again, so
// that it has no first try, is still a result of its entry, with no
// first-try gate pass: the tally's own count, not the index's view.
func TestAPullRequestWithNoFirstTryIsStillAResult(t *testing.T) {
	interrupted := func(r *ticket.RunRecord) {
		failedAt(r, saasyrun.StageSession, ticket.SessionInterrupt, ticket.CauseInterrupt)
	}
	first := run(61, 20, 61, "", interrupted)
	merged := run(161, 21, 61, "merged", func(r *ticket.RunRecord) {
		roundOf(first)(r)
		interrupted(r)
		r.MergedCommit = headB
	})
	for _, r := range []*ticket.RunRecord{first, merged} {
		if got := saasyrun.NoResult(r); got != ticket.NoResultAgain {
			t.Fatalf("run %s is %q by the retry table, not sent again", r.RunID, got)
		}
	}
	entries := tallied(t, roster(t), &Tables{}, first, merged)
	if p := entry(t, entries, opus).Pulls; p == nil || p.Results != 1 || p.Merged != 1 || p.FirstTries != 0 || len(p.LeftOut) != 0 {
		t.Errorf("Opus's pull requests: %+v", p)
	}
	if text := printed(entries); !strings.Contains(text, "pull requests  1 (1 merged, 0 closed): 0 fix rounds over 1 of 1 pull requests, 0 first-try gate passes") {
		t.Errorf("Opus's pull requests, printed:\n%s", text)
	}
	if fmt.Sprint(entry(t, entries, opus).Pulls.Moves) != "[{5 10 false} {3 5 false}]" {
		t.Errorf("Opus's moves: %v", entry(t, entries, opus).Pulls.Moves)
	}
}
