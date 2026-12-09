package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// saasyOnThePath puts another saasy first on the PATH, which leaves a mark
// when it is run, and returns whether it was. Not parallel: it sets the
// environment.
func saasyOnThePath(t *testing.T) (ran func() bool) {
	t.Helper()
	bin, mark := t.TempDir(), filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(filepath.Join(bin, "saasy"), []byte("#!/bin/sh\n: > '"+mark+"'\nexit 64\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() bool { _, err := os.Stat(mark); return err == nil }
}

// isOwnFile reports whether path is the running binary's own file by its
// absolute path, or a link to that file.
func isOwnFile(t *testing.T, path string) bool {
	t.Helper()
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(path)
	return filepath.IsAbs(path) && err == nil && real == self
}

// A Claude Builder's run starts saasy by the running binary's own file, the
// launcher given none, never by a saasy the PATH finds: with another first
// on the PATH, each hook of the session's settings, the bridge's server, the
// boundary check, and the start that sweeps after the session name the test
// binary's file, a row each, and the other is never run. The sandbox runtime
// stands in as it records what it was asked to start, and starts the stand-in
// saasy in its place.
func TestARunStartsSaasyByItsOwnFileNeverByThePath(t *testing.T) {
	l, spec, _ := fixture(t, "", 0)
	ran := saasyOnThePath(t)
	standIn, mine := l.Saasy, t.TempDir()
	l.Saasy = ""
	srt := filepath.Join(t.TempDir(), "srt")
	wrapper := "#!/bin/sh\nprintf '%s\\t%s\\n' \"$4\" \"$5\" >> '" + filepath.Join(mine, "started") + "'\n" +
		"case \"$5\" in confine-check|start-in) s=\"$2\"; shift 4; exec '" + l.Sandbox + "' --settings \"$s\" -- '" + standIn + "' \"$@\";; esac\n" +
		"exec '" + l.Sandbox + "' \"$@\"\n"
	if err := os.WriteFile(srt, []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	l.Sandbox = srt
	l.Binary, _ = vendorScript(t, "prev=\nfor a in \"$@\"; do if [ \"$prev\" = --mcp-config ]; then cp \"$a\" '"+filepath.Join(mine, "mcp.json")+"'; fi; prev=\"$a\"; done\ncat '"+streamFixture(t)+"'\n")
	spec.BridgeToken = "token-9f2c1d"
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatalf("Launch: %v", err)
	}

	var settings struct {
		Hooks map[string][]struct{ Hooks []struct{ Command string } }
	}
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(spec.RunDir, "settings.json"))), &settings); err != nil {
		t.Fatal(err)
	}
	hooks := 0
	for event, matchers := range settings.Hooks {
		for _, m := range matchers {
			for _, h := range m.Hooks {
				hooks++
				word, _, _ := strings.Cut(strings.TrimPrefix(h.Command, "'"), "'")
				if !strings.HasPrefix(h.Command, "'") || !isOwnFile(t, word) {
					t.Errorf("a hook: the %s hook runs %q", event, h.Command)
				}
			}
		}
	}
	if hooks < 3 {
		t.Errorf("a hook: the settings hold %d hooks, want the guard, the size budget, and the marker's at least", hooks)
	}
	var mcp struct {
		Servers map[string]struct{ Command string } `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(mine, "mcp.json"))), &mcp); err != nil || !isOwnFile(t, mcp.Servers["saasy"].Command) {
		t.Errorf("the bridge's server: %+v, %v", mcp.Servers, err)
	}
	started := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(readFile(t, filepath.Join(mine, "started"))), "\n") {
		word, sub, _ := strings.Cut(line, "\t")
		started[sub]++
		if !isOwnFile(t, word) {
			t.Errorf("the sandbox runtime was asked to start %q for %s", word, sub)
		}
	}
	if started["confine-check"] == 0 || started["start-in"] == 0 {
		t.Errorf("the boundary check and the sweep's start: started %v", started)
	}
	if ran() {
		t.Error("the saasy first on the PATH was run")
	}
}
