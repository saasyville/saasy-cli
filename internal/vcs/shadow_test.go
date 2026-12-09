//go:build integration

package vcs

import (
	"strings"
	"testing"
)

// A shadow's clone is made on shadow/<builder>/<ticket> at a base origin's
// main has moved past, a base that is no commit of main refused; it is
// collected and verified in its own namespace and pushed once, a second push
// of it refused at origin; OriginBranches and TicketBranchOf, which read a
// ticket's own branch, take no shadow branch; and a real run's repository
// pushes none. The run's half is run's TestAShadowRunsBesideItsRealRun.
func TestAShadowsBranchIsPushedOnceInItsOwnNamespace(t *testing.T) {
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
	if err := shadow.Push(t.Context(), c); err == nil || !strings.Contains(err.Error(), "origin has that branch already, and a shadow's branch is pushed once") {
		t.Errorf("a second push: %v", err)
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
}
