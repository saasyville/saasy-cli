package studioindex

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/markdown"
)

// The list of commit hashes and pull request numbers: the studio's current
// text points outside itself by a web or a media address alone, and to its
// records by ID, so a hash or a pull request number in it is warned of, each
// with its file and line, and never refused. History keeps its citations,
// so the list skips the research, the results, and a decision's body once
// synced. It skips the project's and the tracks' handoffs because each
// replaces the last.

// The kinds of what the list finds.
const (
	// CitedHash is a word of 7 to 40 hexadecimal characters, or of exactly
	// 64, holding a letter and a digit: a commit's hash, short or whole, or
	// a SHA-256 one. One of exactly 8 is taken for a run's ID and one of
	// exactly 12 for a statement's fingerprint, which the studio may cite,
	// and neither is listed; nor is the hexadecimal part of a ticket's ID.
	CitedHash = "hash"
	// CitedPullRequest is a number after "pull request" or "pull requests",
	// in any letter case, with blanks or a # between; after "PR", with
	// blanks, a #, or nothing between, as PR12; or after a # with no letter
	// or digit before it.
	CitedPullRequest = "pull-request"
)

// gotchasFile and gotchasDir are where the list reads the gotchas: the file,
// and the folder of its parts, each by its own name in the layout's home, so
// that a split may move the file's name into the folder.
var gotchasFile, gotchasDir = config.StudioGotchasFile, config.StudioGotchasDir

