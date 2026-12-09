package gate

import (
	"fmt"
	"testing"
)

// On every run it judges, the gate counts the behaviour lines beside the
// diff's size, the lines added and deleted in the changed files that are
// neither the base commit's test files nor documents: code counts, a test
// file and a Markdown file at any depth do not, and a binary file counts one,
// as the diff's limit counts it; on a passing gate, on one whose test fails,
// and on one whose diff is over its limit. The run writes the count on its
// record and a shadow's (run's TestTheBehaviourLinesOnTheRecord), and the
// merge's is the merged run's (daemon's TestTheMergedHeadIsWritten).
func TestTheBehaviourLinesAtTheGate(t *testing.T) {
	change := func(greeting string) func(tip map[string]string) {
		return func(tip map[string]string) {
			tip["greeting.txt"] = greeting                         // code: +1 -1
			tip["strong_test.sh"] = "grep -q world greeting.txt\n" // a test: +1
			tip["docs/notes.md"] = "# Notes\n\nA line.\n"          // a document, deep: +3
			tip["README.md"] = "# Read me\nA line.\n"              // a document at the top: +2
			tip["logo.png"] = "\x89PNG\x00\x01"                    // a binary file: one
		}
	}
	for name, c := range map[string]struct {
		greeting string
		limit    int
		passed   bool
		failed   string
	}{
		"a passing gate":        {"hello world\n", 200, true, ""},
		"a failing test":        {"goodbye world\n", 200, false, CheckTest},
		"a diff over its limit": {"hello world\n", 4, false, CheckDiffSize},
	} {
		f := newFixture(t, repoBase(), change(c.greeting))
		f.spec.Limits.MaxDiffLines = c.limit
		rep := f.run(t)
		if rep.Passed != c.passed || c.failed != "" && !contains(rep.Failed(), c.failed) {
			t.Errorf("%s: the gate passed %v, failed %v:%s", name, rep.Passed, rep.Failed(), describe(rep))
		}
		if rep.DiffLines != 9 || rep.BehaviourLines == nil || *rep.BehaviourLines != 3 {
			t.Errorf("%s: %d diff lines, behaviour lines %s; want 9 and 3, the code's two and the binary file's one", name, rep.DiffLines, counted(rep.BehaviourLines))
		}
	}
	// A gate that stops before it reads the diff counts nothing.
	f := newFixture(t, repoBase(), change("hello world\n"))
	f.repo.changesErr = errNoChanges
	if rep := f.run(t); rep.BehaviourLines != nil {
		t.Errorf("a diff not read: behaviour lines %d", *rep.BehaviourLines)
	}
	for path, want := range map[string]bool{"README.md": true, "docs/a/b.md": true, "notes.markdown": false, "x.md/main.go": false, "main.go": false} {
		if Document(path) != want {
			t.Errorf("Document(%q) is %v", path, !want)
		}
	}
}

var errNoChanges = errorString("the branch's changes could not be listed")

type errorString string

func (e errorString) Error() string { return string(e) }

func contains(list []string, s string) bool { return containsString(list, s) }

// counted is a count the gate made, or none.
func counted(n *int) string {
	if n == nil {
		return "none"
	}
	return fmt.Sprint(*n)
}
