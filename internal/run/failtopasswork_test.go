package run

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// working is a project whose machine tests pass and whose checks are met, with
// a Builder "other" on a repository of its own, whose tickets are therefore
// another group's than "api"'s.
func working(t *testing.T) *merged {
	t.Helper()
	m := newMerged(t)
	other := m.f.Charter.Builders["api"]
	other.Remote = "/srv/git/other.git"
	m.f.Charter.Builders["other"] = other
	if err := os.MkdirAll(m.f.Paths.Checkout("proj", "other"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.onTip = func(context.Context, gate.Spec) (gate.MachineReport, error) {
		return machineReported(gate.MachinePassed, gate.BasePassed, ""), nil
	}
	return m
}

// work makes one call of night n, and gives what it did as JSON carries it.
func (m *merged) work(ctx context.Context, n int) FailToPassWorked {
	m.t.Helper()
	return throughJSON(m.t, m.f.Work(ctx, aNight(n)))
}

// did holds what a call did to want: its kind, and the end of the work.
func (m *merged) did(got FailToPassWorked, want FailToPassDid, ticket string, end string) {
	m.t.Helper()
	ended := ""
	switch {
	case got.Machine != nil && got.Check != nil:
		m.t.Errorf("one call made a machine test and a check: %+v", got)
	case got.Machine != nil:
		ended = string(got.Machine.End)
	case got.Check != nil:
		ended = string(got.Check.End)
	}
	if got.Did != want || got.Ticket != ticket || ended != end || got.Why != "" {
		m.t.Errorf("the call did %+v, ended as %q; want %q of ticket %q, ended as %q", got, ended, want, ticket, end)
	}
}

// told marks every failed machine test that waits to be told as told, as a
// caller does before its next call, and gives them as they waited.
func (m *merged) told() []FailToPassGroupNight {
	m.t.Helper()
	waited := m.nights().UntoldGroups()
	for _, g := range waited {
		if err := m.f.MachineNoted(g.FailToPassShare); err != nil {
			m.t.Fatal(err)
		}
	}
	return waited
}

// notKnown holds a call to having done nothing because the merged ticket id
// could not be looked at to its end, and to naming no ticket as done.
func (m *merged) notKnown(got FailToPassWorked, id string) {
	m.t.Helper()
	if got.Did != DidNothing || got.Why != HinderedNotKnown || got.Ticket != "" || got.Machine != nil || got.Check != nil {
		m.t.Errorf("with a merged ticket not known now the call did %+v", got)
	}
	testutil.SaysEach(m.t, "the reason", got.Reason, id)
}

// unjudged makes every check end by a cause of the machine's.
func (m *merged) unjudged() {
	m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
		return baseReported(string(gate.BaseNotRun), gate.MendMachine), nil
	}
}

// Each call does one piece of the night's work: the first due ticket's group
// is tested first, and then the tickets are checked in the night's one order,
// whatever group each is of. A ticket that needs no command run has its
// verdict from the first call, by the look that call made.
func TestEachCallDoesOnePieceOfANightsWorkInTheNightsOneOrder(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	m.merge(2, 20, by("other"))
	m.merge(3, 30, nil)
	m.merge(4, 40, nil)
	m.merge(5, 50, headAt("e"))
	m.f.lookOnBase = func(_ context.Context, _ gate.Repo, c vcs.Collected) (gate.BaseLook, error) {
		if c.Branch.Ticket == nightTicket(4) {
			return gate.BaseLook{Skip: gate.SkipNoTestFile}, nil
		}
		return m.look, nil
	}
	reads := map[string]int{}
	m.f.readRun = func(id string) (*ticket.RunRecord, error) { reads[id]++; return m.f.Records.ReadRun(id) }
	const passed, met = string(MachineTestPassed), string(FailToPassMet)
	for i, want := range []struct {
		did    FailToPassDid
		ticket string
		end    string
		on     string
	}{
		{DidMachineTest, "", passed, nightTicket(3)},
		{DidCheck, nightTicket(1), met, nightTicket(1)},
		{DidMachineTest, "", passed, nightTicket(2)},
		{DidCheck, nightTicket(2), met, nightTicket(2)},
		{DidCheck, nightTicket(3), met, nightTicket(3)},
		{DidAll, "", "", ""},
	} {
		m.specs = nil
		m.did(m.work(t.Context(), 1), want.did, want.ticket, want.end)
		if ran := len(m.specs); ran > 1 || (ran == 1) != (want.on != "") || ran == 1 && m.specs[0].Collected.Branch.Ticket != want.on {
			t.Fatalf("call %d ran %d pieces of work, want one on %q", i+1, ran, want.on)
		}
		if i > 0 {
			continue
		}
		if most := slices.Max(slices.Collect(maps.Values(reads))); most != 1 || len(reads) != 5 {
			t.Errorf("a call that checks no due ticket read the run records %v, want each once", reads)
		}
		for n, want := range map[int]FailToPassEnd{4: FailToPassSkipped, 5: FailToPassNotJudged} {
			if v, err := ReadFailToPassVerdict(m.f.Paths, "proj", nightTicket(n)); err != nil || v == nil || v.Verdict != want {
				t.Errorf("after the first call ticket %d's file holds %+v, %v, want %q", n, v, err, want)
			}
		}
	}
}

// A group whose machine test failed waits for the next night, the others going
// on, and a ticket that the night is counted for is not tried again that night
// and is the next.
func TestAFailedGroupAndATriedTicketWaitForTheNextNight(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, by("other"))
	m.merge(2, 20, nil)
	m.merge(3, 30, nil)
	broken := true
	m.onTip = func(_ context.Context, spec gate.Spec) (gate.MachineReport, error) {
		if broken && spec.Repo.(vcs.BuilderRepo).Builder == "other" {
			return machineReported(gate.MachineFailed, gate.BaseFailed, ""), nil
		}
		return machineReported(gate.MachinePassed, gate.BasePassed, ""), nil
	}
	m.unjudged()
	const none, passed, machine = string(MachineTestNone), string(MachineTestPassed), string(FailToPassMachine)
	m.did(m.work(t.Context(), 1), DidMachineTest, "", none)
	m.told()
	m.did(m.work(t.Context(), 1), DidMachineTest, "", passed)
	m.did(m.work(t.Context(), 1), DidCheck, nightTicket(2), machine)
	m.did(m.work(t.Context(), 1), DidCheck, nightTicket(3), machine)
	m.did(m.work(t.Context(), 1), DidAll, "", "")
	broken = false
	m.did(m.work(t.Context(), 2), DidMachineTest, "", passed)
	m.did(m.work(t.Context(), 2), DidCheck, nightTicket(1), machine)
	m.did(m.work(t.Context(), 2), DidMachineTest, "", passed)
	m.did(m.work(t.Context(), 2), DidCheck, nightTicket(2), machine)
}

