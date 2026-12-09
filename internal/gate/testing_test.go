package gate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/templates"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

func configLimits(lines int, d time.Duration) config.Limits {
	return config.Limits{MaxDiffLines: lines, CheckTimeout: config.Duration(d)}
}

func TestParseTestingReadsTheFrontMatter(t *testing.T) {
	got, err := ParseTesting([]byte("---\n" +
		"# what the gate runs\n" +
		"test: make test\n" +
		"lint: \"sh -c lint # not a comment\"\n" +
		"typecheck: go vet ./cmd/... ./internal/...\n" +
		"\n" +
		"test_files: [\"*_test.go\", \"testdata/\"]\n" +
		"protected:\n" +
		"  - internal/regression/\n" +
		"  - \"*_regression_test.go\"\n" +
		"gate_only: []\n" +
		"---\n\n# Testing\n\ntest: this line is text, not front matter\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Test != "make test" || got.Lint != "sh -c lint # not a comment" || got.Typecheck != "go vet ./cmd/... ./internal/..." {
		t.Errorf("commands = %q, %q, %q", got.Test, got.Lint, got.Typecheck)
	}
	if strings.Join(got.TestFiles, "|") != "*_test.go|testdata/" || strings.Join(got.Protected, "|") != "internal/regression/|*_regression_test.go" || len(got.GateOnly) != 0 {
		t.Errorf("lists = %v, %v, %v", got.TestFiles, got.Protected, got.GateOnly)
	}
	cmds := got.Commands()
	if len(cmds) != 3 || cmds[0] != (Command{CheckTest, "make test"}) || cmds[2].Check != CheckTypecheck {
		t.Errorf("commands in order = %+v", cmds)
	}

	t.Run("empty values and an empty block", func(t *testing.T) {
		got, err := ParseTesting([]byte("---\ntest: \"\"\nlint:\ntest_files:\nprotected: []\n---\n"))
		if err != nil || len(got.Commands()) != 0 || len(got.TestFiles) != 0 {
			t.Errorf("%+v, %v", got, err)
		}
		for _, raw := range []string{"---\n---\n", "---\n---", "---\n\n---\n# Testing\n"} {
			if got, err := ParseTesting([]byte(raw)); err != nil || len(got.Commands()) != 0 {
				t.Errorf("%q: %+v, %v", raw, got, err)
			}
		}
	})
}

func TestParseGateReadsTheSettingsInTOML(t *testing.T) {
	got, err := ParseGate([]byte("# what the gate runs\n" +
		"test = \"make test\"\n" +
		"test_tiers = [\"make test-integration\"]\n" +
		"lint = \" sh -c lint # not a comment \"\n" +
		"typecheck = 'go vet ./cmd/... ./internal/...'\n" +
		"\n" +
		"test_files = [\"*_test.go\", \"testdata/\"]\n" +
		"protected = [\n  \"internal/regression/\",\n  \"*_regression_test.go\",\n]\n" +
		"gate_only = []\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Test != "make test" || got.Lint != "sh -c lint # not a comment" || got.Typecheck != "go vet ./cmd/... ./internal/..." {
		t.Errorf("commands = %q, %q, %q", got.Test, got.Lint, got.Typecheck)
	}
	if strings.Join(got.TestFiles, "|") != "*_test.go|testdata/" || strings.Join(got.Protected, "|") != "internal/regression/|*_regression_test.go" || len(got.GateOnly) != 0 {
		t.Errorf("lists = %v, %v, %v", got.TestFiles, got.Protected, got.GateOnly)
	}
	var order []string
	for _, c := range got.Commands() {
		order = append(order, c.Check+"="+c.Line)
	}
	if want := "test=make test|test-tier-1=make test-integration|lint=sh -c lint # not a comment|typecheck=go vet ./cmd/... ./internal/..."; strings.Join(order, "|") != want {
		t.Errorf("commands in order = %q, want %q", strings.Join(order, "|"), want)
	}
	if !got.testFiles.match("internal/gate/gate_test.go") || len(got.ProtectedFiles([]string{"internal/regression/a_test.go", "b.go"}, nil)) != 1 {
		t.Errorf("the patterns are parsed: %+v", got)
	}
	// One read gives what the other gives, from the same settings.
	front, err := ParseTesting([]byte("---\ntest: make test\ntest_tiers: [\"make test-integration\"]\nlint: \"sh -c lint # not a comment\"\ntypecheck: go vet ./cmd/... ./internal/...\ntest_files: [\"*_test.go\", \"testdata/\"]\nprotected: [\"internal/regression/\", \"*_regression_test.go\"]\ngate_only: []\n---\n"))
	settings := func(t Testing) string { return fmt.Sprint(t.Commands(), t.TestFiles, t.Protected, t.GateOnly) }
	if err != nil || settings(front) != settings(got) {
		t.Errorf("the front matter's read %+v (%v), the TOML's %+v", front, err, got)
	}
	for _, raw := range []string{"", "# nothing yet\n", "test = \"\"\nlint = \"\"\ntest_files = []\n"} {
		if got, err := ParseGate([]byte(raw)); err != nil || len(got.Commands()) != 0 {
			t.Errorf("%q: %+v, %v", raw, got, err)
		}
	}

	t.Run("the file the scaffold writes", func(t *testing.T) {
		raw, _, err := templates.Read(templates.Set{}, "repo/gate.toml.tmpl")
		if err != nil {
			t.Fatal(err)
		}
		rendered, err := templates.Render(templates.Set{}, "repo/gate.toml.tmpl", templates.Data{})
		if err != nil || string(rendered) != string(raw) {
			t.Fatalf("the scaffold's gate.toml is written as it is: %v", err)
		}
		got, err := ParseGate(raw)
		if err != nil {
			t.Fatalf("the shipped gate.toml must be one the gate reads: %v", err)
		}
		// Every command starts empty, so that a repository built without make
		// does not fail its first ticket at a base no round can mend.
		if got.Test != "" || len(got.TestTiers) != 0 || got.Lint != "" || got.Typecheck != "" || len(got.Commands()) != 0 || strings.Join(got.TestFiles, "|") != "*_test.go" || len(got.Protected) != 0 || len(got.GateOnly) != 0 {
			t.Errorf("the template's settings = %+v", got)
		}
	})
}

// A gate.toml is held to the front matter's rules, and to the rules of the
// repo's other TOML files: a key the gate does not know, one in capitals, one
// given twice, and a value of the wrong kind are refused.
func TestParseGateRefusesWhatTheFrontMatterRefuses(t *testing.T) {
	for name, c := range map[string]struct{ raw, want string }{
		"an unknown key":                {"build = \"make\"\n", `key "build" is not one the gate knows (test, lint, typecheck, test_tiers, test_files, protected, gate_only)`},
		"a table":                       {"[test]\nline = \"make test\"\n", "does not parse as the gate's settings"},
		"the contract key":              {"contract = \"buf breaking\"\n", "`contract_check` on its builder in the project's charter"},
		"a key in capitals":             {"Lint = \"make lint\"\n", "writes the key Lint in capitals"},
		"a key given twice":             {"lint = \"a\"\nlint = \"b\"\n", "does not parse"},
		"a list where a command goes":   {"test = [\"make\", \"test\"]\n", "does not parse"},
		"a command where a list goes":   {"test_files = \"*_test.go\"\n", "does not parse"},
		"a list of no strings":          {"test = \"make test\"\ntest_tiers = [1]\ntest_files = [\"*_test.go\"]\n", "does not parse"},
		"not TOML":                      {"test: make test\n", "does not parse"},
		"an empty list item":            {"protected = [\" \"]\n", "key protected has an empty item"},
		"a control character":           {"lint = \"make\\u0007lint\"\n", "key lint holds the control character U+0007"},
		"a line separator in a pattern": {"protected = [\"a\\u2028b\"]\n", "key protected holds the control character U+2028"},
		"a command that is a flag":      {"lint = \"--version\"\n", "key lint: the command \"--version\" starts with a dash"},
		"a tier that is a flag":         {"test = \"make test\"\ntest_tiers = [\"--all\"]\ntest_files = [\"*_test.go\"]\n", "key test_tiers: the command \"--all\" starts with a dash"},
		"a tier over two lines":         {"test = \"make test\"\ntest_tiers = [\"make\\ntest\"]\ntest_files = [\"*_test.go\"]\n", "key test_tiers holds the control character U+000A"},
		"tiers and no test command":     {"test_tiers = [\"make test-integration\"]\ntest_files = [\"*_test.go\"]\n", "names test_tiers and no test command"},
		"a test command and no files":   {"test = \"make test\"\n", "no test_files; add the patterns of the repo's test files, such as test_files = [\"*_test.go\"]"},
		"a pattern that climbs":         {"protected = [\"../x\"]\n", "key protected: pattern \"../x\" has an empty or a dot segment"},
		"a malformed pattern":           {"test_files = [\"[a\"]\n", "key test_files: pattern \"[a\" is malformed"},
		"not text":                      {"test = \"\xff\"\n", "not UTF-8"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseGate([]byte(c.raw)); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("want an error containing %q, got %v", c.want, err)
			}
		})
	}
	// A gate_only list parses, and is refused where the file is read
	// (ReadTesting), as the front matter's is.
	if got, err := ParseGate([]byte("gate_only = [\"docker compose run tests\"]\n")); err != nil || len(got.GateOnly) != 1 {
		t.Errorf("a gate_only list: %+v, %v", got, err)
	}
}

