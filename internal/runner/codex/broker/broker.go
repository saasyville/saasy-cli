// Package broker is a Codex run's one way to OpenAI: a proxy of the run's own,
// outside its boundary, on a Unix socket the sandbox runtime hands
// api.openai.com's connections to. The run's Codex holds a placeholder key;
// the broker puts the account's API key in its place, or on a subscription
// account its sign-in's current access token, holds every request to the
// run's model, effort, and client-side tools, and counts and caps what the
// run spends. It is not the bridge's broker (internal/bridge), which carries a
// session's tool calls through folders: its type is Proxy.
package broker

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// PlaceholderKey is the API key a run's Codex holds in its auth.json: no key,
// and not of a key's form (an OpenAI key begins sk-), which Codex sends in
// Authorization and the broker replaces with the account's key or access
// token.
const PlaceholderKey = "saasy-placeholder-the-broker-holds-the-key"

// Setup is what the launcher hands a run's broker.
type Setup struct {
	// RunID names the run in the broker's log lines; Root is the config root,
	// under which the socket's folder is; RunDir is the run's directory, where
	// the CA's certificate (CAFile) and the record (RecordFile) are written.
	RunID, Root, RunDir string
	// Account is the Builder's named account, and Key its OpenAI API key, as
	// the run was handed it: the broker holds it in memory alone, and sends it
	// on every request it forwards. On a subscription account Tokens is where
	// the broker reads the account's current access token before each request
	// it forwards, in Key's place; it never renews it. A broker has one of the
	// two.
	Account string
	Key     runner.Secret
	Tokens  runner.AccountTokens
	// Model and Effort are the run's, every model request held to them.
	Model, Effort string
	// MaxTurns and MaxBudgetUSD are the run's caps; Bound is the run's bound,
	// for which and an hour the run's CA is valid.
	MaxTurns     int
	MaxBudgetUSD float64
	Bound        time.Duration
	// Prices are the machine's config's [prices], an entry of which replaces
	// saasy's own for its model.
	Prices map[string]config.Price
	// Marker is the session-start hook's marker, a plain file in the run
	// directory, and MarkerWait the longest a model request waits for it.
	Marker     string
	MarkerWait time.Duration
	// Now is the clock, time.Now when nil; Log takes the broker's lines,
	// slog's default when nil.
	Now func() time.Time
	Log *slog.Logger

	// listen makes the socket's listener, upstream points the broker at
	// another host than api.openai.com, wait bounds a connection's CONNECT and
	// handshake in place of handshakeWait, and sawCA is shown the CA Start
	// made: the tests' seams, unset in a run.
	listen   func(path string) (net.Listener, error)
	upstream *upstream
	wait     time.Duration
	sawCA    func(*authority)
}

// End is the broker's word that the run must end: Kind is the refusal's
// (KindTurnCap, KindKeyRefused, ...), Why saasy's reason, which holds no key.
type End struct {
	Kind string `json:"kind"`
	Why  string `json:"why"`
}

// Tokens are an answer's five counts, or a run's sums of them, by the run
// record's names.
type Tokens struct {
	Input      int64 `json:"input"`
	Cached     int64 `json:"cached"`
	CacheWrite int64 `json:"cache_writes"`
	Output     int64 `json:"output"`
	Reasoning  int64 `json:"reasoning"`
}

func (t *Tokens) add(u Tokens) {
	t.Input += u.Input
	t.Cached += u.Cached
	t.CacheWrite += u.CacheWrite
	t.Output += u.Output
	t.Reasoning += u.Reasoning
}

