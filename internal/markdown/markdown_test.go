package markdown

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// A document's title is its first heading at the top level, ATX or setext,
// never one in code, a block quote, a list, or HTML; and the paragraph right
// after it, its lines joined by a space, is what follows it.
func TestTheFirstHeadingIsReadOutsideCode(t *testing.T) {
	for _, tc := range []struct {
		name, body, title, following string
		line                         int
	}{
		{"first ATX heading", "text\n## First\n# Later\n", "First", "", 2},
		{"closing hashes", "# First ###\n", "First", "", 1},
		{"literal hash", "# C#\n", "C#", "", 1},
		{"inline Markdown kept", "# The `saasy` *command* | one\n", "The `saasy` *command* | one", "", 1},
		{"underlined heading", "First\n=====\nafter\n", "First", "after", 1},
		{"dash underline", "First\n-----\n", "First", "", 1},
		{"underlined over two lines", "First\nline\n===\n", "First line", "", 1},
		{"backtick code", "```md\n# Example\n```\n# First\n", "First", "", 4},
		{"tilde code", "~~~~md\n# Example\n~~~~\n# First\n", "First", "", 4},
		{"indented code", "    # Example\n\t# Example\n# First\n", "First", "", 3},
		{"a block quote and a list", "> # Quoted\n\n- # Listed\n\n# First\n", "First", "", 5},
		{"an HTML comment", "<!--\n# Hidden\n-->\n\n# First\n", "First", "", 5},
		{"only code", "```\n# Example\n```\n", "", "", 0},
		{"plain body", "body only\n", "", "", 0},
		{"its status line", "# Choice\n\n*Status: revised\n  by 2026-01-05-example-new-choice.*\n\nMore.\n", "Choice", "*Status: revised by 2026-01-05-example-new-choice.*", 1},
		{"a list after it", "# Choice\n- an item\n\nA paragraph.\n", "Choice", "", 1},
		{"a heading after it", "# Choice\n## Later\n", "Choice", "", 1},
		{"carriage returns", "# Choice\r\n\r\nits line\r\nand more\r\n", "Choice", "its line and more", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, ok := Parse([]byte(tc.body)).FirstHeading()
			if h.Text != tc.title || ok != (tc.title != "") || h.Following != tc.following || h.Line != tc.line {
				t.Errorf("heading = %+v, %v; want %q at line %d, following %q", h, ok, tc.title, tc.line, tc.following)
			}
		})
	}
}

// A tagged item opens with a bold title, in either form of bold, and a
// parenthesis holding a code span; it is read at any depth of lists and block
// quotes, each with its line, and never in code or HTML. Exact is the one
// form that holds a tag: the title, one space, and the parenthesis holding
// the code span alone.
func TestTaggedItemsAreReadAtAnyDepthOutsideCodeAndHTML(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		want      []TaggedItem
	}{
		{"one item", "- **Self-contained** (`self-contained`). The studio holds no output data.\n", []TaggedItem{{1, "self-contained", true}}},
		{"underscores", "- __Plain__ (`plain`). x\n", []TaggedItem{{1, "plain", true}}},
		{"each marker", "* **One** (`one`).\n\n+ **Two** (`two`).\n\n1. **Three** (`three`).\n2) **Four** (`four`).\n",
			[]TaggedItem{{1, "one", true}, {3, "two", true}, {5, "three", true}, {6, "four", true}}},
		{"nested", "- **Outer** (`outer`).\n  - **Inner** (`inner`).\n    1. **Deeper** (`deeper`).\n",
			[]TaggedItem{{1, "outer", true}, {2, "inner", true}, {3, "deeper", true}}},
		{"in a block quote", "> Quoted:\n>\n> - **Quoted** (`quoted`).\n", []TaggedItem{{3, "quoted", true}}},
		{"after front matter and prose", "# Handbook\n\n## Rules\n\nSome prose.\n\n- **Rule** (`rule`).\n", []TaggedItem{{7, "rule", true}}},
		{"in fenced code", "```\n- **In code** (`in-code`).\n```\n", nil},
		{"in indented code", "Prose.\n\n        - **In code** (`in-code`).\n", nil},
		{"in an HTML comment", "<!--\n- **Hidden** (`hidden`).\n-->\n", nil},
		{"no space before the parenthesis", "- **Tight**(`tight`). x\n", []TaggedItem{{1, "tight", false}}},
		{"two spaces before it", "- **Wide**  (`wide`). x\n", []TaggedItem{{1, "wide", false}}},
		{"words and code in the parenthesis", "- **Ours** (the mirror, `saasy publish`). x\n", []TaggedItem{{1, "saasy publish", false}}},
		{"code and more in it", "- **Two** (`one` and `two`). x\n", []TaggedItem{{1, "one", false}}},
		{"no parenthesis", "- **A rule with no tag**. Not one.\n", nil},
		{"a parenthesis closed before the code", "- **Words** (in a parenthesis) and `code` after it.\n", nil},
		{"no bold title first", "- plain item with `code` (`not-a-tag`)\n- *Emphasis* (`not-bold`)\n", nil},
		{"the parenthesis on the next line", "- **Title**\n  (`next-line`).\n", nil},
		{"bold that is not the item's", "**Title** (`not-an-item`).\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Parse([]byte(tc.doc)).TaggedItems(); !slices.Equal(got, tc.want) {
				t.Errorf("items %+v; want %+v", got, tc.want)
			}
		})
	}
}

