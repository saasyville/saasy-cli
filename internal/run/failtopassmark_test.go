package run

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// processGone stands for the end of a call's process: raised in the middle of
// a piece of work, it skips the rest of the call except deferred cleanup.
type processGone struct{}

// killed makes a call of night n whose process ends while its commands run.
func (m *merged) killed(n int) {
	m.t.Helper()
	onRun, onTip := m.onRun, m.onTip
	m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) { panic(processGone{}) }
	m.onTip = func(context.Context, gate.Spec) (gate.MachineReport, error) { panic(processGone{}) }
	m.untilKilled(n)
	m.onRun, m.onTip = onRun, onTip
}

func (m *merged) untilKilled(n int) {
	m.t.Helper()
	defer func() {
		if _, gone := recover().(processGone); !gone {
			m.t.Fatal("the call ended before it could be killed")
		}
	}()
	m.f.Work(m.t.Context(), aNight(n))
}

// at makes the check's clock stand at hour h of December's day n.
func (m *merged) at(n, h int) time.Time {
	at := time.Date(2026, 12, n, h, 0, 0, 0, time.UTC)
	m.f.now = func() time.Time { return at }
	return at
}

// While a piece of work goes on, the file of the nights says which it is, on
// which ticket and commit, and since when: a machine test's second try by its
// own ticket. Once its end is kept, whatever it was, nothing goes on.
func TestThePieceOfWorkThatGoesOnIsKeptUntilItsEndIs(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	m.merge(2, 20, nil)
	began := m.at(2, 3)
	var marks []FailToPassMark
	note := func() {
		if w := m.nights().Working; w != nil {
			marks = append(marks, *w)
		}
	}
	m.onTip = func(context.Context, gate.Spec) (gate.MachineReport, error) {
		if note(); len(marks) == 1 {
			return machineReported(gate.MachineFailed, gate.BaseFailed, ""), nil
		}
		return machineReported(gate.MachinePassed, gate.BasePassed, ""), nil
	}
	m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
		if note(); len(marks) == 3 {
			return baseReported(string(gate.BaseNotRun), gate.MendMachine), nil
		}
		return baseReported(string(gate.BaseFailed), ""), nil
	}
	for i := range 3 {
		if got := m.work(t.Context(), 1); got.Why != "" {
			t.Fatalf("call %d: %+v", i+1, got)
		}
		if w := m.nights().Working; w != nil {
			t.Errorf("after call %d the file says that %+v goes on", i+1, w)
		}
	}
	share := m.nights().Groups[0].FailToPassShare
	one, two := strings.Repeat("1", 40), strings.Repeat("2", 40)
	want := []FailToPassMark{
		{Work: WorkMachineTest, Ticket: nightTicket(2), Commit: two, Share: &share, BeganAt: began, TestID: mergedTry},
		{Work: WorkMachineTest, Ticket: nightTicket(1), Commit: one, Share: &share, BeganAt: began, TestID: mergedTry, Earlier: []FailToPassFailure{{
			Ticket: nightTicket(2), Commit: two, Folder: m.specs[0].RunDir,
			Commands: []FailToPassCommand{{Line: "make test", End: gate.BaseFailed}},
		}}},
		{Work: WorkCheck, Ticket: nightTicket(1), Commit: one, BeganAt: began},
		{Work: WorkCheck, Ticket: nightTicket(2), Commit: two, BeganAt: began},
	}
	if !reflect.DeepEqual(marks, want) {
		t.Errorf("the pieces of work were kept as %+v, want %+v", marks, want)
	}
}

