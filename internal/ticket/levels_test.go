package ticket

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
)

// placed is a placement whose entry is at tier, the Builders on its
// repository reaching top: the ticket's own at tier, and one called web at
// top where it is higher.
func placed(tier, top int) func(string, string, string) (charter.Placement, error) {
	k, _ := config.ParseKey("builder;code;claudecode;claude-fable-5-1;high")
	tiers := map[string]int{"api": tier}
	if top > tier {
		tiers["web"] = top
	}
	return func(string, string, string) (charter.Placement, error) {
		return charter.Placement{Entry: charter.Entry{Key: k, Tier: tier, Active: true}, Top: top, Tiers: tiers}, nil
	}
}

// A task above its entry's tier is refused at schedule, naming what mends it
// and the Builders on its repository that take tasks at its tier, where one
// is, and nothing is written; taken where none of them is, the schedule
// warning that it runs below its tier; taken under a person's
// allow_below_tier, warned so too; and one at its tier taken, said as such.
// Preflight's half is run's test of this name, the lookup's charter's, and
// the commands' ticket's integration test.
func TestPreflightsLevelAndTierRule(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		level     int
		allow     bool
		tier, top int
		refused   string
		warned    string
		said      string
	}{
		{name: "at its tier", level: 3, tier: 3, top: 5, said: "is level 3, on entry builder;code;claudecode;claude-fable-5-1;high at tier 3"},
		{name: "above, a Builder at its tier", level: 4, tier: 3, top: 5, refused: "is level 4, and its entry builder;code;claudecode;claude-fable-5-1;high is at tier 3: a level-4 ticket goes to an entry of tier 4 or above, which the Builders on its repository that take tasks reach (web). Address it to a Builder of its repository that takes tasks at that tier"},
		{name: "above, no Builder at its tier", level: 5, tier: 3, top: 4, warned: "is taken below its tier, on entry builder;code;claudecode;claude-fable-5-1;high at tier 3, since no Builder on its repository that takes tasks is at tier 5 or above (the highest there is at 4)"},
		{name: "above, allow_below_tier", level: 4, allow: true, tier: 3, top: 5, warned: "is taken below its tier, on entry builder;code;claudecode;claude-fable-5-1;high at tier 3, by a person's allow_below_tier"},
	} {
		svc := newTestService(t, "p")
		var warned, said []string
		svc.Warn, svc.Say = func(m string) { warned = append(warned, m) }, func(m string) { said = append(said, m) }
		svc.Place = placed(c.tier, c.top)
		tk := mustCreate(t, svc, Ticket{Title: c.name, Status: StatusBacklog, Level: c.level, AllowBelowTier: c.allow})
		got, err := svc.Schedule(t.Context(), tk.ID)
		switch {
		case c.refused != "":
			if err == nil || !strings.Contains(err.Error(), c.refused) || !strings.Contains(err.Error(), "--allow-below-tier") {
				t.Errorf("%s: %v", c.name, err)
			}
			if back, _ := svc.Store.ReadTicket(tk.ID); back.Status != StatusBacklog || back.Version != tk.Version {
				t.Errorf("%s: the refused schedule wrote %+v", c.name, back)
			}
		case err != nil || got.Status != StatusReady:
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
		if c.warned != "" && (len(warned) != 1 || !strings.Contains(warned[0], c.warned)) || c.warned == "" && len(warned) > 0 {
			t.Errorf("%s: warned %q", c.name, warned)
		}
		if c.said != "" && (len(said) != 1 || !strings.Contains(said[0], c.said)) || c.said == "" && len(said) > 0 {
			t.Errorf("%s: said %q", c.name, said)
		}
	}
}

// A run's level, its entry's tier, and its tags are the index's columns,
// generated from its record, the tags read as a list with SQLite's JSON
// functions, at IndexVersion 4, 10 since the views, the views changed again,
// their results by the retry table, its no_result, each run's written
// version, their costs summed apart, and their gate returns. The copy at the
// claim is run's test of this name.
func TestTheClaimCopiesLevelTierAndTags(t *testing.T) {
	t.Parallel()
	if IndexVersion != 15 {
		t.Errorf("the index's version is %d, and its columns for the levels made it 4, the views 5, the views changed again 6, their results by the retry table 7, their no_result 8, each run's written version 9, their costs summed apart 10, a continued shadow's view 11, that view's chosen end and graded Builder 12, the views' gate returns 13, the lane a ticket of an older version is read as holding 14, and the views' minutes without a run's waits 15", IndexVersion)
	}
	svc := newTestService(t, "p")
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e11", Ticket: "ex-3f9a1c2", Project: "p", RunEntry: claude, Attempt: AttemptFirst,
		Level: 4, Tier: 3, BelowTier: true, Tags: []string{"go", "cli"}, StartedAt: svc.now(), Machine: "host-a", BuilderPart: BuilderPart{Builder: "b"}}
	rec.Normalize()
	if err := svc.Index.UpsertRun(rec); err != nil {
		t.Fatal(err)
	}
	var level, tier sql.NullInt64
	var tags sql.NullString
	if err := svc.Index.db.QueryRow(`SELECT level, tier, tags FROM runs`).Scan(&level, &tier, &tags); err != nil || level.Int64 != 4 || tier.Int64 != 3 || tags.String != `["go","cli"]` {
		t.Errorf("the columns: %v %v %v, %v", level, tier, tags, err)
	}
	var n int
	if err := svc.Index.db.QueryRow(`SELECT count(*) FROM runs, json_each(runs.tags) WHERE json_each.value = 'cli'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("a run found by one of its tags: %d, %v", n, err)
	}
}
