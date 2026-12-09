package testutil

import (
	"bytes"
	"context"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
)

// PipeHost is an httptest server over TLS that is reached through in-memory
// pipes and never a port: a session's boundary and the gate's refuse a
// connection to a port on this machine, and httptest.NewServer panics when
// it cannot listen (gotchas). The code host's tests and the daemon's poll's
// play a host on it, through a client that dials Dial and trusts Roots
// (codehost.NewClientThrough). It keeps every request it is sent.
type PipeHost struct {
	Server *httptest.Server
	pipe   *PipeListener
	mu     sync.Mutex
	got    []Asked
}

// Asked is one request a PipeHost was sent.
type Asked struct {
	Method, Path, Query string
	Header              http.Header
	Body                []byte
}

// NewPipeHost starts a host that answers each request with answer, and is
// closed when the test ends.
func NewPipeHost(t *testing.T, answer http.HandlerFunc) *PipeHost {
	t.Helper()
	h := &PipeHost{pipe: NewPipeListener()}
	h.Server = &httptest.Server{Listener: h.pipe, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		h.got = append(h.got, Asked{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Header: r.Header.Clone(), Body: body})
		h.mu.Unlock()
		// The answer reads the body too, as it came.
		r.Body = io.NopCloser(bytes.NewReader(body))
		answer(w, r)
	})}}
	h.Server.StartTLS()
	t.Cleanup(h.Server.Close)
	return h
}

// Asked are the requests the host was sent, in order.
func (h *PipeHost) Asked() []Asked {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.got)
}

// Dial makes a connection to the host: a pipe whose other end the server
// accepts.
func (h *PipeHost) Dial(ctx context.Context, _, _ string) (net.Conn, error) {
	return h.pipe.dial(ctx)
}

// Roots trust the host's certificate and nothing else.
func (h *PipeHost) Roots() *x509.CertPool {
	roots := x509.NewCertPool()
	roots.AddCert(h.Server.Certificate())
	return roots
}

// Unplug closes the host's listener: no dial is answered from then on.
func (h *PipeHost) Unplug() { h.pipe.Close() }

// PipeListener is a listener with no socket under it: each dial makes an
// in-memory pipe and hands its other end to Accept. A test whose code serves
// on a listener hands it one, and plays the client through Dial.
type PipeListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

// NewPipeListener is a PipeListener taking dials.
func NewPipeListener() *PipeListener {
	return &PipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

// Dial makes a connection to the listener, whatever the address.
func (l *PipeListener) Dial(ctx context.Context, _, _ string) (net.Conn, error) {
	return l.dial(ctx)
}

func (l *PipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *PipeListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *PipeListener) Addr() net.Addr { return pipeAddr{} }

func (l *PipeListener) dial(ctx context.Context) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.done:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// pipeAddr is the address the host's URL and certificate name.
type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "127.0.0.1:443" }
