package tally

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The Builders' summary: each Builder entry's rows by level and kind, across
// its sinces with no window. As an assigned Builder, its builds of new work,
// assessed, and its builds of fixes apart, from the index's pull requests'
// view, the run records it holds, and the studio's reads, findings, and
// checks; as a Builder shadow, its shadows compared with their leads, from
// comparisons.csv, assessed, and its shadow tries' measures, from the index's
// shadows' view. Each metric counts the rows complete for it, read from the
// rows and never from a date in the code; the core percentages, with those
// --assess names, are assessed against the leader of the entry's tier at that
// level and kind by Wilson's range, and a shadow's part of its paired
// findings against half.

// The Builders' percentages, by the names the summary prints and --assess
// takes: an assigned Builder's gate passed first try and clean first builds,
// a Builder shadow's part of its paired held highs to mediums and its matched
// or beaten, and its shadow tries' gate passes.
const (
	GateFirstTry     = "gate-first-try"
	CleanFirstBuilds = "clean-first-builds"
	ShadowPart       = "shadow-part-high-to-medium"
	MatchedOrBeaten  = "matched-or-beaten"
	ShadowGatePasses = "shadow-gate-passes"
)

// BuilderPercentages are the Builders' percentages, in the order the summary
// prints them.
var BuilderPercentages = []string{GateFirstTry, CleanFirstBuilds, ShadowPart, MatchedOrBeaten, ShadowGatePasses}

// BuilderCorePercentages are the Builders' core percentages, every run's.
var BuilderCorePercentages = []string{CleanFirstBuilds, ShadowPart, MatchedOrBeaten}

// The kinds a Builder's rows are assessed in, each with leaders of its own:
// an assigned Builder's builds of new work, and a Builder shadow's rows; and
// a reader's, which the flag names its cases' kind by, a reader's leader
// carrying none.
const (
	KindAssigned = "assigned"
	KindShadow   = "shadow"
	KindReader   = "reader"
)

// both is the word a comparer prefers neither build by.
const both = "both"

// The read_kind words a round 1 read marks its build's kind by, set against
// the records' own.
const (
	readKindFirst = "first"
	readKindFix   = "fix"
)

// BuilderSummary is a Builder entry's summary, each list by level, lowest
// first, a level with none printing nothing: NewWork, its builds of new work;
// Fixes, its builds of fixes, with no assessment; Shadows, its shadows of
// comparisons.csv by their level; Tries, its shadow tries' measures by their
// records' level, with no assessment but by --assess. LeftOut names its builds
// and shadow tries left out of its metrics, by why; Named its builds counted
// whose rows disagree with the records or with each other; and Unknown its
// shadow tries counted whose skew cannot be told. Each is the words of its
// notes, by their noted reasons.
type BuilderSummary struct {
	NewWork []BuildRow  `json:"new_work"`
	Fixes   []BuildRow  `json:"fixes"`
	Shadows []ShadowRow `json:"shadows"`
	Tries   []TriesRow  `json:"shadow_tries"`
	LeftOut []string    `json:"left_out"`
	Named   []string    `json:"named"`
	Unknown []string    `json:"unknown"`
	notes   []note
}

// BuildRow is a Builder's builds of one kind at one level, merged or closed:
// how many, and of each; GateFirstTry and, for new work, CleanFirstBuilds,
// beside CheckUnknown, how many of the builds of new work it counted had no
// round 1 check, or checks that disagree, and so were judged on their gate
// and their round 1 held findings alone, clean or not; their held findings;
// their unfulfilled findings; their late misses; their fix rounds, summed over
// the FixRoundsOver of them written where the records count rounds by the
// ticket (ticket.RoundsVersion); their gate returns; their cost, money and
// plans' equivalents apart, and minutes; and their behaviour lines, beside
// how many held no count, and the merged ones whose head was pushed after the
// gate beside those it cannot be told of. Each metric has its span: the rows
// it left out and the first day it counts. A row of new work carries its
// assessments and its own past, and a row of fixes neither; units are the
// builds each percentage counted, with their days.
type BuildRow struct {
	Level            int                   `json:"level"`
	Builds           int                   `json:"builds"`
	Merged           int                   `json:"merged"`
	Closed           int                   `json:"closed"`
	Percentages      map[string]Percentage `json:"percentages"`
	CheckUnknown     int                   `json:"check_unknown"`
	Held             Held                  `json:"held"`
	Unfulfilled      Counted               `json:"unfulfilled"`
	LateMisses       LateMisses            `json:"late_misses"`
	FixRounds        int                   `json:"fix_rounds"`
	FixRoundsOver    int                   `json:"fix_rounds_over"`
	FixRoundsSpan    Span                  `json:"fix_rounds_span"`
	GateReturns      Returns               `json:"gate_returns"`
	CostUSD          float64               `json:"cost_usd"`
	EquivalentUSD    float64               `json:"cost_equivalent_usd"`
	CostSpan         Span                  `json:"cost_span"`
	Minutes          float64               `json:"minutes"`
	MinutesSpan      Span                  `json:"minutes_span"`
	BehaviourLines   int                   `json:"behaviour_lines"`
	NoBehaviourLines int                   `json:"behaviour_lines_none"`
	BehaviourSpan    Span                  `json:"behaviour_lines_span"`
	EarlierHeads     int                   `json:"earlier_heads"`
	UnknownHeads     int                   `json:"earlier_heads_unknown"`
	Assessments      []Assessment          `json:"assessments,omitempty"`
	OwnPast          []Past                `json:"own_past,omitempty"`
	units            units
}

// Held are a row's held findings at each grade over its complete builds:
// ByGrade, those of each build's round 1 reads that count against its
// Builder; and Comparison, apart, those a comparer's rows of a settled
// outcome alone added that name it, a row whose outcome is held or none
// counting in its shadow's paired findings alone.
type Held struct {
	ByGrade    map[string]int `json:"by_grade"`
	Comparison map[string]int `json:"comparison"`
	Span
}

// Counted is a count over the rows complete for it.
type Counted struct {
	Count int `json:"count"`
	Span
}

// Returns are a row's gate returns, the runs the retry table marks so
// (run.GateReturn), a gate judged again counting for the run it continues,
// over the builds or shadow tries it counted: Count, their returns, every
// round's and on any check; Over, how many builds or tries; and ByCheck, how
// many returns failed each check, a return counted under each check it
// failed, so that the split's sum may pass Count. Its span leaves out a build
// or a try where a failed check of one of its runs names no mender. It is a
// count, and no assessment reaches it.
type Returns struct {
	Count   int            `json:"count"`
	Over    int            `json:"over"`
	ByCheck map[string]int `json:"by_check"`
	Span
}

// add counts the returns of a build or a shadow try of day, each the names of
// the checks it failed, where mended, every failed check of its runs naming
// its mender, and leaves it out otherwise.
func (g *Returns) add(returns [][]string, mended bool, day string) {
	if !mended {
		g.LeftOut++
		return
	}
	g.Over++
	g.take(day)
	for _, checks := range returns {
		g.Count++
		for _, check := range slices.Compact(slices.Sorted(slices.Values(checks))) {
			g.ByCheck[check]++
		}
	}
}

