package broker

import (
	"bufio"
	"bytes"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The API's two paths alone are forwarded, every other path, method, and
// query answered 403, the ChatGPT backend's among them, and a WebSocket 426,
// none of them upstream; each path's own headers alone, Authorization the
// account's key; Cookie, Set-Cookie, Accept-Encoding, Proxy-Authorization,
// the organization and project, the plan login's headers, and the headers a
// Connection names dropped both ways, but those an answer's names beside
// close, which Go's transport hides; Content-Encoding answered 400, by any of
// its values; and an answer passed on while the upstream is still streaming
// it.
func TestTheBrokerForwardsTheAPIsTwoPathsAlone(t *testing.T) {
	w := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Set-Cookie", "upstream=1")
		rw.Header().Set("X-Request-Id", "req-1")
		rw.Header().Set("Connection", "X-Hop")
		rw.Header().Set("X-Hop", "1")
		rw.Header().Set("Proxy-Authorization", "Basic upstream")
		answers(usage(10, 0, 0, 5, 0))(rw, r)
	}, nil)
	responses := []string{"Accept", "Content-Type", "Originator", "Session-Id", "Thread-Id", "User-Agent", "Version", "X-Client-Request-Id", "X-Codex-Beta-Features",
		"X-Codex-Exclude", "X-Codex-Exclude-Stream-Fields", "X-Codex-Installation-Id", "X-Codex-Turn-Metadata", "X-Codex-Turn-State", "X-Codex-Window-Id",
		"X-Openai-Internal-Codex-Responses-Lite", "X-Openai-Subagent"}
	models := []string{"Originator", "User-Agent", "Version"}
	sent := http.Header{"Authorization": {"Bearer codex-placeholder"}, "Cookie": {"c=1"}, "Accept-Encoding": {"gzip, zstd"}, "X-Elsewhere": {"1"}, "Proxy-Authorization": {"Basic codex"},
		"Openai-Organization": {"org-other"}, "Openai-Project": {"proj-other"}, "Chatgpt-Account-Id": {"acct-1"}, "X-Codex-Routing-Hint": {"model=" + model},
		"X-Openai-Account-Routing-Override": {"us"}}
	for _, name := range responses {
		sent[name] = []string{"value of " + name}
	}
	withoutTurnState := slices.DeleteFunc(append(slices.Clone(responses), "Content-Length"), func(n string) bool { return n == "X-Codex-Turn-State" })
	for _, c := range []struct {
		method, path, query string
		body                []byte
		takes               []string
		hop                 string
	}{
		{http.MethodPost, responsesPath, "", modelBody(nil), append(slices.Clone(responses), "Content-Length"), ""},
		{http.MethodPost, responsesPath, "", modelBody(nil), withoutTurnState, "X-Codex-Turn-State"},
		{http.MethodGet, modelsPath, "client_version=0.164.0", nil, models, ""},
	} {
		header := sent.Clone()
		if c.hop != "" {
			header["Connection"] = []string{c.hop}
		}
		resp, _ := w.do(c.method, c.path, c.body, header)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Request-Id") != "req-1" || resp.Header.Values("Set-Cookie") != nil ||
			resp.Header.Values("X-Hop") != nil || resp.Header.Values("Proxy-Authorization") != nil {
			t.Errorf("%s: %s, headers %v", c.path, resp.Status, resp.Header)
		}
		asked := w.host.Asked()[len(w.host.Asked())-1]
		path, _, _ := strings.Cut(c.path, "?")
		var names []string
		for name := range asked.Header {
			names = append(names, name)
		}
		want := append(slices.Clone(c.takes), "Authorization")
		slices.Sort(names)
		slices.Sort(want)
		if asked.Method != c.method || asked.Path != path || asked.Query != c.query || !slices.Equal(names, want) {
			t.Errorf("%s reached the upstream as %s %s?%s with %v; want %v", c.path, asked.Method, asked.Path, asked.Query, names, want)
		}
		if asked.Header.Values("Authorization")[0] != "Bearer "+testKey || len(asked.Header.Values("Authorization")) != 1 || asked.Header.Get("User-Agent") != "value of User-Agent" {
			t.Errorf("%s: Authorization is not the account's key alone, or Codex's User-Agent is not kept", c.path)
		}
		// A model answer is passed on as it streams: no length is passed.
		if c.method == http.MethodPost && resp.ContentLength != -1 {
			t.Errorf("a model answer is passed on with a length, %d: the broker held it whole before passing it on, where it streams it as it comes (Codex 0.177.4 reads to response.completed and not to the body's end, so a length holds back no request of Codex's)", resp.ContentLength)
		}
	}

	asked := len(w.host.Asked())
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, responsesPath},
		{http.MethodPut, responsesPath},
		{http.MethodPost, responsesPath + "?stream=false"},
		{http.MethodPost, "/v1/%72esponses"},
		{http.MethodPost, "/v1/responses/compact"},
		{http.MethodGet, "/v1/responses/resp_1"},
		{http.MethodPost, modelsPath},
		{http.MethodGet, "/v1/models"},
		{http.MethodGet, "/v1/models/" + model + "?client_version=0.164.0"},
		{http.MethodGet, modelsPath + "&extra=1"},
		{http.MethodGet, modelsPath + "&client_version=0.165.0"},
		{http.MethodGet, "/v1/models?client_version=%20"},
		{http.MethodPost, "/v1/chat/completions"},
		{http.MethodGet, "/v1/files"},
		{http.MethodPost, "/v1/realtime/sessions"},
		{http.MethodPost, "/backend-api/codex/responses"},
		{http.MethodGet, "/backend-api/codex/models?client_version=0.164.0"},
		{http.MethodGet, "/backend-api/wham/accounts/check"},
		{http.MethodGet, "/"},
	} {
		if resp, _ := w.do(c.method, c.path, nil, nil); resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s: %s", c.method, c.path, resp.Status)
		}
	}
	// Header.Get reads a first value alone: an empty one before a real one.
	for name, upgrade := range map[string]http.Header{
		"a WebSocket":                      {"Upgrade": {"websocket"}, "Connection": {"Upgrade"}, "Sec-Websocket-Key": {"dGhlIHNhbXBsZSBub25jZQ=="}, "Sec-Websocket-Version": {"13"}},
		"an empty Upgrade, then websocket": {"Upgrade": {"", "websocket"}},
		"a Connection naming upgrade":      {"Connection": {"keep-alive, upgrade"}},
	} {
		if resp, _ := w.do(http.MethodPost, responsesPath, modelBody(nil), upgrade); resp.StatusCode != http.StatusUpgradeRequired {
			t.Errorf("%s is answered %s", name, resp.Status)
		}
	}
	if len(w.host.Asked()) != asked || w.p.End() != nil {
		t.Errorf("a refused request reached the upstream (%d), or ended the run: %+v", len(w.host.Asked())-asked, w.p.End())
	}

	// Go's transport deletes an answer's whole Connection header where it
	// holds close, so a header named beside close reaches Codex: the broker
	// never sees the name (repo gotchas).
	closing := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Connection", "close, X-Beside-Close")
		rw.Header().Set("X-Beside-Close", "1")
		answers("")(rw, r)
	}, nil)
	if resp, _ := closing.do(http.MethodGet, modelsPath, nil, nil); resp.StatusCode != http.StatusOK || resp.Header.Get("X-Beside-Close") != "1" {
		t.Errorf("a header named beside close: %s, %v", resp.Status, resp.Header)
	}

	for _, values := range [][]string{{"zstd"}, {"", "zstd"}} {
		encoded := newWorld(t, answers(""), nil)
		resp, raw := encoded.do(http.MethodPost, responsesPath, modelBody(nil), http.Header{"Content-Encoding": values})
		if e := errorOf(t, raw); resp.StatusCode != http.StatusBadRequest || e["code"] != nil || len(encoded.host.Asked()) != 0 || encoded.p.End().Kind != KindEncoding {
			t.Errorf("a body carrying Content-Encoding %q: %s, %v, upstream %d, end %+v", values, resp.Status, e, len(encoded.host.Asked()), encoded.p.End())
		}
	}

	// The upstream holds its answer after the first event until the client has
	// read it.
	release := make(chan struct{})
	streaming := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		io.WriteString(rw, "event: response.created\ndata: {\"type\":\"response.created\"}\n\n")
		rw.(http.Flusher).Flush()
		<-release
		io.WriteString(rw, stream(model, usage(1, 0, 0, 1, 0)))
	}, nil)
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	first, rest := make(chan string, 1), make(chan string, 1)
	go func() {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://"+Host+responsesPath, bytes.NewReader(modelBody(nil)))
		held, err := streaming.client().Do(req)
		if err != nil {
			first <- err.Error()
			return
		}
		defer held.Body.Close()
		br := bufio.NewReader(held.Body)
		line, _ := br.ReadString('\n')
		first <- line
		all, _ := io.ReadAll(br)
		rest <- string(all)
	}()
	select {
	case line := <-first:
		if line != "event: response.created\n" {
			t.Errorf("the first line passed on: %q", line)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the answer's first event did not reach the client while the upstream streamed")
	}
	close(release)
	if all := <-rest; !strings.Contains(all, "response.completed") {
		t.Errorf("the rest of the answer: %q", all)
	}
}

