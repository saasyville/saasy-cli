package tally

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// summed is the tally of r's entries over an index holding runs, with the
// readers' tables of a studio holding reads and findings, under a charter of
// no Builder and no batch, assessing assess beside the core percentages, and
// what its summary says beside them.
func summed(t *testing.T, r *charter.Roster, reads, findings string, assess []string, runs ...*ticket.RunRecord) ([]Entry, ReadersReport) {
	t.Helper()
	tables := tablesOf(t, reads, findings)
	conn, err := indexOf(t, runs...).Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	entries, err := Tally(t.Context(), conn, "p", &charter.Charter{Roster: r}, tables, assess...)
	if err != nil {
		t.Fatal(err)
	}
	return entries, tables.Summary
}

// levelAt is the row of the entry of key at level.
func levelAt(t *testing.T, entries []Entry, key string, level int) ReaderLevel {
	t.Helper()
	r := entry(t, entries, key).Reader
	if r != nil {
		for _, l := range r.Levels {
			if l.Level == level {
				return l
			}
		}
	}
	t.Fatalf("%s has no row at level %d: %+v", key, level, r)
	return ReaderLevel{}
}

// levelsOf are the levels the entry of key has rows at.
func levelsOf(t *testing.T, entries []Entry, key string) []int {
	t.Helper()
	var levels []int
	for _, l := range entry(t, entries, key).Reader.Levels {
		levels = append(levels, l.Level)
	}
	return levels
}

// recalls says a row's co-reader recall at each grade and on highs to
// mediums, each count/total.
func recalls(r ReaderRow) string {
	var said []string
	for _, metric := range Percentages[:len(Percentages)-1] {
		p := r.Percentages[metric]
		said = append(said, fmt.Sprintf("%v/%d", p.Count, p.Of))
	}
	return strings.Join(said, " ")
}

// uniques says a row's unique finds at each grade, highest first.
func uniques(r ReaderRow) string {
	var said []string
	for _, grade := range Severities {
		said = append(said, fmt.Sprint(r.UniqueFinds.ByGrade[grade]))
	}
	return strings.Join(said, " ")
}

// holds reports whether s holds each of facts.
func holds(s string, facts ...string) bool {
	for _, f := range facts {
		if !strings.Contains(s, f) {
			return false
		}
	}
	return true
}

// names reports whether list names row line of the table file, holding each
// of facts.
func names(list []string, file string, line int, facts ...string) bool {
	at := fmt.Sprintf("%s row %d: ", file, line)
	return slices.ContainsFunc(list, func(s string) bool { return strings.HasPrefix(s, at) && holds(s, facts...) })
}

// lineOf is the first line of text that starts with prefix once its leading
// spaces are trimmed, "" for none.
func lineOf(text, prefix string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimLeft(line, " "); strings.HasPrefix(trimmed, prefix) {
			return trimmed
		}
	}
	return ""
}

// perLevel is a studio's reads and findings of Astra's and Fable's reads of
// pull requests 1, at level 2, read before their since, and 2 and 3, at level
// 4, 3's read by Astra lacking outcomes yes; with the runs of Opus's builds of
// 1 and 2, and none of 3.
func perLevel() (string, string, []*ticket.RunRecord) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,1,astra,max,2026-09-20,0,0,0,yes,2\n" +
		"1,1,fable-5.1,high,2026-09-20,0,0,0,yes,2\n" +
		"2,1,astra,max,2026-10-12,0,0,0,yes,4\n" +
		"2,1,fable-5.1,high,2026-10-12,0,0,0,yes,4\n" +
		"3,1,astra,max,2026-10-13,0,0,0,,4\n" +
		"3,1,fable-5.1,high,2026-10-13,0,0,0,yes,4\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,cause\n" +
		"1,1,a lock dropped,high,astra,max,yes,fixed,2026-09-20,builder\n" +
		"1,1,a lock dropped,high,fable-5.1,high,yes,fixed,2026-09-20,builder\n" +
		"1,1,a race,medium,astra,max,yes,fixed,2026-09-20,builder\n" +
		"1,1,a race,medium,fable-5.1,high,no,fixed,2026-09-20,builder\n" +
		"1,1,a typo,low,astra,max,no,fixed,2026-09-20,builder\n" +
		"1,1,a typo,low,fable-5.1,high,yes,fixed,2026-09-20,builder\n" +
		"1,1,a wrong guess,medium-high,astra,max,yes,wrong,2026-09-20,reader\n" +
		"1,1,a wrong guess,medium-high,fable-5.1,high,no,wrong,2026-09-20,reader\n" +
		"2,1,a leak,high,astra,max,no,backlog,2026-10-12,builder\n" +
		"2,1,a leak,high,fable-5.1,high,yes,backlog,2026-10-12,builder\n" +
		"2,1,a slow loop,medium-low,astra,max,yes,dropped,2026-10-12,builder\n" +
		"2,1,a slow loop,medium-low,fable-5.1,high,yes,dropped,2026-10-12,builder\n" +
		"3,1,a crash,high,astra,max,yes,fixed,2026-10-13,builder\n" +
		"3,1,a crash,high,fable-5.1,high,yes,fixed,2026-10-13,builder\n"
	return reads, findings, []*ticket.RunRecord{run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", nil)}
}

// Each reader entry has one row per level it has reads at, of every read at
// that level, with no window: Astra's and Fable's at levels 2 and 4, a read
// dated before their since counted, and none at 3, which no read is at. Each
// row holds co-reader recall at each grade and on highs to mediums, unique
// finds at each grade, false findings, and late misses, each with how many
// reads it left out as incomplete, a read of a pull request one read of which
// lacks outcomes yes, and the first day it counts, none for a percentage of
// none counted; each percentage printed as its count out of its total and its
// percentage. Each level's findings by outcome and grade are those found at
// it, each at its read's level.
func TestEachReaderHasARowPerLevelOfEveryReadAcrossItsSinces(t *testing.T) {
	reads, findings, runs := perLevel()
	entries, summary := summed(t, roster(t), reads, findings, nil, runs...)
	for _, key := range []string{astra, fable} {
		if levels := levelsOf(t, entries, key); !slices.Equal(levels, []int{2, 4}) {
			t.Errorf("%s's levels %v; want 2 and 4", key, levels)
		}
	}
	for _, c := range []struct {
		key   string
		level int
		found string
	}{
		{astra, 2, "fixed high 1, fixed medium 1, wrong medium-high 1"},
		{astra, 4, "fixed high 1, dropped medium-low 1"},
		{fable, 2, "fixed high 1, fixed low 1"},
		{fable, 4, "fixed high 1, backlog high 1, dropped medium-low 1"},
	} {
		if got := found(levelAt(t, entries, c.key, c.level).Findings); got != c.found {
			t.Errorf("%s's findings by outcome at %d: %q; want %q", c.key, c.level, got, c.found)
		}
	}
	for _, c := range []struct {
		name                    string
		row                     ReaderRow
		reads                   int
		recall, unique, falses  string
		leftOut, falseLeftOut   int
		from                    string
		recallPulls, falsePulls int
	}{
		{"Astra at 2", levelAt(t, entries, astra, 2).Every, 1, "1/1 0/0 0/0 0/0 0/1 1/1", "0 0 1 0 0", "1/3", 0, 0, "2026-09-20", 1, 1},
		{"Astra at 4", levelAt(t, entries, astra, 4).Every, 2, "0/1 0/0 0/0 1/1 0/0 0/1", "0 0 0 0 0", "0/1", 1, 1, "2026-10-12", 1, 1},
		{"Fable at 2", levelAt(t, entries, fable, 2).Every, 1, "1/1 0/0 0/1 0/0 0/0 1/2", "0 0 0 0 1", "0/2", 0, 0, "2026-09-20", 1, 1},
		{"Fable at 4", levelAt(t, entries, fable, 4).Every, 2, "0/0 0/0 0/0 1/1 0/0 0/0", "1 0 0 0 0", "0/2", 1, 1, "2026-10-12", 0, 1},
	} {
		falses := c.row.Percentages[FalseFindings]
		recall := c.row.Percentages[RecallHighToMedium]
		if c.row.Reads != c.reads || recalls(c.row) != c.recall || uniques(c.row) != c.unique || fmt.Sprintf("%v/%d", falses.Count, falses.Of) != c.falses {
			t.Errorf("%s: %d reads, recall %s, unique %s, false findings %v/%d", c.name, c.row.Reads, recalls(c.row), uniques(c.row), falses.Count, falses.Of)
		}
		// Each recall percentage counts from the first read that added to its
		// total, every read here of one day, and from none where none did.
		for _, metric := range Percentages[:len(Percentages)-1] {
			p, from := c.row.Percentages[metric], c.from
			if p.Of == 0 {
				from = ""
			}
			if p.Span != (Span{LeftOut: c.leftOut, From: from}) {
				t.Errorf("%s: %s %+v; want %d left out, from %q", c.name, metric, p, c.leftOut, from)
			}
		}
		if c.row.UniqueFinds.Span != (Span{LeftOut: c.leftOut, From: c.from}) || falses.Span != (Span{LeftOut: c.falseLeftOut, From: c.from}) || recall.PullRequests != c.recallPulls || falses.PullRequests != c.falsePulls {
			t.Errorf("%s: recall %+v, unique finds %+v, false findings %+v", c.name, recall, c.row.UniqueFinds.Span, falses)
		}
		if c.row.LateMisses != (LateMisses{}) {
			t.Errorf("%s: late misses %+v", c.name, c.row.LateMisses)
		}
	}
	text := printed(entries)
	block, _, _ := strings.Cut(text[strings.Index(text, "\n"+astra+"  tier "):], "\n\n")
	level2, level4, _ := strings.Cut(block, "\n  level 4\n")
	if !strings.Contains(level2, "\n  level 2\n  every read     1 read\n") || !strings.Contains(level4, "every read     2 reads\n") || strings.Contains(block, "level 3") {
		t.Errorf("Astra's levels, printed:\n%s", block)
	}
	for _, c := range []struct {
		text, line string
		facts      []string
	}{
		{level2, "recall-high ", []string{"1 of 1 (100.0%)", "none left out", "counted from 2026-09-20"}},
		{level2, "recall-medium-high ", []string{"0 of 0", "none left out", "none counted"}},
		{level2, "recall-medium ", []string{"0 of 0", "none left out", "none counted"}},
		{level2, "recall-medium-low ", []string{"0 of 0", "none left out", "none counted"}},
		{level2, "recall-low ", []string{"0 of 1 (0.0%)", "counted from 2026-09-20"}},
		{level2, "recall-high-to-medium ", []string{"1 of 1 (100.0%)", "counted from 2026-09-20"}},
		{level2, "unique finds ", []string{"0 high, 0 medium-high, 1 medium, 0 medium-low, 0 low", "none left out", "counted from 2026-09-20"}},
		{level2, "false-findings ", []string{"1 of 3 (33.3%)", "none left out", "counted from 2026-09-20"}},
		{level2, "late misses ", []string{"late misses 0", "none left out", "no finding is traced"}},
		{level4, "recall-high ", []string{"0 of 1 (0.0%)", "1 read left out as incomplete", "counted from 2026-10-12"}},
		{level4, "false-findings ", []string{"0 of 1 (0.0%)", "1 read left out as incomplete", "counted from 2026-10-12"}},
	} {
		if line := lineOf(c.text, c.line); !holds(line, c.facts...) {
			t.Errorf("Astra's %q line %q lacks one of %q", c.line, line, c.facts)
		}
	}
	if len(summary.LeftOut) != 0 {
		t.Errorf("the summary left out %q", summary.LeftOut)
	}
}

