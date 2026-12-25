package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The commits of the fast rounds' tests: the commit a record says is at
// origin, the one it continued, and one past both.
var (
	atOrigin  = strings.Repeat("a", 40)
	continued = strings.Repeat("c", 40)
	pastIt    = strings.Repeat("e", 40)
)

// pullHost is a code host for a round with no git: the pull request it
// answers, or refuses with pullErr, listed open for its head while its state
// says open; its reviews; and each reviewer asked again, refused with
// requestErr. A pull request it opens is counted; while unlisted is set, its
// pull request is listed by no ask and the open is refused as a second of its
// head, after which it is listed: the race of two writers. again, where set,
// is what it answers asked for the pull request by its number, as a person's
// push, a merge, a close, or a retarget during the gate leaves it, and
// againErr its refusal of that ask; asked counts those asks, and askedFor
// holds the repository and the number of each. onList runs as the open pull
// request is asked for, before the answer, and reviewsErr refuses the reviews.
type pullHost struct {
	movedHost
	pull       codehost.PullState
	pullErr    error
	again      *codehost.PullState
	againErr   error
	asked      int
	askedFor   []string
	reviews    codehost.ReviewList
	reviewsErr error
	requested  []string
	requestErr error
	opened     int
	unlisted   bool
	onList     func()
}

func (h *pullHost) PullRequest(_ context.Context, repo codehost.Repo, number int) (codehost.PullState, error) {
	h.asked++
	h.askedFor = append(h.askedFor, fmt.Sprintf("%s/%s#%d", repo.Host, repo, number))
	switch {
	case h.againErr != nil:
		return codehost.PullState{}, h.againErr
	case h.again != nil:
		return *h.again, nil
	}
	return h.pull, h.pullErr
}

func (h *pullHost) OpenPullFor(ctx context.Context, _ codehost.Repo, _, _ string) (codehost.PullState, error) {
	if h.onList != nil {
		h.onList()
	}
	if err := ctx.Err(); err != nil {
		return codehost.PullState{}, err
	}
	if h.pullErr != nil || h.pull.State != codehost.PullOpen || h.unlisted {
		return codehost.PullState{}, h.pullErr
	}
	pr := h.pull
	pr.URL = "https://github.com/org/api/pull/" + fmt.Sprint(pr.Number)
	return pr, nil
}

func (h *pullHost) Reviews(_ context.Context, _ codehost.Repo, _ int, after string) (codehost.ReviewList, error) {
	if after != "" {
		return codehost.ReviewList{}, errors.New("a round reads the reviews from the start")
	}
	return h.reviews, h.reviewsErr
}

func (h *pullHost) RequestReview(_ context.Context, _ codehost.Repo, number int, login string) error {
	h.requested = append(h.requested, fmt.Sprintf("%d: %s", number, login))
	return h.requestErr
}

func (h *pullHost) OpenPR(ctx context.Context, cred codehost.Credential, pr codehost.PullRequest) (codehost.Opened, error) {
	if h.unlisted {
		h.unlisted = false
		return codehost.Opened{}, &codehost.PullExistsError{Repo: pr.Repo, Head: pr.Head, Status: 422}
	}
	h.opened++
	return h.movedHost.OpenPR(ctx, cred, pr)
}

// roundPull is the pull request a round's record names, open into main, its
// head on branch in its own repository.
func roundPull(branch string) codehost.PullState {
	return codehost.PullState{Number: 7, State: codehost.PullOpen, Head: atOrigin, HeadBranch: branch, BaseBranch: "main", HeadRepo: "org/api", HeadRepoID: 1, BaseRepoID: 1}
}

// marked is a review the mark names, by reviewer, with verdict.
func marked(verdict string) codehost.Review {
	return codehost.Review{ID: "2001", Author: "reviewer", Standing: true, Verdict: verdict, Body: "Rename it.", Commit: atOrigin, SubmittedAt: time.Date(2026, 10, 16, 9, 0, 0, 0, time.UTC)}
}

// githubRemote is the remote of the Builder a round's pull request is held to,
// and keptPR the pull request pullHost answers open there.
const (
	githubRemote = "git@github.com:org/api.git"
	keptPR       = "https://github.com/org/api/pull/7"
)

// The branch is continued where origin holds one branch of the ticket, the one
// its latest record names, at the commit that record says is there: its
// verified_commit where it says pushed, and else its continued_commit; the
// record's Builder and the one the branch is named for each the ticket's, api
// here, or another on its repository, web. Every other way is refused as a
// person's work, naming what it held.
func TestTheBranchIsContinuedWhereTheLatestRecordSaysItIs(t *testing.T) {
	t.Parallel()
	tk := task("api", "Do it.")
	branch := "agent/api/" + tk.ID + "-add-a-thing"
	webs := "agent/web/" + tk.ID + "-add-a-thing"
	by := func(builder, branch string) func(*ticket.RunRecord) {
		return func(r *ticket.RunRecord) { r.Builder, r.Branch = builder, branch }
	}
	record := func(change func(r *ticket.RunRecord)) *ticket.RunRecord {
		r := &ticket.RunRecord{RunID: boundRun, Ticket: tk.ID, BuilderPart: ticket.BuilderPart{Builder: "api", Branch: branch, BaseCommit: strings.Repeat("b", 40), VerifiedCommit: atOrigin, Pushed: true, ContinuedCommit: continued}}
		change(r)
		return r
	}
	for _, c := range []struct {
		name string
		on   map[string]string
		rec  *ticket.RunRecord
		want string // the commit continued, or the refusal
	}{
		{"pushed, origin at its verified commit", map[string]string{branch: atOrigin}, record(func(*ticket.RunRecord) {}), atOrigin},
		{"not pushed, origin at its continued commit", map[string]string{branch: continued}, record(func(r *ticket.RunRecord) { r.Pushed = false }), continued},
		{"not pushed, no commit verified", map[string]string{branch: continued}, record(func(r *ticket.RunRecord) { r.Pushed, r.VerifiedCommit = false, "" }), continued},
		{"pushed, origin at its continued commit", map[string]string{branch: continued}, record(func(*ticket.RunRecord) {}), "says it is at aaaaaaaaaa (its verified_commit)"},
		{"not pushed, origin at its verified commit", map[string]string{branch: atOrigin}, record(func(r *ticket.RunRecord) { r.Pushed = false }), "says it is at cccccccccc (its continued_commit)"},
		{"origin one commit past", map[string]string{branch: pastIt}, record(func(*ticket.RunRecord) {}), "origin holds " + branch + " at eeeeeeeeee"},
		{"not pushed and no continued commit", map[string]string{branch: atOrigin}, record(func(r *ticket.RunRecord) { r.Pushed, r.ContinuedCommit = false, "" }), "does not say pushed and names no continued_commit"},
		{"another branch named by the record", map[string]string{branch: atOrigin}, record(func(r *ticket.RunRecord) { r.Branch = "agent/api/" + tk.ID + "-an-earlier-title" }), "names the branch agent/api/" + tk.ID + "-an-earlier-title"},
		{"another Builder's branch, whose run was the last", map[string]string{webs: atOrigin}, record(by("web", webs)), atOrigin},
		{"another Builder's branch, not pushed", map[string]string{webs: continued}, record(func(r *ticket.RunRecord) { by("web", webs)(r); r.Pushed = false }), continued},
		{"another Builder's branch after a run of the ticket's own", map[string]string{webs: atOrigin}, record(by("api", webs)), atOrigin},
		{"its own branch after another Builder's run", map[string]string{branch: atOrigin}, record(by("web", branch)), atOrigin},
		{"another Builder's branch the record does not name", map[string]string{webs: atOrigin}, record(func(*ticket.RunRecord) {}), "origin holds " + webs + ", and the ticket's latest run, " + boundRun + ", names the branch " + branch},
		{"another Builder's branch at another commit", map[string]string{webs: pastIt}, record(by("web", webs)), "origin holds " + webs + " at eeeeeeeeee"},
		{"the branch of a Builder not on the repository", map[string]string{"agent/ops/" + tk.ID: atOrigin}, record(by("api", "agent/ops/"+tk.ID)), "origin holds the ticket's branch as agent/ops/" + tk.ID + ", which is neither builder api's nor that of another builder registered on its repository"},
		{"a record of a Builder not on the repository", map[string]string{branch: atOrigin}, record(by("ops", branch)), "is recorded for builder ops, which is neither this ticket's, api, nor another registered on its repository"},
		{"a branch of another ticket", map[string]string{"agent/web/ex-0000000": atOrigin}, record(by("web", "agent/web/ex-0000000")), "origin holds the ticket's branch as agent/web/ex-0000000, which is neither"},
		{"a shadow's branch", map[string]string{"shadow/web/" + tk.ID: atOrigin}, record(by("web", "shadow/web/"+tk.ID)), "origin holds the ticket's branch as shadow/web/" + tk.ID + ", which is neither"},
		{"a shadow's record", map[string]string{webs: atOrigin}, record(func(r *ticket.RunRecord) { by("web", webs)(r); r.Attempt = ticket.AttemptShadow }), "is a shadow of builder web's"},
		{"two branches", map[string]string{branch: atOrigin, "agent/api/" + tk.ID: atOrigin}, record(func(*ticket.RunRecord) {}), "origin holds 2 branches of ticket " + tk.ID},
		{"two branches, of two Builders", map[string]string{branch: atOrigin, webs: atOrigin}, record(by("web", webs)), "origin holds 2 branches of ticket " + tk.ID + " (" + branch + ", " + webs + ")"},
		{"no base", map[string]string{branch: atOrigin}, record(func(r *ticket.RunRecord) { r.BaseCommit = "" }), "names no base commit"},
		{"a record of another ticket", map[string]string{branch: atOrigin}, record(func(r *ticket.RunRecord) { r.Ticket = "ex-0000000" }), "is recorded for ticket ex-0000000"},
	} {
		name, commit, err := continuedAt(c.on, tk, c.rec, []string{"api", "web"})
		switch {
		case len(c.want) == 40 && (err != nil || c.on[name] == "" || name != c.rec.Branch || commit != c.want):
			t.Errorf("%s: %q at %q, %v; want it continued at %s", c.name, name, commit, err, c.want[:10])
		case len(c.want) != 40 && (err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "is a person's work")):
			t.Errorf("%s: %q at %q, %v; want a refusal holding %q", c.name, name, commit, err, c.want)
		}
	}
}

// Where the latest record, or the ticket's branch at origin, is of a Builder
// that the charter registers on the repository no longer, the refusal says
// first to register it there again, which makes the true record and the true
// branch hold as they are, and only then what a person's work asks. A branch
// that is not the ticket's at all is told no such thing.
func TestARefusalOverABuilderNoLongerRegisteredSaysToRegisterItFirst(t *testing.T) {
	t.Parallel()
	tk := task("api", "Do it.")
	own, gones := "agent/api/"+tk.ID, "agent/gone/"+tk.ID
	for _, c := range []struct {
		name, builder, branch string
		registers             bool
	}{
		{"its run", "gone", own, true},
		{"its branch", "api", gones, true},
		{"its run and its branch", "gone", gones, true},
		{"another ticket's branch", "api", "agent/gone/ex-0000000", false},
		{"a shadow's branch", "api", "shadow/gone/" + tk.ID, false},
	} {
		rec := &ticket.RunRecord{RunID: boundRun, Ticket: tk.ID, BuilderPart: ticket.BuilderPart{Builder: c.builder, Branch: c.branch, BaseCommit: strings.Repeat("b", 40), VerifiedCommit: atOrigin, Pushed: true}}
		_, _, err := continuedAt(map[string]string{c.branch: atOrigin}, tk, rec, []string{"api", "web"})
		if err == nil {
			t.Errorf("%s: continued", c.name)
			continue
		}
		first, work := strings.Index(err.Error(), ticket.RegisterAgain("gone")), strings.Index(err.Error(), "is a person's work")
		if (first >= 0) != c.registers || work < 0 || first > work {
			t.Errorf("%s: %v; want it to say to register the Builder again before a person's work: %v", c.name, err, c.registers)
		}
	}
}

// A ticket at changes_requested is held to the round's form of Claimable
// before the setup, from which only a round claims, and any other to Claimable
// as a new run's.
func TestATicketAtChangesRequestedIsHeldToTheRoundsClaim(t *testing.T) {
	t.Parallel()
	svc, _ := claimedRun(t, config.Paths{Root: t.TempDir()}, config.Limits{}.WithDefaults())
	for status, want := range map[string]string{ticket.StatusChangesRequested: "", ticket.StatusReady: "", ticket.StatusInReview: "not ready"} {
		tk := task("api", "x")
		tk.Status = status
		if err := claimable(svc, tk); (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("a ticket at %s: %v", status, err)
		}
	}
}

// roundWorld is a ticket of a records store with no git whose latest run by
// its comments is boundRun, failed at the gate with its branch pushed and a
// pull request named, and a Driver over it.
func roundWorld(t *testing.T) (*Driver, *ticket.Service, *ticket.Ticket, *ticket.RunRecord) {
	t.Helper()
	p := config.Paths{Root: t.TempDir()}
	svc, rec := claimedRun(t, p, config.Limits{}.WithDefaults())
	rec.Status, rec.Failure, rec.VerifiedCommit, rec.Pushed, rec.PRURL = ticket.StatusFailed, &ticket.RunFailure{Stage: StageGate, Reason: "the gate failed"}, atOrigin, true, "https://github.com/org/api/pull/7"
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	tk, err := svc.As(config.ActorSaasy, boundRun).Comment(t.Context(), rec.Ticket, "Run failed at gate.")
	if err != nil {
		t.Fatal(err)
	}
	return &Driver{Paths: p, Config: config.Default(), Project: "proj", Service: svc}, svc, tk, rec
}

