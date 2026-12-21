package tally

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// codex is a second Builder's entry, whose pull requests are another
// repository's in the tests of two.
const codex = "builder;code;codex;gpt-6-astra;max"

// in makes a run one of the Builder of key on repository repo's pull request
// pr, at its address on GitHub.
func in(repo string, pr int, key string) func(r *ticket.RunRecord) {
	return func(r *ticket.RunRecord) {
		f := strings.Split(key, ";")
		r.RunEntry = ticket.BuilderEntry(f[1], f[2], f[3], f[4])
		r.PRURL = fmt.Sprintf("https://github.com/%s/pull/%d", repo, pr)
	}
}

// One project of two repositories, example/api and example/app, each with a
// merged pull request 1, Opus's Builder's and Codex's. The rows that give
// their repo count for that repository's pull request alone: its findings, a
// high held for two readers once, and its mark, example/api's 1 carrying yes
// on every row and example/app's 1 not. example/api's pull request 2, a number
// of one repository, is matched from a row that gives no repo, an empty cell,
// for its finding and its mark, and marked by the rows that give its repo
// too. One entry holding both pull requests 1 counts each finding once, and
// each pull request's held findings by its own mark.
func TestARowsRepoMatchesItToThatRepositorysPullRequestAlone(t *testing.T) {
	reads := "repo,pr,reader,effort,date,held_h,held_mh,held_m,outcomes\n" +
		"example/api,1,astra,max,2026-10-11,1,0,0,yes\n" +
		"example/api,1,fable-5.1,high,2026-10-11,1,0,0,yes\n" +
		"example/app,1,astra,max,2026-10-12,0,1,0,\n" +
		"example/api,2,astra,max,2026-10-13,0,0,1,yes\n" +
		",2,fable-5.1,high,2026-10-13,0,0,0,\n"
	findings := "pr,round,finding,grade,repo\n" +
		"1,1,the lock is dropped,high,example/api\n" +
		"1,1,the lock is dropped,high,example/api\n" +
		"1,1,a typo,low,example/api\n" +
		"1,1,a race,medium-high,example/app\n" +
		"1,1,a typo,low,example/app\n" +
		"2,1,a slow scan,medium,\n" +
		"2,1,a typo,low,example/api\n"
	tables := tablesOf(t, reads, findings)
	if want := map[RepoPR]bool{{"example/api", 1}: true, {"example/app", 1}: false, {"example/api", 2}: true}; !reflect.DeepEqual(tables.MarkedIn, want) || !reflect.DeepEqual(tables.Marked, map[int]bool{2: false}) {
		t.Errorf("the marks %v by repo and %v by number alone", tables.MarkedIn, tables.Marked)
	}
	r := rosterOf(t, map[string]int{opus: 4, codex: 4, astra: 4, fable: 5})
	entries := tallied(t, r, tables,
		run(1, 10, 1, "merged", in("example/api", 1, opus)),
		run(2, 11, 1, "merged", in("example/app", 1, codex)),
		run(3, 12, 2, "merged", in("example/api", 2, opus)))
	// example/api's 1: the high once and its low, every row marked; its 2,
	// whose row that gives no repo carries no outcomes yes, left out of the
	// held findings as incomplete, its medium with it.
	if r := newWork(t, entries, opus, 3); r.Builds != 2 || heldSaid(r) != "1 0 0 0 1, 1 left out" {
		t.Errorf("Opus's builds, example/api's 1 and 2: %+v", r)
	}
	if r := newWork(t, entries, codex, 3); r.Builds != 1 || heldSaid(r) != "0 0 0 0 0, 1 left out" {
		t.Errorf("Codex's build, example/app's 1: %+v", r)
	}

	marked := strings.Replace(reads, "example/app,1,astra,max,2026-10-12,0,1,0,\n", "example/app,1,astra,max,2026-10-12,0,1,0,yes\n", 1)
	entries = tallied(t, r, tablesOf(t, marked, findings),
		run(1, 10, 1, "merged", in("example/api", 1, opus)),
		run(2, 11, 1, "merged", in("example/app", 1, opus)))
	if r := newWork(t, entries, opus, 3); r.Builds != 2 || heldSaid(r) != "1 1 0 0 2, 0 left out" {
		t.Errorf("Opus's builds, both repositories' 1: %+v", r)
	}

	// Every read marked: example/api's 2 holds the medium of the row that
	// gives no repo and its low, and example/app's 1, Codex's, its medium-high
	// and its low.
	all := strings.Replace(marked, ",2,fable-5.1,high,2026-10-13,0,0,0,\n", ",2,fable-5.1,high,2026-10-13,0,0,0,yes\n", 1)
	entries = tallied(t, r, tablesOf(t, all, findings),
		run(1, 10, 1, "merged", in("example/api", 1, opus)),
		run(2, 11, 1, "merged", in("example/app", 1, codex)),
		run(3, 12, 2, "merged", in("example/api", 2, opus)))
	if r := newWork(t, entries, opus, 3); r.Builds != 2 || heldSaid(r) != "1 0 1 0 2, 0 left out" {
		t.Errorf("Opus's builds, example/api's 1 and 2, every read marked: %+v", r)
	}
	if r := newWork(t, entries, codex, 3); r.Builds != 1 || heldSaid(r) != "0 1 0 0 1, 0 left out" {
		t.Errorf("Codex's build, example/app's 1, every read marked: %+v", r)
	}
}

