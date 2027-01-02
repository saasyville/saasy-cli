package ticket

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
)

// claude is the entry of a Builder's run on Claude Code that the tests'
// records carry.
var claude = BuilderEntry("", config.VendorClaudeCode, "", "")

func validTicket() Ticket {
	now := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	return Ticket{
		ID: "ex-0123abc", SchemaVersion: SchemaVersion, Project: "p", To: "b",
		Type: TypeTask, Status: StatusReady, Priority: PriorityNormal, Title: "t",
		Version: 1, Author: "a", Machine: "m", CreatedAt: now, UpdatedAt: now,
	}
}

func TestNewIDShape(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		id, err := NewID("sv")
		if err != nil {
			t.Fatal(err)
		}
		if !ValidID(id) || !strings.HasPrefix(id, "sv-") || len(id) != len("sv-")+7 {
			t.Fatalf("bad id %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate id %q in 100 draws", id)
		}
		seen[id] = true
	}
}

func TestValidateRejects(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate func(*Ticket)
		want   string
	}{
		{"bad id", func(x *Ticket) { x.ID = "sv-12" }, "not <prefix>-<7 hex>"},
		{"schema version", func(x *Ticket) { x.SchemaVersion = 9 }, "schema_version"},
		{"no to", func(x *Ticket) { x.To = "" }, "to are required"},
		{"bad type", func(x *Ticket) { x.Type = "bug" }, "type"},
		{"status for type", func(x *Ticket) { x.Type = TypeNote; x.Status = StatusReady }, "not valid for a note"},
		{"priority", func(x *Ticket) { x.Priority = 4 }, "priority"},
		{"title", func(x *Ticket) { x.Title = "  " }, "title"},
		{"title with a NUL", func(x *Ticket) { x.Title = "a\x00b" }, "does not print"},
		// What shows as nothing though Go prints it (cli.Unseen).
		{"title with a Hangul filler", func(x *Ticket) { x.Title = "a\xe3\x85\xa4b" }, "does not print"},
		{"title with a variation selector", func(x *Ticket) { x.Title = "a\xef\xb8\x8fb" }, "does not print"},
		{"title with the blank Braille pattern", func(x *Ticket) { x.Title = "a\xe2\xa0\x80b" }, "does not print"},
		{"title with a line break", func(x *Ticket) { x.Title = "a\nb" }, "does not print"},
		{"title with an escape", func(x *Ticket) { x.Title = "a\x1b[31mb" }, "does not print"},
		{"dep shape", func(x *Ticket) { x.DependsOn = []string{"nope"} }, "depends_on"},
		{"self dep", func(x *Ticket) { x.DependsOn = []string{x.ID} }, "itself"},
		{"version", func(x *Ticket) { x.Version = 0 }, "version"},
		// An access request is a note with all four fields.
		{"request on a task", func(x *Ticket) {
			x.Request = &AccessRequest{Command: "c", Denial: "d", Purpose: "p", Rule: "r"}
		}, "an access request is a note"},
		{"request missing its rule", func(x *Ticket) {
			x.Type, x.Status = TypeNote, StatusOpen
			x.Request = &AccessRequest{Command: "c", Denial: "d", Purpose: "p", Rule: " "}
		}, "needs its rule"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			x := validTicket()
			c.mutate(&x)
			err := x.Validate()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want error containing %q, got %v", c.want, err)
			}
		})
	}
	x := validTicket()
	if err := x.Validate(); err != nil {
		t.Fatalf("baseline should validate: %v", err)
	}
}

// The schema takes run and request, and refuses them half filled.
func TestSchemaTakesRunAndRequest(t *testing.T) {
	t.Parallel()
	x := validTicket()
	x.Type, x.Status, x.To, x.Urgent = TypeNote, StatusOpen, "architect", true
	x.Run = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10"
	x.Request = &AccessRequest{Command: "go generate ./...", Denial: "not allowed", Purpose: "regenerate the API client", Rule: "Bash(go generate:*)"}
	x.Comments = []Comment{{Author: "builder:api", At: x.CreatedAt, Text: "filed", Run: x.Run}}
	x.Normalize()
	raw, err := Encode(&x)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ValidateTicketJSON(raw)
	if err != nil {
		t.Fatalf("a note with run and request should pass the schema: %v", err)
	}
	if back.Run != x.Run || back.Request == nil || back.Request.Rule != "Bash(go generate:*)" || back.Comments[0].Run != x.Run {
		t.Errorf("run and request did not round-trip: %+v", back)
	}
	for name, broken := range map[string][]byte{
		"a request missing a field":   bytes.Replace(raw, []byte(`"rule": "Bash(go generate:*)"`), []byte(`"rule": ""`), 1),
		"a request with an extra key": bytes.Replace(raw, []byte(`"command":`), []byte(`"ticket": "ex-0000000", "command":`), 1),
		"an empty run":                bytes.Replace(raw, []byte(`"run": "`+x.Run+`"`), []byte(`"run": ""`), 1),
	} {
		if _, err := ValidateTicketJSON(broken); err == nil {
			t.Errorf("%s must fail the schema", name)
		}
	}
	// A ticket written before these fields existed is still valid: both are
	// optional and the version did not move.
	old := validTicket()
	old.Normalize()
	rawOld, _ := Encode(&old)
	if _, err := ValidateTicketJSON(rawOld); err != nil || old.SchemaVersion != SchemaVersion {
		t.Errorf("a ticket without run or request must still validate at schema version %d: %v", SchemaVersion, err)
	}
}

