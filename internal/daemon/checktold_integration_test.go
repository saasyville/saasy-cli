//go:build integration

package daemon

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// What the check found reaches the shared records from the daemon's own
// ticks, under the project's pause too: a finding's comment on the merged
// ticket, and at the next tick its note to the Architect, both saasy's, the
// note's ID of the project's prefix.
func TestWhatTheCheckFoundReachesOriginInSaasysName(t *testing.T) {
	d := newDispatcher(t, []string{"b"}, 2)
	tk, err := d.mayor.Create(t.Context(), ticket.Ticket{To: "b", Title: "merged", Status: ticket.StatusDone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.mayor.Pause(t.Context(), "the night is over"); err != nil {
		t.Fatal(err)
	}
	keepCheckFile(t, d.p.FailToPassVerdict("p", tk.ID), verdictOn(tk.ID, 3, run.FailToPassFinding))
	notes := func() []*ticket.Entry {
		t.Helper()
		if err := d.mayor.Refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		entries, err := d.mayor.Index.List(ticket.Filter{Project: "p", To: config.RoleArchitect, Type: ticket.TypeNote})
		if err != nil {
			t.Fatal(err)
		}
		return entries
	}
	d.start()
	said := d.saidAtOrigin(tk.ID)
	if len(said) != 1 || len(notes()) != 0 {
		t.Fatalf("after the first tick origin holds the comments %+v and %d notes\n%s", said, len(notes()), d.logged.String())
	}
	testutil.SaysEach(t, "the comment", said[0].Text, "Fail-to-pass check", "finding", "`make test` passed", "`a_test.go`")
	d.tick()
	got := notes()
	if len(got) != 1 {
		t.Fatalf("after the second tick origin holds %d notes\n%s", len(got), d.logged.String())
	}
	prefix, _, _ := strings.Cut(tk.ID, "-")
	if n := got[0].Ticket; n.Author != config.ActorSaasy || !strings.HasPrefix(n.ID, prefix+"-") || !strings.Contains(n.Body, tk.ID) {
		t.Errorf("the note is %+v", n)
	}
	d.tick()
	if len(notes()) != 1 || len(d.saidAtOrigin(tk.ID)) != 1 {
		t.Errorf("a third tick told it again\n%s", d.logged.String())
	}
	if v, err := run.ReadFailToPassVerdict(d.p, "p", tk.ID); err != nil || v.CommentedAt.IsZero() || v.Note != got[0].Ticket.ID {
		t.Errorf("the verdict's file says it was told as %+v, %v", v, err)
	}
	if err := d.stop(); err != nil {
		t.Errorf("serve ended with: %v", err)
	}
}
