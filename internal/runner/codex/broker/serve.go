package broker

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/safefs"
)

// route is one of the two requests Codex is let make, with the request
// headers it takes as they came, those Codex is known to send on its path:
// what a run on an API key at 0.177.4 sent, and on the model's path
// X-Codex-Turn-State, which runs on a ChatGPT sign-in sent, and
// X-Openai-Subagent, which no run has sent and Codex's source gives for a
// sub-agent (.saasy/blueprints/knowledge/gotchas.md says how each is known);
// Authorization is the broker's own, the account's key, and Content-Length
// the body's. Any other header is dropped, never refused:
// OpenAI-Organization and OpenAI-Project among them, which would bill another
// organization or project than the key's own, and Accept-Encoding, so that
// every answer comes uncompressed and its events are read as they pass. query
// is the one query it takes.
type route struct {
	method, path, query string
	headers             []string
	model               bool
}

var routes = []route{
	{method: http.MethodPost, path: "/v1/responses", model: true, headers: []string{
		"Accept", "Content-Type", "Originator", "Session-Id", "Thread-Id", "User-Agent", "Version",
		"X-Client-Request-Id", "X-Codex-Beta-Features", "X-Codex-Exclude", "X-Codex-Exclude-Stream-Fields",
		"X-Codex-Installation-Id", "X-Codex-Turn-Metadata", "X-Codex-Turn-State", "X-Codex-Window-Id",
		"X-Openai-Internal-Codex-Responses-Lite", "X-Openai-Subagent",
	}},
	{method: http.MethodGet, path: "/v1/models", query: "client_version", headers: []string{
		"Originator", "User-Agent", "Version",
	}},
}

// PassedOn is what the broker passes on to OpenAI of the headers named sent,
// as a request's line records them, on the route of method and path: those
// its list takes, sorted, less any a Connection value named, which the line
// does not tell; nil where no route is method and path's. Authorization, the
// broker's own, is not among them.
func PassedOn(method, path string, sent []string) []string {
	for _, rt := range routes {
		if rt.method != method || rt.path != path {
			continue
		}
		passed := []string{}
		for _, name := range sent {
			if slices.Contains(rt.headers, name) && !slices.Contains(passed, name) {
				passed = append(passed, name)
			}
		}
		slices.Sort(passed)
		return passed
	}
	return nil
}

