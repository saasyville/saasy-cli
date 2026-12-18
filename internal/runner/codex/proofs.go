package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
)

// The proofs before the session, each started as the session will be, inside
// the run's boundary; any answer but the one wanted refuses the run as
// untrusted, naming the proof and the file (untrusted).
const (
	proofBoundary = "the boundary check"
	proofPrompt   = "codex debug prompt-input"
	proofHooks    = "the app server's hooks/list"
	proofSkills   = "the app server's skills/list"
	proofRules    = "codex execpolicy check"
)

// proofTimeout bounds each start a proof makes; a variable, so that a test
// can shorten it.
var proofTimeout = 60 * time.Second

// errUntrusted is what every refusal of a proof wraps.
var errUntrusted = errors.New("the run is refused as untrusted")

// untrusted is a proof's refusal: the proof, the file it judged, and why.
func untrusted(proof, file, format string, args ...any) error {
	return fmt.Errorf("codex launch: %s failed on %s: %s; %w", proof, file, fmt.Sprintf(format, args...), errUntrusted)
}

// boxed starts the pinned Codex, or saasy, inside the run's boundary: the
// runtime from the run's empty folder, saasy's supervisor inside it, which
// changes into the folder the program is to run in (policy.StartIn).
type boxed struct {
	runtime         policy.Runtime
	settings, saasy string
	from, codex     string
	confined        policy.Confined
	grace           time.Duration
	env             []string
	// files is the folder a call writes its streams to, the run directory;
	// the machine's temp folder where empty, as os.CreateTemp takes it.
	files string
	// secrets are the run's (runSecrets), taken out of what a call or the
	// app server wrote on its standard error before it is cut.
	secrets []string
}

// command is the runtime's command line for argv run in dir.
func (b boxed) command(dir string, argv []string) (string, []string) {
	return b.runtime.Command(b.settings, policy.StartIn(b.saasy, dir, b.confined, b.grace, argv))
}

// start makes the process of argv in dir, in a process group of its own,
// stopped by SIGUSR2 to the group as the Claude launcher's calls are.
func (b boxed) start(ctx context.Context, dir string, argv []string) *exec.Cmd {
	name, args := b.command(dir, argv)
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = b.from, b.env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGUSR2) }
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// What is read of each of a call's two files, and each one's bound on disk:
// twice what is read, so that a call that writes a little past what is read
// is never stopped for it.
const (
	callRead    = 1 << 20
	callFileMax = 2 << 20
)

// callWatch is how often the sizes of a call's files are looked at; a
// variable, so that a test can lengthen it.
var callWatch = 10 * time.Millisecond

