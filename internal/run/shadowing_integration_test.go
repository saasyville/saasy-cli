//go:build integration

package run

import (
	"errors"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// keptWeb commits a charter of api, at tier apiTier, and web, on api's
// repository at tier 5 and kept for shadowing, and gives the scratch's
// service the charter's Builders and lookup, as a command opening it would.
func (s *scratch) keptWeb(apiTier string) {
	s.t.Helper()
	web := strings.NewReplacer(`model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, "account =", "shadow = true\naccount =").Replace(testutil.CharterBuilder("web", s.remote, "plain"))
	text, roster := testutil.Completed(testutil.CharterHead("sv") + testutil.CharterBuilder("api", s.remote, "plain") + web)
	api := testutil.RosterEntry("builder;code;claudecode;claude-fable-5-1;high")
	roster = strings.Replace(roster, api, strings.Replace(api, "tier = 5", "tier = "+apiTier, 1), 1)
	s.charterCommit(map[string]string{"charter.toml": text, "roster.toml": roster}, "web kept for shadowing")
	s.svc.Builders, s.svc.KeptForShadowing, s.svc.Place = s.driver.Charter.Builders.Names(), s.driver.Charter.Builders.KeptForShadowing(), s.driver.Charter.Place
}

// A ready task of api's, which a later charter keeps for shadowing, is refused
// at its next preflight, its run by hand and a gate judged again each
// refused before its claim, the refusal naming api, saying it is kept for
// shadowing and to address the task to another Builder of its repository
// that takes tasks, and nothing written to the records: no run's record, the
// ticket as it was. Preflight's rows are
// TestPreflightRefusesATaskWhoseBuilderIsKeptForShadowing.
func TestARunOfATaskWhoseBuilderIsKeptForShadowingIsRefusedBeforeItsClaim(t *testing.T) {
	t.Parallel()
	kept := func(id string) []string {
		return []string{"ticket " + id + ": its builder api is kept for shadowing", "Address it to another Builder of its repository that takes tasks: `saasy ticket update " + id + " --to <builder>`"}
	}
	refusedAll := func(err error, says []string) bool {
		var refused *PreflightError
		if !errors.As(err, &refused) {
			return false
		}
		for _, s := range says {
			if !strings.Contains(err.Error(), s) {
				return false
			}
		}
		return true
	}

	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.tiers("5", "shadow = true\n", false)
	before := s.read(tk.ID)
	if res, err := s.driver.Run(t.Context(), tk.ID); !refusedAll(err, kept(tk.ID)) || res.Status != "" {
		t.Errorf("a run by hand: %+v, %v", res, err)
	}
	if after := s.read(tk.ID); after.Version != before.Version || after.Status != ticket.StatusReady || len(s.svc.Store.RunsOf(tk.ID)) != 0 {
		t.Errorf("the refused run wrote %+v, %d runs", after, len(s.svc.Store.RunsOf(tk.ID)))
	}

	s, tk, _ = failedAtTheGate(t)
	s.setLimit(tk.ID, 10)
	s.tiers("5", "shadow = true\n", false)
	before, runs := s.read(tk.ID), len(s.svc.Store.RunsOf(tk.ID))
	if _, err := s.driver.GateAgain(t.Context(), tk.ID); !refusedAll(err, kept(tk.ID)) {
		t.Errorf("a gate judged again: %v", err)
	}
	if after := s.read(tk.ID); after.Version != before.Version || after.Status != before.Status || len(s.svc.Store.RunsOf(tk.ID)) != runs {
		t.Errorf("the refused gate-again wrote %+v, %d runs", after, len(s.svc.Store.RunsOf(tk.ID)))
	}
}

// The claim's below_tier, where the only Builder on a task's repository that
// reaches its level is kept for shadowing: a level-4 task of api's, at tier 2,
// web at tier 5 on its repository and kept for shadowing, is taken below its
// tier and its record marked so. The rule's words are ticket's
// TestTheTierRuleCountsNoBuilderKeptForShadowingAndAMarkMayNameOne.
func TestATaskIsTakenBelowItsTierWhereOnlyABuilderKeptForShadowingReachesIt(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	s.keptWeb("2")
	tk := s.ticket(goodBody)
	s.levelTo(tk.ID, 4, false)
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rec := s.record(res.RunID); !rec.BelowTier || rec.Tier != 2 || rec.Level != 4 || rec.Builder != "api" {
		t.Errorf("the record: below_tier %v, tier %d, level %d, builder %s", rec.BelowTier, rec.Tier, rec.Level, rec.Builder)
	}
}

// A shadow whose Builder is kept for shadowing: a task of api's marked to be
// shadowed by web, so kept, is filed, its real run passes preflight and opens
// its pull request, and web's shadow starts and runs as any shadow, on its
// real run's recorded limits, refused by no check of a task's Builder.
func TestAShadowByABuilderKeptForShadowingRunsOnItsRealRunsLimits(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	s.keptWeb("5")
	tk, err := s.svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "Add a thing", Body: goodBody, Level: 2, Shadow: "web", Limits: &config.Limits{MaxDiffLines: 900}})
	if err != nil {
		t.Fatalf("a task marked to be shadowed by web: %v", err)
	}
	real, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil || real.Status != ticket.StatusInReview {
		t.Fatalf("the real run: %+v, %v", real, err)
	}
	res, err := s.driver.Shadow(t.Context(), tk.ID, "web")
	if err != nil || res.Status != ticket.StatusDone || res.Builder != "web" {
		t.Fatalf("the shadow: %+v, %v", res, err)
	}
	rec, was := s.record(res.RunID), s.record(real.RunID)
	if !rec.IsShadow() || rec.ShadowOf != was.RunID || rec.Limits == nil || *rec.Limits != *was.Limits || rec.Limits.MaxDiffLines != 900 || rec.Model != "claude-opus-5-5" {
		t.Errorf("the shadow's record: %+v", rec)
	}
}
