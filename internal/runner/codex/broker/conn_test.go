package broker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/runner"
)

// A connection is taken from the runtime's process alone, of saasy's own user,
// and none before it is named; CONNECT api.openai.com:443 alone, within 16
// KiB and the handshake's wait, the bytes behind it the TLS stream's start;
// the run's leaf to a ClientHello for api.openai.com alone, resumed or not,
// HTTP/1.1 alone; every request's Host api.openai.com; the socket b/<8
// hex>.sock under the root, 0600 in a 0700 folder, under the limit, and gone
// at the stop, which the end of Start's context makes too.
func TestTheBrokerTakesOnlyTheRunsRuntime(t *testing.T) {
	const connect = "CONNECT api.openai.com:443 HTTP/1.1\r\nHost: api.openai.com:443\r\n\r\n"
	closed := func(w *world) bool {
		_, err := w.first(connect)
		return err != nil
	}
	for name, edit := range map[string]func(w *world){
		"a peer before the runtime is named": func(*world) {},
		"a peer of another process":          func(w *world) { _ = w.p.Runtime(os.Getpid() + 1) },
		"a peer of another user": func(w *world) {
			_ = w.p.Runtime(os.Getpid())
			w.p.uid.Store(int64(os.Getuid() + 1))
		},
	} {
		w := started(t, answers(""), nil)
		edit(w)
		if !closed(w) {
			t.Errorf("%s: the connection is taken", name)
		}
		if lines := w.lines(); len(lines) != 1 || lines[0].Kind != KindPeer || lines[0].Why == "" {
			t.Errorf("%s: the record has %+v", name, lines)
		}
	}

	w := newWorld(t, answers(""), nil)
	if resp, err := w.first(connect); err != nil || resp.StatusCode != http.StatusOK || resp.Status != "200 Connection Established" {
		t.Fatalf("the runtime's CONNECT: %v, %v", resp, err)
	}
	socketAt := func(root, socket string) {
		t.Helper()
		dir, err := os.Lstat(filepath.Join(root, "b"))
		if !regexp.MustCompile(`^`+regexp.QuoteMeta(root)+`/b/[0-9a-f]{8}\.sock$`).MatchString(socket) || len(socket) >= sunPathMax {
			t.Errorf("the socket's path: %s", socket)
		}
		if err != nil || !dir.IsDir() || dir.Mode().Perm() != 0o700 {
			t.Errorf("the socket's folder: %v, %v", dir, err)
		}
	}
	socketAt(w.s.Root, w.p.Socket())
	for name, text := range map[string]string{
		"a plain request":         "GET http://api.openai.com/v1/models HTTP/1.1\r\nHost: api.openai.com\r\n\r\n",
		"another host":            "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n",
		"the plan login's host":   "CONNECT chatgpt.com:443 HTTP/1.1\r\nHost: chatgpt.com:443\r\n\r\n",
		"a host under the API's":  "CONNECT eu.api.openai.com:443 HTTP/1.1\r\nHost: eu.api.openai.com:443\r\n\r\n",
		"another port":            "CONNECT api.openai.com:80 HTTP/1.1\r\nHost: api.openai.com:80\r\n\r\n",
		"another Host":            "CONNECT api.openai.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n",
		"HTTP/1.0":                "CONNECT api.openai.com:443 HTTP/1.0\r\nHost: api.openai.com:443\r\n\r\n",
		"past 16 KiB":             "CONNECT api.openai.com:443 HTTP/1.1\r\nHost: api.openai.com:443\r\nX-Pad: " + strings.Repeat("a", connectMax) + "\r\n\r\n",
		"the host in capitals":    "CONNECT API.OPENAI.COM:443 HTTP/1.1\r\nHost: API.OPENAI.COM:443\r\n\r\n",
		"the host with its dot":   "CONNECT api.openai.com.:443 HTTP/1.1\r\nHost: api.openai.com.:443\r\n\r\n",
		"the host by its address": "CONNECT 162.159.140.245:443 HTTP/1.1\r\nHost: 162.159.140.245:443\r\n\r\n",
	} {
		if resp, err := w.first(text); err != nil || resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %v, %v", name, resp, err)
		}
	}

	// The runtime may send the ClientHello behind the CONNECT, before the
	// 200: it is the TLS stream's start.
	c := &eager{Conn: w.dial(), head: connect}
	c.br = bufio.NewReader(c.Conn)
	tc := tls.Client(c, w.tlsConf())
	if err := tc.Handshake(); err != nil || !c.answered {
		t.Fatalf("a ClientHello behind the CONNECT: %v (CONNECT answered: %v)", err, c.answered)
	}
	if state := tc.ConnectionState(); state.NegotiatedProtocol != "http/1.1" {
		t.Errorf("a client offering h2 and HTTP/1.1 is given %q", state.NegotiatedProtocol)
	}

	// A client that would resume its session under another name: a resumed
	// handshake does not call GetCertificate, so the broker issues no ticket.
	cache := &anyName{}
	trusting := w.tlsConf()
	trusting.ClientSessionCache = cache
	resuming := &http.Client{Transport: &http.Transport{DialTLSContext: func(context.Context, string, string) (net.Conn, error) { return w.tunnel(trusting) }}}
	if resp, err := resuming.Get("https://" + Host + "/"); err != nil {
		t.Fatal(err)
	} else {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	for name, conf := range map[string]*tls.Config{
		"a ClientHello for another server":         {ServerName: "example.com", InsecureSkipVerify: true},
		"a ClientHello for the plan login's host":  {ServerName: "chatgpt.com", InsecureSkipVerify: true},
		"a ClientHello naming no server":           {InsecureSkipVerify: true},
		"a client offering h2 alone":               {ServerName: Host, InsecureSkipVerify: true, NextProtos: []string{"h2"}},
		"a session resumed under another server's": {ServerName: "example.com", InsecureSkipVerify: true, ClientSessionCache: cache, Time: trusting.Time},
	} {
		if _, err := w.tunnel(conf); err == nil {
			t.Errorf("%s: the handshake is made", name)
		}
	}
	// A connection that sends no CONNECT within the handshake's wait.
	slow := newWorld(t, answers(""), func(s *Setup) { s.wait = 200 * time.Millisecond })
	idle := slow.dial()
	_ = idle.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := idle.Read(make([]byte, 1)); err != io.EOF {
		t.Errorf("a connection that sends nothing is not closed at the wait: %v", err)
	}

	for _, host := range []string{"example.com", "chatgpt.com"} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+Host+modelsPath, nil)
		req.Host = host
		resp, err := w.client().Do(req)
		if err != nil || resp.StatusCode != http.StatusForbidden || len(w.host.Asked()) != 0 {
			t.Errorf("a request whose Host is %s: %v, %v, upstream asked %d", host, resp, err, len(w.host.Asked()))
		}
	}
	// The five handshakes refused, and the first tunnel's, which no
	// ClientHello followed and the stop cut short.
	lines := w.lines()
	kinds := map[string]int{}
	for _, l := range lines {
		kinds[l.Kind]++
	}
	if kinds[KindConnect] != 11 || kinds[KindTLS] != 6 || kinds[KindHost] != 2 {
		t.Errorf("the record's refusals: %v", kinds)
	}

	// The end of Start's context stops the broker, its listener closed.
	ctx, cancel := context.WithCancel(t.Context())
	s := w.s
	s.Root, s.RunDir, s.listen = shortRoot(t), t.TempDir(), func(string) (net.Listener, error) { return newTunnels(), nil }
	ended, err := Start(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-ended.ln.(*tunnels).done:
	case <-time.After(5 * time.Second):
		t.Error("the end of Start's context leaves the broker listening")
	}

	// A config root too long for a socket's path is refused before anything
	// is made, naming the limit.
	long := filepath.Join(t.TempDir(), strings.Repeat("r", sunPathMax))
	s = w.s
	s.Root, s.RunDir = long, t.TempDir()
	if _, err := Start(t.Context(), s); err == nil || !strings.Contains(err.Error(), "must be under") {
		t.Errorf("a root too long for the socket: %v", err)
	}

	// The socket itself, which a session's boundary refuses to bind.
	s = w.s
	s.Root, s.RunDir, s.listen = shortRoot(t), t.TempDir(), nil
	p, err := Start(t.Context(), s)
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Logf("the socket cannot be bound here (%v): its file's mode and removal are proven from a terminal", err)
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Stop() })
	socket := p.Socket()
	socketAt(s.Root, socket)
	if file, err := os.Lstat(socket); err != nil || file.Mode().Type() != fs.ModeSocket || file.Mode().Perm() != 0o600 {
		t.Errorf("the socket's file: %v, %v", file, err)
	}
	if err := p.Runtime(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(conn, connect)
	if resp, err := http.ReadResponse(bufio.NewReader(conn), nil); err != nil || resp.StatusCode != http.StatusOK {
		t.Errorf("a CONNECT over the socket: %v, %v", resp, err)
	}
	conn.Close()
	p.Stop()
	if _, err := os.Lstat(socket); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the socket is left at the stop: %v", err)
	}
}

