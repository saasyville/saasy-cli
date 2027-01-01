package ticket

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"modernc.org/sqlite" // pure-Go SQLite driver; no C toolchain inside the sandbox

	"github.com/saasyville/saasy-cli/internal/config"
)

// Index is the SQLite index over every project's records. It is rebuildable
// from the files at any time and holds nothing the files do not.
type Index struct {
	db *sql.DB
	// forgot are the projects whose rows a write could not put back since
	// their last rebuild (Forget), by name, which Head reports as indexed at
	// no commit.
	forgot sync.Map
}

// IndexVersion is the index's own version, kept in the file as SQLite's
// user_version: a binary that finds another, or none, drops every table and
// view, so that each project is rebuilt from its records at its next read
// whether or not its records commit moved. Raise it with any change to
// indexSchema, a view's among them: version 6 is the views changed again,
// over an index an earlier build of them may have made at version 5; version
// 7 the views that read a run's result by the retry table; version 8 the
// same views with their column of it named no_result, a refused login or
// account no result too; version 9 each run's written version beside its
// record and the pull requests' fix rounds over it; version 10 the views'
// costs summed apart, money and the API-rate equivalents for equivalentKinds:
// subscription and the removed plan kinds claude and chatgpt. A record that
// names no account is counted as money. Version 11 is the shadows' view of a
// shadow continued as a real run is: each Builder's shadow of a ticket its
// own, its last try's end its result, a gate judged again and a write that
// started nothing no try of their own, a gate judged again standing for the
// try it judges, and a waiting shadow finished only once its real pull
// request has settled. Version 12 is that view's every value read from the
// end it chooses, the runs a gate judged again passed over no try, and its
// result the marked Builder's alone, each row read by its project too.
// Version 13 is both views' gate returns, each run's mark by the retry table
// (gate_return) with its failed checks' names, whether every failed check
// names who mends it, and a pull request's returns before its gate first
// passed, a write in place of a claim no try of it. Version 14 is each
// ticket's lane, which a row that an older saasy wrote does not say. Version
// 15 is both views' minutes with a run's waits for a CI lane left out.
const IndexVersion = 15

// What the retry table says of a run whose end is not the work's, so that it
// is no result and no first try (run.NoResult): NoResultAgain, one it sends
// again, and NoResultAccount, one the vendor ended on a refused login or
// account, which its account row makes wait with the account held.
const (
	NoResultAgain   = "again"
	NoResultAccount = "account"
)

// noResult is the retry table's word on whether a run's end is not the
// work's (run.NoResult), "" where it is, planted by main: ticket imports no
// run, which imports it. The views read it through their SQL function
// no_result, registered on every connection the driver opens, and the export
// beside them, so the scores are the daemon's own verdict and no copy of its
// rules.
var noResult func(*RunRecord) string

// SetNoResult is called once from main wiring, and by a test that reads the
// views or the export.
func SetNoResult(fn func(*RunRecord) string) { noResult = fn }

// judgedNoResult is the planted table's word on r, refused where none is
// planted: the scores would otherwise count a run whose end is not the work's
// as a result.
func judgedNoResult(r *RunRecord) (string, error) {
	if noResult == nil {
		return "", errors.New("this saasy has no retry table planted (ticket.SetNoResult, which main wires to run.NoResult), so the index's views and the export cannot tell a run's result")
	}
	return noResult(r), nil
}

// gateReturn is the retry table's mark of a gate return (run.GateReturn): the
// names of the failed checks of a run it judges again from the branch, nil
// for any other run. The views read it through their SQL function
// gate_return, and the export beside them.
var gateReturn func(*RunRecord) []string

// SetGateReturn is called once from main wiring, beside SetNoResult, and by a
// test that reads the views or the export.
func SetGateReturn(fn func(*RunRecord) []string) { gateReturn = fn }

// judgedGateReturn is the planted mark on r, refused where none is planted:
// the scores would otherwise count a returned run as none.
func judgedGateReturn(r *RunRecord) ([]string, error) {
	if gateReturn == nil {
		return nil, errors.New("this saasy has no mark of the retry table's gate returns planted (ticket.SetGateReturn, which main wires to run.GateReturn), so the index's views and the export cannot tell a run judged again from its branch")
	}
	return gateReturn(r), nil
}

// recordArg is the run record whose JSON a view's function named fn is given.
func recordArg(fn string, arg driver.Value) (*RunRecord, error) {
	var raw []byte
	switch v := arg.(type) {
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		return nil, fmt.Errorf("%s reads a run record's JSON, not %T", fn, arg)
	}
	var r RunRecord
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("%s: a run record's JSON: %w", fn, err)
	}
	return &r, nil
}

// The views' no_result(json): what the retry table says of the run whose
// record's JSON it is given where its end is not the work's (NoResultAgain,
// NoResultAccount), else "". Their gate_return(json): the JSON list of its
// failed checks' names where the table marks it a gate return, else NULL. An
// index file another program opens has no such functions, and its views
// cannot be read there.
func init() {
	sqlite.MustRegisterScalarFunction("no_result", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		r, err := recordArg("no_result", args[0])
		if err != nil {
			return nil, err
		}
		return judgedNoResult(r)
	})
	sqlite.MustRegisterScalarFunction("gate_return", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		r, err := recordArg("gate_return", args[0])
		if err != nil {
			return nil, err
		}
		checks, err := judgedGateReturn(r)
		if err != nil || len(checks) == 0 {
			return nil, err
		}
		raw, err := json.Marshal(checks)
		return string(raw), err
	})
	sqlite.MustRegisterScalarFunction("run_minutes", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		r, err := recordArg("run_minutes", args[0])
		if err != nil {
			return nil, err
		}
		if minutes, ended := r.Minutes(); ended {
			return minutes, nil
		}
		return nil, nil
	})
	// The views' plan_kind(kind): 1 where an account of the kind spends the
	// person's plan, its runs' cost an API-rate equivalent (equivalentKinds),
	// 0 for any other kind and for none.
	sqlite.MustRegisterScalarFunction("plan_kind", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		kind, _ := args[0].(string)
		if slices.Contains(equivalentKinds, kind) {
			return int64(1), nil
		}
		return int64(0), nil
	})
}

