package chatgpt

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// clientOf is a Client of the fake, its pauses counted and never waited.
func clientOf(f *testutil.FakeOpenAI, paused *[]time.Duration) Client {
	return Client{HTTP: f.HTTP(), Pause: func(_ context.Context, d time.Duration) error { *paused = append(*paused, d); return nil }}
}

// The authorization's address: every value percent-encoded, a space as %20;
// a fresh state, nonce, and verifier of 32 bytes per attempt, the challenge
// the verifier's SHA-256 in base64url with no padding; the redirect on
// 127.0.0.1 and the port at /auth/callback; a first sign-in registering
// through dynamic_agent_client under Saasyville, and a later one sending its
// issued client, its ID token and email, and prompt=consent where its grant
// lacked the plan's usage, with no agent_name_hint.
func TestTheAuthorizationAsksAsTheAppDoes(t *testing.T) {
	a, b := NewAttempt(1456), NewAttempt(1999)
	if a.State == b.State || a.Nonce == b.Nonce || a.Verifier == b.Verifier || len(a.Verifier) != 43 || strings.Contains(a.Verifier, "=") {
		t.Errorf("two attempts' values: %+v, %+v", a, b)
	}
	first := a.AuthorizeURL("urn:uuid:0e8b6a52-7c1d-4f3e-9a2b-5c6d7e8f9a0b", Earlier{})
	raw, query, _ := strings.Cut(first, "?")
	sum := sha256.Sum256([]byte(a.Verifier))
	want := "response_type=code&client_id=dynamic_agent_client&agent_name_hint=Saasyville&redirect_uri=http%3A%2F%2F127.0.0.1%3A1456%2Fauth%2Fcallback" +
		"&scope=openid%20profile%20email%20offline_access%20resource.invoke%20chatgpt.tokens.use.direct&resource=https%3A%2F%2Fapi.openai.com%2Fv1" +
		"&state=" + a.State + "&nonce=" + a.Nonce + "&code_challenge=" + base64.RawURLEncoding.EncodeToString(sum[:]) + "&code_challenge_method=S256" +
		"&ext_agent_host_id=urn%3Auuid%3A0e8b6a52-7c1d-4f3e-9a2b-5c6d7e8f9a0b"
	if raw != "https://auth.openai.com/api/accounts/authorize" || query != want {
		t.Errorf("a first sign-in's address:\n%s\nwant\n%s?%s", first, AuthorizeURL, want)
	}
	later, _ := url.Parse(b.AuthorizeURL("urn:uuid:x", Earlier{ClientID: "oaiapp_1", IDToken: "an.id.token", Email: "a+b@example.com", AskConsent: true}))
	q := later.Query()
	if q.Get("client_id") != "oaiapp_1" || q.Has("agent_name_hint") || q.Get("id_token_hint") != "an.id.token" || q.Get("login_hint") != "a+b@example.com" || q.Get("prompt") != "consent" || q.Get("redirect_uri") != "http://127.0.0.1:1999/auth/callback" || !strings.Contains(later.RawQuery, "login_hint=a%2Bb%40example.com") {
		t.Errorf("a later sign-in's address: %s", later)
	}
	if q := must(url.Parse(b.AuthorizeURL("h", Earlier{ClientID: "oaiapp_1"}))).Query(); q.Has("prompt") || q.Has("id_token_hint") || q.Has("login_hint") {
		t.Errorf("a later sign-in with nothing to send of the earlier: %v", q)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// The browser's answer is taken only as this sign-in's own: its state must
// match, an error stops with its words, a first sign-in's must carry the
// client OpenAI issued, never dynamic_agent_client, and a later one's may
// leave the client out, the recorded one taken, but names no other.
func TestAnAnswerIsTakenAsThisSignInsOwnAlone(t *testing.T) {
	a := NewAttempt(DefaultPort)
	answer := func(edit func(url.Values)) url.Values {
		q := url.Values{"code": {"a-code"}, "state": {a.State}, "client_id": {"oaiapp_issued"}, "scope": {Scope}}
		if edit != nil {
			edit(q)
		}
		return q
	}
	for _, c := range []struct {
		what, recorded string
		edit           func(url.Values)
		says           string
	}{
		{"another state", "", func(q url.Values) { q.Set("state", "another") }, "does not carry this sign-in's state"},
		{"an error", "", func(q url.Values) {
			q.Del("code")
			q.Set("error", "access_denied")
			q.Set("error_description", "The person said no")
		}, "OpenAI answered the sign-in with access_denied: The person said no"},
		{"no code", "", func(q url.Values) { q.Del("code") }, "carries no code"},
		{"a first with no client", "", func(q url.Values) { q.Del("client_id") }, "its registration is incomplete"},
		{"a first with the dynamic client", "", func(q url.Values) { q.Set("client_id", DynamicClient) }, "its registration is incomplete"},
		{"a later naming another client", "oaiapp_recorded", nil, "names the client oaiapp_issued, and the account's is oaiapp_recorded"},
	} {
		if _, err := a.Take(answer(c.edit), c.recorded); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", c.what, err)
		}
	}
	if ans, err := a.Take(answer(nil), ""); err != nil || ans != (Answer{"a-code", "oaiapp_issued", Scope}) {
		t.Errorf("a first sign-in's answer: %+v, %v", ans, err)
	}
	if ans, err := a.Take(answer(func(q url.Values) { q.Del("client_id") }), "oaiapp_recorded"); err != nil || ans.ClientID != "oaiapp_recorded" {
		t.Errorf("a later sign-in's answer with no client: %+v, %v", ans, err)
	}
}

// The exchange sends its form, with no client secret, and takes the three
// tokens, the scope, and the times; a refusal is said by its error and its
// description, the code, the verifier, and anything shaped as a token taken
// out, invalid_grant saying to run the command again.
func TestTheExchangeSendsItsFormAndSaysARefusalScrubbed(t *testing.T) {
	f := testutil.NewFakeOpenAI(t)
	c := clientOf(f, &[]time.Duration{})
	a := NewAttempt(1999)
	ans := Answer{Code: "the-code-" + testutil.Mark, ClientID: f.Client}
	got, err := c.Exchange(t.Context(), a, ans)
	access, refresh := testutil.Tokens(1)
	if err != nil || got.Access != access || got.Refresh != refresh || got.ID == "" || !PlanUsage(got.Scope) || got.ExpiresIn != 3600 || got.EarliestRefresh.IsZero() {
		t.Fatalf("the exchange: %v, %v", got.Access == access, err)
	}
	form := f.Forms("/api/accounts/oauth/token")[0]
	want := url.Values{"grant_type": {"authorization_code"}, "client_id": {f.Client}, "code": {ans.Code}, "code_verifier": {a.Verifier}, "redirect_uri": {"http://127.0.0.1:1999/auth/callback"}, "resource": {Resource}}
	if form.Encode() != want.Encode() {
		t.Errorf("the exchange's form: %v", form)
	}
	if said := fmt.Sprintf("%v %+v %#v %s", got, got, got, got); strings.Contains(said, testutil.Mark) {
		t.Errorf("the tokens print: %s", said)
	}
	f.Edit(func(f *testutil.FakeOpenAI) {
		f.TokenStatus, f.TokenBody = http.StatusBadRequest, `{"error":"invalid_grant","error_description":"the code `+ans.Code+` for `+a.Verifier+` is spent; eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.c2lnbmF0dXJl"}`
	})
	_, err = c.Exchange(t.Context(), a, ans)
	if err == nil || !strings.Contains(err.Error(), "the code's exchange was refused, HTTP 400: invalid_grant (the code [removed] for [removed] is spent; [removed]); the code is spent or stale: run the command again") || strings.Contains(err.Error(), testutil.Mark) {
		t.Errorf("a refused exchange: %v", err)
	}
}

// The ID token is checked against the keys the discovery document names: a
// good one's identity taken; a signature of another key, another issuer,
// another audience, an expiry past, another nonce, and another algorithm
// each refused, saying which.
func TestAnIDTokenIsCheckedAgainstOpenAIsKeys(t *testing.T) {
	f := testutil.NewFakeOpenAI(t)
	c := clientOf(f, &[]time.Duration{})
	d, err := c.Discover(t.Context())
	if err != nil || d.JWKS != "https://auth.openai.com/.well-known/jwks.json" || d.Revocation != f.Revocation {
		t.Fatalf("the discovery document: %+v, %v", d, err)
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f.Edit(func(f *testutil.FakeOpenAI) { f.Nonce = "the-nonce" })
	for _, row := range []struct {
		what string
		edit func(*testutil.FakeOpenAI)
		says string
	}{
		{"a good one", nil, ""},
		{"another key's signature", func(f *testutil.FakeOpenAI) { f.SignWith = other }, "signature is not one of OpenAI's keys"},
		{"another issuer", func(f *testutil.FakeOpenAI) {
			f.Claims = func(c map[string]any) { c["iss"] = "https://auth.example.com" }
		}, `issuer is "https://auth.example.com", not https://auth.openai.com`},
		{"another audience", func(f *testutil.FakeOpenAI) {
			f.Claims = func(c map[string]any) { c["aud"] = []string{"oaiapp_another"} }
		}, "audience is not the client issued"},
		{"an expiry past", func(f *testutil.FakeOpenAI) {
			f.Claims = func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() }
		}, "the ID token expired at"},
		{"another nonce", func(f *testutil.FakeOpenAI) { f.Nonce = "another" }, "nonce is not this sign-in's"},
	} {
		f.Edit(func(f *testutil.FakeOpenAI) { f.SignWith, f.Claims, f.Nonce = nil, nil, "the-nonce" })
		if row.edit != nil {
			f.Edit(row.edit)
		}
		got, err := c.Exchange(t.Context(), NewAttempt(1456), Answer{Code: "c", ClientID: f.Client})
		if err != nil {
			t.Fatal(err)
		}
		id, err := c.Verify(t.Context(), d, got.ID, f.Client, "the-nonce", time.Now())
		if row.says == "" && (err != nil || id != (Identity{"sub-1", "person@example.com"})) || row.says != "" && (err == nil || !strings.Contains(err.Error(), row.says)) {
			t.Errorf("%s: %+v, %v", row.what, id, err)
		}
	}
	none := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`)) + "." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"x"}`)) + "."
	if _, err := c.Verify(t.Context(), d, none, f.Client, "the-nonce", time.Now()); err == nil || !strings.Contains(err.Error(), `signed with "none", and saasy checks RS256 alone`) {
		t.Errorf("an unsigned token: %v", err)
	}
}

