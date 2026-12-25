//go:build integration

package run

import (
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The tests of what stands between a ticket's Builders when it is addressed
// from one to another: what the next run is told of the last one's text, the
// moment between the daemon's pick and the run's read, and a branch that
// moves at origin while the next Builder works on it.

// A change of who builds a ticket is none of its text: a shadow that starts
// after its ticket went to another Builder of the repository records the
// version its real run was handed, and is not skewed.
func TestAShadowIsNotSkewedByItsTicketsNewAddress(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	s.studio()
	tk, real := s.shadowed()
	web := strings.Replace(testutil.CharterBuilder("web", s.remote, "plain"), `model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, 1)
	s.charterCommit(map[string]string{"charter.toml": testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain") + web + testutil.CharterBuilder("kit", s.remote, "plain")}, "kit on api's repository")
	s.svc.Builders, s.svc.Place = s.driver.Charter.Builders.Names(), s.driver.Charter.Place
	s.set(tk.ID, func(x *ticket.Ticket) { x.To = "kit" })
	s.session.work = goodWork(t)
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err != nil {
		t.Fatalf("the shadow: %+v, %v", res, err)
	}
	if rec := s.record(res.RunID); rec.TicketVersion != real.TicketVersion || s.read(tk.ID).Version == real.TicketVersion {
		t.Errorf("the shadow was handed version %d, its real run %d, the ticket at %d", rec.TicketVersion, real.TicketVersion, s.read(tk.ID).Version)
	}
	if skew, by := s.skew(res.RunID); skew != "no" || by != "" {
		t.Errorf("the shadows view says %q by %q", skew, by)
	}
}

// A new run of another Builder's, after a run that declared its end with
// nothing committed, is told that the ticket's text is as that run was handed
// it where the address alone changed, and that it changed where a person
// revised it too.
func TestTheNextBuildersRunIsToldWhetherTheTextChanged(t *testing.T) {
	t.Parallel()
	const same, changed = "was handed it.", "its text has changed since"
	for _, revised := range []bool{false, true} {
		t.Run(map[bool]string{false: "the address alone", true: "the body too"}[revised], func(t *testing.T) {
			t.Parallel()
			h := newHandover(t, "")
			tk := h.ticket(goodBody)
			res, was, err := h.run(tk.ID, declaring(t, bridge.ReasonCannotComplete, false))
			if err == nil || was.Declared == "" || was.VerifiedCommit != "" {
				t.Fatalf("api's run: %+v, %v", res, err)
			}
			h.to(tk.ID, "web")
			if revised {
				h.set(tk.ID, func(x *ticket.Ticket) { x.Body += "\nThe far end is meant.\n" })
			}
			h.ready(tk.ID)
			if res, rec, err := h.run(tk.ID, goodWork(t)); err != nil || rec.Builder != "web" {
				t.Fatalf("web's run: %+v, %v", res, err)
			}
			prompt := h.sessions["web"].spec.Prompt
			if !strings.Contains(prompt, was.RunID) || strings.Contains(prompt, changed) != revised || strings.Contains(prompt, same) == revised {
				t.Errorf("revised %v; the prompt:\n%s", revised, prompt)
			}
		})
	}
}

// A run the daemon picked for one Builder whose ticket is another's by the
// run's own read is refused before its claim, for a session and for a gate
// judged again, with no session started and nothing written; and the run the
// daemon then picks for the ticket's Builder goes on.
func TestARunPickedForOneBuilderTakesUpNoOthersTicket(t *testing.T) {
	t.Parallel()
	refused := func(t *testing.T, h *handover, id string, start func() (Result, error)) {
		t.Helper()
		before, runs := h.read(id), len(h.runs())
		launched := h.sessions["api"].launched + h.sessions["web"].launched
		h.driver.PickedFor = "api"
		h.to(id, "web")
		h.as("web")
		res, err := start()
		if err == nil || res.Status != "" || !strings.Contains(err.Error(), "ticket "+id+" is addressed to builder web") || !strings.Contains(err.Error(), "started this run for builder api") {
			t.Fatalf("picked for api, the ticket web's: %+v, %v", res, err)
		}
		// The one write is the person's.
		if after := h.read(id); after.Version != before.Version+1 || after.Status != before.Status || len(after.Comments) != len(before.Comments) || len(h.runs()) != runs || h.sessions["api"].launched+h.sessions["web"].launched != launched {
			t.Fatalf("the refused run wrote: %+v, %d records", after, len(h.runs()))
		}
	}
	t.Run("a session", func(t *testing.T) {
		t.Parallel()
		h := newHandover(t, "")
		tk := h.ticket(goodBody)
		refused(t, h, tk.ID, func() (Result, error) { return h.driver.Run(t.Context(), tk.ID) })
		h.driver.PickedFor = "web"
		if res, rec, err := h.run(tk.ID, goodWork(t)); err != nil || res.Status != ticket.StatusInReview || rec.Builder != "web" {
			t.Errorf("picked for web: %+v, %v", res, err)
		}
	})
	t.Run("a gate judged again", func(t *testing.T) {
		t.Parallel()
		h := newHandover(t, "")
		tk := h.ticket(goodBody)
		h.setLimit(tk.ID, 2)
		if _, was, err := h.run(tk.ID, threeLines(t)); err == nil || !was.Pushed {
			t.Fatalf("api's run: %+v, %v", was, err)
		}
		h.setLimit(tk.ID, 10)
		refused(t, h, tk.ID, func() (Result, error) { return h.driver.GateAgain(t.Context(), tk.ID) })
		h.to(tk.ID, "api")
		h.as("api")
		if res, err := h.driver.GateAgain(t.Context(), tk.ID); err != nil || res.Status != ticket.StatusInReview || h.record(res.RunID).Builder != "api" {
			t.Errorf("picked for api, the ticket back: %+v, %v", res, err)
		}
	})
}

// A branch taken over from another Builder that a person moves or deletes at
// origin once the round has cloned it is pushed over by nothing: the round
// fails at its push, and origin holds what the person left there.
func TestATakenOverBranchThatMovedSinceTheCloneIsNotPushedOver(t *testing.T) {
	t.Parallel()
	for name, play := range map[string]func(h *handover, branch string) string{
		"moved": func(h *handover, branch string) string { return h.onTop(branch) },
		"deleted": func(h *handover, branch string) string {
			testutil.Git(h.t, h.remote, "update-ref", "-d", "refs/heads/"+branch)
			return ""
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHandover(t, "")
			tk, was := h.inReview("api")
			h.asks(tk.ID, was.Branch, "2001", "web-reviewer")
			h.to(tk.ID, "web")
			var at, left string
			res, rec, err := h.run(tk.ID, func(spec runner.RunSpec) {
				starting(t, &at, "second.txt")(spec)
				left = play(h, was.Branch)
			})
			if err == nil || at != was.VerifiedCommit || res.Failure == nil || res.Failure.Stage != StagePush || !strings.Contains(res.Failure.Reason, was.Branch) {
				t.Fatalf("web's round, its clone begun at %s: %+v, %v", at, res, err)
			}
			if got := h.onOrigin(was.Branch); got != left || left == was.VerifiedCommit || rec.Pushed || rec.VerifiedCommit == "" {
				t.Errorf("origin holds the branch at %q, want %q; the record %+v", got, left, rec)
			}
			if refs := testutil.GitOut(t, h.remote, "for-each-ref", "--format=%(objectname)", "refs/heads/"); strings.Contains(refs, rec.VerifiedCommit) {
				t.Errorf("the round's commit reached origin: %s", refs)
			}
		})
	}
}
