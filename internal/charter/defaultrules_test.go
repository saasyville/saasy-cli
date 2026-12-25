package charter

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// defaultRuleIDs are the default rules' IDs as this binary holds them.
func defaultRuleIDs(t *testing.T) []string {
	t.Helper()
	rules, err := templates.ReadRules()
	if err != nil {
		t.Fatal(err)
	}
	return rules.DefaultIDs()
}

// defaultRulesFor are the IDs of the default rules written for role, in their
// text's order.
func defaultRulesFor(t *testing.T, role string) []string {
	t.Helper()
	rules, err := templates.ReadRules()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, rule := range rules.Default {
		if slices.Contains(rule.Roles, role) {
			ids = append(ids, rule.ID)
		}
	}
	return ids
}

// headings are a text's headings at its top level, in their order, as the
// Markdown parser reads them.
func headings(text string) []string {
	var out []string
	for _, s := range markdown.Parse([]byte(text)).Sections() {
		out = append(out, s.Text)
	}
	return out
}

// cutAt cuts a text before the line of its first heading of these words, as
// the Markdown parser reads its headings; ok is false where it holds none.
func cutAt(text, heading string) (before, after string, ok bool) {
	for _, s := range markdown.Parse([]byte(text)).Sections() {
		if s.Text == heading {
			lines := strings.SplitAfter(text, "\n")
			return strings.Join(lines[:s.Line-1], ""), strings.Join(lines[s.Line-1:], ""), true
		}
	}
	return text, "", false
}

// The headings saasy writes after a charter's instructions, each over a part
// of its own.
const (
	defaultHeading = "Default rules"
	projectHeading = "Project rules"
	safetyHeading  = "Safety rules"
	noticeHeading  = "saasy's instructions have changed"
)

// [rules] takes off, a list of default rules' IDs, each once, and an ID an
// older saasy had is taken; it is written back as it was read, and left out
// where it turns nothing off. A safety rule, a name that never was a default
// rule's, and a name given twice are refused, each refusal naming the key, the
// ID, why, and every default rule there is; and that of a name this saasy does
// not know says that a newer one may have it, and to upgrade then. A key the
// table does not take and a value that is no list of names are refused too.
func TestTheRulesTableTakesTheDefaultRulesItTurnsOff(t *testing.T) {
	c := parse(t, head+"[rules]\noff = [\"saasy-steps\", \"saasy-gotchas\", \"saasy-tracks\"]\n")
	if want := []string{"saasy-steps", "saasy-gotchas", "saasy-tracks"}; !slices.Equal(c.Rules.Off, want) {
		t.Errorf("off = %q, want %q", c.Rules.Off, want)
	}
	raw, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if again := parse(t, string(raw)); !reflect.DeepEqual(again.Rules, c.Rules) {
		t.Errorf("after a round trip: %+v", again.Rules)
	}
	for _, text := range []string{head, head + "[rules]\n", head + "[rules]\noff = []\n"} {
		bare := parse(t, text)
		raw, err := bare.Encode()
		if err != nil || len(bare.Rules.Off) != 0 || strings.Contains(string(raw)[strings.Index(string(raw), "schema_version = 1"):], "[rules]") {
			t.Errorf("a charter that turns nothing off is written with the table: %v\n%s", err, raw)
		}
	}
	all := parse(t, head+"[rules]\noff = [\""+strings.Join(defaultRuleIDs(t), "\", \"")+"\"]\n")
	if len(all.Rules.Off) != 14 || !slices.Contains(all.Rules.Off, "saasy-the-codes-way") {
		t.Errorf("every default rule turned off: %q", all.Rules.Off)
	}
	const key = "[rules] off"
	newer := []string{"a typo", "a rule of a newer saasy", "upgrade saasy on this machine"}
	unknown := func(id string) []string { return append([]string{key, id, "no default rule"}, newer...) }
	for _, c := range []struct {
		row, value string
		says       []string
		// names is whether the refusal names every default rule there is, and
		// unknown whether it is of a name this saasy does not know.
		names, unknown bool
	}{
		{"a safety rule", `off = ["saasy-no-credentials"]`, []string{key, `"saasy-no-credentials"`, "a safety rule", "no charter turns off"}, true, false},
		{"the Builders' safety rule", `off = ["saasy-keep-the-tests"]`, []string{key, `"saasy-keep-the-tests"`, "a safety rule", "no charter turns off"}, true, false},
		{"a name that never was a rule's", `off = ["saasy-steps", "saasy-nothing"]`, unknown(`"saasy-nothing"`), true, true},
		{"a project's own rule", `off = ["plain-words"]`, unknown(`"plain-words"`), true, true},
		{"an empty name", `off = [""]`, unknown(`""`), true, true},
		{"a name given twice", `off = ["saasy-steps", "saasy-lessons", "saasy-steps"]`, []string{key, `"saasy-steps"`, "twice"}, true, false},
		{"an old name given twice", `off = ["saasy-tracks", "saasy-tracks"]`, []string{key, `"saasy-tracks"`, "twice"}, true, false},
		{"another key", `on = ["saasy-steps"]`, []string{File, "keys saasy does not know", "rules.on"}, false, false},
		{"no list", `off = "saasy-steps"`, []string{File, "cannot be read"}, false, false},
	} {
		_, err := Parse([]byte(head + "[rules]\n" + c.value + "\n"))
		if err == nil {
			t.Errorf("%s is taken", c.row)
			continue
		}
		testutil.SaysEach(t, "the refusal of "+c.row, err.Error(), c.says...)
		if c.names {
			testutil.SaysEach(t, "the refusal of "+c.row, err.Error(), defaultRuleIDs(t)...)
		}
		if !c.unknown && strings.Contains(err.Error(), "upgrade saasy") {
			t.Errorf("%s: no other saasy takes it, and the refusal says to upgrade: %v", c.row, err)
		}
	}
}

