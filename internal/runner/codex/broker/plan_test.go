package broker

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// folderTokens stands in for the credentials folder a plan run's broker reads
// its account's access token from: each read answers the token now, and a
// test moves it on (renew), as the daemon's renewal does.
type folderTokens struct {
	mu    sync.Mutex
	now   string
	after []string
	reads int
	fail  error
}

func (f *folderTokens) AccessToken(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.fail != nil {
		return "", f.fail
	}
	token := f.now
	if len(f.after) > 0 {
		f.now, f.after = f.after[0], f.after[1:]
	}
	return token, nil
}

// renew makes token the folder's from the next read on, and then those of
// after, one a read.
func (f *folderTokens) renew(token string, after ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now, f.after = token, after
}

// onPlan is a setup's edit for a subscription account: no key, the tokens'
// source in its place.
func onPlan(tokens *folderTokens) func(*Setup) {
	return func(s *Setup) { s.Key, s.Tokens = "", tokens }
}

// shortStale shortens the broker's wait for a newer access token for a test.
func shortStale(t *testing.T, wait time.Duration) {
	was, every := staleWait, staleEvery
	staleWait, staleEvery = wait, 10*time.Millisecond
	t.Cleanup(func() { staleWait, staleEvery = was, every })
}

// A plan run's broker sets each request's Authorization from the folder's
// current access token, read before it, so that a token renewed mid-run is
// the next request's; a 401 reads the folder again and sends the request
// again once where the token changed, a second 401 ending the run on a stale
// token, as does a 401 on a token that did not change within the wait, sent
// once, never as a refused key; and every token it read is taken out of what
// it writes, its record and its log, as each is read.
func TestAPlanRunsBrokerSendsTheFoldersCurrentToken(t *testing.T) {
	shortStale(t, 100*time.Millisecond)
	const first, renewed, third = "tok_first_7f3e9c", "tok_renewed_2b4a1d", "tok_third_5c6d7e"
	refused := map[string]bool{}
	var mu sync.Mutex
	var seen []string
	upstream := func(rw http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		mu.Lock()
		seen = append(seen, token)
		no := refused[token]
		mu.Unlock()
		switch {
		case no:
			rw.WriteHeader(http.StatusUnauthorized)
			io.WriteString(rw, `{"error":{"message":"Your token `+token+` expired.","code":"token_expired"}}`)
		case r.URL.Path == "/v1/models":
			// A failure whose code names the token, which the record would
			// keep as its kind were the token not scrubbed.
			rw.WriteHeader(http.StatusInternalServerError)
			io.WriteString(rw, `{"error":{"code":"`+token+`"}}`)
		default:
			answers(usage(10, 0, 0, 5, 0))(rw, r)
		}
	}
	tokens := &folderTokens{now: first}
	w := newWorld(t, upstream, onPlan(tokens))
	if resp, _ := w.ask(nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("a plan run's request: %s", resp.Status)
	}
	tokens.renew(renewed)
	if resp, _ := w.ask(nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("the request after a renewal: %s", resp.Status)
	}
	mu.Lock()
	refused[renewed] = true
	mu.Unlock()
	tokens.renew(renewed, third)
	if resp, _ := w.ask(nil); resp.StatusCode != http.StatusOK || w.p.End() != nil {
		t.Fatalf("a 401 on a token the folder has since replaced: %s, end %+v", resp.Status, w.p.End())
	}
	w.do(http.MethodGet, modelsPath, nil, nil)
	if want := []string{first, renewed, renewed, third, third}; strings.Join(seen, " ") != strings.Join(want, " ") {
		t.Errorf("the upstream saw %q, want %q", seen, want)
	}
	lines := w.lines()
	if len(lines) != 4 || lines[0].Retried || !lines[2].Retried || lines[2].Upstream != http.StatusOK || lines[2].Kind != "" || lines[3].Kind != "[redacted]" {
		t.Errorf("the record: %+v", lines)
	}
	record, _ := os.ReadFile(filepath.Join(w.s.RunDir, RecordFile))
	for _, token := range []string{first, renewed, third} {
		if strings.Contains(string(record), token) || strings.Contains(w.logs.String(), token) {
			t.Errorf("the record or the log holds a token the broker read:\n%s\n%s", record, w.logs.String())
		}
	}

	for _, c := range []struct {
		name  string
		after []string
		sent  int
	}{
		{"a second 401 on the folder's newer token", []string{renewed}, 2},
		{"a 401 with no newer token in the folder", nil, 1},
	} {
		mu.Lock()
		refused[first], refused[renewed], seen = true, true, nil
		mu.Unlock()
		tokens := &folderTokens{now: first, after: c.after}
		w := newWorld(t, upstream, onPlan(tokens))
		resp, raw := w.ask(nil)
		if e := errorOf(t, raw); resp.StatusCode != http.StatusBadRequest || e["code"] != nil || w.p.End() == nil || w.p.End().Kind != KindTokenStale || !strings.Contains(w.p.End().Why, "OpenAI refused the account's access token (401, token_expired)") || len(w.host.Asked()) != c.sent {
			t.Errorf("%s: %s %q, end %+v, sent %d", c.name, resp.Status, raw, w.p.End(), len(w.host.Asked()))
		}
		if strings.Contains(string(raw), first) || strings.Contains(string(raw), renewed) {
			t.Errorf("%s: Codex was told a token: %q", c.name, raw)
		}
	}
}

