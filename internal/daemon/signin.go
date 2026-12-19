package daemon

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/saasyville/saasy-cli/internal/chatgpt"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/credentials"
	"github.com/saasyville/saasy-cli/internal/run"
	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
)

// The openai subscription accounts, Sign in with ChatGPT: the daemon renews
// each sign-in (renewSignIns), and at once after a run on it ended on a
// stale access token (renewAtOnce), one renewal at a time per account under
// its lock in the credentials folder, on a goroutine of its own so that no
// tick waits on one past renewBound; the pick admits a Builder on one only
// where the sign-in's one reader does and its access token is not about to
// expire (planRefusal); and a plan's limit reached holds the account, a test
// request tried on a bounded schedule (planTries).

// renewBound bounds one renewal: OpenAI's answer with its tries, and the
// store's writes.
var renewBound = time.Minute

// renewals are the daemon's renewals of the sign-ins, by account: the one
// going, closed when it ends; the failures in a row, and the time before
// which none is tried again after them, the trouble hold's growing wait;
// what was said of each, once until it changes; and how the last ended, by
// its kind (renewed), "" for one that renewed.
type renewals struct {
	mu    sync.Mutex
	going map[string]chan struct{}
	fails map[string]int
	next  map[string]time.Time
	said  map[string]string
	ended map[string]string
}

// The ends of a renewal that did not renew, beside waitClosed, a sign-in
// sealed in a closed folder, and waitRenewalFailed, one that failed on this
// machine: OpenAI refused the grant, which holds the account as a refused
// login; and OpenAI did not answer (chatgpt.ErrNotAnswered), a passing
// trouble.
const (
	renewalRefused    = "refused"
	renewalUnanswered = "unanswered"
)

// signInClient is OpenAI's sign-in client a renewal goes through (the
// server's signIns, which a test stands in for).
func (s *server) signInClient() chatgpt.Client {
	if s.signIns != nil {
		return *s.signIns
	}
	return chatgpt.NewClient()
}

// renewDue reports whether the sign-in rec is due a renewal at now: RenewEvery
// after its last sign-in or renewal, or, where inUse (a run on the account in
// progress, or the pick about to start one), its access token expiring within
// RenewBefore. earliest_refresh_at is recorded and not waited for.
func renewDue(rec credentials.ChatGPTSignIn, now time.Time, inUse bool) bool {
	if !rec.LastRenewal().Add(credentials.RenewEvery).After(now) {
		return true
	}
	return inUse && expiring(rec, now)
}

// expiring reports whether the sign-in's access token expires within
// RenewBefore of now.
func expiring(rec credentials.ChatGPTSignIn, now time.Time) bool {
	return !rec.AccessExpires.IsZero() && rec.AccessExpires.Sub(now) <= credentials.RenewBefore
}

// planAccounts are the config's openai accounts of kind subscription, by
// name.
func planAccounts(cfg *config.Config) []string {
	var names []string
	openai := cfg.Accounts[config.ServerOpenAI]
	for _, name := range slices.Sorted(maps.Keys(openai)) {
		if openai[name].Kind == config.AccountSubscription {
			names = append(names, name)
		}
	}
	return names
}

// inUse reports whether a run on the openai account goes here: a child of a
// Codex Builder on it, by the charter the last pick read; with no charter
// read yet, any child, an adopted one among them.
func (s *server) inUse(account string) bool {
	for _, c := range s.children.all() {
		if s.lastCharter == nil {
			return true
		}
		if b, ok := s.lastCharter.Builders[c.Builder]; ok && b.Harness == config.VendorCodex && b.Account == account {
			return true
		}
	}
	return false
}

// renewSignIns is the tick's renewal of each openai subscription account's
// sign-in that is due (renewDue) and not paused (renewalPaused), each started
// on a goroutine of its own (renew), the tick never waiting on it.
func (s *server) renewSignIns() {
	cfg, err := config.Read(s.o.Paths)
	if err != nil {
		return
	}
	now := s.now()
	for _, account := range planAccounts(cfg) {
		if s.renewalPaused(account, now) {
			continue
		}
		rec, found, err := s.o.Credentials.ChatGPTRecord(context.Background(), account)
		if err != nil || !found || rec.SignedIn.IsZero() || rec.SignedOut.After(rec.SignedIn) {
			continue
		}
		if use := s.inUse(account); renewDue(rec, now, use) {
			s.renew(account, use, false)
		}
	}
}

