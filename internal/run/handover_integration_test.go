//go:build integration

package run

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// handover is a scratch whose repository, github.com's org/api, two Builders
// work on: api under Claude Code and web under Codex, each with a model, an
// account, a turn limit, and a reviewer of its own, and each harness with a
// stand-in session of its own, so that a test tells whose a run was. ops is
// on another repository.
type handover struct {
	*scratch
	sessions map[string]*fakeSession // by Builder
}

// turnsOf is the turn limit of each of a handover's Builders.
var turnsOf = map[string]int{"api": 61, "web": 62}

// newHandover makes one, extra added to web's table in the charter.
func newHandover(t *testing.T, extra string) *handover {
	t.Helper()
	h := &handover{scratch: newScratch(t, nil)}
	h.sessions = map[string]*fakeSession{"api": h.session, "web": {t: t}}
	own := func(name string) string { return "reviewers = [\"" + name + "-reviewer\"]\n" }
	limits := func(name string) string {
		return fmt.Sprintf("[builders.%s.limits]\nmax_diff_lines = 30\nmax_turns = %d\n", name, turnsOf[name])
	}
	h.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") +
		testutil.CharterBuilder("api", githubRemote, "plain") + own("api") + limits("api") +
		strings.NewReplacer(`harness = "claudecode"`, `harness = "codex"`, `account = "claude"`, `account = "plan"`, `model = "claude-fable-5-1"`, `model = "gpt-6-astra"`).
			Replace(testutil.CharterBuilder("web", githubRemote, "plain")) + own("web") + extra + limits("web") +
		testutil.CharterBuilder("ops", "git@github.com:org/ops.git", "plain")}, "the project's Builders")
	builders := h.driver.Charter.Builders
	h.svc.Builders, h.svc.Place, h.svc.Thresholds = builders.Names(), h.driver.Charter.Place, map[string]int{}
	for name, b := range builders {
		h.svc.Thresholds[name] = b.Threshold()
	}
	return h
}

// as readies the Driver as the command of a run of builder's would find it:
// that Builder's account alone in the machine's config and its secret alone
// in the environment, so that a run that read anything of the other's account
// would be refused.
func (h *handover) as(builder string) {
	h.t.Helper()
	server, name, secret, key := config.ServerAnthropic, testutil.ClaudeAccountName, testutil.ClaudeSecret, runner.Secret(testLogin)
	if builder == "web" {
		server, name, secret, key = config.ServerOpenAI, "plan", "TEAM_OPENAI_KEY", testCodexKey
	}
	h.driver.Config.Accounts = config.Accounts{server: {name: {Kind: config.AccountAPIKey, Secret: secret}}}
	h.driver.Secrets = Secrets{Accounts: map[string]runner.Secret{secret: key}, GitHub: testGitHub}
	h.driver.Launcher, h.driver.Codex = h.sessions["api"], h.sessions["web"]
}

// run is the next run of ticket id, of the Builder it is addressed to, whose
// session does work, and the run's record.
func (h *handover) run(id string, work func(runner.RunSpec)) (Result, *ticket.RunRecord, error) {
	h.t.Helper()
	builder := h.read(id).To
	h.as(builder)
	h.sessions[builder].work = work
	res, err := h.driver.Run(h.t.Context(), id)
	if res.RunID == "" {
		return res, nil, err
	}
	return res, h.record(res.RunID), err
}

// inReview is a ticket addressed to builder whose first run opened its pull
// request, and that run's record.
func (h *handover) inReview(builder string) (*ticket.Ticket, *ticket.RunRecord) {
	h.t.Helper()
	tk := h.ticket(goodBody)
	h.to(tk.ID, builder)
	res, rec, err := h.run(tk.ID, goodWork(h.t))
	if err != nil || res.Status != ticket.StatusInReview || rec.Builder != builder || !strings.HasPrefix(rec.Branch, "agent/"+builder+"/"+tk.ID) {
		h.t.Fatalf("%s's first run: %+v, %v", builder, res, err)
	}
	return tk, rec
}

// to addresses ticket id to builder, as a person's update does.
func (h *handover) to(id, builder string) {
	h.t.Helper()
	h.set(id, func(x *ticket.Ticket) { x.To = builder })
}

