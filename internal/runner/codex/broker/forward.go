package broker

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// upstream is the tests' seam for the host the broker reaches: its base URL,
// a dial to it, and the roots its certificate is trusted by.
type upstream struct {
	base  string
	dial  func(ctx context.Context, network, addr string) (net.Conn, error)
	roots *x509.CertPool
}

// maxError is what is kept of a failed answer for its kind.
const maxError = 64 << 10

// kindRe is a kind an OpenAI error names: an identifier.
var kindRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// quotaCodes are the error codes of a 429 whose quota is spent, the
// account's credit or a spending limit of its organization or project, which
// no wait mends; a 429 whose error type is insufficient_quota is one too.
// Any other 429, a rate limit among them, is the server's passing trouble.
var quotaCodes = []string{"insufficient_quota", "credit_balance_exhausted", "organization_spend_limit_exceeded", "project_spend_limit_exceeded", "organization_usage_limit_exceeded"}

// hopHeaders are an answer's headers no proxy passes on, beside those its
// Connection names, and Set-Cookie, which the broker drops.
var hopHeaders = []string{"Connection", "Content-Length", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Proxy-Connection", "Set-Cookie", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

// upstreamClient is Go's own client to api.openai.com: HTTP/1.1 alone, no
// compression of its own (so no Accept-Encoding is added), the system's roots,
// no redirect followed, and no timeout that cuts a stream short; the run's
// context does. The proxy is the environment's, as the code host's client
// takes it. A test points it at its own host (up).
func upstreamClient(up *upstream) (*http.Client, string) {
	t := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 30 * time.Second,
		TLSNextProto:        map[string]func(string, *tls.Conn) http.RoundTripper{},
		DisableCompression:  true,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
	}
	base := "https://" + Host
	if up != nil {
		t.Proxy, t.DialContext, t.TLSClientConfig.RootCAs, base = nil, up.dial, up.roots, up.base
	}
	return &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, base
}

// staleWait bounds how long a subscription account's request refused 401
// waits for a newer access token in the credentials folder, read every
// staleEvery: longer than one tick of the daemon and one renewal's bound, so
// that a token the daemon renews late, a Mac asleep across its renewal's
// window among them, reaches the request. Variables, so that a test shortens
// them.
var (
	staleWait  = 150 * time.Second
	staleEvery = 5 * time.Second
)

// forward sends the request upstream with the account's key, or its current
// access token (credential), and passes the answer on (pass). On a
// subscription account a 401 reads the folder again, waiting for a token
// other than the one refused (newerToken), and sends the request again once
// with it; a 401 on that sending, no newer token within staleWait, or a
// sign-in that cannot be read, is a stale token (KindTokenStale), never a
// refused key: the daemon renews the sign-in, and the ticket goes again. A
// stale token, a refused key (a 401 or 403 on a key, a 403 on a sign-in), a
// spent quota (a 429 that names one, quotaSpent), and the plan's limit (a 429
// of PlanLimitCode) never reach Codex, which retries a 401 and would spend
// the run's time on what no retry mends: the request is answered 400 with no
// error code, which Codex does not retry, the line keeping OpenAI's kind, and
// the launcher told, the end's kind saying which (KindTokenStale,
// KindKeyRefused, KindQuotaSpent, KindPlanLimit). Any other answer, another
// 429 and every 5xx among them, is passed on, the start of a 429 read for its
// code passed on first.
func (p *Proxy) forward(x *exchange, rt *route, query string, body []byte) {
	ctx := x.r.Context()
	auth, err := p.credential(ctx)
	if err != nil {
		p.refuse(x, http.StatusBadRequest, KindTokenStale, "the account's sign-in could not be read: "+err.Error()+"; the daemon renews it, and the ticket goes again", true)
		return
	}
	resp, err := p.send(ctx, rt, query, body, x.r.Header, auth)
	if err == nil && resp.StatusCode == http.StatusUnauthorized && p.s.Tokens != nil {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxError))
		resp.Body.Close()
		x.line.Upstream, x.line.Kind = resp.StatusCode, errorKind(resp.StatusCode, raw)
		again, why := p.newerToken(ctx, auth)
		if again == "" {
			if ctx.Err() != nil {
				x.line.Kind = KindCancelled
				return
			}
			p.refuse(x, http.StatusBadRequest, KindTokenStale, fmt.Sprintf("OpenAI refused the account's access token (401, %s), and %s; the daemon renews the sign-in, and the ticket goes again", x.line.Kind, why), true)
			return
		}
		x.line.Retried = true
		resp, err = p.send(ctx, rt, query, body, x.r.Header, again)
		if err == nil && resp.StatusCode == http.StatusUnauthorized {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxError))
			resp.Body.Close()
			x.line.Kind = errorKind(resp.StatusCode, raw)
			p.refuse(x, http.StatusBadRequest, KindTokenStale, fmt.Sprintf("OpenAI refused the account's access token (401, %s) again on the credentials folder's newer one; the daemon renews the sign-in, and the ticket goes again", x.line.Kind), true)
			return
		}
		x.line.Kind = ""
	}
	if err != nil {
		if ctx.Err() != nil {
			x.line.Kind = KindCancelled
			return
		}
		p.refuse(x, http.StatusBadGateway, KindUnreachable, "OpenAI could not be reached: "+err.Error(), false)
		return
	}
	x.line.Upstream = resp.StatusCode
	refused := resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden
	if !refused && resp.StatusCode != http.StatusTooManyRequests {
		p.pass(x, rt, resp)
		return
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxError))
	kind := errorKind(resp.StatusCode, raw)
	code, _ := errorFields(raw)
	switch {
	case refused && p.s.Tokens != nil:
		resp.Body.Close()
		x.line.Kind = kind
		p.refuse(x, http.StatusBadRequest, KindKeyRefused, fmt.Sprintf("OpenAI refused the account's sign-in (%d, %s), its access token without the permission: sign the account in again, `saasy login chatgpt %s`", resp.StatusCode, kind, p.s.Account), true)
	case refused:
		resp.Body.Close()
		x.line.Kind = kind
		p.refuse(x, http.StatusBadRequest, KindKeyRefused, fmt.Sprintf("OpenAI refused the account's API key (%d, %s): the key is wrong, revoked, or without the permission", resp.StatusCode, kind), true)
	case code == PlanLimitCode:
		resp.Body.Close()
		x.line.Kind, x.line.Message = kind, errorMessage(raw)
		p.refuse(x, http.StatusBadRequest, KindPlanLimit, fmt.Sprintf("OpenAI says the account's ChatGPT plan has reached its usage limit (%d)", resp.StatusCode), true)
	case quotaSpent(raw):
		resp.Body.Close()
		x.line.Kind = kind
		p.refuse(x, http.StatusBadRequest, KindQuotaSpent, fmt.Sprintf("OpenAI says the account's quota is spent (%d, %s): its credit, or a spending limit of its organization or project, which no wait mends", resp.StatusCode, kind), true)
	default:
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(raw), resp.Body), resp.Body}
		p.pass(x, rt, resp)
	}
}

