package broker

import (
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// RecordFile is the broker's record in the run directory, one line per
// request, which the session reads and never writes, and the account's hold
// reads in place of Codex's own lines.
const RecordFile = "broker.jsonl"

// The kinds of a line of the record. The failures upstream, which the hold
// reads (Totals.Failures; Upstream), are an OpenAI error's own code or type,
// an overload by the name here, any other as OpenAI wrote it (an identifier)
// or as its status (status_<n>); stream_cut_short, the broker's own name for
// a 2xx answer whose stream ended before response.completed on OpenAI's side;
// and unreachable, the broker's own 502 to Codex when OpenAI could not be
// reached. Then the broker's own refusals and ends (ownKinds;
// Totals.Refusals), the ends those the launcher is told of (End), and
// cancelled, a request Codex gave up on. KindUsageLimit is no kind of a line:
// it is the error type of the broker's own 429 at a cap, which Codex does not
// retry.
const (
	KindOverloaded  = "server_is_overloaded"
	KindCutShort    = "stream_cut_short"
	KindUnreachable = "unreachable"

	KindPeer      = "peer"
	KindConnect   = "connect"
	KindTLS       = "tls"
	KindHost      = "host"
	KindPath      = "path"
	KindWebSocket = "websocket"
	KindCancelled = "cancelled"

	KindEncoding  = "content_encoding"
	KindMarker    = "marker"
	KindBody      = "body"
	KindTurnCap   = "turn_cap"
	KindDollarCap = "dollar_cap"
	KindUnpriced  = "unpriced"
	KindEnding    = "ending"

	// The account's ends, each beside OpenAI's own kind on its line: the key
	// refused (a 401 or 403 upstream; on a subscription account a 403 alone),
	// and the quota spent (a 429 that names it), neither of which a wait or a
	// new run mends; and the plan's usage limit reached on a subscription
	// account (PlanLimitCode, an answer's or a stream's), which the daemon
	// tries again on a schedule.
	KindKeyRefused = "key_refused"
	KindQuotaSpent = "quota_spent"
	KindPlanLimit  = "plan_limit"

	// KindTokenStale is a subscription account's access token stale: a 401
	// with no newer token in the credentials folder within staleWait, a 401
	// again on the newer one, or a sign-in the broker cannot read. It is no
	// refused key and holds no account: the daemon renews the sign-in at
	// once, and the ticket goes again.
	KindTokenStale = "token_stale"

	// PlanLimitCode is OpenAI's error code of a plan's usage limit reached,
	// in a 429's answer before a stream or a stream's response.failed or
	// error event.
	PlanLimitCode = "subscription_sharing_usage_limit_exceeded"

	KindUsageLimit = "usage_limit_reached"
)

// MaxMessage is how much of OpenAI's own message of a plan's limit a line
// keeps, and the daemon's test request's reason quotes (ClipMessage).
const MaxMessage = 512

// ClipMessage is OpenAI's message cut to MaxMessage bytes, as a line keeps
// it.
func ClipMessage(s string) string { return clip(s, MaxMessage) }

// ownKinds are the broker's own refusals and ends, and a request Codex gave
// up on: a kind a line names that is not one of them is a failure upstream
// (Upstream).
var ownKinds = map[string]bool{
	KindPeer: true, KindConnect: true, KindTLS: true, KindHost: true, KindPath: true, KindWebSocket: true, KindCancelled: true,
	KindEncoding: true, KindMarker: true, KindBody: true, KindTurnCap: true, KindDollarCap: true,
	KindUnpriced: true, KindEnding: true, KindKeyRefused: true, KindQuotaSpent: true, KindPlanLimit: true, KindTokenStale: true,
}

// Upstream reports whether a kind a line names is a failure upstream, the
// server's: an OpenAI error answer, a stream cut short on OpenAI's side, or
// OpenAI not reached, which is the server's passing trouble as a Claude
// session that lost the network is the vendor's. It is the one place the kinds
// are told apart: the totals count by it (note), so the launcher's verdict on
// a failed turn reads its failures upstream from them, and the daemon's hold
// reads the record's lines by it. The broker's refusals of the run's own
// requests (a peer, a path, a body, the caps) and its ends are never failures
// upstream.
func Upstream(kind string) bool { return kind != "" && !ownKinds[kind] }

// Line is one request as the record has it: when; its method and path, no
// query value but client_version's; the names of the headers Codex sent, in
// their canonical form and sorted, those the broker dropped among them, and
// never a value; on a request's line alone, whether the Authorization Codex
// sent was the run's placeholder alone (AuthPlaceholder), so that a key Codex
// took from anywhere else shows, a yes or a no and never the value, which a
// refusal of a connection before any request (a peer, a CONNECT, a TLS
// handshake) leaves out, having no Authorization to say it of; the status
// Codex was given and the upstream's last; the model and effort the body
// named; the model that answered, and whether it was another (a swap); the
// answer's five counts and its dollars, which are an estimate from the body's
// size where its stream carried no usage (Estimate); how long it took; and
// for a refusal or a failure its kind and saasy's words, and the end the
// launcher was told of; whether a 401 was sent again on the account's newer
// access token (Retried); and of a plan's limit OpenAI's own message, scrubbed
// and cut short, which the hold quotes.
// No key, no token, no value of Authorization or Cookie, and no body is ever
// in it.
type Line struct {
	At              time.Time `json:"at"`
	Method          string    `json:"method,omitempty"`
	Path            string    `json:"path,omitempty"`
	Headers         []string  `json:"headers,omitempty"`
	AuthPlaceholder *bool     `json:"authorization_placeholder,omitempty"`
	Status          int       `json:"status,omitempty"`
	Upstream        int       `json:"upstream,omitempty"`
	Model           string    `json:"model,omitempty"`
	Effort          string    `json:"effort,omitempty"`
	Answered        string    `json:"answered_by,omitempty"`
	Swap            bool      `json:"swap,omitempty"`
	Tokens          *Tokens   `json:"tokens,omitempty"`
	USD             float64   `json:"usd,omitempty"`
	Estimate        bool      `json:"usd_estimate,omitempty"`
	MS              int64     `json:"ms"`
	Kind            string    `json:"kind,omitempty"`
	Why             string    `json:"why,omitempty"`
	End             string    `json:"end,omitempty"`
	Retried         bool      `json:"retried_on_new_token,omitempty"`
	Message         string    `json:"openai_message,omitempty"`
}

// record is broker.jsonl, written a line at a time; size is what it holds,
// and shut set once a line's part could not be taken back, after which it
// takes no more.
type record struct {
	mu   sync.Mutex
	f    *os.File
	size int64
	log  *slog.Logger
	said bool
	shut bool
}

// openRecord makes the record, which the run directory must not hold yet,
// through no link.
func openRecord(path string, log *slog.Logger) (*record, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	return &record{f: f, log: log}, nil
}

// writeRecord is the record's one write of a line, and truncateRecord its
// taking back of one; a test stands in a write that fails part-way, as a
// full disk's does, and a truncate that fails too.
var (
	writeRecord    = (*os.File).Write
	truncateRecord = (*os.File).Truncate
)

// write appends l whole or not at all, and reports which: a write that fails
// is taken back, the file cut to the size it had, as credentials' appendLine
// does, and said once; where the cut fails too, the line's part stays, and
// the record takes no more lines, each of which would join it, which is said
// once; a line that cannot be written as JSON is said each time. The broker
// goes on, its totals in memory whole (Totals.Unrecorded).
func (r *record) write(l Line) bool {
	raw, err := json.Marshal(l)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil || r.shut {
		return false
	}
	if err != nil {
		r.log.Warn("a line of the broker's record could not be written as JSON", "record", r.f.Name(), "error", err.Error())
		return false
	}
	if _, err = writeRecord(r.f, append(raw, '\n')); err == nil {
		r.size += int64(len(raw)) + 1
		return true
	}
	if terr := truncateRecord(r.f, r.size); terr != nil {
		r.shut = true
		r.log.Warn("a line of the broker's record could not be written, and its part could not be taken back, so the record takes no more lines; they are counted, not said", "record", r.f.Name(), "error", err.Error(), "truncate", terr.Error())
		return false
	}
	if !r.said {
		r.said = true
		r.log.Warn("a line of the broker's record could not be written, and none of it is left there; later failures are counted, not said", "record", r.f.Name(), "error", err.Error())
	}
	return false
}

func (r *record) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f != nil {
		_ = r.f.Close()
		r.f = nil
	}
}

