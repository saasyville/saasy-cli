package codehost

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/testutil"
)

// testHost is an httptest server playing a code host, over TLS, reached
// through a pipe, since a session's boundary and the gate's refuse a
// connection to a port on this machine (testutil.PipeHost). It keeps every
// request it is sent.
type testHost struct{ *testutil.PipeHost }

func newTestHost(t *testing.T, answer http.HandlerFunc) *testHost {
	t.Helper()
	return &testHost{testutil.NewPipeHost(t, answer)}
}

func (h *testHost) asked() []testutil.Asked { return h.Asked() }

// client is a Client of the host as NewClient makes one, but that trusts
// the host's certificate alone, reaches it through the pipe, and uses no
// proxy whatever the test's environment holds (NewClientThrough).
func (h *testHost) client(t *testing.T) *Client {
	t.Helper()
	c, err := NewClientThrough(h.Server.URL, "1.2.3", h.Dial, h.Roots())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.http.Transport.(*http.Transport).CloseIdleConnections)
	return c
}

// noAnswer closes the connection without a response.
func noAnswer(w http.ResponseWriter) {
	if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
		conn.Close()
	}
}

// The request's body is sent in the request as it was given, the path is
// the one given, the User-Agent names saasy and its version, and the status
// is the response's own, whatever it is: none of them is an error.
func TestTheClientSendsTheBodyInTheRequestAndTakesTheStatusFromTheResponse(t *testing.T) {
	for _, status := range []int{200, 201, 299, 404, 418, 503} {
		h := newTestHost(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			io.WriteString(w, `{"ok":true}`)
		})
		body := []byte(`{"title":"$(touch /tmp/x) --flag","body":"a?b#c /../d"}`)
		res, err := h.client(t).Do(t.Context(), Request{Method: "POST", Path: "repos/o/n/pulls", Header: http.Header{"X-Seen": {"yes"}}, Body: body})
		if err != nil {
			t.Fatalf("status %d: %v", status, err)
		}
		if res.Status != status || string(res.Body) != `{"ok":true}` || res.Cut {
			t.Errorf("got %d %q (cut %v), want %d and the answer whole", res.Status, res.Body, res.Cut, status)
		}
		got := h.asked()
		if len(got) != 1 {
			t.Fatalf("the host was asked %d times", len(got))
		}
		a := got[0]
		if a.Method != "POST" || a.Path != "/repos/o/n/pulls" || a.Query != "" || string(a.Body) != string(body) {
			t.Errorf("the host was sent %s %s?%s with %q", a.Method, a.Path, a.Query, a.Body)
		}
		if ua := a.Header.Get("User-Agent"); ua != "saasy/1.2.3" {
			t.Errorf("User-Agent %q, want saasy/1.2.3", ua)
		}
		if a.Header.Get("X-Seen") != "yes" {
			t.Errorf("the request's own header was not sent: %v", a.Header)
		}
	}
	for version, want := range map[string]string{"v0.4.1-3-gabc": "saasy/v0.4.1-3-gabc", "": "saasy/unknown", "dev\r\nX: y": "saasy/dev--X--y"} {
		c, err := NewClient(GitHubAPI, version)
		if err != nil || c.userAgent != want {
			t.Errorf("version %q: User-Agent %q (%v), want %q", version, c.userAgent, err, want)
		}
	}
}

