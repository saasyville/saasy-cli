package daemon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The post's tests play saasy's reviewer App with fakeReviewer beside the
// poll's fake host, and file each request through the service's own write.

// appBot is the reviewer App's bot as the charter's [reviewer] names it.
var appBot = codehost.BotUser{Login: "saasy-reviewer[bot]", ID: 4242}

// fakeReviewer is the reviewer App as a post's test plays it: its bot,
// whether the repository is private, its installation's refusal, the
// reviews ReviewsWhole answers, and each request it was sent, with the
// ticket's review_post as the records held it at the send (atSend).
type fakeReviewer struct {
	bot              codehost.BotUser
	botErr, privErr  error
	private          bool
	install, sendErr error
	whole            codehost.WholeReviews
	wholeErr         error
	looked           int
	sent             []sentRequest
	atSend           func() *ticket.ReviewPost
}

// sentRequest is one RequestChanges a fakeReviewer was asked.
type sentRequest struct {
	commit, body string
	posting      *ticket.ReviewPost
}

func (r *fakeReviewer) Bot(context.Context) (codehost.BotUser, error) { return r.bot, r.botErr }

func (r *fakeReviewer) RequestChanges(_ context.Context, _ codehost.Repo, _ int, commit, body string) (int64, error) {
	r.sent = append(r.sent, sentRequest{commit: commit, body: body, posting: r.atSend()})
	return 9000 + int64(len(r.sent)), r.sendErr
}

func (r *fakeReviewer) ReviewsWhole(context.Context, codehost.Repo, int) (codehost.WholeReviews, error) {
	r.looked++
	return r.whole, r.wholeErr
}

func (r *fakeReviewer) Private(context.Context, codehost.Repo) (bool, error) {
	return r.private, r.privErr
}

func (r *fakeReviewer) InstallationAllows(context.Context, codehost.Repo) error { return r.install }

// postWorld is the poll's world with the reviewer App named in the host's
// entry, its key held, and the charter's [reviewer] naming its bot with
// unseen_requests set; its one ticket at in_review on pull request 7, open
// with no review, at round 1.
type postWorld struct {
	*pollWorld
	app *fakeReviewer
	id  string
}

func newPostWorld(t *testing.T) *postWorld {
	t.Helper()
	w := &postWorld{pollWorld: newPollWorld(t), app: &fakeReviewer{bot: appBot, private: true}}
	w.writeHosts(tokenHost + "reviewer_app_client_id = \"" + testReviewer + "\"\n")
	w.s.o.Secrets.GitHubReviewerKey = "reviewer-key-of-twenty-chars"
	w.s.o.ReviewerFor = func(string, config.Host) (codehost.Reviewer, error) { return w.app, nil }
	w.charter.Reviewer = charter.Reviewer{Login: appBot.Login, UserID: appBot.ID, UnseenRequests: true}
	w.id = w.inReview("with a request", pollRunA, pollPR).ID
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(reviews7, `[]`)
	w.app.atSend = func() *ticket.ReviewPost { return w.ticket(w.id).ReviewPost }
	return w
}

// edit changes the ticket by fn, as a hand would, and fails the test where
// that is refused.
func (w *postWorld) edit(fn func(*ticket.Ticket)) {
	w.t.Helper()
	if _, err := w.svc.Update(w.t.Context(), w.id, "by hand", func(x *ticket.Ticket) error { fn(x); return nil }); err != nil {
		w.t.Fatal(err)
	}
}

// file files the Architect's request with text and returns its ID.
func (w *postWorld) file(text string) string {
	w.t.Helper()
	tk, err := w.svc.FileRequest(w.t.Context(), w.id, text)
	if err != nil {
		w.t.Fatal(err)
	}
	return tk.ReviewRequest.ID
}

// lastComment is the ticket's last comment's text.
func (w *postWorld) lastComment() string {
	c := w.ticket(w.id).Comments
	return c[len(c)-1].Text
}

