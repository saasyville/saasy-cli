package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The poll's tests play GitHub on a host of their own, reached through a pipe
// (testutil.PipeHost), and ask it through the real adapter in token mode, over
// records with no git.

const (
	pollPR  = "https://github.com/o/api/pull/7"
	pollPR8 = "https://github.com/o/api/pull/8"
	pulls7  = "/repos/o/api/pulls/7"
	pulls8  = "/repos/o/api/pulls/8"
	// reviewText is the text of every review the host holds, which reaches
	// neither the log nor the records.
	reviewText = "REVIEW-TEXT-FROM-THE-HOST"
	pollRunA   = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e61"
	pollRunB   = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e62"
	// pollRemote is b's remote in the charter: the repository its pull
	// requests are asked of.
	pollRemote = "git@github.com:o/api.git"
	reviews7   = pulls7 + "/reviews?per_page=100"
)

var (
	headSHA  = strings.Repeat("a", 40)
	mergeSHA = strings.Repeat("b", 40)
)

// fakeGitHub answers each GET by its path and query from answers, 404 for
// one it has none for; each answer carries an entity tag, and a request that
// sends it back is answered 304. limit, when set, answers the next request
// in place of all that, once. asked, when set, is called with each request's
// path and query before it is answered. opened is the branch each pull
// request was opened from, by its path, which an answer naming openedHead
// as its head's branch is given instead, as GitHub answers head.ref.
type fakeGitHub struct {
	*testutil.PipeHost
	mu      sync.Mutex
	answers map[string]string
	opened  map[string]string
	limit   func(w http.ResponseWriter)
	asked   func(key string)
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	g := &fakeGitHub{answers: map[string]string{}, opened: map[string]string{}}
	g.PipeHost = testutil.NewPipeHost(t, g.serve)
	return g
}

func (g *fakeGitHub) set(path, body string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.answers[path] = body
}

// open says the pull request at url was opened from branch, as a run's push
// and OpenPR leave it; a URL that is no pull request's is nothing.
func (g *fakeGitHub) open(url, branch string) {
	repo, n, err := codehost.ParsePullURL(url)
	if err != nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.opened["/repos/"+repo.String()+"/pulls/"+strconv.Itoa(n)] = branch
}

func (g *fakeGitHub) limitNext(limit func(w http.ResponseWriter)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.limit = limit
}

func (g *fakeGitHub) onAsk(asked func(key string)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = asked
}

