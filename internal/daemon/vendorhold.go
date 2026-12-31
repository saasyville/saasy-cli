package daemon

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// The holds: a server that is down, overloaded, or cutting its answers short,
// and an account the server refuses, are waited out, not failed against. A
// run's end the daemon judges, a child's or a dead run's it failed, is weighed
// by its record's server and account: the server's passing trouble holds that
// server, with the growing interval; an account's own kinds hold that account,
// a usage window rejected until its reset, a refused account until the daemon
// is started again, an api_key account's on either server since it reads the
// account's secret only at its start, but for a subscription account's
// refused login, held until a sign-in after the refusal is recorded beside the
// account's folder. The pick asks the holds of the
// ticket's Builder's server and account, so that one server's trouble never
// holds another's Builders, nor one account's another's. A Claude run is
// judged from its own record, drawn from its stream; a Codex run from its
// broker's record, never from Codex's own lines; a run whose broker was gone
// is saasy's own failure, held by no server. The holds are the daemon's memory
// only, so a restart tries at once; it writes those in force for the two
// commands that say them (HoldsWritten), with the Builders its pick passes
// over, the problems of the whole project (waits.go), and what it knows of its
// after-hours work (afterhourswritten.go) beside them, empty at its start and
// at a clean stop, and never reads them back. The pick asks an account's
// holds before and after a Builder's readiness, so that a held account is
// said by its hold, its token never renewed by the pick meanwhile. The
// pull, the take from the Architect's clone, the lease, the project's pause,
// the recording of a child's end, and the dead runs' failures are not held.

const (
	// holdFirst is a server's hold after one failure of its passing trouble;
	// each such failure in a row doubles it, up to holdMost.
	holdFirst = 2 * time.Minute
	holdMost  = 30 * time.Minute
	// holdPastReset is how long an account's hold on a rejected usage window
	// lasts after the window's reset.
	holdPastReset = time.Minute
	// usageWarn is the share of a usage window from which a run's end says
	// the window is nearly used up.
	usageWarn = 0.9
)

// The kinds of a hold: a server's passing trouble; an account's usage window
// rejected, the account refused, a subscription account's login refused, or
// an openai subscription account's ChatGPT plan at its usage limit.
const (
	HoldTrouble      = "passing_trouble"
	HoldWindow       = "usage_window"
	HoldRefused      = "refused"
	HoldRefusedLogin = "refused_login"
	HoldPlanLimit    = "plan_limit"
)

// Hold is one hold in force, as `saasy serve status` prints it: the server,
// the account for an account's own kinds, the kind, why, and until when,
// zero for a refused account, which holds until the daemon is started again,
// and for a subscription account's refused login, which holds until a
// sign-in after RefusedAt, the refusal's time, is recorded. A plan's limit
// holds from Since until the model answers a test request (planTries), a sign-in
// after Since is recorded, or the daemon is started again: Until is its next
// try, zero once TriesEnd has passed, and Message OpenAI's own words. Cause
// is a refused account's own kind (waitKeyRefused, waitFolderError,
// waitAccountRefused, waitQuotaSpent), or a refused login's where it has one
// (waitOrgNotAllowed), which its ticket's comment is said by (holdWait);
// Kind alone is compared by the holds themselves.
type Hold struct {
	Server    string    `json:"server"`
	Account   string    `json:"account,omitempty"`
	Kind      string    `json:"kind"`
	Cause     string    `json:"cause,omitempty"`
	Reason    string    `json:"reason"`
	Until     time.Time `json:"until,omitzero"`
	RefusedAt time.Time `json:"refused_at,omitzero"`
	Since     time.Time `json:"since,omitzero"`
	TriesEnd  time.Time `json:"tries_end,omitzero"`
	Message   string    `json:"message,omitempty"`
}

// noAccount keys the account kinds of a record that names no account, one
// written before the record named it, which hold every account of its
// server.
func noAccount(server string) string { return "@" + server }

// holds are the daemon's holds on dispatch. A run's end writes them (weigh):
// a child's from its own goroutine, and a dead run's the daemon failed from
// the goroutine that failed it; the pick asks them (held).
type holds struct {
	mu sync.Mutex
	// servers are the servers' holds, by name, and accounts the accounts', by
	// their server and their name (noAccount's name for a record that names
	// none), so that two accounts of one name on two servers never share a
	// hold; failures count each server's failures in a row, which a hold that
	// runs out keeps and only an answer sets back.
	servers   map[string]*Hold
	accounts  map[config.AccountKey]*Hold
	failures  map[string]int
	changed   bool
	ownedSaid map[string]bool
	// view is what the tick last judged beside the holds, the Builders it
	// passes over, the project's problems, and what it knows of the
	// after-hours work (setView), written with them.
	view statusView
	// written is held while the holds in force are written, which a
	// child's end and the tick both do (sayHolds).
	written sync.Mutex
}

