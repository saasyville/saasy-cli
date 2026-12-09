package architect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// sources is a machine's places a value the harness starts with comes from,
// each by the name a row gives it: the user settings file, the workspace's
// shared and local files, and the managed file and one of its drop-ins.
type sources struct{ home, workspace, managed, configDir string }

func newSources(t *testing.T) sources {
	t.Helper()
	s := sources{home: t.TempDir(), workspace: t.TempDir(), managed: t.TempDir(), configDir: t.TempDir()}
	for _, dir := range []string{filepath.Join(s.home, ".claude"), filepath.Join(s.workspace, ".claude"), filepath.Join(s.managed, "managed-settings.d")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func (s sources) file(name string) string {
	return map[string]string{
		"user":      filepath.Join(s.home, ".claude", "settings.json"),
		"workspace": filepath.Join(s.workspace, ".claude", "settings.json"),
		"local":     filepath.Join(s.workspace, ".claude", "settings.local.json"),
		"managed":   filepath.Join(s.managed, "managed-settings.json"),
		"drop-in":   filepath.Join(s.managed, "managed-settings.d", "50-site.json"),
		"hidden":    filepath.Join(s.managed, "managed-settings.d", ".60-site.json"),
		"config":    filepath.Join(s.configDir, "settings.json"),
	}[name]
}

// put writes a settings file of the source named, its top-level keys doc.
func (s sources) put(t *testing.T, name string, doc map[string]any) {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.file(name), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func env(vars map[string]any) map[string]any { return map[string]any{"env": vars} }

// Each provider switch, a base URL off Anthropic's host, and a gateway
// sign-in is refused, from the environment and from each settings file the
// harness reads (a sign-in key from the user's and the managed ones), the
// refusal naming the variable or key and where it was set, and saying what
// the check cannot see; each source is over the one before it, so a higher
// file's empty value cancels a lower one's, and a lower one's cancels nothing
// above it; a value that is not a string sets nothing and cancels nothing;
// the user file is the one under CLAUDE_CONFIG_DIR where that is set; a
// hidden drop-in, a key in another case, a file saasy may not open, and one
// that is not a JSON object set nothing; a base URL must be https,
// Anthropic's host exactly, with no user's name, a port its own. A proxy,
// certificates, credentials, the default host written out, and an endpoint
// variable whose switch is unset each pass, so the session starts (the
// launch's own test shows the start).
func TestArchitectRefusesAHarnessPointedElsewhere(t *testing.T) {
	cannot := []string{"a gateway sign-in stored with the login", "settings a server delivers after the start", "a macOS managed profile", "ANTHROPIC_PROFILE", "a change to the user file after the start", "no boundary", "allowedProviders"}
	refused := func(t *testing.T, row string, err error, says ...string) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: not refused", row)
			return
		}
		for _, want := range append(says, cannot...) {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the refusal does not say %q: %v", row, want, err)
			}
		}
	}
	check := func(s sources, environ ...string) error {
		return pointedElsewhere(environ, s.home, s.workspace, s.managed)
	}
	files := []string{"user", "workspace", "local", "managed", "drop-in"}

	for _, name := range providerSwitches {
		s := newSources(t)
		refused(t, name+" from the environment", check(s, name+"=1"), name+" is set by the environment")
		for _, file := range files {
			s := newSources(t)
			s.put(t, file, env(map[string]any{name: "true"}))
			refused(t, name+" from "+file, check(s), name+" is set by "+strconv.Quote(s.file(file)))
		}
	}
	for _, url := range []string{"https://gateway.example.com", "https://api.anthropic.com.example.com/v1", "https://example.com/api.anthropic.com", "api.anthropic.com"} {
		s := newSources(t)
		refused(t, url+" from the environment", check(s, baseURL+"="+url), baseURL+" is set by the environment to a URL whose host is", "not api.anthropic.com")
		for _, file := range files {
			s := newSources(t)
			s.put(t, file, env(map[string]any{baseURL: url}))
			refused(t, url+" from "+file, check(s), baseURL+" is set by "+strconv.Quote(s.file(file)))
		}
	}
	for _, file := range []string{"user", "managed", "drop-in"} {
		s := newSources(t)
		s.put(t, file, map[string]any{gatewayURL: "https://login.example.com"})
		refused(t, gatewayURL+" in "+file, check(s), strconv.Quote(s.file(file))+" sets "+gatewayURL)
		s = newSources(t)
		s.put(t, file, map[string]any{gatewayLogin: "gateway"})
		refused(t, gatewayLogin+" in "+file, check(s), strconv.Quote(s.file(file))+" sets "+gatewayLogin+` to "gateway"`)
	}
	// Under CLAUDE_CONFIG_DIR, the user file there and not the home's.
	s := newSources(t)
	s.put(t, "config", env(map[string]any{"CLAUDE_CODE_USE_BEDROCK": "1"}))
	refused(t, "the user file under CLAUDE_CONFIG_DIR", check(s, "CLAUDE_CONFIG_DIR="+s.configDir), strconv.Quote(s.file("config")))
	// A lower source's empty value cancels nothing above it.
	s = newSources(t)
	s.put(t, "drop-in", env(map[string]any{"CLAUDE_CODE_USE_FOUNDRY": "1"}))
	s.put(t, "managed", env(map[string]any{"CLAUDE_CODE_USE_FOUNDRY": ""}))
	refused(t, "a managed file's empty value under a drop-in's", check(s, "CLAUDE_CODE_USE_FOUNDRY="), "is set by "+strconv.Quote(s.file("drop-in")))
	// A value that is not a string, null or a number, cancels nothing: the
	// harness takes no such value.
	for row, value := range map[string]any{"the local file's null over the workspace's": nil, "the local file's number over the workspace's": 0} {
		s = newSources(t)
		s.put(t, "workspace", env(map[string]any{"CLAUDE_CODE_USE_VERTEX": "1"}))
		s.put(t, "local", env(map[string]any{"CLAUDE_CODE_USE_VERTEX": value}))
		refused(t, row, check(s), "is set by "+strconv.Quote(s.file("workspace")))
	}
	// A hidden drop-in, which the harness ignores, cancels nothing.
	s = newSources(t)
	s.put(t, "managed", env(map[string]any{"CLAUDE_CODE_USE_BEDROCK": "1"}))
	s.put(t, "hidden", env(map[string]any{"CLAUDE_CODE_USE_BEDROCK": ""}))
	refused(t, "a hidden drop-in's empty value", check(s), "is set by "+strconv.Quote(s.file("managed")))
	// Anthropic's host over another scheme, with a user's name, or with a
	// trailing dot, is another server.
	for url, says := range map[string]string{"http://api.anthropic.com": `whose scheme is "http", not https`, "https://api.anthropic.com@other.example": `whose host is "other.example"`, "https://me:pw@api.anthropic.com": "that carries a user's name or password", "https://api.anthropic.com./v1": `whose host is "api.anthropic.com."`} {
		refused(t, url, check(newSources(t), baseURL+"="+url), baseURL+" is set by the environment to a URL "+says)
	}

	for row, c := range map[string]struct {
		environ []string
		files   map[string]map[string]any
		mode    os.FileMode
	}{
		"the user file's empty value over the environment's":    {[]string{"CLAUDE_CODE_USE_BEDROCK=1"}, map[string]map[string]any{"user": env(map[string]any{"CLAUDE_CODE_USE_BEDROCK": ""})}, 0},
		"the workspace's empty value over the user file's":      {nil, map[string]map[string]any{"user": env(map[string]any{baseURL: "https://gateway.example.com"}), "workspace": env(map[string]any{baseURL: ""})}, 0},
		"the managed file's empty value over the local's":       {nil, map[string]map[string]any{"local": env(map[string]any{"CLAUDE_CODE_USE_MANTLE": "1"}), "managed": env(map[string]any{"CLAUDE_CODE_USE_MANTLE": ""})}, 0},
		"a switch that is a number, which sets nothing":         {nil, map[string]map[string]any{"user": env(map[string]any{"CLAUDE_CODE_USE_BEDROCK": 1}), "managed": {gatewayURL: 1}}, 0},
		"a hidden drop-in, which sets nothing":                  {nil, map[string]map[string]any{"hidden": env(map[string]any{"CLAUDE_CODE_USE_VERTEX": "1"})}, 0},
		"keys in another case, which the harness does not read": {nil, map[string]map[string]any{"user": {"ENV": map[string]any{"CLAUDE_CODE_USE_BEDROCK": "1"}}, "workspace": env(map[string]any{"anthropic_base_url": "https://gateway.example.com", "claude_code_use_vertex": "1"}), "managed": {"forceloginmethod": "gateway"}}, 0},
		"Anthropic's host with a port":                          {[]string{baseURL + "=https://api.anthropic.com:443/v1"}, nil, 0},
		"a drop-in's empty value over the managed file's":       {nil, map[string]map[string]any{"managed": env(map[string]any{"CLAUDE_CODE_USE_ANTHROPIC_AWS": "1"}), "drop-in": env(map[string]any{"CLAUDE_CODE_USE_ANTHROPIC_AWS": ""})}, 0},
		"the managed file's sign-in over the user's":            {nil, map[string]map[string]any{"user": {gatewayLogin: "gateway"}, "managed": {gatewayLogin: "claudeai"}}, 0},
		"a sign-in key in the workspace's file":                 {nil, map[string]map[string]any{"workspace": {gatewayLogin: "gateway", gatewayURL: "https://login.example.com"}}, 0},
		"the home's user file under CLAUDE_CONFIG_DIR":          {[]string{"CLAUDE_CONFIG_DIR=/nonexistent/claude"}, map[string]map[string]any{"user": env(map[string]any{"CLAUDE_CODE_USE_BEDROCK": "1"})}, 0},
		"a file saasy may not open":                             {nil, map[string]map[string]any{"user": env(map[string]any{"CLAUDE_CODE_USE_BEDROCK": "1"})}, 0o200},
		"a proxy, certificates, and credentials": {[]string{
			"HTTPS_PROXY=http://proxy.example.com:3128", "HTTP_PROXY=http://proxy.example.com:3128", "NO_PROXY=localhost",
			"NODE_EXTRA_CA_CERTS=/etc/ssl/corp.pem", "CLAUDE_CODE_CLIENT_CERT=/etc/ssl/me.pem", "CLAUDE_CODE_CLIENT_KEY=/etc/ssl/me.key",
			"ANTHROPIC_API_KEY=sk-ant-x", "ANTHROPIC_AUTH_TOKEN=x", "CLAUDE_CODE_OAUTH_TOKEN=x",
		}, map[string]map[string]any{"user": env(map[string]any{"HTTPS_PROXY": "http://proxy.example.com:3128", "ANTHROPIC_API_KEY": "sk-ant-y"})}, 0},
		"the default host written out": {[]string{baseURL + "=https://api.anthropic.com"}, map[string]map[string]any{"workspace": env(map[string]any{baseURL: "https://API.anthropic.com/"})}, 0},
		"an endpoint variable with its switch unset": {[]string{"ANTHROPIC_BEDROCK_BASE_URL=https://bedrock.example.com", "ANTHROPIC_VERTEX_PROJECT_ID=p", "CLAUDE_CODE_USE_BEDROCK="},
			map[string]map[string]any{"user": env(map[string]any{"ANTHROPIC_FOUNDRY_BASE_URL": "https://foundry.example.com"})}, 0},
	} {
		if c.mode != 0 && os.Geteuid() == 0 {
			continue
		}
		s := newSources(t)
		for file, doc := range c.files {
			s.put(t, file, doc)
			if c.mode != 0 {
				if err := os.Chmod(s.file(file), c.mode); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := check(s, c.environ...); err != nil {
			t.Errorf("%s: refused: %v", row, err)
		}
	}
	// A file that is not one JSON object sets nothing.
	s = newSources(t)
	if err := os.WriteFile(s.file("user"), []byte(`{"env": {"CLAUDE_CODE_USE_BEDROCK": "1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := check(s); err != nil {
		t.Errorf("a file that is not JSON: refused: %v", err)
	}
}
