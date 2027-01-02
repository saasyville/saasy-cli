package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

const (
	rulesPath   = "/repos/o/api/rules/branches/main"
	mainPath    = "/repos/o/api/git/ref/heads/main"
	commitsPath = "/repos/o/api/git/commits/"
	mergePath   = pulls7 + "/merge"
	saasysBot   = "saasy-app[bot]"
	// prTitle holds the trailer's own words, of another ticket.
	prTitle = `Say "Saasy-Ticket: ex-0000000" in a title`
)

var (
	baseSHA   = strings.Repeat("1", 40)
	headTree  = strings.Repeat("2", 40)
	otherTree = strings.Repeat("3", 40)
)

// mergeWorld is askWorld with everything right for a merge: the approver was
// asked at noon by the host's clock, approved at half past in review 3001, and
// it is one o'clock there. Its host takes a merge as made, whose commit is
// then made. before and after run around the daemon's call for one, and
// askedOf after an ask for a review.
type mergeWorld struct {
	*askWorld
	rule                   string
	before, after, askedOf func()
}

// mergeHost is the real adapter, which these tests give a token, with the rule
// and the login as an App has them.
type mergeHost struct {
	*codehost.GitHub
	w *mergeWorld
}

func (h mergeHost) Identity(ctx context.Context, repo codehost.Repo) (codehost.Identity, error) {
	id, err := h.GitHub.Identity(ctx, repo)
	if err == nil {
		id.Login += "[bot]"
	}
	return id, err
}

func (h mergeHost) CheckRule(ctx context.Context, repo codehost.Repo, branch string) (codehost.Rule, error) {
	rule, err := h.GitHub.CheckRule(ctx, repo, branch)
	rule.State = h.w.rule
	return rule, err
}

func (h mergeHost) RequestReview(ctx context.Context, repo codehost.Repo, number int, login string) (time.Time, error) {
	at, err := h.GitHub.RequestReview(ctx, repo, number, login)
	h.w.askedOf()
	return at, err
}

func (h mergeHost) Merge(ctx context.Context, repo codehost.Repo, number int, s codehost.Squash) error {
	h.w.before()
	if err := ctx.Err(); err != nil {
		return err
	}
	err := h.GitHub.Merge(ctx, repo, number, s)
	h.w.after()
	return err
}

// unaskedMergeWorld is mergeWorld before the approver was asked.
func unaskedMergeWorld(t *testing.T) *mergeWorld {
	t.Helper()
	nothing := func() {}
	w := &mergeWorld{askWorld: newAskWorld(t), rule: codehost.RuleHeld, before: nothing, after: nothing, askedOf: nothing}
	hostFor := w.s.o.HostFor
	w.s.o.HostFor = func(name string, entry config.Host) (codehost.Host, error) {
		h, err := hostFor(name, entry)
		if err != nil {
			return nil, err
		}
		return mergeHost{h.(*codehost.GitHub), w}, nil
	}
	w.edit(pollRunA, func(r *ticket.RunRecord) { r.BaseCommit = baseSHA })
	w.title = prTitle
	w.gh.set("/user", `{"login":"saasy-app"}`)
	for _, login := range []string{"mayor", "Mayor", "octocat", "stranger"} {
		w.gh.set(permissionPath(login), `{"permission":"read"}`)
	}
	w.gh.set(pulls7, openPR(headSHA, "main", false))
	w.gh.set(rulesPath, `[{"type":"pull_request","parameters":{"required_approving_review_count":1}},{"type":"non_fast_forward"}]`)
	w.main(baseSHA)
	w.commit(headSHA, headTree, thirdSHA)
	w.commit(mergeSHA, headTree, baseSHA)
	w.merge = w.takes
	return w
}

func newMergeWorld(t *testing.T) *mergeWorld {
	t.Helper()
	w := unaskedMergeWorld(t)
	w.s.poll(t.Context())
	w.holdsAsk("mayor")
	w.hostClock(noon.Add(time.Hour))
	w.reviews(approval)
	return w
}

// approval is the approver's, which everything else in mergeWorld waits for.
var approval = reviewOf(3001, "mayor", "APPROVED", noon.Add(30*time.Minute), headSHA)

func reviewOf(id int, login, state string, at time.Time, commit string) string {
	r := strings.Replace(reviewJSON(id, login, state, "00:00"), "2026-10-12T00:00:00Z", at.Format(time.RFC3339), 1)
	return strings.Replace(r, headSHA, commit, 1)
}

func openPR(head, base string, draft bool) string { return openPRTitled(prTitle, head, base, draft) }

func openPRTitled(title, head, base string, draft bool) string {
	open := pullJSON(7, "open", false, fmt.Sprintf(`,"title":%s,"draft":%v`, jsonText(title), draft))
	return strings.NewReplacer(headSHA, head, `"base":{`, `"base":{"ref":`+jsonText(base)+`,`).Replace(open)
}

// mergedPR names nobody as the merger where by is "".
func mergedPR(by string) string {
	merger := "null"
	if by != "" {
		merger = `{"login":` + jsonText(by) + `}`
	}
	return pullJSON(7, "closed", true, `,"merged_at":"2026-10-12T13:00:00Z","merged_by":`+merger)
}

func (w *mergeWorld) reviews(reviews ...string) {
	w.gh.set(reviews7, "["+strings.Join(reviews, ",")+"]")
}

// tooMany are more reviews than saasy reads, the approval the last of those
// it does.
func (w *mergeWorld) tooMany() {
	full := append(slices.Repeat([]string{reviewOf(2001, "stranger", "COMMENTED", noon, headSHA)}, 99), approval)
	w.reviews(full...)
	w.gh.set(pulls7+"/reviews?page=2&per_page=100", "["+strings.Join(full, ",")+"]")
}

func (w *mergeWorld) main(commit string) {
	w.gh.set(mainPath, `{"ref":"refs/heads/main","object":{"type":"commit","sha":"`+commit+`"}}`)
}

func (w *mergeWorld) commit(id, tree string, parents ...string) {
	of := []map[string]string{}
	for _, p := range parents {
		of = append(of, map[string]string{"sha": p})
	}
	raw, err := json.Marshal(of)
	if err != nil {
		w.t.Fatal(err)
	}
	w.gh.set(commitsPath+id, fmt.Sprintf(`{"sha":%q,"tree":{"sha":%q},"parents":%s}`, id, tree, raw))
}

// takes answers an ask for a merge as the host does once it has made it.
func (w *mergeWorld) takes(rw http.ResponseWriter) {
	w.gh.set(pulls7, mergedPR(saasysBot))
	io.WriteString(rw, `{"sha":"`+mergeSHA+`","merged":true}`)
}