func (g *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	key := r.URL.EscapedPath()
	if r.URL.RawQuery != "" {
		key += "?" + r.URL.RawQuery
	}
	g.mu.Lock()
	asked := g.asked
	g.mu.Unlock()
	if asked != nil {
		asked(key)
	}
	g.mu.Lock()
	body, ok := g.answers[key]
	if branch, opened := g.opened[key]; opened {
		body = strings.ReplaceAll(body, `"ref":"`+openedHead+`"`, `"ref":`+jsonText(branch))
	}
	limit := g.limit
	g.limit = nil
	g.mu.Unlock()
	switch {
	case limit != nil:
		limit(w)
		return
	case !ok:
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"message":"Not Found"}`)
		return
	}
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256([]byte(body)))
	w.Header().Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	io.WriteString(w, body)
}

// paths are the requests the host was sent from the nth on, each as its
// path and query.
func (g *fakeGitHub) paths(from int) []string {
	var out []string
	for _, a := range g.Asked()[from:] {
		if a.Query != "" {
			a.Path += "?" + a.Query
		}
		out = append(out, a.Path)
	}
	return out
}

// openedHead stands in an answer for the branch its pull request was opened
// from (fakeGitHub.opened).
const openedHead = "OPENED-HEAD"

// pullJSON is pull request n of o/api in state, its head at headSHA on the
// branch it was opened from and its merge commit at mergeSHA, and extra
// members after them.
func pullJSON(n int, state string, merged bool, extra string) string {
	return pullOn(n, openedHead, state, merged, extra)
}

// pullOn is pullJSON with its head on branch. Its base is in o/api, whose ID
// is apiID.
func pullOn(n int, branch, state string, merged bool, extra string) string {
	return fmt.Sprintf(`{"number":%d,"state":%q,"merged":%v,"head":{"sha":%q,"ref":%s},"base":{"repo":{"id":%d}},"merge_commit_sha":%q%s}`, n, state, merged, headSHA, jsonText(branch), apiID, mergeSHA, extra)
}

// apiID is the host's ID of o/api.
const apiID = 1001

// jsonText is s as a JSON string.
func jsonText(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

// reviewJSON is review id by login, submitted at hh:mm on 2026-10-12.
func reviewJSON(id int, login, state, at string) string {
	return fmt.Sprintf(`{"id":%d,"user":{"login":%q},"body":%q,"state":%q,"submitted_at":"2026-10-12T%s:00Z","commit_id":%q}`, id, login, reviewText, state, at, headSHA)
}

// permissionPath is where the host is asked a reviewer's standing.
func permissionPath(login string) string {
	return "/repos/o/api/collaborators/" + login + "/permission"
}

// pollWorld is a daemon over records with no git, whose poll asks the fake
// host through the real adapter in token mode: github.com in the hosts table
// of its config, GH_TOKEN among its secrets, the run's own login
// saasy-runner, and a charter that registers b with o/api as its remote. made
// counts the adapters made; refuse, when set, is what making one answers.
type pollWorld struct {
	t       *testing.T
	p       config.Paths
	svc     *ticket.Service
	s       *server
	clk     *clock
	logged  *lockedLog
	gh      *fakeGitHub
	charter *charter.Charter
	made    int
	refuse  error
}

const tokenHost = "[hosts.\"github.com\"]\nkind = \"github\"\nidentity = \"token\"\n"

func newPollWorld(t *testing.T) *pollWorld {
	t.Helper()
	p, svc := recordsWithoutGit(t)
	s, clk, logged := daemonOver(t, p, svc)
	w := &pollWorld{t: t, p: p, svc: svc, s: s, clk: clk, logged: logged, gh: newFakeGitHub(t)}
	w.writeHosts(tokenHost)
	s.o.Hosts = map[string]config.Host{"github.com": {Kind: config.HostGitHub, Identity: config.IdentityToken}}
	s.polls.hosts = s.o.Hosts
	s.o.Secrets = run.Secrets{Login: "login-token-of-twenty-chars", GitHub: "github-token-of-twenty-chars"}
	s.o.HostFor = func(string, config.Host) (codehost.Host, error) {
		if w.refuse != nil {
			return nil, w.refuse
		}
		w.made++
		c, err := codehost.NewClientThrough(w.gh.Server.URL, "test", w.gh.Dial, w.gh.Roots())
		if err != nil {
			return nil, err
		}
		return &codehost.GitHub{Client: c, Token: s.o.Secrets.GitHub}, nil
	}
	w.charter = &charter.Charter{Project: "p", Commit: strings.Repeat("d", 40), Builders: config.Builders{"b": {Remote: pollRemote}}}
	s.charterOf = func(context.Context) (*charter.Charter, error) { return w.charter, nil }
	w.gh.set("/user", `{"login":"saasy-runner"}`)
	w.gh.set(pulls7+"/comments?per_page=100", `[]`)
	return w
}

// writeHosts writes the machine's config with hosts as its hosts table.
func (w *pollWorld) writeHosts(hosts string) {
	w.t.Helper()
	if err := os.MkdirAll(w.p.ConfigDir(), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(w.p.Config(), []byte("schema_version = 1\n"+hosts), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// inReview files a task of b and writes what its run leaves when it has
// opened its pull request at url from the ticket's branch: its ticket at
// in_review with its record, in the records, and this machine's own copy of
// the record.
func (w *pollWorld) inReview(title, runID, url string) *ticket.Ticket {
	w.t.Helper()
	tk, err := w.svc.Create(w.t.Context(), ticket.Ticket{To: "b", Title: title})
	if err != nil {
		w.t.Fatal(err)
	}
	branch, err := vcs.BranchName("b", tk.ID, title)
	if err != nil {
		w.t.Fatal(err)
	}
	rec := &ticket.RunRecord{RunID: runID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: time.Now(),
		BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}, Branch: branch, VerifiedCommit: headSHA, PRURL: url}}
	if _, err := w.svc.As(config.ActorSaasy, runID).Transition(w.t.Context(), tk.ID, []string{ticket.StatusReady}, ticket.StatusInReview, "Run "+runID+" opened its pull request.", rec); err != nil {
		w.t.Fatal(err)
	}
	keepRecord(w.t, w.p, rec)
	w.gh.open(url, branch)
	return w.ticket(tk.ID)
}

// onOtherMachine writes what a run of ticket id on another machine leaves when it
// has opened its pull request at url from the ticket's branch: the ticket
// moved from ready to in_review with the run's record, started an hour from
// now, in the records alone, since this machine keeps no copy of another's
// run. It is called from the host's goroutine too, so it fails nothing
// itself.
func (w *pollWorld) onOtherMachine(id, runID, url string) error {
	tk, err := w.svc.Store.ReadTicket(id)
	if err != nil {
		return err
	}
	branch, err := vcs.BranchName("b", id, tk.Title)
	if err != nil {
		return err
	}
	rec := &ticket.RunRecord{RunID: runID, Ticket: id, RunEntry: claude, Attempt: ticket.AttemptFirst, Machine: "host-b", StartedAt: time.Now().Add(time.Hour),
		BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}, Branch: branch, VerifiedCommit: headSHA, PRURL: url}}
	if _, err := w.svc.As(config.ActorSaasy, runID).Transition(w.t.Context(), id, []string{ticket.StatusReady}, ticket.StatusInReview, "Run "+runID+" opened its pull request.", rec); err != nil {
		return err
	}
	w.gh.open(url, branch)
	return nil
}

// opened writes what a run of ticket id on this machine leaves when it has
// opened a pull request at url from the ticket's branch, as inReview writes
// it, the ticket's Builder's whoever that is, and returns the branch. The
// host is told nothing of it.
func (w *pollWorld) opened(id, runID, url string) string {
	w.t.Helper()
	tk := w.ticket(id)
	branch, err := vcs.BranchName(tk.To, id, tk.Title)
	if err != nil {
		w.t.Fatal(err)
	}
	rec := &ticket.RunRecord{RunID: runID, Ticket: id, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: time.Now(),
		BuilderPart: ticket.BuilderPart{Builder: tk.To, Gate: []ticket.GateResult{}, Branch: branch, VerifiedCommit: headSHA, PRURL: url}}
	if _, err := w.svc.As(config.ActorSaasy, runID).Transition(w.t.Context(), id, []string{ticket.StatusReady}, ticket.StatusInReview, "Run "+runID+" opened its pull request.", rec); err != nil {
		w.t.Fatal(err)
	}
	keepRecord(w.t, w.p, rec)
	return branch
}

// twoTasks files two tasks of b and returns them in the order of their IDs.
func (w *pollWorld) twoTasks() (first, second *ticket.Ticket) {
	w.t.Helper()
	var tks []*ticket.Ticket
	for _, title := range []string{"one of two", "two of two"} {
		tk, err := w.svc.Create(w.t.Context(), ticket.Ticket{To: "b", Title: title})
		if err != nil {
			w.t.Fatal(err)
		}
		tks = append(tks, tk)
	}
	slices.SortFunc(tks, func(a, b *ticket.Ticket) int { return strings.Compare(a.ID, b.ID) })
	return tks[0], tks[1]
}

// withRepo is a pull request's answer with its head's repository as repo, as
// raw JSON.
func withRepo(answer, repo string) string {
	return strings.Replace(answer, `"ref":`, `"repo":`+repo+`,"ref":`, 1)
}

// logLine is the first line of the log that holds every one of parts, or "".
func logLine(log string, parts ...string) string {
	for _, l := range strings.Split(log, "\n") {
		if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(l, p) }) {
			return l
		}
	}
	return ""
}

func (w *pollWorld) ticket(id string) *ticket.Ticket {
	w.t.Helper()
	tk, err := w.svc.Store.ReadTicket(id)
	if err != nil {
		w.t.Fatal(err)
	}
	return tk
}

// later moves the daemon's clock on by d and polls.
func (w *pollWorld) later(d time.Duration) {
	w.clk.Advance(d)
	w.s.poll(w.t.Context())
}

// On a merge, a ticket at in_review or at changes_requested whose pull
// request merged, here by hand before any poll, moves to done as saasy with
// the run, its comment saying the commit, who, and when, and the run's record
// written with it, at done, merged_commit set. The tick polls with the
// project paused, since a merge is a fact about the host and the poll
// launches nothing. No review is asked of a merged pull request, and nothing
// more of a done ticket.
func TestAMergeClosesTheTicket(t *testing.T) {
	w := newPollWorld(t)
	ctx := t.Context()
	byHand := `,"merged_at":"2026-10-12T10:00:00Z","merged_by":{"login":"mayor"}`
	tk := w.inReview("merged", pollRunA, pollPR)
	tk8 := w.inReview("merged after a request for changes", pollRunB, pollPR8)
	if _, err := w.svc.SetStatus(ctx, tk8.ID, ticket.StatusChangesRequested); err != nil {
		t.Fatal(err)
	}
	w.gh.set(pulls7, pullJSON(7, "closed", true, byHand))
	w.gh.set(pulls8, pullJSON(8, "closed", true, byHand))
	if _, err := w.svc.Pause(ctx, "the vendor is down"); err != nil {
		t.Fatal(err)
	}
	w.s.dispatch(ctx)
	if !strings.Contains(w.logged.String(), "the project is paused") {
		t.Errorf("the tick did not reach the pause:\n%s", w.logged.String())
	}

	for id, runID := range map[string]string{tk.ID: pollRunA, tk8.ID: pollRunB} {
		got := w.ticket(id)
		last := got.Comments[len(got.Comments)-1]
		if got.Status != ticket.StatusDone || last.Author != config.ActorSaasy || last.Run != runID ||
			last.Text != "merged as `"+mergeSHA+"` by `mayor` at `2026-10-12T10:00:00Z`" {
			t.Errorf("ticket %s after its merge: %s, %+v\n%s", id, got.Status, last, w.logged.String())
		}
		rec, err := w.svc.Store.ReadRun(runID)
		if err != nil || rec.Status != ticket.StatusDone || rec.MergedCommit != mergeSHA || rec.PRURL == "" || rec.Failure != nil {
			t.Errorf("run %s's record after the merge: %+v, %v", runID, rec, err)
		}
		if !strings.Contains(w.logged.String(), `msg="the pull request was merged; the ticket is done" ticket=`+id) {
			t.Errorf("the merge of %s is not said:\n%s", id, w.logged.String())
		}
	}
	for _, path := range w.gh.paths(0) {
		if strings.Contains(path, "/reviews") {
			t.Errorf("a merged pull request's reviews were asked: %s", path)
		}
	}
	before := len(w.gh.Asked())
	w.later(pollEvery)
	if asked := w.gh.paths(before); len(asked) != 0 {
		t.Errorf("a done ticket's pull request was asked again: %q", asked)
	}
}

// On a close without merging the ticket moves to failed, its run's record
// failed at the stage review, by whom when the host says, and nothing judges
// the failure: no retry, no gate-again owed. In token mode GitHub says who on
// the issue; where it does not, the reason says nothing of it.
func TestAClosedPullRequestFailsTheTicket(t *testing.T) {
	w := newPollWorld(t)
	tk := w.inReview("closed by the Chief", pollRunA, pollPR)
	tk8 := w.inReview("closed, by whom not said", pollRunB, pollPR8)
	w.gh.set(pulls7, pullJSON(7, "closed", false, ""))
	w.gh.set("/repos/o/api/issues/7", `{"number":7,"closed_by":{"login":"mayor"}}`)
	w.gh.set(pulls8, pullJSON(8, "closed", false, ""))
	w.s.poll(t.Context())

	for _, c := range []struct{ id, runID, reason string }{
		{tk.ID, pollRunA, "the pull request was closed without merging by `mayor`"},
		{tk8.ID, pollRunB, "the pull request was closed without merging"},
	} {
		got := w.ticket(c.id)
		last := got.Comments[len(got.Comments)-1]
		if got.Status != ticket.StatusFailed || got.Retries != 0 || last.Author != config.ActorSaasy || last.Run != c.runID ||
			last.Text != "Run "+c.runID+" failed at review on host-a: "+c.reason+"; the Chief returns the ticket by hand" {
			t.Errorf("ticket %s after its close: %s, %d retries, %+v\n%s", c.id, got.Status, got.Retries, last, w.logged.String())
		}
		rec, err := w.svc.Store.ReadRun(c.runID)
		if err != nil || rec.Status != ticket.StatusFailed || rec.Failure == nil || rec.Failure.Stage != run.StageReview || rec.Failure.Reason != c.reason || rec.MergedCommit != "" {
			t.Errorf("run %s's record after the close: %+v, %v", c.runID, rec, err)
		}
	}
	if log := w.logged.String(); strings.Count(log, "the pull request was closed without merging; the ticket is failed") != 2 || strings.Contains(log, "judged=") {
		t.Errorf("the closes, as said:\n%s", log)
	}
	if owed := w.s.owedTickets(); len(owed) != 0 {
		t.Errorf("a gate-again is owed after a close: %v", owed)
	}
}

// A round the machine cut short returns its ticket to changes_requested
// with its record failed and carrying the pull request, which the poll
// watches as any other. Merged, the record is written done with no failure,
// one RunRecord.Validate takes; closed, failed at review with the close's
// failure alone.
func TestThePollWritesFromASentBackRoundsRecord(t *testing.T) {
	w := newPollWorld(t)
	ctx := t.Context()
	sentBack := func(title, first, round, url string) *ticket.Ticket {
		tk := w.inReview(title, first, url)
		if _, err := w.svc.SetStatus(ctx, tk.ID, ticket.StatusChangesRequested); err != nil {
			t.Fatal(err)
		}
		own := w.svc.As(config.ActorSaasy, round)
		was, err := w.svc.Store.ReadRun(first)
		if err != nil {
			t.Fatal(err)
		}
		rec := &ticket.RunRecord{RunID: round, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptRound, StartedAt: time.Now().Add(time.Minute),
			BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}, Branch: was.Branch, Continues: first, Round: 1, ContinuedCommit: headSHA}}
		if _, err := own.ClaimRound(ctx, tk.ID, []string{ticket.StatusChangesRequested}, config.DefaultLimits, 2, 0, "", "round <rounds>", rec); err != nil {
			t.Fatal(err)
		}
		rec.PRURL, rec.SessionEnd, rec.Failure = url, ticket.SessionServer, &ticket.RunFailure{Stage: run.StageSession, Reason: "the vendor ended it. It committed nothing"}
		if _, err := own.TransitionBack(ctx, tk.ID, []string{ticket.StatusClaimed}, ticket.StatusChangesRequested, "Run failed at session.", rec); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	merged := sentBack("a round sent back, then merged", pollRunA, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e63", pollPR)
	closed := sentBack("a round sent back, then closed", pollRunB, "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e64", pollPR8)
	w.gh.set(pulls7, pullJSON(7, "closed", true, `,"merged_at":"2026-10-17T10:00:00Z","merged_by":{"login":"mayor"}`))
	w.gh.set(pulls8, pullJSON(8, "closed", false, ""))
	w.s.poll(ctx)

	if got := w.ticket(merged.ID); got.Status != ticket.StatusDone {
		t.Errorf("the merged ticket is %s\n%s", got.Status, w.logged.String())
	}
	if rec, err := w.svc.Store.ReadRun("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e63"); err != nil || rec.Status != ticket.StatusDone || rec.Failure != nil || rec.MergedCommit != mergeSHA || rec.Validate() != nil {
		t.Errorf("the merged round's record: %+v, %v", rec, err)
	}
	if got := w.ticket(closed.ID); got.Status != ticket.StatusFailed {
		t.Errorf("the closed ticket is %s\n%s", got.Status, w.logged.String())
	}
	if rec, err := w.svc.Store.ReadRun("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e64"); err != nil || rec.Status != ticket.StatusFailed ||
		*rec.Failure != (ticket.RunFailure{Stage: run.StageReview, Reason: "the pull request was closed without merging"}) {
		t.Errorf("the closed round's record: %+v, %v", rec, err)
	}
}

// The end of a run that wrote its ticket in_review in place of its claim, on a
// pull request a person settled during the session the machine ended, is said
// with the pull request and judged nothing of: no retry, no gate-again owed,
// and the vendor hold as it stood, the record no answer. The poll then takes
// the pull request that record names, and settles the ticket from it, the
// merge to done, the record's status the same.
func TestTheSettlesEndJudgesNothingAndThePollSettlesFromItsRecord(t *testing.T) {
	w := newPollWorld(t)
	ctx := t.Context()
	tk := w.inReview("settled during a round", pollRunA, pollPR)
	if _, err := w.svc.Update(ctx, tk.ID, "the machine's return", func(x *ticket.Ticket) error {
		x.Status, x.Rounds, x.ReturnedBy = ticket.StatusReady, 1, pollRunA
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	was, err := w.svc.Store.ReadRun(pollRunA)
	if err != nil {
		t.Fatal(err)
	}
	const settleRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e65"
	rec := &ticket.RunRecord{RunID: settleRun, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptRound, StartedAt: time.Now().Add(time.Minute),
		BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}, Branch: was.Branch, Continues: pollRunA, ContinuedCommit: headSHA, PRURL: pollPR}}
	if _, err := w.svc.As(config.ActorSaasy, settleRun).SettleAtClaim(ctx, tk.ID, "run `"+settleRun+"` found the pull request merged before its claim.", rec); err != nil {
		t.Fatal(err)
	}
	keepRecord(t, w.p, rec)
	// The hold per server: the record's server is its harness's.
	w.s.weigh(vendorRecord(run.StageSession, overloaded))
	standing := w.s.holds.servers[config.ServerAnthropic].Until
	w.s.ended(&child{Ticket: tk.ID, Builder: "b", runID: settleRun, result: &run.Result{RunID: settleRun, Ticket: tk.ID, Status: ticket.StatusInReview, PRURL: pollPR, Settled: true}})
	if log := w.logged.String(); logLine(log, `msg="run ended"`, "run="+settleRun, "status=in_review", "pr="+pollPR) == "" || strings.Contains(log, "judged=") || len(w.s.owedTickets()) != 0 {
		t.Errorf("the settle's end, as said:\n%s", log)
	}
	if h := w.s.holds.servers[config.ServerAnthropic]; h == nil || !h.Until.Equal(standing) || w.s.holds.failures[config.ServerAnthropic] != 1 {
		t.Errorf("the settle's end moved the hold: %+v (was until %s), %d in a row", h, standing, w.s.holds.failures[config.ServerAnthropic])
	}
	if got := w.ticket(tk.ID); got.Status != ticket.StatusInReview || got.Retries != 0 || got.Rounds != 1 {
		t.Errorf("the ticket after the settle's end: %+v", got)
	}

	w.gh.set(pulls7, pullJSON(7, "closed", true, `,"merged_at":"2026-10-21T10:00:00Z","merged_by":{"login":"mayor"}`))
	w.s.poll(ctx)
	got := w.ticket(tk.ID)
	if last := got.Comments[len(got.Comments)-1]; got.Status != ticket.StatusDone || last.Run != settleRun || last.Text != "merged as `"+mergeSHA+"` by `mayor` at `2026-10-21T10:00:00Z`" {
		t.Errorf("the poll after the settle: %s, %+v\n%s", got.Status, last, w.logged.String())
	}
	if written, err := w.svc.Store.ReadRun(settleRun); err != nil || written.Status != ticket.StatusDone || written.MergedCommit != mergeSHA || written.Failure != nil || written.PRURL != pollPR {
		t.Errorf("the settle's record after the merge: %+v, %v", written, err)
	}
}

// Of the reviews the poll reads in a tick, the first after the mark that
// requests changes, from an author GitHub confirms holds write or more, who is
// not the run's own login and is among the Builder's reviewers, here named in
// another case, moves the ticket at in_review to changes_requested, with its
// comment and the mark at it, the review the round answers, in one write,
// which starts the ticket's next round, a ticket at no round counted going to
// round 2. The comment and the log say the round, that the round claims the
// ticket from there, or writes blocked at the limit on the runs of its round,
// and what becomes of a round refused before its claim. The run's own
// login is asked once a tick. A charter that does not read holds the
// judgement, said once, and nothing is written until it reads; since it names
// the one repository the pull request may be asked of, the host is asked
// nothing till then either. Nothing of a review's text is written or said. A
// later request for changes, while the ticket waits, moves nothing and writes
// nothing, and each review after the mark is said once.
func TestAReviewFromSomeoneAllowedAsksForChanges(t *testing.T) {
	w := newPollWorld(t)
	w.charter.Builders["b"] = config.Builder{Remote: pollRemote, Reviewers: []string{"Mayor"}}
	tk := w.inReview("reviewed", pollRunA, pollPR)
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	reviews := []string{reviewJSON(101, "mayor", "COMMENTED", "09:00"), reviewJSON(102, "mayor", "CHANGES_REQUESTED", "09:10"), reviewJSON(103, "mayor", "CHANGES_REQUESTED", "09:20")}
	w.gh.set(pulls7+"/reviews?per_page=100", "["+strings.Join(reviews, ",")+"]")
	w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
	w.s.charterOf = func(context.Context) (*charter.Charter, error) {
		return nil, errors.New("the charter of project p has uncommitted changes")
	}
	w.s.poll(t.Context())
	w.later(pollEvery)
	if got := w.ticket(tk.ID); got.Version != tk.Version || strings.Count(w.logged.String(), "the charter does not read, so no review is judged") != 1 {
		t.Fatalf("under a charter that does not read: %s, version %d (was %d)\n%s", got.Status, got.Version, tk.Version, w.logged.String())
	}
	if asked := w.gh.paths(0); len(asked) != 0 {
		t.Errorf("the host was asked %q under a charter that does not read", asked)
	}
	w.s.charterOf = func(context.Context) (*charter.Charter, error) { return w.charter, nil }
	w.later(pollEvery)

	got := w.ticket(tk.ID)
	last := got.Comments[len(got.Comments)-1]
	want := "review `102` by `mayor` requests changes on `" + headSHA + "` at `2026-10-12T09:10:00Z`, which starts round `2`; the ticket waits at `changes_requested` for its round, which claims it from there, or, with the runs of its round at their limit (`runs_per_round`), writes `blocked` in place of its claim; where the round is refused before its claim, the ticket says why and the round is tried again by itself, until a person's `saasy ticket update " + tk.ID + " --status in_review` or a close ends that"
	if got.Status != ticket.StatusChangesRequested || got.LastReview != "102" || got.Version != tk.Version+1 || got.Rounds != 2 || last.Text != want || last.Author != config.ActorSaasy || last.Run != pollRunA {
		t.Fatalf("after the request for changes: %s, mark %q, version %d (was %d), %+v\n%s", got.Status, got.LastReview, got.Version, tk.Version, last, w.logged.String())
	}
	log := w.logged.String()
	for _, want := range []string{
		`review=101 verdict=commented standing=true author=mayor done="passed over"`,
		`review=102 verdict=changes_requested standing=true author=mayor done="acted on"`,
		`review=103 verdict=changes_requested standing=true author=mayor done="passed over" why="an earlier review moved the ticket to changes_requested"`,
		`msg="a review requests changes and starts the ticket's next round; the ticket waits at changes_requested for it, which claims it from there, or, with the runs of its round at their limit (runs_per_round), writes blocked in place of its claim; where the round is refused before its claim, the ticket says why and the round is tried again by itself, until a person's --status in_review or a close ends that"`,
		`review=102 mark=102 round=2`,
	} {
		if !strings.Contains(log, want) {
			t.Errorf("want %q in the log:\n%s", want, log)
		}
	}
	if n := strings.Count(strings.Join(w.gh.paths(0), " "), "/user"); n != 1 {
		t.Errorf("the run's own login was asked %d times in the one tick that asked the host", n)
	}

	// The host answers the reviews after the mark, 102.
	w.gh.set(pulls7+"/reviews?per_page=100", "["+strings.Join(append(reviews, reviewJSON(104, "mayor", "CHANGES_REQUESTED", "09:30")), ",")+"]")
	w.later(pollEvery)
	w.later(pollEvery)
	again := w.ticket(tk.ID)
	if again.Status != ticket.StatusChangesRequested || again.LastReview != "102" || again.Version != got.Version || len(again.Comments) != len(got.Comments) {
		t.Errorf("after a further request for changes: %s, mark %q, version %d (was %d), %d comments\n%s", again.Status, again.LastReview, again.Version, got.Version, len(again.Comments), w.logged.String())
	}
	log = w.logged.String()
	if n := strings.Count(log, `review=104 verdict=changes_requested standing=true author=mayor done="passed over" why="the ticket is at changes_requested already"`); n != 1 {
		t.Errorf("the further review is said %d times over two polls; want once:\n%s", n, log)
	}
	if n := strings.Count(log, "review=103 "); n != 1 {
		t.Errorf("the review after the one acted on is said %d times; want once:\n%s", n, log)
	}
	raw, err := os.ReadFile(w.svc.Store.TicketPath(tk.ID))
	if err != nil || strings.Contains(string(raw), reviewText) || strings.Contains(w.logged.String(), reviewText) {
		t.Errorf("a review's text was written or said (%v):\n%s\n%s", err, raw, w.logged.String())
	}
}

// None of these sends a Builder back: a request for changes from a login
// with no standing on the repository, from the run's own login with admin
// (named in another case, and among the Builder's reviewers), from a
// maintainer the Builder's reviewers do not name, and an approval and a
// comment from a reviewer allowed are each passed over and said, the login
// of an author with no standing never. No review acts, so the mark moves past
// them all, as it moves up to the one acted on when one does
// (TestTheMarkIsTheReviewTheRoundAnswers), and a poll that reads
// nothing new writes nothing.
func TestAReviewFromAnyoneElseIsPassedOver(t *testing.T) {
	w := newPollWorld(t)
	w.charter.Builders["b"] = config.Builder{Remote: pollRemote, Reviewers: []string{"mayor", "saasy-runner"}}
	tk := w.inReview("passed over", pollRunA, pollPR)
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(pulls7+"/reviews?per_page=100", "["+strings.Join([]string{
		reviewJSON(201, "reader", "CHANGES_REQUESTED", "09:00"),
		reviewJSON(202, "Saasy-Runner", "CHANGES_REQUESTED", "09:10"),
		reviewJSON(203, "maint", "CHANGES_REQUESTED", "09:20"),
		reviewJSON(204, "mayor", "APPROVED", "09:30"),
		reviewJSON(205, "mayor", "COMMENTED", "09:40"),
		reviewJSON(206, "stranger", "CHANGES_REQUESTED", "09:50"),
	}, ",")+"]")
	w.gh.set(permissionPath("reader"), `{"permission":"read"}`)
	w.gh.set(permissionPath("Saasy-Runner"), `{"permission":"admin"}`)
	w.gh.set(permissionPath("maint"), `{"permission":"maintain"}`)
	w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
	w.s.poll(t.Context())

	got := w.ticket(tk.ID)
	if got.Status != ticket.StatusInReview || got.LastReview != "206" || got.Version != tk.Version+1 || len(got.Comments) != len(tk.Comments) {
		t.Fatalf("after reviews that may not send the Builder back: %s, mark %q, version %d (was %d), %d comments\n%s", got.Status, got.LastReview, got.Version, tk.Version, len(got.Comments), w.logged.String())
	}
	log := w.logged.String()
	for _, want := range []string{
		`review=201 verdict=changes_requested standing=false done="passed over" why="the host does not confirm that its author holds write or more on the repository"`,
		`review=202 verdict=changes_requested standing=true author=Saasy-Runner done="passed over" why="its author is the run's own login"`,
		`review=203 verdict=changes_requested standing=true author=maint done="passed over" why="its author is not among the Builder's reviewers"`,
		`review=204 verdict=approved standing=true author=mayor done="passed over" why="it does not request changes"`,
		`review=205 verdict=commented standing=true author=mayor done="passed over" why="it does not request changes"`,
		`review=206 verdict=changes_requested standing=false done="passed over"`,
	} {
		if !strings.Contains(log, want) {
			t.Errorf("want %q in the log:\n%s", want, log)
		}
	}
	for _, unsaid := range []string{"reader", "stranger", reviewText, "acted on"} {
		if strings.Contains(log, unsaid) {
			t.Errorf("the log says %q:\n%s", unsaid, log)
		}
	}
	w.later(pollEvery)
	if again := w.ticket(tk.ID); again.Version != got.Version {
		t.Errorf("a poll that read nothing new wrote the ticket: version %d, was %d", again.Version, got.Version)
	}
}

// The mark is the review the round answers. One read of a request for
// changes by someone allowed and then a comment by anyone moves the ticket to
// changes_requested and the mark to the request, no further. While the ticket
// waits there, a poll moves nothing and writes nothing, and a review after
// the mark is said once over two polls. After the round, the ticket at
// in_review with the mark at the request, the reviews after it are read
// again, passed over, and move the mark.
func TestTheMarkIsTheReviewTheRoundAnswers(t *testing.T) {
	w := newPollWorld(t)
	tk := w.inReview("the review a round answers", pollRunA, pollPR)
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	reviews := []string{reviewJSON(101, "mayor", "CHANGES_REQUESTED", "09:00"), reviewJSON(102, "stranger", "COMMENTED", "09:10")}
	w.gh.set(reviews7, "["+strings.Join(reviews, ",")+"]")
	w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
	w.gh.set(permissionPath("stranger"), `{"permission":"read"}`)
	w.s.poll(t.Context())
	got := w.ticket(tk.ID)
	if got.Status != ticket.StatusChangesRequested || got.LastReview != "101" || got.Version != tk.Version+1 {
		t.Fatalf("after a request for changes and a comment: %s, mark %q, version %d (was %d)\n%s", got.Status, got.LastReview, got.Version, tk.Version, w.logged.String())
	}

	w.gh.set(reviews7, "["+strings.Join(append(reviews, reviewJSON(103, "mayor", "APPROVED", "09:20")), ",")+"]")
	w.later(pollEvery)
	w.later(pollEvery)
	waited := w.ticket(tk.ID)
	if waited.Status != ticket.StatusChangesRequested || waited.LastReview != "101" || waited.Version != got.Version {
		t.Fatalf("polls while the ticket waits: %s, mark %q, version %d (was %d)\n%s", waited.Status, waited.LastReview, waited.Version, got.Version, w.logged.String())
	}
	log := w.logged.String()
	for _, said := range []string{
		`review=102 verdict=commented standing=false done="passed over" why="an earlier review moved the ticket to changes_requested"`,
		`review=103 verdict=approved standing=true author=mayor done="passed over" why="the ticket is at changes_requested already"`,
	} {
		if n := strings.Count(log, said); n != 1 {
			t.Errorf("%q is said %d times over three polls; want once:\n%s", said, n, log)
		}
	}

	if _, err := w.svc.SetStatus(t.Context(), tk.ID, ticket.StatusInReview); err != nil {
		t.Fatal(err)
	}
	w.later(pollEvery)
	after := w.ticket(tk.ID)
	if after.Status != ticket.StatusInReview || after.LastReview != "103" || after.Version != waited.Version+2 {
		t.Errorf("after the round: %s, mark %q, version %d (was %d)\n%s", after.Status, after.LastReview, after.Version, waited.Version, w.logged.String())
	}
	log = w.logged.String()
	for _, said := range []string{
		`review=102 verdict=commented standing=false done="passed over" why="it does not request changes"`,
		`review=103 verdict=approved standing=true author=mayor done="passed over" why="it does not request changes"`,
	} {
		if !strings.Contains(log, said) {
			t.Errorf("after the round, want %q in the log:\n%s", said, log)
		}
	}
}

// A review the host no longer lists does not have the reviews before it
// said again while the ticket waits. Reviews 102 and 103 are said; the next
// list holds 102 and 104 and not 103; 104 is said, and 102 is not said again.
func TestAReviewTheHostListsNoMoreHasNoneBeforeItSaidAgain(t *testing.T) {
	w := newPollWorld(t)
	tk := w.inReview("a review the host lists no more", pollRunA, pollPR)
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
	acted := reviewJSON(101, "mayor", "CHANGES_REQUESTED", "09:00")
	w.gh.set(reviews7, "["+acted+"]")
	w.s.poll(t.Context())
	if got := w.ticket(tk.ID); got.Status != ticket.StatusChangesRequested || got.LastReview != "101" {
		t.Fatalf("after a request for changes: %s, mark %q\n%s", got.Status, got.LastReview, w.logged.String())
	}

	commented := func(id int, at string) string { return reviewJSON(id, "mayor", "COMMENTED", at) }
	w.gh.set(reviews7, "["+strings.Join([]string{acted, commented(102, "09:10"), commented(103, "09:20")}, ",")+"]")
	w.later(pollEvery)
	w.gh.set(reviews7, "["+strings.Join([]string{acted, commented(102, "09:10"), commented(104, "09:30")}, ",")+"]")
	w.later(pollEvery)
	log := w.logged.String()
	for _, id := range []int{102, 103, 104} {
		said := fmt.Sprintf(`review=%d verdict=commented standing=true author=mayor done="passed over" why="the ticket is at changes_requested already"`, id)
		if n := strings.Count(log, said); n != 1 {
			t.Errorf("review %d is said %d times while the ticket waits; want once:\n%s", id, n, log)
		}
	}
}

// How often a host is asked: a pull request is asked at most once in five
// minutes, the second ask conditional on the first answers, which the host
// answers 304. A throttled answer holds every ask of the host for the time it
// names, here less than a tick, and not its five minutes, so that the other
// pull request due in that tick is not asked either; a longer wait is held to
// the next tick.
func TestThePollIsBoundedAndConditional(t *testing.T) {
	w := newPollWorld(t)
	w.inReview("asked", pollRunA, pollPR)
	w.inReview("asked too", pollRunB, pollPR8)
	for _, pulls := range []string{pulls7, pulls8} {
		n, _ := strconv.Atoi(pulls[len(pulls)-1:])
		w.gh.set(pulls, pullJSON(n, "open", false, ""))
		w.gh.set(pulls+"/reviews?per_page=100", `[]`)
	}
	asked := func(from int) []string { return w.gh.paths(from) }
	// Both pull requests and their reviews, in whichever order their
	// tickets' IDs put them.
	both := []string{pulls7, pulls7 + "/reviews?per_page=100", pulls8, pulls8 + "/reviews?per_page=100"}
	same := func(got []string) bool { return slices.Equal(slices.Sorted(slices.Values(got)), both) }
	w.s.poll(t.Context())
	if got := asked(0); !same(got) {
		t.Fatalf("the first ask: %q", got)
	}
	before := len(w.gh.Asked())
	w.later(time.Minute)
	if got := asked(before); len(got) != 0 {
		t.Errorf("a tick a minute on asked %q", got)
	}
	w.later(pollEvery - time.Minute)
	if got := asked(before); !same(got) {
		t.Fatalf("five minutes on: %q", got)
	}
	for _, a := range w.gh.Asked()[before:] {
		if a.Header.Get("If-None-Match") == "" {
			t.Errorf("%s was asked again with no If-None-Match", a.Path)
		}
	}

	w.clk.Advance(pollEvery)
	reset := w.clk.Now().Add(20 * time.Second)
	w.gh.limitNext(func(rw http.ResponseWriter) {
		rw.Header().Set("X-RateLimit-Remaining", "0")
		rw.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		rw.WriteHeader(http.StatusForbidden)
		io.WriteString(rw, `{"message":"API rate limit exceeded"}`)
	})
	before = len(w.gh.Asked())
	w.s.poll(t.Context())
	if got := asked(before); len(got) != 1 {
		t.Fatalf("the throttled tick asked %q; want the one ask the host refused", got)
	}
	if !strings.Contains(w.logged.String(), "the host's rate limit was reached") || !strings.Contains(w.logged.String(), "until="+reset.UTC().Format(time.RFC3339)) {
		t.Errorf("the throttle is not said with its time:\n%s", w.logged.String())
	}
	before = len(w.gh.Asked())
	w.later(10 * time.Second)
	if got := asked(before); len(got) != 0 {
		t.Errorf("a tick within the throttle asked %q", got)
	}
	w.later(10 * time.Second)
	if got := asked(before); !same(got) {
		t.Errorf("once the throttle ran out: %q", got)
	}

	w.clk.Advance(pollEvery)
	w.gh.limitNext(func(rw http.ResponseWriter) {
		rw.Header().Set("Retry-After", "3600")
		rw.WriteHeader(http.StatusTooManyRequests)
	})
	before = len(w.gh.Asked())
	w.s.poll(t.Context())
	w.later(Tick)
	if got := asked(before); len(got) != 1+len(both) {
		t.Errorf("an hour's wait was not held to the next tick: %q", got)
	}
}

// The hosts table is read from the machine's config again at every tick,
// so a host written into it is seen at the next tick with no restart, said by
// name, and its adapter made once and kept while its entry is unchanged. A
// config that does not load is said once, and the last table stands. A host
// changed to a mode whose secret the daemon was not started with is skipped,
// said once with the variable; one whose adapter cannot be made is said once
// and skipped; neither stops the daemon. A pull request on a host the table
// does not name, or at a URL of another shape, is said once and not asked.
func TestTheHostsTableIsReadEachTick(t *testing.T) {
	w := newPollWorld(t)
	gitlab := "[hosts.\"gitlab.example.org\"]\nkind = \"gitlab\"\nidentity = \"token\"\n"
	w.writeHosts(gitlab)
	w.s.o.Hosts = map[string]config.Host{"gitlab.example.org": {Kind: config.HostGitLab, Identity: config.IdentityToken}}
	w.s.polls.hosts = w.s.o.Hosts
	w.inReview("on github.com", pollRunA, pollPR)
	w.inReview("at another shape", pollRunB, "https://example.invalid/pr/7")
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(pulls7+"/reviews?per_page=100", `[]`)
	w.s.poll(t.Context())
	w.later(Tick)
	log := w.logged.String()
	if len(w.gh.Asked()) != 0 || w.made != 0 || strings.Count(log, "on a host the hosts table does not name") != 1 || strings.Count(log, "not at a URL of the one shape") != 1 {
		t.Fatalf("before github.com was in the table: asked %q, %d adapters\n%s", w.gh.paths(0), w.made, log)
	}

	w.writeHosts(gitlab + tokenHost)
	w.later(Tick)
	if got := w.gh.paths(0); len(got) != 2 || w.made != 1 || !strings.Contains(w.logged.String(), `the hosts table changed; the poll goes by it from this tick" added=github.com removed="" changed=""`) {
		t.Fatalf("the tick after github.com was written: asked %q, %d adapters\n%s", got, w.made, w.logged.String())
	}
	w.later(pollEvery)
	if got := w.gh.paths(0); len(got) != 4 || w.made != 1 {
		t.Errorf("the adapter was not kept: asked %q, %d made", got, w.made)
	}

	if err := os.WriteFile(w.p.Config(), []byte("schema_version = 1\n[hosts]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.later(pollEvery)
	w.later(pollEvery)
	if got := w.gh.paths(0); len(got) != 8 || w.made != 1 || strings.Count(w.logged.String(), "the machine's config could not be read") != 1 {
		t.Errorf("under a config that does not load: asked %q, %d made\n%s", got, w.made, w.logged.String())
	}

	w.writeHosts(gitlab + "[hosts.\"github.com\"]\nkind = \"github\"\nidentity = \"app\"\napp_client_id = \"Iv23liTestClient\"\n")
	w.later(pollEvery)
	w.later(pollEvery)
	want := "host `github.com` is a `github` host in `app` mode and needs `SAASY_GITHUB_APP_KEY`, which was not set when the daemon started; restart it with the variable set"
	if got := w.gh.paths(0); len(got) != 8 || w.made != 1 || strings.Count(w.logged.String(), want) != 1 || !strings.Contains(w.logged.String(), "changed=github.com") {
		t.Errorf("a host whose secret the daemon was not started with: asked %q, %d made\n%s", got, w.made, w.logged.String())
	}

	w.refuse = &codehost.ConfigError{Reason: "the adapter is not built"}
	w.writeHosts(gitlab + tokenHost)
	w.later(pollEvery)
	w.later(pollEvery)
	if got := w.gh.paths(0); len(got) != 8 || strings.Count(w.logged.String(), "the adapter is not built") != 1 {
		t.Errorf("a host whose adapter cannot be made: asked %q\n%s", got, w.logged.String())
	}
	w.refuse = nil
	w.later(pollEvery)
	if got := w.gh.paths(0); len(got) != 10 || w.made != 2 {
		t.Errorf("once its adapter could be made: asked %q, %d made\n%s", got, w.made, w.logged.String())
	}
}

// The records, and not this machine's copies, are what the poll reads: a
// ticket's latest run is found in the records' run files, the newest by
// started_at, never in this machine's run directory. A pull request a run
// opened on another machine, which keeps no copy of its record here, is
// watched. A ticket the Chief returned after its pull request was closed, or
// reopened after it merged, and that a later run took up, is not moved by
// the old pull request, which is not asked again.
func TestThePollWatchesTheLatestRunInTheRecords(t *testing.T) {
	t.Run("a run on another machine", func(t *testing.T) {
		w := newPollWorld(t)
		tk, err := w.svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "run on the other machine"})
		if err != nil {
			t.Fatal(err)
		}
		if err := w.onOtherMachine(tk.ID, pollRunB, pollPR8); err != nil {
			t.Fatal(err)
		}
		w.gh.set(pulls8, pullJSON(8, "closed", true, ""))
		w.s.poll(t.Context())
		if got := w.ticket(tk.ID); got.Status != ticket.StatusDone {
			t.Fatalf("a ticket whose pull request another machine's run opened, merged: %s\n%s", got.Status, w.logged.String())
		}
		if rec, err := w.svc.Store.ReadRun(pollRunB); err != nil || rec.Machine != "host-b" || rec.MergedCommit != mergeSHA {
			t.Errorf("the other machine's run's record after the merge: %+v, %v", rec, err)
		}
	})
	for _, c := range []struct {
		name   string
		merged bool
		first  string
	}{
		{"returned after a close", false, ticket.StatusFailed},
		{"reopened after a merge", true, ticket.StatusDone},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newPollWorld(t)
			tk := w.inReview(c.name, pollRunA, pollPR)
			w.gh.set(pulls7, pullJSON(7, "closed", c.merged, ""))
			w.gh.set("/repos/o/api/issues/7", `{"number":7,"closed_by":{"login":"mayor"}}`)
			w.s.poll(t.Context())
			if got := w.ticket(tk.ID); got.Status != c.first {
				t.Fatalf("after the first pull request: %s\n%s", got.Status, w.logged.String())
			}
			if _, err := w.svc.SetStatus(t.Context(), tk.ID, ticket.StatusReady); err != nil {
				t.Fatal(err)
			}
			if err := w.onOtherMachine(tk.ID, pollRunB, pollPR8); err != nil {
				t.Fatal(err)
			}
			w.gh.set(pulls8, pullJSON(8, "open", false, ""))
			w.gh.set(pulls8+"/reviews?per_page=100", `[]`)
			before := len(w.gh.Asked())
			w.later(pollEvery)

			got := w.ticket(tk.ID)
			if last := got.Comments[len(got.Comments)-1]; got.Status != ticket.StatusInReview || last.Run != pollRunB {
				t.Errorf("the ticket the later run took up: %s, %+v\n%s", got.Status, last, w.logged.String())
			}
			if asked := w.gh.paths(before); !slices.Equal(asked, []string{pulls8, pulls8 + "/reviews?per_page=100"}) {
				t.Errorf("asked %q; want the later run's pull request alone", asked)
			}
			if rec, err := w.svc.Store.ReadRun(pollRunA); err != nil || rec.Status != c.first {
				t.Errorf("the earlier run's record: %+v, %v", rec, err)
			}
		})
	}
}