// Citation is one hash or pull request number in the studio's current text:
// its kind, its file by its path from the studio's top, its line from 1, and
// its text as the line shows it.
type Citation struct {
	Kind string `json:"kind"`
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// Cited is what Citations found: every hit in file and line order, and the
// problems to warn of, one CitesHistory per file that holds any, with its
// two counts, and one per file or folder it could not read.
type Cited struct {
	Hits     []Citation
	Problems []Problem
}

// Citations lists the commit hashes and pull request numbers in the studio's
// current text as the layout names it: blueprints/index.md, the domain's
// folder, each living spec directly in the specs' folder (no old spec), the
// gotchas' file and its folder of parts, each decision's title, its first
// heading, and a decision's whole text only where change adds it (a path the
// last synced commit does not hold); the tracks' folder but each track's
// handoff; and the rules', the criteria's, the skills', the workflows', and
// the subagents' folders. It never reads the project's handoff at the
// studio's top, the research, the results, a file the sync writes, a path
// ending in remoteCopy, a link, or a file that is not UTF-8. The markdown
// package reads a Markdown file's text and code spans, skipping link
// addresses. Other files are read as plain lines. In either case the list
// skips a written-out web address from its scheme's :// to the next blank.
func Citations(studio string, change Change) Cited {
	var c Cited
	root, err := openStudio(studio)
	if err != nil {
		c.Problems = append(c.Problems, *unopened(studio, err))
		return c
	}
	defer root.Close()
	var whole, titles []string
	// walk lists each regular file under dir that keep takes; within lists
	// those directly in it alone.
	walk := func(dir string, within bool, keep func(p string) bool) {
		_ = fs.WalkDir(root.FS(), dir, func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil && p == dir && errors.Is(err, fs.ErrNotExist):
			case err != nil:
				pr := unreadable(err)
				pr.File = p
				c.Problems = append(c.Problems, *pr)
			case p == dir:
				// WalkDir visits its starting path even if it is a plain file.
				return nil
			case d.IsDir() && within:
				return fs.SkipDir
			case d.Type().IsRegular() && !syncWrites[p] && !strings.HasSuffix(p, remoteCopy) && keep(p):
				whole = append(whole, p)
			}
			return nil
		})
	}
	all := func(string) bool { return true }
	markdownFile := func(p string) bool { return path.Ext(p) == ".md" }
	if info, err := root.Lstat(path.Join(config.StudioBlueprintsDir, config.StudioIndexFile)); err == nil && info.Mode().IsRegular() {
		whole = append(whole, path.Join(config.StudioBlueprintsDir, config.StudioIndexFile))
	}
	walk(config.StudioDomainDir, false, all)
	walk(specsDir, true, func(p string) bool { return markdownFile(p) && !OldSpec(path.Base(p)) })
	if info, err := root.Lstat(gotchasFile); err == nil && info.Mode().IsRegular() {
		whole = append(whole, gotchasFile)
	}
	walk(gotchasDir, false, all)
	walk(config.StudioTracksDir, false, func(p string) bool {
		return path.Base(p) != config.StudioHandoffFile || path.Dir(path.Dir(p)) != config.StudioTracksDir
	})
	for _, dir := range []string{config.StudioRulesDir, config.StudioCriteriaDir, config.StudioSkillsDir, config.StudioWorkflowsDir, config.StudioSubagentsDir} {
		walk(dir, false, all)
	}
	before := len(whole)
	walk(config.StudioDecisionsDir, true, markdownFile)
	for _, p := range whole[before:] {
		if !change.adds(p) {
			titles = append(titles, p)
		}
	}
	whole = slices.DeleteFunc(whole, func(p string) bool { return slices.Contains(titles, p) })

	// The gotchas' file may stand in their folder, read by both.
	files := append(slices.Clone(whole), titles...)
	slices.Sort(files)
	files = slices.Compact(files)
	for _, p := range files {
		raw, pr, missing := readFile(studio, p)
		switch {
		case pr != nil:
			pr.Text = "it could not be read for the list of commit hashes and pull request numbers: " + pr.Text
			c.Problems = append(c.Problems, *pr)
			continue
		case missing || !utf8.Valid(raw):
			continue
		}
		var lines []markdown.TextLine
		switch {
		case slices.Contains(titles, p):
			lines = markdown.ParseAfterFrontMatter(raw).TitleLines()
		case path.Ext(p) == ".md":
			lines = markdown.Parse(raw).TextLines()
		default:
			for i, line := range strings.Split(string(raw), "\n") {
				lines = append(lines, markdown.TextLine{Line: i + 1, Text: strings.TrimSuffix(line, "\r")})
			}
		}
		hashes, numbers := 0, 0
		for _, line := range lines {
			for _, h := range citesIn(line.Text) {
				c.Hits = append(c.Hits, Citation{Kind: h.kind, File: p, Line: line.Line, Text: h.text})
				if h.kind == CitedHash {
					hashes++
				} else {
					numbers++
				}
			}
		}
		if hashes+numbers > 0 {
			c.Problems = append(c.Problems, Problem{Kind: CitesHistory, File: p,
				Text: fmt.Sprintf("it holds %s and %s", count(hashes, "commit hash", "commit hashes"), count(numbers, "pull request number", "pull request numbers")),
				Mend: "point to what each names by its web address, or to its record by ID, in its place; the sync's --json report gives each one's line and text"})
		}
	}
	return c
}

// adds reports whether the change adds p: a path it changes that the last
// synced commit does not hold, every path where there is none.
func (c Change) adds(p string) bool {
	if _, held := c.Held[p]; held {
		return false
	}
	_, found := slices.BinarySearch(c.Paths, p)
	return found
}

// count names n of a thing, in the singular or the plural.
func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// cited is a hit in a line: its kind and its text.
type cited struct {
	kind, text string
}

// word is a run of letters and digits in a line, by its byte offsets: an
// underscore, as any other mark, ends one.
type word struct{ start, end int }

