package bridge

import (
	"testing"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A Builder's filing never addresses a task to a Builder kept for shadowing:
// ticket_create of a task to web, so kept, is refused, naming web, saying it
// is kept for shadowing and to address the task to another Builder of its
// repository that takes tasks, before the filing is counted against the
// run's caps; a note to web is still filed. The service's rows are ticket's
// TestATaskIsNeverAddressedToABuilderKeptForShadowing.
func TestABuildersFilingNeverAddressesATaskToABuilderKeptForShadowing(t *testing.T) {
	b, _ := fixture(t)
	b.Service.KeptForShadowing = map[string]bool{"web": true}
	answer := b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"style the footer"}`))
	for _, says := range []string{"builder web", "kept for shadowing", "Address the task to another Builder of its repository that takes tasks"} {
		refusal(t, answer, says)
	}
	if b.tasks != 0 {
		t.Errorf("the refused filing was counted: %d tasks", b.tasks)
	}
	var note ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolNoteSend, `{"to":"web","title":"the footer moved"}`)), &note)
	if note.Type != ticket.TypeNote || note.To != "web" {
		t.Errorf("a note to the Builder kept for shadowing: %+v", note)
	}
	var task ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"api","title":"style the header"}`)), &task)
	if task.To != "api" || b.tasks != 1 {
		t.Errorf("a task to a Builder not kept for shadowing: %+v, %d tasks", task, b.tasks)
	}
}