// An item of a top-level list is read whole, as the document writes it: its
// sub-items, later paragraphs, lazy lines, and code with its closing fence.
// It ends where the parser ends it, so whatever block stands between two
// items or after the last is in neither, and blank lines at its end are left
// out. A sub-item is no item of its own, and a block quote's list, or one in
// code or HTML, holds none. An indented item loses its marker's indentation
// on every line. An item says how it opens where it is tagged itself, and not
// for a tagged item that opens inside it.
func TestATopLevelItemIsReadWholeAndEndsWhereTheParserEndsIt(t *testing.T) {
	type item struct {
		line, list  int
		source, tag string
	}
	one := item{1, 0, "- one\n", ""}
	for _, tc := range []struct {
		name, doc string
		want      []item
	}{
		{"none", "# Rules\n\nProse.\n", nil},
		{"two items", "- one\n- **Two** (`two`). x\n", []item{one, {2, 0, "- **Two** (`two`). x\n", "two"}}},
		{"no line break at the end", "- one\n- two", []item{one, {2, 0, "- two\n", ""}}},
		{"sub-items and a later paragraph", "- one\n  - inner\n\n  More.\nlazy\n\n\n- two\n", []item{{1, 0, "- one\n  - inner\n\n  More.\nlazy\n", ""}, {8, 0, "- two\n", ""}}},
		{"code to its closing fence", "- one\n\n  ```\n  - in code\n\n  # x\n  ```\n\nAfter.\n", []item{{1, 0, "- one\n\n  ```\n  - in code\n\n  # x\n  ```\n", ""}}},
		{"a code fence never closed", "- one\n  ```\n  code\n\n- two\n", []item{{1, 0, "- one\n  ```\n  code\n", ""}, {5, 0, "- two\n", ""}}},
		{"a comment inside the item", "- one\n  <!-- kept -->\n- two\n", []item{{1, 0, "- one\n  <!-- kept -->\n", ""}, {3, 0, "- two\n", ""}}},
		{"a heading after it", "- one\n# Next\n- two\n", []item{one, {3, 1, "- two\n", ""}}},
		{"an underlined heading after it", "- one\n\nNext\n====\n\n- two\n", []item{one, {6, 1, "- two\n", ""}}},
		{"a paragraph after it", "- one\n\nProse\nof two lines.\n\n- two\n", []item{one, {6, 1, "- two\n", ""}}},
		{"an HTML comment after it", "- one\n<!-- a note\nof two lines -->\n- two\n", []item{one, {4, 1, "- two\n", ""}}},
		{"an HTML comment holding an item", "- one\n\n<!--\n- **Hidden** (`hidden`).\n-->\n", []item{one}},
		{"HTML after it", "- one\n\n<div>\n- x\n</div>\n", []item{one}},
		{"a thematic break after it", "- one\n\n***\n\n- two\n", []item{one, {5, 1, "- two\n", ""}}},
		{"a table after it", "- one\n\n| a |\n| --- |\n| b |\n", []item{one}},
		{"a link's definition after it", "- one\n\n[x]: https://example.invalid\n\n- two\n", []item{one, {5, 1, "- two\n", ""}}},
		{"fenced code after it", "- one\n```\n- in code\n```\n", []item{one}},
		{"indented code after a heading", "- one\n\n# H\n\n        - in code\n", []item{one}},
		{"a block quote after it", "- one\n\n> - quoted\n", []item{one}},
		{"another marker after it", "- one\n* two\n1. three\n2) four\n", []item{one, {2, 1, "* two\n", ""}, {3, 2, "1. three\n", ""}, {4, 3, "2) four\n", ""}}},
		{"indented items", " - one\n   - inner\n\n   More.\n  - two\n\n    More.\n", []item{{1, 0, "- one\n  - inner\n\n  More.\n", ""}, {5, 0, "- two\n\n  More.\n", ""}}},
		{"carriage returns", "- one\r\n\r\n  More.\r\n\r\n- two\r\n", []item{{1, 0, "- one\r\n\r\n  More.\r\n", ""}, {5, 0, "- two\r\n", ""}}},
		{"a tagged item inside an item that is not", "- - **Inner** (`inner`). x\n", []item{{1, 0, "- - **Inner** (`inner`). x\n", ""}}},
		{"braces and wide characters", "- é {{.Name}} – x\n\n# é\n\n- two\n", []item{{1, 0, "- é {{.Name}} – x\n", ""}, {5, 1, "- two\n", ""}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []item
			for _, i := range Parse([]byte(tc.doc)).WholeItems() {
				tag := ""
				if i.Tag != nil {
					tag = i.Tag.Code
				}
				got = append(got, item{i.Line, i.List, i.Source, tag})
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("items %+v\nwant  %+v", got, tc.want)
			}
		})
	}
}

// A tagged item inside another item, tagged or not, or in a block quote is an
// inner one, at any depth; one of a top-level list is not.
func TestATaggedItemInsideAnItemOrAQuoteIsAnInnerOne(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		want      []TaggedItem
	}{
		{"top-level items", "- **One** (`one`).\n\nProse.\n\n1. **Two** (`two`).\n", nil},
		{"inside a tagged item", "- **One** (`one`).\n  - a step\n    - **Deep** (`deep`, x).\n", []TaggedItem{{3, "deep", false}}},
		{"inside an item with no tag", "- - **Inner** (`inner`).\n", []TaggedItem{{1, "inner", true}}},
		{"in a block quote", "- **One** (`one`).\n\n> - **Quoted** (`quoted`).\n", []TaggedItem{{3, "quoted", true}}},
		{"in an item's block quote", "- **One** (`one`).\n\n  > - **Quoted** (`quoted`).\n", []TaggedItem{{3, "quoted", true}}},
		{"in code", "- **One** (`one`).\n\n  ```\n  - **Code** (`code`).\n  ```\n", nil},
	} {
		if got := Parse([]byte(tc.doc)).InnerTaggedItems(); !slices.Equal(got, tc.want) {
			t.Errorf("%s: inner items %+v; want %+v", tc.name, got, tc.want)
		}
	}
}

