package lanes

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
)

// What `saasy lanes` says of the machine's CI lanes: by a look of its own from a
// terminal, and by the daemon's status note in the Architect's session.

const (
	// CodeCILanesNotCounted is of CI lanes that could not be looked at, since
	// another process held the lock of their count for as long as this one waited.
	CodeCILanesNotCounted cli.ErrorCode = "ci-lanes-not-counted"
	// CodeCILanesUnreadable is of CI lanes, or a queue, that could not be looked at
	// for any other reason.
	CodeCILanesUnreadable cli.ErrorCode = "ci-lanes-unreadable"
)

type ciReport struct {
	Number int                 `json:"number"`
	Held   []machineLaneReport `json:"held"`
	// Waiting is the queue, in the order in which its jobs take a lane.
	Waiting []ciWaitReport `json:"waiting"`
	// Check is the check of merged tests that has every lane. It is absent where
	// none has, and also where that is not known, when Held and Waiting are null.
	Check *ciCheckReport `json:"check_with_every_ci_lane,omitempty"`
	// Unread is why Held and Waiting are null, and NotLookedAt the same in the
	// Architect's session, where ByNote is what the daemon's status note says in
	// their place.
	Unread      *cli.ErrorValues `json:"unread,omitempty"`
	NotLookedAt string           `json:"not_looked_at,omitempty"`
	ByNote      *entries.CIJobs  `json:"by_status_note,omitempty"`

	// at is when it was looked at, to which the time of a wait counts.
	at time.Time
}

type ciWaitReport struct {
	machineLaneReport
	Kind entries.RunKind `json:"kind"`
}

type ciCheckReport struct {
	Project string    `json:"project,omitempty"`
	Process int       `json:"process,omitempty"`
	Since   time.Time `json:"since,omitzero"`
	// UnknownProject is set where the check's line names nobody, and Unread where
	// that is because it could not be read.
	UnknownProject bool             `json:"unknown_project,omitempty"`
	Unread         *cli.ErrorValues `json:"unread,omitempty"`
}

func ciFault(err error) error {
	if held := new(countHeldError); errors.As(err, &held) {
		return cli.WithHint(CodeCILanesNotCounted, err, "; ", sayLookAgain)
	}
	return cli.WithHint(CodeCILanesUnreadable, err, "; ", mendRead)
}

func (r *report) seeCILanes(p config.Paths, number int, wait time.Duration) {
	r.CI.Number = number
	if config.ArchitectSession() {
		r.CI.NotLookedAt = sayCINotLookedAt
		return
	}
	look, err := SeeCILanes(p, wait)
	if err != nil {
		r.CI.Unread = r.notKnown(ciFault(err))
		return
	}
	r.CI.found(look, time.Now())
}

func (r *ciReport) found(look CILook, at time.Time) {
	r.at, r.Held, r.Waiting = at, []machineLaneReport{}, []ciWaitReport{}
	for _, h := range look.Held {
		r.Held = append(r.Held, reportOfHolder(h))
	}
	for _, w := range look.Waiting {
		r.Waiting = append(r.Waiting, ciWaitReport{reportOfHolder(w.PlaceHolder), w.Kind.Named()})
	}
	if c := look.Every; c != nil {
		r.Check = &ciCheckReport{Project: c.Project, Process: c.PID, Since: c.Since, UnknownProject: c.Project == ""}
		if c.Err != nil {
			r.Check.Unread = valuesOf(c.Err)
		}
	}
}

// foundInNote gives the report what work, of the daemon's status note, tells of
// the CI lanes, read at at. work is nil where the note says the state alone.
func (r *ciReport) foundInNote(work *entries.Work, at time.Time) {
	unknown := func(why entries.WhyNot) *entries.CIJobs {
		return &entries.CIJobs{LanesHeld: entries.LanesHeld{NotKnown: why}, JobsNotKnown: why}
	}
	r.at = at
	switch {
	case work == nil:
		r.ByNote = unknown(entries.StateAlone)
	case work.CI == nil:
		r.ByNote = unknown(entries.NoSuchPart)
	default:
		jobs := work.CI.CIJobs
		jobs.Jobs = slices.Clone(jobs.Jobs)
		r.ByNote = &jobs
	}
}