// backoff is a server's hold after n failures of its passing trouble in a
// row: holdFirst, twice as long for each after the first, holdMost at most.
func backoff(n int) time.Duration { return growing(n, holdFirst, holdMost) }

// growing is first, doubled for each of n after the first, most at most.
func growing(n int, first, most time.Duration) time.Duration {
	d := first
	for i := 1; i < n && d < most; i++ {
		d *= 2
	}
	return min(d, most)
}

// vendorWord is what one run's end says for the holds.
type vendorWord struct {
	// trouble says why the session failed through its server's passing
	// trouble (the table's row "again, after the vendor hold"); refused is
	// the name of what holds the account as refused: the server's for a login,
	// a key, or an account it refused, or saasy's own for a subscription
	// account's folder it found holding what Claude Code does not write there
	// (runner.LoginFolderError); resets is the reset of a usage window it
	// rejected, zero when none; answered is a session that reached a result of
	// its own; own says a failure saasy's own, its broker gone, which holds
	// nothing; secret is the name of the secret a refused api_key account's
	// login is, for its hold's error, and folder a refused subscription
	// account's folder, for its own; signIn marks an openai subscription
	// account, whose refused key is its sign-in refused; limited is a plan's
	// limit reached, and limit OpenAI's message of it; stale is a run its
	// broker ended on a stale access token, which holds nothing and has the
	// daemon renew the account's sign-in at once.
	trouble  string
	refused  string
	resets   time.Time
	answered bool
	own      string
	secret   string
	folder   string
	signIn   bool
	limited  bool
	limit    string
	stale    bool
}

// vendorWordOf reads a Claude run's record for the holds: a pure function of
// the record, as judge is, from the same fields. A run with no session (a
// failed launch, a gate-again) says nothing of the server's trouble or its
// answer, nor does a session the run's stop interrupted (its failure's cause
// at session, or its session_end, interrupt), which judge tries again with
// no hold: whatever the session's last line was, the stop ended it. A session
// the server ended (session_end server) has its trouble and its account error
// read from its own end, as a failure at session with no cause and the same
// outcome is, whatever stage its failure names after it (its verifying write
// lost at collect, its push) and whatever cause came after it (the run's time
// limit or a stop during its salvage), and is never an answer; the ticket's
// own judgement reads the record as it is. A 429 on a window the server
// rejected is the account's alone. A subscription account's folder the
// launcher found holding what Claude Code does not write there (the record's
// login_folder, or its api_error runner.LoginFolderError where the vendor
// said none) is read first, and is the account's whatever else ended the run
// and whatever the record's status: a declaration, a cap, a time limit, or a
// stop that blocked the ticket, a shadow's end, or a launch its proofs ended;
// the vendor's own error beside it is then read for nothing else.
func vendorWordOf(rec *ticket.RunRecord) vendorWord {
	var w vendorWord
	if rec.LoginFolder || rec.APIError == runner.LoginFolderError {
		w.refused = runner.LoginFolderError
	}
	failed := rec.Status == ticket.StatusFailed && rec.Failure != nil
	vendorEnd := failed && rec.SessionEnd == ticket.SessionServer
	if vendorEnd {
		at, failure := *rec, *rec.Failure
		failure.Stage, failure.Cause = run.StageSession, ""
		at.Failure = &failure
		rec = &at
	}
	interrupted := failed && (rec.SessionEnd == ticket.SessionInterrupt || (rec.Failure.Stage == run.StageSession && rec.Failure.Cause == ticket.CauseInterrupt))
	if failed && rec.Failure.Stage == run.StageSession && w.refused == "" {
		if slices.Contains(accountErrors, rec.APIError) {
			w.refused = rec.APIError
		} else if j := judge(rec); j.vendor {
			w.trouble = j.why
		}
	}
	if l := rec.UsageAfter.Named(); failed && l != nil && rec.UsageAfter.Status == "rejected" && l.ResetsAt > 0 {
		w.resets = time.Unix(l.ResetsAt, 0).UTC()
	}
	w.answered = rec.Outcome != "" && !vendorEnd && !interrupted && w.trouble == "" && w.refused == "" && w.resets.IsZero()
	return w
}

