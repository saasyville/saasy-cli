package studioindex

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// ruleItem is a rule of the project's in its form, and ruleRow its table.
func ruleItem(id string) string { return "- **A title** (`" + id + "`). An order.\n" }

func ruleRow(id string, roles ...string) string {
	return fmt.Sprintf("[[rule]]\nid = %q\nroles = [\"%s\"]\n", id, strings.Join(roles, `", "`))
}

// The project's rules are held to their form, and their roles to theirs: each
// way either breaks it is refused naming its file, its line, what is wrong,
// and how to mend it, a mend that gives a rule another ID or a new one with
// its table's, and nothing else is refused beside it. What stands
// outside the lists' items is no rule, and neither is a sub-item or a block
// quote's list, though none of those may take an ID of saasy's own. A rule
// that its role would be given as another text than the one item it is in the
// file is refused.
func TestEachBreakOfTheRulesFormIsRefusedNamingItsLine(t *testing.T) {
	const words, roles = "rules/project.md", "rules/roles.toml"
	long := strings.Repeat("a", 65)
	good, row := ruleItem("one"), ruleRow("one", "architect")
	for _, tc := range []struct {
		name, text, rows string
		// want is each problem as its kind, its file, and its line; says what
		// the first holds, and mend what its mend does.
		want       []string
		says, mend []string
	}{
		{"both in their form", good, row, nil, nil, nil},
		{"every role", good, ruleRow("one", templates.Roles...), nil, nil, nil},
		{"words outside the items", "# Rules\n\nWhy.\n\n" + good + "\n<!-- - **No** (`no`). -->\n\n## More\n\n> - quoted\n\n```\n- in code\n```\n", row, nil, nil, nil},
		{"sub-items with no ID", "- **A title** (`one`). An order.\n  - a step\n  - **Another** (`two`). a step\n", row, nil, nil, nil},
		{"an ID of 64 characters", ruleItem(long[1:]), ruleRow(long[1:], "builder"), nil, nil, nil},
		{"both empty", "", "", nil, nil, nil},
		{"a title in underscores", "- __A title__ (`one`). An order.\n", row, nil, nil, nil},
		{"its ID again in code and in a comment", good + "\n```\n- **In code** (`one`).\n```\n\n<!--\n- **Hidden** (`one`).\n-->\n\nAn example:\n\n        - **Indented** (`one`).\n", row, nil, nil, nil},
		{"comments in the rows", good, "# Why.\n\n" + row + "# After.\n", nil, nil, nil},
		{"a key quoted, an ID in the other quotes, roles on lines of their own", good, "[[ rule ]]\n\"id\" = 'one' # it\nroles = [\n  \"architect\", # one\n  # and\n  \"builder\",\n]\n", nil, nil, nil},

		{"an indented item, its later lines indented to its text", "Why.\n\n  1. **A title** (`one`). An order.\n     More of it.\n\n     ```\n     code\n     ```\n\n     <!-- a note -->\n\n     - a step\n", row, nil, nil, nil},
		{"an indented item, a line of its paragraph short of its text", "  1. **A title** (`one`). An order.\n    More of it.\n", row, nil, nil, nil},
		{"a fence at the text of an item at the line's start", "1. **A title** (`one`). An order.\n\n   ```\n   code\n   ```\n", row, nil, nil, nil},

		{"an indented item with a fence short of its text", good + "\nMore.\n\n  1. **B** (`two`). An order.\n    ```\n    code\n", row + ruleRow("two", "architect"), []string{"shape rules/project.md:5"}, []string{`"two"`, "line 6", "spaces before its marker"}, []string{"at the start of its line", "indent its later lines to its text"}},
		{"an indented item with a comment short of its text", "  1. **A title** (`one`). An order.\n     More.\n    <!-- a note\n", row, []string{"shape rules/project.md:1"}, []string{`"one"`, "line 3"}, []string{"at the start of its line"}},
		{"an indented item with a heading short of its text", "  1. **A title** (`one`). An order.\n    # Next\n", row, []string{"shape rules/project.md:1"}, []string{`"one"`, "line 2"}, []string{"at the start of its line"}},
		{"an indented item with an item's marker short of its text", "  1. **A title** (`one`). An order.\n    - a step\n", row, []string{"shape rules/project.md:1"}, []string{`"one"`, "line 2"}, []string{"indent its later lines to its text"}},
		{"an ID of saasy's in a sub-item", good + "  - a step\n    - **Another** (`saasy-steps`). a step\n", row, []string{"name-taken rules/project.md:3"}, []string{`"saasy-steps"`, "only saasy's own"}, []string{"an ID of its own"}},
		{"an ID of saasy's in a block quote", good + "\n> - **Quoted** (`saasy-steps`). Words.\n", row, []string{"name-taken rules/project.md:3"}, []string{`"saasy-steps"`}, []string{"an ID of its own"}},
		{"an ID of saasy's in a sub-item not in a rule's form", good + "  - **Another** (`saasy-steps`, ours). a step\n", row, []string{"shape rules/project.md:2"}, []string{"not in a rule's form"}, []string{"alone in a code span"}},
		{"a rule with no ID", good + "- **Two**. An order.\n", row, []string{"missing-field rules/project.md:2"}, []string{"no ID"}, []string{"- **Title** (`example-rule`)", "outside the lists", "a table in " + roles}},
		{"a rule with no title", good + "- An order.\n", row, []string{"missing-field rules/project.md:2"}, []string{"no ID"}, []string{"bold title"}},
		{"an item of a later list with no ID", good + "\n## More\n\n1. An order.\n", row, []string{"missing-field rules/project.md:5"}, []string{"no ID"}, nil},
		{"an ID not alone in its parentheses", "- **A title** (`one`, ours). An order.\n", row, []string{"shape rules/project.md:1"}, []string{"not in a rule's form"}, []string{"alone in a code span"}},
		{"a parenthesis of words and code", good + "- **Ours** (the mirror, `saasy publish`). An order.\n", row, []string{"shape rules/project.md:2"}, []string{"not in a rule's form"}, []string{"goes after the title's sentence"}},
		{"an ID right after its title", "\n- **A title**(`one`). An order.\n", row, []string{"shape rules/project.md:2"}, []string{"not in a rule's form"}, []string{"one space"}},
		{"an ID that is no short name", good + ruleItem("Two_Words"), row, []string{"not-an-id rules/project.md:2"}, []string{`"Two_Words"`}, []string{"lowercase", "64 characters", "table in " + roles, "the same ID"}},
		{"an ID of 65 characters", ruleItem(long), ruleRow(long, "builder"), []string{"not-an-id rules/project.md:1"}, []string{long}, []string{"64 characters"}},
		{"an ID that opens with saasy's prefix", ruleItem("saasy-words"), ruleRow("saasy-words", "architect"), []string{"name-taken rules/project.md:1"}, []string{`"saasy-words"`, "saasy-"}, []string{"an ID of its own", "table in " + roles, "the same ID"}},
		{"an ID twice", good + "- **B** (`two`). An order.\n\n" + good, row + ruleRow("two", "builder"), []string{"twice rules/project.md:4"}, []string{`"one"`, "line 1"}, []string{"an ID of its own", "a table of its own in " + roles}},
		{"an ID twice in an ordered list, below a block of code", "```\n- **In code** (`one`).\n```\n\n1. **A title** (`one`). An order.\n2. **Again** (`one`). Twice.\n", row, []string{"twice rules/project.md:6"}, []string{`"one"`, "line 5"}, []string{"an ID of its own"}},
		{"a rule with no table", good + ruleItem("two"), row, []string{"no-roles rules/project.md:2"}, []string{`"two"`, "no table", roles}, []string{"[[rule]]", `"two"`, "architect", "builder", "inspector"}},
		{"no roles' file", good, "", []string{"no-roles rules/project.md:1"}, []string{roles}, []string{"[[rule]]"}},
		{"text that is not UTF-8", good + "\nCaf\xe9.\n", row, []string{"not-plain rules/project.md:3"}, []string{"not UTF-8"}, []string{"UTF-8"}},

		{"a table with no rule", good, row + "\n" + ruleRow("two", "architect"), []string{"no-rule rules/roles.toml:5"}, []string{`"two"`, "no rule", words}, []string{"take the table out"}},
		{"a table for an item inside a rule", good + "  - **B** (`two`). a step\n", row + ruleRow("two", "builder"), []string{"no-rule rules/roles.toml:4"}, []string{`"two"`, "inside another item", "line 2 of " + words}, []string{"at the start of its line", "take the table out"}},
		{"a table for an item in a block quote", good + "\n> - **B** (`two`). Quoted.\n", row + ruleRow("two", "builder"), []string{"no-rule rules/roles.toml:4"}, []string{`"two"`, "a block quote", "line 3 of " + words}, []string{"at the start of its line", "take the table out"}},
		{"no rules' file", "", row, []string{"no-rule rules/roles.toml:1"}, []string{`"one"`}, []string{"take the table out"}},
		{"a table with no role", good, "[[rule]]\nid = \"one\"\nroles = []\n", []string{"unknown-value rules/roles.toml:3"}, []string{"not a list with a role in it"}, []string{"roles = [\"architect\"]"}},
		{"a table that does not name its roles", good, "[[rule]]\nid = \"one\"\n", []string{"missing-field rules/roles.toml:1"}, []string{"no role"}, []string{"roles = [\"architect\"]"}},
		{"a table with no id", good, row + "\n[[rule]]\nroles = [\"builder\"]\n", []string{"missing-field rules/roles.toml:5"}, []string{"no id"}, []string{"[[rule]]"}},
		{"an id that is no text", good, row + "[[rule]]\nid = 7\nroles = [\"builder\"]\n", []string{"unknown-value rules/roles.toml:5"}, []string{"id"}, []string{"id = \"example-rule\""}},
		{"a rule given twice", good, row + "\n# Again.\n" + ruleRow("one", "builder"), []string{"twice rules/roles.toml:6"}, []string{`"one"`, "line 1"}, []string{"one table"}},
		{"a role given twice", good, ruleRow("one", "architect", "builder", "architect"), []string{"twice rules/roles.toml:3"}, []string{`"architect"`, "twice"}, []string{"once"}},
		{"a role saasy does not have", good, ruleRow("one", "architect", "chief"), []string{"unknown-value rules/roles.toml:3"}, []string{`"chief"`}, []string{"architect", "builder", "inspector"}},
		{"a role in capitals", good, ruleRow("one", "Architect"), []string{"unknown-value rules/roles.toml:3"}, []string{`"Architect"`}, []string{"lower case"}},
		{"a role that is no text", good, "[[rule]]\nid = \"one\"\nroles = [\"architect\", 7]\n", []string{"unknown-value rules/roles.toml:3"}, []string{`"7"`}, []string{"in quotes"}},
		{"roles that are no list", good, "[[rule]]\nid = \"one\"\nroles = \"architect\"\n", []string{"unknown-value rules/roles.toml:3"}, []string{"not a list with a role in it"}, []string{"roles = [\"architect\"]"}},
		{"roles that are a table", good, "[[rule]]\nid = \"one\"\nroles = { architect = true }\n", []string{"unknown-value rules/roles.toml:3"}, []string{"not a list with a role in it"}, []string{"roles = [\"architect\"]"}},
		{"an unknown key", good, row + "note = \"why\"\n", []string{"unknown-field rules/roles.toml:4"}, []string{`"note"`}, []string{"its id and its roles alone"}},
		{"was, which saasy's own list has", good, row + "was = [\"old\"]\n", []string{"unknown-field rules/roles.toml:4"}, []string{`"was"`}, []string{"its id and its roles alone"}},
		{"retired, which saasy's own list has", good, "retired = [\n  \"old\",\n]\n" + row, []string{"unknown-field rules/roles.toml:1"}, []string{`"retired"`}, []string{"its id and its roles alone"}},
		{"a key in another letter case", good, "[[rule]]\nID = \"one\"\nid = \"one\"\nroles = [\"architect\"]\n", []string{"unknown-field rules/roles.toml:2"}, []string{`"ID"`}, []string{"lower case"}},
		{"a table in another letter case", good, row + "[[Rule]]\nid = \"two\"\n", []string{"unknown-field rules/roles.toml:4"}, []string{`"Rule"`}, []string{"[[rule]]"}},
		{"a table of another name", good, row + "[owner]\nname = \"x\"\n", []string{"unknown-field rules/roles.toml:4"}, []string{`"owner"`}, []string{"[[rule]]"}},
		{"a table under a rule's", good, row + "[rule.more]\nid = \"x\"\n", []string{"unknown-field rules/roles.toml:4"}, []string{"rule.more"}, []string{"[[rule]]"}},
		{"a key above the tables", good, "id = \"one\"\n" + row, []string{"unknown-field rules/roles.toml:1"}, []string{`"id"`}, []string{"[[rule]]"}},
		{"a file that is not TOML", good, row + "roles: [builder]\n", []string{"shape rules/roles.toml:4"}, []string{"TOML"}, []string{"[[rule]]"}},
		{"a value longer than the reader looks", good, "[[rule]]\nid = \"one\"\nroles = [\n" + strings.Repeat("\n", 100) + "\"architect\"]\n", []string{"shape rules/roles.toml:3"}, []string{"100 lines"}, []string{"[[rule]]"}},

		{"a sub-item's before a later rule's, in the order of their lines", good + "  - **Another** (`saasy-steps`). a step\n- no ID\n- **Tight**(`tight`). An order.\n" + good, row,
			[]string{"name-taken rules/project.md:2", "missing-field rules/project.md:3", "shape rules/project.md:4", "twice rules/project.md:5"}, nil, nil},
		{"one of each, in the order of the files and their lines", "- no ID\n" + good + good, "x = 1\n" + ruleRow("gone", "builder") + row,
			[]string{"missing-field rules/project.md:1", "twice rules/project.md:3", "unknown-field rules/roles.toml:1", "no-rule rules/roles.toml:2"}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := Rules(studioOf(t, map[string]string{words: tc.text, roles: tc.rows}), nil)
			var got []string
			for _, p := range res.Problems {
				line, _, _ := strings.Cut(strings.TrimPrefix(p.Text, "line "), ":")
				got = append(got, fmt.Sprintf("%s %s:%s", p.Kind, p.File, line))
				if p.Mend == "" {
					t.Errorf("%s has no mend", p)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("refused %q, want %q\n%v", got, tc.want, res.Problems)
			}
			if len(got) == 1 {
				testutil.SaysEach(t, "the refusal", res.Problems[0].Text, tc.says...)
				testutil.SaysEach(t, "its mend", res.Problems[0].Mend, tc.mend...)
			}
		})
	}
}