// Each header Codex 0.177.4 sent on a model request on an API key reaches
// OpenAI as it came, X-Codex-Exclude, X-Codex-Exclude-Stream-Fields,
// X-Codex-Installation-Id, and X-Openai-Internal-Codex-Responses-Lite among
// them, with Content-Length the body's and Authorization the account's key
// alone; Accept-Encoding, and an organization or a project, never do.
func TestEachHeaderCodexSendsOnAModelRequestReachesOpenAIAsItCame(t *testing.T) {
	w := newWorld(t, answers(usage(10, 0, 0, 5, 0)), nil)
	passed := []string{"Accept", "Content-Type", "Originator", "Session-Id", "Thread-Id", "User-Agent", "Version", "X-Client-Request-Id",
		"X-Codex-Beta-Features", "X-Codex-Exclude", "X-Codex-Exclude-Stream-Fields", "X-Codex-Installation-Id", "X-Codex-Turn-Metadata",
		"X-Codex-Window-Id", "X-Openai-Internal-Codex-Responses-Lite"}
	dropped := []string{"Accept-Encoding", "Openai-Organization", "Openai-Project"}
	sent := http.Header{"Authorization": {"Bearer " + PlaceholderKey}}
	for _, name := range append(slices.Clone(passed), dropped...) {
		sent[name] = []string{"value of " + name}
	}
	if resp, _ := w.do(http.MethodPost, responsesPath, modelBody(nil), sent); resp.StatusCode != http.StatusOK {
		t.Fatalf("the model request: %s", resp.Status)
	}
	asked := w.host.Asked()
	if len(asked) != 1 {
		t.Fatalf("the upstream was asked %d times", len(asked))
	}
	got := asked[0].Header
	for _, name := range passed {
		if v := got.Values(name); len(v) != 1 || v[0] != "value of "+name {
			t.Errorf("%s reached OpenAI as %q, not as it came", name, v)
		}
	}
	for _, name := range dropped {
		if v, ok := got[name]; ok {
			t.Errorf("%s reached OpenAI: %q", name, v)
		}
	}
	if v := got.Values("Authorization"); len(v) != 1 || v[0] != "Bearer "+testKey {
		t.Error("Authorization is not the account's key alone")
	}
	if got.Get("Content-Length") != strconv.Itoa(len(asked[0].Body)) || len(got) != len(passed)+2 {
		t.Errorf("OpenAI was sent %v, not the headers listed, Authorization, and Content-Length alone", slices.Sorted(maps.Keys(got)))
	}
}

