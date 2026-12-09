package charter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// lockWait is how long a command waits for another saasy process to be done
// with the charter clone. The other holds it for one fetch and one read.
var lockWait = 2 * time.Minute

// lockPoll is how often a waiting command looks again.
const lockPoll = 50 * time.Millisecond

// lock takes the project's charter for one command that brings the clone up
// to date with its origin and reads it (OpenForRun), against every other
// saasy process on this machine. The daemon and each run it starts do that
// in the one clone, and two moves of it at once fail on git's own ref lock,
// which would refuse a run for nothing.
//
// The lock is held on an open file beside the charter folder, so the
// operating system drops it when the process ends, however it ends.
func (c Clone) lock(ctx context.Context) (release func(), err error) {
	path := config.Paths{Root: c.root}.CharterLock(c.Project)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening the charter lock %s: %w", path, err)
	}
	deadline := time.Now().Add(lockWait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, fmt.Errorf("locking the charter of project %s: %w", c.Project, err)
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, fmt.Errorf("the charter of project %s is held by another saasy process, and was not freed within %s", c.Project, lockWait)
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, fmt.Errorf("waiting for the charter of project %s: %w", c.Project, ctx.Err())
		case <-time.After(lockPoll):
		}
	}
}
