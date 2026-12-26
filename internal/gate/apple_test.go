package gate

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/policy"
)

// homeSaid is the line the gate's stand-in saasy is given, here alone, to
// record the Foundation's home each stage's boundary check runs with.
const homeSaid = `confine-check) printf '%s\n' "${CFFIXED_USER_HOME-unset}" >> '{record}/foundation-home' ;;`

// Every stage of a gate whose Builder's charter turns on Apple's build
// tools, and every stage of a run on the base of such a Builder's, opens their five patterns in the user's temp folder to reading and
// writing in its sandbox settings, and its own foundation-home in its
// folder, which its commands get as CFFIXED_USER_HOME; its check tries the
// temp folder and its TemporaryItems, to list and to write; and it says at
// its start that the opt-in is on, the paths, the two promises weakened, that
// the folders are shared with the user's own Apple builds, the Xcode known to
// work, and its Foundation's home. Another Builder's stages open none of it,
// set no such variable, and say nothing. That a stage's boundary opens
// nothing else new is policy's
// TestAppleBuildToolsOpenFivePatternsAndNothingElse; the session's rows are
// claudecode's TestALaunchWithAppleBuildToolsOpensTheirFoldersAndFoundationsHome.
func TestAGateStageWithAppleBuildToolsOpensTheirFoldersAndSaysSo(t *testing.T) {
	defer func(was string) { policy.UserFolders = was }(policy.UserFolders)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	policy.UserFolders = base
	apple := policy.AppleTools{Temp: filepath.Join(base, "ab", "T")}
	saves := filepath.Join(apple.Temp, "TemporaryItems")
	if err := os.MkdirAll(saves, 0o700); err != nil {
		t.Fatal(err)
	}
	defer func(was *slog.Logger) { slog.SetDefault(was) }(slog.Default())

	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gated := func(f *fixture) (Report, bool) {
		rep := f.run(t)
		return rep, rep.Passed
	}
	onBase := func(f *fixture) (Report, bool) {
		verdict, rep := f.onBase(t)
		return rep, verdict == BaseMet
	}
	for _, c := range []struct {
		name  string
		on    bool
		call  func(f *fixture) (Report, bool)
		least int
	}{
		{"a gate with them on", true, gated, 2},
		{"a gate with them off", false, gated, 2},
		{"a run on the base with them on", true, onBase, 1},
		{"a run on the base with them off", false, onBase, 1},
	} {
		on := c.on
		f := newFixture(t, repoBase(), good)
		f.gate.Saasy = filepath.Join(t.TempDir(), "saasy")
		script := strings.NewReplacer("{record}", f.record, "{binary}", binary).Replace(strings.Replace(fakeSaasy, "confine-check) ;;", homeSaid, 1))
		if err := os.WriteFile(f.gate.Saasy, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		if on {
			f.spec.Apple = apple
		}
		var logged bytes.Buffer
		slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
		if rep, ok := c.call(f); !ok {
			t.Fatalf("%s should pass, or be met:%s", c.name, describe(rep))
		}

		raw, err := os.ReadFile(filepath.Join(f.record, "srt-calls"))
		if err != nil {
			t.Fatal(err)
		}
		stages := map[string]bool{}
		for _, settings := range strings.Fields(string(raw)) {
			stages[settings] = true
		}
		if len(stages) < c.least {
			t.Fatalf("%s ran %d stages", c.name, len(stages))
		}
		var homes []string
		for settings := range stages {
			var s struct {
				Filesystem struct{ AllowRead, AllowWrite []string }
			}
			body, err := os.ReadFile(settings)
			if err != nil || json.Unmarshal(body, &s) != nil {
				t.Fatalf("%s: %v", settings, err)
			}
			var under []string
			for _, path := range slices.Concat(s.Filesystem.AllowRead, s.Filesystem.AllowWrite) {
				if strings.HasPrefix(path, base) {
					under = append(under, path)
				}
			}
			want := []string{}
			if on {
				want = apple.Openings()
				want = slices.Concat(want, want)
			}
			if len(under) != len(want) || (on && !slices.Equal(under, want)) {
				t.Errorf("Apple's build tools on %v: %s opens under the user's folders:\n%s\nwant:\n%s", on, filepath.Base(settings), strings.Join(under, "\n"), strings.Join(want, "\n"))
			}
			home := filepath.Join(strings.TrimSuffix(settings, ".sandbox.json"), "foundation-home")
			if read, write := slices.Contains(s.Filesystem.AllowRead, home), slices.Contains(s.Filesystem.AllowWrite, home); read != on || write != on {
				t.Errorf("Apple's build tools on %v: %s opens the stage's Foundation's home to reading %v and writing %v", on, filepath.Base(settings), read, write)
			}
			if on && !strings.Contains(logged.String(), "foundation_home="+home) {
				t.Errorf("the stage of %s does not name its Foundation's home, %s:\n%s", filepath.Base(settings), home, logged.String())
			}
			homes = append(homes, home)
		}
		raw, err = os.ReadFile(filepath.Join(f.record, "foundation-home"))
		if err != nil {
			t.Fatal(err)
		}
		set := strings.Fields(string(raw))
		slices.Sort(set)
		slices.Sort(homes)
		if !on {
			homes = slices.Repeat([]string{"unset"}, len(stages))
		}
		if !slices.Equal(set, homes) {
			t.Errorf("Apple's build tools on %v: the stages' checks ran with CFFIXED_USER_HOME %q, want %q", on, set, homes)
		}
		if !on && strings.Contains(logged.String(), "foundation") {
			t.Errorf("a stage with Apple's build tools off names a Foundation's home:\n%s", logged.String())
		}

		args, _ := os.ReadFile(filepath.Join(f.record, "boundary-args"))
		for _, probe := range []string{"--denied-read\n" + apple.Temp + "\n", "--denied-read\n" + saves + "\n", "--closed-write\n" + apple.Temp + "\n", "--closed-write\n" + saves + "\n"} {
			if got := strings.Count(string(args), probe); on && got != len(stages) || !on && got != 0 {
				t.Errorf("Apple's build tools on %v: %d of %d stages' checks are handed %q", on, got, len(stages), probe)
			}
		}

		said := strings.Count(logged.String(), "apple_build_tools is on: "+strings.Join(apple.Openings(), ", "))
		weakens := strings.Count(logged.String(), "which weakens two promises: a run reaches only its own folders, and a gate stage's temp folders are its own; the folders are shared with the user's own Apple builds, which run outside any boundary, and are known to work with Xcode 27.2, another Xcode possibly needing a newer saasy")
		if on && (said != len(stages) || weakens != len(stages)) || !on && said+weakens != 0 {
			t.Errorf("Apple's build tools on %v: %d of %d stages said so:\n%s", on, said, len(stages), logged.String())
		}
		if t.Failed() {
			t.Fatalf("seen in the stages of %s", c.name)
		}
	}
}
