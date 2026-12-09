package hook

import (
	"errors"
	"strings"
)

// command is one simple command of a shell line: its words with the quoting
// taken off, and the text of each here-document it is given.
type command struct {
	words []string
	// redirect says, for each word, whether it is a redirection the line
	// wrote as one (`>out`, `2>&1`, a bare `>` whose file is the next word)
	// and not a word of the command.
	redirect []bool
	// expands says, for each word, whether the shell makes it into another
	// before the command runs: it holds a parameter, a command substitution,
	// a backquote, or an ANSI-C quote, bare or inside double quotes, or a
	// pattern outside quotes (`*`, `?`, `[...]`, `{...}`).
	expands []bool
	here    []string
	// nested is true for a command inside a command substitution, which is
	// judged like any other and is not a link of the line's own chain.
	nested bool
	// casePattern is true for the words before a case pattern's closing
	// bracket, which name no program.
	casePattern bool
	// arith is true for the words of an arithmetic expansion, $((...)),
	// numbers, names, and signs, which name no program; a substitution inside
	// it is a command of its own.
	arith bool
}

// The bounds of what the guard reads: a command line longer than this, or
// substitutions nested deeper, is refused as unreadable. A real command is
// far inside both.
const (
	maxCommandBytes = 1 << 20
	maxNesting      = 16
)

// readShell splits a command line into its simple commands the way a shell
// would, as far as the guard needs: a separator counts only outside quotes
// (so a commit message may span lines), a here-document's lines are text and
// not commands, and a command inside $(...) or backticks is a command too. It
// is not a shell: it expands nothing and runs nothing, and what it cannot
// follow (a quote or a substitution that never closes) is an error, which the
// guard turns into a refusal the Builder can act on.
//
// Where a shell's reading and a simpler one differ, the reader takes the one
// that finds more commands: the guard is there to name a command it knows is
// wrong, and a command it wrongly finds costs a Builder one rewording, while
// one it misses costs the reason.
func readShell(src string) ([]*command, error) {
	if len(src) > maxCommandBytes {
		return nil, errors.New("it is longer than the guard reads")
	}
	r := &shellReader{src: src}
	if err := r.list(0, false, false); err != nil {
		return nil, err
	}
	return r.cmds, nil
}

type shellReader struct {
	src  string
	pos  int
	cmds []*command
	// arithEnd is where the arithmetic the reader is inside of ends, or 0. In
	// `((1<<2))` the `<<` is a shift, not the start of a here-document.
	arithEnd int
	// opEnd is the place right after the last `<` or `>` the line wrote as a
	// redirection's sign, or 0. An `&` at that very place is the middle of a
	// redirection (`2>&1`); after an escaped or quoted sign it is a
	// separator like any other.
	opEnd int
	// closes holds, for each bracket that opens in the text, where the one
	// that closes it is, or -1; made once, when arithmetic first asks.
	closes []int
}

// hereDoc is a here-document whose body has not been read yet: it starts on
// the line after the one that names it.
type hereDoc struct {
	delim string
	// strip is true for <<-, which lets the body and the closing line be
	// indented with tabs.
	strip bool
	// quoted is true when any part of the closing word was quoted. The body
	// is then text and nothing else; otherwise a shell runs the
	// substitutions in it.
	quoted bool
	cmd    *command
}