// anotherDaemon is one started now, which remembers nothing.
func (w *mergeWorld) anotherDaemon() { w.s.polls = poller{hosts: w.s.polls.hosts} }

// merges are the asks for a merge the host was sent.
func (w *mergeWorld) merges() []map[string]string {
	w.t.Helper()
	out := []map[string]string{}
	for _, a := range w.gh.Asked() {
		if a.Method != http.MethodPut {
			continue
		}
		var body map[string]string
		if err := json.Unmarshal(a.Body, &body); err != nil || a.Path != mergePath {
			w.t.Fatalf("the host was sent %s with %s", a.Path, a.Body)
		}
		out = append(out, body)
	}
	return out
}

// architectsClone takes the Architect's records as a tick does, where there
// is a clone. These records are no repository, so one that is there cannot be
// taken.
func (w *mergeWorld) architectsClone(there bool) {
	w.t.Helper()
	clone := w.p.ArchitectRecords("p")
	err := os.RemoveAll(clone)
	if there {
		err = os.MkdirAll(filepath.Join(clone, ".git"), 0o755)
	}
	if err != nil {
		w.t.Fatal(err)
	}
	w.s.takeArchitectRecords(w.t.Context())
}

func (w *mergeWorld) paused() *ticket.ProjectPause {
	w.t.Helper()
	p, err := w.svc.Store.ReadPause()
	if err != nil {
		w.t.Fatal(err)
	}
	return p
}

// aboutToMerge is mergeWorld's own, by the approval of review 3001.
func (w *mergeWorld) aboutToMerge() ticket.Merge {
	return ticket.Merge{Word: w.word, Head: headSHA, Base: baseSHA, Approval: "3001", Login: "mayor"}
}

// isMerged fails the test unless the ticket ended as in the plain case: merged
// by asks asks, what was asked for written once and before the end, by review
// 3001 alone, its merge checked, and the project not paused.
func (w *mergeWorld) isMerged(asks int) {
	w.t.Helper()
	const about = "about to ask the host to squash"
	tk, said, want := w.ticket(w.id), w.said(), w.aboutToMerge()
	wrote := slices.IndexFunc(said, func(s string) bool { return strings.Contains(s, about) })
	last := tk.Comments[len(tk.Comments)-1].Text
	if tk.Merge != nil && strings.EqualFold(tk.Merge.Login, want.Login) {
		want.Login = tk.Merge.Login
	}
	if tk.Status != ticket.StatusDone || tk.Merge == nil || *tk.Merge != want ||
		!hasAll(last, "merged as `"+mergeSHA+"` by `"+saasysBot+"`", "as saasy was about to ask", baseSHA, headSHA) {
		w.t.Fatalf("at %s with merge %+v, want %+v, its last comment %q\n%s", tk.Status, tk.Merge, want, last, w.logged.String())
	}
	if n := strings.Count(strings.Join(said, "\n"), about); n != 1 || !hasAll(said[wrote], headSHA, baseSHA, "review `3001`") {
		w.t.Errorf("what was to be merged was said %d times: %q", n, said)
	}
	if got := w.merges(); len(got) != asks {
		w.t.Errorf("the host was asked for %d merges, want %d", len(got), asks)
	}
	if p := w.paused(); p != nil {
		w.t.Errorf("the project is paused: %+v", p)
	}
}

// Once the approver has approved, the daemon asks the host for each fact that
// a merge is held to, main last, writes what it merges, reads main again, asks
// for the squash at the head with the title, the number, and the two trailers
// alone, and ends the ticket in the same tick.
func TestAnApprovedPullRequestIsMergedAndItsTicketIsDoneInOneTick(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	var written *ticket.Merge
	w.before = func() { written = w.ticket(w.id).Merge }
	from := len(w.gh.Asked())
	w.later(pollEvery)
	w.isMerged(1)
	if written == nil || *written != w.aboutToMerge() {
		t.Errorf("at the ask for the merge the ticket held %+v", written)
	}
	asked := w.gh.paths(from)
	at := slices.Index(asked, mergePath)
	if want := []string{reviews7, pulls7, rulesPath, mainPath, mainPath, mergePath, pulls7}; at < 5 || !slices.Equal(asked[at-5:at+2], want) {
		t.Errorf("the host was asked %q; want in it %q", asked, want)
	}
	want := map[string]string{"sha": headSHA, "merge_method": "squash", "commit_title": prTitle + " (#7)",
		"commit_message": "Saasy-Ticket: " + w.id + "\nCo-authored-by: " + run.AuthorName("b") + " <" + run.AuthorEmail("b") + ">"}
	if got := w.merges()[0]; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the merge asked for is %q, want %q", got, want)
	}
	rec, err := w.svc.Store.ReadRun(pollRunA)
	if err != nil || rec.Status != ticket.StatusDone || rec.MergedCommit != mergeSHA || rec.MergedHead != headSHA {
		t.Errorf("the run's record: %+v, %v", rec, err)
	}
}

