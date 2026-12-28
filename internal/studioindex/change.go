package studioindex

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// A ticket's spec change, the section of its body under the ticket
// template's Spec change heading, where its spec row names a living spec:
// one list, HTML comments aside, an item per statement. An item's own text,
// written plain, is New and a candidate's ID of the spec's code, or Changed
// or Removed, a statement's ID the spec gave, ", was ", and its fingerprint,
// 12 lowercase hex characters; it is read as Markdown renders it, a run of
// spaces or a line break one space. Its sub-items are Under:, the heading a
// New statement joins; Text:, a New or a Changed statement, its examples its
// sub-items, held as a statement is but with no Test: line; and Note:, which
// every item takes; each at most once, in any order.

// The words that open an item of a spec change, and its sub-items' labels.
const (
	WordNew     = "New"
	WordChanged = "Changed"
	WordRemoved = "Removed"
	LabelUnder  = "Under:"
	LabelText   = "Text:"
	LabelNote   = "Note:"
	wasMark     = ", was "
)

// ChangeLabels are the labels of a spec change item's sub-items.
var ChangeLabels = []string{LabelUnder, LabelText, LabelNote}

const testOut = "take it out: the fold takes a statement's test from the run's statements report"

// changeWords are the words of the statement rules a spec change's Text:
// item is held to (heldIn).
var changeWords = statementWords{
	holds: "a statement holds its own paragraph and its examples alone: write what the block says as a statement of its own, a New item, write code as a code span in the paragraph, say the rest in the item's Note:, or move an HTML comment between the change's items, out of the item's indentation",
	test:  testOut,
	bold:  "write the example's text alone: the item names its statement by its ID, and the fold writes it",
}

// ChangeItem is an item of a spec change as ReadSpecChange reads it,
// whatever its form, which CheckSpecChange judges. Line is its line, and
// Written its own text, its first line, as the markdown package reads it
// (markdown.ListItem.Written). Word is New, Changed, or Removed, the word
// that text opens with as written here, cut at its first space of any kind,
// "" where it opens otherwise or is a heading's. ID is the text after the
// word up to its first space or comma, where that reads as the ID the word
// takes, a candidate's after New and a statement's after Changed or Removed,
// whatever follows it, "" where it does not; Fingerprint, after a Changed or
// Removed item's ID and ", was ", 12 lowercase hex characters, "" where they
// do not stand there. An ID alone is no sign the item passes: what follows
// it may not read, and a caller that needs the form held asks
// CheckSpecChange. Subs are its sub-items, in their order.
type ChangeItem struct {
	Line        int
	Written     string
	Word, ID    string
	Fingerprint string
	Subs        []ChangeSub
	// item is the item as the markdown package read it; named is what stands
	// where its ID belongs, the ID where one reads and the text after the word
	// otherwise; after is what follows an ID that reads, and was a Changed or
	// Removed item's text after its ", was " where marked.
	item              markdown.ListItem
	named, after, was string
	marked            bool
}

// ChangeSub is a sub-item of a spec change's item as read. Label is the
// label its own text opens with as written here, Under:, Text:, or Note:, ""
// for none, a heading's or a Test: line's among them, and Line its line.
// Written and Text are its own text after its label, as written and plain
// (markdown.ListItem's Written and Text), each trimmed: an Under:'s Text is
// the heading it names (Spec.HeadingsNamed), and a Text:'s Written the
// statement's text. Item is the sub-item whole, a Text:'s examples its Items.
type ChangeSub struct {
	Label         string
	Line          int
	Written, Text string
	Item          markdown.ListItem
}

// Sub is the item's first sub-item of the label given, false where it holds
// none.
func (it ChangeItem) Sub(label string) (ChangeSub, bool) {
	for _, sub := range it.Subs {
		if sub.Label == label {
			return sub, true
		}
	}
	return ChangeSub{}, false
}

