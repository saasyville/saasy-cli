package ticket

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The meet of two versions of a ticket, field by field, is the replay of the
// session's version of a ticket onto the daemon's, against the virtual base of
// the merge bases, built a field at a time: the daemon's comments first, then
// the session's after the two versions' common prefix, less any a real base
// holds; a field only one side changed that side's, one both changed alike no
// change, one both changed apart a conflict, a side's change being a value the
// virtual base does not hold, and a field it gives no value changed on both
// sides; the daemon's own fields the daemon's, but for the clear of a move to
// ready; the version and the time moved only when something of the session's
// was applied.
func TestTheReplayMeetsTwoVersionsFieldByField(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)
	now := at.Add(time.Hour)
	said := func(author, text string, minute int) Comment {
		return Comment{Author: author, At: at.Add(time.Duration(minute) * time.Minute), Text: text}
	}
	first, daemons, sessions := said("mayor", "first", 1), said("saasy", "started", 2), said("architect", "a word", 3)
	// record is the base's version changed by fn, as a commit holds it.
	record := func(fn func(*Ticket)) []byte {
		tk := Ticket{ID: "ex-1234567", SchemaVersion: SchemaVersion, Project: "p", To: "b", Type: TypeTask, Status: StatusClaimed, Priority: PriorityNormal, Title: "t", Limits: nil, Version: 3, Author: "mayor", Machine: "host-a", CreatedAt: at, UpdatedAt: at, Comments: []Comment{first}}
		if fn != nil {
			fn(&tk)
		}
		tk.Normalize()
		raw, err := Encode(&tk)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	// ticket is record decoded as a take reads it.
	ticket := func(fn func(*Ticket)) *Ticket {
		out, err := ValidateTicketJSON(record(fn))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	moved := func(x *Ticket) { x.Status, x.Version, x.UpdatedAt = StatusInProgress, 4, at.Add(time.Minute) }
	applied := func(x *Ticket) { x.Version, x.UpdatedAt = 5, now }
	both := func(fns ...func(*Ticket)) func(*Ticket) {
		return func(x *Ticket) {
			for _, fn := range fns {
				fn(x)
			}
		}
	}
	commented := func(cs ...Comment) func(*Ticket) { return func(x *Ticket) { x.Comments = append(x.Comments, cs...) } }
	titled := func(s string) func(*Ticket) { return func(x *Ticket) { x.Title = s } }
	verifying := func(x *Ticket) { x.Status, x.Version, x.UpdatedAt = StatusVerifying, 6, at.Add(2*time.Minute) }
	// standing is a status with the daemon's count and mark; written, the
	// version the daemon's write gives it.
	standing := func(status string, retries int, mark string) func(*Ticket) {
		return func(x *Ticket) { x.Status, x.Retries, x.LastReview = status, retries, mark }
	}
	written := func(x *Ticket) { x.Version = 4 }
	rounded := func(n int) func(*Ticket) { return func(x *Ticket) { x.Rounds = n } }
	// returned is the run that sent the ticket back and the round's runs.
	const runA = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a40"
	returned := func(run string, runs int) func(*Ticket) {
		return func(x *Ticket) { x.ReturnedBy, x.RoundRuns = run, runs }
	}
	requested := func(x *Ticket) {
		x.Type, x.Status, x.Request = TypeNote, StatusOpen, &AccessRequest{Command: "c", Denial: "d", Purpose: "p", Rule: "r"}
	}
	// bumped is a write applied onto a daemon's version at version.
	bumped := func(version int) func(*Ticket) { return func(x *Ticket) { x.Version, x.UpdatedAt = version+1, now } }
	prioritized := func(p int) func(*Ticket) { return func(x *Ticket) { x.Priority = p } }
	// broken makes a base's version no valid ticket.
	broken := func(x *Ticket) { x.Status = "nonsense" }
	cases := []struct {
		name                    string
		noBase, carry, over     bool
		bases                   []func(*Ticket)
		daemon, session, merged func(*Ticket)
		conflicts               string
		// under is the merge base of each base after the first and those
		// before it: the base's version changed by under, or none where
		// underLacks; a base in bases that is nil lacks the ticket. With
		// inner, that merge base is itself two, the base's version changed by
		// each, with their own merge base changed by under.
		under      func(*Ticket)
		underLacks bool
		inner      []func(*Ticket)
	}{
		{name: "a comment on each side", daemon: both(moved, commented(daemons)), session: commented(sessions),
			merged: both(moved, commented(daemons, sessions), applied)},
		{name: "a field only the session changed", daemon: moved, session: both(titled("the session's"), func(x *Ticket) { x.Priority = PriorityHigh }),
			merged: both(moved, titled("the session's"), func(x *Ticket) { x.Priority = PriorityHigh }, applied)},
		{name: "a field only the daemon's side changed", daemon: moved, session: nil, merged: moved},
		{name: "one field both changed to one value", daemon: both(moved, titled("same")), session: titled("same"), merged: both(moved, titled("same"))},
		{name: "one field both changed apart", daemon: both(moved, titled("the daemon's")), session: titled("the session's"),
			merged: both(moved, titled("the session's"), applied), conflicts: "title"},
		{name: "one field both changed apart, the comments carried alone", carry: true, daemon: both(moved, titled("the daemon's")), session: both(titled("the session's"), commented(sessions)),
			merged: both(moved, titled("the daemon's"), commented(sessions), applied), conflicts: "title"},
		{name: "the daemon's own fields", daemon: moved, session: func(x *Ticket) {
			x.Run, x.Retries, x.LastReview, x.Author = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e12", 2, "r9", "architect"
		}, merged: moved},
		// A person's fields are the daemon's version's, as the daemon's own are,
		// whichever side set them.
		{name: "a person's fields set by the session", daemon: moved, session: func(x *Ticket) {
			x.TestsForExistingCode, x.TestAllowance = true, []string{"regression_test.go"}
		}, merged: moved},
		{name: "a person's fields set on the daemon's side, the session's title", daemon: both(moved, func(x *Ticket) {
			x.TestsForExistingCode, x.TestAllowance = true, []string{"regression_test.go"}
		}), session: both(titled("the session's"), func(x *Ticket) { x.TestAllowance = []string{"other_test.go"} }),
			merged: both(moved, func(x *Ticket) { x.TestsForExistingCode, x.TestAllowance = true, []string{"regression_test.go"} }, titled("the session's"), applied)},
		{name: "a field the record leaves out, set and taken away", daemon: moved, session: func(x *Ticket) { x.Model, x.Effort = "opus", "" },
			merged: both(moved, func(x *Ticket) { x.Model, x.Effort = "opus", "" }, applied)},
		{name: "the comments' base is the two versions' common prefix, not the base's", daemon: both(moved, commented(daemons)), session: commented(daemons, sessions),
			merged: both(moved, commented(daemons, sessions), applied)},
		{name: "no base: every field the two hold apart is a conflict", noBase: true, daemon: both(moved, titled("the daemon's")), session: both(titled("the session's"), func(x *Ticket) { x.Version = 4 }),
			merged: both(moved, func(x *Ticket) { x.Status = StatusClaimed }, titled("the session's"), applied), conflicts: "status,title"},
		{name: "an access request is the daemon's own", bases: []func(*Ticket){requested}, daemon: both(requested, func(x *Ticket) { x.Status, x.Version = StatusAcked, 4 }),
			session: both(requested, func(x *Ticket) { x.Request = &AccessRequest{Command: "c", Denial: "d", Purpose: "p", Rule: "another"} }),
			merged:  both(requested, func(x *Ticket) { x.Status, x.Version = StatusAcked, 4 })},
		// The criss-cross: bases S1, the session's comment, and H, the
		// daemon's move, with their merge base; the session's tip holds both,
		// the daemon has moved on.
		{name: "two bases: a value one base holds is no change", bases: []func(*Ticket){commented(sessions), moved},
			daemon: both(verifying, commented(sessions)), session: both(moved, commented(sessions)), merged: both(verifying, commented(sessions))},
		{name: "a comment the bases hold and the daemon's version dropped is not carried back", bases: []func(*Ticket){commented(daemons), both(moved, commented(daemons))},
			daemon: verifying, session: both(moved, commented(daemons)), merged: verifying},
		// Two bases: S1 the session's title, H1 the run's move, from B.
		{name: "two bases: the session's write back to the value one base holds is the session's", under: titled("a"), bases: []func(*Ticket){titled("b"), both(titled("a"), verifying)},
			daemon: both(titled("b"), verifying), session: both(titled("a"), verifying), merged: both(verifying, titled("a"), bumped(6))},
		{name: "two bases: a daemon's write back to the value one base holds is a conflict with the session's", under: titled("a"), bases: []func(*Ticket){titled("b"), both(titled("a"), verifying)},
			daemon: both(titled("a"), verifying), session: both(titled("c"), verifying), merged: both(verifying, titled("c"), bumped(6)), conflicts: "title"},
		{name: "two bases apart from each other and from theirs: the field has no base", under: titled("a"), bases: []func(*Ticket){titled("x"), titled("y")},
			daemon: both(moved, titled("y")), session: titled("a"), merged: both(moved, titled("a"), applied), conflicts: "title"},
		{name: "two bases apart from each other and from theirs: two sides alike are no change", under: titled("a"), bases: []func(*Ticket){titled("x"), titled("y")},
			daemon: both(moved, titled("y")), session: titled("y"), merged: both(moved, titled("y"))},
		{name: "three bases, each changing one field alone: every change in the virtual base", bases: []func(*Ticket){titled("one"), prioritized(PriorityHigh), moved},
			daemon: both(titled("one"), prioritized(PriorityLow), verifying), session: both(prioritized(PriorityHigh), moved),
			merged: both(verifying, prioritized(PriorityLow), bumped(6))},
		{name: "a ticket one base lacks and their merge base lacks too is the other's", underLacks: true, bases: []func(*Ticket){nil, titled("b")},
			daemon: both(moved, titled("b")), session: nil, merged: both(moved, applied)},
		{name: "a ticket one base lacks that their merge base holds has no base", bases: []func(*Ticket){nil, titled("b")},
			daemon: both(moved, titled("b")), session: nil, merged: both(moved, func(x *Ticket) { x.Status = StatusClaimed }, applied), conflicts: "status,title"},
		// The fold below its top pair.
		{name: "a base holding no valid ticket, the other a valid one, their merge base none: no base", underLacks: true, bases: []func(*Ticket){broken, titled("b")},
			daemon: both(moved, titled("b")), session: titled("s"), merged: both(moved, func(x *Ticket) { x.Status = StatusClaimed }, titled("s"), applied), conflicts: "status,title"},
		{name: "the fold under a base is the meet of its two, not the first read alone", inner: []func(*Ticket){titled("a"), titled("c")}, under: titled("a"), bases: []func(*Ticket){titled("c"), titled("b")},
			daemon: titled("b"), session: titled("s"), merged: both(titled("s"), bumped(3))},
		{name: "the fold past its bound: every field held apart a conflict", over: true, daemon: both(moved, titled("the daemon's")), session: both(titled("the session's"), func(x *Ticket) { x.Version = 4 }),
			merged: both(moved, func(x *Ticket) { x.Status = StatusClaimed }, titled("the session's"), applied), conflicts: "status,title"},
		// The mark is the pull request's, and a session's clear of it with a
		// move to ready is not carried.
		{name: "a move to ready keeps the daemon's mark", bases: []func(*Ticket){standing(StatusChangesRequested, 0, "r1")},
			daemon: both(standing(StatusChangesRequested, 0, "r2"), written), session: standing(StatusReady, 0, ""), merged: both(standing(StatusReady, 0, "r2"), applied)},
		{name: "a move to ready clears the daemon's count", bases: []func(*Ticket){standing(StatusFailed, 1, "")},
			daemon: both(standing(StatusFailed, 2, ""), written), session: standing(StatusReady, 0, ""), merged: both(standing(StatusReady, 0, ""), applied)},
		{name: "a move to ready keeps the daemon's rounds and its mark", bases: []func(*Ticket){both(standing(StatusBlocked, 0, "r1"), rounded(1))},
			daemon: both(standing(StatusBlocked, 0, "r1"), rounded(2), written), session: standing(StatusReady, 0, "r1"), merged: both(standing(StatusReady, 0, "r1"), rounded(2), applied)},
		{name: "a move to ready clears in a conflict's full version too, the rounds kept", bases: []func(*Ticket){standing(StatusChangesRequested, 1, "r1")},
			daemon: both(standing(StatusChangesRequested, 1, "r2"), rounded(1), titled("the daemon's"), written), session: both(standing(StatusReady, 0, ""), titled("the session's")),
			merged: both(standing(StatusReady, 0, "r2"), rounded(1), titled("the session's"), applied), conflicts: "title"},
		{name: "a base already ready and cleared: the daemon's values kept", bases: []func(*Ticket){standing(StatusReady, 0, "")},
			daemon: both(standing(StatusReady, 1, "r2"), written), session: both(standing(StatusReady, 0, ""), titled("the session's")),
			merged: both(standing(StatusReady, 1, "r2"), titled("the session's"), applied)},
		// Who moved the ticket is told by the run that sent it back, whatever
		// the counts: a person's ready that keeps a count raised is a
		// person's, and the machine's return with both at 0 the machine's.
		{name: "a person's ready with a count kept clears the run that sent it back and the round's runs", bases: []func(*Ticket){both(standing(StatusFailed, 0, ""), rounded(1), returned("", 1))},
			daemon: both(standing(StatusReady, 0, ""), rounded(1), returned(runA, 1), written), session: both(standing(StatusReady, 0, ""), rounded(1)),
			merged: both(standing(StatusReady, 0, ""), rounded(1), applied)},
		{name: "the machine's return with both counts at 0 keeps the run that sent it back", bases: []func(*Ticket){both(standing(StatusFailed, 0, ""), returned("", 1))},
			daemon: both(standing(StatusReady, 0, ""), returned(runA, 1), written), session: both(standing(StatusReady, 0, ""), returned(runA, 1), titled("the session's")),
			merged: both(standing(StatusReady, 0, ""), returned(runA, 1), titled("the session's"), applied)},
		// Wherever the session's move of the status stands in the merge, the
		// run that sent the ticket back is cleared, whatever status it moves to
		// and whether or not the daemon's side wrote since; a write of the
		// session's that moves no status leaves it.
		{name: "a close of the machine's return, the daemon's side unmoved, clears the run that sent it back", bases: []func(*Ticket){both(standing(StatusReady, 1, ""), returned(runA, 2))},
			daemon: both(standing(StatusReady, 1, ""), returned(runA, 2)), session: both(standing(StatusDone, 1, ""), returned("", 2)),
			merged: both(standing(StatusDone, 1, ""), returned("", 2), bumped(3))},
		{name: "a park of the machine's return, the daemon's side moved since, clears the run that sent it back", bases: []func(*Ticket){both(standing(StatusReady, 1, ""), returned(runA, 2))},
			daemon: both(standing(StatusReady, 1, ""), returned(runA, 2), commented(daemons), written), session: both(standing(StatusBacklog, 1, ""), returned("", 2)),
			merged: both(standing(StatusBacklog, 1, ""), returned("", 2), commented(daemons), applied)},
		{name: "a move to in_review of a round sent back, the daemon's side moved since, clears the run that sent it back", bases: []func(*Ticket){both(standing(StatusChangesRequested, 0, "r1"), returned(runA, 2))},
			daemon: both(standing(StatusChangesRequested, 0, "r1"), returned(runA, 2), titled("the daemon's"), written), session: both(standing(StatusInReview, 0, "r1"), returned("", 2)),
			merged: both(standing(StatusInReview, 0, "r1"), returned("", 2), titled("the daemon's"), applied)},
		{name: "a session's comment on the machine's return keeps the run that sent it back", bases: []func(*Ticket){both(standing(StatusReady, 1, ""), returned(runA, 2))},
			daemon: both(standing(StatusReady, 1, ""), returned(runA, 2), written), session: both(standing(StatusReady, 1, ""), returned(runA, 2), commented(sessions)),
			merged: both(standing(StatusReady, 1, ""), returned(runA, 2), commented(sessions), applied)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			high := func(x *Ticket) { x.Effort = "high" }
			bases := &vcs.Bases{Versions: [][]byte{record(high)}, Over: c.over}
			if c.bases != nil {
				bases = &vcs.Bases{Under: []*vcs.Bases{nil}}
				for k, fn := range c.bases {
					var raw []byte
					if fn != nil {
						raw = record(both(high, fn))
					}
					bases.Versions = append(bases.Versions, raw)
					if k > 0 {
						under := &vcs.Bases{Versions: [][]byte{record(both(high, orNothing(c.under)))}}
						if c.underLacks {
							under = &vcs.Bases{Versions: [][]byte{nil}}
						}
						if c.inner != nil {
							under = &vcs.Bases{Under: []*vcs.Bases{nil, under}}
							for _, fn := range c.inner {
								under.Versions = append(under.Versions, record(both(high, fn)))
							}
						}
						bases.Under = append(bases.Under, under)
					}
				}
			}
			daemon := ticket(both(high, orNothing(c.daemon)))
			session := ticket(both(high, orNothing(c.session)))
			if c.noBase {
				bases = nil
			}
			got, conflicts, err := replay(bases, daemon, session, now, !c.carry)
			if err != nil {
				t.Fatal(err)
			}
			want := ticket(both(high, c.merged))
			if g, w := mustJSON(t, got), mustJSON(t, want); g != w {
				t.Errorf("the merge:\n%s\nwant:\n%s", g, w)
			}
			if strings.Join(conflicts, ",") != c.conflicts {
				t.Errorf("conflicts %v, want %q", conflicts, c.conflicts)
			}
		})
	}
}

