package claudecode

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/runner"
)

// The stream's terminal reason, the status of the request that ended the
// session, the error on the last assistant line, the count of the CLI's
// retries, and the last usage window are read from the stream and carried by
// the result.
//
// testdata/stream-usage.jsonl follows the shape of a stream Claude Code
// 2.1.292 writes, with made-up values and its text cut: a result that
// completed with no error status, and usage lines of the seven-day overage
// window at 0.6 and then 0.7, resetting at 1700100000, with the five-hour
// window under unifiedWindows resetting at 1700000000.
//
// testdata/stream-usage-second-shape.jsonl follows the usage line's second
// shape on the same CLI, with made-up values: the five-hour window named, no
// utilization at the top level, the overage fields, and the window's own
// numbers under unifiedWindows, five_hour at 0.1 resetting at 1700000000 and
// seven_day at 0.5 resetting at 1700100000.
func TestTheStreamsVendorFieldsAreRead(t *testing.T) {
	spec := runner.RunSpec{RunID: testRun, Model: "opus"}
	read := func(t *testing.T, stream string) runner.RunResult {
		t.Helper()
		p, err := parseStream(strings.NewReader(stream), testRun)
		if err != nil {
			t.Fatal(err)
		}
		var res runner.RunResult
		p.fill(&res, spec)
		return res
	}

	t.Run("a session that completed, as seen", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join("testdata", "stream-usage.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		res := read(t, string(raw))
		if res.Outcome != "success" || res.Failed || res.TerminalReason != "completed" || res.APIErrorStatus != 0 || res.APIError != "" || res.APIRetries != 0 {
			t.Errorf("result = %+v", res)
		}
		if w := named(res.UsageAfter); w == nil || *w != (runner.RateLimit{Status: "allowed", Type: "seven_day_overage_included", Utilization: 0.7, ResetsAt: 1700100000}) {
			t.Errorf("the usage window = %+v, want the last line's", w)
		}
	})

	// The second shape: the named window's numbers are its own, under
	// unifiedWindows, where the top level has none.
	t.Run("the usage line's second shape, as seen", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join("testdata", "stream-usage-second-shape.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		res := read(t, string(raw))
		if res.Outcome != "success" || res.Failed || res.TerminalReason != "completed" {
			t.Errorf("result = %+v", res)
		}
		if w := named(res.UsageAfter); w == nil || *w != (runner.RateLimit{Status: "allowed", Type: "five_hour", Utilization: 0.1, ResetsAt: 1700000000}) {
			t.Errorf("the usage window = %+v, want the five-hour window's own numbers", w)
		}
	})

	// The shape the vendor documents for a session it did not answer: the
	// CLI's retries, its own message in place of the model's naming the error,
	// a rejected window, and a result of subtype success marked is_error.
	t.Run("a session the vendor did not answer, as documented", func(t *testing.T) {
		retry := `{"type":"system","subtype":"api_retry","attempt":%d,"max_retries":10,"retry_delay_ms":500,"error_status":529,"error":"overloaded","session_id":"` + testRun + `"}` + "\n"
		stream := initLine("Bash") +
			strings.Replace(retry, "%d", "1", 1) + strings.Replace(retry, "%d", "2", 1) +
			// Another session's retry is not this session's.
			strings.Replace(strings.Replace(retry, "%d", "1", 1), testRun, "11111111-1111-4111-8111-111111111111", 1) +
			`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"five_hour","utilization":1,"resetsAt":1791700000},"session_id":"` + testRun + `"}` + "\n" +
			`{"type":"assistant","session_id":"` + testRun + `","error":"overloaded","is_api_error_message":true,"message":{"model":"<synthetic>","content":[{"type":"text","text":"API Error: 529"}]}}` + "\n" +
			resultLine(`"subtype":"success","is_error":true,"num_turns":1,"terminal_reason":"api_error","api_error_status":529,"result":"API Error: 529"`)
		res := read(t, stream)
		if !res.Failed || res.Outcome != "success" || res.TerminalReason != "api_error" || res.APIErrorStatus != 529 || res.APIError != "overloaded" || res.APIRetries != 2 {
			t.Errorf("result = %+v", res)
		}
		if w := named(res.UsageAfter); w == nil || *w != (runner.RateLimit{Status: "rejected", Type: "five_hour", Utilization: 1, ResetsAt: 1791700000}) {
			t.Errorf("the usage window = %+v", w)
		}
	})

	t.Run("a session with no result keeps what came before", func(t *testing.T) {
		stream := initLine("Bash") +
			`{"type":"system","subtype":"api_retry","attempt":1,"error_status":null,"error":"server_error","session_id":"` + testRun + `"}` + "\n" +
			`{"type":"assistant","session_id":"` + testRun + `","error":"server_error","message":{}}` + "\n"
		res := read(t, stream)
		if !res.Failed || res.Outcome != "" || res.TerminalReason != "" || res.APIError != "server_error" || res.APIRetries != 1 || res.UsageAfter != nil {
			t.Errorf("result = %+v", res)
		}
	})

	// The last assistant line decides: an answer after a failed request
	// leaves no error. A field of a type the vendor did not document is
	// none, and the line that holds it is still read.
	t.Run("odd values are none, and their lines are read", func(t *testing.T) {
		stream := initLine("Bash") +
			`{"type":"assistant","session_id":"` + testRun + `","error":"rate_limit","message":{}}` + "\n" +
			`{"type":"assistant","session_id":"` + testRun + `","message":{"content":[{"type":"text","text":"done"}]}}` + "\n" +
			resultLine(`"subtype":"success","is_error":false,"num_turns":3,"terminal_reason":{"why":"x"},"api_error_status":"529"`)
		res := read(t, stream)
		if res.Outcome != "success" || res.Turns != 3 || res.TerminalReason != "" || res.APIErrorStatus != 0 || res.APIError != "" {
			t.Errorf("result = %+v", res)
		}
		// A name is kept whole, as the vendor gave it: the run cuts it short
		// once the secrets are out of it.
		name := strings.Repeat("x", 500) + "\x1b[2J"
		long := initLine("Bash") + `{"type":"assistant","session_id":"` + testRun + `","error":"` + strings.Repeat("x", 500) + "\\u001b[2J" + `","message":{}}` + "\n"
		if got := read(t, long).APIError; got != name {
			t.Errorf("an error name is kept whole, got %q", got)
		}
	})

	// A usage line's field of an unexpected type loses that field alone, never
	// the line's status; a number the top level does not hold in a form that
	// reads is the named window's own.
	t.Run("a usage line keeps its status whatever its other fields hold", func(t *testing.T) {
		usage := func(info string) *runner.RateLimit {
			t.Helper()
			return named(read(t, initLine("Bash")+`{"type":"rate_limit_event","rate_limit_info":`+info+`,"session_id":"`+testRun+`"}`+"\n").UsageAfter)
		}
		for _, c := range []struct {
			info string
			want *runner.RateLimit
		}{
			{`{"status":"rejected","rateLimitType":"five_hour","utilization":"most","resetsAt":"soon","unifiedWindows":{"five_hour":{"utilization":0.97,"resetsAt":1791700000}}}`,
				&runner.RateLimit{Status: "rejected", Type: "five_hour", Utilization: 0.97, ResetsAt: 1791700000}},
			{`{"status":"rejected","utilization":"most","resetsAt":-5}`, &runner.RateLimit{Status: "rejected"}},
			{`{"status":"rejected","rateLimitType":5,"utilization":1,"resetsAt":1791700000,"unifiedWindows":"none"}`,
				&runner.RateLimit{Status: "rejected", Utilization: 1, ResetsAt: 1791700000}},
			{`{"status":"rejected","rateLimitType":"five_hour","resetsAt":1791700000,"unifiedWindows":{"five_hour":{"utilization":"full","resetsAt":5}}}`,
				&runner.RateLimit{Status: "rejected", Type: "five_hour", ResetsAt: 1791700000}},
			{`{"status":7,"rateLimitType":"seven_day","utilization":null,"unifiedWindows":{"seven_day":{"utilization":0.5,"resetsAt":1700100000}}}`,
				&runner.RateLimit{Type: "seven_day", Utilization: 0.5, ResetsAt: 1700100000}},
			{`{"status":null,"utilization":"most"}`, nil},
			{`"rejected"`, nil},
		} {
			got := usage(c.info)
			if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
				t.Errorf("%s: read as %+v, want %+v", c.info, got, c.want)
			}
		}
	})
}

