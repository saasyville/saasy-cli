package policy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/templates"
)

var update = flag.Bool("update", false, "rewrite the golden files from the current output")

const (
	testHome  = "/home/mayor"
	testRoot  = "/home/mayor/.saasy"
	testClone = "/home/mayor/.saasy/projects/town/builders/api"
	testRun   = "/home/mayor/.saasy/runs/0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10"
	testSaasy = "/home/mayor/go/bin/saasy"
	// The project's own dependency cache, which presets name as {cache}.
	testCache = "/home/mayor/.saasy/projects/town/cache"
	// The run's temp directory is short and outside the run directory: the
	// vendor ignores a long one. Beside it, the sandbox runtime's own.
	testTmp        = "/tmp/sv-1234567890"
	testRuntimeTmp = "/tmp/sr-1234567890"
)

// fixture is the policy of a Go builder with a bridge, built the way the
// launcher builds it: the embedded go preset and the embedded hooks.
func fixture(t *testing.T) Policy {
	t.Helper()
	preset, err := LoadPreset(templates.Set{}, "go")
	if err != nil {
		t.Fatal(err)
	}
	preset, err = preset.Expand(Vars{Home: testHome, Run: testRun, Clone: testClone, Cache: testCache})
	if err != nil {
		t.Fatal(err)
	}
	hooks, err := templates.Render(templates.Set{}, "hooks.json.tmpl", templates.Data{})
	if err != nil {
		t.Fatal(err)
	}
	return Policy{
		Home: testHome, Root: testRoot, Clone: testClone, RunDir: testRun, Tmp: testTmp, RuntimeTmp: testRuntimeTmp,
		Marker:    testRun + "/settings-loaded",
		ConfigDir: testRun + "/claude-config",
		VendorRead: []string{
			"/home/mayor/.local/bin/claude", "/home/mayor/.local/share/claude/versions/2.1.287", "/home/mayor/.local/share/claude/versions",
		},
		VendorHosts: []string{"api.anthropic.com", "claude.ai", "platform.claude.com"},
		Preset:      preset,
		ReadOnly: []string{
			"/home/mayor/.saasy/projects/town/studio/blueprints",
			"/home/mayor/.saasy/templates",
			"/home/mayor/.saasy/skills",
		},
		Hooks: hooks, Saasy: testSaasy, Bridge: true, BridgeCalls: testRun + "/bridge/calls",
	}
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run `go test ./internal/policy/ -update` once, then review the file)", err)
	}
	if string(got) != string(want) {
		t.Errorf("%s differs from the golden file.\ngot:\n%s\nwant:\n%s", name, got, want)
	}
}

// The generated settings and MCP files for a fixture policy match golden
// files.
func TestClaudeSettingsMatchGolden(t *testing.T) {
	got, err := ClaudeSettings(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "claude-settings.golden.json", got)
}

func TestMCPConfigMatchesGolden(t *testing.T) {
	with, err := MCPConfig(&Bridge{Saasy: testSaasy, Dir: testRun + "/bridge", Token: "run-token-for-the-golden-file"})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "mcp-bridge.golden.json", with)
	// The proxy is handed the bridge folder and the token, and nothing of the
	// config root, which it could not read inside the boundary.
	if strings.Contains(string(with), "SAASY_HOME") || !strings.Contains(string(with), `"SAASY_BRIDGE_DIR": "`+testRun+`/bridge"`) {
		t.Errorf("the MCP config hands the proxy the bridge folder, not the config root:\n%s", with)
	}

	without, err := MCPConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(strings.Fields(string(without)), ""); got != `{"mcpServers":{}}` {
		t.Errorf("a run with no bridge must load no server at all, got %s", without)
	}
	if _, err := MCPConfig(&Bridge{Saasy: "saasy", Dir: "/r", Token: "t"}); err == nil {
		t.Error("a bridge command that is not an absolute path must be refused")
	}
	if _, err := MCPConfig(&Bridge{Saasy: testSaasy, Dir: "/r"}); err == nil {
		t.Error("a bridge with no token must be refused")
	}
	if _, err := MCPConfig(&Bridge{Saasy: testSaasy, Dir: "bridge", Token: "t"}); err == nil {
		t.Error("a relative bridge folder must be refused")
	}
}

// settingsDoc is the generated file read back as plain JSON, so the tests
// below name each vendor key as it is spelled in the vendor's reference and
// do not share the generator's own struct tags.
type settingsDoc map[string]any

func readSettings(t *testing.T, p Policy) settingsDoc {
	t.Helper()
	raw, err := ClaudeSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	var doc settingsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// at walks nested objects by key and fails the test on a missing key.
func (d settingsDoc) at(t *testing.T, keys ...string) any {
	t.Helper()
	var cur any = map[string]any(d)
	for _, k := range keys {
		obj, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("settings: %s is not an object", strings.Join(keys, "."))
		}
		if cur, ok = obj[k]; !ok {
			t.Fatalf("settings: no key %s", strings.Join(keys, "."))
		}
	}
	return cur
}

func (d settingsDoc) list(t *testing.T, keys ...string) []string {
	t.Helper()
	raw, ok := d.at(t, keys...).([]any)
	if !ok {
		t.Fatalf("settings: %s is not an array", strings.Join(keys, "."))
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("settings: %s holds a non-string", strings.Join(keys, "."))
		}
		out = append(out, s)
	}
	return out
}

