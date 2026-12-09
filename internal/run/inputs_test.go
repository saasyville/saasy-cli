package run

import (
	"reflect"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/markdown"
)

func TestParseInputsReadsTheTable(t *testing.T) {
	t.Parallel()
	text := "Intro.\n\n## Inputs\n\n" +
		"| Source | File | Section | Why |\n" +
		"|---|---|---|---|\n" +
		"| blueprints | `knowledge/architecture.md` | §8; Git and pull requests | the design |\n" +
		"| spec | " + specRow + " | what to build \\| and why |\n" +
		"| repo | `internal/thing/` | whole | the code |\n" +
		"\nText after the table.\n\n## Goal\n\n| Source | File | Section | Why |\n|---|---|---|---|\n| repo | not-an-input | whole | a table of another section |\n"
	rows, found, err := ParseInputs(text)
	if err != nil || !found {
		t.Fatalf("found %v, err %v", found, err)
	}
	want := []Row{
		{"blueprints", "knowledge/architecture.md", "§8; Git and pull requests", "the design"},
		{"spec", specFile, aSpec + ".1", "what to build | and why"},
		{"repo", "internal/thing/", "whole", "the code"},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %+v\nwant   %+v", rows, want)
	}
}

// A cell is read from its nodes: a code span's content, a link's text, bold's
// words, and a pipe escaped in the cell or in its code span, which stays in
// the cell; and the table is the first of the section's level-two Inputs
// heading wherever it stands, its header's words matched in any letter case.
func TestAnInputsCellIsReadFromItsNodes(t *testing.T) {
	t.Parallel()
	text := "## Goal\n\nFirst.\n\n### Inputs\n\n| Source | File | Section | Why |\n|---|---|---|---|\n| repo | a deeper heading's | whole | x |\n\n" +
		"## Inputs\n\n| source | FILE | Section | Why |\n|:--|--:|---|---|\n| **repo** | [`internal/a\\|b.go`](../a.md) | `whole` | the `x \\| y` and z \\| w |\n"
	rows, found, err := ParseInputs(text)
	want := []Row{{"repo", "internal/a|b.go", "whole", "the x | y and z | w"}}
	if err != nil || !found || !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %+v, found %v, err %v\nwant   %+v", rows, found, err, want)
	}
}

// Each refusal names its line: a section with no table, a header with no
// delimiter row under it being none; a header other than Source, File,
// Section, Why; and a row with other than four cells as its own line writes
// them, a long row's and a short row's, which the table itself pads or cuts.
func TestParseInputsRefusals(t *testing.T) {
	t.Parallel()
	head := "## Goal\n\nFirst.\n\n## Inputs\n\n"
	header := "| Source | File | Section | Why |\n|---|---|---|---|\n"
	for name, c := range map[string]struct{ text, want string }{
		"no table":           {head + "Just prose.\n", "line 5: the Inputs section holds no table"},
		"three columns":      {head + "| Source | File | Why |\n|---|---|---|\n", "line 7: the Inputs table has 3 columns"},
		"other column names": {head + "| Source | Path | Section | Why |\n|---|---|---|---|\n", `line 7: column 2 of the Inputs table is "Path"`},
		"no separator":       {head + "| Source | File | Section | Why |\n| repo | a | whole | b |\n", "line 5: the Inputs section holds no table"},
		"a short row":        {head + header + "| repo | a | whole |\n", "line 9: an Inputs row has 3 cells"},
		"a long row":         {head + header + "| repo | a | whole | b |\n| repo | a | whole | b | c |\n", "line 10: an Inputs row has 5 cells"},
		"prose right after":  {head + header + "| repo | a | whole | b |\nprose\n", "line 10: an Inputs row has 1 cells"},
		"header then prose":  {head + "| Source | File | Section | Why |\nprose\n", "holds no table"},
	} {
		_, found, err := ParseInputs(c.text)
		if !found || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: found %v, err %v; want an error naming %q", name, found, err, c.want)
		}
	}
	if _, found, err := ParseInputs("## Goal\n\nNo inputs here.\n"); found || err != nil {
		t.Errorf("a text with no Inputs section: found %v, err %v", found, err)
	}
	// A heading inside a fenced block is not a section, and a table there is
	// none.
	if _, found, _ := ParseInputs("```\n## Inputs\n```\n"); found {
		t.Error("an Inputs heading inside a fenced block was taken for the section")
	}
	if _, _, err := ParseInputs("## Inputs\n\n```\n" + header + "```\n"); err == nil || !strings.Contains(err.Error(), "holds no table") {
		t.Errorf("a table inside a fenced block was taken for the Inputs table: %v", err)
	}
	// An empty table is a table.
	rows, found, err := ParseInputs(head + header)
	if !found || err != nil || len(rows) != 0 {
		t.Errorf("an empty table: rows %v, found %v, err %v", rows, found, err)
	}
}

func TestSectionCellsNameHeadings(t *testing.T) {
	t.Parallel()
	const spec = "S-" + "001"
	heads := headingTexts(markdown.Parse([]byte("# " + spec + ".7 Gate\n\n## 8. Safeguards\n\n### Hooks and `saasy hook guard`\n\n## 10. Knowledge layout per repo\n\n```\n## Not a heading\n```\n\n# " + spec + ".70 Other\n")))
	for cell, missing := range map[string]string{
		"whole":                      "",
		"Whole":                      "",
		"8":                          "",
		"§8":                         "",
		"8.":                         "",
		"Safeguards":                 "",
		"safeguards":                 "",
		"8. Safeguards":              "",
		spec + ".7":                  "",
		spec + ".7 Gate":             "",
		"Hooks and saasy hook guard": "",
		"Hooks":                      "",
		"§8; §10":                    "",
		"Knowledge layout":           "",
		"1":                          "1",
		spec:                         "",
		spec + ".1":                  spec + ".1",
		"Safe":                       "Safe",
		"Not a heading":              "Not a heading",
		"the section this touches":   "the section this touches",
		"§8; §9; Missing":            "9,Missing",
		"":                           "(empty)",
		" ; ":                        "(empty)",
	} {
		if got := strings.Join(missingSections(heads, cell), ","); got != missing {
			t.Errorf("section cell %q: missing %q, want %q", cell, got, missing)
		}
	}
}

func TestLinksAreTheOnesThatPointAtFiles(t *testing.T) {
	t.Parallel()
	text := "See [the design](../knowledge/architecture.md#8-safeguards) and [a decision](<../knowledge/decisions/D-0 32.md>).\n" +
		"Not followed: [site](https://example.com/x.md), [mail](mailto:a@b.c), [here](#scope), [proto](//host/x), `[shown](not/followed.md)`.\n" +
		"```\n[in a block](also/not.md)\n```\n" +
		"<!--\n[in a comment](hidden/not.md)\n-->\n\n" +
		"An image ![diagram](img/flow%20one.png \"title\") counts.\n"
	got := links(markdown.Parse([]byte(text)))
	want := []string{"../knowledge/architecture.md", "../knowledge/decisions/D-0 32.md", "img/flow one.png"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("links = %q\nwant    %q", got, want)
	}
}
