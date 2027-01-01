package lanes

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
)

// All the machine's CI lanes at once (config.Paths.CIEveryLane), which the night's
// check of merged tests takes, so that its commands go beside no gate's.

// What errors call the lock of every lane, and what its own line calls its holder.
const (
	ciEveryFile = "the lock of every CI lane"
	ciEveryLine = "every CI lane, for the check of merged tests,"
)

// EveryCILane is a hold of all the CI lanes, by one lock beside theirs: a number
// of lanes that is raised meanwhile lets no job in.
type EveryCILane struct{ f *os.File }

// Close gives the lanes back.
func (e *EveryCILane) Close() error { return locks.LetGo(e.f) }

// TakeEveryCILane takes every CI lane for the check of merged tests, which says
// names, and no ticket in it, in one step beside any other process's. Where a job
// has a lane or waits for one, or another check has them all, every is nil,
// standing says so, and the lanes and the queue are left as they were. An error is
// of lanes that could not be looked at, made, or written, and takes none either.
func TakeEveryCILane(p config.Paths, says PlaceHolder) (every *EveryCILane, standing CIStanding, err error) {
	err = ciCounted(p, func() error {
		if standing, err = ciStanding(p); err != nil || !standing.Free() {
			return err
		}
		f, err := locks.Open(p.CIEveryLane(), os.O_RDWR|os.O_CREATE, ciEveryFile)
		if err != nil {
			return err
		}
		taken := &EveryCILane{f}
		if look := locks.Try(f); look.State != locks.Free {
			f.Close()
			return cmp.Or(look.Err, fmt.Errorf("%s %s, free just now, is held by another process", ciEveryFile, f.Name()))
		}
		if err := writeLock(f, says.line(ciEveryLine)); err != nil {
			return errors.Join(fmt.Errorf("writing who holds %s %s: %w", ciEveryFile, f.Name(), err), taken.Close())
		}
		every = taken
		return nil
	})
	return every, standing, err
}

// SeeCILanes looks at the CI lanes and their queue for one that takes none: it
// makes, writes, and removes nothing. Where the lock of their count is not there,
// no process has asked for a lane yet.
func SeeCILanes(p config.Paths, wait time.Duration) (CIStanding, error) {
	f, _, err := locks.TakeToRead(p.CILanesLock(), ciCountLock, waitedOut(wait))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return CIStanding{}, nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		return CIStanding{}, &countHeldError{ciCountLock, p.CILanesLock(), wait}
	case err != nil:
		return CIStanding{}, err
	}
	defer locks.LetGo(f)
	return ciStanding(p)
}

// ciStanding is how the lanes and the queue stand to one that is in none of them,
// under the lock of their count: every job that waits is before it. It opens each
// file for reading alone, and leaves the entry of a run that ended where it is.
func ciStanding(p config.Paths) (s CIStanding, err error) {
	if s.Every, err = everyCILane(p); err != nil {
		return CIStanding{}, err
	}
	held, free, _, err := ciLaneFiles(p).look(os.O_RDONLY)
	if err != nil {
		return CIStanding{}, err
	}
	if s.Held = held; free != nil {
		locks.LetGo(free)
	}
	entries, err := ciEntries(p)
	if err != nil {
		return CIStanding{}, err
	}
	for _, e := range entries {
		look := locks.LookAt(p.CIQueueEntry(e.rank, e.n), ciEntryFile)
		switch look.State {
		case locks.Held:
			s.Before++
		case locks.NotKnown:
			return CIStanding{}, look.Err
		case locks.Free:
		}
	}
	return s, nil
}

// everyCILane is the check that has every CI lane, nil where none has.
func everyCILane(p config.Paths) (*PlaceHolder, error) {
	look := locks.LookAt(p.CIEveryLane(), ciEveryFile)
	if look.State != locks.Held {
		return nil, look.Err
	}
	holder := holderOn(look.Line, ciEveryLine)
	holder.Err = look.Err
	return &holder, nil
}