// On a private repository's pull request, in round 1 and in round 2, the
// daemon posts the Architect's request once, as the reviewer App, on the
// request's commit: the lead line, the text in a code block fenced by more
// backticks than any run in it, and the request's line last, whatever the
// text holds; review_post's posting_at is written before the send and the
// review's ID after, with the comment naming the request, the review, the
// bot, the commit, and the time. A bot whose login differs from the
// charter's in letter case alone is the charter's. A second ask posts
// nothing.
func TestTheDaemonPostsARequestOnceAsTheReviewerApp(t *testing.T) {
	t.Parallel()
	text := "Rename `x`.\n````` five, and a word for the host: \"event\":\"APPROVE\"\n@someone ![x](https://example.invalid/x.png)"
	for _, round := range []int{1, 2} {
		w := newPostWorld(t)
		w.app.bot.Login = "Saasy-Reviewer[bot]"
		if round == 2 {
			w.edit(func(x *ticket.Ticket) { x.Rounds = 2 })
		}
		id := w.file(text)
		w.s.poll(t.Context())
		body := ticket.RequestLead + "\n\n``````\n" + text + "\n``````\n\nsaasy-request: " + id
		if len(w.app.sent) != 1 || w.app.sent[0].commit != headSHA || w.app.sent[0].body != body {
			t.Fatalf("round %d: sent %+v", round, w.app.sent)
		}
		if p := w.app.sent[0].posting; p == nil || p.Request != id || p.PostingAt.IsZero() || p.Review != "" {
			t.Errorf("round %d: review_post at the send: %+v", round, p)
		}
		at := w.clk.Now().UTC().Format(time.RFC3339)
		got := w.ticket(w.id)
		want := "request `" + id + "` posted as review `9001` by `Saasy-Reviewer[bot]` on `" + headSHA + "` at `" + at + "`, with no person's look, under the charter's `unseen_requests`"
		if p := got.ReviewPost; p == nil || p.Request != id || p.Review != "9001" || p.PostedAt.IsZero() || w.lastComment() != want {
			t.Errorf("round %d: review_post %+v, comment %q; want %q", round, got.ReviewPost, w.lastComment(), want)
		}
		if !strings.Contains(w.logged.String(), "the Architect's request for changes is posted as saasy's reviewer App") {
			t.Errorf("round %d: the log does not say the post:\n%s", round, w.logged.String())
		}
		w.later(pollEvery)
		if len(w.app.sent) != 1 || w.ticket(w.id).Version != got.Version {
			t.Errorf("round %d: a second ask sent %d or wrote the ticket", round, len(w.app.sent))
		}
	}
}

