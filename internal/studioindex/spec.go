package studioindex

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// A living spec's format: a Markdown file of the specs' folder named for its
// area; its front matter its code, the highest statement number it has used,
// its layer, and whether a framework spec keeps the guarantee; its title, a
// purpose paragraph, and a table of contents, a list; then the spec
// template's level-two headings, each once and in the template's order, the
// deeper ones free. Under each heading the template shows a statement under
// (templates.StatementSections), and under the deeper headings beneath it,
// every top-level list item is a statement: its ID in bold alone, then its
// text, one paragraph; its examples its sub-items, each one paragraph and its
// own sub-items; and one or more Test: sub-items, each naming its test.

var specFields = []string{"code", "last-number", "layer", "keeps-guarantee"}

// exampleCode is the spec code kept for examples, which no studio's spec
// takes.
const exampleCode = "EX"

// candidate is what follows a code in a candidate's ID, which a ticket's spec
// change gives a new statement until the fold numbers it.
const candidate = "-candidate-"

// testPrefix opens a statement's Test: sub-item, and testNone the text after
// it of one that names the backlog ticket that adds its test.
const (
	testPrefix = "Test:"
	testNone   = "none, "
)

const (
	holdsMend     = "a statement holds its own paragraph and its sub-items alone: make the block a statement of its own, write code as a code span in the paragraph, move a second paragraph or an HTML comment between the statements, out of the statement's indentation, or move the block under a heading that holds no statements"
	betweenMend   = "between the statements stand their lists, paragraphs, HTML comments, and deeper headings alone: move it under a heading that holds no statements, or write what it says as a statement"
	testMend      = "write Test: and then a package's path and a test's name, as Test: `internal/example` `TestWhatItChecks`, a script test's file, or none, and the backlog ticket that adds the test"
	statementMend = "open it with its ID in bold alone, then a space and its text, as - **EX-1** <the statement>, or move it under a heading that holds no statements"
)

// specWords are the words of the statement rules a living spec's statement
// is held to (heldIn).
var specWords = statementWords{holds: holdsMend, test: "make it a sub-item of the statement itself", own: true}

// SpecForm is what a living spec is held to: Sections, the spec template's
// level-two headings in its order; Statements, those of them it shows an
// example statement under; and Prefix, the project's ticket prefix, of the
// ticket a Test: line names in place of a test.
type SpecForm struct {
	Sections, Statements []string
	Prefix               string
}

// FormOf is the form the spec template raw holds a living spec to, in a
// project of the ticket prefix given.
func FormOf(raw []byte, prefix string) SpecForm {
	return SpecForm{Sections: templates.SpecSections(raw), Statements: templates.StatementSections(raw), Prefix: prefix}
}

// Statement is a statement of a living spec: its ID, its code and its
// number, its line, and its fingerprint (Fingerprint).
type Statement struct {
	ID, Code     string
	Number, Line int
	Fingerprint  string
}

// Heading is a heading of a living spec: its plain text and its line.
type Heading struct {
	Text string
	Line int
}

// Spec is a living spec as CheckSpec reads it: its fields, its title as
// written, its statements in their order, and Headings, the headings that
// hold statements and the deeper headings beneath them, in their order,
// which a spec change's Under: names. read is whether its front matter was
// read, and numbered whether its last-number was, which a spec change's IDs
// are judged against.
type Spec struct {
	Code, Layer, Title string
	LastNumber         int
	Statements         []Statement
	Headings           []Heading
	read, numbered     bool
}

// OldSpec reports whether an entry of the specs' folder by its name is an old
// spec, a file or a folder named by its S-number, an S-file or an S-folder,
// which is none of the format's and is not read as a living spec. A folder no
// S-number names is neither. The test is config.OldSpecName, the one the
// size mend takes too.
func OldSpec(name string) bool { return config.OldSpecName(name) }

// CheckSpec reads raw, a living spec's bytes, against form, and finds every
// way it breaks the format, each problem's text naming its line from the
// file's top, or the front matter's lines for a field it lacks, its file left
// for the caller to set. A statement whose Test: line names a backlog ticket
// is a TestOwed problem, which refuses nothing at preflight and is warned of
// at the sync.
func CheckSpec(raw []byte, form SpecForm) (Spec, []Problem) {
	doc, p, line := frontMatterAt(raw)
	if p != nil {
		p.Text = lineText(line, p.Text)
		return Spec{}, []Problem{*p}
	}
	return checkSpec(doc, form)
}

