package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

const (
	appHost       = "[hosts.\"github.com\"]\nkind = \"github\"\nidentity = \"app\"\napp_client_id = \"Iv23liTestClient\"\n"
	reviewersPath = pulls7 + "/requested_reviewers"
)

var (
	otherSHA = strings.Repeat("e", 40)
	thirdSHA = strings.Repeat("f", 40)
)

// askWorld is the poll's world on a host in app mode, under a charter whose
// approver is mayor, with one ticket at in_review on pull request 7, open with
// no review, past its gate, and said to be ready to merge. refuse answers the
// next asks for a review in place of the host's 201, and merge every ask for a
// merge. The host's clock stands at noon of the day of reviewJSON's reviews
// until a test sets it.
type askWorld struct {
	*pollWorld
	id, word string
	title    string // what an ask made now keeps
	refuse   func(w http.ResponseWriter)
	merge    func(w http.ResponseWriter)
	hostAt   atomic.Pointer[time.Time]
}

var noon = time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC)

func (w *askWorld) hostClock(at time.Time) { w.hostAt.Store(&at) }

func newAskWorld(t *testing.T) *askWorld {
	t.Helper()
	w := &askWorld{pollWorld: newPollWorld(t)}
	w.hostClock(noon)
	w.gh.PipeHost = testutil.NewPipeHost(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Date", w.hostAt.Load().Format(http.TimeFormat))
		switch {
		case r.Method == http.MethodPut && w.merge != nil:
			w.merge(rw)
		case r.Method != http.MethodPost:
			w.gh.serve(rw, r)
		case w.refuse != nil:
			w.refuse(rw)
		default:
			rw.WriteHeader(http.StatusCreated)
			io.WriteString(rw, `{"number":7}`)
		}
	})
	w.writeHosts(appHost)
	w.s.o.Secrets.GitHubAppKey = "app-key-of-twenty-chars"
	w.charter.MergeQueue = charter.MergeQueue{Approver: "mayor"}
	w.id = w.inReview("ready to merge", pollRunA, pollPR).ID
	w.edit(pollRunA, gatePassed)
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(reviews7, `[]`)
	w.say()
	return w
}

func gatePassed(r *ticket.RunRecord) { r.Gate = []ticket.GateResult{{Check: "test", Passed: true}} }

// say says the word again, as the Architect does.
func (w *askWorld) say() {
	w.t.Helper()
	tk, err := w.svc.SayReadyToMerge(w.t.Context(), w.id)
	if err != nil {
		w.t.Fatal(err)
	}
	w.word = tk.MergeReady.ID
}

func (w *askWorld) hand(fn func(*ticket.Ticket)) {
	w.t.Helper()
	if _, err := w.svc.Update(w.t.Context(), w.id, "by hand", func(x *ticket.Ticket) error { fn(x); return nil }); err != nil {
		w.t.Fatal(err)
	}
}

// Each sets one fact that a word goes by.
func (w *askWorld) round(n int) { w.hand(func(x *ticket.Ticket) { x.Rounds = n }) }
func (w *askWorld) verified(commit string) {
	w.edit(pollRunA, func(r *ticket.RunRecord) { r.VerifiedCommit = commit })
}
func (w *askWorld) head(commit string) {
	w.gh.set(pulls7, strings.Replace(pullJSON(7, "open", false, ""), headSHA, commit, 1))
}
func (w *askWorld) pause() {
	if err := os.WriteFile(w.svc.Store.PausePath(), []byte("paused\n"), 0o644); err != nil {
		w.t.Fatal(err)
	}
}
func (w *askWorld) unpause() {
	if err := os.Remove(w.svc.Store.PausePath()); err != nil {
		w.t.Fatal(err)
	}
}

// request is a request for changes that the word names.
func (w *askWorld) request(id string) {
	w.hand(func(x *ticket.Ticket) {
		x.ReviewRequest = &ticket.ReviewRequest{ID: id, Text: "Rename it.", Commit: headSHA, Round: 1}
		x.MergeReady.Request = id
	})
}

// unseen is a request for changes that the word does not name.
func (w *askWorld) unseen(id string) {
	w.request(id)
	w.hand(func(x *ticket.Ticket) { x.MergeReady.Request = "" })
}

// posted writes that the request for changes was posted, and says the word
// again.
func (w *askWorld) posted() {
	w.hand(func(x *ticket.Ticket) {
		x.ReviewPost = &ticket.ReviewPost{Request: x.ReviewRequest.ID, PostingAt: noon, Review: "9001", PostedAt: noon}
	})
	w.say()
}

