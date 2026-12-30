//go:build integration

package ticket

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// Through the command, `ticket update --to` of a task that holds a lane, to a
// Builder of another repository, is refused with nothing written, and taken in
// the same command as its parking; to a Builder of the same repository it is
// taken, the lane going with it.
func TestUpdateToOfATaskThatHoldsALaneStaysOnItsRepository(t *testing.T) {
	p, _ := backlogHome(t)
	text, err := os.ReadFile(filepath.Join(p.Charter("p"), "charter.toml"))
	must(t, err)
	api, _, _ := strings.Cut(string(text)[strings.Index(string(text), "[builders.api]"):], "[builders.web]")
	testutil.CharterCommit(t, p.Charter("p"), map[string]string{"charter.toml": string(text) + strings.Replace(api, "[builders.api]", "[builders.beside]", 1)}, "a second Builder of api's repository")
	store := Store{Dir: p.Records("p")}
	tk := ticketOut(t, "ticket", "create", "--to", "api", "--title", "held", "--level", "2")
	held, err := store.ReadTicket(tk.ID)
	must(t, err)
	held.Status, held.HoldsLane, held.Version = StatusFailed, true, held.Version+1
	must(t, store.WriteTicket(held))
	testutil.Git(t, p.Records("p"), "commit", "-q", "-a", "-m", "ticket "+tk.ID+": by hand")
	if _, _, err := command(t, true, "ticket", "update", tk.ID, "--to", "web"); err == nil || !strings.Contains(err.Error(), "it holds a repo Builder lane of example.invalid/org/api") {
		t.Errorf("update --to another repository's Builder: %v", err)
	} else if v := cli.ValuesOf(err); v.Code != CodeKeptOnRepository || !strings.Contains(v.Hint, "`saasy ticket update "+tk.ID+" --status backlog`") {
		t.Errorf("the refusal's values: %+v", v)
	}
	if got, err := store.ReadTicket(tk.ID); err != nil || got.To != "api" || got.Version != held.Version {
		t.Errorf("the refused update wrote the ticket: %+v, %v", got, err)
	}
	if got := ticketOut(t, "ticket", "update", tk.ID, "--to", "beside"); got.To != "beside" || !got.HoldsLane {
		t.Errorf("update --to a Builder of the same repository: %+v", got)
	}
	if got := ticketOut(t, "ticket", "update", tk.ID, "--to", "web", "--status", "backlog"); got.To != "web" || got.HoldsLane {
		t.Errorf("update --to with the parking: %+v", got)
	}
}

