package daemon

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/daemon/entries"
	"github.com/saasyville/saasy-cli/internal/lanes"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The writing of the status note (entries.Note), what the daemon is doing for a
// reader to which its files are closed. The tick's goroutine alone writes it,
// and Serve's before and after the ticks: what goes on in the background, such
// as a sign-in's renewal, may end after the daemon's last note, and would put an
// older one in its place.
//
// Nothing of a text comes into it: a kind is held to a kind's form, a ticket and
// an account to theirs, and a Builder is named where the charter registers it.

// noteBound bounds the writing of one note, a few calls of git on this machine.
const noteBound = 30 * time.Second

// lookForNote is the note's look at the machine Builder lanes, one a tick. A
// test stands in for it.
var lookForNote = func(p config.Paths) ([]lanes.PlaceHolder, error) { return lanes.SeePlaces(p, lanes.PlacesWait) }

// noteStore keeps the note: vcs.Repo.
type noteStore interface {
	KeepStatus(ctx context.Context, ref string, content []byte) error
}

// statusNote is what the daemon remembers of its note.
type statusNote struct {
	// store is nil where no note is kept.
	store noteStore
	// work is what the last tick found, and landed the last note that was
	// written. owed is set while no note has landed since a renewal of the lease,
	// or since a write that failed.
	work   *entries.Work
	landed *entries.Note
	owed   bool
	// waits is since when starts wait for after-hours work, zero where they do
	// not. said, lanesSaid, and ciSaid are the last failures as they were said, of
	// a write and of the looks at the machine Builder lanes and at the CI lanes, and
	// ciLinesSaid those of the lines that a look at the CI lanes could not read.
	waits                                time.Time
	said, lanesSaid, ciSaid, ciLinesSaid string
}

// sayWork writes what the daemon does as of this tick, where the last note that
// landed says something else, or where one is owed. Once ctx has ended, a stop
// has been asked, whose own notes say so: the tick then writes none.
func (s *server) sayWork(ctx context.Context, renewed bool) {
	n := &s.note
	if n.store == nil || ctx.Err() != nil {
		return
	}
	n.owed = n.owed || renewed
	work := s.workNow(ctx)
	if ctx.Err() != nil {
		return
	}
	n.work = work
	if l := n.landed; !n.owed && l != nil && l.State == entries.AtWork && reflect.DeepEqual(l.Work, work) {
		return
	}
	s.writeNote(ctx, entries.AtWork, work)
}

// writeNote writes a note, unless the daemon has said that it stopped, or the
// lease is not its any more: the new holder writes the note then. A failure costs
// nothing else, and the next tick tries again. The stop's own two are written
// though ctx has ended. A stop ends the write of any other, which is no failure,
// so that no run waits for its stop signal behind it.
func (s *server) writeNote(ctx context.Context, state entries.State, work *entries.Work) {
	if s.note.store == nil || s.note.landed != nil && s.note.landed.State == entries.Stopped {
		return
	}
	if held := s.lease.State(); held == LeaseNone || held == LeaseLost {
		return
	}
	note := entries.Note{SchemaVersion: entries.NoteSchemaVersion, WrittenAt: entries.At(s.now()), Machine: s.lease.machine(), PID: s.lease.PID, State: state, Work: work}
	raw, err := note.Encode()
	if state == entries.Stopping || state == entries.Stopped {
		ctx = context.WithoutCancel(ctx)
	}
	if err == nil {
		bound, cancel := context.WithTimeout(ctx, noteBound)
		defer cancel()
		err = s.note.store.KeepStatus(bound, entries.NoteRef, raw)
	}
	if err != nil && ctx.Err() != nil {
		s.log.Info("the daemon stops, so its status note was not written; the stop's own notes follow", "error", err.Error())
		return
	}
	if err != nil {
		s.note.owed = true
		s.sayOnce(&s.note.said, "the daemon's status note could not be written; the one before it stands until one is", err.Error(), "state", string(state))
		return
	}
	s.note.landed, s.note.owed, s.note.said = &note, false, ""
}

