package broker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// The world's clock and key: every value the record, a log line, and an
// error must never hold is distinct enough to be searched for.
var testNow = time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)

const (
	model   = "gpt-6-astra"
	testKey = "sk-proj-THE-ACCOUNTS-KEY-7f3e9c1d2b4a"
)

// world is one broker started with a stand-in upstream (testutil.PipeHost),
// connections handed to it over socket pairs in place of its bound socket,
// which a session cannot make (repo gotchas), and its log kept.
type world struct {
	t     *testing.T
	p     *Proxy
	s     Setup
	host  *testutil.PipeHost
	pairs *tunnels
	logs  *syncBuffer
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// shortRoot is a config root whose socket's path is under the limit, which a
// test's own temporary folder, named after the test, may not be.
func shortRoot(t *testing.T) string {
	root, err := os.MkdirTemp("", "sb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	return root
}

// started is a broker on answer whose runtime is not named yet, its setup
// edited first; the marker is in place unless edit removes it.
func started(t *testing.T, answer http.HandlerFunc, edit func(*Setup)) *world {
	t.Helper()
	w := &world{t: t, logs: &syncBuffer{}, pairs: newTunnels()}
	w.host = testutil.NewPipeHost(t, answer)
	run := t.TempDir()
	w.s = Setup{
		RunID: "4bc6ae38-7bb5-4074-8000-d92025d8df5a", Root: shortRoot(t), RunDir: run,
		Account: "keyed", Key: runner.Secret(testKey),
		Model: model, Effort: "high", MaxTurns: 20, MaxBudgetUSD: 20, Bound: 2 * time.Hour,
		Marker: filepath.Join(run, "loaded"), MarkerWait: 3 * time.Second,
		Now:      func() time.Time { return testNow },
		Log:      slog.New(slog.NewTextHandler(w.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		listen:   func(string) (net.Listener, error) { return w.pairs, nil },
		upstream: &upstream{base: w.host.Server.URL, dial: w.host.Dial, roots: w.host.Roots()},
	}
	if err := os.WriteFile(w.s.Marker, []byte("session\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(&w.s)
	}
	p, err := Start(t.Context(), w.s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Stop() })
	w.p = p
	return w
}

// newWorld is started with this process named as the runtime: the socket
// pairs' peer is the test itself.
func newWorld(t *testing.T, answer http.HandlerFunc, edit func(*Setup)) *world {
	t.Helper()
	w := started(t, answer, edit)
	if err := w.p.Runtime(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	return w
}

// dial connects to the broker as the runtime does: a socket pair, its other
// end handed to the broker's listener.
func (w *world) dial() net.Conn {
	w.t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	conn := func(fd int) net.Conn {
		f := os.NewFile(uintptr(fd), "pair")
		defer f.Close()
		c, err := net.FileConn(f)
		if err != nil {
			w.t.Fatal(err)
		}
		return c
	}
	ours, theirs := conn(fds[0]), conn(fds[1])
	if !w.pairs.push(theirs) {
		w.t.Fatal("the broker's listener is closed")
	}
	w.t.Cleanup(func() { ours.Close() })
	return ours
}

// first sends text as a connection's first bytes and reads the answer. The
// broker answers past 16 KiB and closes, which can cut the text's write
// short (a broken pipe, about one run in six): the answer is read whatever
// the write's end, and a write that failed is the error only where there is
// no answer.
func (w *world) first(text string) (*http.Response, error) {
	c := w.dial()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	_, werr := io.WriteString(c, text)
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		return nil, errors.Join(werr, err)
	}
	return resp, nil
}

// tlsConf trusts the run's CA alone, as Codex does through
// CODEX_CA_CERTIFICATE, by the world's clock, which the CA was made by.
func (w *world) tlsConf() *tls.Config {
	raw, err := os.ReadFile(w.p.CACert())
	if err != nil {
		w.t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(raw) {
		w.t.Fatalf("%s holds no certificate", w.p.CACert())
	}
	return &tls.Config{RootCAs: roots, ServerName: Host, NextProtos: []string{"h2", "http/1.1"}, Time: func() time.Time { return testNow }}
}

// tunnel is a connection through the CONNECT, its TLS handshake made with
// conf.
func (w *world) tunnel(conf *tls.Config) (*tls.Conn, error) {
	c := w.dial()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, "CONNECT api.openai.com:443 HTTP/1.1\r\nHost: api.openai.com:443\r\n\r\n"); err != nil {
		return nil, err
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != http.StatusOK || br.Buffered() != 0 {
		return nil, fmt.Errorf("the CONNECT: %v, %v", resp, err)
	}
	tc := tls.Client(c, conf)
	if err := tc.Handshake(); err != nil {
		return nil, err
	}
	_ = c.SetDeadline(time.Time{})
	return tc, nil
}

// client goes to api.openai.com through the broker, as Codex does.
func (w *world) client() *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialTLSContext:     func(context.Context, string, string) (net.Conn, error) { return w.tunnel(w.tlsConf()) },
		TLSNextProto:       map[string]func(string, *tls.Conn) http.RoundTripper{},
		DisableCompression: true,
	}}
}

// do sends a request through the broker and reads its answer whole.
func (w *world) do(method, path string, body []byte, header http.Header) (*http.Response, []byte) {
	w.t.Helper()
	req, err := http.NewRequestWithContext(w.t.Context(), method, "https://"+Host+path, bytes.NewReader(body))
	if err != nil {
		w.t.Fatal(err)
	}
	if body == nil {
		req.Body, req.ContentLength = nil, 0
	}
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := w.client().Do(req)
	if err != nil {
		w.t.Fatalf("%s %s through the broker: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		w.t.Fatal(err)
	}
	return resp, raw
}

// ask is a model request of the run's model and effort, edited first.
func (w *world) ask(edit func(map[string]any)) (*http.Response, []byte) {
	w.t.Helper()
	return w.do(http.MethodPost, responsesPath, modelBody(edit), http.Header{"Content-Type": {"application/json"}})
}

// lines are the record's lines, read once the broker is stopped.
func (w *world) lines() []Line {
	w.t.Helper()
	w.p.Stop()
	raw, err := os.ReadFile(filepath.Join(w.s.RunDir, RecordFile))
	if err != nil {
		w.t.Fatal(err)
	}
	var lines []Line
	for _, text := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var l Line
		if err := json.Unmarshal([]byte(text), &l); err != nil {
			w.t.Fatalf("a line of the record does not parse: %q", text)
		}
		lines = append(lines, l)
	}
	return lines
}

// eventually reports whether cond holds within ten seconds, looked at every
// few milliseconds: a row that waits for the broker to reach a state fails
// where it never does, rather than waits (repo gotchas).
func eventually(cond func() bool) bool {
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return true
		}
	}
	return cond()
}

