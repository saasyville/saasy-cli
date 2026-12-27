package daemon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
)

// The work a project's charter lists for after hours, as the daemon starts it.
// Its one job is the fail-to-pass check. A tick ends with the start of one
// piece of it, in a process of its own (piece.go), where nothing stands in the
// way (afterHoursHeld). What the process answers says when the next may start
// (pieceEnded). Everything the work did is in the check's own files, so what is
// remembered here may be lost: a daemon started again only looks once more.

// localNow is the machine's own clock, which the after hours are of. The
// daemon's other times are in UTC. Tests replace it.
var localNow = time.Now

const (
	// pieceLockWithin is how long a piece of work may go on without the
	// machine's lock of the check: it takes the lock once it is set up, which
	// itself ends in half of that.
	pieceLockWithin = 10 * time.Minute
	// afterNothing is the wait after a piece that could do nothing, doubled
	// each time that comes again in the night.
	afterNothing = 10 * time.Minute
	// lockTakenLong is how long pieces may find the lock taken, though each
	// look before their start found it free, until that is warned of.
	lockTakenLong = 10 * time.Minute
)

// afterHours is what the daemon remembers of the work from tick to tick. The
// tick's goroutine's alone, but for lines.
type afterHours struct {
	// hours are the machine's as last read, and night the date the night going
	// on started, "" before the first.
	hours config.Hours
	night string
	// justEnded is set at the tick that found the last piece ended, and endedAt
	// is when it ended.
	justEnded bool
	endedAt   time.Time
	// nothingLeft is set once a piece found nothing left this night, and merges
	// is how many merges the records named before that piece began.
	nothingLeft bool
	merges      int
	// failures counts the pieces that could do nothing, one after another this
	// night, next is when one may start again, and failed the reason as last
	// said.
	failures int
	next     time.Time
	failed   string
	// taken is since when each piece found the lock taken that a look had found
	// free, zero where the last did not, and takenSaid whether that was warned
	// of.
	taken     time.Time
	takenSaid bool
	// said is what stands in the way of a start for a fault, as last said.
	said map[afterHoursHold]string
	// held is what held the last start back, for the log.
	held  afterHoursHold
	lines nightLines
}

// afterHoursHold is what keeps a piece of after-hours work from starting, ""
// where nothing does.
type afterHoursHold string

const (
	holdGoing       afterHoursHold = "a piece of the work goes on"
	holdTick        afterHoursHold = "the last piece ended less than a whole tick ago"
	holdHours       afterHoursHold = "nothing starts at this hour"
	holdStopping    afterHoursHold = "the daemon stops"
	holdPause       afterHoursHold = "after hours is paused on this machine"
	holdProject     afterHoursHold = "the project is paused"
	holdStale       afterHoursHold = "saasy's program file changed"
	holdLease       afterHoursHold = "the lease does not let the daemon start anything"
	holdMerges      afterHoursHold = "the merges in the records could not be counted"
	holdNothingLeft afterHoursHold = "nothing is left this night"
	holdNothingDone afterHoursHold = "the last piece could do nothing"
	holdRun         afterHoursHold = "a run of the project goes on this machine"
	holdNights      afterHoursHold = "the check's file of the nights could not be read"
	holdUntold      afterHoursHold = "a failed machine test waits to be told"
	holdLocked      afterHoursHold = "the machine's lock of the check is not free"
	holdCharter     afterHoursHold = "the charter could not be opened"
	holdUnlisted    afterHoursHold = "the charter does not list the job"
)

