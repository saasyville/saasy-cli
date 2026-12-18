package tally

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/safefs"
)

// The readers' rows, until the Inspector writes records of its own: the
// studio's hand-kept tables, read from its folder as they stand, uncommitted
// rows among them, at their paths in the studio's layout.
const (
	ReadsFile    = config.StudioReadsFile
	FindingsFile = config.StudioFindingsFile
)

// maxTable bounds one table read.
const maxTable = 16 << 20

// Reader is what a reader's name in the tables stands for: the harness and
// the exact model of an entry of the Inspector's review kind, its effort the
// row's own.
type Reader struct {
	Harness, Model string
}

// Readers is the one table of the readers' names the studio's tables hold: a
// name it lacks is refused, naming its row.
var Readers = map[string]Reader{
	"opus-5.5":   {config.VendorClaudeCode, "claude-opus-5-5"},
	"astra":      {config.VendorCodex, "gpt-6-astra"},
	"astra-6.3":  {config.VendorCodex, "gpt-6.3-astra"},
	"fable-5.1":  {config.VendorClaudeCode, "claude-fable-5-1"},
	"sonnet-5.5": {config.VendorClaudeCode, "claude-sonnet-5-5"},
}

// unplaced are the efforts that name no entry: a row of one is left out of
// its reader's counts and named, as the ladder cannot place it.
var unplaced = []string{"", "session"}

// Severities are a finding's grades, highest first.
var Severities = []string{"high", "medium-high", "medium", "medium-low", "low"}

// Outcomes are how a finding was answered: fixed, backlog, and dropped are
// held, and so is an empty outcome, every row written before outcomes were
// (heldOutcomes); wrong and intentional are not, and are left out of every
// held count.
var (
	Outcomes     = []string{"fixed", "backlog", "dropped", "wrong", "intentional"}
	heldOutcomes = []string{"", "fixed", "backlog", "dropped"}
)

// The tables' columns the tally reads, by name, as the studio keeps them: a
// read's day, pull request, reader and effort, and its held highs,
// medium-highs, and mediums, which a reader's count starts at; a finding's
// pull request, text, and grade. A table without the others it reads reads as
// before, each cell of them empty: either table's repo, the repository its
// pull request is of, which a project of more than one repository needs, as
// each numbers its pull requests from 1; a read's outcomes, yes where its
// findings at every grade were written with their outcomes; a finding's
// reader, effort, found, yes where that reader found it, outcome, and date,
// its read's day; and a read's batch, the from of the reader batch it was
// read under, with its read_kind and round, which that batch judges it by
// (BatchMark).
var (
	readColumns    = []string{"pr", "reader", "effort", "date", "held_h", "held_mh", "held_m"}
	findingColumns = []string{"pr", "finding", "grade"}
)

// byOutcomeAlone ends the words of a finding left out of its reader's
// findings by outcome and grade, and held or not as its outcome says;
// outOfFindings those of one whose repo matches none of the project's pull
// requests, held for none.
const (
	outOfFindings  = "so it is left out of its reader's findings by outcome and grade"
	byOutcomeAlone = outOfFindings + " alone"
)

// Read is one row of reads.csv: a reader's read of a pull request on a day,
// a first read, a fix's, a round's, or a data read alike, and the highs,
// medium-highs, and mediums it held, from its own row; Outcomes whether it
// carries outcomes yes. Repo is the row's repo as written, its pull request's
// repository, "" where it gives none. Mark is what the row holds for the
// reader batch its batch names, nil where its batch is empty.
type Read struct {
	Line     int
	Day      string
	PR       int
	Repo     string
	Reader   string
	Key      config.Key
	Held     int
	Outcomes bool
	Mark     *BatchMark
}

// BatchMark is what a read marked with a reader batch holds for it: Batch,
// its batch as written, the from of the batch it was read under; Kind and
// Round, its read_kind and round as written, each "" where its column is
// missing or its row ends before it; and Day, its date's day as the studio
// writes one, a time's in the machine's own zone.
type BatchMark struct {
	Batch, Kind, Round string
	Day                charter.Day
}

// Finding is one row of findings.csv: a finding on a pull request at its
// grade, held or not, one row for each reader of the pull request, Held
// whether its outcome is. Counted is whether the row counts in its reader's
// findings by outcome and grade: found by it, with an outcome, a day (Day),
// and an effort that places it in an entry (Key). Repo is as a Read's.
// uncounted is why a row found with an outcome is not Counted, "" for none,
// and unmatched whether Tally found its repo the repository of none of the
// project's pull requests of its number.
type Finding struct {
	Line      int
	PR        int
	Repo      string
	Finding   string
	Grade     string
	Outcome   string
	Held      bool
	Counted   bool
	Key       config.Key
	Day       string
	uncounted string
	unmatched bool
}