// Each condition that does not hold keeps an approved pull request from being
// merged. One that lasts is said once on the ticket over three polls, and one
// that the next ask may end in the log alone. Once it holds the merge is made.
func TestEachConditionOfAMergeHoldsItBack(t *testing.T) {
	t.Parallel()
	pr := func(head, base string, draft bool) func(w *mergeWorld) {
		return func(w *mergeWorld) { w.gh.set(pulls7, openPR(head, base, draft)) }
	}
	right := pr(headSHA, "main", false)
	rule := func(state string) func(w *mergeWorld) { return func(w *mergeWorld) { w.rule = state } }
	young := reviewOf(3002, "stranger", "COMMENTED", noon.Add(time.Hour-30*time.Second), headSHA)
	for _, c := range []struct {
		name       string
		wait       ticket.MergeWait
		hold, lift func(w *mergeWorld)
		facts      []string
		logged     string
	}{
		{"into another branch", ticket.WaitAnotherBase, pr(headSHA, "develop", false), right, []string{"nothing is merged", "into develop", "into main alone"}, ""},
		{"a draft", ticket.WaitDraft, pr(headSHA, "main", true), right, []string{"nothing is merged", "a draft"}, ""},
		{"no rule that asks for an approval", ticket.WaitNoRule, rule(codehost.RuleNotHeld), rule(codehost.RuleHeld), []string{"no rule on main of o/api that asks for an approval"}, ""},
		{"a rule that the host does not show", ticket.WaitRuleNotKnown, rule(codehost.RuleNotConfirmed), rule(codehost.RuleHeld), []string{"did not say which rules main of o/api holds"}, ""},
		{"main moved", ticket.WaitMainMoved, func(w *mergeWorld) { w.main(otherSHA) }, func(w *mergeWorld) { w.main(baseSHA) }, []string{"main stands at eeeeeeeeee", "judged the work against 1111111111", "merges this one by hand"}, ""},
		{"the project paused", ticket.WaitProjectPaused, func(w *mergeWorld) { w.pause() }, func(w *mergeWorld) { w.unpause() }, []string{"nothing is merged", "the project is paused"}, ""},
		{"its Builder paused", ticket.WaitBuilderPaused, func(w *mergeWorld) {
			if err := run.SetPause(w.p, "p", run.Pause{Builder: "b", By: "tester", At: noon}); err != nil {
				w.t.Fatal(err)
			}
		}, func(w *mergeWorld) {
			if _, err := run.ClearPause(w.p, "p", "b"); err != nil {
				w.t.Fatal(err)
			}
		}, []string{"nothing is merged", "Builder b is paused"}, ""},
		{"a gate that did not pass", ticket.WaitGateNotPassed, func(w *mergeWorld) {
			w.edit(pollRunA, func(r *ticket.RunRecord) {
				r.Gate = append(r.Gate, ticket.GateResult{Check: "lint", Mend: ticket.MendWork})
			})
		}, func(w *mergeWorld) { w.edit(pollRunA, gatePassed) }, []string{"nothing is merged", "did not pass"}, ""},
		{"a request for changes not posted", ticket.WaitRequestNotPosted, func(w *mergeWorld) { w.request("rq-00000000000000a1") }, func(w *mergeWorld) {
			w.hand(func(x *ticket.Ticket) { x.ReviewRequest = nil })
		}, []string{"nothing is merged", "rq-00000000000000a1"}, ""},
		{"a request for changes that the word does not name", ticket.WaitAnotherRequest, func(w *mergeWorld) { w.unseen("rq-00000000000000a1") }, func(w *mergeWorld) {
			w.hand(func(x *ticket.Ticket) { x.ReviewRequest = nil })
		}, []string{"stale", "rq-00000000000000a1"}, ""},
		{"a later round", ticket.WaitAnotherRound, func(w *mergeWorld) { w.round(2) }, func(w *mergeWorld) { w.round(1) }, []string{"stale", "nothing is merged by it", "round 2"}, ""},
		{"another verified commit", ticket.WaitAnotherCommit, func(w *mergeWorld) { w.verified(otherSHA) }, func(w *mergeWorld) { w.verified(headSHA) }, []string{"stale", "eeeeeeeeee"}, ""},
		{"another head", ticket.WaitAnotherHead, pr(otherSHA, "main", false), right, []string{"stale", "another"}, ""},
		{"no approver named any more", ticket.WaitNoApprover, func(w *mergeWorld) { w.charter.MergeQueue = charter.MergeQueue{} }, func(w *mergeWorld) { w.charter.MergeQueue.Approver = "mayor" }, []string{"nothing is merged", "no [merge_queue]"}, ""},
		{"a person's own token", ticket.WaitTokenMode, func(w *mergeWorld) { w.writeHosts(tokenHost) }, func(w *mergeWorld) { w.writeHosts(appHost) }, []string{"nothing is merged", "a person's own token now", `"app"`}, ""},
		{"the Architect's records not taken", ticket.WaitNotTaken, func(w *mergeWorld) { w.architectsClone(true) }, func(w *mergeWorld) { w.architectsClone(false) }, []string{"nothing is merged", "could not take what the Architect's session wrote"}, ""},
		{"a host held by its rate limit earlier in the tick", "", func(w *mergeWorld) {
			w.reviews(reviewOf(2001, "stranger", "CHANGES_REQUESTED", noon.Add(-time.Hour), headSHA), approval)
			w.gh.set(permissionPath("stranger"), `{"permission":"write"}`)
			w.gh.onAsk(func(key string) {
				if key == "/user" {
					w.gh.limitNext(func(rw http.ResponseWriter) { rw.WriteHeader(http.StatusTooManyRequests) })
				}
			})
		}, func(w *mergeWorld) { w.reviews(approval); w.gh.onAsk(nil) }, nil, "asked nothing more in this tick"},
		{"a ticket that is not at in_review", "", func(w *mergeWorld) {
			w.hand(func(x *ticket.Ticket) { x.Status = ticket.StatusChangesRequested })
		}, func(w *mergeWorld) { w.hand(func(x *ticket.Ticket) { x.Status = ticket.StatusInReview }) }, nil, ""},
		{"a run of the ticket going", "", func(w *mergeWorld) {
			w.s.children.add(&child{Builder: "b", Ticket: w.id})
		}, func(w *mergeWorld) { w.s.children = NewChildren() }, nil, "a run of the ticket goes here"},
		{"another's review too young to be judged", "", func(w *mergeWorld) { w.reviews(approval, young) }, func(w *mergeWorld) { w.reviews(approval) }, nil, string(answerYoung)},
		{"reviews that were not judged", "", func(w *mergeWorld) {
			w.reviews(reviewOf(2001, "stranger", "CHANGES_REQUESTED", noon.Add(-time.Hour), headSHA), approval)
			w.gh.set(permissionPath("stranger"), `{"permission":"write"}`)
			w.gh.set("/user", `{}`)
		}, func(w *mergeWorld) {
			w.reviews(approval)
			w.gh.set("/user", `{"login":"saasy-app"}`)
		}, nil, string(answerUnjudged)},
		{"a list longer than saasy reads", "", (*mergeWorld).tooMany, func(w *mergeWorld) { w.reviews(approval) }, nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			c.hold(w)
			for range 3 {
				w.later(pollEvery)
			}
			if got, tk := w.merges(), w.ticket(w.id); len(got) != 0 || tk.Merge != nil {
				t.Fatalf("asked for %q, the ticket's merge %+v", got, tk.Merge)
			}
			if c.wait != "" {
				w.saysOnce(2, c.wait, c.facts...)
			} else if said := w.said(); len(said) != 1 {
				t.Fatalf("the ticket says %q", said)
			}
			if c.logged != "" && countLines(w.logged.String(), "nothing is merged on this answer", c.logged) != 1 {
				t.Errorf("the log does not say %q once:\n%s", c.logged, w.logged.String())
			}
			c.lift(w)
			w.later(pollEvery)
			w.isMerged(1)
		})
	}
}

// Nothing is merged on an answer on which a request for changes was posted, or
// may have been. The log alone says so, and the merge is made once the post is
// known.
func TestNothingIsMergedOnTheAnswerThatPostedARequest(t *testing.T) {
	t.Parallel()
	const requested = "rq-00000000000000a1"
	for came, lost := range map[onAnswer]bool{answerPosted: false, answerUnknown: true} {
		t.Run(string(came), func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			app, more := w.reviewerApp(requested), 1
			if lost {
				app.loses(requested)
				more = 2
			}
			w.later(pollEvery)
			if got, said := w.merges(), w.said(); len(app.sent) != 1 || len(got) != 0 || len(said) != 1 || countLines(w.logged.String(), "nothing is merged on this answer", string(came)) != 1 {
				t.Fatalf("posted %d times, asked for %q, saying %q\n%s", len(app.sent), got, said, w.logged.String())
			}
			for range more {
				w.later(pollEvery)
			}
			w.isMerged(1)
		})
	}
}