// rulesWorkspace renders the workspace of a charter whose [rules] off is off
// and whose own architect/AGENTS.md is own, none where it is "", at the
// built-in instructions' version, and returns it with the rules of its
// AGENTS.md after the instructions.
func rulesWorkspace(t *testing.T, own string, off ...string) (workspaceFiles, []string) {
	t.Helper()
	return rulesWorkspaceWith(t, own, nil, off...)
}

// rulesWorkspaceWith is rulesWorkspace with project, the project's own rules
// in force.
func rulesWorkspaceWith(t *testing.T, own string, project []studioindex.Rule, off ...string) (workspaceFiles, []string) {
	t.Helper()
	version, err := templates.InstructionsVersion()
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	before, err := BuiltinInstructions("town")
	if err != nil {
		t.Fatal(err)
	}
	if own != "" {
		files[ArchitectInstructions] = []byte(own)
		before = []byte(own)
	}
	root := filepath.Join(t.TempDir(), ".saasy")
	out, problems := renderWithRules(place{project: "town", home: filepath.Dir(root), root: root}, "tw", Architect{InstructionsVersion: version}, Rules{Off: off}, project, files)
	if len(problems) > 0 {
		t.Fatalf("the workspace does not render: %q", problems)
	}
	after, ok := bytes.CutPrefix(out.instructions, before)
	if !ok {
		t.Fatalf("the instructions are not first and whole:\n%s", out.instructions)
	}
	var written []string
	for _, item := range markdown.Parse(after).TaggedItems() {
		written = append(written, item.Code)
	}
	return out, written
}