// byOutcome ends the finding's words where it is left out of its reader's
// findings by outcome and grade: alone, unless Tally found its repo matches
// none of the project's pull requests, which holds it for none.
func (f Finding) byOutcome() string {
	if f.unmatched {
		return outOfFindings
	}
	return byOutcomeAlone
}

// uncountedName names the finding left out of its reader's findings by
// outcome and grade, for why it is.
func (f Finding) uncountedName() string {
	return fmt.Sprintf("%s row %d: %s, %s", FindingsFile, f.Line, f.uncounted, f.byOutcome())
}

// Tables are the two tables read: the rows loaded, and each row that does not
// count whole, by its file and line and why (Report.LeftOut). Marked holds
// each pull request's number a row of reads.csv that gives no repo reads, a
// row left out of the counts among them, and whether every one of those rows
// carries outcomes yes, and MarkedIn the same of the rows that give one, by
// their repo and number.
// marking are the rows Marked and MarkedIn are of, each by its line, its
// repo, and its number: Tally names each that gives no repo where its number
// is more than one repository's, taking the number out of Marked, and each
// whose repo matches none (Tables.match).
type Tables struct {
	Reads    []Read
	Findings []Finding
	Marked   map[int]bool
	MarkedIn map[RepoPR]bool
	LeftOut  []string
	marking  []marker
}

// RepoPR is a pull request as a row names it with its repo: the repository's
// path on its host, as the pull request's address holds it (owner/name on
// GitHub), and the number.
type RepoPR struct {
	Repo string
	PR   int
}

// marker is a row of reads.csv that marks a pull request, by its line, and
// the repo and number it names it by, its repo "" where it gives none.
type marker struct {
	line, pr int
	repo     string
}

// mark puts a row's outcomes mark on the pull request at: yes while every
// row of it carries yes.
func mark[K comparable](marks map[K]bool, at K, yes bool) {
	was, seen := marks[at]
	marks[at] = yes && (was || !seen)
}

// table reads one CSV of the studio's by its columns' names: need the ones it
// must have, each row a map of every column.
func table(root *os.Root, rel string, need []string) ([]map[string]string, error) {
	raw, err := safefs.ReadIn(root, rel, maxTable)
	if err != nil {
		return nil, fmt.Errorf("the studio's %s: %w", rel, err)
	}
	cr := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))))
	cr.FieldsPerRecord = -1
	header, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("the studio's %s: its header: %w", rel, err)
	}
	for i := range header {
		header[i] = strings.TrimSpace(header[i])
	}
	for _, name := range need {
		if !contains(header, name) {
			return nil, fmt.Errorf("the studio's %s has no %s column; the tally reads %s by name", rel, name, strings.Join(need, ", "))
		}
	}
	var rows []map[string]string
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			return rows, nil
		}
		if err != nil {
			return nil, fmt.Errorf("the studio's %s: %w", rel, err)
		}
		row := map[string]string{}
		for i, name := range header {
			if i < len(rec) {
				row[name] = strings.TrimSpace(rec[i])
			}
		}
		rows = append(rows, row)
	}
}

