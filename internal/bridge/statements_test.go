package bridge

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// ticket_update takes spec-question with the statement it questions and its
// question in detail, and refuses statement with any other reason and
// spec-question without either. Under a living spec's row the statement is a
// statement's ID or a candidate's, held by the spec's own parsers, EX kept for
// examples; under any other row, or none, it may also be one line naming an
// old spec's heading. The description and the enum are written from Reasons.
func TestASpecQuestionNamesItsStatementAndHoldsItsQuestion(t *testing.T) {
	b, _ := fixture(t)
	runDir := filepath.Dir(b.Folders.Dir)
	asked := func(statement, detail string) string {
		raw, _ := json.Marshal(map[string]string{"status": "failed", "reason": ReasonSpecQuestion, "statement": statement, "detail": detail})
		return string(raw)
	}
	for _, living := range []bool{true, false} {
		b.Run.Living = living
		for _, statement := range []string{"EXA-3", "EXA-candidate-2"} {
			var o Outcome
			result(t, b.Handle(t.Context(), call(ToolTicketUpdate, asked(statement, "Which of the two ends does it mean?"))), &o)
			if got, err := ReadOutcome(runDir); err != nil || got == nil || got.Statement != statement || got.Reason != ReasonSpecQuestion || got.Detail != "Which of the two ends does it mean?" {
				t.Errorf("living %v, %s: %+v, %v", living, statement, got, err)
			}
		}
		for _, statement := range []string{"EX-3", "EX-candidate-1"} {
			refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, asked(statement, "why?"))), "EX is kept for examples")
		}
		refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, asked("", "why?"))), "names the statement it questions in statement")
		refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, `{"status":"failed","reason":"spec-question","detail":"why?"}`)), "names the statement it questions in statement")
		for _, detail := range []string{"", " \n"} {
			refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, asked("EXA-3", detail))), "holds its question in detail")
		}
	}
	const heading = "Steps: the run's order"
	b.Run.Living = true
	refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, asked(heading, "why?"))), "the ticket's spec row names a living spec")
	b.Run.Living = false
	var o Outcome
	result(t, b.Handle(t.Context(), call(ToolTicketUpdate, asked(heading, "why?"))), &o)
	if o.Statement != heading {
		t.Errorf("an old spec's heading: %+v", o)
	}
	for _, statement := range []string{"Steps\nand more", strings.Repeat("s", statementMax+1)} {
		refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, asked(statement, "why?"))), "statement is one line")
	}
	for _, reason := range []string{ReasonBlockedByPolicy, ReasonNeedsDependency, ReasonCannotComplete} {
		refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, `{"status":"failed","reason":"`+reason+`","statement":"EXA-3","detail":"x"}`)), "statement goes with the reason spec-question alone")
	}

	tool, _ := ToolNamed(ToolTicketUpdate)
	var s struct {
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(tool.InputSchema, &s); err != nil || !slices.Equal(s.Properties["reason"].Enum, Reasons) || len(Reasons) != 4 {
		t.Errorf("the reason's enum is %v, and Reasons %v (%v)", s.Properties["reason"].Enum, Reasons, err)
	}
	if _, ok := s.Properties["statement"]; !ok {
		t.Errorf("ticket_update's schema takes no statement: %s", tool.InputSchema)
	}
	if !strings.Contains(tool.Description, "("+strings.Join(Reasons, ", ")+")") {
		t.Errorf("ticket_update's description does not name the reasons: %s", tool.Description)
	}
}

