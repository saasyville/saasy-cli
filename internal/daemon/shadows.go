package daemon

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/locks"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// Shadow runs, a ticket run again beside its real run. A task marked shadow
// whose real run has claimed it, its base commit in the records, is owed a
// shadow from the records, so that a daemon started again owes it still, only
// inside an open batch of the charter's [[shadow_batch]] tables with room
// (owedNone): one per ticket, its runs one at a time, each end judged by a
// real run's table and followed as a real run's is, counted on the records of
// the Builder its mark names (run.ShadowOf), again, again from its branch, or
// a gate-again, its first run started as a session run (`run <ticket> --shadow
// <builder>`) and a gate-again with --gate-again too, each child held to the
// limits its run takes (run.ShadowLimits); one whose end waits is owed again
// once it is continued, while the Chief's veto does not stand; and no run of
// it is owed once its real pull request has settled (ticket.RealPullSettled),
// its first among them, a run going then running to its end. A shadow starts
// after the real runs, in the places they leave, as its own Builder, whatever
// other runs of that Builder go or wait, its batch's room judged again and the
// charter's shadow_usage_max held (shadowUsageRefusal), and is kept apart from
// the ticket's real run in the daemon's books by its key (child.key), each book
// letting go of what it no longer needs.

// shadowOwed is a ticket owed a shadow, the real run it shadows, the shadow
// records of the Builder its mark names (ticket.MarkedShadows), and whether
// its next run is a gate-again (run.ShadowGateAgain).
type shadowOwed struct {
	t         *ticket.Ticket
	shadowed  *ticket.RunRecord
	shadows   []*ticket.RunRecord
	gateAgain bool
}

// shadowChild is the child of o's run, started now: the run command's form of
// it, held to the bound of the limits that run takes (run.ShadowLimits), its
// first run's its first real run's and a later run's the ticket's as they
// stand under ch, the defaults laid in, read here and never from what the
// child says, as a real run's bound is read at the pick.
func (s *server) shadowChild(ch *charter.Charter, o shadowOwed) *child {
	bound := run.ShadowLimits(ch, o.t, o.shadowed, o.shadows).RunTimeout.Std()
	return &child{Ticket: o.t.ID, Builder: o.t.Shadow, Shadow: true, GateAgain: o.gateAgain, Version: o.t.Version, Started: s.now(), Bound: bound}
}

// shadowStart is a shadow this daemon started or found going: its Builder, the
// level and the start of the real run it shadows, which place it in a batch,
// and the child of one it started, which says its run. A started shadow's
// record lands only after its setup, so a batch counts these beside the records
// until it is there or its child has ended with no run (pruneStarts). byLock
// marks one this daemon did not start, found by its ticket's lock (countHeld).
type shadowStart struct {
	builder string
	level   int
	claimed time.Time
	child   *child
	byLock  bool
}

// notOwedAt is where a marked ticket was judged not owed: its version, the
// commit of the charter whose batches judged it (notOwedUnder), and the
// continuations its shadow records held, their count and the newest one's
// time (shadowContinued).
type notOwedAt struct {
	version   int
	commit    string
	continued string
}

