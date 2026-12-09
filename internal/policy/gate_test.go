package policy

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/saasyville/saasy-cli/internal/cli"
	"github.com/saasyville/saasy-cli/internal/templates"
)

const (
	testStage    = testRun + "/gate/tip"
	testCheckout = testStage + "/checkout"
	// The stage's scratch folder, with the commands' temp directory and the
	// folder the sandbox is started in inside it.
	testScratch   = "/tmp/sg-1234567890"
	testGateTmp   = testScratch + "/t"
	testGateStart = testScratch + "/start"
)

// gateFixture is the policy of one gate stage for a Go builder, built the way
// the gate builds it: the embedded go preset, with {run} as the stage's
// folder and {clone} as its checkout.
func gateFixture(t *testing.T) GatePolicy {
	t.Helper()
	preset, err := LoadPreset(templates.Set{}, "go")
	if err != nil {
		t.Fatal(err)
	}
	preset, err = preset.Expand(Vars{Home: testHome, Run: testStage, Clone: testCheckout, Cache: testCache})
	if err != nil {
		t.Fatal(err)
	}
	return GatePolicy{
		Home: testHome, Root: testRoot, RunDir: testRun,
		Stage: testStage, Checkout: testCheckout, Scratch: testScratch, Tmp: testGateTmp,
		Preset: preset, Saasy: testSaasy,
	}
}