// Before its claim, a run that continues its branch reads its latest run by
// its comments and that run's record, names the cause it answers as the
// claim's comment does, and at changes_requested reads the review the mark
// names, held as the poll holds it, from the start: a review that does not
// request changes, a mark no review has, a head on another branch, no run of
// saasy's on the ticket, a record that cannot be read, and no branch at origin
// are each refused.
func TestWhatARoundAnswersIsReadBeforeItsClaim(t *testing.T) {
	t.Parallel()
	d, _, tk, rec := roundWorld(t)
	b := config.Builder{Remote: githubRemote}
	limits := config.Limits{}.WithDefaults()
	on := map[string]string{rec.Branch: atOrigin}
	redact := roundSecrets().Redact
	host := &pullHost{pull: roundPull(rec.Branch)}
	r, err := d.branchRound(t.Context(), tk, on, b, limits, host, "mayor", redact)
	if err != nil || r.what != RoundGate || r.commit != atOrigin || r.on != "the gate's report of run `"+boundRun+"`" {
		t.Fatalf("after a gate failure: %+v, %v", r, err)
	}
	if got := roundComment(r); got != "round `<rounds>` on the gate's report of run `"+boundRun+"`" {
		t.Errorf("the claim's comment: %q", got)
	}

	asking := *tk
	asking.Status, asking.LastReview = ticket.StatusChangesRequested, "2001"
	for _, c := range []struct {
		name    string
		reviews []codehost.Review
		head    string
		want    string
	}{
		{"a request for changes", []codehost.Review{marked(codehost.VerdictChangesRequested)}, rec.Branch, ""},
		{"an approval", []codehost.Review{marked(codehost.VerdictApproved)}, rec.Branch, "does not request changes"},
		{"a mark no review has", []codehost.Review{{ID: "2002", Author: "reviewer", Verdict: codehost.VerdictChangesRequested}}, rec.Branch, "no review the host lists on the pull request is review `2001`"},
		{"a head on another branch", []codehost.Review{marked(codehost.VerdictChangesRequested)}, "agent/api/" + tk.ID + "-another", "is not read on the open pull request of the branch " + rec.Branch + ": "},
	} {
		host := &pullHost{pull: roundPull(c.head), reviews: codehost.ReviewList{Reviews: c.reviews}}
		r, err := d.branchRound(t.Context(), &asking, on, b, limits, host, "mayor", redact)
		// The latest record failed at its gate: the round answers its report
		// and then the review.
		switch {
		case c.want == "" && (err != nil || r.what != RoundGateReview || r.review == nil || r.review.ID != "2001" || r.on != "the gate's report of run `"+boundRun+"`, answering review `2001` by `reviewer`"):
			t.Errorf("%s: %+v, %v", c.name, r, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v; want %q", c.name, err, c.want)
		}
	}

	nobody := *tk
	nobody.Comments = nil
	gone := *tk
	gone.Comments = append(append([]ticket.Comment{}, tk.Comments...), ticket.Comment{Author: config.ActorSaasy, Run: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e99", Text: "a run with no record"})
	for _, c := range []struct {
		name string
		tk   *ticket.Ticket
		on   map[string]string
		want string
	}{
		{"no run of saasy's on the ticket", &nobody, on, "no run of saasy's has written on the ticket"},
		{"a record that cannot be read", &gone, on, "cannot be read"},
		{"no branch at origin at changes_requested", &asking, nil, "origin holds no branch of it"},
	} {
		if _, err := d.branchRound(t.Context(), c.tk, c.on, b, limits, host, "mayor", redact); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %q", c.name, err, c.want)
		}
	}
}

// The claim's hold, the write in place of a round's claim at a round that
// waits for the Chief's approval, moves the ticket to blocked with a record of
// this run that keeps the continued record's branch and base, names the
// ticket's round, names the branch's commit as continued_commit and continues
// that run, with no session, no verified commit, pushed not set, and no
// failure, the hold's own record (waited); its comment is the wait's, naming
// the round, the review the mark holds, the two ways on, and the commit, and
// the run's ID is announced. A new run's names no branch. At a round approved
// under the lock it is refused and writes nothing.
func TestTheHoldsWriteKeepsTheContinuedRecordsBranch(t *testing.T) {
	t.Parallel()
	d, svc, _, rec := roundWorld(t)
	rec.Round = 2
	var announced []string
	d.Announce = func(id string) { announced = append(announced, id) }
	const holdRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e50"
	r := &branchRound{continued: rec, branch: rec.Branch, commit: atOrigin, what: RoundGate, on: "the gate's report of run `" + boundRun + "`"}
	write := func(approved int, r *branchRound) (*ticket.Ticket, *attempt, error) {
		tk, err := svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "waits", Status: ticket.StatusChangesRequested, Rounds: 3, Approved: approved, LastReview: "2001"})
		if err != nil {
			t.Fatal(err)
		}
		base := ticket.RunRecord{RunID: holdRun, Ticket: tk.ID, BuilderPart: ticket.BuilderPart{Builder: "api"}, RunEntry: claude, Attempt: ticket.AttemptRound, StartedAt: time.Now().UTC()}
		a := &attempt{ctx: t.Context(), own: svc.As(config.ActorSaasy, holdRun), rec: holdRecord(base, r), res: &Result{}, now: time.Now, dir: d.Paths.Run(holdRun)}
		return tk, a, d.holdForApproval(a, tk, r, 2)
	}
	tk, a, err := write(0, r)
	got, rerr := svc.Store.ReadTicket(tk.ID)
	if err != nil || rerr != nil || got.Status != ticket.StatusBlocked || got.Rounds != 3 || a.res.Status != ticket.StatusBlocked || !a.res.Waits || a.res.Round != 3 || a.res.Branch != rec.Branch || len(announced) != 1 {
		t.Fatalf("the hold's write: %v; the ticket %+v, %v; announced %v", err, got, rerr, announced)
	}
	if want := "round `3` waits for the Chief's approval to answer review `2001`: `saasy ticket approve " + tk.ID + "`, or `saasy ticket close " + tk.ID + "`; the branch is at `aaaaaaaaaa`"; got.Comments[0].Text != want {
		t.Errorf("the comment: %q", got.Comments[0].Text)
	}
	written, err := svc.Store.ReadRun(holdRun)
	if err != nil || !waited(written) || written.ContinuedCommit != atOrigin || written.VerifiedCommit != "" || written.Pushed || written.Round != 3 ||
		written.Branch != rec.Branch || written.BaseCommit != rec.BaseCommit || written.Continues != boundRun || written.SessionEnd != "" {
		t.Errorf("the hold's record: %+v, %v", written, err)
	}
	if end := heldEnded(a.res, tk.ID, r); !strings.Contains(end.Error(), "started no session: round 3 waits for the Chief's approval, so the ticket is blocked, its branch "+rec.Branch+" at origin at aaaaaaaaaa. `saasy ticket approve "+tk.ID+"` approves that round, or `saasy ticket close "+tk.ID+"` ends it") {
		t.Errorf("the run's end: %v", end)
	}

	fresh, a, err := write(0, nil)
	if written, rerr := svc.Store.ReadRun(holdRun); err != nil || rerr != nil || written.Ticket != fresh.ID || written.Branch != "" || written.Continues != "" || a.res.Branch != "" || !strings.HasSuffix(mustTicket(t, svc, fresh.ID).Comments[0].Text, "`saasy ticket close "+fresh.ID+"`") {
		t.Errorf("a new run's hold: %v; the record %+v, %v", err, written, rerr)
	}

	approved, _, err := write(3, r)
	var refused *ticket.ApprovedError
	if got, _ := svc.Store.ReadTicket(approved.ID); !errors.As(err, &refused) || got.Status != ticket.StatusChangesRequested || len(got.Comments) != 0 || len(announced) != 2 {
		t.Errorf("at a round approved: %v; the ticket %+v", err, got)
	}
}

