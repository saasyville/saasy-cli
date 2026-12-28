package run

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/ticket"
)

// FailToPassTicket is a merged ticket with what a look answered of it.
type FailToPassTicket struct {
	Ticket *ticket.Ticket
	Look   FailToPassLook

	// merged is when the run whose record names the merge ended, zero where no
	// record that was read names it. The records hold no time of the merge.
	merged time.Time
}

// FailToPassNight is a project's merged tickets by what a night does with
// each. Every list goes by when the run that names the merge ended, the oldest
// first, and then by the ticket's ID.
type FailToPassNight struct {
	// Judged have a verdict, or their run's own gate judged the tests, and
	// Untold are those of them whose verdict was not told yet, wholly or in
	// part (FailToPassVerdict.Untold).
	Judged []FailToPassTicket
	Untold []FailToPassTicket
	// Unrun are to be given a verdict by a check that runs no command: skipped,
	// or not to be judged here any more.
	Unrun []FailToPassTicket
	// Due are to be checked, in this order.
	Due []FailToPassTicket
	// Elsewhere are another machine's, and NotKnown may be told of later.
	Elsewhere []FailToPassTicket
	NotKnown  []FailToPassTicket
	// Unread are the records' files that could not be read, each once.
	Unread []FailToPassUnread
}

// Night looks at every merged ticket of the project, as Look does at one, and
// reads each run record once for all of them. It runs and writes nothing. The
// error is a folder of the records that cannot be listed, or a context that
// ended.
func (f *FailToPass) Night(ctx context.Context) (FailToPassNight, error) {
	var night FailToPassNight
	runs, unread, err := f.readRuns(ctx)
	if err != nil {
		return FailToPassNight{}, err
	}
	night.Unread = unread
	merged, err := f.mergedTickets(ctx, runs, &night)
	if err != nil {
		return FailToPassNight{}, err
	}
	for _, m := range merged {
		if ctx.Err() != nil {
			return FailToPassNight{}, context.Cause(ctx)
		}
		m.Look = f.nightLook(ctx, m.Ticket, runs[m.Ticket.ID], len(unread))
		night.put(m, f.Redact)
	}
	if ctx.Err() != nil {
		return FailToPassNight{}, context.Cause(ctx)
	}
	return night, nil
}

// Each ticket has its own limit within the time left for the whole look.
// Two stalled git calls can exhaust that time.
func (f *FailToPass) nightLook(ctx context.Context, t *ticket.Ticket, runs []*ticket.RunRecord, unread int) FailToPassLook {
	if look, told := f.lookAtVerdict(t.ID); told {
		return look
	}
	lookCtx, cancel := context.WithTimeout(ctx, lookLimit)
	defer cancel()
	return f.lookAtRuns(lookCtx, t, runs, unread)
}

// put files a ticket by its look's answer. One not merged is in no list.
func (n *FailToPassNight) put(m FailToPassTicket, redact FailToPassRedact) {
	switch m.Look.Answer {
	case FailToPassJudged:
		n.Judged = append(n.Judged, m)
		if v := m.Look.Verdict; v != nil && v.Untold(m.Ticket, redact) != (FailToPassTelling{}) {
			n.Untold = append(n.Untold, m)
		}
	case FailToPassSkip, FailToPassCannotJudge:
		n.Unrun = append(n.Unrun, m)
	case FailToPassDue:
		n.Due = append(n.Due, m)
	case FailToPassElsewhere:
		n.Elsewhere = append(n.Elsewhere, m)
	case FailToPassNotKnown:
		n.NotKnown = append(n.NotKnown, m)
	case FailToPassNotMerged:
	}
}

// notKnown is what the look did not settle, nil where it looked at every merged
// ticket to its end: how many it did not, and the first with its reason.
func (n *FailToPassNight) notKnown() error {
	var tickets []string
	var first error
	for _, t := range n.NotKnown {
		tickets = append(tickets, t.Ticket.ID)
		first = cmp.Or(first, t.Look.Err)
	}
	for _, u := range n.Unread {
		if u.merged {
			tickets = append(tickets, u.File)
			first = cmp.Or(first, u.Err)
		}
	}
	if len(tickets) == 0 {
		return nil
	}
	return fmt.Errorf("whether each merged ticket needs the check is not known now, for %d of them, the first %s: %w", len(tickets), tickets[0], first)
}

// mergedTickets are the tickets whose merge a record of runs names, in a
// night's order, and, while a run record could not be read, those that are
// done with no merge found, which that record may name. A ticket's file that
// cannot be read is added to night's Unread.
func (f *FailToPass) mergedTickets(ctx context.Context, runs map[string][]*ticket.RunRecord, night *FailToPassNight) ([]FailToPassTicket, error) {
	ids, err := recordNames(f.Records.Tickets())
	if err != nil {
		return nil, err
	}
	// A merge whose ticket has no file is a file that cannot be read too.
	for id, of := range runs {
		if mergeOf(of) != nil && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	missing := len(night.Unread) > 0
	var merged []FailToPassTicket
	for _, id := range ids {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		t, err := f.Records.ReadTicket(id)
		if err == nil && t.ID != id {
			err = fmt.Errorf("the ticket names itself %q, not what its file is named for", printable(t.ID))
		}
		merge := mergeOf(runs[id])
		if err != nil {
			night.Unread = append(night.Unread, FailToPassUnread{File: f.Records.Rel(f.Records.TicketPath(id)), Err: err, merged: merge != nil || missing})
			continue
		}
		if merge == nil && (!missing || t.Type != ticket.TypeTask || t.Status != ticket.StatusDone) {
			continue
		}
		merged = append(merged, ticketAtMerge(t, merge))
	}
	orderTickets(merged)
	return merged, nil
}

func ticketAtMerge(t *ticket.Ticket, merge *ticket.RunRecord) FailToPassTicket {
	m := FailToPassTicket{Ticket: t}
	if merge != nil {
		m.merged = merge.StartedAt
		if merge.EndedAt != nil {
			m.merged = *merge.EndedAt
		}
	}
	return m
}

func orderTickets(merged []FailToPassTicket) {
	slices.SortFunc(merged, func(a, b FailToPassTicket) int {
		if c := a.merged.Compare(b.merged); c != 0 {
			return c
		}
		return strings.Compare(a.Ticket.ID, b.Ticket.ID)
	})
}