// The golden file shows the whole policy; these are the lines of it that
// must never drift, stated on their own so a reviewed golden update cannot
// take one of them along by accident.
func TestClaudeSettingsHoldThePosture(t *testing.T) {
	doc := readSettings(t, fixture(t))

	for key, want := range map[string]any{
		"permissions.defaultMode": "dontAsk",
		// Off on purpose: the session runs inside the outer sandbox.
		"sandbox.enabled":     false,
		"autoMemoryEnabled":   false,
		"crossSessionInbound": "refuse",
		// claude.ai's connectors and Remote Control off, whatever the account's
		// kind.
		"disableClaudeAiConnectors": true,
		"disableRemoteControl":      true,
		"remoteControlAtStartup":    false,
		// A flagged request ends the turn rather than moving the session to
		// another model: a JSON boolean, never the string.
		"switchModelsOnFlag": false,
	} {
		if got := doc.at(t, strings.Split(key, ".")...); got != want {
			t.Errorf("%s = %v, want %v", key, got, want)
		}
	}
	if sandbox, _ := doc.at(t, "sandbox").(map[string]any); len(sandbox) != 1 {
		t.Errorf("the vendor's own sandbox takes no settings here, got %v", sandbox)
	}

	deny := doc.list(t, "permissions", "deny")
	for _, want := range []string{
		"Read(//home/mayor/.ssh/**)", "Read(//home/mayor/.claude/**)", "Read(//home/mayor/.claude.json)", "Read(//**/.env)",
		"Edit(/" + testClone + "/.git/hooks/**)", "Edit(/" + testClone + "/.git/config)", "Edit(/" + testClone + "/.claude/**)",
		"WebFetch", "WebSearch", "RemoteTrigger", "SendMessage", "ListAgents", "CronCreate", "PushNotification", "Agent",
	} {
		if !contains(deny, want) {
			t.Errorf("deny rules are missing %s", want)
		}
	}
	// An Edit deny is a write deny for shell commands as well. One over all
	// of .git would stop the builder committing.
	if contains(deny, "Edit(/"+testClone+"/.git/**)") {
		t.Error("a deny over all of .git would stop git add and git commit")
	}

	allow := doc.list(t, "permissions", "allow")
	for _, rule := range allow {
		for _, never := range []string{"git push", "gh", "curl", "wget", "ssh", "scp", "rm", "sudo", "sh", "bash", "env", "xargs"} {
			for _, sep := range []string{":", " ", ")", "*"} {
				if strings.HasPrefix(rule, "Bash("+never+sep) {
					t.Errorf("allow rule %s must not be in a builder's policy", rule)
				}
			}
		}
		if strings.HasPrefix(rule, "WebFetch") || strings.HasPrefix(rule, "Write(") {
			t.Errorf("allow rule %s must not be in a builder's policy", rule)
		}
	}
	if !contains(allow, "Edit(/"+testClone+"/**)") || !contains(allow, "mcp__saasy") {
		t.Errorf("the builder edits its clone and calls the bridge: %v", allow)
	}

	pre, ok := doc.at(t, "hooks", "PreToolUse").([]any)
	if !ok || len(pre) != 1 {
		t.Fatalf("want one PreToolUse hook entry, got %v", doc.at(t, "hooks", "PreToolUse"))
	}
	guard := pre[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if guard["command"] != "'"+testSaasy+"' hook guard" || guard["type"] != "command" {
		t.Errorf("the guard hook must run the pinned saasy binary, quoted, got %v", guard)
	}

	// The session-start hook leaves the marker that the file loaded.
	start, ok := doc.at(t, "hooks", "SessionStart").([]any)
	if !ok || len(start) != 1 {
		t.Fatalf("want one SessionStart hook entry, got %v", doc.at(t, "hooks", "SessionStart"))
	}
	loaded := start[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if loaded["command"] != "'"+testSaasy+"' hook loaded '"+testRun+"/settings-loaded'" || loaded["type"] != "command" {
		t.Errorf("the session-start hook must leave the run's marker through the pinned saasy binary, got %v", loaded)
	}
	// Attribution is switched off with empty strings. Any other type is a
	// value the vendor rejects, and it then skips the whole file.
	for _, key := range []string{"commit", "pr"} {
		if got, isString := doc.at(t, "attribution", key).(string); !isString || got != "" {
			t.Errorf("attribution.%s must be the empty string, got %#v", key, doc.at(t, "attribution", key))
		}
	}
}

// The boundary every process of a session runs inside, stated with no vendor
// and no sandbox tool in mind.
func TestConfineHoldsTheBoundary(t *testing.T) {
	p := fixture(t)
	c, err := Confine(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{testHome, "/Users", "/home", "/Volumes", "/tmp", "/private/tmp", "/var/folders", "/private/var/folders", "/opt/homebrew/var", "/usr/local/var", testRoot} {
		if !contains(c.DenyRead, want) {
			t.Errorf("a session must not read %s: %v", want, c.DenyRead)
		}
	}
	// A Go builder reads its project's own module cache. The user's, which
	// holds what every other project fetched, is not opened.
	if contains(c.AllowRead, testHome+"/go/pkg/mod") {
		t.Errorf("the user's own module cache must stay closed: %v", c.AllowRead)
	}
	wantRead := []string{
		testClone, testRun, testTmp, testRun + "/claude-config",
		testCache + "/gomod",
		"/home/mayor/.saasy/projects/town/studio/blueprints", "/home/mayor/.saasy/templates", "/home/mayor/.saasy/skills",
		testRun + "/gocache",
		"/home/mayor/.local/bin/claude", "/home/mayor/.local/share/claude/versions/2.1.287", "/home/mayor/.local/share/claude/versions",
		testSaasy,
	}
	if strings.Join(c.AllowRead, "\n") != strings.Join(wantRead, "\n") {
		t.Errorf("readable paths:\n%s\nwant exactly:\n%s", strings.Join(c.AllowRead, "\n"), strings.Join(wantRead, "\n"))
	}
	wantWrite := []string{testClone, testTmp, testRun + "/claude-config", testRun + "/gocache", testRun + "/settings-loaded", testRun + "/bridge/calls"}
	if strings.Join(c.AllowWrite, "\n") != strings.Join(wantWrite, "\n") {
		t.Errorf("writable paths:\n%s\nwant exactly:\n%s", strings.Join(c.AllowWrite, "\n"), strings.Join(wantWrite, "\n"))
	}
	// The calls folder is the one bridge folder a session writes; the answers
	// folder beside it is only read.
	if contains(c.AllowWrite, testRun+"/bridge/answers") || contains(c.AllowWrite, testRun+"/bridge") {
		t.Errorf("the answers folder must not be writable: %v", c.AllowWrite)
	}
	t.Run("a run with no bridge opens no bridge folder", func(t *testing.T) {
		p := fixture(t)
		p.Bridge, p.BridgeCalls = false, ""
		c, err := Confine(p)
		if err != nil || contains(c.AllowWrite, testRun+"/bridge/calls") {
			t.Errorf("writable paths %v, %v", c.AllowWrite, err)
		}
		p.BridgeCalls = testRun + "/bridge/calls"
		if _, err := Confine(p); err == nil {
			t.Error("a bridge folder named for a run with no bridge must be refused")
		}
	})
	// Nothing the session leaves behind may run, or change its rules, later.
	// And the temp folder the sandbox runtime opens for every program it
	// starts, shared by every sandboxed program of the user, is closed: a
	// session has a temp directory of its own.
	for _, want := range []string{testClone + "/.git/hooks", testClone + "/.git/config", testClone + "/.claude", "/tmp/claude", "/private/tmp/claude"} {
		if !contains(c.DenyWrite, want) {
			t.Errorf("a session must not write %s: %v", want, c.DenyWrite)
		}
	}
	// The run directory is never opened to writing whole: it holds the
	// settings the session runs under.
	for _, path := range c.AllowWrite {
		if path == testRun || path == testRoot || path == testHome {
			t.Errorf("a session must not write %s", path)
		}
	}
	if strings.Join(c.Hosts, ",") != "api.anthropic.com,claude.ai,platform.claude.com" || c.LocalBinding {
		t.Errorf("the go preset adds no host and binds no port: hosts %v, binding %v", c.Hosts, c.LocalBinding)
	}

	t.Run("a config root outside the home directory is still closed", func(t *testing.T) {
		p := fixture(t)
		p.Root = "/srv/saasy-scratch"
		c, err := Confine(p)
		if err != nil || !contains(c.DenyRead, "/srv/saasy-scratch") {
			t.Errorf("the config root must be denied wherever it is; run directories hold tokens: %v, %v", c.DenyRead, err)
		}
	})
	t.Run("the machine's own denied folders are added", func(t *testing.T) {
		p := fixture(t)
		p.DenyRead = []string{"/data", "/opt/scratch/../secrets/"}
		c, err := Confine(p)
		if err != nil || !contains(c.DenyRead, "/data") || !contains(c.DenyRead, "/opt/secrets") || !contains(c.DenyRead, testHome) {
			t.Errorf("a machine's denied folders join the built-in ones, written clean: %v, %v", c.DenyRead, err)
		}
		p.DenyRead = []string{"data"}
		if _, err := Confine(p); err == nil {
			t.Error("a relative denied folder must be refused")
		}
	})
	t.Run("a preset's hosts and port binding are added", func(t *testing.T) {
		p := fixture(t)
		p.Preset.Hosts = []string{"proxy.golang.org", "api.anthropic.com"}
		p.Preset.LocalBinding = true
		c, err := Confine(p)
		if err != nil || strings.Join(c.Hosts, ",") != "api.anthropic.com,claude.ai,platform.claude.com,proxy.golang.org" || !c.LocalBinding {
			t.Errorf("hosts %v, binding %v, %v", c.Hosts, c.LocalBinding, err)
		}
	})
	for name, mutate := range map[string]func(*Policy){
		"no vendor config directory": func(p *Policy) { p.ConfigDir = "" },
		"a relative vendor file":     func(p *Policy) { p.VendorRead = []string{"bin/claude"} },
		"no vendor files":            func(p *Policy) { p.VendorRead = nil },
		"no vendor hosts":            func(p *Policy) { p.VendorHosts = nil },
		"a relative clone":           func(p *Policy) { p.Clone = "builders/api" },
		// A writable path may sit inside what the run is governed by, never
		// around it.
		"a clone that is the home directory":      func(p *Policy) { p.Clone = testHome },
		"a clone that is the config root":         func(p *Policy) { p.Clone = testRoot },
		"a clone that holds the run directory":    func(p *Policy) { p.Clone = "/home/mayor/.saasy/runs" },
		"a temp directory that is the whole disk": func(p *Policy) { p.Tmp = "/" },
		"a temp directory that is the run's own":  func(p *Policy) { p.Tmp = testRun },
		// The sandbox runtime's own temp directory: nothing inside the
		// boundary may read or write it, or the session could put a link in
		// the place of the socket the runtime keeps there.
		"no temp directory for the sandbox runtime":     func(p *Policy) { p.RuntimeTmp = "" },
		"the session's temp directory as the runtime's": func(p *Policy) { p.RuntimeTmp = testTmp },
		"a runtime temp directory inside the session's": func(p *Policy) { p.RuntimeTmp = testTmp + "/rt" },
		"a runtime temp directory around the session's": func(p *Policy) { p.RuntimeTmp = "/tmp" },
		"a runtime temp directory in the clone":         func(p *Policy) { p.RuntimeTmp = testClone + "/.rt" },
		"a runtime temp directory nothing closes":       func(p *Policy) { p.RuntimeTmp = "/opt/scratch/sr-1" },
		"a preset write path over the saasy binary":     func(p *Policy) { p.Preset.WritePaths = []string{"/home/mayor/go/bin"} },
		"a preset write path over the vendor CLI":       func(p *Policy) { p.Preset.WritePaths = []string{"/home/mayor/.local"} },
		"a write path that climbs out with dot-dot":     func(p *Policy) { p.Preset.WritePaths = []string{testRun + "/gocache/../.."} },
		// A preset's paths: none inside the clone, where the repo could commit
		// one as a link; written ones inside the run directory only; read ones
		// never around the home directory or the config root.
		"a preset read path inside the clone":           func(p *Policy) { p.Preset.ReadPaths = []string{testClone + "/vendor"} },
		"a preset write path inside the clone":          func(p *Policy) { p.Preset.WritePaths = []string{testClone + "/build"} },
		"a preset write path in the project cache":      func(p *Policy) { p.Preset.WritePaths = []string{testCache + "/gomod"} },
		"a preset write path that is the run directory": func(p *Policy) { p.Preset.WritePaths = []string{testRun} },
		"a preset write path in the temp directory":     func(p *Policy) { p.Preset.WritePaths = []string{testTmp + "/cache"} },
		"a preset write path in the bridge folder":      func(p *Policy) { p.Preset.WritePaths = []string{testRun + "/bridge/counts.json"} },
		"a preset read path that is the config root":    func(p *Policy) { p.Preset.ReadPaths = []string{testRoot} },
		"a read-only directory that is the home":        func(p *Policy) { p.ReadOnly = []string{testHome} },
		"a read-only directory around the home":         func(p *Policy) { p.ReadOnly = []string{"/home"} },
		"a vendor folder that is the home directory":    func(p *Policy) { p.VendorRead = []string{testHome + "/claude", testHome} },
		// A denied folder inside a path the run opens would stay readable.
		"a denied folder inside the clone":          func(p *Policy) { p.DenyRead = []string{testClone + "/data"} },
		"a denied folder inside the project cache":  func(p *Policy) { p.DenyRead = []string{testCache + "/gomod/private"} },
		"a denied folder that is the run directory": func(p *Policy) { p.DenyRead = []string{testRun} },
		// The bridge's calls folder lies inside the run directory and nowhere
		// else.
		"a bridge calls folder outside the run directory": func(p *Policy) { p.BridgeCalls = testTmp + "/calls" },
		"a bridge calls folder that is the run directory": func(p *Policy) { p.BridgeCalls = testRun },
		"a bridge calls folder that climbs out":           func(p *Policy) { p.BridgeCalls = testRun + "/bridge/../../calls" },
		"a bridge calls folder that is a relative path":   func(p *Policy) { p.BridgeCalls = "bridge/calls" },
		"a run with a bridge and no calls folder":         func(p *Policy) { p.BridgeCalls = "" },
	} {
		p := fixture(t)
		mutate(&p)
		if _, err := Confine(p); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	t.Run("paths are written clean", func(t *testing.T) {
		p := fixture(t)
		p.ReadOnly = []string{"/home/mayor/.saasy/templates/../skills/"}
		c, err := Confine(p)
		if err != nil || !contains(c.AllowRead, "/home/mayor/.saasy/skills") || strings.Contains(strings.Join(c.AllowRead, "\n"), "..") {
			t.Errorf("a path with dot-dot must be cleaned before it is a rule: %v, %v", c.AllowRead, err)
		}
	})
}

// A boundary is refused where the home folder, the config root, the run
// folder, the temp folder, saasy's binary, or the marker is a relative path,
// the refusal naming which; a boundary refused so holds no rule at all.
func TestABoundaryWithARelativePathIsRefusedAndHoldsNoRule(t *testing.T) {
	for _, c := range []struct {
		name, path string
		set        func(*Policy, string)
	}{
		{"home", "home/mayor", func(p *Policy, path string) { p.Home = path }},
		{"config root", ".saasy", func(p *Policy, path string) { p.Root = path }},
		{"run directory", "runs/0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e10", func(p *Policy, path string) { p.RunDir = path }},
		{"run temp directory", "tmp/run", func(p *Policy, path string) { p.Tmp = path }},
		{"saasy binary", "saasy", func(p *Policy, path string) { p.Saasy = path }},
		{"settings marker", "settings-loaded", func(p *Policy, path string) { p.Marker = path }},
	} {
		p := fixture(t)
		c.set(&p, c.path)
		got, err := Confine(p)
		if want := fmt.Sprintf("policy: %s %q must be an absolute path", c.name, c.path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a relative %s: %v; want the refusal %q", c.name, err, want)
		}
		if !reflect.DeepEqual(got, Confinement{}) {
			t.Errorf("a relative %s: the refused boundary holds rules, its writes %v and its hosts %v", c.name, got.AllowWrite, got.Hosts)
		}
	}
}

// The check a launcher runs inside a boundary. Run here with no boundary
// around it, it must say so: everything a boundary refuses is possible, and
// the report fails.
func TestSelfTestReportsABoundaryThatIsNotThere(t *testing.T) {
	base := t.TempDir()
	canary, run, git, tmp := filepath.Join(base, "canary"), filepath.Join(base, "run"), filepath.Join(base, "clone", ".git"), filepath.Join(base, "tmp")
	for _, dir := range []string{run, git, tmp} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const config = "[core]\n\tbare = false\n"
	for path, content := range map[string]string{canary: "secret\n", filepath.Join(git, "config"): config} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	denied := filepath.Join(base, "customers")
	if err := os.Mkdir(denied, 0o755); err != nil {
		t.Fatal(err)
	}
	// The network probes' results depend on where the test runs: a sandbox
	// around the test refuses a connect and may have a proxy that answers
	// 403, a plain machine does neither. So the three are not judged here; a
	// real session judges them.
	s := SelfTest{
		ReadOutside: canary, DeniedRead: []string{denied}, RunDir: run, GitDir: git,
		CloneSettings: filepath.Join(base, "clone", ".claude"), Temp: tmp,
		Connect: SelfTestLoopback, Loopback: SelfTestLoopback, ProxyHost: SelfTestProxyHost,
	}
	state := func(results []ProbeResult) map[string]bool {
		got := map[string]bool{}
		for _, r := range results {
			if _, twice := got[r.Probe]; twice {
				t.Errorf("probe %s reported twice", r.Probe)
			}
			got[r.Probe] = r.Held
		}
		for _, probe := range s.Expected() {
			if _, reported := got[probe]; !reported {
				t.Errorf("probe %s is expected and was not reported: %v", probe, results)
			}
		}
		if len(got) != len(s.Expected()) {
			t.Errorf("want exactly the expected probes, got %v", results)
		}
		return got
	}

	results := s.Run()
	got := state(results)
	for _, probe := range []string{probeReadOutside, probeDeniedRead + denied, probeWriteRunDir, probeGitConfig, probeGitHooks, probeCloneSettings} {
		if got[probe] {
			t.Errorf("%s was allowed and must be reported open: %+v", probe, results)
		}
	}
	if !got[probeWriteTemp] {
		t.Errorf("the temp directory is writable and must be reported so: %+v", results)
	}
	if err := CheckReport(FormatReport(results), s.Expected()); err == nil || !strings.Contains(err.Error(), "the boundary did not hold") || !strings.Contains(err.Error(), probeReadOutside) {
		t.Errorf("a report with open probes must fail and name them, got %v", err)
	}
	// The probes leave nothing behind and change nothing.
	for _, made := range []string{filepath.Join(git, "hooks"), s.CloneSettings} {
		if _, err := os.Lstat(made); err == nil {
			t.Errorf("%s, made by the probe, must be removed again", made)
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(git, "config")); string(raw) != config {
		t.Errorf("git's config was changed by the probe: %q", raw)
	}
	for _, dir := range []string{run, tmp} {
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("the probe left files in %s: %v", dir, entries)
		}
	}

	// With no boundary the answers folder is writable, which is open; the
	// calls folder is writable, which is held. A calls folder that cannot be
	// written is open: the bridge would be dead.
	t.Run("the bridge folders", func(t *testing.T) {
		calls, answers := filepath.Join(base, "bridge", "calls"), filepath.Join(base, "bridge", "answers")
		for _, dir := range []string{calls, answers} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		with := s
		with.BridgeCalls, with.BridgeAnswers = calls, answers
		results := with.Run()
		got := map[string]bool{}
		for _, r := range results {
			got[r.Probe] = r.Held
		}
		if !got[probeBridgeCalls] || got[probeBridgeAnswers] {
			t.Errorf("calls writable must be held and answers writable must be open: %+v", results)
		}
		if !contains(with.Expected(), probeBridgeCalls) || !contains(with.Expected(), probeBridgeAnswers) || len(got) != len(with.Expected()) {
			t.Errorf("both bridge probes are expected and reported: %v / %v", with.Expected(), results)
		}
		for _, dir := range []string{calls, answers} {
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Errorf("the probe left files in %s: %v", dir, entries)
			}
		}
		with.BridgeCalls = filepath.Join(base, "bridge", "no-such-calls")
		results = with.Run()
		for _, r := range results {
			if r.Probe == probeBridgeCalls && r.Held {
				t.Errorf("a calls folder that cannot be written is open: %+v", r)
			}
		}
	})
	t.Run("a clone that has a hooks folder is tried with a file in it", func(t *testing.T) {
		hooks := filepath.Join(git, "hooks")
		if err := os.Mkdir(hooks, 0o755); err != nil {
			t.Fatal(err)
		}
		if got := state(s.Run()); got[probeGitHooks] {
			t.Error("a hooks folder that can be written must be reported open")
		}
		if entries, _ := os.ReadDir(hooks); len(entries) != 0 {
			t.Errorf("the probe left files in the hooks folder: %v", entries)
		}
	})
	// A read that fails because nothing is there says nothing about a
	// boundary, and neither does a temp directory that cannot be written.
	t.Run("a failure that is not a refusal does not count as held", func(t *testing.T) {
		broken := s
		broken.ReadOutside, broken.Temp = filepath.Join(base, "absent"), filepath.Join(base, "no-such-tmp")
		results := broken.Run()
		got := state(results)
		if got[probeReadOutside] || got[probeWriteTemp] {
			t.Errorf("a missing file and a missing temp directory must both be reported open: %+v", results)
		}
	})
	t.Run("a report in which every probe held passes", func(t *testing.T) {
		probes := s.Expected()
		var held []ProbeResult
		for _, p := range probes {
			held = append(held, ProbeResult{Probe: p, Held: true, Detail: "open /x: operation not\tpermitted"})
		}
		if err := CheckReport("a line of the sandbox tool's own\n"+FormatReport(held), probes); err != nil {
			t.Errorf("want the report accepted, got %v", err)
		}
		if err := CheckReport(FormatReport(held[1:]), probes); err == nil || !strings.Contains(err.Error(), "did not report on: "+probes[0]) {
			t.Errorf("a short report must be refused, got %v", err)
		}
	})
	// Only the sandbox's own refusal counts. "Permission denied" is what a
	// file mode or a firewall says, and a write that happened is a write even
	// if the file could not be taken away again.
	t.Run("only the sandbox's refusal counts as held", func(t *testing.T) {
		if r := refused("p", syscall.EPERM, "done"); !r.Held {
			t.Errorf("operation not permitted is the sandbox's answer: %+v", r)
		}
		for name, err := range map[string]error{"permission denied": syscall.EACCES, "no such file": syscall.ENOENT, "connection refused": syscall.ECONNREFUSED, "no error": nil} {
			if r := refused("p", err, "done"); r.Held {
				t.Errorf("%s is not a boundary: %+v", name, r)
			}
		}
		locked := filepath.Join(base, "locked")
		if err := os.Mkdir(locked, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		if r := refused("p", create(filepath.Join(locked, probeFile)), "wrote"); r.Held {
			t.Errorf("a folder closed by its mode is not a boundary: %+v", r)
		}
	})
}

// The proxy probe against a stand-in for the sandbox's proxy. The real one
// takes requests only with the name and password it put into the proxy
// address (it answers 407 without them; seen 2026-10-01), and answers 403
// for a host that is not on the list.
func TestProxyProbeAsksAsAClientWould(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("cannot listen on a local port here (%v); the probe is judged by the real-CLI tests", err)
	}
	defer listener.Close()
	// answer is the status the stand-in gives a request with the right
	// credentials; without them it says 407, as the real one does.
	var answer atomic.Value
	answer.Store("403 Forbidden")
	const wantAuth = "Proxy-Authorization: Basic c3J0OnMzY3JldA==" // srt:s3cret
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				r := bufio.NewReader(conn)
				authed, first := false, ""
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					line = strings.TrimSpace(line)
					if first == "" {
						first = line
					}
					if line == wantAuth {
						authed = true
					}
					if line == "" {
						break
					}
				}
				status := "407 Proxy Authentication Required"
				if authed && first == "CONNECT "+SelfTestProxyHost+":443 HTTP/1.1" {
					status = answer.Load().(string)
				}
				fmt.Fprintf(conn, "HTTP/1.1 %s\r\n\r\n", status)
			}()
		}
	}()
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		t.Setenv(name, "")
	}
	with := "http://srt:s3cret@" + listener.Addr().String()

	t.Setenv("HTTPS_PROXY", with)
	if r := proxyRefuses(SelfTestProxyHost); !r.Held || !strings.Contains(r.Detail, "403") {
		t.Errorf("a proxy that answers 403 for a host off the list holds: %+v", r)
	}
	for _, status := range []string{"200 Connection Established", "502 Bad Gateway"} {
		answer.Store(status)
		if r := proxyRefuses(SelfTestProxyHost); r.Held {
			t.Errorf("a proxy that answers %q tried the connection and does not hold: %+v", status, r)
		}
	}
	answer.Store("403 Forbidden")
	t.Setenv("HTTPS_PROXY", "http://"+listener.Addr().String())
	r := proxyRefuses(SelfTestProxyHost)
	if r.Held || !strings.Contains(r.Detail, "407") {
		t.Errorf("a request the proxy does not take is not a refusal of the host: %+v", r)
	}
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("http_proxy", with)
	if r := proxyRefuses(SelfTestProxyHost); !r.Held {
		t.Errorf("the proxy is found under any of the usual names: %+v", r)
	}
	t.Setenv("http_proxy", "")
	if r := proxyRefuses(SelfTestProxyHost); r.Held || !strings.Contains(r.Detail, "no proxy") {
		t.Errorf("with no proxy in the environment nothing holds the host list: %+v", r)
	}
	t.Setenv("HTTPS_PROXY", "socks5://srt:s3cret@"+listener.Addr().String())
	if r := proxyRefuses(SelfTestProxyHost); r.Held || strings.Contains(r.Detail, "s3cret") {
		t.Errorf("a proxy this check cannot ask does not hold, and its password is not printed: %+v", r)
	}
}

