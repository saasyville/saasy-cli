package ticket

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// A run record, a ticket, and a pause are written at the version this binary
// writes, SchemaVersion (6 since the rounds counted by the ticket), each
// checked against its schema as it is written and as a rebuild reads it; a run
// record's shared fields sit at its top and the Builder's in its part; and a
// file of the version after it is refused, naming its version, as a binary at
// version 4 refuses a version 5 file.
func TestTheRecordsAreVersion2(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "at version 2"})
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10", Ticket: tk.ID, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(),
		BuilderPart: BuilderPart{Builder: "b", Branch: "agent/b/" + tk.ID, PRURL: "https://github.com/o/r/pull/7"}}
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Pause(t.Context(), "the migration"); err != nil {
		t.Fatal(err)
	}
	var run map[string]json.RawMessage
	raw, _ := os.ReadFile(svc.Store.RunPath(rec.RunID))
	if err := json.Unmarshal(raw, &run); err != nil {
		t.Fatal(err)
	}
	var part map[string]json.RawMessage
	_ = json.Unmarshal(run["builder"], &part)
	for _, key := range []string{"entry", "attempt", "started_at", "cost_usd", "turns", "machine"} {
		if run[key] == nil {
			t.Errorf("the record has no shared %s at its top:\n%s", key, raw)
		}
	}
	for _, key := range []string{"branch", "pr_url", "gate", "vendor", "model"} {
		if run[key] != nil {
			t.Errorf("the record holds %s at its top:\n%s", key, raw)
		}
	}
	if string(part["name"]) != `"b"` || part["branch"] == nil || part["pr_url"] == nil || part["gate"] == nil {
		t.Errorf("the Builder's part: %s", run["builder"])
	}
	at, next := fmt.Sprintf(`"schema_version": %d`, SchemaVersion), fmt.Sprintf(`"schema_version": %d`, SchemaVersion+1)
	for _, path := range []string{svc.Store.TicketPath(tk.ID), svc.Store.RunPath(rec.RunID), svc.Store.PausePath()} {
		if raw, _ := os.ReadFile(path); SchemaVersion != 6 || !strings.Contains(string(raw), at) {
			t.Errorf("%s is not at version %d:\n%s", path, SchemaVersion, raw)
		}
	}
	// Checked against its version's schema on write and on rebuild: a field
	// it does not have is refused both ways.
	bad := *rec
	bad.CostFrom = "a wallet"
	if err := svc.Store.WriteRun(&bad); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Errorf("a record its schema refuses: %v", err)
	}
	planted := strings.Replace(string(raw), `"builder": {`, `"builder": {"vendor": "claudecode", `, 1)
	if err := os.WriteFile(svc.Store.RunPath(rec.RunID), []byte(planted), 0o644); err != nil {
		t.Fatal(err)
	}
	invalid, err := svc.Index.Rebuild("p", "h", svc.Store)
	if err != nil || len(invalid) != 1 || !strings.Contains(invalid[0].Err, "schema") {
		t.Errorf("a rebuild over a record its schema refuses: %+v, %v", invalid, err)
	}
	// A version this binary does not know, each kind's, is refused naming it.
	for name, raw := range map[string]string{
		"a run record": strings.Replace(string(raw), at, next, 1),
		"a ticket":     `{"id": "ex-1234567", ` + next + `}`,
		"a pause":      `{` + next + `, "by": "mayor", "machine": "host-a", "at": "2026-10-28T09:00:00Z", "reason": "r"}`,
	} {
		_, rerr := ValidateRunJSON([]byte(raw))
		_, terr := ValidateTicketJSON([]byte(raw))
		_, perr := ValidatePauseJSON([]byte(raw))
		for _, err := range []error{rerr, terr, perr} {
			want := fmt.Sprintf("schema_version %d is not one this binary reads (1 to %d, the last the one it writes): a newer saasy wrote it, so install the saasy the project's other machines run", SchemaVersion+1, SchemaVersion)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s at version %d: %v", name, SchemaVersion+1, err)
			}
		}
	}
}