// What a merge is held to is looked at again right before it: each fact that
// changes after the poll's own look at the pull request still holds it back.
func TestAFactThatChangesRightBeforeTheMergeHoldsItBack(t *testing.T) {
	t.Parallel()
	pr := func(head, base string, draft bool) func(w *mergeWorld) {
		return func(w *mergeWorld) { w.gh.set(pulls7, openPR(head, base, draft)) }
	}
	for _, c := range []struct {
		name, at string
		change   func(w *mergeWorld)
		wait     ticket.MergeWait
	}{
		{"the head", reviews7, pr(otherSHA, "main", false), ticket.WaitAnotherHead},
		{"the base", reviews7, pr(headSHA, "develop", false), ticket.WaitAnotherBase},
		{"the draft mark", reviews7, pr(headSHA, "main", true), ticket.WaitDraft},
		{"main", rulesPath, func(w *mergeWorld) { w.main(otherSHA) }, ticket.WaitMainMoved},
		{"the ticket's status", mainPath, func(w *mergeWorld) {
			w.hand(func(x *ticket.Ticket) { x.Status = ticket.StatusChangesRequested })
		}, ""},
		{"a pause", mainPath, func(w *mergeWorld) { w.pause() }, ticket.WaitProjectPaused},
		{"the word", mainPath, func(w *mergeWorld) { w.say() }, ""},
		{"the reviews, more now than saasy reads", permissionPath("mayor"), (*mergeWorld).tooMany, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			changed := false
			w.gh.onAsk(func(key string) {
				if key == c.at && !changed {
					changed = true
					c.change(w)
				}
			})
			w.later(pollEvery)
			tk := w.ticket(w.id)
			if got := w.merges(); !changed || len(got) != 0 || tk.Merge != nil {
				t.Fatalf("changed %v, asked for %q, the ticket's merge %+v", changed, got, tk.Merge)
			}
			if tk.MergeAsk.Waits != c.wait {
				t.Errorf("the word waits for %q, want %q", tk.MergeAsk.Waits, c.wait)
			}
		})
	}
}

// A review that came after the poll's own list merges nothing on that answer,
// which the log alone says, and the next ask judges it.
func TestAReviewAfterThoseThatWereJudgedWaitsForTheNextAsk(t *testing.T) {
	t.Parallel()
	for permission, status := range map[string]string{"write": ticket.StatusChangesRequested, "read": ticket.StatusDone} {
		t.Run("by one who holds "+permission, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			w.gh.set(permissionPath("octocat"), `{"permission":"`+permission+`"}`)
			w.gh.onAsk(func(key string) {
				if key == permissionPath("mayor") {
					w.reviews(approval, reviewOf(3002, "octocat", "CHANGES_REQUESTED", noon.Add(40*time.Minute), headSHA))
				}
			})
			w.later(pollEvery)
			tk := w.ticket(w.id)
			if len(w.merges()) != 0 || tk.Merge != nil || tk.MergeAsk.Waits != "" || len(w.said()) != 1 || countLines(w.logged.String(), "nothing is merged on this answer", string(answerLate)) != 1 {
				t.Fatalf("asked for %q, the ticket's merge %+v, saying %q\n%s", w.merges(), tk.Merge, w.said(), w.logged.String())
			}
			w.later(pollEvery)
			if got := w.ticket(w.id).Status; got != status || (len(w.merges()) == 1) != (status == ticket.StatusDone) {
				t.Errorf("at %s, asked for %q; want %s", got, w.merges(), status)
			}
		})
	}
}

// main is read once more after what is merged was written, and one that moved
// since is not merged onto. What was written stays, and is not said again.
func TestMainThatMovesAfterTheWriteIsNotMergedOnto(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	w.s.mergeWrite = func(s *ticket.Service, ctx context.Context, id string, try ticket.MergeTry) (*ticket.Ticket, error) {
		defer w.main(otherSHA)
		return s.WriteMerge(ctx, id, try)
	}
	w.later(pollEvery)
	w.saysOnce(3, ticket.WaitMainMoved, "nothing is merged", "main stands at eeeeeeeeee", "judged the work against 1111111111")
	if tk := w.ticket(w.id); len(w.merges()) != 0 || tk.Merge == nil || *tk.Merge != w.aboutToMerge() {
		t.Fatalf("asked for %q, the ticket's merge %+v", w.merges(), tk.Merge)
	}
	w.s.mergeWrite = nil
	w.main(baseSHA)
	w.later(pollEvery)
	w.isMerged(1)
}

// A merge that is not known to be written at origin is not asked for, and one
// that the Architect's clone may speak against is not either. Both are in the
// log alone, since the next ask looks again.
func TestAMergeThatIsNotWrittenIsNotAskedFor(t *testing.T) {
	t.Parallel()
	for name, refusal := range map[string]error{
		"a push that did not land":                        errors.New("the push did not land"),
		"work in the Architect's clone that is not taken": &ticket.UntakenError{Commits: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			clone := ""
			w.s.mergeWrite = func(_ *ticket.Service, _ context.Context, _ string, try ticket.MergeTry) (*ticket.Ticket, error) {
				clone = try.Clone
				return nil, refusal
			}
			for range 2 {
				w.later(pollEvery)
			}
			if tk := w.ticket(w.id); clone != w.p.ArchitectRecords("p") || len(w.merges()) != 0 || len(w.said()) != 1 || tk.MergeAsk.Waits != "" {
				t.Fatalf("held to the clone %q, asked for %q, saying %q", clone, w.merges(), w.said())
			}
			if log := w.logged.String(); countLines(log, "so nothing is merged", refusal.Error()) != 1 {
				t.Errorf("the log:\n%s", log)
			}
			w.s.mergeWrite = nil
			w.later(pollEvery)
			w.isMerged(1)
		})
	}
}

