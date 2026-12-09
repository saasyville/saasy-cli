//go:build integration

package ticket

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// rowsHeader is the hand-kept runs.csv's header.
var rowsHeader = strings.Join(RowColumns, ",") + "\n"

// row is a line of runs.csv for run, with the hand-kept fields given and
// the others left empty, in the order of RowColumns.
func row(run, risk, kind, tier, pr, behaviour string) string {
	cells := make([]string, len(RowColumns))
	for i, name := range RowColumns {
		cells[i] = map[string]string{"run": run, "risk_level": risk, "run_kind": kind, "tier": tier, "pr": pr, "behaviour_lines": behaviour, "ticket": "ex-1111111"}[name]
	}
	return strings.Join(cells, ",") + "\n"
}

// The rows' import: `saasy records import-rows` writes each row's hand-kept
// fields into the record its run names, in one commit: a record read from
// version 1 takes its level, tier, rerun as its attempt again, its pull
// request's URL on its Builder's repository, and its behaviour lines, each
// named in its imported, and a fix row marks its record a fix with no ticket
// named; a record that holds the fields keeps them, each whose value differs
// from the row's named, risk_level compared with its pr_level. A row that
// matches no record, and one that matches two, each refuse the import whole,
// nothing written; run again, it changes nothing. Its refusal from a session
// is run's test of this name.
func TestTheRowsImportIsAPersonsAndFillsEachRecordOnce(t *testing.T) {
	t.Parallel()
	var warnings []string
	svc := gitService(t, testutil.BareRemote(t), "host-a", &warnings)
	refresh(t, svc)
	held := 6
	for _, r := range []*RunRecord{
		tallyRun("000000000a01", "ex-1111111", 0, 30, "passed", 1, func(r *RunRecord) { r.Level, r.Tier = 0, 0 }),
		tallyRun("000000000b01", "ex-1111111", 40, 70, "passed", 2, func(r *RunRecord) {
			r.Attempt, r.PRLevel, r.Level, r.Tier, r.PRURL, r.BehaviourLines = AttemptRound, 4, 2, 5, "https://github.com/o/api/pull/50", &held
		}),
		tallyRun("000000000c01", "ex-1111111", 80, 90, "passed", 3, func(r *RunRecord) { r.Level, r.Tier = 0, 0 }),
		tallyRun("00000000dd01", "ex-1111111", 100, 110, "", 0, nil),
		tallyRun("00000000dd02", "ex-1111111", 120, 130, "", 0, nil),
	} {
		if err := svc.WriteRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	pull := func(builder string, n int) (string, error) {
		return fmt.Sprintf("https://github.com/o/%s/pull/%d", builder, n), nil
	}
	head := func() string { return testutil.GitOut(t, svc.Store.Dir, "rev-parse", "HEAD") }
	file := func(rows ...string) *os.File {
		path := t.TempDir() + "/runs.csv"
		if err := os.WriteFile(path, []byte(rowsHeader+strings.Join(rows, "")), 0o644); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	good := []string{
		row("0b5c1c9e-6a53-4c5e-9a55-000000000a01", "3", "rerun", "3", "41", "120"),
		row("0b5c1c9e-6a53-4c5e-9a55-000000000b", "5", "round", "4", "51", "6"),
		row("0b5c1c9e-6a53-4c5e-9a55-000000000c01", "1", "fix", "", "", ""),
	}
	before := head()
	for name, c := range map[string]struct {
		rows []string
		says string
	}{
		"a row matching no record":  {append(slices.Clone(good), row("ffffffff", "2", "first", "", "", "")), "row 5: run ffffffff matches no run record of project p"},
		"a row matching two":        {append(slices.Clone(good), row("0b5c1c9e-6a53-4c5e-9a55-00000000dd", "2", "first", "", "", "")), "row 5: run 0b5c1c9e-6a53-4c5e-9a55-00000000dd matches 2 run records"},
		"a row that cannot be read": {append(slices.Clone(good), row("0b5c1c9e-6a53-4c5e-9a55-00000000dd01", "9", "first", "", "", "")), `row 5: risk_level "9" is not a whole number of 1 to 5`},
	} {
		_, err := svc.ImportRows(t.Context(), file(c.rows...), pull)
		var refused *RowsRefusedError
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), "nothing was written") || head() != before {
			t.Errorf("%s: %v", name, err)
		}
		if r, _ := svc.Store.ReadRun("0b5c1c9e-6a53-4c5e-9a55-000000000a01"); r.Level != 0 || len(r.Imported) != 0 {
			t.Errorf("%s: a refused import wrote %+v", name, r)
		}
	}

	rep, err := svc.ImportRows(t.Context(), file(good...), pull)
	if err != nil {
		t.Fatal(err)
	}
	if n := testutil.GitOut(t, svc.Store.Dir, "rev-list", "--count", before+"..HEAD"); n != "1" || rep.Written != 2 || rep.Rows != 3 {
		t.Errorf("the import: %s commits, %+v", n, rep)
	}
	a, _ := svc.Store.ReadRun("0b5c1c9e-6a53-4c5e-9a55-000000000a01")
	if a.Level != 3 || a.Tier != 3 || a.Attempt != AttemptAgain || a.PRURL != "https://github.com/o/api/pull/41" || a.BehaviourLines == nil || *a.BehaviourLines != 120 ||
		strings.Join(a.Imported, " ") != "level tier attempt pr_url behaviour_lines" {
		t.Errorf("a record read from version 1: %+v", a)
	}
	b, _ := svc.Store.ReadRun("0b5c1c9e-6a53-4c5e-9a55-000000000b01")
	if b.Level != 2 || b.PRLevel != 4 || b.Tier != 5 || b.PRURL != "https://github.com/o/api/pull/50" || *b.BehaviourLines != 6 || len(b.Imported) != 0 {
		t.Errorf("a record holding its fields: %+v", b)
	}
	kept := strings.Join(rep.Kept, "\n")
	for _, want := range []string{"its pr_level 4 is kept, and row 3 says risk_level 5", "its tier 5 is kept, and row 3 says 4", "its pull request 50 is kept, and row 3 says pr 51"} {
		if !strings.Contains(kept, want) {
			t.Errorf("the kept values named: %q, want %q", rep.Kept, want)
		}
	}
	if len(rep.Kept) != 3 {
		t.Errorf("kept: %q", rep.Kept)
	}
	c, _ := svc.Store.ReadRun("0b5c1c9e-6a53-4c5e-9a55-000000000c01")
	if c.Level != 1 || c.Attempt != AttemptFirst || strings.Join(c.Imported, " ") != "level fix" {
		t.Errorf("a fix row's record: %+v", c)
	}

	after := head()
	again, err := svc.ImportRows(t.Context(), file(good...), pull)
	if err != nil || again.Written != 0 || head() != after {
		t.Errorf("run again: %+v, %v", again, err)
	}
}

