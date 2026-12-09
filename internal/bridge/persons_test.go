package bridge

import (
	"testing"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// contract_allowance is a person's, as test_allowance is: no bridge call
// takes it, neither ticket_create nor ticket_update, and a task a run files
// never carries it.
func TestTheBridgeCannotSetAContractAllowance(t *testing.T) {
	b, tk := fixture(t)
	refusal(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"t","contract_allowance":["schema/a.json"]}`)), "not accepted")
	refusal(t, b.Handle(t.Context(), call(ToolTicketUpdate, `{"status":"failed","reason":"cannot-complete","contract_allowance":["schema/a.json"]}`)), "not accepted")
	var task ticket.Ticket
	result(t, b.Handle(t.Context(), call(ToolTicketCreate, `{"type":"task","to":"web","title":"a new field of the schema"}`)), &task)
	if task.ContractAllowance != nil {
		t.Errorf("a task a run files: %+v", task)
	}
	if own, _ := b.Service.Store.ReadTicket(tk["own"].ID); own.ContractAllowance != nil {
		t.Errorf("the run's own ticket: %+v", own)
	}
}
