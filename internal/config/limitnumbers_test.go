package config

import "testing"

// The defaults of the gate's and the bridge's caps.
func TestTheDiffAndTheBridgesDefaultsAreTheirNumbers(t *testing.T) {
	t.Parallel()
	if d := DefaultLimits; d.MaxDiffLines != 2000 || d.TasksPerRun != 5 || d.NotesPerRun != 10 || d.CallsPerRun != 500 {
		t.Errorf("the defaults: %+v", d)
	}
}

// Every limit's key refuses 0 on a command line and takes 1; the budget
// takes a cent in a limits table and refuses less.
func TestEveryLimitRefusesZeroAndTakesOne(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"max_turns", "max_budget_usd", "timeout", "max_diff_lines", "tasks_per_run", "notes_per_run", "calls_per_run", "check_timeout", "run_timeout", "ci_wait_timeout", "runs_per_round"} {
		zero, one := "0", "1"
		if key == "timeout" || key == "check_timeout" || key == "run_timeout" || key == "ci_wait_timeout" {
			zero, one = "0s", "1s"
		}
		var l Limits
		if l.Set(key, zero) == nil || l.Set(key, one) != nil {
			t.Errorf("%s: %q not refused, or %q refused: %v", key, zero, one, l.Set(key, one))
		}
	}
	if (Limits{MaxBudgetUSD: 0.01}).Check() != nil || (Limits{MaxBudgetUSD: 0.009}).Check() == nil {
		t.Error("a budget of a cent refused, or of less taken")
	}
}