// A default rule is not written where [rules] off names it, nor where the
// charter's own file holds its ID in a rule's form: a list item opening with
// its bold title and the ID in a code span in parentheses, at any depth. An ID
// in the file's prose, in a code block, or in a broken form holds nothing, and
// neither does an old ID. A safety rule is written whatever the file holds,
// and an old ID in off turns nothing off and is told with the rule that holds
// its words now. With every default rule off or held, their heading and its
// sentence go with them. The Architect is given neither of the Builders' own
// rules; the default one of them is told where off names it, which turns it
// off for the runs, and never as held, which leaves nothing out there.
func TestADefaultRuleTurnedOffOrHeldIsLeftOut(t *testing.T) {
	all := defaultRulesFor(t, templates.RoleArchitect)
	safety := []string{"saasy-within-the-boundary", "saasy-no-credentials", "saasy-no-record-writes", "saasy-draft-the-charter", "saasy-chiefs-fields", "saasy-chiefs-acts"}
	but := func(ids ...string) []string {
		return slices.DeleteFunc(slices.Clone(all), func(id string) bool { return slices.Contains(ids, id) })
	}
	rule := func(id string) string { return "- **A title** (`" + id + "`). The project's own words.\n" }
	var held strings.Builder
	for _, id := range all[3:] {
		held.WriteString(rule(id))
	}
	for _, c := range []struct {
		row, own string
		off      []string
		written  []string
		want     DefaultRules
	}{
		{"nothing off, no file", "", nil, all, DefaultRules{}},
		{"two off, given in another order", "", []string{"saasy-lessons", "saasy-steps"}, but("saasy-steps", "saasy-lessons"), DefaultRules{Off: []string{"saasy-steps", "saasy-lessons"}}},
		{"one off beside a file", "# Town\n", []string{"saasy-one-home"}, but("saasy-one-home"), DefaultRules{Off: []string{"saasy-one-home"}}},
		{"one held", "# Town\n\n" + rule("saasy-decisions"), nil, but("saasy-decisions"), DefaultRules{Held: []string{"saasy-decisions"}}},
		{"one held in a deeper list, in the other marks", "# Town\n\n- Ours:\n  * __A title__ (`saasy-indexes`) is so.\n", nil, but("saasy-indexes"), DefaultRules{Held: []string{"saasy-indexes"}}},
		{"one off and held", "# Town\n\n" + rule("saasy-steps"), []string{"saasy-steps"}, but("saasy-steps"), DefaultRules{Off: []string{"saasy-steps"}, Held: []string{"saasy-steps"}}},
		{"an ID in prose", "# Town\n\nFollow `saasy-steps`, and **Steps** (`saasy-steps`) too.\n\n- See (`saasy-steps`).\n", nil, all, DefaultRules{}},
		{"an ID in a code block", "# Town\n\n```\n" + rule("saasy-steps") + "```\n", nil, all, DefaultRules{}},
		{"an ID in a broken form", "# Town\n\n- **A title**(`saasy-steps`). Words.\n- **A title**  (`saasy-lessons`). Words.\n- **A title** (saasy-indexes). Words.\n- **A title** (`saasy-one-home` is ours). Words.\n", nil, all, DefaultRules{}},
		{"a safety rule and an old ID in the file", "# Town\n\n" + rule("saasy-no-credentials") + rule("saasy-gotchas"), nil, all, DefaultRules{}},
		{"old IDs in off", "", []string{"saasy-tracks", "saasy-contents-lists", "saasy-gotchas"}, all, DefaultRules{Old: []OldRule{{ID: "saasy-tracks"}, {ID: "saasy-contents-lists", Now: "saasy-indexes"}, {ID: "saasy-gotchas", Now: "saasy-current-text"}}}},
		{"every one off", "", all, nil, DefaultRules{Off: all}},
		{"every one off or held", "# Town\n\n" + held.String(), all[:3], nil, DefaultRules{Off: all[:3], Held: all[3:]}},
		{"the Builders' own off", "", []string{"saasy-the-codes-way"}, all, DefaultRules{Off: []string{"saasy-the-codes-way"}}},
		{"the Builders' own two held", "# Town\n\n" + rule("saasy-the-codes-way") + rule("saasy-keep-the-tests"), nil, all, DefaultRules{}},
		{"every role's off", "", defaultRuleIDs(t), nil, DefaultRules{Off: defaultRuleIDs(t)}},
	} {
		out, written := rulesWorkspace(t, c.own, c.off...)
		if want := slices.Concat(c.written, safety); !slices.Equal(written, want) {
			t.Errorf("%s: the rules written are %q, want %q", c.row, written, want)
		}
		got := out.defaultRules
		if !slices.Equal(got.Off, c.want.Off) || !slices.Equal(got.Held, c.want.Held) || !slices.Equal(got.Old, c.want.Old) || got.Off == nil || got.Held == nil || got.Old == nil {
			t.Errorf("%s: %+v, want %+v, and no list missing", c.row, got, c.want)
		}
		heading, opening := slices.Contains(headings(string(out.instructions)), defaultHeading), strings.Contains(string(out.instructions), "These are saasy's default rules")
		if there := len(c.written) > 0; heading != there || opening != there {
			t.Errorf("%s: the default rules' heading is there: %v, and their opening: %v\n%s", c.row, heading, opening, out.instructions)
		}
		if strings.Contains(string(out.instructions), "\n\n\n") {
			t.Errorf("%s: two blank lines are left where rules were taken out:\n%s", c.row, out.instructions)
		}
		if !slices.Equal(headings(string(out.safety)), []string{safetyHeading}) || !bytes.HasSuffix(out.instructions, out.safety) {
			t.Errorf("%s: the safety rules a subagent is given are not those the file ends with", c.row)
		}
	}
}

