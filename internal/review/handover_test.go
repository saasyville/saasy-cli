package review

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A pull request that b opened, whose ticket is addressed to web, another
// Builder of b's repository, is the ticket's as the poll takes it: `saasy
// review` shows it with nothing said against it and posts a request for
// changes on it, both before web has run and after web built a round of it on
// b's branch; and once the ticket is addressed to b again.
func TestReviewShowsAndPostsOnAPullRequestTwoBuildersBuilt(t *testing.T) {
	for _, c := range []struct {
		name  string
		round bool
		to    string
	}{
		{"opened by one, addressed to the other", false, "web"},
		{"a round built by the other", true, "web"},
		{"addressed to the first again", true, "b"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newReviewWorld(t)
			w.others = map[string]string{"web": w.remote}
			w.svc.Builders = []string{"b", "web"}
			id := w.inReview("built by two", pullURL)
			address := func(to string) {
				t.Helper()
				if _, err := w.svc.Update(t.Context(), id, "", func(x *ticket.Ticket) error { x.To = to; return nil }); err != nil {
					t.Fatal(err)
				}
			}
			address("web")
			if c.round {
				if _, err := w.svc.SetStatus(t.Context(), id, ticket.StatusChangesRequested); err != nil {
					t.Fatal(err)
				}
				rec := &ticket.RunRecord{RunID: otherRun, Ticket: id, RunEntry: ticket.BuilderEntry("", config.VendorCodex, "", ""), Attempt: ticket.AttemptRound, StartedAt: time.Now().Add(time.Hour),
					BuilderPart: ticket.BuilderPart{Builder: "web", Gate: []ticket.GateResult{}, Branch: w.head, VerifiedCommit: headSHA, PRURL: pullURL}}
				if _, err := w.svc.As(config.ActorSaasy, otherRun).Transition(t.Context(), id, []string{ticket.StatusChangesRequested}, ticket.StatusInReview, "Run "+otherRun+" pushed its round.", rec); err != nil {
					t.Fatal(err)
				}
			}
			if c.to != "web" {
				address(c.to)
			}
			stdout, stderr, err := w.review(id)
			if err != nil || !strings.HasPrefix(stdout, pullURL+"\n") || !strings.HasSuffix(stdout, shownDiff) || strings.Contains(stderr, notActedOn) {
				t.Fatalf("the pull request is not shown as the ticket's: %v\n%s%s", err, stdout, stderr)
			}
			if _, stderr, err := w.review(id, "--request-changes", w.changes("Please split the parser.\n")); err != nil {
				t.Fatalf("the request for changes is refused: %v\n%s", err, stderr)
			}
			if args, _ := w.ghRan(); !slices.Contains(args, "--request-changes") || !slices.Contains(args, "7") {
				t.Errorf("gh was run as %q", args)
			}
		})
	}
}