// mustTicket is ticket id as svc's records hold it.
func mustTicket(t *testing.T, svc *ticket.Service, id string) *ticket.Ticket {
	t.Helper()
	tk, err := svc.Store.ReadTicket(id)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// A round's session the vendor cut short with nothing committed returns its
// ticket to the status the claim took it from, its record failed with its
// continued commit and the pull request it continued under, the comment saying
// so; any other run's fails as before.
func TestARoundThatCommittedNothingGoesBackWithItsPullRequest(t *testing.T) {
	t.Parallel()
	_, a, _ := blockedAt(t)
	a.rec.VerifiedCommit, a.rec.Pushed, a.rec.ContinuedCommit, a.rec.Round, a.rec.SessionEnd = "", false, continued, 2, ticket.SessionServer
	a.back, a.pull = ticket.StatusChangesRequested, "https://github.com/org/api/pull/7"
	res, err := a.failBack(StageCollect, "it committed nothing")
	got, rerr := a.own.Store.ReadTicket(a.rec.Ticket)
	if err == nil || res.Status != ticket.StatusChangesRequested || rerr != nil || got.Status != ticket.StatusChangesRequested || !strings.Contains(err.Error(), "is changes_requested again for its next run, inside its round") {
		t.Fatalf("the round's end: %+v, %v; the ticket %+v, %v", res, err, got, rerr)
	}
	if last := got.Comments[len(got.Comments)-1].Text; !strings.Contains(last, "failed at collect") || !strings.Contains(last, "The ticket is changes_requested again, in the same round: the branch "+a.rec.Branch+" is at origin at cccccccccc") {
		t.Errorf("the comment: %q", last)
	}
	if rec, err := a.own.Store.ReadRun(boundRun); err != nil || rec.Status != ticket.StatusFailed || rec.PRURL != a.pull || rec.ContinuedCommit != continued || rec.VerifiedCommit != "" {
		t.Errorf("the record: %+v, %v", rec, err)
	}

	_, other, _ := blockedAt(t)
	if res, err := other.failBack(StageCollect, "it committed nothing"); err == nil || res.Status != ticket.StatusFailed {
		t.Errorf("a new run's end: %+v, %v", res, err)
	}
}

// keptWorld is a round at verifying that judge takes on with host, which
// answers the pull request of its branch, and whose ticket's mark is 2001.
func keptWorld(t *testing.T, host codehost.Host) (*ticket.Service, *attempt, judged) {
	t.Helper()
	svc, a, p := blockedAt(t)
	tk, err := svc.Update(t.Context(), a.rec.Ticket, "mark", func(x *ticket.Ticket) error {
		x.LastReview = "2001"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	review := marked(codehost.VerdictChangesRequested)
	return svc, a, judged{
		ticket: tk, builder: config.Builder{Remote: githubRemote}, host: host, hostRepo: codehost.Repo{Host: codehost.GitHubHost, Owner: "org", Name: "api"},
		repo:      vcs.BuilderRepo{Clone: filepath.Join(t.TempDir(), "clone")},
		collected: vcs.Collected{Branch: vcs.Branch{Name: a.rec.Branch, Ticket: tk.ID, Base: a.rec.BaseCommit}, Tip: atOrigin},
		runDir:    p.Run(boundRun), home: t.TempDir(), warn: func(string, ...any) {},
		round: 2, review: &review,
	}
}

// A round whose continued record names a pull request the host answers open
// opens no second one; its record names the same, its ticket moves to
// in_review with the mark left as it was and the comment "round <n> pushed
// <commit>", and the review it answered is requested again of its author. A
// refusal of the request, a 422, is a warning on the ticket and the run's,
// never a failure. One merged or closed is opened anew as a first run's, the
// mark cleared; one whose head is another branch fails the run at
// pull-request.
func TestARoundKeepsItsOpenPullRequestAndAsksTheReviewerAgain(t *testing.T) {
	t.Parallel()
	for _, refused := range []error{nil, errors.New("GitHub answered 422: Reviews may only be requested from collaborators")} {
		host := &pullHost{requestErr: refused}
		svc, a, j := keptWorld(t, host)
		var warned []string
		j.warn = func(format string, args ...any) { warned = append(warned, fmt.Sprintf(format, args...)) }
		host.pull = roundPull(a.rec.Branch)
		d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
		res, err := d.judge(a, j, j.ticket, "")
		got, rerr := svc.Store.ReadTicket(a.rec.Ticket)
		if err != nil || res.Status != ticket.StatusInReview || res.PRURL != keptPR || rerr != nil || got.Status != ticket.StatusInReview || got.LastReview != "2001" || host.opened != 0 {
			t.Fatalf("refused %v: %+v, %v; the ticket %+v, %v; %d opened", refused, res, err, got, rerr, host.opened)
		}
		last := got.Comments[len(got.Comments)-1].Text
		if !strings.HasPrefix(last, "round `2` pushed `aaaaaaaaaa`") || len(host.requested) != 1 || host.requested[0] != "7: reviewer" {
			t.Errorf("refused %v: the comment %q; requested %v", refused, last, host.requested)
		}
		if rec, err := svc.Store.ReadRun(boundRun); err != nil || rec.PRURL != keptPR || rec.Status != ticket.StatusInReview {
			t.Errorf("refused %v: the record %+v, %v", refused, rec, err)
		}
		said := slices.ContainsFunc(warned, func(w string) bool { return strings.Contains(w, "was not requested again") })
		if (refused != nil) != said || (refused != nil && !strings.Contains(last, "GitHub answered 422")) {
			t.Errorf("refused %v: warned %q; the comment %q", refused, warned, last)
		}
	}

	host := &pullHost{movedHost: movedHost{head: atOrigin}}
	svc, a, j := keptWorld(t, host)
	host.pull = roundPull(a.rec.Branch)
	host.pull.State = codehost.PullClosed
	d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
	if res, err := d.judge(a, j, j.ticket, ""); err != nil || res.Status != ticket.StatusInReview || host.opened != 1 || len(host.requested) != 0 {
		t.Errorf("a closed pull request: %+v, %v; %d opened, requested %v", res, err, host.opened, host.requested)
	}
	if got, _ := svc.Store.ReadTicket(a.rec.Ticket); got.LastReview != "" {
		t.Errorf("the mark of a new pull request: %q", got.LastReview)
	}

	host = &pullHost{}
	_, a, j = keptWorld(t, host)
	host.pull = roundPull("agent/api/" + j.ticket.ID + "-another")
	if res, err := d.judge(a, j, j.ticket, ""); err == nil || res.Failure == nil || res.Failure.Stage != StagePR || host.opened != 0 || !strings.Contains(err.Error(), "is not kept") {
		t.Errorf("a head on another branch: %+v, %v; %d opened", res, err, host.opened)
	}
}

// A gate-again of a continued run: the printed run says a round apart from a
// gate-again by its attempt, the round with the ticket's round, the run it
// continued and the commit, and its own session; "none of its own" is a
// gate-again's alone, a first run's gate-again, whose record names round 1 and
// the run it continues, among them; a first run says its round.
func TestThePrintedRunSaysARoundApartFromAGateAgain(t *testing.T) {
	t.Parallel()
	round := Result{Ticket: "ex-3f9a1c2", RunID: boundRun, Status: ticket.StatusInReview, Continues: continuedRunID, Attempt: ticket.AttemptRound, Round: 2, ContinuedCommit: continued, Turns: 7, CostUSD: 0.42}
	again := Result{Ticket: "ex-3f9a1c2", RunID: boundRun, Status: ticket.StatusInReview, Continues: continuedRunID, GateAgain: true, Attempt: ticket.AttemptFirst, Round: 1}
	first := Result{Ticket: "ex-3f9a1c2", RunID: boundRun, Status: ticket.StatusInReview, Attempt: ticket.AttemptFirst, Round: 1, Turns: 7}
	var b strings.Builder
	redact := roundSecrets().Redact
	printResult(&b, cli.Palette{}, round, redact)
	if got := b.String(); !strings.Contains(got, "round    2, continuing run "+continuedRunID+" at cccccccccc\n") || !strings.Contains(got, "session  7 turns, $0.42") || strings.Contains(got, "none of its own") {
		t.Errorf("a round:\n%s", got)
	}
	b.Reset()
	printResult(&b, cli.Palette{}, again, redact)
	if got := b.String(); !strings.Contains(got, "session  none of its own: it judged again the commit of run "+continuedRunID) || strings.Contains(got, "round ") {
		t.Errorf("a gate-again:\n%s", got)
	}
	b.Reset()
	printResult(&b, cli.Palette{}, first, redact)
	if got := b.String(); !strings.Contains(got, "round    1\n") || !strings.Contains(got, "session  7 turns") || strings.Contains(got, "continuing") {
		t.Errorf("a first run:\n%s", got)
	}
}

// The hold's write and the limit's: the hold's printed run says it started no
// session because the ticket's round waits for the Chief's approval, never as
// a gate-again's, and names the round, a round's with the run it would have
// continued, a new run's alone; the limit's names the ticket's round its runs
// reached their limit in, the same way; and the round line says the record's
// text through the run's redaction.
func TestThePrintedRunSaysTheHoldsWrite(t *testing.T) {
	t.Parallel()
	redact := roundSecrets().Redact
	for name, c := range map[string]struct {
		res        Result
		want, says string
	}{
		"a round's hold":    {Result{Continues: continuedRunID, Attempt: ticket.AttemptRound, Round: 3, Waits: true}, "round    3, waiting for the Chief's approval, after run " + continuedRunID + " at cccccccccc\n", "session  none of its own: the ticket's round waits for the Chief's approval\n"},
		"a new run's hold":  {Result{Attempt: ticket.AttemptAgain, Round: 3, Waits: true}, "round    3, waiting for the Chief's approval\n", "session  none of its own: the ticket's round waits for the Chief's approval\n"},
		"a round's limit":   {Result{Continues: continuedRunID, Attempt: ticket.AttemptRound, Round: 2, AtLimit: true}, "round    2: its runs reached their limit after run " + continuedRunID + " at cccccccccc\n", "session  none of its own: the ticket's round is at its runs' limit\n"},
		"a new run's limit": {Result{Attempt: ticket.AttemptAgain, Round: 2, AtLimit: true}, "round    2: its runs reached their limit\n", "session  none of its own: the ticket's round is at its runs' limit\n"},
	} {
		var b strings.Builder
		c.res.Ticket, c.res.RunID, c.res.Status, c.res.ContinuedCommit = "ex-3f9a1c2", boundRun, ticket.StatusBlocked, continued
		printResult(&b, cli.Palette{}, c.res, redact)
		if got := b.String(); !strings.Contains(got, c.want) || !strings.Contains(got, c.says) || strings.Contains(got, "judged again") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
	var b strings.Builder
	printResult(&b, cli.Palette{}, Result{Ticket: "ex-3f9a1c2", Status: ticket.StatusInReview, Continues: "run-of-" + testGitHub, Attempt: ticket.AttemptRound, Round: 2, ContinuedCommit: continued}, redact)
	if got := b.String(); strings.Contains(got, testGitHub) || !strings.Contains(got, "removed]") {
		t.Errorf("a secret in the round line:\n%s", got)
	}
}

// A gate-again of a continued run: a record had a session of its own where it
// names session_end, or, written before it, is a new run's that names no run
// it continues; a first run's gate-again, which names round 1, and the limit's
// records, a round's and a new run's, had none; and origin may hold the last
// run's branch at its verified commit, or, for a round whose push did not
// land, at the commit it continued, and nowhere else.
func TestAGateAgainTakesTheRoundAsTheSessionsRun(t *testing.T) {
	t.Parallel()
	limit := func(attempt string) ticket.RunRecord {
		return ticket.RunRecord{Attempt: attempt, Status: ticket.StatusBlocked, BuilderPart: ticket.BuilderPart{Round: 2, ContinuedCommit: continued}}
	}
	for _, c := range []struct {
		rec  ticket.RunRecord
		want bool
	}{
		{ticket.RunRecord{}, true},
		{ticket.RunRecord{SessionEnd: ticket.SessionSuccess, BuilderPart: ticket.BuilderPart{Continues: boundRun}}, true},
		{ticket.RunRecord{BuilderPart: ticket.BuilderPart{Continues: boundRun}}, false},
		{ticket.RunRecord{Attempt: ticket.AttemptFirst, BuilderPart: ticket.BuilderPart{Continues: boundRun, Round: 1, VerifiedCommit: atOrigin}}, false},
		{limit(ticket.AttemptRound), false},
		{limit(ticket.AttemptAgain), false},
	} {
		if got := hadSession(&c.rec); got != c.want {
			t.Errorf("hadSession(%+v) = %v", c.rec, got)
		}
	}
	const branch = "agent/api/ex-3f9a1c2"
	round := &ticket.RunRecord{BuilderPart: ticket.BuilderPart{Branch: branch, VerifiedCommit: atOrigin, ContinuedCommit: continued}}
	pushed := *round
	pushed.Pushed = true
	first := &ticket.RunRecord{BuilderPart: ticket.BuilderPart{Branch: branch, VerifiedCommit: atOrigin}}
	for _, c := range []struct {
		name string
		on   map[string]string
		prev *ticket.RunRecord
		want bool
	}{
		{"nothing at origin", nil, round, true},
		{"at the verified commit", map[string]string{branch: atOrigin}, round, true},
		{"a round's push that did not land", map[string]string{branch: continued}, round, true},
		{"the continued commit of a round that says pushed", map[string]string{branch: continued}, &pushed, false},
		{"the continued commit of a first run, which names none", map[string]string{branch: continued}, first, false},
		{"a third commit", map[string]string{branch: pastIt}, round, false},
		{"another branch of the ticket", map[string]string{branch + "-x": atOrigin}, round, false},
	} {
		if _, _, ok := originHolds(c.on, c.prev); ok != c.want {
			t.Errorf("%s: held %v, want %v", c.name, ok, c.want)
		}
	}
}

// Where origin holds no branch of the ticket, a gate-again refuses a last run
// whose record says pushed or names the commit a round continued, either
// proving the branch was at origin, and says which, pushed's words where it
// says both; one that names neither, a first run's whose push never landed, is
// taken up; and with a branch of the ticket at origin, the refusal is
// originHolds's to make.
func TestAGateAgainIsRefusedWhereTheRecordShowsTheBranchWasAtOrigin(t *testing.T) {
	t.Parallel()
	const branch = "agent/api/ex-3f9a1c2"
	pushed := "its last run, " + boundRun + ", pushed commit aaaaaaaaaa to " + branch + ", and origin holds no branch of the ticket now: the branch was deleted on the code host since, a person's act"
	round := "its last run, " + boundRun + ", continued " + branch + " at commit cccccccccc, where origin held it at the round's claim, and origin holds no branch of the ticket now: the branch was deleted on the code host since, a person's act"
	for _, c := range []struct {
		name, continued string
		pushed          bool
		want            string
	}{
		{"pushed", "", true, pushed},
		{"continued_commit", continued, false, round},
		{"both", continued, true, pushed},
		{"neither", "", false, ""},
	} {
		prev := &ticket.RunRecord{RunID: boundRun, BuilderPart: ticket.BuilderPart{Branch: branch, VerifiedCommit: atOrigin, Pushed: c.pushed, ContinuedCommit: c.continued, PRURL: keptPR}}
		got := deletedSince(nil, prev, "ex-3f9a1c2")
		if !strings.HasPrefix(got, c.want) || (c.want == "") != (got == "") ||
			(got != "" && !strings.HasSuffix(got, ". Look at the pull request "+keptPR+"; `saasy ticket update ex-3f9a1c2 --status ready` runs the ticket anew on a new branch")) {
			t.Errorf("%s, no branch at origin: %q", c.name, got)
		}
		if got := deletedSince(map[string]string{branch: atOrigin}, prev, "ex-3f9a1c2"); got != "" {
			t.Errorf("%s, a branch at origin: %q", c.name, got)
		}
	}
}

// Of a round's sessions that committed nothing, only the machine's own ends,
// the vendor's and an interrupt's, send the ticket back to where its claim
// took it from, the record keeping the pull request; every other end fails and
// waits, its record naming the pull request the round kept as every end of a
// round does, its comment naming the way on, a person's ready, and never
// in_review, after a review too.
func TestOnlyTheMachinesOwnEndsSendARoundBack(t *testing.T) {
	t.Parallel()
	ends := []string{ticket.SessionSuccess, ticket.SessionDeclared, ticket.SessionCap, ticket.SessionTimeLimit, ticket.SessionOwnTimeLimit, ticket.SessionStopped, ticket.SessionUntrusted, ticket.SessionServer, ticket.SessionInterrupt}
	for _, end := range ends {
		for _, back := range []string{ticket.StatusChangesRequested, ticket.StatusReady} {
			svc, a, _ := blockedAt(t)
			a.rec.VerifiedCommit, a.rec.Pushed, a.rec.ContinuedCommit, a.rec.SessionEnd = "", false, continued, end
			a.back, a.pull = back, keptPR
			res, err := a.failBack(StageSession, "it committed nothing")
			got, _ := svc.Store.ReadTicket(a.rec.Ticket)
			rec, rerr := svc.Store.ReadRun(boundRun)
			last := got.Comments[len(got.Comments)-1].Text
			ready := "`saasy ticket update " + got.ID + " --status ready` continues the branch from cccccccccc."
			switch want := end == ticket.SessionServer || end == ticket.SessionInterrupt; {
			case want != sentBack(end):
				t.Errorf("%s: sentBack says %v", end, sentBack(end))
			case want && (err == nil || res.Status != back || got.Status != back || rerr != nil || rec.Status != ticket.StatusFailed || rec.PRURL != keptPR):
				t.Errorf("%s from %s: %+v, %v; the ticket at %s; the record %+v", end, back, res, err, got.Status, rec)
			case !want && (err == nil || res.Status != ticket.StatusFailed || got.Status != ticket.StatusFailed || rerr != nil || rec.PRURL != keptPR || !strings.HasSuffix(last, ready) || strings.Contains(last, "in_review")):
				t.Errorf("%s from %s: %+v, %v; the ticket at %s, its comment %q; the record %+v", end, back, res, err, got.Status, last, rec)
			}
		}
	}
}

// A round sent back whose write is refused, the ticket moved by someone else,
// leaves the ticket as it stands, and this machine's copy of the record failed
// with no pull request on it, as a failure the daemon writes from it names
// none (FailDead).
func TestASentBackRoundWhoseWriteFailedKeepsNoPullRequest(t *testing.T) {
	t.Parallel()
	svc, a, p := blockedAt(t)
	a.rec.VerifiedCommit, a.rec.Pushed, a.rec.ContinuedCommit, a.rec.SessionEnd = "", false, continued, ticket.SessionServer
	a.back, a.pull = ticket.StatusReady, keptPR
	if _, err := svc.Update(t.Context(), a.rec.Ticket, "a person's move", func(x *ticket.Ticket) error {
		x.Status = ticket.StatusInReview
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err := a.failBack(StageSession, "it committed nothing")
	got, _ := svc.Store.ReadTicket(a.rec.Ticket)
	kept, kerr := Kept(p, boundRun)
	if err == nil || !strings.Contains(err.Error(), "could not be recorded") || got.Status != ticket.StatusInReview || kerr != nil || kept.Status != ticket.StatusFailed || kept.PRURL != "" || kept.Failure == nil {
		t.Errorf("the refused write: %v; the ticket at %s; the kept copy %+v, %v", err, got.Status, kept, kerr)
	}
}

// At changes_requested the review is read on the pull request the host answers
// open for the branch, not on the record's pr_url, and a branch with none
// open, its pull request merged, is refused before the claim with the way on,
// nothing recorded. The way on says the poll moves the ticket only where its
// latest record names the pull request, and a person otherwise.
func TestARoundAtChangesRequestedWithNoOpenPullRequestIsRefused(t *testing.T) {
	t.Parallel()
	d, svc, tk, rec := roundWorld(t)
	asking := *tk
	asking.Status, asking.LastReview = ticket.StatusChangesRequested, "2001"
	host := &pullHost{pull: roundPull(rec.Branch), reviews: codehost.ReviewList{Reviews: []codehost.Review{marked(codehost.VerdictChangesRequested)}}}
	host.pull.State = codehost.PullMerged
	runs := len(svc.Store.RunsOf(tk.ID))
	_, err := d.branchRound(t.Context(), &asking, map[string]string{rec.Branch: atOrigin}, config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults(), host, "mayor", roundSecrets().Redact)
	got, _ := svc.Store.ReadTicket(tk.ID)
	if err == nil || !strings.Contains(err.Error(), "no pull request is open for the branch into main: the poll moves the ticket after a merge or a close only where its latest record names that pull request (pr_url), and a person settles it otherwise") ||
		len(svc.Store.RunsOf(tk.ID)) != runs || got.Version != tk.Version {
		t.Errorf("a merged pull request at changes_requested: %v; the ticket at version %d (was %d)", err, got.Version, tk.Version)
	}
}

// sentBackRun is a round the vendor cut short with nothing committed, after
// roundWorld's run failed at its gate.
const sentBackRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e70"

// After a round the machine cut short, the next round at ready continues the
// branch at the commit that round's record names and builds its input from the
// record that round continued, read once: a gate-failed record, then a
// vendor-cut round's, gives the gate's report again. A record it names that
// cannot be read is refused before the claim, and no branch is called a
// person's work for it.
func TestTheRoundAfterASentBackRoundAnswersWhatThatRoundWas(t *testing.T) {
	t.Parallel()
	d, svc, _, rec := roundWorld(t)
	sent := *rec
	sent.RunID, sent.Continues, sent.Round, sent.ContinuedCommit, sent.SessionEnd = sentBackRun, boundRun, 1, atOrigin, ticket.SessionServer
	sent.VerifiedCommit, sent.Pushed, sent.Failure = "", false, &ticket.RunFailure{Stage: StageSession, Reason: "the vendor ended it. It committed nothing"}
	if err := svc.WriteRun(t.Context(), &sent); err != nil {
		t.Fatal(err)
	}
	tk, err := svc.As(config.ActorSaasy, sentBackRun).Comment(t.Context(), rec.Ticket, "Run failed at session.")
	if err != nil {
		t.Fatal(err)
	}
	ready := *tk
	ready.Status = ticket.StatusReady
	on, b, limits, redact := map[string]string{rec.Branch: atOrigin}, config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults(), roundSecrets().Redact
	r, err := d.branchRound(t.Context(), &ready, on, b, limits, &pullHost{}, "mayor", redact)
	if err != nil || r.what != RoundGate || r.on != "the gate's report of run `"+boundRun+"`" || r.continued.RunID != sentBackRun || r.input.RunID != boundRun || r.commit != atOrigin {
		t.Fatalf("after a sent-back round: %+v, %v", r, err)
	}
	sent.Continues = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e99"
	if err := svc.WriteRun(t.Context(), &sent); err != nil {
		t.Fatal(err)
	}
	if _, err := d.branchRound(t.Context(), &ready, on, b, limits, &pullHost{}, "mayor", redact); err == nil || !strings.Contains(err.Error(), "cannot be read") ||
		!strings.Contains(err.Error(), "delete no branch of the ticket before then") || strings.Contains(err.Error(), "is a person's work") {
		t.Errorf("a continued record that cannot be read: %v", err)
	}
}

// The redaction's order: a refusal before the claim says a record's text made
// printable, then with the run's secrets taken out: a record whose branch
// carries one prints the redaction's mark in its place.
func TestARoundsRefusalSaysTheRecordsTextRedacted(t *testing.T) {
	t.Parallel()
	d, svc, tk, rec := roundWorld(t)
	branch := rec.Branch
	rec.Branch = branch + "-" + testGitHub
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	_, err := d.branchRound(t.Context(), tk, map[string]string{branch: atOrigin}, config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults(), &pullHost{}, "mayor", roundSecrets().Redact)
	if err == nil || strings.Contains(err.Error(), testGitHub) || !strings.Contains(err.Error(), branch+"-[the GitHub token (GH_TOKEN) removed]") || !strings.Contains(err.Error(), "is not continued; a branch at origin") {
		t.Errorf("a record's branch with a secret: %v", err)
	}
}

// A round whose claim was refused as moved reads its ticket again and builds
// its round anew from it, as it reads now, a person's ready keeping its round;
// one whose latest record no longer says the branch is where the clone was
// made is refused.
func TestARoundIsBuiltAgainAfterItsClaimMoved(t *testing.T) {
	t.Parallel()
	d, svc, tk, rec := roundWorld(t)
	tk, err := svc.Update(t.Context(), tk.ID, "ready, two rounds in", func(x *ticket.Ticket) error {
		x.Status, x.Rounds = ticket.StatusReady, 2
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	on, b, limits, redact := map[string]string{rec.Branch: atOrigin}, config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults(), roundSecrets().Redact
	r, err := d.branchRound(t.Context(), tk, on, b, limits, &pullHost{}, "mayor", redact)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetStatus(t.Context(), tk.ID, ticket.StatusReady); err != nil {
		t.Fatal(err)
	}
	read, again := tk, r
	if err := d.roundAgain(t.Context(), &read, &again, on, b, limits, &pullHost{}, "mayor", redact); err != nil || read.Rounds != 2 || read.Version != tk.Version+1 || again == r || again.commit != r.commit {
		t.Fatalf("built again: the ticket at %d rounds, version %d, %v", read.Rounds, read.Version, err)
	}
	rec.BaseCommit = strings.Repeat("d", 40)
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	read, again = tk, r
	if err := d.roundAgain(t.Context(), &read, &again, on, b, limits, &pullHost{}, "mayor", redact); err == nil || !strings.Contains(err.Error(), "does not say the branch is where the clone was made") || read != tk || again != r {
		t.Errorf("a record that moved: %v", err)
	}
}

// reportGate is a gate that answers report.
type reportGate struct{ report gate.Report }

func (g reportGate) Run(context.Context, gate.Spec) (gate.Report, error) { return g.report, nil }

// A gate that fails a commit on a pull request open for the branch is said on
// it, best effort, a refusal of that a warning on the ticket, and nothing is
// said where none is open; a pull request found open whose head is not the
// verified commit fails the run at pull-request and is told; one the host
// refuses to open as a second of its head is asked for again and kept, the
// mark left; and a run that is no round keeps the one it found with a comment
// that says so.
func TestTheOpenPullRequestIsToldKeptAndAskedForAgain(t *testing.T) {
	t.Parallel()
	failing := reportGate{gate.Report{Results: []gate.Result{{Check: "test", Passed: false, Detail: "it failed"}, {Check: "lint", Passed: true}}}}
	d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: failing, Project: "proj"}
	for _, refused := range []error{nil, errors.New("commenting on pull request 7 of org/api: GitHub answered 403")} {
		host := &pullHost{}
		host.refused = refused
		svc, a, j := keptWorld(t, host)
		host.pull = roundPull(a.rec.Branch)
		res, err := d.judge(a, j, j.ticket, "")
		got, _ := svc.Store.ReadTicket(a.rec.Ticket)
		last := got.Comments[len(got.Comments)-1].Text
		if err == nil || res.Failure == nil || res.Failure.Stage != StageGate || len(host.said) != 1 || host.opened != 0 ||
			host.said[0] != "7: saasy run "+boundRun+" pushed commit "+atOrigin+", and its gate judged it and failed it (the checks that failed: test). It is not to be merged as it stands: the ticket's next round continues this branch, a gate-again judges this commit again, or the ticket waits for a person." ||
			strings.Contains(last, "was not told that the gate failed") != (refused != nil) {
			t.Errorf("refused %v: %+v, %v; said %q; the comment %q", refused, res, err, host.said, last)
		}
	}
	host := &movedHost{}
	_, a, j := keptWorld(t, host)
	if res, err := d.judge(a, j, j.ticket, ""); err == nil || res.Failure == nil || res.Failure.Stage != StageGate || len(host.said) != 0 {
		t.Errorf("a gate failure with none open: %+v, %v; said %q", res, err, host.said)
	}

	d.Gate = passingGate{}
	moved := &pullHost{}
	_, a, j = keptWorld(t, moved)
	moved.pull = roundPull(a.rec.Branch)
	moved.pull.Head = pastIt
	if res, err := d.judge(a, j, j.ticket, ""); err == nil || res.Failure == nil || res.Failure.Stage != StagePR || len(moved.said) != 1 || !strings.Contains(moved.said[0], "the host answers this pull request's head as "+pastIt) || moved.opened != 0 {
		t.Errorf("a head elsewhere: %+v, %v; said %q", res, err, moved.said)
	}

	raced := &pullHost{unlisted: true}
	svc, a, j := keptWorld(t, raced)
	raced.pull = roundPull(a.rec.Branch)
	j.round, j.review = 0, nil
	res, err := d.judge(a, j, j.ticket, "")
	got, _ := svc.Store.ReadTicket(a.rec.Ticket)
	if err != nil || res.Status != ticket.StatusInReview || res.PRURL != keptPR || raced.opened != 0 || got.LastReview != "2001" ||
		got.Comments[len(got.Comments)-1].Text != "run `"+boundRun+"` keeps the pull request `"+keptPR+"`" {
		t.Errorf("the read-back after a 422: %+v, %v; the ticket %+v", res, err, got)
	}
}

// The pull request a round found open before its gate is asked for again by
// its number after a gate that passed, and the host's answer then decides:
// open into main at the verified commit, it is kept; its head moved during the
// gate, whatever its state, the run fails at pull-request and says so on it;
// at the verified commit and merged, closed, or into another base, nothing is
// opened and no review asked again, the record names it, and the ticket goes
// to in_review for the poll to settle, the mark left; a second answer that
// fails the hold, or a host that does not answer it, fails the run at
// pull-request as the first ask's would, its record naming the pull request it
// found open (every plain failure end names the one the run had).
func TestTheKeptPullRequestIsAskedForAgainAfterTheGate(t *testing.T) {
	t.Parallel()
	d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
	moved := "the host answers this pull request's head as " + pastIt
	for _, c := range []struct {
		name     string
		again    func(pr *codehost.PullState)
		againErr error
		status   string
		comment  string
		told     string
	}{
		{"open into main at the commit", func(*codehost.PullState) {}, nil, ticket.StatusInReview, "round `2` pushed `aaaaaaaaaa`", ""},
		{"its head moved during the gate", func(pr *codehost.PullState) { pr.Head = pastIt }, nil, ticket.StatusFailed, movedOnTheHost, moved},
		{"its head moved, and merged", func(pr *codehost.PullState) { pr.Head, pr.State = pastIt, codehost.PullMerged }, nil, ticket.StatusFailed, movedOnTheHost, moved},
		{"merged", func(pr *codehost.PullState) { pr.State = codehost.PullMerged }, nil, ticket.StatusInReview,
			"run `" + boundRun + "` found the pull request `" + keptPR + "` merged once its gate passed commit `aaaaaaaaaa`: no pull request is opened and no review asked again, and the poll settles the ticket from it, a merge to done and a close to failed", ""},
		{"closed", func(pr *codehost.PullState) { pr.State = codehost.PullClosed }, nil, ticket.StatusInReview, "`" + keptPR + "` closed without merging once its gate passed", ""},
		{"retargeted", func(pr *codehost.PullState) { pr.BaseBranch = "release" }, nil, ticket.StatusInReview, "`" + keptPR + "` open into release, not into main once its gate passed", ""},
		{"its head on another branch", func(pr *codehost.PullState) { pr.HeadBranch += "-another" }, nil, ticket.StatusFailed, "asked for again after the gate, answers another head, and it is not kept", ""},
		{"the host not answering", nil, errors.New("reading pull request 7 of org/api: GitHub answered 502"), ticket.StatusFailed,
			"the code host was not asked whole for the pull request " + keptPR + " again after the gate: reading pull request 7 of org/api: GitHub answered 502", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			host := &pullHost{againErr: c.againErr}
			svc, a, j := keptWorld(t, host)
			var warned []string
			j.warn = func(format string, args ...any) { warned = append(warned, fmt.Sprintf(format, args...)) }
			host.pull = roundPull(a.rec.Branch)
			if c.again != nil {
				again := roundPull(a.rec.Branch)
				c.again(&again)
				host.again = &again
			}
			res, err := d.judge(a, j, j.ticket, "")
			got, _ := svc.Store.ReadTicket(a.rec.Ticket)
			rec, _ := svc.Store.ReadRun(boundRun)
			last := got.Comments[len(got.Comments)-1].Text
			if host.asked != 1 || host.opened != 0 || res.Status != c.status || got.Status != c.status || got.LastReview != "2001" || !strings.Contains(last, c.comment) {
				t.Fatalf("%+v, %v; asked again %d, opened %d; the ticket at %s, its mark %q, its comment %q", res, err, host.asked, host.opened, got.Status, got.LastReview, last)
			}
			if told := len(host.said) == 1 && strings.Contains(host.said[0], c.told); (c.told == "" && len(host.said) != 0) || (c.told != "" && !told) {
				t.Errorf("said on the pull request: %q", host.said)
			}
			kept := strings.HasPrefix(c.comment, "round")
			switch {
			case c.status == ticket.StatusFailed && (err == nil || res.Failure == nil || res.Failure.Stage != StagePR || rec.PRURL != keptPR || len(host.requested) != 0):
				t.Errorf("the failure: %+v, %v; the record's pull request %q; asked again of %v", res, err, rec.PRURL, host.requested)
			case c.status == ticket.StatusFailed && c.againErr != nil && !strings.Contains(last, "--gate-again"):
				t.Errorf("a host that did not answer names no gate-again: %q", last)
			case c.status == ticket.StatusInReview && (err != nil || res.PRURL != keptPR || rec.PRURL != keptPR || rec.Status != ticket.StatusInReview):
				t.Errorf("at in_review: %+v, %v; the record %+v", res, err, rec)
			case kept && !slices.Equal(host.requested, []string{"7: reviewer"}):
				t.Errorf("a kept pull request's review is not asked again: %v", host.requested)
			case c.status == ticket.StatusInReview && !kept && (len(host.requested) != 0 || !slices.ContainsFunc(warned, func(w string) bool { return strings.Contains(w, "the poll settles the ticket") })):
				t.Errorf("a pull request the poll settles: asked again of %v; warned %q", host.requested, warned)
			}
		})
	}
}

// The risk levels, on a pull request the run keeps: where the level the
// Builder reported is above its ticket's, saasy's line is said on the kept
// pull request in a comment of its own, the run and the commit its gate passed
// with it, before the review is asked again, as the switch's line is said
// (sayExisting); at its ticket's level, or with none reported, nothing is
// said; a refused comment is a warning and the last line of the ticket's
// comment, and the run ends at in_review all the same. A pull request the run
// opens says it first in its body (TestThePullRequestIsRatedByTheRiskLevels).
func TestAKeptPullRequestIsToldItsRaisedLevel(t *testing.T) {
	t.Parallel()
	refused := errors.New("commenting on pull request 7 of org/api: GitHub answered 403")
	line := "7: saasy run " + boundRun + "'s gate passed commit " + atOrigin + ". " + aboveLine(4, 2)
	untold := "The pull request " + keptPR + " was not told that it is read at level 4, above its ticket's level 2: commenting on pull request 7 of org/api: GitHub answered 403"
	for _, c := range []struct {
		name      string
		pr, level int
		refused   error
		told      bool
	}{
		{"above its ticket's", 4, 2, nil, true},
		{"at its ticket's", 2, 2, nil, false},
		{"none reported", 0, 2, nil, false},
		{"a refused comment", 4, 2, refused, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			host := &pullHost{}
			host.refused = c.refused
			var before []int
			host.onComment = func() { before = append(before, len(host.requested)) }
			svc, a, j := keptWorld(t, host)
			var warned []string
			j.warn = func(format string, args ...any) { warned = append(warned, fmt.Sprintf(format, args...)) }
			a.rec.PRLevel, a.rec.Level = c.pr, c.level
			host.pull = roundPull(a.rec.Branch)
			d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
			res, err := d.judge(a, j, j.ticket, "")
			last := lastComment(t, svc, a)
			if err != nil || res.Status != ticket.StatusInReview || host.opened != 0 {
				t.Fatalf("%+v, %v; %d opened", res, err, host.opened)
			}
			if c.told && (!slices.Equal(host.said, []string{line}) || !slices.Equal(before, []int{0})) || !c.told && len(host.said) != 0 {
				t.Errorf("said on the pull request %q, %v of the reviews asked again before it", host.said, before)
			}
			if c.refused != nil && (!slices.Contains(warned, untold) || !strings.HasSuffix(last, "\n"+untold)) {
				t.Errorf("a refusal is a warning and the comment's last line: warned %q; the comment %q", warned, last)
			}
		})
	}
}

// Where the gate made its anti-cheat's finding a note under the ticket's
// tests_for_existing_code, a pull request the run keeps, a round's or a
// gate-again's, or settles is told the switch's line once, best effort as the
// gate's failure is said on it: a refusal is a warning and the last line of
// the ticket's comment, and the run ends at in_review all the same. With no
// switch, or with the tests failing on the base under it, nothing of it is
// said; a pull request the run opens carries the line in its body and no
// comment.
func TestAPullRequestTheRunKeepsIsToldTheSwitchsLine(t *testing.T) {
	t.Parallel()
	noting := func(existing bool) reportGate {
		return reportGate{gate.Report{Passed: true, ExistingCode: existing, Results: []gate.Result{{Check: gate.CheckAntiCheat, Passed: true}}}}
	}
	refused := errors.New("commenting on pull request 7 of org/api: GitHub answered 403")
	const untold = "The pull request " + keptPR + " was not told that the ticket's tests were not shown to fail without this change (tests_for_existing_code): commenting on pull request 7 of org/api: GitHub answered 403"
	// The line as said, its run and commit written out, so that a change to
	// existingSaid shows here.
	const line = "7: saasy run 0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10's gate passed commit aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa. " + existingLine
	reviewer := []string{"7: reviewer"}
	for _, c := range []struct {
		name             string
		switched, noted  bool
		change           func(h *pullHost, j *judged)
		refused          error
		told             bool
		comment, notWarn string
		requested        []string
	}{
		{"a round keeping its pull request under the switch", true, true, nil, nil, true, "round `2` pushed `aaaaaaaaaa`", "", reviewer},
		{"a gate-again keeping it under the switch", true, true, func(_ *pullHost, j *judged) { j.round, j.review = 0, nil }, nil, true, "run `" + boundRun + "` keeps the pull request", "", nil},
		{"a gate-again of a round claimed from changes_requested under the switch", true, true, func(h *pullHost, j *judged) {
			h.reviews = codehost.ReviewList{Reviews: []codehost.Review{marked(codehost.VerdictChangesRequested)}}
			j.round, j.review, j.reask, j.login = 0, nil, true, "mayor"
		}, nil, true, "run `" + boundRun + "` keeps the pull request", "", reviewer},
		{"a settled one under the switch", true, true, func(h *pullHost, j *judged) {
			again := roundPull(j.collected.Branch.Name)
			again.State = codehost.PullMerged
			h.again = &again
		}, nil, true, "merged once its gate passed", "", nil},
		{"no switch", false, false, nil, nil, false, "round `2` pushed `aaaaaaaaaa`", "", reviewer},
		{"the tests failing on the base under the switch", true, false, nil, nil, false, "round `2` pushed `aaaaaaaaaa`", "", reviewer},
		{"a refused comment", true, true, nil, refused, true, "round `2` pushed `aaaaaaaaaa`", untold, reviewer},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			host := &pullHost{}
			host.refused = c.refused
			// How many reviews were asked again as the line was said: none, so
			// that the reviewer asked again finds it.
			var before []int
			host.onComment = func() { before = append(before, len(host.requested)) }
			svc, a, j := keptWorld(t, host)
			var warned []string
			j.warn = func(format string, args ...any) { warned = append(warned, fmt.Sprintf(format, args...)) }
			j.ticket.TestsForExistingCode = c.switched
			host.pull = roundPull(a.rec.Branch)
			if c.change != nil {
				c.change(host, &j)
			}
			d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: noting(c.noted), Project: "proj"}
			res, err := d.judge(a, j, j.ticket, "")
			last := lastComment(t, svc, a)
			if err != nil || res.Status != ticket.StatusInReview || res.PRURL != keptPR || host.opened != 0 || !strings.Contains(last, c.comment) {
				t.Fatalf("%+v, %v; %d opened; the comment %q", res, err, host.opened, last)
			}
			told := strings.Count(strings.Join(host.said, "\n"), existingLine)
			if (c.told && (told != 1 || !slices.Equal(host.said, []string{line}))) || (!c.told && told != 0) {
				t.Errorf("said on the pull request: %q", host.said)
			}
			if !slices.Equal(host.requested, c.requested) || (c.told && !slices.Equal(before, []int{0})) {
				t.Errorf("asked again %v, %v of them before the line", host.requested, before)
			}
			if strings.Contains(last, "\n"+existingLine) != c.noted {
				t.Errorf("the ticket's comment and the switch's line: %q", last)
			}
			switch {
			case c.notWarn != "" && (!slices.Contains(warned, c.notWarn) || !strings.HasSuffix(last, "\n"+c.notWarn)):
				t.Errorf("a refusal is a warning and the comment's last line: warned %q; the comment %q", warned, last)
			case c.notWarn == "" && slices.ContainsFunc(warned, func(w string) bool { return strings.Contains(w, "was not told") }):
				t.Errorf("warned %q", warned)
			}
		})
	}

	// A pull request the run opens: the line in its body, and no comment.
	host := &pullHost{movedHost: movedHost{head: atOrigin}}
	svc, a, j := keptWorld(t, host)
	host.pull = roundPull(a.rec.Branch)
	host.pull.State = codehost.PullClosed
	d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: noting(true), Project: "proj"}
	res, err := d.judge(a, j, j.ticket, "")
	body, rerr := os.ReadFile(filepath.Join(j.runDir, pullRequestFile))
	if err != nil || res.Status != ticket.StatusInReview || host.opened != 1 || rerr != nil || len(host.said) != 0 ||
		!strings.Contains(string(body), "\n- t"+strings.TrimPrefix(existingLine, "T")+"\n") || !strings.Contains(lastComment(t, svc, a), "\n"+existingLine) {
		t.Errorf("an opened pull request: %+v, %v; %d opened; said %q; the body %v:\n%s", res, err, host.opened, host.said, rerr, body)
	}
}

// The switch's line on a settled pull request: one settled with its head at
// the commit the round continued, not at the one the gate passed
// (settledPull), is told that the gated commit is in no merge; one settled at
// the gated commit is told the line alone.
func TestAPullRequestSettledAtTheContinuedCommitIsToldTheRoundsCommitIsInNoMerge(t *testing.T) {
	t.Parallel()
	line := "saasy run 0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10's gate passed commit aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa. " + existingLine
	for _, c := range []struct{ name, head, said string }{
		{"at the commit the gate passed", atOrigin, line},
		{"at the commit the round continued", continued, line + " The pull request's head is commit cccccccccccccccccccccccccccccccccccccccc, the commit the round continued: commit aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa is on the branch and in no merge."},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			host := &pullHost{}
			_, a, j := keptWorld(t, host)
			merged := roundPull(a.rec.Branch)
			merged.State, merged.URL, merged.Head = codehost.PullMerged, keptPR, c.head
			j.open, j.existing = &merged, true
			if _, err := (&Driver{Project: "proj"}).settledPull(a, j, gate.ContractChange{}); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(host.said, []string{"7: " + c.said}) {
				t.Errorf("said on the pull request: %q", host.said)
			}
		})
	}
}

