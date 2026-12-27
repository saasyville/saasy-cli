package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/saasyville/saasy-cli/internal/codehost"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// On the code from before a change a failing test is the good result, so a
// machine whose tools or cache broke would have every check met, with nobody
// told. A machine test shows it first: the test commands on a merged ticket's
// own commit, where the gate saw them pass.

// FailToPassShare is what tickets have in common that one machine test stands
// for: what the gate's stages take from the repository and the Builder.
type FailToPassShare struct {
	// Repository is the host, owner and name, or just the name for a
	// different remote. In that case RemoteKey distinguishes namesakes
	// without storing a remote that may include credentials.
	RemoteKey  string            `json:"remote_key,omitempty"`
	Repository string            `json:"repository"`
	Preset     string            `json:"preset"`
	ExtraEnv   map[string]string `json:"extra_env,omitempty"`
	// AppleBuildTools is whether the Builder's stages open the folders of
	// Apple's build tools.
	AppleBuildTools bool `json:"apple_build_tools,omitempty"`
}

// is tells whether s and o are one group's.
func (s FailToPassShare) is(o FailToPassShare) bool {
	return s.RemoteKey == o.RemoteKey && s.Repository == o.Repository && s.Preset == o.Preset && s.AppleBuildTools == o.AppleBuildTools && maps.Equal(s.ExtraEnv, o.ExtraEnv)
}

// folder names the group's folder of machine tests: the same for the same
// group each night, and short, since a stage's paths are made under it.
func (s FailToPassShare) folder() string {
	raw, err := json.Marshal(s)
	if err != nil {
		// Strings, a map of them, and a bool: none can fail.
		panic(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:6])
}

// share is what a due ticket's look says it has in common with others.
func (l FailToPassLook) share() FailToPassShare {
	remote := l.builder.Remote
	share := FailToPassShare{Repository: vcs.RepoKey(remote), Preset: l.builder.Policy, ExtraEnv: l.spec.ExtraEnv, AppleBuildTools: l.builder.AppleBuildTools}
	if _, err := codehost.ParseRemote(remote); err != nil {
		key := sha256.Sum256([]byte(share.Repository))
		share.RemoteKey = hex.EncodeToString(key[:])
		share.Repository = checkoutOf(l.builder)
	}
	return share
}

// FailToPassGroup is due tickets that share one machine test, in the night's
// order, so that the last is the newest.
type FailToPassGroup struct {
	Share   FailToPassShare
	Tickets []FailToPassTicket
}

// Groups are the due tickets by the machine test they share, in the order of
// each group's oldest.
func (n FailToPassNight) Groups() []FailToPassGroup {
	var groups []FailToPassGroup
	for _, t := range n.Due {
		share := t.Look.share()
		i := slices.IndexFunc(groups, func(g FailToPassGroup) bool { return g.Share.is(share) })
		if i < 0 {
			i, groups = len(groups), append(groups, FailToPassGroup{Share: share})
		}
		groups[i].Tickets = append(groups[i].Tickets, t)
	}
	return groups
}

// FailToPassMachineEnd is what a group's machine test came to.
type FailToPassMachineEnd string

const (
	// MachineTestPassed is a test that passed: the group's tickets may be
	// checked.
	MachineTestPassed FailToPassMachineEnd = "passed"
	// MachineTestNone is no test that passed: the group's tickets wait.
	MachineTestNone FailToPassMachineEnd = "none passed"
	// MachineTestStopped is a stop by the caller before either was known.
	MachineTestStopped FailToPassMachineEnd = "stopped by the caller"
)

// FailToPassMachineTest is what a group's machine test came to, with the tests
// that were made in order, up to two. A stop may leave none.
type FailToPassMachineTest struct {
	End   FailToPassMachineEnd
	Tests []FailToPassMachineTry
}

// FailToPassMachineTry is one test of the machine, on a ticket's verified
// commit.
type FailToPassMachineTry struct {
	Ticket string
	Commit string
	Report gate.MachineReport
	// Folder is the test's folder, kept for a person to read until the group's
	// next machine test. A pass clears it only if removal succeeds.
	Folder string
	// Err is why the test could not begin.
	Err error
}

// machineTests is how many of a group's tickets a machine test is made on, the
// newest first: a second, since the first's own tests may be what fails.
const machineTests = 2

// MachineTest makes the machine test of a group: on its newest ticket's
// verified commit and, where that does not pass, once more on the next
// newest's. Each is held to the bound of a check of as many commands, whose
// stages are the same.
func (f *FailToPass) MachineTest(ctx context.Context, group FailToPassGroup) FailToPassMachineTest {
	out, _ := f.machineTest(ctx, group, nil)
	return out
}

// tested are the group's tickets that a machine test may be made on, in the
// order it takes them.
func (g FailToPassGroup) tested() []FailToPassTicket {
	newest := slices.Clone(g.Tickets[max(0, len(g.Tickets)-machineTests):])
	slices.Reverse(newest)
	return newest
}

// Before each try, begins can keep the ticket and any earlier failures.
func (f *FailToPass) machineTest(ctx context.Context, group FailToPassGroup, begins func(FailToPassTicket, []FailToPassMachineTry) error) (FailToPassMachineTest, error) {
	out := FailToPassMachineTest{End: MachineTestNone}
	tests := f.Paths.FailToPassMachineTests(f.Charter.Project, group.Share.folder())
	for i, t := range group.tested() {
		if ctx.Err() != nil {
			out.End = MachineTestStopped
			return out, nil
		}
		if begins != nil {
			if err := begins(t, out.Tests); err != nil {
				return out, err
			}
		}
		if i == 0 {
			if err := safefs.RemoveTree(tests); err != nil {
				f.warn("the folder of an earlier machine test was not removed whole, and is still under %s: %v", tests, err)
			}
		}
		try := f.machineTry(ctx, group.Share, t, begins != nil)
		out.Tests = append(out.Tests, try)
		switch {
		case ctx.Err() != nil:
			// Whatever the test said: a stop makes a command fail as a fault does.
			out.End = MachineTestStopped
			return out, nil
		case try.Err == nil && try.Report.Verdict == gate.MachinePassed:
			out.End = MachineTestPassed
			return out, nil
		}
	}
	return out, nil
}

// machineTry makes one test of the machine on due ticket t's verified commit.
func (f *FailToPass) machineTry(ctx context.Context, share FailToPassShare, t FailToPassTicket, marked bool) FailToPassMachineTry {
	try := FailToPassMachineTry{Ticket: t.Ticket.ID, Commit: t.Look.spec.Collected.Tip}
	spec, err := f.ready(t.Look)
	if err != nil {
		try.Err = err
		return try
	}
	spec.RunDir = f.Paths.FailToPassMachineTest(f.Charter.Project, share.folder(), spec.RunID)
	if marked {
		if try.Err = f.markPrepared(WorkMachineTest, spec.RunID, nil); try.Err != nil {
			return try
		}
	}
	if try.Err = os.MkdirAll(spec.RunDir, 0o700); try.Err != nil {
		return try
	}
	try.Folder = spec.RunDir
	testCtx, stop := context.WithDeadline(ctx, time.Now().Add(t.Look.Bound))
	defer stop()
	try.Report, try.Err = f.Gate.MachineTest(testCtx, spec)
	if try.Err == nil && try.Report.Verdict == gate.MachinePassed {
		if err := safefs.RemoveTree(spec.RunDir); err != nil {
			f.warn("the folder of a machine test that passed was not removed whole, and is still at %s: %v", spec.RunDir, err)
		} else {
			try.Folder = ""
		}
	}
	return try
}