// The title is the one kept at the ask, with secrets removed before the cut.
func TestTheSquashHasTheTitleOfTheAsk(t *testing.T) {
	t.Parallel()
	const secret, gone = "app-key-of-twenty-chars", "[the GitHub App's key (SAASY_GITHUB_APP_KEY) removed]"
	long := strings.Repeat("a", ticket.MaxAskTitle-10)
	for _, c := range []struct {
		name, asked, now, want string
		keptNone               bool
	}{
		{name: "edited after the ask", asked: "Add a page", now: "Add a back door", want: "Add a page"},
		{name: "an ask that kept none", asked: "Add a page", now: "Add two pages", keptNone: true},
		{name: "nothing visible at the ask", asked: " \t\n", now: "Added later"},
		{name: "two lines and a secret", asked: "Add\n a page with " + secret, now: "Add", want: "Add a page with " + gone},
		{name: "two lines and a secret, now", now: "Add\n a page with " + secret, keptNone: true},
		{name: "a secret where the title is cut", asked: long + secret, now: "Add", want: long + gone[:7] + "..."},
		{name: "longer than is kept", asked: long + strings.Repeat("b", 20), now: "Add", want: long + "bbbbbbb..."},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := unaskedMergeWorld(t)
			w.gh.set(pulls7, openPRTitled(c.asked, headSHA, "main", false))
			w.s.poll(t.Context())
			if kept := w.ticket(w.id).MergeAsk.Title; !c.keptNone && kept != c.want {
				t.Fatalf("the ask kept %q, want %q", kept, c.want)
			}
			if c.keptNone {
				w.hand(func(x *ticket.Ticket) { x.MergeAsk.Title = "" })
			}
			w.gh.set(pulls7, openPRTitled(c.now, headSHA, "main", false))
			w.hostClock(noon.Add(time.Hour))
			w.reviews(approval)
			w.later(pollEvery)
			w.isMerged(1)
			if c.want == "" {
				c.want = w.id
			}
			if got := w.merges()[0]["commit_title"]; got != c.want+" (#7)" {
				t.Errorf("the squash has the title %q, want %q", got, c.want+" (#7)")
			}
		})
	}
}

func TestTheApprovalStaysWithItsAskThroughTheWrite(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"after verdicts", "under lock", "after push"} {
		for _, changed := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/new ask %t", at, changed), func(t *testing.T) {
				t.Parallel()
				w := newMergeWorld(t)
				change := func() {
					w.hand(func(tk *ticket.Ticket) {
						if changed {
							tk.MergeAsk.AskedAt = noon.Add(time.Hour)
						} else {
							tk.MergeAsk.Waits = ticket.WaitDraft
						}
					})
				}
				if at == "after verdicts" {
					w.gh.onAsk(func(key string) {
						if key == rulesPath {
							change()
						}
					})
				} else {
					w.s.mergeWrite = func(s *ticket.Service, ctx context.Context, id string, try ticket.MergeTry) (*ticket.Ticket, error) {
						if at == "under lock" {
							change()
						} else {
							defer change()
						}
						return s.WriteMerge(ctx, id, try)
					}
				}
				w.later(pollEvery)
				if !changed {
					w.isMerged(1)
					return
				}
				tk := w.ticket(w.id)
				if len(w.merges()) != 0 || (tk.Merge != nil) != (at == "after push") || tk.MergeAsk.Waits != "" {
					t.Fatalf("asked for %v, merge %+v, ask %+v", w.merges(), tk.Merge, tk.MergeAsk)
				}
				w.later(pollEvery)
				if w.ticket(w.id).MergeAsk.Waits != ticket.WaitEarlyApproval || len(w.merges()) != 0 {
					t.Fatalf("approval not timed again: %s", w.logged.String())
				}
			})
		}
	}
}

func TestAnUnjudgedReviewCannotGiveOrClearAWait(t *testing.T) {
	t.Parallel()
	for _, wait := range []ticket.MergeWait{"", ticket.WaitDraft} {
		t.Run(string(wait), func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			earlier := reviewOf(3001, "mayor", "APPROVED", noon.Add(20*time.Minute), otherSHA)
			w.reviews(earlier)
			w.hand(func(tk *ticket.Ticket) { tk.MergeAsk.Waits = wait })
			w.gh.onAsk(func(key string) {
				if key == permissionPath("mayor") {
					state := "COMMENTED"
					if wait != "" {
						state = "DISMISSED"
					}
					w.reviews(earlier, reviewOf(3002, "mayor", state, noon.Add(30*time.Minute), headSHA))
				}
			})
			w.later(pollEvery)
			if len(w.merges()) != 0 || len(w.said()) != 1 || w.ticket(w.id).MergeAsk.Waits != wait || countLines(w.logged.String(), string(answerLate)) != 1 {
				t.Fatalf("an unjudged review changed the wait: %q\n%s", w.said(), w.logged.String())
			}
		})
	}
}

func TestAFailedTakeIsSaidEvenWhenMainCannotBeRead(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	w.architectsClone(true)
	w.gh.set(mainPath, "{}")
	w.later(pollEvery)
	w.saysOnce(2, ticket.WaitNotTaken, "could not take")
	if len(w.merges()) > 0 {
		t.Fatal(w.merges())
	}
}

func TestAFailedTakeIsSaidWhenThePollCannotReadThePullRequestOrItsReviews(t *testing.T) {
	t.Parallel()
	for _, path := range []string{pulls7, reviews7} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			w.architectsClone(true)
			w.gh.set(path, "{")
			from := len(w.gh.Asked())
			w.later(pollEvery)
			w.later(pollEvery)
			w.saysOnce(2, ticket.WaitNotTaken, "could not take")
			if !slices.Contains(w.gh.paths(from), path) || len(w.merges()) != 0 || w.ticket(w.id).LastReview != "" {
				t.Fatalf("asked %q, log %s", w.gh.paths(from), w.logged.String())
			}
		})
	}
}

func TestAPauseStillHoldsTheMergeBesideAYoungReview(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	w.pause()
	w.reviews(approval, reviewOf(3002, "stranger", "COMMENTED", noon.Add(time.Hour-30*time.Second), headSHA))
	w.later(pollEvery)
	w.saysOnce(2, ticket.WaitProjectPaused, "project is paused")
	if len(w.merges()) > 0 {
		t.Fatal(w.merges())
	}
}