// From the Architect's clone, a change of a lane's holder to a Builder of
// another repository is refused with the records as they were, naming the
// ticket, the session's way to put it back, and the ways to let go of it; it
// is judged again at every take, so that one refused is taken once the charter
// has the two on one repository, a charter that does not read refusing and
// taking nothing; and a change made with the ticket's parking is taken.
func TestTheTakeKeepsALanesHolderOnItsRepository(t *testing.T) {
	t.Parallel()
	holding := func(t *testing.T) *holdWorld {
		w := newHoldWorld(t)
		_, err := w.daemon.Update(t.Context(), w.ran.ID, "a hand write", func(x *Ticket) error { x.Status = StatusFailed; return nil })
		must(t, err)
		refresh(t, w.session)
		if got, err := w.session.Store.ReadTicket(w.ran.ID); err != nil || !got.HoldsLane {
			t.Fatalf("the fixture: the ticket holds no lane: %+v, %v", got, err)
		}
		return w
	}
	t.Run("refused until the charter has the two on one repository", func(t *testing.T) {
		t.Parallel()
		w := holding(t)
		other, unread := "github.com/org/two", errors.New("the charter does not read")
		var fault error
		w.daemon.Repository = func(_ context.Context, builder string) (string, error) {
			if builder == "c" {
				return other, fault
			}
			return "github.com/org/one", fault
		}
		readdressedInClone(t, w)
		before := head(t, w.daemon.Store.Dir)
		_, err := w.daemon.TakeFrom(t.Context(), w.session.Store.Dir)
		var refused *TakeRefusedError
		if !errors.As(err, &refused) || refused.Keeps != w.ran.ID {
			t.Fatalf("the take: %v", err)
		}
		if v := cli.ValuesOf(err); v.Code != CodeKeptOnRepository || v.Message+"; "+v.Hint != err.Error() {
			t.Errorf("the refusal's values: %+v", v)
		}
		for _, want := range []string{"ticket " + w.ran.ID + "'s to from b to c", "it holds a repo Builder lane of github.com/org/one", "`saasy ticket update " + w.ran.ID + " --to b` in the Architect's session", "`saasy ticket update " + w.ran.ID + " --status backlog`", "`saasy ticket close " + w.ran.ID + "`", "the daemon then judges the branch again by itself"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal lacks %q: %v", want, err)
			}
		}
		if strings.Contains(err.Error(), "readdress it") {
			t.Errorf("the refusal asks for what the clone holds already: %v", err)
		}
		fault = unread
		if _, err := w.daemon.TakeFrom(t.Context(), w.session.Store.Dir); !errors.Is(err, unread) || errors.As(err, &refused) {
			t.Errorf("the take under a charter that does not read: %v", err)
		}
		if got := head(t, w.daemon.Store.Dir); got != before {
			t.Errorf("the records moved to %s", got)
		}
		fault, other = nil, "github.com/org/one"
		w.takes(t)
		if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.To != "c" || !got.HoldsLane {
			t.Errorf("the records after the take: %+v, %v", got, err)
		}
	})
	t.Run("taken with its parking", func(t *testing.T) {
		t.Parallel()
		w := holding(t)
		w.daemon.Repository = func(_ context.Context, builder string) (string, error) { return "github.com/org/" + builder, nil }
		commitInClone(t, w.session.Store.Dir, map[string]string{"tickets/" + w.ran.ID + ".json": edited(t, w.session.Store.Dir, w.ran.ID, func(x *Ticket) { x.To, x.Status = "c", StatusBacklog })}, "by hand")
		w.takes(t)
		if got, err := w.daemon.Store.ReadTicket(w.ran.ID); err != nil || got.To != "c" || got.HoldsLane {
			t.Errorf("the records after the take: %+v, %v", got, err)
		}
	})
}

// Parked and scheduled in the clone between two takes, a ticket that held a lane
// and was owed a gate-again is taken ready with neither, whether or not the
// records' branch moved it since, and readdressed to another repository between
// the two moves or not; a ticket filed beside it is taken with it. A lane gone
// with no move is refused.
func TestTheTakeJudgesAParkingAndAScheduleAsTheMovesTheyAre(t *testing.T) {
	t.Parallel()
	owing := func(t *testing.T) *holdWorld {
		w := newHoldWorld(t)
		w.daemon.Repository = func(_ context.Context, builder string) (string, error) { return "github.com/org/" + builder, nil }
		_, err := w.daemon.Update(t.Context(), w.ran.ID, "a hand write", func(x *Ticket) error {
			x.Status, x.GateAgainOwed, x.Level = StatusFailed, thisRun, 2
			return nil
		})
		must(t, err)
		refresh(t, w.session)
		holdsOnFile(t, w.session, w.ran.ID, StatusFailed, true, thisRun)
		return w
	}
	for name, row := range map[string]struct {
		moved bool
		to    string
	}{"a fast-forward": {false, "b"}, "a replay": {true, "b"}, "readdressed between, a fast-forward": {false, "c"}, "readdressed between, a replay": {true, "c"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := owing(t)
			ctx, id := t.Context(), w.ran.ID
			w.session.Builders = []string{"b", "c"}
			_, err := w.session.SetStatus(ctx, id, StatusBacklog)
			must(t, err)
			_, err = w.session.Update(ctx, id, "to "+row.to, func(x *Ticket) error { return w.session.readdress(x, row.to) })
			must(t, err)
			_, err = w.session.Schedule(ctx, id)
			must(t, err)
			beside := mustCreate(t, w.session, Ticket{Title: "beside it"})
			if row.moved {
				_, err := w.daemon.As(config.ActorSaasy, thisRun).Comment(ctx, id, "said since")
				must(t, err)
			}
			w.takes(t)
			if got := holdsOnFile(t, w.daemon, id, StatusReady, false, ""); got.To != row.to || strings.Contains(got.Comments[len(got.Comments)-2].Text, "said since") != row.moved {
				t.Errorf("the records after the take: %+v", got)
			}
			if _, err := w.daemon.Store.ReadTicket(beside.ID); err != nil {
				t.Errorf("the ticket beside it was not taken: %v", err)
			}
		})
	}
	t.Run("a lane gone with no move", func(t *testing.T) {
		t.Parallel()
		w := owing(t)
		commitInClone(t, w.session.Store.Dir, map[string]string{"tickets/" + w.ran.ID + ".json": edited(t, w.session.Store.Dir, w.ran.ID, func(x *Ticket) { x.HoldsLane = false })}, "by hand")
		w.refuses(t, "which takes the ticket's holds_lane true away")
	})
}