func TestParseTestingRefusesWhatItCannotPlace(t *testing.T) {
	for name, c := range map[string]struct{ raw, want string }{
		"no front matter":               {"# Testing\n", "does not start with a front matter block"},
		"an open block":                 {"---\ntest: make test\n", "not closed"},
		"an unknown key":                {"---\nbuild: make\n---\n", `key "build" is not one the gate knows`},
		"the contract key":              {"---\ncontract: buf breaking\n---\n", "contract_check"},
		"a key given twice":             {"---\nlint: a\nlint: b\n---\n", "given twice"},
		"an indented key":               {"---\n  lint: a\n---\n", "not a plain `key: value`"},
		"a line with no colon":          {"---\nmake test\n---\n", "not a plain `key: value`"},
		"no space after the colon":      {"---\nlint:make lint\n---\n", "space after the colon"},
		"a list where a command goes":   {"---\ntest: [\"make\", \"test\"]\n---\n", "one command, not a list"},
		"a command where a list goes":   {"---\ntest_files: *_test.go\n---\n", "holds a list"},
		"an unquoted list":              {"---\ntest_files: [a, b]\n---\n", "holds a list"},
		"an empty list item":            {"---\nprotected: [\"\"]\n---\n", "empty item"},
		"an item under no list":         {"---\n- a\n---\n", "under no list key"},
		"an item after a scalar key":    {"---\ntest: make test\n  - a\n---\n", "under no list key"},
		"a pattern read as a YAML star": {"---\ntest_files:\n  - *_test.go\n---\n", "put the value in double quotes"},
		"a value with a comment in it":  {"---\nlint: make lint # fast\n---\n", "put the value in double quotes"},
		"a value read as a YAML map":    {"---\nlint: env A: b\n---\n", "put the value in double quotes"},
		"a block scalar":                {"---\ntest: |\n---\n", "YAML syntax"},
		"a broken quoted string":        {"---\ntest: \"make test\n---\n", "not a double-quoted string"},
		"a command that is a flag":      {"---\nlint: \"--version\"\n---\n", "starts with a dash"},
		"a control character":           {"---\nlint: make\x07lint\n---\n", "control character"},
		"a test command and no files":   {"---\ntest: make test\n---\n", "no test_files"},
		"a pattern that climbs":         {"---\nprotected: [\"../x\"]\n---\n", "dot segment"},
		"a pattern with a backslash":    {"---\nprotected: [\"a\\\\b\"]\n---\n", "backslash"},
		"a pattern of the whole repo":   {"---\nprotected: [\"/\"]\n---\n", "whole repo"},
		"a malformed pattern":           {"---\ntest_files: [\"[a\"]\n---\n", "malformed"},
		"stars inside a name":           {"---\ntest_files: [\"a**b\"]\n---\n", "inside a name"},
		"too many double stars":         {"---\ntest_files: [\"**/a/**/b/**/c/**/d\"]\n---\n", "more than"},
		"not text":                      {"---\ntest: \xff\n---\n", "not UTF-8"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseTesting([]byte(c.raw)); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("want an error containing %q, got %v", c.want, err)
			}
		})
	}
}

