package codehost

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
)

const testClientID = "Iv23liTestClient0001"

// appKey is the App's key, made once by the tests.
var appKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

// appWorld is GitHub as the App sees it, played by a test host: GET /app, the
// App's installation on saasyville/example, its token endpoint, and the
// repository itself. Every call with a JSON Web Token has the token checked
// against the key the test made and the test's clock, and every token it mints
// runs an hour by that clock. answers puts a recorded answer in place of an
// endpoint's own, by path; unauthorized answers a path 401 so many times
// before its answer; length, when set, is the length of every token it mints;
// hold, when set, holds each mint's answer until it is closed. The App's waits
// before it asks again move the test's clock and are kept in waited, so that
// no test sleeps them.
type appWorld struct {
	t            *testing.T
	mu           sync.Mutex
	now          time.Time
	minted       []string
	answers      map[string]string
	unauthorized map[string]int
	waited       []time.Duration
	length       int
	hold         chan struct{}
	// granted, when set, is what the installation holds: its lookup answers
	// with it, and its token endpoint refuses a token asked with more, 422,
	// as GitHub does.
	granted map[string]string
}

func newAppWorld(t *testing.T) (*GitHub, *appWorld, *testHost) {
	t.Helper()
	return newAppWorldAs(t, buildersApp)
}

// newAppWorldAs is newAppWorld with the App of role r.
func newAppWorldAs(t *testing.T, r role) (*GitHub, *appWorld, *testHost) {
	t.Helper()
	w := &appWorld{t: t, now: time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC), answers: map[string]string{}, unauthorized: map[string]int{}}
	h := newTestHost(t, w.serve)
	key := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(appKey())})
	app, err := newAppAs(r, testClientID, runner.Secret(key))
	if err != nil {
		t.Fatal(err)
	}
	app.now = w.clock
	app.pause = func(_ context.Context, d time.Duration) error {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.waited = append(w.waited, d)
		w.now = w.now.Add(d)
		return nil
	}
	return &GitHub{Client: h.client(t), App: app}, w, h
}

func (w *appWorld) clock() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}

func (w *appWorld) advance(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(d)
}

func (w *appWorld) tokens() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.minted...)
}

func (w *appWorld) serve(rw http.ResponseWriter, r *http.Request) {
	path := r.URL.EscapedPath()
	if strings.HasPrefix(path, "/app") || strings.HasSuffix(path, "/installation") {
		w.checkJWT(r)
	}
	w.mu.Lock()
	recorded, ok := w.answers[path]
	if n := w.unauthorized[path]; n > 0 {
		w.unauthorized[path] = n - 1
		recorded, ok = "HTTP/2.0 401 Unauthorized\r\n\r\n"+`{"message":"Bad credentials"}`, true
	}
	hold, granted := w.hold, w.granted
	w.mu.Unlock()
	if hold != nil && path == "/app/installations/42/access_tokens" {
		<-hold
	}
	if ok {
		replay(w.t, rw, recorded)
		return
	}
	if granted != nil {
		switch path {
		case "/repos/saasyville/example/installation":
			holds, _ := json.Marshal(granted)
			replay(w.t, rw, "HTTP/2.0 200 OK\r\n\r\n"+`{"id":42,"permissions":`+string(holds)+`}`)
			return
		case "/app/installations/42/access_tokens":
			var asked struct {
				Permissions map[string]string `json:"permissions"`
			}
			rank := map[string]int{"read": 1, "write": 2}
			body, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(body, &asked); err != nil || len(asked.Permissions) == 0 {
				w.t.Errorf("a token asked with no permissions: %s", body)
			}
			for name, level := range asked.Permissions {
				if rank[granted[name]] < rank[level] {
					replay(w.t, rw, "HTTP/2.0 422 Unprocessable Entity\r\n\r\n"+`{"message":"The permissions requested are not granted to this installation."}`)
					return
				}
			}
		}
	}
	switch path {
	case "/app":
		replay(w.t, rw, "HTTP/2.0 200 OK\r\n\r\n"+`{"id":7,"slug":"example-test","client_id":"`+testClientID+`"}`)
	case "/repos/saasyville/example/installation":
		replay(w.t, rw, "HTTP/2.0 200 OK\r\n\r\n"+`{"id":42,"permissions":{"contents":"write","metadata":"read","pull_requests":"write"}}`)
	case "/app/installations/42/access_tokens":
		w.mu.Lock()
		const fill = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
		n := fmt.Sprintf("%02d", len(w.minted)+1)
		token := "ghs_mintedForExampleAlone"
		for i := 0; len(token)+len(n) < w.length; i++ {
			token += fill[i%len(fill) : i%len(fill)+1]
		}
		token += n
		w.minted = append(w.minted, token)
		expires := w.now.Add(time.Hour).Format(time.RFC3339)
		w.mu.Unlock()
		replay(w.t, rw, "HTTP/2.0 201 Created\r\n\r\n"+`{"token":"`+token+`","expires_at":"`+expires+`","repository_selection":"selected"}`)
	case "/repos/saasyville/example":
		replay(w.t, rw, "HTTP/2.0 200 OK\r\n\r\n"+`{"full_name":"saasyville/example"}`)
	case "/users/example-test%5Bbot%5D":
		replay(w.t, rw, "HTTP/2.0 200 OK\r\n\r\n"+`{"login":"example-test[bot]","id":4242,"type":"Bot","site_admin":false}`)
	default:
		replay(w.t, rw, "HTTP/2.0 404 Not Found\r\n\r\n"+`{"message":"Not Found"}`)
	}
}

