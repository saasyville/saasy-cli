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
)

// aNight starts December's night n, before midnight by a clock whose day is
// another than UTC's then.
func aNight(n int) time.Time {
	return time.Date(2026, 12, n, 22, 0, 0, 0, time.FixedZone("west", -8*60*60))
}

// counted is a project with one due ticket, its night's call made.
func counted(t *testing.T) (*merged, FailToPassTicket) {
	t.Helper()
	m := newMerged(t)
	m.merge(1, 10, nil)
	night, err := m.f.Night(t.Context())
	if err != nil || len(night.Due) != 1 {
		t.Fatalf("due: %v, %v", idsOf(night.Due), err)
	}
	return m, night.Due[0]
}

// begin begins night n with its group's machine test come to end, "" for none
// made.
func (m *merged) begin(n int, due FailToPassTicket, end FailToPassMachineEnd) {
	m.t.Helper()
	if _, err := m.f.BeginNight(aNight(n), aNight(n)); err != nil {
		m.t.Fatal(err)
	}
	if end != "" {
		test := FailToPassMachineTest{End: end}
		if end == MachineTestNone {
			test.Tests = []FailToPassMachineTry{{Ticket: due.Ticket.ID, Commit: due.Look.spec.Collected.Tip, Err: errors.New("no disk")}}
		}
		if err := m.f.KeepMachineTest(due.Look.share(), test); err != nil {
			m.t.Fatal(err)
		}
	}
}

func (m *merged) nights() *FailToPassNights {
	m.t.Helper()
	n, err := ReadFailToPassNights(m.f.Paths, "proj")
	if err != nil || n == nil {
		m.t.Fatalf("the nights are read as %+v, %v", n, err)
	}
	return n
}

// A night counts for a ticket once, whatever its tries, where its check ended
// as the machine's or at the bound and its group's machine test passed that
// night. At the third the ticket gets its verdict, with a cause of its own and
// what the last check ran, and any verdict takes it out of the count.
func TestTheThirdNightTheMachineKeepsATicketFromItsVerdictGivesIt(t *testing.T) {
	t.Parallel()
	type step struct {
		night   int
		machine FailToPassMachineEnd
		end     FailToPassEnd
		count   int
		verdict bool
	}
	const passed, none = MachineTestPassed, MachineTestNone
	const machine, bound = FailToPassMachine, FailToPassBound
	for name, steps := range map[string][]step{
		"three nights":                       {{1, passed, machine, 1, false}, {2, passed, bound, 2, false}, {3, passed, machine, 0, true}},
		"three nights apart":                 {{1, passed, machine, 1, false}, {5, passed, machine, 2, false}, {9, passed, bound, 0, true}},
		"three tries in one night":           {{1, passed, machine, 1, false}, {1, passed, bound, 1, false}, {1, passed, machine, 1, false}},
		"stopped by the caller":              {{1, passed, machine, 1, false}, {2, passed, machine, 2, false}, {3, passed, FailToPassCaller, 2, false}},
		"the machine test failed":            {{1, passed, machine, 1, false}, {2, passed, machine, 2, false}, {3, none, machine, 2, false}},
		"no machine test made":               {{1, passed, machine, 1, false}, {2, passed, machine, 2, false}, {3, "", machine, 2, false}},
		"a verdict after two nights":         {{1, passed, machine, 1, false}, {2, passed, machine, 2, false}, {3, passed, FailToPassMet, 0, false}},
		"another machine's or judged by now": {{1, passed, machine, 1, false}, {2, passed, FailToPassNone, 0, false}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, due := counted(t)
			for i, s := range steps {
				m.begin(s.night, due, s.machine)
				began := time.Date(2026, 12, s.night, 9, 0, 0, 0, time.UTC)
				c := FailToPassChecked{End: s.end, BeganAt: began, Folder: "/r/try", Opened: []string{"/t/swbuild.tmp.**"}, Report: baseReported(string(gate.BasePassed), "", string(gate.BaseNotRun), gate.MendMachine)}
				got, err := m.f.CountEnd(due, c)
				if n := len(m.nights().Tickets[due.Ticket.ID]); err != nil || n != s.count || (got != nil) != s.verdict {
					t.Fatalf("after step %d the count is %d, and the verdict %+v, %v; want %d, %v", i+1, n, got, err, s.count, s.verdict)
				}
				kept, err := ReadFailToPassVerdict(m.f.Paths, "proj", due.Ticket.ID)
				if err != nil || !reflect.DeepEqual(kept, got) {
					t.Fatalf("after step %d the ticket's file holds %+v, %v, want %+v", i+1, kept, err, got)
				}
				if got != nil && (got.Verdict != FailToPassNotJudged || got.Cannot != CannotMachine || got.Run != due.Look.run.RunID || got.Verified != due.Look.run.VerifiedCommit ||
					len(got.Commands) != 2 || len(got.LaidOver) != 1 || got.Folder != c.Folder || !slices.Equal(got.AppleBuildTools, c.Opened) || !got.BeganAt.Equal(began)) {
					t.Errorf("the verdict holds %+v", got)
				}
			}
		})
	}
}

