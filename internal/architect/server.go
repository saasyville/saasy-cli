package architect

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/saasyville/saasy-cli/internal/charter"
)

// The refusal of a harness pointed at another server. Until a charter can
// list a server, `saasy architect` starts no session it sees sent to a server
// other than Anthropic's: the Architect reads the studio and the records, and
// its environment is the person's shell, so one exported variable or one line
// in a settings file would send them elsewhere with no word. For each
// variable that sends Claude Code to another server it resolves the value the
// harness starts with, as the harness orders its sources: the environment
// passed, then the env block of the user settings file, the workspace's
// .claude/settings.json, its .claude/settings.local.json, and the machine's
// managed settings file with its drop-in folder (a hidden drop-in ignored, as
// the harness ignores it), each over the one before it. An empty value is
// unset, so a higher file's empty value cancels a lower one's; a value that
// is not a string, which the harness's schema does not take, sets nothing and
// cancels nothing. A missing file sets nothing, and so does one saasy may not
// open, since the harness, started as the same user, may not open it either.
// A file that is not one JSON object sets nothing here either: the harness
// skips such a file, or for the managed one does not start, so no session
// starts on what it says; nor is a file the harness rejects for another
// reason judged. Not refused: a proxy, certificates, credentials alone, and a
// provider's own endpoint variable while its switch is unset; none of them is
// looked at.
//
// What it cannot see, and says it cannot (cannotSee): a gateway sign-in
// stored with the login, settings a server delivers after the start, a macOS
// managed profile, the profile route (ANTHROPIC_PROFILE, not checked), and a
// change to the user file after the start, which the harness applies to a
// running session. It guards against a mistake and is no boundary; the
// harness's own lock is allowedProviders in managed settings, the person's to
// deploy. Codex's form is the Codex Architect's, not built yet.

// providerSwitches each send Claude Code to another provider's server when
// they hold any value.
var providerSwitches = []string{
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
	"CLAUDE_CODE_USE_MANTLE", "CLAUDE_CODE_USE_ANTHROPIC_AWS",
}

// baseURL is the Anthropic API at another host, and anthropicHost the one
// host it may name.
const (
	baseURL       = "ANTHROPIC_BASE_URL"
	anthropicHost = "api.anthropic.com"
)

// The user's or managed settings' keys that steer the sign-in to a gateway.
const (
	gatewayURL   = "forceLoginGatewayUrl"
	gatewayLogin = "forceLoginMethod"
)

// cannotSee is what every refusal says the check cannot see.
const cannotSee = "This check reads the environment and the settings files alone, as a guard against a mistake and no boundary: it cannot see a gateway sign-in stored with the login, settings a server delivers after the start, a macOS managed profile, the profile route (ANTHROPIC_PROFILE), or a change to the user file after the start; the harness's own lock is allowedProviders in managed settings, yours to deploy"

// maxSettings bounds one settings file read for the check.
const maxSettings = 1 << 20

// setting is a value the harness starts with, and where it was set: the
// environment, or a settings file by its path.
type setting struct{ value, from string }

// settingsFile is one file the check reads, and whether its sign-in keys
// count: the user's and the managed ones.
type settingsFile struct {
	path  string
	login bool
}

// pointedElsewhere refuses a harness started with environ that it sees
// pointed at another server, naming the variable or key and its source.
// home is the user's home folder, workspace the session's start folder, and
// managed the folder of the machine's managed settings ("" for none).
func pointedElsewhere(environ []string, home, workspace, managed string) error {
	watched := append(append([]string{}, providerSwitches...), baseURL)
	env := map[string]setting{}
	for _, name := range watched {
		if value, ok := lookup(environ, name); ok {
			env[name] = setting{value, "the environment"}
		}
	}
	login := map[string]setting{}
	for _, f := range settingsFiles(environ, home, workspace, managed) {
		doc, ok := readSettings(f.path)
		if !ok {
			continue
		}
		var block map[string]json.RawMessage
		if raw, set := doc["env"]; set && json.Unmarshal(raw, &block) == nil {
			for _, name := range watched {
				if value, ok := text(block[name]); ok {
					env[name] = setting{value, f.path}
				}
			}
		}
		if f.login {
			for _, key := range []string{gatewayURL, gatewayLogin} {
				if value, ok := text(doc[key]); ok {
					login[key] = setting{value, f.path}
				}
			}
		}
	}
	elsewhere := func(what string) error {
		return fmt.Errorf("%s, which sends Claude Code to another server than Anthropic's, and saasy architect starts no session pointed elsewhere until a charter can list a server: change it there, or set it to \"\" in a settings file above it. Nothing was started. %s", what, cannotSee)
	}
	for _, name := range providerSwitches {
		if s := env[name]; s.value != "" {
			return elsewhere(fmt.Sprintf("%s is set by %s", name, source(s)))
		}
	}
	if s := env[baseURL]; s.value != "" {
		if why := anthropics(s.value); why != "" {
			return elsewhere(fmt.Sprintf("%s is set by %s to %s", baseURL, source(s), why))
		}
	}
	if s := login[gatewayURL]; s.value != "" {
		return elsewhere(fmt.Sprintf("%s sets %s, a sign-in through a gateway", source(s), gatewayURL))
	}
	if s := login[gatewayLogin]; s.value == "gateway" {
		return elsewhere(fmt.Sprintf("%s sets %s to \"gateway\", a sign-in through a gateway", source(s), gatewayLogin))
	}
	return nil
}