// A look-alike name: an author is judged with Unicode's other
// default-ignorable code points and the variation selectors taken out, as
// well as case, spaces, and format characters: each look-alike files no
// ticket and writes no new comment as saasy or a Builder. The control: a
// person's name with the same marks in it is a person's.
func TestALookAlikeAuthorIsJudgedAsTheNameItLooksLike(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)
	was := &Ticket{ID: "ex-1234567", SchemaVersion: SchemaVersion, Project: "p", To: "b", Type: TypeTask, Status: StatusReady, Priority: PriorityNormal, Title: "t", Version: 1, Author: "mayor", Machine: "host-a", CreatedAt: at, UpdatedAt: at, Comments: []Comment{{Author: "mayor", At: at, Text: "first"}}}
	as := func(author string) (filed, said *Ticket) {
		f, s := *was, *was
		f.Author = author
		s.Comments = append([]Comment{was.Comments[0]}, Comment{Author: author, At: at, Text: "done"})
		return &f, &s
	}
	for _, author := range []string{"saa͏sy", "saasy️", "saaㅤsy", "builder⁠:x"} {
		filed, said := as(author)
		if why := sessionsWords(nil, filed); !strings.Contains(why, "which files the ticket as") {
			t.Errorf("a new ticket filed as %q: %q", author, why)
		}
		if why := sessionsWords(was, said); !strings.Contains(why, "which holds a new comment by") {
			t.Errorf("a new comment by %q: %q", author, why)
		}
	}
	for _, author := range []string{"may͏a", "architect️"} {
		filed, said := as(author)
		if why := sessionsWords(nil, filed) + sessionsWords(was, said); why != "" {
			t.Errorf("the control, a person's name %q: %q", author, why)
		}
	}
}

