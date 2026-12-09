package broker

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/saasyville/saasy-cli/internal/runner"
)

// broker.jsonl holds a line per request, with its time, method, path (no query
// value but client_version's), the names of the headers Codex sent, status
// and the upstream's, model, effort,
// tokens, dollars, and duration, and each failure's kind: a 429 rate limit,
// 503 server_is_overloaded, a stream cut short, the key refused by its 401's
// own kind beside the end's, the broker's own refusals and ends; and no key,
// no value of Authorization, Cookie, or OpenAI-Organization, and no body is in
// it, in a log line, or in an error, the key named in a request's words or
// in OpenAI's answer among them. A line whose write fails is taken back, or,
// where that fails too, is the record's last.
func TestTheBrokerRecordsEachRequest(t *testing.T) {
	var mu sync.Mutex
	asked := 0
	w := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			answers("")(rw, r)
			return
		}
		mu.Lock()
		asked++
		n := asked
		mu.Unlock()
		switch n {
		case 1:
			io.WriteString(rw, stream(model, usage(1000, 200, 100, 500, 300)))
		case 2:
			rw.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(rw, `{"error":{"message":"Rate limit reached.","type":"tokens","code":"rate_limit_exceeded"}}`)
		case 3:
			rw.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(rw, `{"error":{"code":"server_is_overloaded","message":"Selected model is at capacity."}}`)
		case 4:
			io.WriteString(rw, "event: response.created\ndata: {\"type\":\"response.created\"}\n\n")
		default:
			rw.WriteHeader(http.StatusUnauthorized)
			io.WriteString(rw, `{"error":{"message":"Incorrect API key provided: `+testKey+`.","type":"invalid_request_error","code":"invalid_api_key"}}`)
		}
	}, nil)
	codex := http.Header{"Authorization": {"Bearer CLIENT-KEY-1f2e"}, "Cookie": {"COOKIE-VALUE-3d4c"}, "Openai-Organization": {"ORG-VALUE-5b6a"}}
	for _, step := range []func(){
		func() { w.do(http.MethodPost, responsesPath, modelBody(nil), codex) },
		func() { w.do(http.MethodGet, modelsPath, nil, codex) },
		func() { w.do(http.MethodPost, responsesPath, modelBody(nil), codex) },
		func() { w.do(http.MethodPost, responsesPath, modelBody(nil), codex) },
		func() { w.do(http.MethodPost, responsesPath, modelBody(nil), codex) },
		func() { w.do(http.MethodGet, "/v1/files?key=QUERY-VALUE-7a8b", nil, codex) },
		func() {
			w.do(http.MethodGet, responsesPath, nil, http.Header{"Upgrade": {"websocket"}, "Connection": {"Upgrade"}})
		},
		func() { w.do(http.MethodPost, responsesPath, modelBody(nil), codex) },
	} {
		step()
	}
	end := w.p.End()
	if end == nil || end.Kind != KindKeyRefused {
		t.Fatalf("the refused key did not end the run: %+v", end)
	}
	lines := w.lines()
	type want struct {
		method, path       string
		status, upstream   int
		kind, end          string
		model, effort, ans string
	}
	wants := []want{
		{"POST", responsesPath, 200, 200, "", "", model, "high", model},
		{"GET", modelsPath, 200, 200, "", "", "", "", ""},
		{"POST", responsesPath, 429, 429, "rate_limit_exceeded", "", model, "high", ""},
		{"POST", responsesPath, 503, 503, KindOverloaded, "", model, "high", ""},
		{"POST", responsesPath, 200, 200, KindCutShort, "", model, "high", ""},
		{"GET", "/v1/files?key", 403, 0, KindPath, "", "", "", ""},
		{"GET", responsesPath, 426, 0, KindWebSocket, "", "", "", ""},
		{"POST", responsesPath, 400, 401, "invalid_api_key", KindKeyRefused, model, "high", ""},
	}
	if len(lines) != len(wants) {
		t.Fatalf("the record has %d lines, want %d: %+v", len(lines), len(wants), lines)
	}
	for i, l := range lines {
		g := want{l.Method, l.Path, l.Status, l.Upstream, l.Kind, l.End, l.Model, l.Effort, l.Answered}
		// OpenAI's failures are named by its own kind; the rest in saasy's words.
		if g != wants[i] || !l.At.Equal(testNow) || l.MS < 0 || (i >= 4) != (l.Why != "") {
			t.Errorf("line %d is %+v\nwant %+v", i, l, wants[i])
		}
	}
	// The names of the headers Codex sent, those dropped among them, never a
	// value (below).
	if h := lines[0].Headers; !slices.IsSorted(h) || !slices.Contains(h, "Authorization") || !slices.Contains(h, "Cookie") || !slices.Contains(h, "Openai-Organization") || !slices.Contains(h, "User-Agent") {
		t.Errorf("the header names Codex sent: %v", h)
	}
	if l := lines[0]; l.Tokens == nil || *l.Tokens != (Tokens{Input: 1000, Cached: 200, CacheWrite: 100, Output: 500, Reasoning: 300}) || math.Abs(l.USD-0.03345) > 1e-9 {
		t.Errorf("the completed answer's counts: %+v, $%v", l.Tokens, l.USD)
	}
	if l := lines[4]; !l.Estimate || l.Tokens != nil || l.USD <= 0 {
		t.Errorf("the cut stream's estimate: %+v", l)
	}
	// The failures upstream among the failures, stream_cut_short with them;
	// the broker's own among the refusals.
	got := w.Totals()
	if f := got.Failures; len(f) != 4 || f["rate_limit_exceeded"] != 1 || f[KindOverloaded] != 1 || f[KindCutShort] != 1 || f["invalid_api_key"] != 1 {
		t.Errorf("the failures upstream by kind: %v", f)
	}
	if r := got.Refusals; len(r) != 3 || r[KindPath] != 1 || r[KindWebSocket] != 1 || r[KindKeyRefused] != 1 {
		t.Errorf("the broker's refusals by kind: %v", r)
	}

	// The key in the path, the model, and the effort: a long key, which a cut
	// before the scrub would leave a part of.
	long := "sk-proj-" + strings.Repeat("L", 300)
	held := newWorld(t, answers(""), func(s *Setup) { s.Key = runner.Secret(long) })
	held.do(http.MethodGet, "/v1/"+long, nil, nil)
	held.ask(func(b map[string]any) {
		b["model"] = long + "-more"
		b["reasoning"] = map[string]any{"effort": long}
	})
	held.p.Stop()
	heldRecord, err := os.ReadFile(filepath.Join(held.s.RunDir, RecordFile))
	if err != nil || strings.Count(string(heldRecord), "[redacted]") < 4 || !strings.Contains(held.p.End().Why, "[redacted]") {
		t.Errorf("the scrubbed record: %v\n%s", err, heldRecord)
	}

	record, err := os.ReadFile(filepath.Join(w.s.RunDir, RecordFile))
	if err != nil || !strings.Contains(string(record), `"cache_writes":100`) {
		t.Fatalf("the record's cache writes by the run record's name: %v", err)
	}
	s := w.s
	s.Model = "not a model"
	_, startErr := Start(t.Context(), s)
	said := map[string]string{
		"the record":      string(record),
		"the log":         w.logs.String(),
		"the end":         end.Why,
		"the broker":      fmt.Sprintf("%v %+v %#v %s", w.p, w.p, w.p, w.p),
		"a refusal":       fmt.Sprint(startErr),
		"the setup's":     fmt.Sprintf("%v %+v", s, s),
		"a held record":   string(heldRecord),
		"a held log":      held.logs.String(),
		"a held end":      held.p.End().Why,
		"a held setup's":  fmt.Sprintf("%v %+v", held.s, held.s),
		"a held broker's": fmt.Sprintf("%v %+v %#v %s", held.p, held.p, held.p, held.p),
	}
	for where, text := range said {
		for _, secret := range []string{testKey, "CLIENT-KEY-1f2e", "COOKIE-VALUE-3d4c", "ORG-VALUE-5b6a", "QUERY-VALUE-7a8b", "PROMPT-THE-RECORD-NEVER-HOLDS", long[:24]} {
			if strings.Contains(text, secret) {
				t.Errorf("%s holds %q:\n%s", where, secret, text)
			}
		}
	}
	if !strings.Contains(w.logs.String(), "the broker ends the run") {
		t.Errorf("the end is not logged: %q", end.Why)
	}

	// A line whose write fails part-way is taken back whole, said, and
	// counted; the next is written whole after the line before it. The
	// seam's count is under the record's lock, and the other worlds here are
	// stopped.
	writes := 0
	writeRecord = func(f *os.File, b []byte) (int, error) {
		if writes++; writes != 2 {
			return f.Write(b)
		}
		n, _ := f.Write(b[:len(b)/2])
		return n, errors.New("no space left on device")
	}
	t.Cleanup(func() { writeRecord = (*os.File).Write })
	cut := newWorld(t, answers(""), nil)
	for range 3 {
		cut.do(http.MethodGet, "/", nil, nil)
	}
	if totals, lines := cut.p.Stop(), cut.lines(); len(lines) != 2 || totals.Unrecorded != 1 || !strings.Contains(cut.logs.String(), "none of it is left there") {
		t.Errorf("a write cut short: %d lines, %d unrecorded, log %s", len(lines), totals.Unrecorded, cut.logs.String())
	}

	// Where the cut fails too, the line's part stays, and the record takes no
	// more lines, which would join it: each is counted, and that is said once.
	part := 0
	writeRecord = func(f *os.File, b []byte) (int, error) {
		if part == 0 {
			part, _ = f.Write(b[:len(b)/2])
			return part, errors.New("no space left on device")
		}
		return f.Write(b)
	}
	truncateRecord = func(*os.File, int64) error { return errors.New("input/output error") }
	t.Cleanup(func() { truncateRecord = (*os.File).Truncate })
	shut := newWorld(t, answers(""), nil)
	for range 3 {
		shut.do(http.MethodGet, "/", nil, nil)
	}
	totals := shut.p.Stop()
	raw, err := os.ReadFile(filepath.Join(shut.s.RunDir, RecordFile))
	if err != nil || part == 0 || len(raw) != part || strings.Contains(string(raw), "\n") || totals.Unrecorded != 3 || strings.Count(shut.logs.String(), "takes no more lines") != 1 {
		t.Errorf("a write cut short whose part stays: %d unrecorded, the record %q (%v), log %s", totals.Unrecorded, raw, err, shut.logs.String())
	}
}