// The third night's verdict is given whatever the last check could say: one
// whose look failed, and one whose report no verdict can hold.
func TestTheThirdNightsVerdictIsGivenWhateverTheLastCheckSaid(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]FailToPassChecked{
		"a look that failed":           {End: FailToPassMachine, BeganAt: aNight(3), Look: FailToPassLook{Answer: FailToPassNotKnown}, Err: errors.New("git: the disk went away")},
		"a report no verdict can hold": {End: FailToPassMachine, BeganAt: aNight(3), Report: gate.BaseReport{LaidOver: []string{"../a_test.go"}, Commands: []gate.BaseCommand{{Line: "make test", End: "slept"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, due := counted(t)
			var got *FailToPassVerdict
			for n := 1; n <= 3; n++ {
				m.begin(n, due, MachineTestPassed)
				var err error
				if got, err = m.f.CountEnd(due, c); err != nil {
					t.Fatal(err)
				}
			}
			if got == nil || got.Cannot != CannotMachine || got.Run != due.Look.run.RunID || len(got.Commands) != 0 {
				t.Errorf("the verdict is %+v", got)
			}
		})
	}
}

func thirdNight(t *testing.T) (*merged, FailToPassTicket) {
	t.Helper()
	m, due := counted(t)
	for n := 1; n <= 2; n++ {
		m.begin(n, due, MachineTestPassed)
		if _, err := m.f.CountEnd(due, FailToPassChecked{End: FailToPassMachine, BeganAt: aNight(n)}); err != nil {
			t.Fatal(err)
		}
	}
	m.begin(3, due, MachineTestPassed)
	return m, due
}

func TestTheThirdNightKeepsTheReportsAnswerAfterAFailedWrite(t *testing.T) {
	t.Parallel()
	for end, want := range map[gate.BaseEnd]FailToPassEnd{
		gate.BaseFailed: FailToPassMet, gate.BasePassed: FailToPassFinding, gate.BaseTimedOut: FailToPassNotJudged,
	} {
		t.Run(string(end), func(t *testing.T) {
			t.Parallel()
			m, due := thirdNight(t)
			path := m.f.Paths.FailToPassVerdict("proj", due.Ticket.ID)
			m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
				m.plant(filepath.Join(path, "in the way"), "")
				mend := ""
				if end == gate.BaseTimedOut {
					mend = gate.MendChief
				}
				return baseReported(string(end), mend), nil
			}
			c := m.f.Check(t.Context(), due.Ticket)
			var rename *os.LinkError
			if c.End != FailToPassMachine || !errors.As(c.Err, &rename) || rename.New != path {
				t.Fatalf("expected a failed verdict write, got %q, %v", c.End, c.Err)
			}
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
			got, err := m.f.CountEnd(due, c)
			kept, read := ReadFailToPassVerdict(m.f.Paths, "proj", due.Ticket.ID)
			if err != nil || read != nil || !reflect.DeepEqual(got, kept) || got == nil || got.Verdict != want || got.Cannot != "" ||
				len(got.Commands) != 1 || got.Commands[0].End != end || len(m.nights().Tickets) != 0 {
				t.Errorf("after %q got %+v, %v, file %+v, %v", end, got, err, kept, read)
			}
		})
	}
}

