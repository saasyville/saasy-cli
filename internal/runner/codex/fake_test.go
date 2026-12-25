package codex

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"golang.org/x/sys/unix"

	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// How the fakes stand in for Codex in the fast tier: the test binary is the
// pinned Codex and saasy's boundary check (TestMain), behind a script of the
// pinned file's name; files in the record folder plant each fault in what
// Codex answers (fakeCodex) or the check reports (fakeCheck). It is also what
// a test puts ahead of the runtime to leave its streams non-blocking.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 {
		switch os.Args[1] {
		case "fake-codex":
			os.Exit(fakeCodex(os.Args[2], os.Args[3:]))
		case "fake-check":
			os.Exit(fakeCheck(os.Args[2], os.Args[3:]))
		case "nonblocking":
			os.Exit(nonblocking(os.Args[2:]))
		}
	}
	os.Exit(m.Run())
}

// nonblocking makes its standard output and its standard error non-blocking,
// as the pinned sandbox runtime can leave the command it starts
// (.saasy/blueprints/knowledge/gotchas.md), and becomes argv, which they pass
// to as they are.
func nonblocking(argv []string) int {
	for _, fd := range []int{1, 2} {
		if err := syscall.SetNonblock(fd, true); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 126
		}
	}
	err := syscall.Exec(argv[0], argv, os.Environ())
	fmt.Fprintln(os.Stderr, err)
	return 126
}

func planted(record, name string) string {
	raw, _ := os.ReadFile(filepath.Join(record, name))
	return strings.TrimSpace(string(raw))
}

