package run

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

func throughJSON[T any](t *testing.T, in T) T {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil || !reflect.DeepEqual(in, out) {
		t.Fatalf("JSON returned %+v, %v for %+v", out, err, in)
	}
	return out
}

func TestADueTicketAndGroupAreRebuiltFromJSONWithoutLookingAtOtherTickets(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.merge(1, 20, nil)
	m.merge(2, 10, nil)
	m.merge(3, 30, nil)
	night, err := m.f.Night(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	group := night.Groups()[0]
	group.Tickets = group.Tickets[:2]
	child := *m.f
	child.lookOnBase = func(_ context.Context, _ gate.Repo, c vcs.Collected) (gate.BaseLook, error) {
		if c.Branch.Ticket == nightTicket(3) {
			t.Error("looked at an unrelated ticket")
		}
		return m.look, nil
	}
	one, err := child.DueTicket(t.Context(), throughJSON(t, nightTicket(1)))
	if err != nil || !reflect.DeepEqual(one, group.Tickets[1]) {
		t.Fatalf("rebuilt ticket: %+v, %v", one, err)
	}
	r := throughJSON(t, group.Request())
	slices.Reverse(r.IDs)
	got, err := child.DueGroup(t.Context(), r)
	if err != nil || !reflect.DeepEqual(got, group) {
		t.Fatalf("rebuilt group: %+v, %v", got, err)
	}
	r.Share.Preset = "other"
	if _, err := child.DueGroup(t.Context(), r); err == nil {
		t.Error("accepted a changed preset")
	}
	m.f.Check(t.Context(), one.Ticket)
	if _, err := child.DueTicket(t.Context(), one.Ticket.ID); err == nil {
		t.Error("returned a ticket already checked")
	}
}

func TestCheckAndMachineResultsKeepTheirEndsAndBoundedReasonsThroughJSON(t *testing.T) {
	t.Parallel()
	f := &FailToPass{}
	err := errors.New("disk\nfull` " + strings.Repeat("a", 300))
	want := "disk full' " + strings.Repeat("a", toldRunes-11) + "..."
	c := throughJSON(t, f.CheckResult(FailToPassChecked{End: FailToPassMachine, Err: err}))
	m := throughJSON(t, f.MachineResult(FailToPassMachineTest{End: MachineTestNone, Tests: []FailToPassMachineTry{{Err: err}}}))
	if c.End != FailToPassMachine || m.End != MachineTestNone || c.Reason != want || m.Reason != want {
		t.Errorf("check %+v, machine %+v", c, m)
	}
}