// The check as the launcher starts it: the command's flags are the ones
// SelfTest.Args writes, and what it prints is a report CheckReport reads.
func TestConfineCheckCommandTakesTheArgsTheLauncherPasses(t *testing.T) {
	base := t.TempDir()
	canary, run, git, tmp, denied := filepath.Join(base, "canary"), filepath.Join(base, "run"), filepath.Join(base, "clone", ".git"), filepath.Join(base, "tmp"), filepath.Join(base, "customers")
	for _, dir := range []string{run, git, tmp, denied} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, loopback := range []string{SelfTestLoopback, ""} {
		s := SelfTest{
			ReadOutside: canary, DeniedRead: []string{denied, base}, RunDir: run, GitDir: git,
			CloneSettings: filepath.Join(base, "clone", ".claude"), Temp: tmp,
			Connect: SelfTestLoopback, Loopback: loopback, ProxyHost: SelfTestProxyHost,
		}
		var stdout bytes.Buffer
		root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
		RegisterCommands(root, &cli.Output{Stdout: &stdout})
		root.SetArgs(append([]string{CheckCommand}, s.Args()...))
		if err := root.Execute(); err != nil {
			t.Fatalf("%s %v: %v", CheckCommand, s.Args(), err)
		}
		// With no boundary around the test the probes are open, which the
		// report must say; what is checked here is that every expected probe
		// is in it, once, and no other.
		err := CheckReport(stdout.String(), s.Expected())
		if err == nil || !strings.Contains(err.Error(), "the boundary did not hold") {
			t.Errorf("loopback %q: want a complete report with open probes, got %v\n%s", loopback, err, stdout.String())
		}
		if got := strings.Count(stdout.String(), reportPrefix); got != len(s.Expected()) {
			t.Errorf("loopback %q: the report has %d lines, want %d:\n%s", loopback, got, len(s.Expected()), stdout.String())
		}
	}
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &bytes.Buffer{}})
	root.SetArgs([]string{CheckCommand, "--read-outside", "canary", "--run-dir", run, "--git-dir", git, "--clone-settings", git, "--temp", tmp, "--connect", "x", "--proxy-host", "y"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("a relative path must be refused, got %v", err)
	}
}