// The help of `charter status` says that the default rules go to the Architect
// and to each Builder's run, that one off names is off for both, and that one
// the charter's own file holds is left out for the Architect alone.
func TestTheStatusHelpSaysWhomTheDefaultRulesAreGivenTo(t *testing.T) {
	help := strings.Join(strings.Fields(newStatusCmd(&cli.Output{}).Long), " ")
	testutil.SaysEach(t, "the help", help, "gives its default rules to the Architect", "and to each Builder's run", "the ones written for it", "off turns off is off for both",
		"left out of the Architect's file alone")
}

// A finished AGENTS.md of 32,768 bytes, which Codex reads whole, is warned of
// nothing, and one a byte longer is warned of by its size and the limit, and
// refused nothing: what is measured is the whole file, saasy's rules and the
// notice in it.
func TestAFinishedInstructionsFilePastWhatCodexReadsIsWarnedOf(t *testing.T) {
	const limit = 32768
	root := filepath.Join(t.TempDir(), ".saasy")
	where := place{project: "town", home: filepath.Dir(root), root: root}
	of := func(own string) workspaceFiles {
		t.Helper()
		out, problems := renderWorkspace(where, "tw", Architect{}, Rules{}, map[string][]byte{ArchitectInstructions: []byte(own)})
		if len(problems) > 0 {
			t.Fatalf("refused: %q", problems)
		}
		return out
	}
	short := of("# Town\n")
	if !slices.Contains(headings(string(short.instructions)), noticeHeading) || short.sizeWarning != "" {
		t.Fatalf("a short file with a notice: warned %q", short.sizeWarning)
	}
	pad := strings.Repeat("a", limit-len(short.instructions))
	at, past := of("# Town"+pad+"\n"), of("# Town"+pad+"a\n")
	if len(at.instructions) != limit || at.sizeWarning != "" {
		t.Errorf("a file of %d bytes: warned %q", len(at.instructions), at.sizeWarning)
	}
	if len(past.instructions) != limit+1 {
		t.Fatalf("the setup: a file of %d bytes, want %d", len(past.instructions), limit+1)
	}
	testutil.SaysEach(t, "the warning", past.sizeWarning, "the workspace's AGENTS.md", "32769 bytes", "32768", "Codex reads no more", "safety rules stand near the end")
	// saasy's own text, whole, is well within it.
	if out, problems := renderWorkspace(where, "tw", Architect{}, Rules{}, nil); len(problems) > 0 || out.sizeWarning != "" {
		t.Errorf("the built-in instructions and rules, %d bytes: %q, %q", len(out.instructions), problems, out.sizeWarning)
	}
}