// A stale run moves no ticket: each write of the poll is made only while,
// under the records lock, the ticket stands at the status the poll read and
// the run whose pull request it asked is still its latest by its comments, as
// Retry finds it. A ticket the Chief returned, and that a run on another
// machine took up again while the host was being asked, is left as that run
// left it, by a merge, a close, and a review that asks for changes alike, and
// the log says so once. So is a ticket a person moved by hand while the host
// was asked, with no new run: to ready during the reviews ask, which sets no
// mark, and from in_review to changes_requested during the merge ask, since
// the guard checks the one status the poll read.
func TestAStaleRunMovesNoTicket(t *testing.T) {
	// rerun is the Chief's return of the ticket, and a run on another
	// machine taking it up again.
	rerun := func(w *pollWorld, tk *ticket.Ticket) error {
		if _, err := w.svc.SetStatus(w.t.Context(), tk.ID, ticket.StatusReady); err != nil {
			return err
		}
		return w.onOtherMachine(tk.ID, pollRunB, pollPR8)
	}
	byHand := func(status string) func(*pollWorld, *ticket.Ticket) error {
		return func(w *pollWorld, tk *ticket.Ticket) error {
			_, err := w.svc.SetStatus(w.t.Context(), tk.ID, status)
			return err
		}
	}
	asks := "[" + reviewJSON(102, "mayor", "CHANGES_REQUESTED", "09:10") + "]"
	for _, c := range []struct {
		name, pull, reviews, at string
		meanwhile               func(*pollWorld, *ticket.Ticket) error
		// status is where the ticket is left, writes how many it has had
		// since the poll read it, run the run of its last comment, and said
		// what the line that says it moved on holds.
		status    string
		writes    int
		run, said string
	}{
		{"merged", pullJSON(7, "closed", true, ""), "", pulls7, rerun, ticket.StatusInReview, 2, pollRunB, pollRunB},
		{"closed", pullJSON(7, "closed", false, ""), "", pulls7, rerun, ticket.StatusInReview, 2, pollRunB, pollRunB},
		{"a review that asks for changes", pullJSON(7, "open", false, ""), asks, reviews7, rerun, ticket.StatusInReview, 2, pollRunB, pollRunB},
		{"returned to ready during the reviews ask", pullJSON(7, "open", false, ""), asks, reviews7, byHand(ticket.StatusReady), ticket.StatusReady, 1, pollRunA, "it is ready, not in_review"},
		{"set to changes_requested by hand during the merge ask", pullJSON(7, "closed", true, ""), "", pulls7, byHand(ticket.StatusChangesRequested), ticket.StatusChangesRequested, 1, pollRunA, "it is changes_requested, not in_review"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newPollWorld(t)
			tk := w.inReview(c.name, pollRunA, pollPR)
			w.gh.set(pulls7, c.pull)
			w.gh.set("/repos/o/api/issues/7", `{"number":7,"closed_by":{"login":"mayor"}}`)
			if c.reviews != "" {
				w.gh.set(reviews7, c.reviews)
				w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
			}
			w.gh.set(pulls8, pullJSON(8, "open", false, ""))
			w.gh.set(pulls8+"/reviews?per_page=100", `[]`)
			var once sync.Once
			w.gh.onAsk(func(key string) {
				if key != c.at {
					return
				}
				once.Do(func() {
					if err := c.meanwhile(w, tk); err != nil {
						t.Error(err)
					}
				})
			})
			w.s.poll(t.Context())

			got := w.ticket(tk.ID)
			if last := got.Comments[len(got.Comments)-1]; got.Status != c.status || got.LastReview != "" || got.Version != tk.Version+c.writes || last.Run != c.run {
				t.Errorf("the ticket moved on while its pull request was asked: %s, mark %q, version %d (was %d), %+v\n%s", got.Status, got.LastReview, got.Version, tk.Version, last, w.logged.String())
			}
			if rec, err := w.svc.Store.ReadRun(pollRunA); err != nil || rec.Status != ticket.StatusInReview || rec.MergedCommit != "" || rec.Failure != nil {
				t.Errorf("the earlier run's record: %+v, %v", rec, err)
			}
			w.later(pollEvery)
			log := w.logged.String()
			if n := strings.Count(log, "the ticket moved on since its pull request was read"); n != 1 || logLine(log, "the ticket moved on since its pull request was read", "ticket="+tk.ID, c.said) == "" {
				t.Errorf("the ticket that moved on, said %d times:\n%s", n, log)
			}
		})
	}
}

