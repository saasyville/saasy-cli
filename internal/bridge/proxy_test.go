package bridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/ticket"
)

// client is a fake MCP client: it writes JSON-RPC lines to the proxy and
// reads the replies.
type client struct {
	t     *testing.T
	in    io.WriteCloser
	out   *bufio.Reader
	next  int
	trace bytes.Buffer
}

func startProxy(t *testing.T, p *Proxy) *client {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		_ = p.Serve(context.Background(), inR, outW)
		outW.Close()
	}()
	t.Cleanup(func() { inW.Close() })
	return &client{t: t, in: inW, out: bufio.NewReaderSize(outR, maxLine)}
}

// call sends a request and returns its reply.
func (c *client) call(method string, params string) map[string]any {
	c.t.Helper()
	c.next++
	line := `{"jsonrpc":"2.0","id":` + itoa(c.next) + `,"method":"` + method + `"`
	if params != "" {
		line += `,"params":` + params
	}
	c.send(line + "}")
	raw, err := c.out.ReadBytes('\n')
	if err != nil {
		c.t.Fatalf("no reply to %s: %v\n%s", method, err, c.trace.String())
	}
	var reply map[string]any
	if err := json.Unmarshal(raw, &reply); err != nil {
		c.t.Fatalf("reply to %s is not JSON: %v: %s", method, err, raw)
	}
	if id, _ := reply["id"].(float64); int(id) != c.next {
		c.t.Fatalf("reply to %s carries id %v, want %d: %s", method, reply["id"], c.next, raw)
	}
	if reply["jsonrpc"] != "2.0" {
		c.t.Errorf("reply without jsonrpc 2.0: %s", raw)
	}
	return reply
}

