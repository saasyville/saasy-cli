package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/saasyville/saasy-cli/internal/safefs"
	"github.com/saasyville/saasy-cli/internal/templates"
)

// Preset is a per-toolchain command preset: what a builder on that toolchain
// may run, and what makes the toolchain work offline inside its clone. It is
// built in, or the Chief's own in the project's charter, which the architect
// session cannot write.
type Preset struct {
	Name string `toml:"name"`
	// Allow are the vendor permission rules for commands the builder may
	// run. Everything else is denied.
	Allow []string `toml:"allow"`
	// Prefetch are commands the daemon runs unsandboxed in its own checkout
	// before a launch, so the builder never needs the network. Each is
	// split on spaces and run directly; there is no shell.
	Prefetch []string `toml:"prefetch"`
	// PrefetchEnv are extra variables for the prefetch commands only.
	PrefetchEnv map[string]string `toml:"prefetch_env"`
	// Env are variables for the builder's session.
	Env map[string]string `toml:"env"`
	// ReadPaths are mounted read-only into the sandbox; WritePaths are
	// writable beyond the clone.
	ReadPaths  []string `toml:"read_paths"`
	WritePaths []string `toml:"write_paths"`
	// Hosts are the only network hosts sandboxed commands may reach. Empty
	// means no network at all.
	Hosts []string `toml:"hosts"`
	// LocalBinding lets tests bind local ports.
	LocalBinding bool `toml:"local_binding"`
}

// Vars are the placeholders a preset may use in env values and paths.
type Vars struct {
	Home  string // {home}
	Run   string // {run}: this run's directory under ~/.saasy/runs
	Clone string // {clone}: the builder's clone
	// {cache}: the project's own dependency cache, which the prefetch fills
	// and the project's builders read. A builder is not given the user's own
	// caches under {home}: those hold what every other project fetched.
	Cache string
}

// LoadPreset reads presets/<name>.toml: the project's own, from its charter,
// when the Set has one, the embedded one otherwise.
func LoadPreset(s templates.Set, name string) (Preset, error) {
	if _, ok := templates.PresetName(templates.PresetDir + name + templates.PresetSuffix); !ok {
		return Preset{}, fmt.Errorf("policy preset name %q must be a plain name such as go: lower-case letters, digits, dashes, and underscores", name)
	}
	raw, _, err := templates.Read(s, templates.PresetDir+name+templates.PresetSuffix)
	if err != nil {
		return Preset{}, fmt.Errorf("builder policy %q: no preset presets/%s.toml, in the project's charter (under templates/) or in this saasy, which carries go", name, name)
	}
	return ParsePreset(name, raw)
}

