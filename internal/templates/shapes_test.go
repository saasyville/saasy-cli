package templates

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// A preset's name is at most 64 characters: a file under presets/ named in 64
// is a preset's, which a charter may override, and one named in 65 is none.
// The name as a Builder's policy is policy's test of this name.
func TestAPresetsNameIsAtMost64Characters(t *testing.T) {
	for n, want := range map[int]bool{1: true, 64: true, 65: false} {
		name := strings.Repeat("a", n)
		file := PresetDir + name + PresetSuffix
		got, ok := PresetName(file)
		if ok != want || (ok && got != name) || Overridable(file) != want {
			t.Errorf("a preset's file named in %d characters: PresetName %q, %v, Overridable %v; want %v", n, got, ok, Overridable(file), want)
		}
	}
}

// The built-in hooks fragment, rendered with no data, runs saasy's guard
// before a Bash, Write, Edit, or MultiEdit call and the size hook after a
// Write, Edit, or MultiEdit, each given 10 seconds, and nothing else.
func TestTheHooksFragmentRunsTheGuardBeforeACallAndTheSizeHookAfterAnEdit(t *testing.T) {
	out, err := Render(Set{}, HooksFile, Data{})
	if err != nil {
		t.Fatal(err)
	}
	type hook struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	type matched struct {
		Matcher string `json:"matcher"`
		Hooks   []hook `json:"hooks"`
	}
	var got struct {
		Hooks map[string][]matched `json:"hooks"`
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("the hooks fragment: %v\n%s", err, out)
	}
	want := map[string][]matched{
		"PreToolUse":  {{Matcher: "Bash|Write|Edit|MultiEdit", Hooks: []hook{{Type: "command", Command: "saasy hook guard", Timeout: 10}}}},
		"PostToolUse": {{Matcher: "Write|Edit|MultiEdit", Hooks: []hook{{Type: "command", Command: "saasy hook size-budget", Timeout: 10}}}},
	}
	if !reflect.DeepEqual(got.Hooks, want) {
		t.Errorf("the hooks fragment holds %+v, want %+v", got.Hooks, want)
	}
}

// The budgets' reader refuses a tier with no name, and a path that is no
// pattern, naming the tier and the path.
func TestTheBudgetsRefuseATierWithNoNameAndAPathThatIsNoPattern(t *testing.T) {
	for body, want := range map[string]string{
		"[[tier]]\nlines = 100\npaths = [\"x\"]\n":                                                       "tier 1 needs a name",
		"[[tier]]\nname = \"\"\nlines = 100\npaths = [\"x\"]\n":                                          "tier 1 needs a name",
		"[[tier]]\nname = \"a\"\nlines = 100\npaths = [\"x\"]\n\n[[tier]]\nlines = 9\npaths = [\"y\"]\n": "tier 2 needs a name",
		"[[tier]]\nname = \"a\"\nlines = 100\npaths = [\"[\"]\n":                                         `tier a: "[" is not a pattern`,
		"[[tier]]\nname = \"a\"\nlines = 100\npaths = [\"x\", \"specs/[a-\"]\n":                          `tier a: "specs/[a-" is not a pattern`,
	} {
		if b, err := ParseBudgets([]byte(body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseBudgets(%q) = %+v, %v; want %q", body, b, err, want)
		}
	}
}

// A template's json writes a list with nothing in it as [], never null, which
// a settings schema refuses: a list the data leaves unset, one set empty, and
// one paths makes of nothing alike.
func TestJSONWritesAnEmptyListAsAnEmptyArray(t *testing.T) {
	const text = "{{json .Grants}} {{json .Floor.Reads}} {{json .Defaults.Ask}} {{json (paths)}}"
	for name, data := range map[string]Data{
		"unset": {},
		"empty": {Grants: []string{}, Floor: Floor{Reads: []string{}}, Defaults: Defaults{Ask: []string{}}},
	} {
		if out, err := RenderText("settings.json.tmpl", []byte(text), data); err != nil || string(out) != "[] [] [] []" {
			t.Errorf("the lists %s: %q, %v", name, out, err)
		}
	}
	if out, err := RenderText("settings.json.tmpl", []byte(text), Data{Grants: []string{`/a "b"`}}); err != nil || string(out) != `["/a \"b\""] [] [] []` {
		t.Errorf("a list holding one path: %q, %v", out, err)
	}
}
