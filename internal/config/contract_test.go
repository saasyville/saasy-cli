package config

import (
	"strings"
	"testing"
)

// A file is under an outside's test path where it is the path or lies in its
// folder, a trailing slash meaning nothing more; a folder of a longer name
// beside it, or one of the same name deeper, is not.
func TestAFileIsUnderAnOutsidesTestPathAsUnderAContractPath(t *testing.T) {
	b := Builder{OutsideTestPaths: []string{"e2e/", "test/black box"}}
	for file, want := range map[string]bool{
		"e2e/cli_test.go":                true,
		"e2e/deep/files_test.go":         true,
		"e2e":                            true,
		"test/black box/run_test.go":     true,
		"e2e2/cli_test.go":               false,
		"internal/e2e/cli_test.go":       false,
		"test/black boxes/run_test.go":   false,
		"test/black box_notes/x_test.go": false,
	} {
		if got := b.UnderOutsideTestPath(file); got != want {
			t.Errorf("%s under %q: %v, want %v", file, b.OutsideTestPaths, got, want)
		}
		if (Builder{ContractPaths: b.OutsideTestPaths}).UnderContractPath(file) != want || (Builder{ContractPaths: b.OutsideTestPaths}).UnderOutsideTestPath(file) {
			t.Errorf("%s: the two keys are read alike, each its own", file)
		}
	}
}

// json-schema, the gate's own check, is a contract check: with contract
// paths it enforces the contract, and the half-set contract's report names
// it beside a command.
func TestJSONSchemaIsAContractCheck(t *testing.T) {
	b := Builder{ContractPaths: []string{"internal/ticket/schema/"}, ContractCheck: ContractJSONSchema}
	if b.ContractLevel() != ContractEnforced {
		t.Errorf("contract paths with json-schema: %s", b.ContractLevel())
	}
	problems := Builders{"api": {ContractPaths: b.ContractPaths}}.ContractProblems()
	if len(problems) != 1 || !strings.Contains(problems[0], "Set contract_check to the breaking-change command, or to json-schema for the gate's own check of JSON Schema files") {
		t.Errorf("the report: %q", problems)
	}
}