// The gate's commands run inside a boundary of their own. It opens less than
// a session's: the stage's checkout and caches, the project's module cache to
// read, and nothing else under the config root; no host and no local port.
func TestConfineGateHoldsTheBoundary(t *testing.T) {
	g := gateFixture(t)
	c, err := ConfineGate(g)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{testHome, "/Users", "/home", "/Volumes", "/tmp", "/private/tmp", "/var/folders", "/opt/homebrew/var", testRoot} {
		if !contains(c.DenyRead, want) {
			t.Errorf("a gate command must not read %s: %v", want, c.DenyRead)
		}
	}
	wantRead := []string{testCheckout, testGateTmp, testGateStart, testCache + "/gomod", testStage + "/gocache", testSaasy}
	if strings.Join(c.AllowRead, "\n") != strings.Join(wantRead, "\n") {
		t.Errorf("readable paths:\n%s\nwant exactly:\n%s", strings.Join(c.AllowRead, "\n"), strings.Join(wantRead, "\n"))
	}
	// The module cache is read, never written; the build cache is the
	// stage's own, not the session's <run>/gocache.
	wantWrite := []string{testCheckout, testGateTmp, testStage + "/gocache"}
	if strings.Join(c.AllowWrite, "\n") != strings.Join(wantWrite, "\n") {
		t.Errorf("writable paths:\n%s\nwant exactly:\n%s", strings.Join(c.AllowWrite, "\n"), strings.Join(wantWrite, "\n"))
	}
	// The scratch folder and the folder the sandbox is started in are read at
	// most: a command cannot put a link in the place of its temp directory,
	// nor fill the folder the sandbox runtime starts in.
	for _, closed := range []string{testRun, testRun + "/gocache", testRun + "/gate", testStage, testClone, testCache, testCache + "/gomod", testScratch, testGateStart} {
		if contains(c.AllowWrite, closed) {
			t.Errorf("a gate command must not write %s", closed)
		}
	}
	for _, closed := range []string{testRun, testClone, testRun + "/bridge"} {
		if contains(c.AllowRead, closed) {
			t.Errorf("nothing of the session's is opened to the gate, and %s is: %v", closed, c.AllowRead)
		}
	}
	// The last two: the temp folder the sandbox runtime opens for every
	// program it starts, which every sandboxed program of the user would
	// share. The gate's commands have a temp directory of their own.
	for _, want := range []string{testCheckout + "/.git/hooks", testCheckout + "/.git/config", testCheckout + "/.claude", "/tmp/claude", "/private/tmp/claude"} {
		if !contains(c.DenyWrite, want) {
			t.Errorf("a gate command must not write %s: %v", want, c.DenyWrite)
		}
	}
	if !c.Offline || len(c.Hosts) != 0 || c.LocalBinding {
		t.Errorf("the gate reaches no host and binds no port: offline %v, hosts %v, binding %v", c.Offline, c.Hosts, c.LocalBinding)
	}

	t.Run("a preset's hosts and port binding are a session's, not the gate's", func(t *testing.T) {
		g := gateFixture(t)
		g.Preset.Hosts = []string{"proxy.golang.org"}
		g.Preset.LocalBinding = true
		c, err := ConfineGate(g)
		if err != nil || !c.Offline || len(c.Hosts) != 0 || c.LocalBinding {
			t.Errorf("offline %v, hosts %v, binding %v, %v", c.Offline, c.Hosts, c.LocalBinding, err)
		}
	})
	t.Run("the machine's own denied folders are added", func(t *testing.T) {
		g := gateFixture(t)
		g.DenyRead = []string{"/data"}
		c, err := ConfineGate(g)
		if err != nil || !contains(c.DenyRead, "/data") {
			t.Errorf("%v, %v", c.DenyRead, err)
		}
	})
	for name, mutate := range map[string]func(*GatePolicy){
		"a relative checkout":                    func(g *GatePolicy) { g.Checkout = "gate/tip/checkout" },
		"a relative saasy binary":                func(g *GatePolicy) { g.Saasy = "saasy" },
		"a stage that is the builder's clone":    func(g *GatePolicy) { g.Stage, g.Checkout = testClone, testClone+"/checkout" },
		"a checkout that is the builder's clone": func(g *GatePolicy) { g.Checkout = testClone },
		"a stage that is the run directory":      func(g *GatePolicy) { g.Stage, g.Checkout = testRun, testRun+"/checkout" },
		// The config root, closed whole, is what keeps the session's files and
		// the other stages from a command.
		"a run directory outside the config root": func(g *GatePolicy) {
			g.RunDir, g.Stage, g.Checkout = "/srv/runs/x", "/srv/runs/x/gate/tip", "/srv/runs/x/gate/tip/checkout"
		},
		"a run directory that is the config root": func(g *GatePolicy) {
			g.RunDir, g.Stage, g.Checkout = testRoot, testRoot+"/gate/tip", testRoot+"/gate/tip/checkout"
		},
		"a stage that is the gate folder":           func(g *GatePolicy) { g.Stage, g.Checkout = testRun+"/gate", testRun+"/gate/checkout" },
		"a stage two levels under the gate folder":  func(g *GatePolicy) { g.Stage, g.Checkout = testStage+"/x", testStage+"/x/checkout" },
		"a stage that climbs out":                   func(g *GatePolicy) { g.Stage, g.Checkout = testRun+"/gate/../../x", testRun+"/gate/../../x/checkout" },
		"a checkout outside its stage":              func(g *GatePolicy) { g.Checkout = testRun + "/gate/base/checkout" },
		"a checkout that is the stage":              func(g *GatePolicy) { g.Checkout = testStage },
		"a temp directory that is the whole disk":   func(g *GatePolicy) { g.Tmp = "/" },
		"a temp directory that is the run's":        func(g *GatePolicy) { g.Tmp = testRun },
		"a temp directory that is its scratch":      func(g *GatePolicy) { g.Tmp = testScratch },
		"a temp directory in another scratch":       func(g *GatePolicy) { g.Tmp = "/tmp/sg-other/t" },
		"a scratch folder that is the whole disk":   func(g *GatePolicy) { g.Scratch, g.Tmp = "/", "/t" },
		"a scratch folder that is the config root":  func(g *GatePolicy) { g.Scratch, g.Tmp = testRoot, testRoot+"/t" },
		"a scratch folder that holds the home":      func(g *GatePolicy) { g.Scratch, g.Tmp = "/home", "/home/t" },
		"a scratch folder that is the stage":        func(g *GatePolicy) { g.Scratch, g.Tmp = testStage, testStage+"/t" },
		"a relative scratch folder":                 func(g *GatePolicy) { g.Scratch = "sg-1" },
		"a preset write path in the session's run":  func(g *GatePolicy) { g.Preset.WritePaths = []string{testRun + "/gocache"} },
		"a preset write path in the other stage":    func(g *GatePolicy) { g.Preset.WritePaths = []string{testRun + "/gate/base/gocache"} },
		"a preset write path that is the stage":     func(g *GatePolicy) { g.Preset.WritePaths = []string{testStage} },
		"a preset write path in the project cache":  func(g *GatePolicy) { g.Preset.WritePaths = []string{testCache + "/gomod"} },
		"a preset write path inside the checkout":   func(g *GatePolicy) { g.Preset.WritePaths = []string{testCheckout + "/build"} },
		"a preset write path that climbs out":       func(g *GatePolicy) { g.Preset.WritePaths = []string{testStage + "/gocache/../../.."} },
		"a preset read path inside the checkout":    func(g *GatePolicy) { g.Preset.ReadPaths = []string{testCheckout + "/vendor"} },
		"a preset read path that is the home":       func(g *GatePolicy) { g.Preset.ReadPaths = []string{testHome} },
		"a preset read path around the config root": func(g *GatePolicy) { g.Preset.ReadPaths = []string{"/home/mayor"} },
		"a relative preset read path":               func(g *GatePolicy) { g.Preset.ReadPaths = []string{"cache/gomod"} },
		"a denied folder inside the checkout":       func(g *GatePolicy) { g.DenyRead = []string{testCheckout + "/data"} },
		"a denied folder inside the module cache":   func(g *GatePolicy) { g.DenyRead = []string{testCache + "/gomod/private"} },
		"a relative denied folder":                  func(g *GatePolicy) { g.DenyRead = []string{"data"} },
	} {
		g := gateFixture(t)
		mutate(&g)
		if _, err := ConfineGate(g); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

// The sandbox's settings for a gate stage match a golden file, with an empty
// host list, which the runtime reads as no network at all.
func TestGateSandboxSettingsMatchGolden(t *testing.T) {
	c, err := ConfineGate(gateFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	got, err := SandboxRuntimeSettings(c)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "gate-sandbox-runtime.golden.json", got)
	if !strings.Contains(string(got), `"allowedDomains": []`) || !strings.Contains(string(got), `"allowLocalBinding": false`) {
		t.Errorf("the gate's settings must hold an empty host list and no local binding:\n%s", got)
	}

	// Offline is said, not inferred: no hosts without it is a mistake, and
	// hosts or ports with it are a contradiction.
	c.Hosts = []string{"proxy.golang.org"}
	if _, err := SandboxRuntimeSettings(c); err == nil {
		t.Error("an offline boundary with a host must be refused")
	}
	c.Hosts, c.LocalBinding = nil, true
	if _, err := SandboxRuntimeSettings(c); err == nil {
		t.Error("an offline boundary with local ports must be refused")
	}
	c.LocalBinding, c.Offline = false, false
	if _, err := SandboxRuntimeSettings(c); err == nil {
		t.Error("a boundary with no host that is not said to be offline must be refused")
	}
}

// The gate's boundary check: a session's probes, the loopback probe always,
// and a write probe for the stage's folder and for each preset read path
// that exists.
func TestGatePolicyBuildsItsSelfTest(t *testing.T) {
	g := gateFixture(t)
	modcache, denied := t.TempDir(), t.TempDir()
	g.Preset.ReadPaths = []string{modcache, filepath.Join(modcache, "not-there")}
	g.DenyRead = []string{denied}
	g.Preset.LocalBinding = true
	s, err := g.SelfTest(testRoot + "/.boundary-canary-gate")
	if err != nil {
		t.Fatal(err)
	}
	if s.ReadOutside != testRoot+"/.boundary-canary-gate" || s.RunDir != testRun || s.GitDir != testCheckout+"/.git" || s.CloneSettings != testCheckout+"/.claude" || s.Temp != testGateTmp {
		t.Errorf("self test = %+v", s)
	}
	if s.Loopback != SelfTestLoopback || !contains(s.Expected(), probeLoopback) {
		t.Errorf("the gate opens no local port whatever the preset says, so the loopback probe is always made: %+v", s)
	}
	if s.BridgeCalls != "" || contains(s.Expected(), probeBridgeCalls) {
		t.Errorf("the gate has no bridge: %+v", s)
	}
	shared := sharedTempProbe()
	if strings.Join(s.ClosedWrite, "\n") != testStage+"\n"+testScratch+"\n"+testGateStart+"\n"+testScratch+"/rt\n"+shared+"\n"+modcache {
		t.Errorf("closed folders = %v, want the stage's folder, its scratch, start, and runtime folders, the shared temp folder, and the module cache that exists", s.ClosedWrite)
	}
	// The run directory and the gate's folder hold the session's files and
	// the other stages: the check tries to list both.
	if !contains(s.DeniedRead, testRun) || !contains(s.DeniedRead, testRun+"/gate") || s.DeniedRead[0] != testHome {
		t.Errorf("folders the check tries to list = %v", s.DeniedRead)
	}
	for _, want := range []string{probeClosedWrite + testStage, probeClosedWrite + modcache, probeDeniedRead + denied, probeDeniedRead + testRun, probeDeniedRead + testRun + "/gate", probeProxy, probeConnect} {
		if !contains(s.Expected(), want) {
			t.Errorf("expected probes lack %s: %v", want, s.Expected())
		}
	}
	args := strings.Join(s.Args(), "\n")
	if !strings.Contains(args, "--closed-write\n"+testStage+"\n--closed-write\n"+testScratch+"\n--closed-write\n"+testGateStart+"\n--closed-write\n"+testScratch+"/rt\n--closed-write\n"+shared+"\n--closed-write\n"+modcache) {
		t.Errorf("the check is handed the closed folders: %v", s.Args())
	}
	g.DenyRead = []string{filepath.Join(denied, "no-such-folder")}
	if _, err := g.SelfTest("/canary"); err == nil || !strings.Contains(err.Error(), "not a folder on this machine") {
		t.Errorf("a denied folder that does not exist must be refused, got %v", err)
	}
}

// A preset path in the clone is refused on the path as written, before a
// launcher creates or resolves it: there a committed link would decide where
// it leads.
func TestPresetPathsAreRefusedInTheCloneBeforeTheyAreResolved(t *testing.T) {
	ok := Preset{Name: "go", ReadPaths: []string{testCache + "/gomod"}, WritePaths: []string{testStage + "/gocache"}}
	if err := ok.OutsideClone(testCheckout); err != nil {
		t.Errorf("paths outside the clone are fine: %v", err)
	}
	for name, p := range map[string]Preset{
		"a read path in the clone":        {Name: "x", ReadPaths: []string{testCheckout + "/vendor"}},
		"a write path in the clone":       {Name: "x", WritePaths: []string{testCheckout + "/build/../out"}},
		"a path that is the clone itself": {Name: "x", ReadPaths: []string{testCheckout + "/"}},
	} {
		if err := p.OutsideClone(testCheckout); err == nil || !strings.Contains(err.Error(), "link the repo committed") {
			t.Errorf("%s must be refused, got %v", name, err)
		}
	}
}

// The run's temp directory must hold no file of the sandbox runtime's: the
// runtime opens its proxy's socket by path, outside the boundary, and in a
// folder the run can write the run could replace it.
func TestTempProbeFindsTheRuntimesFiles(t *testing.T) {
	clean := t.TempDir()
	if r := tempClean(clean, clean+"/"); !r.Held || r.Probe != probeTempClean {
		t.Errorf("an empty temp directory that is the one handed over: %+v", r)
	}
	// Nothing has run in the temp directory when it is checked, so whatever
	// is in it is taken for the runtime's, by any name: another version may
	// call its socket something else.
	for _, name := range []string{"srt-mux-4242-0.sock", "srt-ca-abc", "claude-http-1.sock", "anything"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if r := tempClean(dir, dir); r.Held || !strings.Contains(r.Detail, name) {
			t.Errorf("%s in the run's temp directory must be reported open: %+v", name, r)
		}
	}
	if r := tempClean(filepath.Join(clean, "absent"), filepath.Join(clean, "absent")); r.Held {
		t.Errorf("a temp directory that cannot be listed proves nothing: %+v", r)
	}
	// The program inside must have been handed the run's temp directory as
	// its own: handed the runtime's, or nothing, the runtime was not started
	// the way the launcher means.
	for _, handed := range []string{"", "/tmp/claude", t.TempDir()} {
		if r := tempClean(clean, handed); r.Held {
			t.Errorf("a program handed %q as its temp directory, not the run's: %+v", handed, r)
		}
	}
	// The control from outside: the runtime must have written its own folder.
	rt := t.TempDir()
	marked, err := MarkRuntimeTmp(rt)
	if err != nil {
		t.Fatal(err)
	}
	if err := RuntimeTmpUsed(rt, marked); err == nil || !strings.Contains(err.Error(), "wrote nothing") {
		t.Errorf("a runtime folder nothing wrote must be refused, got %v", err)
	}
	if err := os.WriteFile(filepath.Join(rt, "srt-mux-1-0.sock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RuntimeTmpUsed(rt, marked); err != nil {
		t.Errorf("a runtime folder with the runtime's file in it: %v", err)
	}
	// A file made and taken away again, as the runtime does with its socket
	// when it ends, still shows in the folder's time of last change.
	if err := os.Remove(filepath.Join(rt, "srt-mux-1-0.sock")); err != nil {
		t.Fatal(err)
	}
	if err := RuntimeTmpUsed(rt, marked); err != nil {
		t.Errorf("a runtime folder that was written and emptied again: %v", err)
	}
	if err := RuntimeTmpUsed(filepath.Join(rt, "absent"), marked); err == nil {
		t.Error("a runtime folder that is gone must be refused")
	}
	// The gate's policy: the runtime's own temp directory is in the scratch
	// folder, closed both ways, and never one the boundary opens.
	g := gateFixture(t)
	c, err := ConfineGate(g)
	if err != nil {
		t.Fatal(err)
	}
	own := testScratch + "/rt"
	for _, open := range concat(c.AllowRead, c.AllowWrite) {
		if within(open, own) || within(own, open) {
			t.Errorf("the boundary opens %s, which touches the runtime's own temp directory %s", open, own)
		}
	}
	s, err := g.SelfTest("/canary")
	if err != nil || !contains(s.DeniedRead, own) || !contains(s.ClosedWrite, own) || !contains(s.Expected(), probeTempClean) {
		t.Errorf("the check must try to list and to write %s, and look in the temp directory: %+v, %v", own, s, err)
	}
	// The two folders under the home directory that the runtime would make
	// writable once a path at or above them is opened are denied by rule, in
	// a session's boundary and a gate's alike.
	session, err := Confine(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, deny := range [][]string{c.DenyWrite, session.DenyWrite} {
		for _, want := range []string{testHome + "/.npm/_logs", testHome + "/.claude/debug", "/tmp/claude", "/private/tmp/claude"} {
			if !contains(deny, want) {
				t.Errorf("a run must not write %s: %v", want, deny)
			}
		}
	}
}

// With no boundary around it, the write probe of a closed folder succeeds
// and must be reported open; the command takes the flag the gate passes.
func TestClosedWriteProbeReportsAFolderThatIsOpen(t *testing.T) {
	base := t.TempDir()
	canary, run, git, tmp, closed := filepath.Join(base, "canary"), filepath.Join(base, "run"), filepath.Join(base, "checkout", ".git"), filepath.Join(base, "tmp"), filepath.Join(base, "stage")
	for _, dir := range []string{run, git, tmp, closed} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s := SelfTest{
		ReadOutside: canary, RunDir: run, GitDir: git, CloneSettings: filepath.Join(base, "checkout", ".claude"), Temp: tmp,
		Connect: SelfTestLoopback, Loopback: SelfTestLoopback, ProxyHost: SelfTestProxyHost,
		ClosedWrite: []string{closed},
	}
	var found bool
	for _, r := range s.Run() {
		if r.Probe == probeClosedWrite+closed {
			found = true
			if r.Held {
				t.Errorf("the folder is writable here and must be reported open: %+v", r)
			}
		}
	}
	if !found {
		t.Error("the closed folder was not probed")
	}
	if entries, _ := os.ReadDir(closed); len(entries) != 0 {
		t.Errorf("the probe left %d file(s) behind", len(entries))
	}

	var stdout bytes.Buffer
	root := &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &stdout})
	root.SetArgs(append([]string{CheckCommand}, s.Args()...))
	if err := root.Execute(); err != nil {
		t.Fatalf("%s %v: %v", CheckCommand, s.Args(), err)
	}
	if got := strings.Count(stdout.String(), reportPrefix); got != len(s.Expected()) {
		t.Errorf("the report has %d lines, want %d:\n%s", got, len(s.Expected()), stdout.String())
	}
	if err := CheckReport(stdout.String(), s.Expected()); err == nil || !strings.Contains(err.Error(), probeClosedWrite+closed) {
		t.Errorf("an open closed-write probe must fail the report by name, got %v", err)
	}
	root = &cobra.Command{Use: "saasy", SilenceUsage: true, SilenceErrors: true}
	RegisterCommands(root, &cli.Output{Stdout: &bytes.Buffer{}})
	root.SetArgs(append(append([]string{CheckCommand}, s.Args()...), "--closed-write", "stage"))
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("a relative closed folder must be refused, got %v", err)
	}
}