// indexSchema is the index's tables. A ticket is keyed by its project and
// its ID. A run's row is its ID, its project, its record's JSON, which saasy
// writes alone, and the version its file was written at (RunRecord.WrittenAt),
// which the JSON, read at SchemaVersion, no longer says; its other columns
// SQLite generates from the JSON, so none can disagree with its record, each
// role's part left in the JSON. The start and the end are generated in one
// form of a fixed width, UTC to the millisecond, so that their text orders as
// time does: the record's own, Go's RFC 3339 with its fraction trimmed, sorts
// "…00Z" after "…00.1Z" (version 3). A run's level, its entry's tier, and its
// tags, the list as its JSON text for json_each to read, are its record's
// (version 4).
//
// The views are the scores, over the runs' JSON alone, made with the tables
// and dropped with them (version 5): pull_requests, one row per pull request
// of a Builder's real runs, and shadows, one per shadow run. The tally reads
// their rows and sums them up in Go beside the studio's rows, which it reads
// for its own run alone: nothing of them is in the index's file.
//
// A pull request's runs are the real runs of its ticket that name it, and
// those before them that name none, a first run whose gate failed before the
// pull request was opened among them. A gate judged again (a run that
// continues another, holding its verified commit, with no session: the marks
// of RunRecord.IsGateAgain, never its round, which a first run's gate-again
// names too) is no run in its count, and its verdict, the last one judged, is
// the run's it continues. Its entry, level, and tier are its first run's, its
// fix rounds its highest round less its lowest where every run of it was
// written at RoundsVersion or later and none where any was written before,
// whose rounds count otherwise, its first try the verdict of its first try:
// a run whose end the retry table says is the work's (no_result: the vendor's
// failure or the machine's, and a refused login or account, is no try), and
// never a write in place of a claim that started no session (wroteSQL),
// none where it has no try, and its state merged where a run
// names the merge, closed where its last run failed at the review (the poll's
// close), else open. Its behaviour lines are the merged run's, else its last
// run's, earlier_head marking a merged head that is not the commit the merged
// run's gate verified, unknown where either is absent or nothing merged. Its
// cost and minutes are every run's sums, a run's waits for a CI lane no part
// of its minutes (run_minutes, as in the shadows' view), the cost apart by what it is:
// cost_usd money, a record that names no account among it, and
// cost_equivalent_usd the API-rate equivalent of the runs on a person's plan,
// a subscription account's or one of the plan kinds since removed
// (RunRecord.CostEquivalent, plan_kind), each NULL where no run has one.
// Its gate returns are its runs the retry table marks so (gate_return), a
// gate judged again among them, which counts once, for the run it continues:
// gate_returns counts them, and returned_checks is each one's failed checks'
// names, a JSON list of lists; mends_named says whether every failed check of
// every run of it names who mends it. returned_first decides whether every try
// before its gate first passed was a gate return, its tries taken as its first
// try takes them, a gate judged again's mark going with its verdict to the run
// it continues: where every one was, it is their failed checks' names, one
// list a try, empty where the first try passed; it is NULL where the gate
// never passed, or a try before the pass is no gate return. Which of those
// checks a clean first build excuses is the tally's to judge.
//
// A shadow's skew compares its ticket_version, and its Inputs' digest at its
// start and at its end, with its real run's ticket_version and inputs_digest:
// skewed where any pair differs, unknown where one of them is absent (a
// record from before version 5, a file that could not be read, a shadow still
// going), else no; skewed_by names the pairs that differ. Its studio commits
// are description. A ticket's shadow is its records by one Builder, in its
// project, each Builder's its own history, a mark moved after a shadow ran
// starting the new Builder's: every row is read by its project, its ticket,
// and its Builder together, and marked says it is the Builder the ticket's
// shadows are graded by (GradedShadows), whose rows alone give a result;
// another's stay for the record. Its result is its last try's end: result marks its
// newest try where that try is one, and no try where it is not; no_result says
// why a try's end is no result where the retry table says it is not the
// work's (one it sends again, one the vendor ended on a refused login or
// account), "" elsewhere, so that no earlier try outranks a later end; is_try
// says whether a row is a try. A shadow's gate judged again (the marks of
// RunRecord.IsGateAgain), going or ended, its writes in place of a run that
// started nothing (held), and every run between the try a gate judged again
// judges and that gate (the runs it passed over to take up the try's commit),
// are no try of their own: the newest gate judged again of a try stands for
// it, its status, its end's time, its verdict (gate_passed), its behaviour
// lines, and no_result, each that end's own, none kept from an earlier gate or
// try, as the pull requests' view gives a gate judged again's verdict. A try is finished
// once its end is done, or failed or blocked where its ticket's real pull
// request has settled (RealPullSettled, settledSQL) and no run of its shadow
// is going: before then a failed or blocked shadow waits to be continued.
// tries counts every try of the shadow, and tries_cost_usd,
// tries_equivalent_usd, and tries_minutes every run of it, under that one
// verdict, its money and its plans' equivalents apart, and cost_equivalent
// says whether its own cost_usd is an equivalent; tries_gate_returns,
// tries_returned_checks, and tries_mends_named are the pull requests' three
// over every run of it.
// settledSQL is RealPullSettled in the shadows' view, over s.project and
// s.ticket: the ticket done, or any real run's record naming its merge or
// failed at the review by the poll's write of a close.
const settledSQL = `
    coalesce((SELECT x.status = 'done' FROM tickets x WHERE x.project = s.project AND x.id = s.ticket), 0)
    OR EXISTS (SELECT 1 FROM runs r WHERE r.project = s.project AND r.ticket = s.ticket AND r.attempt != 'shadow'
      AND (json_extract(r.json, '$.builder.merged_commit') IS NOT NULL OR r.status = 'failed' AND json_extract(r.json, '$.failure.stage') = '` + StageReview + `'))`

