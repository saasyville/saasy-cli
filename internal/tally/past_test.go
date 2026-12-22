package tally

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The days the own past's and the flag's tests split at: a day before the
// evaluation before the last, a day between the two, the last evaluation's,
// and a day after it.
const (
	beforeBoth   = "2026-11-20"
	evalBefore   = "2026-12-01"
	betweenEvals = "2026-12-10"
	evalDay      = "2026-12-20"
	afterEval    = "2026-12-25"
)

// unitsOf are n units of one on day, the first k of them counted, over five
// pull requests.
func unitsOf(k, n int, day string) []unit {
	var us []unit
	for i := range n {
		us = append(us, oneOf(i < k, fmt.Sprintf("pr%d", i%5), day))
	}
	return us
}

// twenty are 20 units of metric on day over five pull requests: the better by
// its direction where good, 18 counted where higher is better and 2 where
// lower is, and the worse otherwise.
func twenty(metric string, good bool, day string) []unit {
	k := 2
	if good == (directions[metric] == Higher) {
		k = 18
	}
	return unitsOf(k, 20, day)
}

// countOf says a percentage as count/of, none for none.
func countOf(p *Percentage) string {
	if p == nil {
		return "none"
	}
	return fmt.Sprintf("%v/%d", p.Count, p.Of)
}

// An own past sets a percentage's units dated after the last evaluation's day
// against those dated on or before it, as one percentage is set against
// another: behind, ahead, or close by the percentage's direction, whatever
// the counts, marked early where either half rests on under 10 counted or
// under 5 pull requests, and with no standing, marked early, where a half
// counts nothing. A unit on the evaluation's day is on or before it; a unit
// with no day is in neither half and said; and with no evaluation there is no
// own past, and no mark.
func TestAnOwnPastSetsTheUnitsAfterTheEvaluationAgainstThoseOnOrBeforeIt(t *testing.T) {
	ev := Evaluation{Day: evalDay}
	few := func(k, n, pulls int, day string) []unit {
		us := unitsOf(k, n, day)
		for i := range us {
			us[i].of = fmt.Sprint(i % pulls)
		}
		return us
	}
	for _, c := range []struct {
		name          string
		metric        string
		us            []unit
		want          Standing
		early         bool
		after, before string
		undated       int
	}{
		{"behind, a unit on the evaluation's day before it", RecallHighToMedium, slices.Concat(unitsOf(18, 20, evalDay), unitsOf(2, 20, "2026-12-21")), Behind, false, "2/20", "18/20", 0},
		{"ahead", RecallHighToMedium, slices.Concat(unitsOf(2, 20, evalBefore), unitsOf(18, 20, afterEval)), Ahead, false, "18/20", "2/20", 0},
		{"close", RecallHighToMedium, slices.Concat(unitsOf(10, 20, evalBefore), unitsOf(12, 20, afterEval)), Close, false, "12/20", "10/20", 0},
		{"behind, under 10 counted after", RecallHighToMedium, slices.Concat(unitsOf(18, 20, evalBefore), unitsOf(0, 9, afterEval)), Behind, true, "0/9", "18/20", 0},
		{"behind, under 5 pull requests before", RecallHighToMedium, slices.Concat(few(18, 20, 4, evalBefore), unitsOf(2, 20, afterEval)), Behind, true, "2/20", "18/20", 0},
		{"no standing, nothing counted after", RecallHighToMedium, unitsOf(18, 20, evalBefore), Unassessed, true, "0/0", "18/20", 0},
		{"lower better, behind", FalseFindings, slices.Concat(unitsOf(2, 20, evalBefore), unitsOf(18, 20, afterEval)), Behind, false, "18/20", "2/20", 0},
		{"units of no day in neither half", RecallHighToMedium, slices.Concat(unitsOf(18, 20, evalBefore), unitsOf(2, 20, afterEval), unitsOf(3, 3, "")), Behind, false, "2/20", "18/20", 3},
	} {
		p := pastOf(c.metric, c.us, ev)
		if p.Metric != c.metric || p.Assessment != c.want || p.Early != c.early || countOf(p.After) != c.after || countOf(p.Before) != c.before || p.Undated != c.undated || p.NoEvaluation {
			t.Errorf("%s: %+v, after %s, before %s", c.name, p, countOf(p.After), countOf(p.Before))
		}
	}
	if p := pastOf(RecallHighToMedium, unitsOf(18, 20, evalBefore), Evaluation{}); !p.NoEvaluation || p.Assessment != Unassessed || p.Early || p.After != nil || p.Before != nil {
		t.Errorf("with no evaluation: %+v", p)
	}
	// Its words: its standing, each half's count, and the units of no day.
	p := pastOf(RecallHighToMedium, slices.Concat(unitsOf(18, 20, evalBefore), unitsOf(2, 20, afterEval), unitsOf(3, 3, "")), ev)
	if said := pastSaid(cli.Palette{}, p); !holds(said, "behind", "its own past", "2 of 20 (10.0%)", "after the last evaluation", "18 of 20 (90.0%)", "on or before it", "3 with no day") ||
		strings.Index(said, "2 of 20") > strings.Index(said, "18 of 20") || strings.Contains(said, "early") {
		t.Errorf("the own past says %q", said)
	}
	// An early one says its standing, its halves, and its mark after them.
	early := pastOf(RecallHighToMedium, slices.Concat(unitsOf(18, 20, evalBefore), unitsOf(0, 9, afterEval)), ev)
	if said := pastSaid(cli.Palette{}, early); !strings.HasPrefix(said, pastStandingSaid(cli.Palette{}, Behind)+", 0 of 9") || !strings.HasSuffix(said, markSaid(cli.Palette{}, true)) {
		t.Errorf("an early own past says %q", said)
	}
	// Where no unit lacks a day, it says nothing of units with no day.
	if said := pastSaid(cli.Palette{}, pastOf(RecallHighToMedium, slices.Concat(unitsOf(18, 20, evalBefore), unitsOf(2, 20, afterEval)), ev)); strings.Contains(said, "no day") {
		t.Errorf("the own past with every unit dated says %q", said)
	}
	for s, facts := range map[Standing][]string{Ahead: {"ahead", "its own past"}, Close: {"close", "its own past"}, Unassessed: {"not set against its own past", "counts nothing", "no range"}} {
		if said := pastSaid(cli.Palette{}, Past{Assessment: s}); !holds(said, facts...) || strings.Contains(said, "early") {
			t.Errorf("standing %d against its own past says %q", s, said)
		}
	}
	if said := pastsSaid(cli.Palette{}, []Past{{Metric: RecallHighToMedium, NoEvaluation: true}, {Metric: FalseFindings, NoEvaluation: true}}); len(said) != 1 || !holds(said[0], "none", "no evaluation") {
		t.Errorf("the own past with no evaluation says %q", said)
	}
}

