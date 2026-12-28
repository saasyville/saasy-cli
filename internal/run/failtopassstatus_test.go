package run

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/testutil"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// What a night did is read from the check's own files: the machine tests made
// in it, the verdicts that ended since its work began, the first ahead, and the
// tickets that lost it. A group kept from an earlier night, an earlier verdict,
// and a night that another ticket lost are not of it, and a verdict's file that
// does not read costs the others nothing.
func TestWhatTheLastNightDidIsReadFromTheChecksOwnFiles(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	began := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	for n, minutes := range map[int]int{1: 30, 2: 0, 3: -1} {
		v := aVerdict()
		v.Ticket, v.EndedAt = nightTicket(n), began.Add(time.Duration(minutes)*time.Minute)
		v.BeganAt = v.EndedAt.Add(-time.Second)
		if err := v.write(m.f.Paths, "proj"); err != nil {
			t.Fatal(err)
		}
	}
	m.plant(m.f.Paths.FailToPassVerdict("proj", nightTicket(4)), "{")
	n := &FailToPassNights{
		Version: 1, Night: "2026-12-02", NightBefore: "2026-11-30", BeganAt: began,
		Groups: []FailToPassGroupNight{
			{FailToPassShare: FailToPassShare{Repository: "api", Preset: "go", ExtraEnv: map[string]string{"B": "a value", "A": ""}, AppleBuildTools: true}, Test: MachineTestPassed},
			{FailToPassShare: FailToPassShare{Repository: "web", Preset: "go"}},
		},
		Tickets: map[string][]string{nightTicket(6): {"2026-12-02"}, nightTicket(5): {"2026-11-30", "2026-12-02"}, nightTicket(7): {"2026-11-30"}},
	}
	last, unread := n.LastNight(m.f.Paths, "proj")
	var given []string
	for _, v := range last.Verdicts {
		given = append(given, v.Ticket)
	}
	if !slices.Equal(given, []string{nightTicket(2), nightTicket(1)}) || !slices.Equal(last.Lost, []string{nightTicket(5), nightTicket(6)}) || last.Night != "2026-12-02" || !last.BeganAt.Equal(began) {
		t.Errorf("the last night is %+v", last)
	}
	if len(last.MachineTests) != 1 || last.MachineTests[0].Repository != "api" || !slices.Equal(last.MachineTests[0].ExtraEnv, []string{"A", "B"}) {
		t.Errorf("its machine tests are %+v", last.MachineTests)
	} else if said := last.MachineTests[0].Said(); strings.Contains(said, "a value") {
		t.Errorf("a machine test is said with a variable's value: %s", said)
	} else {
		testutil.SaysEach(t, "a machine test", said, "api", "preset go", "`A`, `B`", "Apple", string(MachineTestPassed))
	}
	if len(unread) != 1 || !strings.Contains(unread[0].Error(), nightTicket(4)) {
		t.Errorf("not read: %v", unread)
	}
	for night, want := range map[string]bool{"2026-12-02": true, "2026-11-30": true, "2026-12-01": false} {
		if n.Began(night) != want {
			t.Errorf("work of the night %s began: %v", night, !want)
		}
	}
	if (*FailToPassNights)(nil).Began("2026-12-02") {
		t.Error("work of a night began where none ever did")
	}
}

// Each verdict is said with what decided it: for one that is met, that a
// command failed on the code from before the change, as is wanted, and which.
func TestEachVerdictOfANightIsSaidWithWhatDecidedIt(t *testing.T) {
	t.Parallel()
	ended := func(end gate.BaseEnd) []FailToPassCommand {
		return []FailToPassCommand{{Line: "make lint", End: gate.BasePassed}, {Line: "make test", End: end}}
	}
	for name, row := range map[string]struct {
		given FailToPassGiven
		facts []string
	}{
		"met":          {FailToPassGiven{Verdict: FailToPassMet, Commands: ended(gate.BaseFailed)}, []string{"At least one", "test command failed", "code from before the change", "as tests", "of the change should", "`make test` failed", "`make lint` passed"}},
		"a finding":    {FailToPassGiven{Verdict: FailToPassFinding, Commands: ended(gate.BasePassed)}, []string{"Every test command", "passed on the code", "before the change", "nothing shows", "tests need the change"}},
		"skipped":      {FailToPassGiven{Verdict: FailToPassSkipped, Skip: gate.SkipNoTestFile}, []string{"nothing to judge", string(gate.SkipNoTestFile)}},
		"a time limit": {FailToPassGiven{Verdict: FailToPassNotJudged, Commands: ended(gate.BaseTimedOut)}, []string{"`make test` timed out", "`make lint` passed"}},
		"not held":     {FailToPassGiven{Verdict: FailToPassNotJudged, Cannot: CannotNotHeld}, []string{"no longer held", "on this machine"}},
		"the machine":  {FailToPassGiven{Verdict: FailToPassNotJudged, Cannot: CannotMachine, Reason: "disk full"}, []string{"machine's own faults", "not tried again", "`disk full`"}},
		"a long one":   {FailToPassGiven{Verdict: FailToPassNotJudged, Cannot: CannotMachine, ReasonTooLong: true}, []string{"machine's own faults", "too long to keep"}},
	} {
		said := row.given.Said()
		if !strings.HasPrefix(said, string(row.given.Verdict)) {
			t.Errorf("%s lacks its verdict %q in %q", name, row.given.Verdict, said)
		}
		testutil.SaysEach(t, name, said, row.facts...)
	}
}