// erringGate is a gate whose own error stops it before any verdict.
type erringGate struct{ err error }

func (g erringGate) Run(context.Context, gate.Spec) (gate.Report, error) { return gate.Report{}, g.err }

// Every push no gate verdict follows is said on the pull request open for the
// branch, best effort, under the ask's own minute (unjudgedTimeout): the run,
// the commit, that no gate judged it and why in the run's words, that it is
// not to be merged as it stands, and the way on. The ends: a blocked end and a
// failure at session after the salvage's push (pushedEnd), a stop or the run's
// time limit between the push and the gate (ungated), and the gate's own
// error, on the pull request found before the gate (judge). Nothing is said
// where none is open; a refusal, and an ask the host does not answer, are a
// warning and the last line of the ticket's comment.
func TestAPushNoGateVerdictFollowsIsSaidOnThePullRequest(t *testing.T) {
	t.Parallel()
	stop := func(a *attempt, cause error) {
		ctx, cancel := context.WithCancelCause(t.Context())
		cancel(cause)
		a.ctx = ctx
	}
	vendorEnd := func(d *Driver, a *attempt, j judged) (Result, error) {
		a.rec.SessionEnd, a.rec.Outcome = ticket.SessionServer, "error_during_execution"
		return d.pushedEnd(a, j, "the session ended as \"error_during_execution\" with exit status 1", "", "")
	}
	for _, c := range []struct {
		name          string
		end           func(d *Driver, a *attempt, j judged) (Result, error)
		stage, status string
		why           string
	}{
		{"a blocked end", func(d *Driver, a *attempt, j judged) (Result, error) {
			a.rec.SessionEnd, a.rec.Outcome = ticket.SessionCap, "error_max_turns"
			return d.pushedEnd(a, j, "the session ended as \"error_max_turns\"", "the session ended as \"error_max_turns\"", ownWords(ticket.SessionCap, "error_max_turns"))
		}, "", ticket.StatusBlocked, "the session reached a cap of its own (error_max_turns)"},
		{"a failure at session", vendorEnd, StageSession, ticket.StatusFailed, "the session ended: server (error_during_execution)"},
		{"a stop before the gate", func(d *Driver, a *attempt, j judged) (Result, error) {
			a.rec.SessionEnd = ticket.SessionSuccess
			stop(a, context.Canceled)
			return d.ungated(a, j, false)
		}, StageGate, ticket.StatusFailed, "the run was interrupted"},
		{"the time limit before the gate", func(d *Driver, a *attempt, j judged) (Result, error) {
			a.rec.SessionEnd = ticket.SessionSuccess
			stop(a, &TimeLimitError{Limit: config.Duration(10 * time.Minute)})
			return d.ungated(a, j, true)
		}, StageGate, ticket.StatusFailed, "the run's time limit of 10m0s passed"},
		{"the gate's own error", func(d *Driver, a *attempt, j judged) (Result, error) {
			d.Gate = erringGate{errors.New("the gate's checkout could not be made")}
			return d.judge(a, j, j.ticket, "")
		}, StageGate, ticket.StatusFailed, "its gate could not begin"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			host := &pullHost{}
			svc, a, j := keptWorld(t, host)
			host.pull = roundPull(a.rec.Branch)
			d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
			res, err := c.end(d, a, j)
			got, _ := svc.Store.ReadTicket(a.rec.Ticket)
			want := "7: saasy run " + boundRun + " pushed commit " + atOrigin + ", and no gate judged it: " + c.why + ". It is not to be merged as it stands: a later run of the ticket judges it, or the ticket waits for a person."
			if err == nil || res.Status != c.status || got.Status != c.status || len(host.said) != 1 || host.said[0] != want || host.opened != 0 {
				t.Errorf("%+v, %v; the ticket at %s; said %q, want %q", res, err, got.Status, host.said, want)
			}
			if c.stage != "" && (res.Failure == nil || res.Failure.Stage != c.stage) {
				t.Errorf("the failure: %+v", res.Failure)
			}
		})
	}

	for _, c := range []struct {
		name  string
		host  func(h *pullHost)
		said  int
		noted string
	}{
		{"none open", func(h *pullHost) { h.pull.State = codehost.PullClosed }, 0, ""},
		{"a refusal", func(h *pullHost) {
			h.refused = errors.New("commenting on pull request 7 of org/api: GitHub answered 403")
		},
			1, "The pull request " + keptPR + " was not told that commit aaaaaaaaaa was pushed and no gate judged it: commenting on pull request 7 of org/api: GitHub answered 403"},
		{"an ask not answered", func(h *pullHost) { h.pullErr = errors.New("GitHub answered 502") },
			0, " was not told that commit aaaaaaaaaa was pushed and no gate judged it: the code host was not asked whole for the pull request open for "},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			host := &pullHost{}
			svc, a, j := keptWorld(t, host)
			var warned []string
			j.warn = func(format string, args ...any) { warned = append(warned, fmt.Sprintf(format, args...)) }
			host.pull = roundPull(a.rec.Branch)
			c.host(host)
			res, err := vendorEnd(&Driver{Project: "proj"}, a, j)
			last := lastComment(t, svc, a)
			noted := strings.Contains(last, c.noted) && len(warned) == 1 && strings.HasSuffix(last, "\n"+warned[0])
			if err == nil || res.Failure == nil || res.Failure.Stage != StageSession || len(host.said) != c.said || (c.noted != "" && !noted) || (c.noted == "" && len(warned) != 0) {
				t.Errorf("%+v, %v; said %q; warned %q; the comment %q", res, err, host.said, warned, last)
			}
		})
	}
}

