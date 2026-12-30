package ticket

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// The schema change in place: backlog is a task's status, first in its
// lifecycle and in the schema's enum, and no other type's; a task written
// before it is read as it is, with no migration.
func TestBacklogIsATaskStatusFirstInTheLifecycle(t *testing.T) {
	t.Parallel()
	if got := StatusesFor(TypeTask); len(got) < 2 || got[0] != StatusBacklog || got[1] != StatusReady {
		t.Errorf("the task lifecycle: %v, want backlog first, then ready", got)
	}
	for _, typ := range []string{TypeNote, TypeDispute} {
		if contains(StatusesFor(typ), StatusBacklog) {
			t.Errorf("a %s has a backlog: %v", typ, StatusesFor(typ))
		}
	}
	x := validTicket()
	x.Status = StatusBacklog
	x.Normalize()
	raw, err := Encode(&x)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := ValidateTicketJSON(raw); err != nil || back.Status != StatusBacklog {
		t.Errorf("a backlog task through the schema: %+v, %v", back, err)
	}
	note := validTicket()
	note.Type, note.Status = TypeNote, StatusBacklog
	if err := note.Validate(); err == nil || !strings.Contains(err.Error(), "not valid for a note") {
		t.Errorf("a note in the backlog: %v", err)
	}

	// A task's file as a binary before the backlog wrote it.
	old := []byte(`{
  "id": "ex-0123abc",
  "schema_version": 1,
  "project": "p",
  "builder": "b",
  "type": "task",
  "status": "ready",
  "priority": 2,
  "urgent": false,
  "title": "filed before the backlog",
  "body": "",
  "acceptance": [],
  "depends_on": [],
  "test_allowance": [],
  "comments": [],
  "version": 1,
  "author": "mayor",
  "machine": "m",
  "created_at": "2026-10-01T12:00:00Z",
  "updated_at": "2026-10-01T12:00:00Z"
}
`)
	got, err := ValidateTicketJSON(old)
	if err != nil || got.Status != StatusReady || got.SchemaVersion != SchemaVersion {
		t.Fatalf("a task written before the backlog: %+v, %v", got, err)
	}
	// Read as the version written now, its builder as to, and nothing else
	// moved.
	as2 := bytes.Replace(bytes.Replace(old, []byte(`"schema_version": 1`), []byte(fmt.Sprintf(`"schema_version": %d`, SchemaVersion)), 1), []byte(`"builder": "b"`), []byte(`"to": "b"`), 1)
	if again, err := Encode(got); err != nil || !bytes.Equal(again, as2) {
		t.Errorf("a task written before the backlog is not read as it is:\n%s", again)
	}
}

