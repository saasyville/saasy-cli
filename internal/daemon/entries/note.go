package entries

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The daemon's status note: what it is doing, for a reader to which the files
// that tell it are closed. It gives every cause as a kind and never in words,
// since a text may quote a file, a server, or a person.

// NoteRef is the ref the note lives under, off every branch. No push names it.
const NoteRef = "refs/saasy/status"

// NoteSchemaVersion is the shape of the note this binary writes and reads. A
// kind or a key that a newer saasy adds changes nothing of it.
const NoteSchemaVersion = 1

// MaxAge is how old a note may be and still count as now: the time between two
// renewals of the lease, each of which writes one, and three ticks, in which one
// that failed may land. The note of a daemon that cannot reach origin, and so
// renews nothing, grows older than that though the daemon is at work.
const MaxAge = 13 * time.Minute

type State string

const (
	// Starting is a daemon that has not looked at anything yet.
	Starting State = "starting"
	AtWork   State = "at_work"
	Stopping State = "stopping"
	Stopped  State = "stopped"
)

type Answer string

const (
	Yes     Answer = "yes"
	No      Answer = "no"
	Unknown Answer = "unknown"
)

func AnswerOf(is bool) Answer {
	if is {
		return Yes
	}
	return No
}

// The kinds whose values and words are the daemon's own. A note of a newer
// saasy may hold others.
type (
	HoldKind string
	// WaitKind is why a start is passed over, for one that was refused its
	// refusal's code, and the cause of a hold.
	WaitKind string
	// StartKind is what would have started.
	StartKind   string
	ProblemKind string
)

type RunKind string

const (
	RunReal      RunKind = "real"
	RunGateAgain RunKind = "gate_again"
	RunShadow    RunKind = "shadow"
	RunUnknown   RunKind = "unknown"
)

type Starter string

const (
	ByDaemon  Starter = "daemon"
	ByPerson  Starter = "person"
	ByUnknown Starter = "unknown"
)

type CheckOf string

const (
	CheckOfNobody         CheckOf = "none"
	CheckOfThisProject    CheckOf = "this_project"
	CheckOfAnotherProject CheckOf = "another_project"
	// CheckOfUnknown is a check that has the lanes and does not say whose it is.
	CheckOfUnknown CheckOf = "unknown_project"
)

// kindMax bounds a kind's length, and unknownKind stands for what is none.
const (
	kindMax     = 64
	unknownKind = "unknown"
)

// WhyNot is why something of the note is not known.
type WhyNot string

const (
	// TooLong is of a list left out, since the note with it is over its bound.
	TooLong WhyNot = "too_long"
	// LocksUnread is of the runs where their locks could not all be looked at.
	LocksUnread WhyNot = "run_locks_unread"
	// MachineUnread is of the machine Builder lanes where they could not be
	// looked at.
	MachineUnread WhyNot = "machine_builder_lanes_unread"
	CIUnread      WhyNot = "ci_lanes_unread"
	// StateAlone is a reader's, of a note that says the daemon's state alone.
	StateAlone WhyNot = "state_alone"
	// NoSuchPart is a reader's, of a part that the note does not have.
	NoSuchPart WhyNot = "no_such_part"
	// TicketUnread is a reader's, of a run whose ticket it could not read.
	TicketUnread WhyNot = "ticket_unread"
)

type Note struct {
	SchemaVersion int       `json:"schema_version"`
	WrittenAt     time.Time `json:"written_at"`
	Machine       string    `json:"machine"`
	PID           int       `json:"pid"`
	State         State     `json:"state"`
	// Work is nil in a note that says the state alone.
	Work *Work `json:"work"`
}