// checkJWT holds a request's bearer token to what GitHub takes from an App:
// RS256 by the App's key, iss its client ID, iat thirty seconds back by the
// test's clock and exp ten minutes after iat, so that a clock a few seconds
// ahead of GitHub's does not put exp past GitHub's ten minutes.
func (w *appWorld) checkJWT(r *http.Request) {
	jwt, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	parts := strings.Split(jwt, ".")
	if !ok || len(parts) != 3 {
		w.t.Errorf("%s %s carried no JSON Web Token", r.Method, r.URL.Path)
		return
	}
	header, _ := base64.RawURLEncoding.DecodeString(parts[0])
	payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&appKey().PublicKey, crypto.SHA256, sum[:], sig); err != nil || string(header) != `{"alg":"RS256","typ":"JWT"}` {
		w.t.Errorf("%s %s: the JSON Web Token's header is %s, and its signature by the App's key: %v", r.Method, r.URL.Path, header, err)
	}
	var claims map[string]any
	now := w.clock()
	want := map[string]any{"iss": testClientID, "iat": float64(now.Add(-30 * time.Second).Unix()), "exp": float64(now.Add(9*time.Minute + 30*time.Second).Unix())}
	if err := json.Unmarshal(payload, &claims); err != nil || !reflect.DeepEqual(claims, want) {
		w.t.Errorf("%s %s: the JSON Web Token claims %s, want %v", r.Method, r.URL.Path, payload, want)
	}
}

// The App's identity is its bot, asked of GET /app once; its credential is an
// installation token minted for the one repository and the three permissions,
// asked for with a JSON Web Token the App's key signs, and it is what the
// calls after it carry, to the API and in git's header. A token is held to a
// shortest length and no longest, and to no prefix: GitHub has announced
// installation tokens of about 520 characters, and one that long is carried
// whole.
func TestAnInstallationTokenIsMintedForTheRepositoryAlone(t *testing.T) {
	for _, c := range []struct {
		name   string
		length int
	}{
		{"a token as the fixture mints it", 0},
		{"a token of 520 characters", 520},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, w, host := newAppWorld(t)
			w.length = c.length
			for range 2 {
				id, err := g.Identity(t.Context(), hall)
				if err != nil || id != (Identity{Mode: config.IdentityApp, Login: "example-test[bot]"}) {
					t.Fatalf("the App's identity: %+v, %v", id, err)
				}
			}
			cred, err := g.Credential(t.Context(), hall)
			minted := w.tokens()
			if err != nil || len(minted) != 1 || cred.Token.Reveal() != minted[0] || !cred.Expires.Equal(w.clock().Add(time.Hour)) {
				t.Fatalf("the credential: %v, %v, minted %q", cred.Expires, err, minted)
			}
			if c.length > 0 && len(minted[0]) != c.length {
				t.Fatalf("the fixture minted a token of %d characters, want %d", len(minted[0]), c.length)
			}
			if err := g.CheckAccess(t.Context(), hall, cred); err != nil {
				t.Fatal(err)
			}
			var asked []string
			for _, a := range host.asked() {
				asked = append(asked, a.Method+" "+a.Path)
				if a.Path == "/app/installations/42/access_tokens" {
					var body map[string]any
					want := map[string]any{"repositories": []any{"example"}, "permissions": map[string]any{"contents": "write", "pull_requests": "write", "metadata": "read"}}
					if err := json.Unmarshal(a.Body, &body); err != nil || !reflect.DeepEqual(body, want) {
						t.Errorf("the token was asked with %s, want %v and nothing wider", a.Body, want)
					}
				}
				if a.Path == "/repos/saasyville/example" && a.Header.Get("Authorization") != "Bearer "+minted[0] {
					t.Errorf("the repository was asked with %q, want the minted token", a.Header.Get("Authorization"))
				}
			}
			want := []string{"GET /app", "GET /repos/saasyville/example/installation", "GET /repos/saasyville/example/installation", "POST /app/installations/42/access_tokens", "GET /repos/saasyville/example"}
			if !reflect.DeepEqual(asked, want) {
				t.Errorf("the host was asked %q, want %q", asked, want)
			}
			_, header, err := g.GitRemote(hall, cred)
			basic, isBasic := strings.CutPrefix(header.Reveal(), "Authorization: Basic ")
			pair, bad := base64.StdEncoding.DecodeString(basic)
			if err != nil || !isBasic || bad != nil || string(pair) != "x-access-token:"+minted[0] {
				t.Errorf("git's header does not carry the token of %d characters whole: %v, %v", len(minted[0]), err, bad)
			}
		})
	}
}

// The token kept is handed out again until five minutes before its end, and
// a new one minted from then on, so a stage never starts on a token about to
// lapse.
func TestAnInstallationTokenIsMintedAgainBeforeItExpires(t *testing.T) {
	g, w, _ := newAppWorld(t)
	start := w.clock()
	var ends time.Time
	for _, step := range []struct {
		after  time.Duration
		minted int
	}{
		{0, 1},
		{54*time.Minute + 59*time.Second, 1},
		{time.Second, 2},
		{54 * time.Minute, 2},
		{time.Minute, 3},
	} {
		w.advance(step.after)
		before := len(w.tokens())
		cred, err := g.Credential(t.Context(), hall)
		minted := w.tokens()
		if err != nil || len(minted) != step.minted || cred.Token.Reveal() != minted[len(minted)-1] {
			t.Fatalf("at %s: %v; %d minted, want %d and the last of them handed out", w.clock().Sub(start), err, len(minted), step.minted)
		}
		if len(minted) > before {
			ends = w.clock().Add(time.Hour)
		}
		if !cred.Expires.Equal(ends) {
			t.Errorf("at %s: the token runs to %s, want %s", w.clock().Sub(start), cred.Expires, ends)
		}
	}
}