// A check whose process was killed counts for its own night, whether the next
// call comes in that night or in the next, and at the third such night the
// ticket has its verdict, by the start of the check that was killed.
func TestAKilledCheckCountsForItsNightAndTheThirdGivesTheVerdict(t *testing.T) {
	t.Parallel()
	for name, sameNight := range map[string]bool{"the next call in the same night": true, "the next call in the next night": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := working(t)
			m.merge(1, 10, nil)
			id, days := nightTicket(1), []string{"2026-12-01", "2026-12-02", "2026-12-03"}
			var began time.Time
			for n := 1; n <= 3; n++ {
				// In the next night's case, this call settles the last one's check.
				m.did(m.work(t.Context(), n), DidMachineTest, "", string(MachineTestPassed))
				if got := m.nights(); got.Working != nil || !slices.Equal(got.Tickets[id], days[:n-1]) {
					t.Errorf("as night %d begins the nights hold %+v", n, got)
				}
				began = m.at(n+1, 3)
				m.killed(n)
				m.at(n+1, 5)
				if w := m.nights().Working; w == nil || w.Work != WorkCheck {
					t.Fatalf("the killed check left %+v", w)
				}
				if sameNight || n == 3 {
					next := n
					if !sameNight {
						next++
					}
					// Its night is counted, or its verdict given: nothing is run.
					m.specs = nil
					m.did(m.work(t.Context(), next), DidAll, "", "")
					if len(m.specs) != 0 {
						t.Errorf("after night %d's killed check the ticket was tried again", n)
					}
				}
				if sameNight && n < 3 {
					if got := m.nights(); got.Working != nil || !slices.Equal(got.Tickets[id], days[:n]) {
						t.Errorf("after night %d's killed check the nights hold %+v", n, got)
					}
				}
			}
			v, err := ReadFailToPassVerdict(m.f.Paths, "proj", id)
			if err != nil || v == nil || v.Verdict != FailToPassNotJudged || v.Cannot != CannotMachine || !v.BeganAt.Equal(began) || !strings.Contains(v.Reason, "process ended") {
				t.Errorf("the third killed check gave %+v, %v", v, err)
			}
			if n := m.nights(); len(n.Tickets) != 0 || n.Working != nil {
				t.Errorf("with its verdict given, the nights hold %+v", n)
			}
		})
	}
}

func TestAKilledLastCheckNamesOnlyTheBuildToolsOpeningsOfItsStages(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"on", "off", "before stages"} {
		m, due := thirdNight(t)
		api := m.f.Charter.Builders["api"]
		api.AppleBuildTools = when != "off"
		m.f.Charter.Builders["api"] = api
		due.Look.builder = api
		m.begin(3, due, MachineTestPassed)
		tools := policy.AppleTools{Temp: t.TempDir()}
		m.f.appleTools = func() (policy.AppleTools, error) { return tools, nil }
		if when == "before stages" {
			m.f.newID = func() (string, error) { panic(processGone{}) }
		}
		m.killed(3)
		m.did(m.work(t.Context(), 3), DidAll, "", "")
		v, err := ReadFailToPassVerdict(m.f.Paths, "proj", due.Ticket.ID)
		var want []string
		if when == "on" {
			want = tools.Openings()
		}
		if err != nil || v == nil || v.Cannot != CannotMachine || !slices.Equal(v.AppleBuildTools, want) ||
			strings.Contains(v.Untold(due.Ticket, nil).Comment, "apple_build_tools") != (when == "on") {
			t.Errorf("%s gave %+v, %v, want openings %v", when, v, err, want)
		}
	}
}