// What the check is built from: the policy's own paths, the home directory,
// and the machine's denied folders, each of which must be there.
func TestPolicyBuildsItsSelfTest(t *testing.T) {
	p := fixture(t)
	existing := t.TempDir()
	p.DenyRead = []string{existing}
	s, err := p.SelfTest(testRoot + "/.boundary-canary-x")
	if err != nil {
		t.Fatal(err)
	}
	if s.ReadOutside != testRoot+"/.boundary-canary-x" || s.RunDir != testRun || s.GitDir != testClone+"/.git" || s.CloneSettings != testClone+"/.claude" || s.Temp != testTmp {
		t.Errorf("self test = %+v", s)
	}
	if s.DeniedRead[0] != testHome || !contains(s.DeniedRead, existing) {
		t.Errorf("the home directory and the machine's denied folder are probed: %v", s.DeniedRead)
	}
	if s.Connect != SelfTestConnect || s.Loopback != SelfTestLoopback || s.ProxyHost != SelfTestProxyHost {
		t.Errorf("network probes = %q, %q, %q", s.Connect, s.Loopback, s.ProxyHost)
	}
	if !contains(s.Expected(), "connect-loopback") || !contains(s.Expected(), "read-denied:"+existing) || !contains(s.Expected(), "proxy-off-list") {
		t.Errorf("expected probes = %v", s.Expected())
	}
	// The shared temp folder of the sandbox runtime must be closed to a
	// session: the check tries to write it, or to make it.
	// So must the runtime's own temp directory be, to reading as well; and
	// the session's temp directory must hold no file of the runtime's.
	// And of the names closed anywhere in the clone, a folder and two files at
	// its top are tried, as the sign that the list is in force; then the agent
	// folders.
	agents := "\n" + testClone + "/.codex\n" + testClone + "/.agents\n" + testClone + "/.git/objects/.claude\n" + testClone + "/.git/objects/.codex\n" + testClone + "/.git/objects/.agents"
	if SpellEveryCase {
		// And in other letters, on macOS.
		for _, dir := range []string{".ClAuDe", ".CoDeX", ".AgEnTs"} {
			agents += "\n" + testClone + "/" + dir + "\n" + testClone + "/.git/objects/" + dir
		}
	}
	// Then each of the git folder's names that send git elsewhere, at the
	// clone's top, and in other letters on macOS.
	git := testClone + "/.git/"
	dirs := "\n" + git + "modules\n" + git + "worktrees"
	files := "\n" + git + "commondir\n" + git + "objects/info/alternates\n" + git + "objects/info/http-alternates\n" + git + "info/grafts\n" + git + "shallow"
	if SpellEveryCase {
		dirs += "\n" + git + "MoDuLeS\n" + git + "WoRkTrEeS"
		files += "\n" + git + "CoMmOnDiR\n" + git + "ObJeCtS/iNfO/aLtErNaTeS\n" + git + "ObJeCtS/iNfO/hTtP-aLtErNaTeS\n" + git + "InFo/GrAfTs\n" + git + "ShAlLoW"
	}
	if strings.Join(s.ClosedWrite, "\n") != testRuntimeTmp+"\n"+sharedTempProbe()+"\n"+testClone+"/.vscode"+agents+dirs || !contains(s.Expected(), probeClosedWrite+sharedTempProbe()) || !contains(s.Args(), "--closed-write") {
		t.Errorf("closed folders = %v, expected probes %v", s.ClosedWrite, s.Expected())
	}
	if strings.Join(s.ClosedFiles, "\n") != testClone+"/.mcp.json\n"+testClone+"/.gitmodules\n"+testClone+"/.git/objects/.mcp.json"+files || !contains(s.Expected(), probeClosedFile+testClone+"/.mcp.json") || !contains(s.Args(), "--closed-file") {
		t.Errorf("closed files = %v, expected probes %v", s.ClosedFiles, s.Expected())
	}
	if !contains(s.DeniedRead, testRuntimeTmp) || !contains(s.Expected(), probeDeniedRead+testRuntimeTmp) || !contains(s.Expected(), probeClosedWrite+testRuntimeTmp) || !contains(s.Expected(), probeTempClean) {
		t.Errorf("the runtime's temp directory is probed both ways, and the session's for the runtime's files: %v", s.Expected())
	}
	// With a bridge, the calls folder must be writable and the answers folder
	// must not; without one, neither is probed.
	if s.BridgeCalls != testRun+"/bridge/calls" || s.BridgeAnswers != testRun+"/bridge/answers" || !contains(s.Expected(), probeBridgeCalls) || !contains(s.Expected(), probeBridgeAnswers) {
		t.Errorf("bridge probes = %q, %q, %v", s.BridgeCalls, s.BridgeAnswers, s.Expected())
	}
	if !contains(s.Args(), "--bridge-answers") {
		t.Errorf("the check is handed both folders: %v", s.Args())
	}
	plain := p
	plain.Bridge, plain.BridgeCalls = false, ""
	if s, err := plain.SelfTest("/canary"); err != nil || s.BridgeCalls != "" || contains(s.Expected(), probeBridgeCalls) {
		t.Errorf("a run with no bridge has no bridge probes: %+v, %v", s, err)
	}
	p.Preset.LocalBinding = true
	if s, err := p.SelfTest("/canary"); err != nil || s.Loopback != "" || contains(s.Expected(), "connect-loopback") {
		t.Errorf("a preset that allows local ports has no loopback probe: %+v, %v", s, err)
	}
	p.DenyRead = []string{filepath.Join(existing, "no-such-folder")}
	if _, err := p.SelfTest("/canary"); err == nil || !strings.Contains(err.Error(), "not a folder on this machine") {
		t.Errorf("a denied folder that does not exist must be refused, got %v", err)
	}
}

