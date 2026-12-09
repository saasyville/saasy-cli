package studioindex

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTheHandbooksRuleIDsAreHeldToTheirForm(t *testing.T) {
	const (
		file  = "blueprints/domain/layers/handbook.md"
		parts = "blueprints/domain/layers/handbook/"
		rules = "# Handbook\n\n## Rules\n\n- **Self-contained** (`self-contained`). The studio holds no output data.\n  - **Nested** (`nested-rule`). An item inside another.\n1. **Numbered** (`numbered`). An ordered item.\n\n## Notes\n\n" +
			"- **A rule with no ID**. Not checked yet.\n- **Words** (in a parenthesis) and `code` after it.\n- plain item with `code` (`not-a-rule`)\n\n```\n- **In code** (`self-contained`).\n```\n"
	)
	for _, tc := range []struct {
		name    string
		files   map[string]string
		builtin []string
		want    []found
	}{
		{"no handbook", nil, nil, nil},
		{"one file", map[string]string{file: rules}, nil, nil},
		{"parts", map[string]string{parts + "one.md": rules, parts + "two.md": "- **Other** (`other`).\n", parts + "notes.txt": "- **Dup** (`other`).\n"}, nil, nil},
		{"an ID twice in one file", map[string]string{file: rules + "- **Again** (`numbered`). Twice.\n"}, nil, []found{{Twice, file}}},
		{"an ID twice across parts", map[string]string{parts + "one.md": rules, parts + "two.md": "- **Again** (`nested-rule`).\n"}, nil, []found{{Twice, parts + "two.md"}}},
		{"a title in underscores", map[string]string{file: rules + "- __Plain__ (`numbered`). Twice.\n"}, nil, []found{{Twice, file}}},
		{"a rule in a block quote", map[string]string{file: rules + "\n> Quoted:\n>\n> - **Quoted** (`self-contained`). Twice.\n"}, nil, []found{{Twice, file}}},
		{"a rule nested deeper", map[string]string{file: "- **Outer** (`outer`).\n  - **Inner** (`inner`).\n    > - **Deeper** (`outer`). Twice, in a block quote.\n"}, nil, []found{{Twice, file}, {NoRulesSection, file}}},
		{"a rule in an HTML comment", map[string]string{file: rules + "\n<!--\n- **Hidden** (`self-contained`).\n-->\n"}, nil, nil},
		{"a rule in indented code", map[string]string{file: rules + "\nAn example:\n\n        - **Indented** (`self-contained`).\n"}, nil, nil},
		{"a broken rule in a block quote", map[string]string{file: "> - **Tight**(`tight`). x\n"}, nil, []found{{Shape, file}, {NoRulesSection, file}}},
		{"no space before the parenthesis", map[string]string{file: "- **Tight**(`tight`). x\n"}, nil, []found{{Shape, file}, {NoRulesSection, file}}},
		{"a parenthesis of words and code", map[string]string{file: "- **Ours** (the mirror, `saasy publish`). x\n"}, nil, []found{{Shape, file}, {NoRulesSection, file}}},
		{"an ID in another form", map[string]string{file: "- **Bad** (`Bad_ID`). x\n"}, nil, []found{{NotAnID, file}, {NoRulesSection, file}}},
		{"one of saasy's own IDs", map[string]string{file: rules}, []string{"numbered"}, []found{{NameTaken, file}}},
		{"one file and parts at once", map[string]string{file: "- **One** (`one`).\n", parts + "two.md": "- **Two** (`two`).\n"}, nil, []found{{Shape, file}, {NoRulesSection, file}}},
		{"files beside a one-file handbook", map[string]string{file: rules, "blueprints/domain/layers/other.md": rules}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			studio := t.TempDir()
			for name, text := range tc.files {
				writeEntry(t, filepath.Join(studio, name), text)
			}
			res := Handbook(studio, tc.builtin)
			var got []found
			for _, p := range res.Problems {
				got = append(got, found{p.Kind, p.File})
				if p.Text == "" || p.Mend == "" {
					t.Errorf("a problem without its words or its mend: %+v", p)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("found %v; want %v\n%s", got, tc.want, strings.Join(warnings(res), "\n"))
			}
			// It read each file of the handbook's, and none other.
			own := 0
			for name := range tc.files {
				if judgesHandbook(name) {
					own++
				}
			}
			for _, f := range res.Read {
				if !judgesHandbook(f.Path) || blobID([]byte(tc.files[f.Path])) != f.Object {
					t.Errorf("read %+v", f)
				}
			}
			if res.Index != "" || len(res.Read) != own {
				t.Errorf("index %q, read %v", res.Index, res.Read)
			}
		})
	}
}

