// Package tally sums up each roster entry by level and kind, across its
// sinces with no window: each Builder entry's builds, of new work and of
// fixes, and its shadows, from the index's views over the run records and the
// studio's tables (builders.go); and each reader entry's reads (readers.go);
// the studio's tables read for the tally's own run, never stored in the index.
// It assesses each entry's core percentages against the leader of its tier, or
// a shadow's part of its paired findings against half, and against its own
// past, split at the last evaluation the studio's records name, flagging each
// case that holds now and did not before it (past.go); and counts each shadow
// batch, the charter's Builder batches by the run records and the studio's
// reader batches by its reads (batches.go). It prints the measures and the
// assessments, moves no tier, and leaves whether any entry moves to the tier
// criteria in the studio; it changes no file.
package tally

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// shadowLeft is why a row of the shadows' view is not its ticket's result, the
// view's result being the shadow's last try, its end the last a gate judged
// again gave it (ticket.indexSchema's shadows), of the Builder the ticket's
// mark names: leftNoTry, a row that is no try of its own, a gate judged
// again, which stands for the try it judges, a write in place of a run that
// started nothing, or a run a gate judged again passed over; leftUnmarked, a
// try of a Builder its ticket is not graded by (ticket.GradedShadows), one the
// mark no longer names, whose rows stay for the record;
// leftAccount, a try the vendor ended on a refused login or account, which the
// table's account row makes wait with the account held, and which leaves its
// ticket's shadow waiting to be continued (run.ShadowNow); leftAgain, a try
// the retry table sends again, whether or not its next try has started; and
// leftSuperseded, any other try before the last. Where the last try is a
// leftAccount or a leftAgain, the shadow has no result: its every try's cost
// and time are left out with it, until a later try, the shadow continued, is
// its result. A shadow's result counts every try's cost and time with it
// where it counts, and leaves them out with it where it is left out (skewed,
// swapped, not finished). The query gives the reason as its number, 0 where
// none holds, and its words are built in Go.
type shadowLeft int

const (
	leftNoTry shadowLeft = iota + 1
	leftUnmarked
	leftAccount
	leftAgain
	leftSuperseded
)

// shadowLefts are every shadowLeft, in the order shadowRunsOf asks them.
var shadowLefts = []shadowLeft{leftNoTry, leftUnmarked, leftAccount, leftAgain, leftSuperseded}

// words is why's words, the one place they are built.
func (why shadowLeft) words() string {
	switch why {
	case leftNoTry:
		return "it is no try of its own: a gate judged again stands for the try whose commit it judges, and a write in place of a run that started nothing, or a run a gate judged again passed over, is none; its cost and time count with the last try of the shadow where that is a result, or are left out with it"
	case leftUnmarked:
		return "its Builder is not the one its ticket is graded by, the one the shadow mark of its ticket names now, or with no mark the one whose shadow ran last, so it gives no result and its record stays as it is; its cost and time count with no result"
	case leftAccount:
		return "the vendor refused its login or account, which the retry table makes wait with the account held: it is no result, and its cost and time count with the last try of the shadow where that is a result, or are left out with it"
	case leftAgain:
		return "the retry table sends it again, so it is no result: the result of a shadowed ticket is the last try of its shadow, and the cost and time of this try count with that result, or are left out with it"
	case leftSuperseded:
		return "a newer try of its shadow supersedes it, the result of a shadowed ticket being the end of the last try of its shadow, and the cost and time of this try count with the result of that last try, or are left out with it"
	}
	return ""
}

// shadowLeftSQL is shadowRunsOf's reason a row of the view s is no result:
// each shadowLeft's number where its case holds, asked in order, and 0 where
// none does.
func shadowLeftSQL() string {
	cases := map[shadowLeft]string{
		leftNoTry:      "NOT s.is_try",
		leftUnmarked:   "NOT s.marked",
		leftAccount:    "s.no_result = '" + ticket.NoResultAccount + "'",
		leftAgain:      "s.no_result != ''",
		leftSuperseded: "NOT s.result",
	}
	var b strings.Builder
	b.WriteString("CASE ")
	for _, why := range shadowLefts {
		fmt.Fprintf(&b, "WHEN %s THEN %d ", cases[why], why)
	}
	b.WriteString("ELSE 0 END")
	return b.String()
}

