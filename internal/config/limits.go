package config

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Limits bound one run of a Builder: the session, what it may file through
// the bridge, the gate that judges its branch, and the run as a whole. They
// sit in one table under the Builder in the charter,
// `[builders.<name>.limits]`, so every cap on a run is the Chief's to set in
// one place. A key that is left out takes its value from DefaultLimits; a key
// that is written must be above zero.
//
// A ticket may carry a table of the same shape, set by a person, for work
// that is large by nature: the ticket's keys win over the Builder's (Over).
// The JSON form is the one a ticket record holds.
//
// And a third, `[builders.<name>.caps]`, the most a ticket's limits may
// reach: the same keys in the same forms, a key left out uncapped
// (CheckCaps).
type Limits struct {
	// MaxTurns and MaxBudgetUSD are the vendor's own caps on a session;
	// Timeout is the longest it may run before it is stopped.
	MaxTurns     int      `toml:"max_turns,omitzero" json:"max_turns,omitempty"`
	MaxBudgetUSD float64  `toml:"max_budget_usd,omitzero" json:"max_budget_usd,omitempty"`
	Timeout      Duration `toml:"timeout,omitzero" json:"timeout,omitempty"`
	// MaxDiffLines is the largest diff the gate accepts, added and deleted
	// lines together.
	MaxDiffLines int `toml:"max_diff_lines,omitzero" json:"max_diff_lines,omitempty"`
	// TasksPerRun, NotesPerRun, and CallsPerRun are the bridge's caps, totals
	// for one run.
	TasksPerRun int `toml:"tasks_per_run,omitzero" json:"tasks_per_run,omitempty"`
	NotesPerRun int `toml:"notes_per_run,omitzero" json:"notes_per_run,omitempty"`
	CallsPerRun int `toml:"calls_per_run,omitzero" json:"calls_per_run,omitempty"`
	// CheckTimeout is the longest one gate command may run.
	CheckTimeout Duration `toml:"check_timeout,omitzero" json:"check_timeout,omitempty"`
	// RunTimeout bounds the whole run, from the command's start to its pull
	// request. It must exceed Timeout and CheckTimeout together (CheckBound).
	RunTimeout Duration `toml:"run_timeout,omitzero" json:"run_timeout,omitempty"`
	// CIWaitTimeout is how long a run waits for a CI lane, by the wall clock,
	// before a look that gets it none ends it. The wait is no part of RunTimeout.
	CIWaitTimeout Duration `toml:"ci_wait_timeout,omitzero" json:"ci_wait_timeout,omitempty"`
	// OldRounds is the key rounds as a ticket or a run's record written
	// before the threshold moved to the Builder's table holds it
	// (RoundsBeforeApproval): read and kept as written, it counts for nothing.
	// A charter's table and a command line are refused it (OldRoundsKey), and
	// so is a run of a ticket that holds it.
	OldRounds int `toml:"-" json:"rounds,omitempty"`
	// RunsPerRound caps the runs one round of a ticket may start a session
	// for, a new run's, a round's, and a retry's alike: a run past it writes
	// the ticket blocked in place of its claim. A request for changes the poll
	// moves the ticket for, and a person's move to ready, start the count
	// again.
	RunsPerRound int `toml:"runs_per_round,omitzero" json:"runs_per_round,omitempty"`
}

// Over returns l laid over base: each key l sets, and base's for the rest.
// It is how a ticket's limits are laid over its Builder's; the result still
// takes the defaults for what neither sets (WithDefaults).
func (l Limits) Over(base Limits) Limits {
	if l.MaxTurns != 0 {
		base.MaxTurns = l.MaxTurns
	}
	if l.MaxBudgetUSD != 0 {
		base.MaxBudgetUSD = l.MaxBudgetUSD
	}
	if l.Timeout != 0 {
		base.Timeout = l.Timeout
	}
	if l.MaxDiffLines != 0 {
		base.MaxDiffLines = l.MaxDiffLines
	}
	if l.TasksPerRun != 0 {
		base.TasksPerRun = l.TasksPerRun
	}
	if l.NotesPerRun != 0 {
		base.NotesPerRun = l.NotesPerRun
	}
	if l.CallsPerRun != 0 {
		base.CallsPerRun = l.CallsPerRun
	}
	if l.CheckTimeout != 0 {
		base.CheckTimeout = l.CheckTimeout
	}
	if l.RunTimeout != 0 {
		base.RunTimeout = l.RunTimeout
	}
	if l.CIWaitTimeout != 0 {
		base.CIWaitTimeout = l.CIWaitTimeout
	}
	if l.RunsPerRound != 0 {
		base.RunsPerRound = l.RunsPerRound
	}
	return base
}

