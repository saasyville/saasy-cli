package studioindex

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// The handbook's rule IDs: each rule is a list item opening with its bold
// title, a space, and its ID in a code span in parentheses, as in
// - **Self-contained** (`self-contained`), at any depth of lists and block
// quotes (markdown.Document.TaggedItems). An item opening with a bold title
// and a parenthesis holding code in any other way is a rule in a broken
// form. In each file of the handbook, the items of the lists under a level-
// two Rules heading and its subheadings are its rules, each of them needing
// an ID; an item's own sub-items, and a block quote's list, are none of
// them. The handbook is one file, or a folder of parts once it is split,
// never both.

// rulesHeading is the level-two heading, in any letter case, a handbook
// file's rules stand under.
const rulesHeading = "Rules"

// judgesHandbook is the files the handbook's check judges: its one file and
// each Markdown file directly in its folder of parts.
func judgesHandbook(p string) bool {
	return p == config.StudioHandbookFile || path.Dir(p) == config.StudioHandbookDir && strings.HasSuffix(p, ".md")
}

// twiceMend is how one ID on two rules is mended, whichever file holds them.
const twiceMend = "give one of the two rules an ID of its own: a finding cites a rule by its ID, and the tally counts by it"

// badOpening is what is wrong with how a rule's item opens, in the handbook
// or in the project's rules, nil where nothing is: its bold title and its ID
// not in their form, an ID that is not one, or one opening with the prefix of
// saasy's own rules.
func badOpening(item markdown.TaggedItem) *Problem {
	switch id := item.Code; {
	case !item.Exact:
		return problem(Shape, "write the rule's ID right after its bold title and one space, alone in a code span in parentheses, as - **Title** (`example-rule`); a parenthesis of other words goes after the title's sentence", "the item opens with a bold title and a parenthesis holding code, and not in a rule's form")
	case !IsTrackID(id):
		return problem(NotAnID, "write the ID in lowercase letters and digits, in words joined by single hyphens, within 64 characters, as example-rule", "the rule's ID %q is not in a rule ID's form", id)
	case strings.HasPrefix(id, templates.RulePrefix):
		return problem(NameTaken, fmt.Sprintf("give the rule an ID of its own that does not open with %s: saasy's own rules and the project's are one set, and the prefix keeps them apart", templates.RulePrefix), "the rule's ID %q opens with %s, which only saasy's own rules' IDs do", id, templates.RulePrefix)
	}
	return nil
}

// Handbook finds every way the handbook's rule IDs break their format: an
// item in a broken form, an ID that is not one, an ID used twice across the
// handbook, one of builtin, saasy's own rules' IDs, or one opening with their
// prefix, templates.RulePrefix; and a rule under a Rules heading with no ID.
// A handbook none of whose files holds a Rules heading is a NoRulesSection
// problem, said once. The handbook is its one file or each Markdown file
// directly in its folder of parts; both at once is a problem, and neither is
// no problem at all. It writes no index: its Folder is the one that holds
// both, which its Read is under.
func Handbook(studio string, builtin []string) Result {
	res := Result{Folder: path.Dir(config.StudioHandbookFile), judges: judgesHandbook}
	type part struct {
		file string
		raw  []byte
	}
	var parts []part
	raw, p, fileMissing := readFile(studio, config.StudioHandbookFile)
	switch {
	case p != nil && p.File == ".":
		res.Problems = append(res.Problems, *p)
		return res
	case p != nil:
		res.Problems = append(res.Problems, *p)
	case !fileMissing:
		parts = append(parts, part{config.StudioHandbookFile, raw})
	}
	folder, p, dirMissing := openFolder(studio, config.StudioHandbookDir)
	if p != nil {
		res.Problems = append(res.Problems, *p)
	}
	if folder != nil {
		defer folder.Close()
		entries, err := fs.ReadDir(folder.FS(), ".")
		if err != nil {
			p := unreadable(err)
			p.File = config.StudioHandbookDir
			res.Problems = append(res.Problems, *p)
		}
		for _, e := range entries {
			name, file := e.Name(), path.Join(config.StudioHandbookDir, e.Name())
			if !strings.HasSuffix(name, ".md") || e.IsDir() {
				continue
			}
			var raw []byte
			switch {
			case strings.IndexFunc(name, cli.Unseen) >= 0:
				p = problem(UnprintableName, "rename it with no character that draws nothing: no control, format, or blank character but a plain space", "its name holds a character that draws nothing")
			case e.Type()&os.ModeSymlink != 0:
				p = problem(Link, "use a plain file", "a link is refused")
			default:
				raw, p = readEntry(folder, name, false)
			}
			if p != nil {
				p.File = file
				res.Problems = append(res.Problems, *p)
				continue
			}
			parts = append(parts, part{file, raw})
		}
	}
	if !fileMissing && !dirMissing {
		res.Problems = append(res.Problems, Problem{Kind: Shape, File: config.StudioHandbookFile,
			Text: fmt.Sprintf("the handbook is both this file and the folder of parts %s", config.StudioHandbookDir),
			Mend: "keep the handbook one way: this one file, or its parts in the folder alone"})
	}
	first := map[string]string{}
	res.ruleIDs = first
	sectioned := false
	for _, part := range parts {
		res.Read = append(res.Read, File{Path: part.file, Object: blobID(part.raw)})
		doc := markdown.Parse(part.raw)
		var found []lined
		add := func(line int, kind Kind, mend, text string, args ...any) {
			found = append(found, lined{line, Problem{Kind: kind, File: part.file, Text: fmt.Sprintf(text, args...), Mend: mend}})
		}
		tagged := map[int]bool{}
		for _, item := range doc.TaggedItems() {
			tagged[item.Line] = true
			id, at := item.Code, fmt.Sprintf("%s, line %d", part.file, item.Line)
			p := badOpening(item)
			switch {
			case p != nil:
				add(item.Line, p.Kind, p.Mend, "%s", p.Text)
			case slices.Contains(builtin, id):
				add(item.Line, NameTaken, "give the rule an ID of its own: saasy's own rules and the project's are one set", "the rule's ID %q is one of saasy's own rules'", id)
			case first[id] != "":
				add(item.Line, Twice, twiceMend, "the rule's ID %q is the rule's at %s too", id, first[id])
			default:
				first[id] = at
			}
		}
		for _, s := range doc.Sections() {
			if s.Level != 2 || !strings.EqualFold(s.Text, rulesHeading) {
				continue
			}
			sectioned = true
			for _, item := range s.ListItems() {
				if !tagged[item.Line] {
					add(item.Line, MissingField, "open the rule with its bold title and its ID, alone in a code span in parentheses, as - **Title** (`example-rule`); an item that is no rule goes outside the section, and an example rule into a code block", "the rule has no ID: every item of a list under the %s heading is a rule, and a finding cites a rule by its ID", rulesHeading)
				}
			}
		}
		res.Problems = append(res.Problems, inLines(found)...)
	}
	if len(parts) > 0 && !sectioned {
		file := config.StudioHandbookFile
		if fileMissing {
			file = config.StudioHandbookDir
		}
		res.Problems = append(res.Problems, Problem{Kind: NoRulesSection, File: file,
			Text: fmt.Sprintf("the handbook has no ## %s heading, so none of its list items is held to need an ID", rulesHeading),
			Mend: fmt.Sprintf("put the project's own rules under a ## %s heading, each with its ID, as - **Title** (`example-rule`)", rulesHeading)})
	}
	slices.SortStableFunc(res.Problems, func(a, b Problem) int { return strings.Compare(a.File, b.File) })
	return res
}