// asks is the poll's move on review mark, by reviewer, requesting changes on
// the pull request of branch: the ticket's next round starts, approved where
// it needs to be.
func (h *handover) asks(id, branch, mark, reviewer string) {
	h.t.Helper()
	h.host.pull = openOn(branch)
	if h.host.reviews == nil {
		h.host.reviews = &codehost.ReviewList{}
	}
	h.host.reviews.Reviews = append(h.host.reviews.Reviews, codehost.Review{ID: mark, Author: reviewer, Standing: true, Verdict: codehost.VerdictChangesRequested, Body: "Mend what review " + mark + " names."})
	h.set(id, func(x *ticket.Ticket) {
		x.Status, x.LastReview, x.Rounds, x.RoundRuns, x.Approved = ticket.StatusChangesRequested, mark, x.Round()+1, 0, x.Round()+1
	})
}

// wentOn holds rec to a run of builder's own that went on from was on its
// branch: the first Builder's branch and base, begun at the commit was left
// there and pushed fast-forward past it, no second branch of the ticket at
// origin, and the harness, model, account, and limits builder's.
func (h *handover) wentOn(name string, rec, was *ticket.RunRecord, builder string) {
	h.t.Helper()
	entry, account, server := ticket.BuilderEntry(config.KindCode, config.VendorClaudeCode, "claude-fable-5-1", "high"), testutil.ClaudeAccountName, config.ServerAnthropic
	if builder == "web" {
		entry, account, server = ticket.BuilderEntry(config.KindCode, config.VendorCodex, "gpt-6-astra", "high"), "plan", config.ServerOpenAI
	}
	if rec.Builder != builder || rec.RunEntry != entry || rec.Account == nil || rec.Account.Name != account || rec.Server != server || rec.Limits == nil || rec.Limits.MaxTurns != turnsOf[builder] {
		h.t.Errorf("%s: the run is not %s's own: builder %s, entry %+v, account %+v on %s, limits %+v", name, builder, rec.Builder, rec.RunEntry, rec.Account, rec.Server, rec.Limits)
	}
	if rec.Continues != was.RunID || rec.Branch != was.Branch || rec.BaseCommit != was.BaseCommit || rec.ContinuedCommit != was.VerifiedCommit || !rec.Pushed {
		h.t.Errorf("%s: the record does not go on from run %s's: %+v", name, was.RunID, rec)
	}
	branches := testutil.GitOut(h.t, h.remote, "for-each-ref", "--format=%(refname:short)", "refs/heads/agent/")
	if branches != was.Branch || h.at(rec.Branch) != rec.VerifiedCommit || h.at(rec.Branch+"^") != was.VerifiedCommit {
		h.t.Errorf("%s: origin holds the branches %q, %s at %s after %s; want %s after %s", name, branches, rec.Branch, h.at(rec.Branch), h.at(rec.Branch+"^"), rec.VerifiedCommit, was.VerifiedCommit)
	}
	spec := h.sessions[builder].spec
	if spec.RunID != rec.RunID || spec.AuthorName != "builder:"+builder || spec.Clone != h.p.RunClone("proj", builder, rec.RunID) || !strings.Contains(spec.Instructions, "Builder name: "+builder+".") {
		h.t.Errorf("%s: the session is not %s's: run %s, author %s, in %s", name, builder, spec.RunID, spec.AuthorName, spec.Clone)
	}
}