func TestInterruptedWorkNamesItsOutputOrRemovesMetTries(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"machine", "last check", "met"} {
		m, due := thirdNight(t)
		id := due.Ticket.ID
		tries := m.f.Paths.FailToPassTries("proj", id)
		if kind == "machine" {
			// By a path longer than what is told of a name: the file keeps it whole.
			long := filepath.Join(t.TempDir(), strings.Repeat("d", toldRunes+1))
			if err := os.Symlink(m.f.Paths.Root, long); err != nil {
				t.Fatal(err)
			}
			m.f.Paths.Root = long
			m.killed(4)
			m.did(m.work(t.Context(), 4), DidSettle, "", "")
			failed := m.told()[0].Pending[0]
			m.did(m.work(t.Context(), 4), DidAll, "", "")
			if !failed.Cut || failed.Folder != m.specs[0].RunDir || len(failed.Folder) <= toldRunes {
				t.Errorf("interrupted machine test left %+v", failed)
			}
			continue
		}
		m.killed(3)
		if _, err := os.Stat(tries); err != nil {
			t.Fatal(err)
		}
		if kind == "met" {
			v := aVerdict()
			v.Ticket, v.Verdict, v.Folder, v.Commands[0].End = id, FailToPassMet, "", gate.BaseFailed
			if err := v.write(m.f.Paths, "proj"); err != nil {
				t.Fatal(err)
			}
		}
		m.did(m.work(t.Context(), 3), DidAll, "", "")
		if kind == "met" {
			if _, err := os.Stat(tries); !os.IsNotExist(err) {
				t.Errorf("met tries still present, stat gave %v", err)
			}
		} else if v, err := ReadFailToPassVerdict(m.f.Paths, "proj", id); err != nil || v == nil || v.Folder != tries {
			t.Errorf("last check gave %+v, %v, want %s", v, err, tries)
		}
	}
}

// A machine test whose process was killed counts as one that did not pass that
// night, and its note says that the process ended first. The next call keeps
// that and does nothing else, whichever night it comes in, so that the failure
// can be told first. Once it was told, the call after it leaves the group alone
// in that night, and makes the test again in the next.
func TestAKilledMachineTestCountsAsOneThatDidNotPassThatNight(t *testing.T) {
	t.Parallel()
	for name, sameNight := range map[string]bool{"the next call in the same night": true, "the next call in the next night": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := working(t)
			m.merge(1, 10, nil)
			m.killed(1)
			if w := m.nights().Working; w == nil || w.Work != WorkMachineTest {
				t.Fatalf("the killed machine test left %+v", w)
			}
			next := 1
			if !sameNight {
				next = 2
			}
			m.specs = nil
			m.did(m.work(t.Context(), next), DidSettle, "", "")
			if kept := m.nights(); len(m.specs) != 0 || kept.Working != nil || kept.Night != "2026-12-01" || len(kept.UntoldGroups()) != 1 {
				t.Errorf("the call after the killed one ran %d commands and left %+v", len(m.specs), kept)
			}
			untold := m.told()
			if len(untold) != 1 {
				t.Fatalf("the killed machine test does not wait to be told: %+v", untold)
			}
			var n *FailToPassNights
			if sameNight {
				m.did(m.work(t.Context(), 1), DidAll, "", "")
				if n = m.nights(); n.Working != nil || len(n.Groups) != 1 || n.Groups[0].Test != MachineTestNone {
					t.Errorf("the nights hold %+v", n)
				}
			} else {
				// The next night's test passes, which clears the failure, so it is
				// looked at as that test goes on.
				m.onTip = func(context.Context, gate.Spec) (gate.MachineReport, error) {
					n = m.nights()
					return machineReported(gate.MachinePassed, gate.BasePassed, ""), nil
				}
				m.did(m.work(t.Context(), 2), DidMachineTest, "", string(MachineTestPassed))
				if n == nil || n.Night != "2026-12-02" || len(n.Groups) != 1 || n.Groups[0].Test != "" {
					t.Fatalf("as the next night's test goes on the nights hold %+v", n)
				}
			}
			if g := n.Groups[0]; !g.Told || !g.ToldCut || !g.is(untold[0].FailToPassShare) {
				t.Errorf("the next call does not keep that the killed machine test was told: %+v", n)
			}
			body := untold[0].MachineNote(nil).Body
			for _, fact := range []string{nightTicket(1), "1111111111", "2026-12-01", "the process ended before the test did"} {
				if !strings.Contains(body, fact) {
					t.Errorf("the note lacks %q:\n%s", fact, body)
				}
			}
			if strings.Contains(body, "no test command was run") {
				t.Errorf("the note says what is not known:\n%s", body)
			}
		})
	}
}

