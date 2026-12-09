package run

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// livingFile is a living spec's path under blueprints/, and livingSpec a
// living spec that passes: the template's headings in its order, a link that
// leads somewhere, statements of the EXA code, and a Test: line naming a
// backlog ticket, which refuses nothing at preflight.
const (
	livingFile = "specs/runner.md"
	livingSpec = "---\ncode: EXA\nlast-number: 2\nlayer: framework\nkeeps-guarantee: yes\n---\n\n" + // 1-7
		"# Starting a session\n\nThe runner starts a session, as [the architecture](../knowledge/architecture.md) says.\n\n- [Scope](#scope)\n\n" + // 8-13
		"## What failure looks like here\n\nA run that never starts.\n\n## Scope\n\nIn: the start.\n\n" + // 14-21
		"## Behaviours\n\n- **EXA-1** A run starts one session.\n  - Given a ready ticket, one session starts.\n  - Test: `internal/run` `TestARunStartsOneSession`\n\n" + // 22-27
		"## Invariants\n\n- **EXA-2** No session outlives its run.\n  - Test: none, ex-0a1b2c3\n\n" + // 28-32
		"## Interfaces\n\n## Failure handling\n\n## Decisions\n\n## Open questions\n"
)

// livingStudio is the fixture studio with the living spec in it, in a
// project of the tests' ticket prefix.
func livingStudio(t *testing.T) Studio {
	t.Helper()
	s := fixtureStudio(t)
	s.Prefix = "ex"
	writeStudio(t, s.Dir, "blueprints/"+livingFile, livingSpec)
	return s
}

// livingBody is a ticket's body whose spec row names the living spec.
var livingBody = strings.ReplaceAll(goodBody, specRow, "`"+livingFile+"` | Behaviours")

// A spec row naming a file directly in the specs folder names a living spec,
// held to the spec template whole, by itself and through the ticket that
// names it; a Test: line naming a backlog ticket refuses nothing, and a
// living spec of 400 lines is within its tier.
func TestALivingSpecPassesPreflight(t *testing.T) {
	t.Parallel()
	s := livingStudio(t)
	if problems := s.CheckSpec(livingFile); len(problems) != 0 {
		t.Errorf("the living spec: %v", problems)
	}
	if _, problems := s.CheckTicket(task("api", livingBody)); len(problems) != 0 {
		t.Errorf("a ticket naming the living spec: %v", problems)
	}
	long := strings.Replace(livingSpec, "## Open questions\n", "## Open questions\n"+strings.Repeat("More.\n", 400-strings.Count(livingSpec, "\n")), 1)
	writeStudio(t, s.Dir, "blueprints/"+livingFile, long)
	if n, problems := strings.Count(long, "\n"), s.CheckSpec(livingFile); n != 400 || len(problems) != 0 {
		t.Errorf("a living spec of %d lines: %v", n, problems)
	}
}