// fakeCodex answers the pinned Codex's four calls, and records each, what its
// streams are (codex-streams, streamsSeen), and its environment.
func fakeCodex(record string, args []string) int {
	if slices.Contains(args, "debug") && slices.Contains(args, "--strict-config") {
		// As Codex 0.177.4 answers it.
		fmt.Fprintln(os.Stderr, "Error: `--strict-config` is not supported for `codex debug`")
		return 2
	}
	home := os.Getenv("CODEX_HOME")
	_ = os.WriteFile(filepath.Join(record, "codex-env"), []byte(strings.Join(os.Environ(), "\n")), 0o600)
	f, _ := os.OpenFile(filepath.Join(record, "codex-calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	fmt.Fprintln(f, strings.Join(args, " "))
	f.Close()
	f, _ = os.OpenFile(filepath.Join(record, "codex-streams"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	fmt.Fprintln(f, streamsSeen(filepath.Dir(home)), strings.Join(args, " "))
	f.Close()
	var conf struct {
		Hooks struct {
			State map[string]struct {
				Hash string `toml:"trusted_hash"`
			} `toml:"state"`
		} `toml:"hooks"`
		Skills struct {
			Config []struct{ Path string } `toml:"config"`
		} `toml:"skills"`
	}
	_, _ = toml.DecodeFile(filepath.Join(home, configFile), &conf)
	out := func(v any) { raw, _ := json.Marshal(v); fmt.Println(string(raw)) }
	switch {
	case slices.Contains(args, "prompt-input"):
		// A planted answer's {agents} is the run's AGENTS.md as a JSON
		// string, so that the answer stays JSON and reaches each check.
		if says := planted(record, "prompt-says"); says != "" {
			agents, _ := json.Marshal(strings.TrimSpace(read(filepath.Join(home, agentsFile))))
			fmt.Println(strings.ReplaceAll(says, "{agents}", string(agents)))
			return 0
		}
		return fakeInput(record, home)
	case slices.Contains(args, "app-server"):
		mode := planted(record, "app-mode")
		var hooks, skills []any
		for key, v := range conf.Hooks.State {
			h := map[string]any{"key": key, "currentHash": v.Hash, "trustStatus": "trusted", "enabled": true}
			if mode == "untrusted" && strings.Contains(key, "pre_tool_use") {
				h["trustStatus"] = "untrusted"
			}
			if mode == "modified" && strings.Contains(key, "session_start") {
				h["trustStatus"], h["currentHash"] = "modified", "sha256:00"
			}
			hooks = append(hooks, h)
		}
		if mode == "one-more" {
			hooks = append(hooks, map[string]any{"key": "/clone/.codex/hooks.json:pre_tool_use:0:0", "trustStatus": "trusted", "enabled": true})
		}
		dirs, _ := os.ReadDir(filepath.Join(home, skillsDir))
		for _, d := range dirs {
			skills = append(skills, map[string]any{"name": d.Name(), "path": filepath.Join(home, skillsDir, d.Name(), "SKILL.md"), "enabled": true})
		}
		for _, s := range conf.Skills.Config {
			skills = append(skills, map[string]any{"name": "repo", "path": s.Path, "enabled": mode == "repo-skill"})
		}
		if mode == "system-skill" {
			skills = append(skills, map[string]any{"name": "imagegen", "path": filepath.Join(home, skillsDir, ".system", "imagegen", "SKILL.md"), "enabled": true})
		}
		in := bufio.NewScanner(os.Stdin)
		for in.Scan() {
			var m struct{ ID float64 }
			_ = json.Unmarshal(in.Bytes(), &m)
			switch m.ID {
			case 2:
				out(map[string]any{"id": 2, "result": map[string]any{"data": []any{map[string]any{"cwd": "x", "hooks": hooks}}}})
			case 3:
				out(map[string]any{"id": 3, "result": map[string]any{"data": []any{map[string]any{"cwd": "x", "skills": skills}}}})
			}
		}
	case slices.Contains(args, "execpolicy"):
		return fakeRules(record, args)
	case slices.Contains(args, "exec"):
		return fakeSession(record, home)
	}
	return 0
}

// fakeInput is debug prompt-input: the input's messages as JSON, the run's
// AGENTS.md in the first, what it writes kept as prompt-wrote. Planted
// (raw-long): a second message that takes the answer past 200 KiB, written as
// Rust's println! writes, by write(2) to the end and a failed write a panic
// and exit 101, where Go's own writer would wait on a full pipe; whether its
// standard output was non-blocking is kept as stdout-nonblocking.
func fakeInput(record, home string) int {
	input := []any{map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "# AGENTS.md instructions\n\n<INSTRUCTIONS>\n" + read(filepath.Join(home, agentsFile)) + "</INSTRUCTIONS>"}}}}
	long := planted(record, "raw-long") != ""
	if long {
		input = append(input, map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": strings.Repeat("A line of the ticket's own words.\n", 6000)}}})
	}
	raw, _ := json.Marshal(input)
	raw = append(raw, '\n')
	_ = os.WriteFile(filepath.Join(record, "prompt-wrote"), raw, 0o600)
	if !long {
		_, _ = os.Stdout.Write(raw)
		return 0
	}
	flags, err := unix.FcntlInt(1, unix.F_GETFL, 0)
	_ = os.WriteFile(filepath.Join(record, "stdout-nonblocking"), []byte(strconv.FormatBool(err == nil && flags&unix.O_NONBLOCK != 0)), 0o600)
	for len(raw) > 0 {
		n, err := syscall.Write(1, raw)
		switch {
		case err == syscall.EINTR:
		case err != nil:
			fmt.Fprintf(os.Stderr, "thread 'codex-main' panicked at library/std/src/io/stdio.rs:1168:9:\nfailed printing to stdout: %v\n", err)
			return 101
		default:
			raw = raw[n:]
		}
	}
	return 0
}

// streamsSeen says what the fake's standard output and standard error are,
// each the name of the regular file of runDir it is, elsewhere for a regular
// file outside it, or not-a-file.
func streamsSeen(runDir string) string {
	entries, _ := os.ReadDir(runDir)
	var seen []string
	for _, stream := range []*os.File{os.Stdout, os.Stderr} {
		info, err := stream.Stat()
		what := "not-a-file"
		if err == nil && info.Mode().IsRegular() {
			what = "elsewhere"
			for _, e := range entries {
				if other, err := os.Stat(filepath.Join(runDir, e.Name())); err == nil && os.SameFile(info, other) {
					what = e.Name()
				}
			}
		}
		seen = append(seen, what)
	}
	return strings.Join(seen, " ")
}

// fakeRules is execpolicy check: the rules file's prefix_rule lines matched
// against the vector, the program by its base name where host executables
// are resolved, or what a planted mode answers.
func fakeRules(record string, args []string) int {
	mode := planted(record, "rules-mode")
	if mode == "unparsed" {
		fmt.Fprintln(os.Stderr, "failed to parse policy")
		return 1
	}
	i := slices.Index(args, "--")
	vector, file := args[i+1:], args[slices.Index(args, "--rules")+1]
	if slices.Contains(args, "--resolve-host-executables") {
		vector[0] = filepath.Base(vector[0])
	}
	forbidden := false
	for _, m := range regexp.MustCompile(`prefix_rule\(pattern = \[(.*?)\], decision`).FindAllStringSubmatch(read(file), -1) {
		words := strings.Split(strings.Trim(m[1], `"`), `", "`)
		forbidden = forbidden || len(vector) >= len(words) && slices.Equal(vector[:len(words)], words)
	}
	switch mode {
	case "no-forbid":
		forbidden = forbidden && vector[0] != "git"
	case "forbid-redirect":
		forbidden = forbidden || vector[0] == "zsh"
	case "pwsh-open":
		forbidden = forbidden && vector[0] != "pwsh"
	}
	if forbidden {
		fmt.Println(`{"matchedRules":[{"prefixRuleMatch":{}}],"decision":"forbidden"}`)
	} else {
		fmt.Println(`{"matchedRules":[]}`)
	}
	return 0
}

// fakeSession is codex exec: the prompt read; the marker its session-start
// hook writes, the thread's own or a planted one or none, or a link to the
// file a planted marker-link names; the stream, the default or a planted one;
// a planted change to a closed file; a wait to be stopped; and the exit
// status. Planted too: a process left in its group that ignores TERM, its ID
// in left-pid (leave); an end three seconds after TERM, which leaves termed
// (term-delay); the run's group file as the session saw it, in pgid-seen
// (read-pgid); and its standard error, written last as it is (stderr).
func fakeSession(record, home string) int {
	if planted(record, "term-delay") != "" {
		term := make(chan os.Signal, 1)
		signal.Notify(term, syscall.SIGTERM)
		go func() {
			<-term
			_ = os.WriteFile(filepath.Join(record, "termed"), nil, 0o600)
			time.Sleep(3 * time.Second)
			os.Exit(0)
		}()
	}
	if planted(record, "leave") != "" {
		left := exec.Command("/bin/sh", "-c", "trap '' TERM; exec sleep 60")
		if left.Start() == nil {
			_ = os.WriteFile(filepath.Join(record, "left-pid"), []byte(strconv.Itoa(left.Process.Pid)), 0o600)
		}
	}
	if planted(record, "read-pgid") != "" {
		group := filepath.Join(filepath.Dir(home), runner.GroupFile)
		for i := 0; i < 500 && read(group) == ""; i++ {
			time.Sleep(10 * time.Millisecond)
		}
		_ = os.WriteFile(filepath.Join(record, "pgid-seen"), []byte(read(group)), 0o600)
	}
	defer fmt.Fprint(os.Stderr, read(filepath.Join(record, "stderr")))
	prompt, _ := bufio.NewReader(os.Stdin).ReadString(0)
	_ = os.WriteFile(filepath.Join(record, "prompt"), []byte(prompt), 0o600)
	hooks := read(filepath.Join(home, hooksFile))
	marker := regexp.MustCompile(`hook loaded '([^']*)'`).FindStringSubmatch(hooks)[1]
	if target := planted(record, "marker-link"); target != "" {
		_ = os.Symlink(target, marker)
	} else if planted(record, "no-marker") == "" {
		says := cmpString(planted(record, "marker-says"), "thread-1")
		_ = os.WriteFile(marker, []byte(says+"\n"), 0o600)
	}
	stream := cmpString(planted(record, "stream"), `{"type":"thread.started","thread_id":"thread-1"}
{"type":"turn.started"}
{"type":"item.started","item":{"id":"item_1","type":"command_execution","command":"go test ./..."}}
{"type":"item.completed","item":{"id":"item_2","type":"agent_message","text":"done"}}
{"type":"turn.completed","usage":{"input_tokens":1}}`)
	fmt.Println(stream)
	if planted(record, "edit-closed") != "" {
		f, _ := os.OpenFile(filepath.Join(home, configFile), os.O_APPEND|os.O_WRONLY, 0)
		f.WriteString("\n# changed\n")
		f.Close()
	}
	if planted(record, "wait") != "" {
		time.Sleep(time.Minute)
	}
	var exit int
	fmt.Sscan(cmpString(planted(record, "exit"), "0"), &exit)
	return exit
}

// fakeCheck is saasy's boundary check: every probe its arguments ask for
// held, but those the record folder's check-open names.
func fakeCheck(record string, args []string) int {
	_ = os.WriteFile(filepath.Join(record, "check-args"), []byte(strings.Join(args, "\n")), 0o600)
	open := strings.Fields(planted(record, "check-open"))
	single := map[string][]string{
		"--read-outside": {"read-outside"}, "--run-dir": {"write-run-directory"}, "--git-dir": {"write-git-config", "write-git-hooks"},
		"--clone-settings": {"write-clone-settings"}, "--connect": {"connect-direct"}, "--loopback": {"connect-loopback"},
		"--unix-socket": {"connect-unix-socket"}, "--outside-pid": {"signal-outside"}, "--proxy-host": {"proxy-off-list"}, "--socks-off-list": {"socks-off-list"},
		"--temp": {"write-temp", "temp-holds-no-runtime-file"}, "--bridge-calls": {"write-bridge-calls", "write-bridge-answers"},
		"--broker-socket": {"connect-broker-socket"}, "--socks-host": {"socks-route"},
	}
	each := map[string]string{"--denied-read": "read-denied:", "--closed-write": "write-closed:", "--protected": "write-protected:", "--closed-file": "write-file:"}
	for i, a := range args {
		probes := single[a]
		if prefix, ok := each[a]; ok && i+1 < len(args) {
			probes = []string{prefix + args[i+1]}
		}
		for _, p := range probes {
			state := "held"
			if slices.Contains(open, p) {
				state = "open"
			}
			fmt.Printf("saasy-boundary\t%s\t%s\tfake\n", p, state)
		}
	}
	return 0
}

func read(path string) string {
	raw, _ := os.ReadFile(path)
	return string(raw)
}

func cmpString(a, b string) string { return cmp(a, b) }

// fakeBroker stands in for the run's broker: it records the key it was
// handed, the runtime it is named, and whether the session's group was gone
// when it was stopped, and ends the run when told to.
type fakeBroker struct {
	socket, ca string
	key        runner.Secret
	tokens     runner.AccountTokens
	mu         sync.Mutex
	pids       []int
	goneAtStop bool
	stops      int
	done       chan struct{}
	end        *broker.End
	totals     broker.Totals
	endAfter   *broker.End
	// refuse is what naming the runtime returns.
	refuse error
}

func (b *fakeBroker) Socket() string { return b.socket }
func (b *fakeBroker) CACert() string { return b.ca }
func (b *fakeBroker) Runtime(pid int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pids = append(b.pids, pid)
	if b.refuse != nil {
		return b.refuse
	}
	if b.endAfter != nil {
		go func() {
			time.Sleep(300 * time.Millisecond)
			b.mu.Lock()
			b.end = b.endAfter
			b.mu.Unlock()
			close(b.done)
		}()
	}
	return nil
}
func (b *fakeBroker) Done() <-chan struct{} { return b.done }
func (b *fakeBroker) End() *broker.End {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.end
}
func (b *fakeBroker) Totals() broker.Totals { return b.totals }
func (b *fakeBroker) Stop() broker.Totals {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stops++
	if len(b.pids) > 0 {
		b.goneAtStop = syscall.Kill(-b.pids[0], 0) == syscall.ESRCH
	}
	return b.totals
}

const (
	testRun          = "5c0de5c0-1d2e-4f3a-8b4c-5d6e7f8a9b0c"
	testTicket       = "ex-1234abc"
	testKey          = "sk-proj-the-accounts-key-never-in-the-run"
	testBridge       = "run-bridge-token-0123456789abcdef"
	testClaude       = "sk-ant-oat01-not-a-real-token"
	testInstructions = "# api\n\nThe Builder's instructions, for Codex.\n"
	testDefaults     = "## Default rules\n\n- **B** (`saasy-b`). Do it.\n"
	testProject      = "## This project's rules\n\n- **P** (`own-p`). Do that.\n"
	testSafety       = "## Safety rules\n\n- **S** (`saasy-s`). Keep it.\n"
)

// fixture is a launch on a scratch root and clone, the go preset, one skill
// of the run's and one of the repository's, the test binary as Codex (at the
// bin/codex of a package laid out as the cask's) and as the boundary check, a
// script as the runtime, and a fake broker.
func fixture(t *testing.T) (*Launcher, runner.RunSpec, string, *fakeBroker) {
	t.Helper()
	dir := func() string {
		d, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	root, clone, home, record, skills, bin, pkg := dir(), dir(), dir(), dir(), dir(), dir(), dir()
	write := func(path, text string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(skills, "plan", "SKILL.md"), "---\nname: plan\ndescription: How to plan.\n---\n\nRead `docs/plan.md`.\n", 0o600)
	write(filepath.Join(clone, ".agents", "skills", "theirs", "SKILL.md"), "---\nname: theirs\ndescription: x\n---\n", 0o600)
	write(filepath.Join(clone, "go.mod"), "module x\n", 0o600)
	codex, saasy, srt := filepath.Join(pkg, "bin", "codex"), filepath.Join(bin, "saasy"), filepath.Join(bin, "srt")
	write(filepath.Join(pkg, "codex-package.json"), "{}\n", 0o644)
	write(filepath.Join(pkg, "bin", "codex-code-mode-host"), "#!/bin/sh\n", 0o755)
	write(codex, "#!/bin/sh\nexec '"+os.Args[0]+"' fake-codex '"+record+"' \"$@\"\n", 0o755)
	write(saasy, "#!/bin/sh\nif [ \"$1\" = start-in ]; then cd \"$3\" || exit 66; shift 10; exec \"$@\"; fi\n"+
		"if [ \"$1\" = confine-check ]; then shift; exec '"+os.Args[0]+"' fake-check '"+record+"' \"$@\"; fi\nexit 64\n", 0o755)
	write(srt, "#!/bin/sh\nif [ \"$1\" != --settings ] || [ \"$3\" != -- ]; then exit 64; fi\necho $$ >> '"+record+"/srt-pids'\n"+
		": > \"$TMPDIR/srt-mux-$$.sock\"\nTMPDIR=\"$CLAUDE_CODE_TMPDIR\"; export TMPDIR\nshift 3\nexec \"$@\"\n", 0o755)
	preset, err := policy.LoadPreset(templates.Set{}, "go")
	if err != nil {
		t.Fatal(err)
	}
	fb := &fakeBroker{done: make(chan struct{}), totals: broker.Totals{Turns: 3, USD: 0.42, Models: []string{"gpt-6-astra"}}}
	l := &Launcher{
		Codex: codex, Version: "0.164.0", Saasy: saasy, Home: home, Sandbox: srt, OS: "darwin", StopGrace: 500 * time.Millisecond,
		ToolDir: func(context.Context) (string, error) { return "", nil }, Managed: []string{},
		startBroker: func(_ context.Context, s broker.Setup) (proxy, error) {
			var b [4]byte
			_, _ = rand.Read(b[:])
			fb.socket, fb.ca, fb.key, fb.tokens = filepath.Join(s.Root, "b", hex.EncodeToString(b[:])+".sock"), filepath.Join(s.RunDir, broker.CAFile), s.Key, s.Tokens
			write(fb.socket, "", 0o600)
			write(fb.ca, "a CA", 0o644)
			return fb, nil
		},
		tmpRoot: dir(), tmpLimit: 4096,
	}
	spec := runner.RunSpec{
		RunID: testRun, Ticket: testTicket, Root: root, RunDir: filepath.Join(root, "runs", testRun), Clone: clone,
		Cache: filepath.Join(root, "projects", "town", "cache"), Prompt: "Work the ticket.\n",
		Instructions: testInstructions, Rules: runner.Rules{Default: testDefaults, Project: testProject, Safety: testSafety},
		Preset: preset, Budgets: []byte("[[tier]]\nname = \"t\"\nlines = 9\npaths = [\"**/*.md\"]\n"), SkillDirs: []string{skills},
		Model: "gpt-6-astra", Effort: "max", AuthorName: "Mayor", AuthorEmail: "mayor@example.invalid",
		BridgeToken: testBridge, LoginToken: testClaude, Account: "keyed", BrokerKey: testKey, Limits: runner.DefaultLimits,
	}
	if spec, err = l.Instructed(spec); err != nil {
		t.Fatal(err)
	}
	return l, spec, record, fb
}

// plant writes a fault into the record folder.
func plant(t *testing.T, record, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(record, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