// ShadowRow is a Builder's shadows of comparisons.csv at one level: how many,
// and how many a comparer compared, with the span of those; their paired
// findings; ShadowPart and MatchedOrBeaten; each provider's calls; Split, the
// share of the compared shadows with a call whose comparers' rows disagree;
// its assessments; and its own past. units are the shadows each percentage
// counted, with their days.
type ShadowRow struct {
	Level        int                   `json:"level"`
	Shadows      int                   `json:"shadows"`
	Compared     int                   `json:"compared"`
	ComparedSpan Span                  `json:"compared_span"`
	Paired       Paired                `json:"paired"`
	Percentages  map[string]Percentage `json:"percentages"`
	Calls        map[string]Calls      `json:"calls"`
	Split        Percentage            `json:"split"`
	Assessments  []Assessment          `json:"assessments"`
	OwnPast      []Past                `json:"own_past"`
	units        units
}

// Paired are the paired findings of a row's shadows: each build's held
// findings at each grade, the lead's and the shadow's, over Tickets, and
// Differences, by ticket, the shadow's held highs to mediums less its lead's.
type Paired struct {
	Lead        map[string]int `json:"lead"`
	Shadow      map[string]int `json:"shadow"`
	Tickets     int            `json:"tickets"`
	Differences map[string]int `json:"differences"`
	Span
}

// Calls are one provider's comparers' calls: rows preferring the lead's
// Builder, the shadow's, and both, its span leaving out its comparers' rows
// that prefer neither yet.
type Calls struct {
	Lead   int `json:"lead"`
	Shadow int `json:"shadow"`
	Both   int `json:"both"`
	Span
}

// TriesRow is a Builder's finished shadow tries that are their tickets'
// results, none skewed, at one level of their records: how many, their gate
// passes (ShadowGatePasses), the gate returns of every run of their shadows,
// every try's cost and time with them, and their behaviour lines, beside how
// many held no count, each with its span; and its assessments and its own
// past, where --assess names shadow-gate-passes. units are the tries it
// counted, with their days.
type TriesRow struct {
	Level            int                   `json:"level"`
	Results          int                   `json:"results"`
	Percentages      map[string]Percentage `json:"percentages"`
	GateReturns      Returns               `json:"gate_returns"`
	CostUSD          float64               `json:"cost_usd"`
	EquivalentUSD    float64               `json:"cost_equivalent_usd"`
	CostSpan         Span                  `json:"cost_span"`
	Minutes          float64               `json:"minutes"`
	MinutesSpan      Span                  `json:"minutes_span"`
	BehaviourLines   int                   `json:"behaviour_lines"`
	NoBehaviourLines int                   `json:"behaviour_lines_none"`
	BehaviourSpan    Span                  `json:"behaviour_lines_span"`
	Assessments      []Assessment          `json:"assessments,omitempty"`
	OwnPast          []Past                `json:"own_past,omitempty"`
	units            units
}

// BuildersReport is what the Builders' summary says beside its entries' rows:
// the percentages it assessed, the core ones first; the leaders; and its own
// lists of the rows of comparisons.csv it names, none of which joins the
// tally's: LeftOut, those it leaves out of every count, and Named, those that
// still count, each the words of its notes.
type BuildersReport struct {
	Assessed []string `json:"assessed"`
	Leaders  []Leader `json:"leaders"`
	LeftOut  []string `json:"left_out"`
	Named    []string `json:"named"`
	notes    []note
}

// buildState is a build's state as the pull_requests view writes it, read
// once (buildStates): open, merged, or closed.
type buildState int

const (
	stateOpen buildState = iota
	stateMerged
	stateClosed
)

// buildStates are the states by the view's words for them; a word not here
// is open.
var buildStates = map[string]buildState{"open": stateOpen, "merged": stateMerged, "closed": stateClosed}

// skew is a shadow try's skew as the shadows view writes it, read once
// (skews): none, skewed, or unknown, where it cannot be told.
type skew int

const (
	skewNone skew = iota
	skewSkewed
	skewUnknown
)

// skews are the skews by the view's words for them.
var skews = map[string]skew{"no": skewNone, "skewed": skewSkewed, "unknown": skewUnknown}

// build is one of the project's pull requests as a Builder's summary counts
// it: its address, number, and ticket; its entry's key and its level, its
// first run's, else its pr_level; its state; whether a run of it swapped its
// model; whether its first try's gate passed; its fix rounds, nil where not
// counted; its gate returns, each the names of the checks it failed, and
// whether every failed check of its runs names its mender; whether its gate
// first passed after nothing but gate returns, its runs taken as its first
// try is, and the checks each of those returns failed; its cost, its
// equivalent, and its minutes; its behaviour lines and whether they are an
// earlier head's, each nil where not told; its day, its first run's start's
// in UTC; its Builder by its name, its first run's; and whether the records
// call a run of it a fix.
type build struct {
	address, ticket           string
	pr                        int
	key                       string
	level                     int
	state                     buildState
	swapped, firstTry         bool
	fixRounds, lines          *int
	returns                   [][]string
	mended                    bool
	cleared                   bool
	clearedBy                 [][]string
	earlier                   *bool
	cost, equivalent, minutes float64
	day, builder              string
	fix                       bool
}

// cleanGate reports whether build b's gate first passed with no failure
// before it but gate returns whose every failed check is a further test tier.
func (b *build) cleanGate() bool {
	return b.cleared && !slices.ContainsFunc(b.clearedBy, func(checks []string) bool {
		return slices.ContainsFunc(checks, func(check string) bool { return !furtherTier(check) })
	})
}

// furtherTier reports whether check is one of the repository's further test
// tiers, a tier the gate runs after test, by its whole name as the gate gives
// it (gate.TierCheck): test-tier-1 is one, and test, boundary-test-tier-1,
// and anti-cheat-tier-1 are not.
func furtherTier(check string) bool {
	n, ok := strings.CutPrefix(check, gate.CheckTestTier+"-")
	if !ok {
		return false
	}
	tier, err := strconv.Atoi(n)
	return err == nil && tier >= 1 && gate.TierCheck(tier) == check
}

// name names the build for a person: its number, else its address, and its
// ticket.
func (b *build) name() string {
	if b.pr > 0 {
		return fmt.Sprintf("pull request %d (%s)", b.pr, b.ticket)
	}
	return fmt.Sprintf("pull request %s (%s)", b.address, b.ticket)
}

// noted is why the Builders' summary names a build, a shadow try, or a row of
// comparisons.csv, each with words of its own (note.words); leaves says which
// it leaves out of every count, the rest still counting.
type noted int

const (
	// A build a run of which swapped its model, and one at no level, are left
	// out; one whose round 1 reads are marked the other way from the records,
	// and one whose round 1 checks disagree, its check unknown, count.
	noteSwappedBuild noted = iota + 1
	noteNoLevel
	noteMarkedOtherWay
	noteChecksDisagree
	// A shadow try that is no result (shadowLeft), that swapped its model, or
	// that is skewed is left out; one whose skew cannot be told counts.
	noteNoResult
	noteSwappedTry
	noteSkewedTry
	noteUnknownSkew
	// A shadow whose run is none or several of the project's shadow runs, one
	// with no run whose Builder the charter lacks, and one whose entry the
	// roster lacks are left out, and so is a row that prefers a name neither
	// Builder's nor both, one with no comparer that prefers any but its lead's
	// Builder, and one with no comparer beside rows that have one; a row whose
	// batch names no batch of its Builder at its level, whose comparer is a
	// name saasy's table of readers lacks, or whose provider is not its
	// comparer's model's maker, counts.
	noteNoShadowRun
	noteNoBuilder
	noteNoEntry
	notePreferredNeither
	noteLonePreference
	noteNoComparerBeside
	noteNoBatch
	noteUnknownComparer
	noteOtherProvider
)

