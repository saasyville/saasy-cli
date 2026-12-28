package charter

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// A charter's layout is checked the same way whether its files come from a
// commit or from the folder on disk: both are turned into a list of nodes.

// nodeKind is what one path of a charter is.
type nodeKind int

const (
	regular nodeKind = iota
	link
	submodule
	// other is anything else a folder can hold: a repository of its own, a
	// socket, a device.
	other
)

// node is one path of a charter, relative to its top folder, with forward
// slashes.
type node struct {
	Path string
	Kind nodeKind
}

// What a charter may hold is mayHold's to say. Everything saasy does not
// read is refused, so a mistyped file name is never taken for one that
// counts, and nothing a charter holds is ever silently ignored. README.md is
// the one exception: it is never read, and a repo on a code host wants one.
//
// The names under architect/ join with the code that reads them, and with
// what a sync shows line by line before it pushes a commit it did not make
// (show): a file something reads is a file the Chief is shown.

// checkLayout returns what is wrong with the files of a charter, one line
// each, sorted by path; none when the layout is sound.
func checkLayout(nodes []node) []string {
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Path < nodes[j].Path })
	var problems []string
	found := false
	for _, n := range nodes {
		shown := printable(n.Path)
		switch n.Kind {
		case link:
			problems = append(problems, fmt.Sprintf("%s is a link; every file of a charter is a regular file, since a link leads wherever it was pointed", shown))
			continue
		case submodule:
			problems = append(problems, fmt.Sprintf("%s is a repository inside the charter (a submodule, or a folder with a git folder of its own); a charter holds regular files only", shown))
			continue
		case other:
			problems = append(problems, fmt.Sprintf("%s is not a regular file", shown))
			continue
		case regular:
		}
		if n.Path == TemplatesDir+templates.OldLevelsFile {
			problems = append(problems, fmt.Sprintf("%s is the review levels' old name, and the levels a Builder rates its files by are the risk levels now, 1 to 5 by where a file is and what the change does: a project's own is %s%s, rewritten on the new table, which `saasy templates show %s` prints", shown, TemplatesDir, templates.RiskLevelsFile, templates.RiskLevelsFile))
			continue
		}
		if n.Path == TemplatesDir+templates.OldBuilderFile {
			problems = append(problems, fmt.Sprintf("%s is the old name of the Builder's instructions: a project's own are %s%s now. Move the file there, and take out of it what saasy's rules say, which each run is given beside it whatever it holds; `saasy templates show %s` prints saasy's own", shown, TemplatesDir, templates.BuilderFile, templates.BuilderFile))
			continue
		}
		if !mayHold(n.Path) {
			problems = append(problems, fmt.Sprintf("%s is not a file this saasy reads from a charter: it reads %s and %s, under %s the project's own %s, and under %s the Architect's %s; %s may sit beside them. A file saasy would ignore is refused, so that a mistyped name is not taken for one that counts", shown, File, RosterFile, TemplatesDir, overridableNames, ArchitectDir, architectNames, Readme))
			continue
		}
		if n.Path == File {
			found = true
		}
	}
	if !found {
		problems = append(problems, fmt.Sprintf("there is no %s, the one file every charter has", File))
	}
	return problems
}

// printable makes a path safe to put in a message, cut at 160 characters: a
// charter's file names are whatever somebody committed, and every character
// of one that does not print, a direction mark or a C1 control among them,
// is written out (cli.WrittenOut).
func printable(s string) string {
	n := 0
	for i := range s {
		if n == 160 {
			return cli.WrittenOut(s[:i]) + "..."
		}
		n++
	}
	return cli.WrittenOut(s)
}

// writtenOut is a check's problems as they are printed: each written out
// (cli.WrittenOut) where they are collected, once, so that no message a
// reader of a charter's file gives, now or later, prints that file's text
// raw. A problem written out already is not changed: the writer leaves a
// backslash as it is.
func writtenOut(problems []string) []string {
	for i, p := range problems {
		problems[i] = cli.WrittenOut(p)
	}
	return problems
}

// writtenOutError is an error whose text names what a charter's folder
// holds, written out (cli.WrittenOut) as a problem is, and unwrapped as it
// was.
type writtenOutError struct{ err error }

func (e writtenOutError) Error() string { return cli.WrittenOut(e.err.Error()) }
func (e writtenOutError) Unwrap() error { return e.err }

// whole makes a line or a path safe to print and cuts nothing from it, for
// text the Chief decides on (show). Every character that draws nothing, or
// that moves what is drawn (cli.Unseen: a control character, a zero-width
// one, a change of writing direction, a variation selector), and every byte
// that is no character, is written out as its number, and a backslash as
// two, so two lines that differ never print alike.
func whole(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, "\\x%02x", s[i])
		case r == '\\':
			b.WriteString(`\\`)
		case !cli.Unseen(r):
			b.WriteRune(r)
		default:
			fmt.Fprintf(&b, "\\u{%04x}", r)
		}
		i += size
	}
	return b.String()
}
