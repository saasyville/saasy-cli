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
