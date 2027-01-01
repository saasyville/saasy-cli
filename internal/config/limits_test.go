package config

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

// A key a Builder's limits table leaves out takes the code's default, and
// every default is a real cap. How the table is read from a charter is tested
// where it is read (charter.Parse).
func TestEveryDefaultLimitIsARealLimit(t *testing.T) {
	for _, k := range DefaultLimits.keys() {
		if k.value <= 0 {
			t.Errorf("the default for %s is %v; a run with no cap is not started", k.name, k.value)
		}
	}
	if err := DefaultLimits.Check(); err != nil {
		t.Error(err)
	}
	if got := (Limits{}).WithDefaults(); got != DefaultLimits {
		t.Errorf("limits in force with none written = %+v, want the defaults %+v", got, DefaultLimits)
	}
}

// Only the file can tell a limit written as zero from one left out.
func TestALimitWrittenAsZeroIsFound(t *testing.T) {
	l := Limits{MaxTurns: 40}
	if key, found := l.WrittenAsZero(func(key string) bool { return key == "max_turns" }); found {
		t.Errorf("a limit that is set was called zero: %s", key)
	}
	key, found := l.WrittenAsZero(func(key string) bool { return key == "timeout" })
	if !found || key != "timeout" {
		t.Errorf("a key the file holds, with no value in the table = %q, %v", key, found)
	}
	if _, found := l.WrittenAsZero(func(string) bool { return false }); found {
		t.Error("a key the file does not hold is a limit left out")
	}
}

// run_timeout is a key of the limits table with the others' rules: a duration
// with its unit, above zero, set by --limit, laid over by a ticket's, two
// hours when left out, and a zero the file wrote is found.
func TestRunTimeoutIsALimitWithTheOthersRules(t *testing.T) {
	var set Limits
	if err := set.Set("run_timeout", "3h30m"); err != nil || set.RunTimeout != Duration(3*time.Hour+30*time.Minute) {
		t.Fatalf("--limit run_timeout=3h30m: %+v, %v", set, err)
	}
	if got := set.Describe(); got != "run_timeout 3h30m0s" {
		t.Errorf("described as %q", got)
	}
	for value, want := range map[string]string{
		"0s":   "takes a duration above zero",
		"-1h":  "takes a duration above zero",
		"120":  "not a duration",
		"soon": "not a duration",
	} {
		var l Limits
		if err := l.Set("run_timeout", value); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("run_timeout=%s: want an error holding %q, got %v", value, want, err)
		}
	}
	if err := (Limits{RunTimeout: Duration(-time.Hour)}).Check(); err == nil || !strings.Contains(err.Error(), "limits.run_timeout is below zero") {
		t.Errorf("a bound below zero in a table: %v", err)
	}
	if key, found := (Limits{}).WrittenAsZero(func(k string) bool { return k == "run_timeout" }); !found || key != "run_timeout" {
		t.Errorf("a bound written as zero: %q, %v", key, found)
	}
	if DefaultLimits.RunTimeout != Duration(2*time.Hour) || (Limits{}).WithDefaults().RunTimeout != Duration(2*time.Hour) {
		t.Errorf("the default bound is %s, want two hours", DefaultLimits.RunTimeout)
	}
	builder := Limits{RunTimeout: Duration(3 * time.Hour)}
	if got := (Limits{RunTimeout: Duration(5 * time.Hour)}).Over(builder).RunTimeout; got != Duration(5*time.Hour) {
		t.Errorf("a ticket's bound over its builder's: %s", got)
	}
	if got := (Limits{MaxTurns: 9}).Over(builder).RunTimeout; got != Duration(3*time.Hour) {
		t.Errorf("a ticket that sets no bound keeps its builder's: %s", got)
	}
}

