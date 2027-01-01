package entries

import (
	"fmt"
	"time"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// How a command says what it has from the note, to a program and to a person:
// the commands that read it say it in one form.

const (
	sayNow      = "%s are from the status note that this machine's daemon wrote at %s"
	sayLast     = "%s are from the last status note of this machine's daemon, written at %s, and what goes on since is not known: %s"
	sayMore     = "; `%s` in your own terminal says more"
	sayNoLease  = "; the project's lease could not be read here: "
	sayNoNote   = "this machine's daemon of the project has written no status note, which would tell the Architect's session more here"
	sayUnread   = "the status note of this machine's daemon could not be read: "
	sayNotKnown = "not known"
	unreadNone  = "there is none"

	// SayNoBuilder is of a Builder that the note gives as null.
	SayNoBuilder    = "a builder that the charter does not register, or that could not be told"
	sayNoTicket     = " of a ticket that is not known"
	sayNoSince      = ", since when is not known"
	sayMayNotClaim  = ", which may not have claimed yet"
	sayMayNotGo     = "; whether it still goes could not be told"
	sayOfKind       = "a run of kind "
	sayStartedByOne = ", started by one of kind "

	sayOfProjectKind = "a project of kind "
)

var (
	runSaid     = map[RunKind]string{RunReal: "a run", RunGateAgain: "a gate-again", RunShadow: "a shadow run", RunUnknown: "a run, real or a shadow's,"}
	starterSaid = map[Starter]string{ByDaemon: "", ByPerson: ", started by a person", ByUnknown: ", started by whom is not known"}
	claimedSaid = map[Answer]string{Yes: "", No: ", which has not claimed yet"}
	whyNotSaid  = map[WhyNot]string{
		TooLong:       "the note with it was too long",
		LocksUnread:   "the daemon could not look at every run's lock",
		MachineUnread: "the daemon could not look at the machine Builder lanes",
		CIUnread:      "the daemon could not look at the CI lanes and what waits for one",
		StateAlone:    "the note gives the daemon's state alone",
		NoSuchPart:    "the note has nothing of it, as an older saasy's has not",
		TicketUnread:  "the ticket of a run going here is not known or could not be read",
	}
	checkOfSaid = map[CheckOf]string{
		CheckOfNobody:         "no project",
		CheckOfThisProject:    "this project",
		CheckOfAnotherProject: "another project",
		CheckOfUnknown:        "a project that is not known",
	}
)

// WhyNone is why nothing comes from a note.
type WhyNone string

const (
	NoNote     WhyNone = "no_note"
	NoteUnread WhyNone = "note_unread"
)

type Source struct {
	WrittenAt time.Time `json:"written_at,omitzero"`
	Machine   string    `json:"machine,omitempty"`
	PID       int       `json:"pid,omitempty"`
	State     State     `json:"state,omitempty"`
	// Now is whether the note counts as now. NotNow is why not, where there is
	// one; what it says is then the last that was written, and no more is known.
	Now    bool   `json:"now"`
	NotNow NotNow `json:"not_now,omitempty"`
	// LeaseUnread is why the lease that the note is judged by could not be read.
	LeaseUnread string `json:"lease_unread,omitempty"`
	// Unread is in words why nothing comes from a note, and UnreadKind the same
	// for a program, "" where something does.
	Unread     string  `json:"unread,omitempty"`
	UnreadKind WhyNone `json:"unread_kind,omitempty"`
}

func (r Reading) Source() *Source {
	switch {
	case r.Err != nil:
		return &Source{Unread: r.Err.Error(), UnreadKind: NoteUnread}
	case r.Note == nil:
		return &Source{Unread: unreadNone, UnreadKind: NoNote}
	}
	n := r.Note
	s := &Source{WrittenAt: n.WrittenAt, Machine: n.Machine, PID: n.PID, State: n.State, Now: r.NotNow == "", NotNow: r.NotNow}
	if r.LeaseErr != nil {
		s.LeaseUnread = r.LeaseErr.Error()
	}
	return s
}

// Said is the one line of a command that says what comes from the note, when
// that was written, whether it counts as now, and that command, run in a
// terminal, says more; or why nothing comes from it.
func (s Source) Said(what, command string) string {
	switch s.UnreadKind {
	case NoNote:
		return sayNoNote
	case NoteUnread:
		return sayUnread + cli.WrittenOut(s.Unread)
	}
	at, more := s.WrittenAt.UTC().Format(time.RFC3339), fmt.Sprintf(sayMore, command)
	if s.Now {
		return fmt.Sprintf(sayNow, what, at) + more
	}
	why := string(s.NotNow)
	if s.NotNow == NotNowState {
		why += ", " + string(s.State)
	}
	if s.LeaseUnread != "" {
		why += sayNoLease + s.LeaseUnread
	}
	return fmt.Sprintf(sayLast, what, at, cli.WrittenOut(why)) + more
}

// Said is the run in words, what is not known of it said as not known.
func (r Run) Said(c cli.Palette) string {
	said, ok := runSaid[r.Kind]
	if !ok {
		said = sayOfKind + cli.WrittenOut(string(r.Kind))
	}
	if r.Ticket != nil {
		said += " of ticket " + c.Bold(cli.WrittenOut(*r.Ticket))
	} else {
		said += sayNoTicket
	}
	if r.Builder != nil {
		said += " by builder " + cli.WrittenOut(*r.Builder)
	} else {
		said += " by " + SayNoBuilder
	}
	if r.Since != nil {
		said += ", since " + r.Since.UTC().Format(time.RFC3339)
	} else {
		said += sayNoSince
	}
	by, ok := starterSaid[r.StartedBy]
	if !ok {
		by = sayStartedByOne + cli.WrittenOut(string(r.StartedBy))
	}
	claimed, ok := claimedSaid[r.Claimed]
	if !ok {
		claimed = sayMayNotClaim
	}
	said += by + claimed
	if r.Goes != Yes {
		said += sayMayNotGo
	}
	return said
}

// Words are why something of the note is not known, a kind that this saasy does
// not know by its name.
func (w WhyNot) Words() string {
	if w == "" {
		return sayNotKnown
	}
	words, ok := whyNotSaid[w]
	if !ok {
		words = cli.WrittenOut(string(w))
	}
	return sayNotKnown + ": " + words
}

func (c CheckOf) Words() string {
	words, ok := checkOfSaid[c]
	if !ok {
		return sayOfProjectKind + cli.WrittenOut(string(c))
	}
	return words
}