// PassedOn names, of the headers a request's line records, those that reached
// OpenAI on each route, Authorization and Content-Length aside, and none on a
// method and path no route is; the real-CLI test logs it.
func TestPassedOnNamesTheHeadersThatReachOpenAI(t *testing.T) {
	sent := []string{"Accept", "Accept-Encoding", "Content-Type", "Openai-Organization", "Originator", "Session-Id", "User-Agent", "Version", "X-Codex-Turn-State", "X-Not-Listed"}
	for _, c := range []struct {
		method, target string
		body           []byte
	}{{http.MethodPost, responsesPath, modelBody(nil)}, {http.MethodGet, modelsPath, nil}} {
		w := newWorld(t, answers(usage(10, 0, 0, 5, 0)), nil)
		h := http.Header{"Authorization": {"Bearer " + PlaceholderKey}}
		for _, name := range sent {
			h[name] = []string{"value of " + name}
		}
		if resp, _ := w.do(c.method, c.target, c.body, h); resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %s", c.method, c.target, resp.Status)
		}
		asked := w.host.Asked()
		if len(asked) != 1 {
			t.Fatalf("the upstream was asked %d times", len(asked))
		}
		reached := []string{}
		for name := range asked[0].Header {
			if name != "Authorization" && name != "Content-Length" {
				reached = append(reached, name)
			}
		}
		slices.Sort(reached)
		path, _, _ := strings.Cut(c.target, "?")
		if got := PassedOn(c.method, path, append([]string{"Authorization"}, sent...)); len(got) == 0 || !slices.Equal(got, reached) {
			t.Errorf("%s %s: PassedOn says %v, and %v reached OpenAI", c.method, path, got, reached)
		}
	}
	if got := PassedOn(http.MethodGet, responsesPath, sent); got != nil {
		t.Errorf("a method and path no route is: %v", got)
	}
}

