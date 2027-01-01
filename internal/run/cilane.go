package run

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/gate"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// A gate's CI lane: the run takes one for its gate's commands, or waits in the
// machine's queue until it gets one, its own time limit standing still.

// ciPoll is how long a waiting run leaves between two looks at the CI lanes,
// but for a try of its record's (ciSendAgain), which they stand still for. Tests
// shorten it.
var ciPoll = 3 * time.Second

// ciSendAgain is how long a waiting run leaves between two tries to bring the
// start of its wait to origin, where another machine's daemon reads it: well
// inside the time that daemon gives a run past its limit.
const ciSendAgain = 5 * time.Minute

const judgedByItself = "The gate is judged again by itself, with no new session, for as long as the ticket has retries left"

// noLaneError is why a gate runs its commands under no CI lane: its run was
// stopped before they ran, or got no lane in Limit, Unseen where the last look at
// the lanes failed. The look's own error names this machine's folders, and is on
// the run's lines alone.
type noLaneError struct {
	Limit   config.Duration
	Stopped bool
	Unseen  bool
}

func (e *noLaneError) Error() string {
	if e.Stopped {
		return "the run was stopped before its gate's commands ran"
	}
	said := fmt.Sprintf("the run got no CI lane in %s, the limit on its wait for one (ci_wait_timeout)", e.Limit)
	if e.Unseen {
		said += ", and at its last look the CI lanes could not be looked at: its own output says why"
	}
	return said
}

// ciLane is what the gate of attempt a asks for a lane (gate.Spec.Lane), its job
// one of kind.
func (d *Driver) ciLane(a *attempt, kind lanes.CIJobKind) func(context.Context, gate.Job) (func(), error) {
	return func(ctx context.Context, job gate.Job) (func(), error) {
		says := lanes.PlaceHolder{Project: d.Project, Ticket: a.rec.Ticket, PID: os.Getpid(), Since: a.now()}
		w := &ciWait{d: d, a: a, clock: clockOf(ctx), turn: lanes.NewCITurn(d.Paths, kind, says), lanes: d.Config.Daemon.CILanes(), warned: map[string]bool{}, stuck: map[ticket.OriginStep]bool{}}
		w.own = a.own.As(a.own.Actor, a.own.Run)
		w.own.Warn = func(said string) { w.warn("%s", said) }
		lane, err := w.lane(ctx)
		if err != nil {
			return nil, err
		}
		free := func() {
			if err := lane.Close(); err != nil {
				w.warn("the CI lane was not given back (%v): it is free once the run has ended", err)
			}
		}
		// A stop may have come with the lane, or while the records took the
		// wait's end.
		if ctx.Err() != nil {
			free()
			return nil, &noLaneError{Stopped: true}
		}
		w.say("the gate has a CI lane; its commands, %d in all, may take %s together", job.Commands, job.Limit)
		return free, nil
	}
}

// ciWait is one gate's asking for a lane.
type ciWait struct {
	d     *Driver
	a     *attempt
	clock *clock
	// own is the attempt's service, its warnings said once in the wait.
	own  *ticket.Service
	turn *lanes.CITurn
	// lanes is the number of CI lanes as the machine's config last read.
	lanes int
	// said is the last line said of the wait, and unread the last of a config
	// that does not read, so that no look that finds the same says it again.
	said, unread string
	warned       map[string]bool
	// tried is when the last try to bring the wait's start to origin began, and
	// settled whether none is left to make. stuck are the steps that tries failed
	// at and none has done since, each said once.
	tried   time.Time
	settled bool
	stuck   map[ticket.OriginStep]bool
}

func (w *ciWait) say(format string, args ...any) {
	w.d.say("run %s: %s", w.a.rec.RunID, redactFlat(fmt.Sprintf(format, args...), terminalLine, w.a.secrets))
}

func (w *ciWait) sayOnce(last *string, line string) {
	if line != *last {
		*last = line
		w.say("%s", line)
	}
}

// warn warns of a text once in the wait, which may try the same many times.
func (w *ciWait) warn(format string, args ...any) {
	said := redactFlat(fmt.Sprintf(format, args...), printable, w.a.secrets)
	if !w.warned[said] {
		w.warned[said] = true
		w.a.warn("%s", said)
	}
}