// note writes l to the record, every string of it scrubbed and then cut to
// its bound (said), and counts its kind and its end: a failure upstream's
// among the failures, the broker's own among the refusals (Upstream).
func (p *Proxy) note(l Line) {
	l.Why = p.scrub(l.Why)
	for _, f := range []struct {
		s *string
		n int
	}{{&l.Method, 16}, {&l.Path, 512}, {&l.Model, 64}, {&l.Effort, 16}, {&l.Answered, 64}, {&l.Kind, 64}, {&l.End, 64}, {&l.Message, MaxMessage}} {
		*f.s = p.said(*f.s, f.n)
	}
	l.Headers = slices.Clone(l.Headers[:min(len(l.Headers), maxHeaderNames)])
	for i := range l.Headers {
		l.Headers[i] = p.said(l.Headers[i], 64)
	}
	written := p.rec.write(l)
	p.mu.Lock()
	defer p.mu.Unlock()
	count := func(kind string) {
		m := &p.totals.Failures
		if !Upstream(kind) {
			m = &p.totals.Refusals
		}
		if *m == nil {
			*m = map[string]int{}
		}
		(*m)[kind]++
	}
	if l.Kind != "" {
		count(l.Kind)
	}
	if l.End != "" && l.End != l.Kind {
		count(l.End)
	}
	if !written {
		p.totals.Unrecorded++
	}
}