// Two repositories' pull requests 1, and rows of pr 1 that give no repo: a
// read that would count, its want of outcomes yes among them; a short row
// whose effort leaves it out of the counts, which would still mark; and two
// findings of a high. Each is left out of every count and mark, Astra's
// reads, the completeness of their pull requests, and findings by outcome,
// and each pull request's held findings and lows, and named with its table,
// its line, and the repo to give; the read of no entry is named for its
// effort too. A read of pr 2, a number no pull request of the project shares,
// still counts for its reader.
func TestARowWithNoRepoOfANumberTwoRepositoriesShareIsLeftOutAndNamed(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,repo,risk_level\n" +
		"1,1,astra,max,2026-10-11,0,0,0,yes,example/api,3\n" +
		"1,1,astra,max,2026-10-11,0,0,0,yes,example/app,3\n" +
		"1,1,astra,max,2026-10-12,2,0,0,,,3\n" + // row 4
		"1,1,opus-5.5,session,2026-10-12,0,0,0\n" +
		"2,1,astra,max,2026-10-13,0,1,0,yes,,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,repo\n" +
		"1,1,a low of example/api,low,astra,max,yes,fixed,2026-10-11,example/api\n" +
		"1,1,a high of either,high,astra,max,yes,fixed,2026-10-12\n" + // row 3
		"1,1,a high of either,high,fable-5.1,high,no,fixed,2026-10-12,\n"
	tables := tablesOf(t, reads, findings)
	entries := tallied(t, rosterOf(t, map[string]int{opus: 4, codex: 4, astra: 4, fable: 5}), tables,
		run(1, 10, 1, "merged", in("example/api", 1, opus)),
		run(2, 11, 1, "merged", in("example/app", 1, codex)))
	if r := entry(t, entries, astra).Reader; r == nil || len(r.Levels) != 1 || r.Levels[0].Every.Reads != 3 || r.Levels[0].Every.Percentages[RecallHighToMedium].LeftOut != 0 ||
		found(r.Levels[0].Findings) != "fixed low 1" {
		t.Errorf("Astra's summary: %+v", r)
	}
	if r := newWork(t, entries, opus, 3); r.Builds != 1 || heldSaid(r) != "0 0 0 0 1, 0 left out" {
		t.Errorf("Opus's build, example/api's 1: %+v", r)
	}
	if r := newWork(t, entries, codex, 3); r.Builds != 1 || heldSaid(r) != "0 0 0 0 0, 0 left out" {
		t.Errorf("Codex's build, example/app's 1: %+v", r)
	}
	shared := func(rel string, line int) string {
		return fmt.Sprintf("%s row %d: pr 1 is a pull request's number in more than one repository (example/api, example/app), so the row is matched to none of them and counts nowhere: give its repo, the path of the repository whose pull request it is", rel, line)
	}
	if want := []string{
		ReadsFile + ` row 5: effort "session" places the read in no entry, so the ladder cannot count it`,
		shared(ReadsFile, 4), shared(ReadsFile, 5), shared(FindingsFile, 3), shared(FindingsFile, 4),
	}; !slices.Equal(tables.LeftOut, want) {
		t.Errorf("left out:\n%s\nwant:\n%s", strings.Join(tables.LeftOut, "\n"), strings.Join(want, "\n"))
	}
	if _, marks := tables.Marked[1]; marks || !tables.Marked[2] {
		t.Errorf("the marks by number alone: %v", tables.Marked)
	}
}