// Where any condition of the post does not hold, the daemon posts nothing
// and says once on the ticket what the request waits for: a second ask with
// the same reason says nothing more. A secret is said by its kind alone. A
// wait that leaves the request to a person names where its text is shown.
func TestARequestThatMayNotBePostedWaitsAndSaysWhyOnce(t *testing.T) {
	t.Parallel()
	const text = "Rename it."
	other := strings.Repeat("e", 40)
	token := "sk-" + "ant-" + "api03-" + strings.Repeat("Q", 32)
	waits := "waits, and the daemon posts nothing: "
	for _, c := range []struct {
		name        string
		before      func(w *postWorld)
		text        string
		after       func(w *postWorld)
		said, never string
		person      bool
	}{
		{name: "a ticket at changes_requested", after: func(w *postWorld) { w.edit(func(x *ticket.Ticket) { x.Status = ticket.StatusChangesRequested }) },
			said: waits + "the ticket is at changes_requested, and a request is posted while it waits at in_review alone"},
		{name: "the project paused", after: func(w *postWorld) {
			if err := os.WriteFile(w.svc.Store.PausePath(), []byte("paused\n"), 0o644); err != nil {
				w.t.Fatal(err)
			}
		}, said: waits + "the project is paused"},
		{name: "the Builder paused", after: func(w *postWorld) {
			if err := run.SetPause(w.p, "p", run.Pause{Builder: "b", By: "tester", At: time.Now()}); err != nil {
				w.t.Fatal(err)
			}
		}, said: waits + "its Builder b is paused on this machine"},
		{name: "round 3", before: func(w *postWorld) { w.edit(func(x *ticket.Ticket) { x.Rounds = 3 }) },
			said: waits + "the ticket is at round 3, and a request is posted in rounds 1 and 2 alone", person: true},
		{name: "a stale round", after: func(w *postWorld) { w.edit(func(x *ticket.Ticket) { x.Rounds = 2 }) },
			said: waits + "it was filed in round 1, and the ticket is at round 2"},
		{name: "a commit not the record's", after: func(w *postWorld) { w.edit(func(x *ticket.Ticket) { x.ReviewRequest.Commit = other }) },
			said: waits + "it was written on commit eeeeeeeeee, and the ticket's latest run verified aaaaaaaaaa"},
		{name: "another head", after: func(w *postWorld) {
			w.gh.set(pulls7, strings.Replace(pullJSON(7, "open", false, ""), headSHA, other, 1))
		},
			said: waits + "it was written on commit aaaaaaaaaa, and the host answers the pull request's head as eeeeeeeeee"},
		{name: "no [reviewer]", after: func(w *postWorld) { w.charter.Reviewer = charter.Reviewer{} },
			said: waits + "the charter names no [reviewer]", person: true},
		{name: "unseen_requests false", after: func(w *postWorld) { w.charter.Reviewer.UnseenRequests = false },
			said: waits + "the charter's [reviewer] does not set unseen_requests = true", person: true},
		{name: "no reviewer App", after: func(w *postWorld) { w.writeHosts(tokenHost) },
			said: waits + "host github.com names no reviewer App whose key the daemon holds"},
		{name: "no key", after: func(w *postWorld) { w.s.o.Secrets.GitHubReviewerKey = "" },
			said: waits + "host github.com names no reviewer App whose key the daemon holds"},
		{name: "another bot's login", after: func(w *postWorld) { w.app.bot.Login = "other-reviewer[bot]" },
			said: waits + "the reviewer App's bot is other-reviewer[bot], user ID 4242, and the charter's [reviewer] names saasy-reviewer[bot], user ID 4242"},
		{name: "another bot's user ID", after: func(w *postWorld) { w.app.bot.ID = 4243 },
			said: waits + "the reviewer App's bot is saasy-reviewer[bot], user ID 4243"},
		{name: "a bot not read", after: func(w *postWorld) { w.app.botErr = errors.New("GitHub answered 502") },
			said: waits + "the reviewer App's bot could not be read: GitHub answered 502"},
		{name: "a public repository", after: func(w *postWorld) { w.app.private = false },
			said: waits + "o/api is public, and a request is posted with no person's look on a private repository alone", person: true},
		{name: "privacy not read", after: func(w *postWorld) {
			w.app.privErr = errors.New("asking whether github.com/o/api is private: GitHub answered 404")
		},
			said: waits + "whether the repository is private could not be read: asking whether github.com/o/api is private: GitHub answered 404"},
		{name: "an installation holding contents write", after: func(w *postWorld) {
			w.app.install = &codehost.ContentsWriteError{Reason: "the reviewer App holds Contents write: Take Contents off on the App's settings page"}
		}, said: "is not posted, and the post is skipped: the reviewer App holds Contents write: Take Contents off on the App's settings page"},
		{name: "an installation naming no permissions", after: func(w *postWorld) {
			w.app.install = errors.New("it answered with no permissions, so whether it holds Contents write is not known")
		}, said: waits + "the reviewer App's installation on the repository could not be judged: it answered with no permissions"},
		{name: "a held secret", text: "Rename it, and use github-token-of-twenty-chars.",
			said: waits + "saasy's secret scan refuses it", never: "github-token-of-twenty-chars"},
		{name: "an Anthropic token by its form", text: "Rename it, and use " + token + ".",
			said: waits + "saasy's secret scan refuses it, and a request is never posted holding a secret the daemon holds or a credential by its form: the request's body holds", never: token},
		{name: "a body over 20,000 characters", after: func(w *postWorld) {
			w.edit(func(x *ticket.Ticket) { x.ReviewRequest.Text = strings.Repeat("é", ticket.MaxRequestBody) })
		}, said: waits + "the request's body, its text with the lines saasy posts around it, is"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newPostWorld(t)
			if c.before != nil {
				c.before(w)
			}
			id := w.file(text)
			if c.text != "" {
				w.edit(func(x *ticket.Ticket) { x.ReviewRequest.Text = c.text })
			}
			if c.after != nil {
				c.after(w)
			}
			w.s.poll(t.Context())
			said := w.lastComment()
			if len(w.app.sent) != 0 || !strings.HasPrefix(said, "request `"+id+"` ") || !strings.Contains(said, c.said) || c.never != "" && strings.Contains(said, c.never) {
				t.Fatalf("sent %d; the ticket says %q; want it to say %q", len(w.app.sent), said, c.said)
			}
			if shown := "; its text, its round, and its commit are shown whole by `saasy ticket get " + w.id + "`"; c.person != strings.HasSuffix(said, shown) {
				t.Errorf("a wait that leaves the request to a person %v; the ticket says %q", c.person, said)
			}
			if w.ticket(w.id).ReviewPost != nil {
				t.Errorf("a request that waits has a review_post: %+v", w.ticket(w.id).ReviewPost)
			}
			version := w.ticket(w.id).Version
			w.later(pollEvery)
			if len(w.app.sent) != 0 || w.ticket(w.id).Version != version {
				t.Errorf("a second ask with the same reason sent %d or wrote the ticket again: %q", len(w.app.sent), w.lastComment())
			}
			if log := w.logged.String(); c.name == "an installation holding contents write" && (strings.Count(log, "level=WARN msg=\"a request for changes is not posted: saasy's reviewer App holds contents write") != 1 || logLine(log, "level=WARN", "Take Contents off on the App's settings page") == "") {
				t.Errorf("the daemon's log does not warn of it once with the mend:\n%s", log)
			}
		})
	}
}

