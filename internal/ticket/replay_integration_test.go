//go:build integration

package ticket

import (
	"bytes"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The Architect's clone's pull replays the session's changes onto the
// records' version of a ticket both changed: different fields, both kept with
// no conflict; the title changed to two values, tickets/ holding the records'
// version with the session's new comment, and conflicts/ the replay. A ticket
// the records removed and the session changed keeps the session's version,
// with no conflict; one the session removed and the records changed is gone
// from tickets/, the records' copy under conflicts/. A run's record both
// changed takes the records' bytes.
func TestTheArchitectsPullReplaysTheSessionOntoTheRecords(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	var warnDaemon, warnSession []string
	daemon := heldService(t, testutil.BareRemote(t), "host-a", &warnDaemon)
	refresh(t, daemon)
	ctx := t.Context()
	fields := mustCreate(t, daemon, Ticket{Title: "fields"})
	titled := mustCreate(t, daemon, Ticket{Title: "titled"})
	removed := mustCreate(t, daemon, Ticket{Title: "removed by the records"})
	dropped := mustCreate(t, daemon, Ticket{Title: "removed by the session"})
	rec := tallyRun("000000000v01", fields.ID, 0, 5, "passed", 1, nil)
	if err := daemon.WriteRun(ctx, rec); err != nil {
		t.Fatal(err)
	}
	session := architectService(t, daemon, &warnSession)
	refresh(t, session)

	testutil.Git(t, daemon.Store.Dir, "rm", "-q", "tickets/"+removed.ID+".json")
	testutil.Git(t, daemon.Store.Dir, "commit", "-q", "-m", "removed by the records")
	for id, fn := range map[string]func(*Ticket) error{
		fields.ID:  func(x *Ticket) error { x.Priority = PriorityHigh; return nil },
		titled.ID:  func(x *Ticket) error { x.Title = "the records' title"; return nil },
		dropped.ID: func(x *Ticket) error { x.Body = "the records' body"; return nil },
	} {
		if _, err := daemon.Update(ctx, id, "by the records", fn); err != nil {
			t.Fatal(err)
		}
	}
	theirs := *rec
	theirs.CostUSD = 2
	if err := daemon.WriteRun(ctx, &theirs); err != nil {
		t.Fatal(err)
	}
	records := mustRead(t, daemon.Store.RunPath(rec.RunID))

	for id, fn := range map[string]func(*Ticket) error{
		fields.ID: func(x *Ticket) error { x.Body = "the session's body"; return nil },
		titled.ID: func(x *Ticket) error {
			x.Title, x.Comments = "the session's title", append(x.Comments, session.newComment("the session's word"))
			return nil
		},
		removed.ID: func(x *Ticket) error { x.Body = "the session's body"; return nil },
	} {
		if _, err := session.Update(ctx, id, "by the session", fn); err != nil {
			t.Fatal(err)
		}
	}
	testutil.Git(t, session.Store.Dir, "rm", "-q", "tickets/"+dropped.ID+".json")
	testutil.Git(t, session.Store.Dir, "commit", "-q", "-m", "removed by the session")
	commitInClone(t, session.Store.Dir, map[string]string{"runs/" + rec.RunID + ".json": editedRun(t, session.Store.Dir, rec.RunID, func(r *RunRecord) { r.CostUSD = 3 })}, "the session's run")
	refresh(t, session)

	store := session.Store
	if got, err := store.ReadTicket(fields.ID); err != nil || got.Priority != PriorityHigh || got.Body != "the session's body" || store.InConflict(fields.ID) {
		t.Errorf("different fields both changed: %+v, %v, in conflict %v", got, err, store.InConflict(fields.ID))
	}
	got, err := store.ReadTicket(titled.ID)
	if err != nil || got.Title != "the records' title" || len(got.Comments) != 1 || got.Comments[0].Text != "the session's word" {
		t.Errorf("the title both changed, tickets/: %+v, %v", got, err)
	}
	if kept, err := ValidateTicketJSON(mustRead(t, store.ConflictPath(titled.ID))); err != nil || kept.Title != "the session's title" {
		t.Errorf("the title both changed, conflicts/: %+v, %v", kept, err)
	}
	if got, err := store.ReadTicket(removed.ID); err != nil || got.Body != "the session's body" || store.InConflict(removed.ID) {
		t.Errorf("a ticket the records removed and the session changed: %+v, %v, in conflict %v", got, err, store.InConflict(removed.ID))
	}
	if _, err := store.ReadTicket(dropped.ID); err == nil {
		t.Error("a ticket the session removed is in tickets/")
	}
	if kept, err := ValidateTicketJSON(mustRead(t, store.ConflictPath(dropped.ID))); err != nil || kept.Body != "the records' body" {
		t.Errorf("a ticket the session removed and the records changed, conflicts/: %+v, %v", kept, err)
	}
	if got := mustRead(t, store.RunPath(rec.RunID)); !bytes.Equal(got, records) {
		t.Errorf("a run's record both changed:\n%s\nwant the records'\n%s", got, records)
	}
}