// A record is text a person can edit, so a pull request whose URL names any
// repository but the one the Builder's remote in the charter names, here
// another of the same host, is said once, by the ticket and both
// repositories, and the host is asked nothing about it. Its adapter is made
// before the charter is read, once, and kept: the making asks the host
// nothing.
func TestAPullRequestOfAnotherRepositoryIsNotAsked(t *testing.T) {
	for _, url := range []string{"https://github.com/o/other/pull/7", "https://github.com/x/api/pull/7"} {
		t.Run(url, func(t *testing.T) {
			w := newPollWorld(t)
			tk := w.inReview("another repository", pollRunA, url)
			w.s.poll(t.Context())
			w.later(pollEvery)
			w.later(pollEvery)
			log := w.logged.String()
			if asked := w.gh.paths(0); len(asked) != 0 || w.made != 1 {
				t.Errorf("asked %q, %d adapters made", asked, w.made)
			}
			if strings.Count(log, "is not on its Builder's repository") != 1 || logLine(log, "is not on its Builder's repository", "ticket="+tk.ID, "builder b's remote is github.com/o/api") == "" {
				t.Errorf("the pull request of another repository is not said once:\n%s", log)
			}
			if got := w.ticket(tk.ID); got.Version != tk.Version {
				t.Errorf("the ticket was written: version %d, was %d", got.Version, tk.Version)
			}
		})
	}
}

