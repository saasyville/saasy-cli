package tally

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
)

// The readers' summary: each reader entry's reads by level, across its sinces
// with no window, one row of every read at a level and beside it the same over
// its reads of its own family's builds and of other families'; each metric
// over the rows complete for it, read from the rows and never from a date in
// the code; and the core percentages, with those --assess names, assessed
// against the leader of the entry's tier at that level by Wilson's range.

// The readers' percentages, by the names the summary prints and --assess
// takes, in the order it prints them: co-reader recall at each grade and on
// highs to mediums together, and false findings.
var Percentages = []string{"recall-high", "recall-medium-high", "recall-medium", "recall-medium-low", "recall-low", RecallHighToMedium, FalseFindings}

// The two readers' percentages every run assesses, its core percentages.
const (
	RecallHighToMedium = "recall-high-to-medium"
	FalseFindings      = "false-findings"
)

// CorePercentages are the readers' core percentages, in the order the summary
// assesses them.
var CorePercentages = []string{RecallHighToMedium, FalseFindings}

// recallAt is the co-reader recall percentage at each grade, by the grade.
var recallAt = map[string]string{"high": "recall-high", "medium-high": "recall-medium-high", "medium": "recall-medium", "medium-low": "recall-medium-low", "low": "recall-low"}

// Direction is the way a readers' percentage is better.
type Direction int

const (
	Higher Direction = iota + 1
	Lower
)

// directions are each readers' percentage's direction, by its name: every
// co-reader recall is better higher, and false findings lower. A name not
// here has none, and DirectionOf refuses it.
var directions = map[string]Direction{
	"recall-high": Higher, "recall-medium-high": Higher, "recall-medium": Higher, "recall-medium-low": Higher, "recall-low": Higher,
	RecallHighToMedium: Higher, FalseFindings: Lower,
}

// DirectionOf is the direction of the readers' percentage named metric,
// refused where it has none, so that no percentage is judged either way
// unseen.
func DirectionOf(metric string) (Direction, error) {
	if d, ok := directions[metric]; ok {
		return d, nil
	}
	return 0, fmt.Errorf("the readers' percentage %q has no direction, higher or lower better, so no leader of it can be picked; each percentage the summary assesses needs one", printable(metric))
}

// String is the direction's word, as the summary and its JSON print it.
func (d Direction) String() string {
	switch d {
	case Higher:
		return "higher"
	case Lower:
		return "lower"
	}
	return ""
}

// MarshalText writes the direction as its word.
func (d Direction) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// An assessment is early where either side rests on fewer than EarlyCounted
// counted, its percentage's total, or on fewer than EarlyPulls pull requests;
// otherwise two percentages' 90% ranges by Wilson's formula, at wilsonZ, are
// set against each other.
const (
	EarlyCounted = 10
	EarlyPulls   = 5
	wilsonZ      = 1.645
)

// Standing is a row's percentage assessed against its leader's: Behind or
// Ahead, by the percentage's direction, where their two ranges do not
// overlap; Close where they do; Early where either side rests on too few; and
// Unassessed for the leader's own row, unless every entry it leads is early,
// and for a row with no leader.
type Standing int

const (
	Unassessed Standing = iota
	Behind
	Ahead
	Close
	Early
)

// String is the standing's word, as the JSON prints it, "" for Unassessed.
func (s Standing) String() string {
	switch s {
	case Behind:
		return "behind"
	case Ahead:
		return "ahead"
	case Close:
		return "close"
	case Early:
		return "early"
	}
	return ""
}

// MarshalText writes the standing as its word.
func (s Standing) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// NoLeader is why an assessment has no leader: HasLeader where it has one;
// NoLeaderRetired, its entry retired, which is assessed against no leader;
// and NoLeaderAtLevel, no entry of its tier that takes work reading at its
// level, as for an inactive entry alone there.
type NoLeader int

const (
	HasLeader NoLeader = iota
	NoLeaderRetired
	NoLeaderAtLevel
)

// String is the reason's word, as the JSON prints it, "" for HasLeader.
func (n NoLeader) String() string {
	switch n {
	case NoLeaderRetired:
		return "retired"
	case NoLeaderAtLevel:
		return "none-at-its-level"
	}
	return ""
}

// MarshalText writes the reason as its word.
func (n NoLeader) MarshalText() ([]byte, error) { return []byte(n.String()), nil }

