package run

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// Row is one row of an Inputs table: where a file is, which file,
// which part of it, and why the Builder loads it.
type Row struct {
	Source  string `json:"source"`
	File    string `json:"file"`
	Section string `json:"section"`
	Why     string `json:"why"`
}

// The sources a row may name. A blueprints row and a spec row name a file of
// the studio, by its path under blueprints/, and preflight opens it. A repo
// row names a file of a code repo, which preflight never opens: the Builder's
// own repo, or with "repo:<builder>" the repo of the Builder named.
const (
	SourceBlueprints = "blueprints"
	SourceSpec       = "spec"
	SourceRepo       = "repo"
)

// Whole is the Section cell of a row that names a file from top to bottom.
const Whole = "whole"

// inputsHeading is the section a table is looked for under.
const inputsHeading = templates.InputsSection

// inputsColumns are the Inputs table's header, in its order.
var inputsColumns = []string{"Source", "File", "Section", "Why"}

var (
	// numberedRe is the numbering a heading may start with: "8. ", "10.2 ".
	numberedRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*\.?[ \t]+`)
	// schemeRe is a URL's scheme, which a link to a file has none of.
	schemeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
)

// named reports whether a heading's plain text is a section's name, letter
// case and the space around it aside.
func named(text, name string) bool {
	return strings.EqualFold(strings.TrimSpace(text), name)
}

// section is the first level-two heading of doc named name, wherever it
// stands, and the section it opens.
func section(doc markdown.Document, name string) (markdown.Section, bool) {
	for _, s := range doc.Sections() {
		if s.Level == 2 && named(s.Text, name) {
			return s, true
		}
	}
	return markdown.Section{}, false
}

// ParseInputs reads the Inputs table of a ticket body or a spec: the first
// table of its `## Inputs` section. found is false when the text has no such
// section. A section whose table cannot be read is an error that names the
// line: a preflight that guessed at a row would be checking something nobody
// wrote.
func ParseInputs(text string) (rows []Row, found bool, err error) {
	sec, found := section(markdown.Parse([]byte(text)), inputsHeading)
	if !found {
		return nil, false, nil
	}
	rows, _, err = inputsIn(sec)
	return rows, true, err
}

// inputsIn reads the first table of sec, a document's Inputs section or a
// file that is one, as its Inputs table, through the markdown package, and
// returns its rows and its header's line. Each cell is its plain text, a code
// span's content and a link's text read from its nodes, \| a pipe; a row is
// held to the cells its own line writes, which the table pads or cuts. A row
// any of whose cells holds, as the parser decoded its character references, a
// character that draws nothing (cli.Unseen), a line break among them, is
// refused, not cleaned, so the ticket's author sees what was wrong: a cell
// goes into the run's prompt, after its own lines.
func inputsIn(sec markdown.Section) (rows []Row, line int, err error) {
	tables := sec.Tables()
	if len(tables) == 0 {
		where := fmt.Sprintf("line %d: the Inputs section", sec.Line)
		if sec.Level == 0 {
			where = "the Inputs file"
		}
		return nil, 0, fmt.Errorf("%s holds no table: it needs the header | Source | File | Section | Why |, a |---| line under it, and a row per file", where)
	}
	table := tables[0]
	if len(table.Header) != len(inputsColumns) {
		return nil, table.Line, fmt.Errorf("line %d: the Inputs table has %d columns; it has four: Source, File, Section, Why", table.Line, len(table.Header))
	}
	for j, want := range inputsColumns {
		if !named(table.Header[j], want) {
			return nil, table.Line, fmt.Errorf("line %d: column %d of the Inputs table is %q; the columns are Source, File, Section, Why", table.Line, j+1, table.Header[j])
		}
	}
	rows = []Row{}
	for _, r := range table.Rows {
		if r.Written != len(inputsColumns) {
			return nil, table.Line, fmt.Errorf("line %d: an Inputs row has %d cells; it has four: Source, File, Section, Why", r.Line, r.Written)
		}
		for j, cell := range r.Cells {
			if i := strings.IndexFunc(cell, cli.Unseen); i >= 0 {
				unseen, _ := utf8.DecodeRuneInString(cell[i:])
				return nil, table.Line, fmt.Errorf("line %d: the Inputs row's %s cell holds a character that draws nothing (%U), a line break or another: a cell is one line of text that shows, so write it out", r.Line, inputsColumns[j], unseen)
			}
		}
		rows = append(rows, Row{Source: r.Cells[0], File: r.Cells[1], Section: r.Cells[2], Why: r.Cells[3]})
	}
	return rows, table.Line, nil
}

// headingTexts are the plain texts of a document's headings at its top level,
// at every level.
func headingTexts(doc markdown.Document) []string {
	var texts []string
	for _, s := range doc.Sections() {
		texts = append(texts, s.Text)
	}
	return texts
}

// missingSections returns the parts of a Section cell that name no heading of
// the file. The cell is "whole", or one or more headings separated by ";".
// A heading is named by its text, by its text without its number, or by how
// it begins up to a word's end: "8", "§8", and "Safeguards" all name
// "## 8. Safeguards", and "Part 1.7" names "# Part 1.7 Gate" and not
// "# Part 1.70 ...".
func missingSections(heads []string, cell string) []string {
	if strings.EqualFold(strings.TrimSpace(cell), Whole) {
		return nil
	}
	var missing []string
	for _, ref := range strings.Split(cell, ";") {
		ref = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ref), "§"))
		if ref == "" {
			continue
		}
		if !namesHeading(heads, ref) {
			missing = append(missing, ref)
		}
	}
	if len(missing) == 0 && strings.Trim(cell, " ;§") == "" {
		return []string{"(empty)"}
	}
	return missing
}

func namesHeading(heads []string, ref string) bool {
	for _, h := range heads {
		for _, candidate := range []string{h, numberedRe.ReplaceAllString(h, "")} {
			if begins(candidate, ref) {
				return true
			}
		}
	}
	return false
}

// begins reports whether text is ref, or starts with ref at a word's end.
func begins(text, ref string) bool {
	t, r := []rune(text), []rune(ref)
	if len(t) < len(r) || !strings.EqualFold(string(t[:len(r)]), ref) {
		return false
	}
	if len(t) == len(r) {
		return true
	}
	next := t[len(r)]
	return !unicode.IsLetter(next) && !unicode.IsDigit(next)
}

// links returns the destinations of a document's links and images, read
// through the markdown package, that point at a file: no scheme, not a place
// in the same page. Each is returned without its fragment and with its
// percent escapes undone. A link in code or in an HTML comment is shown, not
// followed.
func links(doc markdown.Document) []string {
	var targets []string
	for _, l := range doc.Links() {
		target := l.Destination
		if target == "" || strings.HasPrefix(target, "#") || schemeRe.MatchString(target) || strings.HasPrefix(target, "//") {
			continue
		}
		target, _, _ = strings.Cut(target, "#")
		if plainPath, err := url.PathUnescape(target); err == nil {
			target = plainPath
		}
		if target != "" {
			targets = append(targets, target)
		}
	}
	return targets
}