// Totals are what the run spent through the broker: its turns, the model
// requests OpenAI answered 2xx however their stream ended; the five token
// counts their usage gave; the dollars, Estimated among them, those of streams
// that ended with no usage, priced from their body's size; the models that
// answered, in order; the failures upstream by kind (Failures, by Upstream: OpenAI's error answers'
// kinds, errorKind's; stream_cut_short, the broker's own name for a 2xx answer
// whose stream ended on OpenAI's side before response.completed; and
// unreachable, OpenAI not reached); the broker's own refusals and ends by
// kind, and cancelled, a request Codex gave up on (Refusals); and Unrecorded,
// the lines the record could not take, so that a record short of its lines
// says so.
type Totals struct {
	Turns      int            `json:"turns"`
	Tokens     Tokens         `json:"tokens"`
	USD        float64        `json:"usd"`
	Estimated  float64        `json:"usd_estimated,omitempty"`
	Models     []string       `json:"models,omitempty"`
	Failures   map[string]int `json:"failures,omitempty"`
	Refusals   map[string]int `json:"refusals,omitempty"`
	Unrecorded int            `json:"unrecorded,omitempty"`
}

// Proxy is one run's broker, from Start to Stop.
type Proxy struct {
	s       Setup
	log     *slog.Logger
	price   config.Price
	socket  string
	caPath  string
	ln      net.Listener
	tunnels *tunnels
	tls     *tls.Config
	srv     *http.Server
	client  *http.Client
	base    string
	rec     *record
	ctx     context.Context
	cancel  context.CancelFunc
	unwatch func() bool
	done    chan struct{}
	// bodies is the one model request's body read and checked at a time,
	// the others waiting: Codex sends one model request at a time.
	bodies chan struct{}
	// pid is the runtime's process ID, 0 until the launcher names it; uid is
	// the user a peer must be, saasy's own.
	pid, uid atomic.Int64

	mu sync.Mutex
	// secrets are the values scrub takes out of what the broker writes: the
	// account's key, made at the start, or on a subscription account each
	// access token the broker read, added as it is read.
	secrets  []string
	marked   bool
	inFlight int
	totals   Totals
	end      *End
	stopping bool

	conns, reqs sync.WaitGroup
	stopOnce    sync.Once
}

// String and Format print the broker by its run, never what it holds: fmt
// prints a field it cannot reach as it is, the account's key among them
// (repo gotchas).
func (p *Proxy) String() string                 { return "the broker of run " + p.s.RunID }
func (p *Proxy) GoString() string               { return p.String() }
func (p *Proxy) Format(st fmt.State, verb rune) { _, _ = io.WriteString(st, p.String()) }

// Socket is the path of the broker's socket, which the run's sandbox
// settings route api.openai.com to; CACert the run's CA certificate, which
// CODEX_CA_CERTIFICATE names.
func (p *Proxy) Socket() string { return p.socket }
func (p *Proxy) CACert() string { return p.caPath }

// Done is closed once the broker says the run must end (End).
func (p *Proxy) Done() <-chan struct{} { return p.done }

// End is why the broker said the run must end, nil while it has not.
func (p *Proxy) End() *End {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.end == nil {
		return nil
	}
	e := *p.end
	return &e
}

// Totals are what the run has spent so far.
func (p *Proxy) Totals() Totals {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.totals
	t.Models = slices.Clone(t.Models)
	t.Failures, t.Refusals = maps.Clone(t.Failures), maps.Clone(t.Refusals)
	return t
}

// Runtime names the process ID of the run's sandbox runtime, once the
// launcher has started it: the one peer the socket takes. It is named once.
func (p *Proxy) Runtime(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("%d is not a process ID", pid)
	}
	if !p.pid.CompareAndSwap(0, int64(pid)) && p.pid.Load() != int64(pid) {
		return fmt.Errorf("the runtime of run %s is named already, as process %d", p.s.RunID, p.pid.Load())
	}
	return nil
}

