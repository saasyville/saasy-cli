package run

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A run's bound is run_timeout of the limits table, counted from the command's
// start, with the run's waits for a CI lane left out. A timer ends the run's
// context at it (clock), so every stage that honours the context honours it as
// it honours an interrupt: the session by the launcher's stop, a gate command
// by its own, a git call by its context. The records writes are not cut short
// by it (attempt.records), nor a shadow's copy for its grade, made once its
// record reads done (shadowBound). The daemon's backstop is for a run that does
// not end at its bound all the same.
//
// The timer is the monotonic clock's, which stands still while a Mac
// sleeps, and the time rule of the recovery fails a run by
// the wall clock from another machine. So at each stage boundary the run
// holds itself to the wall clock too, by what its record has
// (attempt.pastBound).

// TimeLimitError is the cause of a run's context once its bound has passed,
// which is how the run's failure tells it from an interrupt.
type TimeLimitError struct {
	Limit config.Duration
}

func (e *TimeLimitError) Error() string {
	return fmt.Sprintf("the run's time limit of %s passed", e.Limit)
}

// started is when the run's bound is counted from: the command's start, or
// now for a Driver that was given none.
func (d *Driver) started() time.Time {
	if d.Started.IsZero() {
		return time.Now()
	}
	return d.Started
}

// clock is what is left of a run's bound: a timer that ends the run's context
// when it comes to its end, and that stands still while the run waits for a CI
// lane. A context's own deadline could not be moved for that, so the run's
// context has none.
type clock struct {
	mu    sync.Mutex
	timer *time.Timer
	// end is when the timer comes to its end while it goes, and left what was
	// left of it when it was stopped.
	end   time.Time
	left  time.Duration
	still bool
}

type clockKey struct{}

// clockOf is the clock that ends ctx, nil for none, whose calls do nothing.
func clockOf(ctx context.Context) *clock {
	c, _ := ctx.Value(clockKey{}).(*clock)
	return c
}

// pause stops the clock, unless it has come to its end already.
func (c *clock) pause() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.still && c.timer.Stop() {
		c.still, c.left = true, time.Until(c.end)
	}
}

func (c *clock) resume() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.still {
		c.still, c.end = false, time.Now().Add(c.left)
		c.timer.Reset(c.left)
	}
}

// bound refuses limits whose run_timeout is not above the session's and a
// gate command's time limits together, and otherwise returns ctx as the run's
// clock ends it: run_timeout after started, and later by each time the clock
// stood still. The refusal comes before the claim, and names the three numbers.
func bound(ctx context.Context, started time.Time, t *ticket.Ticket, limits config.Limits) (context.Context, context.CancelFunc, error) {
	if err := limits.CheckBound(); err != nil {
		return ctx, func() {}, fmt.Errorf("%w (the limits are the ticket's over builder %s's, with the defaults; `saasy ticket update %s --limit run_timeout=<duration>` sets the ticket's own)", err, t.To, t.ID)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	c := &clock{end: started.Add(limits.RunTimeout.Std())}
	past := func() { cancel(&TimeLimitError{Limit: limits.RunTimeout}) }
	left := time.Until(c.end)
	if left <= 0 {
		past()
	}
	c.timer = time.AfterFunc(left, past)
	return context.WithValue(ctx, clockKey{}, c), func() {
		c.pause()
		cancel(nil)
	}, nil
}

// pastCaps refuses limits, the ticket's over its Builder's, that pass one of
// the Builder's caps in the charter: before the claim, where
// the whole table is first known, as bound's refusal is, naming the key, the
// ticket's value, and the cap. A run, a round, and a gate-again each take it.
func pastCaps(t *ticket.Ticket, builder config.Builder, limits config.Limits) error {
	var past *config.CapError
	if err := limits.CheckCaps(builder.Caps); errors.As(err, &past) {
		return fmt.Errorf("%w in the charter's [builders.%s.caps], which only the Chief raises; `saasy ticket update %s --limit %s=%s` brings the ticket's own to it", err, t.To, t.ID, past.Key, past.Cap)
	}
	return nil
}

// pastBound reports whether the run's bound has passed by the wall clock, as
// its record has it (RunRecord.LatestEnd), while its own clock has not come to
// its end; and when it has, ends the run's context with the time limit's cause,
// as the clock would, so that the failure at the boundary says so (fail) and
// whatever follows is cut short. A context already ended, by the clock or
// an interrupt, is left to say its own cause in the stage that follows.
func (a *attempt) pastBound() bool {
	if a.stop == nil || a.ctx.Err() != nil || a.now().Before(a.rec.LatestEnd()) {
		return false
	}
	a.stop(&TimeLimitError{Limit: a.limit})
	return true
}

// boundPassed is the failure's reason at a stage boundary the wall clock
// found past the bound (pastBound), after the bound's own words.
func (a *attempt) boundPassed() string {
	waits := ""
	if len(a.rec.CIWaits) > 0 {
		waits = ", its waits for a CI lane left out"
	}
	return fmt.Sprintf("It passed by the wall clock, from the run's start at %s%s; the run's own deadline counts on a clock that stands still while the machine sleeps", a.rec.StartedAt.UTC().Format(time.RFC3339), waits)
}

// stopped says why ctx ended: the run's time limit, or an interrupt (a
// signal, or the terminal closed).
func stopped(ctx context.Context) string {
	var limit *TimeLimitError
	if errors.As(context.Cause(ctx), &limit) {
		return limit.Error()
	}
	return "the run was interrupted"
}

// stopCause is why ctx ended as the record says it (failure.cause), told
// apart as stopped tells it: ticket.CauseTimeLimit, or ticket.CauseInterrupt.
func stopCause(ctx context.Context) string {
	var limit *TimeLimitError
	if errors.As(context.Cause(ctx), &limit) {
		return ticket.CauseTimeLimit
	}
	return ticket.CauseInterrupt
}
