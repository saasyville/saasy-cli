package run

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/lanes"
)

// A night's work on the fail-to-pass check, one piece a call. Each call looks
// at the tickets afresh and takes what is left from the files that the calls
// before it kept, so that nothing is lost where a call's process ends.

// FailToPassWork is what a call of Work is doing: a piece of a night's work,
// or WorkLook, the look at the tickets, while it does not know which.
type FailToPassWork string

const (
	WorkLook        FailToPassWork = "look"
	WorkMachineTest FailToPassWork = "machine test"
	WorkCheck       FailToPassWork = "check"
)

// FailToPassDid is what one call of Work did.
type FailToPassDid string

const (
	// DidMachineTest is a group's machine test, for FailToPassWorked.Machine.
	DidMachineTest FailToPassDid = "a machine test"
	// DidCheck is a ticket's check, for FailToPassWorked.Check.
	DidCheck FailToPassDid = "a check"
	// DidSettle is a machine test cut short, found and kept as failed, and
	// nothing after it: the failure is there to be told before the group's next
	// test can clear it or take its place. A call that finds a failed machine
	// test waiting to be told answers the same.
	DidSettle FailToPassDid = "a machine test cut short, kept as failed"
	// DidAll means no work remains this night, every merged ticket was looked at
	// to its end, and every verdict owed was kept.
	DidAll FailToPassDid = "nothing left this night"
	// DidWait is a call that found the machine's lock held, and wrote nothing,
	// for FailToPassWorked.Holder.
	DidWait FailToPassDid = "another call holds the lock"
	// DidYield is a call that got no CI lanes, since a gate has one or waits for
	// one, or another call has them all. It looked at nothing else.
	DidYield FailToPassDid = "the CI lanes are not all free, so nothing was begun"
	// DidStop is a stop by the caller, which counts for nothing: the piece of
	// work it ended may be taken up again the same night.
	DidStop FailToPassDid = "stopped by the caller"
	// DidCutShort is a stop of a piece of work that had its mark, after the time
	// the call's lock gave: the piece was stuck. Its mark stays, and the next call
	// counts it as a piece whose process ended.
	DidCutShort FailToPassDid = "stopped past its time"
	// DidPaused is a process that found after hours or the project paused once
	// it was set up, and made no call.
	DidPaused FailToPassDid = "paused, so nothing was begun"
	// DidNothing is a call that could not do its work, for
	// FailToPassWorked.Why.
	DidNothing FailToPassDid = "nothing could be done"
)

// FailToPassDids are all of them, for a reader of an answer that another saasy
// may have given.
var FailToPassDids = []FailToPassDid{DidMachineTest, DidCheck, DidSettle, DidAll, DidWait, DidYield, DidStop, DidCutShort, DidPaused, DidNothing}

// FailToPassHindrance is why a call of Work could not do its work.
type FailToPassHindrance string

const (
	// HinderedLanes is CI lanes that could not be looked at, made, or written.
	HinderedLanes FailToPassHindrance = "the CI lanes cannot be taken"
	// HinderedLock is the machine's lock not to be taken or written, for
	// another cause than its being held.
	HinderedLock FailToPassHindrance = "the machine's lock cannot be taken"
	// HinderedLate is a look at the merged tickets that did not end in its time
	// limit. Nothing is counted by it.
	HinderedLate FailToPassHindrance = "the look at the merged tickets reached its time limit"
	// HinderedRecords is the project's records not to be listed.
	HinderedRecords FailToPassHindrance = "the records cannot be listed"
	// HinderedFiles is a file that the check keeps not to be read or written.
	// Where a piece of work was done before it, that work's end stands beside
	// it, and is not kept whole.
	HinderedFiles FailToPassHindrance = "what the check keeps cannot be read or written"
	// HinderedNotKnown is a merged ticket whose look did not come to an answer,
	// where nothing else was left to do. A later look may find it due.
	HinderedNotKnown FailToPassHindrance = "a merged ticket could not be looked at to its end"
)

// FailToPassWorked is what one call of Work came to. It goes through JSON
// whole.
type FailToPassWorked struct {
	Did FailToPassDid `json:"did"`
	// Machine is the end of the machine test that was made.
	Machine *FailToPassMachineResult `json:"machine_test,omitempty"`
	// Ticket is the ticket that was checked, and Check the check's end.
	Ticket string            `json:"ticket,omitempty"`
	Check  *FailToPassResult `json:"check,omitempty"`
	// Holder is the call that holds the lock, nil where it has not said who it
	// is.
	Holder *FailToPassHolder `json:"holder,omitempty"`
	// Why is what hindered the call, and Reason the failure in words.
	Why    FailToPassHindrance `json:"why,omitempty"`
	Reason string              `json:"reason,omitempty"`
}

// hindered is a call that could not do its work, for err.
func (f *FailToPass) hindered(why FailToPassHindrance, err error) FailToPassWorked {
	return FailToPassWorked{Did: DidNothing, Why: why, Reason: f.Redact.line(err.Error())}
}

