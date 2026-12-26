package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// File is where a repo names what the gate runs: gate.toml, at the top of
// saasy's folder in the repo. The gate reads it from the base commit, never
// from the branch it is judging.
const File = ".saasy/gate.toml"

// FrontMatterFile is where a repo named what the gate runs before File: the
// front matter of its testing.md. A commit that holds nothing at File's path
// is read here, so that a round or a gate-again on a base from before File
// keeps working; one that holds both is read at File alone.
const FrontMatterFile = ".saasy/blueprints/testing.md"

// FileMax bounds the file the gate reads at a base commit, and a run reads
// before its claim. A branch that changes the file is held to it too: merged,
// a copy over it would refuse every later run of the repository, and no
// branch could mend a file read from the base.
const FileMax = 64 << 10

// TestingReader is what ReadTesting reads a commit through: the daemon's git
// adapter, vcs.BuilderRepo, as a run holds it before its claim and as the
// gate's Repo.
type TestingReader interface {
	SizeAt(ctx context.Context, commit, path string) (size int64, found bool, err error)
	FileAt(ctx context.Context, commit, path string, max int64) (content []byte, found bool, err error)
}

// Why a commit's settings file is refused (TestingRefusal.Why).
const (
	// RefusedNotAFile is a folder, a link, or a submodule at the file's path.
	RefusedNotAFile = "not a regular file"
	// RefusedOverBound is a file over FileMax.
	RefusedOverBound = "over the bound"
	// RefusedUnusable is a file ParseGate or ParseTesting refuses.
	RefusedUnusable = "unusable"
	// RefusedGateOnly is a file whose gate_only list is not empty.
	RefusedGateOnly = "gate_only"
)

// TestingRefusal is a commit's settings file that a run refuses before its
// claim and whose commands the gate cannot run, for the reason Why names: the
// file's own fault, which a git read that failed never is. File is the file
// refused, and Err says why.
type TestingRefusal struct {
	Why  string
	File string
	Size int64
	Err  error
}

func (e *TestingRefusal) Error() string { return e.Err.Error() }

func (e *TestingRefusal) Unwrap() error { return e.Err }

// Settings are a commit's gate settings as ReadTesting found them.
type Settings struct {
	Testing Testing
	// File is the file read: File, or FrontMatterFile where the commit holds
	// nothing at File's path. Where it holds neither, Found is false and File
	// is File. Size is the file's where the commit holds one.
	File  string
	Size  int64
	Found bool
}

// ReadTesting reads a commit's gate settings as a run reads them before its
// claim and the gate at a base commit and at a branch's: File where the
// commit holds anything at its path, else FrontMatterFile's front matter.
// Either is a regular file of at most FileMax bytes, a text its parser takes,
// and an empty gate_only list, so that a copy one of them takes is never one
// another refuses. A file refused is a *TestingRefusal, told apart from a git
// read that failed, so that each caller says who mends it: a claim, the base
// branch; the gate, the branch it judges. Settings.File names the file read
// or refused, a failed read's among them.
func ReadTesting(ctx context.Context, repo TestingReader, commit string) (Settings, error) {
	s, err := readSettings(ctx, repo, commit, File, ParseGate)
	if err != nil || s.Found {
		return s, err
	}
	old, err := readSettings(ctx, repo, commit, FrontMatterFile, ParseTesting)
	if err != nil || old.Found {
		return old, err
	}
	return s, nil
}

