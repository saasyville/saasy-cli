package daemon

import (
	"errors"
	"os"
	"slices"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/run"
)

// The one limit on the machine's runs, as the daemon goes by it: how many may
// go, read from the machine's config at each tick, and the machine's places
// (lanes.TakePlace), one of which each run it starts is handed.

// placeFD is the descriptor a child inherits its place as: the second of
// exec.Cmd's ExtraFiles, after its secrets' pipe.
const placeFD = secretsFD + 1

// startOutcome is what became of a start that had nothing left to wait for but
// a place.
type startOutcome string

const (
	runStarted startOutcome = "started"
	// runNotStarted is a child that could not be started: its next start waits.
	runNotStarted startOutcome = "could not be started"
	// noPlace is a start that found no place: nothing was started, held, or
	// let go of, and nothing more is started in the tick (roomLeft).
	noPlace startOutcome = "no place"
)

// roomLeft reports whether the tick may go on starting runs. Once a start or a
// look found no place, none after it in the tick is made, though one comes free
// a moment later: it would go to a run that comes after the one that waits.
func (s *server) roomLeft() bool {
	s.full = s.full || !s.placeFree()
	return !s.full
}

// readCap reads how many runs may go at once on the machine, for the whole
// tick, and how many CI lanes it has, which the daemon only tells of
// (seeCILanes). A config that does not read leaves the numbers read last.
func (s *server) readCap() {
	cfg, err := config.Read(s.o.Paths)
	if err != nil {
		s.sayOnce(&s.capSaid, "the machine's config could not be read; the numbers of machine Builder lanes and of CI lanes stay as they were read last", err.Error(), "max_builder_lanes_per_machine", s.cap, "max_ci_lanes_per_machine", s.ciLanes)
		return
	}
	s.capSaid = ""
	if now := cfg.Daemon.Cap(); now != s.cap {
		s.log.Info("the number of machine Builder lanes changed; it holds from this tick, and stops no run that goes", "max_builder_lanes_per_machine", now, "was", s.cap)
		s.cap = now
	}
	if now := cfg.Daemon.CILanes(); now != s.ciLanes {
		s.log.Info("the number of CI lanes changed; each gate that waits goes by it from its own next look, and it stops no gate that goes", "max_ci_lanes_per_machine", now, "was", s.ciLanes)
		s.ciLanes = now
	}
}

// placeFree reports whether a start may find a place now. It takes none, so a
// start asks again (takePlace).
func (s *server) placeFree() bool {
	held, err := lanes.HeldPlaces(s.o.Paths, lanes.PlacesWait)
	if err != nil {
		s.sayOnce(&s.placesSaid, "the machine Builder lanes could not be looked at; no run is started until they can be", err.Error())
		return false
	}
	s.placesSaid = ""
	var unread []error
	for _, h := range held {
		unread = append(unread, h.Err)
	}
	if err := errors.Join(unread...); err != nil {
		s.sayOnce(&s.holdersSaid, "whose run holds a machine Builder lane could not be read; it counts as held all the same", err.Error())
	} else {
		s.holdersSaid = ""
	}
	return s.room(held)
}

// takePlace takes a place for child c in one step with the count of those held,
// nil where none is free or none could be taken. What is said of that stands
// until a take has an answer, since a look may work where a take does not. The
// place is the caller's to close, once the child has its own copy.
func (s *server) takePlace(c *child) *lanes.Place {
	says := lanes.PlaceHolder{Project: s.o.Project, Ticket: c.Ticket, PID: os.Getpid(), Since: s.now()}
	place, err := lanes.TakePlace(s.o.Paths, lanes.PlacesWait, says, s.room)
	if err != nil && !errors.Is(err, lanes.ErrNoPlace) {
		s.sayOnce(&s.takeSaid, "no machine Builder lane could be taken; no run is started until one can be", err.Error())
		return nil
	}
	s.takeSaid = ""
	return place
}

// room reports whether another run may go beside those that hold the places
// held and those that go here with none (unplaced).
func (s *server) room(held []lanes.PlaceHolder) bool {
	return len(held)+s.unplaced(held) < s.cap
}

// unplaced counts the runs of this project that go here and hold none of the
// places held, as the runs of an older saasy do: those adopted, and those found
// by their own locks. A child that this daemon started has a place, and so has
// a run whose process a place's line names. Each is looked at again, since one
// that has ended since the tick's look let go of its place as it did; an adopted
// one whose process could not be looked up counts, and its own look says why
// (adopt). A lock found empty for the first time, and empty still, is not
// counted: a run takes its place before its own lock, and an older saasy's is
// told by the next look.
func (s *server) unplaced(held []lanes.PlaceHolder) (n int) {
	placed := func(pid int) bool {
		return slices.ContainsFunc(held, func(h lanes.PlaceHolder) bool { return h.PID == pid })
	}
	for _, c := range s.children.all() {
		if c.adopted == nil || placed(c.PID) {
			continue
		}
		if gone, _ := c.adopted.gone(); !gone {
			n++
		}
	}
	for _, h := range s.locks {
		look := run.LookAtLock(h.lock.Path)
		if look.State != locks.Held || h.kind == lockUnwritten && look.Line == "" && look.Err == nil {
			continue
		}
		if holder, err := h.lock.Holder(look.Line); err != nil || !placed(holder.PID) {
			n++
		}
	}
	return n
}
