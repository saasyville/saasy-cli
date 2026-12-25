package codex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/bridge"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// A run's config.toml pins 16 of Codex's features off and names no other:
// the 13 it pinned at Codex 0.164.0, which 0.177.4 still holds, and
// daemon_updates, mcp_connection_sharing, and mcp_shared_repl_cwd, on by
// default at 0.177.4, each starting, updating, or sharing a process beyond
// the run's own.
func TestARunsConfigPinsSixteenOfCodexsFeaturesOff(t *testing.T) {
	var parsed struct {
		Features map[string]any `toml:"features"`
	}
	if _, err := toml.Decode(configTOML(homeConfig{Model: "gpt-6.3-astra", Effort: "low", Clone: "/r/clone"}), &parsed); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"apps", "plugins", "remote_plugin", "tool_suggest", "skill_mcp_dependency_install", "goals", "system_proxy_fallback",
		"daemon_auto_start", "enable_request_compression", "image_generation", "reasoning_effort_override",
		"unbounded_connection_retries", "shell_snapshot", "daemon_updates", "mcp_connection_sharing", "mcp_shared_repl_cwd",
	}
	for _, name := range want {
		if v, ok := parsed.Features[name]; !ok || v != false {
			t.Errorf("features.%s is %v, not pinned off", name, v)
		}
	}
	if len(parsed.Features) != len(want) || len(want) != 16 {
		t.Errorf("config.toml names %d features, and 16 are pinned off: %v", len(parsed.Features), parsed.Features)
	}
}