// The limits' rounds key is gone. A command line's --limit rounds= is
// refused, naming rounds_before_approval in the Builder's table; a record
// written before holds it, read and kept as written, and it counts for
// nothing: no default, no ticket's over its Builder's, no key a person is
// shown or a zero is looked for. The threshold is the Builder's table's, 2
// when left out, and one below zero is refused.
func TestTheThresholdIsTheBuildersTableAndTheRoundsKeyIsGone(t *testing.T) {
	for _, value := range []string{"5", "0", "two"} {
		if err := (&Limits{}).Set("rounds", value); err == nil || !strings.Contains(err.Error(), "limit rounds is no limit any more") || !strings.Contains(err.Error(), "rounds_before_approval in the Builder's table") {
			t.Errorf("--limit rounds=%s: %v", value, err)
		}
	}
	var old Limits
	if err := json.Unmarshal([]byte(`{"max_turns":9,"rounds":4}`), &old); err != nil || old.OldRounds != 4 {
		t.Fatalf("a record's limits.rounds: %+v, %v", old, err)
	}
	if raw, err := json.Marshal(old); err != nil || string(raw) != `{"max_turns":9,"rounds":4}` {
		t.Errorf("a record's limits.rounds is not kept as written: %s, %v", raw, err)
	}
	if got := old.Over(Limits{RunsPerRound: 2}).WithDefaults(); got.OldRounds != 0 || got.MaxTurns != 9 || old.Describe() != "max_turns 9" {
		t.Errorf("a ticket's old rounds counts: %+v, %q", got, old.Describe())
	}
	if key, found := (Limits{}).WrittenAsZero(func(k string) bool { return k == "rounds" }); found {
		t.Errorf("rounds is still looked for as a key: %q", key)
	}
	if got := (Builder{}).Threshold(); got != 2 {
		t.Errorf("the default threshold: %d, want 2", got)
	}
	if got := (Builder{RoundsBeforeApproval: 3}).Threshold(); got != 3 {
		t.Errorf("a Builder's threshold: %d, want 3", got)
	}
}

// runs_per_round is a key of the limits table with the others' rules, a count
// above zero set by --limit, laid over by a ticket's, and three when left
// out.
func TestRunsPerRoundIsALimitWithTheOthersRules(t *testing.T) {
	var set Limits
	if err := set.Set("runs_per_round", "2"); err != nil || set.RunsPerRound != 2 || set.Describe() != "runs_per_round 2" {
		t.Fatalf("--limit runs_per_round=2: %+v, %v", set, err)
	}
	if err := (&Limits{}).Set("runs_per_round", "0"); err == nil || !strings.Contains(err.Error(), "limit runs_per_round takes a whole number above zero") {
		t.Errorf("runs_per_round=0: %v", err)
	}
	if got := (Limits{}).WithDefaults().RunsPerRound; got != 3 {
		t.Errorf("the default runs_per_round: %d, want three", got)
	}
	if got := (Limits{RunsPerRound: 5}).Over(Limits{RunsPerRound: 2}).RunsPerRound; got != 5 {
		t.Errorf("a ticket's runs_per_round over its builder's: %d", got)
	}
	if got := (Limits{MaxTurns: 9}).Over(Limits{RunsPerRound: 2}).RunsPerRound; got != 2 {
		t.Errorf("a ticket that sets no runs_per_round keeps its builder's: %d", got)
	}
}

// ci_wait_timeout is a key of the limits table with the other times' rules:
// twelve hours when left out, a ticket's over its Builder's, held to its cap,
// and no part of what run_timeout must be above.
func TestTheWaitForACILaneIsALimitWithTheOthersRules(t *testing.T) {
	var set Limits
	if err := set.Set("ci_wait_timeout", "3h30m"); err != nil || set.CIWaitTimeout != Duration(3*time.Hour+30*time.Minute) || set.Describe() != "ci_wait_timeout 3h30m0s" {
		t.Fatalf("--limit ci_wait_timeout=3h30m: %+v, %v", set, err)
	}
	for _, value := range []string{"0s", "-1h", "120"} {
		if err := (&Limits{}).Set("ci_wait_timeout", value); err == nil || !strings.Contains(err.Error(), "limit ci_wait_timeout") {
			t.Errorf("ci_wait_timeout=%s: %v", value, err)
		}
	}
	if got := (Limits{}).WithDefaults().CIWaitTimeout; got != Duration(12*time.Hour) {
		t.Errorf("the default wait: %s, want twelve hours", got)
	}
	builder := Limits{CIWaitTimeout: Duration(3 * time.Hour)}
	if got := (Limits{CIWaitTimeout: Duration(5 * time.Hour)}).Over(builder).CIWaitTimeout; got != Duration(5*time.Hour) {
		t.Errorf("a ticket's wait over its builder's: %s", got)
	}
	if got := (Limits{MaxTurns: 9}).Over(builder).CIWaitTimeout; got != Duration(3*time.Hour) {
		t.Errorf("a ticket that sets no wait keeps its builder's: %s", got)
	}
	if err := (Limits{RunTimeout: Duration(76 * time.Minute), CIWaitTimeout: Duration(100 * time.Hour)}).CheckBound(); err != nil {
		t.Errorf("a long wait counted against the run's bound: %v", err)
	}
}