// Version 1's files, in the shapes today's records have, are read as the
// current version, through version 2's shapes: the Builder's fields in its
// part, vendor as the entry's harness and session_end's vendor as server,
// rate_limit as usage_after, the entry's model from model_ran where an alias
// was asked for, attempt round on a record with a round and first on another,
// the Builder's kind from the charter or code; a ticket's builder as its to; a
// pause unchanged.
func TestAVersion1RecordIsReadAsVersion2(t *testing.T) {
	t.Parallel()
	read := func(name string) []byte {
		raw, err := os.ReadFile(filepath.Join("testdata", "v1", name))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	round, err := validateRunJSON(read("run-round.json"), map[string]string{"example": "contracts"})
	if err != nil {
		t.Fatal(err)
	}
	want := RunEntry{Role: "builder", Kind: "contracts", Harness: "claudecode", Model: "claude-opus-5-5", Effort: "xhigh"}
	if round.RunEntry != want || round.ModelRan != "claude-opus-5-5" || round.Swapped || round.Attempt != AttemptRound {
		t.Errorf("the entry: %+v, model_ran %q, swapped %v, attempt %q", round.RunEntry, round.ModelRan, round.Swapped, round.Attempt)
	}
	if round.SessionEnd != SessionServer || round.UsageAfter == nil || round.UsageAfter.Status != "rejected" || round.UsageAfter.Named() == nil ||
		*round.UsageAfter.Named() != (UsageWindow{Name: "five_hour", Used: 1, ResetsAt: 1791700000}) || round.UsageBefore != nil {
		t.Errorf("the session's end and usage: %q, %+v", round.SessionEnd, round.UsageAfter)
	}
	part := round.BuilderPart
	if part.Builder != "example" || part.Branch != "agent/example/ex-3f9a1c2-add-a-thing" || part.Round != 2 || part.Continues == "" || part.ClaimedFrom != StatusChangesRequested ||
		part.Rule == nil || part.Declared != "cannot-complete" || len(part.Gate) != 1 || part.Gate[0].Mend != MendWork || part.DiffLines != 420 || part.MergedCommit == "" ||
		!part.Pushed || len(part.Uncommitted) != 1 || len(part.GateNotes) != 1 || part.PRURL == "" || part.VerifiedCommit == "" || part.ContinuedCommit == "" {
		t.Errorf("the Builder's part: %+v", part)
	}
	if !round.Unattended || round.CostUSD != 12.5 || round.Turns != 140 || round.APIRetries != 10 || len(round.Denials) != 1 || round.Limits == nil || round.Sources == nil || round.Versions["claude"] != "2.1.292" || round.Machine != "host-a" {
		t.Errorf("the shared fields: %+v", round)
	}
	first, err := ValidateRunJSON(read("run-first.json"))
	if err != nil || first.Attempt != AttemptFirst || first.Kind != "code" || first.Model != "claude-opus-5-5" || first.SessionEnd != SessionSuccess || first.UsageAfter != nil {
		t.Errorf("a first run with no charter's kind: %+v, %v", first, err)
	}
	// Written as it is read, it is at the current version, SchemaVersion, and
	// reads back the same.
	again, err := Encode(round)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := ValidateRunJSON(again); err != nil || back.Round != 2 || back.RunEntry != want {
		t.Errorf("a version 1 record written at the current version: %+v, %v\n%s", back, err, again)
	}
	tk, err := ValidateTicketJSON(read("ticket.json"))
	if err != nil || tk.To != "example" || tk.SchemaVersion != SchemaVersion || tk.Rounds != 2 || len(tk.Comments) != 1 {
		t.Errorf("a version 1 ticket: %+v, %v", tk, err)
	}
	pause, err := ValidatePauseJSON([]byte(`{"schema_version": 1, "by": "mayor", "machine": "host-b", "at": "2026-10-28T09:00:00Z", "reason": "the install"}`))
	if err != nil || pause.SchemaVersion != SchemaVersion || pause.By != "mayor" || pause.Reason != "the install" {
		t.Errorf("a version 1 pause: %+v, %v", pause, err)
	}
}

// The index keeps a version of its own, and one of another version, or of
// none (an older binary's), loses every table at its open, so that the next
// read rebuilds each project however its records commit stands; each
// generated column of runs is its record's JSON field; and two projects'
// tickets of one ID are both kept, a lookup by that ID or a prefix of it,
// with no project, asking which.
func TestTheIndexHasAVersionAndGeneratedColumns(t *testing.T) {
	t.Parallel()
	for name, version := range map[string]int{"an older version's": 1, "an index with no version": 0} {
		path := filepath.Join(t.TempDir(), "index.db")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TABLE tickets (id TEXT PRIMARY KEY, project TEXT, builder TEXT, json TEXT); CREATE TABLE meta (project TEXT PRIMARY KEY, head TEXT NOT NULL);
			INSERT INTO meta VALUES ('p', 'abc'); PRAGMA user_version = ` + fmt.Sprint(version)); err != nil {
			t.Fatal(err)
		}
		db.Close()
		ix, err := OpenIndex(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var v int
		head, herr := ix.Head("p")
		_ = ix.db.QueryRow("PRAGMA user_version").Scan(&v)
		if herr != nil || head != "" || v != IndexVersion {
			t.Errorf("%s: the head the next read compares with is %q (%v), the version %d", name, head, herr, v)
		}
		ix.Close()
	}

	svc := newTestService(t, "p")
	ended := svc.now().Add(time.Hour)
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10", Ticket: "ex-3f9a1c2", Project: "p", RunEntry: BuilderEntry("contracts", "codex", "gpt-6-astra", "max"), Attempt: AttemptAgain,
		Status: StatusInReview, CostUSD: 1.5, StartedAt: svc.now(), EndedAt: &ended, Machine: "host-a", BuilderPart: BuilderPart{Builder: "b", PRURL: "https://github.com/o/r/pull/93"}}
	rec.Normalize()
	if err := svc.Index.UpsertRun(rec); err != nil {
		t.Fatal(err)
	}
	var cols [16]sql.NullString
	if err := svc.Index.db.QueryRow(`SELECT ticket, role, kind, harness, model, effort, attempt, status, cost_usd, started_at, ended_at, account, server, machine, pr, project FROM runs`).
		Scan(&cols[0], &cols[1], &cols[2], &cols[3], &cols[4], &cols[5], &cols[6], &cols[7], &cols[8], &cols[9], &cols[10], &cols[11], &cols[12], &cols[13], &cols[14], &cols[15]); err != nil {
		t.Fatal(err)
	}
	// The start and the end in a form of fixed width since version 3, to the
	// millisecond, so that they sort as time.
	stamp := func(at time.Time) string { return at.UTC().Format("2006-01-02T15:04:05.000Z") }
	for i, want := range []string{"ex-3f9a1c2", "builder", "contracts", "codex", "gpt-6-astra", "max", "again", "in_review", "1.5", stamp(rec.StartedAt), stamp(ended), "", "", "host-a", "93", "p"} {
		if cols[i].String != want || cols[i].Valid != (want != "") {
			t.Errorf("column %d is %+v, its record's field %q", i, cols[i], want)
		}
	}
	// The time columns order as time: a start on the second, which the
	// record writes with no fraction, before one a tenth after it, which sorts
	// first as the record's text.
	second := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	for i, at := range []time.Time{second.Add(100 * time.Millisecond), second} {
		r := *rec
		r.RunID, r.StartedAt, r.EndedAt = fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e2%d", i), at, &at
		if err := svc.Index.UpsertRun(&r); err != nil {
			t.Fatal(err)
		}
	}
	for _, column := range []string{"started_at", "ended_at"} {
		var first string
		if err := svc.Index.db.QueryRow(`SELECT run_id FROM runs WHERE run_id LIKE '%7e2_' ORDER BY ` + column + ` LIMIT 1`).Scan(&first); err != nil || first != "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e21" {
			t.Errorf("ordered by %s, the first is %s, not the start on the second: %v", column, first, err)
		}
	}

	// A create draws again while any project holds its ID; another machine's
	// records can hold one all the same.
	mine := mustCreate(t, svc, Ticket{Title: "p's"})
	theirs := *mine
	theirs.Project, theirs.Title = "q", "q's"
	if err := svc.Index.Upsert(&theirs, false); err != nil {
		t.Fatal(err)
	}
	for _, project := range []string{"p", "q"} {
		if e, err := svc.Index.Get(project, mine.ID); err != nil || e.Ticket.Project != project {
			t.Errorf("project %s's ticket: %+v, %v", project, e, err)
		}
	}
	_, gerr := svc.Index.Get("", mine.ID)
	_, rerr := svc.Index.ResolveID("", mine.ID[:5])
	for name, err := range map[string]error{"the ID": gerr, "a prefix": rerr} {
		var both *ErrAmbiguous
		if !errors.As(err, &both) || !strings.Contains(err.Error(), "2 projects (p, q)") || !strings.Contains(err.Error(), "--project") {
			t.Errorf("a lookup by %s alone: %v", name, err)
		}
	}
}

// Version 2's schema takes a record's account, its name and kind, and its
// server, and a record with neither, as every one before them; it refuses an
// account that holds more than its name and kind, the vendor's account ID or
// email, and a server it does not know; the index's account and server columns
// are the record's. The runners' halves are run's test of this name.
func TestEveryRowNamesItsAccountAndServer(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e30", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(),
		Project: "p", SchemaVersion: SchemaVersion, Account: &RunAccount{Name: "claude", Kind: "claude"}, Server: "anthropic", Machine: "host-a", BuilderPart: BuilderPart{Builder: "b"}}
	rec.Normalize()
	raw, err := Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := ValidateRunJSON(raw); err != nil || *back.Account != (RunAccount{Name: "claude", Kind: "claude"}) || back.Server != "anthropic" {
		t.Errorf("a record naming its account and server: %+v, %v", back, err)
	}
	without := strings.NewReplacer(`"account": {`+"\n"+`    "name": "claude",`+"\n"+`    "kind": "claude"`+"\n"+`  },`, "", `"server": "anthropic",`, "").Replace(string(raw))
	if strings.Contains(without, "anthropic") {
		t.Fatalf("the record's text is not as the test reads it:\n%s", raw)
	}
	if back, err := ValidateRunJSON([]byte(without)); err != nil || back.Account != nil || back.Server != "" {
		t.Errorf("a record naming neither: %+v, %v", back, err)
	}
	for name, text := range map[string]string{
		"the vendor's account ID":   strings.Replace(string(raw), `"kind": "claude"`, `"kind": "claude", "id": "acct-5f1e"`, 1),
		"an email":                  strings.Replace(string(raw), `"kind": "claude"`, `"kind": "claude", "email": "mayor@example.com"`, 1),
		"no kind":                   strings.Replace(string(raw), `"kind": "claude"`, `"kinds": "claude"`, 1),
		"a server it does not know": strings.Replace(string(raw), `"server": "anthropic"`, `"server": "google"`, 1),
	} {
		if _, err := ValidateRunJSON([]byte(text)); err == nil || !strings.Contains(err.Error(), "schema") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := svc.Index.UpsertRun(rec); err != nil {
		t.Fatal(err)
	}
	var account, server string
	if err := svc.Index.db.QueryRow(`SELECT account, server FROM runs WHERE run_id = ?`, rec.RunID).Scan(&account, &server); err != nil || account != "claude" || server != "anthropic" {
		t.Errorf("the index's columns: %q, %q, %v", account, server, err)
	}
}

// A run on a subscription account, Claude Code's own login in the account's
// folder, writes its record through the store, and the store reads it back
// with the account's kind. The gate-again's read of this machine's copy is
// run's test of this name.
func TestARunRecordNamesASubscriptionAccount(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e31", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(),
		Account: &RunAccount{Name: "plan", Kind: "subscription"}, Server: "anthropic", BuilderPart: BuilderPart{Builder: "b"}}
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatalf("a record on a subscription account is refused: %v", err)
	}
	back, err := svc.Store.ReadRun(rec.RunID)
	if err != nil || back.Account == nil || *back.Account != (RunAccount{Name: "plan", Kind: "subscription"}) {
		t.Errorf("read back: %+v, %v", back, err)
	}
}

// A run whose launch found its subscription account's folder holding what
// Claude Code does not write there, beside the vendor's refused login, writes
// both, login_folder and api_error, through the store, which reads them back.
func TestARunRecordKeepsTheFolderFinding(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e32", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(),
		Account: &RunAccount{Name: "plan", Kind: "subscription"}, Server: "anthropic", BuilderPart: BuilderPart{Builder: "b"}, APIError: "authentication_failed", LoginFolder: true}
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatalf("a record with the folder's finding is refused: %v", err)
	}
	back, err := svc.Store.ReadRun(rec.RunID)
	if err != nil || !back.LoginFolder || back.APIError != "authentication_failed" {
		t.Errorf("read back: %+v, %v", back, err)
	}
}

// A version 6 record takes, in place, a declared run's question and the
// Builder's statements report, written through the store and read back; the
// read refuses a question with no declared reason, one past its bound, a
// statement reported with tests and a state, or with neither, and a key of
// the question's the schema does not hold.
func TestARunRecordKeepsTheQuestionAndTheStatementsReport(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e33", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(),
		BuilderPart: BuilderPart{Builder: "b", Declared: "spec-question", Question: &RunQuestion{Statement: "EXA-3", Text: "Which of the two ends does it mean?"},
			Statements: []RunStatement{{ID: "EXA-3", Tests: []string{"internal/run TestAThing"}}, {ID: "EXA-candidate-1", State: StatementNotBuilt, Why: "waits for the answer"}}}}
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatalf("a record with a question and a report is refused: %v", err)
	}
	back, err := svc.Store.ReadRun(rec.RunID)
	if err != nil || back.Question == nil || *back.Question != *rec.Question || len(back.Statements) != 2 || back.Statements[1].State != StatementNotBuilt {
		t.Errorf("read back: %+v, %v", back, err)
	}
	raw, err := json.Marshal(back)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, old, new string }{
		{"a question with no declared reason", `"declared":"spec-question",`, ""},
		{"a question past its bound", `"text":"Which of the two ends does it mean?"`, `"text":"` + strings.Repeat("q", MaxQuestion+1) + `"`},
		{"a statement with tests and a state", `"tests":["internal/run TestAThing"]`, `"tests":["internal/run TestAThing"],"state":"not-built","why":"x"`},
		{"a statement with neither", `,"state":"not-built","why":"waits for the answer"`, ""},
		{"a key the question does not hold", `"statement":"EXA-3"`, `"statement":"EXA-3","asked":true`},
	} {
		changed := strings.Replace(string(raw), c.old, c.new, 1)
		if changed == string(raw) {
			t.Fatalf("%s: the record holds no %s", c.name, c.old)
		}
		if _, err := ValidateRunJSON([]byte(changed)); err == nil {
			t.Errorf("%s is read", c.name)
		}
	}
}

// The session's ends a record's Validate takes (sessionEnds) are the version
// 2 schema's enum, in its order, so that neither takes an end the other
// refuses.
func TestTheSessionsEndsAreTheSchemas(t *testing.T) {
	t.Parallel()
	raw, err := schemaFS.ReadFile("schema/run.v2.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct {
			SessionEnd struct {
				Enum []string `json:"enum"`
			} `json:"session_end"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil || strings.Join(schema.Properties.SessionEnd.Enum, " ") != strings.Join(sessionEnds, " ") {
		t.Errorf("the schema's session_end %v is not the record's %v: %v", schema.Properties.SessionEnd.Enum, sessionEnds, err)
	}
}

// A run record of the version written now holding session_time_limit, the
// session's own time limit, is taken by Validate, written against its schema,
// read back, and indexed, as one holding stopped still is, each as it was
// written; version 1's own list of ends takes no session_time_limit.
func TestARecordHoldsTheSessionsOwnTimeLimitBesideAStop(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "two ends"})
	ends := map[string]string{"0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e11": SessionOwnTimeLimit, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12": SessionStopped}
	for id, end := range ends {
		rec := &RunRecord{RunID: id, SchemaVersion: SchemaVersion, Project: "p", Ticket: tk.ID, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(), Status: StatusBlocked, SessionEnd: end,
			BuilderPart: BuilderPart{Builder: "b", Branch: "agent/b/" + tk.ID, VerifiedCommit: strings.Repeat("a", 40), Pushed: true}}
		if err := rec.Validate(); err != nil {
			t.Errorf("%s: %v", end, err)
		}
		if err := svc.WriteRun(t.Context(), rec); err != nil {
			t.Fatalf("%s: %v", end, err)
		}
		raw, err := os.ReadFile(svc.Store.RunPath(id))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := ValidateRunJSON(raw); err != nil || got.SessionEnd != end || got.SchemaVersion != SchemaVersion {
			t.Errorf("%s read back: %+v, %v", end, got, err)
		}
	}
	if invalid, err := svc.Index.Rebuild("p", "h", svc.Store); err != nil || len(invalid) != 0 {
		t.Fatalf("the rebuild: %+v, %v", invalid, err)
	}
	conn, err := svc.Index.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for id, end := range ends {
		var indexed string
		if err := conn.QueryRowContext(t.Context(), `SELECT json_extract(json, '$.session_end') FROM runs WHERE run_id = ?`, id).Scan(&indexed); err != nil || indexed != end {
			t.Errorf("%s indexed as %q: %v", end, indexed, err)
		}
	}
	old := `{"run_id": "r", "schema_version": 1, "project": "p", "ticket": "ex-1234567", "builder": "b", "vendor": "claudecode", "status": "failed", "failure": {"stage": "collect", "reason": "x"}, "session_end": "session_time_limit", "started_at": "2026-10-15T09:00:00Z", "gate": [], "cost_usd": 0, "turns": 0, "machine": "host-a"}`
	if _, err := ValidateRunJSON([]byte(old)); err == nil {
		t.Error("a version 1 record holding session_time_limit was taken")
	}
	if _, err := ValidateRunJSON([]byte(strings.Replace(old, "session_time_limit", SessionStopped, 1))); err != nil {
		t.Errorf("a version 1 record holding stopped: %v", err)
	}
}

// Who a ticket is for is its to, --to on create, update, list, and ready,
// and the old --builder on each is refused before anything is read, naming
// --to; a note goes to the architect or the chief by it. The bridge's half
// is the bridge package's test of this name.
func TestATicketIsForSomeone(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{
		"create": {"create", "--builder", "b", "--title", "t"},
		"update": {"update", "ex-1234567", "--builder", "b"},
		"list":   {"list", "--builder", "b"},
		"ready":  {"ready", "--builder", "b"},
	} {
		root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
		RegisterCommands(root, &cli.Output{Stdout: io.Discard, Stderr: io.Discard})
		cmd, _, _ := root.Find([]string{"ticket", name})
		if f := cmd.Flags().Lookup("to"); f == nil || f.Hidden {
			t.Errorf("%s has no --to: %+v", name, f)
		}
		root.SetArgs(append([]string{"ticket"}, args...))
		if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "--builder is renamed --to") {
			t.Errorf("%s --builder: %v", name, err)
		}
	}
	svc := newTestService(t, "p")
	for _, to := range []string{"architect", "chief", "c"} {
		if n, err := svc.Create(t.Context(), Ticket{Type: TypeNote, To: to, Title: "a note"}); err != nil || n.To != to {
			t.Errorf("a note to %s: %+v, %v", to, n, err)
		}
	}
	if notes, err := svc.Index.List(Filter{Project: "p", To: "chief"}); err != nil || len(notes) != 1 {
		t.Errorf("the tickets for the Chief: %d, %v", len(notes), err)
	}
}

