//go:build integration

package vcs

import (
	"errors"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// A shadow's clone is made on shadow/<builder>/<ticket> at a base origin's
// main has moved past, a base that is no commit of main refused; it is
// collected and verified in its own namespace and pushed where origin has no
// such branch, a second push of a new branch refused at origin; a run that
// continues it fetches it at its last pushed commit and pushes on from there,
// leased on that commit, and a push leased on a commit origin no longer holds
// is refused; origin is asked for the shadow's branch by its name alone, a
// name outside its namespace refused; OriginBranches and TicketBranchOf, which
// read a ticket's own branch, take no shadow branch; and a real run's
// repository pushes none. The run's half is run's
// TestAShadowRunsBesideItsRealRun.
func TestAShadowsBranchIsPushedInItsOwnNamespaceFromItsLastPush(t *testing.T) {
	f := newFixture(t)
	real := f.branch(t)
	f.builderCommit(t, "real.txt", "the real run's work", "Saasy-Ticket: "+fixtureTicket)
	collected, err := f.repo.Collect(t.Context(), real)
	if err != nil {
		t.Fatal(err)
	}
	moved := f.advanceRemote(t, "later.txt")
	shadow := *f.repo
	shadow.Prefix, shadow.Clone = ShadowPrefix, runClone(t.TempDir(), "api", 2)
	if got, err := shadow.Base(t.Context()); err != nil || got != moved {
		t.Fatalf("Base: %s, %v", got, err)
	}
	if _, err := shadow.ShadowAt(t.Context(), fixtureTicket, collected.Tip); err == nil || !strings.Contains(err.Error(), "is not a commit of origin's main") {
		t.Errorf("a base that is no commit of main: %v", err)
	}
	base := real.Base
	br, err := shadow.ShadowAt(t.Context(), fixtureTicket, base)
	if err != nil || br.Name != "shadow/api/"+fixtureTicket || br.Base != base || rev(t, shadow.Clone, "HEAD") != base {
		t.Fatalf("the shadow's clone: %+v, %v", br, err)
	}
	f.repo.Clone = shadow.Clone
	f.builderCommit(t, "shadow.txt", "the shadow's work", "Saasy-Ticket: "+fixtureTicket)
	c, err := shadow.Collect(t.Context(), br)
	if err != nil {
		t.Fatal(err)
	}
	if err := shadow.Push(t.Context(), c); err != nil {
		t.Fatalf("the first push: %v", err)
	}
	if err := shadow.Push(t.Context(), c); err == nil || !strings.Contains(err.Error(), "origin has that branch already, and a shadow's new branch is pushed only where origin has none") {
		t.Errorf("a second push of a new branch: %v", err)
	}
	if err := shadow.Push(t.Context(), c); !errors.Is(err, ErrBranchAtOrigin) {
		t.Errorf("a second push of a new branch is not marked as origin holding it: %v", err)
	}
	if at, err := shadow.BranchAtOrigin(t.Context(), br.Name); err != nil || at != c.Tip {
		t.Errorf("origin asked for %s by name: %q, %v", br.Name, at, err)
	}
	if at, err := shadow.BranchAtOrigin(t.Context(), "shadow/api/ex-0000009"); err != nil || at != "" {
		t.Errorf("origin asked for a branch it holds not: %q, %v", at, err)
	}
	if _, err := shadow.BranchAtOrigin(t.Context(), "agent/api/"+fixtureTicket); err == nil {
		t.Error("origin asked for a branch outside the shadow's namespace")
	}
	if err := f.repo.Push(t.Context(), c); err == nil || !strings.Contains(err.Error(), "the daemon pushes only agent/api/<ticket> branches") {
		t.Errorf("a real run's repository pushing the shadow's branch: %v", err)
	}
	on, err := f.repo.OriginBranches(t.Context(), fixtureTicket)
	if err != nil || len(on) != 0 {
		t.Errorf("OriginBranches takes a shadow branch: %v, %v", on, err)
	}
	if TicketBranchOf(br.Name, "api", fixtureTicket) {
		t.Errorf("TicketBranchOf takes %s", br.Name)
	}
	if _, err := f.repo.TipsOf(t.Context(), "00000000-0000-4000-8000-000000000002", br.Name); err != nil {
		t.Errorf("the sweep's question of a shadow's clone: %v", err)
	}

	// A continued run: fetched at the commit last pushed, continued, and
	// pushed on from it.
	next := shadow
	next.Clone = runClone(t.TempDir(), "api", 3)
	if _, err := next.Base(t.Context()); err != nil {
		t.Fatal(err)
	}
	fetched, err := next.FetchRound(t.Context(), fixtureTicket, br.Name, base, c.Tip)
	if err != nil {
		t.Fatalf("the continued run's fetch: %v", err)
	}
	cont, err := next.ContinueAt(t.Context(), fetched)
	if err != nil || cont.From != c.Tip || rev(t, next.Clone, "HEAD") != c.Tip {
		t.Fatalf("the continued run's clone: %+v, %v", cont, err)
	}
	f.repo.Clone = next.Clone
	f.builderCommit(t, "more.txt", "the shadow's next run's work", "Saasy-Ticket: "+fixtureTicket)
	c2, err := next.Collect(t.Context(), cont)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Push(t.Context(), c2); err != nil {
		t.Fatalf("the continued run's push: %v", err)
	}
	if got := rev(t, f.remote, "refs/heads/"+br.Name); got != c2.Tip {
		t.Errorf("origin holds %s at %s, the continued run pushed %s", br.Name, got, c2.Tip)
	}
	// A person's move of the branch at origin since: the push leased on the
	// commit the run continued is refused, nothing pushed.
	testutil.Git(t, f.remote, "update-ref", "refs/heads/"+br.Name, moved)
	var refused *LeaseRefusedError
	if err := next.Push(t.Context(), c2); !errors.As(err, &refused) || rev(t, f.remote, "refs/heads/"+br.Name) != moved {
		t.Errorf("a push leased on a commit origin no longer holds: %v", err)
	}
}