// The warning of a long AGENTS.md offers only what shortens it: the charter's
// own file where there is one; the studio's file of the project's rules where
// one of them is written, and not where the charter's file holds each or none
// is the Architect's; turning a default rule off where saasy still writes one,
// and not where every one is off or held; and, where the charter's file holds
// one, taking it out of there, by its ID, since turning it off leaves it. The
// rules are the Architect's: a Builders' own is in no workspace, so turning it
// off is never offered.
func TestTheSizeWarningOffersOnlyWhatShortensTheFile(t *testing.T) {
	all := defaultRulesFor(t, templates.RoleArchitect)
	long := "# Town\n\n" + strings.Repeat("A line of the project's own words.\n", 1000)
	// ours is a rule of the project's for role, long enough to pass the limit
	// where the instructions are saasy's own.
	ours := func(role string) []studioindex.Rule {
		return []studioindex.Rule{{ID: "town-words", Roles: []string{role}, Text: "- **Words** (`town-words`).\n" + strings.Repeat("  A line of the rule's.\n", 1500)}}
	}
	rules := func(ids ...string) string {
		var b strings.Builder
		for _, id := range ids {
			b.WriteString("- **A title** (`" + id + "`). The project's own words.\n")
		}
		return b.String()
	}
	for _, c := range []struct {
		row, own string
		off      []string
		project  []studioindex.Rule
		turnOff  bool
		held     []string
		// studio is whether the studio's file of the project's rules is
		// offered.
		studio bool
	}{
		{"every rule written", long, nil, nil, true, nil, false},
		{"some off", long, all[:3], nil, true, nil, false},
		{"every one off", long, all, nil, false, nil, false},
		{"one held, the others written", long + "\n" + rules(all[1]), nil, nil, true, all[1:2], false},
		{"one held, the others off", long + "\n" + rules(all[0]), all[1:], nil, false, all[:1], false},
		{"every one held", long + "\n" + rules(all...), nil, nil, false, all, false},
		{"a rule of the project's written", long, all, ours(templates.RoleArchitect), false, nil, true},
		{"a rule of the project's written, a default one held", long + "\n" + rules(all[1]), nil, ours(templates.RoleArchitect), true, all[1:2], true},
		{"a rule of the project's held", long + "\n" + rules("town-words"), nil, ours(templates.RoleArchitect), true, nil, false},
		{"a rule of the project's for another role", long, nil, ours(templates.RoleBuilder), true, nil, false},
		{"a rule of the project's and no own file", "", nil, ours(templates.RoleArchitect), true, nil, true},
		{"a rule of the project's alone", "", all, ours(templates.RoleArchitect), false, nil, true},
		{"a Builders' rule in the charter's own file", long + "\n" + rules("saasy-the-codes-way"), all, nil, false, nil, false},
	} {
		out, _ := rulesWorkspaceWith(t, c.own, c.project, c.off...)
		testutil.SaysEach(t, c.row, out.sizeWarning, "past 32768")
		if got := strings.Contains(out.sizeWarning, "Shorten the charter's "+ArchitectInstructions); got != (c.own != "") {
			t.Errorf("%s: shortening the charter's own file is offered: %v\n%s", c.row, got, out.sizeWarning)
		}
		// It opens the sentence where the charter has no file of its own.
		shorten := "shorten"
		if c.own == "" {
			shorten = "Shorten"
		}
		if got := strings.Contains(out.sizeWarning, shorten+" the studio's rules/project.md"); got != c.studio {
			t.Errorf("%s: shortening the project's rules is offered: %v\n%s", c.row, got, out.sizeWarning)
		}
		if got := strings.Contains(out.sizeWarning, "turn off a default rule that saasy still writes"); got != c.turnOff {
			t.Errorf("%s: turning a rule off is offered: %v\n%s", c.row, got, out.sizeWarning)
		}
		// Each offer to turn one off says that the runs lose it too.
		if got := strings.Contains(out.sizeWarning, "turns it off for each Builder's run too"); got != c.turnOff {
			t.Errorf("%s: turning a rule off is said to reach each Builder's run: %v\n%s", c.row, got, out.sizeWarning)
		}
		if got := strings.Contains(out.sizeWarning, "then off for each Builder's run as well"); got != (len(c.held) > 0) {
			t.Errorf("%s: turning off a rule taken out of the file is said to reach each Builder's run: %v\n%s", c.row, got, out.sizeWarning)
		}
		if got := strings.Contains(out.sizeWarning, "taking the rule out of the file"); got != (len(c.held) > 0) {
			t.Errorf("%s: taking a rule out of the file is offered: %v\n%s", c.row, got, out.sizeWarning)
		}
		// The file that holds the rules is named where they are: the studio's
		// may be the one named before it.
		if len(c.held) > 0 {
			testutil.SaysEach(t, c.row, out.sizeWarning, "charter's "+ArchitectInstructions+" holds "+c.held[0])
		}
		for _, id := range defaultRuleIDs(t) {
			if strings.Contains(out.sizeWarning, id) != slices.Contains(c.held, id) {
				t.Errorf("%s: the warning names the rules the file holds, %q, and no other:\n%s", c.row, c.held, out.sizeWarning)
				break
			}
		}
	}
}

