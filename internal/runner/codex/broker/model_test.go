package broker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// Another model, another effort or none, a tool OpenAI runs in tools, in an
// additional_tools item, or in a namespace, a tool with no type, a
// service_tier, a body not streamed, a key Codex does not send or one of
// another case, a key the checks read in another case in reasoning, a tool,
// a namespace, or input, store not false, an image not a data: URL or a
// file_url, one under a nested additional_tools object among them, an input
// item that is a configuration_update, one that does not parse, and one past
// 64 MiB are each answered 400 with no error code, nothing upstream, and the
// launcher told; a per-request cache lifetime, a key only a later Codex
// sends, among them; a key sent twice reaches OpenAI once, as the broker read
// it; a request whose body comes after an end is not sent;
// one body is read at a time; and no model request goes upstream before the
// session-start marker, a plain file.
func TestTheBrokerPinsTheModelRequest(t *testing.T) {
	tools := func(list ...any) func(map[string]any) {
		return func(b map[string]any) { b["tools"] = list }
	}
	inInput := func(tool any) func(map[string]any) {
		return func(b map[string]any) {
			item := b["input"].([]any)[0].(map[string]any)
			item["tools"] = append(item["tools"].([]any), tool)
		}
	}
	content := func(part any) func(map[string]any) {
		return func(b map[string]any) {
			b["input"].([]any)[1].(map[string]any)["content"] = []any{map[string]any{"type": "input_text", "text": "look"}, part}
		}
	}
	webSearch := map[string]any{"type": "web_search"}
	for _, c := range []struct {
		name, why string
		edit      func(map[string]any)
		raw       []byte
	}{
		{"another model", `asks for model "gpt-6-luna"`, func(b map[string]any) { b["model"] = "gpt-6-luna" }, nil},
		{"another effort", `asks for effort "xhigh"`, func(b map[string]any) { b["reasoning"] = map[string]any{"effort": "xhigh"} }, nil},
		{"no effort", "names no reasoning.effort", func(b map[string]any) { b["reasoning"] = map[string]any{"summary": "auto"} }, nil},
		{"no reasoning", "names no reasoning.effort", func(b map[string]any) { delete(b, "reasoning") }, nil},
		{"a server-side tool in tools", `tools[1] is a "web_search" tool`, tools(map[string]any{"type": "function", "name": "f"}, webSearch), nil},
		{"one in an additional_tools item", `input[0].tools[1] is a "web_search" tool`, inInput(webSearch), nil},
		{"one inside a namespace", `input[0].tools[0].tools[2] is a "mcp" tool`, func(b map[string]any) {
			ns := b["input"].([]any)[0].(map[string]any)["tools"].([]any)[0].(map[string]any)
			ns["tools"] = append(ns["tools"].([]any), map[string]any{"type": "mcp", "server_url": "https://example.com"})
		}, nil},
		{"a namespace in a namespace", `input[0].tools[1].tools[0] is a "namespace" tool`, inInput(map[string]any{"type": "namespace", "tools": []any{map[string]any{"type": "namespace"}}}), nil},
		{"a tool with no type", "input[0].tools[1] names no type", inInput(map[string]any{"name": "shell"}), nil},
		{"tools not a list", "tools is not a list", func(b map[string]any) { b["tools"] = map[string]any{"type": "function"} }, nil},
		{"a service_tier", "names a service_tier", func(b map[string]any) { b["service_tier"] = "priority" }, nil},
		{"a service_tier of null", "names a service_tier", func(b map[string]any) { b["service_tier"] = nil }, nil},
		{"a body not streamed", "is not streamed", func(b map[string]any) { b["stream"] = false }, nil},
		{"a key Codex does not send", `has the key "previous_response_id"`, func(b map[string]any) { b["previous_response_id"] = "resp_0" }, nil},
		{"a per-request cache lifetime", `has the key "prompt_cache_retention"`, func(b map[string]any) { b["prompt_cache_retention"] = "24h" }, nil},
		{"tools in another case", `has the key "Tools"`, func(b map[string]any) { b["Tools"] = []any{webSearch} }, nil},
		{"service_tier in another case", `has the key "Service_Tier"`, func(b map[string]any) { b["Service_Tier"] = "priority" }, nil},
		{"reasoning's effort in another case", "reasoning.Effort is effort in another case", func(b map[string]any) {
			b["reasoning"] = map[string]any{"effort": "high", "Effort": "xhigh"}
		}, nil},
		{"a tool's type in another case", "tools[0].Type is type in another case", tools(map[string]any{"type": "function", "name": "f", "Type": "web_search"}), nil},
		{"a namespace's tools in another case", "input[0].tools[0].Tools is tools in another case", func(b map[string]any) {
			b["input"].([]any)[0].(map[string]any)["tools"].([]any)[0].(map[string]any)["Tools"] = []any{webSearch}
		}, nil},
		{"an input item's type in another case", "input[1].Type is type in another case", func(b map[string]any) {
			b["input"].([]any)[1].(map[string]any)["Type"] = "additional_tools"
		}, nil},
		{"a content part's type in another case", "input[1].content[1].Type is type in another case", content(map[string]any{"type": "input_text", "Type": "input_image", "text": "x"}), nil},
		{"store true", "does not set store to false", func(b map[string]any) { b["store"] = true }, nil},
		{"no store", "does not set store to false", func(b map[string]any) { delete(b, "store") }, nil},
		{"a remote image", "input[1].content[1].image_url is not a data: URL", content(map[string]any{"type": "input_image", "image_url": "https://example.com/a.png"}), nil},
		{"an image by its file alone", "input[1].content[1] is an input_image with no image_url", content(map[string]any{"type": "input_image", "file_id": "file_1"}), nil},
		{"a file_url", "input[1].content[1].file_url names a file_url", content(map[string]any{"type": "input_file", "file_url": "https://example.com/a.pdf"}), nil},
		// An effort past the top-level one, which the run's Codex never sends,
		// in any case.
		{"a configuration_update", "input[2] is a configuration_update", func(b map[string]any) {
			b["input"] = append(b["input"].([]any), map[string]any{"type": "configuration_update", "reasoning": map[string]any{"effort": "max"}})
		}, nil},
		{"a configuration_update in another case", "input[2] is a configuration_update", func(b map[string]any) {
			b["input"] = append(b["input"].([]any), map[string]any{"type": "Configuration_Update"})
		}, nil},
		// Only an additional_tools item of input's own list holds definitions,
		// which clientTools reads; one nested deeper is walked.
		{"a remote image under a nested additional_tools", "input[1].content[1].tools[0].image_url is not a data: URL", content(map[string]any{
			"type": "additional_tools", "tools": []any{map[string]any{"type": "input_image", "image_url": "https://example.com/a.png"}},
		}), nil},
		{"a body that does not parse", "is not a JSON object", nil, []byte(`{"model":"gpt-6-astra",`)},
		{"two values", "more than one JSON value", nil, append(modelBody(nil), []byte(" {}")...)},
		{"a body past 64 MiB", "past 64 MiB", nil, []byte(`{"model":"` + strings.Repeat("a", maxBody) + `"}`)},
	} {
		w := newWorld(t, answers(""), nil)
		body := c.raw
		if body == nil {
			body = modelBody(c.edit)
		}
		resp, raw := w.do(http.MethodPost, responsesPath, body, nil)
		e := errorOf(t, raw)
		message, _ := e["message"].(string)
		if resp.StatusCode != http.StatusBadRequest || e["code"] != nil || !strings.HasPrefix(message, "saasy: ") || !strings.Contains(message, c.why) {
			t.Errorf("%s: %s %v", c.name, resp.Status, e)
		}
		if end := w.p.End(); len(w.host.Asked()) != 0 || end == nil || end.Kind != KindBody || !strings.Contains(end.Why, c.why) {
			t.Errorf("%s: upstream asked %d, end %+v", c.name, len(w.host.Asked()), end)
		}
		if again, _ := w.ask(nil); again.StatusCode != http.StatusBadRequest || len(w.host.Asked()) != 0 {
			t.Errorf("%s: a model request after the end: %s", c.name, again.Status)
		}
	}

	// A key twice: the last as Go reads it, and as OpenAI reads the one the
	// broker writes; numbers kept exact, no HTML escaping, and an image as a
	// data: URL taken.
	w := newWorld(t, answers(usage(10, 0, 0, 5, 0)), nil)
	twice := `{"model":"gpt-6-luna","model":"gpt-6-astra","reasoning":{"effort":"low","effort":"high"},"stream":true,"store":false,"prompt_cache_key":"<a & b>",` +
		`"client_metadata":{"seed":123456789012345678901234567890,"t":0.10000000000000000001},"input":[{"type":"input_image","image_url":"data:image/png;base64,AAAA"}]}`
	if resp, _ := w.do(http.MethodPost, responsesPath, []byte(twice), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("a key sent twice: %s", resp.Status)
	}
	got := string(w.host.Asked()[0].Body)
	want := `{"client_metadata":{"seed":123456789012345678901234567890,"t":0.10000000000000000001},"input":[{"image_url":"data:image/png;base64,AAAA","type":"input_image"}],` +
		`"model":"gpt-6-astra","prompt_cache_key":"<a & b>","reasoning":{"effort":"high"},"store":false,"stream":true}`
	if got != want {
		t.Errorf("the body upstream is\n%s\nwant\n%s", got, want)
	}

	// A request held in its body's read while another ends the run makes no
	// call upstream once its body comes.
	racing := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(http.StatusUnauthorized)
		io.WriteString(rw, `{"error":{"type":"invalid_request_error","code":"invalid_api_key"}}`)
	}, nil)
	body := modelBody(nil)
	pr, pw := io.Pipe()
	raced := make(chan int, 1)
	go func() {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://"+Host+responsesPath, pr)
		resp, err := racing.client().Do(req)
		if err != nil {
			raced <- 0
			return
		}
		resp.Body.Close()
		raced <- resp.StatusCode
	}()
	pw.Write(body[:10])
	if !eventually(func() bool { return len(racing.p.bodies) == 1 }) {
		t.Fatal("the request's body read did not begin")
	}
	racing.do(http.MethodGet, modelsPath, nil, nil)
	pw.Write(body[10:])
	pw.Close()
	if got := <-raced; got != http.StatusBadRequest || len(racing.host.Asked()) != 1 || racing.p.End().Kind != KindKeyRefused {
		t.Errorf("a body read across an end: %d, upstream %d, end %+v", got, len(racing.host.Asked()), racing.p.End())
	}

	// One body is read and checked at a time (Proxy.bodies): a request that
	// comes while another's body is read makes no call upstream until that
	// read is over. The clock's read at a request's start says it has come.
	var arrived atomic.Int32
	one := newWorld(t, answers(usage(10, 0, 0, 5, 0)), func(s *Setup) {
		s.Now = func() time.Time {
			arrived.Add(1)
			return testNow
		}
	})
	arrived.Store(0)
	statuses := make(chan int, 2)
	send := func(body io.Reader) {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://"+Host+responsesPath, body)
		resp, err := one.client().Do(req)
		if err != nil {
			statuses <- 0
			return
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		statuses <- resp.StatusCode
	}
	slow, slowIn := io.Pipe()
	go send(slow)
	slowIn.Write(body[:10])
	if !eventually(func() bool { return len(one.p.bodies) == 1 }) {
		t.Fatal("the first body's read did not begin")
	}
	go send(bytes.NewReader(body))
	if !eventually(func() bool { return arrived.Load() == 2 }) {
		t.Fatal("the second request did not reach the broker")
	}
	time.Sleep(200 * time.Millisecond)
	if len(one.host.Asked()) != 0 {
		t.Errorf("a request went upstream while another's body was read: upstream %d", len(one.host.Asked()))
	}
	slowIn.Write(body[10:])
	slowIn.Close()
	if a, b := <-statuses, <-statuses; a != http.StatusOK || b != http.StatusOK || len(one.host.Asked()) != 2 {
		t.Errorf("two requests, one body at a time: %d and %d, upstream %d", a, b, len(one.host.Asked()))
	}

	// The marker: held until it comes; refused past the wait, and at once
	// for a link.
	held := newWorld(t, answers(usage(10, 0, 0, 5, 0)), func(s *Setup) { os.Remove(s.Marker) })
	var wg sync.WaitGroup
	var status int
	wg.Add(1)
	go func() {
		defer wg.Done()
		resp, _ := held.ask(nil)
		status = resp.StatusCode
	}()
	time.Sleep(300 * time.Millisecond)
	if len(held.host.Asked()) != 0 {
		t.Error("a model request went upstream before the marker")
	}
	if err := os.WriteFile(held.s.Marker, []byte("session\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if status != http.StatusOK || len(held.host.Asked()) != 1 {
		t.Errorf("a request held until the marker: %d, upstream %d", status, len(held.host.Asked()))
	}
	late := newWorld(t, answers(""), func(s *Setup) {
		os.Remove(s.Marker)
		s.MarkerWait = 200 * time.Millisecond
	})
	if resp, raw := late.ask(nil); resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "no session-start marker came within 200ms") || len(late.host.Asked()) != 0 || late.p.End().Kind != KindMarker {
		t.Errorf("no marker in time: %s %q, end %+v", resp.Status, raw, late.p.End())
	}
	link := newWorld(t, answers(""), func(s *Setup) {
		os.Remove(s.Marker)
		other := filepath.Join(s.RunDir, "elsewhere")
		os.WriteFile(other, []byte("session\n"), 0o600)
		if err := os.Symlink(other, s.Marker); err != nil {
			t.Fatal(err)
		}
	})
	begun := time.Now()
	if resp, _ := link.ask(nil); resp.StatusCode != http.StatusBadRequest || time.Since(begun) > 2*time.Second || len(link.host.Asked()) != 0 || link.p.End().Kind != KindMarker {
		t.Errorf("a marker that is a link: %s after %s, end %+v", resp.Status, time.Since(begun), link.p.End())
	}
}

