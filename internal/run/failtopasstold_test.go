package run

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

const mergedPull = "https://host-a.example/o/api/pull/7"

// verdictOf is a verdict whole, with the commands given, whose cause is why
// where it has one.
func verdictOf(end FailToPassEnd, why FailToPassCannot, commands ...FailToPassCommand) *FailToPassVerdict {
	v := aVerdict()
	v.AppleBuildTools = policy.AppleTools{Temp: "/private/user-temp"}.Openings()
	v.Verdict, v.Cannot, v.Commands, v.Pull = end, why, commands, mergedPull
	if end == FailToPassMet {
		v.Folder = ""
	}
	if len(commands) == 0 {
		v.LaidOver, v.AppleBuildTools, v.Folder = nil, nil, ""
	}
	if why == CannotMachine {
		v.Reason = "disk full"
	}
	if why == CannotMergedUnknown || why == CannotNoRunMade {
		v.Run, v.Builder, v.Base, v.Verified = "", "", "", ""
	}
	return v
}

func commandEnded(end gate.BaseEnd, mend gate.Mender) FailToPassCommand {
	return FailToPassCommand{Line: "make test", End: end, Mend: mend}
}

// Each verdict is told as its kind says: a comment on the ticket, a note to
// the Architect, each or neither; and each telling, once written, is kept in
// the verdict's file, which takes none that the verdict does not bring.
func TestEachVerdictIsToldToWhomItConcernsAndOnce(t *testing.T) {
	t.Parallel()
	skipped := verdictOf(FailToPassSkipped, "")
	skipped.Skip = gate.SkipOnlyTests
	passed, late, signal := commandEnded(gate.BasePassed, ""), commandEnded(gate.BaseTimedOut, gate.MenderChief), commandEnded(gate.BaseUnjudged, gate.MenderWork)
	for name, c := range map[string]struct {
		v             *FailToPassVerdict
		existing      bool
		comment, note bool
	}{
		"met":                                 {verdictOf(FailToPassMet, "", commandEnded(gate.BaseFailed, "")), false, true, false},
		"met beside a time-out":               {verdictOf(FailToPassMet, "", late, commandEnded(gate.BaseFailed, "")), false, true, false},
		"a finding":                           {verdictOf(FailToPassFinding, "", passed), false, true, true},
		"a finding of tests for old code":     {verdictOf(FailToPassFinding, "", passed), true, true, false},
		"skipped":                             {skipped, false, false, false},
		"a time-out":                          {verdictOf(FailToPassNotJudged, "", passed, late), false, true, true},
		"a time-out of tests for old code":    {verdictOf(FailToPassNotJudged, "", passed, late), true, true, true},
		"a signal":                            {verdictOf(FailToPassNotJudged, "", passed, signal), false, true, false},
		"the machine's third night":           {verdictOf(FailToPassNotJudged, CannotMachine, passed, commandEnded(gate.BaseNotRun, gate.MenderMachine)), false, true, true},
		"the machine's, with nothing run":     {verdictOf(FailToPassNotJudged, CannotMachine), false, true, true},
		"the merged commit not known":         {verdictOf(FailToPassNotJudged, CannotMergedUnknown), false, true, false},
		"an earlier commit merged":            {verdictOf(FailToPassNotJudged, CannotEarlierMerged), false, true, false},
		"a commit merged whose gate failed":   {verdictOf(FailToPassNotJudged, CannotUngatedMerged), false, true, false},
		"a commit merged that no run made":    {verdictOf(FailToPassNotJudged, CannotNoRunMade), false, true, false},
		"the run's own copy of its record":    {verdictOf(FailToPassNotJudged, CannotCopyGone), false, true, false},
		"the commit not held":                 {verdictOf(FailToPassNotJudged, CannotNotHeld), false, true, false},
		"no builder":                          {verdictOf(FailToPassNotJudged, CannotNoBuilder), false, true, false},
		"the settings at the base not usable": {verdictOf(FailToPassNotJudged, CannotSettings), false, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMerged(t)
			m.tk.TestsForExistingCode = c.existing
			if err := c.v.write(m.f.Paths, "proj"); err != nil {
				t.Fatal(err)
			}
			untold := func() (comment, note bool) {
				t.Helper()
				v, err := ReadFailToPassVerdict(m.f.Paths, "proj", mergedTicket)
				if err != nil {
					t.Fatal(err)
				}
				left := v.Untold(m.tk, nil)
				return left.Comment != "", left.Note != nil
			}
			if comment, note := untold(); comment != c.comment || note != c.note {
				t.Fatalf("it is told by a comment: %v, and a note: %v; want %v, %v", comment, note, c.comment, c.note)
			}
			// A finding of tests for old code can hold a note: the ticket may
			// have been changed since it was written.
			err := m.f.Noted(mergedTicket, "ex-0000009")
			if refused := err != nil; refused != (!c.note && !c.existing) {
				t.Errorf("its note was kept: %v", err)
			}
			if comment, note := untold(); comment != c.comment || note {
				t.Errorf("with its note written, there is left to write a comment: %v, and a note: %v", comment, note)
			}
			if err := m.f.Commented(mergedTicket); (err == nil) != c.comment {
				t.Errorf("its comment was kept: %v", err)
			}
			if comment, note := untold(); comment || note {
				t.Errorf("with both written, there is left to write a comment: %v, and a note: %v", comment, note)
			}
			v, err := ReadFailToPassVerdict(m.f.Paths, "proj", mergedTicket)
			if err != nil || v.CommentedAt.IsZero() == c.comment || c.note && (v.NotedAt.IsZero() || v.Note != "ex-0000009") {
				t.Errorf("the file holds %+v, %v", v, err)
			}
		})
	}
	m := newMerged(t)
	if err := errors.Join(m.f.Commented(mergedTicket)); err == nil {
		t.Error("a comment was kept of a ticket with no verdict")
	}
}