// A document that is one list item and nothing beside it has no line outside
// that item, whatever the item holds; any other has the line of the first
// thing that is outside it, its first line where no list opens it.
func TestTheFirstLineOutsideADocumentsFirstItemIsFound(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		want      int
	}{
		{"one item", "- one\n", 0},
		{"one item and all it holds", "1. one\n\n   ```\n   code\n   ```\n\n   - inner\nlazy\n\n   # Its own\n", 0},
		{"a fence it never closes", "- one\n\n  ```\n  code\n", 0},
		{"a second item", "- one\n\n- two\n", 3},
		{"an item with another marker", "- one\n* two\n", 2},
		{"a fence short of its text", "1. one\n  ```\n  code\n", 2},
		{"a comment short of its text", "1. one\n  <!-- x\n", 2},
		{"a heading short of its text", "1. one\n  # x\n", 2},
		{"a paragraph", "- one\n\nProse.\n", 3},
		{"a list that opens nothing", "Prose.\n\n- one\n", 1},
		{"no words", "", 1},
	} {
		if got := Parse([]byte(tc.doc)).OutsideFirstItem(); got != tc.want {
			t.Errorf("%s: line %d; want %d", tc.name, got, tc.want)
		}
	}
}

// heading is a section as the tests compare it.
type heading struct {
	level int
	text  string
	line  int
}

func headings(d Document) []heading {
	var out []heading
	for _, s := range d.Sections() {
		out = append(out, heading{s.Level, s.Text, s.Line})
	}
	return out
}

// Every heading at a document's top level is a section, ATX and setext, with
// its level, its plain text, and its line; a heading in fenced or indented
// code, in an HTML comment, in a block quote, or in a list is none.
func TestSectionsAreTheTopLevelHeadingsByTheirPlainText(t *testing.T) {
	doc := "# Title\n" + // 1
		"\n" +
		"## `Goal` *now* [linked](x.md) ##\n" + // 3
		"\n" +
		"Spec change\n" + // 5
		"---\n" +
		"\n" +
		"### Deeper\n" + // 8
		"\n" +
		"```\n## Fenced\n```\n" + // 10
		"\n" +
		"    ## Indented\n" + // 14
		"\n" +
		"<!--\n## Hidden\n-->\n" + // 16
		"\n" +
		"> ## Quoted\n" + // 20
		"\n" +
		"- ## Listed\n" + // 22
		"\n" +
		"Two\nlines \\# escaped &amp; more\n===\n" // 24
	want := []heading{{1, "Title", 1}, {2, "Goal now linked", 3}, {2, "Spec change", 5}, {3, "Deeper", 8}, {1, "Two lines # escaped & more", 24}}
	if got := headings(Parse([]byte(doc))); !slices.Equal(got, want) {
		t.Errorf("sections %+v; want %+v", got, want)
	}
}

// A section runs from its heading to the next heading of its level or above:
// a deeper heading is inside it, and the document whole is every block.
func TestASectionRunsToTheNextHeadingOfItsLevelOrAbove(t *testing.T) {
	d := Parse([]byte("- before\n\n## A\n\n- one\n\n### B\n\n- two\n\n# C\n\n- three\n\n## D\n\n- four\n"))
	texts := func(s Section) []string {
		var out []string
		for _, it := range s.Items() {
			out = append(out, it.Text)
		}
		return out
	}
	want := map[string][]string{"A": {"one", "two"}, "B": {"two"}, "C": {"three", "four"}, "D": {"four"}}
	for _, s := range d.Sections() {
		if got := texts(s); !slices.Equal(got, want[s.Text]) {
			t.Errorf("section %s holds %q; want %q", s.Text, got, want[s.Text])
		}
	}
	if got := texts(d.Whole()); !slices.Equal(got, []string{"before", "one", "two", "three", "four"}) {
		t.Errorf("the document whole holds %q", got)
	}
}

// A list item with text is read at any depth, in a block quote too, by the
// text of its own paragraph; an item with none, or with a list alone, is none,
// and an item in fenced or indented code or in an HTML comment is none.
func TestItemsWithTextAreReadAtAnyDepthOutsideCode(t *testing.T) {
	doc := "## Acceptance\n" +
		"\n" +
		"- one `two`\n" + // 3
		"  - nested\n" + // 4
		"\n" +
		"1. numbered\n" + // 6
		"\n" +
		"- \n" +
		"-\n" +
		"  - under an empty one\n" + // 10
		"\n" +
		"```\n- fenced\n```\n" +
		"\n" +
		"<!--\n- hidden\n-->\n" +
		"\n" +
		"> - quoted\n" + // 20
		"\n" +
		"Prose.\n" +
		"\n" +
		"        - indented\n"
	var got []Item
	for _, s := range Parse([]byte(doc)).Sections() {
		got = s.Items()
	}
	want := []Item{{3, "one two"}, {4, "nested"}, {6, "numbered"}, {10, "under an empty one"}, {20, "quoted"}}
	if !slices.Equal(got, want) {
		t.Errorf("items %+v; want %+v", got, want)
	}
}