// specCheck is one living spec's check under way.
type specCheck struct {
	form  SpecForm
	spec  Spec
	found []Problem
	// at is where each statement ID of the spec first stands, by its line.
	at map[string]int
	// last is the file's last line.
	last int
}

func (c *specCheck) add(kind Kind, line int, mend, text string, args ...any) {
	c.found = append(c.found, Problem{Kind: kind, Text: lineText(line, fmt.Sprintf(text, args...)), Mend: mend})
}

// lineText is a problem's text naming the line it stands on, where it has
// one.
func lineText(line int, text string) string {
	if line > 0 {
		return fmt.Sprintf("line %d: ", line) + text
	}
	return text
}

func checkSpec(doc document, form SpecForm) (Spec, []Problem) {
	c := &specCheck{form: form, at: map[string]int{}, spec: Spec{read: true}, last: lastLine(doc.raw)}
	c.fields(doc)
	md := markdown.ParseAfterFrontMatter(doc.raw)
	if title, ok := md.FirstHeading(); ok {
		c.spec.Title = title.Text
	}
	statements := c.headings(md, doc.end)
	var tops []int
	for _, sec := range statements {
		for _, deeper := range beneath(md, sec) {
			c.spec.Headings = append(c.spec.Headings, Heading{Text: deeper.Text, Line: deeper.Line})
		}
		for _, it := range sec.ListItems() {
			tops = append(tops, it.Line)
			c.statement(it, sec.Text)
		}
	}
	c.between(md, statements)
	c.elsewhere(md, tops)
	return c.spec, c.found
}

// lastLine is the number of the last line of raw, 1 for none.
func lastLine(raw []byte) int {
	n := bytes.Count(raw, []byte("\n"))
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		n++
	}
	return max(n, 1)
}

// fields reads and judges the front matter, each problem naming its field's
// line, or the front matter's lines for a field missing.
func (c *specCheck) fields(doc document) {
	var keys []string
	for key := range doc.fields {
		if !slices.Contains(specFields, key) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		c.add(UnknownField, doc.lines[key], "take it out: a living spec's fields are code, last-number, layer, and keeps-guarantee", "field %q is not a living spec's", key)
	}
	lacks := func(key, text string, args ...any) {
		c.found = append(c.found, Problem{Kind: MissingField, Text: fmt.Sprintf("lines 1 to %d: ", doc.end) + fmt.Sprintf(text, args...), Mend: fmt.Sprintf("add %s: <value> to the front matter", key)})
	}
	for _, key := range []string{"code", "last-number", "layer"} {
		if doc.fields[key] == "" {
			lacks(key, "missing field %q", key)
		}
	}
	c.spec.Code, c.spec.Layer = doc.fields["code"], doc.fields["layer"]
	switch code := c.spec.Code; {
	case code == "":
	case !isCode(code):
		c.add(NotAnID, doc.lines["code"], "write the area's code in capital letters alone, as CODEHOST", "its code %q is no spec's code", code)
	case code == exampleCode:
		c.add(NameTaken, doc.lines["code"], "give the spec its area's own code: EX is kept for examples", "its code %q is the one kept for examples", code)
	}
	if v := doc.fields["last-number"]; v != "" {
		n, ok := wholeNumber(v)
		if !ok {
			c.add(UnknownValue, doc.lines["last-number"], "write the highest statement number the spec has used, a whole number with no leading zero, as 0 or 14", "field %q is %q, which is no whole number of zero or more", "last-number", v)
		}
		c.spec.LastNumber, c.spec.numbered = n, ok
	}
	switch guarantee, ok := doc.fields["keeps-guarantee"]; {
	case !ok && c.spec.Layer == "framework":
		c.found = append(c.found, Problem{Kind: MissingField, Text: fmt.Sprintf("lines 1 to %d: missing field %q, which a framework spec takes", doc.end, "keeps-guarantee"), Mend: "add keeps-guarantee: yes or keeps-guarantee: no"})
	case ok && guarantee != "yes" && guarantee != "no":
		c.add(UnknownValue, doc.lines["keeps-guarantee"], "use yes or no", "field %q is %q", "keeps-guarantee", guarantee)
	}
}