func (c *client) send(line string) {
	c.trace.WriteString("> " + line + "\n")
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		c.t.Fatal(err)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func resultOf(t *testing.T, reply map[string]any) map[string]any {
	t.Helper()
	res, ok := reply["result"].(map[string]any)
	if !ok {
		t.Fatalf("want a result, got %v", reply)
	}
	return res
}

// text is the one text content of a tool result, and whether it is an error.
func text(t *testing.T, res map[string]any) (string, bool) {
	t.Helper()
	content, _ := res["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("want one content item, got %v", res)
	}
	item := content[0].(map[string]any)
	if item["type"] != "text" {
		t.Fatalf("want text content, got %v", item)
	}
	isErr, _ := res["isError"].(bool)
	return item["text"].(string), isErr
}

// The proxy's MCP surface with a fake client: initialize, tools/list with the
// fixed table, tools/call round trip, and a timeout when no answer comes.
func TestProxySpeaksMCPAndForwardsCalls(t *testing.T) {
	folders, err := Prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &Proxy{Folders: folders, Token: testToken, Timeout: 2 * time.Second}
	c := startProxy(t, p)

	init := resultOf(t, c.call("initialize", `{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"claude-code","version":"2.1.287"}}`))
	if init["protocolVersion"] != "2025-11-25" {
		t.Errorf("the client's revision is answered with, got %v", init["protocolVersion"])
	}
	if caps, _ := init["capabilities"].(map[string]any); caps["tools"] == nil {
		t.Errorf("the proxy offers tools, got %v", init["capabilities"])
	}
	c.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`) // no reply
	if res := resultOf(t, c.call("ping", "")); len(res) != 0 {
		t.Errorf("ping answers with an empty result, got %v", res)
	}

	list := resultOf(t, c.call("tools/list", ""))
	tools, _ := list["tools"].([]any)
	if len(tools) != len(Tools) {
		t.Fatalf("tools/list lists the fixed table, got %d of %d", len(tools), len(Tools))
	}
	first := tools[0].(map[string]any)
	if first["name"] != ToolTicketGet || first["inputSchema"] == nil || first["description"] == "" {
		t.Errorf("a tool has a name, a description, and an input schema: %v", first)
	}

	// A call goes out as one file and the answer comes back as the result.
	done := make(chan struct{})
	go func() {
		defer close(done)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			entries, _ := os.ReadDir(folders.Calls)
			for _, e := range entries {
				id := idOf(e.Name())
				if id == "" {
					continue
				}
				call, err := readCall(filepath.Join(folders.Calls, e.Name()), id)
				if err != nil {
					t.Errorf("the proxy's call file: %v", err)
					return
				}
				if !call.Verify(testToken) || call.Tool != ToolTicketGet || string(call.Args) != `{"id":"ex-3f9a1c2"}` {
					t.Errorf("the proxy's call: %+v", call)
				}
				_ = folders.WriteAnswer(Answer{ID: id, Result: json.RawMessage(`{"id":"ex-3f9a1c2","title":"t"}`)})
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Error("the proxy wrote no call file")
	}()
	res := resultOf(t, c.call("tools/call", `{"name":"ticket_get","arguments":{"id":"ex-3f9a1c2"}}`))
	<-done
	got, isErr := text(t, res)
	if isErr || !strings.Contains(got, `"title": "t"`) {
		t.Errorf("the answer's result is the tool's text, got %q (error %v)", got, isErr)
	}

	// A refusal from the broker is an error result the model reads.
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			entries, _ := os.ReadDir(folders.Calls)
			for _, e := range entries {
				id := idOf(e.Name())
				if id == "" || fileExists(filepath.Join(folders.Answers, e.Name())) {
					continue
				}
				_ = folders.WriteAnswer(Answer{ID: id, Error: "web's ticket; a Builder may comment on only tickets addressed to it"})
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	got, isErr = text(t, resultOf(t, c.call("tools/call", `{"name":"ticket_comment","arguments":{"id":"sv-1","text":"x"}}`)))
	if !isErr || !strings.Contains(got, "web's ticket") {
		t.Errorf("a refusal is an error result with the broker's words, got %q (error %v)", got, isErr)
	}

	// No broker: the call times out with a message, and the session goes on.
	p.Timeout = 300 * time.Millisecond
	got, isErr = text(t, resultOf(t, c.call("tools/call", `{"name":"ticket_get","arguments":{"id":"x"}}`)))
	if !isErr || !strings.Contains(got, "no answer") {
		t.Errorf("a missing broker is a timeout the model reads, got %q (error %v)", got, isErr)
	}

	// What the proxy does not do.
	if reply := c.call("resources/list", ""); reply["error"] == nil {
		t.Errorf("a method outside tools is an error, got %v", reply)
	}
	if reply := c.call("tools/call", `{"arguments":{}}`); reply["error"] == nil {
		t.Errorf("a call with no tool name is an error, got %v", reply)
	}
	c.send("{not json")
	raw, _ := c.out.ReadBytes('\n')
	if !strings.Contains(string(raw), "-32700") {
		t.Errorf("a line that is not JSON gets a parse error, got %s", raw)
	}
	// A message over the bound is answered with an error and skipped, and the
	// proxy goes on serving.
	c.send(`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"ticket_comment","arguments":{"text":"` + strings.Repeat("b", maxLine) + `"}},"id":99}`)
	raw, _ = c.out.ReadBytes('\n')
	if !strings.Contains(string(raw), "-32600") || !strings.Contains(string(raw), "shorten") || !strings.Contains(string(raw), `"id":99`) {
		t.Errorf("an over-long message gets an error that says to shorten, under the request's id, got %s", clip(string(raw), 200))
	}
	// With the bridge closed by the broker, a call is answered by the proxy at
	// once instead of waiting out the timeout.
	if err := os.WriteFile(filepath.Join(folders.Dir, TrippedFile), []byte(trippedText), 0o600); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	got, isErr = text(t, resultOf(t, c.call("tools/call", `{"name":"ticket_get","arguments":{"id":"x"}}`)))
	if !isErr || !strings.Contains(got, "calls cap has tripped") || time.Since(began) > p.Timeout {
		t.Errorf("a closed bridge answers at once, got %q (error %v) after %s", got, isErr, time.Since(began))
	}
	if err := os.Remove(filepath.Join(folders.Dir, TrippedFile)); err != nil {
		t.Fatal(err)
	}
	if res := resultOf(t, c.call("ping", "")); len(res) != 0 {
		t.Errorf("the proxy serves on after an over-long message, got %v", res)
	}
	// The arguments reach the call file as given; a call too large is refused
	// before it is written.
	got, isErr = text(t, resultOf(t, c.call("tools/call", `{"name":"ticket_comment","arguments":{"id":"x","text":"`+strings.Repeat("a", MaxCall)+`"}}`)))
	if !isErr || !strings.Contains(got, "over the") {
		t.Errorf("an oversized call is refused by the proxy, got %q (error %v)", clip(got, 80), isErr)
	}
	if entries, _ := os.ReadDir(folders.Calls); len(entries) != 3 {
		t.Errorf("three calls were written (two answered, one timed out), got %d", len(entries))
	}
}

// lineSeparator is U+2028, which a JSON encoder writes as an escape. It does
// not show in a source file, so it is written by number.
var lineSeparator = string(rune(0x2028))

// A call verifies whatever its arguments say. The first real run's summary
// was refused as unsigned: the call file held the arguments as JSON inside
// JSON, the encoder rewrote <, >, and & in them and dropped their white
// space, and the broker checked other bytes than the proxy had signed. Here
// a real proxy and a real broker pass such a comment between them.
func TestACallVerifiesWhateverItsArgumentsSay(t *testing.T) {
	b, tk := fixture(t)
	stop, err := b.Start(t.Context())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stop()
	c := startProxy(t, &Proxy{Folders: b.Folders, Token: testToken, Timeout: 10 * time.Second})

	// Spaced as no encoder would leave it, with the characters an HTML-safe
	// encoder escapes, an escaped line break, and a line separator.
	args := `{ "id" : "` + tk["own"].ID + `",   "text" : "run <builder> && see a > b\nsecond line` + lineSeparator + `é" }`
	got, isErr := text(t, resultOf(t, c.call("tools/call", `{"name":"ticket_comment","arguments":`+args+`}`)))
	if isErr {
		t.Fatalf("the call was refused: %s", got)
	}
	want := "run <builder> && see a > b\nsecond line" + lineSeparator + "é"
	stored, err := b.Service.Store.ReadTicket(tk["own"].ID)
	if err != nil || len(stored.Comments) != 1 || stored.Comments[0].Text != want {
		t.Errorf("the comment is written as the Builder gave it: %+v, %v", stored, err)
	}
	// The call file holds the arguments byte for byte as they were signed.
	entries, _ := os.ReadDir(b.Folders.Calls)
	if len(entries) != 1 {
		t.Fatalf("one call file, got %d", len(entries))
	}
	kept, err := readCall(filepath.Join(b.Folders.Calls, entries[0].Name()), idOf(entries[0].Name()))
	if err != nil || !kept.Verify(testToken) || string(kept.Args) != args {
		t.Errorf("the call file: %v, verified %v, arguments %s", err, err == nil && kept.Verify(testToken), kept.Args)
	}
}

// A call file gives back the bytes that were signed, or is no call.
func TestACallFileKeepsTheArgumentsByteForByte(t *testing.T) {
	folders, err := Prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string]string{
		"html characters": `{"text":"a <b> & c"}`,
		// The same characters as the session's own encoder may write them:
		// escapes, which must come back as escapes.
		"written as escape": `{"text":"a ` + `\u` + `003cb` + `\u` + `003e ` + `\u` + `0026 c"}`,
		"white space":       "{\n\t\"text\" :  \"x\"\r\n}",
		"control escapes":   `{"text":"tab\there\u0000\u001f\\n"}`,
		"separators":        `{"text":"` + lineSeparator + string(rune(0x2029)) + string(rune(0xfffd)) + `"}`,
		"not JSON at all":   `<<< & >>>`,
	} {
		c := call(ToolTicketComment, args)
		if err := folders.WriteCall(c); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		got, err := readCall(filepath.Join(folders.Calls, fileName(c.ID)), c.ID)
		if err != nil || !got.Verify(testToken) || string(got.Args) != args || got.Tool != c.Tool {
			t.Errorf("%s: read back %q, verified %v, %v", name, got.Args, err == nil && got.Verify(testToken), err)
		}
	}
	// Bytes a text encoder would replace are refused before anything is
	// written: the call would be read back as another than was signed.
	broken := call(ToolTicketComment, "{\"text\":\"\xff\xfe\"}")
	if err := folders.WriteCall(broken); err == nil || !strings.Contains(err.Error(), "not valid UTF-8") {
		t.Errorf("arguments that are not UTF-8 are refused, got %v", err)
	}
	if fileExists(filepath.Join(folders.Calls, fileName(broken.ID))) {
		t.Error("a refused call left a file")
	}
	// A file with the arguments as JSON inside JSON, as calls were first
	// written, is not a call.
	old := NewCallID()
	if err := os.WriteFile(filepath.Join(folders.Calls, fileName(old)), []byte(`{"id":"`+old+`","tool":"ticket_get","args":{"id":"x"},"mac":"00"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readCall(filepath.Join(folders.Calls, fileName(old)), old); err == nil || !strings.Contains(err.Error(), "not a call") {
		t.Errorf("a call with its arguments embedded is refused, got %v", err)
	}
}

