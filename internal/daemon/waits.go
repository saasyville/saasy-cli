package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/ticket"
	"github.com/saasyville/saasy-cli/internal/vcs"
)

// The waits a ticket is told of. Where the pick does not start a Builder's
// first ticket in the queue, an owed gate-again, or an owed shadow because the
// Builder cannot
// start on this machine, its account is held, or the charter does not
// register it or refuses a shadow's mark or its Builder's entry (the wait
// kinds below), its ticket gets one comment as the machine, carrying no run,
// that says what stops it and how it is mended or when it lifts (comment). So
// does the ticket of a run or a shadow refused before its claim, or that could
// not be started, whose next start waits (refused.go): it says why in the run's
// own words, and that it is tried again by itself.
// Every other wait is said on no ticket: a sign-in or a removal going, a
// server's hold, a renewal not answered or still going, the ordinary waits
// (a pause, a fail-to-pass check going on the machine, no repo Builder lane
// free, a run of the ticket going here already, a start refused for what ends by
// itself or for a lock or a place out of reach, a run of an older saasy going for the
// Builder, either's lock not known, no place on the machine free, a dependency
// not done, a batch full or not begun, a second shadow of the tick on one
// account, a shadow's share of the usage), the real
// ticket's own entry where its shadow is asked, and a problem of the whole
// project, which serve status says (statusView).
//
// A reason is its Builder, its account, and its kind, on this machine, never
// its words or its times: the daemon keeps, by ticket and what it starts
// (keyOf), the reason the pick last judged, since when, and whether it was
// said (standing). A ticket's reason is said once while it stands; it is said
// again only once the ticket was started, left the queue, the gate-agains
// owed, and the shadows owed, had an earlier ticket of its Builder judged in its
// place, or was judged without it, all as the pick ended and not as it began
// (keepAsked). A pass for a pause, a full lane, a run of the ticket or of an
// older saasy, a lock not known, the wait after a refused start,
// another shadow of the tick on the account, or no place free judges
// nothing and keeps it, and no
// move of the ticket's version says it again. A refusal's reason stands beside
// that one and by a rule of its own: until a start got past the refusal, another
// refusal told took its place, a change ended the wait (endChanged, endWaits), or
// the start is asked for no more (keepBackoffs). The memory is the daemon's
// alone, so a daemon started again says each standing reason once more, and
// nothing is ever read back from a comment.
//
// The comments are the tick's own, written after every start of it (sayWaits):
// one a tick at most, on a reason judged in the tick and not said, one whose
// write failed after the others; on the
// ticket as the pick judged it, pushed to origin, its commit undone where it
// did not land, where its bound came before its push, or where whether it
// landed cannot be found out, which last counts as said
// (ticket.Service.SayAtOrigin); a write that fails leaving the reason unsaid
// for a later tick; a shadow's not while its real run is another machine's
// and goes (heldBack). A stop begins no write and waits for the one in hand
// within a retry's bound. A gate-again dropped or refused is none of these: it
// is settled on its ticket at once, in the write that ends the debt
// (settleGate).