// What a command says to do about an old ID in off is something that changes
// what is written: naming the rule that holds its words now, where that rule
// is written, and only taking the old ID out where that rule is off already,
// where the charter's own file holds it, or where no rule holds the words.
func TestAnOldIDsMendIsOneThatChangesSomething(t *testing.T) {
	moved, retired := OldRule{ID: "saasy-gotchas", Now: "saasy-current-text"}, OldRule{ID: "saasy-tracks"}
	for _, c := range []struct {
		row   string
		rules DefaultRules
		old   OldRule
		says  []string
		name  bool
	}{
		{"its rule is written", DefaultRules{Off: []string{"saasy-steps"}, Held: []string{"saasy-lessons"}}, moved, []string{moved.Now, "take this one out"}, true},
		{"its rule is off", DefaultRules{Off: []string{moved.Now}}, moved, []string{moved.Now, "turned off too", "Take this one out"}, false},
		{"the charter's file holds its rule", DefaultRules{Held: []string{moved.Now}}, moved, []string{moved.Now, ArchitectInstructions, "Take this one out"}, false},
		{"no rule holds its words", DefaultRules{}, retired, []string{"no rule any more", "Take it out"}, false},
	} {
		said := c.rules.mend(c.old)
		testutil.SaysEach(t, c.row, said, c.says...)
		if got := strings.Contains(said, "Name that one"); got != c.name {
			t.Errorf("%s: naming the rule is offered: %v: %s", c.row, got, said)
		}
	}
}