// What a verdict's file says was told is read as strictly as the rest.
func TestAVerdictsFileSaysWhatWasToldWholeOrIsRefused(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)
	for name, change := range map[string]func(v *FailToPassVerdict){
		"a note with no time":        func(v *FailToPassVerdict) { v.Note = "ex-0000009" },
		"a note's time with no note": func(v *FailToPassVerdict) { v.NotedAt = at },
		"a note that is no ticket's": func(v *FailToPassVerdict) { v.NotedAt, v.Note = at, "note 9" },
		"a note of a met verdict": func(v *FailToPassVerdict) {
			*v = *verdictOf(FailToPassMet, "", commandEnded(gate.BaseFailed, ""))
			v.NotedAt, v.Note = at, "ex-0000009"
		},
		"a comment of a skipped one": func(v *FailToPassVerdict) {
			*v = *verdictOf(FailToPassSkipped, "")
			v.Skip, v.CommentedAt = gate.SkipOnlyTests, at
		},
	} {
		v := aVerdict()
		change(v)
		if err := v.check(mergedTicket); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
}

// Each value is said with the facts it stands for: in the comment, and in the
// note where the verdict brings one.
func TestTheWordsOfATellingCarryTheFactsOfTheirValues(t *testing.T) {
	t.Parallel()
	tk := &ticket.Ticket{ID: mergedTicket, Title: "the ticket's title"}
	passed, late := commandEnded(gate.BasePassed, ""), commandEnded(gate.BaseTimedOut, gate.MenderChief)
	for name, c := range map[string]struct {
		v     *FailToPassVerdict
		facts []string
	}{
		"met":                          {verdictOf(FailToPassMet, "", commandEnded(gate.BaseFailed, "")), []string{"met", "failed", "before the change", "`make test` failed", "`a_test.go`"}},
		"a finding":                    {verdictOf(FailToPassFinding, "", passed), []string{"finding", "passed", "before the change", "`make test` passed", "`a_test.go`"}},
		"a time-out":                   {verdictOf(FailToPassNotJudged, "", late), []string{"not judged", "`make test` timed out", "Chief", "`a_test.go`"}},
		"a signal":                     {verdictOf(FailToPassNotJudged, "", commandEnded(gate.BaseUnjudged, gate.MenderWork)), []string{"not judged", "`make test` was ended by a signal"}},
		"the machine's, unjudged":      {verdictOf(FailToPassNotJudged, CannotMachine, commandEnded(gate.BaseUnjudged, gate.MenderMachine)), []string{"not judged", "3 nights", "disk full", "machine", "`make test` could not be judged"}},
		"the machine's, not run":       {verdictOf(FailToPassNotJudged, CannotMachine, commandEnded(gate.BaseNotRun, gate.MenderMachine)), []string{"not judged", "3 nights", "disk full", "`make test` was never started"}},
		"the merged commit not known":  {verdictOf(FailToPassNotJudged, CannotMergedUnknown), []string{"not judged", "do not say which commit"}},
		"an earlier commit":            {verdictOf(FailToPassNotJudged, CannotEarlierMerged), []string{"not judged", "earlier run's"}},
		"a commit whose gate failed":   {verdictOf(FailToPassNotJudged, CannotUngatedMerged), []string{"not judged", "gate failed or never ended"}},
		"a commit no run made":         {verdictOf(FailToPassNotJudged, CannotNoRunMade), []string{"not judged", "no run"}},
		"the own copy gone":            {verdictOf(FailToPassNotJudged, CannotCopyGone), []string{"not judged", "copy", "record", "gone"}},
		"the commit not held":          {verdictOf(FailToPassNotJudged, CannotNotHeld), []string{"not judged", "no longer held"}},
		"no builder":                   {verdictOf(FailToPassNotJudged, CannotNoBuilder), []string{"not judged", "Builder", "charter"}},
		"the base's settings unusable": {verdictOf(FailToPassNotJudged, CannotSettings), []string{"not judged", "settings", "before the change"}},
	} {
		if err := c.v.check(mergedTicket); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		told := TellFailToPass(c.v, tk, nil)
		for _, fact := range c.facts {
			if !strings.Contains(told.Comment, fact) {
				t.Errorf("%s: the comment lacks %q:\n%s", name, fact, told.Comment)
			}
		}
		opened := func(text string) bool {
			return !strings.Contains(text, "/private/user-temp") && strings.Contains(text, "under the user's temp folder") &&
				strings.Contains(text, "`swbuild.tmp.**`") && strings.Contains(text, "`TemporaryItems/NSIRD_xcodebuild_**`")
		}
		if len(c.v.AppleBuildTools) > 0 && !opened(told.Comment) {
			t.Errorf("%s: the comment does not say what was opened:\n%s", name, told.Comment)
		}
		if len(c.v.AppleBuildTools) == 0 && strings.Contains(told.Comment, "Apple") {
			t.Errorf("%s: the comment says something was opened:\n%s", name, told.Comment)
		}
		if told.Note == nil {
			continue
		}
		if len(c.v.AppleBuildTools) > 0 && !opened(told.Note.Body) {
			t.Errorf("%s: the note does not name the openings under the temp folder", name)
		}
		for _, fact := range append(c.facts, mergedTicket, mergedPull, "the ticket's title", c.v.Folder) {
			if !strings.Contains(told.Note.Body, fact) {
				t.Errorf("%s: the note lacks %q:\n%s", name, fact, told.Note.Body)
			}
		}
		if !strings.Contains(told.Note.Title, mergedTicket) {
			t.Errorf("%s: the note's title is %q", name, told.Note.Title)
		}
	}
	existing := TellFailToPass(verdictOf(FailToPassFinding, "", passed), &ticket.Ticket{ID: mergedTicket, TestsForExistingCode: true}, nil)
	if !strings.Contains(existing.Comment, "existed already") {
		t.Errorf("the comment on a ticket of tests for old code:\n%s", existing.Comment)
	}
	noPull := verdictOf(FailToPassFinding, "", passed)
	noPull.Pull = ""
	if note := TellFailToPass(noPull, tk, nil).Note; note == nil || !strings.Contains(note.Body, "the records name none") {
		t.Errorf("with no pull request known, the note is %+v", note)
	}
}