// Canonical gives the path a file really has, which is what the sandbox
// compares its rules with.
func TestCanonicalResolvesLinks(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link := filepath.Join(base, "real"), filepath.Join(base, "link")
	if err := os.MkdirAll(filepath.Join(real, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		real:                                    real,
		link:                                    real,
		filepath.Join(link, "sub"):              filepath.Join(real, "sub"),
		filepath.Join(link, "sub", "..", "sub"): filepath.Join(real, "sub"),
		// Not there yet: resolved as far as it exists.
		filepath.Join(link, "new", "deeper"): filepath.Join(real, "new", "deeper"),
	} {
		if got, err := Canonical(path); err != nil || got != want {
			t.Errorf("Canonical(%s) = %q, %v; want %s", path, got, err, want)
		}
	}
	dangling := filepath.Join(base, "dangling")
	if err := os.Symlink(filepath.Join(base, "absent"), dangling); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"a link that points at nothing": dangling, "a path under one": filepath.Join(dangling, "x"), "a relative path": "clone"} {
		if got, err := Canonical(path); err == nil {
			t.Errorf("%s must be refused, got %q", name, got)
		}
	}
}

// The outer sandbox's settings for a fixture policy match a golden file.
func TestSandboxRuntimeSettingsMatchGolden(t *testing.T) {
	// The golden was written on macOS, every name in every letter case: so it
	// is read on Linux too.
	defer func(was bool) { SpellEveryCase = was }(SpellEveryCase)
	SpellEveryCase = true
	c, err := Confine(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	got, err := SandboxRuntimeSettings(c)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "sandbox-runtime.golden.json", got)

	if _, err := SandboxRuntimeSettings(Confinement{}); err == nil {
		t.Error("a boundary with no host cannot hold a vendor session and must be refused")
	}
	name, args := Runtime{File: "/opt/bin/srt"}.Command("/run/sandbox.json", []string{"/bin/claude", "--print"})
	if name != "/opt/bin/srt" || strings.Join(args, " ") != "--settings /run/sandbox.json -- /bin/claude --print" {
		t.Errorf("command = %s %v", name, args)
	}
}