// readSettings is ReadTesting's read of one file, parsed by parse.
func readSettings(ctx context.Context, repo TestingReader, commit, file string, parse func([]byte) (Testing, error)) (Settings, error) {
	s := Settings{File: file}
	size, found, err := repo.SizeAt(ctx, commit, file)
	var irregular *vcs.NotRegularError
	switch {
	case errors.As(err, &irregular):
		s.Found = true
		return s, &TestingRefusal{Why: RefusedNotAFile, File: file, Err: err}
	case err != nil || !found:
		return s, err
	}
	s.Size, s.Found = size, true
	if size > FileMax {
		return s, &TestingRefusal{Why: RefusedOverBound, File: file, Size: size, Err: fmt.Errorf("it is %d bytes, over the %d (%d KiB) the gate reads", size, FileMax, FileMax>>10)}
	}
	raw, found, err := repo.FileAt(ctx, commit, file, FileMax)
	if err == nil && !found {
		err = errors.New("git sized it and then found no file to read")
	}
	if err != nil {
		return s, err
	}
	if s.Testing, err = parse(raw); err != nil {
		return s, &TestingRefusal{Why: RefusedUnusable, File: file, Size: size, Err: err}
	}
	if len(s.Testing.GateOnly) > 0 {
		return s, &TestingRefusal{Why: RefusedGateOnly, File: file, Size: size, Err: fmt.Errorf("it lists gate_only tests (%s), a tier the gate does not have", strings.Join(clean(s.Testing.GateOnly), "; "))}
	}
	return s, nil
}

// Testing is the gate's settings as a repo writes them, in its gate.toml or
// in the front matter of its testing.md.
type Testing struct {
	// Test, Lint, and Typecheck are commands, each one line, split on spaces
	// and run with no shell inside the gate's boundary. An empty one is not
	// run. Anything that needs a shell goes into a script or a make target.
	Test      string `toml:"test"`
	Lint      string `toml:"lint"`
	Typecheck string `toml:"typecheck"`
	// TestTiers are the further test commands, each a line like Test, run
	// after it each in a stage of its own. A run on the base (Gate.RunOnBase)
	// runs each there as it runs Test: a test behind a build tag Test does not
	// build is judged by the tier that builds it.
	TestTiers []string `toml:"test_tiers"`
	// TestFiles are path patterns that say which files of the repo are tests:
	// the pull request's test-file list, the count of the behaviour lines, and
	// what a run on the base lays over it go by them.
	TestFiles []string `toml:"test_files"`
	// Protected are path patterns of regression tests: a run that modifies or
	// deletes one fails unless the ticket's test_allowance names the file.
	Protected []string `toml:"protected"`
	// GateOnly is the tier of tests that need Docker, a database, or the
	// network, a tier the gate does not have: it refuses a list that is not
	// empty.
	GateOnly []string `toml:"gate_only"`

	testFiles, protected patterns
}

// ProtectedFiles returns, of the files a commit holds, those a session may
// not change: the ones the `protected` patterns cover, less the ones the
// ticket's allowance names. It is the gate's own reading of both lists
// (protectedTests), so that what a session is refused during the run and what
// the gate refuses afterwards are the same files.
func (t Testing) ProtectedFiles(files, allowance []string) []string {
	if len(t.protected) == 0 {
		return nil
	}
	allowed := allowedFiles(allowance)
	var out []string
	for _, file := range files {
		if t.protected.covers(file) && !allowed[file] {
			out = append(out, file)
		}
	}
	return out
}

// ClosedFiles returns, of the files a commit holds, every test a session may
// not change, in the order given: the ones ProtectedFiles returns, and the
// tests of the outside, under outside, the Builder's outside_test_paths, less
// the ones the ticket's allowance names. It is the gate's own reading of the
// three lists (protectedTests, outsideTests). The contract files are not
// among them: the gate alone holds those.
func (t Testing) ClosedFiles(files, outside, allowance []string) []string {
	if len(t.protected) == 0 && len(outside) == 0 {
		return nil
	}
	allowed := allowedFiles(allowance)
	tests := config.Builder{OutsideTestPaths: outside}
	var out []string
	for _, file := range files {
		if (t.protected.covers(file) || tests.UnderOutsideTestPath(file)) && !allowed[file] {
			out = append(out, file)
		}
	}
	return out
}

// allowedFiles is a ticket's test allowance as the set of paths it names.
func allowedFiles(allowance []string) map[string]bool {
	allowed := map[string]bool{}
	for _, a := range allowance {
		allowed[path.Clean(strings.TrimPrefix(a, "./"))] = true
	}
	return allowed
}

