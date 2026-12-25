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
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/studioindex"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// withBuiltin has the built-in instructions at version v for the test, the
// text kept of each version below it the current one with a line of its own.
func withBuiltin(t *testing.T, v int) {
	t.Helper()
	version, kept := builtinVersion, keptText
	t.Cleanup(func() { builtinVersion, keptText = version, kept })
	builtinVersion = func() (int, error) { return v, nil }
	keptText = func(n int) ([]byte, error) {
		if n < 1 || n >= v {
			return nil, fmt.Errorf("no text of version %d", n)
		}
		now, err := BuiltinInstructions(keptProject)
		return bytes.Replace(now, []byte("## Roles\n"), []byte(fmt.Sprintf("## Roles\n\nA line of version %d.\n", n)), 1), err
	}
}

// The newest text kept is the current one, rendered for the stated inputs
// alone: the project named example and the studio's layout from config.
func TestTheNewestKeptInstructionsAreTheCurrentRender(t *testing.T) {
	version, err := templates.InstructionsVersion()
	if err != nil {
		t.Fatal(err)
	}
	kept, err := templates.KeptInstructions(version)
	if err != nil {
		t.Fatal(err)
	}
	now, err := BuiltinInstructions(keptProject)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(kept, now) {
		t.Errorf("version %d's kept text is not the current render; the change, from the kept text to the render:\n%s", version, strings.Join(marked(kept, now), "\n"))
	}
}

// saasy's own rules' IDs are each safety rule's and each default rule's, in
// their texts' order, then the old ones: each current one written in the
// template's own text, none inside a template action, so that the render's IDs
// are the text's; the instructions hold none; each is in a rule ID's form, a
// current one opening with saasy-, and an old one too but the two that were a
// project's rules; and none is given twice.
func TestSaasysOwnRuleIDsAreReadFromBothTexts(t *testing.T) {
	ids, err := BuiltinRules()
	if err != nil {
		t.Fatal(err)
	}
	var written []string
	for _, name := range []string{templates.InstructionsFile, templates.SafetyFile, templates.DefaultRulesFile} {
		raw, _, err := templates.Read(templates.Set{}, name)
		if err != nil {
			t.Fatal(err)
		}
		items := markdown.Parse(raw).TaggedItems()
		if (len(items) == 0) != (name == templates.InstructionsFile) {
			t.Errorf("%s holds %d rules", name, len(items))
		}
		for _, item := range items {
			written = append(written, item.Code)
		}
	}
	projects := []string{"what-it-reverses", "the-codes-way"}
	old := []string{projects[0], "saasy-gotchas", "saasy-contents-lists", projects[1], "saasy-tracks", "saasy-plan", "saasy-bugs-and-upkeep", "saasy-by-kind", "saasy-project-rules", "saasy-names", "saasy-ticket-body", "saasy-size-limits"}
	if len(written) != 21 || !slices.Equal(ids, slices.Concat(written, old)) {
		t.Errorf("saasy's rules are %q; the templates' own text writes %q, and the old IDs are %q", ids, written, old)
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if !studioindex.IsTrackID(id) || strings.HasPrefix(id, templates.RulePrefix) == slices.Contains(projects, id) || seen[id] {
			t.Errorf("saasy's rule %q is not in a rule ID's form with saasy's prefix, which the two that were a project's lack, or is given twice", id)
		}
		seen[id] = true
	}
	// No rule of the project's takes one, the Builders' own two among them.
	for _, id := range []string{"saasy-within-the-boundary", "saasy-check-the-studio", "saasy-keep-the-tests", "saasy-the-codes-way"} {
		if !slices.Contains(ids, id) {
			t.Errorf("saasy's rules lack %s: %q", id, ids)
		}
	}
}