// A path that is not plain segments, or a method a host is not asked with,
// is refused before anything is sent. An escaped slash, which GitLab's
// project paths take, is plain, and is a slash to the rule: a piece between
// two that is empty or dots alone is refused as a segment would be.
func TestTheClientRefusesAPathThatIsNotPlain(t *testing.T) {
	h := newTestHost(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	c := h.client(t)
	for _, r := range []Request{
		{Method: "GET", Path: ""},
		{Method: "GET", Path: "/repos/o/n"},
		{Method: "GET", Path: "repos/o/n/"},
		{Method: "GET", Path: "repos//n"},
		{Method: "GET", Path: "repos/o/../n"},
		{Method: "GET", Path: "repos/o/./n"},
		{Method: "GET", Path: "repos/o/..."},
		{Method: "GET", Path: "repos/o/%2e%2e"},
		{Method: "GET", Path: "repos/o/n?per_page=1"},
		{Method: "GET", Path: "repos/o/n#x"},
		{Method: "GET", Path: "repos/o/a title with spaces"},
		{Method: "GET", Path: "repos/o/n\r\nX-Injected: 1"},
		{Method: "GET", Path: "repos/o/$(touch /tmp/x)"},
		{Method: "GET", Path: "repos/o/é"},
		{Method: "GET", Path: "repos/o/%00"},
		{Method: "GET", Path: "projects/group%2F..%2Fadmin"},
		{Method: "GET", Path: "a/%2F/b"},
		{Method: "GET", Path: "%2F%2F"},
		{Method: "GET", Path: "repos/o/..%2F..%2Fx"},
		{Method: "GET", Path: "projects/group%2f.%2fsub"},
		{Method: "GET", Path: "projects/%2Fgroup"},
		{Method: "GET", Path: "projects/group%2F"},
		{Method: "TRACE", Path: "repos/o/n"},
		{Method: "get", Path: "repos/o/n"},
	} {
		if _, err := c.Do(t.Context(), r); err == nil || !strings.Contains(err.Error(), "was not sent") {
			t.Errorf("%s %q: err = %v, want a refusal", r.Method, r.Path, err)
		}
	}
	if got := h.asked(); len(got) != 0 {
		t.Fatalf("a refused request reached the host: %+v", got)
	}
	res, err := c.Do(t.Context(), Request{Method: "GET", Path: "projects/group%2Fsub%2Fproject/repository/branches/agent%2Fexample%2Fex-3f9a1c2"})
	if err != nil || res.Status != 200 {
		t.Fatalf("a path with escaped slashes: %v", err)
	}
	if got := h.asked(); len(got) != 1 || got[0].Path != "/projects/group%2Fsub%2Fproject/repository/branches/agent%2Fexample%2Fex-3f9a1c2" {
		t.Errorf("the escaped path reached the host as %+v", got)
	}
	if res, err := c.Do(t.Context(), Request{Method: "GET", Path: "projects/group%2fsub.v2%2f.hidden"}); err != nil || res.Status != 200 {
		t.Errorf("a path whose pieces hold dots among other marks: %v", err)
	}
}

// The credential is the request's own field, put on the request by the
// client as a bearer token and by nothing else: a request that carries an
// Authorization header of its own is refused before it is sent, and a
// Request printed in any form shows no token.
func TestTheCredentialIsASecretOnTheRequest(t *testing.T) {
	h := newTestHost(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	c := h.client(t)
	r := Request{Method: "GET", Path: "repos/o/n", Header: http.Header{"X-Seen": {"yes"}}, Credential: "tok-123"}
	if _, err := c.Do(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Do(t.Context(), Request{Method: "GET", Path: "repos/o/n"}); err != nil {
		t.Fatal(err)
	}
	got := h.asked()
	if len(got) != 2 || got[0].Header.Get("Authorization") != "Bearer tok-123" || got[0].Header.Get("X-Seen") != "yes" {
		t.Fatalf("the credential was not sent as a bearer token beside the request's header: %+v", got)
	}
	if auth, ok := got[1].Header["Authorization"]; ok {
		t.Errorf("a request with no credential carried Authorization %q", auth)
	}
	for _, header := range []http.Header{
		{"Authorization": {"Bearer tok-123"}},
		{"authorization": {"token tok-123"}},
		{"AUTHORIZATION": {}},
	} {
		_, err := c.Do(t.Context(), Request{Method: "GET", Path: "repos/o/n", Header: header, Credential: "tok-123"})
		if err == nil || !strings.Contains(err.Error(), "GET /repos/o/n was not sent: it carried an Authorization header of its own") || strings.Contains(err.Error(), "tok-123") {
			t.Errorf("a request with %v: err = %v, want a refusal that does not repeat the token", header, err)
		}
	}
	if n := len(h.asked()); n != 2 {
		t.Errorf("a request with an Authorization header of its own reached the host (%d requests)", n)
	}
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		for _, v := range []any{r, &r} {
			if s := fmt.Sprintf(format, v); strings.Contains(s, "tok-123") || !strings.Contains(s, "[redacted]") {
				t.Errorf("%s of a Request: %s", format, s)
			}
		}
	}
}

// A request is bounded at sixty seconds, its answer included; a stop from
// the caller is said as a stop.
func TestTheClientBoundsARequest(t *testing.T) {
	if requestTimeout != 60*time.Second {
		t.Fatalf("a request is bounded at %s, want sixty seconds", requestTimeout)
	}
	if c, err := NewClient(GitHubAPI, "1.2.3"); err != nil || c.timeout != requestTimeout {
		t.Fatalf("a new client's bound is %v (%v)", c.timeout, err)
	}
	// The host holds each answer until the test is over, and not only until
	// the client goes: a handler that ended with its request could send the
	// rest of the answer while the client's TLS close was still being
	// written into the pipe, and the client would read it whole.
	release := make(chan struct{})
	h := newTestHost(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow-body" {
			w.WriteHeader(200)
			io.WriteString(w, "[")
			w.(http.Flusher).Flush()
		}
		<-release
	})
	// After the host's own cleanup was registered, so it runs before it.
	t.Cleanup(func() { close(release) })
	c := h.client(t)
	c.timeout = 200 * time.Millisecond
	for _, path := range []string{"slow", "slow-body"} {
		started := time.Now()
		_, err := c.Do(t.Context(), Request{Method: "GET", Path: path})
		if err == nil || !strings.Contains(err.Error(), "GET /"+path+" did not finish in 200ms") {
			t.Errorf("%s: err = %v, want the bound named", path, err)
		}
		if took := time.Since(started); took > 10*time.Second {
			t.Errorf("%s: the request took %s past its bound", path, took)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	c.timeout = time.Minute
	if _, err := c.Do(ctx, Request{Method: "GET", Path: "slow"}); err == nil || !strings.Contains(err.Error(), "GET /slow was stopped") {
		t.Errorf("a stopped request: err = %v", err)
	}
}

// An answer is kept to one mebibyte; a longer one is cut there, and the
// response says so. (One byte past the bound, with its length said: a pipe
// has no buffer, and bytes the client never reads would hold the server.)
func TestTheClientKeepsOneMebibyteOfAnAnswer(t *testing.T) {
	h := newTestHost(t, func(w http.ResponseWriter, r *http.Request) {
		n := MaxAnswer
		if r.URL.Path == "/long" {
			n++
		}
		w.Header().Set("Content-Length", strconv.Itoa(n))
		w.WriteHeader(200)
		io.WriteString(w, strings.Repeat("a", n))
	})
	c := h.client(t)
	res, err := c.Do(t.Context(), Request{Method: "GET", Path: "whole"})
	if err != nil || len(res.Body) != MaxAnswer || res.Cut || res.Note() != "" {
		t.Fatalf("an answer of exactly the bound: %d bytes, cut %v, note %q, %v", len(res.Body), res.Cut, res.Note(), err)
	}
	res, err = c.Do(t.Context(), Request{Method: "GET", Path: "long"})
	if err != nil || len(res.Body) != MaxAnswer || !res.Cut || res.Status != 200 {
		t.Fatalf("a longer answer: %d bytes, cut %v, %v", len(res.Body), res.Cut, err)
	}
	if note := res.Note(); !strings.Contains(note, "longer than 1048576 bytes") {
		t.Errorf("the note on a cut answer is %q", note)
	}
	if MaxAnswer != 1<<20 {
		t.Errorf("an answer is kept to %d bytes, want one mebibyte", MaxAnswer)
	}
}

// TLS is verified: a host whose certificate the client's roots do not
// vouch for is not sent the request, and the error says it was the
// certificate. The client's base is https, with no name, password, query,
// or fragment in it, not even a bare "?" or "#", and no escape anywhere: an
// escape the parser writes back the same way leaves no RawPath.
// The test host logs one TLS handshake error, "bad certificate", when the
// client refuses the certificate as intended. That line is no test failure.
func TestTheClientVerifiesTheHostsCertificate(t *testing.T) {
	h := newTestHost(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	c := h.client(t)
	c.http.Transport.(*http.Transport).TLSClientConfig.RootCAs = nil
	_, err := c.Do(t.Context(), Request{Method: "GET", Path: "repos/o/n", Credential: "tok-123"})
	if err == nil || !strings.Contains(err.Error(), "gave no answer") || !(strings.Contains(err.Error(), "certificate") || strings.Contains(err.Error(), "x509")) {
		t.Errorf("a host the system's roots do not vouch for: err = %v, want the certificate named", err)
	}
	if err != nil && strings.Contains(err.Error(), "tok-123") {
		t.Errorf("the token is in the error: %v", err)
	}
	if tls := c.http.Transport.(*http.Transport).TLSClientConfig; tls.InsecureSkipVerify {
		t.Error("the client skips verification")
	}
	if got := h.asked(); len(got) != 0 {
		t.Errorf("the request reached a host whose certificate was not verified: %+v", got)
	}
	for _, base := range []string{
		"http://api.github.com", "https://user:tok@api.github.com", "https://api.github.com?x=1", "api.github.com", "https://", "file:///etc",
		"https://api.github.com?", "https://api.github.com/?", "https://api.github.com#", "https://api.github.com/#x", "https://ghe.example.com/api%2Fv3", "https://ghe.example.com/%2e%2e/api",
		"https://ghe.example.com/api%20v3",
	} {
		if _, err := NewClient(base, "1.2.3"); err == nil || strings.Contains(err.Error(), "tok@") {
			t.Errorf("NewClient(%q): err = %v, want a refusal that does not repeat a password", base, err)
		}
	}
	for _, base := range []string{"https://api.github.com/", "https://ghe.example.com/api/v3"} {
		if _, err := NewClient(base, "1.2.3"); err != nil {
			t.Errorf("NewClient(%q): %v", base, err)
		}
	}
}

// A redirect on the host is followed, with the request's header and its
// credential; one to another host, or from https to http, is not, and is the
// answer.
func TestTheClientFollowsNoRedirectToAnotherHost(t *testing.T) {
	h := newTestHost(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/moved":
			http.Redirect(w, r, "/here", http.StatusMovedPermanently)
		case "/away":
			http.Redirect(w, r, "https://elsewhere.example/here", http.StatusFound)
		case "/down":
			http.Redirect(w, r, "http://127.0.0.1:443/here", http.StatusTemporaryRedirect)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		default:
			w.WriteHeader(200)
		}
	})
	c := h.client(t)
	header := http.Header{"X-Seen": {"yes"}}
	res, err := c.Do(t.Context(), Request{Method: "GET", Path: "moved", Header: header, Credential: "tok-123"})
	if err != nil || res.Status != 200 {
		t.Fatalf("a redirect on the host: %v, %v", res, err)
	}
	got := h.asked()
	if len(got) != 2 || got[1].Path != "/here" || got[1].Header.Get("Authorization") != "Bearer tok-123" || got[1].Header.Get("X-Seen") != "yes" {
		t.Errorf("the redirect on the host was not followed with its header: %+v", got)
	}
	for path, want := range map[string]int{"away": http.StatusFound, "down": http.StatusTemporaryRedirect} {
		before := len(h.asked())
		res, err := c.Do(t.Context(), Request{Method: "GET", Path: path, Header: header, Credential: "tok-123"})
		if err != nil || res.Status != want {
			t.Errorf("%s: %v, %v; want the redirect itself as the answer", path, res, err)
			continue
		}
		if n := len(h.asked()) - before; n != 1 {
			t.Errorf("%s: the host was asked %d times; the redirect was followed", path, n)
		}
		if loc := res.Header.Get("Location"); loc == "" {
			t.Errorf("%s: the answer does not say where the host pointed", path)
		}
	}
	before := len(h.asked())
	if res, err := c.Do(t.Context(), Request{Method: "GET", Path: "loop"}); err != nil || res.Status != http.StatusFound {
		t.Errorf("a redirect loop: %v, %v", res, err)
	}
	if n := len(h.asked()) - before; n != maxRedirects+1 {
		t.Errorf("a redirect loop was asked %d times, want %d", n, maxRedirects+1)
	}
}

// A redirect on the host that Go would follow with another method, a 301,
// 302, or 303 to a POST, which it follows as a GET with no body, is the
// answer; a 307 or 308 keeps the method and is followed with the body sent
// again.
func TestARedirectThatWouldChangeTheMethodIsTheAnswer(t *testing.T) {
	h := newTestHost(t, func(w http.ResponseWriter, r *http.Request) {
		if code, ok := strings.CutPrefix(r.URL.Path, "/redirect/"); ok {
			status, _ := strconv.Atoi(code)
			http.Redirect(w, r, "/here", status)
			return
		}
		w.WriteHeader(201)
	})
	c := h.client(t)
	body := []byte(`{"title":"t"}`)
	for _, rule := range []struct {
		name    string
		codes   []int
		follows bool
	}{
		{"a redirect that turns a POST into a GET is the answer", []int{301, 302, 303}, false},
		{"a redirect that keeps the method is followed with the body", []int{307, 308}, true},
	} {
		t.Run(rule.name, func(t *testing.T) {
			for _, code := range rule.codes {
				before := len(h.asked())
				res, err := c.Do(t.Context(), Request{Method: "POST", Path: "redirect/" + strconv.Itoa(code), Credential: "tok-123", Body: body})
				if err != nil {
					t.Fatalf("%d: %v", code, err)
				}
				got := h.asked()[before:]
				if !rule.follows {
					if res.Status != code || len(got) != 1 || res.Header.Get("Location") != "/here" {
						t.Errorf("%d on a POST: answered %d after %d requests (%+v); want the %d itself, its Location kept", code, res.Status, len(got), got, code)
					}
					continue
				}
				if res.Status != 201 || len(got) != 2 {
					t.Fatalf("%d on a POST: answered %d after %d requests; want it followed", code, res.Status, len(got))
				}
				if a := got[1]; a.Method != "POST" || a.Path != "/here" || string(a.Body) != string(body) || a.Header.Get("Authorization") != "Bearer tok-123" {
					t.Errorf("%d on a POST was followed as %s %s with %q and %q", code, a.Method, a.Path, a.Body, a.Header.Get("Authorization"))
				}
			}
		})
	}
}

// The proxy is the machine's, read from the proxy variables in either case
// and from nothing else of the environment: HTTPS_PROXY for an https request,
// none for a host NO_PROXY covers or for this machine. ALL_PROXY is not read,
// as Go's ProxyFromEnvironment does not read it.
func TestTheClientTakesTheProxyVariablesAndNothingElse(t *testing.T) {
	// The six names, written here and not taken from the code under test.
	six := []string{"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy"}
	if !slices.Equal(proxyVars, six) {
		t.Errorf("the client's proxy variables are %v, want %v", proxyVars, six)
	}
	for _, c := range []struct {
		name string
		env  map[string]string
		url  string
		want string
	}{
		{"none set", nil, "https://api.github.com/x", ""},
		{"https", map[string]string{"HTTPS_PROXY": "http://proxy.lan:3128"}, "https://api.github.com/x", "http://proxy.lan:3128"},
		{"lower case", map[string]string{"https_proxy": "http://lower.lan:3128"}, "https://api.github.com/x", "http://lower.lan:3128"},
		{"upper case first", map[string]string{"HTTPS_PROXY": "http://upper.lan:1", "https_proxy": "http://lower.lan:2"}, "https://api.github.com/x", "http://upper.lan:1"},
		{"no scheme", map[string]string{"HTTPS_PROXY": "proxy.lan:3128"}, "https://api.github.com/x", "http://proxy.lan:3128"},
		{"with a password", map[string]string{"HTTPS_PROXY": "http://srt:s3cret@localhost:50123"}, "https://api.github.com/x", "http://srt:s3cret@localhost:50123"},
		{"http only, for https", map[string]string{"HTTP_PROXY": "http://plain.lan:80"}, "https://api.github.com/x", ""},
		{"http, for http", map[string]string{"HTTP_PROXY": "http://plain.lan:80"}, "http://api.github.com/x", "http://plain.lan:80"},
		{"socks", map[string]string{"HTTPS_PROXY": "socks5://socks.lan:1080"}, "https://api.github.com/x", "socks5://socks.lan:1080"},
		{"socks, names resolved by the proxy", map[string]string{"https_proxy": "socks5h://socks.lan:1080"}, "https://api.github.com/x", "socks5h://socks.lan:1080"},
		{"all is not read", map[string]string{"ALL_PROXY": "socks5://socks.lan:1080"}, "https://api.github.com/x", ""},
		{"all is not read, lower case", map[string]string{"all_proxy": "socks5h://socks.lan:1080"}, "https://api.github.com/x", ""},
		{"all is not read, for http", map[string]string{"ALL_PROXY": "socks5://socks.lan:1080"}, "http://api.github.com/x", ""},
		{"https, all beside it", map[string]string{"ALL_PROXY": "socks5://socks.lan:1080", "HTTPS_PROXY": "http://proxy.lan:3128"}, "https://api.github.com/x", "http://proxy.lan:3128"},
		{"no proxy, the name", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "example.org, github.com"}, "https://api.github.com/x", ""},
		{"no proxy, lower case", map[string]string{"HTTPS_PROXY": "http://p:1", "no_proxy": "github.com"}, "https://api.github.com/x", ""},
		{"no proxy, under a dot", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": ".github.com"}, "https://github.com/x", "http://p:1"},
		{"no proxy, under a dot, a name under it", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": ".github.com"}, "https://api.github.com/x", ""},
		{"no proxy, a name that only ends alike", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "hub.com"}, "https://api.github.com/x", "http://p:1"},
		{"no proxy, every host", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "*"}, "https://api.github.com/x", ""},
		{"no proxy, the port", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "api.github.com:443"}, "https://api.github.com/x", ""},
		{"no proxy, another port", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "api.github.com:8443"}, "https://api.github.com/x", "http://p:1"},
		{"no proxy, a network", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "10.0.0.0/8"}, "https://10.1.2.3/x", ""},
		{"no proxy, an address", map[string]string{"HTTPS_PROXY": "http://p:1", "NO_PROXY": "192.0.2.7"}, "https://192.0.2.7/x", ""},
		{"this machine", map[string]string{"HTTPS_PROXY": "http://p:1"}, "https://127.0.0.1:8443/x", ""},
		{"this machine by name", map[string]string{"HTTPS_PROXY": "http://p:1"}, "https://localhost/x", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			var read []string
			getenv := func(name string) string {
				read = append(read, name)
				return c.env[name]
			}
			proxy, err := proxyFrom(getenv)
			if err != nil {
				t.Fatal(err)
			}
			u, _ := url.Parse(c.url)
			got, err := proxy(&http.Request{URL: u})
			if err != nil || (got == nil) != (c.want == "") || (got != nil && got.String() != c.want) {
				t.Errorf("proxy for %s = %v, %v; want %q", c.url, got, err, c.want)
			}
			for _, name := range read {
				if !slices.Contains(six, name) {
					t.Errorf("the client read %s of the environment; it reads the six proxy variables and nothing else", name)
				}
			}
		})
	}
	for _, value := range []string{"ftp://proxy.lan:21", "http://srt:s3cret@%zz"} {
		_, err := proxyFrom(func(name string) string { return map[string]string{"HTTPS_PROXY": value}[name] })
		if err == nil || !strings.Contains(err.Error(), "HTTPS_PROXY") || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("HTTPS_PROXY=%q: err = %v, want a refusal naming the variable and not its value", value, err)
		}
	}
	// NewClient reads them from saasy's own environment.
	for _, name := range six {
		t.Setenv(name, "")
	}
	t.Setenv("HTTPS_PROXY", "http://proxy.lan:3128")
	t.Setenv("ALL_PROXY", "socks5://socks.lan:1080")
	t.Setenv("all_proxy", "socks5://socks.lan:1080")
	c, err := NewClient(GitHubAPI, "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	proxy := c.http.Transport.(*http.Transport).Proxy
	u, _ := url.Parse(GitHubAPI + "/repos/o/n")
	if got, err := proxy(&http.Request{URL: u}); err != nil || got == nil || got.String() != "http://proxy.lan:3128" {
		t.Errorf("the client's proxy is %v, %v; want the one HTTPS_PROXY names", got, err)
	}
	u, _ = url.Parse("http://api.github.com/repos/o/n")
	if got, err := proxy(&http.Request{URL: u}); err != nil || got != nil {
		t.Errorf("the client's proxy for http is %v, %v; want none, ALL_PROXY being no proxy variable of saasy's", got, err)
	}
}

// The client's least TLS version is 1.2, read from its configuration: a
// handshake cannot tell it apart, Go's own floor being 1.2 as well.
func TestTheClientsLeastTLSVersionIs12(t *testing.T) {
	c, err := NewClient(GitHubAPI, "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.http.Transport.(*http.Transport).TLSClientConfig.MinVersion; got != tls.VersionTLS12 {
		t.Errorf("the client's least TLS version is %#x, want %#x (TLS 1.2)", got, tls.VersionTLS12)
	}
}

// A redirect loop on the host is followed 5 times, and the 6th redirect is the
// answer: the host is asked 6 times.
func TestARedirectLoopIsFollowedFiveTimes(t *testing.T) {
	h := newTestHost(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop", http.StatusFound)
	})
	res, err := h.client(t).Do(t.Context(), Request{Method: "GET", Path: "loop"})
	if err != nil || res.Status != http.StatusFound {
		t.Fatalf("a redirect loop: %v, %v; want the last redirect as the answer", res, err)
	}
	if n := len(h.asked()); n != 6 {
		t.Errorf("a redirect loop was asked %d times, want 6", n)
	}
}
