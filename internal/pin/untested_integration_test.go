//go:build integration

package pin

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/charter"
	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/config"
	"github.com/saasyville/saasy-cli/internal/runner/claudecode"
	"github.com/saasyville/saasy-cli/internal/testutil"
)

// harnessMachine is newMachine with the vendor CLI installed as the fake
// harness (testutil.FakeHarness) under version, the config root the one the
// commands read, its one project's charter checking, and the home folder one
// of the test's own. It returns the harness's record folder.
func harnessMachine(t *testing.T, version string) (*machine, string) {
	t.Helper()
	m := newMachine(t)
	harness, record := testutil.FakeHarness(t, "claude")
	raw, err := os.ReadFile(harness)
	if err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	m.claude = filepath.Join(m.base, "share", "claude", "versions", version)
	write(t, m.claude, string(raw), 0o755)
	link := filepath.Join(m.base, "bin", "claude")
	if err := os.Remove(link); err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	if err := os.Symlink(m.claude, link); err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	t.Setenv(config.EnvHome, m.paths.Root)
	t.Setenv(config.EnvSession, "")
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{}
	if err := config.Save(m.paths, cfg); err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	testutil.Charter(t, m.paths.Charter("town"), testutil.CharterHead("tw"))
	finder = m.finder
	t.Cleanup(func() { finder = Finder{} })
	return m, record
}

// settingsOf are the workspace settings the charter of the machine's project
// renders on it.
func settingsOf(t *testing.T, p config.Paths) []byte {
	t.Helper()
	ch, err := charter.At(p, "town", config.Project{}).Open(t.Context())
	if err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	settings, err := ch.Settings(t.Context())
	if err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	return settings
}

// command runs one saasy command line of this package's and returns what it
// printed, its standard output and then its standard error.
func command(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &stdout, Stderr: &stderr})
	root.SetArgs(args)
	root.SetContext(t.Context())
	err := root.Execute()
	return stdout.String() + stderr.String(), err
}

// pinnedNow is the machine's pin, nil for none.
func pinnedNow(t *testing.T, p config.Paths) *config.Pin {
	t.Helper()
	cfg, err := config.Read(p)
	if err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	return cfg.Pin
}