// Ten calls that miss the kept token at once mint once, each waiting for that
// mint and taking its token. The mint's answer is held until the first is
// under way and the others have had time to ask: without the single flight
// each of them mints its own.
func TestOneMintAtATime(t *testing.T) {
	g, w, host := newAppWorld(t)
	if _, err := g.Identity(t.Context(), hall); err != nil {
		t.Fatal(err)
	}
	hold := make(chan struct{})
	w.mu.Lock()
	w.hold = hold
	w.mu.Unlock()
	mints := func() int {
		n := 0
		for _, a := range host.asked() {
			if a.Path == "/app/installations/42/access_tokens" {
				n++
			}
		}
		return n
	}
	tokens, errs := make([]string, 10), make([]error, 10)
	var wg sync.WaitGroup
	for i := range tokens {
		wg.Go(func() {
			cred, err := g.Credential(t.Context(), hall)
			tokens[i], errs[i] = cred.Token.Reveal(), err
		})
	}
	for until := time.Now().Add(10 * time.Second); mints() == 0 && time.Now().Before(until); {
		time.Sleep(5 * time.Millisecond)
	}
	for until := time.Now().Add(300 * time.Millisecond); mints() < len(tokens) && time.Now().Before(until); {
		time.Sleep(5 * time.Millisecond)
	}
	close(hold)
	wg.Wait()
	minted := w.tokens()
	if len(minted) != 1 || mints() != 1 {
		t.Fatalf("%d mints asked, %d minted; want one", mints(), len(minted))
	}
	for i := range tokens {
		if errs[i] != nil || tokens[i] != minted[0] {
			t.Errorf("call %d: %v, and not the one token minted", i, errs[i])
		}
	}
}

// A kept token GitHub answers 401 to is dropped, with the installation it was
// minted from, so the next Credential looks the installation up and mints
// anew; a 401 to a token no longer kept drops nothing. A 401 to the JSON Web
// Token stays the key's refusal (TestTheAppsRefusalsSayWhatToDo).
func TestA401DropsTheKeptToken(t *testing.T) {
	g, w, host := newAppWorld(t)
	first, err := g.Credential(t.Context(), hall)
	if err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	w.answers[pulls] = "HTTP/2.0 401 Unauthorized\r\n\r\n" + `{"message":"Bad credentials"}`
	w.answers["/repos/saasyville/example"] = "HTTP/2.0 401 Unauthorized\r\n\r\n" + `{"message":"Bad credentials"}`
	w.mu.Unlock()
	_, err = g.PullRequest(t.Context(), hall, 7)
	if err == nil || !strings.HasSuffix(err.Error(), ": GitHub did not accept the installation token minted for the App (401): it is dropped, and the next call mints another") || errors.As(err, new(*KeyRefusedError)) {
		t.Errorf("a 401 to the kept token: %v", err)
	}
	second, err := g.Credential(t.Context(), hall)
	if minted := w.tokens(); err != nil || len(minted) != 2 || second.Token.Reveal() != minted[1] {
		t.Fatalf("after the 401: %v, minted %d", err, len(minted))
	}
	lookups := 0
	for _, p := range pathsAsked(host) {
		if strings.HasSuffix(p, "/installation") {
			lookups++
		}
	}
	if lookups != 2 {
		t.Errorf("the installation was looked up %d times, want again after the 401", lookups)
	}
	if err := g.CheckAccess(t.Context(), hall, first); err == nil {
		t.Fatal("a 401 to the first token was taken")
	}
	if third, err := g.Credential(t.Context(), hall); err != nil || third.Token != second.Token || len(w.tokens()) != 2 {
		t.Errorf("a 401 to a token no longer kept dropped the one kept: %v, minted %d", err, len(w.tokens()))
	}
}

// A request GitHub answers 401 within five seconds of its token's mint is
// sent again, as it was and with the same token, after 1, then 2, then 3
// seconds, before the token is believed refused: an answer other than 401 at
// a later try is taken and the token kept, and nothing is minted for it. A 401
// at every try, or one past the five seconds, drops the token as any 401
// does, the latter at once, so the next Credential mints another. The token
// carries its mint, and a user's own token none.
func TestA401ToATokenInItsFirstSecondsIsAskedAgainBeforeItIsDropped(t *testing.T) {
	const repoPath = "/repos/saasyville/example"
	all := []time.Duration{time.Second, 2 * time.Second, 3 * time.Second}
	for _, c := range []struct {
		name string
		// after is the time from the mint to the first try; refused the 401s
		// GitHub answers before its 200.
		after   time.Duration
		refused int
		waits   []time.Duration
		kept    bool
	}{
		{"a 401 then a 200", 0, 1, all[:1], true},
		{"three 401s then a 200", time.Second, 3, all, true},
		{"a 401 at every try", 0, 4, all, false},
		{"a 401 past five seconds", 5 * time.Second, 1, nil, false},
		{"a 401 at four seconds and again past five", 4 * time.Second, 2, all[:1], false},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, w, host := newAppWorld(t)
			cred, err := g.Credential(t.Context(), hall)
			if err != nil || !cred.Minted.Equal(w.clock()) {
				t.Fatalf("the credential: minted %s, %v; want minted now, %s", cred.Minted, err, w.clock())
			}
			w.advance(c.after)
			w.mu.Lock()
			w.unauthorized[repoPath] = c.refused
			w.mu.Unlock()
			err = g.CheckAccess(t.Context(), hall, cred)
			if c.kept != (err == nil) || err != nil && !strings.Contains(err.Error(), "GitHub did not accept the token (401: Bad credentials)") {
				t.Errorf("the access: %v; want it taken %v", err, c.kept)
			}
			var tries []string
			for _, a := range host.asked() {
				if a.Path == repoPath {
					tries = append(tries, a.Header.Get("Authorization"))
				}
			}
			if len(tries) != len(c.waits)+1 || slices.ContainsFunc(tries, func(h string) bool { return h != "Bearer "+cred.Token.Reveal() }) {
				t.Errorf("the repository was asked %d times, want %d, each with the one token minted", len(tries), len(c.waits)+1)
			}
			w.mu.Lock()
			waited := slices.Clone(w.waited)
			w.mu.Unlock()
			if !slices.Equal(waited, c.waits) {
				t.Errorf("waited %v, want %v", waited, c.waits)
			}
			next, err := g.Credential(t.Context(), hall)
			minted := w.tokens()
			if kept := len(minted) == 1 && next.Token == cred.Token; err != nil || kept != c.kept || !c.kept && (len(minted) != 2 || next.Token.Reveal() != minted[1]) {
				t.Errorf("after the tries: %v, %d minted; want the token kept %v", err, len(minted), c.kept)
			}
		})
	}
	// A wait whose context ends stops the request, and drops nothing.
	app, w, _ := newAppWorld(t)
	cred, err := app.Credential(t.Context(), hall)
	if err != nil {
		t.Fatal(err)
	}
	app.App.pause = func(context.Context, time.Duration) error { return context.Canceled }
	w.mu.Lock()
	w.unauthorized[repoPath] = 1
	w.mu.Unlock()
	if err := app.CheckAccess(t.Context(), hall, cred); err == nil || !strings.Contains(err.Error(), "GET /repos/saasyville/example was stopped while it waited to be sent again") {
		t.Errorf("a wait stopped: %v", err)
	}
	if next, err := app.Credential(t.Context(), hall); err != nil || next.Token != cred.Token || len(w.tokens()) != 1 {
		t.Errorf("a wait stopped dropped the token: %v, %d minted", err, len(w.tokens()))
	}
	g, _ := onHost(t, "tok-123", func(w http.ResponseWriter, _ *http.Request) {
		replay(t, w, "HTTP/2.0 200 OK\r\n\r\n"+`{"login":"mayor","id":1}`)
	})
	if cred, err := g.Credential(t.Context(), hall); err != nil || !cred.Minted.IsZero() {
		t.Errorf("a user's own token: minted %s, %v; want no mint", cred.Minted, err)
	}
}

