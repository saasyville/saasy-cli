package lanes

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
)

// The lock files of this machine's lanes, numbered in a folder of their own, a
// place's and a CI lane's alike: how they are looked at, made, and written, each
// time under the one lock of their count.

// filesPoll is how often the lock of a count is tried while it is waited for: a
// count opens a few files and takes an instant.
const filesPoll = 10 * time.Millisecond

// writeLock writes the line of a lock file, and lookAtLock looks at one by its
// path. Tests replace them.
var (
	writeLock  = locks.Write
	lookAtLock = locks.LookAt
)

// PlaceHolder is whose run holds a place or a CI lane, or waits for one, by the
// line of its file, which a person reads. What counts is the lock and not the
// line, but a daemon tells by its process whether a run it found by another lock
// has a place among those held.
type PlaceHolder struct {
	// Ticket is "" for the check of merged tests, which has every CI lane before
	// it looks for a ticket.
	Project, Ticket string
	PID             int
	Since           time.Time
	// Err is why the line of a file that is held could not be read.
	Err error
}

// line is the holder's line in a file that the line itself calls what.
func (h PlaceHolder) line(what string) string {
	ticket := ""
	if h.Ticket != "" {
		ticket = ", ticket " + h.Ticket
	}
	return fmt.Sprintf("%s of project %s%s, process %d, since %s\n", what, h.Project, ticket, h.PID, h.Since.UTC().Format(time.RFC3339))
}

var holderRe = regexp.MustCompile(`^ of project (\S+?)(?:, ticket (\S+))?, process ([0-9]{1,10}), since (\S+)\n?$`)

// holderOn reads the line of a file that the line calls what. The zero holder is
// one that names nobody: its file is held all the same.
func holderOn(line, what string) PlaceHolder {
	rest, ours := strings.CutPrefix(line, what)
	m := holderRe.FindStringSubmatch(rest)
	if !ours || m == nil {
		return PlaceHolder{}
	}
	pid, perr := strconv.Atoi(m[3])
	since, terr := time.Parse(time.RFC3339, m[4])
	if perr != nil || terr != nil {
		return PlaceHolder{}
	}
	return PlaceHolder{Project: m[1], Ticket: m[2], PID: pid, Since: since}
}

func holderBy(look locks.Look, what string) PlaceHolder {
	h := holderOn(look.Line, what)
	h.Err = look.Err
	return h
}

type laneFiles struct {
	folder string
	file   func(n int) string
	// what an error calls one of them, and line what its own line does.
	what, line string
}

func (l laneFiles) numbers() ([]int, error) {
	entries, err := os.ReadDir(l.folder)
	if err != nil {
		return nil, fmt.Errorf("reading the folder of %ss: %w", l.what, err)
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

// look looks at every lane there is, under the lock of their count: the holders
// of those held, the first free one, which free holds from then on and is nil
// where there is none, and the lowest number no lane has. Each is opened with
// flag. One that is not known leaves them all not known.
func (l laneFiles) look(flag int) (held []PlaceHolder, free *os.File, next int, err error) {
	numbers, err := l.numbers()
	if err != nil {
		return nil, nil, 0, err
	}
	next = 1
	for _, n := range numbers {
		if n == next {
			next++
		}
		f, err := locks.Open(l.file(n), flag, l.what)
		if err == nil {
			switch look := locks.Try(f); look.State {
			case locks.Free:
				if free == nil {
					free = f
					continue
				}
			case locks.Held:
				held = append(held, holderBy(look, l.line))
			case locks.NotKnown:
				err = look.Err
			}
			locks.LetGo(f)
		}
		if err != nil {
			if free != nil {
				locks.LetGo(free)
			}
			return nil, nil, 0, err
		}
	}
	return held, free, next, nil
}

func newLock(path, what string) (*os.File, error) {
	f, err := locks.Open(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, what)
	if err != nil {
		return nil, err
	}
	if look := locks.Try(f); look.State != locks.Free {
		f.Close()
		return nil, cmp.Or(look.Err, fmt.Errorf("%s %s, made just now, is held by another process", what, path))
	}
	return f, nil
}

// countHeldError is of a count not made, since another process held its lock for
// as long as this one waited for it.
type countHeldError struct {
	what, path string
	wait       time.Duration
}

func (e *countHeldError) Error() string {
	return fmt.Sprintf("%s, %s, was held by another process for all of %s", e.what, e.path, e.wait)
}

func takeCount(path, what string, wait time.Duration) (*os.File, error) {
	f, _, err := locks.Take(path, what, waitedOut(wait))
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, &countHeldError{what, path, wait}
	}
	return f, err
}

func waitedOut(wait time.Duration) (again func(who string) bool) {
	start := time.Now()
	return func(string) bool {
		if time.Since(start) >= wait {
			return false
		}
		time.Sleep(filesPoll)
		return true
	}
}