// startAfterHours starts one piece of the project's after-hours work where
// nothing stands in the way. It is a tick's last step, so that every run that
// waits is started and what is untold told before it, and is only taken at a
// tick whose pull of the records reached origin.
func (s *server) startAfterHours(ctx context.Context) {
	a := &s.after
	night, merges, held := s.afterHoursHeld(ctx)
	if held != a.held {
		a.held = held
		if held != "" {
			s.log.Debug("no after-hours work starts", "why", string(held))
		}
	}
	if held != "" {
		return
	}
	date := a.night
	p := &piece{merges: merges, started: s.wall()}
	args := append(run.FailToPassArgs(s.o.Project, night.Start), "--root", s.o.Paths.Root)
	err := s.children.startPiece(s.program.Path, p, args, childEnv(os.Environ()), s.o.Paths.Project(s.o.Project), s.wall, func(line string) {
		if line, ok := a.lines.first(date, line); ok {
			s.log.Warn("after-hours work says", "text", line)
		}
	})
	if err != nil {
		s.didNothing("a piece of after-hours work could not be started", err.Error(), p.started)
		return
	}
	s.log.Info("a piece of after-hours work started; the project's runs wait until it has ended", "job", string(charter.JobFailToPass), "night", date, "pid", p.pid)
}

// afterHoursHeld is what keeps a piece of work from starting now, "" where one
// may, with the night it would be of and how many merges the records name. The
// charter is read last, since each read asks its origin: a day, a paused night,
// or one whose work is done reads none.
func (s *server) afterHoursHeld(ctx context.Context) (night config.Night, merges int, held afterHoursHold) {
	a, p := &s.after, s.o.Paths
	switch {
	case s.children.piece() != nil:
		return night, 0, holdGoing
	case ctx.Err() != nil:
		return night, 0, holdStopping
	}
	if night = s.nightNow(); !night.MayStart {
		return night, 0, holdHours
	}
	// By the tick and by the time, since a command that writes the records has
	// the daemon tick again at once: every other daemon of the machine then had
	// a tick with no piece going.
	if a.justEnded || s.wall().Before(a.endedAt.Add(Tick)) {
		return night, 0, holdTick
	}
	pause, err := run.ReadAfterHoursPause(p)
	if !s.lookedAt(holdPause, "whether after hours is paused could not be looked at; no after-hours work starts until it can", err) || pause != nil {
		return night, 0, holdPause
	}
	if paused, err := s.svc.Store.ReadPause(); err != nil || paused != nil {
		return night, 0, holdProject
	}
	switch {
	case s.staleSaid:
		return night, 0, holdStale
	case !s.lease.Dispatching():
		return night, 0, holdLease
	}
	merges, err = s.svc.Index.MergedRuns(s.o.Project)
	switch {
	case !s.lookedAt(holdMerges, "the merges in the records could not be counted; no after-hours work starts until they can", err):
		return night, 0, holdMerges
	case a.nothingLeft && merges == a.merges:
		return night, 0, holdNothingLeft
	case s.wall().Before(a.next):
		return night, 0, holdNothingDone
	}
	// Looked at again: a run by hand may have begun since the tick did. A folder
	// that cannot be listed hides one.
	s.recheckLocks()
	_, err = os.ReadDir(p.Locks(s.o.Project))
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if !s.lookedAt(holdRun, "the project's run locks could not be listed; no after-hours work starts until they can", err) || s.children.Count() > 0 || len(s.locks) > 0 {
		return night, 0, holdRun
	}
	// By the file, where it stands after a restart too. A failure not told yet
	// could be cleared by the group's next test, or lose its place to it.
	nights, err := run.ReadFailToPassNights(p, s.o.Project)
	switch {
	case !s.lookedAt(holdNights, "the fail-to-pass check's file of the nights could not be read; no after-hours work starts until it can", err):
		return night, 0, holdNights
	case nights != nil && len(nights.UntoldGroups()) > 0:
		return night, 0, holdUntold
	}
	if run.ReadFailToPassLock(p).State != run.LockFree {
		a.taken, a.takenSaid = time.Time{}, false
		return night, 0, holdLocked
	}
	ch, err := s.openCharter(ctx)
	switch {
	case !s.lookedAt(holdCharter, "the charter could not be opened; no after-hours work starts until it can", err):
		return night, 0, holdCharter
	case !slices.Contains(ch.AfterHours, charter.JobFailToPass):
		return night, 0, holdUnlisted
	case ctx.Err() != nil:
		return night, 0, holdStopping
	}
	return night, merges, ""
}