// One of the two files alone is read as if the other were there and empty, so
// that no rule is without a table and no table without a rule unsaid; a link
// or a folder in a file's place is refused as it stands. A studio with no
// rules' folder, or one that holds neither file, has no rule and is refused
// nothing.
func TestAStudioWithNoRulesFolderIsRefusedNothing(t *testing.T) {
	bare := studioOf(t, map[string]string{"blueprints/index.md": "# Studio\n"})
	beside := studioOf(t, map[string]string{"rules/readme.md": "- no rule\n"})
	for name, studio := range map[string]string{"no folder": bare, "another file there": beside} {
		if res := Rules(studio, nil); len(res.Problems) > 0 || len(res.Read) > 0 {
			t.Errorf("%s: refused %v, read %v", name, res.Problems, res.Read)
		}
	}
	if res := Rules(studioOf(t, map[string]string{"rules/project.md": ruleItem("one")}), nil); !slices.Equal(foundIn(res), []found{{NoRoles, "rules/project.md"}}) {
		t.Errorf("the rules alone: %v", res.Problems)
	}
	if res := Rules(studioOf(t, map[string]string{"rules/roles.toml": ruleRow("one", "builder")}), nil); !slices.Equal(foundIn(res), []found{{NoRule, "rules/roles.toml"}}) {
		t.Errorf("the roles alone: %v", res.Problems)
	}
	linked := studioOf(t, map[string]string{"rules/roles.toml": ruleRow("one", "builder"), "elsewhere.md": ruleItem("one")})
	if err := os.Symlink("../elsewhere.md", filepath.Join(linked, "rules/project.md")); err != nil {
		t.Fatal(err)
	}
	if res := Rules(linked, nil); !slices.Equal(foundIn(res), []found{{Link, "rules/project.md"}}) {
		t.Errorf("a link: %v", res.Problems)
	}
}