// plainSetup is a setup the broker starts on, its socket a listener of no
// file and its log discarded, which a row edits.
func plainSetup(t *testing.T) Setup {
	t.Helper()
	run := t.TempDir()
	return Setup{
		RunID: "4bc6ae38-7bb5-4074-8000-d92025d8df5a", Root: shortRoot(t), RunDir: run,
		Account: "keyed", Key: runner.Secret(testKey),
		Model: model, Effort: "high", MaxTurns: 20, MaxBudgetUSD: 20, Bound: 2 * time.Hour,
		Marker: filepath.Join(run, "loaded"), MarkerWait: 3 * time.Second,
		Now:    func() time.Time { return testNow },
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		listen: func(string) (net.Listener, error) { return newTunnels(), nil },
	}
}

// The broker's start refuses a setup with no run ID; a relative config root,
// run directory, or marker; an account's name that is not one; a key and
// tokens both, or neither; a key with a space, a tab, a line break, or a NUL
// in it; a model that is not one, or an effort the model does not take; and a
// turn cap, a bound, or a wait for the marker of zero. The setup every row
// edits starts.
func TestTheBrokersStartRefusesASetupItCannotRunOn(t *testing.T) {
	p, err := Start(t.Context(), plainSetup(t))
	if err != nil {
		t.Fatalf("the setup the rows edit: %v", err)
	}
	p.Stop()
	const (
		absolute = "must be absolute paths"
		account  = "it needs the account's name, and either its API key, with no white space in it, or its sign-in's tokens, not both"
		above    = "its turn cap, dollar cap, bound, and wait for the marker must each be above zero"
	)
	for _, c := range []struct {
		row  string
		edit func(*Setup)
		says string
	}{
		{"no run ID", func(s *Setup) { s.RunID = "" }, "the broker is not started: it has no run ID"},
		{"a relative config root", func(s *Setup) { s.Root = "sb-root" }, absolute},
		{"a relative run directory", func(s *Setup) { s.RunDir = "run" }, absolute},
		{"a relative marker", func(s *Setup) { s.Marker = "loaded" }, absolute},
		{"an account's name in capitals", func(s *Setup) { s.Account = "Keyed" }, account},
		{"no account's name", func(s *Setup) { s.Account = "" }, account},
		{"a key and tokens both", func(s *Setup) { s.Tokens = &folderTokens{now: "the-plans-access-token"} }, account},
		{"neither a key nor tokens", func(s *Setup) { s.Key = "" }, account},
		{"a key with a space", func(s *Setup) { s.Key = testKey + " x" }, account},
		{"a key with a tab", func(s *Setup) { s.Key = testKey + "\tx" }, account},
		{"a key with a line feed", func(s *Setup) { s.Key = testKey + "\n" }, account},
		{"a key with a carriage return", func(s *Setup) { s.Key = testKey + "\r" }, account},
		{"a key with a NUL", func(s *Setup) { s.Key = testKey + "\x00" }, account},
		{"a model that is not one", func(s *Setup) { s.Model = "not a model" }, `model "not a model" and effort "high" must be a model`},
		{"an effort the model does not take", func(s *Setup) { s.Effort = "minimal" }, `model "gpt-6-astra" and effort "minimal" must be a model`},
		{"no turn cap", func(s *Setup) { s.MaxTurns = 0 }, above},
		{"no bound", func(s *Setup) { s.Bound = 0 }, above},
		{"no wait for the marker", func(s *Setup) { s.MarkerWait = 0 }, above},
	} {
		s := plainSetup(t)
		c.edit(&s)
		p, err := Start(t.Context(), s)
		if p != nil {
			p.Stop()
		}
		if err == nil || !strings.Contains(err.Error(), "is not started") || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v; want it refused with %q", c.row, err, c.says)
		}
	}
}