// renewAtOnce starts a renewal of the account's sign-in whether it is due or
// not and past a failure's wait, a run on the account having ended on a stale
// access token (attrs name it); a refused login's hold stands, OpenAI having
// said the sign-in is dead. The renewal's invalid_grant is a refused login
// (renewed); its success lets the pick start the ticket again.
func (s *server) renewAtOnce(account string, attrs ...any) {
	key := config.AccountKey{Server: config.ServerOpenAI, Name: account}
	if s.holds.refusedLogin(key, s.now(), s.log, s.mends()) {
		return
	}
	s.log.Info("a run on an openai subscription account ended on a stale access token, and holds nothing; its sign-in is renewed at once", append([]any{"account", key.String()}, attrs...)...)
	s.renew(account, true, true)
}

// renewalPaused reports whether the account's sign-in is not renewed at now:
// a refused login holds it, OpenAI having said it is no longer valid, until a
// sign-in after the refusal; or a failure's wait has not passed. A renewal
// going is not paused: the pick waits for it.
func (s *server) renewalPaused(account string, now time.Time) bool {
	if s.holds.refusedLogin(config.AccountKey{Server: config.ServerOpenAI, Name: account}, now, s.log, s.mends()) {
		return true
	}
	s.renewals.mu.Lock()
	defer s.renewals.mu.Unlock()
	return now.Before(s.renewals.next[account])
}

// renew starts the account's renewal where none goes, and returns the
// channel closed once the one going ends. Under the account's lock it renews
// only where the sign-in is due still (renewDue, inUse as given), another
// daemon of the machine perhaps having renewed it since, or where forced,
// whether due or not; its end is said (renewed).
func (s *server) renew(account string, inUse, forced bool) <-chan struct{} {
	r := &s.renewals
	r.mu.Lock()
	defer r.mu.Unlock()
	if done, ok := r.going[account]; ok {
		return done
	}
	if r.going == nil {
		r.going, r.fails, r.next, r.said, r.ended = map[string]chan struct{}{}, map[string]int{}, map[string]time.Time{}, map[string]string{}, map[string]string{}
	}
	done := make(chan struct{})
	r.going[account] = done
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		ctx, cancel := context.WithTimeout(context.Background(), renewBound)
		defer cancel()
		now := s.now()
		rec, renewed, err := s.o.Credentials.RenewChatGPT(ctx, account, s.signInClient().Refresh, func(rec credentials.ChatGPTSignIn) bool { return forced || renewDue(rec, now, inUse) }, now)
		s.renewed(account, rec, renewed, err, now)
		r.mu.Lock()
		delete(r.going, account)
		r.mu.Unlock()
		close(done)
	}()
	return done
}

// renewed takes a renewal's end: a renewal said; a sign-in or a removal
// holding the account's lock passed over until the next tick; tokens sealed
// in the closed folder said once, the pick passing the account's Builders
// over; OpenAI's invalid_grant a refused login's hold on the account's
// Builders until a sign-in after it; any other failure said, and tried again
// after the trouble hold's growing wait. How it ended is kept by its kind,
// never its words (renewals.ended): a renewal OpenAI did not answer, a
// timeout, a network failure, a 429, or a 5xx (chatgpt.ErrNotAnswered), is a
// passing trouble, and any other failure one on this machine.
func (s *server) renewed(account string, rec credentials.ChatGPTSignIn, renewed bool, err error, now time.Time) {
	key := config.AccountKey{Server: config.ServerOpenAI, Name: account}
	r := &s.renewals
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended == nil {
		r.ended = map[string]string{}
	}
	say := func(why string) bool {
		if r.said[account] == why {
			return false
		}
		r.said[account] = why
		return true
	}
	switch {
	case err == nil && renewed:
		r.fails[account], r.next[account] = 0, time.Time{}
		r.ended[account] = ""
		say("")
		s.log.Info("the sign-in of an openai subscription account is renewed", "account", key.String(), "access_expires", rec.AccessExpires.Format(time.RFC3339))
	case err == nil, errors.Is(err, credentials.ErrAccountLocked):
	case errors.Is(err, credentials.ErrClosed):
		r.ended[account] = waitClosed
		if say("closed") {
			s.log.Warn("the sign-in of an openai subscription account is not renewed: its tokens are sealed and the credentials folder is closed, so its Builders are not picked; start saasy serve at a terminal, which asks the folder's passphrase", "account", key.String())
		}
	case errors.Is(err, chatgpt.ErrSignInDead):
		r.ended[account] = renewalRefused
		say("")
		s.holds.put(signInRefused(config.ServerOpenAI, account, "OpenAI answered the sign-in's renewal "+err.Error(), now.UTC().Truncate(time.Second)), []any{"renewal", "invalid_grant"}, s.log)
		s.sayHolds()
	default:
		r.ended[account] = waitRenewalFailed
		if errors.Is(err, chatgpt.ErrNotAnswered) || errors.Is(err, context.DeadlineExceeded) {
			r.ended[account] = renewalUnanswered
		}
		r.fails[account]++
		r.next[account] = now.Add(backoff(r.fails[account]))
		s.log.Warn("the sign-in of an openai subscription account could not be renewed; it is tried again after a wait", "account", key.String(), "failures", r.fails[account], "next", r.next[account].Format(time.RFC3339), "error", err.Error())
		r.said[account] = err.Error()
	}
}