// The kinds of a reason. The Builder cannot start on this machine: the
// machine's config not read; the charter names no account; the account not
// in the config, or of a kind its harness does not run on; its secret not
// found at the daemon's start; the credentials folder sealed and closed; a
// subscription account's folder holding no login; Sign in with ChatGPT not
// recorded, signed out, or not admitted, or not read; its renewal failed on
// this machine; and a fault reading its sign-in's lock or state. Its account
// held: its key refused, its folder found holding what Claude Code does not
// write there or keeping a run's history in it, refused for its billing or
// its standing, Codex's quota spent, its login refused, or refused for an
// organization that may not use Claude Code, a usage window, a plan's limit
// on its tries, and one whose tries have ended. The charter: a Builder it
// does not register, a shadow's mark the shadow rule refuses, and a shadow's
// Builder whose entry takes no work. A refused start's kind is its refusal's code,
// or waitRefusedStart.
const (
	waitConfigUnread   = "config_unread"
	waitNoAccount      = run.RefusedNoAccount
	waitAccountMissing = run.RefusedAccountMissing
	waitAccountKind    = run.RefusedAccountKind
	waitSecretMissing  = "secret_missing"
	waitClosed         = run.RefusedClosed
	waitLoginFolder    = run.RefusedLoginFolder
	waitSignIn         = run.RefusedSignIn
	waitSignInUnread   = run.RefusedSignInUnread
	waitRenewalFailed  = "renewal_failed"
	waitLockFault      = "sign_in_lock_fault"

	waitKeyRefused     = "key_refused"
	waitFolderError    = "login_folder_error"
	waitAccountRefused = "account_refused"
	waitQuotaSpent     = "quota_spent"
	waitRefusedLogin   = HoldRefusedLogin
	waitOrgNotAllowed  = "organization_not_allowed"
	waitUsageWindow    = HoldWindow
	waitPlanLimit      = HoldPlanLimit
	waitPlanTriesEnded = "plan_limit_tries_ended"

	waitUnregistered = "unregistered"
	waitShadowMark   = "shadow_mark"
	waitShadowEntry  = "shadow_entry"
)

// What a passed-over ticket's start would have been: a run of its own, at its
// turn in the queue, the gate-again it is owed, or its shadow.
const (
	startTurn      = "turn"
	startGateAgain = "gate_again"
	startShadow    = "shadow"
)

// builderMax bounds a Builder's name read from a ticket, as a comment and
// serve status say it.
const builderMax = 64

// reason is why the pick passes a ticket's start over: the Builder, made
// printable, its account where it has one, the kind, for a held account
// the hold it is said by, whose times its words name, and for a refused start the
// run's own words, "" where the kind alone is known.
type reason struct {
	builder string
	account config.AccountKey
	kind    string
	hold    *Hold
	refused string
}

// same reports whether r and o are one reason: one Builder, account, and
// kind, whatever their words or times.
func (r reason) same(o reason) bool {
	return r.builder == o.builder && r.account == o.account && r.kind == o.kind
}

// holdWait is the kind of reason a hold on an account is said by: a refused
// account's by its cause, a refused login's by its cause where it has one, a
// plan's limit whose tries have ended by a kind of its own, read from its
// next try gone, and any other by its own kind.
func holdWait(h *Hold) string {
	switch {
	case h.Kind == HoldRefused:
		return cmp.Or(h.Cause, waitKeyRefused)
	case h.Kind == HoldRefusedLogin:
		return cmp.Or(h.Cause, waitRefusedLogin)
	case h.Kind == HoldPlanLimit && h.Until.IsZero():
		return waitPlanTriesEnded
	}
	return h.Kind
}