// A CONNECT is read within 16 KiB: one of 16384 bytes, its header whole, is
// answered 200, and one of 16385 is refused.
func TestTheBrokerReadsACONNECTOf16KiBAndNoMore(t *testing.T) {
	connectOf := func(size int) string {
		head, end := "CONNECT api.openai.com:443 HTTP/1.1\r\nHost: api.openai.com:443\r\nX-Pad: ", "\r\n\r\n"
		return head + strings.Repeat("a", size-len(head)-len(end)) + end
	}
	w := newWorld(t, answers(""), nil)
	for _, c := range []struct{ size, status int }{{16384, http.StatusOK}, {16385, http.StatusForbidden}} {
		text := connectOf(c.size)
		if resp, err := w.first(text); err != nil || resp.StatusCode != c.status {
			t.Errorf("a CONNECT of %d bytes: %v, %v; want %d", len(text), resp, err, c.status)
		}
	}
}

// A broker's socket's path must be under 104 bytes on macOS, 108 on Linux: a
// config root that puts it one byte under the limit starts, and one that puts
// it at the limit is refused, naming both.
func TestTheBrokersSocketPathMustBeUnderTheSystemsLimit(t *testing.T) {
	limit := map[string]int{"darwin": 104, "linux": 108}[runtime.GOOS]
	if limit == 0 {
		t.Skipf("no limit of a Unix socket's path is known on %s", runtime.GOOS)
	}
	base := shortRoot(t)
	// The socket is b/<8 hex>.sock under the root: 16 bytes past it.
	rootFor := func(socket int) string {
		pad := socket - 16 - len(base) - 1
		if pad < 1 {
			t.Skipf("the temporary folder %s is too long a path to put a socket's at %d bytes", base, socket)
		}
		return filepath.Join(base, strings.Repeat("r", pad))
	}
	s := plainSetup(t)
	s.Root = rootFor(limit - 1)
	if err := os.Mkdir(s.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	p, err := Start(t.Context(), s)
	if err != nil {
		t.Fatalf("a socket's path of %d bytes: %v", limit-1, err)
	}
	if socket := p.Socket(); len(socket) != limit-1 {
		t.Errorf("the socket's path %s is %d bytes; want %d", socket, len(socket), limit-1)
	}
	p.Stop()
	s = plainSetup(t)
	s.Root = rootFor(limit)
	want := fmt.Sprintf("is %d bytes, and a Unix socket's must be under %d here", limit, limit)
	if _, err := Start(t.Context(), s); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("a socket's path of %d bytes: %v; want %q", limit, err, want)
	}
}

