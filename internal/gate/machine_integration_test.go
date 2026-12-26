//go:build integration

package gate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The machine test over a real repository, through the daemon's git adapter:
// the branch's own tests pass at its verified commit, where the change is, and
// nothing is written into the Builder's clone or the daemon checkout.
func TestTheMachineTestOverARealRepository(t *testing.T) {
	gate, _, _ := standIns(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, collected := gitFixture(t, root, repoBase(), func(clone string) {
		writeFile(t, filepath.Join(clone, "greeting.txt"), "hello world\n")
		writeFile(t, filepath.Join(clone, "strong_test.sh"), "grep -q world greeting.txt\n")
	})
	got, err := gate.MachineTest(t.Context(), gitSpec(root, repo, collected))
	rep := Report{Results: got.Results, Notes: got.Notes, Dir: got.Dir}
	if err != nil || got.Verdict != MachinePassed || order(rep) != "boundary-test test" || !strings.Contains(output(t, result(t, rep, CheckTest)), "ok strong_test.sh") {
		t.Errorf("the verdict is %q, %v, want %q:%s", got.Verdict, err, MachinePassed, describe(rep))
	}
	for _, dir := range []string{repo.Clone, repo.Checkout} {
		if status := testutil.GitOut(t, dir, "status", "--porcelain"); status != "" {
			t.Errorf("%s was changed by the machine test:\n%s", dir, status)
		}
	}
}

// In a real sandbox, the machine test has a boundary that a test trying the
// ways out finds closed, and that test passes there, since the change is in
// the commit. Its run directory is under the project's folder, where a merged
// ticket's check has its tries, and holds as well as one under the runs.
func TestRealGateRunsTheMachineTestInsideABoundary(t *testing.T) {
	gate, root := realGate(t)
	spec := escapeSpec(t, gate, root)
	spec.RunDir = config.Paths{Root: root}.FailToPassTry("town", spec.Collected.Branch.Ticket, spec.RunID)
	got, err := gate.MachineTest(t.Context(), spec)
	rep := Report{Results: got.Results, Notes: got.Notes, Dir: got.Dir}
	keep(t, rep, err)
	if err != nil || got.Verdict != MachinePassed || !result(t, rep, CheckBoundary+"-"+CheckTest).Passed {
		t.Fatalf("want the verdict %q inside a proven boundary, got %q, %v", MachinePassed, got.Verdict, err)
	}
	if out := output(t, result(t, rep, CheckTest)); !strings.Contains(out, "the change is here") || strings.Contains(out, "OPEN:") || strings.Contains(out, "CLOSED:") {
		t.Errorf("the machine test:\n%s", out)
	}
}
