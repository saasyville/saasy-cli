package cli

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Unseen reports whether r draws nothing a reader sees, or moves what is
// drawn: what unicode.IsPrint refuses (a control character, C1's among them,
// a line end, a zero-width or direction character), and what it takes and a
// terminal shows as nothing, the variation selectors and Unicode's other
// default-ignorable characters (the combining grapheme joiner, the Hangul
// fillers, Khmer's two inherent vowels), and the blank Braille pattern,
// U+2800. It is the one test of what draws nothing: the writers here and the
// JSON output (Output.Emit) write such a character out, the checks of a
// title, a public line (the ASCII space alone taken), a command, a contract's
// path, and a shell word refuse it, the
// writers of a lease's field, a gate's message, and a ticket's line replace
// it, and the leak scan skips it inside what it matches, a space excepted.
func Unseen(r rune) bool {
	return !unicode.IsPrint(r) || r == 0x2800 || unicode.In(r, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point)
}

// WrittenOut is s safe to print on one line, with nothing cut: every
// character that draws nothing or moves what is drawn (Unseen) is written
// out as its number, \u{001b}, and every byte that is no character as \xff.
// Everything else is left as it is, a backslash included, so text that is
// written out already, by this or by Go's %q, is not written out again: a
// message that quotes a file's text is written out once, where its problems
// are collected, whatever its parts did before.
func WrittenOut(s string) string {
	return writtenOut(s, false)
}

// CodeSpan is s as Markdown code on one line, for a text that is not
// saasy's inside a line that is: written out (WrittenOut), its backticks
// too, so that nothing in it ends the span or the line, whatever it holds.
func CodeSpan(s string) string {
	return "`" + strings.ReplaceAll(WrittenOut(s), "`", `\u{0060}`) + "`"
}

// WrittenOutLines is WrittenOut keeping line feeds and tabs, for a text of
// several lines shown whole (`saasy templates show`).
func WrittenOutLines(s string) string {
	return writtenOut(s, true)
}

func writtenOut(s string, lines bool) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, "\\x%02x", s[i])
		case !Unseen(r), lines && (r == '\n' || r == '\t'):
			b.WriteString(s[i : i+size])
		default:
			fmt.Fprintf(&b, "\\u{%04x}", r)
		}
		i += size
	}
	return b.String()
}
