//go:build integration

package vcs

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// Two Builders whose remotes name one repository, one by ssh and one by https
// in other letters, share its checkout, the second's remote taken by the
// repository's key though the checkout's origin is named as the first named
// it, each making its clone there; and a Builder on another repository whose
// remote ends in the same name is refused at the checkout, naming both. The
// key and the config's rows are TestSeveralBuildersOnOneRepository in vcs and
// config.
func TestSeveralBuildersShareTheirRepositorysCheckout(t *testing.T) {
	f := newFixture(t)
	reach := func(context.Context) (Reach, error) { return Reach{URL: f.remote}, nil }
	api := *f.repo
	api.Remote, api.Origin = "git@github.com:acme/api.git", reach
	if _, err := api.Branch(t.Context(), fixtureTicket, "api's ticket"); err != nil {
		t.Fatalf("the first Builder's clone: %v", err)
	}
	web := api
	web.Builder, web.Remote, web.Clone = "web", "https://github.com/Acme/api", runClone(filepath.Dir(filepath.Dir(filepath.Dir(api.Clone))), "web", 1)
	br, err := web.Branch(t.Context(), otherTicket, "web's ticket")
	if err != nil {
		t.Fatalf("the second Builder, on the same repository named another way: %v", err)
	}
	if got := testutil.GitOut(t, api.Checkout, "config", "--get", "remote.origin.url"); got != api.Remote {
		t.Errorf("the checkout's origin is named %s, want the first Builder's spelling %s", got, api.Remote)
	}
	if !exists(filepath.Join(web.Clone, "README.md")) || br.Name != "agent/web/"+otherTicket+"-web-s-ticket" {
		t.Errorf("the second Builder's clone: %+v", br)
	}
	other := api
	other.Remote = "git@github.com:other/api.git"
	if err := other.EnsureCheckout(t.Context()); err == nil || !strings.Contains(err.Error(), "tracks git@github.com:acme/api.git, which is not the repository builder \"api\" is registered with, git@github.com:other/api.git") {
		t.Errorf("another repository of the same name: %v", err)
	}
}