// Each refusal of a living spec names its file, its line, and what to write,
// by itself and through the ticket that names it: its front matter, its
// headings, its statements and what they hold, and, as every spec file, its
// links and its size budget.
func TestALivingSpecsRefusalsNameTheFileTheLineAndTheMend(t *testing.T) {
	t.Parallel()
	const where = "blueprints/" + livingFile + ": "
	for _, tc := range []struct{ name, old, new, want string }{
		{"the examples' code", "code: EXA\n", "code: EX\n", where + `line 2: its code "EX" is the one kept for examples; give the spec its area's own code`},
		{"a heading of its own", "## Decisions\n", "## Background\n\n## Decisions\n", where + `line 37: its heading "Background" is none of the spec template's (What failure looks like here, Scope, Behaviours`},
		{"no table of contents", "- [Scope](#scope)\n\n", "", where + "line 10: no table of contents, a list, follows the purpose; list the spec's headings"},
		{"a statement holding a table", "  - Test: `internal/run`", "  - Test: `internal/run` `TestA`\n\n  | a | b |\n  |---|---|\n  - Test: `internal/run`", where + "line 28: the statement EXA-1 holds a table; a statement holds its own paragraph and its sub-items alone"},
		{"a statement numbered past last-number", "**EXA-2**", "**EXA-3**", where + "line 30: the statement EXA-3 is numbered above the spec's last-number, 2; raise last-number to 3"},
		{"no Test: line", "  - Test: none, ex-0a1b2c3\n", "", where + "line 30: the statement EXA-2 has no Test: line; add a sub-item: write Test:"},
		{"a dangling link", "../knowledge/architecture.md", "../knowledge/gone.md", where + "the link to `../knowledge/gone.md` is dangling: no blueprints/knowledge/gone.md in the studio"},
		{"over its budget", "## Open questions\n", "## Open questions\n" + strings.Repeat("More.\n", 362), where + "is 401 lines, over its living-specs budget of 400: split its area into two areas, each a living spec of its own name and code: a statement the last synced commit holds keeps its ID as it moves, and one new since then is numbered in the code of the spec it lands in; where the last synced commit holds the spec, list its old code in blueprints/specs/retired.toml, and where it does not, write the spec as two areas, each numbering its own"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := livingStudio(t)
			spec := strings.Replace(livingSpec, tc.old, tc.new, 1)
			if spec == livingSpec {
				t.Fatal("the row changes nothing")
			}
			writeStudio(t, s.Dir, "blueprints/"+livingFile, spec)
			if problems := s.CheckSpec(livingFile); len(problems) != 1 || !strings.HasPrefix(problems[0].String(), tc.want) {
				t.Errorf("problems = %v\nwant one opening %q", problems, tc.want)
			}
			if _, viaTicket := s.CheckTicket(task("api", livingBody)); !holds(viaTicket, tc.want) {
				t.Errorf("through the ticket: %v\nwant one holding %q", viaTicket, tc.want)
			}
		})
	}
}

// The living specs' index, which the sync writes, is no spec: a spec row
// naming it is refused under the ticket, saying so, and neither CheckSpec nor
// FindSpec takes it as one.
func TestTheSpecsIndexIsNoSpec(t *testing.T) {
	t.Parallel()
	s := livingStudio(t)
	writeStudio(t, s.Dir, "blueprints/specs/index.md", "# Specs\n")
	const said = "it is the index `saasy studio sync` writes of the living specs, and no spec"
	_, problems := s.CheckTicket(task("api", strings.ReplaceAll(goodBody, specRow, "`specs/index.md` | whole")))
	if len(problems) != 1 || problems[0].Where != "ticket ex-3f9a1c2" || !strings.Contains(problems[0].What, "Inputs row `specs/index.md`: "+said) {
		t.Errorf("a ticket whose spec row names the index: %v", problems)
	}
	if problems := s.CheckSpec("specs/index.md"); len(problems) != 1 || !strings.Contains(problems[0].String(), "blueprints/specs/index.md: "+said) {
		t.Errorf("CheckSpec of the index: %v", problems)
	}
	if got, err := s.FindSpec("specs/index.md"); err == nil || !strings.Contains(err.Error(), said) {
		t.Errorf("FindSpec of the index: %q, %v", got, err)
	}
	if got, err := s.FindSpec("index"); err == nil || !strings.Contains(err.Error(), "no spec in blueprints/specs starts with") {
		t.Errorf("FindSpec of the index's name: %q, %v", got, err)
	}
}

// goodChange is a spec change of the living spec that passes, an item of each
// word, an example under a Changed item's Text:, and an HTML comment; its
// first line stands at line 23 of the body changeBody gives it.
const goodChange = "<!-- the change -->\n" + // 23
	"\n" +
	"- New EXA-candidate-1\n" + // 25
	"  - Under: Behaviours\n" +
	"  - Text: A run's session ends with the run.\n" +
	"  - Note: A rule the code keeps.\n" +
	"- Changed EXA-1, was 3f9a2c1e0b7d\n" + // 29
	"  - Text: A run starts one session, and one alone.\n" +
	"    - Given a ready ticket, one session starts.\n" +
	"  - Note: One alone.\n" +
	"- Removed EXA-2, was 0b7d3f9a2c1e\n" + // 33
	"  - Note: Folded into EXA-1.\n"

// changeBody is livingBody with a spec change after its Notes, its first line
// at line 23.
func changeBody(change string) string { return livingBody + "\n## Spec change\n\n" + change }

