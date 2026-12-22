package claudecode

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// inputShown bounds what clip keeps of a text the launcher quotes: a check's
// output, a version, a sweep's state. A refused call's input and the
// session's last message are kept whole, for the run to cut once their
// secrets are out.
const inputShown = 2000

// message is one line of `--output-format stream-json`: only the fields
// this package reads, from the message types it reads them from. The
// stream's first system/init message names the model and the tools the
// session was given; its last result message carries the outcome, cost,
// turn count, and the refused calls. Between them, a system/api_retry line
// is a request the CLI tried again, and a rate_limit_event line one of the
// account's usage windows. A field whose type the vendor has not pinned down
// is kept raw, so that a line holding an unexpected value is still read.
type message struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	// system/init
	Model      string   `json:"model"`
	CLIVersion string   `json:"claude_code_version"`
	Tools      []string `json:"tools"`
	Plugins    []struct {
		Name   string `json:"name"`
		Source string `json:"source"`
	} `json:"plugins"`
	PermissionMode string `json:"permissionMode"`
	// A pointer, so a first message that leaves the list out is told apart
	// from one that reports no server.
	MCPServers *[]struct {
		Name string `json:"name"`
	} `json:"mcp_servers"`
	// assistant: set on a message the CLI wrote itself in place of the
	// model's, naming why the request failed. Kept raw, so a line whose
	// error is not a plain string is still read.
	Error json.RawMessage `json:"error"`
	// result: its usage, the main loop's alone, is not read; ModelUsage, the
	// per-model totals, is (parsed.tokens).
	IsError           bool                       `json:"is_error"`
	NumTurns          int                        `json:"num_turns"`
	Result            string                     `json:"result"`
	TerminalReason    json.RawMessage            `json:"terminal_reason"`
	APIErrorStatus    json.RawMessage            `json:"api_error_status"`
	TotalCostUSD      float64                    `json:"total_cost_usd"`
	ModelUsage        map[string]json.RawMessage `json:"modelUsage"`
	PermissionDenials []struct {
		ToolName  string          `json:"tool_name"`
		ToolUseID string          `json:"tool_use_id"`
		ToolInput json.RawMessage `json:"tool_input"`
	} `json:"permission_denials"`
	// rate_limit_event
	RateLimitInfo json.RawMessage `json:"rate_limit_info"`
}

// parsed is what a stream yielded.
type parsed struct {
	init      message
	hasInit   bool
	result    message
	hasResult bool
	// authFailed is true when the CLI said it could not authenticate: the
	// session never reached the model.
	authFailed bool
	// apiError is the error on the last assistant line, "" when that line
	// carries none or not as a name; retries counts the api_retry lines;
	// usageBefore and usageAfter are the account's usage at the first and
	// the last rate-limit line, nil for none.
	apiError                string
	retries                 int
	usageBefore, usageAfter *runner.Usage
}

// modelTokens are one model's totals in the result's modelUsage, by the
// keys the vendor's reference names (its "Track cost and usage" page, and
// its TypeScript reference's per-model entry, whose optional thinkingTokens
// are the thinking tokens the model generated, counted in outputTokens too;
// the streams recorded in this repository name none but costUSD).
type modelTokens struct {
	Input       int64 `json:"inputTokens"`
	Output      int64 `json:"outputTokens"`
	CacheRead   int64 `json:"cacheReadInputTokens"`
	CacheCreate int64 `json:"cacheCreationInputTokens"`
	Thinking    int64 `json:"thinkingTokens"`
}

// tokens are the session's whole counts: the result's per-model totals, summed
// over its models, which count its subagents and its own internal calls where
// the result's usage counts the main loop alone; input every input token,
// cached and written to the cache among them, as OpenAI's do; reasoning the
// thinking tokens, 0 where no model gives a count, and never added to output,
// which holds them already. None with no usable result: no result line, or one
// whose counts and dollars are all zero, as a crash's error_during_execution
// may be, since the messages' output counts are placeholders. usable says
// whether the result is one, for cost_from.
func (p parsed) tokens() (t *runner.Tokens, usable bool) {
	if !p.hasResult {
		return nil, false
	}
	var sum runner.Tokens
	for _, raw := range p.result.ModelUsage {
		var m modelTokens
		if json.Unmarshal(raw, &m) != nil || m.Input < 0 || m.Output < 0 || m.CacheRead < 0 || m.CacheCreate < 0 || m.Thinking < 0 {
			continue
		}
		sum.Input += m.Input + m.CacheRead + m.CacheCreate
		sum.Cached += m.CacheRead
		sum.CacheWrites += m.CacheCreate
		sum.Output += m.Output
		sum.Reasoning += m.Thinking
	}
	counted := sum != runner.Tokens{}
	if !counted {
		return nil, p.result.TotalCostUSD > 0
	}
	return &sum, true
}