// A run's bound must be above its session's time limit and one gate command's
// together, judged with the defaults laid in, and the refusal names the three
// numbers.
func TestTheBoundMustExceedTheSessionAndAGateCommand(t *testing.T) {
	minutes := func(n int) Duration { return Duration(time.Duration(n) * time.Minute) }
	for name, c := range map[string]struct {
		limits Limits
		want   string
	}{
		"the defaults":                     {Limits{}, ""},
		"one minute above":                 {Limits{RunTimeout: minutes(76)}, ""},
		"a bound of seconds":               {Limits{Timeout: Duration(time.Second), CheckTimeout: Duration(time.Second), RunTimeout: Duration(5 * time.Second)}, ""},
		"under the defaults":               {Limits{RunTimeout: minutes(60)}, "limits.run_timeout is 1h0m0s, and a run's bound must be above its session's time limit and one gate command's together: timeout 1h0m0s plus check_timeout 15m0s"},
		"equal to the two":                 {Limits{RunTimeout: minutes(75)}, "limits.run_timeout is 1h15m0s"},
		"a session's limit over the bound": {Limits{Timeout: minutes(150)}, "limits.run_timeout is 2h0m0s, and a run's bound must be above its session's time limit and one gate command's together: timeout 2h30m0s plus check_timeout 15m0s"},
		"a sum too large to hold":          {Limits{Timeout: Duration(math.MaxInt64 - 1), RunTimeout: Duration(math.MaxInt64)}, "limits.run_timeout is"},
	} {
		err := c.limits.CheckBound()
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: want a refusal holding %q, got %v", name, c.want, err)
		}
	}
}

// A ticket's limits laid over its Builder's are held to the Builder's caps,
// each key of the table, a value at its cap within it and one above refused,
// naming the key, the value, and the cap; a key the caps leave out is
// uncapped; the defaults are laid in and said where the table left the key
// out.
func TestTheLimitsAreHeldToTheirCaps(t *testing.T) {
	for _, k := range DefaultLimits.keys() {
		one, two := "1", "2"
		if strings.HasSuffix(k.name, "timeout") {
			one, two = "1m", "2m"
		}
		var caps, at, over Limits
		for _, set := range []struct {
			l     *Limits
			value string
		}{{&caps, one}, {&at, one}, {&over, two}} {
			if err := set.l.Set(k.name, set.value); err != nil {
				t.Fatal(err)
			}
		}
		if err := at.CheckCaps(caps); err != nil {
			t.Errorf("%s at its cap: %v", k.name, err)
		}
		var past *CapError
		err := over.CheckCaps(caps)
		if !errors.As(err, &past) || past.Key != k.name || past.Default {
			t.Errorf("%s past its cap: %#v", k.name, err)
			continue
		}
		want := "limits." + k.name + " is 2, past its cap of 1"
		if one == "1m" {
			want = "limits." + k.name + " is 2m0s, past its cap of 1m0s"
		}
		if err.Error() != want {
			t.Errorf("%s past its cap: %q, want %q", k.name, err, want)
		}
	}

	builder := Limits{MaxDiffLines: 3000, RunTimeout: Duration(3 * time.Hour)}
	caps := Limits{MaxDiffLines: 4000, RunTimeout: Duration(4 * time.Hour), MaxBudgetUSD: 22.5}
	for name, c := range map[string]struct {
		ticket Limits
		want   string
	}{
		"no limits of the ticket's":          {Limits{}, ""},
		"the ticket's at the cap":            {Limits{MaxDiffLines: 4000, RunTimeout: Duration(4 * time.Hour), MaxBudgetUSD: 22.5}, ""},
		"a key the caps leave out":           {Limits{MaxTurns: 5000, Timeout: Duration(5 * time.Hour), RunTimeout: Duration(4 * time.Hour)}, ""},
		"the ticket's past the cap":          {Limits{MaxDiffLines: 6000}, "limits.max_diff_lines is 6000, past its cap of 4000"},
		"a bound past the cap":               {Limits{RunTimeout: Duration(4*time.Hour + time.Second)}, "limits.run_timeout is 4h0m1s, past its cap of 4h0m0s"},
		"a budget past the cap":              {Limits{MaxBudgetUSD: 22.51}, "limits.max_budget_usd is 22.51, past its cap of 22.5"},
		"the first key past, in table order": {Limits{MaxDiffLines: 6000, MaxBudgetUSD: 30}, "limits.max_budget_usd is 30,"},
	} {
		err := c.ticket.Over(builder).WithDefaults().CheckCaps(caps)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: want a refusal holding %q, got %v", name, c.want, err)
		}
	}

	// A table that leaves the key out takes the default, which is said.
	err := (Limits{}).CheckCaps(Limits{MaxTurns: 100})
	if err == nil || err.Error() != "limits.max_turns is 300 (saasy's default, the table leaving the key out), past its cap of 100" {
		t.Errorf("a default past the cap: %v", err)
	}
	if err := (Limits{MaxTurns: 100}).CheckCaps(Limits{MaxTurns: 100}); err != nil {
		t.Errorf("a written key at its cap, under a default past it: %v", err)
	}
	if err := (Limits{}).CheckCaps(Limits{}); err != nil {
		t.Errorf("no caps: %v", err)
	}
}