// Each percentage's first day is the earliest day of a read that added to its
// total, each its own: a complete read of no finding on 2026-10-01, then a
// read that adds to recall-high on 2026-10-05, then one that adds to
// recall-low on 2026-10-09. recall-high and recall-high-to-medium count from
// 2026-10-05, recall-low from 2026-10-09, and recall-medium from none; unique
// finds from 2026-10-01, every complete read counting for them; and false
// findings from 2026-10-05, the read of no finding adding nothing to them.
func TestEachPercentageSaysTheFirstDayOfTheReadsItCounted(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,1,astra,max,2026-10-01,0,0,0,yes,3\n" +
		"1,1,fable-5.1,high,2026-10-01,0,0,0,yes,3\n" +
		"2,1,astra,max,2026-10-05,0,0,0,yes,3\n" +
		"2,1,fable-5.1,high,2026-10-05,0,0,0,yes,3\n" +
		"3,1,astra,max,2026-10-09,0,0,0,yes,3\n" +
		"3,1,fable-5.1,high,2026-10-09,0,0,0,yes,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,cause\n" +
		"2,1,a lock dropped,high,astra,max,yes,fixed,2026-10-05,builder\n" +
		"2,1,a lock dropped,high,fable-5.1,high,yes,fixed,2026-10-05,builder\n" +
		"3,1,a typo,low,astra,max,yes,fixed,2026-10-09,builder\n" +
		"3,1,a typo,low,fable-5.1,high,yes,fixed,2026-10-09,builder\n"
	entries, _ := summed(t, roster(t), reads, findings, nil)
	row := levelAt(t, entries, astra, 3).Every
	for metric, from := range map[string]string{"recall-high": "2026-10-05", RecallHighToMedium: "2026-10-05", "recall-low": "2026-10-09", "recall-medium": "", "recall-medium-high": "", FalseFindings: "2026-10-05"} {
		if got := row.Percentages[metric]; got.From != from || got.LeftOut != 0 {
			t.Errorf("%s: %+v; want from %q", metric, got, from)
		}
	}
	if row.UniqueFinds.Span != (Span{LeftOut: 0, From: "2026-10-01"}) {
		t.Errorf("unique finds %+v", row.UniqueFinds.Span)
	}
	text := printed(entries)
	block := text[strings.Index(text, "\n"+astra+"  tier "):]
	for line, facts := range map[string][]string{
		"recall-high ":   {"1 of 1", "counted from 2026-10-05"},
		"recall-low ":    {"1 of 1", "counted from 2026-10-09"},
		"recall-medium ": {"0 of 0", "none counted"},
	} {
		if got := lineOf(block, line); !holds(got, facts...) {
			t.Errorf("the %q line %q lacks one of %q", line, got, facts)
		}
	}
}

// A read's level is the highest risk_level of 1 to 5 among its pull request's
// rows: two rows of one pull request at 3 and 4 both count at 4; one row
// empty beside one at 3 both count at 3; and a cell of 6, x, 3.0, or 0 is no
// level. A read whose pull request's rows hold none is left out of the
// readers' summary alone, named in its own list and not among the rows the
// tally leaves out, and still a read the reader batches count.
func TestAReadsLevelIsTheHighestRiskLevelAmongItsPullRequestsRows(t *testing.T) {
	reads := "pr,reader,effort,date,held_h,held_mh,held_m,risk_level\n" +
		"1,astra,max,2026-10-11,0,0,0,3\n" +
		"1,fable-5.1,high,2026-10-11,0,0,0,4\n" +
		"2,astra,max,2026-10-12,0,0,0,\n" +
		"2,fable-5.1,high,2026-10-12,0,0,0,3\n" +
		"3,astra,max,2026-10-13,0,0,0,6\n" +
		"3,fable-5.1,high,2026-10-13,0,0,0,x\n" +
		"4,astra,max,2026-10-14,0,0,0,3.0\n" +
		"5,astra,max,2026-10-15,0,0,0,0\n"
	tables := tablesOf(t, reads, "pr,finding,grade\n")
	entries := tallied(t, roster(t), tables)
	for _, key := range []string{astra, fable} {
		if levels := levelsOf(t, entries, key); !slices.Equal(levels, []int{3, 4}) {
			t.Errorf("%s's levels %v; want 3 and 4", key, levels)
		}
		if levelAt(t, entries, key, 3).Every.Reads != 1 || levelAt(t, entries, key, 4).Every.Reads != 1 {
			t.Errorf("%s's reads at 3 and 4: %+v", key, entry(t, entries, key).Reader)
		}
	}
	var want []omission
	for _, line := range []int{6, 7, 8, 9} {
		want = append(want, omission{file: ReadsFile, line: line, why: noLevel})
	}
	if s := tables.Summary; !slices.Equal(s.omitted, want) || len(s.LeftOut) != len(want) || len(tables.LeftOut) != 0 || len(tables.Reads) != 8 {
		t.Errorf("the summary's own list %+v, %q; the tally's %q, %d reads", s.omitted, s.LeftOut, tables.LeftOut, len(tables.Reads))
	}
}

