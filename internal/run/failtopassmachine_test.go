package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// by makes a run the Builder's named.
func by(builder string) func(rec *ticket.RunRecord, own bool) {
	return func(rec *ticket.RunRecord, _ bool) { rec.Builder = builder }
}

// machineReported is a machine test's report of one command by how it ended.
func machineReported(verdict gate.MachineVerdict, end gate.BaseEnd, mend string) gate.MachineReport {
	return gate.MachineReport{Verdict: verdict, Commands: []gate.BaseCommand{{Line: "make test", End: end, Mend: mend}}}
}

// Due tickets share a machine test where their repository, preset, extra
// variables, and setting of Apple's build tools are the same, whoever built
// them, and a group holds them in the night's order.
func TestDueTicketsAreGroupedByTheMachineTestTheyShare(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	api := m.f.Charter.Builders["api"]
	add := func(name string, change func(b *config.Builder)) {
		b := api
		change(&b)
		m.f.Charter.Builders[name] = b
	}
	add("other", func(b *config.Builder) { b.Remote = "/srv/git/other.git" })
	add("preset", func(b *config.Builder) { b.Policy = "go2" })
	add("apple", func(b *config.Builder) { b.AppleBuildTools = true })
	if err := os.MkdirAll(m.f.Paths.Checkout("proj", "other"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i, builder := range []string{"api", "other", "web", "preset", "apple", "api"} {
		m.merge(i+1, 10*(i+1), by(builder))
	}
	night, err := m.f.Night(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// The gate's spec takes extra variables, and no Builder's table gives any.
	night.Due[5].Look.spec.ExtraEnv = map[string]string{"APP_MODE": "test"}
	var got []string
	folders := map[string]bool{}
	for _, g := range night.Groups() {
		got = append(got, strings.Join(idsOf(g.Tickets), " "))
		folders[g.Share.folder()] = true
	}
	want := []string{nightTicket(1) + " " + nightTicket(3), nightTicket(2), nightTicket(4), nightTicket(5), nightTicket(6)}
	if !slices.Equal(got, want) || len(folders) != len(want) {
		t.Errorf("the groups are %q in %d folders, want %q", got, len(folders), want)
	}
}

// A group's machine test is made on its newest ticket's verified commit, and
// once more on the next newest's where the first did not pass, whatever kept
// it; no third is made. What it came to is a value, beside each report.
func TestAGroupsMachineTestIsMadeOnItsNewestAndOnceMoreOnTheNext(t *testing.T) {
	t.Parallel()
	broken := errors.New("the sandbox is gone")
	passed := machineReported(gate.MachinePassed, gate.BasePassed, "")
	failed := machineReported(gate.MachineFailed, gate.BaseFailed, "")
	unjudged := machineReported(gate.MachineNotJudged, gate.BaseTimedOut, gate.MendChief)
	failed.Notes, failed.Dir = []string{"a test note"}, "/r/test"
	failed.Results = []gate.Result{{Check: "test", Command: "make test", Detail: "test failed"}}
	type result struct {
		rep gate.MachineReport
		err error
	}
	for name, c := range map[string]struct {
		tickets int
		results []result
		stopAt  int
		want    FailToPassMachineEnd
	}{
		"the first passes":              {3, []result{{passed, nil}}, 0, MachineTestPassed},
		"the second passes":             {3, []result{{failed, nil}, {passed, nil}}, 0, MachineTestPassed},
		"the first not judged":          {3, []result{{unjudged, nil}, {passed, nil}}, 0, MachineTestPassed},
		"the first could not begin":     {3, []result{{gate.MachineReport{}, broken}, {passed, nil}}, 0, MachineTestPassed},
		"neither passes":                {3, []result{{failed, nil}, {unjudged, nil}}, 0, MachineTestNone},
		"one ticket's fails":            {1, []result{{failed, nil}}, 0, MachineTestNone},
		"stopped in the first":          {3, []result{{failed, nil}}, 1, MachineTestStopped},
		"stopped as the second passes":  {3, []result{{failed, nil}, {passed, nil}}, 2, MachineTestStopped},
		"stopped before the first test": {3, nil, -1, MachineTestStopped},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMerged(t)
			for n := range c.tickets {
				m.merge(n+1, 10*(n+1), nil)
			}
			night, err := m.f.Night(t.Context())
			groups := night.Groups()
			if err != nil || len(groups) != 1 {
				t.Fatalf("the night gives %d groups, %v", len(groups), err)
			}
			ids := 0
			m.f.newID = func() (string, error) { ids++; return nightRun(100 + ids), nil }
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			if c.stopAt < 0 {
				stop()
			}
			m.onTip = func(context.Context, gate.Spec) (gate.MachineReport, error) {
				if len(m.specs) == c.stopAt {
					stop()
				}
				r := c.results[len(m.specs)-1]
				return r.rep, r.err
			}
			got := m.f.MachineTest(ctx, groups[0])
			if got.End != c.want || len(got.Tests) != len(c.results) || len(m.specs) != len(c.results) {
				t.Fatalf("the machine test came to %+v after %d tests; want %q after %d", got, len(m.specs), c.want, len(c.results))
			}
			for i, try := range got.Tests {
				newest := night.Due[c.tickets-1-i]
				if try.Ticket != newest.Ticket.ID || try.Commit != newest.Look.run.VerifiedCommit || m.specs[i].Collected.Tip != try.Commit {
					t.Errorf("test %d was made on %s's %s, want ticket %s", i+1, try.Ticket, try.Commit, newest.Ticket.ID)
				}
				if !reflect.DeepEqual(try.Report, c.results[i].rep) || !errors.Is(try.Err, c.results[i].err) {
					t.Errorf("test %d gives %+v, %v", i+1, try.Report, try.Err)
				}
				_, err := os.Lstat(m.specs[i].RunDir)
				if passed := c.results[i].rep.Verdict == gate.MachinePassed; passed != errors.Is(err, os.ErrNotExist) || passed != (try.Folder == "") || !passed && (err != nil || try.Folder != m.specs[i].RunDir) {
					t.Errorf("test %d's folder is said as %q: %v", i+1, try.Folder, err)
				}
			}
		})
	}
}

// A machine test runs as a check of its ticket would, in a folder that no
// ticket's try removes and the group's next machine test does, and is held to
// a bound.
func TestAMachineTestRunsAsACheckInAFolderNoTryRemoves(t *testing.T) {
	t.Parallel()
	temp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := newMerged(t)
	api := m.f.Charter.Builders["api"]
	api.AppleBuildTools = true
	m.f.Charter.Builders["api"] = api
	m.f.appleTools = func() (policy.AppleTools, error) { return policy.AppleTools{Temp: temp}, nil }
	m.merge(1, 10, nil)
	night, err := m.f.Night(t.Context())
	if err != nil || len(night.Due) != 1 {
		t.Fatalf("due: %v, %v", idsOf(night.Due), err)
	}
	group := night.Groups()[0]
	bounded := false
	m.onTip = func(ctx context.Context, _ gate.Spec) (gate.MachineReport, error) {
		until, held := ctx.Deadline()
		bounded = held && time.Until(until) <= night.Due[0].Look.Bound
		return machineReported(gate.MachineFailed, gate.BaseFailed, ""), nil
	}
	test := m.f.MachineTest(t.Context(), group)
	spec := m.specs[0]
	if !bounded || spec.Preset.Name != "go" || !spec.Apple.On() || spec.RunID != mergedTry || spec.RunDir != m.f.Paths.FailToPassMachineTest("proj", group.Share.folder(), mergedTry) {
		t.Errorf("bounded: %v; the spec: %+v", bounded, spec)
	}
	m.f.Check(t.Context(), night.Due[0].Ticket)
	if _, err := os.Lstat(filepath.Join(test.Tests[0].Folder, "output.log")); err != nil {
		t.Errorf("after the ticket's try, the machine test's folder: %v", err)
	}
	m.f.newID = func() (string, error) { return mergedRunB, nil }
	m.f.MachineTest(t.Context(), group)
	if _, err := os.Lstat(test.Tests[0].Folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("after the group's next machine test, the first's folder: %v", err)
	}
}