// A ticket at changes_requested whose pull request one Builder's run opened,
// addressed to another of its repository, is claimed by that one and goes on
// where it stands, whichever harness each runs on: its clone at the commit
// the latest record names on the first Builder's branch, its commits
// collected and pushed there, the gate judging the branch whole from its
// first base, the pull request kept and the new Builder's own reviewer read
// and asked again, no second branch or pull request made; its record the new
// Builder's, with its model, account, and limits, continuing the first one's
// run; and nothing of the first one's account or login read. The round after
// it goes on the same way with whichever of the two the ticket is addressed
// to then.
func TestATicketAddressedToAnotherBuilderOfItsRepositoryGoesOnWhereItStands(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ first, second, third string }{
		{"api", "web", "web"},
		{"api", "web", "api"},
		{"web", "api", "api"},
		{"web", "api", "web"},
	} {
		t.Run(c.first+", then "+c.second+", then "+c.third, func(t *testing.T) {
			t.Parallel()
			h := newHandover(t, "")
			tk, was := h.inReview(c.first)
			h.asks(tk.ID, was.Branch, "2001", c.second+"-reviewer")
			h.to(tk.ID, c.second)
			began := h.sessions[c.first].launched
			var at string
			res, rec, err := h.run(tk.ID, starting(t, &at, "second.txt"))
			if err != nil || res.Status != ticket.StatusInReview || at != was.VerifiedCommit || rec.Round != 2 || rec.PRURL != scratchPR || h.sessions[c.first].launched != began {
				t.Fatalf("%s's round: %+v, %v; its clone began at %s", c.second, res, err, at)
			}
			h.wentOn(c.second+"'s round", rec, was, c.second)
			if prompt := h.sessions[c.second].spec.Prompt; !strings.Contains(prompt, "Mend what review 2001 names.") {
				t.Errorf("the round does not answer the review:\n%s", prompt)
			}
			// Both Builders' files: the branch judged whole, from its first base.
			if rec.DiffLines != was.DiffLines+1 {
				t.Errorf("the gate judged %d lines; the first run's %d and one more", rec.DiffLines, was.DiffLines)
			}

			h.asks(tk.ID, was.Branch, "2002", c.third+"-reviewer")
			h.to(tk.ID, c.third)
			next, third, err := h.run(tk.ID, starting(t, &at, "third.txt"))
			if err != nil || next.Status != ticket.StatusInReview || at != rec.VerifiedCommit || third.Round != 3 || third.PRURL != scratchPR {
				t.Fatalf("%s's round after it: %+v, %v; its clone began at %s", c.third, next, err, at)
			}
			h.wentOn(c.third+"'s round after it", third, rec, c.third)
			if want := []string{"7: " + c.second + "-reviewer", "7: " + c.third + "-reviewer"}; len(h.host.opened) != 1 || !slices.Equal(h.host.requested, want) {
				t.Errorf("%d pull requests opened, %q asked again; want one and %q", len(h.host.opened), h.host.requested, want)
			}
		})
	}
}

// A ticket addressed to another Builder of its repository while the first
// one's run still goes ends that run as it would have: its session's summary
// taken, its commit collected, pushed, and judged, its pull request opened,
// all the first Builder's; and the ticket's next round is the other's.
func TestARunWhoseTicketIsAddressedElsewhereWhileItGoesEndsAsItWould(t *testing.T) {
	t.Parallel()
	h := newHandover(t, "")
	tk := h.ticket(goodBody)
	res, was, err := h.run(tk.ID, func(spec runner.RunSpec) {
		h.to(tk.ID, "web")
		goodWork(t)(spec)
	})
	got := h.read(tk.ID)
	if err != nil || res.Status != ticket.StatusInReview || was.Builder != "api" || was.PRURL != scratchPR || !was.Pushed || got.To != "web" || got.Status != ticket.StatusInReview || h.sessions["web"].launched != 0 {
		t.Fatalf("the run that went on: %+v, %v; the ticket to %s at %s", res, err, got.To, got.Status)
	}
	if len(h.host.opened) != 1 || !strings.Contains(h.host.opened[0].Body, "Added thing.txt.") {
		t.Errorf("its pull request lacks its summary: %+v", h.host.opened)
	}
	h.asks(tk.ID, was.Branch, "2001", "web-reviewer")
	var at string
	res, rec, err := h.run(tk.ID, starting(t, &at, "second.txt"))
	if err != nil || res.Status != ticket.StatusInReview || at != was.VerifiedCommit {
		t.Fatalf("web's round: %+v, %v", res, err)
	}
	h.wentOn("web's round", rec, was, "web")
}

