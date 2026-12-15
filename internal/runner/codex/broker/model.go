package broker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/config"
)

// maxBody is the most of a model request's body the broker reads.
const maxBody = 64 << 20

// longContext is the input past which a request is priced at its model's
// long rates, whole.
const longContext = 272_000

// lastEvents are the events that end an answer, each naming the model that
// answered and counting its tokens where OpenAI counted them: the first is a
// completed answer's.
var lastEvents = []string{"response.completed", "response.incomplete", "response.failed"}

// bodyKeys are the top-level keys of a model request Codex 0.177.4 sends; a
// body with another, one of another case among them, fails.
var bodyKeys = []string{"access_programs", "client_metadata", "include", "input", "model", "parallel_tool_calls", "prompt_cache_key", "reasoning", "store", "stream", "text", "tool_choice", "tools"}

// readKeys are the keys the checks read below the top level, by their exact
// names: in reasoning, in each tool and namespace, and in every object of
// input. A key that is one of them in another case fails the body (twinOf),
// since how OpenAI reads a key's case is not known, and a twin beside a
// checked key would reach it unread.
var readKeys = []string{"effort", "tools", "type"}

// twinOf is the key of readKeys that k is in another case, or "".
func twinOf(k string) string {
	for _, name := range readKeys {
		if k != name && strings.EqualFold(k, name) {
			return name
		}
	}
	return ""
}

// twinWhy is why a key that is name in another case fails the body, at is
// where it is.
func twinWhy(at, name string) string {
	return fmt.Sprintf("%s is %s in another case, and a key the checks read reaches OpenAI only as they read it", at, name)
}

// prices is saasy's price table, per model and dated, in dollars per million
// tokens: each from OpenAI's model page, gpt-6.3-astra's cache write the
// 30-minute one, since a run asks no cache lifetime. The machine's config
// replaces a model's entry whole (Setup.Prices).
var prices = map[string][]dated{
	"gpt-6.3-astra": {{from: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), price: config.Price{
		Input: 8, Cached: 0.40, CacheWrite: 10, Output: 40, LongInput: 16, LongCached: 0.80, LongCacheWrite: 20, LongOutput: 60,
	}}},
	"gpt-6-astra": {{from: time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC), price: config.Price{
		Input: 10, Cached: 1, CacheWrite: 12.5, Output: 50, LongInput: 20, LongCached: 2, LongCacheWrite: 25, LongOutput: 75,
	}}},
}

// dated is a price from its day on.
type dated struct {
	from  time.Time
	price config.Price
}

// priceOf is the model's price: the machine's config's entry, else saasy's
// latest from before now; a model with neither is refused, naming the key
// that gives it one.
func priceOf(model string, own map[string]config.Price, now time.Time) (config.Price, error) {
	if p, ok := own[model]; ok {
		return p, nil
	}
	var found *dated
	for i, d := range prices[model] {
		if !d.from.After(now) && (found == nil || d.from.After(found.from)) {
			found = &prices[model][i]
		}
	}
	if found == nil {
		return config.Price{}, fmt.Errorf("model %s has no price in saasy's table, so the run's dollar cap cannot be held: set its rates under [prices.%q] in this machine's config (%s)", model, model, strings.Join(config.PriceKeys, ", "))
	}
	return found.price, nil
}

// cost is an answer's dollars at the price: input less the cached and the
// cache writes at the input rate, the cached at the cached rate, the cache
// writes at theirs, output at the output rate, reasoning within it, as OpenAI
// bills it; the long rates for the whole request where its input is past
// longContext. That input_tokens counts the cache writes within it is not
// known, and is taken so; a remainder below zero counts as none.
func cost(p config.Price, t Tokens) float64 {
	in, cached, write, out := p.Input, p.Cached, p.CacheWrite, p.Output
	if t.Input > longContext {
		in, cached, write, out = p.LongInput, p.LongCached, p.LongCacheWrite, p.LongOutput
	}
	rest := max(t.Input-t.Cached-t.CacheWrite, 0)
	return (float64(rest)*in + float64(t.Cached)*cached + float64(t.CacheWrite)*write + float64(t.Output)*out) / 1e6
}