// leaves reports whether a row named for why is left out of every count.
func (why noted) leaves() bool {
	switch why {
	case noteMarkedOtherWay, noteChecksDisagree, noteUnknownSkew, noteNoBatch, noteUnknownComparer, noteOtherProvider:
		return false
	case noteSwappedBuild, noteNoLevel, noteNoResult, noteSwappedTry, noteSkewedTry, noteNoShadowRun,
		noteNoBuilder, noteNoEntry, notePreferredNeither, noteLonePreference, noteNoComparerBeside:
	}
	return true
}

// note is a build, a shadow try, or a row of comparisons.csv the Builders'
// summary names, and why: the build; the try, with its reason for being no
// result and the pairs its skew differs by; or the row, where the whole
// shadow is left out the first of its shadow's, or the first whose shadow
// column is not empty where that column is why; and what why names beside it:
// lines, rows of reads.csv or chief-checks.csv; results, the round 1 checks'
// results; runs, how many shadow runs a row's shadow begins the IDs of; and
// text, the maker of a comparer's model, or a shadow's entry's key.
type note struct {
	why     noted
	build   *build
	try     *shadowRun
	row     Comparison
	lines   []int
	results []CheckResult
	runs    int
	text    string
}

// words are the note's words, the one place they are built: what it names,
// then why.
func (n note) words() string {
	var why string
	switch n.why {
	case noteSwappedBuild:
		why = "a run of it swapped its model, so its Builder's rows leave it out; its reads still count for their readers"
	case noteNoLevel:
		why = "neither its first run nor its pull request holds a level, so it is at no level of its Builder's summary and left out of its metrics"
	case noteMarkedOtherWay:
		mark, calls := readKindFix, "new work"
		if n.build.fix {
			mark, calls = readKindFirst, "a fix"
		}
		why = fmt.Sprintf("its round 1 reads in %s, %s, are marked read_kind %s, where the records call it %s; the records' word counts", ReadsFile, rowsSaid(n.lines), mark, calls)
	case noteChecksDisagree:
		results := make([]string, len(n.results))
		for i, r := range n.results {
			results[i] = r.String()
		}
		why = fmt.Sprintf("its round 1 rows of %s, %s, disagree (%s), so it is counted with its check unknown", ChecksFile, rowsSaid(n.lines), strings.Join(results, ", "))
	case noteNoResult:
		why = n.try.left.words()
	case noteSwappedTry:
		why = "it swapped its model"
	case noteSkewedTry:
		why = "skewed by " + n.try.skewedBy
	case noteUnknownSkew:
		why = "it or its real run holds no ticket version or Inputs' digest to compare (a record from before version 5, or an Inputs file that could not be read), so its skew cannot be told; it counts"
	case noteNoShadowRun:
		why = fmt.Sprintf("shadow %q begins the IDs of %d of the project's shadow runs, not one, so %s is left out", printable(n.row.Shadow), n.runs, n.shadowSaid())
	case noteNoBuilder:
		why = fmt.Sprintf("builder %q is no Builder of the charter, and its row names no shadow run, so %s is left out", printable(n.row.Builder), n.shadowSaid())
	case noteNoEntry:
		why = fmt.Sprintf("its shadow's entry, %s, is not in the roster, so %s is left out of every Builder's summary", n.text, n.shadowSaid())
	case notePreferredNeither:
		why = fmt.Sprintf("the row is left out: a preferred names the lead's Builder, the shadow's, %s, or both, and %q is none of them", printable(n.row.Builder), printable(n.row.Preferred))
	case noteLonePreference:
		why = fmt.Sprintf("preferred %q, with no comparer, is not its lead's Builder, the one such a row may prefer, so the row is left out", printable(n.row.Preferred))
	case noteNoComparerBeside:
		why = "it has no comparer beside rows of its shadow that have one, so it is no call and the row is left out"
	case noteNoBatch:
		why = fmt.Sprintf("the row still counts, but batch %q is not one of builder %s's [[shadow_batch]] batches at level %d", printable(n.row.Batch), printable(n.row.Builder), n.row.Level)
	case noteUnknownComparer:
		why = fmt.Sprintf("the row still counts, but saasy does not know comparer %q: saasy's table of readers holds %s", printable(n.row.Comparer), strings.Join(readerNames(), ", "))
	case noteOtherProvider:
		why = fmt.Sprintf("the row still counts, but provider %q is not the maker of its comparer's model, %s in saasy's list of models", printable(n.row.Provider), n.text)
	}
	return n.subject() + ": " + why
}

// subject names what the note is of: its build, its shadow try, or its row.
func (n note) subject() string {
	switch {
	case n.build != nil:
		return n.build.name()
	case n.try != nil:
		return fmt.Sprintf("shadow run %s (%s)", n.try.id, n.try.ticket)
	}
	return fmt.Sprintf("%s row %d", ComparisonsFile, n.row.Line)
}

// shadowSaid names the shadow of the note's row: its ticket's and Builder's.
func (n note) shadowSaid() string {
	return fmt.Sprintf("the shadow of %s by %s", printable(n.row.Ticket), printable(n.row.Builder))
}

// placed are the words of notes, each in its list by its reason: left out,
// named and counted, or, for a shadow try whose skew cannot be told, unknown.
func placed(notes []note) (leftOut, named, unknown []string) {
	leftOut, named, unknown = []string{}, []string{}, []string{}
	for _, n := range notes {
		switch {
		case n.why == noteUnknownSkew:
			unknown = append(unknown, n.words())
		case n.why.leaves():
			leftOut = append(leftOut, n.words())
		default:
			named = append(named, n.words())
		}
	}
	return leftOut, named, unknown
}

