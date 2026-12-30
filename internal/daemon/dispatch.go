package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// In one tick, after the lease, the records are pulled and the Architect's
// records clone taken into them; the dead runs the start could not look at are
// failed once a pull reaches origin (rule 2), and the runs past their bounds
// on any machine (rule 3); the open pull requests are asked of their hosts
// (poll.go); a gate-again owed for another Builder's run is dropped
// (stillItsRuns); then, unless the project's pause stands or a fail-to-pass check
// goes on this machine (checklock.go), which is asked here and again right
// before each start, the charter is read at
// origin's commit when there is something to start, the gate-again runs owed
// are started, the pick made, a child started for each ticket picked, and the
// shadows owed started, each Builder's holds asked at its start; then a
// ticket passed over because its Builder cannot start here, its account is
// held, or the charter does not register it or refuses a shadow's mark or
// entry, is told why (waits.go); then, and also at a tick that stopped short
// of a start but for want of the records, one thing the fail-to-pass check
// found is told (checktold.go); last, one piece of the work the charter lists
// for after hours is started (afterhours.go).

// dispatch is the tick's steps after the lease. Nothing here ends the
// daemon: what fails is said, once until it changes, and tried again next
// tick. What the fail-to-pass check found is told at a tick that started
// nothing too, but only by records that are origin's and were read, which show
// what was told already, and which name every merge. After-hours work comes
// last, so that no run that could start waits for it.
func (s *server) dispatch(ctx context.Context) {
	if !s.dispatchRuns(ctx) {
		s.heldBackBy(holdUnpulled)
		return
	}
	s.tellCheck(ctx)
	s.startAfterHours(ctx)
}

// dispatchRuns is the tick's steps up to the last start and the comments of
// the tickets passed over, and reports whether the records are origin's as of
// this tick, and were read where it came to that.
func (s *server) dispatchRuns(ctx context.Context) (current bool) {
	// A failed fetch is the service's warning. Runs can still use this
	// machine's copy, but after-hours work needs current records.
	pulled, err := pullAtTick(s.svc, ctx)
	if err != nil {
		s.sayOnce(&s.recordsSaid, "the records could not be brought up to date; nothing is dispatched until they are", err.Error())
		s.after.fault(holdUnpulled, err.Error())
		s.found(problemRecords)
		s.pullFailed = true
		return false
	}
	fetched := pulled.Fetched
	if pulled.FetchErr != nil {
		s.after.fault(holdUnpulled, pulled.FetchErr.Error())
	}
	// A problem the pull found ends with a pull that succeeds, whether or
	// not the tick reads the records after it; one the read found ends with
	// a read that succeeds (candidates).
	if s.pullFailed {
		s.recordsSaid, s.pullFailed = "", false
	}
	s.takeArchitectRecords(ctx)
	// The copies for the reads of tickets that are done, their shadows' keep
	// ended, or gone, at most once an hour, judged by the records as pulled.
	s.sweepPulls()
	// Rule 2, the dead runs and what is left of the sessions of runs not
	// going, when the start could not pull the records: at the first tick
	// that could, before the pick.
	if s.deadOwed && fetched {
		s.log.Info("the records are pulled; the dead runs the start could not look at are looked at now")
		s.failDeadPulled(ctx)
		s.stopLeftSessions(ctx)
	}
	// The runs past their bounds on any machine (rule 3), under the pause
	// and the vendor hold too.
	s.failOverdue()
	// The open pull requests, under the pause and the vendor hold too: a
	// merge is a fact about the host, and the poll launches nothing.
	s.poll(ctx)
	// While the project's pause stands (pause.json), nothing is picked and no
	// gate-again started. The pull and the take above go on, and so do the
	// dead runs' failures; the tick renews the lease, and the runs going
	// finish and have their ends recorded. The holds per server and account
	// are asked of each ticket's Builder at the pick; both are asked at every
	// tick, so that each is said when it lifts.
	paused := s.projectPaused()
	s.heldFor("", "")
	candidates, owed, err := s.candidates()
	if err != nil {
		s.sayOnce(&s.recordsSaid, "the records could not be read; nothing is dispatched until they can", err.Error())
		s.after.fault(holdUnpulled, err.Error())
		s.found(problemRecords)
		return false
	}
	s.recordsSaid = ""
	// Before anything that may hold the starts back, since this starts nothing
	// and the ticket promises a gate-again until it is done.
	owed = s.stillItsRuns(ctx, owed)
	if paused {
		return fetched
	}
	// A piece of the fail-to-pass check's work holds every start as the pause
	// does, before any ticket is judged, so none is held, judged, or told for
	// it. The pick asks again right before each start (startWaits).
	if s.waitsForCheck() {
		return fetched
	}
	shadows := s.shadowsOwed()
	s.keepAsked(candidates, owed, shadows, nil)
	if (len(candidates) == 0 && len(owed) == 0 && len(shadows) == 0) || s.staleSaid || !s.placeFree() {
		return fetched
	}
	// The charter, at origin's commit, as run reads it: a charter that is
	// uncommitted, diverged, or ahead of origin holds every dispatch, as it
	// holds a run. It is read only when there is something to pick and room to
	// run it: nothing is dispatched without it either way, and each read
	// asks origin. A marked ticket the last charter read judged not owed is
	// nothing to pick (shadowsOwed).
	ch, err := charter.At(s.o.Paths, s.o.Project, s.o.Proj).OpenForRun(ctx)
	if err != nil {
		s.sayOnce(&s.charterSaid, "the charter holds every dispatch until it is mended", err.Error())
		s.found(problemCharter)
		return fetched
	}
	if s.charterSaid != "" {
		s.log.Info("the charter reads again; dispatching", "commit", ch.Commit)
		s.charterSaid = ""
	}
	if ch.Commit != s.charterCommit {
		// A new charter may make a refused ticket pass: every hold goes.
		if n := s.releaseHolds(); s.charterCommit != "" && n > 0 {
			s.log.Info("the charter moved; every held ticket is tried again", "commit", ch.Commit, "held", n)
		}
		s.charterCommit = ch.Commit
	}
	s.lastCharter = ch
	s.noteJobs(ch)
	s.lookAtRules(ctx, ch)
	s.pick(ctx, ch, candidates, owed, shadows)
	return fetched
}

