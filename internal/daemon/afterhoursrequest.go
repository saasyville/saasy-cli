package daemon

import (
	"errors"
	"slices"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/run"
)

// A person's request to begin the night's after-hours work now, as the daemon
// follows it. While it stands the time counts as inside its night's hours
// (nightNow), and nothing else that holds the work back changes. The daemon
// removes the file once the request is over, at any tick, whether or not that
// tick could start anything.

// requestEnd is why a request is over, "" while it stands.
type requestEnd string

const (
	requestPast     requestEnd = "its night has ended"
	requestPaused   requestEnd = "after hours is paused on this machine"
	requestUnlisted requestEnd = "the charter does not list the job"
	requestDone     requestEnd = "nothing is left this night"
	requestNotKnown requestEnd = "nothing is left but merged tickets that are not known now"
)

// asked is what the daemon remembers of the request while its file is there:
// the one it read last, kept once it is over, since a file that could not be
// removed holds no new one.
type asked struct {
	last run.AfterHoursRequest
	over requestEnd
	// unread and unremoved are what was said last of a file that could not be
	// read, or removed.
	unread, unremoved string
}

// readRequest reads the request's file, and is nil where none is there. A file
// that cannot be read is no request, and is removed. A request that was not
// there at the last read has the daemon look again though this night's work had
// ended, or its charter listed none, and begin its waits anew.
func (s *server) readRequest() *run.AfterHoursRequest {
	a := &s.after
	r, err := run.ReadAfterHoursRequest(s.o.Paths, s.o.Project)
	if err != nil {
		// Joined, so that one that stays because it cannot be removed is said once.
		err = errors.Join(err, run.ClearAfterHoursRequest(s.o.Paths, s.o.Project))
		s.sayOnce(&a.asked.unread, "a request for after-hours work could not be read; it counts for nothing and is removed, and `saasy after-hours start` asks again", err.Error())
		return nil
	}
	switch {
	case r == nil:
		a.asked = asked{}
		return nil
	case r.Is(a.asked.last):
		a.asked.unread = ""
		return r
	}
	a.asked = asked{last: *r}
	a.nothingLeft, a.unlisted, a.failures, a.next, a.failed = false, false, 0, time.Time{}, ""
	s.log.Info("a person asked for the night's after-hours work now; until the request is over, the time counts as inside the hours", "by", r.By, "night", r.Night.Format(time.DateOnly), "until", r.Until.Format(time.RFC3339))
	return r
}

// request is the request that stands at now, or nil.
func (s *server) request(now time.Time) *run.AfterHoursRequest {
	r := s.readRequest()
	if r == nil || s.after.asked.over != "" || !now.Before(r.Until) {
		return nil
	}
	return r
}

// followRequest removes a request that is over. The pause is asked as it is
// read here: one that cannot be looked for holds the work back, and may not be
// set.
func (s *server) followRequest() {
	r := s.readRequest()
	if r == nil {
		return
	}
	over := s.after.asked.over
	if over == "" {
		now := s.localTime()
		if pause, _ := run.ReadAfterHoursPause(s.o.Paths, now); pause != nil {
			over = requestPaused
		}
		if !now.Before(r.Until) {
			over = requestPast
		}
	}
	if over != "" {
		s.endRequest(over)
	}
}

// endRequest ends the request read last, for why, and removes its file, unless
// that holds a newer one by now.
func (s *server) endRequest(why requestEnd) {
	a := &s.after.asked
	if a.over == "" {
		a.over = why
		s.log.Info("a person's request for after-hours work is over", "why", string(why), "by", a.last.By, "night", a.last.Night.Format(time.DateOnly))
	}
	if r, err := run.ReadAfterHoursRequest(s.o.Paths, s.o.Project); err != nil || r == nil || !r.Is(a.last) {
		return
	}
	if err := run.ClearAfterHoursRequest(s.o.Paths, s.o.Project); err != nil {
		s.sayOnce(&a.unremoved, "a request for after-hours work that is over is still there, and counts for nothing", err.Error())
	}
}

// noteJobs takes what a charter says of the job, whatever the daemon read it
// for. A request for a job it does not list is over.
func (s *server) noteJobs(ch *charter.Charter) {
	a := &s.after
	a.unlisted = !slices.Contains(ch.AfterHours, charter.JobFailToPass)
	if a.unlisted && a.asked.stands() {
		s.endRequest(requestUnlisted)
	}
}

// stands reports whether the request read last is there and not over.
func (a *asked) stands() bool { return !a.last.At.IsZero() && a.over == "" }

// since reports whether the request that stands is not the one the piece began
// under: what that piece found says nothing of the look the request asks for.
func (a *asked) since(p *piece) bool {
	return a.stands() && (p.request == nil || !p.request.Is(a.last))
}