// Neither the built-in instructions nor the default rules spell a name of
// the studio's layout as a path: each comes from config, and what is rendered
// names each, every name the layout gives among them.
func TestTheBuiltInSpellsNoStudioFolder(t *testing.T) {
	texts := map[string]string{}
	for _, name := range []string{templates.InstructionsFile, templates.DefaultRulesFile} {
		raw, _, err := templates.Read(templates.Set{}, name)
		if err != nil {
			t.Fatal(err)
		}
		texts[name] = string(raw)
	}
	instructions, err := BuiltinInstructions("town")
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := templates.DefaultRules(templates.RoleArchitect, studioLayout(), nil)
	if err != nil {
		t.Fatal(err)
	}
	rendered := string(instructions) + string(defaults)
	names := map[string]string{}
	var walk func(at string, v reflect.Value)
	walk = func(at string, v reflect.Value) {
		for i := range v.NumField() {
			field := at + v.Type().Field(i).Name
			if v.Field(i).Kind() == reflect.Struct {
				walk(field+".", v.Field(i))
				continue
			}
			names[field] = v.Field(i).String()
		}
	}
	walk("", reflect.ValueOf(studioLayout()))
	if len(names) < 20 {
		t.Fatalf("the layout gives %d names: %q", len(names), names)
	}
	for field, p := range names {
		if p == "" || !strings.Contains(rendered, "`studio/"+p) && !strings.Contains(rendered, "`"+p) {
			t.Errorf("no text names the layout's %s, %q", field, p)
		}
		for _, part := range strings.Split(p, "/") {
			for _, spelled := range []string{"/" + part, part + "/", "`" + part} {
				for name, raw := range texts {
					if strings.Contains(raw, spelled) {
						t.Errorf("%s spells %q", name, spelled)
					}
				}
			}
		}
	}
	// The names inside the blueprints folder are its own folders' and files',
	// as config gives them from the studio's top.
	in := studioLayout().InBlueprints
	for name, whole := range map[string]string{in.Domain: config.StudioDomainDir, in.Decisions: config.StudioDecisionsDir, in.Gotchas: config.StudioGotchasFile} {
		if config.StudioBlueprintsDir+"/"+name != whole {
			t.Errorf("the blueprints folder's %s is not %s", name, whole)
		}
	}
	if in.Specs != config.StudioSpecsDir {
		t.Errorf("the specs' folder is %s, want %s", in.Specs, config.StudioSpecsDir)
	}
	// The project's rules and its criteria stand at the studio's top.
	at := studioLayout()
	if at.Rules != config.StudioRulesDir || at.RulesFile != config.StudioRulesFile || at.RuleRoles != config.StudioRuleRolesFile || at.Criteria != config.StudioCriteriaDir {
		t.Errorf("the layout gives the rules %q, %q, and %q, and the criteria %q", at.Rules, at.RulesFile, at.RuleRoles, at.Criteria)
	}
}

