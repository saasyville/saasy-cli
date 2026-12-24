// Package markdown reads Markdown documents through goldmark, a CommonMark
// parser with GitHub's tables, so that what saasy reads of a document's
// structure is what a renderer shows of it: a heading in fenced code, a list
// item in an HTML comment, or a table in a code block is none. It is the one
// package that imports goldmark, and the one place a regular expression may
// read Markdown's syntax (guard_test.go).
package markdown

import (
	"bytes"
	"slices"
	"strings"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/extension"
	east "github.com/yuin/goldmark/v2/extension/ast"
	"github.com/yuin/goldmark/v2/parser"
)

// Document is a Markdown document as goldmark parsed it.
type Document struct {
	source []byte
	root   ast.Node
	// lines is the offset each line after the first starts at.
	lines []int
}

// Parse reads source as CommonMark with GitHub's tables. A parser is made
// for each document: goldmark's shared extension values are not safe to use
// from two goroutines at once.
func Parse(source []byte) Document {
	p := parser.New(parser.WithExtensions(extension.NewTableParser()))
	d := Document{source: source, root: p.Parse(source)}
	for i, c := range source {
		if c == '\n' {
			d.lines = append(d.lines, i+1)
		}
	}
	return d
}

// ParseAfterFrontMatter is Parse with the document's front matter set aside:
// where its first line is ---, every line through the next line of --- is
// read as a blank one, so that none of it is read as Markdown (its closing
// line would make the line above it a setext heading) and every line after it
// keeps its number from the file's top. A document whose first line is not
// --- or whose front matter is never closed is read whole.
func ParseAfterFrontMatter(source []byte) Document {
	end := frontMatterEnd(source)
	if end == 0 {
		return Parse(source)
	}
	blank := bytes.Clone(source)
	for i := range end {
		if blank[i] != '\n' {
			blank[i] = ' '
		}
	}
	return Parse(blank)
}

// frontMatterEnd is the offset where the line closing source's front matter
// ends, 0 where it has none.
func frontMatterEnd(source []byte) int {
	fence := func(line []byte) bool { return string(bytes.TrimSuffix(line, []byte("\r"))) == "---" }
	first, rest, ok := bytes.Cut(source, []byte("\n"))
	if !ok || !fence(first) {
		return 0
	}
	at := len(first) + 1
	for {
		line, next, more := bytes.Cut(rest, []byte("\n"))
		if fence(line) {
			return at + len(line)
		}
		if !more {
			return 0
		}
		at += len(line) + 1
		rest = next
	}
}

// line is the line, from 1, the byte at pos stands on; 0 where goldmark gave
// the node no position.
func (d Document) line(pos int) int {
	if pos < 0 {
		return 0
	}
	n, _ := slices.BinarySearch(d.lines, pos+1)
	return n + 1
}