// reviewerApp is a request for changes that the word names, and the App that
// posts it.
func (w *askWorld) reviewerApp(request string) *fakeReviewer {
	app := &fakeReviewer{bot: appBot, private: true, atSend: func() *ticket.ReviewPost { return w.ticket(w.id).ReviewPost }}
	w.writeHosts(appHost + "reviewer_app_client_id = \"" + testReviewer + "\"\n")
	w.s.o.Secrets.GitHubReviewerKey = "reviewer-key-of-twenty-chars"
	w.s.o.ReviewerFor = func(string, config.Host) (codehost.Reviewer, error) { return app, nil }
	w.charter.Reviewer = charter.Reviewer{Login: appBot.Login, UserID: appBot.ID, UnseenRequests: true}
	w.request(request)
	return app
}

// loses has the answer to the post of request lost, and the post found by the
// next look.
func (r *fakeReviewer) loses(request string) {
	r.sendErr = errors.New("no answer was read")
	r.whole = codehost.WholeReviews{Whole: true, Reviews: []codehost.WholeReview{{ID: 9001, Author: appBot.Login, AuthorID: appBot.ID, Body: ticket.RequestBody(request, "Rename it.")}}}
}

// youngReview is mayor's review 2001, half a minute old at noon.
func youngReview(state string) string {
	return strings.Replace(reviewJSON(2001, "mayor", state, "11:59"), ":00Z", ":30Z", 1)
}

// asked are the logins the host was asked for a review of, in order.
func (w *askWorld) asked() []string {
	w.t.Helper()
	out := []string{}
	for _, a := range w.gh.Asked() {
		if a.Method != http.MethodPost {
			continue
		}
		var body struct {
			Reviewers []string `json:"reviewers"`
		}
		if err := json.Unmarshal(a.Body, &body); err != nil || a.Path != reviewersPath || len(body.Reviewers) != 1 {
			w.t.Fatalf("the host was sent %s with %s", a.Path, a.Body)
		}
		out = append(out, body.Reviewers[0])
	}
	return out
}

// said are the comments saasy wrote of any word, without what they start with.
func (w *askWorld) said() []string {
	out := []string{}
	for _, c := range w.ticket(w.id).Comments {
		if rest, ok := strings.CutPrefix(c.Text, "ready to merge `mr-"); ok && c.Author == config.ActorSaasy && c.Run == pollRunA {
			_, text, _ := strings.Cut(rest, "`: ")
			out = append(out, text)
		}
	}
	return out
}

// holdsAsk fails the test unless the ticket says that login was asked by its
// word as it is now, at the time of the host's clock.
func (w *askWorld) holdsAsk(login string) {
	w.t.Helper()
	tk := w.ticket(w.id)
	said := w.said()
	want := ticket.MergeAsk{ID: w.word, Commit: tk.MergeReady.Commit, Login: login, AskedAt: *w.hostAt.Load(), Title: w.title}
	if a := tk.MergeAsk; a == nil || *a != want || len(said) == 0 || !hasAll(said[len(said)-1], "`"+login+"` is asked", want.Commit, "saasy merges it", "a person may merge it by hand") {
		w.t.Errorf("merge_ask %+v, saying %q; want %+v", a, said, want)
	}
}

// saysOnce fails the test unless the ticket holds wait for its word and the
// nth comment of its words, its last, holds facts and no time.
func (w *askWorld) saysOnce(n int, wait ticket.MergeWait, facts ...string) {
	w.t.Helper()
	tk, said := w.ticket(w.id), w.said()
	if a := tk.MergeAsk; a == nil || a.ID != w.word || a.Commit != tk.MergeReady.Commit || a.Waits != wait {
		w.t.Fatalf("merge_ask %+v of the word %+v; want it to wait for %s", a, tk.MergeReady, wait)
	}
	if len(said) != n || !hasAll(said[n-1], facts...) || aTime.MatchString(said[n-1]) {
		w.t.Fatalf("%s: the ticket says %q; want %d, the last with %q", wait, said, n, facts)
	}
}

func hasAll(text string, facts ...string) bool {
	return !slices.ContainsFunc(facts, func(fact string) bool { return !strings.Contains(text, fact) })
}

// aTime is any time of day or date a comment may hold.
var aTime = regexp.MustCompile(`\d\d:\d\d|\d{4}-\d\d`)