// An ID a rule of saasy's own has or once had is refused of the project's
// rules, one that opens with no prefix of saasy's among them, naming its line
// and, since its table names the rule by it, the table; the rules beside it
// are refused nothing, and one with the prefix is refused once. A mention in a
// sub-item, which gives no rule its ID, is refused nothing. The reader that a
// commit's rules are read by too finds nothing wrong with such an ID.
func TestAnIDARuleOfSaasysHasOrHadIsRefusedByTheSyncsCheckAlone(t *testing.T) {
	builtin := []string{"saasy-new", "once-ours", "ours-too"}
	text := ruleItem("one") + ruleItem("once-ours") + "  - **Within** (`ours-too`). a step\n" + ruleItem("two") + ruleItem("ours-too")
	rows := ruleRow("one", "architect") + ruleRow("once-ours", "architect") + ruleRow("two", "builder") + ruleRow("ours-too", "builder")
	res := Rules(studioOf(t, map[string]string{"rules/project.md": text, "rules/roles.toml": rows}), builtin)
	if got := foundIn(res); !slices.Equal(got, []found{{NameTaken, "rules/project.md"}, {NameTaken, "rules/project.md"}}) {
		t.Fatalf("refused %v", res.Problems)
	}
	testutil.SaysEach(t, "the first refusal", res.Problems[0].Text, "line 2:", `"once-ours"`, "saasy's own", "has or had")
	testutil.SaysEach(t, "the second refusal", res.Problems[1].Text, "line 5:", `"ours-too"`)
	testutil.SaysEach(t, "the mend", res.Problems[0].Mend, "an ID of its own", "table in rules/roles.toml", "the same ID")

	prefixed := Rules(studioOf(t, map[string]string{"rules/project.md": ruleItem("saasy-new"), "rules/roles.toml": ruleRow("saasy-new", "architect")}), builtin)
	if got := foundIn(prefixed); !slices.Equal(got, []found{{NameTaken, "rules/project.md"}}) {
		t.Errorf("one with the prefix: %v", prefixed.Problems)
	}

	rules, broken := readRules([]byte(text), []byte(rows))
	if len(broken) > 0 || len(rules) != 4 || rules[1].ID != "once-ours" || rules[3].ID != "ours-too" {
		t.Errorf("the reader takes %v, and finds %+v", rules, broken)
	}
}