// headings judges the title, what stands before the first level-two heading,
// and the level-two headings, and returns the level-two sections that hold
// statements, in their order, each holding the deeper ones beneath it. end is
// the line that closes the front matter.
func (c *specCheck) headings(md markdown.Document, end int) []markdown.Section {
	sections := md.Sections()
	if lead := md.Whole().Lead(); len(lead) > 0 {
		c.add(Shape, lead[0].Line, "begin the text after the front matter with the area's title, # <title>", "%s stands before the title", kindWords(lead[0].Kind))
	}
	switch {
	case len(sections) == 0:
		p := noHeading()
		c.add(p.Kind, min(end+1, c.last), p.Mend, "%s", p.Text)
	case sections[0].Level != 1:
		c.add(NoHeading, sections[0].Line, "begin the text after the front matter with the area's title, # <title>, above it", "its first heading, %q, is of level %d: a living spec opens with its title, a heading of level one", sections[0].Text, sections[0].Level)
	default:
		c.lead(sections[0])
		sections = sections[1:]
	}
	order := strings.Join(c.form.Sections, ", ")
	first, last := map[int]int{}, -1
	var statements []markdown.Section
	levelTwo := false
	for _, sec := range sections {
		switch {
		case sec.Level == 1:
			c.add(Shape, sec.Line, "a living spec has one title: make it one of the template's level-two headings, or a deeper heading under one", "a second level-one heading, %q", sec.Text)
			continue
		case sec.Level > 2:
			if !levelTwo {
				c.add(Shape, sec.Line, "put it under one of the template's level-two headings", "its heading %q stands before the first level-two heading", sec.Text)
			}
			continue
		}
		levelTwo = true
		i := slices.IndexFunc(c.form.Sections, func(name string) bool { return sameHeading(sec.Text, name) })
		if slices.ContainsFunc(c.form.Statements, func(name string) bool { return sameHeading(sec.Text, name) }) {
			statements = append(statements, sec)
		}
		switch line, twice := first[i]; {
		case i < 0:
			c.add(Shape, sec.Line, "a living spec's level-two headings are the template's alone: make it a deeper heading under one of them, or move its text under one", "its heading %q is none of the spec template's (%s)", sec.Text, order)
		case twice:
			c.add(Twice, sec.Line, "keep one, and move the other's text under it", "its heading %q stands twice, first at line %d", sec.Text, line)
		default:
			first[i] = sec.Line
			if i < last {
				c.add(Shape, sec.Line, "put the template's headings in its order: "+order, "its heading %q comes after %q", sec.Text, c.form.Sections[last])
			}
			last = max(last, i)
		}
	}
	for i, name := range c.form.Sections {
		if _, ok := first[i]; ok {
			continue
		}
		// It belongs before the first of the template's headings after it
		// that the spec holds, or at the file's end.
		line, where := c.last, "at the file's end"
		for j := i + 1; j < len(c.form.Sections); j++ {
			if at, ok := first[j]; ok {
				line, where = at, fmt.Sprintf("before line %d", at)
				break
			}
		}
		c.add(MissingField, line, fmt.Sprintf("add ## %s %s, in the template's order: %s", name, where, order), "it has no level-two heading %q", name)
	}
	return statements
}

// lead judges what stands under the title before the first level-two
// heading: the purpose, one paragraph, and then the table of contents, a
// list, alone. The purpose is the first paragraph there and the table of
// contents the first list; each other block is out of place, named once.
func (c *specCheck) lead(title markdown.Section) {
	lead := title.Lead()
	purpose := slices.IndexFunc(lead, func(b markdown.Block) bool { return b.Kind == markdown.BlockParagraph })
	toc := slices.IndexFunc(lead, func(b markdown.Block) bool { return b.Kind == markdown.BlockList })
	switch {
	case purpose < 0:
		c.add(Shape, title.Line, "write the area's purpose, one paragraph, under the title, before its table of contents, a list of its headings", "no purpose paragraph stands under the title")
	case toc < 0:
		c.add(Shape, lead[purpose].Line, "list the spec's headings, its table of contents, right after the purpose paragraph", "no table of contents, a list, follows the purpose")
	case toc < purpose:
		c.add(Shape, lead[toc].Line, "put the purpose paragraph first under the title, then the table of contents", "the table of contents stands before the purpose")
	}
	for i, b := range lead {
		if i != purpose && i != toc {
			c.add(Shape, b.Line, "the purpose, one paragraph, and the table of contents, a list, stand alone under the title: join a second paragraph to the purpose, or move the block under a heading that holds no statements", "%s stands between the title and the first level-two heading", kindWords(b.Kind))
		}
	}
}