// The approver is asked once for a word however often the pull request is
// polled, again for a new word on the same commit, and where the charter names
// another, that one. Of a word asked by that stands nothing more is said for
// the same login in other letters or a pause, and that the charter names nobody
// any more is said once.
func TestTheApproverIsAskedOnceForEachWordAndEachApprover(t *testing.T) {
	t.Parallel()
	w := newAskWorld(t)
	w.s.poll(t.Context())
	w.holdsAsk("mayor")
	if log := w.logged.String(); logLine(log, "level=INFO", "approver is asked for their review", "approver=mayor", "word="+w.word) == "" {
		t.Errorf("the log does not say the ask:\n%s", log)
	}
	version := w.ticket(w.id).Version
	w.later(pollEvery)
	w.charter.MergeQueue.Approver = "Mayor"
	w.pause()
	w.later(pollEvery)
	if got := w.asked(); !slices.Equal(got, []string{"mayor"}) || w.ticket(w.id).Version != version {
		t.Fatalf("three polls of one word asked %q, or wrote the ticket again: %q", got, w.said())
	}
	w.unpause()
	w.charter.MergeQueue = charter.MergeQueue{}
	w.later(pollEvery)
	w.later(pollEvery)
	w.saysOnce(2, ticket.WaitNoApprover, "nothing is merged", "no [merge_queue]")
	if got := w.asked(); !slices.Equal(got, []string{"mayor"}) {
		t.Fatalf("with nobody named any more: asked %q", got)
	}

	w.charter.MergeQueue.Approver = "mayor"
	w.say()
	w.later(pollEvery)
	w.holdsAsk("mayor")
	w.charter.MergeQueue.Approver = "octocat"
	w.later(pollEvery)
	w.holdsAsk("octocat")
	w.later(pollEvery)
	if got := w.asked(); !slices.Equal(got, []string{"mayor", "mayor", "octocat"}) || len(w.said()) != 4 {
		t.Errorf("a new word and a new approver asked %q, saying %q", got, w.said())
	}
}

// An ask is of one commit: the same word of another is asked by again.
func TestAWordWhoseCommitChangedUnderItsIDIsAskedByAgain(t *testing.T) {
	t.Parallel()
	w := newAskWorld(t)
	w.s.poll(t.Context())
	w.holdsAsk("mayor")
	w.hand(func(x *ticket.Ticket) { x.MergeReady.Commit = otherSHA })
	w.verified(otherSHA)
	w.head(otherSHA)
	w.later(pollEvery)
	w.holdsAsk("mayor")
	if got := w.asked(); len(got) != 2 {
		t.Errorf("asked %q", got)
	}
}

// stoppedHost ends the daemon's poll once the host has answered an ask.
type stoppedHost struct {
	codehost.Host
	stop func()
}

func (h stoppedHost) RequestReview(ctx context.Context, repo codehost.Repo, number int, login string) (time.Time, error) {
	at, err := h.Host.RequestReview(ctx, repo, number, login)
	h.stop()
	return at, err
}

func TestADaemonStoppedBetweenTheAnswerAndItsWriteAsksAgainAndWritesOnce(t *testing.T) {
	t.Parallel()
	w := newAskWorld(t)
	ctx, stop := context.WithCancel(t.Context())
	hostFor := w.s.o.HostFor
	w.s.o.HostFor = func(name string, entry config.Host) (codehost.Host, error) {
		h, err := hostFor(name, entry)
		return stoppedHost{h, stop}, err
	}
	version := w.ticket(w.id).Version
	w.s.poll(ctx)
	if tk := w.ticket(w.id); len(w.asked()) != 1 || tk.MergeAsk != nil || tk.Version != version {
		t.Fatalf("stopped after the answer: asked %q, merge_ask %+v at version %d after %d", w.asked(), tk.MergeAsk, tk.Version, version)
	}
	// Another daemon remembers nothing of the one stopped.
	w.s.o.HostFor, w.s.polls = hostFor, poller{hosts: w.s.polls.hosts}
	w.s.poll(t.Context())
	w.holdsAsk("mayor")
	w.later(pollEvery)
	if got := w.asked(); len(got) != 2 || len(w.said()) != 1 {
		t.Errorf("asked %q in all, saying %q", got, w.said())
	}
}

