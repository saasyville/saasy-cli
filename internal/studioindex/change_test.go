package studioindex

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/markdown"
)

// changeOf is the Spec change section of a body holding change after its
// heading, which stands at line 1.
func changeOf(t *testing.T, change string) markdown.Section {
	t.Helper()
	sections := markdown.Parse([]byte("## Spec change\n\n" + change)).Sections()
	if len(sections) == 0 {
		t.Fatal("no section")
	}
	return sections[0]
}

// A spec change is judged against the living spec as CheckSpec read it: its
// candidates of the spec's code, its Changed and Removed IDs given in it,
// and its Under: a heading that holds statements or stands beneath one.
func TestASpecChangeIsJudgedAgainstItsSpecAsRead(t *testing.T) {
	spec, _ := CheckSpec([]byte(living("EXA")), builtinForm(t))
	const good = "- New EXA-candidate-1\n  - Under: Deeper\n  - Text: A deeper rule.\n  - Note: New.\n" +
		"- Changed EXA-3, was 0123456789ab\n  - Text: A deeper statement, reworded.\n  - Note: Reworded.\n" +
		"- Removed EXA-2, was 0123456789ab\n  - Note: Gone.\n"
	if found := CheckSpecChange(changeOf(t, good), &spec); len(found) != 0 {
		t.Errorf("a change the spec takes: %s", strings.Join(kinds(found), "\n"))
	}
	if got := []string{spec.Headings[0].Text, spec.Headings[1].Text}; !slices.Equal(got, []string{"Behaviours", "Deeper"}) {
		t.Errorf("the spec's headings that hold statements: %+v", spec.Headings)
	}
	for _, tc := range []struct{ old, new, want string }{
		{"EXA-candidate-1", "EXB-candidate-1", "other-code: line 3: the item New EXB-candidate-1 names a candidate of the code EXB, and the spec's code is EXA"},
		{"Changed EXA-3", "Changed EXA-4", "not-in-spec: line 7: the item Changed EXA-4 names a statement the spec never gave: its last-number is 3"},
		{"Under: Deeper", "Under: Scope", `not-in-spec: line 4: the item New EXA-candidate-1's Under: names "Scope"`},
	} {
		if found := CheckSpecChange(changeOf(t, strings.Replace(good, tc.old, tc.new, 1)), &spec); !holdsAll(found, tc.want) {
			t.Errorf("%s: %s\nwant %q", tc.new, strings.Join(kinds(found), "\n"), tc.want)
		}
	}
}

// Where the spec could not be read, none given or its front matter not read,
// a spec change is held to its form alone, neither its IDs nor its Under:
// judged.
func TestASpecChangeOfASpecNotReadIsHeldToItsFormAlone(t *testing.T) {
	const change = "- Changed EXB-9, was 0123456789ab\n  - Text: Reworded.\n  - Note: Reworded.\n- New EXF-candidate-1\n  - Under: Nowhere\n  - Text: New.\n  - Note: New.\n- Removed EXA-99, was 0123456789ab\n"
	unread, _ := CheckSpec([]byte("no front matter\n"), builtinForm(t))
	for name, spec := range map[string]*Spec{"none": nil, "a spec whose front matter did not read": &unread} {
		if found := CheckSpecChange(changeOf(t, change), spec); !holdsAll(found, "missing-field: line 10: the item Removed EXA-99 has no Note:") {
			t.Errorf("%s: %s", name, strings.Join(kinds(found), "\n"))
		}
	}
}

// The zero Section is a spec change that holds no list, read with no panic.
func TestTheZeroSectionIsASpecChangeWithNoList(t *testing.T) {
	if found := CheckSpecChange(markdown.Section{}, nil); !holdsAll(found, "shape: the spec change holds no list") {
		t.Errorf("the zero Section: %s", strings.Join(kinds(found), "\n"))
	}
}

// readOut is each item of a spec change as read, on a line: its line, word,
// ID, and fingerprint, then each sub-item's label, line, and text after its
// label as written and plain.
func readOut(items []ChangeItem) []string {
	var out []string
	for _, it := range items {
		line := fmt.Sprintf("%d %s %s %s %q", it.Line, it.Word, it.ID, it.Fingerprint, it.Written)
		for _, sub := range it.Subs {
			line += fmt.Sprintf(" [%s %d %q %q]", sub.Label, sub.Line, sub.Written, sub.Text)
		}
		out = append(out, line)
	}
	return out
}

