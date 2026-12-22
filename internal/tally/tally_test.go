package tally

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	saasyrun "github.com/saasyville/saasy-cli/internal/run" // run is this file's fixture's
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// TestMain plants the daemon's retry table for the index's views, as main
// does: the tally reads a run's result and its gate returns by run's own
// verdict.
func TestMain(m *testing.M) {
	ticket.SetNoResult(saasyrun.NoResult)
	ticket.SetGateReturn(saasyrun.GateReturn)
	os.Exit(m.Run())
}

const (
	opus      = "builder;code;claudecode;claude-opus-5-5;xhigh"
	astra     = "inspector;review;codex;gpt-6-astra;max"
	fable     = "inspector;review;claudecode;claude-fable-5-1;high"
	opusMax   = "inspector;review;claudecode;claude-opus-5-5;max"
	opusXhigh = "inspector;review;claudecode;claude-opus-5-5;xhigh"
	headA     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	headB     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	digestA   = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
)

// roster is the fixture's roster: Opus's Builder, Astra's reader, and Opus's
// reader at xhigh at tier 4, Fable's reader and Opus's at max at tier 5, each
// since 2026-10-01.
func roster(t *testing.T) *charter.Roster {
	t.Helper()
	return rosterOf(t, map[string]int{opus: 4, astra: 4, fable: 5, opusMax: 5, opusXhigh: 4})
}