// Commands are the commands the file names, in the order the gate runs them,
// each under its check's name: the test command, each of its tiers
// (TierCheck), lint, typecheck. Empty ones are left out.
func (t Testing) Commands() []Command {
	var out []Command
	for _, c := range append(t.testCommands(), Command{CheckLint, t.Lint}, Command{CheckTypecheck, t.Typecheck}) {
		if c.Line != "" {
			out = append(out, c)
		}
	}
	return out
}

// testCommands are the test command, empty where the file names none, and then
// each of its tiers.
func (t Testing) testCommands() []Command {
	all := []Command{{CheckTest, t.Test}}
	for i, line := range t.TestTiers {
		all = append(all, Command{TierCheck(i + 1), line})
	}
	return all
}

// TierCheck is the name of the check of test tier n, counted from 1:
// test-tier-1, test-tier-2.
func TierCheck(n int) string { return fmt.Sprintf("%s-%d", CheckTestTier, n) }

// Command is one command the gate runs, under the name of its check.
type Command struct {
	Check string
	Line  string
}

// The keys of the settings, in either form. A scalar key holds one command; a
// list key holds patterns or commands.
var (
	scalarKeys = []string{"test", "lint", "typecheck"}
	listKeys   = []string{"test_tiers", "test_files", "protected", "gate_only"}
)

// yamlIndicators are the characters that, first in a value, make a YAML
// parser read something other than plain text.
const yamlIndicators = "|>'\"[{&*!#%@`-?:,]}"

// ParseGate reads a gate.toml: the keys a front matter holds (ParseTesting),
// in TOML, held to the same rules. It refuses a text that is not UTF-8; one
// that does not parse as TOML into the keys' kinds, a key given twice, a
// table, and a list where a command goes among them; a key in capitals, which
// the decoder would take for its lowercase twin; the key contract, whose
// check is the charter's; a key the gate does not know; a value holding a
// control character; and a list with an empty item. Then it refuses, as the
// front matter does (settle): a command holding a character that does not
// print or starting with a dash, test_tiers with no test command, a
// test_files or protected pattern that does not parse, and a test command
// with no test_files.
func ParseGate(raw []byte) (Testing, error) {
	var t Testing
	if !utf8.Valid(raw) {
		return t, fmt.Errorf("it is not UTF-8 text")
	}
	md, err := toml.Decode(string(raw), &t)
	if err != nil {
		return Testing{}, fmt.Errorf("it does not parse as the gate's settings: %w", err)
	}
	for _, k := range md.Keys() {
		if k[len(k)-1] != strings.ToLower(k[len(k)-1]) {
			return Testing{}, fmt.Errorf("it writes the key %s in capitals; every key is lowercase", k)
		}
	}
	if md.IsDefined("contract") {
		return Testing{}, fmt.Errorf("key contract is not read here: a repo's contract check is `contract_check` on its builder in the project's charter, beside `contract_paths`. Remove the line")
	}
	if und := md.Undecoded(); len(und) > 0 {
		return Testing{}, fmt.Errorf("key %q is not one the gate knows (%s, %s)", und[0].String(), strings.Join(scalarKeys, ", "), strings.Join(listKeys, ", "))
	}
	t.Test, t.Lint, t.Typecheck = strings.TrimSpace(t.Test), strings.TrimSpace(t.Lint), strings.TrimSpace(t.Typecheck)
	values := map[string][]string{
		"test": {t.Test}, "lint": {t.Lint}, "typecheck": {t.Typecheck},
		"test_tiers": t.TestTiers, "test_files": t.TestFiles, "protected": t.Protected, "gate_only": t.GateOnly,
	}
	for _, key := range append(append([]string{}, scalarKeys...), listKeys...) {
		for _, v := range values[key] {
			if r := strings.IndexFunc(v, control); r >= 0 {
				return t, fmt.Errorf("key %s holds the control character %U", key, []rune(v[r:])[0])
			}
			if containsString(listKeys, key) && strings.TrimSpace(v) == "" {
				return t, fmt.Errorf("key %s has an empty item", key)
			}
		}
	}
	return t, t.settle("key", `test_files = ["*_test.go"]`)
}