// shadowsOwed are the tickets owed a shadow now, oldest first, and every
// record of the run files they were judged from: a task marked shadow, in no
// conflict, whose real run has claimed (ticket.ShadowedRun), with no shadow
// going here, by this daemon's children or by its lock (countHeld), its shadows
// settled first (settleShadow: one left in_progress by a run gone is failed), none standing
// in_progress, its next run owed by the records of the Builder its mark names
// (run.ShadowOf: none once its real pull request has settled), and, judged and
// said only then, its real run held by an open batch with room by the last
// charter read (notOwedUnder), or by the tick's own charter where none was
// read yet (startShadows), its shadow Builder one the last charter
// registers, since no batch can name another, which is owed to be said so;
// the starts the records now hold, or whose
// children ended with no run, let go first (pruneStarts). A ticket judged not
// owed so, by its records or its batch, none of its shadows in_progress, is
// kept as not owed at its version, under the last charter read, and at the
// continuations its shadow records hold (notOwedNow), and passed over before
// the run files are read, so that, nothing else owed, the tick reads neither
// them nor the charter; a charter read since, or a continuation written on
// its shadow, or written again in place of one this machine cannot run,
// which moves no version and which the index holds with no run file read
// (ticket.Index.ShadowContinuations), judges it again. What was said of a
// ticket no longer owed, nor judged not owed, is let go.
func (s *server) shadowsOwed() (owed []shadowOwed) {
	entries, err := s.svc.Index.List(ticket.Filter{Project: s.o.Project, Type: ticket.TypeTask, IncludeClosed: true})
	if err != nil {
		s.sayOnce(&s.shadowsUnread, "which tickets are owed a shadow could not be read; none is started until it can", err.Error())
		return nil
	}
	s.shadowsUnread = ""
	if s.shadowContinued, err = s.svc.Index.ShadowContinuations(s.o.Project); err != nil {
		s.shadowContinued = nil
	}
	defer func() {
		for id := range s.shadowSaid {
			if _, judged := s.notOwed[id]; !judged && !slices.ContainsFunc(owed, func(o shadowOwed) bool { return o.t.ID == id }) {
				delete(s.shadowSaid, id)
			}
		}
	}()
	var marked []*ticket.Ticket
	still := map[string]bool{}
	for _, e := range entries {
		t := e.Ticket
		if t.Shadow == "" || e.Conflict {
			continue
		}
		still[t.ID] = true
		if n, judged := s.notOwed[t.ID]; judged && n == (notOwedAt{version: t.Version, commit: s.charterCommit, continued: s.shadowContinued[t.ID]}) {
			continue
		}
		delete(s.notOwed, t.ID)
		if !s.children.RunningShadow(t.ID) {
			marked = append(marked, t)
		}
	}
	for id := range s.notOwed {
		if !still[id] {
			delete(s.notOwed, id)
		}
	}
	if len(marked) == 0 {
		s.shadowRuns = nil
		return nil
	}
	all := s.svc.Store.AllRuns()
	s.shadowRuns = all
	s.pruneStarts()
	held := s.countHeld(marked)
	for _, t := range marked {
		var runs []*ticket.RunRecord
		going := false
		for _, r := range all[t.ID] {
			if r.IsShadow() {
				r = s.settleShadow(r)
				going = going || r.Status == ticket.StatusInProgress
			}
			runs = append(runs, r)
		}
		switch {
		case going:
			continue
		case held[t.ID]:
			// It may still be refused, so a wait after a refusal goes on.
			if s.wereGoing == nil {
				s.wereGoing = map[string]bool{}
			}
			s.wereGoing[keyOf(t.ID, true)] = true
			continue
		}
		state := run.ShadowOf(t, runs, s.svc.Machine)
		shadowed := shadowedOf(runs, state.Last)
		if shadowed == nil {
			continue
		}
		// Owed nothing by its records, the mark's Builder's: done, waiting to
		// be continued, owed a gate-again on another machine, or ended by its
		// real pull request's settling, a run of it going then running to its
		// end (run.ShadowOf). A continuation this machine cannot run, a
		// gate-again of a commit in another machine's clone, is said once,
		// with why, since it waits for a continuation written again.
		if state.Next == "" {
			s.notOwedNow(t, s.charterCommit)
			if state.Elsewhere {
				s.sayShadow(t.ID, "a ticket's shadow is not started on this machine", state.Why, "builder", t.Shadow, "run", state.Last.RunID)
			} else {
				delete(s.shadowSaid, t.ID)
			}
			continue
		}
		// With no charter read yet, the tick's own charter judges its batch
		// (startShadows). A shadow Builder the last charter does not register
		// is owed to be said so: no batch can name it.
		if s.lastCharter == nil || !registered(s.lastCharter, t.Shadow) || !s.notOwedUnder(s.lastCharter, t, shadowed) {
			owed = append(owed, shadowOwed{t: t, shadowed: shadowed, shadows: ticket.MarkedShadows(t, runs), gateAgain: state.Next == run.ShadowGateAgain})
		}
	}
	return owed
}

