package templates

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// safetyLines bounds the safety rules' lines: they are written after a
// charter's own instructions, whatever those are, and after each subagent's
// body, so they stay few.
const safetyLines = 12

// The built-in instructions' version is the one key of instructions.toml, a
// whole number of 1 or more, read strictly; each version's text from 1 on
// is kept as instructions/<version>.md, and nothing else is kept there.
func TestTheInstructionsVersionIsReadStrictlyAndEachVersionsTextIsKept(t *testing.T) {
	version, err := InstructionsVersion()
	if err != nil || version < 1 {
		t.Fatalf("the built-in's version: %d, %v", version, err)
	}
	for text, want := range map[string]string{
		"version = 3\n":            "",
		"version = 0\n":            "a whole number of 1 or more",
		"version = -1\n":           "a whole number of 1 or more",
		"":                         "a whole number of 1 or more",
		"version = 2\nnotes = 1\n": "no other key",
		"version = \"2\"\n":        "instructions.toml",
		"version = 2.5\n":          "instructions.toml",
		"[version]\nnumber = 2\n":  "instructions.toml",
		"version = 2\nversion = 3": "instructions.toml",
	} {
		got, err := ParseInstructionsVersion([]byte(text))
		switch {
		case want == "" && (err != nil || got != 3):
			t.Errorf("%q: %d, %v", text, got, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%q: %d, %v; want an error saying %q", text, got, err, want)
		}
	}
	names, err := Names()
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, name := range names {
		if rest, ok := strings.CutPrefix(name, KeptInstructionsDir); ok {
			kept = append(kept, rest)
		}
	}
	var want []string
	for v := 1; v <= version; v++ {
		want = append(want, strconv.Itoa(v)+".md")
		if raw, err := KeptInstructions(v); err != nil || len(raw) == 0 {
			t.Errorf("version %d's text: %v", v, err)
		}
	}
	slices.Sort(want)
	if !slices.Equal(kept, want) {
		t.Errorf("the kept texts are %q, want %q", kept, want)
	}
	if _, err := KeptInstructions(version + 1); err == nil || !strings.Contains(err.Error(), "keeps no text") {
		t.Errorf("a version past the built-in's: %v", err)
	}
}

// keptDigests are the SHA-256 digests of the texts kept of each version below
// the newest, which charters were made from and whose words never change. The
// newest is held to the current render instead, and joins these when the next
// version is made.
var keptDigests = map[int]string{
	1: "054f91d0d40bf5950098161aefcd1558f8d9c07c99116313720267d3e73d88d3",
	2: "7493f0ad44df946bb7a6ff4b2fe854e2084a315acfa756839ecbfd949f8a87f2",
	3: "c40d9bf96b6fcc50f82219ca24ade08e1716d114ac97fdb629c69da0ee968816",
	4: "d6382f0135d6af080b991a30477d5c1df2401e0b248de280de73879d42723eb5",
}

// The text kept of a version below the newest is the bytes it was when that
// version was the newest: a change across the tree, such as a path's, that
// reached it would show a project a change saasy never made.
func TestAnOlderVersionsKeptTextNeverChanges(t *testing.T) {
	version, err := InstructionsVersion()
	if err != nil {
		t.Fatal(err)
	}
	if len(keptDigests) != version-1 {
		t.Errorf("%d digests are held, and %d versions are below the newest, %d", len(keptDigests), version-1, version)
	}
	for v := 1; v < version; v++ {
		raw, err := KeptInstructions(v)
		if err != nil {
			t.Fatal(err)
		}
		got, want := fmt.Sprintf("%x", sha256.Sum256(raw)), keptDigests[v]
		switch {
		case want == "":
			t.Errorf("version %d is below the newest now, and no digest is held of its kept text, which has %s", v, got)
		case got != want:
			t.Errorf("version %d's kept text has the digest %s, want %s: put its words back as they were", v, got, want)
		}
	}
}

// The Architect says that a pull request is ready, and what merges is the
// Chief's to decide, by their own merge or by an approval.
func TestTheInstructionsSayWhoDecidesWhatMergesAndWhoSaysItIsReady(t *testing.T) {
	raw, err := Instructions("town", sampleLayout())
	if err != nil {
		t.Fatal(err)
	}
	testutil.SaysEach(t, "the instructions", string(raw),
		"Only the Chief decides what merges, by merging it or by an approval that saasy then merges by", "Only the Chief applies a change to the charter and syncs the studio",
		"say that it is ready, with `saasy ticket ready-to-merge <id>`", "the charter's `[merge_queue]` names whose approval counts", "once they have approved it, merges it", "Say it again after a new round", "`--take-back`")
}

func TestTheSessionStartsWithTheProjectHandoffThenItsActiveTracks(t *testing.T) {
	layout := sampleLayout()
	layout.Handoff = "next.md"
	raw, err := Instructions("town", layout)
	if err != nil {
		t.Fatal(err)
	}
	_, start, found := strings.Cut(string(raw), "## Starting a session\n\n")
	if !found {
		t.Fatal("no instructions for starting a session")
	}
	first, _, _ := strings.Cut(start, "\n")
	rest := first
	for _, fact := range []string{"Make the studio check first", "saasy-check-the-studio", "Then read `studio/next.md`",
		"handoff of each track it says is being worked on", "project has no such file yet", "handoff of the track you are working on",
		"where there is one", "write the project's when you next write a handoff", "(`saasy-one-handoff`)",
		"Then read `studio/blueprints/index.md`", "the board, `studio/tracks/plan.md`"} {
		_, rest, found = strings.Cut(rest, fact)
		if !found {
			t.Fatalf("missing or out of order %q in %q", fact, first)
		}
	}
}

func TestTheArchitectListsOpenNotesAtSessionStartAndClosesEachAfterActing(t *testing.T) {
	raw, err := Instructions("town", sampleLayout())
	if err != nil {
		t.Fatal(err)
	}
	for _, section := range levelTwo(raw) {
		if section.Text != "Starting a session" {
			continue
		}
		items := section.ListItems()
		if len(items) < 2 || !strings.HasPrefix(items[0].Text, "Make the studio check first") {
			t.Fatal("expected the studio check first and a second item for open notes")
		}
		rest := items[1].Written
		for _, fact := range []string{
			"List the open notes addressed to you", "`saasy ticket list --to architect --type note`",
			"Read each one", "act on what still holds", "by a ticket", "a change to the studio's text",
			"tell the Chief when it is theirs to decide", "Then close it", "`saasy ticket ack <id>`",
		} {
			var found bool
			_, rest, found = strings.Cut(rest, fact)
			if !found {
				t.Fatalf("missing or out of order %q in the second item %q", fact, items[1].Written)
			}
		}
		return
	}
	t.Fatal("no instructions for starting a session")
}

// The built-in instructions are rendered from the project's name and the
// layout alone: every other field of Data set otherwise changes nothing of
// them, so one project's are the same on every machine.
func TestTheBuiltInInstructionsTakeTheProjectsNameAndTheLayoutAlone(t *testing.T) {
	stated, err := Instructions("town", sampleLayout())
	if err != nil {
		t.Fatal(err)
	}
	raw, _, err := Read(Set{}, InstructionsFile)
	if err != nil {
		t.Fatal(err)
	}
	full := sample()
	full.Project, full.Layout = "town", sampleLayout()
	full.Home, full.Charter, full.Records, full.DaemonRecords, full.Grants = "/home/x", "/r/charter", "/r/architect/records", "/r/records", []string{"/home/x/code"}
	full.Floor = Floor{DenyWrite: []string{"/r/charter"}, DenyRead: []string{"~/.ssh"}, Deny: []string{"Bash(rm *)"}}
	full.Defaults = Defaults{Deny: []string{"Bash(curl *)"}, Ask: []string{"Bash(brew *)"}}
	full.Ticket, full.Date = Ticket{ID: "ex-0000000", Title: "a title"}, "2030-01-01"
	full.Builder.MaxDiffLines = 400
	all, err := RenderText(InstructionsFile, raw, full)
	if err != nil || string(all) != string(stated) {
		t.Errorf("the instructions read more than the project's name and the layout: %v", err)
	}
	other, err := Instructions("village", sampleLayout())
	if err != nil || string(other) == string(stated) || !strings.HasPrefix(string(other), "# village\n") {
		t.Errorf("another project's name changes nothing: %v", err)
	}
	// A charter's text under the built-in's name, or a rules file's, is never
	// taken: none is a template a project may override.
	for _, name := range []string{InstructionsFile, SafetyFile, DefaultRulesFile, RolesFile, InstructionsVersionFile,
		KeptInstructionsDir + "1.md", KeptInstructionsDir + "2.md", KeptInstructionsDir + "3.md", KeptInstructionsDir + "4.md", KeptInstructionsDir + "5.md"} {
		if Overridable(name) {
			t.Errorf("%s is overridable", name)
		}
		if _, _, err := Read(Set{}, name); err != nil {
			t.Errorf("%s is no file of the binary's: %v", name, err)
		}
	}
	own := With(map[string][]byte{SafetyFile: []byte("## Nothing\n"), InstructionsFile: []byte("# Nothing\n")})
	if got, err := Render(own, InstructionsFile, Data{Project: "town", Layout: sampleLayout()}); err != nil || string(got) != "# Nothing\n" {
		t.Fatalf("the Set's own text is not what Render reads: %q, %v", got, err)
	}
	if got, err := Instructions("town", sampleLayout()); err != nil || string(got) != string(stated) {
		t.Errorf("the instructions took a Set's text: %v", err)
	}
	if got, err := Safety(RoleArchitect, sample()); err != nil || !strings.Contains(string(got), "saasy-within-the-boundary") {
		t.Errorf("the safety rules: %q, %v", got, err)
	}
}

// The Architect's safety rules stand under one heading and one sentence,
// within their bound of lines, with the machine's paths in them; every one is
// in the rule's form with an ID opening with saasy-, and they are the
// boundary's, the credentials', the records', the charter's, the Chief's
// fields', and the Chief's acts', each saying what it holds. A Builder's stand
// under the same heading and sentence, and are the one that keeps the tests:
// none of the Architect's, and no path of the machine.
func TestTheSafetyPartIsBoundedAndHoldsSaasysRules(t *testing.T) {
	data := sample()
	data.Charter, data.Records, data.DaemonRecords = "/r/projects/town/charter", "/r/projects/town/architect/records", "/r/projects/town/records"
	safety, err := Safety(RoleArchitect, data)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(safety), "\n"); lines > safetyLines || !strings.HasSuffix(string(safety), "\n") {
		t.Errorf("the safety rules are %d lines, and their bound is %d:\n%s", lines, safetyLines, safety)
	}
	testutil.SaysEach(t, "the safety rules' opening", rulesOpening(t, safety, "Safety rules"),
		"saasy adds these in every project", "no charter turns one off", "saasy's promises to the Chief rest on them")
	var ids []string
	rules := writtenRules(t, safety)
	for _, rule := range rules {
		ids = append(ids, rule.id)
	}
	if want := []string{"saasy-within-the-boundary", "saasy-no-credentials", "saasy-no-record-writes", "saasy-draft-the-charter", "saasy-chiefs-fields", "saasy-chiefs-acts"}; !slices.Equal(ids, want) {
		t.Errorf("the safety rules are %q, want %q", ids, want)
	}
	eachRuleSays(t, rules, map[string][]string{
		"saasy-within-the-boundary": {"Within the boundary", "Work inside this session's folders", "the studio at " + data.Studio, "that `saasy architect` opened",
			"a command is refused", "a path is closed", "stop or ask the Chief", "never look for a way around", "Never use an approval to get around a rule"},
		"saasy-no-credentials":   {"No credentials", "Never read the credentials", "or the logins", "any other tool's", "wherever they are kept"},
		"saasy-no-record-writes": {"Records by saasy", "Only saasy writes the records", "only with `saasy ticket`", "your own clone of the records at " + data.Records, "read the machine's records at " + data.DaemonRecords, "Never edit a file of either by hand"},
		"saasy-draft-the-charter": {"The charter by draft", "The charter at " + data.Charter, "is the Chief's", "never write it", "into `charter-draft/`", "with `saasy charter apply`",
			"Never edit the workspace's `AGENTS.md`", "or its settings"},
		"saasy-chiefs-fields": {"The Chief's fields", "Never set a ticket's", "`tests_for_existing_code`", "`test_allowance`", "`contract_allowance`", "`allow_below_tier`", "`approved`",
			"a limit past the charter's caps", "Only the Chief does"},
		"saasy-chiefs-acts": {"The Chief's acts", "Only the Chief decides", "what merges", "what may merge on its own", "every act on a live outside service", "every change to a repository's outside",
			"Run no git write", "no code host's tool", "those are the Chief's too"},
	})
	for _, gone := range []string{"studio sync", "delet", "Claude", "Codex"} {
		if strings.Contains(string(safety), gone) {
			t.Errorf("the safety rules say %q:\n%s", gone, safety)
		}
	}

	builders, err := Safety(RoleBuilder, data)
	if err != nil {
		t.Fatal(err)
	}
	if rulesOpening(t, builders, "Safety rules") != rulesOpening(t, safety, "Safety rules") {
		t.Errorf("a Builder's safety rules open in other words than the Architect's:\n%s", builders)
	}
	eachRuleSays(t, writtenRules(t, builders), map[string][]string{
		"saasy-keep-the-tests": {"Keep the tests", "Never change an existing test", "a test that a living spec's statement names", "so that your code passes", "the gate's pass then proves nothing", "Fix the code",
			"the test itself is wrong", "stop and ask", "`spec-question` for a living spec's statement", "`cannot-complete` otherwise", "Where your ticket changes what a test checks", "change the test to match the ticket"},
	})
	for _, path := range []string{data.Studio, data.Charter, data.Records, data.DaemonRecords} {
		if strings.Contains(string(builders), path) {
			t.Errorf("a Builder's safety rules name %s:\n%s", path, builders)
		}
	}
	// The Architect's are the file's own text up to the Builders' item, which
	// stands last, so that none of the Architect's bytes changes with it.
	raw, _, err := Read(Set{}, SafetyFile)
	if err != nil {
		t.Fatal(err)
	}
	whole, err := RenderText(SafetyFile, raw, data)
	if err != nil {
		t.Fatal(err)
	}
	if before, _, last := strings.Cut(string(whole), "- **Keep the tests** (`saasy-keep-the-tests`)"); !last || before != string(safety) {
		t.Errorf("the Architect's safety rules are not the text up to the Builders' last one:\n%s", safety)
	}
	// They need no data at all, so a run gives none.
	if bare, err := Safety(RoleBuilder, Data{}); err != nil || string(bare) != string(builders) {
		t.Errorf("a Builder's safety rules read what a run does not give: %v\n%s", err, bare)
	}
}