// workNow gathers what the note says at a tick's end.
func (s *server) workNow(ctx context.Context) *entries.Work {
	registered := s.registeredHere(ctx)
	w := &entries.Work{Holds: s.holdsForNote(), PassedOver: s.passedOverForNote(registered), Problems: []entries.Problem{}, AfterHours: s.startsWaitNow()}
	for _, p := range s.problemsNow() {
		w.Problems = append(w.Problems, entries.Problem{Kind: entries.KindOf[entries.ProblemKind](p.Kind), Since: entries.At(p.Since)})
	}
	s.seeRuns(w, registered)
	s.seeCILanes(w)
	return w
}

// registeredHere answers with a Builder's name where the charter that this
// machine holds, read here once, registers it. It answers with nil where that
// does not, and for every name where the charter could not be read.
func (s *server) registeredHere(ctx context.Context) func(name string) *string {
	ch, err := s.charterHere(ctx)
	if err != nil {
		s.log.Debug("the charter could not be read for the status note, which names no Builder", "why", err.Error())
		return func(string) *string { return nil }
	}
	return func(name string) *string {
		if _, ok := ch.Builders[name]; !ok {
			return nil
		}
		return &name
	}
}

// goingRun is a run as the note has it, with its process, 0 where that is not
// known. ours is set on one that this daemon started, whose lane names the
// daemon until the run has written its own line.
type goingRun struct {
	entries.Run
	pid  int
	ours bool
}

// seeRuns gives w the runs going here and the machine Builder lanes: this
// daemon's children, the holders of the run locks that are none of them, and a
// run whose lane alone tells of it yet. The children are listed before the
// look at the lanes, so that one that ends between the two is said to hold none,
// as one is whose end the daemon is still writing.
func (s *server) seeRuns(w *entries.Work, registered func(string) *string) {
	var runs []*goingRun
	for _, c := range s.children.all() {
		since := entries.At(c.Started)
		runs = append(runs, &goingRun{pid: c.PID, ours: c.adopted == nil, Run: entries.Run{
			Ticket: ticketNamed(c.Ticket), Builder: registered(c.Builder), Kind: runKind(c.Shadow, c.GateAgain), Since: &since,
			Goes: entries.Yes, Claimed: entries.AnswerOf(c.RunID() != ""), StartedBy: entries.ByDaemon,
		}})
	}
	if s.locksUnlisted {
		w.RunsMayLack = entries.LocksUnread
	}
	for _, path := range slices.Sorted(maps.Keys(s.locks)) {
		h := s.locks[path]
		if h.kind == lockUnread {
			w.RunsMayLack = entries.LocksUnread
			continue
		}
		runs = append(runs, s.runOfLock(h, registered))
	}

	w.Machine.Number = s.cap
	held, err := lookForNote(s.o.Paths)
	rest := entries.No
	if err != nil {
		s.sayOnce(&s.note.lanesSaid, "the machine Builder lanes could not be looked at for the status note, which says so", err.Error())
		w.Machine.NotKnown, rest = entries.MachineUnread, entries.Unknown
	} else {
		s.note.lanesSaid = ""
		others, unknown := 0, 0
		var own []lanes.PlaceHolder
		for _, h := range held {
			switch s.whose(h) {
			case ofNobody:
				unknown++
				rest = entries.Unknown
			case ofAnother:
				others++
			case ofOurs:
				own = append(own, h)
			}
		}
		runs = withLanes(runs, own)
		count := len(held)
		w.Machine.Held, w.Machine.OtherProjects, w.Machine.UnknownRuns = &count, &others, &unknown
	}

	w.Runs = make([]entries.Run, 0, len(runs))
	for _, r := range runs {
		if r.HoldsMachineLane == "" {
			r.HoldsMachineLane = rest
		}
		w.Runs = append(w.Runs, r.Run)
	}
	slices.SortStableFunc(w.Runs, func(a, b entries.Run) int {
		return cmp.Or(cmp.Compare(textOf(a.Ticket), textOf(b.Ticket)), cmp.Compare(a.Kind, b.Kind), cmp.Compare(textOf(a.Builder), textOf(b.Builder)))
	})
}

func textOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// withLanes is runs with what held, the lanes of this project's runs, say of
// which run holds one, whatever order the two come in. A line that names a run's
// process is that run's, unless both name a ticket and not the same: a number
// passes to another process. A line that still names the daemon is a child's of
// its ticket, and any other that of a run of its ticket whose process is not
// known. A line that is none of theirs is a run of its own, as for the moment
// between a run's taking of its lane and of its lock.
func withLanes(runs []*goingRun, held []lanes.PlaceHolder) []*goingRun {
	self := os.Getpid()
	// The newest first: a line left over is the one an earlier run left.
	slices.SortFunc(held, func(a, b lanes.PlaceHolder) int {
		return cmp.Or(b.Since.Compare(a.Since), cmp.Compare(a.PID, b.PID))
	})
	for _, r := range runs {
		i := slices.IndexFunc(held, func(h lanes.PlaceHolder) bool {
			id := ticketNamed(h.Ticket)
			return r.pid != 0 && r.pid == h.PID && (r.Ticket == nil || id == nil || *r.Ticket == *id)
		})
		if i >= 0 {
			r.HoldsMachineLane, r.Ticket = entries.Yes, cmp.Or(r.Ticket, ticketNamed(held[i].Ticket))
			held = slices.Delete(held, i, i+1)
		}
	}
	held = shareLanes(runs, held, func(r *goingRun) bool { return r.ours }, func(h lanes.PlaceHolder) bool { return h.PID == self })
	held = shareLanes(runs, held, func(r *goingRun) bool { return r.pid == 0 }, func(lanes.PlaceHolder) bool { return true })
	for _, r := range runs {
		if len(held) > 0 && r.pid == 0 && r.Ticket == nil {
			// Any line left over may be that of a run that nothing names.
			r.HoldsMachineLane = entries.Unknown
		}
	}
	for _, h := range held {
		since := entries.At(h.Since)
		r := entries.Run{Ticket: ticketNamed(h.Ticket), Kind: entries.RunUnknown, Since: &since, Goes: entries.Yes, Claimed: entries.Unknown, StartedBy: entries.ByUnknown, HoldsMachineLane: entries.Yes}
		if h.PID == self {
			// What is left of a child that has ended.
			r.Goes = entries.Unknown
		}
		runs = append(runs, &goingRun{Run: r, pid: h.PID})
	}
	return runs
}

// shareLanes gives each line of held that which takes to one of the runs of its
// ticket that whose takes and that have no lane yet, and returns the lines left.
// With fewer such lines than such runs, which run holds one is not known.
func shareLanes(runs []*goingRun, held []lanes.PlaceHolder, whose func(*goingRun) bool, which func(lanes.PlaceHolder) bool) []lanes.PlaceHolder {
	of, found := map[string][]*goingRun{}, map[string]int{}
	for _, r := range runs {
		if r.Ticket != nil && r.HoldsMachineLane == "" && whose(r) {
			of[*r.Ticket] = append(of[*r.Ticket], r)
		}
	}
	held = slices.DeleteFunc(held, func(h lanes.PlaceHolder) bool {
		if !which(h) || found[h.Ticket] == len(of[h.Ticket]) {
			return false
		}
		found[h.Ticket]++
		return true
	})
	for id, n := range found {
		for _, r := range of[id] {
			if r.HoldsMachineLane = entries.Unknown; n == len(of[id]) {
				r.HoldsMachineLane = entries.Yes
			}
		}
	}
	return held
}

// runOfLock is the run that holds a run lock and is no child's, as far as the
// lock and this machine's record of the run tell.
func (s *server) runOfLock(h heldLock, registered func(string) *string) *goingRun {
	r := &goingRun{pid: h.pid, Run: entries.Run{
		Builder: registered(h.lock.Builder), Kind: entries.RunUnknown, Goes: entries.Yes, Claimed: entries.Unknown, StartedBy: entries.ByUnknown,
	}}
	if h.kind == lockUnknown || h.kind == lockUnwritten {
		r.Goes = entries.Unknown
	}
	if !h.since.IsZero() {
		since := entries.At(h.since)
		r.Since = &since
	}
	runID := cmp.Or(h.runID, h.lock.RunID)
	if runID == "" {
		return r
	}
	switch rec, err := run.Kept(s.o.Paths, runID); {
	case errors.Is(err, os.ErrNotExist):
		if h.kind == lockBeforeClaim {
			r.Claimed = entries.No
		}
	case err != nil:
		s.log.Debug("this machine's record of a run going here could not be read for the status note, which gives the run without it", "run", runID, "why", err.Error())
	case rec.Builder != h.lock.Builder:
	default:
		r.Ticket, r.Kind, r.Claimed = ticketNamed(rec.Ticket), runKind(rec.IsShadow(), gateAgainRecord(rec)), entries.Yes
		if r.StartedBy = entries.ByPerson; rec.Unattended {
			r.StartedBy = entries.ByDaemon
		}
	}
	return r
}

