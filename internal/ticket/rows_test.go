package ticket

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
)

// `saasy records export` prints the Builder's rows from the index, as CSV,
// the hand-kept runs.csv's columns first and in its order, then
// records_commit, fixes, earlier_head, no_result, cost_equivalent, and
// gate_return, then every shared field and the Builder's own, one column
// each, no name twice, a shared field a leading column names written
// record.<name>; and as JSONL, every line holding records_commit, the row, and
// the record whole. Every row and line carries the records' commit, a fix is
// shown from its ticket's fixes, gate_passed, merged, no_result, and
// gate_return say yes and no, and every run row of a merged pull request shows
// the merged run's behaviour lines, said to be an earlier head's where the
// head merged is not the one the gate verified. A shadow beside a later round
// of its ticket is of no pull request, not merged, its own behaviour lines and
// its own Builder on its row; a gate judged again after a failed gate is no
// row, its verdict on the row of the run it continues and its minutes beside
// that run's, and so is its gate return; a run whose end the retry table says
// is not the work's says so, by the table planted, and a run it marks a gate
// return, by the mark planted beside it; and with either not planted, the
// export is refused, as CSV and as JSONL, printing nothing in either form,
// not even the CSV's header.
func TestTheExportPrintsTheBuildersRows(t *testing.T) {
	svc := newTestService(t, "p")
	noResultOf(t, "000000000c01")
	// The planted mark says what it will: the first run of the fix, and the
	// gate judged again of b01, each a return.
	returns := map[string][]string{"0b5c1c9e-6a53-4c5e-9a55-000000000a01": {"test"}, "0b5c1c9e-6a53-4c5e-9a55-000000000b02": {"leak-scan"}}
	SetGateReturn(func(r *RunRecord) []string { return returns[r.RunID] })
	first := mustCreate(t, svc, Ticket{Title: "first", Level: 2})
	fix := mustCreate(t, svc, Ticket{Title: "its fix", Level: 2, Fixes: first.ID})
	records := []*RunRecord{
		tallyRun("000000000c01", first.ID, 0, 5, "", 0.5, func(r *RunRecord) {
			r.Status, r.SessionEnd, r.Failure = StatusFailed, SessionServer, &RunFailure{Stage: "session", Reason: "the server ended it"}
		}),
		tallyRun("000000000a01", fix.ID, 0, 30, "failed", 1, func(r *RunRecord) {
			r.Status, r.Failure, r.BehaviourLines, r.Versions = StatusFailed, &RunFailure{Stage: "gate", Reason: "r"}, lines(30), map[string]string{"saasy": "v9"}
		}),
		tallyRun("000000000a02", fix.ID, 40, 70, "passed", 2, func(r *RunRecord) {
			r.Attempt, r.PRURL, r.VerifiedCommit, r.PRLevel, r.BehaviourLines = AttemptAgain, "https://github.com/o/api/pull/7", headA, 4, lines(40)
		}),
		tallyRun("000000000a03", fix.ID, 80, 90, "passed", 1, func(r *RunRecord) {
			r.Attempt, r.Round, r.Continues, r.Status, r.PRURL = AttemptRound, 1, "0b5c1c9e-6a53-4c5e-9a55-000000000a02", StatusDone, "https://github.com/o/api/pull/7"
			r.VerifiedCommit, r.MergedCommit, r.MergedHead, r.BehaviourLines = headA, headB, headB, lines(50)
		}),
		tallyRun("000000000a04", fix.ID, 5, 25, "passed", 3, func(r *RunRecord) {
			r.Attempt, r.ShadowOf, r.Builder, r.Status, r.BehaviourLines = AttemptShadow, "0b5c1c9e-6a53-4c5e-9a55-000000000a01", "web", StatusDone, lines(9)
		}),
		tallyRun("000000000b01", first.ID, 0, 20, "failed", 0.5, func(r *RunRecord) {
			r.Status, r.Failure, r.VerifiedCommit, r.BehaviourLines = StatusFailed, &RunFailure{Stage: "gate", Reason: "r"}, headA, lines(5)
		}),
		tallyRun("000000000b02", first.ID, 30, 32, "passed", 0, func(r *RunRecord) {
			r.SessionEnd, r.Continues, r.VerifiedCommit, r.PRURL, r.BehaviourLines = "", "0b5c1c9e-6a53-4c5e-9a55-000000000b01", headA, "https://github.com/o/api/pull/8", lines(5)
		}),
	}
	for _, r := range records {
		if err := svc.Store.WriteRun(r); err != nil {
			t.Fatal(err)
		}
	}
	const commit = "c0ffee0000000000000000000000000000000000"
	if _, err := svc.Index.Rebuild("p", commit, svc.Store); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := svc.ExportRows(&out, false); err != nil {
		t.Fatal(err)
	}
	table, err := csv.NewReader(&out).ReadAll()
	if err != nil || len(table) != 7 {
		t.Fatalf("the CSV: %d rows, %v\n%s", len(table), err, out.String())
	}
	header := table[0]
	if strings.Join(header[:26], ",") != "run,ticket,pr,risk_level,run_kind,model,effort,tier,status,failed_stage,gate_passed,turns,cost_usd,minutes,diff_lines,denials,merged,saasy,date,behaviour_lines,records_commit,fixes,earlier_head,no_result,cost_equivalent,gate_return" {
		t.Errorf("the columns: %v", header[:26])
	}
	col := map[string]int{}
	for i, name := range header {
		if _, twice := col[name]; twice {
			t.Errorf("column %s is named twice: %v", name, header)
		}
		col[name] = i
	}
	for _, name := range []string{"run_id", "entry", "ticket_version", "studio_commit", "inputs_digest", "imported", "machine", "builder.name", "builder.behaviour_lines",
		"builder.merged_head", "builder.studio_commit_end", "builder.inputs_digest_end", "builder.gate",
		"record.ticket", "record.tier", "record.status", "record.turns", "record.cost_usd", "record.denials"} {
		if _, ok := col[name]; !ok {
			t.Errorf("no column %s: %v", name, header)
		}
	}
	// The runs share their first 8 characters, the run column: their rows are
	// told apart by run_id.
	byID := map[string][]string{}
	for _, row := range table[1:] {
		byID[row[col["run_id"]]] = row
		if row[col["records_commit"]] != commit || row[col["run"]] != "0b5c1c9e" {
			t.Errorf("row %s's run and records_commit: %q, %q", row[col["run_id"]], row[col["run"]], row[col["records_commit"]])
		}
	}
	// The first run of the fix, before its pull request was opened, is of it,
	// and shows the merged run's behaviour lines, an earlier head's; its
	// shadow is of none, and shows its own Builder. The gate judged again of
	// b01 is no row, its pass on b01's and its two minutes beside b01's
	// twenty, and its return on b01's. A run of b01's ticket that the server
	// ended is no result, and of b01's pull request.
	if _, ok := byID["0b5c1c9e-6a53-4c5e-9a55-000000000b02"]; ok {
		t.Errorf("a gate judged again has a row of its own")
	}
	for id, want := range map[string]string{
		"0b5c1c9e-6a53-4c5e-9a55-000000000a01": "7 fix 3 30.0 yes 50 " + first.ID + " yes no gate v9 2026-10-30 no api yes",
		"0b5c1c9e-6a53-4c5e-9a55-000000000a02": "7 rerun 4 30.0 yes 50 " + first.ID + " yes yes   2026-10-30 no api no",
		"0b5c1c9e-6a53-4c5e-9a55-000000000a03": "7 round 3 10.0 yes 50 " + first.ID + " yes yes   2026-10-30 no api no",
		"0b5c1c9e-6a53-4c5e-9a55-000000000a04": " shadow 3 20.0 no 9 " + first.ID + "  yes   2026-10-30 no web no",
		"0b5c1c9e-6a53-4c5e-9a55-000000000b01": "8 first 3 22.0 no 5   yes gate  2026-10-30 no api yes",
		"0b5c1c9e-6a53-4c5e-9a55-000000000c01": "8 first 3 5.0 no     session  2026-10-30 yes api no",
	} {
		row := byID[id]
		if row == nil {
			t.Errorf("no row of %s", id)
			continue
		}
		var got []string
		for _, name := range []string{"pr", "run_kind", "risk_level", "minutes", "merged", "behaviour_lines", "fixes", "earlier_head", "gate_passed", "failed_stage", "saasy", "date", "no_result", "builder.name", "gate_return"} {
			got = append(got, row[col[name]])
		}
		if strings.Join(got, " ") != want {
			t.Errorf("run %s's row: %q, want %q", id, strings.Join(got, " "), want)
		}
		if row[col["record.ticket"]] != row[col["ticket"]] || !strings.Contains(row[col["entry"]], `"model":"claude-opus-5-5"`) {
			t.Errorf("run %s's record's fields: %q, %q", id, row[col["record.ticket"]], row[col["entry"]])
		}
	}

	out.Reset()
	if err := svc.ExportRows(&out, true); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(&out)
	n := 0
	for sc.Scan() {
		n++
		var line struct {
			RecordsCommit string            `json:"records_commit"`
			Row           map[string]string `json:"row"`
			Record        RunRecord         `json:"record"`
		}
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil || line.RecordsCommit != commit || line.Row["records_commit"] != commit || line.Record.RunID == "" || line.Row["run"] != line.Record.RunID[:8] {
			t.Errorf("a line of JSONL: %+v, %v\n%s", line, err, sc.Text())
		}
		if line.Record.RunID == "0b5c1c9e-6a53-4c5e-9a55-000000000a03" && (line.Record.MergedHead != headB || line.Record.BehaviourLines == nil || line.Row["behaviour_lines"] != "50") {
			t.Errorf("the merged run's line keeps every field: %+v", line)
		}
	}
	if n != 6 {
		t.Errorf("%d lines of JSONL", n)
	}

	// No table planted: the export is refused in either form, nothing
	// written, neither a line of JSONL nor the CSV's header; and so it is with
	// the table and no mark of its gate returns.
	SetNoResult(nil)
	for _, jsonl := range []bool{false, true} {
		out.Reset()
		if err := svc.ExportRows(&out, jsonl); err == nil || !strings.Contains(err.Error(), "no retry table planted") || out.Len() > 0 {
			t.Errorf("the export with no retry table planted, JSONL %v: %v\n%s", jsonl, err, out.String())
		}
	}
	noResultOf(t, "000000000c01")
	SetGateReturn(nil)
	for _, jsonl := range []bool{false, true} {
		out.Reset()
		if err := svc.ExportRows(&out, jsonl); err == nil || !strings.Contains(err.Error(), "no mark of the retry table's gate returns planted") || out.Len() > 0 {
			t.Errorf("the export with no mark of the gate returns planted, JSONL %v: %v\n%s", jsonl, err, out.String())
		}
	}
}
