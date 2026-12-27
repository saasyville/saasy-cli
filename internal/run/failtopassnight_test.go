package run

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// nightTicket is the ID of a night's ticket n, and nightRun its run's.
func nightTicket(n int) string { return fmt.Sprintf("ex-%07x", n) }
func nightRun(n int) string    { return fmt.Sprintf("0b5c1c9e-6a53-4c5e-9a55-%012x", n) }

// merge writes ticket n to the records, done, with a run of it that ended at
// the given minute, its verified commit the one of the digit n, its merge
// named, and this machine's own copy of the run; change edits each record.
func (m *merged) merge(n, minute int, change func(rec *ticket.RunRecord, own bool)) {
	m.t.Helper()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	tk := &ticket.Ticket{
		ID: nightTicket(n), SchemaVersion: ticket.SchemaVersion, Project: "proj", To: "api", Type: ticket.TypeTask, Status: ticket.StatusDone,
		Priority: ticket.PriorityNormal, Title: "a ticket", Body: "words", Version: 1, Author: "architect", Machine: "host-a", CreatedAt: at, UpdatedAt: at,
	}
	if err := m.f.Records.WriteTicket(tk); err != nil {
		m.t.Fatal(err)
	}
	m.ran(nightRun(n), 0, all(func(rec *ticket.RunRecord, own bool) {
		ended := at.Add(time.Duration(minute) * time.Minute)
		rec.Ticket, rec.EndedAt, rec.VerifiedCommit = tk.ID, &ended, strings.Repeat(fmt.Sprintf("%x", n%16), 40)
		if !own {
			rec.MergedHead = rec.VerifiedCommit
		}
	}, func(rec *ticket.RunRecord, own bool) {
		if change != nil {
			change(rec, own)
		}
	}))
}

// idsOf are the IDs of tickets, in their order.
func idsOf(tickets []FailToPassTicket) []string {
	var ids []string
	for _, t := range tickets {
		ids = append(ids, t.Ticket.ID)
	}
	return ids
}