// ReadSpecChange reads sec, a ticket's spec change, into its items: those of
// the lists among its blocks, under its deeper headings too, in their order,
// each line counted from the top of the document sec is of. It reads every
// item whatever its form; a caller that needs the form held asks
// CheckSpecChange, which judges this reading.
func ReadSpecChange(sec markdown.Section) []ChangeItem {
	var items []ChangeItem
	for _, it := range sec.ListItems() {
		items = append(items, readItem(it))
	}
	return items
}

// readItem reads an item of a spec change and its sub-items: its word, cut at
// the first space of any kind; then the text up to the next space or comma,
// its ID wherever that reads as the one its word takes, and what follows it,
// which after a Changed or Removed item's ID is its ", was " and its
// fingerprint where they stand there.
func readItem(it markdown.ListItem) ChangeItem {
	item := ChangeItem{Line: it.Line, Written: it.Written, item: it}
	for _, sub := range it.Items {
		label := labelOf(sub)
		item.Subs = append(item.Subs, ChangeSub{Label: label, Line: sub.Line, Written: strings.TrimSpace(strings.TrimPrefix(sub.Written, label)), Text: strings.TrimSpace(strings.TrimPrefix(sub.Text, label)), Item: sub})
	}
	word, rest := it.Written, ""
	if i := strings.IndexFunc(word, unicode.IsSpace); i >= 0 {
		word, rest = word[:i], strings.TrimLeftFunc(word[i:], unicode.IsSpace)
	}
	named, after := rest, ""
	if i := strings.IndexFunc(rest, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }); i >= 0 {
		named, after = rest[:i], rest[i:]
	}
	_, _, statement := templates.ParseStatementID(named)
	switch {
	case it.Heading:
	case word == WordNew:
		item.Word, item.named = word, rest
		if isCandidate(named) {
			item.ID, item.named, item.after = named, named, after
		}
	case word == WordChanged || word == WordRemoved:
		item.Word, item.named = word, rest
		if statement || isCandidate(named) {
			item.named, item.after = named, after
		}
		if statement {
			item.ID = named
			if was, ok := strings.CutPrefix(after, wasMark); ok {
				item.was, item.marked = was, true
			} else if after == strings.TrimSpace(wasMark) {
				item.marked = true
			}
			if item.marked && isFingerprint(item.was) {
				item.Fingerprint = item.was
			}
		}
	}
	return item
}

// lastWord is the last word of s, its words parted by spaces and commas.
func lastWord(s string) string {
	words := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	if len(words) == 0 {
		return ""
	}
	return words[len(words)-1]
}

// changeCheck is one spec change's check under way.
type changeCheck struct {
	// spec is the living spec the change is judged against, nil where its IDs
	// and Under: are not judged; ids is whether its code and its last-number
	// read, which its IDs are judged by.
	spec  *Spec
	ids   bool
	code  string
	found []Problem
	// at is where each ID of the change is first named, by its line.
	at map[string]int
}

func (c *changeCheck) add(kind Kind, line int, mend, text string, args ...any) {
	c.found = append(c.found, Problem{Kind: kind, Text: lineText(line, fmt.Sprintf(text, args...)), Mend: mend})
}

// CheckSpecChange holds sec, a ticket's spec change, to the change's form
// against spec, the living spec the ticket's spec row names, as CheckSpec
// read it, judging the change's items as ReadSpecChange reads them: nil, or
// a spec whose front matter did not read, holds the form alone, neither its
// IDs nor its Under: judged; a spec whose code or last-number did not read
// judges its Under: and not its IDs. Each problem's text names its line from
// the top of the document sec is of, the ticket's body. A fingerprint is held
// to its form alone: whether the statement still stands as it was is the
// fold's to judge.
func CheckSpecChange(sec markdown.Section, spec *Spec) []Problem {
	c := &changeCheck{at: map[string]int{}, code: "CODE"}
	if spec != nil && spec.read {
		c.spec, c.ids = spec, isCode(spec.Code) && spec.numbered
		if isCode(spec.Code) {
			c.code = spec.Code
		}
	}
	// Lists parted by HTML comments alone read as the one list they show.
	lists := 0
	for _, b := range sec.Blocks() {
		// Only lists and comments belong here. Reject any new block kind.
		//exhaustive:ignore
		switch b.Kind {
		case markdown.BlockComment:
		case markdown.BlockList:
			lists++
		default:
			c.add(Shape, b.Line, "a spec change is one list, an item per statement, HTML comments aside: say what it says in an item's Note:, or in another section of the body", "%s stands in the spec change", kindWords(b.Kind))
		}
	}
	if lists == 0 {
		c.add(Shape, sec.Line, "list the change's statements, an item each: "+itemMend(c.code, "")+"; or take the section out, heading and all, where no studio living spec changes", "the spec change holds no list")
	}
	for _, it := range ReadSpecChange(sec) {
		c.item(it)
	}
	return c.found
}

