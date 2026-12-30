package daemon

import (
	"strconv"
	"time"

	"github.com/saasyville/saasy-cli/internal/run"
)

// The wait before the next start of a ticket or a shadow whose last one was
// refused before its claim, where nothing is held for it.

// The wait at the first refusal, and at most.
const (
	backoffFirst = time.Minute
	backoffMost  = 15 * time.Minute
)

// refusedStart is how many starts of a ticket or a shadow in a row were refused
// so, and until when the next waits.
type refusedStart struct {
	inARow int
	until  time.Time
}

// waitsUnheld reports whether child c ended refused before its claim, and its
// next start waits with nothing held: for a lock or a place that it could not
// use (run.OutOfReach), which this daemon may see free at every look; and, for
// any other reason but run.BusyExit's, where its ticket holds a repo Builder
// lane, which its repository's other tickets wait for. A gate-again refused is
// settled instead (refuseGate).
func (c *child) waitsUnheld() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.exitCode() == strconv.Itoa(run.BusyExit) {
		return c.runID == "" && run.OutOfReach(c.errCode)
	}
	return c.runID == "" && c.HoldsLane && !c.GateAgain && !c.Shadow
}

// backOff weighs the end of child c for the wait before its next start:
// backoffFirst after a refusal that nothing is held for (waitsUnheld), and twice
// as long at each such refusal in a row, to backoffMost at most; any other end
// got past that refusal, and ends the wait. It returns the wait, 0 for none.
func (s *server) backOff(c *child) time.Duration {
	refused := c.waitsUnheld()
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	if !refused {
		delete(s.backoffs, c.key())
		return 0
	}
	if s.backoffs == nil {
		s.backoffs = map[string]refusedStart{}
	}
	n := s.backoffs[c.key()].inARow + 1
	wait := growing(n, backoffFirst, backoffMost)
	s.backoffs[c.key()] = refusedStart{inARow: n, until: s.now().Add(wait)}
	return wait
}

func (s *server) backedOff(key string) bool {
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	return s.now().Before(s.backoffs[key].until)
}

// keepBackoffs lets go of the wait of each start not among present, but for one
// whose child goes, which the tick asks no start of and whose end weighs it.
func (s *server) keepBackoffs(present map[string]bool) {
	going := map[string]bool{}
	for _, c := range s.children.all() {
		going[c.key()] = true
	}
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	for key := range s.backoffs {
		if !present[key] && !going[key] {
			delete(s.backoffs, key)
		}
	}
}