// refusedKinds are the broker's ends that are the account's, each a refused
// account: its key refused, and its quota spent.
var refusedKinds = []string{broker.KindKeyRefused, broker.KindQuotaSpent}

// brokerWordOf reads a Codex run's end for the holds from its broker's record,
// never from Codex's own lines: lines is the record as read, found false where
// the run directory holds none. The account's own kinds, the broker's ends
// for a refused key, a spent quota, and the plan's limit with OpenAI's
// message, and its end on a stale access token, are read whatever the run's
// end, and OpenAI's kind on the same line is theirs, not the server's
// trouble. Any
// other failure upstream, told by the broker's one classification
// (broker.Upstream: server_is_overloaded, stream_cut_short, an error answer by
// its code or status, a rate limit among them, and OpenAI not reached), is the
// server's passing trouble only where the server ended the session
// (session_end server), as vendorWordOf reads a Claude session's: a session
// that reached a result is an answer, whatever failures Codex retried past on
// the way. The broker's caps and its refusals of the run's own requests hold
// nothing. Whether the session reached a result is the run's record's, as for
// a Claude run. A session the server ended with nothing upstream in the
// record, or a run with no record, had its broker gone: saasy's own failure.
func brokerWordOf(rec *ticket.RunRecord, lines []broker.Line, found bool) vendorWord {
	w := vendorWord{answered: vendorWordOf(rec).answered}
	sessionRan := rec.SessionEnd != "" || rec.Outcome != ""
	ended := rec.Status == ticket.StatusFailed && rec.SessionEnd == ticket.SessionServer
	upstream := false
	for _, l := range lines {
		// OpenAI's own kind beside an account's end is that end's, and no
		// passing trouble; so is the plan's limit's, and a stale token's.
		switch {
		case l.End == broker.KindPlanLimit:
			w.limited, w.limit = true, cmp.Or(l.Message, w.limit)
			continue
		case l.End == broker.KindTokenStale:
			w.stale = true
			continue
		case slices.Contains(refusedKinds, l.End):
			w.refused = l.End
			continue
		}
		for _, kind := range []string{l.Kind, l.End} {
			switch {
			case slices.Contains(refusedKinds, kind):
				w.refused = kind
			case broker.Upstream(kind):
				upstream = true
				switch {
				case !ended:
				case kind == broker.KindUnreachable:
					w.trouble = "OpenAI could not be reached"
				default:
					w.trouble = "OpenAI's answer failed (" + kind + ")"
				}
			}
		}
	}
	accounts := w.refused != "" || w.limited || w.stale
	if accounts {
		w.answered = false
	}
	switch {
	case !sessionRan:
	case !found:
		w.own = "the run's directory holds no broker's record: its broker never started"
	case ended && !upstream && !accounts:
		w.own = "the session ended on the server's side and its broker's record holds no failure upstream: its broker was gone"
	}
	return w
}

// maxBrokerRecord bounds what the holds read of a broker's record.
const maxBrokerRecord = 16 << 20

// brokerLines reads the broker's record of the run runID from this machine's
// run directory: its lines, and whether it is there. A line that does not
// read is passed over; a record past its bound is read to it.
func brokerLines(p config.Paths, runID string) ([]broker.Line, bool) {
	raw, err := safefs.Read(filepath.Join(p.Run(runID), broker.RecordFile), maxBrokerRecord)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	var lines []broker.Line
	for _, text := range bytes.Split(raw, []byte("\n")) {
		var l broker.Line
		if len(bytes.TrimSpace(text)) > 0 && json.Unmarshal(text, &l) == nil {
			lines = append(lines, l)
		}
	}
	return lines, true
}

// serverOf is the server and the account a run's record names, a record
// written before them its harness's server and no account (noAccount).
func serverOf(rec *ticket.RunRecord) (server, account string) {
	key := run.RecordAccount(rec)
	if key.Name == "" {
		return key.Server, noAccount(key.Server)
	}
	return key.Server, key.Name
}

// said is a hold's attributes for the log.
func (h *Hold) said() []any {
	attrs := []any{"server", h.Server}
	if h.Account != "" && !strings.HasPrefix(h.Account, "@") {
		attrs = append(attrs, "account", h.Account)
	}
	attrs = append(attrs, "kind", h.Kind, "reason", h.Reason)
	if !h.Until.IsZero() {
		attrs = append(attrs, "until", h.Until.Format(time.RFC3339))
	}
	if !h.RefusedAt.IsZero() {
		attrs = append(attrs, "refused_at", h.RefusedAt.Format(time.RFC3339))
	}
	if !h.Since.IsZero() {
		attrs = append(attrs, "since", h.Since.Format(time.RFC3339), "tries_end", h.TriesEnd.Format(time.RFC3339), "openai_message", h.Message)
	}
	return attrs
}