// test_tiers is a list of commands, each a line like test, run after test in
// the gate's order; absent or empty there are none, and any other shape is
// refused as an unknown key is. This repo's own is held to parse and to name
// its tiers as commands, never to which it names: with its tier taken off on
// the base it still passes.
func TestTheTestTiersAreAListOfCommands(t *testing.T) {
	for name, raw := range map[string]string{
		"in brackets":   "---\ntest: make test\ntest_tiers: [\"make test-integration\", \"make test-e2e\"]\nlint: make lint\ntest_files: [\"*_test.go\"]\n---\n",
		"as list items": "---\ntest: make test\ntest_tiers:\n  - make test-integration\n  - \"make test-e2e\"\nlint: make lint\ntest_files: [\"*_test.go\"]\n---\n",
	} {
		got, err := ParseTesting([]byte(raw))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var order []string
		for _, c := range got.Commands() {
			order = append(order, c.Check+"="+c.Line)
		}
		if want := "test=make test|test-tier-1=make test-integration|test-tier-2=make test-e2e|lint=make lint"; strings.Join(order, "|") != want {
			t.Errorf("%s: commands in order = %q, want %q", name, strings.Join(order, "|"), want)
		}
	}
	// This repo's own, which the gate reads at the base from the next run
	// after it is merged, read from disk as a commit's are (ReadTesting):
	// held to what the gate needs of it and never to which tiers it names,
	// since a tier that cannot run in the gate's boundary is taken off on the
	// base branch by hand.
	top := filepath.Join("..", "..")
	read, err := ReadTesting(t.Context(), onDisk(top), "HEAD")
	if err != nil || !read.Found {
		t.Fatalf("this repo's gate settings: %+v, %v", read, err)
	}
	parse := map[string]func([]byte) (Testing, error){File: ParseGate, FrontMatterFile: ParseTesting}[read.File]
	own, err := os.ReadFile(filepath.Join(top, read.File))
	if err != nil {
		t.Fatal(err)
	}
	if err := ownTesting(own, parse); err != nil {
		t.Errorf("this repo's %s: %v", read.File, err)
	}
	// The row's check on copies of this repo's file: with its test_tiers line
	// taken off it passes, and with an ill-shaped tier it fails.
	untiered := withoutTiers(string(own))
	if got, err := parse([]byte(untiered)); err != nil || len(got.TestTiers) != 0 || got.Test == "" {
		t.Fatalf("the copy with no tier: %+v, %v", got, err)
	}
	if err := ownTesting([]byte(untiered), parse); err != nil {
		t.Errorf("the copy with its test_tiers line taken off: %v", err)
	}
	for _, tier := range []string{`["--all"]`, `["make\ntest-integration"]`} {
		if err := ownTesting([]byte(withTier(untiered, tier)), parse); err == nil || !strings.Contains(err.Error(), "test_tiers") {
			t.Errorf("the copy with the tier %s: %v", tier, err)
		}
	}
	// The same check on a gate.toml and a front matter alike.
	for file, raw := range map[string]string{
		File:            "test = \"make test\"\ntest_tiers = [\n  \"make test-integration\",\n]\nlint = \"make lint\"\ntest_files = [\"*_test.go\"]\n",
		FrontMatterFile: "---\ntest: make test\ntest_tiers:\n  - make test-integration\nlint: make lint\ntest_files: [\"*_test.go\"]\n---\n",
	} {
		parse := map[string]func([]byte) (Testing, error){File: ParseGate, FrontMatterFile: ParseTesting}[file]
		if got, err := parse([]byte(withoutTiers(raw))); err != nil || len(got.TestTiers) != 0 || got.Lint != "make lint" {
			t.Errorf("%s with its tiers taken off: %+v, %v", file, got, err)
		}
		if err := ownTesting([]byte(withTier(withoutTiers(raw), `["--all"]`)), parse); err == nil || !strings.Contains(err.Error(), "test_tiers") {
			t.Errorf("%s with an ill-shaped tier: %v", file, err)
		}
	}
	for _, raw := range []string{"---\ntest: make test\ntest_files: [\"*_test.go\"]\n---\n", "---\ntest: make test\ntest_tiers: []\ntest_files: [\"*_test.go\"]\n---\n", "---\ntest: make test\ntest_tiers:\ntest_files: [\"*_test.go\"]\n---\n"} {
		if got, err := ParseTesting([]byte(raw)); err != nil || len(got.TestTiers) != 0 || len(got.Commands()) != 1 {
			t.Errorf("%q: no tier: %+v, %v", raw, got, err)
		}
	}
	for name, c := range map[string]struct{ raw, want string }{
		"one command where a list goes": {"---\ntest: make test\ntest_tiers: make test-integration\ntest_files: [\"*_test.go\"]\n---\n", "front matter key test_tiers holds a list"},
		"a list of no strings":          {"---\ntest: make test\ntest_tiers: [1]\ntest_files: [\"*_test.go\"]\n---\n", "front matter key test_tiers holds a list"},
		"a table":                       {"---\ntest: make test\ntest_tiers: {\"a\": \"b\"}\ntest_files: [\"*_test.go\"]\n---\n", "front matter key test_tiers holds a list"},
		"an empty tier":                 {"---\ntest: make test\ntest_tiers: [\" \"]\ntest_files: [\"*_test.go\"]\n---\n", "test_tiers has an empty item"},
		"a tier that is a flag":         {"---\ntest: make test\ntest_tiers: [\"--all\"]\ntest_files: [\"*_test.go\"]\n---\n", "test_tiers: the command \"--all\" starts with a dash"},
		"a tier over two lines":         {"---\ntest: make test\ntest_tiers: [\"make\\ntest\"]\ntest_files: [\"*_test.go\"]\n---\n", "test_tiers: the command holds a character that does not print"},
		"tiers and no test command":     {"---\ntest_tiers: [\"make test-integration\"]\ntest_files: [\"*_test.go\"]\n---\n", "names test_tiers and no test command"},
		"the key given twice":           {"---\ntest: make test\ntest_tiers: []\ntest_tiers: []\ntest_files: [\"*_test.go\"]\n---\n", "given twice"},
	} {
		if _, err := ParseTesting([]byte(c.raw)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error containing %q, got %v", name, c.want, err)
		}
	}
}

