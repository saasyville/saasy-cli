package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/saasyville/saasy-cli/internal/policy"
	"github.com/saasyville/saasy-cli/internal/runner"
)

// appleFolders is a temp folder standing for the user's, made under a folder
// the test hands policy as where macOS keeps it, holding TemporaryItems.
func appleFolders(t *testing.T) policy.AppleTools {
	t.Helper()
	was := policy.UserFolders
	t.Cleanup(func() { policy.UserFolders = was })
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	policy.UserFolders = base
	a := policy.AppleTools{Temp: filepath.Join(base, "ab", "T")}
	if err := os.MkdirAll(filepath.Join(a.Temp, "TemporaryItems"), 0o700); err != nil {
		t.Fatal(err)
	}
	return a
}

// A launch with Apple's build tools on writes the sandbox runtime's settings
// with their five patterns open to reading and writing and Foundation's home
// in the run open to writing; makes that folder new and hands the session
// CFFIXED_USER_HOME at it; names both in the run's bounds, the home as
// Foundation's and not among the harness's own paths; and hands its
// boundary check the temp folder and its TemporaryItems to list and to write,
// a launch whose check finds one of them open refused. A launch without them
// has none of it (TestLaunchPassesExactFlagsAndACleanEnvironment's
// environment, and policy's TestAppleBuildToolsOpenFivePatternsAndNothingElse).
func TestALaunchWithAppleBuildToolsOpensTheirFoldersAndFoundationsHome(t *testing.T) {
	apple := appleFolders(t)
	saves := filepath.Join(apple.Temp, "TemporaryItems")
	l, spec, record := fixture(t, stream(t), 0)
	spec.Apple = apple
	if _, err := l.Launch(t.Context(), spec); err != nil {
		t.Fatalf("Launch: %v", err)
	}

	home := filepath.Join(spec.RunDir, "foundation-home")
	if info, err := os.Stat(home); err != nil || !info.IsDir() {
		t.Errorf("Foundation's home %s was not made: %v", home, err)
	}
	if got := envOf(t, record)["CFFIXED_USER_HOME"]; got != home {
		t.Errorf("CFFIXED_USER_HOME = %q, want %q", got, home)
	}
	var settings struct {
		Filesystem struct{ AllowRead, AllowWrite []string }
	}
	if err := json.Unmarshal([]byte(recorded(t, record, "sandbox.json")), &settings); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"TemporaryDirectory.**", "swbuild.tmp.**", "TemporaryItems/NSIRD_xcodebuild_**", "TemporaryItems/NSIRD_swift-**", "TemporaryItems/NSIRD_SWBBuildService_**"} {
		opening := filepath.Join(apple.Temp, name)
		if !slices.Contains(settings.Filesystem.AllowRead, opening) || !slices.Contains(settings.Filesystem.AllowWrite, opening) {
			t.Errorf("the run's sandbox settings do not open %s to reading and writing: %+v", opening, settings.Filesystem)
		}
	}
	if !slices.Contains(settings.Filesystem.AllowWrite, home) {
		t.Errorf("Foundation's home is not open to writing: %v", settings.Filesystem.AllowWrite)
	}
	args := recorded(t, record, "boundary-args")
	for _, want := range []string{
		"--denied-read\n" + apple.Temp + "\n", "--denied-read\n" + saves + "\n", "--closed-write\n" + apple.Temp + "\n", "--closed-write\n" + saves + "\n",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("the boundary check is not handed %q:\n%s", want, args)
		}
	}
	bounds := readFile(t, filepath.Join(spec.RunDir, "instructions.md"))
	for _, want := range []string{
		"; and, for Apple's build tools, in the run directory at `" + home + "` as well, Foundation's home, which `CFFIXED_USER_HOME` names,",
		"and in the user's temp folder, at `" + filepath.Join(apple.Temp, "TemporaryDirectory.**") + "`",
	} {
		if !strings.Contains(bounds, want) {
			t.Errorf("the run's bounds do not say %s:\n%s", want, bounds)
		}
	}
	if harness, _, _ := strings.Cut(bounds, "where the harness keeps its own state"); strings.Contains(harness[strings.LastIndex(harness, "\n")+1:], home) {
		t.Errorf("the run's bounds name Foundation's home where the harness keeps its own state:\n%s", bounds)
	}

	l, spec, record = fixture(t, stream(t), 0)
	spec.Apple = apple
	if err := os.WriteFile(filepath.Join(record, "boundary-set"), []byte("read-denied:"+saves+"\topen\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "the boundary did not hold: read-denied:"+saves) {
		t.Errorf("a launch whose check listed TemporaryItems: %v", err)
	}
	if _, err := os.Stat(filepath.Join(record, "started-as")); err == nil {
		t.Error("the vendor CLI was started past an open probe")
	}
}

// CFFIXED_USER_HOME is refused from a preset's env and prefetch_env and from
// a Builder's extra variables, of a launch with Apple's build tools off as
// with them on, by name, and no vendor CLI is started.
func TestALaunchRefusesFoundationsHomeFromAPresetOrABuilder(t *testing.T) {
	apple := appleFolders(t)
	for source, set := range map[string]func(*runner.RunSpec){
		"the builder's extra environment": func(s *runner.RunSpec) { s.ExtraEnv = map[string]string{"CFFIXED_USER_HOME": "/tmp/h"} },
		"preset go sets":                  func(s *runner.RunSpec) { s.Preset.Env = map[string]string{"CFFIXED_USER_HOME": "/tmp/h"} },
		"preset go, prefetch_env":         func(s *runner.RunSpec) { s.Preset.PrefetchEnv = map[string]string{"CFFIXED_USER_HOME": "/tmp/h"} },
	} {
		for _, on := range []bool{false, true} {
			l, spec, record := fixture(t, stream(t), 0)
			if on {
				spec.Apple = apple
			}
			set(&spec)
			if _, err := l.Launch(t.Context(), spec); err == nil || !strings.Contains(err.Error(), source) || !strings.Contains(err.Error(), "sets CFFIXED_USER_HOME, which the run sets itself") {
				t.Errorf("%s, Apple's build tools on %v: want it refused by name, got %v", source, on, err)
			}
			if _, err := os.Stat(filepath.Join(record, "started-as")); err == nil {
				t.Errorf("%s, Apple's build tools on %v: the vendor CLI was started", source, on)
			}
		}
	}
}
