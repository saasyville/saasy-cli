package codehost

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/runner"
)

// Client is the one HTTP client saasy talks to a code host with. Every
// adapter makes its requests through one, so what a call to the host must
// keep is settled here once: a request's body travels in the request and
// never in its path, a path that is not plain segments is refused before
// anything is sent, and the status is the response's own. A request is
// bounded in time and an answer in size. Of saasy's environment the client
// reads the proxy variables and nothing else: no stored login, no netrc, no
// cookie. TLS is verified against the system's roots, and a redirect to
// another host is not followed.
type Client struct {
	// base is the API's root, https://<host>[/<path>] with no slash at the
	// end; userAgent names saasy and its version.
	base      string
	userAgent string
	http      *http.Client
	// timeout bounds one request, its answer read whole included;
	// requestTimeout but in tests.
	timeout time.Duration
}

// requestTimeout bounds one request.
const requestTimeout = 60 * time.Second

// MaxAnswer bounds what is kept of one answer, in bytes.
const MaxAnswer = 1 << 20

// maxRedirects bounds the redirects followed on the one host.
const maxRedirects = 5

// proxyVars are the variables of saasy's environment the client reads, each
// in both cases: a machine that reaches the network through a proxy says so
// here. They are the ones Go's ProxyFromEnvironment reads, and gh, which made
// these requests before, with it; ALL_PROXY is not among them
// (.saasy/blueprints/knowledge/gotchas.md). Nothing else of the environment
// is read.
var proxyVars = []string{"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy"}

// NewClient is a client of the API at base, an https URL with no query or
// fragment and no "%" anywhere in it, whose User-Agent names saasy at
// version. The proxy variables are read now.
func NewClient(base, version string) (*Client, error) {
	u, err := url.Parse(base)
	// A request's URL is the base and its path joined as text, so a "?" or a
	// "#" in the base, even with nothing after it, would make the path a query
	// or a fragment; a bare "#" leaves no mark on the parsed URL. A "%" is
	// refused wherever it stands: an escape the parser would write the same
	// way leaves no RawPath behind it.
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(base, "?#%") {
		shown := "the address given"
		if err == nil {
			shown = fmt.Sprintf("%q", u.Redacted())
		}
		return nil, fmt.Errorf("%s is not the root of a code host's API: saasy reaches a code host at an https URL with no name, password, query, fragment, or escape (%%) in it", shown)
	}
	proxy, err := proxyFrom(os.Getenv)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		Proxy:                  proxy,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    15 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
		IdleConnTimeout:        90 * time.Second,
	}
	c := &Client{
		base:      strings.TrimSuffix(base, "/"),
		userAgent: "saasy/" + agentVersion(version),
		timeout:   requestTimeout,
	}
	c.http = &http.Client{Transport: transport, CheckRedirect: sameHost}
	return c, nil
}

// NewClientThrough is NewClient with its connections made by dial, the
// host's certificate checked against roots alone, and no proxy: how the
// tests of the adapters and of the daemon's poll play a host over an
// in-memory pipe, since a session's boundary and the gate's refuse a port on
// this machine (.saasy/blueprints/knowledge/gotchas.md). saasy's commands
// call NewClient.
func NewClientThrough(base, version string, dial func(ctx context.Context, network, addr string) (net.Conn, error), roots *x509.CertPool) (*Client, error) {
	c, err := NewClient(base, version)
	if err != nil {
		return nil, err
	}
	tr := c.http.Transport.(*http.Transport)
	tr.DialContext, tr.Proxy, tr.TLSClientConfig.RootCAs = dial, nil, roots
	return c, nil
}

// sameHost follows a redirect on the host the request was made to, and
// returns any other as the answer: the credential is sent to the host it was
// meant for and to no other, and a person reads where the host pointed (the
// adapter's message names it). A redirect that would change the method is the
// answer too: Go follows a 301, 302, or 303 to anything but a GET as a GET
// with no body, which would ask something else than was asked; a 307 or 308
// keeps the method and sends the body again.
func sameHost(req *http.Request, via []*http.Request) error {
	first := via[0]
	if req.URL.Scheme != first.URL.Scheme || !strings.EqualFold(req.URL.Host, first.URL.Host) || req.Method != first.Method || len(via) > maxRedirects {
		return http.ErrUseLastResponse
	}
	return nil
}

// agentVersion is version as a User-Agent may carry it.
func agentVersion(version string) string {
	v := strings.Map(func(r rune) rune {
		if r < 0x80 && (r == '.' || r == '-' || r == '+' || r == '_' || ('0' <= r && r <= '9') || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z')) {
			return r
		}
		return '-'
	}, version)
	if v == "" {
		return "unknown"
	}
	return v
}