// Where the ticket of a killed piece of work is not due any more, only its
// mark goes: nothing is counted, and no machine test is said to have failed.
func TestAKilledPieceOfWorkOnATicketNoLongerDueIsNotCounted(t *testing.T) {
	t.Parallel()
	for _, work := range []FailToPassWork{WorkMachineTest, WorkCheck} {
		t.Run(string(work), func(t *testing.T) {
			t.Parallel()
			m := working(t)
			m.merge(1, 10, nil)
			if work == WorkCheck {
				m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
			}
			m.killed(1)
			if w := m.nights().Working; w == nil || w.Work != work {
				t.Fatalf("the killed call left %+v", w)
			}
			// As a check that was killed once its verdict was written leaves it.
			v := aVerdict()
			v.Ticket = nightTicket(1)
			if err := v.write(m.f.Paths, "proj"); err != nil {
				t.Fatal(err)
			}
			m.did(m.work(t.Context(), 1), DidAll, "", "")
			if n := m.nights(); n.Working != nil || len(n.Tickets) != 0 || len(n.UntoldGroups()) != 0 {
				t.Errorf("the nights hold %+v", n)
			}
		})
	}
}

func TestAKilledPieceCountsThroughAnUnknownLookButOnlyForItsCommit(t *testing.T) {
	t.Parallel()
	for _, work := range []FailToPassWork{WorkCheck, WorkMachineTest} {
		for _, cause := range []string{"look failed", "ticket unreadable", "new commit", "unmerged", "no commands"} {
			t.Run(string(work)+"/"+cause, func(t *testing.T) {
				t.Parallel()
				m := working(t)
				m.merge(1, 10, nil)
				if work == WorkCheck {
					m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
				}
				m.killed(1)
				id := nightTicket(1)
				did, checked, end := DidAll, "", ""
				switch cause {
				case "look failed":
					m.unred = os.ErrPermission
				case "ticket unreadable":
					m.plant(m.f.Records.TicketPath(id), "{")
				case "new commit":
					m.ran(nightRun(2), 20, func(r *ticket.RunRecord, _ bool) { r.Ticket = id })
					if work == WorkCheck {
						did, checked, end = DidCheck, id, string(FailToPassMet)
					} else {
						did, end = DidMachineTest, string(MachineTestPassed)
					}
				case "unmerged":
					m.merge(1, 10, verifiedAt("1"))
				case "no commands":
					m.look = gate.BaseLook{Skip: gate.SkipNoTestFile}
				}
				unknown := cause == "look failed" || cause == "ticket unreadable"
				var failed []FailToPassGroupNight
				if unknown && work == WorkMachineTest {
					m.did(m.work(t.Context(), 1), DidSettle, "", "")
					failed = m.told()
				}
				if got := m.work(t.Context(), 1); unknown {
					m.notKnown(got, id)
				} else {
					m.did(got, did, checked, end)
				}
				n := m.nights()
				failed = append(failed, n.UntoldGroups()...)
				if n.Working != nil || (len(failed) == 1) != (unknown && work == WorkMachineTest) ||
					slices.Contains(n.Tickets[id], "2026-12-01") != (unknown && work == WorkCheck) {
					t.Errorf("after recovery got %+v", n)
				}
			})
		}
	}
}

func TestAnUnknownLastNightLeavesTheCountForAnotherTry(t *testing.T) {
	t.Parallel()
	m, due := thirdNight(t)
	m.killed(3)
	m.unred = os.ErrPermission
	m.notKnown(m.work(t.Context(), 3), due.Ticket.ID)
	n := m.nights()
	if n.Working != nil || !slices.Equal(n.Tickets[due.Ticket.ID], []string{"2026-12-01", "2026-12-02"}) {
		t.Fatalf("without a look the nights hold %+v", n)
	}
	m.unred = nil
	m.did(m.work(t.Context(), 3), DidCheck, due.Ticket.ID, string(FailToPassMet))
}