// shadowedOf is the real run a ticket's shadow shadows, among runs, its
// records: the one last, its newest shadow record by the Builder its mark
// names, names, every run of a shadow naming its first real run whatever real
// runs came later, and the first real run (ticket.ShadowedRun) where it has
// none; nil where none is found.
func shadowedOf(runs []*ticket.RunRecord, last *ticket.RunRecord) *ticket.RunRecord {
	if last == nil {
		return ticket.ShadowedRun(runs)
	}
	for _, r := range runs {
		if !r.IsShadow() && r.RunID == last.ShadowOf {
			return r
		}
	}
	return nil
}

// registered reports whether charter ch registers the Builder named.
func registered(ch *charter.Charter, name string) bool {
	_, ok := ch.Builders[name]
	return ok
}

// notOwedNow keeps ticket t as judged not owed at its version under the
// charter of commit, at the continuations its shadow records hold as the
// tick read them, which shadowsOwed passes over until any moves.
func (s *server) notOwedNow(t *ticket.Ticket, commit string) {
	if s.notOwed == nil {
		s.notOwed = map[string]notOwedAt{}
	}
	s.notOwed[t.ID] = notOwedAt{version: t.Version, commit: commit, continued: s.shadowContinued[t.ID]}
}

// settleShadow is a shadow's record r, failed where it stands in_progress and
// its run is gone (run.FailShadow): this machine's, its run not going here,
// from this machine's copy, what is left of its session stopped first;
// another machine's, past its bound and deadPast, from the records'. Any other
// is r as it is. What was said of it goes once no shadow of its ticket stands
// in_progress (failOverdue).
func (s *server) settleShadow(r *ticket.RunRecord) *ticket.RunRecord {
	if r.Status != ticket.StatusInProgress || s.children.RunningShadow(r.Ticket) {
		return r
	}
	key := keyOf(r.Ticket, true)
	why, from := "", r
	switch {
	case r.Machine == s.svc.Machine && s.going(r.Builder, r.RunID).State == locks.Free:
		kept, err := run.Kept(s.o.Paths, r.RunID)
		if err != nil || !kept.IsShadow() || kept.Ticket != r.Ticket {
			s.sayDeadAs(key, r.Ticket, "a dead shadow is left in_progress: this machine's record of it could not be read, or is another run's", "run", r.RunID, "error", fmt.Sprint(err))
			return r
		}
		s.stopSession(r.RunID)
		why, from = reasonGone, kept
	case r.Machine != s.svc.Machine && s.now().After(r.LatestEnd().Add(deadPast)):
		why = fmt.Sprintf("the shadow had not ended %s after its time limit of %s from its start%s, so its process is gone", deadPast, boundOf(r), waitsSaid(r))
	default:
		return r
	}
	failed, err := run.FailShadow(context.Background(), s.svc, from, why, s.now())
	if err != nil {
		s.sayDeadAs(key, r.Ticket, "a dead shadow's end is not recorded", "run", r.RunID, "error", err.Error())
		return r
	}
	s.log.Warn("a dead shadow's record is failed; the ticket is untouched", "ticket", r.Ticket, "builder", r.Builder, "run", r.RunID)
	return failed
}

