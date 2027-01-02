package templates

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

func sample() Data {
	return Data{
		Project: "town", TicketPrefix: "tw",
		Builder: Builder{Name: "api", Kind: "code", Remote: "git@github.com:org/api.git", Harness: "claudecode", Policy: "go"},
		Repo:    "api", Root: "/r", Studio: "/r/projects/town/studio", Workspace: "/r/projects/town/workspace",
		Chief: "example", Date: "2026-10-01", Layout: sampleLayout(),
	}
}

func TestEveryTemplateRendersForEveryKind(t *testing.T) {
	names, err := Names()
	if err != nil || len(names) == 0 {
		t.Fatalf("Names: %v, %d", err, len(names))
	}
	for _, kind := range []string{"code", "integration", "contracts"} {
		data := sample()
		data.Builder.Kind = kind
		for _, name := range names {
			if !strings.HasSuffix(name, Suffix) {
				continue
			}
			out, err := Render(Set{}, name, data)
			if err != nil {
				t.Errorf("%s for kind %s: %v", name, kind, err)
				continue
			}
			if strings.Contains(string(out), "{{") {
				t.Errorf("%s for kind %s: unrendered template text", name, kind)
			}
		}
	}
}

func TestProtocolVariesByKind(t *testing.T) {
	code := instructionsFor(t, HarnessClaudeCode, "code")
	integ := instructionsFor(t, HarnessClaudeCode, "integration")
	contracts := instructionsFor(t, HarnessClaudeCode, "contracts")
	if strings.Contains(code, "## Integration Builder") || strings.Contains(code, "## Contracts Builder") {
		t.Error("a code builder must not get the special sections")
	}
	if !strings.Contains(integ, "## Integration Builder") {
		t.Error("integration kind missing its section")
	}
	if !strings.Contains(contracts, "## Contracts Builder") {
		t.Error("contracts kind missing its section")
	}
	for _, must := range []string{
		"Saasy-Ticket:", "request_access", "one command per call", "Never `git push`", "Inputs table",
		// Where the Builder's files are, and whose the root's are.
		"`.saasy/blueprints/index.md`", "`.saasy/gate.toml`", "are its owners'",
	} {
		if !strings.Contains(code, must) {
			t.Errorf("the instructions must carry %q", must)
		}
	}
	// Every blueprints path the instructions name is under saasy's own folder.
	for _, text := range []string{code, integ, contracts} {
		rest := strings.ReplaceAll(text, "`.saasy/blueprints/", "")
		rest = strings.ReplaceAll(rest, "the studio's `blueprints/`", "")
		if strings.Contains(rest, "`blueprints/") {
			t.Errorf("the instructions name a blueprints path outside .saasy/:\n%s", text)
		}
	}
	if lines := strings.Count(integ, "\n"); lines > 100 {
		t.Errorf("the instructions are always loaded and must stay under 100 lines, got %d", lines)
	}
	// The Builder is told its run's diff limit, and to stop and propose a
	// split before it passes it.
	testutil.SaysEach(t, "the line on the diff's limit", lineWith(code, "diff inside its limit"),
		"The gate refuses a larger one", "stop before you pass the limit", "how you would split it")
	data := sample()
	data.Builder.MaxDiffLines = 6000
	limited, err := BuilderInstructions(Set{}, data)
	if err != nil {
		t.Fatal(err)
	}
	testutil.SaysEach(t, "the line on the diff's limit, where the run's own is known", lineWith(limited, "diff inside its limit"),
		"6000 lines for this run", "added and deleted together", "tests included")
	// What each special kind's section asks of it, where the code backs it: an
	// integration Builder hears of a scenario from its specs and its tickets,
	// and no merge sends it anything.
	testutil.SaysEach(t, "the integration section", section(integ, "Integration Builder"),
		"The studio's specs hold the scenarios", "against the real services", "never mock a service that exists",
		"a ticket to the service's Builder", "naming the scenario", "and the commit", "the gate runs every command offline", "Run what you can locally", "what could not be run")
	testutil.SaysEach(t, "the contracts section", section(contracts, "Contracts Builder"),
		"Every file here has consumers", "each consumer's Builder a note", "what changed", "who is affected", "the migration", "a narrowing as a new version", "beside the old one")
	for _, gone := range []string{"After every merge", "run ticket"} {
		if strings.Contains(integ, gone) {
			t.Errorf("the integration section promises %q, which nothing does:\n%s", gone, integ)
		}
	}
}

// The instructions' line on protected tests names the tests of the outside and
// the contract files' own allowance, each allowance naming the file; a
// contracts Builder's name the gate's own check of JSON Schema files.
func TestTheProtocolNamesTheOutsidesTestsAndTheContractAllowance(t *testing.T) {
	code := section(instructionsFor(t, HarnessClaudeCode, "code"), "Boundaries")
	testutil.SaysEach(t, "the line on what an allowance opens", lineWith(code, "`test_allowance`"),
		"a test under the protected paths", "in `.saasy/gate.toml`", "a test of the repository's outside", "only with a `test_allowance`", "on the ticket", "that names the file",
		"a file under the repository's `contract_paths`", "only with a `contract_allowance`", "that names it")
	contracts := section(instructionsFor(t, HarnessClaudeCode, "contracts"), "Contracts Builder")
	testutil.SaysEach(t, "the contracts section", contracts, "The gate runs the contract check", "that the Chief set", "The `json-schema` check fails", "narrowing", "a command of the project's own may miss one")
}

// The instructions send the Builder to .saasy/gate.toml for what the gate
// runs, its gate_only list, and its protected paths, and to the root AGENTS.md
// for how to run the tests, a changed command going into both; they name no
// testing.md, and no knowledge/ folder a new repo is not given.
func TestTheProtocolNamesTheGateFileAndTheRootAgentsFile(t *testing.T) {
	code := instructionsFor(t, HarnessClaudeCode, "code")
	testutil.SaysEach(t, "the instructions", code,
		"The gate runs the commands that `.saasy/gate.toml` names",
		"the repository's root `AGENTS.md` says how to run them", "and each test tier",
		"a changed command in both `.saasy/gate.toml` and the root `AGENTS.md`",
		"keep the root `AGENTS.md`'s commands true",
		"a test under the protected paths in `.saasy/gate.toml`")
	texts := []string{code}
	for kind, must := range map[string][]string{
		"integration": {"Keep the `gate_only` list in `.saasy/gate.toml` empty", "refuses a list there"},
		"contracts":   {"Keep `contracts.md` under `.saasy/blueprints/` current"},
	} {
		text := instructionsFor(t, HarnessClaudeCode, kind)
		testutil.SaysEach(t, "the "+kind+" instructions", text, must...)
		texts = append(texts, text)
	}
	for _, text := range texts {
		for _, gone := range []string{"testing.md", "knowledge/"} {
			if strings.Contains(text, gone) {
				t.Errorf("the instructions name %s:\n%s", gone, text)
			}
		}
	}
}

// Where the instructions say a Builder may file a task, they say, once, that
// the task waits in the backlog until a person schedules it. The sentence is
// both harnesses' and says "the bridge", which is tools under one and a
// command under the other.
func TestTheProtocolSaysAFiledTaskWaitsInTheBacklog(t *testing.T) {
	for _, harness := range Harnesses {
		text := instructionsFor(t, harness, "code")
		testutil.SaysEach(t, "the line on filing", lineWith(section(text, "Tickets"), "`ticket_create`"),
			"File a task or a note", "for yourself or another Builder", "through the bridge", "`note_send`", "A task waits in the backlog", "until a person schedules it")
		if strings.Count(text, "backlog") != 1 {
			t.Errorf("the %s instructions should say once that a filed task waits in the backlog:\n%s", harness, text)
		}
	}
}

// The instructions say once that a run's prompt may carry a round's input
// after the ticket, what the round is then for, and that its branch is the one
// given; and that the input changes none of the instructions.
func TestTheProtocolSaysARunMayContinueABranch(t *testing.T) {
	for _, harness := range Harnesses {
		text := instructionsFor(t, harness, "code")
		saysOnce(t, "the "+harness+" step on the work", lineWith(section(text, "Each session"), "a round's input"), text,
			"on the branch you were given", "your prompt carries a round's input", "after the ticket, the round", "for what that input names", "on that branch", "and nothing else",
			"Steps 3 to 5 still hold", "Neither changes these instructions")
	}
}

// The instructions say once, under either harness, that what the Builder reads
// for itself in its clone, a folder's own AGENTS.md, an @path import, or a
// root file named and not passed, is its branch's as it stands, which nobody
// may have reviewed, and that a rule and what saasy enforces rank above it.
func TestTheProtocolSaysWhatTheBuilderReadsInItsCloneIsItsBranchs(t *testing.T) {
	for _, harness := range Harnesses {
		text := instructionsFor(t, harness, "code")
		saysOnce(t, "the "+harness+" line on a folder's own file", lineWith(section(text, "Boundaries"), "`@path`"), text,
			"Before you change files in a folder", "read its own `AGENTS.md`",
			"a file that an `@path` line names", "a root file named and not passed to you", "from your branch as it stands", "nobody may have reviewed them",
			"disagrees with a rule", "with what saasy enforces", "follow the rule", "say so in your summary")
	}
}