// Set sets one key from text, as a command line gives it: a count, an amount,
// or a duration with its unit. The value must be above zero.
func (l *Limits) Set(key, value string) error {
	count := func(dst *int) error {
		n, err := strconv.Atoi(value)
		if err != nil || n <= 0 {
			return fmt.Errorf("limit %s takes a whole number above zero, got %q", key, value)
		}
		*dst = n
		return nil
	}
	span := func(dst *Duration) error {
		var d Duration
		if err := d.UnmarshalText([]byte(value)); err != nil {
			return fmt.Errorf("limit %s: %w", key, err)
		}
		if d <= 0 {
			return fmt.Errorf("limit %s takes a duration above zero, got %q", key, value)
		}
		*dst = d
		return nil
	}
	var err error
	switch key {
	case "max_turns":
		err = count(&l.MaxTurns)
	case "max_diff_lines":
		err = count(&l.MaxDiffLines)
	case "tasks_per_run":
		err = count(&l.TasksPerRun)
	case "notes_per_run":
		err = count(&l.NotesPerRun)
	case "calls_per_run":
		err = count(&l.CallsPerRun)
	case OldRoundsKey:
		return OldRoundsRefused("limit " + key)
	case "runs_per_round":
		err = count(&l.RunsPerRound)
	case "timeout":
		err = span(&l.Timeout)
	case "check_timeout":
		err = span(&l.CheckTimeout)
	case "run_timeout":
		err = span(&l.RunTimeout)
	case "ci_wait_timeout":
		err = span(&l.CIWaitTimeout)
	case "max_budget_usd":
		f, perr := strconv.ParseFloat(value, 64)
		if perr != nil || f <= 0 {
			return fmt.Errorf("limit %s takes an amount above zero, got %q", key, value)
		}
		l.MaxBudgetUSD = f
	default:
		var names []string
		for _, k := range l.keys() {
			names = append(names, k.name)
		}
		return fmt.Errorf("%q is not a limit; the limits are %s", key, strings.Join(names, ", "))
	}
	if err != nil {
		return err
	}
	return l.Check()
}

// Describe lists the keys that are set, for a person to read.
func (l Limits) Describe() string {
	var parts []string
	for _, k := range l.keys() {
		if k.value == 0 {
			continue
		}
		switch k.name {
		case "timeout":
			parts = append(parts, k.name+" "+l.Timeout.String())
		case "check_timeout":
			parts = append(parts, k.name+" "+l.CheckTimeout.String())
		case "run_timeout":
			parts = append(parts, k.name+" "+l.RunTimeout.String())
		case "ci_wait_timeout":
			parts = append(parts, k.name+" "+l.CIWaitTimeout.String())
		default:
			parts = append(parts, k.name+" "+strconv.FormatFloat(k.value, 'f', -1, 64))
		}
	}
	return strings.Join(parts, ", ")
}

// DefaultLimits sets a ceiling for each key the Builder and ticket both
// omit. These caps guard against runaway runs. None is a target.
var DefaultLimits = Limits{
	MaxTurns: 300, MaxBudgetUSD: 20, Timeout: Duration(60 * time.Minute),
	MaxDiffLines: 2000,
	TasksPerRun:  5, NotesPerRun: 10, CallsPerRun: 500,
	CheckTimeout:  Duration(15 * time.Minute),
	RunTimeout:    Duration(2 * time.Hour),
	CIWaitTimeout: Duration(12 * time.Hour),
	RunsPerRound:  3,
}

// OldRoundsKey is the limits' key that held the rounds' cap, which no table
// and no command line takes any more: how many rounds start on their own is
// RoundsBeforeApproval, in the Builder's table alone.
const OldRoundsKey = "rounds"

// OldRoundsRefused is the refusal of the limits' old rounds key, where names
// it as the caller met it.
func OldRoundsRefused(where string) error {
	return fmt.Errorf("%s is no limit any more: how many rounds of a ticket start on their own is rounds_before_approval in the Builder's table of the charter ([builders.<name>], %d when left out), and a round past it waits for the Chief's `saasy ticket approve`; no ticket carries its own", where, DefaultRoundsBeforeApproval)
}

// minBudgetUSD is the smallest budget a run can be given: the vendor takes
// the cap in cents.
const minBudgetUSD = 0.01

// WithDefaults returns the limits a run is held to: each key as written, and
// DefaultLimits where it was left out.
func (l Limits) WithDefaults() Limits { return l.Over(DefaultLimits) }