// The App is refused before the claim when GitHub does not take its key or it
// is not installed on the repository, and a token GitHub will not mint for a
// permission the App lacks is the App's registration being short of it, by
// name; a suspended installation is said as such. No refusal holds the key or
// a token: an answer of the token endpoint that is not one wanted is said by
// its status and its message alone, since a 2xx other than 201 can carry a
// token. A refused key, and a key that does not parse, are a KeyRefusedError,
// which the daemon stops on at start, and nothing else is.
func TestTheAppsRefusalsSayWhatToDo(t *testing.T) {
	const keyRefused = "HTTP/2.0 401 Unauthorized\r\n\r\n" + `{"message":"A JSON web token could not be decoded"}`
	for _, c := range []struct {
		name     string
		answers  map[string]string
		identity bool
		key      bool
		want     string
	}{
		{"the key refused", map[string]string{"/app": keyRefused}, true, true,
			"GitHub did not take the JSON Web Token signed with the private key of the GitHub App with client ID " + testClientID + " (401: A JSON web token could not be decoded): the key is not this App's, or it was deleted on the App's settings page, or this machine's clock is off by more than half a minute. Give SAASY_GITHUB_APP_KEY, or the file SAASY_GITHUB_APP_KEY_FILE names, a key the App's settings page made"},
		{"the App not installed", map[string]string{"/repos/saasyville/example/installation": "HTTP/2.0 404 Not Found\r\n\r\n" + `{"message":"Not Found"}`}, true, false,
			"the GitHub App example-test[bot] (client ID " + testClientID + ") is not installed on saasyville/example (GitHub answered 404: Not Found): install it from the App's settings page (Install App) on the account saasyville"},
		{"the key refused at the mint", map[string]string{"/app/installations/42/access_tokens": keyRefused}, false, true,
			"GitHub did not take the JSON Web Token signed with the private key of the GitHub App with client ID " + testClientID},
		{"a permission the App lacks", map[string]string{
			"/repos/saasyville/example/installation": "HTTP/2.0 200 OK\r\n\r\n" + `{"id":42,"permissions":{"contents":"write","metadata":"read","pull_requests":"read"}}`,
			"/app/installations/42/access_tokens":    "HTTP/2.0 422 Unprocessable Entity\r\n\r\n" + `{"message":"The permissions requested are not granted to this installation."}`,
		}, false, false, "GitHub answered 422 (The permissions requested are not granted to this installation.): the App's registration is short of pull_requests: write (it holds read), which the run's token is asked with. The App holds exactly Contents write, Pull requests write, and Metadata read: add what is missing on the App's settings page"},
		{"a suspended installation", map[string]string{"/app/installations/42/access_tokens": "HTTP/2.0 403 Forbidden\r\n\r\n" + `{"message":"This installation has been suspended","documentation_url":"https://docs.github.com/rest"}`}, false, false,
			"minting a token of the GitHub App with client ID " + testClientID + " for saasyville/example: GitHub answered 403 (This installation has been suspended) for its installation 42: the installation is suspended. Unsuspend it on the installation settings of the account saasyville"},
		{"a 403 that does not say suspended", map[string]string{"/app/installations/42/access_tokens": "HTTP/2.0 403 Forbidden\r\n\r\n" + `{"message":"Resource not accessible by integration"}`}, false, false,
			"GitHub answered 403 (Resource not accessible by integration) for its installation 42: the installation may be suspended, or GitHub refused the token for the reason its message gives. Unsuspend it"},
		{"a token answered 200", map[string]string{"/app/installations/42/access_tokens": "HTTP/2.0 200 OK\r\n\r\n" + `{"token":"ghs_answeredWithTheWrongStatus01","expires_at":"2026-10-12T10:00:00Z"}`}, false, false,
			"minting a token of the GitHub App with client ID " + testClientID + " for saasyville/example: POST /app/installations/42/access_tokens answered 200, with a body saasy does not repeat"},
		{"a server error with a message", map[string]string{"/app/installations/42/access_tokens": "HTTP/2.0 502 Bad Gateway\r\n\r\n" + `{"message":"Server Error","token":"ghs_besideTheMessageInTheBody01"}`}, false, false,
			"POST /app/installations/42/access_tokens answered 502 (Server Error)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, w, _ := newAppWorld(t)
			w.answers = c.answers
			var err error
			if c.identity {
				_, err = g.Identity(t.Context(), hall)
			} else {
				_, err = g.Credential(t.Context(), hall)
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if strings.Contains(err.Error(), "ghs_") || strings.Contains(err.Error(), "PRIVATE KEY") || strings.Contains(err.Error(), jwtHeader) {
				t.Errorf("the refusal holds a secret: %v", err)
			}
			if strings.Contains(err.Error(), "README") {
				t.Errorf("the refusal names a README there is none of: %v", err)
			}
			var refused *KeyRefusedError
			if errors.As(err, &refused) != c.key {
				t.Errorf("a refusal of the key: %v, want %v", errors.As(err, &refused), c.key)
			}
		})
	}
	if _, err := newAppAs(buildersApp, testClientID, "-----BEGIN RSA PRIVATE KEY-----\nbm90IGEga2V5\n-----END RSA PRIVATE KEY-----"); !errors.As(err, new(*KeyRefusedError)) || !strings.Contains(err.Error(), "the private key of the GitHub App with client ID "+testClientID+": its PEM block does not parse as an RSA private key") {
		t.Errorf("a key that does not parse: %v", err)
	}
}