// A ticket's --model names an exact model ID of its Builder's harness; an
// alias is refused at filing and at scheduling, naming it, and an exact ID is
// taken. An update of it is TestModelsAreExactIDsAtUpdate, through the
// command, since an update row here once called the model check itself and
// held nothing of the command's. The charter's check and the claim's are
// config's, charter's, and runner's tests of this name.
func TestModelsAreExactIDs(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	svc.Harnesses = map[string]string{"b": "claudecode"}
	if _, err := svc.Create(t.Context(), Ticket{To: "b", Title: "an alias", Model: "Opus[1m]"}); err == nil || !strings.Contains(err.Error(), `model "Opus[1m]" is an alias`) {
		t.Errorf("an alias at filing: %v", err)
	}
	tk, err := svc.Create(t.Context(), Ticket{To: "b", Title: "an exact ID", Model: "claude-opus-5-5", Status: StatusBacklog})
	if err != nil {
		t.Fatal(err)
	}
	// One filed before the rule, as a person's hand edit leaves one.
	tk.Model = "sonnet"
	if err := svc.Store.WriteTicket(tk); err != nil {
		t.Fatal(err)
	}
	if err := svc.Index.Upsert(tk, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Schedule(t.Context(), tk.ID); err == nil || !strings.Contains(err.Error(), `model "sonnet" is an alias`) {
		t.Errorf("an alias at scheduling: %v", err)
	}
}
