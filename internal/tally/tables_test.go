package tally

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
)

// readsHead is a reads.csv's header of the columns the tally reads.
const readsHead = "pr,reader,effort,date,held_h,held_mh,held_m,outcomes\n"

// A reads.csv opening with a byte-order mark, its header's names and its
// cells padded with spaces, and a short row ending after held_m, is read as
// written: outcomes of "yes " counts, trimmed, and "Yes" does not; in
// findings.csv, a found of "YES" does not count.
func TestTheTablesAreReadTrimmedAndByExactWords(t *testing.T) {
	reads := "\xef\xbb\xbf pr , reader , effort , date , held_h , held_mh , held_m , outcomes \n" +
		" 1 , astra , max , 2026-10-11 , 1 , 2 , 3 , yes \n" +
		"2,astra,max,2026-10-12,1,0,0\n" +
		"3,astra,max,2026-10-13,0,0,0,Yes\n"
	findings := "pr,finding,grade,reader,effort,found,outcome,date\n" +
		"1,a finding,high,astra,max,YES,fixed,2026-10-11\n" +
		"1,another,low,astra,max,yes,fixed,2026-10-11\n"
	tables := tablesOf(t, reads, findings)
	key := config.Key{Role: config.RoleInspector, Kind: config.KindReview, Harness: config.VendorCodex, Model: "gpt-6-astra", Effort: "max"}
	want := []Read{
		{Line: 2, Day: "2026-10-11", PR: 1, Reader: "astra", Key: key, Held: 6, Outcomes: true},
		{Line: 3, Day: "2026-10-12", PR: 2, Reader: "astra", Key: key, Held: 1},
		{Line: 4, Day: "2026-10-13", PR: 3, Reader: "astra", Key: key},
	}
	if !slices.Equal(tables.Reads, want) || len(tables.LeftOut) != 0 {
		t.Errorf("the reads %+v, left out %q; want %+v", tables.Reads, tables.LeftOut, want)
	}
	if len(tables.Marked) != 3 || !tables.Marked[1] || tables.Marked[2] || tables.Marked[3] {
		t.Errorf("the marks %v", tables.Marked)
	}
	if len(tables.Findings) != 2 || tables.Findings[0].Counted || !tables.Findings[1].Counted {
		t.Errorf("the findings %+v", tables.Findings)
	}
}

// astra-6.3's read and finding are taken as Codex's gpt-6.3-astra, and
// astra's still as gpt-6-astra, each at its row's effort.
func TestAstra63IsReadAsGPT63AstraAndAstraStillAsGPT6Astra(t *testing.T) {
	reads := readsHead +
		"1,astra,max,2026-12-14,1,0,0,yes\n" +
		"2,astra-6.3,high,2026-12-15,0,1,0,yes\n"
	findings := "pr,finding,grade,reader,effort,found,outcome,date\n" +
		"2,a race,medium-high,astra-6.3,high,yes,fixed,2026-12-15\n"
	tables := tablesOf(t, reads, findings)
	astra := config.Key{Role: config.RoleInspector, Kind: config.KindReview, Harness: config.VendorCodex, Model: "gpt-6-astra", Effort: "max"}
	astra63 := config.Key{Role: config.RoleInspector, Kind: config.KindReview, Harness: config.VendorCodex, Model: "gpt-6.3-astra", Effort: "high"}
	want := []Read{
		{Line: 2, Day: "2026-12-14", PR: 1, Reader: "astra", Key: astra, Held: 1, Outcomes: true},
		{Line: 3, Day: "2026-12-15", PR: 2, Reader: "astra-6.3", Key: astra63, Held: 1, Outcomes: true},
	}
	if !slices.Equal(tables.Reads, want) || len(tables.LeftOut) != 0 {
		t.Errorf("the reads %+v, left out %q; want %+v", tables.Reads, tables.LeftOut, want)
	}
	if len(tables.Findings) != 1 || !tables.Findings[0].Counted || tables.Findings[0].Key != astra63 {
		t.Errorf("astra-6.3's finding: %+v", tables.Findings)
	}
	if r := Readers["astra-6.3"]; r.Harness != config.VendorCodex || r.Model != "gpt-6.3-astra" {
		t.Errorf("astra-6.3 stands for %+v", r)
	}
}

