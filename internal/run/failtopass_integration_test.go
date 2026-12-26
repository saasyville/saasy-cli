//go:build integration

package run

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// testsPassed stands for a gate whose test command passed: the base names one,
// which the real gate would run in the sandbox.
type testsPassed struct{}

func (testsPassed) Run(context.Context, gate.Spec) (gate.Report, error) {
	return gate.Report{Passed: true, Results: []gate.Result{{Check: gate.CheckTest, Passed: true}}}, nil
}

// checkedOut makes the real checkout and reads the base's commands. It stands
// in for their execution, failing the test and passing the tier.
type checkedOut struct{ files map[string]string }

func (c *checkedOut) RunOnBase(ctx context.Context, spec gate.Spec) (gate.BaseReport, error) {
	dir := filepath.Join(spec.RunDir, "checkout")
	base := spec.Collected.Branch.Base
	settings, err := gate.ReadTesting(ctx, spec.Repo, base)
	if err != nil {
		return gate.BaseReport{}, err
	}
	rep := gate.BaseReport{Verdict: gate.BaseMet, LaidOver: []string{"thing_test.sh"}}
	if err := spec.Repo.Snapshot(ctx, spec.Collected, base, dir, rep.LaidOver); err != nil {
		return gate.BaseReport{}, err
	}
	for _, name := range []string{"thing_test.sh", "thing.txt"} {
		raw, _ := os.ReadFile(filepath.Join(dir, name))
		c.files[name] = string(raw)
	}
	for _, cmd := range settings.Testing.Commands() {
		end := gate.BasePassed
		if cmd.Check == gate.CheckTest {
			end = gate.BaseFailed
		}
		rep.Commands = append(rep.Commands, gate.BaseCommand{Line: cmd.Line, End: end})
	}
	return rep, nil
}

// MachineTest makes the real checkout of the verified commit and passes both
// commands there.
func (c *checkedOut) MachineTest(ctx context.Context, spec gate.Spec) (gate.MachineReport, error) {
	dir := filepath.Join(spec.RunDir, "checkout")
	if err := spec.Repo.Snapshot(ctx, spec.Collected, spec.Collected.Tip, dir, nil); err != nil {
		return gate.MachineReport{}, err
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "thing.txt"))
	c.files["thing.txt"] = string(raw)
	return gate.MachineReport{Verdict: gate.MachinePassed, Commands: []gate.BaseCommand{{Line: "sh thing_test.sh", End: gate.BasePassed}, {Line: "sh tier.sh", End: gate.BasePassed}}}, nil
}

// A night over a real repository gives its merged ticket as due, tests the
// machine on the ticket's own commit, with its change, and takes the ticket
// as judged once it was checked.
func TestANightTestsTheMachineOnTheMergedTicketsOwnCommit(t *testing.T) {
	t.Parallel()
	_, f, tk, _ := mergedRun(t)
	ran := &checkedOut{files: map[string]string{}}
	f.Gate = ran
	night, err := f.Night(t.Context())
	groups := night.Groups()
	if err != nil || len(groups) != 1 || !slices.Equal(idsOf(groups[0].Tickets), []string{tk.ID}) {
		t.Fatalf("the night gives %+v, %v", night, err)
	}
	if got := f.MachineTest(t.Context(), groups[0]); got.End != MachineTestPassed || len(got.Tests) != 1 || ran.files["thing.txt"] == "" {
		t.Fatalf("the machine test came to %+v over %q", got, ran.files)
	}
	if got := f.Check(t.Context(), night.Due[0].Ticket); got.End != FailToPassMet {
		t.Fatalf("the check ended as %q, %v", got.End, got.Err)
	}
	if night, err := f.Night(t.Context()); err != nil || len(night.Due) != 0 || !slices.Equal(idsOf(night.Judged), []string{tk.ID}) {
		t.Errorf("after the check the night gives %+v, %v", night, err)
	}
}

