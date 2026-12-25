package daemon

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The tests of a ticket addressed to another Builder of its repository: its
// branch keeps the name of the Builder that opened it, its records name each
// Builder that built it, and the daemon goes on with its one pull request.

// shared registers c beside b on the poll's repository, and ops on another
// one, each with the reviewers its entry of who names.
func (w *pollWorld) shared(who map[string][]string) {
	w.svc.Builders = []string{"b", "c", "ops"}
	w.charter.Builders = config.Builders{
		"b":   {Remote: pollRemote, Reviewers: who["b"]},
		"c":   {Remote: pollRemote, Reviewers: who["c"]},
		"ops": {Remote: "git@github.com:o/ops.git", Reviewers: who["ops"]},
	}
}

// address addresses ticket id to builder, as `saasy ticket update --to` does.
func (w *pollWorld) address(id, builder string) {
	w.t.Helper()
	if _, err := w.svc.Update(w.t.Context(), id, "", func(x *ticket.Ticket) error { x.To = builder; return nil }); err != nil {
		w.t.Fatal(err)
	}
}

// handedOver is a ticket whose pull request b opened and c built the next
// round of: b's run pollRunA opened pollPR from b's branch, the ticket was
// addressed to c at changes_requested, and c's run pollRunB pushed to the
// same branch and left the ticket at in_review. The ticket is c's.
func (w *pollWorld) handedOver(title string) *ticket.Ticket {
	w.t.Helper()
	tk := w.inReview(title, pollRunA, pollPR)
	if _, err := w.svc.SetStatus(w.t.Context(), tk.ID, ticket.StatusChangesRequested); err != nil {
		w.t.Fatal(err)
	}
	w.address(tk.ID, "c")
	first, err := w.svc.Store.ReadRun(pollRunA)
	if err != nil {
		w.t.Fatal(err)
	}
	rec := &ticket.RunRecord{RunID: pollRunB, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: time.Now().Add(time.Hour),
		BuilderPart: ticket.BuilderPart{Builder: "c", Gate: []ticket.GateResult{}, Branch: first.Branch, VerifiedCommit: headSHA, PRURL: pollPR}}
	if _, err := w.svc.As(config.ActorSaasy, pollRunB).Transition(w.t.Context(), tk.ID, []string{ticket.StatusChangesRequested}, ticket.StatusInReview, "Run "+pollRunB+" pushed its round.", rec); err != nil {
		w.t.Fatal(err)
	}
	keepRecord(w.t, w.p, rec)
	return w.ticket(tk.ID)
}

// A merge and a close of a pull request that two Builders of the repository
// built move its ticket as one Builder's do, whichever of the two the ticket
// is addressed to when the host answers: to done with the merge commit in the
// latest run's record, or to failed at the stage review. The first Builder's
// record is written by neither.
func TestAPullRequestTwoBuildersBuiltMovesItsTicketAsOneBuildersDoes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		merged bool
		status string
	}{{"merged", true, ticket.StatusDone}, {"closed", false, ticket.StatusFailed}} {
		for _, to := range []string{"b", "c"} {
			t.Run(c.name+", the ticket addressed to "+to, func(t *testing.T) {
				t.Parallel()
				w := newPollWorld(t)
				w.shared(nil)
				tk := w.handedOver("built by two")
				if to != "c" {
					w.address(tk.ID, to)
				}
				w.gh.set(pulls7, pullJSON(7, "closed", c.merged, `,"merged_at":"2026-10-12T10:00:00Z","merged_by":{"login":"mayor"}`))
				w.gh.set("/repos/o/api/issues/7", `{"number":7,"closed_by":{"login":"mayor"}}`)
				first, err := w.svc.Store.ReadRun(pollRunA)
				if err != nil {
					t.Fatal(err)
				}
				w.s.poll(t.Context())
				got, last := w.ticket(tk.ID), mustRead(t, w.svc, pollRunB)
				if got.Status != c.status || got.To != to || last.Status != c.status || last.Builder != "c" {
					t.Fatalf("the ticket is at %s for %s, its latest record at %s of %s\n%s", got.Status, got.To, last.Status, last.Builder, w.logged.String())
				}
				if c.merged && last.MergedCommit != mergeSHA || !c.merged && (last.Failure == nil || last.Failure.Stage != "review") {
					t.Errorf("the latest record after it: %+v", last)
				}
				if now := mustRead(t, w.svc, pollRunA); now.Status != first.Status || now.MergedCommit != "" || now.Failure != nil {
					t.Errorf("the first Builder's record was written: %+v", now)
				}
			})
		}
	}
}