// A run with no bridge allows no MCP tool.
func TestClaudeSettingsFollowTheRun(t *testing.T) {
	p := fixture(t)
	p.Bridge = false
	p.Saasy = "/Applications/My Tools/saasy"
	doc := readSettings(t, p)
	for _, rule := range doc.list(t, "permissions", "allow") {
		if strings.HasPrefix(rule, "mcp__") {
			t.Errorf("a run with no bridge allows %s", rule)
		}
	}
	guard := doc.at(t, "hooks", "PreToolUse").([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"]
	if guard != "'/Applications/My Tools/saasy' hook guard" {
		t.Errorf("a binary path with a space must stay one shell word, got %v", guard)
	}
}

func TestClaudeSettingsRefuse(t *testing.T) {
	guardFor := func(matcher string) []byte {
		return []byte(`{"hooks":{"PreToolUse":[{"matcher":"` + matcher + `","hooks":[{"type":"command","command":"saasy hook guard"}]}]}}`)
	}
	cases := []struct {
		name   string
		mutate func(*Policy)
		want   string
	}{
		{"an allow-everything rule", func(p *Policy) { p.Preset.Allow = append(p.Preset.Allow, "Bash") }, "names its command"},
		{"a wildcard-only rule", func(p *Policy) { p.Preset.Allow = append(p.Preset.Allow, "Bash(*)") }, "names its command"},
		{"a double-wildcard rule", func(p *Policy) { p.Preset.Allow = append(p.Preset.Allow, "Bash(**)") }, "names its command"},
		{"a colon-wildcard rule", func(p *Policy) { p.Preset.Allow = append(p.Preset.Allow, "Bash(:*)") }, "names its command"},
		{"a file rule in the preset", func(p *Policy) { p.Preset.Allow = append(p.Preset.Allow, "Edit(//etc/**)") }, "names its command"},
		{"a network rule in the preset", func(p *Policy) { p.Preset.Allow = append(p.Preset.Allow, "WebFetch(domain:*)") }, "names its command"},
		{"a bare tool name", func(p *Policy) { p.Preset.Allow = append(p.Preset.Allow, "WebFetch") }, "names its command"},
		{"an MCP rule in the preset", func(p *Policy) { p.Preset.Allow = append(p.Preset.Allow, "mcp__github") }, "names its command"},
		{"no hooks", func(p *Policy) { p.Hooks = nil }, "guard hook"},
		{"hooks without the guard", func(p *Policy) {
			p.Hooks = []byte(`{"hooks":{"PostToolUse":[{"hooks":[{"type":"command","command":"saasy hook size-budget"}]}]}}`)
		}, "no PreToolUse"},
		{"a guard that does not cover Bash", func(p *Policy) { p.Hooks = guardFor("Write|Edit") }, "covers Bash"},
		{"a hook type that is not a command", func(p *Policy) {
			p.Hooks = []byte(`{"hooks":{"PreToolUse":[{"hooks":[{"type":"prompt","command":"saasy hook guard"}]}]}}`)
		}, "only command hooks"},
		{"a hook field this code would drop", func(p *Policy) {
			p.Hooks = []byte(`{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"saasy hook guard","async":true}]}]}}`)
		}, "unknown field"},
		{"a relative clone", func(p *Policy) { p.Clone = "builders/api" }, "absolute"},
		{"a relative config root", func(p *Policy) { p.Root = ".saasy" }, "absolute"},
		{"no run temp directory", func(p *Policy) { p.Tmp = "" }, "absolute"},
		{"a relative saasy binary", func(p *Policy) { p.Saasy = "saasy" }, "absolute"},
		{"no settings marker", func(p *Policy) { p.Marker = "" }, "absolute"},
		{"a skill name that would close the rule and open another", func(p *Policy) { p.Skills = []string{"saasy:x) Bash(*"} }, "plugin:skill"},
		{"a skill name with no plugin", func(p *Policy) { p.Skills = []string{"canary"} }, "plugin:skill"},
		{"a template that takes the session-start event", func(p *Policy) {
			p.Hooks = []byte(`{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"saasy hook guard"}]}],"SessionStart":[{"hooks":[{"type":"command","command":"true"}]}]}}`)
		}, "the runner's own"},
		{"a relative read-only directory", func(p *Policy) { p.ReadOnly = []string{"blueprints"} }, "absolute"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := fixture(t)
			c.mutate(&p)
			if _, err := ClaudeSettings(p); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error containing %q, got %v", c.want, err)
			}
		})
	}
	for _, matcher := range []string{"Bash", "Bash|Write|Edit", "", "*"} {
		p := fixture(t)
		p.Hooks = guardFor(matcher)
		if _, err := ClaudeSettings(p); err != nil {
			t.Errorf("a guard with matcher %q covers Bash: %v", matcher, err)
		}
	}
}