// mends are what lapse asks to lift the holds a person's act lifts: when an
// anthropic subscription account's last sign-in was recorded, zero for none
// (signedIn), and when an openai one's was, Sign in with ChatGPT's (chatgpt),
// each by the account's name on its server. Nil lifts none.
type mends struct {
	signedIn func(account string) (time.Time, error)
	chatgpt  func(account string) (time.Time, error)
}

// signedInOf is the sign-in time mends asks of an account on server, nil
// where none is asked there.
func (m mends) signedInOf(server string) func(string) (time.Time, error) {
	if server == config.ServerOpenAI {
		return m.chatgpt
	}
	return m.signedIn
}

// accountKey is the key of the hold on account, a name or noAccount's, on
// server.
func accountKey(server, account string) config.AccountKey {
	return config.AccountKey{Server: server, Name: account}
}

// held reports whether a Builder's ticket on server and account is held at
// now, as the pick asks it; a hold whose end has passed is lifted here, and
// said, and a refused login's once a sign-in after its refusal is recorded.
func (h *holds) held(server, account string, now time.Time, log *slog.Logger, m mends) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lapse(now, log, m)
	return h.servers[server] != nil || h.accounts[accountKey(server, account)] != nil || h.accounts[accountKey(server, noAccount(server))] != nil
}

// accountHold is a copy of the hold on account at now, or on every account
// of server where a record that named none started one, the holds lapsed
// first; nil where neither stands. A server's own hold is not asked.
func (h *holds) accountHold(server, account string, now time.Time, log *slog.Logger, m mends) *Hold {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lapse(now, log, m)
	hold := h.accounts[accountKey(server, account)]
	if hold == nil {
		hold = h.accounts[accountKey(server, noAccount(server))]
	}
	if hold == nil {
		return nil
	}
	held := *hold
	return &held
}

// lapse lifts each hold whose end has passed, each refused login's whose
// account has a sign-in recorded after the refusal, and each plan's limit's
// whose account has one recorded after its start, said once; a refused
// account's stands until the daemon is started again, and a plan's limit's
// until then or the model answers its test request (planTries). The sign-in is asked
// where it is kept: Claude Code's beside the account's folder, and Sign in
// with ChatGPT's in the credentials folder. The caller holds the lock. The
// counts stay: only an answer sets them back.
func (h *holds) lapse(now time.Time, log *slog.Logger, m mends) {
	for name, hold := range h.servers {
		if !hold.Until.After(now) {
			log.Info("the hold on a server has run out", append(hold.said(), "failures", h.failures[name])...)
			delete(h.servers, name)
			h.changed = true
		}
	}
	for key, hold := range h.accounts {
		switch {
		case hold.Kind == HoldRefusedLogin || hold.Kind == HoldPlanLimit:
			signedIn, since, after := m.signedInOf(key.Server), hold.RefusedAt, "the refusal"
			if hold.Kind == HoldPlanLimit {
				since, after = hold.Since, "the plan's limit was reached"
			}
			if signedIn == nil || strings.HasPrefix(key.Name, "@") {
				continue
			}
			if at, err := signedIn(key.Name); err != nil || !at.After(since) {
				continue
			}
			log.Info("the hold on an account is lifted: a sign-in after "+after+" is recorded", hold.said()...)
		case hold.Until.IsZero():
			continue
		case !hold.Until.After(now):
			log.Info("the hold on an account has run out", hold.said()...)
		default:
			continue
		}
		delete(h.accounts, key)
		h.changed = true
	}
}

// made makes the holds' maps where they are not; the caller holds the lock.
func (h *holds) made() {
	if h.servers == nil {
		h.servers, h.accounts, h.failures, h.ownedSaid = map[string]*Hold{}, map[config.AccountKey]*Hold{}, map[string]int{}, map[string]bool{}
	}
}

// put is start under the lock, for a hold no run's end makes: a sign-in's
// renewal answered invalid_grant.
func (h *holds) put(hold *Hold, attrs []any, log *slog.Logger) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.made()
	h.start(hold, attrs, log)
}