// item judges an item of the spec change: its own text, its ID, and its
// sub-items.
func (c *changeCheck) item(it ChangeItem) {
	c.head(it)
	whose := fmt.Sprintf("the item at line %d", it.Line)
	if it.ID != "" {
		whose = "the item " + it.Word + " " + it.ID
	}
	for _, b := range it.item.Blocks {
		c.add(StatementForm, b.Line, "an item of the spec change holds its first line and its sub-items Under:, Text:, and Note: alone: move an HTML comment between the items, out of the item's indentation, and say the rest in its Note:", "%s holds %s", whose, heldWords(b.Kind))
	}
	held := map[string]int{}
	for _, sub := range it.Subs {
		switch {
		case sub.Label == "" && isTest(sub.Item):
			c.add(UnknownField, sub.Line, testOut, "%s holds a Test: line", whose)
			continue
		case sub.Label == "":
			near := nearLabel(sub.Item)
			switch {
			case sub.Item.Heading:
				c.add(UnknownField, sub.Line, labelMend(it.Word), "%s holds a sub-item that is a heading, not a paragraph opening with its label", whose)
			case near != "":
				c.add(UnknownField, sub.Line, labelMend(it.Word), "%s holds a sub-item opening %q, not %s as written here", whose, firstWord(sub.Item), near)
			default:
				c.add(UnknownField, sub.Line, labelMend(it.Word), "%s holds a sub-item that is none of Under:, Text:, and Note:", whose)
			}
			// One refusal of a label written otherwise: the item is not said
			// to lack it besides.
			if _, twice := held[near]; near != "" && !twice {
				held[near] = sub.Line
			}
			continue
		}
		if line, twice := held[sub.Label]; twice {
			c.add(Twice, sub.Line, "keep one, and join what the other says to it", "%s holds %s twice, first at line %d", whose, sub.Label, line)
			continue
		}
		held[sub.Label] = sub.Line
		if refused := refused(it.Word, sub.Label); refused != "" {
			c.add(UnknownField, sub.Line, refused, "%s holds %s, which a %s item does not take", whose, sub.Label, it.Word)
			continue
		}
		switch sub.Label {
		case LabelText:
			c.text(sub, it.ID, whose)
		case LabelUnder:
			if c.paragraph(sub, whose) {
				c.under(sub.Line, sub.Text, whose)
			}
		default:
			c.paragraph(sub, whose)
		}
	}
	for _, label := range ChangeLabels {
		if _, ok := held[label]; !ok && required(it.Word, label) {
			c.add(MissingField, it.Line, fmt.Sprintf("add a sub-item, %s and %s", label, labelWhat(label)), "%s has no %s", whose, label)
		}
	}
}