// nightLimit is the limit the look at all the merged tickets is held to. Each
// ticket's own look has its own limit (lookLimit), and there may be any number
// of them.
const nightLimit = 10 * time.Minute

// takeEveryCILane is a call's one try for the CI lanes. A test counts the tries.
var takeEveryCILane = lanes.TakeEveryCILane

// Work does at most one piece of the work of the night that starts at start, a
// machine test or a check, and returns what it did. While a failed machine test
// waits to be told it does nothing (DidSettle). It looks at the merged
// tickets once, settles a piece of work that an earlier call's process left
// unfinished, and ends there where that leaves a failure to tell (DidSettle).
// Otherwise it begins the night or goes on with it, and gives each ticket that
// needs no command run its verdict. It then takes the first due ticket that
// was not tried this night and whose group's machine test did not fail this
// night: where the group has none yet it makes that test, and otherwise it
// checks the ticket. What it begins is kept before it begins
// (FailToPassNights.Working), and its end before it returns.
//
// A ticket was tried this night where the night is counted for it
// (CountEnd).
//
// The call holds every CI lane of the machine, and the machine's lock
// (config.Paths.FailToPassLock), until it returns. It tries the lanes first and
// once, so that it stands in no gate's way, and does nothing where a gate has one
// or waits for one (DidYield), or where another holds the lock (DidWait).
func (f *FailToPass) Work(ctx context.Context, start time.Time) FailToPassWorked {
	if ctx.Err() != nil {
		return FailToPassWorked{Did: DidStop}
	}
	every, _, err := takeEveryCILane(f.Paths, lanes.PlaceHolder{Project: f.Charter.Project, PID: os.Getpid(), Since: time.Now()})
	switch {
	case err != nil:
		return f.hindered(HinderedLanes, err)
	case every == nil:
		return FailToPassWorked{Did: DidYield}
	}
	defer func() {
		if err := every.Close(); err != nil {
			f.warn("the CI lanes were not given back, and are free once this process has ended: %s", f.Redact.line(err.Error()))
		}
	}()
	lock, holder, err := f.takeWorkLock()
	switch {
	case errors.Is(err, syscall.EWOULDBLOCK):
		return FailToPassWorked{Did: DidWait, Holder: holder}
	case err != nil:
		return f.hindered(HinderedLock, err)
	}
	defer lock.release()
	stopped, done := f.stopTime(ctx)
	defer done()
	// By when the stop came, since a piece of work can take a while to end
	// after it.
	cutShort := func() bool { return ctx.Err() != nil && stopped().After(lock.says.Until) }
	// Asked under the lock: a call let in as the one before it ended may have been
	// started before that one kept its failure, which the group's next test would
	// clear or take the place of.
	switch n, err := ReadFailToPassNights(f.Paths, f.Charter.Project); {
	case err != nil:
		return f.hindered(HinderedFiles, err)
	case n != nil && len(n.UntoldGroups()) > 0:
		return FailToPassWorked{Did: DidSettle}
	}
	night, hindered := f.nightHeld(ctx)
	switch {
	case ctx.Err() != nil:
		return FailToPassWorked{Did: DidStop}
	case hindered != nil:
		return *hindered
	}
	// Before the night begins: one that begins drops the machine tests of the
	// one before it, and takes its place in the file.
	switch failed, err := f.settle(&night); {
	case err != nil:
		return f.hindered(HinderedFiles, err)
	case failed:
		// Stopped or not: the failure is kept, and is there to be told.
		return FailToPassWorked{Did: DidSettle}
	case ctx.Err() != nil:
		return FailToPassWorked{Did: DidStop}
	}
	// From the call's own start, so that a verdict it settled above counts among
	// this night's.
	n, err := f.BeginNight(start, lock.says.Since)
	if err != nil {
		return f.hindered(HinderedFiles, err)
	}
	var unkept error
	for _, t := range night.Unrun {
		// By the night's look: another would read every run record again for
		// each ticket.
		c := f.unrun(ctx, t.Ticket.ID, t.Look, f.clock())
		if ctx.Err() != nil {
			return FailToPassWorked{Did: DidStop}
		}
		if c.Err != nil {
			// One ticket's file must not keep every other from its check.
			unkept = c.Err
			f.warn("merged ticket %s needs no test command run, and its verdict was not kept: %s", f.Redact.line(t.Ticket.ID), f.Redact.line(c.Err.Error()))
		}
	}
	for _, t := range night.Due {
		share := t.Look.share()
		test := n.Test(share)
		switch {
		case test == MachineTestNone || slices.Contains(n.Tickets[t.Ticket.ID], n.Night):
			continue
		case test == "":
			groups := night.Groups()
			return f.testMachine(ctx, lock, cutShort, groups[slices.IndexFunc(groups, func(g FailToPassGroup) bool { return g.Share.is(share) })])
		}
		return f.checkDue(ctx, lock, cutShort, t)
	}
	if unkept != nil {
		return f.hindered(HinderedFiles, unkept)
	}
	if err := night.notKnown(); err != nil {
		return f.hindered(HinderedNotKnown, err)
	}
	return FailToPassWorked{Did: DidAll}
}