func TestTheFinalLocalLookPrecedesMainAndStopsTheMerge(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		change func(*mergeWorld)
		wait   ticket.MergeWait
		log    string
	}{
		{"project pause", func(w *mergeWorld) { w.pause() }, ticket.WaitProjectPaused, ""},
		{"Builder pause", func(w *mergeWorld) {
			if err := run.SetPause(w.p, "p", run.Pause{Builder: "b", By: "tester", At: noon}); err != nil {
				w.t.Fatal(err)
			}
		}, ticket.WaitBuilderPaused, ""},
		{"run", func(w *mergeWorld) { w.s.children.add(&child{Builder: "b", Ticket: w.id}) }, "", "a run of the ticket goes here"},
		{"request", func(w *mergeWorld) { w.unseen("rq-" + strings.Repeat("a", 16)) }, ticket.WaitAnotherRequest, ""},
		{"word taken back", func(w *mergeWorld) {
			if _, _, err := w.svc.TakeBackReadyToMerge(w.t.Context(), w.id); err != nil {
				w.t.Fatal(err)
			}
		}, "", "its word"},
		{"unreadable clone", func(w *mergeWorld) {
			clone := w.p.ArchitectRecords("p")
			if err := os.MkdirAll(filepath.Dir(clone), 0o755); err != nil {
				w.t.Fatal(err)
			}
			if err := os.WriteFile(clone, nil, 0o644); err != nil {
				w.t.Fatal(err)
			}
		}, "", "not a repository"},
		{"gate no longer passed", func(w *mergeWorld) {
			w.edit(pollRunA, func(r *ticket.RunRecord) { r.Gate[0].Passed = false })
		}, ticket.WaitGateNotPassed, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			asked := 0
			w.s.mergeWrite = func(s *ticket.Service, ctx context.Context, id string, try ticket.MergeTry) (*ticket.Ticket, error) {
				tk, err := s.WriteMerge(ctx, id, try)
				c.change(w)
				asked = len(w.gh.Asked())
				return tk, err
			}
			w.later(pollEvery)
			tk := w.ticket(w.id)
			if asked == 0 || len(w.gh.Asked()) != asked || tk.Merge == nil || *tk.Merge != w.aboutToMerge() || tk.MergeAsk.Waits != c.wait {
				t.Fatalf("asks after write %v, record %+v, ask %+v\n%s", w.gh.paths(asked), tk.Merge, tk.MergeAsk, w.logged.String())
			}
			if c.wait == "" && (len(w.said()) != 2 || countLines(w.logged.String(), c.log) != 1) {
				t.Errorf("want only the log to say %q: %q\n%s", c.log, w.said(), w.logged.String())
			}
		})
	}
}

func TestThePollNamesWhatCutShortTheMergeWrite(t *testing.T) {
	t.Parallel()
	for _, stop := range []bool{true, false} {
		t.Run(map[bool]string{true: "stop", false: "deadline"}[stop], func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			want, other := "at its bound", "at a stop"
			if stop {
				want, other = other, want
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			w.s.mergeWrite = func(_ *ticket.Service, ctx context.Context, _ string, _ ticket.MergeTry) (*ticket.Ticket, error) {
				if stop {
					cancel()
				}
				<-ctx.Done()
				return nil, ctx.Err()
			}
			w.clk.Advance(pollEvery)
			w.s.poll(ctx)
			line := logLine(w.logged.String(), "the poll ended", w.id)
			if !strings.Contains(line, want) || strings.Contains(line, other) || len(w.merges()) != 0 {
				t.Fatalf("cut write: %q, want %q", line, want)
			}
		})
	}
}

func TestTheFinalLocalLookWaitsForTheRecordsWithinThePoll(t *testing.T) {
	w := newMergeWorld(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	w.s.mergeWrite = func(s *ticket.Service, ctx context.Context, id string, try ticket.MergeTry) (*ticket.Ticket, error) {
		tk, err := s.WriteMerge(ctx, id, try)
		holdRecords(t, s)
		return tk, err
	}
	w.clk.Advance(pollEvery)
	w.s.poll(ctx)
	if ctx.Err() == nil || len(w.merges()) > 0 || w.ticket(w.id).Merge == nil || countLines(w.logged.String(), "waiting for the records") == 0 {
		t.Fatalf("final look with the lock held: %s", w.logged.String())
	}
}

func TestAnApprovalCountsByWhoseItIsAndWhenItWasGiven(t *testing.T) {
	t.Parallel()
	after := func(minutes int) time.Time { return noon.Add(time.Duration(minutes) * time.Minute) }
	for _, c := range []struct {
		name    string
		reviews []string
		merges  bool
		wait    ticket.MergeWait
		facts   []string
	}{
		{name: "another person's", reviews: []string{reviewOf(3001, "octocat", "APPROVED", after(30), headSHA)}},
		{name: "from before the ask", reviews: []string{reviewOf(3001, "mayor", "APPROVED", after(-30), headSHA)}, wait: ticket.WaitEarlyApproval,
			facts: []string{"`mayor`", "review `3001`", "before they were asked by this word", "approve once more", "by hand"}},
		{name: "in the second of the ask", reviews: []string{reviewOf(3001, "mayor", "APPROVED", noon, headSHA)}, wait: ticket.WaitEarlyApproval, facts: []string{"3001"}},
		{name: "of another commit", reviews: []string{reviewOf(3001, "mayor", "APPROVED", after(30), otherSHA)}, wait: ticket.WaitOtherApproval,
			facts: []string{"review `3001`", "of commit eeeeeeeeee", "the word is of aaaaaaaaaa", "by hand"}},
		{name: "of an earlier commit, from before the ask", reviews: []string{reviewOf(3001, "mayor", "APPROVED", after(-30), otherSHA)}},
		{name: "dismissed", reviews: []string{reviewOf(3001, "mayor", "DISMISSED", after(30), headSHA)}},
		{name: "followed by their own request for changes", reviews: []string{approval, reviewOf(3002, "mayor", "CHANGES_REQUESTED", after(40), headSHA)}},
		{name: "followed by their comment", reviews: []string{approval, reviewOf(3002, "mayor", "COMMENTED", after(40), headSHA)}, merges: true},
		{name: "by their login in other letters", reviews: []string{reviewOf(3001, "Mayor", "APPROVED", after(30), headSHA)}, merges: true},
		{name: "given again after one from before the ask", reviews: []string{reviewOf(2999, "mayor", "APPROVED", after(-30), headSHA), approval}, merges: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			w.reviews(c.reviews...)
			w.later(pollEvery)
			if c.merges {
				w.isMerged(1)
				return
			}
			w.later(pollEvery)
			w.later(pollEvery)
			if got := w.merges(); len(got) != 0 || w.ticket(w.id).Status != ticket.StatusInReview {
				t.Fatalf("asked for %q, the ticket at %s", got, w.ticket(w.id).Status)
			}
			if c.wait != "" {
				w.saysOnce(2, c.wait, c.facts...)
			} else if said := w.said(); len(said) != 1 || w.ticket(w.id).MergeAsk.Waits != "" {
				t.Errorf("the ticket says %q of an approval that has not come", said)
			}
		})
	}
}

// The poll's mark may have passed the approval, on an answer that merged
// nothing, and the approval counts still.
func TestAnApprovalThatTheMarkHasPassedIsStillMergedBy(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	w.main(otherSHA)
	w.later(pollEvery)
	if mark := w.ticket(w.id).LastReview; mark != "3001" {
		w.hand(func(x *ticket.Ticket) { x.LastReview = "3001" })
	}
	w.main(baseSHA)
	w.later(pollEvery)
	w.isMerged(1)
}