// The head's branch is the ticket's own: the poll holds the head branch the
// host answers for a ticket's pull request to the ticket's own,
// agent/<builder>/<ticket> with or without a slug under the ticket's own
// Builder, and to the latest record's branch: the host's fact against every
// writer of the records. A pull request whose head is another ticket's branch,
// another Builder's branch of the ticket, or a branch of the ticket from
// another title than the record's, is left alone whatever the host says of it,
// merged, closed, or open with a request for changes: the ticket and its
// record are not written, its mark is untouched, and no review is read. It is
// said once by ticket over three asks, naming the head and the record's
// branch, and the head through the one-line filter, which the terminal's
// handler, logged through here, does not apply. Once the head is the record's
// branch, the answer is acted on.
func TestThePollHoldsTheHeadBranch(t *testing.T) {
	const held = "has a head the host's answer does not show to be the ticket's own branch in the pull request's own repository, and the ticket is left as it stands"
	rlo := string(rune(0x202e))
	for _, c := range []struct {
		name string
		// head is the branch the host answers as the head of the pull request
		// of tk, whose record's branch is branch.
		head func(w *pollWorld, tk *ticket.Ticket, branch string) string
	}{
		{"another ticket's branch", func(w *pollWorld, _ *ticket.Ticket, _ string) string {
			other, err := w.svc.Create(w.t.Context(), ticket.Ticket{To: "b", Title: "another ticket"})
			if err != nil {
				w.t.Fatal(err)
			}
			return "agent/b/" + other.ID + "-another-ticket"
		}},
		{"another Builder's branch of the ticket", func(_ *pollWorld, _ *ticket.Ticket, branch string) string {
			return strings.Replace(branch, "agent/b/", "agent/c/", 1)
		}},
		{"a branch of the ticket from another title", func(_ *pollWorld, tk *ticket.Ticket, _ string) string {
			return "agent/b/" + tk.ID + "-an-older-title"
		}},
		{"a head with an escape and an override", func(_ *pollWorld, _ *ticket.Ticket, branch string) string {
			return branch + "-\x1b[2J" + rlo
		}},
	} {
		for _, a := range []struct {
			was, state string
			merged     bool
		}{{"merged", "closed", true}, {"closed", "closed", false}, {"open", "open", false}} {
			t.Run(c.name+", "+a.was, func(t *testing.T) {
				w := newPollWorld(t)
				w.s.log = slog.New(cli.NewLogHandler(w.logged, slog.LevelInfo))
				tk := w.inReview("held to its branch", pollRunA, pollPR)
				if _, err := w.svc.As(config.ActorSaasy, pollRunA).MarkReviews(t.Context(), tk.ID, ticket.StatusInReview, "", "999", "", 2, "", ""); err != nil {
					t.Fatal(err)
				}
				tk = w.ticket(tk.ID)
				rec, err := w.svc.Store.ReadRun(pollRunA)
				if err != nil {
					t.Fatal(err)
				}
				head := c.head(w, tk, rec.Branch)
				w.gh.set(pulls7, pullOn(7, head, a.state, a.merged, ""))
				w.gh.set("/repos/o/api/issues/7", `{"number":7,"closed_by":{"login":"mayor"}}`)
				w.gh.set(reviews7, "["+reviewJSON(101, "mayor", "CHANGES_REQUESTED", "09:10")+"]")
				w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
				w.s.poll(t.Context())
				w.later(pollEvery)
				w.later(pollEvery)

				log, asked := w.logged.String(), w.gh.paths(0)
				if got := w.ticket(tk.ID); got.Version != tk.Version || got.Status != ticket.StatusInReview || got.LastReview != "999" {
					t.Errorf("the ticket was moved: %s, mark %q, version %d (was %d)\n%s", got.Status, got.LastReview, got.Version, tk.Version, log)
				}
				if after, err := w.svc.Store.ReadRun(pollRunA); err != nil || after.Status != ticket.StatusInReview || after.MergedCommit != "" || after.Failure != nil {
					t.Errorf("the run's record was written: %+v, %v", after, err)
				}
				if n := slices.IndexFunc(asked, func(p string) bool { return p != pulls7 && p != "/repos/o/api/issues/7" }); n >= 0 || strings.Count(strings.Join(asked, " "), pulls7+" ") < 2 {
					t.Errorf("asked %q; want the pull request alone at each ask", asked)
				}
				said := run.Printable(vcs.Printable(head, 120))
				if n := strings.Count(log, held); n != 1 || logLine(log, held, "ticket="+tk.ID, "as branch "+said+",", "the latest record's branch is "+rec.Branch) == "" {
					t.Errorf("said %d times; want once, by the ticket, naming the head and the record's branch:\n%s", n, log)
				}
				// Raw, or as the handler's quoting escapes them.
				for _, unsaid := range []string{"\x1b", rlo, strconv.QuoteToASCII("\x1b"), strconv.QuoteToASCII(rlo)} {
					if strings.Contains(log, strings.Trim(unsaid, `"`)) {
						t.Errorf("the head is not said through the one-line filter: %q is in the log\n%s", unsaid, log)
					}
				}

				w.gh.set(pulls7, pullOn(7, rec.Branch, a.state, a.merged, ""))
				w.later(pollEvery)
				if got := w.ticket(tk.ID); got.Version == tk.Version {
					t.Errorf("once the head is the record's branch, the answer is not acted on: %s\n%s", got.Status, w.logged.String())
				}
			})
		}
	}
}

// The poll holds the repository the host answers the head's branch in to the
// pull request's own by the host's ID of each. A fork's head on the ticket's
// own branch, another ID, is left alone whatever the host says of it, merged,
// closed, or open with a request for changes: the ticket and its record are
// not written, no review is read, and it is said once by ticket over three
// asks, as another repository than the pull request's own, naming the fork
// through the one-line filter, which the terminal's handler, logged through
// here, does not apply. A head in the pull request's own repository, named in
// another case or by a name other than the record's URL's, as one renamed or
// transferred since is, and one whose repository the host answers as null,
// deleted, on the ticket's own branch, are acted on.
func TestThePollHoldsTheHeadsRepository(t *testing.T) {
	const held = "has a head the host's answer does not show to be the ticket's own branch in the pull request's own repository, and the ticket is left as it stands"
	for _, c := range []struct {
		name, repo string
		held       bool
	}{
		{"a fork's", `{"id":2002,"full_name":"some\u001b[2Jone/api"}`, true},
		{"its own in another case", `{"id":1001,"full_name":"O/API"}`, false},
		{"its own, renamed since the record was written", `{"id":1001,"full_name":"elsewhere/api-renamed"}`, false},
		{"one deleted", `null`, false},
	} {
		for _, a := range []struct {
			was, state string
			merged     bool
			to         string
		}{
			{"merged", "closed", true, ticket.StatusDone},
			{"closed", "closed", false, ticket.StatusFailed},
			{"open", "open", false, ticket.StatusChangesRequested},
		} {
			t.Run(c.name+", "+a.was, func(t *testing.T) {
				w := newPollWorld(t)
				w.s.log = slog.New(cli.NewLogHandler(w.logged, slog.LevelInfo))
				tk := w.inReview("held to its repository", pollRunA, pollPR)
				rec, err := w.svc.Store.ReadRun(pollRunA)
				if err != nil {
					t.Fatal(err)
				}
				w.gh.set(pulls7, withRepo(pullOn(7, rec.Branch, a.state, a.merged, ""), c.repo))
				w.gh.set("/repos/o/api/issues/7", `{"number":7,"closed_by":{"login":"mayor"}}`)
				w.gh.set(reviews7, "["+reviewJSON(101, "mayor", "CHANGES_REQUESTED", "09:10")+"]")
				w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
				w.s.poll(t.Context())
				if !c.held {
					if got := w.ticket(tk.ID); got.Status != a.to {
						t.Errorf("the answer is not acted on: %s\n%s", got.Status, w.logged.String())
					}
					return
				}
				w.later(pollEvery)
				w.later(pollEvery)
				log, asked := w.logged.String(), w.gh.paths(0)
				if got := w.ticket(tk.ID); got.Version != tk.Version || got.Status != ticket.StatusInReview {
					t.Errorf("the ticket was moved: %s, version %d (was %d)\n%s", got.Status, got.Version, tk.Version, log)
				}
				if after, err := w.svc.Store.ReadRun(pollRunA); err != nil || after.Status != ticket.StatusInReview || after.MergedCommit != "" || after.Failure != nil {
					t.Errorf("the run's record was written: %+v, %v", after, err)
				}
				if slices.Contains(asked, reviews7) {
					t.Errorf("asked %q; a fork's reviews were read", asked)
				}
				if n := strings.Count(log, held); n != 1 || logLine(log, held, "ticket="+tk.ID, "as branch "+rec.Branch+" of repository some[2Jone/api, another repository than the pull request's own") == "" {
					t.Errorf("said %d times; want once, by the ticket, naming the fork and the pull request's repository:\n%s", n, log)
				}
				if strings.Contains(log, "\x1b") || strings.Contains(log, `\x1b`) {
					t.Errorf("the head's repository is not said through the filter:\n%s", log)
				}
			})
		}
	}
}

// One ask serves every ticket that names a pull request: a pull request
// is asked once for every watched ticket whose latest record names it, and
// its answer is judged for each on its own. Here two tickets in review name
// pollPR, whose head is the branch of one of them, the other's record
// edited to name it: the pull request is asked once in the tick, and its
// merge, its close, or its request for changes is acted on for the ticket it
// is of, a request for changes read after that ticket's own mark, while the
// other is said once, in the same tick, and left as it stands, its mark with
// it; whichever of the two IDs comes first. A poll five minutes on says the
// other no more.
func TestAPullRequestIsAskedOnceForEveryTicketThatNamesIt(t *testing.T) {
	const held = "has a head the host's answer does not show to be the ticket's own branch in the pull request's own repository, and the ticket is left as it stands"
	for _, a := range []struct {
		was, state string
		merged     bool
		to         string
	}{
		{"merged", "closed", true, ticket.StatusDone},
		{"closed", "closed", false, ticket.StatusFailed},
		{"a request for changes", "open", false, ticket.StatusChangesRequested},
	} {
		for _, otherFirst := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, the other's ID first %v", a.was, otherFirst), func(t *testing.T) {
				w := newPollWorld(t)
				own, other := w.twoTasks()
				if otherFirst {
					own, other = other, own
				}
				branch := w.opened(own.ID, pollRunA, pollPR)
				w.opened(other.ID, pollRunB, pollPR)
				for _, m := range []struct{ id, runID, mark string }{{own.ID, pollRunA, "100"}, {other.ID, pollRunB, "999"}} {
					if _, err := w.svc.As(config.ActorSaasy, m.runID).MarkReviews(t.Context(), m.id, ticket.StatusInReview, "", m.mark, "", 2, "", ""); err != nil {
						t.Fatal(err)
					}
				}
				other = w.ticket(other.ID)
				w.gh.set(pulls7, pullOn(7, branch, a.state, a.merged, ""))
				w.gh.set("/repos/o/api/issues/7", `{"number":7,"closed_by":{"login":"mayor"}}`)
				w.gh.set(reviews7, "["+reviewJSON(100, "mayor", "COMMENTED", "09:00")+","+reviewJSON(101, "mayor", "CHANGES_REQUESTED", "09:10")+"]")
				w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
				w.s.poll(t.Context())

				log, asked := w.logged.String(), w.gh.paths(0)
				if n := len(slices.DeleteFunc(slices.Clone(asked), func(p string) bool { return p != pulls7 })); n != 1 {
					t.Errorf("the pull request was asked %d times in the tick: %q", n, asked)
				}
				if got := w.ticket(own.ID); got.Status != a.to || (a.to == ticket.StatusChangesRequested && got.LastReview != "101") {
					t.Errorf("the ticket the pull request is of: %s, mark %q\n%s", got.Status, got.LastReview, log)
				}
				if got := w.ticket(other.ID); got.Version != other.Version || got.Status != ticket.StatusInReview || got.LastReview != "999" {
					t.Errorf("the other ticket was moved: %s, mark %q, version %d (was %d)\n%s", got.Status, got.LastReview, got.Version, other.Version, log)
				}
				if rec, err := w.svc.Store.ReadRun(pollRunB); err != nil || rec.Status != ticket.StatusInReview || rec.MergedCommit != "" || rec.Failure != nil {
					t.Errorf("the other ticket's record was written: %+v, %v", rec, err)
				}
				if n := strings.Count(log, held); n != 1 || logLine(log, held, "ticket="+other.ID, "the latest record's branch is agent/b/"+other.ID) == "" {
					t.Errorf("the other ticket is said %d times in the tick; want once, by it:\n%s", n, log)
				}
				w.later(pollEvery)
				if got := w.ticket(other.ID); got.Version != other.Version || strings.Count(w.logged.String(), held) != 1 {
					t.Errorf("five minutes on: the other ticket at version %d (was %d)\n%s", got.Version, other.Version, w.logged.String())
				}
			})
		}
	}
}

// Each pull request is asked for its own Builder's ticket: each ticket
// whose latest record names a pull request is held to its own Builder's
// repository. Here pollPR, of o/api, b's repository, is named by a
// ticket of b's and by a ticket of c's, whose repository is o/web: the pull
// request is asked once, for b's ticket, and its merge moves that ticket to
// done, while c's is said once, in the same tick, and left as it stands;
// whichever of the two IDs comes first.
func TestAPullRequestIsAskedForTheTicketOnItsBuildersRepository(t *testing.T) {
	const elsewhere = "is not on its Builder's repository"
	for _, cFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("c's ID first %v", cFirst), func(t *testing.T) {
			w := newPollWorld(t)
			w.svc.Builders = []string{"b", "c"}
			w.charter.Builders["c"] = config.Builder{Remote: "git@github.com:o/web.git"}
			ofB, ofC := w.twoTasks()
			if cFirst {
				ofB, ofC = ofC, ofB
			}
			if _, err := w.svc.Update(t.Context(), ofC.ID, "builder", func(x *ticket.Ticket) error {
				x.To = "c"
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			branch := w.opened(ofB.ID, pollRunA, pollPR)
			w.opened(ofC.ID, pollRunB, pollPR)
			ofC = w.ticket(ofC.ID)
			w.gh.set(pulls7, pullOn(7, branch, "closed", true, ""))
			w.s.poll(t.Context())

			log := w.logged.String()
			if asked := w.gh.paths(0); !slices.Equal(asked, []string{pulls7}) {
				t.Errorf("asked %q; want the pull request once", asked)
			}
			if got := w.ticket(ofB.ID); got.Status != ticket.StatusDone {
				t.Errorf("b's ticket: %s\n%s", got.Status, log)
			}
			if got := w.ticket(ofC.ID); got.Version != ofC.Version {
				t.Errorf("c's ticket was written: %s, version %d (was %d)", got.Status, got.Version, ofC.Version)
			}
			if n := strings.Count(log, elsewhere); n != 1 || logLine(log, elsewhere, "ticket="+ofC.ID, "builder c's remote is github.com/o/web") == "" {
				t.Errorf("c's ticket is said %d times in the tick; want once, by it:\n%s", n, log)
			}
		})
	}
}