// list reads commands up to the end of the text, or, inside a substitution,
// up to the bracket that closes it; arith is true inside $((...)).
func (r *shellReader) list(depth int, inside, arith bool) error {
	if depth > maxNesting {
		return errors.New("its substitutions are nested too deep")
	}
	var (
		cur     *command
		word    strings.Builder
		inWord  bool
		redir   bool
		parens  int
		cases   int
		pending []hereDoc
		// first is true while every word of the command so far is one of the
		// shell's own that may stand before a command, so that the next word
		// is in the command's place.
		first bool
		// expand is the word's command.expands so far; bracket and brace are
		// true once an unquoted [ or { has opened in it, which a ] or } then
		// makes a pattern.
		expand, bracket, brace bool
	)
	current := func() *command {
		if cur == nil {
			cur, first = &command{nested: depth > 0, arith: arith}, true
		}
		return cur
	}
	endWord := func() {
		if !inWord {
			return
		}
		c := current()
		w := word.String()
		c.words, c.redirect, c.expands = append(c.words, w), append(c.redirect, redir), append(c.expands, expand)
		word.Reset()
		inWord, redir, expand, bracket, brace = false, false, false, false, false
		// `case` opens patterns that each end in a bracket, which must not be
		// taken for the end of a substitution; `esac` closes them.
		if first {
			switch {
			case w == "case":
				cases++
			case w == "esac" && cases > 0:
				cases--
			}
		}
		first = first && leading[w]
	}
	endCommand := func() {
		endWord()
		if cur != nil {
			r.cmds = append(r.cmds, cur)
			cur = nil
		}
	}
	for r.pos < len(r.src) {
		c := r.src[r.pos]
		switch c {
		case ' ', '\t', '\r':
			endWord()
			r.pos++
		case '\n':
			endCommand()
			r.pos++
			for _, h := range pending {
				body, closed := r.hereBody(h)
				if !closed {
					// A shell takes such a document to the end of the text. The
					// guard does not: a `<<` it misread as one (a shift, in a
					// form of arithmetic it does not know) would swallow every
					// line after it.
					return errors.New("a here-document in it is never closed by a line that is its closing word")
				}
				h.cmd.here = append(h.cmd.here, body)
				if !h.quoted {
					if err := r.expansions(body, depth); err != nil {
						return err
					}
				}
			}
			pending = nil
		case '#':
			// A comment starts a word. A carriage return ends a word here, so
			// that `push\r` is still read as `push`, but to a shell it is part
			// of the word, and a `#` after it starts no comment.
			if inWord || (r.pos > 0 && r.src[r.pos-1] == '\r') {
				word.WriteByte(c)
				inWord = true
				r.pos++
				break
			}
			for r.pos < len(r.src) && r.src[r.pos] != '\n' {
				r.pos++
			}
		case '\\':
			r.pos++
			if r.pos >= len(r.src) {
				break
			}
			// A backslash before a line break joins the two lines.
			if r.src[r.pos] != '\n' {
				word.WriteByte(r.src[r.pos])
				inWord = true
			}
			r.pos++
		case '\'':
			end := strings.IndexByte(r.src[r.pos+1:], '\'')
			if end < 0 {
				return errors.New("a single quote in it is never closed")
			}
			word.WriteString(r.src[r.pos+1 : r.pos+1+end])
			inWord = true
			r.pos += end + 2
		case '"':
			expanded, err := r.double(&word, depth)
			if err != nil {
				return err
			}
			inWord, expand = true, expand || expanded
		case '`':
			if err := r.backticks(&word, depth, false); err != nil {
				return err
			}
			inWord, expand = true, true
		case '$':
			inWord = true
			expand = expand || dollarExpands(r.src[r.pos+1:])
			switch {
			case strings.HasPrefix(r.src[r.pos:], "$$"):
				// The shell's own process ID, one unit: the second sign opens
				// no quote.
				word.WriteString("$$")
				r.pos += 2
			case strings.HasPrefix(r.src[r.pos:], "$("):
				if err := r.substitution(&word, depth); err != nil {
					return err
				}
			case strings.HasPrefix(r.src[r.pos:], "${"):
				if err := r.parameter(&word, depth, false); err != nil {
					return err
				}
			case strings.HasPrefix(r.src[r.pos:], "$'"):
				if err := r.ansi(&word); err != nil {
					return err
				}
			default:
				word.WriteByte(c)
				r.pos++
			}
		case ';', '|', '(':
			endCommand()
			if c == '(' {
				r.arithmetic(r.pos)
				parens++
			}
			r.pos++
		case ')':
			endWord()
			if cur != nil && parens == 0 && cases > 0 {
				// The end of a case pattern, whose words are no command.
				cur.casePattern = true
			}
			endCommand()
			r.pos++
			switch {
			case parens > 0:
				parens--
			case cases > 0:
			case inside:
				return nil
			}
		case '&':
			switch {
			case r.pos > 0 && r.pos == r.opEnd:
				// The middle of a redirection, 2>&1: right after a sign the
				// line wrote as one, not after an escaped or a quoted one.
				word.WriteByte(c)
				inWord = true
			case strings.HasPrefix(r.src[r.pos:], "&>"):
				// The start of one, &>file: a word of its own, so that
				// `push&>out` is still read as `push`.
				endWord()
				word.WriteByte(c)
				inWord, redir = true, true
			default:
				endCommand()
			}
			r.pos++
		case '<', '>':
			if c == '<' && r.pos >= r.arithEnd && strings.HasPrefix(r.src[r.pos:], "<<") && !strings.HasPrefix(r.src[r.pos:], "<<<") {
				endWord()
				h, err := r.hereStart(current())
				if err != nil {
					return err
				}
				pending = append(pending, h)
				break
			}
			// A redirection is a word of its own, so that `push>out` is still
			// read as `push`.
			if inWord && !redir && !isRedirectStart(word.String()) {
				endWord()
			}
			word.WriteByte(c)
			inWord, redir = true, true
			r.pos++
			r.opEnd = r.pos
		default:
			switch c {
			case '*', '?':
				expand = true
			case '[':
				bracket = true
			case '{':
				brace = true
			case ']':
				expand = expand || bracket
			case '}':
				expand = expand || brace
			}
			word.WriteByte(c)
			inWord = true
			r.pos++
		}
	}
	endCommand()
	if inside {
		return errors.New("a $( in it is never closed")
	}
	return nil
}