// A run record takes session_end, one of the eight ends, last_message, and
// refused_commit, a commit's ID never beside verified_commit; one written
// before them reads as before.
func TestTheRecordTakesSessionEndLastMessageAndRefusedCommit(t *testing.T) {
	t.Parallel()
	old := `{"run_id": "r", "schema_version": 1, "project": "p", "ticket": "ex-1234567", "builder": "b", "vendor": "claudecode", "status": "failed", "failure": {"stage": "collect", "reason": "x"}, "started_at": "2026-10-15T09:00:00Z", "gate": [], "cost_usd": 0, "turns": 0, "machine": "host-a"}`
	if got, err := ValidateRunJSON([]byte(old)); err != nil || got.SessionEnd != "" || got.LastMessage != "" || got.RefusedCommit != "" {
		t.Errorf("a record written before the fields: %+v, %v", got, err)
	}
	refused := strings.Replace(old, `"started_at"`, `"session_end": "cap", "last_message": "out of budget\nhalfway", "refused_commit": "`+strings.Repeat("c", 40)+`", "started_at"`, 1)
	if got, err := ValidateRunJSON([]byte(refused)); err != nil || got.SessionEnd != SessionCap || got.LastMessage != "out of budget\nhalfway" || got.RefusedCommit != strings.Repeat("c", 40) {
		t.Errorf("a record with the fields: %+v, %v", got, err)
	}
	// Version 1's eight ends, its vendor read as server.
	for _, end := range []string{"success", "declared", "cap", "time_limit", "stopped", "untrusted", "vendor", "interrupt"} {
		if _, err := ValidateRunJSON([]byte(strings.Replace(refused, `"cap"`, `"`+end+`"`, 1))); err != nil {
			t.Errorf("session_end %s: %v", end, err)
		}
	}
	for name, bad := range map[string]string{
		"an end of no name":        strings.Replace(refused, `"cap"`, `"budget"`, 1),
		"a refused tip not an ID":  strings.Replace(refused, strings.Repeat("c", 40), "HEAD", 1),
		"refused beside verified":  strings.Replace(refused, `"started_at"`, `"verified_commit": "`+strings.Repeat("d", 40)+`", "started_at"`, 1),
		"last_message not as text": strings.Replace(refused, `"out of budget\nhalfway"`, `7`, 1),
	} {
		if _, err := ValidateRunJSON([]byte(bad)); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	rec := RunRecord{RunID: "r", SchemaVersion: SchemaVersion, Ticket: "ex-1234567", Project: "p", RunEntry: claude, Attempt: AttemptFirst, BuilderPart: BuilderPart{Builder: "b", VerifiedCommit: strings.Repeat("d", 40), RefusedCommit: strings.Repeat("c", 40)}}
	if err := rec.Validate(); err == nil || !strings.Contains(err.Error(), "refused_commit") {
		t.Errorf("Validate of a record with both commits: %v", err)
	}
}

// A run record's gate entry takes mend, who can mend a failed check, one of
// the three, on a failed check alone; a record written before it, a failed
// check naming none, reads as before.
func TestTheRecordsGateTakesMendOnAFailedCheckAlone(t *testing.T) {
	t.Parallel()
	rec := func(gate string) string {
		return `{"run_id": "r", "schema_version": 1, "project": "p", "ticket": "ex-1234567", "builder": "b", "vendor": "claudecode", "status": "failed", "failure": {"stage": "gate", "reason": "x"}, "started_at": "2026-10-18T09:00:00Z", "gate": [` + gate + `], "cost_usd": 0, "turns": 0, "machine": "host-a"}`
	}
	if got, err := ValidateRunJSON([]byte(rec(`{"check": "lint", "passed": false}`))); err != nil || got.Gate[0].Mend != "" {
		t.Errorf("a failed check from before the mark: %+v, %v", got, err)
	}
	for _, mend := range mends {
		got, err := ValidateRunJSON([]byte(rec(`{"check": "test", "passed": true}, {"check": "lint", "passed": false, "mend": "` + mend + `"}`)))
		if err != nil || got.Gate[1].Mend != mend || got.Gate[0].Mend != "" {
			t.Errorf("a failed check mended by %s: %+v, %v", mend, got, err)
		}
	}
	for name, bad := range map[string]string{
		"a mend on a passed check": rec(`{"check": "lint", "passed": true, "mend": "work"}`),
		"a mend of no name":        rec(`{"check": "lint", "passed": false, "mend": "builder"}`),
		"a mend not as text":       rec(`{"check": "lint", "passed": false, "mend": 1}`),
	} {
		if _, err := ValidateRunJSON([]byte(bad)); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	base := RunRecord{RunID: "r", SchemaVersion: SchemaVersion, Ticket: "ex-1234567", Project: "p", RunEntry: claude, Attempt: AttemptFirst, BuilderPart: BuilderPart{Builder: "b"}}
	for name, g := range map[string]GateResult{
		"passed":     {Check: "lint", Passed: true, Mend: MendWork},
		"another":    {Check: "lint", Mend: "anyone"},
		"capitalled": {Check: "lint", Mend: "Mayor"},
	} {
		r := base
		r.Gate = []GateResult{g}
		if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "mend") {
			t.Errorf("Validate of a gate entry %s: %v", name, err)
		}
	}
	for _, mend := range mends {
		r := base
		r.Gate = []GateResult{{Check: "lint", Mend: mend}}
		if err := r.Validate(); err != nil {
			t.Errorf("Validate of a failed check mended by %s: %v", mend, err)
		}
	}
}

// A task takes tests_for_existing_code, false when absent, as a ticket
// written before it reads; a note or a dispute takes none; and it is a
// person's, set on the command line by create and update, whose help says so
// and asks for the reason in the body.
func TestTheTestsForExistingCodeIsAPersonsFieldOfATask(t *testing.T) {
	t.Parallel()
	x := validTicket()
	x.TestsForExistingCode = true
	x.Normalize()
	raw, err := Encode(&x)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ValidateTicketJSON(raw)
	if err != nil || !back.TestsForExistingCode || !bytes.Contains(raw, []byte(`"tests_for_existing_code": true`)) {
		t.Errorf("a task that says its tests are for code that exists: %s, %v", raw, err)
	}
	old := validTicket()
	old.Normalize()
	rawOld, _ := Encode(&old)
	if back, err := ValidateTicketJSON(rawOld); err != nil || back.TestsForExistingCode || bytes.Contains(rawOld, []byte("tests_for_existing_code")) {
		t.Errorf("a ticket without the field: %s, %v", rawOld, err)
	}
	if _, err := ValidateTicketJSON(bytes.Replace(raw, []byte(`"tests_for_existing_code": true`), []byte(`"tests_for_existing_code": "yes"`), 1)); err == nil {
		t.Error("a field that is no boolean was taken")
	}
	note := validTicket()
	note.Type, note.Status, note.TestsForExistingCode = TypeNote, StatusOpen, true
	if err := note.Validate(); err == nil || !strings.Contains(err.Error(), "tests_for_existing_code") {
		t.Errorf("a note with the field: %v", err)
	}

	project := ""
	create, update := newCreateCmd(&cli.Output{}, &project).Flags(), newUpdateCmd(&cli.Output{}, &project).Flags()
	for _, name := range []string{"tests-for-existing-code", "no-tests-for-existing-code"} {
		if f := update.Lookup(name); f == nil || f.Value.Type() != "bool" {
			t.Errorf("update --%s: %+v", name, f)
		}
	}
	if f := create.Lookup("tests-for-existing-code"); f == nil || f.Value.Type() != "bool" {
		t.Errorf("create --tests-for-existing-code: %+v", f)
	}
	if usage := update.Lookup("tests-for-existing-code").Usage; !strings.Contains(usage, "A person's field, never the bridge's") || !strings.Contains(usage, "say why in the body") {
		t.Errorf("the help: %q", usage)
	}
}

// Wherever saasy says what tests_for_existing_code means, it says that the
// ticket's tests are for code that exists and that nothing before the merge
// goes by it, and names no check of the gate's: in the help of the flags that
// set and clear it, in what `ticket get` prints, and in what a refusal of the
// Architect's records says the field says.
func TestTheWordsOfTestsForExistingCodeSayNothingBeforeTheMergeGoesByIt(t *testing.T) {
	t.Parallel()
	project := ""
	create, update := newCreateCmd(&cli.Output{}, &project).Flags(), newUpdateCmd(&cli.Output{}, &project).Flags()
	var shown bytes.Buffer
	printTicket(&shown, cli.Palette{}, &Ticket{ID: "ex-0123abc", Type: TypeTask, Status: StatusReady, TestsForExistingCode: true}, nil, nil)
	var line string
	for _, l := range strings.Split(shown.String(), "\n") {
		if strings.Contains(l, "tests_for_existing_code") {
			line = l
		}
	}
	for where, words := range map[string]string{
		"create --tests-for-existing-code":    create.Lookup("tests-for-existing-code").Usage,
		"update --tests-for-existing-code":    update.Lookup("tests-for-existing-code").Usage,
		"update --no-tests-for-existing-code": update.Lookup("no-tests-for-existing-code").Usage,
		"ticket get":                          line,
		"a refusal of the records":            whyPersons["tests_for_existing_code"],
	} {
		if !strings.Contains(words, "for code that exists") || !strings.Contains(strings.ToLower(words), "nothing before the merge goes by") || strings.Contains(words, "anti-cheat") {
			t.Errorf("%s says %q", where, words)
		}
	}
}

// The acceptance field is no longer written or required: a ticket written now
// has no acceptance key and passes the schema; an old record holding one is
// read, validated, exported, imported, and written back with it as written,
// an empty list among it; `ticket get` shows it as kept from before and not
// counted; and neither create nor update takes --acceptance. Preflight's
// refusal of a ticket whose criteria are in the field alone is run's
// TestPreflightRefusesATaskWithNoAcceptanceCriteria.
func TestTheAcceptanceFieldIsKeptFromBeforeAndNoLongerWritten(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	fresh := mustCreate(t, svc, Ticket{Title: "new", Body: "## Acceptance\n\n- it works\n"})
	raw, err := os.ReadFile(svc.Store.TicketPath(fresh.ID))
	if err != nil || bytes.Contains(raw, []byte(`"acceptance"`)) {
		t.Fatalf("a ticket written now: %v\n%s", err, raw)
	}
	if _, err := ValidateTicketJSON(raw); err != nil {
		t.Errorf("a version %d ticket with no acceptance key: %v", SchemaVersion, err)
	}

	for _, criteria := range [][]string{{}, {"a test checks the thing", "and another"}} {
		old := validTicket()
		old.Project, old.Body, old.Acceptance, old.TestAllowance, old.DependsOn, old.Comments = "p", "The thing.", criteria, []string{}, []string{}, []Comment{}
		// As an older saasy wrote it, which wrote the field on every ticket.
		written, err := Encode(&old)
		if err != nil {
			t.Fatal(err)
		}
		kept := `["` + strings.Join(criteria, `","`) + `"]`
		if len(criteria) == 0 {
			kept = `[]`
		}
		if !bytes.Contains(written, []byte(`"acceptance": `)) {
			t.Fatalf("the old record holds no acceptance:\n%s", written)
		}
		read, err := ValidateTicketJSON(written)
		if err != nil {
			t.Fatalf("an old record holding acceptance %s: %v", kept, err)
		}
		if again, err := Encode(read); err != nil || !bytes.Equal(again, written) {
			t.Errorf("an old record holding acceptance %s is not written back as it was:\n%s\nwant\n%s", kept, again, written)
		}
		src := newTestService(t, "p")
		if err := os.WriteFile(src.Store.TicketPath(old.ID), written, 0o644); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := src.Export(&buf); err != nil || !strings.Contains(buf.String(), `"acceptance":`+kept) {
			t.Errorf("the export of an old record holding acceptance %s: %v\n%s", kept, err, buf.String())
		}
		dst := newTestService(t, "p")
		if _, err := dst.Import(t.Context(), &buf); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(dst.Store.TicketPath(old.ID)); err != nil || !bytes.Equal(got, written) {
			t.Errorf("an old record holding acceptance %s, imported: %v\n%s", kept, err, got)
		}
		if _, err := dst.Update(t.Context(), old.ID, "update", func(x *Ticket) error { x.Title = "retitled"; return nil }); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(dst.Store.TicketPath(old.ID))
		var fields map[string]json.RawMessage
		if err == nil {
			err = json.Unmarshal(got, &fields)
		}
		var field bytes.Buffer
		if err != nil || json.Compact(&field, fields["acceptance"]) != nil || field.String() != kept {
			t.Errorf("an old record holding acceptance %s, written back by an update: %v\n%s", kept, err, got)
		}
	}

	var shown bytes.Buffer
	printTicket(&shown, cli.Palette{}, &Ticket{ID: "ex-0123abc", Type: TypeTask, Status: StatusReady, Body: "The thing.", Acceptance: []string{"a test checks the thing"}}, nil, nil)
	if !strings.Contains(shown.String(), "acceptance (a field kept from before, not counted: the criteria are the body's Acceptance list)\n  - a test checks the thing\n") {
		t.Errorf("ticket get of an old ticket's field:\n%s", shown.String())
	}
	project := ""
	if newCreateCmd(&cli.Output{}, &project).Flags().Lookup("acceptance") != nil || newUpdateCmd(&cli.Output{}, &project).Flags().Lookup("acceptance") != nil {
		t.Error("create or update takes --acceptance")
	}
}

func TestSchemaRejectsUnknownAndMalformed(t *testing.T) {
	t.Parallel()
	x := validTicket()
	x.Normalize()
	raw, err := Encode(&x)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateTicketJSON(raw); err != nil {
		t.Fatalf("canonical ticket should pass the schema: %v", err)
	}
	extra := bytes.Replace(raw, []byte(`"id":`), []byte(`"bogus": 1, "id":`), 1)
	if _, err := ValidateTicketJSON(extra); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Fatalf("unknown field should fail the schema, got %v", err)
	}
	badStatus := bytes.Replace(raw, []byte(`"status": "ready"`), []byte(`"status": "sleeping"`), 1)
	if _, err := ValidateTicketJSON(badStatus); err == nil {
		t.Fatal("unknown status should fail the schema")
	}
	if _, err := ValidateTicketJSON([]byte("{not json")); err == nil || !strings.Contains(err.Error(), "not JSON") {
		t.Fatalf("malformed JSON should fail, got %v", err)
	}
}