// What the check read of the rules is held to the bytes that are staged: a
// file changed or removed since, one added that was not there to read, and no
// other file of the folder.
func TestTheRulesReadAreHeldToWhatIsStaged(t *testing.T) {
	words, rows := ruleItem("one"), ruleRow("one", "architect")
	studio := studioOf(t, map[string]string{"rules/project.md": words, "rules/roles.toml": rows})
	res := Rules(studio, nil)
	asRead := map[string]string{"rules/project.md": blobID([]byte(words)), "rules/roles.toml": blobID([]byte(rows))}
	if found := res.Compare(studio, asRead); len(found) > 0 {
		t.Errorf("staged as read: %v", found)
	}
	asRead["rules/readme.md"] = blobID([]byte("x"))
	if found := res.Compare(studio, asRead); len(found) > 0 {
		t.Errorf("a file of the folder that is none of the two: %v", found)
	}
	for file, text := range map[string]string{"rules/project.md": words, "rules/roles.toml": rows} {
		staged := maps.Clone(asRead)
		writeEntry(t, filepath.Join(studio, file), text+"# More.\n")
		staged[file] = blobID([]byte(text + "# More.\n"))
		if found := res.Compare(studio, staged); len(found) != 1 || found[0].Kind != ChangedSince || found[0].File != file {
			t.Errorf("%s alone changed since: %v", file, found)
		}
		if err := os.Remove(filepath.Join(studio, file)); err != nil {
			t.Fatal(err)
		}
		delete(staged, file)
		if found := res.Compare(studio, staged); len(found) != 1 || found[0].Kind != ChangedSince || found[0].File != file {
			t.Errorf("%s alone removed since: %v", file, found)
		}
		writeEntry(t, filepath.Join(studio, file), text)
	}
	none := Rules(t.TempDir(), nil)
	if found := none.Compare(studio, asRead); len(found) != 2 {
		t.Errorf("both files added since: %v", found)
	}
}

