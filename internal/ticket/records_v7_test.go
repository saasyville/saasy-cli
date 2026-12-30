package ticket

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Records version 7 keeps a shadow's continuation on its own record, every
// kind together: a version 6 file of a ticket, a run record, a pause, and a
// publication is read as version 7, and from there as the version this binary
// writes, with nothing changed but its number; and a version 6 reader refuses
// a version 7 file as a version it does not know, naming it.
func TestVersion6RecordsAreReadAsVersion7(t *testing.T) {
	svc := newTestService(t, "p")
	tk := mustCreate(t, svc, Ticket{Title: "continued"})
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e80", Ticket: tk.ID, RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(),
		BuilderPart: BuilderPart{Builder: "b", Round: 1}}
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Pause(t.Context(), "the install"); err != nil {
		t.Fatal(err)
	}
	at := fmt.Sprintf(`"schema_version": %d`, SchemaVersion)
	paths := map[string]string{"ticket": svc.Store.TicketPath(tk.ID), "run": svc.Store.RunPath(rec.RunID), "pause": svc.Store.PausePath()}
	as := func(kind string, version int) []byte {
		raw := mustRead(t, paths[kind])
		if SchemaVersion != 8 || !bytes.Contains(raw, []byte(at)) {
			t.Fatalf("the %s is not written at version 8:\n%s", kind, raw)
		}
		return bytes.Replace(raw, []byte(at), fmt.Appendf(nil, `"schema_version": %d`, version), 1)
	}
	v6 := func(kind string) []byte { return as(kind, 6) }
	gotTicket, err := ValidateTicketJSON(v6("ticket"))
	if err != nil || gotTicket.SchemaVersion != 8 {
		t.Fatalf("a version 6 ticket: %+v, %v", gotTicket, err)
	}
	gotRun, err := ValidateRunJSON(v6("run"))
	if err != nil || gotRun.Written != 6 || gotRun.SchemaVersion != 8 {
		t.Fatalf("a version 6 run record: %+v, %v", gotRun, err)
	}
	for kind, read := range map[string]any{"ticket": gotTicket, "run": gotRun} {
		if raw, err := Encode(read); err != nil || !bytes.Equal(raw, mustRead(t, paths[kind])) {
			t.Errorf("the version 6 %s read changes more than its number:\n%s\nwant\n%s", kind, raw, mustRead(t, paths[kind]))
		}
	}
	if got, err := ValidatePauseJSON(v6("pause")); err != nil || got.SchemaVersion != 8 {
		t.Errorf("a version 6 pause: %+v, %v", got, err)
	}
	pub := func(v int) []byte {
		return fmt.Appendf(nil, `{"schema_version": %d, "remote": "github.com/org/api-public", "merge": "%s", "public": "%s", "line": "Added a thing", "kind": "added", "bot": "pub-app[bot]", "at": "2026-11-09T09:30:00Z"}`, v, headA, headB)
	}
	for _, v := range []int{6, 7} {
		if got, err := ValidatePublicationJSON(pub(v)); err != nil || got.SchemaVersion != 8 {
			t.Errorf("a publication at version %d: %+v, %v", v, got, err)
		}
	}
	asVersion(t, 6, func() {
		_, terr := ValidateTicketJSON(as("ticket", 7))
		_, rerr := ValidateRunJSON(as("run", 7))
		_, perr := ValidatePauseJSON(as("pause", 7))
		_, uerr := ValidatePublicationJSON(pub(7))
		for kind, err := range map[string]error{"ticket": terr, "run": rerr, "pause": perr, "publication": uerr} {
			if err == nil || !strings.Contains(err.Error(), "schema_version 7 is not one this binary reads") {
				t.Errorf("a version 6 reader of a version 7 %s: %v", kind, err)
			}
		}
	})
}