// A verdict of met keeps no folder of tries, also where only the third night's
// count could write it.
func TestAMetVerdictOfTheThirdNightHasItsFolderOfTriesRemoved(t *testing.T) {
	t.Parallel()
	m, due := thirdNight(t)
	path, tries := m.f.Paths.FailToPassVerdict("proj", due.Ticket.ID), m.f.Paths.FailToPassTries("proj", due.Ticket.ID)
	m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
		m.plant(filepath.Join(path, "in the way"), "")
		return baseReported(string(gate.BaseFailed), ""), nil
	}
	c := m.f.Check(t.Context(), due.Ticket)
	if _, err := os.Lstat(tries); err != nil || c.End != FailToPassMachine {
		t.Fatalf("the check whose verdict was not written ended as %q, its tries: %v", c.End, err)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if got, err := m.f.CountEnd(due, c); err != nil || got == nil || got.Verdict != FailToPassMet {
		t.Fatalf("the third night gave %+v, %v", got, err)
	}
	if _, err := os.Lstat(tries); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder of tries is still there: %v", err)
	}
}

// The third night's verdict that is too large for its file lets go of its lists
// first and of the pull request's address last, and is kept.
func TestAVerdictTooLargeForItsFileDropsThePullRequestLast(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		short int
		pull  bool
	}{"with room for the address": {0, true}, "one byte short of it": {1, false}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, due := thirdNight(t)
			at := time.Date(2026, 12, 4, 3, 0, 0, 0, time.UTC)
			m.f.now = func() time.Time { return at }
			due.Look.pull = "https://host-a.example/" + strings.Repeat("o", 100)
			end := FailToPassChecked{End: FailToPassMachine, BeganAt: at, Report: baseReported(string(gate.BasePassed), "", string(gate.BaseNotRun), gate.MendMachine)}
			// What is left once the lists are gone, by a check that ran nothing.
			bare := m.f.lastVerdict(due, FailToPassChecked{End: end.End, BeganAt: end.BeganAt})
			raw, err := bare.encode()
			if err != nil || bare.Pull == "" {
				t.Fatalf("the bare verdict is %+v, %v", bare, err)
			}
			limit := len(raw)
			for bare.fits(limit) != nil {
				limit++
			}
			m.f.verdictLimit = limit - c.short
			got, err := m.f.CountEnd(due, end)
			kept, read := ReadFailToPassVerdict(m.f.Paths, "proj", due.Ticket.ID)
			if err != nil || read != nil || kept == nil || !reflect.DeepEqual(got, kept) || kept.Cannot != CannotMachine {
				t.Fatalf("the third night gave %+v, %v, and the file holds %+v, %v", got, err, kept, read)
			}
			if len(kept.LaidOver)+len(kept.Commands) != 0 || (kept.Pull != "") != c.pull || c.pull && kept.Pull != due.Look.pull {
				t.Errorf("the file holds %+v", kept)
			}
		})
	}
}

// A machine test that its caller stopped says nothing of the machine, so an
// earlier failure of the group is still to be told, the same night and after.
func TestAStoppedMachineTestLeavesAnEarlierFailureToBeTold(t *testing.T) {
	t.Parallel()
	m, due := counted(t)
	m.begin(1, due, MachineTestNone)
	want := m.nights().UntoldGroups()
	if len(want) != 1 {
		t.Fatalf("the failed machine test is not to be told: %+v", want)
	}
	m.begin(1, due, MachineTestStopped)
	if got := m.nights().UntoldGroups(); !reflect.DeepEqual(got, want) {
		t.Errorf("after a stop the same night there is left to tell %+v, want %+v", got, want)
	}
	m.begin(2, due, MachineTestStopped)
	if got := m.nights().UntoldGroups(); len(got) != 1 || !reflect.DeepEqual(got[0].Pending, want[0].Pending) {
		t.Errorf("after a stop the next night there is left to tell %+v, want %+v", got, want)
	}
}

func TestAThirdNightWhoseVerdictCannotBeWrittenIsCountedAgain(t *testing.T) {
	t.Parallel()
	m, due := thirdNight(t)
	c := FailToPassChecked{End: FailToPassMachine, BeganAt: aNight(3)}
	path := m.f.Paths.FailToPassVerdict("proj", due.Ticket.ID)
	// Only once the read has found no verdict, obstruct the final rename.
	m.f.now = func() time.Time {
		m.plant(filepath.Join(path, "in the way"), "")
		return aNight(3)
	}
	got, err := m.f.CountEnd(due, c)
	var rename *os.LinkError
	if got != nil || !errors.As(err, &rename) || rename.New != path || len(m.nights().Tickets[due.Ticket.ID]) != 2 {
		t.Fatalf("after failed write got %+v, %v, count %v", got, err, m.nights().Tickets)
	}
	m.f.now = nil
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if got, err := m.f.CountEnd(due, c); got == nil || err != nil || len(m.nights().Tickets) != 0 {
		t.Errorf("retry gave %+v, %v, count %v", got, err, m.nights().Tickets)
	}
}