// statement judges a top-level item under the heading named under, which is
// a statement, and adds it to the spec.
func (c *specCheck) statement(it markdown.ListItem, under string) {
	code, n, ok := templates.ParseStatementID(it.Bold)
	switch {
	case isCandidate(it.Bold):
		c.add(NotAnID, it.Line, "give it the number after the spec's last-number, and raise last-number to it: a living spec holds a statement by its number alone", "the statement %q holds a candidate's ID, which the fold numbers", it.Bold)
		return
	case !ok || !it.Alone || it.Heading:
		what := "no statement's ID in bold"
		switch {
		case it.Heading:
			what = "a heading"
		case ok:
			what = fmt.Sprintf("its ID %q in bold and no space and text after it", it.Bold)
		case it.Bold != "":
			what = fmt.Sprintf("%q in bold, which is no statement's ID, a code and a number", it.Bold)
		}
		c.add(StatementForm, it.Line, statementMend, "a list item under %q is no statement: it opens with %s", under, what)
		return
	}
	id := it.Bold
	if line, twice := c.at[id]; twice {
		c.add(Twice, it.Line, "give one of them the number after the spec's last-number, and raise last-number to it: an ID stands once", "the statement %s stands twice, first at line %d", id, line)
	} else {
		c.at[id] = it.Line
	}
	if code == c.spec.Code && c.spec.numbered && n > c.spec.LastNumber {
		c.add(NumberReused, it.Line, fmt.Sprintf("raise last-number to %d at least: it is the highest number the spec has used", n), "the statement %s is numbered above the spec's last-number, %d", id, c.spec.LastNumber)
	}
	tests := heldIn(it, "the statement "+id, specWords, c.add)
	if len(tests) == 0 {
		c.add(StatementForm, it.Line, "add a sub-item: "+testMend, "the statement %s has no Test: line", id)
	}
	for _, test := range tests {
		c.test(id, test)
	}
	c.spec.Statements = append(c.spec.Statements, Statement{ID: id, Code: code, Number: n, Line: it.Line, Fingerprint: FingerprintOf(it)})
}

// statementWords are the words of the rules a statement is held to past its
// own paragraph, by where it stands: holds, the mend of a block a statement
// or an example holds; test, the mend of a Test: line where it may not stand;
// bold, the mend of a statement's or a candidate's ID in bold opening an
// example, "" where another check refuses it; and own, whether the
// statement's own sub-items may be Test: lines, as a living spec's are and a
// spec change's Text: item's are not.
type statementWords struct {
	holds, test, bold string
	own               bool
}

// heldIn holds what a statement holds past its own paragraph to the rules a
// living spec's statement and a spec change's Text: item share, whose naming
// the statement in the problems' words and w giving their mends: no other
// block in it or in any example; each example, a sub-item but a Test: line,
// one paragraph, never a heading, its own sub-items held the same; and a
// Test: line only as the statement's own sub-item where w takes one. It
// returns the statement's Test: lines.
func heldIn(it markdown.ListItem, whose string, w statementWords, add func(kind Kind, line int, mend, text string, args ...any)) []markdown.ListItem {
	for _, b := range it.Blocks {
		add(StatementForm, b.Line, w.holds, "%s holds %s", whose, heldWords(b.Kind))
	}
	var example func(markdown.ListItem)
	example = func(it markdown.ListItem) {
		_, _, numbered := templates.ParseStatementID(it.Bold)
		switch {
		case isTest(it):
			add(StatementForm, it.Line, w.test, "a Test: line of %s stands under one of its examples", whose)
		case it.Written == "" || it.Heading:
			add(StatementForm, it.Line, w.holds, "an example of %s is no paragraph", whose)
		case w.bold != "" && (numbered || isCandidate(it.Bold)):
			add(StatementForm, it.Line, w.bold, "%q in bold opens an example of %s", it.Bold, whose)
		}
		for _, b := range it.Blocks {
			add(StatementForm, b.Line, w.holds, "an example of %s holds %s", whose, heldWords(b.Kind))
		}
		for _, sub := range it.Items {
			example(sub)
		}
	}
	var tests []markdown.ListItem
	for _, sub := range it.Items {
		switch {
		case isTest(sub) && w.own:
			tests = append(tests, sub)
		case isTest(sub):
			add(StatementForm, sub.Line, w.test, "%s holds a Test: line", whose)
		default:
			example(sub)
		}
	}
	return tests
}

