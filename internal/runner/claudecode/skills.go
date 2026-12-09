package claudecode

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/saasyville/saasy-cli/internal/skill"
)

// A builder session gets its skills from a plugin directory built for the
// run: no settings source is loaded to find them, and the session cannot see
// the user's own skills folder at all.
const (
	// pluginName is the plugin's name; a skill is called as
	// <pluginName>:<skill>, and the session reports the plugin as
	// <pluginName>@inline.
	pluginName   = "saasy"
	pluginDir    = "plugin"
	pluginSource = pluginName + "@inline"
	// skillTool is the vendor tool a skill is called through.
	skillTool = "Skill"
)

// callName is the name the model calls a skill by.
func callName(s skill.Skill) string { return pluginName + ":" + s.Name }

// buildPlugin writes the skills under dirs into a plugin directory in the
// run directory and returns that directory and the skills in it, by name.
// With no skill it writes nothing and returns "". What a skill may be, and
// why the files are generated and not copied, is skill.Load's to say.
func buildPlugin(runDir string, dirs []string) (string, []skill.Skill, error) {
	files, err := skill.Load(dirs)
	if err != nil {
		return "", nil, fmt.Errorf("claude code launch: %w", err)
	}
	if len(files) == 0 {
		return "", nil, nil
	}
	root := filepath.Join(runDir, pluginDir)
	if err := os.RemoveAll(root); err != nil {
		return "", nil, err
	}
	manifest, err := json.Marshal(map[string]string{
		"name": pluginName, "description": "skills saasy hands a builder run", "version": "1.0.0",
	})
	if err != nil {
		return "", nil, err
	}
	skills := make([]skill.Skill, 0, len(files))
	out := map[string][]byte{filepath.Join(".claude-plugin", "plugin.json"): manifest}
	for _, f := range files {
		skills = append(skills, f.Skill)
		out[filepath.Join("skills", f.Name, skill.FileName)] = f.Content
	}
	for name, content := range out {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "", nil, err
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			return "", nil, err
		}
	}
	return root, skills, nil
}

// skillList is the text that tells the model which skills it has. The
// vendor's own list reaches the model by a route the launcher keeps closed
// (attachments), so the runner says it in the system prompt.
func skillList(skills []skill.Skill) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n## Skills\n\nThese skills are available in this session. Each is a short pointer to a document or a procedure. ")
	b.WriteString("To use one, call the " + skillTool + " tool with the skill's name exactly as written here.\n\n")
	for _, s := range skills {
		b.WriteString("- `" + callName(s) + "`: " + s.Description + "\n")
	}
	return b.String()
}
