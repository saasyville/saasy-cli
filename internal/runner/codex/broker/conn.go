package broker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// The brokers' sockets are in config.Paths.BrokerSockets, short so that a
// socket's path stays under the limit a Unix socket's name has (sunPathMax).
// Leftovers of a killed run are the launch's sweep.

// handshakeWait bounds a connection's CONNECT and TLS handshake, never what
// follows them (a test's world bounds it shorter, Setup.wait); connectMax
// bounds what is read of the CONNECT.
const (
	handshakeWait = 30 * time.Second
	connectMax    = 16 << 10
)

// socketPath is a new socket's path, b/<8 hex>.sock under the config root,
// its folder made 0700 (a link refused), and the path held under the limit.
func socketPath(root string) (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	dir := config.Paths{Root: root}.BrokerSockets()
	path := filepath.Join(dir, hex.EncodeToString(b[:])+".sock")
	if len(path) >= sunPathMax {
		return "", fmt.Errorf("its socket's path %s is %d bytes, and a Unix socket's must be under %d here: the config root %s is too long a path", path, len(path), sunPathMax, root)
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("the sockets' folder %s is not a folder (a link is refused): %v", dir, err)
	}
	return path, os.Chmod(dir, 0o700)
}

// listenUnix listens on the socket at path, made 0600.
func listenUnix(path string) (net.Listener, error) {
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// accept takes the socket's connections until it is closed, each admitted
// on its own (admit), with the runtime's process ID as it was named when the
// connection was accepted.
func (p *Proxy) accept() {
	defer p.conns.Done()
	for {
		c, err := p.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || p.ctx.Err() != nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		p.conns.Add(1)
		go p.admit(c, p.pid.Load())
	}
}

// admit takes one connection up to its TLS: its peer the runtime
// (peerRefused); its first request the CONNECT (connect); TLS served with the
// run's leaf (serverTLS). Then the HTTP server has it (serve). Each refusal is
// a line of the record.
func (p *Proxy) admit(c net.Conn, runtime int64) {
	defer p.conns.Done()
	stop := context.AfterFunc(p.ctx, func() { c.Close() })
	defer stop()
	if why := p.peerRefused(c, runtime); why != "" {
		p.note(Line{At: p.now(), Kind: KindPeer, Why: why})
		c.Close()
		return
	}
	_ = c.SetDeadline(time.Now().Add(p.s.wait))
	tunnel, why := connect(c, p.said)
	if why != "" {
		p.note(Line{At: p.now(), Status: http.StatusForbidden, Kind: KindConnect, Why: why})
		c.Close()
		return
	}
	tc := tls.Server(tunnel, p.tls)
	if err := tc.HandshakeContext(p.ctx); err != nil {
		p.note(Line{At: p.now(), Kind: KindTLS, Why: "the TLS handshake failed: " + err.Error()})
		tc.Close()
		return
	}
	_ = c.SetDeadline(time.Time{})
	if !p.tunnels.push(tc) {
		tc.Close()
	}
}

// peerRefused says why the connection's peer is not the run's runtime, want,
// or "": a connection accepted before the runtime was named, whenever its
// check runs, a peer of another process, or of another user than saasy's. A
// connection the kernel queued before the naming and the broker accepts
// after it is held to the runtime's process ID as any other is.
func (p *Proxy) peerRefused(c net.Conn, want int64) string {
	if want == 0 {
		return "a connection came before the runtime's process ID was named"
	}
	sc, ok := c.(syscall.Conn)
	if !ok {
		return "the connection is no Unix socket's"
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return "its peer cannot be read: " + err.Error()
	}
	pid, uid, err := peerOf(raw)
	switch {
	case err != nil:
		return "its peer cannot be read: " + err.Error()
	case int64(pid) != want:
		return fmt.Sprintf("its peer is process %d, not the run's runtime, %d", pid, want)
	case int64(uid) != p.uid.Load():
		return fmt.Sprintf("its peer is user %d, not saasy's own, %d", uid, p.uid.Load())
	}
	return ""
}

// connect reads the connection's first request, which must be the line
// CONNECT api.openai.com:443 HTTP/1.1 and one Host, the same, answered 403
// otherwise, and answers it 200; the tunnel it returns reads first the bytes
// read past the CONNECT's header, which the runtime may send behind it. The
// request is read as written: Go's own read of a CONNECT takes its host from
// the line and drops the Host header. Its words in the reason are said
// (Proxy.said), scrubbed before they are cut.
func connect(c net.Conn, said func(string, int) string) (net.Conn, string) {
	br := bufio.NewReader(&io.LimitedReader{R: c, N: connectMax})
	tp := textproto.NewReader(br)
	target := Host + ":443"
	line, err := tp.ReadLine()
	var header textproto.MIMEHeader
	if err == nil {
		header, err = tp.ReadMIMEHeader()
	}
	switch hosts := header.Values("Host"); {
	case err != nil:
		forbid(c)
		return nil, "its first request cannot be read as HTTP"
	case line != "CONNECT "+target+" HTTP/1.1" || len(hosts) != 1 || hosts[0] != target:
		forbid(c)
		method, _, _ := strings.Cut(line, " ")
		return nil, fmt.Sprintf("its first request is %q with Host %q, not CONNECT %s over HTTP/1.1 with that Host", said(method, 16), said(strings.Join(hosts, ", "), 64), target)
	}
	early, _ := br.Peek(br.Buffered())
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return nil, "the CONNECT could not be answered: " + err.Error()
	}
	return &earlyConn{Conn: c, early: bytes.Clone(early)}, ""
}

// forbid answers a connection's first request 403.
func forbid(c net.Conn) {
	_, _ = io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
}

// earlyConn is a connection whose first bytes were read already.
type earlyConn struct {
	net.Conn
	early []byte
}

func (c *earlyConn) Read(b []byte) (int, error) {
	if len(c.early) > 0 {
		n := copy(b, c.early)
		c.early = c.early[n:]
		return n, nil
	}
	return c.Conn.Read(b)
}

// tunnels is the HTTP server's listener: the connections admit took up to
// their TLS, and none other.
type tunnels struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newTunnels() *tunnels { return &tunnels{ch: make(chan net.Conn), done: make(chan struct{})} }

func (l *tunnels) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *tunnels) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *tunnels) Addr() net.Addr { return &net.UnixAddr{Name: "broker", Net: "unix"} }

// push hands c to Accept, false once the listener is closed.
func (l *tunnels) push(c net.Conn) bool {
	select {
	case l.ch <- c:
		return true
	case <-l.done:
		return false
	}
}