// The reviews are judged before the post: a person's review that starts the
// ticket's next round in the same ask leaves the request unposted, said to
// wait at changes_requested.
func TestNoRequestIsPostedOnATicketAReviewHasJustMovedOn(t *testing.T) {
	t.Parallel()
	w := newPostWorld(t)
	id := w.file("Rename it.")
	w.gh.set(reviews7, "["+reviewJSON(2001, "mayor", "CHANGES_REQUESTED", "09:00")+"]")
	w.gh.set(permissionPath("mayor"), `{"permission":"write"}`)
	w.s.poll(t.Context())
	if got := w.ticket(w.id); len(w.app.sent) != 0 || got.Status != ticket.StatusChangesRequested || got.ReviewPost != nil || w.lastComment() != "request `"+id+"` waits, and the daemon posts nothing: the ticket is at changes_requested, and a request is posted while it waits at in_review alone" {
		t.Errorf("sent %d; the ticket at %s, review_post %+v, saying %q", len(w.app.sent), got.Status, got.ReviewPost, w.lastComment())
	}
}

// After a crash between the send and the record, or an answer lost after
// the send, the daemon looks among the pull request's reviews read whole
// before it sends anything: a review by the charter's bot whose last line
// names the request is recorded as the post, with no second send; with none
// in a list read whole the request is posted once; and a list not whole, or
// one that is not read, leaves the request to a person, written left, with
// nothing sent then or after.
func TestAPostCutShortIsFoundByItsLineAndNeverSentTwice(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		whole    func(id string) codehost.WholeReviews
		err      error
		sent     int
		review   string
		left     string
		comments string
	}{
		{name: "found by its line", whole: func(id string) codehost.WholeReviews {
			return codehost.WholeReviews{Whole: true, Reviews: []codehost.WholeReview{
				{ID: 5550, Author: "a-person", AuthorID: 7, Body: ticket.RequestBody(id, "Rename it.")},
				{ID: 5551, Author: "saasy-reviewer[bot]", AuthorID: 4242, Body: ticket.RequestBody(id, "Rename it.")},
			}}
		}, review: "5551", comments: "posted as review `5551` by `saasy-reviewer[bot]`"},
		{name: "none in a list read whole", whole: func(string) codehost.WholeReviews {
			return codehost.WholeReviews{Whole: true, Reviews: []codehost.WholeReview{
				{ID: 5551, Author: "saasy-reviewer[bot]", AuthorID: 4242, Body: ticket.RequestBody("rq-00000000000000ff", "Rename it.")},
			}}
		}, sent: 1, review: "9001", comments: "posted as review `9001`"},
		{name: "a list not whole", whole: func(string) codehost.WholeReviews { return codehost.WholeReviews{} },
			left: "the host could not list the pull request's reviews whole to find whether it went out", comments: "is left to a person to post: the host could not list the pull request's reviews whole"},
		{name: "a list not read", err: errors.New("GitHub answered 502"),
			left: "the pull request's reviews could not be read to find whether it went out: GitHub answered 502", comments: "is left to a person to post: the pull request's reviews could not be read"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newPostWorld(t)
			id := w.file("Rename it.")
			posting := &ticket.ReviewPost{Request: id, PostingAt: w.clk.Now().UTC()}
			if _, err := w.svc.As(config.ActorSaasy, pollRunA).RequestPost(t.Context(), w.id, ticket.StatusInReview, id, nil, posting, ""); err != nil {
				t.Fatal(err)
			}
			if c.whole != nil {
				w.app.whole = c.whole(id)
			}
			w.app.wholeErr = c.err
			w.s.poll(t.Context())
			got := w.ticket(w.id).ReviewPost
			if w.app.looked != 1 || len(w.app.sent) != c.sent || got == nil || got.Review != c.review || got.Left != c.left || !strings.Contains(w.lastComment(), "request `"+id+"` "+c.comments) {
				t.Fatalf("looked %d, sent %d, review_post %+v, comment %q", w.app.looked, len(w.app.sent), got, w.lastComment())
			}
			if c.sent == 1 && (w.app.sent[0].posting == nil || w.app.sent[0].posting.Review != "") {
				t.Errorf("review_post at the second post's send: %+v", w.app.sent[0].posting)
			}
			if shown := "its text, its round, and its commit are shown whole by `saasy ticket get " + w.id + "`"; c.left != "" && !strings.Contains(w.lastComment(), shown) {
				t.Errorf("the request left to a person does not say where its text is: %q", w.lastComment())
			}
			w.later(pollEvery)
			if w.app.looked != 1 || len(w.app.sent) != c.sent {
				t.Errorf("the next ask looked %d times and sent %d", w.app.looked, len(w.app.sent))
			}
		})
	}
	// A send whose answer is lost is looked for at the next ask, never sent
	// again where it is found.
	w := newPostWorld(t)
	w.file("Rename it.")
	w.app.sendErr = errors.New("requesting changes on pull request 7: no answer was read")
	w.s.poll(t.Context())
	if p := w.ticket(w.id).ReviewPost; len(w.app.sent) != 1 || p == nil || !p.Posting() {
		t.Fatalf("an answer lost: sent %d, review_post %+v", len(w.app.sent), p)
	}
	w.app.whole = codehost.WholeReviews{Whole: true, Reviews: []codehost.WholeReview{{ID: 9001, Author: appBot.Login, AuthorID: appBot.ID, Body: w.app.sent[0].body}}}
	w.later(pollEvery)
	if p := w.ticket(w.id).ReviewPost; len(w.app.sent) != 1 || p == nil || p.Review != "9001" {
		t.Errorf("after the lost answer: sent %d, review_post %+v", len(w.app.sent), p)
	}
}

