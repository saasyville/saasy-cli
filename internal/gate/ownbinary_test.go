package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The gate starts saasy by the running binary's own file, given none, never
// by a saasy the PATH finds: with another first on the PATH, each gate
// command and each boundary check the sandbox runtime is asked to start
// names the test binary's file, and the other is never run. The runtime
// stands in as it records what it was asked to start, and starts the
// stand-in saasy in its place.
func TestTheGateStartsSaasyByItsOwnFileNeverByThePath(t *testing.T) {
	f := newFixture(t, repoBase(), func(tip map[string]string) {
		tip["greeting.txt"] = "hello world\n"
		tip["strong_test.sh"] = "grep -q world greeting.txt\n"
	})
	bin, mark := t.TempDir(), filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(filepath.Join(bin, "saasy"), []byte("#!/bin/sh\n: > '"+mark+"'\nexit 64\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		t.Fatal(err)
	}
	standIn, started := f.gate.Saasy, filepath.Join(t.TempDir(), "started")
	f.gate.Saasy = ""
	srt := filepath.Join(t.TempDir(), "srt")
	wrapper := "#!/bin/sh\nprintf '%s\\t%s\\n' \"$4\" \"$5\" >> '" + started + "'\n" +
		"case \"$5\" in confine-check|gate-exec) s=\"$2\"; shift 4; exec '" + f.gate.Sandbox + "' --settings \"$s\" -- '" + standIn + "' \"$@\";; esac\n" +
		"exec '" + f.gate.Sandbox + "' \"$@\"\n"
	if err := os.WriteFile(srt, []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	f.gate.Sandbox = srt
	if rep := f.run(t); !rep.Passed {
		t.Fatalf("the gate should pass:%s", describe(rep))
	}
	raw, err := os.ReadFile(started)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		word, sub, _ := strings.Cut(line, "\t")
		seen[sub]++
		if real, err := filepath.EvalSymlinks(word); !filepath.IsAbs(word) || err != nil || real != self {
			t.Errorf("the sandbox runtime was asked to start %q for %s", word, sub)
		}
	}
	if seen[ExecCommand] == 0 || seen["confine-check"] == 0 {
		t.Errorf("the gate commands and the boundary checks: started %v", seen)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the saasy first on the PATH was run")
	}
}