// head judges an item's own text: its word, its ID, what follows it, and a
// Changed or Removed item's fingerprint. An ID that reads is judged twice and
// against the spec whatever follows it.
func (c *changeCheck) head(it ChangeItem) {
	mend := itemMend(c.code, it.Word)
	switch it.Word {
	case WordNew:
		code, _, ok := ParseCandidateID(it.ID)
		switch {
		case !ok:
			c.add(NotAnID, it.Line, mend, "the item %q names no candidate's ID, CODE-candidate-n, after New", it.Written)
			return
		case c.ids && code != c.spec.Code:
			c.add(OtherCode, it.Line, fmt.Sprintf("name it %s-candidate-<n>: a new statement takes its spec's code", c.spec.Code), "the item New %s names a candidate of the code %s, and the spec's code is %s", it.ID, code, c.spec.Code)
		}
		if it.after != "" {
			c.add(StatementForm, it.Line, mend, "the item New %s is followed by %q, and a New item's first line is the word and its candidate's ID alone", it.ID, strings.TrimSpace(it.after))
		}
		c.once(it.ID, it.Line)
	case WordChanged, WordRemoved:
		code, n, ok := templates.ParseStatementID(it.ID)
		switch {
		case !ok && isCandidate(it.named):
			c.add(NotAnID, it.Line, "write a new statement as a New item: Changed and Removed name a statement the spec holds by its ID, CODE-n", "the item %s %s names a candidate's ID", it.Word, it.named)
			return
		case !ok:
			c.add(NotAnID, it.Line, mend, "the item %q names no statement's ID, CODE-n, after %s", it.Written, it.Word)
			return
		case it.marked && it.was == "":
			c.add(StatementForm, it.Line, mend, "the item %s %s gives no fingerprint after , was", it.Word, it.ID)
		case it.marked && it.Fingerprint == "":
			c.add(StatementForm, it.Line, mend, "the item %s %s gives %q after , was, which is no fingerprint, 12 lowercase hex characters", it.Word, it.ID, it.was)
		case it.marked:
		case it.after == "":
			c.add(StatementForm, it.Line, mend, "the item %s %s gives no fingerprint after its ID", it.Word, it.ID)
		case strings.HasPrefix(strings.TrimLeftFunc(it.after, unicode.IsSpace), strings.TrimSpace(wasMark)):
			c.add(StatementForm, it.Line, mend, "the item %s %s has a space between its ID and , was, which follows the ID at once", it.Word, it.ID)
		case isFingerprint(lastWord(it.after)):
			c.add(StatementForm, it.Line, mend, "the item %s %s gives no , was between its ID and its fingerprint", it.Word, it.ID)
		default:
			c.add(StatementForm, it.Line, mend, "the item %s %s is followed by %q, not , was and a fingerprint, 12 lowercase hex characters", it.Word, it.ID, strings.TrimSpace(it.after))
		}
		c.once(it.ID, it.Line)
		if c.ids {
			c.given(it.Line, it.Word, it.ID, code, n)
		}
	default:
		switch {
		case it.item.Heading:
			c.add(StatementForm, it.Line, mend, "an item of the spec change opens with a heading, not its first line as a paragraph")
		case it.Written == "":
			c.add(StatementForm, it.Line, mend, "an item of the spec change opens with no text, not its first line as a paragraph")
		default:
			c.add(StatementForm, it.Line, mend, "an item of the spec change opens %q, not New, Changed, or Removed as written here", firstWord(it.item))
		}
	}
}

// itemMend is the mend of an item's first line by its word, of the spec's
// code given: the form of a first line of its word and the sub-items its
// word takes, or each word's where its word does not read.
func itemMend(code, word string) string {
	as := func(word string) string {
		form := word + " " + code + "-14, was 3f9a2c1e0b7d"
		if word == WordNew {
			form = word + " " + code + "-candidate-1"
		}
		return "as " + form + ", then " + subItems(word)
	}
	const fingerprint = "; the fingerprint the statement's in `saasy spec check <spec> --json`"
	switch word {
	case WordNew:
		return "write the item's first line plain, " + as(word)
	case WordChanged, WordRemoved:
		return "write the item's first line plain, " + as(word) + fingerprint
	}
	return "write the item's first line plain, " + as(WordNew) + "; " + as(WordChanged) + "; or " + as(WordRemoved) + fingerprint
}

// subItems names the sub-items an item of the word given takes, each of them
// required (required): a New item's three, a Changed item's two, a Removed
// item's one.
func subItems(word string) string {
	switch word {
	case WordNew:
		return "its sub-items Under:, Text:, and Note:"
	case WordChanged:
		return "its sub-items Text: and Note:"
	}
	return "its sub-item Note:"
}