// lookAtRules lets every held ticket go where the commit this machine keeps
// for the project's rules has changed since the last look, as a sync of the
// studio changes it: a run refused because those rules were not known here, or
// because its instructions were too long with them or with the project's
// skills, is told to sync, so the sync must free it. Rules that cannot be read
// let nothing go and stop no dispatch, since a run, which reads them itself,
// is refused and says why; once they read again after that, the holds go too,
// whatever the commit, because the mend may have left it where it was.
func (s *server) lookAtRules(ctx context.Context, ch *charter.Charter) {
	commit, err := ch.RulesCommit(ctx)
	if err != nil {
		s.sayOnce(&s.rulesSaid, "which of the project's rules are in force here cannot be told; a run is refused before its claim until it can", err.Error())
		return
	}
	if commit == s.rulesCommit && s.rulesSaid == "" {
		return
	}
	s.rulesCommit, s.rulesSaid = commit, ""
	if n := s.releaseHolds(); n > 0 {
		s.log.Info("the project's rules in force here changed, or read again; every held ticket is tried again", "commit", commit, "held", n)
	}
}

// keepAsked lets go of what is kept of each start that is asked for no more: the
// reason its ticket was told, which a held ticket and one of behind, whose
// Builder's earlier ticket was judged in its place, lose too; its wait after a
// refusal; and what was said of its locks, and of its repository's lanes. A
// ticket whose owed run could not be read this time keeps all of it.
func (s *server) keepAsked(candidates, owed []*ticket.Ticket, shadows []shadowOwed, behind map[string]bool) {
	present := map[string]bool{}
	for id := range s.owedUnread {
		present[id] = true
	}
	for _, t := range candidates {
		present[t.ID] = !s.isHeld(t.ID, t.Version) && !behind[t.ID]
	}
	for _, t := range owed {
		present[t.ID] = true
	}
	for _, o := range shadows {
		present[keyOf(o.t.ID, true)] = true
	}
	s.keepPresent(present)
	for _, t := range candidates {
		present[t.ID] = true
	}
	s.keepBackoffs(present)
	s.keepUnread(candidates, owed, shadows)
	s.keepLanesSaid(slices.Concat(candidates, owed))
}

// pick is the tick's starts under charter ch: the gate-agains owed, which cost
// no session and hold their lanes already, the queue's candidates, and the
// shadows owed; then the tick's comment. A fail-to-pass check found going right
// before a start (startWaits) ends the starts, as one that found no place does
// (roomLeft): the tick then says what it judged before. What was said of a
// ticket is kept or let go after the walk, since a lock can change under it and
// give a turn to a ticket that had none.
func (s *server) pick(ctx context.Context, ch *charter.Charter, candidates, owed []*ticket.Ticket, shadows []shadowOwed) {
	s.check.found, s.full, s.lanes = false, false, nil
	s.beginJudging()
	s.startOwed(ctx, ch, owed)
	behind := s.startQueue(ch, candidates)
	s.startShadows(ch, shadows)
	s.keepAsked(candidates, owed, shadows, behind)
	s.sayWaits(ctx)
}

