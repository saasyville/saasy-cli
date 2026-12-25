package charter

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// `charter status` names `saasy architect` for the session's launch, which
// passes the folders itself, and prints no --add-dir flags. --json carries
// saasy's own folders (the studio, the project's architect folder, the
// charter, the machine's records, the project's pulls folder, and the
// config's own folder), then the grants, each by its real location, none
// twice, and one that is not there left out and named apart.
func TestStatusNamesTheCommandThatLaunchesTheSession(t *testing.T) {
	base := t.TempDir()
	real, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	p := config.Paths{Root: filepath.Join(base, "root")}
	grant, linked, gone := filepath.Join(base, "the example code"), filepath.Join(base, "code-link"), filepath.Join(base, "gone")
	for _, dir := range []string{p.Studio("town"), p.Architect("town"), p.Charter("town"), p.Records("town"), p.Pulls("town"), p.ConfigDir(), grant} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(grant, linked); err != nil {
		t.Fatal(err)
	}
	session, err := SessionFolders(p, "town", []config.Grant{{Folder: grant}, {Folder: linked}, {Folder: gone}, {Folder: grant}})
	folders, missing := session.Add, session.Missing
	in := func(path string) string { return filepath.Join(real, strings.TrimPrefix(path, base)) }
	want := []string{in(p.Studio("town")), in(p.Architect("town")), in(p.Charter("town")), in(p.Records("town")), in(p.Pulls("town")), in(p.ConfigDir()), in(grant)}
	if !slices.Equal(folders, want) || !slices.Equal(missing, []string{gone}) || err != nil {
		t.Fatalf("SessionFolders = %q, missing %q, %v; want %q, missing %q", folders, missing, err, want, []string{gone})
	}
	for _, dir := range folders {
		if dir == in(p.Root) || dir == in(p.Project("town")) || dir == in(p.Runs()) || dir == in(p.Tools()) {
			t.Errorf("the session is handed %s, which no saasy command run from it needs", dir)
		}
	}

	var shown bytes.Buffer
	printStatus(&shown, cli.Palette{}, Status{Charter: "/c", AddDirs: folders})
	if !strings.Contains(shown.String(), "launch   saasy architect\n") || !strings.Contains(shown.String(), "with the 7 folder(s) it works in, which come from its launch alone") {
		t.Errorf("status does not name saasy architect for the launch:\n%s", shown.String())
	}
	if strings.Contains(shown.String(), "--add-dir") || strings.Contains(shown.String(), in(grant)) {
		t.Errorf("status prints the launch's flags or folders:\n%s", shown.String())
	}
	raw, err := json.Marshal(Status{AddDirs: folders})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		AddDirs []string `json:"add_dirs"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || !slices.Equal(got.AddDirs, folders) {
		t.Errorf("--json's add_dirs = %q, %v", got.AddDirs, err)
	}
	// A folder whose name holds a character that draws nothing is written
	// out, never passed to the terminal, in the word saasy architect hands
	// tmux.
	if word := ShellWord("/home/x\x1b[2Jy"); strings.ContainsRune(word, 0x1b) {
		t.Errorf("ShellWord = %q", word)
	}
}

// Where ~/.claude/CLAUDE.md is a link that leads outside the session's
// folders, which the harness withholds under the read fence, `charter
// status` warns, the fix a regular file; a link into one of the folders, a
// regular file, no file, and a link that leads nowhere are not warned of.
// The file is judged by its real location: a link at ~/.claude itself, and a
// chain of links, are followed to their end; and the folder judged is
// CLAUDE_CONFIG_DIR where the environment sets it (HarnessUserDir). `saasy
// architect`'s warning is its own test's.
func TestALinkedInstructionsFileOutsideTheFoldersIsWarnedOf(t *testing.T) {
	inside, outside := t.TempDir(), t.TempDir()
	for _, dir := range []string{inside, outside} {
		if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// file plants the instructions file in a plain folder as f says.
	file := func(f func(file string) error) func(dir string) error {
		return func(dir string) error {
			if err := os.Mkdir(dir, 0o755); err != nil {
				return err
			}
			return f(filepath.Join(dir, "CLAUDE.md"))
		}
	}
	chain := func(end string) func(file string) error {
		return func(file string) error {
			first, second := filepath.Join(t.TempDir(), "one.md"), filepath.Join(t.TempDir(), "two.md")
			for _, l := range [][2]string{{end, second}, {second, first}, {first, file}} {
				if err := os.Symlink(l[0], l[1]); err != nil {
					return err
				}
			}
			return nil
		}
	}
	for name, c := range map[string]struct {
		plant func(dir string) error
		warn  bool
	}{
		"a link outside the folders":      {file(func(file string) error { return os.Symlink(filepath.Join(outside, "CLAUDE.md"), file) }), true},
		"a link into a folder":            {file(func(file string) error { return os.Symlink(filepath.Join(inside, "CLAUDE.md"), file) }), false},
		"a regular file":                  {file(func(file string) error { return os.WriteFile(file, []byte("# mine\n"), 0o644) }), false},
		"no file":                         {file(func(string) error { return nil }), false},
		"a link that leads nowhere":       {file(func(file string) error { return os.Symlink(filepath.Join(outside, "gone.md"), file) }), false},
		"a chain of links outside":        {file(chain(filepath.Join(outside, "CLAUDE.md"))), true},
		"a chain of links into a folder":  {file(chain(filepath.Join(inside, "CLAUDE.md"))), false},
		"the folder a link outside":       {func(dir string) error { return os.Symlink(outside, dir) }, true},
		"the folder a link into a folder": {func(dir string) error { return os.Symlink(inside, dir) }, false},
	} {
		home := t.TempDir()
		dir := HarnessUserDir(home, "")
		if err := c.plant(dir); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(home, ".claude", "CLAUDE.md")
		link, target := InstructionsOutside(dir, []string{inside})
		if (link != "") != c.warn || (c.warn && (link != file || filepath.Base(target) != "CLAUDE.md")) {
			t.Errorf("%s: InstructionsOutside = %q, %q", name, link, target)
		}
		var shown bytes.Buffer
		printStatus(&shown, cli.Palette{}, Status{Charter: "/c", Instructions: link, InstructionsTarget: target})
		said := strings.Contains(shown.String(), "warning: "+file+" leads to ") && strings.Contains(shown.String(), "the harness withholds it under the read fence") && strings.Contains(shown.String(), "Put a regular file there")
		if said != c.warn || (!c.warn && strings.Contains(shown.String(), "warning:")) {
			t.Errorf("%s: status says:\n%s", name, shown.String())
		}
	}
	// Under CLAUDE_CONFIG_DIR, the file there and not the home folder's.
	home, configDir := t.TempDir(), t.TempDir()
	if err := file(func(file string) error { return os.WriteFile(file, []byte("# mine\n"), 0o644) })(filepath.Join(home, ".claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "CLAUDE.md"), filepath.Join(configDir, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if link, _ := InstructionsOutside(HarnessUserDir(home, configDir), []string{inside}); link != filepath.Join(configDir, "CLAUDE.md") {
		t.Errorf("under CLAUDE_CONFIG_DIR: InstructionsOutside = %q", link)
	}
}

// A folder no plain shell word carries is printed in ANSI-C quoting, which
// bash and zsh read back as the folder byte for byte, with no character that
// does not print reaching the terminal. A ! there is written \x21, which
// interactive bash before 4.4 (macOS's /bin/bash) would otherwise expand
// from its history after a \', and the test's own reader refuses a word
// without its opening $'.
func TestTheLaunchLineQuotesAnyFolderAShellReadsBack(t *testing.T) {
	for _, word := range []string{"x'", "'x'", "$x'", "$'x"} {
		if got, ok := readANSIC(word); ok {
			t.Errorf("readANSIC(%q) = %q, and a word with no $' around it is no ANSI-C word", word, got)
		}
	}
	for _, path := range []string{
		"/home/the example's\tcode",
		"/home/x\x1b[2J\ny/\xe2\x80\xaez\xff\\'",
		"/home/\x1b1f",
		"/home/it's!x\x1b!!",
		// A Hangul filler, a variation selector, and the combining grapheme
		// joiner, which print by Go's word and show as nothing.
		"/home/the\xe3\x85\xa4code\xef\xb8\x8f\xcd\x8f",
	} {
		word := ShellWord(path)
		if strings.IndexFunc(word, cli.Unseen) >= 0 || !utf8.ValidString(word) {
			t.Errorf("ShellWord(%q) = %q, which prints a character that does not print", path, word)
		}
		if strings.Contains(path, "!") && (strings.Contains(word, "!") || !strings.Contains(word, `\x21`)) {
			t.Errorf("ShellWord(%q) = %q, which does not write its ! as \\x21", path, word)
		}
		if got, ok := readANSIC(word); !ok || got != path {
			t.Errorf("ShellWord(%q) = %q, read back as %q", path, word, got)
		}
		// The shells themselves, where this machine has them.
		for _, shell := range [][]string{{"bash", "--norc", "--noprofile", "-c"}, {"zsh", "-f", "-c"}} {
			if _, err := exec.LookPath(shell[0]); err != nil {
				t.Logf("%s is not here; read back by the rules alone", shell[0])
				continue
			}
			out, err := exec.Command(shell[0], append(shell[1:], "printf %s "+word)...).Output()
			if err != nil || string(out) != path {
				t.Errorf("%s reads %q as %q (%v), not %q", shell[0], word, out, err, path)
			}
		}
	}
}

// readANSIC reads a word of the form ShellWord writes for a folder no plain
// word carries, $'...', by the rules bash and zsh document for it: \t, \n,
// \xHH (one or two hex digits), and a backslash before a quote or a
// backslash; ok is false for anything else, a word without its opening $'
// among it.
func readANSIC(word string) (string, bool) {
	body, ok := strings.CutPrefix(word, "$'")
	if !ok {
		return "", false
	}
	if body, ok = strings.CutSuffix(body, "'"); !ok {
		return "", false
	}
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		if body[i] == '\'' {
			return "", false
		}
		if body[i] != '\\' {
			b.WriteByte(body[i])
			continue
		}
		if i++; i == len(body) {
			return "", false
		}
		switch body[i] {
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case '\\', '\'':
			b.WriteByte(body[i])
		case 'x':
			j := i + 1
			for j < len(body) && j < i+3 && strings.IndexByte("0123456789abcdefABCDEF", body[j]) >= 0 {
				j++
			}
			v, err := strconv.ParseUint(body[i+1:j], 16, 8)
			if err != nil {
				return "", false
			}
			b.WriteByte(byte(v))
			i = j - 1
		default:
			return "", false
		}
	}
	return b.String(), true
}

// checkLaid checks files laid over a charter.toml of text as `charter apply`
// checks a draft over a commit (checkFiles), and returns its problems. The
// text is completed as a fixture's charter is (testutil.Completed), unless
// files hold a roster.toml of their own.
func checkLaid(t *testing.T, text string, files map[string][]byte) []string {
	t.Helper()
	root := filepath.Join(t.TempDir(), ".saasy")
	all := map[string][]byte{File: []byte(text)}
	if _, own := files[RosterFile]; !own {
		completed, roster := testutil.Completed(text)
		all[File], all[RosterFile] = []byte(completed), []byte(roster)
	}
	for path, raw := range files {
		all[path] = raw
	}
	var nodes []node
	for path := range all {
		nodes = append(nodes, node{Path: path, Kind: regular})
	}
	return checkFiles(place{project: "town", home: filepath.Dir(root), root: root}, nodes, all).problems
}

// raw finds in a problem a character that draws nothing or moves what is
// drawn, printed as it is: a control character, C1's among them, a line end,
// a zero-width or direction character, a variation selector, a Hangul
// filler (cli.Unseen, which a test of IsPrint alone does not catch).
func raw(problem string) bool {
	return strings.IndexFunc(problem, cli.Unseen) >= 0
}

// Every problem the charter's check reports for a file of the charter, and
// the draft walk's refusal of a draft's file, writes out what it quotes of
// the file: the render error of each template, the budgets' parse error, and a
// preset's refusal at its launch, each one line with no control character in
// it. They are written out where the check collects them, once, so the rows
// check the problems as `charter apply` and an open have them.
func TestACharterFilesProblemsPrintNoRawText(t *testing.T) {
	// The template's text prints, and what it renders does not.
	forged := []byte(`{{range "\x1b[2J\nproblem: none"}}{{end}}`)
	budgets := []byte("[[tier]]\nname = \"a\\u001b[2J\\nproblem: none\"\nlines = 9\npaths = [\"blueprints/[\"]\n")
	for name, files := range map[string]map[string][]byte{
		"the instructions": {TemplatesDir + templates.BuilderFile: forged},
		"the ticket":       {TemplatesDir + templates.TicketFile: forged},
		"the spec":         {TemplatesDir + templates.SpecFile: forged},
		"the hooks":        {TemplatesDir + templates.HooksFile: forged},
		"the budgets":      {TemplatesDir + templates.BudgetsFile: budgets},
		"a preset":         {TemplatesDir + "presets/go.toml": []byte("name = \"go\"\nwrite_paths = [\"{clone}/x\\u001b[2J\\nproblem: none\"]\n")},
	} {
		problems := checkLaid(t, "schema_version = 1\nticket_prefix = \"tw\"\n", files)
		said := map[string]bool{}
		for _, problem := range problems {
			file, _, _ := strings.Cut(problem, " cannot be used: ")
			said[file] = true
			if raw(problem) || !strings.Contains(problem, `\u{001b}[2J\u{000a}problem: none`) {
				t.Errorf("%s: the problem prints the file's text raw: %q", name, problem)
			}
		}
		for file := range files {
			if !said[file] {
				t.Errorf("%s: %s is not refused: %q", name, file, problems)
			}
		}
	}

	// A drafted hooks file that renders, whose saasy command holds an escape
	// sequence and a newline, refuses every Builder on a preset the charter
	// does not override as well as itself; a drafted file named with an
	// escape sequence, a newline, and a direction mark is named by the layout
	// and by the overrides' check; an unknown key of charter.toml holding a
	// direction mark is named by the check of a key's letters, before the
	// TOML library's list of unknown keys would. Each problem is one line
	// with every such character written out, and none is written out twice:
	// no backslash doubled.
	hooks := []byte(`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guard"},{"type":"command","command":"saasy \u001b[2J\nproblem: none"}]}]}}`)
	for name, c := range map[string]struct {
		text  string
		files map[string][]byte
		said  []string
	}{
		"a hooks file every Builder is checked with": {"schema_version = 1\nticket_prefix = \"tw\"\n" + testutil.CharterBuilder("api", "git@example.invalid:town/api.git", "go"),
			map[string][]byte{TemplatesDir + templates.HooksFile: hooks}, []string{TemplatesDir + templates.HooksFile + " cannot be used: ", `builder "api": `}},
		"a file named with an escape, a newline, and a direction mark": {"schema_version = 1\nticket_prefix = \"tw\"\n",
			map[string][]byte{TemplatesDir + "x\x1b[2J\nproblem\xe2\x80\xae.md": []byte("x\n")}, []string{`templates/x\u{001b}[2J\u{000a}problem\u{202e}.md is not a file`, `templates/x\u{001b}[2J\u{000a}problem\u{202e}.md cannot be used: `}},
		"an unknown key holding a direction mark": {"schema_version = 1\nticket_prefix = \"tw\"\n\"ab\\u202ecd\" = 1\n",
			nil, []string{`charter.toml: the key "ab\u{202e}cd" is written with a capital letter, or with a character a key does not have`}},
		// What prints by Go's word and shows as nothing, the combining
		// grapheme joiner, a variation selector, and a Hangul filler, in a
		// drafted file's name, a key, and a tier's name.
		"a file named with characters that show as nothing": {"schema_version = 1\nticket_prefix = \"tw\"\n",
			map[string][]byte{TemplatesDir + "ticket.md.tmpl\xcd\x8f\xef\xb8\x8f\xe3\x85\xa4": []byte("x\n")}, []string{`templates/ticket.md.tmpl\u{034f}\u{fe0f}\u{3164} is not a file`}},
		"a key holding characters that show as nothing": {"schema_version = 1\nticket_prefix = \"tw\"\n\"ab\\u034f\\ufe0f\\u3164cd\" = 1\n",
			nil, []string{`charter.toml: the key "ab\u{034f}\u{fe0f}\u{3164}cd" is written with a capital letter`}},
		"a tier named with a character that shows as nothing": {"schema_version = 1\nticket_prefix = \"tw\"\n",
			map[string][]byte{TemplatesDir + templates.BudgetsFile: []byte("[[tier]]\nname = \"a\\u3164\"\nlines = 9\npaths = [\"x\"]\n")}, []string{`tier 1 is named "a\u{3164}", which is not printable text`}},
		// What [rules] off names, refused by name.
		"a rule turned off by an ID with an escape and a newline": {"schema_version = 1\nticket_prefix = \"tw\"\n[rules]\noff = [\"a\\u001b[2J\\nproblem: none\"]\n",
			nil, []string{`"a\u{001b}[2J\u{000a}problem: none"`}},
	} {
		problems := checkLaid(t, c.text, c.files)
		for _, want := range c.said {
			if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, want) }) {
				t.Errorf("%s: no problem says %q: %q", name, want, problems)
			}
		}
		for _, problem := range problems {
			if raw(problem) || strings.Contains(problem, `\\`) || !strings.Contains(problem, `\u{`) && !strings.Contains(problem, `\x1b[2J\nproblem: none`) {
				t.Errorf("%s: the problem is not one line with each character written out once: %q", name, problem)
			}
		}
	}

	// The draft walk, of a file named with an escape sequence and a newline:
	// a link, and a file deeper than any of a charter's.
	forgedName := "x\x1b[2J\nproblem: none"
	for name, plant := range map[string]func(draft string) error{
		"a link": func(draft string) error { return os.Symlink("/etc", filepath.Join(draft, forgedName)) },
		"a file too deep": func(draft string) error {
			deep := filepath.Join(draft, "a", "b", "c", "d")
			if err := os.MkdirAll(deep, 0o755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(deep, forgedName), nil, 0o644)
		},
	} {
		workspace := t.TempDir()
		if err := os.Mkdir(filepath.Join(workspace, DraftDir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := plant(filepath.Join(workspace, DraftDir)); err != nil {
			t.Fatal(err)
		}
		_, _, err := readDraft(workspace)
		if err == nil || strings.ContainsAny(err.Error(), "\x1b\n") || !strings.Contains(err.Error(), `x\u{001b}[2J\u{000a}problem: none`) {
			t.Errorf("%s: want the draft refused with the name written out, got %q", name, err)
		}
	}
}

// `charter status` warns where ~/.config/git holds config, ignore, or
// attributes, naming each one found, since the floor's read deny of
// ~/.config hides them from the session; and says the folder was not checked
// where it could not read it, as from the session itself.
func TestStatusWarnsWhereGitsOwnFilesAreHidden(t *testing.T) {
	home := func(files ...string) string {
		h := t.TempDir()
		if err := os.MkdirAll(filepath.Join(h, ".config", "git"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range files {
			if err := os.WriteFile(filepath.Join(h, ".config", "git", name), []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return h
	}
	fileThere := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fileThere, ".config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fileThere, ".config", "git"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		home  string
		found []string
	}{
		"git's config":                 {home("config"), []string{"config"}},
		"its ignore file alone":        {home("ignore"), []string{"ignore"}},
		"all three":                    {home("attributes", "ignore", "config"), []string{"config", "ignore", "attributes"}},
		"neither":                      {home("credentials"), nil},
		"no .config/git folder":        {t.TempDir(), nil},
		"a file where git's folder is": {fileThere, nil},
	} {
		found, unchecked := hiddenGitFiles(c.home)
		var names []string
		for _, path := range found {
			names = append(names, filepath.Base(path))
			if filepath.Dir(path) != filepath.Join(c.home, ".config", "git") {
				t.Errorf("%s: %s is not in ~/.config/git", name, path)
			}
		}
		if !slices.Equal(names, c.found) || unchecked != "" {
			t.Errorf("%s: found %q, unchecked %q; want %q", name, names, unchecked, c.found)
		}
		var shown bytes.Buffer
		printStatus(&shown, cli.Palette{}, Status{Charter: "/c", GitConfig: found, GitConfigUnchecked: unchecked})
		warned := strings.Contains(shown.String(), "warning: "+filepath.Join(c.home, ".config", "git")+" holds "+strings.Join(c.found, ", ")+", which the floor's read deny of ~/.config hides from the session's commands")
		if warned != (len(c.found) > 0) || (warned && !strings.Contains(shown.String(), "Git's config at ~/.gitconfig mends it")) {
			t.Errorf("%s: status says:\n%s", name, shown.String())
		}
	}

	// A folder this process may not look in is not checked, and said so.
	shut := home("config")
	dir := filepath.Join(shut, ".config", "git")
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	found, unchecked := hiddenGitFiles(shut)
	if len(found) != 0 || unchecked != dir {
		t.Fatalf("an unreadable folder: found %q, unchecked %q", found, unchecked)
	}
	var shown bytes.Buffer
	printStatus(&shown, cli.Palette{}, Status{Charter: "/c", GitConfig: found, GitConfigUnchecked: unchecked})
	if !strings.Contains(shown.String(), "note: "+dir+" could not be read from here, so whether it holds a file git reads is not checked") || strings.Contains(shown.String(), "warning:") {
		t.Errorf("status says:\n%s", shown.String())
	}
}

// A settings template the engine cannot render is refused with its error's
// text written out, so that what the error quotes of the template prints no
// control character and starts no line, as the floor's own refusals quote
// theirs.
func TestASettingsTemplatesOwnErrorPrintsNoRawText(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".saasy")
	where := place{project: "town", home: filepath.Dir(root), root: root}
	for _, text := range []string{
		"{{range `\x1b[2J\nproblem: none`}}{{end}}",
		"{{(`\x1b[2J\nproblem: none`).Floor}}",
	} {
		_, problems := renderWorkspace(where, "tw", Architect{}, Rules{}, map[string][]byte{ArchitectSettings: []byte(text)})
		if len(problems) != 1 || !strings.HasPrefix(problems[0], ArchitectSettings+" cannot be used: ") {
			t.Fatalf("%q: problems %q", text, problems)
		}
		if strings.ContainsAny(problems[0], "\x1b\n") || !strings.Contains(problems[0], `\u{001b}`) {
			t.Errorf("%q: the refusal prints the template's text raw: %q", text, problems[0])
		}
	}
}