// A ticket whose spec row names a living spec has its spec change held to
// the change's form against that spec, each refusal naming the body, its
// line from the body's top, and what to write, and one refusal for each
// fault: the section one list, HTML comments aside; each item's first line
// plain, New and a candidate of the spec's code or Changed or Removed, an ID
// the spec gave, and a fingerprint's form; its sub-items Under:, Text:, and
// Note:, each once and as its word takes them, Under: naming a heading that
// holds statements or one beneath it; and Text: held as a statement is,
// with no Test: line.
func TestASpecChangeIsHeldToItsFormAgainstTheLivingSpec(t *testing.T) {
	t.Parallel()
	const at = "ticket ex-3f9a1c2: its body's line "
	deeper := func(spec string) string {
		return strings.Replace(spec, "## Behaviours\n\n", "## Behaviours\n\n### Starting\n\n", 1)
	}
	for _, tc := range []struct {
		name, old, new string
		spec           func(string) string
		want           []string
	}{
		{name: "each form", old: "", new: ""},
		{name: "Under: in other letters and space", old: "Under: Behaviours", new: "Under:   behaviours "},
		{name: "Under: naming a deeper heading", old: "Under: Behaviours", new: "Under: Starting", spec: deeper},
		{name: "another code's statement standing after a split", old: "Changed EXA-1,", new: "Changed EXB-7,", spec: func(spec string) string {
			return strings.Replace(spec, "## Invariants\n", "- **EXB-7** A statement moved here at a split.\n  - Test: `internal/run` `TestAMovedStatement`\n\n## Invariants\n", 1)
		}},
		{name: "lists parted by a comment", old: "- Removed", new: "\n<!-- and one removed -->\n\n- Removed"},

		{"a paragraph in the section", "<!-- the change -->\n", "Prose first.\n", nil, []string{at + "23: a paragraph stands in the spec change; a spec change is one list"}},
		{"code in the section", "<!-- the change -->\n", "```\ncode\n```\n", nil, []string{at + "23: code stands in the spec change"}},
		{"a heading in the section", "- Removed EXA-2", "### More\n\n- Removed EXA-2", nil, []string{at + "33: a heading stands in the spec change"}},
		{"a comment with text after it", "<!-- the change -->", "<!-- the change --> shown", nil, []string{at + "23: a block quote, HTML, or another block stands in the spec change"}},
		{"a table in the section", "<!-- the change -->\n", "| a | b |\n|---|---|\n", nil, []string{at + "23: a table stands in the spec change; a spec change is one list, an item per statement, HTML comments aside"}},
		{"a block quote in the section", "<!-- the change -->\n", "> Quoted.\n", nil, []string{at + "23: a block quote, HTML, or another block stands in the spec change; a spec change is one list, an item per statement, HTML comments aside"}},
		{"no list", goodChange, "<!-- nothing yet -->\n", nil, []string{at + "21: the spec change holds no list; list the change's statements, an item each: write the item's first line plain, as New EXA-candidate-1"}},
		{"an item's first line in marks", "- New EXA-candidate-1\n", "- New **EXA-candidate-1**\n", nil, []string{at + `25: the item "New **EXA-candidate-1**" names no candidate's ID, CODE-candidate-n, after New`}},
		{"its word in small letters", "- New EXA", "- new EXA", nil, []string{at + `25: an item of the spec change opens "new", not New, Changed, or Removed as written here`}},
		{"an item that is a heading", "- New EXA-candidate-1\n", "- ## New EXA-candidate-1\n", nil, []string{at + "25: an item of the spec change opens with a heading"}},
		{"a candidate of another code", "New EXA-candidate-1", "New EXB-candidate-1", nil, []string{at + "25: the item New EXB-candidate-1 names a candidate of the code EXB, and the spec's code is EXA; name it EXA-candidate-<n>"}},
		{"a candidate's number with a leading zero", "EXA-candidate-1\n", "EXA-candidate-01\n", nil, []string{at + `25: the item "New EXA-candidate-01" names no candidate's ID`}},
		{"a candidate where a statement's ID belongs", "Changed EXA-1,", "Changed EXA-candidate-2,", nil, []string{at + "29: the item Changed EXA-candidate-2 names a candidate's ID; write a new statement as a New item"}},
		{"no fingerprint", "Changed EXA-1, was 3f9a2c1e0b7d", "Changed EXA-1", nil, []string{at + "29: the item Changed EXA-1 gives no fingerprint after its ID"}},
		{"no , was before the fingerprint", "Removed EXA-2, was", "Removed EXA-2 was", nil, []string{at + "33: the item Removed EXA-2 gives no , was between its ID and its fingerprint; write the item's first line plain, as Removed EXA-14, was 3f9a2c1e0b7d, then its sub-item Note:"}},
		{"a fingerprint in capitals", "3f9a2c1e0b7d", "3F9A2C1E0B7D", nil, []string{at + `29: the item Changed EXA-1 gives "3F9A2C1E0B7D" after , was, which is no fingerprint`}},
		{"a fingerprint too short", "0b7d3f9a2c1e", "0b7d3f9a", nil, []string{at + `33: the item Removed EXA-2 gives "0b7d3f9a" after , was`}},
		{"a statement numbered past last-number", "Changed EXA-1,", "Changed EXA-3,", nil, []string{at + "29: the item Changed EXA-3 names a statement the spec never gave: its last-number is 2"}},
		{"another code's statement the spec lacks", "Changed EXA-1,", "Changed EXB-9,", nil, []string{at + "29: the item Changed EXB-9 names a statement of the code EXB, which does not stand in the spec, of the code EXA"}},
		{"one ID twice", "Removed EXA-2,", "Removed EXA-1,", nil, []string{at + "33: the change names EXA-1 twice, first at line 29"}},
		{"one candidate twice", "", "- New EXA-candidate-1\n  - Under: Invariants\n  - Text: Another.\n  - Note: Twice.\n", nil, []string{at + "35: the change names EXA-candidate-1 twice, first at line 25"}},
		{"no Note:", "  - Note: Folded into EXA-1.\n", "", nil, []string{at + "33: the item Removed EXA-2 has no Note:; add a sub-item, Note:"}},
		{"no Text: on New", "  - Text: A run's session ends with the run.\n", "", nil, []string{at + "25: the item New EXA-candidate-1 has no Text:"}},
		{"no Text: on Changed", "  - Text: A run starts one session, and one alone.\n    - Given a ready ticket, one session starts.\n", "", nil, []string{at + "29: the item Changed EXA-1 has no Text:"}},
		{"Text: on Removed", "  - Note: Folded", "  - Text: Gone.\n  - Note: Folded", nil, []string{at + "34: the item Removed EXA-2 holds Text:, which a Removed item does not take"}},
		{"no Under: on New", "  - Under: Behaviours\n", "", nil, []string{at + "25: the item New EXA-candidate-1 has no Under:"}},
		{"Under: on Changed", "  - Text: A run starts", "  - Under: Behaviours\n  - Text: A run starts", nil, []string{at + "30: the item Changed EXA-1 holds Under:, which a Changed item does not take"}},
		{"Under: naming no heading", "Under: Behaviours", "Under: Behaviors", nil, []string{at + `26: the item New EXA-candidate-1's Under: names "Behaviors", which is no heading of the spec that holds statements or stands beneath one; name one of the spec's headings that hold statements, or a deeper heading beneath one, by its text: Behaviours, Invariants, Interfaces, Failure handling`}},
		{"Under: naming a heading that holds none", "Under: Behaviours", "Under: Scope", nil, []string{at + `26: the item New EXA-candidate-1's Under: names "Scope"`}},
		{"Under: naming a heading two share", "Under: Behaviours", "Under: Starting", func(spec string) string {
			return strings.Replace(deeper(spec), "## Invariants\n\n", "## Invariants\n\n### Starting\n\n", 1)
		}, []string{at + `26: the item New EXA-candidate-1's Under: names "Starting", which the headings at lines 24 and 32 share`}},
		{"a sub-item twice", "  - Note: A rule the code keeps.\n", "  - Note: A rule the code keeps.\n  - Note: Again.\n", nil, []string{at + "29: the item New EXA-candidate-1 holds Note: twice, first at line 28"}},
		{"a label in small letters", "  - Note: A rule", "  - note: A rule", nil, []string{at + `28: the item New EXA-candidate-1 holds a sub-item opening "note:", not Note: as written here`}},
		{"a label in bold", "  - Note: A rule", "  - **Note:** A rule", nil, []string{at + `28: the item New EXA-candidate-1 holds a sub-item opening "**Note:**", not Note: as written here`}},
		{"a sub-item none of the three", "  - Note: A rule the code keeps.\n", "  - Note: A rule the code keeps.\n  - Because: it is.\n", nil, []string{at + "29: the item New EXA-candidate-1 holds a sub-item that is none of Under:, Text:, and Note:"}},
		{"a Test: line on an item", "  - Note: Folded into EXA-1.\n", "  - Note: Folded into EXA-1.\n  - Test: `internal/run` `TestA`\n", nil, []string{at + "35: the item Removed EXA-2 holds a Test: line; take it out: the fold takes a statement's test from the run's statements report"}},
		{"a comment indented into an item", "  - Note: Folded into EXA-1.\n", "  - Note: Folded into EXA-1.\n\n  <!-- inside -->\n", nil, []string{at + "36: the item Removed EXA-2 holds an HTML comment"}},
		{"an empty Under:", "Under: Behaviours", "Under:", nil, []string{at + "26: the item New EXA-candidate-1's Under: is empty"}},
		{"an empty Note:", "Note: A rule the code keeps.", "Note:", nil, []string{at + "28: the item New EXA-candidate-1's Note: is empty"}},
		{"a Note: of two paragraphs", "  - Note: One alone.\n", "  - Note: One alone.\n\n    A second paragraph.\n", nil, []string{at + "34: the item Changed EXA-1's Note: holds a second paragraph"}},
		{"a Note: with a sub-item", "  - Note: One alone.\n", "  - Note: One alone.\n    - more\n", nil, []string{at + "33: the item Changed EXA-1's Note: has a sub-item"}},
		{"an empty Text:", "Text: A run's session ends with the run.", "Text:", nil, []string{at + "27: the item New EXA-candidate-1's Text: holds no statement"}},
		{"Text: opening with an ID in bold", "Text: A run starts", "Text: **EXA-1** A run starts", nil, []string{at + `30: the item Changed EXA-1's Text: opens with "EXA-1" in bold`}},
		{"a Test: line under Text:", "  - Text: A run's session ends with the run.\n", "  - Text: A run's session ends with the run.\n    - Test: `internal/run` `TestA`\n", nil, []string{at + "28: the statement EXA-candidate-1 holds a Test: line; take it out"}},
		{"a Test: line in other letters", "    - Given a ready ticket, one session starts.\n", "    - TEST: a ready ticket.\n", nil, []string{at + "31: the statement EXA-1 holds a Test: line"}},
		{"a Test: line under an example", "    - Given a ready ticket, one session starts.\n", "    - Given a ready ticket, one session starts.\n      - Test: `internal/run` `TestA`\n", nil, []string{at + "32: a Test: line of the statement EXA-1 stands under one of its examples"}},
		{"a second paragraph in Text:", "  - Text: A run starts one session, and one alone.\n", "  - Text: A run starts one session, and one alone.\n\n    More of it.\n\n", nil, []string{at + "32: the statement EXA-1 holds a second paragraph"}},
		{"code in Text:", "  - Text: A run's session ends with the run.\n", "  - Text: A run's session ends with the run.\n\n    ```\n    code\n    ```\n\n", nil, []string{at + "29: the statement EXA-candidate-1 holds code"}},
		{"a block quote in Text:", "  - Text: A run's session ends with the run.\n", "  - Text: A run's session ends with the run.\n\n    > Quoted.\n\n", nil, []string{at + "29: the statement EXA-candidate-1 holds a block quote, HTML, or another block; a statement holds its own paragraph and its examples alone"}},
		{"HTML in Text:", "  - Text: A run's session ends with the run.\n", "  - Text: A run's session ends with the run.\n\n    <div>Shown.</div>\n\n", nil, []string{at + "29: the statement EXA-candidate-1 holds a block quote, HTML, or another block; a statement holds its own paragraph and its examples alone"}},
		{"a table in an example", "    - Given a ready ticket, one session starts.\n", "    - Given a ready ticket, one session starts.\n\n      | a | b |\n      |---|---|\n\n", nil, []string{at + "33: an example of the statement EXA-1 holds a table"}},
		{"an example that is a heading", "    - Given a ready", "    - ## Given a ready", nil, []string{at + "31: an example of the statement EXA-1 is no paragraph"}},
		{"an example opening with an ID in bold", "    - Given a ready", "    - **EXA-candidate-3** Given a ready", nil, []string{at + `31: "EXA-candidate-3" in bold opens an example of the statement EXA-1`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := livingStudio(t)
			if tc.spec != nil {
				writeStudio(t, s.Dir, "blueprints/"+livingFile, tc.spec(livingSpec))
				if problems := s.CheckSpec(livingFile); len(problems) != 0 {
					t.Fatalf("the spec the row writes: %v", problems)
				}
			}
			change := goodChange
			switch {
			case tc.old == "" && tc.new != "":
				change += tc.new
			case tc.old != "":
				change = strings.Replace(goodChange, tc.old, tc.new, 1)
				if change == goodChange {
					t.Fatal("the row changes nothing")
				}
			}
			_, problems := s.CheckTicket(task("api", changeBody(change)))
			if len(problems) != len(tc.want) {
				t.Fatalf("problems = %v\nwant %d holding %q", problems, len(tc.want), tc.want)
			}
			for i, want := range tc.want {
				if !strings.HasPrefix(problems[i].String(), want) {
					t.Errorf("problem %d = %q\nwant one opening %q", i+1, problems[i], want)
				}
			}
		})
	}
}