// A section's list items are read as a tree: each with its line, its own
// text as written and as plain text, the bold run its text opens with, and
// its sub-items in order at any depth, under a second paragraph too, a loose
// list read as a tight one; a list in code, in HTML, or in a block quote is
// none of the section's.
func TestListItemsAreReadAsATreeWithTheirTextAsWritten(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		want      []ListItem
	}{
		{"nested two deep", "- one\n  - one a\n    - one a i\n  - one b\n- two\n", []ListItem{
			{Line: 1, Written: "one", Text: "one", Items: []ListItem{
				{Line: 2, Written: "one a", Text: "one a", Items: []ListItem{{Line: 3, Written: "one a i", Text: "one a i"}}},
				{Line: 4, Written: "one b", Text: "one b"},
			}},
			{Line: 5, Written: "two", Text: "two"},
		}},
		{"bold alone before its text", "- **EX-14** The daemon claims.\n", []ListItem{
			{Line: 1, Written: "**EX-14** The daemon claims.", Text: "EX-14 The daemon claims.", Bold: "EX-14", Alone: true, Rest: "The daemon claims."},
		}},
		{"bold in underscores", "- __EX-14__ The daemon claims.\n", []ListItem{
			{Line: 1, Written: "__EX-14__ The daemon claims.", Text: "EX-14 The daemon claims.", Bold: "EX-14", Alone: true, Rest: "The daemon claims."},
		}},
		{"bold mid-text", "- The **EX-14** daemon.\n", []ListItem{
			{Line: 1, Written: "The **EX-14** daemon.", Text: "The EX-14 daemon."},
		}},
		{"bold with text right after it", "- **EX**-14 claims.\n- **EX-14**: claims.\n", []ListItem{
			{Line: 1, Written: "**EX**-14 claims.", Text: "EX-14 claims.", Bold: "EX", Rest: "-14 claims."},
			{Line: 2, Written: "**EX-14**: claims.", Text: "EX-14: claims.", Bold: "EX-14", Rest: ": claims."},
		}},
		{"bold alone with no text", "- **EX-14**\n", []ListItem{
			{Line: 1, Written: "**EX-14**", Text: "EX-14", Bold: "EX-14"},
		}},
		{"bold holding inline Markdown", "- **`EX` [14](x.md)** claims.\n", []ListItem{
			{Line: 1, Written: "**`EX` [14](x.md)** claims.", Text: "EX 14 claims.", Bold: "`EX` [14](x.md)", Alone: true, Rest: "claims."},
		}},
		{"bold before a line break", "- **EX-14**\n  claims.\n", []ListItem{
			{Line: 1, Written: "**EX-14** claims.", Text: "EX-14 claims.", Bold: "EX-14", Alone: true, Rest: "claims."},
		}},
		{"bold before code", "- **EX-14**`code` claims.\n", []ListItem{
			{Line: 1, Written: "**EX-14**`code` claims.", Text: "EX-14code claims.", Bold: "EX-14", Rest: "`code` claims."},
		}},
		{"bold before other inlines", "- **ID**[a](x.md) b\n- **ID**<br> b\n- **ID**<https://x.y> b\n- **ID**![i](i.png) b\n- **ID**_em_ b\n", []ListItem{
			{Line: 1, Written: "**ID**[a](x.md) b", Text: "IDa b", Bold: "ID", Rest: "[a](x.md) b"},
			{Line: 2, Written: "**ID**<br> b", Text: "ID b", Bold: "ID", Rest: "<br> b"},
			{Line: 3, Written: "**ID**<https://x.y> b", Text: "IDhttps://x.y b", Bold: "ID", Rest: "<https://x.y> b"},
			{Line: 4, Written: "**ID**![i](i.png) b", Text: "IDi b", Bold: "ID", Rest: "![i](i.png) b"},
			{Line: 5, Written: "**ID**_em_ b", Text: "IDem b", Bold: "ID", Rest: "_em_ b"},
		}},
		{"bold ending in other inlines", "- **[ID](x.md)** b\n- **a `ID`** b\n- **a *ID*** b\n- ****ID**** b\n- **ID*** b\n", []ListItem{
			{Line: 1, Written: "**[ID](x.md)** b", Text: "ID b", Bold: "[ID](x.md)", Alone: true, Rest: "b"},
			{Line: 2, Written: "**a `ID`** b", Text: "a ID b", Bold: "a `ID`", Alone: true, Rest: "b"},
			{Line: 3, Written: "**a *ID*** b", Text: "a ID b", Bold: "a *ID*", Alone: true, Rest: "b"},
			{Line: 4, Written: "****ID**** b", Text: "ID b", Bold: "**ID**", Alone: true, Rest: "b"},
			{Line: 5, Written: "**ID*** b", Text: "ID* b", Bold: "ID", Rest: "* b"},
		}},
		{"bold closing the text", "- **[ID](x.md)**\n- **`ID`**\n", []ListItem{
			{Line: 1, Written: "**[ID](x.md)**", Text: "ID", Bold: "[ID](x.md)"},
			{Line: 2, Written: "**`ID`**", Text: "ID", Bold: "`ID`"},
		}},
		{"no bold", "- The daemon claims.\n- *EX-14* emphasis.\n", []ListItem{
			{Line: 1, Written: "The daemon claims.", Text: "The daemon claims."},
			{Line: 2, Written: "*EX-14* emphasis.", Text: "EX-14 emphasis."},
		}},
		{"inline Markdown kept as written", "- **ID** Run `saasy run` per [the spec](s.md#x) &amp; \\*this\\*.\n", []ListItem{
			{Line: 1, Written: "**ID** Run `saasy run` per [the spec](s.md#x) &amp; \\*this\\*.", Text: "ID Run saasy run per the spec & *this*.",
				Bold: "ID", Alone: true, Rest: "Run `saasy run` per [the spec](s.md#x) &amp; \\*this\\*."},
		}},
		{"spread over lines", "- **ID** one\n    two\nthree\n", []ListItem{
			{Line: 1, Written: "**ID** one two three", Text: "ID one two three", Bold: "ID", Alone: true, Rest: "one two three"},
		}},
		{"a run of spaces", "-   **ID**   one\t two\n", []ListItem{
			{Line: 1, Written: "**ID** one two", Text: "ID   one\t two", Bold: "ID", Alone: true, Rest: "one two"},
		}},
		{"bold over two lines", "- **EX\n  14** claims.\n", []ListItem{
			{Line: 1, Written: "**EX 14** claims.", Text: "EX 14 claims.", Bold: "EX 14", Alone: true, Rest: "claims."},
		}},
		{"carriage returns", "- **ID** one\r\n  two\r\n- three\r\n", []ListItem{
			{Line: 1, Written: "**ID** one two", Text: "ID one two", Bold: "ID", Alone: true, Rest: "one two"},
			{Line: 3, Written: "three", Text: "three"},
		}},
		{"tight", "- a\n- b\n  - c\n", []ListItem{
			{Line: 1, Written: "a", Text: "a"}, {Line: 2, Written: "b", Text: "b", Items: []ListItem{{Line: 3, Written: "c", Text: "c"}}},
		}},
		{"loose", "- a\n\n- b\n\n  - c\n", []ListItem{
			{Line: 1, Written: "a", Text: "a"}, {Line: 3, Written: "b", Text: "b", Items: []ListItem{{Line: 5, Written: "c", Text: "c"}}},
		}},
		{"a sub-list under each paragraph", "- first\n  - under the first\n- second\n\n  its second paragraph\n\n  - under the second\n", []ListItem{
			{Line: 1, Written: "first", Text: "first", Items: []ListItem{{Line: 2, Written: "under the first", Text: "under the first"}}},
			{Line: 3, Written: "second", Text: "second", Items: []ListItem{{Line: 7, Written: "under the second", Text: "under the second"}},
				Blocks: []Block{{Kind: BlockParagraph, Line: 5, Written: "its second paragraph", Text: "its second paragraph"}}},
		}},
		{"no text of its own", "- - inner\n", []ListItem{
			{Line: 1, Items: []ListItem{{Line: 1, Written: "inner", Text: "inner"}}},
		}},
		{"a heading as its text", "1. ## **ID** Heading\n", []ListItem{
			{Line: 1, Written: "**ID** Heading", Text: "ID Heading", Heading: true, Bold: "ID", Alone: true, Rest: "Heading"},
		}},
		{"in a block quote", "> - **ID** quoted\n\n- top\n  > - quoted in an item\n", []ListItem{
			{Line: 3, Written: "top", Text: "top", Blocks: []Block{{Kind: BlockOther, Line: 4}}},
		}},
		{"its blocks past its own text", "- **ID** text\n\n  more\n\n  ```\n  code\n  ```\n\n  | a | b |\n  |---|---|\n\n  <!-- c -->\n\n  > q\n\n  - sub\n\n    sub's more\n", []ListItem{
			{Line: 1, Written: "**ID** text", Text: "ID text", Bold: "ID", Alone: true, Rest: "text",
				Items:  []ListItem{{Line: 16, Written: "sub", Text: "sub", Blocks: []Block{{Kind: BlockParagraph, Line: 18, Written: "sub's more", Text: "sub's more"}}}},
				Blocks: []Block{{Kind: BlockParagraph, Line: 3, Written: "more", Text: "more"}, {Kind: BlockCode, Line: 5}, {Kind: BlockTable, Line: 9}, {Kind: BlockComment, Line: 12}, {Kind: BlockOther, Line: 14}}},
		}},
		{"code before its own text", "- ```\n  code\n  ```\n  text\n", []ListItem{
			{Line: 1, Written: "text", Text: "text", Blocks: []Block{{Kind: BlockCode, Line: 1}}},
		}},
		{"an inner emphasis closing in the bold's longer run", "- **a *b**** c\n- __a _b____ c\n- **a **b****** c\n", []ListItem{
			{Line: 1, Written: "**a *b**** c", Text: "a b* c", Bold: "a *b*", Rest: "* c"},
			{Line: 2, Written: "__a _b____ c", Text: "a b_ c", Bold: "a _b_", Rest: "_ c"},
			{Line: 3, Written: "**a **b****** c", Text: "a b** c", Bold: "a **b**", Rest: "** c"},
		}},
		{"a backslash breaking the line after the bold", "- **EX-1**\\\n  claims.\n- **EX-2**\\\n", []ListItem{
			{Line: 1, Written: "**EX-1**\\ claims.", Text: "EX-1 claims.", Bold: "EX-1", Alone: true, Rest: "\\ claims."},
			{Line: 3, Written: "**EX-2**\\", Text: "EX-2\\", Bold: "EX-2", Rest: "\\"},
		}},
		{"in fenced code", "```\n- **ID** fenced\n```\n", nil},
		{"in indented code", "Prose.\n\n    - **ID** indented\n", nil},
		{"in an HTML block", "<div>\n- **ID** in a div\n</div>\n\n<!--\n- **ID** hidden\n-->\n", nil},
		{"only in a block quote", "> - quoted\n>   - and under it\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Parse([]byte(tc.doc)).Whole().ListItems(); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("items\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
}

// A block quote's list items are read as a section's are, each with its
// sub-items, wherever the block quote stands among the section's blocks: at
// its top level, in a list item, or in another block quote; none in code or
// in HTML, and none of a block quote after the section's end.
func TestABlockQuotesListItemsAreReadWhereverItStands(t *testing.T) {
	doc := "## A\n" + // 1
		"\n" +
		"> - **EX-1** quoted\n" + // 3
		">   - under it\n" + // 4
		"\n" +
		"- top\n" + // 6
		"  > 1. **EX-2** in an item\n" + // 7
		"\n" +
		"> > - deeper\n" + // 9
		"\n" +
		"```\n> - fenced\n```\n" +
		"\n" +
		"## B\n" +
		"\n" +
		"> - later\n"
	want := []ListItem{
		{Line: 3, Written: "**EX-1** quoted", Text: "EX-1 quoted", Bold: "EX-1", Alone: true, Rest: "quoted", Items: []ListItem{{Line: 4, Written: "under it", Text: "under it"}}},
		{Line: 7, Written: "**EX-2** in an item", Text: "EX-2 in an item", Bold: "EX-2", Alone: true, Rest: "in an item"},
		{Line: 9, Written: "deeper", Text: "deeper"},
	}
	sections := Parse([]byte(doc)).Sections()
	if got := sections[0].QuotedItems(); !reflect.DeepEqual(got, want) {
		t.Errorf("quoted items\n%+v\nwant\n%+v", got, want)
	}
	if got := sections[0].ListItems(); len(got) != 1 || got[0].Written != "top" {
		t.Errorf("the section's own list items: %+v", got)
	}
	if got := (Section{}).QuotedItems(); got != nil {
		t.Errorf("the zero Section's quoted items: %+v", got)
	}
}

// A section's list items are those of its own lists, under its deeper
// headings too, and none after its end.
func TestListItemsAreTheSectionsOwn(t *testing.T) {
	d := Parse([]byte("- before\n\n## A\n\n- one\n\n### B\n\n- two\n  - three\n\n## C\n\n- four\n"))
	texts := func(items []ListItem) []string {
		var out []string
		var walk func([]ListItem)
		walk = func(items []ListItem) {
			for _, it := range items {
				out = append(out, it.Written)
				walk(it.Items)
			}
		}
		walk(items)
		return out
	}
	want := map[string][]string{"A": {"one", "two", "three"}, "B": {"two", "three"}, "C": {"four"}}
	for _, s := range d.Sections() {
		if got := texts(s.ListItems()); !slices.Equal(got, want[s.Text]) {
			t.Errorf("section %s holds %q; want %q", s.Text, got, want[s.Text])
		}
	}
	if got := texts(d.Whole().ListItems()); !slices.Equal(got, []string{"before", "one", "two", "three", "four"}) {
		t.Errorf("the document whole holds %q", got)
	}
}

// The blocks before a section's first subheading are read in order, each
// with its kind and its line, a paragraph with its text as written and as
// plain text: a title's are those up to the first level-two heading.
func TestTheBlocksBeforeASectionsFirstSubheadingAreRead(t *testing.T) {
	doc := "# Title\n" + // 1
		"\n" +
		"The purpose, `in` [a link](a.md)\n" + // 3
		"over  two lines.\n" +
		"\n" +
		"- [Behaviours](#behaviours)\n" + // 6
		"- [Invariants](#invariants)\n" +
		"\n" +
		"## Behaviours\n" + // 9
		"\n" +
		"Intro *now*.\n" + // 11
		"\n" +
		"| a | b |\n|---|---|\n| c | d |\n" + // 13
		"\n" +
		"```\ncode\n```\n" + // 17
		"\n" +
		"    indented\n" + // 21
		"\n" +
		"<div>\nhtml\n</div>\n" + // 23
		"\n" +
		"> quoted\n" + // 27
		"\n" +
		"---\n" + // 29
		"\n" +
		"[ref]: r.md\n" + // 31
		"\n" +
		"### Deeper\n" + // 33
		"\n" +
		"Under the deeper heading.\n" +
		"\n" +
		"## Empty\n" +
		"\n" +
		"### At once\n" +
		"\n" +
		"Later.\n"
	d := Parse([]byte(doc))
	want := map[string][]Block{
		"Title": {
			{Kind: BlockParagraph, Line: 3, Written: "The purpose, `in` [a link](a.md) over two lines.", Text: "The purpose, in a link over  two lines."},
			{Kind: BlockList, Line: 6},
		},
		"Behaviours": {
			{Kind: BlockParagraph, Line: 11, Written: "Intro *now*.", Text: "Intro now."},
			{Kind: BlockTable, Line: 13}, {Kind: BlockCode, Line: 17}, {Kind: BlockCode, Line: 21},
			{Kind: BlockOther, Line: 23}, {Kind: BlockOther, Line: 27}, {Kind: BlockOther, Line: 29}, {Kind: BlockOther, Line: 31},
		},
		"Deeper":  {{Kind: BlockParagraph, Line: 35, Written: "Under the deeper heading.", Text: "Under the deeper heading."}},
		"Empty":   nil,
		"At once": {{Kind: BlockParagraph, Line: 41, Written: "Later.", Text: "Later."}},
	}
	for _, s := range d.Sections() {
		if got := s.Lead(); !reflect.DeepEqual(got, want[s.Text]) {
			t.Errorf("section %s leads with\n%+v\nwant\n%+v", s.Text, got, want[s.Text])
		}
	}
	whole := Parse([]byte("A paragraph.\n\n- a list\n\n# Title\n\nLater.\n")).Whole().Lead()
	if want := []Block{{Kind: BlockParagraph, Line: 1, Written: "A paragraph.", Text: "A paragraph."}, {Kind: BlockList, Line: 3}}; !reflect.DeepEqual(whole, want) {
		t.Errorf("the document whole leads with %+v; want %+v", whole, want)
	}
}

// An HTML block that opens <!-- is a comment only where nothing but spaces
// and line breaks follow its first -->, a renderer showing what does as HTML:
// one with more after it, and one never closed, is another block, at a
// section's top level and in a list item alike.
func TestAnHTMLCommentIsACommentOnlyWithNothingAfterIt(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		want      BlockKind
	}{
		{"on one line", "<!-- a comment -->\n", BlockComment},
		{"over lines, spaces after it", "<!--\na comment\n-->   \n", BlockComment},
		{"empty", "<!---->\n", BlockComment},
		{"text after it", "<!-- a comment --> shown\n", BlockOther},
		{"HTML after it", "<!-- a comment --><b>shown</b>\n", BlockOther},
		{"a second comment after it", "<!-- a --> <!-- b -->\n", BlockOther},
		{"never closed", "<!-- a comment\n\nthat runs on\n", BlockOther},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Parse([]byte(tc.doc)).Whole().Lead(); len(got) == 0 || got[0].Kind != tc.want || got[0].Line != 1 {
				t.Errorf("blocks %+v; want the first of kind %s", got, tc.want)
			}
			item := Parse([]byte("- an item\n\n  " + strings.ReplaceAll(tc.doc, "\n", "\n  "))).Whole().ListItems()
			if len(item) != 1 || len(item[0].Blocks) == 0 || item[0].Blocks[0].Kind != tc.want {
				t.Errorf("in a list item: %+v; want a block of kind %s", item, tc.want)
			}
		})
	}
}