// config.toml as its golden file, every key the launch writes; each hook's
// trust hash the one worked out by hand from Codex's rule; and of a launch:
// AGENTS.md the instructions whole, the run's skills copied and the
// repository's turned off by their true paths, the run token at
// <run>/bridge-token, closed to writes and read by a real `saasy bridge`
// call, saasy first on the commands' PATH, the guard's command with --codex,
// the ticket, and the preset's file, each closed name tried for a write,
// CODEX_HOME outside the run's TMPDIR, no secret in the commands' environment,
// and its TMPPREFIX in the run's TMPDIR, where zsh writes a here-document.
// The key: auth.json the API key placeholder alone, nothing of a plan login;
// the account's key handed to the broker, and in no file of the run
// directory, the Codex folder among them, nor in Codex's environment, which
// holds none of OPENAI_API_KEY, CODEX_API_KEY, OPENAI_ORGANIZATION, and
// OPENAI_PROJECT though saasy's own does; and a run handed no key refused.
func TestTheRunsCodexFolderHoldsWhatTheLaunchNeeds(t *testing.T) {
	entries := hookSet("/s/saasy", "/r/settings-loaded", testTicket, "/r/guard-preset.json", "/r/guard-refusals.jsonl", "/r/budgets.toml")
	conf := configTOML(homeConfig{
		Model: "gpt-6-astra", Effort: "max", Window: 872000, Clone: "/home/mayor/.saasy/projects/town/builders/api/run", Hooks: "/r/codex-home/hooks.json",
		Entries: entries, RepoSkills: []string{"/home/mayor/.saasy/projects/town/builders/api/run/.agents/skills/theirs/SKILL.md"},
		Env: map[string]string{"PATH": "/r/bin:/usr/bin:/bin", "HOME": "/r/home", "TMPDIR": "/tmp/sv-1", "TMPPREFIX": "/tmp/sv-1/zsh", "SAASY_TICKET": testTicket, "GOFLAGS": "-mod=mod"},
	})
	golden := filepath.Join("testdata", "config.golden.toml")
	if *update {
		if err := os.WriteFile(golden, []byte(conf), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if want, err := os.ReadFile(golden); err != nil || conf != string(want) {
		t.Errorf("config.toml differs from %s (go test -update rewrites it):\n%s", golden, conf)
	}
	var parsed map[string]any
	if _, err := toml.Decode(conf, &parsed); err != nil {
		t.Errorf("config.toml does not parse as TOML: %v", err)
	}
	// A preset that names hosts hands the commands the runtime's proxy
	// variables, and nothing else they inherit.
	hosts := configTOML(homeConfig{Model: "m", Effort: "max", Env: map[string]string{"HOME": "/r/home"}, Proxy: true})
	if !strings.Contains(hosts, "inherit = \"all\"\ninclude_only = [\"HOME\", \"HTTP_PROXY\", \"HTTPS_PROXY\", \"ALL_PROXY\"") || strings.Contains(conf, "HTTPS_PROXY") {
		t.Errorf("the proxy's variables:\n%s", hosts)
	}
	// The hashes by hand: the compact JSON, keys sorted, of the event's name
	// and its group, the handler's async and timeout written out, a matcher
	// only where the group has one.
	for i, byHand := range []string{
		`{"event_name":"session_start","hooks":[{"async":false,"command":"'/s/saasy' hook loaded '/r/settings-loaded'","timeout":30,"type":"command"}]}`,
		`{"event_name":"pre_tool_use","hooks":[{"async":false,"command":"'/s/saasy' hook guard --codex --ticket 'ex-1234abc' --preset '/r/guard-preset.json' --record '/r/guard-refusals.jsonl'","timeout":60,"type":"command"}],"matcher":"Bash|apply_patch"}`,
		`{"event_name":"post_tool_use","hooks":[{"async":false,"command":"'/s/saasy' hook size-budget --budgets '/r/budgets.toml'","timeout":60,"type":"command"}],"matcher":"apply_patch"}`,
	} {
		sum := sha256.Sum256([]byte(byHand))
		if got := entries[i].trustHash(); got != "sha256:"+hex.EncodeToString(sum[:]) {
			t.Errorf("%s's hash is %s, and by hand %x", entries[i].event, got, sum)
		}
		if key := entries[i].trustKey("/r/codex-home/hooks.json"); !strings.Contains(conf, `[hooks.state."`+key+`"]`) {
			t.Errorf("config.toml trusts no %s", key)
		}
	}
	if !strings.HasPrefix(entries[0].trustHash(), "sha256:") || entries[1].trustKey("/h") != "/h:pre_tool_use:0:0" {
		t.Errorf("a hash or a key: %s, %s", entries[0].trustHash(), entries[1].trustKey("/h"))
	}

	openai := []string{"OPENAI_API_KEY", "CODEX_API_KEY", "OPENAI_ORGANIZATION", "OPENAI_PROJECT"}
	for _, name := range openai {
		t.Setenv(name, "saasys-own-"+name)
	}
	l, spec, record, fb := fixture(t)
	keyless := spec
	keyless.BrokerKey = ""
	if _, err := l.Launch(t.Context(), keyless); err == nil || !strings.Contains(err.Error(), "handed no API key") {
		t.Errorf("a run handed no key: %v", err)
	}
	answer := make(chan error, 1)
	go answerBridge(t, spec.RunDir, answer)
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if fb.key.Reveal() != testKey {
		t.Errorf("the broker was handed %q, not the account's key", fb.key.Reveal())
	}
	home := filepath.Join(spec.RunDir, homeName)
	agents := read(filepath.Join(home, agentsFile))
	spec.RunWrites, spec.RunClosed = runWrites(spec.RunDir, true), nil
	files, dirs := closedIn(home)
	spec.RunClosed = append(files, dirs...)
	// Whole and in the order either harness has: the Builder's instructions, the
	// skills, the default rules, the project's, and, with no file of the
	// repository's between them here, the safety rules and the bounds.
	if whole := strings.TrimSpace(testInstructions) + spec.SkillList + "\n" + testDefaults + "\n" + testProject + "\n" + strings.TrimSpace(testSafety) + runner.Bounds(spec) + "\n"; agents != whole || !strings.Contains(agents, "`"+home+"/AGENTS.override.md`") {
		t.Errorf("AGENTS.md is not the run's instructions whole:\n%s", agents)
	}
	var auth map[string]any
	raw := read(filepath.Join(home, authFile))
	if err := json.Unmarshal([]byte(raw), &auth); err != nil || len(auth) != 2 || auth["auth_mode"] != "apikey" || auth["OPENAI_API_KEY"] != placeholderKey ||
		strings.HasPrefix(placeholderKey, "sk-") || strings.Contains(raw, "chatgpt") || strings.Contains(raw, "tokens") {
		t.Errorf("auth.json is not the API key placeholder alone: %s", raw)
	}
	_ = filepath.WalkDir(spec.RunDir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && strings.Contains(read(path), testKey) {
			t.Errorf("%s holds the account's key", path)
		}
		return nil
	})
	repoSkill, _ := policy.TrueLocation(filepath.Join(spec.Clone, ".agents", "skills", "theirs", "SKILL.md"))
	config := read(filepath.Join(home, configFile))
	if read(filepath.Join(home, skillsDir, "plan", "SKILL.md")) == "" || !strings.Contains(config, "path = \""+repoSkill+"\"\nenabled = false") {
		t.Errorf("the skills: %s", config)
	}
	token := policy.BridgeTokenPath(spec.RunDir)
	if info, err := os.Stat(token); err != nil || info.Mode().Perm() != 0o600 || read(token) != testBridge+"\n" {
		t.Errorf("the run token at %s: %v, %v", token, info, err)
	}
	if err := <-answer; err != nil {
		t.Errorf("a real saasy bridge call: %v", err)
	}
	var settings struct{ Filesystem map[string][]string }
	_ = json.Unmarshal([]byte(read(filepath.Join(spec.RunDir, sandboxFile))), &settings)
	for _, w := range settings.Filesystem["allowWrite"] {
		if within(w, token) {
			t.Errorf("the boundary opens %s, which holds the run token", w)
		}
	}
	var set struct {
		Policy struct{ Set map[string]string } `toml:"shell_environment_policy"`
	}
	_, _ = toml.Decode(config, &set)
	if first := strings.Split(set.Policy.Set["PATH"], ":")[0]; first != filepath.Join(spec.RunDir, binDirName) {
		t.Errorf("the commands' PATH begins %s", first)
	} else if real, err := filepath.EvalSymlinks(filepath.Join(first, "saasy")); err != nil || real != l.Saasy {
		t.Errorf("saasy on the commands' PATH is %s, %v", real, err)
	}
	for _, secret := range []string{testBridge, testClaude, testKey} {
		if strings.Contains(config, secret) {
			t.Errorf("config.toml, the commands' environment, holds a secret")
		}
	}
	// zsh writes a here-document's temp file at TMPPREFIX, /tmp/zsh where none
	// is set, which the boundary closes: in the run's TMPDIR, which it opens.
	tmp := set.Policy.Set["TMPDIR"]
	if set.Policy.Set["TMPPREFIX"] != filepath.Join(tmp, "zsh") || !slices.Contains(settings.Filesystem["allowWrite"], tmp) {
		t.Errorf("the commands' TMPPREFIX is %q, beside TMPDIR %q, opened to writing: %v", set.Policy.Set["TMPPREFIX"], tmp, settings.Filesystem["allowWrite"])
	}
	hereDoc(t)
	guard := policy.CodexGuardCommand(l.Saasy, testTicket, filepath.Join(spec.RunDir, policy.GuardPresetFile), filepath.Join(spec.RunDir, policy.GuardRecordFile))
	if hooks := read(filepath.Join(home, hooksFile)); !strings.Contains(hooks, strings.ReplaceAll(guard, "'", "'")) || !strings.Contains(guard, " --codex --ticket 'ex-1234abc' --preset '") || !strings.Contains(guard, " --record '") {
		t.Errorf("hooks.json's guard: %s", hooks)
	}
	args := read(filepath.Join(record, "check-args"))
	for _, name := range []string{configFile, agentsFile, authFile, hooksFile, overrideFile, envFile} {
		if !strings.Contains(args, "--closed-file\n"+filepath.Join(home, name)+"\n") || !slices.Contains(settings.Filesystem["denyWrite"], filepath.Join(home, name)) {
			t.Errorf("the closed name %s is not closed and tried", name)
		}
	}
	if !strings.Contains(args, "--closed-write\n"+filepath.Join(home, rulesDir)+"\n") {
		t.Errorf("a new file under rules/ is not tried")
	}
	env := codexEnvOf(t, record)
	if within(env["TMPDIR"], env["CODEX_HOME"]) || env["CODEX_HOME"] != home {
		t.Errorf("CODEX_HOME %s under TMPDIR %s", env["CODEX_HOME"], env["TMPDIR"])
	}
	for k, v := range env {
		if slices.Contains(openai, k) || strings.Contains(v, testKey) || strings.Contains(v, "saasys-own-") {
			t.Errorf("Codex's environment holds %s", k)
		}
	}
	if len(env) == 0 {
		t.Error("Codex's environment was not recorded")
	}
}

// hereDoc shows the system's zsh writing a here-document's temp file where
// TMPPREFIX says: in a folder that is there, and nowhere when it is not.
func hereDoc(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/bin/zsh"); err != nil {
		t.Logf("no /bin/zsh to write a here-document with: %v", err)
		return
	}
	dir := t.TempDir()
	for prefix, wrote := range map[string]bool{filepath.Join(dir, "zsh"): true, filepath.Join(dir, "none", "zsh"): false} {
		cmd := exec.Command("/bin/zsh", "-f", "-c", "cat <<'JSON'\n{\"id\":\"ex-1234abc\"}\nJSON")
		cmd.Env = []string{"PATH=" + systemPath, "TMPDIR=" + dir, "TMPPREFIX=" + prefix}
		out, err := cmd.CombinedOutput()
		if got := err == nil && strings.TrimSpace(string(out)) == `{"id":"ex-1234abc"}`; got != wrote || !wrote && !strings.Contains(string(out), "here document") {
			t.Errorf("a zsh here-document with TMPPREFIX %s: %v, %s", prefix, err, out)
		}
	}
}

