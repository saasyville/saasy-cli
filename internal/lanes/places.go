package lanes

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
)

// The machine's places for runs (config.Paths.RunPlaces): every run of every
// project holds one to its process's end, so that one limit holds for them all.
// What a person reads calls a place a machine Builder lane.

const (
	// CodeMachineLanesNotCounted is of places that could not be counted, since
	// another process held the lock of their count for as long as this one waited.
	// It says nothing of how many are held.
	CodeMachineLanesNotCounted cli.ErrorCode = "machine-builder-lanes-not-counted"
	// CodeRunPlaceUnreadable is of places that could not be looked at.
	CodeRunPlaceUnreadable cli.ErrorCode = "run-place-unreadable"
	// CodeRunPlaceUnusable is of a place, or of the lock under which they are
	// counted, that could not be made or written.
	CodeRunPlaceUnusable cli.ErrorCode = "run-place-unusable"
	// CodeRunPlaceFlagRefused is of a run whose PlaceFlag names no place of the
	// machine's that is the run's to hold.
	CodeRunPlaceFlagRefused cli.ErrorCode = "run-place-flag-refused"
)

// PlaceFault is why the places could not be looked at, or one not be had. A
// daemon, which asks again by itself, says the error alone.
type PlaceFault struct {
	error
	Code cli.ErrorCode
	// Mend is what to mend, "" where nothing is broken.
	Mend string
	// Hint is what the person whose run is refused for it does.
	Hint string
}

func (f PlaceFault) Unwrap() error { return f.error }

func placeUnreadable(err error) error {
	return PlaceFault{err, CodeRunPlaceUnreadable, mendRead, mendRead + thenRun}
}

func placeUnusable(err error) error {
	mend := mendMake
	if errors.Is(err, locks.ErrReadOnly) {
		mend = mendWrite
	}
	return PlaceFault{err, CodeRunPlaceUnusable, mend, mend + thenRun}
}

// PlaceFlag names, on the command line of a run the daemon starts, the
// descriptor of the place that the daemon took for it. The daemon alone gives
// it: a run started with none takes a place of its own.
const PlaceFlag = "place-fd"

// What errors call the file of a place, what its line calls it, and what errors
// call the lock of their count.
const (
	placeFile = "the machine Builder lane"
	placeLine = "machine Builder lane"
	countLock = "the lock under which the machine Builder lanes are counted"
)

// PlacesWait is how long a process waits for the lock under which the places,
// or the CI lanes, are counted.
const PlacesWait = 5 * time.Second

// ErrNoPlace is a place not taken since the machine's limit is reached.
var ErrNoPlace = errors.New("no machine Builder lane is free")

// machineLanes are the files of the machine's places.
func machineLanes(p config.Paths) laneFiles {
	return laneFiles{folder: p.RunPlaces(), file: p.RunPlace, what: placeFile, line: placeLine}
}

// Place is one of the machine's places, held for as long as any process has
// its file open.
type Place struct{ f *os.File }

func (pl *Place) File() *os.File { return pl.f }

// Close lets go of this process's copy. The place stays held while the run it
// was handed to has its own, so this never frees the lock itself (locks.LetGo):
// that would take the place from the run.
func (pl *Place) Close() { _ = pl.f.Close() }

// HeldPlaces looks at the machine's places and returns the holders of those
// held. An error leaves their number not known. wait bounds the wait for the
// lock of their count (PlacesWait), as it does in TakePlace and Place.Names. It
// is the look of one that takes a place next: it makes the folder and the lock
// where they are not there, and is an error where a place could not be written.
func HeldPlaces(p config.Paths, wait time.Duration) (held []PlaceHolder, err error) {
	err = underPlacesLock(p, wait, func() error {
		held, err = placesHeld(p, os.O_RDWR)
		return err
	})
	return held, err
}

// SeePlaces is HeldPlaces for one that takes none: it makes no folder and no
// file, and opens none for writing. Where the places' folder or the lock of
// their count is not there, no process has taken a place yet.
func SeePlaces(p config.Paths, wait time.Duration) (held []PlaceHolder, err error) {
	f, _, err := locks.TakeToRead(p.RunPlacesLock(), countLock, waitedOut(wait))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case errors.Is(err, syscall.EWOULDBLOCK):
		return nil, notCounted(&countHeldError{countLock, p.RunPlacesLock(), wait})
	case err != nil:
		return nil, placeUnreadable(err)
	}
	defer locks.LetGo(f)
	return placesHeld(p, os.O_RDONLY)
}

func placesHeld(p config.Paths, flag int) ([]PlaceHolder, error) {
	held, free, _, err := lookAtPlaces(p, flag)
	if free != nil {
		locks.LetGo(free)
	}
	return held, err
}

