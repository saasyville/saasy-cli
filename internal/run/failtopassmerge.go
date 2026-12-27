package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// Which run made the commit that was merged. A pull request can be merged at
// another commit than the last one a gate passed: a person merges while a
// later round goes on, or adds a commit of their own. A verdict on the last
// passed commit would then be of code that is not on the base branch.

// FailToPassUnread is a file of the records that could not be read: its name
// under the records' folder, and why.
type FailToPassUnread struct {
	File string
	Err  error
	// merged is set for the file of a ticket that is merged, or that may be, so
	// that a look which passed it over is not taken for a whole one.
	merged bool
}

// MissingRecordError is a ticket that cannot be told of while run records
// cannot be read, since one of them may be the one it lacks. Which they are is
// said once, beside the answer (FailToPassUnread).
type MissingRecordError struct{ Unread int }

func (e *MissingRecordError) Error() string {
	return fmt.Sprintf("the run records that were read do not settle it, and %d could not be read, one of which may be this ticket's", e.Unread)
}

// readRuns reads each run record of the project once, and gives the real ones
// by ticket, and those that could not be read. The error is a folder that
// cannot be listed, or a context that ended, which stops it between two reads.
func (f *FailToPass) readRuns(ctx context.Context) (map[string][]*ticket.RunRecord, []FailToPassUnread, error) {
	names, err := recordNames(f.Records.Runs())
	if err != nil {
		return nil, nil, err
	}
	read := f.readRun
	if read == nil {
		read = f.Records.ReadRun
	}
	runs := map[string][]*ticket.RunRecord{}
	var unread []FailToPassUnread
	for _, name := range names {
		if ctx.Err() != nil {
			return nil, unread, context.Cause(ctx)
		}
		r, err := read(name)
		switch {
		case err != nil:
			unread = append(unread, FailToPassUnread{File: f.Records.Rel(f.Records.RunPath(name)), Err: err})
		case !r.IsShadow():
			runs[r.Ticket] = append(runs[r.Ticket], r)
		}
	}
	return runs, unread, nil
}

// recordNames are the names of the records in dir, a folder of the records,
// without their ending; none where the folder is not there.
func recordNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("the records cannot be listed: %w", err)
	}
	var names []string
	for _, e := range entries {
		if name, isRecord := strings.CutSuffix(e.Name(), ".json"); isRecord && !e.IsDir() {
			names = append(names, name)
		}
	}
	return names, nil
}

// mergeOf is the run whose record names the ticket's merge, the one started
// last where several do; nil where none does. The merge is written on the
// ticket's latest run, which may not be the one that made the merged commit.
func mergeOf(runs []*ticket.RunRecord) *ticket.RunRecord {
	var merge *ticket.RunRecord
	for _, r := range runs {
		if (r.MergedCommit != "" || r.MergedHead != "") && (merge == nil || startedAfter(r, merge)) {
			merge = r
		}
	}
	return merge
}

// startedAfter tells whether a started after b, the greater ID of two that
// started at once.
func startedAfter(a, b *ticket.RunRecord) bool {
	return a.StartedAt.After(b.StartedAt) || a.StartedAt.Equal(b.StartedAt) && a.RunID > b.RunID
}

// ticketRun is a run of a ticket with whose it is: this machine's, by its own
// copy of the record, or by the records where that copy is gone, or another
// machine's, by the records.
type ticketRun struct {
	rec             *ticket.RunRecord
	gone, elsewhere bool
}

// gatePassed tells whether the run's gate passed, whatever machine made it.
func (r ticketRun) gatePassed() bool {
	return len(r.rec.Gate) > 0 && !slices.ContainsFunc(r.rec.Gate, func(g ticket.GateResult) bool { return !g.Passed })
}

// passed tells whether the run is this machine's and its gate passed.
func (r ticketRun) passed() bool { return !r.elsewhere && r.gatePassed() }

// made tells whether the run made commit: collected it as its verified one, or
// as one it refused, which origin may hold all the same.
func (r ticketRun) made(commit string) bool {
	return commit != "" && (r.rec.VerifiedCommit == commit || r.rec.RefusedCommit == commit)
}

// judgedOnBase tells whether the run's own gate ran the tests on the base and
// judged them. A met check leaves a pass. A failure marked as the work's
// can be a command ended by a signal.
func (r ticketRun) judgedOnBase() bool {
	return slices.ContainsFunc(r.rec.Gate, func(g ticket.GateResult) bool {
		return gate.OnBase(g.Check) && g.Passed
	})
}

// whose says of each of runs, ticket id's real runs in the records, whose it
// is. A run is this machine's where its own copy is here, whose word is then
// taken for all of it, or where the records name this machine: every machine
// of the project writes the records, so no commit to run is taken from them.
// An own copy that cannot be read is an error, since the ticket is known to
// lack it.
func (f *FailToPass) whose(ctx context.Context, id string, runs []*ticket.RunRecord) ([]ticketRun, error) {
	var out []ticketRun
	for _, r := range runs {
		if !runIDRe.MatchString(r.RunID) {
			// No run of saasy's: a row kept by hand and brought in.
			continue
		}
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		own, err := kept(f.Paths, r.RunID)
		switch {
		case errors.Is(err, os.ErrNotExist):
			out = append(out, ticketRun{rec: r, gone: r.Machine == f.Machine, elsewhere: r.Machine != f.Machine})
			continue
		case err != nil:
			return nil, fmt.Errorf("this machine's own copy of run %s's record cannot be read: %w", r.RunID, err)
		case own.Ticket != id || own.IsShadow():
			return nil, fmt.Errorf("this machine's own copy of run %s's record is not of a real run of ticket %s, as the records have it", r.RunID, id)
		}
		out = append(out, ticketRun{rec: own})
	}
	return out, nil
}

// madeMerged finds the run that made the merged commit, head, among runs, a
// ticket's: this machine's last run whose gate passed where it is that one's,
// with no cause, or else another, with why the ticket cannot be judged by it,
// a run of another machine's having no cause either. Where head is not known,
// the last run whose gate passed, whatever machine made it, is given beside
// the cause, for what its gate judged: nothing is run by that. The causes are
// asked in order, since two runs can have made one commit: a gate judged again
// is a run of its own.
func madeMerged(head string, runs []ticketRun) (*ticketRun, FailToPassCannot) {
	last := func(is func(r ticketRun) bool) *ticketRun {
		var last *ticketRun
		for i, r := range runs {
			if is(r) && (last == nil || startedAfter(r.rec, last.rec)) {
				last = &runs[i]
			}
		}
		return last
	}
	if head == "" {
		return last(ticketRun.gatePassed), CannotMergedUnknown
	}
	if passed := last(ticketRun.passed); passed != nil && passed.made(head) {
		return passed, ""
	}
	if r := last(func(r ticketRun) bool { return r.passed() && r.made(head) }); r != nil {
		return r, CannotEarlierMerged
	}
	if r := last(func(r ticketRun) bool { return !r.elsewhere && r.made(head) }); r != nil {
		return r, CannotUngatedMerged
	}
	if r := last(func(r ticketRun) bool { return r.elsewhere && r.made(head) }); r != nil {
		return r, ""
	}
	return nil, CannotNoRunMade
}