// A revocation is sent to the discovery document's endpoint only under
// https://auth.openai.com/, else nothing is sent; its form is the token, its
// hint, and the issued client; a 200 is success; a 5xx is tried again three
// times after growing waits, then said; a 4xx is said at once; no error
// holds the token.
func TestARevocationIsSentUnderOpenAIsIssuerAlone(t *testing.T) {
	f := testutil.NewFakeOpenAI(t)
	var paused []time.Duration
	c := clientOf(f, &paused)
	_, refresh := testutil.Tokens(1)
	if err := c.Revoke(t.Context(), Discovery{Revocation: "https://auth.openai.com.example.com/oauth/revoke"}, refresh, f.Client); err == nil || !strings.Contains(err.Error(), "which is not under https://auth.openai.com/, so the token was not sent there") || len(f.Asked()) != 0 {
		t.Errorf("an endpoint elsewhere: %v, %d sent", err, len(f.Asked()))
	}
	d := Discovery{Revocation: f.Revocation}
	if err := c.Revoke(t.Context(), d, refresh, f.Client); err != nil || f.Forms("/oauth/revoke")[0].Encode() != (url.Values{"token": {refresh}, "token_type_hint": {"refresh_token"}, "client_id": {f.Client}}).Encode() {
		t.Errorf("a revocation: %v, %v", err, f.Forms("/oauth/revoke"))
	}
	f.Edit(func(f *testutil.FakeOpenAI) { f.RevokeStatus = []int{503, 502, 500, 503} })
	if err := c.Revoke(t.Context(), d, refresh, f.Client); err == nil || !strings.Contains(err.Error(), "the revocation, tried four times, was refused, HTTP 503") || len(f.Forms("/oauth/revoke")) != 5 || len(paused) != 3 || paused[0] != time.Second || paused[2] != 4*time.Second {
		t.Errorf("a revocation OpenAI fails: %v, %d sent, paused %v", err, len(f.Forms("/oauth/revoke")), paused)
	}
	f.Edit(func(f *testutil.FakeOpenAI) { f.RevokeStatus = []int{503, 200} })
	if err := c.Revoke(t.Context(), d, refresh, f.Client); err != nil {
		t.Errorf("a revocation tried again: %v", err)
	}
	f.Edit(func(f *testutil.FakeOpenAI) { f.RevokeStatus = []int{401} })
	if err := c.Revoke(t.Context(), d, refresh, f.Client); err == nil || !strings.Contains(err.Error(), "the revocation was refused, HTTP 401") || strings.Contains(err.Error(), testutil.Mark) {
		t.Errorf("a refused revocation: %v", err)
	}
	f.Unplug()
	c.HTTP = f.HTTP()
	if err := c.Revoke(t.Context(), d, refresh, f.Client); err == nil || !strings.Contains(err.Error(), "failed four times") || strings.Contains(err.Error(), testutil.Mark) {
		t.Errorf("a revocation with OpenAI out of reach: %v", err)
	}
}

