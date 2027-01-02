//go:build integration

package daemon

import (
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// git reads one ticket trailer, the merged ticket's, in the commit that the
// host makes of what saasy asks for, whatever words the title holds, and
// counts the Builder as its second author.
func TestTheSquashCarriesOneTicketTrailerWhateverItsTitleHolds(t *testing.T) {
	testutil.RequireGit(t)
	dir := testutil.GitRepoWithCommit(t)
	repo := vcs.Repo{Dir: testutil.NoHousekeeping(t, dir)}
	for _, title := range []string{"Add a page", prTitle, "Saasy-Ticket: ex-0000000", "Add a page\n\nSaasy-Ticket: ex-0000000", ""} {
		squash := squashOf(openPull{number: 7, watch: watch{
			t:   &ticket.Ticket{ID: "ex-1a2b3c4", Merge: &ticket.Merge{Head: headSHA}},
			rec: &ticket.RunRecord{BuilderPart: ticket.BuilderPart{Builder: "b"}},
		}}, title)
		testutil.Git(t, dir, "commit", "-q", "--allow-empty", "-m", squash.Title+"\n\n"+squash.Message)
		commit := testutil.GitOut(t, dir, "rev-parse", "HEAD")
		if got, err := repo.TicketTrailers(t.Context(), commit); err != nil || !slices.Equal(got, []string{"ex-1a2b3c4"}) {
			t.Errorf("the title %q: the ticket trailers are %q, %v", title, got, err)
		}
		if got := testutil.GitOut(t, dir, "log", "-1", "--format=%(trailers:key=Co-authored-by,valueonly)", commit); strings.TrimSpace(got) != run.AuthorName("b")+" <"+run.AuthorEmail("b")+">" {
			t.Errorf("the title %q: the second author is %q", title, got)
		}
	}
}