// Before the claim, the App's rule is read from the branch's active rules
// alone, with the token minted for the repository: held by a pull_request rule
// that requires an approval, not held by one that requires none or by no rule
// at all, and not confirmed when GitHub refuses to say, answers with a server
// error, cuts its answer, or answers with no list, the branch's protected flag
// asked for the line. The two warnings of today stay in every answer, and none
// of it asks the classic protection or says a permission the App's
// registration should gain. The classic protection an App does not read is
// unread, and said so: a branch under it is protected, and never called open,
// while one that says it is not protected has none, and its lines are what was
// read. A branch's answer that holds no protected flag, or comes cut, says
// neither. Since that protection is unread, a not-held reason says only that
// no ruleset rule the App can read requires an approval, and never that the
// App could merge.
func TestTheRuleIsReadWhereTheHostLetsIt(t *testing.T) {
	const (
		rules  = "/repos/saasyville/example/rules/branches/main"
		branch = "/repos/saasyville/example/branches/main"
		ok     = "HTTP/2.0 200 OK\r\n\r\n"
		// classic is the line of what an App does not read.
		classic = "its classic branch protection is not read by an App"
		// notHeld is the reason of every not-held answer.
		notHeld = "no ruleset rule the App can read on main of saasyville/example requires an approving review, and whether the App could merge its own pull request there is not confirmed by what it read"
	)
	// A list of rules that would hold, one byte past the client's bound and
	// its length said, so the test host's pipe is not held by an answer the
	// client stops reading: what the client keeps of it reads as whole.
	held := `[{"type":"pull_request","parameters":{"required_approving_review_count":1}},{"type":"non_fast_forward"}]`
	held += strings.Repeat(" ", MaxAnswer-len(held)) + "x"
	cut := "HTTP/2.0 200 OK\r\nContent-Length: " + strconv.Itoa(len(held)) + "\r\n\r\n" + held
	// A branch that says it is protected, cut the same way.
	protected := `{"name":"main","protected":true}`
	protected += strings.Repeat(" ", MaxAnswer-len(protected)) + "x"
	cutBranch := "HTTP/2.0 200 OK\r\nContent-Length: " + strconv.Itoa(len(protected)) + "\r\n\r\n" + protected
	// hedged are the lines of a branch neither open nor protected by what was
	// read.
	hedged := []string{"was not found to require a pull request, and " + classic + ", so a rule may exist that saasy cannot see", "was not found to refuse a force push, and " + classic}
	for _, c := range []struct {
		name, rules, branch, state, reason string
		warnings                           []string
	}{
		{"a one-approval rule", ok + `[{"type":"pull_request","parameters":{"required_approving_review_count":1}},{"type":"non_fast_forward"}]`, "", RuleHeld,
			"main of saasyville/example has an active pull_request rule that requires 1 approving review(s): the App cannot approve its own pull request", nil},
		{"a pull request with no approval", ok + `[{"type":"pull_request","parameters":{"required_approving_review_count":0}}]`, "", RuleNotHeld,
			notHeld, []string{"was not found to refuse a force push"}},
		{"no rule", ok + `[]`, "", RuleNotHeld, notHeld + " (a private repository on GitHub's free plan has no such rule to give)", hedged},
		{"no rule, the branch protected", ok + `[]`, ok + `{"name":"main","protected":true}`, RuleNotHeld, notHeld,
			[]string{"main of saasyville/example is protected, but whether it requires a pull request and refuses a force push could not be confirmed: " + classic}},
		{"no rule, the branch not protected", ok + `[]`, ok + `{"name":"main","protected":false}`, RuleNotHeld, notHeld,
			[]string{"main of saasyville/example was not found to require a pull request: whoever can push can change it directly, and nothing reaches it through review alone",
				"main of saasyville/example was not found to refuse a force push: its history can be rewritten"}},
		{"no rule, the branch's answer with no protected flag", ok + `[]`, ok + `{"name":"main"}`, RuleNotHeld, notHeld, hedged},
		{"no rule, the branch's answer cut", ok + `[]`, cutBranch, RuleNotHeld, notHeld, hedged},
		{"refused", "HTTP/2.0 403 Forbidden\r\nX-Accepted-GitHub-Permissions: metadata=read\r\n\r\n" + `{"message":"Resource not accessible by integration"}`, ok + `{"protected":true}`, RuleNotConfirmed,
			"GitHub would not say which rules main of saasyville/example holds, so whether the App could merge its own pull request there is not confirmed",
			[]string{"main of saasyville/example is protected, but whether it requires a pull request and refuses a force push could not be confirmed: its rulesets could not be read (GitHub answered 403: Resource not accessible by integration), and " + classic}},
		{"not found", "HTTP/2.0 404 Not Found\r\nX-Accepted-GitHub-Permissions: metadata=read\r\n\r\n" + `{"message":"Not Found"}`, ok + `{"protected":false}`, RuleNotConfirmed, "is not confirmed",
			[]string{"its rulesets could not be read (GitHub answered 404: Not Found), so a rule may exist", "its rulesets could not be read (GitHub answered 404: Not Found), so a rule may exist"}},
		{"a server error", "HTTP/2.0 502 Bad Gateway\r\n\r\n" + `{"message":"Server Error"}`, ok + `{"protected":true}`, RuleNotConfirmed, "is not confirmed",
			[]string{"main of saasyville/example is protected, but whether it requires a pull request and refuses a force push could not be confirmed: its rulesets could not be read (GitHub answered 502: Server Error), and " + classic}},
		{"a cut answer", cut, ok + `{"protected":false}`, RuleNotConfirmed, "is not confirmed",
			[]string{"was not found to require a pull request, and its rulesets were longer than saasy reads (GitHub answered 200 with more than 1048576 bytes), so a rule may exist that saasy cannot see",
				"was not found to refuse a force push, and its rulesets were longer than saasy reads (GitHub answered 200 with more than 1048576 bytes), so a rule may exist that saasy cannot see"}},
		{"a body that is not a list", ok + `{"type":"pull_request","parameters":{"required_approving_review_count":1}}`, "", RuleNotConfirmed, "is not confirmed",
			[]string{"was not found to require a pull request, and its rulesets came back in a form that could not be read, and " + classic + ", so a rule may exist that saasy cannot see",
				"was not found to refuse a force push, and its rulesets came back in a form that could not be read, and " + classic + ", so a rule may exist"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, w, host := newAppWorld(t)
			w.answers = map[string]string{rules: c.rules, branch: c.branch}
			p, err := g.CheckRule(t.Context(), hall, "main")
			if err != nil || p.State != c.state || !strings.Contains(p.Reason, c.reason) {
				t.Fatalf("%q, %q, %v; want %q holding %q", p.State, p.Reason, err, c.state, c.reason)
			}
			if strings.Count(p.Reason, "could merge") != strings.Count(p.Reason, "whether the App could merge") {
				t.Errorf("the reason says the App could merge, which what it read does not confirm: %s", p.Reason)
			}
			if len(p.Warnings) != len(c.warnings) {
				t.Fatalf("warnings = %q, want %d", p.Warnings, len(c.warnings))
			}
			for i, want := range c.warnings {
				if !strings.Contains(p.Warnings[i], want) {
					t.Errorf("warning %d = %q, want it to hold %q", i, p.Warnings[i], want)
				}
			}
			said := strings.Join(p.Lines(), " ")
			if strings.Contains(said, "registration") || strings.Contains(said, "the request wants") || strings.Contains(said, "fine-grained") {
				t.Errorf("the lines ask for a permission: %s", said)
			}
			for _, a := range host.asked() {
				if strings.HasSuffix(a.Path, "/protection") {
					t.Errorf("the classic protection was asked: %s", a.Path)
				}
				if (a.Path == rules || a.Path == branch) && a.Header.Get("Authorization") != "Bearer "+w.tokens()[0] {
					t.Errorf("%s was asked with %q, want the minted token", a.Path, a.Header.Get("Authorization"))
				}
			}
		})
	}
}

