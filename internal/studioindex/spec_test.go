package studioindex

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/templates"
)

// builtinForm is the form the built-in spec template holds a living spec to,
// in a project of the tests' ticket prefix.
func builtinForm(t *testing.T) SpecForm {
	t.Helper()
	raw, _, err := templates.Read(templates.Set{}, templates.SpecFile)
	if err != nil {
		t.Fatal(err)
	}
	return FormOf(raw, "ex")
}

// livingHead is a living spec's front matter, title, purpose, and table of
// contents, of the code given, lines 1 to 13.
func livingHead(code string, last int) string {
	return "---\ncode: " + code + "\nlast-number: " + strconv.Itoa(last) + "\nlayer: framework\nkeeps-guarantee: yes\n---\n\n" +
		"# Starting a session\n\nThe runner starts a Builder's session.\n\n- [Scope](#scope)\n- [Behaviours](#behaviours)\n\n"
}

// living is a living spec that passes whole: every heading of the template
// in its order, statements under two of them and under a deeper heading
// beneath one, prose and a comment between statements, an example under an
// example, each Test: form, and bold that is no ID elsewhere.
func living(code string) string {
	return livingHead(code, 3) + // 1-13
		"## What failure looks like here\n\nA run that never starts.\n\n" + // 14
		"## Scope\n\nIn: the session's start. Out: **the gate**.\n\n" + // 18
		"## Behaviours\n\nProse between the statements.\n\n<!-- a comment -->\n\n" + // 22
		"- **" + code + "-1** A run starts *one* session.\n" + // 28
		"  - Given a ready ticket, one session starts.\n" +
		"    - Its run ID is on the record.\n" +
		"  - Test: `internal/run` `TestARunStartsOneSession`\n\n" +
		"### Deeper\n\n" + // 33
		"- **" + code + "-3** A deeper statement.\n  - Test: cmd/saasy/testdata/script/run.txtar\n\n" + // 35
		"## Invariants\n\n- **" + code + "-2** No session outlives its run.\n  - Test: none, ex-0a1b2c3\n\n" + // 38
		"## Interfaces\n\n## Failure handling\n\n## Decisions\n\nThe decisions behind it.\n\n" +
		"## Open questions\n\n- **Bold** an open item.\n"
}

// kinds are the kinds of problems, each with the first words of its text.
func kinds(found []Problem) []string {
	var out []string
	for _, p := range found {
		out = append(out, string(p.Kind)+": "+p.Text)
	}
	return out
}

// holdsAll reports whether found holds a problem of each want, a kind and
// words of its text, and no other.
func holdsAll(found []Problem, want ...string) bool {
	if len(found) != len(want) {
		return false
	}
	for _, w := range want {
		kind, words, _ := strings.Cut(w, ": ")
		if !slices.ContainsFunc(found, func(p Problem) bool { return string(p.Kind) == kind && strings.Contains(p.Text, words) && p.Mend != "" }) {
			return false
		}
	}
	return true
}

// A living spec of the template's form passes whole, its fields, its title,
// and each statement read with its line, the Test: line naming a backlog
// ticket said as a test owed.
func TestALivingSpecPassesWhole(t *testing.T) {
	spec, found := CheckSpec([]byte(living("EXA")), builtinForm(t))
	if !holdsAll(found, "test-owed: line 42: the statement EXA-2 has no test yet: its Test: line names the backlog ticket ex-0a1b2c3") {
		t.Errorf("problems:\n%s", strings.Join(kinds(found), "\n"))
	}
	var ids []string
	for _, st := range spec.Statements {
		ids = append(ids, st.ID+"@"+strconv.Itoa(st.Line))
	}
	if spec.Code != "EXA" || spec.LastNumber != 3 || spec.Layer != "framework" || spec.Title != "Starting a session" || !slices.Equal(ids, []string{"EXA-1@29", "EXA-3@36", "EXA-2@41"}) {
		t.Errorf("spec %+v, statements %v", spec, ids)
	}
}