func TestEncodeIsDeterministic(t *testing.T) {
	t.Parallel()
	a := validTicket()
	b := validTicket()
	b.DependsOn = []string{"ex-bbbbbbb", "ex-aaaaaaa", "ex-bbbbbbb"}
	a.DependsOn = []string{"ex-aaaaaaa", "ex-bbbbbbb"}
	a.Normalize()
	b.Normalize()
	ra, _ := Encode(&a)
	rb, _ := Encode(&b)
	if !bytes.Equal(ra, rb) {
		t.Fatalf("normalized tickets should encode identically:\n%s\n%s", ra, rb)
	}
	if !bytes.HasSuffix(ra, []byte("\n")) {
		t.Error("encoding should end with a newline")
	}
}

// taskOnly sets each field a task alone holds on a ticket, by its name in the
// record.
var taskOnly = map[string]func(*Ticket){
	"retries":                 func(x *Ticket) { x.Retries = 1 },
	"rounds":                  func(x *Ticket) { x.Rounds = 1 },
	"approved":                func(x *Ticket) { x.Approved = 1 },
	"returned_by":             func(x *Ticket) { x.ReturnedBy = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10" },
	"round_runs":              func(x *Ticket) { x.RoundRuns = 1 },
	"last_review":             func(x *Ticket) { x.LastReview = "2001" },
	"tests_for_existing_code": func(x *Ticket) { x.TestsForExistingCode = true },
	"contract_allowance":      func(x *Ticket) { x.ContractAllowance = []string{"proto/a.proto"} },
	"limits":                  func(x *Ticket) { x.Limits = &config.Limits{MaxTurns: 50} },
	"public_line":             func(x *Ticket) { x.PublicLine = PublicLine{Text: "Added a line.", Kind: "added"} },
	"track":                   func(x *Ticket) { x.Track = "a-track" },
	"shadow":                  func(x *Ticket) { x.Shadow = "c" },
	"fixes":                   func(x *Ticket) { x.Fixes = "ex-1234567" },
	"level":                   func(x *Ticket) { x.Level = 2 },
	"tags":                    func(x *Ticket) { x.Tags = []string{"go"} },
	"allow_below_tier":        func(x *Ticket) { x.AllowBelowTier = true },
	"merge_ready":             func(x *Ticket) { x.MergeReady = &MergeReady{ID: wordA, Commit: requestCommit, Round: 1} },
	"merge_ask":               func(x *Ticket) { x.MergeAsk = &MergeAsk{ID: wordA, Commit: requestCommit, Waits: WaitTokenMode} },
	"merge":                   func(x *Ticket) { x.Merge = &mergeA },
}

// encoded is x in its canonical form, as a record holds it.
func encoded(t *testing.T, x Ticket) []byte {
	t.Helper()
	x.Normalize()
	raw, err := Encode(&x)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A note carrying any one of a task's own fields is refused by Validate, and
// so by the read of its record, one field at a time, where the same note
// with none of them is taken by both, and a task carrying the same is taken
// by both. A last_review of 100 characters is taken and one of 101 refused.
func TestANoteCarryingATasksFieldIsRefusedByValidate(t *testing.T) {
	t.Parallel()
	plain := validTicket()
	plain.Type, plain.Status = TypeNote, StatusOpen
	if err := plain.Validate(); err != nil {
		t.Fatalf("Validate refused a note with no task's field: %v", err)
	}
	if _, err := ValidateTicketJSON(encoded(t, plain)); err != nil {
		t.Fatalf("the read refused a note with no task's field: %v", err)
	}
	for name, set := range taskOnly {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			note := validTicket()
			note.Type, note.Status = TypeNote, StatusOpen
			set(&note)
			if err := note.Validate(); err == nil {
				t.Errorf("Validate took a note with %s", name)
			}
			if _, err := ValidateTicketJSON(encoded(t, note)); err == nil {
				t.Errorf("the read took a note with %s", name)
			}
			task := validTicket()
			set(&task)
			if err := task.Validate(); err != nil {
				t.Errorf("Validate refused a task with %s: %v", name, err)
			}
			if _, err := ValidateTicketJSON(encoded(t, task)); err != nil {
				t.Errorf("the read refused a task with %s: %v", name, err)
			}
		})
	}
	for n, taken := range map[int]bool{100: true, 101: false} {
		x := validTicket()
		x.LastReview = strings.Repeat("a", n)
		if _, err := ValidateTicketJSON(encoded(t, x)); (err == nil) != taken {
			t.Errorf("a last_review of %d characters: %v, want taken %v", n, err, taken)
		}
		if err := x.Validate(); (err == nil) != taken {
			t.Errorf("Validate of a last_review of %d characters: %v, want taken %v", n, err, taken)
		}
	}
}

