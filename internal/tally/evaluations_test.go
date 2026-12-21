package tally

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// evaluationsIn is a studio holding the readers' two tables and, in its
// evaluations' folder, a file of each name of records, each holding text.
func evaluationsIn(t *testing.T, records ...string) (studio, folder string) {
	t.Helper()
	studio = studioOf(t, readsHead, "pr,finding,grade\n")
	folder = filepath.Join(studio, filepath.FromSlash(EvaluationsDir))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range records {
		writeTable(t, filepath.Join(folder, name), "# an evaluation\n")
	}
	return studio, folder
}

// The last evaluation is read from the names in the studio's evaluations'
// folder alone: the record of the latest day, two of one day one evaluation
// with both names, and the evaluation before it the latest record of an
// earlier day; index.md passed over unnamed; and a name of no record's form,
// a date that is no day, a record's name with no words, a link, and a folder
// each named and not read. No record's content is opened: a record and a
// name of no record's form that cannot be read are listed all the same, and
// a link to a record inside the studio is named, never followed to the
// record it reaches.
func TestTheLastEvaluationIsReadFromTheFolderNamesAlone(t *testing.T) {
	studio, folder := evaluationsIn(t, "2026-11-30-the-first.md", "2026-12-20-the-second.md", "2026-12-20-a-recount.md", "2026-12-01-between.md", "index.md",
		"notes.txt", "2026-02-30-no-day.md", "2026-12-21-.md", "2026-12-21.md", "2026-12-22-unreadable.md", "unreadable.txt")
	writeTable(t, filepath.Join(studio, "elsewhere.md"), "a record kept elsewhere\n")
	if err := os.Symlink(filepath.Join("..", "..", "elsewhere.md"), filepath.Join(folder, "2026-12-23-a-link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(folder, "2026-12-24-a-folder.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"2026-12-22-unreadable.md", "unreadable.txt"} {
		if err := os.Chmod(filepath.Join(folder, name), 0); err != nil {
			t.Fatal(err)
		}
	}
	ev, named, err := readEvaluations(studio)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Day != "2026-12-22" || !slices.Equal(ev.Names, []string{"2026-12-22-unreadable.md"}) || ev.Before != "2026-12-20" || ev.NoFolder {
		t.Errorf("the last evaluation %+v", ev)
	}
	for name, why := range map[string]unread{"notes.txt": unreadName, "2026-02-30-no-day.md": unreadName, "2026-12-21-.md": unreadName, "2026-12-21.md": unreadName,
		"unreadable.txt": unreadName, "2026-12-23-a-link.md": unreadLink, "2026-12-24-a-folder.md": unreadFolder} {
		if !slices.Contains(named, EvaluationsDir+"/"+name+": "+why.words()) {
			t.Errorf("%s not named for %q: %q", name, why.words(), named)
		}
	}
	if len(named) != 7 || strings.Contains(strings.Join(named, "\n"), "index.md") {
		t.Errorf("named %d: %q", len(named), named)
	}
	// Two records of one day are one evaluation, named together, the one
	// before it the latest of an earlier day.
	if err := os.Remove(filepath.Join(folder, "2026-12-22-unreadable.md")); err != nil {
		t.Fatal(err)
	}
	if ev, _, err := readEvaluations(studio); err != nil || ev.Day != "2026-12-20" || !slices.Equal(ev.Names, []string{"2026-12-20-a-recount.md", "2026-12-20-the-second.md"}) || ev.Before != "2026-12-01" {
		t.Errorf("two records of one day: %+v, %v", ev, err)
	}
	// One record has no evaluation before it.
	only, _ := evaluationsIn(t, "2026-12-20-the-first.md")
	if ev, unread, err := readEvaluations(only); err != nil || ev.Day != "2026-12-20" || ev.Before != "" || len(unread) != 0 {
		t.Errorf("one record: %+v, %q, %v", ev, unread, err)
	}
	// A folder of no record has no evaluation, and is no missing folder.
	empty, _ := evaluationsIn(t, "index.md")
	if ev, unread, err := readEvaluations(empty); err != nil || ev.Day != "" || ev.NoFolder || len(unread) != 0 || ev.Names == nil {
		t.Errorf("a folder of no record: %+v, %q, %v", ev, unread, err)
	}
}

// A record's name is <YYYY-MM-DD>-<words>.md, its date a day on the calendar
// and its words not empty: the day it leads with is the record's, and every
// other name is no record's.
func TestARecordsNameIsADayThenWordsThenMd(t *testing.T) {
	for name, day := range map[string]string{
		"2026-12-20-the-first.md": "2026-12-20", "2024-02-29-a-leap-day.md": "2024-02-29", "2026-12-20-x.md": "2026-12-20",
		"2026-12-20-.md": "", "2026-12-20.md": "", "2026-12-20-the-first.txt": "", "2026-12-20-the-first.md.bak": "", "2026-13-01-no-month.md": "",
		"2025-02-29-no-leap-day.md": "", "2026-1-20-short.md": "", "20261220-joined.md": "", "index.md": "", "notes-2026-12-20.md": "",
	} {
		if got := recordDay(name); got != day {
			t.Errorf("%q is of day %q; want %q", name, got, day)
		}
		if isRecord(EvaluationsDir+"/"+name) != (day != "") {
			t.Errorf("%s/%s a record %v", EvaluationsDir, name, day != "")
		}
	}
	for _, path := range []string{"results/elsewhere/2026-12-20-the-first.md", EvaluationsDir + "/old/2026-12-20-the-first.md", "2026-12-20-the-first.md"} {
		if isRecord(path) {
			t.Errorf("%s is read as a record", path)
		}
	}
}

// The evaluations' folder is reached as the tables are: as a link that stays
// inside the studio it is followed, its records read through it; as a link
// that leads out of the studio it refuses the tally, naming the folder; and so
// does a file in its place, which cannot be listed.
func TestTheEvaluationsFolderIsReachedUnderTheTablesGuards(t *testing.T) {
	studio, folder := evaluationsIn(t)
	kept := filepath.Join(studio, "kept")
	if err := os.MkdirAll(kept, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTable(t, filepath.Join(kept, "2026-12-20-the-first.md"), "# an evaluation\n")
	replaceWith(t, folder, func() error { return os.Symlink(filepath.Join("..", "kept"), folder) })
	if ev, unread, err := readEvaluations(studio); err != nil || ev.Day != "2026-12-20" || len(unread) != 0 {
		t.Errorf("a link inside the studio: %+v, %q, %v", ev, unread, err)
	}
	outside := t.TempDir()
	writeTable(t, filepath.Join(outside, "2026-12-20-outside.md"), "# an evaluation\n")
	replaceWith(t, folder, func() error { return os.Symlink(outside, folder) })
	if _, _, err := readEvaluations(studio); err == nil || !strings.Contains(err.Error(), "the studio's "+EvaluationsDir+": ") {
		t.Errorf("a link out of the studio: %v", err)
	}
	replaceWith(t, folder, func() error { return os.WriteFile(folder, []byte("no folder\n"), 0o644) })
	if _, _, err := readEvaluations(studio); err == nil || !holds(err.Error(), "the studio's "+EvaluationsDir, "not a folder", "list") {
		t.Errorf("a file in the folder's place: %v", err)
	}
}

// A studio with no evaluations' folder has no evaluation, said on the
// evaluation's own line and in the JSON's last_evaluation, never as a missing
// table nor among what is left out; a folder of no record is said on that line
// as holding none.
func TestAMissingEvaluationsFolderIsSaidOnTheEvaluationsLineAlone(t *testing.T) {
	studio := studioOf(t, readsHead, "pr,finding,grade\n")
	tables, err := readTables(studio)
	if err != nil {
		t.Fatal(err)
	}
	ev, unread, err := readEvaluations(studio)
	if err != nil || !ev.NoFolder || ev.Day != "" || len(unread) != 0 {
		t.Fatalf("no folder: %+v, %q, %v", ev, unread, err)
	}
	rep := &Report{Project: "p", Studio: "/studio", Missing: tables.Missing, LastEvaluation: ev, LeftOut: []string{}}
	var text strings.Builder
	printReport(&text, cli.Palette{}, rep)
	line := lineOf(text.String(), "evaluation ")
	if !holds(line, "none", "no "+EvaluationsDir+" folder", "own past", "every case that holds now", "fires") || strings.Count(text.String(), EvaluationsDir) != 1 {
		t.Errorf("the evaluation's line %q:\n%s", line, text.String())
	}
	for _, m := range tables.Missing {
		if strings.Contains(m, EvaluationsDir) {
			t.Errorf("the folder among the missing tables: %q", m)
		}
	}
	raw, err := json.Marshal(rep)
	if err != nil || !strings.Contains(string(raw), `"last_evaluation":{"day":"","names":[],"before":"","no_folder":true}`) || strings.Contains(string(raw), `"missing":["`+EvaluationsDir) {
		t.Errorf("no folder in JSON: %s, %v", raw, err)
	}
	empty, _ := evaluationsIn(t)
	ev, _, err = readEvaluations(empty)
	if said := evaluationSaid(cli.Palette{}, ev); err != nil || ev.NoFolder || !holds(said, "none", EvaluationsDir, "no evaluation's record") || strings.Contains(said, "folder") {
		t.Errorf("a folder of no record: %+v, %q, %v", ev, said, err)
	}
}

// The evaluation's line names the last evaluation's day and the names of its
// records, and the day of the one before it or that there is none; a name
// that draws nothing is written so that it shows.
func TestTheEvaluationsLineSaysItsDayItsRecordsAndTheOneBefore(t *testing.T) {
	for _, c := range []struct {
		ev    Evaluation
		facts []string
		not   string
	}{
		{Evaluation{Day: "2026-12-20", Names: []string{"2026-12-20-a.md", "2026-12-20-b.md"}, Before: "2026-12-01"}, []string{"last", "2026-12-20-a.md", "2026-12-20-b.md", "before it", "2026-12-01"}, "none"},
		{Evaluation{Day: "2026-12-20", Names: []string{"2026-12-20-a.md"}}, []string{"last", "2026-12-20-a.md", "none before"}, "2026-12-01"},
		{Evaluation{Day: "2026-12-20", Names: []string{"2026-12-20-a" + string(rune(0x2028)) + "b.md"}}, []string{"2026-12-20-a?b.md"}, string(rune(0x2028))},
	} {
		said := evaluationSaid(cli.Palette{}, c.ev)
		// The day stands apart from the names that start with it.
		rest := said
		for _, name := range c.facts {
			rest = strings.ReplaceAll(rest, name, "")
		}
		if !holds(said, c.facts...) || !strings.Contains(rest, c.ev.Day) || strings.Contains(said, c.not) {
			t.Errorf("%+v said %q; want %q, the day %s, and not %q", c.ev, said, c.facts, c.ev.Day, c.not)
		}
	}
}

// Each reason a name of the evaluations' folder is not read says what the
// name is and that it is not read.
func TestEachNameTheEvaluationsFolderDoesNotReadSaysWhy(t *testing.T) {
	facts := map[unread][]string{
		unreadLink:   {"a link", "not read"},
		unreadFolder: {"a folder", "not read"},
		unreadKind:   {"not a regular file", "no evaluation's record", "not read"},
		unreadName:   {"<YYYY-MM-DD>-<words>.md", "a date that is a day", "no evaluation's record", "not read"},
	}
	for why := unreadLink; why <= unreadName; why++ {
		if want, ok := facts[why]; !ok || !holds(why.words(), want...) {
			t.Errorf("reason %d says %q, lacking one of %q", why, why.words(), want)
		}
	}
	if len(facts) != int(unreadName) {
		t.Errorf("%d reasons with facts, %d reasons", len(facts), unreadName)
	}
}