// The front matter is read by the strict reader and held to the living
// spec's fields: code capital letters but EX, last-number a whole number,
// layer present, keeps-guarantee yes or no and present on a framework spec,
// no other field.
func TestALivingSpecsFrontMatterIsHeldToItsFields(t *testing.T) {
	body := strings.SplitN(living("EXA"), "---\n", 3)[2]
	for _, tc := range []struct{ name, front, want string }{
		{"another field", "code: EXA\nlast-number: 3\nlayer: handbook\nstatus: intact\n", `unknown-field: field "status" is not a living spec's`},
		{"no code", "last-number: 3\nlayer: handbook\n", `missing-field: missing field "code"`},
		{"no last-number", "code: EXA\nlayer: handbook\n", `missing-field: missing field "last-number"`},
		{"no layer", "code: EXA\nlast-number: 3\n", `missing-field: missing field "layer"`},
		{"a code in small letters", "code: exa\nlast-number: 3\nlayer: handbook\n", `not-an-id: its code "exa" is no spec's code`},
		{"a code with a digit", "code: EX2\nlast-number: 3\nlayer: handbook\n", `not-an-id: its code "EX2"`},
		{"a leading zero", "code: EXA\nlast-number: 03\nlayer: handbook\n", `unknown-value: field "last-number" is "03"`},
		{"a negative number", "code: EXA\nlast-number: -3\nlayer: handbook\n", `unknown-value: field "last-number" is "-3"`},
		{"a framework spec silent on the guarantee", "code: EXA\nlast-number: 3\nlayer: framework\n", `missing-field: missing field "keeps-guarantee"`},
		{"keeps-guarantee neither yes nor no", "code: EXA\nlast-number: 3\nlayer: handbook\nkeeps-guarantee: maybe\n", `unknown-value: field "keeps-guarantee" is "maybe"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, found := CheckSpec([]byte("---\n"+tc.front+"---\n"+body), builtinForm(t)); !holdsAll(found, tc.want, "test-owed: ") {
				t.Errorf("problems:\n%s\nwant %q", strings.Join(kinds(found), "\n"), tc.want)
			}
		})
	}
	if _, found := CheckSpec([]byte(living("EX")), builtinForm(t)); !holdsAll(found, `name-taken: its code "EX" is the one kept for examples`, "test-owed: ") {
		t.Errorf("the example code: %s", strings.Join(kinds(found), "\n"))
	}
	if _, found := CheckSpec([]byte(body), builtinForm(t)); !holdsAll(found, "not-plain: no front matter") {
		t.Errorf("no front matter: %s", strings.Join(kinds(found), "\n"))
	}
	if _, found := CheckSpec([]byte("---\ncode: [EXA]\nlast-number: 3\nlayer: handbook\n---\n"+body), builtinForm(t)); !holdsAll(found, `not-plain: field "code" uses YAML syntax`) {
		t.Errorf("a value in YAML's syntax: %s", strings.Join(kinds(found), "\n"))
	}
}

// The level-two headings are the template's, each once and in its order,
// deeper ones free; before the first, under the one title, the purpose
// paragraph and then the table of contents, a list, stand alone.
func TestALivingSpecsHeadingsAreTheTemplatesInItsOrder(t *testing.T) {
	good := living("EXA")
	for _, tc := range []struct {
		name, old, new string
		want           []string
	}{
		{"a heading missing", "## Interfaces\n\n", "", []string{`missing-field: it has no level-two heading "Interfaces"`}},
		{"a heading of its own", "## Decisions\n", "## Background\n\nWhy.\n\n## Decisions\n", []string{`shape: line 48: its heading "Background" is none of the spec template's`}},
		{"a heading twice", "## Decisions\n", "## Scope\n\n## Decisions\n", []string{`twice: line 48: its heading "Scope" stands twice, first at line 19`}},
		{"out of order", "## Interfaces\n\n## Failure handling\n", "## Failure handling\n\n## Interfaces\n", []string{`shape: line 46: its heading "Interfaces" comes after "Failure handling"`}},
		{"in other letters, a deeper heading free", "## Decisions\n", "## decisions\n\n#### Free\n", nil},
		{"no purpose", "The runner starts a Builder's session.\n\n", "", []string{"shape: line 8: no purpose paragraph stands under the title"}},
		{"no table of contents", "- [Scope](#scope)\n- [Behaviours](#behaviours)\n\n", "", []string{"shape: line 10: no table of contents, a list, follows the purpose"}},
		{"a block past them", "- [Behaviours](#behaviours)\n\n", "- [Behaviours](#behaviours)\n\nMore.\n\n", []string{"shape: line 15: a paragraph stands between the title and the first level-two heading"}},
		{"text before the title", "---\n\n# Starting", "---\nFirst.\n\n# Starting", []string{"shape: line 7: a paragraph stands before the title"}},
		{"a second title", "## Decisions\n", "# Another\n\n## Decisions\n", []string{`shape: line 48: a second level-one heading, "Another"`}},
		{"a deeper heading before the first level-two", "## What failure", "### Early\n\n## What failure", []string{`shape: line 15: its heading "Early" stands before the first level-two heading`}},
		{"no title", "# Starting a session\n\n", "", []string{"no-heading: ", "shape: line 8: a paragraph stands before the title"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := strings.Replace(good, tc.old, tc.new, 1)
			if spec == good && tc.old != "" {
				t.Fatalf("the row changes nothing")
			}
			if _, found := CheckSpec([]byte(spec), builtinForm(t)); !holdsAll(found, append(tc.want, "test-owed: ")...) {
				t.Errorf("problems:\n%s\nwant %q", strings.Join(kinds(found), "\n"), tc.want)
			}
		})
	}
}

// Every top-level item under a heading that holds statements, or under a
// deeper heading beneath one, is a statement, its ID in bold alone; an ID of
// the spec's code is numbered within its last-number, another code's taken
// for the sync to judge, a candidate's refused, one ID twice refused; and an
// ID in bold opening an item anywhere else, a block quote's lists among them,
// is refused.
func TestEveryItemUnderAStatementHeadingIsAStatement(t *testing.T) {
	good := living("EXA")
	const first = "- **EXA-1** A run starts *one* session.\n"
	for _, tc := range []struct {
		name, old, new string
		want           []string
	}{
		{"no bold", first, "- A run starts one session.\n", []string{`statement-form: line 29: a list item under "Behaviours" is no statement: it opens with no statement's ID in bold`}},
		{"bold that is no ID", first, "- **Starting** A run starts.\n", []string{`statement-form: line 29: a list item under "Behaviours" is no statement: it opens with "Starting" in bold`}},
		{"the ID not alone", first, "- **EXA-1**: A run starts.\n", []string{`statement-form: line 29: a list item under "Behaviours" is no statement: it opens with its ID "EXA-1" in bold and no space`}},
		{"a heading", first, "- ## **EXA-1** A run starts.\n", []string{`statement-form: line 29: a list item under "Behaviours" is no statement: it opens with a heading`}},
		{"a candidate", first, "- **EXA-candidate-1** A run starts.\n", []string{`not-an-id: line 29: the statement "EXA-candidate-1" holds a candidate's ID`}},
		{"one ID twice", "- **EXA-3** A deeper", "- **EXA-1** A deeper", []string{"twice: line 36: the statement EXA-1 stands twice, first at line 29"}},
		{"above its last-number", "- **EXA-3** A deeper", "- **EXA-4** A deeper", []string{"number-reused: line 36: the statement EXA-4 is numbered above the spec's last-number, 3"}},
		{"another code's, taken here", "- **EXA-3** A deeper", "- **EXB-9** A deeper", nil},
		{"an ID in bold under another heading", "- **Bold** an open item.", "- **EXA-7** an open item.", []string{`statement-form: line 54: "EXA-7" in bold opens a list item outside the statements`}},
		{"an ID in bold in an example", "    - Its run ID", "    - **EXA-8** Its run ID", []string{`statement-form: line 31: "EXA-8" in bold opens a list item outside the statements`}},
		{"an ID in bold in a block quote's list", "The decisions behind it.\n", "> - **EXA-9** quoted.\n", []string{`statement-form: line 50: "EXA-9" in bold opens a list item outside the statements`}},
		{"a candidate in bold elsewhere", "- **Bold** an open item.", "- **EXA-candidate-2** an open item.", []string{`statement-form: line 54: "EXA-candidate-2" in bold opens a list item outside the statements`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := strings.Replace(good, tc.old, tc.new, 1)
			if spec == good {
				t.Fatalf("the row changes nothing")
			}
			if _, found := CheckSpec([]byte(spec), builtinForm(t)); !holdsAll(found, append(tc.want, "test-owed: ")...) {
				t.Errorf("problems:\n%s\nwant %q", strings.Join(kinds(found), "\n"), tc.want)
			}
		})
	}
}

// A statement's own text is one paragraph, and so is each of its examples',
// an example's own sub-items held the same; a Test: line has nothing under
// it; every other block inside a statement is refused, naming its line; and
// between the statements stand paragraphs and HTML comments alone, beside
// their lists and deeper headings.
func TestWhatAStatementHolds(t *testing.T) {
	good := living("EXA")
	const test = "  - Test: `internal/run` `TestARunStartsOneSession`\n"
	for _, tc := range []struct {
		name, old, new string
		want           []string
	}{
		{"a second paragraph", test, test + "\n  A second paragraph.\n", []string{"statement-form: line 34: the statement EXA-1 holds a second paragraph"}},
		{"a code block", test, test + "\n  ```\n  code\n  ```\n", []string{"statement-form: line 34: the statement EXA-1 holds code"}},
		{"a table", test, test + "\n  | a | b |\n  |---|---|\n", []string{"statement-form: line 34: the statement EXA-1 holds a table"}},
		{"a block quote", test, test + "\n  > quoted\n", []string{"statement-form: line 34: the statement EXA-1 holds a block quote"}},
		{"an HTML comment inside it", test, test + "\n  <!-- inside -->\n", []string{"statement-form: line 34: the statement EXA-1 holds an HTML comment"}},
		{"an example's second paragraph", "    - Its run ID is on the record.\n", "    - Its run ID is on the record.\n\n      More of it.\n", []string{"statement-form: line 33: an example of the statement EXA-1 holds a second paragraph"}},
		{"a Test: line with a sub-item", test, "  - Test: `internal/run` `TestARunStartsOneSession`\n    - more\n", []string{"statement-form: line 32: the Test: line of the statement EXA-1 holds more under it"}},
		{"a Test: line under an example", "    - Its run ID is on the record.\n", "    - Test: `internal/run` `TestOther`\n", []string{"statement-form: line 31: a Test: line of the statement EXA-1 stands under one of its examples"}},
		{"a table between statements", "Prose between the statements.\n", "| a | b |\n|---|---|\n", []string{`statement-form: line 25: a table stands between the statements under "Behaviours"`}},
		{"code between statements under a deeper heading", "### Deeper\n\n", "### Deeper\n\n```\ncode\n```\n\n", []string{`statement-form: line 36: code stands between the statements under "Behaviours"`}},
		{"a table under a heading that holds none", "A run that never starts.\n", "| a | b |\n|---|---|\n", nil},
		{"a comment with text after it between statements", "<!-- a comment -->\n", "<!-- a comment --> shown\n", []string{`statement-form: line 27: a block quote, HTML, or another block stands between the statements under "Behaviours"`}},
		{"a comment with HTML after it inside a statement", test, test + "\n  <!-- inside --><b>shown</b>\n", []string{"statement-form: line 34: the statement EXA-1 holds a block quote, HTML, or another block"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := strings.Replace(good, tc.old, tc.new, 1)
			if spec == good {
				t.Fatalf("the row changes nothing")
			}
			if _, found := CheckSpec([]byte(spec), builtinForm(t)); !holdsAll(found, append(tc.want, "test-owed: ")...) {
				t.Errorf("problems:\n%s\nwant %q", strings.Join(kinds(found), "\n"), tc.want)
			}
		})
	}
}

// Each statement has one or more Test: lines, each a package's path and a
// test's name, a script test's file, or none and a ticket of the project's
// prefix.
func TestEachStatementNamesItsTests(t *testing.T) {
	good := living("EXA")
	const test = "  - Test: `internal/run` `TestARunStartsOneSession`\n"
	for _, tc := range []struct {
		name, line, want string
	}{
		{"none", "", "statement-form: line 29: the statement EXA-1 has no Test: line"},
		{"two of them", test + "  - Test: internal/run/cmd_test.go\n", ""},
		{"a folder alone", "  - Test: internal/run\n", `statement-form: line 32: the Test: line of the statement EXA-1 names "internal/run", which is no test`},
		{"three words", "  - Test: internal/run TestA TestB\n", "statement-form: line 32: the Test: line of the statement EXA-1 names"},
		{"a path out", "  - Test: ../run TestA\n", "statement-form: line 32: the Test: line"},
		{"a name that is no test's", "  - Test: internal/run Test-A\n", "statement-form: line 32: the Test: line"},
		{"another project's ticket", "  - Test: none, qa-0a1b2c3\n", `statement-form: line 32: the Test: line of the statement EXA-1 names "qa-0a1b2c3", which is no ticket of the project`},
		{"none with no ticket", "  - Test: none\n", `statement-form: line 32: the Test: line of the statement EXA-1 names "none"`},
		{"code spans over two lines", "  - Test: `internal/run`\n    `TestARunStartsOneSession`\n", ""},
		{"its label in small letters", "  - test: `internal/run` `TestA`\n", `statement-form: line 32: the Test: line of the statement EXA-1 opens "test:", not Test: as written here`},
		{"its label in bold", "  - **Test:** `internal/run` `TestA`\n", `statement-form: line 32: the Test: line of the statement EXA-1 opens "**Test:**"`},
		{"its label in a code span", "  - `Test:` internal/run TestA\n", "statement-form: line 32: the Test: line of the statement EXA-1 opens \"`Test:`\""},
		{"a link", "  - Test: [internal/run](run.md) TestA\n", "statement-form: line 32: the Test: line of the statement EXA-1 holds a mark, a link, or an escape"},
		{"emphasis", "  - Test: internal/run *TestA*\n", "statement-form: line 32: the Test: line of the statement EXA-1 holds a mark, a link, or an escape"},
		{"an escape", "  - Test: internal/run Test\\_A\n", "statement-form: line 32: the Test: line of the statement EXA-1 holds a mark, a link, or an escape"},
		{"a ... part", "  - Test: internal/run/... TestA\n", `statement-form: line 32: the Test: line of the statement EXA-1 names "internal/run/... TestA", which is no test`},
		{"a script test under a ... part", "  - Test: cmd/.../run.txtar\n", `statement-form: line 32: the Test: line of the statement EXA-1 names "cmd/.../run.txtar", which is no test`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := []string{"test-owed: "}
			if tc.want != "" {
				want = append(want, tc.want)
			}
			if _, found := CheckSpec([]byte(strings.Replace(good, test, tc.line, 1)), builtinForm(t)); !holdsAll(found, want...) {
				t.Errorf("problems:\n%s\nwant %q", strings.Join(kinds(found), "\n"), tc.want)
			}
		})
	}
}