// A row's repo matches its pull request's repository in any letter case, in
// both tables: example/api's pull request 1 holds the high and the low written
// under Example/API and example/API, its held findings counted by its one
// read, written EXAMPLE/API, carrying outcomes yes; example/app's, whose
// medium is written under Example/App, is left out of the held findings by
// its read's want of yes. No row is named. A read of example/api written in
// its own letters, lacking yes, then leaves example/api's held findings out:
// the spellings are one pull request's reads.
func TestARowsRepoMatchesItsPullRequestInAnyLetterCase(t *testing.T) {
	reads := "repo,pr,reader,effort,date,held_h,held_mh,held_m,outcomes\n" +
		"EXAMPLE/API,1,astra,max,2026-10-11,1,0,0,yes\n" +
		"example/App,1,astra,max,2026-10-12,0,0,1,\n"
	findings := "pr,round,finding,grade,repo\n" +
		"1,1,the lock is dropped,high,Example/API\n" +
		"1,1,a typo,low,example/API\n" +
		"1,1,a slow scan,medium,Example/App\n"
	r := rosterOf(t, map[string]int{opus: 4, codex: 4, astra: 4})
	runs := []*ticket.RunRecord{run(1, 10, 1, "merged", in("example/api", 1, opus)), run(2, 11, 1, "merged", in("example/app", 1, codex))}
	tables := tablesOf(t, reads, findings)
	entries := tallied(t, r, tables, runs...)
	if r := newWork(t, entries, opus, 3); r.Builds != 1 || heldSaid(r) != "1 0 0 0 1, 0 left out" {
		t.Errorf("Opus's build, example/api's 1: %+v", r)
	}
	if r := newWork(t, entries, codex, 3); r.Builds != 1 || heldSaid(r) != "0 0 0 0 0, 1 left out" {
		t.Errorf("Codex's build, example/app's 1: %+v", r)
	}
	if len(tables.LeftOut) != 0 {
		t.Errorf("left out: %q", tables.LeftOut)
	}
	entries = tallied(t, r, tablesOf(t, reads+"example/api,1,astra,max,2026-10-13,0,0,0,\n", findings), runs...)
	if r := newWork(t, entries, opus, 3); heldSaid(r) != "0 0 0 0 0, 1 left out" {
		t.Errorf("Opus's build, with a read in its own letters lacking yes: %+v", r)
	}
	// example/app's read marked, its medium, written under Example/App, is
	// held for it.
	marked := strings.Replace(reads, "example/App,1,astra,max,2026-10-12,0,0,1,\n", "example/App,1,astra,max,2026-10-12,0,0,1,yes\n", 1)
	entries = tallied(t, r, tablesOf(t, marked, findings), runs...)
	if r := newWork(t, entries, codex, 3); r.Builds != 1 || heldSaid(r) != "0 0 1 0 0, 0 left out" {
		t.Errorf("Codex's build, example/app's 1, its read marked: %+v", r)
	}
}

