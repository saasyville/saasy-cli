package bridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sync"
	"time"
)

// The proxy is the MCP server the vendor CLI starts inside the session's
// boundary (`saasy mcp-bridge`). It speaks JSON-RPC 2.0 over stdin and
// stdout, one message per line, as the MCP stdio transport does. It answers
// initialize, ping, and tools/list itself from the fixed table, and forwards
// every tools/call through the bridge folders to the broker. It holds no
// store and decides nothing.

// protocolVersion is the MCP revision the proxy names when the client asks
// for one it does not know. The messages used here (initialize, tools/list,
// tools/call with text content) are the same in every revision.
const protocolVersion = "2025-06-18"

// serverName is what the proxy calls itself; the vendor shows it beside the
// server's name from the MCP config.
const serverName = "saasy-bridge"

// AnswerTimeout is how long a tool call waits for the broker. A write goes
// to the records repo and is pushed, which takes seconds; a broker that has
// stopped is told apart from one that is slow by the message.
var AnswerTimeout = 2 * time.Minute

// maxLine bounds one JSON-RPC message from the client: a call's arguments
// and the framing around them.
const maxLine = MaxCall + 4096

// request is a JSON-RPC message from the client, only the fields read.
type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

var versionRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// Proxy is one proxy process's state.
type Proxy struct {
	Folders Folders
	Token   string
	Timeout time.Duration
	// Version is the MCP revision the proxy will report; set from the
	// client's request at initialize.
	version string
	mu      sync.Mutex
	out     io.Writer
}

// Serve reads messages from in and writes responses to out until in ends or
// ctx is done. Tool calls run one at a time, in the order they arrive.
func (p *Proxy) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	if p.Timeout == 0 {
		p.Timeout = AnswerTimeout
	}
	p.out = out
	br := bufio.NewReaderSize(in, 64<<10)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line, tail, over, err := readLine(br, maxLine)
		if over {
			// A message past the bound is answered and skipped, and the
			// session goes on: the bridge is not lost to one long comment. The
			// answer carries the request's id when its tail shows one, so the
			// client can match it instead of waiting out its timeout.
			p.reply(response{ID: idIn(tail), Error: &rpcError{codeInvalidRequest, fmt.Sprintf("the message is over %d bytes and was not read; a call, with its arguments written as text (a quote or a backslash takes two bytes, and <, >, and & six each), may be at most %d bytes, so shorten them", maxLine, MaxCall)}})
		} else if line = bytes.TrimSpace(line); len(line) > 0 {
			var req request
			if jerr := json.Unmarshal(line, &req); jerr != nil {
				p.reply(response{ID: json.RawMessage("null"), Error: &rpcError{codeParse, "the message is not JSON-RPC: " + jerr.Error()}})
			} else {
				p.handle(req)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("bridge: reading the session's messages: %w", err)
		}
	}
}

// tailKept is how much of an over-long line is kept: enough for the client's
// id, which the MCP SDKs write last.
const tailKept = 256

// readLine returns the next line, or over for one longer than max, which it
// reads past and drops but for its last bytes.
func readLine(br *bufio.Reader, max int) (line, tail []byte, over bool, err error) {
	for {
		chunk, rerr := br.ReadSlice('\n')
		if !over && len(line)+len(chunk) > max {
			over, line = true, nil
		}
		if over {
			tail = append(tail, chunk...)
			if len(tail) > tailKept {
				tail = tail[len(tail)-tailKept:]
			}
		} else {
			line = append(line, chunk...)
		}
		if errors.Is(rerr, bufio.ErrBufferFull) {
			continue
		}
		// A last line with no newline comes back with io.EOF and is still a line.
		return line, tail, over, rerr
	}
}

// idRe finds a JSON-RPC id, a number or a string, in the tail of a message.
var idRe = regexp.MustCompile(`"id"\s*:\s*(-?\d+|"(?:[^"\\]|\\.)*")`)

// idIn returns the last id in tail, or null.
func idIn(tail []byte) json.RawMessage {
	matches := idRe.FindAllSubmatch(tail, -1)
	if len(matches) == 0 {
		return json.RawMessage("null")
	}
	return json.RawMessage(matches[len(matches)-1][1])
}

// handle answers one message. A notification (no id) gets no reply.
func (p *Proxy) handle(req request) {
	notification := len(req.ID) == 0 || string(req.ID) == "null"
	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &params)
		// The client's revision is answered with when it has the shape of one:
		// what the proxy uses of the protocol has not changed between them.
		p.version = protocolVersion
		if versionRe.MatchString(params.ProtocolVersion) {
			p.version = params.ProtocolVersion
		}
		p.reply(response{ID: req.ID, Result: map[string]any{
			"protocolVersion": p.version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": serverName, "version": "1"},
		}})
	case "ping":
		if !notification {
			p.reply(response{ID: req.ID, Result: map[string]any{}})
		}
	case "tools/list":
		p.reply(response{ID: req.ID, Result: map[string]any{"tools": Tools}})
	case "tools/call":
		if notification {
			return
		}
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
			p.reply(response{ID: req.ID, Error: &rpcError{codeInvalidParams, "tools/call needs a tool name and its arguments"}})
			return
		}
		p.reply(response{ID: req.ID, Result: p.call(params.Name, params.Arguments)})
	default:
		if notification {
			// notifications/initialized, notifications/cancelled, and whatever
			// else the client sends without wanting an answer.
			return
		}
		p.reply(response{ID: req.ID, Error: &rpcError{codeMethodNotFound, "the bridge serves tools only; " + req.Method + " is not a method it has"}})
	}
}

// call forwards one tool call to the broker and shapes the answer as an MCP
// tool result: the result as JSON text, or the refusal as an error the model
// reads.
func (p *Proxy) call(name string, args json.RawMessage) map[string]any {
	if p.Folders.Tripped() {
		return toolError(trippedText)
	}
	c := Call{ID: NewCallID(), Tool: name, Args: args}
	if len(bytes.TrimSpace(c.Args)) == 0 {
		c.Args = json.RawMessage("{}")
	}
	c.Sign(p.Token)
	if err := p.Folders.WriteCall(c); err != nil {
		return toolError(err.Error())
	}
	a, err := p.Folders.WaitAnswer(c.ID, p.Timeout)
	if err != nil {
		return toolError(err.Error())
	}
	if a.Error != "" {
		return toolError(a.Error)
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, a.Result, "", "  "); err != nil {
		pretty.Reset()
		pretty.Write(a.Result)
	}
	return map[string]any{"content": []map[string]any{{"type": "text", "text": pretty.String()}}}
}

func toolError(text string) map[string]any {
	return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": true}
}

// reply writes one response line. Replies are serialised: a line is never
// interleaved with another.
func (p *Proxy) reply(r response) {
	r.JSONRPC = "2.0"
	if len(r.ID) == 0 {
		r.ID = json.RawMessage("null")
	}
	raw, err := json.Marshal(r)
	if err != nil {
		raw, _ = json.Marshal(response{JSONRPC: "2.0", ID: r.ID, Error: &rpcError{codeInvalidRequest, "the response could not be encoded"}})
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = p.out.Write(append(raw, '\n'))
}
