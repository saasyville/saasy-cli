package charter

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/saasyville/saasy-cli/internal/templates"
)

// shadow_usage_max written as zero is read as left out, 50 percent, as one
// left out is, a shadows_per_window of zero beside it or not.
func TestAShadowUsageMaxWrittenAsZeroReadsAsItsDefault(t *testing.T) {
	for _, keys := range []string{"shadows_per_window = 0\n", "shadow_usage_max = 0\n", "shadows_per_window = 0\nshadow_usage_max = 0\n"} {
		c, err := Parse([]byte(head + keys + apiBuilder))
		if err != nil {
			t.Fatalf("%q: %v", keys, err)
		}
		if usage := c.ShadowUsage(); usage != 50 {
			t.Errorf("%q: read as %d percent, want 50", keys, usage)
		}
	}
}

// shadows_per_window written as zero, which only the file tells from one left
// out, is read and warned of as a key that limits nothing, a shadow_usage_max
// of zero beside it or not; one left out is warned of nothing.
func TestAShadowsPerWindowWrittenAsZeroIsWarnedOf(t *testing.T) {
	for keys, warned := range map[string]bool{"shadows_per_window = 0\n": true, "shadow_usage_max = 0\n": false, "shadows_per_window = 0\nshadow_usage_max = 0\n": true} {
		c, err := Parse([]byte(head + keys + apiBuilder))
		if err != nil {
			t.Fatalf("%q: %v", keys, err)
		}
		if w := c.warnings(); (len(w) == 1 && strings.HasPrefix(w[0], "charter.toml holds shadows_per_window = 0, which no longer limits shadows")) != warned || len(w) > 1 {
			t.Errorf("%q: warned %q", keys, w)
		}
	}
}

// A Builder's name of 32 characters is taken, and one of 33 refused.
func TestABuildersNameIsAtMostThirtyTwoCharacters(t *testing.T) {
	named := func(n int) string {
		return strings.Replace(builderHead, "[builders.api]", "[builders.a"+strings.Repeat("b", n-1)+"]", 1)
	}
	if c, err := Parse([]byte(named(32))); err != nil || len(c.Builders) != 1 {
		t.Errorf("a name of 32 characters: %v", err)
	}
	if _, err := Parse([]byte(named(33))); err == nil || !strings.Contains(err.Error(), "1 to 32 lowercase letters") {
		t.Errorf("a name of 33 characters: %v", err)
	}
}

// For each limit, a cap at saasy's default is taken with the limit left out,
// and a cap one below it is refused, naming the default.
func TestACapBelowALimitsDefaultIsRefusedNamingIt(t *testing.T) {
	for _, c := range []struct{ key, at, below, said string }{
		{"max_turns", "300", "299", "300"},
		{"max_budget_usd", "20.0", "19.0", "20"},
		{"timeout", `"60m"`, `"59m"`, "1h0m0s"},
		{"max_diff_lines", "2000", "1999", "2000"},
		{"tasks_per_run", "5", "4", "5"},
		{"notes_per_run", "10", "9", "10"},
		{"calls_per_run", "500", "499", "500"},
		{"check_timeout", `"15m"`, `"14m"`, "15m0s"},
		{"run_timeout", `"2h"`, `"1h59m"`, "2h0m0s"},
		{"ci_wait_timeout", `"12h"`, `"11h59m"`, "12h0m0s"},
		{"runs_per_round", "3", "2", "3"},
	} {
		capped := func(value string) error {
			_, err := Parse([]byte(builderHead + "[builders.api.caps]\n" + c.key + " = " + value + "\n"))
			return err
		}
		if err := capped(c.at); err != nil {
			t.Errorf("%s capped at %s: %v", c.key, c.at, err)
		}
		want := "limits." + c.key + " is " + c.said + " (saasy's default, the table leaving the key out), past its cap of "
		if err := capped(c.below); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s capped at %s: want %q, got %v", c.key, c.below, want, err)
		}
	}
}