// Each condition that does not hold keeps the approver from being asked and is
// said once on the ticket, by its kind: not again over several polls, nor
// where a number inside it changes. The poll after its reason is gone asks.
func TestAWordThatWaitsSaysWhyOnceAndIsAskedForOnceItMayBe(t *testing.T) {
	t.Parallel()
	gate := func(checks ...string) func(w *askWorld) {
		return func(w *askWorld) {
			w.edit(pollRunA, func(r *ticket.RunRecord) {
				for _, c := range checks {
					r.Gate = append(r.Gate, ticket.GateResult{Check: c, Mend: ticket.MendWork})
				}
			})
		}
	}
	for _, c := range []struct {
		wait                ticket.MergeWait
		hold, another, lift func(w *askWorld)
		facts               []string
	}{
		{wait: ticket.WaitProjectPaused, hold: (*askWorld).pause, lift: (*askWorld).unpause, facts: []string{"the project is paused"}},
		{wait: ticket.WaitBuilderPaused, hold: func(w *askWorld) {
			if err := run.SetPause(w.p, "p", run.Pause{Builder: "b", By: "tester", At: time.Now()}); err != nil {
				w.t.Fatal(err)
			}
		}, lift: func(w *askWorld) {
			if _, err := run.ClearPause(w.p, "p", "b"); err != nil {
				w.t.Fatal(err)
			}
		}, facts: []string{"Builder b is paused"}},
		{wait: ticket.WaitAnotherRound, hold: func(w *askWorld) { w.round(2) }, another: func(w *askWorld) { w.round(3) }, lift: (*askWorld).say,
			facts: []string{"stale", "round 1", "round 2", "`saasy ticket ready-to-merge "}},
		{wait: ticket.WaitAnotherCommit, hold: func(w *askWorld) { w.verified(otherSHA) }, another: func(w *askWorld) { w.verified(thirdSHA) },
			lift: func(w *askWorld) { w.verified(headSHA) }, facts: []string{"stale", "aaaaaaaaaa", "eeeeeeeeee", "`saasy ticket ready-to-merge "}},
		{wait: ticket.WaitAnotherHead, hold: func(w *askWorld) { w.head(otherSHA) }, another: func(w *askWorld) { w.head(thirdSHA) },
			lift: func(w *askWorld) { w.head(headSHA) }, facts: []string{"stale", "not the commit that the gate of the ticket's latest run passed", "by hand, or the branch goes back to aaaaaaaaaa"}},
		{wait: ticket.WaitAnotherRequest, hold: func(w *askWorld) { w.unseen("rq-00000000000000a1") }, another: func(w *askWorld) { w.unseen("rq-00000000000000b2") }, lift: (*askWorld).posted,
			facts: []string{"stale", "rq-00000000000000a1", "does not name it", "`saasy ticket ready-to-merge "}},
		{wait: ticket.WaitGateNotPassed, hold: gate("lint"), another: gate("build"), lift: func(w *askWorld) { w.edit(pollRunA, gatePassed) },
			facts: []string{"the gate", "did not pass", "aaaaaaaaaa"}},
		{wait: ticket.WaitRequestNotPosted, hold: func(w *askWorld) { w.request("rq-00000000000000a1") }, another: func(w *askWorld) { w.request("rq-00000000000000b2") },
			lift: func(w *askWorld) { w.hand(func(x *ticket.Ticket) { x.ReviewRequest = nil }) }, facts: []string{"rq-00000000000000a1", "no review"}},
		{wait: ticket.WaitNoApprover, hold: func(w *askWorld) { w.charter.MergeQueue = charter.MergeQueue{} },
			lift: func(w *askWorld) { w.charter.MergeQueue.Approver = "mayor" }, facts: []string{"no [merge_queue]"}},
		{wait: ticket.WaitTokenMode, hold: func(w *askWorld) { w.writeHosts(tokenHost) }, lift: func(w *askWorld) { w.writeHosts(appHost) },
			facts: []string{"github.com", "a person's own token now", `"app"`}},
	} {
		t.Run(string(c.wait), func(t *testing.T) {
			t.Parallel()
			w := newAskWorld(t)
			c.hold(w)
			for range 3 {
				w.later(pollEvery)
			}
			w.saysOnce(1, c.wait, c.facts...)
			if c.another != nil {
				c.another(w)
				w.later(pollEvery)
				w.saysOnce(1, c.wait, c.facts...)
			}
			if got := w.asked(); len(got) != 0 {
				t.Fatalf("asked %q", got)
			}
			c.lift(w)
			w.later(pollEvery)
			w.holdsAsk("mayor")
			if got := w.asked(); len(got) != 1 {
				t.Errorf("once the reason is gone: asked %q", got)
			}
		})
	}
}

// A kind is said again where another was said since, and by a new word.
func TestAWaitIsSaidAgainAfterAnotherKindAndByANewWord(t *testing.T) {
	t.Parallel()
	w := newAskWorld(t)
	w.pause()
	w.s.poll(t.Context())
	w.saysOnce(1, ticket.WaitProjectPaused)
	w.unpause()
	w.charter.MergeQueue = charter.MergeQueue{}
	w.later(pollEvery)
	w.saysOnce(2, ticket.WaitNoApprover)
	w.pause()
	w.later(pollEvery)
	w.saysOnce(3, ticket.WaitProjectPaused)
	w.say()
	w.later(pollEvery)
	w.saysOnce(4, ticket.WaitProjectPaused)
}