// The two old IDs that were a project's rules before their words were saasy's
// open with no saasy-. A charter that names either in off is taken: the ID
// turns nothing off, and the warning names the rule that holds its words now.
func TestAnOldIDThatWasAProjectsRuleIsTakenAndToldItsRule(t *testing.T) {
	for id, now := range map[string]string{"what-it-reverses": "saasy-decisions", "the-codes-way": "saasy-the-codes-way"} {
		c := parse(t, head+"[rules]\noff = [\""+id+"\"]\n")
		if !slices.Equal(c.Rules.Off, []string{id}) {
			t.Errorf("off = %q, want %s", c.Rules.Off, id)
		}
		rules, err := defaultRulesOf(c.Rules, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(rules.Off) != 0 || !slices.Equal(rules.Old, []OldRule{{ID: id, Now: now}}) {
			t.Errorf("%s turns off %q, and is told as %+v", id, rules.Off, rules.Old)
		}
		notes, warnings := rulesSaid(rules, ProjectRules{}, "")
		if len(notes) != 0 || len(warnings) != 1 {
			t.Fatalf("%s: %q, %q; want one warning", id, notes, warnings)
		}
		testutil.SaysEach(t, id, warnings[0], "names "+id, "a project's", "turns nothing off", "in "+now+" now")
	}
}

// `charter status`, and `init`, `sync`, and `apply` through printWorkspace,
// say in the same words each default rule turned off, each the charter's own
// file holds, each of the project's own rules that file holds, each old ID in
// off with the rule that holds its words now where one does, and the size's
// warning; and nothing of any where there is none. --json carries each,
// status's in its own fields and the others' in the workspace's.
func TestTheCommandsSayWhichDefaultRulesAreLeftOut(t *testing.T) {
	rules := DefaultRules{Off: []string{"saasy-steps", "saasy-lessons"}, Held: []string{"saasy-decisions"}, Old: []OldRule{{ID: "saasy-gotchas", Now: "saasy-current-text"}, {ID: "saasy-tracks"}}}
	ours := ProjectRules{Held: []string{"town-words", "town-hours"}}
	size := sizeWarning(40000, shortens{own: true, project: true, defaults: true}, rules.Held)
	none, noneOurs := DefaultRules{Off: []string{}, Held: []string{}, Old: []OldRule{}}, ProjectRules{Held: []string{}}
	shown := func(col cli.Palette, rules DefaultRules, ours ProjectRules, size string) map[string]string {
		var status, wrote strings.Builder
		printStatus(&status, col, Status{Charter: "/c", DefaultRules: &rules, ProjectRules: &ours, SizeWarning: size})
		printWorkspace(&wrote, col, &WorkspaceResult{Written: []string{"/w/AGENTS.md"}, DefaultRules: rules, ProjectRules: ours, SizeWarning: size})
		return map[string]string{"status": status.String(), "a writing command": wrote.String()}
	}
	// A rule held is left out of the workspace's file and of no run.
	alone := []string{"the workspace's AGENTS.md", "in that file alone", "each Builder's run is still given its own"}
	for name, text := range shown(cli.Palette{}, rules, ours, size) {
		var said []string
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "note:") || strings.Contains(line, "warning:") {
				said = append(said, line)
			}
		}
		if len(said) != 6 {
			t.Fatalf("%s says %d lines, want 6:\n%s", name, len(said), text)
		}
		for i, line := range []struct {
			mark string
			says []string
		}{
			{"note:", []string{File, "[rules] off", "turns off 2", "does not write them", "for the Architect or for a Builder's run", "saasy-steps", "saasy-lessons"}},
			{"note:", append([]string{ArchitectInstructions, "holds 1", "by ID", "a second time", "saasy-decisions"}, alone...)},
			{"note:", append([]string{ArchitectInstructions, "holds 2", "the project's own rules", "rules/project.md", "by ID", "a second time", "town-words", "town-hours"}, alone...)},
			{"warning:", []string{File, "[rules] off", "saasy-gotchas", "an older saasy's", "turns nothing off", "saasy-current-text"}},
			{"warning:", []string{File, "[rules] off", "saasy-tracks", "an older saasy's", "turns nothing off", "no rule any more"}},
			{"warning:", []string{size}},
		} {
			if !strings.HasPrefix(strings.TrimSpace(said[i]), line.mark) {
				t.Errorf("%s: line %d is not marked %s %q", name, i+1, line.mark, said[i])
			}
			testutil.SaysEach(t, fmt.Sprintf("%s: line %d", name, i+1), said[i], line.says...)
		}
	}
	for name, text := range shown(cli.Palette{On: true}, rules, ours, size) {
		if on := (cli.Palette{On: true}); strings.Count(text, on.Yellow("warning:")) != 3 || strings.Count(text, on.Dim("note:")) != 3 {
			t.Errorf("%s: the notes and the warnings are not colored as such:\n%q", name, text)
		}
	}
	for name, text := range shown(cli.Palette{}, none, noneOurs, "") {
		if strings.Contains(text, "rule") || strings.Contains(text, "warning:") || strings.Contains(text, "note:") {
			t.Errorf("%s says something where nothing is left out:\n%s", name, text)
		}
	}
	// fields are v's --json, read back by its keys as another program does.
	fields := func(v any) map[string]any {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	want := map[string]any{
		"off":  []any{"saasy-steps", "saasy-lessons"},
		"held": []any{"saasy-decisions"},
		"old":  []any{map[string]any{"id": "saasy-gotchas", "now": "saasy-current-text"}, map[string]any{"id": "saasy-tracks"}},
	}
	for name, v := range map[string]any{"status": Status{DefaultRules: &rules, ProjectRules: &ours, SizeWarning: size}, "a writing command": WorkspaceResult{DefaultRules: rules, ProjectRules: ours, SizeWarning: size}} {
		got := fields(v)
		if !reflect.DeepEqual(got["default_rules"], want) {
			t.Errorf("--json of %s: default_rules is %v, want %v", name, got["default_rules"], want)
		}
		if want := (map[string]any{"held": []any{"town-words", "town-hours"}}); !reflect.DeepEqual(got["project_rules"], want) {
			t.Errorf("--json of %s: project_rules is %v, want %v", name, got["project_rules"], want)
		}
		if got["size_warning"] != size {
			t.Errorf("--json of %s: size_warning is %v, want %q", name, got["size_warning"], size)
		}
	}
	// Of the project's rules the render itself gives an empty list, never none:
	// what the commands carry is its own.
	out, _ := rulesWorkspace(t, "# Town\n")
	got := fields(WorkspaceResult{DefaultRules: none, ProjectRules: out.projectRules})
	if empty := (map[string]any{"off": []any{}, "held": []any{}, "old": []any{}}); !reflect.DeepEqual(got["default_rules"], empty) {
		t.Errorf("--json with nothing left out: default_rules is %v, want three empty lists", got["default_rules"])
	}
	if empty := (map[string]any{"held": []any{}}); !reflect.DeepEqual(got["project_rules"], empty) {
		t.Errorf("--json with nothing left out: project_rules is %v, want an empty list", got["project_rules"])
	}
	if warned, there := got["size_warning"]; there {
		t.Errorf("--json with nothing to warn of: size_warning is %v", warned)
	}
}
