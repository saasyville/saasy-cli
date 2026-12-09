// Package scan finds in a text what public text may not hold, each at word
// edges: a ticket ID of the project's prefix; the words a project's charter
// lists as private, whole and in any letter case; the studio's exact list
// (List), each of its decisions' IDs whole in any letter case, and each of
// its living specs' codes in a statement's two forms alone, CODE-n and
// CODE-candidate-n; and, where the charter's old_id_forms is set, the old
// numbered forms, a decision number, a spec or statement number with its
// parts, and a test name opening with either. Inside a word or an ID being
// matched, every character that draws nothing but a space (cli.Unseen) is
// skipped, so that one written inside it hides nothing; where a match starts
// and ends is judged on the line as written, and every match ends at a word's
// edge but a test name longer than maxTestName, which is cut there, between
// two letters as it may be. The gate runs it on a branch's added lines,
// `saasy scan` on a repository's, and `saasy publish` on what it would
// publish; an exception is an entry of the repository's allow-list
// (allow.go). It imports nothing of saasy's but cli, which imports no feature,
// for its one test of a character that draws nothing, so every reader of a
// repository can take it: the list reaches it as data.
package scan

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// The kinds of what the scan finds.
const (
	Decision    = "decision number"
	Spec        = "spec number"
	TestName    = "test name"
	Ticket      = "ticket ID"
	Word        = "private word"
	DecisionID  = "decision ID"
	StatementID = "statement ID"
)

// ExamplePrefix is the ticket prefix of the reserved examples, which tests
// and documents use for a ticket ID: no project may take it, so an ID of it
// is never a project's.
const ExamplePrefix = "ex"

// Finding is one thing a line holds that public text may not: its kind, and
// its text as the line writes it.
type Finding struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// Hit is a finding at its place: the file, by its path from the repository's
// top folder, and the line's number there, counted from 1.
type Hit struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Finding
}

// Forms is what a scanner looks for: a ticket ID of the project's prefix,
// the charter's private words, the studio's exact list, and the old numbered
// forms where OldIDForms, the charter's old_id_forms, is set.
type Forms struct {
	Prefix     string
	Words      []string
	OldIDForms bool
	List       List
}

// Scanner finds what its Forms name.
type Scanner struct {
	prefix string
	// words are the private words as the matchers read a line, each
	// character skipped inside a match taken out (seenIn).
	words []string
	old   bool
	// decisions are the list's decision IDs in lower case, longest the length
	// of the longest, codes its codes as listed, and longestCode the length of
	// the longest code.
	decisions   map[string]bool
	longest     int
	codes       map[string]bool
	longestCode int
}

// New is a scanner of the forms given. The words are held to CheckWords. A
// prefix of "" or the examples' looks for no ticket ID.
func New(f Forms) (*Scanner, error) {
	if err := CheckWords(f.Words); err != nil {
		return nil, err
	}
	s := &Scanner{prefix: f.Prefix, old: f.OldIDForms, decisions: map[string]bool{}, codes: map[string]bool{}}
	for _, w := range f.Words {
		s.words = append(s.words, seenIn(w).text)
	}
	if s.prefix == ExamplePrefix {
		s.prefix = ""
	}
	for _, id := range f.List.Decisions {
		s.decisions[strings.ToLower(id)] = true
		s.longest = max(s.longest, len(id))
	}
	for _, code := range f.List.Codes {
		s.codes[code] = true
		s.longestCode = max(s.longestCode, len(code))
	}
	return s, nil
}

// List is a studio's exact list of what public text may not name, which no
// pattern can tell from prose: its decisions' IDs and its living specs'
// codes, the retired ones among them, each as the studio writes it.
type List struct {
	Decisions []string
	Codes     []string
}

// Len is how many entries the list holds.
func (l List) Len() int { return len(l.Decisions) + len(l.Codes) }

// Fingerprint is the SHA-256, in lower-case hex, of every entry of the list,
// decision IDs and codes together, sorted bytewise, each followed by a line
// feed.
func (l List) Fingerprint() string {
	entries := append(slices.Clone(l.Decisions), l.Codes...)
	slices.Sort(entries)
	sum := sha256.New()
	for _, e := range entries {
		sum.Write([]byte(e + "\n"))
	}
	return fmt.Sprintf("%x", sum.Sum(nil))
}