// A spec change names the living spec it changes: a body holding one with no
// spec row is refused, with its line; one whose spec row names an old spec,
// an S-file or a file of an S-folder, keeps its free form, unchecked.
func TestASpecChangeNamesTheLivingSpecItChanges(t *testing.T) {
	t.Parallel()
	s := livingStudio(t)
	noSpec := sectioned("## Inputs\n\n| Source | File | Section | Why |\n|---|---|---|---|\n| repo | `README.md` | whole | the file to fix |\n") + "\n## Spec change\n\n" + goodChange
	_, problems := s.CheckTicket(task("api", noSpec))
	if len(problems) != 1 || !strings.HasPrefix(problems[0].What, "its body's line 19: it holds a Spec change, and its Inputs table no spec row; a spec change names the living spec it changes in the ticket's spec row: add a spec row naming specs/<name>.md") {
		t.Errorf("a spec change with no spec row: %v", problems)
	}
	if _, problems := s.CheckTicket(task("api", strings.Replace(noSpec, "## Inputs\n\n| Source | File | Section | Why |\n|---|---|---|---|\n| repo | `README.md` | whole | the file to fix |\n", "", 1))); !holds(problems, "it holds a Spec change, and its Inputs table no spec row") {
		t.Errorf("a spec change with no Inputs section: %v", problems)
	}
	free := "\n## Spec change\n\nAnything, in the old free form: a paragraph,\n\n| a | table |\n|---|---|\n\n- and New nothing\n"
	for name, body := range map[string]string{"an old S-file": goodBody + free, "a file of an S-folder": strings.ReplaceAll(goodBody, specRow, "`"+stepFile+"` | "+aFolder+".1") + free} {
		if _, problems := s.CheckTicket(task("api", body)); len(problems) != 0 {
			t.Errorf("a spec change under %s's spec row: %v", name, problems)
		}
	}
}