// mendsNamedSQL is, in the views, 1 where every failed check of the gate list
// of the record in table's json names who mends it, a record from before the
// gate named them holding none, and 0 where one does not.
func mendsNamedSQL(table string) string {
	return `(SELECT count(*) = 0 FROM json_each(` + table + `.json, '$.builder.gate') AS g
      WHERE NOT json_extract(g.value, '$.passed') AND coalesce(json_extract(g.value, '$.mend'), '') = '')`
}

// wroteSQL is, in the pull requests' view over runs, 1 where a real run's
// record is a write in place of its claim, which started no session: no
// session's marks and no verified commit, and blocked, as the write at the
// runs of a round and the hold for the Chief's approval are, or naming the run
// it continues, or the commit it would have continued from as the write at the
// runs of a round does, and a pull request that settled, before the write or by
// a merge or the poll's close of it after. Package run tells the same writes by
// the same marks (internal/run/round.go's waited, limited, and settledAt).
const wroteSQL = `json_extract(json, '$.session_end') IS NULL AND json_extract(json, '$.session_id') IS NULL
      AND json_extract(json, '$.builder.verified_commit') IS NULL
      AND (status = 'blocked' OR coalesce(json_extract(json, '$.builder.continues'), json_extract(json, '$.builder.continued_commit')) IS NOT NULL AND json_extract(json, '$.builder.pr_url') IS NOT NULL
        AND coalesce(json_extract(json, '$.failure.stage'), '` + StageReview + `') = '` + StageReview + `')`

