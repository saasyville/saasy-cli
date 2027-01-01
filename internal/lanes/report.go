package lanes

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// What `saasy lanes` says, gathered: who holds each lane of the project's
// repositories and of this machine, and what waits, or why that is not known.

// report is the whole, as --json prints it. A list is null where it is not known
// and empty where nothing is in it. What says why stands where the failure is:
// at the top for the lists of every repository, and else beside the list.
type report struct {
	Project string `json:"project"`
	// NotLookedAt is set in the Architect's session alone, where the holders are
	// by the records alone. Nothing failed there.
	NotLookedAt string `json:"not_looked_at,omitempty"`
	// StatusNote is the daemon's status note, which each by_status_note comes
	// from. It is set in the Architect's session alone.
	StatusNote *entries.Source `json:"status_note,omitempty"`
	// Repos has one entry for each repository, in the order of its first
	// Builder's name.
	Repos []repoReport `json:"builder_lanes_per_repo"`
	// ReposUnread is why Repos and OnNoRepo are null.
	ReposUnread *cli.ErrorValues `json:"repos_unread,omitempty"`
	// TicketsUnread is why each repository's lists and OnNoRepo are null.
	TicketsUnread *cli.ErrorValues `json:"tickets_unread,omitempty"`
	// OnNoRepo are the tickets at a status that runs whose Builder the charter
	// does not register, which are in no repository's queue. Why is "" for one
	// that nothing else keeps out of a queue.
	OnNoRepo []leftOutReport `json:"on_no_repo"`
	Machine  machineReport   `json:"builder_lanes_per_machine"`
	CI       ciReport        `json:"ci_lanes_per_machine"`

	// errs are why something was not known, each once.
	errs []error
}

type repoReport struct {
	Repository string         `json:"repository"`
	Builders   []string       `json:"builders"`
	Number     int            `json:"number"`
	Held       []holderReport `json:"held"`
	// Unread is why Held alone is null.
	Unread *cli.ErrorValues `json:"unread,omitempty"`
	// ByNote stands beside Held, which does not count its tickets.
	ByNote *leftRunsReport `json:"by_status_note,omitempty"`
	// Waiting is the repository's queue, in the order in which its tickets are
	// picked, one that holds a lane already and waits for its next run among them.
	Waiting []waitingReport `json:"waiting"`
	LeftOut []leftOutReport `json:"left_out"`
}

type ticketReport struct {
	Ticket  string `json:"ticket"`
	Builder string `json:"builder"`
	Status  string `json:"status"`
}

type holderReport struct {
	ticketReport
	// Why is "" where the ticket's own record says that it holds the lane, and
	// Lock what the lock of its runs says where Why goes by that.
	Why  HolderWhy `json:"why,omitempty"`
	Lock string    `json:"lock,omitempty"`

	said string
}

type waitingReport struct {
	ticketReport
	HoldsLane bool `json:"holds_repo_builder_lane"`
}

type leftOutReport struct {
	ticketReport
	Why          LeftOutWhy         `json:"why,omitempty"`
	Dependencies []dependencyReport `json:"dependencies,omitempty"`
}

type dependencyReport struct {
	Ticket string           `json:"ticket"`
	Status string           `json:"status,omitempty"`
	Unread *cli.ErrorValues `json:"unread,omitempty"`
}

type machineReport struct {
	Number int                 `json:"number"`
	Held   []machineLaneReport `json:"held"`
	Unread *cli.ErrorValues    `json:"unread,omitempty"`
	// NotLookedAt is why Held is null in the Architect's session, and is set
	// nowhere else. ByNote is what the daemon's status note says in its place.
	NotLookedAt string             `json:"not_looked_at,omitempty"`
	ByNote      *machineNoteReport `json:"by_status_note,omitempty"`
}

// machineLaneReport is who holds one of this machine's lanes, of either kind, or
// waits for one.
type machineLaneReport struct {
	Project string    `json:"project,omitempty"`
	Ticket  string    `json:"ticket,omitempty"`
	Process int       `json:"process,omitempty"`
	Since   time.Time `json:"since,omitzero"`
	// UnknownRun is set where the holder's line names nobody, and Unread where that
	// is because it could not be read.
	UnknownRun bool             `json:"unknown_run,omitempty"`
	Unread     *cli.ErrorValues `json:"unread,omitempty"`
}

// notKnown keeps err, which the command fails with, and gives its values.
func (r *report) notKnown(err error) *cli.ErrorValues {
	r.errs = append(r.errs, err)
	return valuesOf(err)
}

func valuesOf(err error) *cli.ErrorValues {
	v := cli.ValuesOf(err)
	return &v
}

// forALook is err, of SeePlaces, saying what to do to one that only looks.
func forALook(err error) error {
	var fault PlaceFault
	if !errors.As(err, &fault) {
		return err
	}
	return cli.WithHint(fault.Code, err, "; ", cmp.Or(fault.Mend, sayLookAgain))
}