// Request is one request to a code host.
type Request struct {
	Method string
	// Path is under the client's base, with no slash at its start, made of
	// plain segments only (checkPath). Nothing of a ticket or a Builder is
	// ever in it: what they wrote travels in Body.
	Path string
	// Query is the request's query, which the client encodes; nil for none.
	// It holds what the adapter made, a page's number or a time, and nothing
	// of a ticket or a Builder.
	Query url.Values
	// Header is sent with the request. It holds no Authorization: a request
	// that carries one is refused.
	Header http.Header
	// Credential is sent as "Authorization: Bearer <credential>", the one
	// scheme saasy sends a host its tokens with; "" for none. Do puts it on
	// the request last, so a Request printed or logged shows no token.
	Credential runner.Secret
	// Body is the request's body as it is sent; nil for none.
	Body []byte
}

// Response is a code host's answer.
type Response struct {
	// Status is the response's own status code.
	Status int
	Header http.Header
	// Body is the answer, at most MaxAnswer bytes. Cut is true when the host
	// sent more and the rest was dropped; Note says so.
	Body []byte
	Cut  bool
}

// Note is a line that says the answer was cut, or "" when it is whole.
func (r *Response) Note() string {
	if !r.Cut {
		return ""
	}
	return fmt.Sprintf("the answer was longer than %d bytes, and only its first %d were kept", MaxAnswer, MaxAnswer)
}

// segmentRe is one segment of a request's path: the letters, digits, and
// marks a host's names and saasy's branches are made of, an escaped slash,
// which GitLab's project paths take, and an escaped square bracket, which a
// GitHub App's bot's login, <slug>[bot], holds. A bracket is no separator and
// climbs nowhere, so the pieces checkPath holds to are the same.
var segmentRe = regexp.MustCompile(`^(?:[A-Za-z0-9._-]|%2[Ff]|%5[BbDd])+$`)

// methods are the methods a request may have.
var methods = []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete}

// escapedSlash is the escaped slash in either case, as a slash.
var escapedSlash = strings.NewReplacer("%2F", "/", "%2f", "/")

// checkPath refuses a path that is not plain segments: one that is empty,
// starts or ends with a slash, holds an empty segment, a segment of dots
// alone, or a character outside segmentRe (a space, a query, a fragment, an
// escape but the slash's and the square brackets'). A host that takes an
// escaped slash reads it as a slash, so each piece of a segment between
// escaped slashes is held to the same rule: `group%2F..%2Fadmin` climbs as
// `group/../admin` would. The adapters build paths from names they checked
// already; this is the client's own refusal of anything else.
func checkPath(path string) error {
	refused := fmt.Errorf("the request's path %q is not plain segments, so it was not sent: a path holds names a host gives and saasy checked, and anything a ticket or a Builder wrote goes in the request's body", clip(path))
	for _, seg := range strings.Split(path, "/") {
		if !segmentRe.MatchString(seg) {
			return refused
		}
		for _, piece := range strings.Split(escapedSlash.Replace(seg), "/") {
			if strings.Trim(piece, ".") == "" {
				return refused
			}
		}
	}
	return nil
}