// For the push and the fetch, git reaches the repository at its https URL on
// github.com, built from the parsed remote, with the credential as a Basic
// header of x-access-token and the token, in either mode.
func TestGitReachesTheRepositoryWithTheCredentialInAHeader(t *testing.T) {
	g := &GitHub{Client: &Client{}, Token: "tok"}
	// The header's value is the base64 of x-access-token:<the token>.
	url, header, err := g.GitRemote(hall, Credential{Token: "ghs_mintedForExampleAlone01"})
	if err != nil || url != "https://github.com/saasyville/example.git" || header.Reveal() != "Authorization: Basic eC1hY2Nlc3MtdG9rZW46Z2hzX21pbnRlZEZvckV4YW1wbGVBbG9uZTAx" {
		t.Errorf("GitRemote = %s, %v", url, err)
	}
	if _, _, err := g.GitRemote(Repo{Host: "ghe.example.com", Owner: "o", Name: "n"}, Credential{Token: "t"}); err == nil {
		t.Error("a repository on another host was given a git URL")
	}
	if _, _, err := g.GitRemote(hall, Credential{}); err == nil || !strings.Contains(err.Error(), "no GitHub token") {
		t.Errorf("no credential: %v", err)
	}
}

// Printed under any verb, a credential and the App hold no token and nothing
// of the key: the App keeps the tokens it minted, by repository, in fields of
// its own, which fmt would print as they are.
func TestTheCredentialAndTheAppPrintRedacted(t *testing.T) {
	g, w, _ := newAppWorld(t)
	cred, err := g.Credential(t.Context(), hall)
	if err != nil {
		t.Fatal(err)
	}
	token := w.tokens()[0]
	key := strings.Split(string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(appKey())})), "\n")[1]
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		for what, v := range map[string]any{"the credential": cred, "a pointer to it": &cred, "the App": g.App, "the adapter": g} {
			said := fmt.Sprintf(verb, v)
			if strings.Contains(said, token) || strings.Contains(said, key) || strings.Contains(said, appKey().D.String()) {
				t.Errorf("%s under %s holds a secret: %s", what, verb, said)
			}
		}
		if said := fmt.Sprintf(verb, cred); said != "[redacted]" {
			t.Errorf("the credential under %s: %s, want it redacted whole", verb, said)
		}
		if said := fmt.Sprintf(verb, g.App); said != "GitHub App "+testClientID+" [redacted]" {
			t.Errorf("the App under %s: %s, want its client ID and nothing else", verb, said)
		}
	}
}

