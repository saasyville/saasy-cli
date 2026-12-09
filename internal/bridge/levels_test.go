package bridge

import (
	"path/filepath"
	"testing"
)

// ticket_level records the level the Builder reports of its pull request, 1
// to 5, where the run reads it after the session, a later call replacing an
// earlier one and a level outside 1 to 5 refused; and ticket_update carries
// diff_estimate and diff_limit_needed into the outcome. The record and the
// body are run's test of this name, the template's templates', and the old
// name's override charter's.
func TestThePullRequestIsRatedByTheRiskLevels(t *testing.T) {
	b, _ := fixture(t)
	runDir := filepath.Dir(b.Folders.Dir)
	if l, err := ReadLevel(runDir); l != nil || err != nil {
		t.Fatalf("a run whose Builder reported no level: %+v, %v", l, err)
	}
	var l Level
	result(t, b.Handle(t.Context(), call(ToolTicketLevel, `{"level":3}`)), &l)
	result(t, b.Handle(t.Context(), call(ToolTicketLevel, `{"level":5}`)), &l)
	if got, err := ReadLevel(runDir); err != nil || got == nil || got.Level != 5 || l.Level != 5 {
		t.Errorf("the later report replaces the earlier: %+v, %v", got, err)
	}
	for _, args := range []string{`{"level":0}`, `{"level":6}`, `{}`} {
		refusal(t, b.Handle(t.Context(), call(ToolTicketLevel, args)), "not a risk level")
	}
	refusal(t, b.Handle(t.Context(), call(ToolTicketLevel, `{"level":2,"why":"x"}`)), "not accepted")
	if got, _ := ReadLevel(runDir); got == nil || got.Level != 5 {
		t.Errorf("a refused report changed the level: %+v", got)
	}
	if _, ok := ToolNamed(ToolTicketLevel); !ok {
		t.Error("ticket_level is not in the tool table the session is shown")
	}

	var o Outcome
	result(t, b.Handle(t.Context(), call(ToolTicketUpdate, `{"status":"failed","reason":"cannot-complete","detail":"split in two","diff_estimate":7200,"diff_limit_needed":8000}`)), &o)
	if got, err := ReadOutcome(runDir); err != nil || got == nil || got.DiffEstimate != 7200 || got.DiffLimitNeeded != 8000 || o.DiffEstimate != 7200 {
		t.Errorf("the outcome's two numbers: %+v, %v", got, err)
	}
	refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, `{"status":"failed","reason":"cannot-complete","diff_estimate":-1}`)), "counts of lines")
}