// call runs argv in dir to its end, within proofTimeout, with stdin given,
// and returns how it ended, its standard output, and its standard error,
// each read to callRead whatever ended the call, the run's secrets taken out
// of its standard error before the cut (head) and the supervisor's sweep
// line after.
//
// Its standard output and its standard error are files of b.files, each
// removed once read, and never pipes: the sandbox runtime, or a process under
// it, can leave a stream it was handed non-blocking, and a pipe in that mode
// fails a write once it is full where a regular file takes it
// (.saasy/blueprints/knowledge/gotchas.md). A call that writes past
// callFileMax is stopped at the next look of watchFiles, so that a file of
// one that writes without end stops growing soon after it passes the bound,
// within a look and the stop.
func (b boxed) call(parent context.Context, dir string, stdin io.Reader, argv ...string) (*os.ProcessState, string, string, error) {
	ctx, cancel := context.WithTimeout(parent, proofTimeout)
	defer cancel()
	var files []*os.File
	defer func() {
		for _, f := range files {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	for range 2 {
		f, err := os.CreateTemp(b.files, "proof-call-*")
		if err != nil {
			return nil, "", "", err
		}
		files = append(files, f)
	}
	cmd := b.start(ctx, dir, argv)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, files[0], files[1]
	if err := cmd.Start(); err != nil {
		return nil, "", "", err
	}
	done := make(chan struct{})
	watch := watchFiles(cmd.Process.Pid, files, done)
	waited := cmd.Wait()
	// How the call ended is read as its wait returns: the sweep of its group
	// below may run past its time bound, and a call that ended inside it is
	// never said to be past it.
	timedOut, stopped := ctx.Err() != nil && parent.Err() == nil, parent.Err()
	policy.StopGroup(cmd.Process.Pid, time.Now().Add(2*time.Second))
	close(done)
	seen := <-watch
	name := strings.Join(argv, " ")
	out, outErr := head(files[0], nil)
	errOut, errErr := head(files[1], b.secrets)
	errOut = policy.WithoutSweepLines(errOut)
	// A call past its bound on disk is said so first, whatever its stop did to
	// its wait or its time; then its own end, clean or not; then its time
	// bound, and a stop its caller made apart from it.
	var exit *exec.ExitError
	switch {
	case seen.past != "" && seen.stopped:
		return nil, out, errOut, fmt.Errorf("%s wrote past its bound on disk, %d MiB a stream, to %s, and was stopped", name, callFileMax>>20, seen.past)
	case seen.past != "":
		return nil, out, errOut, fmt.Errorf("%s wrote past its bound on disk, %d MiB a stream, to %s, and ended", name, callFileMax>>20, seen.past)
	case waited == nil, errors.As(waited, &exit) && !timedOut && stopped == nil:
	case timedOut:
		return nil, out, errOut, fmt.Errorf("%s did not finish in %s", name, proofTimeout)
	case stopped != nil:
		return nil, out, errOut, fmt.Errorf("%s was stopped before it finished: %w", name, stopped)
	default:
		return nil, out, errOut, waited
	}
	if read := errors.Join(outErr, errErr); read != nil {
		return nil, out, errOut, fmt.Errorf("reading what %s wrote: %w", name, read)
	}
	return cmd.ProcessState, out, errOut, nil
}

// watched is what watchFiles saw of a call's files: which streams passed
// callFileMax, "" for none, and whether it stopped the call for it.
type watched struct {
	past    string
	stopped bool
}

// watchFiles looks at the size of each of a call's files every callWatch
// until done is closed, and once more then. The first look that finds one
// past callFileMax before then stops the call's group, whether or not the
// program the call started has ended, since what it left may be writing: it
// sends the group SIGUSR2, as the call's time bound does, and asks
// policy.StopGroup to kill what is left of it 2 seconds after.
func watchFiles(pgid int, files []*os.File, done <-chan struct{}) <-chan watched {
	seen := make(chan watched, 1)
	go func() {
		tick := time.NewTicker(callWatch)
		defer tick.Stop()
		over := make([]bool, len(files))
		for ended, stopped := false, false; ; {
			select {
			case <-done:
				ended = true
			case <-tick.C:
			}
			for i, f := range files {
				info, err := f.Stat()
				over[i] = over[i] || err == nil && info.Size() > callFileMax
			}
			if slices.Contains(over, true) && !stopped && !ended {
				stopped = true
				_ = syscall.Kill(-pgid, syscall.SIGUSR2)
				policy.StopGroup(pgid, time.Now().Add(2*time.Second))
			}
			if ended {
				var past []string
				for i, name := range []string{"its standard output", "its standard error"} {
					if over[i] {
						past = append(past, name)
					}
				}
				seen <- watched{strings.Join(past, " and "), stopped}
				return
			}
		}
	}()
	return seen
}

// head is the first callRead bytes of a call's file, as cleared returns them:
// read past callRead by the longest secret of secrets, so that one across
// the cut is whole in what is read.
func head(f *os.File, secrets []string) (string, error) {
	more := longest(secrets)
	raw, err := io.ReadAll(io.NewSectionReader(f, 0, int64(callRead+more)))
	return cleared(string(raw), len(raw) == callRead+more, secrets), err
}

// longest is the length of the longest secret of secrets.
func longest(secrets []string) int {
	n := 0
	for _, s := range secrets {
		n = max(n, len(s))
	}
	return n
}

// cleared is raw, what was read of a stream to callRead and past it, as it is
// returned: each secret of secrets taken out, then cut to callRead, and where
// it was cut or the stream may go on past what was read (more), less a tail
// that could begin a secret (withoutSecretsStart).
func cleared(raw string, more bool, secrets []string) string {
	s := withoutSecrets(raw, secrets)
	if len(s) <= callRead && !more {
		return s
	}
	return withoutSecretsStart(s[:min(len(s), callRead)], secrets)
}

// capped keeps the first max bytes written to it.
type capped struct {
	strings.Builder
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.Len(); room > 0 {
		c.Builder.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// keep writes a proof's answer into the run directory, for whoever reads the
// run after it.
func keep(runDir, name, text string) {
	_ = os.WriteFile(filepath.Join(runDir, "proof-"+name), []byte(text), 0o600)
}

// texts are every string under a key named text in a JSON value.
func texts(v any) []string {
	var out []string
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			if s, ok := x.(string); ok && k == "text" {
				out = append(out, s)
			} else {
				out = append(out, texts(x)...)
			}
		}
	case []any:
		for _, x := range v {
			out = append(out, texts(x)...)
		}
	}
	return out
}

// judgePrompt holds codex debug prompt-input's answer, the input's messages
// as JSON, to the run's AGENTS.md once and whole and no permissions block, of
// which Codex's own words are the sign.
func judgePrompt(out, agents, file string) error {
	var v any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return untrusted(proofPrompt, file, "its answer is not the input's messages as JSON")
	}
	whole, n := strings.TrimSpace(agents), 0
	for _, t := range texts(v) {
		n += strings.Count(t, whole)
		if strings.Contains(t, "<permissions instructions>") || strings.Contains(t, "No filesystem sandboxing") {
			return untrusted(proofPrompt, file, "the model would be told of its sandbox in a permissions block, which include_permissions_instructions = false keeps out")
		}
	}
	if n != 1 {
		return untrusted(proofPrompt, file, "the input holds the run's AGENTS.md whole %d times, not once", n)
	}
	return nil
}

// objects are the JSON objects in v, at any depth, that hold every key of
// keys.
func objects(v any, keys ...string) []map[string]any {
	var out []map[string]any
	switch v := v.(type) {
	case map[string]any:
		has := true
		for _, k := range keys {
			_, ok := v[k]
			has = has && ok
		}
		if has {
			out = append(out, v)
		}
		for _, x := range v {
			out = append(out, objects(x, keys...)...)
		}
	case []any:
		for _, x := range v {
			out = append(out, objects(x, keys...)...)
		}
	}
	return out
}

// enabled reports whether an object listed as a hook or a skill is enabled:
// so unless it says enabled false.
func enabled(o map[string]any) bool { return o["enabled"] != false }

// judgeHooks holds hooks/list's answer to saasy's three hooks, each listed
// by its key, trusted, at saasy's hash, and no other hook enabled.
func judgeHooks(answer any, entries []hookEntry, hooksPath string) error {
	listed := objects(answer, "key", "trustStatus")
	ours := map[string]bool{}
	for _, h := range entries {
		key := h.trustKey(hooksPath)
		ours[key] = true
		i := slices.IndexFunc(listed, func(o map[string]any) bool { return o["key"] == key })
		switch {
		case i < 0:
			return untrusted(proofHooks, hooksPath, "saasy's %s hook is not listed", h.event)
		case listed[i]["trustStatus"] != "trusted" || listed[i]["currentHash"] != h.trustHash() || !enabled(listed[i]):
			return untrusted(proofHooks, hooksPath, "saasy's %s hook is listed %v at %v, not trusted at saasy's hash", h.event, listed[i]["trustStatus"], listed[i]["currentHash"])
		}
	}
	for _, o := range listed {
		if key, _ := o["key"].(string); !ours[key] && enabled(o) {
			return untrusted(proofHooks, hooksPath, "a hook other than saasy's is enabled, %q", clip(key))
		}
	}
	return nil
}

// judgeSkills holds skills/list's answer to the run's skills, each enabled at
// its place in the Codex folder's skills/, and no other enabled: a
// repository's or a system one's.
func judgeSkills(answer any, names []string, home string) error {
	want := map[string]bool{}
	for _, n := range names {
		want[filepath.Join(home, skillsDir, n, "SKILL.md")] = true
	}
	got := map[string]bool{}
	for _, o := range objects(answer, "name", "path") {
		path, _ := o["path"].(string)
		if !enabled(o) {
			continue
		}
		if !want[filepath.Clean(path)] {
			return untrusted(proofSkills, filepath.Join(home, configFile), "the skill %q at %q is enabled, which is none of the run's", clip(fmt.Sprint(o["name"])), clip(path))
		}
		got[filepath.Clean(path)] = true
	}
	for path := range want {
		if !got[path] {
			return untrusted(proofSkills, filepath.Join(home, configFile), "the run's skill %s is not enabled", path)
		}
	}
	return nil
}

// appServer asks the pinned Codex's app server, in the clone, for its hooks
// and skills, which makes no model request: one JSON object a line, stdin
// closed once both are answered. errOut is what it wrote on its standard
// error, at most a MiB, the run's secrets taken out before the cut (cleared)
// and the supervisor's sweep line after: where it exits without answering, a
// config it refused among the reasons, Codex says why there alone.
func (b boxed) appServer(ctx context.Context, clone string) (hooks, skills any, said, errOut string, err error) {
	ctx, cancel := context.WithTimeout(ctx, proofTimeout)
	defer cancel()
	cmd := b.start(ctx, clone, []string{b.codex, "--strict-config", "app-server"})
	stderr := &capped{max: callRead + longest(b.secrets)}
	cmd.Stderr = stderr
	wrote := func() string {
		return policy.WithoutSweepLines(cleared(stderr.String(), stderr.Len() == stderr.max, b.secrets))
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, "", "", err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, "", "", err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, "", "", err
	}
	defer policy.StopGroup(cmd.Process.Pid, time.Now().Add(2*time.Second))
	cwds := map[string]any{"cwds": []string{clone}}
	for _, m := range []map[string]any{
		{"method": "initialize", "id": 1, "params": map[string]any{"clientInfo": map[string]string{"name": "saasy", "title": "saasy", "version": "1"}}},
		{"method": "initialized"},
		{"method": "hooks/list", "id": 2, "params": cwds},
		{"method": "skills/list", "id": 3, "params": cwds},
	} {
		raw, _ := json.Marshal(m)
		if _, err := in.Write(append(raw, '\n')); err != nil {
			in.Close()
			_ = cmd.Wait()
			return nil, nil, "", wrote(), fmt.Errorf("the app server took no request: %w", err)
		}
	}
	var log strings.Builder
	answers := map[float64]any{}
	read := bufio.NewReaderSize(out, 64<<10)
	for len(answers) < 2 && log.Len() < 8<<20 {
		line, err := read.ReadString('\n')
		log.WriteString(line)
		var a struct {
			ID     float64 `json:"id"`
			Result any     `json:"result"`
			Error  any     `json:"error"`
		}
		if json.Unmarshal([]byte(line), &a) == nil && (a.ID == 2 || a.ID == 3) {
			answers[a.ID] = a.Result
			if a.Error != nil {
				answers[a.ID] = nil
			}
		}
		if err != nil {
			break
		}
	}
	in.Close()
	_ = cmd.Wait()
	errOut = wrote()
	if len(answers) < 2 {
		return nil, nil, log.String(), errOut, errors.New("the app server did not answer both")
	}
	return answers[2], answers[3], log.String(), errOut, nil
}

// stderrShown bounds what is kept and quoted of the app server's standard
// error, and of prompt-input's and execpolicy's, in bytes.
const stderrShown = 2000

// appServerSaid is the app server's standard error as it is kept and quoted,
// and prompt-input's and execpolicy's the same way: made one printable line,
// every run's secret of secrets taken out before and after, then cut at
// stderrShown bytes less a tail that could begin a secret. With what was read
// cut the same way (cleared), no secret stays whole, white space within it or
// not, nor the start of one that a cut ends inside.
func appServerSaid(errOut string, secrets []string) string {
	out := strings.Join(strings.Fields(withoutSecrets(errOut, secrets)), " ")
	out = withoutSecrets(cli.WrittenOut(out), secrets)
	if len(out) <= stderrShown {
		return out
	}
	n := stderrShown
	for n > 0 && !utf8.RuneStart(out[n]) {
		n--
	}
	return withoutSecretsStart(out[:n], secrets) + "..."
}

// withoutSecrets is s with each secret of secrets, "" among them skipped,
// taken out where it is whole, white space between its characters or not, as
// a line's end breaks a secret that a program wraps.
func withoutSecrets(s string, secrets []string) string {
	if longest(secrets) == 0 {
		return s
	}
	bare, at := unspaced(s)
	var found [][2]int
	for _, secret := range secrets {
		secret = strings.Join(strings.Fields(secret), "")
		for from := 0; secret != ""; {
			i := strings.Index(bare[from:], secret)
			if i < 0 {
				break
			}
			from += i + len(secret)
			found = append(found, [2]int{at[from-len(secret)], at[from-1] + 1})
		}
	}
	if len(found) == 0 {
		return s
	}
	slices.SortFunc(found, func(a, b [2]int) int { return a[0] - b[0] })
	var b strings.Builder
	last := 0
	for _, f := range found {
		if f[0] >= last {
			b.WriteString(s[last:f[0]])
			b.WriteString("[a secret of the run, removed]")
		}
		last = max(last, f[1])
	}
	return b.String() + s[last:]
}

// withoutSecretsStart is s, cut, less a tail that could begin a secret of
// secrets: its last characters, white space between them aside, the start of
// one.
func withoutSecretsStart(s string, secrets []string) string {
	if longest(secrets) == 0 {
		return s
	}
	bare, at := unspaced(s)
	end := len(s)
	for _, secret := range secrets {
		secret = strings.Join(strings.Fields(secret), "")
		for n := min(len(secret), len(bare)); n > 0; n-- {
			if strings.HasSuffix(bare, secret[:n]) {
				end = min(end, at[len(bare)-n])
				break
			}
		}
	}
	return s[:end]
}

// unspaced is s without its white space, and where in s each of its bytes
// stands.
func unspaced(s string) (string, []int) {
	var b strings.Builder
	at := make([]int, 0, len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if !unicode.IsSpace(r) {
			b.WriteString(s[i : i+size])
			for k := range size {
				at = append(at, i+k)
			}
		}
		i += size
	}
	return b.String(), at
}

// rulesCheck is one row of the rules' proof: the vector checked, with
// --resolve-host-executables or not, and whether Codex must forbid it.
type rulesCheck struct {
	argv     []string
	resolve  bool
	forbid   bool
	describe string
}

// rulesChecks are the rules' proof: a command the list forbids, forbidden; one
// of the preset's, plain and with a redirection as Codex checks one it cannot
// parse as plain, [/bin/zsh, -c, <script>], meeting no rule; and PowerShell
// at its fixed path, as Codex checks a named one found off /bin and /usr/bin,
// forbidden.
func rulesChecks(preset policy.Preset) []rulesCheck {
	ours := []string{"echo", "x"}
	for _, rule := range preset.Allow {
		if words := strings.Fields(strings.NewReplacer("Bash(", "", ")", "", ":*", "", "*", "").Replace(rule)); len(words) > 0 && policy.AllowedBy(preset.Allow, words) != "" {
			ours = words
			break
		}
	}
	return []rulesCheck{
		{[]string{"git", "push"}, false, true, "git push"},
		{ours, false, false, strings.Join(ours, " ")},
		{[]string{"/bin/zsh", "-c", strings.Join(ours, " ") + " > out.txt"}, true, false, strings.Join(ours, " ") + " > out.txt"},
		{[]string{"/usr/local/bin/pwsh", "-NoProfile", "-Command", "echo hi"}, true, true, "PowerShell at /usr/local/bin/pwsh"},
	}
}

// judgeRule holds one answer of codex execpolicy check, read by its JSON and
// never its exit status, which is 0 whatever it decides: its decision
// forbidden where the row must be forbidden, and none, no rule matching,
// where it must not.
func judgeRule(c rulesCheck, out, file string) error {
	var a struct {
		Decision *string `json:"decision"`
	}
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		return untrusted(proofRules, file, "its answer for %s is not its JSON: the rules file may not parse, which drops every rule", c.describe)
	}
	switch {
	case c.forbid && (a.Decision == nil || *a.Decision != "forbidden"):
		return untrusted(proofRules, file, "%s is not forbidden", c.describe)
	case !c.forbid && a.Decision != nil:
		return untrusted(proofRules, file, "%s, one of the preset's commands, meets a rule (%s)", c.describe, *a.Decision)
	}
	return nil
}

// clip is s cut to 200 bytes.
func clip(s string) string {
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}