// What is written of a rule is its item as the parser bounds it, as it stands
// in its file, its sub-items and later paragraphs with it, never run as a
// template; and nothing of what stands between two items or after the last: a
// heading, a paragraph, a comment, a block quote. Each role is written its own
// rules, in the file's order, but those left out, a blank line parting those
// of two lists.
func TestARuleIsWrittenWholeAndNothingOutsideItsItemIs(t *testing.T) {
	text := "# Rules\n\nAn opening.\n\n" +
		"- **One** (`one`). Write `{{.Name}}`, {{if}} and all.\n  - a step\n\n    ```\n    # code\n    ```\n\n  A later paragraph.\n\n" +
		"<!-- a note on two -->\n\n" +
		"- **Two** (`two`). For Builders.\n" +
		"- **Three** (`three`). For both.\n\nA paragraph between.\n\n## More\n\n" +
		"* **Four** (`four`). In another list.\n\n> - **Quoted** (`quoted`). No rule.\n\nThe end.\n"
	rows := ruleRow("four", "architect") + ruleRow("one", "architect") + ruleRow("two", "builder") + ruleRow("three", "builder", "architect")
	rules, found := readRules([]byte(text), []byte(rows))
	if len(found) > 0 {
		t.Fatalf("refused: %+v", found)
	}
	one := "- **One** (`one`). Write `{{.Name}}`, {{if}} and all.\n  - a step\n\n    ```\n    # code\n    ```\n\n  A later paragraph.\n"
	two, three, four := "- **Two** (`two`). For Builders.\n", "- **Three** (`three`). For both.\n", "* **Four** (`four`). In another list.\n"
	for _, tc := range []struct {
		role     string
		leaveOut []string
		want     string
	}{
		{templates.RoleArchitect, nil, one + "\n" + three + "\n" + four},
		{templates.RoleBuilder, nil, two + three},
		{templates.RoleInspector, nil, ""},
		{templates.RoleArchitect, []string{"one", "two"}, three + "\n" + four},
		{templates.RoleArchitect, []string{"one", "three", "four"}, ""},
	} {
		if got := RulesFor(rules, tc.role, tc.leaveOut); got != tc.want {
			t.Errorf("for %s but %q:\n%s\nwant\n%s", tc.role, tc.leaveOut, got, tc.want)
		}
	}
}