// nightHeld is Night held to nightLimit, or why there is none.
func (f *FailToPass) nightHeld(ctx context.Context) (FailToPassNight, *FailToPassWorked) {
	limit := f.nightLimit
	if limit == 0 {
		limit = nightLimit
	}
	lookCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	night, err := f.Night(lookCtx)
	if err != nil {
		why := HinderedRecords
		if lookCtx.Err() != nil {
			why = HinderedLate
		}
		out := f.hindered(why, err)
		return night, &out
	}
	// Nothing after this call hears of them.
	for _, u := range night.Unread {
		f.warn("the record %s cannot be read, so the fail-to-pass check may not know of a merged ticket: %s", f.Redact.line(u.File), f.Redact.line(u.Err.Error()))
	}
	for _, t := range night.NotKnown {
		f.warn("whether merged ticket %s needs the fail-to-pass check is not known now: %s", f.Redact.line(t.Ticket.ID), f.Redact.line(t.Look.Err.Error()))
	}
	return night, nil
}

// testMachine makes a group's machine test and keeps its end. One stopped where
// cutShort holds leaves its mark for the next call. One stopped before its first
// mark makes none, and is a plain stop.
func (f *FailToPass) testMachine(ctx context.Context, lock *workLock, cutShort func() bool, group FailToPassGroup) FailToPassWorked {
	tested, bound := group.tested(), time.Duration(0)
	for _, t := range tested {
		bound += t.Look.Bound
	}
	var lockErr error
	marked, stopped := false, false
	test, err := f.machineTest(ctx, group, func(t FailToPassTicket, earlier []FailToPassMachineTry) error {
		if lockErr = lock.works(WorkMachineTest, t.Ticket.ID, bound); lockErr != nil {
			return lockErr
		}
		if stopped = !marked && ctx.Err() != nil; stopped {
			return ctx.Err()
		}
		err := f.mark(WorkMachineTest, t, &group.Share, f.failures(earlier))
		marked = marked || err == nil
		return err
	})
	if stopped || !marked && test.End == MachineTestStopped {
		return FailToPassWorked{Did: DidStop}
	}
	if err != nil {
		out := f.worked(FailToPassWorked{}, false, err)
		if lockErr != nil {
			out.Why = HinderedLock
		}
		return out
	}
	if test.End == MachineTestStopped && cutShort() {
		return FailToPassWorked{Did: DidCutShort}
	}
	result := f.MachineResult(test)
	return f.worked(FailToPassWorked{Did: DidMachineTest, Machine: &result}, test.End == MachineTestStopped, f.KeepMachineTest(group.Share, test))
}

// checkDue checks a due ticket and keeps the check's end. One stopped where
// cutShort holds leaves its mark for the next call. One stopped before its mark
// makes none, and is a plain stop.
func (f *FailToPass) checkDue(ctx context.Context, lock *workLock, cutShort func() bool, t FailToPassTicket) FailToPassWorked {
	if err := lock.works(WorkCheck, t.Ticket.ID, t.Look.Bound); err != nil {
		return f.hindered(HinderedLock, err)
	}
	if ctx.Err() != nil {
		return FailToPassWorked{Did: DidStop}
	}
	if err := f.mark(WorkCheck, t, nil, nil); err != nil {
		return f.worked(FailToPassWorked{}, false, err)
	}
	c := f.check(ctx, t.Ticket, true)
	if c.End == FailToPassCaller && cutShort() {
		return FailToPassWorked{Did: DidCutShort}
	}
	_, err := f.CountEnd(t, c)
	result := f.CheckResult(c)
	return f.worked(FailToPassWorked{Did: DidCheck, Ticket: t.Ticket.ID, Check: &result}, c.End == FailToPassCaller, err)
}

// worked is what a call answers of a piece of work that ended as did, stopped
// by the caller or not, where keeping its end gave err.
func (f *FailToPass) worked(did FailToPassWorked, stopped bool, err error) FailToPassWorked {
	switch {
	case err != nil:
		did.Did, did.Why, did.Reason = DidNothing, HinderedFiles, f.Redact.line(err.Error())
		// A mark left behind makes this return look like a killed process.
		if cleanup := f.unmark(); cleanup != nil {
			// Keep the cause ahead of a possibly long path.
			var path *fs.PathError
			if errors.As(cleanup, &path) {
				cleanup = path.Err
			}
			did.Reason = boundedLine("The work mark could not be cleared and may count next time (" + f.Redact.line(cleanup.Error()) + "). " + did.Reason)
		}
	case stopped:
		return FailToPassWorked{Did: DidStop}
	}
	return did
}