// lookedAt reports whether a look at one of the things that hold a start back
// succeeded, and says one that did not, once until its reason changes.
func (s *server) lookedAt(what afterHoursHold, msg string, err error) bool {
	a := &s.after
	if err == nil {
		delete(a.said, what)
		return true
	}
	if a.said == nil {
		a.said = map[afterHoursHold]string{}
	}
	said := a.said[what]
	s.sayOnce(&said, msg, err.Error())
	a.said[what] = said
	return false
}

// nightNow is where the machine's own clock is in its after hours, which are
// read again each time, so that a change needs no restart. While the config
// cannot be read, those read last hold. A night that begins forgets what the
// one before it left.
func (s *server) nightNow() config.Night {
	a := &s.after
	cfg, err := config.Read(s.o.Paths)
	if s.lookedAt(holdHours, "the machine's config could not be read; the after hours are those read last", err) {
		a.hours = cfg.Hours()
	} else if a.hours == (config.Hours{}) {
		a.hours = s.o.AfterHours
	}
	clock := s.o.localNow
	if clock == nil {
		clock = localNow
	}
	night := a.hours.At(clock())
	if date := night.Start.Format(time.DateOnly); night.In && date != a.night {
		a.night = date
		a.nothingLeft, a.failures, a.next = false, 0, time.Time{}
	}
	return night
}

// followPiece looks at the piece of work this daemon started, at each tick:
// one that has ended has its answer acted on, and one that went on for
// pieceLockWithin without the machine's lock is stopped, and killed
// stuckKillAfter later. One that holds the lock is held to the lock's own time,
// as another project's is (stopStuckCheck). The lock's text names the last call
// until the next writes its own, so it only says that the process this daemon
// knows as its child holds the lock, and never which process that is.
func (s *server) followPiece() {
	a, p := &s.after, s.children.piece()
	a.justEnded = false
	if p == nil {
		return
	}
	if p.hasEnded() {
		s.children.dropPiece(p)
		a.justEnded, a.endedAt = true, p.endedAt
		s.pieceEnded(p)
		return
	}
	now := s.wall()
	if look := run.ReadFailToPassLock(s.o.Paths); look.State == run.LockHeld && look.Holder.Process == p.pid {
		p.holding = now
	}
	since := p.started
	if p.holding.After(since) {
		since = p.holding
	}
	switch {
	case p.killed || s.winding:
	case p.stopped.IsZero() && !now.Before(since.Add(pieceLockWithin)):
		s.children.signalPiece(p, syscall.SIGTERM)
		p.stopped = now
		s.log.Warn("a piece of after-hours work goes on without the machine's lock of the fail-to-pass check; the stop signal was sent to its process group", "pid", p.pid, "since", since.Format(time.RFC3339), "lock", s.o.Paths.FailToPassLock(), "kill_after", stuckKillAfter.String())
	case !p.stopped.IsZero() && !now.Before(p.stopped.Add(stuckKillAfter)):
		s.children.signalPiece(p, syscall.SIGKILL)
		p.killed = true
		s.log.Error("a piece of after-hours work still going after the stop signal was killed", "pid", p.pid)
	}
}