// A sub-item whose own text is a heading is no Test: line and no example,
// whatever its text: the statement is refused for it and for having no
// Test: line.
func TestAHeadingSubItemIsNoTestLine(t *testing.T) {
	spec := strings.Replace(living("EXA"), "  - Test: `internal/run` `TestARunStartsOneSession`\n", "  - ## Test: `internal/run` `TestARunStartsOneSession`\n", 1)
	_, found := CheckSpec([]byte(spec), builtinForm(t))
	if !holdsAll(found, "statement-form: line 32: an example of the statement EXA-1 is no paragraph", "statement-form: line 29: the statement EXA-1 has no Test: line", "test-owed: ") {
		t.Errorf("problems:\n%s", strings.Join(kinds(found), "\n"))
	}
}

// Every refusal of a living spec names its line: a front-matter problem its
// field's, or the front matter's lines for a field missing; a missing
// level-two heading the line it belongs before, or the file's last; and a
// spec whose first heading is of level two is told so.
func TestEveryRefusalOfALivingSpecNamesItsLine(t *testing.T) {
	good := living("EXA")
	for _, tc := range []struct {
		name, old, new, want, mend string
	}{
		{"a field it does not know", "layer: framework\n", "layer: framework\nstatus: intact\n", `unknown-field: line 5: field "status" is not a living spec's`, ""},
		{"a field missing", "code: EXA\n", "", `missing-field: lines 1 to 5: missing field "code"`, ""},
		{"keeps-guarantee missing", "keeps-guarantee: yes\n", "", `missing-field: lines 1 to 5: missing field "keeps-guarantee"`, ""},
		{"a code in small letters", "code: EXA\n", "code: exa\n", `not-an-id: line 2: its code "exa"`, ""},
		{"the examples' code", "code: EXA\n", "code: EX\n", `name-taken: line 2: its code "EX"`, ""},
		{"a last-number with a leading zero", "last-number: 3\n", "last-number: 03\n", `unknown-value: line 3: field "last-number" is "03"`, ""},
		{"keeps-guarantee neither", "keeps-guarantee: yes\n", "keeps-guarantee: maybe\n", `unknown-value: line 5: field "keeps-guarantee"`, ""},
		{"a value in YAML's syntax", "layer: framework\n", "layer: [framework]\n", `not-plain: line 4: field "layer" uses YAML syntax`, ""},
		{"no front matter", "---\ncode: EXA\nlast-number: 3\nlayer: framework\nkeeps-guarantee: yes\n---\n", "", "not-plain: line 1: no front matter", ""},
		{"a control character", "The runner starts", "The runner\x07 starts", "not-plain: line 10: control character", ""},
		{"a heading missing before another", "## Interfaces\n\n", "", `missing-field: line 44: it has no level-two heading "Interfaces"`, "add ## Interfaces before line 44, in the template's order"},
		{"the last heading missing", "## Open questions\n\n- **Bold** an open item.\n", "", `missing-field: line 51: it has no level-two heading "Open questions"`, "add ## Open questions at the file's end"},
		{"its first heading of level two", "# Starting a session\n\n", "", `no-heading: line 13: its first heading, "What failure looks like here", is of level 2`, "begin the text after the front matter with the area's title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := strings.Replace(good, tc.old, tc.new, 1)
			if spec == good {
				t.Fatal("the row changes nothing")
			}
			_, found := CheckSpec([]byte(spec), builtinForm(t))
			kind, words, _ := strings.Cut(tc.want, ": ")
			i := slices.IndexFunc(found, func(p Problem) bool { return string(p.Kind) == kind && strings.HasPrefix(p.Text, words) })
			if i < 0 || !strings.HasPrefix(found[i].Mend, tc.mend) {
				t.Errorf("problems:\n%s\nwant one opening %q, its mend opening %q", strings.Join(kinds(found), "\n"), tc.want, tc.mend)
			}
		})
	}
	if _, found := CheckSpec([]byte("---\ncode: EXA\nlast-number: 1\nlayer: handbook\n---\n"), builtinForm(t)); !slices.ContainsFunc(found, func(p Problem) bool {
		return p.Kind == NoHeading && strings.HasPrefix(p.Text, "line 5: no first heading")
	}) {
		t.Errorf("a spec with no heading: %s", strings.Join(kinds(found), "\n"))
	}
	// The sync reads a living spec's front matter as the check does.
	_, res := specsFound(t, map[string]string{"alpha.md": strings.Replace(good, "layer: framework\n", "layer: [framework]\n", 1)})
	if len(res.Problems) != 1 || res.Problems[0].Text != `line 4: field "layer" uses YAML syntax` {
		t.Errorf("the sync's front-matter problem: %+v", res.Problems)
	}
}