// runJSON is a valid run record's JSON after change, as a map of its keys.
func runJSON(t *testing.T, change func(r *RunRecord)) map[string]any {
	t.Helper()
	r := tallyRun("000000000x01", "ex-1111111", 0, 5, "passed", 1, change)
	raw, err := Encode(r)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	return fields
}

// readRun is the read of a run record's fields, ValidateRunJSON's error.
func readRun(t *testing.T, fields map[string]any) error {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ValidateRunJSON(raw)
	return err
}

// A run record's question is at most 2,000 characters, its statements report
// at most 200 items, each of at most 20 tests or a state with a why of at most
// 2,000 characters, an item with neither refused; its run_id is not empty; and
// each key its schema requires, at its top and in its Builder's part, is
// there.
func TestARunRecordsBoundsAndRequiredKeysAreHeld(t *testing.T) {
	t.Parallel()
	report := func(n int) []RunStatement {
		var items []RunStatement
		for i := range n {
			items = append(items, RunStatement{ID: fmt.Sprintf("s%03d", i), Tests: []string{"internal/x TestY"}})
		}
		return items
	}
	tests := func(n int) []string {
		var names []string
		for i := range n {
			names = append(names, fmt.Sprintf("internal/x TestY%d", i))
		}
		return names
	}
	for _, c := range []struct {
		name   string
		change func(r *RunRecord)
		taken  bool
	}{
		{"a question of 2,000 characters", func(r *RunRecord) {
			r.Declared, r.Question = "spec-question", &RunQuestion{Statement: "s001", Text: strings.Repeat("é", 2000)}
		}, true},
		{"a question of 2,001 characters", func(r *RunRecord) {
			r.Declared, r.Question = "spec-question", &RunQuestion{Statement: "s001", Text: strings.Repeat("é", 2001)}
		}, false},
		{"a report of 200 items", func(r *RunRecord) { r.Statements = report(200) }, true},
		{"a report of 201 items", func(r *RunRecord) { r.Statements = report(201) }, false},
		{"an item of 20 tests", func(r *RunRecord) { r.Statements = []RunStatement{{ID: "s001", Tests: tests(20)}} }, true},
		{"an item of 21 tests", func(r *RunRecord) { r.Statements = []RunStatement{{ID: "s001", Tests: tests(21)}} }, false},
		{"a why of 2,000 characters", func(r *RunRecord) {
			r.Statements = []RunStatement{{ID: "s001", State: StatementNotBuilt, Why: strings.Repeat("é", 2000)}}
		}, true},
		{"a why of 2,001 characters", func(r *RunRecord) {
			r.Statements = []RunStatement{{ID: "s001", State: StatementNotBuilt, Why: strings.Repeat("é", 2001)}}
		}, false},
		{"an item with neither tests nor a state", func(r *RunRecord) { r.Statements = []RunStatement{{ID: "s001"}} }, false},
		{"an empty run_id", func(r *RunRecord) { r.RunID = "" }, false},
	} {
		if err := readRun(t, runJSON(t, c.change)); (err == nil) != c.taken {
			t.Errorf("%s: %v, want taken %v", c.name, err, c.taken)
		}
	}
	for _, key := range []string{"run_id", "schema_version", "project", "entry", "ticket", "attempt", "started_at", "cost_usd", "turns", "machine", "builder", "builder.name", "builder.gate"} {
		fields := runJSON(t, nil)
		if part, ok := strings.CutPrefix(key, "builder."); ok {
			delete(fields["builder"].(map[string]any), part)
		} else {
			delete(fields, key)
		}
		if err := readRun(t, fields); err == nil {
			t.Errorf("a record with no %s was read", key)
		}
	}
	if err := readRun(t, runJSON(t, nil)); err != nil {
		t.Errorf("the record whole: %v", err)
	}
}

