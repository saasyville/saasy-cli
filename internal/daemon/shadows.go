package daemon

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// Shadow runs, a ticket run again beside its real run. A task marked shadow
// whose real run has claimed it, its base commit in the records, is owed a
// shadow from the records, so that a daemon started again owes it still, only
// inside an open batch of the charter's [[shadow_batch]] tables with room
// (owedNone): one per ticket, a try a real run's table would send again tried
// again, as many times as a real run is (run.ShadowTries). A shadow starts
// after the real runs, in the room the cap leaves, as its own Builder, while
// that Builder has no real ticket the pick holds for a busy repository or
// Builder, its batch's room judged again and the charter's shadow_usage_max
// held (shadowUsageRefusal), and is kept apart from the ticket's real run in
// the daemon's books by its key (child.key), each book letting go of what it
// no longer needs.

// shadowOwed is a ticket owed a shadow, and the real run it shadows.
type shadowOwed struct {
	t        *ticket.Ticket
	shadowed *ticket.RunRecord
}

// shadowStart is a shadow this daemon started: its Builder, the level and the
// start of the real run it shadows, which place it in a batch, and its child,
// which says its run. A started shadow's record lands only after its setup,
// so a batch counts these beside the records until it is there or its child
// has ended with no run (pruneStarts).
type shadowStart struct {
	builder string
	level   int
	claimed time.Time
	child   *child
}

// notOwedAt is where a marked ticket was judged not owed: its version, and
// the commit of the charter whose batches judged it (notOwedUnder).
type notOwedAt struct {
	version int
	commit  string
}