// The readers' tables are each read as a regular file of one name, within
// 16 MiB: a reads.csv with a second name and a folder at reads.csv are
// refused, naming the table; a table of 16,777,216 bytes of good rows is
// read, and one of 16,777,217 refused.
func TestTheTablesAreReadAsRegularFilesOfOneNameWithin16MiB(t *testing.T) {
	const good = readsHead + "1,astra,max,2026-10-11,1,0,0,yes\n"
	// padded is reads.csv of one good row, a note of padding beside it, n
	// bytes whole.
	padded := func(n int) string {
		head, row := strings.TrimSuffix(readsHead, "\n")+",note\n", "1,astra,max,2026-10-11,1,0,0,yes,"
		return head + row + strings.Repeat("n", n-len(head)-len(row)-1) + "\n"
	}
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, studio, reads string)
		says   string
	}{
		{"a second name", func(t *testing.T, studio, reads string) {
			if err := os.Link(reads, filepath.Join(studio, "elsewhere.csv")); err != nil {
				t.Fatal(err)
			}
		}, "it has 2 names (hard links)"},
		{"a folder", func(t *testing.T, studio, reads string) {
			replaceWith(t, reads, func() error { return os.Mkdir(reads, 0o755) })
		}, "it is not a regular file"},
		{"16,777,216 bytes", func(t *testing.T, studio, reads string) { writeTable(t, reads, padded(16777216)) }, ""},
		{"16,777,217 bytes", func(t *testing.T, studio, reads string) { writeTable(t, reads, padded(16777217)) }, "it is 16777217 bytes, over the 16777216 allowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			studio := studioOf(t, good, "pr,finding,grade\n")
			tc.change(t, studio, filepath.Join(studio, filepath.FromSlash(ReadsFile)))
			tables, err := readTables(studio)
			if tc.says == "" {
				if err != nil || len(tables.Reads) != 1 || !tables.Reads[0].Outcomes {
					t.Errorf("a table at its bound: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "the studio's "+ReadsFile+": "+tc.says) {
				t.Errorf("refused %v; want it to say %q", err, tc.says)
			}
		})
	}
}

// writeTable writes text at path.
func writeTable(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// replaceWith removes the file at path and puts what put makes there.
func replaceWith(t *testing.T, path string, put func() error) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := put(); err != nil {
		t.Fatal(err)
	}
}

// A findings.csv that is missing is refused, and so are a header CSV cannot
// parse, a bare quote, and a row it cannot parse, each naming its file.
func TestAFindingsTableMissingOrUnparsedIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, findings string
		says           []string
	}{
		{"missing", "", []string{"the studio's " + FindingsFile + ": it cannot be opened as a plain file", "no such file"}},
		{"a header with a bare quote", "pr,fin\"ding,grade\n1,a finding,high\n", []string{"the studio's " + FindingsFile + ": its header: ", `bare "`}},
		{"a row with a bare quote", "pr,finding,grade\n1,a \"quoted\" finding,high\n", []string{"the studio's " + FindingsFile + ": ", "line 2", `bare "`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			studio := studioOf(t, readsHead, tc.findings)
			if tc.findings == "" {
				if err := os.Remove(filepath.Join(studio, filepath.FromSlash(FindingsFile))); err != nil {
					t.Fatal(err)
				}
			}
			_, err := readTables(studio)
			for _, said := range tc.says {
				if err == nil || !strings.Contains(err.Error(), said) {
					t.Errorf("refused %v; want it to say %q", err, said)
				}
			}
		})
	}
}