// labelMend is the mend of an item's sub-item that opens with none of its
// labels as written here, by the item's word.
func labelMend(word string) string {
	switch word {
	case WordNew, WordChanged:
		return fmt.Sprintf("a %s item takes %s alone, each opening its own paragraph with its label as written here: say the rest in its Note:, or make an example of the statement a sub-item of its Text:", word, subItems(word))
	case WordRemoved:
		return fmt.Sprintf("a %s item takes %s alone, opening its own paragraph with its label as written here: say the rest in it", word, subItems(word))
	}
	return "an item takes those of Under:, Text:, and Note: its word does, each opening its own paragraph with its label as written here: say the rest in its Note:"
}

// once refuses an ID named a second time in the change.
func (c *changeCheck) once(id string, line int) {
	if first, twice := c.at[id]; twice {
		c.add(Twice, line, "give each statement one item, joining what the two say", "the change names %s twice, first at line %d", id, first)
		return
	}
	c.at[id] = line
}

// given refuses a Changed or Removed ID the spec never gave: of its own code
// numbered above its last-number, or of another code standing nowhere in it.
func (c *changeCheck) given(line int, word, id, code string, n int) {
	const mend = "name a statement the spec gave, of its code and numbered at most its last-number, or of another code and standing in it, moved there at a split: a new statement is a New item"
	if code == c.spec.Code {
		if n > c.spec.LastNumber {
			c.add(NotInSpec, line, mend, "the item %s %s names a statement the spec never gave: its last-number is %d", word, id, c.spec.LastNumber)
		}
		return
	}
	for _, st := range c.spec.Statements {
		if st.ID == id {
			return
		}
	}
	c.add(NotInSpec, line, mend, "the item %s %s names a statement of the code %s, which does not stand in the spec, of the code %s", word, id, code, c.spec.Code)
}

// required reports whether an item of the word given takes the sub-item of
// the label given; one whose word does not read takes none.
func required(word, label string) bool {
	switch label {
	case LabelNote:
		return word != ""
	case LabelText:
		return word == WordNew || word == WordChanged
	}
	return word == WordNew
}

// refused is the mend of a sub-item an item of the word given does not take,
// "" where it takes it or its word does not read.
func refused(word, label string) string {
	switch {
	case label == LabelUnder && (word == WordChanged || word == WordRemoved):
		return "take it out: a statement keeps its place in the spec, and Under: names where a New one joins"
	case label == LabelText && word == WordRemoved:
		return "take it out: a Removed item names its statement and says why in its Note:"
	}
	return ""
}

// paragraph judges a sub-item that is one paragraph with nothing under it,
// Under: or Note:, false where its text after its label is empty.
func (c *changeCheck) paragraph(sub ChangeSub, whose string) bool {
	for _, b := range sub.Item.Blocks {
		c.add(StatementForm, b.Line, fmt.Sprintf("its %s is one paragraph: join a second paragraph to it, and move an HTML comment between the change's items", sub.Label), "%s's %s holds %s", whose, sub.Label, heldWords(b.Kind))
	}
	if len(sub.Item.Items) > 0 {
		c.add(StatementForm, sub.Item.Items[0].Line, fmt.Sprintf("write it in the %s's paragraph, with nothing under it", sub.Label), "%s's %s has a sub-item", whose, sub.Label)
	}
	if sub.Text == "" {
		c.add(MissingField, sub.Line, fmt.Sprintf("write after %s %s", sub.Label, labelWhat(sub.Label)), "%s's %s is empty", whose, sub.Label)
		return false
	}
	return true
}

// HeadingsNamed are the headings of the spec a spec change's Under: names by
// text, its plain text after its label (ChangeSub.Text): each of Headings, a
// heading that holds statements or stands beneath one, whose plain text is
// it, letter case and the space around it aside, so that a code span or a
// mark in either is read as the text it shows. An Under: names one.
func (s Spec) HeadingsNamed(text string) []Heading {
	var named []Heading
	for _, h := range s.Headings {
		if sameHeading(h.Text, text) {
			named = append(named, h)
		}
	}
	return named
}

