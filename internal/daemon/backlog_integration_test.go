//go:build integration

package daemon

import (
	"context"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The pick reads ready alone. A backlog task of a Builder, urgent and
// older, beside a ready one: the ready one is picked, the backlog one never,
// with the Builder free and ticks going, nor a task that depends on it; once
// a person schedules it, it is picked. The daemon writes backlog nowhere:
// every commit at origin that adds or drops a backlog status is the Chief's.
func TestThePickNeverTakesABacklogTask(t *testing.T) {
	d := newDispatcher(t, []string{"b", "c"}, 2)
	ctx := context.Background()
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	// At a level, which its schedule below requires.
	parked, err := d.mayor.Create(ctx, ticket.Ticket{To: "b", Title: "parked", Urgent: true, Priority: ticket.PriorityHigh, Status: ticket.StatusBacklog, Level: 2})
	if err != nil {
		t.Fatal(err)
	}
	waits, err := d.mayor.Create(ctx, ticket.Ticket{To: "c", Title: "waits on the backlog", DependsOn: []string{parked.ID}})
	if err != nil {
		t.Fatal(err)
	}
	ready := d.file("b", "ready", false, ticket.PriorityNormal)
	for _, id := range []string{parked.ID, waits.ID, ready.ID} {
		d.mode(id, "claim")
	}
	launched := func(id string) bool { return d.server.children.Running(id) || d.started(id) }
	d.start()

	d.await("the ready ticket's start", func() bool { return d.started(ready.ID) })
	if launched(parked.ID) || launched(waits.ID) {
		t.Fatalf("the first pick took the backlog task (%v) or the task that waits on it (%v)", launched(parked.ID), launched(waits.ID))
	}
	d.finish(ready.ID)
	for i := 0; i < 3; i++ {
		d.tick()
	}
	if launched(parked.ID) || launched(waits.ID) || d.server.children.Count() != 0 {
		t.Fatalf("with b free: the backlog task %v, the task that waits on it %v, %d children", launched(parked.ID), launched(waits.ID), d.server.children.Count())
	}
	if e, err := d.server.svc.Index.Get("", parked.ID); err != nil || e.Ticket.Status != ticket.StatusBacklog || e.Ticket.Version != parked.Version {
		t.Errorf("the backlog task as the daemon's records have it: %+v, %v", e, err)
	}

	// The control: scheduled by the Chief, the same ticket is picked.
	if err := d.mayor.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.Schedule(ctx, parked.ID); err != nil {
		t.Fatal(err)
	}
	d.tick()
	d.await("the scheduled ticket's start", func() bool { return d.started(parked.ID) })
	if launched(waits.ID) {
		t.Error("the task that waits on a ticket not done was started")
	}
	d.finish(parked.ID)
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}

	// Who wrote backlog: the Chief's create, and the Chief's schedule.
	authors := strings.Fields(testutil.GitOut(t, d.remote, "log", "--format=%ae", "-G", `"status": "backlog"`, "main"))
	if len(authors) != 2 {
		t.Errorf("commits that add or drop a backlog status: %v, want the create and the schedule", authors)
	}
	for _, a := range authors {
		if a != "mayor@host-b" {
			t.Errorf("a commit by %s writes a backlog status", a)
		}
	}
}
