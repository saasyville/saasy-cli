// Package skill reads the skills saasy hands a session: a builder run's,
// through the runner, and the Architect's, through its workspace. One
// parser decides what a skill may be, whoever it is for.
package skill

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/safefs"
)

// Max bounds a skill file. A skill is a short text, not a document.
const Max = 16 << 10

// FileName is the one file of a skill folder that is read.
const FileName = "SKILL.md"

// MaxName is the most characters a skill's name holds.
const MaxName = 64

var nameRe = regexp.MustCompile(fmt.Sprintf(`^[a-z][a-z0-9-]{0,%d}$`, MaxName-1))

// Skill is one skill handed to a session.
type Skill struct {
	Name        string
	Description string
}

// File is a skill as it is handed over.
type File struct {
	Skill
	// Source is the SKILL.md it was read from.
	Source string
	// Content is the SKILL.md a session gets: written here from the parsed
	// fields, not copied.
	Content []byte
}

// Cause lets callers offer a repair without interpreting a parser message.
type Cause int

const (
	// TooLarge is a SKILL.md past Max.
	TooLarge Cause = iota
	// BadForm is a SKILL.md that Parse refuses.
	BadForm
	// WrongFolder is a skill whose name is not its folder's.
	WrongFolder
	// LinkedDir is a link in the place of a folder of skills.
	LinkedDir
	// LinkedSkill is a link in the place of a skill's own folder, or of a file
	// beside the skills.
	LinkedSkill
	// LinkedFile is a link in the place of a SKILL.md.
	LinkedFile
	// NotAFile is a SKILL.md that is a folder or a special file.
	NotAFile
	// Duplicate is a name two skills of one role have.
	Duplicate
	// Causes is how many causes there are, so that a caller's table can be
	// held to every one.
	Causes
)

// Refusal keeps the cause beside the explanation given at load time.
type Refusal struct {
	Cause Cause
	Err   error
}

// CheckSize also works on a file too large for a caller to read.
func CheckSize(size int64) *Refusal {
	if size > Max {
		return &Refusal{TooLarge, fmt.Errorf("it is %d bytes, over the %d allowed", size, Max)}
	}
	return nil
}

// CheckFile checks the bytes the caller read under its own bound, so a
// caller that compares them with a commit need not open the file twice.
func CheckFile(src string, raw []byte) (Skill, string, *Refusal) {
	if refusal := CheckSize(int64(len(raw))); refusal != nil {
		return Skill{}, "", refusal
	}
	s, text, err := Parse(raw)
	if err != nil {
		return Skill{}, "", &Refusal{BadForm, fmt.Errorf("%w; a skill is a name, a one-line description, and text, nothing more", err)}
	}
	if folder := filepath.Base(filepath.Dir(src)); s.Name != folder {
		return Skill{}, "", &Refusal{WrongFolder, fmt.Errorf("is named %q but sits in the folder %q; the two must match", s.Name, folder)}
	}
	return s, text, nil
}

// Names holds the sources of the skills handed to one role.
type Names map[string]string

// Add records the first source of a name and reports both on a conflict.
func (names Names) Add(src, name string) *Refusal {
	if other, taken := names[name]; taken {
		return &Refusal{Duplicate, fmt.Errorf("two skills are named %q: %s and %s", name, other, src)}
	}
	names[name] = src
	return nil
}

// CheckFolder applies to both a single skill and a directory of skills.
func CheckFolder(mode os.FileMode, single bool) *Refusal {
	if mode&os.ModeSymlink == 0 {
		return nil
	}
	cause, what := LinkedDir, "a skills directory is a plain folder"
	if single {
		cause, what = LinkedSkill, "a skill is a plain folder in the skills directory"
	}
	return &Refusal{cause, fmt.Errorf("is a link; %s, so that what is reviewed there is what a session gets", what)}
}

// CheckPlain says what a SKILL.md must be on the disk, a plain file and no
// link, by the mode found there without following a link. Load leaves this to
// safefs.Read, which refuses the same on the file it opened, so that nothing
// put there between a look and the read gets through.
func CheckPlain(mode os.FileMode) *Refusal {
	switch {
	case mode&os.ModeSymlink != 0:
		return &Refusal{LinkedFile, fmt.Errorf("is a link; a %s is a plain file, so that what is reviewed there is what a session gets", FileName)}
	case !mode.IsRegular():
		return &Refusal{NotAFile, fmt.Errorf("it is not a regular file (mode %s)", mode)}
	}
	return nil
}