// A word asked by that goes stale is said once by its kind, and again only
// where it stood in between. Who was asked stays, and nobody is asked again.
func TestAWordAskedByThatGoesStaleIsSaidOnce(t *testing.T) {
	t.Parallel()
	for wait, c := range map[ticket.MergeWait]struct{ stale, more, stands func(w *askWorld) }{
		ticket.WaitAnotherRound:  {func(w *askWorld) { w.round(2) }, func(w *askWorld) { w.round(3) }, func(w *askWorld) { w.round(1) }},
		ticket.WaitAnotherCommit: {func(w *askWorld) { w.verified(otherSHA) }, func(w *askWorld) { w.verified(thirdSHA) }, func(w *askWorld) { w.verified(headSHA) }},
		ticket.WaitAnotherHead:   {func(w *askWorld) { w.head(otherSHA) }, func(w *askWorld) { w.head(thirdSHA) }, func(w *askWorld) { w.head(headSHA) }},
	} {
		t.Run(string(wait), func(t *testing.T) {
			t.Parallel()
			w := newAskWorld(t)
			w.s.poll(t.Context())
			w.holdsAsk("mayor")
			asked := *w.ticket(w.id).MergeAsk
			c.stale(w)
			w.later(pollEvery)
			w.later(pollEvery)
			c.more(w)
			w.later(pollEvery)
			w.saysOnce(2, wait, "stale")
			c.stands(w)
			w.later(pollEvery)
			if a := w.ticket(w.id).MergeAsk; *a != asked || len(w.said()) != 2 {
				t.Fatalf("a word that stands again: merge_ask %+v, saying %q; want %+v", a, w.said(), asked)
			}
			c.stale(w)
			w.later(pollEvery)
			w.saysOnce(3, wait, "stale")
			if a := w.ticket(w.id).MergeAsk; a.Login != asked.Login || !a.AskedAt.Equal(asked.AskedAt) || len(w.asked()) != 1 {
				t.Errorf("merge_ask %+v after %+v, asked %q", a, asked, w.asked())
			}
		})
	}
}

// A host that refuses the ask, one at its rate limit, and one that gives no
// answer are three kinds, each said once on the ticket, by the status alone
// and not again at another; the log holds the whole error, and the host is
// asked again at each ask of the pull request until it takes one.
func TestAHostThatRefusesTheAskIsSaidOnceAndAskedAgain(t *testing.T) {
	t.Parallel()
	answers := func(statuses ...int) func(w *askWorld) func(http.ResponseWriter) {
		return func(*askWorld) func(http.ResponseWriter) {
			n := 0
			return func(rw http.ResponseWriter) {
				rw.WriteHeader(statuses[min(n, len(statuses)-1)])
				n++
				io.WriteString(rw, `{"message":"TEXT-FROM-THE-HOST"}`)
			}
		}
	}
	// takes is the host's 201 with date as its time.
	takes := func(date []string) func(w *askWorld) func(http.ResponseWriter) {
		return func(*askWorld) func(http.ResponseWriter) {
			return func(rw http.ResponseWriter) {
				rw.Header()["Date"] = date
				rw.WriteHeader(http.StatusCreated)
			}
		}
	}
	for _, c := range []struct {
		name   string
		refuse func(w *askWorld) func(http.ResponseWriter)
		wait   ticket.MergeWait
		facts  []string
		logged string
	}{
		{"a login that may be no collaborator, and then another status", answers(422, 422, 404), ticket.WaitHostRefused, []string{"422", "no collaborator", "one cause"}, "pull request 7 of o/api: GitHub answered 422"},
		{"a host out of service", answers(503), ticket.WaitHostRefused, []string{"503"}, "GitHub answered 503"},
		{"a throttle that names another time at each ask", func(w *askWorld) func(http.ResponseWriter) {
			n := 0
			return func(rw http.ResponseWriter) {
				n++
				rw.Header().Set("X-RateLimit-Remaining", "0")
				rw.Header().Set("X-RateLimit-Reset", strconv.FormatInt(w.clk.Now().Add(time.Duration(n)*time.Minute).Unix(), 10))
				rw.WriteHeader(http.StatusForbidden)
			}
		}, ticket.WaitHostRateLimit, []string{"403", "rate limit"}, "the host answered 403 for its rate limit, and may be asked again at "},
		{"no answer", func(*askWorld) func(http.ResponseWriter) {
			return func(http.ResponseWriter) { panic(http.ErrAbortHandler) }
		}, ticket.WaitHostNoAnswer, []string{"no answer", "the daemon's log"}, "EOF"},
		{"an answer with no time", takes(nil), ticket.WaitHostNoAnswer, []string{"no answer", "the daemon's log"}, "gives no time that reads"},
		{"an answer whose time does not read", takes([]string{"soon"}), ticket.WaitHostNoAnswer, []string{"no answer", "the daemon's log"}, "gives no time that reads"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newAskWorld(t)
			w.refuse = c.refuse(w)
			for range 3 {
				w.later(pollEvery)
			}
			w.saysOnce(1, c.wait, append(c.facts, "`mayor` could not be asked", "asked again at the daemon's next ask")...)
			if got := w.asked(); len(got) != 3 {
				t.Errorf("three polls asked %q", got)
			}
			if log := w.logged.String(); logLine(log, "level=WARN", "approver could not be asked for their review", c.logged) == "" || strings.Contains(log, "TEXT-FROM-THE-HOST") {
				t.Errorf("the log does not hold the whole error:\n%s", log)
			}
			w.refuse = nil
			w.later(pollEvery)
			w.holdsAsk("mayor")
		})
	}
}

