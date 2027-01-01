//go:build integration

package run

import (
	"context"
	"testing"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// inAppMode is the stand-in host with the run on it as saasy's own App.
type inAppMode struct{ *fakeHost }

func (inAppMode) Identity(context.Context, codehost.Repo) (codehost.Identity, error) {
	return codehost.Identity{Mode: config.IdentityApp, Login: "saasy-app[bot]"}, nil
}

// A whole round, and a gate-again of one, go by the approver of the charter's
// commit and by the mode the host answers.
func TestAWholeRoundAndItsGateAgainAskTheCharterApproverForNoReview(t *testing.T) {
	t.Parallel()
	for name, gateAgain := range map[string]bool{"a round": false, "a gate-again of a round": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := roundScratch(t, nil, "")
			s.charterCommit(map[string]string{
				"charter.toml": testutil.CharterHead("sv") + "[merge_queue]\napprover = \"reviewer\"\n" + testutil.CharterBuilder("api", githubRemote, "plain"),
			}, "the approver")
			s.driver.Host = func(string, map[string]config.Host, Secrets) (codehost.Host, codehost.Repo, error) {
				return inAppMode{s.host}, codehost.Repo{Host: codehost.GitHubHost, Owner: "org", Name: "api"}, nil
			}
			tk := s.ticket(goodBody)
			first, err := s.driver.Run(t.Context(), tk.ID)
			if err != nil {
				t.Fatal(err)
			}
			s.askedForChanges(tk, s.record(first.RunID))
			s.session.work = threeLines(t)
			if gateAgain {
				s.setLimit(tk.ID, 2)
			}
			res, err := s.driver.Run(t.Context(), tk.ID)
			if gateAgain {
				if err == nil || res.Failure == nil || res.Failure.Stage != StageGate {
					t.Fatalf("the round should fail at its gate: %+v, %v", res, err)
				}
				s.setLimit(tk.ID, 10)
				res, err = s.driver.GateAgain(t.Context(), tk.ID)
			}
			if got := s.read(tk.ID); err != nil || res.Status != ticket.StatusInReview || len(s.host.requested) != 0 || !commented(got, "no review is asked of them now") {
				t.Errorf("%+v, %v; requested %q; the comments %+v", res, err, s.host.requested, got.Comments)
			}
		})
	}
}
