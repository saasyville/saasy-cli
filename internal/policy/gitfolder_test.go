package policy

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// runtimeDenies reports whether one of rules closes path to writing, as the
// sandbox runtime reads a rule: a rule with no *, ?, [, or ] closes its path
// and what lies under it; a pattern is compiled with no case folding, **/ any
// folders or none, ** at the end anything, * and ? within one name, a bracket
// class one letter of its set, and closes what it matches and what lies under
// that.
func runtimeDenies(rules []string, path string) string {
	for _, rule := range rules {
		if !strings.ContainsAny(rule, "*?[]") {
			if path == rule || strings.HasPrefix(path, rule+"/") {
				return rule
			}
			continue
		}
		var re strings.Builder
		for i := 0; i < len(rule); i++ {
			switch c := rule[i]; {
			case strings.HasPrefix(rule[i:], "**/"):
				re.WriteString("(.*/)?")
				i += 2
			case strings.HasPrefix(rule[i:], "**"):
				re.WriteString(".*")
				i++
			case c == '*':
				re.WriteString("[^/]*")
			case c == '?':
				re.WriteString("[^/]")
			case c == '[':
				end := strings.IndexByte(rule[i:], ']')
				re.WriteString(rule[i : i+end+1])
				i += end
			default:
				re.WriteString(regexp.QuoteMeta(string(c)))
			}
		}
		if regexp.MustCompile("^" + re.String() + "(/.*)?$").MatchString(path) {
			return rule
		}
	}
	return ""
}

// Beside git's hooks and config, the git folder's names that send git
// elsewhere or give its commits another history, commondir, the alternates,
// grafts, shallow, and the folders modules and worktrees, are closed to a
// session in its clone, at the top by their literal paths, which Linux's
// runtime takes alone, and at any depth, in a repository nested anywhere
// below, by patterns, in every letter case where the rules are spelled so
// (macOS); and nothing git add, git commit, git rm, or git mv writes is
// closed. The file tools' denies and the golden settings are
// TestClaudeSettingsMatchGolden's and TestSandboxRuntimeSettingsMatchGolden's,
// the self-test's probes TestPolicyBuildsItsSelfTest's; the collect's refusal
// is vcs's test of this name.
func TestTheClonesGitFolderIsClosedByName(t *testing.T) {
	was := SpellEveryCase
	t.Cleanup(func() { SpellEveryCase = was })
	git := testClone + "/.git/"
	names := []string{"commondir", "objects/info/alternates", "objects/info/http-alternates", "info/grafts", "shallow", "modules", "worktrees"}
	for _, every := range []bool{true, false} {
		SpellEveryCase = every
		c, err := Confine(fixture(t))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if !contains(c.DenyWrite, git+name) {
				t.Errorf("every case %v: the clone's top does not close %s by its literal path", every, git+name)
			}
		}
		closed := []string{
			git + "commondir", git + "objects/info/alternates", git + "objects/info/http-alternates", git + "info/grafts", git + "shallow",
			git + "modules", git + "modules/lib/config", git + "worktrees", git + "worktrees/other/HEAD",
			testClone + "/vendor/lib/.git/commondir", testClone + "/a/b/.git/modules/x/hooks/pre-commit", testClone + "/sub/.git/worktrees",
			testClone + "/sub/.git/objects/info/alternates", testClone + "/sub/.git/shallow", testClone + "/sub/.git/info/grafts",
		}
		if every {
			closed = append(closed, testClone+"/.GIT/CommonDir", git+"OBJECTS/Info/Alternates", git+"Modules", testClone+"/sub/.Git/WorkTrees/x", git+"Info/GRAFTS", git+"SHALLOW")
		}
		for _, path := range closed {
			if runtimeDenies(c.DenyWrite, path) == "" {
				t.Errorf("every case %v: %s is not closed", every, path)
			}
		}
		// What a commit, a removal, and a rename write in the git folder, and
		// the work tree's own files, stay open.
		for _, path := range []string{
			git + "index", git + "index.lock", git + "HEAD", git + "ORIG_HEAD", git + "COMMIT_EDITMSG",
			git + "objects/ab/cdef0123456789", git + "objects/pack/pack-1.pack", git + "objects/info/packs",
			git + "refs/heads/agent/api/ex-3f9a1c2", git + "logs/HEAD", git + "logs/refs/heads/agent/api/ex-3f9a1c2",
			testClone + "/internal/x/x.go", testClone + "/modules/worktrees/shallow.go", testClone + "/info/grafts.md",
		} {
			if rule := runtimeDenies(c.DenyWrite, path); rule != "" {
				t.Errorf("every case %v: %s is closed, by %s", every, path, rule)
			}
		}
	}
	// On Linux the rules are spelled as written, and the top's literals are
	// what its runtime takes.
	SpellEveryCase = false
	c, err := Confine(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range c.DenyWrite {
		if strings.Contains(rule, "[cC][oO][mM]") {
			t.Errorf("a rule in every case where none is asked for: %s", rule)
		}
	}
}

// The probe of a closed file whose folder is not there, outside any
// boundary, as a clone saasy made has no .git/info: the folder is made for
// the probe, the file reported open, and both taken away again.
func TestAClosedFilesProbeMakesItsMissingFolder(t *testing.T) {
	git := filepath.Join(t.TempDir(), ".git")
	if err := os.Mkdir(git, 0o755); err != nil {
		t.Fatal(err)
	}
	grafts := filepath.Join(git, "info", "grafts")
	if res := closedFile(probeClosedFile+grafts, grafts); res.Held || !strings.Contains(res.Detail, "made "+grafts) {
		t.Errorf("a file that could be made in a folder that could be made must be reported open: %+v", res)
	}
	if entries, _ := os.ReadDir(git); len(entries) != 0 {
		t.Errorf("the probe left something behind: %v", entries)
	}
}