// A shadow's record at version 7 keeps the shadow run it continues and the
// continuation written on it, answer and all, as written; version 6's schema
// refuses them; and the record's checks refuse them on a real run, a
// continuation on a record still going or done, one of no known way, one
// with no time or no author, and an answer past 8,000 characters.
func TestAShadowsContinuationIsKeptOnItsOwnRecord(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	shadow := func(change func(r *RunRecord)) *RunRecord {
		r := tallyRun("000000000x71", "ex-1111111", 0, 5, "failed", 1, func(r *RunRecord) {
			r.Attempt, r.ShadowOf, r.Status, r.Failure = AttemptShadow, "0b5c1c9e-6a53-4c5e-9a55-000000000x70", StatusFailed, &RunFailure{Stage: "session", Reason: "declared"}
			r.ShadowContinues = "0b5c1c9e-6a53-4c5e-9a55-000000000x69"
			r.Continuation = &ShadowContinuation{As: ContinueReady, At: at, By: "architect", Answer: "use the second form"}
		})
		if change != nil {
			change(r)
		}
		return r
	}
	raw, err := Encode(shadow(nil))
	if err != nil {
		t.Fatal(err)
	}
	read, err := ValidateRunJSON(raw)
	if err != nil || read.ShadowContinues != "0b5c1c9e-6a53-4c5e-9a55-000000000x69" || read.Continuation == nil || *read.Continuation != *shadow(nil).Continuation {
		t.Fatalf("a shadow's continued record: %+v, %v", read, err)
	}
	if _, err := ValidateRunJSON(bytes.Replace(raw, []byte(`"schema_version": 8`), []byte(`"schema_version": 6`), 1)); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Errorf("a version 6 record holding a continuation: %v", err)
	}
	for name, change := range map[string]func(r *RunRecord){
		"on a real run":              func(r *RunRecord) { r.Attempt, r.ShadowOf = AttemptFirst, "" },
		"on a record still going":    func(r *RunRecord) { r.Status, r.Failure = StatusInProgress, nil },
		"on a done record":           func(r *RunRecord) { r.Status, r.Failure = StatusDone, nil },
		"of no known way":            func(r *RunRecord) { r.Continuation.As = "later" },
		"with no time":               func(r *RunRecord) { r.Continuation.At = time.Time{} },
		"with no author":             func(r *RunRecord) { r.Continuation.By = " " },
		"an answer of 8,001":         func(r *RunRecord) { r.Continuation.Answer = strings.Repeat("é", MaxAnswer+1) },
		"shadow_continues on a real": func(r *RunRecord) { r.Attempt, r.ShadowOf, r.Continuation = AttemptFirst, "", nil },
	} {
		if err := shadow(change).Validate(); err == nil {
			t.Errorf("a continuation %s was taken", name)
		}
	}
	if err := shadow(func(r *RunRecord) { r.Continuation.Answer = strings.Repeat("é", MaxAnswer) }).Validate(); err != nil {
		t.Errorf("an answer of 8,000: %v", err)
	}
}

// A shadow's record at version 7 keeps the words its Builder declared its
// outcome with, and on a write in place of a run that started nothing why,
// each as written; version 6's schema refuses them; and the record's checks
// refuse them on a real run, words with no declared reason or past 2,000
// characters, and a hold on a record that is not blocked, that ran a session,
// of no known reason, or with no words.
func TestAShadowsDeclaredWordsAndWhyItStartedNothingAreKept(t *testing.T) {
	t.Parallel()
	declared := func(change func(r *RunRecord)) *RunRecord {
		r := tallyRun("000000000x81", "ex-1111111", 0, 5, "blocked", 1, func(r *RunRecord) {
			r.Attempt, r.ShadowOf, r.Status, r.Failure = AttemptShadow, "0b5c1c9e-6a53-4c5e-9a55-000000000x80", StatusBlocked, nil
			r.SessionEnd, r.Declared, r.DeclaredWords = SessionDeclared, "cannot-complete", "the diff would pass its limit"
		})
		if change != nil {
			change(r)
		}
		return r
	}
	held := func(change func(r *RunRecord)) *RunRecord {
		r := tallyRun("000000000x82", "ex-1111111", 0, 5, "blocked", 1, func(r *RunRecord) {
			r.Attempt, r.ShadowOf, r.Status, r.Failure, r.SessionEnd, r.SessionID = AttemptShadow, "0b5c1c9e-6a53-4c5e-9a55-000000000x80", StatusBlocked, nil, "", ""
			r.ShadowContinues, r.VerifiedCommit = "0b5c1c9e-6a53-4c5e-9a55-000000000x81", ""
			r.Held = &ShadowHeld{Why: HeldAtRunsLimit, Said: "the runs of its round are at the limit of 3", Limit: 3, Runs: 3}
		})
		if change != nil {
			change(r)
		}
		return r
	}
	for name, rec := range map[string]*RunRecord{"declared words": declared(nil), "held": held(nil)} {
		raw, err := Encode(rec)
		if err != nil {
			t.Fatal(err)
		}
		read, err := ValidateRunJSON(raw)
		if err != nil || read.DeclaredWords != rec.DeclaredWords || (rec.Held == nil) != (read.Held == nil) || rec.Held != nil && *read.Held != *rec.Held {
			t.Errorf("%s: %+v, %v", name, read, err)
		}
		if _, err := ValidateRunJSON(bytes.Replace(raw, []byte(`"schema_version": 8`), []byte(`"schema_version": 6`), 1)); err == nil || !strings.Contains(err.Error(), "schema") {
			t.Errorf("%s at version 6: %v", name, err)
		}
	}
	for name, rec := range map[string]*RunRecord{
		"words on a real run":           declared(func(r *RunRecord) { r.Attempt, r.ShadowOf = AttemptFirst, "" }),
		"words with no declared reason": declared(func(r *RunRecord) { r.Declared = "" }),
		"words of 2,001":                declared(func(r *RunRecord) { r.DeclaredWords = strings.Repeat("é", MaxQuestion+1) }),
		"held on a real run":            held(func(r *RunRecord) { r.Attempt, r.ShadowOf, r.ShadowContinues = AttemptFirst, "", "" }),
		"held on a failed record":       held(func(r *RunRecord) { r.Status, r.Failure = StatusFailed, &RunFailure{Stage: "session", Reason: "r"} }),
		"held after a session":          held(func(r *RunRecord) { r.SessionEnd = SessionSuccess }),
		"held of no known reason":       held(func(r *RunRecord) { r.Held.Why = "later" }),
		"held with no words":            held(func(r *RunRecord) { r.Held.Said = " " }),
	} {
		if err := rec.Validate(); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
}