// NotYetCounted is what each reader row's own past says: it is set against
// the last evaluation, which the tally does not read yet.
const NotYetCounted = "not yet counted"

// cause is why a finding was there, read once from findings.csv's cause
// (causeOf): none written, one of the three the summary acts on, or any
// other, which it counts as a cause written and nothing more.
type cause int

const (
	causeNone cause = iota
	causeOther
	causeKnown
	causeReader
	causeEarlierCode
)

// causeWords are the causes the summary acts on, by the words findings.csv
// writes them in.
var causeWords = map[string]cause{"known": causeKnown, "reader": causeReader, "earlier-code": causeEarlierCode}

// causeOf is a cause cell's cause: causeNone where it is empty, the cause its
// words name exactly, and causeOther for any other words.
func causeOf(cell string) cause {
	if cell == "" {
		return causeNone
	}
	if c, ok := causeWords[cell]; ok {
		return c
	}
	return causeOther
}

// The round a finding a grade added is written as, whose rows are no
// reader's; and the round a late miss falls on the readers of.
const (
	gradeRound = "grade"
	firstRound = "1"
)

// highToMedium are the grades co-reader recall on highs to mediums holds, and
// lateGrades those a late miss is at.
var (
	highToMedium = []string{"high", "medium-high", "medium"}
	lateGrades   = []string{"high", "medium-high"}
)

// ReaderSummary is a reader entry's summary: one row per level it has reads
// at, lowest first, a level with none printing nothing.
type ReaderSummary struct {
	Levels []ReaderLevel `json:"levels"`
}

// ReaderLevel is a reader entry's reads at one level: Every, the row of every
// read at it, which is assessed; Own and Other, the same over its reads of
// its own family's builds and of other families', with no assessment, a read
// in neither where its pull request has no build in the records (NoBuild) or
// a model, its build's or its reader's, has no maker in saasy's list
// (NoMaker); Assessments, each assessed percentage of Every's against its
// leader; OwnPast, NotYetCounted; and Findings, the rows it found at the
// level with an outcome, by outcome and then grade, every outcome and grade
// present.
type ReaderLevel struct {
	Level       int                       `json:"level"`
	Every       ReaderRow                 `json:"every_read"`
	Own         ReaderRow                 `json:"own_family"`
	Other       ReaderRow                 `json:"other_families"`
	NoBuild     int                       `json:"no_build"`
	NoMaker     int                       `json:"no_maker"`
	Assessments []Assessment              `json:"assessments"`
	OwnPast     string                    `json:"own_past"`
	Findings    map[string]map[string]int `json:"findings"`
}

// ReaderRow is the metrics over some of a reader's reads at a level: how many
// reads; each of Percentages by its name; its unique finds at each grade; and
// its late misses.
type ReaderRow struct {
	Reads       int                   `json:"reads"`
	Percentages map[string]Percentage `json:"percentages"`
	UniqueFinds UniqueFinds           `json:"unique_finds"`
	LateMisses  LateMisses            `json:"late_misses"`
}

// Span is what a metric counted over: LeftOut, how many reads it left out as
// incomplete, and From, the first day it counts, the earliest studio day of
// the rows it counted, "" where it counted none.
type Span struct {
	LeftOut int    `json:"left_out"`
	From    string `json:"from"`
}

// Percentage is a percentage of a reader's row: Count out of Of, Percent its
// percentage where Of is not 0, and PullRequests the distinct pull requests
// its counted rows read; its span's From is the earliest day of a read that
// added to Of.
type Percentage struct {
	Count        int      `json:"count"`
	Of           int      `json:"of"`
	Percent      *float64 `json:"percent,omitempty"`
	PullRequests int      `json:"pull_requests"`
	Span
}

// UniqueFinds are a row's held findings that its reader alone found, at each
// grade, its span's From the earliest day of a read it counted, each read of a
// complete pull request.
type UniqueFinds struct {
	ByGrade map[string]int `json:"by_grade"`
	Span
}

// LateMisses are a row's late misses. They leave no read out, each traced
// finding counting by its own day, so its span's LeftOut is 0 and its From
// the first traced finding's day, where the row counted a read and any
// finding is traced.
type LateMisses struct {
	Count int `json:"count"`
	Span
}