// evaluatedTally is the tally under charter ch of a studio holding files,
// its evaluations' folder holding a record of each name of records, its last
// evaluation read as Of reads it, over an index holding runs, assessing
// assess beside the core percentages; and its tables.
func evaluatedTally(t *testing.T, ch *charter.Charter, files map[string]string, records []string, assess []string, runs ...*ticket.RunRecord) ([]Entry, *Tables) {
	t.Helper()
	for _, name := range records {
		files[EvaluationsDir+"/"+name] = "# an evaluation\n"
	}
	if _, ok := files[FindingsFile]; !ok {
		files[FindingsFile] = "pr,finding,grade\n"
	}
	studio := studioWith(t, files)
	tables, err := readTables(studio)
	if err != nil {
		t.Fatal(err)
	}
	if tables.Evaluation, _, err = readEvaluations(studio); err != nil {
		t.Fatal(err)
	}
	conn, err := indexOf(t, runs...).Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	entries, err := Tally(t.Context(), conn, "p", ch, tables, assess...)
	if err != nil {
		t.Fatal(err)
	}
	return entries, tables
}

// pastNamed is the own past of pasts on metric, the test failing where it has
// none.
func pastNamed(t *testing.T, pasts []Past, metric string) Past {
	t.Helper()
	for _, p := range pasts {
		if p.Metric == metric {
			return p
		}
	}
	t.Fatalf("no own past on %s among %+v", metric, pasts)
	return Past{}
}

// Each unit a core percentage counts takes one day, by the last evaluation
// of 2026-10-20, six hours west of UTC here. A reader's false findings take
// their read's day, the studio's own: a finding written after its read on the
// read's, and a read at 03:00 in UTC on 2026-10-21 on the 20th, the
// evaluation's day, so on or before it. A build takes the UTC day its first
// run started, 03:00 in UTC on the 21st after the evaluation; a Builder
// shadow the UTC day its earliest shadow run of its ticket by its Builder
// started, before the evaluation where its last, a write in place of a claim,
// started after it, not its comparison row's later day, and none where no run
// of it is found, counted in its percentage now and in neither half, said; and
// a shadow try the UTC day it started, 02:00 in UTC on the 21st after it.
func TestEachUnitTakesItsDayForTheOwnPast(t *testing.T) {
	was := time.Local
	time.Local = west
	t.Cleanup(func() { time.Local = was })
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,1,astra,max,2026-10-20,0,0,0,yes,3\n" +
		"2,1,astra,max,2026-10-21T03:00:00Z,0,0,0,yes,3\n" +
		"3,1,astra,max,2026-10-22,0,0,0,yes,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,cause\n" +
		"1,1,a wrong one,high,astra,max,yes,wrong,2026-10-25,reader\n" +
		"2,1,a fixed one,low,astra,max,yes,fixed,2026-10-21,builder\n" +
		"3,1,another wrong one,medium,astra,max,yes,wrong,2026-10-22,reader\n"
	comparisons := comparisonsHead +
		"ex-0000001,1,4,web,web,,2026-10-01,astra,max,openai,,2026-10-25,\n" +
		"ex-0000002,2,4,web,web,,2026-10-01,astra,max,openai,,2026-10-25,\n" +
		"ex-0000003,3,4,web,web,,2026-10-01,astra,max,openai,,2026-10-25,\n"
	one, three := run(1, 20, 1, "merged", nil), run(3, 22, 3, "merged", nil)
	entries, _ := evaluatedTally(t, buildersCharter(t), map[string]string{ReadsFile: reads, FindingsFile: findings, ComparisonsFile: comparisons}, []string{"2026-10-20-the-first.md"},
		[]string{ShadowGatePasses}, one, run(2, 21, 2, "merged", startedAt("2026-10-21T03:00:00Z", nil)), three,
		shadowOf(101, one, startedAt("2026-10-19T23:00:00Z", nil)), shadowOf(102, one, startedAt("2026-10-20T20:00:00Z", nil)),
		shadowOf(104, one, startedAt("2026-10-22T09:00:00Z", func(r *ticket.RunRecord) {
			r.Status, r.Held = ticket.StatusBlocked, &ticket.ShadowHeld{Why: ticket.HeldRefused, Said: "its host"}
		})),
		shadowOf(103, three, startedAt("2026-10-21T02:00:00Z", nil)))
	for _, c := range []struct {
		name          string
		p             Past
		after, before string
		undated       int
	}{
		{"Astra's false findings", pastNamed(t, levelAt(t, entries, astra, 3).OwnPast, FalseFindings), "1/1", "1/2", 0},
		{"Opus's clean first builds", pastNamed(t, newWork(t, entries, opus, 3).OwnPast, CleanFirstBuilds), "2/2", "1/1", 0},
		{"Codex's matched or beaten", pastNamed(t, shadowRowAt(t, entries, codexXhigh, 4).OwnPast, MatchedOrBeaten), "1/1", "1/1", 1},
		{"Opus's shadow tries' gate passes", pastNamed(t, entry(t, entries, opus).Builder.Tries[0].OwnPast, ShadowGatePasses), "1/1", "1/1", 0},
	} {
		if countOf(c.p.After) != c.after || countOf(c.p.Before) != c.before || c.p.Undated != c.undated || c.p.NoEvaluation {
			t.Errorf("%s: after %s, before %s, %+v; want after %s, before %s, %d of no day", c.name, countOf(c.p.After), countOf(c.p.Before), c.p, c.after, c.before, c.undated)
		}
	}
	if p := pastNamed(t, levelAt(t, entries, astra, 3).OwnPast, FalseFindings); p.Before.From != "2026-10-20" || p.After.From != "2026-10-22" {
		t.Errorf("Astra's halves' first days: %+v, %+v", p.Before, p.After)
	}
	if m := shadowRowAt(t, entries, codexXhigh, 4).Percentages[MatchedOrBeaten]; m.Of != 3 || m.From != "2026-10-25" {
		t.Errorf("matched or beaten now, its span's day the rows': %+v", m)
	}
	shadows := blockOf(printed(entries), "level 4, shadows")
	if !slices.ContainsFunc(strings.Split(shadows, "\n"), func(line string) bool {
		return holds(line, MatchedOrBeaten+": ", "after the last evaluation", "1 with no day")
	}) {
		t.Errorf("the shadows' own past, printed:\n%s", shadows)
	}
}