// startShadows starts the shadows owed, as the pick starts a run: while a
// place is free, as the shadow's Builder, whatever other runs of it go;
// registered, before any file is looked at by its name; not paused, no shadow
// of its ticket going here (waitsForTicketsRun), its wait after a refused start
// over (backedOff), no run of it going
// that an older saasy started (waitsForOlderRun), and owed under this charter
// with room in its batch, every shadow going here counted, the ones started
// this tick among them (notOwedUnder), these ordinary waits asked before the
// charter's causes; still another Builder of the ticket's
// repository whose entry takes work (ticket.ShadowRule); the tick's first
// shadow on its account; ready to start, its
// account's holds asked before and after its readiness (readyToStart); within
// the account's usage share (shadowUsageRefusal), so that a shadow on a held
// account is said by its hold, the one look at the machine's run folders,
// each record read whole, a history that only grows; and the holds once more
// (heldAtLaunch) and the fail-to-pass check's lock (startWaits)
// right before its child starts, with a place taken last (start). One that
// must wait stays
// owed, and why is said in the log once a ticket until it changes; its refusal
// keeps back its own key alone, never the ticket's. One passed over for its
// Builder's registration, its mark, its Builder's entry, its account, or its
// readiness, or refused, is said on its ticket (waits.go), from its
// real run's claim on, whatever the ticket's status, once that run, where it
// is another machine's, no longer goes (heldBack).
func (s *server) startShadows(ch *charter.Charter, owed []shadowOwed) {
	usage := map[config.AccountKey][]run.Reading{}
	began := map[config.AccountKey]bool{}
	for _, o := range owed {
		if s.check.found || !s.roomLeft() {
			return
		}
		t, name, key := o.t, o.t.Shadow, keyOf(o.t.ID, true)
		heldBack := s.heldBack(t)
		builder, ok := ch.Builders[name]
		if !ok {
			s.passedOver(key, t, startShadow, reason{builder: printableBuilder(name), kind: waitUnregistered}, heldBack)
			continue
		}
		if s.builderPaused(name) || s.waitsForTicketsRun(t.ID, true) || s.backedOff(key) || s.waitsForOlderRun(name) || s.notOwedUnder(ch, t, o.shadowed) {
			continue
		}
		// The real ticket's own entry is its own, said in the log alone; the
		// shadow Builder's entry is asked before the shadow rule, which would
		// refuse it too, so that it is said by its own words.
		p, err := ch.Place(t.To, t.Model, t.Effort)
		if err != nil {
			s.sayShadow(t.ID, "a ticket's shadow is not started: the ticket's own Builder or entry does not place it", err.Error())
			s.judgedWithout(key)
			continue
		}
		if _, err := ch.Place(name, "", ""); err != nil {
			s.sayShadow(t.ID, "a ticket's shadow is not started now", err.Error())
			s.passedOver(key, t, startShadow, reason{builder: printableBuilder(name), account: builder.AccountKey(), kind: waitShadowEntry}, heldBack)
			continue
		}
		if err := ticket.ShadowRule(t, p); err != nil {
			s.sayShadow(t.ID, "a ticket's shadow is not started: its mark names no other Builder of its repository whose entry takes work", err.Error())
			s.passedOver(key, t, startShadow, reason{builder: printableBuilder(name), account: builder.AccountKey(), kind: waitShadowMark}, heldBack)
			continue
		}
		// A second shadow of the tick on one account would go by the same
		// reading of its usage as the first.
		acct := builder.AccountKey()
		if began[acct] {
			continue
		}
		secrets, why, ok := s.readyToStart(name, builder)
		if !ok {
			s.passOver(key, t, startShadow, why, heldBack)
			continue
		}
		readings, read := usage[acct]
		if !read {
			readings = s.readingsOf(acct)
			usage[acct] = readings
		}
		if why := shadowUsageRefusal(ch, acct, readings, s.now()); why != "" {
			s.judgedWithout(key)
			s.sayShadow(t.ID, "a ticket's shadow is not started now", why)
			continue
		}
		// The holds once more, right before the child starts: the read
		// of the usage may have outlasted a child's end that started one.
		if why, held := s.heldAtLaunch(name, builder); held {
			s.passOver(key, t, startShadow, why, heldBack)
			continue
		}
		if s.startWaits() {
			return
		}
		c := s.shadowChild(ch, o)
		switch s.start(c, secrets) {
		case noPlace:
			return
		case runNotStarted:
		case runStarted:
			began[acct] = true
			s.countStart(t.ID, shadowStart{builder: name, level: o.shadowed.Level, claimed: o.shadowed.StartedAt, child: c})
			delete(s.shadowSaid, t.ID)
		}
	}
}