// keys are the keys of a limits table, each with its value as a number: zero
// means the key was left out, or written as zero, which Load tells apart.
func (l Limits) keys() []limitKey {
	return []limitKey{
		{"max_turns", float64(l.MaxTurns)},
		{"max_budget_usd", l.MaxBudgetUSD},
		{"timeout", float64(l.Timeout)},
		{"max_diff_lines", float64(l.MaxDiffLines)},
		{"tasks_per_run", float64(l.TasksPerRun)},
		{"notes_per_run", float64(l.NotesPerRun)},
		{"calls_per_run", float64(l.CallsPerRun)},
		{"check_timeout", float64(l.CheckTimeout)},
		{"run_timeout", float64(l.RunTimeout)},
		{"ci_wait_timeout", float64(l.CIWaitTimeout)},
		{"runs_per_round", float64(l.RunsPerRound)},
	}
}

type limitKey struct {
	name  string
	value float64
}

// WrittenAsZero names a key of the table that the file it was read from
// wrote as zero. A limit written as zero is not a limit left out, and only
// the file can tell the two apart: written reports whether the file holds
// the key.
func (l Limits) WrittenAsZero(written func(key string) bool) (key string, found bool) {
	for _, k := range l.keys() {
		if k.value == 0 && written(k.name) {
			return k.name, true
		}
	}
	return "", false
}

// ZeroLimit is the refusal of a limit written as zero.
func ZeroLimit(key string) string {
	return fmt.Sprintf("limits.%s is zero; a limit is a number above zero, and a run with no cap is not started. Remove the line to get the default", key)
}

// ZeroCap is the refusal of a cap written as zero.
func ZeroCap(key string) string {
	return fmt.Sprintf("caps.%s is zero; a cap is a number above zero, and no limit is within a cap of nothing. Remove the line to leave the key uncapped", key)
}

// maxSpan is the longest a time limit may be. A run is bounded in hours,
// and a year is plenty; under it, no sum the run or the daemon makes of the
// limits (CheckBound, the backstop's bound plus its grace) wraps what a
// duration holds, or a clock it is added to.
const maxSpan = Duration(365 * 24 * time.Hour)

// Check refuses a limit below zero, a time limit above maxSpan, and a budget
// the vendor would read as none. A limit is a cap: there is no value that
// means "unlimited".
func (l Limits) Check() error {
	return l.check("limits", "a limit is a number above zero, and leaving the key out gives the default")
}

// checkCaps holds a caps table to a limits table's rules (Check), each
// refusal naming the caps table's key: the same forms, in the same bounds.
func (l Limits) checkCaps() error {
	return l.check("caps", "a cap is a number above zero, and leaving the key out leaves it uncapped")
}

// check is Check for the table named table, left saying what a key left
// out does.
func (l Limits) check(table, left string) error {
	for _, k := range l.keys() {
		// TOML has a notation for infinity and for not-a-number, and neither
		// is a cap.
		if math.IsNaN(k.value) || math.IsInf(k.value, 0) {
			return fmt.Errorf("%s.%s is not a number a run can be held to; write a limit above zero", table, k.name)
		}
		if k.value < 0 {
			return fmt.Errorf("%s.%s is below zero; %s", table, k.name, left)
		}
	}
	for _, k := range []struct {
		name string
		span Duration
	}{{"timeout", l.Timeout}, {"check_timeout", l.CheckTimeout}, {"run_timeout", l.RunTimeout}, {"ci_wait_timeout", l.CIWaitTimeout}} {
		if k.span > maxSpan {
			return fmt.Errorf("%s.%s is %s; a time limit is at most a year (%s), and a run is bounded in hours", table, k.name, k.span, maxSpan)
		}
	}
	if l.MaxBudgetUSD != 0 && l.MaxBudgetUSD < minBudgetUSD {
		return fmt.Errorf("%s.max_budget_usd is %v; the smallest budget is %.2f, one cent", table, l.MaxBudgetUSD, minBudgetUSD)
	}
	return nil
}

// CapError is a limit past its cap (CheckCaps): the key, its value and the
// cap as a person writes them, and whether the value is saasy's default,
// which the table left out.
type CapError struct {
	Key, Value, Cap string
	Default         bool
}

func (e *CapError) Error() string {
	from := ""
	if e.Default {
		from = " (saasy's default, the table leaving the key out)"
	}
	return fmt.Sprintf("limits.%s is %s%s, past its cap of %s", e.Key, e.Value, from, e.Cap)
}

