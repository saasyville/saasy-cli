package daemon

import (
	"errors"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/run"
)

// AfterHoursWritten is what a daemon last wrote, beside its holds, of its
// project's after-hours work: what it alone knows, and what no other command
// could look at without its part in it. Each is nil where there is none.
type AfterHoursWritten struct {
	Piece          *AfterHoursPiece   `json:"piece,omitempty"`
	HeldBack       *AfterHoursHeld    `json:"held_back,omitempty"`
	CouldDoNothing *AfterHoursNothing `json:"could_do_nothing,omitempty"`
}

// AfterHoursPiece is the daemon's own piece of the work that goes on, from its
// start, before it holds the machine's lock: its night, by the date the night
// starts on, and its process.
type AfterHoursPiece struct {
	Night   string    `json:"night"`
	Process int       `json:"process"`
	Since   time.Time `json:"since"`
}

// AfterHoursHeld is what holds the next start back, and since when, which a
// status alone leaves out, for holdEnded. Fault is why a look failed, where the
// hold is such a look or stands by what was read before it. NotBefore is
// the end of a wait after a piece that could do nothing, even under another
// hold. Only the status adds whether that leaves no start this night.
type AfterHoursHeld struct {
	Why           afterHoursHold `json:"why"`
	Since         time.Time      `json:"since,omitzero"`
	Fault         string         `json:"fault,omitempty"`
	NotBefore     time.Time      `json:"not_before,omitzero"`
	NoMoreTonight bool           `json:"no_more_tonight,omitempty"`
}

// AfterHoursNothing is the last piece that could do nothing, kept until another
// night begins: the date its night starts on, why, where the piece answered with
// that, the reason in words, and when it ended.
type AfterHoursNothing struct {
	Night  string                  `json:"night"`
	Why    run.FailToPassHindrance `json:"why,omitempty"`
	Reason string                  `json:"reason"`
	At     time.Time               `json:"at"`
}

// goes is the piece that goes on by what was written, nil where there is none,
// or where its process has ended since: the daemon writes that only at its next
// tick.
func (w *AfterHoursWritten) goes() *AfterHoursPiece {
	if w == nil || w.Piece == nil || errors.Is(syscall.Kill(w.Piece.Process, 0), syscall.ESRCH) {
		return nil
	}
	return w.Piece
}

// heldBack is what holds the next start back by what was written. Beside a piece
// that has ended since, that is the answer the daemon has yet to take.
func (w *AfterHoursWritten) heldBack() *AfterHoursHeld {
	if w.Piece != nil && w.goes() == nil {
		return &AfterHoursHeld{Why: holdEnded}
	}
	return w.HeldBack
}

// AfterHoursStage is how far a piece that goes on has come.
type AfterHoursStage string

const (
	StageSettingUp AfterHoursStage = "being set up"
	// StageAtWork is a piece that holds the machine's lock of the check.
	StageAtWork AfterHoursStage = "at work"
	// StageNotKnown is one beside a lock that could not be looked at, or that
	// does not say who holds it.
	StageNotKnown AfterHoursStage = "not known"
)

// stageOf is the stage of the piece that is a process, by a look at the lock:
// told is whether that found it free or held by holder, nil for free.
func stageOf(told bool, holder *run.FailToPassHolder, process int) AfterHoursStage {
	switch {
	case !told:
		return StageNotKnown
	case holder != nil && holder.Process == process:
		return StageAtWork
	}
	return StageSettingUp
}

// heldBackBy keeps what holds the next start back, "" for nothing, and since
// when, and logs a change of it.
func (s *server) heldBackBy(held afterHoursHold) {
	a := &s.after
	if held == a.held {
		return
	}
	a.held, a.heldSince = held, s.wall()
	if held != "" {
		s.log.Debug("no after-hours work starts", "why", string(held))
	}
}

// writable is a text that is not saasy's as the daemon writes it: with none of
// the secrets the daemon holds, on one line, and cut, since a file too large to
// be read loses the holds of the runs too.
func (s *server) writable(text string) string {
	return cutLine(s.o.Secrets.RedactPrintable(text))
}

// afterHoursNow is what the daemon writes of the work as of now, nil for
// nothing. A piece that has ended is followed up at the next tick, which is the
// one left free after it.
func (s *server) afterHoursNow() *AfterHoursWritten {
	a := &s.after
	w := AfterHoursWritten{CouldDoNothing: a.nothing}
	held := AfterHoursHeld{Why: a.held, Since: a.heldSince}
	switch p := s.children.piece(); {
	case p == nil:
		if now := s.wall(); now.Before(a.next) {
			// The failure stays on file by day. Its wait belongs only to
			// that night, even at a tick that skipped the start check.
			if a.asked.stands() && now.Before(a.asked.last.Until) || a.hours.OnOrNext(s.localTime()).Date() == a.night {
				held.NotBefore = a.next
			}
		}
	case p.hasEnded():
		held.Why, held.Since = holdTick, p.endedAt
	default:
		w.Piece = &AfterHoursPiece{Night: p.night, Process: p.pid, Since: p.started}
		held.Why, held.Since = holdGoing, p.started
	}
	if held.Why != "" {
		held.Fault = s.writable(a.said[held.Why])
		w.HeldBack = &held
	}
	if w == (AfterHoursWritten{}) {
		return nil
	}
	return &w
}