// signInRefused is the hold of an openai subscription account whose sign-in
// OpenAI refused at at, why said: a refused login's, released with no restart
// once a sign-in recorded after it is there (`saasy login chatgpt`).
func signInRefused(server, account, why string, at time.Time) *Hold {
	return &Hold{Server: server, Account: account, Kind: HoldRefusedLogin, RefusedAt: at,
		Reason: fmt.Sprintf("%s, so no run mends it: sign the account in again, `saasy login chatgpt %s`; the hold stands until a sign-in after %s is recorded, and is then released with no restart of saasy serve", why, account, at.Format(time.RFC3339))}
}

// planRefusal is why a Codex Builder named name on an openai subscription
// account is not picked, or none: a renewal of its sign-in going, or one
// started where its access token is about to expire, waited for up to
// renewBound; a sign-in, a removal, or a renewal holding the account's lock,
// a passing trouble, asked before the sign-in is read, so that a first
// sign-in going, or one replacing a refused one, is not said missing or
// refused; a fault looking at the lock; the sign-in's one reader
// (run.PlanRefused), with the daemon's folder and its key where serve opened
// it; and an access token still about to expire, by how its renewal ended
// (stillExpiring). The pick asks it only of an account no hold stands on
// (readyToStart), so a held account's token is never renewed here.
func (s *server) planRefusal(name string, b config.Builder) unready {
	ctx, key := context.Background(), b.AccountKey()
	s.renewExpiring(b.Account)
	switch held, err := s.o.Credentials.ChatGPTLockHeld(b.Account); {
	case err != nil:
		return unready{waitLockFault, err.Error()}
	case held:
		return unready{"", fmt.Sprintf("a sign-in, a removal, or a renewal of its account %s holds the account's lock in the credentials folder's chatgpt/; its tickets are picked once that has ended", key)}
	}
	if r := run.PlanRefused(ctx, s.o.Credentials, name, key); r.Why != "" {
		return unready{r.Kind, r.Why}
	}
	if why, kind := s.stillExpiring(b.Account); why != "" {
		return unready{kind, fmt.Sprintf("the access token of its account %s %s, so no run starts on it until a renewal succeeds", key, why)}
	}
	return unready{}
}

// renewExpiring renews the account's sign-in where its access token expires
// within RenewBefore and neither a refused login nor a failure's wait pauses
// its renewal (renewalPaused), waiting up to renewBound for it.
func (s *server) renewExpiring(account string) {
	now := s.now()
	rec, found, err := s.o.Credentials.ChatGPTRecord(context.Background(), account)
	if err != nil || !found || !expiring(rec, now) || s.renewalPaused(account, now) {
		return
	}
	select {
	case <-s.renew(account, true, false):
	case <-time.After(renewBound):
	}
}