// CheckCaps refuses limits that pass a cap: a key of l, the defaults laid in,
// above the same key of caps, the charter's [builders.<name>.caps]; a key
// caps leaves out is uncapped, and a value at its cap is within it. It is how
// a Builder's own limits are held to its caps when the charter is read, and a
// ticket's over them before the claim, where the whole table is first known.
// The error is a *CapError for the first key past, in the table's order.
func (l Limits) CheckCaps(caps Limits) error {
	laid := l.WithDefaults()
	for _, k := range []struct {
		name       string
		past, left bool
		value, cap any
	}{
		{"max_turns", caps.MaxTurns != 0 && laid.MaxTurns > caps.MaxTurns, l.MaxTurns == 0, laid.MaxTurns, caps.MaxTurns},
		{"max_budget_usd", caps.MaxBudgetUSD != 0 && laid.MaxBudgetUSD > caps.MaxBudgetUSD, l.MaxBudgetUSD == 0, laid.MaxBudgetUSD, caps.MaxBudgetUSD},
		{"timeout", caps.Timeout != 0 && laid.Timeout > caps.Timeout, l.Timeout == 0, laid.Timeout, caps.Timeout},
		{"max_diff_lines", caps.MaxDiffLines != 0 && laid.MaxDiffLines > caps.MaxDiffLines, l.MaxDiffLines == 0, laid.MaxDiffLines, caps.MaxDiffLines},
		{"tasks_per_run", caps.TasksPerRun != 0 && laid.TasksPerRun > caps.TasksPerRun, l.TasksPerRun == 0, laid.TasksPerRun, caps.TasksPerRun},
		{"notes_per_run", caps.NotesPerRun != 0 && laid.NotesPerRun > caps.NotesPerRun, l.NotesPerRun == 0, laid.NotesPerRun, caps.NotesPerRun},
		{"calls_per_run", caps.CallsPerRun != 0 && laid.CallsPerRun > caps.CallsPerRun, l.CallsPerRun == 0, laid.CallsPerRun, caps.CallsPerRun},
		{"check_timeout", caps.CheckTimeout != 0 && laid.CheckTimeout > caps.CheckTimeout, l.CheckTimeout == 0, laid.CheckTimeout, caps.CheckTimeout},
		{"run_timeout", caps.RunTimeout != 0 && laid.RunTimeout > caps.RunTimeout, l.RunTimeout == 0, laid.RunTimeout, caps.RunTimeout},
		{"ci_wait_timeout", caps.CIWaitTimeout != 0 && laid.CIWaitTimeout > caps.CIWaitTimeout, l.CIWaitTimeout == 0, laid.CIWaitTimeout, caps.CIWaitTimeout},
		{"runs_per_round", caps.RunsPerRound != 0 && laid.RunsPerRound > caps.RunsPerRound, l.RunsPerRound == 0, laid.RunsPerRound, caps.RunsPerRound},
	} {
		if k.past {
			return &CapError{Key: k.name, Value: fmt.Sprint(k.value), Cap: fmt.Sprint(k.cap), Default: k.left}
		}
	}
	return nil
}

// CheckBound refuses a table whose run_timeout, once the defaults are laid
// in, is not above timeout and check_timeout together: a bound a session and
// one gate command could use up between them would end the run it was meant
// to let finish. Only the whole table can be judged, so a run judges it
// before its claim, where the ticket's keys and the Builder's first meet.
func (l Limits) CheckBound() error {
	l = l.WithDefaults()
	parts := l.Timeout + l.CheckTimeout
	// A sum past what a duration holds wraps below zero, and is no bound.
	if l.RunTimeout > parts && parts >= l.Timeout {
		return nil
	}
	return fmt.Errorf("limits.run_timeout is %s, and a run's bound must be above its session's time limit and one gate command's together: timeout %s plus check_timeout %s. Raise run_timeout, or lower one of the other two", l.RunTimeout, l.Timeout, l.CheckTimeout)
}

// Duration is a length of time written in the config as text: "45m",
// "1h30m", "90s".
type Duration time.Duration

// Std returns the duration as the standard library's type.
func (d Duration) Std() time.Duration { return time.Duration(d) }

func (d Duration) String() string { return time.Duration(d).String() }

// UnmarshalText reads a duration. A bare number is refused: whether 60 means
// seconds or minutes is not something to guess for a time limit.
func (d *Duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err != nil {
		return fmt.Errorf("%q is not a duration; write a number with its unit, in quotes, such as \"45m\" or \"1h30m\"", text)
	}
	*d = Duration(v)
	return nil
}

// MarshalText writes the duration the way UnmarshalText reads it.
func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }
