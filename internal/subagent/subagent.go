// Package subagent reads a project's subagents, the helpers the Architect's
// session hands a task to, from the studio's subagents folder, and installs
// them into the workspace's agents folder, where the harness loads them. One
// parser decides what a definition may be: the harness's fields on an
// allowlist, each value in a form saasy writes back as plain text, a name
// kept apart from saasy's, the harness's built-in agents', and the roles',
// and a body held as a skill's text is. The file the session gets is written
// here from what was parsed, never copied, with saasy's omitClaudeMd and the
// safety part after the body.
package subagent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/skill"
)

const (
	// BodyMax bounds a definition's body, the prompt, before the safety part
	// is appended: a definition is a short text, as a skill is.
	BodyMax = 16 << 10
	// fileMax bounds a definition's file, its front matter and its body.
	fileMax = BodyMax + 4<<10
	// Suffix ends a definition's file name. A file without it in the
	// subagents folder, the Finder's .DS_Store among them, is no definition.
	Suffix = ".md"
	// maxTurnsDigits bounds maxTurns as it is written.
	maxTurnsDigits = 9
)

// The front matter's keys a definition may set, in the order Render writes
// them.
const (
	keyName            = "name"
	keyDescription     = "description"
	keyTools           = "tools"
	keyDisallowedTools = "disallowedTools"
	keyModel           = "model"
	keyEffort          = "effort"
	keyMaxTurns        = "maxTurns"
	keyBackground      = "background"
	keyColor           = "color"
	// keyOmitClaudeMd is saasy's, written on every definition it installs.
	keyOmitClaudeMd = "omitClaudeMd"
)

var allowedKeys = []string{keyName, keyDescription, keyTools, keyDisallowedTools, keyModel, keyEffort, keyMaxTurns, keyBackground, keyColor}

// refusedKeys are keys the harness reads in a definition that a project's may
// not set, each with why; every other key not in allowedKeys is refused too.
var refusedKeys = map[string]string{
	keyOmitClaudeMd:     "saasy writes it on every definition it installs, so that no subagent starts with the Architect's instructions",
	"hooks":             "a definition's hooks run outside the sandbox, with your full access",
	"mcpServers":        "a server a definition starts runs outside the sandbox, with your full access",
	"memory":            "it grants the subagent Write and Edit, and writes into .claude/",
	"permissionMode":    "the harness ignores it in auto mode, and it widens a manual one",
	"isolation":         "it writes a git worktree",
	"skills":            "whether a preloaded skill's own hooks are registered is not documented",
	"initialPrompt":     "a subagent has no use for it",
	"autoCompactWindow": "saasy does not know what the harness does with it in a subagent's session",
	"experimental":      "what it turns on is the harness's to change",
}

// builtinAgents are the harness's own agents: a project's definition of one
// of their names, in any letter case, replaces it.
var builtinAgents = []string{"general-purpose", "explore", "plan", "web-fetch", "claude-code-guide", "statusline-setup", "fork"}

// colors are the colors the harness takes.
var colors = []string{"red", "blue", "green", "yellow", "purple", "orange", "pink", "cyan"}

// inherit is the model a definition takes to run on the session's own.
const inherit = "inherit"

// heldNames are the names no subagent takes, in any letter case: each role's,
// those saasy takes now and those it plans, and the seat's, the Chief's, the
// one it had before, and executive, held as well.
func heldNames() []string {
	return slices.Concat(config.Roles, config.RolesNotBuilt, []string{config.RoleChief, config.OldRoleChief, "executive"})
}

// Definition is one subagent's definition as parsed: its fields, each empty
// where the file leaves it out, and its body, the subagent's prompt. It is
// also an entry of the manifest the install keeps, by the TOML keys its tags
// give.
type Definition struct {
	Name            string   `toml:"name"`
	Description     string   `toml:"description"`
	Tools           []string `toml:"tools,omitempty"`
	DisallowedTools []string `toml:"disallowed_tools,omitempty"`
	Model           string   `toml:"model,omitempty"`
	Effort          string   `toml:"effort,omitempty"`
	MaxTurns        int      `toml:"max_turns,omitzero"`
	Background      *bool    `toml:"background,omitempty"`
	Color           string   `toml:"color,omitempty"`
	Body            string   `toml:"body"`
}