// The proof a Builder's launch makes, for the Architect's workspace settings
// as the charter renders them here. A copy of them gains the session-start
// hook that leaves the marker, and the harness is started on it with
// --init-only in an empty folder of saasy's own, with a config folder of
// saasy's own, every update path off, and nothing of saasy's environment but
// PATH, HOME, and TMPDIR; then its checker on the copy, then on a copy with a
// rule broken on purpose; the folder is gone after. It passes on the built-in
// settings, and refuses a copy the harness skips whole, a rule it drops, and
// a checker that names nothing in the broken copy. `pin set` refuses a vendor
// CLI other than the tested version, naming both, with nothing pinned; `pin
// set --untested` pins one only once the proof passes against saasy's copy of
// it; `saasy pin` then says "untested by saasy", and does not once the tested
// version is pinned again. The real-CLI twin is
// TestRealArchitectsSettingsAreProvenToLoad.
func TestTheArchitectsSettingsAreProvenToLoad(t *testing.T) {
	m, record := harnessMachine(t, "2.1.300")
	settings := settingsOf(t, m.paths)
	if err := claudecode.ProveLoad(t.Context(), m.claude, "/opt/saasy/bin/saasy", settings); err != nil {
		t.Fatal(testutil.Shown("the proof on the built-in settings: %v", err))
	}
	calls := testutil.HarnessCalls(t, record)
	if len(calls) != 3 || len(calls[0]) != 5 {
		t.Fatal(testutil.Shown("the harness was started %d times: %q", len(calls), calls))
	}
	// The --init-only start loads no settings file beside the copy, wherever
	// the temporary folder lies.
	copied := calls[0][1]
	if !slices.Equal(calls[0], []string{"--settings", copied, "--init-only", "--setting-sources", ""}) || !slices.Equal(calls[1], []string{"--settings", copied, "doctor"}) ||
		len(calls[2]) != 3 || calls[2][1] == copied || filepath.Dir(calls[2][1]) != filepath.Dir(copied) || calls[2][2] != "doctor" {
		t.Error(testutil.Shown("the proof's calls: %q", calls))
	}
	dir := filepath.Dir(copied)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error(testutil.Shown("the proof's folder %s is still there: %v", dir, err))
	}
	if cwd := strings.TrimSpace(readRecord(t, record, "cwd")); cwd != filepath.Join(dir, "empty") {
		t.Error(testutil.Shown("the harness was started in %s, not the proof's empty folder", cwd))
	}
	env := readRecord(t, record, "env")
	for _, want := range []string{"CLAUDE_CONFIG_DIR=" + filepath.Join(dir, "config") + "\n", "DISABLE_UPDATES=1\n", "HOME=" + os.Getenv("HOME") + "\n"} {
		if !strings.Contains(env, want) {
			t.Error(testutil.Shown("the harness's environment lacks %q:\n%s", want, env))
		}
	}
	if strings.Contains(env, config.EnvHome+"=") {
		t.Error(testutil.Shown("the harness's environment holds saasy's own:\n%s", env))
	}
	// The copy is the settings with the hook beside what they hold.
	var checked, rendered struct {
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
		Hooks struct {
			SessionStart []struct {
				Hooks []struct{ Command string } `json:"hooks"`
			} `json:"SessionStart"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(readRecord(t, record, "checked.json")), &checked); err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	if err := json.Unmarshal(settings, &rendered); err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	hook := `'/opt/saasy/bin/saasy' hook loaded '` + filepath.Join(dir, "settings-loaded") + `'`
	if !slices.Equal(checked.Permissions.Deny, rendered.Permissions.Deny) || len(rendered.Permissions.Deny) == 0 ||
		len(checked.Hooks.SessionStart) != 1 || len(checked.Hooks.SessionStart[0].Hooks) != 1 || checked.Hooks.SessionStart[0].Hooks[0].Command != hook {
		t.Error(testutil.Shown("the copy the harness was handed: %+v", checked.Hooks))
	}

	// The marker's absence is said with every cause that stops the hook and
	// their mends, never as "the harness does not load the settings", which a
	// hook turned off makes untrue.
	missed := []string{"the harness did not run the copy's session-start hook, whose marker never appeared", "skip the file whole", "disableAllHooks", "allowManagedHooksOnly", "`saasy charter apply`", "`saasy pin set`", "the owner of the managed settings"}
	for name, c := range map[string]struct {
		flag, says string
		want       []string
		init       string
	}{
		"a copy the harness skips whole": {"skip", "\nInvalid settings\n- {settings} › attribution.commit: Expected string, but received boolean\n",
			append([]string{"Its checker says: the settings › attribution.commit"}, missed...), ""},
		"a harness that runs no hook": {"skip", "", missed, ""},
		// What it printed is written out, U+2800 written as bytes (gotchas).
		"a harness that runs no hook and prints what draws nothing": {"skip", "", append([]string{`printed "blank\u{2800}line \x1b[2J\n"`}, missed...), "blank\xe2\xa0\x80line \x1b[2J\n"},
		"a rule the harness drops": {"doctor-says", "\nInvalid settings\n- {settings} › permissions.deny: Invalid permission rule \"Read(//etc/x\" was skipped: Malformed Tool(content) rule\n",
			[]string{"the harness drops part of the settings", "less than its floor", `the settings › permissions.deny: Invalid permission rule "Read(//etc/x"`}, ""},
		"a finding that holds an escape": {"doctor-says", "\nInvalid settings\n- {settings} › permissions.deny: Invalid permission rule \"Read(//etc/\x1b[2J\rx\" was skipped\n",
			[]string{"the harness drops part of the settings", `Read(//etc/\u{001b}[2J\u{000d}x`}, ""},
		"a checker that names nothing in the broken copy": {"blind", "",
			[]string{"named nothing in a copy of the settings with a deny rule broken on purpose", "proves nothing"}, ""},
	} {
		harness, record := testutil.FakeHarness(t, "claude")
		testutil.HarnessFlag(t, record, c.flag, c.says)
		if c.flag == "skip" && c.says != "" {
			testutil.HarnessFlag(t, record, "doctor-says", c.says)
		}
		if c.init != "" {
			testutil.HarnessFlag(t, record, "init-says", c.init)
		}
		err := claudecode.ProveLoad(t.Context(), harness, "/opt/saasy/bin/saasy", settings)
		if err == nil {
			t.Error(testutil.Shown("%s: the proof passed", name))
			continue
		}
		for _, want := range c.want {
			if !strings.Contains(err.Error(), want) {
				t.Error(testutil.Shown("%s: the refusal does not say %q: %v", name, want, err))
			}
		}
		if strings.Contains(err.Error(), "saasy-proof-") || strings.ContainsAny(err.Error(), "\x1b\r\xe2\xa0\x80") {
			t.Error(testutil.Shown("%s: the refusal names the proof's folder, gone when it is read, or prints what draws nothing: %q", name, err))
		}
		if c.says == "" && strings.Contains(err.Error(), "Its checker says") {
			t.Error(testutil.Shown("%s: the refusal quotes a checker that said nothing: %v", name, err))
		}
		if gone := filepath.Dir(testutil.HarnessCalls(t, record)[0][1]); !os.IsNotExist(statErr(gone)) {
			t.Error(testutil.Shown("%s: the proof's folder %s is still there after the proof failed", name, gone))
		}
	}

	// pin set refuses a version saasy was not tested with, naming both.
	starts := len(testutil.HarnessCalls(t, record))
	said, err := command(t, "pin", "set")
	if err == nil || !strings.Contains(err.Error(), "version 2.1.300, and this saasy was tested with "+TestedClaude) || !strings.Contains(err.Error(), "saasy pin set --untested") {
		t.Fatal(testutil.Shown("pin set of an untested version: %v\n%s", err, said))
	}
	if pinnedNow(t, m.paths) != nil || len(testutil.HarnessCalls(t, record)) != starts {
		t.Fatal("the refusal pinned something, or started the harness")
	}
	if _, err := os.Stat(m.paths.PinnedClaude("2.1.300")); !os.IsNotExist(err) {
		t.Error(testutil.Shown("the refused pin copied the vendor CLI: %v", err))
	}
	// --untested pins nothing while the proof fails against it.
	testutil.HarnessFlag(t, record, "skip", "")
	said, err = command(t, "pin", "set", "--untested")
	if err == nil || !strings.Contains(err.Error(), "version 2.1.300 is not pinned: the harness did not run the copy's session-start hook") || pinnedNow(t, m.paths) != nil {
		t.Fatal(testutil.Shown("pin set --untested on a version the proof fails on: %v\n%s", err, said))
	}
	if len(testutil.HarnessCalls(t, record)) == starts {
		t.Error("pin set --untested made no proof")
	}
	// And pins it once the proof passes, against saasy's copy.
	if err := os.Remove(filepath.Join(record, "skip")); err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	said, err = command(t, "pin", "set", "--untested")
	pinned := pinnedNow(t, m.paths)
	if err != nil || pinned == nil || pinned.Claude.Version != "2.1.300" || !strings.Contains(said, "untested by saasy") {
		t.Fatal(testutil.Shown("pin set --untested: %v, %+v\n%s", err, pinned, said))
	}
	if as := strings.TrimSpace(readRecord(t, record, "started-as")); as != pinned.Claude.Path || as != m.paths.PinnedClaude("2.1.300") {
		t.Error(testutil.Shown("the proof ran %s, not saasy's copy %s", as, pinned.Claude.Path))
	}
	if said, err = command(t, "pin"); err != nil || !strings.Contains(said, "untested by saasy: the vendor CLI is pinned at version 2.1.300, and this saasy was tested with "+TestedClaude) {
		t.Error(testutil.Shown("saasy pin: %v\n%s", err, said))
	}

	// The tested version pins with no flag and no proof, and is no longer
	// untested.
	tested, testedRecord := harnessMachine(t, TestedClaude)
	if said, err = command(t, "pin", "set"); err != nil || strings.Contains(said, "untested") {
		t.Fatal(testutil.Shown("pin set of the tested version: %v\n%s", err, said))
	}
	if pinned := pinnedNow(t, tested.paths); pinned == nil || pinned.Claude.Version != TestedClaude || testutil.HarnessCalls(t, testedRecord) != nil {
		t.Error(testutil.Shown("the tested version's pin: %+v", pinned))
	}
	if said, err = command(t, "pin"); err != nil || strings.Contains(said, "untested by saasy") {
		t.Error(testutil.Shown("saasy pin on the tested version: %v\n%s", err, said))
	}
}

// The real-CLI twin of TestTheArchitectsSettingsAreProvenToLoad: the proof on
// the vendor CLI itself, saasy's pinned copy with SAASY_RUNNER_PINNED=1 (else
// the file `claude` on the PATH leads to), its hook run by the installed
// saasy (make install). It passes on the built-in settings rendered for a
// scratch root, and refuses a copy the harness skips whole for a value its
// schema rejects, and a deny rule it drops. No model call is made and no
// login is used, so it spends nothing; it runs only with SAASY_RUNNER_TEST=1,
// as the other real-CLI tests do.
func TestRealArchitectsSettingsAreProvenToLoad(t *testing.T) {
	if os.Getenv("SAASY_RUNNER_TEST") != "1" {
		t.Skip("set SAASY_RUNNER_TEST=1 to run the real-CLI tests")
	}
	saasy, err := exec.LookPath("saasy")
	if err != nil {
		t.Skip("saasy not on PATH; run make install so the hook has a binary")
	}
	var harness string
	if os.Getenv("SAASY_RUNNER_PINNED") == "1" {
		root, err := config.Root()
		if err != nil {
			t.Fatal(testutil.Shown("%v", err))
		}
		cfg, err := config.Read(config.Paths{Root: root})
		if err != nil {
			t.Fatal(testutil.Shown("%v", err))
		}
		if cfg.Pin == nil {
			t.Fatal("SAASY_RUNNER_PINNED=1, and this machine has no pin: run `saasy pin set` first")
		}
		harness = cfg.Pin.Claude.Path
	} else if found, err := exec.LookPath("claude"); err != nil {
		t.Skip("claude not on PATH")
	} else if harness, err = filepath.EvalSymlinks(found); err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	t.Log(testutil.Shown("the proof on %s", harness))
	p := config.Paths{Root: testutil.TempHome(t)}
	cfg := config.Default()
	cfg.Projects["town"] = config.Project{}
	if err := config.Save(p, cfg); err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	testutil.Charter(t, p.Charter("town"), testutil.CharterHead("tw"))
	settings := settingsOf(t, p)
	if err := claudecode.ProveLoad(t.Context(), harness, saasy, settings); err != nil {
		t.Fatal(testutil.Shown("the proof on the built-in settings: %v", err))
	}
	edit := func(change func(doc map[string]any)) []byte {
		var doc map[string]any
		if err := json.Unmarshal(settings, &doc); err != nil {
			t.Fatal(testutil.Shown("%v", err))
		}
		change(doc)
		raw, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			t.Fatal(testutil.Shown("%v", err))
		}
		return raw
	}
	for name, c := range map[string]struct {
		change func(doc map[string]any)
		want   []string
	}{
		"a value the schema rejects, for which the harness skips the whole file": {func(doc map[string]any) {
			doc["attribution"] = map[string]any{"commit": false}
		}, []string{"the harness did not run the copy's session-start hook", "attribution"}},
		"a malformed deny rule, which the harness drops while loading the rest": {func(doc map[string]any) {
			perms, _ := doc["permissions"].(map[string]any)
			deny, _ := perms["deny"].([]any)
			perms["deny"] = append(deny, "Read(//etc/saasy-probe")
		}, []string{"the harness drops part of the settings", "saasy-probe"}},
	} {
		err := claudecode.ProveLoad(t.Context(), harness, saasy, edit(c.change))
		t.Log(testutil.Shown("%s: %v", name, err))
		for _, want := range c.want {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Error(testutil.Shown("%s: want the proof refused saying %q, got %v", name, want, err))
			}
		}
	}
}

