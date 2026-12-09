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
// shadow from the records, so that a daemon started again owes it still: one
// per ticket, a try a real run's table would send again tried again, as many
// times as a real run is (run.ShadowTries). A shadow starts after the real
// runs, in the room the cap leaves, as its own Builder, while that Builder has
// no real ticket the pick holds for a busy repository or Builder, held to the
// charter's shadows_per_window and shadow_usage_max (shadowWindowRefusal,
// shadowUsageRefusal), and kept apart from the ticket's real run in the
// daemon's books by its key (child.key), each book letting go of what it no
// longer needs.

// shadowOwed is a ticket owed a shadow, and the real run it shadows.
type shadowOwed struct {
	t        *ticket.Ticket
	shadowed *ticket.RunRecord
}

// shadowStart is a shadow this daemon started: the roster entry it counts
// against, when, and its child, which says its run. A started shadow's record
// lands only after its setup, so the window counts these beside the records
// until it is there (pruneStarts).
type shadowStart struct {
	key   config.Key
	at    time.Time
	child *child
}

// notOwedAt is where a marked ticket was judged not owed: its version, and
// the commit of the charter whose roster judged it (notOwedUnder).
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
// said only then, its real run started within the shadow entry's window by
// the last charter read (notOwedUnder). A ticket judged not owed so, by its
// tries or its window, none of its shadows in_progress, is kept as not owed
// at its version under the last charter read (notOwedNow) and passed over
// before the run files are read, so that, nothing else owed, the tick reads
// neither them nor the charter; a charter read since judges it again. What
// was said of a ticket no longer owed, nor judged not owed by its window, is
// let go.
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
		if s.lastCharter == nil || !s.notOwedUnder(s.lastCharter, t, shadowed) {
			owed = append(owed, shadowOwed{t: t, shadowed: shadowed})
		}
	}
	return owed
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
// cap, as the shadow's Builder, registered and still another Builder of the
// ticket's repository whose entry takes work (ticket.ShadowRule), with no
// real ticket the tick's pick held for a busy repository or Builder
// (waiting), free of any run and not paused, owed under this charter
// (notOwedUnder), within the entry's window (shadowWindowRefusal), startable
// here, with no hold on its server or account, and only then within the
// account's usage share (shadowUsageRefusal), the one look at the machine's run
// folders, each record read whole, a history that only grows.
// One that must wait stays owed; its refusal holds its own key alone, never
// the ticket's, and is said once a ticket until it changes.
func (s *server) startShadows(ch *charter.Charter, owed []shadowOwed) {
	s.pruneStarts(ch)
	usage := map[config.AccountKey][]run.Reading{}
	for _, o := range owed {
		if s.running() >= s.cap {
			return
		}
		t, name := o.t, o.t.Shadow
		builder, ok := ch.Builders[name]
		if !ok || s.waiting[name] || s.builderBusy(name) || s.builderPaused(name) {
			continue
		}
		p, err := ch.Place(t.To, t.Model, t.Effort)
		if err == nil {
			err = ticket.ShadowRule(t, p)
		}
		if err != nil {
			s.sayShadow(t.ID, "a ticket's shadow is not started: its mark names no other Builder of its repository whose entry takes work", err.Error())
			continue
		}
		own, err := ch.Place(name, "", "")
		if err != nil {
			s.sayShadow(t.ID, "a ticket's shadow is not started now", err.Error())
			continue
		}
		if s.notOwedUnder(ch, t, o.shadowed) {
			continue
		}
		if why := shadowWindowRefusal(ch, own.Entry, t.ID, s.shadowRuns, s.shadowStarts); why != "" {
			s.sayShadow(t.ID, "a ticket's shadow is not started now", why)
			continue
		}
		secrets, ok := s.startable(name, builder)
		if !ok || s.heldFor(config.ServerOf(builder.Harness), builder.Account) {
			continue
		}
		key := builder.AccountKey()
		readings, read := usage[key]
		if !read {
			readings = s.readingsOf(key)
			usage[key] = readings
		}
		if why := shadowUsageRefusal(ch, key, readings, s.now()); why != "" {
			s.sayShadow(t.ID, "a ticket's shadow is not started now", why)
			continue
		}
		c := &child{Ticket: t.ID, Builder: name, Shadow: true, Version: t.Version, Started: s.now(), Bound: boundOf(o.shadowed)}
		if s.start(c, secrets) {
			if s.shadowStarts == nil {
				s.shadowStarts = map[string]shadowStart{}
			}
			s.shadowStarts[t.ID] = shadowStart{key: own.Entry.Key, at: s.now(), child: c}
			delete(s.shadowSaid, t.ID)
		}
	}
}

