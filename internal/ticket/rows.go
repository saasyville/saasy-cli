package ticket

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// The Builder's rows: written from the run records by `saasy records export`,
// and the hand-kept runs.csv imported into them once by
// `saasy records import-rows`.

// RowColumns are the hand-kept runs.csv's columns, in its order, which the
// export writes first and the import reads by name.
var RowColumns = []string{"run", "ticket", "pr", "risk_level", "run_kind", "model", "effort", "tier", "status", "failed_stage", "gate_passed", "turns", "cost_usd", "minutes", "diff_lines", "denials", "merged", "saasy", "date", "behaviour_lines"}

// rowsAfter are the columns the export writes after RowColumns, before every
// field of the record: the records' commit the rows were read at, the ticket
// a fix answers, whether the behaviour lines are an earlier head's, whether
// the retry table says the run's end is not the work's, so that it is no
// result and no first try: one it sends again, and one the vendor ended on a
// refused login or account; whether cost_usd is an API-rate equivalent on a
// person's plan and not money (RunRecord.CostEquivalent), which a sum keeps
// apart, a record that names no account money; and whether the retry table
// marks the run, or a gate judged again of it, a gate return (SetGateReturn).
var rowsAfter = []string{"records_commit", "fixes", "earlier_head", "no_result", "cost_equivalent", "gate_return"}

// recordFields are a run record's shared fields by their names, in its order,
// the Builder's part last; builderFields the part's own.
var recordFields, builderFields = jsonNames(reflect.TypeFor[RunRecord]()), jsonNames(reflect.TypeFor[BuilderPart]())

func jsonNames(typ reflect.Type) []string {
	var names []string
	for i := range typ.NumField() {
		if name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			names = append(names, name)
		}
	}
	return names
}

// runKinds are a hand-kept row's run_kind words, as attempts.
var runKinds = map[string]string{"first": AttemptFirst, "rerun": AttemptAgain, "again": AttemptAgain, "round": AttemptRound, "fix": AttemptFirst, "shadow": AttemptShadow}

// kindOf is a run's run_kind as the rows say it: rerun for again, and fix for
// a run IsFix holds.
func kindOf(r *RunRecord, fixes string) string {
	switch {
	case r.Attempt == AttemptAgain:
		return "rerun"
	case IsFix(r, fixes):
		return "fix"
	}
	return r.Attempt
}

// IsFix reports whether the records call run r a fix, fixes being its
// ticket's: a first try whose ticket answers another's pull request, or which
// the import marked a fix (ImportedFix). The export's run_kind and the tally's
// builds of fixes are told by it alone.
func IsFix(r *RunRecord, fixes string) bool {
	return r.Attempt == AttemptFirst && (fixes != "" || slices.Contains(r.Imported, ImportedFix))
}

// prNumber is the pull request's number in url, 0 for none.
func prNumber(url string) int {
	_, n, ok := strings.Cut(url, "/pull/")
	if !ok {
		return 0
	}
	v, _ := strconv.Atoi(n)
	return v
}

// PullsOf gives each real run of runs, by its ID, the pull request it is of,
// as the pull_requests view does: the one it names, else the one the earliest
// later real run of its ticket names; "" for a run of none. A shadow is of no
// pull request and lends none: its row shows its own measures. The export and
// the tally's builds read a run's pull request by it.
func PullsOf(runs []*RunRecord) map[string]string {
	pulls := map[string]string{}
	for _, r := range runs {
		switch {
		case r.IsShadow():
			continue
		case r.PRURL != "":
			pulls[r.RunID] = r.PRURL
			continue
		}
		var at *RunRecord
		for _, x := range runs {
			if !x.IsShadow() && x.Ticket == r.Ticket && x.PRURL != "" && !x.StartedAt.Before(r.StartedAt) && (at == nil || x.StartedAt.Before(at.StartedAt)) {
				at = x
			}
		}
		if at != nil {
			pulls[r.RunID] = at.PRURL
		}
	}
	return pulls
}