// test judges one of a statement's Test: lines, read from its text as
// written: its label Test: as written here, then code spans allowed and no
// other mark, link, or escape.
func (c *specCheck) test(id string, it markdown.ListItem) {
	if len(it.Items) > 0 || len(it.Blocks) > 0 {
		c.add(StatementForm, it.Line, "write the test on the Test: line alone, with nothing under it", "the Test: line of the statement %s holds more under it", id)
	}
	written, labelled := strings.CutPrefix(it.Written, testPrefix)
	if !labelled {
		c.add(StatementForm, it.Line, "write its label as Test:, plain and in these letters, then "+strings.TrimPrefix(testMend, "write Test: and then "), "the Test: line of the statement %s opens %q, not Test: as written here", id, firstWord(it))
		return
	}
	text := strings.Join(strings.Fields(codeSpansOpened(written)), " ")
	if text != strings.Join(strings.Fields(strings.TrimPrefix(it.Text, testPrefix)), " ") {
		c.add(StatementForm, it.Line, "write the test plain, a code span around a path or a name allowed: "+testMend, "the Test: line of the statement %s holds a mark, a link, or an escape: %q", id, strings.TrimSpace(written))
		return
	}
	if ticket, ok := strings.CutPrefix(text, testNone); ok {
		if !c.ticketID(ticket) {
			c.add(StatementForm, it.Line, fmt.Sprintf("name the backlog ticket that adds the test by its ID, as %s-0a1b2c3", c.form.Prefix), "the Test: line of the statement %s names %q, which is no ticket of the project", id, ticket)
			return
		}
		c.add(TestOwed, it.Line, "write the test the ticket adds, then name it on the Test: line", "the statement %s has no test yet: its Test: line names the backlog ticket %s", id, ticket)
		return
	}
	if !IsTest(text) {
		c.add(StatementForm, it.Line, testMend, "the Test: line of the statement %s names %q, which is no test", id, text)
	}
}

// IsTest reports whether s names a test as a statement's Test: line names
// one, its code spans opened: a package's path and a test's name, parted by
// space, or a script test's file, a path whose last part holds a dot.
func IsTest(s string) bool {
	switch words := strings.Fields(s); {
	case len(words) == 1:
		return isPath(words[0]) && strings.Contains(words[0][strings.LastIndex(words[0], "/")+1:], ".")
	case len(words) == 2:
		return isPath(words[0]) && isTestName(words[1])
	}
	return false
}

// StatementRef reports whether s names a statement as a run's question and
// its statements report name one: a living spec statement's ID, CODE-n, or a
// candidate's, CODE-candidate-n, of a code a studio's spec may take, EX being
// kept for examples.
func StatementRef(s string) bool {
	code, _, ok := templates.ParseStatementID(s)
	if !ok {
		code, _, ok = ParseCandidateID(s)
	}
	return ok && code != exampleCode
}

// codeSpansOpened is s, Markdown as written, with each code span's backticks
// taken off and its content left.
func codeSpansOpened(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '`' {
			b.WriteByte(s[i])
			i++
			continue
		}
		n := backticks(s, i)
		if end := closing(s, i+n, n); end >= 0 {
			b.WriteString(s[i+n : end])
			i = end + n
			continue
		}
		b.WriteString(s[i : i+n])
		i += n
	}
	return b.String()
}