// citesIn finds the commit hashes and pull request numbers line holds, in
// its order: a pull request number first wherever its words make one, then
// a hash.
func citesIn(line string) []cited {
	s := addressesBlanked(line)
	var ws []word
	start := -1
	for i, r := range s {
		switch {
		case isWordRune(r) && start < 0:
			start = i
		case !isWordRune(r) && start >= 0:
			ws = append(ws, word{start, i})
			start = -1
		}
	}
	if start >= 0 {
		ws = append(ws, word{start, len(s)})
	}
	text := func(w word) string { return s[w.start:w.end] }
	// numberAfter reports whether ws[k] is a number standing after ws[k-1]
	// with blanks, a #, or both between, as a pull request is numbered.
	numberAfter := func(k int) bool {
		if k <= 0 || k >= len(ws) || !allDigits(text(ws[k])) {
			return false
		}
		gap := s[ws[k-1].end:ws[k].start]
		rest := strings.TrimLeft(gap, " \t")
		return rest == "#" || rest == "" && gap != ""
	}
	at := map[int]cited{}
	taken := map[int]bool{}
	for k, w := range ws {
		t := text(w)
		switch {
		case strings.EqualFold(t, "pull") && k+2 < len(ws) && (strings.EqualFold(text(ws[k+1]), "request") || strings.EqualFold(text(ws[k+1]), "requests")) &&
			strings.Trim(s[w.end:ws[k+1].start], " \t") == "" && w.end < ws[k+1].start && numberAfter(k+2):
			at[w.start], taken[k+2] = cited{CitedPullRequest, s[w.start:ws[k+2].end]}, true
		case t == "PR" && numberAfter(k+1):
			at[w.start], taken[k+1] = cited{CitedPullRequest, s[w.start:ws[k+1].end]}, true
		case len(t) > 2 && strings.HasPrefix(t, "PR") && allDigits(t[2:]):
			at[w.start] = cited{CitedPullRequest, t}
		}
	}
	for k, w := range ws {
		t := text(w)
		switch {
		case taken[k]:
		case allDigits(t) && w.start > 0 && s[w.start-1] == '#':
			if before, _ := utf8.DecodeLastRuneInString(s[:w.start-1]); w.start == 1 || !isWordRune(before) {
				at[w.start-1] = cited{CitedPullRequest, s[w.start-1 : w.end]}
			}
		case isHash(t) && !(k > 0 && ticketID(s, ws[k-1], w)):
			at[w.start] = cited{CitedHash, t}
		}
	}
	var out []cited
	for _, i := range slices.Sorted(maps.Keys(at)) {
		out = append(out, at[i])
	}
	return out
}

// isHash reports whether t is a hash as CitedHash says. A UUID's parts, of
// 8, 4, and 12 characters, are never one.
func isHash(t string) bool {
	if n := len(t); n < 7 || n > 40 && n != 64 || n == 8 || n == 12 {
		return false
	}
	letter, digit := false, false
	for i := 0; i < len(t); i++ {
		switch b := t[i]; {
		case b >= '0' && b <= '9':
			digit = true
		case b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F':
			letter = true
		default:
			return false
		}
	}
	return letter && digit
}

// ticketID reports whether w, after prev, is the hexadecimal part of a
// ticket's ID: a prefix of 2 to 8 lowercase letters or digits opening with a
// letter, a hyphen, and 7 lowercase hexadecimal characters, any project's or
// the examples'.
func ticketID(s string, prev, w word) bool {
	prefix, hex := s[prev.start:prev.end], s[w.start:w.end]
	if prev.end != w.start-1 || s[prev.end] != '-' || len(hex) != 7 || strings.ToLower(hex) != hex || len(prefix) < 2 || len(prefix) > 8 || prefix[0] < 'a' || prefix[0] > 'z' {
		return false
	}
	return strings.IndexFunc(prefix, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') }) < 0
}

// addressesBlanked is line with each web address written out, a scheme and
// :// to the next blank, written over in spaces, byte for byte, so that no
// word of it is read and every other keeps its place.
func addressesBlanked(line string) string {
	b := []byte(line)
	for from := 0; ; {
		i := strings.Index(line[from:], "://")
		if i < 0 {
			return string(b)
		}
		i += from
		start := i
		for start > 0 && (isLetterOrDigit(line[start-1]) || strings.IndexByte("+.-", line[start-1]) >= 0) {
			start--
		}
		end := i + 3
		for end < len(line) && line[end] != ' ' && line[end] != '\t' {
			end++
		}
		if start < i {
			for j := start; j < end; j++ {
				b[j] = ' '
			}
		}
		from = end
	}
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func isLetterOrDigit(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

func allDigits(t string) bool {
	return t != "" && strings.IndexFunc(t, func(r rune) bool { return r < '0' || r > '9' }) < 0
}