// Assessment is a percentage of a level's Every row assessed against its
// leader: Leader, the leader's key, "" where there is none, and NoLeader why;
// and Assessment, its standing against the leader. Leads marks the leader's
// own row, assessed early where every entry it led is, and Unassessed
// otherwise.
type Assessment struct {
	Metric     string   `json:"metric"`
	Leader     string   `json:"leader"`
	Assessment Standing `json:"assessment"`
	Leads      bool     `json:"leads"`
	NoLeader   NoLeader `json:"no_leader,omitempty"`
}

// ReadersReport is what the summary says beside its entries' rows: the
// percentages it assessed, the core ones first; CausesFrom, the first day a
// finding's cause is written, before which a known finding is not told and
// counts in recall as any, and TracedFrom, the first traced finding's day,
// late misses counting from it, each "" for none; the leaders; and LeftOut,
// its own list of what it left out, the words of omitted.
type ReadersReport struct {
	Assessed   []string `json:"assessed"`
	CausesFrom string   `json:"causes_from"`
	TracedFrom string   `json:"traced_from"`
	Leaders    []Leader `json:"leaders"`
	LeftOut    []string `json:"left_out"`
	omitted    []omission
}

// Leader is the leader of a tier and level on a percentage: its direction,
// its entry's key, and Early where every entry it was picked among is early.
type Leader struct {
	Tier   int       `json:"tier"`
	Level  int       `json:"level"`
	Metric string    `json:"metric"`
	Better Direction `json:"better"`
	Key    string    `json:"key"`
	Early  bool      `json:"early"`
}

// omitted is why the readers' summary leaves a row out, naming it in its own
// list: sameRead, a read of the name of an earlier row, counted with it;
// noLevel, a read whose pull request's rows hold no level; noRead, a finding
// of whose read reads.csv has no row; readNoLevel, a finding whose read is at
// no level; readLeftOut, a finding whose read the table's checks left out of
// its reader's counts; tracedToNone, a traced finding whose traced_to names
// none of the project's pull requests; and tracedNoDay, a traced finding none
// of whose rows has a day.
type omitted int

const (
	sameRead omitted = iota + 1
	noLevel
	noRead
	readNoLevel
	readLeftOut
	tracedToNone
	tracedNoDay
)

// omission is a row the readers' summary leaves out: its table and line, why,
// and what why names beside it, the line of the read's other row (sameRead,
// readNoLevel, readLeftOut) or the traced_to as written (tracedToNone).
type omission struct {
	file  string
	line  int
	why   omitted
	other int
	text  string
}

// words are the omission's words, the one place they are built.
func (o omission) words() string {
	var why string
	switch o.why {
	case sameRead:
		why = fmt.Sprintf("it has the pull request, round, reader, and effort of row %d, so it is one read with that row, counted once", o.other)
	case noLevel:
		why = fmt.Sprintf("no row of its pull request in %s holds a risk_level of 1 to 5, so the read is at no level of the readers' summary until one does", ReadsFile)
	case noRead:
		why = fmt.Sprintf("%s holds no row of its pull request, round, reader, and effort, so the finding is of no read and in no level's findings by outcome and grade", ReadsFile)
	case readNoLevel:
		why = fmt.Sprintf("its read, %s row %d, is at no level, so the finding is in no level's findings by outcome and grade", ReadsFile, o.other)
	case readLeftOut:
		why = fmt.Sprintf("its read, %s row %d, is left out of its reader's counts and named among the rows the tally leaves out, so the finding is in no level's findings by outcome and grade", ReadsFile, o.other)
	case tracedToNone:
		why = fmt.Sprintf("traced_to %q names none of the project's pull requests (it is written <owner>/<repo>#<number>), so the finding is no reader's late miss", printable(o.text))
	case tracedNoDay:
		why = "no row of the finding has a date that is a day, so it falls on no day and is no reader's late miss"
	}
	return fmt.Sprintf("%s row %d: %s", o.file, o.line, why)
}

// family is where a read falls beside its row of every read: ownFamily, its
// build's model's maker its reader's model's in saasy's list; otherFamilies,
// another maker's; or neither, its pull request having no build in the
// records (noBuild), or its build's model or its reader's having no maker in
// the list (noMaker).
type family int

const (
	ownFamily family = iota + 1
	otherFamilies
	noBuild
	noMaker
)

