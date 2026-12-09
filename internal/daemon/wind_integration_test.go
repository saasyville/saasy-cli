//go:build integration

package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// A killed child's end races no take: the end of a child the backstop
// killed copies the records service on its own goroutine (run.FailDead,
// ticket.Service.As) while the tick's take from the Architect's clone writes
// the take's memory into that service (ticket.Service.TakeFrom). The copy
// no longer reads what the take writes, and go test -race is clean here; the
// failure is recorded and pushed, and the takes go on beside it. The race
// detector does not see the old copy race in this test: both sides go
// through fmt and encoding/json, whose sync.Pool it takes for a meeting
// point, so the proof that fails without the fix is ticket's
// TestAsNeitherCarriesNorReadsTheTakesMemory. Every git call here is
// on this machine: the records are cloned with git itself, not vcs.Clone,
// so it runs in a Builder session too.
func TestAKilledRunEndsWhileATakeRuns(t *testing.T) {
	remote := recordsRemote(t)
	p := config.Paths{Root: t.TempDir()}
	if err := os.MkdirAll(p.Project("p"), 0o755); err != nil {
		t.Fatal(err)
	}
	records := p.Records("p")
	testutil.Git(t, p.Project("p"), "clone", "-q", "--", remote, records)
	ctx := t.Context()
	open := func(dir, index, actor, origin string, architect bool) *ticket.Service {
		t.Helper()
		ix, err := ticket.OpenIndex(index)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ix.Close() })
		// No Warn: a test's log is a lock the race detector would see the
		// two goroutines meet at.
		svc := &ticket.Service{
			Project: "p", Prefix: "sv", Store: ticket.Store{Dir: dir}, Index: ix, Actor: actor, Machine: "host-a", Builders: []string{"b"}, Architect: architect,
			Repo: &vcs.Repo{Dir: dir, Name: actor, Email: actor + "@host-a", Timeout: 30 * time.Second, Held: true, Origin: origin, NoPush: architect},
		}
		if err := svc.Repo.Guard(ctx); err != nil {
			t.Fatal(err)
		}
		if err := svc.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		return svc
	}
	svc := open(records, p.Index(), "mayor", remote, false)
	tk, rec := hungRun(t, p, svc)
	clone := p.ArchitectRecords("p")
	if err := os.MkdirAll(filepath.Dir(clone), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vcs.CloneNoLocal(ctx, records, clone); err != nil {
		t.Fatal(err)
	}
	session := open(clone, p.ArchitectIndex("p"), "architect", records, true)
	s, clk, logged := daemonOver(t, p, svc)
	c, _, _ := launchHung(t, s, logged, tk, rec.Limits.RunTimeout.Std())

	// The tick's takes, one after another, each with a ticket the session
	// filed to take, until the child's end is done.
	stop, first, taken := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				taken <- nil
				return
			default:
			}
			if _, err := session.Create(ctx, ticket.Ticket{To: "b", Title: fmt.Sprintf("filed while a run is killed, %d", i)}); err != nil {
				taken <- err
				return
			}
			if _, err := svc.TakeFrom(ctx, clone); err != nil {
				taken <- err
				return
			}
			if i == 0 {
				close(first)
			}
		}
	}()
	select {
	case <-first:
	case err := <-taken:
		t.Fatalf("the first take: %v", err)
	}
	clk.Advance(c.Bound + backstopGrace)
	s.backstop()
	clk.Advance(childStopBound)
	s.backstop()
	select {
	case <-c.ended:
	case <-time.After(time.Minute):
		t.Fatalf("the killed child's end was not done\n%s", logged.String())
	}
	close(stop)
	if err := <-taken; err != nil {
		t.Errorf("a take beside the killed run's end: %v", err)
	}

	// Failed, and judged beside the takes too: killed before a commit was
	// verified, it is returned to ready.
	got, err := svc.Store.ReadTicket(tk.ID)
	if err != nil || got.Status != ticket.StatusReady || got.Retries != 1 || !strings.Contains(logged.String(), "its ticket is failed") {
		t.Fatalf("the ticket: %+v, %v\n%s", got, err, logged.String())
	}
	if pushed := testutil.GitOut(t, remote, "log", "--format=%s", "main"); !strings.Contains(pushed, "run "+backstopRun+": ticket "+tk.ID+" failed") ||
		!strings.Contains(pushed, "ticket "+tk.ID+": retry after run "+backstopRun) || !strings.Contains(pushed, "filed while a run is killed, 0") {
		t.Errorf("origin's main does not hold the failure and the takes:\n%s", pushed)
	}
}
