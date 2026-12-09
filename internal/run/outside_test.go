package run

import (
	"slices"
	"testing"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
)

// The gate is handed the ticket's contract_allowance and the Builder's
// outside_test_paths and contract check, as it is the ticket's
// test_allowance.
func TestTheGateIsGivenTheContractAllowanceAndTheOutsidesTests(t *testing.T) {
	t.Parallel()
	host := &pullHost{}
	_, a, j := keptWorld(t, host)
	host.pull = roundPull(a.rec.Branch)
	j.builder.OutsideTestPaths = []string{"e2e"}
	j.builder.ContractPaths, j.builder.ContractCheck = []string{"schema"}, config.ContractJSONSchema
	j.ticket.ContractAllowance = []string{"schema/a.json"}
	var got gate.Spec
	d := &Driver{
		Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: specGate{&got}, Project: "proj",
		Charter: &charter.Charter{Project: "proj", TicketPrefix: "qa"},
	}
	if _, err := d.judge(a, j, j.ticket, ""); err == nil {
		t.Fatal("a gate that fails the commit fails the run")
	}
	if !slices.Equal(got.ContractAllowance, []string{"schema/a.json"}) || !slices.Equal(got.OutsideTests, []string{"e2e"}) || got.Contract.Check != config.ContractJSONSchema {
		t.Errorf("the gate was given %+v", got)
	}
}