// ExportRows writes the project's Builder's rows from the index: one per real
// run and shadow, oldest first, as CSV, with a header, or as JSONL, one line
// a run. A row's columns are RowColumns, then rowsAfter, then each of the
// record's shared fields, record.<name> where a leading column has its name,
// and the Builder's own (builder.<name>), a structure as its JSON, so that no
// column is named twice; a line holds records_commit, the row's columns as
// row, and the record whole. A run of a merged pull request shows the merged
// run's behaviour lines, and says whether they are an earlier head's; a fix
// is told from its ticket's fixes. A gate judged again is no row of its own,
// its verdict, the last one judged, on the row of the run it continues, and
// its minutes beside that run's (RunRecord.Minutes). A row says whether the retry table says its
// run's end is not the work's, by the table main planted (SetNoResult), and
// whether it marks the run or a gate judged again of it a gate return, by the
// mark planted beside it (SetGateReturn), and the export is refused where
// either is not planted. Each line of JSONL is escaped as every --json output
// is (cli.EscapedJSON).
func (s *Service) ExportRows(w io.Writer, jsonl bool) error {
	commit, err := s.Index.Head(s.Project)
	if err != nil {
		return err
	}
	runs, err := s.Index.builderRuns(s.Project)
	if err != nil {
		return err
	}
	fixes := map[string]string{}
	entries, err := s.Index.List(Filter{Project: s.Project, Type: TypeTask, IncludeClosed: true})
	if err != nil {
		return err
	}
	for _, e := range entries {
		fixes[e.Ticket.ID] = e.Ticket.Fixes
	}
	pulls := PullsOf(runs)
	merged := map[string]*RunRecord{}
	agains := map[string][]*RunRecord{}
	for _, r := range runs {
		if r.MergedCommit != "" && pulls[r.RunID] != "" {
			merged[pulls[r.RunID]] = r
		}
		if r.IsGateAgain() {
			agains[r.Continues] = append(agains[r.Continues], r) // oldest first
		}
	}
	lead := slices.Concat(RowColumns, rowsAfter)
	header := slices.Clone(lead)
	for _, name := range recordFields {
		switch {
		case name == "builder":
			for _, b := range builderFields {
				header = append(header, "builder."+b)
			}
		case slices.Contains(lead, name):
			header = append(header, "record."+name)
		default:
			header = append(header, name)
		}
	}
	cw := csv.NewWriter(w)
	if !jsonl {
		if err := cw.Write(header); err != nil {
			return err
		}
	}
	for _, r := range runs {
		if r.IsGateAgain() {
			continue
		}
		none, err := judgedNoResult(r)
		if err != nil {
			return err
		}
		returned, err := returnedWith(r, agains[r.RunID])
		if err != nil {
			return err
		}
		row, fields, err := exportRow(r, commit, fixes[r.Ticket], pulls[r.RunID], agains[r.RunID], merged[pulls[r.RunID]], none != "", returned)
		if err != nil {
			return err
		}
		if jsonl {
			if err := writeLine(w, commit, lead, row, r); err != nil {
				return err
			}
			continue
		}
		if err := cw.Write(append(row, fields...)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// returnedWith reports whether the retry table marks run r, or one of agains,
// the gates judged again of it, a gate return, by the mark planted
// (SetGateReturn): a gate judged again is no row of its own, and its return
// is the run's it continues.
func returnedWith(r *RunRecord, agains []*RunRecord) (bool, error) {
	returned := false
	for _, x := range append([]*RunRecord{r}, agains...) {
		checks, err := judgedGateReturn(x)
		if err != nil {
			return false, err
		}
		returned = returned || len(checks) > 0
	}
	return returned, nil
}

// exportRow is a run's row: the columns of RowColumns and rowsAfter, and its
// record's fields one column each. pull is the pull request it is of
// (PullsOf), agains the gates judged again of it, oldest first, the last that
// judged its verdict the row's and each one's minutes beside its own, m the
// merged run of the pull request, nil for none, none whether the retry table
// says its end is not the work's, and returned whether it marks the run or a
// gate judged again of it a gate return. gate_passed, merged, no_result, and
// gate_return say yes and no, as runs.csv does; earlier_head yes, no, or
// unknown on a merged pull request's rows, where its head or verified commit
// is absent.
func exportRow(r *RunRecord, commit, fixes, pull string, agains []*RunRecord, m *RunRecord, none, returned bool) (row, fields []string, err error) {
	num := func(n int) string {
		if n == 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	yes := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	risk := num(r.PRLevel)
	if risk == "" {
		risk = num(r.Level)
	}
	gate := r.Gate
	spent, ended := 0.0, false
	for _, x := range append([]*RunRecord{r}, agains...) {
		if x != r && len(x.Gate) > 0 {
			gate = x.Gate
		}
		if took, over := x.Minutes(); over {
			spent, ended = spent+took, true
		}
	}
	passed := ""
	if len(gate) > 0 {
		passed = yes(!slices.ContainsFunc(gate, func(g GateResult) bool { return !g.Passed }))
	}
	minutes, stage := "", ""
	if ended {
		minutes = strconv.FormatFloat(spent, 'f', 1, 64)
	}
	if r.Failure != nil {
		stage = r.Failure.Stage
	}
	behaviour, earlier := r.BehaviourLines, ""
	switch {
	case m == nil:
	case m.MergedHead == "" || m.VerifiedCommit == "":
		behaviour, earlier = m.BehaviourLines, "unknown"
	default:
		behaviour, earlier = m.BehaviourLines, yes(m.MergedHead != m.VerifiedCommit)
	}
	lines := ""
	if behaviour != nil {
		lines = strconv.Itoa(*behaviour)
	}
	pr := num(prNumber(pull))
	row = []string{r.RunID[:min(8, len(r.RunID))], r.Ticket, pr, risk, kindOf(r, fixes), r.Model, r.Effort, num(r.Tier), r.Status, stage, passed,
		strconv.Itoa(r.Turns), strconv.FormatFloat(r.CostUSD, 'f', -1, 64), minutes, strconv.Itoa(r.DiffLines), strconv.Itoa(len(r.Denials)),
		yes(m != nil), r.Versions["saasy"], r.StartedAt.UTC().Format("2006-01-02"), lines, commit, fixes, earlier, yes(none), yes(r.CostEquivalent()), yes(returned)}
	top, part, err := fieldMaps(r)
	if err != nil {
		return nil, nil, err
	}
	for _, name := range recordFields {
		if name != "builder" {
			fields = append(fields, cellOf(top[name]))
			continue
		}
		for _, b := range builderFields {
			fields = append(fields, cellOf(part[b]))
		}
	}
	return row, fields, nil
}

// fieldMaps are a record's top-level fields and its Builder's part's, each
// in its canonical JSON.
func fieldMaps(r *RunRecord) (top, part map[string]json.RawMessage, err error) {
	raw, err := json.Marshal(r)
	if err == nil {
		err = json.Unmarshal(raw, &top)
	}
	if err == nil {
		err = json.Unmarshal(top["builder"], &part)
	}
	return top, part, err
}

// cellOf is a field as a CSV cell: a string as its text, a number or a bool
// as its JSON, a structure as its compact JSON, and nothing for none.
func cellOf(raw json.RawMessage) string {
	var s string
	switch {
	case len(raw) == 0 || string(raw) == "null":
		return ""
	case json.Unmarshal(raw, &s) == nil:
		return s
	}
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

// writeLine is a run's line of JSONL: records_commit, the row's columns by
// name in their order, and the record whole.
func writeLine(w io.Writer, commit string, names, row []string, r *RunRecord) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	b.WriteString(`{"records_commit":`)
	if err := enc.Encode(commit); err != nil {
		return err
	}
	b.Truncate(b.Len() - 1)
	b.WriteString(`,"row":{`)
	for i, name := range names {
		if i > 0 {
			b.WriteByte(',')
		}
		if err := enc.Encode(name); err != nil {
			return err
		}
		b.Truncate(b.Len() - 1)
		b.WriteByte(':')
		if err := enc.Encode(row[i]); err != nil {
			return err
		}
		b.Truncate(b.Len() - 1)
	}
	b.WriteString(`},"record":`)
	if err := enc.Encode(r); err != nil {
		return err
	}
	b.Truncate(b.Len() - 1)
	b.WriteString("}\n")
	_, err := w.Write(cli.EscapedJSON(b.Bytes()))
	return err
}

// builderRuns are the project's Builder's run records in the index, oldest
// first.
func (ix *Index) builderRuns(project string) ([]*RunRecord, error) {
	rows, err := ix.db.Query(`SELECT json FROM runs WHERE project = ? AND role = 'builder' ORDER BY started_at, run_id`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*RunRecord
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var r RunRecord
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			return nil, err
		}
		r.readOld()
		out = append(out, &r)
	}
	return out, rows.Err()
}

// RowsImport is what an import of the hand-kept rows did: the rows read, the
// run records written, each field it set by how many records, and each field
// a record held already, kept, whose value is not the row's.
type RowsImport struct {
	Rows    int            `json:"rows"`
	Written int            `json:"written"`
	Set     map[string]int `json:"set"`
	Kept    []string       `json:"kept"`
}

// RowsRefusedError is an import refused whole, nothing written: each row
// that matched no record or more than one, or that could not be read.
type RowsRefusedError struct{ Problems []string }

func (e *RowsRefusedError) Error() string {
	const most = 20
	shown := e.Problems
	if len(shown) > most {
		shown = append(slices.Clone(shown[:most]), fmt.Sprintf("and %d more", len(e.Problems)-most))
	}
	return fmt.Sprintf("the rows are not imported, and nothing was written: %d row(s) cannot be (each row names one run record by the start of its ID, and holds the hand-kept fields as runs.csv writes them):\n  %s", len(e.Problems), strings.Join(shown, "\n  "))
}

// rowValues are one row's hand-kept fields, read.
type rowValues struct {
	line                         int
	run, kind, merged            string
	level, tier, pr, behaviour   int
	hasBehaviour, hasPR, hasKind bool
}

// importedMerge is the name RunRecord.Imported holds for a merge commit the
// import wrote.
const importedMerge = "merged_commit"

// byteOrderMark is what a spreadsheet may write before a CSV file's header.
const byteOrderMark = "\xef\xbb\xbf"

// readRows reads runs.csv's rows by their columns' names, a column the
// import reads missing from its header refusing it; merged_commit, which the
// Architect adds from main's history, is read where the header has it.
func readRows(r io.Reader) ([]rowValues, []string, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	header, err := cr.Read()
	if err != nil {
		return nil, nil, fmt.Errorf("the rows' header could not be read: %w", err)
	}
	at := map[string]int{}
	for i, name := range header {
		at[strings.TrimSpace(strings.TrimPrefix(name, byteOrderMark))] = i
	}
	for _, name := range []string{"run", "risk_level", "tier", "run_kind", "pr", "behaviour_lines"} {
		if _, ok := at[name]; !ok {
			return nil, nil, fmt.Errorf("the rows' header has no %s column; the import reads run, risk_level, tier, run_kind, pr, and behaviour_lines by name", name)
		}
	}
	var rows []rowValues
	var problems []string
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("row %d: %w", line, err)
		}
		cell := func(name string) string {
			if i := at[name]; i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		v := rowValues{line: line, run: cell("run"), kind: cell("run_kind")}
		number := func(name string, lo, hi int, into *int, has *bool) {
			text := strings.TrimPrefix(cell(name), "#") // a pull request written #88
			if text == "" {
				return
			}
			n, err := strconv.Atoi(text)
			if err != nil || n < lo || n > hi {
				problems = append(problems, fmt.Sprintf("row %d: %s %q is not a whole number of %d to %d", line, name, text, lo, hi))
				return
			}
			*into = n
			if has != nil {
				*has = true
			}
		}
		number("risk_level", MinLevel, MaxLevel, &v.level, nil)
		number("tier", 1, MaxLevel, &v.tier, nil)
		number("pr", 1, 1<<30, &v.pr, &v.hasPR)
		number("behaviour_lines", 0, 1<<30, &v.behaviour, &v.hasBehaviour)
		if _, ok := runKinds[v.kind]; v.kind != "" && !ok {
			problems = append(problems, fmt.Sprintf("row %d: run_kind %q is none of first, rerun, round, fix", line, v.kind))
		}
		v.hasKind = v.kind != ""
		if _, ok := at[importedMerge]; ok {
			v.merged = cell(importedMerge)
		}
		if v.merged != "" && !IsCommit(v.merged) {
			problems = append(problems, fmt.Sprintf("row %d: merged_commit %q is no commit's ID: 40 lower-case hexadecimal digits (64 for SHA-256), as main's history names its squash merge", line, v.merged))
		}
		if len(v.run) < 8 {
			problems = append(problems, fmt.Sprintf("row %d: run %q names no run record: a row names one by the first 8 characters of its ID at least", line, v.run))
		}
		rows = append(rows, v)
	}
	return rows, problems, nil
}

// ImportRows writes the hand-kept fields of runs.csv's rows into the run
// records each row names by the start of its ID, in one commit, each field
// set named in the record's imported. A row that matches no record or more
// than one, or that cannot be read, refuses the import whole, nothing
// written. A field a record holds is kept, and named in the report where the
// row's value differs: a record's level is written from risk_level only where
// it has none, compared with its pr_level, the pull request's, where it has
// one; and its attempt first, which the reading of version 1 gave every
// record with no round and a run that knows no earlier try writes, is the one
// value a row's rerun or round sharpens. A fix row marks its record a fix
// with no ticket named (ImportedFix). A row's merged_commit is written on its
// pull request's latest record where none of its records holds one
// (importMerges). pull is the URL of pull request n on Builder b's
// repository. Run again, it writes nothing.
func (s *Service) ImportRows(ctx context.Context, r io.Reader, pull func(builder string, n int) (string, error)) (*RowsImport, error) {
	rows, problems, err := readRows(r)
	if err != nil {
		return nil, err
	}
	release, err := s.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	_, runs, _, err := s.Store.Scan()
	if err != nil {
		return nil, err
	}
	rep := &RowsImport{Rows: len(rows), Set: map[string]int{}, Kept: []string{}}
	byRow := map[string]int{}
	named := map[int]string{}       // each row's run, by the row's line
	work := map[string]*RunRecord{} // each record written into, a copy of the record read
	for _, v := range rows {
		var match []*RunRecord
		for _, rec := range runs {
			if v.run != "" && strings.HasPrefix(rec.RunID, v.run) {
				match = append(match, rec)
			}
		}
		switch {
		case len(v.run) < 8:
			continue
		case len(match) == 0:
			problems = append(problems, fmt.Sprintf("row %d: run %s matches no run record of project %s", v.line, v.run, s.Project))
			continue
		case len(match) > 1:
			ids := make([]string, 0, len(match))
			for _, m := range match {
				ids = append(ids, m.RunID)
			}
			sort.Strings(ids)
			problems = append(problems, fmt.Sprintf("row %d: run %s matches %d run records (%s)", v.line, v.run, len(match), strings.Join(ids, ", ")))
			continue
		}
		rec := match[0]
		if first, ok := byRow[rec.RunID]; ok {
			problems = append(problems, fmt.Sprintf("rows %d and %d both name run %s", first, v.line, rec.RunID))
			continue
		}
		byRow[rec.RunID] = v.line
		next := *rec
		next.Imported = slices.Clone(rec.Imported)
		if err := applyRow(&next, v, rep, pull); err != nil {
			problems = append(problems, fmt.Sprintf("row %d: %v", v.line, err))
			continue
		}
		named[v.line], work[rec.RunID] = rec.RunID, &next
	}
	problems = append(problems, importMerges(rows, named, runs, work, rep)...)
	if len(problems) > 0 {
		return nil, &RowsRefusedError{Problems: problems}
	}
	var changed, was []*RunRecord
	for _, rec := range runs {
		next, ok := work[rec.RunID]
		if !ok {
			continue
		}
		before, err := Encode(rec)
		if err != nil {
			return nil, err
		}
		after, err := Encode(next)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(before, after) {
			changed, was = append(changed, next), append(was, rec)
		}
	}
	if len(changed) == 0 {
		return rep, nil
	}
	old := map[string][]byte{}
	var paths []string
	for _, rec := range changed {
		path := s.Store.RunPath(rec.RunID)
		if old[path], err = os.ReadFile(path); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	undo := func() error {
		var errs []error
		for _, path := range paths {
			errs = append(errs, writeAtomic(path, old[path]))
		}
		for _, rec := range was {
			errs = append(errs, s.Index.UpsertRun(rec))
		}
		return errors.Join(errs...)
	}
	for _, rec := range changed {
		if err := s.Store.WriteRun(rec); err != nil {
			return nil, s.putBack(err, "the imported rows", "every record written is put back", undo)
		}
		if err := s.Index.UpsertRun(rec); err != nil {
			return nil, s.putBack(err, "the imported rows", "every record written is put back", undo)
		}
	}
	rep.Written = len(changed)
	msg := fmt.Sprintf("records import-rows: the hand-kept fields of %d run records", len(changed))
	if err := s.commitOrUndo(ctx, msg, "the imported rows", "every record written is put back", undo, paths...); err != nil {
		return nil, err
	}
	return rep, nil
}

// applyRow lays a row's hand-kept fields onto its record, rec, as ImportRows
// says, counting each set and naming each kept that differs.
func applyRow(rec *RunRecord, v rowValues, rep *RowsImport, pull func(string, int) (string, error)) error {
	set := func(field string) {
		if !slices.Contains(rec.Imported, field) {
			rec.Imported = append(rec.Imported, field)
		}
		rep.Set[field]++
	}
	kept := func(field string, held, row any) {
		rep.Kept = append(rep.Kept, fmt.Sprintf("run %s: its %s %v is kept, and row %d says %v", rec.RunID, field, held, v.line, row))
	}
	if v.level != 0 {
		switch {
		case rec.Level == 0:
			rec.Level = v.level
			set("level")
		case rec.PRLevel != 0 && rec.PRLevel != v.level:
			kept("pr_level", rec.PRLevel, "risk_level "+strconv.Itoa(v.level))
		case rec.PRLevel == 0 && rec.Level != v.level:
			kept("level", rec.Level, "risk_level "+strconv.Itoa(v.level))
		}
	}
	if v.tier != 0 {
		switch {
		case rec.Tier == 0:
			rec.Tier = v.tier
			set("tier")
		case rec.Tier != v.tier:
			kept("tier", rec.Tier, v.tier)
		}
	}
	if v.hasKind {
		want := runKinds[v.kind]
		switch {
		case rec.Attempt == want:
		case rec.Attempt == AttemptFirst && (want == AttemptAgain || want == AttemptRound):
			rec.Attempt = want
			set("attempt")
		default:
			kept("attempt", rec.Attempt, "run_kind "+v.kind)
		}
		if v.kind == "fix" && !slices.Contains(rec.Imported, ImportedFix) {
			set(ImportedFix)
		}
	}
	if v.hasPR {
		switch held := prNumber(rec.PRURL); {
		case rec.PRURL == "":
			url, err := pull(rec.Builder, v.pr)
			if err != nil {
				return err
			}
			rec.PRURL = url
			set("pr_url")
		case held != v.pr:
			kept("pull request", held, "pr "+strconv.Itoa(v.pr))
		}
	}
	if v.hasBehaviour {
		switch {
		case rec.BehaviourLines == nil:
			n := v.behaviour
			rec.BehaviourLines = &n
			set("behaviour_lines")
		case *rec.BehaviourLines != v.behaviour:
			kept("behaviour_lines", *rec.BehaviourLines, v.behaviour)
		}
	}
	return nil
}

// importMerges writes the merge commits of the pull requests merged before
// the poll existed: a row's merged_commit is its run's pull request's, the
// pr_url its record holds once the row is laid on it, written as the poll
// would have on that pull request's latest record (the newest started_at of
// the records naming its pr_url), named in its imported, where none of the
// pull request's records holds one; nothing else of the record, its status
// or its failure, is touched. A pull request whose records hold one keeps it,
// and a row saying another is named in rep's kept. named is each row's run by
// its line, runs the records read, and work the copies the rows were laid on,
// which a record written takes its place among. What it returns refuses the
// import: a row naming a merge whose run is of no pull request, and two rows
// giving one pull request two merge commits.
func importMerges(rows []rowValues, named map[int]string, runs []*RunRecord, work map[string]*RunRecord, rep *RowsImport) []string {
	var problems, pulls []string
	from := map[string]rowValues{} // each pull request's merge, by the first row that gives it
	for _, v := range rows {
		id, ok := named[v.line]
		if !ok || !IsCommit(v.merged) { // none, or a cell readRows refused
			continue
		}
		url := work[id].PRURL
		switch first, seen := from[url]; {
		case url == "":
			problems = append(problems, fmt.Sprintf("row %d: merged_commit %s names a merge, and run %s is of no pull request: its record holds no pr_url, and the row's pr is empty", v.line, v.merged, id))
		case !seen:
			from[url], pulls = v, append(pulls, url)
		case first.merged != v.merged:
			problems = append(problems, fmt.Sprintf("rows %d and %d give pull request %s two merge commits, %s and %s", first.line, v.line, url, first.merged, v.merged))
		}
	}
	for _, url := range pulls {
		v := from[url]
		var latest, held *RunRecord
		for _, rec := range runs {
			if w, ok := work[rec.RunID]; ok {
				rec = w
			}
			if rec.PRURL != url {
				continue
			}
			if held == nil && rec.MergedCommit != "" {
				held = rec
			}
			if latest == nil || rec.StartedAt.After(latest.StartedAt) || rec.StartedAt.Equal(latest.StartedAt) && rec.RunID > latest.RunID {
				latest = rec
			}
		}
		switch {
		case held != nil && held.MergedCommit != v.merged:
			rep.Kept = append(rep.Kept, fmt.Sprintf("run %s: its merged_commit %s is kept, and row %d says %s", held.RunID, held.MergedCommit, v.line, v.merged))
		case held != nil:
		default:
			w, ok := work[latest.RunID]
			if !ok {
				next := *latest
				next.Imported = slices.Clone(latest.Imported)
				w, work[latest.RunID] = &next, &next
			}
			w.MergedCommit = v.merged
			if !slices.Contains(w.Imported, importedMerge) {
				w.Imported = append(w.Imported, importedMerge)
			}
			rep.Set[importedMerge]++
		}
	}
	return problems
}
