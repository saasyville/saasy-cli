package ticket

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// A ticket may carry limits of its own, for work that is large by nature. Each
// key it sets wins over the Builder's; the rest stay the Builder's, and the
// defaults stand behind both.
func TestATicketsLimitsWinOverItsBuilders(t *testing.T) {
	t.Parallel()
	builder := config.Limits{MaxTurns: 100, MaxDiffLines: 800, Timeout: config.Duration(30 * time.Minute)}
	plain := &Ticket{}
	if got, want := plain.LimitsOver(builder), builder.WithDefaults(); got != want {
		t.Errorf("a ticket with no limits runs under its builder's: %+v, want %+v", got, want)
	}
	big := &Ticket{Limits: &config.Limits{MaxDiffLines: 6000, MaxBudgetUSD: 40, CheckTimeout: config.Duration(time.Hour)}}
	got := big.LimitsOver(builder)
	want := config.DefaultLimits
	want.MaxTurns, want.Timeout = 100, config.Duration(30*time.Minute) // the builder's
	want.MaxDiffLines, want.MaxBudgetUSD, want.CheckTimeout = 6000, 40, config.Duration(time.Hour)
	if got != want {
		t.Errorf("limits in force = %+v, want %+v", got, want)
	}
}

func TestTicketLimitsAreValidatedAndStored(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	valid := func() *Ticket {
		return &Ticket{
			ID: "ex-3f9a1c2", SchemaVersion: SchemaVersion, Project: "p", To: "api", Type: TypeTask, Status: StatusReady,
			Priority: PriorityNormal, Title: "the first build", Version: 1, Author: "mayor", Machine: "m1", CreatedAt: now, UpdatedAt: now,
			Limits: &config.Limits{MaxDiffLines: 6000, Timeout: config.Duration(2 * time.Hour)},
		}
	}
	tk := valid()
	tk.Normalize()
	if err := tk.Validate(); err != nil {
		t.Fatalf("a task with limits is valid: %v", err)
	}
	raw, err := json.Marshal(tk)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"limits":{"timeout":"2h0m0s","max_diff_lines":6000}`) {
		t.Errorf("the record holds the keys that are set and no others: %s", raw)
	}
	back, err := ValidateTicketJSON(raw)
	if err != nil || back.Limits == nil || *back.Limits != *tk.Limits {
		t.Errorf("limits after a round trip through the schema: %+v, %v", back, err)
	}

	note := valid()
	note.Type, note.Status = TypeNote, StatusOpen
	if err := note.Validate(); err == nil || !strings.Contains(err.Error(), "only a task is run") {
		t.Errorf("a note with limits must be refused, got %v", err)
	}
	negative := valid()
	negative.Limits.MaxTurns = -1
	if err := negative.Validate(); err == nil || !strings.Contains(err.Error(), "below zero") {
		t.Errorf("a limit below zero must be refused, got %v", err)
	}
	empty := valid()
	empty.Limits = &config.Limits{}
	empty.Normalize()
	if empty.Limits != nil {
		t.Error("a limits table with nothing set is no table")
	}
	for name, record := range map[string]string{
		"a key the limits lack":  strings.Replace(string(raw), `"max_diff_lines":6000`, `"max_lines":6000`, 1),
		"a limit of zero":        strings.Replace(string(raw), `"max_diff_lines":6000`, `"max_diff_lines":0`, 1),
		"a time that is no time": strings.Replace(string(raw), `"timeout":"2h0m0s"`, `"timeout":"soon"`, 1),
		"an empty table":         strings.Replace(string(raw), `{"timeout":"2h0m0s","max_diff_lines":6000}`, `{}`, 1),
	} {
		if _, err := ValidateTicketJSON([]byte(record)); err == nil {
			t.Errorf("%s must be refused in a record", name)
		}
	}
}

// run_timeout is in the limits a ticket carries and in the limits a run record
// says it was held to, and both schemas take it.
func TestTheSchemasTakeARunTimeout(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	tk := &Ticket{
		ID: "ex-3f9a1c2", SchemaVersion: SchemaVersion, Project: "p", To: "api", Type: TypeTask, Status: StatusReady,
		Priority: PriorityNormal, Title: "a long one", Version: 1, Author: "mayor", Machine: "m1", CreatedAt: now, UpdatedAt: now,
		Limits: &config.Limits{RunTimeout: config.Duration(3 * time.Hour)},
	}
	tk.Normalize()
	raw, err := Encode(tk)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ValidateTicketJSON(raw)
	if err != nil || back.Limits == nil || back.Limits.RunTimeout != config.Duration(3*time.Hour) {
		t.Fatalf("a ticket's run_timeout through the schema: %+v, %v\n%s", back, err, raw)
	}
	limits := tk.LimitsOver(config.Limits{})
	rec := &RunRecord{
		RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10", SchemaVersion: SchemaVersion, Project: "p", Ticket: tk.ID, BuilderPart: BuilderPart{Builder: "api", Gate: []GateResult{}},
		RunEntry: claude, Attempt: AttemptFirst, StartedAt: now, Limits: &limits, Machine: "m1",
	}
	if raw, err = Encode(rec); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"run_timeout": "3h0m0s"`) {
		t.Errorf("the record holds the bound it was held to:\n%s", raw)
	}
	run, err := ValidateRunJSON(raw)
	if err != nil || run.Limits == nil || *run.Limits != limits {
		t.Errorf("a run record's run_timeout through the schema: %+v, %v", run, err)
	}
	if _, err := ValidateRunJSON([]byte(strings.Replace(string(raw), `"3h0m0s"`, `"soon"`, 1))); err == nil {
		t.Error("a bound that is no time must be refused in a record")
	}
}