// buildsOf are the project's pull requests in the index's pull_requests view
// on conn, by their address, each with its Builder and whether the records
// call it a fix, read from its real Builder runs' records and their tickets'
// fixes there: a build's Builder is its first run's, a gate judged again
// after the rest, and it is a fix where any run of it is (ticket.IsFix), the
// runs read in their order whatever the order of the map that places them.
func buildsOf(ctx context.Context, conn *sql.Conn, project string) (map[string]*build, error) {
	rows, err := conn.QueryContext(ctx, `SELECT pr_url, coalesce(pr, 0), coalesce(ticket, ''), coalesce(role, ''), coalesce(kind, ''), coalesce(harness, ''), coalesce(model, ''),
		coalesce(effort, ''), coalesce(nullif(level, 0), pr_level, 0), state, coalesce(swapped, 0), coalesce(first_try, 0), fix_rounds, coalesce(cost_usd, 0),
		coalesce(cost_equivalent_usd, 0), coalesce(minutes, 0), behaviour_lines, earlier_head, coalesce(started_at, ''),
		coalesce(returned_checks, '[]'), coalesce(mends_named, 1), returned_first
		FROM main.pull_requests WHERE project = ?`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	builds := map[string]*build{}
	for rows.Next() {
		var b build
		var k config.Key
		var fixRounds, lines, earlier sql.NullInt64
		var state, started, returned string
		var first sql.NullString
		if err := rows.Scan(&b.address, &b.pr, &b.ticket, &k.Role, &k.Kind, &k.Harness, &k.Model, &k.Effort, &b.level, &state, &b.swapped, &b.firstTry, &fixRounds,
			&b.cost, &b.equivalent, &b.minutes, &lines, &earlier, &started, &returned, &b.mended, &first); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(returned), &b.returns); err != nil {
			return nil, fmt.Errorf("pull request %s's gate returns: %w", b.address, err)
		}
		if b.cleared = first.Valid; b.cleared {
			if err := json.Unmarshal([]byte(first.String), &b.clearedBy); err != nil {
				return nil, fmt.Errorf("pull request %s's gate returns before its gate first passed: %w", b.address, err)
			}
		}
		b.key, b.state, b.day = k.String(), buildStates[state], started[:min(len(started), len("2006-01-02"))]
		if fixRounds.Valid {
			n := int(fixRounds.Int64)
			b.fixRounds = &n
		}
		if lines.Valid {
			n := int(lines.Int64)
			b.lines = &n
		}
		if earlier.Valid {
			e := earlier.Int64 != 0
			b.earlier = &e
		}
		builds[b.address] = &b
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	runs, fixes, err := realRunsOf(ctx, conn, project)
	if err != nil {
		return nil, err
	}
	pulls := ticket.PullsOf(runs)
	first := map[string]*ticket.RunRecord{}
	for _, r := range runs {
		at := pulls[r.RunID]
		b := builds[at]
		if b == nil {
			continue
		}
		b.fix = b.fix || ticket.IsFix(r, fixes[r.Ticket])
		if f := first[at]; f == nil || before(r, f) {
			first[at] = r
		}
	}
	for at, r := range first {
		builds[at].builder = r.Builder
	}
	return builds, nil
}

// before reports whether run a comes before run b as a pull request's first
// run: a run that is no gate judged again before one that is, then the
// earlier start, then the lower ID.
func before(a, b *ticket.RunRecord) bool {
	if a.IsGateAgain() != b.IsGateAgain() {
		return !a.IsGateAgain()
	}
	if !a.StartedAt.Equal(b.StartedAt) {
		return a.StartedAt.Before(b.StartedAt)
	}
	return a.RunID < b.RunID
}

// realRunsOf are the project's real Builder runs' records in the index on
// conn, and its tickets' fixes by their IDs.
func realRunsOf(ctx context.Context, conn *sql.Conn, project string) ([]*ticket.RunRecord, map[string]string, error) {
	rows, err := conn.QueryContext(ctx, `SELECT json FROM main.runs WHERE project = ? AND role = 'builder' AND attempt != 'shadow' ORDER BY run_id`, project)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var runs []*ticket.RunRecord
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, nil, err
		}
		var r ticket.RunRecord
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			return nil, nil, fmt.Errorf("a run record in the index: %w", err)
		}
		runs = append(runs, &r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	fixes := map[string]string{}
	trows, err := conn.QueryContext(ctx, `SELECT id, coalesce(json_extract(json, '$.fixes'), '') FROM main.tickets WHERE project = ?`, project)
	if err != nil {
		return nil, nil, err
	}
	defer trows.Close()
	for trows.Next() {
		var id, fix string
		if err := trows.Scan(&id, &fix); err != nil {
			return nil, nil, err
		}
		fixes[id] = fix
	}
	return runs, fixes, trows.Err()
}

// shadowRun is a row of the index's shadows view as the Builders' summary
// reads it: the run's ID, its entry's key, its level, its ticket; why it is
// no result, 0 where it is one; whether it swapped its model, its skew and
// the pairs that differ, and whether it is finished; its gate's pass; its
// shadow's every run's gate returns, each the names of the checks it failed,
// and whether every failed check of them names its mender; its shadow's
// every try's cost, equivalent, and minutes; its behaviour lines, nil for
// none; and its day, its start's in UTC.
type shadowRun struct {
	id, key                   string
	level                     int
	ticket                    string
	left                      shadowLeft
	swapped                   bool
	skew                      skew
	skewedBy                  string
	finished, passed          bool
	returns                   [][]string
	mended                    bool
	cost, equivalent, minutes float64
	lines                     *int
	day                       string
}