const (
	responsesPath = "/v1/responses"
	modelsPath    = "/v1/models?client_version=0.164.0"
)

// modelBody is a model request as Codex 0.177.4 sends one for a responses-lite
// model: its tools in an additional_tools item of input, folded into a
// namespace, one whose parameters name a file_url, which a tool's definition
// may; and a prompt the record must never hold.
func modelBody(edit func(map[string]any)) []byte {
	body := map[string]any{
		"model": model, "reasoning": map[string]any{"effort": "high"}, "stream": true, "store": false,
		"input": []any{
			map[string]any{"type": "additional_tools", "role": "developer", "tools": []any{
				map[string]any{"type": "namespace", "name": "codex", "tools": []any{
					map[string]any{"type": "function", "name": "exec_command", "parameters": map[string]any{"type": "object", "properties": map[string]any{"file_url": map[string]any{"type": "string"}}}},
					map[string]any{"type": "custom", "name": "apply_patch"},
				}},
			}},
			map[string]any{"type": "message", "role": "user", "content": "PROMPT-THE-RECORD-NEVER-HOLDS"},
		},
	}
	if edit != nil {
		edit(body)
	}
	raw, _ := json.Marshal(body)
	return raw
}

// usage is response.usage with the five counts.
func usage(input, cached, writes, output, reasoning int64) string {
	return fmt.Sprintf(`{"input_tokens":%d,"input_tokens_details":{"cached_tokens":%d,"cache_write_tokens":%d},"output_tokens":%d,"output_tokens_details":{"reasoning_tokens":%d},"total_tokens":%d}`,
		input, cached, writes, output, reasoning, input+output)
}

// stream is an answer's events, its completed one naming answered and
// usage; with usage "" it carries none.
func stream(answered, usage string) string {
	completed := `{"type":"response.completed","response":{"id":"resp_1","model":"` + answered + `"`
	if usage != "" {
		completed += `,"usage":` + usage
	}
	return "event: response.created\ndata: {\"type\":\"response.created\"}\n\n" +
		"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"done\"}\n\n" +
		"event: response.completed\ndata: " + completed + "}}\n\n"
}

// answers is an upstream that answers each path as OpenAI does: a model
// request with a stream of usage u, and the models list.
func answers(u string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/responses":
			io.WriteString(w, stream(model, u))
		default:
			io.WriteString(w, `{"object":"list","data":[]}`)
		}
	}
}

// errorOf is an answer's error object, as Codex reads it; for an answer that
// is none it fails the test and goes on, so the rows after it are tried.
func errorOf(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var body struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Error == nil {
		t.Errorf("the answer is no error object: %q", raw)
	}
	return body.Error
}
