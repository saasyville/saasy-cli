package ticket

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// Every refusal of a shadow's continuation has words of its own, built in
// one place, each carrying the facts its code names and none falling to the
// words of no code; and every reason a shadow's run started nothing is said
// by its own facts (HeldSaid).
func TestEachContinueRefusalAndHeldReasonSaysItsFacts(t *testing.T) {
	e := ContinueRefusedError{Ticket: "ex-0000001", Type: TypeNote, Builder: "kit", Run: "run-1", Newest: "run-2", As: "later", By: "saasy", Statement: "EX-4", Length: 9001, Why: "a real run's table owes it its next run"}
	for code, facts := range map[ContinueRefusal][]string{
		RefusedNoTask:        {"ex-0000001", TypeNote, "only a task"},
		RefusedVetoed:        {"ex-0000001", "veto", "--no-shadow"},
		RefusedSettled:       {"ex-0000001", "merged or is closed"},
		RefusedNoRun:         {"ex-0000001", "kit", "has not run"},
		RefusedNotMarked:     {"run-1", "ex-0000001", "kit"},
		RefusedNotNewest:     {"run-1", "run-2", "kit"},
		RefusedNotWaits:      {"kit", "a real run's table owes it its next run"},
		RefusedContinued:     {"run-1", "continued already", "later"},
		RefusedWay:           {string(ContinueReady), string(ContinueGateAgain), "later"},
		RefusedAnswerBeside:  {"no session", string(ContinueReady)},
		RefusedAnswerText:    {"not UTF-8", "control character"},
		RefusedAnswerLong:    {"9001", "8000"},
		RefusedAnswerMissing: {"run-1", "EX-4", "--answer"},
		RefusedAuthor:        {"saasy", "the Architect or a person"},
	} {
		e.Code = code
		words := e.Error()
		for _, want := range facts {
			if !strings.Contains(words, want) {
				t.Errorf("%s: %q lacks %q", code, words, want)
			}
		}
		if strings.Contains(words, "is not continued ("+string(code)) {
			t.Errorf("%s: said by no code's words: %q", code, words)
		}
	}
	for why, facts := range map[HeldWhy][]string{
		HeldAtRunsLimit:      {"limit of 3", "runs_per_round", "2 counted"},
		HeldGateAgainRefused: {"gate-again", "its host could not be reached"},
		HeldRefused:          {"refused before it started", "its host could not be reached"},
	} {
		said := HeldSaid(why, 3, 2, "its host could not be reached")
		for _, want := range facts {
			if !strings.Contains(said, want) {
				t.Errorf("%s: %q lacks %q", why, said, want)
			}
		}
		if strings.HasPrefix(said, string(why)+": ") {
			t.Errorf("%s: said by no reason's words: %q", why, said)
		}
	}
}

// An export's run record of another project is refused at import, naming its
// project, and nothing of it is written: a ticket's shadow is read in its own
// project alone.
func TestARunRecordOfAnotherProjectIsRefusedAtImport(t *testing.T) {
	src := newTestService(t, "q")
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8900", Ticket: "ex-0000001", RunEntry: claude, Attempt: AttemptShadow, Status: StatusBlocked,
		StartedAt: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC), SessionEnd: SessionDeclared,
		BuilderPart: BuilderPart{Builder: "web", ShadowOf: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d8901", Declared: "cannot-complete"}}
	if err := src.As("saasy", rec.RunID).WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := src.Export(&buf); err != nil {
		t.Fatal(err)
	}
	dst := newTestService(t, "p")
	if _, err := dst.Import(t.Context(), &buf); err == nil || !strings.Contains(err.Error(), `belongs to project "q"`) {
		t.Errorf("a run record of another project imported: %v", err)
	}
	if _, err := dst.Store.ReadRun(rec.RunID); err == nil {
		t.Error("the run record of another project was written")
	}
}
