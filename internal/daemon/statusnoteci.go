package daemon

import (
	"errors"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/lanes"
)

// What the status note says of the machine's CI lanes: the project's own gates
// that have one or wait for one, every other project's as numbers alone, and the
// check of merged tests where it has them all.

// noteCIWait is how long the note's look waits for the lock under which the CI
// lanes are counted. The tick waits with it, and a look holds that lock for an
// instant.
const noteCIWait = time.Second

type lineOf int

const (
	ofNobody lineOf = iota
	ofAnother
	ofOurs
)

// lookForNoteCI is the note's look at the CI lanes, one a tick. A test stands in
// for it.
var lookForNoteCI = func(p config.Paths) (lanes.CILook, error) { return lanes.SeeCILanes(p, noteCIWait) }

// seeCILanes gives w the CI lanes. It says since when a gate waits and never for
// how long, so that a tick that finds the same gates makes the same note.
func (s *server) seeCILanes(w *entries.Work) {
	w.CI = &entries.CILanes{Number: s.ciLanes}
	look, err := lookForNoteCI(s.o.Paths)
	if err != nil {
		s.sayOnce(&s.note.ciSaid, "the CI lanes could not be looked at for the status note, which says so", err.Error())
		w.CI.NotKnown, w.CI.JobsNotKnown = entries.CIUnread, entries.CIUnread
		return
	}
	s.note.ciSaid = ""
	held, waiting, check := len(look.Held), len(look.Waiting), s.checkOf(look.Every)
	var othersHold, unknownHold, othersWait, unknownWait int
	jobs := []entries.CIJob{}
	var unread []error
	if look.Every != nil {
		unread = append(unread, look.Every.Err)
	}
	add := func(h lanes.PlaceHolder, job entries.CIJob, others, unknown *int) {
		unread = append(unread, h.Err)
		switch s.whose(h) {
		case ofNobody:
			*unknown++
		case ofAnother:
			*others++
		case ofOurs:
			job.Ticket, job.Since = ticketNamed(h.Ticket), entries.At(h.Since)
			jobs = append(jobs, job)
		}
	}
	for _, h := range look.Held {
		add(h, entries.CIJob{HasLane: true}, &othersHold, &unknownHold)
	}
	for i, j := range look.Waiting {
		add(j.PlaceHolder, entries.CIJob{Place: i + 1, Kind: j.Kind.Named()}, &othersWait, &unknownWait)
	}
	w.CI.Held, w.CI.OtherProjects, w.CI.UnknownRuns = &held, &othersHold, &unknownHold
	w.CI.Waiting, w.CI.WaitingOfOther, w.CI.WaitingUnknown = &waiting, &othersWait, &unknownWait
	w.CI.Check, w.CI.Jobs = &check, jobs
	if err := errors.Join(unread...); err != nil {
		s.sayOnce(&s.note.ciLinesSaid, "whose gate has a CI lane or waits for one, or whose check has every one, could not be read; the status note counts it as an unknown one", err.Error())
	} else {
		s.note.ciLinesSaid = ""
	}
}

func (s *server) checkOf(every *lanes.PlaceHolder) entries.CheckOf {
	switch {
	case every == nil:
		return entries.CheckOfNobody
	case every.Err != nil || every.Project == "":
		return entries.CheckOfUnknown
	case every.Project == s.o.Project:
		return entries.CheckOfThisProject
	}
	return entries.CheckOfAnotherProject
}

func (s *server) whose(h lanes.PlaceHolder) lineOf {
	switch {
	case h.Err != nil || h.Ticket == "":
		return ofNobody
	case h.Project != s.o.Project:
		return ofAnother
	}
	return ofOurs
}
