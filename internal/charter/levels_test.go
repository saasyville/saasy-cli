package charter

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// A project's own risk levels are templates/risk-levels.md, and an override
// under the review levels' old name, templates/review-levels.md, is refused,
// naming the new. The built-in template and skill are templates' test of
// this name.
func TestThePullRequestIsRatedByTheRiskLevels(t *testing.T) {
	text := charterOf("api", "git@example.invalid:town/api.git", "")
	if problems := checkLaid(t, text, map[string][]byte{"templates/risk-levels.md": []byte("# Our levels\n")}); len(problems) > 0 {
		t.Errorf("the project's own risk levels: %q", problems)
	}
	problems := checkLaid(t, text, map[string][]byte{"templates/review-levels.md": []byte("# Our levels\n")})
	if len(problems) == 0 || !strings.Contains(problems[0], "templates/review-levels.md is the review levels' old name") || !strings.Contains(problems[0], "a project's own is templates/risk-levels.md") {
		t.Errorf("an override under the old name: %q", problems)
	}
	if p := checkLaid(t, text, map[string][]byte{"templates/other.md": []byte("x\n")}); len(p) == 0 || !strings.Contains(p[0], "spec.md.tmpl, risk-levels.md, hooks.json.tmpl") || strings.Contains(p[0], "review-levels.md") {
		t.Errorf("the files templates/ may hold: %q", p)
	}
}

// A project's own Builder's instructions are
// templates/instructions/builder.md.tmpl, and an override under their old name
// is refused, naming the new and that the file moves there. The files
// templates/ may hold are listed with the new name first and the old nowhere,
// and the Architect's instructions beside it are no override.
func TestTheBuildersInstructionsOldNameIsRefusedNamingTheNew(t *testing.T) {
	text := charterOf("api", "git@example.invalid:town/api.git", "")
	own := []byte("You are {{.Builder.Name}}.\n")
	if problems := checkLaid(t, text, map[string][]byte{"templates/instructions/builder.md.tmpl": own}); len(problems) > 0 {
		t.Errorf("the project's own Builder's instructions: %q", problems)
	}
	problems := checkLaid(t, text, map[string][]byte{"templates/protocol.md.tmpl": own})
	if len(problems) == 0 {
		t.Fatal("an override under the old name is taken")
	}
	testutil.SaysEach(t, "the refusal of the old name", problems[0], "templates/protocol.md.tmpl", "old name", "templates/instructions/builder.md.tmpl", "Move the file there")
	for _, name := range []string{"templates/other.md", "templates/instructions/architect.md.tmpl"} {
		p := checkLaid(t, text, map[string][]byte{name: []byte("x\n")})
		if len(p) == 0 || !strings.Contains(p[0], "instructions/builder.md.tmpl, ticket.md.tmpl, spec.md.tmpl") || strings.Contains(p[0], "protocol") {
			t.Errorf("%s: the files templates/ may hold: %q", name, p)
		}
	}
}

// Place returns a ticket's entry with its tier, its Builder's table with any
// --model or --effort laid over it, whether or not the ticket overrides
// anything; the Builder table's tags each as its word; and the highest tier
// the entries that take work of the Builders on its Builder's repository
// reach, by each one's tier: web, on api's repository spelled another way,
// is counted, and ops, at tier 5 on another repository, is not. The rule
// itself is ticket's and run's test of this name.
func TestPreflightsLevelAndTierRule(t *testing.T) {
	low := "builder;code;claudecode;claude-sonnet-5-5;high"
	tags := "tags = [\"golang\", \"cli\"]\naccount ="
	text := head + strings.Replace(testutil.CharterBuilder("api", "git@example.invalid:town/api.git", "go"), "account =", tags, 1) +
		strings.NewReplacer(`model = "claude-fable-5-1"`, `model = "claude-sonnet-5-5"`, "account =", tags).Replace(testutil.CharterBuilder("web", "https://example.invalid/Town/api", "go")) +
		strings.NewReplacer(`model = "claude-fable-5-1"`, `model = "claude-opus-5-5"`, `effort = "high"`, `effort = "xhigh"`).Replace(testutil.CharterBuilder("ops", "git@example.invalid:town/ops.git", "go"))
	// Each entry's text with one change of its own.
	entry := func(key, from, to string) string { return strings.Replace(testutil.RosterEntry(key), from, to, 1) }
	roster := testutil.RosterEntry(architectKey) + entry(builderKey, "tier = 5", "tier = 2") + entry(low, "tier = 5", "tier = 4") + testutil.RosterEntry("builder;code;claudecode;claude-opus-5-5;xhigh")
	ch := charterWith(t, text, roster)
	p, err := ch.Place("api", "", "")
	if err != nil || p.Entry.Key.String() != builderKey || p.Entry.Tier != 2 || !slices.Equal(p.Tags, []string{"go", "cli"}) || p.Top != 4 || !maps.Equal(p.Tiers, map[string]int{"api": 2, "web": 4}) {
		t.Errorf("the Builder's own entry: %+v, %v", p, err)
	}
	if got := p.Reaching(4); !slices.Equal(got, []string{"web"}) || len(p.Reaching(5)) != 0 {
		t.Errorf("the Builders on the repository at tier 4: %v; at 5: %v", got, p.Reaching(5))
	}
	if p, err := ch.Place("api", "claude-opus-5-5", "xhigh"); err != nil || p.Entry.Tier != 5 || p.Top != 4 {
		t.Errorf("an override's entry: %+v, %v", p, err)
	}
	if p, err := ch.Place("ops", "", ""); err != nil || p.Top != 5 || !maps.Equal(p.Tiers, map[string]int{"ops": 5}) {
		t.Errorf("another repository's Builder: %+v, %v", p, err)
	}
	// An entry that takes no work raises no one's top. ops keeps its entry, so
	// that the one problem the check finds is the retired entry's own.
	off := testutil.RosterEntry(architectKey) + entry(builderKey, "tier = 5", "tier = 2") + entry(low, "tier = 5", "tier = 0") + testutil.RosterEntry("builder;code;claudecode;claude-opus-5-5;xhigh")
	got := checked{}
	got.judge(place{project: "town", home: t.TempDir(), root: t.TempDir()}, map[string][]byte{File: []byte(text), RosterFile: []byte(off)})
	// web's table names a retired entry, which the check refuses; the lookup
	// on what it read counts it in no top.
	ch.Roster, _, err = ParseRoster([]byte(off), rosterToday())
	if err != nil {
		t.Fatal(err)
	}
	if p, err := ch.Place("api", "", ""); err != nil || p.Top != 2 || len(got.problems) != 1 || !strings.Contains(got.problems[0], "its entry "+low+" is retired in roster.toml (tier 0)") {
		t.Errorf("a retired Builder's entry counted in the top, or not refused alone: %+v, %v, %q", p, err, got.problems)
	}
}