// A caps table is held to the limits table's rules, each refusal naming the
// caps' key.
func TestACapsTableHasTheLimitsRules(t *testing.T) {
	for name, c := range map[string]struct {
		caps Limits
		want string
	}{
		"a cap below zero":        {Limits{MaxDiffLines: -1}, "caps.max_diff_lines is below zero; a cap is a number above zero, and leaving the key out leaves it uncapped"},
		"a cap that is no number": {Limits{MaxBudgetUSD: math.NaN()}, "caps.max_budget_usd is not a number"},
		"a time cap past a year":  {Limits{RunTimeout: Duration(math.MaxInt64)}, "caps.run_timeout is"},
		"a budget under a cent":   {Limits{MaxBudgetUSD: 0.001}, "caps.max_budget_usd is 0.001; the smallest budget is 0.01"},
		"caps that are fine":      {Limits{MaxTurns: 1, Timeout: Duration(time.Second)}, ""},
	} {
		err := c.caps.checkCaps()
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: want a refusal holding %q, got %v", name, c.want, err)
		}
	}
	if got := ZeroCap("rounds"); !strings.Contains(got, "caps.rounds is zero") || !strings.Contains(got, "uncapped") {
		t.Errorf("a cap written as zero: %q", got)
	}
}

// A time limit above a year is refused, whether set by --limit or held in a
// table (Check, which the charter's and a ticket's tables go through), so
// that no sum the run or the daemon makes of the limits wraps a duration or a
// clock. A year itself is a limit.
func TestATimeLimitAboveAYearIsRefused(t *testing.T) {
	for _, key := range []string{"timeout", "check_timeout", "run_timeout", "ci_wait_timeout"} {
		var l Limits
		if err := l.Set(key, "8760h"); err != nil {
			t.Errorf("%s of a year: %v", key, err)
		}
		err := (&Limits{}).Set(key, "8761h")
		if err == nil || !strings.Contains(err.Error(), "limits."+key+" is 8761h0m0s") || !strings.Contains(err.Error(), "at most a year") {
			t.Errorf("%s above a year, set: %v", key, err)
		}
		var table Limits
		switch key {
		case "timeout":
			table.Timeout = Duration(math.MaxInt64)
		case "check_timeout":
			table.CheckTimeout = Duration(math.MaxInt64)
		case "ci_wait_timeout":
			table.CIWaitTimeout = Duration(math.MaxInt64)
		default:
			table.RunTimeout = Duration(math.MaxInt64)
		}
		if err := table.Check(); err == nil || !strings.Contains(err.Error(), "limits."+key+" is") {
			t.Errorf("%s as long as a duration holds, in a table: %v", key, err)
		}
	}
}