// shadowRunsOf are the project's shadow runs in the index's shadows view on
// conn, each with its reason to be no result (shadowLeftSQL) and what the
// tries' row judges it by beside it.
func shadowRunsOf(ctx context.Context, conn *sql.Conn, project string) ([]shadowRun, error) {
	rows, err := conn.QueryContext(ctx, `SELECT s.run_id, coalesce(s.role, ''), coalesce(s.kind, ''), coalesce(s.harness, ''), coalesce(s.model, ''), coalesce(s.effort, ''),
		coalesce(s.level, 0), coalesce(s.ticket, ''), `+shadowLeftSQL()+`, coalesce(s.swapped, 0), coalesce(s.skew, ''), coalesce(s.skewed_by, ''), coalesce(s.finished, 0),
		coalesce(s.gate_passed, 0), coalesce(s.tries_returned_checks, '[]'), coalesce(s.tries_mends_named, 1), s.tries_cost_usd, s.tries_equivalent_usd, s.tries_minutes,
		s.behaviour_lines, coalesce(s.started_at, '')
		FROM main.shadows s WHERE s.project = ? ORDER BY s.run_id`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []shadowRun
	for rows.Next() {
		var s shadowRun
		var k config.Key
		var skewed, returned string
		var lines sql.NullInt64
		if err := rows.Scan(&s.id, &k.Role, &k.Kind, &k.Harness, &k.Model, &k.Effort, &s.level, &s.ticket, &s.left, &s.swapped, &skewed, &s.skewedBy, &s.finished,
			&s.passed, &returned, &s.mended, &s.cost, &s.equivalent, &s.minutes, &lines, &s.day); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(returned), &s.returns); err != nil {
			return nil, fmt.Errorf("shadow run %s's gate returns: %w", s.id, err)
		}
		s.key, s.skew, s.day = k.String(), skews[skewed], s.day[:min(len(s.day), len("2006-01-02"))]
		if lines.Valid {
			n := int(lines.Int64)
			s.lines = &n
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ofTicket is a Builder shadow's ticket and the name of its Builder.
type ofTicket struct{ ticket, builder string }

// shadowDaysOf are the days the project's Builder shadows first started, by
// ticket and Builder: the UTC day of the earliest start among the shadow runs
// of that ticket by that Builder in the index on conn, every run among them,
// a gate judged again and a write in place of a claim as well.
func shadowDaysOf(ctx context.Context, conn *sql.Conn, project string) (map[ofTicket]string, error) {
	rows, err := conn.QueryContext(ctx, `SELECT coalesce(ticket, ''), coalesce(json_extract(json, '$.builder.name'), ''), coalesce(min(started_at), '')
		FROM main.runs WHERE project = ? AND attempt = 'shadow' GROUP BY 1, 2`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	days := map[ofTicket]string{}
	for rows.Next() {
		var at ofTicket
		var started string
		if err := rows.Scan(&at.ticket, &at.builder, &started); err != nil {
			return nil, err
		}
		days[at] = started[:min(len(started), len("2006-01-02"))]
	}
	return days, rows.Err()
}

// buildCount is a row of builds being counted: the row, and its gate passed
// first try and its clean first builds, each counting builds by their
// address; and whether it counted any build.
type buildCount struct {
	row         BuildRow
	gate, clean counting
	counted     bool
}

// newBuildCount is a row of builds at level, none counted yet.
func newBuildCount(level int) *buildCount {
	return &buildCount{row: BuildRow{Level: level, Percentages: map[string]Percentage{}, Held: Held{ByGrade: zeroGrades(), Comparison: zeroGrades()},
		GateReturns: Returns{ByCheck: map[string]int{}}},
		gate: counting{pulls: map[string]bool{}}, clean: counting{pulls: map[string]bool{}}}
}

// zeroGrades is a count of 0 at each grade.
func zeroGrades() map[string]int {
	by := map[string]int{}
	for _, grade := range Severities {
		by[grade] = 0
	}
	return by
}

// tick counts one toward c's total, and toward its count where yes, of the
// build or shadow try named address, or the shadow named by its ticket, on
// day.
func (c *counting) tick(address, day string, yes bool) {
	c.of++
	if yes {
		c.count++
	}
	c.pulls[address] = true
	if day == "" {
		c.undated++
	} else {
		c.from = earliest(day, c.from)
	}
	c.units = append(c.units, oneOf(yes, address, day))
}

// percentage is the counting as a percentage, its span leaving out left.
func (c *counting) percentage(left int) Percentage {
	return percentage(float64(c.count), c.of, len(c.pulls), Span{LeftOut: left, From: c.from, Undated: c.undated})
}

// checkOf is the round 1 check of build b, of its round 1 rows of
// chief-checks.csv, checks: their result where they agree, and none, its check
// unknown, where it has no row or its rows disagree, which is noted.
func checkOf(checks []Check, b *build) (CheckResult, *note) {
	var results []CheckResult
	var lines []int
	for _, c := range checks {
		results = append(results, c.Result)
		lines = append(lines, c.Line)
	}
	slices.Sort(results)
	switch results = slices.Compact(results); len(results) {
	case 0:
		return 0, nil
	case 1:
		return results[0], nil
	}
	return 0, &note{why: noteChecksDisagree, build: b, lines: lines, results: results}
}

// marksKind notes build b where a round 1 row of reads.csv of it, of rows,
// marks it the other way from the records: read_kind fix on new work, first
// on a fix.
func marksKind(rows []readRow, b *build) *note {
	other := readKindFix
	if b.fix {
		other = readKindFirst
	}
	var lines []int
	for _, r := range rows {
		if r.kind == other {
			lines = append(lines, r.line)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return &note{why: noteMarkedOtherWay, build: b, lines: lines}
}

// rowsSaid names a table's rows by their lines: row 2, or rows 2 and 3.
func rowsSaid(lines []int) string {
	if len(lines) == 1 {
		return "row " + strconv.Itoa(lines[0])
	}
	return "rows " + levelsSaid(lines)
}

// summarizeBuilders fills each Builder entry of entries with its summary, from
// the index's views on conn and the tables t, matched to ps and read by rd, ch
// giving its Builders and its batches; and says what the summary says beside
// them, assessing the Builders' core percentages and those of theirs assess
// names. A build counts for its entry where the roster holds it: every build
// merged or closed at its level, one a run of which swapped its model, or at
// no level, left out and named, and an open one left out unnamed. Each row it
// assesses is set against its own past on each percentage it is assessed on,
// split at t's last evaluation, a shadow on the day its first run started.
func summarizeBuilders(ctx context.Context, conn *sql.Conn, project string, entries []Entry, ch *charter.Charter, t *Tables, ps pulls, rd *reading, assess []string) (BuildersReport, error) {
	s := BuildersReport{Assessed: assessedAmong(BuilderCorePercentages, BuilderPercentages, assess), Leaders: []Leader{}}
	byKey := map[string]*Entry{}
	for i := range entries {
		if entries[i].Builder != nil {
			byKey[entries[i].Key] = &entries[i]
		}
	}
	builds, err := buildsOf(ctx, conn, project)
	if err != nil {
		return s, fmt.Errorf("the project's builds: %w", err)
	}
	runs, err := shadowRunsOf(ctx, conn, project)
	if err != nil {
		return s, fmt.Errorf("the project's shadows: %w", err)
	}
	days, err := shadowDaysOf(ctx, conn, project)
	if err != nil {
		return s, fmt.Errorf("the project's shadows' days: %w", err)
	}
	late := lateMisses(rd, ps)
	checks := map[string][]Check{}
	for _, c := range t.Checks {
		if c.Round == firstRound {
			at := ps.key(c.Repo, c.PR)
			checks[at] = append(checks[at], c)
		}
	}
	firstReads := map[string][]readRow{}
	for _, r := range t.readers {
		if r.round == firstRound {
			at := ps.key(r.repo, r.pr)
			firstReads[at] = append(firstReads[at], r)
		}
	}
	type place struct {
		key   string
		fix   bool
		level int
	}
	counts := map[place]*buildCount{}
	for _, b := range sortedBuilds(builds) {
		e := byKey[b.key]
		switch {
		case e == nil || b.state == stateOpen:
			continue
		case b.swapped:
			e.Builder.notes = append(e.Builder.notes, note{why: noteSwappedBuild, build: b})
			continue
		case b.level == 0:
			e.Builder.notes = append(e.Builder.notes, note{why: noteNoLevel, build: b})
			continue
		}
		at := place{b.key, b.fix, b.level}
		c := counts[at]
		if c == nil {
			c = newBuildCount(b.level)
			counts[at] = c
		}
		if n := marksKind(firstReads[b.address], b); n != nil {
			e.Builder.notes = append(e.Builder.notes, *n)
		}
		result, disagree := checkOf(checks[b.address], b)
		if disagree != nil {
			e.Builder.notes = append(e.Builder.notes, *disagree)
		}
		c.add(b, rd, result, late[b.address])
	}
	for at, c := range counts {
		e := byKey[at.key]
		row := c.done(rd.tracedFrom)
		if at.fix {
			delete(row.Percentages, CleanFirstBuilds)
			e.Builder.Fixes = append(e.Builder.Fixes, row)
			continue
		}
		row.Assessments, row.OwnPast = []Assessment{}, []Past{}
		e.Builder.NewWork = append(e.Builder.NewWork, row)
	}
	shadows, notes := shadowsOf(t.Comparisons, ps, builds, runs, ch, func(key string) bool { return byKey[key] != nil })
	s.notes = notes
	for key, list := range shadows {
		for _, sh := range list {
			sh.started = days[ofTicket{sh.ticket, sh.builder}]
		}
		byKey[key].Builder.Shadows = shadowRows(list, rd)
	}
	tries(runs, byKey)
	for _, e := range byKey {
		b := e.Builder
		for _, list := range [][]BuildRow{b.NewWork, b.Fixes} {
			sort.Slice(list, func(i, j int) bool { return list[i].Level < list[j].Level })
		}
		sort.Slice(b.Shadows, func(i, j int) bool { return b.Shadows[i].Level < b.Shadows[j].Level })
		sort.Slice(b.Tries, func(i, j int) bool { return b.Tries[i].Level < b.Tries[j].Level })
		b.LeftOut, b.Named, b.Unknown = placed(b.notes)
		sortStrings(b.LeftOut)
	}
	s.LeftOut, s.Named, _ = placed(s.notes)
	rows := builderRows(entries)
	leaders, err := assessRows(rows, s.Assessed)
	if err != nil {
		return BuildersReport{}, err
	}
	s.Leaders = leaders
	ownPasts(rows, s.Assessed, t.Evaluation)
	return s, nil
}

// assessBuilders picks the leaders of the Builder entries of entries and
// assesses each of their rows, as assessRows does: a row of new work in the
// assigned kind, a row of shadows and a row of shadow tries in the shadow
// kind, and a row of fixes in none.
func assessBuilders(entries []Entry, assessed []string) ([]Leader, error) {
	return assessRows(builderRows(entries), assessed)
}

// builderRows are the rows of the Builder entries of entries the summary
// assesses, in the order of entries.
func builderRows(entries []Entry) []rated {
	var rows []rated
	for i := range entries {
		rows = append(rows, builderRowsOf(&entries[i])...)
	}
	return rows
}

// builderRowsOf are e's rows the summary assesses, none where it is no
// Builder entry: its rows of new work in the assigned kind, and its rows of
// shadows and of shadow tries in the shadow kind, each by level; a row of
// fixes is none of them.
func builderRowsOf(e *Entry) []rated {
	b := e.Builder
	if b == nil {
		return nil
	}
	var rows []rated
	for j := range b.NewWork {
		r := &b.NewWork[j]
		rows = append(rows, rated{e: e, kind: KindAssigned, level: r.Level, percentages: r.Percentages, units: r.units, assessments: &r.Assessments, past: &r.OwnPast})
	}
	for j := range b.Shadows {
		r := &b.Shadows[j]
		rows = append(rows, rated{e: e, kind: KindShadow, level: r.Level, percentages: r.Percentages, units: r.units, assessments: &r.Assessments, past: &r.OwnPast})
	}
	for j := range b.Tries {
		r := &b.Tries[j]
		rows = append(rows, rated{e: e, kind: KindShadow, level: r.Level, percentages: r.Percentages, units: r.units, assessments: &r.Assessments, past: &r.OwnPast})
	}
	return rows
}

// sortedBuilds are builds by their address.
func sortedBuilds(builds map[string]*build) []*build {
	out := slices.Collect(maps.Values(builds))
	slices.SortFunc(out, func(a, b *build) int { return strings.Compare(a.address, b.address) })
	return out
}

// add counts build b, its round 1 check's result given, none for unknown, and
// late its late misses. Gate passed first try, cost, and minutes count every
// build; fix rounds a build written where rounds count, gate returns one
// every failed check of whose runs names its mender, and behaviour lines one
// that holds a count of them; the held findings and clean first builds a
// build every read of whose pull request carries outcomes yes; and
// unfulfilled findings such a build every row of whose round 1 findings
// carries a cause. Each leaves out the rest, and takes the day of each build
// it counts. A clean first build's gate passed at once, or after nothing but
// gate returns on the further test tiers (build.cleanGate). A row of round
// comparison whose outcome is held or none is in none of these, its finding
// apart from the round 1 findings (reading.pairedOnly).
func (c *buildCount) add(b *build, rd *reading, result CheckResult, late int) {
	r := &c.row
	c.counted = true
	r.Builds++
	r.LateMisses.Count += late
	c.gate.tick(b.address, b.day, b.firstTry)
	if b.fixRounds != nil {
		r.FixRounds += *b.fixRounds
		r.FixRoundsOver++
		r.FixRoundsSpan.take(b.day)
	} else {
		r.FixRoundsSpan.LeftOut++
	}
	r.GateReturns.add(b.returns, b.mended, b.day)
	r.CostUSD += b.cost
	r.EquivalentUSD += b.equivalent
	r.CostSpan.take(b.day)
	r.Minutes += b.minutes
	r.MinutesSpan.take(b.day)
	if b.lines == nil {
		r.NoBehaviourLines++
		r.BehaviourSpan.LeftOut++
	} else {
		r.BehaviourLines += *b.lines
		r.BehaviourSpan.take(b.day)
	}
	switch {
	case b.state != stateMerged:
		r.Closed++
	case b.earlier == nil:
		r.Merged++
		r.UnknownHeads++
	case *b.earlier:
		r.Merged++
		r.EarlierHeads++
	default:
		r.Merged++
	}
	if !rd.complete[b.address] {
		r.Held.LeftOut++
		r.Unfulfilled.LeftOut++
		return
	}
	r.Held.take(b.day)
	first := rd.findings[pullRound{b.address, firstRound}]
	highs := 0
	for _, f := range first {
		if f.first.Held && f.against(b.builder) {
			r.Held.ByGrade[f.first.Grade]++
			if slices.Contains(lateGrades, f.first.Grade) {
				highs++
			}
		}
	}
	for _, f := range rd.findings[pullRound{b.address, comparisonRound}] {
		if f.first.Held && f.missedBy[b.builder] {
			r.Held.Comparison[f.first.Grade]++
		}
	}
	if !b.fix {
		if result == 0 {
			r.CheckUnknown++
		}
		c.clean.tick(b.address, b.day, b.cleanGate() && highs == 0 && (result == 0 || result.clean()))
	}
	caused := !slices.ContainsFunc(first, func(f *finding) bool {
		return slices.ContainsFunc(f.rows, func(row Finding) bool { return !row.compared && row.cause == causeNone })
	})
	if !caused {
		r.Unfulfilled.LeftOut++
		return
	}
	r.Unfulfilled.take(b.day)
	for _, f := range first {
		if f.first.Held && f.first.cause == causeUnfulfilled && f.against(b.builder) {
			r.Unfulfilled.Count++
		}
	}
}

// done is the row counted, its late misses counted from tracedFrom, the
// first traced finding's day; clean first builds leave out what the held
// findings do.
func (c *buildCount) done(tracedFrom string) BuildRow {
	r := c.row
	r.Percentages[GateFirstTry] = c.gate.percentage(0)
	r.Percentages[CleanFirstBuilds] = c.clean.percentage(r.Held.LeftOut)
	r.units = units{GateFirstTry: c.gate.units, CleanFirstBuilds: c.clean.units}
	if c.counted {
		r.LateMisses.From = tracedFrom
	}
	return r
}

// lateMisses are the late misses by the address of the pull request each
// falls on: each finding, joined or of round comparison of a settled outcome
// alone, traced to one of the project's pull requests, its cause
// earlier-code, at high or medium-high, with a day, run_only or not, once; a
// row of round comparison whose outcome is held or none is none
// (reading.pairedOnly).
func lateMisses(rd *reading, ps pulls) map[string]int {
	late := map[string]int{}
	for _, one := range rd.order {
		f := one.first
		if f.TracedTo == "" || f.cause != causeEarlierCode || !slices.Contains(lateGrades, f.Grade) || one.day == "" {
			continue
		}
		if traced := ps.traced(f.TracedTo); traced != "" {
			late[traced]++
		}
	}
	return late
}

// shadow is a Builder shadow of comparisons.csv: the rows of one ticket and
// Builder, its level the first row's; its entry's key; its lead, nil where it
// has none; the rows that count, in the file's order; its day, the earliest
// of their days, "" where none has one, which its spans take; and the day its
// first run started, in UTC, "" where the records hold none, which its own
// past and the flag take.
type shadow struct {
	ticket, builder string
	level           int
	key             string
	lead            *build
	rows            []Comparison
	day             string
	started         string
}

// leadBuilder is the Builder of the shadow's lead, "" where it has none.
func (s *shadow) leadBuilder() string {
	if s.lead == nil {
		return ""
	}
	return s.lead.builder
}

// shadowsOf are the shadows of comparisons, by their entry's key, and the
// notes of the rows it leaves out or names. A shadow's entry is the record's
// of the one shadow run of runs its shadow's eight characters begin, else,
// with none given, its Builder's in the charter ch, and its lead the build of
// builds its first row with a pr is matched to (ps). A shadow is left out,
// noted once, where its run is none or several of runs, by the row whose
// shadow column gave the eight characters; and by its first row where it
// gives none and its Builder is none of the charter's, and where listed,
// which tells the roster's Builder entries, lacks its entry. Of a
// shadow kept, a row is noted and left out where it prefers a Builder neither
// its lead's nor its own, nor both; where it has no comparer and prefers any
// but its lead's Builder; and where it has no comparer beside rows of its
// shadow that do; and noted and counted where its batch, with its Builder and
// level, names no batch of ch's, where its comparer is a name Readers lacks,
// and where its provider is not its comparer's model's maker in saasy's list.
func shadowsOf(comparisons []Comparison, ps pulls, builds map[string]*build, runs []shadowRun, ch *charter.Charter, listed func(key string) bool) (map[string][]*shadow, []note) {
	groups := map[ofTicket][]Comparison{}
	var order []ofTicket
	for _, c := range comparisons {
		at := ofTicket{c.Ticket, c.Builder}
		if _, seen := groups[at]; !seen {
			order = append(order, at)
		}
		groups[at] = append(groups[at], c)
	}
	var notes []note
	out := map[string][]*shadow{}
	for _, at := range order {
		rows := groups[at]
		sh := &shadow{ticket: at.ticket, builder: at.builder, level: rows[0].Level}
		given := slices.IndexFunc(rows, func(c Comparison) bool { return c.Shadow != "" })
		if given >= 0 {
			run := rows[given].Shadow
			var of []shadowRun
			for _, r := range runs {
				if len(r.id) >= 8 && r.id[:8] == run {
					of = append(of, r)
				}
			}
			if len(of) != 1 {
				notes = append(notes, note{why: noteNoShadowRun, row: rows[given], runs: len(of)})
				continue
			}
			sh.key = of[0].key
		} else if b, ok := ch.Builders[at.builder]; ok {
			sh.key = b.Key().String()
		} else {
			notes = append(notes, note{why: noteNoBuilder, row: rows[0]})
			continue
		}
		if !listed(sh.key) {
			notes = append(notes, note{why: noteNoEntry, row: rows[0], text: sh.key})
			continue
		}
		for _, c := range rows {
			if c.PR > 0 {
				sh.lead = builds[ps.address(c.Repo, c.PR)]
				break
			}
		}
		compared := slices.ContainsFunc(rows, func(c Comparison) bool { return c.Comparer != "" })
		for _, c := range rows {
			switch p := c.Preferred; {
			case c.Comparer == "" && compared:
				notes = append(notes, note{why: noteNoComparerBeside, row: c})
				continue
			case c.Comparer == "" && p != "" && p != sh.leadBuilder():
				notes = append(notes, note{why: noteLonePreference, row: c})
				continue
			case c.Comparer != "" && p != "" && p != both && p != c.Builder && p != sh.leadBuilder():
				notes = append(notes, note{why: notePreferredNeither, row: c})
				continue
			}
			if !batchHolds(ch, c) {
				notes = append(notes, note{why: noteNoBatch, row: c})
			}
			if c.Comparer != "" {
				if reader, known := Readers[c.Comparer]; !known {
					notes = append(notes, note{why: noteUnknownComparer, row: c})
				} else if maker := makerOf(reader.Harness, reader.Model); c.Provider != maker {
					notes = append(notes, note{why: noteOtherProvider, row: c, text: maker})
				}
			}
			sh.rows = append(sh.rows, c)
			sh.day = earliest(c.Day, sh.day)
		}
		if len(sh.rows) > 0 {
			out[sh.key] = append(out[sh.key], sh)
		}
	}
	return out, notes
}

// batchHolds reports whether comparison c's batch, with its Builder and
// level, names a [[shadow_batch]] of charter ch: one of its Builder, from its
// batch, holding its level.
func batchHolds(ch *charter.Charter, c Comparison) bool {
	return slices.ContainsFunc(ch.ShadowBatches, func(b charter.ShadowBatch) bool {
		return b.Builder == c.Builder && b.From.String() == c.Batch && slices.Contains(b.Levels, c.Level)
	})
}

// compared reports whether a comparer compared the shadow: a row of it names
// one.
func (s *shadow) compared() bool {
	return slices.ContainsFunc(s.rows, func(c Comparison) bool { return c.Comparer != "" })
}

// calls are a shadow's comparers' rows that make a call, a Builder preferred
// or both.
func (s *shadow) calls() []Comparison {
	return slices.DeleteFunc(slices.Clone(s.rows), func(c Comparison) bool { return c.Comparer == "" || c.Preferred == "" })
}

// matched is the shadow's matched or beaten, and counted whether it counts in
// it: the share of its comparers' calls naming its Builder or both, a
// comparer's two orders two calls, where a comparer's row of it makes one; 0
// where it has no comparer and its row prefers its lead's Builder, the real
// build better; and none where a comparer's rows of it make no call yet, or
// where it has neither a comparer nor a preferred, counted in neither
// direction.
func (s *shadow) matched() (share float64, counted bool) {
	if calls := s.calls(); len(calls) > 0 {
		n := 0
		for _, c := range calls {
			if c.Preferred == s.builder || c.Preferred == both {
				n++
			}
		}
		return float64(n) / float64(len(calls)), true
	}
	if !s.compared() && slices.ContainsFunc(s.rows, func(c Comparison) bool { return c.Preferred != "" }) {
		return 0, true
	}
	return 0, false
}

// paired are the shadow's paired findings, each build's held findings at
// each grade, its lead's and its own: of its lead's pull request's findings,
// a row of round comparison of a settled outcome joined to one of another
// round among them, and those of rows whose outcome is held or none apart,
// those a comparer of it, the reader and effort of a comparer's row, found
// (found yes) in a row of round comparison, never of round 1, whose missed_by
// names that build's Builder, each finding once.
func (s *shadow) paired(rd *reading) (lead, own map[string]int) {
	lead, own = zeroGrades(), zeroGrades()
	comparers := map[who]bool{}
	for _, c := range s.rows {
		if c.Comparer != "" {
			comparers[who{c.Comparer, c.Effort}] = true
		}
	}
	for _, f := range slices.Concat(rd.byPull[s.lead.address], rd.pairedOnly[s.lead.address]) {
		if !f.first.Held {
			continue
		}
		names := map[string]bool{}
		for _, row := range f.rows {
			if row.Found && row.compared && comparers[who{row.Reader, row.Effort}] {
				for _, name := range row.MissedBy {
					names[name] = true
				}
			}
		}
		if names[s.lead.builder] {
			lead[f.first.Grade]++
		}
		if names[s.builder] {
			own[f.first.Grade]++
		}
	}
	return lead, own
}

// highToMediumOf is the sum of by's highs, medium-highs, and mediums.
func highToMediumOf(by map[string]int) int {
	n := 0
	for _, grade := range highToMedium {
		n += by[grade]
	}
	return n
}

// shadowRows are shadows' rows by level. A shadow counts in its level's
// shadows, and one a comparer compared in its compared, which leaves out the
// rest. Each comparer's row
// counts in its provider's calls where it prefers a Builder or both, and is
// left out of them where it prefers none yet. A compared shadow with a call
// counts in the split, and one with none is left out of it. Matched or beaten
// counts a shadow with a call, and one with no comparer that prefers its
// lead's Builder, the real build better, and leaves out the rest; the paired
// findings, and the shadow's part of them, count a shadow with a call and a
// lead, and leave out the rest. Each takes the day of each shadow or row it
// counts; the units of matched or beaten and of the shadow's part, a shadow
// each, take the day its first run started.
func shadowRows(shadows []*shadow, rd *reading) []ShadowRow {
	type levelCount struct {
		row                  ShadowRow
		matched              float64
		matchedOf, own, lead int
		tickets              map[string]bool
		matchedSpan          Span
		split                counting
		splitLeft            int
	}
	counts := map[int]*levelCount{}
	for _, sh := range shadows {
		lc := counts[sh.level]
		if lc == nil {
			lc = &levelCount{row: ShadowRow{Level: sh.level, Paired: Paired{Lead: zeroGrades(), Shadow: zeroGrades(), Differences: map[string]int{}}, Calls: map[string]Calls{},
				Assessments: []Assessment{}, OwnPast: []Past{}, units: units{}}, tickets: map[string]bool{}, split: counting{pulls: map[string]bool{}}}
			counts[sh.level] = lc
		}
		r := &lc.row
		r.Shadows++
		preferred := map[string]bool{}
		for _, c := range sh.rows {
			if c.Comparer == "" {
				continue
			}
			by := r.Calls[c.Provider]
			switch c.Preferred {
			case "":
				by.LeftOut++
			case both:
				by.Both++
			case sh.builder:
				by.Shadow++
			default:
				by.Lead++
			}
			if c.Preferred != "" {
				by.take(c.Day)
				preferred[c.Preferred] = true
			}
			r.Calls[c.Provider] = by
		}
		calls := sh.calls()
		if sh.compared() {
			r.Compared++
			r.ComparedSpan.take(sh.day)
			if len(calls) > 0 {
				lc.split.tick(sh.ticket, sh.day, len(preferred) > 1)
			} else {
				lc.splitLeft++
			}
		} else {
			r.ComparedSpan.LeftOut++
		}
		if share, counted := sh.matched(); counted {
			lc.matched += share
			lc.matchedOf++
			lc.tickets[sh.ticket] = true
			lc.matchedSpan.take(sh.day)
			r.units[MatchedOrBeaten] = append(r.units[MatchedOrBeaten], unit{count: share, n: 1, of: sh.ticket, day: sh.started})
		} else {
			lc.matchedSpan.LeftOut++
		}
		if len(calls) == 0 || sh.lead == nil {
			r.Paired.LeftOut++
			continue
		}
		lead, own := sh.paired(rd)
		for _, grade := range Severities {
			r.Paired.Lead[grade] += lead[grade]
			r.Paired.Shadow[grade] += own[grade]
		}
		r.Paired.Tickets++
		r.Paired.Differences[sh.ticket] += highToMediumOf(own) - highToMediumOf(lead)
		r.Paired.take(sh.day)
		lc.own += highToMediumOf(own)
		lc.lead += highToMediumOf(lead)
		r.units[ShadowPart] = append(r.units[ShadowPart], unit{count: float64(highToMediumOf(own)), n: highToMediumOf(own) + highToMediumOf(lead), of: sh.ticket, day: sh.started})
	}
	var out []ShadowRow
	for _, lc := range counts {
		r := lc.row
		r.Percentages = map[string]Percentage{
			ShadowPart:      percentage(float64(lc.own), lc.own+lc.lead, r.Paired.Tickets, r.Paired.Span),
			MatchedOrBeaten: percentage(lc.matched, lc.matchedOf, len(lc.tickets), lc.matchedSpan),
		}
		r.Split = lc.split.percentage(lc.splitLeft)
		out = append(out, r)
	}
	return out
}

// tries fills each Builder entry of byKey with its shadow tries' rows, from
// runs: each try that counts, at its record's level, each with its span, its
// gate passes' units the tries on their starts' UTC days; and
// notes each left out, for its reason to be no result, its swapped model, or
// its skew, in that order, and each counted whose skew cannot be told. A try
// left out only for its want of a finish is not named. Every run of a shadow
// counts its gate returns on its result try's row, an earlier try's among
// them, so a shadow with no counted result counts none of its runs' returns.
func tries(runs []shadowRun, byKey map[string]*Entry) {
	type place struct {
		key   string
		level int
	}
	counts := map[place]*TriesRow{}
	passes := map[place]*counting{}
	for i := range runs {
		s := &runs[i]
		e := byKey[s.key]
		if e == nil {
			continue
		}
		why := noted(0)
		switch {
		case s.left != 0:
			why = noteNoResult
		case s.swapped:
			why = noteSwappedTry
		case s.skew == skewSkewed:
			why = noteSkewedTry
		case !s.finished:
			continue
		}
		if why != 0 {
			e.Builder.notes = append(e.Builder.notes, note{why: why, try: s})
			continue
		}
		if s.skew == skewUnknown {
			e.Builder.notes = append(e.Builder.notes, note{why: noteUnknownSkew, try: s})
		}
		at := place{s.key, s.level}
		r := counts[at]
		if r == nil {
			r = &TriesRow{Level: s.level, GateReturns: Returns{ByCheck: map[string]int{}}}
			counts[at], passes[at] = r, &counting{pulls: map[string]bool{}}
		}
		r.Results++
		passes[at].tick(s.id, s.day, s.passed)
		r.GateReturns.add(s.returns, s.mended, s.day)
		r.CostUSD += s.cost
		r.EquivalentUSD += s.equivalent
		r.CostSpan.take(s.day)
		r.Minutes += s.minutes
		r.MinutesSpan.take(s.day)
		if s.lines == nil {
			r.NoBehaviourLines++
			r.BehaviourSpan.LeftOut++
		} else {
			r.BehaviourLines += *s.lines
			r.BehaviourSpan.take(s.day)
		}
	}
	for at, r := range counts {
		r.Percentages = map[string]Percentage{ShadowGatePasses: passes[at].percentage(0)}
		r.units = units{ShadowGatePasses: passes[at].units}
		e := byKey[at.key]
		e.Builder.Tries = append(e.Builder.Tries, *r)
	}
}
