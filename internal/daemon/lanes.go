package daemon

import (
	"context"
	"log/slog"
	"slices"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The repo Builder lanes in the tick's walk of what may start: read once for
// each repository a ticket asks one of, and what is said of those that wait.

// lanesAtPick reads a repository's lanes; a test stands in for it.
var lanesAtPick = lanes.Of

// walkedLanes is one repository's lanes as this tick's walk read them, or why
// they could not be read.
type walkedLanes struct {
	lanes *lanes.Repo
	err   error
}

// lanesWait is what was said of a repository whose tickets wait for a lane, by
// its values, so that it is said again once a holder or a reason changes.
type lanesWait struct {
	builders []string
	holders  []lanes.Holder
	unread   string
}

// waitsForLane reports whether ticket t waits for a repo Builder lane, one that
// a run going here is about to take counted as held. A wait is said in the log
// until its reason changes, and on no ticket.
func (s *server) waitsForLane(ch *charter.Charter, t *ticket.Ticket) bool {
	if t.HoldsLane {
		return false
	}
	// "" for a Builder that the charter does not register, on no repository: it
	// waits for no lane, and is passed over for its registration.
	repo := ch.Builders.Repository(t.To)
	if repo == "" {
		return false
	}
	at, read := s.lanes[repo]
	if !read {
		at.lanes, at.err = lanesAtPick(s.o.Paths, s.svc, ch, t.To, locks.Wait, s.children.goingReal()...)
		if s.lanes == nil {
			s.lanes = map[string]walkedLanes{}
		}
		s.lanes[repo] = at
	}
	wait, err := lanesWait{builders: ch.Builders.OnRepository(t.To)}, at.err
	level, msg := slog.LevelWarn, "the repo Builder lanes of a repository could not be looked at; no ticket that holds none is started on it until they can be"
	if err != nil {
		wait.unread = err.Error()
	} else {
		if err = at.lanes.For(t); err == nil {
			return false
		}
		wait.holders = slices.Clone(at.lanes.Holders)
		level, msg = slog.LevelInfo, "no repo Builder lane is free on a repository; its tickets that hold none wait"
	}
	if said, ok := s.lanesSaid[repo]; !ok || said.unread != wait.unread || !slices.Equal(said.holders, wait.holders) {
		if s.lanesSaid == nil {
			s.lanesSaid = map[string]lanesWait{}
		}
		s.lanesSaid[repo] = wait
		s.log.Log(context.Background(), level, msg, "repository", repo, "why", err.Error())
	}
	return true
}

// laneTaken counts a run of t that this walk started for the tickets after it.
func (s *server) laneTaken(ch *charter.Charter, t *ticket.Ticket) {
	if at := s.lanes[ch.Builders.Repository(t.To)]; at.lanes != nil {
		at.lanes.Started(t)
	}
}

// keepLanesSaid lets go of what was said of each repository that no ticket of
// asked, the tick's tickets, waits on, as the walk ended: each of its own holds a
// lane, or is given one, as a ticket whose own run has not claimed yet is at every
// tick while the others wait for the lane that this run is to take. Where the walk
// did not read the lanes, one that holds none may wait.
func (s *server) keepLanesSaid(asked []*ticket.Ticket) {
	for repo, said := range s.lanesSaid {
		at := s.lanes[repo]
		waits := func(t *ticket.Ticket) bool {
			return !t.HoldsLane && slices.Contains(said.builders, t.To) && (at.lanes == nil || at.lanes.For(t) != nil)
		}
		if !slices.ContainsFunc(asked, waits) {
			delete(s.lanesSaid, repo)
		}
	}
}