// pinned reads a model request's body whole, at most maxBody, and holds it
// to the run (check), one body at a time (Proxy.bodies); a body past the
// bound, that does not parse, or that fails a check is answered 400 and the
// launcher told. It returns the broker's own re-encoding, never the bytes
// received.
func (p *Proxy) pinned(x *exchange) ([]byte, bool) {
	select {
	case p.bodies <- struct{}{}:
		defer func() { <-p.bodies }()
	case <-x.r.Context().Done():
		x.line.Kind = KindCancelled
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(x.r.Body, maxBody+1))
	if err != nil {
		if x.r.Context().Err() != nil {
			x.line.Kind = KindCancelled
			return nil, false
		}
		p.refuse(x, http.StatusBadRequest, KindBody, "the request's body could not be read: "+err.Error(), true)
		return nil, false
	}
	if len(raw) > maxBody {
		p.refuse(x, http.StatusBadRequest, KindBody, "the request's body is past 64 MiB", true)
		return nil, false
	}
	body, why := p.check(x, raw)
	if why != "" {
		p.refuse(x, http.StatusBadRequest, KindBody, why, true)
		return nil, false
	}
	return body, true
}

// check holds a model request's body to the run: one JSON object, its numbers
// kept exact; model the run's; reasoning.effort the run's; streamed, since the
// broker counts an answer by its stream; no service_tier, which the run never
// sets; store false; its top-level keys Codex's own (bodyKeys), and
// reasoning's no key the checks read in another case (twinOf); every tool it
// offers, in tools and in each additional_tools item of input, a client's own
// (clientTools); no item of input a configuration_update, in any case, which
// would set the effort past the top-level one; and nothing in input OpenAI
// would fetch (remote). It returns the object re-encoded, so that a key sent
// twice reaches OpenAI once, as the broker read it. A value of the body's in
// its words is scrubbed before it is cut.
func (p *Proxy) check(x *exchange, raw []byte) ([]byte, string) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var body map[string]any
	if err := dec.Decode(&body); err != nil || body == nil {
		return nil, "the request's body is not a JSON object"
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, "the request's body holds more than one JSON value"
	}
	model, _ := body["model"].(string)
	reasoning, _ := body["reasoning"].(map[string]any)
	effort, named := reasoning["effort"].(string)
	x.line.Model, x.line.Effort = model, effort
	switch _, tier := body["service_tier"]; {
	case model != p.s.Model:
		return nil, fmt.Sprintf("the request asks for model %q, and the run's model is %s", p.said(model, 64), p.s.Model)
	case !named:
		return nil, fmt.Sprintf("the request names no reasoning.effort, and the run's effort is %s", p.s.Effort)
	case effort != p.s.Effort:
		return nil, fmt.Sprintf("the request asks for effort %q, and the run's effort is %s", p.said(effort, 16), p.s.Effort)
	case body["stream"] != true:
		return nil, "the request is not streamed, and the broker counts an answer by its stream"
	case tier:
		return nil, "the request names a service_tier, which the run never sets, so that no request asks for a dearer tier than the price table holds"
	case body["store"] != false:
		return nil, "the request does not set store to false, and a run stores nothing at OpenAI"
	}
	for _, k := range slices.Sorted(maps.Keys(body)) {
		if !slices.Contains(bodyKeys, k) {
			return nil, fmt.Sprintf("the request's body has the key %q, and a model request's keys are only those Codex sends: %s", p.said(k, 64), strings.Join(bodyKeys, ", "))
		}
	}
	for _, k := range slices.Sorted(maps.Keys(reasoning)) {
		if name := twinOf(k); name != "" {
			return nil, twinWhy("reasoning."+p.said(k, 64), name)
		}
	}
	if why := p.clientTools(body["tools"], "tools", false); why != "" {
		return nil, why
	}
	input, _ := body["input"].([]any)
	for i, item := range input {
		it, _ := item.(map[string]any)
		kind, _ := it["type"].(string)
		if strings.EqualFold(kind, "configuration_update") {
			return nil, fmt.Sprintf("input[%d] is a configuration_update, which would set the effort past the run's own; the run's Codex never sends one", i)
		}
		if kind == "additional_tools" {
			if why := p.clientTools(it["tools"], fmt.Sprintf("input[%d].tools", i), false); why != "" {
				return nil, why
			}
		}
	}
	if why := p.remote(body["input"]); why != "" {
		return nil, why
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		return nil, "the request's body could not be written again: " + err.Error()
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), ""
}

// clientTools says why a list of tools offers one OpenAI would run, or "":
// each is a function, a custom tool, or a namespace whose own tools are only
// those two (Codex has no local_shell), and none has a key the checks read in
// another case (twinOf); a tool's parameters are not read. No list is none.
func (p *Proxy) clientTools(v any, where string, inNamespace bool) string {
	if v == nil {
		return ""
	}
	list, ok := v.([]any)
	if !ok {
		return where + " is not a list"
	}
	for i, t := range list {
		tool, _ := t.(map[string]any)
		kind, _ := tool["type"].(string)
		at := fmt.Sprintf("%s[%d]", where, i)
		for _, k := range slices.Sorted(maps.Keys(tool)) {
			if name := twinOf(k); name != "" {
				return twinWhy(at+"."+p.said(k, 64), name)
			}
		}
		switch {
		case kind == "function" || kind == "custom":
		case kind == "namespace" && !inNamespace:
			if why := p.clientTools(tool["tools"], at+".tools", true); why != "" {
				return why
			}
		case kind == "":
			return at + " names no type, and a run's tool is a function, a custom tool, or a namespace of those"
		default:
			return fmt.Sprintf("%s is a %q tool, and a run's tool is a function, a custom tool, or a namespace of those, never one OpenAI runs", at, p.said(kind, 32))
		}
	}
	return ""
}