// The walk of input holds a few words a level whatever its keys' length, and
// puts a path in words only for a value it refuses, cut short: a body under
// 64 MiB nested 9,000 deep with 4 KiB keys (each level 4,101 bytes of its
// text, under Go's decoding limit of 10,000 levels) is walked within a bound,
// and a remote image at the bottom of one is refused, named by its path's
// ends.
func TestTheInputWalkHoldsABoundPerLevel(t *testing.T) {
	const perLevel = 512
	w := newWorld(t, answers(usage(10, 0, 0, 5, 0)), nil)
	long := strings.Repeat("k", 4<<10)
	// nested is input holding one message, whose content holds an object
	// depth levels deep by key, bottom at its end.
	nested := func(depth int, key string, bottom map[string]any) []any {
		v := bottom
		for range depth {
			v = map[string]any{key: v}
		}
		return []any{map[string]any{"type": "message", "role": "user", "content": []any{v}}}
	}
	text := map[string]any{"type": "input_text", "text": "look"}
	image := map[string]any{"type": "input_image", "image_url": "https://example.com/a.png"}
	// walked is what the walk of input allocated, in bytes, and its answer.
	walked := func(input any) (uint64, string) {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		why := w.p.remote(input)
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc, why
	}

	// A few hundred levels first, so that a walk that holds a path per level
	// fails here, in some hundred megabytes, rather than 9,000 deep.
	for _, key := range []string{"k", long} {
		if n, why := walked(nested(256, key, text)); why != "" || n > 256*perLevel {
			t.Fatalf("256 levels of %d-byte keys: %d bytes allocated, %q", len(key), n, why)
		}
	}
	// Through the broker: the refusal names the path's ends, each key cut.
	if resp, raw := w.ask(func(b map[string]any) { b["input"] = nested(64, long, image) }); resp.StatusCode != http.StatusBadRequest ||
		len(raw) > 1<<10 || !strings.Contains(string(raw), "input[0].content[0].(61 more)."+strings.Repeat("k", 64)+"....") {
		t.Errorf("a remote image 64 levels deep: %s %.2000q", resp.Status, raw)
	}
	if n, why := walked(nested(9000, long, text)); why != "" || n > 9000*perLevel {
		t.Errorf("9,000 levels of 4 KiB keys: %d bytes allocated, %q", n, why)
	}
	_, why := walked(nested(9000, long, image))
	if !strings.HasPrefix(why, "input[0].content[0].(8997 more)."+strings.Repeat("k", 64)+"....") ||
		!strings.HasSuffix(why, "....image_url is not a data: URL, and OpenAI fetches nothing for a run") || len(why) > 1<<10 {
		t.Errorf("a remote image 9,000 levels deep: %.2000q", why)
	}
}