// IsDecisionID reports whether s is in a decision ID's form: a real date as
// the studio writes one (2026-01-02), a hyphen, and a short name of
// lowercase letters and digits in words joined by single hyphens.
func IsDecisionID(s string) bool {
	date := len(time.DateOnly)
	if len(s) < date+2 || s[date] != '-' {
		return false
	}
	if _, err := time.Parse(time.DateOnly, s[:date]); err != nil {
		return false
	}
	for _, word := range strings.Split(s[date+1:], "-") {
		if word == "" || strings.IndexFunc(word, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') }) >= 0 {
			return false
		}
	}
	return true
}

// candidate is what follows a code in a candidate's ID.
const candidate = "-candidate-"

// IsStatementID reports whether s is in a statement ID's form: a code,
// capital letters, then a hyphen and a whole number written with no leading
// zero (CODE-3), or then -candidate- and such a number (CODE-candidate-3).
func IsStatementID(s string) bool {
	code := capitals(s)
	n, ok := statementAfter(s, code)
	return code > 0 && ok && n == len(s)
}

// statementAfter is where a statement ID's form ends whose code is s's first
// code bytes, ok false where none follows them.
func statementAfter(s string, code int) (int, bool) {
	rest, ok := strings.CutPrefix(s[code:], "-")
	if !ok {
		return 0, false
	}
	if after, ok := strings.CutPrefix(rest, candidate[1:]); ok {
		rest = after
	}
	if rest == "" || rest[0] == '0' || digits(rest) == 0 {
		return 0, false
	}
	return len(s) - len(rest) + digits(rest), true
}

// capitals counts the capital letters s opens with.
func capitals(s string) int {
	n := 0
	for n < len(s) && s[n] >= 'A' && s[n] <= 'Z' {
		n++
	}
	return n
}

// lineBreaks are what ends a line to a reader of text: the ASCII ones, NEL,
// and Unicode's line and paragraph separators, written as their bytes.
const lineBreaks = "\n\r\v\f\xc2\x85\xe2\x80\xa8\xe2\x80\xa9"

// CheckWords holds a list of private words to what the scan can find: each one
// or more characters on one line, since the scan reads a line at a time, one
// of them at least not skipped inside a match (skipped), a space or a
// character that draws something, since it skips every other there, and none
// twice in any letter case once the characters skipped are taken out, since
// each is found so.
func CheckWords(words []string) error {
	for i, w := range words {
		if w == "" {
			return fmt.Errorf("private_words holds an empty word; each is one or more characters")
		}
		if strings.ContainsAny(w, lineBreaks) {
			return fmt.Errorf("private word %q holds a line break; the scan reads a line at a time, so a word is on one line", w)
		}
		if seenIn(w).text == "" {
			return fmt.Errorf("private word %q holds no character that draws something; the scan skips every character that draws nothing but a space inside what it matches, so a word holds a space or a character that draws something", w)
		}
		for _, earlier := range words[:i] {
			if strings.EqualFold(seenIn(earlier).text, seenIn(w).text) {
				return fmt.Errorf("private_words holds %q and %q, one word twice: each is found in any letter case, every character that draws nothing but a space skipped inside it", earlier, w)
			}
		}
	}
	return nil
}

// Line finds what one line holds, in the order it holds them.
func (s *Scanner) Line(text string) []Finding { return s.find(text, true) }

// find is Line, with the ID forms looked for where ids is set and the private
// words alone where it is not. It reads the line as seenIn gives it, each
// finding's text the line's as written, what was skipped inside it included.
func (s *Scanner) find(line string, ids bool) []Finding {
	v := seenIn(line)
	var out []Finding
	for i := 0; i < len(v.text); i++ {
		if !utf8.RuneStart(v.text[i]) || !v.startsAt(i) {
			continue
		}
		if f, ok := s.idAt(v, i); ids && ok {
			out = append(out, f)
		}
		for _, w := range s.words {
			if n, ok := foldedAt(v.text[i:], w); ok && v.endsAt(i+n) {
				out = append(out, Finding{Kind: Word, Text: v.span(i, i+n)})
			}
		}
	}
	return out
}