// startQueue walks the candidates to their end, in their order, and starts each
// that can start, judged as it is then. One that cannot is passed over at once
// and holds up none behind it, but for a wait that is its Builder's own, which
// every later ticket of that Builder has too: it is not asked again, nothing is
// said of those tickets, and startQueue returns them. The ordinary waits are
// asked first and unsaid, a Builder is registered before a file is looked at by
// its name, and a place is taken last (start).
func (s *server) startQueue(ch *charter.Charter, candidates []*ticket.Ticket) (behind map[string]bool) {
	behind = map[string]bool{}
	waits := map[string]bool{}
	for _, t := range candidates {
		switch {
		case s.isHeld(t.ID, t.Version):
			continue
		case waits[t.To]:
			behind[t.ID] = true
			continue
		case s.check.found || !s.roomLeft():
			return behind
		case s.waitsForLane(ch, t) || s.waitsForTicketsRun(t.ID, false) || s.backedOff(t.ID):
			continue
		}
		builder, ok := ch.Builders[t.To]
		if !ok {
			s.log.Debug("ticket skipped: its builder is not registered in the charter", "ticket", t.ID, "builder", t.To)
			s.passedOver(t.ID, t, startTurn, reason{builder: printableBuilder(t.To), kind: waitUnregistered}, false)
			waits[t.To] = true
			continue
		}
		if s.builderPaused(t.To) || s.waitsForOlderRun(t.To) {
			waits[t.To] = true
			continue
		}
		secrets, why, ok := s.readyToStart(t.To, builder)
		if !ok {
			s.passOver(t.ID, t, startTurn, why, false)
			waits[t.To] = true
			continue
		}
		if s.startWaits() {
			return behind
		}
		// The child's bound is read here, from the ticket and the charter the
		// pick was made against, and never from what the child says.
		if s.launch(t, secrets, t.LimitsOver(builder.Limits).RunTimeout.Std(), false) == runStarted {
			s.laneTaken(ch, t)
		}
	}
	return behind
}

// passOver keeps the reason why the start of ticket t by key was passed
// over, or, where why is nil, a passing trouble no ticket says, lets go of
// the reason it stood for: the ticket was judged without it.
func (s *server) passOver(key string, t *ticket.Ticket, start string, why *reason, heldBack bool) {
	if why == nil {
		s.judgedWithout(key)
		return
	}
	s.passedOver(key, t, start, *why, heldBack)
}

// waitsForTicketsRun reports whether a start of the ticket waits for a run of
// it, or with shadow for one of its shadow's: a child of this daemon's, or any
// run that holds the ticket's lock (waitsForLock), a run by hand that has not
// claimed yet among them, which the records do not show.
func (s *server) waitsForTicketsRun(id string, shadow bool) bool {
	ours, look := s.ticketsRun(id, shadow)
	return ours || s.sayLook(s.ticketLock(id, shadow), look) != run.LookFree
}

// ticketsRun looks for a run of the ticket here, or with shadow one of its
// shadow's: whether this daemon has it going, and else what its lock says.
func (s *server) ticketsRun(id string, shadow bool) (ours bool, look run.LockLook) {
	if s.children.running(keyOf(id, shadow)) {
		return true, look
	}
	return false, run.LookAtLock(s.ticketLock(id, shadow))
}

// ticketLock is the file of the lock that a run of the ticket holds, or with
// shadow a run of its shadow.
func (s *server) ticketLock(id string, shadow bool) string {
	if shadow {
		return s.o.Paths.TicketShadowLock(s.o.Project, id)
	}
	return s.o.Paths.TicketLock(s.o.Project, id)
}

// waitsForOlderRun reports whether a start for the Builder waits for a run that
// an older saasy started (waitsForLock), a shadow's among them: it would remove
// another run's clone, so every other run of the Builder is refused until it
// ends. Asked of a registered Builder alone, since the lock is a file of its
// name.
func (s *server) waitsForOlderRun(builder string) bool {
	return s.waitsForLock(s.o.Paths.BuilderLock(s.o.Project, builder))
}

// waitsForLock reports whether a start waits for the lock at path: while it is
// held, and while it is not known, since the run would be refused by it.
func (s *server) waitsForLock(path string) bool { return s.lookAt(path) != run.LookFree }

func (s *server) lookAt(path string) run.LookState { return s.sayLook(path, run.LookAtLock(path)) }

// sayLook says once of a look at the lock at path, for a start that asks for
// it, where the lock is not known.
func (s *server) sayLook(path string, look run.LockLook) run.LookState {
	if look.State == run.LookNotKnown {
		s.sayUnread(path, "a lock could not be looked at; the start that asks for it waits until it can be, and nothing is held for it", look.Err.Error(), "lock", path)
	} else {
		delete(s.unreadLocks, path)
	}
	return look.State
}

// sayUnread says why the lock at path is not known, once until that changes,
// whichever of its readers says it.
func (s *server) sayUnread(path, msg, why string, attrs ...any) {
	if s.unreadLocks == nil {
		s.unreadLocks = map[string]string{}
	}
	said := s.unreadLocks[path]
	s.sayOnce(&said, msg, why, attrs...)
	s.unreadLocks[path] = said
}