// In token mode the identity is the token's user, asked of GET /user, in the
// weaker mode always, and the credential is the token itself.
func TestATokensIdentityIsItsUserAndItsCredentialItself(t *testing.T) {
	g, host := onHost(t, "tok-123", func(w http.ResponseWriter, _ *http.Request) {
		replay(t, w, "HTTP/2.0 200 OK\r\n\r\n"+`{"login":"mayor","id":1}`)
	})
	id, err := g.Identity(t.Context(), hall)
	if err != nil || id != (Identity{Mode: config.IdentityToken, Login: "mayor", Weaker: true}) {
		t.Fatalf("a token's identity: %+v, %v", id, err)
	}
	if got := host.asked(); len(got) != 1 || got[0].Path != "/user" || got[0].Header.Get("Authorization") != "Bearer tok-123" {
		t.Errorf("the host was asked %+v", got)
	}
	if cred, err := g.Credential(t.Context(), hall); err != nil || cred.Token != "tok-123" || !cred.Expires.IsZero() {
		t.Errorf("a token's credential: %v, %v", cred.Expires, err)
	}
	refused, _ := onHost(t, "tok-123", func(w http.ResponseWriter, _ *http.Request) {
		replay(t, w, "HTTP/2.0 401 Unauthorized\r\n\r\n"+`{"message":"Bad credentials"}`)
	})
	if _, err := refused.Identity(t.Context(), hall); err == nil || !strings.Contains(err.Error(), "GitHub did not accept the token (401: Bad credentials); GH_TOKEN is wrong, expired, or revoked") {
		t.Errorf("a token GitHub refuses: %v", err)
	}
}

// Two repositories under one installation are minted a token each, each for
// its own repository alone, and a second ask for either hands back its own
// kept token with no mint.
func TestEachRepositoryOfAnInstallationIsMintedItsOwnToken(t *testing.T) {
	g, w, host := newAppWorld(t)
	other := Repo{Host: "github.com", Owner: "saasyville", Name: "other"}
	w.answers["/repos/saasyville/other/installation"] = "HTTP/2.0 200 OK\r\n\r\n" + `{"id":42,"permissions":{"contents":"write","metadata":"read","pull_requests":"write"}}`
	first, err := g.Credential(t.Context(), hall)
	if err != nil {
		t.Fatal(err)
	}
	second, err := g.Credential(t.Context(), other)
	if err != nil {
		t.Fatal(err)
	}
	minted := w.tokens()
	if len(minted) != 2 || first.Token.Reveal() != minted[0] || second.Token.Reveal() != minted[1] {
		t.Fatalf("%d minted; want one for each repository, each handed to its own", len(minted))
	}
	var narrowed [][]any
	for _, a := range host.asked() {
		if a.Path != "/app/installations/42/access_tokens" {
			continue
		}
		var body struct {
			Repositories []any `json:"repositories"`
		}
		if err := json.Unmarshal(a.Body, &body); err != nil {
			t.Fatalf("a mint's body: %s", a.Body)
		}
		narrowed = append(narrowed, body.Repositories)
	}
	if !reflect.DeepEqual(narrowed, [][]any{{"example"}, {"other"}}) {
		t.Errorf("the mints were narrowed to %v, want example and then other", narrowed)
	}
	for repo, want := range map[Repo]Credential{hall: first, other: second} {
		again, err := g.Credential(t.Context(), repo)
		if err != nil || again.Token != want.Token {
			t.Errorf("a second ask for %s: %v, and not its own kept token", repo, err)
		}
	}
	if n := len(w.tokens()); n != 2 {
		t.Errorf("%d minted after the second asks, want no new mint", n)
	}
}

// mintsAsked counts the mints the App's world was asked for.
func mintsAsked(host *testHost) int {
	n := 0
	for _, a := range host.asked() {
		if a.Path == "/app/installations/42/access_tokens" {
			n++
		}
	}
	return n
}

// Ten calls that miss the kept token at once, while the one mint they wait for
// is held and then answered 502, ask GitHub for one mint, and each returns
// that mint's error.
func TestCallsThatMissWhileAMintFailsAskOneMintAndShareItsError(t *testing.T) {
	g, w, host := newAppWorld(t)
	if _, err := g.Identity(t.Context(), hall); err != nil {
		t.Fatal(err)
	}
	hold := make(chan struct{})
	w.mu.Lock()
	w.hold = hold
	w.answers["/app/installations/42/access_tokens"] = "HTTP/2.0 502 Bad Gateway\r\n\r\n" + `{"message":"Server Error"}`
	w.mu.Unlock()
	errs := make([]error, 10)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = g.Credential(t.Context(), hall)
		})
	}
	for until := time.Now().Add(10 * time.Second); mintsAsked(host) == 0 && time.Now().Before(until); {
		time.Sleep(5 * time.Millisecond)
	}
	for until := time.Now().Add(300 * time.Millisecond); mintsAsked(host) < len(errs) && time.Now().Before(until); {
		time.Sleep(5 * time.Millisecond)
	}
	close(hold)
	wg.Wait()
	if n := mintsAsked(host); n != 1 {
		t.Fatalf("%d mints asked, want one", n)
	}
	for i, err := range errs {
		if err == nil || !strings.Contains(err.Error(), "POST /app/installations/42/access_tokens answered 502 (Server Error)") {
			t.Errorf("call %d: %v, want the mint's 502", i, err)
		}
	}
}

// A held mint whose caller's context ends gives that caller its context's
// error, and a call that waited for it with a live context mints for itself
// and is handed a token: two mints asked in all.
func TestAWaiterOfAMintWhoseCallerStoppedMintsForItself(t *testing.T) {
	g, w, host := newAppWorld(t)
	if _, err := g.Identity(t.Context(), hall); err != nil {
		t.Fatal(err)
	}
	hold := make(chan struct{})
	w.mu.Lock()
	w.hold = hold
	w.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan error, 1)
	go func() {
		_, err := g.Credential(ctx, hall)
		stopped <- err
	}()
	for until := time.Now().Add(10 * time.Second); mintsAsked(host) == 0 && time.Now().Before(until); {
		time.Sleep(5 * time.Millisecond)
	}
	type answer struct {
		cred Credential
		err  error
	}
	waited := make(chan answer, 1)
	go func() {
		cred, err := g.Credential(t.Context(), hall)
		waited <- answer{cred, err}
	}()
	// The second call has had time to find the mint under way and wait for it.
	time.Sleep(200 * time.Millisecond)
	if n := mintsAsked(host); n != 1 {
		t.Fatalf("%d mints asked before the first caller stopped, want the one it holds", n)
	}
	cancel()
	if err := <-stopped; !errors.Is(err, context.Canceled) {
		t.Errorf("the caller stopped: %v, want its context's error", err)
	}
	for until := time.Now().Add(10 * time.Second); mintsAsked(host) < 2 && time.Now().Before(until); {
		time.Sleep(5 * time.Millisecond)
	}
	close(hold)
	got := <-waited
	// The host answers the stopped caller's mint too, once it is let go, so
	// the waiter's token is one of the two it minted.
	if minted := w.tokens(); got.err != nil || !slices.Contains(minted, got.cred.Token.Reveal()) {
		t.Errorf("the waiter: %v, and not a token the host minted (%d minted)", got.err, len(minted))
	}
	if n := mintsAsked(host); n != 2 {
		t.Errorf("%d mints asked, want two", n)
	}
}