// words are the reason's kind in plain words with its mend, the command a
// person runs for what start would have started, or, for a hold that lifts
// itself, how it lifts, for a comment on ticket id and for serve status:
// never a path, a secret's name, or a vendor's message, which the log and
// serve status's holds say. A refused start's are the run's own (refusedWords).
func (r reason) words(id, start string) string {
	if isRefusal(r.kind) {
		return r.refusedWords()
	}
	update := func(flags string) string { return "`saasy ticket update " + id + " " + flags + "`" }
	unmark := "mark another Builder to shadow it, " + update("--shadow <builder>") + ", or clear its mark, " + update("--no-shadow")
	login := "`saasy login claude " + r.account.Name + "`"
	if r.account.Server == config.ServerOpenAI {
		login = "`saasy login chatgpt " + r.account.Name + "`"
	}
	at := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	restart := "then start `saasy serve` again, which reads it only at its start"
	switch r.kind {
	case waitConfigUnread:
		return "this machine's saasy config could not be read, so no Builder starts here: mend the config, which the daemon reads again at each pick"
	case waitNoAccount:
		return "the charter names no account for it: name one in its table in the charter"
	case waitAccountMissing:
		return "its account is not in this machine's config: add [accounts." + r.account.String() + "] there, of a kind its harness runs on, which the daemon reads again at each pick"
	case waitAccountKind:
		return "its account is of a kind its harness does not run on: make [accounts." + r.account.String() + "] in this machine's config of kind api_key or subscription"
	case waitSecretMissing:
		return "its account's secret was not found when the daemon started: give it where the daemon reads secrets, " + restart
	case waitClosed:
		return "the credentials folder is sealed, and the daemon started with it closed: start `saasy serve` at a terminal, which asks for the folder's passphrase and opens it"
	case waitLoginFolder:
		return "its account's folder holds no Claude Code login: " + login + " signs it in"
	case waitSignIn:
		return "its account's Sign in with ChatGPT does not let it run in the background (none recorded, signed out, plan usage not granted, or no consent to background use): " + login + " signs it in and asks for what is missing"
	case waitSignInUnread:
		return "its account's Sign in with ChatGPT could not be read on this machine: the daemon's log there names the file and why; mend it, or move the account's sign-in files out of the credentials folder, since " + login + " refuses to sign in over a sign-in it cannot read, then " + login + " signs it in again"
	case waitRenewalFailed:
		return "its account's Sign in with ChatGPT could not be renewed on this machine, and its access token is about to expire: the daemon tries the renewal again on a growing wait, and " + login + " signs it in afresh"
	case waitLockFault:
		return "its account's sign-in, its lock or its state, could not be read on this machine: the daemon's log there says why, for a person to mend"
	case waitKeyRefused:
		return "the server refused its account's key or login: mend it, " + restart
	case waitFolderError:
		return "saasy found its account's folder holding what Claude Code does not write there, or could not move a run's history out of it: the daemon's log there says which; take out what is not Claude Code's, or what keeps the history from leaving, then start `saasy serve` again; a sign-in does not mend it"
	case waitAccountRefused:
		return "the server refused its account for its billing or its standing: mend the account with the vendor, then start `saasy serve` again"
	case waitQuotaSpent:
		return "OpenAI says its account's quota is spent: add to it with OpenAI, then start `saasy serve` again"
	case waitRefusedLogin:
		return "the server refused its account's sign-in: " + login + " signs it in again, and the hold lifts with no restart once that sign-in is recorded"
	case waitOrgNotAllowed:
		return "the server refused its account's sign-in, since its organization may not use Claude Code: " + login + " signs it in again as a member of an organization that may, and the hold lifts with no restart once that sign-in is recorded"
	case waitUsageWindow:
		until := "its end"
		if r.hold != nil {
			until = at(r.hold.Until)
		}
		return "the server rejected a usage window of its account: the hold lifts at the window's reset and a minute, " + until + " at the earliest, and a later refusal makes it longer"
	case waitPlanLimit:
		since := "its start"
		if r.hold != nil {
			since = at(r.hold.Since)
		}
		return "OpenAI says its account's ChatGPT plan has reached its usage limit: a test request is tried hourly for a day from " + since + ", then every six hours to seven days, and one the model answers lifts the hold; a sign-in, " + login + ", lifts it too"
	case waitPlanTriesEnded:
		ended := "their end"
		if r.hold != nil {
			ended = at(r.hold.TriesEnd)
		}
		return "its account's ChatGPT plan reached its usage limit, and its test requests ended at " + ended + " with none answered: a sign-in, " + login + ", or a restart of `saasy serve` lifts the hold"
	case waitUnregistered:
		if start == startShadow {
			return "the charter does not register it: register it, or " + unmark
		}
		return "the charter does not register it: register it, or address the ticket to a registered Builder, " + update("--to <builder>")
	case waitShadowMark:
		return "the shadow rule refuses the ticket's mark: it is not another Builder on the repository of the ticket's Builder; " + unmark
	case waitShadowEntry:
		return "its entry in the charter's roster takes no work: turn the entry on, `saasy roster add` with its entry, or " + unmark
	}
	return "a reason of kind " + r.kind
}