// A section's blocks are every block it holds at the document's top level,
// its deeper headings among them, each with its kind and its line, and none
// after its end; the zero Section has none.
func TestASectionsBlocksAreEveryBlockItHolds(t *testing.T) {
	doc := "## A\n\n<!-- c -->\n\n- item\n\n### B\n\nProse.\n\n```\ncode\n```\n\n## C\n\nLater.\n"
	want := []Block{{Kind: BlockComment, Line: 3}, {Kind: BlockList, Line: 5}, {Kind: BlockHeading, Line: 7},
		{Kind: BlockParagraph, Line: 9, Written: "Prose.", Text: "Prose."}, {Kind: BlockCode, Line: 11}}
	if got := Parse([]byte(doc)).Sections()[0].Blocks(); !reflect.DeepEqual(got, want) {
		t.Errorf("blocks\n%+v\nwant\n%+v", got, want)
	}
	for name, s := range map[string]Section{"the zero Section": {}, "the zero Document's whole": Document{}.Whole()} {
		if got := s.Blocks(); got != nil {
			t.Errorf("%s's blocks: %+v", name, got)
		}
	}
}

// A zero Section, and the zero Document's whole, give the new reads nothing,
// with no panic.
func TestTheZeroSectionHasNoListItemsAndNoLead(t *testing.T) {
	for name, s := range map[string]Section{"the zero Section": {}, "the zero Document's whole": Document{}.Whole()} {
		if got := s.ListItems(); got != nil {
			t.Errorf("%s's list items: %+v", name, got)
		}
		if got := s.Lead(); got != nil {
			t.Errorf("%s's lead: %+v", name, got)
		}
	}
}

