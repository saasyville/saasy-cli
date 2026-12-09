//go:build integration

package daemon

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// With no stand-in for the charter, the poll goes by the charter at origin's
// commit: here the clone's own commit registers b, and origin's, pushed from
// another clone since, does not, so b's ticket is not asked for and the clone
// is moved to origin's commit. The charter's clone and its origin are made as
// the charter's own tests make theirs.
func TestThePollGoesByTheCharterAtOriginsCommit(t *testing.T) {
	w := newPollWorld(t)
	w.s.charterOf = nil
	remote := testutil.BareRemote(t)
	w.s.o.Proj = config.Project{CharterRemote: remote}
	clone := w.p.Charter("p")
	if err := vcs.Clone(t.Context(), remote, clone); err != nil {
		t.Fatal(err)
	}
	head := testutil.CharterHead("sv")
	web := testutil.CharterBuilder("c", "git@github.com:o/web.git", "go")
	testutil.CharterCommit(t, clone, map[string]string{"charter.toml": head + testutil.CharterBuilder("b", pollRemote, "go") + web}, "b and c")
	testutil.Git(t, clone, "push", "-q", "origin", "HEAD:main")
	testutil.Git(t, clone, "fetch", "-q", "origin")
	other := testutil.CloneOf(t, remote)
	testutil.CharterCommit(t, other, map[string]string{"charter.toml": head + web}, "b leaves")
	testutil.Git(t, other, "push", "-q", "origin", "HEAD:main")
	atOrigin := testutil.GitOut(t, other, "rev-parse", "HEAD")

	tk := w.inReview("b's ticket", pollRunA, pollPR)
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(reviews7, `[]`)
	w.s.poll(t.Context())
	if asked := w.gh.paths(0); len(asked) != 0 {
		t.Errorf("the host was asked %q for a Builder origin's charter does not register", asked)
	}
	if logLine(w.logged.String(), "the ticket's builder is not registered in the charter", "ticket="+tk.ID) == "" {
		t.Errorf("the ticket's Builder is not said to be unregistered:\n%s", w.logged.String())
	}
	if got := testutil.GitOut(t, clone, "rev-parse", "HEAD"); got != atOrigin || strings.TrimSpace(got) == "" {
		t.Errorf("the charter's clone is at %s, want origin's commit %s", got, atOrigin)
	}
}