// words are the family's words, the one place they are built: a row's name
// for its own family and other families, and what a read in neither is of.
func (f family) words() string {
	switch f {
	case ownFamily:
		return "own family"
	case otherFamilies:
		return "other families"
	case noBuild:
		return "of a pull request with no build in the records"
	case noMaker:
		return "of a build whose model, or whose reader's, has no maker in saasy's list"
	}
	return ""
}

// CheckAssess refuses a name --assess was given that is none of the readers'
// percentages.
func CheckAssess(names []string) error {
	for _, name := range names {
		if !slices.Contains(Percentages, name) {
			return fmt.Errorf("--assess %q is none of the readers' percentages: it takes %s, each as the summary prints it", printable(name), strings.Join(Percentages, ", "))
		}
	}
	return nil
}

// assessedOf are the percentages a run assesses: the core ones, then those
// assess names, in the order the summary prints them, each once, and last any
// other name it gives, which has no direction and is refused.
func assessedOf(assess []string) []string {
	out := slices.Clone(CorePercentages)
	for _, name := range append(slices.Clone(Percentages), assess...) {
		if slices.Contains(assess, name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// pullRound is a pull request's round, its pull request as pulls.key names
// it and its round as written.
type pullRound struct{ pull, round string }

// who is a reader by its name and effort as a row writes them.
type who struct{ reader, effort string }

// readName names a read: its pull request, round, reader, and effort; its
// findings are the rows of findings.csv with the same.
type readName struct {
	pullRound
	who
}

// finding is one finding across readers, the rows of one pull request,
// round, and finding text: its first row in the file, which its grade,
// outcome, cause, traced_to, and run_only are read from; which readers' rows
// say they found it; and its day, the earliest of its rows'.
type finding struct {
	first Finding
	found map[who]bool
	day   string
}

// reading is the tables as the summary reads them, each row by the pull
// request it is matched to: each pull request's level, the highest risk_level
// among its rows of reads.csv, 0 for none, and whether every one of them
// carries outcomes yes; the readers of each pull request's round, each once,
// whatever leaves a row out of its own counts, and each read's first row by
// its line; the findings of each, in the file's order; each read's rows of
// findings.csv; how many late misses fall on each round 1 read; the builds by
// their address; the first days causes and traced findings are written; and
// what it leaves out.
type reading struct {
	levels     map[string]int
	complete   map[string]bool
	readers    map[pullRound][]who
	rows       map[readName]int
	findings   map[pullRound][]*finding
	rowsOf     map[readName][]Finding
	late       map[readName]int
	builds     map[string]pull
	causesFrom string
	tracedFrom string
	omitted    []omission
}

// earliest is the earlier of two days, "" being none.
func earliest(day, than string) string {
	if day != "" && (than == "" || day < than) {
		return day
	}
	return than
}

// readingOf reads tables t, their rows matched to ps, the project's pull
// requests (Tables.match).
func readingOf(t *Tables, ps pulls) *reading {
	rd := &reading{levels: map[string]int{}, complete: map[string]bool{}, readers: map[pullRound][]who{}, rows: map[readName]int{}, findings: map[pullRound][]*finding{},
		rowsOf: map[readName][]Finding{}, late: map[readName]int{}, builds: map[string]pull{}}
	for _, of := range ps {
		for _, p := range of {
			rd.builds[p.address] = p
		}
	}
	for _, r := range t.readers {
		pull := ps.key(r.repo, r.pr)
		rd.levels[pull] = max(rd.levels[pull], r.level)
		mark(rd.complete, pull, r.outcomes)
		at, w := pullRound{pull, r.round}, who{r.reader, r.effort}
		if _, seen := rd.rows[readName{at, w}]; !seen {
			rd.rows[readName{at, w}] = r.line
			rd.readers[at] = append(rd.readers[at], w)
		}
	}
	type findingName struct {
		pullRound
		text string
	}
	byName := map[findingName]*finding{}
	var order []*finding
	for _, f := range t.Findings {
		at := pullRound{ps.key(f.Repo, f.PR), f.Round}
		name := findingName{at, f.Finding}
		one := byName[name]
		if one == nil {
			one = &finding{first: f, found: map[who]bool{}}
			byName[name] = one
			rd.findings[at] = append(rd.findings[at], one)
			order = append(order, one)
		}
		if f.Found {
			one.found[who{f.Reader, f.Effort}] = true
		}
		one.day = earliest(f.Day, one.day)
		rd.rowsOf[readName{at, who{f.Reader, f.Effort}}] = append(rd.rowsOf[readName{at, who{f.Reader, f.Effort}}], f)
		if f.cause != causeNone {
			rd.causesFrom = earliest(f.Day, rd.causesFrom)
		}
		if f.TracedTo != "" {
			rd.tracedFrom = earliest(f.Day, rd.tracedFrom)
		}
	}
	// A late miss is counted once a finding, whatever its rows, for each
	// round 1 reader of the pull request it is traced to. A read keeps only
	// how many fall on it, not their days: every row's late misses count from
	// the first traced finding's day, so nothing reads a miss's own day once
	// it is known to have one.
	for _, one := range order {
		f := one.first
		if f.TracedTo == "" || f.cause != causeEarlierCode || !slices.Contains(lateGrades, f.Grade) || f.RunOnly || f.graded {
			continue
		}
		traced := ps.traced(f.TracedTo)
		switch {
		case traced == "":
			rd.omitted = append(rd.omitted, omission{file: FindingsFile, line: f.Line, why: tracedToNone, text: f.TracedTo})
		case one.day == "":
			rd.omitted = append(rd.omitted, omission{file: FindingsFile, line: f.Line, why: tracedNoDay})
		default:
			at := pullRound{traced, firstRound}
			for _, w := range rd.readers[at] {
				rd.late[readName{at, w}]++
			}
		}
	}
	return rd
}

// counting is a percentage being counted: its count, its total, the pull
// requests of the rows its total holds, and the earliest day of a read that
// added to its total.
type counting struct {
	count, of int
	pulls     map[string]bool
	from      string
}

// rowCount is a reader's row being counted: its reads, its percentages by
// name, its unique finds by grade, its late misses, the earliest day of a
// read its unique finds counted, and how many reads it left out of the
// metrics resting on findings (unmarked) and of false findings (uncaused).
type rowCount struct {
	reads, lateMisses  int
	percentages        map[string]*counting
	unique             map[string]int
	uniqueFrom         string
	unmarked, uncaused int
}

func newRowCount() *rowCount {
	return &rowCount{percentages: map[string]*counting{}, unique: map[string]int{}}
}

// add counts a row of pull, of a read on day, toward metric's total, and
// toward its count where yes.
func (c *rowCount) add(metric, pull, day string, yes bool) {
	p := c.percentages[metric]
	if p == nil {
		p = &counting{pulls: map[string]bool{}}
		c.percentages[metric] = p
	}
	p.of++
	if yes {
		p.count++
	}
	p.pulls[pull] = true
	p.from = earliest(day, p.from)
}

// foundByAnother is whether another reader of the read named found f: a row
// of f, of a reader of the read's pull request and round other than the read's
// own, that says it found it.
func (rd *reading) foundByAnother(f *finding, name readName) bool {
	return slices.ContainsFunc(rd.readers[name.pullRound], func(w who) bool { return w != name.who && f.found[w] })
}

// count counts read r, named name, into row. Recall and unique finds count a
// read only where every read of its pull request carries outcomes yes, each
// held finding of its pull request's round that is no grade's and whose cause
// is not known: one another reader of the read found toward its recall at its
// grade, and on highs to mediums, its own row's found saying whether it found
// it too, no row of its own counting as missed; one it alone found as a unique
// find. False findings count a read only where its pull request is complete
// so, and every row of findings.csv of the read carries a cause: each row of
// it that says it found it, toward its total, and toward its count where it
// is not held and its cause is reader. Every late miss that falls on the read
// counts, whatever the read's completeness.
func (rd *reading) count(row *rowCount, r Read, name readName) {
	row.reads++
	complete := rd.complete[name.pull]
	if complete {
		row.uniqueFrom = earliest(r.Day, row.uniqueFrom)
		for _, f := range rd.findings[name.pullRound] {
			first := f.first
			if first.graded || first.cause == causeKnown || !first.Held {
				continue
			}
			own := f.found[name.who]
			switch {
			case rd.foundByAnother(f, name):
				row.add(recallAt[first.Grade], name.pull, r.Day, own)
				if slices.Contains(highToMedium, first.Grade) {
					row.add(RecallHighToMedium, name.pull, r.Day, own)
				}
			case own:
				row.unique[first.Grade]++
			}
		}
	} else {
		row.unmarked++
	}
	rows := rd.rowsOf[name]
	if complete && !slices.ContainsFunc(rows, func(f Finding) bool { return f.cause == causeNone }) {
		for _, f := range rows {
			if f.Found && !f.graded {
				row.add(FalseFindings, name.pull, r.Day, !f.Held && f.cause == causeReader)
			}
		}
	} else {
		row.uncaused++
	}
	row.lateMisses += rd.late[name]
}

// row is the row counted, its late misses counted from tracedFrom, the first
// traced finding's day.
func (c *rowCount) row(tracedFrom string) ReaderRow {
	r := ReaderRow{Reads: c.reads, Percentages: map[string]Percentage{}, UniqueFinds: UniqueFinds{ByGrade: map[string]int{}, Span: Span{LeftOut: c.unmarked, From: c.uniqueFrom}},
		LateMisses: LateMisses{Count: c.lateMisses}}
	if c.reads > 0 {
		r.LateMisses.From = tracedFrom
	}
	for _, metric := range Percentages {
		p := Percentage{Span: Span{LeftOut: c.unmarked}}
		if metric == FalseFindings {
			p.LeftOut = c.uncaused
		}
		if counted := c.percentages[metric]; counted != nil {
			p.Count, p.Of, p.PullRequests, p.From = counted.count, counted.of, len(counted.pulls), counted.from
			percent := 100 * float64(p.Count) / float64(p.Of)
			p.Percent = &percent
		}
		r.Percentages[metric] = p
	}
	for _, grade := range Severities {
		r.UniqueFinds.ByGrade[grade] = c.unique[grade]
	}
	return r
}

// family is the family of read r of pull: its own, other families, or why it
// is in neither.
func (rd *reading) family(r Read, pull string) family {
	p, built := rd.builds[pull]
	if !built {
		return noBuild
	}
	builds, reads := makerOf(p.harness, p.model), makerOf(r.Key.Harness, r.Key.Model)
	switch {
	case builds == "" || reads == "":
		return noMaker
	case builds == reads:
		return ownFamily
	}
	return otherFamilies
}

// makerOf is the maker of a harness's model in saasy's list, "" for none.
func makerOf(harness, model string) string {
	m, _ := config.ListedModel(harness, model)
	return m.Maker
}

// levelCount is a reader entry's level being counted: its rows, those in
// neither family, and its findings by outcome and grade.
type levelCount struct {
	every, own, other *rowCount
	noBuild, noMaker  int
	findings          map[string]map[string]int
}

// summarize fills each reader entry of entries, each with its tier and
// whether it is active, with its summary from tables t, their rows matched to
// ps, the project's pull requests, and says what the summary says beside them,
// assessing the core percentages and those assess names; it refuses a
// percentage assessed that has no direction. A read counts for its entry where
// the roster holds it: each read once, a later row of the same pull request,
// round, reader, and effort named and counted with the first; at its level, a
// read at none named; and in its family's row as well. Each finding its reader
// found with an outcome counts at its read's level, one of a round a grade
// added at none, and one whose read is at no level, of no row, or left out by
// the table's checks named for which.
func summarize(entries []Entry, t *Tables, ps pulls, assess []string) (ReadersReport, error) {
	rd := readingOf(t, ps)
	s := ReadersReport{Assessed: assessedOf(assess), CausesFrom: rd.causesFrom, TracedFrom: rd.tracedFrom, Leaders: []Leader{}, LeftOut: []string{}}
	byKey := map[string]*Entry{}
	for i := range entries {
		if entries[i].Reader != nil {
			byKey[entries[i].Key] = &entries[i]
		}
	}
	type place struct {
		key   string
		level int
	}
	counts := map[place]*levelCount{}
	placed := map[readName]place{}
	seen := map[readName]int{}
	for _, r := range t.Reads {
		e := byKey[r.Key.String()]
		if e == nil {
			continue
		}
		name := readName{pullRound{ps.key(r.Repo, r.PR), r.Round}, who{r.Reader, r.Key.Effort}}
		if line, again := seen[name]; again {
			s.omitted = append(s.omitted, omission{file: ReadsFile, line: r.Line, why: sameRead, other: line})
			continue
		}
		seen[name] = r.Line
		level := rd.levels[name.pull]
		if level == 0 {
			s.omitted = append(s.omitted, omission{file: ReadsFile, line: r.Line, why: noLevel})
			continue
		}
		at := place{e.Key, level}
		lc := counts[at]
		if lc == nil {
			lc = &levelCount{every: newRowCount(), own: newRowCount(), other: newRowCount(), findings: map[string]map[string]int{}}
			for _, outcome := range Outcomes {
				lc.findings[outcome] = map[string]int{}
				for _, grade := range Severities {
					lc.findings[outcome][grade] = 0
				}
			}
			counts[at] = lc
		}
		placed[name] = at
		rd.count(lc.every, r, name)
		switch rd.family(r, name.pull) {
		case noBuild:
			lc.noBuild++
		case noMaker:
			lc.noMaker++
		case ownFamily:
			rd.count(lc.own, r, name)
		case otherFamilies:
			rd.count(lc.other, r, name)
		}
	}
	for _, f := range t.Findings {
		if !f.Counted || f.graded || byKey[f.Key.String()] == nil {
			continue
		}
		name := readName{pullRound{ps.key(f.Repo, f.PR), f.Round}, who{f.Reader, f.Effort}}
		if at, ok := placed[name]; ok {
			counts[at].findings[f.Outcome][f.Grade]++
			continue
		}
		o := omission{file: FindingsFile, line: f.Line, why: noRead}
		if line, read := seen[name]; read {
			o.why, o.other = readNoLevel, line
		} else if line, row := rd.rows[name]; row {
			o.why, o.other = readLeftOut, line
		}
		s.omitted = append(s.omitted, o)
	}
	s.omitted = append(s.omitted, rd.omitted...)
	for _, o := range s.omitted {
		s.LeftOut = append(s.LeftOut, o.words())
	}
	for at, lc := range counts {
		e := byKey[at.key]
		e.Reader.Levels = append(e.Reader.Levels, ReaderLevel{Level: at.level, Every: lc.every.row(rd.tracedFrom), Own: lc.own.row(rd.tracedFrom), Other: lc.other.row(rd.tracedFrom),
			NoBuild: lc.noBuild, NoMaker: lc.noMaker, Assessments: []Assessment{}, OwnPast: NotYetCounted, Findings: lc.findings})
	}
	for _, e := range byKey {
		sort.Slice(e.Reader.Levels, func(i, j int) bool { return e.Reader.Levels[i].Level < e.Reader.Levels[j].Level })
	}
	leaders, err := assessAll(entries, s.Assessed)
	if err != nil {
		return ReadersReport{}, err
	}
	s.Leaders = leaders
	return s, nil
}

// candidate is an entry's percentage, for a leader to be picked among.
type candidate struct {
	key string
	p   Percentage
}

// takesWork reports whether an entry takes work: active, at tier 1 to 5.
func takesWork(e Entry) bool {
	return e.Active && e.Tier >= 1 && e.Tier <= charter.MaxTier
}

// retired reports whether an entry is retired, at tier 0.
func retired(e Entry) bool { return e.Tier == 0 }

// assessAll picks the leader of each tier, level, and percentage of assessed
// among the reader entries of entries that take work, by their rows of every
// read, and assesses each reader entry's row against its own tier's leader at
// its level, an entry inactive leading none and assessed still, and one
// retired assessed against none. It returns the leaders by tier, level, and
// the order of assessed, and refuses a percentage of assessed that has no
// direction.
func assessAll(entries []Entry, assessed []string) ([]Leader, error) {
	better := map[string]Direction{}
	for _, metric := range assessed {
		d, err := DirectionOf(metric)
		if err != nil {
			return nil, err
		}
		better[metric] = d
	}
	type place struct {
		tier, level int
		metric      string
	}
	pool := map[place][]candidate{}
	for _, e := range entries {
		if e.Reader == nil || !takesWork(e) {
			continue
		}
		for _, l := range e.Reader.Levels {
			for _, metric := range assessed {
				at := place{e.Tier, l.Level, metric}
				pool[at] = append(pool[at], candidate{e.Key, l.Every.Percentages[metric]})
			}
		}
	}
	type led struct {
		candidate
		early bool
	}
	leaders := map[place]led{}
	out := []Leader{}
	for at, cands := range pool {
		best, early := lead(better[at.metric], cands)
		leaders[at] = led{best, early}
		out = append(out, Leader{Tier: at.tier, Level: at.level, Metric: at.metric, Better: better[at.metric], Key: best.key, Early: early})
	}
	slices.SortFunc(out, func(a, b Leader) int {
		if c := cmp.Compare(a.Tier, b.Tier); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Level, b.Level); c != 0 {
			return c
		}
		return cmp.Compare(slices.Index(assessed, a.Metric), slices.Index(assessed, b.Metric))
	})
	for i := range entries {
		e := &entries[i]
		if e.Reader == nil {
			continue
		}
		for j := range e.Reader.Levels {
			l := &e.Reader.Levels[j]
			for _, metric := range assessed {
				a := Assessment{Metric: metric}
				leader, ok := leaders[place{e.Tier, l.Level, metric}]
				switch {
				case retired(*e):
					a.NoLeader = NoLeaderRetired
				case !ok:
					a.NoLeader = NoLeaderAtLevel
				case leader.key == e.Key:
					a.Leader, a.Leads = leader.key, true
					if leader.early {
						a.Assessment = Early
					}
				default:
					a.Leader, a.Assessment = leader.key, assessAgainst(better[metric], l.Every.Percentages[metric], leader.p)
				}
				l.Assessments = append(l.Assessments, a)
			}
		}
	}
	return out, nil
}

// lead is the leader of cands by direction d: the best among those not early,
// a tie going to the larger count, its total, then to the key's order; and
// where every one is early, the best of them, early.
func lead(d Direction, cands []candidate) (candidate, bool) {
	ready := slices.DeleteFunc(slices.Clone(cands), func(c candidate) bool { return early(c.p) })
	allEarly := len(ready) == 0
	if allEarly {
		ready = cands
	}
	return slices.MinFunc(ready, func(a, b candidate) int {
		if c := better(d, b.p, a.p); c != 0 {
			return c
		}
		if c := cmp.Compare(b.p.Of, a.p.Of); c != 0 {
			return c
		}
		return strings.Compare(a.key, b.key)
	}), allEarly
}

// better compares two percentages by direction d as counts, a's count by b's
// total against b's count by a's total: above 0 where a is the better, 0
// where neither is, as for a direction of none.
func better(d Direction, a, b Percentage) int {
	c := cmp.Compare(a.Count*b.Of, b.Count*a.Of)
	switch d {
	case Higher:
		return c
	case Lower:
		return -c
	}
	return 0
}

// early reports whether a percentage is too few to assess: fewer than
// EarlyCounted counted, or than EarlyPulls pull requests.
func early(p Percentage) bool {
	return p.Of < EarlyCounted || p.PullRequests < EarlyPulls
}

// assessAgainst assesses own against its leader by direction d: early where
// either is; behind or ahead where their 90% ranges by Wilson's formula do not
// overlap; and close where they do.
func assessAgainst(d Direction, own, leader Percentage) Standing {
	if early(own) || early(leader) {
		return Early
	}
	ownLow, ownHigh, _ := wilson(own.Count, own.Of)
	leadLow, leadHigh, _ := wilson(leader.Count, leader.Of)
	if overlap(ownLow, ownHigh, leadLow, leadHigh) {
		return Close
	}
	above := ownLow > leadHigh
	switch {
	case d == Higher && above, d == Lower && !above:
		return Ahead
	case d == Higher, d == Lower:
		return Behind
	}
	return Unassessed
}

// touching is how near two ranges' ends are to be taken as one point. Wilson's
// formula reaches an end through a square root and a division, so two ends
// equal in exact arithmetic can come out apart in their last digits: 174 of
// 800 ends and 4,017 of 16,200 begins at 8/33, yet in floating point the
// second begins just above where the first ends.
const touching = 1e-9

// overlap reports whether two ranges overlap: each one's low end at or below
// the other's high end, or within touching above it, so that two which touch
// overlap.
func overlap(aLow, aHigh, bLow, bHigh float64) bool {
	return aLow <= bHigh+touching && bLow <= aHigh+touching
}

// wilson is the 90% range by Wilson's score formula, at wilsonZ, of k counted
// out of n; ok is false for n of 0, which has no range.
func wilson(k, n int) (low, high float64, ok bool) {
	if n <= 0 {
		return 0, 0, false
	}
	p, total, z2 := float64(k)/float64(n), float64(n), wilsonZ*wilsonZ
	scale := 1 + z2/total
	centre := (p + z2/(2*total)) / scale
	half := wilsonZ * math.Sqrt(p*(1-p)/total+z2/(4*total*total)) / scale
	return centre - half, centre + half, true
}