// control is a character neither form lets a value hold: a control
// character, a tab aside, and a line or paragraph separator.
func control(r rune) bool {
	return r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r))
}

// ParseTesting reads a testing.md: front matter between two "---" lines, and
// text after it that the gate does not read. The front matter is a small,
// strict subset of YAML, so that this parser and any other agree on every
// line of it: `key: value` with the value plain text or a double-quoted
// string, and for a list either `[]`, a list of double-quoted strings in
// brackets, or `- item` lines under the key. test_tiers is a list of
// commands, each held to what a command is held to. An unknown key, a key given
// twice, and any line this parser cannot place are errors: a gate that
// guessed at its commands would be judging with rules nobody wrote.
func ParseTesting(raw []byte) (Testing, error) {
	var t Testing
	if !utf8.Valid(raw) {
		return t, fmt.Errorf("it is not UTF-8 text")
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return t, fmt.Errorf("it does not start with a front matter block (a line of three dashes)")
	}
	var front string
	switch {
	case strings.HasPrefix(rest, "---\n") || rest == "---":
		// An empty block: no command, no pattern.
	default:
		if front, _, ok = strings.Cut(rest, "\n---\n"); !ok {
			if front, ok = strings.CutSuffix(rest, "\n---"); !ok {
				return t, fmt.Errorf("its front matter block is not closed by a line of three dashes")
			}
		}
	}
	for _, r := range front {
		if r != '\n' && control(r) {
			return t, fmt.Errorf("its front matter holds the control character %U", r)
		}
	}

	scalars, lists := map[string]string{}, map[string][]string{}
	seen := map[string]bool{}
	open := "" // the list key whose `- item` lines are being read
	for _, line := range strings.Split(front, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if item, ok := strings.CutPrefix(trimmed, "- "); ok || trimmed == "-" {
			if open == "" {
				return t, fmt.Errorf("front matter line %q is a list item under no list key", line)
			}
			v, err := scalar(strings.TrimSpace(item))
			if err != nil {
				return t, fmt.Errorf("front matter key %s: %w", open, err)
			}
			if v == "" {
				return t, fmt.Errorf("front matter key %s has an empty item", open)
			}
			lists[open] = append(lists[open], v)
			continue
		}
		open = ""
		key, value, ok := strings.Cut(line, ":")
		if !ok || key != strings.TrimSpace(key) || key == "" {
			return t, fmt.Errorf("front matter line %q is not a plain `key: value` starting at the left edge", line)
		}
		if value != "" && !strings.HasPrefix(value, " ") {
			return t, fmt.Errorf("front matter line %q needs a space after the colon", line)
		}
		value = strings.TrimSpace(value)
		if seen[key] {
			return t, fmt.Errorf("front matter key %s is given twice", key)
		}
		seen[key] = true
		switch {
		case containsString(scalarKeys, key):
			if strings.HasPrefix(value, "[") {
				return t, fmt.Errorf("front matter key %s holds one command, not a list", key)
			}
			v, err := scalar(value)
			if err != nil {
				return t, fmt.Errorf("front matter key %s: %w", key, err)
			}
			scalars[key] = v
		case containsString(listKeys, key):
			if value == "" {
				open = key
				lists[key] = nil
				continue
			}
			var items []string
			if !strings.HasPrefix(value, "[") || json.Unmarshal([]byte(value), &items) != nil {
				return t, fmt.Errorf("front matter key %s holds a list: write [] for none, [\"a\", \"b\"] with each item in double quotes, or `- item` lines under the key", key)
			}
			for _, item := range items {
				if strings.TrimSpace(item) == "" {
					return t, fmt.Errorf("front matter key %s has an empty item", key)
				}
			}
			lists[key] = items
		case key == "contract":
			return t, fmt.Errorf("front matter key contract is not read here: a repo's contract check is `contract_check` on its builder in the project's charter, beside `contract_paths`. Remove the line")
		default:
			return t, fmt.Errorf("front matter key %q is not one the gate knows (%s, %s)", key, strings.Join(scalarKeys, ", "), strings.Join(listKeys, ", "))
		}
	}

	t.Test, t.Lint, t.Typecheck = scalars["test"], scalars["lint"], scalars["typecheck"]
	t.TestTiers, t.TestFiles, t.Protected, t.GateOnly = lists["test_tiers"], lists["test_files"], lists["protected"], lists["gate_only"]
	return t, t.settle("front matter key", `test_files: ["*_test.go"]`)
}