// ticket_statements records the Builder's statements report where the run
// reads it after the session, a later call replacing an earlier one: each
// item a statement's ID or a candidate's with its tests, each a package's
// path and a test's name or a script test's file, or a state with why. Any
// other form is refused and changes nothing.
func TestTheStatementsReportIsHeldToItsForms(t *testing.T) {
	b, _ := fixture(t)
	runDir := filepath.Dir(b.Folders.Dir)
	if s, err := ReadStatements(runDir); s != nil || err != nil {
		t.Fatalf("a run whose Builder reported no statements: %+v, %v", s, err)
	}
	var s Statements
	result(t, b.Handle(t.Context(), call(ToolTicketStatements, `{"items":[{"id":"EXA-3","tests":["internal/run TestAThing"]}]}`)), &s)
	const report = `{"items":[{"id":"EXA-3","tests":["internal/run TestAThing","cmd/saasy/testdata/script/run.txtar"]},{"id":"EXA-candidate-1","state":"not-built","why":"waits for the answer"},{"id":"EXA-4","state":"thought-wrong","why":"it contradicts EXA-3"}]}`
	result(t, b.Handle(t.Context(), call(ToolTicketStatements, report)), &s)
	want := []ticket.RunStatement{
		{ID: "EXA-3", Tests: []string{"internal/run TestAThing", "cmd/saasy/testdata/script/run.txtar"}},
		{ID: "EXA-candidate-1", State: ticket.StatementNotBuilt, Why: "waits for the answer"},
		{ID: "EXA-4", State: ticket.StatementThoughtWrong, Why: "it contradicts EXA-3"},
	}
	got, err := ReadStatements(runDir)
	if err != nil || got == nil || len(got.Items) != len(want) {
		t.Fatalf("the later report replaces the earlier: %+v, %v", got, err)
	}
	for i := range want {
		if g := got.Items[i]; g.ID != want[i].ID || !slices.Equal(g.Tests, want[i].Tests) || g.State != want[i].State || g.Why != want[i].Why {
			t.Errorf("item %d: %+v, want %+v", i, g, want[i])
		}
	}
	for _, c := range []struct{ args, refused string }{
		{`{}`, "takes items"},
		{`{"items":[{"id":"the third rule","tests":["internal/run TestA"]}]}`, "is not a living spec statement's ID"},
		{`{"items":[{"id":"EX-3","tests":["internal/run TestA"]}]}`, "EX is kept for examples"},
		{`{"items":[{"id":"EXA-3","tests":["TestA"]}]}`, "is no test"},
		{`{"items":[{"id":"EXA-3","tests":["internal/run Test A"]}]}`, "is no test"},
		{`{"items":[{"id":"EXA-3","tests":["internal/run TestA"],"state":"not-built","why":"x"}]}`, "one or the other"},
		{`{"items":[{"id":"EXA-3"}]}`, "with no test"},
		{`{"items":[{"id":"EXA-3","state":"not-built"}]}`, "with no test"},
		{`{"items":[{"id":"EXA-3","state":"skipped","why":"x"}]}`, "with no test"},
		{`{"items":[{"id":"EXA-3","state":"not-built","why":"   "}]}`, "holds nothing to read"},
		{`{"items":[{"id":"EXA-3","state":"not-built","why":"x"},{"id":"EXA-3","state":"not-built","why":"y"}]}`, "twice"},
		{`{"items":[{"id":"EXA-3","tests":["internal/run TestA"],"line":4}]}`, "not accepted"},
	} {
		refusal(t, b.Handle(t.Context(), call(ToolTicketStatements, c.args)), c.refused)
	}
	if again, _ := ReadStatements(runDir); again == nil || len(again.Items) != len(want) {
		t.Errorf("a refused report changed the report: %+v", again)
	}
	if _, ok := ToolNamed(ToolTicketStatements); !ok {
		t.Error("ticket_statements is not in the tool table the session is shown")
	}
}