// mustRead is run runID's record in the records' run files.
func mustRead(t *testing.T, svc *ticket.Service, runID string) *ticket.RunRecord {
	t.Helper()
	rec, err := svc.Store.ReadRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// A ticket addressed to another Builder of its repository before the
// Architect's request for changes on it is posted, or once it is posted and
// before its review is read, has the request posted once and its review read:
// the ticket goes to changes_requested in round 2, still the new Builder's,
// whose turn the round then takes, and no later ask posts it again.
func TestARequestOnATicketAddressedElsewhereIsPostedOnceAndStartsItsRound(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name          string
		before, after bool
	}{
		{name: "before the request is posted", before: true},
		{name: "after the request is posted", after: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newPostWorld(t)
			w.shared(nil)
			id := w.file("Rename it.")
			if c.before {
				w.address(w.id, "c")
			}
			w.s.poll(t.Context())
			if len(w.app.sent) != 1 || w.app.sent[0].commit != headSHA {
				t.Fatalf("sent %+v\n%s", w.app.sent, w.logged.String())
			}
			if c.after {
				w.address(w.id, "c")
			}
			w.gh.set(reviews7, "["+appReview(9001, appBot.ID, ticket.RequestBody(id, "Rename it."))+"]")
			w.later(pollEvery)
			got := w.ticket(w.id)
			if got.Status != ticket.StatusChangesRequested || got.Round() != 2 || got.To != "c" || got.LastReview != "9001" {
				t.Fatalf("status %s at round %d for %s, mark %q\n%s", got.Status, got.Round(), got.To, got.LastReview, w.logged.String())
			}
			tasks, _, err := w.s.candidates()
			if err != nil {
				t.Fatal(err)
			}
			if next := turns(tasks, func(*ticket.Ticket) bool { return false }); len(next) != 1 || next[0].ID != w.id || next[0].To != "c" {
				t.Errorf("the turns: %+v; want the round, for c", next)
			}
			w.later(pollEvery)
			w.later(pollEvery)
			if len(w.app.sent) != 1 || strings.Contains(w.logged.String(), notActedOn) {
				t.Errorf("sent %d over the asks after it\n%s", len(w.app.sent), w.logged.String())
			}
		})
	}
}

// A review of a pull request that another Builder of the repository opened is
// judged by the reviewers of the Builder its ticket is addressed to: a request
// for changes of the first Builder's reviewer alone starts no round, and one
// of the new Builder's does.
func TestAReviewIsJudgedByTheReviewersOfTheBuilderAddressed(t *testing.T) {
	t.Parallel()
	for reviewer, moves := range map[string]bool{"b-person": false, "c-person": true} {
		t.Run(reviewer, func(t *testing.T) {
			t.Parallel()
			w := newPollWorld(t)
			w.shared(map[string][]string{"b": {"b-person"}, "c": {"c-person"}})
			tk := w.inReview("reviewed after it is readdressed", pollRunA, pollPR)
			w.address(tk.ID, "c")
			w.gh.set(pulls7, pullJSON(7, "open", false, ""))
			w.gh.set(reviews7, "["+reviewJSON(101, reviewer, "CHANGES_REQUESTED", "09:10")+"]")
			w.gh.set(permissionPath(reviewer), `{"permission":"write"}`)
			w.s.poll(t.Context())
			got := w.ticket(tk.ID)
			if moved := got.Status == ticket.StatusChangesRequested; moved != moves || got.LastReview != "101" {
				t.Errorf("status %s, mark %q; want moved %v\n%s", got.Status, got.LastReview, moves, w.logged.String())
			}
		})
	}
}