// What is said of a pull request is said once: an answer that leaves the
// ticket for a person, reviews that could not be read, and a host that did
// not say who the run is there are each said once until they change, though
// the pull request itself reads at every ask between them.
func TestWhatIsSaidOfAPullRequestIsSaidOnce(t *testing.T) {
	for _, c := range []struct {
		name, said string
		set        func(w *pollWorld, tk *ticket.Ticket)
	}{
		{"for a person", "cannot all be read in one call", func(w *pollWorld, tk *ticket.Ticket) {
			// More reviews than one call reads: two full pages. (A mark not
			// among the reviews was this row's case until the poll cleared
			// such a mark: TestAStaleMarkIsClearedAndTheReviewsReadFromTheStart.)
			full := make([]string, 0, 100)
			for i := range 100 {
				full = append(full, reviewJSON(1000+i, "mayor", "COMMENTED", "09:00"))
			}
			w.gh.set(reviews7, "["+strings.Join(full, ",")+"]")
			w.gh.set(pulls7+"/reviews?page=2&per_page=100", "["+strings.Join(full, ",")+"]")
		}},
		{"the reviews not read", "the reviews on the pull request could not be read", func(*pollWorld, *ticket.Ticket) {}},
		{"the run's own login not said", "the host did not say who the run is there", func(w *pollWorld, _ *ticket.Ticket) {
			w.gh.set(reviews7, "["+reviewJSON(102, "mayor", "CHANGES_REQUESTED", "09:10")+"]")
			w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
			w.gh.set("/user", `{}`)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newPollWorld(t)
			tk := w.inReview(c.name, pollRunA, pollPR)
			w.gh.set(pulls7, pullJSON(7, "open", false, ""))
			c.set(w, tk)
			w.s.poll(t.Context())
			w.later(pollEvery)
			w.later(pollEvery)
			if asked := w.gh.paths(0); len(slices.DeleteFunc(slices.Clone(asked), func(p string) bool { return p != pulls7 })) != 3 {
				t.Errorf("the pull request was not read at each of three asks: %q", asked)
			}
			if n := strings.Count(w.logged.String(), c.said); n != 1 {
				t.Errorf("%q said %d times:\n%s", c.said, n, w.logged.String())
			}
		})
	}
}

// A stale mark is cleared, and the reviews are read from the start: a mark
// that names no review of the pull request, as an earlier pull request of the
// ticket leaves one, is cleared by the poll in a write of its own, as saasy
// with the run, its comment naming the mark and the pull request, and said
// once; at the next ask the reviews are read from the start, and the first
// request for changes of this pull request is acted on, the mark at it and not
// at the comment after it.
func TestAStaleMarkIsClearedAndTheReviewsReadFromTheStart(t *testing.T) {
	w := newPollWorld(t)
	tk := w.inReview("a mark of an earlier pull request", pollRunA, pollPR)
	if _, err := w.svc.As(config.ActorSaasy, pollRunA).MarkReviews(t.Context(), tk.ID, ticket.StatusInReview, "", "999", "", 2, "", ""); err != nil {
		t.Fatal(err)
	}
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(reviews7, "["+reviewJSON(101, "mayor", "CHANGES_REQUESTED", "09:10")+","+reviewJSON(102, "mayor", "COMMENTED", "09:20")+"]")
	w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
	w.s.poll(t.Context())
	got := w.ticket(tk.ID)
	last := got.Comments[len(got.Comments)-1]
	if got.Status != ticket.StatusInReview || got.LastReview != "" || last.Author != config.ActorSaasy || last.Run != pollRunA ||
		last.Text != "the poll's mark, review `999`, names no review of "+pollPR+", the pull request of run "+pollRunA+": it is cleared, and the reviews there are read from the start" {
		t.Fatalf("after a poll over the stale mark: %s, mark %q, %+v\n%s", got.Status, got.LastReview, last, w.logged.String())
	}
	w.later(pollEvery)
	if again := w.ticket(tk.ID); again.Status != ticket.StatusChangesRequested || again.LastReview != "101" {
		t.Errorf("after the next ask: %s, mark %q\n%s", again.Status, again.LastReview, w.logged.String())
	}
	if n := strings.Count(w.logged.String(), "the ticket's mark names no review of its pull request"); n != 1 {
		t.Errorf("the stale mark was said %d times:\n%s", n, w.logged.String())
	}
}

// A throttle is held to the next tick, counted from the tick: a throttled
// answer holds the host until the next tick at most, counted from the start
// of the tick it came in, before its poll, and not from the answer, so that a
// host that answered at the end of the poll's two minutes is asked again at
// the next tick, and waits one tick, never two. Whatever the clamp gives, the
// host is asked nothing more in the tick the throttle came in: here the
// clamp's time has passed by then, and the other pull request due in that
// tick is not asked in it.
func TestAThrottleIsHeldToTheNextTickFromTheTick(t *testing.T) {
	w := newPollWorld(t)
	w.inReview("throttled late in its tick", pollRunA, pollPR)
	w.inReview("due in the same tick", pollRunB, pollPR8)
	for _, pulls := range []string{pulls7, pulls8} {
		n, _ := strconv.Atoi(pulls[len(pulls)-1:])
		w.gh.set(pulls, pullJSON(n, "open", false, ""))
		w.gh.set(pulls+"/reviews?per_page=100", `[]`)
	}
	// The tick began ten seconds before its poll, with the lease and the
	// pull.
	w.s.tickAt = w.clk.Now().Add(-10 * time.Second)
	w.gh.limitNext(func(rw http.ResponseWriter) {
		w.clk.Advance(pollBound - time.Second)
		rw.Header().Set("Retry-After", "3600")
		rw.WriteHeader(http.StatusTooManyRequests)
	})
	w.s.poll(t.Context())
	if got := w.gh.paths(0); len(got) != 1 {
		t.Fatalf("the throttled tick asked %q; want the one ask the host refused, and nothing of the other pull request", got)
	}
	if !strings.Contains(w.logged.String(), "until="+w.s.tickAt.Add(Tick).UTC().Format(time.RFC3339)) {
		t.Errorf("the throttle is not held to a tick from the tick's start:\n%s", w.logged.String())
	}
	w.s.tickAt = time.Time{}
	before := len(w.gh.Asked())
	// The next tick, as the ticker gives it after a tick that took two
	// minutes: both pull requests, in whichever order their tickets' IDs put
	// them.
	w.later(time.Second)
	if got := w.gh.paths(before); !slices.Equal(slices.Sorted(slices.Values(got)), []string{pulls7, reviews7, pulls8, pulls8 + "/reviews?per_page=100"}) {
		t.Errorf("the next tick asked %q", got)
	}
}

// The whole poll, its writes to the records with it, is held to pollBound,
// here shortened, so that a tick never runs past it and the backstop and the
// lease are not kept waiting. A write held up by another saasy process's
// records lock is cut at the bound, said, and the tick returns; the ticket is
// as it was, and its pull request is asked and the write made at the next
// tick.
func TestThePollsWritesAreUnderItsBound(t *testing.T) {
	was := pollBound
	pollBound = 3 * time.Second
	t.Cleanup(func() { pollBound = was })
	w := newPollWorld(t)
	tk := w.inReview("merged while the records are held", pollRunA, pollPR)
	w.gh.set(pulls7, pullJSON(7, "closed", true, ""))
	letGo := holdRecords(t, w.svc)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.s.poll(t.Context())
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("the poll ran on past its bound of %s with its write held up\n%s", pollBound, w.logged.String())
	}
	if got := w.ticket(tk.ID); got.Status != ticket.StatusInReview || got.Version != tk.Version {
		t.Errorf("the ticket whose write was cut: %s, version %d (was %d)", got.Status, got.Version, tk.Version)
	}
	if logLine(w.logged.String(), "before what the ticket's pull request says was written", "ticket="+tk.ID, "bound=3s") == "" {
		t.Errorf("the cut write is not said:\n%s", w.logged.String())
	}
	letGo()
	before := len(w.gh.Asked())
	w.later(Tick)
	if got := w.ticket(tk.ID); got.Status != ticket.StatusDone {
		t.Errorf("the next tick, with the records free: %s\n%s", got.Status, w.logged.String())
	}
	if asked := w.gh.paths(before); !slices.Equal(asked, []string{pulls7}) {
		t.Errorf("the next tick asked %q", asked)
	}
}

// A refused URL is not logged: a run's pull request at a URL of another shape
// is said by the ticket and the run that carry it, never by its text, as
// ParsePullURL's refusal is written.
func TestARefusedURLIsNotLogged(t *testing.T) {
	const marker = "MARKER-IN-A-RECORD"
	w := newPollWorld(t)
	tk := w.inReview("a URL of another shape", pollRunA, pollPR+"/"+marker)
	w.s.poll(t.Context())
	log := w.logged.String()
	if logLine(log, "not at a URL of the one shape", "ticket="+tk.ID, "run="+pollRunA) == "" {
		t.Errorf("the refused URL is not said by its ticket and its run:\n%s", log)
	}
	if strings.Contains(log, marker) {
		t.Errorf("the refused URL is in the log:\n%s", log)
	}
	if asked := w.gh.paths(0); len(asked) != 0 {
		t.Errorf("asked %q", asked)
	}
}

// A watched ticket's run files are read when its five minutes are up, or when
// its version moved, and what they said is kept till then, so that a tick with
// nothing due reads none of them. Here the run's record comes to name another
// pull request, the ticket unchanged: the tick a minute on asks nothing, since
// it reads nothing, and the tick five minutes on reads the records again and
// asks that pull request. A ticket whose version moved is read again at the
// next tick.
func TestTheLatestRunIsReadPerFiveMinutes(t *testing.T) {
	w := newPollWorld(t)
	tk := w.inReview("read per five minutes", pollRunA, pollPR)
	for _, n := range []int{7, 8} {
		pulls := fmt.Sprintf("/repos/o/api/pulls/%d", n)
		w.gh.set(pulls, pullJSON(n, "open", false, ""))
		w.gh.set(pulls+"/reviews?per_page=100", `[]`)
	}
	// The run's record, in the records and in this machine's run directory
	// alike, comes to name url, a pull request of the run's branch.
	rename := func(url string) {
		rec, err := w.svc.Store.ReadRun(pollRunA)
		if err != nil {
			t.Fatal(err)
		}
		rec.PRURL = url
		if err := w.svc.Store.WriteRun(rec); err != nil {
			t.Fatal(err)
		}
		keepRecord(t, w.p, rec)
		w.gh.open(url, rec.Branch)
	}
	w.s.poll(t.Context())
	rename(pollPR8)
	before := len(w.gh.Asked())
	w.later(time.Minute)
	if asked := w.gh.paths(before); len(asked) != 0 {
		t.Errorf("a tick a minute on asked %q: it read the run files again", asked)
	}
	w.later(pollEvery - time.Minute)
	if asked := w.gh.paths(before); !slices.Equal(asked, []string{pulls8, pulls8 + "/reviews?per_page=100"}) {
		t.Errorf("five minutes on: asked %q", asked)
	}

	rename(pollPR)
	if _, err := w.svc.Comment(t.Context(), tk.ID, "a person's comment, which moves the ticket's version"); err != nil {
		t.Fatal(err)
	}
	before = len(w.gh.Asked())
	w.later(time.Minute)
	if asked := w.gh.paths(before); !slices.Equal(asked, []string{pulls7, reviews7}) {
		t.Errorf("the tick after the ticket's version moved asked %q", asked)
	}
}

// writeRecord writes rec into the records' run files as it stands, its
// ticket untouched, as a run's write that moved no ticket, or a person's
// edit, leaves one: a record of the other machine's, of project p unless rec
// says.
func (w *pollWorld) writeRecord(rec *ticket.RunRecord) {
	w.t.Helper()
	rec.SchemaVersion, rec.RunEntry, rec.Attempt, rec.Machine, rec.Gate = ticket.SchemaVersion, claude, ticket.AttemptFirst, "host-b", []ticket.GateResult{}
	if rec.Project == "" {
		rec.Project = "p"
	}
	if err := w.svc.Store.WriteRun(rec); err != nil {
		w.t.Fatal(err)
	}
}

// edit rewrites run runID's record in the records' run files by change.
func (w *pollWorld) edit(runID string, change func(*ticket.RunRecord)) {
	w.t.Helper()
	rec, err := w.svc.Store.ReadRun(runID)
	if err != nil {
		w.t.Fatal(err)
	}
	change(rec)
	if err := w.svc.Store.WriteRun(rec); err != nil {
		w.t.Fatal(err)
	}
}

// notActedOn is what the poll says of a ticket whose latest run it leaves.
const notActedOn = "a ticket's latest run is not one the poll acts on"

// settled is the way out the poll names for a ticket it leaves alone,
// before what is to be mended for its reason.
const settled = "it is left alone until it is set done or failed by hand once its pull request is settled"