// Report is what the tally found, printed and as --json alike.
type Report struct {
	// Project and RecordsCommit are the project and its records' commit the
	// rows were read at; Studio and StudioCommit the studio the tables came
	// from and its commit, and Uncommitted the tables, the reader batches'
	// file, and the evaluations' records that differ from that commit.
	// Missing says each table that may be missing and is, which reads as
	// empty. LastEvaluation is the last evaluation the studio's records name,
	// which the rows' own past and Flag are judged against, and Flag the cases
	// that fire, each an entry's row and core percentage that holds a
	// comparison now and did not over the units dated on or before that
	// evaluation's day.
	Project        string     `json:"project"`
	RecordsCommit  string     `json:"records_commit"`
	Studio         string     `json:"studio"`
	StudioCommit   string     `json:"studio_commit"`
	Uncommitted    []string   `json:"uncommitted"`
	Missing        []string   `json:"missing"`
	LastEvaluation Evaluation `json:"last_evaluation"`
	Flag           []Case     `json:"flag"`
	Entries        []Entry    `json:"entries"`
	// Readers is what the readers' summary says beside each reader entry's
	// rows: the percentages it assesses, the days its causes and its traced
	// findings start, the leaders, and its own list of what it left out, none
	// of which joins LeftOut. Builders is what the Builders' summary says
	// beside each Builder entry's rows: the percentages it assesses, the
	// leaders, and its own lists of the rows of comparisons.csv it leaves out
	// and of those it names that still count, none of which joins LeftOut.
	Readers  ReadersReport  `json:"readers"`
	Builders BuildersReport `json:"builders"`
	// Batches are the charter's Builder batches and the studio's reader
	// batches, each counted with its state, and what no batch holds; none of
	// it joins LeftOut.
	Batches Batches `json:"batches"`
	// LeftOut names, by table, line, and why, each of the tables' rows that
	// does not count whole: a row left out of every count and mark; a read
	// left out of its reader's counts, which still marks the pull request it
	// is matched to; a row whose repo matches none of the project's pull
	// requests of its number, which marks none and holds its finding for none
	// and still counts for its reader; and a finding left out of its reader's
	// findings by outcome and grade, saying "alone" where it is held or not as
	// its outcome says, and not where its repo matches none; and each name in
	// the evaluations' folder that is no record, which is not read.
	LeftOut []string `json:"left_out"`
}

// Entry is one roster entry's tally: a Builder's summary of its builds and
// shadows by level and kind, and a reader's summary of its reads by level.
// Active is the roster's: an entry inactive, or retired at tier 0, takes no
// work.
type Entry struct {
	Key     string          `json:"key"`
	Role    string          `json:"role"`
	Tier    int             `json:"tier"`
	Since   string          `json:"since"`
	Active  bool            `json:"active"`
	Builder *BuilderSummary `json:"builder,omitempty"`
	Reader  *ReaderSummary  `json:"reader,omitempty"`
}

// Tally sums up every entry of charter ch's roster, the project's: each
// Builder's builds and shadows from the index's views on conn, the index's
// connection, and the studio's tables, and each reader's reads from tables
// (summarize, summarizeBuilders), assessing their core percentages and those
// of assess, names --assess takes, putting what each summary says beside its
// entries in tables' Summary and Builders, and refusing a percentage assessed
// that has no direction. It loads nothing into the connection. Each row of
// tables is matched first to the project's pull request it names
// (Tables.match, pulls.address): by its repo, in any letter case, an address
// that spells the repository as the row does before one in other letters,
// and its number; or, where it gives no repo, by its number where that number
// is one repository's, letter case alone making no second. A row that gives
// no repo where its number is more than one repository's is taken out of
// tables, and one whose repo is the repository of none of the project's pull
// requests of its number marks none and holds its finding for none, each
// named in tables' LeftOut. The entries come in the order of their role and
// then their key. Each row assessed is set against its own past, and the
// flag's cases that fire go in tables' Flag, each judged against tables'
// Evaluation.
func Tally(ctx context.Context, conn *sql.Conn, project string, ch *charter.Charter, tables *Tables, assess ...string) ([]Entry, error) {
	ps, err := pullsOf(ctx, conn, project)
	if err != nil {
		return nil, fmt.Errorf("the project's pull requests: %w", err)
	}
	tables.match(ps)
	var listed []charter.Entry
	if ch.Roster != nil {
		listed = ch.Roster.Entries
	}
	out := make([]Entry, 0, len(listed))
	for _, l := range listed {
		e := Entry{Key: l.Key.String(), Role: l.Role, Tier: l.Tier, Since: l.Since.String(), Active: l.Active}
		switch e.Role {
		case config.RoleBuilder:
			e.Builder = &BuilderSummary{NewWork: []BuildRow{}, Fixes: []BuildRow{}, Shadows: []ShadowRow{}, Tries: []TriesRow{}, LeftOut: []string{}, Named: []string{}, Unknown: []string{}}
		case config.RoleInspector:
			e.Reader = &ReaderSummary{Levels: []ReaderLevel{}}
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Role != out[j].Role {
			return out[i].Role < out[j].Role
		}
		return out[i].Key < out[j].Key
	})
	rd := readingOf(tables, ps)
	if tables.Summary, err = summarize(out, tables, ps, rd, assess); err != nil {
		return nil, err
	}
	if tables.Builders, err = summarizeBuilders(ctx, conn, project, out, ch, tables, ps, rd, assess); err != nil {
		return nil, err
	}
	tables.Flag = flagOf(flagRows(out), tables.Evaluation)
	return out, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func sortStrings(list []string) { sort.Strings(list) }

// printable is text from the studio's tables as one line that shows.
func printable(s string) string {
	runes := []rune(s)
	if len(runes) > 80 {
		runes = append(runes[:80], '.', '.', '.')
	}
	for i, r := range runes {
		if cli.Unseen(r) {
			runes[i] = '?'
		}
	}
	return string(runes)
}