// While a failed machine test waits to be told no call begins anything, though
// another group's work waits or the next night has begun, and what waits stays
// as it is. Once it was told the work goes on.
func TestNoCallBeginsAnythingWhileAFailedMachineTestWaitsToBeTold(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	m.merge(2, 20, by("other"))
	passes := m.onTip
	m.onTip = func(context.Context, gate.Spec) (gate.MachineReport, error) {
		return machineReported(gate.MachineFailed, gate.BaseFailed, ""), nil
	}
	m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestNone))
	waits := m.nights()
	m.specs, m.onTip = nil, passes
	for _, night := range []int{1, 2} {
		m.did(m.work(t.Context(), night), DidSettle, "", "")
		if got := m.nights(); len(m.specs) != 0 || len(got.UntoldGroups()) != 1 || !reflect.DeepEqual(got, waits) {
			t.Errorf("a call of night %d ran %d commands and left %+v", night, len(m.specs), got)
		}
	}
	m.told()
	m.did(m.work(t.Context(), 2), DidMachineTest, "", string(MachineTestPassed))
}

// A stop by the caller ends the commands and counts for nothing, wherever it
// comes: the same night makes the test again, and checks the ticket again.
func TestAStopByTheCallerCountsForNothing(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	stopping := func(call func(ctx context.Context) FailToPassWorked, during func(stop func())) {
		t.Helper()
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		during(stop)
		m.did(call(ctx), DidStop, "", "")
	}
	call := func(ctx context.Context) FailToPassWorked { return m.work(ctx, 1) }

	stopping(call, func(stop func()) { stop() })
	if _, err := os.Lstat(m.f.Paths.FailToPassNights("proj")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stopped before its look, the call began a night: %v", err)
	}

	passes := m.onTip
	stopping(call, func(stop func()) {
		m.onTip = func(ctx context.Context, _ gate.Spec) (gate.MachineReport, error) {
			stop()
			<-ctx.Done()
			return machineReported(gate.MachineNotJudged, gate.BaseUnjudged, gate.MendMachine), nil
		}
	})
	if n := m.nights(); len(n.Groups) != 0 {
		t.Errorf("a stopped machine test is kept: %+v", n)
	}
	m.onTip = passes
	m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))

	met := m.onRun
	stopping(call, func(stop func()) {
		m.onRun = func(ctx context.Context, _ gate.Spec) (gate.BaseReport, error) {
			stop()
			<-ctx.Done()
			return baseReported(string(gate.BaseUnjudged), gate.MendMachine), nil
		}
	})
	if n := m.nights(); len(n.Tickets) != 0 {
		t.Errorf("a stopped check is counted: %+v", n)
	}
	m.onRun = met
	m.did(m.work(t.Context(), 1), DidCheck, nightTicket(1), string(FailToPassMet))
}