// ownTesting is what a repo's own settings are held to by its row: that they
// parse, and that each tier they name is a command as every command is
// (checkCommand), whichever tiers those are.
func ownTesting(raw []byte, parse func([]byte) (Testing, error)) error {
	got, err := parse(raw)
	if err != nil {
		return err
	}
	for _, tier := range got.TestTiers {
		if err := checkCommand(tier); err != nil {
			return fmt.Errorf("test_tiers: %w", err)
		}
	}
	return nil
}

// withoutTiers is a gate.toml or a testing.md with its test_tiers key taken
// off, as the Chief takes a tier off by hand: the key's line, and the lines
// of a list written under it, a front matter's `- item` lines or a TOML
// array's lines up to its closing bracket.
func withoutTiers(raw string) string {
	var kept []string
	items, array := false, false
	for _, line := range strings.SplitAfter(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "test_tiers:"):
			items = true
			continue
		case strings.HasPrefix(line, "test_tiers =") || strings.HasPrefix(line, "test_tiers="):
			array = !strings.HasSuffix(trimmed, "]")
			continue
		case array:
			array = !strings.HasPrefix(trimmed, "]")
			continue
		case items && strings.HasPrefix(trimmed, "- "):
			continue
		}
		items = false
		kept = append(kept, line)
	}
	return strings.Join(kept, "")
}

