package studioindex

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// These indicators introduce YAML syntax rather than a plain value.
const yamlIndicators = ",|>'\"[{]}&*!#%@`"

// flowIndicators end a plain value inside a flow list wherever they stand.
const flowIndicators = ",[]{}"

// yamlNulls are the plain values YAML reads as no value at all.
var yamlNulls = []string{"~", "null", "Null", "NULL"}

// keyRe is a front matter's key: lowercase letters, digits, and hyphens.
var keyRe = regexp.MustCompile(`^[a-z0-9-]+$`)

const (
	plainMend = "use one plain text value, with no quotes, YAML indicator, comment, or key: value inside it"
	listMend  = "write the list on one line as plain values, [first, second], one value as [first], each once, and leave the key out for none"
)

// document is a file's front matter and the body after it: every key's value
// as written, trimmed, an empty one as "", and each list key's items; the
// line each key stands on and end, the line of the --- that closes the front
// matter, each from the file's top; and the file's bytes, raw, for a reader
// that counts its lines from its top.
type document struct {
	fields map[string]string
	lists  map[string][]string
	lines  map[string]int
	end    int
	body   string
	raw    []byte
}

// frontMatter reads every field of raw's front matter. Each line is a plain
// key: value, its key given once; each value is one plain scalar of YAML's,
// but a list key's, which is a one-line flow list of such values, each once:
// [a, b]. saasy reads each value as its text, yes, no, a number, and a date
// among them, where YAML would give those a type of their own. Which keys
// the format knows and requires, and what a value means, is the caller's to
// judge.
func frontMatter(raw []byte, lists ...string) (document, *Problem) {
	doc, p, _ := frontMatterAt(raw, lists...)
	return doc, p
}

// frontMatterAt is frontMatter with the line from the file's top its problem
// stands on, for a format whose problems name their lines.
func frontMatterAt(raw []byte, lists ...string) (document, *Problem, int) {
	if !utf8.Valid(raw) {
		bad := 0
		for {
			r, n := utf8.DecodeRune(raw[bad:])
			if r == utf8.RuneError && n <= 1 {
				break
			}
			bad += n
		}
		return document{}, problem(NotPlain, "save it as UTF-8 text", "not UTF-8 text"), bytes.Count(raw[:bad], []byte("\n")) + 1
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	for line, rest := 1, text; rest != ""; line++ {
		row, next, _ := strings.Cut(rest, "\n")
		for _, r := range row {
			if r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)) {
				return document{}, problem(NotPlain, "take it out; a line ends with a line feed", "control character %U is not a plain line ending", r), line
			}
		}
		rest = next
	}
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return document{}, problem(NotPlain, "open the file with a line of ---, its fields, and another line of ---", "no front matter at the start of the file"), 1
	}
	front, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return document{}, problem(NotPlain, "close the fields with a line of ---", "front matter is not closed"), 1
	}
	rows := strings.Split(front, "\n")
	doc := document{fields: map[string]string{}, lists: map[string][]string{}, lines: map[string]int{}, end: len(rows) + 2, body: body, raw: raw}
	for i, line := range rows {
		at := i + 2
		if strings.Trim(line, " \t") == "" {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok || !keyRe.MatchString(key) {
			return document{}, problem(NotPlain, "write each field on a line of its own, with no indent, as key: value, its key lowercase letters, digits, and hyphens", "front matter line %q is not a plain key: value", line), at
		}
		if value != "" && value[0] != ' ' && value[0] != '\t' {
			return document{}, problem(NotPlain, "write key: value", "field %q needs a space after its colon", key), at
		}
		if _, ok := doc.fields[key]; ok {
			return document{}, problem(NotPlain, "keep one of them", "front matter repeats field %q", key), at
		}
		// YAML trims spaces and tabs alone; any other blank is the value's.
		value = strings.Trim(value, " \t")
		if slices.Contains(lists, key) {
			items, p := flowList(key, value)
			if p != nil {
				return document{}, p, at
			}
			doc.lists[key] = items
		} else if !plain(value) {
			return document{}, problem(NotPlain, plainMend, "field %q uses YAML syntax", key), at
		}
		doc.fields[key], doc.lines[key] = value, at
	}
	return doc, nil, 0
}

// plain reports whether YAML reads a trimmed value as one plain scalar, the
// characters as written: no indicator opens it, no ": " or " #" in it starts
// a key or a comment, and it is not one of YAML's nulls. YAML gives yes, no,
// a number, and a date a type of their own; saasy reads them as their text.
// An empty value is the caller's to judge.
func plain(value string) bool {
	if value == "" {
		return true
	}
	return !strings.ContainsRune(yamlIndicators, rune(value[0])) &&
		!strings.Contains(value, ": ") && !strings.Contains(value, ":\t") && !strings.HasSuffix(value, ":") &&
		!strings.Contains(value, " #") && !strings.Contains(value, "\t#") &&
		value != "-" && value != "?" && !strings.HasPrefix(value, "- ") && !strings.HasPrefix(value, "? ") &&
		!strings.HasPrefix(value, "-\t") && !strings.HasPrefix(value, "?\t") &&
		!slices.Contains(yamlNulls, value)
}

// flowList reads a list key's value, a one-line flow list of plain values,
// at least one, none empty and none twice.
func flowList(key, value string) ([]string, *Problem) {
	inner, open := strings.CutPrefix(value, "[")
	inner, closed := strings.CutSuffix(inner, "]")
	if !open || !closed {
		return nil, problem(NotPlain, listMend, "field %q is not a one-line list", key)
	}
	if strings.Trim(inner, " \t") == "" {
		return nil, problem(NotPlain, listMend, "field %q is an empty list", key)
	}
	var items []string
	for _, item := range strings.Split(inner, ",") {
		item = strings.Trim(item, " \t")
		switch {
		case item == "":
			return nil, problem(NotPlain, listMend, "field %q holds an empty item", key)
		case strings.ContainsAny(item, flowIndicators) || !plain(item):
			return nil, problem(NotPlain, listMend, "field %q holds %q, which uses YAML syntax", key, item)
		case slices.Contains(items, item):
			return nil, problem(NotPlain, listMend, "field %q holds %q twice", key, item)
		}
		items = append(items, item)
	}
	return items, nil
}

// noHeading is the problem of a file whose body has no first heading to take
// its title from (markdown.Document.FirstHeading).
func noHeading() *Problem {
	return problem(NoHeading, "begin the text after the front matter with its title, # <title>", "no first heading after the front matter")
}
