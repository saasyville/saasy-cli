package tally

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The batches' tests' entries: the shadow Builders' and the reader batches'.
const (
	shadowEntry = "builder;code;claudecode;claude-opus-5-5;high"
	movedEntry  = "builder;code;claudecode;claude-opus-5-5;medium"
	astraMax    = "inspector;review;codex;gpt-6.3-astra;max"
	astraXhigh  = "inspector;review;codex;gpt-6.3-astra;xhigh"
	astraHigh   = "inspector;review;codex;gpt-6.3-astra;high"
)

// march is 2026-03-day at hour in UTC.
func march(day, hour int) time.Time { return time.Date(2026, 3, day, hour, 0, 0, 0, time.UTC) }

// west is a zone six hours west of UTC.
var west = time.FixedZone("west", -6*60*60)

// rosterSince is a roster of each key given since its day, each at tier 3.
func rosterSince(t *testing.T, since map[string]string) *charter.Roster {
	t.Helper()
	var text strings.Builder
	for _, key := range slices.Sorted(maps.Keys(since)) {
		f := strings.Split(key, ";")
		fmt.Fprintf(&text, "[[entry]]\nrole = %q\nkind = %q\nharness = %q\nmodel = %q\neffort = %q\ntier = 3\nsince = %s\nreason = \"a test's\"\nactive = true\nby = \"saasy\"\n\n", f[0], f[1], f[2], f[3], f[4], since[key])
	}
	r, _, err := charter.ParseRoster([]byte(text.String()), march(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// batchCharter is a charter holding batches: its Builders c, f, and g on
// shadowEntry, since 2026-03-01, and m on movedEntry, since 2026-03-19.
func batchCharter(t *testing.T, batches ...charter.ShadowBatch) *charter.Charter {
	t.Helper()
	on := func(key string) config.Builder {
		k, err := config.ParseKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return config.Builder{Remote: "git@example.invalid:o/api.git", Harness: k.Harness, Kind: k.Kind, Model: k.Model, Effort: k.Effort}
	}
	return &charter.Charter{Project: "p", ShadowBatches: batches,
		Builders: config.Builders{"c": on(shadowEntry), "f": on(shadowEntry), "g": on(shadowEntry), "m": on(movedEntry)},
		Roster:   rosterSince(t, map[string]string{shadowEntry: "2026-03-01", movedEntry: "2026-03-19"})}
}

// batch is a [[shadow_batch]] of builder at levels, of count, from from and,
// where it is not "", ended ended, each written YYYY-MM-DD.
func batch(t *testing.T, builder string, levels []int, count int, from, ended string) charter.ShadowBatch {
	t.Helper()
	day := func(s string) charter.Day {
		at, err := time.Parse(time.DateOnly, s)
		if err != nil {
			t.Fatal(err)
		}
		return charter.DayOf(at)
	}
	b := charter.ShadowBatch{Builder: builder, Levels: levels, Count: count, From: day(from)}
	if ended != "" {
		b.Ended = day(ended)
	}
	return b
}

// shadowRecords are the run records of shadows, by ticket: shadowed adds
// ticket tk's real run at level, claimed at claimed, and tries shadows of it
// by builder; lost adds a shadow by builder whose real run's record is not
// found, its own level level and its own start started.
type shadowRecords map[string][]*ticket.RunRecord

func (s shadowRecords) shadowed(tk, builder string, level int, claimed time.Time, tries int) {
	real := &ticket.RunRecord{RunID: s.runID(), Ticket: tk, Attempt: ticket.AttemptFirst, Level: level, StartedAt: claimed, BuilderPart: ticket.BuilderPart{Builder: "b"}}
	s[tk] = append(s[tk], real)
	for range tries {
		s[tk] = append(s[tk], &ticket.RunRecord{RunID: s.runID(), Ticket: tk, Attempt: ticket.AttemptShadow, Level: level, StartedAt: claimed.Add(time.Hour), BuilderPart: ticket.BuilderPart{Builder: builder, ShadowOf: real.RunID}})
	}
}

func (s shadowRecords) lost(tk, builder string, level int, started time.Time) {
	s[tk] = append(s[tk], &ticket.RunRecord{RunID: s.runID(), Ticket: tk, Attempt: ticket.AttemptShadow, Level: level, StartedAt: started, BuilderPart: ticket.BuilderPart{Builder: builder, ShadowOf: "0b5c1c9e-6a53-4c5e-9a55-00000000ffff"}})
}

func (s shadowRecords) runID() string {
	n := 0
	for _, runs := range s {
		n += len(runs)
	}
	return fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-%012d", n+1)
}

// A Builder batch counts its tickets by the count the daemon owes shadows by
// (ticket.CountedUnder), from the run records with no start of the daemon's:
// a ticket of two tries once, and a shadow whose real run's record is missing
// by its own level and start; not a shadow of another Builder on the same
// entry, nor one whose real run is at another level, claimed before the
// batch's from, or claimed on its ended day. The daemon's owing by the same
// count is TestTheShadowsLimitsHold in internal/daemon.
func TestABuilderBatchCountsItsTicketsAsTheDaemonOwesBy(t *testing.T) {
	b := batch(t, "c", []int{3}, 10, "2026-03-18", "2026-03-25")
	all := shadowRecords{}
	all.shadowed("ex-0000001", "c", 3, march(19, 10), 2)
	all.shadowed("ex-0000002", "g", 3, march(19, 10), 1)
	all.shadowed("ex-0000003", "c", 4, march(19, 10), 1)
	all.shadowed("ex-0000004", "c", 3, march(18, 0).Add(-time.Second), 1)
	all.shadowed("ex-0000005", "c", 3, march(25, 0), 1)
	all.lost("ex-0000006", "c", 3, march(20, 9))
	all.lost("ex-0000007", "c", 2, march(20, 9))
	got := batchesOf(batchCharter(t, b), all, nil, nil, nil, march(21, 12)).Builder
	daemons := slices.Sorted(maps.Keys(ticket.CountedUnder(b, all, nil)))
	if want := []string{"ex-0000001", "ex-0000006"}; len(got) != 1 || !slices.Equal(got[0].Counted, want) || !slices.Equal(daemons, want) {
		t.Errorf("counted %+v, by the daemon's count %q; want %q", got, daemons, want)
	}
}

// Each Builder batch says its state, the first that holds, today the day in
// UTC of the tally's clock, set here at 2026-03-19T20:00 six hours west of
// UTC, 2026-03-20 in UTC: cancelled, its ended its from, a from ahead
// among them; not begun, its from after today, and not so for a from of
// today in UTC that is tomorrow in the clock's zone; full, its count reached
// or passed, an ended passed among them; stopped with room left, at an ended
// of today, or at its Builder's entry's move after its from, saying which;
// and open.
func TestEachBuilderBatchSaysItsStateTheFirstThatHolds(t *testing.T) {
	clock := time.Date(2026, 3, 19, 20, 0, 0, 0, west)
	one := func(records shadowRecords) shadowRecords {
		records.shadowed("ex-0000001", "c", 3, march(18, 10), 1)
		return records
	}
	two := func(records shadowRecords) shadowRecords {
		records.shadowed("ex-0000002", "c", 3, march(19, 10), 1)
		return one(records)
	}
	for _, row := range []struct {
		name               string
		b                  charter.ShadowBatch
		records            shadowRecords
		state, by, fullDay string
		counted            int
	}{
		{"cancelled", batch(t, "c", []int{3}, 2, "2026-03-18", "2026-03-18"), one(shadowRecords{}), StateCancelled, "", "", 0},
		{"cancelled, its from ahead", batch(t, "c", []int{3}, 2, "2026-03-22", "2026-03-22"), one(shadowRecords{}), StateCancelled, "", "", 0},
		{"not begun", batch(t, "c", []int{3}, 2, "2026-03-21", ""), one(shadowRecords{}), StateNotBegun, "", "", 0},
		{"its from today in UTC, tomorrow in the clock's zone", batch(t, "c", []int{3}, 2, "2026-03-20", ""), shadowRecords{}, StateOpen, "", "", 0},
		{"full", batch(t, "c", []int{3}, 1, "2026-03-18", ""), one(shadowRecords{}), StateFull, "", "2026-03-19", 1},
		{"full past its count", batch(t, "c", []int{3}, 1, "2026-03-18", ""), two(shadowRecords{}), StateFull, "", "2026-03-20", 2},
		{"full, its ended passed", batch(t, "c", []int{3}, 1, "2026-03-18", "2026-03-19"), one(shadowRecords{}), StateFull, "", "2026-03-19", 1},
		{"stopped at its ended", batch(t, "c", []int{3}, 2, "2026-03-18", "2026-03-20"), one(shadowRecords{}), StateStopped, StoppedByEnded, "", 1},
		{"stopped at its entry's move", batch(t, "m", []int{3}, 2, "2026-03-18", ""), shadowRecords{}, StateStopped, StoppedByMove, "", 0},
		{"open", batch(t, "c", []int{3}, 2, "2026-03-18", "2026-03-21"), one(shadowRecords{}), StateOpen, "", "", 1},
	} {
		got := batchesOf(batchCharter(t, row.b), row.records, nil, nil, nil, clock).Builder
		if len(got) != 1 || got[0].State != row.state || got[0].StoppedBy != row.by || got[0].FullDay != row.fullDay || len(got[0].Counted) != row.counted {
			t.Errorf("%s: %+v; want %s %q %q, %d counted", row.name, got, row.state, row.by, row.fullDay, row.counted)
		}
	}
}

// A batch stopped with room left both by an ended on or before today and by
// its entry's move after its from says the cause whose day came first: the
// move, its since 2026-03-19, where an ended is written after it, or on its
// day; the ended where it is written before the move. A Builder batch and a
// reader batch alike.
func TestAStoppedBatchSaysTheCauseThatCameFirst(t *testing.T) {
	roster := rosterSince(t, map[string]string{astraHigh: "2026-03-19"})
	for _, row := range []struct {
		name, ended, by string
	}{
		{"a move, then an ended written after it", "2026-03-21", StoppedByMove},
		{"an ended, then a move after it", "2026-03-18", StoppedByEnded},
		{"a move and an ended on one day", "2026-03-19", StoppedByMove},
	} {
		got := batchesOf(batchCharter(t, batch(t, "m", []int{3}, 2, "2026-03-16", row.ended)), nil, nil, nil, nil, march(22, 12)).Builder
		if len(got) != 1 || got[0].State != StateStopped || got[0].StoppedBy != row.by {
			t.Errorf("a Builder batch, %s: %+v; want stopped by %s", row.name, got, row.by)
		}
		reader, _ := readerTally(t, oneBatch(astraHigh, "[2]", 3, "2026-03-16", "ended = "+row.ended), marked, roster, march(22, 12))
		if len(reader) != 1 || reader[0].State != StateStopped || reader[0].StoppedBy != row.by {
			t.Errorf("a reader batch, %s: %+v; want stopped by %s", row.name, reader, row.by)
		}
	}
}

// A full batch says the day after its latest counted claim, in UTC, across
// every try of every counted ticket: of a ticket claimed on 2026-03-18 in
// UTC, and one whose real run's record is not found, tried at noon that day
// and again at 23:30 six hours west of UTC, 2026-03-19 in UTC, it says
// 2026-03-20, the day its ended is to be written as.
func TestAFullBatchSaysTheDayAfterItsLatestClaimInUTC(t *testing.T) {
	all := shadowRecords{}
	all.shadowed("ex-0000001", "c", 3, march(18, 10), 1)
	all.lost("ex-0000002", "c", 3, march(18, 12))
	all.lost("ex-0000002", "c", 3, time.Date(2026, 3, 18, 23, 30, 0, 0, west))
	got := batchesOf(batchCharter(t, batch(t, "c", []int{3}, 2, "2026-03-18", "")), all, nil, nil, nil, march(21, 12)).Builder
	if len(got) != 1 || got[0].State != StateFull || got[0].FullDay != "2026-03-20" {
		t.Errorf("a full batch: %+v; want full, its ended to be written 2026-03-20", got)
	}
}

// Each shadow run no batch of its Builder holds is named, one name a run,
// oldest claim first, with why: its Builder has no batch; its claim is before
// the earliest from of its Builder's batches; its claim is on the ended day of
// a stopped batch of its Builder at its level; or none of these, its batch
// changed or taken out, a claim on a cancelled batch's day among them, which
// is no stop. A shadow a batch holds is not named, and a shadow whose real
// run's record is not found is named by its own level and start.
func TestAShadowNoBatchHoldsIsNamedWithWhy(t *testing.T) {
	ch := batchCharter(t, batch(t, "c", []int{3}, 4, "2026-03-18", "2026-03-20"), batch(t, "c", []int{3}, 4, "2026-03-22", ""), batch(t, "g", []int{3}, 4, "2026-03-18", ""),
		batch(t, "c", []int{3}, 4, "2026-03-21", "2026-03-21"))
	all := shadowRecords{}
	all.shadowed("ex-0000001", "f", 3, march(18, 1), 1)
	all.shadowed("ex-0000002", "c", 3, march(17, 2), 1)
	all.shadowed("ex-0000003", "c", 3, march(20, 3), 1)
	all.shadowed("ex-0000004", "g", 4, march(19, 4), 1)
	all.lost("ex-0000005", "g", 2, march(19, 5))
	all.shadowed("ex-0000006", "c", 3, march(19, 6), 2)
	all.shadowed("ex-0000007", "g", 3, march(19, 7), 1)
	all.shadowed("ex-0000008", "c", 3, march(21, 8), 1)
	runOf := func(tk string) string { return all[tk][len(all[tk])-1].RunID }
	want := []string{
		"shadow run " + runOf("ex-0000002") + " (ex-0000002) of builder c, its real run at level 3 claimed 2026-03-17T02:00:00Z: its claim is before 2026-03-18, the earliest from of builder c's batches",
		"shadow run " + runOf("ex-0000001") + " (ex-0000001) of builder f, its real run at level 3 claimed 2026-03-18T01:00:00Z: builder f has no [[shadow_batch]] in the charter",
		"shadow run " + runOf("ex-0000004") + " (ex-0000004) of builder g, its real run at level 4 claimed 2026-03-19T04:00:00Z: no batch of builder g holds its level and claim, so its batch changed or was taken out of the charter",
		"shadow run " + runOf("ex-0000005") + " (ex-0000005) of builder g, its real run's record not found, by its own level 2 and start 2026-03-19T05:00:00Z: no batch of builder g holds its level and claim, so its batch changed or was taken out of the charter",
		"shadow run " + runOf("ex-0000003") + ` (ex-0000003) of builder c, its real run at level 3 claimed 2026-03-20T03:00:00Z: its claim is on the ended day of the [[shadow_batch]] of builder "c" from 2026-03-18, stopped with room left, which holds its level`,
		"shadow run " + runOf("ex-0000008") + " (ex-0000008) of builder c, its real run at level 3 claimed 2026-03-21T08:00:00Z: no batch of builder c holds its level and claim, so its batch changed or was taken out of the charter",
	}
	got := batchesOf(ch, all, nil, nil, nil, march(23, 12))
	if !slices.Equal(got.Named, want) {
		t.Errorf("named:\n%s\nwant:\n%s", strings.Join(got.Named, "\n"), strings.Join(want, "\n"))
	}
	if got.Builder[0].State != StateStopped || !slices.Equal(got.Builder[0].Counted, []string{"ex-0000006"}) || !slices.Equal(got.Builder[2].Counted, []string{"ex-0000007"}) {
		t.Errorf("the batches: %+v", got.Builder)
	}
}

// readerShadowsAt writes text as the studio's reader batches' file.
func readerShadowsAt(t *testing.T, studio, text string) string {
	t.Helper()
	path := filepath.Join(studio, filepath.FromSlash(ReaderShadowsFile))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTable(t, path, text)
	return path
}

// oneBatch is a [[batch]] of the reader batches' file: entry, levels, count,
// from, and okayed, and more, other keys' lines.
func oneBatch(entry, levels string, count int, from, more string) string {
	return fmt.Sprintf("[[batch]]\nentry = %q\nlevels = %s\ncount = %d\nfrom = %s\nokayed = \"a person, 2026-01-30\"\n%s\n", entry, levels, count, from, more)
}

// The reader batches' file is read from the studio's folder under the guards
// the tables have, each refusing the tally, naming the file: a second name, a
// folder at its name, a link that leads out of the studio, and past 16 MiB;
// one of 16,777,216 bytes is read, and so is a link that stays inside the
// studio, the file it reaches judged. A file that is missing holds no batch,
// which is said, and so does one that is no TOML, named.
func TestTheReaderBatchesFileIsReadUnderTheTablesGuards(t *testing.T) {
	good := oneBatch(astraMax, "[3]", 4, "2026-03-18", "")
	// padded is good, a comment after it, n bytes whole.
	padded := func(n int) string { return good + "#" + strings.Repeat("n", n-len(good)-2) + "\n" }
	outside := filepath.Join(t.TempDir(), "reader-shadows.toml")
	writeTable(t, outside, good)
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, studio, path string)
		says   string
		named  string
	}{
		{"a second name", func(t *testing.T, studio, path string) {
			if err := os.Link(path, filepath.Join(studio, "elsewhere.toml")); err != nil {
				t.Fatal(err)
			}
		}, "it has 2 names (hard links)", ""},
		{"a folder", func(t *testing.T, studio, path string) {
			replaceWith(t, path, func() error { return os.Mkdir(path, 0o755) })
		}, "it is not a regular file", ""},
		{"a link out of the studio", func(t *testing.T, studio, path string) {
			replaceWith(t, path, func() error { return os.Symlink(outside, path) })
		}, "it cannot be opened as a plain file", ""},
		{"16,777,217 bytes", func(t *testing.T, studio, path string) { writeTable(t, path, padded(16777217)) }, "it is 16777217 bytes, over the 16777216 allowed", ""},
		{"16,777,216 bytes", func(t *testing.T, studio, path string) { writeTable(t, path, padded(16777216)) }, "", ""},
		{"a link inside the studio", func(t *testing.T, studio, path string) {
			writeTable(t, filepath.Join(studio, "batches.toml"), good)
			replaceWith(t, path, func() error { return os.Symlink(filepath.Join("..", "batches.toml"), path) })
		}, "", ""},
		{"missing", func(t *testing.T, studio, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}, "", ReaderShadowsFile + " is not in the studio, so it holds no reader batch"},
		{"no TOML", func(t *testing.T, studio, path string) { writeTable(t, path, "[[batch]\nentry = \n") }, "", ReaderShadowsFile + " is no TOML the tally can read, so it holds no batch: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			studio := t.TempDir()
			tc.change(t, studio, readerShadowsAt(t, studio, good))
			batches, named, err := readReaderBatches(studio)
			switch {
			case tc.says != "":
				if err == nil || !strings.Contains(err.Error(), "the studio's "+ReaderShadowsFile+": "+tc.says) {
					t.Errorf("refused %v; want it to say %q", err, tc.says)
				}
			case tc.named != "":
				if err != nil || len(batches) != 0 || len(named) != 1 || !strings.HasPrefix(named[0], tc.named) {
					t.Errorf("%d batches, named %q, %v; want none, named %q", len(batches), named, err, tc.named)
				}
			default:
				if err != nil || len(batches) != 1 || len(batches[0].wrong) != 0 || len(named) != 0 {
					t.Errorf("read %+v, named %q, %v; want its one batch", batches, named, err)
				}
			}
		})
	}
}

