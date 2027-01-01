package lanes

import (
	"cmp"
	"errors"
	"fmt"
	"os"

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
// has a lane or waits for one, or another check has them all, every is nil, found
// says so, and the lanes and the queue are left as they were. An error is of lanes
// that could not be looked at, made, or written, and takes none either.
func TakeEveryCILane(p config.Paths, says PlaceHolder) (every *EveryCILane, found CILook, err error) {
	err = ciCounted(p, func() error {
		if found, err = lookAtCILanes(p); err != nil || !found.Free() {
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
	return every, found, err
}