// Rows left out of the counts, each named: a read dated a day that does not
// exist, a read whose held_h is -1 or whose held_mh is x, a finding of a
// grade none of the five; a read of pull request 0 changes no pull request's
// mark, and a read left out that lacks outcomes yes leaves its pull
// request's medium-lows and lows not recorded.
func TestARowLeftOutIsNamedAndStillMarksItsPullRequest(t *testing.T) {
	reads := readsHead +
		"1,astra,max,2026-02-30,1,0,0,yes\n" +
		"2,astra,max,2026-10-12,-1,0,0,yes\n" +
		"3,astra,max,2026-10-13,0,x,0,yes\n" +
		"0,astra,max,2026-10-14,1,0,0,\n" +
		"5,astra,max,2026-10-15,1,0,0,yes\n"
	leftOut := "5,astra,max,2026-10-31T25:00:00Z,0,0,0,\n"
	findings := "pr,finding,grade\n1,a grade of its own,critical\n5,a low of 5,low\n"
	tables := tablesOf(t, reads+leftOut, findings)
	if want := []string{
		ReadsFile + ` row 2: date "2026-02-30" is no day`,
		ReadsFile + ` row 3: held_h "-1" is no count`,
		ReadsFile + ` row 4: held_mh "x" is no count`,
		ReadsFile + ` row 5: pr "0" is no pull request's number`,
		ReadsFile + ` row 7: date "2026-10-31T25:00:00Z" is no day`,
		FindingsFile + ` row 2: grade "critical" is none of high, medium-high, medium, medium-low, low`,
	}; !slices.Equal(tables.LeftOut, want) {
		t.Errorf("left out:\n%s\nwant:\n%s", strings.Join(tables.LeftOut, "\n"), strings.Join(want, "\n"))
	}
	if _, zero := tables.Marked[0]; zero || len(tables.Reads) != 1 || tables.Marked[5] || !tables.Marked[1] {
		t.Errorf("the reads %+v, the marks %v", tables.Reads, tables.Marked)
	}
	merged := run(5, 10, 5, "merged", nil)
	if p := entry(t, tallied(t, roster(t), tables, merged), opus).Pulls; p == nil || p.Held["low"] != 0 || p.Held[NotRecorded] != 1 {
		t.Errorf("pull request 5 with a read left out that lacks outcomes yes: %+v", p)
	}
	// Without that row, pull request 5's every read carries outcomes yes.
	tables = tablesOf(t, reads, findings)
	if p := entry(t, tallied(t, roster(t), tables, merged), opus).Pulls; p == nil || p.Held["low"] != 1 || p.Held[NotRecorded] != 0 {
		t.Errorf("pull request 5 with its one read marked: %+v", p)
	}
}

// A reason prints a table's text cut to 80 characters, "..." after it: a
// read's pr of 80 characters whole, one of 81 as its first 80 and "...";
// and a character that draws nothing as "?".
func TestAReasonPrintsTableTextCutTo80AndShown(t *testing.T) {
	eighty := strings.Repeat("7", 80)
	reads := readsHead +
		eighty + ",astra,max,2026-10-11,1,0,0,\n" +
		eighty + "8,astra,max,2026-10-11,1,0,0,\n" +
		"1,astra,max,2026-10" + string(rune(0x2028)) + "-01,1,0,0,\n"
	tables := tablesOf(t, reads, "pr,finding,grade\n")
	if want := []string{
		ReadsFile + ` row 2: pr "` + eighty + `" is no pull request's number`,
		ReadsFile + ` row 3: pr "` + eighty + `..." is no pull request's number`,
		ReadsFile + ` row 4: date "2026-10?-01" is no day`,
	}; !slices.Equal(tables.LeftOut, want) {
		t.Errorf("left out:\n%s\nwant:\n%s", strings.Join(tables.LeftOut, "\n"), strings.Join(want, "\n"))
	}
}
