package codex

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner/codex/broker"
	"github.com/saasyville/saasy-cli/internal/skill"
)

// The run's Codex folder, codex-home/ in the run directory, its CODEX_HOME,
// and the names in it saasy writes, and those it closes though it writes none
// of them: Codex reads AGENTS.override.md in place of AGENTS.md, and .env into
// its environment at every start.
const (
	homeName     = "codex-home"
	configFile   = "config.toml"
	agentsFile   = "AGENTS.md"
	authFile     = "auth.json"
	hooksFile    = "hooks.json"
	rulesDir     = "rules"
	skillsDir    = "skills"
	overrideFile = "AGENTS.override.md"
	envFile      = ".env"
)

// closedFiles and closedDirs are the Codex folder's names closed to writes
// inside the boundary; the rest of the folder is Codex's, for its sessions,
// state, and caches.
var (
	closedFiles = []string{configFile, agentsFile, authFile, hooksFile, overrideFile, envFile}
	closedDirs  = []string{rulesDir, skillsDir}
)

// closedIn are the closed names of the Codex folder home, files then folders.
func closedIn(home string) (files, dirs []string) {
	for _, n := range closedFiles {
		files = append(files, filepath.Join(home, n))
	}
	for _, n := range closedDirs {
		dirs = append(dirs, filepath.Join(home, n))
	}
	return files, dirs
}

// features are the run's [features], each pinned off.
var features = []string{
	"apps", "plugins", "remote_plugin", "tool_suggest", "skill_mcp_dependency_install", "goals", "system_proxy_fallback",
	"daemon_auto_start", "enable_request_compression", "image_generation", "reasoning_effort_override",
	"unbounded_connection_retries", "shell_snapshot", "daemon_updates", "mcp_connection_sharing", "mcp_shared_repl_cwd",
}

// hookEntry is one of saasy's three hooks under Codex: its event, matcher,
// command, and timeout in seconds, each written out, since the trust hash
// covers them (trustHash).
type hookEntry struct {
	event, matcher, command string
	timeout                 int
}

// hookSet is saasy's three hooks for a run: the session-start marker, the
// guard in its Codex form on Bash and apply_patch, with the run's ticket,
// preset's file, and the guard's record on its command line, and the size
// budget on apply_patch.
func hookSet(saasy, marker, ticket, preset, record, budgets string) []hookEntry {
	return []hookEntry{
		{"SessionStart", "", policy.LoadedCommand(saasy, marker), 30},
		{"PreToolUse", "Bash|apply_patch", policy.CodexGuardCommand(saasy, ticket, preset, record), 60},
		{"PostToolUse", "apply_patch", policy.SizeBudgetCommand(saasy, budgets), 60},
	}
}