var indexSchema = `
CREATE TABLE tickets (
  id TEXT NOT NULL, project TEXT NOT NULL, "to" TEXT NOT NULL, type TEXT NOT NULL,
  status TEXT NOT NULL, priority INTEGER NOT NULL, urgent INTEGER NOT NULL, title TEXT NOT NULL,
  body TEXT NOT NULL, version INTEGER NOT NULL, updated_at TEXT NOT NULL,
  conflict INTEGER NOT NULL DEFAULT 0, json TEXT NOT NULL,
  PRIMARY KEY (project, id)
);
CREATE INDEX tickets_project_status ON tickets(project, status);
CREATE TABLE runs (
  run_id TEXT PRIMARY KEY, project TEXT NOT NULL, json TEXT NOT NULL, written INTEGER NOT NULL,
  ticket TEXT GENERATED ALWAYS AS (json_extract(json, '$.ticket')) VIRTUAL,
  role TEXT GENERATED ALWAYS AS (json_extract(json, '$.entry.role')) VIRTUAL,
  kind TEXT GENERATED ALWAYS AS (json_extract(json, '$.entry.kind')) VIRTUAL,
  harness TEXT GENERATED ALWAYS AS (json_extract(json, '$.entry.harness')) VIRTUAL,
  model TEXT GENERATED ALWAYS AS (json_extract(json, '$.entry.model')) VIRTUAL,
  effort TEXT GENERATED ALWAYS AS (json_extract(json, '$.entry.effort')) VIRTUAL,
  attempt TEXT GENERATED ALWAYS AS (json_extract(json, '$.attempt')) VIRTUAL,
  status TEXT GENERATED ALWAYS AS (json_extract(json, '$.status')) VIRTUAL,
  cost_usd REAL GENERATED ALWAYS AS (json_extract(json, '$.cost_usd')) VIRTUAL,
  started_at TEXT GENERATED ALWAYS AS (strftime('%Y-%m-%dT%H:%M:%fZ', json_extract(json, '$.started_at'))) VIRTUAL,
  ended_at TEXT GENERATED ALWAYS AS (strftime('%Y-%m-%dT%H:%M:%fZ', json_extract(json, '$.ended_at'))) VIRTUAL,
  account TEXT GENERATED ALWAYS AS (json_extract(json, '$.account.name')) VIRTUAL,
  server TEXT GENERATED ALWAYS AS (json_extract(json, '$.server')) VIRTUAL,
  machine TEXT GENERATED ALWAYS AS (json_extract(json, '$.machine')) VIRTUAL,
  pr INTEGER GENERATED ALWAYS AS (CASE WHEN instr(json_extract(json, '$.builder.pr_url'), '/pull/') > 0
    THEN CAST(substr(json_extract(json, '$.builder.pr_url'), instr(json_extract(json, '$.builder.pr_url'), '/pull/') + 6) AS INTEGER) END) VIRTUAL,
  level INTEGER GENERATED ALWAYS AS (json_extract(json, '$.level')) VIRTUAL,
  tier INTEGER GENERATED ALWAYS AS (json_extract(json, '$.tier')) VIRTUAL,
  tags TEXT GENERATED ALWAYS AS (json_extract(json, '$.tags')) VIRTUAL
);
CREATE TABLE invalid (project TEXT NOT NULL, path TEXT NOT NULL, error TEXT NOT NULL);
CREATE TABLE meta (project TEXT PRIMARY KEY, head TEXT NOT NULL);
CREATE VIEW pull_requests AS
WITH r AS (
  SELECT run_id, project, ticket, role, kind, harness, model, effort, status, cost_usd, started_at, ended_at, level, tier, written,
    json_extract(json, '$.builder.pr_url') AS url,
    json_extract(json, '$.builder.pr_level') AS pr_level,
    json_extract(json, '$.builder.round') AS round,
    json_extract(json, '$.builder.behaviour_lines') AS behaviour_lines,
    json_extract(json, '$.builder.merged_commit') AS merged_commit,
    json_extract(json, '$.builder.merged_head') AS merged_head,
    json_extract(json, '$.builder.verified_commit') AS verified_commit,
    json_extract(json, '$.failure.stage') AS failed_stage,
    coalesce(json_extract(json, '$.swapped'), 0) AS swapped,
    plan_kind(json_extract(json, '$.account.kind')) AS equivalent, run_minutes(json) AS spent,
    json_extract(json, '$.builder.continues') AS continues,
    json_extract(json, '$.builder.continues') IS NOT NULL AND json_extract(json, '$.builder.verified_commit') IS NOT NULL
      AND json_extract(json, '$.session_end') IS NULL AND json_extract(json, '$.session_id') IS NULL AS again,
    no_result(json) != '' AS no_result,
    (` + wroteSQL + `) AS wrote,
    gate_return(json) AS returned, ` + mendsNamedSQL("runs") + ` AS mends_named,
    (SELECT CASE WHEN count(*) > 0 THEN min(json_extract(g.value, '$.passed')) END FROM json_each(runs.json, '$.builder.gate') AS g) AS gate_passed
  FROM runs WHERE role = 'builder' AND attempt != 'shadow'
),
v AS (
  SELECT r.*, CASE WHEN NOT again THEN (SELECT g.run_id FROM r g WHERE g.again AND g.project = r.project
    AND g.continues = r.run_id AND g.gate_passed IS NOT NULL ORDER BY g.started_at DESC, g.run_id DESC LIMIT 1) END AS judged_by
  FROM r
),
w AS (
  SELECT v.*, CASE WHEN j.run_id IS NULL THEN v.gate_passed ELSE j.gate_passed END AS verdict,
    CASE WHEN j.run_id IS NULL THEN v.returned ELSE j.returned END AS judged
  FROM v LEFT JOIN r j ON j.project = v.project AND j.run_id = v.judged_by
),
a AS (
  SELECT w.*, (again OR no_result OR wrote) AS notry, coalesce(w.url, (SELECT x.url FROM r x WHERE x.project = w.project AND x.ticket = w.ticket AND x.url IS NOT NULL
    AND x.started_at >= w.started_at ORDER BY x.started_at, x.run_id LIMIT 1)) AS pull
  FROM w
),
n AS (
  SELECT a.*, row_number() OVER (PARTITION BY project, pull ORDER BY again, started_at, run_id) AS nth,
    row_number() OVER (PARTITION BY project, pull ORDER BY notry, started_at, run_id) AS try,
    row_number() OVER (PARTITION BY project, pull ORDER BY started_at DESC, run_id DESC) AS back
  FROM a WHERE pull IS NOT NULL
),
m AS (
  SELECT n.*, min(CASE WHEN NOT notry AND verdict THEN try END) OVER (PARTITION BY project, pull) AS passed_at
  FROM n
)
SELECT project, pull AS pr_url,
  CASE WHEN instr(pull, '/pull/') > 0 THEN CAST(substr(pull, instr(pull, '/pull/') + 6) AS INTEGER) END AS pr,
  max(CASE WHEN nth = 1 THEN ticket END) AS ticket,
  max(CASE WHEN nth = 1 THEN role END) AS role, max(CASE WHEN nth = 1 THEN kind END) AS kind,
  max(CASE WHEN nth = 1 THEN harness END) AS harness, max(CASE WHEN nth = 1 THEN model END) AS model,
  max(CASE WHEN nth = 1 THEN effort END) AS effort,
  max(CASE WHEN nth = 1 THEN level END) AS level, max(CASE WHEN nth = 1 THEN tier END) AS tier, max(pr_level) AS pr_level,
  sum(NOT again) AS runs,
  CASE WHEN min(written) >= ` + fmt.Sprint(RoundsVersion) + ` THEN coalesce(max(round) - min(round), 0) END AS fix_rounds,
  max(CASE WHEN try = 1 AND NOT notry THEN coalesce(verdict, 0) END) AS first_try,
  CASE WHEN max(merged_commit IS NOT NULL) THEN 'merged'
    WHEN max(CASE WHEN back = 1 THEN status = 'failed' AND coalesce(failed_stage, '') = '` + StageReview + `' END) THEN 'closed'
    ELSE 'open' END AS state,
  coalesce(max(CASE WHEN merged_commit IS NOT NULL THEN behaviour_lines END), max(CASE WHEN back = 1 THEN behaviour_lines END)) AS behaviour_lines,
  max(CASE WHEN merged_commit IS NOT NULL AND merged_head IS NOT NULL AND verified_commit IS NOT NULL THEN merged_head != verified_commit END) AS earlier_head,
  sum(CASE WHEN NOT equivalent THEN cost_usd END) AS cost_usd,
  sum(CASE WHEN equivalent THEN cost_usd END) AS cost_equivalent_usd,
  round(coalesce(sum(spent), 0), 2) AS minutes,
  max(swapped) AS swapped, min(started_at) AS started_at, max(ended_at) AS ended_at,
  sum(returned IS NOT NULL) AS gate_returns,
  json_group_array(json(returned)) FILTER (WHERE returned IS NOT NULL) AS returned_checks,
  min(mends_named) AS mends_named,
  CASE WHEN max(passed_at) IS NOT NULL AND NOT coalesce(max(NOT notry AND try < passed_at AND judged IS NULL), 0)
    THEN json_group_array(json(judged)) FILTER (WHERE NOT notry AND try < passed_at) END AS returned_first
FROM m GROUP BY project, pull;
CREATE VIEW shadows AS
WITH r0 AS (
  SELECT run_id, project, ticket, role, kind, harness, model, effort, status, cost_usd, started_at, ended_at, level, tier, json,
    json_extract(json, '$.builder.name') AS builder,
    json_extract(json, '$.builder.continues') AS continues,
    (json_extract(json, '$.session_end') IS NULL AND json_extract(json, '$.session_id') IS NULL
      AND json_extract(json, '$.builder.continues') IS NOT NULL) AS gate,
    (json_extract(json, '$.session_end') IS NULL AND json_extract(json, '$.session_id') IS NULL
      AND (json_extract(json, '$.builder.held') IS NOT NULL
        OR (status = 'blocked' AND json_extract(json, '$.builder.verified_commit') IS NULL))) AS held
  FROM runs WHERE attempt = 'shadow'
),
s AS (
  SELECT run_id, project, ticket, role, kind, harness, model, effort, status, cost_usd, started_at, ended_at, level, tier, builder, continues, gate,
    (gate OR held OR EXISTS (SELECT 1 FROM r0 a JOIN r0 j ON j.project = a.project AND j.run_id = a.continues
      WHERE a.gate AND a.project = r0.project AND a.ticket = r0.ticket AND a.builder = r0.builder
        AND (j.started_at, j.run_id) < (r0.started_at, r0.run_id) AND (r0.started_at, r0.run_id) < (a.started_at, a.run_id))) AS notry,
    json_extract(json, '$.builder.shadow_of') AS real_run,
    json_extract(json, '$.ticket_version') AS ticket_version,
    json_extract(json, '$.studio_commit') AS studio_commit,
    json_extract(json, '$.builder.studio_commit_end') AS studio_commit_end,
    json_extract(json, '$.inputs_digest') AS inputs_digest,
    json_extract(json, '$.builder.inputs_digest_end') AS inputs_digest_end,
    json_extract(json, '$.builder.behaviour_lines') AS behaviour_lines,
    coalesce(json_extract(json, '$.swapped'), 0) AS swapped,
    (SELECT CASE WHEN count(*) > 0 THEN min(json_extract(g.value, '$.passed')) END FROM json_each(r0.json, '$.builder.gate') AS g) AS gate_passed,
    no_result(json) AS no_result,
    gate_return(json) AS returned, ` + mendsNamedSQL("r0") + ` AS mends_named,
    plan_kind(json_extract(json, '$.account.kind')) AS equivalent, run_minutes(json) AS spent
  FROM r0
),
k AS (
  SELECT DISTINCT s.project, s.ticket,` + settledSQL + ` AS settled,
    coalesce((SELECT json_extract(x.json, '$.shadow') FROM tickets x WHERE x.project = s.project AND x.id = s.ticket), '') AS mark,
    (SELECT b.builder FROM s b WHERE b.project = s.project AND b.ticket = s.ticket ORDER BY b.started_at DESC, b.run_id DESC LIMIT 1) AS newest
  FROM s
),
g AS (
  SELECT s.*, k.settled, coalesce(s.builder = CASE WHEN k.mark != '' THEN k.mark ELSE k.newest END, 0) AS marked,
    CASE WHEN NOT s.notry THEN (SELECT a.run_id FROM s a WHERE a.gate AND a.project = s.project AND a.ticket = s.ticket AND a.builder = s.builder
      AND a.continues = s.run_id ORDER BY a.started_at DESC, a.run_id DESC LIMIT 1) END AS judged_by
  FROM s JOIN k ON k.project = s.project AND k.ticket = s.ticket
),
e AS (
  SELECT g.run_id, g.project, g.ticket, g.role, g.kind, g.harness, g.model, g.effort, g.level, g.tier, g.builder, g.real_run, g.notry, g.marked, g.settled,
    g.status, g.cost_usd, g.equivalent, g.spent, g.swapped, g.started_at, g.ticket_version, g.studio_commit, g.studio_commit_end, g.inputs_digest, g.inputs_digest_end,
    g.returned, g.mends_named,
    CASE WHEN j.run_id IS NOT NULL THEN j.status ELSE g.status END AS ended,
    CASE WHEN j.run_id IS NOT NULL THEN j.ended_at ELSE g.ended_at END AS end_at,
    CASE WHEN j.run_id IS NOT NULL THEN j.gate_passed ELSE g.gate_passed END AS verdict,
    CASE WHEN j.run_id IS NOT NULL THEN j.behaviour_lines ELSE g.behaviour_lines END AS lines,
    CASE WHEN j.run_id IS NOT NULL THEN j.no_result ELSE g.no_result END AS no_result
  FROM g LEFT JOIN s j ON j.project = g.project AND j.run_id = g.judged_by
),
t AS (
  SELECT e.*, (marked AND no_result = '' AND NOT notry AND row_number() OVER (PARTITION BY project, ticket, builder ORDER BY notry, started_at DESC, run_id DESC) = 1) AS result,
    sum(NOT notry) OVER (PARTITION BY project, ticket, builder) AS tries,
    max(status = 'in_progress') OVER (PARTITION BY project, ticket, builder) AS going,
    sum(CASE WHEN NOT equivalent THEN cost_usd END) OVER (PARTITION BY project, ticket, builder) AS tries_cost,
    sum(CASE WHEN equivalent THEN cost_usd END) OVER (PARTITION BY project, ticket, builder) AS tries_equivalent,
    sum(spent) OVER (PARTITION BY project, ticket, builder) AS tries_spent,
    sum(returned IS NOT NULL) OVER (PARTITION BY project, ticket, builder) AS tries_returns,
    json_group_array(json(returned)) FILTER (WHERE returned IS NOT NULL) OVER (PARTITION BY project, ticket, builder) AS tries_returned,
    min(mends_named) OVER (PARTITION BY project, ticket, builder) AS tries_mended
  FROM e
),
d AS (
  SELECT t.*,
    t.ticket_version IS NOT NULL AND r.tv IS NOT NULL AND t.ticket_version != r.tv AS by_ticket,
    t.inputs_digest IS NOT NULL AND r.digest IS NOT NULL AND t.inputs_digest != r.digest AS by_start,
    t.inputs_digest_end IS NOT NULL AND r.digest IS NOT NULL AND t.inputs_digest_end != r.digest AS by_end,
    t.ticket_version IS NULL OR r.tv IS NULL OR t.inputs_digest IS NULL OR t.inputs_digest_end IS NULL OR r.digest IS NULL AS absent
  FROM t LEFT JOIN (SELECT run_id, project, json_extract(json, '$.ticket_version') AS tv, json_extract(json, '$.inputs_digest') AS digest FROM runs) r
    ON r.project = t.project AND r.run_id = t.real_run
)
SELECT project, run_id, ticket, role, kind, harness, model, effort, level, tier, real_run, ended AS status, verdict AS gate_passed,
  (ended = 'done' OR ended IN ('failed', 'blocked') AND settled AND NOT going) AS finished, no_result, result, NOT notry AS is_try, marked, tries, cost_usd, equivalent AS cost_equivalent, round(coalesce(spent, 0), 2) AS minutes,
  coalesce(tries_cost, 0) AS tries_cost_usd, coalesce(tries_equivalent, 0) AS tries_equivalent_usd, round(coalesce(tries_spent, 0), 2) AS tries_minutes,
  tries_returns AS tries_gate_returns, tries_returned AS tries_returned_checks, tries_mended AS tries_mends_named,
  lines AS behaviour_lines, swapped, started_at, end_at AS ended_at, studio_commit, studio_commit_end,
  CASE WHEN by_ticket OR by_start OR by_end THEN 'skewed' WHEN absent THEN 'unknown' ELSE 'no' END AS skew,
  trim(CASE WHEN by_ticket THEN 'ticket_version ' ELSE '' END || CASE WHEN by_start THEN 'inputs_digest ' ELSE '' END ||
    CASE WHEN by_end THEN 'inputs_digest_end' ELSE '' END) AS skewed_by
FROM d;
`