// A ticket with a branch and no pull request goes on the same way under
// another Builder of its repository, from ready after its run ended blocked
// at a cap, failed at its gate, or asked a question a person has answered;
// and the pull request the next run opens is of the branch the first one's
// run made.
func TestATicketWithABranchAndNoPullRequestGoesOnUnderAnotherBuilder(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		lines  int // the ticket's own diff limit, 0 for none
		work   func(*testing.T) func(runner.RunSpec)
		result func(runner.RunSpec) (runner.RunResult, error)
		status string
		answer string
	}{
		{"ended at a cap", 0, goodWork, ending("error_max_turns"), ticket.StatusBlocked, ""},
		{"failed at its gate", 2, threeLines, nil, ticket.StatusFailed, ""},
		{"asked a question", 0, func(t *testing.T) func(runner.RunSpec) { return declaring(t, bridge.ReasonSpecQuestion, true) }, nil, ticket.StatusBlocked, "It means the first of the two."},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHandover(t, "")
			tk := h.ticket(goodBody)
			if c.lines > 0 {
				h.setLimit(tk.ID, c.lines)
			}
			h.sessions["api"].result = c.result
			res, was, err := h.run(tk.ID, c.work(t))
			if err == nil || res.Status != c.status || !was.Pushed || was.PRURL != "" {
				t.Fatalf("api's run: %+v, %v; its record %+v", res, err, was)
			}
			if c.lines > 0 {
				h.setLimit(tk.ID, 10)
			}
			if c.answer != "" {
				if _, err := h.svc.Comment(t.Context(), tk.ID, c.answer); err != nil {
					t.Fatal(err)
				}
			}
			h.to(tk.ID, "web")
			h.ready(tk.ID)
			var at string
			res, rec, err := h.run(tk.ID, starting(t, &at, "second.txt"))
			if err != nil || res.Status != ticket.StatusInReview || at != was.VerifiedCommit || rec.PRURL != scratchPR || len(h.host.opened) != 1 || h.host.opened[0].Head != was.Branch {
				t.Fatalf("web's run: %+v, %v; its clone began at %s; opened %+v", res, err, at, h.host.opened)
			}
			h.wentOn("web's run", rec, was, "web")
			if prompt := h.sessions["web"].spec.Prompt; !strings.Contains(prompt, c.answer) || !strings.Contains(prompt, was.RunID) {
				t.Errorf("the prompt lacks how api's run ended:\n%s", prompt)
			}
		})
	}
}

