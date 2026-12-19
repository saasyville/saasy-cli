package ticket

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	headA   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	headB   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	digestA = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	digestB = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
)

// asVersion runs read as a binary of records version v reads: with no schema
// of any kind past v, so a later file is a version it does not know.
func asVersion(t *testing.T, v int, read func()) {
	t.Helper()
	schemaOnce.Do(compileSchemas)
	kept := map[string]map[int]*jsonschema.Schema{}
	for kind := range compiled {
		kept[kind] = maps.Clone(compiled[kind])
		maps.DeleteFunc(compiled[kind], func(later int, _ *jsonschema.Schema) bool { return later > v })
	}
	defer func() {
		for kind := range compiled {
			compiled[kind] = kept[kind]
		}
	}()
	read()
}

// The tally's fields, records version 5: each kind's version 5 file holds the
// fields the tally reads and reads back with them; a version 4 file of each
// kind is read as the current version with them absent, and one holding a
// field of version 5 is refused by version 4's schema; a version 5 file is
// refused by a version 4 reader as an unknown version is; and the record's
// invariants hold the new fields: commits as commits, a shadow's
// studio_commit_end alone, imported's names each once and of its list, a
// task's fixes never itself.
func TestTheTallysFieldsReadAbsentFromAVersion4RecordAndHoldTheirInvariants(t *testing.T) {
	svc := newTestService(t, "p")
	// Its file is read again as version 4's, which held acceptance.
	first := mustCreate(t, svc, Ticket{Title: "first", Acceptance: []string{}})
	fix := mustCreate(t, svc, Ticket{Title: "a fix", Fixes: first.ID})
	lines := 12
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e50", Ticket: fix.ID, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(),
		TicketVersion: 3, StudioCommit: headA, InputsDigest: digestA, Imported: []string{"level", ImportedFix},
		BuilderPart: BuilderPart{Builder: "b", VerifiedCommit: headA, BehaviourLines: &lines, MergedCommit: headB, MergedHead: headB}}
	shadow := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e51", Ticket: fix.ID, RunEntry: claude, Attempt: AttemptShadow, StartedAt: svc.now(),
		TicketVersion: 3, StudioCommit: headA, InputsDigest: digestA, BuilderPart: BuilderPart{Builder: "c", ShadowOf: rec.RunID, StudioCommitEnd: headB, InputsDigestEnd: digestB}}
	for _, r := range []*RunRecord{rec, shadow} {
		if err := svc.WriteRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Pause(t.Context(), "the install"); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.Store.ReadTicket(fix.ID); err != nil || got.Fixes != first.ID || got.SchemaVersion != SchemaVersion {
		t.Errorf("a ticket's fixes: %+v, %v", got, err)
	}
	got, err := svc.Store.ReadRun(rec.RunID)
	if err != nil || got.TicketVersion != 3 || got.StudioCommit != headA || got.InputsDigest != digestA || strings.Join(got.Imported, " ") != "level fix" || got.BehaviourLines == nil || *got.BehaviourLines != 12 || got.MergedHead != headB {
		t.Errorf("a run's version 5 fields: %+v, %v", got, err)
	}
	if got, err := svc.Store.ReadRun(shadow.RunID); err != nil || got.StudioCommitEnd != headB || got.InputsDigestEnd != digestB {
		t.Errorf("a shadow's studio_commit_end and inputs_digest_end: %+v, %v", got, err)
	}

	at := fmt.Sprintf(`"schema_version": %d`, SchemaVersion)
	v4 := func(path string) string {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(raw), at) {
			t.Fatalf("%s is not at version %d: %v", path, SchemaVersion, err)
		}
		return strings.Replace(string(raw), at, `"schema_version": 4`, 1)
	}
	plain := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e52", Ticket: first.ID, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(), BuilderPart: BuilderPart{Builder: "b"}}
	if err := svc.WriteRun(t.Context(), plain); err != nil {
		t.Fatal(err)
	}
	if got, err := ValidateTicketJSON([]byte(v4(svc.Store.TicketPath(first.ID)))); err != nil || got.SchemaVersion != SchemaVersion || got.Fixes != "" {
		t.Errorf("a version 4 ticket: %+v, %v", got, err)
	}
	if got, err := ValidateRunJSON([]byte(v4(svc.Store.RunPath(plain.RunID)))); err != nil || got.SchemaVersion != SchemaVersion || got.TicketVersion != 0 || got.StudioCommit != "" || got.InputsDigest != "" || got.BehaviourLines != nil || got.Imported != nil {
		t.Errorf("a version 4 run record: %+v, %v", got, err)
	}
	if got, err := ValidatePauseJSON([]byte(v4(svc.Store.PausePath()))); err != nil || got.SchemaVersion != SchemaVersion {
		t.Errorf("a version 4 pause: %+v, %v", got, err)
	}
	for name, raw := range map[string]string{
		"a version 4 ticket holding fixes":                   v4(svc.Store.TicketPath(fix.ID)),
		"a version 4 run record holding ticket_version":      v4(svc.Store.RunPath(rec.RunID)),
		"a version 4 shadow's record holding its studio end": v4(svc.Store.RunPath(shadow.RunID)),
	} {
		_, terr := ValidateTicketJSON([]byte(raw))
		_, rerr := ValidateRunJSON([]byte(raw))
		if strings.Contains(name, "ticket holding") && (terr == nil || !strings.Contains(terr.Error(), "schema")) || !strings.Contains(name, "ticket holding") && (rerr == nil || !strings.Contains(rerr.Error(), "schema")) {
			t.Errorf("%s: %v, %v", name, terr, rerr)
		}
	}
	// A binary of version 4 refuses a version 5 file of each kind as a version
	// it does not know, naming it.
	asVersion(t, 4, func() {
		raws := map[string][]byte{}
		for name, path := range map[string]string{"ticket": svc.Store.TicketPath(fix.ID), "run": svc.Store.RunPath(rec.RunID), "pause": svc.Store.PausePath()} {
			raws[name] = []byte(strings.Replace(string(mustRead(t, path)), at, `"schema_version": 5`, 1))
		}
		_, terr := ValidateTicketJSON(raws["ticket"])
		_, rerr := ValidateRunJSON(raws["run"])
		_, perr := ValidatePauseJSON(raws["pause"])
		for name, err := range map[string]error{"ticket": terr, "run": rerr, "pause": perr} {
			if err == nil || !strings.Contains(err.Error(), "schema_version 5 is not one this binary reads") {
				t.Errorf("a version 4 reader of a version 5 %s: %v", name, err)
			}
		}
	})
	if _, err := ValidateRunJSON(mustRead(t, svc.Store.RunPath(rec.RunID))); err != nil {
		t.Errorf("the version 5 reader is put back: %v", err)
	}

	for name, change := range map[string]func(r *RunRecord){
		"studio_commit_end on a real run": func(r *RunRecord) { r.StudioCommitEnd = headB },
		"inputs_digest_end on a real run": func(r *RunRecord) { r.InputsDigestEnd = digestB },
		"an Inputs digest that is none":   func(r *RunRecord) { r.InputsDigest = headA },
		"a studio commit that is none":    func(r *RunRecord) { r.StudioCommit = "main" },
		"a merged head that is none":      func(r *RunRecord) { r.MergedHead = "HEAD" },
		"imported naming another field":   func(r *RunRecord) { r.Imported = []string{"cost_usd"} },
		"imported naming one twice":       func(r *RunRecord) { r.Imported = []string{"tier", "tier"} },
		"behaviour lines below 0":         func(r *RunRecord) { below := -1; r.BehaviourLines = &below },
	} {
		bad := *rec
		bad.SchemaVersion, bad.Project, bad.Machine = SchemaVersion, "p", "m"
		change(&bad)
		if err := bad.Validate(); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	itself := validTicket()
	itself.Fixes = itself.ID
	note := validTicket()
	note.Type, note.Status, note.Fixes = TypeNote, StatusOpen, first.ID
	for name, tk := range map[string]Ticket{"a task fixing itself": itself, "a note's fixes": note} {
		if err := tk.Validate(); err == nil || !strings.Contains(err.Error(), "fixes") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Records version 6 gives a ticket's rounds and a run's round their meaning
// by the ticket, tickets, runs, and the pause together. A version 5 file of
// each kind is read as version 6, and from there as the version this binary
// writes, one version at a time, with nothing changed but its number, its
// counts kept as written; a version 5 reader refuses a version 6 file as a
// version it does not know; and the version 6 schemas say what rounds, round,
// and round_runs count.
func TestVersion5RecordsAreReadAsVersion6(t *testing.T) {
	svc := newTestService(t, "p")
	// Its file is read again as version 5's, which held acceptance.
	tk := mustCreate(t, svc, Ticket{Title: "counted", Rounds: 3, RoundRuns: 2, Acceptance: []string{}})
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e70", Ticket: tk.ID, RunEntry: claude, Attempt: AttemptRound, StartedAt: svc.now(),
		BuilderPart: BuilderPart{Builder: "b", Continues: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e71", Round: 4}}
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Pause(t.Context(), "the install"); err != nil {
		t.Fatal(err)
	}
	at := fmt.Sprintf(`"schema_version": %d`, SchemaVersion)
	paths := map[string]string{"ticket": svc.Store.TicketPath(tk.ID), "run": svc.Store.RunPath(rec.RunID), "pause": svc.Store.PausePath()}
	v5 := func(kind string) []byte {
		raw := mustRead(t, paths[kind])
		if SchemaVersion != 7 || !bytes.Contains(raw, []byte(at)) {
			t.Fatalf("the %s is not written at version 7:\n%s", kind, raw)
		}
		return bytes.Replace(raw, []byte(at), []byte(`"schema_version": 5`), 1)
	}
	gotTicket, err := ValidateTicketJSON(v5("ticket"))
	if err != nil || gotTicket.Rounds != 3 || gotTicket.RoundRuns != 2 {
		t.Errorf("a version 5 ticket: %+v, %v", gotTicket, err)
	}
	gotRun, rerr := ValidateRunJSON(v5("run"))
	if rerr != nil || gotRun.Round != 4 || gotRun.Written != 5 {
		t.Errorf("a version 5 run record: %+v, %v", gotRun, rerr)
	}
	for kind, read := range map[string]any{"ticket": gotTicket, "run": gotRun} {
		if raw, err := Encode(read); err != nil || !bytes.Equal(raw, mustRead(t, paths[kind])) {
			t.Errorf("the version 5 %s read changes more than its number:\n%s\nwant\n%s", kind, raw, mustRead(t, paths[kind]))
		}
	}
	if got, err := ValidatePauseJSON(v5("pause")); err != nil || got.SchemaVersion != SchemaVersion {
		t.Errorf("a version 5 pause: %+v, %v", got, err)
	}
	// Each file at version 6, as a version 6 binary wrote it, which a version
	// 5 reader refuses (a version 6 reader's refusal of version 7 is
	// TestVersion6RecordsAreReadAsVersion7's).
	v6 := func(kind string) []byte {
		return bytes.Replace(mustRead(t, paths[kind]), []byte(at), []byte(`"schema_version": 6`), 1)
	}
	asVersion(t, 5, func() {
		_, terr := ValidateTicketJSON(v6("ticket"))
		_, rerr := ValidateRunJSON(v6("run"))
		_, perr := ValidatePauseJSON(v6("pause"))
		for kind, err := range map[string]error{"ticket": terr, "run": rerr, "pause": perr} {
			if err == nil || !strings.Contains(err.Error(), "schema_version 6 is not one this binary reads") {
				t.Errorf("a version 5 reader of a version 6 %s: %v", kind, err)
			}
		}
	})
	described := func(file, pointer string) string {
		var doc map[string]any
		raw, _ := schemaFS.ReadFile("schema/" + file)
		_ = json.Unmarshal(raw, &doc)
		for _, key := range strings.Split(pointer, "/") {
			doc, _ = doc[key].(map[string]any)
		}
		said, _ := doc["description"].(string)
		return said
	}
	for _, c := range []struct{ file, pointer, says string }{
		{"ticket.v6.schema.json", "properties/rounds", "1, its opening pull request, from its first run's claim, and one more at each request for changes"},
		{"ticket.v6.schema.json", "properties/round_runs", "The claims of the task's current round that would start a session"},
		{"run.v6.schema.json", "properties/builder/properties/round", "never the continued run's plus one"},
	} {
		if said := described(c.file, c.pointer); !strings.Contains(said, c.says) {
			t.Errorf("%s at %s says %q", c.file, c.pointer, said)
		}
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