// A test file's name and a command's line are the branch's to choose: each
// stands in a comment and a note as one bounded code span, which it can
// neither end nor break out of onto a line of its own.
func TestNoNameOrCommandInATellingPosesAsSaasysOwnWords(t *testing.T) {
	t.Parallel()
	const pose = "Fail-to-pass check: met."
	hostile := "a`\n\n" + pose + "\r" + string(rune(0x2028)) + string(rune(0x202e)) + "`_test.go"
	v := verdictOf(FailToPassFinding, "", FailToPassCommand{Line: "make `test`\n" + pose, End: gate.BasePassed})
	v.LaidOver = []string{hostile, strings.Repeat("n", 5000) + "_test.go", string(rune(0x200b))}
	for i := range 500 {
		v.LaidOver = append(v.LaidOver, fmt.Sprintf("%d_test.go", i))
		v.Commands = append(v.Commands, FailToPassCommand{Line: fmt.Sprintf("make tier-%d", i), End: gate.BasePassed})
	}
	v.Pull, v.Folder = "pull"+hostile, "/folder"+hostile
	told := TellFailToPass(v, &ticket.Ticket{ID: mergedTicket, Title: "a title`\n" + pose}, nil)
	v.Verdict, v.Cannot, v.Reason = FailToPassNotJudged, CannotMachine, "reason"+hostile
	machine := TellFailToPass(v, &ticket.Ticket{}, nil)
	for _, fact := range []string{"pulla'", "/foldera'", "reasona'"} {
		if !strings.Contains(machine.Note.Body, fact) {
			t.Errorf("machine note lost %q", fact)
		}
	}
	for name, text := range map[string]string{"comment": told.Comment, "note": told.Note.Body, "machine comment": machine.Comment, "machine note": machine.Note.Body} {
		if !strings.Contains(text, "`"+strings.Repeat("n", toldRunes)+"...`") {
			t.Errorf("the %s does not cut one name at the bound", name)
		}
		for i, line := range strings.Split(text, "\n") {
			// Out of the code spans, which are every second part, only saasy's
			// own words are left.
			parts := strings.Split(line, "`")
			if len(parts)%2 != 1 {
				t.Errorf("the %s's line %d leaves a code span open: %q", name, i+1, line)
			}
			for j := 0; j < len(parts); j += 2 {
				if strings.Contains(parts[j], pose) {
					t.Errorf("the %s's line %d says as its own %q", name, i+1, pose)
				}
			}
			if strings.ContainsFunc(line, func(r rune) bool { return r == '\r' || r == 0x2028 || r == 0x202e || r == 0x200b }) {
				t.Errorf("the %s's line %d holds a character that no one sees: %q", name, i+1, line)
			}
		}
		if !strings.Contains(text, "and 483 more") || !strings.Contains(text, "and 481 more") || len(text) > 20000 {
			t.Errorf("the %s is not bounded with how many more there are: %d bytes", name, len(text))
		}
	}
}