// A record edited to name another Builder, branch, or pull request moves no
// ticket that two Builders of a repository share, though the host answers a
// merge whose head is what the record names: a Builder of another repository
// is not asked of the host at all, and a branch of such a Builder, of another
// ticket, or of a shadow, and another ticket's pull request, are left as they
// stand.
func TestAnEditedRecordMovesNoTicketTwoBuildersShare(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		// edit changes the latest record of tk, and returns the branch the
		// host answers as the head.
		edit func(w *pollWorld, tk *ticket.Ticket, rec *ticket.RunRecord) (head string)
		// asked is whether the host is asked of the pull request.
		asked bool
	}{
		{"a Builder of another repository", func(_ *pollWorld, _ *ticket.Ticket, rec *ticket.RunRecord) string {
			rec.Builder = "ops"
			return rec.Branch
		}, false},
		{"a branch of a Builder of another repository", func(_ *pollWorld, tk *ticket.Ticket, rec *ticket.RunRecord) string {
			rec.Branch = "agent/ops/" + tk.ID + "-built-by-two"
			return rec.Branch
		}, true},
		{"a branch of another ticket", func(w *pollWorld, _ *ticket.Ticket, rec *ticket.RunRecord) string {
			rec.Branch = "agent/b/ex-0000009-another"
			return rec.Branch
		}, true},
		{"a shadow's branch", func(_ *pollWorld, tk *ticket.Ticket, rec *ticket.RunRecord) string {
			rec.Branch = "shadow/b/" + tk.ID
			return rec.Branch
		}, true},
		{"another ticket's pull request", func(_ *pollWorld, _ *ticket.Ticket, rec *ticket.RunRecord) string {
			rec.PRURL = pollPR8
			return "agent/b/ex-0000009-another"
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newPollWorld(t)
			w.shared(nil)
			tk := w.handedOver("built by two")
			var head string
			w.edit(pollRunB, func(rec *ticket.RunRecord) { head = c.edit(w, tk, rec) })
			w.gh.set(pulls7, pullOn(7, head, "closed", true, ""))
			w.gh.set(pulls8, pullOn(8, head, "closed", true, ""))
			w.s.poll(t.Context())
			w.later(pollEvery)
			if got := w.ticket(tk.ID); got.Version != tk.Version || got.Status != ticket.StatusInReview {
				t.Errorf("the ticket was moved to %s, version %d, was %d\n%s", got.Status, got.Version, tk.Version, w.logged.String())
			}
			if rec := mustRead(t, w.svc, pollRunB); rec.Status != ticket.StatusInReview || rec.MergedCommit != "" {
				t.Errorf("the record was written: %+v", rec)
			}
			if asked := w.gh.paths(0); len(asked) > 0 != c.asked {
				t.Errorf("asked %q; want asked %v", asked, c.asked)
			}
			if c.asked == strings.Contains(w.logged.String(), notActedOn) || logLine(w.logged.String(), "ticket="+tk.ID, "the ticket is left as it stands") == "" {
				t.Errorf("what left it is not said:\n%s", w.logged.String())
			}
		})
	}
}

// While the charter does not read, a ticket whose latest run is another
// Builder's has its run files read once in five minutes, as every ticket has,
// and the charter alone is asked again at each tick.
func TestAFailingCharterCostsNoReadOfTheRunFiles(t *testing.T) {
	t.Parallel()
	w := newPollWorld(t)
	w.shared(nil)
	tk := w.inReview("judged by a charter that fails", pollRunA, pollPR)
	w.address(tk.ID, "c")
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(reviews7, `[]`)
	files, charters := 0, 0
	w.s.latestOf = func(ids ...string) map[string]*ticket.RunRecord {
		files++
		return w.svc.Store.LatestRuns(ids...)
	}
	w.s.charterOf = func(context.Context) (*charter.Charter, error) {
		charters++
		return nil, errors.New("the charter is behind origin")
	}
	w.s.poll(t.Context())
	for range 4 {
		w.later(Tick)
	}
	if files != 1 || charters != 5 {
		t.Errorf("over five ticks inside five minutes: the run files read %d times and the charter %d; want 1 and 5", files, charters)
	}
	w.later(pollEvery - 4*Tick)
	if files != 2 {
		t.Errorf("at five minutes the run files were read %d times in all, want 2", files)
	}
	if asked := w.gh.paths(0); len(asked) != 0 {
		t.Errorf("the host was asked %q under a charter that does not read", asked)
	}
}