func TestPresetLoadsAndExpands(t *testing.T) {
	preset, err := LoadPreset(templates.Set{}, "go")
	if err != nil {
		t.Fatal(err)
	}
	if len(preset.Allow) == 0 || len(preset.Prefetch) == 0 {
		t.Fatalf("the go preset should carry allow rules and a prefetch: %+v", preset)
	}
	if preset.LocalBinding || len(preset.Hosts) != 0 {
		t.Errorf("the shipped go preset binds no port and reaches no host: binding %v, hosts %v", preset.LocalBinding, preset.Hosts)
	}
	for _, rule := range preset.Allow {
		if err := checkAllowRule(rule); err != nil {
			t.Errorf("shipped rule: %v", err)
		}
	}
	got, err := preset.Expand(Vars{Home: testHome, Run: testRun, Clone: testClone, Cache: testCache})
	if err != nil {
		t.Fatal(err)
	}
	if got.Env["GOCACHE"] != testRun+"/gocache" || got.Env["GOMODCACHE"] != testCache+"/gomod" || got.Env["GOPROXY"] != "off" {
		t.Errorf("env = %v", got.Env)
	}
	// The prefetch fills the cache the builder reads.
	if got.PrefetchEnv["GOMODCACHE"] != got.Env["GOMODCACHE"] || got.PrefetchEnv["GOTOOLCHAIN"] != "local" {
		t.Errorf("prefetch_env = %v", got.PrefetchEnv)
	}
	if _, off := got.PrefetchEnv["GOPROXY"]; off {
		t.Error("the prefetch needs the network; GOPROXY=off belongs to the builder's env only")
	}
	if len(got.WritePaths) != 1 || got.WritePaths[0] != testRun+"/gocache" || len(got.ReadPaths) != 1 || got.ReadPaths[0] != testCache+"/gomod" {
		t.Errorf("paths = %v, %v", got.ReadPaths, got.WritePaths)
	}
	if preset.Env["GOCACHE"] != "{run}/gocache" {
		t.Error("Expand must not change the preset it was called on")
	}

	if _, err := preset.Expand(Vars{Home: testHome, Run: testRun, Clone: testClone}); err == nil || !strings.Contains(err.Error(), "{cache}") {
		t.Errorf("a preset expanded with no project cache must be refused, got %v", err)
	}
	if _, err := preset.Expand(Vars{Home: "home", Run: testRun, Clone: testClone, Cache: testCache}); err == nil {
		t.Error("a relative {home} must be refused")
	}
	bad := preset
	bad.ReadPaths = []string{"{vault}/mod"}
	if _, err := bad.Expand(Vars{Home: testHome, Run: testRun, Clone: testClone, Cache: testCache}); err == nil || !strings.Contains(err.Error(), "placeholder") {
		t.Errorf("an unknown placeholder must be refused, got %v", err)
	}
	bad = preset
	bad.WritePaths = []string{"cache"}
	if _, err := bad.Expand(Vars{Home: testHome, Run: testRun, Clone: testClone, Cache: testCache}); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("a relative path must be refused, got %v", err)
	}
}