// ParsePreset reads the text of presets/<name>.toml. Unknown keys are an
// error: a typo in a policy file must not silently mean "no rule".
func ParsePreset(name string, raw []byte) (Preset, error) {
	var preset Preset
	md, err := toml.Decode(string(raw), &preset)
	if err != nil {
		return Preset{}, fmt.Errorf("preset %s: %w", name, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, k := range undecoded {
			keys = append(keys, k.String())
		}
		sort.Strings(keys)
		return Preset{}, fmt.Errorf("preset %s has keys saasy does not know: %s", name, strings.Join(keys, ", "))
	}
	if preset.Name != name {
		return Preset{}, fmt.Errorf("preset file presets/%s.toml names itself %q", name, preset.Name)
	}
	return preset, nil
}

// OutsideClone refuses an expanded preset whose read or write paths lie in
// the clone, judged on the paths as written. A launcher calls it before it
// creates or resolves any of them: the clone holds what a repo committed, and
// a path in it could be a link that leads a folder made with the user's
// rights, or a rule, to wherever the link points. Confine refuses such a
// path too, but only after it has been resolved.
func (p Preset) OutsideClone(clone string) error {
	clone = filepath.Clean(clone)
	for _, path := range concat(p.ReadPaths, p.WritePaths) {
		if within(clone, filepath.Clean(path)) {
			return fmt.Errorf("policy: preset %s names %s, inside %s; the clone is open already, and a path in it could be a link the repo committed", p.Name, path, clone)
		}
	}
	return nil
}

// Expand replaces {home}, {run}, {clone}, and {cache} in env values and paths.
// Any other placeholder is an error, and every path must come out absolute:
// generated settings carry absolute paths only.
func (p Preset) Expand(v Vars) (Preset, error) {
	for name, dir := range map[string]string{"home": v.Home, "run": v.Run, "clone": v.Clone, "cache": v.Cache} {
		if !filepath.IsAbs(dir) {
			return Preset{}, fmt.Errorf("preset %s: {%s} is %q, which is not an absolute path", p.Name, name, dir)
		}
	}
	repl := strings.NewReplacer("{home}", v.Home, "{run}", v.Run, "{clone}", v.Clone, "{cache}", v.Cache)
	expand := func(what, s string) (string, error) {
		out := repl.Replace(s)
		if strings.ContainsAny(out, "{}") {
			return "", fmt.Errorf("preset %s: %s %q uses a placeholder other than {home}, {run}, {clone}, {cache}", p.Name, what, s)
		}
		return out, nil
	}
	out := p
	out.Env = make(map[string]string, len(p.Env))
	for k, val := range p.Env {
		e, err := expand("env "+k, val)
		if err != nil {
			return Preset{}, err
		}
		out.Env[k] = e
	}
	out.PrefetchEnv = make(map[string]string, len(p.PrefetchEnv))
	for k, val := range p.PrefetchEnv {
		e, err := expand("prefetch_env "+k, val)
		if err != nil {
			return Preset{}, err
		}
		out.PrefetchEnv[k] = e
	}
	paths := func(what string, in []string) ([]string, error) {
		res := make([]string, 0, len(in))
		for _, s := range in {
			e, err := expand(what, s)
			if err != nil {
				return nil, err
			}
			if !filepath.IsAbs(e) {
				return nil, fmt.Errorf("preset %s: %s %q must be an absolute path after expansion", p.Name, what, s)
			}
			res = append(res, filepath.Clean(e))
		}
		return res, nil
	}
	var err error
	if out.ReadPaths, err = paths("read_paths entry", p.ReadPaths); err != nil {
		return Preset{}, err
	}
	if out.WritePaths, err = paths("write_paths entry", p.WritePaths); err != nil {
		return Preset{}, err
	}
	return out, nil
}

// GuardPresetFile is the file in a Codex run's directory that holds its
// preset's name and allow rules for the guard, which its command line names,
// since Codex clears a hook's environment; closed to writes, as the run
// directory is but for the paths Confine opens there.
const GuardPresetFile = "guard-preset.json"

// guardPresetMax bounds the file the guard reads.
const guardPresetMax = 1 << 20

// GuardPresetJSON is the text of GuardPresetFile for the preset p.
func GuardPresetJSON(p Preset) ([]byte, error) {
	for _, rule := range p.Allow {
		if err := checkAllowRule(rule); err != nil {
			return nil, fmt.Errorf("preset %s: %w", p.Name, err)
		}
	}
	return json.Marshal(struct {
		Name  string   `json:"name"`
		Allow []string `json:"allow"`
	}{p.Name, append([]string{}, p.Allow...)})
}

// ReadGuardPreset reads GuardPresetFile at path as the guard reads it: a
// plain file of at most guardPresetMax, one JSON object of the name and the
// allow rules alone, each rule of the shape a preset's are. Any other is an
// error, and the guard then knows no rule of the run's.
func ReadGuardPreset(path string) (Preset, error) {
	var p Preset
	if !filepath.IsAbs(path) {
		return p, fmt.Errorf("the run's preset file %q is not an absolute path", path)
	}
	raw, err := safefs.Read(path, guardPresetMax)
	if err != nil {
		return p, fmt.Errorf("the run's preset file cannot be read: %w", err)
	}
	var in struct {
		Name  string   `json:"name"`
		Allow []string `json:"allow"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.More() || in.Allow == nil {
		return p, errors.New("the run's preset file holds no preset's name and allow rules")
	}
	for _, rule := range in.Allow {
		if err := checkAllowRule(rule); err != nil {
			return p, fmt.Errorf("the run's preset file: %w", err)
		}
	}
	return Preset{Name: in.Name, Allow: in.Allow}, nil
}