func TestAThirdNightLeavesAnUnreadableVerdictAndItsCountAlone(t *testing.T) {
	t.Parallel()
	m, due := thirdNight(t)
	c := FailToPassChecked{End: FailToPassMachine, BeganAt: aNight(1)}
	path := m.f.Paths.FailToPassVerdict("proj", due.Ticket.ID)
	m.plant(path, "{}")
	if got, err := m.f.CountEnd(due, c); got != nil || err == nil || len(m.nights().Tickets[due.Ticket.ID]) != 2 {
		t.Errorf("over a file that cannot be read: %+v, %v, and the count is %v", got, err, m.nights().Tickets)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "{}" {
		t.Errorf("the ticket's file holds %q, %v", raw, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got, err := m.f.CountEnd(due, c); got == nil || err != nil || len(m.nights().Tickets) != 0 {
		t.Errorf("the next try gives %+v, %v, and the count is %v", got, err, m.nights().Tickets)
	}
}

// A night is of the date it starts on, by the clock it is given. The same
// night begun again goes on; a new one has no machine test, keeps the count,
// and drops from it a ticket that has its verdict.
func TestANewNightKeepsTheCountAndForgetsTheMachineTests(t *testing.T) {
	t.Parallel()
	m, due := counted(t)
	share := due.Look.share()
	m.begin(1, due, MachineTestPassed)
	if _, err := m.f.CountEnd(due, FailToPassChecked{End: FailToPassMachine, BeganAt: aNight(1)}); err != nil {
		t.Fatal(err)
	}
	m.begin(1, due, "")
	if n := m.nights(); n.Night != "2026-12-01" || n.Test(share) != MachineTestPassed || !slices.Equal(n.Tickets[due.Ticket.ID], []string{"2026-12-01"}) {
		t.Errorf("begun again, the night is %+v", n)
	}
	m.begin(2, due, "")
	if n := m.nights(); n.Night != "2026-12-02" || n.Test(share) != "" || len(n.Groups) != 0 || !slices.Equal(n.Tickets[due.Ticket.ID], []string{"2026-12-01"}) {
		t.Errorf("the next night is %+v", n)
	}
	if got := m.f.Check(t.Context(), due.Ticket); got.End != FailToPassMet {
		t.Fatalf("the check ended as %q, %v", got.End, got.Err)
	}
	m.begin(3, due, "")
	if n := m.nights(); len(n.Tickets) != 0 {
		t.Errorf("with its verdict given, the ticket is still counted: %+v", n)
	}
}

// The file says when the night's first call began, by that call's own start and
// not by the end of its look, whatever calls follow; and which night before it
// saw work begin, across a night in which none did.
func TestTheFileOfTheNightsSaysWhenItsNightsFirstCallBeganAndWhichNightWasBefore(t *testing.T) {
	t.Parallel()
	m := working(t)
	m.merge(1, 10, nil)
	for i, row := range []struct {
		night, day, hour int
		began            time.Time
		before           string
	}{
		{1, 2, 3, time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC), ""},
		{1, 2, 5, time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC), ""},
		{2, 2, 20, time.Date(2026, 12, 2, 20, 0, 0, 0, time.UTC), "2026-12-01"},
		{4, 5, 4, time.Date(2026, 12, 5, 4, 0, 0, 0, time.UTC), "2026-12-02"},
	} {
		now := m.at(row.day, row.hour)
		m.f.now = func() time.Time { now = now.Add(time.Second); return now.Add(-time.Second) }
		if got := m.work(t.Context(), row.night); got.Why != "" {
			t.Fatalf("call %d: %+v", i+1, got)
		}
		if n := m.nights(); n.Night != aNight(row.night).Format(time.DateOnly) || !n.BeganAt.Equal(row.began) || n.NightBefore != row.before {
			t.Errorf("after call %d the night %s began at %s, after the night %q; want it begun at %s, after %q", i+1, n.Night, n.BeganAt, n.NightBefore, row.began, row.before)
		}
	}
}

// Nothing is kept of a night that has not begun, and a machine test that its
// caller stopped is kept as none.
func TestAStoppedMachineTestIsKeptAsNone(t *testing.T) {
	t.Parallel()
	m, due := counted(t)
	share := due.Look.share()
	if err := m.f.KeepMachineTest(share, FailToPassMachineTest{End: MachineTestPassed}); err == nil {
		t.Error("a machine test was kept of no night")
	}
	if _, err := m.f.CountEnd(due, FailToPassChecked{End: FailToPassMachine}); err == nil {
		t.Error("a check was counted of no night")
	}
	m.begin(1, due, MachineTestStopped)
	if n := m.nights(); n.Test(share) != "" || len(n.Groups) != 0 {
		t.Errorf("a stopped machine test is kept as %+v", n)
	}
}

// The file of the nights is read back as written, no file is no night, and one
// that breaks a rule is an error that names it, in which nothing is counted
// and which nothing writes over.
func TestTheFileOfTheNightsIsReadStrictly(t *testing.T) {
	t.Parallel()
	valid := func() *FailToPassNights {
		return &FailToPassNights{Version: failToPassVersion, Night: "2026-12-03", BeganAt: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC), NightBefore: "2026-12-02",
			Groups: []FailToPassGroupNight{
				{FailToPassShare: FailToPassShare{Repository: "/srv/git/api", Preset: "go", ExtraEnv: map[string]string{"A": "1", "B": "2"}, AppleBuildTools: true}, Test: MachineTestPassed},
				{FailToPassShare: FailToPassShare{Repository: "/srv/git/api", Preset: "go"}, Told: true},
			},
			Tickets: map[string][]string{nightTicket(1): {"2026-12-01", "2026-12-02"}, nightTicket(2): {"2026-12-03"}}}
	}
	p := config.Paths{Root: t.TempDir()}
	if n, err := ReadFailToPassNights(p, "proj"); n != nil || err != nil {
		t.Errorf("with no file: %+v, %v", n, err)
	}
	if err := valid().write(p, "proj"); err != nil {
		t.Fatal(err)
	}
	if n, err := ReadFailToPassNights(p, "proj"); err != nil || !reflect.DeepEqual(n, valid()) {
		t.Errorf("read back as %+v, %v", n, err)
	}
	if entries, err := os.ReadDir(p.FailToPass("proj")); err != nil || len(entries) != 1 {
		t.Errorf("the folder holds %v, %v; want the one file", entries, err)
	}

	changed := func(change func(n *FailToPassNights)) string {
		n := valid()
		change(n)
		raw, err := encodeKept(n)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	whole := changed(func(*FailToPassNights) {})
	for name, content := range map[string]string{
		"empty":                              "",
		"null":                               "null",
		"cut short":                          whole[:len(whole)/2],
		"a key it does not know":             strings.Replace(whole, "{\n", "{\n  \"other\": 1,\n", 1),
		"a key written twice":                strings.Replace(whole, "{\n", "{\n  \"night\": \"2026-12-09\",\n", 1),
		"another version":                    changed(func(n *FailToPassNights) { n.Version = 2 }),
		"no night":                           changed(func(n *FailToPassNights) { n.Night = "" }),
		"a night that is no date":            changed(func(n *FailToPassNights) { n.Night = "2026-12-32" }),
		"no start of the night's work":       changed(func(n *FailToPassNights) { n.BeganAt = time.Time{} }),
		"a file that has no such key":        strings.Replace(whole, "  \"began_at\": \"2026-12-03T10:00:00Z\",\n", "", 1),
		"a night before that is no date":     changed(func(n *FailToPassNights) { n.NightBefore = "yesterday" }),
		"a night before that is the night":   changed(func(n *FailToPassNights) { n.NightBefore = n.Night }),
		"a group with no repository":         changed(func(n *FailToPassNights) { n.Groups[0].Repository = "" }),
		"a group twice":                      changed(func(n *FailToPassNights) { n.Groups[1] = n.Groups[0] }),
		"a machine test that was stopped":    changed(func(n *FailToPassNights) { n.Groups[1].Test = MachineTestStopped }),
		"a group with nothing to say":        changed(func(n *FailToPassNights) { n.Groups[1].Told = false }),
		"a passed test and failed ones told": changed(func(n *FailToPassNights) { n.Groups[0].Told = true }),
		"failed test with no facts": changed(func(n *FailToPassNights) {
			n.Groups[1].Test, n.Groups[1].Told = MachineTestNone, false
		}),
		"failure without a ticket or commit": changed(func(n *FailToPassNights) {
			n.Groups[1].Told = false
			n.Groups[1].Pending = []FailToPassFailure{{Night: "2026-12-02", Reason: "disk full"}}
		}),
		"failure without its night": changed(func(n *FailToPassNights) {
			n.Groups[1].Told = false
			n.Groups[1].Pending = []FailToPassFailure{{Ticket: nightTicket(1), Commit: strings.Repeat("a", 40), Reason: "disk full"}}
		}),
		"pending failure with a bad command": changed(func(n *FailToPassNights) {
			n.Groups[1].Told = false
			n.Groups[1].Pending = []FailToPassFailure{{Night: "2026-12-02", Ticket: nightTicket(1), Commit: strings.Repeat("a", 40), Commands: []FailToPassCommand{{Line: "test", End: "unknown"}}}}
		}),
		"a failure's reason past the bound": changed(func(n *FailToPassNights) {
			n.Groups[1].Told = false
			n.Groups[1].Pending = []FailToPassFailure{{Night: "2026-12-02", Ticket: nightTicket(1), Commit: strings.Repeat("a", 40), Reason: strings.Repeat("x", 4097)}}
		}),
		"a failure's folder that does not print": changed(func(n *FailToPassNights) {
			n.Groups[1].Told = false
			n.Groups[1].Pending = []FailToPassFailure{{Night: "2026-12-02", Ticket: nightTicket(1), Commit: strings.Repeat("a", 40), Folder: "\n"}}
		}),
		"an earlier failure's command past the bound": changed(func(n *FailToPassNights) {
			n.Working = &FailToPassMark{Work: WorkMachineTest, Ticket: nightTicket(1), Commit: strings.Repeat("a", 40), Share: &n.Groups[1].FailToPassShare, BeganAt: aNight(2),
				Earlier: []FailToPassFailure{{Ticket: nightTicket(2), Commit: strings.Repeat("a", 40), Commands: []FailToPassCommand{{Line: strings.Repeat("x", 4097), End: gate.BaseFailed}}}}}
		}),
		"a count of no ticket": changed(func(n *FailToPassNights) { n.Tickets["nights"] = []string{"2026-12-01"} }),
		"a count of no night":  changed(func(n *FailToPassNights) { n.Tickets[nightTicket(1)] = nil }),
		"a count of three": changed(func(n *FailToPassNights) {
			n.Tickets[nightTicket(1)] = []string{"2026-12-01", "2026-12-02", "2026-12-03"}
		}),
		"a night counted twice": changed(func(n *FailToPassNights) { n.Tickets[nightTicket(1)] = []string{"2026-12-01", "2026-12-01"} }),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, due := counted(t)
			path := m.f.Paths.FailToPassNights("proj")
			m.plant(path, content)
			_, read := ReadFailToPassNights(m.f.Paths, "proj")
			_, began := m.f.BeginNight(aNight(4), aNight(4))
			_, count := m.f.CountEnd(due, FailToPassChecked{End: FailToPassMachine})
			for what, err := range map[string]error{"read": read, "a night begun": began, "a check counted": count, "a machine test kept": m.f.KeepMachineTest(due.Look.share(), FailToPassMachineTest{End: MachineTestPassed})} {
				if err == nil || !strings.Contains(err.Error(), path) {
					t.Errorf("%s: %v, want an error that names the file", what, err)
				}
			}
			if raw, err := os.ReadFile(path); err != nil || string(raw) != content {
				t.Errorf("the file was written over: %q, %v", raw, err)
			}
		})
	}
}