// standing is the reason the pick last judged a ticket's start passed over
// for, by the key of what it would start (keyOf), or its last refusal's, by
// refusedKey: the reason, its ticket, the
// version the pick read it at, what it would start, since when the reason
// stands, whether it was said, whether the pick judged it this tick, whether
// its comment waits for another machine's run (heldBack), and, where its
// write failed, the count of the daemon's failed writes at its last failure
// (sayWaits), 0 where none failed.
type standing struct {
	reason
	ticket   string
	version  int
	start    string
	since    time.Time
	said     bool
	judged   bool
	heldBack bool
	failed   int
}

// beginJudging marks every standing reason not judged yet in this tick.
func (s *server) beginJudging() {
	for _, w := range s.standing {
		w.judged = false
	}
	s.judgedOrder = s.judgedOrder[:0]
}

// passedOver keeps that the pick passed over the start of ticket t, by key,
// for r: the same reason as before keeps when it began and whether it was
// said; another starts again, unsaid. heldBack is set for a shadow whose real
// run is another machine's and goes.
func (s *server) passedOver(key string, t *ticket.Ticket, start string, r reason, heldBack bool) {
	if s.standing == nil {
		s.standing = map[string]*standing{}
	}
	w := s.standing[key]
	if w == nil || !w.reason.same(r) {
		w = &standing{since: s.now()}
		s.standing[key] = w
	}
	w.reason, w.ticket, w.version, w.start, w.judged, w.heldBack = r, t.ID, t.Version, start, true, heldBack
	s.judgedOrder = append(s.judgedOrder, key)
}

// judgedWithout lets go of the reason of key: the pick judged its ticket's
// start with none, or started it.
func (s *server) judgedWithout(key string) { delete(s.standing, key) }

// keepPresent lets go of every reason whose start is not asked for (keepAsked),
// but for the refusals', which go with the wait that they are the reason of
// (takeRefusals).
func (s *server) keepPresent(asked func(key string) bool) {
	for key, w := range s.standing {
		if !asked(key) && !isRefusal(w.kind) {
			delete(s.standing, key)
		}
	}
}

// readyToStart asks, for the start of Builder name of b, after the ordinary
// waits its caller asked: the account's holds; the Builder's readiness here
// (readiness); the holds again, so that a hold readiness's own renewal has
// just started is said as the hold; and the server's passing trouble with the
// holds right before the launch. It returns the secrets where the Builder may
// start; else the reason a held account or an unready Builder is said by, or
// nil for a passing trouble, which no ticket says. A held account's token is
// so never renewed by the pick: readiness is not asked of it.
func (s *server) readyToStart(name string, b config.Builder) (run.Secrets, *reason, bool) {
	key := b.AccountKey()
	if r := s.heldAccount(name, key); r != nil {
		return run.Secrets{}, r, false
	}
	secrets, un := s.readiness(name, b)
	if r := s.heldAccount(name, key); r != nil {
		return run.Secrets{}, r, false
	}
	switch {
	case un.why != "" && un.kind == "":
		return run.Secrets{}, nil, false
	case un.why != "":
		return run.Secrets{}, &reason{builder: printableBuilder(name), account: key, kind: un.kind}, false
	}
	if why, held := s.heldAtLaunch(name, b); held {
		return run.Secrets{}, why, false
	}
	return secrets, nil, true
}

// heldAtLaunch reports whether a hold stands on the server or the account of
// Builder name of b, the last ask before its child starts, with the reason a
// held account is said by, nil for the server's passing trouble. A child's
// end can still start a hold between this check and the launch (weigh, on
// the child's goroutine). That lets one start through per tick at most: every
// check after the hold began sees it. The check and the launch are not taken
// under the hold's lock, which would make each child's end wait on a process
// being started; the start let through is one more run the server answers or
// fails, and its failure makes the hold longer.
func (s *server) heldAtLaunch(name string, b config.Builder) (*reason, bool) {
	if !s.heldFor(config.ServerOf(b.Harness), b.Account) {
		return nil, false
	}
	return s.heldAccount(name, b.AccountKey()), true
}

// heldAccount is the reason of Builder name whose account key is held, said
// by its hold, or nil where none holds it.
func (s *server) heldAccount(name string, key config.AccountKey) *reason {
	h := s.holds.accountHold(key.Server, key.Name, s.now(), s.log, s.mends())
	s.sayHolds()
	if h == nil {
		return nil
	}
	return &reason{builder: printableBuilder(name), account: key, kind: holdWait(h), hold: h}
}