// skipped reports whether r is skipped inside a match: a character that draws
// nothing (cli.Unseen), a space excepted, since a space parts two words.
func skipped(r rune) bool { return cli.Unseen(r) && !unicode.IsSpace(r) }

// seen is a line as the matchers read it: text is the line with every
// character skipped taken out, so that a word or an ID with one inside reads
// whole, and moved says where text's offsets part from the line's, nil where
// nothing was taken out. Where a match starts and ends is judged on the line
// as written (startsAt, endsAt), so a character taken out between a letter
// and a word never joins them into one longer word.
type seen struct {
	line, text string
	moved      []shift
}

// shift is where characters were taken out: from text's offset at on, the
// line's offset is text's plus by, until the next shift.
type shift struct{ at, by int }

// seenIn is line as the matchers read it.
func seenIn(line string) seen {
	v := seen{line: line, text: line}
	var b strings.Builder
	kept := 0
	for i := 0; i < len(line); {
		r, size := utf8.DecodeRuneInString(line[i:])
		if !skipped(r) {
			i += size
			continue
		}
		b.WriteString(line[kept:i])
		for i += size; i < len(line); i += size {
			if r, size = utf8.DecodeRuneInString(line[i:]); !skipped(r) {
				break
			}
		}
		v.moved = append(v.moved, shift{at: b.Len(), by: i - b.Len()})
		kept = i
	}
	if v.moved != nil {
		b.WriteString(line[kept:])
		v.text = b.String()
	}
	return v
}

// from is the line's offset of text's offset k.
func (v seen) from(k int) int {
	n := sort.Search(len(v.moved), func(j int) bool { return v.moved[j].at > k })
	if n == 0 {
		return k
	}
	return k + v.moved[n-1].by
}

// to is the line's offset just after text's byte k-1, for k above 0: where a
// match of text that ends at k ends as written, before anything skipped.
func (v seen) to(k int) int { return v.from(k-1) + 1 }

// startsAt and endsAt report whether a match of text that starts, or ends, at
// k is at a word's edge in the line as written.
func (v seen) startsAt(k int) bool { return edge(v.line, v.from(k)) }
func (v seen) endsAt(k int) bool   { return edge(v.line, v.to(k)) }

// span is the line as written from where text's i starts to where text's j
// ends, what was skipped between them included.
func (v seen) span(i, j int) string { return v.line[v.from(i):v.to(j)] }

// File finds what every line of a file holds, each at its line.
func (s *Scanner) File(path string, content []byte) []Hit {
	var out []Hit
	for n, line := range strings.Split(string(content), "\n") {
		for _, f := range s.Line(line) {
			out = append(out, Hit{File: path, Line: n + 1, Finding: f})
		}
	}
	return out
}

// Published finds what a file a publication would publish holds, read as
// bytes whatever they are, a binary file's included: each line as File reads
// it; every form again in each line whose escapes of a character skipped
// inside a match unseenDecoded writes out, where that changes it, so that a
// word or an ID with such an escape inside is found as one with the character
// itself is; and the private words again in each line whose escapes Decoded
// writes out, where that changes it, so that a word written with an encoded
// or escaped character in it is found whole. A text a later form of a line
// finds that an earlier one found is said once.
func (s *Scanner) Published(path string, content []byte) []Hit {
	var out []Hit
	for n, line := range strings.Split(string(content), "\n") {
		said := map[string]bool{}
		for _, f := range s.Line(line) {
			said[f.Text] = true
			out = append(out, Hit{File: path, Line: n + 1, Finding: f})
		}
		again := func(text string, ids bool) {
			if text == line {
				return
			}
			for _, f := range s.find(text, ids) {
				if !said[f.Text] {
					said[f.Text] = true
					out = append(out, Hit{File: path, Line: n + 1, Finding: f})
				}
			}
		}
		again(unseenDecoded(line), true)
		again(Decoded(line), false)
	}
	return out
}