// Load reads the skills under dirs, sorted by name. A folder that does not
// exist holds none.
//
// A skill is a folder holding a SKILL.md whose frontmatter is a name and a
// one-line description and nothing else. That is the whole of what a skill
// may be: one that grants itself tools has them granted for real, one that
// registers hooks has them run, and a shell block in the text is run when
// the skill loads, each by the vendor's own reading of a skill. Any of
// those, or any key this code does not know, is refused.
//
// The file a session gets is written here, not copied: its frontmatter is
// generated from the name and description this code read, so the vendor's
// parser is never shown a line that this one judged. Two parsers that
// disagree about where a line ends would otherwise let a key through. Only
// SKILL.md is read, from a plain file in a plain folder, never through a
// link.
func Load(dirs []string) ([]File, error) {
	seen := Names{}
	var files []File
	for _, dir := range dirs {
		// The folder itself is a plain one too, and so is the skills folder
		// it is filed under: a link in the place of either would have skills
		// read from wherever it points.
		for _, plain := range []string{filepath.Dir(dir), dir} {
			if info, err := os.Lstat(plain); err == nil {
				if refusal := CheckFolder(info.Mode(), false); refusal != nil {
					return nil, fmt.Errorf("%s %w", plain, refusal.Err)
				}
			}
		}
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reading skills in %s: %w", dir, err)
		}
		for _, e := range entries {
			if refusal := CheckFolder(e.Type(), true); refusal != nil {
				return nil, fmt.Errorf("%s %w", filepath.Join(dir, e.Name()), refusal.Err)
			}
			if !e.IsDir() {
				// A stray file (a README, the Finder's .DS_Store) is not a skill.
				continue
			}
			src := filepath.Join(dir, e.Name(), FileName)
			if _, err := os.Lstat(src); errors.Is(err, os.ErrNotExist) {
				continue
			}
			raw, err := safefs.Read(src, Max)
			if err != nil {
				return nil, fmt.Errorf("skill %s: %w", src, err)
			}
			s, text, refusal := CheckFile(src, raw)
			if refusal != nil {
				if refusal.Cause == WrongFolder {
					return nil, fmt.Errorf("skill %s %w", src, refusal.Err)
				}
				return nil, fmt.Errorf("skill %s: %w", src, refusal.Err)
			}
			if refusal := seen.Add(src, s.Name); refusal != nil {
				return nil, refusal.Err
			}
			content, err := Render(s, text)
			if err != nil {
				return nil, fmt.Errorf("skill %s: %w", src, err)
			}
			files = append(files, File{Skill: s, Source: src, Content: content})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return files, nil
}

// yamlIndicators are the characters that, first in a value, make a YAML
// parser read something other than plain text: a block or quoted scalar, a
// list, a map, an anchor, a tag, a comment.
const yamlIndicators = "|>'\"[{&*!#%@`"

// Parse reads a SKILL.md: frontmatter between two "---" lines, each line of
// it "key: value", then the text, which it returns beside the skill.
func Parse(raw []byte) (Skill, string, error) {
	var s Skill
	if !utf8.Valid(raw) {
		return s, "", fmt.Errorf("it is not UTF-8 text")
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	// Line ends are "\n" and nothing else. A lone carriage return, a form
	// feed, or one of Unicode's own line separators is a line end to some
	// parsers and not to this one.
	for _, r := range text {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return s, "", fmt.Errorf("it holds the control character %U; a skill is plain text with plain line ends", r)
		}
	}
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return s, "", fmt.Errorf("it does not start with a frontmatter block")
	}
	front, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return s, "", fmt.Errorf("its frontmatter block is not closed")
	}
	for _, line := range strings.Split(front, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok || key != strings.TrimSpace(key) {
			return s, "", fmt.Errorf("frontmatter line %q is not a plain `key: value`", line)
		}
		value = strings.TrimSpace(value)
		switch key {
		case "name":
			s.Name = value
		case "description":
			s.Description = value
		default:
			return s, "", fmt.Errorf("frontmatter key %q is not allowed", key)
		}
	}
	if !ValidName(s.Name) {
		return s, "", fmt.Errorf("name %q must be lowercase letters, digits, and dashes, starting with a letter", s.Name)
	}
	if s.Description == "" {
		return s, "", fmt.Errorf("it has no one-line description")
	}
	if strings.ContainsRune(yamlIndicators, rune(s.Description[0])) {
		return s, "", fmt.Errorf("its description starts with %q, which is YAML syntax and not text; it has no one-line description in plain words", s.Description[:1])
	}
	// The vendor runs a shell block when a skill loads: the inline form, an
	// exclamation mark and a backtick, and the fenced form, a code fence
	// opened with an exclamation mark.
	if shellBlockRe.MatchString(body) {
		return s, "", fmt.Errorf("its text holds a shell block (an exclamation mark beside a backtick, as in !`...` or a code fence opened with !), which the vendor would run when the skill loads")
	}
	return s, body, nil
}