// The take holds rounds as the daemon's own with no exception, a clear of them
// with a move to ready refused, its refusal saying what that move clears;
// takes a move to ready that clears retries, the run that sent the ticket
// back, and the round's runs; and holds the mark with no exception, a clear of
// it with a move to ready refused.
func TestTheTakeClearsTheCountsWithReadyAndHoldsTheRoundAndTheMark(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)
	was := &Ticket{ID: "ex-1234567", SchemaVersion: SchemaVersion, Project: "p", To: "b", Type: TypeTask, Status: StatusBlocked, Priority: PriorityNormal, Title: "t",
		Retries: 1, Rounds: 2, LastReview: "r1", Version: 3, Author: "mayor", Machine: "host-a", CreatedAt: at, UpdatedAt: at, Comments: []Comment{}}
	as := func(fn func(*Ticket)) *Ticket {
		now := *was
		fn(&now)
		return &now
	}
	// The machine's return to ready, its counts raised, and one with both at 0.
	returnedBy := as(func(x *Ticket) {
		x.Status, x.ReturnedBy, x.RoundRuns = StatusReady, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a40", 2
	})
	machines := as(func(x *Ticket) {
		x.Status, x.Retries, x.Rounds, x.ReturnedBy, x.RoundRuns = StatusReady, 0, 0, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a40", 1
	})
	// A round sent back to changes_requested.
	sentBack := as(func(x *Ticket) {
		x.Status, x.ReturnedBy, x.RoundRuns = StatusChangesRequested, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a40", 2
	})
	for _, c := range []struct {
		name, want string
		was        *Ticket
		now        *Ticket
	}{
		{"ready with the retries cleared and the round and the mark kept", "", was, as(func(x *Ticket) { x.Status, x.Retries = StatusReady, 0 })},
		{"ready with the rounds cleared too", "which takes the ticket's rounds 2 away, and a ticket's rounds are its round, 1 from its first run's claim and raised by the daemon's poll alone at each request for changes, never lowered: a person's move to ready, which clears its retries, returned_by, and round_runs, leaves them", was, as(func(x *Ticket) { x.Status, x.Retries, x.Rounds = StatusReady, 0, 0 })},
		{"ready with the mark cleared too", "which takes the ticket's last_review r1 away", was, as(func(x *Ticket) { x.Status, x.Retries, x.LastReview = StatusReady, 0, "" })},
		{"the rounds raised", "which changes the ticket's rounds from 2 to 3", was, as(func(x *Ticket) { x.Rounds = 3 })},
		{"the rounds cleared with no move to ready", "which takes the ticket's rounds 2 away", was, as(func(x *Ticket) { x.Rounds = 0 })},
		{"rounds set on a new ticket", "which sets the ticket's rounds to 1", nil, as(func(x *Ticket) { x.Status, x.Retries, x.Rounds, x.LastReview = StatusReady, 0, 1, "" })},
		// The run that sent the ticket back and the round's runs are held as
		// the counts are, their clear with a move to ready excepted, which is
		// told by that run cleared and not by the counts.
		{"a person's ready keeping the rounds clears the run and the round's runs", "", returnedBy, as(func(x *Ticket) { x.Status, x.Retries, x.ReturnedBy, x.RoundRuns = StatusReady, 0, "", 0 })},
		{"the round's runs cleared on the machine's return at both counts 0", "which takes the ticket's round_runs 1 away", machines, func() *Ticket { x := *machines; x.RoundRuns = 0; return &x }()},
		{"the run that sent it back set by the session", "which sets the ticket's returned_by to", was, as(func(x *Ticket) { x.Status, x.ReturnedBy = StatusReady, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a41" })},
		{"the round's runs raised", "which changes the ticket's round_runs from 2 to 3", returnedBy, func() *Ticket { x := *returnedBy; x.RoundRuns = 3; return &x }()},
		// Any move of the status clears the run that sent the ticket back, as
		// every person's move does, and the counts and the round's runs are left.
		{"a close of the machine's return clears the run that sent it back", "", returnedBy, as(func(x *Ticket) { x.Status, x.RoundRuns = StatusDone, 2 })},
		{"a park of the machine's return clears the run that sent it back", "", returnedBy, as(func(x *Ticket) { x.Status, x.RoundRuns = StatusBacklog, 2 })},
		{"a move of the machine's return to in_review clears the run that sent it back", "", returnedBy, as(func(x *Ticket) { x.Status, x.RoundRuns = StatusInReview, 2 })},
		{"the run that sent it back cleared with no move of the status", "which takes the ticket's returned_by 0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a40 away", sentBack, func() *Ticket { x := *sentBack; x.ReturnedBy = ""; return &x }()},
		{"the round's runs cleared with a close", "which takes the ticket's round_runs 2 away", returnedBy, as(func(x *Ticket) { x.Status = StatusDone })},
		{"the run that sent it back changed with a close", "which changes the ticket's returned_by from", returnedBy, func() *Ticket {
			x := *returnedBy
			x.Status, x.ReturnedBy = StatusDone, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7a41"
			return &x
		}()},
	} {
		if why := sessionsWords(c.was, c.now); (c.want == "") != (why == "") || !strings.Contains(why, c.want) {
			t.Errorf("%s: %q, want %q", c.name, why, c.want)
		}
	}
}

// In the Architect's records, which a session writes, the take holds a
// person's two fields to main's version, empty on a ticket main lacks, and
// names the first the change sets, changes, or takes away, with the session's
// command that puts it back as main has it; a change that leaves them as main
// has them says nothing.
func TestTheTakeHoldsAPersonsFieldsToMain(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 19, 9, 0, 0, 0, time.UTC)
	plain := &Ticket{ID: "ex-1234567", SchemaVersion: SchemaVersion, Project: "p", To: "b", Type: TypeTask, Status: StatusReady, Priority: PriorityNormal, Title: "t",
		Acceptance: []string{}, TestAllowance: []string{}, Version: 3, Author: "mayor", Machine: "host-a", CreatedAt: at, UpdatedAt: at, Comments: []Comment{}}
	set := func(fn func(*Ticket)) *Ticket {
		x := *plain
		fn(&x)
		return &x
	}
	persons := set(func(x *Ticket) {
		x.TestsForExistingCode, x.TestAllowance = true, []string{"old_test.go", "the old's test.go"}
	})
	for _, c := range []struct {
		name, field, why, putBack string
		was, now                  *Ticket
	}{
		{"tests_for_existing_code set", "tests_for_existing_code", "which sets the ticket's tests_for_existing_code to true",
			"saasy ticket update ex-1234567 --no-tests-for-existing-code", plain, set(func(x *Ticket) { x.TestsForExistingCode = true })},
		{"tests_for_existing_code taken away", "tests_for_existing_code", "which takes the ticket's tests_for_existing_code true away",
			"saasy ticket update ex-1234567 --tests-for-existing-code", persons, set(func(x *Ticket) { x.TestAllowance = persons.TestAllowance })},
		{"test_allowance set", "test_allowance", `which sets the ticket's test_allowance to ["new_test.go"], and test_allowance says which protected tests a run may change`,
			"saasy ticket update ex-1234567 --clear-test-allowance", plain, set(func(x *Ticket) { x.TestAllowance = []string{"new_test.go"} })},
		{"test_allowance changed", "test_allowance", `which changes the ticket's test_allowance from ["old_test.go","the old's test.go"] to ["old_test.go"]`,
			`saasy ticket update ex-1234567 --clear-test-allowance --test-allowance old_test.go --test-allowance 'the old'\''s test.go'`, persons, set(func(x *Ticket) { x.TestsForExistingCode, x.TestAllowance = true, []string{"old_test.go"} })},
		{"test_allowance taken away", "test_allowance", "which takes the ticket's test_allowance",
			`saasy ticket update ex-1234567 --clear-test-allowance --test-allowance old_test.go --test-allowance 'the old'\''s test.go'`, persons, set(func(x *Ticket) { x.TestsForExistingCode = true })},
		{"both set on a ticket main lacks: the first named", "tests_for_existing_code", "which sets the ticket's tests_for_existing_code to true",
			"saasy ticket update ex-1234567 --no-tests-for-existing-code", nil, persons},
		{"test_allowance set on a ticket main lacks", "test_allowance", "which sets the ticket's test_allowance to",
			"saasy ticket update ex-1234567 --clear-test-allowance", nil, set(func(x *Ticket) { x.TestAllowance = []string{"new_test.go"} })},
		{"left as main has them, a field of the session's changed", "", "", "", persons, set(func(x *Ticket) {
			x.Title, x.TestsForExistingCode, x.TestAllowance = "the session's", true, []string{"old_test.go", "the old's test.go"}
		})},
		{"a new ticket with neither", "", "", "", nil, plain},
		{"a new ticket's allowance no list", "", "", "", nil, set(func(x *Ticket) { x.TestAllowance = nil })},
	} {
		field, why := personsWords(c.was, c.now)
		if field != c.field || !strings.Contains(why, c.why) || (c.why == "") != (why == "") {
			t.Errorf("%s: %q, %q; want %q holding %q", c.name, field, why, c.field, c.why)
		}
		if c.field != "" && !strings.HasSuffix(why, "never from the Architect's clone") {
			t.Errorf("%s: %q does not say whose the field is", c.name, why)
		}
		if c.field == "" {
			continue
		}
		if c.field == "tests_for_existing_code" && c.now.TestsForExistingCode {
			saysWhatExistingMeans(t, why)
		}
		if got := putBack(c.now.ID, field, c.was); got != c.putBack {
			t.Errorf("%s: the way out %q, want %q", c.name, got, c.putBack)
		}
		// The daemon's side's own fields are held first, by sessionsWords,
		// which says nothing of a person's.
		if why := sessionsWords(c.was, c.now); why != "" {
			t.Errorf("%s: sessionsWords says %q", c.name, why)
		}
	}
}

// saysWhatExistingMeans checks each fact a refusal says of
// tests_for_existing_code where a change sets it: what the field means, that
// nothing before the merge goes by it, and whose word it is.
func saysWhatExistingMeans(t *testing.T, refusal string) {
	t.Helper()
	for _, fact := range []string{"tests are for code that exists", "nothing before the merge goes by", "a person's word"} {
		if !strings.Contains(refusal, fact) {
			t.Errorf("the refusal does not say %q: %s", fact, refusal)
		}
	}
}

// shellRead splits line into its words as bash and zsh read a line of plain
// words, single quotes, and backslashes, and reports false where either would
// read something in it: an unquoted character but a letter, a digit, or one
// of _./@:+,=-, a word that starts with an unquoted `=` (zsh's EQUALS), or a
// quote left open.
func shellRead(line string) ([]string, bool) {
	var words []string
	var w strings.Builder
	rs := []rune(line)
	inWord, quoted := false, false
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quoted && r == '\'':
			quoted = false
		case quoted:
			w.WriteRune(r)
		case r == '\'':
			quoted, inWord = true, true
		case r == '\\' && i+1 < len(rs):
			i++
			w.WriteRune(rs[i])
			inWord = true
		case r == ' ':
			if inWord {
				words, inWord = append(words, w.String()), false
				w.Reset()
			}
		case r == '=' && !inWord:
			return nil, false
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_./@:+,=-", r)):
			w.WriteRune(r)
			inWord = true
		default:
			return nil, false
		}
	}
	if inWord {
		words = append(words, w.String())
	}
	return words, !quoted
}