// One number's pull request may stand in the index under two addresses that
// spell its repository in other letters, Example/API's and example/api's,
// here Opus's Builder's and Codex's to tell them apart. Letter case alone
// makes no second repository: the rows of pr 1 that give no repo are matched,
// to the address that sorts first, Example/API's, and none is named as
// shared, their medium-high and low held there and their read's outcomes yes
// counting them. A row whose repo spells example/api as an address does is
// matched to that address before the other: its high is of Codex's pull
// request alone, and its read, lacking yes, leaves that one's held findings
// out and Opus's counted. Astra counts both reads, each of its own pull
// request: Opus's build, another family's, and Codex's, its own family's.
func TestARowsRepoSpelledAsAnAddressDoesIsMatchedToItBeforeOneInOtherLetters(t *testing.T) {
	reads := "repo,pr,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		",1,astra,max,2026-10-11,0,1,0,yes,3\n" +
		"example/api,1,astra,max,2026-10-12,1,0,0,,3\n"
	findings := "pr,round,finding,grade,repo\n" +
		"1,1,a race,medium-high,\n" +
		"1,1,a typo,low,\n" +
		"1,1,the lock is dropped,high,example/api\n"
	tables := tablesOf(t, reads, findings)
	entries := tallied(t, rosterOf(t, map[string]int{opus: 4, codex: 4, astra: 4}), tables,
		run(1, 10, 1, "merged", in("Example/API", 1, opus)),
		run(2, 11, 1, "merged", in("example/api", 1, codex)))
	if r := newWork(t, entries, opus, 3); r.Builds != 1 || heldSaid(r) != "0 1 0 0 1, 0 left out" {
		t.Errorf("Opus's build, Example/API's 1: %+v", r)
	}
	if r := newWork(t, entries, codex, 3); r.Builds != 1 || heldSaid(r) != "0 0 0 0 0, 1 left out" {
		t.Errorf("Codex's build, example/api's 1: %+v", r)
	}
	if r := entry(t, entries, astra).Reader; r == nil || len(r.Levels) != 1 || r.Levels[0].Every.Reads != 2 || r.Levels[0].Own.Reads != 1 || r.Levels[0].Other.Reads != 1 {
		t.Errorf("Astra's summary: %+v", r)
	}
	if len(tables.LeftOut) != 0 {
		t.Errorf("left out: %q", tables.LeftOut)
	}
	// example/api's read marked, its high is held for Codex's pull request
	// alone, and Opus's held findings stay as they were.
	marked := strings.Replace(reads, "example/api,1,astra,max,2026-10-12,1,0,0,,3\n", "example/api,1,astra,max,2026-10-12,1,0,0,yes,3\n", 1)
	entries = tallied(t, rosterOf(t, map[string]int{opus: 4, codex: 4, astra: 4}), tablesOf(t, marked, findings),
		run(1, 10, 1, "merged", in("Example/API", 1, opus)),
		run(2, 11, 1, "merged", in("example/api", 1, codex)))
	if r := newWork(t, entries, codex, 3); r.Builds != 1 || heldSaid(r) != "1 0 0 0 0, 0 left out" {
		t.Errorf("Codex's build, example/api's 1, its read marked: %+v", r)
	}
	if r := newWork(t, entries, opus, 3); r.Builds != 1 || heldSaid(r) != "0 1 0 0 1, 0 left out" {
		t.Errorf("Opus's build, Example/API's 1, with example/api's read marked: %+v", r)
	}
}

// unmatchedOf is the name of a row of rel at line whose repo and pr name none
// of the project's pull requests, in saying the repositories of that number.
func unmatchedOf(rel string, line int, repo string, pr int, in string) string {
	so := "the read marks no pull request"
	if rel == FindingsFile {
		so = "the finding is held for no pull request"
	}
	return fmt.Sprintf("%s row %d: repo %q and pr %d name none of the project's pull requests: %s, so %s", rel, line, repo, pr, in, so)
}