// What a verdict's file holds of a token, whole or over two lines, is in none of
// what is said of the night.
func TestAVerdictOfANightIsSaidWithNoToken(t *testing.T) {
	t.Parallel()
	p, token := config.Paths{Root: t.TempDir()}, "sk-ant-api03-"+strings.Repeat("Qz", 20)
	v := aVerdict()
	v.Verdict, v.Cannot, v.Reason = FailToPassNotJudged, CannotMachine, "refused: "+token[:25]+"\n"+token[25:]
	v.Commands[0].Line = "make login KEY=" + token
	if err := v.write(p, "proj"); err != nil {
		t.Fatal(err)
	}
	last, unread := (&FailToPassNights{Night: "2026-12-01", BeganAt: v.BeganAt}).LastNight(p, "proj")
	if len(last.Verdicts) != 1 || len(unread) != 0 {
		t.Fatalf("the last night is %+v, %v", last, unread)
	}
	given := last.Verdicts[0]
	testutil.SaysEach(t, "the verdict", given.Said(), "make login KEY=", "On the last night", "an Anthropic token")
	if said := given.Said() + given.Commands[0].Line + given.Reason; strings.Contains(said, "sk-ant") {
		t.Errorf("a token is said: %q", said)
	}
}

// The merged tickets with no verdict are counted by what a night would do with
// each: those to be judged here, those of them that the nights kept say lost
// one, those not known now, two that could not be looked at and one whose own
// file does not read, and another machine's. A judged one is in no count.
func TestTheMergedTicketsThatWaitAreCountedByWhatANightWouldDo(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.merge(1, 10, nil)
	m.merge(2, 20, onBase)
	m.merge(3, 30, failedGate)
	m.merge(4, 40, elsewhere)
	m.merge(5, 50, nil)
	m.merge(6, 60, nil)
	m.merge(8, 80, nil)
	m.plant(m.f.Records.TicketPath(nightTicket(6)), "{")
	m.plant(m.f.Records.TicketPath(nightTicket(7)), "{")
	m.f.lookOnBase = func(_ context.Context, _ gate.Repo, c vcs.Collected) (gate.BaseLook, error) {
		if c.Branch.Ticket == nightTicket(5) || c.Branch.Ticket == nightTicket(8) {
			return gate.BaseLook{}, errors.New("git: the disk went away")
		}
		return gate.BaseLook{Commands: 2}, nil
	}
	night, err := m.f.Night(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	nights := &FailToPassNights{Tickets: map[string][]string{nightTicket(1): {"2026-12-01"}, nightTicket(5): {"2026-12-01"}}}
	for name, row := range map[string]struct {
		nights *FailToPassNights
		read   bool
		lost   string
	}{
		"with a lost night":            {nights, true, "1"},
		"with no night yet":            {nil, true, "0"},
		"with nights that do not read": {nil, false, ""},
	} {
		c := night.count(row.nights, row.read, m.f.Redact)
		lost := ""
		if c.LostANight != nil {
			lost = fmt.Sprint(*c.LostANight)
		}
		if c.Waiting != 2 || lost != row.lost || c.NotKnown != 3 || c.Elsewhere != 1 || !strings.Contains(c.NotKnownWhy, "the disk went away") {
			t.Errorf("%s: %+v, %q lost one", name, c, lost)
		}
	}
	if c := (FailToPassNight{Judged: night.Judged}).count(nights, true, nil); c.Waiting != 0 || *c.LostANight != 0 || c.NotKnown != 0 || c.NotKnownWhy != "" {
		t.Errorf("with every ticket judged: %+v", c)
	}
}