// Whether an approval came after the ask goes by the host's clock for both,
// however far this machine's is off.
func TestTheApprovalIsHeldToTheAskByTheHostsClock(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name                string
		machineAhead, given time.Duration
		merges              bool
	}{
		{"this machine an hour ahead, and an approval after the ask", time.Hour, 10 * time.Minute, true},
		{"this machine an hour behind, and an approval before the ask", -time.Hour, -10 * time.Minute, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := unaskedMergeWorld(t)
			asked := w.clk.Now().UTC().Add(-c.machineAhead)
			w.hostClock(asked)
			w.s.poll(t.Context())
			w.holdsAsk("mayor")
			w.hostClock(asked.Add(20 * time.Minute))
			w.reviews(reviewOf(3001, "mayor", "APPROVED", asked.Add(c.given), headSHA))
			w.later(pollEvery)
			if c.merges {
				w.isMerged(1)
			} else if w.saysOnce(2, ticket.WaitEarlyApproval); len(w.merges()) != 0 {
				t.Errorf("asked for %q", w.merges())
			}
		})
	}
}

// An ask whose write was lost is made again, and an approval given in between
// came before the ask that the ticket holds.
func TestAnApprovalBetweenALostAskAndTheNextIsSaidToBeEarly(t *testing.T) {
	t.Parallel()
	w := unaskedMergeWorld(t)
	ctx, stop := context.WithCancel(t.Context())
	w.askedOf = stop
	w.s.poll(ctx)
	if w.ticket(w.id).MergeAsk != nil || len(w.asked()) != 1 {
		t.Fatalf("the fixture: asked %q, merge_ask %+v", w.asked(), w.ticket(w.id).MergeAsk)
	}
	w.anotherDaemon()
	w.reviews(reviewOf(3001, "mayor", "APPROVED", noon.Add(10*time.Minute), headSHA))
	w.hostClock(noon.Add(30 * time.Minute))
	w.later(pollEvery)
	w.holdsAsk("mayor")
	w.later(pollEvery)
	w.saysOnce(2, ticket.WaitEarlyApproval, "before they were asked by this word")
	if len(w.asked()) != 2 || len(w.merges()) != 0 {
		t.Errorf("asked %q, and for the merges %q", w.asked(), w.merges())
	}
}

// Wherever the merge is cut short, it is asked for no more than is needed, and
// the ticket ends as in the plain case.
func TestAMergeThatIsCutShortEndsAsThePlainCase(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		set  func(w *mergeWorld, stop func())
		asks int
	}{
		{"an answer that is lost", func(w *mergeWorld, _ func()) {
			w.merge = func(rw http.ResponseWriter) { w.takes(rw); panic(http.ErrAbortHandler) }
		}, 1},
		{"a daemon that stops after the write and before the call", func(w *mergeWorld, stop func()) {
			w.before = func() { stop(); w.before = func() {} }
		}, 1},
		{"a daemon that stops after the call", func(w *mergeWorld, stop func()) { w.after = stop }, 1},
		{"a merge that the host did not take at first", func(w *mergeWorld, _ func()) {
			w.merge = func(rw http.ResponseWriter) { rw.WriteHeader(http.StatusBadGateway); w.merge = w.takes }
		}, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			c.set(w, stop)
			w.clk.Advance(pollEvery)
			w.s.poll(ctx)
			if w.ticket(w.id).Merge == nil {
				t.Fatalf("what was to be merged is not on the ticket:\n%s", w.logged.String())
			}
			w.anotherDaemon()
			w.later(pollEvery)
			w.isMerged(c.asks)
		})
	}
}

// A person may merge while saasy is about to: that ticket is done by their
// merge, with nothing checked, paused, or said of a refusal.
func TestAPersonsMergeInTheMiddleOfSaasysIsTakenAsTheirs(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		set  func(w *mergeWorld)
		asks int
	}{
		"before the last look": {func(w *mergeWorld) {
			w.gh.onAsk(func(key string) {
				if key == reviews7 {
					w.gh.set(pulls7, mergedPR("mayor"))
				}
			})
		}, 0},
		"before the call, which the host refuses": {func(w *mergeWorld) {
			w.merge = func(rw http.ResponseWriter) {
				w.gh.set(pulls7, mergedPR("mayor"))
				rw.WriteHeader(http.StatusMethodNotAllowed)
			}
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			c.set(w)
			w.later(pollEvery)
			tk := w.ticket(w.id)
			if last := tk.Comments[len(tk.Comments)-1].Text; tk.Status != ticket.StatusDone || last != "merged as `"+mergeSHA+"` by `mayor` at `2026-10-12T13:00:00Z`" {
				t.Errorf("at %s, saying %q\n%s", tk.Status, last, w.logged.String())
			}
			if len(w.merges()) != c.asks || w.paused() != nil || tk.MergeAsk.Waits != "" || strings.Contains(strings.Join(w.gh.paths(0), " "), commitsPath) {
				t.Errorf("asked for %d merges, the project's pause %+v, the word waits for %q, the host asked %q", len(w.merges()), w.paused(), tk.MergeAsk.Waits, w.gh.paths(0))
			}
		})
	}
}

func TestAPullRequestClosedAtTheLastLookEndsItsTicketAndIsNotMerged(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	w.gh.onAsk(func(key string) {
		if key == reviews7 {
			w.gh.set(pulls7, pullJSON(7, "closed", false, ""))
		}
	})
	w.later(pollEvery)
	if tk := w.ticket(w.id); tk.Status != ticket.StatusFailed || tk.Merge != nil || len(w.merges()) != 0 || w.paused() != nil {
		t.Errorf("at %s with merge %+v, asked for %q\n%s", tk.Status, tk.Merge, w.merges(), w.logged.String())
	}
}