// A ticket's spec row names a living spec as preflight reads its rows, which
// the bridge holds a spec-question's statement by; and its spec change's New
// and Changed IDs, never a Removed one's, are what its pull request names
// where the statements report lacks them. Under an old spec's row, a file of
// an S-folder's, or no spec row, there are none.
func TestALivingSpecsRowGivesItsSpecChangesIDs(t *testing.T) {
	t.Parallel()
	s := livingStudio(t)
	tk := task("api", changeBody(goodChange))
	rows, problems := s.CheckTicket(tk)
	if len(problems) != 0 || !livingRow(rows) {
		t.Fatalf("the living spec's row: %v, %v", rows, problems)
	}
	if got := changeIDs(tk, rows); !slices.Equal(got, []string{"EXA-candidate-1", "EXA-1"}) {
		t.Errorf("the change's New and Changed IDs: %v", got)
	}
	free := "\n## Spec change\n\n- New EXA-candidate-1\n"
	for name, body := range map[string]string{"an old S-file": goodBody + free, "a file of an S-folder": strings.ReplaceAll(goodBody, specRow, "`"+stepFile+"` | "+aFolder+".1") + free} {
		tk := task("api", body)
		rows, _ := s.CheckTicket(tk)
		if livingRow(rows) || changeIDs(tk, rows) != nil {
			t.Errorf("%s's row is read as a living spec's: %v", name, changeIDs(tk, rows))
		}
	}
	if livingRow(nil) {
		t.Error("no rows are read as a living spec's")
	}
}