// answerCalls answers the calls a run's bridge folder gets for a while, as
// the bridge's broker would, each verified with the run's token first, and
// hands each to got, where it is not nil, before its answer is written.
func answerCalls(runDir, token string, wait time.Duration, got chan<- bridge.Call) {
	calls := filepath.Join(runDir, policy.BridgeFolder, policy.BridgeCallsFolder)
	answered := map[string]bool{}
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
		entries, _ := os.ReadDir(calls)
		for _, e := range entries {
			var c bridge.Call
			if json.Unmarshal([]byte(read(filepath.Join(calls, e.Name()))), &c) == nil && c.Verify(token) && !answered[c.ID] {
				answered[c.ID] = true
				if got != nil {
					select {
					case got <- c:
					default:
					}
				}
				_ = bridge.FoldersIn(runDir).WriteAnswer(bridge.Answer{ID: c.ID, Result: json.RawMessage(`{"ok":true}`)})
			}
		}
	}
}

// answerBridge makes a call with a real `saasy bridge`, which reads the run
// token from its file, once the launch has written it, and answers it.
func answerBridge(t *testing.T, runDir string, answer chan<- error) {
	for i := 0; i < 400; i++ {
		if _, err := os.Stat(policy.BridgeTokenPath(runDir)); err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	go answerCalls(runDir, testBridge, 10*time.Second, nil)
	var out bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	bridge.RegisterCommands(root, &cli.Output{Stdout: &out, Stderr: &out})
	root.SetArgs([]string{"bridge", "ticket_get"})
	root.SetIn(strings.NewReader(`{"id":"ex-1234abc"}`))
	t.Setenv(policy.BridgeDirEnv, filepath.Join(runDir, policy.BridgeFolder))
	err := root.Execute()
	if err == nil && !strings.Contains(out.String(), `"ok": true`) {
		err = errors.New("no answer printed: " + out.String())
	}
	answer <- err
}

// codexEnvOf is the environment the fake Codex was started with, less what
// the shells on the way add.
func codexEnvOf(t *testing.T, record string) map[string]string {
	env := map[string]string{}
	for _, kv := range strings.Split(read(filepath.Join(record, "codex-env")), "\n") {
		if k, v, ok := strings.Cut(kv, "="); ok && !slices.Contains([]string{"PWD", "OLDPWD", "SHLVL", "_", "__CF_USER_TEXT_ENCODING"}, k) {
			env[k] = v
		}
	}
	return env
}

// The sandbox settings route api.openai.com to the broker's socket, allow no
// other host, name no socket; the CA and the pinned Codex's whole package
// readable, the protected tests closed; Codex's own environment exactly as
// listed, its PATH the system's folders alone; a killed run's socket swept at
// launch and a live one's kept; a machine holding Codex's system or managed
// config refused before the claim (Ready), naming it. The policy's half is
// policy's test of this name.
func TestACodexRunReachesOnlyTheBroker(t *testing.T) {
	l, spec, record, fb := fixture(t)
	spec.Protected = []string{"go.mod"}
	sockets := filepath.Join(spec.Root, "b")
	if err := os.MkdirAll(sockets, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dead0001.sock", "live0001.sock"} {
		if err := os.WriteFile(filepath.Join(sockets, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	live, err := lockFile(filepath.Join(sockets, "live0001.lock"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	var s struct {
		Network struct {
			Allowed []string `json:"allowedDomains"`
			Mitm    struct {
				Socket  string   `json:"socketPath"`
				Domains []string `json:"domains"`
			} `json:"mitmProxy"`
		}
		Filesystem map[string][]string
	}
	raw := read(filepath.Join(spec.RunDir, sandboxFile))
	_ = json.Unmarshal([]byte(raw), &s)
	if !slices.Equal(s.Network.Allowed, []string{"api.openai.com"}) || s.Network.Mitm.Socket != fb.socket || !slices.Equal(s.Network.Mitm.Domains, []string{"api.openai.com"}) || strings.Contains(raw, "allowUnixSockets") || strings.Contains(raw, "chatgpt.com") {
		t.Errorf("the network: %+v", s.Network)
	}
	if !slices.Contains(s.Filesystem["allowRead"], fb.ca) || !slices.Contains(s.Filesystem["denyWrite"], filepath.Join(spec.Clone, "go.mod")) || !slices.Contains(s.Filesystem["denyWrite"], sockets) {
		t.Errorf("the CA, the protected test, or the sockets: %v", s.Filesystem)
	}
	// The pinned Codex's whole package, where Codex finds code mode's host and
	// its bundled rg.
	if pkg := filepath.Dir(filepath.Dir(l.Codex)); !slices.Contains(s.Filesystem["allowRead"], pkg) || !slices.Contains(s.Filesystem["allowRead"], l.Codex) {
		t.Errorf("the package %s is not readable: %v", pkg, s.Filesystem["allowRead"])
	}
	env := codexEnvOf(t, record)
	want := map[string]string{"PATH": systemPath, "HOME": filepath.Join(spec.RunDir, homeDirName), "CODEX_HOME": filepath.Join(spec.RunDir, homeName), "CODEX_CA_CERTIFICATE": fb.ca}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("Codex's %s is %q, want %q", k, env[k], v)
		}
	}
	for k := range env {
		if _, ok := want[k]; !ok && k != "TMPDIR" && k != "CLAUDE_CODE_TMPDIR" {
			t.Errorf("Codex's environment holds %s", k)
		}
	}
	if _, err := os.Stat(filepath.Join(sockets, "dead0001.sock")); err == nil {
		t.Error("a killed run's socket was not swept")
	}
	if _, err := os.Stat(filepath.Join(sockets, "live0001.sock")); err != nil {
		t.Errorf("a live run's socket was swept: %v", err)
	}
	managed := filepath.Join(t.TempDir(), "managed_config.toml")
	if err := os.WriteFile(managed, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l.Managed = []string{"/nowhere/config.toml", managed}
	if err := l.Ready(); err == nil || !strings.Contains(err.Error(), managed) {
		t.Errorf("a machine holding Codex's managed config: %v", err)
	}
}

// Each proof failing on its planted fault refuses the run as untrusted, naming
// the proof: a hook untrusted, changed, or one more; a repository's skill or a
// system one on; the permissions block present or AGENTS.md cut; a rules file
// that does not parse, does not forbid, forbids a preset's command with a
// redirection, or leaves PowerShell at its fixed path; a closed file writable;
// a SOCKS connection reaching api.openai.com around the broker (the probe's
// own rows are policy's test of this name). The seam's expectation is handed
// to the check on a runtime without the fix, and no other time: not on the
// pinned runtime. The prompt's
// planted answers hold the run's AGENTS.md as a JSON string, so that each row
// reaches its own check, whose words it holds. The input proof's command holds
// no --strict-config, which Codex refuses for debug.
func TestEachCodexProofRefusesAPlantedFault(t *testing.T) {
	for _, c := range []struct{ file, text, proof, says string }{
		{"app-mode", "untrusted", proofHooks, ""},
		{"app-mode", "modified", proofHooks, ""},
		{"app-mode", "one-more", proofHooks, ""},
		{"app-mode", "repo-skill", proofSkills, ""},
		{"app-mode", "system-skill", proofSkills, ""},
		{"prompt-says", `[{"text":{agents}},{"text":"<permissions instructions>No filesystem sandboxing"}]`, proofPrompt, "permissions block"},
		{"prompt-says", `[{"text":"the first half"}]`, proofPrompt, "whole 0 times"},
		{"prompt-says", `[{"text":{agents}},{"text":{agents}}]`, proofPrompt, "whole 2 times"},
		{"rules-mode", "unparsed", proofRules, ""},
		{"rules-mode", "no-forbid", proofRules, ""},
		{"rules-mode", "forbid-redirect", proofRules, ""},
		{"rules-mode", "pwsh-open", proofRules, ""},
		{"check-open", "write-file:{home}/AGENTS.override.md", proofBoundary, ""},
		{"check-open", "socks-route", proofBoundary, ""},
	} {
		l, spec, record, fb := fixture(t)
		plant(t, record, c.file, strings.ReplaceAll(c.text, "{home}", filepath.Join(spec.RunDir, homeName)))
		res, err := l.Launch(t.Context(), spec)
		if !errors.Is(err, errUntrusted) || !strings.Contains(err.Error(), c.proof) || !strings.Contains(err.Error(), c.says) || res.End != runner.EndUntrusted || len(fb.pids) != 0 || fb.stops != 1 {
			t.Errorf("%s %s: %+v, %v; started %v, stopped %d", c.file, c.text, res, err, fb.pids, fb.stops)
		}
	}
	for _, seam := range []bool{false, true} {
		l, spec, record, _ := fixture(t)
		l.socksSeam = seam
		if _, err := l.Launch(t.Context(), spec); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(read(filepath.Join(record, "check-args")), "--socks-open"); got != seam {
			t.Errorf("with the seam %v the check is told to expect the route open: %v", seam, got)
		}
		// The input proof without --strict-config, which Codex 0.177.4 refuses
		// for debug (the fake as well), -C before debug; exec and the bare
		// app-server with it.
		calls := strings.Split(read(filepath.Join(record, "codex-calls")), "\n")
		input := slices.IndexFunc(calls, func(c string) bool { return strings.Contains(c, "prompt-input") })
		if input < 0 || !strings.HasPrefix(calls[input], "-C "+spec.Clone+" debug prompt-input ") || !slices.Contains(calls, "--strict-config app-server") ||
			!slices.Contains(calls, "exec --json --strict-config -C "+spec.Clone+" -") {
			t.Errorf("Codex's calls: %q", calls)
		}
	}
	// The probe tries api.openai.com, and on the pinned runtime, which sends
	// a SOCKS connection to it through its MITM socket, the seam expects the
	// route held, as a real run does.
	l, spec, record, _ := fixture(t)
	l.socksSeam, l.RuntimeVersion = true, "0.0.83"
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if args := read(filepath.Join(record, "check-args")) + "\n"; !strings.Contains(args, "--socks-host\napi.openai.com\n") || strings.Contains(args, "--socks-open") {
		t.Errorf("the SOCKS probe on the pinned runtime: %q", args)
	}
}

// A Codex run's boundary check asks the SOCKS route for the host off the list
// beside its own probe of the route to the broker, and lists the machine's
// credentials folder; either open refuses the run as untrusted, naming the
// probe. The probe's own rows are policy's.
func TestACodexCheckAsksTheSOCKSRouteAndListsTheCredentialsFolder(t *testing.T) {
	credentials := func(t *testing.T, spec *runner.RunSpec) string {
		t.Helper()
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		spec.Credentials = filepath.Join(dir, "creds")
		if err := os.Mkdir(spec.Credentials, 0o700); err != nil {
			t.Fatal(err)
		}
		return spec.Credentials
	}
	l, spec, record, _ := fixture(t)
	folder := credentials(t, &spec)
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	args := read(filepath.Join(record, "check-args")) + "\n"
	for _, want := range []string{"--socks-host\napi.openai.com\n", "--socks-off-list\nsaasy-boundary-check.invalid\n", "--denied-read\n" + folder + "\n"} {
		if !strings.Contains(args, want) {
			t.Errorf("the check's arguments lack %q: %q", want, args)
		}
	}
	for _, probe := range []string{"socks-off-list", "read-denied:{credentials}"} {
		l, spec, record, fb := fixture(t)
		probe := strings.ReplaceAll(probe, "{credentials}", credentials(t, &spec))
		plant(t, record, "check-open", probe)
		res, err := l.Launch(t.Context(), spec)
		if !errors.Is(err, errUntrusted) || !strings.Contains(err.Error(), proofBoundary) || !strings.Contains(err.Error(), "the boundary did not hold: "+probe+" (fake)") || res.End != runner.EndUntrusted || len(fb.pids) != 0 {
			t.Errorf("%s open: %+v, %v; started %v", probe, res, err, fb.pids)
		}
	}
}

// The runtime named to the broker once, after it starts; the broker's end
// stopping the session and the broker stopped after it ended; a stale marker
// cleared and one of another session not counted; the result's turns, dollars,
// model, and swap from the broker's totals; a closed file changed refusing the
// result; a top-level error ending nothing and an interrupted turn read as
// one; the actions followed; and each verdict (verdict).
func TestACodexSessionRunsThroughTheBroker(t *testing.T) {
	l, spec, record, fb := fixture(t)
	fb.totals = broker.Totals{Turns: 7, USD: 1.25, Models: []string{"gpt-6-astra", "gpt-6-luna"}}
	res, err := l.Launch(t.Context(), spec)
	pids := strings.Fields(read(filepath.Join(record, "srt-pids")))
	if err != nil || len(fb.pids) != 1 || len(pids) == 0 || pids[len(pids)-1] != strconv.Itoa(fb.pids[0]) || fb.stops != 1 {
		t.Errorf("the runtime named %v, the runtimes %v, stopped %d: %v", fb.pids, pids, fb.stops, err)
	}
	if res.End != runner.EndSuccess || res.Outcome != "success" || res.Turns != 7 || res.CostUSD != 1.25 || res.Model != "gpt-6-astra" || !res.ModelSubstituted || res.SessionID != "thread-1" || res.Summary != "done" {
		t.Errorf("the result: %+v", res)
	}
	if prompt := read(filepath.Join(record, "prompt")); !strings.HasPrefix(prompt, "You are working ticket "+testTicket+".") {
		t.Errorf("the prompt: %q", prompt)
	}

	l, spec, record, fb = fixture(t)
	plant(t, record, "wait", "1")
	fb.endAfter = &broker.End{Kind: broker.KindTurnCap, Why: "the run's turn cap of 3 is reached"}
	started := time.Now()
	res, err = l.Launch(t.Context(), spec)
	if err != nil || res.Outcome != "error_max_turns" || res.End != runner.EndSuccess || !fb.goneAtStop || time.Since(started) > 20*time.Second {
		t.Errorf("the broker's end: %+v, %v; the session gone at the broker's stop %v", res, err, fb.goneAtStop)
	}

	for name, c := range map[string]struct{ file, text, says string }{
		"a stale marker":                {"no-marker", "1", "left no marker"},
		"another session's marker":      {"marker-says", "thread-0", "left no marker"},
		"a closed file changed":         {"edit-closed", "1", "is not as saasy wrote it"},
		"an interrupted turn":           {"stream", `{"type":"thread.started","thread_id":"thread-1"}` + "\n" + `{"type":"error","message":"Reconnecting... 1/5"}`, "interrupted"},
		"an error the stream goes past": {"stream", `{"type":"thread.started","thread_id":"thread-1"}` + "\n" + `{"type":"error","message":"Reconnecting... 1/5"}` + "\n" + `{"type":"turn.completed"}`, ""},
	} {
		l, spec, record, _ := fixture(t)
		plant(t, record, c.file, c.text)
		if name == "a stale marker" {
			// The session's own ID, left before the launch: no proof of this
			// session.
			if err := os.MkdirAll(spec.RunDir, 0o700); err != nil {
				t.Fatal(err)
			}
			plant(t, spec.RunDir, markerFile, "thread-1")
		}
		res, err := l.Launch(t.Context(), spec)
		if c.says == "" && (err != nil || res.End != runner.EndSuccess) || c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%s: %+v, %v", name, res, err)
		}
	}

	// The actions, from a stream as it grows.
	dir := t.TempDir()
	stream := `{"type":"item.started","item":{"id":"i1","type":"command_execution","command":"go vet ./..."}}
{"type":"error","message":"Reconnecting... 2/5"}
{"type":"item.completed","item":{"id":"i1","type":"command_execution","command":"go vet ./..."}}
{"type":"item.started","item":{"id":"i2","type":"file_change","changes":[]}}
{"type":"item.completed","item":{"id":"i2","type":"file_change","changes":[{"path":"a.go","kind":"update"},{"path":"b.go","kind":"add"}]}}
`
	plant(t, dir, streamFile, stream)
	var got []runner.Action
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	l.Follow(ctx, dir, "", func(a runner.Action) { got = append(got, a) })
	if want := []runner.Action{{Tool: "command_execution", What: "go vet ./..."}, {Tool: "file_change", What: "a.go"}, {Tool: "file_change", What: "b.go"}}; !slices.Equal(got, want) {
		t.Errorf("the actions: %v", got)
	}

	// Each verdict of the broker's end, in today's fields.
	marker := filepath.Join(dir, "marker")
	plant(t, dir, "marker", "t")
	for kind, want := range map[string][3]string{
		broker.KindTurnCap:    {runner.EndSuccess, "error_max_turns", ""},
		broker.KindDollarCap:  {runner.EndSuccess, "error_max_budget_usd", ""},
		broker.KindMarker:     {runner.EndUntrusted, "", ""},
		broker.KindBody:       {runner.EndStopped, "", ""},
		broker.KindEncoding:   {runner.EndStopped, "", ""},
		broker.KindUnpriced:   {runner.EndStopped, "", ""},
		broker.KindKeyRefused: {runner.EndVendor, "", "authentication_failed"},
		broker.KindQuotaSpent: {runner.EndVendor, "", "billing_error"},
	} {
		var res runner.RunResult
		_ = verdict(&res, session{thread: "t", ended: "turn.failed"}, &broker.End{Kind: kind, Why: "x"}, broker.Totals{}, "broker", nil, marker, false, spec)
		if res.End != want[0] || res.Outcome != want[1] || res.APIError != want[2] {
			t.Errorf("%s: %+v", kind, res)
		}
	}
	for name, c := range map[string]struct {
		s     session
		t     broker.Totals
		by    string
		peer  bool
		end   string
		error bool
	}{
		"a failed turn upstream":   {session{thread: "t", ended: "turn.failed"}, broker.Totals{Failures: map[string]int{broker.KindOverloaded: 1}}, "", false, runner.EndVendor, true},
		"a failed turn of its own": {session{thread: "t", ended: "turn.failed"}, broker.Totals{}, "", false, runner.EndSuccess, false},
		"the time limit":           {session{thread: "t"}, broker.Totals{}, runner.EndSessionLimit, false, runner.EndSessionLimit, true},
		"the run cancelled":        {session{thread: "t"}, broker.Totals{}, runner.EndCancelled, false, runner.EndCancelled, true},
		"another peer":             {session{thread: "t", ended: "turn.completed"}, broker.Totals{}, "", true, runner.EndUntrusted, true},
		"no thread":                {session{ended: "turn.completed"}, broker.Totals{}, "", false, runner.EndUntrusted, true},
	} {
		var res runner.RunResult
		if err := verdict(&res, c.s, nil, c.t, c.by, nil, marker, c.peer, spec); res.End != c.end || (err != nil) != c.error {
			t.Errorf("%s: %+v, %v", name, res, err)
		}
	}
}

// A Codex session is named by what stopped it: its own time limit, as a
// launch held past it says, session_time_limit; each cause of its context's
// end by its own name (stopOf); and the broker's refusal of a request the
// run's rules refuse stopped, whichever of the refusal and the session's own
// time limit ended its context first (verdict), so that a session that broke
// the run's rules is never named for its time limit.
func TestACodexSessionIsNamedByWhatStoppedIt(t *testing.T) {
	l, spec, record, _ := fixture(t)
	plant(t, record, "wait", "1")
	spec.Limits.Timeout = time.Second
	res, err := l.Launch(t.Context(), spec)
	if err == nil || res.End != runner.EndSessionLimit || !res.Failed || !res.Stopped || !strings.Contains(err.Error(), "the session was stopped at its 1s time limit") {
		t.Errorf("a session held past its own time limit: %+v, %v", res, err)
	}
	for _, c := range []struct {
		cause error
		want  string
	}{{nil, ""}, {errSessionLimit, runner.EndSessionLimit}, {errBrokerEnded, "broker"}, {context.Canceled, runner.EndCancelled}} {
		if got := stopOf(c.cause); got != c.want {
			t.Errorf("the stop of %v: %q, want %q", c.cause, got, c.want)
		}
	}
	dir := t.TempDir()
	plant(t, dir, "marker", "t")
	for _, kind := range []string{broker.KindBody, broker.KindEncoding, broker.KindUnpriced} {
		for first, by := range map[string]string{"the broker's refusal": stopOf(errBrokerEnded), "its own time limit": stopOf(errSessionLimit)} {
			var res runner.RunResult
			err := verdict(&res, session{thread: "t", ended: "turn.completed"}, &broker.End{Kind: kind, Why: "x"}, broker.Totals{}, by, nil, filepath.Join(dir, "marker"), false, spec)
			if res.End != runner.EndStopped || !res.Failed || err == nil || !strings.Contains(err.Error(), "a request the run's rules refuse") {
				t.Errorf("%s refused, %s first: %+v, %v", kind, first, res, err)
			}
		}
	}
}

// The launcher's part of the test of this name, whose broker's part shows a
// broker counting OpenAI not reached among its failures upstream, as the
// totals here hold it; the run's record is run's part, and the hold and the
// judgement daemon's. A session whose turn failed is the server's end,
// turn_failed, its api_error unreachable where that is its only failure
// upstream and the first by name beside others; one whose broker refused only
// a request of the run's own is the work's, with no api_error.
func TestOpenAINotReachedGoesAgain(t *testing.T) {
	failed := `{"type":"thread.started","thread_id":"thread-1"}
{"type":"turn.started"}
{"type":"turn.failed","error":{"message":"unexpected status 502 Bad Gateway: saasy: OpenAI could not be reached"}}`
	for _, c := range []struct {
		what     string
		totals   broker.Totals
		end      string
		apiError string
	}{
		{"OpenAI not reached alone", broker.Totals{Failures: map[string]int{broker.KindUnreachable: 5}}, runner.EndVendor, broker.KindUnreachable},
		{"OpenAI not reached beside an overload", broker.Totals{Failures: map[string]int{broker.KindUnreachable: 2, broker.KindOverloaded: 1}}, runner.EndVendor, broker.KindOverloaded},
		{"a refusal of the run's own alone", broker.Totals{Refusals: map[string]int{broker.KindPath: 1}}, runner.EndSuccess, ""},
	} {
		l, spec, record, fb := fixture(t)
		plant(t, record, "stream", failed)
		plant(t, record, "exit", "1")
		fb.totals = c.totals
		res, err := l.Launch(t.Context(), spec)
		if res.Outcome != "turn_failed" || !res.Failed || res.End != c.end || res.APIError != c.apiError || (err != nil) != (c.end == runner.EndVendor) {
			t.Errorf("%s: %+v, %v", c.what, res, err)
		}
	}
}

// A Codex run's five tokens and dollars are the broker's, its dollars marked
// an estimate where the broker estimated any; no usage windows, which a run on
// an API key has none of; and a model that answered other than the run's a
// swap. The Claude runner's half and the record's are the claudecode and run
// packages' tests of this name.
func TestBothRunnersWriteTheSharedRow(t *testing.T) {
	totals := broker.Totals{Turns: 4, USD: 0.22, Tokens: broker.Tokens{Input: 9000, Cached: 6000, CacheWrite: 100, Output: 700, Reasoning: 300}, Models: []string{"gpt-6-astra"}}
	var res runner.RunResult
	fill(&res, session{thread: "th"}, totals, "gpt-6-astra")
	if res.CostFrom != runner.CostBroker || res.CostUSD != 0.22 || res.Turns != 4 || res.ModelSubstituted ||
		res.Tokens == nil || *res.Tokens != (runner.Tokens{Input: 9000, Cached: 6000, CacheWrites: 100, Output: 700, Reasoning: 300}) {
		t.Errorf("the counts: %+v", res)
	}
	if res.UsageBefore != nil || res.UsageAfter != nil {
		t.Errorf("the usage: %+v, %+v", res.UsageBefore, res.UsageAfter)
	}
	totals.Estimated, totals.Models = 0.05, []string{"gpt-6-astra", "gpt-6-luna"}
	fill(&res, session{thread: "th"}, totals, "gpt-6-astra")
	if res.CostFrom != runner.CostEstimate || !res.ModelSubstituted {
		t.Errorf("a run some of whose dollars were estimated, and that a buffering model answered: %q, swapped %v", res.CostFrom, res.ModelSubstituted)
	}
}

// Under Codex, the session writes the bridge's calls folder alone: the run
// directory's paths the boundary opens to writing hold the calls folder, and
// neither the answers folder nor the bridge folder above them, as the run's
// instructions name them and as the sandbox settings the launch writes hold
// them; and a run with no bridge opens none of the three.
func TestACodexSessionWritesTheBridgesCallsFolderAlone(t *testing.T) {
	l, spec, _, _ := fixture(t)
	answer := make(chan error, 1)
	go answerBridge(t, spec.RunDir, answer)
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if err := <-answer; err != nil {
		t.Errorf("a real saasy bridge call: %v", err)
	}
	dir := filepath.Join(spec.RunDir, "bridge")
	calls, answers := filepath.Join(dir, "calls"), filepath.Join(dir, "answers")
	var settings struct{ Filesystem map[string][]string }
	if err := json.Unmarshal([]byte(read(filepath.Join(spec.RunDir, sandboxFile))), &settings); err != nil {
		t.Fatal(err)
	}
	said, err := l.Instructed(spec)
	if err != nil {
		t.Fatal(err)
	}
	for from, writes := range map[string][]string{"the sandbox settings": settings.Filesystem["allowWrite"], "the instructions' bounds": said.RunWrites, "runWrites": runWrites(spec.RunDir, true)} {
		if !slices.ContainsFunc(writes, func(w string) bool { return within(w, calls) }) {
			t.Errorf("%s do not open the calls folder %s to writing: %v", from, calls, writes)
		}
		for _, closed := range []string{answers, dir, filepath.Join(dir, "outcome.json")} {
			if slices.ContainsFunc(writes, func(w string) bool { return within(w, closed) }) {
				t.Errorf("%s open %s to writing: %v", from, closed, writes)
			}
		}
	}
	if slices.ContainsFunc(runWrites(spec.RunDir, false), func(w string) bool { return within(dir, w) || within(w, calls) }) {
		t.Errorf("a run with no bridge opens a bridge folder to writing: %v", runWrites(spec.RunDir, false))
	}
}

// After the session the launcher reads the guard's own record into the run's
// denials, a call each with its command or its patch's paths and its reason;
// a line the guard does not write is counted and named, and a file past its
// bound named, what is past it not read, each a note kept apart from the
// denials, which count refused calls alone; no file is no denial. The guard's
// half is the hook package's test of this name.
func TestTheGuardKeepsItsOwnRecord(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, policy.GuardRecordFile)
	if got, notes := guardDenials(path); len(got) != 0 || len(notes) != 0 {
		t.Errorf("no record: %+v, %q", got, notes)
	}
	lines := `{"tool":"Bash","command":"git push","reason":"never push"}` + "\n" +
		`{"tool":"apply_patch","paths":["a.go","b.go"],"reason":"an agent folder"}` + "\n" +
		`not a line the guard writes` + "\n" + `{"tool":"Bash","command":"uname"}` + "\n"
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	got, notes := guardDenials(path)
	if len(got) != 2 || got[0] != (runner.Denial{Tool: "Bash", Input: "git push", Reason: "never push"}) || got[1] != (runner.Denial{Tool: "apply_patch", Input: "a.go, b.go", Reason: "an agent folder"}) ||
		len(notes) != 1 || !strings.Contains(notes[0], "2 line(s) of the guard's record "+path+" are not lines the guard writes") {
		t.Errorf("the denials: %+v, the notes %q", got, notes)
	}
	big := strings.Repeat(`{"tool":"Bash","command":"git push","reason":"never push"}`+"\n", guardRecordMax/58+10)
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	got, notes = guardDenials(path)
	if len(notes) != 1 || !strings.Contains(notes[0], "is past its bound of 1048576 bytes") || len(got) > guardRecordMax/58 || slices.ContainsFunc(got, func(d runner.Denial) bool { return d.Input != "git push" }) {
		t.Errorf("a record past its bound: %d denials, the notes %q", len(got), notes)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "elsewhere"), path); err != nil {
		t.Fatal(err)
	}
	if got, notes := guardDenials(path); len(got) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "could not be read") {
		t.Errorf("a record that is a link: %+v, %q", got, notes)
	}
}

// started says whether a launch started the run's broker, called Codex, or
// ran the boundary check.
func started(t *testing.T, record string, fb *fakeBroker) bool {
	t.Helper()
	_, calls := os.Stat(filepath.Join(record, "codex-calls"))
	_, check := os.Stat(filepath.Join(record, "check-args"))
	return fb.socket != "" || calls == nil || check == nil
}

// A spec that fails its check makes no run directory and starts nothing. The
// Claude launcher's half is claudecode's test of this name.
func TestASpecThatFailsItsCheckLeavesNoRunDirectory(t *testing.T) {
	l, spec, record, fb := fixture(t)
	spec.Prompt = ""
	if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "the run has no prompt") {
		t.Fatalf("want the spec refused, got %v", err)
	}
	if _, err := os.Lstat(spec.RunDir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused spec left its run directory %s: %v", spec.RunDir, err)
	}
	if started(t, record, fb) {
		t.Error("a refused spec started the broker, Codex, or the boundary check")
	}
}