// Validate refuses a run record, one row each: of another version than the
// binary's; of no ticket's ID; with no project, entry, or Builder's name; of
// an unknown attempt or status; failed with no failure, or a failure with no
// stage or no reason; with an Inputs digest of the wrong form; pushed with no
// verified commit; with a refused commit beside a verified one; listing 51
// uncommitted paths, where 50 are taken; with a question and nothing
// declared. A verified commit of the wrong form is the schema's to refuse,
// and the read of the record refuses it.
func TestValidateRefusesARunRecordThatBreaksItsInvariants(t *testing.T) {
	t.Parallel()
	paths := func(n int) []string {
		var p []string
		for i := range n {
			p = append(p, fmt.Sprintf("f%d.go", i))
		}
		return p
	}
	for _, c := range []struct {
		name   string
		change func(r *RunRecord)
		taken  bool
	}{
		{"version 5", func(r *RunRecord) { r.SchemaVersion = 5 }, false},
		{"version 9", func(r *RunRecord) { r.SchemaVersion = 9 }, false},
		{"a ticket that is no ticket's ID", func(r *RunRecord) { r.Ticket = "ex-123" }, false},
		{"no project", func(r *RunRecord) { r.Project = "" }, false},
		{"no entry", func(r *RunRecord) { r.RunEntry = RunEntry{} }, false},
		{"no Builder's name", func(r *RunRecord) { r.Builder = "" }, false},
		{"attempt fourth", func(r *RunRecord) { r.Attempt = "fourth" }, false},
		{"status paused", func(r *RunRecord) { r.Status = "paused" }, false},
		{"failed with no failure", func(r *RunRecord) { r.Status = StatusFailed }, false},
		{"a failure with no stage", func(r *RunRecord) { r.Status, r.Failure = StatusFailed, &RunFailure{Reason: "r"} }, false},
		{"a failure with no reason", func(r *RunRecord) { r.Status, r.Failure = StatusFailed, &RunFailure{Stage: "gate"} }, false},
		{"an Inputs digest of 63", func(r *RunRecord) { r.InputsDigest = digestA[:63] }, false},
		{"pushed with no verified commit", func(r *RunRecord) { r.Pushed = true }, false},
		{"a refused commit beside a verified one", func(r *RunRecord) { r.RefusedCommit, r.VerifiedCommit = headA, headB }, false},
		{"51 uncommitted paths", func(r *RunRecord) { r.Uncommitted = paths(51) }, false},
		{"50 uncommitted paths", func(r *RunRecord) { r.Uncommitted = paths(50) }, true},
		{"a question with nothing declared", func(r *RunRecord) { r.Question = &RunQuestion{Statement: "s001", Text: "why?"} }, false},
		{"the record whole", nil, true},
	} {
		r := tallyRun("000000000x02", "ex-1111111", 0, 5, "passed", 1, c.change)
		if err := r.Validate(); (err == nil) != c.taken {
			t.Errorf("%s: %v, want taken %v", c.name, err, c.taken)
		}
	}
	verified := runJSON(t, nil)
	verified["builder"].(map[string]any)["verified_commit"] = headA[:39]
	if err := readRun(t, verified); err == nil {
		t.Error("a verified commit of 39 hex characters was read")
	}
}