// printableBuilder is a Builder's name as a comment says it, every character
// that does not print as itself a space (run.Printable), cut to builderMax:
// a ticket's Builder is a field anyone filing it writes.
func printableBuilder(name string) string { return vcs.Printable(run.Printable(name), builderMax) }

// heldBack reports whether the comment of ticket t's shadow waits: its real
// run, the newest run of the ticket that is no shadow's, is another
// machine's, the ticket standing claimed, in progress, or verifying, since
// that run's own moves, made on its machine's copy, would meet the comment
// as a conflict. Read from the run files the tick judged the shadows owed by.
func (s *server) heldBack(t *ticket.Ticket) bool {
	switch t.Status {
	case ticket.StatusClaimed, ticket.StatusInProgress, ticket.StatusVerifying:
	default:
		return false
	}
	var real *ticket.RunRecord
	for _, r := range s.shadowRuns[t.ID] {
		if !r.IsShadow() && (real == nil || r.StartedAt.After(real.StartedAt)) {
			real = r
		}
	}
	return real == nil || real.Machine != s.svc.Machine
}

// sayOnTicket is the write of a machine's comment at origin
// (ticket.Service.SayAtOrigin); a test stands in for it.
var sayOnTicket = (*ticket.Service).SayAtOrigin

// sayWaits is the tick's comment, after every start of it:
// one reason the tick judged that is not said and
// whose comment no other machine's run holds back, one a tick at most: the
// first in the tick's order whose write never failed, else the one whose
// write failed longest ago, so that a reason whose write keeps failing holds
// back no other. One that fails stays unsaid, for a later tick to judge
// afresh. Once ctx is done, the daemon stopping, no write begins: the one in
// hand finishes within its bound (say).
func (s *server) sayWaits(ctx context.Context) {
	var next *standing
	for _, key := range s.judgedOrder {
		w := s.standing[key]
		if w == nil || !w.judged || w.said || w.heldBack {
			continue
		}
		if next == nil || next.failed > 0 && w.failed < next.failed {
			next = w
		}
	}
	if next == nil || ctx.Err() != nil {
		return
	}
	next.said = s.say(ctx, next.ticket, next.version, s.comment(next), "ticket", next.ticket, "builder", next.builder, "kind", next.kind, "start", next.start)
	if !next.said {
		s.sayFails++
		next.failed = s.sayFails
	}
}

// say writes why ticket id waits as the machine's comment on it
// (sayAtOrigin), and reports whether it counts as said; each said in the log
// by what became of it.
func (s *server) say(ctx context.Context, id string, version int, text string, attrs ...any) bool {
	said, err := s.sayAtOrigin(ctx, id, version, text)
	var kept *ticket.CommentKeptError
	switch {
	case err == nil:
		s.log.Info("the ticket says why it waits", attrs...)
	case errors.As(err, &kept):
		s.log.Error("the ticket's comment could not undo itself: it stays in the records here, for the next write's push where it was committed, and is counted as said", append(attrs, "error", err.Error())...)
	case said:
		s.log.Warn("the ticket may say why it waits: whether its comment landed at origin could not be found out, so it is counted as said and undone here", append(attrs, "error", err.Error())...)
	default:
		s.log.Warn("the ticket does not say why it waits; the next tick judges it afresh", append(attrs, "error", err.Error())...)
	}
	return said
}

// sayAtOrigin writes text, redacted, as the machine's comment on ticket id at
// version, bounded as a retry is and whatever becomes of ctx, so that a stop
// waits for it within that bound, its wait for the records lock and its
// write under it, which ticket.Service.SayAtOrigin keeps inside a records
// writer's wait for the lock; and reports whether it counts as said: at
// origin, or, with the error, where whether it landed could not be found out,
// or where it could not undo itself, which stays in the records here. One that
// may not have landed is not taken to have moved the ticket (commented): the
// version it would have made may be another's change.
func (s *server) sayAtOrigin(ctx context.Context, id string, version int, text string) (said bool, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), retryTimeout)
	defer cancel()
	_, err = sayOnTicket(s.svc.As(config.ActorSaasy, ""), ctx, id, version, s.o.Secrets.Redact(text))
	var unknown *ticket.CommentUnknownError
	var kept *ticket.CommentKeptError
	if err == nil || errors.As(err, &kept) {
		s.commented(id, version)
		return true, err
	}
	return errors.As(err, &unknown), err
}