// The statements report's bounds: 200 items taken and 201 refused, 20 tests
// to one item taken and 21 refused, a why of 2,000 characters taken and 2,001
// refused, and an empty list taken; a refused report leaves the one recorded
// before it whole, item by item.
func TestTheStatementsReportsBounds(t *testing.T) {
	b, _ := fixture(t)
	runDir := filepath.Dir(b.Folders.Dir)
	items := func(n int) []ticket.RunStatement {
		list := make([]ticket.RunStatement, n)
		for i := range list {
			list[i] = ticket.RunStatement{ID: fmt.Sprintf("EXA-%d", i+1), Tests: []string{"internal/run TestA"}}
		}
		return list
	}
	tests := func(n int) []string {
		list := make([]string, n)
		for i := range list {
			list[i] = fmt.Sprintf("internal/run TestRow%d", i+1)
		}
		return list
	}
	report := func(items []ticket.RunStatement) string {
		raw, err := json.Marshal(map[string]any{"items": items})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	same := func(got *Statements, want []ticket.RunStatement) bool {
		if got == nil || len(got.Items) != len(want) {
			return false
		}
		for i := range want {
			if g := got.Items[i]; g.ID != want[i].ID || !slices.Equal(g.Tests, want[i].Tests) || g.State != want[i].State || g.Why != want[i].Why {
				return false
			}
		}
		return true
	}

	recorded := []ticket.RunStatement{
		{ID: "EXA-1", Tests: []string{"internal/run TestAThing"}},
		{ID: "EXA-candidate-2", State: ticket.StatementNotBuilt, Why: "waits for the answer"},
	}
	result(t, b.Handle(t.Context(), call(ToolTicketStatements, report(recorded))), new(Statements))
	for name, c := range map[string]struct {
		items   []ticket.RunStatement
		refused string
	}{
		"201 items":                    {items(201), "holds 201 items, and it holds at most 200"},
		"an item with 21 tests":        {[]ticket.RunStatement{{ID: "EXA-1", Tests: tests(21)}}, "with 21 tests, and an item takes at most 20"},
		"a why of 2,001 characters":    {[]ticket.RunStatement{{ID: "EXA-1", State: ticket.StatementNotBuilt, Why: strings.Repeat("é", 2001)}}, "a why of more than 2000 characters"},
		"a good item and one too many": {append(items(1), ticket.RunStatement{ID: "EXA-2", Tests: tests(21)}), "with 21 tests"},
	} {
		refusal(t, b.Handle(t.Context(), call(ToolTicketStatements, report(c.items))), c.refused)
		if got, err := ReadStatements(runDir); err != nil || !same(got, recorded) {
			t.Errorf("%s, refused, changed the report recorded before it: %+v, %v", name, got, err)
		}
	}

	edge := items(200)
	edge[0].Tests = tests(20)
	edge[1] = ticket.RunStatement{ID: edge[1].ID, State: ticket.StatementThoughtWrong, Why: strings.Repeat("é", 2000)}
	result(t, b.Handle(t.Context(), call(ToolTicketStatements, report(edge))), new(Statements))
	if got, err := ReadStatements(runDir); err != nil || !same(got, edge) {
		t.Errorf("a report at every bound was not recorded as made: %v", err)
	}
	result(t, b.Handle(t.Context(), call(ToolTicketStatements, `{"items":[]}`)), new(Statements))
	if got, err := ReadStatements(runDir); err != nil || got == nil || len(got.Items) != 0 {
		t.Errorf("an empty report: %+v, %v", got, err)
	}
}

// An old spec's heading in a spec-question is at most 100 characters: 100
// taken, 101 refused.
func TestAnOldSpecsHeadingIsAtMostOneHundredCharacters(t *testing.T) {
	b, _ := fixture(t)
	asked := func(statement string) string {
		raw, _ := json.Marshal(map[string]string{"status": "failed", "reason": ReasonSpecQuestion, "statement": statement, "detail": "which end?"})
		return string(raw)
	}
	var o Outcome
	result(t, b.Handle(t.Context(), call(ToolTicketUpdate, asked(strings.Repeat("é", 100)))), &o)
	if o.Statement != strings.Repeat("é", 100) {
		t.Errorf("a heading of 100 characters: %q", o.Statement)
	}
	refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, asked(strings.Repeat("é", 101)))), "statement is one line of at most 100 characters")
}
