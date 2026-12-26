package run

import (
	"context"
	"errors"
	"fmt"

	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// FailToPassGroupRequest names a machine test across processes. The receiving
// process reads its own copies of the runs and builds the gate specs locally.
type FailToPassGroupRequest struct {
	Share FailToPassShare `json:"share"`
	IDs   []string        `json:"tickets"`
}

func (g FailToPassGroup) Request() FailToPassGroupRequest {
	r := FailToPassGroupRequest{Share: g.Share}
	for _, t := range g.Tickets {
		r.IDs = append(r.IDs, t.Ticket.ID)
	}
	return r
}

// DueTicket reads a due ticket by ID, with the look needed to count its end.
func (f *FailToPass) DueTicket(ctx context.Context, id string) (FailToPassTicket, error) {
	due, err := f.dueTickets(ctx, []string{id})
	if err != nil {
		return FailToPassTicket{}, err
	}
	return due[0], nil
}

// DueGroup rebuilds the requested group in merge order. A change to the
// settings or to which tickets are due calls for a new request.
func (f *FailToPass) DueGroup(ctx context.Context, r FailToPassGroupRequest) (FailToPassGroup, error) {
	if len(r.IDs) == 0 {
		return FailToPassGroup{}, errors.New("the machine test needs at least one ticket")
	}
	due, err := f.dueTickets(ctx, r.IDs)
	if err != nil {
		return FailToPassGroup{}, err
	}
	for _, t := range due {
		if !r.Share.is(t.Look.share()) {
			return FailToPassGroup{}, fmt.Errorf("ticket %s no longer shares this machine test", t.Ticket.ID)
		}
	}
	return FailToPassGroup{Share: r.Share, Tickets: due}, nil
}

func (f *FailToPass) dueTickets(ctx context.Context, ids []string) ([]FailToPassTicket, error) {
	runs, unread, err := f.readRuns(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var due []FailToPassTicket
	for _, id := range ids {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		if !ticket.ValidID(id) || seen[id] {
			return nil, errors.New("the check needs distinct, valid ticket IDs")
		}
		seen[id] = true
		t, err := f.Records.ReadTicket(id)
		if err != nil {
			return nil, err
		}
		if t.ID != id {
			return nil, fmt.Errorf("the file of ticket %s names a different ticket", id)
		}
		m := ticketAtMerge(t, mergeOf(runs[id]))
		m.Look = f.nightLook(ctx, t, runs[id], len(unread))
		if m.Look.Err != nil {
			return nil, m.Look.Err
		}
		if m.Look.Answer != FailToPassDue {
			return nil, fmt.Errorf("ticket %s is no longer due for the check (%s)", id, m.Look.Answer)
		}
		due = append(due, m)
	}
	orderTickets(due)
	return due, nil
}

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