// The take's way out: the put-back prints each of main's paths as main holds
// it, read back unchanged by bash and zsh, or no put-back where a path cannot
// be printed so. A path holding a tab, one of 201 runes, one starting with
// `=`, and one with a quote: each put-back is absent or, read back as a shell
// reads it, sets main's list exactly; only the tab's is absent, and its
// refusal's way out names no command.
func TestThePutBackIsPrintedExactlyOrNotAtAll(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, path string
		absent     bool
	}{
		{"a tab", "a\tb_test.go", true},
		{"201 runes", strings.Repeat("x", 198) + ".go", false},
		{"a first =", "=cmd_test.go", false},
		{"a quote", "it's_test.go", false},
	} {
		was := &Ticket{TestAllowance: []string{"kept_test.go", c.path}}
		got := putBack("ex-1234567", "test_allowance", was)
		if (got == "") != c.absent {
			t.Errorf("%s: the put-back %q", c.name, got)
		}
		if got == "" {
			if out := (&TakeRefusedError{Person: "test_allowance"}).WayOut(); strings.Contains(out, "--") || !strings.Contains(out, "none is printed") {
				t.Errorf("%s: the way out with no put-back: %q", c.name, out)
			}
			continue
		}
		words, ok := shellRead(got)
		var list []string
		for i := 0; i+1 < len(words); i++ {
			if words[i] == "--test-allowance" {
				list = append(list, words[i+1])
			}
		}
		if !ok || !slices.Equal(words[:4], []string{"saasy", "ticket", "update", "ex-1234567"}) || !slices.Contains(words, "--clear-test-allowance") || !slices.Equal(list, was.TestAllowance) {
			t.Errorf("%s: %q reads back as %q (%v), the list %q", c.name, got, words, ok, list)
		}
	}
}