// pieceEnded acts on what a piece of work answered: whether the next may start
// at once, waits, or has nothing to do this night.
func (s *server) pieceEnded(p *piece) {
	a := &s.after
	w := p.worked
	if w == nil {
		s.didNothing("a piece of after-hours work ended with no answer", p.why, p.endedAt)
		return
	}
	attrs := []any{"did", string(w.Did)}
	if w.Machine != nil {
		attrs = append(attrs, "machine_test", string(w.Machine.End))
	}
	if w.Check != nil {
		attrs = append(attrs, "ticket", w.Ticket, "check", string(w.Check.End))
	}
	s.log.Info("a piece of after-hours work ended", attrs...)
	if w.Did == run.DidNothing {
		s.didNothing("a piece of after-hours work could do nothing", string(w.Why)+": "+w.Reason, p.endedAt)
		return
	}
	a.failures, a.next, a.failed = 0, time.Time{}, ""
	a.nothingLeft, a.merges = w.Did == run.DidAll, p.merges
	if w.Did != run.DidWait {
		a.taken, a.takenSaid = time.Time{}, false
		return
	}
	if a.taken.IsZero() {
		a.taken = p.started
	}
	if !a.takenSaid && !p.endedAt.Before(a.taken.Add(lockTakenLong)) {
		a.takenSaid = true
		s.log.Warn("each piece of after-hours work finds the machine's lock of the fail-to-pass check taken, though it is free whenever this daemon looks", "lock", s.o.Paths.FailToPassLock(), "since", a.taken.Format(time.RFC3339), "find_it_with", findHolder(s.o.Paths.FailToPassLock()))
	}
}

// didNothing holds the next piece back after one that ended at ended and could
// do nothing, for why, which is said once until it changes. The wait doubles
// each time in the night. A piece's end that stands beside it changes nothing,
// since what the check keeps could not be kept.
func (s *server) didNothing(msg, why string, ended time.Time) {
	a := &s.after
	a.taken, a.takenSaid, a.nothingLeft = time.Time{}, false, false
	wait := afterNothing << a.failures
	a.failures++
	a.next = ended.Add(wait)
	s.sayOnce(&a.failed, msg+"; the next starts later, and the wait doubles each time this comes again in the night", why, "next_at_the_earliest", a.next.Format(time.RFC3339))
}

// stopAfterHours ends a piece of work as the daemon ends, for a stop or a lost
// lease: the stop signal at once, and a kill stuckKillAfter later, while the
// daemon ends its runs. wait returns once the piece has ended, or once a killed
// one has had killedWait to.
func (s *server) stopAfterHours() (wait func()) {
	s.winding = true
	p := s.children.piece()
	if p == nil || p.hasEnded() {
		return func() {}
	}
	s.children.signalPiece(p, syscall.SIGTERM)
	s.log.Info("stopping the piece of after-hours work that goes on; what it does not finish counts for nothing", "pid", p.pid, "kill_after", pieceStopBound.String())
	over := make(chan struct{})
	go func() {
		defer close(over)
		if p.endsWithin(pieceStopBound) {
			return
		}
		s.children.signalPiece(p, syscall.SIGKILL)
		s.log.Error("the piece of after-hours work still going after the stop signal was killed", "pid", p.pid)
		p.endsWithin(killedWait)
	}()
	return func() { <-over }
}

// pieceStopBound is stuckKillAfter for a daemon that ends, by the clock that
// goes on with no tick; a test shortens it.
var pieceStopBound = stuckKillAfter

// The bounds of what is logged of the lines pieces of work say in a night.
const (
	maxNightLines = 200
	maxLineSaid   = 2000
)

// nightLines are the lines that pieces of work said this night, each logged
// once: every piece of a night warns of the same record that cannot be read.
type nightLines struct {
	mu    sync.Mutex
	night string
	said  map[string]bool
}

// first is line as it is logged, cut where it is long, and whether it is: not
// where it was said this night, and not past the bound, which is said in place
// of the first line over it.
func (l *nightLines) first(night, line string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.said == nil || l.night != night {
		l.night, l.said = night, map[string]bool{}
	}
	if runes := []rune(line); len(runes) > maxLineSaid {
		line = string(runes[:maxLineSaid]) + "..."
	}
	if l.said[line] || len(l.said) > maxNightLines {
		return "", false
	}
	l.said[line] = true
	if len(l.said) > maxNightLines {
		return fmt.Sprintf("more than %d different lines this night; no more are logged until the next", maxNightLines), true
	}
	return line, true
}