// start puts hold in force, a server's by its server and an account's by its
// server and its account, and says so, where it holds longer than the one
// there (longer); a hold is only ever made longer, never shorter. A refused
// account's and a refused login's are said as an error, which a person must
// mend.
func (h *holds) start(hold *Hold, attrs []any, log *slog.Logger) {
	key := accountKey(hold.Server, hold.Account)
	was, on := h.accounts[key], "an account"
	if hold.Account == "" {
		was, on = h.servers[hold.Server], "a server"
	}
	if was != nil && !longer(hold, was) {
		return
	}
	if hold.Account == "" {
		h.servers[hold.Server] = hold
	} else {
		h.accounts[key] = hold
	}
	h.changed = true
	msg := "the hold on " + on + " starts: nothing of it is picked and no gate-again started until it ends"
	if was != nil {
		msg = "the hold on " + on + " is made longer"
	}
	level := slog.LevelWarn
	switch {
	case untilRestart(hold):
		level, msg = slog.LevelError, msg+", and it stands until saasy serve is started again"
	case hold.Kind == HoldRefusedLogin:
		level, msg = slog.LevelError, msg+", and it stands until a sign-in after the refusal is recorded"
	case hold.Kind == HoldPlanLimit:
		msg += ", and a test request is tried on its schedule until the model answers one, a sign-in after it began is recorded, or saasy serve is started again"
	}
	log.Log(context.Background(), level, msg, append(hold.said(), attrs...)...)
}

// longer reports whether hold holds longer than was: one that no time and no
// sign-in lifts (Until zero, a refused account's) longer than any; then a refused login's, which a sign-in after its refusal
// lifts, longer than one with an end, and than one of an earlier refusal;
// then a plan's limit's, which its tries or a sign-in lift, longer than one
// with an end, and never replaced by another, which would start its schedule
// again; then of two with an end the later.
func longer(hold, was *Hold) bool {
	stands := func(h *Hold) bool { return h.Until.IsZero() && h.Kind != HoldRefusedLogin && h.Kind != HoldPlanLimit }
	switch {
	case stands(was):
		return false
	case stands(hold):
		return true
	case hold.Kind == HoldRefusedLogin && was.Kind == HoldRefusedLogin:
		return hold.RefusedAt.After(was.RefusedAt)
	case was.Kind == HoldRefusedLogin:
		return false
	case hold.Kind == HoldRefusedLogin:
		return true
	case was.Kind == HoldPlanLimit:
		return false
	case hold.Kind == HoldPlanLimit:
		return true
	}
	return hold.Until.After(was.Until)
}

// The vendor's names, among the account's errors (run.AccountErrors), that a
// subscription account's sign-in mends: refusedLogin for a login it refused,
// and orgNotAllowed for a login whose organization may not use Claude Code,
// mended by a sign-in as a member of one that may.
const (
	refusedLogin  = "authentication_failed"
	orgNotAllowed = "oauth_org_not_allowed"
)

// refusedCause is the cause of a refused account's hold whose login is no
// folder's, by the vendor's name for the refusal: the account refused for its
// billing or its standing, Codex's quota spent, or else its key refused.
func refusedCause(refused string) string {
	switch refused {
	case billingError, accountOnHold:
		return waitAccountRefused
	case broker.KindQuotaSpent:
		return waitQuotaSpent
	}
	return waitKeyRefused
}

// The vendor's names, among the account's errors, for an account refused
// for its billing and for its standing.
const (
	billingError  = "billing_error"
	accountOnHold = "account_on_hold"
)

// untilRestart reports whether a hold stands until the daemon is started
// again: a refused account's, which no time lifts.
func untilRestart(h *Hold) bool { return h.Kind == HoldRefused && h.Until.IsZero() }