// The gate's failure is said on the open pull request as pushed only where the
// run pushed the commit; a gate-again that found origin at the commit says it
// judged it.
func TestTheGatesFailureSaysPushedOnlyWhereTheRunPushed(t *testing.T) {
	t.Parallel()
	failed := []ticket.GateResult{{Check: "test", Passed: false}}
	if got := gateSaid(boundRun, atOrigin, failed, false, true); !strings.HasPrefix(got, "saasy run "+boundRun+" pushed commit "+atOrigin+", and its gate judged it and failed it (the checks that failed: test).") {
		t.Errorf("pushed: %q", got)
	}
	if got := gateSaid(boundRun, atOrigin, failed, false, false); !strings.HasPrefix(got, "saasy run "+boundRun+" judged commit "+atOrigin+", which origin held already, and its gate failed it (the checks that failed: test).") || strings.Contains(got, "pushed") {
		t.Errorf("found at origin: %q", got)
	}
	host := &pullHost{}
	_, a, j := keptWorld(t, host)
	host.pull, j.atOrigin = roundPull(a.rec.Branch), true
	d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: reportGate{gate.Report{Results: []gate.Result{{Check: "test", Detail: "it failed"}}}}, Project: "proj"}
	if _, err := d.judge(a, j, j.ticket, ""); err == nil || len(host.said) != 1 || strings.Contains(host.said[0], "pushed") || !strings.Contains(host.said[0], "which origin held already") {
		t.Errorf("a gate-again's failure: %v; said %q", err, host.said)
	}
}

// A round claimed from changes_requested keeps the URL of the pull request the
// host answered open for its review, which its record carries where the
// machine cuts its session short with nothing committed, though the record it
// continues names none; one claimed from ready keeps the one the host answers
// open for the branch, though the record names none, and never the continued
// record's.
func TestARoundSentBackFromAReviewKeepsTheHostsPullRequest(t *testing.T) {
	t.Parallel()
	d, svc, tk, rec := roundWorld(t)
	rec.PRURL = ""
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	asking := *tk
	asking.Status, asking.LastReview = ticket.StatusChangesRequested, "2001"
	on, b, limits, redact := map[string]string{rec.Branch: atOrigin}, config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults(), roundSecrets().Redact
	host := &pullHost{pull: roundPull(rec.Branch), reviews: codehost.ReviewList{Reviews: []codehost.Review{marked(codehost.VerdictChangesRequested)}}}
	r, err := d.branchRound(t.Context(), &asking, on, b, limits, host, "mayor", redact)
	if err != nil || r.pull != keptPR || r.kept() != keptPR {
		t.Fatalf("at changes_requested: %+v, %v", r, err)
	}
	ready := *tk
	ready.Status = ticket.StatusReady
	if r, err := d.branchRound(t.Context(), &ready, on, b, limits, host, "mayor", redact); err != nil || r.kept() != keptPR {
		t.Errorf("at ready, after a record that names none: %+v, %v", r, err)
	}

	_, a, _ := blockedAt(t)
	a.rec.VerifiedCommit, a.rec.Pushed, a.rec.ContinuedCommit, a.rec.SessionEnd = "", false, continued, ticket.SessionServer
	a.back, a.pull = ticket.StatusChangesRequested, r.kept()
	if res, err := a.failBack(StageSession, "it committed nothing"); err == nil || res.Status != ticket.StatusChangesRequested {
		t.Fatalf("the round sent back: %+v, %v", res, err)
	}
	if sent, err := a.own.Store.ReadRun(boundRun); err != nil || sent.PRURL != keptPR {
		t.Errorf("the sent-back record: %+v, %v", sent, err)
	}
}

// A round's pull request at its claim at ready is the host's answer, never the
// continued record's pr_url: one the record names that the host answers
// closed, none open, is kept by no round; one the host answers open is kept;
// an ask that fails keeps none, the round goes on, and its claim's comment
// says so.
func TestARoundsPullRequestAtItsClaimIsTheHostsAnswer(t *testing.T) {
	t.Parallel()
	d, _, tk, rec := roundWorld(t)
	ready := *tk
	ready.Status = ticket.StatusReady
	closed := roundPull(rec.Branch)
	closed.State = codehost.PullClosed
	for _, c := range []struct {
		name       string
		host       *pullHost
		kept, said string
	}{
		{"the record's, closed, and none open", &pullHost{pull: closed}, "", ""},
		{"one open", &pullHost{pull: roundPull(rec.Branch)}, keptPR, ""},
		{"the ask failing", &pullHost{pullErr: errors.New("asking for the open pull request: GitHub answered 502")}, "",
			"This round keeps no pull request from before its claim: the one open for " + rec.Branch + " was not had of the code host: asking for the open pull request: GitHub answered 502"},
	} {
		r, err := d.branchRound(t.Context(), &ready, map[string]string{rec.Branch: atOrigin}, config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults(), c.host, "mayor", roundSecrets().Redact)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		want := "round `<rounds>` on the gate's report of run `" + boundRun + "`"
		if c.said != "" {
			want += "\n" + c.said
		}
		if r.kept() != c.kept || r.untold != c.said || roundComment(r) != want {
			t.Errorf("%s: %+v; the claim's comment %q", c.name, r, roundComment(r))
		}
	}
}

// A round at ready after the machine's own return there, its counts left
// raised (Ticket.ReadiedByHand), asks the host by its number for the pull
// request the latest record names, held to the Builder's repository and to the
// ticket's branch: open into the base it is kept; merged, closed, or open into
// another base it is settled, nothing kept; an ask that fails, a record naming
// another repository, and a head on another branch keep none, the claim's
// comment saying why. After a person's ready, and where the record names none,
// the host's open answer rules as before, and nothing is asked by its number.
// A round read again after its claim moved, on a pull request settled since,
// is refused.
func TestARoundAfterTheMachinesReturnAsksTheRecordsPullRequestByItsNumber(t *testing.T) {
	t.Parallel()
	d, svc, tk, rec := roundWorld(t)
	// Who moved the ticket is told by the run that sent it back, and not by
	// the counts: the machine's return with both at 0, as after a first run's
	// gate failure judged again from the branch, and a person's with both
	// raised, as a hand edit or a person's ready that keeps them leaves them.
	machines, persons := *tk, *tk
	machines.Status, machines.ReturnedBy = ticket.StatusReady, rec.RunID
	persons.Status, persons.Retries, persons.Rounds = ticket.StatusReady, 1, 1
	answered := func(change func(pr *codehost.PullState)) *pullHost {
		pr := roundPull(rec.Branch)
		change(&pr)
		return &pullHost{pull: pr}
	}
	merged := func(pr *codehost.PullState) { pr.State = codehost.PullMerged }
	untold := "This round keeps no pull request from before its claim: the one the ticket's latest run names"
	for _, c := range []struct {
		name          string
		tk            *ticket.Ticket
		named         string
		host          *pullHost
		kept, settled string
		said          string
		asked         int
	}{
		{"open into main", &machines, keptPR, &pullHost{pull: roundPull(rec.Branch)}, keptPR, "", "", 1},
		{"merged", &machines, keptPR, answered(merged), "", "merged", "", 1},
		{"closed", &machines, keptPR, answered(func(pr *codehost.PullState) { pr.State = codehost.PullClosed }), "", "closed without merging", "", 1},
		{"open into another base", &machines, keptPR, answered(func(pr *codehost.PullState) { pr.BaseBranch = "release" }), "", "open into release, not into main", "", 1},
		// The host's answer alone failing keeps the record's pull request,
		// unconfirmed, for the ask after the gate; a URL not held is not said,
		// its reason alone.
		{"the ask failing", &machines, keptPR, &pullHost{pullErr: errors.New("asking for pull request 7: GitHub answered 502")}, keptPR, "",
			"This round keeps the pull request the ticket's latest run names, " + keptPR + ", unconfirmed: the code host was not asked whole for it by its number: asking for pull request 7: GitHub answered 502; it is asked again by its number after the gate, which settles or keeps it", 1},
		{"a record naming another repository", &machines, "https://github.com/other/api/pull/7", &pullHost{pull: roundPull(rec.Branch)}, "", "",
			untold + " is not asked for by its number: the record names a pull request of github.com/other/api, and builder api's remote is github.com/org/api", 0},
		{"a record whose URL does not parse", &machines, "https://github.com/other/api/pull/7/files", &pullHost{pull: roundPull(rec.Branch)}, "", "",
			untold + " is not asked for by its number: the record's pr_url does not parse: a pull request's URL is https://<host>/<owner>/<name>/pull/<number>, and this one, 41 characters, is not", 0},
		{"a head on another branch", &machines, keptPR, &pullHost{pull: roundPull("agent/api/" + tk.ID + "-another")}, "", "",
			untold + ", " + keptPR + ": the code host answers it, and it is not kept: the host answers the pull request's head as branch agent/api/" + tk.ID + "-another", 1},
		{"a person's ready, the record's merged and none open", &persons, keptPR, answered(merged), "", "", "", 0},
		{"a person's ready, one open", &persons, keptPR, &pullHost{pull: roundPull(rec.Branch)}, keptPR, "", "", 0},
		{"no pull request named, one open", &machines, "", &pullHost{pull: roundPull(rec.Branch)}, keptPR, "", "", 0},
	} {
		rec.PRURL = c.named
		if err := svc.WriteRun(t.Context(), rec); err != nil {
			t.Fatal(err)
		}
		r, err := d.branchRound(t.Context(), c.tk, map[string]string{rec.Branch: atOrigin}, config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults(), c.host, "mayor", roundSecrets().Redact)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		settled := ""
		if r.settled != nil {
			settled = settledAnswer(r, roundSecrets().Redact)
			if r.settled.URL != keptPR {
				t.Errorf("%s: the settled pull request's URL %q", c.name, r.settled.URL)
			}
		}
		if r.kept() != c.kept || settled != c.settled || !strings.HasPrefix(r.untold, c.said) || (c.said == "") != (r.untold == "") || c.host.asked != c.asked {
			t.Errorf("%s: kept %q, settled %q, untold %q, asked by its number %d times", c.name, r.kept(), settled, r.untold, c.host.asked)
		}
		if c.asked > 0 && c.host.askedFor[0] != "github.com/org/api#7" {
			t.Errorf("%s: asked for %v", c.name, c.host.askedFor)
		}
		if c.said != "" && !strings.Contains(roundComment(r), "\n"+c.said) {
			t.Errorf("%s: the claim's comment %q", c.name, roundComment(r))
		}
		if c.said != "" && c.asked == 0 && strings.Contains(r.untold, c.named) {
			t.Errorf("%s: a URL not held is said: %q", c.name, r.untold)
		}
	}

	// A round whose claim was refused as moved, read again on a pull request
	// settled since, is refused, its clone made already: the next run writes
	// the ticket in_review with none.
	rec.PRURL = keptPR
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	read, err := svc.Update(t.Context(), tk.ID, "the machine's return", func(x *ticket.Ticket) error { x.Status, x.ReturnedBy = ticket.StatusReady, rec.RunID; return nil })
	if err != nil {
		t.Fatal(err)
	}
	was := &branchRound{continued: rec, branch: rec.Branch, commit: atOrigin}
	again := was
	if err := d.roundAgain(t.Context(), &read, &again, map[string]string{rec.Branch: atOrigin}, config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults(), answered(merged), "mayor", roundSecrets().Redact); err == nil ||
		!strings.Contains(err.Error(), "has its pull request "+keptPR+" merged on the code host") || again != was {
		t.Errorf("read again on a settled pull request: %v", err)
	}
}