// withTier is a gate.toml or a testing.md with a test_tiers key of the list
// given put before its test key, in the form the file writes its keys in.
func withTier(raw, tier string) string {
	var out strings.Builder
	added := false
	for _, line := range strings.SplitAfter(raw, "\n") {
		switch {
		case added:
		case strings.HasPrefix(line, "test:"):
			out.WriteString("test_tiers: " + tier + "\n")
			added = true
		case strings.HasPrefix(line, "test =") || strings.HasPrefix(line, "test="):
			out.WriteString("test_tiers = " + tier + "\n")
			added = true
		}
		out.WriteString(line)
	}
	return out.String()
}

// onDisk reads a working tree's files as a commit's are read, whatever the
// commit: the file at the path under top, a link or a folder there being
// no regular file.
type onDisk string

func (d onDisk) SizeAt(ctx context.Context, commit, path string) (int64, bool, error) {
	info, err := os.Lstat(filepath.Join(string(d), filepath.FromSlash(path)))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return 0, false, nil
	case err != nil:
		return 0, false, err
	case !info.Mode().IsRegular():
		return 0, false, &vcs.NotRegularError{Path: path, Commit: commit, Mode: info.Mode().String(), Type: "not a file"}
	}
	return info.Size(), true, nil
}

func (d onDisk) FileAt(ctx context.Context, commit, path string, max int64) ([]byte, bool, error) {
	if _, found, err := d.SizeAt(ctx, commit, path); err != nil || !found {
		return nil, found, err
	}
	raw, err := os.ReadFile(filepath.Join(string(d), filepath.FromSlash(path)))
	return raw, err == nil, err
}