// A host that does not take the merge is said once by its kind and its status,
// with the pull request as the place that shows why, and is asked again at
// each ask of the pull request. One that gives no answer is not said to have
// refused, since it may have merged.
func TestAHostThatDoesNotTakeTheMergeIsSaidOnceAndAskedAgain(t *testing.T) {
	t.Parallel()
	answers := func(status int, header ...string) func(w *mergeWorld) {
		return func(w *mergeWorld) {
			w.merge = func(rw http.ResponseWriter) {
				for _, h := range header {
					name, value, _ := strings.Cut(h, ": ")
					rw.Header().Set(name, value)
				}
				rw.WriteHeader(status)
				io.WriteString(rw, `{"message":"TEXT-FROM-THE-HOST"}`)
			}
		}
	}
	const refused, unknown = "did not take the merge", "whether it was made is not known"
	for _, c := range []struct {
		name  string
		set   func(w *mergeWorld)
		wait  ticket.MergeWait
		facts []string
		not   string
	}{
		{"405", answers(405), ticket.WaitMergeRefused, []string{refused, "asked for it again", "answered 405."}, unknown},
		{"409", answers(409), ticket.WaitMergeRefused, []string{refused, "asked for it again", "answered 409."}, unknown},
		{"403", answers(403), ticket.WaitMergeRefused, []string{refused, "asked for it again", "answered 403."}, unknown},
		{"403 for a rate limit", answers(403, "X-RateLimit-Remaining: 0"), ticket.WaitMergeRateLimit, []string{refused, "asked for it again", "answered 403 for its rate limit"}, unknown},
		{"503", answers(503), ticket.WaitMergeRefused, []string{refused, "asked for it again", "answered 503."}, unknown},
		{"no answer", func(w *mergeWorld) {
			w.merge = func(http.ResponseWriter) { panic(http.ErrAbortHandler) }
		}, ticket.WaitMergeNoAnswer, []string{unknown, "no answer", "the daemon's log", "looks at the pull request again", "only where it is still open"}, refused},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			c.set(w)
			for range 3 {
				w.later(pollEvery)
			}
			// The ask, what is merged, and the refusal.
			w.saysOnce(3, c.wait, append(c.facts, pollPR)...)
			if len(w.merges()) != 3 || w.ticket(w.id).Status != ticket.StatusInReview || strings.Contains(w.said()[2], c.not) {
				t.Errorf("three polls asked for %d merges, the ticket at %s, saying %q", len(w.merges()), w.ticket(w.id).Status, w.said())
			}
			if log := w.logged.String(); logLine(log, "level=WARN", c.facts[0]) == "" || strings.Contains(log, c.not) || strings.Contains(log, "TEXT-FROM-THE-HOST") {
				t.Errorf("the log:\n%s", log)
			}
			w.merge = w.takes
			w.later(pollEvery)
			w.isMerged(4)
		})
	}
}

// A merge that the host answers for its rate limit holds the host for the rest
// of the tick: nothing more is asked of it, neither this pull request's state
// nor anything of another that may be merged as well.
func TestAThrottledMergeHoldsItsHostForTheRestOfTheTick(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	other := w.inReview("approved too", pollRunB, pollPR8).ID
	w.edit(pollRunB, func(r *ticket.RunRecord) { gatePassed(r); r.BaseCommit = baseSHA })
	w.gh.set(pulls8, strings.ReplaceAll(openPR(headSHA, "main", false), `"number":7`, `"number":8`))
	w.gh.set(pulls8+"/reviews?per_page=100", "["+approval+"]")
	w.gh.set(pulls8+"/comments?per_page=100", `[]`)
	said, err := w.svc.SayReadyToMerge(t.Context(), other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Update(t.Context(), other, "by hand", func(x *ticket.Ticket) error {
		x.MergeAsk = &ticket.MergeAsk{ID: said.MergeReady.ID, Commit: headSHA, Login: "mayor", AskedAt: noon}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w.merge = func(rw http.ResponseWriter) {
		rw.Header().Set("Retry-After", strconv.Itoa(60))
		rw.WriteHeader(http.StatusTooManyRequests)
	}
	from := len(w.gh.Asked())
	w.later(pollEvery)
	// Either of the two may come first.
	asked, first, second := w.gh.paths(from), pulls7, pulls8
	if len(asked) != 0 && strings.HasPrefix(asked[0], pulls8) {
		first, second = pulls8, pulls7
	}
	if len(asked) == 0 || asked[len(asked)-1] != first+"/merge" || slices.ContainsFunc(asked, func(path string) bool { return strings.HasPrefix(path, second) }) {
		t.Errorf("the throttled tick asked %q", asked)
	}
}

// Without its setup nothing of a merge is asked: a word that was asked by, its
// approval there, costs the polls no call, and neither does the look at a
// merged pull request.
func TestWithoutItsSetupNothingOfAMergeIsAsked(t *testing.T) {
	t.Parallel()
	for name, unset := range map[string]func(w *mergeWorld){
		"no approver named": func(w *mergeWorld) { w.charter.MergeQueue = charter.MergeQueue{} },
		"token mode":        func(w *mergeWorld) { w.writeHosts(tokenHost) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newMergeWorld(t)
			unset(w)
			from := len(w.gh.Asked())
			w.later(pollEvery)
			w.later(pollEvery)
			w.gh.set(pulls7, mergedPR("mayor"))
			w.later(pollEvery)
			if got, want := w.gh.paths(from), []string{pulls7, reviews7, permissionPath("mayor"), pulls7 + "/comments?per_page=100", pulls7, reviews7, pulls7}; !slices.Equal(got, want) {
				t.Errorf("the polls asked %q, want %q", got, want)
			}
			if tk := w.ticket(w.id); tk.Status != ticket.StatusDone || w.paused() != nil {
				t.Errorf("at %s, the project's pause %+v", tk.Status, w.paused())
			}
		})
	}
}

// A fact that could not be read is said in the log alone, once, and the merge
// is made once it reads.
func TestAMergeFactThatIsNotReadIsSaidInTheLogAlone(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	w.gh.set(mainPath, `{}`)
	w.later(pollEvery)
	w.later(pollEvery)
	if said := w.said(); len(said) != 1 || len(w.merges()) != 0 {
		t.Fatalf("the ticket says %q, asked for %q", said, w.merges())
	}
	if log := w.logged.String(); countLines(log, "could not be read from the host, so nothing is merged", "main of o/api") != 1 {
		t.Errorf("the log:\n%s", log)
	}
	w.main(baseSHA)
	w.later(pollEvery)
	w.isMerged(1)
}

// The write of what is merged is held to the word as it is under the records'
// lock, so one taken back after the poll's last look merges nothing, and ends
// nothing but that try.
func TestAWordTakenBackBeforeTheWriteMergesNothing(t *testing.T) {
	t.Parallel()
	w := newMergeWorld(t)
	var was ticket.Ticket
	w.s.mergeWrite = func(s *ticket.Service, ctx context.Context, id string, try ticket.MergeTry) (*ticket.Ticket, error) {
		was = *w.ticket(id)
		w.hand(func(x *ticket.Ticket) { x.MergeReady, x.MergeAsk = nil, nil })
		return s.WriteMerge(ctx, id, try)
	}
	w.later(pollEvery)
	if tk := w.ticket(w.id); was.MergeReady == nil || len(w.merges()) != 0 || tk.Merge != nil || tk.Status != ticket.StatusInReview || len(w.said()) != 1 {
		t.Fatalf("the word before the write %+v, asked for %q, the ticket at %s with merge %+v, saying %q", was.MergeReady, w.merges(), tk.Status, tk.Merge, w.said())
	}
	w.s.mergeWrite = nil
	w.hand(func(x *ticket.Ticket) { x.MergeReady, x.MergeAsk = was.MergeReady, was.MergeAsk })
	w.later(pollEvery)
	w.isMerged(1)
}