// Load reads the definitions in the studio's subagents folder, sorted by
// name. A studio or a folder that is not there holds none. A file whose name
// does not end in Suffix is skipped; a link, in the folder's place or in a
// file's, and a folder inside it are refused, and so is a definition Parse
// refuses, two of one name, and one whose name is not its file's. The folder
// is opened under the studio as a plain folder and each file read in it as a
// plain file of modest size, so that what is reviewed there is what the
// session gets.
func Load(studio string) ([]Definition, error) {
	root, err := os.OpenRoot(studio)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the studio %s: %w", studio, err)
	}
	defer root.Close()
	dir := filepath.Join(studio, config.StudioSubagentsDir)
	folder, err := safefs.OpenDir(root, config.StudioSubagentsDir, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w; the subagents folder is a plain folder, so that what is reviewed there is what a session gets", dir, err)
	}
	defer folder.Close()
	entries, err := fs.ReadDir(folder.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("reading the subagents in %s: %w", dir, err)
	}
	var defs []Definition
	from := map[string]string{}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			return nil, fmt.Errorf("%s is a link; a definition is a plain file in the subagents folder, so that what is reviewed there is what a session gets", path)
		case e.IsDir():
			return nil, fmt.Errorf("%s is a folder; a definition is a file directly in the subagents folder, which holds no folder", path)
		case !strings.HasSuffix(e.Name(), Suffix):
			continue
		}
		raw, err := safefs.ReadIn(folder, e.Name(), fileMax)
		if err != nil {
			return nil, fmt.Errorf("definition %s: %w", path, err)
		}
		d, err := Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("definition %s: %w", path, err)
		}
		if other, taken := from[d.Name]; taken {
			return nil, fmt.Errorf("two definitions are named %q: %s and %s", d.Name, other, path)
		}
		from[d.Name] = path
		defs = append(defs, d)
	}
	for _, d := range defs {
		if path := from[d.Name]; filepath.Base(path) != d.Name+Suffix {
			return nil, fmt.Errorf("definition %s is named %q, which is not its file's name; the file of a definition named %s is %s", path, d.Name, d.Name, d.Name+Suffix)
		}
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name })
	return defs, nil
}

// Parse reads a definition: front matter between two "---" lines, each line
// of it a plain "key: value" and no key twice, then the body, the prompt. It
// holds the text as Parse holds a skill's (skill.Parse): UTF-8, plain line
// ends, no control character, no shell block; and the definition to Check.
func Parse(raw []byte) (Definition, error) {
	var d Definition
	if !utf8.Valid(raw) {
		return d, errors.New("it is not UTF-8 text")
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if r, found := skill.ControlIn(text); found {
		return d, fmt.Errorf("it holds the control character %U; a definition is plain text with plain line ends", r)
	}
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return d, errors.New("it does not start with a front matter block")
	}
	front, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return d, errors.New("its front matter block is not closed")
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(front, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok || key == "" || key != strings.TrimSpace(key) {
			return d, fmt.Errorf("front matter line %q is not a plain `key: value`", line)
		}
		if seen[key] {
			return d, fmt.Errorf("front matter key %q is given twice; give each key once", key)
		}
		seen[key] = true
		if err := d.set(key, strings.TrimSpace(value)); err != nil {
			return d, err
		}
	}
	d.Body = body
	return d, d.Check()
}

// set reads one front matter key's value into d: the keys of several values
// as one-line lists, maxTurns and background into their types. What each
// value may be is Check's to judge.
func (d *Definition) set(key, value string) error {
	var err error
	switch key {
	case keyName:
		d.Name = value
	case keyDescription:
		d.Description = value
	case keyTools:
		d.Tools, err = toolList(key, value)
	case keyDisallowedTools:
		d.DisallowedTools, err = toolList(key, value)
	case keyModel:
		d.Model = value
	case keyEffort:
		d.Effort = value
	case keyMaxTurns:
		// Written back as it reads: no sign, no leading 0, nothing but digits.
		n, convErr := strconv.Atoi(value)
		if convErr != nil || n < 1 || len(value) > maxTurnsDigits || value != strconv.Itoa(n) {
			return fmt.Errorf("%s %q is not a whole number above 0, written in digits with no sign and no leading 0", key, value)
		}
		d.MaxTurns = n
	case keyBackground:
		switch value {
		case "true", "false":
			b := value == "true"
			d.Background = &b
		default:
			return fmt.Errorf("%s %q is neither true nor false", key, value)
		}
	case keyColor:
		d.Color = value
	default:
		if why, named := refusedKeys[key]; named {
			return fmt.Errorf("front matter key %q is not allowed: %s", key, why)
		}
		return fmt.Errorf("front matter key %q is not one a definition may set; it may set %s", key, strings.Join(allowedKeys, ", "))
	}
	return err
}