// A Claude run's five tokens come from its result's per-model totals, input
// counting the cached and the written as OpenAI's does, and none with no
// result, the assistant messages' output counts being placeholders;
// TestAClaudeRunsTokensAreItsWholeSession holds that the result's own usage
// is not read. Its usage before and after come from its first and last
// rate-limit lines, each window with its length; its dollars are the harness's
// own; and a model that answered other than the exact one asked is a swap. The
// Codex runner's half and the record's are the codex and run packages' tests
// of this name.
func TestBothRunnersWriteTheSharedRow(t *testing.T) {
	read := func(stream string, model string) runner.RunResult {
		t.Helper()
		p, err := parseStream(strings.NewReader(stream), testRun)
		if err != nil {
			t.Fatal(err)
		}
		var res runner.RunResult
		p.fill(&res, runner.RunSpec{RunID: testRun, Model: model})
		return res
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "stream-usage.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	stream := strings.Replace(string(raw), `"modelUsage":{"claude-opus-5-5":{"costUSD":0.2113}}`, `"modelUsage":{"claude-opus-5-5":{"inputTokens":8,"cacheReadInputTokens":1000,"cacheCreationInputTokens":200,"outputTokens":52,"costUSD":0.2113}}`, 1)
	res := read(stream, "claude-opus-5-5")
	if res.Tokens == nil || *res.Tokens != (runner.Tokens{Input: 1208, Cached: 1000, CacheWrites: 200, Output: 52}) || res.CostFrom != runner.CostHarness || res.CostUSD != 0.2113 || res.ModelSubstituted {
		t.Errorf("the tokens and dollars: %+v, %q, %v, swapped %v", res.Tokens, res.CostFrom, res.CostUSD, res.ModelSubstituted)
	}
	before, after := named(res.UsageBefore), named(res.UsageAfter)
	if before == nil || after == nil || before.Utilization != 0.6 || after.Utilization != 0.7 || len(res.UsageAfter.Windows) != 2 ||
		res.UsageAfter.Windows[0] != (runner.UsageWindow{Name: "five_hour", Used: 0.3, Minutes: 300, ResetsAt: 1700000000}) || res.UsageAfter.Windows[1].Minutes != 10080 {
		t.Errorf("the usage before and after: %+v, %+v", res.UsageBefore, res.UsageAfter)
	}
	// No result: no tokens and no cost_from, the messages' output counts being
	// placeholders.
	cut := initLine("Bash")
	for _, line := range []string{`"id":"m1","usage":{"input_tokens":3,"output_tokens":1}`, `"id":"m1","usage":{"input_tokens":3,"output_tokens":40}`, `"id":"m2","usage":{"input_tokens":5,"cache_read_input_tokens":2,"output_tokens":12}`} {
		cut += `{"type":"assistant","session_id":"` + testRun + `","message":{` + line + `}}` + "\n"
	}
	if res := read(cut, "claude-opus-5-5"); res.Tokens != nil || res.CostFrom != "" {
		t.Errorf("a stream cut short: %+v, %q", res.Tokens, res.CostFrom)
	}
	if res := read(stream, "claude-fable-5-1"); !res.ModelSubstituted || res.Model != "claude-opus-5-5" {
		t.Errorf("another model than the one asked: %q, swapped %v", res.Model, res.ModelSubstituted)
	}
}

// totalsLine is a session's result line of subtype, its dollars cost, and
// its per-model totals modelUsage, its main loop's usage smaller than they
// are.
func totalsLine(subtype string, cost float64, modelUsage string) string {
	return fmt.Sprintf(`{"type":"result","subtype":%q,"session_id":%q,"is_error":%v,"num_turns":3,"result":"done","total_cost_usd":%v,"usage":{"input_tokens":2,"cache_read_input_tokens":10,"output_tokens":5},"modelUsage":%s}`+"\n",
		subtype, testRun, subtype != "success", cost, modelUsage)
}

// readResult is the result a stream of the init line and line fills, for a
// run that asked for model.
func readResult(t *testing.T, line, model string) runner.RunResult {
	t.Helper()
	p, err := parseStream(strings.NewReader(initLine("Bash")+line), testRun)
	if err != nil {
		t.Fatal(err)
	}
	var res runner.RunResult
	p.fill(&res, runner.RunSpec{RunID: testRun, Model: model})
	return res
}

// A Claude run's five tokens are its whole session's, its result's per-model
// totals summed over its models, input counting the cached and the written,
// the result's own usage, the main loop's alone, smaller and not read; no
// tokens and no cost_from with no result, nor with a crash's result whose
// counts are all zero; cost_from harness with the CLI's figure.
func TestAClaudeRunsTokensAreItsWholeSession(t *testing.T) {
	two := `{"claude-opus-5-5":{"inputTokens":100,"outputTokens":40,"cacheReadInputTokens":1000,"cacheCreationInputTokens":200,"costUSD":0.5},` +
		`"claude-haiku-4-5-20251001":{"inputTokens":30,"outputTokens":7,"cacheReadInputTokens":0,"cacheCreationInputTokens":3,"costUSD":0.01}}`
	res := readResult(t, totalsLine("success", 0.51, two), "claude-opus-5-5")
	if want := (runner.Tokens{Input: 1333, Cached: 1000, CacheWrites: 203, Output: 47}); res.Tokens == nil || *res.Tokens != want || res.CostFrom != runner.CostHarness || res.CostUSD != 0.51 {
		t.Errorf("two models' totals: %+v, %q, $%v", res.Tokens, res.CostFrom, res.CostUSD)
	}
	if res := readResult(t, "", "claude-opus-5-5"); res.Tokens != nil || res.CostFrom != "" {
		t.Errorf("no result: %+v, %q", res.Tokens, res.CostFrom)
	}
	zero := `{"claude-opus-5-5":{"inputTokens":0,"outputTokens":0,"cacheReadInputTokens":0,"cacheCreationInputTokens":0,"costUSD":0}}`
	if res := readResult(t, totalsLine("error_during_execution", 0, zero), "claude-opus-5-5"); res.Tokens != nil || res.CostFrom != "" {
		t.Errorf("a crash's result whose counts are all zero: %+v, %q", res.Tokens, res.CostFrom)
	}
	if res := readResult(t, totalsLine("success", 0.2113, `{"claude-opus-5-5":{"costUSD":0.2113}}`), "claude-opus-5-5"); res.Tokens != nil || res.CostFrom != runner.CostHarness || res.CostUSD != 0.2113 {
		t.Errorf("the CLI's figure with no counts: %+v, %q", res.Tokens, res.CostFrom)
	}
	// Reasoning is the per-model thinkingTokens, summed over the models, and
	// never added to output, which counts them already; 0 with none (the first
	// row above).
	thinking := `{"claude-opus-5-5":{"inputTokens":100,"outputTokens":40,"thinkingTokens":25,"costUSD":0.5},` +
		`"claude-sonnet-5-5":{"inputTokens":10,"outputTokens":9,"thinkingTokens":4,"costUSD":0.01}}`
	if res := readResult(t, totalsLine("success", 0.51, thinking), "claude-opus-5-5"); res.Tokens == nil || res.Tokens.Reasoning != 29 || res.Tokens.Output != 49 {
		t.Errorf("two models' thinking counts: %+v", res.Tokens)
	}
}

// A Claude run whose per-model totals name another full model beside the one
// it asked for is swapped, its model_ran the session's first; the asked model
// alone, or with a claude-haiku-* helper, is not; a run that asked for a Haiku
// model and was answered by another is.
func TestAClaudeRunAnsweredByAnotherModelIsSwapped(t *testing.T) {
	usage := func(models ...string) string {
		var parts []string
		for _, m := range models {
			parts = append(parts, fmt.Sprintf(`%q:{"inputTokens":1,"outputTokens":1,"costUSD":0.01}`, m))
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	for _, c := range []struct {
		asked   string
		models  []string
		swapped bool
	}{
		{"claude-fable-5-1", []string{"claude-fable-5-1", "claude-opus-4-8"}, true},
		{"claude-fable-5-1", []string{"claude-fable-5-1"}, false},
		{"claude-fable-5-1", []string{"claude-fable-5-1-20261001", "claude-haiku-4-5-20251001"}, false},
		{"claude-haiku-4-5", []string{"claude-haiku-4-5-20251001"}, false},
		{"claude-haiku-4-5", []string{"claude-haiku-4-5-20251001", "claude-sonnet-5-5"}, true},
		{"claude-haiku-4-5", []string{"claude-haiku-5-0"}, true},
	} {
		// The init line names the session's first model, the asked one.
		line := totalsLine("success", 0.02, usage(c.models...))
		p, err := parseStream(strings.NewReader(strings.Replace(initLine("Bash"), `"model":"claude-sonnet-5-5"`, `"model":"`+c.asked+`"`, 1)+line), testRun)
		if err != nil {
			t.Fatal(err)
		}
		var res runner.RunResult
		p.fill(&res, runner.RunSpec{RunID: testRun, Model: c.asked})
		if res.ModelSubstituted != c.swapped || res.Model != c.asked {
			t.Errorf("asked %s, answered by %v: swapped %v, model_ran %q", c.asked, c.models, res.ModelSubstituted, res.Model)
		}
	}
}

// named is a usage as the one window version 1's record kept of it: its
// word, the window it names, and that window's numbers.
func named(u *runner.Usage) *runner.RateLimit {
	if u == nil {
		return nil
	}
	l := &runner.RateLimit{Status: u.Status, Type: u.Window}
	for _, w := range u.Windows {
		if w.Name == u.Window {
			l.Utilization, l.ResetsAt = w.Used, w.ResetsAt
		}
	}
	return l
}