// A run before its claim and the gate read the settings the one way: each of
// a file's own faults is a refusal that says which, apart from a git read
// that failed, so that each caller says who mends it; and each names the file
// read, gate.toml where the commit holds anything at its path, else the front
// matter of testing.md.
func TestReadTestingTellsItsRefusalsFromAFailedRead(t *testing.T) {
	for name, c := range map[string]struct {
		tip   map[string]string
		modes map[string]string
		err   error
		errAt map[string]error
		// why is the refusal's, "" for none; fails is a read that failed;
		// file is the file named.
		why   string
		fails bool
		found bool
		file  string
	}{
		"a copy it takes":   {tip: map[string]string{FrontMatterFile: branchTesting}, found: true, file: FrontMatterFile},
		"no copy":           {tip: map[string]string{}, file: File},
		"a folder":          {tip: map[string]string{FrontMatterFile + "/notes.md": "notes\n"}, why: RefusedNotAFile, found: true, file: FrontMatterFile},
		"a link":            {tip: map[string]string{FrontMatterFile: "notes.md"}, modes: map[string]string{FrontMatterFile: "120000 blob"}, why: RefusedNotAFile, found: true, file: FrontMatterFile},
		"a copy over":       {tip: map[string]string{FrontMatterFile: sizedTesting(FileMax + 1)}, why: RefusedOverBound, found: true, file: FrontMatterFile},
		"an unknown key":    {tip: map[string]string{FrontMatterFile: testingMD("flaky: [\"retry_test.sh\"]\n")}, why: RefusedUnusable, found: true, file: FrontMatterFile},
		"a gate_only list":  {tip: map[string]string{FrontMatterFile: testingMD("gate_only: [\"docker compose run tests\"]\n")}, why: RefusedGateOnly, found: true, file: FrontMatterFile},
		"a read that fails": {tip: map[string]string{FrontMatterFile: branchTesting}, errAt: map[string]error{FrontMatterFile: errors.New("git ls-tree: bad object")}, fails: true, file: FrontMatterFile},

		"a gate.toml it takes":               {tip: map[string]string{File: branchGate}, found: true, file: File},
		"a gate.toml beside a testing.md":    {tip: map[string]string{File: branchGate, FrontMatterFile: testingMD("test: sh other-tests.sh\ntest_files: [\"*_test.sh\"]\n")}, found: true, file: File},
		"a gate.toml beside a broken one":    {tip: map[string]string{File: branchGate, FrontMatterFile: "not a front matter\n"}, found: true, file: File},
		"a gate.toml folder":                 {tip: map[string]string{File + "/notes.md": "notes\n", FrontMatterFile: branchTesting}, why: RefusedNotAFile, found: true, file: File},
		"a gate.toml link":                   {tip: map[string]string{File: "notes.md", FrontMatterFile: branchTesting}, modes: map[string]string{File: "120000 blob"}, why: RefusedNotAFile, found: true, file: File},
		"a gate.toml over":                   {tip: map[string]string{File: sizedGate(FileMax + 1), FrontMatterFile: branchTesting}, why: RefusedOverBound, found: true, file: File},
		"a gate.toml with an unknown key":    {tip: map[string]string{File: "flaky = [\"retry_test.sh\"]\n", FrontMatterFile: branchTesting}, why: RefusedUnusable, found: true, file: File},
		"a gate.toml with a gate_only list":  {tip: map[string]string{File: "gate_only = [\"docker compose run tests\"]\n"}, why: RefusedGateOnly, found: true, file: File},
		"a read of a gate.toml that fails":   {tip: map[string]string{File: branchGate}, errAt: map[string]error{File: errors.New("git ls-tree: bad object")}, fails: true, file: File},
		"a read that fails where none is":    {tip: map[string]string{}, errAt: map[string]error{FrontMatterFile: errors.New("git ls-tree: bad object")}, fails: true, file: FrontMatterFile},
		"every read failing names gate.toml": {tip: map[string]string{FrontMatterFile: branchTesting}, err: errors.New("git ls-tree: bad object"), fails: true, file: File},
	} {
		repo := &fakeRepo{tip: c.tip, modes: c.modes, fileErr: c.err, fileErrAt: c.errAt}
		got, err := ReadTesting(t.Context(), repo, tipID)
		var refused *TestingRefusal
		switch {
		case got.File != c.file:
			t.Errorf("%s: the read names %s, want %s (%v)", name, got.File, c.file, err)
		case errors.As(err, &refused):
			if refused.Why != c.why || got.Found != c.found || refused.Size != got.Size || refused.File != c.file {
				t.Errorf("%s: refused %q at %s (%d bytes, found %v), want %q (found %v)", name, refused.Why, refused.File, got.Size, got.Found, c.why, c.found)
			}
		case c.why != "" || (err != nil) != c.fails || got.Found != c.found:
			t.Errorf("%s: %v (found %v), want the refusal %q, a failed read %v, found %v", name, err, got.Found, c.why, c.fails, c.found)
		case got.Found && got.File == FrontMatterFile && (got.Testing.Test != "sh branch-tests.sh" || got.Size != int64(len(branchTesting))):
			t.Errorf("%s: read %+v, %d bytes", name, got.Testing, got.Size)
		case got.Found && got.File == File && (got.Testing.Test != "sh branch-gate.sh" || got.Size != int64(len(branchGate))):
			t.Errorf("%s: read %+v, %d bytes", name, got.Testing, got.Size)
		}
	}
}