// remote says why a body's input asks OpenAI to fetch something for the
// session, or has a key the checks read in another case, or "": at any depth,
// an object whose image_url is not a data: URL, an input_image with no
// image_url, or one that names a file_url, those two keys read in any case; or
// a key of readKeys in another case (twinOf). The tools of an additional_tools
// item of input's own list are not walked: they are definitions, which
// clientTools holds there, and a tool's parameters may name a file_url. One
// nested deeper, which clientTools does not read, is walked as any value.
func (p *Proxy) remote(input any) string {
	w := &walk{p: p, path: []step{{key: "input", index: -1}}}
	return w.value(input)
}

// walk is remote's walk of input, and step one step of its path: a key, the
// body's own string and never a copy, with index -1, or a list's index. So a
// level holds a few words of the path whatever its key's length, and also,
// while an object's keys are walked, the sorted list of them, one string
// header a key; the path is put in words only for a value refused (where).
type walk struct {
	p    *Proxy
	path []step
}

type step struct {
	key   string
	index int
}

// value is why v, at the walk's path, is refused, or "".
func (w *walk) value(v any) string {
	switch v := v.(type) {
	case []any:
		for i, item := range v {
			w.path = append(w.path, step{index: i})
			why := w.value(item)
			w.path = w.path[:len(w.path)-1]
			if why != "" {
				return why
			}
		}
	case map[string]any:
		listed := len(w.path) == 2 && w.path[1].index >= 0
		image := false
		for _, k := range slices.Sorted(maps.Keys(v)) {
			if listed && k == "tools" && v["type"] == "additional_tools" {
				continue
			}
			w.path = append(w.path, step{key: k, index: -1})
			if name := twinOf(k); name != "" {
				return twinWhy(w.where(), name)
			}
			switch {
			case strings.EqualFold(k, "file_url"):
				return w.where() + " names a file_url, and OpenAI fetches nothing for a run"
			case strings.EqualFold(k, "image_url"):
				if u, _ := v[k].(string); !strings.HasPrefix(u, "data:") {
					return w.where() + " is not a data: URL, and OpenAI fetches nothing for a run"
				}
				image = true
			}
			why := w.value(v[k])
			w.path = w.path[:len(w.path)-1]
			if why != "" {
				return why
			}
		}
		if v["type"] == "input_image" && !image {
			return w.where() + " is an input_image with no image_url, and a run's image comes only as a data: URL"
		}
	}
	return ""
}

// whereSteps is the most of a refused value's path its words name, half
// from each end.
const whereSteps = 8

// where is the walk's path in words: each key scrubbed and cut to 64 bytes
// (said), and of a path past whereSteps steps its first and last few alone,
// the number left out between them said.
func (w *walk) where() string {
	var b strings.Builder
	put := func(s step) {
		switch {
		case s.index >= 0:
			fmt.Fprintf(&b, "[%d]", s.index)
		case b.Len() > 0:
			b.WriteString("." + w.p.said(s.key, 64))
		default:
			b.WriteString(w.p.said(s.key, 64))
		}
	}
	if len(w.path) <= whereSteps {
		for _, s := range w.path {
			put(s)
		}
		return b.String()
	}
	for _, s := range w.path[:whereSteps/2] {
		put(s)
	}
	fmt.Fprintf(&b, ".(%d more)", len(w.path)-whereSteps)
	for _, s := range w.path[len(w.path)-whereSteps/2:] {
		put(s)
	}
	return b.String()
}

// answer is what a model request's 2xx answer said of itself by its last
// events (lastEvents): the last one's name and the model named, whether it
// completed, the counts of the last that carried a usage, and whether the
// last that named one named a usage that cannot be read, or completed with
// none, which no answer can be priced from.
type answer struct {
	last, model           string
	completed, unreadable bool
	tokens                *Tokens
}

// events reads an answer's server-sent events as they pass, for its last
// events and an error event: each such event's data is held whole until its
// blank line, however long, since the completed one carries the whole
// response; an event named otherwise has its data not held. raw is the
// event going as it came, which is passed on once its blank line comes
// (feed); limit is the plan's limit, once an event said it.
type events struct {
	line  []byte
	raw   []byte
	name  string
	data  []byte
	limit *limitSeen
	answer
}

