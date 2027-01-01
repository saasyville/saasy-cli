package lanes

import (
	"fmt"
	"io"
	"log/slog"
	"slices"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// What `saasy lanes` says from the daemon's status note, in the Architect's
// session alone, to which the files that tell it are closed. It stands beside
// what the records say, and no count of the holders goes by it.

const (
	lanesCommand    = "saasy lanes"
	sayFromNote     = "the runs of closed or parked tickets, the holders of a machine Builder lane, the gates that have a CI lane or wait for one, and whether the night's check has every one"
	sayFromNoteNoCI = "the runs of closed or parked tickets and the holders of a machine Builder lane"
	sayByRecords    = " by the records"
	sayStillGoes    = "its run still goes on this machine"
	sayStillWent    = "its run still went on this machine then"
	sayMayStillGo   = "whether its run still goes on this machine could not be told"
	sayLeftRuns     = "whether a run of a closed or parked ticket still goes is "
	sayOtherLeft    = "whether a run of another closed or parked ticket still goes is "
	sayNoLeftRun    = "the note has no run of a closed or parked ticket"
	sayMayHold      = "; whether it holds a machine Builder lane is not known"
	sayOtherHolders = "whether another run of the project holds one is "

	// What labels a holder by the note: one that is, one that was where the note
	// does not count as now, and one that may be either way.
	heldNow   = "held"
	heldThen  = "was held"
	heldMaybe = "unsure"
)

// laneKeepers are the kinds of a run that keep a ticket's repo Builder lane. A
// shadow keeps none, and of any other kind that is not known.
var laneKeepers = []entries.RunKind{entries.RunReal, entries.RunGateAgain}

// leftRunsReport are the tickets of one repository that are closed or parked
// while the note has a run of them, each of which keeps its repo Builder lane
// until its run ends.
type leftRunsReport struct {
	// Tickets is null where the runs are not known, and NotKnown why.
	Tickets  []leftRunReport `json:"closed_or_parked_with_a_run"`
	NotKnown entries.WhyNot  `json:"not_known,omitempty"`
	// MayLack is why there may be another.
	MayLack entries.WhyNot `json:"may_lack,omitempty"`
}

type leftRunReport struct {
	ticketReport
	Since *time.Time `json:"since"`
	// Goes is unknown too where the run's kind does not tell whether it keeps the
	// lane (laneKeepers).
	Goes entries.Answer `json:"goes"`
}

// machineNoteReport is who holds the machine Builder lanes by the note. The
// counts are null where the daemon could not look, and Runs, the project's own
// that hold one or may, is null where the runs are not known.
type machineNoteReport struct {
	entries.LanesHeld
	Runs         []entries.Run  `json:"runs"`
	RunsNotKnown entries.WhyNot `json:"runs_not_known,omitempty"`
	RunsMayLack  entries.WhyNot `json:"runs_may_lack,omitempty"`
}

// seeNote gives the report what the note read at now tells. svc may be nil where
// the repositories were not read.
func (r *report) seeNote(read entries.Reading, svc *ticket.Service, now time.Time) {
	r.StatusNote = read.Source()
	if read.Note == nil {
		return
	}
	w := read.Note.Work
	r.CI.foundInNote(w, now)
	if w == nil {
		w = &entries.Work{RunsNotKnown: entries.StateAlone, Machine: entries.MachineLanes{LanesHeld: entries.LanesHeld{NotKnown: entries.StateAlone}}}
	}
	r.Machine.ByNote = &machineNoteReport{
		LanesHeld: w.Machine.LanesHeld, RunsNotKnown: w.RunsNotKnown, RunsMayLack: w.RunsMayLack,
		// A clone of null is null, and one with nothing left in it is empty.
		Runs: slices.DeleteFunc(slices.Clone(w.Runs), func(run entries.Run) bool { return run.HoldsMachineLane == entries.No }),
	}
	if r.TicketsUnread != nil || svc == nil {
		return
	}
	for i := range r.Repos {
		repo := &r.Repos[i]
		repo.ByNote = &leftRunsReport{NotKnown: w.RunsNotKnown, MayLack: w.RunsMayLack}
		if w.Runs != nil {
			repo.ByNote.Tickets = []leftRunReport{}
		}
	}
	for _, run := range w.Runs {
		if run.Kind != entries.RunShadow {
			r.leftRun(run, svc)
		}
	}
}

// leftRun gives run to its ticket's repository where that ticket is closed or
// parked. A run whose ticket cannot be told may be one of any repository's.
func (r *report) leftRun(run entries.Run, svc *ticket.Service) {
	var t *ticket.Ticket
	if run.Ticket != nil && ticket.ValidID(*run.Ticket) {
		var err error
		if t, err = svc.Store.ReadTicket(*run.Ticket); err != nil {
			slog.Debug("the ticket of a run in the status note could not be read, which the report says", "ticket", *run.Ticket, "why", err.Error())
			t = nil
		}
	}
	for i := range r.Repos {
		repo := &r.Repos[i]
		switch {
		case t == nil:
			repo.ByNote.MayLack = entries.TicketUnread
		case t.Type == ticket.TypeTask && t.KeepsNoLane() && slices.Contains(repo.Builders, t.To):
			x := leftRunReport{ticketReport: reportOf(t), Since: run.Since, Goes: run.Goes}
			if !slices.Contains(laneKeepers, run.Kind) {
				x.Goes = entries.Unknown
			}
			repo.ByNote.Tickets = append(repo.ByNote.Tickets, x)
		}
	}
}

// heldWord labels a holder by the note, sure where the note says that it is one,
// and now where the note counts as now.
func heldWord(sure entries.Answer, now bool) string {
	switch {
	case sure != entries.Yes:
		return heldMaybe
	case now:
		return heldNow
	}
	return heldThen
}

func line(w io.Writer, c cli.Palette, what, said string) {
	fmt.Fprintf(w, "    %s  %s\n", label(c, what), said)
}

func (l *leftRunsReport) print(w io.Writer, c cli.Palette, now bool) {
	if l == nil {
		return
	}
	for _, t := range l.Tickets {
		note := sayStillGoes
		switch {
		case t.Goes != entries.Yes:
			note = sayMayStillGo
		case !now:
			note = sayStillWent
		}
		row(w, c, heldWord(t.Goes, now), t.ticketReport, note)
	}
	switch {
	case l.Tickets == nil:
		line(w, c, "", sayLeftRuns+l.NotKnown.Words())
	case l.MayLack != "":
		line(w, c, "", sayOtherLeft+l.MayLack.Words())
	case len(l.Tickets) == 0:
		line(w, c, "", c.Dim(sayNoLeftRun))
	}
}

func (m *machineNoteReport) print(w io.Writer, c cli.Palette, of string, now bool) {
	held := heldWord(entries.Yes, now)
	switch {
	case m.Held == nil:
		fmt.Fprintf(w, "  %s\n", of)
		line(w, c, held, m.NotKnown.Words())
	case now:
		fmt.Fprintf(w, "  %s, %d held\n", of, *m.Held)
	default:
		fmt.Fprintf(w, "  %s, %d held then\n", of, *m.Held)
	}
	for _, run := range m.Runs {
		said := run.Said(c)
		if run.HoldsMachineLane != entries.Yes {
			said += sayMayHold
		}
		line(w, c, heldWord(run.HoldsMachineLane, now), said)
	}
	if n := m.OtherProjects; n != nil && *n > 0 {
		line(w, c, held, "by "+counted(*n, "run")+" of other projects")
	}
	if n := m.UnknownRuns; n != nil && *n > 0 {
		line(w, c, held, "by "+counted(*n, "unknown run"))
	}
	switch {
	case m.Runs == nil && m.Held != nil:
		line(w, c, "", sayOtherHolders+m.RunsNotKnown.Words())
	case m.Runs != nil && m.RunsMayLack != "":
		line(w, c, "", sayOtherHolders+m.RunsMayLack.Words())
	}
}

// fromNote names the CI lanes only where the note has a part on them, which an
// older saasy's has not, nor one that gives the daemon's state alone.
func (r report) fromNote() string {
	if n := r.CI.ByNote; n != nil && (n.NotKnown == entries.NoSuchPart || n.NotKnown == entries.StateAlone) {
		return sayFromNoteNoCI
	}
	return sayFromNote
}