// A ticket's killed check counts though its Builder's settings were changed
// since, and a killed machine test is of the group it was made for.
func TestAKilledPieceOfWorkIsOfTheSettingsItBeganWith(t *testing.T) {
	t.Parallel()
	change := func(m *merged) {
		api := m.f.Charter.Builders["api"]
		api.Remote = m.f.Charter.Builders["other"].Remote
		m.f.Charter.Builders["api"] = api
	}
	m := working(t)
	m.merge(1, 10, nil)
	m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
	m.killed(1)
	change(m)
	m.did(m.work(t.Context(), 1), DidAll, "", "")
	if n := m.nights(); len(n.Tickets[nightTicket(1)]) != 1 {
		t.Errorf("the killed check left the nights %+v", n)
	}

	m = working(t)
	m.merge(1, 10, nil)
	m.killed(1)
	change(m)
	m.did(m.work(t.Context(), 1), DidSettle, "", "")
	g := m.told()
	m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
	if len(g) != 1 || g[0].Repository != "api" {
		t.Fatalf("the killed machine test is kept as %+v", g)
	}
	// The pass is another group's, and clears nothing of this one.
	if kept := m.nights().group(g[0].FailToPassShare); kept == nil || !kept.Told {
		t.Errorf("after another group's pass the killed machine test is kept as %+v", kept)
	}
}

func TestANotedInterruptionAllowsOneLaterFailureNoteAndNoMoreInterruptions(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	note := func(cut bool) {
		t.Helper()
		groups := m.nights().UntoldGroups()
		if len(groups) != 1 || len(groups[0].Pending) != 1 || groups[0].Pending[0].Cut != cut {
			t.Fatalf("want one failure, cut short %t, got %+v", cut, groups)
		}
		body := groups[0].MachineNote(nil).Body
		if strings.Contains(body, "no further note") == cut || !cut && !strings.Contains(body, "make test") {
			t.Errorf("cut short %t gave %s", cut, body)
		}
		if err := m.f.MachineNoted(groups[0].FailToPassShare); err != nil {
			t.Fatal(err)
		}
	}
	// The next call ends with the interruption only where it is kept to be told,
	// and the one after it goes on once it was.
	interrupt := func(n int, kept bool) {
		t.Helper()
		m.killed(n)
		if kept {
			m.did(m.work(t.Context(), n), DidSettle, "", "")
			note(true)
		}
		m.did(m.work(t.Context(), n), DidAll, "", "")
	}
	interrupt(1, true)
	interrupt(2, false)
	if g := m.nights().UntoldGroups(); len(g) != 0 {
		t.Errorf("a second interruption brings %+v", g)
	}
	m.onTip = func(context.Context, gate.Spec) (gate.MachineReport, error) {
		return machineReported(gate.MachineFailed, gate.BaseFailed, ""), nil
	}
	m.did(m.work(t.Context(), 3), DidMachineTest, "", string(MachineTestNone))
	note(false)
	m.did(m.work(t.Context(), 4), DidMachineTest, "", string(MachineTestNone))
	if g := m.nights().UntoldGroups(); len(g) != 0 {
		t.Errorf("a second failure brings %+v", g)
	}
}

// A stop by the caller takes away what the file says goes on, so that the next
// call does not take the piece of work for one that was killed.
func TestAStopByTheCallerLeavesNoPieceOfWorkGoingOn(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	for _, work := range []FailToPassWork{WorkMachineTest, WorkCheck} {
		ctx, stop := context.WithCancel(t.Context())
		seen := FailToPassWork("")
		during := func() {
			seen = m.nights().Working.Work
			stop()
		}
		onRun, onTip := m.onRun, m.onTip
		m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
			during()
			return baseReported(string(gate.BaseFailed), ""), nil
		}
		m.onTip = func(context.Context, gate.Spec) (gate.MachineReport, error) {
			during()
			return machineReported(gate.MachinePassed, gate.BasePassed, ""), nil
		}
		m.did(m.work(ctx, 1), DidStop, "", "")
		if n := m.nights(); seen != work || n.Working != nil || len(n.Groups) > 1 || len(n.Tickets) != 0 {
			t.Errorf("a %s stopped, the nights hold %+v", seen, n)
		}
		m.onRun, m.onTip = onRun, onTip
		if work == WorkMachineTest {
			m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
		}
	}
}