// notOwedUnder reports whether ticket t's shadow is owed no more under charter
// ch: its real run, shadowed, started before the shadow entry's window, from
// its roster since, so that an entry's move starts no shadow marked for
// the tier before. It is asked only of a ticket its tries still owe, none of
// its shadows in_progress (shadowsOwed), said once, and kept by the ticket's
// version and ch's commit (notOwedNow), so that shadowsOwed passes it over,
// reading no run file for it, until a charter read since judges it again.
func (s *server) notOwedUnder(ch *charter.Charter, t *ticket.Ticket, shadowed *ticket.RunRecord) bool {
	own, err := ch.Place(t.Shadow, "", "")
	if err != nil || !shadowed.StartedAt.Before(own.Entry.Since.Start()) {
		return false
	}
	s.sayShadow(t.ID, "a ticket's shadow is not owed: its real run started before the shadow's entry's window", fmt.Sprintf("real run %s started %s, and entry %s's window starts %s", shadowed.RunID, shadowed.StartedAt.Format(time.RFC3339), own.Entry.Key, own.Entry.Since))
	s.notOwedNow(t, ch.Commit)
	return true
}

// pruneStarts lets go of each start the window no longer needs to count
// itself: one whose record is in the records the tick's shadows were judged
// from (shadowRuns), by the run its child said, since the records count it
// from there; and one its entry's window under ch has moved past, or whose
// entry ch's roster no longer lists, which no window counts again.
func (s *server) pruneStarts(ch *charter.Charter) {
	for id, st := range s.shadowStarts {
		e, listed := ch.Roster.Find(st.key)
		moved := ch.Roster != nil && (!listed || st.at.Before(e.Since.Start()))
		runID := ""
		if st.child != nil {
			runID = st.child.RunID()
		}
		recorded := runID != "" && slices.ContainsFunc(s.shadowRuns[id], func(r *ticket.RunRecord) bool { return r.RunID == runID })
		if moved || recorded {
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

// sayShadow says why a ticket's shadow is not started, once a ticket until
// what is said of it changes.
func (s *server) sayShadow(id, msg, why string) {
	if s.shadowSaid == nil {
		s.shadowSaid = map[string]string{}
	}
	if s.shadowSaid[id] == msg+": "+why {
		return
	}
	s.shadowSaid[id] = msg + ": " + why
	s.log.Warn(msg, "ticket", id, "shadow", true, "why", why)
}

// shadowWindowRefusal says why no shadow whose roster entry is e starts now
// on ticket id, or "" when its window lets one: the entry's window, since
// its roster since, holding shadows_per_window shadowed tickets
// already, by the records (all, by ticket) and by the shadows this daemon has
// started (started, by ticket), id not among them, a ticket counted once
// whatever its tries.
func shadowWindowRefusal(ch *charter.Charter, e charter.Entry, id string, all map[string][]*ticket.RunRecord, started map[string]shadowStart) string {
	k, since := e.Key, e.Since.Start()
	shadowed := map[string]bool{}
	for _, runs := range all {
		for _, r := range runs {
			en := r.RunEntry
			if r.IsShadow() && !r.StartedAt.Before(since) && en.Role == k.Role && en.Kind == k.Kind && en.Harness == k.Harness && en.Model == k.Model && en.Effort == k.Effort {
				shadowed[r.Ticket] = true
			}
		}
	}
	for t, st := range started {
		if st.key == k && !st.at.Before(since) {
			shadowed[t] = true
		}
	}
	perWindow, _ := (&charter.Contents{ShadowsPerWindow: ch.ShadowsPerWindow, ShadowUsageMax: ch.ShadowUsageMax}).Shadows()
	if !shadowed[id] && len(shadowed) >= perWindow {
		return fmt.Sprintf("entry %s has shadowed %d tickets since %s, its window's start, and shadows_per_window is %d: none starts until the charter raises it", k, len(shadowed), e.Since, perWindow)
	}
	return ""
}

// shadowUsageRefusal says why no shadow on account starts now, or "" when its
// usage lets one: any of its usage windows past shadow_usage_max by its
// newest reading among this machine's runs on it, in any of the machine's
// projects, a reading past its window's length counting no more (readings,
// run.Usage.Account), the run whose reading it is named, a window whose
// reset has passed counting as unused and an account with no reading yet
// taking its first.
func shadowUsageRefusal(ch *charter.Charter, account config.AccountKey, readings []run.Reading, now time.Time) string {
	_, usageMax := (&charter.Contents{ShadowsPerWindow: ch.ShadowsPerWindow, ShadowUsageMax: ch.ShadowUsageMax}).Shadows()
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