// weigh takes the end of a run, by its record and what it says (w), into
// the holds at now, and says what changed. A run whose broker was gone is
// saasy's own failure, said once and held by no server. An account's own
// kinds hold its account: a refused api_key account, on either server, until
// the daemon is started again, since the next run would be handed the same
// secret, read only at the start, into the same refusal, said as an error
// naming the account and its secret; a subscription account's said with its
// folder: a refused login, and a login of an organization that may not use
// Claude Code, as a refused login, mended by a sign-in into the folder (`saasy
// login claude`), as a member of an organization that may for the second,
// and released with no restart once one after the refusal is recorded
// (lapse), the refusal's time the run's end; an account refused for its
// billing or its standing by the vendor, and the folder found holding what
// Claude Code does not write there, mended by a person taking that out, each
// until the daemon is started again, the folder said by those words where
// the config and the record name no kind it is known by; a usage window it
// rejected until its reset and a minute. The server's passing trouble raises
// its count and holds it for backoff of the count. A session that reached a
// result sets its server's count back and lifts its hold, but no account's:
// not a rejected window's, since a result proves nothing about the window (a
// run already going when it was rejected can end with one), nor a refused
// account's, nor a refused login's.
func (h *holds) weigh(rec *ticket.RunRecord, w vendorWord, now time.Time, log *slog.Logger, m mends) {
	server, account := serverOf(rec)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.made()
	h.lapse(now, log, m)
	attrs := []any{"ticket", rec.Ticket, "run", rec.RunID}
	if w.own != "" {
		if !h.ownedSaid[rec.RunID] {
			h.ownedSaid[rec.RunID] = true
			log.Warn("a run failed by saasy's own fault: no server is held for it", append([]any{"server", server, "why", w.own}, attrs...)...)
		}
		return
	}
	acct := func(kind, reason string, until time.Time) *Hold {
		return &Hold{Server: server, Account: account, Kind: kind, Reason: reason, Until: until}
	}
	// A refused login and a plan's limit date from the run's end, in whole
	// seconds, as a sign-in's time is recorded.
	at := now
	if rec.EndedAt != nil && rec.EndedAt.Before(now) {
		at = *rec.EndedAt
	}
	at = at.UTC().Truncate(time.Second)
	if w.limited && !strings.HasPrefix(account, "@") {
		h.start(planLimitHold(server, account, w.limit, at), attrs, log)
	}
	switch {
	case w.refused == broker.KindKeyRefused && w.signIn && !strings.HasPrefix(account, "@"):
		h.start(signInRefused(server, account, "OpenAI refused the account's sign-in at the run's broker with a 403, its access token without the permission", at), attrs, log)
	case w.refused == runner.LoginFolderError:
		folder, said := "the account's folder", attrs
		if w.folder != "" {
			folder, said = folder+" "+w.folder, append(attrs, "folder", w.folder)
		}
		hold := acct(HoldRefused, fmt.Sprintf("saasy found %s holding what Claude Code does not write there, or could not move a run's history out of it (%s), as the run's end says: look at the folder and take out what is not Claude Code's, then start saasy serve again; a sign-in does not mend it", folder, w.refused), time.Time{})
		hold.Cause = waitFolderError
		h.start(hold, said, log)
	case (w.refused == refusedLogin || w.refused == orgNotAllowed) && w.folder != "":
		why, mend := "", "sign the folder in again with Claude Code's own sign-in inside the sandbox runtime"
		if w.refused == orgNotAllowed {
			why, mend = ", since its organization may not use Claude Code", "sign the folder in again as a member of an organization that may, with Claude Code's own sign-in inside the sandbox runtime"
		}
		hold := acct(HoldRefusedLogin, fmt.Sprintf("the server refused the account's login (%s), Claude Code's own in the account's folder %s%s, so no run mends it: %s, `saasy login claude %s`; the hold stands until a sign-in after %s is recorded, and is then released with no restart of saasy serve", w.refused, w.folder, why, mend, strings.TrimPrefix(account, "@"), at.Format(time.RFC3339)), time.Time{})
		hold.RefusedAt = at
		if w.refused == orgNotAllowed {
			hold.Cause = waitOrgNotAllowed
		}
		h.start(hold, append(attrs, "folder", w.folder), log)
	case w.refused != "" && w.folder != "":
		hold := acct(HoldRefused, fmt.Sprintf("the server refused the account (%s), whose login is in the account's folder %s; a sign-in does not mend that: mend the account with the vendor, then start saasy serve again", w.refused, w.folder), time.Time{})
		hold.Cause = waitAccountRefused
		h.start(hold, append(attrs, "folder", w.folder), log)
	case w.refused != "":
		secret := "the secret [accounts." + server + "." + strings.TrimPrefix(account, "@") + "] names"
		if w.secret != "" {
			secret = "its secret " + w.secret
		}
		hold := acct(HoldRefused, fmt.Sprintf("the server refused the account's login or the account (%s); the daemon reads %s only at its start, so no run mends it: mend the secret or the account, then start saasy serve again", w.refused, secret), time.Time{})
		hold.Cause = refusedCause(w.refused)
		h.start(hold, append(attrs, "secret", w.secret), log)
	}
	if end := w.resets.Add(holdPastReset); !w.resets.IsZero() && end.After(now) {
		h.start(acct(HoldWindow, "the server rejected a usage window of the account until its reset"+windowOf(rec), end), attrs, log)
	} else if w.trouble != "" {
		h.failures[server]++
		h.start(&Hold{Server: server, Kind: HoldTrouble, Reason: fmt.Sprintf("%s (%d in a row)", w.trouble, h.failures[server]), Until: now.Add(backoff(h.failures[server]))}, append(attrs, "failures", h.failures[server]), log)
	}
	if !w.answered {
		return
	}
	h.failures[server] = 0
	if was := h.servers[server]; was != nil {
		log.Info("the hold on a server is lifted: a session reached a result", append(was.said(), attrs...)...)
		delete(h.servers, server)
		h.changed = true
	}
}