// The write in place of a round's claim on a pull request a person settled
// during the session the machine ended moves the ticket from ready to
// in_review, its rounds and mark as they were, with a record of this run that
// names the pull request and the ticket's round, keeps the continued record's
// branch and base, names the branch's commit as continued_commit, and has no
// session, no verified commit, and no failure, which the poll's one rule takes
// for the ticket's pull request; its comment says what the host answered, that
// a person settled it during the session the machine ended, and, the head
// being another commit than the one origin holds, both; the run's ID is
// announced, and the printed run says it started no session. After a person's
// ready it is refused, and writes nothing.
func TestASettledPullRequestIsWrittenInReviewInPlaceOfTheClaim(t *testing.T) {
	t.Parallel()
	d, svc, tk, rec := roundWorld(t)
	rec.Round = 2
	merged := roundPull(rec.Branch)
	merged.State, merged.Head, merged.URL = codehost.PullMerged, continued, keptPR
	r := &branchRound{continued: rec, branch: rec.Branch, commit: atOrigin, what: RoundGate, settled: &merged}
	var announced []string
	d.Announce = func(id string) { announced = append(announced, id) }
	write := func(run string) (*attempt, error) {
		base := ticket.RunRecord{RunID: run, Ticket: tk.ID, BuilderPart: ticket.BuilderPart{Builder: "api"}, RunEntry: claude, Attempt: ticket.AttemptRound, StartedAt: time.Now().UTC()}
		a := &attempt{ctx: t.Context(), own: svc.As(config.ActorSaasy, run), rec: settledRecord(base, r), res: &Result{Ticket: tk.ID}, now: time.Now, dir: d.Paths.Run(run), secrets: roundSecrets().held()}
		return a, d.settleAtClaim(a, tk, r)
	}
	// The machine's return to ready after run boundRun, its rounds raised.
	if _, err := svc.Update(t.Context(), tk.ID, "the machine's return", func(x *ticket.Ticket) error {
		x.Status, x.Rounds, x.LastReview, x.ReturnedBy = ticket.StatusReady, 1, "2001", rec.RunID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	const settleRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e60"
	a, err := write(settleRun)
	got, rerr := svc.Store.ReadTicket(tk.ID)
	if err != nil || rerr != nil || got.Status != ticket.StatusInReview || got.Rounds != 1 || got.LastReview != "2001" || a.res.Status != ticket.StatusInReview || !a.res.Settled || a.res.PRURL != keptPR || !slices.Equal(announced, []string{settleRun}) {
		t.Fatalf("the write: %v; the ticket %+v, %v; the result %+v; announced %v", err, got, rerr, a.res, announced)
	}
	last := got.Comments[len(got.Comments)-1]
	if want := "run `" + settleRun + "` found the pull request `" + keptPR + "` merged before its claim: the machine returned the ticket to ready after run `" + boundRun + "` ended, and a person settled the pull request during the session the machine ended. No session is started and no pull request is opened, and the poll settles the ticket from it, a merge to done and a close to failed. The host answers its head as `cccccccccc`, and origin holds the branch at `aaaaaaaaaa`"; last.Text != want || last.Author != config.ActorSaasy || last.Run != settleRun {
		t.Errorf("the comment %+v", last)
	}
	written, err := svc.Store.ReadRun(settleRun)
	if err != nil || written.Status != ticket.StatusInReview || written.PRURL != keptPR || written.Continues != boundRun || written.Round != 1 || written.ContinuedCommit != atOrigin ||
		written.Branch != rec.Branch || written.BaseCommit != rec.BaseCommit || written.VerifiedCommit != "" || written.Pushed || written.SessionEnd != "" || written.Failure != nil || written.EndedAt == nil {
		t.Errorf("the record: %+v, %v", written, err)
	}
	held := ticket.LatestPull{Ticket: got, Record: svc.Store.LatestRun(tk.ID), Project: "proj"}
	if why := held.Unheld() + held.Elsewhere(githubRemote) + held.OtherHead(merged); why != "" || held.Record.RunID != settleRun {
		t.Errorf("the poll would not take it: %s", why)
	}
	if end := settledEnded(a.res, tk.ID, r, roundSecrets().Redact); !strings.Contains(end.Error(), "started no session: the pull request "+keptPR+", which the machine's return to ready after run "+boundRun+" would have kept, is merged on the code host") {
		t.Errorf("the run's end: %v", end)
	}
	var b strings.Builder
	printResult(&b, cli.Palette{}, *a.res, roundSecrets().Redact)
	if printed := b.String(); !strings.Contains(printed, "round    1: the pull request was settled on the code host after run "+boundRun+" at aaaaaaaaaa\n") ||
		!strings.Contains(printed, "session  none of its own: a person settled the pull request during the session the machine ended\n") {
		t.Errorf("the printed run:\n%s", printed)
	}

	if _, err := svc.SetStatus(t.Context(), tk.ID, ticket.StatusReady); err != nil {
		t.Fatal(err)
	}
	before, _ := svc.Store.ReadTicket(tk.ID)
	const refusedRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e61"
	if _, err := write(refusedRun); err == nil || !strings.Contains(err.Error(), "a person set it ready since the round read it") {
		t.Errorf("after a person's ready: %v", err)
	}
	if after, _ := svc.Store.ReadTicket(tk.ID); after.Version != before.Version || after.Status != ticket.StatusReady || len(announced) != 1 {
		t.Errorf("a refused write moved the ticket: %+v", after)
	}
	if _, err := svc.Store.ReadRun(refusedRun); err == nil {
		t.Error("a refused write wrote its record")
	}
}

// A round that continues a settled record is told so in its input, as the
// cap's record is: that run started no session, a person settled the pull
// request during the session of the run it continued, and the comments given
// are those since that run started. A person's comment written during round
// 1's session, then the settle, the poll's close, and a person's ready with no
// new comment: round 3's input holds that comment and names the settle.
func TestTheRoundAfterASettledRecordIsToldOfTheSettle(t *testing.T) {
	t.Parallel()
	d, svc, tk, rec := roundWorld(t)
	b, limits := config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults()
	if _, err := svc.Comment(t.Context(), tk.ID, "I merged it by hand: rename the flag in a follow-up."); err != nil {
		t.Fatal(err)
	}
	const settleRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e70"
	settled := ticket.RunRecord{RunID: settleRun, Ticket: tk.ID, BuilderPart: ticket.BuilderPart{Builder: "api"}, RunEntry: claude, Attempt: ticket.AttemptRound, StartedAt: time.Now().Add(time.Minute)}
	r := &branchRound{continued: rec, branch: rec.Branch, commit: atOrigin}
	r.settled = &codehost.PullState{URL: keptPR, State: codehost.PullClosed}
	written := settledRecord(settled, r)
	written.Status, written.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: StageReview, Reason: "the pull request was closed without merging"}
	if err := svc.WriteRun(t.Context(), written); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.As(config.ActorSaasy, settleRun).Comment(t.Context(), tk.ID, "Run failed at review."); err != nil {
		t.Fatal(err)
	}
	read, err := svc.Update(t.Context(), tk.ID, "a person's ready", func(x *ticket.Ticket) error { x.Status, x.Rounds = ticket.StatusReady, 0; return nil })
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.branchRound(t.Context(), read, map[string]string{rec.Branch: atOrigin}, b, limits, &pullHost{}, "mayor", roundSecrets().Redact)
	if err != nil || got.earlier == nil || got.earlier.RunID != boundRun || got.on != "run `"+settleRun+"`, which started no session (its pull request settled by a person)" {
		t.Fatalf("the round: %+v, %v", got, err)
	}
	input, err := RoundSources{Ticket: read, Continued: got.input, Earlier: got.earlier, Round: 1, Machine: "host-a", Redact: roundSecrets().Redact}.End()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Run `" + settleRun + "`, which this round continues, started no session: a person settled the pull request `" + keptPR + "` on the code host during the session of run `" + boundRun + "`",
		"What the Chief or the Architect has written on the ticket since run `" + boundRun + "` started, oldest first:",
		"I merged it by hand: rename the flag in a follow-up.",
	} {
		if !strings.Contains(input.text, want) {
			t.Errorf("the input lacks %q:\n%s", want, input.text)
		}
	}
}

// A success with nothing committed fails at collect with no stop's cause on
// its record, though a stop came during its collect, which finished and found
// nothing to judge; its reason still says the stop came. A vendor's end with
// nothing committed carries the stop's cause as before.
func TestASuccessWithNothingCommittedWaitsThoughAStopCame(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ end, stage, cause string }{
		{ticket.SessionSuccess, StageCollect, ""},
		{ticket.SessionServer, StageSession, ticket.CauseInterrupt},
	} {
		svc, a, _ := blockedAt(t)
		stopped, cancel := context.WithCancel(t.Context())
		cancel()
		a.ctx, a.rec.SessionEnd, a.rec.VerifiedCommit, a.rec.Pushed = stopped, c.end, "", false
		res, err := a.failBack(c.stage, "it committed nothing")
		rec, rerr := svc.Store.ReadRun(boundRun)
		if err == nil || res.Status != ticket.StatusFailed || rerr != nil || rec.Failure == nil || rec.Failure.Cause != c.cause || !strings.HasPrefix(rec.Failure.Reason, "the run was interrupted. it committed nothing") {
			t.Errorf("%s: %+v, %v; the record's failure %+v, %v", c.end, res, err, rec.Failure, rerr)
		}
	}
}

// sentBackWorld is roundWorld's ticket after a round the vendor cut short with
// nothing committed, its record changed by change, the ticket's latest run,
// and the ticket at ready.
func sentBackWorld(t *testing.T, change func(r *ticket.RunRecord)) (*Driver, *ticket.Ticket, *ticket.RunRecord) {
	t.Helper()
	d, svc, _, rec := roundWorld(t)
	sent := *rec
	sent.RunID, sent.Continues, sent.Round, sent.ContinuedCommit, sent.SessionEnd = sentBackRun, boundRun, 1, atOrigin, ticket.SessionServer
	sent.VerifiedCommit, sent.Pushed, sent.Failure = "", false, &ticket.RunFailure{Stage: StageSession, Reason: "the vendor ended it. It committed nothing"}
	change(&sent)
	if err := svc.WriteRun(t.Context(), &sent); err != nil {
		t.Fatal(err)
	}
	tk, err := svc.As(config.ActorSaasy, sentBackRun).Comment(t.Context(), rec.Ticket, "Run failed.")
	if err != nil {
		t.Fatal(err)
	}
	tk.Status = ticket.StatusReady
	return d, tk, &sent
}

// A sent-back record is told by its own shape, failed at session with no
// commit verified and none refused; a refused salvage, failed at session with
// refused_commit, and the poll's close of a sent-back record, failed at
// review, are not one, and the next round's input after either is that record
// itself.
func TestASentBackRecordIsToldByItsOwnShape(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		change func(r *ticket.RunRecord)
		sent   bool
	}{
		{"sent back", func(*ticket.RunRecord) {}, true},
		{"a refused salvage", func(r *ticket.RunRecord) { r.RefusedCommit = pastIt }, false},
		{"the poll's close of a sent-back record", func(r *ticket.RunRecord) {
			r.Failure = &ticket.RunFailure{Stage: StageReview, Reason: "the pull request was closed without merging"}
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d, tk, sent := sentBackWorld(t, c.change)
			input := sentBackRun
			if c.sent {
				input = boundRun
			}
			r, err := d.branchRound(t.Context(), tk, map[string]string{sent.Branch: atOrigin}, config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults(), &pullHost{}, "mayor", roundSecrets().Redact)
			if SentBackRecord(sent) != c.sent || err != nil || r.continued.RunID != sentBackRun || r.input.RunID != input {
				t.Errorf("sent back %v: %+v, %v", SentBackRecord(sent), r, err)
			}
		})
	}
}

// apiAndWeb is a charter that registers api and web on one repository,
// the one a round's pull request is held to, and ops on another.
func apiAndWeb() *charter.Charter {
	return &charter.Charter{Builders: config.Builders{
		"api": {Remote: githubRemote}, "web": {Remote: githubRemote}, "ops": {Remote: "git@github.com:org/ops.git"},
	}}
}

// The record a round's input is read from after a sent-back round is held
// before the claim to the ticket and the Builders on its repository: that of
// another of them, whose round the machine cut short after it, is read, and
// one of another ticket, of a Builder on another repository or no longer
// registered, or of a shadow is refused with unread's words, no branch called
// a person's work for it.
func TestTheInputsRecordIsHeldToTheTicket(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(r *ticket.RunRecord)
		want   string // "" where the round is built from it
	}{
		"another Builder's on the repository": {func(r *ticket.RunRecord) { r.Builder = "web" }, ""},
		"another ticket's":                    {func(r *ticket.RunRecord) { r.Ticket = "ex-0000000" }, "is recorded for ticket ex-0000000 "},
		"a Builder's of another repository":   {func(r *ticket.RunRecord) { r.Builder = "ops" }, "is recorded for builder ops, which is neither this ticket's, api, nor another registered on its repository"},
		"a Builder's no longer registered":    {func(r *ticket.RunRecord) { r.Builder = "gone" }, "is recorded for builder gone, which is neither"},
		"a shadow's": {func(r *ticket.RunRecord) {
			r.Builder, r.Attempt, r.ShadowOf = "web", ticket.AttemptShadow, sentBackRun
		}, "is a shadow of builder web's"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, tk, sent := sentBackWorld(t, func(*ticket.RunRecord) {})
			d.Charter = apiAndWeb()
			input, err := d.Service.Store.ReadRun(boundRun)
			if err != nil {
				t.Fatal(err)
			}
			c.change(input)
			if err := d.Service.WriteRun(t.Context(), input); err != nil {
				t.Fatal(err)
			}
			r, err := d.branchRound(t.Context(), tk, map[string]string{sent.Branch: atOrigin}, config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults(), &pullHost{}, "mayor", roundSecrets().Redact)
			if c.want == "" {
				if err != nil || r.continued.RunID != sentBackRun || r.input.RunID != boundRun {
					t.Errorf("%s: %+v, %v", name, r, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "which the round's input is built from, "+c.want) || !strings.Contains(err.Error(), "delete no branch of the ticket before then") || strings.Contains(err.Error(), "is a person's work") {
				t.Errorf("the input's record of %s: %v", name, err)
			}
		})
	}
}

// After a settled record, the record it continued is read under whichever
// Builder of the repository it names, whoever the ticket is addressed to: web
// here wrote the settle on a run of api's, and the ticket goes on with web, or
// back with api. One of a Builder on another repository is refused, and so is
// the latest record of one.
func TestTheRecordASettledOneContinuedIsReadUnderAnyBuilderOfTheRepository(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, to, latest, earlier, want string }{
		{"gone on with by the second", "web", "web", "api", ""},
		{"handed back to the first", "api", "web", "api", ""},
		{"the run it continued a Builder's of another repository", "web", "web", "ops", "since whose start the round's input gives the Chief's and the Architect's comments, is recorded for builder ops"},
		{"the settle a Builder's of another repository", "web", "ops", "api", "is recorded for builder ops, which is neither this ticket's, web, nor another registered on its repository"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d, svc, tk, rec := roundWorld(t)
			d.Charter = apiAndWeb()
			const settleRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e70"
			base := ticket.RunRecord{RunID: settleRun, Ticket: tk.ID, BuilderPart: ticket.BuilderPart{Builder: c.latest}, RunEntry: claude, Attempt: ticket.AttemptRound, StartedAt: time.Now().Add(time.Minute)}
			settled := settledRecord(base, &branchRound{continued: rec, branch: rec.Branch, commit: atOrigin, settled: &codehost.PullState{URL: keptPR, State: codehost.PullClosed}})
			settled.Status, settled.Failure = ticket.StatusFailed, &ticket.RunFailure{Stage: StageReview, Reason: "the pull request was closed without merging"}
			rec.Builder = c.earlier
			for _, r := range []*ticket.RunRecord{rec, settled} {
				if err := svc.WriteRun(t.Context(), r); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := svc.As(config.ActorSaasy, settleRun).Comment(t.Context(), tk.ID, "Run failed at review."); err != nil {
				t.Fatal(err)
			}
			read, err := svc.Update(t.Context(), tk.ID, "to "+c.to, func(x *ticket.Ticket) error { x.Status, x.To = ticket.StatusReady, c.to; return nil })
			if err != nil {
				t.Fatal(err)
			}
			got, err := d.branchRound(t.Context(), read, map[string]string{rec.Branch: atOrigin}, config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults(), &pullHost{}, "mayor", roundSecrets().Redact)
			switch {
			case c.want == "" && (err != nil || got.continued.RunID != settleRun || got.earlier == nil || got.earlier.RunID != boundRun || got.branch != rec.Branch):
				t.Errorf("%+v, %v; want the run the settle continued read", got, err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Errorf("%v; want a refusal holding %q", err, c.want)
			}
		})
	}
}