// pastCharter is a charter of the Builders api, web, and kit, and of a roster
// of each entry given, at its tier, active or not, each since 2026-10-01.
func pastCharter(t *testing.T, entries ...rosterEntry) *charter.Charter {
	ch := buildersCharter(t)
	ch.Roster = rosterWith(t, entries...)
	return ch
}

// Each row the tally assesses has its own past on each percentage it is
// assessed on, whatever its leader, in the text and in JSON, an early one
// with its standing and its mark: a reader's row of every read, an inactive
// entry's alone at its tier, of no leader, and a retired entry's among them,
// and a percentage --assess names; a Builder's rows of new work, of shadows,
// and of shadow tries where --assess names their gate passes. A row of fixes,
// a family row, and a row of shadow tries with no --assess have none.
func TestEachAssessedRowHasItsOwnPastWhateverItsLeader(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,cause\n"
	for pr, day := range map[int]string{1: "2026-10-10", 2: "2026-10-25"} {
		for _, reader := range []string{"astra,max", "fable-5.1,high", "opus-5.5,max"} {
			reads += fmt.Sprintf("%d,1,%s,%s,0,0,0,yes,3\n", pr, reader, day)
			findings += fmt.Sprintf("%d,1,a race,high,%s,yes,fixed,%s,builder\n", pr, reader, day)
		}
	}
	comparisons := comparisonsHead + "ex-0000001,1,4,web,web,,2026-10-01,astra,max,openai,,2026-10-25,\n"
	ch := pastCharter(t, rosterEntry{astra, 4, true}, rosterEntry{fable, 3, false}, rosterEntry{opusMax, 0, true}, rosterEntry{opus, 4, true}, rosterEntry{codexXhigh, 4, true})
	one := run(1, 10, 1, "merged", nil)
	runs := []*ticket.RunRecord{one, run(2, 25, 2, "merged", nil), run(3, 26, 3, "merged", func(r *ticket.RunRecord) { r.Imported = []string{ticket.ImportedFix} }), shadowOf(101, one, nil)}
	files := func() map[string]string {
		return map[string]string{ReadsFile: reads, FindingsFile: findings, ComparisonsFile: comparisons}
	}
	metrics := func(pasts []Past) []string {
		var said []string
		for _, p := range pasts {
			if p.After == nil || p.Before == nil {
				said = append(said, p.Metric+" with no halves")
				continue
			}
			said = append(said, p.Metric)
		}
		return said
	}
	entries, _ := evaluatedTally(t, ch, files(), []string{"2026-10-20-the-first.md"}, nil, runs...)
	for _, c := range []struct {
		key  string
		none NoLeader
	}{{astra, HasLeader}, {fable, NoLeaderAtLevel}, {opusMax, NoLeaderRetired}} {
		l := levelAt(t, entries, c.key, 3)
		if got := metrics(l.OwnPast); !slices.Equal(got, CorePercentages) || l.Assessments[0].NoLeader != c.none {
			t.Errorf("%s's own past on %q, its assessments %+v", c.key, got, l.Assessments)
		}
	}
	b := entry(t, entries, opus).Builder
	if got := metrics(newWork(t, entries, opus, 3).OwnPast); !slices.Equal(got, []string{CleanFirstBuilds}) || buildRowAt(t, entry(t, entries, opus), true, 3).OwnPast != nil || b.Tries[0].OwnPast != nil {
		t.Errorf("Opus's own past: new work %q, fixes %+v, shadow tries %+v", got, b.Fixes, b.Tries)
	}
	if got := metrics(shadowRowAt(t, entries, codexXhigh, 4).OwnPast); !slices.Equal(got, []string{ShadowPart, MatchedOrBeaten}) {
		t.Errorf("Codex's shadows' own past %q", got)
	}
	text := printed(entries)
	block, _, _ := strings.Cut(text[strings.Index(text, "\n"+astra+"  tier "):], "\n\n")
	if strings.Count(block, "own past ") != 1 || !holds(lineOf(block, "own past"), RecallHighToMedium+": ", "after the last evaluation", "on or before it") ||
		!strings.HasSuffix(lineOf(block, "own past"), markSaid(cli.Palette{}, true)) ||
		!holds(block, "\n"+strings.Repeat(" ", 17)+FalseFindings+": ") {
		t.Errorf("Astra's own past, printed once for its row of every read:\n%s", block)
	}
	if fixes := blockOf(text, "level 3, fixes"); strings.Contains(fixes, "own past") || strings.Contains(blockOf(text, "level 3, shadow tries"), "own past") {
		t.Errorf("a row of fixes or of shadow tries prints an own past:\n%s", text)
	}
	raw, err := json.Marshal(levelAt(t, entries, astra, 3))
	if err != nil || !holds(string(raw), `"own_past":[{"metric":"recall-high-to-medium","standing":"close","early":true,"after":{"count":`, `"before":{"count":`) {
		t.Errorf("Astra's own past in JSON: %s, %v", raw, err)
	}
	// --assess gives a percentage it names its own past too.
	entries, _ = evaluatedTally(t, ch, files(), []string{"2026-10-20-the-first.md"}, []string{"recall-high", GateFirstTry, ShadowGatePasses}, runs...)
	if got := metrics(levelAt(t, entries, astra, 3).OwnPast); !slices.Equal(got, append(slices.Clone(CorePercentages), "recall-high")) {
		t.Errorf("Astra's own past with --assess %q", got)
	}
	b = entry(t, entries, opus).Builder
	if work, tries := metrics(newWork(t, entries, opus, 3).OwnPast), metrics(b.Tries[0].OwnPast); !slices.Equal(work, []string{CleanFirstBuilds, GateFirstTry}) || !slices.Equal(tries, []string{ShadowGatePasses}) {
		t.Errorf("Opus's own past with --assess: new work %q, shadow tries %q", work, tries)
	}
	if !strings.Contains(blockOf(printed(entries), "level 3, shadow tries"), "own past       "+ShadowGatePasses+": ") {
		t.Errorf("the shadow tries' own past, printed:\n%s", printed(entries))
	}
	// With no evaluation, each row's own past says there is none.
	entries, _ = evaluatedTally(t, ch, files(), nil, nil, runs...)
	if got := metrics(levelAt(t, entries, astra, 3).OwnPast); !slices.Equal(got, []string{RecallHighToMedium + " with no halves", FalseFindings + " with no halves"}) ||
		!levelAt(t, entries, astra, 3).OwnPast[0].NoEvaluation {
		t.Errorf("Astra's own past with no evaluation %q", got)
	}
}

