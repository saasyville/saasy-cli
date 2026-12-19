// Package chatgpt is OpenAI's Sign in with ChatGPT as saasy's app, Saasyville,
// takes it, with the standard library alone: the authorization's address with
// PKCE, the browser's answer on the loopback port or pasted at the terminal,
// the answer's checks, the code's exchange, the ID token's check against the
// keys OpenAI's discovery document names, a sign-in's renewal, and a refresh
// token's revocation. It talks to auth.openai.com alone and keeps nothing:
// the credentials folder keeps the sign-in, saasy login chatgpt asks the
// person, and the daemon renews.
package chatgpt

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// OpenAI's addresses and the values every sign-in sends: the redirect is
// http://127.0.0.1:<port>/auth/callback exactly, never localhost, the same in
// the authorization and the exchange.
const (
	Issuer       = "https://auth.openai.com"
	AuthorizeURL = Issuer + "/api/accounts/authorize"
	TokenURL     = Issuer + "/api/accounts/oauth/token"
	DiscoveryURL = Issuer + "/.well-known/openid-configuration"
	Resource     = "https://api.openai.com/v1"
	Scope        = "openid profile email offline_access resource.invoke " + PlanScope
	// PlanScope is the scope that grants the plan's usage.
	PlanScope = "chatgpt.tokens.use.direct"
	// DynamicClient is the client a first sign-in registers through, and the
	// app's name it registers under.
	DynamicClient = "dynamic_agent_client"
	AppName       = "Saasyville"
	DefaultPort   = 1456
	CallbackPath  = "/auth/callback"
	// issuedPrefix begins every client OpenAI issues.
	issuedPrefix = "oaiapp_"
)

// Attempt is one sign-in's own values, fresh and random each time: its
// state, its nonce, and its PKCE verifier, 32 random bytes in base64url; and
// the loopback port its redirect names. It prints as its name alone.
type Attempt struct {
	State, Nonce, Verifier string
	Port                   int
}

func (Attempt) String() string                  { return "[a sign-in's attempt]" }
func (a Attempt) GoString() string              { return a.String() }
func (a Attempt) Format(s fmt.State, verb rune) { _, _ = io.WriteString(s, a.String()) }

// NewAttempt is a fresh Attempt on port.
func NewAttempt(port int) Attempt {
	return Attempt{State: random(32), Nonce: random(32), Verifier: random(32), Port: port}
}

// random is n random bytes in base64url with no padding.
func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Redirect is the attempt's redirect address.
func (a Attempt) Redirect() string {
	return "http://127.0.0.1:" + strconv.Itoa(a.Port) + CallbackPath
}