// A row whose repo is the repository of none of the project's pull requests
// of its number is matched to none, in either table, and named once with its
// table, its line, its repo as written, and the repositories of the number,
// or that the project has none of it: a repo written as an address, with .git
// after it, or mistyped, of pull request 1, which example/api and example/app
// have, and example/api's of 9, which none has. Each read marks no pull
// request, the address's lacking outcomes yes leaving example/api's held
// findings counted by its one matched read; each finding is held for none,
// example/api's 1 holding the low of the row that matches it alone; and each
// counts for its reader, Astra's five reads and its findings by outcome among
// them, as a row of a number no pull request has does, each read of a pull
// request it names alone, of no build, and lacking outcomes yes.
func TestARowsRepoOfNoneOfItsNumbersPullRequestsIsNamedAndCountsForItsReader(t *testing.T) {
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,repo,risk_level\n" +
		"1,1,astra,max,2026-10-11,1,0,0,yes,example/api,3\n" +
		"1,1,astra,max,2026-10-11,0,1,0,,https://github.com/example/api,3\n" +
		"1,1,astra,max,2026-10-12,0,0,1,,example/api.git,3\n" +
		"1,1,astra,max,2026-10-12,0,0,0,,exmaple/api,3\n" +
		"9,1,astra,max,2026-10-13,0,0,0,,example/api,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,repo\n" +
		"1,1,a typo,low,astra,max,yes,fixed,2026-10-11,example/api\n" +
		"1,1,the lock is dropped,high,astra,max,yes,fixed,2026-10-11,https://github.com/example/api\n" +
		"1,1,a slow scan,medium,astra,max,yes,fixed,2026-10-12,example/api.git\n" +
		"1,1,a race,medium-high,astra,max,yes,fixed,2026-10-12,exmaple/api\n" +
		"9,1,a leak,high,astra,max,yes,backlog,2026-10-13,example/api\n"
	tables := tablesOf(t, reads, findings)
	entries := tallied(t, rosterOf(t, map[string]int{opus: 4, codex: 4, astra: 4}), tables,
		run(1, 10, 1, "merged", in("example/api", 1, opus)),
		run(2, 11, 1, "merged", in("example/app", 1, codex)))
	if r := newWork(t, entries, opus, 3); r.Builds != 1 || heldSaid(r) != "0 0 0 0 1, 0 left out" {
		t.Errorf("Opus's build, example/api's 1: %+v", r)
	}
	if r := newWork(t, entries, codex, 3); r.Builds != 1 || heldSaid(r) != "0 0 0 0 0, 1 left out" {
		t.Errorf("Codex's build, example/app's 1: %+v", r)
	}
	if r := entry(t, entries, astra).Reader; r == nil || len(r.Levels) != 1 || r.Levels[0].Every.Reads != 5 || r.Levels[0].Other.Reads != 1 || r.Levels[0].NoBuild != 4 ||
		r.Levels[0].Every.Percentages[RecallHighToMedium].LeftOut != 4 || found(r.Levels[0].Findings) != "fixed high 1, fixed medium-high 1, fixed medium 1, fixed low 1, backlog high 1" {
		t.Errorf("Astra's summary: %+v", r)
	}
	ofOne, ofNine := "those numbered 1 are in example/api, example/app", "it has none numbered 9"
	var want []string
	for _, rel := range []string{ReadsFile, FindingsFile} {
		want = append(want, unmatchedOf(rel, 3, "https://github.com/example/api", 1, ofOne), unmatchedOf(rel, 4, "example/api.git", 1, ofOne),
			unmatchedOf(rel, 5, "exmaple/api", 1, ofOne), unmatchedOf(rel, 6, "example/api", 9, ofNine))
	}
	if !slices.Equal(tables.LeftOut, want) {
		t.Errorf("left out:\n%s\nwant:\n%s", strings.Join(tables.LeftOut, "\n"), strings.Join(want, "\n"))
	}
	if want := ReadsFile + ` row 3: repo "https://github.com/example/api" and pr 1 name none of the project's pull requests: those numbered 1 are in example/api, example/app, so the read marks no pull request`; !slices.Contains(tables.LeftOut, want) {
		t.Errorf("left out %q; want %q", tables.LeftOut, want)
	}
}

