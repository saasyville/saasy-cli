package run

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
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
