package tally

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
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

// newWork is the row of the Builder entry of key's builds of new work at
// level, the test failing where it has none.
func newWork(t *testing.T, entries []Entry, key string, level int) BuildRow {
	t.Helper()
	return buildRowAt(t, entry(t, entries, key), false, level)
}

// buildRowAt is the row of e's builds of new work, or of fixes, at level.
func buildRowAt(t *testing.T, e Entry, fix bool, level int) BuildRow {
	t.Helper()
	if e.Builder == nil {
		t.Fatalf("%s holds no Builder's summary: %+v", e.Key, e)
	}
	rows := e.Builder.NewWork
	if fix {
		rows = e.Builder.Fixes
	}
	for _, r := range rows {
		if r.Level == level {
			return r
		}
	}
	t.Fatalf("%s has no row of fixes %v at level %d: %+v", e.Key, fix, level, e.Builder)
	return BuildRow{}
}

// shadowRowAt is the row of the Builder entry of key's shadows at level.
func shadowRowAt(t *testing.T, entries []Entry, key string, level int) ShadowRow {
	t.Helper()
	e := entry(t, entries, key)
	if e.Builder != nil {
		for _, r := range e.Builder.Shadows {
			if r.Level == level {
				return r
			}
		}
	}
	t.Fatalf("%s has no row of shadows at level %d: %+v", key, level, e.Builder)
	return ShadowRow{}
}

// heldSaid says a row of builds' held findings of round 1, highest first, and
// how many builds it left out of them as incomplete.
func heldSaid(r BuildRow) string {
	return fmt.Sprintf("%d %d %d %d %d, %d left out", r.Held.ByGrade["high"], r.Held.ByGrade["medium-high"], r.Held.ByGrade["medium"], r.Held.ByGrade["medium-low"], r.Held.ByGrade["low"], r.Held.LeftOut)
}

// gradesSaid says counts at each grade, highest first.
func gradesSaid(by map[string]int) string {
	return fmt.Sprintf("%d %d %d %d %d", by["high"], by["medium-high"], by["medium"], by["medium-low"], by["low"])
}

// notedOf are the reasons of notes, in their order.
func notedOf(notes []note) []noted {
	var whys []noted
	for _, n := range notes {
		whys = append(whys, n.why)
	}
	return whys
}

// The Builders' tests' entries and Builders: api, Opus's Builder whose runs
// run() makes; web, a shadow Builder of Codex's, its charter's entry at
// xhigh; kit, another Builder, on Fable's.
const (
	codexXhigh = "builder;code;codex;gpt-6-astra;xhigh"
	kitEntry   = "builder;code;claudecode;claude-fable-5-1;high"
)

// buildersCharter is a charter of the Builders api, web, and kit, a roster of
// each Builder entry and reader of the tests at tier 4 since 2026-10-01, and
// a [[shadow_batch]] of web at levels 3 and 4 from 2026-10-01.
func buildersCharter(t *testing.T) *charter.Charter {
	t.Helper()
	on := func(key string) config.Builder {
		k, err := config.ParseKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return config.Builder{Remote: "git@example.invalid:o/api.git", Harness: k.Harness, Kind: k.Kind, Model: k.Model, Effort: k.Effort}
	}
	return &charter.Charter{Project: "p",
		Builders:      config.Builders{"api": on(opus), "web": on(codexXhigh), "kit": on(kitEntry)},
		ShadowBatches: []charter.ShadowBatch{batch(t, "web", []int{3, 4}, 10, "2026-10-01", "")},
		Roster:        rosterOf(t, map[string]int{opus: 4, codex: 4, codexXhigh: 4, kitEntry: 4, astra: 4, fable: 4})}
}