// Once the host answers an ask for its rate limit, the other pull request on
// it is not asked in that tick.
func TestAThrottledAskHoldsItsHostForTheRestOfTheTick(t *testing.T) {
	t.Parallel()
	w := newAskWorld(t)
	other := w.inReview("ready to merge too", pollRunB, pollPR8).ID
	w.edit(pollRunB, gatePassed)
	w.gh.set(pulls8, pullJSON(8, "open", false, ""))
	w.gh.set(pulls8+"/reviews?per_page=100", `[]`)
	if _, err := w.svc.SayReadyToMerge(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	w.refuse = func(rw http.ResponseWriter) { rw.WriteHeader(http.StatusTooManyRequests) }
	w.s.poll(t.Context())
	// Either of the two may come first.
	first := pulls7
	if slices.Contains(w.gh.paths(0), pulls8) {
		first = pulls8
	}
	if got := w.gh.paths(0); !slices.Equal(got, []string{first, first + "/reviews?per_page=100", first + "/requested_reviewers"}) {
		t.Errorf("the throttled tick asked %q; want one pull request's three asks", got)
	}
}

// Nobody is asked on an answer whose reviews were not all judged, whose mark
// or move was not written, or on which a request for changes was posted. The
// ticket says none of it, the log says it once, and the ask comes once the
// pull request's answer is clear.
func TestNobodyIsAskedOnAnAnswerNotJudgedWhole(t *testing.T) {
	t.Parallel()
	const requested = "rq-00000000000000a1"
	lists := func(login, permission, state string) func(w *askWorld) {
		return func(w *askWorld) {
			w.gh.set(reviews7, "["+reviewJSON(2001, login, state, "09:00")+"]")
			w.gh.set(permissionPath(login), `{"permission":"`+permission+`"}`)
		}
	}
	// markedByAnother is the poll's write lost to another's of the same mark.
	markedByAnother := func(w *askWorld) {
		marked := false
		w.gh.onAsk(func(key string) {
			if !strings.HasSuffix(key, "/permission") || marked {
				return
			}
			marked = true
			if _, err := w.svc.Update(context.Background(), w.id, "marked", func(x *ticket.Ticket) error { x.LastReview = "2001"; return nil }); err != nil {
				w.t.Error(err)
			}
		})
	}
	posts := func(posting bool) func(w *askWorld) {
		return func(w *askWorld) {
			app := w.reviewerApp(requested)
			if posting {
				w.hand(func(x *ticket.Ticket) {
					x.ReviewPost = &ticket.ReviewPost{Request: requested, PostingAt: w.clk.Now().UTC()}
				})
				app.whole = codehost.WholeReviews{Whole: true, Reviews: []codehost.WholeReview{{ID: 9001, Author: appBot.Login, AuthorID: appBot.ID, Body: ticket.RequestBody(requested, "Rename it.")}}}
			}
		}
	}
	noReviews := func(w *askWorld) { w.gh.set(reviews7, `[]`) }
	for _, c := range []struct {
		name  string
		came  onAnswer
		set   []func(w *askWorld)
		polls int
		clear func(w *askWorld)
	}{
		{"the run's own login not read, by an answer that is no login", answerUnjudged, []func(*askWorld){lists("mayor", "write", "CHANGES_REQUESTED"), func(w *askWorld) { w.gh.set("/user", `{}`) }}, 3, noReviews},
		{"the run's own login not read, for the host's rate limit", answerUnjudged, []func(*askWorld){lists("mayor", "write", "CHANGES_REQUESTED"), func(w *askWorld) {
			w.gh.onAsk(func(key string) {
				if key == "/user" {
					w.gh.limitNext(func(rw http.ResponseWriter) { rw.WriteHeader(http.StatusTooManyRequests) })
				}
			})
		}}, 3, noReviews},
		{"the mark not written", answerUnwritten, []func(*askWorld){lists("stranger", "read", "CHANGES_REQUESTED"), markedByAnother}, 1, nil},
		{"the move not written", answerUnwritten, []func(*askWorld){lists("mayor", "write", "CHANGES_REQUESTED"), markedByAnother}, 1, nil},
		{"a review under a minute old", answerYoung, []func(*askWorld){func(w *askWorld) {
			w.gh.set(reviews7, "["+youngReview("COMMENTED")+"]")
		}}, 3, noReviews},
		{"the request for changes posted", answerPosted, []func(*askWorld){posts(false)}, 1, nil},
		{"the request's post found", answerPosted, []func(*askWorld){posts(true)}, 1, nil},
		{"the answer to the request's post lost", answerUnknown, []func(*askWorld){func(w *askWorld) { w.reviewerApp(requested).loses(requested) }}, 1, func(w *askWorld) { w.later(pollEvery) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newAskWorld(t)
			for _, set := range c.set {
				set(w)
			}
			for range c.polls {
				w.later(pollEvery)
			}
			tk, log := w.ticket(w.id), w.logged.String()
			if tk.Status != ticket.StatusInReview || tk.MergeAsk != nil || len(w.asked()) != 0 || len(w.said()) != 0 {
				t.Fatalf("at %s, asked %q, merge_ask %+v, saying %q", tk.Status, w.asked(), tk.MergeAsk, w.said())
			}
			if n := strings.Count(log, fmt.Sprintf("why=%q", string(c.came))); n != 1 {
				t.Errorf("the log says %q %d times:\n%s", c.came, n, log)
			}
			if c.clear != nil {
				c.clear(w)
			}
			w.later(pollEvery)
			w.holdsAsk("mayor")
		})
	}
}

// A reason that lasts is said on the ticket whatever became of the same
// answer's reviews.
func TestALastingReasonIsSaidBesideReviewsThatAreNotJudged(t *testing.T) {
	t.Parallel()
	young := func(w *askWorld) { w.gh.set(reviews7, "["+youngReview("COMMENTED")+"]") }
	unjudged := func(w *askWorld) {
		w.gh.set(reviews7, "["+reviewJSON(2001, "stranger", "CHANGES_REQUESTED", "09:00")+"]")
		w.gh.set(permissionPath("stranger"), `{"permission":"write"}`)
		w.gh.set("/user", `{}`)
	}
	for name, reviews := range map[string]func(w *askWorld){"a young review": young, "reviews not judged": unjudged} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newAskWorld(t)
			reviews(w)
			w.pause()
			w.later(pollEvery)
			w.later(pollEvery)
			w.saysOnce(1, ticket.WaitProjectPaused, "the project is paused")
		})
	}
}