// A ticket read again after its claim moved, or was approved, or its runs were
// reset, is still the run's only while it is addressed to the Builder the run
// was set up for: one addressed to another of the repository since is refused
// before its claim, naming both, since that Builder's own run goes on with it.
func TestATicketAddressedElsewhereSinceTheRunReadItIsNotClaimed(t *testing.T) {
	t.Parallel()
	d, svc, tk, rec := roundWorld(t)
	d.Charter = apiAndWeb()
	tk, err := svc.SetStatus(t.Context(), tk.ID, ticket.StatusReady)
	if err != nil {
		t.Fatal(err)
	}
	on, b, limits, redact := map[string]string{rec.Branch: atOrigin}, config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults(), roundSecrets().Redact
	r, err := d.branchRound(t.Context(), tk, on, b, limits, &pullHost{}, "mayor", redact)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.roundAgain(t.Context(), &tk, &r, on, b, limits, &pullHost{}, "mayor", redact); err != nil || tk.To != "api" {
		t.Fatalf("read again as it was: %+v, %v", tk, err)
	}
	if _, err := svc.Update(t.Context(), tk.ID, "to web", func(x *ticket.Ticket) error { x.To = "web"; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := d.roundAgain(t.Context(), &tk, &r, on, b, limits, &pullHost{}, "mayor", redact); err == nil || !strings.Contains(err.Error(), "is addressed to builder web now, and this run was set up for builder api") || tk.To != "api" {
		t.Errorf("read again after it was addressed to web: %+v, %v", tk, err)
	}
}

// The order at the output boundary: what a run says of a record's text is made
// printable, then redacted, then cut. A run ID that holds one of the run's
// secrets across its 80th character prints the redaction's mark, in the line
// of a claim refused as moved (whose error keeps the IDs whole), in the
// "continuing" line, and in the result, for a person and in --json; a
// well-formed ID is said as it is.
func TestARecordsTextIsSaidPrintableRedactedThenCut(t *testing.T) {
	t.Parallel()
	redact := roundSecrets().Redact
	long := strings.Repeat("r", 70) + testGitHub
	const mark = "[the GitHub token (GH_TOKEN) removed]"
	moved := &ticket.RoundMovedError{ID: "ex-3f9a1c2", Rounds: 0, Read: 2, Latest: long, Continues: continuedRunID}
	if got := movedSaid(moved, redact); strings.Contains(got, testGitHub[:6]) || !strings.Contains(got, "run "+strings.Repeat("r", 70)+mark) || !strings.Contains(got, "run "+continuedRunID) {
		t.Errorf("the moved claim's line: %q", got)
	}
	r := &branchRound{continued: &ticket.RunRecord{RunID: long}, branch: "agent/api/ex-3f9a1c2-" + testGitHub, commit: atOrigin}
	if got := continuing(boundRun, r, &ticket.Ticket{Rounds: 2}, redact); got != "run "+boundRun+": continuing agent/api/ex-3f9a1c2-"+mark+" at aaaaaaaaaa, after run "+strings.Repeat("r", 70)+mark+": round 2" {
		t.Errorf("the continuing line: %q", got)
	}
	res := Result{Ticket: "ex-3f9a1c2", RunID: boundRun, Status: ticket.StatusInReview, Continues: long, Attempt: ticket.AttemptRound, Round: 2, ContinuedCommit: continued, Branch: "agent/api/ex-3f9a1c2", Warnings: []string{}}
	for _, asJSON := range []bool{true, false} {
		var b strings.Builder
		if err := emitResult(&cli.Output{JSON: asJSON, Stdout: &b}, res, redact); err != nil {
			t.Fatal(err)
		}
		if got := b.String(); strings.Contains(got, testGitHub[:6]) || !strings.Contains(got, strings.Repeat("r", 70)+mark) || !strings.Contains(got, "agent/api/ex-3f9a1c2") {
			t.Errorf("the result, JSON %v:\n%s", asJSON, got)
		}
	}
}

// A failed or blocked run's result that names the clone it keeps says, for a
// person and in --json, that the clone is the session's and that git run there
// runs under what the session left in it; one whose clone was removed says
// nothing of it. The refused collect's and the sweep's notices are vcs's test
// of TestTheClonesGitFolderIsClosedByName.
func TestAKeptCloneIsSaidToBeTheSessions(t *testing.T) {
	t.Parallel()
	if !strings.Contains(vcs.KeptNotice, "the clone is the session's: git run in it, or in a repository below it, runs under what the session left there") {
		t.Errorf("the notice: %q", vcs.KeptNotice)
	}
	for _, status := range []string{ticket.StatusFailed, ticket.StatusBlocked} {
		kept := Result{Ticket: "ex-3f9a1c2", RunID: boundRun, Status: status, Clone: "/r/projects/proj/builders/api/" + boundRun, Warnings: []string{}}
		for _, asJSON := range []bool{true, false} {
			for _, clone := range []string{kept.Clone, ""} {
				res := kept
				res.Clone = clone
				var b strings.Builder
				if err := emitResult(&cli.Output{JSON: asJSON, Stdout: &b}, res, func(s string) string { return s }); err != nil {
					t.Fatal(err)
				}
				if said := strings.Contains(b.String(), vcs.KeptNotice); said != (clone != "") {
					t.Errorf("%s, JSON %v, clone %q: the notice said %v:\n%s", status, asJSON, clone, said, b.String())
				}
			}
		}
	}
}

// A round's record names the status its claim took the ticket from in the
// claim's write, and keeps it through the round's later writes: the move to
// verifying, a failure, a blocked end, and the end at in_review.
func TestClaimedFromSurvivesTheRoundsLaterWrites(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		end  func(d *Driver, a *attempt, j judged) (Result, error)
	}{
		{"a failure", func(_ *Driver, a *attempt, _ judged) (Result, error) {
			return a.fail(StageGate, "the gate failed test")
		}},
		{"a blocked end", func(_ *Driver, a *attempt, _ judged) (Result, error) {
			return a.block(ownWords(ticket.SessionCap, "error_max_turns"), "", "")
		}},
		{"the end at in_review", func(d *Driver, a *attempt, j judged) (Result, error) { return d.judge(a, j, j.ticket, "") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := config.Paths{Root: t.TempDir()}
			svc, _ := claimedRun(t, p, config.Limits{}.WithDefaults())
			tk, err := svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "a round"})
			if err != nil {
				t.Fatal(err)
			}
			rec := &ticket.RunRecord{RunID: roundRunID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptRound, StartedAt: time.Now().UTC(), BuilderPart: ticket.BuilderPart{
				Builder: "api", Branch: "agent/api/" + tk.ID + "-a-round", BaseCommit: strings.Repeat("b", 40), Round: 1, ContinuedCommit: continued, Gate: []ticket.GateResult{}}}
			own := svc.As(config.ActorSaasy, roundRunID)
			if _, err := own.ClaimRound(t.Context(), tk.ID, []string{ticket.StatusReady}, config.DefaultLimits, 2, 0, "", "round "+ticket.RoundsPlace, rec); err != nil {
				t.Fatal(err)
			}
			a := &attempt{ctx: t.Context(), own: own, rec: rec, res: &Result{}, now: time.Now, dir: p.Run(roundRunID), warn: func(string, ...any) {}}
			if err := a.move([]string{ticket.StatusClaimed}, ticket.StatusInProgress, ""); err != nil {
				t.Fatal(err)
			}
			collected := vcs.Collected{Branch: vcs.Branch{Name: rec.Branch, Ticket: tk.ID, Base: rec.BaseCommit}, Tip: atOrigin}
			if err := a.verifying(t.Context(), collected); err != nil {
				t.Fatal(err)
			}
			if got, err := svc.Store.ReadRun(roundRunID); err != nil || got.ClaimedFrom != ticket.StatusReady || got.Status != ticket.StatusVerifying {
				t.Fatalf("after the move to verifying: %+v, %v", got, err)
			}
			rec.Pushed = true
			host := &pullHost{pull: roundPull(rec.Branch)}
			j := judged{ticket: tk, host: host, hostRepo: codehost.Repo{Host: codehost.GitHubHost, Owner: "org", Name: "api"}, repo: vcs.BuilderRepo{Clone: filepath.Join(t.TempDir(), "clone")},
				collected: collected, runDir: p.Run(roundRunID), home: t.TempDir(), warn: a.warn, round: 1}
			d := &Driver{Paths: p, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
			res, _ := c.end(d, a, j)
			if got, err := svc.Store.ReadRun(roundRunID); err != nil || got.ClaimedFrom != ticket.StatusReady || got.Status != res.Status || res.Status == ticket.StatusVerifying {
				t.Errorf("after %s: %+v, %v; the run at %s", c.name, got, err, res.Status)
			}
		})
	}
}

// Every end of a round that ran on an open pull request names it on the record
// (pr_url), from the one found open before the gate or kept before the claim
// (attempt.pull), and none where none was; the record passes the poll's one
// rule, unchanged (ticket.LatestPull). The claim's write names none, and
// neither does this machine's copy of an end whose write failed, as FailDead
// wants. The plain failures too: the launch, the collect, the verifying write,
// the scan, the push, and the host's asks.
func TestEveryEndOfARoundNamesItsPullRequest(t *testing.T) {
	t.Parallel()
	failing := reportGate{gate.Report{Results: []gate.Result{{Check: "test", Detail: "it failed"}}}}
	gateEnd := func(g Gater) func(d *Driver, a *attempt, j judged) (Result, error) {
		return func(d *Driver, a *attempt, j judged) (Result, error) {
			d.Gate = g
			return d.judge(a, j, j.ticket, "")
		}
	}
	stopped := func(d *Driver, a *attempt, j judged) (Result, error) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		a.ctx, a.rec.SessionEnd = ctx, ticket.SessionSuccess
		return d.ungated(a, j, false)
	}
	for _, c := range []struct {
		name       string
		open       bool
		pull, want string
		end        func(d *Driver, a *attempt, j judged) (Result, error)
	}{
		{"a gate failure on an open pull request", true, "", keptPR, gateEnd(failing)},
		// The gate's two ends name the pull request the round had at its claim
		// where none was found open.
		{"a gate failure with none open", false, keptPR, keptPR, gateEnd(failing)},
		{"a gate failure with none open, of a round that kept none", false, "", "", gateEnd(failing)},
		{"the gate's own error on an open pull request", true, "", keptPR, gateEnd(erringGate{errors.New("no checkout")})},
		{"the gate's own error with none open", false, keptPR, keptPR, gateEnd(erringGate{errors.New("no checkout")})},
		{"a stop before the gate", true, keptPR, keptPR, stopped},
		{"a stop before the gate of a round that kept none", true, "", "", stopped},
		{"a failure at session after the push", true, keptPR, keptPR, func(d *Driver, a *attempt, j judged) (Result, error) {
			a.rec.SessionEnd = ticket.SessionServer
			return d.pushedEnd(a, j, "the vendor ended it", "", "")
		}},
		{"a blocked end", true, keptPR, keptPR, func(d *Driver, a *attempt, j judged) (Result, error) {
			a.rec.SessionEnd, a.rec.Outcome = ticket.SessionCap, "error_max_turns"
			return d.pushedEnd(a, j, "it reached its turns", "it reached its turns", ownWords(ticket.SessionCap, "error_max_turns"))
		}},
		{"the work's own end that waits, nothing committed", false, keptPR, keptPR, func(_ *Driver, a *attempt, _ judged) (Result, error) {
			a.rec.SessionEnd, a.back = ticket.SessionDeclared, ticket.StatusChangesRequested
			return a.failBack(StageSession, "it committed nothing")
		}},
		// Every plain failure end of a round, from the claim on.
		{"a failure at launch", false, keptPR, keptPR, failsAt(StageLaunch, "the bridge's broker could not start")},
		{"a failure at launch of a round that kept none", false, "", "", failsAt(StageLaunch, "the bridge's broker could not start")},
		{"a failure at collect", false, keptPR, keptPR, failsAt(StageCollect, "its branch was not collected")},
		{"the verifying write", false, keptPR, keptPR, failsAt(StageCollect, "the ticket could not be moved to verifying")},
		{"a failure at the scan", false, keptPR, keptPR, failsAt(StageScan, "the branch is not pushed: commit aaaaaaaaaa holds the login token")},
		{"a push its lease refused", false, keptPR, keptPR, func(d *Driver, a *attempt, j judged) (Result, error) {
			j.collected.Branch.From = continued
			return a.fail(d.push(t.Context(), a, &j, leasedRepo{}, ""))
		}},
		{"the first lookup not answered", true, keptPR, keptPR, func(d *Driver, a *attempt, j judged) (Result, error) {
			j.host.(*pullHost).pullErr = errors.New("GitHub answered 502")
			return d.judge(a, j, j.ticket, "")
		}},
		{"the ask in any state not answered", false, keptPR, keptPR, func(d *Driver, a *attempt, j judged) (Result, error) {
			j.host.(*pullHost).allErr = errors.New("GitHub answered 502")
			return d.judge(a, j, j.ticket, "")
		}},
		{"the ask by its number not answered", false, keptPR, keptPR, func(d *Driver, a *attempt, j judged) (Result, error) {
			j.host.(*pullHost).againErr = errors.New("GitHub answered 502")
			return d.judge(a, j, j.ticket, "")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			host := &pullHost{}
			svc, a, j := keptWorld(t, host)
			host.pull = roundPull(a.rec.Branch)
			if !c.open {
				host.pull.State = codehost.PullClosed
			}
			a.pull = c.pull
			d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
			if _, err := c.end(d, a, j); err == nil {
				t.Fatal("the end is no failure")
			}
			rec, err := svc.Store.ReadRun(boundRun)
			if err != nil || rec.PRURL != c.want || (rec.Status != ticket.StatusFailed && rec.Status != ticket.StatusBlocked) {
				t.Fatalf("the record at %s names %q, want %q: %v", rec.Status, rec.PRURL, c.want, err)
			}
			got, _ := svc.Store.ReadTicket(a.rec.Ticket)
			held := ticket.LatestPull{Ticket: got, Record: rec, Project: "proj"}
			if c.want != "" && (held.Unheld() != "" || held.Elsewhere(githubRemote) != "") {
				t.Errorf("the poll's rule: %q; %q", held.Unheld(), held.Elsewhere(githubRemote))
			}
		})
	}

	p := config.Paths{Root: t.TempDir()}
	svc, _ := claimedRun(t, p, config.Limits{}.WithDefaults())
	tk, err := svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "a round"})
	if err != nil {
		t.Fatal(err)
	}
	rec := &ticket.RunRecord{RunID: roundRunID, Ticket: tk.ID, RunEntry: claude, Attempt: ticket.AttemptRound, StartedAt: time.Now().UTC(), BuilderPart: ticket.BuilderPart{
		Builder: "api", Branch: "agent/api/" + tk.ID + "-a-round", BaseCommit: strings.Repeat("b", 40), Round: 1, ContinuedCommit: continued, Gate: []ticket.GateResult{}}}
	a := &attempt{ctx: t.Context(), own: svc.As(config.ActorSaasy, roundRunID), rec: rec, res: &Result{}, now: time.Now, dir: p.Run(roundRunID), back: ticket.StatusReady, pull: keptPR}
	if err := a.write(func(ctx context.Context, comment string) error {
		_, err := a.own.ClaimRound(ctx, tk.ID, []string{ticket.StatusReady}, config.DefaultLimits, 2, 0, "", comment, rec)
		return err
	}, "round "+ticket.RoundsPlace); err != nil {
		t.Fatal(err)
	}
	if copy, err := Kept(p, roundRunID); err != nil || copy.PRURL != "" || copy.Status != ticket.StatusClaimed {
		t.Errorf("the claim's kept copy: %+v, %v", copy, err)
	}

	svc, b, p := blockedAt(t)
	b.pull = keptPR
	if _, err := svc.Update(t.Context(), b.rec.Ticket, "a person's move", func(x *ticket.Ticket) error { x.Status = ticket.StatusInReview; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := b.block(ownWords(ticket.SessionCap, "error_max_turns"), "", ""); err == nil {
		t.Fatal("the blocked end was written over a person's move")
	}
	if copy, err := Kept(p, boundRun); err != nil || copy.PRURL != "" || copy.Status != ticket.StatusBlocked {
		t.Errorf("a blocked end whose write failed: the kept copy %+v, %v", copy, err)
	}
}

// failsAt is the end of a run that fails at stage for reason, as fail writes
// every plain failure.
func failsAt(stage, reason string) func(*Driver, *attempt, judged) (Result, error) {
	return func(_ *Driver, a *attempt, _ judged) (Result, error) { return a.fail(stage, reason) }
}

// A gate-again's record carries its session run's claimed_from beside its
// round and continued commit; a gate-again of a round claimed from
// changes_requested reads the review the mark names on the pull request it
// keeps and asks its author again, best effort, a refusal of the read, of the
// review, or of the request a warning and a line of the comment, the review's
// refusal said without the way on a waiting ticket's has; one of a round
// claimed from ready asks nothing.
func TestAGateAgainOfAReviewRoundAsksTheReviewAgain(t *testing.T) {
	t.Parallel()
	rec := &ticket.RunRecord{}
	carry(rec, &ticket.RunRecord{BuilderPart: ticket.BuilderPart{Round: 2, ContinuedCommit: continued, ClaimedFrom: ticket.StatusChangesRequested}})
	if rec.Round != 2 || rec.ContinuedCommit != continued || rec.ClaimedFrom != ticket.StatusChangesRequested {
		t.Errorf("the gate-again's record: %+v", rec)
	}
	requests := codehost.ReviewList{Reviews: []codehost.Review{marked(codehost.VerdictChangesRequested)}}
	for _, c := range []struct {
		name      string
		reask     bool
		host      func(h *pullHost)
		requested []string
		said      string
	}{
		{"claimed from changes_requested", true, func(h *pullHost) { h.reviews = requests }, []string{"7: reviewer"}, "Review 2001 by reviewer is requested again."},
		{"the request refused", true, func(h *pullHost) { h.reviews, h.requestErr = requests, errors.New("GitHub answered 422") }, []string{"7: reviewer"},
			"Review 2001 by reviewer was not requested again: GitHub answered 422"},
		{"the reviews not read", true, func(h *pullHost) { h.reviewsErr = errors.New("GitHub answered 502") }, nil,
			"The review the ticket's mark names, 2001, was not requested again: GitHub answered 502"},
		{"a review no longer a request for changes", true, func(h *pullHost) {
			h.reviews = codehost.ReviewList{Reviews: []codehost.Review{marked(codehost.VerdictApproved)}}
		}, nil, "The review the ticket's mark names, 2001, was not requested again: review `2001`, which the ticket's mark names, does not request changes"},
		{"claimed from ready", false, func(h *pullHost) { h.reviews = requests }, nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			host := &pullHost{}
			svc, a, j := keptWorld(t, host)
			host.pull = roundPull(a.rec.Branch)
			c.host(host)
			var warned []string
			j.warn = func(format string, args ...any) { warned = append(warned, fmt.Sprintf(format, args...)) }
			j.round, j.review, j.reask, j.login = 0, nil, c.reask, "mayor"
			d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
			res, err := d.judge(a, j, j.ticket, "")
			last := lastComment(t, svc, a)
			if err != nil || res.Status != ticket.StatusInReview || !slices.Equal(host.requested, c.requested) || strings.Contains(last, "stays at") {
				t.Fatalf("%+v, %v; requested %v; the comment %q", res, err, host.requested, last)
			}
			warnedOf := slices.ContainsFunc(warned, func(w string) bool { return strings.Contains(w, "requested again") })
			switch refused := strings.Contains(c.said, "not requested"); {
			case c.said == "" && (strings.Contains(last, "requested again") || warnedOf):
				t.Errorf("a round claimed from ready: the comment %q; warned %q", last, warned)
			case c.said != "" && (!strings.Contains(last, "\n"+c.said) || refused != warnedOf):
				t.Errorf("the comment %q; warned %q; want %q", last, warned, c.said)
			}
		})
	}
}