// keepUnread lets go of what was said of each lock that nothing asks for any
// more: no ticket that a start may be of, and no look at the runs' own locks
// (keepLock). Nothing is let go while which run a ticket is owed is not known.
func (s *server) keepUnread(candidates, owed []*ticket.Ticket, shadows []shadowOwed) {
	if len(s.unreadLocks) == 0 || len(s.owedUnread) > 0 {
		return
	}
	asked := map[string]bool{}
	asks := func(id, builder string, shadow bool) {
		asked[s.ticketLock(id, shadow)], asked[s.o.Paths.BuilderLock(s.o.Project, builder)] = true, true
	}
	for _, t := range slices.Concat(candidates, owed) {
		asks(t.ID, t.To, false)
	}
	for _, o := range shadows {
		asks(o.t.ID, o.t.Shadow, true)
	}
	for path := range s.unreadLocks {
		if !asked[path] && s.locks[path].kind != lockUnread {
			delete(s.unreadLocks, path)
		}
	}
}

// startable reports whether a Builder's run can start here, and the secrets
// its pipe is handed (readiness).
func (s *server) startable(name string, b config.Builder) (run.Secrets, bool) {
	secrets, un := s.readiness(name, b)
	return secrets, un.why == ""
}

// readiness is the Builder's readiness: the secrets its run's pipe is handed
// where it can start here, or why not (unready): the machine's config read,
// and the Builder's account in it, among its harness's server's accounts
// (run.AccountRefused); on an api_key account its secret held since serve's
// start, a refusal for one not found saying where the sealed, closed folder
// holds it (run.Secrets.ClosedNote), handed alone, a Claude Builder's in the
// variable of its kind and a Codex Builder's in the pipe's field for its
// broker; on an anthropic subscription account the account's lock tried
// shared and let go first, held alone while a sign-in or a removal of the
// account goes (credentials.SignInGoing), then its folder holding Claude
// Code's own login, looked at and never read (run.LoginRefused), and no login
// handed; or on an openai subscription account, Sign in with ChatGPT
// (planRefusal), its sign-in renewed first where its access token is about to
// expire, its lock asked before it is read, and admitted by its one reader
// with this daemon's folder and key, and no key handed, the run's broker
// reading the sign-in with the folder's key the pipe carries. What stops it
// is said in the log once a Builder until it changes. The run's own refusals
// before its claim are the same, and this keeps the pick from starting a
// child to be refused. Each refusal is typed by its kind, never read from its
// words: a sign-in or a removal going, the account's lock held, and a renewal
// not answered or still going have none, passing troubles no ticket says. On
// the tick's goroutine, which alone writes what was said.
func (s *server) readiness(name string, b config.Builder) (run.Secrets, unready) {
	var un unready
	cfg, err := config.Read(s.o.Paths)
	if err != nil {
		un = unready{waitConfigUnread, "the machine's config could not be read: " + err.Error()}
	} else if r := run.AccountRefused(cfg, name, b); r.Why != "" {
		un = unready{r.Kind, r.Why}
	}
	acct := config.Account{}
	if cfg != nil {
		acct, _ = cfg.Account(b.AccountKey())
	}
	switch {
	case un.why != "":
	case acct.Kind == config.AccountSubscription && b.AccountKey().Server == config.ServerAnthropic:
		switch going, err := credentials.SignInGoing(s.o.Paths, b.Account); {
		case err != nil:
			un = unready{waitLockFault, err.Error()}
		case going:
			un = unready{"", fmt.Sprintf("a sign-in or a removal of its account %s is going on this machine (`saasy login claude %s`), which holds the account's lock; its tickets are picked once that has ended", b.Account, b.Account)}
		default:
			r := run.LoginRefused(s.o.Paths, b.Account)
			un = unready{r.Kind, r.Why}
		}
	case acct.Kind == config.AccountSubscription:
		un = s.planRefusal(name, b)
	case s.o.Secrets.Accounts[acct.Secret] == "":
		kind := waitSecretMissing
		if s.o.Secrets.Sealed(acct.Secret) {
			kind = waitClosed
		}
		un = unready{kind, fmt.Sprintf("account %s names the secret %s, which this daemon did not find at its start%s: set the variable %s, or the file %s_FILE names, or put it in the credentials folder's secrets/%s, and start saasy serve again", b.Account, acct.Secret, s.o.Secrets.ClosedNote(acct.Secret), acct.Secret, acct.Secret, acct.Secret)}
	}
	if s.codexSaid == nil {
		s.codexSaid = map[string]string{}
	}
	if un.why == "" {
		delete(s.codexSaid, name)
		return s.o.Secrets.ForAccount(b.AccountKey().Server, acct.Secret, acct.Kind), un
	}
	if s.codexSaid[name] != un.why {
		s.codexSaid[name] = un.why
		s.log.Warn("a Builder's tickets are not picked", "builder", name, "why", un.why)
	}
	return run.Secrets{}, un
}

// unready is why a Builder cannot start here (readiness), "" where it can:
// its kind, one of the wait kinds a ticket is told of, "" for a passing
// trouble no ticket says, and its words for the log.
type unready struct {
	kind string
	why  string
}