// The Architect's own instructions are refused when empty and when they are
// not UTF-8, and no budget bounds them: a file past the always-loaded tier's
// lines is taken, and budgets with no such tier, or that do not parse, refuse
// nothing of it.
func TestTheArchitectsInstructionsNeedTextAndTheirBudget(t *testing.T) {
	budgets := TemplatesDir + templates.BudgetsFile
	for name, c := range map[string]struct {
		files map[string][]byte
		want  string
	}{
		"empty":             {map[string][]byte{ArchitectInstructions: nil}, "it is empty"},
		"white space alone": {map[string][]byte{ArchitectInstructions: []byte(" \n\t\n")}, "it is empty"},
		"not UTF-8":         {map[string][]byte{ArchitectInstructions: []byte("# Town\xff\n")}, "it is not UTF-8 text"},
	} {
		problems := checkLaid(t, head, c.files)
		if !strings.Contains(strings.Join(problems, "\n"), ArchitectInstructions+" cannot be used: "+c.want) {
			t.Errorf("%s: problems %q", name, problems)
		}
	}
	noTier := []byte("[[tier]]\nname = \"on-demand\"\nlines = 300\npaths = [\"docs/**\"]\n")
	for name, files := range map[string]map[string][]byte{
		"one line":                           {ArchitectInstructions: []byte("# Town\n")},
		"101 lines":                          {ArchitectInstructions: []byte(strings.Repeat("a line\n", 101))},
		"budgets with no always-loaded tier": {ArchitectInstructions: []byte("# Town\n"), budgets: noTier},
	} {
		if problems := checkLaid(t, head, files); len(problems) != 0 {
			t.Errorf("%s: %q", name, problems)
		}
	}
	if problems := checkLaid(t, head, map[string][]byte{ArchitectInstructions: []byte("# Town\n"), budgets: []byte("[[tier]\n")}); len(problems) != 1 || !strings.HasPrefix(problems[0], budgets+" cannot be used: ") {
		t.Errorf("budgets that are not TOML are their own problem alone: %q", problems)
	}
}

// A draft of 1,000 files is read and one of 1,001 refused; a draft's file
// whose path is not one a charter holds, and one that is not a regular file,
// are refused.
func TestWhatADraftMayHold(t *testing.T) {
	draft := func(t *testing.T) (workspace, dir string) {
		workspace = t.TempDir()
		dir = filepath.Join(workspace, DraftDir)
		if err := os.MkdirAll(filepath.Join(dir, "notes"), 0o755); err != nil {
			t.Fatal(err)
		}
		return workspace, dir
	}
	t.Run("1,000 files and 1,001", func(t *testing.T) {
		workspace, dir := draft(t)
		for i := range 1000 {
			if err := os.WriteFile(filepath.Join(dir, "notes", fmt.Sprintf("%04d.md", i)), []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		files, root, err := readDraft(workspace)
		if err != nil || len(files) != 1000 {
			t.Fatalf("a draft of 1,000 files: %d read, %v", len(files), err)
		}
		root.Close()
		if err := os.WriteFile(filepath.Join(dir, "notes", "1000.md"), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := readDraft(workspace); err == nil || !strings.Contains(err.Error(), "holds more than 1000 files") || !strings.Contains(err.Error(), "Nothing was changed") {
			t.Errorf("a draft of 1,001 files: %v", err)
		}
	})
	for name, c := range map[string]struct {
		plant func(dir string) error
		want  string
		// mayBeRefused is a row whose file some disks will not make, macOS's
		// refusing a name that is not UTF-8: the row skips there alone.
		mayBeRefused bool
	}{
		"a file named as git's folder": {func(dir string) error { return os.WriteFile(filepath.Join(dir, ".git"), []byte("x\n"), 0o644) }, ".git is not a path a charter holds", false},
		"a name that is not UTF-8": {func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "notes", "a\xffb.md"), []byte("x\n"), 0o644)
		}, "b.md is not a path a charter holds", true},
		"a named pipe": {func(dir string) error { return syscall.Mkfifo(filepath.Join(dir, File), 0o644) }, File + " is not a regular file", false},
	} {
		t.Run(name, func(t *testing.T) {
			workspace, dir := draft(t)
			err := c.plant(dir)
			if c.mayBeRefused && errors.Is(err, syscall.EILSEQ) {
				t.Skipf("this disk takes no such name: %v", err)
			}
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = readDraft(workspace)
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "Nothing was changed") {
				t.Errorf("want %q, got %v", c.want, err)
			}
		})
	}
}

// A settings template of the charter's that is not UTF-8, and one that does
// not render, are refused, naming it.
func TestASettingsTemplateThatIsNotUTF8OrDoesNotRenderIsRefused(t *testing.T) {
	for name, c := range map[string]struct{ text, want string }{
		"not UTF-8":         {"{\"permissions\": {}}\xff\n", "it is not UTF-8 text"},
		"a field not there": {"{{.NoSuchField}}", "can't evaluate field NoSuchField"},
		"not a template":    {"{{", "unclosed action"},
	} {
		problems := strings.Join(checkLaid(t, head, map[string][]byte{ArchitectSettings: []byte(c.text)}), "\n")
		if !strings.Contains(problems, ArchitectSettings+" cannot be used: ") || !strings.Contains(problems, c.want) {
			t.Errorf("%s: problems %q", name, problems)
		}
	}
	if problems := checkLaid(t, head, nil); len(problems) != 0 {
		t.Errorf("the control, the built-in template: %q", problems)
	}
}