// With the publishing App's tokens kept for both asks of Workflows, a 401 to
// the token asked without it, 6 seconds after its mint and so past its first
// seconds, drops that token alone: the next ask with Workflows is handed its
// kept token with no mint, and the next without mints anew.
func TestA401ToOneAsksTokenKeepsTheOthers(t *testing.T) {
	g, w, _ := newAppWorldAs(t, publisherApp)
	with, err := g.PublicationCredential(t.Context(), hall, true)
	if err != nil {
		t.Fatal(err)
	}
	without, err := g.PublicationCredential(t.Context(), hall, false)
	if err != nil {
		t.Fatal(err)
	}
	w.advance(6 * time.Second)
	w.mu.Lock()
	w.answers["/repos/saasyville/example"] = "HTTP/2.0 401 Unauthorized\r\n\r\n" + `{"message":"Bad credentials"}`
	w.mu.Unlock()
	if err := g.CheckAccess(t.Context(), hall, without); err == nil {
		t.Fatal("a 401 to the token without Workflows was taken")
	}
	w.mu.Lock()
	waited := slices.Clone(w.waited)
	w.mu.Unlock()
	if len(waited) != 0 {
		t.Errorf("the 401 was asked again after %v, as for a token in its first seconds", waited)
	}
	again, err := g.PublicationCredential(t.Context(), hall, true)
	if err != nil || again.Token != with.Token || len(w.tokens()) != 2 {
		t.Errorf("the next ask with Workflows: %v, %d minted; want its kept token and no mint", err, len(w.tokens()))
	}
	fresh, err := g.PublicationCredential(t.Context(), hall, false)
	minted := w.tokens()
	if err != nil || len(minted) != 3 || fresh.Token.Reveal() != minted[2] {
		t.Errorf("the next ask without Workflows: %v, %d minted; want a token minted anew", err, len(minted))
	}
}

// A mint answered 404 says that the App was uninstalled from the owner, or
// the repository taken from it, since the lookup; it is no refusal of the key,
// and the next credential looks the installation up again.
func TestAMintAnswered404SaysTheAppWasUninstalledSinceTheLookup(t *testing.T) {
	g, w, host := newAppWorld(t)
	w.answers["/app/installations/42/access_tokens"] = "HTTP/2.0 404 Not Found\r\n\r\n" + `{"message":"Not Found"}`
	_, err := g.Credential(t.Context(), hall)
	if err == nil || !strings.Contains(err.Error(), "GitHub answered 404 (Not Found) for its installation 42: the App was uninstalled from saasyville, or example taken from it, since saasy looked it up") {
		t.Fatalf("a mint answered 404: %v", err)
	}
	if errors.As(err, new(*KeyRefusedError)) {
		t.Errorf("a mint answered 404 is a refusal of the key: %v", err)
	}
	delete(w.answers, "/app/installations/42/access_tokens")
	if _, err := g.Credential(t.Context(), hall); err != nil {
		t.Fatal(err)
	}
	lookups := 0
	for _, p := range pathsAsked(host) {
		if p == "/repos/saasyville/example/installation" {
			lookups++
		}
	}
	if lookups != 2 {
		t.Errorf("the installation was looked up %d times, want again after the 404", lookups)
	}
}

// An App's key is one unencrypted PEM block and nothing else: an RSA key in
// PKCS#8 is taken; an EC key in PKCS#8, two blocks, text after the block, and
// a block with headers are each a refusal of the key, whose message holds no
// line of what it was given.
func TestAnAppsKeyIsOneUnencryptedRSABlock(t *testing.T) {
	pkcs8, err := x509.MarshalPKCS8PrivateKey(appKey())
	if err != nil {
		t.Fatal(err)
	}
	rsa8 := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	if _, err := newAppAs(buildersApp, testClientID, runner.Secret(rsa8)); err != nil {
		t.Errorf("an RSA key in PKCS#8: %v", err)
	}
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ec8, err := x509.MarshalPKCS8PrivateKey(ec)
	if err != nil {
		t.Fatal(err)
	}
	rsa1 := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(appKey())}))
	for name, key := range map[string]string{
		"an EC key in PKCS#8":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ec8})),
		"two PEM blocks":       rsa1 + rsa1,
		"text after the block": rsa1 + "and a line of notes after it\n",
		"a block with headers": string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Headers: map[string]string{"Proc-Type": "4,ENCRYPTED"}, Bytes: x509.MarshalPKCS1PrivateKey(appKey())})),
	} {
		_, err := newAppAs(buildersApp, testClientID, runner.Secret(key))
		if !errors.As(err, new(*KeyRefusedError)) {
			t.Errorf("%s: %v, want a refusal of the key", name, err)
			continue
		}
		for _, line := range strings.Split(key, "\n") {
			if line = strings.TrimSpace(line); line != "" && strings.Contains(err.Error(), line) {
				t.Errorf("%s: the refusal holds a line of the key, %q: %v", name, line, err)
			}
		}
	}
}