func TestACallerStopDuringTheLookOrBetweenVerdictsStopsTheNight(t *testing.T) {
	t.Parallel()
	for _, duringLook := range []bool{true, false} {
		m := working(t)
		m.merge(1, 10, headAt("e"))
		m.merge(2, 20, headAt("e"))
		ctx, stop := context.WithCancel(t.Context())
		if duringLook {
			m.f.readRun = func(id string) (*ticket.RunRecord, error) {
				stop()
				return m.f.Records.ReadRun(id)
			}
		} else {
			m.f.now = func() time.Time {
				if _, err := os.Stat(m.f.Paths.FailToPassVerdict("proj", nightTicket(1))); err == nil {
					stop()
				}
				return aNight(1)
			}
		}
		got := m.work(ctx, 1)
		stop()
		m.did(got, DidStop, "", "")
		for i := 1; i <= 2; i++ {
			v, err := ReadFailToPassVerdict(m.f.Paths, "proj", nightTicket(i))
			if err != nil || (v != nil) != (!duringLook && i == 1) {
				t.Errorf("stop during look %t left ticket %d with %+v, %v", duringLook, i, v, err)
			}
		}
	}
}

func TestTheMachineTestStartsAfterTheUnrunVerdictIsOnDisk(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, headAt("e"))
	m.merge(2, 20, nil)
	m.onTip = func(context.Context, gate.Spec) (gate.MachineReport, error) {
		if v, err := ReadFailToPassVerdict(m.f.Paths, "proj", nightTicket(1)); err != nil || v == nil || v.Cannot != CannotNoRunMade {
			t.Errorf("as the test began got %+v, %v", v, err)
		}
		return machineReported(gate.MachinePassed, gate.BasePassed, ""), nil
	}
	m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
}

func TestACheckSettledSeveralNightsLaterCountsForItsOriginalNight(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
	m.killed(1)
	m.did(m.work(t.Context(), 6), DidMachineTest, "", string(MachineTestPassed))
	if n := m.nights(); n.Night != "2026-12-06" || !slices.Equal(n.Tickets[nightTicket(1)], []string{"2026-12-01"}) {
		t.Errorf("after the gap got %+v", n)
	}
}

func TestWorkRedactsSecretsFromItsReason(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.f.Paths.Root = filepath.Join(m.f.Paths.Root, "tokenValue")
	m.f.Redact = strings.NewReplacer("tokenValue", "hidden").Replace
	m.plant(m.f.Paths.FailToPassNights("proj"), "{")
	got := m.work(t.Context(), 1)
	if got.Why != HinderedFiles || strings.Contains(got.Reason, "tokenValue") || !strings.Contains(got.Reason, "hidden") {
		t.Errorf("got %+v", got)
	}
}

// The look at all the merged tickets is held to a limit of its own, past which
// the call says so, and counts and begins nothing.
func TestALookPastItsLimitIsSaidAndCountsNothing(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	m.merge(2, 20, headAt("e"))
	var until time.Time
	m.f.lookOnBase = func(ctx context.Context, _ gate.Repo, _ vcs.Collected) (gate.BaseLook, error) {
		until, _ = ctx.Deadline()
		return m.look, nil
	}
	// One ticket's own limit is the shorter, so the whole look's shows only
	// where it is made shorter still.
	if m.f.Work(t.Context(), aNight(1)); nightLimit != 10*time.Minute || time.Until(until) > lookLimit {
		t.Errorf("the look at a ticket ends in %s", time.Until(until))
	}

	m = working(t)
	m.merge(1, 10, nil)
	m.merge(2, 20, headAt("e"))
	m.f.nightLimit = 50 * time.Millisecond
	m.f.lookOnBase = func(ctx context.Context, _ gate.Repo, _ vcs.Collected) (gate.BaseLook, error) {
		<-ctx.Done()
		return gate.BaseLook{}, ctx.Err()
	}
	got := m.work(t.Context(), 1)
	if got.Did != DidNothing || got.Why != HinderedLate || got.Reason == "" {
		t.Errorf("the call did %+v, want it too late", got)
	}
	if _, err := os.Lstat(m.f.Paths.FailToPass("proj")); !errors.Is(err, os.ErrNotExist) || len(m.specs) != 0 {
		t.Errorf("the late call wrote something (%v), or ran %d", err, len(m.specs))
	}
}