// deadlines is the broker's end of a socket pair, keeping each deadline the
// broker sets on the connection whole.
type deadlines struct {
	*net.UnixConn
	mu  sync.Mutex
	set []time.Time
}

func (d *deadlines) SetDeadline(at time.Time) error {
	d.mu.Lock()
	d.set = append(d.set, at)
	d.mu.Unlock()
	return d.UnixConn.SetDeadline(at)
}

func (d *deadlines) kept() []time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.set)
}

// A connection's CONNECT and its TLS handshake are given 30 seconds together
// by default, the wait taken off once the handshake is made.
func TestTheCONNECTAndTheHandshakeAreGivenThirtySeconds(t *testing.T) {
	w := newWorld(t, answers(""), nil)
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	conn := func(fd int) *net.UnixConn {
		f := os.NewFile(uintptr(fd), "pair")
		defer f.Close()
		c, err := net.FileConn(f)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c.(*net.UnixConn)
	}
	ours, theirs := conn(fds[0]), &deadlines{UnixConn: conn(fds[1])}
	before := time.Now()
	if !w.pairs.push(theirs) {
		t.Fatal("the broker's listener is closed")
	}
	_ = ours.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(ours, "CONNECT api.openai.com:443 HTTP/1.1\r\nHost: api.openai.com:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if resp, err := http.ReadResponse(bufio.NewReader(ours), nil); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("the CONNECT: %v, %v", resp, err)
	}
	after := time.Now()
	if err := tls.Client(ours, w.tlsConf()).Handshake(); err != nil {
		t.Fatal(err)
	}
	if !eventually(func() bool { return len(theirs.kept()) >= 2 }) {
		t.Fatalf("the broker set %v on the connection", theirs.kept())
	}
	set := theirs.kept()
	if wait := set[0]; wait.Before(before.Add(30*time.Second)) || wait.After(after.Add(30*time.Second)) {
		t.Errorf("the CONNECT and the handshake are given until %s, %v after the CONNECT was sent; want 30s", wait.Format(time.RFC3339Nano), wait.Sub(before))
	}
	if !set[1].IsZero() {
		t.Errorf("after the handshake the connection is given until %s; want no deadline", set[1])
	}
}

