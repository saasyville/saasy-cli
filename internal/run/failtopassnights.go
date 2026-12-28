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
// Each change reads the file, and writes it whole, so each is made under the
// machine's lock: by a call of Work, or by a daemon that keeps what it told
// (MarkFailToPassTold). One made without it can be undone by Work, or undo what
// Work kept.
type FailToPassNights struct {
	Version int `json:"version"`
	// Night is the night the file is of, by the date the night starts on, and
	// BeganAt when its first call began, which may be before its hours do, since a
	// person can ask for the work early.
	Night   string    `json:"night"`
	BeganAt time.Time `json:"began_at"`
	// NightBefore is the night before it in which work began, absent where none
	// did. Without it, once a night has begun early, nothing would tell whether
	// the night whose hours passed last saw any work.
	NightBefore string `json:"night_before,omitempty"`
	// Working is the piece of work that goes on, written before it begins and
	// gone in the write that keeps its end. One that a later call finds is of a
	// call whose process ended before the work did.
	Working *FailToPassMark `json:"working,omitempty"`
	// Groups are those whose machine test was made this night, or whose failed
	// tests still await a pass, whether told of or not.
	Groups []FailToPassGroupNight `json:"groups,omitempty"`
	// Tickets are, for each ticket with no verdict yet, the nights on which its
	// check ended as the machine's or at the bound, each once.
	Tickets map[string][]string `json:"tickets,omitempty"`
}

// FailToPassMark is a piece of work that goes on: a machine test or a check,
// the ticket and the verified commit it runs on, and since when. A machine
// test holds what its group shares too, since the settings may have changed by
// the time the mark is read.
type FailToPassMark struct {
	Work    FailToPassWork      `json:"work"`
	Ticket  string              `json:"ticket"`
	Commit  string              `json:"commit"`
	Share   *FailToPassShare    `json:"share,omitempty"`
	BeganAt time.Time           `json:"began_at"`
	Opened  []string            `json:"apple_build_tools,omitempty"`
	Earlier []FailToPassFailure `json:"earlier,omitempty"`
	TestID  string              `json:"test_id,omitempty"`
}

// whole tells whether the mark holds what one must.
func (m *FailToPassMark) whole() bool {
	switch m.Work {
	case WorkMachineTest:
		if m.Share == nil || m.Share.Repository == "" || m.Share.Preset == "" {
			return false
		}
	case WorkCheck:
		if m.Share != nil {
			return false
		}
	case WorkLook:
		fallthrough
	default:
		return false
	}
	return ticket.ValidID(m.Ticket) && ticket.IsCommit(m.Commit) && !m.BeganAt.IsZero() &&
		!slices.ContainsFunc(m.Earlier, func(failed FailToPassFailure) bool { return failed.Night != "" || !failed.whole() })
}

// FailToPassGroupNight is one group's machine test this night: Test is what it
// came to, empty where none was made yet. Told means a note was written that
// still covers this failure.
type FailToPassGroupNight struct {
	FailToPassShare
	Test FailToPassMachineEnd `json:"test,omitempty"`
	Told bool                 `json:"told,omitempty"`
	// ToldCut leaves the first failure with a known cause still to be told.
	ToldCut bool `json:"told_cut,omitempty"`
	// Pending holds the facts of the failed tests until a note or a pass.
	Pending []FailToPassFailure `json:"pending,omitempty"`
}

// FailToPassFailure keeps what a machine test's note needs after a restart: its
// commands' lines, its reason, and its folder whole (FailToPassRedact.kept).
type FailToPassFailure struct {
	// Night is the night of the test, by the date it starts on, absent while the
	// group's other test goes on (FailToPassMark.Earlier). It keeps the notes of
	// two failures from having the same words, since a note whose words are in
	// the records already is taken for written.
	Night    string              `json:"night,omitempty"`
	Ticket   string              `json:"ticket"`
	Commit   string              `json:"commit"`
	Commands []FailToPassCommand `json:"commands,omitempty"`
	Reason   string              `json:"reason,omitempty"`
	// Cut is a test whose process ended before the test did, so that nothing
	// more is known of it.
	Cut    bool   `json:"cut_short,omitempty"`
	Folder string `json:"folder,omitempty"`
	// A reason or a folder that was too long to keep, which is then none.
	ReasonTooLong bool `json:"reason_too_long,omitempty"`
	FolderTooLong bool `json:"folder_too_long,omitempty"`
}