// A call that cannot do its work says why as a value, and runs nothing.
func TestACallThatCannotWorkSaysWhy(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		plant func(m *merged)
		want  FailToPassHindrance
	}{
		"the records cannot be listed": {func(m *merged) {
			if err := os.RemoveAll(m.f.Records.Runs()); err != nil {
				m.t.Fatal(err)
			}
			m.plant(m.f.Records.Runs(), "no folder")
		}, HinderedRecords},
		"the file of the nights cannot be read": {func(m *merged) { m.plant(m.f.Paths.FailToPassNights("proj"), "{") }, HinderedFiles},
		"the CI lanes cannot be made":           {func(m *merged) { m.plant(m.f.Paths.CILanes(), "no folder") }, HinderedLanes},
		"a CI lane cannot be looked at":         {func(m *merged) { m.plant(filepath.Join(m.f.Paths.CILane(1), "in the way"), "") }, HinderedLanes},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := working(t)
			m.merge(1, 10, nil)
			c.plant(m)
			if got := m.work(t.Context(), 1); got.Did != DidNothing || got.Why != c.want || got.Reason == "" || len(m.specs) != 0 {
				t.Errorf("the call did %+v and ran %d, want it hindered by %q", got, len(m.specs), c.want)
			}
		})
	}
}

// A piece of work whose end cannot be kept is said as that, beside its end.
func TestAnEndThatCannotBeKeptIsSaidBesideTheEnd(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
	m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
		m.plant(m.f.Paths.FailToPassNights("proj"), "{")
		return baseReported(string(gate.BaseNotRun), gate.MendMachine), nil
	}
	if got := m.work(t.Context(), 1); got.Did != DidNothing || got.Why != HinderedFiles || got.Reason == "" || got.Check == nil || got.Check.End != FailToPassMachine || got.Ticket != nightTicket(1) {
		t.Errorf("the call did %+v", got)
	}
}

func TestAnUnwrittenVerdictPreventsDidAllButAllowsOtherWork(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, headAt("e"))
	m.f.verdictLimit = 1
	if got := m.work(t.Context(), 1); got.Did != DidNothing || got.Why != HinderedFiles || got.Reason == "" {
		t.Errorf("with a verdict still owed got %+v", got)
	}
	m.merge(2, 20, nil)
	m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
	if v, err := ReadFailToPassVerdict(m.f.Paths, "proj", nightTicket(1)); err != nil || v != nil {
		t.Errorf("with the write refused got %+v, %v", v, err)
	}
	m.f.verdictLimit = 0
	m.did(m.work(t.Context(), 1), DidCheck, nightTicket(2), string(FailToPassMet))
	m.did(m.work(t.Context(), 1), DidAll, "", "")
	if v, err := ReadFailToPassVerdict(m.f.Paths, "proj", nightTicket(1)); err != nil || v == nil || v.Cannot != CannotNoRunMade {
		t.Errorf("after retry got %+v, %v", v, err)
	}
}

// A verdict that needs no command run and cannot be kept, a record that cannot
// be read, and a ticket not known now are each warned of, and keep no other
// ticket from its work.
func TestWhatOneTicketLacksIsWarnedOfAndHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, headAt("e"))
	m.merge(2, 20, nil)
	m.merge(3, 30, nil)
	m.plant(m.f.Records.TicketPath("record\ntokenValue"), "{")
	m.f.Redact = strings.NewReplacer("tokenValue", "hidden", m.f.Paths.Root, "/masked").Replace
	m.f.lookOnBase = func(_ context.Context, _ gate.Repo, c vcs.Collected) (gate.BaseLook, error) {
		if c.Branch.Ticket == nightTicket(3) {
			return gate.BaseLook{}, errors.New("git tokenValue\n" + strings.Repeat("x", 300))
		}
		// The first ticket's look found no verdict; its file's place is taken now.
		m.plant(filepath.Join(m.f.Paths.FailToPassVerdict("proj", nightTicket(1)), "in the way"), "")
		return m.look, nil
	}
	var warned []string
	m.f.Warn = func(format string, args ...any) { warned = append(warned, fmt.Sprintf(format, args...)) }
	m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
	if len(warned) != 3 {
		t.Fatalf("want three warnings, got %q", warned)
	}
	for i, facts := range [][]string{
		{"tickets/record hidden.json", "cannot be read"},
		{nightTicket(3), "not known", "git hidden", "..."},
		{nightTicket(1), "verdict", "/masked/"},
	} {
		line := warned[i]
		if strings.ContainsAny(line, "\r\n") || strings.Contains(line, "tokenValue") || strings.Contains(line, strings.Repeat("x", toldRunes)) {
			t.Errorf("unsafe warning %q", line)
		}
		for _, fact := range facts {
			if !strings.Contains(line, fact) {
				t.Errorf("warning %q lacks %q", line, fact)
			}
		}
	}
}
