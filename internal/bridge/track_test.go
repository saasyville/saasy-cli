package bridge

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A task a Builder files through ticket_create takes the track of its run's
// own ticket, unchecked, and none where that ticket has none; a note takes
// none. The tool's schema names neither the track nor the public line, and a
// call naming either is refused. Its description names the sections a
// task's body holds, Spec change only where a studio living spec changes,
// and the criteria the list items under ## Acceptance. The task's claim
// without a line on a published repository is run's
// TestABridgesTaskOnAPublishedRepositoryIsRefusedAtTheClaim.
func TestABuildersTaskTakesItsRunsTicketsTrack(t *testing.T) {
	b, tk := fixture(t)
	var task ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"before the track"}`)), &task)
	if task.Track != "" {
		t.Errorf("a task filed from a ticket with no track: %+v", task)
	}
	// A track no studio holds: the bridge's task takes it unchecked.
	if _, err := b.Service.Update(t.Context(), tk["own"].ID, "track", func(x *ticket.Ticket) error { x.Track = "never-synced"; return nil }); err != nil {
		t.Fatal(err)
	}
	result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"on the track"}`)), &task)
	if task.Track != "never-synced" || task.PublicLine != (ticket.PublicLine{}) {
		t.Errorf("a task filed from a ticket on a track: %+v", task)
	}
	if onDisk, err := b.Service.Store.ReadTicket(task.ID); err != nil || onDisk.Track != "never-synced" {
		t.Errorf("the task's file: %+v, %v", onDisk, err)
	}
	var note ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"note","to":"web","title":"a note"}`)), &note)
	if note.Track != "" {
		t.Errorf("a note filed from a ticket on a track: %+v", note)
	}
	for _, args := range []string{
		`{"type":"task","to":"web","title":"t","track":"other"}`,
		`{"type":"task","to":"web","title":"t","public_line":{"text":"Added it.","kind":"added"}}`,
	} {
		refusal(t, b.Handle(t.Context(), call(ToolTicketCreate, args)), "not accepted")
	}
	tool, _ := ToolNamed(ToolTicketCreate)
	if strings.Contains(string(tool.InputSchema), "track") || strings.Contains(string(tool.InputSchema), "public") {
		t.Errorf("ticket_create's schema: %s", tool.InputSchema)
	}
	for _, want := range []string{
		"A task's body holds the sections of the project's ticket template, the charter's where it overrides the built-in, each a level-two heading in any order, ## Spec change only where a studio living spec changes (the built-in's are ## Goal, ## Spec change, ## Inputs, ## Acceptance, and ## Notes).",
		"A task's acceptance criteria are list items under ## Acceptance in its body.",
		"on your own ticket's track",
	} {
		if !strings.Contains(tool.Description, want) {
			t.Errorf("ticket_create's description does not say %q: %s", want, tool.Description)
		}
	}
}
