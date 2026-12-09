//go:build integration

package ticket

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// gitService is a Service on a held clone of remote (vcs.Repo.Held), as every
// records repo is, on its own machine name, with its own index (as two real
// machines would have).
func gitService(t *testing.T, remote, machine string, warnings *[]string) *Service {
	t.Helper()
	clone := testutil.CloneOf(t, remote)
	ix, err := OpenIndex(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	base := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	tick := 0
	return &Service{
		Project: "p", Prefix: "sv",
		Store: Store{Dir: clone}, Index: ix,
		Repo:  &vcs.Repo{Dir: clone, Name: "tester", Email: "tester@" + machine, Held: true, Origin: remote},
		Actor: "tester", Machine: machine,
		// The tickets these tests file are addressed to "b", which must be a
		// registered Builder by the addressee check.
		Builders: []string{"b"},
		Warn:     func(m string) { *warnings = append(*warnings, m) },
		Now:      func() time.Time { tick++; return base.Add(time.Duration(tick) * time.Second) },
	}
}

func refresh(t *testing.T, svc *Service) {
	t.Helper()
	if err := svc.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestWriteCommitsAndPushesAndOtherMachineSees(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnA, warnB []string
	a := gitService(t, remote, "m1", &warnA)
	b := gitService(t, remote, "m2", &warnB)
	refresh(t, a)

	tk := mustCreate(t, a, Ticket{Title: "from m1"})
	log := testutil.Git(t, a.Store.Dir, "log", "--format=%s", "origin/main")
	if !strings.Contains(log, "ticket "+tk.ID+": create") {
		t.Fatalf("records history should name the ticket and operation, got:\n%s", log)
	}
	if len(warnA) != 0 {
		t.Errorf("unexpected warnings on m1: %v", warnA)
	}

	refresh(t, b)
	e, err := b.Get(tk.ID)
	if err != nil || e.Ticket.Title != "from m1" {
		t.Fatalf("m2 should see the ticket after refresh: %v", err)
	}
	if _, err := b.Update(t.Context(), tk.ID, "touch", func(x *Ticket) error { x.Title = "edited on m2"; return nil }); err != nil {
		t.Fatal(err)
	}
	refresh(t, a)
	got, _ := a.Get(tk.ID)
	if got.Ticket.Title != "edited on m2" || got.Ticket.Version != 2 {
		t.Errorf("m1 should see m2's edit: %+v", got.Ticket)
	}
}

func TestDifferentTicketsFromTwoMachinesMergeCleanly(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnA, warnB []string
	a := gitService(t, remote, "m1", &warnA)
	b := gitService(t, remote, "m2", &warnB)
	refresh(t, a)
	refresh(t, b)

	t1 := mustCreate(t, a, Ticket{Title: "t1 on m1"})
	t2 := mustCreate(t, b, Ticket{Title: "t2 on m2"}) // push rejected: m2 is behind
	if len(warnB) == 0 || !strings.Contains(warnB[0], "push failed") {
		t.Fatalf("m2's push should be refused and warned, got %v", warnB)
	}
	refresh(t, b) // pulls and merges: different files, no conflict
	if err := b.Repo.Push(t.Context()); err != nil {
		t.Fatalf("push after merge: %v", err)
	}
	refresh(t, a)
	for _, id := range []string{t1.ID, t2.ID} {
		if _, err := a.Get(id); err != nil {
			t.Errorf("m1 should have %s: %v", id, err)
		}
		if _, err := b.Get(id); err != nil {
			t.Errorf("m2 should have %s: %v", id, err)
		}
	}
	if len(b.Store.ConflictIDs()) != 0 {
		t.Errorf("no conflicts expected, got %v", b.Store.ConflictIDs())
	}
}

func TestSameTicketConflictIsFlaggedAndResolved(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnA, warnB []string
	a := gitService(t, remote, "m1", &warnA)
	b := gitService(t, remote, "m2", &warnB)
	refresh(t, a)
	tk := mustCreate(t, a, Ticket{Title: "shared"})
	refresh(t, b)

	if _, err := a.Update(t.Context(), tk.ID, "m1 edit", func(x *Ticket) error { x.Title = "m1 wins?"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Update(t.Context(), tk.ID, "m2 edit", func(x *Ticket) error { x.Title = "m2 wins?"; return nil }); err != nil {
		t.Fatal(err) // commits locally; push refused
	}
	refresh(t, b) // merge conflicts on tickets/<id>.json

	e, err := b.Get(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Conflict || e.Ticket.Title != "m2 wins?" {
		t.Fatalf("m2 should keep its own version flagged as conflict: %+v", e)
	}
	if !b.Store.InConflict(tk.ID) {
		t.Fatal("remote version must be kept under conflicts/")
	}
	_, err = b.Update(t.Context(), tk.ID, "again", func(x *Ticket) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "resolve") {
		t.Fatalf("commands on a conflicted ticket must refuse, got %v", err)
	}
	found := false
	for _, w := range warnB {
		if strings.Contains(w, "conflict kept") {
			found = true
		}
	}
	if !found {
		t.Errorf("the conflict should be warned about, warnings: %v", warnB)
	}

	resolved, err := b.Resolve(t.Context(), tk.ID, "remote")
	if err != nil || resolved.Title != "m1 wins?" {
		t.Fatalf("resolve remote should take m1's version: %v, %+v", err, resolved)
	}
	refresh(t, a)
	got, _ := a.Get(tk.ID)
	if got.Conflict || got.Ticket.Title != "m1 wins?" {
		t.Errorf("after resolution both machines agree: %+v", got)
	}
	if len(a.Store.ConflictIDs()) != 0 {
		t.Errorf("resolution must remove the kept copy everywhere, got %v", a.Store.ConflictIDs())
	}
}

// goneHere is a ticket in conflict on the daemon's machine whose file is gone
// there: deleted on the daemon's machine by hand while the Chief's changed
// its title, the daemon's pull keeping the Chief's version under conflicts/.
func goneHere(t *testing.T) (mayor, daemon *Service, id string) {
	t.Helper()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnMayor, warnDaemon []string
	mayor = heldService(t, remote, "host-b", &warnMayor)
	refresh(t, mayor)
	id = mustCreate(t, mayor, Ticket{Title: "shared"}).ID
	daemon = heldService(t, remote, "host-a", &warnDaemon)
	refresh(t, daemon)
	testutil.Git(t, daemon.Store.Dir, "rm", "-q", "tickets/"+id+".json")
	testutil.Git(t, daemon.Store.Dir, "commit", "-q", "-m", "gone by hand")
	if _, err := mayor.Update(t.Context(), id, "title", func(x *Ticket) error { x.Title = "the Chief's"; return nil }); err != nil {
		t.Fatal(err)
	}
	refresh(t, daemon)
	if _, err := os.Lstat(daemon.Store.TicketPath(id)); !os.IsNotExist(err) || !daemon.Store.InConflict(id) {
		t.Fatalf("the daemon's machine after its pull: tickets/ %v, in conflict %v", err, daemon.Store.InConflict(id))
	}
	return mayor, daemon, id
}

// On a machine, a ticket in conflict whose file is gone is one this machine
// deleted while the other changed it, and --keep remote puts the other's
// version back: tickets/ holds it, conflicts/ is gone, and the records' tree
// is clean.
func TestAMachinesKeepRemotePutsAGoneTicketBack(t *testing.T) {
	t.Parallel()
	_, daemon, id := goneHere(t)
	got, err := daemon.Resolve(t.Context(), id, "remote")
	if err != nil || got == nil || got.Title != "the Chief's" {
		t.Fatalf("--keep remote of a ticket gone here: %+v, %v", got, err)
	}
	if kept, err := daemon.Store.ReadTicket(id); err != nil || kept.Title != "the Chief's" || daemon.Store.InConflict(id) {
		t.Errorf("after the resolve: tickets/ %+v, %v; in conflict %v", kept, err, daemon.Store.InConflict(id))
	}
	if status := testutil.GitOut(t, daemon.Store.Dir, "status", "--porcelain", "--untracked-files=all"); status != "" {
		t.Errorf("the records' tree after the resolve:\n%s", status)
	}
}

// Pull is Refresh, and says whether origin answered. With the remote away
// the pull is a warning, and the records are this machine's copy as it
// stood; back, the pull fetches what another machine wrote meanwhile.
func TestAPullSaysWhetherOriginAnswered(t *testing.T) {
	t.Parallel()
	testutil.RequireGit(t)
	remote := testutil.BareRemote(t)
	var warnA, warnB []string
	a := gitService(t, remote, "m1", &warnA)
	b := gitService(t, remote, "m2", &warnB)
	refresh(t, a)
	refresh(t, b)
	tk := mustCreate(t, a, Ticket{Title: "from m1"})
	if err := os.Rename(remote, remote+".away"); err != nil {
		t.Fatal(err)
	}
	fetched, err := b.Pull(t.Context())
	if err != nil || fetched || len(warnB) != 1 || !strings.Contains(warnB[0], "fetch failed, working from the local copy") {
		t.Errorf("the pull with origin away: fetched %v, %v, warnings %q", fetched, err, warnB)
	}
	if _, err := b.Get(tk.ID); err == nil {
		t.Error("a ticket no fetch brought is in the records")
	}
	if err := os.Rename(remote+".away", remote); err != nil {
		t.Fatal(err)
	}
	if fetched, err := b.Pull(t.Context()); err != nil || !fetched {
		t.Errorf("the pull with origin back: fetched %v, %v", fetched, err)
	}
	if _, err := b.Get(tk.ID); err != nil {
		t.Errorf("the ticket the pull brought: %v", err)
	}
}
