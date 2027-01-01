package lanes

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/locks"
)

// The one look at all of the machine's CI lanes: who has one, what waits for one,
// and the check of merged tests where it has them all.

type CILook struct {
	// No line of a lane held says its job's kind.
	Held []PlaceHolder
	// Waiting are the jobs that still wait, in the order in which they take a
	// lane, each in its place whatever its line says.
	Waiting []CIWaiting
	// Every is the check of merged tests that has all the lanes, nil where none
	// has. It names no ticket.
	Every *PlaceHolder
}

type CIWaiting struct {
	PlaceHolder
	// Kind may be one that a newer saasy knows and this one does not.
	Kind CIJobKind
}

// Free reports whether no job has a lane or waits for one, and no check has them
// all.
func (l CILook) Free() bool { return len(l.Held) == 0 && len(l.Waiting) == 0 && l.Every == nil }

// Named is unknown for a kind that this saasy does not know.
func (k CIJobKind) Named() entries.RunKind {
	switch k {
	case CIRealRun:
		return entries.RunReal
	case CIShadow:
		return entries.RunShadow
	}
	return entries.RunUnknown
}

// SeeCILanes looks at the CI lanes and their queue for one that takes none: it
// makes, writes, and removes nothing. Where the lock of their count is not there,
// no process has asked for a lane yet.
func SeeCILanes(p config.Paths, wait time.Duration) (CILook, error) {
	f, _, err := locks.TakeToRead(p.CILanesLock(), ciCountLock, waitedOut(wait))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return CILook{}, nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		return CILook{}, &countHeldError{ciCountLock, p.CILanesLock(), wait}
	case err != nil:
		return CILook{}, err
	}
	defer locks.LetGo(f)
	return lookAtCILanes(p)
}

// lookAtCILanes is the look itself, which its caller makes under the lock of the
// lanes' count. It opens each file for reading alone, and leaves the entry of a
// run that ended where it is.
func lookAtCILanes(p config.Paths) (l CILook, err error) {
	if l.Every, err = everyCILane(p); err != nil {
		return CILook{}, err
	}
	held, free, _, err := ciLaneFiles(p).look(os.O_RDONLY)
	if err != nil {
		return CILook{}, err
	}
	if l.Held = held; free != nil {
		locks.LetGo(free)
	}
	queue, err := ciEntries(p)
	if err != nil {
		return CILook{}, err
	}
	for _, e := range queue {
		look := lookAtLock(p.CIQueueEntry(e.rank, e.n), ciEntryFile)
		switch look.State {
		case locks.Held:
			l.Waiting = append(l.Waiting, CIWaiting{holderBy(look, ciEntryLine), CIJobKind(e.rank)})
		case locks.NotKnown:
			return CILook{}, look.Err
		case locks.Free:
		}
	}
	return l, nil
}

func everyCILane(p config.Paths) (*PlaceHolder, error) {
	look := lookAtLock(p.CIEveryLane(), ciEveryFile)
	if look.State != locks.Held {
		return nil, look.Err
	}
	holder := holderBy(look, ciEveryLine)
	return &holder, nil
}