// inForce lists the holds in force, servers first, each in order of its
// name, then the accounts', by server and then by account, and reports
// whether they, or the view beside them (setView), changed since the last
// call.
func (h *holds) inForce() ([]Hold, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	changed := h.changed
	h.changed = false
	return h.list(), changed
}

// copied is the list of inForce for a reader beside the writer of the holds: it
// leaves whether they changed for the writer's own call.
func (h *holds) copied() []Hold {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.list()
}

// list is the holds in their order (inForce); the caller holds the lock.
func (h *holds) list() []Hold {
	var out []Hold
	for _, name := range slices.Sorted(maps.Keys(h.servers)) {
		out = append(out, *h.servers[name])
	}
	keys := slices.SortedFunc(maps.Keys(h.accounts), func(a, b config.AccountKey) int {
		return cmp.Or(cmp.Compare(a.Server, b.Server), cmp.Compare(a.Name, b.Name))
	})
	for _, k := range keys {
		out = append(out, *h.accounts[k])
	}
	return out
}

// setView keeps v as the view written beside the holds, a change of it
// written as a change of the holds is.
func (h *holds) setView(v statusView) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !reflect.DeepEqual(h.view, v) {
		h.view, h.changed = v, true
	}
}

// viewNow is the view kept beside the holds.
func (h *holds) viewNow() statusView {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.view
}

// windowOf names the usage window a Claude run's record says was rejected,
// for a hold's reason; nothing for a Codex run's, whose record names no
// usage window.
func windowOf(rec *ticket.RunRecord) string {
	if l := rec.UsageAfter.Named(); l != nil && rec.UsageAfter.Status == "rejected" {
		return " (" + windowName(l) + ")"
	}
	return ""
}

// heldFor is the holds as the pick asks them for a Builder on server and
// account (mends).
func (s *server) heldFor(server, account string) bool {
	held := s.holds.held(server, account, s.now(), s.log, s.mends())
	s.sayHolds()
	return held
}

// mends are the server's lifts by a person's act: a refused login's, and a
// plan's limit's, ask the sign-in time recorded beside the account's folder,
// or in the credentials folder's chatgpt/ for an openai account.
func (s *server) mends() mends {
	return mends{
		signedIn: func(account string) (time.Time, error) { return credentials.SignedIn(s.o.Paths, account) },
		chatgpt: func(account string) (time.Time, error) {
			rec, _, err := s.o.Credentials.ChatGPTRecord(context.Background(), account)
			return rec.SignedIn, err
		},
	}
}

// weigh is a run's end weighed against the holds: a Codex run's from its
// broker's record, any other's from its own, a refused api_key account's
// with the name of its secret in this machine's config, a subscription
// account's with its folder, or on openai as its sign-in refused, the
// account's kind the config's on the record's server, or the record's where
// the config cannot be read or lacks the account there. A Codex run its
// broker ended on a stale access token holds nothing, and starts a renewal
// of its account's sign-in at once (renewAtOnce).
func (s *server) weigh(rec *ticket.RunRecord) {
	w := vendorWordOf(rec)
	server, account := serverOf(rec)
	if server == config.ServerOpenAI {
		lines, found := brokerLines(s.o.Paths, rec.RunID)
		w = brokerWordOf(rec, lines, found)
	}
	if w.refused != "" {
		subscription := rec.Account != nil && rec.Account.Kind == config.AccountSubscription
		if cfg, err := config.Read(s.o.Paths); err == nil {
			acct, ok := cfg.Account(accountKey(server, account))
			w.secret = acct.Secret
			if ok {
				subscription = acct.Kind == config.AccountSubscription
			}
		}
		if subscription && server == config.ServerAnthropic && !strings.HasPrefix(account, "@") {
			w.folder = s.o.Paths.Login(account)
		}
		w.signIn = subscription && server == config.ServerOpenAI
	}
	s.holds.weigh(rec, w, s.now(), s.log, s.mends())
	s.sayHolds()
	if w.stale && server == config.ServerOpenAI && !strings.HasPrefix(account, "@") {
		s.renewAtOnce(account, "ticket", rec.Ticket, "run", rec.RunID)
	}
}