// A run record holding a key its schema does not list, at its top or in its
// Builder's part, is refused by its schema.
func TestARunRecordsSchemaRefusesAKeyItDoesNotList(t *testing.T) {
	t.Parallel()
	for _, part := range []string{"top", "builder"} {
		fields := runJSON(t, nil)
		at := fields
		if part == "builder" {
			at = fields["builder"].(map[string]any)
		}
		at["unlisted"] = true
		if err := readRun(t, fields); err == nil || !strings.Contains(err.Error(), "schema") {
			t.Errorf("a key unlisted in %s: %v", part, err)
		}
	}
}

// A run record's account is a lowercase name of at most 32 characters and a
// kind of api_key, subscription, claude, or chatgpt, and its server anthropic
// or openai; the schema refuses any other, and takes each of the four kinds
// and both servers.
func TestARunRecordsAccountAndServerAreHeldByTheSchema(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, kind, server string
		taken              bool
	}{
		{"a" + strings.Repeat("b", 31), "api_key", "anthropic", true},
		{"a" + strings.Repeat("b", 32), "api_key", "anthropic", false},
		{"Personal", "api_key", "anthropic", false},
		{"1st", "api_key", "anthropic", false},
		{"personal", "subscription", "anthropic", true},
		{"personal", "claude", "anthropic", true},
		{"personal", "chatgpt", "openai", true},
		{"personal", "team", "openai", false},
		{"personal", "api_key", "openai", true},
		{"personal", "api_key", "google", false},
	} {
		fields := runJSON(t, func(r *RunRecord) {
			r.Account, r.Server = &RunAccount{Name: c.name, Kind: c.kind}, c.server
		})
		if err := readRun(t, fields); (err == nil) != c.taken {
			t.Errorf("account %q of kind %q on server %q: %v, want taken %v", c.name, c.kind, c.server, err, c.taken)
		}
	}
}

