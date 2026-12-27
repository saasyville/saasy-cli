package run

import (
	"github.com/saasyville/saasy-cli/internal/gate"
)

// FailToPassResult and FailToPassMachineResult carry only the end and its
// explanation, in one bounded line. Verdict and machine test details travel in
// the two files, which keep a reason whole (FailToPassRedact.kept).
type FailToPassResult struct {
	End    FailToPassEnd `json:"end"`
	Reason string        `json:"reason,omitempty"`
}

type FailToPassMachineResult struct {
	End    FailToPassMachineEnd `json:"end"`
	Reason string               `json:"reason,omitempty"`
}

func (f *FailToPass) CheckResult(c FailToPassChecked) FailToPassResult {
	return FailToPassResult{End: c.End, Reason: f.Redact.line(checkReason(c))}
}

func (f *FailToPass) MachineResult(test FailToPassMachineTest) FailToPassMachineResult {
	out := FailToPassMachineResult{End: test.End}
	if test.End == MachineTestNone {
		for _, try := range test.Tests {
			if out.Reason = f.Redact.line(reportReason(try.Err, try.Report.Results)); out.Reason != "" {
				break
			}
		}
	}
	return out
}

// checkReason is why a check gave no answer, as it was found, with its secrets
// in it and its line breaks.
func checkReason(c FailToPassChecked) string {
	switch {
	case c.Err != nil:
		return c.Err.Error()
	case c.End == FailToPassBound:
		return "the check reached its time limit"
	case c.End == FailToPassMachine:
		for _, r := range c.Report.Results {
			if !r.Passed && r.Mend == gate.MendMachine && r.Detail != "" {
				if oneLine(r.Detail) != "" {
					return r.Detail
				}
				break
			}
		}
		return reportReason(nil, c.Report.Results)
	}
	return ""
}

// reportReason is why a run of the gate gave no answer, as checkReason gives
// it.
func reportReason(err error, results []gate.Result) string {
	if err != nil {
		return err.Error()
	}
	for _, r := range results {
		if !r.Passed && r.Detail != "" {
			return r.Detail
		}
	}
	return ""
}