// A check says when it began and what its stages opened, so that the last
// night's verdict can hold both.
func TestACheckWithNoVerdictSaysWhenItBeganAndWhatItsStagesOpened(t *testing.T) {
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
	m.onRun = func(context.Context, gate.Spec) (gate.BaseReport, error) {
		return baseReported(string(gate.BaseNotRun), gate.MendMachine), nil
	}
	m.ran(mergedRunA, 0, nil)
	got := m.f.Check(t.Context(), m.tk)
	if got.End != FailToPassMachine || got.BeganAt.IsZero() || !slices.Equal(got.Opened, policy.AppleTools{Temp: temp}.Openings()) {
		t.Errorf("the check ended as %q, began at %s, and opened %v", got.End, got.BeganAt, got.Opened)
	}
}

func TestAVerdictMustFitWithEveryMarkStillToCome(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	v := aVerdict()
	at := time.Date(2026, 12, 1, 10, 0, 0, 1, time.FixedZone("east", 3600))
	m.f.now = func() time.Time { return at }
	marked := *v
	marked.CommentedAt, marked.NotedAt, marked.Note = at, at, "example1-0123456"
	raw, err := marked.encode()
	if err != nil {
		t.Fatal(err)
	}
	m.f.verdictLimit = len(raw) - 1
	if err := m.f.writeVerdict(v); err == nil {
		t.Fatal("accepted a verdict one byte short of room for its marks")
	}
	if got, err := ReadFailToPassVerdict(m.f.Paths, "proj", v.Ticket); err != nil || got != nil {
		t.Fatalf("a verdict was left: %+v, %v", got, err)
	}
	m.f.verdictLimit++
	if err := m.f.writeVerdict(v); err != nil {
		t.Fatal(err)
	}
	if err := m.f.Commented(v.Ticket); err != nil {
		t.Fatal(err)
	}
	if err := m.f.Noted(v.Ticket, marked.Note); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(m.f.Paths.FailToPassVerdict("proj", v.Ticket)); err != nil || string(got) != string(raw) {
		t.Errorf("marked verdict has %d bytes, want %d, %v", len(got), len(raw), err)
	}
}