// A pull request is asked once in five minutes though the charter fails
// between two asks: neither a ticket whose latest run is another Builder's,
// nor one that waits for an approval the charter's threshold asks for, has its
// pull request asked again when the charter reads within the five minutes, and
// what was said of it is not said again. At five minutes it is asked, or at
// the first tick after them at which the charter reads.
func TestACharterThatFailsBetweenTwoAsksKeepsThePullRequestsTime(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		ready func(w *pollWorld, id string)
	}{
		{"its latest run another Builder's", func(w *pollWorld, id string) { w.address(id, "c") }},
		{"its round waiting for an approval", func(w *pollWorld, id string) {
			if _, err := w.svc.Update(w.t.Context(), id, "", func(x *ticket.Ticket) error {
				x.Status, x.Rounds = ticket.StatusBlocked, config.DefaultRoundsBeforeApproval+1
				return nil
			}); err != nil {
				w.t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newPollWorld(t)
			w.shared(nil)
			tk := w.inReview("asked once in five minutes", pollRunA, pollPR)
			c.ready(w, tk.ID)
			w.gh.set(pulls7, pullJSON(7, "open", false, ""))
			w.gh.set(reviews7, `[]`)
			var refuse error
			w.s.charterOf = func(context.Context) (*charter.Charter, error) {
				if refuse != nil {
					return nil, refuse
				}
				return w.charter, nil
			}
			asks := func() (n int) {
				for _, path := range w.gh.paths(0) {
					if path == pulls7 {
						n++
					}
				}
				return n
			}
			w.s.poll(t.Context())
			if asks() != 1 {
				t.Fatalf("the first tick asked %q\n%s", w.gh.paths(0), w.logged.String())
			}
			// The ticket moves while the charter fails, so that its record is due.
			refuse = errors.New("the charter is behind origin")
			if _, err := w.svc.Update(t.Context(), tk.ID, "", func(x *ticket.Ticket) error { x.Priority = 1; return nil }); err != nil {
				t.Fatal(err)
			}
			w.later(Tick)
			w.later(Tick)
			refuse = nil
			w.later(Tick)
			if n := asks(); n != 1 {
				t.Errorf("within five minutes the pull request was asked %d times, want once: %q", n, w.gh.paths(0))
			}
			refuse = errors.New("the charter is behind origin")
			w.later(pollEvery - 3*Tick)
			if n := asks(); n != 1 {
				t.Errorf("at five minutes, under a charter that does not read, the pull request was asked %d times", n)
			}
			refuse = nil
			w.later(Tick)
			if n := asks(); n != 2 {
				t.Errorf("once the charter reads after the five minutes the pull request was asked %d times, want 2\n%s", n, w.logged.String())
			}
		})
	}
}

// A pull request due when the charter does not read, which says who shares the
// repository, is not asked, and nothing is said of its ticket, since nothing
// is known of it; and it stays due: the first tick at which the charter reads
// asks it, with no wait for five minutes, whosever run the ticket's latest is.
func TestAPullRequestDueUnderAFailingCharterIsAskedOnceItReads(t *testing.T) {
	t.Parallel()
	for _, to := range []string{"b", "c"} {
		t.Run("addressed to "+to, func(t *testing.T) {
			t.Parallel()
			w := newPollWorld(t)
			w.shared(nil)
			tk := w.inReview("due while the charter fails", pollRunA, pollPR)
			if to != "b" {
				w.address(tk.ID, to)
			}
			w.gh.set(pulls7, pullJSON(7, "open", false, ""))
			w.gh.set(reviews7, `[]`)
			var refuse error = errors.New("the charter is behind origin")
			w.s.charterOf = func(context.Context) (*charter.Charter, error) {
				if refuse != nil {
					return nil, refuse
				}
				return w.charter, nil
			}
			w.s.poll(t.Context())
			w.later(Tick)
			if asked := w.gh.paths(0); len(asked) != 0 || strings.Contains(w.logged.String(), notActedOn) {
				t.Fatalf("under a charter that does not read: asked %q\n%s", asked, w.logged.String())
			}
			refuse = nil
			w.later(Tick)
			if asked := w.gh.paths(0); !slices.Contains(asked, pulls7) {
				t.Errorf("once the charter reads: asked %q\n%s", asked, w.logged.String())
			}
		})
	}
}