// A ticket's latest run, the one the poll acts on, is the run of saasy's last
// comment on the ticket that carries a run, as Retry finds it, acted on only
// while it is also the newest of the ticket's records in the run files by
// started_at. Where the two disagree, or that record names no pull request,
// another project, or a Builder that is neither the ticket's nor another the
// charter registers on its repository, the ticket is said once by its ID, with
// the reason and the way out for it, and left alone: the host is asked nothing
// of it over three polls. Where they agree, under the ticket's Builder or
// another on its repository, its pull request is asked at each. A reason that
// changes is said again, and forgotten once the two agree; so is one whose
// ticket left the watched statuses and came back.
func TestATicketsLatestRunIsItsCommentsAndItsNewestRecord(t *testing.T) {
	later := time.Now().Add(time.Hour)
	for _, c := range []struct {
		name string
		// meanwhile changes the records of a ticket that run A, by its
		// comments and its newest record, left at in_review with pollPR open.
		meanwhile func(w *pollWorld, tk *ticket.Ticket)
		// why is in the line said, "" for a ticket watched.
		why string
	}{
		{"the newest record names no pull request", func(w *pollWorld, tk *ticket.Ticket) {
			// Run B's move to in_review failed, and a person set the ticket
			// there by hand.
			w.writeRecord(&ticket.RunRecord{RunID: pollRunB, Ticket: tk.ID, Builder: "b", StartedAt: later, VerifiedCommit: headSHA})
		}, "its comments name run " + pollRunA + " as its latest, and its newest record in the run files is run " + pollRunB},
		{"the newest record is of a run the comments do not name", func(w *pollWorld, tk *ticket.Ticket) {
			w.writeRecord(&ticket.RunRecord{RunID: pollRunB, Ticket: tk.ID, Builder: "b", StartedAt: later, VerifiedCommit: headSHA, PRURL: pollPR8})
		}, "its comments name run " + pollRunA + " as its latest, and its newest record in the run files is run " + pollRunB},
		{"the comments' run's record does not validate", func(w *pollWorld, tk *ticket.Ticket) {
			if _, err := w.svc.SetStatus(w.t.Context(), tk.ID, ticket.StatusReady); err != nil {
				w.t.Fatal(err)
			}
			if err := w.onOtherMachine(tk.ID, pollRunB, pollPR8); err != nil {
				w.t.Fatal(err)
			}
			if err := os.WriteFile(w.svc.Store.RunPath(pollRunB), []byte(`{"run_id":"`+pollRunB+`"}`), 0o644); err != nil {
				w.t.Fatal(err)
			}
		}, "its comments name run " + pollRunB + " as its latest, and its newest record in the run files is run " + pollRunA},
		{"the latest record is another Builder's", func(w *pollWorld, _ *ticket.Ticket) {
			w.edit(pollRunA, func(r *ticket.RunRecord) { r.Builder = "c" })
		}, "its latest run " + pollRunA + " is recorded for another builder than the ticket's, b"},
		{"the latest record is a Builder's of another repository", func(w *pollWorld, _ *ticket.Ticket) {
			w.shared(nil)
			w.edit(pollRunA, func(r *ticket.RunRecord) { r.Builder = "ops" })
		}, "its latest run " + pollRunA + " is recorded for another builder than the ticket's, b"},
		{"the latest record is another Builder's of the repository", func(w *pollWorld, _ *ticket.Ticket) {
			w.shared(nil)
			w.edit(pollRunA, func(r *ticket.RunRecord) { r.Builder = "c" })
		}, ""},
		{"the latest record is another project's", func(w *pollWorld, _ *ticket.Ticket) {
			w.edit(pollRunA, func(r *ticket.RunRecord) { r.Project = "q" })
		}, "its latest run " + pollRunA + " is recorded for another project than p"},
		{"the run's own record names no pull request", func(w *pollWorld, tk *ticket.Ticket) {
			// Run B failed at its pull request, with its comment and its
			// record, and a person set the ticket to in_review by hand.
			rec := &ticket.RunRecord{RunID: pollRunB, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst, StartedAt: later, BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}, VerifiedCommit: headSHA},
				Failure: &ticket.RunFailure{Stage: run.StagePR, Reason: "GitHub answered 502"}}
			if _, err := w.svc.As(config.ActorSaasy, pollRunB).Transition(w.t.Context(), tk.ID, []string{ticket.StatusInReview}, ticket.StatusFailed, "Run "+pollRunB+" failed at pr.", rec); err != nil {
				w.t.Fatal(err)
			}
			if _, err := w.svc.SetStatus(w.t.Context(), tk.ID, ticket.StatusInReview); err != nil {
				w.t.Fatal(err)
			}
		}, "its latest run " + pollRunB + " names no pull request in its record; " + settled + " (`saasy ticket update"},
		{"the comments' run has no record", func(w *pollWorld, _ *ticket.Ticket) {
			if err := os.Remove(w.svc.Store.RunPath(pollRunA)); err != nil {
				w.t.Fatal(err)
			}
		}, "its comments name run " + pollRunA + " as its latest, and the run files hold no record of the ticket; " + settled},
		{"the two agree", func(*pollWorld, *ticket.Ticket) {}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newPollWorld(t)
			tk := w.inReview(c.name, pollRunA, pollPR)
			for _, n := range []int{7, 8} {
				pulls := fmt.Sprintf("/repos/o/api/pulls/%d", n)
				w.gh.set(pulls, pullJSON(n, "open", false, ""))
				w.gh.set(pulls+"/reviews?per_page=100", `[]`)
			}
			c.meanwhile(w, tk)
			tk = w.ticket(tk.ID)
			w.s.poll(t.Context())
			w.later(pollEvery)
			w.later(pollEvery)
			log, asked := w.logged.String(), w.gh.paths(0)
			if c.why == "" {
				if strings.Contains(log, notActedOn) || len(slices.DeleteFunc(slices.Clone(asked), func(p string) bool { return p != pulls7 })) != 3 {
					t.Errorf("a ticket whose two answers agree: asked %q\n%s", asked, log)
				}
				return
			}
			if len(asked) != 0 {
				t.Errorf("asked %q of a ticket left alone", asked)
			}
			if n := strings.Count(log, notActedOn); n != 1 || logLine(log, notActedOn, "ticket="+tk.ID, c.why) == "" {
				t.Errorf("said %d times; want once, by the ticket, with %q:\n%s", n, c.why, log)
			}
			if got := w.ticket(tk.ID); got.Version != tk.Version {
				t.Errorf("the ticket was written: version %d, was %d", got.Version, tk.Version)
			}
		})
	}
	t.Run("a reason that changes", func(t *testing.T) {
		w := newPollWorld(t)
		w.inReview("its reason changes", pollRunA, pollPR)
		w.gh.set(pulls7, pullJSON(7, "open", false, ""))
		w.gh.set(reviews7, `[]`)
		w.edit(pollRunA, func(r *ticket.RunRecord) { r.Builder = "c" })
		w.s.poll(t.Context())
		w.later(pollEvery)
		w.edit(pollRunA, func(r *ticket.RunRecord) { r.Builder, r.Project = "b", "q" })
		w.later(pollEvery)
		w.later(pollEvery)
		if log := w.logged.String(); strings.Count(log, notActedOn) != 2 || logLine(log, notActedOn, "another project") == "" {
			t.Errorf("a reason that changed is not said again, once:\n%s", log)
		}
		w.edit(pollRunA, func(r *ticket.RunRecord) { r.Project = "p" })
		w.later(pollEvery)
		w.edit(pollRunA, func(r *ticket.RunRecord) { r.Builder = "c" })
		w.later(pollEvery)
		if asked := w.gh.paths(0); !slices.Equal(asked, []string{pulls7, reviews7}) || strings.Count(w.logged.String(), notActedOn) != 3 {
			t.Errorf("once the two agreed: asked %q\n%s", asked, w.logged.String())
		}
	})
	t.Run("a ticket that leaves and comes back with the same reason", func(t *testing.T) {
		w := newPollWorld(t)
		tk := w.inReview("leaves and comes back", pollRunA, pollPR)
		w.edit(pollRunA, func(r *ticket.RunRecord) { r.Builder = "c" })
		w.s.poll(t.Context())
		// Parked, since a ticket at ready that holds its lane is watched still.
		for _, status := range []string{ticket.StatusReady, ticket.StatusBacklog, ticket.StatusReady, ticket.StatusInReview} {
			if _, err := w.svc.SetStatus(t.Context(), tk.ID, status); err != nil {
				t.Fatal(err)
			}
			w.later(Tick)
		}
		if log := w.logged.String(); strings.Count(log, notActedOn) != 2 || strings.Count(log, "another builder") != 2 {
			t.Errorf("a ticket that came back with the reason it left with is not said again, once:\n%s", log)
		}
	})
}

// What is said of a ticket's write is forgotten as its latest run's is: a
// write of the poll's that is refused, here since a person parked the ticket
// while its pull request was read, is said once by the ticket; it is
// forgotten once the ticket leaves the watched statuses, as what is said of
// its latest run is, so that the same refusal when it comes back is said
// again.
func TestWhatIsSaidOfATicketIsForgottenOnceItLeaves(t *testing.T) {
	const movedOn = "the ticket moved on since its pull request was read"
	w := newPollWorld(t)
	tk := w.inReview("moved by hand while it is read", pollRunA, pollPR)
	w.gh.set(pulls7, pullJSON(7, "closed", true, ""))
	w.gh.onAsk(func(key string) {
		if key == pulls7 {
			w.svc.SetStatus(t.Context(), tk.ID, ticket.StatusReady)
			w.svc.SetStatus(t.Context(), tk.ID, ticket.StatusBacklog)
		}
	})
	w.s.poll(t.Context())
	w.later(Tick)
	for _, status := range []string{ticket.StatusReady, ticket.StatusInReview} {
		if _, err := w.svc.SetStatus(t.Context(), tk.ID, status); err != nil {
			t.Fatal(err)
		}
	}
	w.later(Tick)
	log := w.logged.String()
	if asked := w.gh.paths(0); !slices.Equal(asked, []string{pulls7, pulls7}) {
		t.Errorf("asked %q; want the pull request once each time the ticket was at in_review", asked)
	}
	if n := strings.Count(log, movedOn); n != 2 || logLine(log, movedOn, "ticket="+tk.ID, "it is backlog, not in_review") == "" {
		t.Errorf("the refused write is said %d times; want once each time the ticket was at in_review:\n%s", n, log)
	}
	if got := w.ticket(tk.ID); got.Status != ticket.StatusBacklog {
		t.Errorf("the ticket is %s; the person's move stands", got.Status)
	}
}