// rateLimitInfo is a rate_limit_event's window as the stream writes it, each
// field raw as the result line's are: one of an unexpected type loses that
// field alone, and never the line's status.
type rateLimitInfo struct {
	Status      json.RawMessage `json:"status"`
	Type        json.RawMessage `json:"rateLimitType"`
	Utilization json.RawMessage `json:"utilization"`
	// ResetsAt is a Unix time in seconds.
	ResetsAt json.RawMessage `json:"resetsAt"`
	// Windows holds the account's windows by name, each with numbers of its
	// own; the line's second shape has the named window's numbers there and
	// none at the top level.
	Windows json.RawMessage `json:"unifiedWindows"`
}

// windowNumbers are one window's own numbers under unifiedWindows.
type windowNumbers struct {
	Utilization json.RawMessage `json:"utilization"`
	ResetsAt    json.RawMessage `json:"resetsAt"`
}

// windowMinutes are the lengths of the windows Claude's stream names: five
// hours, and a week for each seven_day window.
func windowMinutes(name string) int {
	switch {
	case name == "five_hour":
		return 5 * 60
	case strings.HasPrefix(name, "seven_day"):
		return 7 * 24 * 60
	}
	return 0
}

// usageOf reads a rate_limit_event's usage, or nil for a line that holds no
// object or nothing of a window: its status, the window it names, and each
// window under unifiedWindows with its own numbers, sorted by name. The
// named window takes a number from the top level first and its own after
// (the line's two shapes), and is kept where it is under no name readable as
// one only with a number of its own, so that a field of an unexpected type
// loses that field alone.
func usageOf(raw json.RawMessage) *runner.Usage {
	var info rateLimitInfo
	if len(raw) == 0 || json.Unmarshal(raw, &info) != nil {
		return nil
	}
	u := &runner.Usage{Status: rawName(info.Status), Window: rawName(info.Type), Windows: []runner.UsageWindow{}}
	var windows map[string]json.RawMessage
	_ = json.Unmarshal(info.Windows, &windows)
	names := make([]string, 0, len(windows)+1)
	for name := range windows {
		names = append(names, name)
	}
	if _, ok := windows[u.Window]; !ok {
		names = append(names, u.Window)
	}
	sort.Strings(names)
	for _, name := range names {
		var own windowNumbers
		_ = json.Unmarshal(windows[name], &own)
		used, at := []json.RawMessage{own.Utilization}, []json.RawMessage{own.ResetsAt}
		if name == u.Window {
			used, at = []json.RawMessage{info.Utilization, own.Utilization}, []json.RawMessage{info.ResetsAt, own.ResetsAt}
		}
		w, read := runner.UsageWindow{Name: name, Minutes: windowMinutes(name)}, false
		for _, raw := range used {
			if n, ok := rawNumber(raw); ok && n >= 0 && n < 1e6 {
				w.Used, read = n, true
				break
			}
		}
		for _, raw := range at {
			if n, ok := rawNumber(raw); ok && n > 0 && n < 1e12 {
				w.ResetsAt, read = int64(n), true
				break
			}
		}
		if name != "" || read {
			u.Windows = append(u.Windows, w)
		}
	}
	if u.Status == "" && u.Window == "" && len(u.Windows) == 0 {
		return nil
	}
	return u
}

// rawNumber is a raw field that holds a number; ok is false for null, a
// missing field, or any other value.
func rawNumber(raw json.RawMessage) (n float64, ok bool) {
	var v *float64
	if json.Unmarshal(raw, &v) != nil || v == nil {
		return 0, false
	}
	return *v, true
}