// Failed machine tests of a group bring one note, with what each test gave,
// and none again, whatever the nights between, until one of the group has
// passed; another group's bring their own.
func TestAGroupsFailedMachineTestsAreToldOnceUntilOnePasses(t *testing.T) {
	t.Parallel()
	m, due := counted(t)
	share := due.Look.share()
	other := share
	other.AppleBuildTools, other.ExtraEnv = true, map[string]string{"APP_MODE": "a-value"}
	failed := FailToPassMachineTest{End: MachineTestNone, Tests: []FailToPassMachineTry{
		{Ticket: nightTicket(2), Commit: strings.Repeat("2", 40), Folder: "/r/machine/2", Report: machineReported(gate.MachineFailed, gate.BaseFailed, "")},
		{Ticket: nightTicket(1), Commit: strings.Repeat("1", 40), Err: errors.New("the sandbox is gone")},
	}}
	keep := func(share FailToPassShare, test FailToPassMachineTest) {
		t.Helper()
		if err := m.f.KeepMachineTest(share, test); err != nil {
			t.Fatal(err)
		}
	}
	m.begin(1, due, "")
	if err := m.f.MachineNoted(share); err == nil {
		t.Error("a note was kept with no machine test made")
	}
	keep(share, failed)
	note := m.nights().group(share).MachineNote(nil)
	if note == nil {
		t.Fatal("the first failed tests bring no note")
	}
	for _, fact := range []string{"`api`", "`go`", nightTicket(2), "2222222222", "`make test` failed", "/r/machine/2", nightTicket(1), "the sandbox is gone", "wait"} {
		if !strings.Contains(note.Body, fact) {
			t.Errorf("the note lacks %q:\n%s", fact, note.Body)
		}
	}
	restarted := &FailToPass{Paths: m.f.Paths, Charter: m.f.Charter}
	for _, day := range []int{1, 2} {
		n, err := restarted.BeginNight(aNight(day), aNight(day))
		if err != nil || len(n.UntoldGroups()) != 1 {
			t.Fatalf("night %d after restart: %+v, %v", day, n, err)
		}
		g := n.UntoldGroups()[0]
		if got := g.MachineNote(nil); !g.is(share) || got == nil || *got != *note || day == 2 && g.Test != "" {
			t.Errorf("night %d has %+v and note %+v", day, g, got)
		}
	}
	keep(share, failed)
	if m.nights().group(share).MachineNote(nil) == nil {
		t.Error("a note that was not written is not given again")
	}
	if err := m.f.MachineNoted(share); err != nil {
		t.Fatal(err)
	}
	if m.nights().group(share).MachineNote(nil) != nil {
		t.Error("the same night brings a second note")
	}
	m.begin(3, due, "")
	keep(share, failed)
	if m.nights().group(share).MachineNote(nil) != nil {
		t.Error("the next night brings a second note")
	}
	keep(other, failed)
	if note := m.nights().group(other).MachineNote(nil); note == nil || !strings.Contains(note.Body, "apple_build_tools") || !strings.Contains(note.Body, "APP_MODE") || strings.Contains(note.Body, "a-value") {
		t.Errorf("another group's note is %+v", note)
	}
	passed := FailToPassMachineTest{End: MachineTestPassed}
	m.begin(4, due, "")
	keep(share, passed)
	keep(other, passed)
	keep(share, FailToPassMachineTest{End: MachineTestStopped})
	if m.nights().group(share).MachineNote(nil) != nil || len(m.nights().UntoldGroups()) != 0 {
		t.Error("a machine test that passed, or was stopped, brings a note")
	}
	if err := m.f.MachineNoted(share); err == nil {
		t.Error("a note was kept of a machine test that passed")
	}
	m.begin(5, due, "")
	keep(share, failed)
	if m.nights().group(share).MachineNote(nil) == nil {
		t.Error("after one that passed, failed tests bring no note")
	}
	unread := FailToPassMachineTest{End: MachineTestNone, Tests: []FailToPassMachineTry{{Ticket: nightTicket(1), Commit: strings.Repeat("1", 40),
		Report: gate.MachineReport{Verdict: gate.MachineNotJudged, Results: []gate.Result{{Detail: "the settings could not be read"}}}}}}
	keep(share, unread)
	if note := m.nights().group(share).MachineNote(nil); note == nil || !strings.Contains(note.Body, "no test command was run") || !strings.Contains(note.Body, "the settings could not be read") {
		t.Errorf("with no command run the note is %+v", note)
	}
}