// What keeps a stale word from being asked by is that it is stale, also under
// a pause, which a new word would wait for.
func TestAStaleWordUnderAPauseIsSaidToBeStale(t *testing.T) {
	t.Parallel()
	w := newAskWorld(t)
	w.pause()
	w.round(2)
	w.s.poll(t.Context())
	w.saysOnce(1, ticket.WaitAnotherRound, "stale")
}

// Where the charter names another approver, a word that was asked by waits
// for the new one as it did for the first, and they are asked once it may be.
func TestAWordWaitsAgainForANewApprover(t *testing.T) {
	t.Parallel()
	w := newAskWorld(t)
	w.s.poll(t.Context())
	w.holdsAsk("mayor")
	w.charter.MergeQueue.Approver = "octocat"
	w.pause()
	w.later(pollEvery)
	w.later(pollEvery)
	w.saysOnce(2, ticket.WaitProjectPaused, "nobody is asked")
	w.unpause()
	w.later(pollEvery)
	w.holdsAsk("octocat")
	if got := w.asked(); !slices.Equal(got, []string{"mayor", "octocat"}) {
		t.Errorf("asked %q", got)
	}
}

// A pause that is there and does not read is a pause, for the ask and for the
// merge.
func TestAPauseThatIsNotReadKeepsTheAskAndTheMergeBack(t *testing.T) {
	t.Parallel()
	unread := func(w *askWorld) {
		if err := os.Mkdir(w.svc.Store.PausePath(), 0o755); err != nil {
			w.t.Fatal(err)
		}
	}
	w := newAskWorld(t)
	unread(w)
	w.s.poll(t.Context())
	w.saysOnce(1, ticket.WaitProjectPaused, "nobody is asked")
	if got := w.asked(); len(got) != 0 {
		t.Errorf("asked %q", got)
	}
	m := newMergeWorld(t)
	unread(m.askWorld)
	m.later(pollEvery)
	m.saysOnce(2, ticket.WaitProjectPaused, "nothing is merged")
	if got := m.merges(); len(got) != 0 {
		t.Errorf("asked for %q", got)
	}
}