// The merges in the import: runs.csv's merged_commit column, which the
// Architect writes from main's history, is read where the header has it.
// A row's merge commit is written on its pull request's latest record, by
// pr_url and the newest started_at, where none of its records holds one, as
// the poll would have, named in its imported, its status and failure
// untouched; on a pull request whose URL the row's own pr gives in the same
// import too. A pull request whose record holds a merge commit keeps it, a
// row saying another named, and one saying the same changes nothing. A row
// naming a merge whose run is of no pull request, a cell that is no commit's
// ID, and two rows giving one pull request two merge commits each refuse the
// import whole; run again, it changes nothing. A file without the column
// imports as before (TestTheRowsImportIsAPersonsAndFillsEachRecordOnce, whose
// header has none).
func TestTheImportWritesTheOldMerges(t *testing.T) {
	t.Parallel()
	var warnings []string
	svc := gitService(t, testutil.BareRemote(t), "host-a", &warnings)
	refresh(t, svc)
	const m20, held, m21, m23 = "2020202020202020202020202020202020202020", "4545454545454545454545454545454545454545", "2121212121212121212121212121212121212121", "2323232323232323232323232323232323232323"
	url := func(n int) string { return fmt.Sprintf("https://github.com/o/api/pull/%d", n) }
	for _, r := range []*RunRecord{
		tallyRun("000000000a01", "ex-1111111", 0, 30, "passed", 1, func(r *RunRecord) { r.PRURL = url(20) }),
		tallyRun("000000000a02", "ex-1111111", 40, 50, "", 1, func(r *RunRecord) {
			r.Attempt, r.Round, r.PRURL = AttemptRound, 1, url(20)
			r.Status, r.SessionEnd, r.Failure = StatusFailed, SessionInterrupt, &RunFailure{Stage: "session", Reason: "the daemon stopped", Cause: CauseInterrupt}
		}),
		tallyRun("000000000b01", "ex-2222222", 0, 30, "passed", 1, func(r *RunRecord) {
			r.PRURL, r.Status, r.MergedCommit = url(21), StatusDone, held
		}),
		tallyRun("000000000c01", "ex-3333333", 0, 30, "passed", 1, func(r *RunRecord) {
			r.PRURL, r.Status, r.MergedCommit = url(22), StatusDone, m20
		}),
		tallyRun("000000000d01", "ex-4444444", 0, 30, "passed", 1, nil),
		tallyRun("000000000e01", "ex-5555555", 0, 30, "passed", 1, nil),
	} {
		if err := svc.WriteRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	pull := func(builder string, n int) (string, error) {
		return fmt.Sprintf("https://github.com/o/%s/pull/%d", builder, n), nil
	}
	head := func() string { return testutil.GitOut(t, svc.Store.Dir, "rev-parse", "HEAD") }
	header := strings.Join(append(slices.Clone(RowColumns), "merged_commit"), ",") + "\n"
	merged := func(run, pr, commit string) string {
		return strings.TrimSuffix(row(run, "", "", "", pr, ""), "\n") + "," + commit + "\n"
	}
	file := func(rows ...string) *os.File {
		path := t.TempDir() + "/runs.csv"
		if err := os.WriteFile(path, []byte(header+strings.Join(rows, "")), 0o644); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	good := []string{
		merged("0b5c1c9e-6a53-4c5e-9a55-000000000a01", "", m20),
		merged("0b5c1c9e-6a53-4c5e-9a55-000000000b01", "", m21),
		merged("0b5c1c9e-6a53-4c5e-9a55-000000000c01", "22", m20),
		merged("0b5c1c9e-6a53-4c5e-9a55-000000000d01", "23", m23),
	}
	before := head()
	for name, c := range map[string]struct {
		rows []string
		says string
	}{
		"a merge of a run of no pull request": {append(slices.Clone(good), merged("0b5c1c9e-6a53-4c5e-9a55-000000000e01", "", m23)),
			"row 6: merged_commit " + m23 + " names a merge, and run 0b5c1c9e-6a53-4c5e-9a55-000000000e01 is of no pull request"},
		"a cell that is no commit's ID": {append(slices.Clone(good), merged("0b5c1c9e-6a53-4c5e-9a55-000000000e01", "24", "abc123")), `row 6: merged_commit "abc123" is no commit's ID`},
		"two merges of one pull request": {append(slices.Clone(good), merged("0b5c1c9e-6a53-4c5e-9a55-000000000a02", "", m21)),
			"rows 2 and 6 give pull request " + url(20) + " two merge commits, " + m20 + " and " + m21},
	} {
		_, err := svc.ImportRows(t.Context(), file(c.rows...), pull)
		var refused *RowsRefusedError
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), c.says) || head() != before {
			t.Errorf("%s: %v", name, err)
		}
		if r, _ := svc.Store.ReadRun("0b5c1c9e-6a53-4c5e-9a55-000000000a02"); r.MergedCommit != "" || len(r.Imported) != 0 {
			t.Errorf("%s: a refused import wrote %+v", name, r)
		}
	}

	rep, err := svc.ImportRows(t.Context(), file(good...), pull)
	if err != nil {
		t.Fatal(err)
	}
	if n := testutil.GitOut(t, svc.Store.Dir, "rev-list", "--count", before+"..HEAD"); n != "1" || rep.Written != 2 || rep.Set["merged_commit"] != 2 || rep.Set["pr_url"] != 1 {
		t.Errorf("the import: %s commits, %+v", n, rep)
	}
	// Pull request 20's latest record takes its merge, its status and failure
	// as they were; its first record is not touched.
	first, _ := svc.Store.ReadRun("0b5c1c9e-6a53-4c5e-9a55-000000000a01")
	latest, _ := svc.Store.ReadRun("0b5c1c9e-6a53-4c5e-9a55-000000000a02")
	if first.MergedCommit != "" || len(first.Imported) != 0 {
		t.Errorf("pull request 20's first record: %+v", first)
	}
	if latest.MergedCommit != m20 || strings.Join(latest.Imported, " ") != "merged_commit" || latest.Status != StatusFailed || latest.Failure == nil || latest.Failure.Cause != CauseInterrupt {
		t.Errorf("pull request 20's latest record: %+v", latest)
	}
	if r, _ := svc.Store.ReadRun("0b5c1c9e-6a53-4c5e-9a55-000000000b01"); r.MergedCommit != held || len(r.Imported) != 0 {
		t.Errorf("a pull request holding its merge commit: %+v", r)
	}
	if r, _ := svc.Store.ReadRun("0b5c1c9e-6a53-4c5e-9a55-000000000c01"); r.MergedCommit != m20 || len(r.Imported) != 0 {
		t.Errorf("a pull request holding the row's merge commit: %+v", r)
	}
	if r, _ := svc.Store.ReadRun("0b5c1c9e-6a53-4c5e-9a55-000000000d01"); r.PRURL != url(23) || r.MergedCommit != m23 || strings.Join(r.Imported, " ") != "pr_url merged_commit" {
		t.Errorf("a pull request the row's pr gives: %+v", r)
	}
	if len(rep.Kept) != 1 || !strings.Contains(rep.Kept[0], "run 0b5c1c9e-6a53-4c5e-9a55-000000000b01: its merged_commit "+held+" is kept, and row 3 says "+m21) {
		t.Errorf("the kept values named: %q", rep.Kept)
	}

	after := head()
	again, err := svc.ImportRows(t.Context(), file(good...), pull)
	if err != nil || again.Written != 0 || head() != after {
		t.Errorf("run again: %+v, %v", again, err)
	}
}