// flagEntry is an entry of key at tier, active or not, whose one row, of kind
// at level 3, counts metric over us, its percentage now every unit's.
func flagEntry(key string, tier int, active bool, kind, metric string, us []unit) Entry {
	ps := map[string]Percentage{metric: percentageOf(us, func(string) bool { return true })}
	u := units{metric: us}
	e := Entry{Key: key, Tier: tier, Active: active}
	switch kind {
	case KindAssigned:
		e.Role, e.Builder = config.RoleBuilder, &BuilderSummary{NewWork: []BuildRow{{Level: 3, Percentages: ps, units: u}}}
	case KindShadow:
		e.Role, e.Builder = config.RoleBuilder, &BuilderSummary{Shadows: []ShadowRow{{Level: 3, Percentages: ps, units: u}}}
	default:
		e.Role, e.Reader = config.RoleInspector, &ReaderSummary{Levels: []ReaderLevel{{Level: 3, Every: ReaderRow{Percentages: ps, units: u}}}}
	}
	return e
}

// flagged are the cases of the flag over entries, against ev, of the entry of
// key alone.
func flaggedOf(entries []Entry, ev Evaluation, key string) []Case {
	return slices.DeleteFunc(flagOf(flagRows(entries), ev), func(c Case) bool { return c.Key != key })
}

// The flag's comparisons, each firing, its units dated after the last
// evaluation and none before it: for co-reader recall on highs to mediums and
// false findings, a reader's, clean first builds, an assigned Builder's, and
// matched or beaten, a Builder shadow's, each behind its own past, behind its
// tier's leader, and ahead of the worst of the tier above, by the
// percentage's direction; and a shadow's part of its paired findings behind
// its own past and behind half. Each case names its entry, tier, level, kind,
// percentage, comparison, assessment, and the entry it is set against.
func TestEachComparisonOfEachCorePercentageFires(t *testing.T) {
	ev := Evaluation{Day: evalDay, Before: evalBefore}
	for _, c := range []struct{ kind, metric string }{{"", RecallHighToMedium}, {"", FalseFindings}, {KindAssigned, CleanFirstBuilds}, {KindShadow, MatchedOrBeaten}} {
		kind := c.kind
		if kind == "" {
			kind = KindReader
		}
		one := func(v Versus, s Standing, other string) []Case {
			return []Case{{Key: "a", Tier: 4, Level: 3, Kind: kind, Metric: c.metric, Versus: v, Assessment: s, Other: other}}
		}
		for _, s := range []struct {
			name    string
			entries []Entry
			want    []Case
		}{
			{"behind its own past", []Entry{flagEntry("a", 4, true, c.kind, c.metric, slices.Concat(twenty(c.metric, true, betweenEvals), twenty(c.metric, false, afterEval)))},
				one(VersusOwnPast, Behind, "")},
			{"behind its tier's leader", []Entry{flagEntry("a", 4, true, c.kind, c.metric, twenty(c.metric, false, afterEval)), flagEntry("l", 4, true, c.kind, c.metric, twenty(c.metric, true, afterEval))},
				one(VersusLeader, Behind, "l")},
			{"ahead of the worst of the tier above", []Entry{flagEntry("a", 4, true, c.kind, c.metric, twenty(c.metric, true, afterEval)), flagEntry("w", 5, true, c.kind, c.metric, twenty(c.metric, false, afterEval))},
				one(VersusWorstAbove, Ahead, "w")},
		} {
			if got := flaggedOf(s.entries, ev, "a"); !slices.Equal(got, s.want) {
				t.Errorf("%s %s: %+v; want %+v", c.metric, s.name, got, s.want)
			}
		}
	}
	for _, s := range []struct {
		name string
		us   []unit
		want Versus
	}{
		{"behind its own past", slices.Concat(twenty(ShadowPart, true, betweenEvals), twenty(ShadowPart, false, afterEval)), VersusOwnPast},
		{"behind half", twenty(ShadowPart, false, afterEval), VersusHalf},
	} {
		want := []Case{{Key: "a", Tier: 4, Level: 3, Kind: KindShadow, Metric: ShadowPart, Versus: s.want, Assessment: Behind}}
		if got := flaggedOf([]Entry{flagEntry("a", 4, true, KindShadow, ShadowPart, s.us)}, ev, "a"); !slices.Equal(got, want) {
			t.Errorf("%s %s: %+v; want %+v", ShadowPart, s.name, got, want)
		}
	}
}