// stillExpiring says that the account's access token expires within
// RenewBefore, and when, since it could not be renewed, with the renewal's
// last failure where one was said; "" where it does not. Its kind is how the
// last renewal ended (renewals.ended): one that failed on this machine, or
// tokens sealed in the closed folder, a kind its ticket is told of; one
// still going, not answered, or refused by OpenAI, whose refused login the
// pick says by its hold, none.
func (s *server) stillExpiring(account string) (why, kind string) {
	rec, _, err := s.o.Credentials.ChatGPTRecord(context.Background(), account)
	if err != nil || !expiring(rec, s.now()) {
		return "", ""
	}
	s.renewals.mu.Lock()
	last, going := s.renewals.said[account], s.renewals.going[account] != nil
	switch ended := s.renewals.ended[account]; {
	case going:
	case ended == waitRenewalFailed, ended == waitClosed:
		kind = ended
	}
	s.renewals.mu.Unlock()
	if last != "" && last != "closed" {
		last = " (" + last + ")"
	} else {
		last = ""
	}
	return fmt.Sprintf("expires at %s, within %s, and could not be renewed%s", rec.AccessExpires.UTC().Format(time.RFC3339), credentials.RenewBefore, last), kind
}

// The plan's limit's schedule: a try every planTryEarly for planEarly from
// the hold's start, then every planTryLate to planTriesEnd, then none until a
// person acts.
const (
	planTryEarly = time.Hour
	planEarly    = 24 * time.Hour
	planTryLate  = 6 * time.Hour
	planTriesEnd = 7 * 24 * time.Hour
)

// planTryAfter is the plan's limit's next try after t, held since since, on
// its schedule; zero once planTriesEnd is past.
func planTryAfter(since, t time.Time) time.Time {
	d := t.Sub(since)
	next := (d/planTryEarly + 1) * planTryEarly
	if d >= planEarly {
		next = planEarly + ((d-planEarly)/planTryLate+1)*planTryLate
	}
	if next > planTriesEnd {
		return time.Time{}
	}
	return since.Add(next)
}

// planLimitHold is the hold of an openai subscription account whose plan
// reached its usage limit at at, OpenAI's message said.
func planLimitHold(server, account, message string, at time.Time) *Hold {
	return &Hold{Server: server, Account: account, Kind: HoldPlanLimit, Since: at, Until: planTryAfter(at, at), TriesEnd: at.Add(planTriesEnd), Message: message,
		Reason: "OpenAI says the account's ChatGPT plan has reached its usage limit; OpenAI gives no reset time, and has reported this limit while plan usage remained: see ChatGPT's Settings, Usage. No API key is used in its place"}
}

// refusedLogin reports whether the account holds a refused login at now,
// the holds lapsed first.
func (h *holds) refusedLogin(key config.AccountKey, now time.Time, log *slog.Logger, m mends) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lapse(now, log, m)
	hold := h.accounts[key]
	return hold != nil && hold.Kind == HoldRefusedLogin
}

// planTries tries, for each plan's limit whose next try has come, a tiny test
// request on a goroutine of its own (planTry), one at a time per account,
// whether or not the pick would pass over the account's Builders: an answer
// the model completed or cut short lifts the hold, said; anything else sets
// its next try on the schedule (planTryAfter), none once its tries end.
func (s *server) planTries() {
	now := s.now()
	s.holds.mu.Lock()
	var due []*Hold
	for _, hold := range s.holds.accounts {
		if hold.Kind == HoldPlanLimit && !hold.Until.IsZero() && !hold.Until.After(now) && !s.trying[hold.Account] {
			due = append(due, hold)
		}
	}
	if s.trying == nil {
		s.trying = map[string]bool{}
	}
	for _, hold := range due {
		s.trying[hold.Account] = true
	}
	s.holds.mu.Unlock()
	for _, hold := range due {
		model, effort := s.builderModel(hold.Account)
		s.background.Add(1)
		go func() {
			defer s.background.Done()
			completed, why := s.planTry(hold.Account, model, effort)
			key := accountKey(hold.Server, hold.Account)
			s.holds.mu.Lock()
			delete(s.trying, hold.Account)
			if s.holds.accounts[key] != hold {
				s.holds.mu.Unlock()
				return
			}
			if completed {
				delete(s.holds.accounts, key)
				s.log.Info("the hold on an account is lifted: the model answered a test request on its ChatGPT plan", hold.said()...)
			} else {
				hold.Until = planTryAfter(hold.Since, s.now())
				hold.Reason = planLimitHold("", "", "", time.Time{}).Reason + "; the last test request: " + why
				s.log.Warn("a test request on an account's ChatGPT plan did not complete; the hold stands", append(hold.said(), "why", why)...)
			}
			s.holds.changed = true
			s.holds.mu.Unlock()
			s.sayHolds()
		}()
	}
}