// --untested with Claude Code and Codex each at the version saasy is tested
// on still makes the Architect's proof, on saasy's copy, before it pins them.
func TestUntestedWithTheTestedVersionsStillMakesTheProof(t *testing.T) {
	m, record := harnessMachine(t, TestedClaude)
	m.withCodex(t, TestedCodex)
	finder = m.finder
	said, err := command(t, "pin", "set", "--untested")
	pinned := pinnedNow(t, m.paths)
	if err != nil || pinned == nil || pinned.Claude.Version != TestedClaude || pinned.Codex == nil || pinned.Codex.Version != TestedCodex {
		t.Fatal(testutil.Shown("pin set --untested of the tested versions: %v, %+v\n%s", err, pinned, said))
	}
	if calls := testutil.HarnessCalls(t, record); len(calls) != 3 || !slices.Contains(calls[0], "--init-only") {
		t.Error(testutil.Shown("pin set --untested of the tested versions made no proof: %q", calls))
	}
	if as := strings.TrimSpace(readRecord(t, record, "started-as")); as != pinned.Claude.Path {
		t.Error(testutil.Shown("the proof ran %s, not saasy's copy %s", as, pinned.Claude.Path))
	}
}

// --untested pins no Codex older than the tested one: 0.164.0 and 0.177.3 are
// left out as with no flag, said with the mend, Claude Code, the sandbox
// runtime, and the interpreter pinned beside it once the Architect's proof
// passes. TestACodexOlderThanTheTestedOneIsLeftOut is the same with no flag.
//
// Each version is written out at the row that prints it, since this file's
// prints take a literal or a text through testutil.Shown alone.
func TestAnOlderCodexIsLeftOutWithUntestedToo(t *testing.T) {
	t.Run("0.164.0", func(t *testing.T) {
		m, _ := harnessMachine(t, TestedClaude)
		m.withCodex(t, "0.164.0")
		olderLeftOutWithUntested(t, m, "0.164.0")
	})
	t.Run("0.177.3", func(t *testing.T) {
		m, _ := harnessMachine(t, TestedClaude)
		m.withCodex(t, "0.177.3")
		olderLeftOutWithUntested(t, m, "0.177.3")
	})
}