// A row named for its match keeps no other name that says otherwise. A
// finding of pr 1, two repositories' number, that gives no repo, its effort
// session or its date no day, is named for the number alone, never as left
// out of its reader's findings by outcome and grade alone, which would say it
// is held still; one whose repo matches none, its effort session, is named
// left out of them, not alone, as it is held for none; one whose repo
// matches, its date no day, is named as before, held for example/api's 1,
// whose one matched read carries outcomes yes. A read's names, its effort's
// and its match's, agree, and both stay.
func TestARowNamedForItsMatchKeepsNoNameThatSaysItIsHeldStill(t *testing.T) {
	reads := "repo,pr,reader,effort,date,held_h,held_mh,held_m,outcomes\n" +
		",1,astra,session,2026-10-11,0,0,0,yes\n" +
		"https://github.com/example/api,1,astra,,2026-10-11,0,0,0,yes\n" +
		"example/api,1,astra,max,2026-10-11,0,0,0,yes\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date,repo\n" +
		"1,1,the lock is dropped,high,astra,session,yes,fixed,2026-10-11,\n" +
		"1,1,a race,medium-high,astra,max,yes,fixed,10/11/2026,\n" +
		"1,1,a typo,low,astra,session,yes,fixed,2026-10-11,https://github.com/example/api\n" +
		"1,1,a slow scan,medium,astra,max,yes,fixed,2026-13-01,example/api\n"
	tables := tablesOf(t, reads, findings)
	entries := tallied(t, rosterOf(t, map[string]int{opus: 4, codex: 4, astra: 4}), tables,
		run(1, 10, 1, "merged", in("example/api", 1, opus)),
		run(2, 11, 1, "merged", in("example/app", 1, codex)))
	if r := newWork(t, entries, opus, 3); r.Builds != 1 || heldSaid(r) != "0 0 1 0 0, 0 left out" {
		t.Errorf("Opus's build, example/api's 1: %+v", r)
	}
	if r := entry(t, entries, astra).Reader; r == nil || len(r.Levels) != 0 {
		t.Errorf("Astra's summary: %+v", r)
	}
	shared := func(rel string, line int) string {
		return fmt.Sprintf("%s row %d: pr 1 is a pull request's number in more than one repository (example/api, example/app), so the row is matched to none of them and counts nowhere: give its repo, the path of the repository whose pull request it is", rel, line)
	}
	ofOne := "those numbered 1 are in example/api, example/app"
	if want := []string{
		ReadsFile + ` row 2: effort "session" places the read in no entry, so the ladder cannot count it`,
		ReadsFile + ` row 3: effort "" places the read in no entry, so the ladder cannot count it`,
		FindingsFile + ` row 4: effort "session" places the finding in no entry, so it is left out of its reader's findings by outcome and grade`,
		FindingsFile + ` row 5: date "2026-13-01" is no day, so it is left out of its reader's findings by outcome and grade alone`,
		shared(ReadsFile, 2), unmatchedOf(ReadsFile, 3, "https://github.com/example/api", 1, ofOne),
		shared(FindingsFile, 2), shared(FindingsFile, 3), unmatchedOf(FindingsFile, 4, "https://github.com/example/api", 1, ofOne),
	}; !slices.Equal(tables.LeftOut, want) {
		t.Errorf("left out:\n%s\nwant:\n%s", strings.Join(tables.LeftOut, "\n"), strings.Join(want, "\n"))
	}
}

// The match reads the project's own pull requests alone: another project's
// pull request 1, example/web's, in the machine's one index beside p's
// example/api's 1, leaves p's rows of pr 1 that give no repo matched to p's,
// its high and its low held, and none of them named.
func TestARowIsMatchedAmongItsOwnProjectsPullRequestsAlone(t *testing.T) {
	tables := tablesOf(t, readsHead+"1,astra,max,2026-10-11,1,0,0,yes\n", "pr,round,finding,grade\n1,1,the lock is dropped,high\n1,1,a typo,low\n")
	other := run(2, 11, 1, "merged", func(r *ticket.RunRecord) {
		in("example/web", 1, opus)(r)
		r.Project = "q"
	})
	entries := tallied(t, rosterOf(t, map[string]int{opus: 4, astra: 4}), tables, run(1, 10, 1, "merged", in("example/api", 1, opus)), other)
	if r := newWork(t, entries, opus, 3); r.Builds != 1 || heldSaid(r) != "1 0 0 0 1, 0 left out" {
		t.Errorf("Opus's build, p's example/api's 1: %+v", r)
	}
	if len(tables.LeftOut) != 0 {
		t.Errorf("left out: %q", tables.LeftOut)
	}
}

