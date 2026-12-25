package charter

import (
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// ruleIDsOf are the IDs of the rules a text holds, in their order.
func ruleIDsOf(text string) []string {
	var ids []string
	for _, item := range markdown.Parse([]byte(text)).TaggedItems() {
		ids = append(ids, item.Code)
	}
	return ids
}

// A Builder's run is given the rules written for a Builder and no other, each
// group under its heading: saasy's default ones, the project's own, whole and
// in their file's order, after words that say they hold in each repository and
// how a Builder proposes a change, and saasy's safety ones, which name no
// folder of the machine. A default rule that [rules] off names is left out;
// with each of a Builder's off, or a project with no rule for a Builder, the
// group is empty and the safety rules stand as they were.
func TestABuildersRunIsGivenTheBuildersRulesAlone(t *testing.T) {
	architect, builder := []string{templates.RoleArchitect}, []string{templates.RoleBuilder}
	words, hours := "- **Words** (`town-words`). Plain ones, never `{{.Project}}`.\n  - no jargon\n", "- **Hours** (`town-hours`). By day.\n"
	project := []studioindex.Rule{{ID: "town-words", Roles: builder, Text: words}, {ID: "town-plans", Roles: architect, Text: "- **Plans** (`town-plans`). Short ones.\n"}, {ID: "town-hours", Roles: append(architect, builder...), Text: hours}}
	own := defaultRulesFor(t, templates.RoleBuilder)
	given, err := builderRules(Rules{}, project, "c0")
	if err != nil {
		t.Fatal(err)
	}
	if got := ruleIDsOf(given.Default); !slices.Equal(got, own) || !slices.Equal(headings(given.Default), []string{defaultHeading}) {
		t.Errorf("the default rules are %q, want %q under their heading:\n%s", got, own, given.Default)
	}
	if got := ruleIDsOf(given.Safety); !slices.Equal(got, []string{"saasy-keep-the-tests"}) || !slices.Equal(headings(given.Safety), []string{safetyHeading}) {
		t.Errorf("the safety rules are %q:\n%s", got, given.Safety)
	}
	for _, path := range []string{"studio at", "/charter", "/records"} {
		if strings.Contains(given.Safety, path) {
			t.Errorf("a Builder's safety rules name a folder of the machine, %q:\n%s", path, given.Safety)
		}
	}
	opening, written, _ := strings.Cut(given.Project, "- **Words**")
	if "- **Words**"+written != words+hours || !slices.Equal(headings(given.Project), []string{projectHeading}) || given.Commit != "c0" {
		t.Errorf("the project's rules, of commit %q:\n%s", given.Commit, given.Project)
	}
	testutil.SaysEach(t, "the project's rules' opening", opening, "this project's own rules", "hold in each of its repositories", "To propose a change", "send a note to the Architect")
	if strings.Contains(opening, "studio") {
		t.Errorf("a Builder is told of a studio it cannot write: %q", opening)
	}

	for _, c := range []struct {
		row  string
		off  []string
		want []string
	}{
		{"one of the Builders' own off", []string{"saasy-the-codes-way"}, own[:2]},
		{"one of both roles' off", []string{"saasy-one-home"}, own[1:]},
		{"one of the Architect's off, and an old ID", []string{"saasy-steps", "saasy-gotchas"}, own},
		{"every default rule off", defaultRuleIDs(t), nil},
	} {
		got, err := builderRules(Rules{Off: c.off}, project[1:2], "")
		if err != nil {
			t.Fatalf("%s: %v", c.row, err)
		}
		if ids := ruleIDsOf(got.Default); !slices.Equal(ids, c.want) || (got.Default == "") != (c.want == nil) {
			t.Errorf("%s: the default rules are %q, want %q:\n%s", c.row, ids, c.want, got.Default)
		}
		if got.Safety != given.Safety {
			t.Errorf("%s: the safety rules are\n%s", c.row, got.Safety)
		}
		if got.Project != "" {
			t.Errorf("%s: a rule of the Architect's alone is given:\n%s", c.row, got.Project)
		}
	}
}