// A case fires where it holds now and did not hold over the units dated on
// or before the last evaluation's day: one that held then not early does not
// fire, behind its leader then and now, or behind its own past then, split at
// the evaluation before, and now, early now or not; with no evaluation before
// the last, no own past held then, so that case fires. A case whose
// comparison is early holds and fires, marked early, behind its leader on 9
// counted or on 4 pull requests, or where every entry is early, its leader
// too, or behind its own past on 9 counted since; one that held then only
// early and holds now not early
// fires, unmarked, and one that held then only early and holds now early
// still does not. With no evaluation at all, every case holding now fires,
// early or not, and no own past does. An inactive and a retired entry fire
// none.
func TestACaseFiresWhereItHoldsNowAndDidNotAtTheLastEvaluation(t *testing.T) {
	m := RecallHighToMedium
	ev := Evaluation{Day: evalDay, Before: evalBefore}
	leader := flagEntry("l", 4, true, "", m, twenty(m, true, betweenEvals))
	behind := func(us []unit) []Entry { return []Entry{flagEntry("a", 4, true, "", m, us), leader} }
	pastHeld := slices.Concat(twenty(m, true, beforeBoth), twenty(m, false, betweenEvals), twenty(m, false, afterEval))
	// Behind its own past then, on 20 counted each side, and now on 9 counted
	// since the evaluation.
	pastHeldEarlyNow := slices.Concat(twenty(m, true, beforeBoth), twenty(m, false, betweenEvals), unitsOf(0, 9, afterEval))
	// On four pull requests alone, whatever it counts.
	onFour := func(us []unit) []unit {
		for i := range us {
			us[i].of = fmt.Sprint(i % 4)
		}
		return us
	}
	for _, c := range []struct {
		name    string
		entries []Entry
		ev      Evaluation
		want    []string
	}{
		{"behind its leader then and now", behind(twenty(m, false, betweenEvals)), ev, nil},
		{"behind its own past then, split at the evaluation before, and now", []Entry{flagEntry("a", 4, true, "", m, pastHeld)}, ev, nil},
		{"behind its own past then, and now early", []Entry{flagEntry("a", 4, true, "", m, pastHeldEarlyNow)}, ev, nil},
		{"behind its own past now, with no evaluation before the last", []Entry{flagEntry("a", 4, true, "", m, pastHeld)}, Evaluation{Day: evalDay}, []string{"own-past"}},
		{"behind its leader now, early under 10 counted", behind(unitsOf(0, 9, afterEval)), ev, []string{"leader early"}},
		{"behind its leader now, early under 5 pull requests", behind(onFour(unitsOf(2, 20, afterEval))), ev, []string{"leader early"}},
		{"behind its leader now, every entry early, its leader too", []Entry{flagEntry("a", 4, true, "", m, unitsOf(1, 8, afterEval)), flagEntry("l", 4, true, "", m, unitsOf(9, 9, betweenEvals))}, ev, []string{"leader early"}},
		{"behind its own past now, early under 10 counted since", []Entry{flagEntry("a", 4, true, "", m, slices.Concat(twenty(m, true, betweenEvals), unitsOf(0, 9, afterEval)))}, ev, []string{"own-past early"}},
		{"behind its leader then only early, and now not early", behind(slices.Concat(unitsOf(0, 4, betweenEvals), unitsOf(2, 16, afterEval))), ev, []string{"leader"}},
		{"behind its leader then only early, and now early still", behind(slices.Concat(unitsOf(0, 4, betweenEvals), unitsOf(0, 4, afterEval))), ev, nil},
		{"behind its leader with no evaluation", behind(twenty(m, false, betweenEvals)), Evaluation{}, []string{"leader"}},
		{"behind its leader with no evaluation, early", behind(unitsOf(0, 9, betweenEvals)), Evaluation{}, []string{"leader early"}},
		{"behind its own past with no evaluation", []Entry{flagEntry("a", 4, true, "", m, pastHeld)}, Evaluation{}, nil},
		{"inactive", []Entry{flagEntry("a", 4, false, "", m, twenty(m, false, afterEval)), leader}, ev, nil},
		{"inactive, early", []Entry{flagEntry("a", 4, false, "", m, unitsOf(0, 9, afterEval)), leader}, ev, nil},
		{"retired", []Entry{flagEntry("a", 0, true, "", m, twenty(m, false, afterEval)), leader}, ev, nil},
	} {
		var got []string
		for _, k := range flaggedOf(c.entries, c.ev, "a") {
			said := k.Versus.String()
			if k.Early {
				said += " early"
			}
			got = append(got, said)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q; want %q", c.name, got, c.want)
		}
	}
}

// The worst of the tier above is picked among its entries that take work and
// are not early where any is, at the same level and kind, as a leader is but
// by the other direction: the lowest where higher is better and the highest
// where lower is, a tie going to the larger total and then to the key's
// order, an early entry, while any is not, and one that takes no work never
// the worst. Where every entry of the tier above is early the worst of them
// is named, by direction, and a case ahead of it holds, marked early.
func TestTheWorstOfTheTierAboveIsPickedByDirectionAndTie(t *testing.T) {
	ev := Evaluation{Day: evalDay}
	for _, c := range []struct {
		name   string
		metric string
		own    []unit
		above  map[string][]unit
		want   string
		early  bool
	}{
		{"higher better, a tie to the larger total", RecallHighToMedium, unitsOf(18, 20, afterEval),
			map[string][]unit{"x": unitsOf(2, 20, afterEval), "y": unitsOf(4, 40, afterEval), "z": unitsOf(0, 9, afterEval), "best": unitsOf(18, 20, afterEval)}, "y", false},
		{"a tie of totals to the key's order", RecallHighToMedium, unitsOf(18, 20, afterEval), map[string][]unit{"q": unitsOf(2, 20, afterEval), "p": unitsOf(2, 20, afterEval)}, "p", false},
		{"lower better, the highest", FalseFindings, unitsOf(2, 20, afterEval), map[string][]unit{"hi": unitsOf(18, 20, afterEval), "lo": unitsOf(2, 20, afterEval)}, "hi", false},
		{"every one early, the one there", RecallHighToMedium, unitsOf(18, 20, afterEval), map[string][]unit{"x": unitsOf(0, 9, afterEval)}, "x", true},
		{"every one early, the lowest of them", RecallHighToMedium, unitsOf(18, 20, afterEval), map[string][]unit{"x": unitsOf(1, 9, afterEval), "w": unitsOf(0, 8, afterEval)}, "w", true},
		{"every one early, lower better, the highest of them", FalseFindings, unitsOf(2, 20, afterEval), map[string][]unit{"hi": unitsOf(8, 8, afterEval), "lo": unitsOf(7, 9, afterEval)}, "hi", true},
	} {
		entries := []Entry{flagEntry("a", 4, true, "", c.metric, c.own)}
		for key, us := range c.above {
			entries = append(entries, flagEntry(key, 5, true, "", c.metric, us))
		}
		entries = append(entries, flagEntry("idle", 5, false, "", c.metric, unitsOf(0, 20, afterEval)))
		var got string
		var early bool
		for _, k := range flaggedOf(entries, ev, "a") {
			if k.Versus == VersusWorstAbove && k.Assessment == Ahead {
				got, early = k.Other, k.Early
			}
		}
		if got != c.want || early != c.early {
			t.Errorf("%s: the worst %q, marked early %v; want %q, %v", c.name, got, early, c.want, c.early)
		}
	}
}