// The reader batches are read at criteria/reader-shadows.toml alone. Where
// that file is missing and the studio still keeps one where its criteria once
// were, no batch is read from it, nothing is refused, and one line says so,
// with both places; where the file is at its place, the old one goes unsaid.
func TestAReaderBatchesFileAtItsOldPlaceIsNamedAndNotRead(t *testing.T) {
	const at, old = "criteria/reader-shadows.toml", "blueprints/criteria/reader-shadows.toml"
	put := func(studio, file string) {
		t.Helper()
		path := filepath.Join(studio, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		writeTable(t, path, oneBatch(astraMax, "[3]", 4, "2026-03-18", ""))
	}
	studio := t.TempDir()
	put(studio, old)
	batches, named, err := readReaderBatches(studio)
	if err != nil || len(batches) != 0 || len(named) != 1 {
		t.Fatalf("the file at its old place alone: %d batches, named %q, %v; want none, one line", len(batches), named, err)
	}
	testutil.SaysEach(t, "the line", named[0], "still keeps", "at "+old, "no batch was read from it", "move it to "+at)
	put(studio, at)
	if batches, named, err := readReaderBatches(studio); err != nil || len(batches) != 1 || len(named) != 0 {
		t.Errorf("the file at its place, one at the old place beside it: %d batches, named %q, %v; want its one batch", len(batches), named, err)
	}
}

// The reader batches' file holds its batches as TOML writes a list of
// tables: [[batch]] tables, and an inline array of tables, read alike; an
// empty list and an empty file hold no batch, naming nothing. A batch that is
// a single table, no list, or a list holding something other than a table
// holds no batch, which is named.
func TestTheReaderBatchesFileTakesEachFormOfAListOfTables(t *testing.T) {
	inline := func(entry string) string {
		return "{ entry = \"" + entry + "\", levels = [3], count = 4, from = 2026-03-18, okayed = \"a person\" }"
	}
	noList := ReaderShadowsFile + " writes batch as no list of tables, so it holds no batch: each batch is a [[batch]] table"
	for _, row := range []struct {
		name, text string
		batches    int
		named      []string
	}{
		{"[[batch]] tables", oneBatch(astraMax, "[3]", 4, "2026-03-18", "") + oneBatch(astraHigh, "[3]", 4, "2026-03-18", ""), 2, nil},
		{"an inline array of tables", "batch = [" + inline(astraMax) + ", " + inline(astraHigh) + "]\n", 2, nil},
		{"an empty list", "batch = []\n", 0, nil},
		{"an empty file", "", 0, nil},
		{"a single table", "[batch]\nentry = \"" + astraMax + "\"\nlevels = [3]\ncount = 4\nfrom = 2026-03-18\nokayed = \"a person\"\n", 0, []string{noList}},
		{"no list", "batch = 3\n", 0, []string{noList}},
		{"a list holding no table", "batch = [" + inline(astraMax) + ", 3]\n", 0, []string{noList}},
	} {
		batches, named := parseReaderBatches([]byte(row.text))
		wrong := 0
		for _, b := range batches {
			wrong += len(b.wrong)
		}
		if len(batches) != row.batches || wrong != 0 || !slices.Equal(named, row.named) {
			t.Errorf("%s: %d batches, %d wrong, named %q; want %d batches, none wrong, named %q", row.name, len(batches), wrong, named, row.batches, row.named)
		}
	}
}

// readerTally is the reader batches of the file text holds, counted from
// reads, a reads.csv's text, judged on clock's day where the machine is, with
// roster: the batches and the names of no batch.
func readerTally(t *testing.T, text, reads string, roster *charter.Roster, clock time.Time) ([]ReaderBatch, []string) {
	t.Helper()
	batches, fileNamed := parseReaderBatches([]byte(text))
	got := batchesOf(&charter.Charter{Roster: roster}, nil, batches, fileNamed, tablesOf(t, reads, "pr,finding,grade\n").Reads, clock)
	return got.Reader, got.Named
}

// A reader batch's file is read one [[batch]] at a time, each judged key by
// key, as a charter's [[shadow_batch]] is: each one wrong is named and given
// no state, and so are two of one entry sharing a level, neither with an
// ended on or before the other's from, with the fix, while two kept apart by
// an ended keep theirs. A batch given no state counts no read, each read
// naming it named; an entry the roster lacks counts its reads, no move judged
// for it; and a key beside the batches is named.
func TestAReaderBatchIsJudgedKeyByKey(t *testing.T) {
	roster := rosterSince(t, map[string]string{astraMax: "2026-03-01"})
	// A read naming each batch, named under it where the batch's entry and
	// from were read (lost false), and as of no batch where they were not.
	reads := marked + markedRead(1, "", "max", "2026-03-19", "3", "first", "1", "2026-03-18")
	under := ReadsFile + " row 2: its batch is given no state, so the read counts under none"
	ofNone := ReadsFile + " row 2: batch 2026-03-18 names no batch of entry " + astraMax + " in " + ReaderShadowsFile + ", so the read counts under none"
	for _, row := range []struct {
		name, text string
		named      string
		lost       bool
	}{
		{"a key missing", "[[batch]]\nentry = \"" + astraMax + "\"\nlevels = [3]\ncount = 4\nfrom = 2026-03-18\n", "it has no okayed: every [[batch]] holds entry, levels, count, from, and okayed, and may hold ended", false},
		{"a key it does not take", oneBatch(astraMax, "[3]", 4, "2026-03-18", "note = \"a note\""), `it has keys the tally does not know: "note" (a typo, or a file written for a newer saasy); a [[batch]] takes entry, levels, count, from, okayed, ended`, false},
		{"a key in capitals", oneBatch(astraMax, "[3]", 4, "2026-03-18", "Ended = 2026-03-20"), `it has keys the tally does not know: "Ended"`, false},
		{"a value of another type", "[[batch]]\nentry = \"" + astraMax + "\"\nlevels = [3]\ncount = \"4\"\nfrom = 2026-03-18\nokayed = \"a person\"\n", "it writes count as no whole number", false},
		{"an entry of no key", oneBatch("inspector;review;codex", "[3]", 4, "2026-03-18", ""), `its entry "inspector;review;codex" is no roster key of the inspector's review kind: inspector;review;<harness>;<model>;<effort>`, true},
		{"an entry of another kind", oneBatch("builder;code;codex;gpt-6.3-astra;max", "[3]", 4, "2026-03-18", ""), `its entry "builder;code;codex;gpt-6.3-astra;max" is no roster key of the inspector's review kind`, true},
		{"an entry that is no text", "[[batch]]\nentry = 7\nlevels = [3]\ncount = 4\nfrom = 2026-03-18\nokayed = \"a person\"\n", "it writes entry as no text", true},
		{"levels empty", oneBatch(astraMax, "[]", 4, "2026-03-18", ""), "it holds no level: levels names at least one, each 1 to 5", false},
		{"a level outside 1 to 5", oneBatch(astraMax, "[3, 6]", 4, "2026-03-18", ""), "it holds level 6: a level is a risk level, 1 to 5", false},
		{"a level twice", oneBatch(astraMax, "[2, 2]", 4, "2026-03-18", ""), "it holds level 2 twice: name each level once", false},
		{"levels that are no list", oneBatch(astraMax, `"3"`, 4, "2026-03-18", ""), "it writes levels as no list of whole numbers", false},
		{"a float among levels", oneBatch(astraMax, "[3, 4.0]", 4, "2026-03-18", ""), "it writes levels as no list of whole numbers", false},
		{"a count below 1", oneBatch(astraMax, "[3]", 0, "2026-03-18", ""), "it has count 0: it is 1 or more", false},
		{"a float count", "[[batch]]\nentry = \"" + astraMax + "\"\nlevels = [3]\ncount = 4.0\nfrom = 2026-03-18\nokayed = \"a person\"\n", "it writes count as no whole number", false},
		{"an okayed that is no text", "[[batch]]\nentry = \"" + astraMax + "\"\nlevels = [3]\ncount = 4\nfrom = 2026-03-18\nokayed = 2026-01-30\n", "it writes okayed as no text", false},
		{"a dotted key", "[[batch]]\nentry = \"" + astraMax + "\"\nlevels = [3]\ncount = 4\nfrom = 2026-03-18\nokayed.by = \"a person\"\n", "it writes okayed as no text", false},
		{"a from that is no date", oneBatch(astraMax, "[3]", 4, `"2026-03-18"`, ""), "it writes from as no date: a date is written as 2026-01-31, with no quotes and no time", true},
		{"a from that is a local date-time", oneBatch(astraMax, "[3]", 4, "2026-03-18T09:00:00", ""), "it writes from as no date", true},
		{"a from that is an offset date-time", oneBatch(astraMax, "[3]", 4, "2026-03-18T09:00:00Z", ""), "it writes from as no date", true},
		{"an ended before its from", oneBatch(astraMax, "[3]", 4, "2026-03-18", "ended = 2026-03-17"), "it has ended 2026-03-17, before its from", false},
	} {
		got, named := readerTally(t, row.text, reads, roster, march(20, 12))
		want, wantNamed := 2, []string{}
		if row.lost {
			want, wantNamed = 1, []string{ofNone}
		}
		if len(got) != 1 || got[0].State != "" || len(got[0].Counted) != 0 || len(got[0].Named) != want || !strings.HasPrefix(got[0].Named[0], row.named) ||
			(!row.lost && got[0].Named[1] != under) || !slices.Equal(named, wantNamed) {
			t.Errorf("%s: %+v, of no batch %q; want no state, nothing counted, and named %q", row.name, got, named, row.named)
			continue
		}
		// --json gives a batch with no state no state key, and its counted
		// and named lists.
		raw, err := json.Marshal(got[0])
		var keys map[string]any
		if err != nil || json.Unmarshal(raw, &keys) != nil {
			t.Fatalf("%s: %s, %v", row.name, raw, err)
		}
		if _, ok := keys["state"]; ok || fmt.Sprint(keys["counted"]) != "[]" || keys["named"] == nil {
			t.Errorf("%s: --json %s; want no state, counted [], and named", row.name, raw)
		}
	}

	// Two of one entry sharing a level, neither ended on or before the
	// other's from, are each named with the fix and given no state; two kept
	// apart by an ended on the other's from keep theirs; an entry the roster
	// lacks is counted, and no move judged for it; and a key beside the
	// batches is named.
	text := "note = 1\n" + oneBatch(astraMax, "[2, 3]", 4, "2026-03-18", "") + oneBatch(astraMax, "[3]", 6, "2026-03-20", "ended = 2026-03-21") +
		oneBatch(astraXhigh, "[2]", 4, "2026-03-10", "ended = 2026-03-18") + oneBatch(astraXhigh, "[2]", 6, "2026-03-18", "")
	reads += markedRead(2, "", "xhigh", "2026-03-19", "2", "first", "1", "2026-03-18")
	got, named := readerTally(t, text, reads, roster, march(20, 12))
	fix := "neither has an ended on or before the other's from, so a read could fall inside both: write ended on the one from 2026-03-18, on or before 2026-03-20"
	if len(got) != 4 || got[0].State != "" || got[1].State != "" ||
		!slices.Equal(got[0].Named, []string{"it shares level 3 with the [[batch]] of entry " + astraMax + " from 2026-03-20, and " + fix, ReadsFile + " row 2: its batch is given no state, so the read counts under none"}) ||
		!slices.Equal(got[1].Named, []string{"it shares level 3 with the [[batch]] of entry " + astraMax + " from 2026-03-18, and " + fix}) {
		t.Errorf("two batches that overlap: %+v", got)
	}
	if len(got) == 4 && (got[2].State != StateStopped || got[3].State != StateOpen || !slices.Equal(got[3].Counted, []string{"#2"}) || len(got[3].Named) != 0) {
		t.Errorf("two batches kept apart, the second of an entry the roster lacks: %+v, %+v", got[2], got[3])
	}
	if !slices.Equal(named, []string{ReaderShadowsFile + ` has keys the tally does not know beside its batches: "note"; it holds [[batch]] tables alone`}) {
		t.Errorf("named of no batch: %q", named)
	}
}

// marked is reads.csv's header, with the columns a reader batch reads, and a
// read of astra-6.3 at effort on pr in repo, on date, at level, of kind and
// round, marked batch.
const marked = "pr,repo,reader,effort,date,held_h,held_mh,held_m,risk_level,read_kind,round,batch\n"

func markedRead(pr int, repo, effort, date, level, kind, round, batch string) string {
	return fmt.Sprintf("%d,%s,astra-6.3,%s,%s,0,0,0,%s,%s,%s,%s\n", pr, repo, effort, date, level, kind, round, batch)
}

// A reader batch counts the reads whose batch, trimmed, is its from and whose
// entry is its entry, each pull request once, its repo in any letter case,
// the first such read counting and a later one of it neither counted again
// nor named, in the file's order, until its count is reached, the read past it
// named; a read of another entry marked with the same from is not its. A full
// one says the day after its last counted read; a move of its entry after its
// from stops one with room left, a read from the move named; and each prints
// as a Builder batch does.
func TestAReaderBatchCountsItsMarkedFirstReadsEachPullRequestOnce(t *testing.T) {
	text := oneBatch(astraMax, "[3]", 3, "2026-03-18", "") + oneBatch(astraHigh, "[2, 3, 4]", 6, "2026-03-18", "")
	reads := marked +
		markedRead(1, "o/api", "max", "2026-03-18", "3", "first", "1", " 2026-03-18 ") +
		markedRead(1, "O/API", "max", "2026-03-19", "3", "first", "1", "2026-03-18") +
		markedRead(2, "", "max", "2026-03-18", "3", "first", "1", "2026-03-18") +
		markedRead(3, "o/api", "xhigh", "2026-03-18", "3", "first", "1", "2026-03-18") +
		markedRead(4, "o/api", "max", "2026-03-20", "3", "first", "1", "2026-03-18") +
		markedRead(5, "o/api", "max", "2026-03-19", "3", "first", "1", "2026-03-18") +
		markedRead(6, "o/app", "high", "2026-03-18", "2", "first", "1", "2026-03-18") +
		markedRead(7, "o/app", "high", "2026-03-19", "4", "first", "1", "2026-03-18")
	roster := rosterSince(t, map[string]string{astraMax: "2026-03-01", astraHigh: "2026-03-19"})
	got, named := readerTally(t, text, reads, roster, march(22, 12))
	if len(got) != 2 {
		t.Fatalf("batches %+v", got)
	}
	if b := got[0]; b.State != StateFull || b.FullDay != "2026-03-21" || !slices.Equal(b.Counted, []string{"o/api#1", "#2", "o/api#4"}) ||
		!slices.Equal(b.Named, []string{ReadsFile + " row 7: the batch's count, 3, was reached before it, so the read counts under none"}) {
		t.Errorf("the batch at max: %+v", b)
	}
	if b := got[1]; b.State != StateStopped || b.StoppedBy != StoppedByMove || !slices.Equal(b.Counted, []string{"o/app#6"}) ||
		!slices.Equal(b.Named, []string{ReadsFile + " row 9: its day, 2026-03-19, is on or after its entry's move, its since 2026-03-19, after the batch's from, so the read counts under none"}) {
		t.Errorf("the batch at high: %+v", b)
	}
	if !slices.Equal(named, []string{ReadsFile + " row 5: batch 2026-03-18 names no batch of entry " + astraXhigh + " in " + ReaderShadowsFile + ", so the read counts under none"}) {
		t.Errorf("named of no batch: %q", named)
	}
	var b strings.Builder
	printReport(&b, cli.Palette{}, &Report{Batches: Batches{Reader: got, Named: named}})
	if out := b.String(); !strings.Contains(out, "reader batch "+astraMax+"  levels 3, count 3, from 2026-03-18, okayed \"a person, 2026-01-30\"\n  state          full: its ended is to be written 2026-03-21\n  counted        3 of 3: o/api#1, #2, o/api#4\n") ||
		!strings.Contains(out, "reader batch "+astraHigh+"  levels 2, 3, and 4, count 6, from 2026-03-18") || !strings.Contains(out, "stopped with room left, at its entry's move") {
		t.Errorf("printed:\n%s", out)
	}
}

// A read whose batch is set is named and counted under no batch, for the
// first of these that holds, one row each: its batch names no batch of its
// entry, its cell quoted where it is no date; it names a from two batches of
// its entry share, named under both, the two named for it too; its read_kind
// is not first, empty among them; its round is not 1, empty among them; its
// day is before the batch's from, or on or after its ended; its day is on or
// after its entry's move past the from; or it comes after the batch's count
// is reached. A marked first read of round 1 whose risk_level is none of the
// batch's levels counts, as an opted read does, its mark alone saying its
// batch. A read whose batch is empty is named for none of this, and a read
// the tables leave out keeps its own name alone.
func TestAMarkedReadABatchDoesNotHoldIsNamedWithWhy(t *testing.T) {
	text := oneBatch(astraMax, "[3]", 3, "2026-03-18", "ended = 2026-03-24") + oneBatch(astraXhigh, "[2]", 6, "2026-03-18", "") +
		oneBatch(astraHigh, "[1]", 4, "2026-03-18", "") + oneBatch(astraHigh, "[2]", 4, "2026-03-18", "")
	reads := marked +
		markedRead(1, "", "max", "2026-03-19", "3", "first", "1", "soon") +
		markedRead(2, "", "max", "2026-03-19", "3", "first", "1", "2026-03-19") +
		markedRead(3, "", "high", "2026-03-19", "1", "first", "1", "2026-03-18") +
		markedRead(4, "", "max", "2026-03-19", "3", "fix", "1", "2026-03-18") +
		markedRead(5, "", "max", "2026-03-19", "3", "", "1", "2026-03-18") +
		markedRead(6, "", "max", "2026-03-19", "3", "first", "2", "2026-03-18") +
		markedRead(7, "", "max", "2026-03-19", "3", "first", "", "2026-03-18") +
		markedRead(8, "", "max", "2026-03-19", "4", "first", "1", "2026-03-18") +
		markedRead(9, "", "max", "2026-03-17", "3", "first", "1", "2026-03-18") +
		markedRead(10, "", "max", "2026-03-24", "3", "first", "1", "2026-03-18") +
		markedRead(11, "", "xhigh", "2026-03-21", "2", "first", "1", "2026-03-18") +
		markedRead(12, "", "max", "2026-03-19", "3", "first", "1", "2026-03-18") +
		markedRead(13, "", "max", "2026-03-20", "3", "first", "1", "2026-03-18") +
		markedRead(14, "", "max", "2026-03-21", "3", "first", "1", "2026-03-18") +
		markedRead(15, "", "max", "2026-03-21", "3", "first", "1", "") +
		markedRead(16, "", "session", "2026-03-21", "3", "first", "1", "2026-03-18")
	roster := rosterSince(t, map[string]string{astraMax: "2026-03-01", astraXhigh: "2026-03-21", astraHigh: "2026-03-01"})
	batches, fileNamed := parseReaderBatches([]byte(text))
	tables := tablesOf(t, reads, "pr,finding,grade\n")
	got := batchesOf(&charter.Charter{Roster: roster}, nil, batches, fileNamed, tables.Reads, march(22, 12))
	row := func(n int, why string) string { return fmt.Sprintf("%s row %d: %s", ReadsFile, n, why) }
	none := ", so the read counts under none"
	if want := []string{
		row(2, `batch "soon" names no batch of entry `+astraMax+" in "+ReaderShadowsFile+none),
		row(3, "batch 2026-03-19 names no batch of entry "+astraMax+" in "+ReaderShadowsFile+none),
	}; !slices.Equal(got.Named, want) {
		t.Errorf("named of no batch:\n%s\nwant:\n%s", strings.Join(got.Named, "\n"), strings.Join(want, "\n"))
	}
	if want := []string{
		row(5, `read_kind "fix" is not first, and a batch counts first reads alone`+none),
		row(6, `read_kind "" is not first, and a batch counts first reads alone`+none),
		row(7, `round "2" is not 1, and a batch counts first reads alone`+none),
		row(8, `round "" is not 1, and a batch counts first reads alone`+none),
		row(10, "its day, 2026-03-17, is before the batch's from"+none),
		row(11, "its day, 2026-03-24, is on or after the batch's ended, 2026-03-24"+none),
		row(15, "the batch's count, 3, was reached before it"+none),
	}; !slices.Equal(got.Reader[0].Named, want) || !slices.Equal(got.Reader[0].Counted, []string{"#8", "#12", "#13"}) {
		t.Errorf("the batch at max counted %q, named:\n%s\nwant:\n%s", got.Reader[0].Counted, strings.Join(got.Reader[0].Named, "\n"), strings.Join(want, "\n"))
	}
	if want := []string{row(12, "its day, 2026-03-21, is on or after its entry's move, its since 2026-03-21, after the batch's from"+none)}; !slices.Equal(got.Reader[1].Named, want) {
		t.Errorf("the batch at xhigh named %q; want %q", got.Reader[1].Named, want)
	}
	shared := row(4, "batch 2026-03-18 is the from of 2 batches of entry "+astraHigh+", so the read counts under none of them")
	for i, other := range map[int]int{2: 3, 3: 2} {
		said := fmt.Sprintf("it shares its from with the [[batch]] of entry %s from 2026-03-18, numbered %d in the file, so a read's batch cannot tell the two apart and no read counts under either: give the next batch of an entry another from", astraHigh, other+1)
		if b := got.Reader[i]; b.State != StateOpen || !slices.Equal(b.Named, []string{said, shared}) {
			t.Errorf("the batch at high numbered %d: %+v", i+1, b)
		}
	}
	if !slices.Equal(tables.LeftOut, []string{row(17, `effort "session" places the read in no entry, so the ladder cannot count it`)}) {
		t.Errorf("left out by the tables: %q", tables.LeftOut)
	}
}

// A reader batch's days are the studio's own, the machine's local days: a
// read's date that is a day is read as written, and one that is a time as
// its day in the machine's zone, here six hours west of UTC; and its today
// is the clock's day there, while a Builder batch's is the day in UTC. It
// sets the machine's zone, so it does not run in parallel.
func TestAReadsDayIsTheStudiosLocalDay(t *testing.T) {
	was := time.Local
	time.Local = west
	t.Cleanup(func() { time.Local = was })
	text := oneBatch(astraMax, "[3]", 4, "2026-03-19", "ended = 2026-03-20")
	reads := marked +
		markedRead(1, "", "max", "2026-03-19T03:00:00Z", "3", "first", "1", "2026-03-19") +
		markedRead(2, "", "max", "2026-03-19", "3", "first", "1", "2026-03-19") +
		markedRead(3, "", "max", "2026-03-20T05:00:00Z", "3", "first", "1", "2026-03-19")
	roster := rosterSince(t, map[string]string{astraMax: "2026-03-01"})
	got, _ := readerTally(t, text, reads, roster, march(21, 12))
	if len(got) != 1 || !slices.Equal(got[0].Counted, []string{"#2", "#3"}) || !slices.Equal(got[0].Named, []string{ReadsFile + " row 2: its day, 2026-03-18, is before the batch's from, so the read counts under none"}) {
		t.Errorf("the batch counted %+v", got)
	}
	// At 03:00 in UTC on 2026-03-19, the day before where the machine is.
	clock := march(19, 3)
	if got, _ := readerTally(t, text, marked, roster, clock); len(got) != 1 || got[0].State != StateNotBegun {
		t.Errorf("a reader batch from the clock's day in UTC: %+v; want not begun", got)
	}
	if got := batchesOf(batchCharter(t, batch(t, "c", []int{3}, 2, "2026-03-19", "")), nil, nil, nil, nil, clock).Builder; len(got) != 1 || got[0].State != StateOpen {
		t.Errorf("a Builder batch from the clock's day in UTC: %+v; want open", got)
	}
}

// reads.csv's read_kind, round, and batch are read by their names wherever
// they stand, each missing read as empty, and a short row as far as it goes:
// a row ending before read_kind holds none, and a table with no batch column,
// as the rows written before it, marks no read.
func TestABatchsColumnsAreReadByNameWhereTheyStand(t *testing.T) {
	reads := "batch,round,pr,reader,effort,date,held_h,held_mh,held_m,risk_level,read_kind\n" +
		"2026-03-18,1,1,astra-6.3,max,2026-03-19,0,0,0,3,first\n" +
		"2026-03-18,1,2,astra-6.3,max,2026-03-19,0,0,0\n" +
		",1,3,astra-6.3,max,2026-03-19,0,0,0,3,first\n"
	tables := tablesOf(t, reads, "pr,finding,grade\n")
	if len(tables.Reads) != 3 || tables.Reads[2].Mark != nil {
		t.Fatalf("the reads %+v", tables.Reads)
	}
	day := charter.DayOf(march(19, 0))
	for i, want := range []BatchMark{{Batch: "2026-03-18", Kind: "first", Round: "1", Day: day}, {Batch: "2026-03-18", Round: "1", Day: day}} {
		if m := tables.Reads[i].Mark; m == nil || *m != want {
			t.Errorf("read %d marked %+v; want %+v", i+1, m, want)
		}
	}
	for _, r := range tablesOf(t, readsHead+"1,astra,max,2026-10-11,1,0,0,yes\n", "pr,finding,grade\n").Reads {
		if r.Mark != nil {
			t.Errorf("a read of a table with no batch column marked %+v", r.Mark)
		}
	}
}

// The text prints the batches after the entries and before what the tally
// left out: the Builder batches in the charter's order, each with its keys,
// its state, and its counted tickets; then the reader batches in the file's,
// each named problem under its batch, a read naming a shared from under both;
// then what no batch holds, none of it among what is left out. --json
// carries the same under batches, each with its keys, its counted, an empty
// list where it counted none, its state, stopped_by and full_day where they
// hold, and named; and the batches' names.
func TestTheBatchesPrintAfterTheEntriesAndBeforeWhatIsLeftOut(t *testing.T) {
	ch := batchCharter(t, batch(t, "g", []int{2, 3}, 1, "2026-03-18", ""), batch(t, "c", []int{3}, 4, "2026-03-18", "2026-03-20"), batch(t, "m", []int{1}, 2, "2026-03-23", ""))
	all := shadowRecords{}
	all.shadowed("ex-0000001", "g", 2, march(18, 10), 1)
	all.shadowed("ex-0000002", "c", 3, march(19, 10), 1)
	all.shadowed("ex-0000003", "f", 3, march(19, 11), 1)
	text := oneBatch(astraHigh, "[1]", 4, "2026-03-18", "") + oneBatch(astraHigh, "[2]", 6, "2026-03-18", "")
	reads := marked + markedRead(1, "", "high", "2026-03-19", "1", "first", "1", "2026-03-18") + markedRead(2, "", "max", "2026-03-19", "3", "first", "1", "2026-03-18")
	readers, fileNamed := parseReaderBatches([]byte(text))
	rep := &Report{Project: "p", Uncommitted: []string{}, Entries: tallied(t, roster(t), &Tables{}), LeftOut: []string{"a row left out"},
		Batches: batchesOf(ch, all, readers, fileNamed, tablesOf(t, reads, "pr,finding,grade\n").Reads, march(22, 12))}
	var b strings.Builder
	printReport(&b, cli.Palette{}, rep)
	out := b.String()
	shared := ReadsFile + " row 2: batch 2026-03-18 is the from of 2 batches of entry " + astraHigh + ", so the read counts under none of them"
	at := -1
	for _, want := range []string{
		"\n" + opus + "  tier 4",
		"\nbuilder batch g  levels 2 and 3, count 1, from 2026-03-18\n  state          full: its ended is to be written 2026-03-19\n  counted        1 of 1: ex-0000001\n",
		"\nbuilder batch c  levels 3, count 4, from 2026-03-18, ended 2026-03-20\n  state          stopped with room left, at its ended\n  counted        1 of 4: ex-0000002\n",
		"\nbuilder batch m  levels 1, count 2, from 2026-03-23\n  state          not begun: its from is after today\n  counted        0 of 2\n",
		"\nreader batch " + astraHigh + "  levels 1, count 4", "  named          it shares its from", shared,
		"\nreader batch " + astraHigh + "  levels 2, count 6", shared,
		"\n  no batch       shadow run " + all["ex-0000003"][1].RunID,
		ReadsFile + " row 3: batch 2026-03-18 names no batch of entry " + astraMax,
		"\n  left out       a row left out\n",
	} {
		next := strings.Index(out[at+1:], want)
		if next < 0 {
			t.Fatalf("the text lacks %q after %d:\n%s", want, at, out)
		}
		at += 1 + next
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Batches struct {
			Builder []map[string]any `json:"builder"`
			Reader  []map[string]any `json:"reader"`
			Named   []string         `json:"named"`
		} `json:"batches"`
		LeftOut []string `json:"left_out"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Batches.Builder) != 3 {
		t.Fatalf("--json's Builder batches: %v", got.Batches.Builder)
	}
	g, c, m := fmt.Sprint(got.Batches.Builder[0]), fmt.Sprint(got.Batches.Builder[1]), fmt.Sprint(got.Batches.Builder[2])
	if g != "map[builder:g count:1 counted:[ex-0000001] from:2026-03-18 full_day:2026-03-19 levels:[2 3] named:[] state:full]" ||
		c != "map[builder:c count:4 counted:[ex-0000002] ended:2026-03-20 from:2026-03-18 levels:[3] named:[] state:stopped stopped_by:ended]" ||
		m != "map[builder:m count:2 counted:[] from:2026-03-23 levels:[1] named:[] state:not begun]" {
		t.Errorf("--json's Builder batches:\n%s\n%s\n%s", g, c, m)
	}
	if r := got.Batches.Reader; len(r) != 2 || r[0]["entry"] != astraHigh || r[0]["okayed"] != "a person, 2026-01-30" || r[0]["state"] != "open" || fmt.Sprint(r[0]["counted"]) != "[]" ||
		fmt.Sprint(r[0]["named"]) != fmt.Sprint([]string{rep.Batches.Reader[0].Named[0], shared}) {
		t.Errorf("--json's reader batches: %v", r)
	}
	if len(got.Batches.Named) != 2 || !slices.Equal(got.LeftOut, []string{"a row left out"}) {
		t.Errorf("--json's names of no batch %q, left out %q", got.Batches.Named, got.LeftOut)
	}
}

// The command's help names the reader batches' file by its path in the
// studio, what is said of one still at its old place, the batch column, the
// five states, and whose days each kind of batch counts in.
func TestTheTallysHelpNamesTheBatches(t *testing.T) {
	root := &cobra.Command{Use: "saasy"}
	RegisterCommands(root, &cli.Output{})
	cmd, _, err := root.Find([]string{"tally"})
	if err != nil {
		t.Fatal(err)
	}
	help := words(cmd.Long)
	for _, want := range []string{
		"Each [[batch]] of the studio's criteria/reader-shadows.toml, a reader batch, counts the rows of results/reviewers/reads.csv whose batch column is its from and whose entry is its entry",
		"Each [[shadow_batch]] of the charter, a Builder batch, counts its tickets by the count the daemon owes shadows by",
		"the first that holds: cancelled, its ended its from; not begun, its from after today; full, its count reached",
		"stopped, room left at an ended on or before today, or at a move of its roster entry, its since after its from, whichever came first, the move where its since is on or before the ended; or open.",
		"A Builder batch's days, and a claim's, are UTC days, as the charter's are; a reader batch's, and a read's day, are the studio's own, the machine's local days.",
		"a missing criteria/reader-shadows.toml holds no batch",
		"still keeps the file at blueprints/criteria/reader-shadows.toml", "with where to move it", "reads no batch from there",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("the help lacks %q:\n%s", want, cmd.Long)
		}
	}
}
