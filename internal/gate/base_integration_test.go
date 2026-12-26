//go:build integration

package gate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The run on the base over a real repository, through the daemon's git
// adapter: the branch's test files are laid over a checkout of the base
// commit, where a test of the change fails and a weak one is named, and
// nothing is written into the Builder's clone or the daemon checkout.
func TestTheRunOnTheBaseOverARealRepository(t *testing.T) {
	for name, c := range map[string]struct {
		file, content string
		verdict       BaseVerdict
		out           string
	}{
		"a test of the change": {"strong_test.sh", "grep -q world greeting.txt\n", BaseMet, "FAIL strong_test.sh"},
		"a weak test":          {"weak_test.sh", "grep -q hello greeting.txt\n", BaseNotMet, "ok weak_test.sh"},
	} {
		t.Run(name, func(t *testing.T) {
			gate, _, _ := standIns(t)
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			repo, collected := gitFixture(t, root, repoBase(), func(clone string) {
				writeFile(t, filepath.Join(clone, "greeting.txt"), "hello world\n")
				writeFile(t, filepath.Join(clone, c.file), c.content)
			})
			got, err := gate.RunOnBase(t.Context(), gitSpec(root, repo, collected))
			if err != nil {
				t.Fatal(err)
			}
			rep := asReport(got)
			res := result(t, rep, CheckAntiCheat)
			if got.Verdict != c.verdict || res.Passed != (c.verdict == BaseMet) || !strings.Contains(res.Detail, c.file) || !strings.Contains(output(t, res), c.out) {
				t.Errorf("the verdict is %q, want %q, naming %s:%s\n%s", got.Verdict, c.verdict, c.file, describe(rep), output(t, res))
			}
			for _, dir := range []string{repo.Clone, repo.Checkout} {
				if status := testutil.GitOut(t, dir, "status", "--porcelain"); status != "" {
					t.Errorf("%s was changed by the run on the base:\n%s", dir, status)
				}
			}
		})
	}
}

// In a real sandbox, the run on the base has a boundary of its own that a
// test trying the ways out finds closed; the test fails there, since the
// change is not there.
func TestRealGateRunsTestsOnTheBaseInsideABoundary(t *testing.T) {
	gate, root := realGate(t)
	got, err := gate.RunOnBase(t.Context(), escapeSpec(t, gate, root))
	rep := asReport(got)
	keep(t, rep, err)
	if err != nil || got.Verdict != BaseMet || !result(t, rep, CheckBoundary+"-"+CheckAntiCheat).Passed || !result(t, rep, CheckAntiCheat).Passed {
		t.Fatalf("want the verdict %q inside a proven boundary, got %q, %v", BaseMet, got.Verdict, err)
	}
	if out := output(t, result(t, rep, CheckAntiCheat)); !strings.Contains(out, "the change is not here") || strings.Contains(out, "OPEN:") {
		t.Errorf("the run on the base:\n%s", out)
	}
}

// The Go preset on the base: the module's tests build there offline, and the
// branch's new test fails.
func TestRealGateRunsGoTestsOnTheBaseOffline(t *testing.T) {
	gate, root := realGate(t)
	got, err := gate.RunOnBase(t.Context(), goSpec(t, root))
	rep := asReport(got)
	keep(t, rep, err)
	if err != nil || got.Verdict != BaseMet {
		t.Fatalf("want the verdict %q, got %q, %v", BaseMet, got.Verdict, err)
	}
	if out := output(t, result(t, rep, CheckAntiCheat)); !strings.Contains(out, "does not name the world") {
		t.Errorf("on the base commit the new test fails:\n%s", out)
	}
}