// Two failures of one group that are alike in everything but their nights,
// with a pass between them, have notes in other words, so that the second is
// not taken for the first.
func TestAFailureAfterAPassHasANoteInWordsOfItsOwn(t *testing.T) {
	t.Parallel()
	m, due := counted(t)
	share := due.Look.share()
	var notes []FailToPassNote
	for _, night := range []int{1, 3} {
		m.begin(night, due, MachineTestNone)
		note := m.nights().group(share).MachineNote(nil)
		if note == nil || !strings.Contains(note.Body, aNight(night).Format(time.DateOnly)) {
			t.Fatalf("the note does not name night %d: %+v", night, note)
		}
		notes = append(notes, *note)
		m.begin(night+1, due, MachineTestPassed)
	}
	if notes[0] == notes[1] {
		t.Errorf("two failures have one note's words: %+v", notes[0])
	}
}

// What was told is marked in the file as it stands by then, and only where
// that still holds what was told.
func TestWhatWasToldIsMarkedOnlyWhereItStillStands(t *testing.T) {
	t.Parallel()
	verdict := func(m *merged, change func(v *FailToPassVerdict)) *FailToPassVerdict {
		m.t.Helper()
		v := aVerdict()
		change(v)
		if err := v.write(m.f.Paths, "proj"); err != nil {
			m.t.Fatal(err)
		}
		read, err := ReadFailToPassVerdict(m.f.Paths, "proj", v.Ticket)
		if err != nil {
			m.t.Fatal(err)
		}
		return read
	}
	mark := func(m *merged, told FailToPassTold, want FailToPassMarked) {
		m.t.Helper()
		if got, err := MarkFailToPassTold(m.f.Paths, "proj", told); got != want || err != nil {
			m.t.Errorf("the mark came to %q, %v; want %q", got, err, want)
		}
	}
	m, due := counted(t)

	// The two marks of one verdict are each made on what the other left.
	v := verdict(m, func(*FailToPassVerdict) {})
	mark(m, FailToPassTold{Verdict: v}, ToldMarked)
	mark(m, FailToPassTold{Verdict: v, Note: "ex-0000009"}, ToldMarked)
	if got, err := ReadFailToPassVerdict(m.f.Paths, "proj", v.Ticket); err != nil || got.CommentedAt.IsZero() || got.NotedAt.IsZero() || got.Note != "ex-0000009" {
		t.Errorf("with both told the file holds %+v, %v", got, err)
	}
	again := verdict(m, func(v *FailToPassVerdict) { v.EndedAt = v.EndedAt.Add(time.Hour) })
	mark(m, FailToPassTold{Verdict: v}, ToldReplaced)
	if got, err := ReadFailToPassVerdict(m.f.Paths, "proj", v.Ticket); err != nil || !reflect.DeepEqual(got, again) {
		t.Errorf("another verdict in its place was changed to %+v, %v", got, err)
	}
	if err := os.Remove(m.f.Paths.FailToPassVerdict("proj", v.Ticket)); err != nil {
		t.Fatal(err)
	}
	mark(m, FailToPassTold{Verdict: v}, ToldReplaced)

	share := due.Look.share()
	mark(m, FailToPassTold{Group: &FailToPassGroupNight{FailToPassShare: share}}, ToldReplaced)
	m.begin(1, due, MachineTestNone)
	first := m.nights().UntoldGroups()[0]
	m.begin(2, due, MachineTestNone)
	mark(m, FailToPassTold{Group: &first, Note: "ex-0000008"}, ToldReplaced)
	second := m.nights().UntoldGroups()
	if len(second) != 1 || second[0].Pending[0].Night != "2026-12-02" {
		t.Fatalf("the failure that took the first one's place is %+v", second)
	}
	mark(m, FailToPassTold{Group: &second[0], Note: "ex-0000009"}, ToldMarked)
	if g := m.nights().group(share); !g.Told || len(g.Pending) != 0 {
		t.Errorf("with its note told the group is %+v", g)
	}

	m.plant(m.f.Paths.FailToPassNights("proj"), "{")
	if got, err := MarkFailToPassTold(m.f.Paths, "proj", FailToPassTold{Group: &first}); err == nil || got == ToldMarked {
		t.Errorf("a mark in a file that cannot be read came to %q, %v", got, err)
	}
}

