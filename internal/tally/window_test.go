package tally

import (
	"encoding/json"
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
// readers' tables given, under a charter of no Builder and no batch.
func tallied(t *testing.T, r *charter.Roster, tables *Tables, runs ...*ticket.RunRecord) []Entry {
	t.Helper()
	conn, err := indexOf(t, runs...).Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	entries, err := Tally(t.Context(), conn, "p", &charter.Charter{Roster: r}, tables)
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

// No entry has a window from its since, 2026-10-01: a Builder's builds whose
// first run started at that day's first second, and a second before it, its
// later run on the day, both count, each at its level; and a reader's reads
// and findings dated that day, the day before, and at a time that is the day
// before in UTC all count.
func TestNoEntryHasAWindowFromItsSince(t *testing.T) {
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
	if r := newWork(t, entries, opus, 3); r.Builds != 2 || r.Merged != 2 || r.CostUSD != 3 || len(entry(t, entries, opus).Builder.LeftOut) != 0 {
		t.Errorf("Opus's builds: %+v", r)
	}
}

// A Builder's entry at tier 4 counts a build at its first run's level, else
// at its pr_level, one above its tier among them, none left out: a merged one
// at level 4 at 4; at level 5 at 5; at level 0 with a pr_level of 5 at 5; at
// level 0 with a pr_level of 4 at 4; and at level 4 with a later run's
// pr_level of 5 at 4.
func TestAPullRequestIsJudgedByItsFirstRunsLevelElseItsPRLevel(t *testing.T) {
	levels := func(level, prLevel int) func(r *ticket.RunRecord) {
		return func(r *ticket.RunRecord) { r.Level, r.PRLevel = level, prLevel }
	}
	first := run(35, 14, 35, "", levels(4, 0))
	entries := tallied(t, roster(t), &Tables{},
		run(31, 10, 31, "merged", levels(4, 0)), run(32, 11, 32, "merged", levels(5, 0)),
		run(33, 12, 33, "merged", levels(0, 5)), run(34, 13, 34, "merged", levels(0, 4)),
		first, run(135, 15, 35, "merged", func(r *ticket.RunRecord) { roundOf(first)(r); r.Level, r.PRLevel = 4, 5 }))
	if at4, at5 := newWork(t, entries, opus, 4), newWork(t, entries, opus, 5); at4.Builds != 3 || at4.Merged != 3 || at5.Builds != 2 || at5.Merged != 2 {
		t.Errorf("Opus's builds at 4 and 5: %+v, %+v", at4, at5)
	}
	if b := entry(t, entries, opus).Builder; len(b.NewWork) != 2 || len(b.LeftOut) != 0 {
		t.Errorf("Opus's builds: %+v", b)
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
	b := entry(t, entries, opus).Builder
	if len(b.Tries) != 1 || b.Tries[0].Level != 5 || b.Tries[0].Results != 1 || b.Tries[0].CostUSD != 1 || len(b.Unknown) != 0 {
		t.Errorf("Opus's shadow tries: %+v", b.Tries)
	}
	if len(b.LeftOut) != 1 || !strings.Contains(b.LeftOut[0], "000000000142 (ex-000002a): skewed by ticket_version") ||
		!slices.Equal(notedOf(b.notes), []noted{noteSkewedTry}) || !strings.HasSuffix(b.notes[0].try.id, "000000000142") || b.notes[0].try.skewedBy != "ticket_version" {
		t.Errorf("Opus's shadow tries left out: %q, noted %+v", b.LeftOut, b.notes)
	}
	if text := printed(entries); strings.Contains(text, "000000000141") {
		t.Errorf("the shadow in progress is named:\n%s", text)
	}
}

// A finished shadow result with no gate check counts, with no gate pass; one
// with no count of behaviour lines counts, and is the one said to hold none;
// and the shadow tries' JSON holds no held findings.
func TestAShadowWithNoGateOrNoLinesCountsAndHoldsNoFindings(t *testing.T) {
	real51, real52 := run(51, 10, 51, "merged", nil), run(52, 11, 52, "merged", nil)
	entries := tallied(t, roster(t), &Tables{}, real51, real52,
		shadowOf(151, real51, func(r *ticket.RunRecord) { r.Gate = []ticket.GateResult{} }),
		shadowOf(152, real52, func(r *ticket.RunRecord) { r.BehaviourLines = nil }))
	b := entry(t, entries, opus).Builder
	if len(b.Tries) != 1 || len(b.LeftOut) != 0 {
		t.Fatalf("Opus's shadow tries: %+v", b)
	}
	s := b.Tries[0]
	if s.Results != 2 || s.Percentages[ShadowGatePasses].Count != 1 || s.BehaviourLines != 10 || s.NoBehaviourLines != 1 {
		t.Errorf("Opus's shadow tries: %+v", s)
	}
	raw, err := json.Marshal(s)
	if err != nil || strings.Contains(string(raw), "held") || !strings.Contains(string(raw), `"`+ShadowGatePasses+`":{"count":1,"of":2,`) {
		t.Errorf("the shadow tries' JSON: %s, %v", raw, err)
	}
	tries := blockOf(printed(entries), "level 3, shadow tries")
	for line, facts := range map[string][]string{
		"results":        {"2 shadow tries"},
		ShadowGatePasses: {"1 of 2 (50.0%)"},
		"cost":           {"$2.00"},
		"minutes":        {"60.0"},
		"behaviour":      {"behaviour lines 10", "1 shadow try with no count left out"},
	} {
		if !holds(lineOf(tries, line), facts...) {
			t.Errorf("the shadow tries' %s, printed:\n%s", line, tries)
		}
	}
}

// A reader's summary has no count that starts at five held, no window, and
// no move: its reads holding 4 highs, medium-highs, and mediums between them,
// and holding 5, each print their reads at their level with no word of a
// start, a held count, a window, a result, or a move, in the text or in
// JSON, one before its since among them, the outcome held its findings' alone,
// its own past split at an evaluation among them; the Builder's entry beside
// it prints no count toward a move and no move; and neither do the
// evaluation's line and the flag's.
func TestAReaderPrintsNoStartAtFiveHeldNoWindowAndNoMove(t *testing.T) {
	const head = "pr,reader,effort,date,held_h,held_mh,held_m,risk_level\n"
	held4 := head + "1,astra,max,2026-10-11,2,0,0,3\n2,astra,max,2026-10-12,0,1,0,3\n3,astra,max,2026-09-13,0,0,1,3\n"
	for reads, n := range map[string]int{held4: 3, held4 + "4,astra,max,2026-10-14,1,0,0,3\n": 4} {
		tables := tablesOf(t, reads, "pr,finding,grade\n")
		tables.Evaluation = Evaluation{Day: "2026-10-12", Names: []string{"2026-10-12-the-first.md"}, Before: "2026-10-01"}
		entries := tallied(t, roster(t), tables, run(1, 10, 1, "merged", nil))
		if r := entry(t, entries, astra).Reader; r == nil || len(r.Levels) != 1 || r.Levels[0].Every.Reads != n || r.Levels[0].OwnPast[0].After == nil {
			t.Errorf("Astra's %d reads: %+v", n, r)
		}
		var whole strings.Builder
		printReport(&whole, cli.Palette{}, &Report{Entries: entries, LastEvaluation: tables.Evaluation, Flag: tables.Flag})
		text := whole.String()
		if top, _, _ := strings.Cut(text, "\n\n"); !holds(lineOf(top, "evaluation "), "2026-10-12") || !holds(top, "\nflag ") {
			t.Errorf("the evaluation's line and the flag's:\n%s", top)
		}
		block, _, _ := strings.Cut(text[strings.Index(text, "\n"+astra+"  "):], "\n\n")
		rows, outcomes, _ := strings.Cut(block, "\n  outcomes ")
		if strings.Contains(rows, "held") {
			t.Errorf("Astra's %d reads print held:\n%s", n, block)
		}
		for _, word := range []string{"start", "window", "result", "move", " met "} {
			if strings.Contains(block, word) {
				t.Errorf("Astra's %d reads print %q:\n%s", n, word, block)
			}
		}
		if line := lineOf(outcomes, "held "); !strings.HasPrefix(words(line), "held 0 high, ") || strings.Count(outcomes, "held") != 1 {
			t.Errorf("Astra's %d reads print held but as an outcome: %q\n%s", n, line, block)
		}
		raw, err := json.Marshal(entry(t, entries, astra))
		for _, key := range []string{`"started"`, `"results"`, `"moves"`, `"reads_with_outcomes"`} {
			if err != nil || strings.Contains(string(raw), key) {
				t.Errorf("Astra's %d reads in JSON hold %s: %s, %v", n, key, raw, err)
			}
		}
		if strings.Count(string(raw), `"held"`) != 1 || !strings.Contains(string(raw), `"held":{"high":0,`) {
			t.Errorf("Astra's %d reads in JSON hold held but as an outcome: %s", n, raw)
		}
		builder, _, _ := strings.Cut(text[strings.Index(text, "\n"+opus+"  "):], "\n\n")
		top, _, _ := strings.Cut(text, "\n\n")
		for _, word := range []string{"move", " met ", "results:"} {
			if strings.Contains(builder, word) || strings.Contains(top, word) {
				t.Errorf("Opus's Builder, or the evaluation's line or the flag's, prints %q:\n%s\n%s", word, top, builder)
			}
		}
	}
}

// The tally prints no move: a Builder entry at tier 4 with 10 builds of new
// work at level 3, and 10 shadow tries, prints its rows with no count toward
// a move, no move, and no line saying one is met, in the text and in JSON,
// its own past split at an evaluation, the evaluation's line, and the flag's
// among them, with no evaluation and with one, and with a case firing.
func TestTheTallyPrintsNoMoveNorAMetLine(t *testing.T) {
	var runs []*ticket.RunRecord
	for n := 1; n <= 10; n++ {
		real := run(n, 10+n, n, "merged", nil)
		runs = append(runs, real, shadowOf(100+n, real, nil))
	}
	for _, ev := range []Evaluation{{Names: []string{}, NoFolder: true}, {Names: []string{}}, {Day: "2026-10-15", Names: []string{"2026-10-15-the-first.md"}, Before: "2026-10-01"}} {
		tables := &Tables{Evaluation: ev}
		entries := tallied(t, roster(t), tables, runs...)
		b := entry(t, entries, opus).Builder
		if newWork(t, entries, opus, 3).Builds != 10 || len(b.Tries) != 1 || b.Tries[0].Results != 10 || len(b.NewWork[0].OwnPast) != 1 {
			t.Fatalf("Opus's builds and shadow tries: %+v", b)
		}
		rep := &Report{Entries: entries, LastEvaluation: ev, Flag: append(tables.Flag, Case{Key: opus, Tier: 4, Level: 3, Kind: KindAssigned, Metric: CleanFirstBuilds, Versus: VersusWorstAbove, Assessment: Ahead, Other: codex})}
		var text strings.Builder
		printReport(&text, cli.Palette{}, rep)
		raw, err := json.Marshal(rep)
		for _, word := range []string{"move", " met ", "met for", "results:", "into tier"} {
			if strings.Contains(text.String(), word) {
				t.Errorf("the tally prints %q:\n%s", word, text.String())
			}
		}
		for _, key := range []string{`"moves"`, `"met"`, `"need"`, `"into"`} {
			if err != nil || strings.Contains(string(raw), key) {
				t.Errorf("the JSON holds %s: %s, %v", key, raw, err)
			}
		}
	}
	entries := tallied(t, roster(t), &Tables{}, runs...)
	text := printed(entries)
	raw, err := json.Marshal(entries)
	for _, word := range []string{"move", " met ", "met for", "results:", "into tier"} {
		if strings.Contains(text, word) {
			t.Errorf("the tally prints %q:\n%s", word, text)
		}
	}
	for _, key := range []string{`"moves"`, `"met"`, `"need"`, `"into"`} {
		if err != nil || strings.Contains(string(raw), key) {
			t.Errorf("the JSON holds %s: %s, %v", key, raw, err)
		}
	}
}

// A merged pull request every run of which the retry table sends again, so
// that it has no first try, is still a build of its entry, its gate not passed
// first try: the tally's own count, not the index's view.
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
	if r := newWork(t, entries, opus, 3); r.Builds != 1 || r.Merged != 1 || r.Percentages[GateFirstTry].Count != 0 || r.Percentages[GateFirstTry].Of != 1 || r.FixRounds != 0 || r.FixRoundsOver != 1 ||
		len(entry(t, entries, opus).Builder.LeftOut) != 0 {
		t.Errorf("Opus's builds: %+v", r)
	}
	if text := printed(entries); !strings.Contains(text, "builds         1 build (1 merged, 0 closed)\n") || !strings.Contains(text, "gate-first-try 0 of 1 (0.0%); none left out, counted from 2026-10-20") ||
		!holds(lineOf(text, "fix rounds"), "fix rounds 0 over 1 build", "none left out") {
		t.Errorf("Opus's builds, printed:\n%s", text)
	}
}