// The workspace's instructions are the instructions, the built-in ones or the
// charter's own bytes whole; then the default rules; then the project's own
// rules for the Architect, where there are any; then the safety rules,
// rendered with the machine's paths; then, where the charter's own follow a
// version below the built-in's, the notice: none for the built-in ones, a key
// with no own file beside it, a key at the built-in's, or one above it.
// Neither the rules nor the instructions are taken from the charter's
// templates, which may hold none of them; and no tier bounds the charter's
// file, so one past 100 lines renders whole.
func TestTheSafetyPartAndTheNoticeFollowTheInstructions(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".saasy")
	where := place{project: "town", home: filepath.Dir(root), root: root}
	arch := Architect{Model: "claude-opus-5-5", Effort: "xhigh"}
	data, err := architectData(where, "tw", arch)
	if err != nil {
		t.Fatal(err)
	}
	safety, err := templates.Safety(templates.RoleArchitect, data)
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := templates.DefaultRules(templates.RoleArchitect, studioLayout(), nil)
	if err != nil {
		t.Fatal(err)
	}
	rules := string(defaults) + "\n" + string(safety)
	if got := headings(rules); !slices.Equal(got, []string{defaultHeading, safetyHeading}) {
		t.Fatalf("the rules stand under %q:\n%s", got, rules)
	}
	builtin, err := BuiltinInstructions("town")
	if err != nil {
		t.Fatal(err)
	}
	version, err := templates.InstructionsVersion()
	if err != nil {
		t.Fatal(err)
	}
	own := "# Town\n\nThe project's own instructions.\n"
	notice := func(from, to int) string {
		return InstructionsStanding{Builtin: to, Own: true, Version: from, Waiting: true}.notice()
	}
	render := func(arch Architect, files map[string][]byte) string {
		t.Helper()
		out, problems := renderWorkspace(where, "tw", arch, Rules{}, files)
		if len(problems) > 0 {
			t.Fatalf("the workspace does not render: %q", problems)
		}
		return string(out.instructions)
	}
	keyed := func(v int) Architect { a := arch; a.InstructionsVersion = v; return a }
	ownFile := map[string][]byte{ArchitectInstructions: []byte(own)}
	for _, c := range []struct {
		name  string
		arch  Architect
		files map[string][]byte
		want  string
	}{
		{"the built-in", arch, nil, string(builtin) + "\n" + rules},
		{"a key with no own file", keyed(7), nil, string(builtin) + "\n" + rules},
		{"an own file with no key", arch, ownFile, own + "\n" + rules + "\n" + notice(0, version)},
		{"an own file following version 2", keyed(2), ownFile, own + "\n" + rules + "\n" + notice(2, version)},
		{"an own file at the built-in's version", keyed(version), ownFile, own + "\n" + rules},
		{"an own file ahead of the built-in", keyed(version + 1), ownFile, own + "\n" + rules},
		{"an own file with no last line break", arch, map[string][]byte{ArchitectInstructions: []byte("# Town")}, "# Town\n\n" + rules + "\n" + notice(0, version)},
	} {
		if got := render(c.arch, c.files); got != c.want {
			t.Errorf("%s: the workspace's instructions are\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
	// The project's rules stand between the two parts of saasy's, whichever
	// the instructions are, and the notice stays last.
	project := []studioindex.Rule{{ID: "town-words", Roles: []string{templates.RoleArchitect}, Text: "- **Words** (`town-words`). Plain ones.\n"}}
	for name, c := range map[string]struct {
		files map[string][]byte
		want  []string
	}{
		"the built-in": {nil, []string{defaultHeading, projectHeading, safetyHeading}},
		"an own file":  {ownFile, []string{"Town", defaultHeading, projectHeading, safetyHeading, noticeHeading}},
	} {
		out, problems := renderWithRules(where, "tw", arch, Rules{}, project, c.files)
		if len(problems) > 0 {
			t.Fatalf("%s: the workspace does not render: %q", name, problems)
		}
		if got := headings(string(out.instructions)); !slices.Equal(got[len(got)-len(c.want):], c.want) {
			t.Errorf("%s, with a rule of the project's: the headings are %q, and end otherwise than %q", name, got, c.want)
		}
	}
	// A newer built-in: the notice names both versions.
	newer := version + 1
	behind := newer - 2
	withBuiltin(t, newer)
	if got := render(keyed(behind), ownFile); got != own+"\n"+rules+"\n"+notice(behind, newer) ||
		!strings.Contains(got, fmt.Sprintf("at version %d", newer)) || !strings.Contains(got, fmt.Sprintf("follow version %d", behind)) {
		t.Errorf("an own file two versions behind:\n%s", got)
	}
	if got := render(keyed(newer), ownFile); got != own+"\n"+rules {
		t.Errorf("an own file brought up:\n%s", got)
	}
	withBuiltin(t, 1)
	// The charter's templates hold none of them, and a Set given them is not
	// read for any.
	overridden := map[string][]byte{}
	for _, name := range []string{templates.SafetyFile, templates.DefaultRulesFile, templates.RolesFile, templates.InstructionsFile} {
		if mayHold(TemplatesDir + name) {
			t.Errorf("a charter may hold %s%s", TemplatesDir, name)
		}
		overridden[name] = []byte("# Nothing\n")
	}
	ch := &Charter{Project: "town", TicketPrefix: "tw", Architect: arch, Templates: templates.With(overridden), where: where}
	out, problems, err := ch.render(t.Context())
	if err != nil || len(problems) > 0 || string(out.instructions) != string(builtin)+"\n"+rules {
		t.Errorf("the Set's texts were taken: %q, %v\n%s", problems, err, out.instructions)
	}
	// No tier bounds the charter's file: past 100 lines it is taken whole.
	for _, lines := range []int{100, 101, 400} {
		long := strings.Repeat("A line.\n", lines)
		if got := render(arch, map[string][]byte{ArchitectInstructions: []byte(long)}); !strings.HasPrefix(got, long+"\n"+rules) {
			t.Errorf("a file of %d lines:\n%s", lines, got)
		}
	}
}

// The notice says the two versions, that every machine runs this saasy
// before the key is raised, and why: an older one takes the raised key, which
// it never refuses, and writes none of the rules that left the instructions.
// It says the command that prints the change, the draft that merges it and
// raises the key, and the draft that declines it.
func TestTheNoticeSaysHowToTakeOrDeclineTheChange(t *testing.T) {
	notice := InstructionsStanding{Builtin: 4, Own: true, Version: 2, Waiting: true}.notice()
	testutil.SaysEach(t, "the notice", strings.Join(strings.Fields(notice), " "),
		"built-in Architect instructions are at version 4", "the charter's architect/AGENTS.md", "follow version 2", "`[architect] instructions_version`", "0 where it names none",
		"Every machine of the project runs this saasy before the key is raised", "an older one takes the raised key", "does not write the rules that have left the instructions",
		"run `saasy charter status --instructions`", "which prints it", "draft into `charter-draft/`", "with that change merged in", "keeping what the project changed", "`charter.toml` with the key raised to 4",
		"hand the draft to the Chief", "To decline it", "raises the key alone", "until the key reaches 4")
	if strings.Contains(notice, "refuses") {
		t.Errorf("no saasy refuses a version of the key, and the notice says one does:\n%s", notice)
	}
	for _, st := range []InstructionsStanding{{Builtin: 1}, {Builtin: 1, Own: true, Version: 1}, {Builtin: 1, Own: true, Version: 2, Ahead: true}} {
		if got := st.notice(); got != "" {
			t.Errorf("%+v has a notice: %q", st, got)
		}
	}
}

// The standing is the charter's version against the built-in's: no own
// file follows the built-in and ignores the key; an own file with no key is
// at version 0, below which an update waits; one above is ahead.
func TestTheStandingComparesTheVersions(t *testing.T) {
	withBuiltin(t, 2)
	for _, c := range []struct {
		own  bool
		key  int
		want InstructionsStanding
	}{
		{false, 0, InstructionsStanding{Builtin: 2}},
		{false, 5, InstructionsStanding{Builtin: 2}},
		{true, 0, InstructionsStanding{Builtin: 2, Own: true, Version: 0, Waiting: true}},
		{true, 1, InstructionsStanding{Builtin: 2, Own: true, Version: 1, Waiting: true}},
		{true, 2, InstructionsStanding{Builtin: 2, Own: true, Version: 2}},
		{true, 3, InstructionsStanding{Builtin: 2, Own: true, Version: 3, Ahead: true}},
	} {
		got, err := standingOf(c.own, Architect{InstructionsVersion: c.key})
		if err != nil || got != c.want {
			t.Errorf("own %v, key %d: %+v, %v; want %+v", c.own, c.key, got, err, c.want)
		}
	}
}

// [architect]'s instructions_version is read as a whole number, written back
// as it was read and left out at 0, and refused when it is negative or not
// a whole number; the header names it, and says how a Builder is named, one
// kept for shadowing among them, and the length every name is held to, and
// lists the key that keeps one so. It names the [rules] table and its key too,
// and says what saasy writes after the charter's own instructions, in order.
func TestTheInstructionsVersionIsReadFromTheArchitectsTable(t *testing.T) {
	arch := "[architect]\nmodel = \"claude-opus-5-5\"\neffort = \"xhigh\"\n"
	c := parse(t, headBare+arch+"instructions_version = 3\n")
	if c.Architect.InstructionsVersion != 3 {
		t.Errorf("instructions_version = %d", c.Architect.InstructionsVersion)
	}
	raw, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if again := parse(t, string(raw)); again.Architect.InstructionsVersion != 3 {
		t.Errorf("after a round trip: %+v", again.Architect)
	}
	if bare, _ := parse(t, headBare+arch).Encode(); strings.Contains(string(bare)[strings.Index(string(bare), "schema_version = 1"):], "instructions_version") {
		t.Errorf("a charter with no key is written with one:\n%s", bare)
	}
	for value, want := range map[string]string{
		"-1":    "[architect] instructions_version is -1; it is a whole number of 0 or more",
		`"3"`:   "instructions_version",
		"1.5":   "instructions_version",
		"[1]":   "instructions_version",
		"true":  "instructions_version",
		"1e999": "instructions_version",
	} {
		if _, err := Parse([]byte(headBare + arch + "instructions_version = " + value + "\n")); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("instructions_version = %s: %v; want an error saying %q", value, err, want)
		}
	}
	text := string(raw)
	for _, says := range []string{
		"#   instructions_version = 1     # the version of saasy's built-in\n#                                # instructions architect/AGENTS.md was made\n#                                # from or last brought up to; 0 when left\n#                                # out, and ignored without that file\n",
		"# [builders.<name>]              # unique within the project, and named\n#                                # <repository>-<harness>, as\n#                                # example-claudecode: the harness as\n#                                # harness below writes it, never its model,\n#                                # effort, or provider. A second Builder of\n#                                # one harness on one repository takes one\n#                                # word more. A Builder kept for shadowing\n",
		"#                                # word more. A Builder kept for shadowing\n#                                # is named <repository>-<harness>-shadow-<N>,\n#                                # as example-claudecode-shadow-1, and\n#                                # carries shadow = true: N counts from 1 on\n#                                # its repository and harness and is never\n#                                # used again there, since its records and\n#                                # branches keep its name. A Builder's whole\n#                                # name, in every form, is at most 32\n#                                # characters, its <repository> part\n#                                # shortened where the whole would pass them.\n#   remote = ",
		"#   kind = \"code\" | \"integration\" | \"contracts\"\n#   shadow = true                # shadows alone: no task, limits, or caps\n",
	} {
		if !strings.Contains(text, says) {
			t.Errorf("the header does not say %q", says)
		}
	}
	testutil.SaysEach(t, "the header", strings.Join(strings.Fields(strings.ReplaceAll(text, "#", " ")), " "),
		"[rules] optional", "saasy's default rules", "gives to the Architect, in its AGENTS.md", "and to each Builder's run", `off = ["saasy-steps"] the default rules turned off`, "for both", "each by its ID", "each once", "a safety rule is never turned off",
		"replaces saasy's built-in instructions whole", "After the charter's own instructions saasy writes its default rules", "but those that off above names", "those the file itself holds by their IDs",
		"then its safety rules", "whatever the charter says", "then a notice", "where the built-in's version is above instructions_version", "`saasy charter status --instructions` prints saasy's change since")
}

// The change from version 1, whose text held 23 of saasy's rules, is printed
// whole as it really is: the lines only version 1 has and those both have are
// its kept text, and the lines both have and those only the current one has
// are the current text. Every rule is among the lines that go, and none among
// the others; and one line above the change says how many go and why. A change
// from a text that held no rule has no such line. --json carries the rules'
// IDs.
func TestTheChangeFromVersion1ShowsItsRulesAsGone(t *testing.T) {
	was, err := templates.KeptInstructions(1)
	if err != nil {
		t.Fatal(err)
	}
	now, err := BuiltinInstructions(keptProject)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := changeOf("town", true, Architect{InstructionsVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	var older, newer, gone, left strings.Builder
	for _, line := range ch.Change {
		mark, text := line[:len(markShared)], line[len(markShared):]+"\n"
		if mark != markCome {
			older.WriteString(text)
		}
		if mark != markGone {
			newer.WriteString(text)
			left.WriteString(text)
		} else {
			gone.WriteString(text)
		}
	}
	if older.String() != string(was) || newer.String() != string(now) {
		t.Errorf("the change is not the two texts whole:\n%s", strings.Join(ch.Change, "\n"))
	}
	var rules []string
	for _, item := range markdown.Parse([]byte(gone.String())).TaggedItems() {
		rules = append(rules, item.Code)
	}
	if len(rules) != 23 || !slices.Equal(ch.RulesGone, rules) || len(markdown.Parse([]byte(left.String())).TaggedItems()) != 0 {
		t.Errorf("the rules said to be gone are %q, and the lines that go hold %q", ch.RulesGone, rules)
	}

	// above is what is printed above the change's first line.
	above := func(ch InstructionsChange) []string {
		t.Helper()
		var out bytes.Buffer
		printInstructionsChange(&out, cli.Palette{}, ch)
		before, ok := strings.CutSuffix(out.String(), "\n\n"+strings.Join(ch.Change, "\n")+"\n")
		if !ok {
			t.Fatalf("the change is not printed last and whole:\n%s", out.String())
		}
		return strings.Split(before, "\n")
	}
	said := above(ch)
	testutil.SaysEach(t, "the line above the change", said[len(said)-1], "version 1's text held 23 of saasy's rules", "show as gone", "saasy writes its rules itself now", "after any instructions")
	raw, err := json.Marshal(ch)
	var got struct {
		Gone []string `json:"rules_gone"`
	}
	if err != nil || json.Unmarshal(raw, &got) != nil || !slices.Equal(got.Gone, rules) {
		t.Errorf("--json's rules_gone is %q, %v", got.Gone, err)
	}

	withBuiltin(t, 9)
	none, err := changeOf("town", true, Architect{InstructionsVersion: 8})
	if err != nil {
		t.Fatal(err)
	}
	if lines := above(none); len(none.Change) == 0 || len(none.RulesGone) != 0 || len(lines) != len(said)-1 || strings.Contains(strings.Join(lines, "\n"), "gone") {
		t.Errorf("a change from a text with no rule, %q gone:\n%s", none.RulesGone, strings.Join(lines, "\n"))
	}
}

// The help of `charter status` says of --instructions that the current text
// holds no rule, and that the change from a version that held rules shows them
// as gone, and why.
func TestTheHelpSaysTheChangeShowsAnOlderVersionsRulesAsGone(t *testing.T) {
	help := strings.Join(strings.Fields(newStatusCmd(&cli.Output{}).Long), " ")
	_, help, ok := strings.Cut(help, "With --instructions")
	if !ok {
		t.Fatal("the help says nothing of --instructions")
	}
	testutil.SaysEach(t, "the help", help, "current text holds none of saasy's rules", "from a version whose text held rules", "shows them as gone", "because saasy writes its rules itself now", "after any instructions")
	if strings.Contains(help, "prints no rule") {
		t.Errorf("the help says that no rule is printed, and the change from version 1 prints 23:\n%s", help)
	}
}

// marked lists every line of both texts in order, each after its mark, and
// lineDiff, which status and apply show, the changed lines alone.
func TestMarkedListsEveryLineOfBothTexts(t *testing.T) {
	was, now := []byte("a\nb\nc\n"), []byte("a\nc\nd\n")
	if got, want := marked(was, now), []string{"  a", "- b", "  c", "+ d"}; !slices.Equal(got, want) {
		t.Errorf("marked = %q, want %q", got, want)
	}
	if got, want := lineDiff(was, now), []string{"- b", "+ d"}; !slices.Equal(got, want) {
		t.Errorf("lineDiff = %q, want %q", got, want)
	}
	if got := marked(nil, []byte("x\n")); !slices.Equal(got, []string{"+ x"}) {
		t.Errorf("from nothing: %q", got)
	}
}

// Status says which instructions the session is given, in yellow where an
// update waits or the charter is ahead of this saasy, and --json carries the
// versions; `--instructions` prints saasy's text whole, or its change. Of an
// update that waits it says that the workspace's instructions say so once a
// sync has written them, which is true before that sync and after it.
func TestStatusSaysWhichInstructionsTheSessionIsGiven(t *testing.T) {
	const own = "the charter's own instructions"
	for _, c := range []struct {
		st     InstructionsStanding
		says   []string
		yellow bool
	}{
		{InstructionsStanding{Builtin: 2}, []string{"saasy's built-in instructions", "version 2"}, false},
		{InstructionsStanding{Builtin: 2, Own: true, Version: 2}, []string{own, "at version 2", "as saasy's built-in"}, false},
		{InstructionsStanding{Builtin: 2, Own: true, Version: 1, Waiting: true}, []string{own, "at version 1", "saasy's built-in are at version 2", "an update waits",
			"the workspace's instructions say so", "once `saasy charter sync` has written them", "`saasy charter status --instructions` prints saasy's change"}, true},
		{InstructionsStanding{Builtin: 2, Own: true, Version: 3, Ahead: true}, []string{own, "at version 3", "ahead of this saasy's built-in", "at version 2", "a newer saasy brought them up", "this machine runs an older one"}, true},
	} {
		st := c.st
		var plain, colored bytes.Buffer
		printStatus(&plain, cli.Palette{}, Status{Charter: "/c", ArchitectInstructions: &st})
		printStatus(&colored, cli.Palette{On: true}, Status{Charter: "/c", ArchitectInstructions: &st})
		var said []string
		for _, line := range strings.Split(plain.String(), "\n") {
			if strings.HasPrefix(line, "    with ") {
				said = append(said, strings.TrimSpace(line))
			}
		}
		if len(said) != 1 {
			t.Fatalf("status of %+v says which instructions on %d lines, want 1:\n%s", st, len(said), plain.String())
		}
		testutil.SaysEach(t, fmt.Sprintf("status of %+v", st), said[0], c.says...)
		if strings.Contains(colored.String(), cli.Palette{On: true}.Yellow(said[0])) != c.yellow {
			t.Errorf("status of %+v is yellow: %v\n%s", st, !c.yellow, colored.String())
		}
		if strings.Contains(said[0], "update waits") != st.Waiting {
			t.Errorf("status of %+v says an update waits: %v\n%s", st, !st.Waiting, said[0])
		}
		raw, err := json.Marshal(Status{ArchitectInstructions: &st})
		var got struct {
			In struct {
				Builtin int  `json:"builtin_version"`
				Own     bool `json:"own_file"`
				Version int  `json:"charter_version"`
				Waiting bool `json:"update_waiting"`
				Ahead   bool `json:"ahead"`
			} `json:"architect_instructions"`
		}
		if err != nil || json.Unmarshal(raw, &got) != nil || got.In.Builtin != st.Builtin || got.In.Own != st.Own || got.In.Version != st.Version || got.In.Waiting != st.Waiting || got.In.Ahead != st.Ahead {
			t.Errorf("--json of %+v: %s", st, raw)
		}
	}
	var none bytes.Buffer
	printStatus(&none, cli.Palette{}, Status{Charter: "/c"})
	if strings.Contains(none.String(), "instructions") {
		t.Errorf("status of a commit that does not check names instructions:\n%s", none.String())
	}

	var whole bytes.Buffer
	printInstructionsChange(&whole, cli.Palette{}, InstructionsChange{Project: "town", InstructionsStanding: InstructionsStanding{Builtin: 1, Own: true, Waiting: true}, Whole: "# town\n\nThe text.\n"})
	if want := "saasy's built-in instructions at version 1, whole, as this project is given them:\n\n# town\n\nThe text.\n"; !strings.HasSuffix(whole.String(), want) || !strings.Contains(whole.String(), "at version 0, and saasy's built-in are at version 1") {
		t.Errorf("the whole text:\n%s", whole.String())
	}
	var change bytes.Buffer
	printInstructionsChange(&change, cli.Palette{}, InstructionsChange{Project: "town", InstructionsStanding: InstructionsStanding{Builtin: 2, Own: true, Version: 1, Waiting: true}, Change: []string{"  a", "- b", "+ c"}})
	if !strings.HasSuffix(change.String(), "rendered for a project named example: two spaces for a line both have, - for one only version 1 has, + for one only version 2 has\n\n  a\n- b\n+ c\n") {
		t.Errorf("the change:\n%s", change.String())
	}
	var level bytes.Buffer
	printInstructionsChange(&level, cli.Palette{}, InstructionsChange{Project: "town", InstructionsStanding: InstructionsStanding{Builtin: 2, Own: true, Version: 2}})
	if strings.Count(level.String(), "\n") != 2 {
		t.Errorf("a charter brought up prints its standing alone:\n%s", level.String())
	}
}
