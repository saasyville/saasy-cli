package scan

import (
	"fmt"
	"path"
	"strings"

	"github.com/BurntSushi/toml"
)

// AllowFile is where a repository keeps its allow-list. The gate reads it
// from the base commit, never from the branch it judges, so that no branch can
// excuse its own hits, and a change of it is the Chief's; `saasy scan --base`
// reads it from where HEAD's history meets the base, and `saasy scan --all`,
// which judges every line of HEAD's tree and no branch, from HEAD.
const AllowFile = ".saasy/scan-allowed.toml"

// Entry is one exception of the allow-list: an exact text, the file it sits
// in, and why it stays. There are no patterns, no folders, and no comment in a
// file that allows a line.
type Entry struct {
	Text string `toml:"text" json:"text"`
	File string `toml:"file" json:"file"`
	Why  string `toml:"why" json:"why"`
}

// Allowed is the allow-list: its entries, as [[entry]] tables of the file.
type Allowed struct {
	Entries []Entry `toml:"entry"`
}

// ParseAllowed reads the allow-list's text. Every entry needs all three keys;
// an unknown key, a key in capitals, and an entry given twice are refused, as
// a list that does not parse is.
func ParseAllowed(raw []byte) (Allowed, error) {
	var a Allowed
	md, err := toml.Decode(string(raw), &a)
	if err != nil {
		return Allowed{}, fmt.Errorf("%s does not parse as the allow-list: %w", AllowFile, err)
	}
	for _, k := range md.Keys() {
		if k[len(k)-1] != strings.ToLower(k[len(k)-1]) {
			return Allowed{}, fmt.Errorf("%s writes the key %s in capitals; every key is lowercase", AllowFile, k)
		}
	}
	if und := md.Undecoded(); len(und) > 0 {
		return Allowed{}, fmt.Errorf("%s holds a key the allow-list does not have, %s: each entry is an [[entry]] table of text, file, and why", AllowFile, und[0])
	}
	seen := map[Entry]int{}
	for i, e := range a.Entries {
		n := i + 1
		switch {
		case e.Text == "" || e.File == "" || e.Why == "":
			return Allowed{}, fmt.Errorf("%s: entry %d needs text, file, and why, none of them empty", AllowFile, n)
		case strings.ContainsAny(e.Text, lineBreaks):
			return Allowed{}, fmt.Errorf("%s: entry %d's text holds a line break, and what the scan finds is on one line", AllowFile, n)
		case !plainPath(e.File):
			return Allowed{}, fmt.Errorf("%s: entry %d's file %q is not a file's path from the repository's top folder, written with forward slashes", AllowFile, n, e.File)
		case e.File == AllowFile:
			return Allowed{}, fmt.Errorf("%s: entry %d names the allow-list itself, whose entries' texts it holds already", AllowFile, n)
		}
		key := Entry{Text: e.Text, File: e.File}
		if first, ok := seen[key]; ok {
			return Allowed{}, fmt.Errorf("%s: entries %d and %d name one text in one file", AllowFile, first, n)
		}
		seen[key] = n
	}
	return a, nil
}

// plainPath reports whether p is a path inside a repository as git writes
// one: relative, clean, with forward slashes, and not an option's form.
func plainPath(p string) bool {
	return p != "." && p != ".." && !strings.HasPrefix(p, "../") && !strings.HasPrefix(p, "/") &&
		!strings.HasPrefix(p, "-") && !strings.ContainsAny(p, "\\\x00") && path.Clean(p) == p
}

// Passes reports whether an entry names the hit's text in the hit's file. The
// allow-list's own lines pass the text of every entry, which they hold.
func (a Allowed) Passes(h Hit) bool {
	for _, e := range a.Entries {
		if e.Text == h.Text && (e.File == h.File || h.File == AllowFile) {
			return true
		}
	}
	return false
}

// Exact reports whether the entry's text is in an exact form, a decision
// ID's in any letter case or a statement ID's, whose text is a hit or not by
// the studio's list on the machine that scans: such an entry is stale only
// where its text no longer stands in its file (Stands).
func (e Entry) Exact() bool {
	return IsDecisionID(strings.ToLower(e.Text)) || IsStatementID(e.Text)
}

// Unmatched are the entries that excuse nothing in their file, each a stale
// exception, which fails the scan: an entry in an exact form (Entry.Exact)
// whose text no longer stands there, and any other whose text is the text of
// no hit there. read gives a file as the commit judged holds it, found false
// where it holds none.
func (s *Scanner) Unmatched(a Allowed, read func(file string) (content []byte, found bool, err error)) ([]Entry, error) {
	held := map[string]map[string]bool{}
	var out []Entry
	for _, e := range a.Entries {
		in, ok := held[e.File]
		if !ok {
			content, found, err := read(e.File)
			if err != nil {
				return nil, fmt.Errorf("reading %s, which an entry of the allow-list names: %w", e.File, err)
			}
			in = map[string]bool{}
			if found {
				for _, h := range s.File(e.File, content) {
					in[h.Text] = true
				}
				for _, other := range a.Entries {
					if other.File == e.File && other.Exact() {
						in[other.Text] = Stands(string(content), other.Text)
					}
				}
			}
			held[e.File] = in
		}
		if !in[e.Text] {
			out = append(out, e)
		}
	}
	return out, nil
}