// dollarExpands reports whether a $ that rest follows starts an expansion: a
// parameter's name, digit, or sign, a ${, a $(, an ANSI-C or a locale quote.
// One before a space, a separator, or the end of the text is a plain $.
func dollarExpands(rest string) bool {
	return rest != "" && strings.IndexByte(" \t\r\n;|&<>)", rest[0]) < 0
}

// arithmetic notes where the arithmetic that opens at src[open], a double
// bracket, ends: the bracket opened second must close right before the one
// opened first (`((a) (b))` is two groups, not arithmetic). Inside it `<<`
// is a shift. Everything else in it is still read as commands: a shell that
// is not bash runs `((git push))` as a group inside a group.
//
// Which bracket closes which is worked out once for the whole text, so a
// line of nothing but brackets costs one pass and not one for each. It
// returns where the arithmetic ends, or 0 for none.
func (r *shellReader) arithmetic(open int) int {
	if !strings.HasPrefix(r.src[open:], "((") {
		return 0
	}
	if r.closes == nil {
		r.closes = make([]int, len(r.src))
		var opened []int
		for i := 0; i < len(r.src); i++ {
			r.closes[i] = -1
			switch r.src[i] {
			case '(':
				opened = append(opened, i)
			case ')':
				if n := len(opened); n > 0 {
					r.closes[opened[n-1]] = i
					opened = opened[:n-1]
				}
			}
		}
	}
	outer, inner := r.closes[open], r.closes[open+1]
	if outer <= 0 || inner != outer-1 {
		return 0
	}
	r.arithEnd = max(r.arithEnd, outer)
	return outer
}

