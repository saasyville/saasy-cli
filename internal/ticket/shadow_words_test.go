package ticket

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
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

func TestEachContinueRefusalHasACodeItsMessageAndItsHint(t *testing.T) {
	const why, way = "its commit is on host-b, not this one", "continue it there, or as a ready"
	e := ContinueRefusedError{Ticket: "ex-0000001", Type: TypeNote, Builder: "kit", Run: "run-1", Newest: "run-2", As: "later", By: "saasy", Statement: "EX-4", Length: 9001, Why: why + ": " + way, Way: way}
	given := map[cli.ErrorCode]ContinueRefusal{}
	for refusal, want := range map[ContinueRefusal]struct {
		code          cli.ErrorCode
		message, hint string
	}{
		RefusedNoTask:            {"ticket-not-a-task", "only a task", ""},
		RefusedVetoed:            {"shadow-not-marked", "--no-shadow", ""},
		RefusedSettled:           {"shadow-pull-request-settled", "merged or is closed", ""},
		RefusedNoRun:             {"shadow-never-ran", "has not run", ""},
		RefusedNotMarked:         {"run-not-of-marked-shadow", "run-1", ""},
		RefusedNotNewest:         {"shadow-run-not-newest", "run-2", ""},
		RefusedNotWaits:          {"shadow-not-waiting", why, way},
		RefusedContinued:         {"shadow-already-continued", "continued already", ""},
		RefusedWay:               {"continuation-way-unknown", "later", ""},
		RefusedAnswerBeside:      {"answer-with-gate-again", "no session", "as a ready"},
		RefusedAnswerText:        {"answer-not-text", "not UTF-8", ""},
		RefusedAnswerLong:        {"answer-too-long", "9001", ""},
		RefusedAnswerMissing:     {"answer-missing", "EX-4", "--answer"},
		RefusedAuthor:            {"continuation-author-refused", "the Architect or a person", ""},
		ContinueRefusal("later"): {"", "is not continued (later)", ""},
	} {
		e.Code = refusal
		v := cli.ValuesOf(&RefusedError{Err: &e})
		if v.Code != want.code || !strings.Contains(v.Message, want.message) || (v.Hint == "") != (want.hint == "") || !strings.Contains(v.Hint, want.hint) {
			t.Errorf("%s: %+v, want %+v", refusal, v, want)
		}
		whole := v.Message
		if v.Hint != "" {
			whole += ": " + v.Hint
		}
		if whole != e.Error() {
			t.Errorf("%s: the message and the hint are %q, and the sentence %q", refusal, whole, e.Error())
		}
		if before, twice := given[v.Code]; twice {
			t.Errorf("%s and %s share the code %s", before, refusal, v.Code)
		}
		given[v.Code] = refusal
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