// OpenIndex opens or creates the index file, dropping every table of an
// index of another version than IndexVersion, or of none, and making its
// tables anew.
func OpenIndex(path string) (*Index, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("opening index %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("configuring index: %w", err)
	}
	if err := upgrade(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("creating index tables: %w", err)
	}
	return &Index{db: db}, nil
}

// upgrade makes the index IndexVersion's, in one transaction that holds the
// file's write lock from its start, so that two saasy processes opening an
// old index make it anew once: an index of that version is left as it is,
// any other emptied of every view and table and made anew.
func upgrade(db *sql.DB) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(ctx, "ROLLBACK")
		}
	}()
	var version int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version == IndexVersion {
		return err
	}
	// The views first, each over the tables after it.
	rows, err := conn.QueryContext(ctx, "SELECT type, name FROM sqlite_master WHERE type IN ('view', 'table') AND name NOT LIKE 'sqlite_%' ORDER BY type = 'table', name")
	if err != nil {
		return err
	}
	var drops []string
	for rows.Next() {
		var typ, name string
		if err := rows.Scan(&typ, &name); err != nil {
			rows.Close()
			return err
		}
		drops = append(drops, "DROP "+strings.ToUpper(typ)+` "`+strings.ReplaceAll(name, `"`, `""`)+`"`)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, drop := range drops {
		if _, err := conn.ExecContext(ctx, drop); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, indexSchema); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", IndexVersion)); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, "COMMIT")
	committed = err == nil
	return err
}