// stoppedAt makes a call of night n that is stopped in the middle of its piece
// of work, stop past the time its lock gives, and whose piece ends as long
// after that time as end.
func (m *merged) stoppedAt(n int, stop, end time.Duration) FailToPassWorked {
	m.t.Helper()
	ctx, cancel := context.WithCancel(m.t.Context())
	defer cancel()
	now := m.f.now
	defer func() { m.f.now = now }()
	during := func() { m.stopNow(cancel, stop, end) }
	onRun, onTip := m.onRun, m.onTip
	defer func() { m.onRun, m.onTip = onRun, onTip }()
	m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
		during()
		return baseReported(string(gate.BaseUnjudged), gate.MendMachine), nil
	}
	m.onTip = func(context.Context, gate.Spec) (gate.MachineReport, error) {
		during()
		return machineReported(gate.MachineNotJudged, gate.BaseUnjudged, gate.MendMachine), nil
	}
	return m.work(ctx, n)
}

// stopNow stops a call in its middle by cancel, stop past the time its lock
// gives, and sets the clock to end past that time from then on.
func (m *merged) stopNow(cancel func(), stop, end time.Duration) {
	m.t.Helper()
	lock := ReadFailToPassLock(m.f.Paths)
	if lock.State != LockHeld {
		m.t.Fatalf("in the middle of the work the lock answers %+v", lock)
	}
	seen := make(chan struct{})
	var once sync.Once
	m.f.now = func() time.Time {
		at := lock.Holder.Until.Add(end)
		once.Do(func() {
			at = lock.Holder.Until.Add(stop)
			close(seen)
		})
		return at
	}
	cancel()
	select {
	case <-seen:
	case <-time.After(10 * time.Second):
		m.t.Error("the call did not note when it was stopped")
	}
}

// A stop before the next piece has its mark, here while an earlier one is
// settled, cuts no piece short however late it comes: it is a plain stop, and
// leaves no mark. A machine test whose failure was kept is still answered.
func TestAStopBeforeAPieceHasItsMarkIsAPlainStop(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		settled FailToPassWork
		night   int
		did     FailToPassDid
	}{
		"a check next":                  {WorkCheck, 1, DidStop},
		"a machine test next":           {WorkCheck, 2, DidStop},
		"a machine test's failure kept": {WorkMachineTest, 1, DidSettle},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := working(t)
			m.merge(1, 10, nil)
			m.merge(2, 20, nil)
			if c.settled == WorkCheck {
				m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
			}
			m.killed(1)
			ran := len(m.specs)
			ctx, cancel := context.WithCancel(t.Context())
			m.f.Warn = func(string, ...any) { m.stopNow(cancel, 24*time.Hour, 24*time.Hour) }
			m.did(m.work(ctx, c.night), c.did, "", "")
			if n := m.nights(); ctx.Err() == nil || n.Working != nil || n.Night != "2026-12-01" || len(m.specs) != ran || (len(n.UntoldGroups()) == 1) != (c.did == DidSettle) {
				t.Errorf("stopped: %v, with %d commands run, the call left %+v", ctx.Err(), len(m.specs)-ran, n)
			}

			// The same where the stop comes once the night has begun.
			m.f.Warn = nil
			night, err := m.f.Night(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			lock, _, err := m.f.takeWorkLock()
			if err != nil {
				t.Fatal(err)
			}
			defer lock.release()
			late := func() bool { return true }
			m.did(m.f.checkDue(ctx, lock, late, night.Due[0]), DidStop, "", "")
			m.did(m.f.testMachine(ctx, lock, late, night.Groups()[0]), DidStop, "", "")
			if n := m.nights(); n.Working != nil || len(m.specs) != ran {
				t.Errorf("a stop right before the mark left %+v", n)
			}
		})
	}
}