// check holds a setup to what Start needs.
func (s Setup) check() error {
	absolute := filepath.IsAbs(s.Root) && filepath.IsAbs(s.RunDir) && filepath.IsAbs(s.Marker)
	switch {
	case s.RunID == "":
		return errors.New("the broker is not started: it has no run ID")
	case !absolute:
		return s.errorf("the config root %q, the run directory %q, and the marker %q must be absolute paths", s.Root, s.RunDir, s.Marker)
	case !config.ValidAccountName(s.Account) || (s.Key == "") == (s.Tokens == nil) || strings.ContainsAny(s.Key.Reveal(), " \t\r\n\x00"):
		return s.errorf("it needs the account's name, and either its API key, with no white space in it, or its sign-in's tokens, not both")
	case !config.ValidModel(s.Model) || config.CheckEffort(config.VendorCodex, s.Model, s.Effort) != nil:
		return s.errorf("model %q and effort %q must be a model and one of %v that it takes (saasy's list)", s.Model, s.Effort, config.HarnessEfforts(config.VendorCodex))
	case s.MaxTurns <= 0 || !(s.MaxBudgetUSD > 0) || math.IsInf(s.MaxBudgetUSD, 1) || s.Bound <= 0 || s.MarkerWait <= 0:
		return s.errorf("its turn cap, dollar cap, bound, and wait for the marker must each be above zero, the dollar cap a finite number")
	}
	return nil
}

func (s Setup) errorf(format string, args ...any) error {
	return fmt.Errorf("the broker of run %s is not started: "+format, append([]any{s.RunID}, args...)...)
}

// Start makes the run's broker: its model's price (priceOf), refused where it
// has none; the run's CA, held in memory, its certificate alone written to the
// run directory; the record; and the socket, b/<8 hex>.sock under the config
// root. It serves until Stop, or until ctx ends, which stops it as Stop does;
// it takes no connection before Runtime names the runtime. Its log lines are
// scrubbed as the record is.
func Start(ctx context.Context, s Setup) (*Proxy, error) {
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.wait == 0 {
		s.wait = handshakeWait
	}
	if err := s.check(); err != nil {
		return nil, err
	}
	p := &Proxy{s: s, done: make(chan struct{}), bodies: make(chan struct{}, 1), tunnels: newTunnels()}
	if s.Key != "" {
		p.secrets = []string{s.Key.Reveal()}
	}
	log := s.Log
	if log == nil {
		log = slog.Default()
	}
	p.log = slog.New(scrubbed{log.Handler(), p})
	p.uid.Store(int64(os.Getuid()))
	var err error
	if p.price, err = priceOf(s.Model, s.Prices, p.now()); err != nil {
		return nil, s.errorf("%w", err)
	}
	ca, err := newCA(p.now(), s.Bound)
	if err != nil {
		return nil, s.errorf("its CA could not be made: %w", err)
	}
	if s.sawCA != nil {
		s.sawCA(ca)
	}
	p.tls = serverTLS(ca.leaf)
	p.client, p.base = upstreamClient(s.upstream)
	if p.socket, err = socketPath(s.Root); err != nil {
		return nil, s.errorf("%w", err)
	}
	listen := s.listen
	if listen == nil {
		listen = listenUnix
	}
	if p.ln, err = listen(p.socket); err != nil {
		return nil, s.errorf("its socket %s: %w", p.socket, err)
	}
	p.caPath = filepath.Join(s.RunDir, CAFile)
	err = writeNew(p.caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw}), 0o644)
	if err == nil {
		p.rec, err = openRecord(filepath.Join(s.RunDir, RecordFile), p.log)
	}
	if err != nil {
		p.ln.Close()
		_ = os.Remove(p.socket)
		return nil, s.errorf("%w", err)
	}
	p.ctx, p.cancel = context.WithCancel(ctx)
	// An idle tunnel is closed after IdleTimeout, kept until the stop without
	// one (no ReadTimeout is set), and longer than the 90 seconds reqwest, the
	// client Codex is built on, keeps an idle connection by default, so that
	// Codex closes first and does not send on one the broker is closing.
	p.srv = &http.Server{
		Handler:                      http.HandlerFunc(p.serve),
		TLSNextProto:                 map[string]func(*http.Server, *tls.Conn, http.Handler){},
		DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout:            time.Minute,
		IdleTimeout:                  2 * time.Minute,
		MaxHeaderBytes:               64 << 10,
		BaseContext:                  func(net.Listener) context.Context { return p.ctx },
		ErrorLog:                     slog.NewLogLogger(p.log.Handler(), slog.LevelDebug),
	}
	p.conns.Add(2)
	go func() {
		defer p.conns.Done()
		_ = p.srv.Serve(p.tunnels)
	}()
	go p.accept()
	// Under the lock, so that a Stop of a context ended already finds it.
	p.mu.Lock()
	p.unwatch = context.AfterFunc(ctx, func() { p.Stop() })
	p.mu.Unlock()
	return p, nil
}

