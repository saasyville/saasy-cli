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

// call runs argv in dir to its end, within proofTimeout, with stdin given,
// and returns its exit status, its standard output, and its standard error,
// each at most a MiB, the supervisor's sweep line taken out.
func (b boxed) call(ctx context.Context, dir string, stdin io.Reader, argv ...string) (int, string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, proofTimeout)
	defer cancel()
	cmd := b.start(ctx, dir, argv)
	out, errOut := &capped{max: 1 << 20}, &capped{max: 1 << 20}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, out, errOut
	if err := cmd.Start(); err != nil {
		return 0, "", "", err
	}
	defer policy.StopGroup(cmd.Process.Pid, time.Now().Add(2*time.Second))
	err := cmd.Wait()
	var exit *exec.ExitError
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return 0, "", "", fmt.Errorf("%s did not finish in %s", strings.Join(argv, " "), proofTimeout)
	case errors.As(err, &exit):
		return exit.ExitCode(), out.String(), policy.WithoutSweepLines(errOut.String()), nil
	default:
		return 0, "", "", err
	}
	return 0, out.String(), policy.WithoutSweepLines(errOut.String()), nil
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
// error, at most a MiB, the supervisor's sweep line taken out: where it exits
// without answering, a config it refused among the reasons, Codex says why
// there alone.
func (b boxed) appServer(ctx context.Context, clone string) (hooks, skills any, said, errOut string, err error) {
	ctx, cancel := context.WithTimeout(ctx, proofTimeout)
	defer cancel()
	cmd := b.start(ctx, clone, []string{b.codex, "--strict-config", "app-server"})
	stderr := &capped{max: 1 << 20}
	cmd.Stderr = stderr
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
			return nil, nil, "", policy.WithoutSweepLines(stderr.String()), fmt.Errorf("the app server took no request: %w", err)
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
	errOut = policy.WithoutSweepLines(stderr.String())
	if len(answers) < 2 {
		return nil, nil, log.String(), errOut, errors.New("the app server did not answer both")
	}
	return answers[2], answers[3], log.String(), errOut, nil
}

// stderrShown bounds what is kept and quoted of the app server's standard
// error, in bytes.
const stderrShown = 2000

// appServerSaid is the app server's standard error as it is kept and quoted:
// made one printable line, every run's secret of secrets taken out before
// and after, then cut at stderrShown bytes, so that no secret is cut into a
// piece that stays.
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
	return out[:n] + "..."
}

// withoutSecrets is s with each secret of secrets, "" among them skipped,
// taken out.
func withoutSecrets(s string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[a secret of the run, removed]")
		}
	}
	return s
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