// Turns are the model requests OpenAI answered 2xx however their stream ended,
// and the five counts those its last events carried; dollars at the price
// table's rates, the long rates past 272,000 input tokens, or the config's,
// held to rates a price can be; a stream with no usage priced from its body's
// size, an estimate; a model with no price, or a dollar cap that is no number
// above zero, refused at the start; each cap answered 429 usage_limit_reached
// before any call upstream, a request in flight counting toward the turn cap,
// and cut streams alone reaching each; a refused, unreachable, or failed
// request toward neither; an answer whose usage cannot be read ending the run;
// a swap recorded.
func TestTheBrokerCountsAndCapsARun(t *testing.T) {
	short, long := usage(1000, 200, 100, 500, 300), usage(300_000, 100_000, 0, 1000, 0)
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	// Each answer in turn.
	turns := func(answered ...string) http.HandlerFunc {
		var mu sync.Mutex
		n := 0
		return func(rw http.ResponseWriter, r *http.Request) {
			mu.Lock()
			i := min(n, len(answered)-1)
			n++
			mu.Unlock()
			switch answered[i] {
			case "500":
				rw.WriteHeader(http.StatusInternalServerError)
				io.WriteString(rw, `{"error":{"message":"boom","type":"server_error"}}`)
			case "cut":
				io.WriteString(rw, strings.SplitAfter(stream(model, short), "\n\n")[0])
			default:
				io.WriteString(rw, answered[i])
			}
		}
	}

	w := newWorld(t, turns(stream(model, short), stream("gpt-6-luna", long)), nil)
	w.ask(nil)
	w.ask(nil)
	got := w.Totals()
	if got.Turns != 2 || got.Tokens != (Tokens{Input: 301_000, Cached: 100_200, CacheWrite: 100, Output: 1500, Reasoning: 300}) || !near(got.USD, 0.03345+4.275) {
		t.Errorf("two answers, one past 272K input tokens: %+v", got)
	}
	if lines := w.lines(); len(lines) != 2 || lines[0].Swap || !lines[1].Swap || lines[1].Answered != "gpt-6-luna" || !near(lines[1].USD, 4.275) || strings.Join(got.Models, ",") != model+",gpt-6-luna" {
		t.Errorf("the swap: models %v, lines %+v", got.Models, lines)
	}

	// The machine's own price, read from its config, and a price with a rate
	// left out refused there.
	root := t.TempDir()
	paths := config.Paths{Root: root}
	text := "schema_version = 1\n[prices.\"gpt-6-astra\"]\ninput = 1\ncached = 0\ncache_write = 0\noutput = 2\nlong_input = 4\nlong_cached = 0\nlong_cache_write = 0\nlong_output = 8\n"
	os.MkdirAll(paths.ConfigDir(), 0o700)
	os.WriteFile(paths.Config(), []byte(text), 0o600)
	cfg, err := config.Read(paths)
	if err != nil {
		t.Fatal(err)
	}
	priced := newWorld(t, turns(stream(model, short)), func(s *Setup) { s.Prices = cfg.Prices })
	priced.ask(nil)
	if got := priced.Totals().USD; !near(got, (700*1+500*2)/1e6) {
		t.Errorf("the config's price: $%v", got)
	}
	// A price left short, or of a rate no price is, refused at the config's
	// read; a model's ID in capitals taken, a key in them not.
	for _, c := range []struct{ from, to, want string }{
		{"long_output = 8\n", "", `prices."gpt-6-astra" names no long_output`},
		{"input = 1\n", "input = -1\n", `prices."gpt-6-astra": input is -1`},
		{"cached = 0\n", "cached = nan\n", `prices."gpt-6-astra": cached is NaN`},
		{"output = 2\n", "output = inf\n", `prices."gpt-6-astra": output is +Inf`},
		{`"gpt-6-astra"`, `"--bad"`, `"--bad" is not a model alias or ID`},
		{"cache_write = 0\n", "Cache_Write = 0\n", "written with a capital letter"},
		{`"gpt-6-astra"`, `"GPT-6-Astra"`, ""},
	} {
		os.WriteFile(paths.Config(), []byte(strings.Replace(text, c.from, c.to, 1)), 0o600)
		if _, err := config.Read(paths); c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("a price with %q for %q: %v", c.to, c.from, err)
		}
	}
	s := w.s
	s.Model, s.RunDir = "gpt-7-nova", t.TempDir()
	if _, err := Start(t.Context(), s); err == nil || !strings.Contains(err.Error(), `[prices."gpt-7-nova"]`) {
		t.Errorf("a model with no price: %v", err)
	}
	for _, budget := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		s := w.s
		s.MaxBudgetUSD, s.RunDir = budget, t.TempDir()
		if _, err := Start(t.Context(), s); err == nil || !strings.Contains(err.Error(), "the dollar cap a finite number") {
			t.Errorf("a dollar cap of %v: %v", budget, err)
		}
	}

	// Each cap, reached by completed answers or by cut streams alone, which
	// count as turns and are priced from their body's size.
	for _, c := range []struct {
		name   string
		answer http.HandlerFunc
		edit   func(*Setup)
		kind   string
	}{
		{"the turn cap", turns(stream(model, short)), func(s *Setup) { s.MaxTurns = 1 }, KindTurnCap},
		{"the dollar cap", turns(stream(model, short)), func(s *Setup) { s.MaxBudgetUSD = 0.01 }, KindDollarCap},
		{"the turn cap by cut streams", turns("cut"), func(s *Setup) { s.MaxTurns = 2 }, KindTurnCap},
		{"the dollar cap by cut streams", turns("cut"), func(s *Setup) { s.MaxBudgetUSD = 0.0005 }, KindDollarCap},
	} {
		w := newWorld(t, c.answer, c.edit)
		asked := 1
		if c.kind == KindTurnCap {
			asked = w.s.MaxTurns
		}
		for range asked {
			w.ask(nil)
		}
		resp, raw := w.ask(nil)
		e := errorOf(t, raw)
		if resp.StatusCode != http.StatusTooManyRequests || e["type"] != KindUsageLimit || len(e) != 2 || resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-Codex-Plan-Type") != "" {
			t.Errorf("%s: %s %v %v", c.name, resp.Status, e, resp.Header)
		}
		if len(w.host.Asked()) != asked || w.p.End() == nil || w.p.End().Kind != c.kind {
			t.Errorf("%s: upstream asked %d, end %+v", c.name, len(w.host.Asked()), w.p.End())
		}
	}

	// A request going counts toward the turn cap. The upstream holds the
	// first alone, so that a second let through fails here rather than waits.
	release := make(chan struct{})
	var arrived atomic.Int32
	going := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		if arrived.Add(1) == 1 {
			<-release
		}
		io.WriteString(rw, stream(model, short))
	}, func(s *Setup) { s.MaxTurns = 1 })
	done := make(chan int)
	go func() {
		resp, _ := going.ask(nil)
		done <- resp.StatusCode
	}()
	for deadline := time.Now().Add(5 * time.Second); len(going.host.Asked()) == 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if resp, _ := going.ask(nil); resp.StatusCode != http.StatusTooManyRequests || len(going.host.Asked()) != 1 {
		t.Errorf("a request beside one in flight at the cap: %s", resp.Status)
	}
	close(release)
	if status := <-done; status != http.StatusOK || going.Totals().Turns != 1 {
		t.Errorf("the request in flight: %d, turns %d", status, going.Totals().Turns)
	}

	// A failed answer counts toward neither cap; a stream cut upstream with no
	// usage is a turn priced from its body's size, an estimate, and one ended
	// by response.incomplete is priced from the usage it carries. The third
	// request is the second turn the cap allows.
	incomplete := strings.ReplaceAll(stream(model, short), "response.completed", "response.incomplete")
	mixed := newWorld(t, turns("500", "cut", incomplete), func(s *Setup) { s.MaxTurns = 2 })
	var statuses []int
	for range 3 {
		resp, _ := mixed.ask(nil)
		statuses = append(statuses, resp.StatusCode)
	}
	estimate := float64((len(modelBody(nil))+3)/4) * 10 / 1e6
	got = mixed.Totals()
	if got.Turns != 2 || got.Failures["server_error"] != 1 || got.Failures[KindCutShort] != 2 || statuses[2] != http.StatusOK || mixed.p.End() != nil ||
		!near(got.Estimated, estimate) || !near(got.USD, estimate+0.03345) || got.Tokens.Input != 1000 {
		t.Errorf("a failed, a cut, and an incomplete answer: %v, %+v, end %+v", statuses, got, mixed.p.End())
	}
	if lines := mixed.lines(); len(lines) != 3 || lines[0].Estimate || !lines[1].Estimate || lines[1].Tokens != nil || lines[2].Estimate || lines[2].Tokens == nil {
		t.Errorf("the estimate's lines: %+v", lines)
	}

	// Codex closing an answer after its first event: the close alone, before
	// any stop, cancels the upstream request and settles it, a turn, its
	// dollars the estimate.
	cancelled := make(chan struct{})
	closing := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		io.WriteString(rw, "event: response.created\ndata: {\"type\":\"response.created\"}\n\n")
		rw.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(cancelled)
		case <-time.After(10 * time.Second):
		}
	}, nil)
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://"+Host+responsesPath, bytes.NewReader(modelBody(nil)))
	resp, err := closing.client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bufio.NewReader(resp.Body).ReadString('\n')
	resp.Body.Close()
	select {
	case <-cancelled:
	case <-time.After(10 * time.Second):
		t.Error("Codex's close did not cancel the upstream request")
	}
	if !eventually(func() bool { return closing.Totals().Refusals[KindCancelled] == 1 }) || closing.Totals().Turns != 1 {
		t.Errorf("Codex's close did not settle the request before the stop: %+v", closing.Totals())
	}
	if lines := closing.lines(); len(lines) != 1 || lines[0].Kind != KindCancelled || !lines[0].Estimate || !near(lines[0].USD, estimate) || closing.Totals().Turns != 1 {
		t.Errorf("an answer Codex closed: %+v, %+v", lines, closing.Totals())
	}

	refused := newWorld(t, turns(stream(model, short)), nil)
	refused.ask(func(b map[string]any) { b["model"] = "gpt-6-luna" })
	if got := refused.Totals(); got.Turns != 0 || got.USD != 0 || got.Refusals[KindBody] != 1 {
		t.Errorf("a refused request: %+v", got)
	}
	unreachable := newWorld(t, answers(""), func(s *Setup) {
		s.upstream = &upstream{base: s.upstream.base, roots: s.upstream.roots, dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("no route to OpenAI")
		}}
	})
	// OpenAI not reached is a failure upstream (TestOpenAINotReachedGoesAgain).
	if resp, _ := unreachable.ask(nil); resp.StatusCode != http.StatusBadGateway || unreachable.p.End() != nil || unreachable.Totals().Turns != 0 || unreachable.Totals().Failures[KindUnreachable] != 1 || len(unreachable.Totals().Refusals) != 0 {
		t.Errorf("OpenAI unreachable: %s, %+v, end %+v", resp.Status, unreachable.Totals(), unreachable.p.End())
	}

	unpriced := newWorld(t, turns(stream(model, "")), nil)
	if resp, _ := unpriced.ask(nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("an answer with no usage: %s", resp.Status)
	}
	if got := unpriced.Totals(); got.Turns != 1 || got.USD != 0 || unpriced.p.End() == nil || unpriced.p.End().Kind != KindUnpriced {
		t.Errorf("an answer whose usage cannot be read: %+v, end %+v", got, unpriced.p.End())
	}
	// A failed answer's usage that cannot be read ends the run as well.
	failed := strings.ReplaceAll(stream(model, `{"input_tokens":"many"}`), "response.completed", "response.failed")
	unpricedToo := newWorld(t, turns(failed), nil)
	unpricedToo.ask(nil)
	if got := unpricedToo.Totals(); got.Turns != 1 || got.USD != 0 || unpricedToo.p.End() == nil || unpricedToo.p.End().Kind != KindUnpriced {
		t.Errorf("a failed answer whose usage cannot be read: %+v, end %+v", got, unpricedToo.p.End())
	}
	var bad bytes.Buffer
	json.Compact(&bad, []byte(usage(-1, 0, 0, 5, 0)))
	if tokensOf(bad.Bytes()) != nil || tokensOf([]byte(`{"output_tokens":5}`)) != nil {
		t.Error("a negative or missing count is read as usage")
	}
}