func TestTheLastNightDropsListsThatLeaveNoRoomForMarks(t *testing.T) {
	t.Parallel()
	m, due := thirdNight(t)
	c := FailToPassChecked{End: FailToPassMachine, BeganAt: aNight(3), Folder: "/r/try", Report: baseReported(string(gate.BasePassed), "")}
	c.Report.LaidOver = []string{strings.Repeat("x/", 600) + "a_test.go"}
	full := m.f.lastVerdict(due, c)
	raw, err := full.encode()
	if err != nil || full.Verdict != FailToPassFinding {
		t.Fatalf("full verdict: %q, %v", full.Verdict, err)
	}
	m.f.verdictLimit = len(raw) + 1
	got, err := m.f.CountEnd(due, c)
	if err != nil || got == nil || got.Cannot != CannotMachine || len(got.LaidOver)+len(got.Commands) != 0 || len(m.nights().Tickets) != 0 {
		t.Fatalf("last night: %+v, %v", got, err)
	}
	if err := errors.Join(m.f.Commented(got.Ticket), m.f.Noted(got.Ticket, "ex-0000009")); err != nil {
		t.Fatal(err)
	}
}

func TestTheThirdNightKeepsAndTellsTheLastMachineReason(t *testing.T) {
	t.Parallel()
	for _, c := range []FailToPassChecked{
		{End: FailToPassMachine, Err: errors.New("disk\nfull")},
		{End: FailToPassMachine, Report: gate.BaseReport{Results: []gate.Result{{Detail: "another failure"}, {Mend: gate.MendMachine, Detail: "disk full"}}}},
		{End: FailToPassBound},
	} {
		m, due := thirdNight(t)
		c.BeganAt = aNight(3)
		want := "disk full"
		if c.End == FailToPassBound {
			want = "time limit"
		}
		if _, err := m.f.CountEnd(due, c); err != nil {
			t.Fatal(err)
		}
		v, err := ReadFailToPassVerdict(m.f.Paths, "proj", due.Ticket.ID)
		// Kept as it was found, and told in one line.
		if err != nil || v == nil || !strings.Contains(boundedLine(v.Reason), want) || c.Err != nil && v.Reason != c.Err.Error() {
			t.Fatalf("verdict %+v, %v", v, err)
		}
		told := v.Untold(due.Ticket, nil)
		if !strings.Contains(told.Comment, "`"+boundedLine(v.Reason)+"`") || told.Note == nil || !strings.Contains(told.Note.Body, "`"+boundedLine(v.Reason)+"`") {
			t.Errorf("missing %q from comment or note", v.Reason)
		}
		for _, reason := range []string{"", " \n" + string(rune(0x200b)), strings.Repeat("x", 4097)} {
			v.Reason = reason
			if v.check(v.Ticket) == nil {
				t.Errorf("accepted reason %q", reason)
			}
		}
		if v.Reason, v.ReasonTooLong = "disk full", true; v.check(v.Ticket) == nil {
			t.Error("accepted a reason beside the word that it was too long to keep")
		}
	}
}