// The answer comes from the browser, a GET of /auth/callback on the
// listener, which is shown the page sending it back to the terminal, or from
// a line pasted at the terminal, an address of the redirect alone, any other
// line said and passed over; the first is taken; and the wait ends after its
// bound, saying so.
func TestTheAnswerComesFromTheBrowserOrAPasteTheFirstTaken(t *testing.T) {
	a := NewAttempt(1456)
	browse := func(ln *testutil.PipeListener, path string) (int, string) {
		resp, err := (&http.Client{Transport: &http.Transport{DialContext: ln.Dial}}).Get("http://127.0.0.1:1456" + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	ln, lines := testutil.NewPipeListener(), make(chan string)
	var ignored []string
	done := make(chan url.Values)
	go func() {
		q, _ := a.Wait(t.Context(), ln, lines, func(s string) { ignored = append(ignored, s) })
		done <- q
	}()
	lines <- "not an address"
	lines <- "http://localhost:1456/auth/callback?code=pasted"
	if status, _ := browse(ln, "/elsewhere?code=x"); status != http.StatusNotFound {
		t.Errorf("another path: %d", status)
	}
	if status, body := browse(ln, "/auth/callback?code=browser&state="+a.State); status != http.StatusOK || !strings.Contains(body, "Go back to the terminal") {
		t.Errorf("the browser's answer: %d %s", status, body)
	}
	if q := <-done; q.Get("code") != "browser" || len(ignored) != 2 || strings.Contains(strings.Join(ignored, ""), "pasted") || !strings.Contains(ignored[0], "is not the address of the sign-in's answer, http://127.0.0.1:1456/auth/callback?…, so it is not taken") {
		t.Errorf("the browser's answer taken: %v, said %q", q, ignored)
	}

	ln = testutil.NewPipeListener()
	go func() {
		q, _ := a.Wait(t.Context(), ln, lines, func(string) {})
		done <- q
	}()
	lines <- "  http://127.0.0.1:1456/auth/callback?code=pasted&state=" + a.State + "  "
	if q := <-done; q.Get("code") != "pasted" {
		t.Errorf("the pasted answer: %v", q)
	}
	if _, err := ln.Dial(t.Context(), "", ""); err == nil {
		t.Error("the browser's listener is open after the pasted answer was taken")
	}

	defer func(was time.Duration) { WaitBound = was }(WaitBound)
	WaitBound = 10 * time.Millisecond
	if _, err := a.Wait(t.Context(), testutil.NewPipeListener(), nil, func(string) {}); err == nil || !strings.Contains(err.Error(), "no answer of the sign-in came in 10ms, so nothing was signed in") {
		t.Errorf("no answer: %v", err)
	}
}

// A sign-in's wait ends after 15 minutes with no answer, and its reminder of
// the paste way comes after two, as `saasy login chatgpt` is built, apart
// from the timers the login's rows shorten.
func TestASignInsWaitEndsAfterFifteenMinutesAndRemindsAfterTwo(t *testing.T) {
	if WaitBound != 15*time.Minute || RemindAfter != 2*time.Minute {
		t.Errorf("the sign-in's wait %s and its reminder %s", WaitBound, RemindAfter)
	}
}

// A renewal sends its form of the refresh token, the issued client, and the
// resource; takes the new access token, its life, and its earliest renewal,
// and leaves empty what the answer did not give; tries a 5xx again as a
// revocation does; says an error that is not a string by its JSON, scrubbed;
// and makes invalid_grant ErrSignInDead.
func TestARenewalSendsItsFormAndLeavesWhatIsNotGiven(t *testing.T) {
	f := testutil.NewFakeOpenAI(t)
	var paused []time.Duration
	c := clientOf(f, &paused)
	_, kept := testutil.Tokens(9)
	got, err := c.Refresh(t.Context(), f.Client, kept)
	access, refresh := testutil.Tokens(1)
	if err != nil || got.Access != access || got.Refresh != refresh || got.ID == "" || got.ExpiresIn != 3600 || got.EarliestRefresh.IsZero() {
		t.Fatalf("a renewal: %v", err)
	}
	form := f.Forms("/api/accounts/oauth/token")[0]
	if want := (url.Values{"grant_type": {"refresh_token"}, "client_id": {f.Client}, "refresh_token": {kept}, "resource": {Resource}}); form.Encode() != want.Encode() {
		t.Errorf("the renewal's form: %v", form)
	}
	f.Edit(func(f *testutil.FakeOpenAI) { f.AccessOnly, f.TokenFails = true, []int{503, 502} })
	got, err = c.Refresh(t.Context(), f.Client, kept)
	if access, _ := testutil.Tokens(2); err != nil || got.Access != access || got.Refresh != "" || got.ID != "" || got.Scope != "" || len(paused) != 2 || paused[1] != 2*time.Second {
		t.Errorf("a renewal answering its access token alone after two 5xx: %v, paused %v", err, paused)
	}
	f.Edit(func(f *testutil.FakeOpenAI) {
		f.TokenStatus, f.TokenBody = http.StatusBadRequest, `{"error":{"code":"bad","token":"`+kept+`"},"error_description":"see `+kept+`"}`
	})
	_, err = c.Refresh(t.Context(), f.Client, kept)
	if err == nil || errors.Is(err, ErrSignInDead) || !strings.Contains(err.Error(), `the sign-in's renewal was refused, HTTP 400: {"code":"bad","token":"[removed]"} (see [removed])`) || strings.Contains(err.Error(), testutil.Mark) {
		t.Errorf("a refusal whose error is an object: %v", err)
	}
	f.Edit(func(f *testutil.FakeOpenAI) {
		f.TokenBody = `{"error":"invalid_grant","error_description":"The refresh token has been invalidated. A fresh sign-in is required."}`
	})
	if _, err = c.Refresh(t.Context(), f.Client, kept); !errors.Is(err, ErrSignInDead) || !strings.Contains(err.Error(), "invalid_grant (The refresh token has been invalidated. A fresh sign-in is required.)") {
		t.Errorf("invalid_grant: %v", err)
	}
}

// A renewal's ends are told by their types, never their words: OpenAI's
// refusal of the grant is ErrSignInDead; a 429, a 5xx through its tries, and
// a wait that ran out are ErrNotAnswered; any other refusal is neither.
func TestARenewalsEndsAreToldByTheirTypes(t *testing.T) {
	f := testutil.NewFakeOpenAI(t)
	var paused []time.Duration
	c := clientOf(f, &paused)
	_, kept := testutil.Tokens(9)
	for _, row := range []struct {
		status      int
		body        string
		fails       []int
		dead, unans bool
	}{
		{status: http.StatusTooManyRequests, body: `{"error":"rate_limited"}`, unans: true},
		{fails: []int{503, 502, 500, 504}, unans: true},
		{status: http.StatusBadRequest, body: `{"error":"invalid_request"}`},
		{status: http.StatusBadRequest, body: `{"error":"invalid_grant"}`, dead: true},
	} {
		f.Edit(func(f *testutil.FakeOpenAI) {
			f.TokenStatus, f.TokenBody, f.TokenFails = row.status, row.body, row.fails
		})
		_, err := c.Refresh(t.Context(), f.Client, kept)
		if err == nil || errors.Is(err, ErrSignInDead) != row.dead || errors.Is(err, ErrNotAnswered) != row.unans {
			t.Errorf("%d %s %v: %v", row.status, row.body, row.fails, err)
		}
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Refresh(gone, f.Client, kept); !errors.Is(err, ErrNotAnswered) || !errors.Is(err, context.Canceled) {
		t.Errorf("a renewal whose wait ran out: %v", err)
	}
}

// The sign-in's own values, its attempt (the verifier among them), its
// answer (the code), and what it sends of the earlier sign-in (the ID
// token), print as their names alone, whatever the verb.
func TestTheSignInsOwnValuesPrintAsTheirNames(t *testing.T) {
	a := NewAttempt(DefaultPort)
	ans := Answer{Code: "a-code-" + testutil.Mark, ClientID: "oaiapp_1"}
	e := Earlier{ClientID: "oaiapp_1", IDToken: "an.id-token." + testutil.Mark}
	for _, v := range []any{a, ans, e, &a, &ans, &e} {
		said := fmt.Sprintf("%v %+v %#v %s %q %x", v, v, v, v, v, v)
		if strings.Contains(said, testutil.Mark) || strings.Contains(said, a.Verifier) || strings.Contains(said, a.State) {
			t.Errorf("%T prints a value: %s", v, said)
		}
	}
}