// under judges what a New item's Under: names: one heading of the spec that
// holds statements or stands beneath one (Spec.HeadingsNamed).
func (c *changeCheck) under(line int, value, whose string) {
	if c.spec == nil {
		return
	}
	var texts []string
	for _, h := range c.spec.Headings {
		texts = append(texts, h.Text)
	}
	switch named := c.spec.HeadingsNamed(value); len(named) {
	case 0:
		mend := "the spec holds no heading of statements"
		if len(texts) > 0 {
			mend = "name one of the spec's headings that hold statements, or a deeper heading beneath one, by its text: " + strings.Join(texts, ", ")
		}
		c.add(NotInSpec, line, mend+"; a statement for a heading the spec lacks waits for the heading", "%s's Under: names %q, which is no heading of the spec that holds statements or stands beneath one", whose, value)
	case 1:
	default:
		c.add(NotInSpec, line, "give the two headings texts of their own in the spec, then name one", "%s's Under: names %q, which the headings at lines %d and %d share", whose, value, named[0].Line, named[1].Line)
	}
}

// text judges a New or a Changed item's Text:, the statement it holds: its
// text after the label one paragraph, not empty and not opening with an ID
// in bold, and held as a statement is, with no Test: line.
func (c *changeCheck) text(sub ChangeSub, id, whose string) {
	if sub.Written == "" {
		c.add(MissingField, sub.Line, "write the statement after Text:, one paragraph, its examples its sub-items", "%s's Text: holds no statement", whose)
	} else if bold := openingBold(sub.Written); bold != "" {
		if _, _, ok := templates.ParseStatementID(bold); ok || isCandidate(bold) {
			c.add(StatementForm, sub.Line, "write the statement's text alone after its label: the item names its statement by its ID, and the fold writes it", "%s's Text: opens with %q in bold", whose, bold)
		}
	}
	statement := "the statement of " + whose
	if id != "" {
		statement = "the statement " + id
	}
	heldIn(sub.Item, statement, changeWords, c.add)
}

// labelOf is the label a sub-item of a spec change's item opens with as
// written here, its own text a paragraph; "" for none.
func labelOf(sub markdown.ListItem) string {
	if sub.Heading {
		return ""
	}
	for _, label := range ChangeLabels {
		if strings.HasPrefix(sub.Written, label) {
			return label
		}
	}
	return ""
}

// nearLabel is the label a sub-item's plain text opens with in another
// letter case or in marks, "" for none.
func nearLabel(sub markdown.ListItem) string {
	for _, label := range ChangeLabels {
		if len(sub.Text) >= len(label) && strings.EqualFold(sub.Text[:len(label)], label) {
			return label
		}
	}
	return ""
}

// labelWhat says what follows a sub-item's label.
func labelWhat(label string) string {
	switch label {
	case LabelUnder:
		return "the heading of the spec the statement joins, by its text"
	case LabelText:
		return "the statement, one paragraph, its examples its sub-items"
	}
	return "what the change does to the statement and why"
}

// firstWord is the first word of an item's own text as written.
func firstWord(it markdown.ListItem) string {
	if words := strings.Fields(it.Written); len(words) > 0 {
		return words[0]
	}
	return ""
}

// openingBold is the text inside the bold run written opens with, in ** or
// __, "" where it opens otherwise.
func openingBold(written string) string {
	for _, mark := range []string{"**", "__"} {
		if rest, ok := strings.CutPrefix(written, mark); ok {
			if inner, _, closed := strings.Cut(rest, mark); closed {
				return inner
			}
		}
	}
	return ""
}

// isFingerprint reports whether s has a fingerprint's form: 12 lowercase hex
// characters.
func isFingerprint(s string) bool {
	return len(s) == 12 && strings.Trim(s, "0123456789abcdef") == ""
}