// clientVersionRe is a client_version the models path takes.
var clientVersionRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,63}$`)

// markerPoll is how often a model request looks for the marker.
const markerPoll = 25 * time.Millisecond

// exchange is one request going: its line of the record, its body's size,
// and what a model request's 2xx answer said of itself, nil for none.
type exchange struct {
	w      http.ResponseWriter
	r      *http.Request
	line   Line
	begun  time.Time
	size   int
	answer *answer
}

// serve is every request through a tunnel: its Host api.openai.com; a
// WebSocket answered 426, on which Codex goes over HTTPS at once and for the
// session; one of the two routes, all else 403; no Content-Encoding; a model
// request held until the marker, read whole and checked (pinned), and within
// the caps and the run not ended (reserve); then forward. Nothing refused here
// reaches OpenAI.
func (p *Proxy) serve(w http.ResponseWriter, r *http.Request) {
	if !p.enter() {
		writeError(w, http.StatusServiceUnavailable, "", "the broker is stopping")
		return
	}
	defer p.reqs.Done()
	x := &exchange{w: w, r: r, begun: time.Now(), line: Line{At: p.now(), Method: r.Method, Path: recordedPath(r.URL), Headers: headerNames(r.Header), AuthPlaceholder: placeholderSent(r.Header)}}
	defer func() {
		x.line.MS = time.Since(x.begun).Milliseconds()
		p.note(x.line)
	}()
	if r.Host != Host {
		p.refuse(x, http.StatusForbidden, KindHost, fmt.Sprintf("the request's Host is %q, and the broker serves %s alone", p.said(r.Host, 64), Host), false)
		return
	}
	if upgrades(r.Header) {
		p.refuse(x, http.StatusUpgradeRequired, KindWebSocket, "the WebSocket is refused; Codex goes on over HTTPS", false)
		return
	}
	rt, query, why := routeOf(r)
	if why != "" {
		p.refuse(x, http.StatusForbidden, KindPath, why, false)
		return
	}
	if _, encoded := r.Header["Content-Encoding"]; encoded {
		p.refuse(x, http.StatusBadRequest, KindEncoding, "the request carries Content-Encoding, and a body the broker has not read is never forwarded", true)
		return
	}
	var body []byte
	if rt.model {
		var ok bool
		if p.ended(x) || !p.awaitMarker(x) {
			return
		}
		if body, ok = p.pinned(x); !ok || !p.reserve(x) {
			return
		}
		x.size = len(body)
		defer p.settle(x)
	}
	p.forward(x, rt, query, body)
}

// upgrades reports whether a request asks to leave HTTP/1.1, by an Upgrade
// of any value, an empty one too, or a Connection naming upgrade: Go's
// Header.Get reads a header's first value alone.
func upgrades(h http.Header) bool {
	_, upgrade := h["Upgrade"]
	return upgrade || slices.Contains(connectionNames(h), "Upgrade")
}

// connectionNames are the names a message's Connection values list, in
// their canonical form: headers of the hop alone, which no proxy passes on.
func connectionNames(h http.Header) []string {
	var names []string
	for _, v := range h["Connection"] {
		for _, name := range strings.Split(v, ",") {
			if name = strings.TrimSpace(name); name != "" {
				names = append(names, http.CanonicalHeaderKey(name))
			}
		}
	}
	return names
}

// ended answers 400 a model request that comes once the run is ending, with
// no call upstream.
func (p *Proxy) ended(x *exchange) bool {
	e := p.End()
	if e != nil {
		p.refuse(x, http.StatusBadRequest, KindEnding, "the run is ending: "+e.Why, false)
	}
	return e != nil
}

// routeOf is the request's route and the query forwarded with it, or why it
// has none: a target that is not a plain path, another path, method, or
// query.
func routeOf(r *http.Request) (*route, string, string) {
	u := r.URL
	if u.IsAbs() || u.Host != "" || u.Opaque != "" || u.RawPath != "" {
		return nil, "", "the request's target is not a plain path"
	}
	for i := range routes {
		rt := &routes[i]
		if u.Path != rt.path || r.Method != rt.method {
			continue
		}
		if rt.query == "" {
			if u.RawQuery != "" || u.ForceQuery {
				return nil, "", fmt.Sprintf("%s takes no query", rt.path)
			}
			return rt, "", ""
		}
		q, err := url.ParseQuery(u.RawQuery)
		if v := q[rt.query]; err != nil || len(q) != 1 || len(v) != 1 || !clientVersionRe.MatchString(v[0]) {
			return nil, "", fmt.Sprintf("%s takes its %s query and no other", rt.path, rt.query)
		}
		return rt, url.Values{rt.query: q[rt.query]}.Encode(), ""
	}
	return nil, "", "the broker forwards POST /v1/responses and GET /v1/models alone"
}

// refuse answers the request status with saasy's reason, with no error code,
// so that Codex does not retry a 400; records it, keeping a kind set already
// (OpenAI's, for a refused key or a spent quota); and, where it ends the run,
// tells the launcher.
func (p *Proxy) refuse(x *exchange, status int, kind, why string, ends bool) {
	why = p.scrub(why)
	if x.line.Kind == "" {
		x.line.Kind = kind
	}
	x.line.Status, x.line.Why = status, why
	writeError(x.w, status, "", why)
	if ends {
		x.line.End = kind
		p.endRun(kind, why)
	}
}

// writeError writes {"error":{"message":"saasy: <why>"}}, its type typ
// where one is given.
func writeError(w http.ResponseWriter, status int, typ, why string) {
	e := map[string]string{"message": "saasy: " + why}
	if typ != "" {
		e["type"] = typ
	}
	raw, _ := json.Marshal(map[string]any{"error": e})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// awaitMarker holds a model request until the session-start marker is in
// the run directory, a plain file of one name (safefs.Read), at most
// MarkerWait: past it, or for anything else at the marker's path, the request
// is answered 400 and the launcher told. Once seen, the marker is not looked
// for again.
func (p *Proxy) awaitMarker(x *exchange) bool {
	p.mu.Lock()
	marked := p.marked
	p.mu.Unlock()
	if marked {
		return true
	}
	wait := time.NewTimer(p.s.MarkerWait)
	defer wait.Stop()
	for {
		_, err := safefs.Read(p.s.Marker, 4<<10)
		switch {
		case err == nil:
			p.mu.Lock()
			p.marked = true
			p.mu.Unlock()
			return true
		case !errors.Is(err, fs.ErrNotExist):
			p.refuse(x, http.StatusBadRequest, KindMarker, fmt.Sprintf("the session-start marker %s is refused: %v", p.s.Marker, err), true)
			return false
		}
		select {
		case <-time.After(markerPoll):
		case <-wait.C:
			p.refuse(x, http.StatusBadRequest, KindMarker, fmt.Sprintf("no session-start marker came within %s, so the run's hooks are not proven loaded, and no model request is forwarded", p.s.MarkerWait), true)
			return false
		case <-x.r.Context().Done():
			x.line.Kind = KindCancelled
			return false
		}
	}
}

// reserve holds a model request to the run's caps under the lock, before any
// call upstream: a request going counts toward the turn cap while it runs. One
// at or past either cap is answered 429 as a usage limit
// (usage_limit_reached), and the launcher told; one that comes once the run
// has ended, its body read while another ended it, is answered 400.
func (p *Proxy) reserve(x *exchange) bool {
	p.mu.Lock()
	var kind, why string
	switch {
	case p.end != nil:
		why = p.end.Why
		p.mu.Unlock()
		p.refuse(x, http.StatusBadRequest, KindEnding, "the run is ending: "+why, false)
		return false
	case p.totals.Turns+p.inFlight >= p.s.MaxTurns:
		kind, why = KindTurnCap, fmt.Sprintf("the run's turn cap of %d is reached", p.s.MaxTurns)
	case p.totals.USD >= p.s.MaxBudgetUSD:
		kind, why = KindDollarCap, fmt.Sprintf("the run's dollar cap of $%.2f is reached, $%.4f spent", p.s.MaxBudgetUSD, p.totals.USD)
	default:
		p.inFlight++
		p.mu.Unlock()
		return true
	}
	p.mu.Unlock()
	x.line.Kind, x.line.Why, x.line.Status, x.line.End = kind, why, http.StatusTooManyRequests, kind
	writeError(x.w, http.StatusTooManyRequests, KindUsageLimit, why)
	p.endRun(kind, why)
	return false
}

// unpriced is why an answer whose usage cannot be read ends the run.
const unpriced = "an answer named a usage that cannot be read, so its dollars cannot be counted and the run's dollar cap can no longer be held"

// settle counts a model request out once its answer is over: one OpenAI
// answered 2xx is a turn however its stream ended, its tokens and dollars
// those of the last event that carried a usage, and where none did, its body's
// size taken as uncached input at a token per four bytes, its dollars an
// estimate (Line.Estimate, Totals.Estimated) and its tokens not counted. An
// answer whose usage was named but cannot be read, or that completed with
// none, is a turn unpriced, and the run is ended within the same lock, since
// the dollar cap can no longer be held. A request refused, or answered with
// an error status, counts toward neither cap. A model other than the run's
// that answered is priced at the run's model's rates, the one price the broker
// holds, so a dearer model is priced low.
func (p *Proxy) settle(x *exchange) {
	a := x.answer
	var model string
	if a != nil {
		model = p.said(a.model, 64)
	}
	p.mu.Lock()
	p.inFlight--
	if a == nil {
		p.mu.Unlock()
		return
	}
	p.totals.Turns++
	if model != "" && !slices.Contains(p.totals.Models, model) {
		p.totals.Models = append(p.totals.Models, model)
	}
	x.line.Answered, x.line.Swap = model, model != "" && model != p.s.Model
	first := false
	switch {
	case a.unreadable:
		x.line.Kind, x.line.Why, x.line.End = KindUnpriced, unpriced, KindUnpriced
		first = p.endLocked(KindUnpriced, unpriced)
	case a.tokens != nil:
		x.line.Tokens, x.line.USD = a.tokens, cost(p.price, *a.tokens)
		p.totals.Tokens.add(*a.tokens)
	default:
		x.line.USD, x.line.Estimate = cost(p.price, Tokens{Input: (int64(x.size) + 3) / 4}), true
		p.totals.Estimated += x.line.USD
	}
	p.totals.USD += x.line.USD
	p.mu.Unlock()
	if first {
		p.saidEnd(KindUnpriced, unpriced)
	}
}