// rawName is a raw field that holds a name, "" for any other value. The name
// is kept whole: the run makes it one short line once the secrets are taken
// out of it, since a cut here could leave a secret's prefix that no search
// finds.
func rawName(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// rawStatus is a raw field that holds an HTTP status, 0 for null or any
// other value.
func rawStatus(raw json.RawMessage) int {
	var n float64
	if json.Unmarshal(raw, &n) != nil || n < 100 || n > 999 || n != float64(int(n)) {
		return 0
	}
	return int(n)
}

// authFailure is the error the CLI puts on its own stand-in message when it
// has no usable login.
const authFailure = `"authentication_failed"`

func parseStreamFile(path, session string) (parsed, error) {
	f, err := os.Open(path)
	if err != nil {
		return parsed{}, err
	}
	defer f.Close()
	return parseStream(f, session)
}

// lineMax is the longest line of the stream that is read. A message can hold
// a whole file, so the bound is generous; past it a line is skipped, so a
// session cannot make the daemon hold whatever it chooses to print.
const lineMax = 64 << 20

// readLine returns the next line of the stream, or nil for a line longer
// than max, which it reads past.
func readLine(br *bufio.Reader, max int) ([]byte, error) {
	var line []byte
	over := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !over {
			if len(line)+len(chunk) > max {
				over, line = true, nil
			} else {
				line = append(line, chunk...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, err
	}
}

// parseStream reads newline-delimited JSON. A line that is not JSON, or is
// a message type this package does not use, is skipped: the stream carries
// many kinds, and new ones appear between vendor releases. Lines are read
// whole up to lineMax. Only messages of this session count, so nothing a
// tool prints can stand in for the session's own init or result.
func parseStream(r io.Reader, session string) (parsed, error) {
	var p parsed
	br := bufio.NewReaderSize(r, 1<<16)
	for {
		line, err := readLine(br, lineMax)
		if line = bytes.TrimSpace(line); len(line) > 0 && line[0] == '{' {
			var m message
			if json.Unmarshal(line, &m) == nil && m.SessionID == session {
				switch {
				case m.Type == "system" && m.Subtype == "init" && !p.hasInit:
					p.init, p.hasInit = m, true
				case m.Type == "result":
					p.result, p.hasResult = m, true
				case m.Type == "assistant":
					p.authFailed = p.authFailed || string(m.Error) == authFailure
					p.apiError = rawName(m.Error)
				case m.Type == "system" && m.Subtype == "api_retry":
					p.retries++
				case m.Type == "rate_limit_event":
					if u := usageOf(m.RateLimitInfo); u != nil {
						if p.usageBefore == nil {
							p.usageBefore = u
						}
						p.usageAfter = u
					}
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return p, nil
		}
		if err != nil {
			return p, fmt.Errorf("reading the session's output stream: %w", err)
		}
	}
}

// checkTools refuses a session that was given any tool beyond the run's
// list. The list is passed at launch; this is the check that it held. The
// bridge's tools are expected when the run has a bridge, and the vendor
// keeps EndConversation whatever the list says.
func checkTools(tools []string, want expected) error {
	if len(tools) == 0 {
		return fmt.Errorf("the session reported no tool list, so the run's tool limit cannot be confirmed")
	}
	var extra []string
	for _, tool := range tools {
		switch {
		case tool == "EndConversation":
		case contains(policy.Tools, tool):
		case want.skills && tool == skillTool:
		case want.bridge && strings.HasPrefix(tool, "mcp__"+policy.BridgeServer+"__"):
		default:
			extra = append(extra, tool)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		return fmt.Errorf("the session was given tools outside the run's list (%s): %s; it was stopped", strings.Join(policy.Tools, ", "), strings.Join(extra, ", "))
	}
	return nil
}

// builtinPlugin marks a plugin the vendor ships inside its own binary.
const builtinPlugin = "@builtin"

// checkPlugins refuses a session that loaded a plugin the run did not hand
// it. A plugin can carry hooks and MCP servers, which no permission rule of
// the run governs; with no settings source loaded only the vendor's
// built-in ones should be there.
func checkPlugins(m message, want expected) error {
	var extra []string
	loaded := false
	for _, p := range m.Plugins {
		switch {
		case strings.HasSuffix(p.Source, builtinPlugin):
		case want.skills && p.Source == pluginSource:
			loaded = true
		default:
			extra = append(extra, p.Name+" ("+p.Source+")")
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		return fmt.Errorf("the session loaded plugins the run did not give it: %s; it was stopped", strings.Join(extra, ", "))
	}
	if want.skills && !loaded {
		return fmt.Errorf("the session did not load the run's skills (the plugin %s is not in its first message); it was stopped", pluginSource)
	}
	return nil
}

// expected is what a run handed its session beyond the built-in tools.
type expected struct {
	// bridge: the bridge's MCP tools. skills: the run's plugin and the
	// Skill tool.
	bridge, skills bool
	// version is the vendor CLI version the pin names, or "" for any.
	version string
}

// checkVersion refuses a session on another vendor CLI version than the pin
// names. The launcher starts the file the pin names, whose content was
// checked; this is the session's own word that it is that version, and the
// check that a pin's version and its file belong together.
func checkVersion(m message, want expected) error {
	if want.version != "" && m.CLIVersion != want.version {
		return fmt.Errorf("the session runs vendor CLI version %q, and the pin names %s; a Builder runs the version the real-CLI tests passed on, so it was stopped. `saasy pin` shows what is pinned and what is installed", clip(m.CLIVersion), want.version)
	}
	return nil
}

// checkMode refuses a session that is not in the permission mode it was
// started in, or that has an MCP server the run did not give it. A server
// that is still connecting has no tools in the tool list yet, so the list
// of servers is checked on its own.
func checkMode(m message, want expected) error {
	if m.PermissionMode != permissionMode {
		return fmt.Errorf("the session reports permission mode %q, not %s, so a command outside the run's rules might not be refused; it was stopped", m.PermissionMode, permissionMode)
	}
	if m.MCPServers == nil {
		return fmt.Errorf("the session did not report its MCP servers, so it cannot be confirmed that it has none but the run's; it was stopped")
	}
	var extra []string
	for _, s := range *m.MCPServers {
		if !want.bridge || s.Name != policy.BridgeServer {
			extra = append(extra, s.Name)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		return fmt.Errorf("the session has MCP servers the run did not give it: %s; it was stopped", strings.Join(extra, ", "))
	}
	return nil
}

// checkInit is what a session's first message must show: the run's
// permission mode, only the run's tools and MCP server, the run's own plugin
// when it has skills, and no plugin from outside.
func checkInit(m message, want expected) error {
	if err := checkVersion(m, want); err != nil {
		return err
	}
	if err := checkMode(m, want); err != nil {
		return err
	}
	if err := checkTools(m.Tools, want); err != nil {
		return err
	}
	return checkPlugins(m, want)
}

// sessionWatch reads the session's output while it runs, waiting for the
// init message, and stops the session if the message does not come, if its
// tools or plugins are wrong, or if the marker that its settings were loaded
// does not appear.
type sessionWatch struct {
	done chan struct{}
	wg   sync.WaitGroup
	err  error
	// loaded is true once the watch has seen the session's marker. The
	// session can remove or replace the marker afterwards; what was seen
	// stands. Read after stop.
	loaded bool
}

// watchEvery is how often the watch looks at the stream and the marker.
const watchEvery = 100 * time.Millisecond

// watchSession starts the watch. path is the stream file the session
// writes; initGrace is how long the session has to write its init message;
// marker is the file the settings' session-start hook leaves, and grace how
// long after the init message it may take to appear; stop ends the session
// at once.
func watchSession(path, session string, want expected, marker string, initGrace, grace time.Duration, stop func()) *sessionWatch {
	w := &sessionWatch{done: make(chan struct{})}
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		tick := time.NewTicker(watchEvery)
		defer tick.Stop()
		began := time.Now()
		var started time.Time
		for {
			select {
			case <-w.done:
				return
			case <-tick.C:
			}
			if started.IsZero() {
				p, err := readInit(path, session)
				if err != nil || !p.hasInit {
					if time.Since(began) > initGrace {
						w.err = fmt.Errorf("the session did not say which tools it had within %s of starting, so nothing it did could be checked; it was stopped", initGrace)
						stop()
						return
					}
					continue
				}
				if w.err = checkInit(p.init, want); w.err != nil {
					stop()
					return
				}
				started = time.Now()
			}
			if loadedBy(marker, session) {
				w.loaded = true
				return
			}
			if time.Since(started) > grace {
				w.err = errNotLoaded(filepath.Join(filepath.Dir(marker), settingsFile))
				stop()
				return
			}
		}
	}()
	return w
}

// initWindow is how much of the stream's head the watch reads. The init
// message is among the first lines; a watch that never finds it must not
// read a long run's whole output ten times a second.
const initWindow = 1 << 20

// readInit parses the head of the stream file.
func readInit(path, session string) (parsed, error) {
	f, err := os.Open(path)
	if err != nil {
		return parsed{}, err
	}
	defer f.Close()
	return parseStream(io.LimitReader(f, initWindow), session)
}

// stop ends the watch and returns what it found.
func (w *sessionWatch) stop() error {
	close(w.done)
	w.wg.Wait()
	return w.err
}

// fill copies what the stream reported into the result.
func (p parsed) fill(res *runner.RunResult, spec runner.RunSpec) {
	res.Denials = []runner.Denial{}
	res.Model = p.init.Model
	res.CLIVersion = clip(p.init.CLIVersion)
	res.SessionID = firstNonEmpty(p.result.SessionID, p.init.SessionID)
	if res.Model != "" && strings.HasPrefix(spec.Model, "claude-") && !sameModel(spec.Model, res.Model) {
		res.ModelSubstituted = true
	}
	// Answered partway by another model: the vendor may put another in the
	// asked one's place, as it re-runs a request its safety classifier flags
	// on another unless the settings set switchModelsOnFlag to false, as a
	// Builder's do; the result's per-model totals name it, Claude Code's own
	// helper models aside unless the run asked for one.
	asked := spec.Model
	for name := range p.result.ModelUsage {
		helper := strings.HasPrefix(name, helperPrefix) && !strings.HasPrefix(asked, helperPrefix)
		if strings.HasPrefix(asked, "claude-") && !helper && !sameModel(asked, name) {
			res.ModelSubstituted = true
		}
	}
	res.APIError, res.APIRetries = p.apiError, p.retries
	res.UsageBefore, res.UsageAfter = p.usageBefore, p.usageAfter
	if tokens, usable := p.tokens(); usable {
		res.Tokens, res.CostFrom = tokens, runner.CostHarness
	}
	if !p.hasResult {
		res.Failed = true
		return
	}
	res.Outcome = p.result.Subtype
	res.TerminalReason, res.APIErrorStatus = rawName(p.result.TerminalReason), rawStatus(p.result.APIErrorStatus)
	// A result in hand is the outcome. The exit status counts against it only
	// for a session that ended by itself: one the run stopped as it was
	// ending exits with whatever the stop made of it.
	res.Failed = p.result.IsError || p.result.Subtype != "success" || (res.ExitStatus != 0 && !res.Stopped)
	res.Summary = p.result.Result
	res.CostUSD = p.result.TotalCostUSD
	res.Turns = p.result.NumTurns
	for name := range p.result.ModelUsage {
		res.Models = append(res.Models, name)
	}
	sort.Strings(res.Models)
	for _, d := range p.result.PermissionDenials {
		res.Denials = append(res.Denials, runner.Denial{Tool: d.ToolName, ToolUseID: d.ToolUseID, Input: denialInput(d.ToolInput)})
	}
}

// denialInput is the refused call: the command for Bash, the file for a file
// tool, otherwise the input as compact JSON. It is kept whole: the run cuts
// it once its secrets are out of it, since a cut here could leave a secret's
// prefix that no search finds.
func denialInput(raw json.RawMessage) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) == nil {
		for _, key := range []string{"command", "file_path"} {
			var s string
			if v, ok := fields[key]; ok && json.Unmarshal(v, &s) == nil {
				return s
			}
		}
	}
	var compact bytes.Buffer
	if json.Compact(&compact, raw) == nil {
		return compact.String()
	}
	return string(raw)
}

func clip(s string) string {
	if len(s) > inputShown {
		return s[:inputShown] + "..."
	}
	return s
}

var dateSuffix = regexp.MustCompile(`^-\d{8}$`)

// helperPrefix names Claude Code's own helper models, which answer its
// internal calls beside the model a run asked for.
const helperPrefix = "claude-haiku-"

// sameModel reports whether the model that ran is the one asked for by full
// ID: the same ID, or that ID with a release date added. A context variant
// such as [1m] names the same model. Anything else is another model:
// claude-sonnet-5-5 is not claude-sonnet-5.
func sameModel(asked, ran string) bool {
	strip := func(s string) string {
		if i := strings.IndexByte(s, '['); i >= 0 {
			s = s[:i]
		}
		return s
	}
	asked, ran = strip(asked), strip(ran)
	if asked == ran {
		return true
	}
	if rest, ok := strings.CutPrefix(ran, asked); ok && dateSuffix.MatchString(rest) {
		return true
	}
	if rest, ok := strings.CutPrefix(asked, ran); ok && dateSuffix.MatchString(rest) {
		return true
	}
	return false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