// A record is read only under its own run's name: a file in the run files that
// names the ticket, started after its run, under a run_id that would put the
// record's writes in another ticket's file, is no record of the ticket. The
// poll acts on the run the ticket's comments and its records name, and writes
// nothing to the path the forged run_id names.
func TestARecordUnderAnotherNameIsPassedOver(t *testing.T) {
	w := newPollWorld(t)
	tk := w.inReview("merged", pollRunA, pollPR)
	other, err := w.svc.Create(t.Context(), ticket.Ticket{To: "b", Title: "another ticket"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(w.svc.Store.TicketPath(other.ID))
	if err != nil {
		t.Fatal(err)
	}
	forged, err := ticket.Encode(&ticket.RunRecord{RunID: "../tickets/" + other.ID, SchemaVersion: ticket.SchemaVersion, Project: "p", Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptFirst,
		Machine: "host-b", StartedAt: time.Now().Add(time.Hour), BuilderPart: ticket.BuilderPart{Builder: "b", Gate: []ticket.GateResult{}, VerifiedCommit: headSHA, PRURL: pollPR}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.svc.Store.RunPath(pollRunB), forged, 0o644); err != nil {
		t.Fatal(err)
	}
	w.gh.set(pulls7, pullJSON(7, "closed", true, ""))
	w.s.poll(t.Context())

	if after, err := os.ReadFile(w.svc.Store.TicketPath(other.ID)); err != nil || !bytes.Equal(after, before) {
		t.Errorf("the other ticket's file was written (%v):\n%s", err, after)
	}
	got := w.ticket(tk.ID)
	if last := got.Comments[len(got.Comments)-1]; got.Status != ticket.StatusDone || last.Run != pollRunA {
		t.Errorf("the ticket of the merged pull request: %s, %+v\n%s", got.Status, last, w.logged.String())
	}
	if rec, err := w.svc.Store.ReadRun(pollRunA); err != nil || rec.Status != ticket.StatusDone || rec.MergedCommit != mergeSHA {
		t.Errorf("run A's record: %+v, %v", rec, err)
	}
}

// The adapter for the pull request's host is made before the charter is
// read, so a host whose adapter cannot be made, here its key refused, costs
// no read of the charter over three ticks, and its pull request is looked at
// again in five minutes, as one of another repository is. Once the adapter
// can be made, the charter is read and the pull request asked.
func TestNoCharterIsReadForAHostWithNoAdapter(t *testing.T) {
	w := newPollWorld(t)
	w.inReview("on a host with no adapter", pollRunA, pollPR)
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(reviews7, `[]`)
	reads, tries := 0, 0
	w.s.charterOf = func(context.Context) (*charter.Charter, error) {
		reads++
		return w.charter, nil
	}
	maker := w.s.o.HostFor
	w.s.o.HostFor = func(name string, h config.Host) (codehost.Host, error) {
		tries++
		return maker(name, h)
	}
	w.refuse = &codehost.KeyRefusedError{Reason: "GitHub refused the App's key"}
	w.s.poll(t.Context())
	w.later(Tick)
	w.later(Tick)
	if reads != 0 || tries != 1 || len(w.gh.Asked()) != 0 || strings.Count(w.logged.String(), "GitHub refused the App's key") != 1 {
		t.Fatalf("three ticks with no adapter: %d charter reads, %d adapters tried, asked %q\n%s", reads, tries, w.gh.paths(0), w.logged.String())
	}
	w.refuse = nil
	w.later(pollEvery - 2*Tick)
	if asked := w.gh.paths(0); reads != 1 || tries != 2 || !slices.Equal(asked, []string{pulls7, reviews7}) {
		t.Errorf("five minutes on, the key mended: %d charter reads, %d adapters tried, asked %q", reads, tries, asked)
	}
}

// The run files are read once a tick, for every ticket due: the newest records
// of every ticket whose five minutes are up are read in one pass over the run
// files, by ticket, and not in one pass a ticket. A tick with nothing due
// reads none, and one with a ticket whose version moved reads them once, for
// that ticket.
func TestTheRunFilesAreReadOnceATick(t *testing.T) {
	const pollRunC = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e63"
	w := newPollWorld(t)
	var reads [][]string
	w.s.latestOf = func(ids ...string) map[string]*ticket.RunRecord {
		reads = append(reads, slices.Sorted(slices.Values(ids)))
		return w.svc.Store.LatestRuns(ids...)
	}
	var due []string
	for i, run := range []string{pollRunA, pollRunB, pollRunC} {
		due = append(due, w.inReview(fmt.Sprintf("due, %d of 3", i+1), run, fmt.Sprintf("https://github.com/o/api/pull/%d", 7+i)).ID)
	}
	slices.Sort(due)
	w.s.poll(t.Context())
	w.later(time.Minute)
	if len(reads) != 1 || !slices.Equal(reads[0], due) {
		t.Fatalf("a tick with three tickets due, and one with none: the run files read for %q", reads)
	}
	w.later(pollEvery - time.Minute)
	if len(reads) != 2 || !slices.Equal(reads[1], due) {
		t.Fatalf("five minutes on: the run files read for %q", reads)
	}
	if _, err := w.svc.Comment(t.Context(), due[1], "a person's comment, which moves the ticket's version"); err != nil {
		t.Fatal(err)
	}
	w.later(time.Minute)
	if len(reads) != 3 || !slices.Equal(reads[2], due[1:2]) {
		t.Errorf("the tick after a ticket's version moved: the run files read for %q", reads)
	}
}

// The run's own login is never kept past a poll: it is asked of the host
// afresh at each poll that reaches the judgement of a request for changes, and
// kept for no longer, so two polls ask twice, and the login the host gives at
// the second is the one judged by.
func TestTheRunsOwnLoginIsAskedAtEachPoll(t *testing.T) {
	w := newPollWorld(t)
	tk := w.inReview("judged twice", pollRunA, pollPR)
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(permissionPath("saasy-runner"), `{"permission":"admin"}`)
	first := reviewJSON(301, "saasy-runner", "CHANGES_REQUESTED", "09:00")
	w.gh.set(reviews7, "["+first+"]")
	w.s.poll(t.Context())
	if got := w.ticket(tk.ID); got.Status != ticket.StatusInReview || got.LastReview != "301" {
		t.Fatalf("after the run's own request for changes: %s, mark %q\n%s", got.Status, got.LastReview, w.logged.String())
	}
	// The run is another account on the host now, and the account that was
	// the run's asks for changes again.
	w.gh.set("/user", `{"login":"saasy-runner-2"}`)
	w.gh.set(reviews7, "["+first+","+reviewJSON(302, "saasy-runner", "CHANGES_REQUESTED", "09:10")+"]")
	w.later(pollEvery)
	if n := strings.Count(strings.Join(w.gh.paths(0), " "), "/user"); n != 2 {
		t.Errorf("the run's own login was asked %d times in two polls that judged a request for changes", n)
	}
	if got := w.ticket(tk.ID); got.Status != ticket.StatusChangesRequested || got.LastReview != "302" {
		t.Errorf("after a request for changes from the account that is no longer the run's: %s, mark %q\n%s", got.Status, got.LastReview, w.logged.String())
	}
}

// A record's run ID in the poll's log is made printable and cut: it is said
// through the take's filter (vcs.Printable, 80 runes), since the terminal's
// handler (cli.LogHandler), which this test logs through, quotes a value only
// for a space, a tab, a line break, a quote, or "=". Here the run of a merged
// pull request has an escape and no space in its run_id, and the line that
// says the merge holds no escape.
func TestThePollsLogFiltersARunID(t *testing.T) {
	const odd = "0b5c1c9e-\x1b[2J-escaped"
	w := newPollWorld(t)
	w.s.log = slog.New(cli.NewLogHandler(w.logged, slog.LevelInfo))
	tk := w.inReview("an escape in its run's ID", odd, pollPR)
	w.gh.set(pulls7, pullJSON(7, "closed", true, ""))
	w.s.poll(t.Context())
	if got := w.ticket(tk.ID); got.Status != ticket.StatusDone {
		t.Fatalf("the merged pull request's ticket: %s\n%s", got.Status, w.logged.String())
	}
	log := w.logged.String()
	if strings.Contains(log, "\x1b") || logLine(log, "the pull request was merged", "ticket="+tk.ID, "run=0b5c1c9e-[2J-escaped ") == "" {
		t.Errorf("the run's ID is not said filtered:\n%q", log)
	}
}

// A host taken out of the table is forgotten, its faults with it: what was
// said of it goes with its adapter, so a host put back with the fault it was
// taken out with, here app mode with no key the daemon was started with, is
// said again, once.
func TestAHostTakenOutOfTheTableIsForgotten(t *testing.T) {
	const lacks = "needs `SAASY_GITHUB_APP_KEY`, which was not set when the daemon started"
	gitlab := "[hosts.\"gitlab.example.org\"]\nkind = \"gitlab\"\nidentity = \"token\"\n"
	app := "[hosts.\"github.com\"]\nkind = \"github\"\nidentity = \"app\"\napp_client_id = \"Iv23liTestClient\"\n"
	w := newPollWorld(t)
	w.inReview("on a host that comes and goes", pollRunA, pollPR)
	w.writeHosts(gitlab + app)
	w.s.poll(t.Context())
	w.later(pollEvery)
	if n := strings.Count(w.logged.String(), lacks); n != 1 {
		t.Fatalf("the host's fault, said %d times before it was taken out:\n%s", n, w.logged.String())
	}
	w.writeHosts(gitlab)
	w.later(pollEvery)
	w.writeHosts(gitlab + app)
	w.later(pollEvery)
	w.later(pollEvery)
	log := w.logged.String()
	if n := strings.Count(log, lacks); n != 2 || !strings.Contains(log, `removed=github.com`) {
		t.Errorf("a host put back with the same fault: said %d times; want once before it was taken out and once after\n%s", n, log)
	}
	if asked := w.gh.paths(0); len(asked) != 0 || w.made != 0 {
		t.Errorf("asked %q, %d adapters made", asked, w.made)
	}
}

// A review of the other kind after the mark, here a dismissed one, moves the
// mark to it on a ticket at in_review, its status kept, and the log says it
// does not request changes.
func TestADismissedReviewAfterTheMarkMovesTheMarkAlone(t *testing.T) {
	w := newPollWorld(t)
	tk := w.inReview("a dismissed review", pollRunA, pollPR)
	if _, err := w.svc.As(config.ActorSaasy, pollRunA).MarkReviews(t.Context(), tk.ID, ticket.StatusInReview, "", "101", "", 2, "", ""); err != nil {
		t.Fatal(err)
	}
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(reviews7, "["+reviewJSON(101, "mayor", "COMMENTED", "09:00")+","+reviewJSON(102, "mayor", "DISMISSED", "09:10")+"]")
	w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
	w.s.poll(t.Context())
	if got := w.ticket(tk.ID); got.Status != ticket.StatusInReview || got.LastReview != "102" {
		t.Errorf("after a dismissed review: %s, mark %q; want in_review, the mark at it\n%s", got.Status, got.LastReview, w.logged.String())
	}
	if !strings.Contains(w.logged.String(), `review=102 verdict=other standing=true author=mayor done="passed over" why="it does not request changes"`) {
		t.Errorf("the dismissed review is not said as one that does not request changes:\n%s", w.logged.String())
	}
}

// A pull request asked at 0 is not asked again at 4 minutes 59 seconds, and
// is at 5 minutes 0 seconds.
func TestAPullRequestIsAskedAgainAtFiveMinutes(t *testing.T) {
	w := newPollWorld(t)
	w.inReview("asked every five minutes", pollRunA, pollPR)
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(reviews7, `[]`)
	w.s.poll(t.Context())
	before := len(w.gh.Asked())
	w.later(4*time.Minute + 59*time.Second)
	if asked := w.gh.paths(before); len(asked) != 0 {
		t.Errorf("at 4m59s the host was asked %q", asked)
	}
	w.later(time.Second)
	if asked := w.gh.paths(before); !slices.Contains(asked, pulls7) {
		t.Errorf("at 5m0s the host was asked %q, want the pull request", asked)
	}
}

// A tick that asks two pull requests of two tickets reads the charter once.
func TestATickReadsTheCharterOnce(t *testing.T) {
	w := newPollWorld(t)
	w.inReview("one of two", pollRunA, pollPR)
	w.inReview("two of two", pollRunB, pollPR8)
	for _, pulls := range []string{pulls7, pulls8} {
		n, _ := strconv.Atoi(pulls[len(pulls)-1:])
		w.gh.set(pulls, pullJSON(n, "open", false, ""))
		w.gh.set(pulls+"/reviews?per_page=100", `[]`)
	}
	reads := 0
	w.s.charterOf = func(context.Context) (*charter.Charter, error) {
		reads++
		return w.charter, nil
	}
	w.s.poll(t.Context())
	asked := w.gh.paths(0)
	if reads != 1 || !slices.Contains(asked, pulls7) || !slices.Contains(asked, pulls8) {
		t.Errorf("a tick that asked %q read the charter %d times, want both pull requests and one read", asked, reads)
	}
}

// A ticket at changes_requested whose mark names no review of a list read
// whole has its mark cleared in a write of its own, its status kept, and its
// comment naming the mark.
func TestAStaleMarkAtChangesRequestedIsClearedInAWriteOfItsOwn(t *testing.T) {
	w := newPollWorld(t)
	tk := w.inReview("a stale mark while it waits", pollRunA, pollPR)
	if _, err := w.svc.SetStatus(t.Context(), tk.ID, ticket.StatusChangesRequested); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.As(config.ActorSaasy, pollRunA).MarkReviews(t.Context(), tk.ID, ticket.StatusChangesRequested, "", "999", "", 2, "", ""); err != nil {
		t.Fatal(err)
	}
	before := w.ticket(tk.ID)
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(reviews7, "["+reviewJSON(101, "mayor", "CHANGES_REQUESTED", "09:10")+"]")
	w.gh.set(permissionPath("mayor"), `{"permission":"admin"}`)
	w.s.poll(t.Context())
	got := w.ticket(tk.ID)
	last := got.Comments[len(got.Comments)-1]
	if got.Status != ticket.StatusChangesRequested || got.LastReview != "" || got.Version != before.Version+1 || last.Author != config.ActorSaasy || !strings.Contains(last.Text, "the poll's mark, review `999`, names no review of "+pollPR) {
		t.Errorf("after a poll over the stale mark: %s, mark %q, version %d (was %d), %+v\n%s", got.Status, got.LastReview, got.Version, before.Version, last, w.logged.String())
	}
}

// A ticket whose mark is missing from a list not read whole, two full pages of
// 100, keeps its mark, its version unchanged, and is said once, as for a
// person, over two asks.
func TestAMarkMissingFromAListNotReadWholeIsLeftForAPerson(t *testing.T) {
	w := newPollWorld(t)
	tk := w.inReview("a mark past the pages read", pollRunA, pollPR)
	if _, err := w.svc.As(config.ActorSaasy, pollRunA).MarkReviews(t.Context(), tk.ID, ticket.StatusInReview, "", "999", "", 2, "", ""); err != nil {
		t.Fatal(err)
	}
	before := w.ticket(tk.ID)
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	for page, from := range map[string]int{reviews7: 1000, pulls7 + "/reviews?page=2&per_page=100": 1100} {
		full := make([]string, 0, 100)
		for i := range 100 {
			full = append(full, reviewJSON(from+i, "mayor", "COMMENTED", "09:00"))
		}
		w.gh.set(page, "["+strings.Join(full, ",")+"]")
	}
	w.s.poll(t.Context())
	w.later(pollEvery)
	if got := w.ticket(tk.ID); got.LastReview != "999" || got.Version != before.Version {
		t.Errorf("a mark past the pages read: mark %q, version %d (was %d)\n%s", got.LastReview, got.Version, before.Version, w.logged.String())
	}
	if n := strings.Count(w.logged.String(), "the reviews on the pull request cannot all be read in one call, or the ticket's mark is not among them; the ticket is left as it stands, for a person"); n != 1 {
		t.Errorf("the ticket left for a person is said %d times over two asks, want once:\n%s", n, w.logged.String())
	}
}

// The poll's bound starts at 2 minutes.
func TestThePollsBoundIsTwoMinutes(t *testing.T) {
	if pollBound != 2*time.Minute {
		t.Errorf("the poll's bound is %s, want 2m0s", pollBound)
	}
}

// A throttle in each of two ticks is said in each.
func TestAThrottleInEachOfTwoTicksIsSaidTwice(t *testing.T) {
	w := newPollWorld(t)
	w.inReview("throttled twice", pollRunA, pollPR)
	w.gh.set(pulls7, pullJSON(7, "open", false, ""))
	w.gh.set(reviews7, `[]`)
	throttle := func(rw http.ResponseWriter) {
		rw.Header().Set("Retry-After", "30")
		rw.WriteHeader(http.StatusTooManyRequests)
	}
	w.gh.limitNext(throttle)
	w.s.poll(t.Context())
	w.gh.limitNext(throttle)
	w.later(Tick)
	if n := strings.Count(w.logged.String(), "the host's rate limit was reached"); n != 2 {
		t.Errorf("a throttle in each of two ticks is said %d times, want twice:\n%s", n, w.logged.String())
	}
}

// A poll cut at its bound between pull requests, in each of two ticks, says
// it was cut short in each. The charter's read, the tick's first, runs past
// the bound, here shortened, so that the first pull request is never sent and
// the second never reached.
func TestAPollCutShortInEachOfTwoTicksIsSaidTwice(t *testing.T) {
	was := pollBound
	pollBound = 100 * time.Millisecond
	t.Cleanup(func() { pollBound = was })
	w := newPollWorld(t)
	w.inReview("one of two", pollRunA, pollPR)
	w.inReview("two of two", pollRunB, pollPR8)
	w.s.charterOf = func(context.Context) (*charter.Charter, error) {
		time.Sleep(300 * time.Millisecond)
		return w.charter, nil
	}
	w.s.poll(t.Context())
	w.later(pollEvery)
	if n := strings.Count(w.logged.String(), "the poll of the pull requests was cut short"); n != 2 {
		t.Errorf("a poll cut short in each of two ticks is said %d times, want twice:\n%s", n, w.logged.String())
	}
	if asked := w.gh.paths(0); len(asked) != 0 {
		t.Errorf("the host was asked %q past the bound", asked)
	}
}