// The Builder of a ticket's latest run is held by the charter the ask goes by,
// as the repository and the head are: a Builder that the charter moves to
// another repository, or no longer registers, after its record was judged and
// before the pull request is due, has nothing more asked of the host on its
// record's say-so, which is said of the ticket once.
func TestABuilderMovedOffTheRepositoryIsAskedNothingMore(t *testing.T) {
	t.Parallel()
	for name, move := range map[string]func(config.Builders){
		"moved":        func(bs config.Builders) { bs["b"] = config.Builder{Remote: "git@github.com:o/ops.git"} },
		"unregistered": func(bs config.Builders) { delete(bs, "b") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newPollWorld(t)
			w.shared(nil)
			tk := w.inReview("its first Builder moved", pollRunA, pollPR)
			w.address(tk.ID, "c")
			w.gh.set(pulls7, pullJSON(7, "open", false, ""))
			w.gh.set(reviews7, `[]`)
			w.s.poll(t.Context())
			asked := len(w.gh.Asked())
			if asked == 0 {
				t.Fatalf("the first tick asked nothing\n%s", w.logged.String())
			}
			// The ticket moves on inside the five minutes, so that its record is
			// judged then, before the charter changes, and is not due with the pull
			// request.
			w.clk.Advance(pollEvery - Tick)
			if _, err := w.svc.Update(t.Context(), tk.ID, "", func(x *ticket.Ticket) error { x.Priority = 1; return nil }); err != nil {
				t.Fatal(err)
			}
			w.s.poll(t.Context())
			move(w.charter.Builders)
			version := w.ticket(tk.ID).Version
			w.gh.set(pulls7, pullJSON(7, "closed", true, `,"merged_at":"2026-10-12T10:00:00Z","merged_by":{"login":"mayor"}`))
			w.later(Tick)
			w.later(Tick)
			if more := w.gh.paths(asked); len(more) != 0 {
				t.Errorf("the host was asked %q on the record of a Builder the charter registers on the repository no longer", more)
			}
			if got := w.ticket(tk.ID); got.Version != version || got.Status != ticket.StatusInReview {
				t.Errorf("the ticket was moved to %s", got.Status)
			}
			w.later(pollEvery)
			if n := strings.Count(w.logged.String(), notActedOn); n != 1 {
				t.Errorf("what left the ticket is said %d times, want once:\n%s", n, w.logged.String())
			}
		})
	}
}

// A run whose ticket was addressed to another Builder of the repository while
// it went, and whose process then died, is still the run it was: it is failed
// from this machine's copy of its record, and its ticket returned to ready as
// any run's ended from outside, for the new Builder.
func TestADeadRunIsFailedThoughItsTicketIsAddressedElsewhere(t *testing.T) {
	t.Parallel()
	p, svc := recordsWithoutGit(t)
	svc.Builders = []string{"b", "c"}
	s, clk, logged := daemonOver(t, p, svc)
	tk, _ := leftDead(t, p, svc, "b", deadRun(41), "host-a", clk.Now())
	if _, err := svc.Update(t.Context(), tk.ID, "", func(x *ticket.Ticket) error { x.To = "c"; return nil }); err != nil {
		t.Fatal(err)
	}
	s.failDeadPulled(t.Context())
	got, err := svc.Store.ReadTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rec := mustRead(t, svc, deadRun(41)); got.Status != ticket.StatusReady || got.To != "c" || rec.Status != ticket.StatusFailed || rec.Builder != "b" {
		t.Errorf("the ticket is at %s for %s, the record at %s of %s\n%s", got.Status, got.To, rec.Status, rec.Builder, logged.String())
	}
}
