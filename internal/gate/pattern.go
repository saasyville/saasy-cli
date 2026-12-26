package gate

import (
	"fmt"
	"path"
	"strings"
)

// A path pattern names files of a repo, in the gate settings' `test_files` and
// `protected` lists. The rules are the familiar ones, kept small:
//
//   - a pattern with no slash inside it matches at any depth: `*_test.go` is
//     every Go test file, `regression/` every folder of that name;
//   - a pattern with a slash inside it, or one at its start, is matched from
//     the repo's top folder: `internal/regression/`, `/testdata/`;
//   - a trailing slash names a folder and matches everything under it, never
//     a file of that name;
//   - `*` and `?` match within one path segment, `[...]` is a character
//     class, and `**` as a whole segment matches any number of segments.
type pattern struct {
	segs []string
	// dir is true for a pattern that names a folder: it matches the files
	// under the folder, never a file of that name.
	dir bool
	src string
}

// maxDoubleStars bounds how many ** segments one pattern may hold.
const maxDoubleStars = 3

// parsePattern reads one pattern, or says what is wrong with it.
func parsePattern(src string) (pattern, error) {
	p := pattern{src: src}
	s := src
	if s == "" || strings.TrimSpace(s) != s {
		return p, fmt.Errorf("pattern %q is empty or has spaces around it", src)
	}
	if strings.Contains(s, "\\") {
		return p, fmt.Errorf("pattern %q holds a backslash; paths are written with forward slashes and nothing is escaped", src)
	}
	if strings.HasSuffix(s, "/") {
		p.dir = true
		s = strings.TrimSuffix(s, "/")
	}
	anchored := strings.Contains(s, "/")
	s = strings.TrimPrefix(s, "/")
	if s == "" {
		return p, fmt.Errorf("pattern %q names the whole repo; name a file or a folder", src)
	}
	p.segs = strings.Split(s, "/")
	stars := 0
	for _, seg := range p.segs {
		switch {
		case seg == "" || seg == "." || seg == "..":
			return p, fmt.Errorf("pattern %q has an empty or a dot segment; write the path plainly", src)
		case seg == "**":
			// Each one multiplies the work of a match; a real pattern needs
			// one or two.
			if stars++; stars > maxDoubleStars {
				return p, fmt.Errorf("pattern %q uses ** more than %d times", src, maxDoubleStars)
			}
		case strings.Contains(seg, "**"):
			return p, fmt.Errorf("pattern %q uses ** inside a name; ** stands for whole folders, as in a/**/b", src)
		default:
			if _, err := path.Match(seg, ""); err != nil {
				return p, fmt.Errorf("pattern %q is malformed at %q", src, seg)
			}
		}
	}
	if !anchored {
		p.segs = append([]string{"**"}, p.segs...)
	}
	return p, nil
}

// match reports whether file, a path relative to the repo's top folder with
// forward slashes, is one the pattern names.
// A pattern with a trailing slash names the files under the folders it
// matches; any other pattern names the files it matches itself.
func (p pattern) match(file string) bool { return p.matches(file, p.dir) }

// covers is match, and also true for a file under a folder the pattern
// matches when the pattern was written without its slash. The protected list
// is read this way: `internal/regression` protects what is under that folder
// either way, since a list that looked right and matched nothing would
// protect nothing and say nothing. The test-file list is not: there, a file
// under a folder that happens to be named like a test file (`x_test.go/`)
// would count as a test, and a branch could hide its code in one from the
// count of its behaviour lines and from a run on the base.
func (p pattern) covers(file string) bool { return p.matches(file, true) }

// matches reads the path once, segment by segment, keeping the set of places
// in the pattern a match could be at: the work is the path's depth times the
// pattern's length, whatever the pattern and however deep a branch makes its
// folders. With folders set, a match on a folder above the file counts.
func (p pattern) matches(file string, folders bool) bool {
	segs := strings.Split(file, "/")
	n := len(p.segs)
	// at[i] is true when the first i pattern segments can match what was
	// read so far. A ** that is not last may stand for no folder at all.
	at := make([]bool, n+1)
	at[0] = true
	skipEmpty := func(set []bool) {
		for i := 0; i < n-1; i++ {
			if set[i] && p.segs[i] == "**" {
				set[i+1] = true
			}
		}
	}
	skipEmpty(at)
	for k, seg := range segs {
		next := make([]bool, n+1)
		for i := 0; i < n; i++ {
			if !at[i] {
				continue
			}
			if p.segs[i] == "**" {
				next[i] = true
				// Last in a pattern it stands for what is inside a folder,
				// so for one segment at least: `a/**` is the files under a,
				// never a file named a.
				if i == n-1 {
					next[n] = true
				}
			} else if ok, err := path.Match(p.segs[i], seg); err == nil && ok {
				next[i+1] = true
			}
		}
		skipEmpty(next)
		at = next
		if at[n] {
			// The whole pattern is used up: on the file itself, which a
			// folder pattern does not name, or on a folder above it.
			if last := k == len(segs)-1; (last && !p.dir) || (!last && folders) {
				return true
			}
		}
	}
	return false
}

// patterns is a list of them; a file matches the list when it matches any.
type patterns []pattern

func parsePatterns(list []string) (patterns, error) {
	out := make(patterns, 0, len(list))
	for _, src := range list {
		p, err := parsePattern(src)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (ps patterns) match(file string) bool {
	for _, p := range ps {
		if p.match(file) {
			return true
		}
	}
	return false
}

// covers reports whether any pattern covers the file (pattern.covers).
func (ps patterns) covers(file string) bool {
	for _, p := range ps {
		if p.covers(file) {
			return true
		}
	}
	return false
}