// A night's call puts each merged ticket in the one list of what the night
// does with it, reading each run record once for all of them, and a file that
// cannot be read is given once, by its name and why. A ticket whose merge and
// whose own run were read is judged all the same.
func TestANightSortsTheMergedTicketsByWhatItDoesWithEach(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.merge(1, 10, nil)
	m.merge(2, 20, onBase)
	m.merge(3, 30, failedGate)
	m.merge(4, 40, elsewhere)
	m.merge(5, 50, nil)
	m.merge(6, 60, nil)
	m.merge(7, 70, nil)
	m.merge(8, 80, func(rec *ticket.RunRecord, _ bool) {
		if rec.MergedCommit != "" {
			rec.Status, rec.MergedCommit, rec.MergedHead = ticket.StatusInReview, "", ""
		}
	})
	v := aVerdict()
	v.Ticket = nightTicket(5)
	if err := v.write(m.f.Paths, "proj"); err != nil {
		t.Fatal(err)
	}
	m.f.lookOnBase = func(_ context.Context, _ gate.Repo, c vcs.Collected) (gate.BaseLook, error) {
		switch c.Branch.Ticket {
		case nightTicket(6):
			return gate.BaseLook{Skip: gate.SkipNoTestFile}, nil
		case nightTicket(7):
			return gate.BaseLook{}, errors.New("git: the disk went away")
		}
		return gate.BaseLook{Commands: 2}, nil
	}
	reads := map[string]int{}
	m.f.readRun = func(id string) (*ticket.RunRecord, error) { reads[id]++; return m.f.Records.ReadRun(id) }

	check := func(unread []string, unknown ...int) {
		t.Helper()
		clear(reads)
		night, err := m.f.Night(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var notKnown []string
		for _, n := range unknown {
			notKnown = append(notKnown, nightTicket(n))
		}
		for name, c := range map[string]struct {
			got  []FailToPassTicket
			want []string
		}{
			"judged already":    {night.Judged, []string{nightTicket(2), nightTicket(5)}},
			"given a verdict":   {night.Unrun, []string{nightTicket(6)}},
			"due":               {night.Due, []string{nightTicket(1)}},
			"another machine's": {night.Elsewhere, nil},
			"not known now":     {night.NotKnown, notKnown},
		} {
			if len(unread) == 0 {
				switch name {
				case "given a verdict":
					c.want = []string{nightTicket(3), nightTicket(6)}
				case "another machine's":
					c.want = []string{nightTicket(4)}
				}
			}
			if !slices.Equal(idsOf(c.got), c.want) {
				t.Errorf("%s: %v, want %v", name, idsOf(c.got), c.want)
			}
		}
		var files []string
		for _, u := range night.Unread {
			if files = append(files, u.File); u.Err == nil {
				t.Errorf("%s is given with no reason", u.File)
			}
		}
		if !slices.Equal(files, unread) {
			t.Errorf("not read: %v, want %v", files, unread)
		}
		if most := slices.Max(slices.Collect(maps.Values(reads))); most != 1 || len(reads) < 8 {
			t.Errorf("the run records were read %v, want each once", reads)
		}
		if len(m.specs) != 0 {
			t.Errorf("the night's call ran %d tickets", len(m.specs))
		}
	}
	check(nil, 7)

	// The unread run record may be the one that 8, done, and 3 and 4, with no
	// passed run here, lack.
	m.plant(m.f.Records.RunPath(nightRun(9)), "{")
	m.plant(m.f.Records.TicketPath(nightTicket(10)), "{")
	check([]string{filepath.Join("runs", nightRun(9)+".json"), filepath.Join("tickets", nightTicket(10)+".json")}, 8, 3, 4, 7)
}

// The due tickets come by when the run that names the merge ended, the oldest
// first, whatever order their IDs, their runs' IDs, or their runs' starts are
// in, and by the ticket's ID where two ended at once.
func TestTheDueTicketsComeInTheOrderTheirMergedRunsEnded(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	// The maker ended first. A later run names the merge and ended last.
	m.merge(1, 5, verifiedAt("1"))
	m.ran(nightRun(6), 30, all(failedGate, headAt("1"), func(rec *ticket.RunRecord, _ bool) {
		end := rec.StartedAt.Add(20 * time.Minute)
		rec.Ticket, rec.EndedAt = nightTicket(1), &end
	}))
	// With no end, the start takes its place.
	m.merge(5, 70, func(rec *ticket.RunRecord, _ bool) {
		rec.EndedAt, rec.StartedAt = nil, rec.StartedAt.Add(35*time.Minute)
	})
	m.merge(4, 20, nil)
	m.merge(3, 20, nil)
	m.merge(2, 40, func(rec *ticket.RunRecord, _ bool) { rec.StartedAt = rec.StartedAt.Add(-time.Hour) })
	night, err := m.f.Night(t.Context())
	if want := []string{nightTicket(3), nightTicket(4), nightTicket(5), nightTicket(2), nightTicket(1)}; err != nil || !slices.Equal(idsOf(night.Due), want) {
		t.Errorf("due: %v, %v; want %v", idsOf(night.Due), err, want)
	}
}

// Of two merges whose runs ended in the other order than they began, the one
// that ended first comes first, though it began last and its ID is the greater.
func TestTwoMergesComeInTheOrderTheirRunsEndedAndNotBegan(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	beganAt := func(minute int) func(rec *ticket.RunRecord, own bool) {
		return func(rec *ticket.RunRecord, _ bool) {
			rec.StartedAt = rec.StartedAt.Add(time.Duration(minute) * time.Minute)
		}
	}
	m.merge(1, 50, beganAt(0))
	m.merge(2, 20, beganAt(10))
	night, err := m.f.Night(t.Context())
	if want := []string{nightTicket(2), nightTicket(1)}; err != nil || !slices.Equal(idsOf(night.Due), want) {
		t.Errorf("due: %v, %v; want %v", idsOf(night.Due), err, want)
	}
}

// A ticket the night's call gives as due is checked, though another ticket's
// run record cannot be read then either.
func TestADueTicketIsCheckedWhateverAnotherTicketsRecordIs(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.merge(1, 10, nil)
	m.plant(m.f.Records.RunPath(nightRun(9)), "{")
	night, err := m.f.Night(t.Context())
	if err != nil || len(night.Due) != 1 {
		t.Fatalf("due: %v, %v", idsOf(night.Due), err)
	}
	if got := m.f.Check(t.Context(), night.Due[0].Ticket); got.End != FailToPassMet {
		t.Errorf("the check ended as %q, %v", got.End, got.Err)
	}
}

// A merge whose ticket's file is not there, or names another ticket, is given
// as a file that cannot be read, and never left out in silence.
func TestAMergeWithNoTicketToReadIsGivenByTheTicketsFile(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.ran(mergedRunA, 0, nil)
	night, err := m.f.Night(t.Context())
	want := []FailToPassUnread{{File: filepath.Join("tickets", mergedTicket+".json")}}
	if err != nil || len(night.Due) != 0 || !sameFiles(night.Unread, want) {
		t.Errorf("with no file: %+v, %v", night, err)
	}
	m.merge(1, 10, nil)
	raw, err := os.ReadFile(m.f.Records.TicketPath(nightTicket(1)))
	if err != nil {
		t.Fatal(err)
	}
	m.plant(m.f.Records.TicketPath(mergedTicket), string(raw))
	if night, err := m.f.Night(t.Context()); err != nil || !slices.Equal(idsOf(night.Due), []string{nightTicket(1)}) || !sameFiles(night.Unread, want) {
		t.Errorf("with another ticket's file: %+v, %v", night, err)
	}
}

// A night's call whose context ends gives its cause, and no list that could be
// taken for the whole.
func TestANightsCallEndsWithItsContext(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.merge(1, 10, nil)
	// A read of the run's record, one of the ticket's file, and the look.
	for left := range 4 {
		if night, err := m.f.Night(stopsAfter{context.Background(), &left}); !errors.Is(err, context.Canceled) || !reflect.DeepEqual(night, FailToPassNight{}) {
			t.Errorf("the call gives %v, %v", idsOf(night.Due), err)
		}
	}
	left := 4
	if night, err := m.f.Night(stopsAfter{context.Background(), &left}); err != nil || len(night.Due) != 1 {
		t.Errorf("allowed every read, the call gives %v, %v", idsOf(night.Due), err)
	}
}

func TestEachTicketsLookInANightHasItsOwnTimeLimit(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.merge(1, 10, nil)
	m.merge(2, 20, nil)
	var previous context.Context
	m.f.lookOnBase = func(ctx context.Context, _ gate.Repo, c vcs.Collected) (gate.BaseLook, error) {
		deadline, set := ctx.Deadline()
		if left := time.Until(deadline); !set || left <= 0 || left > lookLimit || ctx.Err() != nil {
			t.Errorf("ticket %s has %v left, deadline set %v", c.Branch.Ticket, left, set)
		}
		if previous != nil && !errors.Is(previous.Err(), context.Canceled) {
			t.Error("the first look's timer still runs")
		}
		previous = ctx
		return m.look, nil
	}
	n, err := m.f.Night(context.WithoutCancel(t.Context()))
	if err != nil || len(n.Due) != 2 || previous == nil || !errors.Is(previous.Err(), context.Canceled) {
		t.Errorf("due %v, %v, last context %v", idsOf(n.Due), err, previous)
	}
}