// A table is read with its header's line and cells, and each row with its
// line, its cells' plain text, a pipe escaped in a cell or in a cell's code
// span read as a pipe, and its cells as its own line writes them, which the
// table pads or cuts; it is read in a block quote too, and never in code or
// HTML, nor where a header has no delimiter row under it.
func TestTablesAreReadWithEachRowAsWritten(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		want      []Table
	}{
		{"cells and counts", "## Inputs\n\n| Source | File |\n|---|---|\n| `a` \\| b | [x](y.md) |\n| short |\n| one | two | three |\n| `c\\|d` | **e** |\n",
			[]Table{{3, []string{"Source", "File"}, []TableRow{
				{5, []string{"a | b", "x"}, 2}, {6, []string{"short", ""}, 1}, {7, []string{"one", "two"}, 3}, {8, []string{"c|d", "e"}, 2},
			}}}},
		{"no pipes at the edges", "a | b\n--|--\nc | d | e\n", []Table{{1, []string{"a", "b"}, []TableRow{{3, []string{"c", "d"}, 3}}}}},
		{"a header alone", "| a | b |\n|---|---|\n", []Table{{1, []string{"a", "b"}, nil}}},
		{"in a block quote", "> | a | b |\n> |---|---|\n> | c | d | e |\n", []Table{{1, []string{"a", "b"}, []TableRow{{3, []string{"c", "d"}, 3}}}}},
		{"no delimiter row", "| a | b |\n| c | d |\n", nil},
		{"a delimiter of another width", "| a | b |\n|---|\n| c | d |\n", nil},
		{"in fenced code", "```\n| a | b |\n|---|---|\n```\n", nil},
		{"in an HTML comment", "<!--\n| a | b |\n|---|---|\n-->\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := Parse([]byte(tc.doc))
			got := d.Whole().Tables()
			if len(got) != len(tc.want) {
				t.Fatalf("tables %+v; want %+v", got, tc.want)
			}
			for i, tb := range got {
				w := tc.want[i]
				same := tb.Line == w.Line && slices.Equal(tb.Header, w.Header) && len(tb.Rows) == len(w.Rows)
				for j := 0; same && j < len(tb.Rows); j++ {
					same = tb.Rows[j].Line == w.Rows[j].Line && slices.Equal(tb.Rows[j].Cells, w.Rows[j].Cells) && tb.Rows[j].Written == w.Rows[j].Written
				}
				if !same {
					t.Errorf("table %+v; want %+v", tb, w)
				}
			}
		})
	}
}