// runKind is what a run is, a shadow's gate-again being a shadow.
func runKind(shadow, gateAgain bool) entries.RunKind {
	switch {
	case shadow:
		return entries.RunShadow
	case gateAgain:
		return entries.RunGateAgain
	}
	return entries.RunReal
}

// ticketNamed is id, nil where it is not formed as a ticket's is.
func ticketNamed(id string) *string {
	if !ticket.ValidID(id) {
		return nil
	}
	return &id
}

// holdsForNote are the holds in force, with their reasons and a server's own
// words left out.
func (s *server) holdsForNote() []entries.Hold {
	out := []entries.Hold{}
	for _, h := range (HoldsWritten{Holds: s.holds.copied()}).InForce(s.now()) {
		x := entries.Hold{Server: serverNamed(h.Server), Kind: entries.KindOf[entries.HoldKind](h.Kind), Until: entries.At(h.Until), RefusedAt: entries.At(h.RefusedAt), Since: entries.At(h.Since), TriesEnd: entries.At(h.TriesEnd)}
		if h.Cause != "" {
			x.Cause = entries.KindOf[entries.WaitKind](h.Cause)
		}
		switch {
		case h.Account == "":
		case config.ValidAccountName(h.Account):
			x.Account = h.Account
		default:
			x.AccountNotNamed = true
		}
		out = append(out, x)
	}
	return out
}

// serverNamed is server where it is one that saasy knows.
func serverNamed(server string) string {
	if server == config.ServerAnthropic || server == config.ServerOpenAI {
		return server
	}
	return entries.KindOf[string]("")
}

// passedOverForNote are the reasons that stand for passing over a start
// (waits.go), one for each Builder, account, kind, and start, and for each
// ticket where the kind's words are its own. A refused start's words and the time
// of its next try stay out, so that a try refused again as before changes nothing.
func (s *server) passedOverForNote(registered func(string) *string) []entries.PassedOver {
	by := map[string]*entries.PassedOver{}
	for _, key := range slices.Sorted(maps.Keys(s.standing)) {
		w := s.standing[key]
		if !ticket.ValidID(w.ticket) {
			continue
		}
		x := entries.PassedOver{Kind: entries.KindOf[entries.WaitKind](w.kind), Start: entries.KindOf[entries.StartKind](w.start), Since: entries.At(w.since)}
		if w.kind != waitUnregistered {
			x.Builder = registered(w.builder)
		}
		if config.ValidAccountName(w.account.Name) {
			x.Account = config.AccountKey{Server: serverNamed(w.account.Server), Name: w.account.Name}.String()
		}
		of := []string{x.Account, string(x.Kind), string(x.Start)}
		if x.Builder != nil {
			of = append(of, *x.Builder)
		}
		if namesTicket(w.kind) || x.Builder == nil {
			of = append(of, w.ticket)
		}
		p := by[strings.Join(of, "\n")]
		if p == nil {
			p = &x
			by[strings.Join(of, "\n")] = p
		}
		if x.Since.Before(p.Since) {
			p.Since = x.Since
		}
		p.Tickets = append(p.Tickets, w.ticket)
	}
	out := make([]entries.PassedOver, 0, len(by))
	for _, k := range slices.Sorted(maps.Keys(by)) {
		out = append(out, *by[k])
	}
	return out
}

// startsWaitNow is whether starts wait for after-hours work, as the pick finds
// it (waitsForCheck), and since when: a lock that could not be looked at holds
// nothing back.
func (s *server) startsWaitNow() entries.StartsWait {
	var since time.Time
	p, look := s.children.piece(), run.ReadFailToPassLock(s.o.Paths)
	switch {
	case p != nil && !p.hasEnded():
		since = p.started
	case look.State == run.LockHeld:
		since = look.Holder.Since
	case look.State == run.LockHeldUnnamed:
		since = s.now()
	default:
		s.note.waits = time.Time{}
		return entries.StartsWait{}
	}
	if s.note.waits.IsZero() {
		s.note.waits = entries.At(since)
	}
	return entries.StartsWait{Wait: true, Since: s.note.waits}
}
