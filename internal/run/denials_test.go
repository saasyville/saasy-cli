package run

import (
	"slices"
	"testing"

	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The refused calls, the record's half:
// past the refused calls a record lists, the line it ends with names where
// the rest are, the session's stream for a Claude run and the guard's own
// record for a Codex run; the guard record's notes are the record's apart
// from its denials, which count refused calls alone. The launcher's half is
// runner/codex's test of this name.
func TestTheGuardKeepsItsOwnRecord(t *testing.T) {
	t.Parallel()
	refused := make([]runner.Denial, maxDenials+3)
	for i := range refused {
		refused[i] = runner.Denial{Tool: "Bash", Input: "git push", Reason: "never push"}
	}
	notes := []string{"2 line(s) of the guard's record /r/guard.jsonl are not lines the guard writes, and are not read"}
	for _, c := range []struct {
		in, says string
	}{
		{"", "(and 3 more, in the session's stream)"},
		{"the guard's record /r/guard.jsonl", "(and 3 more, in the guard's record /r/guard.jsonl)"},
	} {
		// The Builder's part's field by its promoted name, as Go 1.27 takes it
		// in a literal (the repo's gotchas).
		rec := ticket.RunRecord{Builder: "api"}
		recordSession(&rec, runner.RunResult{Denials: refused, DenialsIn: c.in, DenialNotes: notes})
		if len(rec.Denials) != maxDenials+1 || rec.Denials[maxDenials].Tool != c.says {
			t.Errorf("past the bound, from %q: %d listed, the last %+v", c.in, len(rec.Denials), rec.Denials[len(rec.Denials)-1])
		}
		if !slices.Equal(rec.DenialNotes, notes) || slices.ContainsFunc(rec.Denials[:maxDenials], func(d ticket.RunDenial) bool { return d.Input != "git push" }) {
			t.Errorf("the notes among the denials, or missing: %q", rec.DenialNotes)
		}
	}
}