func (r ciReport) print(w io.Writer, c cli.Palette, now bool) {
	of := counted(r.Number, "CI lane")
	switch {
	case r.ByNote != nil:
		r.printNote(w, c, of, now)
		return
	case r.NotLookedAt != "":
		inItsPlace(w, c, of, r.NotLookedAt)
		return
	case r.Unread != nil:
		inItsPlace(w, c, of, unreadLines(c, *r.Unread))
		return
	}
	held := fmt.Sprintf("%d held", len(r.Held))
	if r.Check != nil {
		held = sayEveryHeld
	}
	fmt.Fprintf(w, "  %s, %s, %d waiting\n", of, held, len(r.Waiting))
	if r.Check != nil {
		line(w, c, heldNow, r.Check.said())
	}
	for _, h := range r.Held {
		line(w, c, heldNow, h.line(c))
	}
	for i, h := range r.Waiting {
		said := sayGateOf + h.unknown()
		if !h.UnknownRun {
			said = h.line(c) + waitedFor(h.Since, r.at)
		}
		line(w, c, waitsNow+" "+strconv.Itoa(i+1), said+gateSaid(h.Kind))
	}
}

func (r ciCheckReport) said() string {
	switch {
	case r.Unread != nil:
		return sayEveryCILane + sayCheckUnread + cli.WrittenOut(r.Unread.Message)
	case r.UnknownProject:
		return sayEveryCILane + sayCheckUnnamed
	}
	return fmt.Sprintf("%s: project %s, process %d, since %s", sayEveryCILane, cli.WrittenOut(r.Project), r.Process, r.Since.UTC().Format(time.RFC3339))
}

// waitedFor is how long a job has waited at at that came at since, no time where
// the machine's clock was set back in between.
func waitedFor(since, at time.Time) string {
	return ", for " + max(0, at.Sub(since)).Round(time.Second).String()
}

func gateSaid(kind entries.RunKind) string {
	// A gate-again's waits as a real run's, and is named as one.
	switch kind {
	case entries.RunReal, entries.RunGateAgain:
		return ""
	case entries.RunShadow:
		return sayShadowsGate
	case entries.RunUnknown:
		return sayUnknownsGate
	}
	return sayGateOfKind + cli.WrittenOut(string(kind))
}

func (r ciReport) printNote(w io.Writer, c cli.Palette, of string, now bool) {
	n, held, waits, then := r.ByNote, heldWord(entries.Yes, now), waitsNow, ""
	if !now {
		waits, then = waitsThen, " then"
	}
	if n.Held == nil || n.Waiting == nil {
		fmt.Fprintf(w, "  %s\n", of)
		line(w, c, "", sayCIUse+n.NotKnown.Words())
		return
	}
	every := n.Check != nil && *n.Check != entries.CheckOfNobody
	has := fmt.Sprintf("%d held", *n.Held)
	if every {
		has = sayEveryHeld
	}
	fmt.Fprintf(w, "  %s, %s%s, %d waiting%s\n", of, has, then, *n.Waiting, then)
	if every {
		line(w, c, held, sayEveryCILane+" of "+n.Check.Words())
	}
	for _, j := range n.Jobs {
		said := sayGateOf + sayJobNoTicket
		if j.Ticket != nil {
			said = "ticket " + c.Bold(cli.WrittenOut(*j.Ticket))
		}
		since := ", since " + j.Since.UTC().Format(time.RFC3339)
		if j.HasLane {
			line(w, c, held, said+since)
			continue
		}
		if now {
			since += waitedFor(j.Since, r.at)
		}
		line(w, c, waits, fmt.Sprintf("%s, at place %d of %d%s%s", said, j.Place, *n.Waiting, since, gateSaid(j.Kind)))
	}
	for _, x := range []struct {
		held, waiting *int
		whose         string
	}{{n.OtherProjects, n.WaitingOfOther, sayOtherProjects}, {n.UnknownRuns, n.WaitingUnknown, sayUnknownRuns}} {
		if x.held != nil && *x.held > 0 {
			line(w, c, held, "by "+counted(*x.held, "gate")+x.whose)
		}
		if x.waiting != nil && *x.waiting > 0 {
			line(w, c, waits, counted(*x.waiting, "gate")+x.whose)
		}
	}
	if n.Jobs == nil {
		line(w, c, "", sayCIOwn+n.JobsNotKnown.Words())
	}
	if n.Check == nil {
		line(w, c, "", sayCICheck+entries.WhyNot("").Words())
	}
}