// A run on gpt-6.3-astra, with no price in the machine's config, is priced
// from saasy's table from 2026-12-11 on: an answer at the short rates, input
// 8, cached 0.40, cache write 10, and output 40 dollars a million tokens, and
// one past 272,000 input tokens at the long rates, 16, 0.80, 20, and 60. A
// run started the day before has no price, and is refused.
func TestARunOnGPT63AstraIsPricedFromSaasysTable(t *testing.T) {
	const astra = "gpt-6.3-astra"
	day := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	usages := []string{usage(1000, 200, 100, 500, 300), usage(300_000, 100_000, 50_000, 1000, 0)}
	var mu sync.Mutex
	n := 0
	w := newWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		u := usages[min(n, len(usages)-1)]
		n++
		mu.Unlock()
		io.WriteString(rw, stream(astra, u))
	}, func(s *Setup) { s.Model, s.Now = astra, func() time.Time { return day } })
	if w.s.Prices != nil {
		t.Fatalf("the machine's config prices the run: %v", w.s.Prices)
	}
	// The run's CA is made by its own clock, so Codex trusts it by that day.
	conf := w.tlsConf()
	conf.Time = w.s.Now
	client := &http.Client{Transport: &http.Transport{
		DialTLSContext:     func(context.Context, string, string) (net.Conn, error) { return w.tunnel(conf) },
		TLSNextProto:       map[string]func(string, *tls.Conn) http.RoundTripper{},
		DisableCompression: true,
	}}
	for range usages {
		body := modelBody(func(b map[string]any) { b["model"] = astra })
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://"+Host+responsesPath, bytes.NewReader(body))
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("a model request of %s: %s", astra, resp.Status)
		}
	}
	short := (700*8 + 200*0.40 + 100*10 + 500*40) / 1e6
	long := (150_000*16 + 100_000*0.80 + 50_000*20 + 1000*60) / 1e6
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	if got := w.Totals(); got.Turns != 2 || !near(got.USD, short+long) || got.Estimated != 0 {
		t.Errorf("the run's totals: %+v; want $%v", got, short+long)
	}
	if lines := w.lines(); len(lines) != 2 || lines[0].Swap || lines[1].Swap || !near(lines[0].USD, short) || !near(lines[1].USD, long) {
		t.Errorf("each answer's dollars: %+v; want $%v at the short rates and $%v at the long", lines, short, long)
	}

	s := w.s
	s.RunDir, s.Now = t.TempDir(), func() time.Time { return time.Date(2026, 12, 10, 23, 59, 59, 0, time.UTC) }
	if _, err := Start(t.Context(), s); err == nil || !strings.Contains(err.Error(), `[prices."gpt-6.3-astra"]`) {
		t.Errorf("a run of %s the day before its price: %v", astra, err)
	}
}

// Totals is the proxy's, for the tests above.
func (w *world) Totals() Totals { return w.p.Totals() }