// beneath is a level-two section of md and the deeper sections beneath it,
// in their order.
func beneath(md markdown.Document, sec markdown.Section) []markdown.Section {
	sections := md.Sections()
	i := slices.IndexFunc(sections, func(s markdown.Section) bool { return s.Line == sec.Line })
	if i < 0 {
		return nil
	}
	j := i + 1
	for j < len(sections) && sections[j].Level > 2 {
		j++
	}
	return sections[i:j]
}

// between judges the blocks that stand between the statements under each
// heading that holds them, and under the deeper headings beneath it.
func (c *specCheck) between(md markdown.Document, statements []markdown.Section) {
	for _, sec := range statements {
		for _, under := range beneath(md, sec) {
			for _, b := range under.Lead() {
				// Only lists, paragraphs and comments may separate statements.
				//exhaustive:ignore
				switch b.Kind {
				case markdown.BlockList, markdown.BlockParagraph, markdown.BlockComment:
				default:
					c.add(StatementForm, b.Line, betweenMend, "%s stands between the statements under %q", kindWords(b.Kind), sec.Text)
				}
			}
		}
	}
}

// elsewhere refuses a list item whose text opens with a statement's ID in
// bold anywhere but at the top level under a heading that holds statements,
// tops the lines of the items there: under another heading, in an example,
// or in a block quote's list.
func (c *specCheck) elsewhere(md markdown.Document, tops []int) {
	var walk func(items []markdown.ListItem, top bool)
	walk = func(items []markdown.ListItem, top bool) {
		for _, it := range items {
			_, _, ok := templates.ParseStatementID(it.Bold)
			if (ok || isCandidate(it.Bold)) && !(top && slices.Contains(tops, it.Line)) {
				c.add(StatementForm, it.Line, "a statement is a top-level item under a heading that holds statements: move it there, or write the ID here otherwise than in bold opening an item", "%q in bold opens a list item outside the statements", it.Bold)
			}
			walk(it.Items, false)
		}
	}
	walk(md.Whole().ListItems(), true)
	walk(md.Whole().QuotedItems(), false)
}

// FingerprintOf is the fingerprint of a statement's list item
// (Fingerprint): its text, its paragraph as written with its ID's bold marks
// dropped, and its examples, every sub-item but its Test: lines and one whose
// own text is a heading, with what stands under those, nested ones after the
// one they stand under.
func FingerprintOf(it markdown.ListItem) string {
	text := it.Bold + " " + it.Rest
	if len(it.Written) >= len(it.Bold)+4 && it.Written[2:2+len(it.Bold)] == it.Bold {
		text = it.Bold + it.Written[len(it.Bold)+4:]
	}
	var examples []string
	var walk func([]markdown.ListItem)
	walk = func(items []markdown.ListItem) {
		for _, sub := range items {
			if !isTest(sub) && !sub.Heading {
				examples = append(examples, sub.Written)
				walk(sub.Items)
			}
		}
	}
	walk(it.Items)
	return Fingerprint(it.Bold, text, examples)
}

// Fingerprint is a statement's fingerprint: the first 12 lowercase hex
// characters of the SHA-256 of its ID, a line feed, its text, and for each of
// its examples in order a line feed and the example's text. Its text begins
// with its ID; each text is its Markdown as written, its bullet and its
// indentation dropped and every run of spaces and line breaks one space, with
// no other normalisation (markdown.ListItem.Written); the examples are its
// sub-items but its Test: lines and any whose own text is a heading, with
// what stands under those, each nested one right after the one it stands
// under (FingerprintOf).
func Fingerprint(id, text string, examples []string) string {
	sum := sha256.New()
	sum.Write([]byte(id + "\n" + text))
	for _, e := range examples {
		sum.Write([]byte("\n" + e))
	}
	return hex.EncodeToString(sum.Sum(nil))[:12]
}

// Held is what a living spec's bytes hold of what the sync holds final once
// synced, read with no form: its name, its code and its last-number, and the
// ID of each list item whose text opens with one in bold, wherever it stands,
// which in a spec that passed its check are its statements'.
type Held struct {
	Name, Code string
	LastNumber int
	IDs        []string
}

