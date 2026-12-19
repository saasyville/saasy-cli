// Package tally counts each roster entry's results in its window: a Builder's
// pull requests at its own tier and its shadows as a candidate, from the
// index's views over the run records, and a reader's reads, from the studio's
// tables loaded for the tally's own run, never stored in the index; and each
// shadow batch, the charter's Builder batches by the run records and the
// studio's reader batches by its reads (batches.go). It prints the measures
// and the counts, never the marks, and changes no file.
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

// Moves' counts: a move is met at 5 results, one into the top tier at 10.
const (
	MoveCount    = 5
	TopMoveCount = 10
	// HeldToStart is how many highs, medium-highs, and mediums a reader's
	// window's reads hold between them before its reads count.
	HeldToStart = 5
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
// swapped, not finished).
type shadowLeft int

const (
	leftNoTry shadowLeft = iota + 1
	leftUnmarked
	leftAccount
	leftAgain
	leftSuperseded
)

// shadowLefts are every shadowLeft, in the order window_shadows asks them.
var shadowLefts = []shadowLeft{leftNoTry, leftUnmarked, leftAccount, leftAgain, leftSuperseded}

// words is why's words, the one place they are built; each is an SQL
// string's text too, so it holds no quote.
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

// shadowLeftSQL is window_shadows' left_out for its reasons, over the view's
// row s: each shadowLeft's words where its case holds, asked in order.
func shadowLeftSQL() string {
	cases := map[shadowLeft]string{
		leftNoTry:      "NOT s.is_try",
		leftUnmarked:   "NOT s.marked",
		leftAccount:    "s.no_result = '" + ticket.NoResultAccount + "'",
		leftAgain:      "s.no_result != ''",
		leftSuperseded: "NOT s.result",
	}
	var b strings.Builder
	for _, why := range shadowLefts {
		b.WriteString("WHEN " + cases[why] + " THEN '" + why.words() + "' ")
	}
	return b.String()
}

// Views are the tally's own, temporary on its connection and dropped at its
// end, over the index's views (ticket.indexSchema) and the tables it loads:
// windows, each roster entry's from its since; reads and findings, the
// studio's rows, each read with its own held count and its outcomes mark, each
// finding with the address of the project's pull request it is matched to
// (pulls.address, NULL for none), whether its outcome is held, and its
// reader's entry and day where it counts in that reader's findings by outcome
// and grade, each empty where it does not; marks, the address of each pull
// request a read of reads.csv is matched to and whether every read of it
// carries outcomes yes; temporary, as the tables they read are, so that
// nothing of them is in the index's file. A pull request's held findings are
// its distinct held findings by grade, each counted once whichever readers'
// rows hold it, its medium-lows and lows NULL, not recorded, unless every read
// of it is marked. window_pulls and window_shadows are the index's rows in
// their entry's window, each with the reason it is left out ("" where it
// counts), entries one row per entry over its window, each sum of behaviour
// lines beside the count of its rows that held none, its medium-lows and lows
// beside the count of its pull requests that had them not recorded
// (unrecorded), a shadow's cost and time its ticket's every try's
// (tries_cost_usd, tries_minutes) on the row of its result, and a reader's
// count of marked reads; and reader_findings each reader entry's findings in
// its window by outcome and grade.
var Views = `
CREATE TEMP TABLE windows (project TEXT, key TEXT, role TEXT, kind TEXT, harness TEXT, model TEXT, effort TEXT, tier INTEGER, since TEXT);
CREATE TEMP TABLE reads (line INTEGER, day TEXT, pr INTEGER, repo TEXT, reader TEXT, key TEXT, held INTEGER, outcomes INTEGER);
CREATE TEMP TABLE marks (pr_url TEXT, every INTEGER);
CREATE TEMP TABLE findings (line INTEGER, pr INTEGER, repo TEXT, pr_url TEXT, finding TEXT, grade TEXT, outcome TEXT, held INTEGER, key TEXT, day TEXT);
CREATE TEMP VIEW pull_request_findings AS
SELECT p.*,
  (SELECT count(DISTINCT f.finding) FROM findings f WHERE f.pr_url = p.pr_url AND f.held AND f.grade = 'high') AS high,
  (SELECT count(DISTINCT f.finding) FROM findings f WHERE f.pr_url = p.pr_url AND f.held AND f.grade = 'medium-high') AS medium_high,
  (SELECT count(DISTINCT f.finding) FROM findings f WHERE f.pr_url = p.pr_url AND f.held AND f.grade = 'medium') AS medium,
  CASE WHEN (SELECT m.every FROM marks m WHERE m.pr_url = p.pr_url) THEN
    (SELECT count(DISTINCT f.finding) FROM findings f WHERE f.pr_url = p.pr_url AND f.held AND f.grade = 'medium-low') END AS medium_low,
  CASE WHEN (SELECT m.every FROM marks m WHERE m.pr_url = p.pr_url) THEN
    (SELECT count(DISTINCT f.finding) FROM findings f WHERE f.pr_url = p.pr_url AND f.held AND f.grade = 'low') END AS low
FROM main.pull_requests p;
CREATE TEMP VIEW window_pulls AS
SELECT w.key, p.*,
  CASE WHEN p.swapped THEN 'a run of it swapped its model'
    WHEN coalesce(nullif(p.level, 0), p.pr_level, 0) > w.tier THEN 'above its entry''s tier'
    WHEN p.state = 'open' THEN 'open' ELSE '' END AS left_out
FROM windows w JOIN pull_request_findings p ON p.project = w.project AND p.role = w.role AND p.kind = w.kind
  AND p.harness = w.harness AND p.model = w.model AND p.effort = w.effort AND p.started_at >= w.since;
CREATE TEMP VIEW window_shadows AS
SELECT w.key, s.*,
  CASE ` + shadowLeftSQL() + `
    WHEN s.swapped THEN 'it swapped its model' WHEN s.skew = 'skewed' THEN 'skewed by ' || s.skewed_by
    WHEN NOT s.finished THEN 'not finished' ELSE '' END AS left_out
FROM windows w JOIN main.shadows s ON s.project = w.project AND s.role = w.role AND s.kind = w.kind
  AND s.harness = w.harness AND s.model = w.model AND s.effort = w.effort AND s.started_at >= w.since;
CREATE TEMP VIEW entries AS
SELECT w.key, w.role, w.tier, w.since,
  coalesce(p.results, 0) AS pulls, coalesce(p.merged, 0) AS merged, coalesce(p.closed, 0) AS closed,
  coalesce(p.fix_rounds, 0) AS fix_rounds, coalesce(p.fix_rounds_over, 0) AS fix_rounds_over, coalesce(p.first_tries, 0) AS first_tries,
  coalesce(p.high, 0) AS high, coalesce(p.medium_high, 0) AS medium_high, coalesce(p.medium, 0) AS medium,
  coalesce(p.medium_low, 0) AS medium_low, coalesce(p.low, 0) AS low, coalesce(p.unrecorded, 0) AS unrecorded,
  coalesce(p.cost_usd, 0) AS pull_cost, coalesce(p.cost_equivalent_usd, 0) AS pull_equivalent, coalesce(p.minutes, 0) AS pull_minutes,
  coalesce(p.behaviour_lines, 0) AS behaviour_lines, coalesce(p.no_lines, 0) AS pull_no_lines,
  coalesce(p.earlier_heads, 0) AS earlier_heads, coalesce(p.unknown_heads, 0) AS unknown_heads,
  coalesce(s.results, 0) AS shadows, coalesce(s.gate_passes, 0) AS gate_passes, coalesce(s.cost_usd, 0) AS shadow_cost, coalesce(s.equivalent, 0) AS shadow_equivalent,
  coalesce(s.minutes, 0) AS shadow_minutes, coalesce(s.behaviour_lines, 0) AS shadow_lines, coalesce(s.no_lines, 0) AS shadow_no_lines,
  coalesce(r.reads, 0) AS reads, coalesce(r.held, 0) AS held, coalesce(r.marked, 0) AS marked
FROM windows w
LEFT JOIN (SELECT key, count(*) AS results, sum(state = 'merged') AS merged, sum(state = 'closed') AS closed,
  sum(fix_rounds) AS fix_rounds, count(fix_rounds) AS fix_rounds_over,
  sum(coalesce(first_try, 0)) AS first_tries, sum(high) AS high, sum(medium_high) AS medium_high, sum(medium) AS medium,
  sum(medium_low) AS medium_low, sum(low) AS low, sum(medium_low IS NULL) AS unrecorded,
  sum(cost_usd) AS cost_usd, sum(cost_equivalent_usd) AS cost_equivalent_usd, sum(minutes) AS minutes, sum(behaviour_lines) AS behaviour_lines, sum(behaviour_lines IS NULL) AS no_lines,
  sum(coalesce(earlier_head, 0)) AS earlier_heads, sum(state = 'merged' AND earlier_head IS NULL) AS unknown_heads
  FROM window_pulls WHERE left_out = '' GROUP BY key) p ON p.key = w.key
LEFT JOIN (SELECT key, count(*) AS results, sum(coalesce(gate_passed, 0)) AS gate_passes,
  sum(tries_cost_usd) AS cost_usd, sum(tries_equivalent_usd) AS equivalent, sum(tries_minutes) AS minutes, sum(behaviour_lines) AS behaviour_lines,
  sum(behaviour_lines IS NULL) AS no_lines
  FROM window_shadows WHERE left_out = '' GROUP BY key) s ON s.key = w.key
LEFT JOIN (SELECT r.key, count(*) AS reads, sum(r.held) AS held, sum(r.outcomes) AS marked
  FROM reads r JOIN windows w ON w.key = r.key AND r.day >= w.since GROUP BY r.key) r
  ON r.key = w.key;
CREATE TEMP VIEW reader_findings AS
SELECT w.key, f.outcome, f.grade, count(*) AS findings
FROM windows w JOIN findings f ON f.key = w.key AND f.day >= w.since GROUP BY w.key, f.outcome, f.grade;
`

// dropViews takes the tally's own away again before its connection goes
// back to the index.
const dropViews = `
DROP VIEW IF EXISTS temp.reader_findings;
DROP VIEW IF EXISTS temp.entries; DROP VIEW IF EXISTS temp.window_shadows; DROP VIEW IF EXISTS temp.window_pulls;
DROP VIEW IF EXISTS temp.pull_request_findings;
DROP TABLE IF EXISTS temp.findings; DROP TABLE IF EXISTS temp.marks; DROP TABLE IF EXISTS temp.reads; DROP TABLE IF EXISTS temp.windows;
`

// Report is what the tally found, printed and as --json alike.
type Report struct {
	// Project and RecordsCommit are the project and its records' commit the
	// rows were read at; Studio and StudioCommit the studio the readers'
	// tables came from and its commit, and Uncommitted the tables, and the
	// reader batches' file, that differ from that commit.
	Project       string   `json:"project"`
	RecordsCommit string   `json:"records_commit"`
	Studio        string   `json:"studio"`
	StudioCommit  string   `json:"studio_commit"`
	Uncommitted   []string `json:"uncommitted"`
	Entries       []Entry  `json:"entries"`
	// Batches are the charter's Builder batches and the studio's reader
	// batches, each counted with its state, and what no batch holds; none of
	// it joins LeftOut.
	Batches Batches `json:"batches"`
	// LeftOut names, by table, line, and why, each of the readers' rows that
	// does not count whole: a row left out of every count and mark; a read
	// left out of its reader's counts, which still marks the pull request it
	// is matched to; a row whose repo matches none of the project's pull
	// requests of its number, which marks none and holds its finding for none
	// and still counts for its reader; and a finding left out of its reader's
	// findings by outcome and grade, saying "alone" where it is held or not as
	// its outcome says, and not where its repo matches none.
	LeftOut []string `json:"left_out"`
}

// Entry is one roster entry's tally over its window.
type Entry struct {
	Key   string `json:"key"`
	Role  string `json:"role"`
	Tier  int    `json:"tier"`
	Since string `json:"since"`
	// A Builder's: its pull requests at its own tier, and its shadows as a
	// candidate; an Inspector's: its reads.
	Pulls   *Pulls   `json:"pull_requests,omitempty"`
	Shadows *Shadows `json:"shadows,omitempty"`
	Reads   *Reads   `json:"reads,omitempty"`
}

// Count is a kind of result's count and, for each move the entry's tier
// allows, whether it is met.
type Count struct {
	Results int    `json:"results"`
	Moves   []Move `json:"moves"`
}

// Move is a move into tier Into, met at Need results.
type Move struct {
	Into int  `json:"into"`
	Need int  `json:"need"`
	Met  bool `json:"met"`
}

// NotRecorded is the key of a Builder's Held that counts its pull requests
// whose medium-lows and lows were not recorded, which is not 0: one with no
// read in reads.csv, or a read of it that does not carry outcomes yes.
const NotRecorded = "not-recorded"

// Pulls are a Builder's pull requests in its window, merged or closed, at a
// level its tier takes, and their measures. A sum of behaviour lines is said
// beside how many pull requests held no count (NoBehaviourLines), and the
// merged ones whose head was pushed after the gate beside those it cannot be
// told of (UnknownHeads). Held are their held findings at each of the five
// grades, a wrong or intentional one in none, the medium-lows and lows summed
// over the pull requests that had them recorded, beside how many had them not
// recorded (NotRecorded). FixRounds are their rounds after the opening pull
// request, summed over the FixRoundsOver of them whose every run was written
// where the records count rounds by the ticket (ticket.RoundsVersion), the
// others' left out. CostUSD is their runs' money, a run whose record names
// no account among it, and EquivalentUSD apart from it their runs' on a
// person's plan (ticket.RunRecord.CostEquivalent), at API rates as an
// equivalent and never money.
type Pulls struct {
	Count
	Merged           int            `json:"merged"`
	Closed           int            `json:"closed"`
	FixRounds        int            `json:"fix_rounds"`
	FixRoundsOver    int            `json:"fix_rounds_over"`
	FirstTries       int            `json:"first_try_gate_passes"`
	Held             map[string]int `json:"held"`
	CostUSD          float64        `json:"cost_usd"`
	EquivalentUSD    float64        `json:"cost_equivalent_usd"`
	Minutes          float64        `json:"minutes"`
	BehaviourLines   int            `json:"behaviour_lines"`
	NoBehaviourLines int            `json:"behaviour_lines_none"`
	EarlierHeads     int            `json:"earlier_heads"`
	UnknownHeads     int            `json:"earlier_heads_unknown"`
	LeftOut          []string       `json:"left_out"`
}

// Shadows are a Builder's finished shadows in its window, none skewed, each
// its ticket's result by the retry table, and their measures, every try's
// cost and time among them, the cost's money and plans' equivalents apart as
// a pull request's are; Unknown names those whose skew cannot be told.
type Shadows struct {
	Count
	GatePasses       int      `json:"gate_passes"`
	CostUSD          float64  `json:"cost_usd"`
	EquivalentUSD    float64  `json:"cost_equivalent_usd"`
	Minutes          float64  `json:"minutes"`
	BehaviourLines   int      `json:"behaviour_lines"`
	NoBehaviourLines int      `json:"behaviour_lines_none"`
	Unknown          []string `json:"unknown"`
	LeftOut          []string `json:"left_out"`
}

// Reads are a reader's reads in its window, and the highs, medium-highs, and
// mediums they held: they count once those reach HeldToStart. WithOutcomes is
// how many of them carry outcomes yes, and Findings what it found in its
// window that carries an outcome, by outcome and then grade, every outcome and
// grade present.
type Reads struct {
	Count
	Reads        int                       `json:"reads"`
	Held         int                       `json:"held"`
	Started      bool                      `json:"started"`
	WithOutcomes int                       `json:"reads_with_outcomes"`
	Findings     map[string]map[string]int `json:"findings"`
}

// moves are the moves an entry at tier makes, by its kind of result: its own
// tier's results move it either way, one tier, a candidate's into the tier
// above it alone.
func moves(tier, results int, candidate bool) []Move {
	var out []Move
	for _, into := range []int{tier + 1, tier - 1} {
		if into < 1 || into > charter.MaxTier || candidate && into < tier {
			continue
		}
		need := MoveCount
		if into == charter.MaxTier {
			need = TopMoveCount
		}
		out = append(out, Move{Into: into, Need: need, Met: results >= need})
	}
	return out
}

// Tally counts the results of every entry of roster, the project's, over its
// window, on conn, the index's connection, with the readers' tables loaded
// into it for this run and dropped after. Each row of tables is matched first
// to the project's pull request it names (Tables.match, pulls.address): by
// its repo, in any letter case, an address that spells the repository as the
// row does before one in other letters, and its number; or, where it gives no
// repo, by its number where that number is one repository's, letter case
// alone making no second. A row that gives no repo where its number is more
// than one repository's is taken out of tables, and one whose repo is the
// repository of none of the project's pull requests of its number marks none
// and holds its finding for none, each named in tables' LeftOut.
func Tally(ctx context.Context, conn *sql.Conn, project string, roster *charter.Roster, tables *Tables) ([]Entry, error) {
	if _, err := conn.ExecContext(ctx, dropViews+Views); err != nil {
		return nil, fmt.Errorf("the tally's own tables: %w", err)
	}
	// Dropped whatever the tally found: they are the connection's alone, and
	// a failed drop leaves nothing in the index's file.
	defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), dropViews) }()
	ps, err := pullsOf(ctx, conn, project)
	if err != nil {
		return nil, fmt.Errorf("the project's pull requests: %w", err)
	}
	tables.match(ps)
	var listed []charter.Entry
	if roster != nil {
		listed = roster.Entries
	}
	for _, e := range listed {
		if _, err := conn.ExecContext(ctx, `INSERT INTO temp.windows VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			project, e.Key.String(), e.Role, e.Kind, e.Harness, e.Model, e.Effort, e.Tier, e.Since.String()); err != nil {
			return nil, err
		}
	}
	for _, r := range tables.Reads {
		if _, err := conn.ExecContext(ctx, `INSERT INTO temp.reads VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, r.Line, r.Day, r.PR, r.Repo, r.Reader, r.Key.String(), r.Held, r.Outcomes); err != nil {
			return nil, err
		}
	}
	for address, every := range tables.marks(ps) {
		if _, err := conn.ExecContext(ctx, `INSERT INTO temp.marks VALUES (?, ?)`, address, every); err != nil {
			return nil, err
		}
	}
	for _, f := range tables.Findings {
		key, day := "", ""
		if f.Counted {
			key, day = f.Key.String(), f.Day
		}
		at := ps.address(f.Repo, f.PR)
		if _, err := conn.ExecContext(ctx, `INSERT INTO temp.findings VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, f.Line, f.PR, f.Repo, sql.NullString{String: at, Valid: at != ""},
			f.Finding, f.Grade, f.Outcome, f.Held, key, day); err != nil {
			return nil, err
		}
	}
	rows, err := conn.QueryContext(ctx, `SELECT key, role, tier, since, pulls, merged, closed, fix_rounds, fix_rounds_over, first_tries, high, medium_high, medium,
		medium_low, low, unrecorded, pull_cost, pull_equivalent, pull_minutes, behaviour_lines, pull_no_lines, earlier_heads, unknown_heads, shadows, gate_passes,
		shadow_cost, shadow_equivalent, shadow_minutes, shadow_lines, shadow_no_lines, reads, held, marked FROM temp.entries ORDER BY role, key`)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for rows.Next() {
		var e Entry
		var p Pulls
		var s Shadows
		var r Reads
		var high, mediumHigh, medium, mediumLow, low, unrecorded int
		if err := rows.Scan(&e.Key, &e.Role, &e.Tier, &e.Since, &p.Results, &p.Merged, &p.Closed, &p.FixRounds, &p.FixRoundsOver, &p.FirstTries, &high, &mediumHigh, &medium,
			&mediumLow, &low, &unrecorded, &p.CostUSD, &p.EquivalentUSD, &p.Minutes, &p.BehaviourLines, &p.NoBehaviourLines, &p.EarlierHeads, &p.UnknownHeads, &s.Results, &s.GatePasses,
			&s.CostUSD, &s.EquivalentUSD, &s.Minutes, &s.BehaviourLines, &s.NoBehaviourLines, &r.Reads, &r.Held, &r.WithOutcomes); err != nil {
			rows.Close()
			return nil, err
		}
		switch e.Role {
		case config.RoleBuilder:
			p.Held = map[string]int{"high": high, "medium-high": mediumHigh, "medium": medium, "medium-low": mediumLow, "low": low, NotRecorded: unrecorded}
			p.Moves, s.Moves = moves(e.Tier, p.Results, false), moves(e.Tier, s.Results, true)
			p.LeftOut, s.LeftOut, s.Unknown = []string{}, []string{}, []string{}
			e.Pulls, e.Shadows = &p, &s
		case config.RoleInspector:
			r.Started = r.Held >= HeldToStart
			if r.Started {
				r.Results = r.Reads
			}
			r.Moves = moves(e.Tier, r.Results, false)
			r.Findings = map[string]map[string]int{}
			for _, outcome := range Outcomes {
				r.Findings[outcome] = map[string]int{}
				for _, grade := range Severities {
					r.Findings[outcome][grade] = 0
				}
			}
			e.Reads = &r
		}
		out = append(out, e)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := byOutcome(ctx, conn, out); err != nil {
		return nil, err
	}
	return out, named(ctx, conn, out)
}

// byOutcome fills each reader entry's findings in its window by outcome and
// grade.
func byOutcome(ctx context.Context, conn *sql.Conn, entries []Entry) error {
	at := map[string]*Reads{}
	for i := range entries {
		if entries[i].Reads != nil {
			at[entries[i].Key] = entries[i].Reads
		}
	}
	rows, err := conn.QueryContext(ctx, `SELECT key, outcome, grade, findings FROM temp.reader_findings`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key, outcome, grade string
		var n int
		if err := rows.Scan(&key, &outcome, &grade, &n); err != nil {
			return err
		}
		if r := at[key]; r != nil && r.Findings[outcome] != nil {
			r.Findings[outcome][grade] = n
		}
	}
	return rows.Err()
}

// named fills each Builder entry's lists: the pull requests and shadows in its
// window left out, by why, and the shadows whose skew cannot be told.
func named(ctx context.Context, conn *sql.Conn, entries []Entry) error {
	at := map[string]*Entry{}
	for i := range entries {
		at[entries[i].Key] = &entries[i]
	}
	rows, err := conn.QueryContext(ctx, `SELECT key, 'pull request ' || coalesce(pr, pr_url) || ' (' || ticket || ')', left_out FROM temp.window_pulls WHERE left_out NOT IN ('', 'open')
		UNION ALL SELECT key, 'shadow run ' || run_id || ' (' || ticket || ')', CASE WHEN left_out = '' THEN 'unknown' ELSE left_out END
		FROM temp.window_shadows WHERE left_out != 'not finished' AND (left_out != '' OR skew = 'unknown') ORDER BY 1, 2`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key, what, why string
		if err := rows.Scan(&key, &what, &why); err != nil {
			return err
		}
		e := at[key]
		switch {
		case e == nil || e.Pulls == nil:
		case strings.HasPrefix(what, "pull request"):
			e.Pulls.LeftOut = append(e.Pulls.LeftOut, what+": "+why)
		case why == "unknown":
			e.Shadows.Unknown = append(e.Shadows.Unknown, what+": it or its real run holds no ticket version or Inputs' digest to compare (a record from before version 5, or an Inputs file that could not be read)")
		default:
			e.Shadows.LeftOut = append(e.Shadows.LeftOut, what+": "+why)
		}
	}
	return rows.Err()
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