// At changes_requested after a record that failed at its gate, the round
// answers the gate's report and then the review the mark names, read and
// judged before the claim as before, its claim's comment naming both and its
// review asked again after the keep; after a record that failed at session,
// the review alone. After a round the machine sent back, at changes_requested
// too, the input is built from the record it continued, so the report the
// cut-off round answered is not lost.
func TestAGateFailedReviewRoundAnswersTheReportAndThenTheReview(t *testing.T) {
	t.Parallel()
	d, svc, tk, rec := roundWorld(t)
	asking := *tk
	asking.Status, asking.LastReview = ticket.StatusChangesRequested, "2001"
	on, b, limits, redact := map[string]string{rec.Branch: atOrigin}, config.Builder{Remote: githubRemote}, config.Limits{}.WithDefaults(), roundSecrets().Redact
	host := &pullHost{pull: roundPull(rec.Branch), reviews: codehost.ReviewList{Reviews: []codehost.Review{marked(codehost.VerdictChangesRequested)}}}
	r, err := d.branchRound(t.Context(), &asking, on, b, limits, host, "mayor", redact)
	if err != nil || r.what != RoundGateReview || r.review == nil || r.review.ID != "2001" || r.kept() != keptPR {
		t.Fatalf("after a gate failure, at changes_requested: %+v, %v", r, err)
	}
	if got := roundComment(r); got != "round `<rounds>` on the gate's report of run `"+boundRun+"`, answering review `2001` by `reviewer`" {
		t.Errorf("the claim's comment: %q", got)
	}
	host.reviews.Reviews[0].Verdict = codehost.VerdictApproved
	if _, err := d.branchRound(t.Context(), &asking, on, b, limits, host, "mayor", redact); err == nil || !strings.Contains(err.Error(), "does not request changes") {
		t.Errorf("a marked review judged before the claim: %v", err)
	}
	host.reviews.Reviews[0].Verdict = codehost.VerdictChangesRequested

	d2, tk2, sent := sentBackWorld(t, func(*ticket.RunRecord) {})
	tk2.Status, tk2.LastReview = ticket.StatusChangesRequested, "2001"
	host2 := &pullHost{pull: roundPull(sent.Branch), reviews: host.reviews}
	if r, err := d2.branchRound(t.Context(), tk2, map[string]string{sent.Branch: atOrigin}, b, limits, host2, "mayor", redact); err != nil || r.what != RoundGateReview || r.continued.RunID != sentBackRun || r.input.RunID != boundRun {
		t.Errorf("after a sent-back round, at changes_requested: %+v, %v", r, err)
	}

	rec.Failure = &ticket.RunFailure{Stage: StageSession, Reason: "the vendor ended it"}
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	if r, err := d.branchRound(t.Context(), &asking, on, b, limits, host, "mayor", redact); err != nil || r.what != RoundReview || r.on != "review `2001` by `reviewer`" {
		t.Errorf("after a failure at session: %+v, %v", r, err)
	}
}

// A kept pull request whose head moved during the gate and that the host
// answers merged is said as merged, never as open; and the name of a base the
// host answers in place of the run's is made printable, has the run's secrets
// taken out whole, and only then is cut to 120 runes, in the comment and in
// the error after a failed move, which says a ticket set in_review by hand is
// not polled until its record names the pull request.
func TestTheHostsAnswerIsSaidAsItIs(t *testing.T) {
	t.Parallel()
	d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
	host := &pullHost{}
	svc, a, j := keptWorld(t, host)
	host.pull = roundPull(a.rec.Branch)
	merged := roundPull(a.rec.Branch)
	merged.Head, merged.State = pastIt, codehost.PullMerged
	host.again = &merged
	if res, err := d.judge(a, j, j.ticket, ""); err == nil || res.Failure == nil || !strings.Contains(res.Failure.Reason, "the pull request "+keptPR+" is merged, and the host answers its head as "+pastIt) ||
		strings.Contains(lastComment(t, svc, a), "is open") {
		t.Errorf("a head moved, then merged: %+v, %v", res.Failure, err)
	}

	long := strings.Repeat("r", 110) + testGitHub
	for _, moved := range []bool{false, true} {
		host := &pullHost{}
		svc, a, j := keptWorld(t, host)
		a.secrets = roundSecrets().held()
		host.pull = roundPull(a.rec.Branch)
		again := roundPull(a.rec.Branch)
		again.BaseBranch = long
		host.again = &again
		if moved {
			if _, err := svc.Update(t.Context(), a.rec.Ticket, "a person's move", func(x *ticket.Ticket) error { x.Status = ticket.StatusInReview; return nil }); err != nil {
				t.Fatal(err)
			}
		}
		_, err := d.judge(a, j, j.ticket, "")
		said := fmt.Sprint(err)
		switch {
		case !moved:
			said = lastComment(t, svc, a)
		case !strings.Contains(said, "a ticket set to in_review by hand is not polled until its run's record names the pull request (pr_url), so set it done or failed by hand once the pull request is settled"):
			t.Errorf("the error after a failed move: %q", said)
		}
		if strings.Contains(said, testGitHub[:8]) || !strings.Contains(said, "open into "+strings.Repeat("r", 110)+"[the GitHu...") {
			t.Errorf("moved %v: %q", moved, said)
		}
	}
}

// A gate-again's pull request is its last record's, or where that names none,
// as a gate-again's kept copy at its claim does, its session run's record's; a
// gate-again after one killed before its end, the session run's record naming
// the pull request a person merged since, asks the host for it by its number
// on the Builder's repository after a gate that passed and settles it, nothing
// opened. Where origin holds the branch at the verified commit, the
// gate-again's first write says pushed; at the commit a round continued, its
// push is leased on that commit.
func TestAGateAgainAfterOneKilledBeforeItsEndAsksTheSessionRunsPullRequest(t *testing.T) {
	t.Parallel()
	session := &ticket.RunRecord{RunID: roundRunID, BuilderPart: ticket.BuilderPart{PRURL: keptPR}}
	killed := &ticket.RunRecord{RunID: boundRun, BuilderPart: ticket.BuilderPart{Continues: roundRunID}, Status: ticket.StatusVerifying}
	if got := againPull(killed, session); got != keptPR {
		t.Errorf("after a gate-again's copy at its claim: %q", got)
	}
	ended := *killed
	ended.PRURL = "https://github.com/org/api/pull/8"
	if got := againPull(&ended, session); got != ended.PRURL {
		t.Errorf("after a record that names one: %q", got)
	}
	const branch = "agent/api/ex-3f9a1c2"
	prev := &ticket.RunRecord{BuilderPart: ticket.BuilderPart{Branch: branch, VerifiedCommit: atOrigin, ContinuedCommit: continued}}
	for _, c := range []struct {
		name     string
		on       map[string]string
		atOrigin bool
		from     string
	}{
		{"at the verified commit", map[string]string{branch: atOrigin}, true, ""},
		{"at the commit the round continued", map[string]string{branch: continued}, false, continued},
		{"nowhere", nil, false, ""},
	} {
		if at, from := takenUpAt(c.on, prev); at != c.atOrigin || from != c.from {
			t.Errorf("%s: pushed %v, leased on %q", c.name, at, from)
		}
	}

	host := &pullHost{movedHost: movedHost{head: atOrigin}}
	svc, a, j := keptWorld(t, host)
	host.pull = roundPull(a.rec.Branch)
	host.pull.State = codehost.PullClosed
	merged := roundPull(a.rec.Branch)
	merged.State = codehost.PullMerged
	host.again = &merged
	a.pull, j.round, j.review = againPull(killed, session), 0, nil
	d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
	res, err := d.judge(a, j, j.ticket, "")
	rec, _ := svc.Store.ReadRun(boundRun)
	if err != nil || res.Status != ticket.StatusInReview || rec.PRURL != keptPR || host.opened != 0 || !slices.Equal(host.askedFor, []string{"github.com/org/api#7"}) ||
		!strings.Contains(lastComment(t, svc, a), "found the pull request `"+keptPR+"` merged once its gate passed") {
		t.Errorf("%+v, %v; the record names %q; %d opened, asked for %q; the comment %q", res, err, rec.PRURL, host.opened, host.askedFor, lastComment(t, svc, a))
	}
}

// Through GateAgain's claim (takeUp), the record's first write says pushed
// where origin holds the branch at the verified commit, and not where it holds
// the commit a round continued or no branch; it carries the session run's
// round and claimed_from; and the pull request the gate-again has is its last
// record's, or its session run's where that names none.
func TestAGateAgainsClaimSaysPushedAndHasItsPullRequest(t *testing.T) {
	t.Parallel()
	const againRun = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7f01"
	const lastPR = "https://github.com/org/api/pull/8"
	for _, c := range []struct {
		name, at, prevPR, want string
		pushed                 bool
	}{
		{"origin at the verified commit, the last record naming none", atOrigin, "", keptPR, true},
		{"origin at the commit the round continued, the last record naming one", continued, lastPR, lastPR, false},
		{"origin holding no branch", "", "", keptPR, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := config.Paths{Root: t.TempDir()}
			svc, prev := claimedRun(t, p, config.Limits{}.WithDefaults())
			prev.VerifiedCommit, prev.ContinuedCommit, prev.PRURL = atOrigin, continued, c.prevPR
			prev.Failure = &ticket.RunFailure{Stage: StageGate, Reason: "the gate failed"}
			if err := (&attempt{ctx: t.Context(), own: svc.As(config.ActorSaasy, boundRun), rec: prev, res: &Result{}, dir: p.Run(boundRun)}).move([]string{ticket.StatusInProgress}, ticket.StatusFailed, ""); err != nil {
				t.Fatal(err)
			}
			on := map[string]string{}
			if c.at != "" {
				on[prev.Branch] = c.at
			}
			session := &ticket.RunRecord{RunID: roundRunID, BuilderPart: ticket.BuilderPart{PRURL: keptPR, Round: 2, ContinuedCommit: continued, ClaimedFrom: ticket.StatusChangesRequested}}
			rec := &ticket.RunRecord{RunID: againRun, Ticket: prev.Ticket, RunEntry: claude, Attempt: ticket.AttemptRound, StartedAt: time.Now(), BuilderPart: ticket.BuilderPart{
				Builder: prev.Builder, Continues: roundRunID, Branch: prev.Branch, BaseCommit: prev.BaseCommit, VerifiedCommit: atOrigin, Gate: []ticket.GateResult{}}}
			a := &attempt{ctx: t.Context(), own: svc.As(config.ActorSaasy, againRun), rec: rec, res: &Result{}, now: time.Now, dir: p.Run(againRun)}
			if err := a.takeUp(on, prev, session); err != nil {
				t.Fatal(err)
			}
			claimed, err := svc.Store.ReadRun(againRun)
			if err != nil || claimed.Status != ticket.StatusVerifying || claimed.Pushed != c.pushed || claimed.Round != 2 || claimed.ContinuedCommit != continued || claimed.ClaimedFrom != ticket.StatusChangesRequested {
				t.Errorf("the records' copy at the claim: %+v, %v", claimed, err)
			}
			if own, err := kept(p, againRun); err != nil || own.Pushed != c.pushed || own.Status != ticket.StatusVerifying {
				t.Errorf("this machine's copy at the claim: %+v, %v", own, err)
			}
			if a.pull != c.want {
				t.Errorf("the gate-again has the pull request %q, want %q", a.pull, c.want)
			}
		})
	}
}

// The pull request a run opened, or read back after the host's refusal of a
// second, is the one it has from there, so that the end after it, its head the
// host answers elsewhere, names it on the record, for a run that had none
// before.
func TestTheEndsAfterAPullRequestIsOpenedNameIt(t *testing.T) {
	t.Parallel()
	for _, readBack := range []bool{false, true} {
		host := &pullHost{movedHost: movedHost{head: pastIt}}
		svc, a, j := keptWorld(t, host)
		host.pull = roundPull(a.rec.Branch)
		if readBack {
			host.pull.Head, host.unlisted = pastIt, true
		} else {
			host.pull.State = codehost.PullClosed
		}
		a.pull, j.round, j.review = "", 0, nil
		d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
		res, err := d.judge(a, j, j.ticket, "")
		rec, _ := svc.Store.ReadRun(boundRun)
		if err == nil || res.Failure == nil || res.Failure.Stage != StagePR || !strings.Contains(res.Failure.Reason, movedOnTheHost) || rec.PRURL != keptPR || host.opened != map[bool]int{false: 1, true: 0}[readBack] {
			t.Errorf("read back %v: %+v, %v; the record names %q; %d opened", readBack, res, err, rec.PRURL, host.opened)
		}
	}
}

// hookRepo is leasedRepo whose push origin refuses for a reason of its own,
// not the lease's.
type hookRepo struct{ leasedRepo }

func (hookRepo) pushVia(context.Context, vcs.Origin, vcs.Collected) error {
	return errors.New("pushing the branch: remote: pre-receive hook declined")
}

// The way on that a round's failure at its push gives when the records cannot
// take it names no gate-again where origin refused the push under its lease,
// since a gate-again is refused for it; a push refused for another reason
// names it as before.
func TestNoGateAgainIsOfferedAfterARefusedLease(t *testing.T) {
	t.Parallel()
	for _, leased := range []bool{true, false} {
		host := &pullHost{}
		svc, a, j := keptWorld(t, host)
		a.rec.Pushed, a.pull, j.collected.Branch.From = false, keptPR, continued
		if _, err := svc.Update(t.Context(), a.rec.Ticket, "a person's move", func(x *ticket.Ticket) error { x.Status = ticket.StatusInReview; return nil }); err != nil {
			t.Fatal(err)
		}
		var repo pushRepo = hookRepo{}
		if leased {
			repo = leasedRepo{}
		}
		_, err := a.fail((&Driver{Project: "proj"}).push(t.Context(), a, &j, repo, ""))
		if err == nil || !strings.Contains(err.Error(), "The failure itself could not be recorded") || strings.Contains(err.Error(), "have its verified commit judged again") == leased {
			t.Errorf("leased %v: %v", leased, err)
		}
		if leased && strings.Contains(err.Error(), "--gate-again") {
			t.Errorf("a refused lease's way on names a gate-again: %v", err)
		}
	}
}
