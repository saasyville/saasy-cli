//go:build integration

package run

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// levelTo sets the ticket's level, and its allow_below_tier, as a person's
// update would.
func (s *scratch) levelTo(id string, level int, below bool) {
	s.t.Helper()
	if _, err := s.svc.Update(s.t.Context(), id, "level", func(x *ticket.Ticket) error {
		x.Level, x.AllowBelowTier = level, below
		return nil
	}); err != nil {
		s.t.Fatal(err)
	}
}

// tiers commits a charter of the scratch's Builder api, with its table's
// extra lines, and, where web is set, a second Builder web at tier 5 on api's
// repository (the tier rule counts its repository's alone),
// api's entry at tier apiTier, every other entry at 5.
func (s *scratch) tiers(apiTier string, extra string, web bool) {
	s.t.Helper()
	s.tiersOn(apiTier, extra, web, s.remote)
}

// tiersOn is tiers with web's remote.
func (s *scratch) tiersOn(apiTier string, extra string, web bool, webRemote string) {
	s.t.Helper()
	text := testutil.CharterHead("sv") + strings.Replace(testutil.CharterBuilder("api", s.remote, "plain"), "account =", extra+"account =", 1)
	if web {
		text += strings.Replace(testutil.CharterBuilder("web", webRemote, "plain"), `model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, 1)
	}
	text, roster := testutil.Completed(text)
	api := testutil.RosterEntry("builder;code;claudecode;claude-fable-5-1;high")
	roster = strings.Replace(roster, api, strings.Replace(api, "tier = 5", "tier = "+apiTier, 1), 1)
	s.charterCommit(map[string]string{"charter.toml": text, "roster.toml": roster}, "the tiers")
}

// The pull request's level, the run's half: the level the
// Builder reports through ticket_level is on its record as pr_level, with
// above_level where it is above its ticket's, and the pull request's body
// opens with saasy's line saying it is read at the higher level, before the
// Builder's summary; a run whose Builder reported none says so in the body's
// Run section, and is refused nothing; and ticket_update's diff_estimate and
// diff_limit_needed are on the record. The tool is bridge's test of this
// name.
func TestThePullRequestIsRatedByTheRiskLevels(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	work := goodWork(t)
	s.session.work = func(spec runner.RunSpec) {
		work(spec)
		for _, level := range []int{3, 4} {
			if a := bridgeCall(t, spec, bridge.ToolTicketLevel, map[string]int{"level": level}); a.Error != "" {
				t.Fatalf("ticket_level was refused: %s", a.Error)
			}
		}
	}
	res, err := s.driver.Run(t.Context(), s.ticket(goodBody).ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rec := s.record(res.RunID); rec.PRLevel != 4 || !rec.AboveLevel || rec.Level != 2 {
		t.Errorf("the record: pr_level %d, above_level %v, level %d", rec.PRLevel, rec.AboveLevel, rec.Level)
	}
	body := s.host.opened[0].Body
	if !strings.HasPrefix(body, "**Level 4, above its ticket's level 2:** the Builder reported this pull request at level 4 on the risk levels' table, and its ticket was filed at level 2, so it is read at level 4.\n\n## Builder's summary") || !strings.Contains(body, "- level 4, as the Builder reported it (`ticket_level`); its ticket's is 2\n") {
		t.Errorf("the body:\n%s", body)
	}

	s = newScratch(t, nil)
	res, err = s.driver.Run(t.Context(), s.ticket(goodBody).ID)
	if err != nil {
		t.Fatalf("a run with no level reported: %v", err)
	}
	if rec, body := s.record(res.RunID), s.host.opened[0].Body; rec.PRLevel != 0 || rec.AboveLevel || !strings.HasPrefix(body, "## Builder's summary") || !strings.Contains(body, "- level: the Builder reported none (`ticket_level`); its ticket's is 2\n") {
		t.Errorf("a run with no level reported: %+v\n%s", rec.BuilderPart, body)
	}

	s = newScratch(t, nil)
	s.session.work = func(spec runner.RunSpec) {
		args := map[string]any{"status": "failed", "reason": bridge.ReasonCannotComplete, "detail": "two tickets", "diff_estimate": 7200, "diff_limit_needed": 8000}
		if a := bridgeCall(t, spec, bridge.ToolTicketUpdate, args); a.Error != "" {
			t.Fatalf("the declared outcome was refused: %s", a.Error)
		}
	}
	res, _ = s.driver.Run(t.Context(), s.ticket(goodBody).ID)
	if rec := s.record(res.RunID); rec.DiffEstimate != 7200 || rec.DiffLimitNeeded != 8000 || rec.Declared != bridge.ReasonCannotComplete {
		t.Errorf("the diff's two numbers on the record: %+v", rec.BuilderPart)
	}
}

// A ticket's level and tags, the run's half: a task with no level is refused
// at preflight, naming the command that sets it, and nothing is claimed; and
// a run's tags are its ticket's, each as its word, where it has some, and
// else its Builder table's. The commands are ticket's test of this name.
func TestATaskNeedsALevelAndItsRunCarriesItsTags(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	tk := s.ticket(goodBody)
	s.levelTo(tk.ID, 0, false)
	var refused *PreflightError
	if res, err := s.driver.Run(t.Context(), tk.ID); !errors.As(err, &refused) || !strings.Contains(err.Error(), "`saasy ticket update "+tk.ID+" --level <n>` sets it") || res.Status != "" {
		t.Fatalf("a task with no level: %+v, %v", res, err)
	}
	s.tiers("5", "tags = [\"golang\"]\n", false)
	s.levelTo(tk.ID, 2, false)
	res, err := s.driver.Run(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rec := s.record(res.RunID); !slices.Equal(rec.Tags, []string{"go"}) {
		t.Errorf("the Builder table's tags, as their words: %q", rec.Tags)
	}
	s.landed(tk.ID)
	tagged, err := s.svc.Create(t.Context(), ticket.Ticket{To: "api", Title: "Add a thing", Body: goodBody, Level: 2, Tags: []string{"testing", "cli"}})
	if err != nil {
		t.Fatal(err)
	}
	if res, err = s.driver.Run(t.Context(), tagged.ID); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rec := s.record(res.RunID); !slices.Equal(rec.Tags, []string{"test", "cli"}) {
		t.Errorf("the ticket's tags replace the Builder's: %q", rec.Tags)
	}
}

// A task above its entry's tier is refused at preflight, before its claim, for
// its Builder's table and for its override, where a Builder on its repository
// that takes tasks is at its tier; taken where none is, one on another
// repository at it among them, and taken under a person's allow_below_tier,
// each record marked below_tier; and a gate judged again is held to the same
// rule, its override checked too. The schedule's half is ticket's test of
// this name, the lookup's charter's.
func TestPreflightsLevelAndTierRule(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	s.tiers("2", "", true)
	tk := s.ticket(goodBody)
	s.levelTo(tk.ID, 4, false)
	var refused *PreflightError
	if _, err := s.driver.Run(t.Context(), tk.ID); !errors.As(err, &refused) || !strings.Contains(err.Error(), "is level 4, and its entry builder;code;claudecode;claude-fable-5-1;high is at tier 2") {
		t.Errorf("a level above its table's entry's tier: %v", err)
	}
	if _, err := s.svc.Update(t.Context(), tk.ID, "effort", func(x *ticket.Ticket) error { x.Effort = "max"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.driver.Run(t.Context(), tk.ID); !errors.As(err, &refused) || !strings.Contains(err.Error(), "its --model or --effort: its entry builder;code;claudecode;claude-fable-5-1;max is not in roster.toml") {
		t.Errorf("an override whose entry the roster lacks: %v", err)
	}
	if _, err := s.svc.Update(t.Context(), tk.ID, "effort", func(x *ticket.Ticket) error { x.Effort = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	s.levelTo(tk.ID, 4, true)
	res, err := s.driver.Run(t.Context(), tk.ID)
	if rec := s.record(res.RunID); err != nil || !rec.BelowTier || rec.Tier != 2 || rec.Level != 4 {
		t.Errorf("taken under allow_below_tier: %+v, %v", rec, err)
	}

	s = newScratch(t, nil)
	s.tiers("2", "", false)
	tk = s.ticket(goodBody)
	s.levelTo(tk.ID, 4, false)
	res, err = s.driver.Run(t.Context(), tk.ID)
	if rec := s.record(res.RunID); err != nil || !rec.BelowTier || rec.Tier != 2 {
		t.Errorf("taken where no Builder is at its tier: %+v, %v", rec, err)
	}
	// The rule counts the ticket's repository alone: a tier-5 Builder on
	// another repository leaves a level-5 task of api's taken below its tier.
	s = newScratch(t, nil)
	s.tiersOn("2", "", true, "git@example.invalid:org/web.git")
	tk = s.ticket(goodBody)
	s.levelTo(tk.ID, 5, false)
	res, err = s.driver.Run(t.Context(), tk.ID)
	if rec := s.record(res.RunID); err != nil || !rec.BelowTier || rec.Tier != 2 || rec.Level != 5 {
		t.Errorf("taken where the Builder at its tier is on another repository: %+v, %v", rec, err)
	}

	// A gate judged again: the tier lowered under it with a Builder at its
	// tier, and then an override the roster lacks, each refused.
	s, tk, _ = failedAtTheGate(t)
	s.setLimit(tk.ID, 10)
	s.tiers("1", "", true)
	if _, err := s.driver.GateAgain(t.Context(), tk.ID); !errors.As(err, &refused) || !strings.Contains(err.Error(), "is level 2, and its entry builder;code;claudecode;claude-fable-5-1;high is at tier 1") {
		t.Errorf("a gate judged again below its tier: %v", err)
	}
	s.tiers("5", "", true)
	if _, err := s.svc.Update(t.Context(), tk.ID, "effort", func(x *ticket.Ticket) error { x.Effort = "max"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.driver.GateAgain(t.Context(), tk.ID); !errors.As(err, &refused) || !strings.Contains(err.Error(), "its --model or --effort: its entry builder;code;claudecode;claude-fable-5-1;max is not in roster.toml") {
		t.Errorf("a gate judged again with an override the roster lacks: %v", err)
	}
}

// A Claude run's record and a Codex run's carry the ticket's level, its
// entry's tier, below_tier, and the tags, copied at the claim; a gate judged
// again copies all four from the run whose session made its commit, though the
// ticket's level and tags changed since. The index's columns are ticket's test
// of this name.
func TestTheClaimCopiesLevelTierAndTags(t *testing.T) {
	t.Parallel()
	s := newScratch(t, nil)
	s.tiers("3", "tags = [\"cli\"]\n", false)
	res, err := s.driver.Run(t.Context(), s.ticket(goodBody).ID)
	if rec := s.record(res.RunID); err != nil || rec.Level != 2 || rec.Tier != 3 || rec.BelowTier || !slices.Equal(rec.Tags, []string{"cli"}) {
		t.Errorf("a Claude run's record: %+v, %v", rec, err)
	}

	s = newScratch(t, nil)
	codexBuilder(t, s)
	res, err = s.driver.Run(t.Context(), s.ticket(goodBody).ID)
	if rec := s.record(res.RunID); err != nil || rec.Level != 2 || rec.Tier != 5 || rec.Harness != "codex" {
		t.Errorf("a Codex run's record: %+v, %v", rec, err)
	}

	s, tk, first := failedAtTheGate(t)
	s.setLimit(tk.ID, 10)
	if _, err := s.svc.Update(t.Context(), tk.ID, "level", func(x *ticket.Ticket) error { x.Level, x.Tags = 3, []string{"go"}; return nil }); err != nil {
		t.Fatal(err)
	}
	again, err := s.driver.GateAgain(t.Context(), tk.ID)
	if err != nil {
		t.Fatalf("GateAgain: %v", err)
	}
	if rec, was := s.record(again.RunID), s.record(first.RunID); rec.Level != 2 || rec.Level != was.Level || rec.Tier != was.Tier || rec.BelowTier != was.BelowTier || !slices.Equal(rec.Tags, was.Tags) || rec.Tier != 5 {
		t.Errorf("the gate-again's four, %d %d %v %q, the first run's %d %d %v %q", rec.Level, rec.Tier, rec.BelowTier, rec.Tags, was.Level, was.Tier, was.BelowTier, was.Tags)
	}
}