// olderLeftOutWithUntested runs `saasy pin set --untested` on m, whose Codex
// is version, and fails unless that Codex is left out with its mend and the
// rest pinned.
func olderLeftOutWithUntested(t *testing.T, m *machine, version string) {
	t.Helper()
	finder = m.finder
	said, err := command(t, "pin", "set", "--untested")
	pinned := pinnedNow(t, m.paths)
	if err != nil || pinned == nil || pinned.Codex != nil || pinned.Claude.Version != TestedClaude || pinned.Runtime.SHA256 == "" || pinned.Node.SHA256 == "" {
		t.Fatal(testutil.Shown("pin set --untested beside Codex %s: %v, %+v\n%s", version, err, pinned, said))
	}
	for _, says := range []string{"Codex is left out of the pin", "is version " + version + ", which is older than " + TestedCodex, olderMend} {
		if !strings.Contains(said, says) {
			t.Error(testutil.Shown("pin set --untested beside Codex %s does not say %q:\n%s", version, says, said))
		}
	}
}

// --untested leaves out a Codex that prints its version in another form as
// it does an older one, each row of TestACodexThatPrintsAnotherFormIsLeftOut's:
// Claude Code, the sandbox runtime, and the interpreter pinned once the
// Architect's proof passes, said with what Codex printed, and the mend, with
// no restart of the daemon.
func TestACodexThatPrintsAnotherFormIsLeftOutWithUntestedToo(t *testing.T) {
	for _, c := range otherFormCodexes {
		t.Run(testutil.ByForm(c.name), func(t *testing.T) {
			m, _ := harnessMachine(t, TestedClaude)
			m.unreadableCodex(t, c.script)
			finder = m.finder
			said, err := command(t, "pin", "set", "--untested")
			pinned := pinnedNow(t, m.paths)
			if err != nil || pinned == nil || pinned.Codex != nil || pinned.Claude.Version != TestedClaude || pinned.Runtime.SHA256 == "" || pinned.Node.SHA256 == "" {
				t.Fatal(testutil.Shown("pin set --untested beside %s: %v, %+v\n%s", c.name, err, pinned, said))
			}
			for _, says := range []string{"Codex is left out of the pin", c.says, olderMend} {
				if !strings.Contains(said, says) || asksRestart(said) {
					t.Error(testutil.Shown("pin set --untested beside %s does not say %q:\n%s", c.name, says, said))
				}
			}
		})
	}
}