// settle holds settings either form read to the rules both share, and parses
// their patterns. key is what the form calls a key in an error, and files
// how it writes a test_files list.
func (t *Testing) settle(key, files string) error {
	for _, c := range []Command{{"test", t.Test}, {"lint", t.Lint}, {"typecheck", t.Typecheck}} {
		if err := checkCommand(c.Line); err != nil {
			return fmt.Errorf("%s %s: %w", key, c.Check, err)
		}
	}
	for _, cmd := range t.TestTiers {
		if err := checkCommand(cmd); err != nil {
			return fmt.Errorf("%s test_tiers: %w", key, err)
		}
	}
	// A tier is a further test command, run after the test command: with none,
	// there is nothing for it to be further to.
	if len(t.TestTiers) > 0 && t.Test == "" {
		return fmt.Errorf("it names test_tiers and no test command; the tiers are further test commands run after `test`, so name the test command too")
	}
	var err error
	if t.testFiles, err = parsePatterns(t.TestFiles); err != nil {
		return fmt.Errorf("%s test_files: %w", key, err)
	}
	if t.protected, err = parsePatterns(t.Protected); err != nil {
		return fmt.Errorf("%s protected: %w", key, err)
	}
	// A test command with nothing that says which files are tests would leave
	// the pull request with no list of them, and a run on the base with
	// nothing to lay over it.
	if t.Test != "" && len(t.TestFiles) == 0 {
		return fmt.Errorf("it names a test command and no test_files; add the patterns of the repo's test files, such as %s, so the gate can tell which files are tests", files)
	}
	return nil
}

// scalar reads one value: a double-quoted string, read as JSON reads one, or
// plain text. Plain text that a YAML parser would read as something else is
// refused, with the fix: put it in double quotes.
func scalar(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if strings.HasPrefix(value, `"`) {
		var s string
		if err := json.Unmarshal([]byte(value), &s); err != nil {
			return "", fmt.Errorf("the value %s is not a double-quoted string on one line", value)
		}
		return strings.TrimSpace(s), nil
	}
	if strings.ContainsRune(yamlIndicators, rune(value[0])) {
		return "", fmt.Errorf("the value %q starts with %q, which is YAML syntax and not text; put the value in double quotes", value, value[:1])
	}
	if strings.Contains(value, " #") || strings.Contains(value, ": ") || strings.HasSuffix(value, ":") {
		return "", fmt.Errorf("the value %q holds \" #\" or \": \", which YAML reads as a comment or a key; put the value in double quotes", value)
	}
	return value, nil
}

// checkCommand holds a command to one line that shows (cli.Unseen) and names
// a program.
func checkCommand(cmd string) error {
	for _, r := range cmd {
		if cli.Unseen(r) {
			return fmt.Errorf("the command holds a character that does not print (%U); it is one line, split on spaces and run with no shell", r)
		}
	}
	if argv := strings.Fields(cmd); len(argv) > 0 && strings.HasPrefix(argv[0], "-") {
		return fmt.Errorf("the command %q starts with a dash; it starts with the program to run", cmd)
	}
	return nil
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