// A posting mark the look finds no review for, in a list read whole, on a
// ticket whose request may not be posted now, is cleared in the same write
// that says what the request waits for, with nothing sent; the next ask
// looks no more and says nothing more.
func TestAPostingMarkFoundNeverSentIsClearedWhereTheRequestThenWaits(t *testing.T) {
	t.Parallel()
	w := newPostWorld(t)
	id := w.file("Rename it.")
	posting := &ticket.ReviewPost{Request: id, PostingAt: w.clk.Now().UTC()}
	if _, err := w.svc.As(config.ActorSaasy, pollRunA).RequestPost(t.Context(), w.id, ticket.StatusInReview, id, nil, posting, ""); err != nil {
		t.Fatal(err)
	}
	w.app.whole = codehost.WholeReviews{Whole: true}
	w.charter.Reviewer.UnseenRequests = false
	version := w.ticket(w.id).Version
	w.s.poll(t.Context())
	got := w.ticket(w.id)
	if w.app.looked != 1 || len(w.app.sent) != 0 || got.ReviewPost != nil || got.Version != version+1 || !strings.HasPrefix(w.lastComment(), "request `"+id+"` waits, and the daemon posts nothing: the charter's [reviewer] does not set unseen_requests = true") {
		t.Fatalf("looked %d, sent %d, review_post %+v, version %d after %d, saying %q", w.app.looked, len(w.app.sent), got.ReviewPost, got.Version, version, w.lastComment())
	}
	w.later(pollEvery)
	if w.app.looked != 1 || len(w.app.sent) != 0 || w.ticket(w.id).Version != got.Version {
		t.Errorf("the next ask looked %d times, sent %d, or wrote the ticket", w.app.looked, len(w.app.sent))
	}
}