// builderPaused reports whether the Builder's pause flag is on this machine;
// a flag that cannot be read is a pause.
func (s *server) builderPaused(builder string) bool {
	pause, err := run.ReadPause(s.o.Paths, s.o.Project, builder)
	if err != nil {
		s.log.Warn("the pause flag could not be read; the builder is taken for paused", "builder", builder, "error", err.Error())
		return true
	}
	return pause != nil
}

// startOwed starts the gate-again runs owed (owedHere), as the queue starts a
// run and with its waits, before any ticket of the queue. One that must wait
// stays owed, and one passed over because its Builder cannot start here or its
// account is held is said on its ticket (waits.go). One whose Builder the
// charter does not register, asked before anything else but whether a place is
// free, is dropped at once (settleGate).
func (s *server) startOwed(ctx context.Context, ch *charter.Charter, owed []*ticket.Ticket) {
	for _, t := range owed {
		if s.check.found || !s.roomLeft() {
			return
		}
		builder, ok := ch.Builders[t.To]
		if !ok {
			s.log.Warn("the gate-again run owed is not started: its builder is not registered in the charter", "ticket", t.ID, "builder", t.To)
			s.dropGate(ctx, t, s.unregisteredWords(t))
			continue
		}
		if s.waitsForLane(ch, t) || s.waitsForTicketsRun(t.ID, false) || s.backedOff(t.ID) || s.builderPaused(t.To) || s.waitsForOlderRun(t.To) {
			continue
		}
		secrets, why, ok := s.readyToStart(t.To, builder)
		if !ok {
			s.passOver(t.ID, t, startGateAgain, why, false)
			continue
		}
		if s.startWaits() {
			return
		}
		if s.launch(t, secrets, t.LimitsOver(builder.Limits).RunTimeout.Std(), true) == runStarted {
			s.laneTaken(ch, t)
		}
	}
}

// stillItsRuns are the tickets of owed whose gate-again may still be started:
// all but one that was addressed, since it was owed, to another Builder than
// the one whose run it judges, by this machine's copy of the ticket's latest
// run, since the gate-again would be refused. That one is dropped in this
// tick, whatever room its starts then take, and its ticket told why and both
// ways on (notJudgedAgain), so that it promises no gate-again nobody
// starts. A ticket addressed back by now is its Builder's, and stays owed. A
// copy that does not read drops nothing: the gate-again's own checks decide.
func (s *server) stillItsRuns(ctx context.Context, owed []*ticket.Ticket) []*ticket.Ticket {
	var still []*ticket.Ticket
	for _, t := range owed {
		rec, err := run.Kept(s.o.Paths, t.GateAgainOwed)
		if err != nil || rec.Ticket != t.ID || rec.IsShadow() || rec.Builder == t.To {
			still = append(still, t)
			continue
		}
		s.log.Info("the gate-again run owed is not started: its ticket was addressed to another Builder than the one whose run it judges", "ticket", t.ID, "run", rec.RunID, "builder", rec.Builder, "now", t.To)
		s.dropGate(ctx, t, ". "+s.notJudgedAgain(t, rec))
	}
	return still
}

// takeArchitectRecords takes the Architect's records clone into the
// records when there is one: fetched, checked, merged, pushed
// (ticket.Service.TakeJudging), a waiting ticket judged by the charter's
// threshold (thresholds). A clone that is refused holds nothing else up:
// the records are as origin has them, and the refusal is said once, until
// its words change, and ends with the next take that succeeds or once the
// clone is gone. A session's ticket is on main and at origin within one tick
// of its filing, and is picked in this same tick when it can start.
func (s *server) takeArchitectRecords(ctx context.Context) {
	clone := s.o.Paths.ArchitectRecords(s.o.Project)
	if _, err := os.Lstat(filepath.Join(clone, ".git")); err != nil {
		if s.architectSaid != "" {
			s.log.Info("the Architect's records clone is gone; nothing of it is taken")
			s.architectSaid = ""
		}
		return
	}
	res, err := s.svc.TakeJudging(ctx, clone, s.thresholds())
	var refused *ticket.TakeRefusedError
	switch {
	case errors.As(err, &refused):
		s.sayOnce(&s.architectSaid, "the Architect's records are refused; nothing of the clone is merged until its branch or the records move", err.Error())
		s.found(problemArchitect)
		return
	case err != nil:
		s.sayOnce(&s.architectSaid, "the Architect's records could not be taken", err.Error())
		s.found(problemArchitect)
		return
	}
	if s.architectSaid != "" {
		s.log.Info("the Architect's records are taken again", "tip", res.Tip)
		s.architectSaid = ""
	}
	if res.Commits > 0 {
		s.log.Info("the Architect's records taken", "commits", res.Commits, "tip", res.Tip, "conflicts", len(res.Conflicts))
	}
}

