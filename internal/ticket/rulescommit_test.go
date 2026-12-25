package ticket

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"
)

// A current record takes, in place, the studio's commit its run's rules were
// read at, written through the store and read back, by a real run and by a
// shadow; the read refuses a value that is no commit's ID; and a record without
// it is read as before, holding none.
func TestARunRecordKeepsTheCommitOfItsRules(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e35", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(),
		RulesCommit: headA, BuilderPart: BuilderPart{Builder: "b"}}
	shadow := *rec
	shadow.RunID, shadow.Attempt, shadow.Builder, shadow.ShadowOf = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e36", AttemptShadow, "c", rec.RunID
	for _, r := range []*RunRecord{rec, &shadow} {
		if err := svc.WriteRun(t.Context(), r); err != nil {
			t.Fatalf("a record with its rules' commit is refused: %v", err)
		}
		if back, err := svc.Store.ReadRun(r.RunID); err != nil || back.RulesCommit != headA {
			t.Errorf("read back: %+v, %v", back, err)
		}
	}
	back, err := svc.Store.ReadRun(rec.RunID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(back)
	if err != nil {
		t.Fatal(err)
	}
	held := `"rules_commit":"` + headA + `",`
	if !strings.Contains(string(raw), held) {
		t.Fatalf("the record holds no %s: %s", held, raw)
	}
	for name, value := range map[string]string{
		"no value":            `""`,
		"a short ID":          `"` + headA[:12] + `"`,
		"an ID in capitals":   `"` + strings.ToUpper(headA) + `"`,
		"a branch's name":     `"main"`,
		"what is no string":   `7`,
		"an ID and a newline": `"` + headA + `\n"`,
	} {
		changed := strings.Replace(string(raw), held, `"rules_commit":`+value+`,`, 1)
		if _, err := ValidateRunJSON([]byte(changed)); err == nil {
			t.Errorf("%s is read as the rules' commit", name)
		}
	}
	bad := *rec
	bad.RulesCommit = "main"
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "rules_commit") {
		t.Errorf("a record to be written with no commit's ID: %v", err)
	}
	bare := strings.Replace(string(raw), held, "", 1)
	if r, err := ValidateRunJSON([]byte(bare)); err != nil || r.RulesCommit != "" {
		t.Errorf("a record without it: %+v, %v", r, err)
	}
}

// Nothing is worked out from the commit of a run's rules: the pull requests'
// view and the shadows' view, its skew among them, say the same of the same
// runs with it and without it, though a shadow's is not its real run's; and an
// exported row shows it as the record's own field and is otherwise the same.
func TestNoViewOrSkewReadsTheCommitOfARunsRules(t *testing.T) {
	noResultOf(t)
	said := func(name, real, shadow string) (views string, rows []map[string]string) {
		t.Helper()
		svc := newTestService(t, "p")
		tk := &Ticket{ID: "ex-3f9a1c2", SchemaVersion: SchemaVersion, Project: "p", To: "api", Type: TypeTask, Status: StatusInReview, Priority: 2,
			Title: "one", Shadow: "web", Author: "a", Machine: "host-a", CreatedAt: svc.now(), UpdatedAt: svc.now(), Version: 1}
		if err := svc.Store.WriteTicket(tk); err != nil {
			t.Fatal(err)
		}
		for _, r := range []*RunRecord{
			tallyRun("000000000a01", tk.ID, 0, 30, "passed", 1, func(r *RunRecord) {
				r.PRURL, r.VerifiedCommit, r.RulesCommit = "https://github.com/o/api/pull/7", headA, real
			}),
			tallyRun("000000000a02", tk.ID, 5, 25, "passed", 3, func(r *RunRecord) {
				r.Attempt, r.ShadowOf, r.Builder, r.Status = AttemptShadow, "0b5c1c9e-6a53-4c5e-9a55-000000000a01", "web", StatusDone
				r.InputsDigestEnd, r.RulesCommit = digestA, shadow
			}),
		} {
			if err := svc.Store.WriteRun(r); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if _, err := svc.Index.Rebuild("p", headB, svc.Store); err != nil {
			t.Fatal(err)
		}
		for _, view := range []string{"pull_requests", "shadows"} {
			got, err := svc.Index.db.Query("SELECT * FROM " + view)
			if err != nil {
				t.Fatal(err)
			}
			cols, err := got.Columns()
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for ; got.Next(); n++ {
				cells := make([]any, len(cols))
				at := make([]any, len(cols))
				for i := range cells {
					at[i] = &cells[i]
				}
				if err := got.Scan(at...); err != nil {
					t.Fatal(err)
				}
				views += view + ": " + fmt.Sprintf("%v %v\n", cols, cells)
			}
			if err := got.Err(); err != nil || n != 1 {
				t.Fatalf("%s: %d rows of %s, %v", name, n, view, err)
			}
		}
		var out bytes.Buffer
		if err := svc.ExportRows(&out, false); err != nil {
			t.Fatal(err)
		}
		table, err := csv.NewReader(&out).ReadAll()
		if err != nil || len(table) != 3 {
			t.Fatalf("%s: the export's %d lines, %v", name, len(table), err)
		}
		for _, line := range table[1:] {
			row := map[string]string{}
			for i, col := range table[0] {
				row[col] = line[i]
			}
			rows = append(rows, row)
		}
		return views, rows
	}
	without, bare := said("without it", "", "")
	with, full := said("with it", headA, headB)
	if with != without {
		t.Errorf("the views read the rules' commit:\n%s\nand without it\n%s", with, without)
	}
	shown := map[string]string{}
	for i, row := range full {
		shown[row["run_id"]] = row["rules_commit"]
		for col, cell := range row {
			if col != "rules_commit" && cell != bare[i][col] {
				t.Errorf("the export's %s is %q with the rules' commit and %q without it", col, cell, bare[i][col])
			}
		}
	}
	// Each run's own, the real run's and its shadow's.
	if want := map[string]string{"0b5c1c9e-6a53-4c5e-9a55-000000000a01": headA, "0b5c1c9e-6a53-4c5e-9a55-000000000a02": headB}; !maps.Equal(shown, want) {
		t.Errorf("the export shows the rules' commits as %q, want %q", shown, want)
	}
}