// What a run may take of another Builder's is the one branch the ticket's
// latest record names, of a Builder on its repository: each other is refused
// before the claim, naming it, with no session started and nothing recorded or
// pushed. A record edited to name another branch, Builder, or pull request
// lets nothing through.
func TestABranchOfAnotherBuildersIsRefusedBeforeTheClaim(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		play func(h *handover, id string, was *ticket.RunRecord)
		want func(id string, was *ticket.RunRecord) string
	}{
		{"a second branch of the ticket, which the record does not name", func(h *handover, id string, was *ticket.RunRecord) {
			testutil.Git(h.t, h.remote, "branch", "agent/web/"+id+"-add-a-thing", was.Branch)
		}, func(id string, was *ticket.RunRecord) string {
			return "origin holds 2 branches of ticket " + id + " (" + was.Branch + ", agent/web/" + id + "-add-a-thing)"
		}},
		{"another Builder's in the place of the record's", func(h *handover, id string, was *ticket.RunRecord) {
			testutil.Git(h.t, h.remote, "branch", "-m", was.Branch, "agent/web/"+id+"-add-a-thing")
		}, func(id string, was *ticket.RunRecord) string {
			return "origin holds agent/web/" + id + "-add-a-thing, and the ticket's latest run, " + was.RunID + ", names the branch " + was.Branch
		}},
		{"a record edited to name a branch of a Builder on another repository", func(h *handover, id string, was *ticket.RunRecord) {
			testutil.Git(h.t, h.remote, "branch", "-m", was.Branch, "agent/ops/"+id)
			was.Branch = "agent/ops/" + id
		}, func(id string, _ *ticket.RunRecord) string {
			return "origin holds the ticket's branch as agent/ops/" + id + ", which is neither builder web's nor that of another builder registered on its repository"
		}},
		{"a record edited to name another ticket's branch", func(_ *handover, _ string, was *ticket.RunRecord) { was.Branch = "agent/api/ex-0000000" }, func(string, *ticket.RunRecord) string {
			return "names the branch agent/api/ex-0000000"
		}},
		{"a record edited to name a shadow's branch", func(_ *handover, id string, was *ticket.RunRecord) { was.Branch = "shadow/api/" + id }, func(id string, _ *ticket.RunRecord) string {
			return "names the branch shadow/api/" + id
		}},
		{"a record edited to name a Builder on another repository", func(_ *handover, _ string, was *ticket.RunRecord) { was.Builder = "ops" }, func(string, *ticket.RunRecord) string {
			return "is recorded for builder ops, which is neither this ticket's, web, nor another registered on its repository"
		}},
		{"the run of a Builder no longer registered", func(_ *handover, _ string, was *ticket.RunRecord) { was.Builder = "gone" }, func(string, *ticket.RunRecord) string {
			return "is recorded for builder gone, which is neither this ticket's, web, nor another registered on its repository"
		}},
		{"the branch of a Builder no longer registered", func(h *handover, id string, was *ticket.RunRecord) {
			testutil.Git(h.t, h.remote, "branch", "-m", was.Branch, "agent/gone/"+id)
			was.Branch = "agent/gone/" + id
		}, func(id string, _ *ticket.RunRecord) string {
			return "origin holds the ticket's branch as agent/gone/" + id + ", which is neither builder web's nor"
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHandover(t, "")
			tk, was := h.inReview("api")
			h.to(tk.ID, "web")
			h.ready(tk.ID)
			c.play(h, tk.ID, was)
			if err := h.svc.WriteRun(t.Context(), was); err != nil {
				t.Fatal(err)
			}
			refs := testutil.GitOut(t, h.remote, "for-each-ref", "refs/heads/")
			res, _, err := h.run(tk.ID, nil)
			if want := c.want(tk.ID, was); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%v; want a refusal holding %q", err, want)
			}
			if got := h.read(tk.ID); res.Status != "" || got.Status != ticket.StatusReady || len(h.runs()) != 1 || h.sessions["web"].launched != 0 || testutil.GitOut(t, h.remote, "for-each-ref", "refs/heads/") != refs {
				t.Errorf("the refused run left the ticket at %s, %d records, %d sessions of web's", got.Status, len(h.runs()), h.sessions["web"].launched)
			}
		})
	}
	// The pull request the host answers for the branch is held to the ticket:
	// one whose head is no branch of it is not kept.
	t.Run("a pull request the host answers on another ticket's branch", func(t *testing.T) {
		t.Parallel()
		h := newHandover(t, "")
		tk, was := h.inReview("api")
		h.asks(tk.ID, "agent/api/ex-0000000", "2001", "web-reviewer")
		h.to(tk.ID, "web")
		if res, _, err := h.run(tk.ID, nil); err == nil || !strings.Contains(err.Error(), "is no branch of ticket "+tk.ID+" under its builder web") || res.Status != "" || h.at(was.Branch) != was.VerifiedCommit {
			t.Errorf("the round: %+v, %v", res, err)
		}
	})
}

// A record edited to name another pull request than its branch's leads the
// next Builder's round nowhere: the round keeps the one the host answers open
// for the branch, at changes_requested and at a person's ready, and neither
// says nor does anything on the one the record names.
func TestARecordEditedToNameAnotherPullRequestLeadsNoRoundThere(t *testing.T) {
	t.Parallel()
	for _, status := range []string{ticket.StatusChangesRequested, ticket.StatusReady} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			h := newHandover(t, "")
			tk, was := h.inReview("api")
			h.asks(tk.ID, was.Branch, "2001", "web-reviewer")
			h.to(tk.ID, "web")
			if status == ticket.StatusReady {
				h.ready(tk.ID)
			}
			was.PRURL = strings.TrimSuffix(scratchPR, "7") + "8"
			if err := h.svc.WriteRun(t.Context(), was); err != nil {
				t.Fatal(err)
			}
			var at string
			res, rec, err := h.run(tk.ID, starting(t, &at, "second.txt"))
			if err != nil || res.Status != ticket.StatusInReview || at != was.VerifiedCommit || rec.PRURL != scratchPR || len(h.host.opened) != 1 {
				t.Fatalf("web's round: %+v, %v; %d pull requests opened", res, err, len(h.host.opened))
			}
			// A round that answers a review asks its reviewer again; one a
			// person's ready started has nothing to say on a pull request.
			did := append(slices.Clone(h.host.commented), h.host.requested...)
			if len(did) == 0 && status == ticket.StatusChangesRequested || slices.ContainsFunc(did, func(s string) bool { return !strings.HasPrefix(s, "7: ") }) {
				t.Errorf("said and done on pull requests: %q", did)
			}
		})
	}
}

