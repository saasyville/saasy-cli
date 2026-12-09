package codex

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
)

// signInOf stands in for a subscription account's sign-in in the
// credentials folder.
type signInOf string

func (s signInOf) AccessToken(context.Context) (string, error) { return string(s), nil }

// A run on a subscription account hands its broker the account's sign-in to
// read and no key, and its spec may name one of the two alone; the plan's
// limit, the broker's end, is the server's in the run's record, judged again
// once the account's hold lifts, and never the account's refusal.
func TestAPlanRunHandsItsBrokerTheSignInAlone(t *testing.T) {
	l, spec, _, fb := fixture(t)
	both := spec
	both.BrokerTokens = signInOf("tok_plan_0a1b2c")
	if _, err := l.Launch(t.Context(), both); err == nil || !strings.Contains(err.Error(), "names both a key for its broker and its account's sign-in") {
		t.Errorf("a run handed a key and a sign-in: %v", err)
	}
	plan := spec
	plan.BrokerKey, plan.BrokerTokens = "", signInOf("tok_plan_0a1b2c")
	answer := make(chan error, 1)
	go answerBridge(t, plan.RunDir, answer)
	if _, err := l.Launch(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	<-answer
	if fb.key != "" || fb.tokens != plan.BrokerTokens {
		t.Errorf("the broker of a plan run was handed the key %q and the sign-in %v", fb.key.Reveal(), fb.tokens)
	}

	marker := filepath.Join(t.TempDir(), "marker")
	plant(t, filepath.Dir(marker), "marker", "t")
	var res runner.RunResult
	err := verdict(&res, session{thread: "t", ended: "turn.failed"}, &broker.End{Kind: broker.KindPlanLimit, Why: "the plan's limit"}, broker.Totals{}, "broker", nil, marker, false, spec)
	if err == nil || res.End != runner.EndVendor || res.APIError != broker.KindPlanLimit || res.Outcome != "" || slices.Contains([]string{"authentication_failed", "billing_error"}, res.APIError) {
		t.Errorf("the plan's limit: %+v, %v", res, err)
	}
}

// A run its broker ended on a stale access token is the server's end, the
// ticket going again once the daemon has renewed the sign-in, and never the
// account's refusal, which would hold the account until a person acts.
func TestAStaleTokensEndIsTheServersAndNoRefusedLogin(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	plant(t, filepath.Dir(marker), "marker", "t")
	var res runner.RunResult
	err := verdict(&res, session{thread: "t", ended: "turn.failed"}, &broker.End{Kind: broker.KindTokenStale, Why: "a stale token"}, broker.Totals{}, "broker", nil, marker, false, runner.RunSpec{RunID: "r"})
	if err == nil || res.End != runner.EndVendor || res.APIError != broker.KindTokenStale || res.Outcome != "" || slices.Contains([]string{"authentication_failed", "billing_error"}, res.APIError) {
		t.Errorf("a stale token's end: %+v, %v", res, err)
	}
}
