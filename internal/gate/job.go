package gate

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// A gate's commands as one CI job, and the time limit they are held to together,
// so that a lane they hold always frees.

type Job struct {
	Commands int
	// Limit is the longest they may take together.
	Limit time.Duration
}

// JobLimit is the limit of a job of that many commands, checkTimeout being the
// time limit of one: a time they end inside where each step of theirs keeps its
// own limit, so that it stops only a job that no limit of a step's stopped.
func JobLimit(commands int, checkTimeout time.Duration) time.Duration {
	return time.Duration(commands) * stageBound(checkTimeout)
}

type jobLimitError struct{ job Job }

func (e *jobLimitError) Error() string {
	return fmt.Sprintf("the gate's commands, %d in all, had not ended in %s, the longest they may take together", e.job.Commands, e.job.Limit)
}

// pastJobLimit is the jobLimitError that ended ctx, and nil where ctx goes on or
// something else ended it.
func pastJobLimit(ctx context.Context) error {
	var late *jobLimitError
	if errors.As(context.Cause(ctx), &late) {
		return late
	}
	return nil
}