// settingsFiles are the files whose values the harness starts with, lowest
// first: the user's (under CLAUDE_CONFIG_DIR where the environment sets it),
// the workspace's shared and local files, and the managed file with its
// drop-ins, in their names' order.
func settingsFiles(environ []string, home, workspace, managed string) []settingsFile {
	configDir, _ := lookup(environ, "CLAUDE_CONFIG_DIR")
	user := charter.HarnessUserDir(home, configDir)
	files := []settingsFile{
		{filepath.Join(user, "settings.json"), true},
		{filepath.Join(workspace, ".claude", "settings.json"), false},
		{filepath.Join(workspace, ".claude", "settings.local.json"), false},
	}
	if managed == "" {
		return files
	}
	files = append(files, settingsFile{filepath.Join(managed, "managed-settings.json"), true})
	dropIns, _ := filepath.Glob(filepath.Join(managed, "managed-settings.d", "*.json"))
	for _, path := range dropIns {
		if !strings.HasPrefix(filepath.Base(path), ".") {
			files = append(files, settingsFile{path, true})
		}
	}
	return files
}

// managedSettings is the folder of the machine's managed settings on a
// platform, "" where saasy knows of none.
func managedSettings(goos string) string {
	switch goos {
	case "darwin":
		return "/Library/Application Support/ClaudeCode"
	case "linux":
		return "/etc/claude-code"
	}
	return ""
}

// readSettings reads a settings file's top-level object, its members by
// their exact names, as the harness reads them; ok is false for a file that
// is not there, that cannot be opened or read, or that is not one JSON
// object.
func readSettings(path string) (map[string]json.RawMessage, bool) {
	raw, err := readBounded(path)
	if err != nil {
		return nil, false
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil || doc == nil {
		return nil, false
	}
	return doc, true
}

// readBounded reads a settings file whole, up to maxSettings; a longer one is
// an error, since what it holds past the bound is not seen.
func readBounded(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxSettings+1))
	if err == nil && len(raw) > maxSettings {
		err = fmt.Errorf("it is longer than %d bytes", maxSettings)
	}
	return raw, err
}

// text is a settings value as the harness takes it into a variable, and
// whether it sets one: a string, empty for unset; a value that is not a
// string, which the harness's schema does not take, null among them, sets
// nothing and cancels nothing.
func text(raw json.RawMessage) (string, bool) {
	var s string
	if raw == nil || string(bytes.TrimSpace(raw)) == "null" || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// anthropics says why a base URL is not Anthropic's API, "" when it is: an
// https URL whose host is api.anthropic.com, with no user's name or password
// in it; a port is its own.
func anthropics(raw string) string {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "":
		return fmt.Sprintf("a URL whose host is %q, not %s", "", anthropicHost)
	case !strings.EqualFold(u.Hostname(), anthropicHost):
		return fmt.Sprintf("a URL whose host is %q, not %s", u.Hostname(), anthropicHost)
	case u.Scheme != "https":
		return fmt.Sprintf("a URL whose scheme is %q, not https", u.Scheme)
	case u.User != nil:
		return "a URL that carries a user's name or password, which Anthropic's API takes in no URL"
	}
	return ""
}

// source names where a value was set, a file's path written out.
func source(s setting) string {
	if s.from == "the environment" {
		return s.from
	}
	return fmt.Sprintf("%q", s.from)
}

// lookup is a variable's value in an environment list, the first where it
// is given twice, as getenv reads it.
func lookup(environ []string, name string) (string, bool) {
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			return v, true
		}
	}
	return "", false
}