// A task whose rounds is 0, or absent from its record, is at round 1.
func TestATaskOfNoRoundsIsAtRound1(t *testing.T) {
	t.Parallel()
	x := validTicket()
	if x.Round() != 1 {
		t.Errorf("rounds 0: round %d", x.Round())
	}
	raw := encoded(t, x)
	if bytes.Contains(raw, []byte(`"rounds"`)) {
		t.Fatalf("the fixture holds rounds: %s", raw)
	}
	read, err := ValidateTicketJSON(raw)
	if err != nil || read.Round() != 1 {
		t.Errorf("rounds absent: %+v, %v", read, err)
	}
	x.Rounds = 2
	if x.Round() != 2 {
		t.Errorf("rounds 2: round %d", x.Round())
	}
}

// A ticket at version 0, at 9, or with none is refused, saying a newer saasy
// wrote it and to install the one the project's other machines run; one at
// 6.5 is no whole number; a version 2 ticket holding track, a later field, is
// refused by version 2's schema; and a publication is read at version 6 and
// refused at 5.
func TestARecordOfAVersionThisBinaryDoesNotReadIsRefused(t *testing.T) {
	t.Parallel()
	raw := string(encoded(t, validTicket()))
	at := func(v string) []byte {
		return []byte(versionRe.ReplaceAllString(raw, `"schema_version": `+v))
	}
	newer := "a newer saasy wrote it, so install the saasy the project's other machines run"
	for _, v := range []string{"0", "9"} {
		if _, err := ValidateTicketJSON(at(v)); err == nil || !strings.Contains(err.Error(), newer) {
			t.Errorf("a ticket at version %s: %v", v, err)
		}
	}
	if _, err := ValidateTicketJSON([]byte(versionRe.ReplaceAllString(raw, `"none": 0`))); err == nil || !strings.Contains(err.Error(), newer) {
		t.Errorf("a ticket with no version: %v", err)
	}
	if _, err := ValidateTicketJSON(at("6.5")); err == nil || !strings.Contains(err.Error(), "6.5 is not a whole number") {
		t.Errorf("a ticket at version 6.5: %v", err)
	}
	// Version 2 required the acceptance field, which a ticket since holds as
	// an old record left it.
	v2 := strings.Replace(string(at("2")), `"id":`, `"acceptance": [], "id":`, 1)
	if _, err := ValidateTicketJSON([]byte(v2)); err != nil {
		t.Fatalf("the control, a version 2 ticket: %v", err)
	}
	tracked := strings.Replace(v2, `"id":`, `"track": "a-track", "id":`, 1)
	if _, err := ValidateTicketJSON([]byte(tracked)); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Errorf("a version 2 ticket holding track: %v", err)
	}
	pub := func(v int) []byte {
		return fmt.Appendf(nil, `{"schema_version": %d, "remote": "github.com/org/api-public", "merge": "%s", "public": "%s", "line": "Added a thing", "kind": "added", "bot": "pub-app[bot]", "at": "2026-11-09T09:30:00Z"}`, v, headA, headB)
	}
	if _, err := ValidatePublicationJSON(pub(6)); err != nil {
		t.Errorf("a publication at version 6: %v", err)
	}
	if _, err := ValidatePublicationJSON(pub(5)); err == nil {
		t.Error("a publication at version 5 was read")
	}
}

// Every kind of record has a schema at the version this binary writes, its
// file embedded and compiled: a version raised without one for each kind
// would leave that kind's records unread, and a publication's every write
// refused.
func TestEveryKindOfRecordHasASchemaAtTheVersionThisBinaryWrites(t *testing.T) {
	t.Parallel()
	schemaOnce.Do(compileSchemas)
	if schemaErr != nil {
		t.Fatal(schemaErr)
	}
	for _, kind := range []string{kindTicket, kindRun, kindPause, kindPublication} {
		if _, ok := schemaFiles[kind]; !ok {
			t.Errorf("no schemas of the kind %s", kind)
		}
	}
	for kind, versions := range schemaFiles {
		name := versions[SchemaVersion]
		if _, err := schemaFS.ReadFile("schema/" + name); name == "" || err != nil {
			t.Errorf("the kind %s has no schema file at version %d: %q, %v", kind, SchemaVersion, name, err)
		}
		if compiled[kind][SchemaVersion] == nil {
			t.Errorf("the kind %s has no compiled schema at version %d", kind, SchemaVersion)
		}
	}
}