// TakePlace takes a place for the run that says names, a free one or else a new
// one. room, where it is given, is handed the holders of the places held, and
// ErrNoPlace is the answer where it finds no room for another run. The look and
// the taking are one step, whichever process takes.
func TakePlace(p config.Paths, wait time.Duration, says PlaceHolder, room func(held []PlaceHolder) bool) (place *Place, err error) {
	err = underPlacesLock(p, wait, func() error {
		held, f, next, err := lookAtPlaces(p, os.O_RDWR)
		if err != nil {
			return err
		}
		if room != nil && !room(held) {
			err = ErrNoPlace
		}
		if err == nil && f == nil {
			f, err = newPlace(p.RunPlace(next))
		}
		if err == nil {
			err = writePlace(f, says)
		}
		if err != nil {
			if f != nil {
				locks.LetGo(f)
			}
			return err
		}
		place = &Place{f}
		return nil
	})
	return place, err
}

// Names writes whose run holds the place, once the run itself holds it.
func (pl *Place) Names(p config.Paths, wait time.Duration, says PlaceHolder) error {
	return underPlacesLock(p, wait, func() error { return writePlace(pl.f, says) })
}

// HandedPlace is the place that a daemon handed over as descriptor fd. It is
// closed to every process the run starts, so it is asked for before the run
// starts any: one that outlived the run would hold the place on. A descriptor
// of anything else is refused and left open and as it is, since it may be a
// file of the person's, or one that the process holds for itself.
func HandedPlace(p config.Paths, fd int) (*Place, error) {
	refused := func(err error) (*Place, error) {
		return nil, PlaceFault{fmt.Errorf("descriptor %d was given as the run's machine Builder lane, and is refused: %w", fd, err),
			CodeRunPlaceFlagRefused, "", "start the run with no --" + PlaceFlag + ", which only a daemon gives"}
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return refused(err)
	}
	n, err := placeOf(p, &st)
	switch {
	case err != nil:
		return nil, placeUnreadable(err)
	case n == 0:
		return refused(fmt.Errorf("it is not the file of one of the lanes in %s", p.RunPlaces()))
	}
	syscall.CloseOnExec(fd)
	f := os.NewFile(uintptr(fd), p.RunPlace(n))
	// The lock is the open file's, so asking for it again gives it at once.
	look := locks.Try(f)
	if look.State == locks.Free {
		return &Place{f}, nil
	}
	f.Close()
	if look.State == locks.NotKnown {
		return nil, placeUnreadable(look.Err)
	}
	return refused(fmt.Errorf("another process holds it (%s)", look.Holder()))
}

// placeOf is the number of the place whose file st is of, told by the file and
// not by a name, and 0 where it is no place's.
func placeOf(p config.Paths, st *syscall.Stat_t) (int, error) {
	numbers, err := machineLanes(p).numbers()
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	for _, n := range numbers {
		var at syscall.Stat_t
		if err := syscall.Lstat(p.RunPlace(n), &at); err != nil {
			return 0, fmt.Errorf("looking at %s: %w", p.RunPlace(n), err)
		}
		if at.Dev == st.Dev && at.Ino == st.Ino && at.Mode&syscall.S_IFMT == syscall.S_IFREG {
			return n, nil
		}
	}
	return 0, nil
}

func underPlacesLock(p config.Paths, wait time.Duration, do func() error) error {
	f, err := takeCount(p.RunPlacesLock(), countLock, wait)
	if held := new(countHeldError); errors.As(err, &held) {
		return notCounted(held)
	}
	if err != nil {
		return placeUnusable(err)
	}
	defer locks.LetGo(f)
	return do()
}

func notCounted(held *countHeldError) error {
	return PlaceFault{held, CodeMachineLanesNotCounted, "", "start the run again"}
}

// lookAtPlaces is laneFiles.look at the machine's places.
func lookAtPlaces(p config.Paths, flag int) (held []PlaceHolder, free *os.File, next int, err error) {
	held, free, next, err = machineLanes(p).look(flag)
	switch {
	case errors.Is(err, locks.ErrReadOnly):
		err = placeUnusable(err)
	case err != nil:
		err = placeUnreadable(err)
	}
	return held, free, next, err
}

func newPlace(path string) (*os.File, error) {
	f, err := newLock(path, placeFile)
	if err != nil {
		return nil, placeUnusable(err)
	}
	return f, nil
}

func writePlace(f *os.File, says PlaceHolder) error {
	if err := writeLock(f, says.line(placeLine)); err != nil {
		return placeUnusable(fmt.Errorf("writing whose run holds %s %s: %w", placeFile, f.Name(), err))
	}
	return nil
}