func TestPathPatterns(t *testing.T) {
	for _, c := range []struct {
		pattern string
		yes, no []string
	}{
		// A file pattern names files, not what lies under a folder that
		// happens to be named like one.
		{"*_test.go", []string{"a_test.go", "internal/gate/gate_test.go"}, []string{"a_test.go.bak", "gate.go", "x_test.go/y", "pkg_test.go/impl.go"}},
		{"*.md", []string{"README.md", "docs/a.md"}, []string{"docs.md/main.go"}},
		{"testdata/", []string{"testdata/a.json", "internal/policy/testdata/x/y.json"}, []string{"testdata", "internal/testdata.go", "mytestdata/a"}},
		{"internal/regression/", []string{"internal/regression/a_test.go", "internal/regression/x/y"}, []string{"regression/a_test.go", "other/internal/regression/a", "internal/regression"}},
		{"internal/regression", []string{"internal/regression"}, []string{"internal/regression/a_test.go", "internal/regression2/a"}},
		{"/regression/", []string{"regression/a"}, []string{"internal/regression/a"}},
		{"docs/*.md", []string{"docs/a.md"}, []string{"docs/x/a.md", "a.md", "other/docs/a.md"}},
		{"docs/**/*.md", []string{"docs/a.md", "docs/x/y/a.md"}, []string{"a.md", "docs/a.txt"}},
		{"**/fixtures/**", []string{"fixtures/a", "x/fixtures/y/z"}, []string{"fixtures"}},
		{"Makefile", []string{"Makefile", "sub/Makefile"}, []string{"Makefile.inc"}},
		{"file[0-9].txt", []string{"file3.txt"}, []string{"filex.txt"}},
	} {
		p, err := parsePattern(c.pattern)
		if err != nil {
			t.Errorf("%s: %v", c.pattern, err)
			continue
		}
		for _, file := range c.yes {
			if !p.match(file) {
				t.Errorf("%s should match %s", c.pattern, file)
			}
		}
		for _, file := range c.no {
			if p.match(file) {
				t.Errorf("%s should not match %s", c.pattern, file)
			}
		}
	}
	if (patterns{}).match("a_test.go") || (patterns{}).covers("a_test.go") {
		t.Error("an empty list matches nothing")
	}
	// The protected list is read more widely: a folder named without its
	// slash covers what is under it. Reading too much as protected fails
	// safe; reading too much as a test would not.
	for _, c := range []struct {
		pattern string
		yes, no []string
	}{
		{"internal/regression", []string{"internal/regression", "internal/regression/a_test.go", "internal/regression/x/y"}, []string{"internal/regression2/a", "other/internal/regression/a"}},
		{"regression", []string{"regression/a_test.go", "internal/regression/x/y", "regression"}, []string{"regressions/a"}},
		{"regression/", []string{"regression/a_test.go"}, []string{"regression"}},
		{"*_regression_test.go", []string{"a_regression_test.go", "pkg/b_regression_test.go"}, []string{"a_test.go"}},
	} {
		p, err := parsePattern(c.pattern)
		if err != nil {
			t.Errorf("%s: %v", c.pattern, err)
			continue
		}
		for _, file := range c.yes {
			if !p.covers(file) {
				t.Errorf("%s should cover %s", c.pattern, file)
			}
		}
		for _, file := range c.no {
			if p.covers(file) {
				t.Errorf("%s should not cover %s", c.pattern, file)
			}
		}
	}
	// A deep path costs its depth times the pattern's length, no more.
	deep := strings.Repeat("d/", 5000) + "x_test.go"
	many, err := parsePattern("**/a/**/b/**/*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if many.match(deep) || many.covers(deep) {
		t.Error("the deep path matches no such pattern")
	}
	if took := time.Since(started); took > 2*time.Second {
		t.Errorf("matching a path 5000 folders deep took %s", took)
	}
}

// What saasy does inside the boundary: run the command, and say how it ended
// under the nonce it was handed on stdin.
// Exec2 is Exec on buffers, in the folder given. It is handed nothing to
// show a boundary by, so the sweep after the command refuses: Exec runs in
// the test's own process here, where a sweep must never run.
func Exec2(nonce, dir string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := Exec(strings.NewReader(nonce+"\n"), &stdout, &stderr, dir, []string{"sh", "-c", "exit 0"}, policy.Confined{})
	return code, stdout.String(), stderr.String()
}