// sayHolds writes the holds in force and the view beside them, where one
// changed (config.Paths.Holds): a write that fails is said, and costs
// nothing else.
func (s *server) sayHolds() {
	s.holds.written.Lock()
	defer s.holds.written.Unlock()
	list, changed := s.holds.inForce()
	if changed {
		s.writeHolds(list, s.holds.viewNow())
	}
}

// sayNoHolds writes, at a clean stop, that no hold stands, no Builder is
// passed over, no problem of the project stands, and nothing of its after-hours
// work: they are the daemon's memory only, and a daemon started again holds
// nothing.
func (s *server) sayNoHolds() {
	s.holds.written.Lock()
	defer s.holds.written.Unlock()
	s.writeHolds(nil, statusView{})
}

// writeHolds writes list and view (HoldsWritten), with the time and the
// daemon's process; the caller holds written.
func (s *server) writeHolds(list []Hold, view statusView) {
	if s.o.Paths.Root == "" || s.o.Project == "" {
		return
	}
	if err := writeHolds(s.o.Paths.Holds(s.o.Project), HoldsWritten{At: s.now().UTC(), PID: os.Getpid(), Holds: list, PassedOver: view.passed, Problems: view.problems, AfterHours: view.afterHours}); err != nil {
		s.log.Warn("the holds in force could not be written for saasy serve status and saasy after-hours status", "error", err.Error())
	}
}

// HoldsWritten is what a daemon last wrote of its holds for `saasy serve
// status` and `saasy after-hours status`: when, by which process, the holds
// then in force, the Builders its pick passed over then (PassedOver), the
// problems of the whole project that stood (Problem), and what it knew of its
// after-hours work, nil for nothing (AfterHoursWritten). A file written before
// the last three reads as none of them.
type HoldsWritten struct {
	At         time.Time          `json:"written_at"`
	PID        int                `json:"pid"`
	Holds      []Hold             `json:"holds"`
	PassedOver []PassedOver       `json:"passed_over"`
	Problems   []Problem          `json:"problems"`
	AfterHours *AfterHoursWritten `json:"after_hours,omitempty"`
}

// InForce is the holds written whose end has not passed at now: a plan's
// limit's Until is its next try, and it stands past it.
func (w HoldsWritten) InForce(now time.Time) []Hold {
	held := []Hold{}
	for _, h := range w.Holds {
		if h.Until.IsZero() || h.Until.After(now) || h.Kind == HoldPlanLimit {
			held = append(held, h)
		}
	}
	return held
}

// writeHolds writes w to path whole, by a temporary file and a rename.
func writeHolds(path string, w HoldsWritten) error {
	w.nonNil()
	raw, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadHolds is what the project's daemon on this machine last wrote of its
// holds: nothing where it wrote nothing.
func ReadHolds(p config.Paths, project string) (HoldsWritten, error) {
	raw, err := safefs.Read(p.Holds(project), 1<<20)
	if errors.Is(err, fs.ErrNotExist) {
		var none HoldsWritten
		none.nonNil()
		return none, nil
	}
	if err != nil {
		return HoldsWritten{}, err
	}
	var w HoldsWritten
	if err := json.Unmarshal(raw, &w); err != nil {
		return HoldsWritten{}, fmt.Errorf("%s: %w", p.Holds(project), err)
	}
	w.nonNil()
	return w, nil
}

// nonNil makes each list of w an empty one where it is nil, as JSON's
// readers find them.
func (w *HoldsWritten) nonNil() {
	if w.Holds == nil {
		w.Holds = []Hold{}
	}
	if w.PassedOver == nil {
		w.PassedOver = []PassedOver{}
	}
	if w.Problems == nil {
		w.Problems = []Problem{}
	}
}

// sayUsage warns of each usage window at usageWarn or more in a run's
// record's usage after, naming the window and its reset. It is called once
// per run, at its end.
func (s *server) sayUsage(rec *ticket.RunRecord) {
	u := rec.UsageAfter
	if u == nil {
		return
	}
	for i := range u.Windows {
		l := &u.Windows[i]
		if l.Used < usageWarn {
			continue
		}
		resets := "not reported"
		if l.ResetsAt > 0 {
			resets = time.Unix(l.ResetsAt, 0).UTC().Format(time.RFC3339)
		}
		s.log.Warn("a usage window of the account is 90% used or more", "window", windowName(l), "utilization", l.Used, "status", u.Status, "resets", resets, "ticket", rec.Ticket, "run", rec.RunID)
	}
}

// windowName is the vendor's name for a usage window, or says it gave none.
func windowName(l *ticket.UsageWindow) string {
	if l == nil || l.Name == "" {
		return "(not named)"
	}
	return l.Name
}