// Each rule added, removed, or reworded is one change, and so is each whose
// table gives it to other roles; a rule both reworded and given to others is
// two. One moved in its file, or whose roles are listed in another order, is
// none. No change is an empty list, never none.
func TestEachChangeOfARuleIsNamed(t *testing.T) {
	rule := func(id, text string, roles ...string) Rule { return Rule{ID: id, Text: text, Roles: roles} }
	before := []Rule{rule("same", "a", "architect"), rule("moved", "b", "architect", "builder"), rule("words", "c", "architect"), rule("both", "d", "builder"), rule("gone", "e", "builder"), rule("row", "f", "builder")}
	now := []Rule{rule("moved", "b", "builder", "architect"), rule("same", "a", "architect"), rule("new", "g", "inspector"), rule("words", "c!", "architect"), rule("both", "d!", "architect"), rule("row", "f", "builder", "architect")}
	want := []RuleChange{{"new", RuleAdded}, {"words", RuleReworded}, {"both", RuleReworded}, {"both", RuleRoles}, {"row", RuleRoles}, {"gone", RuleRemoved}}
	if got := RuleChanges(before, now); !slices.Equal(got, want) {
		t.Errorf("changes %v, want %v", got, want)
	}
	for name, rules := range map[string][]Rule{"no rule": nil, "the same rules": now} {
		if got := RuleChanges(rules, rules); got == nil || len(got) != 0 {
			t.Errorf("%s: %#v, want an empty list", name, got)
		}
	}
}

// Each kind of change has words of its own, which say what happened. They are
// written for it: a kind with none has no words, and never its own value, the
// report's key, in their place.
func TestEachChangeOfARuleHasWords(t *testing.T) {
	says := map[RuleChanged]string{RuleAdded: "added", RuleRemoved: "removed", RuleReworded: "reworded", RuleRoles: "other roles"}
	if len(says) != len(RuleChangeKinds) {
		t.Errorf("the kinds are %q", RuleChangeKinds)
	}
	for _, kind := range RuleChangeKinds {
		words := kind.Words()
		if says[kind] == "" {
			t.Errorf("%s is a kind this test does not know", kind)
		}
		testutil.SaysEach(t, "the words of "+string(kind), words, says[kind])
		for other, said := range says {
			if other != kind && strings.Contains(words, said) {
				t.Errorf("%s reads %q, which says %q too", kind, words, said)
			}
		}
	}
	if words := RuleChanged("a kind with no words").Words(); words != "" {
		t.Errorf("a kind with no words reads %q", words)
	}
}