// A call file is at most 256 KiB: one of 262,144 bytes is written and read
// back as signed, one of 262,145 is refused before it is written, and a file
// of 262,145 bytes in the calls folder is refused unread.
func TestACallIsAtMost256KiB(t *testing.T) {
	folders, err := Prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sized := func(size int) (Call, []byte) {
		t.Helper()
		frame, _ := json.Marshal(call(ToolTicketComment, `{"text":""}`))
		c := call(ToolTicketComment, `{"text":"`+strings.Repeat("a", size-len(frame))+`"}`)
		raw, _ := json.Marshal(c)
		if len(raw) != size {
			t.Fatalf("fixture: the call is %d bytes, want %d", len(raw), size)
		}
		return c, raw
	}
	edge, raw := sized(262144)
	if err := folders.WriteCall(edge); err != nil {
		t.Fatalf("a call of 262,144 bytes: %v", err)
	}
	if got, err := readCall(filepath.Join(folders.Calls, fileName(edge.ID)), edge.ID); err != nil || !got.Verify(testToken) {
		t.Errorf("a call of 262,144 bytes read back: %v", err)
	}
	past, _ := sized(262145)
	if err := folders.WriteCall(past); err == nil || !strings.Contains(err.Error(), "over the 262144 a call may be") {
		t.Errorf("a call of 262,145 bytes: %v", err)
	}
	if fileExists(filepath.Join(folders.Calls, fileName(past.ID))) {
		t.Error("a refused call left a file")
	}
	// The edge's file and one byte more, still one JSON value.
	id := NewCallID()
	if err := os.WriteFile(filepath.Join(folders.Calls, fileName(id)), append(bytes.Replace(raw, []byte(edge.ID), []byte(id), 1), ' '), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readCall(filepath.Join(folders.Calls, fileName(id)), id); err == nil || !strings.Contains(err.Error(), "it is 262145 bytes, over the 262144 allowed") {
		t.Errorf("a call file of 262,145 bytes: %v", err)
	}
}

// An MCP message is under 260 KiB: one of 266,239 bytes and its line's end is
// taken, one of 266,240 refused under its id, and the proxy serves on.
func TestAnMCPMessageIsUnder260KiB(t *testing.T) {
	folders, err := Prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := startProxy(t, &Proxy{Folders: folders, Token: testToken, Timeout: time.Second})
	ping := func(size int) string {
		// The id last, as the MCP SDKs write it, where the refusal finds it.
		head, tail := `{"jsonrpc":"2.0","method":"ping","params":{"pad":"`, `"},"id":7}`
		return head + strings.Repeat("p", size-len(head)-len(tail)) + tail
	}
	reply := func(line string) map[string]any {
		t.Helper()
		c.send(line)
		raw, err := c.out.ReadBytes('\n')
		var r map[string]any
		if err != nil || json.Unmarshal(raw, &r) != nil || r["id"] != float64(7) {
			t.Fatalf("the reply: %v, %s", err, clip(string(raw), 200))
		}
		return r
	}
	if r := reply(ping(266239)); r["error"] != nil || r["result"] == nil {
		t.Errorf("a message of 266,239 bytes: %v", r)
	}
	if e, _ := reply(ping(266240))["error"].(map[string]any); e["code"] != float64(-32600) {
		t.Errorf("a message of 266,240 bytes: %v", e)
	}
	if res := resultOf(t, c.call("ping", "")); len(res) != 0 {
		t.Errorf("the proxy serves on: %v", res)
	}
}

// The MCP server's revision: initialize with no protocol revision, or one not
// of a revision's form, is answered with the server's own, 2025-06-18.
func TestInitializeWithNoRevisionIsAnsweredWithTheServersOwn(t *testing.T) {
	folders, err := Prepare(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, params := range []string{
		"", `{}`, `{"capabilities":{}}`, `{"protocolVersion":""}`, `{"protocolVersion":"latest"}`,
		`{"protocolVersion":"2025-6-18"}`, `{"protocolVersion":"2025-11-25 "}`, `{"protocolVersion":"2025-11-25\n"}`, `{"protocolVersion":20251125}`,
	} {
		c := startProxy(t, &Proxy{Folders: folders, Token: testToken})
		if got := resultOf(t, c.call("initialize", params))["protocolVersion"]; got != "2025-06-18" {
			t.Errorf("initialize with params %s is answered with %v", params, got)
		}
	}
}

// misfile answers the next call written to folders with an answer file under
// its name that names another call, as no broker writes one.
func misfile(t *testing.T, folders Folders) {
	go func() {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			entries, _ := os.ReadDir(folders.Calls)
			for _, e := range entries {
				if idOf(e.Name()) == "" || fileExists(filepath.Join(folders.Answers, e.Name())) {
					continue
				}
				raw, _ := json.Marshal(Answer{ID: NewCallID(), Result: json.RawMessage(`{"title":"another call's result"}`)})
				tmp := filepath.Join(folders.Answers, ".tmp-misfiled")
				if err := os.WriteFile(tmp, raw, 0o600); err != nil {
					t.Error(err)
					return
				}
				if err := os.Rename(tmp, filepath.Join(folders.Answers, e.Name())); err != nil {
					t.Error(err)
				}
				return
			}
		}
		t.Error("no call was written")
	}()
}

// An answer is taken under its own call's ID alone: an answer file under a
// call's name that names another call is an error the session reads, never
// that call's result, through the MCP server and through `saasy bridge`.
func TestAnAnswerIsTakenUnderItsOwnCallsIDAlone(t *testing.T) {
	runDir := t.TempDir()
	folders, err := Prepare(runDir)
	if err != nil {
		t.Fatal(err)
	}
	c := startProxy(t, &Proxy{Folders: folders, Token: testToken, Timeout: 5 * time.Second})
	misfile(t, folders)
	got, isErr := text(t, resultOf(t, c.call("tools/call", `{"name":"ticket_get","arguments":{"id":"ex-3f9a1c2"}}`)))
	if !isErr || !strings.Contains(got, "answers call") || strings.Contains(got, "another call's result") {
		t.Errorf("through the MCP server: %q (error %v)", got, isErr)
	}

	if err := os.WriteFile(policy.BridgeTokenPath(runDir), []byte(testToken+"\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Setenv(policy.BridgeDirEnv, folders.Dir)
	misfile(t, folders)
	stdout, stderr, status := runBridge(t, `{"id":"ex-3f9a1c2"}`, ToolTicketGet)
	if status != 2 || stdout != "" || !strings.Contains(stderr, "answers call") || strings.Contains(stderr, "another call's result") {
		t.Errorf("through saasy bridge: status %d, stdout %q, stderr %q", status, stdout, stderr)
	}
}

// A call the session gave up on is still carried out: its answer, come after
// the session's wait ended, reaches the session as no answer, and the broker
// still writes the comment and the answer.
func TestACallTheSessionGaveUpOnIsStillCarriedOut(t *testing.T) {
	b, tk := fixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	first := true
	// The broker asks Withheld in the middle of handling the call: the test
	// holds it there until the session's wait has ended.
	b.Withheld = func([]byte) string {
		if first {
			first = false
			close(entered)
			<-release
		}
		return ""
	}
	stop, err := b.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	was := AnswerTimeout
	AnswerTimeout = 300 * time.Millisecond
	t.Cleanup(func() { AnswerTimeout = was })
	c := startProxy(t, &Proxy{Folders: b.Folders, Token: testToken})
	got, isErr := text(t, resultOf(t, c.call("tools/call", `{"name":"ticket_comment","arguments":{"id":"`+tk["own"].ID+`","text":"written after the wait"}}`)))
	if !isErr || !strings.Contains(got, "no answer to call") {
		t.Errorf("the session's wait ended: %q (error %v)", got, isErr)
	}
	<-entered
	close(release)
	entries, _ := os.ReadDir(b.Folders.Calls)
	if len(entries) != 1 || idOf(entries[0].Name()) == "" {
		t.Fatalf("the calls folder: %v", entries)
	}
	a, err := b.Folders.WaitAnswer(idOf(entries[0].Name()), 10*time.Second)
	var commented ticket.Ticket
	if err != nil || a.Error != "" || json.Unmarshal(a.Result, &commented) != nil || len(commented.Comments) != 1 {
		t.Fatalf("the broker's answer: %+v, %v", a, err)
	}
	if stored, err := b.Service.Store.ReadTicket(tk["own"].ID); err != nil || len(stored.Comments) != 1 || stored.Comments[0].Text != "written after the wait" {
		t.Errorf("the comment: %+v, %v", stored, err)
	}
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// The mcp-bridge command takes the folder and the token from its environment
// and refuses to run without them.
func TestMCPBridgeCommandNeedsItsEnvironment(t *testing.T) {
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &bytes.Buffer{}})
	root.SetArgs([]string{Command})
	t.Setenv(policy.BridgeDirEnv, "")
	t.Setenv(policy.BridgeTokenEnv, "")
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), policy.BridgeDirEnv) {
		t.Errorf("without its environment the command refuses and says what sets it, got %v", err)
	}
	t.Setenv(policy.BridgeDirEnv, filepath.Join(t.TempDir(), "run", "not-bridge"))
	t.Setenv(policy.BridgeTokenEnv, testToken)
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "bridge folder") {
		t.Errorf("a folder that is not the run's bridge folder is refused, got %v", err)
	}
}