// A gate is judged again for the Builder whose run it was alone: one of
// another's, failed at its gate or ended blocked at a cap, is refused once the
// ticket is addressed elsewhere, its words both ways on, the address back
// first, after which the commit is judged as it stands; and the new Builder's
// own run on the branch it took over, failed at its gate, is judged again as
// any of its runs, its commit pushed already.
func TestAGateIsJudgedAgainForTheBuilderWhoseRunItWas(t *testing.T) {
	t.Parallel()
	for name, result := range map[string]func(runner.RunSpec) (runner.RunResult, error){"failed at its gate": nil, "blocked at a cap": ending("error_max_turns")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHandover(t, "")
			tk := h.ticket(goodBody)
			h.setLimit(tk.ID, 2)
			h.sessions["api"].result = result
			_, was, err := h.run(tk.ID, threeLines(t))
			if err == nil || !was.Pushed {
				t.Fatalf("api's run: %+v, %v", was, err)
			}
			h.setLimit(tk.ID, 10)
			h.to(tk.ID, "web")
			before := h.read(tk.ID)
			h.as("web")
			res, err := h.driver.GateAgain(t.Context(), tk.ID)
			if err == nil {
				t.Fatalf("the gate-again: %+v", res)
			}
			back, ready := strings.Index(err.Error(), "`saasy ticket update "+tk.ID+" --to api` and then `saasy run "+tk.ID+" --gate-again`"), strings.Index(err.Error(), "`saasy ticket update "+tk.ID+" --status ready`")
			if !strings.Contains(err.Error(), "was builder api's, and the ticket is now web's") || back < 0 || ready < back || strings.Contains(err.Error(), "register") {
				t.Errorf("the refusal does not say whose each is and both ways on: %v", err)
			}
			if after := h.read(tk.ID); after.Status != before.Status || after.Version != before.Version || len(h.runs()) != 1 {
				t.Errorf("the refused gate-again moved the ticket: %+v", after)
			}
			h.to(tk.ID, "api")
			h.as("api")
			if res, err := h.driver.GateAgain(t.Context(), tk.ID); err != nil || res.Status != ticket.StatusInReview || h.record(res.RunID).VerifiedCommit != was.VerifiedCommit {
				t.Errorf("the gate-again once the ticket is api's again: %+v, %v", res, err)
			}
		})
	}
	t.Run("the new Builder's own", func(t *testing.T) {
		t.Parallel()
		h := newHandover(t, "")
		tk, was := h.inReview("api")
		h.asks(tk.ID, was.Branch, "2001", "web-reviewer")
		h.to(tk.ID, "web")
		h.setLimit(tk.ID, 2)
		res, rec, err := h.run(tk.ID, threeLines(t))
		if err == nil || res.Failure == nil || res.Failure.Stage != StageGate || !rec.Pushed || rec.Branch != was.Branch {
			t.Fatalf("web's round: %+v, %v", res, err)
		}
		h.setLimit(tk.ID, 10)
		h.as("web")
		again, err := h.driver.GateAgain(t.Context(), tk.ID)
		if err != nil || again.Status != ticket.StatusInReview || h.sessions["web"].launched != 1 {
			t.Fatalf("the gate-again: %+v, %v", again, err)
		}
		if judged := h.record(again.RunID); judged.Builder != "web" || judged.Branch != was.Branch || judged.VerifiedCommit != rec.VerifiedCommit || judged.PRURL != scratchPR || h.at(was.Branch) != rec.VerifiedCommit || len(h.host.opened) != 1 {
			t.Errorf("the gate-again's record: %+v", judged)
		}

		// Its record naming the branch of a Builder that is not on the
		// repository, it is refused.
		h.set(tk.ID, func(x *ticket.Ticket) { x.Status = ticket.StatusFailed })
		rewriteKept(t, h.scratch, again.RunID, func(r *ticket.RunRecord) {
			r.Status, r.PRURL, r.Failure = ticket.StatusFailed, "", &ticket.RunFailure{Stage: StageGate, Reason: "the gate failed"}
			r.Branch = "agent/ops/" + tk.ID
		})
		h.as("web")
		res, err = h.driver.GateAgain(t.Context(), tk.ID)
		if err == nil || !strings.Contains(err.Error(), "names the branch agent/ops/"+tk.ID+", which is neither builder web's branch of the ticket nor that of another builder registered on its repository") {
			t.Fatalf("a gate-again on the branch of a Builder of another repository: %+v, %v", res, err)
		}
		if first, ready := strings.Index(err.Error(), ticket.RegisterAgain("ops")), strings.Index(err.Error(), "--status ready"); first < 0 || ready < first {
			t.Errorf("the refusal does not say to register the Builder again before any other way: %v", err)
		}
	})
	// The first way on asks its Builder to be on the repository again.
	t.Run("a Builder's no longer registered", func(t *testing.T) {
		t.Parallel()
		h := newHandover(t, "")
		// No spec among its inputs, whose own would name api's repository.
		tk := h.ticket(sectioned("## Inputs\n\n| Source | File | Section | Why |\n|---|---|---|---|\n| repo | `internal/thing/` | whole | the code you will change |\n"))
		h.setLimit(tk.ID, 2)
		_, was, err := h.run(tk.ID, threeLines(t))
		if err == nil || !was.Pushed {
			t.Fatalf("api's run: %+v, %v", was, err)
		}
		h.to(tk.ID, "web")
		h.as("web")
		delete(h.driver.Charter.Builders, "api")
		res, err := h.driver.GateAgain(t.Context(), tk.ID)
		if err == nil {
			t.Fatalf("the gate-again: %+v", res)
		}
		if first, back := strings.Index(err.Error(), ticket.RegisterAgain("api")), strings.Index(err.Error(), "--to api"); first < 0 || back < first {
			t.Errorf("the refusal does not say to register the Builder again before the address back: %v", err)
		}
	})
}

