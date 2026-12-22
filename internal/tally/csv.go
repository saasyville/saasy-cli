package tally

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/safefs"
)

// The readers' rows, and the Chief's checks and the shadows' comparisons,
// until the records hold them: the studio's hand-kept tables, read from its
// folder as they stand, uncommitted rows among them, at their paths in the
// studio's layout. The first two are needed; the last two, missing, read as
// empty.
const (
	ReadsFile       = config.StudioReadsFile
	FindingsFile    = config.StudioFindingsFile
	ChecksFile      = config.StudioChecksFile
	ComparisonsFile = config.StudioComparisonsFile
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
// row of a name it lacks is left out of that reader's counts and named, and
// such a read of a pull request is still another reader of its read.
var Readers = map[string]Reader{
	"opus-5.5":   {config.VendorClaudeCode, "claude-opus-5-5"},
	"opus-5.6":   {config.VendorClaudeCode, "claude-opus-5-6"},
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

// Outcome is how a finding was answered, read once from findings.csv's
// outcome cell (outcomeOf): OutcomeNone for an empty cell, every row written
// before outcomes were, or one of the six words of Outcomes.
type Outcome int

const (
	OutcomeNone Outcome = iota
	OutcomeFixed
	OutcomeBacklog
	OutcomeDropped
	OutcomeHeld
	OutcomeWrong
	OutcomeIntentional
)

// Outcomes are the outcomes' words as findings.csv writes them, in the order
// Outcome numbers them and a reader's findings by outcome print them.
var Outcomes = []string{"fixed", "backlog", "dropped", "held", "wrong", "intentional"}

// outcomeOf is an outcome cell's outcome: OutcomeNone where it is empty, the
// outcome its words name exactly, and false for any other words, whose row is
// left out.
func outcomeOf(cell string) (Outcome, bool) {
	if cell == "" {
		return OutcomeNone, true
	}
	if i := slices.Index(Outcomes, cell); i >= 0 {
		return Outcome(i + 1), true
	}
	return OutcomeNone, false
}

// String is the outcome's word, "" for none.
func (o Outcome) String() string {
	if o < OutcomeFixed || int(o) > len(Outcomes) {
		return ""
	}
	return Outcomes[o-1]
}

// held reports whether a finding of the outcome is held: every outcome but
// wrong and intentional, which are left out of every held count, none among
// them.
func (o Outcome) held() bool { return o != OutcomeWrong && o != OutcomeIntentional }

// settled reports whether a row of round comparison of the outcome counts as
// a finding of its pull request, joined to another of its text where one
// stands: fixed, backlog, dropped, wrong, and intentional. A row of round
// comparison held or of none counts in its shadow's paired findings alone.
func (o Outcome) settled() bool { return o != OutcomeNone && o != OutcomeHeld }

// CheckResult is a run of the Chief's check's result, read once from
// chief-checks.csv's result cell (checkResults): CheckNone where the ticket
// holds no check. Its zero value is no result, a build with no round 1 row or
// with rows that disagree, whose check is unknown.
type CheckResult int

const (
	CheckPassed CheckResult = iota + 1
	CheckFailed
	CheckSkipped
	CheckNone
)

// CheckResults are the results' words as chief-checks.csv writes them, in the
// order a row left out names them; checkResults the results by them.
var (
	CheckResults = []string{"passed", "failed", "skipped", "none"}
	checkResults = map[string]CheckResult{"passed": CheckPassed, "failed": CheckFailed, "skipped": CheckSkipped, "none": CheckNone}
)

// String is the result's word, "" for none.
func (r CheckResult) String() string {
	if r < CheckPassed || int(r) > len(CheckResults) {
		return ""
	}
	return CheckResults[r-1]
}

// clean reports whether the result lets a build be a clean first build:
// passed, or none where the ticket holds no check.
func (r CheckResult) clean() bool { return r == CheckPassed || r == CheckNone }

// noBuilder is the word missed_by writes where no build is at fault.
const noBuilder = "none"

// The tables' columns the tally reads, by name, as the studio keeps them: a
// read's day, pull request, reader and effort, and its held highs,
// medium-highs, and mediums, a cell no count leaving it out; a finding's pull
// request, text, and grade. A table without the others it reads reads as
// before, each cell of them empty: either table's repo, the repository its
// pull request is of, which a project of more than one repository needs, as
// each numbers its pull requests from 1, and round, 1, 2, and on, or
// comparison for a finding a shadow's comparison added; a read's outcomes, yes
// where its findings at every grade were written with their outcomes, and
// risk_level, its pull request's level; a finding's reader, effort, found, yes
// where that reader found it, outcome, date, its read's day, cause, why it was
// there, traced_to, the pull request an earlier-code finding is traced to,
// run_only, yes where it could only show when the code ran, missed_by, the
// Builders whose builds it counts against, and likelihood, read and counted
// nowhere yet; and a read's batch, the from of the reader batch it was read
// under, with its read_kind and round, which that batch judges it by
// (BatchMark), read_kind also set against the records' fix. A check's pull
// request, round, and result, its repo and date where they stand; a
// comparison's ticket, lead pull request, level, the shadow's Builder, and the
// Builder its comparer preferred, its others (comparisonColumns) where they
// stand.
var (
	readColumns       = []string{"pr", "reader", "effort", "date", "held_h", "held_mh", "held_m"}
	findingColumns    = []string{"pr", "finding", "grade"}
	checkColumns      = []string{"pr", "round", "result"}
	comparisonColumns = []string{"ticket", "pr", "level", "builder", "preferred"}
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
// the studio's own (studioDay), a first read, a fix's, a round's, or a data
// read alike. Repo is the row's repo as written, its pull request's
// repository, "" where it gives none, and Round its round as written; its
// outcomes mark and its risk_level are its pull request's, kept by
// Tables.Marked, Tables.MarkedIn, and Tables.readers. Mark is what the row
// holds for the reader batch its batch names, nil where its batch is empty.
type Read struct {
	Line   int
	Day    string
	PR     int
	Repo   string
	Round  string
	Reader string
	Key    config.Key
	Mark   *BatchMark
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
// grade, held or not, one row for each reader of the pull request, Outcome
// its outcome, Held whether it is, and Found whether its row says that reader, Reader
// and Effort as written, found it. Counted is whether the row counts in its
// reader's findings by outcome and grade: found by it, with an outcome, a
// day, and a reader's name and an effort that place it in an entry (Key).
// Day is its date's day, the studio's own (studioDay), "" where it is no day.
// Repo is as a Read's, and Round, TracedTo, and Likelihood are as written;
// RunOnly is whether its run_only is yes. MissedBy are the Builders its
// missed_by names, by their names in the charter, none where it is none or
// empty, and missedWritten whether it writes one, none among them: a row
// written before the column writes none. cause is its cause cell's (causeOf),
// and compared whether its round is comparison, a finding a shadow's
// comparison added or wrote again, which counts in no reader's summary and is
// named for none of a reader's reasons; pairedOnly whether its outcome is not
// settled too (Outcome.settled), counted in its shadow's paired findings alone.
// uncounted is why a row found with an outcome is not Counted, "" for none,
// and unmatched whether Tally found its repo the repository of none of the
// project's pull requests of its number.
type Finding struct {
	Line          int
	PR            int
	Repo          string
	Round         string
	Finding       string
	Grade         string
	Outcome       Outcome
	Held          bool
	Reader        string
	Effort        string
	Found         bool
	TracedTo      string
	RunOnly       bool
	MissedBy      []string
	Likelihood    string
	Counted       bool
	Key           config.Key
	Day           string
	cause         cause
	compared      bool
	pairedOnly    bool
	missedWritten bool
	uncounted     string
	unmatched     bool
}

// Check is one row of chief-checks.csv: a run of the Chief's check of a pull
// request's round, Result its result, Day its date's day as the studio writes
// one, "" where it is none.
type Check struct {
	Line   int
	PR     int
	Repo   string
	Round  string
	Result CheckResult
	Day    string
}

// Comparison is one row of comparisons.csv: one comparer's call, in one
// order, on the shadow of Ticket by Builder beside its lead, the pull request
// PR and Repo name, PR 0 where the row gives none, at Level, the lead's run's
// at its claim; or, with no Comparer, a shadow not compared. Shadow is its
// last run's ID's first eight characters, "" for one owed and never started;
// Preferred the Builder the comparer prefers, or both; Day its date's day as
// the studio writes one, "" where it is none. The rest are as written.
type Comparison struct {
	Line      int
	Ticket    string
	PR        int
	Repo      string
	Level     int
	Builder   string
	Preferred string
	Shadow    string
	Batch     string
	Comparer  string
	Effort    string
	Provider  string
	First     string
	Day       string
	Notes     string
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

// Tables are the four tables read: the rows loaded, and each row that does
// not count whole, by its file and line and why (Report.LeftOut); Missing says
// each of the two that may be missing that is, which reads as empty
// (Report.Missing). Marked holds each pull request's number a row of
// reads.csv that gives no repo reads, a row left out of the counts among them,
// and whether every one of those rows carries outcomes yes, and MarkedIn the
// same of the rows that give one, by their repo and number: the tests read the
// marks there, and no count does, each count reading a pull request's mark
// from readers, by the pull request each is matched to (readingOf).
// marking are the rows Marked and MarkedIn are of, each by its line, its
// repo, and its number: Tally names each that gives no repo where its number
// is more than one repository's, taking the number out of Marked, and each
// whose repo matches none (Tables.match). readers are the same rows, kept
// apart from Reads, which the reader batches count: each the other reader of
// its pull request's reads of its round, whatever leaves it out of its own
// counts, and each giving its pull request's outcomes mark and level, and a
// build's round 1 read_kind. Evaluation is the last evaluation the studio's
// records name (readEvaluations), none where it is the zero value, which the
// own past and the flag are judged against. Summary is what Tally's readers'
// summary says beside its entries, Builders what its Builders' summary says,
// and Flag the cases of its flag that fire.
type Tables struct {
	Reads       []Read
	Findings    []Finding
	Checks      []Check
	Comparisons []Comparison
	Marked      map[int]bool
	MarkedIn    map[RepoPR]bool
	LeftOut     []string
	Missing     []string
	Evaluation  Evaluation
	Summary     ReadersReport
	Builders    BuildersReport
	Flag        []Case
	marking     []marker
	readers     []readRow
}

// readRow is a row of reads.csv whose pr is a positive number, counted for
// its reader or left out of its own counts: its line, pull request, round,
// reader's name, effort, and read_kind as written, its risk_level as a level,
// 0 for none, and whether it carries outcomes yes.
type readRow struct {
	line, pr                          int
	repo, round, reader, effort, kind string
	level                             int
	outcomes                          bool
}

// RepoPR is a pull request as a row names it with its repo: the repository's
// path on its host, as the pull request's address holds it (owner/name on
// GitHub), and the number.
type RepoPR struct {
	Repo string
	PR   int
}

// marker is a row of reads.csv that marks a pull request, by its line, and
// the repo and number it names it by, its repo "" where it gives none. A row
// whose reader's name Readers lacks (unknown) keeps that name, reader, and,
// in named, the index in Tables.LeftOut of its name, which says it is still
// another reader of its read until Tables.match finds whose pull request it
// is cannot be told.
type marker struct {
	line, pr     int
	repo, reader string
	unknown      bool
	named        int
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
	return parseTable(raw, rel, need)
}

// optionalTable is table for one of the tables that may be missing: missing
// is true, and no row read, where it is not in the studio; any other refusal
// of its guards refuses it as table does.
func optionalTable(root *os.Root, rel string, need []string) (rows []map[string]string, missing bool, err error) {
	raw, err := safefs.ReadIn(root, rel, maxTable)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, true, nil
	case err != nil:
		return nil, false, fmt.Errorf("the studio's %s: %w", rel, err)
	}
	rows, err = parseTable(raw, rel, need)
	return rows, false, err
}

// missingSaid says what a missing table of rel holds: nothing, and what
// follows from it.
func missingSaid(rel string) string {
	so := "so no build has a check row, and each clean first build is counted as check unknown"
	if rel == ComparisonsFile {
		so = "so no shadow is compared"
	}
	return fmt.Sprintf("%s is not in the studio, and reads as empty: %s", rel, so)
}

// parseTable reads the text of the table rel as table does.
func parseTable(raw []byte, rel string, need []string) ([]map[string]string, error) {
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
// they stand, by the columns the tally reads. A read whose reader's name
// Readers lacks or whose effort places it in no entry, and a row whose pull
// request, date, or held count cannot be read (a pull request written 6+7
// among them), or whose grade or outcome is none, is left out and named; a
// read left out whose pr is a positive number is still another reader of its
// read. A held count's empty cell is 0, as the older rows leave the
// medium-highs' empty. A finding its reader found with an outcome, whose reader's name
// Readers lacks, whose effort places it in no entry, or whose date is no day,
// is left out of its reader's findings by outcome and grade, and named as left
// out of them alone, held or not as its outcome says: Tally, which matches
// each row to one of the project's pull requests by its repo and number,
// takes that name away where it takes the row out, and drops its alone where
// the row's repo matches none, which holds the finding for none
// (Tables.match). A read not left out whose batch is set keeps what its reader
// batch judges it by (BatchMark); a row left out keeps its own name, and no
// batch counts it. A finding of round comparison is named for none of these:
// it is no reader's. chief-checks.csv and comparisons.csv are read beside
// them, each missing read as empty and said in Missing: a check whose pr is no
// positive number or whose result is none of CheckResults, and a comparison
// whose pr is given and no positive number or whose level is none of 1 to 5,
// is left out and named.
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
	t := &Tables{Marked: map[int]bool{}, MarkedIn: map[RepoPR]bool{}, Missing: []string{}}
	leave := func(rel string, line int, format string, args ...any) {
		t.LeftOut = append(t.LeftOut, fmt.Sprintf("%s row %d: %s", rel, line, fmt.Sprintf(format, args...)))
	}
	for i, row := range reads {
		line := i + 2
		r, known := Readers[row["reader"]]
		pr, perr := strconv.Atoi(row["pr"])
		repo, marked, numbered := row["repo"], row["outcomes"] == "yes", perr == nil && pr > 0
		if numbered {
			if repo == "" {
				mark(t.Marked, pr, marked)
			} else {
				mark(t.MarkedIn, RepoPR{repo, pr}, marked)
			}
			// The name of a reader Readers lacks takes the next place in
			// LeftOut, below, whatever else the row lacks.
			t.marking = append(t.marking, marker{line: line, pr: pr, repo: repo, reader: row["reader"], unknown: !known, named: len(t.LeftOut)})
			t.readers = append(t.readers, readRow{line: line, pr: pr, repo: repo, round: row["round"], reader: row["reader"], effort: row["effort"], kind: row["read_kind"], level: levelOf(row["risk_level"]), outcomes: marked})
		}
		dated := isDay(row["date"])
		bad := ""
		for _, name := range []string{"held_h", "held_mh", "held_m"} {
			if n, err := strconv.Atoi(row[name]); row[name] != "" && (err != nil || n < 0) {
				bad = name
			}
		}
		switch effort := row["effort"]; {
		case !known:
			t.LeftOut = append(t.LeftOut, unknownRead(line, row["reader"], numbered))
		case contains(unplaced, effort):
			leave(ReadsFile, line, "effort %q places the read in no entry, so the ladder cannot count it", effort)
		case perr != nil || pr <= 0:
			leave(ReadsFile, line, "pr %q is no pull request's number", printable(row["pr"]))
		case !dated:
			leave(ReadsFile, line, "date %q is no day", printable(row["date"]))
		case bad != "":
			leave(ReadsFile, line, "%s %q is no count", bad, printable(row[bad]))
		default:
			key := config.Key{Role: config.RoleInspector, Kind: config.KindReview, Harness: r.Harness, Model: r.Model, Effort: effort}
			read := Read{Line: line, Day: studioDay(row["date"]).String(), PR: pr, Repo: repo, Round: row["round"], Reader: row["reader"], Key: key}
			if batch := row["batch"]; batch != "" {
				read.Mark = &BatchMark{Batch: batch, Kind: row["read_kind"], Round: row["round"], Day: studioDay(row["date"])}
			}
			t.Reads = append(t.Reads, read)
		}
	}
	for i, row := range findings {
		line := i + 2
		outcome, answered := outcomeOf(row["outcome"])
		r, known := Readers[row["reader"]]
		pr, perr := strconv.Atoi(row["pr"])
		switch grade := row["grade"]; {
		case perr != nil || pr <= 0:
			leave(FindingsFile, line, "pr %q is no pull request's number", printable(row["pr"]))
		case !contains(Severities, grade):
			leave(FindingsFile, line, "grade %q is none of %s", printable(grade), strings.Join(Severities, ", "))
		case !answered:
			leave(FindingsFile, line, "outcome %q is none of %s", printable(row["outcome"]), strings.Join(Outcomes, ", "))
		default:
			f := Finding{Line: line, PR: pr, Repo: row["repo"], Round: row["round"], Finding: row["finding"], Grade: grade, Outcome: outcome, Held: outcome.held(),
				Reader: row["reader"], Effort: row["effort"], Found: row["found"] == "yes", TracedTo: row["traced_to"], RunOnly: row["run_only"] == "yes",
				MissedBy: missedBy(row["missed_by"]), Likelihood: row["likelihood"],
				cause: causeOf(row["cause"]), compared: row["round"] == comparisonRound, missedWritten: row["missed_by"] != ""}
			f.pairedOnly = f.compared && !outcome.settled()
			dated := isDay(row["date"])
			if dated {
				f.Day = studioDay(row["date"]).String()
			}
			if outcome != OutcomeNone && f.Found && !f.compared {
				switch effort := row["effort"]; {
				case !known:
					f.uncounted = unknownReader(row["reader"])
				case contains(unplaced, effort):
					f.uncounted = fmt.Sprintf("effort %q places the finding in no entry", effort)
				case !dated:
					f.uncounted = fmt.Sprintf("date %q is no day", printable(row["date"]))
				default:
					f.Counted = true
					f.Key = config.Key{Role: config.RoleInspector, Kind: config.KindReview, Harness: r.Harness, Model: r.Model, Effort: effort}
				}
				if f.uncounted != "" {
					t.LeftOut = append(t.LeftOut, f.uncountedName())
				}
			}
			t.Findings = append(t.Findings, f)
		}
	}
	checks, missing, err := optionalTable(root, ChecksFile, checkColumns)
	if err != nil {
		return nil, err
	}
	if missing {
		t.Missing = append(t.Missing, missingSaid(ChecksFile))
	}
	for i, row := range checks {
		line := i + 2
		pr, perr := strconv.Atoi(row["pr"])
		result, known := checkResults[row["result"]]
		switch {
		case perr != nil || pr <= 0:
			leave(ChecksFile, line, "pr %q is no pull request's number", printable(row["pr"]))
		case !known:
			leave(ChecksFile, line, "result %q is none of %s", printable(row["result"]), strings.Join(CheckResults, ", "))
		default:
			t.Checks = append(t.Checks, Check{Line: line, PR: pr, Repo: row["repo"], Round: row["round"], Result: result, Day: dayOf(row["date"])})
		}
	}
	comparisons, missing, err := optionalTable(root, ComparisonsFile, comparisonColumns)
	if err != nil {
		return nil, err
	}
	if missing {
		t.Missing = append(t.Missing, missingSaid(ComparisonsFile))
	}
	for i, row := range comparisons {
		line := i + 2
		pr, perr := strconv.Atoi(row["pr"])
		level := levelOf(row["level"])
		switch {
		case row["pr"] != "" && (perr != nil || pr <= 0):
			leave(ComparisonsFile, line, "pr %q is no pull request's number", printable(row["pr"]))
		case level == 0:
			leave(ComparisonsFile, line, "level %q is none of %d to %d", printable(row["level"]), charter.MinThreatLevel, charter.MaxThreatLevel)
		default:
			t.Comparisons = append(t.Comparisons, Comparison{Line: line, Ticket: row["ticket"], PR: pr, Repo: row["repo"], Level: level, Builder: row["builder"], Preferred: row["preferred"],
				Shadow: row["shadow"], Batch: row["batch"], Comparer: row["comparer"], Effort: row["effort"], Provider: row["provider"], First: row["first"], Day: dayOf(row["date"]), Notes: row["notes"]})
		}
	}
	return t, nil
}

// missedBy are the Builders a missed_by cell names, its names joined by ;
// each trimmed, none for none or an empty cell.
func missedBy(cell string) []string {
	var names []string
	for _, name := range strings.Split(cell, ";") {
		if name = strings.TrimSpace(name); name != "" && name != noBuilder {
			names = append(names, name)
		}
	}
	return names
}

// dayOf is a table's date as the studio's day, "" where it is none.
func dayOf(date string) string {
	if !isDay(date) {
		return ""
	}
	return studioDay(date).String()
}

// unknownReader says that a row's reader's name is none Readers holds, naming
// those it does.
func unknownReader(name string) string {
	return fmt.Sprintf("reader %q is not a name the tally knows (%s; a reader's name maps to an entry through saasy's table of them, which a new name is added to)", printable(name), strings.Join(readerNames(), ", "))
}

// unknownRead names the read of reads.csv at line whose reader's name is
// none Readers holds, saying it is still another reader of its read where
// another is, its pr a positive number whose pull request can be told.
func unknownRead(line int, name string, another bool) string {
	said := fmt.Sprintf("%s row %d: %s, so no entry counts the read", ReadsFile, line, unknownReader(name))
	if another {
		said += ", which is still another reader of its read"
	}
	return said
}

// levelOf is a risk_level cell as a level, 1 to 5, and 0 for any other cell,
// an empty one among them.
func levelOf(cell string) int {
	n, err := strconv.Atoi(cell)
	if err != nil || n < charter.MinThreatLevel || n > charter.MaxThreatLevel {
		return 0
	}
	return n
}

// isDay reports whether a table's date is a day or an RFC 3339 time.
func isDay(s string) bool {
	if _, err := time.Parse(time.DateOnly, s); err == nil {
		return true
	}
	_, err := time.Parse(time.RFC3339, s)
	return err == nil
}

// studioDay is a table's date, one isDay holds a day, as the studio's own
// day: a day as written, and a time's day in the machine's own zone, where
// the studio writes its days, as a reader batch's and the readers' summary's
// are.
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