// A 401 on a plan run whose token the folder has not replaced waits for the
// daemon's renewal, reading the folder again until a newer token comes within
// the wait, then sends the request again with it and the run goes on; a
// sign-in the broker cannot read ends the run on a stale token too, never a
// refused key, Codex told no token; and a 403 on a plan run is a refused
// sign-in still, naming `saasy login chatgpt`.
func TestAPlanRunsStaleTokenWaitsForTheDaemonsRenewal(t *testing.T) {
	shortStale(t, 5*time.Second)
	const expired, renewed = "tok_expired_4e5f6a", "tok_renewed_8b9c0d"
	upstream := func(rw http.ResponseWriter, r *http.Request) {
		if strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") == expired {
			rw.WriteHeader(http.StatusUnauthorized)
			io.WriteString(rw, `{"error":{"message":"Your access token expired.","code":"token_expired"}}`)
			return
		}
		answers(usage(10, 0, 0, 5, 0))(rw, r)
	}
	tokens := &folderTokens{now: expired}
	w := newWorld(t, upstream, onPlan(tokens))
	go func() {
		time.Sleep(100 * time.Millisecond)
		tokens.renew(renewed)
	}()
	if resp, _ := w.ask(nil); resp.StatusCode != http.StatusOK || w.p.End() != nil {
		t.Fatalf("a 401 whose token a renewal mends within the wait: %s, end %+v", resp.Status, w.p.End())
	}
	if lines := w.lines(); len(lines) != 1 || !lines[0].Retried || lines[0].Upstream != http.StatusOK || lines[0].Kind != "" || lines[0].End != "" || len(w.host.Asked()) != 2 {
		t.Errorf("the record of a request sent again on the renewed token: %+v, sent %d", lines, len(w.host.Asked()))
	}

	unreadable := &folderTokens{fail: errors.New("its tokens of another sign-in than its record's")}
	w = newWorld(t, upstream, onPlan(unreadable))
	resp, raw := w.ask(nil)
	if resp.StatusCode != http.StatusBadRequest || w.p.End() == nil || w.p.End().Kind != KindTokenStale || !strings.Contains(w.p.End().Why, "the account's sign-in could not be read") || len(w.host.Asked()) != 0 {
		t.Errorf("an unreadable sign-in: %s %q, end %+v", resp.Status, raw, w.p.End())
	}

	w = newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(http.StatusForbidden)
		io.WriteString(rw, `{"error":{"message":"No access.","code":"forbidden"}}`)
	}, onPlan(&folderTokens{now: renewed}))
	resp, raw = w.ask(nil)
	if resp.StatusCode != http.StatusBadRequest || w.p.End() == nil || w.p.End().Kind != KindKeyRefused || !strings.Contains(w.p.End().Why, "`saasy login chatgpt keyed`") || strings.Contains(string(raw), renewed) {
		t.Errorf("a 403 on a plan run: %s %q, end %+v", resp.Status, raw, w.p.End())
	}
}

// The plan's usage limit never reaches Codex: as a 429 before a stream, as a
// stream's response.failed event, and as its error event, the events before it
// passed on and it held back; each is a kind of its own in the record, with
// OpenAI's message, and ends the run. The plan's usage unavailable, a 503,
// passes to Codex as any 5xx and ends nothing.
func TestThePlansLimitEndsTheRunAndNeverReachesCodex(t *testing.T) {
	const message = "You've hit your usage limit for this plan."
	limit := `{"error":{"type":"usage_limit_reached","code":"` + PlanLimitCode + `","message":"` + message + `"}}`
	created := "event: response.created\ndata: {\"type\":\"response.created\"}\n\n"
	for _, c := range []struct {
		name   string
		status int
		answer string
		end    string
	}{
		{"a 429", http.StatusTooManyRequests, limit, KindPlanLimit},
		{"a response.failed event", http.StatusOK, created + "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"model\":\"" + model + "\",\"error\":{\"code\":\"" + PlanLimitCode + "\",\"message\":\"" + message + "\"}}}\n\n", KindPlanLimit},
		{"an error event", http.StatusOK, created + "event: error\ndata: {\"type\":\"error\",\"code\":\"" + PlanLimitCode + "\",\"message\":\"" + message + "\"}\n\n", KindPlanLimit},
		{"the plan's usage unavailable", http.StatusServiceUnavailable, `{"error":{"code":"subscription_sharing_usage_unavailable","message":"Try again shortly."}}`, ""},
	} {
		w := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
			rw.WriteHeader(c.status)
			io.WriteString(rw, c.answer)
		}, onPlan(&folderTokens{now: "tok_plan_0a1b2c"}))
		resp, raw := w.ask(nil)
		if c.end == "" {
			if resp.StatusCode != c.status || string(raw) != c.answer || w.p.End() != nil {
				t.Errorf("%s: %s %q, end %+v; want it passed on", c.name, resp.Status, raw, w.p.End())
			}
			continue
		}
		if strings.Contains(string(raw), PlanLimitCode) || strings.Contains(string(raw), message) || w.p.End() == nil || w.p.End().Kind != c.end {
			t.Errorf("%s: Codex got %s %q, end %+v", c.name, resp.Status, raw, w.p.End())
		}
		if c.status == http.StatusOK && !strings.HasPrefix(string(raw), created) {
			t.Errorf("%s: the events before the limit were not passed on: %q", c.name, raw)
		}
		if lines := w.lines(); len(lines) != 1 || lines[0].Kind != KindPlanLimit && lines[0].Kind != PlanLimitCode || lines[0].End != KindPlanLimit || lines[0].Message != message {
			t.Errorf("%s: the record has %+v", c.name, lines)
		}
	}
}