// Each request's line says whether the Authorization Codex sent was the
// run's placeholder and nothing else, false written as well as true, and
// never the value: a key of Codex's own, none, the placeholder twice or in
// other words are each not it, a refused request's as well as a forwarded
// one's. A line with no request, a peer's, a CONNECT's, or a TLS handshake's
// refusal, carries no word on it.
func TestTheRecordSaysWhetherCodexSentThePlaceholder(t *testing.T) {
	bare := started(t, answers(""), nil)
	if _, err := bare.first("CONNECT api.openai.com:443 HTTP/1.1\r\nHost: api.openai.com:443\r\n\r\n"); err == nil {
		t.Error("a peer before the runtime is named: the connection is taken")
	}
	if err := bare.p.Runtime(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	if resp, err := bare.first("CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n"); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("a CONNECT to another host: %v, %v", resp, err)
	}
	if _, err := bare.tunnel(&tls.Config{ServerName: "example.com", InsecureSkipVerify: true}); err == nil {
		t.Error("a ClientHello for another server: the handshake is made")
	}
	kinds := map[string]bool{}
	for _, l := range bare.lines() {
		kinds[l.Kind] = true
		if l.AuthPlaceholder != nil {
			t.Errorf("a line of kind %s, with no request, says %v of the placeholder", l.Kind, *l.AuthPlaceholder)
		}
	}
	raw, err := os.ReadFile(filepath.Join(bare.s.RunDir, RecordFile))
	if err != nil || !kinds[KindPeer] || !kinds[KindConnect] || !kinds[KindTLS] || len(kinds) != 3 || strings.Contains(string(raw), "authorization_placeholder") {
		t.Errorf("the lines with no request: %v\n%s", err, raw)
	}

	w := newWorld(t, answers(""), nil)
	rows := []struct {
		name string
		auth []string
		path string
		want bool
	}{
		{"the placeholder", []string{"Bearer " + PlaceholderKey}, modelsPath, true},
		{"a key of Codex's own", []string{"Bearer sk-proj-CODEX-OWN-KEY-0123"}, modelsPath, false},
		{"none", nil, modelsPath, false},
		{"the placeholder twice", []string{"Bearer " + PlaceholderKey, "Bearer " + PlaceholderKey}, modelsPath, false},
		{"the placeholder in other words", []string{"bearer " + PlaceholderKey}, modelsPath, false},
		{"the placeholder with more", []string{"Bearer " + PlaceholderKey + " sk-proj-CODEX-OWN-KEY-0123"}, modelsPath, false},
		{"the placeholder on a refused path", []string{"Bearer " + PlaceholderKey}, "/v1/files", true},
		{"a key of Codex's own on a refused path", []string{"Bearer sk-proj-CODEX-OWN-KEY-0123"}, "/v1/files", false},
	}
	for _, r := range rows {
		h := http.Header{}
		if r.auth != nil {
			h["Authorization"] = r.auth
		}
		w.do(http.MethodGet, r.path, nil, h)
	}
	lines := w.lines()
	if len(lines) != len(rows) {
		t.Fatalf("the record has %d lines, want %d: %+v", len(lines), len(rows), lines)
	}
	for i, r := range rows {
		if said := lines[i].AuthPlaceholder; said == nil || *said != r.want {
			t.Errorf("%s: the line says %v, want %v", r.name, said, r.want)
		}
	}
	raw, err = os.ReadFile(filepath.Join(w.s.RunDir, RecordFile))
	if err != nil || strings.Count(string(raw), `"authorization_placeholder":false`) != 6 || strings.Count(string(raw), `"authorization_placeholder":true`) != 2 || strings.Contains(string(raw), "CODEX-OWN-KEY") || strings.Contains(string(raw), PlaceholderKey) {
		t.Errorf("the record: %v\n%s", err, raw)
	}
}