// parameter reads ${...} into the word as one unit: a bracket inside it is
// part of it and closes nothing around it. A substitution inside it is still
// read as one, since a shell runs it (`${x:-$(cmd)}`).
func (r *shellReader) parameter(word *strings.Builder, depth int, inDouble bool) error {
	if depth > maxNesting {
		return errors.New("its substitutions are nested too deep")
	}
	start := r.pos
	r.pos += 2
	var discard strings.Builder
	for r.pos < len(r.src) {
		c := r.src[r.pos]
		switch {
		case c == '}':
			r.pos++
			word.WriteString(r.src[start:r.pos])
			return nil
		case c == '\\':
			r.pos = min(r.pos+2, len(r.src))
		case c == '\'' && !inDouble:
			end := strings.IndexByte(r.src[r.pos+1:], '\'')
			if end < 0 {
				return errors.New("a single quote in it is never closed")
			}
			r.pos += end + 2
		case c == '"':
			if _, err := r.double(&discard, depth+1); err != nil {
				return err
			}
		case strings.HasPrefix(r.src[r.pos:], "$("):
			if err := r.substitution(&discard, depth); err != nil {
				return err
			}
		case strings.HasPrefix(r.src[r.pos:], "${"):
			if err := r.parameter(&discard, depth+1, inDouble); err != nil {
				return err
			}
		case c == '`':
			if err := r.backticks(&discard, depth, inDouble); err != nil {
				return err
			}
		default:
			r.pos++
		}
	}
	return errors.New("a ${ in it is never closed")
}

// double reads a double-quoted string into the word, and reports whether the
// shell expands anything in it. A substitution inside it is read as one: its
// commands are commands, and its quotes are its own.
func (r *shellReader) double(word *strings.Builder, depth int) (expanded bool, err error) {
	r.pos++
	for r.pos < len(r.src) {
		c := r.src[r.pos]
		expanded = expanded || c == '`' || c == '$' && dollarExpands(r.src[r.pos+1:]) && r.src[r.pos+1] != '"'
		switch {
		case c == '"':
			r.pos++
			return expanded, nil
		case c == '\\' && r.pos+1 < len(r.src):
			next := r.src[r.pos+1]
			switch next {
			case '\n':
			case '"', '\\', '$', '`':
				word.WriteByte(next)
			default:
				word.WriteByte(c)
				word.WriteByte(next)
			}
			r.pos += 2
		case strings.HasPrefix(r.src[r.pos:], "$("):
			if err := r.substitution(word, depth); err != nil {
				return false, err
			}
		case strings.HasPrefix(r.src[r.pos:], "${"):
			if err := r.parameter(word, depth+1, true); err != nil {
				return false, err
			}
		case c == '`':
			if err := r.backticks(word, depth, true); err != nil {
				return false, err
			}
		default:
			word.WriteByte(c)
			r.pos++
		}
	}
	return false, errors.New("a double quote in it is never closed")
}

// substitution reads $(...) at the reader's place: the commands inside join
// the list, and the text as written joins the word. $((...)) is arithmetic:
// its own words name no program, and a $( or a backquote inside it is still
// read as commands. One holding a quote or a backslash, which the brackets
// were matched without, is read as commands, as a $( is.
func (r *shellReader) substitution(word *strings.Builder, depth int) error {
	start := r.pos
	end := r.arithmetic(start + 1)
	arith := end > 0 && !strings.ContainsAny(r.src[start:end], `'"\`)
	r.pos += 2
	if err := r.list(depth+1, true, arith); err != nil {
		return err
	}
	word.WriteString(r.src[start:r.pos])
	return nil
}

// backticks reads the older form of a substitution. Its text ends at the
// next backtick no backslash stands before. A backslash before a backtick, a
// backslash, or a dollar sign is taken off, and inside double quotes one
// before a double quote too, as a shell does before it reads the text as
// commands.
func (r *shellReader) backticks(word *strings.Builder, depth int, inDouble bool) error {
	start := r.pos
	var inner strings.Builder
	for i := r.pos + 1; i < len(r.src); i++ {
		switch c := r.src[i]; {
		case c == '\\' && i+1 < len(r.src):
			next := r.src[i+1]
			if next != '`' && next != '\\' && next != '$' && !(inDouble && next == '"') {
				inner.WriteByte(c)
			}
			inner.WriteByte(next)
			i++
		case c == '`':
			sub := &shellReader{src: inner.String()}
			if err := sub.list(depth+1, false, false); err != nil {
				return err
			}
			r.cmds = append(r.cmds, sub.cmds...)
			r.pos = i + 1
			word.WriteString(r.src[start:r.pos])
			return nil
		default:
			inner.WriteByte(c)
		}
	}
	return errors.New("a backtick in it is never closed")
}