// scrub takes the account's key, or every access token the broker read, out
// of s: an error from the network, or a request's own words, may name it. It
// takes p.mu, so it is never called under it.
func (p *Proxy) scrub(s string) string {
	p.mu.Lock()
	secrets := p.secrets
	p.mu.Unlock()
	for _, v := range secrets {
		if v != "" {
			s = strings.ReplaceAll(s, v, "[redacted]")
		}
	}
	return s
}

// said is s scrubbed and then cut to n bytes: a value is never cut before it
// is scrubbed, which would leave the part of a token the cut kept.
func (p *Proxy) said(s string, n int) string { return clip(p.scrub(s), n) }

// maxHeaderNames bounds the header names a line keeps.
const maxHeaderNames = 64

// headerNames are the names of a request's headers, sorted: the record's
// word on what Codex sent, by which the routes' lists are checked against a
// real run.
func headerNames(h http.Header) []string {
	return slices.Sorted(maps.Keys(h))
}

// placeholderSent reports whether a request's Authorization is the run's
// placeholder and nothing else: one value, Bearer PlaceholderKey. Codex's
// own environment can hand it a key that wins over its auth.json's, which a
// request would then carry here in the placeholder's place. It is a pointer
// so that a line with no request carries no word on it.
func placeholderSent(h http.Header) *bool {
	v := h["Authorization"]
	sent := len(v) == 1 && v[0] == "Bearer "+PlaceholderKey
	return &sent
}

// recordedPath is a request's path as the record has it, read as decoded so
// that scrub finds a value written with escapes: its query's keys alone, but
// client_version's value. note cuts it short.
func recordedPath(u *url.URL) string {
	if u.RawQuery == "" {
		return u.Path
	}
	q, _ := url.ParseQuery(u.RawQuery)
	var keys []string
	for _, k := range slices.Sorted(maps.Keys(q)) {
		if k == "client_version" {
			k += "=" + q.Get(k)
		}
		keys = append(keys, k)
	}
	return u.Path + "?" + strings.Join(keys, "&")
}

// clip cuts s to n bytes.
func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