// notOwedUnder reports whether ticket t's shadow, its real run shadowed, is
// owed none under charter ch (owedNone), its batch's count taken from the
// records the tick read and from the shadows whose records are not there yet,
// each one this daemon started or found going (shadowStarts). It is
// asked of a ticket its records still owe a run, none of its shadows
// in_progress (shadowsOwed), and again just before its shadow starts
// (startShadows), so that no batch shadows more tickets than its count; one
// owed none is said once, naming its Builder and its real run's level and
// start, and kept by the ticket's version, ch's commit, and the
// continuations its shadow records hold (notOwedNow), so that shadowsOwed
// passes it over, reading no run file for it, until any of them moves.
func (s *server) notOwedUnder(ch *charter.Charter, t *ticket.Ticket, shadowed *ticket.RunRecord) bool {
	why := owedNone(ch, t, shadowed, s.shadowRuns, s.shadowStarts)
	if why == "" {
		return false
	}
	// The real run's level as run_level, apart from the log's own level.
	s.sayShadow(t.ID, "a ticket's shadow is not owed", why, "builder", t.Shadow, "run", shadowed.RunID, "run_level", shadowed.Level, "started", shadowed.StartedAt.Format(time.RFC3339))
	s.notOwedNow(t, ch.Commit)
	return true
}

// owedNone says why ticket t's shadow, its real run shadowed, is owed none
// under charter ch, or "" where it is owed: a batch of the mark's Builder
// holds the real run by the level its record copied at the claim, never the
// ticket's level now, which can change after it, and by the start it records
// (charter.ShadowBatch.Holds); a ticket the batch already counted
// (ticket.CountedUnder, with the starts this daemon keeps) is owed whatever
// else, so that its tries and continuations go on past a move of the entry
// and past the batch's room; else the Builder's roster entry's since is not
// after the batch's from, so that a move of the entry closes it; and the
// batch has room, fewer tickets counted under it than its count. The
// charter's check keeps a real run inside one batch of a Builder at most.
func owedNone(ch *charter.Charter, t *ticket.Ticket, shadowed *ticket.RunRecord, all map[string][]*ticket.RunRecord, started map[string]shadowStart) string {
	name := t.Shadow
	var batches []charter.ShadowBatch
	for _, b := range ch.ShadowBatches {
		if b.Builder == name {
			batches = append(batches, b)
		}
	}
	if len(batches) == 0 {
		return fmt.Sprintf("no batch: the charter holds no [[shadow_batch]] of builder %s, and a shadow is owed only inside one", name)
	}
	if shadowed.Level == 0 {
		return "no level: its real run's record holds none, and a batch holds a real run by the level its claim copied"
	}
	i := slices.IndexFunc(batches, func(b charter.ShadowBatch) bool { return b.Holds(shadowed.Level, shadowed.StartedAt) })
	if i < 0 {
		var said []string
		for _, b := range batches {
			one := fmt.Sprintf("levels %v from %s", b.Levels, b.From)
			if !b.Ended.IsZero() {
				one += " to before " + b.Ended.String()
			}
			said = append(said, one)
		}
		return fmt.Sprintf("outside every batch: its real run's level and start are held by none of builder %s's (%s)", name, strings.Join(said, "; "))
	}
	b := batches[i]
	tickets := ticket.CountedUnder(b, all, startsOf(started))
	if _, in := tickets[t.ID]; in {
		return ""
	}
	if e, ok := ch.Roster.Find(ch.Builders[name].Key()); ok && e.Since.Start().After(b.From.Start()) {
		return fmt.Sprintf("its entry moved: builder %s's roster entry %s is since %s, after the %s, which the move closes", name, e.Key, e.Since, b)
	}
	if len(tickets) >= b.Count {
		return fmt.Sprintf("the batch full: the %s has shadowed tickets up to its count, %d (%d counted)", b, b.Count, len(tickets))
	}
	return ""
}