// The broker's server waits a minute for a request's headers and two for an
// idle connection, and takes at most 64 KiB of headers; and it never speaks
// HTTP/2: a client that offers h2 alone, or h2 and HTTP/1.1, is refused or
// given HTTP/1.1, and HTTP/2's preface on a tunnel is answered in HTTP/1.1.
func TestTheBrokersServerBoundsItsWaitsAndHeadersAndSpeaksNoHTTP2(t *testing.T) {
	w := newWorld(t, answers(""), nil)
	if srv := w.p.srv; srv.ReadHeaderTimeout != time.Minute || srv.IdleTimeout != 2*time.Minute || srv.MaxHeaderBytes != 64<<10 {
		t.Errorf("the server waits %v for a request's headers and %v for an idle connection, and takes %d bytes of headers; want 1m0s, 2m0s, and 65536",
			srv.ReadHeaderTimeout, srv.IdleTimeout, srv.MaxHeaderBytes)
	}
	made := 0
	for _, offered := range [][]string{{"h2"}, {"h2", "http/1.1"}} {
		conf := w.tlsConf()
		conf.NextProtos = offered
		tc, err := w.tunnel(conf)
		if err != nil {
			continue
		}
		made++
		if proto := tc.ConnectionState().NegotiatedProtocol; proto != "http/1.1" {
			t.Errorf("a client offering %v is given %q", offered, proto)
		}
		_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
		_, _ = io.WriteString(tc, "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n")
		head := make([]byte, len("HTTP/1.1 "))
		if _, err := io.ReadFull(tc, head); err != nil || string(head) != "HTTP/1.1 " {
			t.Errorf("a client offering %v: HTTP/2's preface is answered %q, %v", offered, head, err)
		}
		tc.Close()
	}
	if made == 0 {
		t.Error("no client offering h2 made its handshake, one offering HTTP/1.1 too among them")
	}
}

// eager is the runtime's side of a connection that sends what TLS writes
// first behind the CONNECT, in one write, and reads the 200 before the TLS
// stream.
type eager struct {
	net.Conn
	head     string
	br       *bufio.Reader
	answered bool
}

func (c *eager) Write(b []byte) (int, error) {
	if c.head != "" {
		all := append([]byte(c.head), b...)
		c.head = ""
		n, err := c.Conn.Write(all)
		return max(n-(len(all)-len(b)), 0), err
	}
	return c.Conn.Write(b)
}

func (c *eager) Read(b []byte) (int, error) {
	if !c.answered {
		resp, err := http.ReadResponse(c.br, nil)
		if err != nil || resp.StatusCode != http.StatusOK {
			return 0, errors.New("the CONNECT was not answered 200")
		}
		c.answered = true
	}
	return c.br.Read(b)
}

// anyName is a client's session cache that offers the last session it was
// given to a server of any name, as a client resuming under another name
// would.
type anyName struct {
	mu    sync.Mutex
	state *tls.ClientSessionState
}

func (c *anyName) Get(string) (*tls.ClientSessionState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state, c.state != nil
}

func (c *anyName) Put(_ string, s *tls.ClientSessionState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s != nil {
		c.state = s
	}
}