// A ticket that waits for the Chief's approval is parked or made ready by no
// take, its Builder as it was, and by no resolve in the clone, each naming the
// approval or the other keep; its close is taken.
func TestAWaitingTicketIsMovedByNoTakeButItsClose(t *testing.T) {
	t.Parallel()
	for _, to := range []string{StatusBacklog, StatusReady, StatusDone} {
		w := waitingWorld(t)
		clone, id := w.session.Store.Dir, w.ran.ID
		moved := edited(t, clone, id, func(x *Ticket) { x.Status = to })
		commitInClone(t, clone, map[string]string{"conflicts/" + id + ".json": moved}, "by hand")
		_, err := w.session.Resolve(t.Context(), id, "remote")
		if to == StatusDone {
			if err != nil {
				t.Errorf("resolve --keep remote of a close: %v", err)
			}
			w.takes(t)
			holdsOnFile(t, w.daemon, id, StatusDone, false, "")
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "which moves it to "+to+" while it is blocked at round 3") {
			t.Errorf("resolve --keep remote of a move to %s: %v", to, err)
		}
		_, err = w.session.Resolve(t.Context(), id, "local")
		must(t, err)
		commitInClone(t, clone, map[string]string{"tickets/" + id + ".json": moved}, "by hand")
		w.refusesWith(t, "which moves ticket "+id+" from blocked to "+to+", and the records hold it blocked at round 3", "the Chief's `saasy ticket approve "+id+"`", head(t, w.daemon.Store.Dir))
	}
}

// Through the command, a ticket that holds a lane is given no dependency that is
// not done, by a refusal that says how to go on and has a code; it is given one
// that is done, and the other in the command that parks it, and a ticket with no
// lane is given either.
func TestATicketThatHoldsALaneWaitsForNoOther(t *testing.T) {
	p, _ := backlogHome(t)
	store := Store{Dir: p.Records("p")}
	file := func(title string, change func(*Ticket)) string {
		tk := ticketOut(t, "ticket", "create", "--to", "api", "--title", title, "--level", "2")
		got, err := store.ReadTicket(tk.ID)
		must(t, err)
		change(got)
		got.Version++
		must(t, store.WriteTicket(got))
		testutil.Git(t, p.Records("p"), "commit", "-q", "-a", "-m", "ticket "+tk.ID+": by hand")
		return tk.ID
	}
	open := file("open", func(x *Ticket) { x.Title = "still open" })
	done := file("done", func(x *Ticket) { x.Status = StatusDone })
	holder := file("holder", func(x *Ticket) { x.Status, x.HoldsLane = StatusFailed, true })
	bare := file("bare", func(x *Ticket) { x.Status = StatusFailed })
	_, _, err := command(t, true, "ticket", "update", holder, "--depends-on", open)
	if err == nil {
		t.Fatal("a dependency that is not done was taken")
	}
	v := cli.ValuesOf(err)
	if v.Code != CodeHoldersDependencyNotDone || !strings.Contains(v.Message, "ticket "+open) || !strings.Contains(v.Hint, "`saasy ticket update "+holder+" --status backlog`") || !strings.Contains(v.Hint, "`saasy ticket schedule "+holder+"`") || !strings.Contains(v.Hint, "`saasy ticket close "+holder+"`") {
		t.Errorf("a dependency that is not done: %+v", v)
	}
	if got, err := store.ReadTicket(holder); err != nil || len(got.DependsOn) != 0 {
		t.Errorf("the refused update wrote the ticket: %+v, %v", got, err)
	}
	for _, args := range [][]string{{holder, "--depends-on", done}, {bare, "--depends-on", open}, {holder, "--depends-on", open, "--status", "backlog"}} {
		if got := ticketOut(t, append([]string{"ticket", "update"}, args...)...); !slices.Contains(got.DependsOn, args[2]) {
			t.Errorf("%v: %+v", args, got)
		}
	}
}