// Stop closes the socket and removes its file, cuts every request going
// short, waits for each to be recorded, and closes the record; it returns the
// run's totals. A second Stop does nothing more.
func (p *Proxy) Stop() Totals {
	p.stopOnce.Do(func() {
		p.mu.Lock()
		p.stopping = true
		unwatch := p.unwatch
		p.mu.Unlock()
		unwatch()
		p.ln.Close()
		if err := os.Remove(p.socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
			p.log.Warn("the broker's socket could not be removed", "run", p.s.RunID, "socket", p.socket, "error", err.Error())
		}
		p.tunnels.Close()
		p.cancel()
		_ = p.srv.Close()
		p.conns.Wait()
		p.reqs.Wait()
		p.client.CloseIdleConnections()
		p.rec.close()
	})
	return p.Totals()
}

func (p *Proxy) now() time.Time { return p.s.Now().UTC() }

// enter counts a request in, for Stop to wait for, unless the broker is
// stopping.
func (p *Proxy) enter() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopping {
		return false
	}
	p.reqs.Add(1)
	return true
}

// endRun tells the launcher the run must end, once: the first end is the
// run's (Done, End); every refusal is in the record whatever came first.
func (p *Proxy) endRun(kind, why string) {
	p.mu.Lock()
	first := p.endLocked(kind, why)
	p.mu.Unlock()
	if first {
		p.saidEnd(kind, why)
	}
}

// endLocked is endRun under p.mu, for a caller that must end the run in the
// same hold of the lock as what it counts; it reports whether the end is the
// run's first, which the caller says once unlocked (saidEnd).
func (p *Proxy) endLocked(kind, why string) bool {
	if p.end != nil {
		return false
	}
	p.end = &End{Kind: kind, Why: why}
	close(p.done)
	return true
}

func (p *Proxy) saidEnd(kind, why string) {
	p.log.Warn("the broker ends the run", "run", p.s.RunID, "kind", kind, "why", why)
}

// scrubbed is the broker's log handler: every string of a line, its message
// and each attribute's, scrubbed before the handler under it has it.
type scrubbed struct {
	slog.Handler
	p *Proxy
}

func (h scrubbed) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, h.p.scrub(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.attr(a))
		return true
	})
	return h.Handler.Handle(ctx, out)
}

func (h scrubbed) WithAttrs(attrs []slog.Attr) slog.Handler {
	for i := range attrs {
		attrs[i] = h.attr(attrs[i])
	}
	return scrubbed{h.Handler.WithAttrs(attrs), h.p}
}

func (h scrubbed) WithGroup(name string) slog.Handler {
	return scrubbed{h.Handler.WithGroup(name), h.p}
}

// attr is a scrubbed, its value resolved first, so that an error's or a
// Stringer's words are scrubbed as a string's are.
func (h scrubbed) attr(a slog.Attr) slog.Attr {
	if v := a.Value.Resolve(); v.Kind() == slog.KindString || v.Kind() == slog.KindAny {
		a.Value = slog.StringValue(h.p.scrub(v.String()))
	}
	return a
}

// writeNew writes a file the run directory must not hold yet, through no
// link.
func writeNew(path string, content []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	return errors.Join(err, f.Close())
}