// OpenAI not reached is the server's passing trouble, in a Codex turn's
// verdict as in the hold, told by one classification (Upstream). This is the
// record's part: the broker's 502 when OpenAI could not be reached is a line
// of kind unreachable, counted among the failures upstream, which the
// launcher's verdict reads, and not among the refusals; a refusal of the run's
// own request is counted apart; and no kind of the broker's own is a failure
// upstream. The launcher's part is runner/codex's test of this name, the run's
// record run's, and the hold and the judgement daemon's, each taking the shape
// this part writes.
func TestOpenAINotReachedGoesAgain(t *testing.T) {
	w := newWorld(t, answers(""), func(s *Setup) {
		s.upstream = &upstream{base: s.upstream.base, roots: s.upstream.roots, dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("no route to OpenAI")
		}}
	})
	w.ask(nil)
	w.do(http.MethodGet, "/v1/files", nil, nil)
	lines := w.lines()
	if len(lines) != 2 || lines[0].Kind != KindUnreachable || lines[0].Status != http.StatusBadGateway || lines[0].End != "" || lines[1].Kind != KindPath {
		t.Fatalf("the record: %+v", lines)
	}
	if got := w.Totals(); len(got.Failures) != 1 || got.Failures[KindUnreachable] != 1 || len(got.Refusals) != 1 || got.Refusals[KindPath] != 1 {
		t.Errorf("the failures upstream %v, the refusals %v", got.Failures, got.Refusals)
	}
	for _, kind := range []string{KindUnreachable, KindOverloaded, KindCutShort, "invalid_api_key", "insufficient_quota", "rate_limit_exceeded", "server_error", "status_502"} {
		if !Upstream(kind) {
			t.Errorf("%s is not a failure upstream", kind)
		}
	}
	for _, kind := range []string{"", KindPeer, KindConnect, KindTLS, KindHost, KindPath, KindWebSocket, KindCancelled, KindEncoding, KindMarker, KindBody,
		KindTurnCap, KindDollarCap, KindUnpriced, KindEnding, KindKeyRefused, KindQuotaSpent, KindPlanLimit, KindTokenStale} {
		if Upstream(kind) {
			t.Errorf("the broker's own %q is a failure upstream", kind)
		}
	}
}