// credential is what the request's Authorization carries: the account's key,
// or on a subscription account its access token read now (Setup.Tokens),
// added to what scrub takes out before anything says it.
func (p *Proxy) credential(ctx context.Context) (string, error) {
	if p.s.Tokens == nil {
		return p.s.Key.Reveal(), nil
	}
	token, err := p.s.Tokens.AccessToken(ctx)
	if err == nil && (token == "" || strings.ContainsAny(token, " \t\r\n\x00")) {
		err = errors.New("its access token is empty or holds white space")
	}
	if err != nil {
		return "", err
	}
	p.mu.Lock()
	if !slices.Contains(p.secrets, token) {
		p.secrets = append(p.secrets, token)
	}
	p.mu.Unlock()
	return token, nil
}

// newerToken is the account's access token once the credentials folder holds
// one other than refused: read at once, then every staleEvery until
// staleWait has passed, the daemon perhaps renewing the sign-in meanwhile.
// Where none comes it is "", with why not; a read that fails is waited past,
// a sign-in being written perhaps, and said where no newer token came.
func (p *Proxy) newerToken(ctx context.Context, refused string) (string, string) {
	bound := time.NewTimer(staleWait)
	defer bound.Stop()
	every := time.NewTicker(staleEvery)
	defer every.Stop()
	var failed error
	for {
		token, err := p.credential(ctx)
		if err == nil && token != refused {
			return token, ""
		}
		failed = err
		select {
		case <-ctx.Done():
			return "", "the request was given up"
		case <-bound.C:
			why := fmt.Sprintf("the credentials folder held no newer one within %s", staleWait)
			if failed != nil {
				why += ", its sign-in unreadable: " + failed.Error()
			}
			return "", why
		case <-every.C:
		}
	}
}

// send is one request upstream: the route's path and query, its headers as
// they came but those the request's Connection names, auth, the account's
// key or access token, in Authorization, and the body as the broker
// re-encoded it.
func (p *Proxy) send(ctx context.Context, rt *route, query string, body []byte, in http.Header, auth string) (*http.Response, error) {
	target := p.base + rt.path
	if query != "" {
		target += "?" + query
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, rt.method, target, rd)
	if err != nil {
		return nil, err
	}
	hop := connectionNames(in)
	for _, name := range rt.headers {
		if v, ok := in[name]; ok && !slices.Contains(hop, name) {
			req.Header[name] = slices.Clone(v)
		}
	}
	if _, ok := req.Header["User-Agent"]; !ok {
		req.Header["User-Agent"] = []string{""}
	}
	req.Header.Set("Authorization", "Bearer "+auth)
	return p.client.Do(req)
}

