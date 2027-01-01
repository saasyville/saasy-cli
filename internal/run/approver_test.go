package run

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A round that answered the review of the charter's approver, and a gate-again
// of one, ask for no review of them on a host in app mode, and the comment
// says when they are asked. Any other person is asked again, and so is the
// approver in token mode, where the daemon asks nobody.
func TestARoundThatAnsweredTheApproversReviewAsksThemForNoneInAppMode(t *testing.T) {
	t.Parallel()
	later := []string{"Review 2001 by reviewer is the approver's", "no review is asked of them now", "only once the pull request is said to be ready to merge"}
	again := []string{"Review 2001 by reviewer is requested again"}
	for _, c := range []struct {
		name, approver, mode string
		said, requested      []string
	}{
		{"the approver in app mode", "Reviewer", config.IdentityApp, later, nil},
		{"another person in app mode", "octocat", config.IdentityApp, again, []string{"7: reviewer"}},
		{"nobody named in app mode", "", config.IdentityApp, again, []string{"7: reviewer"}},
		{"the approver in token mode", "reviewer", config.IdentityToken, again, []string{"7: reviewer"}},
	} {
		for _, gateAgain := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, gate-again %v", c.name, gateAgain), func(t *testing.T) {
				t.Parallel()
				host := &pullHost{reviews: codehost.ReviewList{Reviews: []codehost.Review{marked(codehost.VerdictChangesRequested)}}}
				svc, a, j := keptWorld(t, host)
				host.pull = roundPull(a.rec.Branch)
				j.queue, j.rule.mode, j.login = charter.MergeQueue{Approver: c.approver}, c.mode, "mayor"
				if gateAgain {
					j.round, j.review, j.reask = 0, nil, true
				}
				var warned []string
				j.warn = func(format string, args ...any) { warned = append(warned, fmt.Sprintf(format, args...)) }
				d := &Driver{Paths: config.Paths{Root: t.TempDir()}, Config: config.Default(), Gate: passingGate{}, Project: "proj"}
				res, err := d.judge(a, j, j.ticket, "")
				last := lastComment(t, svc, a)
				if err != nil || res.Status != ticket.StatusInReview || !slices.Equal(host.requested, c.requested) ||
					slices.ContainsFunc(c.said, func(fact string) bool { return !strings.Contains(last, fact) }) {
					t.Errorf("%+v, %v; requested %q; the comment %q", res, err, host.requested, last)
				}
				if slices.ContainsFunc(warned, func(w string) bool { return strings.Contains(w, "Review 2001") }) {
					t.Errorf("warned %q", warned)
				}
			})
		}
	}
}

// modeHost is a code host that has the run in one mode and answers one state
// of the rule.
type modeHost struct {
	codehost.Host
	mode, state string
}

func (h modeHost) Identity(context.Context, codehost.Repo) (codehost.Identity, error) {
	return codehost.Identity{Mode: h.mode, Login: "saasy"}, nil
}

func (modeHost) Credential(context.Context, codehost.Repo) (codehost.Credential, error) {
	return codehost.Credential{Token: "ghs_aTokenOfTheStage"}, nil
}

func (modeHost) CheckAccess(context.Context, codehost.Repo, codehost.Credential) error { return nil }

func (h modeHost) CheckRule(context.Context, codehost.Repo, string) (codehost.Rule, error) {
	return codehost.Rule{State: h.state, Reason: "the rule as read"}, nil
}

// A run keeps the mode it is on the host in, whether the host holds the rule
// or not, which tells whom it asks for a review.
func TestARunKeepsTheModeItIsOnTheHostIn(t *testing.T) {
	t.Parallel()
	for _, state := range []string{codehost.RuleHeld, codehost.RuleNotHeld} {
		for _, mode := range []string{config.IdentityApp, config.IdentityToken} {
			_, rule, _, err := (&Driver{}).askHost(t.Context(), boundRun, modeHost{mode: mode, state: state}, codehost.Repo{}, "api", false, func(string, ...any) {})
			if err != nil || rule.mode != mode {
				t.Errorf("rule %s in %s mode: kept %q, %v", state, mode, rule.mode, err)
			}
		}
	}
}