// Links and images are read with their destinations, inline and by reference,
// escapes decoded and nothing else; one in a code span, in fenced code, or in
// an HTML comment is none, and so is an autolink.
func TestLinksAreReadWithTheirDestinations(t *testing.T) {
	doc := "See [a](../a.md#part) and [b](<b c.md>).\n" + // 1
		"An ![image](img/flow%20one.png \"title\") and [by reference][ref].\n" + // 2
		"Not `[code](code.md)`, not <https://example.com/x.md>, and [escaped](x\\(1\\).md).\n" + // 3
		"\n" +
		"```\n[fenced](fenced.md)\n```\n" +
		"\n" +
		"<!--\n[hidden](hidden.md)\n-->\n" +
		"\n" +
		"[ref]: refs/r.md\n"
	want := []Link{{"../a.md#part", 1}, {"b c.md", 1}, {"img/flow%20one.png", 2}, {"refs/r.md", 2}, {"x(1).md", 3}}
	if got := Parse([]byte(doc)).Links(); !slices.Equal(got, want) {
		t.Errorf("links %+v; want %+v", got, want)
	}
}

// Front matter, a first line of --- to the next line of ---, is set aside: no
// line of it reads as Markdown, its closing line making no setext heading of
// the line above, and every line keeps its number from the file's top. One
// that is never closed, or a file whose first line is something else, is read
// whole.
func TestFrontMatterIsSetAsideWithItsLinesCounted(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		want      []heading
	}{
		{"front matter", "---\ntitle: x\n---\n# Doc\n\n## Part\n", []heading{{1, "Doc", 4}, {2, "Part", 6}}},
		{"carriage returns", "---\r\ntitle: x\r\n---\r\n## Part\r\n", []heading{{2, "Part", 4}}},
		{"at the file's end", "---\nstatus: draft\n---", nil},
		{"never closed", "---\ntitle: x\n## Part\n", []heading{{2, "Part", 3}}},
		{"not the first line", "\n---\ntitle: x\n---\n", []heading{{2, "title: x", 3}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := headings(ParseAfterFrontMatter([]byte(tc.doc))); !slices.Equal(got, tc.want) {
				t.Errorf("sections %+v; want %+v", got, tc.want)
			}
		})
	}
	// Parse reads it as Markdown, as a renderer with no front matter would.
	if got := headings(Parse([]byte("---\ntitle: x\n---\n# Doc\n"))); !slices.Equal(got, []heading{{2, "title: x", 2}, {1, "Doc", 4}}) {
		t.Errorf("Parse's sections %+v", got)
	}
}