func TestExecReportsHowTheCommandEnded(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := func(stdin string, argv ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		code := Exec(strings.NewReader(stdin), &stdout, &stderr, dir, argv, policy.Confined{})
		return code, stdout.String(), stderr.String()
	}
	status := func(out string) outcome {
		c := &capture{tail: []byte(out)}
		return c.status(nonce)
	}
	code, out, _ := run(nonce+"\n", "sh", "-c", "echo working in $(pwd); exit 0")
	if oc := status(out); code != 0 || oc.kind != endedExit || oc.code != 0 || !strings.HasPrefix(out, "working in "+dir+"\n") || !strings.HasSuffix(out, "\texit\t0\n") {
		t.Errorf("a command that passed, in the folder it was given: code %d, %+v, %q", code, oc, out)
	}
	// The nonce is in nothing the command is handed: not its environment,
	// not its arguments.
	t.Setenv("GATE_TEST_VARIABLE", "present")
	code, out, _ = run(nonce+"\n", "sh", "-c", `env; echo "$0" "$@"`, "arg")
	before, _, _ := strings.Cut(out, "\n"+statusPrefix)
	if code != 0 || !strings.Contains(before, "GATE_TEST_VARIABLE=present") || strings.Contains(before, nonce) {
		t.Errorf("the command must not be able to read the nonce:\n%s", out)
	}
	if code, out, _ := Exec2(nonce, "relative/dir"); code == 0 || status(out).kind != endedError {
		t.Errorf("a folder that is not absolute must be refused: code %d, %q", code, out)
	}
	code, out, _ = run(nonce+"\n", "sh", "-c", "printf 'no newline'; exit 7")
	if oc := status(out); code != 7 || oc.kind != endedExit || oc.code != 7 {
		t.Errorf("a command that failed, its output not ending in a line break: code %d, %+v, %q", code, oc, out)
	}
	code, out, _ = run(nonce+"\n", "sh", "-c", "kill -TERM $$")
	if oc := status(out); code == 0 || oc.kind != endedSignal || oc.text != "terminated" {
		t.Errorf("a command a signal ended: code %d, %+v, %q", code, oc, out)
	}
	code, out, _ = run(nonce+"\n", "no-such-program-9f2c")
	if oc := status(out); code == 0 || oc.kind != endedError || !strings.Contains(oc.text, "no-such-program-9f2c") {
		t.Errorf("a command that is not there: code %d, %+v, %q", code, oc, out)
	}
	// The command gets no stdin: the nonce was on it.
	code, out, _ = run(nonce+"\nmore input\n", "sh", "-c", "if read line; then echo \"read $line\"; exit 1; fi")
	if oc := status(out); code != 0 || oc.code != 0 || strings.Contains(out, "read ") {
		t.Errorf("the command must not be handed the gate's stdin: code %d, %+v, %q", code, oc, out)
	}
	for name, stdin := range map[string]string{"no stdin": "", "a line that is no nonce": "hello\n", "a nonce with no line end": nonce} {
		code, out, errOut := run(stdin, "sh", "-c", "echo ran")
		if code == 0 || strings.Contains(out, "ran") || strings.Contains(out, statusPrefix) || !strings.Contains(errOut, "no nonce") {
			t.Errorf("%s: nothing is run and no status is printed: code %d, %q, %q", name, code, out, errOut)
		}
	}

	// Reading the status back: only a whole line under the right nonce counts.
	for name, tail := range map[string]string{
		"another nonce":       "\nsaasy-gate\tffffffffffffffffffffffffffffffff\texit\t0\n",
		"a line cut short":    "\nsaasy-gate\t" + nonce + "\texit\t0",
		"not at a line start": "x saasy-gate\t" + nonce + "\texit\t0\n",
		"a status of no kind": "\nsaasy-gate\t" + nonce + "\tdone\t0\n",
		"a status not a code": "\nsaasy-gate\t" + nonce + "\texit\tzero\n",
		"nothing":             "",
	} {
		if oc := status(tail); oc.kind != "" {
			t.Errorf("%s must not be read as a status: %+v", name, oc)
		}
	}
	if oc := status("\nsaasy-gate\t" + nonce + "\texit\t0\nlater output\nsaasy-gate\t" + nonce + "\texit\t3\n"); oc.kind != endedExit || oc.code != 3 {
		t.Errorf("the last status line is the one read: %+v", oc)
	}
}