// whole tells whether a failure holds what the writer gives one, but for its
// night.
func (failed FailToPassFailure) whole() bool {
	return ticket.ValidID(failed.Ticket) && ticket.IsCommit(failed.Commit) && isKept(failed.Reason, failed.ReasonTooLong) && isKept(failed.Folder, failed.FolderTooLong) &&
		!(failed.Cut && (len(failed.Commands) > 0 || failed.Reason != "" || failed.ReasonTooLong)) &&
		!slices.ContainsFunc(failed.Commands, func(c FailToPassCommand) bool {
			return !isKept(c.Line, c.LineTooLong) || !c.End.MendedBy(c.Mend)
		})
}

func onlyCut(failures []FailToPassFailure) bool {
	return len(failures) > 0 && !slices.ContainsFunc(failures, func(f FailToPassFailure) bool { return !f.Cut })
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
	case n.BeganAt.IsZero():
		return errors.New("it does not say when its night's first call began")
	case n.NightBefore != "" && (!isNight(n.NightBefore) || n.NightBefore == n.Night):
		return fmt.Errorf("its night before %q is no date of another night", printable(n.NightBefore))
	case n.Working != nil && !n.Working.whole():
		return errors.New("the piece of work it says goes on is not one with its ticket, its commit, and when it began")
	}
	for i, g := range n.Groups {
		switch {
		case g.Repository == "" || g.Preset == "":
			return fmt.Errorf("its group %d names no repository or no preset", i+1)
		case g.ToldCut && !g.Told:
			return fmt.Errorf("its group %d names an interruption note without a note", i+1)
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
			if !isNight(failed.Night) || !failed.whole() {
				return fmt.Errorf("its group %d has an invalid failed test", i+1)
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

// BeginNight begins the night that starts at start, by the date there, for a
// call that began at began, or goes on with it where it began already. A new
// night has no machine test yet; each group's failures and each ticket's count
// go on from the last, but for a ticket that has its verdict. Work settles a
// piece of work cut short before it calls this: a check left so would be counted
// for the new night.
func (f *FailToPass) BeginNight(start, began time.Time) (*FailToPassNights, error) {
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
	n.Night, n.NightBefore, n.BeganAt = night, n.Night, began.UTC()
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

// mark keeps that a piece of work begins now on ticket t's verified commit: a
// check, or the machine test of the group that shares share.
func (f *FailToPass) mark(work FailToPassWork, t FailToPassTicket, share *FailToPassShare, earlier []FailToPassFailure) error {
	n, err := f.begun()
	if err != nil {
		return err
	}
	n.Working = &FailToPassMark{Work: work, Ticket: t.Ticket.ID, Commit: t.Look.spec.Collected.Tip, Share: share, BeganAt: f.clock(), Earlier: earlier}
	return n.write(f.Paths, f.Charter.Project)
}

// Keep the machine test's folder ID before creating it, or the check's
// actual openings before the stages start. The next call may have different
// settings or a different temp folder.
func (f *FailToPass) markPrepared(work FailToPassWork, testID string, opened []string) error {
	n, err := f.begun()
	if err != nil {
		return err
	}
	if n.Working == nil || n.Working.Work != work {
		return fmt.Errorf("the %s has no mark for its paths", work)
	}
	n.Working.TestID, n.Working.Opened = testID, opened
	return n.write(f.Paths, f.Charter.Project)
}

// unmark keeps that no piece of work goes on.
func (f *FailToPass) unmark() error {
	n, err := f.begun()
	if err != nil || n.Working == nil {
		return err
	}
	n.Working = nil
	return n.write(f.Paths, f.Charter.Project)
}

// cutShortError is a piece of work whose process ended before it.
type cutShortError struct{ work FailToPassWork }

func (e *cutShortError) Error() string {
	return "the process ended before the " + string(e.work) + " did"
}

func existingFolder(path string) string {
	if info, err := os.Lstat(path); err == nil && info.IsDir() {
		return path
	}
	return ""
}

// settle ends the piece of work that an earlier call's process left unfinished,
// for the night in the file. Only a verdict needs a fresh look at the commit.
// failed is whether it was a machine test whose failure is kept to be told.
func (f *FailToPass) settle(night *FailToPassNight) (failed bool, err error) {
	n, err := ReadFailToPassNights(f.Paths, f.Charter.Project)
	if err != nil || n == nil || n.Working == nil {
		return false, err
	}
	mark, cut := *n.Working, &cutShortError{n.Working.Work}
	f.warn("the last piece of work of the fail-to-pass check was a %s on ticket %s, and %v", mark.Work, mark.Ticket, cut)
	match := func(t FailToPassTicket) bool { return t.Ticket.ID == mark.Ticket }
	tries := f.Paths.FailToPassTries(f.Charter.Project, mark.Ticket)
	i := slices.IndexFunc(night.Due, match)
	if i >= 0 {
		if night.Due[i].Look.spec.Collected.Tip != mark.Commit {
			return false, f.unmark()
		}
	} else if j := slices.IndexFunc(night.Judged, match); j >= 0 {
		// The verdict may have reached disk just before the process ended.
		if v := night.Judged[j].Look.Verdict; v != nil && v.Verdict == FailToPassMet {
			f.removeMet(mark.Ticket, tries)
		}
		return false, f.unmark()
	} else if slices.ContainsFunc(night.Unrun, match) ||
		slices.ContainsFunc(night.Elsewhere, match) || len(night.Unread) == 0 && !slices.ContainsFunc(night.NotKnown, match) {
		return false, f.unmark()
	}
	if mark.Work == WorkMachineTest {
		last := FailToPassFailure{Ticket: mark.Ticket, Commit: mark.Commit, Cut: true}
		if runIDRe.MatchString(mark.TestID) {
			path := f.Paths.FailToPassMachineTest(f.Charter.Project, mark.Share.folder(), mark.TestID)
			last.Folder, last.FolderTooLong = f.Redact.kept(existingFolder(path))
		}
		return f.keepMachineTest(n, *mark.Share, MachineTestNone, append(mark.Earlier, last))
	}
	// A check begins only once its group's machine test passed, so the night
	// counts whatever group the ticket is of by now.
	if i < 0 {
		// Leave room for another try when a verdict would be due.
		n.Working = nil
		n.count(mark.Ticket)
		return false, n.write(f.Paths, f.Charter.Project)
	}
	c := FailToPassChecked{End: FailToPassMachine, BeganAt: mark.BeganAt, Opened: mark.Opened, Folder: existingFolder(tries), Err: cut}
	v, err := f.countEnd(n, night.Due[i], c, true)
	if v != nil {
		night.Due = slices.Delete(night.Due, i, i+1)
	}
	return false, err
}

// KeepMachineTest keeps what a group's machine test came to this night. One
// that the caller stopped says nothing of the machine and is not kept. One
// that passed ends what was told of the group's failed ones. The mark of the
// work goes with each.
func (f *FailToPass) KeepMachineTest(share FailToPassShare, test FailToPassMachineTest) error {
	n, err := f.begun()
	if err != nil {
		return err
	}
	_, err = f.keepMachineTest(n, share, test.End, f.failures(test.Tests))
	return err
}

func (f *FailToPass) failures(tries []FailToPassMachineTry) []FailToPassFailure {
	var out []FailToPassFailure
	for _, try := range tries {
		failed := FailToPassFailure{Ticket: try.Ticket, Commit: try.Commit, Commands: commandsOf(try.Report.Commands)}
		failed.Folder, failed.FolderTooLong = f.Redact.kept(try.Folder)
		for i := range failed.Commands {
			c := &failed.Commands[i]
			c.Line, c.LineTooLong = f.Redact.kept(c.Line)
		}
		if try.Err != nil || len(failed.Commands) == 0 {
			failed.Reason, failed.ReasonTooLong = f.Redact.kept(reportReason(try.Err, try.Report.Results))
		}
		out = append(out, failed)
	}
	return out
}

// keepMachineTest is KeepMachineTest in the nights n. untold is whether these
// failures are kept to be told, which they are not where the group's note still
// covers them, or an earlier failure waits for its own.
func (f *FailToPass) keepMachineTest(n *FailToPassNights, share FailToPassShare, end FailToPassMachineEnd, failures []FailToPassFailure) (untold bool, err error) {
	if end == MachineTestStopped {
		return false, f.unmark()
	}
	n.Working = nil
	for i := range failures {
		failures[i].Night = n.Night
	}
	g := n.group(share)
	if g == nil {
		n.Groups = append(n.Groups, FailToPassGroupNight{FailToPassShare: share})
		g = &n.Groups[len(n.Groups)-1]
	}
	if g.Test = end; end == MachineTestPassed {
		g.Told, g.ToldCut, g.Pending = false, false, nil
	} else if onlyCut(failures) {
		// An interruption cannot replace an explanation still awaiting its note.
		if untold = !g.Told && len(g.Pending) == 0; untold {
			g.Pending = failures
		}
	} else if untold = !g.Told || g.ToldCut; untold {
		g.Told, g.ToldCut, g.Pending = false, false, failures
	}
	return untold, n.write(f.Paths, f.Charter.Project)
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
// a stop between the two loses neither. The mark of the work goes with each.
func (f *FailToPass) CountEnd(t FailToPassTicket, c FailToPassChecked) (*FailToPassVerdict, error) {
	n, err := f.begun()
	if err != nil {
		return nil, err
	}
	return f.countEnd(n, t, c, n.Test(t.Look.share()) == MachineTestPassed)
}

// count adds this night once, leaving the last night for a verdict.
func (n *FailToPassNights) count(id string) {
	nights := n.Tickets[id]
	if len(nights)+1 < nightsAllowed && !slices.Contains(nights, n.Night) {
		if n.Tickets == nil {
			n.Tickets = map[string][]string{}
		}
		n.Tickets[id] = append(nights, n.Night)
	}
}

// countEnd is CountEnd in the nights n, tested being whether the machine test
// of the ticket's group passed that night.
func (f *FailToPass) countEnd(n *FailToPassNights, t FailToPassTicket, c FailToPassChecked, tested bool) (*FailToPassVerdict, error) {
	project, id := f.Charter.Project, t.Ticket.ID
	nights, counted := n.Tickets[id]
	marked := n.Working != nil
	n.Working = nil
	uncounted := func(v *FailToPassVerdict) (*FailToPassVerdict, error) {
		if !counted && !marked {
			return v, nil
		}
		delete(n.Tickets, id)
		return v, n.write(f.Paths, project)
	}
	switch {
	case c.End == FailToPassCaller:
		return nil, f.unmark()
	case c.End != FailToPassMachine && c.End != FailToPassBound:
		return uncounted(nil)
	case !tested || slices.Contains(nights, n.Night):
		return nil, f.unmark()
	case len(nights)+1 < nightsAllowed:
		n.count(id)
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
	case FailToPassSkipped, FailToPassMachine, FailToPassBound, FailToPassCaller, FailToPassNone:
	}
	setReason := func() {
		v.Reason, v.ReasonTooLong = f.Redact.kept(checkReason(c))
		if v.Reason == "" && !v.ReasonTooLong {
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