// snake is a hook event's name as Codex keys its trust: SessionStart is
// session_start.
func snake(event string) string {
	var b strings.Builder
	for i, r := range event {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// group is a hook's group as hooks.json holds it, and as its trust hash is
// computed: the matcher only where there is one.
func (h hookEntry) group(withEvent bool) map[string]any {
	g := map[string]any{"hooks": []map[string]any{{"type": "command", "command": h.command, "timeout": h.timeout}}}
	if withEvent {
		g["event_name"] = snake(h.event)
		g["hooks"].([]map[string]any)[0]["async"] = false
	}
	if h.matcher != "" {
		g["matcher"] = h.matcher
	}
	return g
}

// trustKey is the key Codex keeps a hook's trust under, in the file it is
// read from, hooks: its event in snake case, its group's and its handler's
// places, each saasy's first.
func (h hookEntry) trustKey(hooks string) string {
	return hooks + ":" + snake(h.event) + ":0:0"
}

// trustHash is the hash Codex 0.177.4 trusts a hook by: sha256: and the hex
// of the SHA-256 of the compact JSON, keys sorted, of the event's name and
// its group, the handler with async and its timeout written out.
func (h hookEntry) trustHash() string {
	raw := compact(h.group(true))
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// compact is v as compact JSON with its keys sorted and nothing escaped for
// HTML, as serde_json writes it.
func compact(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// hooksJSON is the run's hooks.json.
func hooksJSON(entries []hookEntry) []byte {
	events := map[string]any{}
	for _, h := range entries {
		events[h.event] = []any{h.group(false)}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{"hooks": events})
	return b.Bytes()
}

// homeConfig is what the run's config.toml says.
type homeConfig struct {
	Model, Effort string
	// Window is the model's largest context window in saasy's list, written
	// as model_context_window; 0 writes none. Compaction is left to Codex's
	// own, at 90% of it.
	Window int
	// Clone is the clone's true path, marked untrusted; Hooks the true path
	// of hooks.json, whose hooks are trusted by their hashes; RepoSkills the
	// true paths of the repository's SKILL.md files, each turned off.
	Clone, Hooks string
	Entries      []hookEntry
	RepoSkills   []string
	// Env is the commands' environment, whole; Proxy says the preset names
	// hosts, and the runtime's proxy variables reach the commands.
	Env   map[string]string
	Proxy bool
}

// proxyVars are the runtime's proxy variables, which a command is handed
// only when its preset names hosts.
var proxyVars = []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy"}

// configTOML is the run's config.toml.
func configTOML(c homeConfig) string {
	var b strings.Builder
	b.WriteString("# A Builder's Codex run's config, written by saasy and closed to writes\n# inside the run's boundary.\n")
	settings := [][2]string{{"model", tomlString(c.Model)}, {"model_reasoning_effort", tomlString(c.Effort)}}
	if c.Window > 0 {
		settings = append(settings, [2]string{"model_context_window", fmt.Sprint(c.Window)})
	}
	for _, kv := range append(settings, [][2]string{
		{"approval_policy", `"never"`}, {"sandbox_mode", `"danger-full-access"`}, {"cli_auth_credentials_store", `"file"`},
		{"check_for_update_on_startup", "false"}, {"include_permissions_instructions", "false"}, {"web_search", `"disabled"`},
		{"allow_login_shell", "false"},
	}...) {
		fmt.Fprintf(&b, "%s = %s\n", kv[0], kv[1])
	}
	b.WriteString("\n[analytics]\nenabled = false\n\n[feedback]\nenabled = false\n\n[history]\npersistence = \"none\"\n\n[agents]\nenabled = false\n\n[features]\n")
	for _, f := range features {
		fmt.Fprintf(&b, "%s = false\n", f)
	}
	b.WriteString("\n[skills.bundled]\nenabled = false\n")
	for _, p := range c.RepoSkills {
		fmt.Fprintf(&b, "\n[[skills.config]]\npath = %s\nenabled = false\n", tomlString(p))
	}
	fmt.Fprintf(&b, "\n[projects.%s]\ntrust_level = \"untrusted\"\n", tomlString(c.Clone))
	for _, h := range c.Entries {
		fmt.Fprintf(&b, "\n[hooks.state.%s]\ntrusted_hash = %s\n", tomlString(h.trustKey(c.Hooks)), tomlString(h.trustHash()))
	}
	names := make([]string, 0, len(c.Env))
	for k := range c.Env {
		names = append(names, k)
	}
	sort.Strings(names)
	b.WriteString("\n[shell_environment_policy]\n")
	if c.Proxy {
		// Codex keeps only what include_only names, of what it inherits and
		// of what set adds: the run's own and the runtime's proxy variables.
		quoted := make([]string, 0, len(names)+len(proxyVars))
		for _, n := range append(append([]string{}, names...), proxyVars...) {
			quoted = append(quoted, tomlString(n))
		}
		fmt.Fprintf(&b, "inherit = \"all\"\ninclude_only = [%s]\n", strings.Join(quoted, ", "))
	} else {
		b.WriteString("inherit = \"none\"\n")
	}
	b.WriteString("\n[shell_environment_policy.set]\n")
	for _, k := range names {
		fmt.Fprintf(&b, "%s = %s\n", tomlString(k), tomlString(c.Env[k]))
	}
	return b.String()
}

// tomlString is s as a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// placeholderKey is the session's API key in its auth.json, the broker's own
// (broker.PlaceholderKey), whose record says of each request whether it was
// the one sent.
const placeholderKey = broker.PlaceholderKey

// placeholderAuth is the run's auth.json: an API key login, auth_mode apikey,
// whose key is the placeholder, so that Codex sends its requests to
// https://api.openai.com/v1, the built-in provider's for every mode but
// ChatGPT's, with no setting of a base URL or a provider; nothing of the
// account's key is in it.
func placeholderAuth() []byte {
	return compact(map[string]string{"auth_mode": "apikey", "OPENAI_API_KEY": placeholderKey})
}

// repoSkillsMax bounds the repository's skills a run turns off one by one.
const repoSkillsMax = 1000

// repoSkills are the true paths of every SKILL.md under the clone's
// .agents/skills and .codex/skills: an untrusted repository's skills load all
// the same, so each is turned off by its path, as Codex reads one
// canonicalized.
func repoSkills(clone string) ([]string, error) {
	var out []string
	for _, root := range []string{".agents", ".codex"} {
		dir := filepath.Join(clone, root, "skills")
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			switch {
			case errors.Is(err, fs.ErrNotExist) && path == dir:
				return filepath.SkipDir
			case err != nil:
				return err
			case d.Name() != skill.FileName:
				return nil
			case len(out) >= repoSkillsMax:
				return fmt.Errorf("the clone holds more than %d skills under %s and .codex/skills, each of which a run turns off by its path", repoSkillsMax, filepath.Join(".agents", "skills"))
			}
			real, err := policy.TrueLocation(path)
			if err == nil {
				out = append(out, real)
			}
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("codex launch: listing the repository's skills: %w", err)
		}
	}
	sort.Strings(out)
	return out, nil
}

// copySkills writes the run's skills into the Codex folder's skills/, as
// skill.Load reads them, and returns them by name.
func copySkills(home string, dirs []string) ([]skill.Skill, error) {
	files, err := skill.Load(dirs)
	if err != nil {
		return nil, fmt.Errorf("codex launch: %w", err)
	}
	skills := make([]skill.Skill, 0, len(files))
	for _, f := range files {
		skills = append(skills, f.Skill)
		path := filepath.Join(home, skillsDir, f.Name, skill.FileName)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, f.Content, 0o600); err != nil {
			return nil, err
		}
	}
	return skills, nil
}

// skillList is the run's instructions' list of its skills for Codex, which
// finds each in the Codex folder and lists it to the model by its name.
func skillList(skills []skill.Skill) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n## Skills\n\nThese skills are available in this session. Each is a short pointer to a document or a procedure. ")
	b.WriteString("Codex lists each by its name; to use one, read its SKILL.md and follow it.\n\n")
	for _, s := range skills {
		b.WriteString("- `" + s.Name + "`: " + s.Description + "\n")
	}
	return b.String()
}

// snapshotMax bounds what the closed names' snapshot reads.
const snapshotMax = 16 << 20

// snapshot is what the Codex folder's closed names hold, by path: a file's
// hash, a folder's every entry's, or that the name is not there; so that the
// folder after the session can be held to what saasy wrote.
func snapshot(home string) (map[string]string, error) {
	out := map[string]string{}
	read := 0
	var take func(path string) error
	take = func(path string) error {
		info, err := os.Lstat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			out[path] = "absent"
			return nil
		case err != nil:
			return err
		case info.IsDir():
			entries, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			out[path] = "folder"
			for _, e := range entries {
				if err := take(filepath.Join(path, e.Name())); err != nil {
					return err
				}
			}
			return nil
		case !info.Mode().IsRegular():
			out[path] = "not a file: " + info.Mode().String()
			return nil
		}
		raw, err := os.ReadFile(path)
		if read += len(raw); err != nil || read > snapshotMax {
			return errors.Join(err, errors.New("past what the snapshot reads"))
		}
		sum := sha256.Sum256(raw)
		out[path] = hex.EncodeToString(sum[:])
		return nil
	}
	files, dirs := closedIn(home)
	for _, path := range append(files, dirs...) {
		if err := take(path); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// changed names a path whose snapshot after differs from before, "" for
// none.
func changed(before, after map[string]string) string {
	var paths []string
	for p, v := range after {
		if before[p] != v {
			paths = append(paths, p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		return ""
	}
	return paths[0]
}