// Co-reader recall at a grade is, of a read's held findings another reader of
// it found, the share its own row says it found, and unique finds what it
// alone found. Three readers of pull request 1's round, each finding a
// different mix: a finding one reader alone found counts in its unique finds
// and in no recall of that reader, and as missed in the recall of each other
// reader of the read; a co-reader's miss never counts against a reader; a
// reader with no row of a finding another found counts it missed; a finding
// of cause known counts in no recall or unique finds; one of round comparison
// in no reader's metric; and a finding's row of a reader with no row of
// reads.csv of that pull request and round is no other reader's. On pull
// request 2, a row with a repo and one without are co-readers; and readers
// whose entry the roster lacks, whose name saasy's table lacks, whose effort
// is session, or whose date is no day, each the one that found a finding,
// are still other readers of the reads beside them.
func TestCoReaderRecallCountsWhatAnotherReaderOfTheReadFound(t *testing.T) {
	reads := "pr,repo,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,,1,astra,max,2026-10-11,0,0,0,yes,3\n" +
		"1,,1,fable-5.1,high,2026-10-11,0,0,0,yes,3\n" +
		"1,,1,opus-5.5,xhigh,2026-10-11,0,0,0,yes,3\n" +
		"2,example/api,1,astra,max,2026-10-12,0,0,0,yes,3\n" +
		"2,,1,fable-5.1,high,2026-10-12,0,0,0,yes,3\n" +
		"2,,1,sonnet-5.5,high,2026-10-12,0,0,0,yes,3\n" +
		"2,,1,gemini-3,high,2026-10-12,0,0,0,yes,3\n" +
		"2,,1,opus-5.5,session,2026-10-12,0,0,0,yes,3\n" +
		"2,,1,opus-5.5,max,soon,0,0,0,yes,3\n"
	findings := "pr,repo,round,finding,grade,reader,effort,found,outcome,date,cause\n" +
		"1,,1,both found,high,astra,max,yes,fixed,2026-10-11,builder\n" +
		"1,,1,both found,high,fable-5.1,high,yes,fixed,2026-10-11,builder\n" +
		"1,,1,both found,high,opus-5.5,xhigh,no,fixed,2026-10-11,builder\n" +
		"1,,1,Astra alone found,high,astra,max,yes,fixed,2026-10-11,builder\n" +
		"1,,1,Astra alone found,high,fable-5.1,high,no,fixed,2026-10-11,builder\n" +
		"1,,1,Opus alone found,medium,astra,max,no,fixed,2026-10-11,builder\n" +
		"1,,1,Opus alone found,medium,fable-5.1,high,no,fixed,2026-10-11,builder\n" +
		"1,,1,Opus alone found,medium,opus-5.5,xhigh,yes,fixed,2026-10-11,builder\n" +
		"1,,1,Astra's medium-high,medium-high,astra,max,yes,fixed,2026-10-11,builder\n" +
		"1,,1,Astra's medium-high,medium-high,fable-5.1,high,no,fixed,2026-10-11,builder\n" +
		"1,,1,Astra's medium-high,medium-high,opus-5.5,xhigh,no,fixed,2026-10-11,builder\n" +
		"1,,1,a known one,high,astra,max,yes,fixed,2026-10-11,known\n" +
		"1,,1,a known one,high,fable-5.1,high,no,fixed,2026-10-11,known\n" +
		"1,,comparison,a comparison's,high,fable-5.1,high,yes,fixed,2026-10-11,builder\n" +
		"1,,1,one a row of no read found,high,astra,max,yes,fixed,2026-10-11,builder\n" +
		"1,,1,one a row of no read found,high,opus-5.5,max,yes,fixed,2026-10-11,builder\n" +
		"2,example/api,1,Sonnet's,high,astra,max,no,fixed,2026-10-12,builder\n" +
		"2,,1,Sonnet's,high,fable-5.1,high,no,fixed,2026-10-12,builder\n" +
		"2,,1,Sonnet's,high,sonnet-5.5,high,yes,fixed,2026-10-12,builder\n" +
		"2,,1,Gemini's,medium,gemini-3,high,yes,fixed,2026-10-12,builder\n" +
		"2,,1,a session's,medium-high,opus-5.5,session,yes,fixed,2026-10-12,builder\n" +
		"2,,1,an undated read's,low,opus-5.5,max,yes,fixed,2026-10-12,builder\n" +
		"2,example/api,1,Fable's,high,astra,max,no,fixed,2026-10-12,builder\n" +
		"2,,1,Fable's,high,fable-5.1,high,yes,fixed,2026-10-12,builder\n"
	entries, _ := summed(t, roster(t), reads, findings, nil, run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", in("example/api", 2, opus)))
	for _, c := range []struct {
		key, recall, unique string
		pulls               int
	}{
		{astra, "1/3 0/1 0/2 0/0 0/1 1/6", "2 1 0 0 0", 2},
		{fable, "1/4 0/2 0/2 0/0 0/1 1/8", "1 0 0 0 0", 2},
		{opusXhigh, "0/3 0/1 0/0 0/0 0/0 0/4", "0 0 1 0 0", 1},
	} {
		row := levelAt(t, entries, c.key, 3).Every
		if recalls(row) != c.recall || uniques(row) != c.unique || row.Percentages["recall-high"].PullRequests != c.pulls {
			t.Errorf("%s: recall %s, unique %s, %+v; want %s, %s", c.key, recalls(row), uniques(row), row.Percentages["recall-high"], c.recall, c.unique)
		}
	}
}

// Unique finds are counted from findings.csv's rows, never from reads.csv's
// unique_hm: Astra's row says 5 and Fable's 0, where the findings give Astra
// one and Fable one.
func TestUniqueFindsAreCountedFromTheFindingsNeverFromUniqueHM(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,unique_hm,outcomes,risk_level\n" +
		"1,1,astra,max,2026-10-11,1,0,0,5,yes,3\n" +
		"1,1,fable-5.1,high,2026-10-11,0,0,1,0,yes,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,cause\n" +
		"1,1,a lock dropped,high,astra,max,yes,fixed,2026-10-11,builder\n" +
		"1,1,a lock dropped,high,fable-5.1,high,no,fixed,2026-10-11,builder\n" +
		"1,1,a slow scan,medium,astra,max,no,fixed,2026-10-11,builder\n" +
		"1,1,a slow scan,medium,fable-5.1,high,yes,fixed,2026-10-11,builder\n"
	entries, _ := summed(t, roster(t), reads, findings, nil, run(1, 10, 1, "merged", nil))
	if got := uniques(levelAt(t, entries, astra, 3).Every); got != "1 0 0 0 0" {
		t.Errorf("Astra's unique finds %s", got)
	}
	if got := uniques(levelAt(t, entries, fable, 3).Every); got != "0 0 1 0 0" {
		t.Errorf("Fable's unique finds %s", got)
	}
}

// False findings are, of a reader's rows whose found is exactly yes, those
// not held whose cause is reader: a wrong one and an intentional one of cause
// reader count; a wrong one of cause architect, a fixed one, a held one of
// cause reader, and a known one, held or not, count toward the total alone; a
// row found no, or found Yes, is no finding of that reader; and a comparer's
// read of round comparison, its rows of round comparison, counts in no
// metric.
func TestFalseFindingsAreTheFoundRowsNotHeldWhoseCauseIsReader(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,1,astra,max,2026-10-11,0,0,0,yes,3\n" +
		"1,comparison,astra,max,2026-10-12,0,0,0,yes,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,cause\n" +
		"1,1,a race that is none,high,astra,max,yes,wrong,2026-10-11,reader\n" +
		"1,1,a design it meant,medium,astra,max,yes,intentional,2026-10-11,reader\n" +
		"1,1,a brief's error,medium,astra,max,yes,wrong,2026-10-11,architect\n" +
		"1,1,a lock dropped,high,astra,max,yes,fixed,2026-10-11,builder\n" +
		"1,1,a held one it caused,medium-low,astra,max,yes,backlog,2026-10-11,reader\n" +
		"1,1,a known gap,low,astra,max,yes,wrong,2026-10-11,known\n" +
		"1,1,one it did not find,low,astra,max,no,wrong,2026-10-11,reader\n" +
		"1,1,one in capitals,low,astra,max,Yes,wrong,2026-10-11,reader\n" +
		"1,comparison,a comparison's false one,high,astra,max,yes,wrong,2026-10-12,reader\n" +
		"1,comparison,a comparison's held one,high,astra,max,yes,fixed,2026-10-12,builder\n"
	entries, _ := summed(t, roster(t), reads, findings, nil, run(1, 10, 1, "merged", nil))
	row := levelAt(t, entries, astra, 3).Every
	if falses := row.Percentages[FalseFindings]; falses.Count != 2 || falses.Of != 6 || falses.PullRequests != 1 || math.Abs(*falses.Percent-100.0/3) > 1e-9 || falses.Span != (Span{LeftOut: 0, From: "2026-10-11"}) {
		t.Errorf("Astra's false findings: %+v", falses)
	}
	if row.Reads != 2 || uniques(row) != "1 0 0 1 0" || recalls(row) != "0/0 0/0 0/0 0/0 0/0 0/0" {
		t.Errorf("Astra's reads %d, unique %s, recall %s", row.Reads, uniques(row), recalls(row))
	}
}

// A finding with a traced_to, its cause earlier-code, at high or medium-high,
// and its run_only not exactly yes, is one late miss of each round 1 reader of
// the pull request it names, matched as a row's repo and pr are, in any
// letter case, at that pull request's level and on the finding's own day, a
// read made before the first traced day among them. Two readers' rows of one
// finding count once; run_only no and run_only Yes count; one at medium, of
// cause builder, run_only yes, with no traced_to, or of round comparison, does
// not; a reader of a later round is no round 1 reader; and a traced_to naming
// no pull request of the project is named in the summary's own list. Each
// row with a read counts its late misses from the first traced finding's day,
// one of none among them.
func TestALateMissFallsOnEachRound1ReaderOfTheTracedPullRequestOnce(t *testing.T) {
	reads := "pr,repo,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,example/api,1,astra,max,2026-10-01,0,0,0,yes,4\n" +
		"1,example/api,1,fable-5.1,high,2026-10-01,0,0,0,yes,4\n" +
		"1,example/api,2,opus-5.5,xhigh,2026-10-02,0,0,0,yes,4\n" +
		"2,example/api,1,astra,max,2026-12-19,0,0,0,yes,3\n" +
		"2,example/api,1,fable-5.1,high,2026-12-19,0,0,0,yes,3\n"
	findings := "pr,repo,round,finding,grade,reader,effort,found,outcome,date,cause,traced_to,run_only\n" +
		"2,example/api,1,a high both found,high,astra,max,yes,fixed,2026-12-18,earlier-code,example/api#1,\n" +
		"2,example/api,1,a high both found,high,fable-5.1,high,yes,fixed,2026-12-18,earlier-code,example/api#1,\n" +
		"2,example/api,1,a medium-high,medium-high,astra,max,yes,fixed,2026-12-20,earlier-code,Example/API#1,no\n" +
		"2,example/api,1,a medium,medium,astra,max,yes,fixed,2026-12-19,earlier-code,example/api#1,\n" +
		"2,example/api,1,the build's,high,astra,max,yes,fixed,2026-12-19,builder,example/api#1,\n" +
		"2,example/api,1,one that ran,high,astra,max,yes,fixed,2026-12-19,earlier-code,example/api#1,yes\n" +
		"2,example/api,1,an untraced one,high,astra,max,yes,fixed,2026-12-19,earlier-code,,\n" +
		"2,example/api,1,another project's,high,astra,max,yes,fixed,2026-12-19,earlier-code,example/web#9,\n" +
		"2,example/api,comparison,a comparison's,high,fable-5.1,high,yes,fixed,2026-12-19,earlier-code,example/api#1,\n" +
		"2,example/api,1,one run in capitals,high,astra,max,yes,fixed,2026-12-19,earlier-code,example/api#1,Yes\n"
	entries, summary := summed(t, roster(t), reads, findings, nil, run(1, 10, 1, "merged", in("example/api", 1, opus)), run(2, 11, 2, "merged", in("example/api", 2, opus)))
	for _, key := range []string{astra, fable} {
		if late := levelAt(t, entries, key, 4).Every.LateMisses; late != (LateMisses{3, Span{LeftOut: 0, From: "2026-12-18"}}) {
			t.Errorf("%s's late misses at 4: %+v", key, late)
		}
		if late := levelAt(t, entries, key, 3).Every.LateMisses; late != (LateMisses{0, Span{LeftOut: 0, From: "2026-12-18"}}) {
			t.Errorf("%s's late misses at 3: %+v", key, late)
		}
	}
	if late := levelAt(t, entries, opusXhigh, 4).Every.LateMisses; late.Count != 0 {
		t.Errorf("a round 2 reader's late misses: %+v", late)
	}
	if want := []omission{{file: FindingsFile, line: 9, why: tracedToNone, text: "example/web#9"}}; !slices.Equal(summary.omitted, want) || summary.TracedFrom != "2026-12-18" {
		t.Errorf("the summary's own list %+v, traced from %q; want %+v", summary.omitted, summary.TracedFrom, want)
	}
	text := printed(entries)
	block, _, _ := strings.Cut(text[strings.Index(text, "\n"+astra+"  tier "):], "\n\n")
	if line := lineOf(block, "late misses 0"); !holds(line, "none left out", "counted from 2026-12-18", "first traced finding's day") {
		t.Errorf("Astra's row of no late miss says %q:\n%s", line, block)
	}
}

// Each metric counts only the rows complete for it, read from the rows, with
// no date in the code: its days here 2027's. A pull request one read of which
// lacks outcomes yes, 1, counts in no metric resting on findings; a read one
// of whose findings lacks a cause counts in no false findings; a high before
// the first day a cause is written, its cause none, counts in recall as any,
// while a known one is left out; and late misses count from the first traced
// finding's day, by the finding's own day. Each metric says how many reads it
// left out and the first day it counts, and the summary the day causes start
// and the day traced findings do.
func TestEachMetricCountsOnlyTheRowsCompleteForIt(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,1,astra,max,2027-03-01,0,0,0,yes,3\n" +
		"1,1,fable-5.1,high,2027-03-01,0,0,0,,3\n" +
		"2,1,astra,max,2027-03-05,0,0,0,yes,3\n" +
		"2,1,fable-5.1,high,2027-03-05,0,0,0,yes,3\n" +
		"3,1,astra,max,2027-02-10,0,0,0,yes,3\n" +
		"3,1,fable-5.1,high,2027-02-10,0,0,0,yes,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,cause,traced_to\n" +
		"1,1,an unmarked high,high,astra,max,no,fixed,2027-03-01,builder,\n" +
		"1,1,an unmarked high,high,fable-5.1,high,yes,fixed,2027-03-01,builder,\n" +
		"2,1,a known high,high,astra,max,no,fixed,2027-03-05,known,\n" +
		"2,1,a known high,high,fable-5.1,high,yes,fixed,2027-03-05,known,\n" +
		"2,1,a caused high,high,astra,max,yes,fixed,2027-03-05,builder,\n" +
		"2,1,a caused high,high,fable-5.1,high,yes,fixed,2027-03-05,,\n" +
		"3,1,a high before causes,high,astra,max,no,fixed,2027-02-10,,\n" +
		"3,1,a high before causes,high,fable-5.1,high,yes,fixed,2027-02-10,,\n" +
		"2,1,an earlier miss,medium-high,astra,max,yes,fixed,2027-03-07,earlier-code,o/api#3\n"
	entries, summary := summed(t, roster(t), reads, findings, nil, run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", nil), run(3, 12, 3, "merged", nil))
	astraRow, fableRow := levelAt(t, entries, astra, 3).Every, levelAt(t, entries, fable, 3).Every
	for _, c := range []struct {
		name      string
		got       Percentage
		count, of int
		leftOut   int
		from      string
	}{
		{"Astra's recall-high", astraRow.Percentages["recall-high"], 1, 2, 1, "2027-02-10"},
		{"Astra's false findings", astraRow.Percentages[FalseFindings], 0, 2, 2, "2027-03-05"},
		{"Fable's recall-high", fableRow.Percentages["recall-high"], 1, 1, 1, "2027-03-05"},
		{"Fable's false findings", fableRow.Percentages[FalseFindings], 0, 0, 3, ""},
	} {
		if c.got.Count != float64(c.count) || c.got.Of != c.of || c.got.Span != (Span{LeftOut: c.leftOut, From: c.from}) {
			t.Errorf("%s: %+v; want %d of %d, %d left out, from %q", c.name, c.got, c.count, c.of, c.leftOut, c.from)
		}
	}
	if uniques(fableRow) != "1 0 0 0 0" || fableRow.UniqueFinds.Span != (Span{LeftOut: 1, From: "2027-02-10"}) {
		t.Errorf("Fable's unique finds %s, %+v", uniques(fableRow), fableRow.UniqueFinds.Span)
	}
	for _, row := range []ReaderRow{astraRow, fableRow} {
		if row.LateMisses != (LateMisses{1, Span{LeftOut: 0, From: "2027-03-07"}}) {
			t.Errorf("the late misses %+v", row.LateMisses)
		}
	}
	if summary.CausesFrom != "2027-03-01" || summary.TracedFrom != "2027-03-07" {
		t.Errorf("causes from %q, traced from %q", summary.CausesFrom, summary.TracedFrom)
	}
	var out strings.Builder
	printReport(&out, cli.Palette{}, &Report{Entries: entries, Readers: summary})
	if causes, traced := lineOf(out.String(), "causes "), lineOf(out.String(), "traced "); !holds(causes, "2027-03-01", "known finding", "counts in recall as any") || !holds(traced, "2027-03-07", "first traced finding's day", "late misses") {
		t.Errorf("the days causes and traced findings start: %q, %q", causes, traced)
	}
	_, none := summed(t, roster(t), reads, "pr,finding,grade\n", nil)
	out.Reset()
	printReport(&out, cli.Palette{}, &Report{Entries: entries, Readers: none})
	if causes, traced := lineOf(out.String(), "causes "), lineOf(out.String(), "traced "); none.CausesFrom != "" || none.TracedFrom != "" || !holds(causes, "none written", "known finding") || !holds(traced, "no finding is traced", "no late miss") {
		t.Errorf("with no cause or traced finding: %+v, %q, %q", none, causes, traced)
	}
}

// A read's and a finding's dates given as RFC 3339 times are read as the
// machine's local day, six hours west of UTC here: a read at 03:00 in UTC on
// 2026-10-12 counts from 2026-10-11 in recall, and a traced finding at 02:00
// in UTC on 2026-12-19 is a late miss counted from 2026-12-18, the first
// traced finding's day, as the day causes start is 2026-10-11.
func TestARowsDayIsTheMachinesLocalDay(t *testing.T) {
	was := time.Local
	time.Local = west
	t.Cleanup(func() { time.Local = was })
	reads := "pr,repo,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,example/api,1,astra,max,2026-10-12T03:00:00Z,0,0,0,yes,4\n" +
		"1,example/api,1,fable-5.1,high,2026-10-12T03:00:00Z,0,0,0,yes,4\n" +
		"2,example/api,1,astra,max,2026-12-19T12:00:00Z,0,0,0,yes,3\n" +
		"2,example/api,1,fable-5.1,high,2026-12-19T12:00:00Z,0,0,0,yes,3\n"
	findings := "pr,repo,round,finding,grade,reader,effort,found,outcome,date,cause,traced_to\n" +
		"1,example/api,1,a high both found,high,astra,max,yes,fixed,2026-10-12T03:00:00Z,builder,\n" +
		"1,example/api,1,a high both found,high,fable-5.1,high,yes,fixed,2026-10-12T03:00:00Z,builder,\n" +
		"2,example/api,1,an earlier miss,high,astra,max,yes,fixed,2026-12-19T02:00:00Z,earlier-code,example/api#1\n"
	entries, summary := summed(t, roster(t), reads, findings, nil, run(1, 10, 1, "merged", in("example/api", 1, opus)), run(2, 11, 2, "merged", in("example/api", 2, opus)))
	row := levelAt(t, entries, astra, 4).Every
	if got := row.Percentages["recall-high"]; got.From != "2026-10-11" || row.UniqueFinds.From != "2026-10-11" {
		t.Errorf("Astra's recall-high %+v, unique finds %+v", got, row.UniqueFinds)
	}
	if row.LateMisses != (LateMisses{1, Span{LeftOut: 0, From: "2026-12-18"}}) || summary.TracedFrom != "2026-12-18" || summary.CausesFrom != "2026-10-11" {
		t.Errorf("Astra's late misses %+v, traced from %q, causes from %q", row.LateMisses, summary.TracedFrom, summary.CausesFrom)
	}
}

// A finding its reader found with an outcome that is in no level's findings
// by outcome and grade is named in the summary's own list for why: its read,
// row 2, at no level; its read, row 3, left out of its reader's counts by the
// table's checks, its date no day; and no row of reads.csv of its pull
// request, round, reader, and effort, of a pull request no read reads, or of
// a round none does.
func TestAFindingInNoLevelsFindingsIsNamedForWhy(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,1,astra,max,2026-10-11,0,0,0,yes,\n" +
		"2,1,astra,max,soon,0,0,0,yes,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date\n" +
		"1,1,a high of no level,high,astra,max,yes,fixed,2026-10-11\n" +
		"2,1,a high of a read left out,high,astra,max,yes,fixed,2026-10-12\n" +
		"3,1,a high of no read,high,astra,max,yes,fixed,2026-10-13\n" +
		"1,2,a high of no round's read,high,astra,max,yes,fixed,2026-10-11\n"
	tables := tablesOf(t, reads, findings)
	tallied(t, roster(t), tables)
	want := []omission{
		{file: ReadsFile, line: 2, why: noLevel},
		{file: FindingsFile, line: 2, why: readNoLevel, other: 2},
		{file: FindingsFile, line: 3, why: readLeftOut, other: 3},
		{file: FindingsFile, line: 4, why: noRead},
		{file: FindingsFile, line: 5, why: noRead},
	}
	if !slices.Equal(tables.Summary.omitted, want) || !names(tables.LeftOut, ReadsFile, 3, `"soon"`, "no day") {
		t.Errorf("the summary's own list %+v, the tally's %q; want %+v", tables.Summary.omitted, tables.LeftOut, want)
	}
}

// A read whose reader's name saasy's table lacks is named as still another
// reader of its read only where it is: not where its pr is no number, nor,
// once the tally matches it, where it gives no repo for a number two
// repositories share; and where its pr is a number of one repository's, or
// its repo is given, it is.
func TestAnUnknownReadersReadIsAnotherReaderOnlyWhereItsPullRequestCanBeTold(t *testing.T) {
	reads := "pr,repo,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"x,,1,gemini-3,high,2026-10-11,0,0,0,yes,3\n" +
		"1,,1,gemini-3,high,2026-10-11,0,0,0,yes,3\n" +
		"2,,1,gemini-3,high,2026-10-12,0,0,0,yes,3\n" +
		"1,example/api,1,gemini-3,high,2026-10-11,0,0,0,yes,3\n"
	tables := tablesOf(t, reads, "pr,finding,grade\n")
	read := []string{unknownRead(2, "gemini-3", false), unknownRead(3, "gemini-3", true), unknownRead(4, "gemini-3", true), unknownRead(5, "gemini-3", true)}
	if !slices.Equal(tables.LeftOut, read) || len(tables.readers) != 3 {
		t.Errorf("read alone, left out:\n%s\nother readers %+v", strings.Join(tables.LeftOut, "\n"), tables.readers)
	}
	tallied(t, roster(t), tables,
		run(1, 10, 1, "merged", in("example/api", 1, opus)), run(2, 11, 1, "merged", in("example/app", 1, codex)), run(3, 12, 2, "merged", in("example/api", 2, opus)))
	read[1] = unknownRead(3, "gemini-3", false)
	if !slices.Equal(tables.LeftOut[:4], read) || !names(tables.LeftOut, ReadsFile, 3, "more than one repository", "counts nowhere") || len(tables.readers) != 2 {
		t.Errorf("matched, left out:\n%s\nother readers %+v", strings.Join(tables.LeftOut, "\n"), tables.readers)
	}
}

// The words of a read whose reader's name saasy's table lacks carry its row,
// the name, the names the table holds, and how one is added, and say it is
// still another reader of its read where it is and never where it is not.
func TestAnUnknownReadersReadSaysItsFacts(t *testing.T) {
	for _, another := range []bool{true, false} {
		said := unknownRead(7, "gemini-3", another)
		if !strings.HasPrefix(said, ReadsFile+" row 7: ") || !holds(said, `"gemini-3"`, "not a name the tally knows", "astra, astra-6.3, fable-5.1, opus-5.5, opus-5.6, sonnet-5.5", "added to", "no entry counts the read") {
			t.Errorf("%v: %q", another, said)
		}
		if strings.Contains(said, "still another reader") != another {
			t.Errorf("another %v: %q", another, said)
		}
	}
}

// Beside a reader's row of every read, with no assessment, the same metrics
// over its reads of its own family's builds and of other families': Fable's,
// a Claude reader, of Opus's build its own and of Codex's another's, and
// Astra's, a Codex reader, the other way about; a read whose pull request has
// no build in the records, and one whose build's model has no maker in saasy's
// list, in the row of every read and in neither family's, said.
func TestTheFamilyRowsSplitAReadersReadsByItsBuildsMaker(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,1,fable-5.1,high,2026-10-11,0,0,0,yes,3\n" +
		"1,1,astra,max,2026-10-11,0,0,0,yes,3\n" +
		"2,1,fable-5.1,high,2026-10-12,0,0,0,yes,3\n" +
		"2,1,astra,max,2026-10-12,0,0,0,yes,3\n" +
		"3,1,fable-5.1,high,2026-10-13,0,0,0,yes,3\n" +
		"4,1,fable-5.1,high,2026-10-14,0,0,0,yes,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,cause\n" +
		"1,1,a high both found,high,fable-5.1,high,yes,fixed,2026-10-11,builder\n" +
		"1,1,a high both found,high,astra,max,yes,fixed,2026-10-11,builder\n" +
		"2,1,a high Astra found,high,fable-5.1,high,no,fixed,2026-10-12,builder\n" +
		"2,1,a high Astra found,high,astra,max,yes,fixed,2026-10-12,builder\n"
	unlisted := func(r *ticket.RunRecord) {
		r.RunEntry = ticket.BuilderEntry("code", "claudecode", "claude-unlisted-9", "xhigh")
	}
	entries, _ := summed(t, roster(t), reads, findings, nil, run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", in("o/api", 2, codex)), run(4, 13, 4, "merged", unlisted))
	f, a := levelAt(t, entries, fable, 3), levelAt(t, entries, astra, 3)
	if f.Every.Reads != 4 || f.Own.Reads != 1 || f.Other.Reads != 1 || f.NoBuild != 1 || f.NoMaker != 1 ||
		recalls(f.Every) != "1/2 0/0 0/0 0/0 0/0 1/2" || recalls(f.Own) != "1/1 0/0 0/0 0/0 0/0 1/1" || recalls(f.Other) != "0/1 0/0 0/0 0/0 0/0 0/1" {
		t.Errorf("Fable's rows: every %s, own %s, other %s, %+v", recalls(f.Every), recalls(f.Own), recalls(f.Other), f)
	}
	if a.Every.Reads != 2 || a.Own.Reads != 1 || a.Other.Reads != 1 || a.NoBuild != 0 || a.NoMaker != 0 || uniques(a.Own) != "1 0 0 0 0" || recalls(a.Other) != "1/1 0/0 0/0 0/0 0/0 1/1" {
		t.Errorf("Astra's rows: own %s, other %s, %+v", uniques(a.Own), recalls(a.Other), a)
	}
	text := printed(entries)
	block, _, _ := strings.Cut(text[strings.Index(text, "\n"+fable+"  tier "):], "\n\n")
	if line := lineOf(block, "neither "); !holds(line, "1 read "+noBuild.words(), "1 read "+noMaker.words()) || lineOf(block, ownFamily.words()+" ") == "" || lineOf(block, otherFamilies.words()+" ") == "" {
		t.Errorf("Fable's family rows and the reads in neither, printed:\n%s", block)
	}
	raw, err := json.Marshal(f)
	if err != nil || strings.Count(string(raw), `"assessment"`) != len(CorePercentages) || !strings.Contains(string(raw), `"own_family":{"reads":1,`) || !strings.Contains(string(raw), `"no_build":1,"no_maker":1`) {
		t.Errorf("Fable's level in JSON, assessed once a core percentage: %s, %v", raw, err)
	}
}

// Wilson's 90% range, z = 1.645, against values worked by hand: 5 of 10,
// 0 of 10, 10 of 10, and 15 of 20; 0 of 0 has none.
func TestWilsonsRangeMatchesValuesWorkedByHand(t *testing.T) {
	for _, c := range []struct {
		k, n      int
		low, high float64
	}{
		{5, 10, 0.2692557, 0.7307443},
		{0, 10, 0, 0.2129716},
		{10, 10, 0.7870284, 1},
		{15, 20, 0.5677805, 0.8726313},
	} {
		low, high, ok := wilson(float64(c.k), c.n)
		if !ok || math.Abs(low-c.low) > 1e-6 || math.Abs(high-c.high) > 1e-6 {
			t.Errorf("%d of %d: %.7f to %.7f, %v; want %.7f to %.7f", c.k, c.n, low, high, ok, c.low, c.high)
		}
	}
	if _, _, ok := wilson(0, 0); ok {
		t.Errorf("0 of 0 has a range")
	}
}

// Two ranges overlap where each one's low end is at or below the other's high
// end, so two whose ends touch overlap, in either order, and two a little
// apart do not. Wilson's ranges of 174 of 800 and 4,017 of 16,200 meet at
// 8/33 in exact arithmetic, the first's high end the second's low, and
// overlap however their ends round, in either order; those of 174 of 800 and
// 4,018 of 16,200, their ends more than 1e-6 apart, do not.
func TestTwoRangesThatTouchOverlap(t *testing.T) {
	for _, c := range []struct {
		name                     string
		aLow, aHigh, bLow, bHigh float64
		want                     bool
	}{
		{"touching", 0.2, 0.5, 0.5, 0.8, true},
		{"touching, the other first", 0.5, 0.8, 0.2, 0.5, true},
		{"one inside the other", 0.1, 0.9, 0.4, 0.6, true},
		{"apart", 0.2, 0.49, 0.5, 0.8, false},
		{"apart, the other first", 0.5, 0.8, 0.2, 0.49, false},
	} {
		if got := overlap(c.aLow, c.aHigh, c.bLow, c.bHigh); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	rangeOf := func(k, n int) (float64, float64) {
		t.Helper()
		low, high, ok := wilson(float64(k), n)
		if !ok {
			t.Fatalf("%d of %d has no range", k, n)
		}
		return low, high
	}
	for _, c := range []struct {
		name        string
		lower       [2]int
		upper       [2]int
		touch, want bool
	}{
		{"174 of 800 and 4,017 of 16,200, meeting at 8/33", [2]int{174, 800}, [2]int{4017, 16200}, true, true},
		{"174 of 800 and 4,018 of 16,200, apart", [2]int{174, 800}, [2]int{4018, 16200}, false, false},
	} {
		aLow, aHigh := rangeOf(c.lower[0], c.lower[1])
		bLow, bHigh := rangeOf(c.upper[0], c.upper[1])
		// The ends are where the case says: within rounding of 8/33 both,
		// or more than 1e-6 apart.
		if gap := bLow - aHigh; c.touch && (math.Abs(aHigh-8.0/33) > 1e-12 || math.Abs(bLow-8.0/33) > 1e-12) || !c.touch && gap <= 1e-6 {
			t.Errorf("%s: the ends %.17g and %.17g, %.3g apart", c.name, aHigh, bLow, gap)
		}
		if overlap(aLow, aHigh, bLow, bHigh) != c.want || overlap(bLow, bHigh, aLow, aHigh) != c.want {
			t.Errorf("%s: %.17g to %.17g against %.17g to %.17g overlap %v, the other first %v; want %v",
				c.name, aLow, aHigh, bLow, bHigh, overlap(aLow, aHigh, bLow, bHigh), overlap(bLow, bHigh, aLow, aHigh), c.want)
		}
	}
}

// pct is a percentage of k out of n over pulls pull requests.
func pct(k float64, n, pulls int) Percentage { return Percentage{Count: k, Of: n, PullRequests: pulls} }

// A percentage is early under 10 counted or under 5 pull requests, the bounds
// as written: 10 counted over 5 pull requests is not, 9 counted is, 4 pull
// requests are, and 0 counted is. An assessment is behind or ahead, by the
// percentage's direction, where the two ranges do not overlap, and close where
// they do, whatever the counts: where either side is early it keeps its
// standing and is marked early, under 10 counted, under 5 pull requests, or
// the leader's side so; and where either side counts nothing it has no range,
// so no standing, and is marked early.
func TestAnAssessmentHasItsStandingWhateverItsCountsAndIsMarkedEarlyOnTooFew(t *testing.T) {
	if EarlyCounted != 10 || EarlyPulls != 5 {
		t.Errorf("early under %d counted and %d pull requests", EarlyCounted, EarlyPulls)
	}
	for _, c := range []struct {
		p     Percentage
		early bool
	}{
		{pct(10, 10, 5), false}, {pct(0, 10, 5), false}, {pct(9, 9, 5), true}, {pct(10, 10, 4), true}, {pct(0, 0, 0), true},
	} {
		if early(c.p) != c.early {
			t.Errorf("%+v early %v; want %v", c.p, early(c.p), c.early)
		}
	}
	for _, c := range []struct {
		name        string
		better      Direction
		own, leader Percentage
		want        Standing
		early       bool
	}{
		{"behind", Higher, pct(2, 20, 5), pct(18, 20, 5), Behind, false},
		{"ahead", Higher, pct(18, 20, 5), pct(2, 20, 5), Ahead, false},
		{"close", Higher, pct(10, 20, 5), pct(12, 20, 5), Close, false},
		{"its ranges a little apart", Higher, pct(15, 20, 5), pct(20, 20, 5), Behind, false},
		{"behind, under 10 counted", Higher, pct(0, 9, 5), pct(18, 20, 5), Behind, true},
		{"behind, under 5 pull requests", Higher, pct(0, 20, 4), pct(18, 20, 5), Behind, true},
		{"behind, its leader's side under 10 counted", Higher, pct(0, 20, 5), pct(9, 9, 5), Behind, true},
		{"ahead, under 10 counted", Higher, pct(9, 9, 5), pct(0, 20, 5), Ahead, true},
		{"close, under 10 counted on both sides", Higher, pct(2, 9, 5), pct(3, 9, 5), Close, true},
		{"no standing, 0 counted", Higher, pct(0, 0, 0), pct(18, 20, 5), Unassessed, true},
		{"no standing, its leader's side 0 counted", Higher, pct(18, 20, 5), pct(0, 0, 0), Unassessed, true},
		{"false findings, lower better, behind", Lower, pct(18, 20, 5), pct(2, 20, 5), Behind, false},
		{"false findings, lower better, ahead", Lower, pct(2, 20, 5), pct(18, 20, 5), Ahead, false},
		{"false findings, lower better, behind under 10 counted", Lower, pct(9, 9, 5), pct(0, 20, 5), Behind, true},
	} {
		if got, marked := assessAgainst(c.better, c.own, c.leader); got != c.want || marked != c.early {
			t.Errorf("%s: %v, marked early %v; want %v, %v", c.name, got, marked, c.want, c.early)
		}
	}
}

// at is a reader entry of key at tier, active or not, with one row at level
// holding each percentage given.
func at(key string, tier int, active bool, level int, percentages map[string]Percentage) Entry {
	return Entry{Key: key, Role: "inspector", Tier: tier, Active: active,
		Reader: &ReaderSummary{Levels: []ReaderLevel{{Level: level, Every: ReaderRow{Percentages: percentages}}}}}
}

// The leader of each tier, level, and percentage is the best by its
// direction among the entries that take work and are not early. At tier 4,
// level 3, on co-reader recall on highs to mediums, the one at 15 of 20
// leads, an early one at 19 of 20 and an inactive one at 20 of 20 left out of
// the pick, the inactive one ahead of it and assessed still, the early one
// close to it and marked early, and the one at 12 of 20 close; on false
// findings, lower better, the one at 2 of 20 leads. At tier 3, level 2, a tie
// of percentages goes to the larger count, 10 of 20 before 5 of 10, and a tie
// of counts to the key's order, in either order of the entries. At tier 2,
// level 1, where every entry is early, the best is named and marked early, its
// own row marked early, and every assessment against it keeps its standing,
// marked early. A retired entry, at tier 0, leads none and is assessed against
// no leader for being retired; an inactive one alone at its tier and level has
// no leader, as none of its tier that takes work reads there; neither is
// marked early.
func TestTheLeaderIsTheBestEntryThatTakesWorkAndIsNotEarly(t *testing.T) {
	const (
		a = "inspector;review;claudecode;claude-fable-5-1;high"
		b = "inspector;review;claudecode;claude-haiku-5-5;high"
		c = "inspector;review;claudecode;claude-opus-5-5;high"
		d = "inspector;review;claudecode;claude-opus-5-5;max"
		e = "inspector;review;claudecode;claude-sonnet-5-5;high"
		f = "inspector;review;codex;gpt-6-astra;max"
		g = "inspector;review;codex;gpt-6.3-astra;max"
		h = "inspector;review;claudecode;claude-opus-5-5;xhigh"
		i = "inspector;review;codex;gpt-6-astra;high"
		j = "inspector;review;codex;gpt-6.1-sol;max"
		k = "inspector;review;codex;gpt-6-luna;max"
	)
	both := func(recall, falses Percentage) map[string]Percentage {
		return map[string]Percentage{RecallHighToMedium: recall, FalseFindings: falses}
	}
	entriesOf := func() []Entry {
		return []Entry{
			at(a, 4, true, 3, both(pct(15, 20, 6), pct(5, 20, 6))),
			at(b, 4, true, 3, both(pct(12, 20, 6), pct(2, 20, 6))),
			at(c, 4, true, 3, both(pct(19, 20, 3), pct(0, 20, 3))),
			at(d, 4, false, 3, both(pct(20, 20, 6), pct(0, 20, 6))),
			at(e, 3, true, 2, both(pct(5, 10, 5), pct(10, 20, 5))),
			at(f, 3, true, 2, both(pct(10, 20, 5), pct(5, 10, 5))),
			at(g, 3, true, 2, both(pct(10, 20, 5), pct(5, 10, 5))),
			at(h, 2, true, 1, both(pct(3, 4, 1), pct(1, 2, 1))),
			at(i, 2, true, 1, both(pct(1, 2, 1), pct(0, 4, 1))),
			at(j, 0, true, 3, both(pct(20, 20, 9), pct(0, 20, 9))),
			at(k, 1, false, 5, both(pct(20, 20, 9), pct(0, 20, 9))),
		}
	}
	entries := entriesOf()
	leaders, err := assessAll(entries, CorePercentages)
	if err != nil {
		t.Fatal(err)
	}
	said := func(leaders []Leader) []string {
		var said []string
		for _, l := range leaders {
			said = append(said, fmt.Sprintf("%d %d %s %v %s %v", l.Tier, l.Level, l.Metric, l.Better, l.Key, l.Early))
		}
		return said
	}
	want := []string{
		"2 1 recall-high-to-medium higher " + h + " true",
		"2 1 false-findings lower " + i + " true",
		"3 2 recall-high-to-medium higher " + f + " false",
		"3 2 false-findings lower " + e + " false",
		"4 3 recall-high-to-medium higher " + a + " false",
		"4 3 false-findings lower " + b + " false",
	}
	if !slices.Equal(said(leaders), want) {
		t.Errorf("the leaders:\n%s\nwant:\n%s", strings.Join(said(leaders), "\n"), strings.Join(want, "\n"))
	}
	reversed := entriesOf()
	slices.Reverse(reversed)
	if back, err := assessAll(reversed, CorePercentages); err != nil || !slices.Equal(said(back), want) {
		t.Errorf("the leaders of the entries in the other order, %v:\n%s", err, strings.Join(said(back), "\n"))
	}
	assessed := func(n int) string {
		var words []string
		for _, as := range entries[n].Reader.Levels[0].Assessments {
			w := as.Assessment.String()
			switch {
			case as.Leads:
				w = strings.TrimSpace("leads " + as.Assessment.String())
			case as.NoLeader != HasLeader:
				w = "no leader, " + as.NoLeader.String()
			}
			if as.Early {
				w += " early"
			}
			words = append(words, as.Metric+" "+w)
		}
		return strings.Join(words, ", ")
	}
	for n, want := range []string{
		"recall-high-to-medium leads, false-findings close",
		"recall-high-to-medium close, false-findings leads",
		"recall-high-to-medium close early, false-findings close early",
		"recall-high-to-medium ahead, false-findings close",
		"recall-high-to-medium close, false-findings leads",
		"recall-high-to-medium leads, false-findings close",
		"recall-high-to-medium close, false-findings close",
		"recall-high-to-medium leads early, false-findings close early",
		"recall-high-to-medium close early, false-findings leads early",
		"recall-high-to-medium no leader, retired, false-findings no leader, retired",
		"recall-high-to-medium no leader, none-at-its-level, false-findings no leader, none-at-its-level",
	} {
		if got := assessed(n); got != want {
			t.Errorf("entry %d: %q; want %q", n, got, want)
		}
	}
	if l := entries[3].Reader.Levels[0].Assessments[0]; l.Leader != a {
		t.Errorf("the inactive entry's leader %q", l.Leader)
	}
	for _, n := range []int{9, 10} {
		if l := entries[n].Reader.Levels[0].Assessments[0]; l.Leader != "" || l.Assessment != Unassessed || l.Early {
			t.Errorf("entry %d, of no leader: %+v", n, l)
		}
	}
	// The leader's own row has no standing, marked or not.
	for _, n := range []int{0, 7} {
		if l := entries[n].Reader.Levels[0].Assessments[0]; !l.Leads || l.Assessment != Unassessed {
			t.Errorf("entry %d, the leader: %+v", n, l)
		}
	}
}

// rosterEntry is a roster entry of key at tier, active or not.
type rosterEntry struct {
	key    string
	tier   int
	active bool
}

// rosterWith is a roster of entries, each since 2026-10-01.
func rosterWith(t *testing.T, entries ...rosterEntry) *charter.Roster {
	t.Helper()
	var text strings.Builder
	for _, e := range entries {
		f := strings.Split(e.key, ";")
		fmt.Fprintf(&text, "[[entry]]\nrole = %q\nkind = %q\nharness = %q\nmodel = %q\neffort = %q\ntier = %d\nsince = 2026-10-01\nreason = \"a test's\"\nactive = %v\nby = \"saasy\"\n\n", f[0], f[1], f[2], f[3], f[4], e.tier, e.active)
	}
	r, _, err := charter.ParseRoster([]byte(text.String()), time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A roster's inactive reader entry and its retired one, through the tally,
// each print their rows, their headers saying they take no work, and neither
// leads: Astra, the one active at tier 4, leads its tier at level 3 at 10 of
// 15 though Fable, inactive at tier 4 and at 15 of 15, is ahead of it and
// assessed against it still; Opus at max, retired, is assessed against no
// leader for being retired. The roster's inactive Builder entry and its
// retired one say the same in their headers, as their rows are assessed too.
func TestAnInactiveAndARetiredEntryPrintTheirRowsAndNeverLead(t *testing.T) {
	r := rosterWith(t, rosterEntry{astra, 4, true}, rosterEntry{fable, 4, false}, rosterEntry{opusMax, 0, true}, rosterEntry{opus, 4, false}, rosterEntry{codex, 0, true})
	var reads, findings strings.Builder
	reads.WriteString("pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n")
	findings.WriteString("pr,round,finding,grade,reader,effort,found,outcome,date,cause\n")
	for pr := 1; pr <= 5; pr++ {
		day := fmt.Sprintf("2026-10-%02d", 10+pr)
		for _, reader := range []string{"astra,max", "fable-5.1,high", "opus-5.5,max"} {
			fmt.Fprintf(&reads, "%d,1,%s,%s,0,0,0,yes,3\n", pr, reader, day)
			for _, f := range []string{"a lock dropped", "a race"} {
				fmt.Fprintf(&findings, "%d,1,%s,high,%s,yes,fixed,%s,builder\n", pr, f, reader, day)
			}
			leak := "yes"
			if reader == "astra,max" {
				leak = "no"
			}
			fmt.Fprintf(&findings, "%d,1,a leak,high,%s,%s,fixed,%s,builder\n", pr, reader, leak, day)
		}
	}
	entries, summary := summed(t, r, reads.String(), findings.String(), nil)
	for _, c := range []struct {
		key  string
		high string
	}{{astra, "10/15"}, {fable, "15/15"}, {opusMax, "15/15"}} {
		p := levelAt(t, entries, c.key, 3).Every.Percentages[RecallHighToMedium]
		if fmt.Sprintf("%v/%d", p.Count, p.Of) != c.high || p.PullRequests != 5 {
			t.Errorf("%s's co-reader recall %+v; want %s over 5", c.key, p, c.high)
		}
	}
	for _, l := range summary.Leaders {
		if l.Key != astra || l.Tier != 4 || l.Level != 3 || l.Early {
			t.Errorf("a leader %+v; want Astra's alone, at tier 4 and level 3", l)
		}
	}
	if len(summary.Leaders) != len(CorePercentages) {
		t.Errorf("the leaders %+v", summary.Leaders)
	}
	for _, c := range []struct {
		key    string
		leader string
		as     []Standing
		none   NoLeader
	}{
		{fable, astra, []Standing{Ahead, Close}, HasLeader},
		{opusMax, "", []Standing{Unassessed, Unassessed}, NoLeaderRetired},
	} {
		for n, a := range levelAt(t, entries, c.key, 3).Assessments {
			if a.Leader != c.leader || a.Leads || a.Assessment != c.as[n] || a.NoLeader != c.none {
				t.Errorf("%s's %s: %+v", c.key, a.Metric, a)
			}
		}
	}
	text := printed(entries)
	for _, c := range []struct {
		key, header string
		says        string
	}{
		{astra, "tier 4, since 2026-10-01\n", ""},
		{fable, "tier 4, since 2026-10-01, ", "inactive"},
		{opusMax, "tier 0, since 2026-10-01, ", "retired"},
		{opus, "tier 4, since 2026-10-01, ", "inactive"},
		{codex, "tier 0, since 2026-10-01, ", "retired"},
	} {
		at := strings.Index(text, "\n"+c.key+"  "+c.header)
		if at < 0 {
			t.Errorf("%s's header is not %q:\n%s", c.key, c.header, text)
			continue
		}
		header, _, _ := strings.Cut(text[at+1:], "\n")
		if takesNone := strings.Contains(header, "takes no work"); takesNone != (c.says != "") || !strings.Contains(header, c.says) {
			t.Errorf("%s's header %q", c.key, header)
		}
	}
	block, _, _ := strings.Cut(text[strings.Index(text, "\n"+opusMax+"  "):], "\n\n")
	if !strings.Contains(block, noLeaderSaid(NoLeaderRetired)) || !strings.Contains(block, "every read     5 reads\n") {
		t.Errorf("the retired entry's rows:\n%s", block)
	}
}

// --assess takes each of the readers' seven percentages the summary prints,
// each giving that percentage its assessments and its leaders for the run,
// beside the core ones; given more than once, or naming a core one, each is
// assessed once. It takes the Builders' five too, which leave the readers'
// assessed as they are. A name it does not take is refused, naming it, the
// seven, and the five.
func TestAssessGivesEachOfTheSevenPercentagesItsAssessments(t *testing.T) {
	reads, findings, runs := perLevel()
	for _, name := range Percentages {
		entries, summary := summed(t, roster(t), reads, findings, []string{name, name}, runs...)
		want := slices.Clone(CorePercentages)
		if !slices.Contains(want, name) {
			want = append(want, name)
		}
		if !slices.Equal(summary.Assessed, want) {
			t.Errorf("--assess %s: assessed %q; want %q", name, summary.Assessed, want)
		}
		l := levelAt(t, entries, astra, 2)
		var metrics []string
		for _, a := range l.Assessments {
			if a.Leader == astra && a.Leads {
				metrics = append(metrics, a.Metric)
			}
		}
		if !slices.Equal(metrics, want) || !slices.ContainsFunc(summary.Leaders, func(l Leader) bool { return l.Metric == name && l.Tier == 4 && l.Level == 2 && l.Key == astra }) {
			t.Errorf("--assess %s: Astra's assessments %+v, the leaders %+v", name, l.Assessments, summary.Leaders)
		}
	}
	_, summary := summed(t, roster(t), reads, findings, []string{"recall-low", "recall-high"}, runs...)
	if want := []string{RecallHighToMedium, FalseFindings, "recall-high", "recall-low"}; !slices.Equal(summary.Assessed, want) {
		t.Errorf("--assess twice: %q; want %q", summary.Assessed, want)
	}
	_, summary = summed(t, roster(t), reads, findings, BuilderPercentages, runs...)
	if !slices.Equal(summary.Assessed, CorePercentages) {
		t.Errorf("--assess of the Builders' five: the readers' assessed %q", summary.Assessed)
	}
	if err := CheckAssess(append(slices.Clone(Percentages), BuilderPercentages...)); err != nil {
		t.Errorf("the seven and the five refused: %v", err)
	}
	for _, name := range []string{"unique-high", "late-misses", "Recall-High", ""} {
		err := CheckAssess([]string{"recall-high", name})
		if err == nil || !holds(err.Error(), fmt.Sprintf("--assess %q", name), "none of the percentages the summary assesses") {
			t.Errorf("--assess %q: %v", name, err)
			continue
		}
		if !holds(err.Error(), append(slices.Clone(Percentages), BuilderPercentages...)...) {
			t.Errorf("--assess %q names not the seven and the five: %v", name, err)
		}
	}
}

// Every percentage the summary prints has its direction, by its name: each
// co-reader recall higher better, and false findings lower; each of the
// Builders' higher better but a shadow's part of its paired findings, lower.
// A name that has none is refused, never judged higher, by DirectionOf and by
// the tally asked to assess it.
func TestAPercentageWithNoDirectionIsRefused(t *testing.T) {
	for _, metric := range append(slices.Clone(Percentages), BuilderPercentages...) {
		want := Higher
		if metric == FalseFindings || metric == ShadowPart {
			want = Lower
		}
		if d, err := DirectionOf(metric); err != nil || d != want {
			t.Errorf("%s: %v, %v; want %v", metric, d, err, want)
		}
	}
	if _, err := DirectionOf("unique-high"); err == nil || !holds(err.Error(), `"unique-high"`, "no direction") {
		t.Errorf("a percentage of no direction: %v", err)
	}
	if _, err := assessAll([]Entry{at(astra, 4, true, 3, map[string]Percentage{})}, []string{RecallHighToMedium, "unique-high"}); err == nil || !strings.Contains(err.Error(), `"unique-high"`) {
		t.Errorf("assessed with no direction: %v", err)
	}
	conn, err := indexOf(t).Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := Tally(t.Context(), conn, "p", &charter.Charter{Roster: roster(t)}, &Tables{}, "unique-high"); err == nil || !strings.Contains(err.Error(), `"unique-high"`) {
		t.Errorf("the tally asked to assess a percentage of no direction: %v", err)
	}
}

// Each direction says its word, in the summary and as JSON.
func TestEachDirectionSaysItsWord(t *testing.T) {
	words := map[Direction]string{Higher: "higher", Lower: "lower"}
	for d := Higher; d <= Lower; d++ {
		raw, err := json.Marshal(d)
		if d.String() != words[d] || err != nil || string(raw) != `"`+words[d]+`"` {
			t.Errorf("direction %d: %q, %s, %v", d, d.String(), raw, err)
		}
	}
}

// Each standing says its word as JSON, none for one not assessed, and its
// facts to a person: the standing and that it is against the leader, and for
// one not assessed that a side counts nothing, so has no range. No standing
// is early: past close there is no word.
func TestEachStandingSaysItsWordAndItsFacts(t *testing.T) {
	type said struct {
		word  string
		facts []string
	}
	words := map[Standing]said{
		Unassessed: {"", []string{"not assessed", "leader", "counts nothing", "no range"}},
		Behind:     {"behind", []string{"behind", "the leader"}},
		Ahead:      {"ahead", []string{"ahead", "the leader"}},
		Close:      {"close", []string{"close", "the leader"}},
	}
	for s := Unassessed; s <= Close; s++ {
		want, ok := words[s]
		raw, err := json.Marshal(s)
		if !ok || s.String() != want.word || err != nil || string(raw) != `"`+want.word+`"` {
			t.Errorf("standing %d: %q, %s, %v", s, s.String(), raw, err)
		}
		if got := standingSaid(cli.Palette{}, s); !holds(got, want.facts...) || strings.Contains(got, "early") {
			t.Errorf("standing %d says %q, lacking one of %q", s, got, want.facts)
		}
	}
	if past := Close + 1; past.String() != "" {
		t.Errorf("a standing past close says %q", past.String())
	}
}

// The early mark says that it is early and why, a caution on too few counts,
// set apart from what it marks; and nothing where it is not marked. On a
// terminal its word keeps its color, never written out as text.
func TestTheEarlyMarkSaysItsFactsAndNothingWhereUnmarked(t *testing.T) {
	if said := markSaid(cli.Palette{}, true); !holds(said, "early", "too few counts") || !strings.HasPrefix(said, "; ") {
		t.Errorf("the early mark says %q", said)
	}
	if said := markSaid(cli.Palette{}, false); said != "" {
		t.Errorf("no early mark says %q", said)
	}
	on := cli.Palette{On: true}
	if said := markSaid(on, true); !strings.Contains(said, on.Yellow("early")) {
		t.Errorf("the early mark, colored: %q", said)
	}
}

// Each reason an assessment has no leader says its word as JSON and its facts
// to a person: a retired entry is assessed against none for being retired,
// and an entry of a tier and level no entry that takes work reads at has no
// leader there.
func TestEachReasonForNoLeaderSaysItsFacts(t *testing.T) {
	type said struct {
		word  string
		facts []string
	}
	words := map[NoLeader]said{
		HasLeader:       {"", nil},
		NoLeaderRetired: {"retired", []string{"no leader", "retired", "assessed against none"}},
		NoLeaderAtLevel: {"none-at-its-level", []string{"no leader", "no entry of its tier", "takes work", "its level"}},
	}
	for n := HasLeader; n <= NoLeaderAtLevel; n++ {
		want, ok := words[n]
		raw, err := json.Marshal(n)
		if !ok || n.String() != want.word || err != nil || string(raw) != `"`+want.word+`"` {
			t.Errorf("reason %d: %q, %s, %v", n, n.String(), raw, err)
		}
		if got := noLeaderSaid(n); !holds(got, want.facts...) || (n == HasLeader) != (got == "") {
			t.Errorf("reason %d says %q, lacking one of %q", n, got, want.facts)
		}
	}
}

// Each family says its facts: its own family's row and other families' by
// name, and a read in neither for its pull request's want of a build, or a
// model's want of a maker in saasy's list.
func TestEachFamilySaysItsFacts(t *testing.T) {
	facts := map[family][]string{
		ownFamily:     {"own family"},
		otherFamilies: {"other families"},
		noBuild:       {"no build", "records"},
		noMaker:       {"model", "no maker", "saasy's list"},
	}
	for f := ownFamily; f <= noMaker; f++ {
		if want, ok := facts[f]; !ok || !holds(f.words(), want...) {
			t.Errorf("family %d says %q, lacking one of %q", f, f.words(), want)
		}
	}
}

// Each reason the readers' summary leaves a row out says its table, its row,
// and its facts: the earlier row a read is one with; the risk_level a read at
// no level lacks; the read a finding has none of; the row of a finding's read
// at no level, or left out of its reader's counts; and the traced_to a
// finding names as written, or that no row of it has a day.
func TestEachOmissionSaysItsFacts(t *testing.T) {
	for _, c := range []struct {
		o     omission
		facts []string
	}{
		{omission{file: ReadsFile, line: 20, why: sameRead, other: 19}, []string{"row 19", "pull request, round, reader, and effort", "one read", "counted once"}},
		{omission{file: ReadsFile, line: 6, why: noLevel}, []string{"risk_level", "1 to 5", "no level"}},
		{omission{file: FindingsFile, line: 4, why: noRead}, []string{ReadsFile, "no row", "of no read", "findings by outcome and grade"}},
		{omission{file: FindingsFile, line: 2, why: readNoLevel, other: 7}, []string{ReadsFile + " row 7", "at no level", "findings by outcome and grade"}},
		{omission{file: FindingsFile, line: 3, why: readLeftOut, other: 7}, []string{ReadsFile + " row 7", "left out of its reader's counts", "the tally leaves out"}},
		{omission{file: FindingsFile, line: 9, why: tracedToNone, text: "example/web#9"}, []string{`"example/web#9"`, "none of the project's pull requests", "<owner>/<repo>#<number>", "no reader's late miss"}},
		{omission{file: FindingsFile, line: 5, why: tracedNoDay}, []string{"date that is a day", "no reader's late miss"}},
	} {
		said := c.o.words()
		if !strings.HasPrefix(said, fmt.Sprintf("%s row %d: ", c.o.file, c.o.line)) || !holds(said, c.facts...) {
			t.Errorf("omission %d says %q, lacking one of %q", c.o.why, said, c.facts)
		}
	}
	for why := sameRead; why <= tracedNoDay; why++ {
		if said := (omission{file: ReadsFile, line: 2, why: why}).words(); strings.HasSuffix(said, ": ") {
			t.Errorf("omission %d says nothing: %q", why, said)
		}
	}
}

// A finding's cause is read from its cell by its exact words: none for an
// empty cell; known, reader, and earlier-code each its own; and any other
// words, in other letters or spelled otherwise among them, another cause the
// summary does not act on.
func TestEachCauseIsReadFromItsWordsExactly(t *testing.T) {
	for cell, want := range map[string]cause{
		"": causeNone, "known": causeKnown, "reader": causeReader, "earlier-code": causeEarlierCode,
		"builder": causeOther, "architect": causeOther, "Known": causeOther, "earlier code": causeOther,
	} {
		if got := causeOf(cell); got != want {
			t.Errorf("cause %q read as %d; want %d", cell, got, want)
		}
	}
}

// The reads left out of their own counts, by a reader's name saasy's table
// lacks or an effort of session, are kept apart from the reads the reader
// batches count: a batch counts and names its marked first read as before,
// and neither the read of an unknown name nor the session's, though each is
// marked with its from, is counted or named under it; each is still another
// reader of its read.
func TestTheReadsLeftOutOfTheirOwnCountsAreKeptApartFromTheBatchesReads(t *testing.T) {
	reads := marked + markedRead(1, "", "max", "2026-03-19", "3", "first", "1", "2026-03-18") +
		"1,,gemini-3,max,2026-03-19,0,0,0,3,first,1,2026-03-18\n" +
		markedRead(1, "", "session", "2026-03-19", "3", "first", "1", "2026-03-18")
	tables := tablesOf(t, reads, "pr,finding,grade\n")
	if len(tables.Reads) != 1 || tables.Reads[0].Line != 2 || len(tables.readers) != 3 {
		t.Errorf("the reads %+v, the other readers %+v", tables.Reads, tables.readers)
	}
	roster := rosterSince(t, map[string]string{astraMax: "2026-03-01"})
	got, named := readerTally(t, oneBatch(astraMax, "[3]", 4, "2026-03-18", ""), reads, roster, march(20, 12))
	if len(got) != 1 || !slices.Equal(got[0].Counted, []string{"#1"}) || len(got[0].Named) != 0 || len(named) != 0 {
		t.Errorf("the batch %+v, named of no batch %q", got, named)
	}
	if len(tables.LeftOut) != 2 || !names(tables.LeftOut, ReadsFile, 3, `"gemini-3"`, "not a name the tally knows", "still another reader") ||
		!names(tables.LeftOut, ReadsFile, 4, `"session"`, "no entry") {
		t.Errorf("left out:\n%s", strings.Join(tables.LeftOut, "\n"))
	}
}

// --json carries the readers' summary as the text prints it: each reader
// entry's rows by level, its family rows, its assessments and their leaders,
// each assessment's early mark, true or false, beside a standing that is
// never early, its own past on each, with no evaluation to split it at and
// its mark false, and its findings by outcome; and beside them
// the percentages assessed, the days causes and traced findings start, the
// leaders, and the summary's own list of what it left out. The text prints
// each assessment against its leader with its early mark, the own past, and
// the readers' lines after the entries and before the batches.
func TestTheJSONCarriesTheReadersSummaryAsTheTextPrintsIt(t *testing.T) {
	reads, findings, runs := perLevel()
	reads += "9,1,astra,max,2026-10-20,0,0,0,yes,\n"
	entries, summary := summed(t, rosterOf(t, map[string]int{astra: 4, fable: 4, opusXhigh: 4}), reads, findings, nil, runs...)
	rep := &Report{Project: "p", Uncommitted: []string{}, Entries: entries, Readers: summary, LeftOut: []string{}}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Entries []struct {
			Key    string `json:"key"`
			Active bool   `json:"active"`
			Reader *struct {
				Levels []struct {
					Level int `json:"level"`
					Every struct {
						Reads       int                       `json:"reads"`
						Percentages map[string]map[string]any `json:"percentages"`
						UniqueFinds map[string]any            `json:"unique_finds"`
						LateMisses  map[string]any            `json:"late_misses"`
					} `json:"every_read"`
					Own         map[string]any            `json:"own_family"`
					Other       map[string]any            `json:"other_families"`
					Assessments []map[string]any          `json:"assessments"`
					OwnPast     []map[string]any          `json:"own_past"`
					Findings    map[string]map[string]int `json:"findings"`
				} `json:"levels"`
			} `json:"reader"`
		} `json:"entries"`
		Readers struct {
			Assessed   []string         `json:"assessed"`
			CausesFrom string           `json:"causes_from"`
			TracedFrom string           `json:"traced_from"`
			Leaders    []map[string]any `json:"leaders"`
			LeftOut    []string         `json:"left_out"`
		} `json:"readers"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	var astraJSON = -1
	for i, e := range got.Entries {
		if e.Key == astra {
			astraJSON = i
		}
	}
	if astraJSON < 0 || got.Entries[astraJSON].Reader == nil || len(got.Entries[astraJSON].Reader.Levels) != 2 {
		t.Fatalf("Astra in JSON: %s", raw)
	}
	l := got.Entries[astraJSON].Reader.Levels[0]
	high := fmt.Sprint(l.Every.Percentages["recall-high"])
	if l.Level != 2 || l.Every.Reads != 1 || high != "map[count:1 from:2026-09-20 left_out:0 of:1 percent:100 pull_requests:1]" ||
		fmt.Sprint(l.Every.Percentages["recall-medium-high"]) != "map[count:0 from: left_out:0 of:0 pull_requests:0]" ||
		fmt.Sprint(l.Every.UniqueFinds) != "map[by_grade:map[high:0 low:0 medium:1 medium-high:0 medium-low:0] from:2026-09-20 left_out:0]" ||
		fmt.Sprint(l.Every.LateMisses) != "map[count:0 from: left_out:0]" || l.Other["reads"] != float64(1) || l.Own["reads"] != float64(0) ||
		fmt.Sprint(l.OwnPast) != "[map[early:false metric:recall-high-to-medium no_evaluation:true standing: undated:0] map[early:false metric:false-findings no_evaluation:true standing: undated:0]]" ||
		l.Findings["fixed"]["high"] != 1 {
		t.Errorf("Astra's level 2 in JSON: %+v", l)
	}
	// Astra and Fable, both at tier 4, are each early: Astra leads co-reader
	// recall at both levels, 1 of 1 and 0 of 1, its own row marked early and
	// not assessed, and Fable false findings, 0 of 2 at each, against Astra's
	// 1 of 3 and 0 of 1, close and marked early.
	want := "[map[assessment: early:true leader:" + astra + " leads:true metric:recall-high-to-medium] map[assessment:close early:true leader:" + fable + " leads:false metric:false-findings]]"
	for _, level := range got.Entries[astraJSON].Reader.Levels {
		if as := fmt.Sprint(level.Assessments); as != want {
			t.Errorf("Astra's assessments at %d in JSON: %s", level.Level, as)
		}
	}
	// Fable, the leader of false findings, is marked early, and so is its
	// own row; no standing in the JSON reads early.
	for _, level := range entry(t, entries, fable).Reader.Levels {
		for _, a := range level.Assessments {
			if a.Metric == FalseFindings && (!a.Leads || !a.Early || a.Assessment != Unassessed) {
				t.Errorf("Fable's own row of false findings at %d: %+v", level.Level, a)
			}
		}
	}
	for _, standing := range []string{`"assessment":"early"`, `"standing":"early"`} {
		if strings.Contains(string(raw), standing) {
			t.Errorf("a standing in JSON reads early: %s", raw)
		}
	}
	r := got.Readers
	if !slices.Equal(r.Assessed, CorePercentages) || r.CausesFrom != "2026-09-20" || r.TracedFrom != "" || len(r.Leaders) != 4 ||
		fmt.Sprint(r.Leaders[0]) != "map[better:higher early:true key:"+astra+" level:2 metric:recall-high-to-medium tier:4]" {
		t.Errorf("the readers in JSON: %+v", r)
	}
	if o := (omission{file: ReadsFile, line: 8, why: noLevel}); !slices.Equal(summary.omitted, []omission{o}) || !slices.Equal(r.LeftOut, []string{o.words()}) {
		t.Errorf("the summary's own list in JSON %q, %+v", r.LeftOut, summary.omitted)
	}
	var out strings.Builder
	printReport(&out, cli.Palette{}, rep)
	text := out.String()
	at := -1
	for _, want := range []string{
		"\n" + astra + "  tier 4, since 2026-10-01\n  level 2\n",
		"assessed       recall-high-to-medium: the leader, ",
		"false-findings: " + standingSaid(cli.Palette{}, Close) + ", " + fable + markSaid(cli.Palette{}, true) + "\n",
		"own past       none",
		"\n  level 4\n",
		"assessed       recall-high-to-medium: the leader, ",
		"\nreaders        assessed: ",
		"better       " + Higher.String() + ": " + strings.Join(Percentages[:len(Percentages)-1], ", ") + "; " + Lower.String() + ": " + FalseFindings + "\n",
		"leaders      tier 4, level 2, recall-high-to-medium: " + astra + ", ",
		"left out     " + ReadsFile + " row 8: ",
		"\nbuilder batch  none",
	} {
		next := strings.Index(text[at+1:], want)
		if next < 0 {
			t.Fatalf("the text lacks %q after %d:\n%s", want, at, text)
		}
		at += 1 + next
	}
	if line := lineOf(text[strings.Index(text, "\n"+astra+"  tier "):], "assessed       recall-high-to-medium"); !holds(line, "the leader, early", "every entry of its tier") {
		t.Errorf("Astra's leading row, printed %q", line)
	}
	if line := lineOf(text, "readers        assessed: "); !holds(line, "core percentages", RecallHighToMedium, FalseFindings) {
		t.Errorf("the percentages assessed, printed %q", line)
	}
	if line := lineOf(text, "own past"); !holds(line, "none", "no evaluation") {
		t.Errorf("Astra's own past with no evaluation, printed %q", line)
	}
	// On a terminal, an assessment, its early mark, and a leader keep their
	// colors, never written out as text.
	var colored strings.Builder
	on := cli.Palette{On: true}
	printReport(&colored, on, rep)
	for _, want := range []string{"recall-high-to-medium: " + on.Green("the leader") + ", ", "recall-high-to-medium: " + on.Bold(astra) + ", ",
		"false-findings: " + standingSaid(on, Close) + ", " + on.Bold(fable) + markSaid(on, true) + "\n"} {
		if !strings.Contains(colored.String(), want) || strings.Contains(colored.String(), `\u{001b}`) {
			t.Errorf("the colored text lacks %q, or writes its colors out:\n%s", want, colored.String())
		}
	}
}

// sentenceHolding is a sentence of text that holds every one of facts, in
// lower case, all read without letter case, whichever sentence the first of
// them is in; "" for none.
func sentenceHolding(text string, facts ...string) string {
	for _, s := range strings.Split(strings.ToLower(text), ". ") {
		if !slices.ContainsFunc(facts, func(f string) bool { return !strings.Contains(s, strings.ToLower(f)) }) {
			return s
		}
	}
	return ""
}

// The command's help says the readers' summary and its family rows, by the
// maker of the model of each build's first run, its metrics and their
// directions, the complete rows, false findings needing both outcomes yes on
// every read of the pull request and a cause on every finding of the read,
// the core percentages, the assessments and the leader, picked among the
// entries not early where any is, a tie going to the larger count before the
// key's order, an early leader marked early and every assessment against it
// keeping its standing, marked early, the leader's own row marked early where
// its leader is, every assessment given whatever its counts, one on too few
// marked early as a caution and the counts that make it so, a side that
// counts nothing having no standing, no leader for a percentage where no
// entry of a tier that takes work has it in a row at a level, two ranges that
// meet at an end close, --assess and
// the seven names, where the rows' own past is said, and that a reader's name
// saasy's table lacks
// is named, never refused; and no longer a reader's window, its count from
// five held, its moves, that its own past is not yet counted, that the
// tally leaves the marks alone, or that an early count's answer is early in
// place of its standing. Each group
// of facts is found in any one sentence that holds the whole of it.
func TestTheTallysHelpSaysTheReadersSummaryAndItsAssessments(t *testing.T) {
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	cmd, _, err := root.Find([]string{"tally"})
	if err != nil {
		t.Fatal(err)
	}
	help := words(cmd.Long)
	facts := append(slices.Clone(Percentages),
		"Readers have no window", "a row for every level", "risk_level", "1 to 5", "kept out of the summary and listed",
		"own family", "other families", "first run's model", "saasy's list of models", "no build in the records", "no maker",
		"co-reader recall, higher better", "false-findings, lower better", "unique finds", "never from unique_hm",
		"late misses", "traced_to", "earlier-code", "run_only not yes", "round 1 reader",
		"cause is known", "round is comparison", "outcomes yes on every read", "a cause on every finding", "first day any cause is written",
		"Late misses leave no read out", "how many reads it left out and the first day it counts", "machine's local day",
		"core percentages", "--assess <metric>", "take work", "more counted", "key's order",
		"ahead or behind", "90% Wilson range (z = 1.645)", "close", "early", "10 counted", "5 pull requests",
		"neither ever leads", "retired", "no leader", "an own past", "named, never refused", "still another reader")
	for _, want := range facts {
		if !strings.Contains(help, want) {
			t.Errorf("the help lacks %q:\n%s", want, cmd.Long)
		}
	}
	// Facts that hold only together: some one sentence of the help holds the
	// whole of each group.
	for _, together := range [][]string{
		{"first run's model", "own family", "reader's model's maker", "saasy's list of models", "other families", "other maker", "never assessed"},
		{"cause is known", "recall", "unique finds"},
		{"round is comparison", "no reader's metric"},
		{"false findings need", "outcomes yes on every read of the pull request", "a cause on every finding of the read"},
		{"core percentages", RecallHighToMedium, FalseFindings, "--assess <metric>", "for this run"},
		{"take work", "active", "tier 1 to 5", "not early where any is"},
		{"a tie", "more counted", "key's order"},
		{"all of them are early", "best one", "the leader", "marked early", "every assessment set against it", "keeps its standing", "marked early too"},
		{"the leader's own row is not assessed", "marked early where its leader is"},
		{"no entry", "takes work", "has the percentage in a row", "at the level", "no leader for it"},
		{"every assessment is given", "the row or its leader", "fewer than 10 counted", "fewer than 5 pull requests", "marked early", "caution", "never withheld"},
		{"a side that counts nothing", "no range", "no standing", "marked early"},
		{"90% wilson range (z = 1.645)", "whatever the counts", "side by side"},
		{"overlap", "meet at an end", "close", "gap between them", "ahead or behind"},
		{"inactive entries and retired ones", "keep their rows in the print", "assessed", "neither ever leads"},
		{"a retired one", "not set against a leader", "there is none"},
		{"set against their own past", "under own past, below"},
		{"the summary prints those two days", "no row of round comparison", "sets either of the two", "whatever its outcome"},
	} {
		if sentenceHolding(help, together...) == "" {
			t.Errorf("no sentence of the help holds all of %q", together)
		}
	}
	// The tie goes to the larger count before the key's order, as the help
	// says it.
	if tie := sentenceHolding(help, "a tie", "more counted", "key's order"); strings.Index(tie, "more counted") > strings.Index(tie, "key's order") {
		t.Errorf("the help's tie names the key's order before the larger count: %q", tie)
	}
	for _, gone := range []string{"counted once they held 5", "in its window by outcome", "is refused, naming its row", "and a reader's row whose effort", "never the marks", "not the marks", "not yet counted",
		"the answer is early", "comes out early"} {
		if strings.Contains(help, gone) || strings.Contains(cmd.Short, gone) {
			t.Errorf("the help still says %q:\n%s", gone, cmd.Long)
		}
	}
	if usage := cmd.Flags().Lookup("assess").Usage; !holds(usage, append(slices.Clone(Percentages), BuilderPercentages...)...) {
		t.Errorf("--assess's usage: %q", usage)
	}
}
