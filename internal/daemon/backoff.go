package daemon

import (
	"maps"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The wait before the next start of a ticket or a shadow whose last one was
// refused before its claim or could not be made, and what ends that wait early.

// The wait at the first refusal, and at most.
const (
	backoffFirst = time.Minute
	backoffMost  = 15 * time.Minute
)

// refusedStart is what is kept of a ticket or a shadow whose last start was
// refused: how many in a row were, until when the next waits, the version of the
// ticket that the last was made at, and why, for its ticket (refusal). why
// outlasts a refusal that no ticket is told of, and is nil where every one was
// such. A child's end writes it from its own goroutine, and the tick reads it.
type refusedStart struct {
	inARow  int
	until   time.Time
	version int
	why     *refusal
}

// endedAs is what a child's end says of the wait before the next start.
type endedAs int

const (
	// endPast is of a start that claimed its ticket, and of a real gate-again
	// refused, which is settled instead (refuseGate).
	endPast endedAs = iota
	// endBusy is of one refused for what ends by itself, which the pick sees.
	endBusy
	// endOutOfReach is of one refused for a lock or a place that it could not use
	// (run.OutOfReach), which this daemon may see free at every look.
	endOutOfReach
	// endRefused is of one refused for any other reason, or never started.
	endRefused
)

func (c *child) endedAs() endedAs {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.runID != "":
		return endPast
	case c.busy() && run.OutOfReach(c.errCode):
		return endOutOfReach
	case c.busy():
		return endBusy
	case c.GateAgain && !c.Shadow:
		return endPast
	}
	return endRefused
}

// backOff weighs the end of child c, or its start that could not be made, for the
// wait before its next start: backoffFirst after a refusal, and twice as long at
// each one in a row, to backoffMost at most. It returns the wait, 0 for none.
func (s *server) backOff(c *child) time.Duration {
	as := c.endedAs()
	var why *refusal
	if as == endRefused {
		why = s.refusalOf(c)
	}
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	last := s.backoffs[c.key()]
	next, wait := refusedStart{version: c.Version, why: last.why}, time.Duration(0)
	switch as {
	case endPast:
		delete(s.backoffs, c.key())
		return 0
	case endBusy:
		// Whether it got past the refusal before it is not known, so what the
		// ticket was told of that one stands.
		if last.why == nil {
			delete(s.backoffs, c.key())
			return 0
		}
	case endOutOfReach, endRefused:
		next.inARow = last.inARow + 1
		wait = growing(next.inARow, backoffFirst, backoffMost)
		next.until = s.now().Add(wait)
		if as == endRefused {
			next.why = why
		}
	}
	if s.backoffs == nil {
		s.backoffs = map[string]refusedStart{}
	}
	s.backoffs[c.key()] = next
	return wait
}

func (s *server) backedOff(key string) bool {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	return s.now().Before(s.backoffs[key].until)
}

// ownMoves are the versions of a ticket between which the daemon's own comments
// alone moved it.
type ownMoves struct{ from, to int }

// commented notes that a comment of the daemon's moved ticket id on from version.
func (s *server) commented(id string, version int) {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	m := s.ownMoves[id]
	if m.to != version {
		m.from = version
	}
	m.to = version + 1
	if s.ownMoves == nil {
		s.ownMoves = map[string]ownMoves{}
	}
	s.ownMoves[id] = m
}

// endChanged ends the wait, its count, and what was told of it, of each start
// whose ticket changed since the last was made, but by the daemon's own comment,
// or is not among tasks, the project's open ones, any more. A version that went
// back, as where a conflict is settled, is no comment's.
func (s *server) endChanged(tasks []*ticket.Entry) {
	versions := map[string]int{}
	for _, e := range tasks {
		versions[e.Ticket.ID] = e.Ticket.Version
	}
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	for key, last := range s.backoffs {
		id := strings.TrimSuffix(key, shadowKey)
		now, own := versions[id], s.ownMoves[id]
		if now == last.version || own.from <= last.version && last.version < now && now <= own.to {
			continue
		}
		delete(s.backoffs, key)
		delete(s.standing, refusedKey(key))
	}
}

// endWaits ends every such wait, for a change that may mend any refusal, and says
// how many there were.
func (s *server) endWaits() int {
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	n := len(s.backoffs)
	s.backoffs = nil
	maps.DeleteFunc(s.standing, func(_ string, w *standing) bool { return isRefusal(w.kind) })
	return n
}

// keepBackoffs lets go of the wait of each start not asked for (keepAsked), and of
// the daemon's own comments on each ticket that no wait, and no run going, is
// compared with.
func (s *server) keepBackoffs(asked func(key string) bool) {
	compared := map[string]bool{}
	for _, c := range s.children.all() {
		compared[c.Ticket] = true
	}
	s.backoffMu.Lock()
	defer s.backoffMu.Unlock()
	maps.DeleteFunc(s.backoffs, func(key string, _ refusedStart) bool { return !asked(key) })
	for key := range s.backoffs {
		compared[strings.TrimSuffix(key, shadowKey)] = true
	}
	maps.DeleteFunc(s.ownMoves, func(id string, _ ownMoves) bool { return !compared[id] })
}