// recordsFault is err, of a read of the project's charter or tickets. Nothing is
// broken where another process held the records all the while, or where the
// command was stopped, so nothing is to be mended there.
func recordsFault(ctx context.Context, what string, err error) error {
	hint := mendRead
	var held *ticket.LockTimeoutError
	if errors.As(err, &held) || ctx.Err() != nil {
		hint = sayLookAgain
	}
	return cli.WithHint(CodeRepoLanesUnread, fmt.Errorf("%s: %w", what, err), "; ", hint)
}

func reportOf(t *ticket.Ticket) ticketReport {
	return ticketReport{Ticket: t.ID, Builder: t.To, Status: t.Status}
}

func reportOfLeftOut(o LeftOut) leftOutReport {
	x := leftOutReport{ticketReport: reportOf(o.Ticket), Why: o.Why}
	for _, d := range o.Dependencies {
		dep := dependencyReport{Ticket: d.Ticket, Status: d.Status}
		if d.Err != nil {
			dep.Unread = valuesOf(d.Err)
		}
		x.Dependencies = append(x.Dependencies, dep)
	}
	return x
}

// ch is nil, or svc's tickets are not to be read, where err is given and says
// why.
func (r *report) seeRepos(ctx context.Context, p config.Paths, svc *ticket.Service, ch *charter.Charter, err error) {
	if config.ArchitectSession() {
		r.NotLookedAt = sayLocksNotLookedAt
	}
	if ch == nil {
		r.ReposUnread = r.notKnown(recordsFault(ctx, sayReposUnread, err))
		return
	}
	var queue []*ticket.Ticket
	var out []LeftOut
	if err == nil {
		var entries []*ticket.Entry
		if entries, err = svc.Index.List(ticket.Filter{Project: svc.Project, Type: ticket.TypeTask}); err == nil {
			queue, out = Waiting(svc, entries)
		}
	}
	known := err == nil
	if !known {
		r.TicketsUnread = r.notKnown(recordsFault(ctx, sayTicketsUnread, err))
	}
	r.Repos = []repoReport{}
	for _, name := range ch.Builders.Names() {
		on := ch.Builders.OnRepository(name)
		if on[0] != name {
			continue
		}
		repo := repoReport{Repository: ch.Builders.Repository(name), Builders: on, Number: ch.Builders[name].RepoLanes()}
		if known {
			repo.Held, repo.Unread = r.holders(p, svc, ch, name)
			repo.waits(queue, out)
		}
		r.Repos = append(r.Repos, repo)
	}
	if !known {
		return
	}
	r.OnNoRepo = []leftOutReport{}
	registered := func(t *ticket.Ticket) bool { _, ok := ch.Builders[t.To]; return ok }
	for _, t := range queue {
		if !registered(t) {
			r.OnNoRepo = append(r.OnNoRepo, leftOutReport{ticketReport: reportOf(t)})
		}
	}
	for _, o := range out {
		if !registered(o.Ticket) {
			r.OnNoRepo = append(r.OnNoRepo, reportOfLeftOut(o))
		}
	}
}

func (r *report) holders(p config.Paths, svc *ticket.Service, ch *charter.Charter, builder string) ([]holderReport, *cli.ErrorValues) {
	var l *Repo
	var err error
	if config.ArchitectSession() {
		l, err = OfRecords(svc, ch, builder)
	} else {
		l, err = Of(p, svc, ch, builder, locks.Wait)
	}
	if err != nil {
		return nil, r.notKnown(err)
	}
	held := []holderReport{}
	for _, h := range l.Holders {
		x := holderReport{ticketReport: ticketReport{Ticket: h.Ticket, Builder: h.Builder, Status: h.Status}, Lock: h.Lock, said: h.beyondRecords()}
		if h.Why != HeldByRecords {
			x.Why = h.Why
		}
		held = append(held, x)
	}
	return held, nil
}

func (repo *repoReport) waits(queue []*ticket.Ticket, out []LeftOut) {
	repo.Waiting, repo.LeftOut = []waitingReport{}, []leftOutReport{}
	for _, t := range queue {
		if slices.Contains(repo.Builders, t.To) {
			repo.Waiting = append(repo.Waiting, waitingReport{reportOf(t), t.HoldsLane})
		}
	}
	for _, o := range out {
		if slices.Contains(repo.Builders, o.Ticket.To) {
			repo.LeftOut = append(repo.LeftOut, reportOfLeftOut(o))
		}
	}
}

func (r *report) seeMachine(p config.Paths, number int, wait time.Duration) {
	r.Machine.Number = number
	if config.ArchitectSession() {
		r.Machine.NotLookedAt = sayMachineNotLookedAt
		return
	}
	held, err := SeePlaces(p, wait)
	if err != nil {
		r.Machine.Unread = r.notKnown(forALook(err))
		return
	}
	r.Machine.Held = []machineLaneReport{}
	for _, h := range held {
		r.Machine.Held = append(r.Machine.Held, reportOfHolder(h))
	}
}

func reportOfHolder(h PlaceHolder) machineLaneReport {
	x := machineLaneReport{Project: h.Project, Ticket: h.Ticket, Process: h.PID, Since: h.Since, UnknownRun: h.Ticket == ""}
	if h.Err != nil {
		x.Unread = valuesOf(h.Err)
	}
	return x
}