// thresholds is one take's reader of a Builder's rounds that start on their
// own in the charter, the default for a Builder it does not name: what the
// take judges a change of a blocked task's Builder by, asked only for such a
// change. The charter is read as the pick reads it (openCharter), once a
// take, at its first ask; the take bounds the wait for it.
func (s *server) thresholds() ticket.ThresholdOf {
	var ch *charter.Charter
	return func(ctx context.Context, builder string) (int, error) {
		if ch == nil {
			read, err := s.openCharter(ctx)
			if err != nil {
				return 0, err
			}
			ch = read
		}
		return ch.Builders[builder].Threshold(), nil
	}
}

// projectPaused reports whether the records, as the tick's pull left them,
// hold the project's pause; a pause.json that cannot be read is a pause. The
// pause is said once with who, where, when, and why, and its lift once.
func (s *server) projectPaused() bool {
	pause, err := s.svc.Store.ReadPause()
	switch {
	case err != nil:
		s.sayOnce(&s.pauseSaid, "the project's pause could not be looked at; the project is taken for paused, and nothing is dispatched", err.Error())
		return true
	case pause == nil:
		if s.pauseSaid != "" {
			s.log.Info("the project's pause is lifted; dispatching again")
			s.pauseSaid = ""
		}
		return false
	}
	if said := pause.String(); said != s.pauseSaid {
		s.pauseSaid = said
		s.log.Warn("the project is paused. Nothing is dispatched until `"+ticket.UnpauseCommand(s.o.Project)+"` lifts it, and the runs going finish", "by", pause.By, "machine", pause.Machine, "at", pause.At.Format(time.RFC3339), "reason", pause.Reason)
	}
	return true
}

// listAtPick is the pick's read of the index (candidates), and pullAtTick
// the tick's pull of the records (dispatch); a test stands in for each.
var (
	listAtPick = (*ticket.Index).List
	pullAtTick = (*ticket.Service).PullWithWarning
)