// Where the living spec cannot be read, its own refusal stands and the spec
// change is held to its form alone, its IDs and its Under: not judged.
func TestASpecChangeOfASpecThatCannotBeReadIsHeldToItsForm(t *testing.T) {
	t.Parallel()
	change := strings.NewReplacer("Changed EXA-1,", "Changed EXA-9,", "Under: Behaviours", "Under: Nowhere", "  - Note: Folded into EXA-1.\n", "").Replace(goodChange)
	for name, spec := range map[string]func(Studio){
		"no front matter": func(s Studio) {
			writeStudio(t, s.Dir, "blueprints/"+livingFile, livingSpec[strings.Index(livingSpec, "# Starting"):])
		},
		"no file": func(s Studio) { _ = os.Remove(filepath.Join(s.Dir, "blueprints", livingFile)) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := livingStudio(t)
			spec(s)
			_, problems := s.CheckTicket(task("api", changeBody(change)))
			if len(problems) != 2 || !holds(problems, "ticket ex-3f9a1c2: its body's line 33: the item Removed EXA-2 has no Note:") || holds(problems, "EXA-9") || holds(problems, "Nowhere") {
				t.Errorf("problems = %v", problems)
			}
		})
	}
}

// A folder of the specs folder is an old spec only where an S-number names
// it: any other is refused by CheckSpec, as a spec row, a file in it among
// them, once, and by FindSpec, by its path or its name, its words saying a
// living spec is one Markdown file; the S-folders are held as before.
func TestAFolderNoSNumberNamesIsNoSpec(t *testing.T) {
	t.Parallel()
	s := livingStudio(t)
	writeStudio(t, s.Dir, "blueprints/specs/stray/index.md", goodSpec)
	const said = "it is a folder whose name is no S-number, which an old spec's folder is named by, and a living spec is one Markdown file, specs/<name>.md"
	if problems := s.CheckSpec("specs/stray"); len(problems) != 1 || problems[0].String() != "blueprints/specs/stray: "+said+": name that file, or an old spec's folder by its S-number" {
		t.Errorf("CheckSpec of the folder: %v", problems)
	}
	for _, file := range []string{"specs/stray", "specs/stray/index.md"} {
		_, problems := s.CheckTicket(task("api", strings.ReplaceAll(goodBody, specRow, "`"+file+"` | whole")))
		if len(problems) != 1 || !strings.Contains(problems[0].What, "Inputs row `"+file+"`: "+said) {
			t.Errorf("a spec row naming %s: %v", file, problems)
		}
	}
	for _, ref := range []string{"specs/stray", "stray", "Stray"} {
		if got, err := s.FindSpec(ref); err == nil || !strings.Contains(err.Error(), "specs/stray: "+said) {
			t.Errorf("FindSpec(%q) = %q, %v", ref, got, err)
		}
	}
	if problems := s.CheckSpec(folderFile); len(problems) != 0 {
		t.Errorf("an S-folder: %v", problems)
	}
}

// FindSpec finds a living spec by its path, by its name, or by its code, in
// any letter case, beside the old specs it finds as before.
func TestFindSpecFindsALivingSpecByItsNameOrItsCode(t *testing.T) {
	t.Parallel()
	s := livingStudio(t)
	writeStudio(t, s.Dir, "blueprints/specs/other.md", strings.Replace(livingSpec, "code: EXA", "code: EXB", 1))
	for _, ref := range []string{livingFile, "runner", "Runner", "EXA", "exa"} {
		if got, err := s.FindSpec(ref); err != nil || got != livingFile {
			t.Errorf("FindSpec(%q) = %q, %v", ref, got, err)
		}
	}
	if got, err := s.FindSpec(aSpec); err != nil || got != specFile {
		t.Errorf("FindSpec of an old spec's ID = %q, %v", got, err)
	}
	for _, ref := range []string{"run", "EX", "EXC"} {
		if got, err := s.FindSpec(ref); err == nil {
			t.Errorf("FindSpec(%q) = %q, found", ref, got)
		}
	}
}
