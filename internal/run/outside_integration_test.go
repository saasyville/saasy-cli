//go:build integration

package run

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// outsideCharter is the scratch project's charter with its Builder's
// outside's tests under e2e/ and its contract the JSON Schema files under
// schema/, judged by the gate's own check.
func (s *scratch) outsideCharter() {
	s.t.Helper()
	s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain") +
		"outside_test_paths = [\"e2e/\"]\ncontract_paths = [\"schema/\"]\ncontract_check = \"json-schema\"\n"}, "the outside's guards")
}

// A run whose Builder names outside_test_paths hands its session the base's
// files under them beside the protected tests, less the ones the ticket's
// test_allowance names, and its bounds name the folders; no contract file is
// closed. The gate is given the folders and the ticket's contract_allowance:
// a schema file the allowance names, widened by the session, passes the
// protection and the gate's own check, never run as a command, and the pull
// request carries the contract section.
func TestARunClosesTheOutsidesTestsAndHandsTheGateTheContractAllowance(t *testing.T) {
	t.Parallel()
	const schema = "schema/thing.schema.json"
	base := map[string]string{
		gate.File:                "test_files = [\"*_test.go\"]\nprotected = [\"regression/\"]\n",
		"regression/a_test.go":   "package regression\n",
		"e2e/cli_test.go":        "package e2e\n",
		"e2e/deep/files_test.go": "package deep\n",
		"e2e/allowed_test.go":    "package e2e\n",
		schema:                   "{\"type\": \"object\", \"properties\": {\"name\": {\"type\": \"string\"}}}\n",
	}
	s := newScratch(t, base)
	s.outsideCharter()
	tk := s.ticket(goodBody)
	if _, err := s.svc.Update(t.Context(), tk.ID, "allowances", func(x *ticket.Ticket) error {
		x.TestAllowance, x.ContractAllowance = []string{"e2e/allowed_test.go"}, []string{schema}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	work := s.session.work
	s.session.work = func(spec runner.RunSpec) {
		builderCommit(t, spec, schema, "{\"type\": \"object\", \"properties\": {\"name\": {\"type\": \"string\"}, \"size\": {\"type\": \"integer\"}}}\n")
		work(spec)
	}
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.Join(s.session.spec.Protected, " "); got != "e2e/cli_test.go e2e/deep/files_test.go regression/a_test.go" {
		t.Errorf("the session was handed %q as closed", got)
	}
	if bounds := runner.Bounds(s.session.spec); !slices.Equal(s.session.spec.OutsideTests, []string{"e2e/"}) || !strings.Contains(bounds, "or a test of the repository's outside, under `e2e/`, unless the ticket allows it") {
		t.Errorf("the session's bounds:\n%s", bounds)
	}
	rec, err := s.svc.Store.ReadRun(res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	passed := map[string]bool{}
	for _, g := range rec.Gate {
		passed[g.Check] = g.Passed
	}
	if res.Status != ticket.StatusInReview || !passed[gate.CheckContract] || !passed[gate.CheckOutside] {
		t.Errorf("the gate's verdicts: %+v, %s", rec.Gate, res.Status)
	}
	if len(s.host.opened) != 1 || !strings.Contains(s.host.opened[0].Body, "## Contract change") || !strings.Contains(s.host.opened[0].Body, "- `"+schema+"`") {
		t.Errorf("the pull request: %+v", s.host.opened)
	}

	t.Run("a shadow is held to them as a real run is", func(t *testing.T) {
		t.Parallel()
		s := newScratch(t, map[string]string{"e2e/cli_test.go": "package e2e\n"})
		tk, _ := s.shadowed()
		web := s.driver.Charter.Builders["web"]
		web.OutsideTestPaths = []string{"e2e"}
		s.driver.Charter.Builders["web"] = web
		s.session.work = func(spec runner.RunSpec) { builderCommit(t, spec, "e2e/cli_test.go", "package e2e // changed\n") }
		res, _ := s.driver.Shadow(t.Context(), tk.ID, "web")
		rec := s.record(res.RunID)
		var held []ticket.GateResult
		for _, g := range rec.Gate {
			if g.Check == gate.CheckOutside {
				held = append(held, g)
			}
		}
		if !slices.Equal(s.session.spec.Protected, []string{"e2e/cli_test.go"}) || !slices.Equal(s.session.spec.OutsideTests, []string{"e2e"}) || len(held) != 1 || held[0].Passed || held[0].Mend != ticket.MendChief || !rec.Pushed {
			t.Errorf("the shadow's closed files %q, its gate %+v", s.session.spec.Protected, rec.Gate)
		}
	})
	t.Run("the outside's tests share the bound of the protected ones", func(t *testing.T) {
		t.Parallel()
		base := map[string]string{gate.File: "protected = [\"regression/\"]\n"}
		for i := 0; i < policy.MaxProtected/2; i++ {
			base[fmt.Sprintf("regression/t%03d_test.txt", i)] = "x\n"
			base[fmt.Sprintf("e2e/t%03d_test.txt", i)] = "x\n"
		}
		base["e2e/one_more_test.txt"] = "x\n"
		s := newScratch(t, base)
		s.outsideCharter()
		tk := s.ticket(goodBody)
		res, err := s.driver.Run(t.Context(), tk.ID)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(s.session.spec.Protected) != 0 {
			t.Errorf("the session was handed %d closed files", len(s.session.spec.Protected))
		}
		if said := strings.Join(res.Warnings, "\n"); !strings.Contains(said, fmt.Sprintf("%s with the charter's outside_test_paths protects %d files", gate.File, policy.MaxProtected+1)) {
			t.Errorf("the run does not say the session is not held to them: %q", res.Warnings)
		}
	})
}