// lane is a lane for the gate, waited for where none is free. The error is a
// noLaneError.
func (w *ciWait) lane(ctx context.Context) (*lanes.CILane, error) {
	lane, line, unseen := w.look()
	if lane != nil {
		return lane, nil
	}
	if ctx.Err() != nil {
		return nil, w.leave(&noLaneError{Stopped: true})
	}
	w.clock.pause()
	from := w.a.now()
	w.a.rec.CIWaits = append(w.a.rec.CIWaits, ticket.CIWait{From: from})
	w.sayOnce(&w.said, line)
	w.a.scrub()
	w.a.keep("")
	w.send()
	limit := w.a.rec.LimitsHeld().CIWaitTimeout
	next := time.NewTicker(ciPoll)
	defer next.Stop()
	for {
		select {
		case <-ctx.Done():
		case <-next.C:
			if lane, line, unseen = w.look(); lane != nil {
				w.say("a CI lane came free after a wait of %s", w.ended().Round(time.Second))
				records, cancel := w.a.records()
				defer cancel()
				if err := w.own.WriteGoingRun(records, w.a.rec); err != nil && !w.over(err) {
					w.warn("the end of the run's wait for a CI lane was not written to the records (%v): the run goes on", err)
				}
				return lane, nil
			}
		}
		// A stop may have come during the look, or during a try before it, and
		// wins over the limit and over the next try.
		if ctx.Err() != nil {
			w.ended()
			return nil, w.leave(&noLaneError{Stopped: true})
		}
		w.sayOnce(&w.said, line)
		if w.a.now().Sub(from) >= limit.Std() {
			w.ended()
			return nil, w.leave(&noLaneError{Limit: limit, Unseen: unseen})
		}
		if !w.settled && w.a.now().Sub(w.tried) >= ciSendAgain {
			w.send()
		}
	}
}

// look asks for a lane once, by the number of them the machine's config names
// now, or the last it named where it does not read. line says why there is none,
// unseen where the lanes could not be looked at.
func (w *ciWait) look() (lane *lanes.CILane, line string, unseen bool) {
	cfg, err := config.Read(w.d.Paths)
	if err != nil {
		w.sayOnce(&w.unread, fmt.Sprintf("the machine's config does not read, so the number of CI lanes stays %d: %v", w.lanes, err))
	} else {
		w.lanes, w.unread = cfg.Daemon.CILanes(), ""
	}
	lane, before, err := w.turn.Take(w.lanes)
	switch {
	case lane != nil:
		return lane, "", false
	case err != nil:
		return nil, fmt.Sprintf("the gate waits, since the CI lanes could not be looked at: %v", err), true
	}
	return nil, fmt.Sprintf("the gate waits for a CI lane. CI jobs that wait before it: %d. Lanes held: %s", before.Before, w.holders(before)), false
}

// holders says who has the lanes: a ticket of the run's own project by its ID,
// another project's by the project's name alone, and the check of merged tests,
// which has every lane, by its project.
func (w *ciWait) holders(s lanes.CIStanding) string {
	var whose []string
	if c := s.Every; c != nil {
		of := "project " + c.Project
		switch {
		case c.Err != nil:
			of = fmt.Sprintf("a project not known, since its file could not be read (%v)", c.Err)
		case c.Project == "":
			of = "a project that its file does not name"
		case c.Project == w.d.Project:
			of = "this project"
		}
		whose = append(whose, "every one, by the check of merged tests of "+of)
	}
	for _, h := range s.Held {
		switch {
		case h.Err != nil:
			whose = append(whose, fmt.Sprintf("one whose file could not be read (%v)", h.Err))
		case h.Project == "":
			whose = append(whose, "one whose file does not say whose it is")
		case h.Project == w.d.Project:
			whose = append(whose, "ticket "+h.Ticket+" of this project")
		default:
			whose = append(whose, "project "+h.Project)
		}
	}
	if whose == nil {
		return "none"
	}
	return strings.Join(whose, ", ")
}