// The run's CA, ECDSA P-256, valid from a little before now for the run's
// bound and an hour, constrained to api.openai.com by a critical extension
// that excludes every IP, its path length 0, so that a client trusting it
// alone takes the broker's leaf, for api.openai.com alone, and no leaf for
// another name, chatgpt.com among them, or an IP signed by the same key; its
// certificate alone written, and no key anywhere the broker wrote.
func TestTheRunsCAIsConstrainedAndHeldInMemory(t *testing.T) {
	ca, err := newCA(testNow, 2*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	cert := ca.cert
	if pub, ok := cert.PublicKey.(*ecdsa.PublicKey); !ok || pub.Curve != elliptic.P256() {
		t.Errorf("the CA's key is %T", cert.PublicKey)
	}
	if !cert.NotBefore.Equal(testNow.Add(-caSkew)) || !cert.NotAfter.Equal(testNow.Add(3*time.Hour)) {
		t.Errorf("the CA is valid from %s to %s", cert.NotBefore, cert.NotAfter)
	}
	if !cert.IsCA || cert.MaxPathLen != 0 || !cert.MaxPathLenZero || cert.KeyUsage != x509.KeyUsageCertSign {
		t.Errorf("the CA's basic constraints: CA %v, path length %d (zero %v), usage %v", cert.IsCA, cert.MaxPathLen, cert.MaxPathLenZero, cert.KeyUsage)
	}
	critical := false
	for _, ext := range cert.Extensions {
		if ext.Id.Equal(asn1.ObjectIdentifier{2, 5, 29, 30}) {
			critical = ext.Critical
		}
	}
	if !critical || !cert.PermittedDNSDomainsCritical || strings.Join(cert.PermittedDNSDomains, ",") != "api.openai.com" || len(cert.ExcludedIPRanges) != 2 ||
		cert.ExcludedIPRanges[0].String() != "0.0.0.0/0" || cert.ExcludedIPRanges[1].String() != "::/0" {
		t.Errorf("the CA's name constraints: critical %v, permitted %v, excluded %v", critical, cert.PermittedDNSDomains, cert.ExcludedIPRanges)
	}

	roots := x509.NewCertPool()
	roots.AddCert(cert)
	verify := func(leaf *x509.Certificate, name string, intermediates ...*x509.Certificate) error {
		pool := x509.NewCertPool()
		for _, c := range intermediates {
			pool.AddCert(c)
		}
		_, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: pool, DNSName: name, CurrentTime: testNow})
		return err
	}
	if err := verify(ca.leaf.Leaf, "api.openai.com"); err != nil || !slices.Equal(ca.leaf.Leaf.DNSNames, []string{"api.openai.com"}) || len(ca.leaf.Leaf.IPAddresses) != 0 {
		t.Errorf("the broker's leaf, for %v: %v", ca.leaf.Leaf.DNSNames, err)
	}
	for name, sign := range map[string]struct {
		names []string
		ips   []net.IP
		as    string
	}{
		"a leaf for another name":          {names: []string{"example.com"}, as: "example.com"},
		"a leaf for the plan login's host": {names: []string{"chatgpt.com"}, as: "chatgpt.com"},
		"a leaf for an IPv4":               {ips: []net.IP{net.IPv4(127, 0, 0, 1)}, as: "127.0.0.1"},
		"a leaf for an IPv6":               {ips: []net.IP{net.IPv6loopback}, as: "::1"},
	} {
		leaf, err := signLeaf(cert, ca.key, cert.NotBefore, cert.NotAfter, sign.names, sign.ips)
		if err != nil {
			t.Fatal(err)
		}
		if err := verify(leaf.Leaf, sign.as); err == nil {
			t.Errorf("%s signed by the CA's key is taken", name)
		}
	}
	// Path length 0: an intermediate the CA signed signs nothing a client takes.
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: serial(), NotBefore: cert.NotBefore, NotAfter: cert.NotAfter, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	middle, _ := x509.ParseCertificate(der)
	below, err := signLeaf(middle, key, cert.NotBefore, cert.NotAfter, []string{Host}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := verify(below.Leaf, Host, middle); err == nil {
		t.Error("a leaf below an intermediate the CA signed is taken")
	}

	// The broker's: a client trusting the file alone makes its handshake, and
	// nothing the broker wrote holds a key, the leaf's or the CA's own.
	var caKey []byte
	w := newWorld(t, answers(usage(10, 0, 0, 5, 0)), func(s *Setup) { s.sawCA = func(a *authority) { caKey = a.key.D.Bytes() } })
	if resp, _ := w.ask(nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("a request through the broker: %s", resp.Status)
	}
	raw, err := os.ReadFile(w.p.CACert())
	block, rest := pem.Decode(raw)
	if err != nil || filepath.Dir(w.p.CACert()) != w.s.RunDir || block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		t.Fatalf("%s holds more than the CA's certificate: %v", w.p.CACert(), err)
	}
	served, err := w.p.tls.GetCertificate(&tls.ClientHelloInfo{ServerName: Host})
	if err != nil {
		t.Fatal(err)
	}
	scalar := served.PrivateKey.(*ecdsa.PrivateKey).D.Bytes()
	if len(caKey) == 0 || bytes.Equal(caKey, scalar) {
		t.Fatal("the CA's key was not shown to the test, or is the leaf's")
	}
	w.p.Stop()
	for _, dir := range []string{w.s.RunDir, w.s.Root} {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			content, err := os.ReadFile(path)
			if err != nil || bytes.Contains(content, []byte("PRIVATE KEY")) || bytes.Contains(content, scalar) || bytes.Contains(content, caKey) {
				t.Errorf("%s holds a key, or cannot be read: %v", path, err)
			}
			return nil
		})
	}
}