// A ticket blocked waiting for the Chief's approval has its request said
// to wait, once, with no review read and nothing sent.
func TestARequestOnATicketWaitingForApprovalIsSaidToWaitOnce(t *testing.T) {
	t.Parallel()
	w := newPostWorld(t)
	id := w.file("Rename it.")
	w.edit(func(x *ticket.Ticket) { x.Status, x.Rounds = ticket.StatusBlocked, 3 })
	asked := len(w.gh.Asked())
	w.s.poll(t.Context())
	got := w.ticket(w.id)
	if paths := strings.Join(w.gh.paths(asked), " "); len(w.app.sent) != 0 || w.app.looked != 0 || strings.Contains(paths, "/reviews") || got.ReviewPost != nil || w.lastComment() != "request `"+id+"` waits, and the daemon posts nothing: the ticket is at blocked, and a request is posted while it waits at in_review alone" {
		t.Fatalf("sent %d, looked %d, asked %q, review_post %+v, saying %q", len(w.app.sent), w.app.looked, paths, got.ReviewPost, w.lastComment())
	}
	w.later(pollEvery)
	if len(w.app.sent) != 0 || w.ticket(w.id).Version != got.Version {
		t.Errorf("a second ask sent %d or wrote the ticket again: %q", len(w.app.sent), w.lastComment())
	}
}

// Serve's help names the reviewer App's review that starts a round, which the
// charter's [reviewer] and the ticket's request vouch for, and the post of
// the Architect's request with its conditions and its once.
func TestServesHelpNamesTheReviewerAppsReviewAndThePost(t *testing.T) {
	help := strings.Join(strings.Fields(newServeCmd(nil, "test").Long), " ")
	for _, want := range []string{
		"or when it is saasy's reviewer App's post of the ticket's request, by the bot the charter's [reviewer] names by login and user ID, whose last line names the request the ticket's review_post records, whatever the host and the reviewers say",
		"it posts the request for changes the Architect filed on the ticket (saasy ticket request-changes) as saasy's reviewer App, once, with no person's look",
		"neither the project nor its Builder paused, in round 1 or 2",
		"the repository is private, the App's installation holds no contents write",
		"Else it posts nothing and says on the ticket, once until the reason changes, what the request waits for",
		"left to a person, never posted twice",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("serve's help lacks %q:\n%s", want, help)
		}
	}
}