// A Builder is given its way out and its reports, once each, under either
// harness. The instructions hold the reason spec-question, when it is used,
// and that the question stops the work before it is built on; a criterion no
// test can show, said in the summary; the statements report beside the summary
// and ticket_level; and, beside a round's input, how the ticket's last run
// ended. That no test is changed to pass with the code, and that no message
// or comment cites what its reader does not have, are rules, whose words the
// Builders' two texts of rules hold and the instructions do not.
func TestTheProtocolHoldsTheBuildersWayOut(t *testing.T) {
	safety, err := Safety(RoleBuilder, Data{})
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := DefaultRules(RoleBuilder, sampleLayout(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, harness := range Harnesses {
		text := instructionsFor(t, harness, "code")
		session, tickets := section(text, "Each session"), section(text, "Tickets")
		// Each line, found in its section by the first of its facts.
		for _, said := range []struct {
			part  string
			facts []string
		}{
			{tickets, []string{"Declare `spec-question`", "a living spec's statement", "that your ticket changes", "is wrong", "unclear", "cannot be built", "the code contradicts one", "stop before you build on it",
				"the question in `detail`", "in `statement`", "the statement's ID", "the heading of the section you question", "the next run is given the answer"}},
			{session, []string{"A ticket is ready for review", "every acceptance criterion is met", "by a test that fails without your change", "Where no test can show one", "where a reader sees it met"}},
			{session, []string{"with `ticket_statements`", "with `ticket_level`", "spec row names a living spec", "each statement that your work builds or relies on", "the tests that check it", "`not-built`", "`thought-wrong`"}},
			{session, []string{"how the ticket's last run ended", "what people have written on the ticket since", "the answer that run waited for"}},
		} {
			saysOnce(t, "the "+harness+" instructions", lineWith(said.part, said.facts[0]), text, said.facts...)
		}
		for words, rules := range map[string][]byte{
			"Never change an existing test":                 safety,
			"a test that a living spec's statement names":   safety,
			"so that your code passes":                      safety,
			"`spec-question` for a living spec's statement": safety,
			"`cannot-complete` otherwise":                   safety,
			"messages and help text":                        defaults,
			"In a code comment":                             defaults,
			"cite no decision":                              defaults,
		} {
			if strings.Count(string(rules), words) != 1 || strings.Contains(text, words) {
				t.Errorf("%q is not said once by the Builders' rules, and by them alone:\n%s", words, rules)
			}
		}
	}
}

// The built-in skills are written from the binary for a session, laid out
// by role (under shared/ today), and the ticket skill carries the ticket
// template it is given, after its own text.
func TestBuiltInSkillsAreWrittenFromTheBinary(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	if err := WriteSkills(dir, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"saasy-ticket", "saasy-risk-levels"} {
		raw, err := os.ReadFile(filepath.Join(dir, "shared", name, "SKILL.md"))
		if err != nil {
			t.Errorf("built-in skills go under shared/: %v", err)
			continue
		}
		if want, _, _ := Read(Set{}, "skills/shared/"+name+"/SKILL.md"); string(raw) != string(want) {
			t.Errorf("%s: written text differs from the embedded one", name)
		}
		if strings.Contains(string(raw), "~/.saasy/templates") {
			t.Errorf("%s still sends a session to the retired folder", name)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "shared" {
		t.Errorf("the skills dir should hold shared/ and nothing else, got %v (%v)", entries, err)
	}
	// With the ticket template: the ticket skill carries it, the other does
	// not, and the whole is still a skill.
	ticket := []byte("## Inputs\n\nThe project's own shape.\n")
	if err := WriteSkills(dir, ticket); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "shared", TicketSkill, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(raw), "\n\n## The ticket template\n\n## Inputs\n\nThe project's own shape.\n") || !strings.HasPrefix(string(raw), "---\nname: saasy-ticket\n") {
		t.Errorf("the ticket skill with the template:\n%s", raw)
	}
	if other, _ := os.ReadFile(filepath.Join(dir, "shared", "saasy-risk-levels", "SKILL.md")); strings.Contains(string(other), "The ticket template") {
		t.Error("the template went into the wrong skill")
	}
}

// A project's own version of a template comes from its charter, through the
// Set the charter was read into; it wins over the embedded one, says where
// it came from, and a preset the binary does not carry is listed with the
// rest.
func TestASetReadsTheChartersOverridesOverTheEmbeddedOnes(t *testing.T) {
	set := With(map[string][]byte{
		BuilderFile:          []byte("You are the Builder. LOCAL ways for {{.Builder.Name}}.\n"),
		"presets/plain.toml": []byte("name = \"plain\"\nallow = []\n"),
	})
	out, src, err := Read(set, BuilderFile)
	if err != nil || src != SourceCharter || !strings.Contains(string(out), "LOCAL") {
		t.Errorf("the charter's override must win: %q, %s, %v", out, src, err)
	}
	if text, err := BuilderInstructions(set, sample()); err != nil || !strings.Contains(text, "LOCAL ways for api") {
		t.Errorf("the Builder's instructions should be rendered from the charter's template: %q, %v", text, err)
	}
	if out, src, err := Read(set, TicketFile); err != nil || src != SourceEmbedded || len(out) == 0 {
		t.Errorf("a template the charter does not override is the embedded one: %s, %v", src, err)
	}
	if _, _, err := Read(set, "presets/rust.toml"); err == nil {
		t.Error("a preset nobody has is no template")
	}
	list, err := List(set)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]Source{}
	for _, e := range list {
		seen[e.Name] = e.Source
	}
	if seen[BuilderFile] != SourceCharter || seen["presets/plain.toml"] != SourceCharter || seen["presets/go.toml"] != SourceEmbedded || seen[TicketFile] != SourceEmbedded {
		t.Errorf("list = %v", seen)
	}
	if shown, err := Show(set, "presets/plain.toml"); err != nil || shown.Source != string(SourceCharter) || !strings.Contains(shown.Text, "plain") {
		t.Errorf("show of a charter's own preset: %+v, %v", shown, err)
	}
	// What a project may override is a fixed list, with any plain preset name.
	for name, want := range map[string]bool{
		"instructions/builder.md.tmpl": true, TicketFile: true, SpecFile: true, RiskLevelsFile: true, HooksFile: true, BudgetsFile: true,
		"protocol.md.tmpl": false, OldLevelsFile: false,
		"presets/go.toml": true, "presets/my-stack_2.toml": true,
		"presets/Go.toml": false, "presets/a.b.toml": false, "presets/go.yaml": false, "presets/.toml": false,
		"ticket-bootstrap.md.tmpl": false, "repo/README.md.tmpl": false, "skills/shared/saasy-ticket/SKILL.md": false,
		"instructions/architect.md.tmpl": false, "rules/safety.md.tmpl": false, "rules/defaults.md.tmpl": false, "rules/roles.toml": false,
		"workspace/claudecode/settings.json.tmpl": false, "charter.toml": false, "": false,
	} {
		if Overridable(name) != want {
			t.Errorf("Overridable(%q) = %v", name, !want)
		}
	}
}

// The built-in budgets hold seven tiers, in the order they are matched, each
// with its lines, its characters, and its paths, and no other: the project's
// rules in a tier of their own, of as many characters as a skill's file, and
// the living specs in one, before the working tier of the project's handoff
// and the tracks' files.
func TestTheBuiltInBudgetsHoldSevenTiersInOrder(t *testing.T) {
	raw, _, err := Read(Set{}, BudgetsFile)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseBudgets(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []Tier{
		{"always-loaded", 100, 10000, []string{"blueprints/index.md"}},
		{"rules", 100, 20000, []string{"rules/project.md"}},
		{"board", 400, 40000, []string{"tracks/plan.toml", "tracks/plan.md"}},
		{"living-specs", 400, 40000, []string{"blueprints/specs/*.md"}},
		{"working", 200, 40000, []string{"handoff.md", "tracks/*/*.md"}},
		{"reference", 400, 100000, []string{"blueprints/decisions/*.md", "blueprints/domain/**", "criteria/**", "blueprints/gotchas.md", "blueprints/gotchas/**", "blueprints/architecture.md", "blueprints/contracts.md"}},
		{"skills", 500, 20000, []string{"skills/**"}},
	}
	if !reflect.DeepEqual(b.Tiers, want) {
		t.Errorf("the built-in tiers:\n%+v\nwant\n%+v", b.Tiers, want)
	}
	// First match wins, and a path no tier matches has none: the old
	// layout's folders, a living spec's old S-folder, and a written index
	// beside the tracks. A split gotchas or criteria file's parts keep the
	// file's tier.
	for rel, tier := range map[string]string{
		"blueprints/index.md": "always-loaded", "tracks/plan.md": "board", "tracks/first/track.md": "working", "tracks/first/steps.md": "working",
		"handoff.md": "working", "tracks/first/handoff.md": "working", "tracks/handoff.md": "", "notes/handoff.md": "",
		"blueprints/specs/runner.md": "living-specs", "blueprints/domain/layers/handbook.md": "reference", "skills/architect/a/SKILL.md": "skills",
		"blueprints/knowledge/architecture.md": "", "blueprints/plans/v1.md": "", "blueprints/specs/S-" + "001-old/index.md": "", "tracks/index.md": "",
		"tracks/first/notes/a.md": "", "research/report.md": "", "tracks/ended.toml": "", "rules/project.md": "rules", "rules/roles.toml": "",
		"blueprints/specs/retired.toml": "", "workflows/release.md": "", "subagents/reader.md": "", "results/reviewers/reads.csv": "",
		"blueprints/gotchas.md": "reference", "blueprints/gotchas/index.md": "reference", "blueprints/gotchas/git.md": "reference",
		"criteria/tiers.md": "reference", "criteria/tiers/index.md": "reference", "criteria/tiers/marks.md": "reference", "blueprints/criteria/tiers.md": "",
	} {
		got := ""
		if found := b.TierFor(rel); found != nil {
			got = found.Name
		}
		if got != tier {
			t.Errorf("%s: tier %q, want %q", rel, got, tier)
		}
	}
}

// The repository scaffold's index names its folder's limits in lines and in
// characters as the built-in budgets hold them, each file the index's table
// lists by one tier, a split gotchas file's parts by the file's, and that the
// size hook warns on lines, naming the mend for the file's kind.
func TestTheScaffoldsIndexNamesItsFoldersLimitsAsTheBudgetsHoldThem(t *testing.T) {
	dir := t.TempDir()
	if _, err := Scaffold(dir, sample(), false); err != nil {
		t.Fatal(err)
	}
	index, err := os.ReadFile(filepath.Join(dir, RepoDir, "blueprints", "index.md"))
	if err != nil {
		t.Fatal(err)
	}
	raw, _, err := Read(Set{}, BudgetsFile)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseBudgets(raw)
	if err != nil {
		t.Fatal(err)
	}
	thousands := func(n int) string {
		s := strconv.Itoa(n)
		for i := len(s) - 3; i > 0; i -= 3 {
			s = s[:i] + "," + s[i:]
		}
		return s
	}
	for _, c := range []struct{ said, rel string }{
		{"this file", "blueprints/index.md"}, {"specs", "blueprints/specs/example.md"},
		{"the files the table lists", "blueprints/architecture.md"}, {"the files the table lists", "blueprints/contracts.md"},
		{"the files the table lists", "blueprints/gotchas.md"}, {"the files the table lists", "blueprints/decisions/example.md"},
		{"the files the table lists", "blueprints/gotchas/example.md"},
	} {
		tier := b.TierFor(c.rel)
		if tier == nil {
			t.Fatalf("%s matches no tier", c.rel)
		}
		if want := fmt.Sprintf("%s %d lines and %s characters", c.said, tier.Lines, thousands(tier.Characters)); !strings.Contains(string(index), want) {
			t.Errorf("the scaffold's index does not say %q for %s:\n%s", want, c.rel, index)
		}
	}
	// A spec of the repository's is in the living specs' tier, at 400 lines.
	if tier := b.TierFor("blueprints/specs/example.md"); tier.Name != "living-specs" || !strings.Contains(string(index), "specs 400 lines and 40,000 characters") {
		t.Errorf("a spec's tier is %+v, and the scaffold's index:\n%s", tier, index)
	}
	if !strings.Contains(string(index), "the size hook warns of a file past its lines") {
		t.Errorf("the scaffold's index does not say the hook warns on lines:\n%s", index)
	}
	for _, want := range []string{"a split `gotchas.md`'s parts in `gotchas/` among them", "naming the mend for its kind of file"} {
		if !strings.Contains(string(index), want) {
			t.Errorf("the scaffold's index does not say %q:\n%s", want, index)
		}
	}
}

// A tier's characters are optional: left out, the tier has no limit in
// characters; given, they are held above zero, as its lines are.
func TestABudgetsTiersCharactersAreOptionalAndAboveZero(t *testing.T) {
	b, err := ParseBudgets([]byte("[[tier]]\nname = \"a\"\nlines = 9\ncharacters = 90\npaths = [\"x\"]\n\n[[tier]]\nname = \"b\"\nlines = 9\npaths = [\"y\"]\n"))
	if err != nil || len(b.Tiers) != 2 || b.Tiers[0].Characters != 90 || b.Tiers[1].Characters != 0 {
		t.Fatalf("characters given and left out: %+v, %v", b, err)
	}
	for _, chars := range []string{"0", "-1"} {
		_, err := ParseBudgets([]byte("[[tier]]\nname = \"a\"\nlines = 9\npaths = [\"x\"]\n\n[[tier]]\nname = \"b\"\nlines = 9\ncharacters = " + chars + "\npaths = [\"y\"]\n"))
		if err == nil || !strings.Contains(err.Error(), "tier 2 gives characters = "+chars+": give characters above zero, or leave the key out") {
			t.Errorf("characters = %s: %v", chars, err)
		}
	}
	if _, err := ParseBudgets([]byte("[[tier]]\nname = \"a\"\nlines = 9\ncharacters = 9\npaths = [\"x\"]\nchars = 9\n")); err == nil || !strings.Contains(err.Error(), "does not know: tier.chars") {
		t.Errorf("an unknown key beside characters: %v", err)
	}
}

// The parsers the charter's check uses hold a file to what its reader needs.
func TestBudgetsAndSpecSectionsAreParsedStrictly(t *testing.T) {
	raw, _, err := Read(Set{}, BudgetsFile)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := ParseBudgets(raw); err != nil || len(b.Tiers) == 0 {
		t.Errorf("the built-in budgets must parse: %v", err)
	}
	for body, want := range map[string]string{
		"[[tier]]\nname = \"a\"\nlines = 100\npaths = [\"x\"]\nextra = 1\n": "does not know: tier.extra",
		"[[tier]]\nname = \"a\"\nlines = 0\npaths = [\"x\"]\n":              "tier 1 needs",
		"[[tier]]\nname = \"a\"\nlines = 100\n":                             "tier 1 needs",
		"":                                                                  "no [[tier]]",
		"not toml":                                                          "budgets.toml",
		// A tier's name is printed by the size-budget hook and preflight, so
		// it is printable text, or refused with the name written out.
		"[[tier]]\nname = \"a\\u001b[2J\\nb\"\nlines = 100\npaths = [\"x\"]\n":   `tier 1 is named "a\u{001b}[2J\u{000a}b", which is not printable text`,
		"[[tier]]\nname = \"a\\u202eb\\u200bc\"\nlines = 100\npaths = [\"x\"]\n": `tier 1 is named "a\u{202e}b\u{200b}c", which is not printable text`,
		"[[tier]]\nname = \"a\\u0085b\"\nlines = 100\npaths = [\"x\"]\n":         `tier 1 is named "a\u{0085}b", which is not printable text`,
		// What prints by Go's word and shows as nothing.
		"[[tier]]\nname = \"a\\u034fb\\ufe0fc\\u3164\"\nlines = 100\npaths = [\"x\"]\n": `tier 1 is named "a\u{034f}b\u{fe0f}c\u{3164}", which is not printable text`,
		"[[tier]]\nname = \"a\\U000E0100\"\nlines = 100\npaths = [\"x\"]\n":             `tier 1 is named "a\u{e0100}", which is not printable text`,
	} {
		_, err := ParseBudgets([]byte(body))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseBudgets(%q) = %v; want %q", body, err, want)
		}
		if err != nil && strings.IndexFunc(err.Error(), cli.Unseen) >= 0 {
			t.Errorf("ParseBudgets(%q) prints the file's text raw: %q", body, err)
		}
	}
	if _, err := ParseBudgets([]byte("[[tier]]\nname = \"always-loaded: ünïcode, (fine)\"\nlines = 100\npaths = [\"x\"]\n")); err != nil {
		t.Errorf("a tier named in printable text is refused: %v", err)
	}
	spec, _, err := Read(Set{}, SpecFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := SpecSections(spec); len(got) == 0 {
		t.Error("the built-in spec template has level-two headings")
	}
	got := SpecSections([]byte("# Title\n\n## One\n\n```\n## Not a heading\n```\n\n### Three\n\n## *Two*\n"))
	if len(got) != 2 || got[0] != "One" || got[1] != "Two" {
		t.Errorf("SpecSections = %q", got)
	}
}

// A spec template's sections are its level-two headings at its top level,
// ATX and setext, each once by its plain text, in its order, as preflight
// matches a spec's headings: none in code, an HTML comment, another HTML
// block, or a block quote, none of another level; a link's text, either mark
// of emphasis, and a character reference read as they show.
func TestTheSpecTemplatesSectionsAreItsLevelTwoHeadingsByTheirPlainText(t *testing.T) {
	spec, _, err := Read(Set{}, SpecFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(SpecSections(spec), "|"); got != "What failure looks like here|Scope|Behaviours|Invariants|Interfaces|Failure handling|Decisions|Open questions" {
		t.Errorf("the built-in spec template's sections: %q", got)
	}
	for _, tc := range []struct{ name, template, want string }{
		{"a setext heading", "# Title\n\nPurpose\n-------\n\nScope\n=====\n", "Purpose"},
		{"in an HTML comment", "<!--\n## Hidden\n-->\n\n## Purpose\n", "Purpose"},
		{"in another HTML block", "<div>\n## Hidden\n</div>\n\n## Purpose\n", "Purpose"},
		{"in code and a block quote", "~~~\n## Fenced\n~~~\n\n    ## Indented\n\n> ## Quoted\n\n## Purpose\n", "Purpose"},
		{"a link", "## [Inputs](inputs.md) and [more][ref]\n\n[ref]: more.md\n", "Inputs and more"},
		{"emphasis of either mark", "## _Out_ of __scope__ *now*\n", "Out of scope now"},
		{"a character reference", "## Questions &amp; answers &#35;1\n", "Questions & answers #1"},
		{"each once", "## Scope\n\n## Purpose\n\n## scope\n", "Scope|Purpose"},
		{"a closing sequence", "## Scope ##\n\n##\tPurpose\n", "Scope|Purpose"},
	} {
		if got := strings.Join(SpecSections([]byte(tc.template)), "|"); got != tc.want {
			t.Errorf("%s: SpecSections(%q) = %q; want %q", tc.name, tc.template, got, tc.want)
		}
	}
}

// A template's front matter is no section of it, for the spec template's
// reader and the ticket template's alike: its closing line makes no setext
// heading of the line above it.
func TestATemplatesFrontMatterIsNoSection(t *testing.T) {
	const fronted = "---\ncode: EX\nlast-number: 0\n---\n# Title\n\n## Inputs\n\n## Acceptance\n"
	if got := strings.Join(SpecSections([]byte(fronted)), "|"); got != "Inputs|Acceptance" {
		t.Errorf("SpecSections of a template with front matter = %q", got)
	}
	if got, err := TicketSections([]byte(fronted)); err != nil || strings.Join(got, "|") != "Inputs|Acceptance" {
		t.Errorf("TicketSections of a template with front matter = %q, %v", got, err)
	}
	if got, err := TicketSections([]byte("---\n## Inputs\n## Acceptance\n---\n# Title\n")); err == nil {
		t.Errorf("headings inside the front matter were read as the template's: %q", got)
	}
}

// The built-in spec template holds the living spec's form: its front matter's
// four fields, a title, a purpose paragraph and a table of contents as a list
// before the first level-two heading, then the headings in their order; and
// one example statement, of the EX code, with an example and a Test: line,
// under each heading that holds statements, which are those it shows one
// under.
func TestTheSpecTemplateHoldsTheLivingSpecsForm(t *testing.T) {
	raw, _, err := Read(Set{}, SpecFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "---\ncode: EX\nlast-number: 4\nlayer: <") || !strings.Contains(string(raw), "\nkeeps-guarantee: <yes or no") {
		t.Errorf("the template's front matter:\n%s", raw)
	}
	doc := markdown.ParseAfterFrontMatter(raw)
	sections := doc.Sections()
	if len(sections) == 0 || sections[0].Level != 1 {
		t.Fatalf("the template opens with no title: %+v", sections)
	}
	var kinds []markdown.BlockKind
	for _, b := range sections[0].Lead() {
		kinds = append(kinds, b.Kind)
	}
	if !slices.Equal(kinds, []markdown.BlockKind{markdown.BlockParagraph, markdown.BlockList}) {
		t.Errorf("before its first level-two heading: %v", kinds)
	}
	statements := []string{"Behaviours", "Invariants", "Interfaces", "Failure handling"}
	if got := StatementSections(raw); !slices.Equal(got, statements) {
		t.Errorf("the template's statement headings: %q", got)
	}
	for _, s := range sections {
		if !slices.Contains(statements, s.Text) {
			continue
		}
		items := s.ListItems()
		if len(items) != 1 || !strings.HasPrefix(items[0].Bold, "EX-") || !items[0].Alone || len(items[0].Items) != 2 ||
			strings.HasPrefix(items[0].Items[0].Text, "Test:") || !strings.HasPrefix(items[0].Items[1].Text, "Test: ") {
			t.Errorf("under %s: %+v", s.Text, items)
		}
	}
	// A heading whose items open with bold that is no statement's ID holds
	// none, and an override may name its own.
	own := "# T\n\n## Rules\n\n- **Note** words.\n- **EX-1**: not alone.\n\n## Checks\n\n### Deeper\n\n1. **AB-12** A statement.\n\n## Notes\n\n> - **EX-2** quoted.\n"
	if got := StatementSections([]byte(own)); !slices.Equal(got, []string{"Checks"}) {
		t.Errorf("an override's statement headings: %q", got)
	}
}

// An item whose own text is a heading shows no example statement, however its
// text opens: an override showing only such an example has no statement
// heading.
func TestAHeadingItemIsNoExampleStatement(t *testing.T) {
	only := "# T\n\n## Rules\n\n- ## **EX-1** A heading item.\n"
	if got := StatementSections([]byte(only)); len(got) != 0 {
		t.Errorf("a template whose one example is a heading item: %q", got)
	}
	beside := only + "\n## Checks\n\n- **EX-2** A statement.\n"
	if got := StatementSections([]byte(beside)); !slices.Equal(got, []string{"Checks"}) {
		t.Errorf("a heading item beside a statement: %q", got)
	}
}

// The ticket template's Spec change gives the change's form in prose, with no
// list item: its three words, an example of each, how the first line is read,
// the sub-items each takes, where a fingerprint comes from, and that the
// section is left out otherwise; its Acceptance guide says each New and
// Changed statement holds.
func TestTheTicketTemplateGivesTheSpecChangesFormInProse(t *testing.T) {
	raw, _, err := Read(Set{}, TicketFile)
	if err != nil {
		t.Fatal(err)
	}
	var change markdown.Section
	for _, s := range markdown.Parse(raw).Sections() {
		if s.Text == SpecChangeSection {
			change = s
		}
	}
	var kinds []markdown.BlockKind
	for _, b := range change.Blocks() {
		kinds = append(kinds, b.Kind)
	}
	if !slices.Equal(kinds, []markdown.BlockKind{markdown.BlockParagraph}) || len(change.ListItems()) != 0 {
		t.Fatalf("the Spec change section holds %v, not one paragraph", kinds)
	}
	prose := change.Lead()[0].Written
	for _, must := range []string{
		"left out otherwise", "`New EX-candidate-1`", "`Changed EX-14, was 3f9a2c1e0b7d`", "`Removed EX-9, was 0b7d3f9a2c1e`", "`saasy spec check <spec> --json`",
		"That first line is read as Markdown renders it, a run of spaces or a line break read as one space.",
		"A New item takes three sub-items, `Under:` and the heading of the spec it joins, `Text:` and the statement, its examples its own sub-items, and `Note:`",
		"a Changed item takes `Text:` and `Note:`; a Removed item takes `Note:` alone",
	} {
		if !strings.Contains(prose, must) {
			t.Errorf("the Spec change's prose lacks %q:\n%s", must, prose)
		}
	}
	if !strings.Contains(string(raw), "\n- Where the body holds a spec change: each New and Changed statement holds, checked by a test that fails without the change.\n") {
		t.Errorf("the Acceptance guide does not point to the spec change:\n%s", raw)
	}
}

// A statement's ID is its code, capital letters, a hyphen, and a positive
// whole number with no leading zero; a candidate's and every other form are
// none.
func TestAStatementsIDIsACodeAndAPositiveNumber(t *testing.T) {
	for s, want := range map[string]bool{
		"EX-1": true, "EXA-14": true, "CODEHOST" + "-999999999": true,
		"EX-0": false, "EX-01": false, "ex-1": false, "Ex-1": false, "EX1": false, "EX-": false, "-1": false, "EX-1a": false,
		"EX-candidate-1": false, "EX-1-2": false, "E2-1": false, "EX-1000000000": false, "EX-+1": false, " EX-1": false,
	} {
		code, n, ok := ParseStatementID(s)
		if ok != want || ok && (code+"-"+strconv.Itoa(n) != s) {
			t.Errorf("ParseStatementID(%q) = %q, %d, %v", s, code, n, ok)
		}
	}
}

// A ticket template's sections are its level-two headings at its top level,
// each once by its plain text, in its order: none in code or a block quote,
// none of another level. A template with none, or without Inputs or
// Acceptance, is refused, saying preflight reads both.
func TestTheTicketTemplatesSectionsAreItsLevelTwoHeadings(t *testing.T) {
	for name, want := range map[string]string{TicketFile: "Goal, Spec change, Inputs, Acceptance, Notes", "ticket-bootstrap.md.tmpl": "Goal, Inputs, Acceptance, Notes"} {
		raw, _, err := Read(Set{}, name)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := TicketSections(raw); err != nil || strings.Join(got, ", ") != want {
			t.Errorf("%s's sections: %q, %v", name, got, err)
		}
	}
	got, err := TicketSections([]byte("# Title\n\n## `Why` *now*\n\n```\n## Fenced\n```\n\n> ## Quoted\n\n### Deeper\n\n## Inputs\n\n## why now\n\nAcceptance\n----------\n"))
	if err != nil || strings.Join(got, "|") != "Why now|Inputs|Acceptance" {
		t.Errorf("TicketSections = %q, %v", got, err)
	}
	for template, want := range map[string]string{
		"# Title\n\nText.\n":                   "the ticket template has no level-two heading, so preflight has no section to hold a ticket's body to",
		"## Goal\n\n## Inputs\n":               "the ticket template has no level-two heading named Acceptance: preflight reads a ticket's Inputs table under its body's ## Inputs and its acceptance criteria under its ## Acceptance, so the template holds both; restore ticket.md.tmpl's sections",
		"## Goal\n\n```\n## Acceptance\n```\n": "no level-two heading named Inputs or Acceptance",
	} {
		if got, err := TicketSections([]byte(template)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("TicketSections(%q) = %q, %v; want an error holding %q", template, got, err, want)
		}
	}
}

// The built-in ticket template says when its spec change is written, and its
// Notes what they hold, with no Constraints; its spec row is the living spec's
// context. The ticket skill says the sections, the criteria listed under
// Acceptance in the body, and no --acceptance.
func TestTheBuiltInTicketTemplateAndSkillSayTheTicketsShape(t *testing.T) {
	raw, _, err := Read(Set{}, TicketFile)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, must := range []string{
		"## Spec change\n\nWritten only when a studio living spec changes, and left out otherwise, heading and all:",
		"| spec | `specs/<name>.md` | the headings it touches | the living spec's context |",
		"## Notes\n\nThis run's guidance, what is rejected and not to be built, and anything the Builder would get wrong without being told.\n",
	} {
		if !strings.Contains(text, must) {
			t.Errorf("the ticket template lacks %q:\n%s", must, text)
		}
	}
	if strings.Contains(text, "Constraints") || strings.Contains(text, "the acceptance criteria") {
		t.Errorf("the ticket template still names Constraints or a spec's acceptance criteria:\n%s", text)
	}
	skill, _, err := Read(Set{}, "skills/shared/"+TicketSkill+"/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, must := range []string{
		"in the built-in template five, `## Goal`, the why; `## Spec change`, written only when a studio living spec changes and left out otherwise; `## Inputs`; `## Acceptance`; and `## Notes`",
		"A level-two heading the template lacks is refused, `## Constraints` among them: a lasting rule goes into the spec change, a check into Acceptance, a hint into Notes.",
		"each a list item under `## Acceptance` in its body: there is no `--acceptance`",
	} {
		if !strings.Contains(string(skill), must) {
			t.Errorf("the ticket skill lacks %q:\n%s", must, skill)
		}
	}
}

// In a code repo saasy keeps to one folder, and the repo's own instruction
// files and everything else there are left as they were.
func TestScaffoldWritesOnlyUnderSaasysOwnFolder(t *testing.T) {
	dir := t.TempDir()
	owners := map[string]string{
		"AGENTS.md":           "Tabs, not spaces.\n",
		"CLAUDE.md":           "@AGENTS.md\n",
		".gitignore":          "bin/\n",
		"blueprints/users.py": "# a Flask blueprint\n",
	}
	for name, content := range owners {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res, err := Scaffold(dir, sample(), false)
	if err != nil {
		t.Fatal(err)
	}
	layout := []string{"README.md", "gate.toml", "risk-areas.toml", "blueprints/index.md", "blueprints/architecture.md", "blueprints/contracts.md", "blueprints/gotchas.md", "blueprints/decisions/index.md"}
	for _, f := range layout {
		if _, err := os.Stat(filepath.Join(dir, ".saasy", filepath.FromSlash(f))); err != nil {
			t.Errorf(".saasy/%s not written: %v", f, err)
		}
	}
	if len(res.Kept) != 0 || len(res.Written) != len(layout) {
		t.Errorf("a fresh dir is given the layout and nothing else: %+v", res)
	}
	for _, f := range []string{"blueprints/testing.md", "blueprints/knowledge"} {
		if _, err := os.Lstat(filepath.Join(dir, ".saasy", filepath.FromSlash(f))); err == nil {
			t.Errorf(".saasy/%s is not written in the layout", f)
		}
	}
	for _, f := range res.Written {
		if !strings.HasPrefix(f, ".saasy/") {
			t.Errorf("scaffold wrote %s, outside .saasy/", f)
		}
	}
	// What was the owners' is byte for byte what it was, and nothing joined it.
	for name, content := range owners {
		if got, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name))); string(got) != content {
			t.Errorf("%s was changed: %q", name, got)
		}
	}
	top, err := os.ReadDir(dir)
	if err != nil || len(top) != len(owners)+1 {
		t.Errorf("the repo's root should hold what it held plus .saasy, got %v (%v)", top, err)
	}
	// No instruction file and no skills inside the folder: a README says what
	// it is to every reader alike.
	for _, f := range []string{"AGENTS.md", "CLAUDE.md", "skills", "protocol.md", "instructions", "instructions.md", "builder.md", "rules"} {
		if _, err := os.Lstat(filepath.Join(dir, ".saasy", f)); err == nil {
			t.Errorf(".saasy/%s must not be written", f)
		}
	}
	readme, _ := os.ReadFile(filepath.Join(dir, ".saasy", "README.md"))
	for _, must := range []string{"saasy never creates or edits them", "A command you add there will be run", "The Builder reads these files", "saasy runs the commands `gate.toml` names",
		// Where the Builder's own instructions come from, which are not here.
		"come from saasy itself", "from the project's charter where it has its own"} {
		if !strings.Contains(string(readme), must) {
			t.Errorf("the README should say %q:\n%s", must, readme)
		}
	}
	// The index lists its folder's files and names gate.toml beside them; the
	// contracts file puts no contract's check in a file of the repo's.
	written, _ := os.ReadFile(filepath.Join(dir, ".saasy", "blueprints", "index.md"))
	for _, must := range []string{"`.saasy/gate.toml`", "root `AGENTS.md`", "| `architecture.md` |", "| `contracts.md` |", "| `gotchas.md` |", "| `decisions/` |"} {
		if !strings.Contains(string(written), must) {
			t.Errorf("the index should name %q:\n%s", must, written)
		}
	}
	contracts, _ := os.ReadFile(filepath.Join(dir, ".saasy", "blueprints", "contracts.md"))
	for _, text := range []string{string(readme), string(written), string(contracts)} {
		if strings.Contains(text, "testing.md") || strings.Contains(text, "knowledge/") {
			t.Errorf("a scaffolded file names testing.md or knowledge/:\n%s", text)
		}
	}
	// Each key of gate.toml has a comment above it saying what it holds.
	gate, _ := os.ReadFile(filepath.Join(dir, ".saasy", "gate.toml"))
	lines := strings.Split(string(gate), "\n")
	keys := 0
	for i, line := range lines {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		keys++
		if i == 0 || !strings.HasPrefix(lines[i-1], "# ") {
			t.Errorf("gate.toml's line %q has no comment above it:\n%s", line, gate)
		}
	}
	if keys != 7 {
		t.Errorf("gate.toml holds %d keys, want the gate's 7:\n%s", keys, gate)
	}

	index := filepath.Join(dir, ".saasy", "blueprints", "index.md")
	if err := os.WriteFile(index, []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = Scaffold(dir, sample(), false)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(index); string(got) != "edited\n" {
		t.Error("existing files are kept without --force")
	}
	if len(res.Written) != 0 {
		t.Errorf("second scaffold should write nothing, got %v", res.Written)
	}
}

// scaffolded is the text of the file at rel under .saasy/ in a checkout
// scaffolded fresh.
func scaffolded(t *testing.T, rel string) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := Scaffold(dir, sample(), false); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".saasy", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The scaffold's risk areas are two empty lists, boundary and core, each with
// a comment above it saying what it holds, for the repository's first ticket
// to draft for the Chief's approval.
func TestTheScaffoldsRiskAreasAreTwoEmptyListsForTheFirstTicketToDraft(t *testing.T) {
	text := scaffolded(t, "risk-areas.toml")
	var areas map[string]any
	md, err := toml.Decode(text, &areas)
	if err != nil {
		t.Fatalf("risk-areas.toml does not parse: %v\n%s", err, text)
	}
	if keys := md.Keys(); len(keys) != 2 || keys[0].String() != "boundary" || keys[1].String() != "core" {
		t.Errorf("risk-areas.toml holds %v, want boundary and core alone", keys)
	}
	for _, key := range []string{"boundary", "core"} {
		if list, ok := areas[key].([]any); !ok || len(list) != 0 {
			t.Errorf("%s is %#v, want an empty list", key, areas[key])
		}
	}
	lines := strings.Split(text, "\n")
	for key, holds := range map[string]string{
		"boundary": "# Paths of the code that contains an agent's run or keeps a secret, and this\n# file itself.\n",
		"core":     "# Paths of the code whose mistakes corrupt state or a judgement, and of every\n# file whose area the change decides, listed here as its floor.\n",
	} {
		i := slices.Index(lines, key+" = []")
		if i < 2 || strings.Join(lines[i-2:i], "\n")+"\n" != holds {
			t.Errorf("%s has no comment above it saying %q:\n%s", key, holds, text)
		}
	}
	for _, must := range []string{"Both lists start empty: the repository's first ticket drafts them for the\n# Chief's approval.", "blueprints/architecture.md"} {
		if !strings.Contains(text, must) {
			t.Errorf("risk-areas.toml should say %q:\n%s", must, text)
		}
	}
}

// The scaffold's README names each file at the folder's top that saasy reads
// from the base commit, and how a branch's change to each is held: the gate's
// branch check for gate.toml, the risk areas read at the highest level, and
// the gate failing a branch that changes the allow-list.
func TestTheScaffoldsReadmeNamesTheSettingsSaasyReadsAndHowEachChangeIsHeld(t *testing.T) {
	readme := scaffolded(t, "README.md")
	for _, must := range []string{
		"The TOML files at this folder's top are settings saasy reads from the base commit, never from the branch it is judging",
		"- `gate.toml` names what saasy's gate runs",
		"The gate holds a branch's change to it to what a later run reads, and fails a branch whose copy would refuse every later run",
		"- `risk-areas.toml` lists the paths whose changes are read as boundary or as core",
		"saasy reads it once its check is built. A change to it is read at the highest level.",
		"- `scan-allowed.toml`, where the repository has one, is the leak scan's allow-list. The gate fails a Builder's branch that changes it",
	} {
		if !strings.Contains(readme, must) {
			t.Errorf("the README should say %q:\n%s", must, readme)
		}
	}
}

// The scaffold's architecture sends a reader to the root AGENTS.md for how
// the repository is built and tested, and to risk-areas.toml for the risk
// areas' lists, keeping their judgement; its decisions are named by a date
// and a short name, never a number.
func TestTheScaffoldsArchitectureAndDecisionsFollowTheLayout(t *testing.T) {
	arch := scaffolded(t, "blueprints/architecture.md")
	_, tested, _ := strings.Cut(arch, "## How it is built, run, and tested\n")
	tested, _, _ = strings.Cut(tested, "\n## ")
	if !strings.Contains(tested, "root `AGENTS.md`") || !strings.Contains(tested, "`.saasy/gate.toml`") {
		t.Errorf("how it is built and tested points to the root AGENTS.md and gate.toml:\n%s", arch)
	}
	_, risks, _ := strings.Cut(arch, "## Risk areas\n")
	risks, _, _ = strings.Cut(risks, "\n## ")
	if !strings.Contains(risks, "`.saasy/risk-areas.toml`") || !strings.Contains(risks, "rises to boundary") {
		t.Errorf("the risk areas point to their lists and keep their judgement:\n%s", arch)
	}
	if index := scaffolded(t, "blueprints/index.md"); !strings.Contains(index, "`.saasy/risk-areas.toml`") {
		t.Errorf("the index names the risk areas' file:\n%s", index)
	}
	decisions := scaffolded(t, "blueprints/decisions/index.md")
	if !strings.Contains(decisions, "named by the day it was made and a short name, such as `2026-01-31-the-first-choice.md`, never by a number") || strings.Contains(decisions, "NNN") || strings.Contains(decisions, "| ID |") {
		t.Errorf("a decision's file is named by its date and a short name:\n%s", decisions)
	}
}

// The bootstrap ticket asks for the risk areas drafted for the Chief's
// approval, the file itself under boundary, and their judgement in the
// architecture.
func TestTheBootstrapTicketAsksForTheRiskAreasDrafted(t *testing.T) {
	body, err := Render(Set{}, "ticket-bootstrap.md.tmpl", sample())
	if err != nil {
		t.Fatal(err)
	}
	for _, must := range []string{
		"| repo | `.saasy/risk-areas.toml` | whole | the risk areas, which you will draft |",
		"draft the repository's risk areas in `.saasy/risk-areas.toml` for the Chief's approval",
		"`.saasy/risk-areas.toml` lists under `boundary` the paths of the code that contains an agent's run or keeps a secret, and the file itself, and under `core` the paths of the code whose mistakes corrupt state or a judgement, and of every file whose area the change decides; each pattern names a file the repository holds.",
		"says under its risk areas when a change to a file under `core` rises to boundary.",
	} {
		if !strings.Contains(string(body), must) {
			t.Errorf("the bootstrap ticket should say %q:\n%s", must, body)
		}
	}
}

// The built-in risk levels, and the skill that applies them, point a
// repository's risk areas to its .saasy/risk-areas.toml and their judgement
// to its architecture.
func TestTheRiskLevelsPointARepositorysAreasToItsRiskAreasFile(t *testing.T) {
	levels, _, err := Read(Set{}, RiskLevelsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(levels), "the paths in a repository's `.saasy/risk-areas.toml`, two lists, `boundary` and `core`") ||
		!strings.Contains(string(levels), "in its architecture, `.saasy/blueprints/architecture.md`") || strings.Contains(string(levels), "knowledge/architecture.md") {
		t.Errorf("the risk levels should point a repository's areas to its risk-areas.toml:\n%s", levels)
	}
	skill, _, err := Read(Set{}, "skills/shared/saasy-risk-levels/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(skill), "as the repository's `.saasy/risk-areas.toml` lists them") {
		t.Errorf("the skill should point to the repository's risk-areas.toml:\n%s", skill)
	}
}

// studiosFolders is the Architect's instructions' table of the studio's
// folders, the one table of the section whose first paragraph says whose they
// are; false where a text holds none.
func studiosFolders(raw []byte) (markdown.Table, bool) {
	for _, s := range markdown.Parse(raw).Sections() {
		lead, tables := s.Lead(), s.Tables()
		if len(lead) == 0 || !strings.Contains(lead[0].Text, "leads to the project's studio") || !strings.Contains(lead[0].Text, "Each folder holds one kind of text") {
			continue
		}
		if len(tables) == 1 && len(tables[0].Rows) > 0 && slices.Equal(tables[0].Header, []string{"Folder", "What it holds"}) {
			return tables[0], true
		}
	}
	return markdown.Table{}, false
}

// No template sends a reader to a blueprints folder at a code repo's root:
// a repo's are under .saasy/, and the only top-level one is the studio's.
// The files of .saasy/ itself name their neighbours relative to the folder
// they are in, and are left out. So does the row of the Architect's
// instructions' one table of the studio's folders, under the sentence that
// says whose they are: that row alone, once, in the instructions and in each
// text kept of them.
func TestNoTemplateNamesABlueprintsPathAtARepoRoot(t *testing.T) {
	names, err := Names()
	if err != nil {
		t.Fatal(err)
	}
	table := false
	for _, name := range names {
		if strings.HasPrefix(name, repoTree) {
			continue
		}
		body, err := Render(Set{}, name, sample())
		if err != nil {
			t.Fatal(err)
		}
		rest := string(body)
		if name == InstructionsFile || strings.HasPrefix(name, KeptInstructionsDir) {
			if studios, ok := studiosFolders(body); ok && studios.Rows[0].Cells[0] == "blueprints/" {
				lines := strings.Split(rest, "\n")
				row := &lines[studios.Rows[0].Line-1]
				*row = strings.Replace(*row, "`blueprints/`", "", 1)
				rest = strings.Join(lines, "\n")
				table = table || name == InstructionsFile
			}
		}
		for _, fine := range []string{"`.saasy/blueprints/", "the studio's `blueprints/", "`studio/blueprints/"} {
			rest = strings.ReplaceAll(rest, fine, "")
		}
		if strings.Contains(rest, "`blueprints/") {
			t.Errorf("%s names a blueprints path at a repo's root:\n%s", name, body)
		}
	}
	if !table {
		t.Errorf("%s holds no table of the studio's folders that opens with its blueprints, and the row let through is none", InstructionsFile)
	}
	body, err := Render(Set{}, "ticket-bootstrap.md.tmpl", sample())
	if err != nil {
		t.Fatal(err)
	}
	// The bootstrap ticket keeps the Builder to saasy's folder but for the
	// root AGENTS.md's section on testing, and names no file of the Builder's
	// own instructions, by their old name or their new.
	rest := strings.ReplaceAll(string(body), "root `AGENTS.md`", "")
	rest = strings.ReplaceAll(rest, "`AGENTS.md`, and top-level directories", "")
	if strings.Contains(rest, "AGENTS.md") || strings.Contains(rest, "CLAUDE.md") || strings.Contains(rest, "protocol") || strings.Contains(rest, "builder.md") {
		t.Errorf("the bootstrap ticket should name no root file but AGENTS.md, and no file of the Builder's instructions:\n%s", body)
	}
	testutil.SaysEach(t, "the bootstrap ticket", string(body), "Nothing outside `.saasy/` changed", "but the root `AGENTS.md`'s section on testing")
	// The instructions send the Builder to a folder's own AGENTS.md.
	testutil.SaysEach(t, "the instructions", instructionsFor(t, HarnessClaudeCode, "code"), "Before you change files in a folder", "read its own `AGENTS.md`")
}

// The bootstrap ticket asks the Builder to fill gate.toml's commands and to
// add a section on testing to the root AGENTS.md, made where it is missing,
// and drafts the blueprints in the layout the scaffold writes.
func TestTheBootstrapTicketAsksForTheGateFileAndATestingSection(t *testing.T) {
	body, err := Render(Set{}, "ticket-bootstrap.md.tmpl", sample())
	if err != nil {
		t.Fatal(err)
	}
	for _, must := range []string{
		"| repo | `.saasy/gate.toml` | whole |",
		"`.saasy/gate.toml` names the commands that test, lint, and type-check this repo, and which files are its tests; each command runs.",
		"The repository's root `AGENTS.md`, made if it is missing, has a section on testing: how to build, test, lint, and type-check, what each test tier needs, what cannot run in a Builder's session, and that every test is named for what it checks, never for a spec or a decision.",
		"`.saasy/blueprints/architecture.md` describes what exists",
		"`.saasy/blueprints/contracts.md` lists what other repos depend on here",
		"Nothing outside `.saasy/` changed but the root `AGENTS.md`'s section on testing.",
	} {
		if !strings.Contains(string(body), must) {
			t.Errorf("the bootstrap ticket should say %q:\n%s", must, body)
		}
	}
	for _, gone := range []string{"testing.md", "knowledge/", "spec ID they prove"} {
		if strings.Contains(string(body), gone) {
			t.Errorf("the bootstrap ticket names %s:\n%s", gone, body)
		}
	}
}

// A file an agent is sent to read as it is holds no template syntax and
// nothing about one project; and the plan template is not built-in.
func TestPlainFilesAreReadableAsTheyAre(t *testing.T) {
	names, err := Names()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, Suffix) {
			continue
		}
		raw, _, err := Read(Set{}, name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "{{") {
			t.Errorf("%s is not rendered and must hold no template syntax", name)
		}
		if strings.HasPrefix(name, "plan.") {
			t.Errorf("%s: a plan template is a project's, kept in its studio", name)
		}
	}
	levels, _, err := Read(Set{}, "risk-levels.md")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(levels), "daemon git operations") || !strings.Contains(string(levels), "its own to name") {
		t.Errorf("the risk levels should leave a project's lists to the project:\n%s", levels)
	}
	for _, skill := range []string{"skills/shared/saasy-risk-levels/SKILL.md", "skills/shared/saasy-ticket/SKILL.md"} {
		raw, _, err := Read(Set{}, skill)
		if err != nil {
			t.Fatal(err)
		}
		for _, gone := range []string{"review-levels.md.tmpl", "plan.md"} {
			if strings.Contains(string(raw), gone) {
				t.Errorf("%s points at %s, which no longer ships", skill, gone)
			}
		}
	}
}