// readTables reads reads.csv and findings.csv from the studio's folder, as
// they stand, by the columns the tally reads. A read's reader's name Readers
// lacks refuses them, naming its row, and so does a finding's that carries an
// outcome; a read whose effort places it in no entry, and a row whose pull
// request, date, or held count cannot be read (a pull request written 6+7
// among them), or whose grade or outcome is none, is left out and named. A
// held count's empty cell is 0, as the older rows leave the medium-highs'
// empty. A finding its reader found with an outcome, whose effort places it
// in no entry or whose date is no day, is left out of its reader's findings
// by outcome and grade, and named as left out of them alone, held or not as
// its outcome says: Tally, which matches each row to one of the project's
// pull requests by its repo and number, takes that name away where it takes
// the row out, and drops its alone where the row's repo matches none, which
// holds the finding for none (Tables.match). A read not left out whose batch
// is set keeps what its reader batch judges it by (BatchMark); a row left out
// keeps its own name, and no batch counts it.
func readTables(studio string) (*Tables, error) {
	root, err := os.OpenRoot(studio)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	reads, err := table(root, ReadsFile, readColumns)
	if err != nil {
		return nil, err
	}
	findings, err := table(root, FindingsFile, findingColumns)
	if err != nil {
		return nil, err
	}
	t := &Tables{Marked: map[int]bool{}, MarkedIn: map[RepoPR]bool{}}
	leave := func(rel string, line int, format string, args ...any) {
		t.LeftOut = append(t.LeftOut, fmt.Sprintf("%s row %d: %s", rel, line, fmt.Sprintf(format, args...)))
	}
	for i, row := range reads {
		line := i + 2
		r, ok := Readers[row["reader"]]
		if !ok {
			return nil, unknownReader(ReadsFile, line, row["reader"])
		}
		pr, perr := strconv.Atoi(row["pr"])
		repo, marked := row["repo"], row["outcomes"] == "yes"
		if perr == nil && pr > 0 {
			if repo == "" {
				mark(t.Marked, pr, marked)
			} else {
				mark(t.MarkedIn, RepoPR{repo, pr}, marked)
			}
			t.marking = append(t.marking, marker{line, pr, repo})
		}
		day, derr := dayOf(row["date"])
		held, bad := 0, ""
		for _, name := range []string{"held_h", "held_mh", "held_m"} {
			n, err := strconv.Atoi(row[name])
			switch {
			case row[name] == "":
			case err != nil || n < 0:
				bad = name
			default:
				held += n
			}
		}
		switch effort := row["effort"]; {
		case contains(unplaced, effort):
			leave(ReadsFile, line, "effort %q places the read in no entry, so the ladder cannot count it", effort)
		case perr != nil || pr <= 0:
			leave(ReadsFile, line, "pr %q is no pull request's number", printable(row["pr"]))
		case derr != nil:
			leave(ReadsFile, line, "date %q is no day", printable(row["date"]))
		case bad != "":
			leave(ReadsFile, line, "%s %q is no count", bad, printable(row[bad]))
		default:
			key := config.Key{Role: config.RoleInspector, Kind: config.KindReview, Harness: r.Harness, Model: r.Model, Effort: effort}
			read := Read{Line: line, Day: day, PR: pr, Repo: repo, Reader: row["reader"], Key: key, Held: held, Outcomes: marked}
			if batch := row["batch"]; batch != "" {
				read.Mark = &BatchMark{Batch: batch, Kind: row["read_kind"], Round: row["round"], Day: studioDay(row["date"])}
			}
			t.Reads = append(t.Reads, read)
		}
	}
	for i, row := range findings {
		line := i + 2
		outcome := row["outcome"]
		r, ok := Readers[row["reader"]]
		if outcome != "" && !ok {
			return nil, unknownReader(FindingsFile, line, row["reader"])
		}
		pr, perr := strconv.Atoi(row["pr"])
		switch grade := row["grade"]; {
		case perr != nil || pr <= 0:
			leave(FindingsFile, line, "pr %q is no pull request's number", printable(row["pr"]))
		case !contains(Severities, grade):
			leave(FindingsFile, line, "grade %q is none of %s", printable(grade), strings.Join(Severities, ", "))
		case outcome != "" && !contains(Outcomes, outcome):
			leave(FindingsFile, line, "outcome %q is none of %s", printable(outcome), strings.Join(Outcomes, ", "))
		default:
			f := Finding{Line: line, PR: pr, Repo: row["repo"], Finding: row["finding"], Grade: grade, Outcome: outcome, Held: contains(heldOutcomes, outcome)}
			if outcome != "" && row["found"] == "yes" {
				day, derr := dayOf(row["date"])
				switch effort := row["effort"]; {
				case contains(unplaced, effort):
					f.uncounted = fmt.Sprintf("effort %q places the finding in no entry", effort)
				case derr != nil:
					f.uncounted = fmt.Sprintf("date %q is no day", printable(row["date"]))
				default:
					f.Counted, f.Day = true, day
					f.Key = config.Key{Role: config.RoleInspector, Kind: config.KindReview, Harness: r.Harness, Model: r.Model, Effort: effort}
				}
				if f.uncounted != "" {
					t.LeftOut = append(t.LeftOut, f.uncountedName())
				}
			}
			t.Findings = append(t.Findings, f)
		}
	}
	return t, nil
}

// unknownReader refuses the studio's tables for a row of rel whose reader's
// name Readers lacks.
func unknownReader(rel string, line int, name string) error {
	return fmt.Errorf("the studio's %s, row %d: reader %q is not a name the tally knows (%s); a reader's name maps to an entry through saasy's table of them, which a new name is added to", rel, line, printable(name), strings.Join(readerNames(), ", "))
}

// dayOf is a table's date as its day, YYYY-MM-DD, from a day or a time.
func dayOf(s string) (string, error) {
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return t.Format(time.DateOnly), nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return "", err
	}
	return t.UTC().Format(time.DateOnly), nil
}

// studioDay is a table's date, one dayOf reads, as the studio's own day: a
// day as written, and a time's day in the machine's own zone, where the
// studio writes its days, as a reader batch's are.
func studioDay(s string) charter.Day {
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return charter.DayOf(t)
	}
	t, _ := time.Parse(time.RFC3339, s)
	return charter.DayOf(t.Local())
}

func readerNames() []string {
	names := make([]string, 0, len(Readers))
	for name := range Readers {
		names = append(names, name)
	}
	sortStrings(names)
	return names
}