// toolList reads a one-line flow list, [Read, Grep, Glob], into its items,
// each trimmed. An empty list is refused: what the pinned harness does with
// one is not known.
func toolList(key, value string) ([]string, error) {
	inner, ok := strings.CutPrefix(value, "[")
	if ok {
		inner, ok = strings.CutSuffix(inner, "]")
	}
	if !ok {
		return nil, fmt.Errorf("%s %q is not a one-line list such as [Read, Grep, Glob]", key, value)
	}
	if strings.TrimSpace(inner) == "" {
		return nil, fmt.Errorf("%s is an empty list, and what the harness does with one is not known: list one tool or more, or leave the key out", key)
	}
	var tools []string
	for _, item := range strings.Split(inner, ",") {
		tools = append(tools, strings.TrimSpace(item))
	}
	return tools, nil
}

// Check holds a definition to what a project's may be, whether Parse read it
// from the studio or the install read it back from its manifest: a name
// (CheckName); a description of one line of plain words; tool lists of one
// plain tool name or more; a model, inherit or an exact Claude model's ID,
// never an alias; an effort the harness takes, and the model, where it is
// named, too; maxTurns above 0; a color of the harness's; and a body of at
// most BodyMax bytes of plain text with no shell block.
func (d Definition) Check() error {
	if err := CheckName(d.Name); err != nil {
		return err
	}
	// A value Parse read is one trimmed line already; one read back from the
	// manifest is held to the same.
	for _, field := range []struct{ key, value string }{
		{keyDescription, d.Description}, {keyModel, d.Model}, {keyEffort, d.Effort}, {keyColor, d.Color},
	} {
		if r, found := skill.ControlIn(field.value); found {
			return fmt.Errorf("its %s holds the control character %U; a field's value is one line of plain text", field.key, r)
		}
		if strings.Contains(field.value, "\n") || field.value != strings.TrimSpace(field.value) {
			return fmt.Errorf("its %s is not one line with no space at either end", field.key)
		}
	}
	switch {
	case d.Description == "":
		return errors.New("it has no description: one line of plain words saying what the subagent is for")
	case skill.OpensAsYAML(d.Description):
		return fmt.Errorf("its description starts with %q, which is YAML syntax and not text; a description is one line of plain words", d.Description[:1])
	}
	for _, list := range []struct {
		key   string
		tools []string
	}{{keyTools, d.Tools}, {keyDisallowedTools, d.DisallowedTools}} {
		if list.tools != nil && len(list.tools) == 0 {
			return fmt.Errorf("%s is an empty list, and what the harness does with one is not known: list one tool or more, or leave the key out", list.key)
		}
		for _, tool := range list.tools {
			if !toolName(tool) {
				return fmt.Errorf("%s holds %q, which is not a plain tool name (letters, digits, and _, starting with a letter): a rule's specifier, such as Bash(git *), is not taken there", list.key, tool)
			}
		}
	}
	exact := ""
	if d.Model != "" && d.Model != inherit {
		if err := config.CheckModel(config.VendorClaudeCode, d.Model); err != nil {
			return err
		}
		if !strings.HasPrefix(d.Model, "claude-") {
			return fmt.Errorf("model %q is not a Claude model's exact ID: a definition's model is %s, or an exact ID that starts claude-", d.Model, inherit)
		}
		exact = d.Model
	}
	if d.Effort != "" {
		if err := config.CheckEffort(config.VendorClaudeCode, exact, d.Effort); err != nil {
			return err
		}
	}
	if d.MaxTurns < 0 {
		return fmt.Errorf("%s %d is not a whole number above 0", keyMaxTurns, d.MaxTurns)
	}
	if d.Color != "" && !slices.Contains(colors, d.Color) {
		return fmt.Errorf("color %q is not one the harness takes; it takes %s", d.Color, strings.Join(colors, ", "))
	}
	return checkBody(d.Body)
}