// rosterOf is a roster of each key given at its tier, each since 2026-10-01.
func rosterOf(t *testing.T, tiers map[string]int) *charter.Roster {
	t.Helper()
	var text strings.Builder
	for key, tier := range tiers {
		f := strings.Split(key, ";")
		fmt.Fprintf(&text, "[[entry]]\nrole = %q\nkind = %q\nharness = %q\nmodel = %q\neffort = %q\ntier = %d\nsince = 2026-10-01\nreason = \"a test's\"\nactive = true\nby = \"saasy\"\n\n", f[0], f[1], f[2], f[3], f[4], tier)
	}
	r, _, err := charter.ParseRoster([]byte(text.String()), time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// run is a real run of Opus's Builder on pull request pr, started on day of
// October 2026, its first try's gate passed, merged or closed by state.
func run(n int, day int, pr int, state string, change func(r *ticket.RunRecord)) *ticket.RunRecord {
	start := time.Date(2026, 10, day, 9, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	lines := 10
	r := &ticket.RunRecord{RunID: fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-%012d", n), SchemaVersion: ticket.SchemaVersion, Project: "p", Ticket: fmt.Sprintf("ex-%07x", n),
		RunEntry: ticket.BuilderEntry("code", "claudecode", "claude-opus-5-5", "xhigh"), Attempt: ticket.AttemptFirst, Status: ticket.StatusInReview,
		StartedAt: start, EndedAt: &end, CostUSD: 1, Machine: "host-a", Level: 3, Tier: 4, TicketVersion: 2, StudioCommit: headA, InputsDigest: digestA,
		BuilderPart: ticket.BuilderPart{Builder: "api", Gate: []ticket.GateResult{{Check: "test", Passed: true}}, BehaviourLines: &lines}}
	if pr > 0 {
		r.PRURL = fmt.Sprintf("https://github.com/o/api/pull/%d", pr)
	}
	switch state {
	case "merged":
		r.Status, r.MergedCommit, r.MergedHead, r.VerifiedCommit = ticket.StatusDone, headB, headA, headA
	case "closed":
		r.Status, r.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: "review", Reason: "closed"}
	}
	if change != nil {
		change(r)
	}
	return r
}

// shadowOf is a shadow of real run of, by web on Opus's entry.
func shadowOf(n int, of *ticket.RunRecord, change func(r *ticket.RunRecord)) *ticket.RunRecord {
	return run(n, of.StartedAt.Day(), 0, "", func(r *ticket.RunRecord) {
		r.Attempt, r.ShadowOf, r.Builder, r.Ticket, r.Status, r.StudioCommitEnd, r.InputsDigestEnd, r.Level = ticket.AttemptShadow, of.RunID, "web", of.Ticket, ticket.StatusDone, headA, digestA, of.Level
		if change != nil {
			change(r)
		}
	})
}

// fixture is the tally's index, with the fixture's runs, and its studio
// folder, with reads and findings.
func fixture(t *testing.T, reads, findings string) (*ticket.Index, string) {
	t.Helper()
	of := []*ticket.RunRecord{
		run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", nil), run(3, 12, 3, "merged", nil),
		run(4, 13, 4, "merged", func(r *ticket.RunRecord) { r.MergedHead = headB }),
		run(5, 14, 5, "merged", func(r *ticket.RunRecord) { r.MergedHead, r.BehaviourLines = "", nil }),
	}
	runs := append(of,
		run(6, 15, 6, "closed", nil),
		run(7, 16, 7, "merged", func(r *ticket.RunRecord) { r.Swapped = true }),
		run(8, 17, 8, "merged", func(r *ticket.RunRecord) { r.Level = 5 }),
		run(9, 18, 9, "", nil),
		run(10, 1, 10, "merged", func(r *ticket.RunRecord) { r.StartedAt = r.StartedAt.AddDate(0, -1, 0) }),
		shadowOf(11, of[0], nil),
		shadowOf(12, of[1], func(r *ticket.RunRecord) { r.TicketVersion = 3 }),
		shadowOf(13, of[2], func(r *ticket.RunRecord) { r.TicketVersion, r.InputsDigest, r.InputsDigestEnd = 0, "", "" }),
		shadowOf(14, of[3], func(r *ticket.RunRecord) { r.Swapped = true }),
		shadowOf(15, of[4], func(r *ticket.RunRecord) {
			r.Status, r.SessionEnd, r.Failure = ticket.StatusFailed, ticket.SessionServer, &ticket.RunFailure{Stage: "session", Reason: "the server ended it"}
		}),
		shadowOf(16, of[4], func(r *ticket.RunRecord) {
			r.StartedAt = r.StartedAt.Add(time.Hour)
			end := r.StartedAt.Add(30 * time.Minute)
			r.EndedAt = &end
		}),
	)
	return indexOf(t, runs...), studioOf(t, reads, findings)
}

// indexOf is an index holding runs.
func indexOf(t *testing.T, runs ...*ticket.RunRecord) *ticket.Index {
	t.Helper()
	ix, err := ticket.OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	for _, r := range runs {
		if err := ix.UpsertRun(r); err != nil {
			t.Fatal(err)
		}
	}
	return ix
}

// studioOf is a studio folder holding reads and findings.
func studioOf(t *testing.T, reads, findings string) string {
	t.Helper()
	studio := t.TempDir()
	for rel, text := range map[string]string{ReadsFile: reads, FindingsFile: findings} {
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

// readsCSV is reads.csv in the studio's shape: ten of Astra's reads in its
// window, holding a high, a medium-high, and three mediums between them, its
// later rows' medium-high cells empty as the older rows' are, and one before
// its window; three of Fable's, holding two highs; two of Opus's whose effort
// places them nowhere; the Opus pair on pull request 1, at max holding three
// and at xhigh one, and a round's read at xhigh holding one; and a row of
// pull requests 6+7.
func readsCSV() string {
	var b strings.Builder
	b.WriteString("pr,ticket,risk_level,read_kind,reader,tier,effort,found_h,found_m,found_l,held_h,held_m,held_l,unique_hm,tokens,minutes,audit,date,found_mh,found_ml,held_mh,held_ml\n")
	read := func(pr, kind, reader, effort, date string, h, m, mh string) {
		fmt.Fprintf(&b, "%s,ex-0000001,3,%s,%s,4,%s,%s,%s,0,%s,%s,0,0,1000,5,no,%s,%s,,%s,\n", pr, kind, reader, effort, h, m, h, m, date, mh, mh)
	}
	for pr := 1; pr <= 10; pr++ {
		h, m, mh := "0", "0", "0"
		switch pr {
		case 1:
			h = "1"
		case 3:
			mh = "1"
		case 2, 4, 5:
			m = "1"
		}
		if pr > 5 {
			mh = "" // an older row's
		}
		read(fmt.Sprint(pr), "first", "astra", "max", fmt.Sprintf("2026-10-%02d", 10+pr), h, m, mh)
	}
	read("40", "first", "astra", "max", "2026-09-20", "0", "3", "0")
	for pr, h := range []string{"1", "1", "0"} {
		read(fmt.Sprint(pr+1), "first", "fable-5.1", "high", fmt.Sprintf("2026-10-%02dT10:00:00Z", 11+pr), h, "0", "0")
	}
	read("2", "first", "opus-5.5", "session", "2026-10-12", "1", "0", "0")
	read("3", "first", "opus-5.5", "", "2026-10-12", "1", "0", "0")
	read("1", "first", "opus-5.5", "max", "2026-10-11", "1", "2", "0")
	read("1", "first", "opus-5.5", "xhigh", "2026-10-11", "1", "0", "0")
	read("1", "round", "opus-5.5", "xhigh", "2026-10-12", "0", "1", "")
	read("6+7", "first", "astra", "max", "2026-10-21", "1", "0", "0")
	return b.String()
}

// findingsCSV is findings.csv in the studio's shape: a high held on pull
// request 1 for its three readers, one row each, found by two; a high on 2, a
// medium-high on 3, and a medium on each of 1 to 5; and a medium of pull
// requests 6+7.
func findingsCSV() string {
	var b strings.Builder
	b.WriteString("pr,finding,grade,reader,effort,found\n")
	b.WriteString("1,the lock is dropped,high,astra,max,yes\n1,the lock is dropped,high,opus-5.5,max,yes\n1,the lock is dropped,high,fable-5.1,high,no\n")
	b.WriteString("2,a second high,high,fable-5.1,high,yes\n3,a medium-high,medium-high,astra,max,yes\n")
	for pr := 1; pr <= 5; pr++ {
		fmt.Fprintf(&b, "%d,a medium of %d,medium,astra,max,yes\n", pr, pr)
	}
	b.WriteString("6+7,a joint medium,medium,astra,max,yes\n")
	return b.String()
}

// entry is the tally's entry of key.
func entry(t *testing.T, entries []Entry, key string) Entry {
	t.Helper()
	for _, e := range entries {
		if e.Key == key {
			return e
		}
	}
	t.Fatalf("no entry %s in %+v", key, entries)
	return Entry{}
}

// Against fixture records and CSVs in the studio's tables' shapes, each entry
// with no window. Opus's Builder at tier 4: its builds of new work at level 3,
// merged and a closed one counted, one before its since among them, its
// measures (rounds, first tries, cost, time, behaviour lines with the one row
// of no count said, and an earlier head's beside the one that cannot be
// told), and one above its tier counted at its level, 5; a swapped one left
// out and named, and an open one not counted; no read carrying outcomes yes,
// every build is left out of its held findings and its clean first builds as
// incomplete. Its shadow tries at level 3: one as its real run counted, one
// skewed left out and named, one from before version 5 counted and named
// unknown, a swapped one left out, and one tried twice, its last try the
// result, the first left out and named and its cost counted. Each reader's reads at level 3, their
// risk_level, with no window and no move: Astra's eleven, the one before its
// since among them, ten of Opus's builds, another family's, and one of no
// build; Fable's three, of its own family's; Opus's at max one; and at xhigh
// one, its round's read, of no round column, being the same read and named in
// the summary's own list. Two rows of no entry's effort and the rows of pull
// requests 6+7 left out and named; a reader's name the table lacks named and
// left out of that reader's counts; and a table missing a column the tally
// reads refused, naming it. The tables hold none of the outcome columns, and
// read as before: every finding held, every build left out of its held
// findings, which the Builder's printout says, and no reader's metric resting
// on findings counting a read, nor any finding counted by outcome.
func TestTheTallyCountsEachEntrysReadsAndResults(t *testing.T) {
	ix, studio := fixture(t, readsCSV(), findingsCSV())
	tables, err := readTables(studio)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := ix.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	entries, err := Tally(t.Context(), conn, "p", &charter.Charter{Roster: roster(t)}, tables)
	if err != nil {
		t.Fatal(err)
	}
	b := entry(t, entries, opus).Builder
	// Pull requests 1 to 6 and 10, before its since, whose run, moved a month
	// back with its end kept, spans a month; no read carries outcomes yes, so
	// the seven are left out of the held findings as incomplete.
	if r := newWork(t, entries, opus, 3); r.Builds != 7 || r.Merged != 6 || r.Closed != 1 || r.Percentages[GateFirstTry].Count != 7 || heldSaid(r) != "0 0 0 0 0, 7 left out" || r.CostUSD != 7 || r.Minutes != 6*30+30*24*60+30 ||
		r.BehaviourLines != 60 || r.NoBehaviourLines != 1 || r.EarlierHeads != 1 || r.UnknownHeads != 1 || r.Percentages[CleanFirstBuilds].Of != 0 || r.Percentages[CleanFirstBuilds].LeftOut != 7 {
		t.Errorf("Opus's builds at level 3: %+v", r)
	}
	if r := newWork(t, entries, opus, 5); r.Builds != 1 {
		t.Errorf("Opus's build above its tier, at level 5: %+v", r)
	}
	if len(b.LeftOut) != 4 || !strings.Contains(b.LeftOut[0], "pull request 7 (ex-0000007): a run of it swapped its model") {
		t.Errorf("Opus's builds and tries left out: %q", b.LeftOut)
	}
	if len(b.Tries) != 1 {
		t.Fatalf("Opus's shadow tries: %+v", b.Tries)
	}
	s := b.Tries[0]
	if s.Level != 3 || s.Results != 3 || s.Percentages[ShadowGatePasses].Count != 3 || s.CostUSD != 4 || s.BehaviourLines != 30 || s.NoBehaviourLines != 0 || len(b.Unknown) != 1 {
		t.Errorf("Opus's shadow tries: %+v", s)
	}
	if left := strings.Join(b.LeftOut, "\n"); !strings.Contains(left, "000000000012 (ex-0000002): skewed by ticket_version") || !strings.Contains(left, "000000000014 (ex-0000004): it swapped its model") ||
		!strings.Contains(left, "000000000015 (ex-0000005): "+leftAgain.words()) || !strings.Contains(b.Unknown[0], "000000000013") {
		t.Errorf("Opus's shadow tries named: %q, %q", b.LeftOut, b.Unknown)
	}
	for _, c := range []struct {
		key                               string
		reads, own, other, noBuild, recon int
	}{
		{astra, 11, 0, 10, 1, 11},
		{fable, 3, 3, 0, 0, 3},
		{opusMax, 1, 1, 0, 0, 1},
		{opusXhigh, 1, 1, 0, 0, 1},
	} {
		r := entry(t, entries, c.key).Reader
		if r == nil || len(r.Levels) != 1 {
			t.Errorf("%s's summary: %+v", c.key, r)
			continue
		}
		l := r.Levels[0]
		if l.Level != 3 || l.Every.Reads != c.reads || l.Own.Reads != c.own || l.Other.Reads != c.other || l.NoBuild != c.noBuild || l.NoMaker != 0 {
			t.Errorf("%s's level: %+v", c.key, l)
		}
		recall, falses := l.Every.Percentages[RecallHighToMedium], l.Every.Percentages[FalseFindings]
		if recall.Of != 0 || recall.LeftOut != c.recon || recall.From != "" || falses.Of != 0 || falses.LeftOut != c.recon || found(l.Findings) != "" {
			t.Errorf("%s's metrics, from tables without outcomes or causes: %+v, %+v, found %q", c.key, recall, falses, found(l.Findings))
		}
	}
	if want := []omission{{file: ReadsFile, line: 20, why: sameRead, other: 19}}; !slices.Equal(tables.Summary.omitted, want) || len(tables.Summary.LeftOut) != 1 {
		t.Errorf("the summary's own list %+v, %q; want %+v", tables.Summary.omitted, tables.Summary.LeftOut, want)
	}
	var printed strings.Builder
	printReport(&printed, cli.Palette{}, &Report{Entries: entries})
	if !strings.Contains(printed.String(), "held 0 high, 0 medium-high, 0 medium, 0 medium-low, 0 low; 7 builds left out as incomplete, none counted\n") ||
		!holds(lineOf(blockOf(printed.String(), "level 3, new work"), "cost"), "$7.00") {
		t.Errorf("Opus's builds, printed:\n%s", printed.String())
	}
	for _, key := range []string{astra, fable, opusMax, opusXhigh} {
		block, _, _ := strings.Cut(printed.String()[strings.Index(printed.String(), "\n"+key+"  "):], "\n\n")
		rows, _, _ := strings.Cut(block, "\n  outcomes ")
		if strings.Contains(block, "window") || strings.Contains(rows, "held") || strings.Contains(block, "move") || strings.Contains(block, "results") {
			t.Errorf("%s's summary, printed with a window, a held count, or a move:\n%s", key, block)
		}
	}
	if left := strings.Join(tables.LeftOut, "\n"); len(tables.LeftOut) != 4 || !strings.Contains(left, ReadsFile+` row 16: effort "session" places the read in no entry`) ||
		!strings.Contains(left, ReadsFile+` row 17: effort "" places the read in no entry`) || !strings.Contains(left, ReadsFile+` row 21: pr "6+7" is no pull request's number`) ||
		!strings.Contains(left, FindingsFile+` row 12: pr "6+7" is no pull request's number`) {
		t.Errorf("the rows left out: %q", tables.LeftOut)
	}
	// The tally loads nothing into the connection, and nothing is in the
	// index's file.
	var temp, stored int
	if err := conn.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM temp.sqlite_master), (SELECT count(*) FROM main.sqlite_master WHERE name IN ('reads', 'findings', 'windows', 'entries'))`).Scan(&temp, &stored); err != nil || temp != 0 || stored != 0 {
		t.Errorf("after the tally: %d temporary objects, %d stored, %v", temp, stored, err)
	}

	_, studio = fixture(t, strings.Replace(readsCSV(), ",fable-5.1,", ",gemini-3,", 1), findingsCSV())
	if unknown, err := readTables(studio); err != nil || !names(unknown.LeftOut, ReadsFile, 13, `"gemini-3"`, "not a name the tally knows", "still another reader") ||
		len(unknown.Reads) != len(tables.Reads)-1 {
		t.Errorf("a reader's name the table lacks: %v, %q", err, unknown.LeftOut)
	}
	_, studio = fixture(t, readsCSV(), "pr,reader,severity,held\n1,astra,high,yes\n")
	if _, err := readTables(studio); err == nil || !strings.Contains(err.Error(), "the studio's "+FindingsFile+" has no finding column; the tally reads pr, finding, grade by name") {
		t.Errorf("a table missing a column the tally reads: %v", err)
	}
}

// The tally sums fix rounds over the pull requests whose every run was written
// where rounds count by the ticket, and says over how many of them, for a
// person and in JSON: one answered after a request for changes, one merged in
// its round 1, and one whose first run was written before, left out of both.
func TestTheTallyCountsFixRoundsOverPullRequestsWrittenAtVersion6(t *testing.T) {
	round := func(tk string, n int) func(r *ticket.RunRecord) {
		return func(r *ticket.RunRecord) { r.Ticket, r.Attempt, r.Round = tk, ticket.AttemptRound, n; later(r, 1) }
	}
	ix := indexOf(t,
		run(51, 20, 51, "", func(r *ticket.RunRecord) { r.Round = 1 }), run(151, 20, 51, "merged", round("ex-0000033", 2)),
		run(52, 20, 52, "merged", func(r *ticket.RunRecord) { r.Round = 1 }),
		run(53, 20, 53, "", func(r *ticket.RunRecord) { r.Written = ticket.RoundsVersion - 1 }), run(153, 20, 53, "merged", round("ex-0000035", 2)))
	conn, err := ix.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	entries, err := Tally(t.Context(), conn, "p", &charter.Charter{Roster: roster(t)}, &Tables{})
	if err != nil {
		t.Fatal(err)
	}
	p := newWork(t, entries, opus, 3)
	if p.Builds != 3 || p.FixRounds != 1 || p.FixRoundsOver != 2 {
		t.Fatalf("Opus's builds: %+v", p)
	}
	var printed strings.Builder
	printReport(&printed, cli.Palette{}, &Report{Entries: entries})
	raw, err := json.Marshal(p)
	if !strings.Contains(printed.String(), "builds         3 builds (3 merged, 0 closed)\n") || !holds(lineOf(printed.String(), "fix rounds"), "fix rounds 1 over 2 builds", "1 build left out as incomplete") ||
		err != nil || !strings.Contains(string(raw), `"fix_rounds":1,"fix_rounds_over":2`) {
		t.Errorf("the fix rounds, printed:\n%s\nas JSON: %s, %v", printed.String(), raw, err)
	}
}

// found says a reader's findings by outcome and grade, those not 0 in the
// order of Outcomes and Severities, and any outcome or grade missing.
func found(by map[string]map[string]int) string {
	var said []string
	for _, outcome := range Outcomes {
		for _, grade := range Severities {
			n, ok := by[outcome][grade]
			switch {
			case !ok:
				said = append(said, "no "+outcome+" "+grade)
			case n != 0:
				said = append(said, fmt.Sprintf("%s %s %d", outcome, grade, n))
			}
		}
	}
	if len(by) != len(Outcomes) {
		said = append(said, fmt.Sprintf("%d outcomes", len(by)))
	}
	return strings.Join(said, ", ")
}

// words is s with each run of white space one space.
func words(s string) string { return strings.Join(strings.Fields(s), " ") }

// findings.csv holds every finding at every grade, held or not, one row per
// reader of the diff, each of round 1 here. Opus's Builder's four pull
// requests: 1, every read of it marked outcomes yes, its held findings counted
// at all five grades, a held one and one of an empty outcome among them, and a
// wrong high, an intentional medium-high, and a wrong low in none; 2, partly
// marked, left out of the held findings as incomplete, an intentional high in
// no count, and a row of a reader's name the table lacks with no outcome read
// as before; 3, with no read, left out as incomplete, an undated medium, a
// mistyped outcome left out and named; and 4, its counted read marked and a
// read of effort session not, so left out as incomplete. The Builder's held
// findings say how many builds they left out, in the printout and the JSON.
// Each reader prints its findings by outcome and grade at its reads' level,
// 3, from the rows it found with an outcome, the outcome held among them: a
// row found not and one with an empty outcome not counted; one dated before
// its since counted, as a reader has no window; one with an outcome and no
// day, or a time that is no day, and one of effort session left out and
// named; and pull request 3's, of which reads.csv holds no read, named in the
// summary's own list as of no read. A row with an outcome and a reader's name
// the table lacks is named, and left out of that reader's counts.
func TestEachFindingsOutcomeIsCountedForItsReader(t *testing.T) {
	var reads strings.Builder
	reads.WriteString("pr,ticket,risk_level,read_kind,reader,tier,effort,found_h,found_m,found_l,held_h,held_m,held_l,unique_hm,tokens,minutes,audit,date,found_mh,found_ml,held_mh,held_ml,outcomes,round\n")
	for _, r := range [][]string{
		{"1", "astra", "max", "2026-10-11", "3", "0", "yes"},
		{"1", "fable-5.1", "high", "2026-10-11T10:00:00Z", "1", "0", "yes"},
		{"2", "astra", "max", "2026-10-12", "0", "2", "yes"},
		{"2", "opus-5.5", "xhigh", "2026-10-12", "1", "0", ""},
		{"4", "astra", "max", "2026-10-13", "0", "0", "yes"},
		{"4", "opus-5.5", "session", "2026-10-13", "0", "0", ""}, // row 7
		{"5", "astra", "max", "2026-10-14", "0", "0", ""},
		{"40", "astra", "max", "2026-09-20", "0", "0", "yes"},
	} {
		fmt.Fprintf(&reads, "%s,ex-0000001,3,first,%s,4,%s,%s,%s,0,%s,%s,0,0,1000,5,no,%s,0,0,0,0,%s,1\n", r[0], r[1], r[2], r[4], r[5], r[4], r[5], r[3], r[6])
	}
	rows := []string{"pr,finding,grade,reader,effort,found,outcome,date",
		"1,the lock is dropped,high,astra,max,yes,fixed,2026-10-11",
		"1,the lock is dropped,high,fable-5.1,high,no,fixed,2026-10-11",
		"1,a race that is not one,high,astra,max,yes,wrong,2026-10-11",
		"1,a race that is not one,high,fable-5.1,high,yes,wrong,2026-10-11T10:00:00Z", // row 5
		"1,a retry the design meant,medium-high,astra,max,yes,intentional,2026-10-11",
		"1,a retry the design meant,medium-high,fable-5.1,high,no,intentional,2026-10-11",
		"1,a slow scan,medium,astra,max,no,backlog,2026-10-11",
		"1,a slow scan,medium,fable-5.1,high,yes,backlog,2026-10-11",
		"1,a slow scan,medium,opus-5.5,session,yes,backlog,2026-10-11", // row 10
		"1,a hand-edited record,medium-low,astra,max,yes,dropped,2026-10-11",
		"1,a hand-edited record,medium-low,fable-5.1,high,no,dropped,2026-10-11",
		"1,a typo,low,astra,max,yes,fixed,2026-10-11",
		"1,a typo,low,fable-5.1,high,yes,fixed,2026-10-11",
		"1,a style nit,low,astra,max,yes,wrong,2026-10-11", // row 15
		"1,a style nit,low,fable-5.1,high,no,wrong,2026-10-11",
		"2,an old high,high,astra,max,yes,,",
		"2,an old high,high,opus-5.5,xhigh,no,,",
		"2,a missing check,high,opus-5.5,xhigh,yes,intentional,2026-10-12",
		"2,a missing check,high,astra,max,no,intentional,2026-10-12", // row 20
		"2,a low of 2,low,astra,max,yes,fixed,2026-10-12",
		"2,a low of 2,low,opus-5.5,xhigh,no,fixed,2026-10-12",
		"2,a note,low,gemini-3,high,yes,,",
		"3,a medium of 3,medium,astra,max,yes,dropped,2026-10-13",
		"3,an undated medium,medium,astra,max,yes,backlog,", // row 25
		"3,a mistyped outcome,medium,astra,max,yes,fixd,2026-10-13",
		"3,a low of 3,low,astra,max,yes,dropped,2026-10-13",
		"4,a wrong medium-high,medium-high,astra,max,yes,wrong,2026-10-13",
		"40,an old fixed high,high,astra,max,yes,fixed,2026-09-20",
		"4,a wrong medium-high,medium-high,opus-5.5,max,yes,wrong,10/13/2026", // row 30
		"4,a low of 4,low,astra,max,yes,fixed,2026-10-13",
		"1,a held one,medium,astra,max,yes,held,2026-10-11",
		"1,an unanswered one,medium-high,fable-5.1,high,no,,2026-10-11",
	}
	for i := range rows {
		if i == 0 {
			rows[i] += ",round"
		} else {
			rows[i] += ",1"
		}
	}
	findings := strings.Join(rows, "\n") + "\n"
	ix := indexOf(t, run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", nil), run(3, 12, 3, "closed", nil), run(4, 13, 4, "merged", nil))
	tables, err := readTables(studioOf(t, reads.String(), findings))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := ix.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	entries, err := Tally(t.Context(), conn, "p", &charter.Charter{Roster: roster(t)}, tables)
	if err != nil {
		t.Fatal(err)
	}
	// Held, pull request 1's alone: its fixed high; its empty outcome's
	// medium-high; its backlog medium and its held one; its dropped
	// medium-low; and its fixed low; 2, 3, and 4 left out as incomplete.
	p := newWork(t, entries, opus, 3)
	if p.Builds != 4 || heldSaid(p) != "1 1 2 1 1, 3 left out" || p.Held.From != "2026-10-10" {
		t.Errorf("Opus's builds: %+v", p)
	}
	for _, c := range []struct {
		key, found string
		reads      int
	}{
		{astra, "fixed high 2, fixed low 3, dropped medium-low 1, held medium 1, wrong high 1, wrong medium-high 1, wrong low 1, intentional medium-high 1", 5},
		{fable, "fixed low 1, backlog medium 1, wrong high 1", 1},
		{opusXhigh, "intentional high 1", 1},
	} {
		r := entry(t, entries, c.key).Reader
		if r == nil || len(r.Levels) != 1 || r.Levels[0].Level != 3 || found(r.Levels[0].Findings) != c.found || r.Levels[0].Every.Reads != c.reads {
			t.Errorf("%s's summary: %+v", c.key, r)
		}
	}
	if r := entry(t, entries, opusMax).Reader; r == nil || len(r.Levels) != 0 {
		t.Errorf("Opus's at max, of no read: %+v", r)
	}
	if want := []omission{{file: FindingsFile, line: 24, why: noRead}, {file: FindingsFile, line: 27, why: noRead}}; !slices.Equal(tables.Summary.omitted, want) {
		t.Errorf("the summary's own list %+v; want %+v", tables.Summary.omitted, want)
	}
	notByOutcome := "left out of its reader's findings by outcome and grade alone"
	for _, c := range []struct {
		rel   string
		line  int
		facts []string
	}{
		{ReadsFile, 7, []string{`effort "session"`, "no entry", "cannot count it"}},
		{FindingsFile, 10, []string{`effort "session"`, "no entry", notByOutcome}},
		{FindingsFile, 25, []string{`date ""`, "no day", notByOutcome}},
		{FindingsFile, 26, []string{`outcome "fixd"`, "none of " + strings.Join(Outcomes, ", ")}},
		{FindingsFile, 30, []string{`date "10/13/2026"`, "no day", notByOutcome}},
	} {
		if !names(tables.LeftOut, c.rel, c.line, c.facts...) {
			t.Errorf("%s row %d not named with %q:\n%s", c.rel, c.line, c.facts, strings.Join(tables.LeftOut, "\n"))
		}
	}
	if len(tables.LeftOut) != 5 || !slices.Contains(Outcomes, "held") {
		t.Errorf("the rows left out:\n%s", strings.Join(tables.LeftOut, "\n"))
	}

	var printed strings.Builder
	printReport(&printed, cli.Palette{}, &Report{Entries: entries})
	if !strings.Contains(words(printed.String()), "held 1 high, 1 medium-high, 2 medium, 1 medium-low, 1 low; 3 builds left out as incomplete, counted from 2026-10-10") ||
		!holds(lineOf(blockOf(printed.String(), "level 3, new work"), "cost"), "$4.00") {
		t.Errorf("Opus's builds, printed:\n%s", printed.String())
	}
	block := printed.String()[strings.Index(printed.String(), "\n"+astra+"  tier "):]
	block, _, _ = strings.Cut(strings.TrimLeft(block, "\n"), "\n\n")
	if _, outcomes, _ := strings.Cut(block, "\n  outcomes "); words(outcomes) != words(`what it found at level 3, by outcome:
		fixed 2 high, 0 medium-high, 0 medium, 0 medium-low, 3 low
		backlog 0 high, 0 medium-high, 0 medium, 0 medium-low, 0 low
		dropped 0 high, 0 medium-high, 0 medium, 1 medium-low, 0 low
		held 0 high, 0 medium-high, 1 medium, 0 medium-low, 0 low
		wrong 1 high, 1 medium-high, 0 medium, 0 medium-low, 1 low
		intentional 0 high, 1 medium-high, 0 medium, 0 medium-low, 0 low`) || !strings.Contains(block, "\n  level 3\n  every read     5 reads\n") {
		t.Errorf("Astra's summary, printed:\n%s", block)
	}
	pulls, _ := json.Marshal(p)
	reader, _ := json.Marshal(entry(t, entries, astra).Reader)
	if !strings.Contains(string(pulls), `"held":{"by_grade":{"high":1,"low":1,"medium":2,"medium-high":1,"medium-low":1},`) || !strings.Contains(string(pulls), `"comparison":{"high":0,"low":0,"medium":0,"medium-high":0,"medium-low":0},"left_out":3,"from":"2026-10-10"}`) ||
		!strings.Contains(string(reader), `"own_past":[{"metric":"recall-high-to-medium","standing":"","early":false,"no_evaluation":true,"undated":0},{"metric":"false-findings","standing":"","early":false,"no_evaluation":true,"undated":0}],"findings":{"backlog":{"high":0,"low":0,"medium":0,"medium-high":0,"medium-low":0},`) {
		t.Errorf("the JSON: %s\n%s", pulls, reader)
	}

	unknown := strings.Replace(findings, ",fable-5.1,high,yes,wrong,", ",gemini-3,high,yes,wrong,", 1)
	named, err := readTables(studioOf(t, reads.String(), unknown))
	if err != nil || !names(named.LeftOut, FindingsFile, 5, `"gemini-3"`, "not a name the tally knows", "left out of its reader's findings by outcome and grade alone") ||
		named.Findings[3].Line != 5 || named.Findings[3].Counted || named.Findings[3].Held {
		t.Errorf("a row with an outcome and a reader's name the table lacks: %v, %q", err, named.LeftOut)
	}
}

// Sonnet 5.5's rows, a reader the table names and no entry of the roster
// holds, are read and not refused, and count for their pull request alone.
// Its read at high, pull request 2's one read, carries outcomes yes, so 2's
// held findings count; of its findings on 2, each found with an outcome, the
// fixed high and the backlog low are held for 2, and the wrong medium is not.
// Neither its read nor its findings count for any reader's entry, Fable's at
// high, of the same harness and effort, among them, in the readers' summary
// at their level. The tally names them as of no roster entry:
// TestTheTallyNamesSonnetsReadAndFindingAsOfNoRosterEntry.
func TestSonnetsReadAndFindingsCountForTheirPullRequestAlone(t *testing.T) {
	const sonnet = "inspector;review;claudecode;claude-sonnet-5-5;high"
	reads := "pr,round,reader,effort,date,held_h,held_mh,held_m,outcomes,risk_level\n" +
		"1,1,astra,max,2026-10-11,1,0,0,yes,3\n" +
		"2,1,sonnet-5.5,high,2026-10-12,1,0,1,yes,3\n"
	findings := "pr,round,finding,grade,reader,effort,found,outcome,date\n" +
		"1,1,the lock is dropped,high,astra,max,yes,fixed,2026-10-11\n" +
		"2,1,a race,high,sonnet-5.5,high,yes,fixed,2026-10-12\n" +
		"2,1,a slow scan,medium,sonnet-5.5,high,yes,wrong,2026-10-12\n" +
		"2,1,a typo,low,sonnet-5.5,high,yes,backlog,2026-10-12\n"
	tables, err := readTables(studioOf(t, reads, findings))
	if err != nil {
		t.Fatalf("Sonnet's rows refused: %v", err)
	}
	if len(tables.Reads) != 2 || tables.Reads[1].Reader != "sonnet-5.5" || tables.Reads[1].Key.String() != sonnet || tables.Reads[1].PR != 2 ||
		!tables.Marked[2] || len(tables.LeftOut) != 0 {
		t.Errorf("the reads %+v, the marks %v, left out %q", tables.Reads, tables.Marked, tables.LeftOut)
	}
	if len(tables.Findings) != 4 {
		t.Fatalf("the findings %+v", tables.Findings)
	}
	for i, held := range []bool{true, false, true} {
		if f := tables.Findings[i+1]; !f.Counted || f.Key.String() != sonnet || f.Held != held {
			t.Errorf("Sonnet's finding %q: %+v", f.Finding, f)
		}
	}
	listed := roster(t)
	for _, e := range listed.Entries {
		if e.Key.String() == sonnet {
			t.Fatalf("the roster holds %s", sonnet)
		}
	}
	entries := tallied(t, listed, tables, run(1, 10, 1, "merged", nil), run(2, 11, 2, "merged", nil))
	// Held: pull request 1's high, and 2's high and low, counted by Sonnet's
	// mark.
	if r := newWork(t, entries, opus, 3); r.Builds != 2 || heldSaid(r) != "2 0 0 0 1, 0 left out" {
		t.Errorf("Opus's builds: %+v", r)
	}
	if r := entry(t, entries, astra).Reader; r == nil || len(r.Levels) != 1 || r.Levels[0].Every.Reads != 1 || found(r.Levels[0].Findings) != "fixed high 1" ||
		r.Levels[0].Every.Percentages[RecallHighToMedium].LeftOut != 0 {
		t.Errorf("Astra's summary: %+v", r)
	}
	for _, key := range []string{fable, opusMax, opusXhigh} {
		if r := entry(t, entries, key).Reader; r == nil || len(r.Levels) != 0 {
			t.Errorf("%s's summary: %+v", key, r)
		}
	}
	// Sonnet's read makes no entry: the entries are the roster's, each once.
	var keys, rostered []string
	for _, e := range entries {
		keys = append(keys, e.Key)
	}
	for _, e := range listed.Entries {
		rostered = append(rostered, e.Key.String())
	}
	slices.Sort(keys)
	slices.Sort(rostered)
	if !slices.Equal(keys, rostered) || slices.Contains(keys, sonnet) {
		t.Errorf("the entries %q; the roster's %q", keys, rostered)
	}
}

// A finding's outcome cell is read once into its outcome, by its exact words,
// an empty cell none: whether a finding of it is held, every outcome but wrong
// and intentional, none among them; and whether a row of round comparison of
// it is settled, counted as a finding of its pull request, every outcome but
// held and none, which count in the paired findings alone. Any other words
// are refused, and each outcome's word is its cell's.
func TestAFindingsOutcomeIsReadOnceIntoItsClass(t *testing.T) {
	for _, c := range []struct {
		cell          string
		want          Outcome
		held, settled bool
	}{
		{"", OutcomeNone, true, false},
		{"fixed", OutcomeFixed, true, true},
		{"backlog", OutcomeBacklog, true, true},
		{"dropped", OutcomeDropped, true, true},
		{"held", OutcomeHeld, true, false},
		{"wrong", OutcomeWrong, false, true},
		{"intentional", OutcomeIntentional, false, true},
	} {
		got, ok := outcomeOf(c.cell)
		if !ok || got != c.want || got.held() != c.held || got.settled() != c.settled || got.String() != c.cell {
			t.Errorf("outcome %q: %d, %v, held %v, settled %v, word %q; want %d, held %v, settled %v", c.cell, got, ok, got.held(), got.settled(), got.String(), c.want, c.held, c.settled)
		}
	}
	for _, cell := range []string{"fixd", "Fixed", "held ", "none", "settled", "yes"} {
		if got, ok := outcomeOf(cell); ok {
			t.Errorf("outcome %q read as %d", cell, got)
		}
	}
	if len(Outcomes) != int(OutcomeIntentional) {
		t.Errorf("%d words of outcomes, %d outcomes", len(Outcomes), OutcomeIntentional)
	}
}

// The command's help names each outcome and which are held, held among them,
// the read's mark and the complete rows it makes, the five grades, and a
// reader's findings by outcome and grade at each level.
func TestTheTallysHelpNamesEachOutcome(t *testing.T) {
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	cmd, _, err := root.Find([]string{"tally"})
	if err != nil {
		t.Fatal(err)
	}
	help := words(cmd.Long)
	for _, want := range []string{"each with its outcome", "fixed, backlog, dropped, and held are held, and so is an empty outcome", "wrong and intentional are not held, and are left out of every held count",
		"any other outcome leaves its row out, named", "(high, medium-high, medium, medium-low, and low)",
		"at each level", "by outcome and grade", "(found yes) with an outcome"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help lacks %q:\n%s", want, cmd.Long)
		}
	}
	if sentenceHolding(help, "take a build only when", "every read of its pull request carries outcomes yes", "the read's mark", "readers wrote their findings", "at every grade", "with their outcomes") == "" {
		t.Errorf("no sentence of the help says a read's outcomes mark and the builds it lets count:\n%s", cmd.Long)
	}
}

// The readers' rows and the Chief's checks are read from the studio's
// results/reviewers/, the comparisons from its results/builders/, and the
// evaluations' records from its results/evaluations/, and the command's help
// names the four tables, read as they stand, the evaluations' folder, and the
// tier criteria's page it never reads, by their paths in the studio.
func TestTheTallyReadsTheReadersRowsAtTheirPathsInTheStudio(t *testing.T) {
	studio := t.TempDir()
	for rel, text := range map[string]string{"results/reviewers/reads.csv": readsCSV(), "results/reviewers/findings.csv": findingsCSV(),
		"results/reviewers/chief-checks.csv": "pr,round,result\n1,1,passed\n", "results/builders/comparisons.csv": "ticket,pr,level,builder,preferred\nex-0000001,1,3,web,\n",
		"results/evaluations/2026-12-20-the-first.md": "# an evaluation\n"} {
		path := filepath.Join(studio, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tables, err := readTables(studio)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables.Reads) == 0 || len(tables.Findings) == 0 || len(tables.Checks) != 1 || len(tables.Comparisons) != 1 || len(tables.Missing) != 0 {
		t.Errorf("read %d reads, %d findings, %d checks, and %d comparisons from the studio, %q missing", len(tables.Reads), len(tables.Findings), len(tables.Checks), len(tables.Comparisons), tables.Missing)
	}
	if ev, unread, err := readEvaluations(studio); err != nil || ev.Day != "2026-12-20" || !slices.Equal(ev.Names, []string{"2026-12-20-the-first.md"}) || len(unread) != 0 {
		t.Errorf("the evaluations read from the studio: %+v, %q, %v", ev, unread, err)
	}
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	cmd, _, err := root.Find([]string{"tally"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd.Long, "\n\nresults/reviewers/findings.csv holds every finding at every grade (high, medium-high,\n") {
		t.Errorf("the help's findings.csv paragraph:\n%s", cmd.Long)
	}
	// The sentence that names the four tables says they are read as they
	// stand, for this run alone, and never stored; the two before its "which
	// must be there" are the ones that must be, and the two after it the ones
	// read as empty when missing.
	four := sentenceHolding(words(cmd.Long), "four tables")
	required, optional, split := strings.Cut(four, "which must be there")
	if !split || !holds(four, "read as they stand", "for this run alone", "never stored in the index") || !holds(required, "results/reviewers/reads.csv", "results/reviewers/findings.csv") ||
		strings.Contains(required, "chief-checks.csv") || strings.Contains(required, "comparisons.csv") ||
		!holds(optional, "results/reviewers/chief-checks.csv", "results/builders/comparisons.csv", "read as empty when it is missing") {
		t.Errorf("the help's sentence of the four tables: %q", four)
	}
	for _, together := range [][]string{
		{"groups the rows of", "results/builders/comparisons.csv", "by ticket and builder"},
		{"round 1 row of", "results/reviewers/chief-checks.csv", "passed or none"},
		{"paired findings", "the lead's pull request in", "results/reviewers/findings.csv"},
		{"lists the names", "in the studio's", "results/evaluations/", "never opening a file there", "the last evaluation"},
		{"an evaluation is recorded by a file", "in the studio's", "results/evaluations/"},
	} {
		if sentenceHolding(words(cmd.Long), together...) == "" {
			t.Errorf("no sentence of the help holds all of %q:\n%s", together, cmd.Long)
		}
	}
	if help := words(cmd.Long); !holds(help, "the tier criteria in the studio's blueprints/criteria/tiers.md", "never reads", "stay in results/reviewers/ and results/builders/.", "It changes no file") {
		t.Errorf("the help names not the tier criteria's page or the rows' folders:\n%s", cmd.Long)
	}
}

// The tally sums a Builder's runs on a subscription account's plan, at API
// rates, apart from its money, for its pull requests and its shadows, and
// says the equivalent beside the money, never added to it.
func TestTheTallySumsAPlansEquivalentApartFromMoney(t *testing.T) {
	plan := func(r *ticket.RunRecord) {
		r.Account, r.Server, r.CostUSD = &ticket.RunAccount{Name: "plan", Kind: "subscription"}, "openai", 3
	}
	keyed := run(51, 20, 51, "merged", func(r *ticket.RunRecord) {
		r.Account, r.CostUSD = &ticket.RunAccount{Name: "keyed", Kind: "api_key"}, 2
	})
	planned := run(52, 21, 52, "merged", plan)
	ix := indexOf(t, keyed, planned, shadowOf(53, keyed, plan))
	conn, err := ix.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	entries, err := Tally(t.Context(), conn, "p", &charter.Charter{Roster: roster(t)}, &Tables{})
	if err != nil {
		t.Fatal(err)
	}
	b := entry(t, entries, opus).Builder
	if p := newWork(t, entries, opus, 3); p.Builds != 2 || p.CostUSD != 2 || p.EquivalentUSD != 3 || len(b.Tries) != 1 || b.Tries[0].Results != 1 || b.Tries[0].CostUSD != 0 || b.Tries[0].EquivalentUSD != 3 {
		t.Fatalf("the sums: %+v, %+v", p, b.Tries)
	}
	var out strings.Builder
	printReport(&out, cli.Palette{}, &Report{Project: "p", Entries: entries})
	work, tries := blockOf(out.String(), "level 3, new work"), blockOf(out.String(), "level 3, shadow tries")
	for _, c := range []struct{ block, line, want string }{
		{work, "cost", "cost $2.00, and $3.00 at API rates on a plan, an equivalent and never money;"},
		{work, "minutes", "minutes 60.0;"},
		{tries, ShadowGatePasses, "shadow-gate-passes 1 of 1 (100.0%);"},
		{tries, "cost", "cost $0.00, and $3.00 at API rates on a plan, an equivalent and never money;"},
	} {
		if !strings.HasPrefix(lineOf(c.block, c.line), c.want) {
			t.Errorf("the tally lacks %q:\n%s", c.want, out.String())
		}
	}
}

// The tally sums a Builder's runs on the two plan kinds since removed,
// claude and chatgpt, as equivalents apart from money, as a subscription
// account's are, and a run whose record names no account as money; its help
// says both.
func TestTheTallySumsTheRemovedPlanKindsAsEquivalents(t *testing.T) {
	on := func(kind string, usd float64) func(r *ticket.RunRecord) {
		return func(r *ticket.RunRecord) {
			r.Account, r.CostUSD = &ticket.RunAccount{Name: "plan", Kind: kind}, usd
		}
	}
	claude := run(61, 20, 61, "merged", on("claude", 3))
	chatgpt := run(62, 21, 62, "merged", func(r *ticket.RunRecord) {
		on("chatgpt", 4)(r)
		r.Server = "openai"
	})
	unnamed := run(63, 22, 63, "merged", func(r *ticket.RunRecord) { r.Account, r.CostUSD = nil, 2 })
	ix := indexOf(t, claude, chatgpt, unnamed, shadowOf(64, claude, on("chatgpt", 5)))
	conn, err := ix.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	entries, err := Tally(t.Context(), conn, "p", &charter.Charter{Roster: roster(t)}, &Tables{})
	if err != nil {
		t.Fatal(err)
	}
	b := entry(t, entries, opus).Builder
	if p := newWork(t, entries, opus, 3); p.Builds != 3 || p.CostUSD != 2 || p.EquivalentUSD != 7 || len(b.Tries) != 1 || b.Tries[0].Results != 1 || b.Tries[0].CostUSD != 0 || b.Tries[0].EquivalentUSD != 5 {
		t.Fatalf("the sums: %+v, %+v", p, b.Tries)
	}
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	cmd, _, err := root.Find([]string{"tally"})
	if err != nil {
		t.Fatal(err)
	}
	help := words(cmd.Long)
	for _, want := range []string{"of the plan kinds since removed, claude and chatgpt", "a run whose record names no account, its kind unknown, is counted as money"} {
		if !strings.Contains(help, want) {
			t.Errorf("the tally's help lacks %q", want)
		}
	}
}

// later is r moved hours on, its end with it.
func later(r *ticket.RunRecord, hours int) {
	r.StartedAt = r.StartedAt.Add(time.Duration(hours) * time.Hour)
	end := r.StartedAt.Add(30 * time.Minute)
	r.EndedAt = &end
}

// failedAt makes r a failure at stage, its gate none, with its session's end.
func failedAt(r *ticket.RunRecord, stage, end, cause string) {
	r.Status, r.SessionEnd, r.Failure, r.Gate = ticket.StatusFailed, end, &ticket.RunFailure{Stage: stage, Reason: "it failed", Cause: cause}, []ticket.GateResult{}
}

// A run's result is judged by the daemon's retry table, run's own, through
// the index's views. Opus's Builder's pull requests, each a first try that
// failed and a run again that merged: a first run the machine cut short at a
// restart, and a run whose process was gone before its commit was verified,
// each sent again, no first try, the run after it the first; a run the vendor
// ended on a refused login, by the table's account row, no first try either,
// the passing run after it the first; a Codex turn the server ended with no
// failure upstream, the work's own by the table, and a gate failed on the
// work's own checks, each a failed first try; every run's cost and time
// counted. Its shadows: a try sent again whose next try has not started, left
// out and named, no result; a try sent again and its next try skewed, both
// left out, neither's cost or time counted; a try sent again and its next
// try's gate passed, the result, both tries' cost and time counted; a try
// failed at its gate on the work's own checks, the result, no gate pass; and
// a try the vendor ended on a refused account, no result, left out and named
// for it, its cost not counted.
func TestAResultIsJudgedByTheRetryTable(t *testing.T) {
	ix, err := ticket.OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	// pull is a first try of n failed as change makes it, and its run again
	// an hour later, merged as pull request pr.
	pull := func(n, pr int, change func(r *ticket.RunRecord)) (*ticket.RunRecord, *ticket.RunRecord) {
		first := run(n, 20, 0, "", change)
		again := run(n+100, 20, pr, "merged", func(r *ticket.RunRecord) { r.Ticket, r.Attempt = first.Ticket, ticket.AttemptAgain; later(r, 1) })
		return first, again
	}
	restart, merged31 := pull(31, 31, func(r *ticket.RunRecord) {
		failedAt(r, saasyrun.StageSession, ticket.SessionInterrupt, ticket.CauseInterrupt)
	})
	gone, merged32 := pull(32, 32, func(r *ticket.RunRecord) { failedAt(r, saasyrun.StageRun, "", "") })
	refused, merged33 := pull(33, 33, func(r *ticket.RunRecord) {
		failedAt(r, saasyrun.StageSession, ticket.SessionServer, "")
		r.Outcome, r.TerminalReason, r.APIError = "success", "api_error", "authentication_failed"
	})
	turn, merged34 := pull(34, 34, func(r *ticket.RunRecord) {
		failedAt(r, saasyrun.StageSession, ticket.SessionServer, "")
		r.Outcome = "turn_failed"
	})
	gated, merged36 := pull(36, 36, func(r *ticket.RunRecord) {
		failedAt(r, saasyrun.StageGate, ticket.SessionSuccess, "")
		r.VerifiedCommit, r.Pushed, r.Gate = headA, true, []ticket.GateResult{{Check: "test", Passed: false, Mend: ticket.MendWork}}
	})
	runs := []*ticket.RunRecord{restart, merged31, gone, merged32, refused, merged33, turn, merged34, gated, merged36,
		shadowOf(41, merged31, func(r *ticket.RunRecord) {
			failedAt(r, saasyrun.StageSession, ticket.SessionInterrupt, ticket.CauseInterrupt)
		}),
		shadowOf(42, merged32, func(r *ticket.RunRecord) { failedAt(r, saasyrun.StageSession, ticket.SessionServer, "") }),
		shadowOf(43, merged32, func(r *ticket.RunRecord) { r.TicketVersion = 3; later(r, 2) }),
		shadowOf(44, merged36, func(r *ticket.RunRecord) { failedAt(r, saasyrun.StageLaunch, "", "") }),
		shadowOf(45, merged36, func(r *ticket.RunRecord) { later(r, 2) }),
		shadowOf(46, merged34, func(r *ticket.RunRecord) {
			failedAt(r, saasyrun.StageGate, ticket.SessionSuccess, "")
			r.Gate = []ticket.GateResult{{Check: "test", Passed: false, Mend: ticket.MendWork}}
		}),
		shadowOf(47, merged33, func(r *ticket.RunRecord) {
			failedAt(r, saasyrun.StageSession, ticket.SessionServer, "")
			r.Outcome, r.APIError = "success", "billing_error"
		}),
	}
	for _, r := range runs {
		if err := ix.UpsertRun(r); err != nil {
			t.Fatal(err)
		}
	}
	// The table is run's own: each try the fixture says is sent again, or
	// refused its login or account, is so by it, and no other.
	for _, r := range runs {
		want := ""
		switch {
		case r == restart || r == gone || strings.HasSuffix(r.RunID, "41") || strings.HasSuffix(r.RunID, "42") || strings.HasSuffix(r.RunID, "44"):
			want = ticket.NoResultAgain
		case r == refused || strings.HasSuffix(r.RunID, "47"):
			want = ticket.NoResultAccount
		}
		if got := saasyrun.NoResult(r); got != want {
			t.Errorf("run %s: no result %q by run's table, want %q", r.RunID, got, want)
		}
	}
	conn, err := ix.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	entries, err := Tally(t.Context(), conn, "p", &charter.Charter{Roster: roster(t)}, &Tables{})
	if err != nil {
		t.Fatal(err)
	}
	b := entry(t, entries, opus).Builder
	if p := newWork(t, entries, opus, 3); p.Builds != 5 || p.Merged != 5 || p.Percentages[GateFirstTry].Count != 3 || p.CostUSD != 10 || p.Minutes != 300 {
		t.Errorf("Opus's builds: %+v", p)
	}
	if len(b.Tries) != 1 {
		t.Fatalf("Opus's shadow tries: %+v", b.Tries)
	}
	s := b.Tries[0]
	if s.Results != 2 || s.Percentages[ShadowGatePasses].Count != 1 || s.CostUSD != 3 || s.Minutes != 90 || s.BehaviourLines != 20 || s.NoBehaviourLines != 0 || len(b.Unknown) != 0 {
		t.Errorf("Opus's shadow tries: %+v", s)
	}
	left := strings.Join(b.LeftOut, "\n")
	for _, want := range []string{"000000000041 (ex-000001f): " + leftAgain.words(), "000000000042 (ex-0000020): " + leftAgain.words(),
		"000000000043 (ex-0000020): skewed by ticket_version", "000000000044 (ex-0000024): " + leftAgain.words(), "000000000047 (ex-0000021): " + leftAccount.words()} {
		if !strings.Contains(left, want) {
			t.Errorf("Opus's shadow tries left out: %q, want %q", b.LeftOut, want)
		}
	}
	if len(b.LeftOut) != 5 {
		t.Errorf("Opus's builds and shadow tries left out: %q", b.LeftOut)
	}
}

// A shadow's result through the tally is its chosen end, of the Builder its
// ticket is graded by: a try capped, a later run that committed nothing on
// its commit, and a gate judged again that took the capped commit up and
// passed, the capped try the result with that gate's pass, the run passed
// over and the gate no try, each named for it; and after the ticket's mark
// moved, the Builder it names now gives its result, the earlier Builder's try
// left out and named for it.
func TestAShadowsResultIsItsChosenEndOfItsGradedBuilder(t *testing.T) {
	ix, err := ticket.OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	merged := run(51, 20, 51, "merged", nil)
	capped := shadowOf(52, merged, func(r *ticket.RunRecord) {
		r.Status, r.SessionEnd, r.Outcome, r.VerifiedCommit, r.Pushed, r.Gate, r.BehaviourLines = ticket.StatusBlocked, ticket.SessionCap, "error_max_turns", headA, true, []ticket.GateResult{}, nil
	})
	empty := shadowOf(53, merged, func(r *ticket.RunRecord) {
		failedAt(r, saasyrun.StageCollect, ticket.SessionSuccess, "")
		r.ShadowContinues, r.ContinuedCommit, r.BehaviourLines = capped.RunID, headA, nil
		later(r, 1)
	})
	judged := shadowOf(54, merged, func(r *ticket.RunRecord) {
		r.Continues, r.ShadowContinues, r.VerifiedCommit, r.Pushed = capped.RunID, empty.RunID, headA, true
		later(r, 2)
	})
	moved := run(61, 21, 61, "merged", nil)
	before := shadowOf(62, moved, nil)
	now := shadowOf(63, moved, func(r *ticket.RunRecord) { r.Builder = "kit"; later(r, 1) })
	for _, r := range []*ticket.RunRecord{merged, capped, empty, judged, moved, before, now} {
		if err := ix.UpsertRun(r); err != nil {
			t.Fatal(err)
		}
	}
	marked := &ticket.Ticket{ID: moved.Ticket, Project: "p", Type: ticket.TypeTask, To: "api", Status: ticket.StatusDone, Title: "a moved mark", Version: 3, Shadow: "kit", UpdatedAt: time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC)}
	if err := ix.Upsert(marked, false); err != nil {
		t.Fatal(err)
	}
	conn, err := ix.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	entries, err := Tally(t.Context(), conn, "p", &charter.Charter{Roster: roster(t)}, &Tables{})
	if err != nil {
		t.Fatal(err)
	}
	b := entry(t, entries, opus).Builder
	if len(b.Tries) != 1 || b.Tries[0].Results != 2 || b.Tries[0].Percentages[ShadowGatePasses].Count != 2 {
		t.Fatalf("Opus's shadow tries: %+v", b.Tries)
	}
	left := strings.Join(b.LeftOut, "\n")
	for _, want := range []string{"000000000053 (ex-0000033): " + leftNoTry.words(), "000000000054 (ex-0000033): " + leftNoTry.words(), "000000000062 (ex-000003d): " + leftUnmarked.words()} {
		if !strings.Contains(left, want) {
			t.Errorf("Opus's shadow tries left out: %q, want %q", b.LeftOut, want)
		}
	}
}

// Each reason a shadow's try is left out for, not being its ticket's result,
// says that the try's cost and time count with the ticket's result where it
// counts and are left out with it where it is left out, as the entries' sums
// do (tries_cost_usd and tries_minutes on the result's row alone), and none
// says they count with the try. A try the vendor ended on a refused login or
// account leaves its ticket's shadow waiting to be continued (run.ShadowNow),
// a later try its result where it is continued, so its reason says the table
// makes it wait with the account held, never that it holds it, and that its
// cost and time count with the last try of the shadow where that is a result
// and are left out with it otherwise, never that the shadow has none.
func TestTheReasonsSayWhereATrysCostCounts(t *testing.T) {
	for name, why := range map[string]string{"sent again": leftAgain.words(), "a newer try the result": leftSuperseded.words()} {
		if !strings.Contains(why, "the cost and time of this try count with th") || !strings.HasSuffix(why, ", or are left out with it") || strings.Contains(why, "counted with it") || strings.Contains(why, "'") {
			t.Errorf("%s: %q", name, why)
		}
	}
	accountNoResult := leftAccount.words()
	for _, want := range []string{"makes wait with the account held", "it is no result", "its cost and time count with the last try of the shadow where that is a result", ", or are left out with it"} {
		if !strings.Contains(accountNoResult, want) {
			t.Errorf("its account refused: %q, want %q", accountNoResult, want)
		}
	}
	if strings.Contains(accountNoResult, "holds") || strings.Contains(accountNoResult, "has none") || strings.Contains(accountNoResult, "'") {
		t.Errorf("its account refused: %q", accountNoResult)
	}
}

// Every reason a row of the shadows' view is left out for has words of its
// own, built in one place, that carry its facts and hold no quote, its SQL's
// string: a row no try of its own names the gate judged again and the runs it
// passed over; one of another Builder names the mark; one superseded says a
// newer try supersedes it and never that the newer try is a result.
func TestEachReasonAShadowsRowIsLeftOutSaysItsFacts(t *testing.T) {
	facts := map[shadowLeft][]string{
		leftNoTry:      {"no try of its own", "a gate judged again stands for the try", "passed over"},
		leftUnmarked:   {"not the one its ticket is graded by", "the shadow mark of its ticket names now", "gives no result"},
		leftAccount:    {"refused its login or account", "no result"},
		leftAgain:      {"sends it again", "no result"},
		leftSuperseded: {"a newer try of its shadow supersedes it"},
	}
	if len(facts) != len(shadowLefts) {
		t.Fatalf("%d reasons, %d with their facts", len(shadowLefts), len(facts))
	}
	for _, why := range shadowLefts {
		words := why.words()
		for _, want := range facts[why] {
			if !strings.Contains(words, want) {
				t.Errorf("reason %d: %q lacks %q", why, words, want)
			}
		}
		if strings.Contains(words, "'") || words == "" {
			t.Errorf("reason %d: %q", why, words)
		}
	}
	if strings.Contains(leftSuperseded.words(), "is the result") {
		t.Errorf("a superseded try's reason says its newer try is the result: %q", leftSuperseded.words())
	}
}