// text is a block's text as the document writes it, its markers taken off:
// each of its lines trimmed, the blank ones left out, joined by a space.
func (d Document) text(n ast.Node) string {
	block, ok := n.(ast.BlockNode)
	if !ok {
		return ""
	}
	var parts []string
	for _, seg := range block.Source() {
		if s := strings.TrimSpace(seg.Str(d.source)); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

// span is a paragraph's or a heading's text from offset from up to offset to
// as the document writes it: its inline Markdown kept, the markers of the
// lists and block quotes it stands in and its lines' indentation left out,
// every run of spaces, tabs, and line breaks one space, trimmed.
func (d Document) span(n ast.Node, from, to int) string {
	block, ok := n.(ast.BlockNode)
	if !ok {
		return ""
	}
	var parts []string
	for _, seg := range block.Source() {
		if start, stop := max(seg.Start, from), min(seg.Stop, to, len(d.source)); start < stop {
			parts = append(parts, string(d.source[start:stop]))
		}
	}
	return strings.Join(strings.FieldsFunc(strings.Join(parts, " "), spaceOrBreak), " ")
}

// spaceOrBreak reports whether r is a space, a tab, or a line break.
func spaceOrBreak(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r'
}

// Heading is a heading of a document: its text as written, inline Markdown
// kept and a closing sequence of hashes taken off, its line, and Following,
// the text of the paragraph right after it, "" where the next block is no
// paragraph. A text over several lines is joined by spaces.
type Heading struct {
	Text      string
	Line      int
	Following string
}

// FirstHeading is the document's first heading at its top level, ATX or
// setext, outside code, a block quote, a list, and HTML; false where it has
// none.
func (d Document) FirstHeading() (Heading, bool) {
	for n := d.root.FirstChild(); n != nil; n = n.NextSibling() {
		if n.Kind() != ast.KindHeading {
			continue
		}
		h := Heading{Text: d.text(n), Line: d.line(n.Pos())}
		if next := n.NextSibling(); next != nil && next.Kind() == ast.KindParagraph {
			h.Following = d.text(next)
		}
		return h, true
	}
	return Heading{}, false
}

// TaggedItem is a list item that opens with a bold title, in ** or __, and
// after it a parenthesis holding a code span: its line, the code span's text,
// and Exact, whether the parenthesis stands right after the title and one
// space and holds the code span alone, as - **Title** (`tag`).
type TaggedItem struct {
	Line  int
	Code  string
	Exact bool
}

// TaggedItems are the document's tagged items in their order, at any depth of
// lists and block quotes; an item in code or in HTML is none. The title and
// the parenthesis's opening stand on the item's first line.
func (d Document) TaggedItems() []TaggedItem {
	return d.taggedItems(func(ast.Node) bool { return true })
}

// InnerTaggedItems are the TaggedItems that WholeItems does not list as items
// of their own: each one inside another item, or in a block quote.
func (d Document) InnerTaggedItems() []TaggedItem {
	return d.taggedItems(func(item ast.Node) bool { return item.Parent().Parent() != d.root })
}

// taggedItems are the document's tagged items that which takes.
func (d Document) taggedItems(which func(item ast.Node) bool) []TaggedItem {
	var items []TaggedItem
	_ = ast.Walk(d.root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || n.Kind() != ast.KindListItem || !which(n) {
			return ast.WalkContinue, nil
		}
		if item, ok := d.tagged(n); ok {
			items = append(items, item)
		}
		return ast.WalkContinue, nil
	})
	return items
}

// tagged reads a list item as a tagged item, false where it is none.
func (d Document) tagged(item ast.Node) (TaggedItem, bool) {
	para := item.FirstChild()
	if para == nil || para.Kind() != ast.KindParagraph {
		return TaggedItem{}, false
	}
	title := para.FirstChild()
	if title == nil || title.Kind() != ast.KindStrong {
		return TaggedItem{}, false
	}
	// The text between the title and the code span: a parenthesis's opening,
	// not closed before the code span, on the title's line.
	between, n := "", title.NextSibling()
	for ; n != nil && n.Kind() == ast.KindText; n = n.NextSibling() {
		t := n.(*ast.Text)
		between += t.Value.Value(d.source)
		if t.SoftLineBreak() || t.HardLineBreak() {
			return TaggedItem{}, false
		}
	}
	open := strings.TrimLeft(between, " \t")
	if n == nil || n.Kind() != ast.KindCodeSpan || !strings.HasPrefix(open, "(") || strings.Contains(open, ")") {
		return TaggedItem{}, false
	}
	code := n.(*ast.CodeSpan)
	closed := false
	if next, ok := n.NextSibling().(*ast.Text); ok {
		closed = strings.HasPrefix(next.Value.Value(d.source), ")")
	}
	return TaggedItem{Line: d.line(item.Pos()), Code: code.Value.Value(d.source), Exact: between == " (" && closed}, true
}

// WholeItem is an item of a list at a document's top level, whole: its line,
// List, which of the document's lists it is in, from 0, and Source, its lines
// as the document writes them, from its marker's to its last that is not
// blank, its sub-items, its later paragraphs, and a code block's closing fence
// among them, each ending in a line break. An item written indented has as
// many of the spaces before its marker taken off each of its lines, so that
// it does not read as the sub-item of another one written before it. A line
// indented less than the item's text may read otherwise once they are gone:
// text that ran on from the line above may then open a block of its own, which
// OutsideFirstItem finds. Tag is how the item opens, nil where it is no tagged
// item.
type WholeItem struct {
	Line   int
	List   int
	Source string
	Tag    *TaggedItem
}

// WholeItems are the items of the document's lists at its top level, in their
// order. An item ends where the parser ends it, so what stands between two
// items or after the last, a heading, a paragraph, or an HTML comment, is in
// none; a sub-item is its item's, and a block quote's list, or one in code or
// in HTML, is no list of the document's.
func (d Document) WholeItems() []WholeItem {
	var out []WholeItem
	lists := 0
	for list := d.root.FirstChild(); list != nil; list = list.NextSibling() {
		if list.Kind() != ast.KindList {
			continue
		}
		for n := list.FirstChild(); n != nil; n = n.NextSibling() {
			item := WholeItem{Line: d.line(n.Pos()), List: lists, Source: d.whole(n)}
			if tag, ok := d.tagged(n); ok {
				item.Tag = &tag
			}
			out = append(out, item)
		}
		lists++
	}
	return out
}

// OutsideFirstItem is the line of the first thing the document holds beside
// the first item of a list it opens with: a second item, or another block of
// any kind; 0 where that one item is all there is. A document that opens with
// no list holds no such item, and its first line is the answer.
func (d Document) OutsideFirstItem() int {
	list := d.root.FirstChild()
	if list == nil || list.Kind() != ast.KindList {
		return 1
	}
	next := list.FirstChild().NextSibling()
	if next == nil {
		next = list.NextSibling()
	}
	if next == nil {
		return 0
	}
	return max(d.line(next.Pos()), 1)
}

// whole is a top-level list item's lines, as WholeItem's Source holds them:
// those up to the line of the block after it, the next item or else what
// follows its list.
func (d Document) whole(item ast.Node) string {
	next := item.NextSibling()
	if next == nil {
		next = item.Parent().NextSibling()
	}
	start, end := d.lineStart(item.Pos()), len(d.source)
	if next != nil {
		end = d.lineStart(next.Pos())
	}
	lines := bytes.SplitAfter(d.source[start:end], []byte("\n"))
	for len(lines) > 0 && len(bytes.TrimSpace(lines[len(lines)-1])) == 0 {
		lines = lines[:len(lines)-1]
	}
	var out strings.Builder
	for _, line := range lines {
		for cut := item.Pos() - start; cut > 0 && line[0] == ' '; cut-- {
			line = line[1:]
		}
		out.Write(line)
		if line[len(line)-1] != '\n' {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

// lineStart is the offset the line of the byte at pos starts at.
func (d Document) lineStart(pos int) int {
	if n := d.line(pos); n > 1 {
		return d.lines[n-2]
	}
	return 0
}

// plain is the text a node's inline content shows: its text with escapes and
// character references decoded, a code span's content, a link's and an
// image's text, an autolink's label, raw HTML left out, and a line break read
// as a space; trimmed.
func (d Document) plain(n ast.Node) string {
	var b strings.Builder
	var walk func(ast.Node)
	walk = func(n ast.Node) {
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			switch c := c.(type) {
			case *ast.Text:
				b.WriteString(c.Value.Value(d.source))
				if c.SoftLineBreak() || c.HardLineBreak() {
					b.WriteByte(' ')
				}
			case *ast.CodeSpan:
				b.WriteString(c.Value.Value(d.source))
			case *ast.AutoLink:
				b.WriteString(c.Label.Value(d.source))
			case *ast.RawHTML:
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return strings.TrimSpace(b.String())
}

// Section is a heading at a document's top level and what it opens: the
// blocks after it up to the next heading of its level or above. Text is the
// heading's plain text (inline Markdown's marks taken off, a code span's
// content and a link's text kept), Line its line. The zero Level is the
// document whole (Document.Whole), which has no heading.
type Section struct {
	Level int
	Text  string
	Line  int
	doc   Document
	// heading is the section's heading, nil for the document whole.
	heading ast.Node
}

// Sections are the document's headings at its top level, ATX and setext, in
// their order, each with the section it opens. A heading in code, a block
// quote, a list, or HTML is none.
func (d Document) Sections() []Section {
	var out []Section
	for n := d.root.FirstChild(); n != nil; n = n.NextSibling() {
		if h, ok := n.(*ast.Heading); ok {
			out = append(out, Section{Level: h.Level, Text: d.plain(h), Line: d.line(h.Pos()), doc: d, heading: h})
		}
	}
	return out
}

// Whole is the document whole as a section: every block of it, under no
// heading, for a file that is one section by its name.
func (d Document) Whole() Section {
	return Section{doc: d}
}

// blocks are the section's blocks at the document's top level.
func (s Section) blocks() []ast.Node {
	var out []ast.Node
	n := s.doc.root.FirstChild()
	if s.heading != nil {
		n = s.heading.NextSibling()
	}
	for ; n != nil; n = n.NextSibling() {
		if h, ok := n.(*ast.Heading); ok && s.heading != nil && h.Level <= s.Level {
			break
		}
		out = append(out, n)
	}
	return out
}

// walk calls visit with every node of the section's blocks as it enters it,
// in their order.
func (s Section) walk(visit func(ast.Node)) {
	for _, b := range s.blocks() {
		_ = ast.Walk(b, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			if entering {
				visit(n)
			}
			return ast.WalkContinue, nil
		})
	}
}

// Item is a list item with text: its line, and the plain text of its own
// first paragraph or heading that holds any.
type Item struct {
	Line int
	Text string
}

// Items are the section's list items with text, at any depth of its blocks,
// lists in lists and in block quotes among them, in their order. An item whose
// own content holds no text, one holding a list alone among them, is none,
// though the items of its list are read as their own; and an item in code or
// in HTML is none, as a renderer shows no list there.
func (s Section) Items() []Item {
	var out []Item
	s.walk(func(n ast.Node) {
		if n.Kind() != ast.KindListItem {
			return
		}
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			if c.Kind() != ast.KindParagraph && c.Kind() != ast.KindHeading {
				continue
			}
			if text := s.doc.plain(c); text != "" {
				out = append(out, Item{Line: s.doc.line(n.Pos()), Text: text})
				return
			}
		}
	})
	return out
}

// ListItem is a list item as it is written, with the items of its own lists.
// Its own text is the first paragraph or heading among its blocks, wherever
// it stands, none where it holds neither: Written is that text as the
// document writes it (span), Text its plain text, and Heading whether it is
// a heading's. Where that text's first inline is bold, in ** or __, Bold is
// the text inside the bold run as written and Rest the text after the run as
// written, and Alone is whether a space, a line break, or a backslash that
// breaks the line, and then more text, follow the run; Bold is "" where the
// text opens otherwise. Items are the items of the lists that stand directly
// in the item, in their order, each read the same way, and Blocks every other
// block it holds, in their order, each as a section's Lead reads it.
type ListItem struct {
	Line    int
	Written string
	Text    string
	Heading bool
	Bold    string
	Alone   bool
	Rest    string
	Items   []ListItem
	Blocks  []Block
}

// ListItems are the section's list items as a tree: the items of the lists
// among its blocks at the document's top level, under its deeper headings
// too, in their order, each with its own items at any depth. A block quote's
// list is no list of the section's, and an item in code or in HTML is none,
// as a renderer shows no list there. The zero Section has none.
func (s Section) ListItems() []ListItem {
	if s.doc.root == nil {
		return nil
	}
	var out []ListItem
	for _, b := range s.blocks() {
		if b.Kind() == ast.KindList {
			out = append(out, s.doc.listItems(b)...)
		}
	}
	return out
}

// listItems reads each item of a list.
func (d Document) listItems(list ast.Node) []ListItem {
	var out []ListItem
	for n := list.FirstChild(); n != nil; n = n.NextSibling() {
		if n.Kind() == ast.KindListItem {
			out = append(out, d.listItem(n))
		}
	}
	return out
}

// QuotedItems are the list items of the lists in the block quotes among the
// section's blocks, wherever a block quote stands, in a list item or in
// another block quote too, each list read as ListItems reads one, in their
// order. The zero Section has none.
func (s Section) QuotedItems() []ListItem {
	if s.doc.root == nil {
		return nil
	}
	var out []ListItem
	s.walk(func(n ast.Node) {
		if n.Kind() != ast.KindBlockquote {
			return
		}
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			if c.Kind() == ast.KindList {
				out = append(out, s.doc.listItems(c)...)
			}
		}
	})
	return out
}

// listItem reads a list item and the items of the lists it holds.
func (d Document) listItem(n ast.Node) ListItem {
	item := ListItem{Line: d.line(n.Pos())}
	own := false
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch k := c.Kind(); {
		case k == ast.KindList:
			item.Items = append(item.Items, d.listItems(c)...)
		case !own && (k == ast.KindParagraph || k == ast.KindHeading):
			own = true
			item.Written, item.Text, item.Heading = d.span(c, 0, len(d.source)), d.plain(c), k == ast.KindHeading
			if open, end, ok := d.bold(c); ok {
				item.Bold, item.Rest = d.span(c, open+2, end-2), d.span(c, end, len(d.source))
				item.Alone = d.breaks(end, item.Rest)
			}
		default:
			item.Blocks = append(item.Blocks, d.block(c))
		}
	}
	return item
}

// breaks reports whether the text at offset at parts what stands before it
// from rest, the text from there on as written, and more text follows: a
// space, a tab, or a line break, or a backslash right before a line break,
// which breaks the line, where it is no paragraph's last character.
func (d Document) breaks(at int, rest string) bool {
	switch {
	case at >= len(d.source) || rest == "":
		return false
	case d.source[at] == '\\':
		return at+1 < len(d.source) && (d.source[at+1] == '\n' || d.source[at+1] == '\r') && strings.TrimSpace(rest[1:]) != ""
	}
	return spaceOrBreak(rune(d.source[at]))
}

// bold is where the bold run a paragraph or a heading opens with stands in
// the source: open, its opening marker's offset, and end, the offset right
// after its closing marker, each marker two of * or of _; false where its
// first inline is not bold.
func (d Document) bold(block ast.Node) (open, end int, ok bool) {
	strong, isStrong := block.FirstChild().(*ast.Strong)
	if !isStrong {
		return 0, 0, false
	}
	open = strong.Pos()
	marker := func(at int) bool {
		return at >= 0 && at+2 <= len(d.source) && d.source[at] == d.source[open] && d.source[at+1] == d.source[open]
	}
	if open < 0 || open >= len(d.source) || d.source[open] != '*' && d.source[open] != '_' || !marker(open) {
		return 0, 0, false
	}
	next := strong.NextSibling()
	if next == nil {
		// The run closes the text: its closing marker is the text's last two
		// characters.
		b, isBlock := block.(ast.BlockNode)
		if !isBlock || len(b.Source()) == 0 {
			return 0, 0, false
		}
		last := b.Source()[len(b.Source())-1]
		end = last.Start + len(bytes.TrimRightFunc(d.source[last.Start:min(last.Stop, len(d.source))], spaceOrBreak))
		return open, end, end-2 >= open+2 && marker(end-2)
	}
	end = d.start(next)
	switch inner := d.closedInside(strong); {
	case end-2 >= open+2 && marker(end-2):
		return open, end, true
	case end >= open+2 && marker(end+inner):
		// A closing run longer than the bold's two: goldmark places the text
		// it leaves over at the run's start, though the run's first marks
		// close the emphasis that ends the bold's text, and the two after
		// them the bold.
		return open, end + inner + 2, true
	}
	return 0, 0, false
}

// closedInside is how many marks of the closing run of strong, a bold run,
// close emphasis inside it before its own two: the emphasis and bold of the
// same mark that end its text, one inside the other, one mark for each
// emphasis and two for each bold.
func (d Document) closedInside(strong ast.Node) int {
	n := 0
	for c := strong.LastChild(); c != nil; c = c.LastChild() {
		at := c.Pos()
		if at < 0 || at >= len(d.source) || d.source[at] != d.source[strong.Pos()] {
			break
		}
		switch c.Kind() {
		case ast.KindEmphasis:
			n++
		case ast.KindStrong:
			n += 2
		default:
			return n
		}
	}
	return n
}

// start is the offset an inline node starts at in the source, -1 where
// goldmark gave it no position: a code span's at its opening backticks, where
// its position is its content's.
func (d Document) start(n ast.Node) int {
	at := n.Pos()
	if n.Kind() == ast.KindCodeSpan {
		for at > 0 && at <= len(d.source) && d.source[at-1] == '`' {
			at--
		}
	}
	return at
}

// BlockKind is what a block is: a paragraph, a list, a table, code, fenced
// or indented, an HTML comment alone (an HTML block that opens <!-- with
// nothing but spaces after its first -->), a section's deeper heading
// (Section.Blocks), or another block (other HTML, a comment with more after
// it among them, a block quote, a thematic break, a link reference
// definition, a heading inside a list item).
type BlockKind string

const (
	BlockParagraph BlockKind = "paragraph"
	BlockList      BlockKind = "list"
	BlockTable     BlockKind = "table"
	BlockCode      BlockKind = "code"
	BlockComment   BlockKind = "comment"
	BlockHeading   BlockKind = "heading"
	BlockOther     BlockKind = "other"
)

// Block is a block of a section at the document's top level, or of a list
// item: its kind, its line, and for a paragraph its text, Written as the
// document writes it (span) and Text its plain text.
type Block struct {
	Kind    BlockKind
	Line    int
	Written string
	Text    string
}

// Lead are the blocks the section holds before the first heading among its
// blocks, a heading of any deeper level, in their order: for a level-one
// section, its title, the blocks between it and its first deeper heading;
// for the document whole, the blocks before its first heading. The zero
// Section has none.
func (s Section) Lead() []Block {
	if s.doc.root == nil {
		return nil
	}
	var out []Block
	for _, n := range s.blocks() {
		if n.Kind() == ast.KindHeading {
			return out
		}
		out = append(out, s.doc.block(n))
	}
	return out
}

// Blocks are every block the section holds at the document's top level, in
// their order, each as Lead reads one, and each of its deeper headings among
// them a BlockHeading with its line. The zero Section has none.
func (s Section) Blocks() []Block {
	if s.doc.root == nil {
		return nil
	}
	var out []Block
	for _, n := range s.blocks() {
		if n.Kind() == ast.KindHeading {
			out = append(out, Block{Kind: BlockHeading, Line: s.doc.line(n.Pos())})
			continue
		}
		out = append(out, s.doc.block(n))
	}
	return out
}

// block reads a block as Lead does.
func (d Document) block(n ast.Node) Block {
	b := Block{Kind: BlockOther, Line: d.line(n.Pos())}
	switch n := n.(type) {
	case *ast.Paragraph:
		b.Kind, b.Written, b.Text = BlockParagraph, d.span(n, 0, len(d.source)), d.plain(n)
	case *ast.List:
		b.Kind = BlockList
	case *east.Table:
		b.Kind = BlockTable
	case *ast.CodeBlock:
		b.Kind = BlockCode
	case *ast.HTMLBlock:
		if n.HTMLBlockKind == ast.HTMLBlockKind2 && d.commentAlone(n) {
			b.Kind = BlockComment
		}
	}
	return b
}

// commentAlone reports whether an HTML block that opens <!-- is a comment
// and nothing else: only spaces and line breaks follow the first --> in it.
// A renderer shows what follows that --> on its line as HTML, and a comment
// never closed hides the rest of its container, so neither is one.
func (d Document) commentAlone(n *ast.HTMLBlock) bool {
	_, after, closed := bytes.Cut(n.Value.Bytes(d.source), []byte("-->"))
	return closed && len(bytes.TrimFunc(after, spaceOrBreak)) == 0
}

// Table is a table of a document, in GitHub's form: Line is its header's
// line, Header the plain text of its header's cells, and Rows its body's rows.
// Its header has as many cells as its delimiter row, or the lines are no
// table.
type Table struct {
	Line   int
	Header []string
	Rows   []TableRow
}

// TableRow is a row of a table's body: its line, the plain text of each of its
// cells as the table reads them, as many as its header's, a \| in a cell read
// as a pipe; and Written, how many cells the row's own line writes, which the
// table pads a short row to and cuts a long row's down to.
type TableRow struct {
	Line    int
	Cells   []string
	Written int
}

// Tables are the section's tables, at any depth of its blocks, in their order.
// A table in code or in HTML is none.
func (s Section) Tables() []Table {
	var out []Table
	s.walk(func(n ast.Node) {
		if t, ok := n.(*east.Table); ok {
			out = append(out, s.doc.table(t))
		}
	})
	return out
}

// table reads a table node.
func (d Document) table(t *east.Table) Table {
	var out Table
	cells := func(row ast.Node) []string {
		var texts []string
		for c := row.FirstChild(); c != nil; c = c.NextSibling() {
			texts = append(texts, d.plain(c))
		}
		return texts
	}
	for part := t.FirstChild(); part != nil; part = part.NextSibling() {
		switch part := part.(type) {
		case *east.TableHeader:
			out.Line, out.Header = d.line(part.Pos()), cells(part)
		case *east.TableBody:
			for row := part.FirstChild(); row != nil; row = row.NextSibling() {
				out.Rows = append(out.Rows, TableRow{Line: d.line(row.Pos()), Cells: cells(row), Written: d.written(row.Pos())})
			}
		}
	}
	return out
}

// written counts the cells a table row writes on its line, from pos, where the
// row starts, to the line's end, by the table parser's own rule: the line
// trimmed, a pipe opening it and one closing it taken off, and the rest split
// at each pipe no backslash stands before.
func (d Document) written(pos int) int {
	if pos < 0 || pos > len(d.source) {
		return 0
	}
	line, _, _ := bytes.Cut(d.source[pos:], []byte("\n"))
	line = bytes.TrimSpace(line)
	start, limit := 0, len(line)
	if limit > 0 && line[0] == '|' {
		start++
	}
	if limit > 0 && line[limit-1] == '|' {
		limit--
	}
	n := 0
	for start < limit {
		end := start
		for end < limit && (line[end] != '|' || end > 0 && line[end-1] == '\\') {
			end++
		}
		n++
		start = end + 1
	}
	return n
}

// TextLine is the text a document shows on one of its lines: Line, from 1,
// and Text, what stands there of a paragraph's, a heading's, or a table
// cell's text, a link's and an image's text and a code span's content among
// it, escapes and character references decoded, or one line of a code
// block. Two parts of it that the source parts, by a mark or a cell's pipe,
// are joined by a space, and every run of spaces and tabs is one space,
// trimmed.
type TextLine struct {
	Line int
	Text string
}

// TextLines are the document's text, line by line, in its order: what a
// reader is shown of it as words, a link's or an image's destination never,
// nor an autolink's, whose text is its destination, nor HTML, raw or a
// block, nor a fenced code block's info string. A line with no text is none.
func (d Document) TextLines() []TextLine {
	return d.textLines(d.root)
}

// TitleLines are TextLines of the document's first heading alone, as
// FirstHeading finds it, none where it has no heading.
func (d Document) TitleLines() []TextLine {
	for n := d.root.FirstChild(); n != nil; n = n.NextSibling() {
		if n.Kind() == ast.KindHeading {
			return d.textLines(n)
		}
	}
	return nil
}

// textLines reads the text under n, as TextLines says.
func (d Document) textLines(n ast.Node) []TextLine {
	var out []TextLine
	// last is where the last part added ends in the source, so that a part
	// that starts there joins it with nothing.
	last := -1
	add := func(pos, end int, text string) {
		k := len(out) - 1
		switch {
		case text == "":
		case pos < 0 && k >= 0:
			// A text of goldmark's own making has no place of its own: it
			// stands where the last part ended.
			out[k].Text += text
		case pos < 0:
		case k >= 0 && out[k].Line == d.line(pos) && pos == last:
			out[k].Text += text
		case k >= 0 && out[k].Line == d.line(pos):
			out[k].Text += " " + text
		default:
			out = append(out, TextLine{Line: d.line(pos), Text: text})
		}
		if pos >= 0 {
			last = end
		}
	}
	_ = ast.Walk(n, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Text:
			end := -1
			if !n.Value.IsOwned() {
				end = n.Value.Index().Stop
			}
			add(n.Pos(), end, n.Value.Value(d.source))
		case *ast.CodeSpan:
			end := -1
			if !n.Value.IsOwned() {
				end = n.Value.Index().Stop
			}
			add(n.Pos(), end, n.Value.Value(d.source))
		case *ast.CodeBlock:
			for _, seg := range n.Value.Segments() {
				add(seg.Start, -1, seg.Str(d.source))
			}
			return ast.WalkSkipChildren, nil
		case *ast.AutoLink, *ast.RawHTML, *ast.HTMLBlock:
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	kept := out[:0]
	for _, l := range out {
		if l.Text = strings.Join(strings.FieldsFunc(l.Text, spaceOrBreak), " "); l.Text != "" {
			kept = append(kept, l)
		}
	}
	return kept
}

// Link is a link or an image of a document: its destination as written, its
// escapes and character references decoded, and its line.
type Link struct {
	Destination string
	Line        int
}

// Links are the document's links and images, inline and by reference, at any
// depth, in their order. One in code or in HTML is none, and so is an
// autolink, whose destination always names its scheme.
func (d Document) Links() []Link {
	var out []Link
	d.Whole().walk(func(n ast.Node) {
		switch n := n.(type) {
		case *ast.Link:
			out = append(out, Link{Destination: n.Destination.Value(d.source), Line: d.line(n.Pos())})
		case *ast.Image:
			out = append(out, Link{Destination: n.Destination.Value(d.source), Line: d.line(n.Pos())})
		}
	})
	return out
}