// startsOf are the starts of shadowStarts, by ticket, as the batches'
// count takes them: which tickets it counts and how many are all the daemon
// reads of that count.
func startsOf(started map[string]shadowStart) map[string]ticket.ShadowStart {
	starts := make(map[string]ticket.ShadowStart, len(started))
	for id, st := range started {
		starts[id] = ticket.ShadowStart{Builder: st.builder, Level: st.level, Claimed: st.claimed}
	}
	return starts
}

// pruneStarts lets go of each start the batches no longer need to count
// themselves: one whose record is in the records the tick's shadows are
// judged from (shadowRuns), by the run its child said, since the records
// count it from there; and one whose child has ended with no run, refused
// before its record, which nothing counts. Whether the child has ended is
// asked before its run, so that a run said just before its end is seen. One
// found by its ticket's lock goes at every tick, which looks at the lock
// again (countHeld).
func (s *server) pruneStarts() {
	for id, st := range s.shadowStarts {
		if st.byLock {
			delete(s.shadowStarts, id)
			continue
		}
		ended, runID := false, ""
		if st.child != nil {
			ended = st.child.hasEnded()
			runID = st.child.RunID()
		}
		recorded := runID != "" && slices.ContainsFunc(s.shadowRuns[id], func(r *ticket.RunRecord) bool { return r.RunID == runID })
		if recorded || (ended && runID == "") {
			delete(s.shadowStarts, id)
		}
	}
}

// countHeld finds which of the marked tickets, none with a shadow of this
// daemon's going, has a shadow going here by its lock, and counts each as
// started: a daemon before this one, or a person, started it, and until its
// record lands nothing else shows that it takes a place in its batch. A lock
// not known shows no shadow, so its ticket's stays owed and counts for no
// place, and its start waits and says why (startShadows).
func (s *server) countHeld(marked []*ticket.Ticket) map[string]bool {
	held := map[string]bool{}
	for _, t := range marked {
		if run.LookAtLock(s.ticketLock(t.ID, true)).State != locks.Held {
			continue
		}
		held[t.ID] = true
		if shadowed := ticket.ShadowedRun(s.shadowRuns[t.ID]); shadowed != nil {
			s.countStart(t.ID, shadowStart{builder: t.Shadow, level: shadowed.Level, claimed: shadowed.StartedAt, byLock: true})
		}
	}
	return held
}

func (s *server) countStart(id string, st shadowStart) {
	if s.shadowStarts == nil {
		s.shadowStarts = map[string]shadowStart{}
	}
	s.shadowStarts[id] = st
}

// readingsOf are account's usage readings on this machine that count now, by
// its server and its name, by the daemon's one run.Usage, so that an ended
// run's record is read once whatever the ticks.
func (s *server) readingsOf(account config.AccountKey) []run.Reading {
	if s.usageRead != nil {
		s.usageRead(account)
	}
	if s.usage == nil {
		s.usage = &run.Usage{Paths: s.o.Paths}
	}
	return s.usage.Account(account, s.now())
}

// sayShadow says why a ticket's shadow is not started, or not owed, with
// attrs beside why, once a ticket until what is said of it changes.
func (s *server) sayShadow(id, msg, why string, attrs ...any) {
	if s.shadowSaid == nil {
		s.shadowSaid = map[string]string{}
	}
	line := msg + ": " + why + " " + fmt.Sprint(attrs...)
	if s.shadowSaid[id] == line {
		return
	}
	s.shadowSaid[id] = line
	s.log.Warn(msg, append([]any{"ticket", id, "shadow", true, "why", why}, attrs...)...)
}