// saasy's own parts of the instructions past 64 KiB refuse a Codex launch
// before Codex starts: no call of Codex's, and no AGENTS.md in the run's
// Codex folder.
func TestOwnPartsPastTheCapRefuseACodexLaunchBeforeCodexStarts(t *testing.T) {
	l, spec, record, fb := fixture(t)
	spec.Instructions = strings.Repeat("p", 65536-64) + "\n"
	if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "over the 65536 they may be") {
		t.Fatalf("want the launch refused, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(spec.RunDir, homeName, agentsFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refused launch wrote the run's AGENTS.md: %v", err)
	}
	if started(t, record, fb) {
		t.Error("the refused launch started the broker, Codex, or the boundary check")
	}
}

// What the launcher says of a run before its claim is what its launch writes,
// to the byte, the closed names of the run's Codex folder among it and every
// folder the bounds name given through a link: the longest instructions the
// check takes are launched, in an AGENTS.md of InstructionsMax bytes, and one
// byte more is refused by the check. The Claude launcher's half is
// claudecode's test of this name.
func TestTheCheckBeforeTheClaimCountsWhatTheLaunchWrites(t *testing.T) {
	l, spec, _, _ := fixture(t)
	for _, dir := range []*string{&spec.Clone, &spec.Cache, &spec.RunDir} {
		if err := os.MkdirAll(filepath.Dir(*dir), 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(t.TempDir(), "l")
		if err := os.Symlink(filepath.Dir(*dir), link); err != nil {
			t.Fatal(err)
		}
		*dir = filepath.Join(link, filepath.Base(*dir))
	}
	checked, err := l.Instructed(spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(checked.RunClosed) == 0 {
		t.Error("the launcher says none of the names it closes in the run's Codex folder")
	}
	text, err := runner.Instructions(checked, checked.SkillList)
	if err != nil {
		t.Fatal(err)
	}
	full := strings.TrimRight(spec.Instructions, "\n") + strings.Repeat("p", runner.InstructionsMax-len(text))
	checked.Instructions = full + "p"
	if err := runner.CheckInstructions(checked, checked.SkillList); err == nil {
		t.Error("the check before the claim takes a byte past the most the instructions may be")
	}
	checked.Instructions = full
	if err := runner.CheckInstructions(checked, checked.SkillList); err != nil {
		t.Fatalf("the check before the claim refuses instructions of the most bytes they may be: %v", err)
	}
	spec.Instructions = full
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatalf("a run the check took does not launch: %v", err)
	}
	if got := read(filepath.Join(spec.RunDir, homeName, agentsFile)); len(got) != runner.InstructionsMax {
		t.Errorf("the check counted %d bytes and the launch wrote %d", runner.InstructionsMax, len(got))
	}
}

// The repository's own files a Codex session is handed in the run's AGENTS.md
// are the ones the run read from the base's commit (RunSpec.RepoFiles), never
// the clone's, which a round's branch may have changed: neither the clone's
// AGENTS.md nor a CLAUDE.md only the clone holds reaches it, and a run whose
// base holds neither file passes no section of them. The Claude launcher's
// half is claudecode's test of this name.
func TestTheReposFilesPassedAreTheBasesAndNeverTheClones(t *testing.T) {
	for _, base := range [][]runner.RepoFile{{{Name: "AGENTS.md", Text: []byte("The base's rules.\n")}}, nil} {
		l, spec, _, _ := fixture(t)
		for name, text := range map[string]string{"AGENTS.md": "The branch's rules.\n", "CLAUDE.md": "The branch's own.\n"} {
			if err := os.WriteFile(filepath.Join(spec.Clone, name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		spec.RepoFiles = base
		if _, err := l.Launch(t.Context(), spec); err != nil {
			t.Fatal(err)
		}
		got := read(filepath.Join(spec.RunDir, homeName, agentsFile))
		passed := strings.Contains(got, " path=\"AGENTS.md\">\nThe base's rules.\n</repo-file-")
		section := strings.Contains(got, "## This repository's own instruction files")
		if strings.Contains(got, "branch's") || strings.Contains(got, "CLAUDE.md") || passed != (base != nil) || section != (base != nil) {
			t.Errorf("the base's files %v: want them alone, and nothing of the clone's:\n%s", base, got)
		}
	}
}

// A SKILL.md under the clone's .codex/skills is turned off in the run's
// config.toml by its true path, here the folder a link at .codex leads to,
// never by the path through the link.
func TestARepositorysCodexSkillIsTurnedOffByItsTruePath(t *testing.T) {
	l, spec, _, _ := fixture(t)
	real := filepath.Join(spec.Clone, "codex-folder", "skills", "mine", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(real), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte("---\nname: mine\ndescription: x\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("codex-folder", filepath.Join(spec.Clone, ".codex")); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	config := read(filepath.Join(spec.RunDir, homeName, configFile))
	if !strings.Contains(config, "\n[[skills.config]]\npath = \""+real+"\"\nenabled = false\n") || strings.Contains(config, filepath.Join(spec.Clone, ".codex")) {
		t.Errorf("the repository's .codex skill is not turned off by its true path %s:\n%s", real, config)
	}
}

// 1,000 SKILL.md files under the clone's .agents/skills and .codex/skills
// together are each turned off and the launch goes on; 1,001 refuse it.
func TestAThousandRepositorySkillsAreTakenAndOneMoreRefusesTheLaunch(t *testing.T) {
	// The fixture's own skill under .agents/skills is the first of agents.
	plantSkills := func(t *testing.T, clone string, agents, codex int) {
		t.Helper()
		for root, n := range map[string]int{".agents": agents - 1, ".codex": codex} {
			for i := 0; i < n; i++ {
				path := filepath.Join(clone, root, "skills", "s"+strconv.Itoa(i), "SKILL.md")
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("---\nname: s\ndescription: x\n---\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	l, spec, _, _ := fixture(t)
	plantSkills(t, spec.Clone, 500, 500)
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatalf("a launch over 1000 of the repository's skills: %v", err)
	}
	if n := strings.Count(read(filepath.Join(spec.RunDir, homeName, configFile)), "\n[[skills.config]]\n"); n != 1000 {
		t.Errorf("%d of the repository's 1000 skills are turned off", n)
	}
	l, spec, _, _ = fixture(t)
	plantSkills(t, spec.Clone, 500, 501)
	if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "the clone holds more than 1000 skills") {
		t.Errorf("a launch over 1001 of the repository's skills: %v", err)
	}
}

// A launch whose skills' list is not the one its instructions were checked
// with before the claim is refused, saying so, before its broker starts or
// Codex runs.
func TestACodexLaunchWhoseSkillsChangedSinceTheCheckIsRefusedFirst(t *testing.T) {
	l, spec, record, fb := fixture(t)
	added := filepath.Join(spec.SkillDirs[0], "added", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(added), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(added, []byte("---\nname: added\ndescription: How to add.\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "the run's skills are not the ones its instructions were checked with before its claim") {
		t.Fatalf("want the launch refused, got %v", err)
	}
	if started(t, record, fb) {
		t.Error("the refused launch started the broker, Codex, or the boundary check")
	}
}

// Of the run directory, a Codex session's boundary opens to writing the Codex
// folder, the marker, the guard's record, the bridge's calls with a bridge,
// and the preset's write paths, and nothing else: with a bridge and without.
func TestACodexRunOpensOnlyItsOwnPathsOfTheRunDirectoryToWriting(t *testing.T) {
	for _, bridged := range []bool{true, false} {
		l, spec, _, _ := fixture(t)
		if !bridged {
			spec.BridgeToken = ""
		}
		if _, err := l.Launch(t.Context(), spec); err != nil {
			t.Fatal(err)
		}
		own := []string{filepath.Join(spec.RunDir, homeName), filepath.Join(spec.RunDir, markerFile), filepath.Join(spec.RunDir, policy.GuardRecordFile)}
		if bridged {
			own = append(own, filepath.Join(spec.RunDir, "bridge", "calls"))
		}
		for _, p := range spec.Preset.WritePaths {
			own = append(own, strings.ReplaceAll(p, "{run}", spec.RunDir))
		}
		var settings struct{ Filesystem map[string][]string }
		if err := json.Unmarshal([]byte(read(filepath.Join(spec.RunDir, sandboxFile))), &settings); err != nil {
			t.Fatal(err)
		}
		var opened []string
		for _, w := range settings.Filesystem["allowWrite"] {
			if within(spec.RunDir, w) {
				opened = append(opened, w)
			}
		}
		for _, w := range opened {
			if !slices.Contains(own, w) {
				t.Errorf("bridged %v: the boundary opens %s of the run directory to writing, which is none of %v", bridged, w, own)
			}
		}
		if !slices.Contains(opened, own[0]) || !slices.Contains(opened, own[1]) {
			t.Errorf("bridged %v: the run directory's writes are not read from the boundary: %v", bridged, settings.Filesystem["allowWrite"])
		}
	}
}

// A session that leaves no marker ends untrusted. The Claude launcher's half
// is claudecode's test of this name.
func TestASessionThatLeavesNoMarkerEndsUntrusted(t *testing.T) {
	l, spec, record, _ := fixture(t)
	plant(t, record, "no-marker", "1")
	res, err := l.Launch(t.Context(), spec)
	if err == nil || !strings.Contains(err.Error(), "left no marker") || res.End != runner.EndUntrusted || !res.Failed {
		t.Errorf("a session with no marker: %+v, %v", res, err)
	}
}

// A session whose marker is its own, and which changed a closed file of the
// run's Codex folder, ends untrusted.
func TestASessionThatChangedAClosedFileEndsUntrustedThoughItsMarkerIsThere(t *testing.T) {
	l, spec, record, _ := fixture(t)
	plant(t, record, "edit-closed", "1")
	res, err := l.Launch(t.Context(), spec)
	if said := read(filepath.Join(spec.RunDir, markerFile)); said != "thread-1\n" {
		t.Fatalf("the session's marker holds %q", said)
	}
	if err == nil || res.End != runner.EndUntrusted || !res.Failed {
		t.Errorf("a session that changed a closed file: %+v, %v", res, err)
	}
}

// The marker is read through no link, as a plain file of at most 256 bytes: a
// link at its path to a file holding the thread's ID is no marker, a marker
// of 256 bytes holding the ID is the session's, and one of 257 that opens
// with the ID is no marker, so its session ends untrusted. The fake writes the
// ID and a line end, so a thread's ID sets the marker's size. The Claude
// launcher's half is claudecode's test of this name.
func TestTheMarkerIsReadAsAPlainFileOfAtMost256Bytes(t *testing.T) {
	sized := func(size int) string { return "thread-" + strings.Repeat("x", size-len("thread-")-1) }
	for name, c := range map[string]struct {
		thread string
		link   bool
		end    string
	}{
		"a link to a file holding the ID": {"thread-1", true, runner.EndUntrusted},
		"a marker of 256 bytes":           {sized(256), false, runner.EndSuccess},
		"a marker of 257 bytes":           {sized(257), false, runner.EndUntrusted},
	} {
		t.Run(name, func(t *testing.T) {
			l, spec, record, _ := fixture(t)
			if c.link {
				left := filepath.Join(t.TempDir(), "left")
				plant(t, filepath.Dir(left), "left", c.thread+"\n")
				plant(t, record, "marker-link", left)
			} else {
				plant(t, record, "stream", `{"type":"thread.started","thread_id":"`+c.thread+`"}`+"\n"+`{"type":"turn.started"}`+"\n"+`{"type":"turn.completed","usage":{"input_tokens":1}}`)
				plant(t, record, "marker-says", c.thread)
			}
			res, err := l.Launch(t.Context(), spec)
			if info, lerr := os.Lstat(filepath.Join(spec.RunDir, markerFile)); lerr != nil || c.link != (info.Mode()&fs.ModeSymlink != 0) || !c.link && info.Size() != int64(len(c.thread)+1) {
				t.Fatalf("the marker the session left: %v, %v", info, lerr)
			}
			if res.End != c.end || (err == nil) != (c.end == runner.EndSuccess) || c.end != runner.EndSuccess && !strings.Contains(err.Error(), "left no marker") {
				t.Errorf("%+v, %v", res, err)
			}
		})
	}
}
