package run

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// nightsAllowed is how many nights the machine's own faults may keep a ticket
// from its verdict: at the last of them it gets one that says so
// (CannotMachine). With no such end, a ticket whose check always breaks would
// take its share of every night.
const nightsAllowed = 3

// FailToPassNights is what the check keeps from one night to the next, in one
// file for the project (config.Paths.FailToPassNights), which holds one JSON
// object that saasy writes and decides by.
//
// Each call that changes it reads the file, and writes it whole. No lock keeps
// two apart: one process works a project's night at a time.
type FailToPassNights struct {
	Version int `json:"version"`
	// Night is the night the file is of, by the date the night starts on.
	Night string `json:"night"`
	// Groups are those whose machine test was made this night, or whose failed
	// tests still await a pass, whether told of or not.
	Groups []FailToPassGroupNight `json:"groups,omitempty"`
	// Tickets are, for each ticket with no verdict yet, the nights on which its
	// check ended as the machine's or at the bound, each once.
	Tickets map[string][]string `json:"tickets,omitempty"`
}

// FailToPassGroupNight is one group's machine test this night: Test is what it
// came to, empty where none was made yet, and Told whether a note of failed
// tests was written and no test of the group has passed since.
type FailToPassGroupNight struct {
	FailToPassShare
	Test FailToPassMachineEnd `json:"test,omitempty"`
	Told bool                 `json:"told,omitempty"`
	// Pending holds the facts of the failed tests until a note or a pass.
	Pending []FailToPassFailure `json:"pending,omitempty"`
}

// FailToPassFailure keeps what a machine test's note needs after a restart.
type FailToPassFailure struct {
	Ticket   string              `json:"ticket"`
	Commit   string              `json:"commit"`
	Commands []FailToPassCommand `json:"commands,omitempty"`
	Reason   string              `json:"reason,omitempty"`
	Folder   string              `json:"folder,omitempty"`
}

// UntoldGroups gives the entries whose failed tests still need a note.
func (n *FailToPassNights) UntoldGroups() []FailToPassGroupNight {
	var out []FailToPassGroupNight
	for _, g := range n.Groups {
		if len(g.Pending) > 0 {
			out = append(out, g)
		}
	}
	return out
}

// ReadFailToPassNights reads a project's nights, nil where no night began yet.
// A file that cannot be read, or does not hold what it must, is an error that
// names it, never no count: the nights counted so far would be lost unseen.
func ReadFailToPassNights(p config.Paths, project string) (*FailToPassNights, error) {
	path := p.FailToPassNights(project)
	raw, err := safefs.Read(path, failToPassMax)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var n FailToPassNights
	if err == nil {
		err = decodeKept(raw, &n, n.check)
	}
	if err != nil {
		return nil, fmt.Errorf("the file of the nights %s: %w", path, err)
	}
	return &n, nil
}

// write writes the nights to their file whole, or leaves it as it was: what
// the reader would refuse is not written.
func (n *FailToPassNights) write(p config.Paths, project string) error {
	path := p.FailToPassNights(project)
	raw, err := encodeKept(n)
	if err == nil {
		var again FailToPassNights
		err = decodeKept(raw, &again, again.check)
	}
	if err != nil {
		return fmt.Errorf("the file of the nights %s is not written: %w", path, err)
	}
	return writeKept(path, raw)
}