// shadowUsageRefusal says why no shadow on account starts now, or "" when its
// usage lets one: any of its usage windows past shadow_usage_max by its
// newest reading among this machine's runs on it, in any of the machine's
// projects, a reading past its window's length counting no more (readings,
// run.Usage.Account), the run whose reading it is named, a window whose
// reset has passed counting as unused and an account with no reading yet
// taking its first.
func shadowUsageRefusal(ch *charter.Charter, account config.AccountKey, readings []run.Reading, now time.Time) string {
	usageMax := (&charter.Contents{ShadowUsageMax: ch.ShadowUsageMax}).ShadowUsage()
	for _, w := range readings {
		if w.ResetsAt > 0 && w.ResetsAt <= now.Unix() {
			continue
		}
		if w.Used*100 > float64(usageMax) {
			return fmt.Sprintf("account %s's %s window is %.0f%% used by its newest reading on this machine, run %s's, past shadow_usage_max's %d%%", account, w.Name, w.Used*100, w.RunID, usageMax)
		}
	}
	return ""
}

// shadowEnded is ended for a shadow's child: one refused before it started
// for what ends without a change of the ticket, exiting run.BusyExit, holds
// nothing, as a real run refused so does, and is owed again once that has
// ended; an owed run refused otherwise wrote its record held in its place, and
// said its run, which waits to be continued (run.Driver.Shadow), so one that
// said none, refused before its records were read or its write failed, has its
// next start wait, and its ticket says why at the next tick; one that ended
// without recording its end, or that the
// backstop killed, has what is left of its session stopped and its record
// failed from this machine's copy (run.FailShadow), as endGone does a real
// run's; and its end is weighed against the holds, as any run's is, and said
// with a real run's table's verdict on it. Nothing of the ticket is written
// or judged here: the next tick owes the shadow its next run where its own records
// say so (run.ShadowNow), again, again from its branch, or a gate-again, and
// else it waits to be continued.
func (s *server) shadowEnded(c *child, runID, last string, killed bool, wait time.Duration) {
	attrs := []any{"ticket", c.Ticket, "builder", c.Builder, "run", runID, "exit", c.exitCode(), "shadow", true}
	switch {
	case runID == "" && c.busy():
		s.log.Info("shadow refused before it started, for what ends without a change of the ticket; nothing is held, and its shadow is owed again once that has ended", append(attrs, "reason", last)...)
		return
	case runID == "":
		s.log.Warn("shadow refused before it started; its next start waits", append(attrs, "reason", last, "waits", wait.String())...)
		return
	}
	rec := s.endRecord(c, runID)
	if rec == nil {
		return
	}
	if rec.Status == ticket.StatusInProgress {
		if s.stopping.Load() && !killed {
			s.log.Warn("shadow ended without recording its end while the daemon stops; the next start fails it", attrs...)
			return
		}
		why := reasonGone
		if killed {
			why = "the backstop killed the shadow past its bound"
		}
		s.stopSession(runID)
		failed, err := run.FailShadow(context.Background(), s.svc, rec, why, s.now())
		if err != nil {
			s.log.Warn("a shadow's end is not recorded", append(attrs, "error", err.Error())...)
			return
		}
		rec = failed
	}
	// A run sent back is said and not judged, as a real round sent back is.
	judged, sentBack := "", run.ShadowSentBack(rec)
	switch {
	case sentBack:
	case rec.Status == ticket.StatusFailed:
		judged = run.Judge(rec).Verdict
	case rec.Status == ticket.StatusBlocked:
		judged = run.VerdictWait
	}
	s.log.Info("shadow ended", append(attrs, "status", rec.Status, "pushed", rec.Pushed, "judged", judged, "sent_back", sentBack, "gate_again", c.GateAgain)...)
	s.sayUsage(rec)
	s.weigh(rec)
}

// isShadowKey reports whether a key of the daemon's books is a shadow's.
func isShadowKey(key string) bool { return strings.HasSuffix(key, shadowKey) }