// A piece of work stopped after the time its lock gives was stuck, so it keeps
// its mark, and the next call counts it as cut short. It goes by when the stop
// came: one before that time counts for nothing, however late the work ends.
func TestAStopPastTheLocksTimeLeavesThePieceToBeCountedAsCutShort(t *testing.T) {
	t.Parallel()
	for _, work := range []FailToPassWork{WorkMachineTest, WorkCheck} {
		for name, c := range map[string]struct {
			stop, end time.Duration
			did       FailToPassDid
		}{
			"past it":                           {time.Second, time.Minute, DidCutShort},
			"at it":                             {0, 0, DidStop},
			"before it, and the end long after": {-time.Second, time.Hour, DidStop},
		} {
			t.Run(string(work)+"/"+name, func(t *testing.T) {
				t.Parallel()
				m := working(t)
				m.merge(1, 10, nil)
				id := nightTicket(1)
				if work == WorkCheck {
					m.did(m.work(t.Context(), 1), DidMachineTest, "", string(MachineTestPassed))
				}
				m.did(m.stoppedAt(1, c.stop, c.end), c.did, "", "")
				cut := c.did == DidCutShort
				if w := m.nights().Working; (w != nil) != cut || cut && (w.Work != work || w.Ticket != id) {
					t.Fatalf("the stop left the mark %+v", w)
				}
				m.work(t.Context(), 1)
				n := m.nights()
				if counted := len(n.Tickets[id]) == 1; counted != (cut && work == WorkCheck) {
					t.Errorf("the next call left the counts %v", n.Tickets)
				}
				if untold := n.UntoldGroups(); (len(untold) == 1 && untold[0].Pending[0].Cut) != (cut && work == WorkMachineTest) {
					t.Errorf("the next call left the failures %+v", untold)
				}
			})
		}
	}
}

// A check that is stuck every night has its verdict on the third, and the
// ticket behind it has its check on the first.
func TestACheckThatIsStuckEveryNightEndsOnTheThirdAndKeepsNoTicketWaiting(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	m.merge(2, 20, nil)
	for n := 1; n <= 3; n++ {
		m.did(m.work(t.Context(), n), DidMachineTest, "", string(MachineTestPassed))
		m.did(m.stoppedAt(n, time.Second, time.Second), DidCutShort, "", "")
		if n == 1 {
			m.did(m.work(t.Context(), n), DidCheck, nightTicket(2), string(FailToPassMet))
		}
	}
	m.did(m.work(t.Context(), 3), DidAll, "", "")
	if v, err := ReadFailToPassVerdict(m.f.Paths, "proj", nightTicket(1)); err != nil || v == nil || v.Cannot != CannotMachine {
		t.Errorf("the check that was stuck three nights has the verdict %+v, %v", v, err)
	}
}

func TestAStopReportsWhenTheWorkMarkCannotBeRemoved(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	dir := m.f.Paths.FailToPass("proj")
	m.onTip = func(context.Context, gate.Spec) (gate.MachineReport, error) {
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0o700) })
		stop()
		return gate.MachineReport{}, nil
	}
	got := m.work(ctx, 1)
	if got.Did != DidNothing || got.Why != HinderedFiles || m.nights().Working == nil ||
		!strings.Contains(got.Reason, "mark") || !strings.Contains(got.Reason, "count") || !strings.Contains(got.Reason, "permission") {
		t.Errorf("stop with a mark left behind gave %+v", got)
	}
}

