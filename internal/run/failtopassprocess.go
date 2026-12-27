package run

import (
	"github.com/saasyville/saasy-cli/internal/gate"
)

// FailToPassResult and FailToPassMachineResult carry only the end and its
// explanation. Verdict and machine test details travel in the two files.
type FailToPassResult struct {
	End    FailToPassEnd `json:"end"`
	Reason string        `json:"reason,omitempty"`
}

type FailToPassMachineResult struct {
	End    FailToPassMachineEnd `json:"end"`
	Reason string               `json:"reason,omitempty"`
}

func (f *FailToPass) CheckResult(c FailToPassChecked) FailToPassResult {
	out := FailToPassResult{End: c.End}
	switch {
	case c.Err != nil:
		out.Reason = f.Redact.line(c.Err.Error())
	case c.End == FailToPassBound:
		out.Reason = "the check reached its time limit"
	case c.End == FailToPassMachine:
		for _, r := range c.Report.Results {
			if !r.Passed && r.Mend == gate.MendMachine && r.Detail != "" {
				out.Reason = f.Redact.line(r.Detail)
				break
			}
		}
		if out.Reason == "" {
			out.Reason = f.reportReason(nil, c.Report.Results)
		}
	}
	return out
}

func (f *FailToPass) MachineResult(test FailToPassMachineTest) FailToPassMachineResult {
	out := FailToPassMachineResult{End: test.End}
	if test.End == MachineTestNone {
		for _, try := range test.Tests {
			if reason := f.reportReason(try.Err, try.Report.Results); reason != "" {
				out.Reason = reason
				break
			}
		}
	}
	return out
}

func (f *FailToPass) reportReason(err error, results []gate.Result) string {
	if err != nil {
		return f.Redact.line(err.Error())
	}
	for _, r := range results {
		if !r.Passed && r.Detail != "" {
			return f.Redact.line(r.Detail)
		}
	}
	return ""
}