// What the log says once of a word it says of another word too, and again
// where the word waited for another reason in between.
func TestTheLogSaysAgainOfAnotherWordAndAfterAnotherReason(t *testing.T) {
	t.Parallel()
	w := newAskWorld(t)
	w.gh.set(reviews7, "["+youngReview("COMMENTED")+"]")
	said := func(n int) {
		t.Helper()
		w.later(pollEvery)
		w.later(pollEvery)
		if got := strings.Count(w.logged.String(), fmt.Sprintf("why=%q", string(answerYoung))); got != n {
			t.Fatalf("said %d times, want %d:\n%s", got, n, w.logged.String())
		}
	}
	said(1)
	w.say()
	said(2)
	w.pause()
	said(2)
	w.unpause()
	said(3)
}

// Nobody is asked and nothing is said of a word on a ticket that is not at
// in_review once the reviews are judged.
func TestAWordOffInReviewAsksNobodyAndSaysNothing(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		set    func(w *askWorld)
		status string
	}{
		"a review has just moved it on": {func(w *askWorld) {
			w.gh.set(reviews7, "["+reviewJSON(2001, "mayor", "CHANGES_REQUESTED", "09:00")+"]")
			w.gh.set(permissionPath("mayor"), `{"permission":"write"}`)
		}, ticket.StatusChangesRequested},
		"at changes_requested": {func(w *askWorld) {
			w.hand(func(x *ticket.Ticket) { x.Status = ticket.StatusChangesRequested })
		}, ticket.StatusChangesRequested},
		"blocked waiting for the Chief's approval": {func(w *askWorld) {
			w.hand(func(x *ticket.Ticket) { x.Status, x.Rounds, x.MergeReady.Round = ticket.StatusBlocked, 3, 3 })
		}, ticket.StatusBlocked},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newAskWorld(t)
			c.set(w)
			for range 2 {
				w.later(pollEvery)
			}
			tk := w.ticket(w.id)
			if !slices.Contains(w.gh.paths(0), pulls7) || tk.Status != c.status || tk.MergeReady == nil {
				t.Fatalf("the fixture: the host asked %q, the ticket at %s with the word %+v", w.gh.paths(0), tk.Status, tk.MergeReady)
			}
			if got, said := w.asked(), w.said(); len(got) != 0 || len(said) != 0 || tk.MergeAsk != nil {
				t.Errorf("asked %q, merge_ask %+v, saying %q", got, tk.MergeAsk, said)
			}
		})
	}
}

// A ticket that does not read once its reviews are judged keeps the ask back,
// and the log says why it does not read, and what that leaves open.
func TestATicketThatDoesNotReadAfterItsReviewsIsSaidWithItsCause(t *testing.T) {
	t.Parallel()
	w := newAskWorld(t)
	path := w.svc.Store.TicketPath(w.id)
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	w.gh.onAsk(func(key string) {
		if key == reviews7 {
			if err := os.WriteFile(path, []byte("{\"schema_version\": \"cut"), 0o644); err != nil {
				t.Error(err)
			}
		}
	})
	w.s.poll(t.Context())
	if log := w.logged.String(); len(w.asked()) != 0 || countLines(log, "whether it holds a request for changes to post is not known", "why=", w.id+".json: not JSON") != 1 {
		t.Errorf("asked %q, the log:\n%s", w.asked(), log)
	}
	w.gh.onAsk(nil)
	if err := os.WriteFile(path, whole, 0o644); err != nil {
		t.Fatal(err)
	}
	w.later(pollEvery)
	w.holdsAsk("mayor")
}

func TestServesHelpSaysWhenTheApproverIsAskedAndWhatIsMerged(t *testing.T) {
	help := strings.Join(strings.Fields(newServeCmd(nil, "test").Long), " ")
	for _, fact := range []string{
		"saasy ticket ready-to-merge", "the charter's [merge_queue], once for each time it is said", "which its gate passed",
		"where the charter names another", "a host whose identity is app", "once until the kind of the reason changes",
		"a review under a minute old", "on which it posted no such request, it asks",
		"Once that person has approved the pull request, it merges it: a squash of its head", "after they were asked by the host's clock", "a rule that asks for an approval",
		"main must stand at the commit that the gate judged the work against", "checks a merge that is its own before the ticket is done", "pauses the project with the reason",
		"A person may merge a pull request by hand at any time, and that is never checked",
		"under the title it had when they were asked", "no review may have come that it has not judged", "What the Architect's session wrote must have been taken",
		"Where the records' origin does not take it, or cannot be reached", "reads main once more right before", "a merge by any bot", "answers with no time that it can read",
		"ticket ID if the ask kept no title", "checks the records and this machine again", "saasy serve status", "starts no work",
	} {
		if !strings.Contains(help, fact) {
			t.Errorf("serve's help lacks %q:\n%s", fact, help)
		}
	}
}