// A night's call gives as untold the judged tickets whose verdict has
// something left to write, and no other.
func TestANightGivesTheVerdictsNotToldYet(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	for n := 1; n <= 5; n++ {
		m.merge(n, 10*n, nil)
	}
	m.merge(6, 60, onBase)
	skipped := verdictOf(FailToPassSkipped, "")
	skipped.Skip = gate.SkipOnlyTests
	passed := commandEnded(gate.BasePassed, "")
	for n, v := range map[int]*FailToPassVerdict{
		1: verdictOf(FailToPassFinding, "", passed), 2: verdictOf(FailToPassFinding, "", passed), 3: verdictOf(FailToPassFinding, "", passed),
		4: skipped,
	} {
		v.Ticket = nightTicket(n)
		if err := v.write(m.f.Paths, "proj"); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(m.f.Commented(nightTicket(2)), m.f.Commented(nightTicket(3)), m.f.Noted(nightTicket(3), "ex-0000009")); err != nil {
		t.Fatal(err)
	}
	night, err := m.f.Night(t.Context())
	if err != nil || !slices.Equal(idsOf(night.Untold), []string{nightTicket(1), nightTicket(2)}) || len(night.Judged) != 5 {
		t.Fatalf("untold: %v of %v, %v", idsOf(night.Untold), idsOf(night.Judged), err)
	}
	if left := night.Untold[1].Look.Verdict.Untold(night.Untold[1].Ticket, nil); left.Comment != "" || left.Note == nil {
		t.Errorf("of the one whose comment was written, there is left %+v", left)
	}
}

// A verdict names its pull request, as the records' run that names the merge
// has it, made one line that prints.
func TestAVerdictNamesThePullRequestOfTheMerge(t *testing.T) {
	t.Parallel()
	m := newMerged(t)
	m.ran(mergedRunA, 0, func(rec *ticket.RunRecord, own bool) {
		if !own {
			rec.PRURL = mergedPull + "\n"
		}
	})
	got := m.f.Check(t.Context(), m.tk)
	kept, err := ReadFailToPassVerdict(config.Paths{Root: m.f.Paths.Root}, "proj", mergedTicket)
	if got.End != FailToPassMet || err != nil || kept == nil || kept.Pull != mergedPull {
		t.Errorf("the check ended as %q, %v, and the file holds %+v, %v", got.End, got.Err, kept, err)
	}
}

func TestTheTwentyFirstCommandThatExplainsAVerdictIsNamed(t *testing.T) {
	t.Parallel()
	for _, last := range []FailToPassCommand{{Line: "slow", End: gate.BaseTimedOut, Mend: gate.MenderChief}, {Line: "broken", End: gate.BaseFailed}} {
		v := verdictOf(FailToPassMet, "", last)
		if last.End == gate.BaseTimedOut {
			v.Verdict, v.Folder = FailToPassNotJudged, "/r/try"
		}
		v.Commands = slices.Repeat([]FailToPassCommand{commandEnded(gate.BasePassed, "")}, 20)
		v.Commands = append(v.Commands, last)
		v.LaidOver = slices.Repeat([]string{"a_test.go"}, 21)
		told := TellFailToPass(v, &ticket.Ticket{}, nil)
		texts := []string{told.Comment}
		if last.End == gate.BaseTimedOut {
			texts = append(texts, told.Note.Body)
		}
		for _, text := range texts {
			first := strings.Index(text, "`"+last.Line+"`")
			if first < 0 || first > strings.Index(text, "`make test`") || strings.Count(text, "verdict's file") != 2 || strings.Count(text, "and 1 more") != 2 {
				t.Errorf("after %s: %s", last.End, text)
			}
		}
	}
}

// A command's line longer than the bound is cut in a note, a finding's and a
// failed machine test's.
func TestACommandsLineLongerThanTheBoundIsCutInANote(t *testing.T) {
	t.Parallel()
	line := strings.Repeat("c", toldRunes+1)
	finding := TellFailToPass(verdictOf(FailToPassFinding, "", FailToPassCommand{Line: line, End: gate.BasePassed}), &ticket.Ticket{ID: mergedTicket}, nil)
	machine := FailToPassGroupNight{FailToPassShare: FailToPassShare{Repository: "api", Preset: "go"}, Test: MachineTestNone,
		Pending: []FailToPassFailure{{Ticket: nightTicket(1), Commit: strings.Repeat("1", 40), Commands: []FailToPassCommand{{Line: line, End: gate.BaseFailed}}}}}
	for name, note := range map[string]*FailToPassNote{"a finding's": finding.Note, "a machine test's": machine.MachineNote(nil)} {
		if note == nil || !strings.Contains(note.Body, "`"+strings.Repeat("c", toldRunes)+"...`") || strings.Contains(note.Body, line) {
			t.Errorf("%s note is %+v", name, note)
		}
	}
}

func TestSecretsAreRemovedAfterCleaningAndBeforeAnyCut(t *testing.T) {
	t.Parallel()
	m, due := thirdNight(t)
	secret := strings.Repeat("x", toldRunes-4) + "token\nvalue"
	m.f.Redact = func(line string) string {
		return strings.ReplaceAll(line, "token value", "ok")
	}
	check := func(text string, count int) {
		t.Helper()
		if strings.Contains(text, "toke") || strings.Count(text, "xxxxok") != count {
			t.Errorf("expected %d complete replacements in %q", count, text)
		}
	}
	v := verdictOf(FailToPassFinding, "", FailToPassCommand{Line: secret, End: gate.BasePassed})
	v.Pull, v.Folder, v.LaidOver = secret, secret, []string{secret}
	told := TellFailToPass(v, &ticket.Ticket{Title: secret}, m.f.Redact)
	check(told.Comment, 2)
	check(told.Note.Body, 5)

	c := FailToPassChecked{End: FailToPassMachine, Err: errors.New(secret), BeganAt: aNight(3)}
	check(m.f.CheckResult(c).Reason, 1)
	if _, err := m.f.CountEnd(due, c); err != nil {
		t.Fatal(err)
	}
	kept, err := ReadFailToPassVerdict(m.f.Paths, "proj", due.Ticket.ID)
	if err != nil || kept == nil {
		t.Fatal(err)
	}
	check(kept.Reason, 1)
	test := FailToPassMachineTest{End: MachineTestNone, Tests: []FailToPassMachineTry{
		{Ticket: due.Ticket.ID, Commit: due.Look.run.VerifiedCommit, Err: c.Err, Folder: secret},
		{Ticket: nightTicket(2), Commit: strings.Repeat("2", 40), Report: gate.MachineReport{Commands: []gate.BaseCommand{{Line: secret, End: gate.BaseFailed}}}},
	}}
	check(m.f.MachineResult(test).Reason, 1)
	if err := m.f.KeepMachineTest(due.Look.share(), test); err != nil {
		t.Fatal(err)
	}
	g := m.nights().UntoldGroups()[0]
	raw, err := encodeKept(g)
	if err != nil {
		t.Fatal(err)
	}
	check(string(raw), 3)
	check(g.MachineNote(nil).Body, 3)
}

// A text of another's goes whole from the call that keeps it, which holds no
// secret, to the note and the comment of a daemon that holds them: a failed
// machine test's command line, its folder, and its reason, and the reason of a
// last night's verdict. So a secret that a cut would halve is taken out, and a
// token that stands over two lines too. A text past 4,096 characters is kept in
// no part, one with nothing that prints too, and said to have been too long,
// which a text that holds those very words is not.
func TestATextTheCallKeepsLosesItsSecretsWhereTheDaemonTellsIt(t *testing.T) {
	t.Parallel()
	secret, token := "a-held-secret-of-the-daemon's", "sk-ant-api03-"+strings.Repeat("Qz", 20)
	daemon := FailToPassRedact(Secrets{Accounts: map[string]runner.Secret{"PLAN_KEY": runner.Secret(secret)}}.Redact)
	for name, c := range map[string]struct {
		text        string
		tooLong     bool
		says, never string
	}{
		"a secret across the cut":     {strings.Repeat("x", 190) + secret, false, "xx[the accou", "a-he"},
		"a token over two lines":      {"make login " + token[:25] + "\n" + token[25:], false, "an Anthropic token", "sk-ant"},
		"two lines past a name's":     {strings.Repeat("z", 100) + "\n" + strings.Repeat("z", 100), false, "`" + strings.Repeat("z", 100) + " zz", tooLongToKeep},
		"two lines at the bound":      {strings.Repeat("é", 2000) + "\n" + strings.Repeat("é", 2095), false, strings.Repeat("é", 200) + "...", tooLongToKeep},
		"a text past the bound":       {strings.Repeat("y", 4097), true, tooLongToKeep, "yy"},
		"a secret past that bound":    {strings.Repeat("y", 4090) + secret, true, tooLongToKeep, "yy"},
		"nothing that prints past it": {strings.Repeat("\n", 4097), true, tooLongToKeep, "``"},
		"the words for one too long":  {tooLongToKeep, false, "`" + tooLongToKeep + "`", "yy"},
	} {
		want := c.text
		if c.tooLong {
			want = ""
		}
		m, due := thirdNight(t)
		if _, err := m.f.CountEnd(due, FailToPassChecked{End: FailToPassMachine, BeganAt: aNight(3), Err: errors.New(c.text)}); err != nil {
			t.Fatal(err)
		}
		v, err := ReadFailToPassVerdict(m.f.Paths, "proj", due.Ticket.ID)
		if err != nil || v == nil || v.Reason != want || v.ReasonTooLong != c.tooLong {
			t.Fatalf("%s: the verdict's file holds %+v, %v", name, v, err)
		}
		if err := m.f.KeepMachineTest(due.Look.share(), FailToPassMachineTest{End: MachineTestNone, Tests: []FailToPassMachineTry{
			{Ticket: nightTicket(1), Commit: strings.Repeat("1", 40), Folder: c.text, Report: gate.MachineReport{Commands: []gate.BaseCommand{{Line: c.text, End: gate.BaseFailed}}}},
			{Ticket: nightTicket(2), Commit: strings.Repeat("2", 40), Err: errors.New(c.text)},
		}}); err != nil {
			t.Fatal(err)
		}
		g := m.nights().UntoldGroups()[0]
		if first, second := g.Pending[0], g.Pending[1]; first.Folder != want || first.Commands[0].Line != want || second.Reason != want ||
			first.FolderTooLong != c.tooLong || first.Commands[0].LineTooLong != c.tooLong || second.ReasonTooLong != c.tooLong {
			t.Errorf("%s: the nights' file holds %+v", name, g.Pending)
		}
		verdict := v.Untold(due.Ticket, daemon)
		for where, told := range map[string]struct {
			text  string
			times int
		}{"the comment": {verdict.Comment, 1}, "the verdict's note": {verdict.Note.Body, 1}, "the machine test's note": {g.MachineNote(daemon).Body, 3}} {
			if strings.Count(told.text, c.says) != told.times || strings.Contains(told.text, c.never) {
				t.Errorf("%s: %s says\n%s", name, where, told.text)
			}
		}
	}
}

func TestAMachineNoteAndShareLeaveOutRemoteCredentials(t *testing.T) {
	t.Parallel()
	m, due := counted(t)
	m.begin(1, due, "")
	for remote, want := range map[string]string{
		"ssh://person@host-a.example/o/api.git":            "host-a.example/o/api",
		"https://person:password@host-a.example/o/api.git": "api",
		"/private/person/api.git":                          "api",
	} {
		due.Look.builder.Remote = remote
		share := due.Look.share()
		m.begin(1, due, MachineTestNone)
		g := m.nights().group(share)
		raw, err := encodeKept(g)
		if err != nil || strings.Contains(string(raw), "person") || strings.Contains(string(raw), "password") {
			t.Fatalf("unsafe share %s, %v", raw, err)
		}
		note := g.MachineNote(nil)
		if note == nil || !strings.Contains(note.Body, "`"+want+"`") {
			t.Errorf("wanted repository %q in %+v", want, note)
		}
	}
	if len(m.nights().Groups) != 3 {
		t.Error("repositories of the same name shared a machine test")
	}
}