// A person parks a ready, failed, or blocked task in the backlog, and nothing
// else; a task leaves the backlog for ready only, which sets retries to 0 and says
// "scheduled". Every refusal names the status and writes nothing.
func TestAPersonParksAndReleasesATaskByHand(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	for _, from := range StatusesFor(TypeTask) {
		tk := mustCreate(t, svc, Ticket{Title: "at " + from, Status: from, Retries: 1})
		got, err := svc.SetStatus(t.Context(), tk.ID, StatusBacklog)
		switch from {
		case StatusReady, StatusFailed, StatusBlocked:
			if err != nil || got.Status != StatusBacklog || got.Retries != 1 {
				t.Errorf("parking a %s task: %+v, %v", from, got, err)
			}
		case StatusBacklog:
			if err == nil || !strings.Contains(err.Error(), "in the backlog already") {
				t.Errorf("parking a backlog task again: %v", err)
			}
		default:
			if err == nil || !strings.Contains(err.Error(), "is "+from+",") || !strings.Contains(err.Error(), "only a ready, a failed, or a blocked task is parked") {
				t.Errorf("parking a %s task: %+v, %v", from, got, err)
			}
		}
		if err != nil {
			if onDisk, rerr := svc.Store.ReadTicket(tk.ID); rerr != nil || onDisk.Version != 1 || onDisk.Status != from {
				t.Errorf("a refused park of a %s task wrote: %+v, %v", from, onDisk, rerr)
			}
		}
	}
	for _, to := range StatusesFor(TypeTask) {
		if to == StatusBacklog {
			continue
		}
		tk := mustCreate(t, svc, Ticket{Title: "parked, then " + to, Status: StatusBacklog, Retries: 2})
		got, err := svc.SetStatus(t.Context(), tk.ID, to)
		if to == StatusReady {
			if err != nil || got.Status != StatusReady || got.Retries != 0 || len(got.Comments) != 1 || got.Comments[0].Text != ScheduledComment || got.Comments[0].Author != "tester" {
				t.Errorf("a backlog task moved to ready by hand: %+v, %v", got, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "is backlog,") || !strings.Contains(err.Error(), "for ready only") || !strings.Contains(err.Error(), "not for "+to) {
			t.Errorf("a backlog task moved to %s: %+v, %v", to, got, err)
		}
		if onDisk, rerr := svc.Store.ReadTicket(tk.ID); rerr != nil || onDisk.Version != 1 || onDisk.Status != StatusBacklog || onDisk.Retries != 2 {
			t.Errorf("a refused move out of the backlog to %s wrote: %+v, %v", to, onDisk, rerr)
		}
	}
	// A plain return to ready from elsewhere says nothing of a schedule.
	tk := mustCreate(t, svc, Ticket{Title: "failed", Status: StatusFailed})
	if got, err := svc.SetStatus(t.Context(), tk.ID, StatusReady); err != nil || len(got.Comments) != 0 {
		t.Errorf("a failed task returned to ready: %+v, %v", got, err)
	}
}

// Schedule moves a backlog task to ready with the comment "scheduled" and
// retries at 0; a ticket that is not a task in the backlog is refused,
// naming its status, and left as it was.
func TestScheduleMovesABacklogTaskToReady(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	// At a level, which a schedule requires.
	parked := mustCreate(t, svc, Ticket{Title: "parked", Status: StatusBacklog, Retries: 2, Level: 3})
	got, err := svc.Schedule(t.Context(), parked.ID)
	if err != nil || got.Status != StatusReady || got.Retries != 0 || got.Version != 2 {
		t.Fatalf("schedule: %+v, %v", got, err)
	}
	if n := len(got.Comments); n != 1 || got.Comments[0].Text != ScheduledComment || got.Comments[0].Author != "tester" {
		t.Errorf("the schedule's comment: %+v", got.Comments)
	}
	if onDisk, err := svc.Store.ReadTicket(parked.ID); err != nil || onDisk.Status != StatusReady || onDisk.Retries != 0 {
		t.Errorf("the scheduled task on disk: %+v, %v", onDisk, err)
	}
	note := mustCreate(t, svc, Ticket{Title: "a note", Type: TypeNote})
	for _, c := range []struct {
		id, want string
	}{
		{parked.ID, "is a task at ready, not a task in the backlog"},
		{note.ID, "is a note at open, not a task in the backlog"},
	} {
		before, _ := svc.Store.ReadTicket(c.id)
		if _, err := svc.Schedule(t.Context(), c.id); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("schedule of %s: %v, want %q", c.id, err, c.want)
		}
		if after, _ := svc.Store.ReadTicket(c.id); after.Version != before.Version {
			t.Errorf("a refused schedule of %s wrote version %d", c.id, after.Version)
		}
	}
}

// The listing of dispatchable tasks leaves a backlog task out, and so a task
// that depends on one; the plain listing shows it; a backlog task is not
// claimed.
func TestReadyLeavesTheBacklogOutAndListShowsIt(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	parked := mustCreate(t, svc, Ticket{Title: "parked", Status: StatusBacklog, Urgent: true})
	free := mustCreate(t, svc, Ticket{Title: "free"})
	waits := mustCreate(t, svc, Ticket{Title: "waits on the backlog", DependsOn: []string{parked.ID}})
	ready, err := svc.Index.Ready("p", "b")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(sortedIDs(ready), ","); got != free.ID {
		t.Errorf("ready = %s, want %s alone (parked %s, waits %s)", got, free.ID, parked.ID, waits.ID)
	}
	listed, err := svc.Index.List(Filter{Project: "p"})
	if err != nil || len(listed) != 3 || listed[0].Ticket.ID != parked.ID {
		t.Errorf("list shows the backlog task, urgent first: %d, %v", len(listed), err)
	}
	if only, err := svc.Index.List(Filter{Project: "p", Status: StatusBacklog}); err != nil || len(only) != 1 || only[0].Ticket.ID != parked.ID {
		t.Errorf("list --status backlog: %d, %v", len(only), err)
	}
	if _, err := svc.Claim(t.Context(), parked.ID); err == nil || !strings.Contains(err.Error(), "is backlog, not ready") {
		t.Errorf("claiming a backlog task: %v", err)
	}
}