// A spec change is read into its items for a caller outside the package:
// each item's line, word, ID or candidate, and fingerprint, its first line
// read as Markdown renders it, and its sub-items with their labels; an
// Under: names a heading by its plain text, a code span's content among it,
// which the spec's headings are matched by.
func TestASpecChangeIsReadIntoItsItems(t *testing.T) {
	spec, _ := CheckSpec([]byte(strings.Replace(living("EXA"), "### Deeper", "### The `run` command", 1)), builtinForm(t))
	const change = "- New EXA-candidate-1\n" + // 3
		"  - Under: The `run` command\n" +
		"  - Text: A run starts *one* session.\n" +
		"    - Given a ready ticket, one session starts.\n" +
		"  - Note: New.\n" +
		"- Changed  EXA-3,  was\n" + // 8
		"  3f9a2c1e0b7d\n" +
		"  - Text: A deeper statement, reworded.\n" +
		"  - Note: Reworded.\n" +
		"- Removed EXA-2, was 0b7d3f9a2c1e\n" + // 12
		"  - Note: Gone.\n"
	sec := changeOf(t, change)
	items := ReadSpecChange(sec)
	want := []string{
		`3 New EXA-candidate-1  "New EXA-candidate-1" [Under: 4 "The ` + "`run`" + ` command" "The run command"] [Text: 5 "A run starts *one* session." "A run starts one session."] [Note: 7 "New." "New."]`,
		`8 Changed EXA-3 3f9a2c1e0b7d "Changed EXA-3, was 3f9a2c1e0b7d" [Text: 10 "A deeper statement, reworded." "A deeper statement, reworded."] [Note: 11 "Reworded." "Reworded."]`,
		`12 Removed EXA-2 0b7d3f9a2c1e "Removed EXA-2, was 0b7d3f9a2c1e" [Note: 13 "Gone." "Gone."]`,
	}
	if got := readOut(items); !slices.Equal(got, want) {
		t.Errorf("the change as read:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if found := CheckSpecChange(sec, &spec); len(found) != 0 {
		t.Errorf("the change the reading is of: %s", strings.Join(kinds(found), "\n"))
	}
	if text, ok := items[0].Sub(LabelText); !ok || len(text.Item.Items) != 1 || text.Item.Items[0].Written != "Given a ready ticket, one session starts." {
		t.Errorf("the New item's Text: and its example: %+v, %v", text, ok)
	}
	if _, ok := items[2].Sub(LabelText); ok {
		t.Error("the Removed item holds a Text:")
	}
	under, _ := items[0].Sub(LabelUnder)
	if named := spec.HeadingsNamed(under.Text); len(named) != 1 || named[0].Text != "The run command" || named[0].Line != 34 {
		t.Errorf("the headings the Under: names: %+v", named)
	}
	if named := spec.HeadingsNamed(" the RUN command "); len(named) != 1 {
		t.Errorf("the headings an Under: in other letters and space names: %+v", named)
	}
	if named := spec.HeadingsNamed(under.Written); len(named) != 0 {
		t.Errorf("the Under: as written, its backticks kept, names %+v", named)
	}
	for _, tc := range []struct{ first, word, id, fingerprint string }{
		{"Changed EXA-3 was 3f9a2c1e0b7d", WordChanged, "EXA-3", ""},
		{"Removed EXA-2 0b7d3f9a2c1e", WordRemoved, "EXA-2", ""},
		{"Removed EXA-2, was 0B7D3F9A2C1E", WordRemoved, "EXA-2", ""},
		{"Changed EXA-3", WordChanged, "EXA-3", ""},
		{"Changed EXA-candidate-2, was 3f9a2c1e0b7d", WordChanged, "", ""},
		{"New **EXA-candidate-1**", WordNew, "", ""},
		{"New EXB-candidate-1", WordNew, "EXB-candidate-1", ""},
		{"removed EXA-2, was 0b7d3f9a2c1e", "", "", ""},
		{"## New EXA-candidate-1", "", "", ""},
	} {
		items := ReadSpecChange(changeOf(t, "- "+tc.first+"\n"))
		if len(items) != 1 || items[0].Word != tc.word || items[0].ID != tc.id || items[0].Fingerprint != tc.fingerprint {
			t.Errorf("%s read as %v", tc.first, readOut(items))
		}
	}
}

// A first line whose text after the word holds an ID that reads, up to its
// first space or comma, is read as that ID whatever follows it, and told what
// follows: no fingerprint after , was, a space before it, a fingerprint not
// of 12 lowercase hex characters, text after a candidate. The ID is judged
// twice and against the spec all the same. The word is cut at a space of any
// kind, as the word a problem names is.
func TestAFirstLinesIDIsReadWhateverFollowsIt(t *testing.T) {
	spec, _ := CheckSpec([]byte(living("EXA")), builtinForm(t))
	subs := map[string]string{WordNew: "  - Under: Deeper\n  - Text: A rule.\n  - Note: Why.\n", WordChanged: "  - Text: A rule.\n  - Note: Why.\n", WordRemoved: "  - Note: Why.\n"}
	for _, tc := range []struct{ first, word, id, told string }{
		{"Changed EXA-3, was", WordChanged, "EXA-3", "statement-form: the item Changed EXA-3 gives no fingerprint after , was"},
		{"Changed EXA-3 , was 3f9a2c1e0b7d", WordChanged, "EXA-3", "statement-form: the item Changed EXA-3 has a space between its ID and , was"},
		{"Changed EXA-3 3F9A2C1E0B7D", WordChanged, "EXA-3", `statement-form: the item Changed EXA-3 is followed by "3F9A2C1E0B7D", not , was and a fingerprint`},
		{"Removed EXA-2, was 3f9a2c1e0b7d and more", WordRemoved, "EXA-2", `statement-form: the item Removed EXA-2 gives "3f9a2c1e0b7d and more" after , was, which is no fingerprint`},
		{"New EXA-candidate-1 trailing", WordNew, "EXA-candidate-1", `statement-form: the item New EXA-candidate-1 is followed by "trailing"`},
		{"New EXA-candidate-1, was 3f9a2c1e0b7d", WordNew, "EXA-candidate-1", `statement-form: the item New EXA-candidate-1 is followed by ", was 3f9a2c1e0b7d"`},
		{"New" + string(rune(0xA0)) + "EXA-candidate-1", WordNew, "EXA-candidate-1", ""},
	} {
		sec := changeOf(t, "- "+tc.first+"\n"+subs[tc.word])
		items := ReadSpecChange(sec)
		if len(items) != 1 || items[0].Word != tc.word || items[0].ID != tc.id || items[0].Fingerprint != "" {
			t.Errorf("%q read as %v", tc.first, readOut(items))
		}
		want := []string{tc.told}
		if tc.told == "" {
			want = nil
		}
		if found := CheckSpecChange(sec, nil); !holdsAll(found, want...) {
			t.Errorf("%q is told: %s\nwant %q", tc.first, strings.Join(kinds(found), "\n"), want)
		}
	}
	const twice = "- Changed EXA-3, was\n  - Text: Reworded.\n  - Note: Reworded.\n" + // 3
		"- Changed EXA-3 , was 0123456789ab\n  - Text: Again.\n  - Note: Again.\n" + // 6
		"- Removed EXA-4 0123456789AB\n  - Note: Gone.\n" // 9
	found := CheckSpecChange(changeOf(t, twice), &spec)
	for _, want := range []string{"twice: line 6: the change names EXA-3 twice, first at line 3", "not-in-spec: line 9: the item Removed EXA-4 names a statement the spec never gave: its last-number is 3"} {
		kind, words, _ := strings.Cut(want, ": ")
		if !slices.ContainsFunc(found, func(p Problem) bool { return string(p.Kind) == kind && strings.Contains(p.Text, words) }) {
			t.Errorf("the IDs judged whatever follows them: %s\nwant %q", strings.Join(kinds(found), "\n"), want)
		}
	}
}

// problemOf is the one problem of found whose text holds words.
func problemOf(t *testing.T, found []Problem, words string) Problem {
	t.Helper()
	for _, p := range found {
		if strings.Contains(p.Text, words) {
			return p
		}
	}
	t.Fatalf("no problem holds %q: %s", words, strings.Join(kinds(found), "\n"))
	return Problem{}
}

// followed is the item a first line's mend leads to for the word given: the
// first line it shows for the word, then a sub-item of each label it names
// after it; and those labels.
func followed(t *testing.T, mend, word string) (string, []string) {
	t.Helper()
	_, form, ok := strings.Cut(mend, "as "+word+" ")
	if !ok {
		t.Fatalf("the mend shows no %s item: %s", word, mend)
	}
	form, _, _ = strings.Cut(form, ";")
	first, subs, ok := strings.Cut(word+" "+form, ", then ")
	if !ok {
		t.Fatalf("the mend names no sub-item after its %s item: %s", word, mend)
	}
	item, labels := "- "+first+"\n", []string(nil)
	for _, label := range ChangeLabels {
		if strings.Contains(subs, label) {
			labels = append(labels, label)
			item += "  - " + label + " Behaviours\n"
		}
	}
	return item, labels
}

// The mend of an item's first line names the sub-items its word takes, New
// Under:, Text:, and Note:, Changed Text: and Note:, Removed Note: alone,
// and each word's where its word does not read; a first line with an ID and
// a fingerprint and no ", was " between them is told so; and the change
// that holds no list is offered its items or the section taken out.
// Followed, each mend leads to an item the check takes.
func TestAFirstLinesMendNamesTheSubItemsItsWordTakes(t *testing.T) {
	takes := map[string][]string{WordNew: {LabelUnder, LabelText, LabelNote}, WordChanged: {LabelText, LabelNote}, WordRemoved: {LabelNote}}
	every := []string{WordNew, WordChanged, WordRemoved}
	for _, tc := range []struct {
		name, change, problem string
		words                 []string
	}{
		{"a candidate in marks", "- New **CODE-candidate-1**\n", `the item "New **CODE-candidate-1**" names no candidate's ID`, []string{WordNew}},
		{"no , was on a Changed item", "- Changed CODE-3 was 3f9a2c1e0b7d\n  - Under: Behaviours\n  - Text: Reworded.\n", "the item Changed CODE-3 gives no , was between its ID and its fingerprint", []string{WordChanged}},
		{"no , was on a Removed item", "- Removed CODE-2 was 0b7d3f9a2c1e\n", "the item Removed CODE-2 gives no , was between its ID and its fingerprint", []string{WordRemoved}},
		{"a comma and no was", "- Removed CODE-2, 0b7d3f9a2c1e\n  - Note: Gone.\n", "the item Removed CODE-2 gives no , was between its ID and its fingerprint", []string{WordRemoved}},
		{"no ID after Removed", "- Removed the second\n", `the item "Removed the second" names no statement's ID`, []string{WordRemoved}},
		{"no fingerprint after , was", "- Changed CODE-3, was\n", "the item Changed CODE-3 gives no fingerprint after , was", []string{WordChanged}},
		{"a fingerprint in other letters", "- Removed CODE-2 0B7D3F9A2C1E\n", "the item Removed CODE-2 is followed by", []string{WordRemoved}},
		{"text after a candidate", "- New CODE-candidate-1 trailing\n", "the item New CODE-candidate-1 is followed by", []string{WordNew}},
		{"a word in other letters", "- removed CODE-2, was 0b7d3f9a2c1e\n", `an item of the spec change opens "removed"`, every},
		{"an item that is a heading", "- ## Changed CODE-3, was 3f9a2c1e0b7d\n", "an item of the spec change opens with a heading", every},
		{"no list", "<!-- nothing yet -->\n", "the spec change holds no list", every},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mend := problemOf(t, CheckSpecChange(changeOf(t, tc.change), nil), tc.problem).Mend
			for _, word := range every {
				if shown := strings.Contains(mend, "as "+word+" "); shown != slices.Contains(tc.words, word) {
					t.Errorf("the mend shows a %s item: %v\n%s", word, shown, mend)
				}
			}
			for _, word := range tc.words {
				item, labels := followed(t, mend, word)
				if !slices.Equal(labels, takes[word]) {
					t.Errorf("the mend names %v after its %s item, want %v:\n%s", labels, word, takes[word], mend)
				}
				if found := CheckSpecChange(changeOf(t, item), nil); len(found) != 0 {
					t.Errorf("the %s item the mend leads to:\n%s%s", word, item, strings.Join(kinds(found), "\n"))
				}
			}
			if takeOut := strings.Contains(mend, "take the section out, heading and all, where no studio living spec changes"); takeOut != (tc.name == "no list") {
				t.Errorf("the mend offers the section taken out: %v\n%s", takeOut, mend)
			}
		})
	}
}