// isNight tells whether s is a date as the file writes one.
func isNight(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

// check holds the nights to what their file holds.
func (n *FailToPassNights) check() error {
	switch {
	case n.Version != failToPassVersion:
		return fmt.Errorf("its version is %d, and this saasy reads %d", n.Version, failToPassVersion)
	case !isNight(n.Night):
		return fmt.Errorf("its night %q is no date", printable(n.Night))
	}
	for i, g := range n.Groups {
		switch {
		case g.Repository == "" || g.Preset == "":
			return fmt.Errorf("its group %d names no repository or no preset", i+1)
		case n.group(g.FailToPassShare) != &n.Groups[i]:
			return fmt.Errorf("its group %d is there twice", i+1)
		case g.Test == MachineTestPassed:
			if g.Told || len(g.Pending) != 0 {
				return fmt.Errorf("its group %d keeps failures after a pass", i+1)
			}
		case g.Test != "" && g.Test != MachineTestNone:
			return fmt.Errorf("its group %d has an unknown machine test result", i+1)
		case g.Told == (len(g.Pending) > 0) || len(g.Pending) > machineTests:
			return fmt.Errorf("its group %d does not say which failed tests remain to be told", i+1)
		}
		for _, failed := range g.Pending {
			if !ticket.ValidID(failed.Ticket) || !ticket.IsCommit(failed.Commit) ||
				failed.Reason != boundedLine(failed.Reason) || failed.Folder != boundedLine(failed.Folder) {
				return fmt.Errorf("its group %d has an invalid failed test", i+1)
			}
			for _, c := range failed.Commands {
				if c.Line != boundedLine(c.Line) || !c.End.MendedBy(c.Mend) {
					return fmt.Errorf("its group %d has an invalid command", i+1)
				}
			}
		}
	}
	for id, nights := range n.Tickets {
		if !ticket.ValidID(id) || len(nights) == 0 || len(nights) >= nightsAllowed {
			return fmt.Errorf("its count of %q is not of a ticket's nights, 1 to %d", printable(id), nightsAllowed-1)
		}
		for i, night := range nights {
			if !isNight(night) || slices.Contains(nights[:i], night) {
				return fmt.Errorf("its count of ticket %s holds %q, which is no date or is there twice", id, printable(night))
			}
		}
	}
	return nil
}

// group is the entry of the group that shares s, nil where there is none.
func (n *FailToPassNights) group(s FailToPassShare) *FailToPassGroupNight {
	for i := range n.Groups {
		if n.Groups[i].is(s) {
			return &n.Groups[i]
		}
	}
	return nil
}

// Test is what the machine test of the group that shares s came to this
// night, empty where none was made.
func (n *FailToPassNights) Test(s FailToPassShare) FailToPassMachineEnd {
	if g := n.group(s); g != nil {
		return g.Test
	}
	return ""
}

// BeginNight begins the night that starts at start, by the date there, or goes
// on with it where it began already. A new night has no machine test yet; each
// group's failures and each ticket's count go on from the last, but for a
// ticket that has its verdict.
func (f *FailToPass) BeginNight(start time.Time) (*FailToPassNights, error) {
	project := f.Charter.Project
	n, err := ReadFailToPassNights(f.Paths, project)
	if err != nil {
		return nil, err
	}
	night := start.Format(time.DateOnly)
	switch {
	case n == nil:
		n = &FailToPassNights{Version: failToPassVersion}
	case n.Night == night:
		return n, nil
	}
	n.Night = night
	n.Groups = slices.DeleteFunc(n.Groups, func(g FailToPassGroupNight) bool { return g.Test == MachineTestPassed })
	for i := range n.Groups {
		n.Groups[i].Test = ""
	}
	for id := range n.Tickets {
		// One whose verdict's file cannot be read stays: whether it has one is
		// not known.
		if v, err := ReadFailToPassVerdict(f.Paths, project, id); err == nil && v != nil {
			delete(n.Tickets, id)
		}
	}
	return n, n.write(f.Paths, project)
}

// begun are the nights of a night that began, which every change is made in.
func (f *FailToPass) begun() (*FailToPassNights, error) {
	n, err := ReadFailToPassNights(f.Paths, f.Charter.Project)
	if err == nil && n == nil {
		err = errors.New("no night of the fail-to-pass check has begun, so nothing can be kept of it")
	}
	return n, err
}

// KeepMachineTest keeps what a group's machine test came to this night. One
// that the caller stopped says nothing of the machine and is not kept. One
// that passed ends what was told of the group's failed ones.
func (f *FailToPass) KeepMachineTest(share FailToPassShare, test FailToPassMachineTest) error {
	n, err := f.begun()
	if err != nil || test.End == MachineTestStopped {
		return err
	}
	g := n.group(share)
	if g == nil {
		n.Groups = append(n.Groups, FailToPassGroupNight{FailToPassShare: share})
		g = &n.Groups[len(n.Groups)-1]
	}
	if g.Test = test.End; test.End == MachineTestPassed {
		g.Told, g.Pending = false, nil
	} else if !g.Told {
		g.Pending = nil
		for _, try := range test.Tests {
			failed := FailToPassFailure{Ticket: try.Ticket, Commit: try.Commit, Folder: f.Redact.line(try.Folder), Commands: commandsOf(try.Report.Commands)}
			for i, c := range failed.Commands {
				failed.Commands[i].Line = f.Redact.line(c.Line)
			}
			if try.Err != nil || len(failed.Commands) == 0 {
				failed.Reason = f.reportReason(try.Err, try.Report.Results)
			}
			g.Pending = append(g.Pending, failed)
		}
	}
	return n.write(f.Paths, f.Charter.Project)
}

// CountEnd keeps how the check of due ticket t, as the night's call gave it,
// ended. A night counts for the ticket once, whatever its tries, where the
// check ended as the machine's or at the bound, and only where the machine
// test of the ticket's group passed that night: otherwise the fault is known
// already and is no one ticket's. A stop by the caller counts for none, and
// any other end takes the ticket out of the count.
//
// At the last night allowed the ticket gets the report's answer if it has
// one, otherwise CannotMachine. It is written before the count goes, so that
// a stop between the two loses neither.
func (f *FailToPass) CountEnd(t FailToPassTicket, c FailToPassChecked) (*FailToPassVerdict, error) {
	n, err := f.begun()
	if err != nil || c.End == FailToPassCaller {
		return nil, err
	}
	project, id := f.Charter.Project, t.Ticket.ID
	uncounted := func(v *FailToPassVerdict) (*FailToPassVerdict, error) {
		if _, counted := n.Tickets[id]; !counted {
			return v, nil
		}
		delete(n.Tickets, id)
		return v, n.write(f.Paths, project)
	}
	nights := n.Tickets[id]
	switch {
	case c.End != FailToPassMachine && c.End != FailToPassBound:
		return uncounted(nil)
	case n.Test(t.Look.share()) != MachineTestPassed || slices.Contains(nights, n.Night):
		return nil, nil
	case len(nights)+1 < nightsAllowed:
		if n.Tickets == nil {
			n.Tickets = map[string][]string{}
		}
		n.Tickets[id] = append(nights, n.Night)
		return nil, n.write(f.Paths, project)
	}
	// Never over a verdict that stands, or a file that cannot be read.
	switch v, err := ReadFailToPassVerdict(f.Paths, project, id); {
	case err != nil:
		return nil, err
	case v != nil:
		return uncounted(nil)
	}
	v := f.lastVerdict(t, c)
	if err := f.writeVerdict(v); err != nil {
		return nil, err
	}
	if v.Verdict == FailToPassMet {
		f.removeMet(id, c.Folder)
	}
	return uncounted(v)
}

// lastVerdict is the verdict of ticket t at the last night allowed, c
// being that night's check. The night's look supplies the run and commits
// if the check could not repeat it.
func (f *FailToPass) lastVerdict(t FailToPassTicket, c FailToPassChecked) *FailToPassVerdict {
	v := &FailToPassVerdict{
		Version: failToPassVersion, Ticket: t.Ticket.ID, Verdict: FailToPassNotJudged, Cannot: CannotMachine,
		BeganAt: c.BeganAt, EndedAt: f.clock(), Folder: c.Folder,
	}
	if v.EndedAt.Before(v.BeganAt) {
		v.EndedAt = v.BeganAt
	}
	look := t.Look
	if c.Look.Answer == FailToPassDue {
		look = c.Look
	}
	v.isOf(look)
	v.found(c)
	// A failed write can have left a complete answer in the report.
	switch end := endOfFailToPass(false, false, c.Report, nil); end {
	case FailToPassMet, FailToPassFinding, FailToPassNotJudged:
		v.Verdict, v.Cannot = end, ""
		if end == FailToPassMet {
			v.Folder = ""
		}
	}
	setReason := func() {
		v.Reason = f.CheckResult(c).Reason
		if v.Reason == "" {
			v.Reason = "the machine could not complete the check or keep its report"
		}
	}
	if v.Cannot == CannotMachine {
		setReason()
	}
	if v.check(v.Ticket) != nil || v.fits(f.maxVerdict()) != nil {
		// A report no verdict can hold is one way a check ends as the machine's
		// every night, and must not keep this verdict too.
		v.Verdict, v.Cannot, v.Folder = FailToPassNotJudged, CannotMachine, c.Folder
		setReason()
		v.LaidOver, v.Commands = nil, nil
		if v.fits(f.maxVerdict()) != nil {
			// The records can also supply an arbitrarily long address.
			v.Pull = ""
		}
	}
	return v
}
