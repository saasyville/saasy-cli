package lanes

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strconv"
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

// What errors call the file of a place, and that of the lock of their count.
const (
	placeFile = "the machine Builder lane"
	countLock = "the lock under which the machine Builder lanes are counted"
)

// PlacesWait is how long a process waits for the lock under which the places
// are counted, and placesPoll how often it tries it meanwhile: a count opens a
// few files and takes an instant.
const (
	PlacesWait = 5 * time.Second
	placesPoll = 10 * time.Millisecond
)

// writeLock writes a place's line. Tests replace it.
var writeLock = locks.Write

// ErrNoPlace is a place not taken since the machine's limit is reached.
var ErrNoPlace = errors.New("no machine Builder lane is free")

// PlaceHolder is whose run holds a place, by the place's line, which a person
// reads. What counts is the lock and not the line, but a daemon tells by its
// process whether a run it found by another lock has a place among those held.
type PlaceHolder struct {
	Project, Ticket string
	PID             int
	Since           time.Time
	// Err is why the line of a place that is held could not be read.
	Err error
}

func (h PlaceHolder) line() string {
	return fmt.Sprintf("machine Builder lane of project %s, ticket %s, process %d, since %s\n", h.Project, h.Ticket, h.PID, h.Since.UTC().Format(time.RFC3339))
}

var placeLineRe = regexp.MustCompile(`^machine Builder lane of project (\S+), ticket (\S+), process ([0-9]{1,10}), since (\S+)\n?$`)

// placeHolder reads a place's line. The zero holder is one that names nobody:
// its place is held all the same.
func placeHolder(line string) PlaceHolder {
	m := placeLineRe.FindStringSubmatch(line)
	if m == nil {
		return PlaceHolder{}
	}
	pid, perr := strconv.Atoi(m[3])
	since, terr := time.Parse(time.RFC3339, m[4])
	if perr != nil || terr != nil {
		return PlaceHolder{}
	}
	return PlaceHolder{Project: m[1], Ticket: m[2], PID: pid, Since: since}
}

// Place is one of the machine's places, held for as long as any process has
// its file open.
type Place struct{ f *os.File }

func (pl *Place) File() *os.File { return pl.f }

// Close lets go of this process's copy. The place stays held while the run it
// was handed to has its own.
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
		return nil, notCounted(p, wait)
	case err != nil:
		return nil, placeUnreadable(err)
	}
	defer f.Close()
	return placesHeld(p, os.O_RDONLY)
}

func placesHeld(p config.Paths, flag int) ([]PlaceHolder, error) {
	held, free, _, err := lookAtPlaces(p, flag)
	if free != nil {
		free.Close()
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
				f.Close()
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
	numbers, err := placeNumbers(p)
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
	f, _, err := locks.Take(p.RunPlacesLock(), countLock, waitedOut(wait))
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return notCounted(p, wait)
	}
	if err != nil {
		return placeUnusable(err)
	}
	defer f.Close()
	return do()
}

// waitedOut has the lock of the places' count tried again until wait is over.
func waitedOut(wait time.Duration) (again func(who string) bool) {
	start := time.Now()
	return func(string) bool {
		if time.Since(start) >= wait {
			return false
		}
		time.Sleep(placesPoll)
		return true
	}
}

func notCounted(p config.Paths, wait time.Duration) error {
	return PlaceFault{fmt.Errorf("%s, %s, was held by another process for all of %s", countLock, p.RunPlacesLock(), wait), CodeMachineLanesNotCounted, "", "start the run again"}
}

func placeNumbers(p config.Paths) ([]int, error) {
	entries, err := os.ReadDir(p.RunPlaces())
	if err != nil {
		return nil, fmt.Errorf("reading the folder of the machine Builder lanes: %w", err)
	}
	var numbers []int
	for _, e := range entries {
		if n, ok := config.PlaceNumber(e.Name()); ok {
			numbers = append(numbers, n)
		}
	}
	slices.Sort(numbers)
	return numbers, nil
}

// lookAtPlaces looks at every place there is, under the lock of their count:
// the holders of those held, the first free one, which free holds from then on
// and is nil where there is none, and the lowest number no place has. Each is
// opened with flag. One that is not known leaves them all not known.
func lookAtPlaces(p config.Paths, flag int) (held []PlaceHolder, free *os.File, next int, err error) {
	numbers, err := placeNumbers(p)
	if err != nil {
		return nil, nil, 0, placeUnreadable(err)
	}
	next = 1
	for _, n := range numbers {
		if n == next {
			next++
		}
		f, err := locks.Open(p.RunPlace(n), flag, placeFile)
		if err == nil {
			switch look := locks.Try(f); look.State {
			case locks.Free:
				if free == nil {
					free = f
					continue
				}
			case locks.Held:
				holder := placeHolder(look.Line)
				holder.Err = look.Err
				held = append(held, holder)
			case locks.NotKnown:
				err = look.Err
			}
			f.Close()
		}
		if err != nil {
			if free != nil {
				free.Close()
			}
			if errors.Is(err, locks.ErrReadOnly) {
				return nil, nil, 0, placeUnusable(err)
			}
			return nil, nil, 0, placeUnreadable(err)
		}
	}
	return held, free, next, nil
}

func newPlace(path string) (*os.File, error) {
	f, err := locks.Open(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, placeFile)
	if err != nil {
		return nil, placeUnusable(err)
	}
	if look := locks.Try(f); look.State != locks.Free {
		f.Close()
		return nil, placeUnusable(cmp.Or(look.Err, fmt.Errorf("%s %s, made just now, is held by another process", placeFile, path)))
	}
	return f, nil
}

func writePlace(f *os.File, says PlaceHolder) error {
	if err := writeLock(f, says.line()); err != nil {
		return placeUnusable(fmt.Errorf("writing whose run holds %s %s: %w", placeFile, f.Name(), err))
	}
	return nil
}