// Decoded is text with each percent-encoded byte (% and two hex digits) and
// each backslash escape (\x and two hex digits, \u and four, \U and eight,
// \n, \t, \r) written as what it stands for: a URL or a string literal
// writes a character of a word so, which the word as the charter lists it
// would not match.
func Decoded(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); {
		if d, n := escapeAt(text[i:]); n > 0 {
			b.WriteString(d)
			i += n
			continue
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

// unseenDecoded is text with an escape, or a run of byte escapes, written as
// what it stands for only where that is one character skipped inside a match
// (skipped), every other escape left as written: an ID is matched as written,
// and such a character is skipped inside it whether it is written or escaped.
func unseenDecoded(text string) string {
	if !strings.ContainsAny(text, `%\`) {
		return text
	}
	var b strings.Builder
	var char []byte
	for i := 0; i < len(text); {
		// The escapes from i up to the bytes of one character: a \u or \U
		// alone, or one byte escape and the next ones UTF-8 needs.
		char = char[:0]
		j := i
		for j < len(text) && !utf8.FullRune(char) {
			d, n := escapeAt(text[j:])
			if n == 0 {
				break
			}
			char = append(char, d...)
			j += n
		}
		if r, size := utf8.DecodeRune(char); size > 0 && size == len(char) && r != utf8.RuneError && skipped(r) {
			b.Write(char)
			i = j
			continue
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

// escapeAt is the escape s opens with, as Decoded reads one: what it stands
// for, and how many bytes of s it takes, 0 where s opens with none.
func escapeAt(s string) (string, int) {
	switch {
	case len(s) >= 3 && s[0] == '%' && isHex(s[1]) && isHex(s[2]):
		return string([]byte{unhex(s[1])<<4 | unhex(s[2])}), 3
	case len(s) < 2 || s[0] != '\\':
		return "", 0
	case s[1] == 'n' || s[1] == 't' || s[1] == 'r':
		return map[byte]string{'n': "\n", 't': "\t", 'r': "\r"}[s[1]], 2
	}
	width := map[byte]int{'x': 2, 'u': 4, 'U': 8}[s[1]]
	if width == 0 || len(s) < 2+width {
		return "", 0
	}
	var r rune
	for _, h := range []byte(s[2 : 2+width]) {
		if !isHex(h) {
			return "", 0
		}
		r = r<<4 | rune(unhex(h))
	}
	switch {
	case r < 0:
		// Eight hex digits past what a rune holds.
		return "", 0
	case width == 2:
		return string([]byte{byte(r)}), 4
	}
	return string(r), 2 + width
}

func unhex(b byte) byte {
	switch {
	case b >= 'a':
		return b - 'a' + 10
	case b >= 'A':
		return b - 'A' + 10
	}
	return b - '0'
}

// idAt is the ID form that starts at i of the line v reads, an edge, and ends
// at one, but a test name longer than maxTestName, cut there, between two
// letters as it may be: an old numbered form or a ticket ID, else one of the
// list's.
func (s *Scanner) idAt(v seen, i int) (Finding, bool) {
	rest := v.text[i:]
	switch {
	case s.old && strings.HasPrefix(rest, "D-") && digits(rest[2:]) >= 3 && v.endsAt(i+5):
		return Finding{Kind: Decision, Text: v.span(i, i+5)}, true
	case s.old && strings.HasPrefix(rest, "S-") && digits(rest[2:]) >= 3:
		// The longest run of parts that ends at an edge: the number and its
		// part before a full stop, the number alone before a part of letters.
		ends := []int{5}
		for j := 5; j < len(rest) && rest[j] == '.' && digits(rest[j+1:]) > 0; {
			j += 1 + digits(rest[j+1:])
			ends = append(ends, j)
		}
		for k := len(ends) - 1; k >= 0; k-- {
			if v.endsAt(i + ends[k]) {
				return Finding{Kind: Spec, Text: v.span(i, i+ends[k])}, true
			}
		}
	case s.old && strings.HasPrefix(rest, "Test") && len(rest) > 8 && (rest[4] == 'S' || rest[4] == 'D') && digits(rest[5:]) >= 3 && rest[8] == '_':
		// The whole name, so that an exception names one test, read no further
		// than maxTestName: its own extent runs through its underscores, which
		// are an edge to every other form.
		end := 9 + runIn(rest[9:], maxTestName-9, func(r rune) bool { return r == '_' || isWord(r) })
		return Finding{Kind: TestName, Text: v.span(i, i+end)}, true
	case s.prefix != "" && strings.HasPrefix(rest, s.prefix+"-"):
		n := len(s.prefix) + 1
		if hex(rest[n:]) >= 7 && v.endsAt(i+n+7) {
			return Finding{Kind: Ticket, Text: v.span(i, i+n+7)}, true
		}
	}
	if f, ok := s.decisionAt(v, i); ok {
		return f, true
	}
	return s.statementAt(v, i)
}

// decisionAt is the list's decision ID that starts at i of the line v reads,
// an edge, found by lookups whose count does not grow with the list: where a
// date's shape opens there, the run of letters, digits, and hyphens from i,
// read no further than the list's longest ID and ended at a double hyphen,
// which no ID holds, is looked up lowered, longest first, by each part of it
// that ends after a letter or a digit at an edge as written: the run less its
// trailing hyphens, and an earlier part where a character skipped parts it
// from the rest. A part with a hyphen and a letter or a digit right after it
// as written is never looked up, so that an ID is never found inside a longer
// one; a character skipped before the hyphen, or between it and the letter,
// ends the ID there, as a character that draws nothing joins no two words.
func (s *Scanner) decisionAt(v seen, i int) (Finding, bool) {
	text := v.text
	if s.longest == 0 || !dated(text[i:]) {
		return Finding{}, false
	}
	end := i
	for j := i; j < len(text) && j-i < s.longest && (isLetter(text[j]) || isDigit(text[j]) || text[j] == '-'); j++ {
		if text[j] != '-' {
			end = j + 1
		} else if strings.HasPrefix(text[j:], "--") {
			break
		}
	}
	for ; end > i; end-- {
		if text[end-1] == '-' || !v.endsAt(end) {
			continue
		}
		if after := v.line[v.to(end):]; strings.HasPrefix(after, "-") {
			if r, _ := utf8.DecodeRuneInString(after[1:]); isWord(r) {
				continue
			}
		}
		if s.decisions[strings.ToLower(text[i:end])] {
			return Finding{Kind: DecisionID, Text: v.span(i, end)}, true
		}
	}
	return Finding{}, false
}

// dated reports whether s opens with a date's shape and the hyphen after it,
// as a decision ID does: 2026-01-02-.
func dated(s string) bool {
	if len(s) <= len(time.DateOnly) || s[len(time.DateOnly)] != '-' {
		return false
	}
	for i, c := range []byte(time.DateOnly) {
		if c == '-' && s[i] != '-' || c != '-' && !isDigit(s[i]) {
			return false
		}
	}
	return true
}

// statementAt is a statement ID of one of the list's codes, in capitals as
// listed, that starts at i of the line v reads, an edge, in either of its
// forms, and ends at an edge: after its number's last digit, or after an
// earlier one where a character skipped parts it from the rest as written. A
// code in any other form, or alone, is no hit. Its capitals are read no
// further than one past the list's longest code: a longer run is no code.
func (s *Scanner) statementAt(v seen, i int) (Finding, bool) {
	text := v.text
	code := runIn(text[i:], s.longestCode+1, func(r rune) bool { return r >= 'A' && r <= 'Z' })
	if code == 0 || code > s.longestCode || !s.codes[text[i:i+code]] {
		return Finding{}, false
	}
	end, ok := statementAfter(text[i:], code)
	if !ok {
		return Finding{}, false
	}
	for end += i; isDigit(text[end-1]); end-- {
		if v.endsAt(end) {
			return Finding{Kind: StatementID, Text: v.span(i, end)}, true
		}
	}
	return Finding{}, false
}

// maxTestName bounds how far an old form's test name is read from its start:
// a longer run of underscores, letters, and digits is found by its first
// maxTestName bytes.
const maxTestName = 256

// runIn is how many bytes s opens with whose characters in holds for, read no
// further than limit bytes: a line may hold a start every few bytes of one
// run, capitals each parted as written by a character skipped, or test names
// joined by their underscores, and a matcher that read the run to its end
// from each start would read the line in a time that grows with the square of
// its length.
func runIn(s string, limit int, in func(rune) bool) int {
	n := 0
	for n < len(s) && n < limit {
		r, size := utf8.DecodeRuneInString(s[n:])
		if !in(r) || n+size > limit {
			break
		}
		n += size
	}
	tally(n)
	return n
}

// tally is told how many bytes each read of runIn took: nothing here, and a
// variable, so that a test counts what the matcher reads on a long line.
var tally = func(int) {}

// Stands reports whether text stands in content at word edges, as a hit's
// text would, whatever the list holds.
func Stands(content, text string) bool {
	if text == "" {
		return false
	}
	for from := 0; ; {
		at := strings.Index(content[from:], text)
		if at < 0 {
			return false
		}
		at += from
		if edge(content, at) && edge(content, at+len(text)) {
			return true
		}
		from = at + 1
	}
}

// edge reports whether position i of text is at a word's edge: no word runs
// across it, as one would where a letter or a digit stands on each side. An
// underscore joins no word, so that an ID inside a snake-case name or between
// Markdown's emphasis is found; nor does an escape that ends at i, whose last
// letter or digit belongs to the escape and not to the word after it.
func edge(text string, i int) bool {
	if i == 0 || i >= len(text) {
		return true
	}
	before, _ := utf8.DecodeLastRuneInString(text[:i])
	after, _ := utf8.DecodeRuneInString(text[i:])
	return !isWord(before) || !isWord(after) || escaped(text[:i])
}

// isWord reports whether r is a letter or a digit of a word. A character
// skipped inside a match is none, though Unicode names it a letter, as it
// does the Hangul fillers: it joins no two words.
func isWord(r rune) bool { return (unicode.IsLetter(r) || unicode.IsDigit(r)) && !skipped(r) }

// maxEscapeDigits bounds the hex digits an escape is looked back through: Go,
// JSON, and Python write at most eight, and a bound keeps a long run of hex
// digits on one line from being walked back from each of its positions.
const maxEscapeDigits = 8

// escaped reports whether s ends with an escape: a backslash and a letter, as
// a string writes a line feed or a tab (`\n`, `\t`); `\x`, `\u`, or `\U` and
// hex digits; or a percent-encoded byte, `%` and two hex digits, as a URL's
// path writes a slash (`%2F`).
func escaped(s string) bool {
	n := len(s)
	switch {
	case n >= 2 && s[n-2] == '\\' && isLetter(s[n-1]):
		return true
	case n >= 3 && s[n-3] == '%' && isHex(s[n-2]) && isHex(s[n-1]):
		return true
	}
	for j := n - 1; j >= max(n-maxEscapeDigits, 2) && isHex(s[j]); j-- {
		if s[j-2] == '\\' && (s[j-1] == 'x' || s[j-1] == 'u' || s[j-1] == 'U') {
			return true
		}
	}
	return false
}

func isLetter(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func isHex(b byte) bool { return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F' }

// digits counts the ASCII digits s opens with, and hex the lowercase hex
// digits, as a ticket ID writes them.
func digits(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}

func hex(s string) int {
	n := 0
	for n < len(s) && (s[n] >= '0' && s[n] <= '9' || s[n] >= 'a' && s[n] <= 'f') {
		n++
	}
	return n
}

// foldedAt reports whether s opens with word in any letter case, and how many
// bytes of s it takes.
func foldedAt(s, word string) (int, bool) {
	n := 0
	for _, w := range word {
		if n >= len(s) {
			return 0, false
		}
		r, size := utf8.DecodeRuneInString(s[n:])
		if r != w && !sameFold(r, w) {
			return 0, false
		}
		n += size
	}
	return n, true
}

// sameFold reports whether two runes are one letter in two cases.
func sameFold(a, b rune) bool {
	for f := unicode.SimpleFold(a); f != a; f = unicode.SimpleFold(f) {
		if f == b {
			return true
		}
	}
	return false
}