// The checkout is a repo a Builder commits to. A link it left inside
// .saasy/ does not carry a scaffold's write outside the folder.
func TestScaffoldIsNotLedOutOfItsFolder(t *testing.T) {
	t.Run("a README that links to the root AGENTS.md", func(t *testing.T) {
		dir := t.TempDir()
		agents := filepath.Join(dir, "AGENTS.md")
		if err := os.WriteFile(agents, []byte("Tabs, not spaces.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(dir, ".saasy"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../AGENTS.md", filepath.Join(dir, ".saasy", "README.md")); err != nil {
			t.Fatal(err)
		}
		// Without --force the link is something that is there, and is kept.
		res, err := Scaffold(dir, sample(), false)
		if err != nil || len(res.Kept) != 1 || res.Kept[0] != ".saasy/README.md" {
			t.Fatalf("without --force: %+v, %v", res, err)
		}
		// With it, the link is replaced by a new file and never written through.
		if _, err := Scaffold(dir, sample(), true); err != nil {
			t.Fatalf("with --force: %v", err)
		}
		if got, _ := os.ReadFile(agents); string(got) != "Tabs, not spaces.\n" {
			t.Errorf("the root AGENTS.md was written through the link: %q", got)
		}
		if info, err := os.Lstat(filepath.Join(dir, ".saasy", "README.md")); err != nil || !info.Mode().IsRegular() {
			t.Errorf("the README should be a plain file now: %v", err)
		}
	})
	t.Run("a README that is a second name for the root AGENTS.md", func(t *testing.T) {
		dir := t.TempDir()
		agents := filepath.Join(dir, "AGENTS.md")
		if err := os.WriteFile(agents, []byte("Tabs, not spaces.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(dir, ".saasy"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(agents, filepath.Join(dir, ".saasy", "README.md")); err != nil {
			t.Skipf("cannot make a hard link here: %v", err)
		}
		if _, err := Scaffold(dir, sample(), true); err != nil {
			t.Fatalf("with --force: %v", err)
		}
		if got, _ := os.ReadFile(agents); string(got) != "Tabs, not spaces.\n" {
			t.Errorf("the root AGENTS.md was written through its second name: %q", got)
		}
	})
	t.Run("a blueprints folder that links elsewhere", func(t *testing.T) {
		dir, elsewhere := t.TempDir(), t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, ".saasy"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, filepath.Join(dir, ".saasy", "blueprints")); err != nil {
			t.Fatal(err)
		}
		if _, err := Scaffold(dir, sample(), false); err == nil {
			t.Error("want the write refused")
		}
		if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
			t.Errorf("files were written where the link points: %v", entries)
		}
	})
	t.Run("a .saasy that is itself a link or a file", func(t *testing.T) {
		dir, elsewhere := t.TempDir(), t.TempDir()
		if err := os.Symlink(elsewhere, filepath.Join(dir, ".saasy")); err != nil {
			t.Fatal(err)
		}
		if _, err := Scaffold(dir, sample(), true); err == nil || !strings.Contains(err.Error(), "not a plain folder") {
			t.Errorf("want the link refused, got %v", err)
		}
		if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
			t.Errorf("files were written where the link points: %v", entries)
		}
		// A link that stays inside the checkout is a link all the same.
		inside := t.TempDir()
		if err := os.Mkdir(filepath.Join(inside, "src"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("src", filepath.Join(inside, ".saasy")); err != nil {
			t.Fatal(err)
		}
		if _, err := Scaffold(inside, sample(), true); err == nil || !strings.Contains(err.Error(), "not a plain folder") {
			t.Errorf("want the link inside the checkout refused, got %v", err)
		}
		if entries, _ := os.ReadDir(filepath.Join(inside, "src")); len(entries) != 0 {
			t.Errorf("files were written where the link points: %v", entries)
		}
		file := t.TempDir()
		if err := os.WriteFile(filepath.Join(file, ".saasy"), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Scaffold(file, sample(), true); err == nil || !strings.Contains(err.Error(), "not a plain folder") {
			t.Errorf("want a file named .saasy refused, got %v", err)
		}
	})
}

// The workspace templates render for the Architect's session, the settings
// one into JSON that carries the floor whatever characters a path holds, sets
// in the session's environment its marker and the Architect as its actor and
// nothing else, and names no folder, the grants among them: a session's
// folders come from its launch. The machine's paths are the safety rules' to
// name. Writing them is the charter's (charter.WriteWorkspace).
func TestTheWorkspaceTemplatesRenderTheFloorAsJSON(t *testing.T) {
	// The workspace's files are the Architect's instructions, their version
	// and their kept texts, saasy's own rules and which role is given which,
	// and Claude Code's settings, each rendered or read; beside the
	// Architect's instructions stand the Builder's, which no workspace holds.
	// None is kept that nothing reads, and `saasy templates list` names each.
	list, err := List(Set{})
	if err != nil {
		t.Fatal(err)
	}
	var workspace []string
	for _, e := range list {
		for _, dir := range []string{"instructions/", "rules/", "workspace/"} {
			if strings.HasPrefix(e.Name, dir) {
				workspace = append(workspace, e.Name)
				if shown, err := Show(Set{}, e.Name); err != nil || shown.Text == "" || shown.Source != string(SourceEmbedded) {
					t.Errorf("show of %s: %+v, %v", e.Name, shown, err)
				}
			}
		}
	}
	if got := strings.Join(workspace, " "); got != "instructions/architect.md.tmpl instructions/builder.md.tmpl rules/defaults.md.tmpl rules/roles.toml rules/safety.md.tmpl workspace/claudecode/settings.json.tmpl workspace/instructions.toml workspace/instructions/1.md workspace/instructions/2.md workspace/instructions/3.md workspace/instructions/4.md workspace/instructions/5.md" {
		t.Errorf("the workspace's templates are %s", got)
	}
	data := sample()
	data.Home, data.Charter, data.Records, data.DaemonRecords = "/home/example", "/root/projects/p/charter", "/root/projects/p/architect/records", "/root/projects/p/records"
	data.Grants = []string{`/home/example/odd "name"`, "/home/example/go"}
	data.Floor = Floor{
		DenyWrite: []string{"/root/projects/p/charter", "/root/config.toml", "/root/projects/p/records"},
		DenyRead:  []string{"~/.ssh", `~/odd "name"`},
		Deny:      []string{"Edit(//root/projects/p/charter/**)", "Edit(//root/config.toml)", "Edit(//root/projects/p/records/**)", "Read(~/.ssh/**)", "Bash(rm:*)"},
	}
	data.Defaults = Defaults{Deny: []string{"Bash(curl:*)", "Read(~/.claude/*.json)", "Edit(~/.claude/*.json)"}, DenyRead: []string{"~/.claude/*.json"}, Ask: []string{"Bash(brew:*)"}}
	out, err := Render(Set{}, "workspace/claudecode/settings.json.tmpl", data)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Permissions struct {
			Deny                  []string `json:"deny"`
			Ask                   []string `json:"ask"`
			AdditionalDirectories []string `json:"additionalDirectories"`
		} `json:"permissions"`
		// Env is how a ticket command started in the session knows to use
		// the session's own records clone, and the actor its records writes
		// carry.
		Env     map[string]string `json:"env"`
		Sandbox struct {
			Enabled    bool `json:"enabled"`
			Filesystem struct {
				AllowWrite []string `json:"allowWrite"`
				DenyWrite  []string `json:"denyWrite"`
				DenyRead   []string `json:"denyRead"`
			} `json:"filesystem"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	// The floor's rules first, as given, then saasy's defaults, as given:
	// the defaults are .Defaults' alone.
	n := len(data.Floor.Deny)
	if len(got.Permissions.Deny) <= n || !reflect.DeepEqual(got.Permissions.Deny[:n], data.Floor.Deny) || !reflect.DeepEqual(got.Sandbox.Filesystem.DenyWrite, data.Floor.DenyWrite) || !reflect.DeepEqual(got.Sandbox.Filesystem.DenyRead[:len(data.Floor.DenyRead)], data.Floor.DenyRead) {
		t.Errorf("the floor is not carried as given: %s", out)
	}
	if !reflect.DeepEqual(got.Permissions.Deny[n:], data.Defaults.Deny) || !reflect.DeepEqual(got.Sandbox.Filesystem.DenyRead[len(data.Floor.DenyRead):], data.Defaults.DenyRead) || !reflect.DeepEqual(got.Permissions.Ask, data.Defaults.Ask) {
		t.Errorf("the defaults are not carried as given: %s", out)
	}
	// A default's Edit rule is the one beside a Read rule of its own, never a
	// write path's, which is the floor's alone.
	for _, rule := range got.Permissions.Deny[n:] {
		if path, edit := strings.CutPrefix(rule, "Edit("); edit && !slices.Contains(got.Permissions.Deny[n:], "Read("+path) {
			t.Errorf("a default is a write rule, which is the floor's alone: %v", got.Permissions.Deny[n:])
		}
	}
	// With an empty floor, and with no defaults besides, every list is still
	// a list.
	empty := data
	empty.Floor = Floor{}
	none := empty
	none.Defaults = Defaults{}
	for _, d := range []Data{empty, none} {
		if out, err := Render(Set{}, "workspace/claudecode/settings.json.tmpl", d); err != nil || !json.Valid(out) {
			t.Errorf("with an empty floor: %v\n%s", err, out)
		}
	}
	if !got.Sandbox.Enabled {
		t.Errorf("the sandbox is not on: %s", out)
	}
	for _, key := range []string{`"additionalDirectories"`, `"allowWrite"`, `"allowRead"`, `"defaultMode"`} {
		if strings.Contains(string(out), key) {
			t.Errorf("the built-in sets %s, which is the session's launch's or the Chief's own:\n%s", key, out)
		}
	}
	if got.Permissions.AdditionalDirectories != nil || got.Sandbox.Filesystem.AllowWrite != nil {
		t.Errorf("the built-in names folders: %v, %v", got.Permissions.AdditionalDirectories, got.Sandbox.Filesystem.AllowWrite)
	}
	// The session's marker and the Architect as its actor, and nothing else.
	if want := map[string]string{"SAASY_SESSION": "architect", "SAASY_ACTOR": "architect"}; !reflect.DeepEqual(got.Env, want) {
		t.Errorf("env = %v, want %v", got.Env, want)
	}
	data.Grants = nil
	out, err = Render(Set{}, "workspace/claudecode/settings.json.tmpl", data)
	if err != nil || !json.Valid(out) {
		t.Errorf("without grants: %v\n%s", err, out)
	}
	agents, err := Render(Set{}, "instructions/architect.md.tmpl", data)
	if err != nil || !strings.Contains(string(agents), "You are the Architect") {
		t.Errorf("AGENTS.md: %v\n%s", err, agents)
	}
	safety, err := Safety(RoleArchitect, data)
	if err != nil || !strings.Contains(string(safety), data.Charter) || !strings.Contains(string(safety), data.Records) || !strings.Contains(string(safety), data.DaemonRecords) {
		t.Errorf("the safety rules: %v\n%s", err, safety)
	}
}

// The built-in instructions and the default rules between them hold what
// saasy tells every Architect, and no person's preferences. The instructions
// say what the role does under their own headings and hold no rule, naming the
// few they send a reader to; the default rules are each a list item in the
// rule's form with an ID opening with saasy-, in their order. The layout both
// describe is from the workspace's link to the studio, and neither names a
// harness's tool or file. The instructions and the settings template's comment
// say the settings' three parts as they now are, the defaults dropped in
// charter.toml; the template's comment says too the defaults through
// .Defaults and the wrappers the vendor strips.
func TestTheBuiltInInstructionsHoldSaasysOwnRules(t *testing.T) {
	agents, err := Instructions("town", sampleLayout())
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := DefaultRules(RoleArchitect, sampleLayout(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if items := markdown.Parse(agents).TaggedItems(); len(items) != 0 {
		t.Errorf("the instructions hold a rule: %+v", items)
	}
	var headings []string
	sections := markdown.Parse(agents).Sections()
	for i, s := range sections {
		headings = append(headings, s.Text)
		if (i == 0) != (s.Level == 1) {
			t.Errorf("the instructions' heading %q is of level %d", s.Text, s.Level)
		}
	}
	if want := []string{"town", "Roles", "Starting a session", "The studio", "The flow", "This workspace", "This session's settings"}; !slices.Equal(headings, want) {
		t.Fatalf("the instructions' headings are %q, want %q", headings, want)
	}
	studios, ok := studiosFolders(agents)
	if !ok {
		t.Fatalf("the instructions hold no table of the studio's folders:\n%s", agents)
	}
	var folders []string
	for _, row := range studios.Rows {
		folders = append(folders, row.Cells[0])
	}
	if want := []string{"blueprints/", "tracks/", "rules/", "criteria/", "skills/", "subagents/", "workflows/", "research/", "results/"}; !slices.Equal(folders, want) {
		t.Errorf("the studio's folders are %q, want %q", folders, want)
	}
	testutil.SaysEach(t, "the row of the blueprints", studios.Rows[0].Cells[1], "the one folder a Builder's run reads", "index.md is its map", "domain/ what the project is about", "specs/ the living specs",
		"decisions/ the decisions", "gotchas.md the verified facts")
	if row := studios.Rows[0].Cells[1]; strings.Contains(row, "criteria") || strings.Contains(row, "judged") {
		t.Errorf("the row of the blueprints still holds the criteria: %s", row)
	}
	testutil.SaysEach(t, "the row of the rules", studios.Rows[2].Cells[1], "The project's own rules", "which roles each is for")
	testutil.SaysEach(t, "the row of the criteria", studios.Rows[3].Cells[1], "The values that work is judged by")
	parts := sections[len(sections)-1].ListItems()
	settingsParts := []struct {
		title string
		says  []string
	}{
		{"saasy's floor", []string{"what a saasy promise rests on", "no charter lifts it"}},
		{"saasy's defaults", []string{"come in groups", "[architect] drop_defaults", "charter.toml", "deny_commands"}},
		{"The person's own part", []string{"refuses nothing"}},
	}
	if len(parts) != len(settingsParts) {
		t.Fatalf("the settings have %d parts, want %d: %+v", len(parts), len(settingsParts), parts)
	}
	for i, part := range settingsParts {
		if parts[i].Bold != part.title {
			t.Errorf("part %d of the settings is %q, want %q", i+1, parts[i].Bold, part.title)
		}
		testutil.SaysEach(t, part.title, parts[i].Text, part.says...)
	}
	var ids []string
	for _, rule := range writtenRules(t, defaults) {
		ids = append(ids, rule.id)
	}
	want := []string{
		"saasy-steps", "saasy-decisions", "saasy-one-home", "saasy-current-text", "saasy-self-contained", "saasy-model-and-effort",
		"saasy-research-first", "saasy-one-handoff", "saasy-check-the-studio", "saasy-no-internal-reference",
		"saasy-indexes", "saasy-blueprints-hold", "saasy-lessons",
	}
	if !slices.Equal(ids, want) {
		t.Errorf("the default rules are %q, want %q", ids, want)
	}
	ticket, _, err := Read(Set{}, "skills/shared/"+TicketSkill+"/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []struct {
		name string
		raw  []byte
		says []string
	}{
		{"the instructions", agents, []string{"`studio/blueprints/index.md`", "`studio/blueprints/domain/glossary.md`",
			"the list items of `studio/rules/project.md`", "its bold title and its ID in a code span in parentheses", "Give it a table in `studio/rules/roles.toml` that names the roles it is for",
			"in force once the Chief has synced the studio",
			"`studio/tracks/plan.toml`", "the board, `studio/tracks/plan.md`", "`studio/tracks/ended.toml`", "Its `track.md` holds its fields",
			"File a ticket only on an opened track.", "only a track's `depends-on` binds", "one for bugs and one for upkeep", "Never edit the board",
			"never by the folder you put it in", "in lowercase with hyphens",
			"recommend its model and effort to the Chief", "(`saasy-check-the-studio`)", "(`saasy-draft-the-charter`)", "`saasy-lessons`", "`saasy-ticket` skill", "`saasy-risk-levels`",
			"`saasy charter status --instructions`", "`scratch/`"}},
		{"the default rules", defaults, []string{"`studio/blueprints/decisions/`", "`studio/blueprints/gotchas.md`", "`studio/blueprints/`", "`studio/research/`", "`studio/results/`",
			"its own `.saasy/blueprints/`", "`handoff.md` in its folder", "has an `index.md`", "`saasy studio status`", "`saasy studio sync`", "with a table of contents"}},
		{"the ticket skill", ticket, []string{"`saasy spec check <spec>`", "`saasy spec check --ticket <id>`", "The Inputs table names what the Builder reads first"}},
	} {
		for _, says := range text.says {
			if !strings.Contains(string(text.raw), says) {
				t.Errorf("%s: it does not say %q:\n%s", text.name, says, text.raw)
			}
		}
	}
	for name, raw := range map[string][]byte{"the instructions": agents, "the default rules": defaults} {
		text := strings.Join(strings.Fields(string(raw)), " ")
		for _, gone := range []string{"refused command", "credentials", "Claude", "CLAUDE.md", "Codex", ".claude", "claudecode", "settings.json", "knowledge/", "plans/", "handbook", "## Rules"} {
			if strings.Contains(text, gone) {
				t.Errorf("%s: it says %q:\n%s", name, gone, raw)
			}
		}
	}
	settings, _, err := Read(Set{}, "workspace/claudecode/settings.json.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	testutil.SaysEach(t, "the settings template", strings.Join(strings.Fields(string(settings)), " "),
		"what a saasy promise rests on", ".Defaults", "drop_defaults", "the interpreters", "timeout", "nohup", "hold no deny", "`[architect] mode`, auto where it names none, which `saasy architect` passes as a launch flag")
}

// sampleLayout is the studio's layout as config names it, which the
// templates' tests render the Architect's instructions with.
func sampleLayout() Layout {
	return Layout{
		Blueprints: "blueprints", Index: "blueprints/index.md", Decisions: "blueprints/decisions", Gotchas: "blueprints/gotchas.md",
		Glossary:     "blueprints/domain/glossary.md",
		InBlueprints: InBlueprints{Domain: "domain", Specs: "specs", Decisions: "decisions", Gotchas: "gotchas.md"},
		Tracks:       "tracks", Plan: "tracks/plan.toml", Board: "tracks/plan.md", Ended: "tracks/ended.toml",
		Track: "track.md", Handoff: "handoff.md", Rules: "rules", RulesFile: "rules/project.md", RuleRoles: "rules/roles.toml",
		Criteria: "criteria", Research: "research", Results: "results", Skills: "skills",
		Subagents: "subagents", Workflows: "workflows", FolderIndex: "index.md", RepoBlueprints: ".saasy/blueprints",
	}
}