// A document's text is read line by line: a paragraph's, a heading's, a list
// item's, a block quote's, a table's cells, a link's and an image's text, a
// code span's content, and a code block's lines, escapes and references
// decoded, parts the source parts by a mark or a pipe joined by a space; a
// link's, an image's, and an autolink's destination never, nor HTML, nor a
// fence's info string. The title alone is its first heading's.
func TestTheTextIsReadLineByLineWithNoLinksDestination(t *testing.T) {
	doc := "# The *title* `t1`\n" + // 1
		"\n" +
		"Plain **bold** and `code span` [link text](https://example.com/dest) \\*.\n" + // 3
		"Next line ![alt](img/pic.png) <https://example.com/auto> <b>raw</b> &amp; end\n" + // 4
		"\n" +
		"- item\n" + // 6
		"> quoted\n" + // 7
		"\n" +
		"| a | b |\n|---|---|\n| c | d |\n" + // 9 to 11
		"\n" +
		"```go\nfenced line\n\nsecond\n```\n" + // 13 to 17
		"\n" +
		"<!--\nhidden\n-->\n" + // 19 to 21
		"\n" +
		"[ref]: https://example.com/ref\n"
	want := []TextLine{
		{1, "The title t1"},
		{3, "Plain bold and code span link text *."},
		{4, "Next line alt raw & end"},
		{6, "item"}, {7, "quoted"},
		{9, "a b"}, {11, "c d"},
		{14, "fenced line"}, {16, "second"},
	}
	parsed := Parse([]byte(doc))
	if got := parsed.TextLines(); !slices.Equal(got, want) {
		t.Errorf("text lines %+v;\nwant %+v", got, want)
	}
	if got := parsed.TitleLines(); !slices.Equal(got, want[:1]) {
		t.Errorf("title lines %+v", got)
	}
	if got := Parse([]byte("No heading.\n")).TitleLines(); got != nil {
		t.Errorf("the title lines of a document with no heading: %+v", got)
	}
}
