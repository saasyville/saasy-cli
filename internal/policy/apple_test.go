package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
)

// The user's temp folder, as macOS keeps it, for the rows below.
const testUserTemp = "/private/var/folders/ab/cdef0123/T"

var testApple = AppleTools{Temp: testUserTemp}

// The five openings, in the form the sandbox runtime keeps: name.**, which
// it leaves as a pattern, never name.*/**, whose trailing /** it strips from
// a write rule.
var testOpenings = []string{
	testUserTemp + "/TemporaryDirectory.**",
	testUserTemp + "/swbuild.tmp.**",
	testUserTemp + "/TemporaryItems/NSIRD_xcodebuild_**",
	testUserTemp + "/TemporaryItems/NSIRD_swift-**",
	testUserTemp + "/TemporaryItems/NSIRD_SWBBuildService_**",
}

// filesystem is a sandbox runtime settings file's read and write lists.
func filesystem(t *testing.T, c Confinement) (read, write []string) {
	t.Helper()
	raw, err := SandboxRuntimeSettings(c)
	if err != nil {
		t.Fatal(err)
	}
	var s sandboxRuntime
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s.Filesystem.AllowRead, s.Filesystem.AllowWrite
}

// under are the entries of list that are, or lie in, one of the user's
// folders.
func under(list []string) []string {
	var out []string
	for _, path := range list {
		if strings.HasPrefix(path, "/private/var/folders") || strings.HasPrefix(path, "/var/folders") {
			out = append(out, path)
		}
	}
	return out
}