// shadowsOwed are the tickets owed a shadow now, oldest first, and every
// record of the run files they were judged from: a task marked shadow, in no
// conflict, whose real run has claimed (ticket.ShadowedRun), with no shadow
// going here, none held at its version, its shadows settled first
// (settleShadow: one left in_progress by a run gone is failed), none standing
// in_progress, no try that ended its shadow (run.ShadowTries), and, judged and
// said only then, its real run held by an open batch with room by the last
// charter read (notOwedUnder), or by the tick's own charter where none was
// read yet (startShadows), its shadow Builder one the last charter
// registers, since no batch can name another, which is owed to be said so;
// the starts the records now hold, or whose
// children ended with no run, let go first (pruneStarts). A ticket judged not owed so, by its tries or its batch, none
// of its shadows in_progress, is kept as not owed at its version under the
// last charter read (notOwedNow) and passed over before the run files are
// read, so that, nothing else owed, the tick reads neither them nor the
// charter; a charter read since judges it again. What was said of a ticket no
// longer owed, nor judged not owed, is let go.
func (s *server) shadowsOwed() (owed []shadowOwed) {
	entries, err := s.svc.Index.List(ticket.Filter{Project: s.o.Project, Type: ticket.TypeTask, IncludeClosed: true})
	if err != nil {
		return nil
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
		if n, judged := s.notOwed[t.ID]; judged && n == (notOwedAt{version: t.Version, commit: s.charterCommit}) {
			continue
		}
		delete(s.notOwed, t.ID)
		if !s.children.RunningShadow(t.ID) && !s.isHeld(keyOf(t.ID, true), t.Version) {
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
	for _, t := range marked {
		shadowed := ticket.ShadowedRun(all[t.ID])
		if shadowed == nil {
			continue
		}
		var shadows []*ticket.RunRecord
		for _, r := range all[t.ID] {
			if r.IsShadow() {
				shadows = append(shadows, s.settleShadow(r))
			}
		}
		if slices.ContainsFunc(shadows, func(r *ticket.RunRecord) bool { return r.Status == ticket.StatusInProgress }) {
			continue
		}
		if n, ended := run.ShadowTries(shadows); ended != "" || n > ticket.MaxRetries {
			s.notOwedNow(t, s.charterCommit)
			delete(s.shadowSaid, t.ID)
			continue
		}
		// With no charter read yet, the tick's own charter judges its batch
		// (startShadows). A shadow Builder the last charter does not register
		// is owed to be said so: no batch can name it.
		if s.lastCharter == nil || !registered(s.lastCharter, t.Shadow) || !s.notOwedUnder(s.lastCharter, t, shadowed) {
			owed = append(owed, shadowOwed{t: t, shadowed: shadowed})
		}
	}
	return owed
}

// registered reports whether charter ch registers the Builder named.
func registered(ch *charter.Charter, name string) bool {
	_, ok := ch.Builders[name]
	return ok
}

// notOwedNow keeps ticket t as judged not owed at its version under the
// charter of commit, which shadowsOwed passes over until either moves.
func (s *server) notOwedNow(t *ticket.Ticket, commit string) {
	if s.notOwed == nil {
		s.notOwed = map[string]notOwedAt{}
	}
	s.notOwed[t.ID] = notOwedAt{version: t.Version, commit: commit}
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
	case r.Machine == s.svc.Machine && !s.going(r.Builder, r.RunID):
		kept, err := run.Kept(s.o.Paths, r.RunID)
		if err != nil || !kept.IsShadow() || kept.Ticket != r.Ticket {
			s.sayDeadAs(key, r.Ticket, "a dead shadow is left in_progress: this machine's record of it could not be read, or is another run's", "run", r.RunID, "error", fmt.Sprint(err))
			return r
		}
		s.stopSession(r.RunID)
		why, from = reasonGone, kept
	case r.Machine != s.svc.Machine && s.now().After(r.StartedAt.Add(boundOf(r)+deadPast)):
		why = fmt.Sprintf("the shadow had not ended %s after its time limit of %s from its start, so its process is gone", deadPast, boundOf(r))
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

// startShadows starts the shadows owed, as the pick starts a run: under the
// cap, as the shadow's Builder, with no real ticket the tick's pick held for
// a busy repository or Builder (waiting) and free of any run; registered,
// before any file is looked at by its name; not paused, and owed under this
// charter with room in its batch, every shadow this daemon has started
// counted, the ones this tick among them (notOwedUnder), these ordinary waits
// asked before the charter's causes; still another Builder of the ticket's
// repository whose entry takes work (ticket.ShadowRule); ready to start, its
// account's holds asked before and after its readiness (readyToStart); within
// the account's usage share (shadowUsageRefusal), so that a shadow on a held
// account is said by its hold, the one look at the machine's run folders,
// each record read whole, a history that only grows; and the holds once more
// right before its child starts (heldAtLaunch). One that must wait stays
// owed; its refusal holds its own key alone, never the ticket's, and is said
// once a ticket until it changes. One passed over for its Builder's
// registration, its mark, its Builder's entry, its account, or its readiness
// is said on its ticket (waits.go), from its
// real run's claim on, whatever the ticket's status, once that run, where it
// is another machine's, no longer goes (heldBack).
func (s *server) startShadows(ch *charter.Charter, owed []shadowOwed) {
	usage := map[config.AccountKey][]run.Reading{}
	for _, o := range owed {
		if s.running() >= s.cap {
			return
		}
		t, name, key := o.t, o.t.Shadow, keyOf(o.t.ID, true)
		if s.waiting[name] || s.builderBusy(name) {
			continue
		}
		heldBack := s.heldBack(t)
		builder, ok := ch.Builders[name]
		if !ok {
			s.passedOver(key, t, startShadow, reason{builder: printableBuilder(name), kind: waitUnregistered}, heldBack)
			continue
		}
		if s.builderPaused(name) || s.notOwedUnder(ch, t, o.shadowed) {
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
		secrets, why, ok := s.readyToStart(name, builder)
		if !ok {
			s.passOver(key, t, startShadow, why, heldBack)
			continue
		}
		acct := builder.AccountKey()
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
		// The holds once more, the last ask before the child starts: the read
		// of the usage may have outlasted a child's end that started one.
		if why, held := s.heldAtLaunch(name, builder); held {
			s.passOver(key, t, startShadow, why, heldBack)
			continue
		}
		s.judgedWithout(key)
		c := &child{Ticket: t.ID, Builder: name, Shadow: true, Version: t.Version, Started: s.now(), Bound: boundOf(o.shadowed)}
		if s.start(c, secrets) {
			if s.shadowStarts == nil {
				s.shadowStarts = map[string]shadowStart{}
			}
			s.shadowStarts[t.ID] = shadowStart{builder: name, level: o.shadowed.Level, claimed: o.shadowed.StartedAt, child: c}
			delete(s.shadowSaid, t.ID)
		}
	}
}

// notOwedUnder reports whether ticket t's shadow, its real run shadowed, is
// owed none under charter ch (owedNone), its batch's count taken from the
// records the tick read and from every shadow this daemon has started. It is
// asked of a ticket its tries still owe, none of its shadows in_progress
// (shadowsOwed), and again just before its shadow starts (startShadows), so
// that no batch shadows more tickets than its count; one owed none is said
// once, naming its Builder and its real run's level and start, and kept by
// the ticket's version and ch's commit (notOwedNow), so that shadowsOwed
// passes it over, reading no run file for it, until either moves.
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
// (charter.ShadowBatch.Holds); the Builder's roster entry's since is not after
// the batch's from, so that a move of the entry closes it; and the batch has
// room, fewer tickets counted under it (ticket.CountedUnder, with the starts
// this daemon keeps) than its count, the ticket itself not among them, one
// already counted never refused for room, so that its tries go on. The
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
	if e, ok := ch.Roster.Find(ch.Builders[name].Key()); ok && e.Since.Start().After(b.From.Start()) {
		return fmt.Sprintf("its entry moved: builder %s's roster entry %s is since %s, after the %s, which the move closes", name, e.Key, e.Since, b)
	}
	tickets := ticket.CountedUnder(b, all, startsOf(started))
	if _, in := tickets[t.ID]; !in && len(tickets) >= b.Count {
		return fmt.Sprintf("the batch full: the %s has shadowed tickets up to its count, %d (%d counted)", b, b.Count, len(tickets))
	}
	return ""
}

// startsOf are the shadows this daemon started, by ticket, as the batches'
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
// asked before its run, so that a run said just before its end is seen. A
// restart keeps none: a start's run lock keeps its Builder busy until its
// record lands.
func (s *server) pruneStarts() {
	for id, st := range s.shadowStarts {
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
// for another run on its repository or a sign-in or a removal of its account,
// exiting run.BusyExit, holds nothing, as a real run refused so does, and is
// owed again once that has ended; one refused before it started otherwise
// holds its own key alone; one that ended without recording its end, or that
// the backstop killed, has what is left of its session stopped and its record
// failed from this machine's copy (run.FailShadow), as endGone does a real
// run's; and its end is weighed against the holds, as any run's is. Nothing
// of the ticket is written or judged: the next tick owes a shadow again where
// a real run's table would send its try again (run.ShadowTries).
func (s *server) shadowEnded(c *child, runID, last string, killed bool) {
	attrs := []any{"ticket", c.Ticket, "builder", c.Builder, "run", runID, "exit", c.exitCode(), "shadow", true}
	switch {
	case runID == "" && c.exitCode() == strconv.Itoa(run.BusyExit):
		s.log.Info("shadow refused before it started, another run being on its repository or its account being signed in; nothing is held, and its shadow is owed again once that has ended", append(attrs, "reason", last)...)
		return
	case runID == "":
		s.log.Warn("shadow refused before it started; its shadow is held until the ticket's version changes, the charter moves, or the daemon restarts, and the ticket is untouched", append(attrs, "reason", last)...)
		s.hold(c.key(), c.Version)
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
	s.log.Info("shadow ended", append(attrs, "status", rec.Status, "pushed", rec.Pushed)...)
	s.sayUsage(rec)
	s.weigh(rec)
}

// isShadowKey reports whether a key of the daemon's books is a shadow's.
func isShadowKey(key string) bool { return strings.HasSuffix(key, shadowKey) }