// A piece of work that could not be kept as begun is not begun, and one whose
// end could not be kept is not taken for one that was killed.
func TestAPieceOfWorkIsBegunOnlyOnceItIsKept(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	dir := m.f.Paths.FailToPass("proj")
	if _, err := m.f.BeginNight(aNight(1), aNight(1)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if got := m.work(t.Context(), 1); got.Did != DidNothing || got.Why != HinderedFiles || got.Machine != nil || len(m.specs) != 0 {
		t.Errorf("with a file that cannot be written the call did %+v, and ran %d", got, len(m.specs))
	}

	m, due := thirdNight(t)
	path := m.f.Paths.FailToPassVerdict("proj", due.Ticket.ID)
	m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
		m.plant(filepath.Join(path, "in the way"), "")
		return baseReported(string(gate.BaseNotRun), gate.MendMachine), nil
	}
	if got := m.work(t.Context(), 3); got.Did != DidNothing || got.Why != HinderedFiles || got.Check == nil {
		t.Errorf("with a verdict that cannot be written the call did %+v", got)
	}
	if n := m.nights(); n.Working != nil || len(n.Tickets[due.Ticket.ID]) != 2 {
		t.Errorf("the nights hold %+v", n)
	}
}

// What the file says goes on, and a test that was cut short, are read as
// strictly as the rest of it.
func TestAPieceOfWorkThatGoesOnIsReadStrictly(t *testing.T) {
	t.Parallel()
	share := FailToPassShare{Repository: "api", Preset: "go"}
	check := func(change func(w *FailToPassMark)) error {
		w := &FailToPassMark{Work: WorkCheck, Ticket: nightTicket(1), Commit: strings.Repeat("a", 40), BeganAt: aNight(1)}
		change(w)
		return (&FailToPassNights{Version: failToPassVersion, Night: "2026-12-01", BeganAt: aNight(1), Working: w}).check()
	}
	for name, c := range map[string]struct {
		change func(w *FailToPassMark)
		taken  bool
	}{
		"a check":                         {func(*FailToPassMark) {}, true},
		"a machine test":                  {func(w *FailToPassMark) { w.Work, w.Share = WorkMachineTest, &share }, true},
		"another kind of work":            {func(w *FailToPassMark) { w.Work = "sleep" }, false},
		"no kind of work":                 {func(w *FailToPassMark) { w.Work = "" }, false},
		"a check with a group":            {func(w *FailToPassMark) { w.Share = &share }, false},
		"a machine test with no group":    {func(w *FailToPassMark) { w.Work = WorkMachineTest }, false},
		"a machine test with half of one": {func(w *FailToPassMark) { w.Work, w.Share = WorkMachineTest, &FailToPassShare{Repository: "api"} }, false},
		"no ticket":                       {func(w *FailToPassMark) { w.Ticket = "" }, false},
		"a commit cut short":              {func(w *FailToPassMark) { w.Commit = "aaaa" }, false},
		"no start":                        {func(w *FailToPassMark) { w.BeganAt = time.Time{} }, false},
	} {
		if err := check(c.change); (err == nil) != c.taken {
			t.Errorf("%s: %v, want it taken: %v", name, err, c.taken)
		}
	}
	cut := &FailToPassNights{Version: failToPassVersion, Night: "2026-12-01", BeganAt: aNight(1), Groups: []FailToPassGroupNight{{FailToPassShare: share, Test: MachineTestNone,
		Pending: []FailToPassFailure{{Night: "2026-12-01", Ticket: nightTicket(1), Commit: strings.Repeat("a", 40), Cut: true}}}}}
	if err := cut.check(); err != nil {
		t.Errorf("a machine test cut short is refused: %v", err)
	}
	if cut.Groups[0].Pending[0].Night = ""; cut.check() == nil {
		t.Error("a machine test cut short is taken with no night")
	}
	cut.Groups[0].Pending[0].Night = "2026-12-01"
	if cut.Groups[0].Pending[0].Reason = "disk full"; cut.check() == nil {
		t.Error("a machine test cut short is taken with a reason of its own")
	}
}