// The mend of a sub-item, and of what a Text: holds, leads to a form the
// item's word takes: a sub-item none of an item's labels is told the labels
// its word takes, a Removed item's never offered a Text:; a block in a
// statement is never offered as an example, a sub-item; an empty Under: is
// told what to write after its label. Followed, each leads to a change the
// check takes against the spec.
func TestASubItemsMendLeadsToAFormItsItemTakes(t *testing.T) {
	spec, _ := CheckSpec([]byte(living("EXA")), builtinForm(t))
	const removed = "- Removed EXA-2, was 0b7d3f9a2c1e\n"
	const changed = "- Changed EXA-3, was 3f9a2c1e0b7d\n"
	for _, tc := range []struct {
		name, change, problem string
		has, lacks            []string
		mended                string
	}{
		{"a sub-item none of a Removed item's", removed + "  - Because: it is folded.\n  - Note: Gone.\n", "the item Removed EXA-2 holds a sub-item that is none of Under:, Text:, and Note:",
			[]string{"a Removed item takes its sub-item Note: alone", "say the rest in it"}, []string{"Text:", "Under:"},
			removed + "  - Note: Gone, because it is folded.\n"},
		{"a label in other letters on a Removed item", removed + "  - note: Gone.\n", `the item Removed EXA-2 holds a sub-item opening "note:", not Note: as written here`,
			[]string{"Note:"}, []string{"Text:", "Under:"},
			removed + "  - Note: Gone.\n"},
		{"a label in other letters on a Changed item", changed + "  - text: Reworded.\n  - Note: Why.\n", `the item Changed EXA-3 holds a sub-item opening "text:", not Text: as written here`,
			[]string{"a Changed item takes its sub-items Text: and Note: alone", "make an example of the statement a sub-item of its Text:"}, []string{"Under:"},
			changed + "  - Text: Reworded.\n  - Note: Why.\n"},
		{"a second paragraph in Text:", changed + "  - Text: Reworded.\n\n    A rule of its own.\n  - Note: Why.\n", "the statement EXA-3 holds a second paragraph",
			[]string{"as a statement of its own, a New item"}, []string{"as an example"},
			changed + "  - Text: Reworded.\n  - Note: Why.\n- New EXA-candidate-1\n  - Under: Deeper\n  - Text: A rule of its own.\n  - Note: Split from EXA-3.\n"},
		{"code in Text:", changed + "  - Text: Reworded.\n\n    ```\n    saasy run\n    ```\n  - Note: Why.\n", "the statement EXA-3 holds code",
			[]string{"write code as a code span in the paragraph"}, []string{"as an example"},
			changed + "  - Text: Reworded, by `saasy run`.\n  - Note: Why.\n"},
		{"an empty Under:", "- New EXA-candidate-1\n  - Under:\n  - Text: A rule.\n  - Note: Why.\n", "the item New EXA-candidate-1's Under: is empty",
			[]string{"write after Under: the heading of the spec the statement joins, by its text"}, []string{"and the heading"},
			"- New EXA-candidate-1\n  - Under: Deeper\n  - Text: A rule.\n  - Note: Why.\n"},
		{"an empty Note:", removed + "  - Note:\n", "the item Removed EXA-2's Note: is empty",
			[]string{"write after Note: what the change does to the statement and why"}, []string{"Note: and"},
			removed + "  - Note: Folded into EXA-1.\n"},
		{"Text: opening with its ID in bold", changed + "  - Text: **EXA-3** Reworded.\n  - Note: Why.\n", `the item Changed EXA-3's Text: opens with "EXA-3" in bold`,
			[]string{"write the statement's text alone after its label"}, []string{"::"},
			changed + "  - Text: Reworded.\n  - Note: Why.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mend := problemOf(t, CheckSpecChange(changeOf(t, tc.change), &spec), tc.problem).Mend
			for _, words := range tc.has {
				if !strings.Contains(mend, words) {
					t.Errorf("the mend lacks %q: %s", words, mend)
				}
			}
			for _, words := range tc.lacks {
				if strings.Contains(mend, words) {
					t.Errorf("the mend holds %q: %s", words, mend)
				}
			}
			if found := CheckSpecChange(changeOf(t, tc.mended), &spec); len(found) != 0 {
				t.Errorf("the change the mend leads to: %s", strings.Join(kinds(found), "\n"))
			}
		})
	}
}