// Challenge is the verifier's SHA-256 in base64url with no padding.
func (a Attempt) Challenge() string {
	sum := sha256.Sum256([]byte(a.Verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Earlier is what a sign-in sends of the account's sign-in before it: the
// client OpenAI issued it, none on the account's first; its ID token, kept
// though expired; the email it was made as; and whether its grant lacked
// PlanScope, so that OpenAI asks consent again. It prints as its name alone.
type Earlier struct {
	ClientID, IDToken, Email string
	AskConsent               bool
}

func (Earlier) String() string                  { return "[the earlier sign-in]" }
func (e Earlier) GoString() string              { return e.String() }
func (e Earlier) Format(s fmt.State, verb rune) { _, _ = io.WriteString(s, e.String()) }

// AuthorizeURL is the address the browser opens: every value percent-encoded,
// a space as %20, in a fixed order. A first sign-in registers through
// DynamicClient under AppName; a later one sends its issued client, the ID
// token and email it had, and asks consent again where its grant lacked the
// plan's usage.
func (a Attempt) AuthorizeURL(hostID string, earlier Earlier) string {
	pairs := [][2]string{{"response_type", "code"}}
	if earlier.ClientID == "" {
		pairs = append(pairs, [2]string{"client_id", DynamicClient}, [2]string{"agent_name_hint", AppName})
	} else {
		pairs = append(pairs, [2]string{"client_id", earlier.ClientID})
	}
	pairs = append(pairs, [][2]string{
		{"redirect_uri", a.Redirect()}, {"scope", Scope}, {"resource", Resource},
		{"state", a.State}, {"nonce", a.Nonce},
		{"code_challenge", a.Challenge()}, {"code_challenge_method", "S256"},
		{"ext_agent_host_id", hostID},
	}...)
	if earlier.ClientID != "" {
		for _, p := range [][2]string{{"id_token_hint", earlier.IDToken}, {"login_hint", earlier.Email}} {
			if p[1] != "" {
				pairs = append(pairs, p)
			}
		}
		if earlier.AskConsent {
			pairs = append(pairs, [2]string{"prompt", "consent"})
		}
	}
	var b strings.Builder
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(escape(p[0]) + "=" + escape(p[1]))
	}
	return AuthorizeURL + "?" + b.String()
}

// escape is s percent-encoded but for the unreserved characters, a space as
// %20: QueryEscape writes a space as + and a + as %2B.
func escape(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// Answer is what the browser's answer carries that the exchange takes: the
// code, the client it was issued to, and the scope it reports. It prints as
// its name alone.
type Answer struct {
	Code, ClientID, Scope string
}

func (Answer) String() string                  { return "[a sign-in's answer]" }
func (a Answer) GoString() string              { return a.String() }
func (a Answer) Format(s fmt.State, verb rune) { _, _ = io.WriteString(s, a.String()) }

// Take checks the browser's answer q against the attempt and recorded, the
// account's issued client, "" on its first sign-in: its state must be the
// attempt's, else nothing is exchanged; an error stops with its words; a
// first sign-in's answer carries the client OpenAI issued, never
// DynamicClient, and a later one may leave it out but names no other.
func (a Attempt) Take(q url.Values, recorded string) (Answer, error) {
	ans := Answer{Code: q.Get("code"), ClientID: q.Get("client_id"), Scope: q.Get("scope")}
	switch {
	case q.Get("state") != a.State:
		return Answer{}, errors.New("the sign-in's answer does not carry this sign-in's state, so it is not this sign-in's, and nothing was exchanged: run the command again")
	case q.Get("error") != "":
		return Answer{}, fmt.Errorf("OpenAI answered the sign-in with %s: %s; nothing was exchanged", Scrub(q.Get("error")), Scrub(cmpOr(q.Get("error_description"), "no description")))
	case ans.Code == "":
		return Answer{}, errors.New("the sign-in's answer carries no code, and nothing was exchanged: run the command again")
	case recorded == "" && (ans.ClientID == "" || ans.ClientID == DynamicClient || !strings.HasPrefix(ans.ClientID, issuedPrefix)):
		return Answer{}, fmt.Errorf("the sign-in's answer carries no client issued to %s (%s…), so its registration is incomplete, and nothing was exchanged: run the command again", AppName, issuedPrefix)
	case recorded != "" && ans.ClientID != "" && ans.ClientID != recorded:
		return Answer{}, fmt.Errorf("the sign-in's answer names the client %s, and the account's is %s: nothing was exchanged", ans.ClientID, recorded)
	case recorded != "":
		ans.ClientID = recorded
	}
	return ans, nil
}

// cmpOr is s, or or where s is empty.
func cmpOr(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

// Client reaches auth.openai.com: HTTP is the client every request goes
// through, which follows no redirect, so that no form is sent elsewhere; a
// test's reaches a stand-in.
type Client struct {
	HTTP *http.Client
	// Pause waits between a revocation's tries; a test passes it.
	Pause func(ctx context.Context, d time.Duration) error
}

// NewClient is a Client of OpenAI itself.
func NewClient() Client {
	return Client{HTTP: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// maxAnswer bounds what is read of an answer of OpenAI's.
const maxAnswer = 1 << 20

// Tokens are the exchange's answer: the three tokens, the scope granted,
// the access token's life in seconds, and the earliest renewal, zero where
// the answer gives none.
type Tokens struct {
	Access, Refresh, ID string
	Scope               string
	ExpiresIn           int
	EarliestRefresh     time.Time
}

func (Tokens) String() string                  { return "[a sign-in's tokens]" }
func (t Tokens) GoString() string              { return t.String() }
func (t Tokens) Format(s fmt.State, verb rune) { _, _ = io.WriteString(s, t.String()) }

// PlanUsage reports whether the scope granted holds PlanScope.
func PlanUsage(scope string) bool {
	for _, s := range strings.Fields(scope) {
		if s == PlanScope {
			return true
		}
	}
	return false
}

// Exchange trades the answer's code for the tokens at TokenURL: a form of
// the code, the verifier, the issued client, and the attempt's redirect and
// resource, with no client secret. A refusal is said by its error and its
// description, every value the exchange sent or the answer could hold
// scrubbed; invalid_grant says to run the command again.
func (c Client) Exchange(ctx context.Context, a Attempt, ans Answer) (Tokens, error) {
	form := url.Values{
		"grant_type": {"authorization_code"}, "client_id": {ans.ClientID}, "code": {ans.Code},
		"code_verifier": {a.Verifier}, "redirect_uri": {a.Redirect()}, "resource": {Resource},
	}
	var got struct {
		Access    string          `json:"access_token"`
		Refresh   string          `json:"refresh_token"`
		ID        string          `json:"id_token"`
		Scope     string          `json:"scope"`
		ExpiresIn int             `json:"expires_in"`
		Earliest  json.RawMessage `json:"earliest_refresh_at"`
	}
	status, raw, err := c.post(ctx, TokenURL, form)
	secrets := []string{ans.Code, a.Verifier}
	switch {
	case err != nil:
		return Tokens{}, fmt.Errorf("the code's exchange at %s failed: %s", TokenURL, Scrub(err.Error(), secrets...))
	case status != http.StatusOK:
		return Tokens{}, refusal("the code's exchange", status, raw, secrets, "; the code is spent or stale: run the command again")
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Access == "" || got.Refresh == "" || got.ID == "" {
		return Tokens{}, errors.New("the code's exchange answered no access, refresh, and ID token: nothing was kept; run the command again")
	}
	t := Tokens{Access: got.Access, Refresh: got.Refresh, ID: got.ID, Scope: got.Scope, ExpiresIn: got.ExpiresIn}
	t.EarliestRefresh = moment(got.Earliest)
	return t, nil
}

// moment is a time an answer gives as seconds since the epoch or as RFC
// 3339, zero for neither.
func moment(raw json.RawMessage) time.Time {
	var secs float64
	if json.Unmarshal(raw, &secs) == nil && secs > 0 {
		return time.Unix(int64(secs), 0).UTC()
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if at, err := time.Parse(time.RFC3339, text); err == nil {
			return at.UTC()
		}
	}
	return time.Time{}
}

// refusal is an answer of OpenAI's other than 200 in words: its error and
// its description, scrubbed of secrets and of anything shaped as a token,
// and again where the error is invalid_grant. The error may be any JSON
// value, said as its text where it is a string and as its JSON, cut short,
// where it is not.
func refusal(what string, status int, raw []byte, secrets []string, again string) error {
	code, said := refusalSaid(what, status, raw, secrets)
	if code == "invalid_grant" {
		said += again
	}
	return errors.New(said)
}

// refusalSaid is refusal's words and the answer's error where it is a
// string.
func refusalSaid(what string, status int, raw []byte, secrets []string) (code, said string) {
	var e struct {
		Error       json.RawMessage `json:"error"`
		Description json.RawMessage `json:"error_description"`
	}
	_ = json.Unmarshal(raw, &e)
	text := func(v json.RawMessage) string {
		var s string
		if len(v) == 0 || string(v) == "null" {
			return ""
		}
		if json.Unmarshal(v, &s) == nil {
			return s
		}
		if s = string(v); len(s) > 200 {
			s = s[:200] + "..."
		}
		return s
	}
	var c string
	_ = json.Unmarshal(e.Error, &c)
	said = fmt.Sprintf("%s was refused, HTTP %d", what, status)
	if v := text(e.Error); v != "" {
		said += ": " + Scrub(v, secrets...)
	}
	if v := text(e.Description); v != "" {
		said += " (" + Scrub(v, secrets...) + ")"
	}
	return c, said
}

// ErrSignInDead is a renewal OpenAI answered invalid_grant: the refresh token
// is revoked, spent, or past its life, and only a fresh sign-in mends it.
var ErrSignInDead = errors.New("OpenAI answered invalid_grant: the sign-in is no longer valid, and only a fresh sign-in mends it")

// ErrNotAnswered is a renewal OpenAI did not answer: the wait for it ran
// out, the network failed it every time, or OpenAI answered 429 or a 5xx.
// It passes with time, and is tried again on a growing wait.
var ErrNotAnswered = errors.New("OpenAI did not answer the sign-in's renewal")

// Refresh renews a sign-in at TokenURL: a form of grant_type refresh_token,
// the issued client, the refresh token, and the resource. The answer always
// carries a new access token; its refresh token, ID token, and scope are
// empty where it gives none, so that the caller keeps its own, and its life
// and earliest renewal are read as the exchange reads them. A network failure
// or a 5xx is tried again as a revocation is (tried); invalid_grant is
// ErrSignInDead; a wait that ran out, a network failure every time, a 429,
// and a 5xx are ErrNotAnswered; any other refusal is said with its error and
// description, scrubbed. No error holds a token.
func (c Client) Refresh(ctx context.Context, clientID, refresh string) (Tokens, error) {
	form := url.Values{"grant_type": {"refresh_token"}, "client_id": {clientID}, "refresh_token": {refresh}, "resource": {Resource}}
	secrets := []string{refresh}
	status, raw, err := c.tried(ctx, TokenURL, form)
	switch {
	case err != nil && ctx.Err() != nil:
		return Tokens{}, fmt.Errorf("%w: %w", ErrNotAnswered, err)
	case err != nil:
		return Tokens{}, fmt.Errorf("the sign-in's renewal at %s failed four times: %s: %w", TokenURL, Scrub(err.Error(), secrets...), ErrNotAnswered)
	case status != http.StatusOK:
		code, said := refusalSaid("the sign-in's renewal", status, raw, secrets)
		switch {
		case code == "invalid_grant":
			return Tokens{}, fmt.Errorf("%s: %w", said, ErrSignInDead)
		case status == http.StatusTooManyRequests || status >= 500:
			return Tokens{}, fmt.Errorf("%s: %w", said, ErrNotAnswered)
		}
		return Tokens{}, errors.New(said)
	}
	var got struct {
		Access    string          `json:"access_token"`
		Refresh   string          `json:"refresh_token"`
		ID        string          `json:"id_token"`
		Scope     string          `json:"scope"`
		ExpiresIn int             `json:"expires_in"`
		Earliest  json.RawMessage `json:"earliest_refresh_at"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Access == "" {
		return Tokens{}, errors.New("the sign-in's renewal answered no access token, so nothing was kept")
	}
	return Tokens{Access: got.Access, Refresh: got.Refresh, ID: got.ID, Scope: got.Scope, ExpiresIn: got.ExpiresIn, EarliestRefresh: moment(got.Earliest)}, nil
}

// tried posts form to address, and tries again three times, after one, two,
// and four seconds (Pause), where OpenAI is not reached or answers a 5xx: the
// last answer, or the last failure.
func (c Client) tried(ctx context.Context, address string, form url.Values) (int, []byte, error) {
	pause := c.Pause
	if pause == nil {
		pause = sleep
	}
	wait := time.Second
	for try := 1; ; try++ {
		status, raw, err := c.post(ctx, address, form)
		if try == 4 || err == nil && status < 500 {
			return status, raw, err
		}
		if err := pause(ctx, wait); err != nil {
			return 0, nil, err
		}
		wait *= 2
	}
}

// tokenShaped is what may be a token in text: a JWT's three parts, or a
// long run of a token's characters with no slash, which leaves an address.
var tokenShaped = regexp.MustCompile(`[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*|[A-Za-z0-9_~.+=-]{40,}`)

// Scrub is s with each of secrets, and anything shaped as a token, taken
// out, so that no message says one.
func Scrub(s string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[removed]")
		}
	}
	return tokenShaped.ReplaceAllString(s, "[removed]")
}

// post sends form to address and reads the answer, bounded.
func (c Client) post(ctx context.Context, address string, form url.Values) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	return c.do(req)
}

// do sends req and reads its answer, bounded.
func (c Client) do(req *http.Request) (int, []byte, error) {
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	return resp.StatusCode, raw, err
}

// get reads the JSON at address into v.
func (c Client) get(ctx context.Context, address string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	status, raw, err := c.do(req)
	switch {
	case err != nil:
		return err
	case status != http.StatusOK:
		return fmt.Errorf("HTTP %d", status)
	}
	return json.Unmarshal(raw, v)
}

// Discovery is what saasy takes of OpenAI's discovery document: where its
// keys are, and its revocation endpoint.
type Discovery struct {
	JWKS       string `json:"jwks_uri"`
	Revocation string `json:"revocation_endpoint"`
}

// Discover reads the discovery document at DiscoveryURL; its keys' address
// must be https.
func (c Client) Discover(ctx context.Context) (Discovery, error) {
	var d Discovery
	if err := c.get(ctx, DiscoveryURL, &d); err != nil {
		return d, fmt.Errorf("OpenAI's discovery document %s could not be read: %v", DiscoveryURL, err)
	}
	if !strings.HasPrefix(d.JWKS, "https://") {
		return d, fmt.Errorf("OpenAI's discovery document %s names no keys at an https address", DiscoveryURL)
	}
	return d, nil
}

// Revoke revokes the refresh token at the discovery document's revocation
// endpoint, which must be under Issuer, else nothing is sent: a form of the
// token, its hint, and the issued client. A 200 is success, a token already
// invalid among it; a network failure or a 5xx is tried again three times,
// after one, two, and four seconds; anything else is said. No error holds the
// token.
func (c Client) Revoke(ctx context.Context, d Discovery, refresh, clientID string) error {
	if !strings.HasPrefix(d.Revocation, Issuer+"/") {
		return fmt.Errorf("OpenAI's discovery document names the revocation endpoint %q, which is not under %s/, so the token was not sent there", Scrub(d.Revocation, refresh), Issuer)
	}
	form := url.Values{"token": {refresh}, "token_type_hint": {"refresh_token"}, "client_id": {clientID}}
	status, raw, err := c.tried(ctx, d.Revocation, form)
	switch {
	case err != nil && ctx.Err() != nil:
		return err
	case err != nil:
		return fmt.Errorf("the revocation at %s failed four times: %s", d.Revocation, Scrub(err.Error(), refresh))
	case status == http.StatusOK:
		return nil
	case status < 500:
		return refusal("the revocation", status, raw, []string{refresh}, "")
	}
	return refusal("the revocation, tried four times,", status, raw, []string{refresh}, "")
}

// sleep waits d, or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
