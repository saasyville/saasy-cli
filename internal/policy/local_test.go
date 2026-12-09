package policy

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The vendor's local settings file is judged key by key by the floor's own
// rule, never against the rendered file. Each key the floor holds passes at
// the value the floor allows and is named at any other, null, a number, and a
// string among them: each boolean at the floor's value,
// sandbox.filesystem.disabled at false, and disableBypassPermissionsMode at
// "disable"; sandbox.excludedCommands passes empty and is named with an entry
// or as anything but a list. A starting mode is not judged, the launch's flag
// setting it; a held key spelled in another case is not read, as the vendor
// does not read it; a key on the way that is no object is named in place of
// those under it, each once; a file that is not one JSON object is an error;
// and the built-in settings, read as a local file, lift nothing.
func TestTheLocalFileIsJudgedByTheFloorsOwnRule(t *testing.T) {
	lifts := func(raw string) []string {
		t.Helper()
		got, err := LocalLifts([]byte(raw))
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		return got
	}
	other := map[string]string{"true": "false", "false": "true", `"disable"`: `"allow"`, "[]": `["go *"]`}
	for _, held := range architectHeld {
		name := strings.Join(held.key, ".")
		if got := lifts(nested(held.key, held.floor)); len(got) != 0 {
			t.Errorf("%s at the floor's value %s: named %q", name, held.floor, got)
		}
		for _, value := range []string{other[held.floor], "null", "1", `"x"`} {
			if got := lifts(nested(held.key, value)); !slices.Equal(got, []string{name}) {
				t.Errorf("%s at %s: named %q, want it alone", name, value, got)
			}
		}
	}

	for raw, want := range map[string][]string{
		`{"permissions": {"defaultMode": "plan"}}`:         nil,
		`{"sandbox": {"filesystem": {"disabled": false}}}`: nil,
		`{"sandbox": {"filesystem": {"disabled": true}}}`:  {"sandbox.filesystem.disabled"},
		`{"sandbox": {"excludedCommands": []}}`:            nil,
		`{"sandbox": {"excludedCommands": ["go *"]}}`:      {"sandbox.excludedCommands"},
		`{"sandbox": {"Enabled": false, "ExcludedCommands": ["go *"]}, "permissions": {"DisableBypassPermissionsMode": "allow"}}`: nil,
		`{"Sandbox": {"enabled": false}}`: nil,
		`{"sandbox": true}`:               {"sandbox"},
		`{"sandbox": {"filesystem": [], "enabled": true}, "permissions": null}`:                                               {"sandbox.filesystem", "permissions"},
		`{"sandbox": {"enabled": false, "excludedCommands": ["go *"]}, "permissions": {"allow": ["Bash(go *)"], "deny": []}}`: {"sandbox.enabled", "sandbox.excludedCommands"},
	} {
		if got := lifts(raw); !slices.Equal(got, want) {
			t.Errorf("%s: named %q, want %q", raw, got, want)
		}
	}
	for _, raw := range []string{`{"sandbox": `, `[]`, `null`, `{} {}`} {
		if _, err := LocalLifts([]byte(raw)); err == nil {
			t.Errorf("%s: judged", raw)
		}
	}

	builtin, err := os.ReadFile(filepath.Join("testdata", "architect-settings.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := lifts(string(builtin)); len(got) != 0 {
		t.Errorf("the built-in settings, read as a local file, name %q", got)
	}
}

// nested is a settings file that sets the key, by the names on its way down,
// to value, written as JSON.
func nested(key []string, value string) string {
	for i := len(key) - 1; i >= 0; i-- {
		value = fmt.Sprintf("{%q: %s}", key[i], value)
	}
	return value
}
