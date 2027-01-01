package ticket

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// The writes of a run's record while the run goes on, here and at origin. Another
// machine may have failed the run meanwhile, and its word is never written over.

// OriginStep is a step of bringing a going run's record to origin, in the order
// they are taken.
type OriginStep int

const (
	StepLock OriginStep = iota
	StepPull
	StepWrite
	StepCommit
	StepCount
	StepPush
)

// sayPull bounds the pull of a going run's record, inside sayWrite. Tests shorten
// it.
var sayPull = 45 * time.Second

// StepError is a step's failure.
type StepError struct {
	Step OriginStep
	Err  error
}

// NotAtOriginError is a run's record that is not known to be at origin, where it
// may be all the same: a push whose answer was lost has landed.
type NotAtOriginError struct {
	// Failed are the steps that failed, in their order, and Last is the last that
	// was tried. A pull that fails stops neither the write nor the commit.
	Failed []StepError
	Last   OriginStep
}

func (e *NotAtOriginError) Error() string {
	return "the run's record is not known to be at origin: " + errors.Join(e.Unwrap()...).Error()
}

func (e *NotAtOriginError) Unwrap() (errs []error) {
	for _, f := range e.Failed {
		errs = append(errs, f.Err)
	}
	return errs
}

// Did reports whether the step was taken and did not fail.
func (e *NotAtOriginError) Did(step OriginStep) bool {
	return step <= e.Last && !slices.ContainsFunc(e.Failed, func(f StepError) bool { return f.Step == step })
}

// tried adds the end of a step, the last yet.
func (e *NotAtOriginError) tried(step OriginStep, err error) {
	if e.Last = step; err != nil {
		e.Failed = append(e.Failed, StepError{step, err})
	}
}

// RunEndedError is a write of a going run's record that was not made, since the
// records say that the run has ended.
type RunEndedError struct{ RunID string }

func (e *RunEndedError) Error() string {
	return fmt.Sprintf("the records say that run %s has ended, so nothing was written over that", e.RunID)
}

// WriteGoingRun is WriteRun for a run that goes on: a RunEndedError where the
// records here say that it has ended.
func (s *Service) WriteGoingRun(ctx context.Context, r *RunRecord) error {
	return s.writeRun(ctx, r, s.putGoing)
}

func (s *Service) putGoing(r *RunRecord) error {
	held, err := s.Store.ReadRun(r.RunID)
	if err != nil {
		return fmt.Errorf("reading whether the run has ended: %w", err)
	}
	if held.EndedAt != nil {
		return &RunEndedError{r.RunID}
	}
	return s.putRun(r)
}

// WriteRunToOrigin is WriteGoingRun for a record that other machines must read
// now. It pulls first, since origin refuses a push once another machine has
// written there, and since the pull may bring the run's end. A failure is a
// NotAtOriginError, a RunEndedError in it where that is why: called again, it
// brings there what is still missing, and what it committed here stays for that.
//
// It ends within sayWrite of the lock's taking. A pull that hangs is stopped at
// sayPull, so that the record is committed here all the same.
func (s *Service) WriteRunToOrigin(ctx context.Context, r *RunRecord) error {
	got := new(NotAtOriginError)
	release, err := s.lock(ctx)
	if got.tried(StepLock, err); err != nil {
		return got
	}
	defer release()
	taken := time.Now()
	ctx, cancel := context.WithDeadline(ctx, taken.Add(sayWrite))
	defer cancel()
	pulling, stop := context.WithDeadline(ctx, taken.Add(sayPull))
	defer stop()
	pulled, err := s.pullSaying(pulling, func(string) {})
	got.tried(StepPull, errors.Join(pulled.FetchErr, err))
	got.tried(s.bringGoing(ctx, r, len(got.Failed) == 0))
	if len(got.Failed) == 0 {
		return nil
	}
	return got
}

// bringGoing takes the steps after the pull, those from the count on only where
// the pull went through, and gives the last it took.
func (s *Service) bringGoing(ctx context.Context, r *RunRecord, pulled bool) (OriginStep, error) {
	if err := s.putGoing(r); err != nil || s.Repo == nil {
		return StepWrite, err
	}
	if _, err := s.Repo.Commit(ctx, s.message(runWrite(r)), s.rel([]string{s.Store.RunPath(r.RunID)})...); err != nil || !pulled {
		return StepCommit, s.lockLeft(err)
	}
	if n, err := s.Repo.Unpushed(ctx); err != nil || n == 0 {
		return StepCount, err
	}
	return StepPush, s.Repo.Push(ctx)
}
