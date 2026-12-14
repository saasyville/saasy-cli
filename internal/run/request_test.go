package run

import (
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The reviewer App as the charter's [reviewer] names it, and the request a
// ticket's review_post names.
var (
	reviewerApp = charter.Reviewer{Login: "saasy-reviewer[bot]", UserID: 4242, UnseenRequests: true}
	postedOf    = &ticket.ReviewPost{Request: "rq-0123456789abcdef", PostingAt: time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC), Review: "2001", PostedAt: time.Date(2026, 12, 13, 9, 0, 1, 0, time.UTC)}
)

// appsReview is the reviewer App's review 2001 requesting changes with the
// body the daemon posts for request.
func appsReview(request string) codehost.Review {
	r := marked(codehost.VerdictChangesRequested)
	r.Author, r.AuthorID, r.Standing, r.Body = reviewerApp.Login, reviewerApp.UserID, false, ticket.RequestBody(request, "Rename it.")
	return r
}

// A round's claim check takes the reviewer App's review of the request the
// ticket's review_post names, which the host confirms no standing of, though
// the Builder's reviewers name only a person; without the charter's
// [reviewer], for another request, or where it is the run's own login, it is
// refused as any review is.
func TestTheReviewerAppsReviewPassesTheRoundsClaimCheck(t *testing.T) {
	t.Parallel()
	tk := roundTicket()
	tk.ReviewPost = postedOf
	list := codehost.ReviewList{Reviews: []codehost.Review{appsReview(postedOf.Request)}}
	if got, err := MarkedReviewOf(tk, list, "saasy-app[bot]", []string{"mayor-login"}, reviewerApp, roundSecrets().Redact); err != nil || got.ID != "2001" {
		t.Fatalf("the App's review of the ticket's request: %+v, %v", got, err)
	}
	for _, c := range []struct {
		name, own string
		list      codehost.ReviewList
		app       charter.Reviewer
		why       string
	}{
		{"no [reviewer]", "saasy-app[bot]", list, charter.Reviewer{}, "no longer confirms that `saasy-reviewer[bot]`, the author of review `2001`, holds write or more"},
		{"another request", "saasy-app[bot]", codehost.ReviewList{Reviews: []codehost.Review{appsReview("rq-00000000000000ff")}}, reviewerApp, "no longer confirms that `saasy-reviewer[bot]`"},
		{"the run's own login", "Saasy-Reviewer[bot]", list, reviewerApp, "is by `saasy-reviewer[bot]`, the run's own login on the host"},
	} {
		if _, err := MarkedReviewOf(tk, c.list, c.own, []string{"mayor-login"}, c.app, roundSecrets().Redact); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// A round that answers the reviewer App's review keeps its pull request and
// asks no review again of the App, the comment saying so, and so does a
// gate-again of such a round; a person's review is asked again of that
// person as before (TestARoundKeepsItsOpenPullRequestAndAsksTheReviewerAgain).
func TestARoundThatAnswersTheReviewerAppsReviewAsksNoReviewAgain(t *testing.T) {
	t.Parallel()
	const none = "Review 2001 by saasy-reviewer[bot] is saasy's reviewer App's, and no review is asked again of it: a review is asked again of a person alone."
	for _, gateAgain := range []bool{false, true} {
		host := &pullHost{}
		svc, a, j := keptWorld(t, host)
		tk, err := svc.Update(t.Context(), j.ticket.ID, "posted", func(x *ticket.Ticket) error { x.ReviewPost = postedOf; return nil })
		if err != nil {
			t.Fatal(err)
		}
		review := appsReview(postedOf.Request)
		j.ticket, j.app, j.login = tk, reviewerApp, "mayor"
		if gateAgain {
			host.reviews = codehost.ReviewList{Reviews: []codehost.Review{review}}
			j.round, j.review, j.reask = 0, nil, true
		} else {
			j.review = &review
		}
		host.pull = roundPull(a.rec.Branch)
		var warned []string
		j.warn = func(format string, args ...any) { warned = append(warned, fmt.Sprintf(format, args...)) }
		d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
		res, err := d.judge(a, j, j.ticket, "")
		asked := slices.ContainsFunc(warned, func(w string) bool { return strings.Contains(w, "requested again") })
		if last := lastComment(t, svc, a); err != nil || res.Status != ticket.StatusInReview || len(host.requested) != 0 || !strings.Contains(last, "\n"+none) || asked {
			t.Errorf("gate-again %v: %+v, %v; requested %v; warned %q; the comment %q", gateAgain, res, err, host.requested, warned, last)
		}
	}
}

// The daemon's scan of a request's body finds each secret it holds, in each
// form a pull request's text is searched for, and an Anthropic token by its
// form, through a character that draws nothing too, naming each by its kind
// alone; a body clean of them finds nothing. The body's bound is the review's
// a round gives its Builder whole.
func TestARequestsBodyIsScannedForTheDaemonsSecrets(t *testing.T) {
	t.Parallel()
	s := Secrets{GitHub: "github-token-of-twenty-chars", GitHubReviewerKey: "reviewer-key-of-twenty-chars"}
	token := "sk-" + "ant-" + "api03-" + strings.Repeat("Q", 32)
	for _, c := range []struct{ name, body, want string }{
		{"the GitHub token as written", "use github-token-of-twenty-chars", "the request's body holds the GitHub token (" + EnvGitHubToken + ") (as written)"},
		{"the reviewer's key in base64", "use " + base64.StdEncoding.EncodeToString([]byte(s.GitHubReviewerKey.Reveal())), "the reviewer App's key (" + EnvGitHubReviewerKey + ") (in base64)"},
		{"a token by its form", "use " + token, "the request's body holds an Anthropic token"},
		{"a secret broken by a character that draws nothing", "use github-token-" + string(rune(0x200B)) + "of-twenty-chars", "the GitHub token"},
	} {
		got := s.ScanRequest(c.body)
		if !strings.Contains(got, c.want) || strings.Contains(got, "twenty-chars") || strings.Contains(got, "QQQQ") {
			t.Errorf("%s: %q; want it to hold %q", c.name, got, c.want)
		}
	}
	if got := s.ScanRequest(ticket.RequestBody("rq-0123456789abcdef", "Rename it.")); got != "" {
		t.Errorf("a clean body: %q", got)
	}
	if reviewMax != ticket.MaxRequestBody {
		t.Errorf("a request's bound %d is not the review's a round gives, %d", ticket.MaxRequestBody, reviewMax)
	}
}