// studioWith is a studio folder holding each of files, by its path in the
// studio.
func studioWith(t *testing.T, files map[string]string) string {
	t.Helper()
	studio := t.TempDir()
	for rel, text := range files {
		path := filepath.Join(studio, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return studio
}

// builderTally is the tally under charter ch of the tables of a studio
// holding files, each by its path, over an index holding tickets and runs,
// assessing assess beside the core percentages; and its tables.
func builderTally(t *testing.T, ch *charter.Charter, files map[string]string, tickets []*ticket.Ticket, assess []string, runs ...*ticket.RunRecord) ([]Entry, *Tables) {
	t.Helper()
	for _, rel := range []string{ReadsFile, FindingsFile} {
		if _, ok := files[rel]; !ok {
			files[rel] = map[string]string{ReadsFile: readsHead, FindingsFile: "pr,finding,grade\n"}[rel]
		}
	}
	tables, err := readTables(studioWith(t, files))
	if err != nil {
		t.Fatal(err)
	}
	ix := indexOf(t, runs...)
	for _, tk := range tickets {
		if err := ix.Upsert(tk, false); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := ix.Conn(t.Context())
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

// taskOf is a task of id, done, fixing fixes where it is not "".
func taskOf(id, fixes string) *ticket.Ticket {
	return &ticket.Ticket{ID: id, Project: "p", Type: ticket.TypeTask, To: "api", Status: ticket.StatusDone, Title: "a task", Version: 1, Fixes: fixes,
		UpdatedAt: time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)}
}

// blockOf is the lines of text from the one that starts with head, its leading
// spaces trimmed, to the next that starts a level's row or an entry, or the
// end.
func blockOf(text, head string) string {
	at := strings.Index(text, "\n  "+head+"\n")
	if at < 0 {
		return ""
	}
	block := text[at+1:]
	for i, line := range strings.Split(block, "\n")[1:] {
		if strings.HasPrefix(line, "  level ") || !strings.HasPrefix(line, "  ") {
			return strings.Join(strings.Split(block, "\n")[:i+1], "\n")
		}
	}
	return block
}

// A build is new work where the records call none of its runs a fix, and a
// fix where its ticket names the ticket it fixes or the import marked a run of
// it one, a run between two that are not marked among several runs too, so
// that a build whose kind were its last-read run's, read in either order,
// would be new work; each kind prints a row of its own at each level, the
// fixes' with no clean first builds, no assessment, and no own past, in the
// text and in JSON. A build whose round 1 reads are marked the other way,
// read_kind fix on new work or first on a fix, is named, and still counts,
// the records' word counting; a mark that agrees, and one of a later round,
// are not.
func TestABuildOfNewWorkAndOfAFixPrintInRowsOfTheirOwn(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level,read_kind\n" +
		"1,1,astra,max,2026-10-10,0,0,0,yes,3,fix\n" +
		"2,1,astra,max,2026-10-11,0,0,0,yes,3,first\n" +
		"3,1,astra,max,2026-10-12,0,0,0,yes,3,fix\n" +
		"3,2,astra,max,2026-10-13,0,0,0,yes,3,first\n"
	unmarked := run(4, 14, 0, "", nil)
	marked := run(54, 14, 0, "", func(r *ticket.RunRecord) {
		r.Ticket, r.Imported = unmarked.Ticket, []string{ticket.ImportedFix}
		later(r, 1)
	})
	entries, _ := builderTally(t, buildersCharter(t), map[string]string{ReadsFile: reads}, []*ticket.Ticket{taskOf("ex-0000001", ""), taskOf("ex-0000002", "ex-0000001")}, nil,
		run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", nil),
		run(3, 12, 3, "merged", func(r *ticket.RunRecord) { r.Imported = []string{ticket.ImportedFix} }),
		unmarked, marked, run(104, 15, 4, "merged", roundOf(unmarked)))
	newWorkRow, fixes := newWork(t, entries, opus, 3), buildRowAt(t, entry(t, entries, opus), true, 3)
	if newWorkRow.Builds != 1 || fixes.Builds != 3 {
		t.Errorf("Opus's new work %+v, fixes %+v", newWorkRow, fixes)
	}
	if _, clean := fixes.Percentages[CleanFirstBuilds]; clean || fixes.Assessments != nil || fixes.OwnPast != nil || len(newWorkRow.Assessments) != 1 ||
		len(newWorkRow.OwnPast) != 1 || newWorkRow.OwnPast[0].Metric != CleanFirstBuilds || !newWorkRow.OwnPast[0].NoEvaluation {
		t.Errorf("the fixes are assessed, or the new work not: %+v, %+v", fixes, newWorkRow)
	}
	b := entry(t, entries, opus).Builder
	if !slices.Equal(notedOf(b.notes), []noted{noteMarkedOtherWay, noteMarkedOtherWay}) || b.notes[0].build.pr != 1 || !slices.Equal(b.notes[0].lines, []int{2}) || b.notes[0].build.fix ||
		b.notes[1].build.pr != 2 || !slices.Equal(b.notes[1].lines, []int{3}) || !b.notes[1].build.fix {
		t.Errorf("the builds noted: %+v", b.notes)
	}
	if len(b.Named) != 2 || len(b.LeftOut) != 0 {
		t.Errorf("the builds named %q, left out %q", b.Named, b.LeftOut)
	}
	text := printed(entries)
	work, fix := blockOf(text, "level 3, new work"), blockOf(text, "level 3, fixes")
	if !holds(lineOf(work, "builds"), "1 build (") || !holds(work, CleanFirstBuilds, "assessed", "own past") || !holds(lineOf(fix, "builds"), "3 builds") ||
		strings.Contains(fix, CleanFirstBuilds) || strings.Contains(fix, "assessed") || strings.Contains(fix, "own past") {
		t.Errorf("the rows printed:\n%s", text)
	}
	raw, err := json.Marshal(entry(t, entries, opus).Builder.Fixes)
	if err != nil || strings.Contains(string(raw), CleanFirstBuilds) || strings.Contains(string(raw), "assessments") || strings.Contains(string(raw), "own_past") || !strings.Contains(string(raw), `"builds":3,`) {
		t.Errorf("the fixes in JSON: %s, %v", raw, err)
	}
}

// A build's held findings at a grade are the distinct held findings of its
// pull request's round 1 whose missed_by names its Builder, or is empty on
// every row: one two readers hold counts once, and one of an empty missed_by,
// one whose cell names it beside another, and two whose two rows name it and
// another Builder each, one in each order, so that neither row's word alone
// decides, count; one naming another Builder, none, one not
// held, and one of round 2 do not. A row of round comparison of a settled
// outcome and the same text joins the round 1 finding, its repo given where
// theirs is not and its text written with spaces around it, and it still
// counts once; one of a settled outcome and a text no other round holds
// counts apart, where it names the Builder, and not where it names another
// alone. A row of round comparison whose
// outcome is held, or none, counts in neither, naming the Builder or not; and
// one held with a round 1 finding's text joins none, so the round 1 finding
// of an empty missed_by still counts against the Builder, not taking the
// row's missed_by of another Builder. A build one read
// of whose pull request lacks outcomes yes is left out as incomplete. A
// comparison's row is named for none of a reader's reasons, its comparer's
// name saasy's table lacks, and one by a reader the table knows is in none of
// that reader's findings by outcome and grade.
func TestABuildsHeldFindingsAreItsRound1ReadsNamingItsBuilder(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,1,astra,max,2026-10-10,0,0,0,yes,3\n" +
		"1,1,fable-5.1,high,2026-10-10,0,0,0,yes,3\n" +
		"1,2,opus-5.5,xhigh,2026-10-12,0,0,0,yes,3\n" +
		"2,1,astra,max,2026-10-11,0,0,0,,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,missed_by,repo\n" +
		"1,1,a lock dropped,high,astra,max,yes,fixed,2026-10-10,api,\n" +
		"1,1,a lock dropped,high,fable-5.1,high,yes,fixed,2026-10-10,api,\n" +
		"1,1,an old race,medium-high,astra,max,yes,fixed,2026-10-10,,\n" +
		"1,1,the shadow's gap,medium,astra,max,yes,held,2026-10-10,web,\n" +
		"1,1,older code's,medium,fable-5.1,high,yes,fixed,2026-10-10,none,\n" +
		"1,1,a split blame,medium,astra,max,yes,fixed,2026-10-10,web,\n" +
		"1,1,a split blame,medium,fable-5.1,high,yes,fixed,2026-10-10,api,\n" +
		"1,1,a split blame reversed,medium,astra,max,yes,fixed,2026-10-10,api,\n" +
		"1,1,a split blame reversed,medium,fable-5.1,high,yes,fixed,2026-10-10,web,\n" +
		"1,1,a wrong one,low,astra,max,yes,wrong,2026-10-10,api,\n" +
		"1,1,a split cell,low,astra,max,yes,fixed,2026-10-10, kit ; api ,\n" +
		"1,2,a round 2 slip,high,opus-5.5,xhigh,yes,fixed,2026-10-12,api,\n" +
		"1,comparison,  a lock dropped  ,high,gemini-4-neon,xhigh,yes,fixed,2026-10-14,api;web,o/api\n" +
		"1,comparison,a comparer's own,medium-low,gemini-4-neon,xhigh,yes,backlog,2026-10-14,api,\n" +
		"1,comparison,a comparer's other,low,gemini-4-neon,xhigh,yes,backlog,2026-10-14,web,\n" +
		"1,comparison,a review's high,high,gemini-4-neon,xhigh,yes,held,2026-10-14,api,\n" +
		"1,comparison,a review's undecided one,medium-high,gemini-4-neon,xhigh,yes,,2026-10-14,api,\n" +
		"1,comparison,an old race,medium-high,gemini-4-neon,xhigh,yes,held,2026-10-14,web,\n" +
		"1,comparison,astra's comparison find,high,astra,max,yes,held,2026-10-14,none,\n" +
		"2,1,a high of an incomplete build,high,astra,max,yes,fixed,2026-10-11,api,\n"
	entries, tables := builderTally(t, buildersCharter(t), map[string]string{ReadsFile: reads, FindingsFile: findings}, nil, nil,
		run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", nil))
	r := newWork(t, entries, opus, 3)
	if heldSaid(r) != "1 1 2 0 1, 1 left out" || gradesSaid(r.Held.Comparison) != "0 0 0 1 0" || r.Held.From != "2026-10-10" {
		t.Errorf("Opus's held findings: %s, a comparison's alone %s, %+v", heldSaid(r), gradesSaid(r.Held.Comparison), r.Held)
	}
	if len(tables.LeftOut) != 0 || len(tables.Summary.LeftOut) != 0 {
		t.Errorf("the rows named: %q, the readers' summary's %q", tables.LeftOut, tables.Summary.LeftOut)
	}
	if found := found(levelAt(t, entries, astra, 3).Findings); found != "fixed high 2, fixed medium-high 1, fixed medium 2, fixed low 1, held medium 1, wrong low 1" {
		t.Errorf("Astra's findings by outcome and grade: %s", found)
	}
	if text := printed(entries); !holds(lineOf(text, "held 1 high"), "1 high, 1 medium-high, 2 medium, 0 medium-low, 1 low", "1 build left out as incomplete", "2026-10-10") ||
		!holds(lineOf(text, "held, a comparison's alone"), "1 medium-low", "1 build left out as incomplete") {
		t.Errorf("Opus's held findings, printed:\n%s", text)
	}
}

// A clean first build is new work whose gate first passed after nothing but
// gate returns on the further test tiers (returns_test.go holds those), whose
// held findings of round 1 hold no high or medium-high, and whose round 1 row
// of chief-checks.csv is passed or none: of ten builds, one whose check
// passed, one whose ticket holds none and whose high is another Builder's,
// one whose check passed in round 1 and failed in round 2, and one whose
// highs rows of round comparison alone added, one settled and one held, are
// clean; one whose check failed or was skipped,
// one whose gate failed, and one holding a medium-high are not; one with no
// round 1 row is judged on its gate and reads alone and counted as check
// unknown, as is one whose two round 1 rows disagree, which is named and
// still counts. A check whose pr is no number, or whose result is none of the
// four, is left out and named.
func TestACleanFirstBuildPassedItsGateHeldNoHighAndPassedItsCheck(t *testing.T) {
	var reads strings.Builder
	reads.WriteString("pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n")
	var runs []*ticket.RunRecord
	for n := 1; n <= 10; n++ {
		fmt.Fprintf(&reads, "%d,1,astra,max,2026-10-%02d,0,0,0,yes,3\n", n, 9+n)
		runs = append(runs, run(n, 9+n, n, "merged", func(r *ticket.RunRecord) {
			if n == 5 {
				r.Gate = []ticket.GateResult{{Check: "test", Passed: false, Mend: ticket.MendWork}}
			}
		}))
	}
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,missed_by\n" +
		"2,1,the shadow's high,high,astra,max,yes,held,2026-10-11,web\n" +
		"6,1,a race,medium-high,astra,max,yes,fixed,2026-10-15,api\n" +
		"9,comparison,a comparer's high,high,gemini-4-neon,xhigh,yes,fixed,2026-10-20,api\n" +
		"9,comparison,a review's high,high,gemini-4-neon,xhigh,yes,held,2026-10-20,api\n"
	checks := "pr,round,result,date\n" +
		"1,1,passed,2026-10-11\n2,1,none,2026-10-12\n3,1,failed,2026-10-13\n4,1,skipped,2026-10-14\n5,1,passed,2026-10-15\n6,1,passed,2026-10-16\n" +
		"8,1,passed,2026-10-18\n8,1,failed,2026-10-18\n9,1,passed,2026-10-19\n10,1,passed,2026-10-20\n10,2,failed,2026-10-21\n" +
		"x,1,passed,2026-10-21\n3,1,passd,2026-10-21\n"
	entries, tables := builderTally(t, buildersCharter(t), map[string]string{ReadsFile: reads.String(), FindingsFile: findings, ChecksFile: checks}, nil, nil, runs...)
	r := newWork(t, entries, opus, 3)
	clean, gate := r.Percentages[CleanFirstBuilds], r.Percentages[GateFirstTry]
	if clean.Count != 6 || clean.Of != 10 || r.CheckUnknown != 2 || gate.Count != 9 || gate.Of != 10 || clean.Span != (Span{From: "2026-10-10"}) {
		t.Errorf("Opus's clean first builds %+v, %d with their check unknown, gate passed first try %+v", clean, r.CheckUnknown, gate)
	}
	b := entry(t, entries, opus).Builder
	if n := b.notes; !slices.Equal(notedOf(n), []noted{noteChecksDisagree}) || n[0].build.pr != 8 || !slices.Equal(n[0].lines, []int{8, 9}) ||
		!slices.Equal(n[0].results, []CheckResult{CheckPassed, CheckFailed}) || len(b.Named) != 1 || len(b.LeftOut) != 0 {
		t.Errorf("the builds noted: %+v, named %q, left out %q", n, b.Named, b.LeftOut)
	}
	if !names(tables.LeftOut, ChecksFile, 13, `"x"`, "no pull request's number") || !names(tables.LeftOut, ChecksFile, 14, `"passd"`, strings.Join(CheckResults, ", ")) || len(tables.LeftOut) != 2 {
		t.Errorf("the checks left out: %q", tables.LeftOut)
	}
	if line := lineOf(printed(entries), CleanFirstBuilds); !holds(line, "6 of 10 (60.0%)", "check unknown on 2 builds", "none left out", "2026-10-10") {
		t.Errorf("Opus's clean first builds, printed %q", line)
	}
}

// A build's unfulfilled findings are its held findings of round 1 of cause
// unfulfilled that count against its Builder, counted only where every
// finding of its round 1 carries a cause: a held one naming it and one of an
// empty missed_by count; one not held, one naming another Builder, one of
// another cause, and a comparison's, settled or held, do not; a comparison's
// row with no cause, settled or of no outcome, leaves no build out; a build
// one of whose round 1 findings has no cause, and one one of whose reads
// lacks outcomes yes, are left out.
func TestUnfulfilledFindingsCountWhereEveryRound1FindingHasACause(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,1,astra,max,2026-10-10,0,0,0,yes,3\n2,1,astra,max,2026-10-11,0,0,0,yes,3\n3,1,astra,max,2026-10-12,0,0,0,,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,cause,missed_by\n" +
		"1,1,a missed ask,medium,astra,max,yes,fixed,2026-10-10,unfulfilled,api\n" +
		"1,1,an old ask,medium-high,astra,max,yes,fixed,2026-10-10,unfulfilled,\n" +
		"1,1,an ask read wrong,high,astra,max,yes,wrong,2026-10-10,unfulfilled,api\n" +
		"1,1,the shadow's missed ask,low,astra,max,yes,held,2026-10-10,unfulfilled,web\n" +
		"1,1,a bug,medium,astra,max,yes,fixed,2026-10-10,builder,api\n" +
		"1,comparison,a comparer's ask,low,gemini-4-neon,xhigh,yes,fixed,2026-10-14,unfulfilled,api\n" +
		"1,comparison,a comparer's own,low,gemini-4-neon,xhigh,yes,backlog,2026-10-14,,api\n" +
		"1,comparison,a review's ask,low,gemini-4-neon,xhigh,yes,held,2026-10-14,unfulfilled,api\n" +
		"1,comparison,a review's own,low,gemini-4-neon,xhigh,yes,,2026-10-14,,api\n" +
		"2,1,a missed ask of 2,medium,astra,max,yes,fixed,2026-10-11,unfulfilled,api\n" +
		"2,1,an uncaused one,low,astra,max,yes,fixed,2026-10-11,,api\n" +
		"3,1,a missed ask of 3,medium,astra,max,yes,fixed,2026-10-12,unfulfilled,api\n"
	entries, _ := builderTally(t, buildersCharter(t), map[string]string{ReadsFile: reads, FindingsFile: findings}, nil, nil,
		run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", nil), run(3, 12, 3, "merged", nil))
	r := newWork(t, entries, opus, 3)
	if r.Unfulfilled != (Counted{2, Span{LeftOut: 2, From: "2026-10-10"}}) || r.Held.LeftOut != 1 {
		t.Errorf("Opus's unfulfilled findings %+v, held findings %+v", r.Unfulfilled, r.Held)
	}
	if line := lineOf(printed(entries), "unfulfilled"); !holds(line, "unfulfilled 2", "2 builds left out as incomplete", "2026-10-10") {
		t.Errorf("Opus's unfulfilled findings, printed %q", line)
	}
}

// A finding with a traced_to, its cause earlier-code, at high or
// medium-high, is one late miss of the Builder of the pull request it is
// traced to, at that pull request's level, in any letter case, run_only or
// not, a comparison's own of a settled outcome among them: two readers' rows
// of one count once; a medium, one of cause builder, one with no day, and a
// comparison's own whose outcome is held or none do not. Each row counts
// from the first traced finding's day.
func TestABuildersLateMissFallsAtTheTracedPullRequestsLevel(t *testing.T) {
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,cause,traced_to,run_only\n" +
		"4,1,an old crash,high,astra,max,yes,fixed,2026-10-20,earlier-code,o/api#1,yes\n" +
		"4,1,an old crash,high,fable-5.1,high,yes,fixed,2026-10-20,earlier-code,o/api#1,yes\n" +
		"4,1,an old leak,medium-high,astra,max,yes,fixed,2026-10-21,earlier-code,O/API#1,\n" +
		"4,1,an old nit,medium,astra,max,yes,fixed,2026-10-21,earlier-code,o/api#1,\n" +
		"4,1,the build's,high,astra,max,yes,fixed,2026-10-21,builder,o/api#1,\n" +
		"4,comparison,a comparer's old one,high,gemini-4-neon,xhigh,yes,held,2026-10-22,earlier-code,o/api#1,\n" +
		"4,comparison,a review's old one,medium-high,gemini-4-neon,xhigh,yes,,2026-10-22,earlier-code,o/api#1,\n" +
		"4,comparison,a comparer's checked old one,high,gemini-4-neon,xhigh,yes,fixed,2026-10-22,earlier-code,o/api#1,\n" +
		"4,1,kit's old one,high,astra,max,yes,fixed,2026-10-21,earlier-code,o/api#3,\n" +
		"4,1,an undated one,high,astra,max,yes,fixed,,earlier-code,o/api#2,\n"
	entries, _ := builderTally(t, buildersCharter(t), map[string]string{FindingsFile: findings}, nil, nil,
		run(1, 10, 1, "merged", func(r *ticket.RunRecord) { r.Level = 4 }), run(2, 11, 2, "merged", nil),
		run(3, 12, 3, "merged", func(r *ticket.RunRecord) { in("o/api", 3, kitEntry)(r); r.Builder = "kit" }), run(4, 13, 4, "merged", nil))
	for _, c := range []struct {
		key   string
		level int
		want  LateMisses
	}{
		{opus, 4, LateMisses{3, Span{From: "2026-10-20"}}},
		{opus, 3, LateMisses{0, Span{From: "2026-10-20"}}},
		{kitEntry, 3, LateMisses{1, Span{From: "2026-10-20"}}},
	} {
		if got := newWork(t, entries, c.key, c.level).LateMisses; got != c.want {
			t.Errorf("%s's late misses at %d: %+v; want %+v", c.key, c.level, got, c.want)
		}
	}
}

// A build a run of which swapped its model, a later run's among them, and a
// build whose first run and pull request hold no level, are left out of its
// Builder's metrics and named for it, apart from the builds it names that
// still count.
func TestASwappedBuildAndOneAtNoLevelAreLeftOutAndNamed(t *testing.T) {
	first := run(2, 11, 2, "", nil)
	entries, _ := builderTally(t, buildersCharter(t), map[string]string{}, nil, nil,
		run(1, 10, 1, "merged", nil), first, run(102, 12, 2, "merged", func(r *ticket.RunRecord) { roundOf(first)(r); r.Swapped = true }),
		run(3, 13, 3, "merged", func(r *ticket.RunRecord) { r.Level, r.PRLevel = 0, 0 }))
	b := entry(t, entries, opus).Builder
	if newWork(t, entries, opus, 3).Builds != 1 || !slices.Equal(notedOf(b.notes), []noted{noteSwappedBuild, noteNoLevel}) || b.notes[0].build.pr != 2 || b.notes[1].build.pr != 3 ||
		len(b.LeftOut) != 2 || len(b.Named) != 0 || len(b.NewWork) != 1 {
		t.Errorf("Opus's builds %+v, noted %+v", b, b.notes)
	}
	if left := printed(entries); !holds(left, b.notes[0].words(), b.notes[1].words()) {
		t.Errorf("the builds left out, printed:\n%s", left)
	}
}

// Each reason the Builders' summary names a build, a shadow try, or a row of
// comparisons.csv for has words of its own that carry its facts, and says
// whether the row is left out or still counts, as its list does.
func TestEachNoteSaysItsFactsAndWhetherItsRowCounts(t *testing.T) {
	work := &build{pr: 7, ticket: "ex-0000007"}
	fix := &build{address: "https://github.com/o/api/pull/8", ticket: "ex-0000008", fix: true}
	try := &shadowRun{id: "0b5c1c9e-6a53-4c5e-9a55-000000000009", ticket: "ex-0000009", left: leftAgain, skewedBy: "ticket_version inputs_digest"}
	row := Comparison{Line: 4, Ticket: "ex-000000a", Builder: "web", Shadow: "a1b2c3d4", Batch: "2026-09-01", Level: 3, Comparer: "gemini-4-neon", Provider: "anthropic", Preferred: "kit"}
	cases := map[noted]struct {
		n      note
		leaves bool
		facts  []string
	}{
		noteSwappedBuild:     {note{build: work}, true, []string{"pull request 7 (ex-0000007)", "swapped its model", "its Builder's rows leave it out", "reads still count"}},
		noteNoLevel:          {note{build: work}, true, []string{"pull request 7", "no level", "left out"}},
		noteMarkedOtherWay:   {note{build: fix, lines: []int{3, 4}}, false, []string{"pull request https://github.com/o/api/pull/8 (ex-0000008)", ReadsFile, "rows 3 and 4", "read_kind first", "a fix", "the records' word counts"}},
		noteChecksDisagree:   {note{build: work, lines: []int{8, 9}, results: []CheckResult{CheckPassed, CheckFailed}}, false, []string{ChecksFile, "rows 8 and 9", "disagree", "passed, failed", "check unknown"}},
		noteNoResult:         {note{try: try}, true, []string{"shadow run 0b5c1c9e-6a53-4c5e-9a55-000000000009 (ex-0000009)", leftAgain.words()}},
		noteSwappedTry:       {note{try: try}, true, []string{"ex-0000009", "swapped its model"}},
		noteSkewedTry:        {note{try: try}, true, []string{"ex-0000009", "skewed by ticket_version inputs_digest"}},
		noteUnknownSkew:      {note{try: try}, false, []string{"ex-0000009", "no ticket version or Inputs' digest", "skew cannot be told", "counts"}},
		noteNoShadowRun:      {note{row: row, runs: 2}, true, []string{ComparisonsFile + " row 4", `shadow "a1b2c3d4"`, "2 of the project's shadow runs", "the shadow of ex-000000a by web", "left out"}},
		noteNoBuilder:        {note{row: row}, true, []string{`builder "web"`, "no Builder of the charter", "no shadow run", "the shadow of ex-000000a by web", "left out"}},
		noteNoEntry:          {note{row: row, text: codexXhigh}, true, []string{codexXhigh, "not in the roster", "the shadow of ex-000000a by web", "left out"}},
		notePreferredNeither: {note{row: row}, true, []string{"a preferred names the lead's Builder", "the shadow's, web", "or both", `"kit" is none of them`, "left out"}},
		noteLonePreference:   {note{row: row}, true, []string{`preferred "kit"`, "no comparer", "its lead's Builder", "left out"}},
		noteNoComparerBeside: {note{row: row}, true, []string{"no comparer beside rows of its shadow", "left out"}},
		noteNoBatch:          {note{row: row}, false, []string{`batch "2026-09-01"`, "not one of builder web's [[shadow_batch]] batches at level 3", "still counts"}},
		noteUnknownComparer:  {note{row: row}, false, []string{`comparer "gemini-4-neon"`, "saasy does not know", "saasy's table of readers", strings.Join(readerNames(), ", "), "still counts"}},
		noteOtherProvider:    {note{row: row, text: "openai"}, false, []string{`provider "anthropic" is not the maker of its comparer's model`, "openai", "still counts"}},
	}
	for why := noteSwappedBuild; why <= noteOtherProvider; why++ {
		c, ok := cases[why]
		if !ok {
			t.Errorf("reason %d has no case", why)
			continue
		}
		c.n.why = why
		if got := c.n.words(); !holds(got, c.facts...) || why.leaves() != c.leaves {
			t.Errorf("reason %d: %q, leaves %v; want %q, leaves %v", why, got, why.leaves(), c.facts, c.leaves)
		}
	}
	if len(cases) != int(noteOtherProvider) {
		t.Errorf("%d cases for %d reasons", len(cases), noteOtherProvider)
	}
	wk := note{why: noteMarkedOtherWay, build: work, lines: []int{2}}
	if got := wk.words(); !holds(got, "row 2", "read_kind fix", "new work") {
		t.Errorf("a build of new work marked a fix: %q", got)
	}
}

// comparisonsHead is comparisons.csv's header, every column the tally reads.
const comparisonsHead = "ticket,pr,level,builder,preferred,shadow,batch,comparer,effort,provider,first,date,notes\n"

// A Builder shadow is the rows of comparisons.csv of one ticket and builder,
// at their level. Its entry is the record's of the one shadow run whose ID its
// shadow begins, Codex's at max here, not its builder's in the charter; where
// its shadow is empty, its builder's in the charter, Codex's at xhigh; and
// where it begins none or several, it is left out and noted, as one of a
// builder the charter lacks is. Its lead is the pull request its pr names. A
// shadow whose one row has no comparer and no preferred counts among the
// shadows and in neither percentage, its shadow and pr empty, left out of
// matched or beaten; one with no comparer preferring its lead's Builder counts
// as 0; one whose comparer makes no call is left out as incomplete. A row is
// noted and still counts where its comparer is a name saasy's table lacks,
// where its provider is not its comparer's maker, and where its batch names no
// batch of its builder at its level; and noted and left out where it prefers
// neither Builder nor both, where, with no comparer, it prefers any but its
// lead's Builder, and where it has no comparer beside rows that have one; a
// shadow whose entry is not in the roster is left out whole, its rows noted
// for nothing else. The report keeps the rows left out and the rows named
// apart, in the text and in JSON.
func TestAShadowIsReadFromComparisonsAndEachRowNamedForWhy(t *testing.T) {
	var runs []*ticket.RunRecord
	for n := 1; n <= 10; n++ {
		runs = append(runs, run(n, 9+n, n, "merged", nil))
	}
	runs = append(runs, shadowOf(201, runs[0], func(r *ticket.RunRecord) {
		r.RunID, r.Builder, r.RunEntry = "a1b2c3d4"+r.RunID[8:], "web", ticket.BuilderEntry("code", "codex", "gpt-6-astra", "max")
	}), shadowOf(202, runs[5], nil), shadowOf(203, runs[6], nil), shadowOf(204, runs[1], func(r *ticket.RunRecord) {
		r.RunID, r.Builder, r.RunEntry = "c0ffee00"+r.RunID[8:], "web", ticket.BuilderEntry("code", "claudecode", "claude-haiku-5-5", "high")
	}))
	comparisons := comparisonsHead +
		"ex-0000001,1,3,web,web,a1b2c3d4,2026-10-01,gemini-4-neon,xhigh,google,lead,2026-10-20,\n" +
		"ex-0000001,1,3,web,api,a1b2c3d4,2026-10-01,gemini-4-neon,xhigh,google,shadow,2026-10-20,\n" +
		"ex-0000002,2,3,web,both,,2026-10-01,astra,max,anthropic,,2026-10-21,\n" +
		"ex-0000003,,3,web,,,2026-10-01,,,,,2026-10-22,never started\n" +
		"ex-0000004,4,3,web,api,,2026-10-01,,,,,2026-10-23,no finished build\n" +
		"ex-0000005,5,3,web,web,ffffffff,2026-10-01,astra,max,openai,,2026-10-24,\n" +
		"ex-0000006,6,3,web,web,0b5c1c9e,2026-10-01,astra,max,openai,,2026-10-24,\n" +
		"ex-0000007,7,3,web,web,,2026-09-01,astra,max,openai,,2026-10-25,\n" +
		"ex-0000008,8,3,web,kit,,2026-10-01,astra,max,openai,,2026-10-26,\n" +
		"ex-0000009,9,3,nobody,web,,2026-10-01,astra,max,openai,,2026-10-27,\n" +
		"ex-000000a,,4,web,web,,2026-10-01,,,,,2026-10-28,\n" +
		"ex-000000b,10,4,web,,,2026-10-01,astra,max,openai,,2026-10-28,\n" +
		"ex-000000c,2,3,web,web,c0ffee00,2026-10-01,gemini-4-neon,xhigh,anthropic,,2026-10-29,\n" +
		"ex-0000001,1,3,web,,a1b2c3d4,2026-10-01,,,,,2026-10-20,a row of no comparer\n"
	entries, tables := builderTally(t, buildersCharter(t), map[string]string{ComparisonsFile: comparisons}, nil, nil, runs...)
	for _, c := range []struct {
		key               string
		level             int
		shadows, compared int
		matched           float64
		of, left          int
	}{
		{codex, 3, 1, 1, 0.5, 1, 0},
		{codexXhigh, 3, 4, 2, 2, 3, 1},
		{codexXhigh, 4, 1, 1, 0, 0, 1},
	} {
		r := shadowRowAt(t, entries, c.key, c.level)
		m := r.Percentages[MatchedOrBeaten]
		if r.Shadows != c.shadows || r.Compared != c.compared || m.Count != c.matched || m.Of != c.of || m.LeftOut != c.left {
			t.Errorf("%s's shadows at %d: %d, %d compared, matched or beaten %+v", c.key, c.level, r.Shadows, r.Compared, m)
		}
	}
	byLine := map[int][]noted{}
	for _, n := range tables.Builders.notes {
		byLine[n.row.Line] = append(byLine[n.row.Line], n.why)
	}
	if want := map[int][]noted{2: {noteUnknownComparer}, 3: {noteUnknownComparer}, 4: {noteOtherProvider}, 7: {noteNoShadowRun}, 8: {noteNoShadowRun}, 9: {noteNoBatch},
		10: {notePreferredNeither}, 11: {noteNoBuilder}, 12: {noteLonePreference}, 14: {noteNoEntry}, 15: {noteNoComparerBeside}}; !reflect.DeepEqual(byLine, want) {
		t.Errorf("the rows noted %v; want %v", byLine, want)
	}
	for _, n := range tables.Builders.notes {
		switch {
		case n.row.Line == 7 && n.runs != 0, n.row.Line == 8 && n.runs != 2, n.row.Line == 4 && n.text != "openai",
			n.row.Line == 14 && n.text != "builder;code;claudecode;claude-haiku-5-5;high":
			t.Errorf("row %d noted with %d runs, %q", n.row.Line, n.runs, n.text)
		}
	}
	rep := tables.Builders
	if len(rep.LeftOut) != 7 || len(rep.Named) != 4 || !names(rep.LeftOut, ComparisonsFile, 15) || !names(rep.Named, ComparisonsFile, 9) || names(rep.LeftOut, ComparisonsFile, 9) {
		t.Errorf("left out %q, named %q", rep.LeftOut, rep.Named)
	}
	var text strings.Builder
	printReport(&text, cli.Palette{}, &Report{Entries: entries, Builders: rep})
	if !holds(lineOf(text.String(), "left out"), rep.LeftOut[0]) || !holds(lineOf(text.String(), "named"), rep.Named[0]) {
		t.Errorf("the lists, printed:\n%s", text.String())
	}
	if raw, err := json.Marshal(rep); err != nil || !holds(string(raw), `"left_out":["`+ComparisonsFile+" row ", `"named":["`+ComparisonsFile+" row 2: ") {
		t.Errorf("the lists in JSON: %s, %v", raw, err)
	}
	if line := lineOf(printed(entries), "shadows        4 shadows"); !holds(line, "4 shadows", "2 of them compared") {
		t.Errorf("Codex's shadows, printed %q", line)
	}
}

// A shadow's paired findings are each build's held findings at each grade on
// its lead's pull request, counted from the rows its comparers found, a
// comparer row's reader and effort and found yes, of round comparison alone,
// by the Builder their missed_by names: a round 1 finding of a comparer's
// that another comparer's row of round comparison of a settled outcome joins
// counts once, for each build that row names; a row of round comparison whose
// outcome is held, or none, counts at its own grade, joining no round 1
// finding of its text; a comparer's round 1 row no comparison row joins,
// naming both Builders, counts for neither; and one of round comparison a
// comparer's row says it did not find, its other row another reader's that
// did, one no comparer's row holds, one of another effort, one of round 2,
// one not held, and one naming none count for neither. The shadow's part of
// the pair's held highs to
// mediums, and its difference from its lead, follow; a shadow whose comparer
// makes no call, and one with no comparer that prefers its lead's Builder,
// are left out of them, the second counted in matched or beaten.
func TestAShadowsPairedFindingsAreItsComparersRowsOnItsLead(t *testing.T) {
	comparisons := comparisonsHead +
		"ex-0000001,1,4,web,both,,2026-10-01,gemini-4-neon,xhigh,google,lead,2026-10-20,\n" +
		"ex-0000001,1,4,web,both,,2026-10-01,gemini-4-neon,xhigh,google,shadow,2026-10-20,\n" +
		"ex-0000001,1,4,web,both,,2026-10-01,astra,max,openai,,2026-10-20,\n" +
		"ex-0000002,2,4,web,,,2026-10-01,gemini-4-neon,xhigh,google,lead,2026-10-21,\n" +
		"ex-0000003,3,4,web,api,,2026-10-01,,,,,2026-10-22,\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,missed_by\n" +
		"1,1,a lock dropped,high,astra,max,yes,fixed,2026-10-10,api\n" +
		"1,comparison,a lock dropped,high,gemini-4-neon,xhigh,yes,fixed,2026-10-20,api;web\n" +
		"1,comparison,a shadow's race,medium-high,gemini-4-neon,xhigh,yes,held,2026-10-20,web\n" +
		"1,comparison,a lead's gap,medium,gemini-4-neon,xhigh,yes,held,2026-10-20,api\n" +
		"1,comparison,a lead's leak,medium-high,gemini-4-neon,xhigh,yes,held,2026-10-20,api\n" +
		"1,1,a first reader's find,medium,fable-5.1,high,yes,fixed,2026-10-10,api\n" +
		"1,comparison,a missed one,medium-high,gemini-4-neon,xhigh,no,fixed,2026-10-20,api\n" +
		"1,comparison,a missed one,medium-high,fable-5.1,high,yes,fixed,2026-10-20,api\n" +
		"1,1,both missed,medium,astra,max,yes,fixed,2026-10-10,api;web\n" +
		"1,2,a round 2 one,high,astra,max,yes,fixed,2026-10-12,web\n" +
		"1,comparison,another effort's,high,gemini-4-neon,high,yes,held,2026-10-20,api\n" +
		"1,comparison,a wrong one,high,gemini-4-neon,xhigh,yes,wrong,2026-10-20,web\n" +
		"1,comparison,a low,low,gemini-4-neon,xhigh,yes,held,2026-10-20,web\n" +
		"1,comparison,no one's,medium,gemini-4-neon,xhigh,yes,held,2026-10-20,none\n" +
		"1,comparison,a first reader's find,high,gemini-4-neon,xhigh,yes,held,2026-10-20,api\n" +
		"1,comparison,a review's unsettled one,low,gemini-4-neon,xhigh,yes,,2026-10-20,api\n" +
		"2,comparison,an incomplete one's,high,gemini-4-neon,xhigh,yes,held,2026-10-21,web\n"
	entries, _ := builderTally(t, buildersCharter(t), map[string]string{FindingsFile: findings, ComparisonsFile: comparisons}, nil, nil,
		run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", nil), run(3, 12, 3, "merged", nil))
	r := shadowRowAt(t, entries, codexXhigh, 4)
	p := r.Paired
	if gradesSaid(p.Lead) != "2 1 1 0 1" || gradesSaid(p.Shadow) != "1 1 0 0 1" || p.Tickets != 1 || fmt.Sprint(p.Differences) != "map[ex-0000001:-2]" || p.Span != (Span{LeftOut: 2, From: "2026-10-20"}) {
		t.Errorf("the paired findings: the lead's %s, the shadow's %s, %+v", gradesSaid(p.Lead), gradesSaid(p.Shadow), p)
	}
	if part := r.Percentages[ShadowPart]; part.Count != 2 || part.Of != 6 || part.PullRequests != 1 || part.Span != (Span{LeftOut: 2, From: "2026-10-20"}) {
		t.Errorf("the shadow's part: %+v", part)
	}
	if m := r.Percentages[MatchedOrBeaten]; m.Count != 1 || m.Of != 2 || m.Span != (Span{LeftOut: 1, From: "2026-10-20"}) {
		t.Errorf("matched or beaten: %+v", m)
	}
	text := printed(entries)
	if !holds(lineOf(text, "paired held"), "the lead's 2 high, 1 medium-high, 1 medium, 0 medium-low, 1 low", "the shadow's 1 high, 1 medium-high, 0 medium, 0 medium-low, 1 low", "over 1 ticket", "2 shadows left out as incomplete") ||
		!holds(lineOf(text, "the shadow's held highs to mediums"), "ex-0000001 -2") || !holds(lineOf(text, ShadowPart), "2 of 6 (33.3%)") {
		t.Errorf("the paired findings, printed:\n%s", text)
	}
}

// A shadow's matched or beaten counts it once: 1 where every comparer row
// names its builder or both, 0 where its one row, with no comparer, prefers its
// lead's Builder, and otherwise the share of its rows naming its builder or
// both, a comparer's two orders two rows: a half for a comparer whose two
// orders split, two thirds for three rows of which two name it. The count
// holds the fraction, printed to two decimal places and kept whole in JSON,
// its range taken as on a whole count's; each provider's calls and the split
// count the rows with a comparer alone.
func TestMatchedOrBeatenCountsASplitAsAShareAndEachOrderAsARow(t *testing.T) {
	comparisons := comparisonsHead +
		"ex-0000001,1,4,web,web,,2026-10-01,gemini-4-neon,xhigh,google,lead,2026-10-20,\n" +
		"ex-0000001,1,4,web,api,,2026-10-01,gemini-4-neon,xhigh,google,shadow,2026-10-20,\n" +
		"ex-0000002,2,4,web,both,,2026-10-01,gemini-4-neon,xhigh,google,lead,2026-10-21,\n" +
		"ex-0000002,2,4,web,both,,2026-10-01,gemini-4-neon,xhigh,google,shadow,2026-10-21,\n" +
		"ex-0000003,3,4,web,web,,2026-10-01,gemini-4-neon,xhigh,google,lead,2026-10-22,\n" +
		"ex-0000003,3,4,web,web,,2026-10-01,gemini-4-neon,xhigh,google,shadow,2026-10-22,\n" +
		"ex-0000003,3,4,web,api,,2026-10-01,astra,xhigh,openai,,2026-10-22,\n" +
		"ex-0000004,4,4,web,api,,2026-10-01,,,,,2026-10-23,\n" +
		"ex-0000005,,4,web,,,2026-10-01,,,,,2026-10-24,\n"
	entries, _ := builderTally(t, buildersCharter(t), map[string]string{ComparisonsFile: comparisons}, nil, nil,
		run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", nil), run(3, 12, 3, "merged", nil), run(4, 13, 4, "merged", nil))
	r := shadowRowAt(t, entries, codexXhigh, 4)
	m := r.Percentages[MatchedOrBeaten]
	if math.Abs(m.Count-(0.5+1+2.0/3+0)) > 1e-9 || m.Of != 4 || m.PullRequests != 4 || r.Shadows != 5 || r.Compared != 3 {
		t.Errorf("matched or beaten %+v, of %d shadows, %d compared", m, r.Shadows, r.Compared)
	}
	if r.Calls["google"] != (Calls{Lead: 1, Shadow: 3, Both: 2, Span: Span{From: "2026-10-20"}}) || r.Calls["openai"] != (Calls{Lead: 1, Span: Span{From: "2026-10-22"}}) || len(r.Calls) != 2 ||
		r.Split.Count != 2 || r.Split.Of != 3 {
		t.Errorf("the calls %+v, the split %+v", r.Calls, r.Split)
	}
	low, high, ok := wilson(m.Count, m.Of)
	if wantLow, wantHigh, _ := wilson(2, 4); !ok || low <= wantLow || high <= wantHigh {
		t.Errorf("matched or beaten's range %.4f to %.4f, not above 2 of 4's %.4f to %.4f", low, high, wantLow, wantHigh)
	}
	if raw, err := json.Marshal(m); err != nil || !strings.Contains(string(raw), `"count":2.16666666666666`) || !strings.Contains(string(raw), `"of":4,`) {
		t.Errorf("matched or beaten in JSON: %s, %v", raw, err)
	}
	text := printed(entries)
	if !holds(lineOf(text, MatchedOrBeaten), "2.17 of 4 (54.2%)") || !holds(lineOf(text, "calls of google"), "1 for the lead's Builder", "3 for the shadow's", "2 both") ||
		!holds(lineOf(text, "calls of openai"), "1 for the lead's Builder", "0 for the shadow's", "0 both") || !holds(lineOf(text, "split"), "2 of 3 (66.7%)", "with a call") {
		t.Errorf("matched or beaten, printed:\n%s", text)
	}
}

// Each Builder metric says its own rows left out and its own first day, in
// the text and in JSON. Of three builds of new work: one written before rounds
// count, holding no count of behaviour lines, and with a read lacking outcomes
// yes; one with a finding of no cause; and one complete. Gate passed first try,
// cost, and minutes count all three from the first's day; fix rounds and
// behaviour lines leave the first out and count from the second's; the held
// findings and clean first builds leave the first out; unfulfilled findings
// leave out the first two and count from the third's; and late misses count
// from the first traced finding's day. Of a Builder's shadows: one compared,
// one compared and dated with no day, one with no comparer that prefers its
// lead's Builder, one whose comparer makes no call, and one never started.
// The compared shadows count the first two and the fourth, from the fourth's
// day, one of no day said apart, and leave out the two no comparer compared;
// matched or beaten counts the first three and leaves out the last two; the
// paired findings count the first two and leave out the rest; the split, and
// each provider's calls, count the calls alone, the rows of no day said
// apart; and a level whose one shadow has no day says it counted it with no
// day. The shadow tries' gate passes, cost, and minutes count both tries, and
// behaviour lines the one with a count.
func TestEachBuilderMetricSaysItsOwnRowsLeftOutAndFirstDay(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,1,astra,max,2026-10-10,0,0,0,,3\n2,1,astra,max,2026-10-12,0,0,0,yes,3\n3,1,astra,max,2026-10-14,0,0,0,yes,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,cause,traced_to,missed_by\n" +
		"2,1,an uncaused one,low,astra,max,yes,fixed,2026-10-12,,,api\n" +
		"3,1,a caused one,low,astra,max,yes,fixed,2026-10-14,builder,,api\n" +
		"3,1,an old crash,high,astra,max,yes,fixed,2026-10-13,earlier-code,o/api#1,none\n"
	comparisons := comparisonsHead +
		"ex-0000001,1,4,web,web,,2026-10-01,gemini-4-neon,xhigh,google,lead,2026-10-20,\n" +
		"ex-0000001,1,4,web,both,,2026-10-01,gemini-4-neon,xhigh,google,shadow,2026-10-20,\n" +
		"ex-0000002,2,4,web,web,,2026-10-01,gemini-4-neon,xhigh,google,lead,,\n" +
		"ex-0000003,3,4,web,api,,2026-10-01,,,,,2026-10-18,its comparison not run\n" +
		"ex-0000004,1,4,web,,,2026-10-01,astra,max,openai,,2026-10-16,\n" +
		"ex-0000005,,4,web,,,2026-10-01,,,,,2026-10-15,never started\n" +
		"ex-0000006,2,5,web,web,,2026-10-01,gemini-4-neon,xhigh,google,lead,,\n"
	first := run(1, 10, 1, "merged", func(r *ticket.RunRecord) { r.Written, r.BehaviourLines = ticket.RoundsVersion-1, nil })
	third := run(3, 14, 3, "merged", nil)
	entries, _ := builderTally(t, buildersCharter(t), map[string]string{ReadsFile: reads, FindingsFile: findings, ComparisonsFile: comparisons}, nil, nil,
		first, run(2, 12, 2, "merged", nil), third,
		shadowOf(101, first, func(r *ticket.RunRecord) { r.BehaviourLines = nil }), shadowOf(103, third, nil))
	r := newWork(t, entries, opus, 3)
	for name, c := range map[string]struct{ got, want Span }{
		GateFirstTry:     {r.Percentages[GateFirstTry].Span, Span{From: "2026-10-10"}},
		CleanFirstBuilds: {r.Percentages[CleanFirstBuilds].Span, Span{LeftOut: 1, From: "2026-10-12"}},
		"held":           {r.Held.Span, Span{LeftOut: 1, From: "2026-10-12"}},
		"unfulfilled":    {r.Unfulfilled.Span, Span{LeftOut: 2, From: "2026-10-14"}},
		"late misses":    {r.LateMisses.Span, Span{From: "2026-10-13"}},
		"fix rounds":     {r.FixRoundsSpan, Span{LeftOut: 1, From: "2026-10-12"}},
		"cost":           {r.CostSpan, Span{From: "2026-10-10"}},
		"minutes":        {r.MinutesSpan, Span{From: "2026-10-10"}},
		"behaviour":      {r.BehaviourSpan, Span{LeftOut: 1, From: "2026-10-12"}},
	} {
		if c.got != c.want {
			t.Errorf("the builds' %s: %+v; want %+v", name, c.got, c.want)
		}
	}
	if r.FixRounds != 0 || r.FixRoundsOver != 2 || r.LateMisses.Count != 1 || r.BehaviourLines != 20 || r.NoBehaviourLines != 1 {
		t.Errorf("the builds: %+v", r)
	}
	s := shadowRowAt(t, entries, codexXhigh, 4)
	for name, c := range map[string]struct{ got, want Span }{
		"compared":       {s.ComparedSpan, Span{LeftOut: 2, From: "2026-10-16", Undated: 1}},
		MatchedOrBeaten:  {s.Percentages[MatchedOrBeaten].Span, Span{LeftOut: 2, From: "2026-10-18", Undated: 1}},
		"paired":         {s.Paired.Span, Span{LeftOut: 3, From: "2026-10-20", Undated: 1}},
		ShadowPart:       {s.Percentages[ShadowPart].Span, Span{LeftOut: 3, From: "2026-10-20", Undated: 1}},
		"split":          {s.Split.Span, Span{LeftOut: 1, From: "2026-10-20", Undated: 1}},
		"google's calls": {s.Calls["google"].Span, Span{From: "2026-10-20", Undated: 1}},
		"openai's calls": {s.Calls["openai"].Span, Span{LeftOut: 1}},
	} {
		if c.got != c.want {
			t.Errorf("the shadows' %s: %+v; want %+v", name, c.got, c.want)
		}
	}
	if m := s.Percentages[MatchedOrBeaten]; m.Count != 2 || m.Of != 3 || s.Paired.Tickets != 2 || s.Split.Count != 1 || s.Split.Of != 2 || s.Shadows != 5 || s.Compared != 3 {
		t.Errorf("the shadows: %+v", s)
	}
	if m := shadowRowAt(t, entries, codexXhigh, 5).Percentages[MatchedOrBeaten]; m.Of != 1 || m.Span != (Span{Undated: 1}) {
		t.Errorf("the shadow of no day: %+v", m)
	}
	tries := entry(t, entries, opus).Builder.Tries
	if len(tries) != 1 || tries[0].Percentages[ShadowGatePasses].Span != (Span{From: "2026-10-10"}) || tries[0].CostSpan != (Span{From: "2026-10-10"}) ||
		tries[0].MinutesSpan != (Span{From: "2026-10-10"}) || tries[0].BehaviourSpan != (Span{LeftOut: 1, From: "2026-10-14"}) {
		t.Errorf("the shadow tries: %+v", tries)
	}
	text := printed(entries)
	work, shadows, five, tried := blockOf(text, "level 3, new work"), blockOf(text, "level 4, shadows"), blockOf(text, "level 5, shadows"), blockOf(text, "level 3, shadow tries")
	for _, c := range []struct {
		block, line string
		facts       []string
	}{
		{work, "fix rounds", []string{"0 over 2 builds", "1 build left out as incomplete", "counted from 2026-10-12"}},
		{work, "cost", []string{"$3.00", "none left out", "counted from 2026-10-10"}},
		{work, "minutes", []string{"90.0", "none left out", "counted from 2026-10-10"}},
		{work, "behaviour lines", []string{"20", "1 build with no count left out", "counted from 2026-10-12"}},
		{work, "unfulfilled", []string{"2 builds left out as incomplete", "counted from 2026-10-14"}},
		{shadows, "shadows ", []string{"5 shadows, 3 of them compared", "2 shadows with no comparer row left out", "counted from 2026-10-16", "1 shadow with no day"}},
		{five, "shadows ", []string{"1 shadow, 1 of them compared", "none left out", "1 shadow counted with no day"}},
		{shadows, MatchedOrBeaten, []string{"2 of 3", "2 shadows left out as incomplete", "counted from 2026-10-18", "1 shadow with no day"}},
		{shadows, "paired held", []string{"3 shadows left out as incomplete", "counted from 2026-10-20", "1 shadow with no day"}},
		{shadows, "calls of google", []string{"none left out", "counted from 2026-10-20", "1 row with no day"}},
		{shadows, "calls of openai", []string{"1 row left out as incomplete", "none counted"}},
		{shadows, "split", []string{"1 shadow left out as incomplete", "counted from 2026-10-20"}},
		{five, MatchedOrBeaten, []string{"1 of 1", "none left out", "1 shadow counted with no day"}},
		{tried, ShadowGatePasses, []string{"2 of 2", "none left out", "counted from 2026-10-10"}},
		{tried, "behaviour lines", []string{"10", "1 shadow try with no count left out", "counted from 2026-10-14"}},
	} {
		if line := lineOf(c.block, c.line); !holds(line, c.facts...) {
			t.Errorf("%q printed %q; want %q", c.line, line, c.facts)
		}
	}
	if raw, err := json.Marshal(s); err != nil || !holds(string(raw), `"left_out":2,"from":"2026-10-18","undated":1`, `"split":{`) {
		t.Errorf("the shadows' JSON: %s, %v", raw, err)
	}
	if raw, err := json.Marshal(r); err != nil || !holds(string(raw), `"fix_rounds_span":{"left_out":1,"from":"2026-10-12"}`, `"cost_span":{"left_out":0,"from":"2026-10-10"}`, `"behaviour_lines_span":{`) {
		t.Errorf("the builds' JSON: %s, %v", raw, err)
	}
}

// A span says its rows left out, its first day, and its rows counted with no
// day, each by its count: none counted, counted from a day, counted from a day
// with rows of no day beside it, and counted with no day alone, never as none
// counted.
func TestASpanSaysItsRowsLeftOutItsFirstDayAndItsRowsOfNoDay(t *testing.T) {
	for _, c := range []struct {
		span  Span
		facts []string
		not   string
	}{
		{Span{}, []string{"none left out", "none counted"}, "day"},
		{Span{LeftOut: 2, From: "2026-10-10"}, []string{"2 shadows left out as incomplete", "counted from 2026-10-10"}, "no day"},
		{Span{From: "2026-10-10", Undated: 1}, []string{"none left out", "counted from 2026-10-10", "1 shadow with no day"}, "none counted"},
		{Span{LeftOut: 1, Undated: 2}, []string{"1 shadow left out as incomplete", "2 shadows counted with no day"}, "none counted"},
	} {
		if got := spanIn(c.span, shadowsSaid); !holds(got, c.facts...) || strings.Contains(got, c.not) {
			t.Errorf("%+v said %q; want %q and not %q", c.span, got, c.facts, c.not)
		}
	}
}

// builderAt is a Builder entry of key at tier, active or not, with rows of
// new work and of shadows holding the percentages given.
func builderAt(key string, tier int, active bool, newWork map[int]map[string]Percentage, shadows map[int]map[string]Percentage) Entry {
	b := &BuilderSummary{}
	for _, level := range slices.Sorted(maps.Keys(newWork)) {
		b.NewWork = append(b.NewWork, BuildRow{Level: level, Percentages: newWork[level]})
	}
	for _, level := range slices.Sorted(maps.Keys(shadows)) {
		b.Shadows = append(b.Shadows, ShadowRow{Level: level, Percentages: shadows[level]})
	}
	return Entry{Key: key, Role: "builder", Tier: tier, Active: active, Builder: b}
}

// The Builders' core percentages are assessed: an assigned Builder's clean
// first builds against the leader of its tier and level among the rows of new
// work, an inactive entry ahead of it and leading none; a shadow's part of its
// paired findings against half, ahead where its range lies wholly below it,
// behind wholly above, close where it holds it, whatever its counts, marked
// early under 10 counted or under 5 paired tickets, each apart, and with no
// standing, marked early, where it counts nothing; and its matched or beaten
// against its leader, a tie going to the larger number of shadows, marked
// early under 10 of them, its standing given all the same. An entry at a tier
// and level where none takes work has no leader there, and a retired one none
// at all.
func TestTheBuildersCorePercentagesAreAssessedAgainstHalfAndTheirLeader(t *testing.T) {
	const (
		a = "builder;code;claudecode;claude-opus-5-5;xhigh"
		b = "builder;code;codex;gpt-6-astra;max"
		c = "builder;code;claudecode;claude-fable-5-1;high"
		d = "builder;code;claudecode;claude-sonnet-5-5;high"
		e = "builder;code;codex;gpt-6-astra;xhigh"
		f = "builder;code;claudecode;claude-haiku-5-5;high"
		g = "builder;code;codex;gpt-6.3-astra;max"
		h = "builder;code;claudecode;claude-opus-5-5;max"
	)
	work := func(clean Percentage) map[int]map[string]Percentage {
		return map[int]map[string]Percentage{3: {CleanFirstBuilds: clean}}
	}
	shadow := func(part, matched Percentage) map[int]map[string]Percentage {
		return map[int]map[string]Percentage{4: {ShadowPart: part, MatchedOrBeaten: matched}}
	}
	entries := []Entry{
		builderAt(a, 4, true, work(pct(15, 20, 20)), shadow(pct(2, 20, 10), pct(6, 12, 12))),
		builderAt(b, 4, true, work(pct(12, 20, 20)), shadow(pct(10, 20, 10), pct(6.5, 13, 13))),
		builderAt(c, 4, true, nil, shadow(pct(18, 20, 10), pct(3, 5, 5))),
		builderAt(d, 4, false, work(pct(20, 20, 20)), nil),
		builderAt(e, 3, false, map[int]map[string]Percentage{2: {CleanFirstBuilds: pct(5, 10, 10)}}, nil),
		builderAt(f, 4, true, nil, shadow(pct(1, 4, 3), pct(1, 2, 2))),
		builderAt(g, 0, true, work(pct(20, 20, 20)), nil),
		builderAt(h, 4, true, nil, map[int]map[string]Percentage{4: {ShadowPart: pct(2, 20, 4)}}),
	}
	leaders, err := assessBuilders(entries, BuilderCorePercentages)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, l := range leaders {
		said = append(said, fmt.Sprintf("%d %d %s %s %v %s %v", l.Tier, l.Level, l.Kind, l.Metric, l.Better, l.Key, l.Early))
	}
	if want := []string{"4 3 assigned clean-first-builds higher " + a + " false", "4 4 shadow matched-or-beaten higher " + b + " false"}; !slices.Equal(said, want) {
		t.Errorf("the leaders:\n%s\nwant:\n%s", strings.Join(said, "\n"), strings.Join(want, "\n"))
	}
	assessed := func(as []Assessment) string {
		var words []string
		for _, x := range as {
			w := x.Assessment.String()
			switch {
			case x.AgainstHalf:
				w = "half " + w
			case x.Leads:
				w = strings.TrimSpace("leads " + w)
			case x.NoLeader != HasLeader:
				w = "no leader, " + x.NoLeader.String()
			}
			if x.Early {
				w += " early"
			}
			words = append(words, x.Metric+" "+w)
		}
		return strings.Join(words, ", ")
	}
	for n, want := range []string{
		"clean-first-builds leads; shadow-part-high-to-medium half ahead, matched-or-beaten close",
		"clean-first-builds close; shadow-part-high-to-medium half close, matched-or-beaten leads",
		"; shadow-part-high-to-medium half behind, matched-or-beaten close early",
		"clean-first-builds ahead; ",
		"clean-first-builds no leader, none-at-its-level; ",
		"; shadow-part-high-to-medium half close early, matched-or-beaten close early",
		"clean-first-builds no leader, retired; ",
		"; shadow-part-high-to-medium half ahead early",
	} {
		var work, shadows []Assessment
		for _, r := range entries[n].Builder.NewWork {
			work = append(work, r.Assessments...)
		}
		for _, r := range entries[n].Builder.Shadows {
			shadows = append(shadows, r.Assessments...)
		}
		if got := assessed(work) + "; " + assessed(shadows); got != want {
			t.Errorf("entry %d: %q; want %q", n, got, want)
		}
	}
	if h := entries[1].Builder.Shadows[0].Assessments[0]; h.Leader != "" || !h.AgainstHalf || h.NoLeader != HasLeader {
		t.Errorf("a shadow's part assessed with a leader: %+v", h)
	}
	for _, c := range []struct {
		name  string
		p     Percentage
		want  Standing
		early bool
	}{
		{"20 counted over 5 tickets", pct(2, 20, 5), Ahead, false},
		{"20 counted over 4 tickets", pct(2, 20, 4), Ahead, true},
		{"9 counted", pct(2, 9, 9), Ahead, true},
		{"9 counted, wholly above half", pct(9, 9, 9), Behind, true},
		{"nothing counted", pct(0, 0, 0), Unassessed, true},
	} {
		if got, marked := againstHalf(c.p); got != c.want || marked != c.early {
			t.Errorf("a shadow's part of %s: %v, marked early %v; want %v, %v", c.name, got, marked, c.want, c.early)
		}
	}
	var text strings.Builder
	printBuilder(&text, cli.Palette{}, func(s string) string { return fmt.Sprintf("%-14s", s) }, entries[2].Builder)
	if !strings.Contains(text.String(), ShadowPart+": "+halfSaid(cli.Palette{}, Behind)+"\n") ||
		!strings.Contains(text.String(), MatchedOrBeaten+": "+standingSaid(cli.Palette{}, Close)+", "+b+markSaid(cli.Palette{}, true)+"\n") {
		t.Errorf("a shadow's part behind half, and its matched or beaten close and early, printed:\n%s", text.String())
	}
	text.Reset()
	printBuilder(&text, cli.Palette{}, func(s string) string { return fmt.Sprintf("%-14s", s) }, entries[7].Builder)
	if !strings.Contains(text.String(), ShadowPart+": "+halfSaid(cli.Palette{}, Ahead)+markSaid(cli.Palette{}, true)+"\n") {
		t.Errorf("a shadow's part ahead of half on 4 tickets, printed:\n%s", text.String())
	}
}

// Each standing says its facts against half: behind and ahead, by where the
// range lies, close holding half, and none where it counts nothing, so has no
// range; none says early, which is a mark beside it.
func TestEachStandingAgainstHalfSaysItsFacts(t *testing.T) {
	for s, facts := range map[Standing][]string{
		Behind: {"behind", "half", "wholly above"}, Ahead: {"ahead", "half", "wholly below"}, Close: {"close", "half", "holding"}, Unassessed: {"not assessed", "half", "counts nothing", "no range"},
	} {
		if got := halfSaid(cli.Palette{}, s); !holds(got, facts...) || strings.Contains(got, "early") {
			t.Errorf("standing %d against half says %q, lacking one of %q", s, got, facts)
		}
	}
}

// --assess takes the Builders' percentages by name: gate-first-try gives a
// row of new work its assessment beside its clean first builds', and
// shadow-gate-passes a row of shadow tries one, which has none otherwise; the
// Builders' summary says them beside its core ones, and the readers' assess
// none of them.
func TestAssessTakesTheBuildersPercentagesByName(t *testing.T) {
	real := run(1, 10, 1, "merged", nil)
	runs := []*ticket.RunRecord{real, shadowOf(101, real, nil)}
	entries, tables := builderTally(t, buildersCharter(t), map[string]string{}, nil, nil, runs...)
	if b := entry(t, entries, opus).Builder; len(b.NewWork[0].Assessments) != 1 || len(b.Tries[0].Assessments) != 0 || !slices.Equal(tables.Builders.Assessed, BuilderCorePercentages) {
		t.Errorf("with no --assess: %+v, %+v, %q", b.NewWork[0].Assessments, b.Tries[0].Assessments, tables.Builders.Assessed)
	}
	entries, tables = builderTally(t, buildersCharter(t), map[string]string{}, nil, []string{ShadowGatePasses, GateFirstTry, GateFirstTry}, runs...)
	b := entry(t, entries, opus).Builder
	var work, tries []string
	for _, a := range b.NewWork[0].Assessments {
		work = append(work, a.Metric)
	}
	for _, a := range b.Tries[0].Assessments {
		tries = append(tries, a.Metric)
	}
	if want := append(slices.Clone(BuilderCorePercentages), GateFirstTry, ShadowGatePasses); !slices.Equal(tables.Builders.Assessed, want) ||
		!slices.Equal(work, []string{CleanFirstBuilds, GateFirstTry}) || !slices.Equal(tries, []string{ShadowGatePasses}) || !slices.Equal(tables.Summary.Assessed, CorePercentages) {
		t.Errorf("--assess of the Builders': %q, new work %q, tries %q, the readers' %q", tables.Builders.Assessed, work, tries, tables.Summary.Assessed)
	}
	var text strings.Builder
	printReport(&text, cli.Palette{}, &Report{Entries: entries, Builders: tables.Builders})
	if line := lineOf(text.String(), "builders "); !holds(line, CleanFirstBuilds, ShadowPart+", against half", MatchedOrBeaten, GateFirstTry+", "+ShadowGatePasses+" by --assess") {
		t.Errorf("the Builders' assessed, printed %q", line)
	}
}

// A missing chief-checks.csv or comparisons.csv reads as empty, and each is
// said on a line of its own after the commits' lines and in the JSON beside
// them, never among the rows left out; one that is no regular file, or
// lacks a column the tally reads, is refused, as the readers' tables are.
func TestAMissingChecksOrComparisonsTableReadsAsEmptyAndIsSaidOnALineOfItsOwn(t *testing.T) {
	tables, err := readTables(studioOf(t, readsHead, "pr,finding,grade\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(tables.Missing) != 2 || !holds(tables.Missing[0], ChecksFile, "not in the studio", "reads as empty", "check unknown") ||
		!holds(tables.Missing[1], ComparisonsFile, "not in the studio", "reads as empty", "no shadow is compared") || len(tables.LeftOut) != 0 || len(tables.Checks)+len(tables.Comparisons) != 0 {
		t.Errorf("the tables missing %q, left out %q", tables.Missing, tables.LeftOut)
	}
	rep := &Report{Project: "p", Studio: "/studio", Missing: tables.Missing, LeftOut: []string{}}
	var text strings.Builder
	printReport(&text, cli.Palette{}, rep)
	lines := strings.Split(text.String(), "\n")
	if len(lines) < 4 || !strings.HasPrefix(lines[1], "studio") || !strings.HasPrefix(lines[2], "missing ") || !strings.HasSuffix(lines[2], tables.Missing[0]) ||
		!strings.HasPrefix(lines[3], "missing ") || !strings.HasSuffix(lines[3], tables.Missing[1]) {
		t.Errorf("the missing tables, printed:\n%s", text.String())
	}
	raw, err := json.Marshal(rep)
	if err != nil || !strings.Contains(string(raw), `"missing":["`+ChecksFile) || !strings.Contains(string(raw), `"left_out":[]`) {
		t.Errorf("the missing tables in JSON: %s, %v", raw, err)
	}
	for _, c := range []struct {
		rel   string
		facts []string
		put   func(t *testing.T, path string)
	}{
		{ChecksFile, []string{"not a regular file"}, func(t *testing.T, path string) {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{ComparisonsFile, []string{"no preferred column", "ticket, pr, level, builder, preferred"}, func(t *testing.T, path string) {
			writeTable(t, path, "ticket,pr,level,builder\nex-0000001,1,3,web\n")
		}},
		{ChecksFile, []string{"no result column"}, func(t *testing.T, path string) { writeTable(t, path, "pr,round\n1,1\n") }},
	} {
		studio := studioOf(t, readsHead, "pr,finding,grade\n")
		path := filepath.Join(studio, filepath.FromSlash(c.rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		c.put(t, path)
		if _, err := readTables(studio); err == nil || !holds(err.Error(), append([]string{c.rel}, c.facts...)...) {
			t.Errorf("%s: %v; want it to say %q", c.rel, err, c.facts)
		}
	}
}

// chief-checks.csv and comparisons.csv are read by their columns' names in any
// order, trimmed, a short row read as far as it goes, each column the tally
// reads kept, first and notes among them: a check's result read once as its
// value; a check whose pr is no positive number or whose result is none of the
// four, and a comparison whose pr is given and no positive number or whose
// level is none of 1 to 5, are left out and named; a comparison with no pr is
// kept. Each row is matched to its pull request as a read is: one that gives
// no repo for a number two repositories share is left out and named, and one
// whose repo matches none is named and kept, a check of no build.
func TestTheChecksAndComparisonsAreReadByNameAndLeftOutWhereNoneOfTheirValues(t *testing.T) {
	checks := " result , repo , pr , round , date \n" +
		" passed , example/api , 1 , 1 , 2026-10-11 \n" +
		"none,,2,1\n" +
		"failed,,1,1,2026-10-12\n" +
		"passed,example/web,1,1,2026-10-12\n" +
		"bogus,example/api,1,1,2026-10-12\n" +
		"passed,,-3,1,2026-10-12\n" +
		"skipped,example/api,1,2,2026-10-13\n"
	comparisons := "notes,builder,preferred,level,pr,ticket,repo,first\n" +
		" a comparer's note ,web,both,4,1,ex-0000001,example/api, shadow \n" +
		",web,,4,,ex-0000002\n" +
		",web,web,6,1,ex-0000003,example/api\n" +
		",web,web,,1,ex-0000004,example/api\n" +
		",web,web,4,x,ex-0000005\n" +
		",web,web,4,1,ex-0000006\n"
	tables, err := readTables(studioWith(t, map[string]string{ReadsFile: readsHead, FindingsFile: "pr,finding,grade\n", ChecksFile: checks, ComparisonsFile: comparisons}))
	if err != nil {
		t.Fatal(err)
	}
	if want := []Check{{Line: 2, PR: 1, Repo: "example/api", Round: "1", Result: CheckPassed, Day: "2026-10-11"}, {Line: 3, PR: 2, Round: "1", Result: CheckNone},
		{Line: 4, PR: 1, Round: "1", Result: CheckFailed, Day: "2026-10-12"}, {Line: 5, PR: 1, Repo: "example/web", Round: "1", Result: CheckPassed, Day: "2026-10-12"},
		{Line: 8, PR: 1, Repo: "example/api", Round: "2", Result: CheckSkipped, Day: "2026-10-13"}}; !slices.Equal(tables.Checks, want) {
		t.Errorf("the checks %+v; want %+v", tables.Checks, want)
	}
	if len(tables.Comparisons) != 3 || tables.Comparisons[1].PR != 0 || tables.Comparisons[0].Level != 4 || tables.Comparisons[0].Repo != "example/api" ||
		tables.Comparisons[0].First != "shadow" || tables.Comparisons[0].Notes != "a comparer's note" || tables.Comparisons[1].First != "" || tables.Comparisons[1].Notes != "" {
		t.Errorf("the comparisons %+v", tables.Comparisons)
	}
	for _, c := range []struct {
		rel   string
		line  int
		facts []string
	}{
		{ChecksFile, 6, []string{`"bogus"`, strings.Join(CheckResults, ", ")}},
		{ChecksFile, 7, []string{`"-3"`, "no pull request's number"}},
		{ComparisonsFile, 4, []string{`level "6"`, "1 to 5"}},
		{ComparisonsFile, 5, []string{`level ""`, "1 to 5"}},
		{ComparisonsFile, 6, []string{`"x"`, "no pull request's number"}},
	} {
		if !names(tables.LeftOut, c.rel, c.line, c.facts...) {
			t.Errorf("%s row %d not named with %q: %q", c.rel, c.line, c.facts, tables.LeftOut)
		}
	}
	for r := CheckPassed; r <= CheckNone; r++ {
		if r.String() != CheckResults[r-1] || checkResults[r.String()] != r || r.clean() != (r == CheckPassed || r == CheckNone) {
			t.Errorf("result %d: %q, clean %v", r, r.String(), r.clean())
		}
	}
	before := len(tables.LeftOut)
	tallied(t, rosterOf(t, map[string]int{opus: 4, codex: 4}), tables,
		run(1, 10, 1, "merged", in("example/api", 1, opus)), run(2, 11, 1, "merged", in("example/app", 1, codex)))
	matched := tables.LeftOut[before:]
	if len(matched) != 3 || !names(matched, ChecksFile, 4, "more than one repository", "counts nowhere") || !names(matched, ChecksFile, 5, `repo "example/web"`, "the check is of no build") ||
		!names(matched, ComparisonsFile, 7, "more than one repository") || len(tables.Checks) != 4 || len(tables.Comparisons) != 2 {
		t.Errorf("matched, named %q; the checks %+v, the comparisons %+v", matched, tables.Checks, tables.Comparisons)
	}
}

// findings.csv's missed_by and likelihood are read by name wherever they
// stand: missed_by's names, joined by ;, each trimmed, none naming no one and
// an empty cell writing none; likelihood as written. A table without them
// reads each as empty.
func TestMissedByAndLikelihoodAreReadWhereTheyStand(t *testing.T) {
	findings := "pr,missed_by,finding,likelihood,grade\n" +
		"1, api ; web ,a lock dropped,common,high\n" +
		"1,none,an old one,rare,medium\n" +
		"1,,a row before the column,,low\n"
	tables := tablesOf(t, readsHead, findings)
	for i, want := range []struct {
		names      []string
		written    bool
		likelihood string
	}{{[]string{"api", "web"}, true, "common"}, {nil, true, "rare"}, {nil, false, ""}} {
		f := tables.Findings[i]
		if !slices.Equal(f.MissedBy, want.names) || f.missedWritten != want.written || f.Likelihood != want.likelihood {
			t.Errorf("finding %d: missed_by %q, written %v, likelihood %q", i, f.MissedBy, f.missedWritten, f.Likelihood)
		}
	}
	if none := tablesOf(t, readsHead, "pr,finding,grade\n1,a lock dropped,high\n"); none.Findings[0].MissedBy != nil || none.Findings[0].missedWritten || none.Findings[0].Likelihood != "" {
		t.Errorf("a table without them: %+v", none.Findings[0])
	}
}

// The command's help says the Builders' summary in its own words: a build,
// its entry and level, the kinds and the records that tell them, the builds
// left out and named, a row's metrics, a write in place of a claim no try, a
// gate return, the retry table's judgement it rests on apart from what most
// often follows it and what the code does instead, each its own fact, and the
// count of them by check, a clean first build, its gate
// excused its returns on the further test tiers alone, the fast tier's among
// those it is not, and its check, missed_by, a comparison's rows by their
// outcome alone, held or none in the paired findings alone and settled joined by
// their text, one with no match charged and printed or not by its outcome, a
// late miss, a shadow and its entry and lead, its rows named and left
// out, the paired findings, matched or beaten and its fraction, the calls and
// the split over the compared shadows with a call, the shadow tries and their
// gate returns, the complete rows and each metric's span, and the Builders'
// core percentages, assessed against half and against a leader whatever
// their counts, marked early on too few, matched or beaten's counted its
// shadows, with the names --assess takes; and no longer a window, a count
// toward a move, a
// "met" line, who wrote a comparison's row, the daemon's next step as part
// of a gate return, or a lost lease among what follows one, which the daemon
// waits out before it lets the lease go. Each group of facts is found in any
// one sentence that holds the whole of it.
func TestTheTallysHelpSaysTheBuildersSummaryAndItsAssessments(t *testing.T) {
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	cmd, _, err := root.Find([]string{"tally"})
	if err != nil {
		t.Fatal(err)
	}
	help := words(cmd.Long)
	if !holds(help, BuilderPercentages...) {
		t.Errorf("the help lacks a Builders' percentage:\n%s", cmd.Long)
	}
	for _, together := range [][]string{
		{"each pull request of a builder as one build", "first run"},
		{"that run's entry owns the build", "level places it", "pr_level"},
		{"above the tier still counts", "own level"},
		{"sinces", "count together"},
		{"open pull request", "passed over"},
		{"left-out list", "swapped its model", "reads still counting for their readers", "no level", "counts in none of its builder's rows"},
		{"any run of it is a fix", "names the ticket it fixes", "import marked it", "new work"},
		{"each kind gets a row of its own"},
		{"named list", "round 1 reads", "read_kind", "fix where the records say new work", "first where they say a fix", "records' kind is the one counted"},
		{"gate-first-try", "retry table", "unfulfilled", "late misses", "fix rounds", "gate returns", "cost", "minutes", "behaviour lines"},
		{"gate-first-try", "a gate return failing it", "nor a write in place of a claim", "started no session", "is a try"},
		{"a gate return is a run", "the daemon started", "retry table judges", "again from its branch", "gate failed it", "checks the builder's work can mend", "on nothing else",
			"pushed its branch to origin", "neither an interrupt nor the run's time limit"},
		{"that judgement", "the run's record", "whole of the count", "whatever followed it"},
		{"most often", "hands the ticket back", "no retry counted", "next run carries on from that branch", "gate's report as its input"},
		{"a shadow's end hands back no ticket"},
		{"a ticket moved since the run failed", "or taken up by another run", "is left where it is"},
		{"once the ticket's round has had all the runs its limit allows", "the next claim writes the ticket blocked", "in place of a next run"},
		{"gate judged again", "counted for the run it continues"},
		{"gate returns adds up its builds' returns", "every round", "on any check", "over how many builds", "splits the total by the check that failed"},
		{"a return that failed test and lint", "once in the total", "once under each", "split can add up to more than the total"},
		{"a build with a failed check", "names no one to mend it", "left out", "says how many", "--assess does not take gate returns"},
		{"gate first pass", "after nothing but gate returns", "on the further test tiers", "its tries", "as gate-first-try takes them", "free of highs and medium-highs",
			"round 1 row of " + ChecksFile, "passed or none", "failed or skipped", "not clean"},
		{"further test tiers", "the checks the gate runs after test", "named test-tier-1, test-tier-2, and on"},
		{"a return on test,", "lint", "the leak scan", "the type check", "an anti-cheat", "boundary-test-tier-1", "makes it not clean"},
		{"no round 1 check row", "two that disagree", "check unknown", "clean or not"},
		{"missed_by", "charter's names", `";"`},
		{"no row fills the column in", "build's own builder"},
		{"none charges no one"},
		{"a row of round comparison", "counts by its outcome alone"},
		{"held or empty", "paired findings", "nowhere else", "merges with no other finding", "even one of the same text", "any builder's own held findings", "unfulfilled findings",
			"clean first builds", "late misses"},
		{"settled", "fixed", "backlog", "dropped", "wrong", "intentional", "a finding of its pull request"},
		{"same text as the first finding of another round", "merges"},
		{"no such match", "out of every clean first build's round 1"},
		{"fixed, backlog, or dropped", "charged to the builders it names", "printed on a line apart from round 1's"},
		{"wrong or intentional", "charged to no one", "printed on no line"},
		{"late misses", "high or medium-high", "earlier-code", "traced_to"},
		{"run_only", "one late miss", "builder of the pull request traced_to names", "that pull request's level", "the day the finding was written"},
		{ComparisonsFile, "by ticket and builder", "builder shadow", "level"},
		{"first eight characters of a run's id", "the one shadow run of the project", "whose id they open", "gives the shadow's entry"},
		{"empty shadow column", "builder's entry in the charter"},
		{"whole shadow goes on the left-out list", "opens none or several shadow runs", "shadow column is empty", "charter has no builder of its builder's name", "entry is not in the roster"},
		{"number of shadows", "takes in a lone row", "no comparer", "no preferred", "even one with no shadow or pr", "neither percentage"},
		{"no comparer", "prefers the lead's builder", "real build was the better"},
		{"still counts but is named", "[[shadow_batch]]", "maker of the comparer's model", "table of readers does not know its comparer"},
		{"a row is left out", "neither builder nor both", "no comparer and prefers any but the lead's builder", "no comparer beside rows of its shadow"},
		{"found yes", "reader and effort", "in round comparison", "never a comparer's round 1 rows", "missed_by"},
		{"shadow-part-high-to-medium is", "the shadow's highs to mediums", "out of the pair's"},
		{"comparer rows naming the shadow's builder or both score 1", "lead's builder score 0", "loss with no comparer", "share of rows"},
		{"both ways round", "two rows"},
		{"fraction", "two decimal places", "whole count"},
		{"provider's calls", "comparer rows with a preferred"},
		{"split counts the compared shadows with at least one call", "disagree"},
		{"row of shadow tries", "level its records give"},
		{"finished", "results by the retry table", "skewed", "ticket version or inputs' digest"},
		{"shadow-gate-passes", "cost and time of every try", "gate returns of every run", "counted on its result's row"},
		{"no result", "swapped its model", "skewed", "left-out list", "a shadow with no result counted", "counts no run's returns"},
		{"every read of its pull request carries outcomes yes", "not a comparison's own"},
		{"unfulfilled findings also want a cause"},
		{"paired findings want a comparer row", "preferred", "lead"},
		{"how many rows it left out", "first day it counts", "no day"},
		{"each kind", "assigned and shadow", "leaders of its own"},
		{"new work", "clean-first-builds", "shadows", "matched-or-beaten", "higher better"},
		{"matched-or-beaten", "tie", "more shadows"},
		{"under 10 counted", "under 5 builds or paired tickets", "matched-or-beaten's counted being its shadows"},
		{"shadow-part-high-to-medium", "lower better", "no leader", "range reaches 50% is close", "ahead below it", "behind above it", "whatever its counts", "marked early as above",
			"no standing where it counts nothing"},
		{"--assess also takes", GateFirstTry, ShadowGatePasses, "higher better except the shadow's part"},
		{"fixes are never assessed", "shadow tries only on shadow-gate-passes"},
	} {
		if sentenceHolding(help, together...) == "" {
			t.Errorf("no sentence of the help holds all of %q", together)
		}
	}
	// A comparison's row counts by its outcome, the help naming no writer of
	// it; and a gate return is the retry table's judgement, not what the
	// daemon did next.
	for _, gone := range []string{"window, from", "A move's count is met", "met for a move", "as a candidate", "Count each Builder", "blind review", "no one checked",
		"checked on the lead's build", "The daemon then hands", "a lost lease"} {
		if strings.Contains(help, gone) || strings.Contains(cmd.Short, gone) {
			t.Errorf("the help still says %q:\n%s", gone, cmd.Long)
		}
	}
}