// Do sends one request and reads its answer. The error is non-nil when no
// answer was read: the request was refused before it was sent, it could not
// be made, it did not finish in time, or the answer broke off. An answer with
// any status is an answer, and the caller judges it.
func (c *Client) Do(ctx context.Context, r Request) (*Response, error) {
	what := r.Method + " /" + r.Path
	if !slices.Contains(methods, r.Method) {
		return nil, fmt.Errorf("a request with the method %q was not sent: a code host is asked with %s", clip(r.Method), strings.Join(methods, ", "))
	}
	if err := checkPath(r.Path); err != nil {
		return nil, err
	}
	for name := range r.Header {
		if http.CanonicalHeaderKey(name) == "Authorization" {
			return nil, fmt.Errorf("%s was not sent: it carried an Authorization header of its own, and a credential goes in the request's Credential, which the client puts on the request itself", what)
		}
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	var body io.Reader
	if r.Body != nil {
		body = bytes.NewReader(r.Body)
	}
	target := c.base + "/" + r.Path
	if len(r.Query) > 0 {
		target += "?" + r.Query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, target, body)
	if err != nil {
		return nil, fmt.Errorf("%s could not be made: %w", what, err)
	}
	for name, values := range r.Header {
		for _, v := range values {
			req.Header.Add(name, v)
		}
	}
	req.Header.Set("User-Agent", c.userAgent)
	if r.Credential != "" {
		req.Header.Set("Authorization", "Bearer "+r.Credential.Reveal())
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, c.failed(parent, ctx, what, "gave no answer", err)
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(res.Body, MaxAnswer+1))
	if err != nil {
		return nil, c.failed(parent, ctx, what, fmt.Sprintf("answered %d and its answer broke off", res.StatusCode), err)
	}
	out := &Response{Status: res.StatusCode, Header: res.Header, Body: answer}
	if len(answer) > MaxAnswer {
		out.Body, out.Cut = answer[:MaxAnswer], true
	}
	return out, nil
}

// failed says why a request has no answer: the run was stopped, the request
// ran past its bound, or what went wrong on the way.
func (c *Client) failed(parent, ctx context.Context, what, how string, err error) error {
	switch {
	case parent.Err() != nil:
		return fmt.Errorf("%s was stopped: %w", what, parent.Err())
	case ctx.Err() != nil:
		return fmt.Errorf("%s did not finish in %s", what, c.timeout)
	}
	// The URL is the client's base and a checked path: said once, not twice.
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("%s %s: %v", what, how, err)
}

// proxyFrom reads the proxy variables through getenv and returns the proxy
// for a request: HTTPS_PROXY for an https URL and HTTP_PROXY for an http
// one, and none for a host NO_PROXY names or for this machine. Each is read
// upper case first, then lower case. A value with no scheme is taken as
// http://<value>.
func proxyFrom(getenv func(string) string) (func(*http.Request) (*url.URL, error), error) {
	read := func(name string) (*url.URL, error) {
		v := getenv(name)
		if v == "" {
			v = getenv(strings.ToLower(name))
		}
		if v == "" {
			return nil, nil
		}
		u, err := url.Parse(v)
		if err != nil || u.Scheme == "" || u.Host == "" {
			if u, err = url.Parse("http://" + v); err != nil || u.Host == "" {
				// The value is not shown: a proxy's address may hold a password.
				return nil, fmt.Errorf("%s does not hold a proxy's address that saasy can read (http://host:port, or socks5://host:port)", name)
			}
		}
		switch u.Scheme {
		case "http", "https", "socks5", "socks5h":
		default:
			return nil, fmt.Errorf("%s names a proxy of the scheme %q; saasy reaches a proxy over http, https, socks5, or socks5h", name, clip(u.Scheme))
		}
		return u, nil
	}
	byScheme := map[string]*url.URL{}
	for scheme, name := range map[string]string{"https": "HTTPS_PROXY", "http": "HTTP_PROXY"} {
		u, err := read(name)
		if err != nil {
			return nil, err
		}
		byScheme[scheme] = u
	}
	no := getenv("NO_PROXY")
	if no == "" {
		no = getenv("no_proxy")
	}
	skip := noProxy(no)
	return func(req *http.Request) (*url.URL, error) {
		proxy := byScheme[req.URL.Scheme]
		if proxy == nil || skip(req.URL) {
			return nil, nil
		}
		return proxy, nil
	}, nil
}

// noProxy reads NO_PROXY: comma-separated entries, each `*` for every host,
// an address or a network (10.0.0.0/8), or a name, which covers the name and
// every name under it, or with a dot at its start only the names under it.
// An address or a name may carry a port, and then covers that port alone.
// This machine is never reached through a proxy.
func noProxy(list string) func(*url.URL) bool {
	type rule struct {
		name, port string
		ip         net.IP
		network    *net.IPNet
		under      bool
	}
	var rules []rule
	all := false
	for _, entry := range strings.Split(strings.ToLower(list), ",") {
		entry = strings.TrimSpace(entry)
		switch {
		case entry == "":
			continue
		case entry == "*":
			all = true
			continue
		}
		if _, network, err := net.ParseCIDR(entry); err == nil {
			rules = append(rules, rule{network: network})
			continue
		}
		name, port := entry, ""
		if h, p, err := net.SplitHostPort(entry); err == nil {
			name, port = h, p
		}
		name = strings.TrimSuffix(strings.Trim(name, "[]"), ".")
		if ip := net.ParseIP(name); ip != nil {
			rules = append(rules, rule{ip: ip, port: port})
			continue
		}
		r := rule{port: port}
		if strings.HasPrefix(name, "*.") || strings.HasPrefix(name, ".") {
			r.under = true
			name = strings.TrimPrefix(strings.TrimPrefix(name, "*"), ".")
		}
		if r.name = name; name != "" {
			rules = append(rules, r)
		}
	}
	return func(u *url.URL) bool {
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		port := u.Port()
		if port == "" {
			port = map[string]string{"https": "443", "http": "80"}[u.Scheme]
		}
		ip := net.ParseIP(host)
		if all || host == "localhost" || strings.HasSuffix(host, ".localhost") || (ip != nil && ip.IsLoopback()) {
			return true
		}
		for _, r := range rules {
			switch {
			case r.network != nil:
				if ip != nil && r.network.Contains(ip) {
					return true
				}
			case r.port != "" && r.port != port:
			case r.ip != nil:
				if ip != nil && r.ip.Equal(ip) {
					return true
				}
			case r.under:
				if strings.HasSuffix(host, "."+r.name) {
					return true
				}
			case host == r.name || strings.HasSuffix(host, "."+r.name):
				return true
			}
		}
		return false
	}
}