// With Apple's build tools on, a session's boundary and a gate stage's, as
// the sandbox runtime's settings file writes them, open the five patterns
// under the user's temp folder to reading and writing, in the name.** form,
// and nothing else under the user's folders, the temp folder itself staying
// closed; beside them a session's opens Foundation's home in the run to
// writing, and a stage's its own in the stage's folder to reading and
// writing, and nothing else is new. Any other run opens none of it. The
// charter's key is charter's
// TestACharterTakesAppleBuildToolsForAClaudeBuilderOnMacOS, a launch's
// settings file claudecode's
// TestALaunchWithAppleBuildToolsOpensTheirFoldersAndFoundationsHome, and a
// stage's gate's TestAGateStageWithAppleBuildToolsOpensTheirFoldersAndSaysSo.
func TestAppleBuildToolsOpenFivePatternsAndNothingElse(t *testing.T) {
	sessionHome, stageHome := testRun+"/foundation-home", testStage+"/foundation-home"
	withHome := func(home string) []string {
		return slices.Sorted(slices.Values(append([]string{home}, testOpenings...)))
	}
	for _, c := range []struct {
		name                  string
		confine               func(on bool) (Confinement, error)
		addedRead, addedWrite []string
	}{
		{"a session", func(on bool) (Confinement, error) {
			p := fixture(t)
			if on {
				p.Apple, p.FoundationHome = testApple, sessionHome
			}
			return Confine(p)
		}, slices.Sorted(slices.Values(testOpenings)), withHome(sessionHome)},
		{"a stage", func(on bool) (Confinement, error) {
			g := gateFixture(t)
			if on {
				g.Apple, g.FoundationHome = testApple, stageHome
			}
			return ConfineGate(g)
		}, withHome(stageHome), withHome(stageHome)},
	} {
		off, err := c.confine(false)
		if err != nil {
			t.Fatal(err)
		}
		offRead, offWrite := filesystem(t, off)
		if got := under(append(offRead, offWrite...)); len(got) != 0 {
			t.Errorf("%s without Apple's build tools opens %v", c.name, got)
		}
		on, err := c.confine(true)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		read, write := filesystem(t, on)
		if got := under(read); !slices.Equal(got, testOpenings) {
			t.Errorf("%s reads under the user's folders:\n%s\nwant exactly:\n%s", c.name, strings.Join(got, "\n"), strings.Join(testOpenings, "\n"))
		}
		if got := under(write); !slices.Equal(got, testOpenings) {
			t.Errorf("%s writes under the user's folders:\n%s\nwant exactly:\n%s", c.name, strings.Join(got, "\n"), strings.Join(testOpenings, "\n"))
		}
		if !contains(on.DenyRead, "/private/var/folders") || !contains(on.DenyRead, "/var/folders") {
			t.Errorf("%s: the user's folders are closed around the openings: %v", c.name, on.DenyRead)
		}
		added := func(now, was []string) []string {
			var out []string
			for _, path := range now {
				if !contains(was, path) {
					out = append(out, path)
				}
			}
			return slices.Sorted(slices.Values(out))
		}
		if got := added(read, offRead); !slices.Equal(got, c.addedRead) {
			t.Errorf("%s opens to reading beside the run without:\n%s\nwant exactly:\n%s", c.name, strings.Join(got, "\n"), strings.Join(c.addedRead, "\n"))
		}
		if got := added(write, offWrite); !slices.Equal(got, c.addedWrite) {
			t.Errorf("%s opens to writing beside the run without:\n%s\nwant exactly:\n%s", c.name, strings.Join(got, "\n"), strings.Join(c.addedWrite, "\n"))
		}
	}
	for what, home := range map[string]string{
		"at the stage's folder": testStage, "at its checkout": testCheckout, "in the run directory": sessionHome,
		"in another stage's folder": testRun + "/gate/base/foundation-home",
	} {
		g := gateFixture(t)
		g.Apple, g.FoundationHome = testApple, home
		if _, err := ConfineGate(g); err == nil || !strings.Contains(err.Error(), "Foundation's home") {
			t.Errorf("a stage's Foundation's home %s: %v", what, err)
		}
	}
	g := gateFixture(t)
	g.FoundationHome = stageHome
	if _, err := ConfineGate(g); err == nil || !strings.Contains(err.Error(), "Foundation's home") {
		t.Errorf("a stage's Foundation's home with Apple's build tools off: %v", err)
	}

	for what, change := range map[string]func(*AppleTools){
		"a temp folder outside the user's folders":  func(a *AppleTools) { a.Temp = "/tmp/T" },
		"the user's folders whole as the temp":      func(a *AppleTools) { a.Temp = "/private/var/folders" },
		"a temp folder by its link":                 func(a *AppleTools) { a.Temp = "/var/folders/ab/cdef0123/T" },
		"a relative temp folder":                    func(a *AppleTools) { a.Temp = "ab/cdef0123/T" },
		"a temp folder that climbs out":             func(a *AppleTools) { a.Temp = testUserTemp + "/../../../../../../tmp" },
		"a temp folder holding a pattern character": func(a *AppleTools) { a.Temp = "/private/var/folders/ab/*/T" },
	} {
		apple := testApple
		change(&apple)
		p, g := fixture(t), gateFixture(t)
		p.Apple, p.FoundationHome, g.Apple = apple, testRun+"/foundation-home", apple
		if c, err := Confine(p); err == nil || len(c.AllowWrite) != 0 {
			t.Errorf("a session with %s: %v, writes %v", what, err, c.AllowWrite)
		}
		if _, err := ConfineGate(g); err == nil {
			t.Errorf("a stage with %s is not refused", what)
		}
	}
	for what, change := range map[string]func(*Policy){
		"Foundation's home with Apple's build tools off": func(p *Policy) { p.Apple = AppleTools{} },
		"Foundation's home at the bridge's folder":       func(p *Policy) { p.FoundationHome = testRun + "/bridge" },
		"Foundation's home at the run directory":         func(p *Policy) { p.FoundationHome = testRun },
		"Foundation's home outside the run directory":    func(p *Policy) { p.FoundationHome = testTmp + "/foundation-home" },
	} {
		p := fixture(t)
		p.Apple, p.FoundationHome = testApple, testRun+"/foundation-home"
		change(&p)
		if _, err := Confine(p); err == nil || !strings.Contains(err.Error(), "Foundation's home") {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// userTempAt is a temp folder made under a scratch folder of the test's own,
// standing for the user's, with TemporaryItems in it where saves is set.
func userTempAt(t *testing.T, saves bool) AppleTools {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := AppleTools{Temp: filepath.Join(base, "T")}
	if err := os.Mkdir(a.Temp, 0o700); err != nil {
		t.Fatal(err)
	}
	if saves {
		if err := os.Mkdir(filepath.Join(a.Temp, "TemporaryItems"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return a
}

// With Apple's build tools on, a session's check and a stage's try, beside
// their own probes, listing and writing the user's temp folder outside the
// five patterns and its TemporaryItems outside the three tools' folders, and
// nothing more: no read of a file, and nothing of another of the user's
// folders. Run with no boundary around it each is open, and confine-check
// takes every one of them. Every other run tries none. claudecode's
// TestALaunchWithAppleBuildToolsOpensTheirFoldersAndFoundationsHome hands
// them to a launch's check.
func TestAppleBuildToolsChecksTryTheirNeighbours(t *testing.T) {
	apple := userTempAt(t, true)
	saves := filepath.Join(apple.Temp, "TemporaryItems")
	p, g := fixture(t), gateFixture(t)
	sessionOff, err := p.SelfTest("/canary")
	if err != nil {
		t.Fatal(err)
	}
	stageOff, err := g.SelfTest("/canary")
	if err != nil {
		t.Fatal(err)
	}
	p.Apple, g.Apple = apple, apple
	session, err := p.SelfTest("/canary")
	if err != nil {
		t.Fatal(err)
	}
	stage, err := g.SelfTest("/canary")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{probeDeniedRead + apple.Temp, probeDeniedRead + saves, probeClosedWrite + apple.Temp, probeClosedWrite + saves}
	for name, c := range map[string]struct{ on, off SelfTest }{"a session's": {session, sessionOff}, "a stage's": {stage, stageOff}} {
		var added []string
		for _, probe := range c.on.Expected() {
			if !contains(c.off.Expected(), probe) {
				added = append(added, probe)
			}
		}
		slices.Sort(added)
		if wanted := slices.Sorted(slices.Values(want)); !slices.Equal(added, wanted) {
			t.Errorf("%s check adds:\n%s\nwant exactly:\n%s", name, strings.Join(added, "\n"), strings.Join(wanted, "\n"))
		}
		for _, probe := range c.off.Expected() {
			if strings.Contains(probe, apple.Temp) {
				t.Errorf("%s check without Apple's build tools tries %s", name, probe)
			}
		}
	}

	// TemporaryItems is listed and written whatever stands there when the
	// check is built: the run made it before its claim (MakeTemporaryItems).
	bare := userTempAt(t, false)
	p.Apple = bare
	s, err := p.SelfTest("/canary")
	if err != nil {
		t.Fatal(err)
	}
	for _, probe := range []string{probeDeniedRead + filepath.Join(bare.Temp, "TemporaryItems"), probeClosedWrite + filepath.Join(bare.Temp, "TemporaryItems")} {
		if !contains(s.Expected(), probe) {
			t.Errorf("with nothing in the temp folder, %s is not tried", probe)
		}
	}

	// No boundary around this test: every probe of the temp folder is open,
	// and confine-check reports each once.
	check := SelfTest{DeniedRead: []string{apple.Temp, saves}, ClosedWrite: []string{apple.Temp, saves}}
	for _, r := range check.Run() {
		if strings.Contains(r.Probe, apple.Temp) && r.Held {
			t.Errorf("%s held with no boundary: %s", r.Probe, r.Detail)
		}
	}
	var stdout bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &stdout})
	root.SetArgs(append([]string{CheckCommand}, session.Args()...))
	if err := root.Execute(); err != nil {
		t.Fatalf("%s: %v", CheckCommand, err)
	}
	if err := CheckReport(stdout.String(), session.Expected()); err == nil || !strings.Contains(err.Error(), "the boundary did not hold") {
		t.Errorf("want a complete report with open probes, got %v", err)
	}
	if !strings.Contains(stdout.String(), reportPrefix+probeDeniedRead+saves+"\topen\t") {
		t.Errorf("the report does not say TemporaryItems was listed:\n%s", stdout.String())
	}
}

// The user's temp folder is macOS's answer with its links resolved, a folder
// inside the user's folders; a run is refused where it cannot be asked for,
// is no absolute path, is not there, is no folder, or lies elsewhere. No
// other folder is asked for.
func TestResolveAppleToolsResolvesTheUsersTempFolderOrRefusesTheRun(t *testing.T) {
	defer func(folders string, ask func() (string, error)) { UserFolders, userTemp = folders, ask }(UserFolders, userTemp)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	UserFolders = filepath.Join(base, "folders")
	real := filepath.Join(UserFolders, "ab", "cdef0123")
	if err := os.MkdirAll(filepath.Join(real, "T"), 0o700); err != nil {
		t.Fatal(err)
	}
	// macOS answers through /var, a link to /private/var.
	link := filepath.Join(base, "var")
	if err := os.Symlink(UserFolders, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	answer := link + "/ab/cdef0123/T/\n"
	userTemp = func() (string, error) { return answer, nil }
	got, err := ResolveAppleTools()
	if err != nil || got != (AppleTools{Temp: filepath.Join(real, "T")}) {
		t.Fatalf("ResolveAppleTools = %+v, %v", got, err)
	}

	for what, c := range map[string]struct{ temp, want string }{
		"a folder that is not there": {link + "/ab/cdef0123/X", "cannot be resolved"},
		"a file":                     {link + "/ab/cdef0123/file", "is no folder"},
		"no absolute path":           {"ab/cdef0123/T", "no absolute path"},
		"a folder elsewhere":         {base, "must be a plain absolute path inside"},
	} {
		answer = c.temp
		if got, err := ResolveAppleTools(); err == nil || !strings.Contains(err.Error(), c.want) || got.On() {
			t.Errorf("%s: %+v, %v; want a refusal holding %q", what, got, err, c.want)
		}
	}
	userTemp = func() (string, error) { return "", errors.New("getconf: no such variable") }
	if _, err := ResolveAppleTools(); err == nil || !strings.Contains(err.Error(), "cannot be asked for: getconf: no such variable") {
		t.Errorf("an answer that failed: %v", err)
	}
}

// Where nothing stands at TemporaryItems in the user's temp folder, it is
// made, a folder the user alone reads; a folder of the user's own there is
// taken as it is, its mode and what it holds kept; a file, a link, and a
// folder of another owner there are each refused and left as they were, a
// link's target never made. Off, nothing is made. The run's rows, refused
// before its claim, are run's
// TestARunWithAppleBuildToolsMakesTemporaryItemsBeforeItsClaim.
func TestARunMakesTemporaryItemsOrTakesTheUsersOwnAndRefusesTheRest(t *testing.T) {
	defer func(was func() int) { userID = was }(userID)
	if err := (AppleTools{}).MakeTemporaryItems(); err != nil {
		t.Errorf("with Apple's build tools off: %v", err)
	}

	made := userTempAt(t, false)
	if err := made.MakeTemporaryItems(); err != nil {
		t.Fatalf("with nothing there: %v", err)
	}
	if info, err := os.Lstat(filepath.Join(made.Temp, "TemporaryItems")); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Errorf("TemporaryItems as made: %v, %v; want a folder of mode 0700", info, err)
	}

	own := userTempAt(t, true)
	saves := filepath.Join(own.Temp, "TemporaryItems")
	if err := os.Chmod(saves, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(saves, "NSIRD_Notes_x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := own.MakeTemporaryItems(); err != nil {
		t.Errorf("a folder of the user's own: %v", err)
	}
	if info, err := os.Lstat(saves); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("a folder of the user's own is not taken as it is: %v, %v", info, err)
	}
	if _, err := os.Lstat(filepath.Join(saves, "NSIRD_Notes_x")); err != nil {
		t.Errorf("what the user's own folder held is gone: %v", err)
	}

	for what, c := range map[string]struct {
		plant func(path, elsewhere string) error
		want  string
	}{
		"a file":            {func(path, _ string) error { return os.WriteFile(path, []byte("x"), 0o600) }, "is no folder"},
		"a link to nothing": {func(path, elsewhere string) error { return os.Symlink(elsewhere, path) }, "is a link"},
		"a link to a folder of the user's own": {func(path, elsewhere string) error {
			if err := os.Mkdir(elsewhere+"-own", 0o700); err != nil {
				return err
			}
			return os.Symlink(elsewhere+"-own", path)
		}, "is a link"},
	} {
		a := userTempAt(t, false)
		path, elsewhere := filepath.Join(a.Temp, "TemporaryItems"), filepath.Join(filepath.Dir(a.Temp), "elsewhere")
		if err := c.plant(path, elsewhere); err != nil {
			t.Fatal(err)
		}
		before, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.MakeTemporaryItems(); err == nil || !strings.Contains(err.Error(), path+" "+c.want) {
			t.Errorf("%s: %v; want a refusal saying it %s", what, err, c.want)
		}
		if after, err := os.Lstat(path); err != nil || !os.SameFile(before, after) || after.Mode() != before.Mode() {
			t.Errorf("%s was not left as it was: %v, %v", what, after, err)
		}
		if _, err := os.Lstat(elsewhere); err == nil {
			t.Errorf("%s: a folder was made through it, at %s", what, elsewhere)
		}
	}

	// A folder of another owner's, as it is to a user saasy does not run as.
	userID = func() int { return os.Getuid() + 1 }
	other := userTempAt(t, true)
	if err := other.MakeTemporaryItems(); err == nil || !strings.Contains(err.Error(), filepath.Join(other.Temp, "TemporaryItems")+" is a folder of another user's") {
		t.Errorf("a folder of another owner: %v", err)
	}
}

// What a run, a gate-again, a shadow, and each gate stage say at their start
// with Apple's build tools on names every path opened; what the comment and
// the pull request's body say names the five by name alone, under the user's
// temp folder, which is a place on the machine; and both say, in one
// wording, whose boundaries open them, with no session of a run's own, which
// a gate-again has not, the two promises weakened, that the folders are
// shared with the user's own Apple builds outside any boundary, and the Xcode
// known to work. The run's rows are run's
// TestARunWithAppleBuildToolsSaysAndKeepsWhatItOpens, the stage's gate's
// TestAGateStageWithAppleBuildToolsOpensTheirFoldersAndSaysSo.
func TestAppleBuildToolsAreSaidWithThePromisesTheyWeaken(t *testing.T) {
	weakens := "are open to reading and writing, for Apple's build tools, to this Builder's sessions and gate stages, which weakens two promises: a run reaches only its own folders, and a gate stage's temp folders are its own; the folders are shared with the user's own Apple builds, which run outside any boundary, and are known to work with Xcode 27.2, another Xcode possibly needing a newer saasy"
	warning := testApple.Warning()
	if warning != "apple_build_tools is on: "+strings.Join(testOpenings, ", ")+" "+weakens {
		t.Errorf("the warning = %q", warning)
	}
	said := AppleToolsSaid(func(name string) string { return "`" + name + "`" })
	if said != "apple_build_tools is on: `TemporaryDirectory.**`, `swbuild.tmp.**`, `TemporaryItems/NSIRD_xcodebuild_**`, `TemporaryItems/NSIRD_swift-**`, `TemporaryItems/NSIRD_SWBBuildService_**` under the user's temp folder "+weakens {
		t.Errorf("what the comment and the body say = %q", said)
	}
	if strings.Contains(warning+said, "run's session") {
		t.Errorf("the words name a session of the run's own, which a gate-again has not: %q", said)
	}
	if (AppleTools{}).On() || (AppleTools{}).Openings() != nil {
		t.Error("a run without Apple's build tools opens something")
	}
}

// Foundation's home is the run's own: a preset's env and prefetch_env and a
// Builder's extra variables are refused it, whatever the Builder. The launch's
// row is claudecode's TestALaunchRefusesFoundationsHomeFromAPresetOrABuilder.
func TestFoundationsHomeIsReservedToTheRun(t *testing.T) {
	if !ReservedEnv("CFFIXED_USER_HOME") {
		t.Fatal("CFFIXED_USER_HOME is not reserved")
	}
	for _, source := range []string{"preset swift", "preset swift, prefetch_env", "the builder's extra environment"} {
		if err := CheckEnv(source, map[string]string{"CFFIXED_USER_HOME": "/tmp/home"}); err == nil || !strings.Contains(err.Error(), source+" sets CFFIXED_USER_HOME, which the run sets itself") {
			t.Errorf("%s: %v", source, err)
		}
	}
}