// The mends of a living spec lead where the next check passes: under its
// title the first block out of place is named once, and a purpose paragraph
// and a table of contents after it are not told to move; a block is sent
// under a heading that holds no statements; and a comment indented into a
// statement is told to stand between the statements.
func TestALivingSpecsMendsLeadWhereTheNextCheckPasses(t *testing.T) {
	good := living("EXA")
	const purpose, toc = "The runner starts a Builder's session.\n\n", "- [Scope](#scope)\n- [Behaviours](#behaviours)\n\n"
	for _, tc := range []struct {
		name, lead, want string
	}{
		{"code before the purpose", "```\ncode\n```\n\n" + purpose + toc, "shape: line 10: code stands between the title and the first level-two heading"},
		{"code between the purpose and the contents", purpose + "```\ncode\n```\n\n" + toc, "shape: line 12: code stands between the title and the first level-two heading"},
		{"a second paragraph after the purpose", purpose + "More of it.\n\n" + toc, "shape: line 12: a paragraph stands between the title and the first level-two heading"},
		{"the contents before the purpose", toc + purpose, "shape: line 10: the table of contents stands before the purpose"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, found := CheckSpec([]byte(strings.Replace(good, purpose+toc, tc.lead, 1)), builtinForm(t))
			if !holdsAll(found, tc.want, "test-owed: ") {
				t.Errorf("problems:\n%s\nwant %q alone", strings.Join(kinds(found), "\n"), tc.want)
			}
			for _, p := range found {
				if p.Kind == Shape && strings.Contains(p.Mend, "the template's headings") {
					t.Errorf("a block sent under one of the template's headings: %q", p.Mend)
				}
			}
		})
	}
	test := "  - Test: `internal/run` `TestARunStartsOneSession`\n"
	_, found := CheckSpec([]byte(strings.Replace(good, test, test+"\n  <!-- inside -->\n", 1)), builtinForm(t))
	if i := slices.IndexFunc(found, func(p Problem) bool { return strings.Contains(p.Text, "holds an HTML comment") }); i < 0 || !strings.Contains(found[i].Mend, "move a second paragraph or an HTML comment between the statements, out of the statement's indentation") {
		t.Errorf("a comment indented into a statement: %s", strings.Join(kinds(found), "\n"))
	}
	twice := strings.Replace(good, "- **EXA-3** A deeper", "- **EXA-1** A deeper", 1)
	if _, found := CheckSpec([]byte(twice), builtinForm(t)); !slices.ContainsFunc(found, func(p Problem) bool {
		return p.Kind == Twice && strings.Contains(p.Mend, "and raise last-number to it")
	}) {
		t.Errorf("one ID twice: %s", strings.Join(kinds(found), "\n"))
	}
}