// pass passes the answer on as it streams, its headers but Set-Cookie and a
// hop's own: each read is written and flushed as it arrives, and only then
// fed to what reads it, a model request's 2xx answer to its events (events),
// a failed answer's start kept for its kind (errorKind). A model request's 2xx
// answer is a turn however it ends (settle); one that ended before
// response.completed is recorded cancelled where Codex went away, and cut
// short where the stream did. A model request's answer goes with no length,
// chunked, so that its end is written once serve returns, after settle has
// counted it: a client that reads an answer to its end, as the tests' does,
// finds it counted and its reservation gone. Codex 0.164.0 stops at
// response.completed, so its next request may come while the last is still
// going: the turn cap counts that one (reserve), and the dollar cap does not
// yet. A model request's 2xx answer is passed on an event at a time, each
// once its blank line has come (events.feed), so that an event of the plan's
// limit (a response.failed or an error of PlanLimitCode) is held back, never
// reaching Codex, and ends the run (KindPlanLimit).
func (p *Proxy) pass(x *exchange, rt *route, resp *http.Response) {
	defer resp.Body.Close()
	ok := resp.StatusCode/100 == 2
	length := resp.ContentLength
	if rt.model {
		length = -1
	}
	copyHeaders(x.w.Header(), resp.Header, length)
	x.w.WriteHeader(resp.StatusCode)
	x.line.Status = resp.StatusCode
	var ev *events
	if rt.model && ok {
		ev = &events{}
	}
	var failed bytes.Buffer
	rc := http.NewResponseController(x.w)
	buf := make([]byte, 32<<10)
	gone := false
	write := func(b []byte) {
		if len(b) == 0 || gone {
			return
		}
		if _, werr := x.w.Write(b); werr != nil {
			gone = true
		} else {
			_ = rc.Flush()
		}
	}
	for !gone {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			switch {
			case ev != nil:
				write(ev.feed(buf[:n]))
			default:
				write(buf[:n])
				if !ok && failed.Len() < maxError {
					failed.Write(buf[:min(n, maxError-failed.Len())])
				}
			}
		}
		if err != nil {
			break
		}
	}
	if ev != nil {
		write(ev.end())
	}
	switch {
	case ev != nil && ev.limit != nil:
		x.answer, x.line.Kind, x.line.Message = &ev.answer, KindPlanLimit, ev.limit.message
		x.line.Why, x.line.End = p.scrub("OpenAI says the account's ChatGPT plan has reached its usage limit, in the answer's "+ev.limit.event+" event"), KindPlanLimit
		p.endRun(KindPlanLimit, x.line.Why)
	case !ok:
		x.line.Kind = errorKind(resp.StatusCode, failed.Bytes())
	case ev == nil:
	case ev.completed:
		x.answer = &ev.answer
	case gone || x.r.Context().Err() != nil:
		x.answer, x.line.Kind = &ev.answer, KindCancelled
	default:
		x.answer, x.line.Kind, x.line.Why = &ev.answer, KindCutShort, "the answer's stream ended before response.completed"
		if ev.last != "" {
			x.line.Why += ", its last event " + ev.last
		}
	}
}

// copyHeaders copies an answer's headers but the hop's own, those its
// Connection names among them, and Set-Cookie, and its length where it has
// one. Go's transport deletes an answer's whole Connection header where it
// holds close, so a header named beside close is copied (repo gotchas).
func copyHeaders(to, from http.Header, length int64) {
	hop := connectionNames(from)
	for name, v := range from {
		if !slices.Contains(hopHeaders, name) && !slices.Contains(hop, name) {
			to[name] = slices.Clone(v)
		}
	}
	if length >= 0 {
		to.Set("Content-Length", strconv.FormatInt(length, 10))
	}
}

// errorFields are a failed answer's error code and type, each "" where it
// names none.
func errorFields(raw []byte) (code, typ string) {
	var top, e map[string]json.RawMessage
	if json.Unmarshal(raw, &top) == nil && json.Unmarshal(top["error"], &e) == nil {
		_ = json.Unmarshal(e["code"], &code)
		_ = json.Unmarshal(e["type"], &typ)
	}
	return code, typ
}

// errorKind is a failed answer's kind, which the hold reads: the one OpenAI
// kind the broker knows by name, an overload, where its error's code or type
// names it; else that code or type where it is an identifier; else its
// status.
func errorKind(status int, raw []byte) string {
	code, typ := errorFields(raw)
	if code == KindOverloaded || typ == KindOverloaded {
		return KindOverloaded
	}
	for _, k := range []string{code, typ} {
		if kindRe.MatchString(k) {
			return k
		}
	}
	return fmt.Sprintf("status_%d", status)
}

// errorMessage is a failed answer's error message, "" where it names none.
func errorMessage(raw []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &e)
	return e.Error.Message
}

// quotaSpent reports whether a 429's answer says the account's quota is
// spent: its error's type insufficient_quota, or its code one of quotaCodes.
func quotaSpent(raw []byte) bool {
	code, typ := errorFields(raw)
	return typ == "insufficient_quota" || slices.Contains(quotaCodes, code)
}