// A 401 or a 403 upstream, the key refused, and a 429 whose error names a
// spent quota by its type or one of its codes, on either path, are answered
// 400 with saasy's words and no code, OpenAI's answer never passed on, sent
// once, and the launcher told, the end's kind saying which, the line keeping
// OpenAI's kind; any other 429, a rate limit among them, a long one whole, and
// a 5xx pass to Codex as OpenAI wrote them, and end nothing.
func TestARefusedKeyOrASpentQuotaNeverReachesCodex(t *testing.T) {
	long := `{"error":{"code":"rate_limit_exceeded","type":"tokens","message":"` + strings.Repeat("slow down ", 8<<10) + `"}}`
	for _, c := range []struct {
		name, path   string
		status       int
		answer       string
		end, kind    string
		passedStatus int
	}{
		{"a wrong key", responsesPath, 401, `{"error":{"message":"Incorrect API key provided: sk-proj-****.","type":"invalid_request_error","param":null,"code":"invalid_api_key"}}`, KindKeyRefused, "invalid_api_key", 0},
		{"a key refused on the models path", modelsPath, 401, `{"error":{"message":"Incorrect API key provided.","type":"invalid_request_error","code":"invalid_api_key"}}`, KindKeyRefused, "invalid_api_key", 0},
		{"a key without the permission", responsesPath, 403, `{"error":{"message":"You have insufficient permissions for this operation.","type":"invalid_request_error","code":null}}`, KindKeyRefused, "invalid_request_error", 0},
		{"a 403 with no error object", modelsPath, 403, `forbidden`, KindKeyRefused, "status_403", 0},
		{"the quota by its type", responsesPath, 429, `{"error":{"message":"You exceeded your current quota.","type":"insufficient_quota","code":null}}`, KindQuotaSpent, "insufficient_quota", 0},
		{"the quota by its code", responsesPath, 429, `{"error":{"message":"You exceeded your current quota.","type":"requests","code":"insufficient_quota"}}`, KindQuotaSpent, "insufficient_quota", 0},
		{"the credit spent", responsesPath, 429, `{"error":{"type":"invalid_request_error","code":"credit_balance_exhausted"}}`, KindQuotaSpent, "credit_balance_exhausted", 0},
		{"the organization's spend limit", modelsPath, 429, `{"error":{"code":"organization_spend_limit_exceeded"}}`, KindQuotaSpent, "organization_spend_limit_exceeded", 0},
		{"the project's spend limit", responsesPath, 429, `{"error":{"code":"project_spend_limit_exceeded"}}`, KindQuotaSpent, "project_spend_limit_exceeded", 0},
		{"the organization's usage limit", responsesPath, 429, `{"error":{"code":"organization_usage_limit_exceeded"}}`, KindQuotaSpent, "organization_usage_limit_exceeded", 0},
		{"a rate limit", responsesPath, 429, `{"error":{"message":"Rate limit reached.","type":"tokens","code":"rate_limit_exceeded"}}`, "", "rate_limit_exceeded", 429},
		{"a rate limit past what is read of it", responsesPath, 429, long, "", "status_429", 429},
		{"a quota code in another case", responsesPath, 429, `{"error":{"code":"Insufficient_Quota"}}`, "", "status_429", 429},
		{"an overload", responsesPath, 503, `{"error":{"message":"The server is overloaded.","type":"server_is_overloaded"}}`, "", KindOverloaded, 503},
		{"a server error", modelsPath, 500, `{"error":{"message":"The server had an error.","type":"server_error"}}`, "", "server_error", 500},
	} {
		w := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(c.status)
			io.WriteString(rw, c.answer)
		}, nil)
		method, body := http.MethodGet, []byte(nil)
		if c.path == responsesPath {
			method, body = http.MethodPost, modelBody(nil)
		}
		resp, raw := w.do(method, c.path, body, nil)
		if len(w.host.Asked()) != 1 {
			t.Errorf("%s: the upstream was asked %d times, want once", c.name, len(w.host.Asked()))
		}
		if c.end == "" {
			if resp.StatusCode != c.passedStatus || string(raw) != c.answer || w.p.End() != nil {
				t.Errorf("%s: %s %.200q, end %+v; want OpenAI's answer passed on", c.name, resp.Status, raw, w.p.End())
			}
			if lines := w.lines(); len(lines) != 1 || lines[0].Kind != c.kind || lines[0].End != "" || lines[0].Status != c.status || lines[0].Upstream != c.status {
				t.Errorf("%s: the record has %+v", c.name, lines)
			}
			continue
		}
		if e := errorOf(t, raw); resp.StatusCode != http.StatusBadRequest || e["code"] != nil || strings.Contains(string(raw), c.answer) || w.p.End() == nil || w.p.End().Kind != c.end {
			t.Errorf("%s: %s %q, end %+v", c.name, resp.Status, raw, w.p.End())
		}
		if lines := w.lines(); len(lines) != 1 || lines[0].Kind != c.kind || lines[0].End != c.end || lines[0].Upstream != c.status || lines[0].Status != http.StatusBadRequest {
			t.Errorf("%s: the record has %+v", c.name, lines)
		}
		if got := w.p.Totals(); got.Refusals[c.end] != 1 || got.Failures[c.kind] != 1 || got.Turns != 0 || got.USD != 0 {
			t.Errorf("%s: the totals %+v", c.name, got)
		}
	}
}
