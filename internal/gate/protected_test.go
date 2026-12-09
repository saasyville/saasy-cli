package gate

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// The files a session is refused are the gate's own reading of the protected
// patterns and the ticket's allowance, so that what a run refuses while it
// goes and what the gate refuses afterwards are one list.
func TestProtectedFilesAreTheGatesOwnReading(t *testing.T) {
	front, err := ParseTesting([]byte("---\nprotected:\n  - internal/regression\n  - \"*_golden_test.go\"\n  - \"/fixtures/\"\n---\n"))
	if err != nil {
		t.Fatal(err)
	}
	files := []string{
		"README.md",
		"fixtures/a.json",
		"internal/fixtures/b.json", // the pattern is held to the repo's top folder
		"internal/regression/a_test.go",
		"internal/regression/deep/b_test.go",
		"internal/regression_notes.md",
		"pkg/x_golden_test.go",
		"pkg/x_test.go",
	}
	want := []string{"fixtures/a.json", "internal/regression/a_test.go", "internal/regression/deep/b_test.go", "pkg/x_golden_test.go"}
	if got := front.ProtectedFiles(files, nil); !reflect.DeepEqual(got, want) {
		t.Errorf("ProtectedFiles = %q, want %q", got, want)
	}
	// The allowance names files, each as the gate reads it: with or without a
	// leading "./".
	allowed := []string{"./internal/regression/a_test.go", "pkg/x_golden_test.go", "internal/regression"}
	want = []string{"fixtures/a.json", "internal/regression/deep/b_test.go"}
	if got := front.ProtectedFiles(files, allowed); !reflect.DeepEqual(got, want) {
		t.Errorf("with an allowance, ProtectedFiles = %q, want %q", got, want)
	}
	if got := (Testing{}).ProtectedFiles(files, nil); got != nil {
		t.Errorf("a repo that protects nothing: %q", got)
	}
}

// A protected path changed with no allowance is the Chief's to mend, since
// only a person sets the allowance; with one, the check passes and carries no
// mark.
func TestAProtectedPathChangedWithNoAllowanceIsTheChiefsToMend(t *testing.T) {
	change := func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["regression/bug_test.sh"] = "grep -q world greeting.txt\n"
	}
	f := newFixture(t, repoBase(), change)
	rep := f.run(t)
	if res := result(t, rep, CheckProtected); res.Passed || res.Mend != MendChief {
		t.Errorf("a protected test changed with no allowance: passed %v, mend %q:%s", res.Passed, res.Mend, describe(rep))
	}
	marks(t, rep)
	f = newFixture(t, repoBase(), change)
	f.spec.Allowance = []string{"regression/bug_test.sh"}
	rep = f.run(t)
	if res := result(t, rep, CheckProtected); !res.Passed || res.Mend != "" {
		t.Errorf("a protected test changed with its allowance: %+v", res)
	}
	marks(t, rep)
}

// And the two agree on a real verdict: a branch that changes every file of
// its base is refused by the gate for exactly the files a session would have
// been handed as protected.
func TestTheSessionsProtectedFilesAreTheOnesTheGateRefuses(t *testing.T) {
	base := repoBase()
	base[FrontMatterFile] = testingMD("test: sh run-tests.sh\ntest_files: [\"*_test.sh\"]\nprotected: [\"regression\", \"*_golden.txt\", \"/top/\"]\n")
	base["regression/deep/more_test.sh"] = "true\n"
	base["regression/allowed_test.sh"] = "true\n"
	base["docs/x_golden.txt"] = "x\n"
	base["docs/plain.txt"] = "y\n"
	base["top/a.txt"] = "a\n"
	base["docs/top/b.txt"] = "b\n"
	allowance := []string{"./regression/allowed_test.sh", "docs/plain.txt"}

	f := newFixture(t, base, func(tip map[string]string) {
		for name, content := range tip {
			if name != FrontMatterFile {
				tip[name] = content + "changed\n"
			}
		}
	})
	f.spec.Allowance = allowance
	rep := f.run(t)
	res := result(t, rep, CheckProtected)
	if res.Passed {
		t.Fatalf("the gate should refuse the branch:%s", describe(rep))
	}
	var refused []string
	for _, line := range strings.Split(output(t, res), "\n") {
		if file, ok := strings.CutPrefix(line, "not allowed: "); ok {
			refused = append(refused, strings.TrimSuffix(file, " (modified)"))
		}
	}
	sort.Strings(refused)

	front, err := ParseTesting([]byte(base[FrontMatterFile]))
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for name := range base {
		files = append(files, name)
	}
	sort.Strings(files)
	handed := front.ProtectedFiles(files, allowance)
	if len(handed) < 4 || !reflect.DeepEqual(handed, refused) {
		t.Errorf("a session would be handed %q, and the gate refuses %q", handed, refused)
	}
}