// ci_wait_timeout is in a ticket's limits and in the limits of a run's record,
// which holds the run's waits for a CI lane beside them and the cause of a run
// that got none in time; both schemas take them, a record of no wait says
// nothing of it, and one whose wait names no start, or an end before its
// start, is refused.
func TestTheRecordTakesTheWaitsForACILaneAndTheirLimit(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	tk := &Ticket{
		ID: "ex-3f9a1c2", SchemaVersion: SchemaVersion, Project: "p", To: "api", Type: TypeTask, Status: StatusReady,
		Priority: PriorityNormal, Title: "one that waits", Version: 1, Author: "chief", Machine: "host-a", CreatedAt: now, UpdatedAt: now,
		Limits: &config.Limits{CIWaitTimeout: config.Duration(5 * time.Hour)},
	}
	tk.Normalize()
	raw, err := Encode(tk)
	must(t, err)
	if back, err := ValidateTicketJSON(raw); err != nil || back.Limits == nil || back.Limits.CIWaitTimeout != config.Duration(5*time.Hour) {
		t.Fatalf("a ticket's ci_wait_timeout through the schema: %+v, %v\n%s", back, err, raw)
	}
	limits, ended := tk.LimitsOver(config.Limits{}), now.Add(time.Hour)
	rec := &RunRecord{
		RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10", SchemaVersion: SchemaVersion, Project: "p", Ticket: tk.ID, BuilderPart: BuilderPart{Builder: "api"},
		RunEntry: claude, Attempt: AttemptFirst, StartedAt: now, Limits: &limits, Machine: "host-a",
	}
	rec.Normalize()
	if raw, err = Encode(rec); err != nil || strings.Contains(string(raw), "ci_waits") {
		t.Fatalf("a record of a run that did not wait: %v\n%s", err, raw)
	}
	rec.Status, rec.Failure = StatusFailed, &RunFailure{Stage: "gate", Reason: "no lane", Cause: CauseCIWait}
	rec.CIWaits = []CIWait{{From: now, To: &ended}, {From: ended}}
	must(t, rec.Validate())
	raw, err = Encode(rec)
	must(t, err)
	back, err := ValidateRunJSON(raw)
	if err != nil || len(back.CIWaits) != 2 || !back.CIWaits[0].From.Equal(now) || !back.CIWaits[0].To.Equal(ended) || back.CIWaits[1].To != nil || back.Failure.Cause != CauseCIWait || *back.Limits != limits {
		t.Errorf("the record through the schema: %+v, %v\n%s", back, err, raw)
	}
	for name, w := range map[string]CIWait{"a wait with no start": {To: &ended}, "a wait that ends before it starts": {From: ended, To: &now}} {
		rec.CIWaits = []CIWait{w}
		if rec.Validate() == nil {
			t.Errorf("%s is taken", name)
		}
	}
}

// A run's latest end is its start and its time limit, and beyond them each of
// its waits for a CI lane: an ended one for as long as it was, and one with no
// end for the longest its limits allow; a record that says no limits is held
// to the defaults.
func TestTheLatestEndOfARunLeavesItsWaitsOut(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { to := start.Add(d); return &to }
	limits := &config.Limits{RunTimeout: config.Duration(3 * time.Hour), CIWaitTimeout: config.Duration(5 * time.Hour)}
	for name, c := range map[string]struct {
		limits *config.Limits
		waits  []CIWait
		want   time.Duration
	}{
		"no wait":                    {limits, nil, 3 * time.Hour},
		"an ended wait":              {limits, []CIWait{{From: *at(time.Hour), To: at(3 * time.Hour)}}, 5 * time.Hour},
		"a wait with no end":         {limits, []CIWait{{From: *at(time.Hour)}}, 8 * time.Hour},
		"one of each":                {limits, []CIWait{{From: *at(time.Hour), To: at(2 * time.Hour)}, {From: *at(150 * time.Minute)}}, 9 * time.Hour},
		"no limits, no wait":         {nil, nil, 2 * time.Hour},
		"no limits, no end to it":    {nil, []CIWait{{From: *at(time.Hour)}}, 14 * time.Hour},
		"limits that leave both out": {&config.Limits{MaxTurns: 9}, []CIWait{{From: *at(time.Hour)}}, 14 * time.Hour},
	} {
		r := &RunRecord{StartedAt: start, Limits: c.limits, BuilderPart: BuilderPart{CIWaits: c.waits}}
		if got := r.LatestEnd().Sub(start); got != c.want {
			t.Errorf("%s: ends at the latest %s after its start, want %s", name, got, c.want)
		}
	}
}

// How limits are set on the command line is tested with the commands, which
// need a charter to read (limits_cmd_test.go).