// The repo column is read by its name wherever the header puts it, last,
// first, or among the others, each the same, its cells trimmed and an empty
// one, or one of spaces, as none; a table without it reads every row as one
// of no repo, marked by its number alone.
func TestTheRepoColumnIsReadByItsNameInAnyPlace(t *testing.T) {
	readsHeader := []string{"pr", "reader", "effort", "date", "held_h", "held_mh", "held_m", "outcomes"}
	reads := [][]string{
		{"1", "astra", "max", "2026-10-11", "1", "0", "0", "yes"},
		{"1", "astra", "max", "2026-10-12", "0", "0", "1", ""},
		{"2", "astra", "max", "2026-10-13", "0", "0", "0", "yes"},
	}
	findingsHeader := []string{"pr", "finding", "grade"}
	findings := [][]string{{"1", "the lock is dropped", "high"}, {"2", "a typo", "low"}}
	// table is a CSV of header and rows, with a repo column at at, each row's
	// cell of it from repos.
	table := func(header []string, rows [][]string, repos []string, at int) string {
		var b strings.Builder
		b.WriteString(strings.Join(slices.Insert(slices.Clone(header), at, "repo"), ",") + "\n")
		for i, row := range rows {
			b.WriteString(strings.Join(slices.Insert(slices.Clone(row), at, repos[i]), ",") + "\n")
		}
		return b.String()
	}
	readRepos, findingRepos := []string{" example/api ", "example/app", ""}, []string{"example/app", "  "}
	last := tablesOf(t, table(readsHeader, reads, readRepos, len(readsHeader)), table(findingsHeader, findings, findingRepos, len(findingsHeader)))
	if got := []string{last.Reads[0].Repo, last.Reads[1].Repo, last.Reads[2].Repo, last.Findings[0].Repo, last.Findings[1].Repo}; !slices.Equal(got, []string{"example/api", "example/app", "", "example/app", ""}) {
		t.Errorf("the repos read %q", got)
	}
	if want := map[RepoPR]bool{{"example/api", 1}: true, {"example/app", 1}: false}; !reflect.DeepEqual(last.MarkedIn, want) || !reflect.DeepEqual(last.Marked, map[int]bool{2: true}) {
		t.Errorf("the marks %v by repo and %v by number alone", last.MarkedIn, last.Marked)
	}
	for _, at := range []int{0, 2} {
		if got := tablesOf(t, table(readsHeader, reads, readRepos, at), table(findingsHeader, findings, findingRepos, at)); !reflect.DeepEqual(got, last) {
			t.Errorf("repo at column %d read %+v; with it last %+v", at, got, last)
		}
	}
	none := tablesOf(t, readsHead+"1,astra,max,2026-10-11,1,0,0,yes\n1,astra,max,2026-10-12,0,0,1,\n", "pr,finding,grade\n1,the lock is dropped,high\n")
	if len(none.MarkedIn) != 0 || !reflect.DeepEqual(none.Marked, map[int]bool{1: false}) || none.Reads[0].Repo != "" || none.Findings[0].Repo != "" {
		t.Errorf("a table without repo: %+v", none)
	}
}

// The command's help says what a row's repo holds, how it matches a row to a
// pull request, in any letter case, what a row whose repo matches none counts
// for, and that a project of more than one repository writes it on every row.
func TestTheTallysHelpSaysWhatRepoHoldsAndWhenItIsWritten(t *testing.T) {
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	cmd, _, err := root.Find([]string{"tally"})
	if err != nil {
		t.Fatal(err)
	}
	help := words(cmd.Long)
	for _, want := range []string{
		"A row of either table names its pull request by pr and, where it gives one, repo: the path of the repository on its host as the pull request's address holds it, owner/name on GitHub.",
		"A row with a repo is matched to that repository's pull request of its number alone, in any letter case; where the project has no such pull request, the row marks none and holds its finding for none, counts for its reader as any other row does, and is named, with the repositories of the project's pull requests of its number, or that it has none.",
		"A row without one is matched to the project's pull request of its number where that number is one repository's; where it is more than one repository's, the row is left out of every count and mark, and named.",
		"A project with more than one repository, each numbering its pull requests from 1, writes repo on every row of both tables.",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("the help lacks %q:\n%s", want, cmd.Long)
		}
	}
}