// checkBody holds a body to what a skill's text is held to.
func checkBody(body string) error {
	if len(body) > BodyMax {
		return fmt.Errorf("its body is %d bytes, and a definition's may be %d at most", len(body), BodyMax)
	}
	if !utf8.ValidString(body) {
		return errors.New("its body is not UTF-8 text")
	}
	if r, found := skill.ControlIn(body); found {
		return fmt.Errorf("its body holds the control character %U; a definition is plain text with plain line ends", r)
	}
	if skill.HoldsShellBlock(body) {
		return errors.New("its body holds a shell block (an exclamation mark beside a backtick, as in !`...` or a code fence opened with !), which the harness may run when it loads the text")
	}
	return nil
}

// CheckName holds a subagent's name to its form, lowercase letters, digits,
// and dashes, starting with a letter, and refuses, in any letter case, a
// name opening with saasy's prefix, a built-in agent's name, which a
// project's definition would replace, and a role's or the seat's.
func CheckName(name string) error {
	lower := strings.ToLower(name)
	switch {
	case name == "":
		return errors.New("it has no name")
	case slices.Contains(builtinAgents, lower):
		return fmt.Errorf("name %q is the harness's built-in agent %s, in any letter case, which a project's definition of that name would replace; name the subagent otherwise", name, lower)
	case slices.Contains(heldNames(), lower):
		return fmt.Errorf("name %q is a role's or the seat's, in any letter case, which no subagent takes; name the subagent for its job", name)
	case strings.HasPrefix(lower, "saasy-"):
		return fmt.Errorf("name %q opens with saasy-, which is saasy's own; name the subagent otherwise", name)
	case !skill.ValidName(name):
		return fmt.Errorf("name %q must be lowercase letters, digits, and dashes, starting with a letter, 64 at most", name)
	}
	return nil
}

// toolName reports whether s is a plain tool name: a letter, then letters,
// digits, and underscores.
func toolName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
		if !letter && (i == 0 || r != '_' && (r < '0' || r > '9')) {
			return false
		}
	}
	return true
}

// Render writes the definition a session is given: the front matter from the
// parsed fields in a fixed order, each string a JSON string, which is a YAML
// double-quoted one, and each list a flow list of such strings, so that
// nothing of a value is syntax, then saasy's omitClaudeMd, so that the
// subagent starts without the Architect's instructions; then the body as it
// was read; then, after a blank line, the safety part.
func Render(d Definition, safety []byte) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("---\n")
	field := func(key, value string) { b.WriteString(key + ": " + value + "\n") }
	quote := func(v string) (string, error) {
		var quoted bytes.Buffer
		enc := json.NewEncoder(&quoted)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil {
			return "", err
		}
		return strings.TrimSpace(quoted.String()), nil
	}
	strs := []struct{ key, value string }{{keyName, d.Name}, {keyDescription, d.Description}}
	for _, s := range strs {
		q, err := quote(s.value)
		if err != nil {
			return nil, err
		}
		field(s.key, q)
	}
	for _, list := range []struct {
		key   string
		items []string
	}{{keyTools, d.Tools}, {keyDisallowedTools, d.DisallowedTools}} {
		if list.items == nil {
			continue
		}
		items := make([]string, 0, len(list.items))
		for _, item := range list.items {
			q, err := quote(item)
			if err != nil {
				return nil, err
			}
			items = append(items, q)
		}
		field(list.key, "["+strings.Join(items, ", ")+"]")
	}
	for _, s := range []struct{ key, value string }{{keyModel, d.Model}, {keyEffort, d.Effort}} {
		if s.value == "" {
			continue
		}
		q, err := quote(s.value)
		if err != nil {
			return nil, err
		}
		field(s.key, q)
	}
	if d.MaxTurns > 0 {
		field(keyMaxTurns, strconv.Itoa(d.MaxTurns))
	}
	if d.Background != nil {
		field(keyBackground, strconv.FormatBool(*d.Background))
	}
	if d.Color != "" {
		q, err := quote(d.Color)
		if err != nil {
			return nil, err
		}
		field(keyColor, q)
	}
	field(keyOmitClaudeMd, "true")
	b.WriteString("---\n")
	b.WriteString(d.Body)
	if d.Body != "" && !strings.HasSuffix(d.Body, "\n") {
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	b.Write(safety)
	return b.Bytes(), nil
}
