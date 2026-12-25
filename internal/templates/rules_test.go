package templates

import (
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The roles a rule may be written for are the config's, by the same names.
func TestARulesRolesAreTheConfigs(t *testing.T) {
	if !slices.Equal(Roles, config.Roles) {
		t.Errorf("the roles a rule names, %q, are not the config's, %q", Roles, config.Roles)
	}
}

// The binary's own rules: seven safety rules and fourteen default ones, each in
// its text's order, the last of each the Builders' alone, two of the default
// ones the Architect's and the Builders', and the rest the Architect's; the
// four old IDs whose words another rule holds now, the two that were a
// project's rules opening with no saasy-, and the eight that are no rule any
// more. An ID is a safety rule's, a default rule's, an old one's with the rule
// that holds its words, or no rule's at all; and the IDs saasy takes are all
// of them.
func TestSaasysOwnRulesAndTheirOldIDsAreReadFromTheBinary(t *testing.T) {
	rules, err := ReadRules()
	if err != nil {
		t.Fatal(err)
	}
	safety := []string{"saasy-within-the-boundary", "saasy-no-credentials", "saasy-no-record-writes", "saasy-draft-the-charter", "saasy-chiefs-fields", "saasy-chiefs-acts", "saasy-keep-the-tests"}
	defaults := []string{"saasy-steps", "saasy-decisions", "saasy-one-home", "saasy-current-text", "saasy-self-contained", "saasy-model-and-effort", "saasy-research-first",
		"saasy-one-handoff", "saasy-check-the-studio", "saasy-no-internal-reference", "saasy-indexes", "saasy-blueprints-hold", "saasy-lessons", "saasy-the-codes-way"}
	retired := []string{"saasy-tracks", "saasy-plan", "saasy-bugs-and-upkeep", "saasy-by-kind", "saasy-project-rules", "saasy-names", "saasy-ticket-body", "saasy-size-limits"}
	moved := map[string]string{"what-it-reverses": "saasy-decisions", "saasy-gotchas": "saasy-current-text", "saasy-contents-lists": "saasy-indexes", "the-codes-way": "saasy-the-codes-way"}
	if got := ids(rules.Safety); !slices.Equal(got, safety) {
		t.Errorf("the safety rules are %q, want %q", got, safety)
	}
	if got := rules.DefaultIDs(); !slices.Equal(got, defaults) {
		t.Errorf("the default rules are %q, want %q", got, defaults)
	}
	if !slices.Equal(rules.Retired, retired) {
		t.Errorf("the IDs that are no rule any more are %q, want %q", rules.Retired, retired)
	}
	roles := map[string][]string{
		"saasy-one-home": {RoleArchitect, RoleBuilder}, "saasy-no-internal-reference": {RoleArchitect, RoleBuilder},
		"saasy-keep-the-tests": {RoleBuilder}, "saasy-the-codes-way": {RoleBuilder},
	}
	for _, rule := range slices.Concat(rules.Safety, rules.Default) {
		want := roles[rule.ID]
		if want == nil {
			want = []string{RoleArchitect}
		}
		if !slices.Equal(rule.Roles, want) {
			t.Errorf("%s is for %q, want %q", rule.ID, rule.Roles, want)
		}
		var was []string
		for old, now := range moved {
			if now == rule.ID {
				was = append(was, old)
			}
		}
		if !slices.Equal(rule.Was, was) {
			t.Errorf("%s has the old IDs %q, want %q", rule.ID, rule.Was, was)
		}
	}
	kinds := map[string]RuleKind{"saasy-nothing": NoRule, "": NoRule}
	for _, id := range safety {
		kinds[id] = SafetyRule
	}
	for _, id := range defaults {
		kinds[id] = DefaultRule
	}
	old := []string{"what-it-reverses", "saasy-gotchas", "saasy-contents-lists", "the-codes-way"}
	for _, id := range slices.Concat(retired, old) {
		kinds[id] = OldDefaultRule
	}
	for id, want := range kinds {
		if kind, now := rules.Kind(id); kind != want || now != moved[id] {
			t.Errorf("%q is of kind %d, its words in %q; want %d and %q", id, kind, now, want, moved[id])
		}
	}
	if want := slices.Concat(safety, defaults, old, retired); !slices.Equal(rules.IDs(), want) {
		t.Errorf("the IDs saasy takes are %q, want %q", rules.IDs(), want)
	}
}

// The file that says which role is given which rule is read strictly against
// the two texts: a key it does not know, a role saasy does not have, a table
// with no ID or no role, a rule of the texts with no table, a table with no
// rule, and an ID given twice, an old one among them, are each refused, by
// name.
func TestWhichRoleIsGivenWhichRuleIsReadStrictly(t *testing.T) {
	const safety, defaults = "## Safe\n\n- **A** (`saasy-a`). Keep it.\n", "## Usual\n\n- **B** (`saasy-b`). Do it.\n- **C** (`saasy-c`). Do that.\n"
	const a, b = "[[rule]]\nid = \"saasy-a\"\nroles = [\"architect\"]\n", "[[rule]]\nid = \"saasy-b\"\nroles = [\"architect\"]\n"
	const c = "[[rule]]\nid = \"saasy-c\"\nroles = [\"architect\", \"builder\"]\nwas = [\"saasy-old\"]\n"
	rules, err := ParseRules([]byte("retired = [\"saasy-gone\"]\n"+a+c+b), []byte(safety), []byte(defaults))
	if err != nil || !slices.Equal(ids(rules.Safety), []string{"saasy-a"}) || !slices.Equal(ids(rules.Default), []string{"saasy-b", "saasy-c"}) {
		t.Fatalf("a whole file, its tables in another order than the texts: %+v, %v", rules, err)
	}
	for _, row := range []struct {
		name, roles, safety, defaults string
		says                          []string
	}{
		{"an unknown key at the top", "notes = 1\n" + a + b + c, safety, defaults, []string{"keys saasy does not know", "notes"}},
		{"an unknown key of a rule", a + b + c + "text = \"Do that.\"\n", safety, defaults, []string{"keys saasy does not know", "rule.text"}},
		{"a role saasy does not have", a + b + strings.Replace(c, "builder", "mayor", 1), safety, defaults, []string{"saasy-c", `"mayor"`, "saasy does not have", RoleBuilder, RoleArchitect, RoleInspector}},
		{"no role", a + b + strings.Replace(c, `"architect", "builder"`, "", 1), safety, defaults, []string{"rule 3", "at least one role"}},
		{"no ID", a + b + c + "[[rule]]\nroles = [\"architect\"]\n", safety, defaults, []string{"rule 4", "needs an id"}},
		{"a default rule with no table", a + b, safety, defaults, []string{DefaultRulesFile, `"saasy-c"`, "no table"}},
		{"a safety rule with no table", b + c, safety, defaults, []string{SafetyFile, `"saasy-a"`, "no table"}},
		{"a table with no rule", a + b + c, safety, strings.Split(defaults, "- **C**")[0], []string{`"saasy-c"`, "no rule"}},
		{"an ID in two tables", a + b + c + b, safety, defaults, []string{`"saasy-b"`, "twice"}},
		{"an ID in both texts", a + b + c, safety + "- **B** (`saasy-b`). Again.\n", defaults, []string{`"saasy-b"`, "twice"}},
		{"an old ID that is a rule's", a + b + strings.Replace(c, "saasy-old", "saasy-a", 1), safety, defaults, []string{`"saasy-a"`, "twice"}},
		{"an old ID given by two rules", a + b + "was = [\"saasy-old\"]\n" + c, safety, defaults, []string{`"saasy-old"`, "twice"}},
		{"an old ID that is no rule and a rule's", "retired = [\"saasy-b\"]\n" + a + b + c, safety, defaults, []string{`"saasy-b"`, "twice"}},
		{"an old ID that is no rule and has moved", "retired = [\"saasy-old\"]\n" + a + b + c, safety, defaults, []string{`"saasy-old"`, "twice"}},
		{"an old ID that is no rule, twice", "retired = [\"saasy-gone\", \"saasy-gone\"]\n" + a + b + c, safety, defaults, []string{`"saasy-gone"`, "twice"}},
		{"no TOML", "retired = [\n", safety, defaults, []string{RolesFile}},
	} {
		_, err := ParseRules([]byte(row.roles), []byte(row.safety), []byte(row.defaults))
		if err == nil {
			t.Errorf("%s is taken", row.name)
			continue
		}
		testutil.SaysEach(t, "the refusal of "+row.name, err.Error(), row.says...)
	}
}

// writtenRule is a rule as a text of rules writes it: its ID, its bold title,
// and its item whole, the points under it too, from its line, counted from 1,
// up to the line end.
type writtenRule struct {
	id, title, text string
	line, end       int
}

// writtenRules reads a text's rules as the Markdown parser gives them, and
// refuses one that is not in a rule's form or whose ID is not saasy's.
func writtenRules(t *testing.T, raw []byte) []writtenRule {
	t.Helper()
	doc := markdown.Parse(raw)
	titles := map[int]string{}
	for _, item := range doc.Whole().ListItems() {
		titles[item.Line] = item.Bold
	}
	lines := strings.SplitAfter(string(raw), "\n")
	items := doc.TaggedItems()
	rules := make([]writtenRule, 0, len(items))
	for i, item := range items {
		if !item.Exact || !strings.HasPrefix(item.Code, RulePrefix) {
			t.Errorf("line %d's rule %q is not in the rule's form with saasy's prefix", item.Line, item.Code)
		}
		end := len(lines) + 1
		if i+1 < len(items) {
			end = items[i+1].Line
		}
		rules = append(rules, writtenRule{id: item.Code, title: titles[item.Line], text: strings.Join(lines[item.Line-1:end-1], ""), line: item.Line, end: end})
	}
	return rules
}

// eachRuleSays holds each rule to its row of asks, its title and then what it
// says in its own text and not another rule's, and the rows to the rules.
func eachRuleSays(t *testing.T, rules []writtenRule, asks map[string][]string) {
	t.Helper()
	if len(rules) != len(asks) {
		t.Errorf("%d rules are written, and the test holds %d", len(rules), len(asks))
	}
	for _, rule := range rules {
		says := asks[rule.id]
		if len(says) < 2 {
			t.Errorf("the test holds nothing of %s", rule.id)
			continue
		}
		if rule.title != says[0] {
			t.Errorf("%s has the title %q, want %q", rule.id, rule.title, says[0])
		}
		testutil.SaysEach(t, rule.id, rule.text, says[1:]...)
	}
}

// rulesOpening is what a text of rules says before its rules, in plain text:
// the one paragraph between its one heading, which opens it, and its one list.
func rulesOpening(t *testing.T, raw []byte, heading string) string {
	t.Helper()
	sections := markdown.Parse(raw).Sections()
	if len(sections) != 1 || sections[0].Line != 1 || sections[0].Level != 2 || sections[0].Text != heading {
		t.Fatalf("the text does not stand under the one heading %q:\n%s", heading, raw)
	}
	blocks := sections[0].Blocks()
	if len(blocks) != 2 || blocks[0].Kind != markdown.BlockParagraph || blocks[1].Kind != markdown.BlockList {
		t.Fatalf("under %q is not one paragraph and one list:\n%s", heading, raw)
	}
	return blocks[0].Text
}

// The file that says which role is given which rule holds no rule's text:
// neither a rule's title nor its first sentence is in it.
func TestTheRolesFileHoldsNoRulesText(t *testing.T) {
	roles, _, err := Read(Set{}, RolesFile)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, name := range []string{SafetyFile, DefaultRulesFile} {
		raw, _, err := Read(Set{}, name)
		if err != nil {
			t.Fatal(err)
		}
		for _, rule := range writtenRules(t, raw) {
			n++
			_, words, _ := strings.Cut(rule.text, "`). ")
			first, _, ended := strings.Cut(strings.ReplaceAll(words, "\n", " "), ". ")
			if rule.title == "" || first == "" || !ended {
				t.Fatalf("%s gives no title and first sentence: %q", rule.id, rule.text)
			}
			if strings.Contains(string(roles), "**"+rule.title) || strings.Contains(string(roles), first) {
				t.Errorf("%s holds the text of %s", RolesFile, rule.id)
			}
		}
	}
	if n != 21 {
		t.Errorf("%d rules were read, and the two texts hold 21", n)
	}
}

// The default rules are rendered from the studio's layout alone, under one
// heading and an opening that names the key that turns one off and says what
// to do where a rule named is not there. A role is given its own, and the
// Builders' last one leaves the Architect's text at the bytes before it. A rule
// left out takes its own text with it, the points under it too, and leaves
// every other byte as it was, so that the opening stays while any rule is
// written; with every rule left out nothing is written, the heading and the
// opening neither.
func TestTheDefaultRulesAreRenderedFromTheLayoutAndLeaveOutWhatTheyAreToldTo(t *testing.T) {
	whole, err := DefaultRules(RoleArchitect, sampleLayout(), nil)
	if err != nil {
		t.Fatal(err)
	}
	opening := rulesOpening(t, whole, "Default rules")
	testutil.SaysEach(t, "the default rules' opening", opening,
		"saasy's default rules", "the same in every project",
		"The charter turns one off by its ID", "[rules] off",
		"names a default rule that it does not hold", "the project has turned that rule off", "pass over what rests on it",
		"report a broken rule", "name it by its ID")
	if !strings.HasSuffix(string(whole), "\n") {
		t.Errorf("the default rules do not end their last line:\n%s", whole)
	}
	raw, _, err := Read(Set{}, DefaultRulesFile)
	if err != nil {
		t.Fatal(err)
	}
	full := sample()
	full.Layout = sampleLayout()
	full.Home, full.Charter, full.Records, full.DaemonRecords = "/home/x", "/r/charter", "/r/architect/records", "/r/records"
	text, err := RenderText(DefaultRulesFile, raw, full)
	if err != nil {
		t.Fatal(err)
	}
	if before, _, last := strings.Cut(string(text), "- **The code's way** (`saasy-the-codes-way`)"); !last || before != string(whole) {
		t.Errorf("the default rules read more than the layout, or the Architect's are not the text up to the Builders' last one:\n%s", whole)
	}
	other := sampleLayout()
	other.Decisions = "blueprints/choices"
	if got, err := DefaultRules(RoleArchitect, other, nil); err != nil || !strings.Contains(string(got), "`studio/blueprints/choices/`") {
		t.Errorf("a name changed in the layout is not changed in the rules: %v", err)
	}
	rules, err := ReadRules()
	if err != nil {
		t.Fatal(err)
	}
	all := idsFor(rules.Default, RoleArchitect, nil)
	written := writtenRules(t, whole)
	if len(written) != len(all) {
		t.Fatalf("%d default rules are written, want %d", len(written), len(all))
	}
	lines := strings.SplitAfter(string(whole), "\n")
	for i, id := range all {
		want := strings.Join(lines[:written[i].line-1], "") + strings.Join(lines[written[i].end-1:], "")
		got, err := DefaultRules(RoleArchitect, sampleLayout(), []string{id})
		if err != nil || string(got) != want || slices.ContainsFunc(writtenRules(t, got), func(r writtenRule) bool { return r.id == id }) {
			t.Errorf("without %s: %v\n%s", id, err, got)
		}
	}
	if got, err := DefaultRules(RoleArchitect, sampleLayout(), []string{"saasy-within-the-boundary", "saasy-gotchas", "saasy-the-codes-way", "nothing"}); err != nil || string(got) != string(whole) {
		t.Errorf("IDs of no default rule of the Architect's leave something out: %v", err)
	}
	if got, err := DefaultRules(RoleArchitect, sampleLayout(), all); err != nil || got != nil {
		t.Errorf("with every rule left out: %q, %v", got, err)
	}
	if got, err := DefaultRules(RoleArchitect, sampleLayout(), all[1:]); err != nil || len(writtenRules(t, got)) != 1 || rulesOpening(t, got, "Default rules") != opening {
		t.Errorf("with one rule left: %q, %v", got, err)
	}
}

// A Builder is given three default rules, under the heading and the opening
// the Architect's stand under: the one home, no internal reference, and the
// code's way, in that order, the first two in the Architect's own bytes. One
// turned off is left out; with the three left out nothing is written.
func TestABuildersDefaultRulesAreItsOwnThreeInTheirOrder(t *testing.T) {
	want := []string{"saasy-one-home", "saasy-no-internal-reference", "saasy-the-codes-way"}
	text, err := DefaultRules(RoleBuilder, sampleLayout(), nil)
	if err != nil {
		t.Fatal(err)
	}
	architects, err := DefaultRules(RoleArchitect, sampleLayout(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if rulesOpening(t, text, "Default rules") != rulesOpening(t, architects, "Default rules") {
		t.Errorf("a Builder's default rules open in other words than the Architect's:\n%s", text)
	}
	var given []string
	for _, rule := range writtenRules(t, text) {
		given = append(given, rule.id)
		if shared := rule.id != "saasy-the-codes-way"; strings.Contains(string(architects), rule.text) != shared {
			t.Errorf("%s in the Architect's text: %v, want %v", rule.id, !shared, shared)
		}
	}
	if !slices.Equal(given, want) {
		t.Errorf("a Builder is given %q, want %q", given, want)
	}
	if got, err := DefaultRules(RoleBuilder, sampleLayout(), []string{"saasy-the-codes-way", "saasy-steps"}); err != nil || strings.Contains(string(got), "saasy-the-codes-way") || len(writtenRules(t, got)) != 2 {
		t.Errorf("with the code's way turned off: %v\n%s", err, got)
	}
	if got, err := DefaultRules(RoleBuilder, sampleLayout(), want); err != nil || got != nil {
		t.Errorf("with a Builder's three left out: %q, %v", got, err)
	}
}

// Each rule that a rule of a Builder's text names by its ID is one a Builder
// is given, so that no run is sent to a rule it does not have.
func TestEachRuleABuildersRulesNameIsOneBuildersAreGiven(t *testing.T) {
	rules, err := ReadRules()
	if err != nil {
		t.Fatal(err)
	}
	given := append(idsFor(rules.Safety, RoleBuilder, nil), idsFor(rules.Default, RoleBuilder, nil)...)
	safety, err := Safety(RoleBuilder, Data{})
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := DefaultRules(RoleBuilder, sampleLayout(), nil)
	if err != nil {
		t.Fatal(err)
	}
	named := 0
	for _, rule := range slices.Concat(writtenRules(t, safety), writtenRules(t, defaults)) {
		for _, word := range strings.Split(rule.text, "`") {
			if !strings.HasPrefix(word, RulePrefix) || word == rule.id {
				continue
			}
			named++
			if !slices.Contains(given, word) {
				t.Errorf("%s names %s, which no Builder is given", rule.id, word)
			}
		}
	}
	if named == 0 {
		t.Error("no rule names another, and one home names no internal reference")
	}
}

// Each default rule opens with its title and says, in its own text and not
// another rule's, what it asks: a rule that kept its ID and lost an order
// would still be counted.
func TestEachDefaultRuleSaysWhatItAsks(t *testing.T) {
	var whole []writtenRule
	for _, role := range []string{RoleArchitect, RoleBuilder} {
		text, err := DefaultRules(role, sampleLayout(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, rule := range writtenRules(t, text) {
			if !slices.ContainsFunc(whole, func(r writtenRule) bool { return r.id == rule.id }) {
				whole = append(whole, rule)
			}
		}
	}
	eachRuleSays(t, whole, map[string][]string{
		"saasy-steps":            {"Steps", "tell the Chief what each step covers", "stop for the Chief's review", "only on the Chief's go-ahead"},
		"saasy-decisions":        {"Decisions", "Write it when its track opens", "search the decisions for its subject", "what was rejected", "change only its status and its status line"},
		"saasy-one-home":         {"One home", "Write each fact in one place", "point to it by its ID or name", "goes in its decision", "goes in its living spec", "Open questions", "Cut a repeat only when"},
		"saasy-current-text":     {"Current text", "Go by the current files", "only as far as its status line says", "name both to the Chief", "a gotcha is no longer true, rewrite or delete it", "Read a skill's installed file"},
		"saasy-self-contained":   {"Self-contained", "Write in the studio what the studio needs", "Point to a record by its ID", "Quote the evidence", "never cite a file in `scratch/`", "A handoff alone may name a commit", "a pull request's number, or such a file", "the next one replaces it", "Copy no output"},
		"saasy-model-and-effort": {"Model and effort", "for each subagent you send, and pass both explicitly", "Tell the Chief both", "as low as the job allows"},
		"saasy-research-first":   {"Research first", "before you decide on it", "Check at its source", "a date to recheck it by", "against its current docs"},
		"saasy-one-handoff": {"Handoffs", "one handoff for the project, `studio/handoff.md`", "one for each track, `handoff.md` in its folder", "next session starts from the project's",
			"tracks being worked on now", "each with the path of its handoff", "say that there are none", "other track where something waits on the Chief", "where that is written",
			"only what no track owns", "side work that has no ticket", "a talk that has no track yet", "where its notes are", "goes in the track's handoff", "never repeated in the project's",
			"each handoff says where the work stands", "what comes next", "what waits on the Chief", "what to read first", "Write each one whole each time", "in place of the last one",
			"When you write a track's", "check that the project's still names the right tracks"},
		"saasy-check-the-studio":      {"The studio check", "At each session's start", "Tell the Chief what is pending", "Never sync the studio"},
		"saasy-no-internal-reference": {"No internal reference", "messages and help text", "Cite none of the project's decisions, specs, tickets, or steps", "In a code comment, give the reason in its own words", "are not covered"},
		"saasy-indexes":               {"Indexes", "give each entry one line", "Put no rules and no content in it", "with a table of contents"},
		"saasy-blueprints-hold": {"What the blueprints hold", "only what reading the code cannot tell", "what a person or another program relies on", "what must stay true and why", "the project's words, and facts from outside.",
			"only in the file where saasy reads it", "in a session's memory alone"},
		"saasy-lessons": {"Lessons", "into the file that the work loads", "a rule, a line of the instructions, or a step of a skill", "turn it into a check", "with how it was verified", "by a ticket", "Split a fact that does both"},
		"saasy-the-codes-way": {"The code's way", "follow the code", "unless your ticket asks for the change", "Name the disagreement in your summary", "a living spec's statement that your work relies on", "ask with `spec-question`", "never build around it",
			"that your ticket's Spec change adds or changes", "as the change has it", "never a question", "Update every comment, doc, message, and help text", "that your change makes untrue",
			"keeps out of scope", "that you may not change", "name it in your summary"},
	})
}

// A rule is given to the roles its table names and to no other.
func TestARuleGoesToTheRolesItsTableNames(t *testing.T) {
	rules := []Rule{{ID: "saasy-a", Roles: []string{RoleArchitect}}, {ID: "saasy-b", Roles: []string{RoleBuilder}}, {ID: "saasy-c", Roles: []string{RoleInspector, RoleArchitect}}}
	for role, want := range map[string][]string{RoleArchitect: {"saasy-a", "saasy-c"}, RoleBuilder: {"saasy-b"}, RoleInspector: {"saasy-c"}} {
		if got := idsFor(rules, role, nil); !slices.Equal(got, want) {
			t.Errorf("the %s is given %q, want %q", role, got, want)
		}
	}
	if got := idsFor(rules, RoleArchitect, []string{"saasy-a"}); !slices.Equal(got, []string{"saasy-c"}) {
		t.Errorf("the rule left out is given: %q", got)
	}
}

// The ticket skill sends a Builder's run to the bridge, with no model or effort
// to set, and any other session to the commands that check and file; it carries
// the two orders for whoever writes a ticket, on its model and effort and on
// what its texts cite, and says that a project's own templates are its
// charter's; both built-in skills say whose project they are for in plain
// words.
func TestTheTicketSkillSaysWhatATicketAsksForAndWhereItsTemplatesAre(t *testing.T) {
	raw, _, err := Read(Set{}, "skills/shared/"+TicketSkill+"/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	testutil.SaysEach(t, "the ticket skill", string(raw),
		"In a Builder's run, file through the bridge", "set no model and no effort", "In any other session, check first", "`saasy spec check <spec>`", "`saasy ticket create`", "with `--to`",
		"set a ticket's own model or effort only where", "its work differs from its repository's usual", "the project's criteria say so", "give the reason in the body",
		"Ask for no message, help text, or code comment", "cites a decision, a spec, a ticket, or a step",
		"a project's own ticket and spec templates", "in its charter's `templates/`")
	for _, gone := range []string{"plan has no built-in template", "studio's `templates/`"} {
		if strings.Contains(string(raw), gone) {
			t.Errorf("the ticket skill still says %q:\n%s", gone, raw)
		}
	}
	for _, name := range []string{TicketSkill, "saasy-risk-levels"} {
		raw, _, err := Read(Set{}, "skills/shared/"+name+"/SKILL.md")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "a project that saasy manages") || strings.Contains(string(raw), "saasyville-managed") {
			t.Errorf("%s does not say whose project it is for:\n%s", name, raw)
		}
	}
}

// Every example row of the ticket template that names a file of the studio
// names it in a folder the studio's layout holds, and the decision's row takes
// it whole, since a run takes no other words there than whole or a heading of
// the file.
func TestTheTicketTemplatesExampleRowsNameTheStudiosFolders(t *testing.T) {
	raw, _, err := Read(Set{}, TicketFile)
	if err != nil {
		t.Fatal(err)
	}
	folders := []string{config.StudioDecisionsDir, config.StudioDomainDir, path.Join(config.StudioBlueprintsDir, config.StudioSpecsDir)}
	tables := markdown.Parse(raw).Whole().Tables()
	if len(tables) != 1 || !slices.Equal(tables[0].Header, []string{"Source", "File", "Section", "Why"}) {
		t.Fatalf("the template's one table is not its inputs: %+v", tables)
	}
	var sources []string
	for _, row := range tables[0].Rows {
		source, file, section := row.Cells[0], row.Cells[1], row.Cells[2]
		if source == "repo" {
			continue
		}
		sources = append(sources, source)
		if dir := path.Dir(path.Join(config.StudioBlueprintsDir, file)); !slices.Contains(folders, dir) {
			t.Errorf("the example row names %s, and the studio's layout holds no %s", file, dir)
		}
		if source == "blueprints" && section != "whole" {
			t.Errorf("the decision's row gives the section %q, want whole", section)
		}
	}
	if !slices.Equal(sources, []string{"blueprints", "spec"}) {
		t.Fatalf("the template shows rows of %q, want one of the studio's blueprints and one of a spec:\n%s", sources, raw)
	}
}

// The budgets' header names what counts lines alone, and no check of the
// Architect's instructions, which no budget bounds.
func TestTheBudgetsHeaderNamesNoCheckOfTheInstructions(t *testing.T) {
	raw, _, err := Read(Set{}, BudgetsFile)
	if err != nil {
		t.Fatal(err)
	}
	header := strings.Join(strings.Fields(strings.ReplaceAll(strings.Split(string(raw), "[[tier]]")[0], "#", " ")), " ")
	testutil.SaysEach(t, "the budgets' header", header, "size hook", "preflight", "count lines alone")
	if strings.Contains(header, "Architect") || strings.Contains(header, "charter") {
		t.Errorf("the budgets' header names the Architect's instructions or the charter:\n%s", header)
	}
}