// candidates are the project's tasks at ready or at changes_requested whose
// dependencies are done and that are not in conflict, the queue: those that hold
// a repo Builder lane first, then the urgent, then by priority, then the oldest;
// and the failed ones this daemon owes a gate-again (owedHere). Held tickets are
// among them: whether a hold still stands is judged at the pick.
func (s *server) candidates() (tasks, owed []*ticket.Ticket, err error) {
	entries, err := listAtPick(s.svc.Index, ticket.Filter{Project: s.o.Project, Type: ticket.TypeTask})
	if err != nil {
		return nil, nil, err
	}
	unread := map[string]string{}
	for _, e := range entries {
		t := e.Ticket
		if e.Conflict {
			continue
		}
		switch t.Status {
		case ticket.StatusFailed:
			if s.owedHere(t, unread) {
				owed = append(owed, t)
			}
		case ticket.StatusReady, ticket.StatusChangesRequested:
			if s.dependenciesDone(t) {
				tasks = append(tasks, t)
			}
		}
	}
	s.owedUnread = unread
	slices.SortFunc(owed, func(a, b *ticket.Ticket) int { return strings.Compare(a.ID, b.ID) })
	sort.SliceStable(tasks, func(i, j int) bool {
		a, b := tasks[i], tasks[j]
		if a.HoldsLane != b.HoldsLane {
			return a.HoldsLane
		}
		if a.Urgent != b.Urgent {
			return a.Urgent
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	return tasks, owed, nil
}

// dependenciesDone reports whether every ticket t depends on is done, as
// the child's own claim will check again.
func (s *server) dependenciesDone(t *ticket.Ticket) bool {
	for _, dep := range t.DependsOn {
		d, err := s.svc.Index.Get(s.o.Project, dep)
		if err != nil || d.Ticket.Status != ticket.StatusDone {
			return false
		}
	}
	return true
}

// launch starts the child for one ticket: `saasy run <ticket> --unattended`
// from the remembered program file, or with gateAgain `saasy run <ticket>
// --gate-again --unattended`, with the daemon's config root and its
// environment (childEnv), and the run's secrets, those startable gave for its
// Builder, and the credentials folder's key, where serve opened it, on an
// inherited pipe, held to bound (backstop), and told the Builder it was
// picked for (run.PickedForFlag), whose account, holds, secret, and bound
// were weighed: a child that reads its ticket addressed to another refuses it
// before its claim. A pipe that cannot be written
// starts no child, and the log says so. What the child says and how it ends
// go to the log (ended). The caller has asked every wait of the start but a
// place (start).
func (s *server) launch(t *ticket.Ticket, given run.Secrets, bound time.Duration, gateAgain bool) startOutcome {
	c := &child{Ticket: t.ID, Builder: t.To, Version: t.Version, HoldsLane: t.HoldsLane, Started: s.now(), Bound: bound, GateAgain: gateAgain}
	if gateAgain {
		c.Judges = t.GateAgainOwed
	}
	return s.start(c, given)
}

// start is launch of c, `saasy run <ticket> --shadow <builder> --unattended`
// for a shadow, with --gate-again too for a shadow's gate-again. It takes one
// of the machine's places first, and with none free touches nothing. The start
// is judged with the place taken: the reason kept of it goes.
// The child has the place from its start, and the daemon's copy is
// closed at once, whether it started or not, since what is said of a start that
// failed may take minutes. A child that cannot be started holds its own key
// alone, so that a shadow's holds no real run, and settles a real gate-again;
// one of a ticket that holds a lane holds nothing, and its next start waits
// (backOff).
func (s *server) start(c *child, given run.Secrets) startOutcome {
	place := s.takePlace(c)
	if place == nil {
		s.full = true
		return noPlace
	}
	c.place = place.File()
	s.judgedWithout(c.key())
	args := append(childForm(c), "--unattended", "--project", s.o.Project, "--root", s.o.Paths.Root)
	if !c.Shadow {
		args = append(args, "--"+run.PickedForFlag, c.Builder)
	}
	args = append(args, "--"+run.PlaceFlag, strconv.Itoa(placeFD), "--json", "--"+run.SecretsFlag, strconv.Itoa(secretsFD))
	env := childEnv(os.Environ())
	secrets, err := given.Pipe(s.o.Credentials.Key)
	if err == nil {
		err = s.children.launch(s.program.Path, c, args, env, secrets, s.o.Paths.Project(s.o.Project), s.log, s.ended)
		clear(secrets)
	}
	place.Close()
	if err != nil {
		wait := s.backOff(c)
		s.log.Error("the run could not be started", "ticket", c.Ticket, "builder", c.Builder, "gate_again", c.GateAgain, "shadow", c.Shadow, "error", err.Error(), "waits", wait.String())
		if wait == 0 {
			s.hold(c.key(), c.Version)
		}
		if c.GateAgain && !c.Shadow {
			s.refuseGate(c, "could not be started", err.Error())
		}
		return runNotStarted
	}
	what := "run started"
	if c.Shadow {
		what = "shadow started"
	}
	s.log.Info(what, "ticket", c.Ticket, "builder", c.Builder, "pid", c.PID, "version", c.Version, "bound", c.Bound.String(), "gate_again", c.GateAgain, "shadow", c.Shadow)
	return runStarted
}

// childForm is the run command's form c is started in: `run <ticket>`, with
// --gate-again for a gate judged again and --shadow <builder> for a shadow,
// both for a shadow's gate-again.
func childForm(c *child) []string {
	args := []string{"run", c.Ticket}
	if c.GateAgain {
		args = append(args, "--gate-again")
	}
	if c.Shadow {
		args = append(args, "--shadow", c.Builder)
	}
	return args
}

// childEnv is a child's environment: the daemon's, less the session
// variable, since a child works in the machine's records whatever the daemon
// was started with, and less every variable of the run's secrets and of the
// publishing and reviewer Apps' keys (run.EnvNames), whatever the daemon's
// own environment still held. Neither App's key goes to a child at all; a
// run's secrets go
// on the child's pipe and never in its environment, which stays readable to
// the user for the child's whole life.
func childEnv(environ []string) []string {
	env := make([]string, 0, len(environ))
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if name != config.EnvSession && !slices.Contains(run.EnvNames, name) {
			env = append(env, kv)
		}
	}
	return env
}

// ended is called when a child has ended, on the child's own goroutine. A
// child that ended before it said its run ID claimed nothing (refused by
// run before its claim): unless it exited run.BusyExit, which holds nothing, or
// its ticket holds a repo Builder lane, whose next start waits instead
// (backOff), its ticket is held until its version changes, the
// charter moves, the studio is synced to another commit (lookAtRules), or the
// daemon restarts, and nothing is written to the
// ticket, since a comment would change its version and start the loop
// again, and a ticket addressed to another Builder since the pick has moved
// its version already, so the next pick takes it for that one; a gate-again
// refused so is settled on its failed ticket (refuseGate), but stays owed for the
// next tick to judge where the ticket changed since it was started. A
// child that printed its result ended itself, whatever the backstop did in
// the same moment. A child the backstop killed after its claim could not
// record its failure, and the daemon records it (failKilled). A child
// adopted (reconcile), at the daemon's start or at a later tick once its
// claim is recorded, says nothing and has no exit status: its end is its run
// lock freeing, or its process gone, and its record says how it ended.
// Every child that said its run ID has its end read from this machine's copy
// of its record (endRecord), or from the failure the daemon wrote for it: a
// usage window nearly used up is said (sayUsage), the end is weighed against
// the vendor hold, and then judged (retry), so that a ticket the retry
// returns to ready waits for the hold its own run started. A child whose
// ticket the records still have where a going run leaves it, its latest run
// this child's, is a dead run whatever it printed, since its records write
// may have failed after it kept its own copy (endGone); the backstop's kill
// has its failure written by failKilled instead.
func (s *server) ended(c *child) {
	c.mu.Lock()
	runID, res, last, killed := c.runID, c.result, c.lastErr, c.killed
	c.mu.Unlock()
	wait := s.backOff(c)
	if c.Shadow {
		s.shadowEnded(c, runID, last, killed && res == nil)
		return
	}
	var rec *ticket.RunRecord
	switch {
	case runID == "" && c.exitCode() == strconv.Itoa(run.BusyExit):
		// Refused for what ends without a change of the ticket (run.BusyExit):
		// nothing is held, a gate-again owed stays owed, and the ticket is picked
		// again once that has ended.
		s.log.Info("run refused before it claimed, for what ends without a change of the ticket; nothing is held, and the ticket is picked again once that has ended", "ticket", c.Ticket, "builder", c.Builder, "gate_again", c.GateAgain, "reason", last, "waits", wait.String())
		return
	case runID == "" && c.GateAgain && s.stopping.Load():
		s.log.Info("the daemon stopped a gate-again before it took the ticket up; the next daemon owes it still", "ticket", c.Ticket, "builder", c.Builder, "exit", c.exitCode())
		return
	case runID == "" && c.GateAgain:
		s.log.Warn("gate-again refused before it took the ticket up", "ticket", c.Ticket, "builder", c.Builder, "exit", c.exitCode(), "reason", last)
		s.refuseGate(c, "was refused before it took the ticket up", cmp.Or(last, "its run ended with "+c.exitCode()+" and said nothing"))
		return
	case runID == "" && wait > 0:
		s.log.Warn("run refused before it claimed; its ticket holds a repo Builder lane, so it is not held, and its next start waits", "ticket", c.Ticket, "builder", c.Builder, "version", c.Version, "exit", c.exitCode(), "reason", last, "waits", wait.String())
		return
	case runID == "":
		s.log.Warn("run refused before it claimed; the ticket is held until its version changes, the charter moves, a sync of the studio changes the commit its rules are read at, or the daemon restarts", "ticket", c.Ticket, "builder", c.Builder, "version", c.Version, "exit", c.exitCode(), "reason", last)
		s.hold(c.Ticket, c.Version)
		return
	case killed && res == nil:
		// The copy in the run's directory keeps the run as it was left, which
		// a later gate-again takes up (run.GateAgain); the failure the daemon
		// wrote is what is judged.
		rec = s.failKilled(c, runID)
	case res != nil:
		attrs := []any{"ticket", c.Ticket, "builder", c.Builder, "run", runID, "status", res.Status, "exit", c.exitCode()}
		if res.PRURL != "" {
			attrs = append(attrs, "pr", res.PRURL)
		}
		if res.Failure != nil {
			attrs = append(attrs, "stage", res.Failure.Stage, "reason", res.Failure.Reason)
		}
		if killed {
			s.log.Info("run ended by itself as the backstop killed it, and recorded its own end", attrs...)
		} else {
			s.log.Info("run ended", attrs...)
		}
	case c.adopted != nil:
		s.log.Info("adopted run ended: its run lock is free; its exit status is not known to this daemon, and this machine's record of it says how it ended", "ticket", c.Ticket, "builder", c.Builder, "run", runID, "exit", c.exitCode())
	default:
		s.log.Warn("run ended without saying how; the records say what became of the ticket", "ticket", c.Ticket, "builder", c.Builder, "run", runID, "exit", c.exitCode(), "last", last)
	}
	if rec == nil {
		rec = s.endRecord(c, runID)
	}
	if rec == nil {
		return
	}
	if !(killed && res == nil) && s.endGone(c, runID, rec) {
		return
	}
	s.judgeEnd(c.Ticket, c.Builder, runID, rec)
}

// judgeEnd is a run's end as the daemon reads it from its record: a usage
// window nearly used up said, the vendor hold weighed, the failure judged.
func (s *server) judgeEnd(id, builder, runID string, rec *ticket.RunRecord) {
	s.sayUsage(rec)
	s.weigh(rec)
	s.retry(id, builder, runID, rec)
}

// hold keeps the ticket from being picked again at this version, or its
// shadow from being started, by its key (child.key).
func (s *server) hold(id string, version int) {
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	s.held[id] = version
}

// isHeld reports whether the ticket is held at this version.
func (s *server) isHeld(id string, version int) bool {
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	v, ok := s.held[id]
	return ok && v == version
}

// releaseHolds lets every held ticket go and says how many there were.
func (s *server) releaseHolds() int {
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	n := len(s.held)
	s.held = map[string]int{}
	return n
}

// Held lists the held tickets with the version each is held at, sorted.
func (s *server) Held() []string {
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	ids := make([]string, 0, len(s.held))
	for id, v := range s.held {
		ids = append(ids, fmt.Sprintf("%s@%d", id, v))
	}
	sort.Strings(ids)
	return ids
}

// sayOnce logs a problem once, with attrs beside why, until why changes; said
// remembers it.
func (s *server) sayOnce(said *string, msg, why string, attrs ...any) {
	if *said == why {
		return
	}
	*said = why
	s.log.Warn(msg, append([]any{"why", why}, attrs...)...)
}