// A ticket goes on under the rules of the Builder it is addressed to now: its
// caps, which the ticket's own limits may pass though the first Builder's took
// them, refuse the run before its claim; and its threshold holds the round for
// the Chief's approval where the first Builder's would have started it.
func TestTheNewBuildersCapsAndThresholdHoldTheRound(t *testing.T) {
	t.Parallel()
	t.Run("caps", func(t *testing.T) {
		t.Parallel()
		h := newHandover(t, "[builders.web.caps]\nmax_diff_lines = 40\n")
		tk, was := h.inReview("api")
		h.setLimit(tk.ID, 50)
		h.asks(tk.ID, was.Branch, "2001", "web-reviewer")
		h.to(tk.ID, "web")
		res, _, err := h.run(tk.ID, nil)
		if err == nil || !strings.Contains(err.Error(), "[builders.web.caps]") || !strings.Contains(err.Error(), "--limit max_diff_lines=40") || res.Status != "" || h.read(tk.ID).Status != ticket.StatusChangesRequested || len(h.runs()) != 1 {
			t.Errorf("past web's caps: %+v, %v", res, err)
		}
	})
	t.Run("threshold", func(t *testing.T) {
		t.Parallel()
		h := newHandover(t, "rounds_before_approval = 1\n")
		tk, was := h.inReview("api")
		h.asks(tk.ID, was.Branch, "2001", "web-reviewer")
		h.set(tk.ID, func(x *ticket.Ticket) { x.To, x.Approved = "web", 0 })
		res, held, err := h.run(tk.ID, nil)
		if err == nil || !res.Waits || h.read(tk.ID).Status != ticket.StatusBlocked || held.Builder != "web" || held.Continues != was.RunID || held.Branch != was.Branch || held.ContinuedCommit != was.VerifiedCommit || h.sessions["web"].launched != 0 {
			t.Fatalf("at web's threshold: %+v, %v; the hold's record %+v", res, err, held)
		}
		if _, err := h.svc.Approve(t.Context(), tk.ID); err != nil {
			t.Fatal(err)
		}
		var at string
		if res, rec, err := h.run(tk.ID, starting(t, &at, "second.txt")); err != nil || res.Status != ticket.StatusInReview || at != was.VerifiedCommit || rec.Continues != held.RunID || rec.Branch != was.Branch {
			t.Errorf("once approved: %+v, %v", res, err)
		}
	})
}