// --untested keeps the tested Codex the pin held beside a new package whose
// version is unread, each row of unreadCodexes, as with no flag
// (TestAnUnreadCodexKeepsASoundPinAndDropsAnyOther): Claude Code, the sandbox
// runtime, and the interpreter pinned once the Architect's proof passes, the
// Codex kept as it was, said with how the ask failed and the run again.
func TestAnUnreadCodexKeepsASoundPinWithUntestedToo(t *testing.T) {
	for _, c := range unreadCodexes {
		t.Run(testutil.ByForm(c.name), func(t *testing.T) {
			m, record := harnessMachine(t, TestedClaude)
			m.withCodex(t, TestedCodex)
			finder = m.finder
			if said, err := command(t, "pin", "set"); err != nil {
				t.Fatal(testutil.Shown("pin set of the tested Codex first: %v\n%s", err, said))
			}
			held := pinnedNow(t, m.paths).Codex
			m.unreadCodex(t, c.program)
			finder = m.finder
			said, err := command(t, "pin", "set", "--untested")
			pinned := pinnedNow(t, m.paths)
			if err != nil || pinned == nil || pinned.Codex == nil || *pinned.Codex != *held || pinned.Claude.Version != TestedClaude || len(testutil.HarnessCalls(t, record)) != 3 {
				t.Fatal(testutil.Shown("pin set --untested beside %s: %v, %+v\n%s", c.name, err, pinned, said))
			}
			for _, says := range []string{c.says, ", so its version could not be read. The pin keeps Codex " + TestedCodex + ", as it held it: " + unreadMend} {
				if !strings.Contains(said, says) {
					t.Error(testutil.Shown("pin set --untested beside %s does not say %q:\n%s", c.name, says, said))
				}
			}
		})
	}
}