// HeldIn reads Held from the bytes of the living spec of the name given.
// Front matter that does not read holds no code and no last-number.
func HeldIn(name string, raw []byte) Held {
	h := Held{Name: name}
	if doc, p := frontMatter(raw); p == nil {
		h.Code = doc.fields["code"]
		h.LastNumber, _ = wholeNumber(doc.fields["last-number"])
	}
	var walk func([]markdown.ListItem)
	walk = func(items []markdown.ListItem) {
		for _, it := range items {
			if _, _, ok := templates.ParseStatementID(it.Bold); ok && !slices.Contains(h.IDs, it.Bold) {
				h.IDs = append(h.IDs, it.Bold)
			}
			walk(it.Items)
		}
	}
	md := markdown.ParseAfterFrontMatter(raw)
	walk(md.Whole().ListItems())
	walk(md.Whole().QuotedItems())
	return h
}

// isTest reports whether a statement's sub-item is a Test: line: its own
// text a paragraph, never a heading, whose plain text opens with Test: in
// any letter case, its marks aside. One not written so is a Test: line all
// the same, which its check refuses.
func isTest(it markdown.ListItem) bool {
	return !it.Heading && len(it.Text) >= len(testPrefix) && strings.EqualFold(it.Text[:len(testPrefix)], testPrefix)
}

// isCode reports whether s is a spec's code: capital letters alone.
func isCode(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return r < 'A' || r > 'Z' }) < 0
}

// ParseCandidateID reads a candidate's ID, CODE-candidate-n, which a spec
// change gives a new statement until the fold numbers it: its code, capital
// letters, and its number, a positive whole number written with no leading
// zero. ok is false for any other text, a statement's ID among them.
func ParseCandidateID(s string) (code string, number int, ok bool) {
	code, digits, found := strings.Cut(s, candidate)
	if !found || !isCode(code) {
		return "", 0, false
	}
	if _, number, ok = templates.ParseStatementID("X-" + digits); !ok {
		return "", 0, false
	}
	return code, number, true
}

// isCandidate reports whether s is a candidate's ID.
func isCandidate(s string) bool {
	_, _, ok := ParseCandidateID(s)
	return ok
}

// wholeNumber reads a whole number of zero or more written with no leading
// zero.
func wholeNumber(s string) (int, bool) {
	if s == "0" {
		return 0, true
	}
	if _, n, ok := templates.ParseStatementID("X-" + s); ok {
		return n, true
	}
	return 0, false
}

// ticketID reports whether s is the ID of a ticket of the form's project: its
// prefix, a hyphen, and seven lowercase hex digits.
func (c *specCheck) ticketID(s string) bool {
	digits, ok := strings.CutPrefix(s, c.form.Prefix+"-")
	return ok && c.form.Prefix != "" && len(digits) == 7 && strings.Trim(digits, "0123456789abcdef") == ""
}

// isPath reports whether s is a relative path of a repository, its parts
// joined by slashes, none empty or of dots alone (., .., or ...).
func isPath(s string) bool {
	if s == "" || strings.ContainsAny(s, `\`) {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if strings.Trim(part, ".") == "" {
			return false
		}
	}
	return true
}

// isTestName reports whether s is a test's name: a letter, then letters,
// digits, and underscores.
func isTestName(s string) bool {
	for i, r := range s {
		if !unicode.IsLetter(r) && (i == 0 || r != '_' && !unicode.IsDigit(r)) {
			return false
		}
	}
	return s != ""
}

// sameHeading reports whether a heading's plain text is a section's name,
// letter case and the space around it aside.
func sameHeading(text, name string) bool {
	return strings.EqualFold(strings.TrimSpace(text), strings.TrimSpace(name))
}

// kindWords names a block by its kind in a problem's words.
func kindWords(k markdown.BlockKind) string {
	switch k {
	case markdown.BlockParagraph:
		return "a paragraph"
	case markdown.BlockList:
		return "a list"
	case markdown.BlockTable:
		return "a table"
	case markdown.BlockCode:
		return "code"
	case markdown.BlockComment:
		return "an HTML comment"
	case markdown.BlockHeading:
		return "a heading"
	case markdown.BlockOther:
	}
	return "a block quote, HTML, or another block"
}

// heldWords names a block a statement or an example holds past its own
// paragraph.
func heldWords(k markdown.BlockKind) string {
	if k == markdown.BlockParagraph {
		return "a second paragraph"
	}
	return kindWords(k)
}