// Close releases the database.
func (ix *Index) Close() error { return ix.db.Close() }

// Conn is the index's one connection, for a reader that runs its own queries
// over the index's tables and views for one command (the tally, which reads
// rows and makes nothing): the caller closes it, and no other call of the
// index runs until it does.
func (ix *Index) Conn(ctx context.Context) (*sql.Conn, error) { return ix.db.Conn(ctx) }

// Head returns the records HEAD the project was last indexed at: "" where
// it never was, or where a write could not put its row back since (Forget).
func (ix *Index) Head(project string) (string, error) {
	if _, forgot := ix.forgot.Load(project); forgot {
		return "", nil
	}
	var head string
	err := ix.db.QueryRow("SELECT head FROM meta WHERE project = ?", project).Scan(&head)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return head, err
}

// Rebuild replaces the project's rows with the store's current contents.
func (ix *Index) Rebuild(project, head string, s Store) (invalid []Invalid, err error) {
	tickets, runs, invalid, err := s.Scan()
	if err != nil {
		return nil, err
	}
	conflicts := map[string]bool{}
	for _, id := range s.ConflictIDs() {
		conflicts[id] = true
	}
	tx, err := ix.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for _, table := range []string{"tickets", "runs", "invalid"} {
		if _, err := tx.Exec("DELETE FROM "+table+" WHERE project = ?", project); err != nil {
			return nil, err
		}
	}
	for _, t := range tickets {
		if t.Project != project {
			invalid = append(invalid, Invalid{Path: s.TicketPath(t.ID), Err: fmt.Sprintf("ticket belongs to project %q, not %q", t.Project, project)})
			continue
		}
		if err := upsertTicket(tx, t, conflicts[t.ID]); err != nil {
			return nil, err
		}
	}
	for _, r := range runs {
		if err := upsertRun(tx, r); err != nil {
			return nil, err
		}
	}
	for _, inv := range invalid {
		if _, err := tx.Exec("INSERT INTO invalid(project, path, error) VALUES (?, ?, ?)", project, inv.Path, inv.Err); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec("INSERT INTO meta(project, head) VALUES (?, ?) ON CONFLICT(project) DO UPDATE SET head = excluded.head", project, head); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	ix.forgot.Delete(project)
	return invalid, nil
}

// Forget leaves the project's rows to be rebuilt from its records at the
// next read, its recorded commit dropped: a write whose undo could not put
// its row back. This process forgets it whether or not the drop is written,
// which another process's read finds where it is.
func (ix *Index) Forget(project string) {
	ix.forgot.Store(project, true)
	_, _ = ix.db.Exec("DELETE FROM meta WHERE project = ?", project)
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func upsertTicket(e execer, t *Ticket, conflict bool) error {
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	_, err = e.Exec(`INSERT INTO tickets(id, project, "to", type, status, priority, urgent, title, body, version, updated_at, conflict, json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(project, id) DO UPDATE SET "to"=excluded."to", type=excluded.type,
		status=excluded.status, priority=excluded.priority, urgent=excluded.urgent, title=excluded.title,
		body=excluded.body, version=excluded.version, updated_at=excluded.updated_at, conflict=excluded.conflict, json=excluded.json`,
		t.ID, t.Project, t.To, t.Type, t.Status, t.Priority, boolInt(t.Urgent), t.Title, t.Body, t.Version,
		t.UpdatedAt.Format("2006-01-02T15:04:05.000000000Z07:00"), boolInt(conflict), string(raw))
	return err
}

func upsertRun(e execer, r *RunRecord) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = e.Exec(`INSERT INTO runs(run_id, project, json, written) VALUES (?, ?, ?, ?)
		ON CONFLICT(run_id) DO UPDATE SET project=excluded.project, json=excluded.json, written=excluded.written`, r.RunID, r.Project, string(raw), r.WrittenAt())
	return err
}

// Upsert writes one ticket into the index after a file write.
func (ix *Index) Upsert(t *Ticket, conflict bool) error { return upsertTicket(ix.db, t, conflict) }

// UpsertRun writes one run record into the index.
func (ix *Index) UpsertRun(r *RunRecord) error { return upsertRun(ix.db, r) }

// SetConflict marks or clears the conflict flag of one project's ticket
// without touching the rest.
func (ix *Index) SetConflict(project, id string, conflict bool) error {
	_, err := ix.db.Exec("UPDATE tickets SET conflict = ? WHERE project = ? AND id = ?", boolInt(conflict), project, id)
	return err
}

// Entry is a ticket as the index holds it, with its conflict flag.
type Entry struct {
	Ticket   *Ticket `json:"ticket"`
	Conflict bool    `json:"conflict"`
	// Costs are what the ticket's runs spent, where the command says it
	// (`saasy ticket get`).
	Costs *RunCosts `json:"costs,omitempty"`
}

// RunCosts are the sums of a ticket's runs' costs by what they are: USD,
// money, over every run that is not on a person's plan, one whose record
// names no account among them, and Equivalent, the API-rate equivalent of
// those that are (RunRecord.CostEquivalent), over EquivalentRuns of them;
// Runs counts both.
type RunCosts struct {
	Runs           int     `json:"runs"`
	USD            float64 `json:"cost_usd"`
	EquivalentRuns int     `json:"equivalent_runs"`
	Equivalent     float64 `json:"cost_equivalent_usd"`
}

// Costs are the project's ticket id's runs' costs, real runs, shadows, and
// gates judged again alike, money and plans' equivalents apart.
func (ix *Index) Costs(project, id string) (RunCosts, error) {
	var c RunCosts
	err := ix.db.QueryRow(`SELECT count(*), coalesce(sum(CASE WHEN NOT eq THEN cost_usd END), 0), coalesce(sum(eq), 0), coalesce(sum(CASE WHEN eq THEN cost_usd END), 0)
		FROM (SELECT cost_usd, plan_kind(json_extract(json, '$.account.kind')) AS eq FROM runs WHERE project = ? AND ticket = ?)`, project, id).
		Scan(&c.Runs, &c.USD, &c.EquivalentRuns, &c.Equivalent)
	return c, err
}

// ShadowContinuations are, by ticket, the continuations the project's shadow
// records hold, those of the Builder each ticket's mark names
// (MarkedShadows), from the index alone: their count and the newest one's
// time, so that a continuation written again on the same record, in place of
// one this machine could not run, moves it too. It is the daemon's sign that
// a shadow was continued, which moves no ticket's version, read with no run
// file.
func (ix *Index) ShadowContinuations(project string) (map[string]string, error) {
	rows, err := ix.db.Query(`SELECT r.ticket, count(*) || ' ' || max(json_extract(r.json, '$.builder.continuation.at')) FROM runs r
		JOIN tickets t ON t.project = r.project AND t.id = r.ticket
		WHERE r.project = ? AND r.attempt = 'shadow' AND json_extract(r.json, '$.builder.continuation') IS NOT NULL
		AND json_extract(r.json, '$.builder.name') = json_extract(t.json, '$.shadow') GROUP BY r.ticket`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]string{}
	for rows.Next() {
		var id, at string
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		seen[id] = at
	}
	return seen, rows.Err()
}

// MergedRuns counts the project's run records that name a merge, from the index
// alone. A merge that a record names is never taken back, so a count that
// changed means that one was recorded since.
func (ix *Index) MergedRuns(project string) (n int, err error) {
	err = ix.db.QueryRow(`SELECT count(*) FROM runs WHERE project = ?
		AND (json_extract(json, '$.builder.merged_commit') IS NOT NULL OR json_extract(json, '$.builder.merged_head') IS NOT NULL)`, project).Scan(&n)
	return n, err
}

// Delete removes one ticket's row of one project: a create that was put back
// (Service.Create). The index spans projects, so a row of another project
// under the same ID is left alone.
func (ix *Index) Delete(project, id string) error {
	_, err := ix.db.Exec("DELETE FROM tickets WHERE id = ? AND project = ?", id, project)
	return err
}

// ErrNoTicket is returned by ResolveID and Get when the reference names no
// ticket of the index: none was given, no ID starts with it, or no row has
// it. Prefix says the reference was read as a prefix (ResolveID).
type ErrNoTicket struct {
	Ref    string
	Prefix bool
}

func (e *ErrNoTicket) Error() string {
	switch {
	case e.Ref == "":
		return "a ticket id is required"
	case e.Prefix:
		return fmt.Sprintf("no ticket matches %q", e.Ref)
	}
	return "no ticket " + e.Ref
}

// Get returns one ticket by full ID, of project, or of any project where
// project is "": one ID two projects hold is then asked which (ErrAmbiguous).
func (ix *Index) Get(project, id string) (*Entry, error) {
	if _, err := ix.ResolveID(project, id); err != nil {
		var none *ErrNoTicket
		if errors.As(err, &none) {
			return nil, &ErrNoTicket{Ref: id}
		}
		return nil, err
	}
	var raw string
	var conflict int
	err := ix.db.QueryRow("SELECT json, conflict FROM tickets WHERE id = ? AND (project = ? OR ? = '')", id, project, project).Scan(&raw, &conflict)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &ErrNoTicket{Ref: id}
	}
	if err != nil {
		return nil, err
	}
	var t Ticket
	if err := json.Unmarshal([]byte(raw), &t); err != nil {
		return nil, err
	}
	t.readOld()
	return &Entry{Ticket: &t, Conflict: conflict == 1}, nil
}