// Work is what the daemon found at a tick. A list is null where it is not
// known, with why beside it, and empty where nothing is in it.
type Work struct {
	Runs         []Run  `json:"runs"`
	RunsNotKnown WhyNot `json:"runs_not_known,omitempty"`
	// RunsMayLack is set where a run may go that Runs does not have.
	RunsMayLack WhyNot `json:"runs_may_lack,omitempty"`

	Machine MachineLanes `json:"builder_lanes_per_machine"`
	// CI is nil where the note has no such part, as an older saasy's has none.
	CI *CILanes `json:"ci_lanes_per_machine"`

	Holds         []Hold `json:"holds"`
	HoldsNotKnown WhyNot `json:"holds_not_known,omitempty"`

	PassedOver         []PassedOver `json:"passed_over"`
	PassedOverNotKnown WhyNot       `json:"passed_over_not_known,omitempty"`

	Problems []Problem `json:"problems"`

	AfterHours StartsWait `json:"starts_wait_for_after_hours"`
}

// Run is a run of the project going on the daemon's machine. What is not known
// of it is null or unknown.
type Run struct {
	Ticket *string `json:"ticket"`
	// Builder is null too where the charter does not register it.
	Builder *string    `json:"builder"`
	Kind    RunKind    `json:"kind"`
	Since   *time.Time `json:"since"`
	// Goes is Unknown where the process that holds the run's lock is not confirmed
	// as the run's, and where a run that has ended left its lane held.
	Goes Answer `json:"goes"`
	// Claimed is No until the run has its record, which a run makes as it claims
	// its ticket, and a shadow, which claims none, as it begins.
	Claimed   Answer  `json:"claimed"`
	StartedBy Starter `json:"started_by"`
	// HoldsMachineLane is No for a run of an older saasy, which takes none.
	HoldsMachineLane Answer `json:"holds_machine_builder_lane"`
}

// MachineLanes are the machine Builder lanes, of every project together.
type MachineLanes struct {
	Number int `json:"number"`
	LanesHeld
}

// LanesHeld is how many of them are held, null where that could not be looked at.
type LanesHeld struct {
	Held          *int   `json:"held"`
	OtherProjects *int   `json:"held_by_other_projects"`
	UnknownRuns   *int   `json:"held_by_unknown_runs"`
	NotKnown      WhyNot `json:"not_known,omitempty"`
}

type CILanes struct {
	Number int `json:"number"`
	CIJobs
}

// CIJobs counts the jobs of every project, and Jobs has the project's own alone.
// All of it is null where the lanes could not be looked at, which NotKnown says.
type CIJobs struct {
	LanesHeld
	Waiting        *int     `json:"waiting"`
	WaitingOfOther *int     `json:"waiting_of_other_projects"`
	WaitingUnknown *int     `json:"waiting_of_unknown_runs"`
	Check          *CheckOf `json:"whose_check_has_every_ci_lane"`
	Jobs           []CIJob  `json:"jobs"`
	JobsNotKnown   WhyNot   `json:"jobs_not_known,omitempty"`
}

type CIJob struct {
	// Ticket is null where the job's line names none that is formed as one.
	Ticket  *string `json:"ticket"`
	HasLane bool    `json:"has_ci_lane"`
	// Since is when the job took its lane, or when its wait began.
	Since time.Time `json:"since"`
	// Place is the job's among all that wait, every project's, from 1, and Kind
	// whose gate it is, a round's and a gate-again's being a real run's. Only a job
	// that waits has the two.
	Place int     `json:"place,omitempty"`
	Kind  RunKind `json:"kind,omitempty"`
}

type Hold struct {
	Server  string `json:"server"`
	Account string `json:"account,omitempty"`
	// AccountNotNamed is set where the hold is on accounts and the run that
	// started it named none, so that every account of the server is held.
	AccountNotNamed bool      `json:"account_not_named,omitempty"`
	Kind            HoldKind  `json:"kind"`
	Cause           WaitKind  `json:"cause,omitempty"`
	Until           time.Time `json:"until,omitzero"`
	RefusedAt       time.Time `json:"refused_at,omitzero"`
	Since           time.Time `json:"since,omitzero"`
	TriesEnd        time.Time `json:"tries_end,omitzero"`
}