// mergedRun runs a ticket whose base names a test command and a tier, its gate
// a stand-in that passes, and writes its merge into the records as the
// daemon's poll does.
func mergedRun(t *testing.T) (*scratch, *FailToPass, *ticket.Ticket, Result) {
	t.Helper()
	s := newScratch(t, map[string]string{gate.File: "test = \"sh thing_test.sh\"\ntest_tiers = [\"sh tier.sh\"]\ntest_files = [\"*_test.sh\"]\n"})
	s.driver.Gate = testsPassed{}
	work := s.session.work
	s.session.work = func(spec runner.RunSpec) {
		builderCommit(t, spec, "thing_test.sh", "grep -q thing thing.txt\n")
		work(spec)
	}
	tk := s.ticket(goodBody)
	res, err := s.driver.Run(s.ctx, tk.ID)
	if err != nil || res.Status != ticket.StatusInReview {
		t.Fatalf("the run: %+v, %v", res, err)
	}
	rec, err := s.svc.Store.ReadRun(res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Status, rec.MergedCommit, rec.MergedHead = ticket.StatusDone, strings.Repeat("f", 40), rec.VerifiedCommit
	if err := s.svc.Store.WriteRun(rec); err != nil {
		t.Fatal(err)
	}
	return s, &FailToPass{Paths: s.p, Config: s.driver.Config, Charter: s.driver.Charter, Records: s.svc.Store, Machine: s.svc.Machine}, s.read(tk.ID), res
}

// A merged ticket's run is checked over its real repository, through the
// daemon's checkout: its tests are laid over the code from before its change.
// The refs of origin, the checkout, and the records stand as they did, so
// nothing was pushed, the files of the last two too, and the host is asked
// nothing.
func TestAMergedTicketIsCheckedOverItsRealRepository(t *testing.T) {
	t.Parallel()
	s, f, tk, res := mergedRun(t)
	stands := func() string {
		var out strings.Builder
		for _, dir := range []string{s.remote, s.p.Checkout("proj", checkoutOf(f.Charter.Builders["api"])), s.p.Records("proj")} {
			out.WriteString(testutil.GitOut(t, dir, "for-each-ref") + "\n" + testutil.GitOut(t, dir, "rev-parse", "HEAD") + "\n")
		}
		for _, dir := range []string{s.p.Checkout("proj", checkoutOf(f.Charter.Builders["api"])), s.p.Records("proj")} {
			out.WriteString(testutil.GitOut(t, dir, "status", "--porcelain") + "\n")
		}
		return out.String()
	}
	before, asked := stands(), len(s.host.given)

	look := f.Look(t.Context(), tk)
	if look.Answer != FailToPassDue || look.Commands != 2 {
		t.Fatalf("the look answers %+v, %v; want it due with two commands", look, look.Err)
	}
	ran := &checkedOut{files: map[string]string{}}
	f.Gate = ran
	got := f.Check(t.Context(), tk)
	if got.End != FailToPassMet || got.Verdict == nil || got.Verdict.Run != res.RunID || len(got.Verdict.Commands) != look.Commands {
		t.Fatalf("the check ended as %q, %v: %+v", got.End, got.Err, got.Verdict)
	}
	kept, err := ReadFailToPassVerdict(f.Paths, f.Charter.Project, tk.ID)
	want := []FailToPassCommand{{Line: "sh thing_test.sh", End: gate.BaseFailed}, {Line: "sh tier.sh", End: gate.BasePassed}}
	if err != nil || kept == nil || !slices.Equal(kept.Commands, want) || !slices.Equal(kept.LaidOver, []string{"thing_test.sh"}) {
		t.Errorf("the verdict's file holds %+v, %v, want %v over thing_test.sh", kept, err, want)
	}
	if !strings.Contains(ran.files["thing_test.sh"], "grep") || ran.files["thing.txt"] != "" {
		t.Errorf("the checkout of the base held %q", ran.files)
	}
	if after := stands(); after != before || len(s.host.given) != asked {
		t.Errorf("the check changed a repository, or asked the host %d times:\n%s\nwas:\n%s", len(s.host.given)-asked, after, before)
	}
	if again := f.Look(t.Context(), tk); again.Answer != FailToPassJudged {
		t.Errorf("a look after the verdict answers %q, %v", again.Answer, again.Err)
	}
}

// A run that went on with a branch another Builder opened is judged as its own
// is; and once a later run of the ticket cleared the branch's verified commit,
// nothing can judge it here.
func TestAMergedTicketsBranchIsReadWhoeverOpenedItWhileItsCommitIsHeld(t *testing.T) {
	t.Parallel()
	s, f, tk, res := mergedRun(t)
	s.onOneRepository()
	f.Charter = s.driver.Charter
	rewriteKept(t, s, res.RunID, func(rec *ticket.RunRecord) { rec.Builder = "web" })
	if look := f.Look(t.Context(), tk); look.Answer != FailToPassDue || look.run.Builder != "web" || !strings.HasPrefix(look.run.Branch, "agent/api/") {
		t.Fatalf("the look answers %q, %q, %v by %+v", look.Answer, look.Cannot, look.Err, look.run)
	}
	testutil.Git(t, s.p.Checkout("proj", checkoutOf(f.Charter.Builders["api"])), "update-ref", "-d", "refs/saasy/verified/"+res.Branch)
	if look := f.Look(t.Context(), tk); look.Answer != FailToPassCannotJudge || look.Cannot != CannotNotHeld {
		t.Errorf("with the commit no longer held, the look answers %q, %q, %v", look.Answer, look.Cannot, look.Err)
	}
}