// comment is the words of w's comment: the machine, what it does not start,
// the Builder and its account, the reason's words with its mend or how it
// lifts, for a gate-again that it stays owed and how to run it by hand, and
// where to look for the rest.
func (s *server) comment(w *standing) string {
	machine := s.svc.Machine
	on := ""
	if w.account != (config.AccountKey{}) {
		on = ", on account " + w.account.String()
	}
	what := "passes this ticket over at its turn"
	switch {
	case w.start == startGateAgain:
		what = "does not start the gate-again this ticket is owed"
	case w.start == startShadow && isRefusal(w.kind):
		what = sayNoShadow
	case w.start == startShadow:
		what = "does not start this ticket's shadow"
	case isRefusal(w.kind):
		what = sayNoRun
	}
	text := fmt.Sprintf("%s %s: Builder %s%s: %s.", machine, what, w.builder, on, w.words(w.ticket, w.start))
	if w.start == startGateAgain {
		text += fmt.Sprintf(" The gate-again stays owed and starts once that is mended, or `saasy run %s --gate-again` on %s runs it by hand.", w.ticket, machine)
	}
	return text + fmt.Sprintf(" `saasy serve status` on %s and the daemon's log there say more.", machine)
}

// PassedOver is a Builder the daemon passes over, as it last judged it: the
// Builder, its account where it has one, the reason's kind and its words,
// since when it stands, and the tickets it was judged on. One stands for
// each Builder, account, and kind, and one for each ticket where the kind's
// words are the ticket's own (namesTicket).
type PassedOver struct {
	Builder string    `json:"builder"`
	Account string    `json:"account,omitempty"`
	Kind    string    `json:"kind"`
	Reason  string    `json:"reason"`
	Since   time.Time `json:"since"`
	Tickets []string  `json:"tickets"`
}

// Problem is a problem of the whole project while it stands, which no
// ticket carries: its kind, what it is and what it keeps from going, why
// where the daemon knows, since the first check that found it, and when the
// last one did, a check the tick did not ask leaving it as it was.
type Problem struct {
	Kind  string    `json:"kind"`
	Said  string    `json:"said"`
	Why   string    `json:"why,omitempty"`
	Since time.Time `json:"since"`
	Found time.Time `json:"found"`
}

// The problems of the whole project: the daemon's program file not the one it
// started from, the records that cannot be brought up to date or read, a
// charter that holds dispatch, the Architect's records not taken, and a
// merge check that still holds starts.
const (
	problemStale     = "stale_program"
	problemRecords   = "records_unread"
	problemCharter   = "charter_holds_dispatch"
	problemArchitect = "architect_records"
	problemMerge     = "merge_check"
)

// problemWords are what a problem of kind is and what it keeps from going.
func problemWords(kind string) string {
	switch kind {
	case problemStale:
		return "saasy's own program file is not the one this daemon started from; no child is started until the file is back or the daemon is started again"
	case problemRecords:
		return "the records could not be brought up to date or read; nothing is dispatched until they can"
	case problemCharter:
		return "the charter holds every dispatch until it is mended"
	case problemArchitect:
		return "the Architect's records are not taken: the tickets and changes of its sessions wait in its clone, and nothing else waits on them"
	case problemMerge:
		return "a merge check is unresolved. This daemon requests no approvals, merges nothing and starts no work"
	}
	return "a problem of kind " + kind
}

// statusView is what the daemon writes beside its holds for serve status and
// after-hours status.
type statusView struct {
	passed     []PassedOver
	problems   []Problem
	afterHours *AfterHoursWritten
}