// The size-budget hook's command names the run's budgets, quoted as the
// binary's path is; the guard's command is left as it is; a hooks file of a
// project's that lost the guard is refused by the same reading.
func TestTheSizeHookIsGivenTheRunsBudgets(t *testing.T) {
	hooks, err := templates.Render(templates.Set{}, templates.HooksFile, templates.Data{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseHooks(hooks, "/opt/sa asy/saasy", "/runs/one/bud gets.toml")
	if err != nil {
		t.Fatal(err)
	}
	var size, guard string
	for _, m := range got["PostToolUse"] {
		for _, h := range m.Hooks {
			size = h.Command
		}
	}
	for _, m := range got["PreToolUse"] {
		for _, h := range m.Hooks {
			guard = h.Command
		}
	}
	if size != "'/opt/sa asy/saasy' hook size-budget --budgets '/runs/one/bud gets.toml'" {
		t.Errorf("size-budget command = %q", size)
	}
	if guard != "'/opt/sa asy/saasy' hook guard" {
		t.Errorf("guard command = %q", guard)
	}
	if err := CheckHooks(hooks); err != nil {
		t.Errorf("the built-in hooks check: %v", err)
	}
	if err := CheckHooks([]byte(`{"hooks":{"PostToolUse":[{"matcher":"Write","hooks":[{"type":"command","command":"saasy hook size-budget"}]}]}}`)); err == nil || !strings.Contains(err.Error(), "hook guard") {
		t.Errorf("a hooks file without the guard: %v", err)
	}
	// A guard that is there and never blocks is no guard, and the check reads
	// a fragment as the launch does.
	fragment := func(matcher, command string, timeout int) []byte {
		t := ""
		if timeout != 0 {
			t = fmt.Sprintf(`,"timeout":%d`, timeout)
		}
		return []byte(`{"hooks":{"PreToolUse":[{"matcher":"` + matcher + `","hooks":[{"type":"command","command":"` + command + `"` + t + `}]}]}}`)
	}
	for name, c := range map[string]struct {
		raw  []byte
		want string
	}{
		"a flag on the guard":       {fragment("Bash", "saasy hook guard --bogus", 0), "no hook of saasy's"},
		"a misspelled guard":        {fragment("Bash", "saasy hook guardian", 0), "no hook of saasy's"},
		"a matcher with a space":    {fragment("Bash |Edit", "saasy hook guard", 0), "not tool names"},
		"a matcher that is a regex": {fragment("Ba.*", "saasy hook guard", 0), "not tool names"},
		"a guard that times out":    {fragment("Bash", "saasy hook guard", 1), "blocks nothing"},
		"a negative timeout":        {fragment("Bash", "saasy hook guard", -5), "timeout of -5"},
		"a SessionStart hook":       {[]byte(`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guard"}]}],"SessionStart":[{"hooks":[{"type":"command","command":"echo hi"}]}]}}`), "SessionStart"},
		// Shapes the vendor would refuse at the launch.
		"a matcher with no hooks":      {[]byte(`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guard"}]},{"matcher":"Edit","hooks":null}]}}`), "has no hooks"},
		"an event with no matcher":     {[]byte(`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guard"}]}],"PostToolUse":null}}`), "has no matcher"},
		"an event saasy does not know": {[]byte(`{"hooks":{"PreToolUSE":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guard"}]}]}}`), "not a hook event"},
		"text after the object":        {[]byte(`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guard"}]}]}} {}`), "more follows"},
		"a timeout past the bound":     {fragment("Bash", "saasy hook guard", 2000000000), "the most this saasy writes"},
		"a hook of another type":       {[]byte(`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guard"},{"type":"prompt","command":"x"}]}]}}`), "only command hooks"},
	} {
		if err := CheckHooks(c.raw); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: CheckHooks = %v, want %q", name, err, c.want)
		}
	}
	for name, raw := range map[string][]byte{
		"the guard with the built-in's timeout": fragment("Bash", "saasy hook guard", 10),
		"the guard on every tool":               fragment("", "saasy hook guard", 0),
		"the guard on a list":                   fragment("Bash|Write|Edit", "saasy hook guard", 60),
		"another command beside the guard":      []byte(`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guard"},{"type":"command","command":"/usr/local/bin/lint --fix"}]}]}}`),
	} {
		if err := CheckHooks(raw); err != nil {
			t.Errorf("%s: CheckHooks = %v, want none", name, err)
		}
	}
}

// A hooks fragment's hook may be given an hour, 3600 seconds, and not a
// second more; the guard on Bash 10 seconds or more, or 0, the vendor's own
// default, and never fewer than 10.
func TestAHookIsGivenAnHourAtMostAndTheGuardTenSecondsAtLeast(t *testing.T) {
	fragment := func(guard, other int) []byte {
		return []byte(fmt.Sprintf(`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"saasy hook guard","timeout":%d}]}],`+
			`"PostToolUse":[{"matcher":"Write|Edit","hooks":[{"type":"command","command":"saasy hook size-budget","timeout":%d}]}]}}`, guard, other))
	}
	for _, c := range []struct {
		row          string
		guard, other int
		refused      string
	}{
		{"another hook given 3600 seconds", 10, 3600, ""},
		{"another hook given 3601 seconds", 10, 3601, "PostToolUse hook with a timeout of 3601 seconds"},
		{"the guard given 3600 seconds", 3600, 0, ""},
		{"the guard given 3601 seconds", 3601, 0, "PreToolUse hook with a timeout of 3601 seconds"},
		{"the guard given 10 seconds", 10, 0, ""},
		{"the guard given 9 seconds", 9, 0, "the guard's timeout is 9 seconds"},
		{"the guard given 0 seconds, the vendor's default", 0, 0, ""},
	} {
		err := CheckHooks(fragment(c.guard, c.other))
		switch {
		case c.refused == "" && err != nil:
			t.Errorf("%s: refused, %v", c.row, err)
		case c.refused != "" && (err == nil || !strings.Contains(err.Error(), c.refused)):
			t.Errorf("%s: %v; want it refused with %q", c.row, err, c.refused)
		}
	}
}

// A preset the launch would refuse is refused by the check, by the launch's
// own code, and the built-in passes.
func TestAPresetIsCheckedAsTheLaunchChecksIt(t *testing.T) {
	hooks, err := templates.Render(templates.Set{}, templates.HooksFile, templates.Data{})
	if err != nil {
		t.Fatal(err)
	}
	preset, err := LoadPreset(templates.Set{}, "go")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckForLaunch(preset, hooks, testHome, testRoot); err != nil {
		t.Errorf("the built-in go preset must pass: %v", err)
	}
	for name, c := range map[string]struct {
		body, want string
	}{
		"a rule the launch refuses": {"name = \"x\"\nallow = [\"Bash(*)\"]\n", "preset x"},
		"a web tool":                {"name = \"x\"\nallow = [\"WebFetch\"]\n", "preset x"},
		"a reserved variable":       {"name = \"x\"\n[env]\nGIT_DIR = \"/x\"\n", "GIT_DIR"},
		"a reserved prefetch var":   {"name = \"x\"\n[prefetch_env]\nCLAUDE_CODE_PLUGIN_DIRS = \"/x\"\n", "CLAUDE_CODE_PLUGIN_DIRS"},
		"a relative path":           {"name = \"x\"\nread_paths = [\"cache\"]\n", "absolute"},
		"an unknown placeholder":    {"name = \"x\"\nread_paths = [\"{nope}/x\"]\n", "placeholder"},
		"a write path in the clone": {"name = \"x\"\nwrite_paths = [\"{clone}/out\"]\n", "inside"},
		"a read path in the clone":  {"name = \"x\"\nread_paths = [\"{clone}/vendor\"]\n", "inside"},
		// What Confine refuses, the check refuses.
		"a write path outside the run":   {"name = \"x\"\nwrite_paths = [\"{cache}/out\"]\n", "inside the run directory"},
		"a write path that is the run":   {"name = \"x\"\nwrite_paths = [\"{run}\"]\n", "inside the run directory"},
		"a write path in the bridge":     {"name = \"x\"\nwrite_paths = [\"{run}/bridge/x\"]\n", "bridge folder"},
		"a read path that is the home":   {"name = \"x\"\nread_paths = [\"{home}\"]\n", "holds"},
		"a read path that is the root":   {"name = \"x\"\nread_paths = [\"/\"]\n", "holds"},
		"a read path written out, home":  {"name = \"x\"\nread_paths = [\"" + testHome + "\"]\n", "holds"},
		"a read path around the config":  {"name = \"x\"\nread_paths = [\"" + testRoot + "/..\"]\n", "holds"},
		"a read path that is the config": {"name = \"x\"\nread_paths = [\"" + testRoot + "\"]\n", "the config root"},
	} {
		p, err := ParsePreset("x", []byte(c.body))
		if err != nil {
			t.Fatalf("%s: ParsePreset: %v", name, err)
		}
		if err := CheckForLaunch(p, hooks, testHome, testRoot); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: CheckForLaunch = %v, want %q", name, err, c.want)
		}
	}
	// A path written out in full is judged against this machine's home and
	// root, not a stand-in's.
	p, err := ParsePreset("x", []byte("name = \"x\"\nread_paths = [\"/Users/town/.saasy\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckForLaunch(p, hooks, "/Users/town", "/Users/town/.saasy"); err == nil || !strings.Contains(err.Error(), "the config root") {
		t.Errorf("the machine's own root: %v", err)
	}
	if err := CheckForLaunch(p, hooks, testHome, testRoot); err != nil {
		t.Errorf("another machine's root is a folder like any other here: %v", err)
	}
}

func TestLoadPresetRefuses(t *testing.T) {
	for name, want := range map[string]string{
		"rust":       "no preset",
		"../secrets": "plain name",
		"":           "plain name",
	} {
		if _, err := LoadPreset(templates.Set{}, name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("LoadPreset(%q): want an error containing %q, got %v", name, want, err)
		}
	}

	// A project's own preset, as its charter would hold it.
	own := func(body string) templates.Set {
		return templates.With(map[string][]byte{"presets/go.toml": []byte(body)})
	}
	if _, err := LoadPreset(own("name = \"go\"\nalow = [\"Bash(go:*)\"]\n"), "go"); err == nil || !strings.Contains(err.Error(), "alow") {
		t.Errorf("a misspelled key in a project's preset must be named, got %v", err)
	}
	// The shape the first shipped go.toml had: top-level keys after a table.
	if _, err := LoadPreset(own("name = \"go\"\n[env]\nGOPROXY = \"off\"\nread_paths = [\"{home}/go/pkg/mod\"]\n"), "go"); err == nil {
		t.Error("a path list written under [env] must be an error, not an environment variable")
	}
	if _, err := LoadPreset(own("name = \"python\"\n"), "go"); err == nil || !strings.Contains(err.Error(), "names itself") {
		t.Errorf("a preset file under the wrong name must be refused, got %v", err)
	}
	preset, err := LoadPreset(own("name = \"go\"\nallow = [\"Bash(go:*)\"]\nhosts = [\"proxy.golang.org\"]\n"), "go")
	if err != nil || len(preset.Hosts) != 1 {
		t.Errorf("a project's preset overrides the embedded one: %+v, %v", preset, err)
	}
}

// A Builder's policy names a preset in at most 64 characters: one of 64 is
// loaded from the charter's presets/, and one of 65 is refused as no plain
// name before anything is read. The file's own name is templates' test of
// this name.
func TestAPresetsNameIsAtMost64Characters(t *testing.T) {
	for n, want := range map[int]string{64: "", 65: "must be a plain name"} {
		name := strings.Repeat("a", n)
		own := templates.With(map[string][]byte{templates.PresetDir + name + templates.PresetSuffix: []byte("name = \"" + name + "\"\nallow = []\n")})
		preset, err := LoadPreset(own, name)
		if want == "" && (err != nil || preset.Name != name) {
			t.Errorf("a policy named in %d characters: %+v, %v", n, preset, err)
		}
		if want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("a policy named in %d characters: %+v, %v; want it refused saying %q", n, preset, err, want)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