// Each comparison of the flag says its word as JSON and its facts to a
// person: behind its own past, behind the leader of its tier and who leads,
// ahead of the worst of the tier above and which tier and entry that is, and
// behind half; and a case names its entry, level, kind, and percentage, and
// its early mark after them where it is marked, its JSON carrying the mark
// true or false. None says a word the tally's print keeps out.
func TestEachComparisonOfTheFlagSaysItsFacts(t *testing.T) {
	const key, other = "builder;code;codex;gpt-6-astra;max", "builder;code;claudecode;claude-opus-5-5;xhigh"
	for _, c := range []struct {
		k     Case
		word  string
		facts []string
	}{
		{Case{Versus: VersusOwnPast, Assessment: Behind}, "own-past", []string{"behind", "its own past"}},
		{Case{Versus: VersusLeader, Assessment: Behind, Other: other}, "leader", []string{"behind", "the leader of its tier", other}},
		{Case{Versus: VersusWorstAbove, Assessment: Ahead, Tier: 3, Other: other}, "worst-above", []string{"ahead", "the worst of tier 4", "takes work", other}},
		{Case{Versus: VersusHalf, Assessment: Behind}, "half", []string{"behind", "half"}},
	} {
		raw, err := json.Marshal(c.k.Versus)
		if c.k.Versus.String() != c.word || err != nil || string(raw) != `"`+c.word+`"` {
			t.Errorf("comparison %d: %q, %s, %v", c.k.Versus, c.k.Versus.String(), raw, err)
		}
		if said := versusSaid(cli.Palette{}, c.k); !holds(said, c.facts...) {
			t.Errorf("comparison %d says %q, lacking one of %q", c.k.Versus, said, c.facts)
		}
	}
	for kind, words := range map[string]string{KindReader: "reader", KindAssigned: "assigned Builder", KindShadow: "Builder shadow"} {
		k := Case{Key: key, Level: 4, Kind: kind, Metric: CleanFirstBuilds, Versus: VersusLeader, Assessment: Behind, Other: other}
		said := caseSaid(cli.Palette{}, k)
		if !holds(said, key, "level 4", ", "+words+", ", CleanFirstBuilds) {
			t.Errorf("a case of kind %s says %q", kind, said)
		}
		for _, word := range []string{"move", " met ", "met for", "results:"} {
			if strings.Contains(said, word) {
				t.Errorf("a case says %q: %q", word, said)
			}
		}
		if strings.Contains(said, "early") {
			t.Errorf("a case not marked early says %q", said)
		}
		k.Early = true
		if marked := caseSaid(cli.Palette{}, k); marked != said+markSaid(cli.Palette{}, true) {
			t.Errorf("a case marked early says %q", marked)
		}
	}
	for _, early := range []bool{false, true} {
		raw, err := json.Marshal(Case{Key: key, Tier: 4, Level: 4, Kind: KindReader, Metric: FalseFindings, Versus: VersusHalf, Assessment: Behind, Early: early})
		if err != nil || !strings.Contains(string(raw), fmt.Sprintf(`"assessment":"behind","early":%v`, early)) {
			t.Errorf("a case marked early %v in JSON: %s, %v", early, raw, err)
		}
	}
}

// The evaluation's line prints after the commits' lines and the missing
// tables', and the flag after it, each firing case on a line of its own,
// before the entries; with none firing, one line says so. The JSON carries
// last_evaluation between missing and flag, and flag before the entries. No
// line of them says a word the tally's print keeps out.
func TestTheFlagPrintsAfterTheEvaluationsLineAndBeforeTheEntries(t *testing.T) {
	cases := []Case{
		{Key: astra, Tier: 4, Level: 3, Kind: KindReader, Metric: FalseFindings, Versus: VersusOwnPast, Assessment: Behind},
		{Key: opus, Tier: 4, Level: 4, Kind: KindAssigned, Metric: CleanFirstBuilds, Versus: VersusLeader, Assessment: Behind, Other: codex},
	}
	rep := &Report{Project: "p", Studio: "/studio", Uncommitted: []string{}, Missing: []string{missingSaid(ChecksFile)},
		LastEvaluation: Evaluation{Day: evalDay, Names: []string{"2026-12-20-the-first.md"}, Before: evalBefore}, Flag: cases,
		Entries: []Entry{{Key: astra, Role: config.RoleInspector, Tier: 4, Active: true, Reader: &ReaderSummary{Levels: []ReaderLevel{}}}}, LeftOut: []string{}}
	var text strings.Builder
	printReport(&text, cli.Palette{}, rep)
	lines := strings.Split(text.String(), "\n")
	labelled := func(line, label string) bool {
		return strings.HasPrefix(line, label+" ") && strings.TrimSpace(line) != label
	}
	if len(lines) < 8 || !strings.HasPrefix(lines[2], "missing ") || !labelled(lines[3], "evaluation") || !holds(lines[3], evalDay, "2026-12-20-the-first.md", evalBefore) ||
		!labelled(lines[4], "flag") || !holds(lines[4], astra, "level 3", "reader", FalseFindings, "behind", "own past") ||
		!strings.HasPrefix(lines[5], strings.Repeat(" ", 15)) || !holds(lines[5], opus, "level 4", "assigned Builder", CleanFirstBuilds, "behind", "leader", codex) ||
		lines[6] != "" || !strings.HasPrefix(lines[7], astra+"  tier 4") {
		t.Errorf("the evaluation's line and the flag, printed:\n%s", text.String())
	}
	if strings.Index(lines[3], evalDay) > strings.Index(lines[3], evalBefore) {
		t.Errorf("the evaluation's line names the one before it first: %q", lines[3])
	}
	raw, err := json.Marshal(rep)
	at := func(key string) int { return strings.Index(string(raw), `"`+key+`":`) }
	if err != nil || at("missing") < 0 || at("missing") > at("last_evaluation") || at("last_evaluation") > at("flag") || at("flag") > at("entries") ||
		!strings.Contains(string(raw), `"flag":[{"key":"`+astra+`","tier":4,"level":3,"kind":"reader","metric":"false-findings","versus":"own-past","assessment":"behind","early":false},`) {
		t.Errorf("the evaluation and the flag in JSON: %s, %v", raw, err)
	}
	rep.Flag = []Case{}
	text.Reset()
	printReport(&text, cli.Palette{}, rep)
	if lines := strings.Split(text.String(), "\n"); !labelled(lines[4], "flag") || !holds(lines[4], "no case fires") || lines[5] != "" {
		t.Errorf("no case firing, printed:\n%s", text.String())
	}
	for _, word := range []string{"move", " met ", "met for", "results:"} {
		if head, _, _ := strings.Cut(text.String(), "\n\n"); strings.Contains(head, word) || strings.Contains(evaluationSaid(cli.Palette{}, Evaluation{NoFolder: true}), word) ||
			strings.Contains(evaluationSaid(cli.Palette{}, Evaluation{Names: []string{}}), word) {
			t.Errorf("the evaluation's line or the flag says %q:\n%s", word, text.String())
		}
	}
}