// send brings the start of the wait to the records and to origin. One that
// fails stops nothing, and is tried again, but where the run has ended.
func (w *ciWait) send() {
	ctx, cancel := w.a.records()
	defer cancel()
	w.tried = w.a.now()
	err := w.own.WriteRunToOrigin(ctx, w.a.rec)
	if err == nil {
		w.settled = true
		return
	}
	w.settled = w.over(err)
	var got *ticket.NotAtOriginError
	if errors.As(err, &got) {
		maps.DeleteFunc(w.stuck, func(step ticket.OriginStep, _ bool) bool { return got.Did(step) })
		var unsaid []error
		for _, f := range got.Failed {
			if !w.stuck[f.Step] && !errors.As(f.Err, new(*ticket.RunEndedError)) {
				w.stuck[f.Step], unsaid = true, append(unsaid, f.Err)
			}
		}
		if err = errors.Join(unsaid...); err == nil {
			return
		}
	}
	said := fmt.Sprintf("the start of the run's wait for a CI lane is not known to be in the records at origin (%v): the run goes on, and tries again every %s while it waits", err, ciSendAgain)
	if w.settled {
		said = fmt.Sprintf("the same try to bring the start of the run's wait for a CI lane to origin failed at more than that (%v): the run goes on, and tries no more", err)
	}
	w.a.warn("%s", redactFlat(said, printable, w.a.secrets))
}

// over reports whether err is of a write that was not made since the records say
// that the run has ended, and says so once.
func (w *ciWait) over(err error) bool {
	if !errors.As(err, new(*ticket.RunEndedError)) {
		return false
	}
	w.warn("the records say that this run has ended, which another machine may have written: its wait for a CI lane is not written there, and the run goes on")
	return true
}

// ended ends the run's wait, on its record and this machine's copy of it, and
// for the run's clock, and is how long it took. A clock set back during it
// leaves it no time.
func (w *ciWait) ended() time.Duration {
	wait := &w.a.rec.CIWaits[len(w.a.rec.CIWaits)-1]
	to := w.a.now()
	w.clock.resume()
	if to.Before(wait.From) {
		to = wait.From
	}
	wait.To = &to
	w.a.scrub()
	w.a.keep("")
	return to.Sub(wait.From)
}

// leave takes the run out of the queue with no lane. The write of the run's end
// takes the end of its wait to the records.
func (w *ciWait) leave(none *noLaneError) error {
	if err := w.turn.Leave(); err != nil {
		w.warn("the run's place in the CI queue was not taken out (%v): it counts for nothing from here", err)
	}
	return none
}

// unlaned ends a run whose gate ran no command for want of a CI lane, its commit
// at origin: as one stopped between its push and its gate where a stop came, and
// else failed at its gate, for the gate to be judged again. failed are the checks
// of the change alone that did fail before the lane was asked for.
func (d *Driver) unlaned(a *attempt, j judged, none *noLaneError, failed []string) (Result, error) {
	a.gateNotRun(failed)
	if none.Stopped {
		return d.ungated(a, j, false)
	}
	said := noLaneSaid(none, failed)
	why, again := said, fmt.Sprintf("`saasy run %s --gate-again` has the gate judge it again, with no new session", a.rec.Ticket)
	if a.rec.Unattended {
		why, again = said+". "+judgedByItself, judgedByItself
	}
	stop := a.taken()
	note := d.unjudgedOn(a, j, why, stop)
	return a.ending(StageGate, fmt.Sprintf("%s. Its commit %s was pushed: %s", said, shortCommit(j.collected.Tip), again),
		endAs{origin: true, note: note, cause: ticket.CauseCIWait, pull: a.pull})
}

// shadowUnlaned is unlaned for a shadow, which has no pull request to tell.
func (a *attempt) shadowUnlaned(none *noLaneError, failed []string) (Result, error) {
	a.gateNotRun(failed)
	if none.Stopped {
		return a.shadowFail(StageGate, "its commit was pushed and the gate did not judge it: "+none.Error())
	}
	return a.shadowEnded(ticket.StatusFailed, &ticket.RunFailure{Stage: StageGate, Reason: noLaneSaid(none, failed), Cause: ticket.CauseCIWait}, "")
}

// gateNotRun takes the passed checks off the record of a gate that got no lane
// and had failed none: alone, they would read as a gate that passed the commit.
// What it had counted by then stays.
func (a *attempt) gateNotRun(failed []string) {
	if len(failed) == 0 {
		a.rec.Gate = []ticket.GateResult{}
	}
}

func noLaneSaid(none *noLaneError, failed []string) string {
	said := none.Error() + ". The gate's commands did not run. "
	if len(failed) == 0 {
		return said + "No check failed"
	}
	return said + "By the change alone the gate had failed: " + strings.Join(failed, ", ")
}