// A rule's ID is a short name of at most 64 characters: one of 64 is taken,
// and one of 65 is no ID.
func TestARulesIDIsAtMost64Characters(t *testing.T) {
	const file = "blueprints/domain/layers/handbook.md"
	for id, want := range map[string][]found{strings.Repeat("a", 64): nil, strings.Repeat("a", 65): {{NotAnID, file}}} {
		studio := t.TempDir()
		writeEntry(t, filepath.Join(studio, file), "# Handbook\n\n## Rules\n\n- **Long** (`"+id+"`). A rule.\n")
		res := Handbook(studio, nil)
		var got []found
		for _, p := range res.Problems {
			got = append(got, found{p.Kind, p.File})
		}
		if !slices.Equal(got, want) {
			t.Errorf("an ID of %d characters: found %v; want %v\n%s", len(id), got, want, strings.Join(warnings(res), "\n"))
		}
	}
}

// A rule's problem names the line its item opens on, and an ID given twice
// names the line of the rule that has it first, its item in a block quote
// and a list item in a code block above it counted as lines all the same;
// the handbook's missing Rules heading is said after them, with no line.
func TestARulesProblemNamesItsLines(t *testing.T) {
	studio := t.TempDir()
	writeEntry(t, filepath.Join(studio, "blueprints/domain/layers/handbook.md"),
		"# Handbook\n\n```\n- **In code** (`one`).\n```\n\n> - **One** (`one`). A rule.\n>   - **Again** (`one`). Twice.\n\n- **Broken**(`two`).\n")
	res := Handbook(studio, nil)
	want := []string{`line 8: the rule's ID "one" is the rule's at blueprints/domain/layers/handbook.md, line 7 too`, "line 10: the item opens with a bold title", "the handbook has no ## Rules heading"}
	if len(res.Problems) != len(want) {
		t.Fatalf("problems %v", warnings(res))
	}
	for i, p := range res.Problems {
		if !strings.HasPrefix(p.Text, want[i]) {
			t.Errorf("problem %q; want it to open with %q", p.Text, want[i])
		}
	}
}