// Through the tally, the flag reads a Builder's clean first builds from its
// builds' units: of two Builders at tier 4 with ten builds of new work each,
// every read of them marked, kit's failing their gates is behind Opus's on
// clean first builds, which fires with no evaluation and with one before the
// builds, the only case of clean first builds that fires; and with one after
// them, when it held already, no case of clean first builds fires.
func TestTheTallyFlagsABuilderBehindItsLeaderOnCleanFirstBuildsFromItsBuilds(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n"
	var runs []*ticket.RunRecord
	for n := 1; n <= 20; n++ {
		reads += fmt.Sprintf("%d,1,astra,max,2026-10-%02d,0,0,0,yes,3\n", n, 5+n)
		if n <= 10 {
			runs = append(runs, run(n, 5+n, n, "merged", nil))
			continue
		}
		runs = append(runs, run(n, 5+n, n, "merged", func(r *ticket.RunRecord) {
			in("o/api", n, kitEntry)(r)
			r.Builder, r.Gate = "kit", []ticket.GateResult{{Check: "test", Mend: ticket.MendWork}}
		}))
	}
	behind := []Case{{Key: kitEntry, Tier: 4, Level: 3, Kind: KindAssigned, Metric: CleanFirstBuilds, Versus: VersusLeader, Assessment: Behind, Other: opus}}
	for _, c := range []struct {
		name    string
		records []string
		want    []Case
	}{{"no evaluation", nil, behind}, {"one before the builds", []string{"2026-10-01-the-first.md"}, behind}, {"one after the builds", []string{"2026-10-31-the-first.md"}, nil}} {
		entries, tables := evaluatedTally(t, buildersCharter(t), map[string]string{ReadsFile: reads}, c.records, nil, runs...)
		if clean := newWork(t, entries, kitEntry, 3).Percentages[CleanFirstBuilds]; clean.Count != 0 || clean.Of != 10 {
			t.Fatalf("kit's clean first builds %+v", clean)
		}
		got := slices.DeleteFunc(slices.Clone(tables.Flag), func(k Case) bool { return k.Metric != CleanFirstBuilds })
		if !slices.Equal(got, c.want) || tables.Flag == nil {
			t.Errorf("%s: the flag %+v; want its cases of clean first builds %+v", c.name, tables.Flag, c.want)
		}
	}
}

// The command's help says, in its own words, how an evaluation's record gives
// it its day and how the folder is read, the own past, its early mark, and its
// line before any evaluation, each unit's day, and why a case is on the flag,
// what it is set against, the worst of the tier above picked among the
// entries not early where any is, a case marked early shown and firing as any
// other, one that held then only early firing again when it holds not early,
// and how what held then is worked out; and no longer that the own past is
// not yet counted, that the flag names whatever has changed, nor that an
// early comparison never holds. Each group of facts is found in any one
// sentence that holds the whole of it, and a fact the help once said in two
// places is now said in one sentence alone.
func TestTheTallysHelpSaysTheLastEvaluationTheOwnPastAndTheFlag(t *testing.T) {
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	cmd, _, err := root.Find([]string{"tally"})
	if err != nil {
		t.Fatal(err)
	}
	help := words(cmd.Long)
	for _, together := range [][]string{
		{"an evaluation is recorded by a file", EvaluationsDir + "/", "name starts with its day", "2026-12-20-tier-review.md", "an evaluation on 2026-12-20"},
		{"a record is a regular file", "<yyyy-mm-dd>-<words>.md", "a day on the calendar", "passes over index.md", "any other name", "a link", "a folder", "another kind of file",
			"left-out list", "unread"},
		{"reached as the tables are", "a link", "stays inside the studio", "is followed", "leads out of it", "refuses the tally"},
		{"latest day a record names", "is the last evaluation", "however many records name it", "latest earlier day", "the evaluation before it"},
		{"the evaluation's line", "under the commits' lines", "the missing tables'", "the last evaluation's day", "its records' names", "the day of the one before",
			"says there is none", "a missing folder", "never as a missing table"},
		{"every assessed row", "prints an own past", "each percentage it is assessed on", "whatever its leader", "an inactive or retired entry's row", "a row with no leader",
			"have one too"},
		{"splits what the percentage counted", "its units", "at the last evaluation's day", "those after it against those on or before it", "as a row is set against its leader"},
		{"as a row is set against its leader, whatever the counts", "marked early where either side has fewer than the counts above", "no standing where either counts nothing"},
		{"behind means", "done worse since the evaluation", "than before it"},
		{"each percentage prints a line", "both sides", "where any unit has no day", "how many"},
		{"until the studio holds a record", "the own past is one line", "none yet"},
		{"a row of fixes", "a family row", "a row of shadow tries with no --assess", "no own past"},
		{"a unit's day depends on what it is"},
		{"a finding", "recall and false findings", "the day of its read", "a build", "the utc day its first run started", "a builder shadow",
			"the earliest shadow run of its ticket by its builder", "no day where the records hold none", "a shadow try", "the utc day it started"},
		{"near midnight", "utc day", "a day to either side", "the evaluation's", "the studio's own"},
		{"a unit on the evaluation's day", "on or before it"},
		{"a unit with no day", "still counts in the percentage now", "neither side of the own past", "not in the flag's count", "as of the evaluation"},
		{"between the evaluation's line and the entries", "a line for each case", "come to hold since the last evaluation"},
		{"one line saying no case fires"},
		{"a case is a row behind or ahead", "on one core percentage"},
		{"its line names the entry", "the level", "the kind of row", "the percentage", "what the row is behind or ahead of", "the entry it is set against"},
		{"(reader, assigned builder, or builder shadow)"},
		{"held at the last evaluation too", "prints nothing unless it held then only early"},
		{"no longer holds", "prints nothing"},
		{"with no evaluation recorded", "every case that holds now fires"},
		{"only an entry that takes work has cases", "never an inactive or retired one"},
		{RecallHighToMedium, FalseFindings, CleanFirstBuilds, MatchedOrBeaten, "behind its own past", "behind its tier's leader", "ahead of the worst entry of the tier above",
			"at its level and of its kind"},
		{"that worst entry", "the lowest where higher is better", "the highest on false-findings"},
		{"that worst entry", "among the entries of the tier above that take work and are not early where any is"},
		{"that worst entry", "where every one of them is early", "the worst of them all, marked early"},
		{"that worst entry", "a tie going to the one with more counted", "then to the first in the key's order"},
		{ShadowPart, "behind its own past", "behind half"},
		{"a case is marked early where its comparison is", "a case marked early is shown and fires as any other", "its line and its json marking it"},
		{"to tell what held at the last evaluation", "works the cases out again", "over the units on or before its day"},
		{"to tell what held at the last evaluation", "the roster as it stands now"},
		{"to tell what held at the last evaluation", "each own past split at the evaluation before"},
		{"where there was none before", "no row was behind its own past then"},
		{"a case that held then only early", "fires again when it holds now not early", "first seen on few counts", "seen again once its counts are enough"},
		{"one that held then not early does not", "early or not now"},
		{"nothing of the flag is kept", "each tally works it out afresh"},
		{"evaluations not in that commit"},
	} {
		if sentenceHolding(help, together...) == "" {
			t.Errorf("no sentence of the help holds all of %q", together)
		}
	}
	// Each of these facts is said once: that every case holding now fires
	// with no evaluation, that the flag shows the cases come to hold since,
	// that the units are split at the evaluation's day, and that every
	// assessed row has an own past.
	for _, once := range [][]string{{"every case that holds now"}, {"come to hold since"}, {"the last evaluation's day", "on or before it", "after"}, {"every assessed row", "own past"}} {
		if n := sentencesHolding(help, once...); n != 1 {
			t.Errorf("%d sentences of the help hold all of %q, not one:\n%s", n, once, cmd.Long)
		}
	}
	for _, gone := range []string{"not yet counted", "has changed since the last evaluation", "comes out early never holds", "a case that was early then", "fewer than an assessment needs"} {
		if strings.Contains(help, gone) {
			t.Errorf("the help still says %q:\n%s", gone, cmd.Long)
		}
	}
}