// CheckText holds a text that is to become part of a skill's own text (the
// ticket template, which a run writes into the ticket skill) to what Parse
// holds a skill's text to, before any skill is built from it: plain UTF-8
// with plain line ends, no shell block, and room left under Max.
func CheckText(text string) error {
	if !utf8.ValidString(text) {
		return fmt.Errorf("it is not UTF-8 text")
	}
	for _, r := range strings.ReplaceAll(text, "\r\n", "\n") {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return fmt.Errorf("it holds the control character %U; a skill is plain text with plain line ends", r)
		}
	}
	if shellBlockRe.MatchString(text) {
		return fmt.Errorf("it holds a shell block (an exclamation mark beside a backtick, as in !`...` or a code fence opened with !), which the vendor would run when the skill loads")
	}
	if len(text) > Max/2 {
		return fmt.Errorf("it is %d bytes, and a text that goes into a skill may be %d at most", len(text), Max/2)
	}
	return nil
}

// ValidName reports whether name can be a skill's name, and so a folder's.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// shellBlockRe finds an exclamation mark directly before a backtick, or a
// code fence with an exclamation mark after it, wherever on a line the fence
// stands: how the vendor finds a fence is not known to be tied to a line's
// start. It reads the vendor's shell syntax and no document's structure, so
// the Markdown guard (internal/markdown/guard_test.go) lets it stand for
// good, never to move into that package.
var shellBlockRe = regexp.MustCompile("!`|(`{3,}|~{3,})[ \t]*!")

// HoldsShellBlock reports whether text holds a shell block in either of the
// forms Parse refuses, for another file the vendor loads as a skill's text is
// loaded: a subagent's definition.
func HoldsShellBlock(text string) bool { return shellBlockRe.MatchString(text) }

// OpensAsYAML reports whether value, written first after a key, opens with
// a character a YAML parser reads as syntax and not as text
// (yamlIndicators), as Parse refuses a description that does.
func OpensAsYAML(value string) bool {
	return value != "" && strings.ContainsRune(yamlIndicators, rune(value[0]))
}

// ControlIn returns the first character of text that Parse refuses in a
// skill: a control character other than a line feed or a tab, or one of
// Unicode's own line or paragraph separators, each a line end to some
// parsers and not to others.
func ControlIn(text string) (rune, bool) {
	for _, r := range text {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return r, true
		}
	}
	return 0, false
}

// Render writes the SKILL.md a session is given: the two keys, each value
// as a quoted string so that nothing in it is syntax (a skill named "true"
// or "no" would otherwise not be text to a YAML parser), and the text as it
// was.
func Render(s Skill, text string) ([]byte, error) {
	quote := func(v string) (string, error) {
		var quoted bytes.Buffer
		enc := json.NewEncoder(&quoted)
		enc.SetEscapeHTML(false)
		// A JSON string is a YAML double-quoted string.
		if err := enc.Encode(v); err != nil {
			return "", err
		}
		return strings.TrimSpace(quoted.String()), nil
	}
	name, err := quote(s.Name)
	if err != nil {
		return nil, err
	}
	description, err := quote(s.Description)
	if err != nil {
		return nil, err
	}
	return []byte("---\nname: " + name + "\ndescription: " + description + "\n---\n" + text), nil
}