// builderModel is the model of a Codex Builder on the openai account, by the
// charter the last pick read, at the lowest effort saasy's list says it
// takes; "" where none names the account.
func (s *server) builderModel(account string) (model, effort string) {
	if s.lastCharter == nil {
		return "", ""
	}
	for _, name := range s.lastCharter.Builders.Names() {
		b := s.lastCharter.Builders[name]
		if b.Harness != config.VendorCodex || b.Account != account {
			continue
		}
		for _, e := range config.HarnessEfforts(config.VendorCodex) {
			if config.CheckEffort(config.VendorCodex, b.Model, e) == nil {
				return b.Model, e
			}
		}
	}
	return "", ""
}

// planTryBound bounds a plan's test request, its answer read to its last
// event.
var planTryBound = 2 * time.Minute

// planTry is the plan's limit's test request: POST /v1/responses at
// api.openai.com with the account's current access token, renewed first
// where it is about to expire (renewExpiring), on model at effort, a
// one-word input, store false, stream true, and no other field, since the
// plan's route refuses many a request field the API takes, max_output_tokens
// among them; read to its last event. It reports whether the model answered,
// its stream ending on response.completed or response.incomplete, and why not
// where it did not, OpenAI's message cut as the broker's record cuts it.
func (s *server) planTry(account, model, effort string) (bool, string) {
	if model == "" {
		return false, "no Codex Builder of the charter last read names the account, so no model to try is known"
	}
	s.renewExpiring(account)
	if why, _ := s.stillExpiring(account); why != "" {
		return false, "its access token " + why + ", so no test request was sent"
	}
	ctx, cancel := context.WithTimeout(context.Background(), planTryBound)
	defer cancel()
	tokens, found, err := s.o.Credentials.ChatGPTTokens(ctx, account)
	switch {
	case err != nil:
		return false, "its sign-in could not be read: " + err.Error()
	case !found:
		return false, "it holds no sign-in"
	}
	body, _ := json.Marshal(map[string]any{"model": model, "input": "ok", "store": false, "stream": true, "reasoning": map[string]any{"effort": effort}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+broker.Host+"/v1/responses", bytes.NewReader(body))
	if err != nil {
		return false, err.Error()
	}
	req.Header.Set("Authorization", "Bearer "+tokens.Access)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	client := s.apiClient
	if client == nil {
		client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	unsaid := func(s string) string { return strings.ReplaceAll(s, tokens.Access, "[removed]") }
	resp, err := client.Do(req)
	if err != nil {
		return false, unsaid("OpenAI could not be reached: " + err.Error())
	}
	defer resp.Body.Close()
	type fault struct{ Code, Message string }
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var e struct {
			Error fault `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return false, unsaid(fmt.Sprintf("OpenAI answered %d (%s: %s)", resp.StatusCode, e.Error.Code, broker.ClipMessage(unsaid(e.Error.Message))))
	}
	var last string
	var said fault
	scan := bufio.NewScanner(io.LimitReader(resp.Body, 4<<20))
	scan.Buffer(make([]byte, 64<<10), 4<<20)
	for scan.Scan() {
		data, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		var ev struct {
			Type string `json:"type"`
			fault
			Error    fault `json:"error"`
			Response struct {
				Error fault `json:"error"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(data)), &ev) == nil && ev.Type != "" {
			last = ev.Type
			for _, f := range []fault{ev.fault, ev.Error, ev.Response.Error} {
				if f.Code != "" || f.Message != "" {
					said = f
				}
			}
		}
	}
	if last == "response.completed" || last == "response.incomplete" {
		return true, ""
	}
	why := fmt.Sprintf("its answer ended on %q, neither response.completed nor response.incomplete (%s", cmp.Or(last, "no event"), cmp.Or(said.Code, "no code"))
	if said.Message != "" {
		why += ": " + broker.ClipMessage(unsaid(said.Message))
	}
	return false, unsaid(why + ")")
}