// A candidate's ID is its code, -candidate-, and a positive whole number with
// no leading zero, read into its code and its number; a statement's and every
// other form are none.
func TestACandidatesIDIsReadIntoItsCodeAndItsNumber(t *testing.T) {
	if code, n, ok := ParseCandidateID("EXA-candidate-12"); !ok || code != "EXA" || n != 12 {
		t.Errorf("EXA-candidate-12 = %q, %d, %v", code, n, ok)
	}
	for _, s := range []string{"EXA-12", "EXA-candidate-0", "EXA-candidate-01", "exa-candidate-1", "EXA-candidate-", "-candidate-1", "EXA-Candidate-1", "EXA-candidate-1 ", "EX2-candidate-1"} {
		if code, n, ok := ParseCandidateID(s); ok {
			t.Errorf("%q read as a candidate's ID: %q, %d", s, code, n)
		}
	}
}

// A statement's fingerprint is the first 12 hex characters of the SHA-256
// of its ID, a line feed, its text beginning with its ID, its marks as
// written, and a line feed and the text of each example, nested ones in
// their order, its Test: lines left out. A line reflowed or a Test: line
// changed leaves it; a changed mark, an added example, and examples in
// another order change it.
func TestAStatementsFingerprintIsItsBytes(t *testing.T) {
	const bytes = "EXA-1\nEXA-1 A run starts *one* session.\nGiven a ready ticket, one session starts.\nIts run ID is on the record."
	sum := sha256.Sum256([]byte(bytes))
	const known = "667ad586d9c9"
	if hex.EncodeToString(sum[:])[:12] != known {
		t.Fatalf("the known fingerprint is not that of its bytes: %s", hex.EncodeToString(sum[:])[:12])
	}
	of := func(spec string) string {
		t.Helper()
		got, _ := CheckSpec([]byte(spec), builtinForm(t))
		if len(got.Statements) == 0 || got.Statements[0].ID != "EXA-1" {
			t.Fatalf("no first statement: %+v", got)
		}
		return got.Statements[0].Fingerprint
	}
	good := living("EXA")
	if got := of(good); got != known || Fingerprint("EXA-1", "EXA-1 A run starts *one* session.", []string{"Given a ready ticket, one session starts.", "Its run ID is on the record."}) != known {
		t.Fatalf("the fingerprint = %s, want %s", got, known)
	}
	for _, tc := range []struct {
		name, old, new string
		same           bool
	}{
		{"a line reflowed", "A run starts *one* session.\n", "A run starts\n    *one*   session.\n", true},
		{"a Test: line changed", "`TestARunStartsOneSession`", "`TestOneSessionStarts`", true},
		{"a Test: line added", "  - Test: `internal/run`", "  - Test: none, ex-0a1b2c3\n  - Test: `internal/run`", true},
		{"a mark changed", "*one*", "_one_", false},
		{"a mark taken off", "*one*", "one", false},
		{"an example added", "    - Its run ID", "    - Another.\n    - Its run ID", false},
		{"the examples' order", "  - Given a ready ticket, one session starts.\n    - Its run ID is on the record.\n", "  - Its run ID is on the record.\n    - Given a ready ticket, one session starts.\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := strings.Replace(good, tc.old, tc.new, 1)
			if spec == good {
				t.Fatalf("the row changes nothing")
			}
			if got := of(spec); (got == known) != tc.same {
				t.Errorf("fingerprint %s, known %s; same = %v", got, known, tc.same)
			}
		})
	}
}

// What a living spec's bytes hold of what is final once synced is read with
// no form: its code, its last-number, and every ID in bold opening an item.
func TestASpecsHeldIDsAreReadWithNoForm(t *testing.T) {
	h := HeldIn("runner", []byte(living("EXA")))
	if h.Name != "runner" || h.Code != "EXA" || h.LastNumber != 3 || !slices.Equal(h.IDs, []string{"EXA-1", "EXA-3", "EXA-2"}) {
		t.Errorf("held %+v", h)
	}
	if h := HeldIn("x", []byte("# No front matter\n\n- **EXA-1** x\n")); h.Code != "" || !slices.Equal(h.IDs, []string{"EXA-1"}) {
		t.Errorf("held with no front matter %+v", h)
	}
}