// Under a handbook file's level-two Rules heading, in any letter case, and
// its subheadings, every item of the section's own lists is a rule that
// needs an ID, one with none refused naming its line; an item's sub-items, a
// block quote's list, an example in a code block, and every item outside
// the section are no rule of it. A rule's ID opening with saasy- is refused
// wherever it stands. A handbook none of whose files holds the heading is
// warned of once, the folder of parts named where it is split; one file
// holding it is enough. A file's problems are in the order of their lines.
func TestEachRuleUnderTheRulesHeadingNeedsAnID(t *testing.T) {
	const (
		file  = "blueprints/domain/layers/handbook.md"
		parts = "blueprints/domain/layers/handbook/"
	)
	for _, tc := range []struct {
		name  string
		files map[string]string
		// want is each problem's kind and its words' opening.
		want []string
	}{
		{"a rule with no ID", map[string]string{file: "# H\n\n## Rules\n\n- **One** (`one`). A rule.\n- **Two**. No ID.\n- plain words\n"},
			[]string{"missing-field line 6: the rule has no ID", "missing-field line 7: the rule has no ID"}},
		{"under a subheading", map[string]string{file: "## Rules\n\n### Code\n\n- **One**. No ID.\n\n## Notes\n\n- **Two**. Not a rule.\n"}, []string{"missing-field line 5:"}},
		{"in another letter case", map[string]string{file: "## rules\n\n- **One**. No ID.\n"}, []string{"missing-field line 3:"}},
		{"sub-items, a quote, and an example", map[string]string{file: "## Rules\n\n- **One** (`one`). A rule.\n  - An example of it.\n\n> - **Quoted**. No rule of the section.\n\n```\n- **Example**. In code.\n```\n"}, nil},
		{"outside the section", map[string]string{file: "# H\n\n- **Before**. No rule.\n\n## Rules\n\n- **One** (`one`).\n\n## Notes\n\n- **After**. No rule.\n"}, nil},
		{"a level-three Rules heading", map[string]string{file: "## Practices\n\n### Rules\n\n- **One**. No ID.\n"}, []string{"no-rules-section the handbook has no ## Rules heading"}},
		{"saasy's prefix under the heading", map[string]string{file: "## Rules\n\n- **Ours** (`saasy-ours`). x\n"}, []string{`name-taken line 3: the rule's ID "saasy-ours" opens with saasy-`}},
		{"saasy's prefix outside it", map[string]string{file: "## Rules\n\n- **One** (`one`).\n\n## Notes\n\n- **Ours** (`saasy-steps`). x\n"}, []string{`name-taken line 7: the rule's ID "saasy-steps" opens with saasy-`}},
		{"no heading in any part", map[string]string{parts + "one.md": "- **One** (`one`).\n", parts + "two.md": "- **Two** (`two`).\n"}, []string{"no-rules-section the handbook has no ## Rules heading"}},
		{"the heading in one part", map[string]string{parts + "one.md": "- **One**. No rule here.\n", parts + "two.md": "## Rules\n\n- **Two** (`two`).\n"}, nil},
		{"no handbook", nil, nil},
		{"in the order of their lines", map[string]string{file: "## Rules\n\n- **One**. No ID.\n- **Tight**(`tight`). x\n- **Two** (`one`).\n- **Three** (`one`).\n"},
			[]string{"missing-field line 3:", "shape line 4:", "twice line 6:"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			studio := t.TempDir()
			for name, text := range tc.files {
				writeEntry(t, filepath.Join(studio, name), text)
			}
			res := Handbook(studio, nil)
			if len(res.Problems) != len(tc.want) {
				t.Fatalf("found %v; want %q", warnings(res), tc.want)
			}
			for i, p := range res.Problems {
				if got := string(p.Kind) + " " + p.Text; !strings.HasPrefix(got, tc.want[i]) || p.Mend == "" {
					t.Errorf("found %q, mend %q; want it to open with %q", got, p.Mend, tc.want[i])
				}
				if p.Kind == NoRulesSection && p.File != map[bool]string{true: file, false: strings.TrimSuffix(parts, "/")}[tc.files[file] != ""] {
					t.Errorf("the warning names %s", p.File)
				}
			}
		})
	}
}

// The files a handbook's check judges after staging are its own: its one
// file and each part, never another file of the folder above.
func TestTheHandbooksCheckJudgesItsOwnFilesAlone(t *testing.T) {
	for p, want := range map[string]bool{
		"blueprints/domain/layers/handbook.md":          true,
		"blueprints/domain/layers/handbook/rules.md":    true,
		"blueprints/domain/layers/other.md":             false,
		"blueprints/domain/layers/handbook/notes.txt":   false,
		"blueprints/domain/layers/handbook/deep/one.md": false,
	} {
		if got := judgesHandbook(p); got != want {
			t.Errorf("judges %s: %v; want %v", p, got, want)
		}
	}
}