// expansions finds the commands a shell would run while it expands a text
// that is not itself commands: the body of a here-document whose closing
// word was not quoted. Only substitutions run there; a backslash keeps the
// sign after it from opening one.
func (r *shellReader) expansions(text string, depth int) error {
	sub := &shellReader{src: text}
	var discard strings.Builder
	for sub.pos < len(text) {
		switch c := text[sub.pos]; {
		case c == '\\':
			sub.pos += 2
		case strings.HasPrefix(text[sub.pos:], "$("):
			if err := sub.substitution(&discard, depth); err != nil {
				return err
			}
		case c == '`':
			if err := sub.backticks(&discard, depth, false); err != nil {
				return err
			}
		default:
			sub.pos++
		}
	}
	r.cmds = append(r.cmds, sub.cmds...)
	return nil
}

// ansi reads $'...', where a backslash keeps the quote after it from closing
// the string. The escapes are left as written.
func (r *shellReader) ansi(word *strings.Builder) error {
	for i := r.pos + 2; i < len(r.src); i++ {
		switch r.src[i] {
		case '\\':
			if i+1 < len(r.src) {
				word.WriteByte(r.src[i])
				i++
				word.WriteByte(r.src[i])
			}
		case '\'':
			r.pos = i + 1
			return nil
		default:
			word.WriteByte(r.src[i])
		}
	}
	return errors.New("a $' quote in it is never closed")
}

// hereStart reads `<<` or `<<-` and the word that will close the document.
func (r *shellReader) hereStart(cmd *command) (hereDoc, error) {
	h := hereDoc{cmd: cmd}
	r.pos += 2
	if r.pos < len(r.src) && r.src[r.pos] == '-' {
		h.strip = true
		r.pos++
	}
	for r.pos < len(r.src) && (r.src[r.pos] == ' ' || r.src[r.pos] == '\t') {
		r.pos++
	}
	var delim strings.Builder
	for r.pos < len(r.src) {
		c := r.src[r.pos]
		if strings.IndexByte(" \t\r\n;|&()<>", c) >= 0 {
			break
		}
		switch c {
		case '\'', '"':
			end := strings.IndexByte(r.src[r.pos+1:], c)
			if end < 0 {
				return h, errors.New("the quote around a here-document's closing word is never closed")
			}
			delim.WriteString(r.src[r.pos+1 : r.pos+1+end])
			h.quoted = true
			r.pos += end + 2
		case '\\':
			if r.pos+1 < len(r.src) {
				delim.WriteByte(r.src[r.pos+1])
			}
			h.quoted = true
			r.pos = min(r.pos+2, len(r.src))
		default:
			delim.WriteByte(c)
			r.pos++
		}
	}
	if h.delim = delim.String(); h.delim == "" {
		return h, errors.New("a here-document in it names no closing word")
	}
	return h, nil
}

// hereBody reads a here-document's lines, up to the line that is its closing
// word, and leaves the reader after that line. closed is false for a
// document the text ends in the middle of.
func (r *shellReader) hereBody(h hereDoc) (body string, closed bool) {
	var text strings.Builder
	for r.pos < len(r.src) {
		line := r.src[r.pos:]
		if end := strings.IndexByte(line, '\n'); end >= 0 {
			line = line[:end]
			r.pos += end + 1
		} else {
			r.pos = len(r.src)
		}
		one := strings.TrimSuffix(line, "\r")
		if h.strip {
			one = strings.TrimLeft(one, "\t")
		}
		if one == h.delim {
			return text.String(), true
		}
		text.WriteString(one)
		text.WriteByte('\n')
	}
	return text.String(), false
}

// isRedirectStart reports whether what a word holds so far can stand before
// `<` or `>` in one redirection: nothing but a file descriptor's digits, or
// the `&` of `&>`.
func isRedirectStart(s string) bool {
	if s == "&" {
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}