// sayView keeps the Builders the pick passes over, the problems that stand,
// and what the daemon knows of its after-hours work as the view written beside
// the holds, and writes it where it changed. On the tick's goroutine.
func (s *server) sayView() {
	s.takeRefusals()
	s.holds.setView(statusView{passed: s.passedOverNow(), problems: s.problemsNow(), afterHours: s.afterHoursNow()})
	s.sayHolds()
}

// namesTicket reports whether the words of a reason of kind are those of the one
// ticket it is said on: they name it in the command that mends it, or are its
// refused run's.
func namesTicket(kind string) bool {
	return kind == waitUnregistered || kind == waitShadowMark || kind == waitShadowEntry || isRefusal(kind)
}

// passedOverNow are the standing reasons by Builder, account, and kind, and
// by ticket where the kind's words are its own, each with the tickets it stands
// on and its earliest start, in the order of the Builders, the accounts, the
// kinds, and the tickets.
func (s *server) passedOverNow() []PassedOver {
	by := map[[4]string]*PassedOver{}
	for _, key := range slices.Sorted(maps.Keys(s.standing)) {
		w := s.standing[key]
		account := ""
		if w.account != (config.AccountKey{}) {
			account = w.account.String()
		}
		k := [4]string{w.builder, account, w.kind}
		if namesTicket(w.kind) {
			k[3] = w.ticket
		}
		p := by[k]
		if p == nil {
			p = &PassedOver{Builder: w.builder, Account: account, Kind: w.kind, Reason: w.words(w.ticket, w.start), Since: w.since}
			by[k] = p
		}
		if w.since.Before(p.Since) {
			p.Since = w.since
		}
		if !slices.Contains(p.Tickets, w.ticket) {
			p.Tickets = append(p.Tickets, w.ticket)
		}
	}
	var out []PassedOver
	for _, k := range slices.SortedFunc(maps.Keys(by), func(a, b [4]string) int { return slices.Compare(a[:], b[:]) }) {
		out = append(out, *by[k])
	}
	return out
}

// found notes that a check of the tick found the problem of kind: standing
// since its first finding, until a check finds it gone, and last found now.
func (s *server) found(kind string) {
	if s.problemSince == nil {
		s.problemSince, s.problemFound = map[string]time.Time{}, map[string]time.Time{}
	}
	now := s.now()
	if _, ok := s.problemSince[kind]; !ok {
		s.problemSince[kind] = now
	}
	s.problemFound[kind] = now
}

// problemsNow are the problems of the whole project that stand, each since
// the first check that found it and when the last did (found); what is kept
// of one that no longer stands is let go.
func (s *server) problemsNow() []Problem {
	stand := []Problem{}
	if s.staleSaid {
		stand = append(stand, Problem{Kind: problemStale})
	}
	if s.recordsSaid != "" {
		stand = append(stand, Problem{Kind: problemRecords, Why: s.recordsSaid})
	}
	if s.charterSaid != "" {
		stand = append(stand, Problem{Kind: problemCharter, Why: s.charterSaid})
	}
	if s.architectSaid != "" {
		stand = append(stand, Problem{Kind: problemArchitect, Why: s.architectSaid})
	}
	if holds := s.polls.mergeHolds; len(holds) != 0 {
		var reasons []string
		for _, id := range slices.Sorted(maps.Keys(holds)) {
			reasons = append(reasons, holds[id].reason)
		}
		stand = append(stand, Problem{Kind: problemMerge, Why: s.writable(strings.Join(reasons, ". "))})
	}
	kinds := map[string]bool{}
	for i := range stand {
		p := &stand[i]
		p.Said = problemWords(p.Kind)
		kinds[p.Kind] = true
		if _, ok := s.problemSince[p.Kind]; !ok {
			s.found(p.Kind)
		}
		p.Since, p.Found = s.problemSince[p.Kind], s.problemFound[p.Kind]
	}
	for k := range s.problemSince {
		if !kinds[k] {
			delete(s.problemSince, k)
			delete(s.problemFound, k)
		}
	}
	return stand
}