// A second Builder of the repository goes on with the first's branch where its
// repository takes over that branch: fetched at the commit it was left at,
// cloned on under its own name, collected from the second's clone, judged from
// its first base, and pushed forward from the commit continued. Without it,
// and for any other branch of the first's, the one ticket's under another
// title and another ticket's, each of these is refused naming the branch, and
// nothing at origin moves; so is a push of the branch taken over that says no
// commit it continued, or another ticket. The first goes on after the second
// the same way, its clone clearing the commit the second verified.
func TestAnotherBuildersBranchIsContinuedAndPushedWhereItAloneIsTakenOver(t *testing.T) {
	f := newFixture(t)
	br, earlier := f.pushedRun(t, "api's work", trailer(fixtureTicket))
	root := filepath.Dir(filepath.Dir(filepath.Dir(f.repo.Clone)))
	web := *f.repo
	web.Builder, web.Clone = "web", runClone(root, "web", 1)
	if _, err := web.Base(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := web.FetchRound(t.Context(), fixtureTicket, br.Name, br.Base, earlier); err == nil || !strings.Contains(err.Error(), br.Name) || !strings.Contains(err.Error(), "is not builder web's branch") {
		t.Errorf("another Builder's branch that is not taken over: %v", err)
	}
	web.TakesOver = br.Name
	fetched, err := web.FetchRound(t.Context(), fixtureTicket, br.Name, br.Base, earlier)
	if err != nil {
		t.Fatalf("the branch taken over: %v", err)
	}
	round, err := web.ContinueAt(t.Context(), fetched)
	if err != nil || round.Name != br.Name || round.Base != br.Base || round.From != earlier || rev(t, web.Clone, "HEAD") != earlier {
		t.Fatalf("the second Builder's clone: %+v, %v", round, err)
	}
	second := fixture{repo: &web, remote: f.remote, seed: f.seed}
	second.builderCommit(t, "web.txt", "web's work", trailer(fixtureTicket))
	c, err := web.Collect(t.Context(), round)
	if err != nil || len(c.Commits) != 2 {
		t.Fatalf("Collect = %+v, %v; want both Builders' commits", c, err)
	}
	if changes, err := web.Changes(t.Context(), c); err != nil || len(changes) != 2 {
		t.Errorf("the branch is judged by %+v, %v; want both Builders' files from its first base", changes, err)
	}

	atOrigin := func() string { return testutil.GitOut(t, f.remote, "for-each-ref") }
	was := atOrigin()
	refusals := func(what string, repo BuilderRepo, b Branch) {
		t.Helper()
		if _, err := repo.Collect(t.Context(), b); err == nil || !strings.Contains(err.Error(), b.Name) {
			t.Errorf("%s: collected: %v", what, err)
		}
		if _, err := repo.CollectFromOrigin(t.Context(), b, c.Tip); err == nil || !strings.Contains(err.Error(), b.Name) {
			t.Errorf("%s: verified again: %v", what, err)
		}
		if _, err := repo.Changes(t.Context(), Collected{Branch: b, Tip: c.Tip}); err == nil || !strings.Contains(err.Error(), b.Name) {
			t.Errorf("%s: judged: %v", what, err)
		}
		if err := repo.Push(t.Context(), Collected{Branch: b, Tip: c.Tip}); err == nil || !strings.Contains(err.Error(), "refusing to push") || !strings.Contains(err.Error(), b.Name) {
			t.Errorf("%s: pushed: %v", what, err)
		}
		if now := atOrigin(); now != was {
			t.Errorf("%s: origin moved from\n%s\nto\n%s", what, was, now)
		}
	}
	none := web
	none.TakesOver = ""
	refusals("a branch not taken over", none, round)
	for what, name := range map[string]string{
		"the ticket's branch under another title": "agent/api/" + fixtureTicket + "-another-title",
		"another ticket's branch":                 "agent/api/" + otherTicket,
	} {
		// Verified in the checkout, as a run of its own Builder's leaves one, so
		// that the name alone refuses it.
		testutil.Git(t, web.Checkout, "update-ref", verifiedRef+name, c.Tip)
		ticket := fixtureTicket
		if strings.Contains(name, otherTicket) {
			ticket = otherTicket
		}
		refusals(what, web, Branch{Name: name, Ticket: ticket, Base: br.Base, From: earlier})
	}
	for what, change := range map[string]func(*Branch){
		"no commit continued": func(b *Branch) { b.From = "" },
		"another ticket":      func(b *Branch) { b.Ticket = otherTicket },
	} {
		b := round
		change(&b)
		if err := web.Push(t.Context(), Collected{Branch: b, Tip: c.Tip}); err == nil || !strings.Contains(err.Error(), "it is another builder's branch") || atOrigin() != was {
			t.Errorf("a push of the branch taken over with %s: %v", what, err)
		}
	}

	if err := web.Push(t.Context(), c); err != nil || rev(t, f.remote, "refs/heads/"+br.Name) != c.Tip {
		t.Fatalf("the second Builder's push: %v", err)
	}
	if on, err := web.OnOrigin(t.Context(), fixtureTicket); err != nil || len(on) != 1 {
		t.Errorf("origin holds %v of the ticket, %v; want its one branch", on, err)
	}
	// The sweep of the second Builder's next run, of any ticket, asks this
	// run's clone where the first's branch stands.
	sweep := none
	sweep.Clone = runClone(root, "web", 2)
	if tips, err := sweep.TipsOf(t.Context(), filepath.Base(web.Clone), br.Name); err != nil || tips.Branch != c.Tip {
		t.Errorf("the sweep's question of a clone on the branch taken over: %+v, %v", tips, err)
	}

	// The first Builder again, on its own name.
	back := f.continued(t, br, c.Tip)
	if back.From != c.Tip || hasRef(f.repo.Checkout, verifiedRef+br.Name) {
		t.Errorf("the first Builder's next round: %+v; the commit the second verified is still pushable: %v", back, hasRef(f.repo.Checkout, verifiedRef+br.Name))
	}
}