// appReview is review id by the reviewer App's bot, its user ID userID,
// requesting changes with body, as the host lists it.
func appReview(id int, userID int64, body string) string {
	return fmt.Sprintf(`{"id":%d,"user":{"login":%q,"id":%d},"body":%s,"state":"CHANGES_REQUESTED","submitted_at":"2026-10-12T10:00:00Z","commit_id":%q}`, id, appBot.Login, userID, jsonText(body), headSHA)
}

// The reviewer App's request for changes that names the request the
// ticket's review_post names starts the round, though the Builder's
// reviewers name only a person and the host confirms no App's standing,
// its author said with its standing; its review naming another request, or
// by a bot of another user ID, is passed over as having no standing.
func TestTheReviewerAppsReviewOfTheTicketsRequestStartsTheRound(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		review func(id string) string
		moves  bool
	}{
		{"its request", func(id string) string { return appReview(9001, appBot.ID, ticket.RequestBody(id, "Rename it.")) }, true},
		{"another request", func(string) string {
			return appReview(9001, appBot.ID, ticket.RequestBody("rq-00000000000000ff", "Rename it."))
		}, false},
		{"another user ID", func(id string) string { return appReview(9001, 4243, ticket.RequestBody(id, "Rename it.")) }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newPostWorld(t)
			w.charter.Builders = config.Builders{"b": {Remote: pollRemote, Reviewers: []string{"a-person"}}}
			id := w.file("Rename it.")
			w.s.poll(t.Context())
			if len(w.app.sent) != 1 {
				t.Fatalf("sent %d", len(w.app.sent))
			}
			w.gh.set(reviews7, "["+c.review(id)+"]")
			w.later(pollEvery)
			got := w.ticket(w.id)
			if moved := got.Status == ticket.StatusChangesRequested && got.Round() == 2; moved != c.moves || got.LastReview != "9001" {
				t.Fatalf("status %s at round %d, mark %q; want moved %v", got.Status, got.Round(), got.LastReview, c.moves)
			}
			said := logLine(w.logged.String(), "review read", "review=9001")
			if c.moves && (!strings.Contains(said, "standing=true") || !strings.Contains(said, "author=saasy-reviewer[bot]") || !strings.HasPrefix(w.lastComment(), "review `9001` by `saasy-reviewer[bot]` requests changes on `"+headSHA+"`")) {
				t.Errorf("the review acted on is said %q, commented %q", said, w.lastComment())
			}
			if !c.moves && !strings.Contains(said, "standing=false") {
				t.Errorf("the review passed over is said %q", said)
			}
		})
	}
}

// No code of saasy's sends a review but the post, and under the reviewer
// App alone: RequestChanges, which sends REQUEST_CHANGES and no other event
// (codehost's TestTheReviewerRequestsChangesAndNoOtherEvent), is called from
// internal/daemon/post.go and from no other file, and only codehost's
// reviewer adapter defines it, apart from Host.
func TestThePostIsTheOneSenderOfAReview(t *testing.T) {
	var callers, owners []string
	for _, top := range []string{"..", "../../cmd"} {
		err := filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(raw), ".RequestChanges(") {
				callers = append(callers, filepath.ToSlash(path))
			}
			if strings.Contains(string(raw), ") RequestChanges(") {
				owners = append(owners, filepath.ToSlash(path))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(callers, " ") != "../daemon/post.go" || strings.Join(owners, " ") != "../codehost/reviewer.go" {
		t.Errorf("RequestChanges is called from %q and defined in %q", callers, owners)
	}
}