// sentencesHolding counts the sentences of text, split as sentenceHolding
// splits them, that hold every one of facts, all read without letter case.
func sentencesHolding(text string, facts ...string) int {
	n := 0
	for _, s := range strings.Split(strings.ToLower(text), ". ") {
		if !slices.ContainsFunc(facts, func(f string) bool { return !strings.Contains(s, strings.ToLower(f)) }) {
			n++
		}
	}
	return n
}

// A row of round comparison whose outcome is held, or none, counts in its
// shadow's paired findings alone, at its own grade: written with the text of
// a round 1 finding, it joins none, so neither its missed_by nor its grade
// reaches that finding. It is in no Builder's held findings, apart or not,
// unfulfilled findings, clean first build, or late misses, held or of no
// outcome alike.
func TestAComparisonRowHeldOrOfNoOutcomeCountsInThePairedFindingsAlone(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n1,1,astra,max,2026-10-10,0,0,0,yes,3\n2,1,astra,max,2026-10-11,0,0,0,yes,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,cause,traced_to,missed_by\n" +
		"1,1,an old ask,medium,astra,max,yes,fixed,2026-10-10,unfulfilled,,\n" +
		"1,1,the shadow's high,high,astra,max,yes,held,2026-10-10,builder,,web\n" +
		"1,comparison,an old ask,medium-high,gemini-4-neon,xhigh,yes,held,2026-10-14,unfulfilled,,web\n" +
		"1,comparison,the shadow's high,low,gemini-4-neon,xhigh,yes,,2026-10-14,builder,,api\n" +
		"1,comparison,a review's own,high,gemini-4-neon,xhigh,yes,held,2026-10-14,builder,,api\n" +
		"2,comparison,a review's old one,high,gemini-4-neon,xhigh,yes,held,2026-10-14,earlier-code,o/api#1,api\n" +
		"2,comparison,another review's old one,high,gemini-4-neon,xhigh,yes,,2026-10-14,earlier-code,o/api#1,api\n"
	comparisons := comparisonsHead + "ex-0000001,1,3,web,web,,2026-10-01,gemini-4-neon,xhigh,google,,2026-10-14,\n"
	entries, _ := builderTally(t, buildersCharter(t), map[string]string{ReadsFile: reads, FindingsFile: findings, ComparisonsFile: comparisons}, nil, nil,
		run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", nil))
	r := newWork(t, entries, opus, 3)
	if heldSaid(r) != "0 0 1 0 0, 0 left out" || gradesSaid(r.Held.Comparison) != "0 0 0 0 0" || r.Unfulfilled.Count != 1 || r.LateMisses.Count != 0 {
		t.Errorf("Opus's held %s, a comparison's alone %s, unfulfilled %+v, late misses %+v", heldSaid(r), gradesSaid(r.Held.Comparison), r.Unfulfilled, r.LateMisses)
	}
	if clean := r.Percentages[CleanFirstBuilds]; clean.Count != 2 || clean.Of != 2 {
		t.Errorf("Opus's clean first builds %+v", clean)
	}
	p := shadowRowAt(t, entries, codexXhigh, 3).Paired
	if gradesSaid(p.Lead) != "1 0 0 0 1" || gradesSaid(p.Shadow) != "0 1 0 0 0" || p.Tickets != 1 {
		t.Errorf("the paired findings: the lead's %s, the shadow's %s, %+v", gradesSaid(p.Lead), gradesSaid(p.Shadow), p)
	}
}

// No row of round comparison, whatever its outcome, sets the readers' first
// day a cause is written, nor the first traced finding's day: the summary's
// two days are the other rows' though the comparison's rows are earlier.
func TestNoComparisonRowSetsAReadersFirstDays(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n1,1,astra,max,2026-10-20,0,0,0,yes,3\n2,1,astra,max,2026-10-21,0,0,0,yes,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,cause,traced_to\n" +
		"2,comparison,a review's old one,high,gemini-4-neon,xhigh,yes,held,2026-10-02,earlier-code,o/api#1\n" +
		"2,comparison,a checked old one,high,gemini-4-neon,xhigh,yes,fixed,2026-10-03,earlier-code,o/api#1\n" +
		"2,comparison,a caused one,low,gemini-4-neon,xhigh,yes,wrong,2026-10-04,reader,\n" +
		"1,1,a caused finding,low,astra,max,yes,fixed,2026-10-20,builder,\n" +
		"2,1,a traced finding,high,astra,max,yes,fixed,2026-10-21,earlier-code,o/api#1\n"
	_, summary := summed(t, roster(t), reads, findings, nil, run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", nil))
	if summary.CausesFrom != "2026-10-20" || summary.TracedFrom != "2026-10-21" {
		t.Errorf("causes from %q, traced from %q; want the readers' rows' days", summary.CausesFrom, summary.TracedFrom)
	}
}