// --untested beside an untested Claude Code makes the Architect's proof
// before it pins a newer Codex, whether that Codex is read, known by its
// files (never started), or kept beside a new package whose version is
// unread, each said untested by saasy.
func TestANewerCodexReadKnownOrKeptBesideAnUntestedClaudeIsProven(t *testing.T) {
	m, record := harnessMachine(t, "2.1.300")
	m.withCodex(t, "0.177.5")
	for _, c := range []struct{ name, says string }{
		{"read", ""}, {"known by its files", ""}, {"kept", "The pin keeps Codex 0.177.5, as it held it"},
	} {
		starts := len(testutil.HarnessCalls(t, record))
		switch c.name {
		case "known by its files":
			if err := os.Remove(filepath.Join(m.base, "codex-home")); err != nil {
				t.Fatal(testutil.Shown("%v", err))
			}
		case "kept":
			m.unreadCodex(t, unreadCodexes[0].program)
		}
		finder = m.finder
		said, err := command(t, "pin", "set", "--untested")
		pinned := pinnedNow(t, m.paths)
		if err != nil || pinned == nil || pinned.Claude.Version != "2.1.300" || pinned.Codex == nil || pinned.Codex.Version != "0.177.5" || len(testutil.HarnessCalls(t, record)) != starts+3 ||
			!strings.Contains(said, "untested by saasy: Codex is pinned at version 0.177.5") || !strings.Contains(said, c.says) {
			t.Fatal(testutil.Shown("pin set --untested of a newer Codex %s beside Claude Code 2.1.300: %v, %+v\n%s", c.name, err, pinned, said))
		}
		if _, err := os.Lstat(filepath.Join(m.base, "codex-home")); c.name == "known by its files" && !os.IsNotExist(err) {
			t.Error(testutil.Shown("Codex known by its files was started: %v", err))
		}
	}
}

// With two projects registered, --untested without --project is refused,
// saying several are, with nothing pinned and no proof made; with --project
// naming one, the proof is made on that project's charter's settings, not the
// other's, and the pin is written.
func TestUntestedWithSeveralProjectsProvesTheNamedOnesSettings(t *testing.T) {
	m, record := harnessMachine(t, "2.1.300")
	cfg, err := config.Read(m.paths)
	if err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	cfg.Projects["city"] = config.Project{}
	if err := config.Save(m.paths, cfg); err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	testutil.Charter(t, m.paths.Charter("city"), testutil.CharterHead("ct"))
	said, err := command(t, "pin", "set", "--untested")
	if err == nil || !strings.Contains(err.Error(), "several projects are registered (city, town); pass --project") || pinnedNow(t, m.paths) != nil || testutil.HarnessCalls(t, record) != nil {
		t.Fatal(testutil.Shown("pin set --untested with two projects and no --project: %v\n%s", err, said))
	}
	said, err = command(t, "pin", "set", "--untested", "--project", "city")
	if pinned := pinnedNow(t, m.paths); err != nil || pinned == nil || pinned.Claude.Version != "2.1.300" {
		t.Fatal(testutil.Shown("pin set --untested --project city: %v, %+v\n%s", err, pinned, said))
	}
	permissions := func(raw []byte) any {
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(testutil.Shown("%v", err))
		}
		return doc["permissions"]
	}
	ch, err := charter.At(m.paths, "city", config.Project{}).Open(t.Context())
	if err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	city, err := ch.Settings(t.Context())
	if err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	town := settingsOf(t, m.paths)
	if reflect.DeepEqual(permissions(city), permissions(town)) {
		t.Fatal("the two projects' charters render the same permissions, so the proof's copy tells nothing of which it was")
	}
	if checked := permissions([]byte(readRecord(t, record, "checked.json"))); !reflect.DeepEqual(checked, permissions(city)) {
		t.Error(testutil.Shown("the proof was made on settings other than city's: %v", checked))
	}
}

func statErr(path string) error {
	_, err := os.Stat(path)
	return err
}

func readRecord(t *testing.T, record, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(record, name))
	if err != nil {
		t.Fatal(testutil.Shown("%v", err))
	}
	return string(raw)
}