func orNothing(fn func(*Ticket)) func(*Ticket) {
	if fn == nil {
		return func(*Ticket) {}
	}
	return fn
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// In a record's JSON, a key repeated within one object, at any depth, is
// refused before anything is decoded, naming the key. The control: Go's
// decoder lays the second comments over the first, and the run of the first,
// which the schema's reader never saw, stays on the comment.
func TestARepeatedKeyIsRefused(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)
	tk := Ticket{ID: "ex-1234567", SchemaVersion: SchemaVersion, Project: "p", To: "b", Type: TypeTask, Status: StatusReady, Priority: PriorityNormal, Title: "t", Version: 1, Author: "mayor", Machine: "host-a", CreatedAt: at, UpdatedAt: at, Comments: []Comment{{Author: "mayor", At: at, Text: "a word"}}}
	tk.Normalize()
	raw, err := Encode(&tk)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateTicketJSON(raw); err != nil {
		t.Fatalf("the record before the forgery: %v", err)
	}
	const run = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e11"
	forged := strings.Replace(string(raw), `"comments": [`, `"comments": [{"author": "mayor", "at": "2026-10-14T09:00:00Z", "text": "a word", "run": "`+run+`"}], "comments": [`, 1)
	var decoded Ticket
	if err := json.Unmarshal([]byte(forged), &decoded); err != nil || len(decoded.Comments) != 1 || decoded.Comments[0].Run != run {
		t.Fatalf("the control: Go's decoder gave %+v, %v; the row proves less than it says", decoded.Comments, err)
	}
	if _, err := ValidateTicketJSON([]byte(forged)); err == nil || !strings.Contains(err.Error(), `the key "comments" is repeated`) {
		t.Errorf("two comments keys: %v", err)
	}
	nested := strings.Replace(string(raw), `"text": "a word"`, `"text": "a word", "t\`+`u0065xt": "another"`, 1)
	if _, err := ValidateTicketJSON([]byte(nested)); err == nil || !strings.Contains(err.Error(), `the key "text" is repeated`) {
		t.Errorf("a comment's text twice, the second escaped: %v", err)
	}
	record := `{"run_id": "` + run + `", "run_id": "` + run + `", "schema_version": 1, "project": "p", "ticket": "ex-1234567", "builder": "b", "vendor": "claudecode", "started_at": "2026-10-14T09:00:00Z", "gate": [], "cost_usd": 0, "turns": 0, "machine": "host-a"}`
	if _, err := ValidateRunJSON([]byte(record)); err == nil || !strings.Contains(err.Error(), `the key "run_id" is repeated`) {
		t.Errorf("a run record's run_id twice: %v", err)
	}
	if _, err := ValidateRunJSON([]byte(strings.Replace(record, `"run_id": "`+run+`", `, "", 1))); err != nil {
		t.Errorf("the control: the run record with its key once: %v", err)
	}
}