// PassedOver is a Builder that the daemon passes over, for one reason and one
// kind of start.
type PassedOver struct {
	// Builder is null where the charter does not register it, and where the
	// charter could not be read.
	Builder *string `json:"builder"`
	// Account is <server>.<name>, "" where the Builder has none.
	Account string    `json:"account,omitempty"`
	Kind    WaitKind  `json:"kind"`
	Start   StartKind `json:"start"`
	Tickets []string  `json:"tickets"`
	Since   time.Time `json:"since"`
}

type Problem struct {
	Kind  ProblemKind `json:"kind"`
	Since time.Time   `json:"since"`
}

// StartsWait is whether the project's starts wait for after-hours work going on
// the machine, whichever project's it is.
type StartsWait struct {
	Wait  bool      `json:"wait"`
	Since time.Time `json:"since,omitzero"`
}

// At is t as the note has every time: in UTC and whole seconds, so that a note
// read back is the one written.
func At(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

// KindOf is s where it is formed as a kind is, and "unknown" where it is not, so
// that no text comes into a note in a kind's place. A hyphen stands between two
// letters, as in the code of an error.
func KindOf[K ~string](s string) K {
	letter := func(i int) bool { return i >= 0 && i < len(s) && s[i] >= 'a' && s[i] <= 'z' }
	if s == "" || len(s) > kindMax {
		return unknownKind
	}
	for i := range len(s) {
		if !letter(i) && s[i] != '_' && !(s[i] == '-' && letter(i-1) && letter(i+1)) {
			return unknownKind
		}
	}
	return K(s)
}

// Encode is the note's bytes, within vcs.MaxOwnBlob. Where they would be more,
// the lists that grow with the tickets are left out one after another, the
// longest-growing first, each saying why, and none that has nothing in it. The
// note given is left as it is.
func (n Note) Encode() ([]byte, error) {
	if n.Work != nil {
		work := *n.Work
		if work.CI != nil {
			ci := *work.CI
			work.CI = &ci
		}
		n.Work = &work
	}
	leaveOut := []func(*Work){
		func(w *Work) { leaveList(&w.PassedOver, &w.PassedOverNotKnown) },
		func(w *Work) {
			if leaveList(&w.Runs, &w.RunsNotKnown) {
				w.RunsMayLack = ""
			}
		},
		func(w *Work) {
			if w.CI != nil {
				leaveList(&w.CI.Jobs, &w.CI.JobsNotKnown)
			}
		},
		func(w *Work) { leaveList(&w.Holds, &w.HoldsNotKnown) },
	}
	for {
		raw, err := json.Marshal(n)
		if err != nil {
			return nil, err
		}
		if raw = append(raw, '\n'); len(raw) <= vcs.MaxOwnBlob {
			return raw, nil
		}
		if n.Work == nil || len(leaveOut) == 0 {
			return nil, fmt.Errorf("a status note of %d bytes is over the %d allowed", len(raw), vcs.MaxOwnBlob)
		}
		leaveOut[0](n.Work)
		leaveOut = leaveOut[1:]
	}
}

func leaveList[T any](list *[]T, notKnown *WhyNot) bool {
	if len(*list) == 0 {
		return false
	}
	*list, *notKnown = nil, TooLong
	return true
}

// DecodeNote reads a note. A key or a kind it does not know is no fault.
func DecodeNote(raw []byte) (*Note, error) {
	var n Note
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, fmt.Errorf("it is not one that this saasy reads: %w", err)
	}
	switch {
	case n.SchemaVersion != NoteSchemaVersion:
		return nil, fmt.Errorf("it has schema_version %d, and this saasy reads %d", n.SchemaVersion, NoteSchemaVersion)
	case n.WrittenAt.IsZero() || n.Machine == "" || n.PID <= 0 || n.State == "":
		return nil, errors.New("it lacks when it was written, who wrote it, or the daemon's state")
	}
	return &n, nil
}