// limitSeen is an event of the plan's limit: its name, and OpenAI's message.
type limitSeen struct{ event, message string }

// errorEvent is the stream's error event, which the plan's limit may come as.
const errorEvent = "error"

// feed takes the next bytes of the stream and returns those to pass on: each
// event whole once its blank line has come, but for an event of the plan's
// limit and every one after it, which are held back.
func (e *events) feed(b []byte) []byte {
	var out []byte
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			e.line, e.raw = append(e.line, b...), append(e.raw, b...)
			return out
		}
		e.line, e.raw = append(e.line, b[:i]...), append(e.raw, b[:i+1]...)
		line := bytes.TrimSuffix(e.line, []byte("\r"))
		e.take(line)
		if len(line) == 0 {
			if e.limit == nil {
				out = append(out, e.raw...)
			}
			e.raw = e.raw[:0]
		}
		e.line, b = e.line[:0], b[i+1:]
	}
	return out
}

// end is what is left at the stream's end, an event whose blank line never
// came, passed on as it came and never read, as a client drops it; nothing
// once the plan's limit was held back.
func (e *events) end() []byte {
	if e.limit != nil {
		return nil
	}
	return e.raw
}

// take is one line of the stream.
func (e *events) take(line []byte) {
	field, value, _ := bytes.Cut(line, []byte(":"))
	value = bytes.TrimPrefix(value, []byte(" "))
	switch {
	case len(line) == 0:
		e.dispatch()
	case string(field) == "event":
		e.name = string(value)
	case string(field) == "data" && (e.name == "" || e.name == errorEvent || slices.Contains(lastEvents, e.name)):
		if len(e.data) > 0 {
			e.data = append(e.data, '\n')
		}
		e.data = append(e.data, value...)
	}
}

// dispatch ends an event, and reads it where it is one of the last events or
// an error event, by its name or its data's type: a usage it carries is the
// answer's from then on, and one it names that cannot be read leaves the
// answer unpriced; a response.failed whose error, or an error event whose own
// code or its error's, is PlanLimitCode is the plan's limit.
func (e *events) dispatch() {
	name, data := e.name, e.data
	e.name, e.data = "", nil
	if len(data) == 0 {
		return
	}
	type fault struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	var ev struct {
		Type     string `json:"type"`
		Response struct {
			Model string          `json:"model"`
			Usage json.RawMessage `json:"usage"`
			Error fault           `json:"error"`
		} `json:"response"`
		fault
		Error fault `json:"error"`
	}
	err := json.Unmarshal(data, &ev)
	if name == "" {
		name = ev.Type
	}
	for _, f := range []fault{ev.Response.Error, ev.fault, ev.Error} {
		if f.Code == PlanLimitCode && e.limit == nil && (name == errorEvent || name == "response.failed") {
			e.limit = &limitSeen{event: name, message: f.Message}
		}
	}
	if !slices.Contains(lastEvents, name) {
		return
	}
	e.last, e.completed = name, name == lastEvents[0]
	if ev.Response.Model != "" {
		e.model = ev.Response.Model
	}
	none := len(ev.Response.Usage) == 0 || string(ev.Response.Usage) == "null"
	switch t := tokensOf(ev.Response.Usage); {
	case err == nil && none && !e.completed:
	case err == nil && t != nil:
		e.tokens, e.unreadable = t, false
	default:
		e.unreadable = true
	}
}

// tokensOf reads response.usage's five counts, nil where input_tokens or
// output_tokens is missing, or any count is below zero.
func tokensOf(raw json.RawMessage) *Tokens {
	var u struct {
		Input   *int64 `json:"input_tokens"`
		Output  *int64 `json:"output_tokens"`
		InputOf struct {
			Cached     int64 `json:"cached_tokens"`
			CacheWrite int64 `json:"cache_write_tokens"`
		} `json:"input_tokens_details"`
		OutputOf struct {
			Reasoning int64 `json:"reasoning_tokens"`
		} `json:"output_tokens_details"`
	}
	if json.Unmarshal(raw, &u) != nil || u.Input == nil || u.Output == nil {
		return nil
	}
	t := Tokens{Input: *u.Input, Cached: u.InputOf.Cached, CacheWrite: u.InputOf.CacheWrite, Output: *u.Output, Reasoning: u.OutputOf.Reasoning}
	if slices.ContainsFunc([]int64{t.Input, t.Cached, t.CacheWrite, t.Output, t.Reasoning}, func(n int64) bool { return n < 0 }) {
		return nil
	}
	return &t
}