// ErrAmbiguous is returned by ResolveID when a prefix matches several
// tickets, or an ID or a prefix tickets of several projects (Projects).
type ErrAmbiguous struct {
	Prefix     string
	Candidates []string
	Projects   []string
}

func (e *ErrAmbiguous) Error() string {
	if len(e.Projects) > 1 {
		return fmt.Sprintf("%q matches tickets of %d projects (%s): %s; name the one you mean with --project", e.Prefix, len(e.Projects), strings.Join(e.Projects, ", "), strings.Join(e.Candidates, ", "))
	}
	return fmt.Sprintf("%q matches %d tickets: %s", e.Prefix, len(e.Candidates), strings.Join(e.Candidates, ", "))
}

// ResolveID turns a full ID or a unique prefix into a full ID. project
// narrows the search when set; without it, an ID or a prefix that tickets of
// two projects match is asked which, naming them.
func (ix *Index) ResolveID(project, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", &ErrNoTicket{}
	}
	query, args := "SELECT id, project, title FROM tickets WHERE id LIKE ? ESCAPE '\\'", []any{escapeLike(ref) + "%"}
	if project != "" {
		query += " AND project = ?"
		args = append(args, project)
	}
	rows, err := ix.db.Query(query+" ORDER BY id, project", args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var ids, labels, of, projects []string
	exact := 0
	for rows.Next() {
		var id, p, title string
		if err := rows.Scan(&id, &p, &title); err != nil {
			return "", err
		}
		if id == ref {
			exact++
		}
		if !contains(projects, p) {
			projects = append(projects, p)
		}
		ids, of, labels = append(ids, id), append(of, p), append(labels, id+"  "+title)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	switch {
	case exact == 1:
		return ref, nil
	case len(ids) == 0:
		return "", &ErrNoTicket{Ref: ref, Prefix: true}
	case len(ids) == 1:
		return ids[0], nil
	}
	if len(projects) > 1 {
		for i := range labels {
			labels[i] += "  (" + of[i] + ")"
		}
	}
	sort.Strings(projects)
	return "", &ErrAmbiguous{Prefix: ref, Candidates: labels, Projects: projects}
}

// Filter narrows List.
type Filter struct {
	Project string
	To      string
	Type    string
	Status  string
	// IncludeClosed keeps done and acked tickets, which List hides by default.
	IncludeClosed bool
}

// List returns tickets matching the filter, urgent first, then by priority
// and age.
func (ix *Index) List(f Filter) ([]*Entry, error) {
	var where []string
	var args []any
	add := func(col, val string) {
		if val != "" {
			where = append(where, col+" = ?")
			args = append(args, val)
		}
	}
	add("project", f.Project)
	if f.To == config.RoleChief {
		// An index an older saasy built, at the records' commit this one
		// reads, holds the Chief's old name until its rebuild.
		where, args = append(where, `"to" IN (?, ?)`), append(args, f.To, config.OldRoleChief)
	} else {
		add(`"to"`, f.To)
	}
	add("type", f.Type)
	add("status", f.Status)
	if !f.IncludeClosed && f.Status == "" {
		where = append(where, "status NOT IN ('done', 'acked', 'ruled')")
	}
	q := "SELECT json, conflict FROM tickets"
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY urgent DESC, priority ASC, updated_at ASC"
	return ix.query(q, args...)
}

// Search matches text against title and body, case-insensitively.
func (ix *Index) Search(project, text string) ([]*Entry, error) {
	pat := "%" + escapeLike(strings.ToLower(text)) + "%"
	q := "SELECT json, conflict FROM tickets WHERE (lower(title) LIKE ? ESCAPE '\\' OR lower(body) LIKE ? ESCAPE '\\')"
	args := []any{pat, pat}
	if project != "" {
		q += " AND project = ?"
		args = append(args, project)
	}
	return ix.query(q+" ORDER BY updated_at DESC", args...)
}

// Ready returns the builder's dispatchable tasks: status ready, every
// dependency done, not in conflict.
func (ix *Index) Ready(project, builder string) ([]*Entry, error) {
	entries, err := ix.List(Filter{Project: project, To: builder, Type: TypeTask, Status: StatusReady})
	if err != nil {
		return nil, err
	}
	out := []*Entry{} // non-nil so --json prints [] when nothing is ready
	for _, e := range entries {
		if e.Conflict {
			continue
		}
		blocked := false
		for _, dep := range e.Ticket.DependsOn {
			d, err := ix.Get(project, dep)
			if err != nil || d.Ticket.Status != StatusDone {
				blocked = true
				break
			}
		}
		if !blocked {
			out = append(out, e)
		}
	}
	return out, nil
}

// CountByRun counts the project's tickets a run filed, by type. The bridge's
// broker takes it as the floor of a run's filing counts on a restart: the
// records are what the session cannot reach.
func (ix *Index) CountByRun(project, run string) (tasks, notes int, err error) {
	rows, err := ix.db.Query("SELECT type, count(*) FROM tickets WHERE project = ? AND json_extract(json, '$.run') = ? GROUP BY type", project, run)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var typ string
		var n int
		if err := rows.Scan(&typ, &n); err != nil {
			return 0, 0, err
		}
		switch typ {
		case TypeTask:
			tasks = n
		case TypeNote:
			notes = n
		}
	}
	return tasks, notes, rows.Err()
}

// Invalid lists the files the last rebuild skipped for a project.
func (ix *Index) Invalid(project string) ([]Invalid, error) {
	rows, err := ix.db.Query("SELECT path, error FROM invalid WHERE project = ? ORDER BY path", project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Invalid
	for rows.Next() {
		var inv Invalid
		if err := rows.Scan(&inv.Path, &inv.Err); err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

func (ix *Index) query(q string, args ...any) ([]*Entry, error) {
	rows, err := ix.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Entry{} // non-nil so --json prints [] when nothing matches, never null
	for rows.Next() {
		var raw string
		var conflict int
		if err := rows.Scan(&raw, &conflict); err != nil {
			return nil, err
		}
		var t Ticket
		if err := json.Unmarshal([]byte(raw), &t); err != nil {
			return nil, err
		}
		t.readOld()
		out = append(out, &Entry{Ticket: &t, Conflict: conflict == 1})
	}
	return out, rows.Err()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// sortedIDs is a test helper kept here so tests need no extra package.
func sortedIDs(entries []*Entry) []string {
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.Ticket.ID)
	}
	sort.Strings(ids)
	return ids
}
